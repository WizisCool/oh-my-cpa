package api

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/gateway"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

type cacheFlight[T any] struct {
	key     string
	gen     uint64
	waiters int
	cancel  context.CancelFunc
	done    chan struct{}
	val     T
	err     error
}

// shortReadCache deduplicates concurrent in-flight reads for the same cache key
// and optionally holds strictly secret-free snapshots for a short TTL window.
//
// Invalidation advances gen so an in-flight read started before a mutation
// cannot populate stale data after the mutation finishes.
type shortReadCache[T any] struct {
	mu        sync.Mutex
	now       func() time.Time
	gen       uint64
	hasEntry  bool
	entryKey  string
	entryVal  T
	expiresAt time.Time
	flights   map[string]*cacheFlight[T]
}

func (c *shortReadCache[T]) clock() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *shortReadCache[T]) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	c.hasEntry = false
	var zero T
	c.entryVal = zero
	c.entryKey = ""
	c.expiresAt = time.Time{}
	c.mu.Unlock()
}

// Peek returns the cached value if it is still valid for key without starting a read.
func (c *shortReadCache[T]) Peek(key string) (T, bool) {
	var zero T
	if c == nil {
		return zero, false
	}
	now := c.clock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hasEntry && c.entryKey == key && now.Before(c.expiresAt) {
		return c.entryVal, true
	}
	return zero, false
}

// GetOrLoad returns a fresh cached value when ttl > 0 and key matches, or
// coalesces concurrent callers onto a single loader invocation.
func (c *shortReadCache[T]) GetOrLoad(
	ctx context.Context,
	key string,
	ttl time.Duration,
	loader func(context.Context) (T, error),
) (T, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	now := c.clock()
	c.mu.Lock()
	if ttl > 0 && c.hasEntry && c.entryKey == key && now.Before(c.expiresAt) {
		val := c.entryVal
		c.mu.Unlock()
		return val, nil
	}
	if c.flights == nil {
		c.flights = make(map[string]*cacheFlight[T])
	}
	gen := c.gen
	flightKey := key + "\x00" + strconv.FormatUint(gen, 10)
	flight, ok := c.flights[flightKey]
	if !ok {
		callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		flight = &cacheFlight[T]{
			key:     key,
			gen:     gen,
			waiters: 1,
			cancel:  cancel,
			done:    make(chan struct{}),
		}
		c.flights[flightKey] = flight
		go func() {
			val, err := loader(callCtx)
			flight.val, flight.err = val, err
			cancel()
			c.mu.Lock()
			isActiveFlight := c.flights[flightKey] == flight
			if isActiveFlight {
				delete(c.flights, flightKey)
			}
			if isActiveFlight && err == nil && ttl > 0 && c.gen == flight.gen {
				c.hasEntry = true
				c.entryKey = key
				c.entryVal = val
				c.expiresAt = c.clock().Add(ttl)
			}
			c.mu.Unlock()
			close(flight.done)
		}()
	} else {
		flight.waiters++
	}
	c.mu.Unlock()

	select {
	case <-flight.done:
		return flight.val, flight.err
	case <-ctx.Done():
		c.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			if c.flights[flightKey] == flight {
				delete(c.flights, flightKey)
			}
			flight.cancel()
		}
		c.mu.Unlock()
		var zero T
		return zero, ctx.Err()
	}
}

type healthzCPAProbe struct {
	connected     bool
	managementAPI management.ManagementAPIStatus
}

// cachedAuthFilesSnapshot bundles the secret-free CPA credential listing,
// response headers (e.g. X-CPA-Version), and the local error_events watermark
// observed before the CPA request began so cooldown reconciliation callers can
// share the exact same singleflight/TTL entry without risking stale clears.
type cachedAuthFilesSnapshot struct {
	files            []management.AuthFile
	meta             management.ResponseMeta
	maxErrorEventID  int64
	hasMaxErrorEvent bool
}

func cloneCachedAuthFilesSnapshot(src cachedAuthFilesSnapshot) cachedAuthFilesSnapshot {
	return cachedAuthFilesSnapshot{
		files: management.CloneAuthFiles(src.files),
		meta: management.ResponseMeta{
			StatusCode: src.meta.StatusCode,
			Header:     src.meta.Header.Clone(),
			Duration:   src.meta.Duration,
		},
		maxErrorEventID:  src.maxErrorEventID,
		hasMaxErrorEvent: src.hasMaxErrorEvent,
	}
}

type keyedCacheEntry[T any] struct {
	val       T
	expiresAt time.Time
}

// keyedReadCache deduplicates concurrent in-flight loads per key and optionally
// caches bounded non-secret entries with generation-guarded invalidation.
type keyedReadCache[T any] struct {
	mu         sync.Mutex
	now        func() time.Time
	maxEntries int
	gen        uint64
	entries    map[string]keyedCacheEntry[T]
	flights    map[string]*cacheFlight[T]
}

func (c *keyedReadCache[T]) clock() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *keyedReadCache[T]) Invalidate() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	c.entries = nil
	c.mu.Unlock()
}

func (c *keyedReadCache[T]) GetOrLoad(
	ctx context.Context,
	key string,
	ttl time.Duration,
	loader func(context.Context) (T, error),
) (T, error) {
	if err := ctx.Err(); err != nil {
		var zero T
		return zero, err
	}
	now := c.clock()
	c.mu.Lock()
	if ttl > 0 && c.entries != nil {
		if entry, ok := c.entries[key]; ok && now.Before(entry.expiresAt) {
			val := entry.val
			c.mu.Unlock()
			return val, nil
		}
	}
	if c.flights == nil {
		c.flights = make(map[string]*cacheFlight[T])
	}
	gen := c.gen
	flightKey := key + "\x00" + strconv.FormatUint(gen, 10)
	flight, ok := c.flights[flightKey]
	if !ok {
		callCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		flight = &cacheFlight[T]{
			key:     key,
			gen:     gen,
			waiters: 1,
			cancel:  cancel,
			done:    make(chan struct{}),
		}
		c.flights[flightKey] = flight
		go func() {
			val, err := loader(callCtx)
			flight.val, flight.err = val, err
			cancel()
			c.mu.Lock()
			isActiveFlight := c.flights[flightKey] == flight
			if isActiveFlight {
				delete(c.flights, flightKey)
			}
			if isActiveFlight && err == nil && ttl > 0 && c.gen == flight.gen {
				if c.entries == nil {
					c.entries = make(map[string]keyedCacheEntry[T])
				}
				capLimit := c.maxEntries
				if capLimit <= 0 {
					capLimit = 32
				}
				if len(c.entries) >= capLimit {
					clear(c.entries)
				}
				c.entries[key] = keyedCacheEntry[T]{val: val, expiresAt: c.clock().Add(ttl)}
			}
			c.mu.Unlock()
			close(flight.done)
		}()
	} else {
		flight.waiters++
	}
	c.mu.Unlock()

	select {
	case <-flight.done:
		return flight.val, flight.err
	case <-ctx.Done():
		c.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			if c.flights[flightKey] == flight {
				delete(c.flights, flightKey)
			}
			flight.cancel()
		}
		c.mu.Unlock()
		var zero T
		return zero, ctx.Err()
	}
}

type oauthChannelDefsResult struct {
	models    []management.AuthModel
	available bool
}

// handlerReadCaches holds short-TTL singleflight caches for strictly secret-free
// management projections. Cross-request TTL caching activates only when the
// handler runs with an active StateCoordinator (live production server) so
// direct-CPA mutation tests remain 100% linearizable without coordinator wiring.
type handlerReadCaches struct {
	healthz          shortReadCache[healthzCPAProbe]
	plugins          shortReadCache[PluginListResponseDTO]
	rawPlugins       shortReadCache[management.PluginList]
	authFiles        shortReadCache[cachedAuthFilesSnapshot]
	overview         shortReadCache[managementOverviewResponse]
	identityDir      shortReadCache[IdentityDirectoryResponse]
	quotaOverview    shortReadCache[quotaOverviewData]
	routingModels    shortReadCache[routingModelsDTO]
	systemInfo       shortReadCache[SystemInfoDTO]
	gatewayModels    keyedReadCache[[]gateway.Model]
	staticModelDefs  keyedReadCache[[]management.AuthModel]
	oauthChannelDefs keyedReadCache[oauthChannelDefsResult]

	prefGen      atomic.Uint64
	authFilesGen atomic.Uint64
	quotaGen     atomic.Uint64
	pluginGen    atomic.Uint64
}

func newHandlerReadCaches(now func() time.Time) *handlerReadCaches {
	return &handlerReadCaches{
		healthz:          shortReadCache[healthzCPAProbe]{now: now},
		plugins:          shortReadCache[PluginListResponseDTO]{now: now},
		rawPlugins:       shortReadCache[management.PluginList]{now: now},
		authFiles:        shortReadCache[cachedAuthFilesSnapshot]{now: now},
		overview:         shortReadCache[managementOverviewResponse]{now: now},
		identityDir:      shortReadCache[IdentityDirectoryResponse]{now: now},
		quotaOverview:    shortReadCache[quotaOverviewData]{now: now},
		routingModels:    shortReadCache[routingModelsDTO]{now: now},
		systemInfo:       shortReadCache[SystemInfoDTO]{now: now},
		gatewayModels:    keyedReadCache[[]gateway.Model]{now: now, maxEntries: 32},
		staticModelDefs:  keyedReadCache[[]management.AuthModel]{now: now, maxEntries: 32},
		oauthChannelDefs: keyedReadCache[oauthChannelDefsResult]{now: now, maxEntries: 32},
	}
}

func (c *handlerReadCaches) invalidateAll() {
	if c == nil {
		return
	}
	c.healthz.Invalidate()
	c.plugins.Invalidate()
	c.rawPlugins.Invalidate()
	c.authFiles.Invalidate()
	c.overview.Invalidate()
	c.identityDir.Invalidate()
	c.quotaOverview.Invalidate()
	c.routingModels.Invalidate()
	c.systemInfo.Invalidate()
	c.gatewayModels.Invalidate()
	c.staticModelDefs.Invalidate()
	c.oauthChannelDefs.Invalidate()
}

func (h *Handler) readCacheTTL(productionTTL time.Duration) time.Duration {
	if h == nil || h.stateCoord == nil || h.cfg.IsDemoMode {
		return 0
	}
	return productionTTL
}

func (h *Handler) readCacheStateKey(parts ...uint64) string {
	var b []byte
	var stateEpoch uint64
	if h != nil && h.stateCoord != nil {
		stateEpoch = h.stateCoord.StateEpoch()
	}
	b = strconv.AppendUint(b, stateEpoch, 10)
	for _, p := range parts {
		b = append(b, ':')
		b = strconv.AppendUint(b, p, 10)
	}
	return string(b)
}

func (h *Handler) readCachedAuthFilesSnapshot(ctx context.Context, client *management.Client) (cachedAuthFilesSnapshot, error) {
	loader := func(loadCtx context.Context) (cachedAuthFilesSnapshot, error) {
		maxEventID, hasMaxEvent := h.latestErrorEventID(loadCtx)
		resp, meta, shared, err := client.AuthFilesWithMetaShared(loadCtx)
		if err != nil {
			return cachedAuthFilesSnapshot{}, err
		}
		if shared {
			// Joined a pre-existing flight started outside this loader (e.g.
			// background catalog sync), so maxEventID may post-date the CPA
			// snapshot; withhold authoritative cooldown clearing for this read.
			hasMaxEvent = false
			maxEventID = 0
		}
		return cachedAuthFilesSnapshot{
			files:            resp.Files,
			meta:             meta,
			maxErrorEventID:  maxEventID,
			hasMaxErrorEvent: hasMaxEvent,
		}, nil
	}
	if h.readCaches != nil && client != nil {
		key := h.readCacheStateKey(h.readCaches.authFilesGen.Load(), client.AuthFilesCacheGen()) + "|" + client.CacheScope()
		snap, err := h.readCaches.authFiles.GetOrLoad(ctx, key, h.readCacheTTL(1500*time.Millisecond), loader)
		if err != nil {
			return cachedAuthFilesSnapshot{}, err
		}
		return cloneCachedAuthFilesSnapshot(snap), nil
	}
	return loader(ctx)
}

func (h *Handler) readCachedAuthFiles(ctx context.Context, client *management.Client) ([]management.AuthFile, error) {
	snap, err := h.readCachedAuthFilesSnapshot(ctx, client)
	if err != nil {
		return nil, err
	}
	return snap.files, nil
}

func (h *Handler) readCachedPluginList(ctx context.Context, client *management.Client) (management.PluginList, error) {
	if client == nil {
		return management.PluginList{}, nil
	}
	loader := func(loadCtx context.Context) (management.PluginList, error) {
		return client.PluginList(loadCtx)
	}
	if h.readCaches != nil {
		key := h.readCacheStateKey(h.readCaches.pluginGen.Load()) + "|" + client.CacheScope()
		list, err := h.readCaches.rawPlugins.GetOrLoad(ctx, key, h.readCacheTTL(2*time.Second), loader)
		if err != nil {
			return management.PluginList{}, err
		}
		return management.ClonePluginList(list), nil
	}
	return loader(ctx)
}

func (h *Handler) readCachedRawPlugins(ctx context.Context, client *management.Client) ([]management.PluginItem, error) {
	list, err := h.readCachedPluginList(ctx, client)
	if err != nil {
		return nil, err
	}
	return list.Plugins, nil
}

// readClientAPIKeys resolves configured client keys from the in-memory
// StateCoordinator when already loaded (0 CPA calls, never triggering a cold
// full-config load on a page read), falling back to client.ClientAPIKeys.
func (h *Handler) readClientAPIKeys(ctx context.Context, client *management.Client) ([]string, error) {
	if h != nil && h.stateCoord != nil {
		if env, ready, err := statecoord.PeekTyped(h.stateCoord, func(state projectedConfigState, _ uint64) ([]string, error) {
			if state.IsBaselineUnknown || (len(state.ClientKeys) == 0 && state.Revision == "") {
				return nil, errStateSliceUnavailable
			}
			return slices.Clone(state.ClientKeys), nil
		}); err == nil && ready {
			return env.Data, nil
		}
	}
	return client.ClientAPIKeys(ctx)
}

// readCachedStaticModelDefinitions caches CPA's built-in per-family static
// model catalog across routing, Model Square, and discovery sweeps when
// StateCoordinator is active (TTL = 0 otherwise so unit tests remain live).
func (h *Handler) readCachedStaticModelDefinitions(ctx context.Context, client *management.Client, family string) ([]management.AuthModel, error) {
	if client == nil {
		return nil, nil
	}
	family = strings.TrimSpace(strings.ToLower(family))
	loader := func(loadCtx context.Context) ([]management.AuthModel, error) {
		return client.StaticModelDefinitions(loadCtx, family)
	}
	if h != nil && h.readCaches != nil {
		key := h.readCacheStateKey(h.readCaches.pluginGen.Load()) + "|" + client.CacheScope() + "|" + family
		models, err := h.readCaches.staticModelDefs.GetOrLoad(ctx, key, h.readCacheTTL(15*time.Minute), loader)
		if err != nil {
			return nil, err
		}
		return slices.Clone(models), nil
	}
	return loader(ctx)
}

func (h *Handler) readCachedOAuthChannelModelDefinitions(ctx context.Context, client *management.Client, provider string) ([]management.AuthModel, bool, error) {
	if client == nil {
		return nil, false, nil
	}
	provider = strings.TrimSpace(strings.ToLower(provider))
	loader := func(loadCtx context.Context) (oauthChannelDefsResult, error) {
		models, available, err := client.OAuthChannelModelDefinitions(loadCtx, provider)
		if err != nil {
			return oauthChannelDefsResult{}, err
		}
		return oauthChannelDefsResult{models: models, available: available}, nil
	}
	if h != nil && h.readCaches != nil {
		key := h.readCacheStateKey(h.readCaches.pluginGen.Load()) + "|" + client.CacheScope() + "|" + provider
		res, err := h.readCaches.oauthChannelDefs.GetOrLoad(ctx, key, h.readCacheTTL(15*time.Minute), loader)
		if err != nil {
			return nil, false, err
		}
		return slices.Clone(res.models), res.available, nil
	}
	res, err := loader(ctx)
	return res.models, res.available, err
}

// readCachedGatewayModels deduplicates concurrent /v1/models calls per
// (gateway, caller key fingerprint) and briefly caches the secret-free model
// list while StateCoordinator is active.
func (h *Handler) readCachedGatewayModels(ctx context.Context, client *management.Client, keyFingerprint, rawKey string) ([]gateway.Model, error) {
	loader := func(loadCtx context.Context) ([]gateway.Model, error) {
		inference, err := gateway.NewClient(client.BaseURL(), rawKey, h.cfg.TLSSkipVerify)
		if err != nil {
			return nil, err
		}
		return inference.ListModels(loadCtx)
	}
	if h != nil && h.readCaches != nil {
		fp := strings.TrimSpace(keyFingerprint)
		if fp == "" && h.repo != nil {
			if derived, err := h.repo.UsageClientKeyFingerprint(rawKey); err == nil {
				fp = derived
			}
		}
		if fp != "" {
			key := h.readCacheStateKey(h.readCaches.authFilesGen.Load(), client.AuthFilesCacheGen()) + "|" + client.CacheScope() + "|" + fp
			models, err := h.readCaches.gatewayModels.GetOrLoad(ctx, key, h.readCacheTTL(5*time.Second), loader)
			if err != nil {
				return nil, err
			}
			return slices.Clone(models), nil
		}
	}
	return loader(ctx)
}

func (h *Handler) invalidateReadCachesForScopes(scopes ...string) {
	if h == nil || h.readCaches == nil {
		return
	}
	if len(scopes) == 0 {
		h.readCaches.authFilesGen.Add(1)
		h.readCaches.quotaGen.Add(1)
		h.readCaches.pluginGen.Add(1)
		h.readCaches.prefGen.Add(1)
		h.readCaches.invalidateAll()
		return
	}
	for _, scope := range scopes {
		switch scope {
		case "management-plugins", "management-plugin-settings", "management-plugin-store":
			h.readCaches.pluginGen.Add(1)
			h.readCaches.plugins.Invalidate()
			h.readCaches.rawPlugins.Invalidate()
			h.readCaches.identityDir.Invalidate()
			h.readCaches.systemInfo.Invalidate()
			h.readCaches.quotaOverview.Invalidate()
			h.readCaches.staticModelDefs.Invalidate()
			h.readCaches.oauthChannelDefs.Invalidate()
		case "management-auth-files":
			h.readCaches.authFilesGen.Add(1)
			h.readCaches.quotaGen.Add(1)
			h.readCaches.authFiles.Invalidate()
			h.readCaches.quotaOverview.Invalidate()
			h.readCaches.overview.Invalidate()
			h.readCaches.identityDir.Invalidate()
			h.readCaches.routingModels.Invalidate()
			h.readCaches.systemInfo.Invalidate()
			h.readCaches.gatewayModels.Invalidate()
		case "management-quota":
			// Persisting local quota observations or attempts changes the
			// rendered quota overview without mutating CPA's credential list.
			h.readCaches.quotaGen.Add(1)
			h.readCaches.quotaOverview.Invalidate()
		case stateScopeIdentityDirectory:
			h.readCaches.prefGen.Add(1)
			h.readCaches.identityDir.Invalidate()
		case warmupStateScope, stateScopeProviderBalances:
			// Stored solely in SQLite; neither is materialized in handlerReadCaches.
		default:
			h.readCaches.authFilesGen.Add(1)
			h.readCaches.quotaGen.Add(1)
			h.readCaches.pluginGen.Add(1)
			h.readCaches.prefGen.Add(1)
			h.readCaches.invalidateAll()
			return
		}
	}
}
