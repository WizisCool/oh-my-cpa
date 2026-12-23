package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/operations"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

const maxAnalyticsCapabilityBytes = 24 << 10

func (h *Handler) bindAnalyticsOperations(service *operations.Service) {
	service.ReadOverview = func(ctx context.Context, input operations.OverviewInput) (operations.OverviewOutput, error) {
		return h.agentReadOverview(ctx, service, input)
	}
	service.AnalyzeUsageAdvanced = func(ctx context.Context, input operations.UsageAnalyzeInput) (operations.UsageAnalyzeOutput, error) {
		return h.agentAnalyzeUsage(ctx, service, input)
	}
	service.AnalyzeQuotaAdvanced = func(ctx context.Context, input operations.QuotaAnalyzeInput) (operations.QuotaAnalyzeOutput, error) {
		return h.agentAnalyzeQuota(ctx, service, input)
	}
	service.ReadLiveRouting = func(ctx context.Context) (operations.LiveRoutingSnapshot, error) {
		return h.agentReadLiveRouting(ctx)
	}
	service.ReadProviderBalances = func(ctx context.Context) ([]operations.ProviderBalanceSummary, error) {
		return h.agentReadProviderBalances(ctx)
	}
}

func agentWantSection(sections []string, name string) bool {
	if len(sections) == 0 {
		return name == "health" || name == "kpi" || name == "alerts"
	}
	for _, s := range sections {
		if strings.EqualFold(strings.TrimSpace(s), name) {
			return true
		}
	}
	return false
}

func (h *Handler) agentReadOverview(ctx context.Context, service *operations.Service, input operations.OverviewInput) (operations.OverviewOutput, error) {
	// Delegate settings/plugins/audit/cooldowns to fallback when requested, while filling
	// rich health, KPI, and actionable alerts from console engines.
	out := operations.OverviewOutput{}
	zone := h.insightsZone()

	if agentWantSection(input.Sections, "health") {
		health := &operations.OverviewHealth{
			IsHealthy:  h.repo != nil && h.repo.SQL().PingContext(ctx) == nil,
			OMCVersion: h.omcVersion(),
			Timezone:   zone.String(),
		}
		if h.repo != nil {
			if pending, err := h.repo.CountPendingUsageInbox(ctx); err == nil {
				health.PendingInbox = pending
			}
			if wm, err := h.repo.AnalyticsWatermark(ctx, defaultInstanceID()); err == nil && wm.DetailHorizonMS > 0 {
				horizon := wm.DetailHorizonMS
				health.RetentionStartMS = &horizon
			}
		}
		cpaCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		gw := h.systemGatewayClient(cpaCtx)
		cpaDTO, cpaVersion, _, _ := h.systemGatewayHealthAndCredentials(cpaCtx, gw)
		cancel()
		connected := cpaDTO.Status == "connected"
		health.CPAConnected = &connected
		if cpaVersion != "" && cpaVersion != "unknown" {
			health.CPAVersion = cpaVersion
		}
		out.Health = health
	}

	if agentWantSection(input.Sections, "kpi") && h.repo != nil {
		preset := strings.TrimSpace(input.Window)
		if preset == "" {
			preset = "24h"
		}
		fromMS, toMS, err := operations.ResolveUsageWindow(ctx, preset, 0, 0, zone)
		if err != nil {
			return out, err
		}
		resolved := agentInsightsRange(fromMS, toMS, "auto", zone)
		req := &http.Request{URL: &url.URL{}}
		if trends, err := h.readTrendsUsage(ctx, req, resolved, repository.UsageDimensionModel, 5); err == nil {
			t := trends.Totals
			kpi := &operations.OverviewKPI{
				Window:      preset,
				FromMS:      fromMS,
				ToMS:        toMS,
				Requests:    t.Requests,
				Failures:    t.Failures,
				TotalTokens: t.TotalTokens,
				CacheRate:   t.CacheRate,
			}
			if t.Requests > 0 {
				sr := float64(t.Requests-t.Failures) * 100 / float64(t.Requests)
				kpi.SuccessRate = &sr
			}
			if t.CostNanos > 0 || t.PricedRequests > 0 {
				usd := float64(t.CostNanos) / 1e9
				kpi.CostUSD = &usd
			}
			spanMin := float64(toMS-fromMS) / 60000.0
			if spanMin > 0 && t.Requests > 0 {
				rpm := float64(t.Requests) / spanMin
				tpm := float64(t.TotalTokens) / spanMin
				kpi.RPM = &rpm
				kpi.TPM = &tpm
			}
			if tele, _, err := h.readTrendsTelemetry(ctx, req, resolved.window, zone, repository.UsageDimensionModel, 5); err == nil {
				kpi.LatencyP50MS = tele.Summary.LatencyP50MS
			}
			out.KPI = kpi
		}
	}

	var live *operations.LiveRoutingSnapshot
	if agentWantSection(input.Sections, "cooldowns") || agentWantSection(input.Sections, "alerts") {
		if snap, err := h.agentReadLiveRouting(ctx); err == nil {
			live = &snap
			if agentWantSection(input.Sections, "cooldowns") {
				out.Cooldowns = snap.Cooldowns
			}
		}
	}

	if agentWantSection(input.Sections, "alerts") {
		alerts := make([]operations.OverviewAlert, 0, 12)
		if live != nil {
			for _, cd := range live.Cooldowns {
				if len(alerts) >= 6 {
					break
				}
				sev := "warning"
				if cd.QuotaExceeded {
					sev = "error"
				}
				alerts = append(alerts, operations.OverviewAlert{
					Severity: sev,
					Kind:     "cooldown",
					Target:   cd.AuthIndex,
					Summary:  fmt.Sprintf("%s credential in cooldown (HTTP %d)", cd.Provider, cd.StatusCode),
				})
			}
		}
		if h.repo != nil {
			qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if qTrends, err := h.readTrendsQuota(qCtx, nil, nil, h.now().UnixMilli()); err == nil {
				for _, cred := range qTrends.Items {
					for _, w := range cred.Windows {
						if len(alerts) >= 12 {
							break
						}
						if w.Status != trendsQuotaLimitReached && w.Status != trendsQuotaProjectedExhaust {
							continue
						}
						sev := "warning"
						if w.Status == trendsQuotaLimitReached {
							sev = "error"
						}
						name := cred.DisplayName
						if name == "" {
							name = cred.AccountLabel
						}
						if name == "" {
							name = cred.AuthIndex
						}
						alerts = append(alerts, operations.OverviewAlert{
							Severity: sev,
							Kind:     "quota_" + w.Status,
							Target:   cred.AuthIndex,
							Summary:  fmt.Sprintf("%s (%s) %s at %.0f%% used", name, cred.Provider, w.Label, w.UsedPercent),
						})
					}
				}
			}
			cancel()
		}
		if service.ReadRouting != nil && len(alerts) < 15 {
			rCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if board, err := service.ReadRouting(rCtx); err == nil {
				var cooldowns []operations.LiveCooldown
				if live != nil {
					cooldowns = live.Cooldowns
				}
				for _, issue := range operations.AuditRoutingBoard(board, cooldowns) {
					if len(alerts) >= 15 {
						break
					}
					if issue.Severity == "info" {
						continue
					}
					alerts = append(alerts, operations.OverviewAlert{
						Severity: issue.Severity,
						Kind:     "routing_" + issue.Code,
						Target:   issue.Target,
						Summary:  issue.Summary,
					})
				}
			}
			cancel()
		}
		out.Alerts = alerts
	}

	// Fill settings / plugins / audit using shared fallback logic when requested.
	var extra []string
	for _, sec := range []string{"settings", "plugins", "audit"} {
		if agentWantSection(input.Sections, sec) {
			extra = append(extra, sec)
		}
	}
	if len(extra) > 0 {
		sub, err := service.ReadOverviewFallback(ctx, operations.OverviewInput{
			Sections:   extra,
			AuditLimit: input.AuditLimit,
		})
		if err != nil {
			return out, err
		}
		out.Settings = sub.Settings
		out.Plugins = sub.Plugins
		out.Audit = sub.Audit
	}
	return out, nil
}

func agentInsightsRange(fromMS, toMS int64, granularity string, zone *time.Location) insightsRange {
	span := toMS - fromMS
	bucket := insightsBucketDay
	switch strings.ToLower(strings.TrimSpace(granularity)) {
	case "hour":
		if span <= maxInsightsHourSpan.Milliseconds() {
			bucket = insightsBucketHour
		}
	case "day":
		bucket = insightsBucketDay
	default:
		if span <= int64(48*time.Hour/time.Millisecond) {
			bucket = insightsBucketHour
		}
	}
	win := insightsWindow{
		Preset:   "custom",
		FromMS:   fromMS,
		ToMS:     toMS,
		Bucket:   bucket,
		Timezone: zone.String(),
	}
	cmp := &insightsCompareWindow{FromMS: fromMS - span - 1, ToMS: fromMS - 1}
	return insightsRange{window: win, compare: cmp, zone: zone, isAutoBucket: granularity == "" || granularity == "auto"}
}

func agentUsageDimension(groupBy string) (repository.UsageDimension, bool) {
	switch strings.ToLower(strings.TrimSpace(groupBy)) {
	case "", "model":
		return repository.UsageDimensionModel, true
	case "provider":
		return repository.UsageDimensionProvider, true
	case "call_point", "model_alias":
		return repository.UsageDimensionCallPoint, true
	case "client_key", "api_key":
		return repository.UsageDimensionKey, true
	case "credential", "auth_index":
		return repository.UsageDimensionCredential, true
	default:
		return "", false
	}
}

func agentSynthRequest(filters *operations.UsageFilters) *http.Request {
	values := url.Values{}
	if filters != nil {
		for _, v := range filters.Providers {
			values.Add("provider", v)
		}
		for _, v := range filters.Models {
			values.Add("model", v)
		}
		for _, v := range filters.CallPoints {
			values.Add("model_alias", v)
		}
		for _, v := range filters.ClientKeys {
			values.Add("api_key", v)
		}
		for _, v := range filters.Credentials {
			values.Add("auth_index", v)
		}
		for _, v := range filters.ClientAgents {
			values.Add("client_agent", v)
		}
	}
	return &http.Request{URL: &url.URL{RawQuery: values.Encode()}}
}

func hasRetainedOnlyFilters(f *operations.UsageFilters) bool {
	if f == nil {
		return false
	}
	return f.Status != "" || f.Search != "" || f.Regex != "" || f.RegexField != "" || f.MinLatencyMS > 0
}

func projectTrendsTotals(t TrendsUsageTotalsDTO) *operations.UsageTotalsSummary {
	var sr *float64
	if t.Requests > 0 {
		v := float64(t.Requests-t.Failures) * 100 / float64(t.Requests)
		sr = &v
	}
	return &operations.UsageTotalsSummary{
		Requests:            t.Requests,
		Failures:            t.Failures,
		SuccessRate:         sr,
		TotalTokens:         t.TotalTokens,
		NetTokens:           t.NetTokens,
		PromptTokens:        t.PromptTokens,
		CompletionTokens:    t.CompletionTokens,
		ReasoningTokens:     t.ReasoningTokens,
		CacheReadTokens:     t.CacheReadTokens,
		CacheCreationTokens: t.CacheCreationTokens,
		CacheRate:           t.CacheRate,
		ReasoningShare:      t.ReasoningShare,
		CostUSD:             float64(t.CostNanos) / 1e9,
		CostNanos:           t.CostNanos,
		PricedRequests:      t.PricedRequests,
	}
}

func (h *Handler) agentAnalyzeUsage(ctx context.Context, service *operations.Service, input operations.UsageAnalyzeInput) (operations.UsageAnalyzeOutput, error) {
	view := strings.ToLower(strings.TrimSpace(input.View))
	if view == "" {
		view = "breakdown"
	}
	// Retained-only filters (status/search/regex/min_latency) or status/all grouping stay on
	// retained_usage_events so filter semantics are never silently dropped.
	dim, isFactDim := agentUsageDimension(input.GroupBy)
	if hasRetainedOnlyFilters(input.Filters) || ((view == "breakdown" || view == "summary") && !isFactDim) {
		return service.AnalyzeUsageFallback(ctx, input)
	}
	if !isFactDim {
		dim = repository.UsageDimensionModel
	}
	zone := h.insightsZone()
	fromMS, toMS, err := operations.ResolveUsageWindow(ctx, input.Preset, input.FromMS, input.ToMS, zone)
	if err != nil {
		return operations.UsageAnalyzeOutput{}, err
	}
	limit := input.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	req := agentSynthRequest(input.Filters)
	resolved := agentInsightsRange(fromMS, toMS, input.Granularity, zone)
	out := operations.UsageAnalyzeOutput{
		View:     view,
		FromMS:   fromMS,
		ToMS:     toMS,
		Timezone: zone.String(),
		Source:   "permanent_rollups_and_events",
	}

	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	switch view {
	case "clients":
		filters := h.insightsRhythmFilters(req)
		clientsRes, err := h.repo.QueryUsageClientAgents(qctx, defaultInstanceID(), fromMS, toMS, filters)
		if err != nil {
			return out, err
		}
		out.Source = "retained_client_agents"
		total := clientsRes.RetainedRequests
		rows := make([]operations.UsageClientRow, 0, len(clientsRes.Items))
		for _, item := range clientsRes.Items {
			share := 0.0
			if total > 0 {
				share = float64(item.Requests) * 100 / float64(total)
			}
			label := item.ID
			if label == "" {
				label = item.Category
			}
			rows = append(rows, operations.UsageClientRow{
				Client:       label,
				Requests:     item.Requests,
				Failures:     item.Failures,
				TotalTokens:  item.TotalTokens,
				CostUSD:      float64(item.CostNanos) / 1e9,
				SharePercent: math.Round(share*100) / 100,
			})
		}
		if len(rows) > limit {
			rows = rows[:limit]
		}
		out.Clients = rows
		out.Coverage = &operations.UsageCoverage{RetainedRequests: clientsRes.RetainedRequests}
		return out, nil

	case "rhythm":
		factQuery := repository.UsageFactQuery{
			InstanceID:   defaultInstanceID(),
			FromMS:       fromMS,
			ToMS:         toMS,
			Calendar:     &repository.UsageCalendar{Location: zone, Unit: repository.UsageCalendarHour},
			Filters:      h.insightsRhythmFilters(req),
			ClientAgents: insightsClientAgents(req),
		}
		res, err := h.repo.QueryUsageFacts(qctx, factQuery)
		if err != nil {
			return out, err
		}
		grid := make([]operations.UsageRhythmCell, 7*24)
		for i := range grid {
			grid[i].Weekday = i / 24
			grid[i].Hour = i % 24
		}
		for _, row := range res.Rows {
			local := time.UnixMilli(row.StartMS).In(zone)
			cell := &grid[((int(local.Weekday())+6)%7)*24+local.Hour()]
			norm, _ := projectInsightsFactMeasures(row.UsageMeasures)
			cell.Requests += norm.Requests
			cell.Tokens += norm.TotalTokens
		}
		nonZero := make([]operations.UsageRhythmCell, 0, len(grid))
		for _, cell := range grid {
			if cell.Requests > 0 {
				nonZero = append(nonZero, cell)
			}
		}
		out.Rhythm = nonZero
		return out, nil

	case "telemetry", "errors":
		tele, _, err := h.readTrendsTelemetry(qctx, req, resolved.window, zone, dim, limit)
		if err != nil {
			return out, err
		}
		out.Source = "retained_telemetry"
		out.Coverage = &operations.UsageCoverage{
			FactRequests:           tele.Coverage.FactRequests,
			RetainedRequests:       tele.Coverage.RetainedRequests,
			RetentionStartMS:       tele.Coverage.RetentionStartMS,
			IsTruncatedByRetention: tele.Coverage.IsTruncatedByRetention,
		}
		out.Telemetry = &operations.UsageTelemetrySummary{
			TotalRequests:    tele.Summary.TotalRequests,
			SuccessRequests:  tele.Summary.SuccessRequests,
			FailedRequests:   tele.Summary.FailedRequests,
			RateLimited429:   tele.Summary.RateLimited429,
			Upstream5xx:      tele.Summary.Upstream5xx,
			StreamTruncated:  tele.Summary.StreamTruncated,
			ForceCooldown:    tele.Summary.ForceCooldown,
			OtherFailures:    tele.Summary.OtherFailures,
			ModelSubstituted: tele.Summary.ModelSubstituted,
			TPSMode:          tele.TPSMode,
			TPSMean:          tele.Summary.TPSMean,
			TPSP50:           tele.Summary.TPSP50,
			TTFTP50MS:        tele.Summary.TTFTP50MS,
			TTFTP95MS:        tele.Summary.TTFTP95MS,
			LatencyP50MS:     tele.Summary.LatencyP50MS,
			LatencyP95MS:     tele.Summary.LatencyP95MS,
		}
		if view == "errors" {
			fgs := make([]operations.UsageFailureGroupRow, 0, min(len(tele.FailureGroups), limit))
			for _, fg := range tele.FailureGroups {
				if len(fgs) >= limit {
					break
				}
				rate := 0.0
				if fg.TotalRequests > 0 {
					rate = float64(fg.FailedRequests) * 100 / float64(fg.TotalRequests)
				}
				topCode := 0
				var topCount int64
				for _, sc := range fg.StatusCodes {
					if sc.Count > topCount {
						topCode, topCount = sc.Code, sc.Count
					}
				}
				fgs = append(fgs, operations.UsageFailureGroupRow{
					Model:           fg.Model,
					Provider:        fg.Provider,
					AuthIndex:       fg.AuthIndex,
					TotalRequests:   fg.TotalRequests,
					FailedRequests:  fg.FailedRequests,
					FailureRate:     math.Round(rate*100) / 100,
					RateLimited429:  fg.RateLimited429,
					Upstream5xx:     fg.Upstream5xx,
					StreamTruncated: fg.StreamTruncated,
					ForceCooldown:   fg.ForceCooldown,
					OtherFailures:   fg.OtherFailures,
					TopStatusCode:   topCode,
					LastFailedAtMS:  fg.LastFailedAtMS,
				})
			}
			out.FailureGroups = fgs
		} else {
			groups := make([]operations.UsageGroupRow, 0, len(tele.Series))
			for _, s := range tele.Series {
				rate := 0.0
				if s.TotalRequests > 0 {
					rate = float64(s.FailedRequests) * 100 / float64(s.TotalRequests)
				}
				groups = append(groups, operations.UsageGroupRow{
					Key:          s.ID,
					Label:        s.Label,
					Requests:     s.TotalRequests,
					Failures:     s.FailedRequests,
					FailureRate:  math.Round(rate*100) / 100,
					LatencyP50MS: s.LatencyP50MS,
					LatencyP95MS: s.LatencyP95MS,
					TTFTP50MS:    s.TTFTP50MS,
					TPSMean:      s.TPSMean,
					TPSP50:       s.TPSP50,
				})
			}
			operations.SortUsageGroupRows(groups, input.SortBy)
			if len(groups) > limit {
				groups = groups[:limit]
			}
			out.Groups = groups
			for i, pair := range tele.SubstitutionPairs {
				if i >= 10 {
					break
				}
				out.Substitutions = append(out.Substitutions, operations.UsageSubstitutionRow{
					RequestedModel: pair.RequestedModel,
					ServedModel:    pair.ServedModel,
					Provider:       pair.Provider,
					Count:          pair.Count,
				})
			}
		}
		return out, nil
	}

	// summary, breakdown, timeseries, compare, anomalies -> permanent rollup + retained facts.
	trends, err := h.readTrendsUsage(qctx, req, resolved, dim, limit)
	if err != nil {
		return out, err
	}
	out.Totals = projectTrendsTotals(trends.Totals)
	out.Coverage = &operations.UsageCoverage{FactRequests: trends.Totals.Requests}
	if trends.CompareTotals != nil && (view == "compare" || view == "summary") {
		ct := trends.CompareTotals
		out.CompareTotals = &operations.UsageTotalsSummary{
			Requests:    ct.BaselineRequests,
			TotalTokens: ct.BaselineTotalTokens,
			NetTokens:   ct.BaselineNetTokens,
			CostUSD:     float64(ct.BaselineCostNanos) / 1e9,
			CostNanos:   ct.BaselineCostNanos,
		}
	}

	switch view {
	case "summary":
		return out, nil

	case "anomalies", "compare":
		for i, r := range trends.Movers.Risers {
			if i >= limit {
				break
			}
			out.Risers = append(out.Risers, operations.UsageMoverRow{
				Key: r.ID, Label: r.Label, Requests: r.Requests, BaselineRequests: r.BaselineRequests,
				DeltaRequests: r.DeltaRequests, NetTokens: r.NetTokens, BaselineNetTokens: r.BaselineNetTokens,
				DeltaPercent: r.DeltaPercent, ZScore: math.Round(r.ZScore*100) / 100, Status: r.Status,
			})
		}
		for i, f := range trends.Movers.Fallers {
			if i >= limit {
				break
			}
			out.Fallers = append(out.Fallers, operations.UsageMoverRow{
				Key: f.ID, Label: f.Label, Requests: f.Requests, BaselineRequests: f.BaselineRequests,
				DeltaRequests: f.DeltaRequests, NetTokens: f.NetTokens, BaselineNetTokens: f.BaselineNetTokens,
				DeltaPercent: f.DeltaPercent, ZScore: math.Round(f.ZScore*100) / 100, Status: f.Status,
			})
		}
		if view == "compare" {
			out.Groups = h.agentFactBreakdownGroups(qctx, req, resolved.window, zone, dim, input.SortBy, limit)
		}
		return out, nil

	case "timeseries":
		// Enrich time buckets with per-bucket failure / latency counts from retained telemetry
		// only where detail coverage covers the bucket; missing detail stays nil (unknown).
		var telePtr *TrendsTelemetryResponseDTO
		if tele, _, err := h.readTrendsTelemetry(qctx, req, resolved.window, zone, dim, 5); err == nil {
			telePtr = &tele
			out.Coverage.RetainedRequests = tele.Coverage.RetainedRequests
			out.Coverage.RetentionStartMS = tele.Coverage.RetentionStartMS
			out.Coverage.IsTruncatedByRetention = tele.Coverage.IsTruncatedByRetention
		}
		buckets := buildUsageTimeBuckets(trends.Buckets, telePtr, resolved.window.Bucket == insightsBucketHour, zone)
		buckets, span := coarsenUsageTimeBuckets(buckets, maxAnalyticsCapabilityBytes-4096)
		if span > 1 {
			out.Coverage.AggregatedBucketSpan = span
		}
		out.Buckets = buckets
		return out, nil

	default: // breakdown
		out.Groups = h.agentFactBreakdownGroups(qctx, req, resolved.window, zone, dim, input.SortBy, limit)
		return out, nil
	}
}

func (h *Handler) agentFactBreakdownGroups(ctx context.Context, req *http.Request, win insightsWindow, zone *time.Location, dim repository.UsageDimension, sortBy string, limit int) []operations.UsageGroupRow {
	query, err := h.trendsFactQuery(ctx, req, win, nil, zone)
	if err != nil {
		return nil
	}
	query.Calendar = nil
	query.Dimensions = []repository.UsageDimension{dim}
	res, err := h.repo.QueryUsageFacts(ctx, query)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(res.Rows))
	type acc struct {
		req, fail, inTok, outTok, totTok, cost, priced int64
	}
	byID := map[string]*acc{}
	for _, row := range res.Rows {
		id := ""
		if len(row.Keys) > 0 {
			id = row.Keys[0]
		}
		a := byID[id]
		if a == nil {
			a = &acc{}
			byID[id] = a
			ids = append(ids, id)
		}
		m, _ := projectInsightsFactMeasures(row.UsageMeasures)
		a.req += m.Requests
		a.fail += m.Failures
		a.inTok += m.InputTokens
		a.outTok += m.OutputTokens
		a.totTok += m.TotalTokens
		a.cost += m.CostNanos
		a.priced += m.PricedRequests
	}
	names, _ := h.trendsGroupNames(ctx, dim, ids)
	rows := make([]operations.UsageGroupRow, 0, len(ids))
	for _, id := range ids {
		a := byID[id]
		name := names[id]
		key, label := name.ID, name.Label
		if key == "" {
			key = id
		}
		if label == "" {
			label = key
		}
		rate := 0.0
		if a.req > 0 {
			rate = math.Round(float64(a.fail)*10000/float64(a.req)) / 100
		}
		rows = append(rows, operations.UsageGroupRow{
			Key:            key,
			Label:          label,
			Requests:       a.req,
			Failures:       a.fail,
			FailureRate:    rate,
			Tokens:         a.totTok,
			InputTokens:    a.inTok,
			OutputTokens:   a.outTok,
			CostUSD:        float64(a.cost) / 1e9,
			CostNanos:      a.cost,
			PricedRequests: a.priced,
		})
	}
	// If sorting by latency or TPS, enrich with telemetry series.
	lowerSort := strings.ToLower(strings.TrimSpace(sortBy))
	if lowerSort == "latency_p95" || lowerSort == "tps" {
		if tele, _, err := h.readTrendsTelemetry(ctx, req, win, zone, dim, max(limit, 25)); err == nil {
			byKey := map[string]TrendsTelemetryGroupSeriesDTO{}
			for _, s := range tele.Series {
				byKey[s.ID] = s
			}
			for i := range rows {
				if s, ok := byKey[rows[i].Key]; ok {
					rows[i].LatencyP50MS = s.LatencyP50MS
					rows[i].LatencyP95MS = s.LatencyP95MS
					rows[i].TTFTP50MS = s.TTFTP50MS
					rows[i].TPSMean = s.TPSMean
					rows[i].TPSP50 = s.TPSP50
				}
			}
		}
	}
	operations.SortUsageGroupRows(rows, sortBy)
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

func quotaUrgencyRank(status string) int {
	switch status {
	case trendsQuotaLimitReached:
		return 0
	case trendsQuotaProjectedExhaust:
		return 1
	case trendsQuotaNormal:
		return 2
	case trendsQuotaUnderutilized:
		return 3
	default:
		return 4
	}
}

func matchesQuotaUrgency(urgency, status string) bool {
	switch strings.ToLower(strings.TrimSpace(urgency)) {
	case "", "all":
		return true
	case "attention":
		return status == trendsQuotaLimitReached || status == trendsQuotaProjectedExhaust
	case "healthy":
		return status == trendsQuotaNormal
	default:
		return status == strings.ToLower(strings.TrimSpace(urgency))
	}
}

func (h *Handler) agentAnalyzeQuota(ctx context.Context, service *operations.Service, input operations.QuotaAnalyzeInput) (operations.QuotaAnalyzeOutput, error) {
	view := strings.ToLower(strings.TrimSpace(input.View))
	if view == "" {
		view = "overview"
	}
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	trends, err := h.readTrendsQuota(qctx, input.Providers, input.AuthIndexes, h.now().UnixMilli())
	if err != nil {
		return operations.QuotaAnalyzeOutput{}, err
	}
	summary := &operations.QuotaSummaryMetrics{
		TotalCredentials:        trends.Summary.ActiveCredentials,
		ObservableWindows:       trends.Summary.ObservableWindows,
		HealthyWindows:          trends.Summary.HealthyWindows,
		LimitReachedWindows:     trends.Summary.LimitReachedWindows,
		ProjectedExhaustWindows: trends.Summary.ProjectedExhaustWindows,
		UnderutilizedWindows:    trends.Summary.UnderutilizedWindows,
	}

	limit := input.Limit
	if limit <= 0 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	offset := max(input.Offset, 0)

	if view == "overview" {
		// Return full normalized quota items enriched with summary, filtered by urgency when specified.
		urgencyByAuth := map[string]string{}
		for _, cred := range trends.Items {
			best := ""
			bestRank := 99
			for _, w := range cred.Windows {
				if r := quotaUrgencyRank(w.Status); r < bestRank {
					bestRank, best = r, w.Status
				}
			}
			urgencyByAuth[cred.AuthIndex] = best
		}
		all, err := service.Quotas(qctx)
		if err != nil {
			return operations.QuotaAnalyzeOutput{}, err
		}
		provSet := map[string]bool{}
		for _, p := range input.Providers {
			provSet[strings.ToLower(strings.TrimSpace(p))] = true
		}
		idxSet := map[string]bool{}
		for _, idx := range input.AuthIndexes {
			idxSet[strings.TrimSpace(idx)] = true
		}
		filtered := make([]operations.Quota, 0, len(all))
		for _, q := range all {
			if len(provSet) > 0 && !provSet[strings.ToLower(q.Provider)] {
				continue
			}
			if len(idxSet) > 0 && !idxSet[q.AuthIndex] {
				continue
			}
			if !matchesQuotaUrgency(input.Urgency, urgencyByAuth[q.AuthIndex]) {
				continue
			}
			filtered = append(filtered, q)
		}
		if offset > len(filtered) {
			offset = len(filtered)
		}
		end := min(offset+limit, len(filtered))
		out := operations.QuotaAnalyzeOutput{
			View:    view,
			Summary: summary,
			Items:   filtered[offset:end],
			Total:   len(filtered),
			HasMore: end < len(filtered),
		}
		if out.HasMore {
			out.NextOffset = end
		}
		for len(out.Items) > 1 {
			raw, _ := json.Marshal(out)
			if len(raw) <= maxAnalyticsCapabilityBytes {
				break
			}
			out.Items = out.Items[:len(out.Items)/2]
			out.HasMore = true
			out.NextOffset = offset + len(out.Items)
		}
		return out, nil
	}

	// forecast / capacity -> flattened, urgency-sorted windows with burn rate, ETA & estimated capacity.
	windows := make([]operations.QuotaForecastWindow, 0, len(trends.Items)*2)
	for _, cred := range trends.Items {
		name := cred.DisplayName
		if name == "" {
			name = cred.AccountLabel
		}
		if name == "" {
			name = cred.AuthIndex
		}
		plan := cred.PlanType
		if cred.PlanTier != "" {
			if plan != "" {
				plan += " (" + cred.PlanTier + ")"
			} else {
				plan = cred.PlanTier
			}
		}
		for _, w := range cred.Windows {
			if !matchesQuotaUrgency(input.Urgency, w.Status) {
				continue
			}
			fw := operations.QuotaForecastWindow{
				AuthIndex:            cred.AuthIndex,
				Name:                 name,
				Provider:             cred.Provider,
				PlanLabel:            plan,
				WindowID:             w.WindowID,
				Label:                w.Label,
				Status:               w.Status,
				UsedPercent:          math.Round(w.UsedPercent*100) / 100,
				RemainingPercent:     math.Round(w.RemainingPercent*100) / 100,
				ProjectedExhaustAtMS: w.ProjectedExhaustAtMS,
				BurnRatePctPerHour:   w.BurnRatePerHour,
				WindowRequests:       w.CurrentRequests,
			}
			if w.CycleResetMS > 0 {
				reset := w.CycleResetMS
				fw.ResetAtMS = &reset
			}
			if w.CurrentCostNanos > 0 {
				usd := float64(w.CurrentCostNanos) / 1e9
				fw.WindowCostUSD = &usd
			}
			if w.Capacity != nil {
				fw.CapacityBasis = w.Capacity.Basis
				req := w.Capacity.Requests
				tok := w.Capacity.Tokens
				fw.EstFullRequests = &req
				fw.EstFullTokens = &tok
				if w.Capacity.CostNanos != nil {
					usd := float64(*w.Capacity.CostNanos) / 1e9
					fw.EstFullCostUSD = &usd
				}
			}
			windows = append(windows, fw)
		}
	}
	sort.SliceStable(windows, func(i, j int) bool {
		ri, rj := quotaUrgencyRank(windows[i].Status), quotaUrgencyRank(windows[j].Status)
		if ri != rj {
			return ri < rj
		}
		return windows[i].UsedPercent > windows[j].UsedPercent
	})
	if offset > len(windows) {
		offset = len(windows)
	}
	end := min(offset+limit, len(windows))
	out := operations.QuotaAnalyzeOutput{
		View:    view,
		Summary: summary,
		Windows: windows[offset:end],
		Total:   len(windows),
		HasMore: end < len(windows),
	}
	if out.HasMore {
		out.NextOffset = end
	}
	for len(out.Windows) > 1 {
		raw, _ := json.Marshal(out)
		if len(raw) <= maxAnalyticsCapabilityBytes {
			break
		}
		out.Windows = out.Windows[:len(out.Windows)/2]
		out.HasMore = true
		out.NextOffset = offset + len(out.Windows)
	}
	return out, nil
}

func (h *Handler) agentReadLiveRouting(ctx context.Context) (operations.LiveRoutingSnapshot, error) {
	if h.repo == nil {
		return operations.LiveRoutingSnapshot{}, fmt.Errorf("database is unavailable")
	}
	now := h.now().UTC()
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	routing, err := h.repo.QueryUsageRouting(qctx, repository.UsageRoutingQuery{
		InstanceID: defaultInstanceID(),
		FromMS:     now.Add(-USAGE_ROUTING_WINDOW).UnixMilli(),
		NowMS:      now.UnixMilli(),
	})
	if err != nil {
		return operations.LiveRoutingSnapshot{}, err
	}
	snap := operations.LiveRoutingSnapshot{
		AsOfMS:    now.UnixMilli(),
		WindowMS:  USAGE_ROUTING_WINDOW.Milliseconds(),
		Cooldowns: make([]operations.LiveCooldown, 0, len(routing.Cooldowns)),
		HasMore:   routing.HasMore,
	}
	for _, cd := range routing.Cooldowns {
		snap.Cooldowns = append(snap.Cooldowns, operations.LiveCooldown{
			AuthIndex:     cd.AuthIndex,
			Provider:      cd.Provider,
			StatusCode:    cd.StatusCode,
			QuotaExceeded: cd.QuotaExceeded,
			UntilMS:       cd.UntilMS,
		})
	}
	maxRecs := min(len(routing.Records), 25)
	snap.RecentAttempts = make([]operations.RequestItem, 0, maxRecs)
	for _, row := range routing.Records[:maxRecs] {
		snap.RecentAttempts = append(snap.RecentAttempts, operations.ProjectRequest(row))
	}
	return snap, nil
}

func (h *Handler) agentReadProviderBalances(ctx context.Context) ([]operations.ProviderBalanceSummary, error) {
	client, err := h.capabilityClient(ctx)
	if err != nil {
		return nil, err
	}
	items := h.readProviderItems(ctx, client)
	targets, _ := h.balanceTargetsFromProviders(ctx, items)
	var rows []ProviderBalanceItemDTO
	if h.cfg.IsDemoMode {
		rows = h.demoProviderBalances(targets)
	} else {
		cache, _ := h.loadProviderBalanceCache(ctx)
		rows = make([]ProviderBalanceItemDTO, 0, len(targets))
		for _, target := range targets {
			rows = append(rows, projectProviderBalanceFromCache(target, cache))
		}
	}
	result := make([]operations.ProviderBalanceSummary, 0, len(rows))
	for _, item := range rows {
		entry := operations.ProviderBalanceSummary{
			ProviderID:   item.ProviderID,
			ProviderName: security.MaskEmailAddresses(security.RedactText(item.DisplayName)),
			Family:       item.OfficialProvider,
			Status:       "unavailable",
		}
		if len(item.Keys) > 0 {
			k := item.Keys[0]
			entry.Status = k.Status
			entry.UpdatedAtMS = k.ObservedAtMS
			switch {
			case k.DeepSeek != nil && len(k.DeepSeek.Balances) > 0:
				b := k.DeepSeek.Balances[0]
				entry.Currency = b.Currency
				val := b.TotalBalance
				entry.Balance = &val
				entry.Summary = fmt.Sprintf("%s %s (granted %s, topped-up %s)", b.Currency, b.TotalBalance, b.GrantedBalance, b.ToppedUpBalance)
			case k.OpenRouter != nil:
				entry.Currency = "USD"
				val := fmt.Sprintf("%.4f", k.OpenRouter.RemainingCredits)
				entry.Balance = &val
				entry.Summary = fmt.Sprintf("USD %.2f remaining of %.2f total (%.2f used)", k.OpenRouter.RemainingCredits, k.OpenRouter.TotalCredits, k.OpenRouter.TotalUsage)
			case k.OpenCodeGo != nil:
				entry.Summary = fmt.Sprintf("rolling %d%%, weekly %d%%, monthly %d%%", k.OpenCodeGo.Rolling.UsedPercent, k.OpenCodeGo.Weekly.UsedPercent, k.OpenCodeGo.Monthly.UsedPercent)
			case k.Error != "":
				entry.Summary = security.RedactText(k.Error)
			}
		}
		result = append(result, entry)
	}
	return result, nil
}

func buildUsageTimeBuckets(trendsBuckets []TrendsUsageBucketDTO, tele *TrendsTelemetryResponseDTO, hourly bool, zone *time.Location) []operations.UsageTimeBucket {
	teleByStart := map[int64]TrendsTelemetryBucketDTO{}
	if tele != nil {
		for _, tb := range tele.Buckets {
			teleByStart[tb.StartMS] = tb
		}
	}
	truncated := tele != nil && (tele.Coverage.IsTruncatedByRetention || tele.Coverage.FactRequests > tele.Coverage.RetainedRequests)
	buckets := make([]operations.UsageTimeBucket, 0, len(trendsBuckets))
	for _, b := range trendsBuckets {
		t := time.UnixMilli(b.StartMS).In(zone)
		label := t.Format("2006-01-02")
		if hourly {
			label = t.Format("01-02 15:04")
		}
		ub := operations.UsageTimeBucket{
			StartMS:         b.StartMS,
			Label:           label,
			Requests:        b.Requests,
			Tokens:          b.TotalTokens,
			CostUSD:         float64(b.CostNanos) / 1e9,
			CompareRequests: b.CompareRequests,
			CompareTokens:   b.CompareTotalTokens,
			CacheRate:       b.CacheRate,
		}
		if b.Requests == 0 {
			zero := int64(0)
			zeroRate := 0.0
			ub.Failures = &zero
			ub.FailureRate = &zeroRate
		} else if tele != nil {
			if tb, hasTB := teleByStart[b.StartMS]; hasTB && (!truncated || tb.TotalRequests >= b.Requests) {
				failures := tb.FailedRequests
				rate := math.Round(float64(failures)*10000/float64(b.Requests)) / 100
				ub.Failures = &failures
				ub.FailureRate = &rate
				ub.LatencyP50MS = tb.LatencyP50MS
				ub.LatencyP95MS = tb.LatencyP95MS
				ub.RateLimited429 = tb.RateLimited429
				ub.Upstream5xx = tb.Upstream5xx
			}
		}
		buckets = append(buckets, ub)
	}
	return buckets
}

func coarsenUsageTimeBuckets(buckets []operations.UsageTimeBucket, maxBytes int) ([]operations.UsageTimeBucket, int) {
	span := 1
	for len(buckets) > 12 {
		raw, err := json.Marshal(buckets)
		if err == nil && len(raw) <= maxBytes {
			break
		}
		merged := make([]operations.UsageTimeBucket, 0, (len(buckets)+1)/2)
		for i := 0; i < len(buckets); i += 2 {
			if i+1 >= len(buckets) {
				merged = append(merged, buckets[i])
				break
			}
			merged = append(merged, mergeUsageTimeBuckets(buckets[i], buckets[i+1]))
		}
		buckets = merged
		span *= 2
	}
	return buckets, span
}

func mergeUsageTimeBuckets(a, b operations.UsageTimeBucket) operations.UsageTimeBucket {
	startLabel := a.Label
	if idx := strings.Index(startLabel, ".."); idx >= 0 {
		startLabel = startLabel[:idx]
	}
	endLabel := b.Label
	if idx := strings.LastIndex(endLabel, ".."); idx >= 0 {
		endLabel = endLabel[idx+2:]
	}
	out := operations.UsageTimeBucket{
		StartMS:        a.StartMS,
		Label:          startLabel + ".." + endLabel,
		Requests:       a.Requests + b.Requests,
		Tokens:         a.Tokens + b.Tokens,
		CostUSD:        a.CostUSD + b.CostUSD,
		RateLimited429: a.RateLimited429 + b.RateLimited429,
		Upstream5xx:    a.Upstream5xx + b.Upstream5xx,
	}
	if a.CompareRequests != nil || b.CompareRequests != nil {
		var v int64
		if a.CompareRequests != nil {
			v += *a.CompareRequests
		}
		if b.CompareRequests != nil {
			v += *b.CompareRequests
		}
		out.CompareRequests = &v
	}
	if a.CompareTokens != nil || b.CompareTokens != nil {
		var v int64
		if a.CompareTokens != nil {
			v += *a.CompareTokens
		}
		if b.CompareTokens != nil {
			v += *b.CompareTokens
		}
		out.CompareTokens = &v
	}
	if a.Failures != nil && b.Failures != nil {
		f := *a.Failures + *b.Failures
		out.Failures = &f
		rate := 0.0
		if out.Requests > 0 {
			rate = math.Round(float64(f)*10000/float64(out.Requests)) / 100
		}
		out.FailureRate = &rate
	}
	return out
}
