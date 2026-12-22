package api

import (
	"context"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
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

// handlerReadCaches holds short-TTL singleflight caches for strictly secret-free
// management projections. Cross-request TTL caching activates only when the
// handler runs with an active StateCoordinator (live production server) so
// direct-CPA mutation tests remain 100% linearizable without coordinator wiring.
type handlerReadCaches struct {
	healthz       shortReadCache[healthzCPAProbe]
	plugins       shortReadCache[PluginListResponseDTO]
	authFiles     shortReadCache[cachedAuthFilesSnapshot]
	overview      shortReadCache[managementOverviewResponse]
	identityDir   shortReadCache[IdentityDirectoryResponse]
	quotaOverview shortReadCache[quotaOverviewData]
	routingModels shortReadCache[routingModelsDTO]
	systemInfo    shortReadCache[SystemInfoDTO]

	prefGen      atomic.Uint64
	authFilesGen atomic.Uint64
	quotaGen     atomic.Uint64
	pluginGen    atomic.Uint64
}

func newHandlerReadCaches(now func() time.Time) *handlerReadCaches {
	return &handlerReadCaches{
		healthz:       shortReadCache[healthzCPAProbe]{now: now},
		plugins:       shortReadCache[PluginListResponseDTO]{now: now},
		authFiles:     shortReadCache[cachedAuthFilesSnapshot]{now: now},
		overview:      shortReadCache[managementOverviewResponse]{now: now},
		identityDir:   shortReadCache[IdentityDirectoryResponse]{now: now},
		quotaOverview: shortReadCache[quotaOverviewData]{now: now},
		routingModels: shortReadCache[routingModelsDTO]{now: now},
		systemInfo:    shortReadCache[SystemInfoDTO]{now: now},
	}
}

func (c *handlerReadCaches) invalidateAll() {
	if c == nil {
		return
	}
	c.healthz.Invalidate()
	c.plugins.Invalidate()
	c.authFiles.Invalidate()
	c.overview.Invalidate()
	c.identityDir.Invalidate()
	c.quotaOverview.Invalidate()
	c.routingModels.Invalidate()
	c.systemInfo.Invalidate()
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
			h.readCaches.identityDir.Invalidate()
			h.readCaches.systemInfo.Invalidate()
			h.readCaches.quotaOverview.Invalidate()
		case "management-auth-files":
			h.readCaches.authFilesGen.Add(1)
			h.readCaches.quotaGen.Add(1)
			h.readCaches.authFiles.Invalidate()
			h.readCaches.quotaOverview.Invalidate()
			h.readCaches.overview.Invalidate()
			h.readCaches.identityDir.Invalidate()
			h.readCaches.routingModels.Invalidate()
			h.readCaches.systemInfo.Invalidate()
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
