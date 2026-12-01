package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// The Insights page reads a window once and pivots it in the browser.
//
// Every panel on the page - the metric tiles, the stacked trend, the rankings, the
// key-by-model matrix and the flow - is a different projection of the same usage:
// one window, partitioned by client key, call point, model, provider and
// credential. The cube carries that partition whole, so regrouping or narrowing
// the page is arithmetic on rows already in hand rather than another read, every
// panel describes one snapshot, and a group keeps its colour and rank across them.
// It is bounded by the dimension tuples that were active per bucket, not by
// traffic, and an automatic granularity coarsens rather than exceed
// maxInsightsCubeRows.

// maxInsightsCubeRows bounds one cube. At about a hundred bytes a row before
// compression it keeps the largest response within a few megabytes.
const maxInsightsCubeRows = 60000

// insightsCubeDimensions is the partition every cube row carries, in column order.
var insightsCubeDimensions = []repository.UsageDimension{
	repository.UsageDimensionKey, repository.UsageDimensionCallPoint, repository.UsageDimensionModel,
	repository.UsageDimensionProvider, repository.UsageDimensionCredential, repository.UsageDimensionAuthType,
}

// insightsCubeColumns names a row's cells. The first six are indices: the bucket
// into bucket_starts and the rest into the dictionaries, the credential column
// pointing at an (auth index, auth type) pair. The measures follow; all are
// additive except peak_tps_milli (the trailing column), which merges with max.
var insightsCubeColumns = []string{
	"bucket", "key", "call_point", "model", "provider", "credential",
	"requests", "failures", "input_tokens", "output_tokens", "reasoning_tokens", "cached_tokens",
	"cache_read_tokens", "cache_creation_tokens", "total_tokens", "latency_sum_ms", "ttft_sum_ms",
	"ttft_count", "cost_nanos", "priced_requests", "costed_requests", "net_tokens", "peak_tps_milli",
}

const insightsCubePeakTPSMilliCol = 22

type insightsCubeResponse struct {
	Window insightsWindow `json:"window"`
	// Compare is the period the window is measured against; null for all time.
	Compare      *insightsCompareWindow `json:"compare_window"`
	BucketStarts []int64                `json:"bucket_starts"`
	Dims         insightsDims           `json:"dims"`
	// Columns names each cell of Rows and PreviousRows. All measure columns sum across rows except
	// peak_tps_milli (millitokens/sec, divide by 1000 for tokens/sec), which merges with MAX and is
	// 0 when unmeasured (historical rows pruned before upgrade cannot be backfilled).
	Columns []string  `json:"columns"`
	Rows    [][]int64 `json:"rows"`
	// PreviousRows are the comparison period's per-bucket totals per dimension tuple,
	// carrying the same columns as Rows so the client can compute outlier-robust baselines
	// under arbitrary dimension filters.
	PreviousRows [][]int64        `json:"previous_rows"`
	Coverage     insightsCoverage `json:"coverage"`
}

type insightsDims struct {
	Keys        []insightsKey        `json:"keys"`
	CallPoints  []string             `json:"call_points"`
	Models      []string             `json:"models"`
	Providers   []string             `json:"providers"`
	Credentials []insightsCredential `json:"credentials"`
}

// insightsKey names a client key by its fingerprint. The key itself never leaves
// the server: the alias is the operator's name for it and the mask the display
// form its last retained request carried.
type insightsKey struct {
	ID    string `json:"id"`
	Alias string `json:"alias,omitempty"`
	Mask  string `json:"mask,omitempty"`
	// IsClientKey is false for traffic that reached CPA without a client key,
	// which CPA labels with a provider or endpoint instead of a fingerprint.
	IsClientKey bool `json:"is_client_key"`
}

type insightsCredential struct {
	AuthIndex string `json:"auth_index"`
	AuthType  string `json:"auth_type"`
}

type insightsCoverage struct {
	FactRequests   int64 `json:"fact_requests"`
	DetailRequests int64 `json:"detail_requests"`
}

// insightsZone is the OMC Time Zone, which every civil window and bucket follows.
func (h *Handler) insightsZone() *time.Location {
	if h.repo != nil && h.repo.Timezone() != nil && h.repo.Timezone().Location() != nil {
		return h.repo.Timezone().Location()
	}
	return time.UTC
}

// insightsRangeFromRequest resolves the window on the handler's clock and widens
// it the way every facts read is widened behind the retention horizon.
func (h *Handler) insightsRangeFromRequest(ctx context.Context, request *http.Request) (insightsRange, string, error) {
	zone := h.insightsZone()
	resolved, message, err := resolveInsightsRange(request.URL.Query(), h.now(), zone, func() (*int64, error) {
		return h.repo.FirstUsageRecordMS(ctx, defaultInstanceID())
	})
	resolved.zone = zone
	return resolved, message, err
}

// @Summary Query multi-dimensional insights cube
// @Description Return usage facts partitioned by bucket, client key, call point, model, provider, and credential. Measure cells sum across rows except peak_tps_milli (single-request generation throughput in millitokens/sec; divide by 1000 for tokens/sec), which merges with MAX and reflects newly recorded plus upgrade-retained events (0 when unmeasured).
// @Tags Insights
// @Produce json
// @Security CookieAuth
// @Param preset query string false "Insights time preset (today, yesterday, this_week, last_week, this_month, last_month, 24h, 7d, 30d, 90d, all)"
// @Param from query integer false "Custom window start timestamp in Unix milliseconds"
// @Param to query integer false "Custom window end timestamp in Unix milliseconds"
// @Param compare query string false "Comparison window mode"
// @Param client_agent query []string false "Client program filters; the window then starts no earlier than request-record retention" collectionFormat(multi)
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} insightsCubeResponse
// @Success 304 "Not Modified"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/insights/cube [get]
func (h *Handler) insightsCube(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()
	resolved, message, err := h.insightsRangeFromRequest(ctx, request)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("resolve insights window: %w", err))
		return
	}
	if message != "" {
		writeError(writer, http.StatusBadRequest, message)
		return
	}
	zone := h.insightsZone()
	window := resolved.window
	clientAgents := insightsClientAgents(request)

	scope, cacheEnabled := h.analyticsRequestCacheable(writer, request)
	var wm repository.AnalyticsWatermark
	var filterDigest string
	if cacheEnabled {
		if readWM, wmErr := h.repo.AnalyticsWatermark(ctx, defaultInstanceID()); wmErr == nil {
			wm = readWM
			filterDigest = h.analyticsFilterDigest(request)
		} else {
			cacheEnabled = false
		}
	} else if !h.analyticsCacheEnabled() {
		h.recordAnalyticsBypass("insights_cube")
	}

	refNowMS := h.now().UTC().UnixMilli()
	var compFromReq, compToReq int64
	hasCompReq := resolved.compare != nil
	var compGridReq compareGridSig
	if hasCompReq {
		compFromReq, compToReq = resolved.compare.FromMS, resolved.compare.ToMS
		compGridReq = computeCompareGridSig(compFromReq, compToReq, zone)
	}
	sealedWindow := cacheEnabled && isSealedInsightsWindow(window, refNowMS)
	var sealedRespKey string
	if sealedWindow {
		sealedRespKey = fmt.Sprintf("resp|insights_cube|%s|%s|%d|%d|%s|%t|%d|%d|%s|%s",
			scope, window.Preset, window.FromMS, window.ToMS, window.Bucket, resolved.isAutoBucket, compFromReq, compToReq, zone.String(), filterDigest)
		if h.tryServeSealedResponse(ctx, writer, request, "insights_cube", scope, filterDigest, sealedRespKey, wm) {
			return
		}
	}

	var slideKey string
	if cacheEnabled && !sealedWindow {
		slideKey = fmt.Sprintf("slide|insights_cube|%s|%s|%t|%s|%t|%s|%s",
			scope, window.Preset, window.OpenEnd, window.Bucket, resolved.isAutoBucket, zone.String(), filterDigest)
		if window.Preset == "custom" {
			slideKey = fmt.Sprintf("slide|insights_cube|%s|custom|%d|%t|%s|%t|%s|%s",
				scope, window.FromMS, window.OpenEnd, window.Bucket, resolved.isAutoBucket, zone.String(), filterDigest)
		}
		if raw, ok := h.analyticsCache.responses.get(slideKey, time.Now()); ok {
			if entry, ok := raw.(*insightsCubeSlidingEntry); ok && entry.hasComp == hasCompReq && window.ToMS >= wm.DetailHorizonMS {
				effectiveFromForStarts := window.FromMS
				if entry.response.Window.Widened || entry.response.Window.Clipped {
					effectiveFromForStarts = entry.response.Window.FromMS
				}
				starts := entry.response.Window.Bucket.bucketStarts(effectiveFromForStarts, window.ToMS, zone)
				firstB, lastB := int64(0), int64(0)
				if len(starts) > 0 {
					firstB, lastB = starts[0], starts[len(starts)-1]
				}
				gridOK := len(starts) == entry.bucketCount && firstB == entry.firstBucketMS && lastB == entry.lastBucketMS
				behindHorizon := wm.DetailHorizonMS > 0 && window.FromMS < wm.DetailHorizonMS
				boundsOK := (!entry.response.Window.Widened && !entry.response.Window.Clipped && !entry.compareWidened && !behindHorizon) ||
					(entry.fromMS == window.FromMS && (!hasCompReq || (entry.compFromMS == compFromReq && entry.compToMS == compToReq)))
				if gridOK && boundsOK {
					var compSlivers []repository.UsageTimeRange
					compOK := true
					if hasCompReq {
						if entry.compCoarsened || entry.compGrid != compGridReq {
							compOK = false
						} else {
							compSlivers, compOK = comparisonSlivers(entry.compFromMS, entry.compToMS, compFromReq, compToReq, wm)
						}
					}
					if compOK && h.canReuseSlidingWatermark(ctx, entry.watermark, wm, entry.fromMS, entry.toMS, window.FromMS, window.ToMS, compSlivers...) {
						resp := entry.response
						if !resp.Window.Widened && !resp.Window.Clipped {
							resp.Window.FromMS = window.FromMS
						}
						resp.Window.ToMS = window.ToMS
						if resp.Compare != nil && resolved.compare != nil && !entry.compareWidened {
							c := *resolved.compare
							resp.Compare = &c
						}
						h.writeAnalyticsResponse(writer, request, "insights_cube", scope, filterDigest, wm, resp, false, "hit")
						return
					}
				}
			}
		}
	}

	buildCube := func(useCache bool) (insightsCubeResponse, []int64, int64, bool, bool, bool, int, string, error) {
		win := resolved.window
		effectiveEndMS := max(resolved.window.ToMS, compToReq)
		var current repository.UsageFactResult
		var starts []int64
		var rows [][]int64
		reusedSeg := false
		builder := newInsightsDictionary()
		for {
			factQuery := repository.UsageFactQuery{
				InstanceID: defaultInstanceID(), FromMS: win.FromMS, ToMS: win.ToMS,
				Calendar:   &repository.UsageCalendar{Location: zone, Unit: win.Bucket.calendarUnit()},
				Dimensions: insightsCubeDimensions, ClientAgents: clientAgents,
			}
			var qErr error
			if useCache {
				var segHit bool
				current, segHit, qErr = h.queryUsageFactsCached(ctx, scope, filterDigest, wm, factQuery, isAnchoredInsightsWindow(win), sealedWindow)
				reusedSeg = reusedSeg || segHit
			} else {
				current, qErr = h.repo.QueryUsageFacts(ctx, factQuery)
			}
			if qErr != nil {
				return insightsCubeResponse{}, nil, 0, false, false, false, http.StatusInternalServerError, "", fmt.Errorf("query insights cube: %w", qErr)
			}
			effectiveEndMS = max(effectiveEndMS, current.ToMS)
			starts = win.Bucket.bucketStarts(current.FromMS, current.ToMS, zone)
			rows = builder.bucketedRows(current.Rows, starts, win.Bucket, zone)
			if len(rows) <= maxInsightsCubeRows {
				break
			}
			coarser, canCoarsen := insightsCoarser[win.Bucket]
			if !resolved.isAutoBucket || !canCoarsen {
				return insightsCubeResponse{}, nil, 0, false, false, false, http.StatusBadRequest, "the window holds too many combinations at this bucket; choose a coarser one", nil
			}
			win.Bucket = coarser
			builder = newInsightsDictionary()
		}
		win.Clipped = current.Clipped
		win.Widened = !current.Clipped && (current.FromMS != win.FromMS || current.ToMS != win.ToMS)
		win.FromMS, win.ToMS = current.FromMS, current.ToMS

		resp := insightsCubeResponse{
			Window: win, Compare: resolved.compare, BucketStarts: starts, Columns: insightsCubeColumns,
			Rows: rows, PreviousRows: [][]int64{},
			Coverage: insightsCoverage{FactRequests: current.FactRequests, DetailRequests: current.DetailRequests},
		}
		compareWidened := false
		compCoarsened := false
		if resolved.compare != nil {
			prevBucketMS, prevCalendar, prevBucket := compareBucketSpec(resolved.compare.FromMS, resolved.compare.ToMS, zone)
			compIsSealed := sealedWindow || isCalendarPreset(win.Preset)
			prevQuery := repository.UsageFactQuery{
				InstanceID: defaultInstanceID(), FromMS: resolved.compare.FromMS, ToMS: resolved.compare.ToMS,
				BucketMS: prevBucketMS, Calendar: prevCalendar, Dimensions: insightsCubeDimensions, ClientAgents: clientAgents,
			}
			var previous repository.UsageFactResult
			var errPrevious error
			if useCache {
				var segHit bool
				previous, segHit, errPrevious = h.queryUsageFactsCached(ctx, scope, filterDigest, wm, prevQuery, compIsSealed, compIsSealed)
				reusedSeg = reusedSeg || segHit
			} else {
				previous, errPrevious = h.repo.QueryUsageFacts(ctx, prevQuery)
			}
			if errPrevious != nil {
				return insightsCubeResponse{}, nil, 0, false, false, false, http.StatusInternalServerError, "", fmt.Errorf("query insights comparison: %w", errPrevious)
			}
			effectiveEndMS = max(effectiveEndMS, previous.ToMS)
			// A client read's comparison reaching behind the request-record horizon has
			// no records left to compare with; an empty period would read as zero usage.
			if previous.Clipped {
				resp.Compare = nil
			} else if prevCalendar != nil {
				compareWidened = previous.FromMS != resolved.compare.FromMS || previous.ToMS != resolved.compare.ToMS
				resp.Compare = &insightsCompareWindow{FromMS: previous.FromMS, ToMS: previous.ToMS}
				prevStarts := prevBucket.bucketStarts(previous.FromMS, previous.ToMS, zone)
				resp.PreviousRows = builder.bucketedRows(previous.Rows, prevStarts, prevBucket, zone)
				for len(resp.PreviousRows) > maxInsightsCubeRows && (prevBucket == insightsBucketHour || prevBucket == insightsBucketDay) {
					compCoarsened = true
					if prevBucket == insightsBucketHour {
						prevBucket = insightsBucketDay
						prevCalendar.Unit = repository.UsageCalendarDay
					} else {
						prevBucket = insightsBucketWeek
						prevCalendar.Unit = repository.UsageCalendarWeek
					}
					coarseQuery := repository.UsageFactQuery{
						InstanceID: defaultInstanceID(), FromMS: resolved.compare.FromMS, ToMS: resolved.compare.ToMS,
						Calendar: prevCalendar, Dimensions: insightsCubeDimensions, ClientAgents: clientAgents,
					}
					var previousCoarse repository.UsageFactResult
					var errCoarse error
					if useCache {
						var segHit bool
						previousCoarse, segHit, errCoarse = h.queryUsageFactsCached(ctx, scope, filterDigest, wm, coarseQuery, compIsSealed, compIsSealed)
						reusedSeg = reusedSeg || segHit
					} else {
						previousCoarse, errCoarse = h.repo.QueryUsageFacts(ctx, coarseQuery)
					}
					if errCoarse != nil {
						return insightsCubeResponse{}, nil, 0, false, false, false, http.StatusInternalServerError, "", fmt.Errorf("query insights comparison: %w", errCoarse)
					}
					effectiveEndMS = max(effectiveEndMS, previousCoarse.ToMS)
					compareWidened = previousCoarse.FromMS != resolved.compare.FromMS || previousCoarse.ToMS != resolved.compare.ToMS
					resp.Compare = &insightsCompareWindow{FromMS: previousCoarse.FromMS, ToMS: previousCoarse.ToMS}
					prevStarts = prevBucket.bucketStarts(previousCoarse.FromMS, previousCoarse.ToMS, zone)
					resp.PreviousRows = builder.bucketedRows(previousCoarse.Rows, prevStarts, prevBucket, zone)
				}
			} else {
				compareWidened = previous.FromMS != resolved.compare.FromMS || previous.ToMS != resolved.compare.ToMS
				resp.Compare = &insightsCompareWindow{FromMS: previous.FromMS, ToMS: previous.ToMS}
				firstStart := (previous.FromMS / prevBucketMS) * prevBucketMS
				for _, row := range previous.Rows {
					bucketIdx := (row.StartMS - firstStart) / prevBucketMS
					resp.PreviousRows = append(resp.PreviousRows, builder.row(bucketIdx, row))
				}
			}
			if len(resp.PreviousRows) > maxInsightsCubeRows {
				return insightsCubeResponse{}, nil, 0, false, false, false, http.StatusBadRequest, "the comparison window holds too many combinations; choose a narrower range", nil
			}
		}
		resp.Rows = builder.remap(resp.Rows, 1)
		resp.PreviousRows = builder.remap(resp.PreviousRows, 1)
		dims, errDims := builder.dimensions(ctx, h.repo)
		if errDims != nil {
			return insightsCubeResponse{}, nil, 0, false, false, false, http.StatusInternalServerError, "", fmt.Errorf("name insights keys: %w", errDims)
		}
		resp.Dims = dims
		return resp, starts, effectiveEndMS, compareWidened, compCoarsened, reusedSeg, http.StatusOK, "", nil
	}

	response, starts, effectiveEndMS, compareWidened, compCoarsened, reusedSeg, status, errMsg, buildErr := buildCube(cacheEnabled)
	if buildErr != nil {
		writeInternalError(writer, buildErr)
		return
	}
	if status != http.StatusOK {
		writeError(writer, status, errMsg)
		return
	}
	if !cacheEnabled {
		writeJSON(writer, http.StatusOK, response)
		return
	}
	if _, consistent := h.analyticsWatermarkUnchanged(ctx, wm); !consistent {
		freshResp, _, _, _, _, _, freshStatus, freshMsg, freshErr := buildCube(false)
		if freshErr != nil {
			writeInternalError(writer, freshErr)
			return
		}
		if freshStatus != http.StatusOK {
			writeError(writer, freshStatus, freshMsg)
			return
		}
		writeJSON(writer, http.StatusOK, freshResp)
		return
	}
	outcome := "miss"
	if reusedSeg {
		outcome = "partial_hit"
	}
	payload, ok := h.writeAnalyticsResponse(writer, request, "insights_cube", scope, filterDigest, wm, response, false, outcome)
	if !ok {
		return
	}
	if sealedWindow {
		h.storeSealedResponse(sealedRespKey, wm, effectiveEndMS, false, filterDigest, payload)
		return
	}
	firstB, lastB := int64(0), int64(0)
	if len(starts) > 0 {
		firstB, lastB = starts[0], starts[len(starts)-1]
	}
	h.analyticsCache.responses.set(slideKey, &insightsCubeSlidingEntry{
		watermark:      wm,
		fromMS:         resolved.window.FromMS,
		toMS:           resolved.window.ToMS,
		compFromMS:     compFromReq,
		compToMS:       compToReq,
		hasComp:        hasCompReq,
		compareWidened: compareWidened,
		compCoarsened:  compCoarsened,
		compGrid:       compGridReq,
		firstBucketMS:  firstB,
		lastBucketMS:   lastB,
		bucketCount:    len(starts),
		response:       response,
	}, estimateInsightsCubeSlidingBytes(response, len(payload)), analyticsSlidingTTL, time.Now())
}

// insightsDictionary assigns each dimension value an index while rows are built,
// then sorts the dictionaries so a response is stable for the same data.
type insightsDictionary struct {
	values [4]map[string]int
	// credentials are keyed by auth index and type together.
	credentials map[insightsCredential]int
}

func newInsightsDictionary() *insightsDictionary {
	dictionary := &insightsDictionary{credentials: map[insightsCredential]int{}}
	for index := range dictionary.values {
		dictionary.values[index] = map[string]int{}
	}
	return dictionary
}

func dictionaryIndex(values map[string]int, value string) int64 {
	if index, known := values[value]; known {
		return int64(index)
	}
	values[value] = len(values)
	return int64(len(values) - 1)
}

// projectInsightsFactMeasures reads the additive per-event token partitions
// folded by the repository. No post-SUM dialect inference runs here; the single
// fallback covers synthetic empty-partition rows in unit-test fixtures that
// bypass AggregateUsageFacts and QueryUsageFacts's event arm.
func projectInsightsFactMeasures(m repository.UsageMeasures) (repository.UsageMeasures, int64) {
	cacheWrite := max(m.CacheCreationTokens, 0)
	reasoning := max(m.ReasoningTokens, 0)
	promptTotal := m.Accounting.PromptTokens
	completionTotal := m.Accounting.CompletionTokens
	cacheRead := m.Accounting.EffectiveCacheReadTokens
	effectiveTotal := m.Accounting.EffectiveTotalTokens
	if promptTotal == 0 && completionTotal == 0 && cacheRead == 0 && effectiveTotal == 0 &&
		(m.InputTokens > 0 || m.OutputTokens > 0 || m.CachedTokens > 0 || m.CacheReadTokens > 0 || cacheWrite > 0 || m.TotalTokens > 0) {
		promptTotal, completionTotal, cacheRead, effectiveTotal = repository.NormalizeEventPartition(repository.EventPartitionInput{
			IsCanonical:         m.Requests > 0 && m.Accounting.CanonicalRequests == m.Requests,
			InputTokens:         m.InputTokens,
			OutputTokens:        m.OutputTokens,
			ReasoningTokens:     m.ReasoningTokens,
			CachedTokens:        m.CachedTokens,
			CacheReadTokens:     m.CacheReadTokens,
			CacheCreationTokens: m.CacheCreationTokens,
			TotalTokens:         m.TotalTokens,
		})
	}
	uncachedInput := max(promptTotal-cacheRead-cacheWrite, 0)
	netTokens := uncachedInput + completionTotal

	m.InputTokens = promptTotal
	m.OutputTokens = completionTotal
	m.ReasoningTokens = reasoning
	m.CachedTokens = cacheRead
	m.CacheReadTokens = cacheRead
	m.CacheCreationTokens = cacheWrite
	m.TotalTokens = effectiveTotal
	return m, netTokens
}

// row encodes one fact row with provisional dictionary indices.
func (dictionary *insightsDictionary) row(bucket int64, fact repository.UsageFactRow) []int64 {
	credential := insightsCredential{AuthIndex: fact.Keys[4], AuthType: fact.Keys[5]}
	credentialIndex, known := dictionary.credentials[credential]
	if !known {
		credentialIndex = len(dictionary.credentials)
		dictionary.credentials[credential] = credentialIndex
	}
	measures, netTokens := projectInsightsFactMeasures(fact.UsageMeasures)
	return []int64{
		bucket, dictionaryIndex(dictionary.values[0], fact.Keys[0]), dictionaryIndex(dictionary.values[1], fact.Keys[1]),
		dictionaryIndex(dictionary.values[2], fact.Keys[2]), dictionaryIndex(dictionary.values[3], fact.Keys[3]), int64(credentialIndex),
		measures.Requests, measures.Failures, measures.InputTokens, measures.OutputTokens, measures.ReasoningTokens,
		measures.CachedTokens, measures.CacheReadTokens, measures.CacheCreationTokens, measures.TotalTokens,
		measures.LatencySumMS, measures.TTFTSumMS, measures.TTFTCount, measures.CostNanos,
		measures.PricedRequests, measures.CostedRequests, netTokens, measures.PeakTPSMilli,
	}
}

// bucketedRows places each fact row on the bucket grid and merges rows that land in
// one bucket - the local days of a month, which the repository returns separately.
func (dictionary *insightsDictionary) bucketedRows(facts []repository.UsageFactRow, starts []int64, bucket insightsBucket, zone *time.Location) [][]int64 {
	positions := make(map[int64]int64, len(starts))
	for index, start := range starts {
		positions[start] = int64(index)
	}
	needsRealign := bucket == insightsBucketMonth
	rows := make([][]int64, 0, len(facts))
	merged := make(map[[6]int64]int, len(facts))
	for _, fact := range facts {
		startMS := fact.StartMS
		if needsRealign {
			startMS = bucket.bucketStart(time.UnixMilli(startMS), zone).UnixMilli()
		}
		position, onGrid := positions[startMS]
		if !onGrid {
			position, onGrid = positions[bucket.bucketStart(time.UnixMilli(fact.StartMS), zone).UnixMilli()]
			if !onGrid {
				continue
			}
		}
		encoded := dictionary.row(position, fact)
		var identity [6]int64
		copy(identity[:], encoded[:6])
		if rowIdx, seen := merged[identity]; seen {
			existing := rows[rowIdx]
			for column := 6; column < len(encoded); column++ {
				if column == insightsCubePeakTPSMilliCol {
					existing[column] = max(existing[column], encoded[column])
				} else {
					existing[column] += encoded[column]
				}
			}
			continue
		}
		merged[identity] = len(rows)
		rows = append(rows, encoded)
	}
	return rows
}

// sortedIndex maps provisional indices onto the sorted order of their values.
func sortedIndex[T comparable](values map[T]int, less func(left, right T) bool) ([]T, []int64) {
	sorted := make([]T, 0, len(values))
	for value := range values {
		sorted = append(sorted, value)
	}
	sort.Slice(sorted, func(left, right int) bool { return less(sorted[left], sorted[right]) })
	remap := make([]int64, len(values))
	for position, value := range sorted {
		remap[values[value]] = int64(position)
	}
	return sorted, remap
}

// remap rewrites provisional indices to the sorted dictionaries. offset is where the
// dimension columns start: 1 after a bucket column, 0 without one.
func (dictionary *insightsDictionary) remap(rows [][]int64, offset int) [][]int64 {
	var remaps [5][]int64
	for index := range dictionary.values {
		_, remaps[index] = sortedIndex(dictionary.values[index], func(left, right string) bool { return left < right })
	}
	_, remaps[4] = sortedIndex(dictionary.credentials, lessCredential)
	for _, row := range rows {
		for dimension, remap := range remaps {
			row[offset+dimension] = remap[row[offset+dimension]]
		}
	}
	return rows
}

func lessCredential(left, right insightsCredential) bool {
	if left.AuthIndex != right.AuthIndex {
		return left.AuthIndex < right.AuthIndex
	}
	return left.AuthType < right.AuthType
}

// dimensions renders the sorted dictionaries, naming each client key.
func (dictionary *insightsDictionary) dimensions(ctx context.Context, repo *repository.Repository) (insightsDims, error) {
	sortedStrings := func(values map[string]int) []string {
		sorted, _ := sortedIndex(values, func(left, right string) bool { return left < right })
		return sorted
	}
	keyIDs := sortedStrings(dictionary.values[0])
	fingerprints := make([]string, 0, len(keyIDs))
	for _, id := range keyIDs {
		if strings.HasPrefix(id, "hmac:") {
			fingerprints = append(fingerprints, id)
		}
	}
	aliases, err := repo.ClientKeyAliasesFor(ctx, defaultInstanceID(), fingerprints)
	if err != nil {
		return insightsDims{}, err
	}
	masks, err := repo.ClientKeyMasksFor(ctx, defaultInstanceID(), fingerprints)
	if err != nil {
		return insightsDims{}, err
	}
	dims := insightsDims{
		Keys:       make([]insightsKey, 0, len(keyIDs)),
		CallPoints: sortedStrings(dictionary.values[1]), Models: sortedStrings(dictionary.values[2]),
		Providers: sortedStrings(dictionary.values[3]),
	}
	for _, id := range keyIDs {
		dims.Keys = append(dims.Keys, insightsKey{ID: id, Alias: aliases[id], Mask: security.NormalizeMask(masks[id]), IsClientKey: strings.HasPrefix(id, "hmac:")})
	}
	dims.Credentials, _ = sortedIndex(dictionary.credentials, lessCredential)
	return dims, nil
}

// insightsRhythmResponse is the window's usage by local weekday and hour.
type insightsRhythmResponse struct {
	Window insightsWindow `json:"window"`
	// Cells hold all 168 weekday-hour slots, Monday first, zero where nothing ran.
	Cells []insightsRhythmCell `json:"cells"`
}

type insightsRhythmCell struct {
	// Weekday counts from Monday (0) to Sunday (6).
	Weekday     int   `json:"weekday"`
	Hour        int   `json:"hour"`
	Requests    int64 `json:"requests"`
	TotalTokens int64 `json:"total_tokens"`
	NetTokens   int64 `json:"net_tokens"`
	CostNanos   int64 `json:"cost_nanos"`
}

// insightsClientAgents reads the client program filter, each value once. It is
// not one of the dimension filters: client attribution is read from its own
// rollups, so it changes where a read comes from rather than narrowing a column.
func insightsClientAgents(request *http.Request) []string {
	var agents []string
	for _, value := range request.URL.Query()["client_agent"] {
		if trimmed := strings.TrimSpace(value); trimmed != "" && !slices.Contains(agents, trimmed) {
			agents = append(agents, trimmed)
		}
	}
	return agents
}

// insightsRhythmFilters reads the filter vocabulary the request list already uses.
// A raw client key is fingerprinted, so the key itself is never a query value.
func (h *Handler) insightsRhythmFilters(request *http.Request) map[repository.UsageDimension][]string {
	query := request.URL.Query()
	filters := map[repository.UsageDimension][]string{}
	for parameter, dimension := range map[string]repository.UsageDimension{
		"model_alias": repository.UsageDimensionCallPoint, "model": repository.UsageDimensionModel,
		"provider": repository.UsageDimensionProvider, "auth_index": repository.UsageDimensionCredential,
	} {
		for _, value := range query[parameter] {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				filters[dimension] = append(filters[dimension], trimmed)
			}
		}
	}
	for _, value := range query["api_key"] {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		filters[repository.UsageDimensionKey] = append(filters[repository.UsageDimensionKey], trimmed)
		// A value that is not already an hmac: fingerprint is either a caller key
		// (including one literally starting with redacted:), a keyless label, or
		// an opaque redacted: endpoint token resolved later by ResolveTrendsDimensionFilters.
		// Fingerprinting every non-hmac value lets literal redacted: keys match while
		// leaving opaque endpoint tokens unaffected.
		if !strings.HasPrefix(trimmed, "hmac:") {
			if fingerprint, err := h.repo.UsageClientKeyFingerprint(trimmed); err == nil {
				filters[repository.UsageDimensionKey] = append(filters[repository.UsageDimensionKey], fingerprint)
			}
		}
	}
	return filters
}

// insightsRhythm answers when in the week usage happens. It needs local hours,
// which the cube's coarser buckets cannot give, so it is its own read; it honours
// the same filters the page applies to the cube.
// @Summary Query weekly usage rhythm
// @Description Return a 7x24 weekday-by-hour usage matrix under optional Insights dimension filters.
// @Tags Insights
// @Produce json
// @Security CookieAuth
// @Param preset query string false "Insights time preset"
// @Param from query integer false "Custom window start timestamp in Unix milliseconds"
// @Param to query integer false "Custom window end timestamp in Unix milliseconds"
// @Param api_key query []string false "Client API key or hmac fingerprint filters" collectionFormat(multi)
// @Param model query []string false "Upstream model filters" collectionFormat(multi)
// @Param model_alias query []string false "Call point filters" collectionFormat(multi)
// @Param provider query []string false "Provider filters" collectionFormat(multi)
// @Param auth_index query []string false "Credential auth_index filters" collectionFormat(multi)
// @Param client_agent query []string false "Client program filters; the window then starts no earlier than request-record retention" collectionFormat(multi)
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} insightsRhythmResponse
// @Success 304 "Not Modified"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/insights/rhythm [get]
func (h *Handler) insightsRhythm(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()
	resolved, message, err := h.insightsRangeFromRequest(ctx, request)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("resolve insights window: %w", err))
		return
	}
	if message != "" {
		writeError(writer, http.StatusBadRequest, message)
		return
	}
	zone := h.insightsZone()
	window := resolved.window

	scope, cacheEnabled := h.analyticsRequestCacheable(writer, request)
	var wm repository.AnalyticsWatermark
	var filterDigest string
	if cacheEnabled {
		if readWM, wmErr := h.repo.AnalyticsWatermark(ctx, defaultInstanceID()); wmErr == nil {
			wm = readWM
			filterDigest = h.analyticsFilterDigest(request)
		} else {
			cacheEnabled = false
		}
	} else if !h.analyticsCacheEnabled() {
		h.recordAnalyticsBypass("insights_rhythm")
	}

	refNowMS := h.now().UTC().UnixMilli()
	sealedWindow := cacheEnabled && isSealedInsightsWindow(window, refNowMS)
	var sealedRespKey string
	if sealedWindow {
		sealedRespKey = fmt.Sprintf("resp|insights_rhythm|%s|%s|%d|%d|%s|%s", scope, window.Preset, window.FromMS, window.ToMS, zone.String(), filterDigest)
		if h.tryServeSealedResponse(ctx, writer, request, "insights_rhythm", scope, filterDigest, sealedRespKey, wm) {
			return
		}
	}

	var slideKey string
	if cacheEnabled && !sealedWindow {
		slideKey = fmt.Sprintf("slide|insights_rhythm|%s|%s|%t|%s|%s", scope, window.Preset, window.OpenEnd, zone.String(), filterDigest)
		if window.Preset == "custom" {
			slideKey = fmt.Sprintf("slide|insights_rhythm|%s|custom|%d|%t|%s|%s", scope, window.FromMS, window.OpenEnd, zone.String(), filterDigest)
		}
		if raw, ok := h.analyticsCache.responses.get(slideKey, time.Now()); ok {
			if entry, ok := raw.(*insightsRhythmSlidingEntry); ok && window.ToMS >= wm.DetailHorizonMS {
				behindHorizon := wm.DetailHorizonMS > 0 && window.FromMS < wm.DetailHorizonMS
				boundsOK := (!entry.response.Window.Widened && !entry.response.Window.Clipped && !behindHorizon) || entry.fromMS == window.FromMS
				if boundsOK && h.canReuseSlidingWatermark(ctx, entry.watermark, wm, entry.fromMS, entry.toMS, window.FromMS, window.ToMS) {
					resp := entry.response
					if !resp.Window.Widened && !resp.Window.Clipped {
						resp.Window.FromMS = window.FromMS
					}
					resp.Window.ToMS = window.ToMS
					h.writeAnalyticsResponse(writer, request, "insights_rhythm", scope, filterDigest, wm, resp, false, "hit")
					return
				}
			}
		}
	}

	buildRhythm := func(useCache bool) (insightsRhythmResponse, int64, bool, error) {
		win := resolved.window
		factQuery := repository.UsageFactQuery{
			InstanceID: defaultInstanceID(), FromMS: win.FromMS, ToMS: win.ToMS,
			Calendar: &repository.UsageCalendar{Location: zone, Unit: repository.UsageCalendarHour},
			Filters:  h.insightsRhythmFilters(request), ClientAgents: insightsClientAgents(request),
		}
		var result repository.UsageFactResult
		reusedSeg := false
		var qErr error
		if useCache {
			result, reusedSeg, qErr = h.queryUsageFactsCached(ctx, scope, filterDigest, wm, factQuery, isAnchoredInsightsWindow(win), sealedWindow)
		} else {
			result, qErr = h.repo.QueryUsageFacts(ctx, factQuery)
		}
		if qErr != nil {
			return insightsRhythmResponse{}, 0, false, fmt.Errorf("query insights rhythm: %w", qErr)
		}
		win.Clipped = result.Clipped
		win.Widened = !result.Clipped && (result.FromMS != win.FromMS || result.ToMS != win.ToMS)
		win.FromMS, win.ToMS, win.Bucket = result.FromMS, result.ToMS, insightsBucketHour
		cells := make([]insightsRhythmCell, 7*24)
		for index := range cells {
			cells[index].Weekday, cells[index].Hour = index/24, index%24
		}
		for _, row := range result.Rows {
			local := time.UnixMilli(row.StartMS).In(zone)
			cell := &cells[((int(local.Weekday())+6)%7)*24+local.Hour()]
			normalized, netTokens := projectInsightsFactMeasures(row.UsageMeasures)
			cell.Requests += normalized.Requests
			cell.TotalTokens += normalized.TotalTokens
			cell.NetTokens += netTokens
			cell.CostNanos += normalized.CostNanos
		}
		return insightsRhythmResponse{Window: win, Cells: cells}, max(resolved.window.ToMS, result.ToMS), reusedSeg, nil
	}

	response, effectiveEndMS, reusedSeg, err := buildRhythm(cacheEnabled)
	if err != nil {
		writeInternalError(writer, err)
		return
	}
	if !cacheEnabled {
		writeJSON(writer, http.StatusOK, response)
		return
	}
	if _, consistent := h.analyticsWatermarkUnchanged(ctx, wm); !consistent {
		freshResp, _, _, freshErr := buildRhythm(false)
		if freshErr != nil {
			writeInternalError(writer, freshErr)
			return
		}
		writeJSON(writer, http.StatusOK, freshResp)
		return
	}
	outcome := "miss"
	if reusedSeg {
		outcome = "partial_hit"
	}
	payload, ok := h.writeAnalyticsResponse(writer, request, "insights_rhythm", scope, filterDigest, wm, response, false, outcome)
	if !ok {
		return
	}
	if sealedWindow {
		h.storeSealedResponse(sealedRespKey, wm, effectiveEndMS, false, filterDigest, payload)
		return
	}
	h.analyticsCache.responses.set(slideKey, &insightsRhythmSlidingEntry{
		watermark: wm,
		fromMS:    resolved.window.FromMS,
		toMS:      resolved.window.ToMS,
		response:  response,
	}, int64(len(payload))+512, analyticsSlidingTTL, time.Now())
}

type insightsClientsCoverage struct {
	TotalRequests    int64 `json:"total_requests"`
	RetainedRequests int64 `json:"retained_requests"`
}

type insightsClientItem struct {
	ID                  string `json:"id"`
	Category            string `json:"category"`
	RawPrefix           string `json:"raw_prefix,omitempty"`
	Requests            int64  `json:"requests"`
	Failures            int64  `json:"failures"`
	InputTokens         int64  `json:"input_tokens"`
	OutputTokens        int64  `json:"output_tokens"`
	ReasoningTokens     int64  `json:"reasoning_tokens"`
	CachedTokens        int64  `json:"cached_tokens"`
	CacheReadTokens     int64  `json:"cache_read_tokens"`
	CacheCreationTokens int64  `json:"cache_creation_tokens"`
	TotalTokens         int64  `json:"total_tokens"`
	NetTokens           int64  `json:"net_tokens"`
	LatencySumMS        int64  `json:"latency_sum_ms"`
	TTFTSumMS           int64  `json:"ttft_sum_ms"`
	TTFTCount           int64  `json:"ttft_count"`
	CostNanos           int64  `json:"cost_nanos"`
	PricedRequests      int64  `json:"priced_requests"`
	CostedRequests      int64  `json:"costed_requests"`
}

type insightsClientsResponse struct {
	Window   insightsWindow          `json:"window"`
	Coverage insightsClientsCoverage `json:"coverage"`
	Clients  []insightsClientItem    `json:"clients"`
}

// insightsClients aggregates retained request records in the Insights window by
// normalized client agent or SDK family, reporting detail retention coverage
// against the window's permanent usage facts.
//
// @Summary Query client and agent attribution for Insights
// @Description Aggregate retained request records in the Insights window by normalized client agent or SDK family under optional Insights dimension filters.
// @Tags Insights
// @Produce json
// @Security CookieAuth
// @Param preset query string false "Insights time preset (today, yesterday, this_week, last_week, this_month, last_month, 24h, 7d, 30d, 90d, all)"
// @Param from query integer false "Custom window start timestamp in Unix milliseconds"
// @Param to query integer false "Custom window end timestamp in Unix milliseconds"
// @Param api_key query []string false "Client API key or hmac fingerprint filters" collectionFormat(multi)
// @Param model query []string false "Upstream model filters" collectionFormat(multi)
// @Param model_alias query []string false "Call point filters" collectionFormat(multi)
// @Param provider query []string false "Provider filters" collectionFormat(multi)
// @Param auth_index query []string false "Credential auth_index filters" collectionFormat(multi)
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} insightsClientsResponse
// @Success 304 "Not Modified"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/insights/clients [get]
func (h *Handler) insightsClients(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()
	resolved, message, err := h.insightsRangeFromRequest(ctx, request)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("resolve insights window: %w", err))
		return
	}
	if message != "" {
		writeError(writer, http.StatusBadRequest, message)
		return
	}
	window := resolved.window
	filters := h.insightsRhythmFilters(request)

	scope, cacheEnabled := h.analyticsRequestCacheable(writer, request)
	var wm repository.AnalyticsWatermark
	var filterDigest string
	if cacheEnabled {
		if readWM, wmErr := h.repo.AnalyticsWatermark(ctx, defaultInstanceID()); wmErr == nil {
			wm = readWM
			filterDigest = h.analyticsFilterDigest(request)
		} else {
			cacheEnabled = false
		}
	} else if !h.analyticsCacheEnabled() {
		h.recordAnalyticsBypass("insights_clients")
	}

	refNowMS := h.now().UTC().UnixMilli()
	sealedWindow := cacheEnabled && isSealedInsightsWindow(window, refNowMS)
	var sealedRespKey string
	if sealedWindow {
		sealedRespKey = fmt.Sprintf("resp|insights_clients|%s|%s|%s|%d|%d|%s|%s", scope, window.Preset, window.Bucket, window.FromMS, window.ToMS, window.Timezone, filterDigest)
		if h.tryServeSealedResponse(ctx, writer, request, "insights_clients", scope, filterDigest, sealedRespKey, wm) {
			return
		}
	}

	var slideKey string
	if cacheEnabled && !sealedWindow {
		slideKey = fmt.Sprintf("slide|insights_clients|%s|%s|%s|%t|%s|%s", scope, window.Preset, window.Bucket, window.OpenEnd, window.Timezone, filterDigest)
		if window.Preset == "custom" {
			slideKey = fmt.Sprintf("slide|insights_clients|%s|custom|%s|%d|%t|%s|%s", scope, window.Bucket, window.FromMS, window.OpenEnd, window.Timezone, filterDigest)
		}
		if raw, ok := h.analyticsCache.responses.get(slideKey, time.Now()); ok {
			if entry, ok := raw.(*insightsClientsSlidingEntry); ok && window.ToMS >= wm.DetailHorizonMS {
				behindHorizon := wm.DetailHorizonMS > 0 && window.FromMS < wm.DetailHorizonMS
				boundsOK := (!entry.response.Window.Widened && !behindHorizon) || entry.fromMS == window.FromMS
				if boundsOK && h.canReuseSlidingWatermark(ctx, entry.watermark, wm, entry.fromMS, entry.toMS, window.FromMS, window.ToMS) {
					resp := entry.response
					if !resp.Window.Widened {
						resp.Window.FromMS = window.FromMS
					}
					resp.Window.ToMS = window.ToMS
					h.writeAnalyticsResponse(writer, request, "insights_clients", scope, filterDigest, wm, resp, false, "hit")
					return
				}
			}
		}
	}

	buildClients := func(useCache bool) (insightsClientsResponse, bool, error) {
		win := resolved.window
		factQuery := repository.UsageFactQuery{
			InstanceID: defaultInstanceID(),
			FromMS:     win.FromMS,
			ToMS:       win.ToMS,
			Filters:    filters,
		}
		var factSummary repository.UsageFactResult
		reusedSeg := false
		var qErr error
		if useCache {
			factSummary, reusedSeg, qErr = h.queryUsageFactsCached(ctx, scope, filterDigest, wm, factQuery, isAnchoredInsightsWindow(win), sealedWindow)
		} else {
			factSummary, qErr = h.repo.QueryUsageFacts(ctx, factQuery)
		}
		if qErr != nil {
			return insightsClientsResponse{}, false, fmt.Errorf("query insights client coverage: %w", qErr)
		}
		win.Widened = factSummary.FromMS != win.FromMS || factSummary.ToMS != win.ToMS
		win.FromMS, win.ToMS = factSummary.FromMS, factSummary.ToMS

		clientsResult, qErr := h.repo.QueryUsageClientAgents(ctx, defaultInstanceID(), win.FromMS, win.ToMS, filters)
		if qErr != nil {
			return insightsClientsResponse{}, false, fmt.Errorf("query insights clients: %w", qErr)
		}

		totalRequests := factSummary.Totals().Requests
		if clientsResult.RetainedRequests > totalRequests {
			totalRequests = clientsResult.RetainedRequests
		}

		items := make([]insightsClientItem, 0, len(clientsResult.Items))
		for _, row := range clientsResult.Items {
			items = append(items, insightsClientItem{
				ID:                  row.ID,
				Category:            row.Category,
				RawPrefix:           row.RawPrefix,
				Requests:            row.Requests,
				Failures:            row.Failures,
				InputTokens:         row.InputTokens,
				OutputTokens:        row.OutputTokens,
				ReasoningTokens:     row.ReasoningTokens,
				CachedTokens:        row.CachedTokens,
				CacheReadTokens:     row.CacheReadTokens,
				CacheCreationTokens: row.CacheCreationTokens,
				TotalTokens:         row.TotalTokens,
				NetTokens:           row.NetTokens,
				LatencySumMS:        row.LatencySumMS,
				TTFTSumMS:           row.TTFTSumMS,
				TTFTCount:           row.TTFTCount,
				CostNanos:           row.CostNanos,
				PricedRequests:      row.PricedRequests,
				CostedRequests:      row.CostedRequests,
			})
		}

		return insightsClientsResponse{
			Window: win,
			Coverage: insightsClientsCoverage{
				TotalRequests:    totalRequests,
				RetainedRequests: clientsResult.RetainedRequests,
			},
			Clients: items,
		}, reusedSeg, nil
	}

	response, reusedSeg, err := buildClients(cacheEnabled)
	if err != nil {
		writeInternalError(writer, err)
		return
	}
	if !cacheEnabled {
		writeJSON(writer, http.StatusOK, response)
		return
	}
	if _, consistent := h.analyticsWatermarkUnchanged(ctx, wm); !consistent {
		freshResp, _, freshErr := buildClients(false)
		if freshErr != nil {
			writeInternalError(writer, freshErr)
			return
		}
		writeJSON(writer, http.StatusOK, freshResp)
		return
	}
	outcome := "miss"
	if reusedSeg {
		outcome = "partial_hit"
	}
	payload, ok := h.writeAnalyticsResponse(writer, request, "insights_clients", scope, filterDigest, wm, response, false, outcome)
	if !ok {
		return
	}
	if sealedWindow {
		h.storeSealedResponse(sealedRespKey, wm, max(resolved.window.ToMS, response.Window.ToMS), false, filterDigest, payload)
		return
	}
	h.analyticsCache.responses.set(slideKey, &insightsClientsSlidingEntry{
		watermark: wm,
		fromMS:    resolved.window.FromMS,
		toMS:      resolved.window.ToMS,
		response:  response,
	}, int64(len(payload))+512, analyticsSlidingTTL, time.Now())
}
