package api

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

// dashboardModelTopN is how many named models the panels carry before the remainder is
// folded into one group.
//
// Five is a reading constraint, not a technical one. The trend mark draws one line per
// group on a grid the dashboard already keeps near 48 buckets, and the donut's legend is a
// text list beside the ring: past about six entries the legend stops being scannable and
// the lines stop being separable by colour. Model count on a real deployment routinely runs
// into the dozens (aliases, dated revisions, per-provider variants), which is exactly why
// the list cannot simply be everything that appears in the window.
const dashboardModelTopN = 5

type dashboardModelsResponse struct {
	Window dashboardWindow `json:"window"`
	// TokenTotal is the window's own total, summed from the same rows the groups were
	// built from. It is deliberately not copied from the KPI tiles' response: the two
	// panels read on different cadences, so they can legitimately describe slightly
	// different instants, and borrowing the tiles' number would let the donut's centre
	// disagree with the slices around it.
	TokenTotal int64 `json:"total_tokens"`
	// Models is ranked by token volume, descending, with the folded group last.
	Models []dashboardModelUsage `json:"models"`
	// CoveredFromMS is set when the client view starts later than the window:
	// client attribution is kept only as long as the request records, so the
	// groups and their series begin at that horizon instead of at window.from.
	// It falls after window.to when the whole window predates the horizon.
	CoveredFromMS *int64 `json:"covered_from,omitempty"`
	// Errors reports what could not be read, so a panel can say its numbers are partial
	// rather than presenting a short list as the whole picture.
	Errors []string `json:"partial_errors"`
}

type dashboardModelUsage struct {
	// Model is the group's key, meaningful only when Folded is false. In the
	// model view it is the upstream model name; in the call view it is the call
	// point: the client-requested alias, or the upstream model when no alias
	// was requested; in the client view it is the client program's identifier.
	Model string `json:"model"`
	// Category is the client program's kind (agent, sdk or unknown), sent in
	// the client view only so the panel can draw a glyph for a client without
	// its own mark.
	Category string `json:"category,omitempty" enums:"agent,sdk,unknown"`
	// Folded marks the aggregate group holding every model outside the top N. It is a
	// separate discriminator rather than a reserved display name: a deployment may
	// legitimately serve a model whose name collides with whatever label the group would
	// use, and a name-based test would then silently merge real traffic into the
	// remainder or split the remainder in two.
	Folded   bool  `json:"folded"`
	Tokens   int64 `json:"tokens"`
	Requests int64 `json:"requests"`
	// CostUSD is the group's priced spend at request-time prices. It is null
	// rather than zero when the group carried no priced request, so a client
	// can tell "unpriced" from "free" the way the cost tile already does.
	CostUSD *float64 `json:"cost_usd"`
	// PricedRequests is how many of the group's requests carried a price. The
	// panel surfaces it when it is lower than Requests, because a spend summed
	// over part of the traffic is not the spend of the whole.
	PricedRequests int64 `json:"priced_requests"`
	// Series is the group's own token volume on the window's bucket grid, zero-filled so
	// every group spans the whole window. Without that a model that went quiet halfway
	// through would draw a line that stops, which reads as a gap in the data rather than
	// as a model that stopped being used.
	Series []dashboardModelPoint `json:"series"`
}

type dashboardModelPoint struct {
	TimeMS int64 `json:"t"`
	Tokens int64 `json:"tokens"`
}

// dashboardModels answers the dashboard's two model-level panels.
//
// Grouping the window by model as well as by bucket makes this the page's widest read.
// It has a separate endpoint because attaching it to
// `/management/dashboard` would pay that cost on every live tail poll, which fires as often
// as every five seconds. It answers for the window the picker selected
// but on its own cadence, and it is allowed to fail alone: an unavailable read leaves the six
// tiles and the activity grid beside it readable.
//
// The window is resolved by the same `Handler.dashboardWindow` the tiles use, so the two
// surfaces cannot disagree about what "last 24 hours" means.
//
// `group_by` selects the grouping: `model` (the upstream model name, the original view),
// `call` (the call point the client requested) or `client` (the client program that sent the
// request). The call view is what a deployment's own vocabulary names: one call point served by
// several upstream variants is one group here, because the split between them is the gateway's
// routing detail rather than a difference the caller chose. The client view counts generation
// requests only and reaches back no further than the request records, the only place client
// attribution is kept. An unrecognised value is a 400 rather than a silent fallback, so a typo
// cannot quietly change what the numbers mean.
// @Summary Get dashboard model breakdown
// @Description Return token, request, and cost breakdown grouped by upstream model, client call point, or client program.
// @Tags Dashboard
// @Produce json
// @Security CookieAuth
// @Param preset query string false "Time range preset"
// @Param from query integer false "Custom window start timestamp in Unix milliseconds"
// @Param to query integer false "Custom window end timestamp in Unix milliseconds"
// @Param open_end query boolean false "Whether custom window tracks current time"
// @Param group_by query string false "Grouping mode" Enums(model, call, client)
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} dashboardModelsResponse
// @Success 304 "Not Modified"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/dashboard/models [get]
func (h *Handler) dashboardModels(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")

	now := time.Now().UTC()
	window, windowErr, resolveErr := h.dashboardWindow(request, now)
	if resolveErr != nil {
		writeInternalError(writer, fmt.Errorf("resolve dashboard window: %w", resolveErr))
		return
	}
	if windowErr != "" {
		writeError(writer, http.StatusBadRequest, windowErr)
		return
	}
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()

	group := strings.TrimSpace(request.URL.Query().Get("group_by"))
	if group == "" {
		// Absent means the original model view, so a bookmarked URL or an older
		// client keeps reading the grouping it always did.
		group = "model"
	}
	dimension, known := dashboardModelGroupings[group]
	if !known {
		writeError(writer, http.StatusBadRequest, "unsupported group_by value")
		return
	}

	buildResponse := func(buckets repository.UsageModelBuckets) dashboardModelsResponse {
		resp := dashboardModelsResponse{Window: window, Models: []dashboardModelUsage{}, Errors: []string{}}
		// A clipped client read lays its series on the grid it actually read, so the trend starts
		// where attribution does instead of drawing the unattributed past as a stretch of zeros.
		grid := window
		if buckets.CoveredFromMS > window.FromMS {
			covered := buckets.CoveredFromMS
			resp.CoveredFromMS = &covered
			if buckets.CoveredFromMS <= window.ToMS {
				grid.FromMS = buckets.CoveredFromMS
			}
		}
		models := buildModelUsage(grid, buckets.Rows)
		if dimension == repository.UsageDimensionClientAgent {
			for index := range models.groups {
				if !models.groups[index].Folded {
					models.groups[index].Category = string(usage.ClientAgentCategoryForID(models.groups[index].Model))
				}
			}
		}
		resp.TokenTotal = models.total
		resp.Models = models.groups
		return resp
	}

	apiKey := h.resolveDashboardAPIKey(request)
	scope, cacheable := h.analyticsRequestCacheable(writer, request)
	if !cacheable {
		if !h.analyticsCacheEnabled() {
			h.recordAnalyticsBypass("dashboard_models")
		}
		buckets, err := h.repo.QueryUsageModelBuckets(ctx, defaultInstanceID(), window.FromMS, window.ToMS, window.BucketMS,
			repository.UsageModelBucketOptions{GroupBy: dimension, APIGroupKey: apiKey})
		if err != nil {
			writeInternalError(writer, fmt.Errorf("query usage model buckets: %w", err))
			return
		}
		writeJSON(writer, http.StatusOK, buildResponse(buckets))
		return
	}

	wm, wmErr := h.repo.AnalyticsWatermark(ctx, defaultInstanceID())
	if wmErr != nil {
		buckets, err := h.repo.QueryUsageModelBuckets(ctx, defaultInstanceID(), window.FromMS, window.ToMS, window.BucketMS,
			repository.UsageModelBucketOptions{GroupBy: dimension, APIGroupKey: apiKey})
		if err != nil {
			writeInternalError(writer, fmt.Errorf("query usage model buckets: %w", err))
			return
		}
		writeJSON(writer, http.StatusOK, buildResponse(buckets))
		return
	}

	filterDigest := h.analyticsAPIKeyDigest(apiKey)
	zoneName := h.insightsZone().String()
	refNowMS := now.UnixMilli()
	if isCalendarPreset(window.Preset) || window.Preset == dashboardPresetAll {
		refNowMS = h.now().UTC().UnixMilli()
	}

	if isSealedDashboardWindow(window, refNowMS) {
		respKey := fmt.Sprintf("resp|dash_models|%s|%s|%s|%d|%d|%d|%s|%s", scope, group, window.Preset, window.FromMS, window.ToMS, window.BucketMS, zoneName, filterDigest)
		if h.tryServeSealedResponse(ctx, writer, request, "dashboard_models", scope, filterDigest, respKey, wm) {
			return
		}
		buckets, effectiveToMS, reusedSeg, err := h.queryDashboardModelBucketsCached(ctx, scope, filterDigest, wm, window, dimension, apiKey, true)
		if err != nil {
			writeInternalError(writer, fmt.Errorf("query usage model buckets: %w", err))
			return
		}
		if _, consistent := h.analyticsWatermarkUnchanged(ctx, wm); !consistent {
			freshBuckets, freshErr := h.repo.QueryUsageModelBuckets(ctx, defaultInstanceID(), window.FromMS, window.ToMS, window.BucketMS,
				repository.UsageModelBucketOptions{GroupBy: dimension, APIGroupKey: apiKey})
			if freshErr != nil {
				writeInternalError(writer, fmt.Errorf("query usage model buckets: %w", freshErr))
				return
			}
			writeJSON(writer, http.StatusOK, buildResponse(freshBuckets))
			return
		}
		outcome := "miss"
		if reusedSeg {
			outcome = "partial_hit"
		}
		if payload, ok := h.writeAnalyticsResponse(writer, request, "dashboard_models", scope, filterDigest, wm, buildResponse(buckets), false, outcome); ok {
			h.storeSealedResponse(respKey, wm, max(window.ToMS, effectiveToMS), false, filterDigest, payload)
		}
		return
	}

	slideKey := fmt.Sprintf("slide|dash_models|%s|%s|%s|%t|%d|%s|%s", scope, group, window.Preset, window.OpenEnd, window.BucketMS, zoneName, filterDigest)
	if window.Preset == "custom" {
		slideKey = fmt.Sprintf("slide|dash_models|%s|%s|custom|%d|%t|%d|%s|%s", scope, group, window.FromMS, window.OpenEnd, window.BucketMS, zoneName, filterDigest)
	}
	if raw, ok := h.analyticsCache.responses.get(slideKey, time.Now()); ok {
		if entry, ok := raw.(*dashboardModelsSlidingEntry); ok && entry.bucketMS == window.BucketMS {
			if h.canReuseSlidingWatermark(ctx, entry.watermark, wm, entry.fromMS, entry.toMS, window.FromMS, window.ToMS) {
				h.writeAnalyticsResponse(writer, request, "dashboard_models", scope, filterDigest, wm, buildResponse(entry.buckets), false, "hit")
				return
			}
		}
	}

	buckets, _, reusedSeg, err := h.queryDashboardModelBucketsCached(ctx, scope, filterDigest, wm, window, dimension, apiKey, false)
	if err != nil {
		writeInternalError(writer, fmt.Errorf("query usage model buckets: %w", err))
		return
	}
	if _, consistent := h.analyticsWatermarkUnchanged(ctx, wm); !consistent {
		freshBuckets, freshErr := h.repo.QueryUsageModelBuckets(ctx, defaultInstanceID(), window.FromMS, window.ToMS, window.BucketMS,
			repository.UsageModelBucketOptions{GroupBy: dimension, APIGroupKey: apiKey})
		if freshErr != nil {
			writeInternalError(writer, fmt.Errorf("query usage model buckets: %w", freshErr))
			return
		}
		writeJSON(writer, http.StatusOK, buildResponse(freshBuckets))
		return
	}
	h.analyticsCache.responses.set(slideKey, &dashboardModelsSlidingEntry{
		watermark: wm,
		fromMS:    window.FromMS,
		toMS:      window.ToMS,
		bucketMS:  window.BucketMS,
		buckets:   buckets,
	}, 256+int64(len(buckets.Rows))*96, analyticsSlidingTTL, time.Now())
	outcome := "miss"
	if reusedSeg {
		outcome = "partial_hit"
	}
	h.writeAnalyticsResponse(writer, request, "dashboard_models", scope, filterDigest, wm, buildResponse(buckets), false, outcome)
}

func (h *Handler) queryDashboardModelBucketsCached(
	ctx context.Context,
	scope, filterDigest string,
	wm repository.AnalyticsWatermark,
	window dashboardWindow,
	dimension repository.UsageDimension,
	apiKey string,
	sealedWhole bool,
) (repository.UsageModelBuckets, int64, bool, error) {
	facts, reusedSeg, err := h.queryUsageFactsCached(ctx, scope, filterDigest, wm, repository.UsageFactQuery{
		InstanceID: defaultInstanceID(),
		FromMS:     window.FromMS,
		ToMS:       window.ToMS,
		BucketMS:   window.BucketMS,
		Dimensions: []repository.UsageDimension{dimension},
		Filters:    repository.ClientKeyFilter(apiKey),
	}, isAnchoredDashboardWindow(window), sealedWhole)
	if err != nil {
		return repository.UsageModelBuckets{}, 0, false, err
	}
	result := repository.UsageModelBuckets{
		Rows:          make([]repository.UsageModelBucketRow, 0, len(facts.Rows)),
		CoveredFromMS: window.FromMS,
	}
	switch {
	case facts.Clipped && facts.HorizonMS > window.ToMS:
		result.CoveredFromMS = facts.HorizonMS
	case facts.Clipped:
		result.CoveredFromMS = facts.FromMS
	}
	for _, fact := range facts.Rows {
		costNanos, pricedRequests := fact.CostNanos, fact.CostedRequests
		tokens := fact.TotalTokens
		if dimension == repository.UsageDimensionClientAgent {
			tokens = fact.Accounting.EffectiveTotalTokens
		}
		result.Rows = append(result.Rows, repository.UsageModelBucketRow{
			Model:          fact.Keys[0],
			StartMS:        fact.StartMS,
			Tokens:         tokens,
			Requests:       fact.Requests,
			CostNanos:      &costNanos,
			PricedRequests: &pricedRequests,
		})
	}
	return result, facts.ToMS, reusedSeg, nil
}

// dashboardModelGroupings maps the `group_by` values the panels send to the dimension each
// one partitions by.
var dashboardModelGroupings = map[string]repository.UsageDimension{
	"model":  repository.UsageDimensionModel,
	"call":   repository.UsageDimensionCallPoint,
	"client": repository.UsageDimensionClientAgent,
}

// modelUsage is the ranked, grid-filled form of the repository's rows.
type modelUsage struct {
	total  int64
	groups []dashboardModelUsage
}

// buildModelUsage ranks the window's groups and lays their buckets onto the response grid.
//
// It is a pure function of the rows and the window, which is what makes the parts that are
// easy to get quietly wrong - the tie-break, the fold boundary, and the handling of a bucket
// that falls outside the grid - testable without a database or a request.
func buildModelUsage(window dashboardWindow, rows []repository.UsageModelBucketRow) modelUsage {
	// The grid is built once and shared by every group, so all groups are the same length
	// and bucket i means the same instant in each of them. The trend mark and the donut
	// then describe one grid rather than six independent ones.
	grid, index := modelUsageGrid(window)

	// One pass per group: the rows arrive grouped by the query's key, so the totals and
	// the series are accumulated together and cannot disagree with each other.
	type accumulator struct {
		model          string
		tokens         int64
		requests       int64
		costNanos      int64
		pricedRequests int64
		series         []dashboardModelPoint
	}
	accumulators := []*accumulator{}
	byModel := map[string]*accumulator{}
	for _, row := range rows {
		entry, exists := byModel[row.Model]
		if !exists {
			entry = &accumulator{model: row.Model, series: cloneModelGrid(grid)}
			byModel[row.Model] = entry
			accumulators = append(accumulators, entry)
		}
		entry.tokens += row.Tokens
		entry.requests += row.Requests
		if row.CostNanos != nil {
			entry.costNanos += *row.CostNanos
		}
		if row.PricedRequests != nil {
			entry.pricedRequests += *row.PricedRequests
		}
		// A bucket outside the visible grid - a partial edge bucket, because the query truncates
		// timestamps to the bucket width while a custom window's own bounds are arbitrary - is
		// folded into the nearest point rather than dropped. Dropping it would make the series
		// disagree with the group's own total, which is the one internal check a reader can
		// perform against the donut. Floor-aligning the grid means the query's buckets and this
		// grid normally agree exactly, so this is a guard rather than a path a preset takes.
		entry.series[nearestModelBucket(index, grid, row.StartMS)].Tokens += row.Tokens
	}

	// Ranked by token volume, ties broken by model name.
	//
	// The tie-break is not cosmetic. Equal volumes are common - two aliases of one model
	// behind the same credential, or a window where exactly one request hit each model - and
	// without a total order their order would come from the map iteration above, so the same
	// window could rank differently between two reads and the legend would reshuffle under
	// the operator on every poll.
	sort.SliceStable(accumulators, func(left, right int) bool {
		if accumulators[left].tokens != accumulators[right].tokens {
			return accumulators[left].tokens > accumulators[right].tokens
		}
		return accumulators[left].model < accumulators[right].model
	})

	result := modelUsage{groups: make([]dashboardModelUsage, 0, len(accumulators))}
	folded := &accumulator{series: cloneModelGrid(grid)}
	for position, entry := range accumulators {
		result.total += entry.tokens
		if position < dashboardModelTopN {
			result.groups = append(result.groups, dashboardModelUsage{
				Model:          entry.model,
				Tokens:         entry.tokens,
				Requests:       entry.requests,
				CostUSD:        nanosToUSDPointer(entry.costNanos, entry.pricedRequests),
				PricedRequests: entry.pricedRequests,
				Series:         entry.series,
			})
			continue
		}
		folded.tokens += entry.tokens
		folded.requests += entry.requests
		folded.costNanos += entry.costNanos
		folded.pricedRequests += entry.pricedRequests
		for bucket := range folded.series {
			folded.series[bucket].Tokens += entry.series[bucket].Tokens
		}
	}
	// The folded group is appended only when it holds something. An empty remainder would
	// draw a zero-height legend row and, on the donut, a slice with no angle at all - which
	// is a category the window does not actually have.
	if len(result.groups) < len(accumulators) {
		result.groups = append(result.groups, dashboardModelUsage{
			Folded:         true,
			Tokens:         folded.tokens,
			Requests:       folded.requests,
			CostUSD:        nanosToUSDPointer(folded.costNanos, folded.pricedRequests),
			PricedRequests: folded.pricedRequests,
			Series:         folded.series,
		})
	}
	return result
}

// nanosToUSDPointer converts a summed nanos amount into the wire form. A nil
// means no priced request contributed: the group's spend is unknown rather
// than zero, and a zero would read as "these calls were free".
func nanosToUSDPointer(costNanos int64, pricedRequests int64) *float64 {
	if pricedRequests == 0 {
		return nil
	}
	usd := float64(costNanos) / 1_000_000_000.0
	return &usd
}

// modelUsageGrid builds the bucket grid and the position of each bucket in it.
//
// The grid is floored to the bucket containing the window start, so the first point covers the
// part of that bucket the window includes and the last covers the part it includes of its own.
// This is deliberately not the alignment `fillDashboardBuckets` uses for the KPI series, which
// starts at the first boundary *at or after* the window start: that grid has no bucket covering
// the window's opening minutes, so it has to fold a leading partial bucket into its first point
// and place those events up to a full bucket to the right of where they happened. Reading the
// containing bucket instead keeps every event in the bucket it belongs to, and it is what makes
// a window shorter than one bucket a one-point grid rather than an empty one.
//
// The two grids therefore differ by at most one leading bucket, which is why these panels take
// their own window and their own total rather than borrowing the tiles'.
func modelUsageGrid(window dashboardWindow) ([]dashboardModelPoint, map[int64]int) {
	if window.BucketMS <= 0 || window.ToMS < window.FromMS {
		return nil, map[int64]int{}
	}
	start := window.FromMS - (window.FromMS % window.BucketMS)
	if start > window.FromMS {
		start -= window.BucketMS
	}
	grid := []dashboardModelPoint{}
	for at := start; at <= window.ToMS; at += window.BucketMS {
		grid = append(grid, dashboardModelPoint{TimeMS: at})
	}
	index := make(map[int64]int, len(grid))
	for position, point := range grid {
		index[point.TimeMS] = position
	}
	return grid, index
}

// nearestModelBucket resolves an aggregated bucket start to a grid position.
//
// The query aligns buckets by truncating the timestamp, so its buckets and this grid share
// the same origin and in practice agree exactly. The fallback exists for the boundary case:
// a bucket that starts outside the grid - possible when the window's own start is not
// bucket-aligned - is folded into the nearest end so no captured traffic vanishes from a
// series while still being counted in the group's total.
func nearestModelBucket(index map[int64]int, grid []dashboardModelPoint, startMS int64) int {
	if position, exists := index[startMS]; exists {
		return position
	}
	if len(grid) == 0 {
		return 0
	}
	if startMS < grid[0].TimeMS {
		return 0
	}
	return len(grid) - 1
}

func cloneModelGrid(grid []dashboardModelPoint) []dashboardModelPoint {
	cloned := make([]dashboardModelPoint, len(grid))
	copy(cloned, grid)
	return cloned
}
