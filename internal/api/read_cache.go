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
	gen       uint64
	hasEntry  bool
	entryKey  string
	entryVal  T
	expiresAt time.Time
	flights   map[string]*cacheFlight[T]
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
	now := time.Now()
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
	now := time.Now()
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
				c.expiresAt = time.Now().Add(ttl)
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

// handlerReadCaches holds short-TTL singleflight caches for strictly secret-free
// management projections. Cross-request TTL caching activates only when the
// handler runs with an active StateCoordinator (live production server) so
// direct-CPA mutation tests remain 100% linearizable without coordinator wiring.
type handlerReadCaches struct {
	healthz       shortReadCache[healthzCPAProbe]
	plugins       shortReadCache[PluginListResponseDTO]
	authFiles     shortReadCache[[]management.AuthFile]
	overview      shortReadCache[managementOverviewResponse]
	identityDir   shortReadCache[IdentityDirectoryResponse]
	quotaOverview shortReadCache[quotaOverviewData]
	routingModels shortReadCache[routingModelsDTO]
	systemInfo    shortReadCache[SystemInfoDTO]

	prefGen   atomic.Uint64
	quotaGen  atomic.Uint64
	pluginGen atomic.Uint64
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
	var stateVer uint64
	if h != nil && h.stateCoord != nil {
		stateVer = h.stateCoord.Version()
	}
	b = strconv.AppendUint(b, stateVer, 10)
	for _, p := range parts {
		b = append(b, ':')
		b = strconv.AppendUint(b, p, 10)
	}
	return string(b)
}

func (h *Handler) readCachedAuthFiles(ctx context.Context, client *management.Client, extraKeys ...uint64) ([]management.AuthFile, error) {
	loader := func(loadCtx context.Context) ([]management.AuthFile, error) {
		resp, err := client.AuthFiles(loadCtx)
		if err != nil {
			return nil, err
		}
		return resp.Files, nil
	}
	if h.readCaches != nil {
		parts := make([]uint64, 0, 1+len(extraKeys))
		parts = append(parts, h.readCaches.quotaGen.Load())
		parts = append(parts, extraKeys...)
		key := h.readCacheStateKey(parts...)
		files, err := h.readCaches.authFiles.GetOrLoad(ctx, key, h.readCacheTTL(1500*time.Millisecond), loader)
		if err != nil {
			return nil, err
		}
		return management.CloneAuthFiles(files), nil
	}
	return loader(ctx)
}

func (h *Handler) invalidateReadCachesForScopes(scopes ...string) {
	if h == nil || h.readCaches == nil {
		return
	}
	if len(scopes) == 0 {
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
		case "management-auth-files", "management-quota":
			h.readCaches.quotaGen.Add(1)
			h.readCaches.authFiles.Invalidate()
			h.readCaches.quotaOverview.Invalidate()
			h.readCaches.overview.Invalidate()
			h.readCaches.identityDir.Invalidate()
			h.readCaches.routingModels.Invalidate()
			h.readCaches.systemInfo.Invalidate()
		default:
			h.readCaches.invalidateAll()
			return
		}
	}
}
