package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/demo"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage/ingest"
)

// maxDashboardWindow bounds a custom range.
const maxDashboardWindow = 365 * 24 * time.Hour

// dashboardTargetBuckets is the sparkline resolution the UI expects; the actual
// bucket width is snapped to a human-friendly step.
const dashboardTargetBuckets = 48

// dashboardPresets maps a range preset to a window length. "15m" is no longer
// offered by the UI picker but stays accepted for API callers and drill-down links.
var dashboardPresets = map[string]time.Duration{
	"15m": 15 * time.Minute,
	"1h":  time.Hour,
	"6h":  6 * time.Hour,
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
	"90d": 90 * 24 * time.Hour,
}

// dashboardSeriesBucket are the allowed sparkline widths.
var dashboardSeriesBucket = []time.Duration{
	time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute,
	30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour,
	12 * time.Hour, 24 * time.Hour, 2 * 24 * time.Hour, 3 * 24 * time.Hour,
	6 * 24 * time.Hour, 7 * 24 * time.Hour, 14 * 24 * time.Hour, 30 * 24 * time.Hour,
	90 * 24 * time.Hour, 180 * 24 * time.Hour, 365 * 24 * time.Hour,
}

// dashboardPresetAll is the window that starts at the deployment's first usage
// record and follows the current time. Only the dashboard's own endpoints
// resolve it: they read the permanent usage facts, while the request list reads
// request records, which roll out of retention and are bounded per query.
const dashboardPresetAll = "all"

// dashboardAllFallback is the span the all-time window covers before any usage
// has been recorded, so an empty deployment still draws an ordinary grid.
const dashboardAllFallback = 24 * time.Hour

type dashboardResponse struct {
	Window     dashboardWindow      `json:"window"`
	Requests   dashboardRequests    `json:"requests"`
	Tokens     dashboardTokens      `json:"tokens"`
	Metrics    dashboardMetrics     `json:"metrics"`
	Comparison *dashboardComparison `json:"comparison,omitempty"`
	Coverage   dashboardCoverage    `json:"coverage"`
	Errors     []string             `json:"partial_errors"`
}

type dashboardWindow struct {
	Preset   string `json:"preset,omitempty"`
	FromMS   int64  `json:"from"`
	ToMS     int64  `json:"to"`
	BucketMS int64  `json:"bucket_ms"`
	Minutes  int    `json:"minutes"`
	Complete bool   `json:"complete"`
	// OpenEnd marks a range whose end tracks the current time (the picker's
	// open-ended "through now" mode). The client polls those the same way it
	// polls a relative preset.
	OpenEnd bool `json:"open_end"`
}

type dashboardRequests struct {
	Total       int64                  `json:"total"`
	Success     int64                  `json:"success"`
	Failed      int64                  `json:"failed"`
	SuccessRate *float64               `json:"success_rate"`
	Series      []dashboardSeriesPoint `json:"series"`
}

type dashboardTokens struct {
	Accounting    *repository.TokenAccountingMeasures `json:"token_accounting,omitempty"`
	Total         int64                               `json:"total"`
	Input         int64                               `json:"input"`
	Output        int64                               `json:"output"`
	Reasoning     int64                               `json:"reasoning"`
	Cached        int64                               `json:"cached"`
	CacheRead     int64                               `json:"cache_read"`
	CacheCreation int64                               `json:"cache_creation"`
	Series        []dashboardSeriesPoint              `json:"series"`
}

type dashboardSeriesPoint struct {
	TimeMS   int64 `json:"t"`
	Requests int64 `json:"v"`
	Failures int64 `json:"f"`
	Tokens   int64 `json:"tokens"`
	// CacheReadTokens, CacheRate and CostNanos are per-bucket, so the cache-rate
	// and cost tiles can plot their own series instead of repeating the token volume.
	// Nanos rather than a float keeps the wire value exact; the browser scales it.
	// CacheRate is nil (omitted) when the bucket has no prompt tokens.
	CacheReadTokens int64    `json:"cache_read"`
	CacheRate       *float64 `json:"cache_rate,omitempty"`
	CostNanos       int64    `json:"cost_nanos"`
}

type dashboardMetrics struct {
	RPM            *float64 `json:"rpm"`
	TPM            *float64 `json:"tpm"`
	CacheRate      *float64 `json:"cache_rate"`
	Cost           float64  `json:"cost"`
	CostNanos      int64    `json:"cost_nanos"`
	CostedRequests int64    `json:"costed_requests"`
	CostSource     string   `json:"cost_source"`
	CostNote       string   `json:"cost_note"`
	AvgLatencyMS   *float64 `json:"avg_latency_ms"`
	AvgTTFTMS      *float64 `json:"avg_ttft_ms"`
}

// dashboardComparison summarises the preceding full window a dashboard read is
// measured against, carrying both raw totals (for sample-size confidence) and the
// outlier-robust average baseline scaled to the current window's elapsed duration.
type dashboardComparison struct {
	FromMS                 int64   `json:"from"`
	ToMS                   int64   `json:"to"`
	SameStretch            bool    `json:"same_stretch"`
	Requests               int64   `json:"requests"`
	Tokens                 int64   `json:"tokens"`
	CostNanos              int64   `json:"cost_nanos"`
	CostedRequests         int64   `json:"costed_requests"`
	BaselineRequests       float64 `json:"baseline_requests"`
	BaselineTokens         float64 `json:"baseline_tokens"`
	BaselineCostNanos      float64 `json:"baseline_cost_nanos"`
	BaselineCostedRequests float64 `json:"baseline_costed_requests"`
}

type dashboardCoverage struct {
	FromRollup   int64 `json:"rollup_requests"`
	FromDetails  int64 `json:"detail_requests"`
	PendingInbox int64 `json:"pending_inbox"`
	// HasUsage is whether the deployment has ever recorded a request. It is not a
	// count of request records: those roll out of retention while the usage they
	// described stays, so an empty record table does not mean an empty dashboard.
	HasUsage bool `json:"has_usage"`
}

// dashboardTailResponse is the live-poll shape. It carries the same window
// numbers as dashboardResponse but a trimmed series, and it deliberately has no
// coverage block: a poll that answers with zero-valued coverage would let the
// UI paint "0 stored events" while the collector is quietly healthy.
type dashboardTailResponse struct {
	Window     dashboardWindow      `json:"window"`
	Requests   dashboardRequests    `json:"requests"`
	Tokens     dashboardTokens      `json:"tokens"`
	Metrics    dashboardMetrics     `json:"metrics"`
	Comparison *dashboardComparison `json:"comparison,omitempty"`
	Live       dashboardLive        `json:"live"`
	Errors     []string             `json:"partial_errors"`
}

// dashboardLive tells the client where the returned tail sits so it can splice
// it onto the series it cached from the full response.
type dashboardLive struct {
	// AsOfMS is the instant the window was evaluated; the next poll should
	// expect at least this much drift.
	AsOfMS int64 `json:"as_of_ms"`
	// BucketMS is the grid step, so the UI can pace itself to the resolution it
	// is actually being served.
	BucketMS int64 `json:"bucket_ms"`
	// SeriesStartMS is the first bucket of the full grid. Anything the client
	// holds before it has slid out of the window.
	SeriesStartMS int64 `json:"series_start_ms"`
	// TailFromMS is the first bucket this response carries.
	TailFromMS int64 `json:"tail_from_ms"`
}

// dashboardTailBuckets is how many trailing buckets a live poll re-ships. The
// newest bucket is always the one still filling, so two would already cover a
// tick; four leaves room for the aggregation watermark to land late without the
// client seeing a hole it has to refetch around.
const dashboardTailBuckets = 4

// usagePipeline lets the handler report the background collector state and ask
// it to drain CPA's queue. Wired by app.New; nil when ingestion is disabled.
type usagePipeline interface {
	Status(ctx context.Context) (ingest.PipelineStatus, error)
	RefreshNow(ctx context.Context) (ingest.RefreshNowResult, error)
}

// SetUsagePipeline attaches the collector for the status endpoint.
func (h *Handler) SetUsagePipeline(pipeline usagePipeline) {
	if pipeline == nil {
		return
	}
	h.usage = pipeline
}

// dashboard answers purely from Oh My CPA's own database.
//
// This is deliberate: CPA's usage queue is destructive and short-lived, so the
// history the UI promises can only come from records we captured ourselves. It
// also means the dashboard keeps working while CPA is offline.
func (h *Handler) resolveDashboardAPIKey(request *http.Request) string {
	raw := strings.TrimSpace(request.URL.Query().Get("api_key"))
	if raw == "" || h.repo == nil {
		return ""
	}
	fp, err := h.repo.UsageClientKeyFingerprint(raw)
	if err != nil {
		return raw
	}
	return fp
}

// @Summary Get usage analytics dashboard
// @Description Return aggregated request, token, cost, latency, and pipeline coverage metrics for a time window.
// @Tags Dashboard
// @Produce json
// @Security CookieAuth
// @Param preset query string false "Time range preset (15m, 1h, 6h, 24h, 7d, 30d, 90d, today, yesterday, this_week, last_week, this_month, last_month, all)"
// @Param from query integer false "Custom window start timestamp in Unix milliseconds"
// @Param to query integer false "Custom window end timestamp in Unix milliseconds"
// @Param open_end query boolean false "Whether custom window tracks current time"
// @Param api_key query string false "Filter by client API key or hmac fingerprint"
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} dashboardResponse
// @Success 304 "Not Modified"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/dashboard [get]
func (h *Handler) dashboard(writer http.ResponseWriter, request *http.Request) {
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

	response := newDashboardResponse(window)
	apiKey := h.resolveDashboardAPIKey(request)

	scope, cacheable := h.analyticsRequestCacheable(writer, request)
	if !cacheable {
		if !h.analyticsCacheEnabled() {
			h.recordAnalyticsBypass("dashboard")
		}
		facts, err := h.queryDashboard(ctx, window, apiKey)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(writer, http.StatusOK, response)
				return
			}
			writeInternalError(writer, fmt.Errorf("query usage analytics: %w", err))
			return
		}
		h.populateDashboardResponse(ctx, &response, facts)
		writeJSON(writer, http.StatusOK, response)
		return
	}

	wm, wmErr := h.repo.AnalyticsWatermark(ctx, defaultInstanceID())
	if wmErr != nil {
		facts, err := h.queryDashboard(ctx, window, apiKey)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(writer, http.StatusOK, response)
				return
			}
			writeInternalError(writer, fmt.Errorf("query usage analytics: %w", err))
			return
		}
		h.populateDashboardResponse(ctx, &response, facts)
		writeJSON(writer, http.StatusOK, response)
		return
	}

	filterDigest := h.analyticsAPIKeyDigest(apiKey)
	zone := h.insightsZone()
	zoneName := zone.String()
	refNowMS := now.UnixMilli()
	if isCalendarPreset(window.Preset) || window.Preset == dashboardPresetAll {
		refNowMS = h.now().UTC().UnixMilli()
	}

	if isSealedDashboardWindow(window, refNowMS) {
		respKey := fmt.Sprintf("resp|dashboard|%s|%s|%d|%d|%d|%s|%s", scope, window.Preset, window.FromMS, window.ToMS, window.BucketMS, zoneName, filterDigest)
		if h.tryServeSealedResponse(ctx, writer, request, "dashboard", scope, filterDigest, respKey, wm) {
			return
		}
		facts, compEntry, analytics, reusedSeg, err := h.queryDashboardCached(ctx, scope, filterDigest, wm, window, apiKey, true)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(writer, http.StatusOK, response)
				return
			}
			writeInternalError(writer, fmt.Errorf("query usage analytics: %w", err))
			return
		}
		h.populateDashboardResponse(ctx, &response, facts)
		degraded := len(response.Errors) > 0
		_, consistent := h.analyticsWatermarkUnchanged(ctx, wm)
		if !consistent {
			freshFacts, freshErr := h.queryDashboard(ctx, window, apiKey)
			if freshErr != nil {
				if errors.Is(freshErr, sql.ErrNoRows) {
					writeJSON(writer, http.StatusOK, newDashboardResponse(window))
					return
				}
				writeInternalError(writer, fmt.Errorf("query usage analytics: %w", freshErr))
				return
			}
			response = newDashboardResponse(window)
			h.populateDashboardResponse(ctx, &response, freshFacts)
			writeJSON(writer, http.StatusOK, response)
			return
		}
		outcome := "miss"
		if reusedSeg {
			outcome = "partial_hit"
		}
		if payload, ok := h.writeAnalyticsResponse(writer, request, "dashboard", scope, filterDigest, wm, response, degraded, outcome); ok && !degraded {
			sealedEnd := max(window.ToMS, analytics.ToMS)
			if compEntry != nil {
				sealedEnd = max(sealedEnd, compEntry.toMS)
			}
			h.storeSealedResponse(respKey, wm, sealedEnd, true, filterDigest, payload)
		}
		return
	}

	slideKey := dashboardSlidingCacheKey(scope, window, zoneName, filterDigest)
	compFrom, compTo, isSameStretch, hasComp := dashboardComparisonBounds(window, zone)
	if raw, ok := h.analyticsCache.responses.get(slideKey, time.Now()); ok {
		if entry, ok := raw.(*dashboardSlidingEntry); ok && entry.bucketMS == window.BucketMS && entry.hasComp == hasComp {
			if h.canReuseDashboardSliding(ctx, entry, wm, window, compFrom, compTo, hasComp) {
				var comp *dashboardComparison
				if entry.comparison != nil {
					pFrom, pTo := entry.comparison.fromMS, entry.comparison.toMS
					if pFrom == entry.compFromMS && pTo == entry.compToMS {
						pFrom, pTo = compFrom, compTo
					}
					comp = entry.comparison.project(pFrom, pTo, max(int64(1), window.ToMS-window.FromMS+1), isSameStretch)
				}
				facts := buildDashboardFacts(window, entry.analytics, comp)
				if entry.hasCoverage {
					response.Requests = facts.requests
					response.Tokens = facts.tokens
					response.Metrics = facts.metrics
					response.Comparison = facts.comparison
					response.Coverage.FromRollup = facts.rollup
					response.Coverage.FromDetails = facts.details
					response.Coverage.PendingInbox = entry.pendingInbox
					response.Coverage.HasUsage = entry.hasUsage
				} else {
					h.populateDashboardResponse(ctx, &response, facts)
					if _, unchanged := h.analyticsWatermarkUnchanged(ctx, wm); !unchanged {
						freshFacts, freshErr := h.queryDashboard(ctx, window, apiKey)
						if freshErr != nil {
							if errors.Is(freshErr, sql.ErrNoRows) {
								writeJSON(writer, http.StatusOK, newDashboardResponse(window))
								return
							}
							writeInternalError(writer, fmt.Errorf("query usage analytics: %w", freshErr))
							return
						}
						response = newDashboardResponse(window)
						h.populateDashboardResponse(ctx, &response, freshFacts)
						writeJSON(writer, http.StatusOK, response)
						return
					}
					if len(response.Errors) == 0 {
						updated := *entry
						updated.hasCoverage = true
						updated.pendingInbox = response.Coverage.PendingInbox
						updated.hasUsage = response.Coverage.HasUsage
						h.analyticsCache.responses.set(slideKey, &updated, estimateDashboardSlidingBytes(updated.analytics), analyticsSlidingTTL, time.Now())
					}
				}
				degraded := len(response.Errors) > 0
				h.writeAnalyticsResponse(writer, request, "dashboard", scope, filterDigest, wm, response, degraded, "hit")
				return
			}
		}
	}

	facts, compEntry, analytics, reusedSeg, err := h.queryDashboardCached(ctx, scope, filterDigest, wm, window, apiKey, false)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(writer, http.StatusOK, response)
			return
		}
		writeInternalError(writer, fmt.Errorf("query usage analytics: %w", err))
		return
	}
	h.populateDashboardResponse(ctx, &response, facts)
	_, consistent := h.analyticsWatermarkUnchanged(ctx, wm)
	if !consistent {
		freshFacts, freshErr := h.queryDashboard(ctx, window, apiKey)
		if freshErr != nil {
			if errors.Is(freshErr, sql.ErrNoRows) {
				writeJSON(writer, http.StatusOK, newDashboardResponse(window))
				return
			}
			writeInternalError(writer, fmt.Errorf("query usage analytics: %w", freshErr))
			return
		}
		response = newDashboardResponse(window)
		h.populateDashboardResponse(ctx, &response, freshFacts)
		writeJSON(writer, http.StatusOK, response)
		return
	}
	degraded := len(response.Errors) > 0
	if !degraded {
		entry := &dashboardSlidingEntry{
			watermark:    wm,
			fromMS:       window.FromMS,
			toMS:         window.ToMS,
			bucketMS:     window.BucketMS,
			compFromMS:   compFrom,
			compToMS:     compTo,
			hasComp:      hasComp,
			analytics:    analytics,
			comparison:   compEntry,
			hasCoverage:  true,
			pendingInbox: response.Coverage.PendingInbox,
			hasUsage:     response.Coverage.HasUsage,
		}
		h.analyticsCache.responses.set(slideKey, entry, estimateDashboardSlidingBytes(analytics), analyticsSlidingTTL, time.Now())
	}
	outcome := "miss"
	if reusedSeg {
		outcome = "partial_hit"
	}
	h.writeAnalyticsResponse(writer, request, "dashboard", scope, filterDigest, wm, response, degraded, outcome)
}

func (h *Handler) populateDashboardResponse(ctx context.Context, response *dashboardResponse, facts dashboardFacts) {
	response.Requests = facts.requests
	response.Tokens = facts.tokens
	response.Metrics = facts.metrics
	response.Comparison = facts.comparison
	response.Errors = append(response.Errors, facts.partialErrors...)
	response.Coverage.FromRollup = facts.rollup
	response.Coverage.FromDetails = facts.details
	// Collector stats are the one block a live poll skips: they describe the
	// pipeline, not the window, and they move far slower than the numbers
	// printed next to them.
	// The two are read and reported separately: a failed pending count must not
	// leave has_usage false, which the page would read as a deployment with no
	// usage at all.
	if pending, err := h.repo.CountPendingUsageInbox(ctx); err == nil {
		response.Coverage.PendingInbox = pending
	} else {
		response.Errors = append(response.Errors, "pipeline stats unavailable")
	}
	if first, err := h.repo.FirstUsageRecordMS(ctx, defaultInstanceID()); err == nil {
		response.Coverage.HasUsage = first != nil
	} else {
		response.Errors = append(response.Errors, "usage history unavailable")
	}
}

// dashboardTail is the live-poll sibling of dashboard.
//
// @Summary Poll dashboard tail metrics
// @Description Recompute window totals and return the trailing series buckets for live dashboard polling.
// @Tags Dashboard
// @Produce json
// @Security CookieAuth
// @Param preset query string false "Time range preset"
// @Param from query integer false "Custom window start timestamp in Unix milliseconds"
// @Param to query integer false "Custom window end timestamp in Unix milliseconds"
// @Param open_end query boolean false "Whether custom window tracks current time"
// @Param api_key query string false "Filter by client API key or hmac fingerprint"
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} dashboardTailResponse
// @Success 304 "Not Modified"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/management/dashboard/tail [get]
func (h *Handler) dashboardTail(writer http.ResponseWriter, request *http.Request) {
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

	response := dashboardTailResponse{
		Window:   window,
		Requests: dashboardRequests{Series: []dashboardSeriesPoint{}},
		Tokens:   dashboardTokens{Series: []dashboardSeriesPoint{}},
		Metrics:  placeholderDashboardMetrics(),
		Live: dashboardLive{
			AsOfMS:   window.ToMS,
			BucketMS: window.BucketMS,
		},
		Errors: []string{},
	}

	apiKey := h.resolveDashboardAPIKey(request)
	applyTail := func(facts dashboardFacts) {
		response.Requests = facts.requests
		response.Requests.Series = tailBuckets(facts.requests.Series, dashboardTailBuckets)
		response.Tokens = facts.tokens
		response.Tokens.Series = tailBuckets(facts.tokens.Series, dashboardTailBuckets)
		response.Metrics = facts.metrics
		response.Comparison = facts.comparison
		response.Errors = append(response.Errors, facts.partialErrors...)
		// Both series come off the same zero-filled grid, so one pair of markers
		// describes where the tail sits for both of them.
		response.Live.SeriesStartMS = firstBucketMS(facts.requests.Series)
		response.Live.TailFromMS = firstBucketMS(response.Requests.Series)
	}

	scope, cacheable := h.analyticsRequestCacheable(writer, request)
	if !cacheable {
		if !h.analyticsCacheEnabled() {
			h.recordAnalyticsBypass("dashboard_tail")
		}
		facts, err := h.queryDashboard(ctx, window, apiKey)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(writer, http.StatusOK, response)
				return
			}
			writeInternalError(writer, fmt.Errorf("query usage analytics: %w", err))
			return
		}
		applyTail(facts)
		writeJSON(writer, http.StatusOK, response)
		return
	}

	wm, wmErr := h.repo.AnalyticsWatermark(ctx, defaultInstanceID())
	if wmErr != nil {
		facts, err := h.queryDashboard(ctx, window, apiKey)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(writer, http.StatusOK, response)
				return
			}
			writeInternalError(writer, fmt.Errorf("query usage analytics: %w", err))
			return
		}
		applyTail(facts)
		writeJSON(writer, http.StatusOK, response)
		return
	}

	filterDigest := h.analyticsAPIKeyDigest(apiKey)
	zone := h.insightsZone()
	zoneName := zone.String()
	refNowMS := now.UnixMilli()
	if isCalendarPreset(window.Preset) || window.Preset == dashboardPresetAll {
		refNowMS = h.now().UTC().UnixMilli()
	}

	if isSealedDashboardWindow(window, refNowMS) {
		respKey := fmt.Sprintf("resp|dashboard_tail|%s|%s|%d|%d|%d|%s|%s", scope, window.Preset, window.FromMS, window.ToMS, window.BucketMS, zoneName, filterDigest)
		if h.tryServeSealedResponse(ctx, writer, request, "dashboard_tail", scope, filterDigest, respKey, wm) {
			return
		}
		facts, compEntry, analytics, reusedSeg, err := h.queryDashboardCached(ctx, scope, filterDigest, wm, window, apiKey, true)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeJSON(writer, http.StatusOK, response)
				return
			}
			writeInternalError(writer, fmt.Errorf("query usage analytics: %w", err))
			return
		}
		applyTail(facts)
		if _, consistent := h.analyticsWatermarkUnchanged(ctx, wm); !consistent {
			freshFacts, freshErr := h.queryDashboard(ctx, window, apiKey)
			if freshErr != nil {
				if errors.Is(freshErr, sql.ErrNoRows) {
					writeJSON(writer, http.StatusOK, response)
					return
				}
				writeInternalError(writer, fmt.Errorf("query usage analytics: %w", freshErr))
				return
			}
			response.Errors = []string{}
			applyTail(freshFacts)
			writeJSON(writer, http.StatusOK, response)
			return
		}
		degraded := len(response.Errors) > 0
		outcome := "miss"
		if reusedSeg {
			outcome = "partial_hit"
		}
		if payload, ok := h.writeAnalyticsResponse(writer, request, "dashboard_tail", scope, filterDigest, wm, response, degraded, outcome); ok && !degraded {
			sealedEnd := max(window.ToMS, analytics.ToMS)
			if compEntry != nil {
				sealedEnd = max(sealedEnd, compEntry.toMS)
			}
			h.storeSealedResponse(respKey, wm, sealedEnd, false, filterDigest, payload)
		}
		return
	}

	slideKey := dashboardSlidingCacheKey(scope, window, zoneName, filterDigest)
	compFrom, compTo, isSameStretch, hasComp := dashboardComparisonBounds(window, zone)
	if raw, ok := h.analyticsCache.responses.get(slideKey, time.Now()); ok {
		if entry, ok := raw.(*dashboardSlidingEntry); ok && entry.bucketMS == window.BucketMS && entry.hasComp == hasComp {
			if h.canReuseDashboardSliding(ctx, entry, wm, window, compFrom, compTo, hasComp) {
				var comp *dashboardComparison
				if entry.comparison != nil {
					pFrom, pTo := entry.comparison.fromMS, entry.comparison.toMS
					if pFrom == entry.compFromMS && pTo == entry.compToMS {
						pFrom, pTo = compFrom, compTo
					}
					comp = entry.comparison.project(pFrom, pTo, max(int64(1), window.ToMS-window.FromMS+1), isSameStretch)
				}
				facts := buildDashboardFacts(window, entry.analytics, comp)
				applyTail(facts)
				h.writeAnalyticsResponse(writer, request, "dashboard_tail", scope, filterDigest, wm, response, false, "hit")
				return
			}
		}
	}

	facts, compEntry, analytics, reusedSeg, err := h.queryDashboardCached(ctx, scope, filterDigest, wm, window, apiKey, false)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(writer, http.StatusOK, response)
			return
		}
		writeInternalError(writer, fmt.Errorf("query usage analytics: %w", err))
		return
	}
	applyTail(facts)
	if _, consistent := h.analyticsWatermarkUnchanged(ctx, wm); !consistent {
		freshFacts, freshErr := h.queryDashboard(ctx, window, apiKey)
		if freshErr != nil {
			if errors.Is(freshErr, sql.ErrNoRows) {
				writeJSON(writer, http.StatusOK, response)
				return
			}
			writeInternalError(writer, fmt.Errorf("query usage analytics: %w", freshErr))
			return
		}
		response.Errors = []string{}
		applyTail(freshFacts)
		writeJSON(writer, http.StatusOK, response)
		return
	}
	degraded := len(response.Errors) > 0
	if !degraded {
		entry := &dashboardSlidingEntry{
			watermark:  wm,
			fromMS:     window.FromMS,
			toMS:       window.ToMS,
			bucketMS:   window.BucketMS,
			compFromMS: compFrom,
			compToMS:   compTo,
			hasComp:    hasComp,
			analytics:  analytics,
			comparison: compEntry,
		}
		h.analyticsCache.responses.set(slideKey, entry, estimateDashboardSlidingBytes(analytics), analyticsSlidingTTL, time.Now())
	}
	outcome := "miss"
	if reusedSeg {
		outcome = "partial_hit"
	}
	h.writeAnalyticsResponse(writer, request, "dashboard_tail", scope, filterDigest, wm, response, degraded, outcome)
}

// placeholderDashboardMetrics is the cost block a window reports before any
// row has been read: an explicit placeholder, never a silent zero.
func placeholderDashboardMetrics() dashboardMetrics {
	return dashboardMetrics{
		CostSource: "placeholder",
		CostNote:   "model pricing is not configured yet",
	}
}

// newDashboardResponse builds the empty shell both endpoints start from, so a
// query that finds nothing still answers with a complete, renderable window.
func newDashboardResponse(window dashboardWindow) dashboardResponse {
	return dashboardResponse{
		Window:   window,
		Requests: dashboardRequests{Series: []dashboardSeriesPoint{}},
		Tokens:   dashboardTokens{Series: []dashboardSeriesPoint{}},
		Metrics:  placeholderDashboardMetrics(),
		Errors:   []string{},
	}
}

// tailBuckets keeps the last n points of an ordered series without copying the
// whole slice when nothing needs trimming.
func tailBuckets(points []dashboardSeriesPoint, n int) []dashboardSeriesPoint {
	if len(points) <= n {
		return points
	}
	return points[len(points)-n:]
}

func firstBucketMS(points []dashboardSeriesPoint) int64 {
	if len(points) == 0 {
		return 0
	}
	return points[0].TimeMS
}

// dashboardFacts is everything both endpoints derive from one analytics query.
// Keeping the mapping in one place is what lets the tail answer claim the same
// totals as the full response without a second implementation to drift.
type dashboardFacts struct {
	requests      dashboardRequests
	tokens        dashboardTokens
	metrics       dashboardMetrics
	comparison    *dashboardComparison
	partialErrors []string
	rollup        int64
	details       int64
}

// queryDashboard aggregates the window into response bodies alongside a
// totals-only read of the preceding comparison window. Comparison failures
// degrade into partialErrors ("comparison unavailable") so current figures
// remain readable.
func (h *Handler) queryDashboard(ctx context.Context, window dashboardWindow, apiKey string) (dashboardFacts, error) {
	analytics, err := h.repo.QueryUsageAnalyticsFiltered(ctx, defaultInstanceID(),
		window.FromMS, window.ToMS, window.BucketMS, apiKey)
	if err != nil {
		return dashboardFacts{
			requests: dashboardRequests{Series: []dashboardSeriesPoint{}},
			tokens:   dashboardTokens{Series: []dashboardSeriesPoint{}},
			metrics:  placeholderDashboardMetrics(),
		}, err
	}
	comparison, errCmp := h.queryDashboardComparison(ctx, window, apiKey)
	facts := buildDashboardFacts(window, analytics, comparison)
	if errCmp != nil {
		// Previous-period comparison is advisory context; keep the current window's
		// figures readable and surface the degraded read in partial_errors.
		facts.partialErrors = append(facts.partialErrors, "comparison unavailable")
	}
	return facts, nil
}

func buildDashboardFacts(window dashboardWindow, analytics repository.UsageAnalytics, comparison *dashboardComparison) dashboardFacts {
	facts := dashboardFacts{
		requests:   dashboardRequests{Series: []dashboardSeriesPoint{}},
		tokens:     dashboardTokens{Series: []dashboardSeriesPoint{}},
		metrics:    placeholderDashboardMetrics(),
		comparison: comparison,
	}
	totals := analytics.Totals
	success := totals.Requests - totals.Failures
	if success < 0 {
		success = 0
	}
	facts.requests.Total = totals.Requests
	facts.requests.Success = success
	facts.requests.Failed = totals.Failures
	if totals.Requests > 0 {
		rate := roundPercent(float64(success) / float64(totals.Requests))
		facts.requests.SuccessRate = &rate
	}
	if totals.Accounting.CanonicalRequests+totals.Accounting.UnresolvedRequests > 0 {
		accounting := totals.Accounting
		facts.tokens.Accounting = &accounting
	}
	facts.tokens.Total = totals.TotalTokens
	facts.tokens.Input = totals.InputTokens
	facts.tokens.Output = totals.OutputTokens
	facts.tokens.Reasoning = totals.ReasoningTokens
	facts.tokens.Cached = totals.CachedTokens
	facts.tokens.CacheRead = totals.CacheReadTokens
	facts.tokens.CacheCreation = totals.CacheCreationTokens

	minutes := float64(window.ToMS-window.FromMS) / float64(time.Minute/time.Millisecond)
	if minutes < 1 {
		minutes = 1
	}
	if totals.Requests > 0 {
		rpm := roundRate(float64(totals.Requests) / minutes)
		facts.metrics.RPM = &rpm
	}
	if totals.TotalTokens > 0 {
		tpm := roundRate(float64(totals.TotalTokens) / minutes)
		facts.metrics.TPM = &tpm
	}
	// Cache rate is cache reads over prompt tokens.
	//
	// Two traps make this exceed 100% if written naively. CPA's canonical
	// accounting keeps Input.Total = uncached + cacheRead + cacheWrite, so the
	// denominator must be input tokens, not total (which also carries output).
	// And cached_tokens overlaps cache_read_tokens for the same event, so they
	// are alternatives, never a sum.
	facts.metrics.CacheRate = computeCacheRate(totals.UsageTotals)
	if totals.Requests > 0 {
		latency := roundTwo(float64(totals.LatencySumMS) / float64(totals.Requests))
		facts.metrics.AvgLatencyMS = &latency
	}
	if totals.TTFTCount > 0 {
		ttft := roundTwo(float64(totals.TTFTSumMS) / float64(totals.TTFTCount))
		facts.metrics.AvgTTFTMS = &ttft
	}
	// Cost comes from immutable request-time snapshots, read with the rest of the
	// window; unpriced and legacy rows keep it honest via CostSource instead of a
	// fabricated zero.
	if totals.Requests > 0 {
		facts.metrics.Cost = float64(totals.CostNanos) / 1e9
		facts.metrics.CostNanos = totals.CostNanos
		facts.metrics.CostedRequests = totals.CostedRequests
		facts.metrics.CostSource = "estimated"
		facts.metrics.CostNote = ""
		if totals.PricedRequests < totals.Requests {
			facts.metrics.CostSource = "partial"
			facts.metrics.CostNote = "some requests had no price at request time; total excludes them"
		}
	}
	costs := make([]repository.UsageCostBucket, 0, len(analytics.Buckets))
	for _, bucket := range analytics.Buckets {
		costs = append(costs, repository.UsageCostBucket{StartMS: bucket.StartMS, CostNanos: bucket.CostNanos})
	}

	// Zero-fill every bucket in the window. A GROUP BY over sparse data returns
	// only the buckets that have rows, and because the window slides with
	// "now", a refresh can silently merge two populated buckets into one and
	// collapse the sparkline. A fixed grid keeps the series stable.
	series := fillDashboardBuckets(window.FromMS, window.ToMS, window.BucketMS, analytics.Buckets, costs)
	for _, point := range series {
		facts.requests.Series = append(facts.requests.Series, point)
		facts.tokens.Series = append(facts.tokens.Series, dashboardSeriesPoint{
			TimeMS:          point.TimeMS,
			Tokens:          point.Tokens,
			CacheReadTokens: point.CacheReadTokens,
			CacheRate:       point.CacheRate,
			CostNanos:       point.CostNanos,
		})
	}

	facts.rollup = analytics.FromRollup
	facts.details = analytics.FromEvents
	return facts
}

func dashboardSlidingCacheKey(scope string, window dashboardWindow, zoneName, filterDigest string) string {
	if window.Preset == "custom" {
		return fmt.Sprintf("slide|dash|%s|custom|%d|%t|%d|%s|%s", scope, window.FromMS, window.OpenEnd, window.BucketMS, zoneName, filterDigest)
	}
	return fmt.Sprintf("slide|dash|%s|%s|%t|%d|%s|%s", scope, window.Preset, window.OpenEnd, window.BucketMS, zoneName, filterDigest)
}

func estimateDashboardSlidingBytes(analytics repository.UsageAnalytics) int64 {
	return 512 + int64(len(analytics.Buckets))*256
}

func (h *Handler) canReuseDashboardSliding(
	ctx context.Context,
	entry *dashboardSlidingEntry,
	curWM repository.AnalyticsWatermark,
	window dashboardWindow,
	compFrom, compTo int64,
	hasComp bool,
) bool {
	var extra []repository.UsageTimeRange
	if hasComp {
		if entry.comparison != nil && (entry.comparison.fromMS != entry.compFromMS || entry.comparison.toMS != entry.compToMS) &&
			(compFrom != entry.compFromMS || compTo != entry.compToMS) {
			return false
		}
		zone := h.insightsZone()
		oldBucketMS, _, oldBucket := compareBucketSpec(entry.compFromMS, entry.compToMS, zone)
		newBucketMS, _, newBucket := compareBucketSpec(compFrom, compTo, zone)
		if oldBucketMS != newBucketMS || oldBucket != newBucket {
			return false
		}
		var ok bool
		extra, ok = comparisonSlivers(entry.compFromMS, entry.compToMS, compFrom, compTo, curWM)
		if !ok {
			return false
		}
	}
	return h.canReuseSlidingWatermark(ctx, entry.watermark, curWM, entry.fromMS, entry.toMS, window.FromMS, window.ToMS, extra...)
}

func (h *Handler) queryDashboardCached(
	ctx context.Context,
	scope, filterDigest string,
	wm repository.AnalyticsWatermark,
	window dashboardWindow,
	apiKey string,
	sealedWhole bool,
) (dashboardFacts, *cachedDashboardComparisonEntry, repository.UsageAnalytics, bool, error) {
	if window.ToMS <= window.FromMS {
		return dashboardFacts{}, nil, repository.UsageAnalytics{}, false, fmt.Errorf("analytics window must be positive")
	}
	if window.BucketMS <= 0 {
		return dashboardFacts{}, nil, repository.UsageAnalytics{}, false, fmt.Errorf("invalid analytics bucket width %d", window.BucketMS)
	}
	factRes, reusedMain, err := h.queryUsageFactsCached(ctx, scope, filterDigest, wm, repository.UsageFactQuery{
		InstanceID: defaultInstanceID(),
		FromMS:     window.FromMS,
		ToMS:       window.ToMS,
		BucketMS:   window.BucketMS,
		Filters:    repository.ClientKeyFilter(apiKey),
	}, isAnchoredDashboardWindow(window), sealedWhole)
	if err != nil {
		return dashboardFacts{}, nil, repository.UsageAnalytics{}, false, err
	}
	analytics := repository.UsageAnalytics{
		Buckets:    make([]repository.UsageBucket, 0, len(factRes.Rows)),
		FromMS:     factRes.FromMS,
		ToMS:       factRes.ToMS,
		BucketMS:   factRes.BucketMS,
		FromRollup: factRes.FactRequests,
		FromEvents: factRes.DetailRequests,
	}
	for _, row := range factRes.Rows {
		analytics.Totals.Add(row.UsageMeasures)
		analytics.Buckets = append(analytics.Buckets, repository.UsageBucket{StartMS: row.StartMS, UsageMeasures: row.UsageMeasures})
	}

	comp, compEntry, reusedComp, errCmp := h.queryDashboardComparisonCached(ctx, scope, filterDigest, wm, window, apiKey, sealedWhole)
	facts := buildDashboardFacts(window, analytics, comp)
	if errCmp != nil {
		facts.partialErrors = append(facts.partialErrors, "comparison unavailable")
	}
	return facts, compEntry, analytics, reusedMain || reusedComp, nil
}

func (h *Handler) queryDashboardComparisonCached(
	ctx context.Context,
	scope, filterDigest string,
	wm repository.AnalyticsWatermark,
	window dashboardWindow,
	apiKey string,
	sealedWhole bool,
) (*dashboardComparison, *cachedDashboardComparisonEntry, bool, error) {
	zone := h.insightsZone()
	fromMS, toMS, isSameStretch, hasComparison := dashboardComparisonBounds(window, zone)
	if !hasComparison {
		return nil, nil, false, nil
	}
	bucketMS, calendar, _ := compareBucketSpec(fromMS, toMS, zone)
	currentSpanMS := max(int64(1), window.ToMS-window.FromMS+1)
	compIsSealed := sealedWhole || isCalendarPreset(window.Preset)
	compKey := fmt.Sprintf("dashcmp|%s|%d|%d|%d|%s|%s", scope, fromMS, toMS, bucketMS, factCalendarSignature(calendar), filterDigest)
	if compIsSealed {
		if raw, ok := h.analyticsCache.segments.get(compKey, time.Now()); ok {
			if entry, ok := raw.(*cachedDashboardComparisonEntry); ok && entry.guard.isValid(ctx, h.repo, wm) {
				h.recordAnalyticsSegmentHit()
				return entry.project(entry.fromMS, entry.toMS, currentSpanMS, isSameStretch), entry, true, nil
			}
		}
	}
	facts, reusedSeg, err := h.queryUsageFactsCached(ctx, scope, filterDigest, wm, repository.UsageFactQuery{
		InstanceID: defaultInstanceID(),
		FromMS:     fromMS,
		ToMS:       toMS,
		BucketMS:   bucketMS,
		Calendar:   calendar,
		Filters:    repository.ClientKeyFilter(apiKey),
	}, compIsSealed, compIsSealed)
	if err != nil {
		return nil, nil, false, err
	}
	prevSpanMS := max(int64(1), facts.ToMS-facts.FromMS+1)
	unscaled := computeDashboardBaseline(facts.Rows, prevSpanMS, prevSpanMS)
	entry := &cachedDashboardComparisonEntry{
		guard:             newSealedGuard(wm, facts.ToMS, false),
		fromMS:            facts.FromMS,
		toMS:              facts.ToMS,
		rawRequests:       unscaled.rawRequests,
		rawTokens:         unscaled.rawTokens,
		rawCostNanos:      unscaled.rawCostNanos,
		rawCostedRequests: unscaled.rawCostedRequests,
		robustRequests:    unscaled.baselineRequests,
		robustTokens:      unscaled.baselineTokens,
		robustCostNanos:   unscaled.baselineCostNanos,
		robustCostedReqs:  unscaled.baselineCostedRequests,
	}
	if compIsSealed {
		if _, unchanged := h.analyticsWatermarkUnchanged(ctx, wm); unchanged {
			h.analyticsCache.segments.set(compKey, entry, 256, analyticsSealedTTL, time.Now())
		}
	}
	return entry.project(entry.fromMS, entry.toMS, currentSpanMS, isSameStretch), entry, reusedSeg, nil
}

func (h *Handler) queryDashboardComparison(ctx context.Context, window dashboardWindow, apiKey string) (*dashboardComparison, error) {
	fromMS, toMS, isSameStretch, hasComparison := dashboardComparisonBounds(window, h.insightsZone())
	if !hasComparison {
		return nil, nil
	}
	bucketMS, calendar, _ := compareBucketSpec(fromMS, toMS, h.insightsZone())
	facts, err := h.repo.QueryUsageFacts(ctx, repository.UsageFactQuery{
		InstanceID: defaultInstanceID(),
		FromMS:     fromMS,
		ToMS:       toMS,
		BucketMS:   bucketMS,
		Calendar:   calendar,
		Filters:    repository.ClientKeyFilter(apiKey),
	})
	if err != nil {
		return nil, err
	}
	currentSpanMS := max(1, window.ToMS-window.FromMS+1)
	prevSpanMS := max(1, facts.ToMS-facts.FromMS+1)
	baseline := computeDashboardBaseline(facts.Rows, currentSpanMS, prevSpanMS)
	comparison := &dashboardComparison{
		FromMS:                 facts.FromMS,
		ToMS:                   facts.ToMS,
		SameStretch:            isSameStretch,
		Requests:               baseline.rawRequests,
		Tokens:                 baseline.rawTokens,
		CostNanos:              baseline.rawCostNanos,
		CostedRequests:         baseline.rawCostedRequests,
		BaselineRequests:       baseline.baselineRequests,
		BaselineTokens:         baseline.baselineTokens,
		BaselineCostNanos:      baseline.baselineCostNanos,
		BaselineCostedRequests: baseline.baselineCostedRequests,
	}
	return comparison, nil
}

func dashboardComparisonBounds(window dashboardWindow, zone *time.Location) (fromMS, toMS int64, isSameStretch, hasComparison bool) {
	if window.Preset == dashboardPresetAll || window.ToMS <= window.FromMS {
		return 0, 0, false, false
	}
	if calendar, isCalendar := insightsCalendarPresets[window.Preset]; isCalendar {
		if zone == nil {
			zone = time.UTC
		}
		if calendar.previous == 0 {
			anchor := time.UnixMilli(window.ToMS).In(zone)
			fromMS = civilStart(anchor, zone, calendar.unit, 1).UnixMilli()
			toMS = civilStart(anchor, zone, calendar.unit, 0).UnixMilli() - 1
			return fromMS, toMS, false, toMS > fromMS
		}
		mid := time.UnixMilli(window.FromMS + (window.ToMS-window.FromMS)/2).In(zone)
		fromMS = civilStart(mid, zone, calendar.unit, 1).UnixMilli()
		toMS = window.FromMS - 1
		return fromMS, toMS, false, toMS > fromMS
	}
	span := window.ToMS - window.FromMS
	toMS = window.FromMS - 1
	fromMS = toMS - span
	if fromMS <= 0 || toMS <= fromMS {
		return 0, 0, false, false
	}
	return fromMS, toMS, false, true
}

// UsageIngestCollectorDTO describes the usage collector state within pipeline status responses.
type UsageIngestCollectorDTO struct {
	Mode          string     `json:"mode"`
	Running       bool       `json:"running"`
	Captured      int64      `json:"captured"`
	ControlFrames int64      `json:"control_frames"`
	CoverageGaps  int64      `json:"coverage_gaps"`
	LastError     string     `json:"last_error,omitempty"`
	Failing       bool       `json:"failing,omitempty"`
	AuthRejected  bool       `json:"auth_rejected,omitempty"`
	LastCaptureAt *time.Time `json:"last_capture_at,omitempty"`
	LastErrorAt   *time.Time `json:"last_error_at,omitempty"`
	RefreshSignal *time.Time `json:"refresh_signal_at,omitempty"`
}

// UsageIngestDecoderDTO describes the usage decoder loop state within pipeline status responses.
type UsageIngestDecoderDTO struct {
	Running     bool       `json:"running"`
	Decoded     int64      `json:"decoded"`
	Discarded   int64      `json:"discarded"`
	LastError   string     `json:"last_error,omitempty"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`
}

// UsageIngestMaintenanceDTO describes the usage folding and retention maintenance loop state.
type UsageIngestMaintenanceDTO struct {
	Running         bool       `json:"running"`
	Folded          int64      `json:"folded"`
	Purged          int64      `json:"purged"`
	LastError       string     `json:"last_error,omitempty"`
	LastErrorAt     *time.Time `json:"last_error_at,omitempty"`
	LastRunAt       *time.Time `json:"last_run_at,omitempty"`
	LastRetentionAt *time.Time `json:"last_retention_at,omitempty"`
	NextRetentionAt *time.Time `json:"next_retention_at,omitempty"`
	ReleasedPages   int64      `json:"released_pages"`
}

// UsageIngestStatsDTO describes persisted usage pipeline counters while preserving wire field names.
type UsageIngestStatsDTO struct {
	Events          int64  `json:"Events"`
	ErrorEvents     int64  `json:"ErrorEvents"`
	Pending         int64  `json:"Pending"`
	Processed       int64  `json:"Processed"`
	Discarded       int64  `json:"Discarded"`
	FirstEventMS    *int64 `json:"FirstEventMS"`
	LastEventMS     *int64 `json:"LastEventMS"`
	CheckpointFacts int64  `json:"CheckpointFacts"`
}

// UsageIngestGapDTO describes a recorded usage ingestion coverage gap.
type UsageIngestGapDTO struct {
	ID               int64  `json:"id"`
	InstanceID       string `json:"instance_id"`
	SourceMode       string `json:"source_mode"`
	StartedAtMS      int64  `json:"started_at_ms"`
	EndedAtMS        int64  `json:"ended_at_ms"`
	EstimatedCount   int    `json:"estimated_count"`
	ReasonCode       string `json:"reason_code"`
	Summary          string `json:"summary"`
	AcknowledgedAtMS *int64 `json:"acknowledged_at_ms,omitempty"`
}

// UsageIngestStatusResponseDTO describes the usage ingestion pipeline status response for enabled and disabled states.
type UsageIngestStatusResponseDTO struct {
	Enabled     bool                       `json:"enabled"`
	Note        string                     `json:"note,omitempty"`
	Collector   *UsageIngestCollectorDTO   `json:"collector,omitempty"`
	Decoder     *UsageIngestDecoderDTO     `json:"decoder,omitempty"`
	Maintenance *UsageIngestMaintenanceDTO `json:"maintenance,omitempty"`
	Stats       *UsageIngestStatsDTO       `json:"stats,omitempty"`
	RecentGaps  []UsageIngestGapDTO        `json:"recent_gaps,omitempty"`
	Healthy     bool                       `json:"healthy,omitempty"`
}

func projectUsageIngestStatusDTO(status ingest.PipelineStatus) UsageIngestStatusResponseDTO {
	gaps := make([]UsageIngestGapDTO, 0, len(status.RecentGaps))
	for _, gap := range status.RecentGaps {
		gaps = append(gaps, UsageIngestGapDTO{
			ID:               gap.ID,
			InstanceID:       gap.InstanceID,
			SourceMode:       gap.SourceMode,
			StartedAtMS:      gap.StartedAtMS,
			EndedAtMS:        gap.EndedAtMS,
			EstimatedCount:   gap.EstimatedCount,
			ReasonCode:       gap.ReasonCode,
			Summary:          gap.Summary,
			AcknowledgedAtMS: gap.AcknowledgedAtMS,
		})
	}
	return UsageIngestStatusResponseDTO{
		Enabled: status.Enabled,
		Collector: &UsageIngestCollectorDTO{
			Mode:          string(status.Collector.Mode),
			Running:       status.Collector.Running,
			Captured:      status.Collector.Captured,
			ControlFrames: status.Collector.ControlFrames,
			CoverageGaps:  status.Collector.CoverageGaps,
			LastError:     status.Collector.LastError,
			Failing:       status.Collector.Failing,
			AuthRejected:  status.Collector.AuthRejected,
			LastCaptureAt: status.Collector.LastCaptureAt,
			LastErrorAt:   status.Collector.LastErrorAt,
			RefreshSignal: status.Collector.RefreshSignal,
		},
		Decoder: &UsageIngestDecoderDTO{
			Running:     status.Decoder.Running,
			Decoded:     status.Decoder.Decoded,
			Discarded:   status.Decoder.Discarded,
			LastError:   status.Decoder.LastError,
			LastErrorAt: status.Decoder.LastErrorAt,
		},
		Maintenance: &UsageIngestMaintenanceDTO{
			Running:         status.Maintenance.Running,
			Folded:          status.Maintenance.Folded,
			Purged:          status.Maintenance.Purged,
			LastError:       status.Maintenance.LastError,
			LastErrorAt:     status.Maintenance.LastErrorAt,
			LastRunAt:       status.Maintenance.LastRunAt,
			LastRetentionAt: status.Maintenance.LastRetentionAt,
			NextRetentionAt: status.Maintenance.NextRetentionAt,
			ReleasedPages:   status.Maintenance.ReleasedPages,
		},
		Stats: &UsageIngestStatsDTO{
			Events:          status.Stats.Events,
			ErrorEvents:     status.Stats.ErrorEvents,
			Pending:         status.Stats.Pending,
			Processed:       status.Stats.Processed,
			Discarded:       status.Stats.Discarded,
			FirstEventMS:    status.Stats.FirstEventMS,
			LastEventMS:     status.Stats.LastEventMS,
			CheckpointFacts: status.Stats.CheckpointFacts,
		},
		RecentGaps: gaps,
		Healthy:    status.Healthy,
	}
}

// dashboardIngestStatus reports the capture/decode/maintenance loops.
//
// @Summary Get usage ingestion status
// @Description Return the current state of background usage capture, decoding, and rollup loops.
// @Tags Usage
// @Produce json
// @Security CookieAuth
// @Success 200 {object} UsageIngestStatusResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Router /v1/usage/ingest-status [get]
func (h *Handler) dashboardIngestStatus(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.cfg.IsDemoMode {
		// The demonstration has no collector to report on, so it reports the
		// deployment its fixture describes instead of a disabled pipeline; see
		// internal/demo/ingest.go.
		status, err := demo.IngestStatus(request.Context(), h.repo, time.Now().UTC())
		if err != nil {
			writeInternalError(writer, err)
			return
		}
		writeJSON(writer, http.StatusOK, projectUsageIngestStatusDTO(status))
		return
	}
	if h.usage == nil {
		writeJSON(writer, http.StatusOK, UsageIngestStatusResponseDTO{
			Enabled: false,
			Note:    "usage ingestion is disabled for this deployment",
		})
		return
	}
	status, err := h.usage.Status(request.Context())
	if err != nil {
		writeInternalError(writer, fmt.Errorf("read usage pipeline status: %w", err))
		return
	}
	writeJSON(writer, http.StatusOK, projectUsageIngestStatusDTO(status))
}

// refreshUsageIngest drains CPA's usage queue now instead of waiting for the
// collector's next tick, then waits for the captured records to become
// queryable events.
//
// The page's own reads can only ever report what is already stored, so without
// this the refresh button is a re-read that cannot show a request CPA accepted
// one second ago. The drain stays server-side: CPA's queue is destructive, so
// the browser must never pop it itself.
// @Summary Trigger immediate usage ingestion
// @Description Drain the CPA usage queue and process captured records into queryable events.
// @Tags Usage
// @Produce json
// @Security CookieAuth
// @Success 200 {object} ingest.RefreshNowResult
// @Failure 401 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Router /v1/usage/ingest/refresh [post]
func (h *Handler) refreshUsageIngest(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.cfg.IsDemoMode {
		// A manual sync in the demonstration is answered locally: it reports a pass
		// that found an empty queue rather than popping one from a gateway that is
		// not there.
		writeJSON(writer, http.StatusOK, demo.RefreshResult())
		return
	}
	if h.usage == nil {
		// An explicit "disabled" beats an error: the deployment is healthy, it
		// simply captures nothing, and the page can say exactly that.
		writeJSON(writer, http.StatusOK, ingest.RefreshNowResult{Enabled: false})
		return
	}
	// A sync pops CPA's queue and then decodes what it captured, so it needs more
	// room than a read, but the answer must still arrive before the server's own
	// write timeout closes the connection out from under it.
	ctx, cancel := context.WithTimeout(request.Context(), h.refreshTimeout())
	defer cancel()

	result, err := h.usage.RefreshNow(ctx)
	switch {
	case errors.Is(err, ingest.ErrRefreshBusy):
		writeError(writer, http.StatusConflict, err.Error())
		return
	case err != nil:
		// The failure is reported to the caller as a result body as well: the
		// page re-reads stored data either way and needs to say why it may not be
		// current, which a bare status code cannot carry.
		if result.Enabled {
			writeJSON(writer, http.StatusOK, result)
			return
		}
		writeInternalError(writer, fmt.Errorf("refresh usage ingest: %w", err))
		return
	}
	writeJSON(writer, http.StatusOK, result)
}

// usageRefreshGrace covers the decode barrier that runs after the collector's
// last upstream call, on top of the configured request timeout.
const usageRefreshGrace = 10 * time.Second

// usageRefreshCeiling stays under the server's 30s write timeout. A configured
// request timeout larger than this would otherwise let the handler keep working
// on a connection the server had already given up on, and the page would report
// a network failure for a sync that actually succeeded.
const usageRefreshCeiling = 25 * time.Second

func (h *Handler) refreshTimeout() time.Duration {
	budget := h.queryTimeout() + usageRefreshGrace
	return min(budget, usageRefreshCeiling)
}

// dashboardWindow resolves the window a dashboard panel reads.
//
// It adds two things to dashboardWindowFromRequest that need the database. The
// all-time preset starts at the first usage record, which only the store knows.
// And a window reaching behind the request-record horizon is widened to whole
// fact buckets, because a bucket cannot be split once its records are gone; the
// response then states the window that was actually read.
func (h *Handler) dashboardWindow(request *http.Request, now time.Time) (dashboardWindow, string, error) {
	preset := strings.ToLower(strings.TrimSpace(request.URL.Query().Get("preset")))
	isAllTime := preset == dashboardPresetAll && request.URL.Query().Get("from") == "" && request.URL.Query().Get("to") == ""
	var window dashboardWindow
	// A calendar unit is resolved on the handler's clock, as Insights resolves the same preset,
	// so the dashboard and the cube its receipt itemises name the same day.
	if calendar, isCalendar := dashboardCalendarWindow(request, h.now().UTC(), h.insightsZone()); isCalendar {
		window = calendar
	} else if !isAllTime {
		var message string
		if window, message = dashboardWindowFromRequest(request, now); message != "" {
			return dashboardWindow{}, message, nil
		}
	}
	if h.repo == nil {
		if isAllTime {
			return dashboardWindow{}, "", errors.New("database is unavailable")
		}
		return window, "", nil
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()
	if isAllTime {
		// The all-time window is the server's to place, not the caller's, so it
		// follows the handler's clock: an anchored deployment resolves it against
		// its anchor.
		nowMS := h.now().UnixMilli()
		fromMS := nowMS - dashboardAllFallback.Milliseconds()
		first, err := h.repo.FirstUsageRecordMS(ctx, defaultInstanceID())
		if err != nil {
			return dashboardWindow{}, "", err
		}
		if first != nil && *first < fromMS {
			fromMS = *first
		}
		window = dashboardWindow{Preset: dashboardPresetAll, FromMS: fromMS, ToMS: nowMS, Complete: true}
		window.BucketMS = dashboardBucketWidth(time.Duration(nowMS-fromMS) * time.Millisecond).Milliseconds()
	}
	horizonMS, err := h.repo.LifecycleHorizonMS(ctx, repository.LifecycleUsageDetail)
	if err != nil {
		return dashboardWindow{}, "", err
	}
	window.FromMS, window.ToMS, window.BucketMS = repository.AlignUsageWindow(horizonMS, window.FromMS, window.ToMS, window.BucketMS)
	window.Minutes = int((window.ToMS - window.FromMS) / 60000)
	return window, "", nil
}

// dashboardCalendarWindow places a calendar preset ("today", "last_week") on the
// deployment's calendar in the OMC Time Zone, the way Insights places it. Closed
// previous units keep the full-unit bucket grid, while running units ("today",
// "this_week", "this_month") size their buckets from the elapsed span so early
// minutes after midnight, Monday, or the 1st of the month have fine resolution
// instead of collapsing into a single coarse bucket.
func dashboardCalendarWindow(request *http.Request, now time.Time, zone *time.Location) (dashboardWindow, bool) {
	query := request.URL.Query()
	if query.Get("from") != "" || query.Get("to") != "" {
		return dashboardWindow{}, false
	}
	preset := strings.ToLower(strings.TrimSpace(query.Get("preset")))
	calendar, isCalendar := insightsCalendarPresets[preset]
	if !isCalendar {
		return dashboardWindow{}, false
	}
	start := civilStart(now, zone, calendar.unit, calendar.previous)
	end := civilStart(now, zone, calendar.unit, calendar.previous-1)
	fromMS := start.UnixMilli()
	toMS := end.UnixMilli() - 1
	bucketSpan := end.Sub(start)
	isOpenEnd := false
	if calendar.previous == 0 {
		toMS = max(now.UnixMilli(), fromMS+1)
		bucketSpan = time.Duration(toMS-fromMS) * time.Millisecond
		isOpenEnd = true
	}
	window := dashboardWindow{
		Preset:   preset,
		FromMS:   fromMS,
		ToMS:     toMS,
		BucketMS: dashboardBucketWidth(bucketSpan).Milliseconds(),
		Complete: true,
		OpenEnd:  isOpenEnd,
	}
	window.Minutes = int((window.ToMS - window.FromMS) / 60000)
	return window, true
}

// presetErrorMessage lists the presets the requested endpoint accepts. The parser
// is shared with the request list, which does not offer the all-time window, so
// only the dashboard's own routes name it.
func presetErrorMessage(request *http.Request) string {
	if strings.Contains(request.URL.Path, "/management/dashboard") {
		return "preset must be one of today, yesterday, this_week, last_week, this_month, last_month, 15m, 1h, 6h, 24h, 7d, 30d, 90d, all"
	}
	return "preset must be one of 15m, 1h, 6h, 24h, 7d, 30d, 90d"
}

func dashboardWindowFromRequest(request *http.Request, now time.Time) (dashboardWindow, string) {
	query := request.URL.Query()
	preset := strings.ToLower(strings.TrimSpace(query.Get("preset")))
	rawFrom := strings.TrimSpace(query.Get("from"))
	rawTo := strings.TrimSpace(query.Get("to"))

	nowMS := now.UnixMilli()
	var fromMS, toMS int64
	openEnd := false

	switch {
	case rawFrom != "" || rawTo != "":
		if rawFrom == "" {
			return dashboardWindow{}, "from is required when to is set"
		}
		parsedFrom, errFrom := parseMilli(rawFrom)
		if errFrom != nil {
			return dashboardWindow{}, "from and to must be epoch milliseconds"
		}
		parsedTo := nowMS
		// A range with no end is open-ended: the end keeps following the current
		// time, which is what makes it worth polling.
		if rawTo != "" {
			var errTo error
			if parsedTo, errTo = parseMilli(rawTo); errTo != nil {
				return dashboardWindow{}, "from and to must be epoch milliseconds"
			}
		} else {
			openEnd = true
		}
		if parsedTo > nowMS {
			parsedTo = nowMS
		}
		if parsedFrom >= parsedTo {
			return dashboardWindow{}, "from must be earlier than to"
		}
		// Bound the window: an unbounded custom range should be an export job,
		// not an interactive query. An open-ended range is unbounded by
		// definition, so it is bounded by the same cap measured back from now.
		if parsedTo-parsedFrom > maxDashboardWindow.Milliseconds() {
			return dashboardWindow{}, fmt.Sprintf("custom range must not exceed %s", maxDashboardWindow)
		}
		fromMS, toMS = parsedFrom, parsedTo
		preset = "custom"
	case preset == "":
		preset = "24h"
		fallthrough
	default:
		span, known := dashboardPresets[preset]
		if !known {
			return dashboardWindow{}, presetErrorMessage(request)
		}
		fromMS, toMS = nowMS-span.Milliseconds(), nowMS
	}

	bucket := dashboardBucketWidth(time.Duration(toMS-fromMS) * time.Millisecond)
	return dashboardWindow{
		Preset:   preset,
		FromMS:   fromMS,
		ToMS:     toMS,
		BucketMS: bucket.Milliseconds(),
		Minutes:  int((toMS - fromMS) / 60000),
		Complete: true,
		OpenEnd:  openEnd,
	}, ""
}

// cacheRateParts picks the numerator and denominator for the cache hit ratio.
//
// Providers disagree about what `input_tokens` means and CPA's payload carries
// both conventions:
//
//   - OpenAI-style: input already contains the cached prefix, so cache_read is
//     at most input and the ratio is cache_read / input.
//   - Anthropic-style: input_tokens counts only *new* prompt tokens while
//     cache_read_input_tokens is reported separately, so cache_read can exceed
//     input and the prompt side is really input + cache_read.
//
// Comparing the two selects the right denominator for either convention and
// keeps the ratio bounded. cached_tokens overlaps cache_read_tokens, so it only
// serves as a fallback for older payloads without the read field.
//
// Cache-write tokens are NOT added to the denominator. They exist for providers
// whose accounting separates cache buckets from input, but these are window
// totals: the usage facts carry no canonical per-convention breakdown, so a
// window cannot be split by convention. Adding writes for some
// events while leaving others alone is not expressible here, and guessing would
// misreport mixed windows. Deferred until the usage facts can carry per-convention
// token columns.
func cacheRateParts(totals repository.UsageTotals) (int64, int64) {
	numerator := totals.CacheReadTokens
	if numerator == 0 {
		numerator = totals.CachedTokens
	}
	if numerator < 0 {
		numerator = 0
	}
	prompt := totals.InputTokens
	if prompt <= 0 {
		// No prompt breakdown: fall back to the prompt side of the total.
		prompt = totals.TotalTokens - totals.OutputTokens
	}
	if prompt < 0 {
		prompt = 0
	}
	denominator := prompt
	if numerator > prompt {
		denominator = prompt + numerator
	}
	return numerator, denominator
}

// computeCacheRate computes the bounded cache hit percentage for a bucket or window,
// returning nil when there are no prompt tokens to measure a hit rate against.
func computeCacheRate(totals repository.UsageTotals) *float64 {
	numerator, denominator := cacheRateParts(totals)
	if denominator <= 0 {
		return nil
	}
	rate := roundPercent(float64(numerator) / float64(denominator))
	// Presentation policy: the list caps its per-event badge at 99.9%, and
	// the aggregate follows so the two readings agree.
	if rate > 99.9 {
		rate = 99.9
	}
	return &rate
}

// fillDashboardBuckets lays aggregated buckets onto a fixed grid spanning the
// whole window, emitting zero-valued points where nothing was recorded.
func fillDashboardBuckets(fromMS, toMS, bucketMS int64, buckets []repository.UsageBucket, costs []repository.UsageCostBucket) []dashboardSeriesPoint {
	if bucketMS <= 0 {
		return nil
	}
	// Align the first bucket to a multiple of bucketMS so the grid does not
	// shift as the window slides.
	start := fromMS - (fromMS % bucketMS)
	if start < fromMS {
		start += bucketMS
	}
	points := []dashboardSeriesPoint{}
	for at := start; at <= toMS; at += bucketMS {
		points = append(points, dashboardSeriesPoint{TimeMS: at})
	}
	if len(points) == 0 {
		// A window shorter than the stretch to its first grid line - a calendar day whose
		// midnight falls between grid lines, minutes after midnight - still has traffic to
		// show: it gets one point at its start, and everything folds into it.
		points = append(points, dashboardSeriesPoint{TimeMS: fromMS})
	}
	index := make(map[int64]int, len(points))
	for position, point := range points {
		index[point.TimeMS] = position
	}
	bucketTotals := make([]repository.UsageTotals, len(points))
	for _, bucket := range buckets {
		started := bucket.StartMS - (bucket.StartMS % bucketMS)
		if bucket.StartMS%bucketMS != 0 {
			started += bucketMS
		}
		position, exists := index[started]
		if !exists {
			// Bucket outside the visible grid (partial edge bucket); fold it into
			// the nearest point so no captured traffic is dropped.
			if started < points[0].TimeMS {
				position = 0
			} else {
				position = len(points) - 1
			}
		}
		points[position].Requests += bucket.Requests
		points[position].Failures += bucket.Failures
		points[position].Tokens += bucket.TotalTokens
		points[position].CacheReadTokens += bucket.CacheReadTokens
		bucketTotals[position].InputTokens += bucket.InputTokens
		bucketTotals[position].OutputTokens += bucket.OutputTokens
		bucketTotals[position].CachedTokens += bucket.CachedTokens
		bucketTotals[position].CacheReadTokens += bucket.CacheReadTokens
		bucketTotals[position].TotalTokens += bucket.TotalTokens
	}
	for position := range points {
		points[position].CacheRate = computeCacheRate(bucketTotals[position])
	}
	// Request costs are immutable per-event snapshots, so they are summed from a
	// separate query and laid onto the same grid. A bucket with no priced event
	// stays at zero rather than borrowing its neighbours' cost.
	for _, bucket := range costs {
		started := bucket.StartMS - (bucket.StartMS % bucketMS)
		if bucket.StartMS%bucketMS != 0 {
			started += bucketMS
		}
		position, exists := index[started]
		if !exists {
			if started < points[0].TimeMS {
				position = 0
			} else {
				position = len(points) - 1
			}
		}
		points[position].CostNanos += bucket.CostNanos
	}
	return points
}

// dashboardBucketWidth snaps a window to the smallest friendly step that keeps
// the sparkline near the target point count.
func dashboardBucketWidth(span time.Duration) time.Duration {
	return dashboardBucketWidthFor(span, dashboardTargetBuckets)
}

// dashboardBucketWidthFor is the narrowest series step that cuts a span into at most targetBuckets.
func dashboardBucketWidthFor(span time.Duration, targetBuckets int) time.Duration {
	for _, candidate := range dashboardSeriesBucket {
		if int(span/candidate) <= targetBuckets {
			return candidate
		}
	}
	return dashboardSeriesBucket[len(dashboardSeriesBucket)-1]
}

func parseMilli(raw string) (int64, error) {
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, err
	}
	if value <= 0 {
		return 0, errors.New("timestamp must be positive")
	}
	return value, nil
}

func (h *Handler) queryTimeout() time.Duration {
	if h.cfg.RequestTimeout > 0 {
		return h.cfg.RequestTimeout
	}
	return 15 * time.Second
}

func roundPercent(ratio float64) float64 {
	return roundTwo(ratio * 100)
}

// roundRate keeps small rates readable: 20 requests over 90 days is a real
// signal, and rounding it to "0" would read as "no traffic".
func roundRate(value float64) float64 {
	if value > 0 && value < 1 {
		return float64(int64(value*10000+0.5)) / 10000
	}
	return roundTwo(value)
}

func roundTwo(value float64) float64 {
	return float64(int64(value*100+0.5)) / 100
}
