package repository

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

const (
	facetDimensionCount            = 12
	facetResultLimit               = 200
	facetExactCacheLimit           = 32
	facetMaxCachedDaysPerInstance  = 120
	facetMaxDistinctPerDayDim      = 2000
	facetMaxIncrementalCatchupRows = 5000
	usageEventPageCacheLimit       = 64
)

type cachedInstanceEntry struct {
	found    bool
	instance domain.CPAInstance
}

type facetAccum struct {
	requests int64
	rawMask  string
}

type facetDimCounts [facetDimensionCount]map[string]*facetAccum

type facetDayBucket struct {
	counts     facetDimCounts
	overflowed bool
}

type facetInstanceIndex struct {
	dirtySeq    uint64
	appendSeq   uint64
	watermarkID int64
	days        map[int64]*facetDayBucket
}

type facetExactKey struct {
	instanceID string
	fromMS     int64
	toMS       int64
}

type facetExactEntry struct {
	dirtySeq  uint64
	appendSeq uint64
	facets    UsageFacets
}

type cachedEventPageEntry struct {
	dirtySeq         uint64
	appendSeq        uint64
	discoveredResSeq uint64
	page             UsageEventPage
}

type cachedSlidingPageEntry struct {
	fromMS             int64
	toMS               int64
	dirtySeq           uint64
	appendSeq          uint64
	discoveredResSeq   uint64
	page               UsageEventPage
	hasWitness         bool
	witnessTimestampMS int64
}

// usageReadCache holds process-local read caches backed by writeGate mutation
// sequence numbers so every cached entry stays strictly linearizable with all
// committed SQLite writes (including direct SQL in maintenance and tests).
type usageReadCache struct {
	mu sync.Mutex

	instanceSeq uint64
	instances   map[string]cachedInstanceEntry

	discoveredResSeq uint64
	discoveredRes    map[string]map[string]discoveredResourceClaim

	clientKeyAliasesSeq uint64
	clientKeyAliases    map[string]map[string]ClientKeyAlias

	headDirtySeq  uint64
	headAppendSeq uint64
	hasMaxEventID bool
	maxEventID    int64
	eventSpans    map[string][2]int64

	facetExact map[facetExactKey]facetExactEntry
	facetDays  map[string]*facetInstanceIndex

	eventPages   map[string]cachedEventPageEntry
	slidingPages map[string]cachedSlidingPageEntry
}

func newUsageReadCache() *usageReadCache {
	return &usageReadCache{
		instances:        make(map[string]cachedInstanceEntry),
		discoveredRes:    make(map[string]map[string]discoveredResourceClaim),
		clientKeyAliases: make(map[string]map[string]ClientKeyAlias),
		eventSpans:       make(map[string][2]int64),
		facetExact:       make(map[facetExactKey]facetExactEntry),
		facetDays:        make(map[string]*facetInstanceIndex),
		eventPages:       make(map[string]cachedEventPageEntry),
		slidingPages:     make(map[string]cachedSlidingPageEntry),
	}
}

func (r *Repository) readCache() *usageReadCache {
	if r == nil {
		return nil
	}
	return r.cache
}

func (r *Repository) mutationSnap() (mutationSnapshot, bool) {
	if r == nil || r.db == nil || r.db.writeGate == nil || r.cache == nil {
		return mutationSnapshot{}, false
	}
	return r.db.writeGate.snapshot(), true
}

func cloneCPAInstance(src domain.CPAInstance) domain.CPAInstance {
	dst := src
	if src.ManagementKeyCiphertext != nil {
		dst.ManagementKeyCiphertext = append([]byte(nil), src.ManagementKeyCiphertext...)
	}
	if src.ManagementKeyNonce != nil {
		dst.ManagementKeyNonce = append([]byte(nil), src.ManagementKeyNonce...)
	}
	if src.LastSeenAt != nil {
		copied := *src.LastSeenAt
		dst.LastSeenAt = &copied
	}
	return dst
}

func (r *Repository) getCachedInstance(id string, snap mutationSnapshot) (domain.CPAInstance, bool, bool) {
	cache := r.readCache()
	if cache == nil || snap.activeWriters != 0 {
		return domain.CPAInstance{}, false, false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.instanceSeq != snap.cpaInstancesSeq {
		return domain.CPAInstance{}, false, false
	}
	entry, ok := cache.instances[id]
	if !ok {
		return domain.CPAInstance{}, false, false
	}
	if !entry.found {
		return domain.CPAInstance{}, false, true
	}
	return cloneCPAInstance(entry.instance), true, true
}

func (r *Repository) setCachedInstance(id string, instance domain.CPAInstance, found bool, snapBefore, snapAfter mutationSnapshot) {
	cache := r.readCache()
	if cache == nil || snapBefore.activeWriters != 0 || snapAfter.activeWriters != 0 || snapBefore.cpaInstancesSeq != snapAfter.cpaInstancesSeq {
		return
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.instanceSeq != snapAfter.cpaInstancesSeq {
		cache.instanceSeq = snapAfter.cpaInstancesSeq
		clear(cache.instances)
	}
	if len(cache.instances) >= 32 {
		clear(cache.instances)
	}
	var stored domain.CPAInstance
	if found {
		stored = cloneCPAInstance(instance)
	}
	cache.instances[id] = cachedInstanceEntry{found: found, instance: stored}
}

func (r *Repository) discoveredResourceClaimsForInstance(ctx context.Context, instanceID string) (map[string]discoveredResourceClaim, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapBefore, hasGate := r.mutationSnap()
	cache := r.readCache()
	if hasGate && snapBefore.activeWriters == 0 {
		cache.mu.Lock()
		if cache.discoveredResSeq == snapBefore.discoveredResSeq {
			if claims, ok := cache.discoveredRes[instanceID]; ok {
				cache.mu.Unlock()
				return claims, nil
			}
		}
		cache.mu.Unlock()
	}

	rows, err := r.SQL().QueryContext(ctx, `
		SELECT cpa_auth_index, MIN(id), COALESCE(MIN(cpa_resource_name), '')
		FROM discovered_resources
		WHERE instance_id = ? AND cpa_auth_index IS NOT NULL AND cpa_auth_index <> ''
		GROUP BY cpa_auth_index
		HAVING COUNT(1) = 1`, instanceID)
	if err != nil {
		return nil, fmt.Errorf("resolve discovered resources: %w", err)
	}
	claims := make(map[string]discoveredResourceClaim)
	for rows.Next() {
		var authIndex, resID, resName string
		if errScan := rows.Scan(&authIndex, &resID, &resName); errScan != nil {
			rows.Close()
			return nil, fmt.Errorf("scan discovered resource: %w", errScan)
		}
		claims[authIndex] = discoveredResourceClaim{id: resID, name: resName}
	}
	errRows := rows.Err()
	rows.Close()
	if errRows != nil {
		return nil, fmt.Errorf("iterate discovered resources: %w", errRows)
	}

	if hasGate {
		snapAfter, _ := r.mutationSnap()
		if snapBefore.activeWriters == 0 && snapAfter.activeWriters == 0 && snapBefore.discoveredResSeq == snapAfter.discoveredResSeq {
			cache.mu.Lock()
			if cache.discoveredResSeq != snapAfter.discoveredResSeq {
				cache.discoveredResSeq = snapAfter.discoveredResSeq
				clear(cache.discoveredRes)
			}
			if len(cache.discoveredRes) >= 16 {
				clear(cache.discoveredRes)
			}
			cache.discoveredRes[instanceID] = claims
			cache.mu.Unlock()
		}
	}
	return claims, nil
}

func (r *Repository) clientKeyAliasesSnapshot(ctx context.Context, instanceID string) (map[string]ClientKeyAlias, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	snapBefore, hasGate := r.mutationSnap()
	cache := r.readCache()
	if hasGate && snapBefore.activeWriters == 0 {
		cache.mu.Lock()
		if cache.clientKeyAliasesSeq == snapBefore.clientKeyAliasesSeq {
			if aliases, ok := cache.clientKeyAliases[instanceID]; ok {
				cache.mu.Unlock()
				return aliases, nil
			}
		}
		cache.mu.Unlock()
	}

	rows, err := r.SQL().QueryContext(ctx, `
		SELECT key_fingerprint, alias, version, created_at_ms, updated_at_ms
		FROM client_key_aliases
		WHERE instance_id = ?`, instanceID)
	if err != nil {
		return nil, fmt.Errorf("list client key aliases: %w", err)
	}
	aliases := make(map[string]ClientKeyAlias)
	for rows.Next() {
		var entry ClientKeyAlias
		if errScan := rows.Scan(&entry.KeyFingerprint, &entry.Alias, &entry.Version, &entry.CreatedAtMS, &entry.UpdatedAtMS); errScan != nil {
			rows.Close()
			return nil, fmt.Errorf("scan client key alias: %w", errScan)
		}
		aliases[entry.KeyFingerprint] = entry
	}
	errRows := rows.Err()
	rows.Close()
	if errRows != nil {
		return nil, fmt.Errorf("iterate client key aliases: %w", errRows)
	}

	if hasGate {
		snapAfter, _ := r.mutationSnap()
		if snapBefore.activeWriters == 0 && snapAfter.activeWriters == 0 && snapBefore.clientKeyAliasesSeq == snapAfter.clientKeyAliasesSeq {
			cache.mu.Lock()
			if cache.clientKeyAliasesSeq != snapAfter.clientKeyAliasesSeq {
				cache.clientKeyAliasesSeq = snapAfter.clientKeyAliasesSeq
				clear(cache.clientKeyAliases)
			}
			if len(cache.clientKeyAliases) >= 16 {
				clear(cache.clientKeyAliases)
			}
			cache.clientKeyAliases[instanceID] = aliases
			cache.mu.Unlock()
		}
	}
	return aliases, nil
}

func (r *Repository) cachedMaxUsageEventID(ctx context.Context) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	snapBefore, hasGate := r.mutationSnap()
	cache := r.readCache()
	if hasGate && snapBefore.activeWriters == 0 {
		cache.mu.Lock()
		if cache.hasMaxEventID && cache.headDirtySeq == snapBefore.usageDirtySeq && cache.headAppendSeq == snapBefore.usageAppendSeq {
			maxID := cache.maxEventID
			cache.mu.Unlock()
			return maxID, nil
		}
		cache.mu.Unlock()
	}

	var maxID int64
	if err := r.SQL().QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM usage_events`).Scan(&maxID); err != nil {
		return 0, fmt.Errorf("read usage event head id: %w", err)
	}
	if hasGate {
		snapAfter, _ := r.mutationSnap()
		if snapBefore.activeWriters == 0 && snapAfter.activeWriters == 0 &&
			snapBefore.usageDirtySeq == snapAfter.usageDirtySeq && snapBefore.usageAppendSeq == snapAfter.usageAppendSeq {
			cache.mu.Lock()
			if cache.headDirtySeq != snapAfter.usageDirtySeq || cache.headAppendSeq != snapAfter.usageAppendSeq {
				cache.headDirtySeq = snapAfter.usageDirtySeq
				cache.headAppendSeq = snapAfter.usageAppendSeq
				clear(cache.eventSpans)
			}
			cache.maxEventID = maxID
			cache.hasMaxEventID = true
			cache.mu.Unlock()
		}
	}
	return maxID, nil
}

func (r *Repository) cachedUsageEventSpan(ctx context.Context, instanceID string) (firstMS, lastMS int64, err error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	snapBefore, hasGate := r.mutationSnap()
	cache := r.readCache()
	if hasGate && snapBefore.activeWriters == 0 {
		cache.mu.Lock()
		if cache.headDirtySeq == snapBefore.usageDirtySeq && cache.headAppendSeq == snapBefore.usageAppendSeq {
			if span, ok := cache.eventSpans[instanceID]; ok {
				cache.mu.Unlock()
				return span[0], span[1], nil
			}
		}
		cache.mu.Unlock()
	}

	err = r.SQL().QueryRowContext(ctx, `
		SELECT COALESCE((SELECT timestamp_ms FROM usage_events WHERE instance_id = ? ORDER BY timestamp_ms ASC LIMIT 1), 0),
		       COALESCE((SELECT timestamp_ms FROM usage_events WHERE instance_id = ? ORDER BY timestamp_ms DESC LIMIT 1), 0)`,
		instanceID, instanceID).Scan(&firstMS, &lastMS)
	if err != nil {
		return 0, 0, fmt.Errorf("read usage event span: %w", err)
	}
	if hasGate {
		snapAfter, _ := r.mutationSnap()
		if snapBefore.activeWriters == 0 && snapAfter.activeWriters == 0 &&
			snapBefore.usageDirtySeq == snapAfter.usageDirtySeq && snapBefore.usageAppendSeq == snapAfter.usageAppendSeq {
			cache.mu.Lock()
			if cache.headDirtySeq != snapAfter.usageDirtySeq || cache.headAppendSeq != snapAfter.usageAppendSeq {
				cache.headDirtySeq = snapAfter.usageDirtySeq
				cache.headAppendSeq = snapAfter.usageAppendSeq
				cache.hasMaxEventID = false
				clear(cache.eventSpans)
			}
			if len(cache.eventSpans) >= 32 {
				clear(cache.eventSpans)
			}
			cache.eventSpans[instanceID] = [2]int64{firstMS, lastMS}
			cache.mu.Unlock()
		}
	}
	return firstMS, lastMS, nil
}

// --- UsageFacets fast scanner, day-bucket index, and exact-window cache ---

func emptyUsageFacets() UsageFacets {
	return UsageFacets{
		Models:               []UsageFacetValue{},
		Providers:            []UsageFacetValue{},
		APIGroupKey:          []UsageFacetValue{},
		AuthIndexes:          []UsageFacetValue{},
		AccountIDs:           []UsageFacetValue{},
		Sources:              []UsageFacetValue{},
		Executors:            []UsageFacetValue{},
		ModelAliases:         []UsageFacetValue{},
		AuthTypes:            []UsageFacetValue{},
		ReasoningEfforts:     []UsageFacetValue{},
		ServiceTiers:         []UsageFacetValue{},
		ResolvedServiceTiers: []UsageFacetValue{},
	}
}

func cloneUsageFacets(src UsageFacets) UsageFacets {
	return UsageFacets{
		Models:               cloneFacetSlice(src.Models),
		Providers:            cloneFacetSlice(src.Providers),
		APIGroupKey:          cloneFacetSlice(src.APIGroupKey),
		AuthIndexes:          cloneFacetSlice(src.AuthIndexes),
		AccountIDs:           cloneFacetSlice(src.AccountIDs),
		Sources:              cloneFacetSlice(src.Sources),
		Executors:            cloneFacetSlice(src.Executors),
		ModelAliases:         cloneFacetSlice(src.ModelAliases),
		AuthTypes:            cloneFacetSlice(src.AuthTypes),
		ReasoningEfforts:     cloneFacetSlice(src.ReasoningEfforts),
		ServiceTiers:         cloneFacetSlice(src.ServiceTiers),
		ResolvedServiceTiers: cloneFacetSlice(src.ResolvedServiceTiers),
	}
}

func cloneFacetSlice(src []UsageFacetValue) []UsageFacetValue {
	if len(src) == 0 {
		return []UsageFacetValue{}
	}
	dst := make([]UsageFacetValue, len(src))
	copy(dst, src)
	return dst
}

func floorDivDay(tsMS int64) int64 {
	day := tsMS / DayBucketMS
	if tsMS < 0 && tsMS%DayBucketMS != 0 {
		day--
	}
	return day
}

func wholeUTCDaysInside(fromMS, toMS int64) (firstDay, lastDay int64, ok bool) {
	if fromMS > toMS {
		return 0, 0, false
	}
	d0 := floorDivDay(fromMS)
	if d0*DayBucketMS < fromMS {
		d0++
	}
	d1 := floorDivDay(toMS)
	if (d1+1)*DayBucketMS-1 > toMS {
		d1--
	}
	if d0 > d1 {
		return 0, 0, false
	}
	return d0, d1, true
}

func newFacetDimCounts() facetDimCounts {
	var counts facetDimCounts
	for i := range counts {
		counts[i] = make(map[string]*facetAccum)
	}
	return counts
}

func addFacetValues(counts *facetDimCounts, values *[facetDimensionCount]string, mask string) {
	for dimension, value := range values {
		if value == "" {
			continue
		}
		m := counts[dimension]
		entry := m[value]
		if entry == nil {
			entry = &facetAccum{}
			m[value] = entry
		}
		entry.requests++
		// Compare stored masks before normalization, matching SQLite's binary MAX.
		if dimension == 2 && mask > entry.rawMask {
			entry.rawMask = mask
		}
	}
}

func addFacetValuesToDayBucket(bucket *facetDayBucket, values *[facetDimensionCount]string, mask string) {
	if bucket.overflowed {
		return
	}
	for dimension, value := range values {
		if value == "" {
			continue
		}
		m := bucket.counts[dimension]
		if m == nil {
			m = make(map[string]*facetAccum)
			bucket.counts[dimension] = m
		}
		entry := m[value]
		if entry == nil {
			if len(m) >= facetMaxDistinctPerDayDim {
				bucket.overflowed = true
				bucket.counts = facetDimCounts{}
				return
			}
			entry = &facetAccum{}
			m[value] = entry
		}
		entry.requests++
		if dimension == 2 && mask > entry.rawMask {
			entry.rawMask = mask
		}
	}
}

func mergeFacetDimCounts(dst *facetDimCounts, src *facetDimCounts) {
	for dimension := range src {
		for value, srcEntry := range src[dimension] {
			m := dst[dimension]
			dstEntry := m[value]
			if dstEntry == nil {
				dstEntry = &facetAccum{}
				m[value] = dstEntry
			}
			dstEntry.requests += srcEntry.requests
			if dimension == 2 && srcEntry.rawMask > dstEntry.rawMask {
				dstEntry.rawMask = srcEntry.rawMask
			}
		}
	}
}

func finalizeFacetCounts(counts *facetDimCounts) UsageFacets {
	facets := emptyUsageFacets()
	targets := [...]*[]UsageFacetValue{
		&facets.Models, &facets.Providers, &facets.APIGroupKey, &facets.AuthIndexes,
		&facets.Sources, &facets.Executors, &facets.ModelAliases, &facets.AuthTypes,
		&facets.ReasoningEfforts, &facets.ServiceTiers, &facets.ResolvedServiceTiers,
		&facets.AccountIDs,
	}
	for dimension, entries := range counts {
		if len(entries) == 0 {
			continue
		}
		values := make([]UsageFacetValue, 0, len(entries))
		for value, acc := range entries {
			values = append(values, UsageFacetValue{
				Value:    value,
				Requests: acc.requests,
				Mask:     acc.rawMask,
			})
		}
		slices.SortFunc(values, func(left, right UsageFacetValue) int {
			if order := cmp.Compare(right.Requests, left.Requests); order != 0 {
				return order
			}
			return strings.Compare(left.Value, right.Value)
		})
		if len(values) > facetResultLimit {
			values = values[:facetResultLimit]
		}
		if dimension == 2 {
			for index := range values {
				values[index].Mask = security.NormalizeMask(values[index].Mask)
			}
		}
		*targets[dimension] = values
	}
	return facets
}

type tierLookupKey struct {
	provider, executor, response, requested, effective string
}

type tierResolverCache struct {
	entries map[tierLookupKey]string
}

func (c *tierResolverCache) resolve(provider, executor, response, requested, effective string) string {
	key := tierLookupKey{provider, executor, response, requested, effective}
	if c.entries != nil {
		if cached, ok := c.entries[key]; ok {
			return cached
		}
	} else {
		c.entries = make(map[tierLookupKey]string, 16)
	}
	resolved, _ := pricing.ResolveServiceTier(provider, executor, response, requested, effective)
	if len(c.entries) < 256 {
		c.entries[key] = resolved
	}
	return resolved
}

func (r *Repository) scanFacetsRange(
	ctx context.Context,
	instanceID string,
	fromMS, toMS int64,
	totals *facetDimCounts,
	dayBuckets map[int64]*facetDayBucket,
	firstDay, lastDay int64,
) error {
	if fromMS > toMS {
		return nil
	}
	var query string
	if dayBuckets != nil {
		query = `
			SELECT timestamp_ms, model, provider, api_group_key, auth_index, account_id, source, executor_type,
			       COALESCE(model_alias, ''), auth_type, reasoning_effort, service_tier,
			       response_service_tier, effective_service_tier, api_key_mask
			FROM usage_events WHERE instance_id = ? AND timestamp_ms BETWEEN ? AND ?`
	} else {
		query = `
			SELECT model, provider, api_group_key, auth_index, account_id, source, executor_type,
			       COALESCE(model_alias, ''), auth_type, reasoning_effort, service_tier,
			       response_service_tier, effective_service_tier, api_key_mask
			FROM usage_events WHERE instance_id = ? AND timestamp_ms BETWEEN ? AND ?`
	}
	rows, err := r.SQL().QueryContext(ctx, query, instanceID, fromMS, toMS)
	if err != nil {
		return fmt.Errorf("read usage facets: %w", err)
	}
	defer rows.Close()

	var tsMS int64
	var model, provider, apiGroupKey, authIndex, accountID, source, executor string
	var alias, authType, effort, requestedTier, responseTier, effectiveTier, mask string
	var tiers tierResolverCache

	for rows.Next() {
		if dayBuckets != nil {
			if err := rows.Scan(&tsMS, &model, &provider, &apiGroupKey, &authIndex, &accountID, &source, &executor,
				&alias, &authType, &effort, &requestedTier, &responseTier, &effectiveTier, &mask); err != nil {
				return fmt.Errorf("scan usage facets: %w", err)
			}
		} else {
			if err := rows.Scan(&model, &provider, &apiGroupKey, &authIndex, &accountID, &source, &executor,
				&alias, &authType, &effort, &requestedTier, &responseTier, &effectiveTier, &mask); err != nil {
				return fmt.Errorf("scan usage facets: %w", err)
			}
		}
		resolvedTier := tiers.resolve(provider, executor, responseTier, requestedTier, effectiveTier)
		values := [facetDimensionCount]string{
			model, provider, apiGroupKey, authIndex, source, executor,
			alias, authType, effort, requestedTier, resolvedTier, accountID,
		}
		addFacetValues(totals, &values, mask)
		if dayBuckets != nil {
			day := floorDivDay(tsMS)
			if day >= firstDay && day <= lastDay {
				bucket := dayBuckets[day]
				if bucket == nil {
					bucket = &facetDayBucket{}
					dayBuckets[day] = bucket
				}
				addFacetValuesToDayBucket(bucket, &values, mask)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate usage facets: %w", err)
	}
	return rows.Close()
}

type caughtUpFacetRow struct {
	day    int64
	values [facetDimensionCount]string
	mask   string
}

func (r *Repository) catchUpFacetDayIndex(
	ctx context.Context,
	instanceID string,
	dirtySeq uint64,
	oldAppendSeq uint64,
	watermarkID int64,
	targetAppendSeq uint64,
) bool {
	rows, err := r.SQL().QueryContext(ctx, `
		SELECT id, timestamp_ms, model, provider, api_group_key, auth_index, account_id, source, executor_type,
		       COALESCE(model_alias, ''), auth_type, reasoning_effort, service_tier,
		       response_service_tier, effective_service_tier, api_key_mask
		FROM usage_events INDEXED BY idx_usage_events_instance_id
		WHERE instance_id = ? AND id > ?
		ORDER BY id ASC
		LIMIT ?`, instanceID, watermarkID, facetMaxIncrementalCatchupRows+1)
	if err != nil {
		return false
	}
	defer rows.Close()

	var delta []caughtUpFacetRow
	newWatermark := watermarkID
	var id, tsMS int64
	var model, provider, apiGroupKey, authIndex, accountID, source, executor string
	var alias, authType, effort, requestedTier, responseTier, effectiveTier, mask string
	var tiers tierResolverCache

	for rows.Next() {
		if err := rows.Scan(&id, &tsMS, &model, &provider, &apiGroupKey, &authIndex, &accountID, &source, &executor,
			&alias, &authType, &effort, &requestedTier, &responseTier, &effectiveTier, &mask); err != nil {
			return false
		}
		if len(delta) >= facetMaxIncrementalCatchupRows {
			// Too many newly appended rows; clear the index and rebuild via range scan.
			_ = rows.Close()
			cache := r.readCache()
			cache.mu.Lock()
			delete(cache.facetDays, instanceID)
			cache.mu.Unlock()
			return false
		}
		if id > newWatermark {
			newWatermark = id
		}
		resolvedTier := tiers.resolve(provider, executor, responseTier, requestedTier, effectiveTier)
		delta = append(delta, caughtUpFacetRow{
			day: floorDivDay(tsMS),
			values: [facetDimensionCount]string{
				model, provider, apiGroupKey, authIndex, source, executor,
				alias, authType, effort, requestedTier, resolvedTier, accountID,
			},
			mask: mask,
		})
	}
	if err := rows.Err(); err != nil {
		return false
	}
	if err := rows.Close(); err != nil {
		return false
	}

	snapAfter, ok := r.mutationSnap()
	if !ok || snapAfter.activeWriters != 0 || snapAfter.usageDirtySeq != dirtySeq || snapAfter.usageAppendSeq != targetAppendSeq {
		return false
	}
	cache := r.readCache()
	cache.mu.Lock()
	defer cache.mu.Unlock()
	idx := cache.facetDays[instanceID]
	if idx == nil || idx.dirtySeq != dirtySeq || idx.appendSeq != oldAppendSeq || idx.watermarkID != watermarkID {
		return false
	}
	for i := range delta {
		if bucket, covered := idx.days[delta[i].day]; covered {
			addFacetValuesToDayBucket(bucket, &delta[i].values, delta[i].mask)
		}
	}
	idx.watermarkID = newWatermark
	idx.appendSeq = targetAppendSeq
	return true
}

func (r *Repository) getUsageFacetsCached(ctx context.Context, instanceID string, fromMS, toMS int64) (UsageFacets, error) {
	if err := ctx.Err(); err != nil {
		return emptyUsageFacets(), err
	}
	if fromMS > toMS {
		return emptyUsageFacets(), nil
	}

	snapBefore, hasGate := r.mutationSnap()
	cache := r.readCache()
	exactKey := facetExactKey{instanceID: instanceID, fromMS: fromMS, toMS: toMS}
	var slidingCandidate *facetExactKey
	var slidingFacets UsageFacets
	if hasGate && snapBefore.activeWriters == 0 {
		cache.mu.Lock()
		if hit, ok := cache.facetExact[exactKey]; ok &&
			hit.dirtySeq == snapBefore.usageDirtySeq && hit.appendSeq == snapBefore.usageAppendSeq {
			cloned := cloneUsageFacets(hit.facets)
			cache.mu.Unlock()
			return cloned, nil
		}
		var bestSpan int64 = -1
		for k, entry := range cache.facetExact {
			if k.instanceID != instanceID || entry.dirtySeq != snapBefore.usageDirtySeq || entry.appendSeq != snapBefore.usageAppendSeq {
				continue
			}
			// Only consider overlapping windows that slid forward by at most one day.
			if fromMS >= k.fromMS && toMS >= k.toMS && fromMS <= k.toMS && (toMS-k.toMS) <= DayBucketMS && (fromMS-k.fromMS) <= DayBucketMS {
				delta := (fromMS - k.fromMS) + (toMS - k.toMS)
				if bestSpan < 0 || delta < bestSpan {
					bestSpan = delta
					keyCopy := k
					slidingCandidate = &keyCopy
					slidingFacets = entry.facets
				}
			}
		}
		cache.mu.Unlock()
	}

	if slidingCandidate != nil {
		firstEventMS, lastEventMS, spanErr := r.cachedUsageEventSpan(ctx, instanceID)
		if spanErr == nil {
			var probeRanges []UsageTimeRange
			if fromMS > slidingCandidate.fromMS && firstEventMS < fromMS {
				probeRanges = append(probeRanges, UsageTimeRange{FromMS: slidingCandidate.fromMS, ToMS: fromMS - 1})
			}
			if toMS > slidingCandidate.toMS && lastEventMS > slidingCandidate.toMS {
				probeRanges = append(probeRanges, UsageTimeRange{FromMS: slidingCandidate.toMS + 1, ToMS: toMS})
			}
			hasEdgeEvents := false
			var probeErr error
			if len(probeRanges) > 0 {
				hasEdgeEvents, probeErr = r.HasUsageEventsInRanges(ctx, instanceID, probeRanges)
			}
			if probeErr == nil && !hasEdgeEvents {
				snapAfter, _ := r.mutationSnap()
				if snapAfter.activeWriters == 0 &&
					snapAfter.usageDirtySeq == snapBefore.usageDirtySeq &&
					snapAfter.usageAppendSeq == snapBefore.usageAppendSeq {
					r.storeExactFacetCache(exactKey, slidingFacets, snapAfter)
					return cloneUsageFacets(slidingFacets), nil
				}
			}
		}
	}

	firstDay, lastDay, hasWholeDays := wholeUTCDaysInside(fromMS, toMS)
	wholeDayCount := int64(0)
	if hasWholeDays {
		wholeDayCount = lastDay - firstDay + 1
	}
	canUseDayIndex := hasGate && snapBefore.activeWriters == 0 && hasWholeDays && wholeDayCount <= facetMaxCachedDaysPerInstance

	if canUseDayIndex {
		// Check whether an instance day-index exists and needs incremental append catch-up.
		cache.mu.Lock()
		idx := cache.facetDays[instanceID]
		var needCatchup bool
		var catchupWatermark int64
		var catchupOldAppendSeq uint64
		if idx != nil && idx.dirtySeq == snapBefore.usageDirtySeq && len(idx.days) > 0 && idx.appendSeq != snapBefore.usageAppendSeq {
			needCatchup = true
			catchupWatermark = idx.watermarkID
			catchupOldAppendSeq = idx.appendSeq
		}
		cache.mu.Unlock()

		if needCatchup {
			r.catchUpFacetDayIndex(ctx, instanceID, snapBefore.usageDirtySeq, catchupOldAppendSeq, catchupWatermark, snapBefore.usageAppendSeq)
		}

		// Try assembling the whole UTC days from the cached day index.
		var merged facetDimCounts
		assembledFromIndex := false
		cache.mu.Lock()
		idx = cache.facetDays[instanceID]
		if idx != nil && idx.dirtySeq == snapBefore.usageDirtySeq && idx.appendSeq == snapBefore.usageAppendSeq {
			allCovered := true
			for d := firstDay; d <= lastDay; d++ {
				bucket, ok := idx.days[d]
				if !ok || bucket.overflowed {
					allCovered = false
					break
				}
			}
			if allCovered {
				merged = newFacetDimCounts()
				for d := firstDay; d <= lastDay; d++ {
					mergeFacetDimCounts(&merged, &idx.days[d].counts)
				}
				assembledFromIndex = true
			}
		}
		cache.mu.Unlock()

		if assembledFromIndex {
			leftEnd := firstDay*DayBucketMS - 1
			rightStart := (lastDay + 1) * DayBucketMS
			if fromMS <= leftEnd {
				if err := r.scanFacetsRange(ctx, instanceID, fromMS, leftEnd, &merged, nil, 0, 0); err != nil {
					return emptyUsageFacets(), err
				}
			}
			if rightStart <= toMS {
				if err := r.scanFacetsRange(ctx, instanceID, rightStart, toMS, &merged, nil, 0, 0); err != nil {
					return emptyUsageFacets(), err
				}
			}
			snapAfter, _ := r.mutationSnap()
			if snapAfter.activeWriters == 0 &&
				snapAfter.usageDirtySeq == snapBefore.usageDirtySeq &&
				snapAfter.usageAppendSeq == snapBefore.usageAppendSeq {
				facets := finalizeFacetCounts(&merged)
				r.storeExactFacetCache(exactKey, facets, snapAfter)
				return facets, nil
			}
			// A concurrent write landed during the sliver scan; fall through to a fresh full scan.
		}
	}

	// Single-pass full scan, optionally populating the per-instance day-bucket index.
	snapScanBefore, _ := r.mutationSnap()
	populateDays := hasGate && snapScanBefore.activeWriters == 0 && hasWholeDays && wholeDayCount <= facetMaxCachedDaysPerInstance
	var dayBuckets map[int64]*facetDayBucket
	var maxID int64
	if populateDays {
		if err := r.SQL().QueryRowContext(ctx,
			`SELECT COALESCE(MAX(id), 0) FROM usage_events WHERE instance_id = ?`, instanceID).Scan(&maxID); err == nil {
			dayBuckets = make(map[int64]*facetDayBucket, int(wholeDayCount))
		} else {
			populateDays = false
		}
	}

	totals := newFacetDimCounts()
	if err := r.scanFacetsRange(ctx, instanceID, fromMS, toMS, &totals, dayBuckets, firstDay, lastDay); err != nil {
		return emptyUsageFacets(), err
	}
	facets := finalizeFacetCounts(&totals)

	if hasGate {
		snapScanAfter, _ := r.mutationSnap()
		if snapScanBefore.activeWriters == 0 && snapScanAfter.activeWriters == 0 &&
			snapScanBefore.usageDirtySeq == snapScanAfter.usageDirtySeq &&
			snapScanBefore.usageAppendSeq == snapScanAfter.usageAppendSeq {
			r.storeExactFacetCache(exactKey, facets, snapScanAfter)
			if populateDays {
				r.storeFacetDayBuckets(instanceID, firstDay, lastDay, dayBuckets, maxID, snapScanAfter)
			}
		}
	}
	return facets, nil
}

func (r *Repository) storeExactFacetCache(key facetExactKey, facets UsageFacets, snap mutationSnapshot) {
	cache := r.readCache()
	if cache == nil {
		return
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if len(cache.facetExact) >= facetExactCacheLimit {
		clear(cache.facetExact)
	}
	cache.facetExact[key] = facetExactEntry{
		dirtySeq:  snap.usageDirtySeq,
		appendSeq: snap.usageAppendSeq,
		facets:    cloneUsageFacets(facets),
	}
}

func (r *Repository) storeFacetDayBuckets(
	instanceID string,
	firstDay, lastDay int64,
	scanned map[int64]*facetDayBucket,
	maxID int64,
	snap mutationSnapshot,
) {
	cache := r.readCache()
	if cache == nil {
		return
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	idx := cache.facetDays[instanceID]
	if idx == nil || idx.dirtySeq != snap.usageDirtySeq || idx.appendSeq != snap.usageAppendSeq || idx.watermarkID != maxID {
		idx = &facetInstanceIndex{
			dirtySeq:    snap.usageDirtySeq,
			appendSeq:   snap.usageAppendSeq,
			watermarkID: maxID,
			days:        make(map[int64]*facetDayBucket, int(lastDay-firstDay+1)),
		}
		if len(cache.facetDays) >= 8 {
			clear(cache.facetDays)
		}
		cache.facetDays[instanceID] = idx
	}
	for d := firstDay; d <= lastDay; d++ {
		if bucket, ok := scanned[d]; ok {
			idx.days[d] = bucket
		} else {
			idx.days[d] = &facetDayBucket{}
		}
	}
	if len(idx.days) > facetMaxCachedDaysPerInstance {
		days := make([]int64, 0, len(idx.days))
		for d := range idx.days {
			days = append(days, d)
		}
		slices.Sort(days)
		evict := len(days) - facetMaxCachedDaysPerInstance
		for i := 0; i < evict; i++ {
			delete(idx.days, days[i])
		}
	}
}

// --- ListUsageEvents exact and sliding-window page cache ---

func writeTaggedString(b *strings.Builder, tag, s string) {
	if s == "" {
		return
	}
	b.WriteString(tag)
	b.WriteString(strconv.Itoa(len(s)))
	b.WriteByte(':')
	b.WriteString(s)
	b.WriteByte('|')
}

func writeTaggedSlice(b *strings.Builder, tag string, values []string) {
	if len(values) == 0 {
		return
	}
	b.WriteString(tag)
	b.WriteString(strconv.Itoa(len(values)))
	b.WriteByte('[')
	for _, v := range values {
		b.WriteString(strconv.Itoa(len(v)))
		b.WriteByte(':')
		b.WriteString(v)
		b.WriteByte('|')
	}
	b.WriteByte(']')
}

func writeTaggedInt64(b *strings.Builder, tag string, ptr *int64) {
	if ptr == nil {
		return
	}
	b.WriteString(tag)
	b.WriteString(strconv.FormatInt(*ptr, 10))
	b.WriteByte('|')
}

func eventFilterBaseKey(filter UsageEventFilter, limit int, withPluginUsage bool) string {
	var b strings.Builder
	b.Grow(48)
	if withPluginUsage {
		b.WriteString("P1|")
	} else {
		b.WriteString("P0|")
	}
	writeTaggedString(&b, "i=", filter.InstanceID)
	writeTaggedString(&b, "q=", filter.Search)
	writeTaggedSlice(&b, "m=", filter.Models)
	writeTaggedSlice(&b, "rm=", filter.ResponseModels)
	writeTaggedSlice(&b, "ma=", filter.ModelAliases)
	writeTaggedSlice(&b, "p=", filter.Providers)
	writeTaggedSlice(&b, "ak=", filter.APIGroupKeys)
	writeTaggedSlice(&b, "ai=", filter.AuthIndexes)
	writeTaggedSlice(&b, "ac=", filter.AccountIDs)
	writeTaggedSlice(&b, "sr=", filter.Sources)
	writeTaggedSlice(&b, "at=", filter.AuthTypes)
	writeTaggedSlice(&b, "ex=", filter.ExecutorTypes)
	writeTaggedSlice(&b, "re=", filter.ReasoningEfforts)
	writeTaggedSlice(&b, "st=", filter.ServiceTiers)
	writeTaggedSlice(&b, "rs=", filter.ResolvedServiceTiers)
	writeTaggedSlice(&b, "ca=", filter.ClientAgents)
	writeTaggedString(&b, "ep=", filter.Endpoint)
	writeTaggedString(&b, "ua=", filter.UserAgent)
	writeTaggedString(&b, "ri=", filter.RequestID)
	writeTaggedString(&b, "rf=", filter.RegexField)
	writeTaggedString(&b, "rp=", filter.RegexPattern)
	writeTaggedString(&b, "r=", filter.Result)
	writeTaggedInt64(&b, "l0=", filter.MinLatencyMS)
	writeTaggedInt64(&b, "l1=", filter.MaxLatencyMS)
	writeTaggedInt64(&b, "t0=", filter.MinTokens)
	writeTaggedInt64(&b, "t1=", filter.MaxTokens)
	writeTaggedInt64(&b, "c0=", filter.MinCostNanos)
	writeTaggedInt64(&b, "c1=", filter.MaxCostNanos)
	writeTaggedString(&b, "cs=", filter.CostState)
	writeTaggedString(&b, "sm=", filter.ServedModel)
	writeTaggedString(&b, "tr=", filter.Transport)
	writeTaggedString(&b, "fc=", filter.FailureCategory)
	writeTaggedString(&b, "cu=", filter.Cursor)
	b.WriteString("n=")
	b.WriteString(strconv.Itoa(limit))
	return b.String()
}

func eventFilterExactKey(baseKey string, filter UsageEventFilter) string {
	var b strings.Builder
	b.Grow(len(baseKey) + 40)
	b.WriteString(baseKey)
	b.WriteByte('@')
	b.WriteString(strconv.FormatInt(filter.FromMS, 10))
	b.WriteByte(':')
	b.WriteString(strconv.FormatInt(filter.ToMS, 10))
	b.WriteByte(':')
	b.WriteString(strconv.FormatInt(filter.SinceID, 10))
	return b.String()
}

func cloneUsageEventPage(src UsageEventPage) UsageEventPage {
	dst := src
	if len(src.Items) == 0 {
		dst.Items = []UsageEventRow{}
		return dst
	}
	var strCount, intCount, floatCount, boolCount, acctCount, bdCount, pluginCount int
	for i := range src.Items {
		row := &src.Items[i]
		if row.ModelAlias != nil {
			strCount++
		}
		if row.ClientIP != nil {
			strCount++
		}
		if row.XForwardedFor != nil {
			strCount++
		}
		if row.UserAgent != nil {
			strCount++
		}
		if row.ResourceID != nil {
			strCount++
		}
		if row.ResourceName != nil {
			strCount++
		}
		if row.TTFTMS != nil {
			intCount++
		}
		if row.PriceVersionID != nil {
			intCount++
		}
		if row.CostUSD != nil {
			floatCount++
		}
		if row.Stream != nil {
			boolCount++
		}
		if row.Accounting != nil {
			acctCount++
			if row.Accounting.Breakdown != nil {
				bdCount++
			}
		}
		if row.PluginUsage != nil {
			pluginCount++
			if row.PluginUsage.Measurement.Value != nil {
				floatCount++
			}
		}
	}

	// Slab-allocate pointer targets so a 100-row cached page costs ~5 heap
	// allocations instead of ~600 individual boxes while preserving isolation.
	items := make([]UsageEventRow, len(src.Items))
	copy(items, src.Items)
	var strs []string
	if strCount > 0 {
		strs = make([]string, strCount)
	}
	var ints []int64
	if intCount > 0 {
		ints = make([]int64, intCount)
	}
	var floats []float64
	if floatCount > 0 {
		floats = make([]float64, floatCount)
	}
	var bools []bool
	if boolCount > 0 {
		bools = make([]bool, boolCount)
	}
	var accts []usage.TokenAccounting
	if acctCount > 0 {
		accts = make([]usage.TokenAccounting, acctCount)
	}
	var bds []usage.TokenBreakdown
	if bdCount > 0 {
		bds = make([]usage.TokenBreakdown, bdCount)
	}
	var plugins []usage.PluginUsage
	if pluginCount > 0 {
		plugins = make([]usage.PluginUsage, pluginCount)
	}

	var si, ii, fi, bi, ai, di, pi int
	for i := range items {
		row := &items[i]
		if row.ModelAlias != nil {
			strs[si] = *row.ModelAlias
			row.ModelAlias = &strs[si]
			si++
		}
		if row.ClientIP != nil {
			strs[si] = *row.ClientIP
			row.ClientIP = &strs[si]
			si++
		}
		if row.XForwardedFor != nil {
			strs[si] = *row.XForwardedFor
			row.XForwardedFor = &strs[si]
			si++
		}
		if row.UserAgent != nil {
			strs[si] = *row.UserAgent
			row.UserAgent = &strs[si]
			si++
		}
		if row.ResourceID != nil {
			strs[si] = *row.ResourceID
			row.ResourceID = &strs[si]
			si++
		}
		if row.ResourceName != nil {
			strs[si] = *row.ResourceName
			row.ResourceName = &strs[si]
			si++
		}
		if row.TTFTMS != nil {
			ints[ii] = *row.TTFTMS
			row.TTFTMS = &ints[ii]
			ii++
		}
		if row.PriceVersionID != nil {
			ints[ii] = *row.PriceVersionID
			row.PriceVersionID = &ints[ii]
			ii++
		}
		if row.CostUSD != nil {
			floats[fi] = *row.CostUSD
			row.CostUSD = &floats[fi]
			fi++
		}
		if row.Stream != nil {
			bools[bi] = *row.Stream
			row.Stream = &bools[bi]
			bi++
		}
		if row.Accounting != nil {
			accts[ai] = *row.Accounting
			if row.Accounting.Breakdown != nil {
				bds[di] = *row.Accounting.Breakdown
				accts[ai].Breakdown = &bds[di]
				di++
			}
			row.Accounting = &accts[ai]
			ai++
		}
		if row.PluginUsage != nil {
			plugins[pi] = *row.PluginUsage
			if row.PluginUsage.Measurement.Value != nil {
				floats[fi] = *row.PluginUsage.Measurement.Value
				plugins[pi].Measurement.Value = &floats[fi]
				fi++
			}
			row.PluginUsage = &plugins[pi]
			pi++
		}
		if row.StructuredUsage != nil {
			if raw, err := json.Marshal(row.StructuredUsage); err == nil {
				var copied usage.StructuredUsageDetails
				if json.Unmarshal(raw, &copied) == nil {
					row.StructuredUsage = &copied
				}
			}
		}
	}
	dst.Items = items
	return dst
}

func (r *Repository) lookupUsageEventPageCache(
	ctx context.Context,
	filter UsageEventFilter,
	baseKey, exactKey string,
	snap mutationSnapshot,
) (UsageEventPage, bool) {
	cache := r.readCache()
	if cache == nil || snap.activeWriters != 0 {
		return UsageEventPage{}, false
	}
	cache.mu.Lock()
	if entry, ok := cache.eventPages[exactKey]; ok &&
		entry.dirtySeq == snap.usageDirtySeq &&
		entry.appendSeq == snap.usageAppendSeq &&
		entry.discoveredResSeq == snap.discoveredResSeq {
		cloned := cloneUsageEventPage(entry.page)
		cache.mu.Unlock()
		return cloned, true
	}

	// Sliding-window reuse: when no writes occurred and a preset window merely
	// slid forward, prove from the cached witness timestamp and instance max
	// timestamp that neither edge added or dropped any row affecting this page.
	var sliding cachedSlidingPageEntry
	hasSliding := false
	if filter.FromMS > 0 && filter.ToMS > filter.FromMS && strings.TrimSpace(filter.InstanceID) != "" {
		if entry, ok := cache.slidingPages[baseKey]; ok &&
			entry.dirtySeq == snap.usageDirtySeq &&
			entry.appendSeq == snap.usageAppendSeq &&
			entry.discoveredResSeq == snap.discoveredResSeq &&
			filter.FromMS >= entry.fromMS && filter.ToMS >= entry.toMS {
			leftSafe := false
			if entry.page.HasMore {
				leftSafe = entry.hasWitness && entry.witnessTimestampMS >= filter.FromMS
			} else if len(entry.page.Items) == 0 || entry.page.Items[len(entry.page.Items)-1].TimestampMS >= filter.FromMS {
				leftSafe = true
			}
			if leftSafe {
				sliding = entry
				hasSliding = true
			}
		}
	}
	cache.mu.Unlock()

	if !hasSliding {
		return UsageEventPage{}, false
	}
	// If SinceID > 0, reuse only when zero events have been ingested after SinceID.
	if filter.SinceID > 0 {
		maxID, err := r.cachedMaxUsageEventID(ctx)
		if err != nil || maxID > filter.SinceID {
			return UsageEventPage{}, false
		}
	}
	// Prove no rows exist in (sliding.toMS, filter.ToMS] via the cached instance span.
	if filter.ToMS > sliding.toMS {
		_, lastEventMS, err := r.cachedUsageEventSpan(ctx, filter.InstanceID)
		if err != nil || lastEventMS > sliding.toMS {
			return UsageEventPage{}, false
		}
	}
	snapNow, ok := r.mutationSnap()
	if !ok || snapNow.activeWriters != 0 ||
		snapNow.usageDirtySeq != snap.usageDirtySeq ||
		snapNow.usageAppendSeq != snap.usageAppendSeq ||
		snapNow.discoveredResSeq != snap.discoveredResSeq {
		return UsageEventPage{}, false
	}
	cloned := cloneUsageEventPage(sliding.page)
	cloned.ArrivedCount = 0
	return cloned, true
}

func (r *Repository) storeUsageEventPageCache(
	filter UsageEventFilter,
	baseKey, exactKey string,
	page UsageEventPage,
	hasWitness bool,
	witnessTimestampMS int64,
	snapBefore, snapAfter mutationSnapshot,
) {
	cache := r.readCache()
	if cache == nil || snapBefore.activeWriters != 0 || snapAfter.activeWriters != 0 ||
		snapBefore.usageDirtySeq != snapAfter.usageDirtySeq ||
		snapBefore.usageAppendSeq != snapAfter.usageAppendSeq ||
		snapBefore.discoveredResSeq != snapAfter.discoveredResSeq {
		return
	}
	stored := cloneUsageEventPage(page)
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if len(cache.eventPages) >= usageEventPageCacheLimit {
		clear(cache.eventPages)
	}
	cache.eventPages[exactKey] = cachedEventPageEntry{
		dirtySeq:         snapAfter.usageDirtySeq,
		appendSeq:        snapAfter.usageAppendSeq,
		discoveredResSeq: snapAfter.discoveredResSeq,
		page:             stored,
	}
	if filter.FromMS > 0 && filter.ToMS > filter.FromMS && strings.TrimSpace(filter.InstanceID) != "" {
		if len(cache.slidingPages) >= usageEventPageCacheLimit {
			clear(cache.slidingPages)
		}
		slidingPage := stored
		slidingPage.ArrivedCount = 0
		cache.slidingPages[baseKey] = cachedSlidingPageEntry{
			fromMS:             filter.FromMS,
			toMS:               filter.ToMS,
			dirtySeq:           snapAfter.usageDirtySeq,
			appendSeq:          snapAfter.usageAppendSeq,
			discoveredResSeq:   snapAfter.discoveredResSeq,
			page:               slidingPage,
			hasWitness:         hasWitness,
			witnessTimestampMS: witnessTimestampMS,
		}
	}
}
