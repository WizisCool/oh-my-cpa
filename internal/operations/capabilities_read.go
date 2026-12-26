package operations

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

const (
	// maxCompactResultBytes leaves comfortable headroom under capability.MAX_PAYLOAD_BYTES (32 KiB).
	maxCompactResultBytes = 24 << 10
)

// ── 1. omc_overview ──────────────────────────────────────────────────────────

type OverviewInput struct {
	Sections   []string `json:"sections,omitempty" jsonschema:"Subset to read: health, kpi, alerts, cooldowns, settings, plugins, audit. Defaults to [health, kpi, alerts]."`
	Window     string   `json:"window,omitempty" jsonschema:"KPI window preset: 1h, 6h, 24h (default), 7d, 30d"`
	AuditLimit int      `json:"audit_limit,omitempty" jsonschema:"Max audit entries when audit section requested (1-50, default 20)"`
}

type OverviewHealth struct {
	IsHealthy        bool   `json:"is_healthy"`
	OMCVersion       string `json:"omc_version,omitempty"`
	CPAVersion       string `json:"cpa_version,omitempty"`
	CPAConnected     *bool  `json:"cpa_connected,omitempty"`
	PendingInbox     int64  `json:"pending_inbox,omitempty"`
	RetentionStartMS *int64 `json:"retention_start_ms,omitempty"`
	Timezone         string `json:"timezone,omitempty"`
}

type OverviewKPI struct {
	Window       string   `json:"window"`
	FromMS       int64    `json:"from_ms"`
	ToMS         int64    `json:"to_ms"`
	Requests     int64    `json:"requests"`
	Failures     int64    `json:"failures"`
	SuccessRate  *float64 `json:"success_rate,omitempty"`
	TotalTokens  int64    `json:"total_tokens"`
	CostUSD      *float64 `json:"cost_usd,omitempty"`
	CacheRate    *float64 `json:"cache_rate,omitempty"`
	LatencyP50MS *float64 `json:"latency_p50_ms,omitempty"`
	RPM          *float64 `json:"rpm,omitempty"`
	TPM          *float64 `json:"tpm,omitempty"`
}

type OverviewAlert struct {
	Severity string `json:"severity"`
	Kind     string `json:"kind"`
	Target   string `json:"target"`
	Summary  string `json:"summary"`
}

type OverviewSettings struct {
	Config           map[string]any            `json:"config,omitempty"`
	ConfigRevision   string                    `json:"config_revision,omitempty"`
	Timezone         repository.TimezoneInfo   `json:"timezone"`
	TPSMode          string                    `json:"tps_mode"`
	QuotaAutoRefresh quota.AutoRefreshSettings `json:"quota_auto_refresh"`
}

type PluginStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	IsEnabled bool   `json:"is_enabled"`
}

type AuditSummaryItem struct {
	Action       string `json:"action"`
	Result       string `json:"result"`
	Source       string `json:"source,omitempty"`
	OccurredAtMS int64  `json:"occurred_at_ms"`
}

type LiveCooldown struct {
	AuthIndex     string `json:"auth_index"`
	Provider      string `json:"provider"`
	StatusCode    int    `json:"status_code,omitempty"`
	QuotaExceeded bool   `json:"quota_exceeded"`
	UntilMS       int64  `json:"until_at_ms"`
}

type LiveRoutingSnapshot struct {
	AsOfMS         int64          `json:"as_of_ms"`
	WindowMS       int64          `json:"window_ms"`
	Cooldowns      []LiveCooldown `json:"cooldowns"`
	RecentAttempts []RequestItem  `json:"recent_attempts,omitempty"`
	HasMore        bool           `json:"has_more,omitempty"`
}

type OverviewOutput struct {
	Health    *OverviewHealth    `json:"health,omitempty"`
	KPI       *OverviewKPI       `json:"kpi,omitempty"`
	Alerts    []OverviewAlert    `json:"alerts,omitempty"`
	Cooldowns []LiveCooldown     `json:"cooldowns,omitempty"`
	Settings  *OverviewSettings  `json:"settings,omitempty"`
	Plugins   []PluginStatus     `json:"plugins,omitempty"`
	Audit     []AuditSummaryItem `json:"audit,omitempty"`
}

func wantSection(sections []string, name string) bool {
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

func (s *Service) ReadOverviewFallback(ctx context.Context, input OverviewInput) (OverviewOutput, error) {
	out := OverviewOutput{}
	if wantSection(input.Sections, "health") {
		err := s.Repo.SQL().PingContext(ctx)
		tz, _ := s.Repo.ReadTimezone(ctx)
		out.Health = &OverviewHealth{IsHealthy: err == nil, Timezone: tz.EffectiveTimezone}
	}
	if wantSection(input.Sections, "settings") {
		tz, _ := s.Repo.ReadTimezone(ctx)
		tpsMode, _ := s.Repo.ReadTpsCalculationMode(ctx)
		rawAuto, isStored, _ := s.Repo.GetPreference(ctx, repository.PreferenceQuotaAutoRefresh)
		settings := &OverviewSettings{
			Timezone:         tz,
			TPSMode:          string(tpsMode),
			QuotaAutoRefresh: quota.ResolveAutoRefreshSettings(rawAuto, isStored),
		}
		if s.Client != nil {
			if cfg, err := s.ReadConfig(ctx, Empty{}); err == nil {
				settings.Config = cfg.Values
				settings.ConfigRevision = cfg.Revision
			}
		}
		out.Settings = settings
	}
	if wantSection(input.Sections, "plugins") && s.Client != nil {
		if client, err := s.Client(ctx); err == nil {
			if items, err := client.Plugins(ctx); err == nil {
				plugins := make([]PluginStatus, 0, len(items))
				for _, item := range items {
					plugins = append(plugins, PluginStatus{
						ID: safeLabel(item.ID), Name: safeLabel(item.DisplayName()),
						Version: safeLabel(item.DisplayVersion()), IsEnabled: item.Enabled,
					})
				}
				out.Plugins = plugins
			}
		}
	}
	if wantSection(input.Sections, "audit") {
		limit := input.AuditLimit
		if limit <= 0 {
			limit = 20
		}
		if limit > 50 {
			limit = 50
		}
		events, err := s.Repo.ListAuditEvents(ctx, limit)
		if err != nil {
			return out, err
		}
		items := make([]AuditSummaryItem, 0, len(events))
		for _, event := range events {
			items = append(items, AuditSummaryItem{
				Action: event.Action, Result: event.Result,
				Source: event.SourceSummary, OccurredAtMS: event.OccurredAtMS,
			})
		}
		out.Audit = items
	}
	if wantSection(input.Sections, "cooldowns") && s.ReadLiveRouting != nil {
		if live, err := s.ReadLiveRouting(ctx); err == nil {
			out.Cooldowns = live.Cooldowns
		}
	}
	if wantSection(input.Sections, "alerts") && out.Alerts == nil {
		out.Alerts = []OverviewAlert{}
	}
	return out, nil
}

func (s *Service) registerOverview(registry *capability.Registry) error {
	return read(registry, "omc_overview", "Executive snapshot of this OMC deployment: health/versions/ingest, KPI summary, active alerts & cooldowns, allowlisted settings (CPA scalars, timezone, TPS mode, quota auto-refresh), plugins, and recent audit events. Defaults to health + kpi + alerts.", func(ctx context.Context, input OverviewInput) (OverviewOutput, error) {
		for _, sec := range input.Sections {
			switch strings.ToLower(strings.TrimSpace(sec)) {
			case "health", "kpi", "alerts", "cooldowns", "settings", "plugins", "audit":
			default:
				return OverviewOutput{}, invalidParameters{"unknown section: " + sec}
			}
		}
		if s.ReadOverview != nil {
			return s.ReadOverview(ctx, input)
		}
		return s.ReadOverviewFallback(ctx, input)
	})
}

// ── 2. usage_analyze & requests_inspect ──────────────────────────────────────

type UsageFilters struct {
	Providers    []string `json:"providers,omitempty"`
	Models       []string `json:"models,omitempty"`
	CallPoints   []string `json:"call_points,omitempty"`
	ClientKeys   []string `json:"client_keys,omitempty"`
	Credentials  []string `json:"credentials,omitempty"`
	ClientAgents []string `json:"client_agents,omitempty"`
	Status       string   `json:"status,omitempty" jsonschema:"success or failed"`
	Search       string   `json:"search,omitempty"`
	RegexField   string   `json:"regex_field,omitempty" jsonschema:"model, model_alias, response_model, provider, endpoint, ua or request_id"`
	Regex        string   `json:"regex,omitempty"`
	MinLatencyMS int64    `json:"min_latency_ms,omitempty"`
}

type UsageAnalyzeInput struct {
	View        string        `json:"view,omitempty" jsonschema:"breakdown (default), summary, timeseries, compare, anomalies, telemetry, errors, clients, rhythm"`
	Preset      string        `json:"preset,omitempty" jsonschema:"15m, 1h, 6h, 24h (default), 7d, 30d, 90d, today, yesterday, this_week, this_month, all"`
	FromMS      int64         `json:"from_ms,omitempty" jsonschema:"Inclusive epoch ms; overrides preset"`
	ToMS        int64         `json:"to_ms,omitempty" jsonschema:"Exclusive epoch ms; defaults to analysis anchor"`
	Granularity string        `json:"granularity,omitempty" jsonschema:"For timeseries: auto (default), hour, day"`
	GroupBy     string        `json:"group_by,omitempty" jsonschema:"provider, model (default), call_point, client_key, credential, status, all"`
	SortBy      string        `json:"sort_by,omitempty" jsonschema:"requests (default), cost, tokens, failures, failure_rate, latency_p95, tps"`
	Limit       int           `json:"limit,omitempty" jsonschema:"Max groups (1-50, default 20)"`
	Filters     *UsageFilters `json:"filters,omitempty"`
}

type UsageTotalsSummary struct {
	Requests            int64    `json:"requests"`
	Failures            int64    `json:"failures"`
	SuccessRate         *float64 `json:"success_rate,omitempty"`
	TotalTokens         int64    `json:"total_tokens"`
	NetTokens           int64    `json:"net_tokens,omitempty"`
	PromptTokens        int64    `json:"prompt_tokens,omitempty"`
	CompletionTokens    int64    `json:"completion_tokens,omitempty"`
	ReasoningTokens     int64    `json:"reasoning_tokens,omitempty"`
	CacheReadTokens     int64    `json:"cache_read_tokens,omitempty"`
	CacheCreationTokens int64    `json:"cache_creation_tokens,omitempty"`
	CacheRate           *float64 `json:"cache_rate,omitempty"`
	ReasoningShare      *float64 `json:"reasoning_share,omitempty"`
	CostUSD             float64  `json:"cost_usd"`
	CostNanos           int64    `json:"cost_nanos"`
	PricedRequests      int64    `json:"priced_requests"`
}

type UsageGroupRow struct {
	Key            string   `json:"key"`
	Label          string   `json:"label"`
	Requests       int64    `json:"requests"`
	Failures       int64    `json:"failures"`
	FailureRate    float64  `json:"failure_rate"`
	Tokens         int64    `json:"tokens"`
	InputTokens    int64    `json:"input_tokens,omitempty"`
	OutputTokens   int64    `json:"output_tokens,omitempty"`
	CostUSD        float64  `json:"cost_usd"`
	CostNanos      int64    `json:"cost_nanos"`
	PricedRequests int64    `json:"priced_requests"`
	LatencyP50MS   *float64 `json:"latency_p50_ms,omitempty"`
	LatencyP95MS   *float64 `json:"latency_p95_ms,omitempty"`
	TTFTP50MS      *float64 `json:"ttft_p50_ms,omitempty"`
	TPSMean        *float64 `json:"tps_mean,omitempty"`
	TPSP50         *float64 `json:"tps_p50,omitempty"`
}

type UsageTimeBucket struct {
	StartMS         int64    `json:"start_ms"`
	Label           string   `json:"label"`
	Requests        int64    `json:"requests"`
	Failures        *int64   `json:"failures,omitempty"`
	FailureRate     *float64 `json:"failure_rate,omitempty"`
	Tokens          int64    `json:"tokens"`
	CostUSD         float64  `json:"cost_usd"`
	CompareRequests *int64   `json:"compare_requests,omitempty"`
	CompareTokens   *int64   `json:"compare_tokens,omitempty"`
	CacheRate       *float64 `json:"cache_rate,omitempty"`
	LatencyP50MS    *float64 `json:"latency_p50_ms,omitempty"`
	LatencyP95MS    *float64 `json:"latency_p95_ms,omitempty"`
	RateLimited429  int64    `json:"rate_limited_429,omitempty"`
	Upstream5xx     int64    `json:"upstream_5xx,omitempty"`
}

type UsageMoverRow struct {
	Key               string   `json:"key"`
	Label             string   `json:"label"`
	Requests          int64    `json:"requests"`
	BaselineRequests  int64    `json:"baseline_requests"`
	DeltaRequests     int64    `json:"delta_requests"`
	NetTokens         int64    `json:"net_tokens"`
	BaselineNetTokens int64    `json:"baseline_net_tokens"`
	DeltaPercent      *float64 `json:"delta_percent,omitempty"`
	ZScore            float64  `json:"z_score"`
	Status            string   `json:"status"`
}

type UsageTelemetrySummary struct {
	TotalRequests    int64    `json:"total_requests"`
	SuccessRequests  int64    `json:"success_requests"`
	FailedRequests   int64    `json:"failed_requests"`
	RateLimited429   int64    `json:"rate_limited_429"`
	Upstream5xx      int64    `json:"upstream_5xx"`
	StreamTruncated  int64    `json:"stream_truncated"`
	ForceCooldown    int64    `json:"force_cooldown"`
	OtherFailures    int64    `json:"other_failures"`
	ModelSubstituted int64    `json:"model_substituted"`
	TPSMode          string   `json:"tps_mode,omitempty"`
	TPSMean          *float64 `json:"tps_mean,omitempty"`
	TPSP50           *float64 `json:"tps_p50,omitempty"`
	TTFTP50MS        *float64 `json:"ttft_p50_ms,omitempty"`
	TTFTP95MS        *float64 `json:"ttft_p95_ms,omitempty"`
	LatencyP50MS     *float64 `json:"latency_p50_ms,omitempty"`
	LatencyP95MS     *float64 `json:"latency_p95_ms,omitempty"`
}

type UsageFailureGroupRow struct {
	Model           string  `json:"model"`
	Provider        string  `json:"provider"`
	AuthIndex       string  `json:"auth_index,omitempty"`
	TotalRequests   int64   `json:"total_requests"`
	FailedRequests  int64   `json:"failed_requests"`
	FailureRate     float64 `json:"failure_rate"`
	RateLimited429  int64   `json:"rate_limited_429"`
	Upstream5xx     int64   `json:"upstream_5xx"`
	StreamTruncated int64   `json:"stream_truncated"`
	ForceCooldown   int64   `json:"force_cooldown"`
	OtherFailures   int64   `json:"other_failures"`
	TopStatusCode   int     `json:"top_status_code,omitempty"`
	LastFailedAtMS  int64   `json:"last_failed_at_ms,omitempty"`
}

type UsageSubstitutionRow struct {
	RequestedModel string `json:"requested_model"`
	ServedModel    string `json:"served_model"`
	Provider       string `json:"provider"`
	Count          int64  `json:"count"`
}

type UsageClientRow struct {
	Client       string  `json:"client"`
	Requests     int64   `json:"requests"`
	Failures     int64   `json:"failures"`
	TotalTokens  int64   `json:"total_tokens"`
	CostUSD      float64 `json:"cost_usd"`
	SharePercent float64 `json:"share_percent"`
}

type UsageRhythmCell struct {
	Weekday  int   `json:"weekday"`
	Hour     int   `json:"hour"`
	Requests int64 `json:"requests"`
	Tokens   int64 `json:"tokens"`
}

type UsageCoverage struct {
	FactRequests           int64  `json:"fact_requests"`
	RetainedRequests       int64  `json:"retained_requests"`
	RetentionStartMS       *int64 `json:"retention_start_ms,omitempty"`
	IsTruncatedByRetention bool   `json:"is_truncated_by_retention,omitempty"`
	AggregatedBucketSpan   int    `json:"aggregated_bucket_span,omitempty"`
}

type UsageAnalyzeOutput struct {
	View          string                 `json:"view"`
	FromMS        int64                  `json:"from_ms"`
	ToMS          int64                  `json:"to_ms"`
	Timezone      string                 `json:"timezone"`
	Source        string                 `json:"source"`
	Coverage      *UsageCoverage         `json:"coverage,omitempty"`
	Totals        *UsageTotalsSummary    `json:"totals,omitempty"`
	CompareTotals *UsageTotalsSummary    `json:"compare_totals,omitempty"`
	Groups        []UsageGroupRow        `json:"groups,omitempty"`
	Buckets       []UsageTimeBucket      `json:"buckets,omitempty"`
	Risers        []UsageMoverRow        `json:"risers,omitempty"`
	Fallers       []UsageMoverRow        `json:"fallers,omitempty"`
	Telemetry     *UsageTelemetrySummary `json:"telemetry,omitempty"`
	FailureGroups []UsageFailureGroupRow `json:"failure_groups,omitempty"`
	Substitutions []UsageSubstitutionRow `json:"substitutions,omitempty"`
	Clients       []UsageClientRow       `json:"clients,omitempty"`
	Rhythm        []UsageRhythmCell      `json:"rhythm,omitempty"`
}

// ResolveUsageWindow turns preset or explicit [from_ms, to_ms) into canonical epoch ms bounds in loc.
func ResolveUsageWindow(ctx context.Context, preset string, fromMS, toMS int64, loc *time.Location) (int64, int64, error) {
	if loc == nil {
		loc = time.UTC
	}
	anchorMS := capability.AnchorMS(ctx)
	if toMS == 0 {
		toMS = anchorMS
	}
	if fromMS == 0 {
		anchor := time.UnixMilli(toMS).In(loc)
		switch strings.ToLower(strings.TrimSpace(preset)) {
		case "", "24h":
			fromMS = toMS - int64(24*time.Hour/time.Millisecond)
		case "15m":
			fromMS = toMS - int64(15*time.Minute/time.Millisecond)
		case "1h":
			fromMS = toMS - int64(time.Hour/time.Millisecond)
		case "6h":
			fromMS = toMS - int64(6*time.Hour/time.Millisecond)
		case "7d":
			fromMS = toMS - int64(7*24*time.Hour/time.Millisecond)
		case "30d":
			fromMS = toMS - int64(30*24*time.Hour/time.Millisecond)
		case "90d":
			fromMS = toMS - int64(90*24*time.Hour/time.Millisecond)
		case "today":
			start := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), 0, 0, 0, 0, loc)
			fromMS = start.UnixMilli()
		case "yesterday":
			todayStart := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), 0, 0, 0, 0, loc)
			fromMS = todayStart.AddDate(0, 0, -1).UnixMilli()
			toMS = todayStart.UnixMilli()
		case "this_week":
			weekday := (int(anchor.Weekday()) + 6) % 7 // Monday = 0
			start := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -weekday)
			fromMS = start.UnixMilli()
		case "this_month":
			start := time.Date(anchor.Year(), anchor.Month(), 1, 0, 0, 0, 0, loc)
			fromMS = start.UnixMilli()
		case "all":
			fromMS = toMS - int64(365*24*time.Hour/time.Millisecond)
		default:
			return 0, 0, invalidParameters{"unsupported preset: " + preset}
		}
	}
	if fromMS < 1 || toMS <= fromMS || toMS-fromMS > int64(366*24*time.Hour/time.Millisecond) || toMS > time.Now().Add(time.Minute).UnixMilli() {
		return 0, 0, errors.New("invalid_window")
	}
	return fromMS, toMS, nil
}

func (s *Service) effectiveLocation() (*time.Location, string) {
	if s.Repo != nil && s.Repo.Timezone() != nil {
		loc := s.Repo.Timezone().Location()
		if loc != nil {
			return loc, loc.String()
		}
	}
	return time.UTC, "UTC"
}

func (s *Service) AnalyzeUsageFallback(ctx context.Context, input UsageAnalyzeInput) (UsageAnalyzeOutput, error) {
	loc, tzName := s.effectiveLocation()
	fromMS, toMS, err := ResolveUsageWindow(ctx, input.Preset, input.FromMS, input.ToMS, loc)
	if err != nil {
		return UsageAnalyzeOutput{}, err
	}
	view := strings.ToLower(strings.TrimSpace(input.View))
	if view == "" {
		view = "breakdown"
	}
	groupBy := strings.ToLower(strings.TrimSpace(input.GroupBy))
	if groupBy == "" {
		groupBy = "model"
	}
	limit := input.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	legacy := UsageInput{FromMS: fromMS, ToMS: toMS, GroupBy: groupBy, Limit: limit}
	if input.Filters != nil {
		legacy.Providers = input.Filters.Providers
		legacy.Models = input.Filters.Models
		legacy.CallPoints = input.Filters.CallPoints
		legacy.ClientKeys = input.Filters.ClientKeys
		legacy.Credentials = input.Filters.Credentials
		legacy.Status = input.Filters.Status
		legacy.Search = input.Filters.Search
		legacy.RegexField = input.Filters.RegexField
		legacy.Regex = input.Filters.Regex
		legacy.MinLatency = input.Filters.MinLatencyMS
	}
	filter, err := legacy.filter(ctx)
	if err != nil {
		return UsageAnalyzeOutput{}, err
	}
	qctx, cancel := queryContext(ctx)
	defer cancel()
	var bucketMS int64
	if view == "timeseries" {
		switch strings.ToLower(strings.TrimSpace(input.Granularity)) {
		case "hour":
			bucketMS = int64(time.Hour / time.Millisecond)
		case "day":
			bucketMS = int64(24 * time.Hour / time.Millisecond)
		default:
			if toMS-fromMS > int64(48*time.Hour/time.Millisecond) {
				bucketMS = int64(24 * time.Hour / time.Millisecond)
			} else {
				bucketMS = int64(time.Hour / time.Millisecond)
			}
		}
	}
	agg, err := s.Repo.AggregateUsage(qctx, filter, groupBy, bucketMS)
	if err != nil {
		return UsageAnalyzeOutput{}, err
	}
	out := UsageAnalyzeOutput{
		View: view, FromMS: fromMS, ToMS: toMS, Timezone: tzName, Source: "retained_usage_events",
		Totals: projectAggTotals(agg.Total),
	}
	if view == "timeseries" {
		out.Buckets = make([]UsageTimeBucket, 0, len(agg.Groups))
		for _, g := range agg.Groups {
			rate := 0.0
			if g.Requests > 0 {
				rate = float64(g.Failures) * 100 / float64(g.Requests)
			}
			var startMS int64
			for _, ch := range g.Key {
				if ch >= '0' && ch <= '9' {
					startMS = startMS*10 + int64(ch-'0')
				}
			}
			label := g.Key
			if startMS > 0 {
				t := time.UnixMilli(startMS).In(loc)
				if bucketMS >= int64(24*time.Hour/time.Millisecond) {
					label = t.Format("2006-01-02")
				} else {
					label = t.Format("01-02 15:04")
				}
			}
			failures := g.Failures
			rateCopy := rate
			out.Buckets = append(out.Buckets, UsageTimeBucket{
				StartMS: startMS, Label: label, Requests: g.Requests, Failures: &failures,
				FailureRate: &rateCopy, Tokens: g.Tokens, CostUSD: float64(g.CostNanos) / 1e9,
			})
		}
	} else {
		rows := make([]UsageGroupRow, 0, len(agg.Groups))
		for _, g := range agg.Groups {
			rate := 0.0
			if g.Requests > 0 {
				rate = float64(g.Failures) * 100 / float64(g.Requests)
			}
			rows = append(rows, UsageGroupRow{
				Key: g.Key, Label: g.Key, Requests: g.Requests, Failures: g.Failures,
				FailureRate: rate, Tokens: g.Tokens, InputTokens: g.Input, OutputTokens: g.Output,
				CostUSD: float64(g.CostNanos) / 1e9, CostNanos: g.CostNanos, PricedRequests: g.PricedRequests,
			})
		}
		SortUsageGroupRows(rows, input.SortBy)
		if len(rows) > limit {
			rows = rows[:limit]
		}
		out.Groups = rows
	}
	if view == "compare" {
		span := toMS - fromMS
		prevFilter := filter
		prevFilter.FromMS = fromMS - span
		prevFilter.ToMS = fromMS - 1
		if prevAgg, err := s.Repo.AggregateUsage(qctx, prevFilter, "all", 0); err == nil {
			out.CompareTotals = projectAggTotals(prevAgg.Total)
		}
	}
	return out, nil
}

func projectAggTotals(t repository.UsageGroup) *UsageTotalsSummary {
	var sr *float64
	if t.Requests > 0 {
		v := float64(t.Requests-t.Failures) * 100 / float64(t.Requests)
		sr = &v
	}
	return &UsageTotalsSummary{
		Requests: t.Requests, Failures: t.Failures, SuccessRate: sr,
		TotalTokens: t.Tokens, PromptTokens: t.Input, CompletionTokens: t.Output,
		CostUSD: float64(t.CostNanos) / 1e9, CostNanos: t.CostNanos, PricedRequests: t.PricedRequests,
	}
}

// SortUsageGroupRows orders usage group rows by the requested metric descending.
func SortUsageGroupRows(rows []UsageGroupRow, sortBy string) {
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "cost":
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].CostNanos > rows[j].CostNanos })
	case "tokens":
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Tokens > rows[j].Tokens })
	case "failures":
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Failures > rows[j].Failures })
	case "failure_rate":
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].FailureRate > rows[j].FailureRate })
	case "latency_p95":
		sort.SliceStable(rows, func(i, j int) bool { return ptrFloat(rows[i].LatencyP95MS) > ptrFloat(rows[j].LatencyP95MS) })
	case "tps":
		sort.SliceStable(rows, func(i, j int) bool { return ptrFloat(rows[i].TPSMean) > ptrFloat(rows[j].TPSMean) })
	default:
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Requests > rows[j].Requests })
	}
}

func ptrFloat(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

type RequestsInspectInput struct {
	Mode                 string        `json:"mode,omitempty" jsonschema:"list (default) or detail (automatic when id > 0)"`
	ID                   int64         `json:"id,omitempty" jsonschema:"Request record id for detail mode"`
	IncludeCostBreakdown *bool         `json:"include_cost_breakdown,omitempty" jsonschema:"In detail mode, also attach pricing version/tier/bucket breakdown (default true)"`
	Preset               string        `json:"preset,omitempty" jsonschema:"Time preset: 15m, 1h, 6h, 24h (default), 7d, 30d, today, yesterday"`
	FromMS               int64         `json:"from_ms,omitempty"`
	ToMS                 int64         `json:"to_ms,omitempty"`
	Filters              *UsageFilters `json:"filters,omitempty"`
	Limit                int           `json:"limit,omitempty" jsonschema:"1-50 (default 20)"`
	Cursor               string        `json:"cursor,omitempty"`
}

type RequestsInspectOutput struct {
	Mode          string                           `json:"mode"`
	Items         []RequestItem                    `json:"items,omitempty"`
	NextCursor    string                           `json:"next_cursor,omitempty"`
	HasMore       bool                             `json:"has_more,omitempty"`
	Detail        *RequestDetail                   `json:"detail,omitempty"`
	CostBreakdown *repository.RequestCostBreakdown `json:"cost_breakdown,omitempty"`
}

func (s *Service) registerUsageAnalytics(registry *capability.Registry) error {
	if err := read(registry, "usage_analyze", "Analyze OMC traffic, tokens, cost, latency/TTFT/TPS, error taxonomy, anomalies (z-score risers/fallers), client programs and hourly rhythm using permanent rollups and retained events in OMC timezone. Views: breakdown, summary, timeseries (hour/day), compare, anomalies, telemetry, errors, clients, rhythm.", func(ctx context.Context, input UsageAnalyzeInput) (UsageAnalyzeOutput, error) {
		switch strings.ToLower(strings.TrimSpace(input.View)) {
		case "", "breakdown", "summary", "timeseries", "compare", "anomalies", "telemetry", "errors", "clients", "rhythm":
		default:
			return UsageAnalyzeOutput{}, invalidParameters{"unsupported view: " + input.View}
		}
		if s.AnalyzeUsageAdvanced != nil {
			return s.AnalyzeUsageAdvanced(ctx, input)
		}
		return s.AnalyzeUsageFallback(ctx, input)
	}); err != nil {
		return err
	}
	return read(registry, "requests_inspect", "List filtered individual requests (newest first) or inspect one request's safe metadata, failure classification, and full pricing/cost breakdown in a single call.", func(ctx context.Context, input RequestsInspectInput) (RequestsInspectOutput, error) {
		mode := strings.ToLower(strings.TrimSpace(input.Mode))
		if mode == "" {
			if input.ID > 0 {
				mode = "detail"
			} else {
				mode = "list"
			}
		}
		qctx, cancel := queryContext(ctx)
		defer cancel()
		switch mode {
		case "detail":
			if input.ID <= 0 {
				return RequestsInspectOutput{}, invalidParameters{"id is required in detail mode"}
			}
			row, err := s.Repo.GetUsageEvent(qctx, input.ID)
			if err != nil {
				if errors.Is(err, repository.ErrNotFound) {
					return RequestsInspectOutput{}, errors.New("resource_missing")
				}
				return RequestsInspectOutput{}, err
			}
			detail := RequestDetail{
				RequestItem:       projectRequest(row),
				StructuredUsage:   usage.SanitizeStructuredUsage(row.StructuredUsage),
				FailStatusCode:    row.FailStatusCode,
				FailCode:          row.FailCode,
				UpstreamEndpoint:  usage.NormalizeUpstreamEndpoint(row.UpstreamEndpoint),
				UpstreamOrigin:    usage.NormalizeUpstreamOrigin(row.UpstreamOrigin),
				UpstreamTransport: usage.NormalizeUpstreamTransport(row.UpstreamTransport),
			}
			out := RequestsInspectOutput{Mode: "detail", Detail: &detail}
			if input.IncludeCostBreakdown == nil || *input.IncludeCostBreakdown {
				if breakdown, err := s.Repo.GetUsageEventCostBreakdown(qctx, input.ID); err == nil {
					out.CostBreakdown = &breakdown
				}
			}
			return out, nil
		case "list":
			loc, _ := s.effectiveLocation()
			fromMS, toMS, err := ResolveUsageWindow(ctx, input.Preset, input.FromMS, input.ToMS, loc)
			if err != nil {
				return RequestsInspectOutput{}, err
			}
			limit := input.Limit
			if limit <= 0 {
				limit = 20
			}
			if limit > 50 {
				limit = 50
			}
			legacy := UsageInput{FromMS: fromMS, ToMS: toMS, Limit: limit, Cursor: input.Cursor}
			if input.Filters != nil {
				legacy.Providers = input.Filters.Providers
				legacy.Models = input.Filters.Models
				legacy.CallPoints = input.Filters.CallPoints
				legacy.ClientKeys = input.Filters.ClientKeys
				legacy.Credentials = input.Filters.Credentials
				legacy.Status = input.Filters.Status
				legacy.Search = input.Filters.Search
				legacy.RegexField = input.Filters.RegexField
				legacy.Regex = input.Filters.Regex
				legacy.MinLatency = input.Filters.MinLatencyMS
			}
			filter, err := legacy.filter(ctx)
			if err != nil {
				return RequestsInspectOutput{}, err
			}
			page, err := s.Repo.ListUsageEvents(qctx, filter)
			if err != nil {
				return RequestsInspectOutput{}, err
			}
			items := make([]RequestItem, 0, len(page.Items))
			for _, row := range page.Items {
				items = append(items, projectRequest(row))
			}
			return RequestsInspectOutput{Mode: "list", Items: items, NextCursor: page.NextCursor, HasMore: page.HasMore}, nil
		default:
			return RequestsInspectOutput{}, invalidParameters{"mode must be list or detail"}
		}
	})
}

// ── 3. quota_analyze ─────────────────────────────────────────────────────────

type QuotaAnalyzeInput struct {
	View        string   `json:"view,omitempty" jsonschema:"overview (default), forecast, capacity, warmup"`
	Providers   []string `json:"providers,omitempty" jsonschema:"Filter by OAuth provider (e.g. codex, claude, antigravity)"`
	AuthIndexes []string `json:"auth_indexes,omitempty" jsonschema:"Filter by specific credential auth_indexes"`
	Urgency     string   `json:"urgency,omitempty" jsonschema:"all (default), attention, limit_reached, projected_exhaust, underutilized, healthy"`
	Limit       int      `json:"limit,omitempty" jsonschema:"1-100 (default 25)"`
	Offset      int      `json:"offset,omitempty"`
}

type QuotaSummaryMetrics struct {
	TotalCredentials        int `json:"total_credentials"`
	ObservableWindows       int `json:"observable_windows"`
	HealthyWindows          int `json:"healthy_windows"`
	LimitReachedWindows     int `json:"limit_reached_windows"`
	ProjectedExhaustWindows int `json:"projected_exhaust_windows"`
	UnderutilizedWindows    int `json:"underutilized_windows"`
}

type QuotaForecastWindow struct {
	AuthIndex            string   `json:"auth_index"`
	Name                 string   `json:"name"`
	Provider             string   `json:"provider"`
	PlanLabel            string   `json:"plan_label,omitempty"`
	WindowID             string   `json:"window_id"`
	Label                string   `json:"label,omitempty"`
	Status               string   `json:"status"`
	UsedPercent          float64  `json:"used_percent"`
	RemainingPercent     float64  `json:"remaining_percent"`
	ResetAtMS            *int64   `json:"reset_at_ms,omitempty"`
	ProjectedExhaustAtMS *int64   `json:"projected_exhaust_at_ms,omitempty"`
	BurnRatePctPerHour   *float64 `json:"burn_rate_pct_per_hour,omitempty"`
	WindowRequests       int64    `json:"window_requests,omitempty"`
	WindowCostUSD        *float64 `json:"window_cost_usd,omitempty"`
	EstFullRequests      *int64   `json:"est_full_requests,omitempty"`
	EstFullTokens        *int64   `json:"est_full_tokens,omitempty"`
	EstFullCostUSD       *float64 `json:"est_full_cost_usd,omitempty"`
	CapacityBasis        string   `json:"capacity_basis,omitempty"`
}

type QuotaAnalyzeOutput struct {
	View       string                `json:"view"`
	Summary    *QuotaSummaryMetrics  `json:"summary,omitempty"`
	Items      []Quota               `json:"items,omitempty"`
	Windows    []QuotaForecastWindow `json:"windows,omitempty"`
	Warmup     *warmup.StateView     `json:"warmup,omitempty"`
	Total      int                   `json:"total"`
	HasMore    bool                  `json:"has_more"`
	NextOffset int                   `json:"next_offset,omitempty"`
}

func (s *Service) analyzeQuotaFallback(ctx context.Context, input QuotaAnalyzeInput) (QuotaAnalyzeOutput, error) {
	view := strings.ToLower(strings.TrimSpace(input.View))
	if view == "" {
		view = "overview"
	}
	if view == "warmup" {
		if s.WarmupSettings == nil {
			return QuotaAnalyzeOutput{}, errors.New("capability_unavailable")
		}
		state, err := s.WarmupSettings(ctx)
		if err != nil {
			return QuotaAnalyzeOutput{}, err
		}
		return QuotaAnalyzeOutput{View: "warmup", Warmup: &state, Total: len(state.Tasks)}, nil
	}
	if s.Quotas == nil {
		return QuotaAnalyzeOutput{}, errors.New("capability_unavailable")
	}
	all, err := s.Quotas(ctx)
	if err != nil {
		return QuotaAnalyzeOutput{}, err
	}
	provSet := toLowerSet(input.Providers)
	idxSet := toExactSet(input.AuthIndexes)
	filtered := make([]Quota, 0, len(all))
	for _, q := range all {
		if len(provSet) > 0 && !provSet[strings.ToLower(q.Provider)] {
			continue
		}
		if len(idxSet) > 0 && !idxSet[q.AuthIndex] {
			continue
		}
		filtered = append(filtered, q)
	}
	limit, offset := clampPage(input.Limit, input.Offset, 25, 100)
	if offset > len(filtered) {
		offset = len(filtered)
	}
	end := min(offset+limit, len(filtered))
	page := filtered[offset:end]
	out := QuotaAnalyzeOutput{
		View: view, Items: page, Total: len(filtered),
		HasMore: end < len(filtered),
	}
	if out.HasMore {
		out.NextOffset = end
	}
	// Adaptive payload guard.
	for len(out.Items) > 1 {
		raw, _ := json.Marshal(out)
		if len(raw) <= maxCompactResultBytes {
			break
		}
		out.Items = out.Items[:len(out.Items)/2]
		out.HasMore = true
		out.NextOffset = offset + len(out.Items)
	}
	return out, nil
}

func (s *Service) registerQuotaAnalytics(registry *capability.Registry) error {
	if err := read(registry, "quota_analyze", "Analyze OAuth credential quotas, subscription plans, burn rates, projected exhaustion ETAs, estimated full-window capacity, and warmup schedules. Paginated and filterable by provider, auth_index and urgency.", func(ctx context.Context, input QuotaAnalyzeInput) (QuotaAnalyzeOutput, error) {
		switch strings.ToLower(strings.TrimSpace(input.View)) {
		case "", "overview", "forecast", "capacity", "warmup":
		default:
			return QuotaAnalyzeOutput{}, invalidParameters{"view must be overview, forecast, capacity, or warmup"}
		}
		if strings.EqualFold(strings.TrimSpace(input.View), "warmup") {
			return s.analyzeQuotaFallback(ctx, input)
		}
		if s.AnalyzeQuotaAdvanced != nil {
			return s.AnalyzeQuotaAdvanced(ctx, input)
		}
		return s.analyzeQuotaFallback(ctx, input)
	}); err != nil {
		return err
	}
	if err := s.registerQuotaRefresh(registry); err != nil {
		return err
	}
	return s.registerQuotaMutate(registry)
}

// ── 4. inventory_read ────────────────────────────────────────────────────────

type InventoryInput struct {
	Resource         string `json:"resource" jsonschema:"providers, oauth_credentials, oauth_policies, client_keys, models, balances, icons"`
	ID               string `json:"id,omitempty" jsonschema:"Exact id or auth_index lookup"`
	Family           string `json:"family,omitempty" jsonschema:"Filter by provider family"`
	Query            string `json:"query,omitempty" jsonschema:"Case-insensitive substring search"`
	Status           string `json:"status,omitempty" jsonschema:"all (default), enabled, disabled"`
	IncludeModelInfo bool   `json:"include_model_info,omitempty" jsonschema:"For models: include full OpenRouter descriptions"`
	Limit            int    `json:"limit,omitempty" jsonschema:"1-100 (default 25)"`
	Offset           int    `json:"offset,omitempty"`
}

type ProviderBalanceSummary struct {
	ProviderID   string  `json:"provider_id"`
	ProviderName string  `json:"provider_name"`
	Family       string  `json:"family"`
	Status       string  `json:"status"`
	Currency     string  `json:"currency,omitempty"`
	Balance      *string `json:"balance,omitempty"`
	Summary      string  `json:"summary,omitempty"`
	UpdatedAtMS  int64   `json:"updated_at_ms,omitempty"`
}

type CompactModelSpec struct {
	ContextLength       int64    `json:"context_length,omitempty"`
	MaxCompletionTokens int64    `json:"max_completion_tokens,omitempty"`
	InputModalities     []string `json:"input_modalities,omitempty"`
	OutputModalities    []string `json:"output_modalities,omitempty"`
	ReasoningEfforts    []string `json:"reasoning_efforts,omitempty"`
}

type InventoryOutput struct {
	Resource        string                       `json:"resource"`
	Revision        string                       `json:"revision,omitempty"`
	Total           int                          `json:"total"`
	HasMore         bool                         `json:"has_more"`
	NextOffset      int                          `json:"next_offset,omitempty"`
	Providers       []Provider                   `json:"providers,omitempty"`
	Credentials     []Credential                 `json:"credentials,omitempty"`
	OAuthAliases    map[string][]OAuthModelAlias `json:"oauth_aliases,omitempty"`
	OAuthExclusions map[string][]string          `json:"oauth_exclusions,omitempty"`
	OAuthProviders  []string                     `json:"oauth_providers,omitempty"`
	Keys            []Key                        `json:"keys,omitempty"`
	Models          []string                     `json:"models,omitempty"`
	ModelRoutes     []ModelSquareRoute           `json:"model_routes,omitempty"`
	ModelSpecs      map[string]CompactModelSpec  `json:"model_specs,omitempty"`
	ModelInfo       map[string]ModelReference    `json:"model_info,omitempty"`
	Balances        []ProviderBalanceSummary     `json:"balances,omitempty"`
	Icons           []repository.CustomIcon      `json:"icons,omitempty"`
}

func (s *Service) registerInventory(registry *capability.Registry) error {
	return read(registry, "inventory_read", "Paginated, filterable inventory of OMC resources (never exposes raw secrets): providers, oauth_credentials, oauth_policies (aliases, exclusions, supported providers), client_keys, models (advertised routes + compact specs), balances, icons.", func(ctx context.Context, input InventoryInput) (InventoryOutput, error) {
		res := strings.ToLower(strings.TrimSpace(input.Resource))
		limit, offset := clampPage(input.Limit, input.Offset, 25, 100)
		q := strings.ToLower(strings.TrimSpace(input.Query))
		fam := strings.ToLower(strings.TrimSpace(input.Family))
		status := strings.ToLower(strings.TrimSpace(input.Status))
		out := InventoryOutput{Resource: res}

		switch res {
		case "providers":
			if s.ListProviders == nil {
				return out, errors.New("capability_unavailable")
			}
			items, err := s.ListProviders(ctx)
			if err != nil {
				return out, err
			}
			filtered := make([]Provider, 0, len(items))
			for _, item := range items {
				if input.ID != "" && item.ID != input.ID {
					continue
				}
				if fam != "" && strings.ToLower(item.Family) != fam {
					continue
				}
				if status == "enabled" && item.IsDisabled || status == "disabled" && !item.IsDisabled {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(item.ID+" "+item.Name+" "+item.UpstreamName+" "+item.Family), q) {
					continue
				}
				filtered = append(filtered, item)
			}
			if input.ID != "" && len(filtered) == 0 {
				return out, errors.New("resource_missing")
			}
			page, total, hasMore, nextOffset := paginateSlice(filtered, offset, limit)
			out.Providers, out.Total, out.HasMore, out.NextOffset = page, total, hasMore, nextOffset
			return trimInventoryPayload(out, offset), nil

		case "oauth_credentials":
			client, err := s.Client(ctx)
			if err != nil {
				return out, err
			}
			files, err := client.AuthFiles(ctx)
			if err != nil {
				return out, err
			}
			filtered := make([]Credential, 0, len(files.Files))
			for _, file := range files.Files {
				if input.ID != "" && file.AuthIndex != input.ID && file.Name != input.ID {
					continue
				}
				if fam != "" && strings.ToLower(file.Provider) != fam {
					continue
				}
				if status == "enabled" && file.Disabled || status == "disabled" && !file.Disabled {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(file.Name+" "+file.AuthIndex+" "+file.Provider+" "+file.Status), q) {
					continue
				}
				filtered = append(filtered, Credential{
					CredentialRecoverySummary: file.SafeRecoverySummary(),
					RecoverySupported:         file.RecoverySupported(),
					SIWCStatus:                file.SafeSIWCSummary().SIWCStatus,
					SIWCBindSupported:         file.SIWCBindSupported,
					UseSIWC:                   file.UseSIWC,
					SIWCBound:                 file.SIWCBound,
					SIWCExpiresAt:             file.SafeSIWCSummary().SIWCExpiresAt,
					Name:                      safeLabel(file.Name),
					AuthIndex:                 file.AuthIndex,
					Provider:                  file.Provider,
					Status:                    file.Status,
					IsDisabled:                file.Disabled,
					Revision:                  s.revision(file),
				})
			}
			page, total, hasMore, nextOffset := paginateSlice(filtered, offset, limit)
			out.Credentials, out.Total, out.HasMore, out.NextOffset = page, total, hasMore, nextOffset
			return trimInventoryPayload(out, offset), nil

		case "oauth_policies":
			providers := make([]string, 0, len(management.OAuthProviders))
			for _, p := range management.OAuthProviders {
				providers = append(providers, p.ID)
			}
			out.OAuthProviders = providers
			if s.OAuthModelAliases != nil {
				if aliases, rev, err := s.OAuthModelAliases(ctx); err == nil {
					if aliases == nil {
						aliases = map[string][]OAuthModelAlias{}
					}
					out.OAuthAliases = aliases
					out.Revision = rev
				}
			}
			if s.OAuthExcludedModels != nil {
				if excluded, _, err := s.OAuthExcludedModels(ctx); err == nil {
					if excluded == nil {
						excluded = map[string][]string{}
					}
					out.OAuthExclusions = excluded
				}
			}
			out.Total = len(providers)
			return out, nil

		case "client_keys":
			client, err := s.Client(ctx)
			if err != nil {
				return out, err
			}
			keys, err := client.ClientAPIKeys(ctx)
			if err != nil {
				return out, err
			}
			aliases, err := s.Repo.ListClientKeyAliases(ctx, "default")
			if err != nil {
				return out, err
			}
			out.Revision = s.revision(keys)
			all := make([]Key, 0, len(keys))
			for index, raw := range keys {
				fp, err := s.Repo.UsageClientKeyFingerprint(strings.TrimSpace(raw))
				if err != nil {
					return out, err
				}
				alias := aliases[fp]
				item := Key{Index: index, Fingerprint: fp, Mask: safeLabel(security.MaskSecret(strings.TrimSpace(raw))), Alias: safeLabel(alias.Alias), Version: alias.Version}
				if input.ID != "" && item.Fingerprint != input.ID {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(item.Alias+" "+item.Mask+" "+item.Fingerprint), q) {
					continue
				}
				all = append(all, item)
			}
			page, total, hasMore, nextOffset := paginateSlice(all, offset, limit)
			out.Keys, out.Total, out.HasMore, out.NextOffset = page, total, hasMore, nextOffset
			return out, nil

		case "models":
			dir, err := s.ListModelSquare(ctx, ModelSquareQuery{})
			if err != nil {
				return out, err
			}
			routes := make([]ModelSquareRoute, 0, len(dir.Routes))
			for _, r := range dir.Routes {
				if input.ID != "" && r.CallPoint != input.ID && r.UpstreamModel != input.ID {
					continue
				}
				if fam != "" && !strings.HasPrefix(strings.ToLower(r.ProviderID), fam) {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(r.CallPoint+" "+r.UpstreamModel+" "+r.ProviderID), q) {
					continue
				}
				routes = append(routes, r)
			}
			page, total, hasMore, nextOffset := paginateSlice(routes, offset, limit)
			out.ModelRoutes, out.Total, out.HasMore, out.NextOffset = page, total, hasMore, nextOffset
			if input.IncludeModelInfo {
				info := map[string]ModelReference{}
				for _, r := range page {
					id := r.UpstreamModel
					if id == "" {
						id = r.CallPoint
					}
					if ref, ok := dir.ModelInfo[id]; ok {
						info[id] = ref
					}
				}
				out.ModelInfo = info
			} else {
				specs := map[string]CompactModelSpec{}
				for _, r := range page {
					id := r.UpstreamModel
					if id == "" {
						id = r.CallPoint
					}
					if ref, ok := dir.ModelInfo[id]; ok {
						spec := CompactModelSpec{
							ContextLength: ref.ContextLength, MaxCompletionTokens: ref.MaxCompletionTokens,
							InputModalities: ref.InputModalities, OutputModalities: ref.OutputModalities,
						}
						if ref.Reasoning != nil {
							spec.ReasoningEfforts = ref.Reasoning.SupportedEfforts
						}
						specs[id] = spec
					}
				}
				out.ModelSpecs = specs
			}
			return trimInventoryPayload(out, offset), nil

		case "balances":
			if s.ReadProviderBalances == nil {
				out.Balances = []ProviderBalanceSummary{}
				return out, nil
			}
			items, err := s.ReadProviderBalances(ctx)
			if err != nil {
				return out, err
			}
			filtered := make([]ProviderBalanceSummary, 0, len(items))
			for _, item := range items {
				if input.ID != "" && item.ProviderID != input.ID {
					continue
				}
				if fam != "" && strings.ToLower(item.Family) != fam {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(item.ProviderID+" "+item.ProviderName+" "+item.Family), q) {
					continue
				}
				filtered = append(filtered, item)
			}
			page, total, hasMore, nextOffset := paginateSlice(filtered, offset, limit)
			out.Balances, out.Total, out.HasMore, out.NextOffset = page, total, hasMore, nextOffset
			return out, nil

		case "icons":
			icons, err := s.Repo.ListCustomIcons(ctx)
			if err != nil {
				return out, err
			}
			page, total, hasMore, nextOffset := paginateSlice(icons, offset, limit)
			out.Icons, out.Total, out.HasMore, out.NextOffset = page, total, hasMore, nextOffset
			return out, nil

		default:
			return out, invalidParameters{"resource must be providers, oauth_credentials, oauth_policies, client_keys, models, balances, or icons"}
		}
	})
}

func trimInventoryPayload(out InventoryOutput, offset int) InventoryOutput {
	if offset < 0 {
		offset = 0
	}
	for {
		raw, _ := json.Marshal(out)
		if len(raw) <= maxCompactResultBytes {
			return out
		}
		switch {
		case len(out.Providers) > 1:
			out.Providers = out.Providers[:len(out.Providers)/2]
			out.HasMore = true
			out.NextOffset = offset + len(out.Providers)
		case len(out.Credentials) > 1:
			out.Credentials = out.Credentials[:len(out.Credentials)/2]
			out.HasMore = true
			out.NextOffset = offset + len(out.Credentials)
		case len(out.ModelRoutes) > 1:
			out.ModelRoutes = out.ModelRoutes[:len(out.ModelRoutes)/2]
			out.HasMore = true
			out.NextOffset = offset + len(out.ModelRoutes)
		default:
			return out
		}
	}
}

// ── 5. routing_inspect ───────────────────────────────────────────────────────

type RoutingInspectInput struct {
	View   string `json:"view,omitempty" jsonschema:"board (default), audit, live, models"`
	Family string `json:"family,omitempty"`
	Model  string `json:"model,omitempty" jsonschema:"For view=models: filter call_point or upstream_model"`
	Status string `json:"status,omitempty" jsonschema:"all (default), enabled, disabled, unavailable"`
	Limit  int    `json:"limit,omitempty" jsonschema:"1-100 (default 40)"`
	Offset int    `json:"offset,omitempty"`
}

type RoutingAuditFinding struct {
	Severity     string `json:"severity"`
	Code         string `json:"code"`
	Target       string `json:"target"`
	Summary      string `json:"summary"`
	SuggestedFix string `json:"suggested_fix,omitempty"`
}

type RoutingInspectOutput struct {
	View           string                     `json:"view"`
	Revision       string                     `json:"revision,omitempty"`
	Settings       management.RoutingSettings `json:"settings"`
	Members        []RoutingMember            `json:"members,omitempty"`
	Findings       []RoutingAuditFinding      `json:"findings,omitempty"`
	Cooldowns      []LiveCooldown             `json:"cooldowns,omitempty"`
	RecentAttempts []RequestItem              `json:"recent_attempts,omitempty"`
	ModelRoutes    []ModelSquareRoute         `json:"model_routes,omitempty"`
	Total          int                        `json:"total"`
	HasMore        bool                       `json:"has_more"`
	NextOffset     int                        `json:"next_offset,omitempty"`
	Partial        []string                   `json:"partial,omitempty"`
}

// AuditRoutingBoard runs deterministic server-side diagnostics over the routing board and live cooldowns.
func AuditRoutingBoard(board RoutingBoard, cooldowns []LiveCooldown) []RoutingAuditFinding {
	findings := make([]RoutingAuditFinding, 0)
	if len(board.Members) == 0 {
		return findings
	}
	maxPriority := board.Members[0].Priority
	enabledCount := 0
	hasNonDefaultWeight := false
	for _, m := range board.Members {
		if m.Priority > maxPriority {
			maxPriority = m.Priority
		}
		if !m.IsDisabled && !m.IsUnavailable {
			enabledCount++
		}
		for _, w := range m.Weights {
			if w.Weight != nil && *w.Weight != 1 {
				hasNonDefaultWeight = true
			}
			if w.Weight != nil && *w.Weight == 0 && !m.IsDisabled && board.Settings.Strategy == "weighted-round-robin" {
				findings = append(findings, RoutingAuditFinding{
					Severity:     "warning",
					Code:         "zero_weight_member",
					Target:       m.Key,
					Summary:      m.Name + " has weight 0 under weighted-round-robin and will receive minimal or no traffic",
					SuggestedFix: "Set weight >= 1 or disable the member explicitly",
				})
			}
		}
		if m.IsRuntimeOnly {
			findings = append(findings, RoutingAuditFinding{
				Severity: "info",
				Code:     "runtime_only_member",
				Target:   m.Key,
				Summary:  m.Name + " is runtime-only; priority/weight edits cannot be persisted to file",
			})
		}
	}
	if enabledCount == 0 {
		findings = append(findings, RoutingAuditFinding{
			Severity:     "error",
			Code:         "no_available_members",
			Target:       "routing",
			Summary:      "All routing board members are disabled or unavailable",
			SuggestedFix: "Enable or recover at least one provider or OAuth credential",
		})
	}
	if hasNonDefaultWeight && board.Settings.Strategy != "weighted-round-robin" {
		findings = append(findings, RoutingAuditFinding{
			Severity:     "warning",
			Code:         "weights_ignored_under_strategy",
			Target:       "settings",
			Summary:      "Custom weights are configured, but routing strategy is " + board.Settings.Strategy + " (weights apply only under weighted-round-robin)",
			SuggestedFix: "Switch strategy to weighted-round-robin or clear unused custom weights",
		})
	}
	topHealthy := 0
	for _, m := range board.Members {
		if m.Priority == maxPriority {
			if m.IsDisabled || m.IsUnavailable {
				findings = append(findings, RoutingAuditFinding{
					Severity:     "warning",
					Code:         "top_tier_unhealthy",
					Target:       m.Key,
					Summary:      m.Name + " sits in the highest priority tier but is disabled or unavailable",
					SuggestedFix: "Lower its priority, re-enable it, or verify credentials",
				})
			} else {
				topHealthy++
			}
		}
	}
	if topHealthy > 0 {
		for _, m := range board.Members {
			if m.Priority < maxPriority && !m.IsDisabled && !m.IsUnavailable {
				findings = append(findings, RoutingAuditFinding{
					Severity: "info",
					Code:     "shadowed_tier",
					Target:   m.Key,
					Summary:  m.Name + " is in a lower priority tier and only serves as failover while top-tier credentials are healthy",
				})
			}
		}
	}
	for _, cd := range cooldowns {
		findings = append(findings, RoutingAuditFinding{
			Severity:     "warning",
			Code:         "active_cooldown",
			Target:       cd.AuthIndex,
			Summary:      cd.Provider + " credential " + cd.AuthIndex + " is currently in cooldown",
			SuggestedFix: "Wait for cooldown expiry or clear cooldown after confirming upstream health",
		})
	}
	if len(findings) > 50 {
		findings = findings[:50]
	}
	return findings
}

func (s *Service) registerRoutingCapabilities(registry *capability.Registry) error {
	if err := read(registry, "routing_inspect", "Inspect CPA routing board (priorities, weights, strategy, revision), run an automated routing misconfiguration audit, inspect live 1-minute routing attempts & active cooldowns, or trace per-model routes.", func(ctx context.Context, input RoutingInspectInput) (RoutingInspectOutput, error) {
		view := strings.ToLower(strings.TrimSpace(input.View))
		if view == "" {
			view = "board"
		}
		limit, offset := clampPage(input.Limit, input.Offset, 40, 100)
		switch view {
		case "live":
			out := RoutingInspectOutput{View: "live"}
			if s.ReadLiveRouting != nil {
				live, err := s.ReadLiveRouting(ctx)
				if err != nil {
					return out, err
				}
				out.Cooldowns = live.Cooldowns
				page, total, hasMore, nextOffset := paginateSlice(live.RecentAttempts, offset, limit)
				out.RecentAttempts, out.Total, out.HasMore, out.NextOffset = page, total, hasMore, nextOffset
			}
			return out, nil
		case "models":
			dir, err := s.ListModelSquare(ctx, ModelSquareQuery{})
			if err != nil {
				return RoutingInspectOutput{}, err
			}
			needle := strings.ToLower(strings.TrimSpace(input.Model))
			routes := make([]ModelSquareRoute, 0, len(dir.Routes))
			for _, r := range dir.Routes {
				if needle != "" && !strings.Contains(strings.ToLower(r.CallPoint+" "+r.UpstreamModel), needle) {
					continue
				}
				routes = append(routes, r)
			}
			page, total, hasMore, nextOffset := paginateSlice(routes, offset, limit)
			return RoutingInspectOutput{View: "models", ModelRoutes: page, Total: total, HasMore: hasMore, NextOffset: nextOffset, Partial: dir.Partial}, nil
		case "board", "audit":
			if s.ReadRouting == nil {
				return RoutingInspectOutput{}, errors.New("capability_unavailable")
			}
			board, err := s.ReadRouting(ctx)
			if err != nil {
				return RoutingInspectOutput{}, err
			}
			out := RoutingInspectOutput{View: view, Revision: board.Revision, Settings: board.Settings, Partial: board.Partial}
			if view == "audit" {
				var cooldowns []LiveCooldown
				if s.ReadLiveRouting != nil {
					if live, err := s.ReadLiveRouting(ctx); err == nil {
						cooldowns = live.Cooldowns
					}
				}
				out.Cooldowns = cooldowns
				out.Findings = AuditRoutingBoard(board, cooldowns)
				out.Total = len(out.Findings)
				return out, nil
			}
			fam := strings.ToLower(strings.TrimSpace(input.Family))
			st := strings.ToLower(strings.TrimSpace(input.Status))
			filtered := make([]RoutingMember, 0, len(board.Members))
			for _, m := range board.Members {
				if fam != "" && strings.ToLower(m.Family) != fam {
					continue
				}
				if st == "enabled" && m.IsDisabled || st == "disabled" && !m.IsDisabled || st == "unavailable" && !m.IsUnavailable {
					continue
				}
				filtered = append(filtered, m)
			}
			page, total, hasMore, nextOffset := paginateSlice(filtered, offset, limit)
			out.Members, out.Total, out.HasMore, out.NextOffset = page, total, hasMore, nextOffset
			for len(out.Members) > 1 {
				raw, _ := json.Marshal(out)
				if len(raw) <= maxCompactResultBytes {
					break
				}
				out.Members = out.Members[:len(out.Members)/2]
				out.HasMore = true
				out.NextOffset = offset + len(out.Members)
			}
			return out, nil
		default:
			return RoutingInspectOutput{}, invalidParameters{"view must be board, audit, live, or models"}
		}
	}); err != nil {
		return err
	}
	return s.registerRoutingMutate(registry)
}

// ── 6. pricing_inspect ───────────────────────────────────────────────────────

type PricingInspectInput struct {
	Mode   string      `json:"mode,omitempty" jsonschema:"overview (default), list, model, catalog_search, quote"`
	Model  string      `json:"model,omitempty"`
	Query  string      `json:"query,omitempty"`
	Offset int         `json:"offset,omitempty"`
	Quote  *QuoteInput `json:"quote,omitempty" jsonschema:"Required for mode=quote"`
}

type PricingInspectOutput struct {
	Mode     string             `json:"mode"`
	Overview *PricingOverview   `json:"overview,omitempty"`
	Page     *PricePage         `json:"page,omitempty"`
	Detail   *PriceDetail       `json:"detail,omitempty"`
	Catalog  *CatalogSearchPage `json:"catalog,omitempty"`
	Quote    *QuoteResult       `json:"quote,omitempty"`
}

func (s *Service) registerPricingCapabilities(registry *capability.Registry) error {
	if err := read(registry, "pricing_inspect", "Inspect OMC pricing: overview (sync status, coverage, busiest unpriced models), list (configured model prices & channel multipliers), model (single model price + 30d traffic + OpenRouter matches), catalog_search, or quote (dry-run cost calculation).", func(ctx context.Context, input PricingInspectInput) (PricingInspectOutput, error) {
		mode := strings.ToLower(strings.TrimSpace(input.Mode))
		if mode == "" {
			switch {
			case input.Quote != nil:
				mode = "quote"
			case input.Model != "":
				mode = "model"
			case input.Query != "":
				mode = "catalog_search"
			default:
				mode = "overview"
			}
		}
		switch mode {
		case "overview":
			res, err := s.OverviewPricing(ctx, OffsetInput{Offset: input.Offset})
			if err != nil {
				return PricingInspectOutput{}, err
			}
			return PricingInspectOutput{Mode: mode, Overview: &res}, nil
		case "list":
			res, err := s.ListPrices(ctx, PriceQuery{Model: input.Model, Offset: input.Offset})
			if err != nil {
				return PricingInspectOutput{}, err
			}
			return PricingInspectOutput{Mode: mode, Page: &res}, nil
		case "model":
			res, err := s.GetPrice(ctx, PriceModelInput{Model: input.Model})
			if err != nil {
				return PricingInspectOutput{}, err
			}
			return PricingInspectOutput{Mode: mode, Detail: &res}, nil
		case "catalog_search":
			res, err := s.SearchPricingCatalog(ctx, CatalogSearchInput{Query: input.Query, Offset: input.Offset})
			if err != nil {
				return PricingInspectOutput{}, err
			}
			return PricingInspectOutput{Mode: mode, Catalog: &res}, nil
		case "quote":
			if input.Quote == nil {
				return PricingInspectOutput{}, invalidParameters{"quote object is required in quote mode"}
			}
			res, err := s.QuotePrice(ctx, *input.Quote)
			if err != nil {
				return PricingInspectOutput{}, err
			}
			return PricingInspectOutput{Mode: mode, Quote: &res}, nil
		default:
			return PricingInspectOutput{}, invalidParameters{"mode must be overview, list, model, catalog_search, or quote"}
		}
	}); err != nil {
		return err
	}
	return s.registerPricingMutate(registry)
}

// ── Shared pagination & set helpers ──────────────────────────────────────────

func clampPage(limit, offset, defLimit, maxLimit int) (int, int) {
	if limit <= 0 {
		limit = defLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func paginateSlice[T any](items []T, offset, limit int) (page []T, total int, hasMore bool, nextOffset int) {
	total = len(items)
	if offset >= total {
		return []T{}, total, false, 0
	}
	end := min(offset+limit, total)
	hasMore = end < total
	if hasMore {
		nextOffset = end
	}
	return items[offset:end], total, hasMore, nextOffset
}

func toLowerSet(values []string) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]bool, len(values))
	for _, v := range values {
		if trimmed := strings.ToLower(strings.TrimSpace(v)); trimmed != "" {
			out[trimmed] = true
		}
	}
	return out
}

func toExactSet(values []string) map[string]bool {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]bool, len(values))
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out[trimmed] = true
		}
	}
	return out
}

// Keep unused import check satisfied when pricing.ModelPrice is referenced via PriceDetail.
var _ pricing.ModelPrice
