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
	// aliases, prefix, and User-Agent override (parsed from /credentials/download)
	// are reused. Staggered jitter spreads refreshes over [60m, 90m).
	credentialMetaCacheTTL = 60 * time.Minute
	// configWriteReloadGrace bounds how long a newly written or changed strong
	// config ETag defers caching /credentials/models while CPA's asynchronous
	// hot reload updates its runtime model registry.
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
	userAgent string
	expiresAt time.Time
}

type credentialMetaResult struct {
	aliases   []OAuthModelAlias
	prefix    string
	userAgent string
}

type authFilesFetchResult struct {
	response AuthFilesResponse
	meta     ResponseMeta
}

type configViewFetchResult struct {
	view map[string]any
	meta ResponseMeta
}

type configYAMLFetchResult struct {
	yaml string
	meta ResponseMeta
}

type apiKeyUsageFetchResult struct {
	usage APIKeyUsageResponse
	meta  ResponseMeta
}

type modelDefsFetchResult struct {
	models    []AuthModel
	available bool
}

type freshAuthFilesContextKey struct{}

// WithFreshAuthFiles marks ctx so AuthFiles and AuthFilesWithMeta bypass any
// pre-existing in-flight /v8/management/credentials read and start a new
// request strictly after this call (used for post-download TOCTOU checks,
// targeted lookups, and write-gate verification).
func WithFreshAuthFiles(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, freshAuthFilesContextKey{}, true)
}

func isFreshAuthFilesRequested(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	fresh, _ := ctx.Value(freshAuthFilesContextKey{}).(bool)
	return fresh
}

type freshConfigContextKey struct{}

// WithFreshConfig marks ctx so ConfigView and ConfigYAMLWithMeta bypass any
// pre-existing in-flight flight and issue a fresh read strictly after this call.
func WithFreshConfig(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, freshConfigContextKey{}, true)
}

func isFreshConfigRequested(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	fresh, _ := ctx.Value(freshConfigContextKey{}).(bool)
	return fresh
}

func cloneResponseMeta(meta ResponseMeta) ResponseMeta {
	return ResponseMeta{
		StatusCode: meta.StatusCode,
		Header:     meta.Header.Clone(),
		Duration:   meta.Duration,
	}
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
	val, _, err := g.DoShared(ctx, key, fn)
	return val, err
}

// DoShared runs fn once per concurrent key, returning shared=true when this
// caller joined an already-running flight instead of initiating it.
func (g *inflightGroup[T]) DoShared(ctx context.Context, key string, fn func(context.Context) (T, error)) (T, bool, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, false, err
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*inflightCall[T])
	}
	call, ok := g.calls[key]
	shared := ok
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
		return call.val, shared, call.err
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
		return zero, shared, ctx.Err()
	}
}

type gatewayCredentialCache struct {
	mu                      sync.RWMutex
	models                  map[string]cachedCredentialModels
	meta                    map[string]cachedCredentialMeta
	modelsGen               uint64
	metaGen                 uint64
	authFilesGen            uint64 // guarded by credentialCacheStore.mu
	credGen                 map[string]uint64
	lastConfigKey           string
	lastStrongTag           string
	lastStrongTagAt         time.Time
	hasStrongConfigViewETag bool
	writeSeq                uint64
	pendingReloadTag        string
	pendingReloadUntil      time.Time
	observedServerID        string
	observedVersion         string
	observedBuildDate       string
	modelsFlight            inflightGroup[[]AuthModel]
	metaFlight              inflightGroup[credentialMetaResult]
	authFilesFlight         inflightGroup[authFilesFetchResult]
	configViewFlight        inflightGroup[configViewFetchResult]
	configYAMLFlight        inflightGroup[configYAMLFetchResult]
	pluginListFlight        inflightGroup[PluginList]
	apiKeyUsageFlight       inflightGroup[apiKeyUsageFetchResult]
	modelDefsFlight         inflightGroup[modelDefsFetchResult]
}

// credentialCacheStore holds ONLY non-secret catalog projections (advertised
// model IDs, sanitized credential-local aliases, prefix, and sanitized
// User-Agent header override) keyed by an opaque digest of (gateway base URL,
// management key) and credential name + modification watermark. Raw credential
// files, tokens, keys, and all other headers never enter this cache.
type credentialCacheStore struct {
	mu                sync.Mutex
	gateways          map[string]*gatewayCredentialCache
	authFilesSeq      uint64
	authFilesEvictGen uint64
	now               func() time.Time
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
	return s.gatewayLocked(scope, create)
}

func (s *credentialCacheStore) gatewayLocked(scope string, create bool) *gatewayCredentialCache {
	gw := s.gateways[scope]
	if gw != nil || !create {
		return gw
	}
	if len(s.gateways) >= maxCredentialCacheGateways {
		s.gateways = make(map[string]*gatewayCredentialCache)
		s.authFilesSeq++
		s.authFilesEvictGen = s.authFilesSeq
	}
	gw = &gatewayCredentialCache{
		models:       make(map[string]cachedCredentialModels),
		meta:         make(map[string]cachedCredentialMeta),
		credGen:      make(map[string]uint64),
		authFilesGen: s.authFilesEvictGen,
	}
	s.gateways[scope] = gw
	return gw
}

func (s *credentialCacheStore) gatewayAndAuthFilesGen(scope string) (*gatewayCredentialCache, uint64) {
	if scope == "" {
		return nil, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	gw := s.gatewayLocked(scope, true)
	return gw, gw.authFilesGen
}

func (s *credentialCacheStore) advanceAuthFilesGenLocked(scope string) {
	gw := s.gatewayLocked(scope, true)
	if gw == nil {
		return
	}
	s.authFilesSeq++
	gw.authFilesGen = s.authFilesSeq
}

// observeConfigETagIfSeq records the latest strong config ETag seen for scope
// when the read started at or after the latest configuration write.
// When the tag advances, stale cached credential models are retired immediately
// and a short time-bounded reload grace defers re-caching while CPA applies the
// asynchronous hot reload; credential-local file metadata stays valid.
func (s *credentialCacheStore) observeConfigETagIfSeq(scope, etag string, observedAtSeq uint64) bool {
	etag = strings.TrimSpace(etag)
	if !IsStrongETag(etag) {
		return false
	}
	gw := s.gateway(scope, true)
	if gw == nil {
		return false
	}
	configKey := "etag:" + etag
	gw.mu.Lock()
	if observedAtSeq < gw.writeSeq {
		gw.mu.Unlock()
		return false
	}
	if gw.lastStrongTag != "" && gw.lastStrongTag != etag {
		gw.modelsGen++
		clear(gw.models)
		gw.pendingReloadTag = etag
		gw.pendingReloadUntil = s.clock().Add(configWriteReloadGrace)
	}
	gw.lastStrongTag = etag
	gw.lastStrongTagAt = s.clock()
	gw.lastConfigKey = configKey
	gw.mu.Unlock()
	return true
}

func (s *credentialCacheStore) lastObservedConfigETag(scope string) (string, time.Time) {
	gw := s.gateway(scope, false)
	if gw == nil {
		return "", time.Time{}
	}
	gw.mu.RLock()
	tag, at := gw.lastStrongTag, gw.lastStrongTagAt
	gw.mu.RUnlock()
	return tag, at
}

func (s *credentialCacheStore) markStrongConfigViewETag(scope, etag string) {
	if !IsStrongETag(etag) {
		return
	}
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	gw.mu.Lock()
	gw.hasStrongConfigViewETag = true
	gw.mu.Unlock()
}

func (s *credentialCacheStore) hasStrongConfigViewETag(scope string) bool {
	gw := s.gateway(scope, false)
	if gw == nil {
		return false
	}
	gw.mu.RLock()
	ok := gw.hasStrongConfigViewETag
	gw.mu.RUnlock()
	return ok
}

func (s *credentialCacheStore) modelsGeneration(scope string) uint64 {
	gw := s.gateway(scope, false)
	if gw == nil {
		return 0
	}
	gw.mu.RLock()
	gen := gw.modelsGen
	gw.mu.RUnlock()
	return gen
}

// notifyCPAReloadCompleted is called when CPA emits a real-time RESP
// {"refresh":true} control frame after completing a reload or auth-file
// mutation. Because CPA's refresh frame carries no config revision or ETag, it
// invalidates cached credential models and auth-file listings immediately
// without lifting an active bounded post-write reload grace window.
func (s *credentialCacheStore) notifyCPAReloadCompleted(scope string) {
	if scope == "" {
		return
	}
	s.mu.Lock()
	gw := s.gatewayLocked(scope, true)
	s.authFilesSeq++
	gw.authFilesGen = s.authFilesSeq
	s.mu.Unlock()

	gw.mu.Lock()
	gw.modelsGen++
	clear(gw.models)
	gw.lastStrongTagAt = time.Time{}
	gw.mu.Unlock()
}

func (s *credentialCacheStore) observeGatewayHeaders(scope string, headers map[string][]string) {
	if scope == "" || headers == nil {
		return
	}
	serverID := SafeServerIDHeader(headers)
	version := firstHeaderValue(headers, "X-Cpa-Version", "X-Server-Version")
	buildDate := firstHeaderValue(headers, "X-Cpa-Build-Date", "X-Server-Build-Date")
	if serverID == "" && version == "" && buildDate == "" {
		return
	}
	gw := s.gateway(scope, true)
	if gw == nil {
		return
	}
	gw.mu.Lock()
	if serverID != "" {
		gw.observedServerID = serverID
	}
	if version != "" {
		gw.observedVersion = version
	}
	if buildDate != "" {
		gw.observedBuildDate = buildDate
	}
	gw.mu.Unlock()
}

func firstHeaderValue(headers map[string][]string, keys ...string) string {
	for _, k := range keys {
		if vals := headers[k]; len(vals) > 0 {
			if trimmed := strings.TrimSpace(vals[0]); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func (s *credentialCacheStore) observedGatewayMeta(scope string) (version, buildDate, serverID string) {
	gw := s.gateway(scope, false)
	if gw == nil {
		return "", "", ""
	}
	gw.mu.RLock()
	version, buildDate, serverID = gw.observedVersion, gw.observedBuildDate, gw.observedServerID
	gw.mu.RUnlock()
	return version, buildDate, serverID
}

// observeConfigKeyIfSeq records a config cache key when observedAtSeq has not
// been superseded by a newer write, reporting whether observedAtSeq is still
// current.
func (s *credentialCacheStore) observeConfigKeyIfSeq(scope, configKey string, observedAtSeq uint64) bool {
	if strings.HasPrefix(configKey, "etag:") {
		return s.observeConfigETagIfSeq(scope, strings.TrimPrefix(configKey, "etag:"), observedAtSeq)
	}
	if configKey == "" {
		return false
	}
	gw := s.gateway(scope, true)
	if gw == nil {
		return false
	}
	gw.mu.Lock()
	if observedAtSeq < gw.writeSeq {
		gw.mu.Unlock()
		return false
	}
	if gw.lastStrongTag == "" {
		if gw.lastConfigKey != "" && gw.lastConfigKey != configKey {
			gw.modelsGen++
			clear(gw.models)
		}
		gw.lastConfigKey = configKey
	}
	gw.mu.Unlock()
	return true
}

// configReadSeq captures the gateway's config-write sequence before starting
// a config GET so a delayed response from an earlier read cannot overwrite a
// newer save's strong ETag.
func (s *credentialCacheStore) configReadSeq(scope string) uint64 {
	gw := s.gateway(scope, false)
	if gw == nil {
		return 0
	}
	gw.mu.RLock()
	seq := gw.writeSeq
	gw.mu.RUnlock()
	return seq
}

// invalidateModelsAfterConfigWrite retires cached and in-flight model lookups
// after a stored configuration write lands and defers caching briefly while
// CPA's asynchronous hot reload updates its runtime model registry.
func (s *credentialCacheStore) invalidateModelsAfterConfigWrite(scope, savedETag string) {
	if scope == "" {
		return
	}
	s.mu.Lock()
	gw := s.gatewayLocked(scope, true)
	s.authFilesSeq++
	gw.authFilesGen = s.authFilesSeq
	s.mu.Unlock()

	savedETag = strings.TrimSpace(savedETag)
	gw.mu.Lock()
	gw.modelsGen++
	gw.writeSeq++
	clear(gw.models)
	if IsStrongETag(savedETag) {
		gw.lastStrongTag = savedETag
		gw.lastStrongTagAt = time.Time{}
		gw.lastConfigKey = "etag:" + savedETag
		gw.pendingReloadTag = savedETag
		gw.pendingReloadUntil = s.clock().Add(configWriteReloadGrace)
	}
	gw.mu.Unlock()
}

func (s *credentialCacheStore) invalidateCredential(scope string, names ...string) {
	if scope == "" {
		return
	}
	s.mu.Lock()
	gw := s.gatewayLocked(scope, true)
	s.authFilesSeq++
	gw.authFilesGen = s.authFilesSeq
	s.mu.Unlock()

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

func (s *credentialCacheStore) invalidateAuthFiles(scope string) {
	if scope == "" {
		return
	}
	s.mu.Lock()
	s.advanceAuthFilesGenLocked(scope)
	s.mu.Unlock()
}

func (s *credentialCacheStore) authFilesGeneration(scope string) uint64 {
	if scope == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if gw := s.gateways[scope]; gw != nil {
		return gw.authFilesGen
	}
	return s.authFilesEvictGen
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
	if scope == "" {
		return
	}
	s.mu.Lock()
	gw := s.gateways[scope]
	if gw != nil {
		s.authFilesSeq++
		gw.authFilesGen = s.authFilesSeq
	}
	s.mu.Unlock()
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
	gw.lastStrongTagAt = time.Time{}
	gw.hasStrongConfigViewETag = false
	gw.observedServerID = ""
	gw.observedVersion = ""
	gw.observedBuildDate = ""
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
	// Do not cache pre-reload models under a freshly written or changed strong
	// ETag while CPA's asynchronous hot reload may still be catching up.
	if gw.pendingReloadTag != "" {
		if now.Before(gw.pendingReloadUntil) {
			return
		}
		gw.pendingReloadTag = ""
		gw.pendingReloadUntil = time.Time{}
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

func (s *credentialCacheStore) getMeta(scope, name, watermark string) (credentialMetaResult, bool) {
	gw := s.gateway(scope, false)
	if gw == nil {
		return credentialMetaResult{}, false
	}
	now := s.clock()
	gw.mu.RLock()
	entry, ok := gw.meta[name]
	gw.mu.RUnlock()
	if !ok || entry.watermark != watermark || !now.Before(entry.expiresAt) {
		return credentialMetaResult{}, false
	}
	return credentialMetaResult{
		aliases:   cloneOAuthModelAliases(entry.aliases),
		prefix:    entry.prefix,
		userAgent: entry.userAgent,
	}, true
}

func (s *credentialCacheStore) putMetaIfGen(scope, name, watermark string, meta credentialMetaResult, expectedMetaGen, expectedCredGen uint64) {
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
		aliases:   cloneOAuthModelAliases(meta.aliases),
		prefix:    meta.prefix,
		userAgent: meta.userAgent,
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
		file.SafeLastRefresh(),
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
	if c.cacheScopeVal != "" {
		return c.cacheScopeVal
	}
	return gatewayCacheScope(c.baseURL, c.management)
}

func (c *Client) observeGatewayHeaders(headers map[string][]string) {
	if c == nil {
		return
	}
	c.credentialCache().observeGatewayHeaders(c.cacheScope(), headers)
}

// ObservedServerID returns the last valid X-CPA-SERVER-ID observed on an
// authenticated 2xx /v8/management/* response for this client's gateway and
// management credential, or "" if none has been observed yet.
func (c *Client) ObservedServerID() string {
	if c == nil {
		return ""
	}
	_, _, id := c.credentialCache().observedGatewayMeta(c.cacheScope())
	return id
}

// ObservedGatewayMeta returns the last non-secret X-CPA-Version,
// X-CPA-Build-Date, and X-CPA-SERVER-ID headers passively harvested from
// authenticated 2xx /v8/management/* responses.
func (c *Client) ObservedGatewayMeta() (version, buildDate, serverID string) {
	if c == nil {
		return "", "", ""
	}
	return c.credentialCache().observedGatewayMeta(c.cacheScope())
}

// LastObservedConfigETag returns the most recent strong configuration ETag and
// timestamp recorded on any authenticated config read for this gateway scope.
func (c *Client) LastObservedConfigETag() (string, time.Time) {
	if c == nil {
		return "", time.Time{}
	}
	return c.credentialCache().lastObservedConfigETag(c.cacheScope())
}

// HasStrongConfigViewETag reports whether this gateway has been observed to
// attach strong ETags to JSON /v8/management/config or config-version reads
// (as real CPA v8.0.31+ always does), allowing callers to fetch /config and
// /config.yaml in parallel and verify cross-request consistency by ETag alone.
func (c *Client) HasStrongConfigViewETag() bool {
	if c == nil {
		return false
	}
	return c.credentialCache().hasStrongConfigViewETag(c.cacheScope())
}

func (c *Client) markStrongConfigViewETag(etag string) {
	if c == nil {
		return
	}
	c.credentialCache().markStrongConfigViewETag(c.cacheScope(), etag)
}

// NotifyCPAReloadCompleted signals that CPA emitted a real-time RESP refresh
// frame after completing a config/credential reload, closing any pending reload
// grace window and advancing read cache generations.
func (c *Client) NotifyCPAReloadCompleted() {
	if c == nil {
		return
	}
	c.credentialCache().notifyCPAReloadCompleted(c.cacheScope())
}

// CacheScope returns an opaque SHA-256 digest of (baseURL, managementKey) so
// callers outside this package can scope secret-free caches per gateway and
// management credential without reading the secret itself.
func (c *Client) CacheScope() string {
	return c.cacheScope()
}

// AuthFilesCacheGen returns the monotonic invalidation generation for
// /v8/management/credentials under this client's gateway+key scope. It
// advances on every credential, OAuth, cooldown, config, or auth-error
// invalidation recorded by any Client targeting the same scope.
func (c *Client) AuthFilesCacheGen() uint64 {
	if c == nil {
		return 0
	}
	return c.credentialCache().authFilesGeneration(c.cacheScope())
}

func (c *Client) invalidateAuthFilesCache() {
	if c == nil {
		return
	}
	c.credentialCache().invalidateAuthFiles(c.cacheScope())
}

func (c *Client) observeConfigETagIfSeq(etag string, observedAtSeq uint64) {
	if c == nil {
		return
	}
	c.credentialCache().observeConfigETagIfSeq(c.cacheScope(), etag, observedAtSeq)
}

func (c *Client) configReadSeq() uint64 {
	if c == nil {
		return 0
	}
	return c.credentialCache().configReadSeq(c.cacheScope())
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
	gw := store.gateway(scope, true)
	if gw == nil {
		models, err := c.AuthFileModels(ctx, name)
		return models, false, err
	}
	now := store.clock()
	gw.mu.RLock()
	configKey := explicitConfigKey
	if configKey == "" {
		configKey = gw.lastConfigKey
	}
	isStrongConfig := strings.HasPrefix(configKey, "etag:")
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

// cachedCredentialCatalogMeta returns credential-local aliases, prefix, and
// sanitized User-Agent override for file, reusing the watermark-keyed cache
// when CPA provided a file modification watermark and deduplicating concurrent
// in-flight downloads within the same invalidation generation.
func (c *Client) cachedCredentialCatalogMeta(ctx context.Context, file AuthFile) (credentialMetaResult, bool, error) {
	name := strings.TrimSpace(file.Name)
	if name == "" {
		return credentialMetaResult{}, false, nil
	}
	watermark, cacheable := credentialMetaWatermark(file)
	if !cacheable {
		meta, err := c.credentialCatalogMeta(ctx, name)
		return meta, false, err
	}
	store := c.credentialCache()
	scope := c.cacheScope()
	gw := store.gateway(scope, true)
	if gw == nil {
		meta, err := c.credentialCatalogMeta(ctx, name)
		return meta, false, err
	}
	now := store.clock()
	gw.mu.RLock()
	if entry, ok := gw.meta[name]; ok && entry.watermark == watermark && now.Before(entry.expiresAt) {
		meta := credentialMetaResult{
			aliases:   cloneOAuthModelAliases(entry.aliases),
			prefix:    entry.prefix,
			userAgent: entry.userAgent,
		}
		gw.mu.RUnlock()
		return meta, true, nil
	}
	metaGen := gw.metaGen
	cGen := gw.credGen[name]
	gw.mu.RUnlock()

	flightKey := name + "\x00" + watermark + "\x00" + strconv.FormatUint(metaGen, 10) + ":" + strconv.FormatUint(cGen, 10)
	res, err := gw.metaFlight.Do(ctx, flightKey, func(callCtx context.Context) (credentialMetaResult, error) {
		if meta, ok := store.getMeta(scope, name, watermark); ok {
			return meta, nil
		}
		meta, fetchErr := c.credentialCatalogMeta(callCtx, name)
		if fetchErr != nil {
			return credentialMetaResult{}, fetchErr
		}
		store.putMetaIfGen(scope, name, watermark, meta, metaGen, cGen)
		return meta, nil
	})
	if err != nil {
		return credentialMetaResult{}, false, err
	}
	res.aliases = cloneOAuthModelAliases(res.aliases)
	return res, false, nil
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
	meta, _, err := c.cachedCredentialCatalogMeta(ctx, file)
	return meta.aliases, err
}

// CredentialUserAgentForFile reads a credential's sanitized User-Agent header
// override (from the stored file's "headers" map) using the per-gateway
// watermark cache when CPA reported a modification timestamp.
func (c *Client) CredentialUserAgentForFile(ctx context.Context, file AuthFile) (string, error) {
	if c == nil {
		return "", errors.New("CPA client is not initialized")
	}
	if file.RuntimeOnly || strings.TrimSpace(file.Name) == "" {
		return "", nil
	}
	meta, _, err := c.cachedCredentialCatalogMeta(ctx, file)
	if err != nil {
		return "", err
	}
	return meta.userAgent, nil
}
