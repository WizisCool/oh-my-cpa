package api

import (
	"cmp"
	"container/list"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

const (
	analyticsCacheEnvVar = "OMCPA_ANALYTICS_CACHE"

	analyticsResponseMaxEntries    = 512
	analyticsResponseMaxBytes      = 32 << 20 // 32 MiB
	analyticsResponseMaxEntryBytes = 16 << 20 // 16 MiB (fits one 60k-row Insights cube, bounds cache at 32 MiB)
	analyticsSegmentMaxEntries     = 1024
	analyticsSegmentMaxBytes       = 32 << 20 // 32 MiB
	analyticsSegmentMaxEntryBytes  = 4 << 20  // 4 MiB

	analyticsSealedTTL  = 30 * time.Minute
	analyticsSlidingTTL = 10 * time.Minute

	// analyticsMaxVerifyDelta bounds how many newly inserted events we probe with
	// MinUsageEventTimestampAfterID when checking whether a sealed historical
	// segment was untouched by live appends.
	analyticsMaxVerifyDelta int64 = 2048

	analyticsSummaryLogEvery uint64 = 250
)

// AnalyticsCacheStats exposes atomic observability metrics for the server-side
// analytics cache. It never contains request parameters, keys, or credentials.
type AnalyticsCacheStats struct {
	Enabled     bool    `json:"enabled"`
	Hits        uint64  `json:"hits"`
	Misses      uint64  `json:"misses"`
	SealedHits  uint64  `json:"sealed_hits"`
	PartialHits uint64  `json:"partial_hits"`
	SegmentHits uint64  `json:"segment_hits"`
	NotModified uint64  `json:"not_modified"`
	Bypassed    uint64  `json:"bypassed"`
	Evictions   uint64  `json:"evictions"`
	Entries     int     `json:"entries"`
	Bytes       int64   `json:"bytes"`
	HitRatio    float64 `json:"hit_ratio"`
}

type analyticsCache struct {
	secret [32]byte
	// override: 0 = defer to OMCPA_ANALYTICS_CACHE env var, 1 = forced on, -1 = forced off.
	override atomic.Int32

	responses *analyticsLRU
	segments  *analyticsLRU

	hits        atomic.Uint64
	misses      atomic.Uint64
	sealedHits  atomic.Uint64
	partialHits atomic.Uint64
	segmentHits atomic.Uint64
	notModified atomic.Uint64
	bypassed    atomic.Uint64
	evictions   atomic.Uint64
	observed    atomic.Uint64
	warnedEnv   atomic.Pointer[string]
}

func newAnalyticsCache() *analyticsCache {
	c := &analyticsCache{}
	if _, err := rand.Read(c.secret[:]); err != nil {
		sum := sha256.Sum256([]byte(fmt.Sprintf("omc-analytics-cache-%d", time.Now().UnixNano())))
		c.secret = sum
	}
	onEvict := func() { c.evictions.Add(1) }
	c.responses = newAnalyticsLRU(analyticsResponseMaxEntries, analyticsResponseMaxBytes, analyticsResponseMaxEntryBytes, onEvict)
	c.segments = newAnalyticsLRU(analyticsSegmentMaxEntries, analyticsSegmentMaxBytes, analyticsSegmentMaxEntryBytes, onEvict)
	return c
}

func parseAnalyticsCacheEnv() (enabled bool, invalidRaw string) {
	raw, exists := os.LookupEnv(analyticsCacheEnvVar)
	if !exists {
		return true, ""
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "1", "true", "on", "yes", "enabled":
		return true, ""
	case "0", "false", "off", "no", "disabled":
		return false, ""
	default:
		return true, raw
	}
}

func (c *analyticsCache) isEnabled(logger *slog.Logger) bool {
	if c == nil {
		return false
	}
	switch c.override.Load() {
	case 1:
		return true
	case -1:
		return false
	default:
		enabled, invalidRaw := parseAnalyticsCacheEnv()
		if invalidRaw != "" {
			prev := c.warnedEnv.Load()
			if prev == nil || *prev != invalidRaw {
				rawCopy := invalidRaw
				c.warnedEnv.Store(&rawCopy)
				l := logger
				if l == nil {
					l = slog.Default()
				}
				l.Warn("unrecognized analytics cache toggle; defaulting to enabled",
					"env", analyticsCacheEnvVar,
					"value", invalidRaw,
				)
			}
		} else if c.warnedEnv.Load() != nil {
			c.warnedEnv.Store(nil)
		}
		return enabled
	}
}

func (c *analyticsCache) setEnabled(enabled bool) {
	if c == nil {
		return
	}
	if enabled {
		c.override.Store(1)
		return
	}
	c.override.Store(-1)
	c.responses.clear()
	c.segments.clear()
}

func (c *analyticsCache) stats(logger *slog.Logger) AnalyticsCacheStats {
	if c == nil {
		return AnalyticsCacheStats{}
	}
	hits := c.hits.Load()
	misses := c.misses.Load()
	partial := c.partialHits.Load()
	total := hits + partial + misses
	ratio := 0.0
	if total > 0 {
		ratio = float64(hits+partial) / float64(total)
	}
	respEntries, respBytes := c.responses.usage()
	segEntries, segBytes := c.segments.usage()
	return AnalyticsCacheStats{
		Enabled:     c.isEnabled(logger),
		Hits:        hits,
		Misses:      misses,
		SealedHits:  c.sealedHits.Load(),
		PartialHits: partial,
		SegmentHits: c.segmentHits.Load(),
		NotModified: c.notModified.Load(),
		Bypassed:    c.bypassed.Load(),
		Evictions:   c.evictions.Load(),
		Entries:     respEntries + segEntries,
		Bytes:       respBytes + segBytes,
		HitRatio:    ratio,
	}
}

// SetAnalyticsCacheEnabled explicitly enables or disables the server-side
// analytics cache on this Handler, overriding OMCPA_ANALYTICS_CACHE.
func (h *Handler) SetAnalyticsCacheEnabled(enabled bool) {
	if h == nil || h.analyticsCache == nil {
		return
	}
	h.analyticsCache.setEnabled(enabled)
}

// AnalyticsCacheStats returns a point-in-time snapshot of analytics cache
// counters and memory footprint.
func (h *Handler) AnalyticsCacheStats() AnalyticsCacheStats {
	if h == nil || h.analyticsCache == nil {
		return AnalyticsCacheStats{}
	}
	return h.analyticsCache.stats(h.logger)
}

// LogAnalyticsCacheStats emits a structured info summary of analytics cache
// hit rates and occupancy without any sensitive fields.
func (h *Handler) LogAnalyticsCacheStats() {
	if h == nil || h.logger == nil {
		return
	}
	st := h.AnalyticsCacheStats()
	h.logger.Info("analytics cache stats",
		"enabled", st.Enabled,
		"hits", st.Hits,
		"sealed_hits", st.SealedHits,
		"partial_hits", st.PartialHits,
		"segment_hits", st.SegmentHits,
		"misses", st.Misses,
		"not_modified", st.NotModified,
		"bypassed", st.Bypassed,
		"entries", st.Entries,
		"bytes", st.Bytes,
		"hit_ratio", st.HitRatio,
	)
}

func (h *Handler) analyticsCacheEnabled() bool {
	return h != nil && h.analyticsCache != nil && h.analyticsCache.isEnabled(h.logger)
}

func (h *Handler) recordAnalyticsBypass(endpoint string) {
	if h == nil || h.analyticsCache == nil {
		return
	}
	h.analyticsCache.bypassed.Add(1)
	if h.logger != nil {
		h.logger.Debug("analytics cache event", "endpoint", endpoint, "outcome", "bypass")
	}
}

func (h *Handler) recordAnalyticsOutcome(endpoint, outcome string, notModified bool) {
	if h == nil || h.analyticsCache == nil {
		return
	}
	switch outcome {
	case "sealed_hit":
		h.analyticsCache.hits.Add(1)
		h.analyticsCache.sealedHits.Add(1)
	case "hit":
		h.analyticsCache.hits.Add(1)
	case "partial_hit":
		h.analyticsCache.partialHits.Add(1)
	default:
		h.analyticsCache.misses.Add(1)
	}
	if notModified {
		h.analyticsCache.notModified.Add(1)
	}
	n := h.analyticsCache.observed.Add(1)
	if h.logger != nil {
		h.logger.Debug("analytics cache event",
			"endpoint", endpoint,
			"outcome", outcome,
			"not_modified", notModified,
		)
		if n%analyticsSummaryLogEvery == 0 {
			h.LogAnalyticsCacheStats()
		}
	}
}

func (h *Handler) recordAnalyticsSegmentHit() {
	if h == nil || h.analyticsCache == nil {
		return
	}
	h.analyticsCache.segmentHits.Add(1)
}

// --- Bounded LRU storage ---

type analyticsLRUEntry struct {
	key       string
	value     any
	bytes     int64
	expiresAt time.Time
}

type analyticsLRU struct {
	mu            sync.Mutex
	maxEntries    int
	maxBytes      int64
	maxEntryBytes int64
	curBytes      int64
	onEvict       func()
	order         *list.List
	items         map[string]*list.Element
}

func newAnalyticsLRU(maxEntries int, maxBytes, maxEntryBytes int64, onEvict func()) *analyticsLRU {
	return &analyticsLRU{
		maxEntries:    maxEntries,
		maxBytes:      maxBytes,
		maxEntryBytes: maxEntryBytes,
		onEvict:       onEvict,
		order:         list.New(),
		items:         make(map[string]*list.Element, maxEntries),
	}
}

func (l *analyticsLRU) get(key string, now time.Time) (any, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	elem, ok := l.items[key]
	if !ok {
		return nil, false
	}
	entry := elem.Value.(*analyticsLRUEntry)
	if !entry.expiresAt.IsZero() && now.After(entry.expiresAt) {
		l.removeElementLocked(elem, false)
		return nil, false
	}
	l.order.MoveToFront(elem)
	return entry.value, true
}

func (l *analyticsLRU) set(key string, value any, sizeBytes int64, ttl time.Duration, now time.Time) {
	if sizeBytes < 0 {
		sizeBytes = 0
	}
	if l.maxEntryBytes > 0 && sizeBytes > l.maxEntryBytes {
		return
	}
	expiresAt := time.Time{}
	if ttl > 0 {
		expiresAt = now.Add(ttl)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if elem, exists := l.items[key]; exists {
		entry := elem.Value.(*analyticsLRUEntry)
		l.curBytes -= entry.bytes
		entry.value = value
		entry.bytes = sizeBytes
		entry.expiresAt = expiresAt
		l.curBytes += sizeBytes
		l.order.MoveToFront(elem)
	} else {
		entry := &analyticsLRUEntry{
			key:       key,
			value:     value,
			bytes:     sizeBytes,
			expiresAt: expiresAt,
		}
		elem = l.order.PushFront(entry)
		l.items[key] = elem
		l.curBytes += sizeBytes
	}
	for (l.maxEntries > 0 && len(l.items) > l.maxEntries) || (l.maxBytes > 0 && l.curBytes > l.maxBytes && len(l.items) > 1) {
		back := l.order.Back()
		if back == nil {
			break
		}
		l.removeElementLocked(back, true)
	}
}

func (l *analyticsLRU) removeElementLocked(elem *list.Element, countEviction bool) {
	entry := l.order.Remove(elem).(*analyticsLRUEntry)
	delete(l.items, entry.key)
	l.curBytes -= entry.bytes
	if l.curBytes < 0 {
		l.curBytes = 0
	}
	if countEviction && l.onEvict != nil {
		l.onEvict()
	}
}

func (l *analyticsLRU) clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.order.Init()
	clear(l.items)
	l.curBytes = 0
}

func (l *analyticsLRU) usage() (int, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items), l.curBytes
}

// --- Security, key normalization, ETag & HTTP helpers ---

func (c *analyticsCache) hmacHex(purpose, value string) string {
	mac := hmac.New(sha256.New, c.secret[:])
	_, _ = mac.Write([]byte(purpose))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(value))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// analyticsPrincipalScope binds cache entries and ETags to the identity
// actually authenticated by the middleware without storing raw credentials.
// Mirroring requireConsoleOrCapability, Authorization is honored only on
// /api/v1/capabilities routes; all /api/v1/management/* analytics routes use
// the validated session cookie exclusively so an arbitrary ignored Authorization
// header can never merge two distinct cookie sessions.
func (h *Handler) analyticsPrincipalScope(request *http.Request) string {
	if h == nil || h.analyticsCache == nil || request == nil {
		return ""
	}
	capPrefix := strings.TrimRight(h.cfg.BasePath, "/") + "/api/v1/capabilities"
	if request.URL != nil && (request.URL.Path == capPrefix || strings.HasPrefix(request.URL.Path, capPrefix+"/")) {
		if bearer := strings.TrimSpace(request.Header.Get("Authorization")); bearer != "" {
			return "b:" + h.analyticsCache.hmacHex("principal-bearer", bearer)
		}
	}
	if h.auth != nil {
		if !h.auth.Valid(request) {
			return ""
		}
		if cookie, err := request.Cookie(auth.CookieName); err == nil && cookie.Value != "" {
			return "c:" + h.analyticsCache.hmacHex("principal-cookie", cookie.Value)
		}
		return ""
	}
	if cookie, err := request.Cookie(auth.CookieName); err == nil && cookie.Value != "" {
		return "c:" + h.analyticsCache.hmacHex("principal-cookie", cookie.Value)
	}
	return "a:" + h.analyticsCache.hmacHex("principal-anon", "anonymous")
}

// analyticsRequestCacheable returns the authenticated principal scope when the
// cache is enabled and the response is eligible for private revalidation
// (authenticated principal present and no Set-Cookie header issued on this turn).
func (h *Handler) analyticsRequestCacheable(writer http.ResponseWriter, request *http.Request) (string, bool) {
	if !h.analyticsCacheEnabled() {
		return "", false
	}
	if writer != nil && len(writer.Header().Values("Set-Cookie")) > 0 {
		return "", false
	}
	scope := h.analyticsPrincipalScope(request)
	if scope == "" {
		return "", false
	}
	return scope, true
}

// analyticsAPIKeyDigest converts an already-resolved or raw api_key into a
// keyed HMAC digest so plaintext keys never appear in cache keys or logs.
func (h *Handler) analyticsAPIKeyDigest(rawOrFingerprint string) string {
	trimmed := strings.TrimSpace(rawOrFingerprint)
	if trimmed == "" || h == nil || h.analyticsCache == nil {
		return "all"
	}
	if strings.HasPrefix(trimmed, "hmac:") {
		return h.analyticsCache.hmacHex("api-key-fp", trimmed)
	}
	normalized := trimmed
	if h.repo != nil {
		if fp, err := h.repo.UsageClientKeyFingerprint(trimmed); err == nil && fp != "" {
			normalized = fp + "|" + trimmed
		}
	}
	return h.analyticsCache.hmacHex("api-key-raw", normalized)
}

func writeHMACLenPrefixed(mac hash.Hash, tag byte, value string) {
	var hdr [9]byte
	hdr[0] = tag
	binary.BigEndian.PutUint64(hdr[1:], uint64(len(value)))
	_, _ = mac.Write(hdr[:])
	_, _ = mac.Write([]byte(value))
}

// analyticsFilterDigest builds an order-independent keyed HMAC digest over all
// Insights/Trends query filter parameters, normalizing every api_key value via
// UsageClientKeyFingerprint + HMAC before hashing.
func (h *Handler) analyticsFilterDigest(request *http.Request) string {
	if h == nil || h.analyticsCache == nil || request == nil {
		return "none"
	}
	query := request.URL.Query()
	mac := hmac.New(sha256.New, h.analyticsCache.secret[:])
	_, _ = mac.Write([]byte("analytics-filters-v2"))

	writeField := func(name string, values []string) {
		if len(values) == 0 {
			return
		}
		cleaned := make([]string, 0, len(values))
		for _, v := range values {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				cleaned = append(cleaned, trimmed)
			}
		}
		if len(cleaned) == 0 {
			return
		}
		slices.Sort(cleaned)
		cleaned = slices.Compact(cleaned)
		writeHMACLenPrefixed(mac, 0, name)
		var countBuf [8]byte
		binary.BigEndian.PutUint64(countBuf[:], uint64(len(cleaned)))
		_, _ = mac.Write(countBuf[:])
		for _, v := range cleaned {
			writeHMACLenPrefixed(mac, 1, v)
		}
	}

	if rawKeys := query["api_key"]; len(rawKeys) > 0 {
		normalized := make([]string, 0, len(rawKeys))
		for _, raw := range rawKeys {
			trimmed := strings.TrimSpace(raw)
			if trimmed == "" {
				continue
			}
			normalized = append(normalized, h.analyticsAPIKeyDigest(trimmed))
		}
		writeField("api_key", normalized)
	}
	for _, name := range []string{"auth_index", "client_agent", "model", "model_alias", "provider"} {
		writeField(name, query[name])
	}
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

func (c *analyticsCache) computeETag(scope, endpoint, filterDigest string, wm repository.AnalyticsWatermark, payload []byte) string {
	mac := hmac.New(sha256.New, c.secret[:])
	_, _ = mac.Write([]byte("etag-v1"))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(scope))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(endpoint))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(filterDigest))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(watermarkSignature(wm)))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write(payload)
	return `"` + hex.EncodeToString(mac.Sum(nil))[:32] + `"`
}

func watermarkSignature(wm repository.AnalyticsWatermark) string {
	return strconv.FormatUint(wm.Revision, 10) + ":" +
		strconv.FormatUint(wm.MetaRevision, 10) + ":" +
		strconv.FormatInt(wm.MaxEventID, 10) + ":" +
		strconv.FormatInt(wm.MinEventID, 10) + ":" +
		strconv.FormatInt(wm.FactsCheckpointID, 10) + ":" +
		strconv.FormatInt(wm.DetailHorizonMS, 10) + ":" +
		strconv.FormatInt(wm.MaxFactBucketMS, 10) + ":" +
		strconv.FormatInt(wm.MaxInboxID, 10)
}

func ensureVaryCookie(header http.Header) {
	for _, line := range header.Values("Vary") {
		for _, field := range strings.Split(line, ",") {
			trimmed := strings.TrimSpace(field)
			if strings.EqualFold(trimmed, "Cookie") || trimmed == "*" {
				return
			}
		}
	}
	header.Add("Vary", "Cookie")
}

// ifNoneMatchMatches evaluates RFC 9110 §13.1.2 weak comparison for If-None-Match.
// Commas inside quoted entity-tags (e.g. `"a,*,b"`) are preserved as part of one tag,
// and `*` matches only when it is the sole trimmed field value.
func ifNoneMatchMatches(header http.Header, etag string) bool {
	if etag == "" {
		return false
	}
	for _, line := range header.Values("If-None-Match") {
		trimmedLine := strings.TrimSpace(line)
		if trimmedLine == "*" {
			return true
		}
		for _, candidate := range splitEntityTagList(line) {
			trimmed := strings.TrimSpace(candidate)
			if trimmed == "" {
				continue
			}
			if trimmed == etag || strings.TrimPrefix(trimmed, "W/") == etag {
				return true
			}
		}
	}
	return false
}

// splitEntityTagList splits an If-None-Match field value on commas outside quoted
// entity-tags. Per RFC 9110 §8.8.3, `etagc` defines no backslash escape sequence,
// so backslashes inside quoted tags are treated as ordinary characters.
func splitEntityTagList(headerValue string) []string {
	var tags []string
	inQuotes := false
	start := 0
	for i := 0; i < len(headerValue); i++ {
		ch := headerValue[i]
		if ch == '"' {
			inQuotes = !inQuotes
			continue
		}
		if !inQuotes && ch == ',' {
			tags = append(tags, headerValue[start:i])
			start = i + 1
		}
	}
	tags = append(tags, headerValue[start:])
	return tags
}

// writeAnalyticsResponse serializes value (or writes pre-serialized bytes) with
// private HTTP caching headers, Vary: Cookie, strong ETag, and 304 handling.
// Degraded responses (partial_errors) or cache-disabled responses stay no-store.
func (h *Handler) writeAnalyticsResponse(
	writer http.ResponseWriter,
	request *http.Request,
	endpoint, scope, filterDigest string,
	wm repository.AnalyticsWatermark,
	value any,
	degraded bool,
	outcome string,
) ([]byte, bool) {
	if !h.analyticsCacheEnabled() || degraded || scope == "" || len(writer.Header().Values("Set-Cookie")) > 0 {
		writer.Header().Set("Cache-Control", "no-store")
		writeJSON(writer, http.StatusOK, value)
		return nil, false
	}
	payload, err := json.Marshal(value)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("encode %s response: %w", endpoint, err))
		return nil, false
	}
	etag := h.analyticsCache.computeETag(scope, endpoint, filterDigest, wm, payload)
	notModified := h.writeAnalyticsCachedBytes(writer, request, etag, payload)
	h.recordAnalyticsOutcome(endpoint, outcome, notModified)
	return payload, true
}

func (h *Handler) writeAnalyticsCachedBytes(writer http.ResponseWriter, request *http.Request, etag string, payload []byte) bool {
	writer.Header().Set("Cache-Control", "private, no-cache")
	ensureVaryCookie(writer.Header())
	writer.Header().Set("ETag", etag)
	if ifNoneMatchMatches(request.Header, etag) {
		writer.WriteHeader(http.StatusNotModified)
		return true
	}
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(http.StatusOK)
	if request.Method != http.MethodHead {
		_, _ = writer.Write(payload)
	}
	return false
}

// --- Sealed validation & window classification ---

type sealedGuard struct {
	mu                 sync.Mutex
	watermark          repository.AnalyticsWatermark
	sealedEndMS        int64
	verifiedMaxEventID int64
	verifiedMaxTS      int64
	requireExactInbox  bool
}

func newSealedGuard(wm repository.AnalyticsWatermark, sealedEndMS int64, requireExactInbox bool) *sealedGuard {
	return &sealedGuard{
		watermark:          wm,
		sealedEndMS:        sealedEndMS,
		verifiedMaxEventID: wm.MaxEventID,
		verifiedMaxTS:      wm.MaxTimestampMS,
		requireExactInbox:  requireExactInbox,
	}
}

func (g *sealedGuard) isValid(ctx context.Context, repo *repository.Repository, curWM repository.AnalyticsWatermark) bool {
	g.mu.Lock()
	baseWM := g.watermark
	verifiedID := g.verifiedMaxEventID
	verifiedMaxTS := g.verifiedMaxTS
	sealedEndMS := g.sealedEndMS
	requireExactInbox := g.requireExactInbox
	g.mu.Unlock()

	if !baseWM.SealedBaseMatches(curWM) {
		return false
	}
	if requireExactInbox && (curWM.Revision != baseWM.Revision || curWM.MaxInboxID != baseWM.MaxInboxID) {
		return false
	}
	if curWM.MaxEventID <= verifiedID {
		// Reject a raw SQL top-row replace that preserves MAX(id) while changing MAX(timestamp_ms).
		return curWM.MaxTimestampMS == verifiedMaxTS
	}
	if repo == nil || curWM.MaxEventID-verifiedID > analyticsMaxVerifyDelta {
		return false
	}
	minTS, found, err := repo.MinUsageEventTimestampAfterID(ctx, defaultInstanceID(), verifiedID)
	if err != nil {
		return false
	}
	if found && minTS <= sealedEndMS {
		return false
	}
	g.mu.Lock()
	if curWM.MaxEventID > g.verifiedMaxEventID {
		g.verifiedMaxEventID = curWM.MaxEventID
		g.verifiedMaxTS = curWM.MaxTimestampMS
	}
	g.mu.Unlock()
	return true
}

type sealedResponseEntry struct {
	guard        *sealedGuard
	payload      []byte
	filterDigest string
}

func (h *Handler) tryServeSealedResponse(
	ctx context.Context,
	writer http.ResponseWriter,
	request *http.Request,
	endpoint, scope, filterDigest, key string,
	wm repository.AnalyticsWatermark,
) bool {
	if !h.analyticsCacheEnabled() {
		return false
	}
	raw, ok := h.analyticsCache.responses.get(key, time.Now())
	if !ok {
		return false
	}
	entry, ok := raw.(*sealedResponseEntry)
	if !ok || !entry.guard.isValid(ctx, h.repo, wm) {
		return false
	}
	etag := h.analyticsCache.computeETag(scope, endpoint, filterDigest, wm, entry.payload)
	notModified := h.writeAnalyticsCachedBytes(writer, request, etag, entry.payload)
	h.recordAnalyticsOutcome(endpoint, "sealed_hit", notModified)
	return true
}

func (h *Handler) storeSealedResponse(key string, wm repository.AnalyticsWatermark, sealedEndMS int64, requireExactInbox bool, filterDigest string, payload []byte) {
	if !h.analyticsCacheEnabled() || len(payload) == 0 {
		return
	}
	entry := &sealedResponseEntry{
		guard:        newSealedGuard(wm, sealedEndMS, requireExactInbox),
		payload:      payload,
		filterDigest: filterDigest,
	}
	h.analyticsCache.responses.set(key, entry, int64(len(payload))+256, analyticsSealedTTL, time.Now())
}

func isSealedDashboardWindow(window dashboardWindow, refNowMS int64) bool {
	if window.OpenEnd || window.Preset == dashboardPresetAll {
		return false
	}
	if _, isRelative := dashboardPresets[window.Preset]; isRelative {
		return false
	}
	if cal, isCal := insightsCalendarPresets[window.Preset]; isCal {
		return cal.previous > 0 && window.ToMS < refNowMS
	}
	return window.Preset == "custom" && window.ToMS < refNowMS
}

func isAnchoredDashboardWindow(window dashboardWindow) bool {
	if window.Preset == dashboardPresetAll || window.OpenEnd {
		return true
	}
	if _, isCal := insightsCalendarPresets[window.Preset]; isCal {
		return true
	}
	return window.Preset == "custom"
}

func isSealedInsightsWindow(window insightsWindow, refNowMS int64) bool {
	return !window.OpenEnd && window.ToMS < refNowMS
}

func isAnchoredInsightsWindow(window insightsWindow) bool {
	if window.Preset == "all" || window.Preset == "custom" {
		return true
	}
	_, isCal := insightsCalendarPresets[window.Preset]
	return isCal
}

func alignUpMS(value, step int64) int64 {
	if step <= 0 {
		return value
	}
	return ((value + step - 1) / step) * step
}

func alignDownMS(value, step int64) int64 {
	if step <= 0 {
		return value
	}
	return (value / step) * step
}

// canReuseSlidingWatermark checks whether a cached sliding-window snapshot at
// prevWM can be reused for the current window at curWM with zero data drift.
func (h *Handler) canReuseSlidingWatermark(
	ctx context.Context,
	prevWM, curWM repository.AnalyticsWatermark,
	prevFromMS, prevToMS, curFromMS, curToMS int64,
	extraRanges ...repository.UsageTimeRange,
) bool {
	if prevWM != curWM {
		return false
	}
	if curFromMS < prevFromMS || curToMS < prevToMS {
		return false
	}
	// Require identical 15-minute fact-plan alignment boundaries so FactRequests
	// vs DetailRequests splits never drift across a quarter-hour boundary.
	if alignUpMS(curFromMS, repository.QuarterHourBucketMS) != alignUpMS(prevFromMS, repository.QuarterHourBucketMS) {
		return false
	}
	if alignDownMS(curToMS+1, repository.QuarterHourBucketMS) != alignDownMS(prevToMS+1, repository.QuarterHourBucketMS) {
		return false
	}
	slivers := make([]repository.UsageTimeRange, 0, 2+len(extraRanges))
	if curFromMS > prevFromMS {
		slivers = append(slivers, repository.UsageTimeRange{FromMS: prevFromMS, ToMS: curFromMS - 1})
	}
	if curToMS > prevToMS && (curWM.MaxTimestampMS > prevToMS || curWM.DetailHorizonMS > prevToMS) {
		slivers = append(slivers, repository.UsageTimeRange{FromMS: prevToMS + 1, ToMS: curToMS})
	}
	for _, extra := range extraRanges {
		if extra.ToMS >= extra.FromMS {
			slivers = append(slivers, extra)
		}
	}
	if len(slivers) == 0 {
		return true
	}
	// usage_events is purged below DetailHorizonMS (data lives in permanent rollups
	// instead), so HasUsageEventsInRanges cannot prove a pre-horizon sliver is empty.
	if curWM.DetailHorizonMS > 0 {
		for _, span := range slivers {
			if span.FromMS < curWM.DetailHorizonMS {
				return false
			}
		}
	}
	hasEvents, err := h.repo.HasUsageEventsInRanges(ctx, defaultInstanceID(), slivers)
	return err == nil && !hasEvents
}

func comparisonSlivers(prevFrom, prevTo, curFrom, curTo int64, wm repository.AnalyticsWatermark) ([]repository.UsageTimeRange, bool) {
	if curTo < prevTo {
		return nil, false
	}
	if alignUpMS(curFrom, repository.QuarterHourBucketMS) != alignUpMS(prevFrom, repository.QuarterHourBucketMS) ||
		alignDownMS(curTo+1, repository.QuarterHourBucketMS) != alignDownMS(prevTo+1, repository.QuarterHourBucketMS) {
		return nil, false
	}
	var slivers []repository.UsageTimeRange
	if curFrom > prevFrom {
		slivers = append(slivers, repository.UsageTimeRange{FromMS: prevFrom, ToMS: curFrom - 1})
	} else if curFrom < prevFrom {
		slivers = append(slivers, repository.UsageTimeRange{FromMS: curFrom, ToMS: prevFrom - 1})
	}
	if curTo > prevTo && (wm.MaxTimestampMS > prevTo || wm.DetailHorizonMS > prevTo) {
		slivers = append(slivers, repository.UsageTimeRange{FromMS: prevTo + 1, ToMS: curTo})
	}
	return slivers, true
}

// --- Shared Sealed Segment Caching for QueryUsageFacts ---

type sealedFactSegmentEntry struct {
	guard  *sealedGuard
	result repository.UsageFactResult
}

func estimateFactResultBytes(res repository.UsageFactResult) int64 {
	rowBase := int64(unsafe.Sizeof(repository.UsageFactRow{}))
	total := int64(256) + int64(cap(res.Rows))*rowBase
	for _, row := range res.Rows {
		total += int64(cap(row.Keys)) * 16
		for _, key := range row.Keys {
			total += int64(len(key))
		}
	}
	return total
}

func (h *Handler) getSealedFactSegment(ctx context.Context, key string, wm repository.AnalyticsWatermark) (repository.UsageFactResult, bool) {
	if !h.analyticsCacheEnabled() {
		return repository.UsageFactResult{}, false
	}
	raw, ok := h.analyticsCache.segments.get(key, time.Now())
	if !ok {
		return repository.UsageFactResult{}, false
	}
	entry, ok := raw.(*sealedFactSegmentEntry)
	if !ok || !entry.guard.isValid(ctx, h.repo, wm) {
		return repository.UsageFactResult{}, false
	}
	h.recordAnalyticsSegmentHit()
	return entry.result, true
}

func (h *Handler) putSealedFactSegment(key string, wm repository.AnalyticsWatermark, sealedEndMS int64, res repository.UsageFactResult) {
	if !h.analyticsCacheEnabled() {
		return
	}
	effectiveEnd := max(sealedEndMS, res.ToMS)
	entry := &sealedFactSegmentEntry{
		guard:  newSealedGuard(wm, effectiveEnd, false),
		result: res,
	}
	h.analyticsCache.segments.set(key, entry, estimateFactResultBytes(res), analyticsSealedTTL, time.Now())
}

func factDimensionSignature(dims []repository.UsageDimension) string {
	if len(dims) == 0 {
		return "none"
	}
	parts := make([]string, len(dims))
	for i, d := range dims {
		parts[i] = string(d)
	}
	return strings.Join(parts, ",")
}

func factCalendarSignature(cal *repository.UsageCalendar) string {
	if cal == nil {
		return "epoch"
	}
	loc := "UTC"
	if cal.Location != nil {
		loc = cal.Location.String()
	}
	return string(cal.Unit) + "@" + loc
}

func (h *Handler) factQueryFilterDigest(query repository.UsageFactQuery) string {
	if h == nil || h.analyticsCache == nil {
		return "none"
	}
	mac := hmac.New(sha256.New, h.analyticsCache.secret[:])
	_, _ = mac.Write([]byte("fact-query-filters-v2"))
	if len(query.Filters) > 0 {
		dims := make([]string, 0, len(query.Filters))
		for d, vals := range query.Filters {
			if len(vals) > 0 {
				dims = append(dims, string(d))
			}
		}
		slices.Sort(dims)
		var countBuf [8]byte
		for _, dimName := range dims {
			dim := repository.UsageDimension(dimName)
			vals := slices.Clone(query.Filters[dim])
			slices.Sort(vals)
			vals = slices.Compact(vals)
			writeHMACLenPrefixed(mac, 0, dimName)
			binary.BigEndian.PutUint64(countBuf[:], uint64(len(vals)))
			_, _ = mac.Write(countBuf[:])
			for _, v := range vals {
				if dim == repository.UsageDimensionKey {
					writeHMACLenPrefixed(mac, 1, h.analyticsAPIKeyDigest(v))
				} else {
					writeHMACLenPrefixed(mac, 1, v)
				}
			}
		}
	}
	if len(query.ClientAgents) > 0 {
		agents := slices.Clone(query.ClientAgents)
		slices.Sort(agents)
		agents = slices.Compact(agents)
		writeHMACLenPrefixed(mac, 0, "client_agents")
		var countBuf [8]byte
		binary.BigEndian.PutUint64(countBuf[:], uint64(len(agents)))
		_, _ = mac.Write(countBuf[:])
		for _, a := range agents {
			writeHMACLenPrefixed(mac, 1, a)
		}
	}
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

func (h *Handler) sealedFactSegmentKey(scope string, query repository.UsageFactQuery, fromMS, toMS int64) string {
	return fmt.Sprintf("fseg|%s|%s|%s|%s|%d|%d|%d|%s",
		scope,
		query.InstanceID,
		factDimensionSignature(query.Dimensions),
		factCalendarSignature(query.Calendar),
		query.BucketMS,
		fromMS,
		toMS,
		h.factQueryFilterDigest(query),
	)
}

func (h *Handler) analyticsWatermarkUnchanged(ctx context.Context, wm repository.AnalyticsWatermark) (repository.AnalyticsWatermark, bool) {
	if h == nil || h.repo == nil {
		return wm, false
	}
	after, err := h.repo.AnalyticsWatermark(ctx, defaultInstanceID())
	if err != nil {
		return wm, false
	}
	return after, after == wm
}

func calendarUnitToInsightsBucket(unit repository.UsageCalendarUnit) insightsBucket {
	switch unit {
	case repository.UsageCalendarHour:
		return insightsBucketHour
	case repository.UsageCalendarWeek:
		return insightsBucketWeek
	default:
		return insightsBucketDay
	}
}

func isClientFactQuery(query repository.UsageFactQuery) bool {
	if len(query.ClientAgents) > 0 || len(query.Filters[repository.UsageDimensionClientAgent]) > 0 {
		return true
	}
	return slices.Contains(query.Dimensions, repository.UsageDimensionClientAgent)
}

// queryUsageFactsCached executes query while reusing cached sealed historical
// sub-segments whenever possible. If a concurrent write advances the analytics
// watermark during an uncached read, any mixed cached+live merge is discarded
// in favor of a single consistent QueryUsageFacts snapshot and no segment is
// stored under the stale watermark.
func (h *Handler) queryUsageFactsCached(
	ctx context.Context,
	scope, _ string,
	wm repository.AnalyticsWatermark,
	query repository.UsageFactQuery,
	anchoredStart, sealedWhole bool,
) (res repository.UsageFactResult, reusedSegment bool, err error) {
	if !h.analyticsCacheEnabled() {
		res, err = h.repo.QueryUsageFacts(ctx, query)
		return res, false, err
	}
	horizonMS := wm.DetailHorizonMS
	pinnedQuery := query
	pinnedQuery.HorizonMS = &horizonMS
	// Sealed whole query (e.g. yesterday comparison window).
	if sealedWhole {
		key := h.sealedFactSegmentKey(scope, pinnedQuery, pinnedQuery.FromMS, pinnedQuery.ToMS)
		if cached, ok := h.getSealedFactSegment(ctx, key, wm); ok {
			return cached, true, nil
		}
		res, err = h.repo.QueryUsageFacts(ctx, pinnedQuery)
		if err != nil {
			return res, false, err
		}
		if _, unchanged := h.analyticsWatermarkUnchanged(ctx, wm); unchanged {
			h.putSealedFactSegment(key, wm, pinnedQuery.ToMS, res)
		}
		return res, false, nil
	}

	effectiveFrom := pinnedQuery.FromMS
	effectiveTo := pinnedQuery.ToMS
	clipped := false
	if isClientFactQuery(pinnedQuery) && horizonMS > 0 && effectiveFrom < horizonMS {
		if effectiveTo < horizonMS {
			res, err = h.repo.QueryUsageFacts(ctx, pinnedQuery)
			return res, false, err
		}
		effectiveFrom = horizonMS
		clipped = true
	}

	var coreFrom, coreTo int64
	canSplit := false
	if pinnedQuery.Calendar == nil {
		alignedFrom, alignedTo, alignedBucket := repository.AlignUsageWindow(horizonMS, effectiveFrom, effectiveTo, pinnedQuery.BucketMS)
		splitStep := alignedBucket
		if splitStep <= 0 {
			splitStep = repository.HourBucketMS
		}
		coreEnd := alignDownMS(alignedTo, splitStep) - 1
		if anchoredStart || alignedFrom%splitStep == 0 {
			coreFrom = alignedFrom
		} else {
			coreFrom = alignUpMS(alignedFrom, splitStep)
		}
		coreTo = coreEnd
		if coreFrom <= coreTo && coreTo < alignedTo && (coreTo-coreFrom+1) >= splitStep {
			if horizonMS == 0 || coreFrom >= horizonMS || ((coreTo+1)%repository.QuarterHourBucketMS == 0) {
				effectiveFrom, effectiveTo = alignedFrom, alignedTo
				pinnedQuery.BucketMS = alignedBucket
				canSplit = true
			}
		}
	} else {
		zone := pinnedQuery.Calendar.Location
		if zone == nil {
			zone = time.UTC
		}
		bucket := calendarUnitToInsightsBucket(pinnedQuery.Calendar.Unit)
		liveStart := bucket.bucketStart(time.UnixMilli(effectiveTo), zone).UnixMilli()
		coreEnd := liveStart - 1
		if anchoredStart {
			coreFrom = effectiveFrom
		} else {
			firstStart := bucket.bucketStart(time.UnixMilli(effectiveFrom), zone)
			if firstStart.UnixMilli() == effectiveFrom {
				coreFrom = effectiveFrom
			} else {
				coreFrom = bucket.next(firstStart, zone).UnixMilli()
			}
		}
		coreTo = coreEnd
		if coreFrom <= coreTo && coreTo < effectiveTo &&
			(horizonMS == 0 || (coreFrom%repository.QuarterHourBucketMS == 0 && (coreTo+1)%repository.QuarterHourBucketMS == 0)) {
			canSplit = true
		}
	}

	if !canSplit {
		res, err = h.repo.QueryUsageFacts(ctx, pinnedQuery)
		return res, false, err
	}

	coreQuery := pinnedQuery
	coreQuery.FromMS = coreFrom
	coreQuery.ToMS = coreTo
	coreKey := h.sealedFactSegmentKey(scope, coreQuery, coreFrom, coreTo)

	coreResult, coreHit := h.getSealedFactSegment(ctx, coreKey, wm)

	hasLeft := effectiveFrom < coreFrom
	hasRight := coreTo < effectiveTo

	var leftResult, rightResult repository.UsageFactResult
	needSnapshot := !coreHit || hasLeft || hasRight
	if needSnapshot {
		err = h.repo.QueryUsageFactsSnapshot(ctx, func(queryFacts func(repository.UsageFactQuery) (repository.UsageFactResult, error)) error {
			var qErr error
			if hasLeft {
				lq := pinnedQuery
				lq.FromMS = effectiveFrom
				lq.ToMS = coreFrom - 1
				leftResult, qErr = queryFacts(lq)
				if qErr != nil {
					return qErr
				}
			}
			if !coreHit {
				coreResult, qErr = queryFacts(coreQuery)
				if qErr != nil {
					return qErr
				}
			}
			if hasRight {
				rq := pinnedQuery
				rq.FromMS = coreTo + 1
				rq.ToMS = effectiveTo
				rightResult, qErr = queryFacts(rq)
				if qErr != nil {
					return qErr
				}
			}
			return nil
		})
		if err != nil {
			return repository.UsageFactResult{}, false, err
		}
		_, unchanged := h.analyticsWatermarkUnchanged(ctx, wm)
		if !unchanged {
			if coreHit {
				// Cached core (observed at wm) cannot be safely combined with live edges
				// read after a concurrent write; fall back to a single read snapshot.
				freshQuery := query
				freshQuery.HorizonMS = nil
				single, singleErr := h.repo.QueryUsageFacts(ctx, freshQuery)
				return single, false, singleErr
			}
			// !coreHit: left, core, and right all came from the same QueryUsageFactsSnapshot
			// transaction, so the merged result is snapshot-consistent; simply skip caching
			// coreResult under the stale wm.
		} else if !coreHit {
			h.putSealedFactSegment(coreKey, wm, coreTo, coreResult)
		}
	}

	parts := make([]repository.UsageFactResult, 0, 3)
	if hasLeft {
		parts = append(parts, leftResult)
	}
	parts = append(parts, coreResult)
	if hasRight {
		parts = append(parts, rightResult)
	}
	merged := mergeUsageFactResults(parts, clipped, horizonMS)
	return merged, coreHit, nil
}

func mergeUsageFactResults(parts []repository.UsageFactResult, clipped bool, horizonMS int64) repository.UsageFactResult {
	if len(parts) == 0 {
		return repository.UsageFactResult{Rows: []repository.UsageFactRow{}}
	}
	if len(parts) == 1 {
		out := parts[0]
		if clipped {
			out.Clipped = true
			out.HorizonMS = horizonMS
		}
		return out
	}
	totalRows := 0
	var factReqs, detailReqs int64
	for _, p := range parts {
		totalRows += len(p.Rows)
		factReqs += p.FactRequests
		detailReqs += p.DetailRequests
	}
	first := parts[0]
	last := parts[len(parts)-1]
	merged := repository.UsageFactResult{
		Rows:           make([]repository.UsageFactRow, 0, totalRows),
		FromMS:         first.FromMS,
		ToMS:           last.ToMS,
		BucketMS:       first.BucketMS,
		FactRequests:   factReqs,
		DetailRequests: detailReqs,
		Clipped:        clipped || first.Clipped,
		HorizonMS:      max(horizonMS, first.HorizonMS),
	}
	if totalRows == 0 {
		return merged
	}
	// Merge into fresh rows keyed by (Keys, StartMS) and sort into canonical
	// repository order (Keys ASC, StartMS ASC).
	type rowKey struct {
		startMS int64
		keys    string
	}
	byKey := make(map[rowKey]int, totalRows)
	for _, part := range parts {
		for _, row := range part.Rows {
			k := rowKey{startMS: row.StartMS, keys: strings.Join(row.Keys, "\x00")}
			if idx, exists := byKey[k]; exists {
				merged.Rows[idx].UsageMeasures.Add(row.UsageMeasures)
			} else {
				byKey[k] = len(merged.Rows)
				copied := row
				if len(row.Keys) > 0 {
					copied.Keys = slices.Clone(row.Keys)
				}
				merged.Rows = append(merged.Rows, copied)
			}
		}
	}
	slices.SortFunc(merged.Rows, func(a, b repository.UsageFactRow) int {
		for i := 0; i < len(a.Keys) && i < len(b.Keys); i++ {
			if c := cmp.Compare(a.Keys[i], b.Keys[i]); c != 0 {
				return c
			}
		}
		if c := cmp.Compare(len(a.Keys), len(b.Keys)); c != 0 {
			return c
		}
		return cmp.Compare(a.StartMS, b.StartMS)
	})
	return merged
}

// --- Cached Dashboard Comparison & Sliding Snapshot Entries ---

type cachedDashboardComparisonEntry struct {
	guard             *sealedGuard
	fromMS            int64
	toMS              int64
	rawRequests       int64
	rawTokens         int64
	rawCostNanos      int64
	rawCostedRequests int64
	robustRequests    float64
	robustTokens      float64
	robustCostNanos   float64
	robustCostedReqs  float64
}

func (e *cachedDashboardComparisonEntry) project(fromMS, toMS, currentSpanMS int64, isSameStretch bool) *dashboardComparison {
	prevSpanMS := max(int64(1), toMS-fromMS+1)
	scale := float64(max(int64(1), currentSpanMS)) / float64(prevSpanMS)
	return &dashboardComparison{
		FromMS:                 fromMS,
		ToMS:                   toMS,
		SameStretch:            isSameStretch,
		Requests:               e.rawRequests,
		Tokens:                 e.rawTokens,
		CostNanos:              e.rawCostNanos,
		CostedRequests:         e.rawCostedRequests,
		BaselineRequests:       e.robustRequests * scale,
		BaselineTokens:         e.robustTokens * scale,
		BaselineCostNanos:      e.robustCostNanos * scale,
		BaselineCostedRequests: e.robustCostedReqs * scale,
	}
}

// dashboardSlidingEntry caches the raw UsageAnalytics + comparison + coverage
// inputs for a sliding dashboard/tail window so consecutive same-watermark
// polls recompute RPM/TPM/series grid/comparison scale in microseconds.
type dashboardSlidingEntry struct {
	watermark    repository.AnalyticsWatermark
	fromMS       int64
	toMS         int64
	bucketMS     int64
	compFromMS   int64
	compToMS     int64
	hasComp      bool
	analytics    repository.UsageAnalytics
	comparison   *cachedDashboardComparisonEntry
	hasCoverage  bool
	pendingInbox int64
	hasUsage     bool
}

type dashboardModelsSlidingEntry struct {
	watermark repository.AnalyticsWatermark
	fromMS    int64
	toMS      int64
	bucketMS  int64
	buckets   repository.UsageModelBuckets
}

type dashboardProvidersSlidingEntry struct {
	watermark   repository.AnalyticsWatermark
	fromMS      int64
	toMS        int64
	bucketMS    int64
	providers   []dashboardProviderTraffic
	credentials []dashboardCredentialTraffic
}

type heatmapPastDaysEntry struct {
	guard  *sealedGuard
	totals []repository.UsageDayTotals
}

type heatmapSlidingEntry struct {
	watermark     repository.AnalyticsWatermark
	todayKey      string
	asOfMS        int64
	firstStoredMS *int64
	days          []dashboardTokenHeatmapDay
}

type compareGridSig struct {
	bucketMS      int64
	bucket        insightsBucket
	firstBucketMS int64
	lastBucketMS  int64
	bucketCount   int
}

func computeCompareGridSig(fromMS, toMS int64, zone *time.Location) compareGridSig {
	if toMS < fromMS {
		return compareGridSig{}
	}
	bucketMS, calendar, bucket := compareBucketSpec(fromMS, toMS, zone)
	if calendar != nil {
		starts := bucket.bucketStarts(fromMS, toMS, zone)
		firstB, lastB := int64(0), int64(0)
		if len(starts) > 0 {
			firstB, lastB = starts[0], starts[len(starts)-1]
		}
		return compareGridSig{
			bucket:        bucket,
			firstBucketMS: firstB,
			lastBucketMS:  lastB,
			bucketCount:   len(starts),
		}
	}
	firstStart := (fromMS / bucketMS) * bucketMS
	lastStart := (toMS / bucketMS) * bucketMS
	count := int((lastStart-firstStart)/bucketMS) + 1
	return compareGridSig{
		bucketMS:      bucketMS,
		firstBucketMS: firstStart,
		lastBucketMS:  lastStart,
		bucketCount:   count,
	}
}

func estimateInsightsCubeSlidingBytes(resp insightsCubeResponse, payloadLen int) int64 {
	size := int64(512) + int64(payloadLen) + int64(len(resp.BucketStarts))*8
	for _, row := range resp.Rows {
		size += 24 + int64(cap(row))*8
	}
	for _, row := range resp.PreviousRows {
		size += 24 + int64(cap(row))*8
	}
	for _, k := range resp.Dims.Keys {
		size += 64 + int64(len(k.ID)+len(k.Alias)+len(k.Mask))
	}
	for _, s := range resp.Dims.CallPoints {
		size += 16 + int64(len(s))
	}
	for _, s := range resp.Dims.Models {
		size += 16 + int64(len(s))
	}
	for _, s := range resp.Dims.Providers {
		size += 16 + int64(len(s))
	}
	for _, c := range resp.Dims.Credentials {
		size += 32 + int64(len(c.AuthIndex)+len(c.AuthType))
	}
	return size
}

func estimateTrendsTelemetrySlidingBytes(resp TrendsTelemetryResponseDTO, payloadLen int) int64 {
	size := int64(512) + int64(payloadLen) +
		int64(len(resp.Buckets))*160 +
		int64(len(resp.Scatter))*128 +
		int64(len(resp.SubstitutionPairs))*96 +
		int64(len(resp.FailureGroups))*160
	for _, s := range resp.Series {
		size += 192 + int64(len(s.Buckets))*160
	}
	return size
}

type insightsCubeSlidingEntry struct {
	watermark      repository.AnalyticsWatermark
	fromMS         int64
	toMS           int64
	compFromMS     int64
	compToMS       int64
	hasComp        bool
	compareWidened bool
	compCoarsened  bool
	compGrid       compareGridSig
	firstBucketMS  int64
	lastBucketMS   int64
	bucketCount    int
	response       insightsCubeResponse
}

type insightsRhythmSlidingEntry struct {
	watermark repository.AnalyticsWatermark
	fromMS    int64
	toMS      int64
	response  insightsRhythmResponse
}

type insightsClientsSlidingEntry struct {
	watermark repository.AnalyticsWatermark
	fromMS    int64
	toMS      int64
	response  insightsClientsResponse
}

type trendsUsageSlidingEntry struct {
	watermark        repository.AnalyticsWatermark
	fromMS           int64
	toMS             int64
	compFromMS       int64
	compToMS         int64
	hasComp          bool
	compBucketMS     int64
	compBucket       insightsBucket
	bucket           insightsBucket
	firstBucketMS    int64
	lastBucketMS     int64
	bucketCount      int
	facts            repository.UsageFactResult
	prior            repository.UsageFactResult
	baselineFacts    repository.UsageFactResult
	hasPrior         bool
	hasBaselineFacts bool
	names            map[string]trendsGroupName
	response         *TrendsUsageResponseDTO
}

type trendsTelemetrySlidingEntry struct {
	watermark     repository.AnalyticsWatermark
	fromMS        int64
	toMS          int64
	firstBucketMS int64
	lastBucketMS  int64
	bucketCount   int
	response      TrendsTelemetryResponseDTO
}
