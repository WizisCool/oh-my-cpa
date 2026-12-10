package management

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// credentialModelsCacheTTL bounds how long a watermark-verified credential
	// model list is reused when CPA certifies configuration changes via a strong
	// ETag. Staggered per-credential jitter spreads refreshes over [30m, 45m) so
	// large fleets never expire in a synchronized spike.
	credentialModelsCacheTTL = 30 * time.Minute
	// credentialModelsUntaggedTTL is the shorter safety bound used when a gateway
	// omits strong config ETags, so external changes to excluded-models or
	// force-model-prefix still converge promptly.
	credentialModelsUntaggedTTL = 10 * time.Minute
	// credentialMetaCacheTTL bounds how long watermark-verified credential-local
	// aliases and prefix (parsed from /credentials/download) are reused. Staggered
	// jitter spreads refreshes over [60m, 90m).
	credentialMetaCacheTTL = 60 * time.Minute
	// configWriteReloadGrace bounds how long a newly written stored-config ETag
	// defers caching /credentials/models while awaiting CPA's asynchronous runtime
	// hot reload (cleared immediately once RuntimeConfigRevision advances).
	configWriteReloadGrace = 30 * time.Second

	maxCredentialCacheGateways = 16
	maxCredentialCacheEntries  = 4096
)

type cachedCredentialModels struct {
	watermark string
	configKey string
	models    []AuthModel
	expiresAt time.Time
}

type cachedCredentialMeta struct {
	watermark string
	aliases   []OAuthModelAlias
	prefix    string
	expiresAt time.Time
}

type credentialMetaResult struct {
	aliases []OAuthModelAlias
	prefix  string
}

type inflightCall[T any] struct {
	waiters int
	cancel  context.CancelFunc
	done    chan struct{}
	val     T
	err     error
}

// inflightGroup deduplicates concurrent fetches for the same key while
// cancelling the shared upstream call only when every waiting caller cancels.
type inflightGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*inflightCall[T]
}

func (g *inflightGroup[T]) Do(ctx context.Context, key string, fn func(context.Context) (T, error)) (T, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*inflightCall[T])
	}
	call, ok := g.calls[key]
	if !ok {
		callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		call = &inflightCall[T]{
			waiters: 1,
			cancel:  cancel,
			done:    make(chan struct{}),
		}
		g.calls[key] = call
		go func() {
			val, err := fn(callCtx)
			call.val, call.err = val, err
			cancel()
			close(call.done)
			g.mu.Lock()
			if g.calls[key] == call {
				delete(g.calls, key)
			}
			g.mu.Unlock()
		}()
	} else {
		call.waiters++
	}
	g.mu.Unlock()

	select {
	case <-call.done:
		return call.val, call.err
	case <-ctx.Done():
		g.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			if g.calls[key] == call {
				delete(g.calls, key)
			}
			call.cancel()
		}
		g.mu.Unlock()
		var zero T
		return zero, ctx.Err()
	}
}

type gatewayCredentialCache struct {
	mu                 sync.RWMutex
	models             map[string]cachedCredentialModels
	meta               map[string]cachedCredentialMeta
	modelsGen          uint64
	metaGen            uint64
	credGen            map[string]uint64
	lastConfigKey      string
	lastStrongTag      string
	lastRuntimeRev     string
	writeSeq           uint64
	pendingReloadTag   string
	pendingReloadUntil time.Time
	modelsFlight       inflightGroup[[]AuthModel]
	metaFlight         inflightGroup[credentialMetaResult]
}

// credentialCacheStore holds ONLY non-secret catalog projections (advertised
// model IDs, sanitized credential-local aliases, and prefix) keyed by an
// opaque digest of (gateway base URL, management key) and credential name +
// modification watermark. Raw credential files, tokens, and keys never enter
// this cache.
type credentialCacheStore struct {
	mu       sync.Mutex
	gateways map[string]*gatewayCredentialCache
	now      func() time.Time
}

var defaultCredentialCache = newCredentialCacheStore()

func newCredentialCacheStore() *credentialCacheStore {
	return &credentialCacheStore{
		gateways: make(map[string]*gatewayCredentialCache),
		now:      time.Now,
	}
}

func (s *credentialCacheStore) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// gatewayCacheScope hashes the gateway URL and management key together so
// key rotation or an unauthorized client targeting the same URL can never
// observe a bucket populated under another management key.
func gatewayCacheScope(baseURL, managementKey string) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return ""
	}
	h := sha256.New()
	_, _ = h.Write([]byte(baseURL))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(managementKey))
	return hex.EncodeToString(h.Sum(nil))
}

func (s *credentialCacheStore) gateway(scope string, create bool) *gatewayCredentialCache {
	if scope == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	gw := s.gateways[scope]
	if gw != nil || !create {
		return gw
	}
	if len(s.gateways) >= maxCredentialCacheGateways {
		s.gateways = make(map[string]*gatewayCredentialCache)
	}
	gw = &gatewayCredentialCache{
		models:  make(map[string]cachedCredentialModels),
		meta:    make(map[string]cachedCredentialMeta),
		credGen: make(map[string]uint64),
	}
	s.gateways[scope] = gw
	return gw
}

// observeConfigETagIfSeq records the latest strong config ETag seen for scope
// when the read started at or after the latest configuration write.
// When the tag advances, stale cached credential models are retired immediately
// while credential-local file metadata (model_aliases/prefix) stays valid. If
// runtime revision tracking is active for the gateway, an external strong ETag
// transition also arms the post-write reload grace so pre-reload model lists
// are not cached under the new ETag before CPA applies the hot reload.
func (s *credentialCacheStore) observeConfigETagIfSeq(scope, etag string, observedAtSeq uint64) {
	etag = strings.TrimSpace(etag)
	if !IsStrongETag(etag) {
		return
	}
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	configKey := "etag:" + etag
	gw.mu.Lock()
	if observedAtSeq < gw.writeSeq {
		gw.mu.Unlock()
		return
	}
	if gw.lastStrongTag != "" && gw.lastStrongTag != etag {
		gw.modelsGen++
		clear(gw.models)
		if gw.lastRuntimeRev != "" {
			gw.pendingReloadTag = etag
			gw.pendingReloadUntil = s.clock().Add(configWriteReloadGrace)
		}
	}
	gw.lastStrongTag = etag
	gw.lastConfigKey = configKey
	gw.mu.Unlock()
}

func (s *credentialCacheStore) observeConfigKeyIfSeq(scope, configKey string, observedAtSeq uint64) {
	if strings.HasPrefix(configKey, "etag:") {
		s.observeConfigETagIfSeq(scope, strings.TrimPrefix(configKey, "etag:"), observedAtSeq)
		return
	}
	if configKey == "" {
		return
	}
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	gw.mu.Lock()
	if observedAtSeq < gw.writeSeq {
		gw.mu.Unlock()
		return
	}
	if gw.lastStrongTag == "" {
		if gw.lastConfigKey != "" && gw.lastConfigKey != configKey {
			gw.modelsGen++
			clear(gw.models)
		}
		gw.lastConfigKey = configKey
	}
	gw.mu.Unlock()
}

// runtimeReadSeq captures the gateway's config-write sequence before starting
// a config or runtime GET so a delayed response from an earlier read cannot
// overwrite the post-save ETag or clear a newer save's hot-reload grace window.
func (s *credentialCacheStore) runtimeReadSeq(scope string) uint64 {
	gw := s.gateway(scope, false)
	if gw == nil {
		return 0
	}
	gw.mu.RLock()
	seq := gw.writeSeq
	gw.mu.RUnlock()
	return seq
}

// observeRuntimeConfigRevision tracks CPA's applied runtime configuration
// fingerprint. Because stored config.yaml saves precede CPA's asynchronous hot
// reload, advancing the runtime fingerprint retires any pre-reload model entries
// cached under the already-saved ETag and ends the pending reload grace. Reads
// started before the latest config write (observedAtSeq < gw.writeSeq) are
// ignored completely so out-of-order responses cannot corrupt lastRuntimeRev
// or prematurely clear the grace window.
func (s *credentialCacheStore) observeRuntimeConfigRevision(scope, revision string, observedAtSeq uint64) {
	revision = strings.TrimSpace(revision)
	if revision == "" {
		return
	}
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	gw.mu.Lock()
	if observedAtSeq < gw.writeSeq {
		gw.mu.Unlock()
		return
	}
	if gw.lastRuntimeRev != "" && gw.lastRuntimeRev != revision {
		gw.modelsGen++
		clear(gw.models)
		gw.pendingReloadTag = ""
		gw.pendingReloadUntil = time.Time{}
	}
	gw.lastRuntimeRev = revision
	gw.mu.Unlock()
}

// invalidateModelsAfterConfigWrite retires cached and in-flight model lookups
// after a stored configuration write lands and defers caching under the saved
// ETag briefly while CPA's asynchronous runtime hot reload catches up.
func (s *credentialCacheStore) invalidateModelsAfterConfigWrite(scope, savedETag string) {
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	savedETag = strings.TrimSpace(savedETag)
	gw.mu.Lock()
	gw.modelsGen++
	gw.writeSeq++
	clear(gw.models)
	if IsStrongETag(savedETag) {
		gw.lastStrongTag = savedETag
		gw.lastConfigKey = "etag:" + savedETag
		gw.pendingReloadTag = savedETag
		gw.pendingReloadUntil = s.clock().Add(configWriteReloadGrace)
	}
	gw.mu.Unlock()
}

func (s *credentialCacheStore) invalidateCredential(scope string, names ...string) {
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	gw.mu.Lock()
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		gw.credGen[name]++
		delete(gw.models, name)
		delete(gw.meta, name)
	}
	gw.mu.Unlock()
}

func (s *credentialCacheStore) invalidateModels(scope string) {
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	gw.mu.Lock()
	gw.modelsGen++
	clear(gw.models)
	gw.mu.Unlock()
}

func (s *credentialCacheStore) invalidateAll(scope string) {
	gw := s.gateway(scope, false)
	if gw == nil {
		return
	}
	gw.mu.Lock()
	gw.modelsGen++
	gw.metaGen++
	clear(gw.models)
	clear(gw.meta)
	gw.pendingReloadTag = ""
	gw.pendingReloadUntil = time.Time{}
	gw.mu.Unlock()
}

func (s *credentialCacheStore) prune(scope string, live map[string]struct{}) {
	gw := s.gateway(scope, false)
	if gw == nil {
		return
	}
	gw.mu.Lock()
	for name := range gw.models {
		if _, ok := live[name]; !ok {
			delete(gw.models, name)
		}
	}
	for name := range gw.meta {
		if _, ok := live[name]; !ok {
			delete(gw.meta, name)
		}
	}
	prunedCredGen := false
	for name := range gw.credGen {
		if _, ok := live[name]; !ok {
			delete(gw.credGen, name)
			prunedCredGen = true
		}
	}
	if prunedCredGen {
		// Advance the shared generations when tombstones are removed so an
		// in-flight fetch captured before deletion (with credGen 0) cannot pass
		// the generation check after delete(gw.credGen, name) resets it to 0.
		gw.modelsGen++
		gw.metaGen++
	}
	gw.mu.Unlock()
}

func (s *credentialCacheStore) resolveModelsConfigKey(scope, explicitKey string) (string, bool) {
	if explicitKey != "" {
		return explicitKey, strings.HasPrefix(explicitKey, "etag:")
	}
	gw := s.gateway(scope, false)
	if gw == nil {
		return "", false
	}
	gw.mu.RLock()
	key := gw.lastConfigKey
	gw.mu.RUnlock()
	return key, strings.HasPrefix(key, "etag:")
}

func (s *credentialCacheStore) getModels(scope, name, watermark, configKey string) ([]AuthModel, bool) {
	gw := s.gateway(scope, false)
	if gw == nil {
		return nil, false
	}
	now := s.clock()
	gw.mu.RLock()
	entry, ok := gw.models[name]
	gw.mu.RUnlock()
	if !ok || entry.watermark != watermark || !now.Before(entry.expiresAt) {
		return nil, false
	}
	if configKey != "" && entry.configKey != configKey {
		return nil, false
	}
	return cloneAuthModels(entry.models), true
}

func (s *credentialCacheStore) putModelsIfGen(scope, name, watermark, configKey string, isStrongConfig bool, models []AuthModel, expectedModelsGen, expectedCredGen uint64) {
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	now := s.clock()
	baseTTL := credentialModelsUntaggedTTL
	if isStrongConfig {
		baseTTL = credentialModelsCacheTTL
	}
	expiresAt := now.Add(staggeredTTL(baseTTL, name))
	gw.mu.Lock()
	defer gw.mu.Unlock()
	// Discard stale results if any invalidation occurred while the fetch was in flight.
	if gw.modelsGen != expectedModelsGen || gw.credGen[name] != expectedCredGen {
		return
	}
	// Do not cache pre-reload models under a freshly written ETag while CPA's
	// async hot reload may still be pending.
	if gw.pendingReloadTag != "" {
		if now.Before(gw.pendingReloadUntil) && configKey == "etag:"+gw.pendingReloadTag {
			return
		}
		if !now.Before(gw.pendingReloadUntil) {
			gw.pendingReloadTag = ""
			gw.pendingReloadUntil = time.Time{}
		}
	}
	if len(gw.models) >= maxCredentialCacheEntries {
		clear(gw.models)
	}
	gw.models[name] = cachedCredentialModels{
		watermark: watermark,
		configKey: configKey,
		models:    cloneAuthModels(models),
		expiresAt: expiresAt,
	}
}

func (s *credentialCacheStore) getMeta(scope, name, watermark string) ([]OAuthModelAlias, string, bool) {
	gw := s.gateway(scope, false)
	if gw == nil {
		return nil, "", false
	}
	now := s.clock()
	gw.mu.RLock()
	entry, ok := gw.meta[name]
	gw.mu.RUnlock()
	if !ok || entry.watermark != watermark || !now.Before(entry.expiresAt) {
		return nil, "", false
	}
	return cloneOAuthModelAliases(entry.aliases), entry.prefix, true
}

func (s *credentialCacheStore) putMetaIfGen(scope, name, watermark string, aliases []OAuthModelAlias, prefix string, expectedMetaGen, expectedCredGen uint64) {
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	expiresAt := s.clock().Add(staggeredTTL(credentialMetaCacheTTL, name))
	gw.mu.Lock()
	defer gw.mu.Unlock()
	if gw.metaGen != expectedMetaGen || gw.credGen[name] != expectedCredGen {
		return
	}
	if len(gw.meta) >= maxCredentialCacheEntries {
		clear(gw.meta)
	}
	gw.meta[name] = cachedCredentialMeta{
		watermark: watermark,
		aliases:   cloneOAuthModelAliases(aliases),
		prefix:    prefix,
		expiresAt: expiresAt,
	}
}

// staggeredTTL adds deterministic per-credential jitter in [0, base/2) so a
// fleet loaded together at startup expires smoothly rather than in a burst.
func staggeredTTL(base time.Duration, key string) time.Duration {
	if base <= 0 {
		return 0
	}
	half := base / 2
	if half <= 0 {
		return base
	}
	sum := sha256.Sum256([]byte(key))
	offset := time.Duration(binary.LittleEndian.Uint64(sum[:8]) % uint64(half))
	return base + offset
}

func isMeaningfulJSONToken(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return false
	}
	switch string(trimmed) {
	case "null", `""`, "0", "false", "{}", "[]":
		return false
	default:
		return true
	}
}

func canonicalJSONToken(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	return string(trimmed)
}

// hasCredentialFileWatermark reports whether CPA provided a modification
// timestamp for this credential. Entries without a watermark (such as sparse
// fixtures or runtime-only stubs) bypass cross-call caching so changes are
// never masked.
func hasCredentialFileWatermark(file AuthFile) bool {
	return isMeaningfulJSONToken(file.UpdatedAt) || isMeaningfulJSONToken(file.ModTime)
}

// HasVersionWatermark reports whether CPA provided a modification timestamp
// (updated_at or modtime) suitable for watermark-keyed catalog caching.
func (f AuthFile) HasVersionWatermark() bool {
	return hasCredentialFileWatermark(f)
}

func hashWatermarkFields(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		_, _ = h.Write([]byte(part))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func credentialMetaWatermark(file AuthFile) (string, bool) {
	if !hasCredentialFileWatermark(file) {
		return "", false
	}
	return hashWatermarkFields(
		"meta",
		strings.TrimSpace(file.Name),
		strings.TrimSpace(file.AuthIndex),
		strings.TrimSpace(file.Provider),
		strings.TrimSpace(file.Type),
		strings.TrimSpace(file.Prefix),
		canonicalJSONToken(file.CreatedAt),
		canonicalJSONToken(file.UpdatedAt),
		canonicalJSONToken(file.ModTime),
	), true
}

func credentialModelsWatermark(file AuthFile) (string, bool) {
	if !hasCredentialFileWatermark(file) {
		return "", false
	}
	return hashWatermarkFields(
		"models",
		strings.TrimSpace(file.Name),
		strings.TrimSpace(file.AuthIndex),
		strings.TrimSpace(file.Provider),
		strings.TrimSpace(file.Type),
		strings.TrimSpace(file.OAuthProvider),
		strings.TrimSpace(file.Prefix),
		strings.TrimSpace(file.AccountType),
		strings.TrimSpace(file.OrganizationType),
		strings.TrimSpace(file.RateLimitTier),
		canonicalJSONToken(file.CreatedAt),
		canonicalJSONToken(file.UpdatedAt),
		canonicalJSONToken(file.ModTime),
		canonicalJSONToken(file.LastRefresh),
	), true
}

func oauthAliasesConfigKey(meta ResponseMeta, aliases map[string][]OAuthModelAlias) string {
	if etag := strings.TrimSpace(meta.Header.Get("ETag")); IsStrongETag(etag) {
		return "etag:" + etag
	}
	h := sha256.New()
	providers := make([]string, 0, len(aliases))
	for provider := range aliases {
		providers = append(providers, provider)
	}
	sort.Strings(providers)
	for _, provider := range providers {
		_, _ = h.Write([]byte(provider))
		_, _ = h.Write([]byte{1})
		for _, rule := range aliases[provider] {
			_, _ = h.Write([]byte(rule.Name))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(rule.Alias))
			_, _ = h.Write([]byte{0})
			if rule.Fork {
				_, _ = h.Write([]byte{'1'})
			} else {
				_, _ = h.Write([]byte{'0'})
			}
			if rule.ForceMapping {
				_, _ = h.Write([]byte{'1'})
			} else {
				_, _ = h.Write([]byte{'0'})
			}
			if rule.OpenAPI != nil {
				if *rule.OpenAPI {
					_, _ = h.Write([]byte{'T'})
				} else {
					_, _ = h.Write([]byte{'F'})
				}
			}
			_, _ = h.Write([]byte{2})
		}
	}
	return "aliases:" + hex.EncodeToString(h.Sum(nil))
}

func cloneAuthModels(src []AuthModel) []AuthModel {
	if src == nil {
		return nil
	}
	return slices.Clone(src)
}

func cloneOAuthModelAliases(src []OAuthModelAlias) []OAuthModelAlias {
	if src == nil {
		return nil
	}
	out := make([]OAuthModelAlias, len(src))
	for i, item := range src {
		out[i] = item
		if item.OpenAPI != nil {
			flag := *item.OpenAPI
			out[i].OpenAPI = &flag
		}
	}
	return out
}

func (c *Client) credentialCache() *credentialCacheStore {
	if c != nil && c.credCache != nil {
		return c.credCache
	}
	return defaultCredentialCache
}

func (c *Client) cacheScope() string {
	if c == nil {
		return ""
	}
	return gatewayCacheScope(c.baseURL, c.management)
}

func (c *Client) observeConfigETagIfSeq(etag string, observedAtSeq uint64) {
	if c == nil {
		return
	}
	c.credentialCache().observeConfigETagIfSeq(c.cacheScope(), etag, observedAtSeq)
}

func (c *Client) runtimeConfigReadSeq() uint64 {
	if c == nil {
		return 0
	}
	return c.credentialCache().runtimeReadSeq(c.cacheScope())
}

func (c *Client) observeRuntimeConfigRevision(revision string, observedAtSeq uint64) {
	if c == nil {
		return
	}
	c.credentialCache().observeRuntimeConfigRevision(c.cacheScope(), revision, observedAtSeq)
}

func (c *Client) invalidateCredentialCache(names ...string) {
	if c == nil {
		return
	}
	c.credentialCache().invalidateCredential(c.cacheScope(), names...)
}

func (c *Client) invalidateCredentialModelsCache() {
	if c == nil {
		return
	}
	c.credentialCache().invalidateModels(c.cacheScope())
}

func (c *Client) invalidateCredentialModelsAfterConfigWrite(savedETag string) {
	if c == nil {
		return
	}
	c.credentialCache().invalidateModelsAfterConfigWrite(c.cacheScope(), savedETag)
}

func (c *Client) invalidateAllCredentialCache() {
	if c == nil {
		return
	}
	c.credentialCache().invalidateAll(c.cacheScope())
}

// cachedAuthFileModels returns the model list for file, reusing the
// watermark-keyed cache when CPA provided a file modification watermark and
// deduplicating concurrent in-flight fetches within the same invalidation
// generation.
func (c *Client) cachedAuthFileModels(ctx context.Context, file AuthFile, explicitConfigKey string) ([]AuthModel, bool, error) {
	name := strings.TrimSpace(file.Name)
	if name == "" {
		return nil, false, nil
	}
	watermark, cacheable := credentialModelsWatermark(file)
	if !cacheable {
		models, err := c.AuthFileModels(ctx, name)
		return models, false, err
	}
	store := c.credentialCache()
	scope := c.cacheScope()
	configKey, isStrongConfig := store.resolveModelsConfigKey(scope, explicitConfigKey)
	gw := store.gateway(scope, true)
	now := store.clock()
	gw.mu.RLock()
	if entry, ok := gw.models[name]; ok && entry.watermark == watermark && now.Before(entry.expiresAt) && (configKey == "" || entry.configKey == configKey) {
		cached := cloneAuthModels(entry.models)
		gw.mu.RUnlock()
		return cached, true, nil
	}
	mGen := gw.modelsGen
	cGen := gw.credGen[name]
	gw.mu.RUnlock()

	flightKey := name + "\x00" + watermark + "\x00" + configKey + "\x00" + strconv.FormatUint(mGen, 10) + ":" + strconv.FormatUint(cGen, 10)
	models, err := gw.modelsFlight.Do(ctx, flightKey, func(callCtx context.Context) ([]AuthModel, error) {
		if cached, ok := store.getModels(scope, name, watermark, configKey); ok {
			return cached, nil
		}
		fetched, fetchErr := c.AuthFileModels(callCtx, name)
		if fetchErr != nil {
			return nil, fetchErr
		}
		store.putModelsIfGen(scope, name, watermark, configKey, isStrongConfig, fetched, mGen, cGen)
		return fetched, nil
	})
	if err != nil {
		return nil, false, err
	}
	return cloneAuthModels(models), false, nil
}

// cachedCredentialCatalogMeta returns credential-local aliases and prefix for
// file, reusing the watermark-keyed cache when CPA provided a file modification
// watermark and deduplicating concurrent in-flight downloads within the same
// invalidation generation.
func (c *Client) cachedCredentialCatalogMeta(ctx context.Context, file AuthFile) ([]OAuthModelAlias, string, bool, error) {
	name := strings.TrimSpace(file.Name)
	if name == "" {
		return nil, "", false, nil
	}
	watermark, cacheable := credentialMetaWatermark(file)
	if !cacheable {
		aliases, prefix, err := c.credentialCatalogMeta(ctx, name)
		return aliases, prefix, false, err
	}
	store := c.credentialCache()
	scope := c.cacheScope()
	gw := store.gateway(scope, true)
	now := store.clock()
	gw.mu.RLock()
	if entry, ok := gw.meta[name]; ok && entry.watermark == watermark && now.Before(entry.expiresAt) {
		aliases, prefix := cloneOAuthModelAliases(entry.aliases), entry.prefix
		gw.mu.RUnlock()
		return aliases, prefix, true, nil
	}
	metaGen := gw.metaGen
	cGen := gw.credGen[name]
	gw.mu.RUnlock()

	flightKey := name + "\x00" + watermark + "\x00" + strconv.FormatUint(metaGen, 10) + ":" + strconv.FormatUint(cGen, 10)
	res, err := gw.metaFlight.Do(ctx, flightKey, func(callCtx context.Context) (credentialMetaResult, error) {
		if aliases, prefix, ok := store.getMeta(scope, name, watermark); ok {
			return credentialMetaResult{aliases: aliases, prefix: prefix}, nil
		}
		aliases, prefix, fetchErr := c.credentialCatalogMeta(callCtx, name)
		if fetchErr != nil {
			return credentialMetaResult{}, fetchErr
		}
		store.putMetaIfGen(scope, name, watermark, aliases, prefix, metaGen, cGen)
		return credentialMetaResult{aliases: aliases, prefix: prefix}, nil
	})
	if err != nil {
		return nil, "", false, err
	}
	return cloneOAuthModelAliases(res.aliases), res.prefix, false, nil
}

// AuthFileModelsForFile reads a credential's model list using the per-gateway
// watermark cache when CPA reported a modification timestamp for file.
func (c *Client) AuthFileModelsForFile(ctx context.Context, file AuthFile) ([]AuthModel, error) {
	if c == nil {
		return nil, errors.New("CPA client is not initialized")
	}
	models, _, err := c.cachedAuthFileModels(ctx, file, "")
	return models, err
}

// CredentialModelAliasesForFile reads a credential's local alias rules using
// the per-gateway watermark cache when CPA reported a modification timestamp.
func (c *Client) CredentialModelAliasesForFile(ctx context.Context, file AuthFile) ([]OAuthModelAlias, error) {
	if c == nil {
		return nil, errors.New("CPA client is not initialized")
	}
	aliases, _, _, err := c.cachedCredentialCatalogMeta(ctx, file)
	return aliases, err
}
