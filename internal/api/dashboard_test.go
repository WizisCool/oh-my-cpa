package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

// getDashboardJSON fetches the full dashboard body; the tail tests compare
// against it, so a wrong shape fails here rather than at every assertion.
func getDashboardJSON(t *testing.T, client *http.Client, url string) dashboardResponse {
	t.Helper()
	response, payload := getJSON(t, client, url)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("dashboard status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func TestDashboardRejectsInvalidWindows(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startDashboardTestServer(t, nil)
	base := baseURL + "/omc/api/v1/management/dashboard"

	cases := map[string]string{
		"unknown preset":   base + "?preset=5minutes",
		"non numeric from": base + "?from=abc&to=1",
		"reversed range":   base + "?from=2000000000000&to=1000000000000",
		"oversized range":  base + "?from=1&to=9000000000000",
	}
	for name, url := range cases {
		response, payload := getJSON(t, client, url)
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body %s", name, response.StatusCode, payload)
		}
	}
}

func TestDashboardDefaultsTo24hAndReportsZeroState(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startDashboardTestServer(t, nil)
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Window.Preset != "24h" || body.Window.Minutes != 1440 {
		t.Fatalf("default window wrong: %+v", body.Window)
	}
	if body.Requests.Total != 0 || body.Requests.Series == nil {
		t.Fatalf("empty state must still be a valid shape: %+v", body.Requests)
	}
	// A zero-request window must not invent a 0% success rate.
	if body.Requests.SuccessRate != nil {
		t.Fatalf("success rate should be null with no traffic, got %v", *body.Requests.SuccessRate)
	}
	if body.Metrics.RPM != nil || body.Metrics.TPM != nil {
		t.Fatal("rate metrics must be null without traffic")
	}
	if body.Metrics.CostSource != "placeholder" || body.Metrics.Cost != 0 {
		t.Fatalf("cost must be an explicit placeholder: %+v", body.Metrics)
	}
}

func TestDashboardAggregatesStoredRequestsAndTokens(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	base := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Minute)
	seedEvents(t, repo, base, []repository.UsageDecoded{
		{Event: eventFor("ok1", base, usage.TokenStats{InputTokens: 100, OutputTokens: 40, CacheReadTokens: 80, TotalTokens: 140}, false)},
		{Event: eventFor("ok2", base.Add(time.Minute), usage.TokenStats{InputTokens: 60, OutputTokens: 20, TotalTokens: 80}, false)},
		{Event: eventFor("bad", base.Add(2*time.Minute), usage.TokenStats{TotalTokens: 0}, true)},
	})

	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=1h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Requests.Total != 3 || body.Requests.Success != 2 || body.Requests.Failed != 1 {
		t.Fatalf("request split wrong: %+v", body.Requests)
	}
	if body.Requests.SuccessRate == nil || *body.Requests.SuccessRate != 66.67 {
		t.Fatalf("success rate wrong: %+v", body.Requests.SuccessRate)
	}
	if body.Tokens.Total != 220 || body.Tokens.Input != 160 || body.Tokens.Output != 60 {
		t.Fatalf("token totals wrong: %+v", body.Tokens)
	}
	if body.Metrics.CacheRate == nil || *body.Metrics.CacheRate == 0 {
		t.Fatalf("cache rate missing: %+v", body.Metrics)
	}
	if body.Metrics.RPM == nil || *body.Metrics.RPM <= 0 {
		t.Fatalf("rpm missing: %+v", body.Metrics)
	}
	if body.Metrics.AvgLatencyMS == nil || *body.Metrics.AvgLatencyMS != 250 {
		t.Fatalf("avg latency wrong: %+v", body.Metrics.AvgLatencyMS)
	}
	if len(body.Requests.Series) == 0 {
		t.Fatal("sparkline series must be populated")
	}
	if body.Coverage.FromDetails != 3 {
		t.Fatalf("with no rollup everything is detail-sourced: %+v", body.Coverage)
	}
	// Bucket width must stay near the target resolution, not one point per row.
	if body.Window.BucketMS < int64(time.Minute/time.Millisecond) {
		t.Fatalf("bucket width too fine: %d", body.Window.BucketMS)
	}
}

func TestDashboardFiltersByClientAPIKey(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	base := time.Now().UTC().Add(-20 * time.Minute).Truncate(time.Minute)

	ev1 := eventFor("ev1", base, usage.TokenStats{InputTokens: 50, OutputTokens: 50, TotalTokens: 100}, false)
	ev1.APIGroupKey = "key-alpha"

	ev2 := eventFor("ev2", base.Add(time.Minute), usage.TokenStats{InputTokens: 30, OutputTokens: 30, TotalTokens: 60}, false)
	ev2.APIGroupKey = "key-beta"

	seedEvents(t, repo, base, []repository.UsageDecoded{
		{Event: ev1},
		{Event: ev2},
	})

	// 1. Without api_key: all 2 requests
	all := getDashboardJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=1h")
	if all.Requests.Total != 2 || all.Tokens.Total != 160 {
		t.Fatalf("expected all 2 requests, got requests=%d tokens=%d", all.Requests.Total, all.Tokens.Total)
	}

	// 2. With api_key=key-alpha: 1 request
	alpha := getDashboardJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=1h&api_key=key-alpha")
	if alpha.Requests.Total != 1 || alpha.Tokens.Total != 100 {
		t.Fatalf("expected 1 request for key-alpha, got requests=%d tokens=%d", alpha.Requests.Total, alpha.Tokens.Total)
	}

	// 3. With api_key=key-beta: 1 request
	beta := getDashboardJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=1h&api_key=key-beta")
	if beta.Requests.Total != 1 || beta.Tokens.Total != 60 {
		t.Fatalf("expected 1 request for key-beta, got requests=%d tokens=%d", beta.Requests.Total, beta.Tokens.Total)
	}

	// 4. With nonexistent api_key: 0 requests
	none := getDashboardJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=1h&api_key=nonexistent")
	if none.Requests.Total != 0 {
		t.Fatalf("expected 0 requests for nonexistent key, got requests=%d", none.Requests.Total)
	}
}

func TestDashboardUsesRollupOnceAggregated(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Hour)
	seedEvents(t, repo, base, []repository.UsageDecoded{
		{Event: eventFor("a", base.Add(time.Minute), usage.TokenStats{TotalTokens: 10}, false)},
		{Event: eventFor("b", base.Add(2*time.Minute), usage.TokenStats{TotalTokens: 20}, false)},
	})
	if _, err := repo.AggregateUsageFacts(context.Background(), 100); err != nil {
		t.Fatal(err)
	}

	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=6h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Requests.Total != 2 {
		t.Fatalf("rollup path lost rows: %+v", body.Requests)
	}
	if body.Coverage.FromRollup+body.Coverage.FromDetails != body.Requests.Total {
		t.Fatalf("coverage must partition the total: %+v", body.Coverage)
	}
	// The facts serve a window only where they can be sliced honestly. This
	// preset's grid is finer than the quarter-hour grain, so the answer must come
	// from request records: a fact row cannot be split across ten-minute buckets,
	// and re-aligning it would collapse the quarter hour onto its first bucket (see
	// TestUsageAnalyticsFinerBucketThanRollupKeepsDistribution).
	if body.Window.BucketMS < repository.QuarterHourBucketMS && body.Coverage.FromRollup != 0 {
		t.Fatalf("a finer-than-grain grid must not be served from the facts: %+v", body.Coverage)
	}
}

// TestDashboardUsesRollupForCoarseGrids is the other half of the rule above: the
// facts carry the long presets, which is the reason they exist. A daily grid is
// coarser than the fact grain, so slicing it is honest and the answer must not
// fall back to scanning every request record.
func TestDashboardUsesRollupForCoarseGrids(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	// Well inside the 30d window: a base exactly at the boundary would fall
	// before `from` and be invisible to the query.
	base := time.Now().UTC().Add(-20 * 24 * time.Hour).Truncate(time.Hour)
	seedEvents(t, repo, base, []repository.UsageDecoded{
		{Event: eventFor("coarse-a", base.Add(time.Minute), usage.TokenStats{TotalTokens: 10}, false)},
		{Event: eventFor("coarse-b", base.Add(2*time.Minute), usage.TokenStats{TotalTokens: 20}, false)},
	})
	if _, err := repo.AggregateUsageFacts(context.Background(), 100); err != nil {
		t.Fatal(err)
	}
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=30d")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Requests.Total != 2 {
		t.Fatalf("coarse window lost rows: %+v", body.Requests)
	}
	if body.Window.BucketMS < repository.HourBucketMS {
		t.Fatalf("expected a coarse grid for the 30d preset, got %d", body.Window.BucketMS)
	}
	if body.Coverage.FromRollup == 0 {
		t.Fatalf("a coarse grid must still be served from the facts: %+v", body.Coverage)
	}
}

// The all-time window is the reason the facts are permanent: it starts at the
// first usage ever recorded and still reads it after retention has deleted the
// request records, on every panel that draws a window.
func TestDashboardAllTimeWindowOutlivesRequestRecords(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	ctx := context.Background()
	old := time.Now().UTC().Add(-500 * 24 * time.Hour).Truncate(24 * time.Hour).Add(3 * time.Hour)
	recent := time.Now().UTC().Add(-2 * time.Hour)
	oldEvent := eventFor("ancient", old, usage.TokenStats{TotalTokens: 40}, false)
	oldEvent.Model, oldEvent.Provider = "old-model", "codex"
	recentEvent := eventFor("fresh", recent, usage.TokenStats{TotalTokens: 2}, true)
	recentEvent.Model, recentEvent.Provider = "new-model", "claude"
	seedEvents(t, repo, old, []repository.UsageDecoded{{Event: oldEvent}, {Event: recentEvent}})
	if _, err := repo.AggregateUsageFacts(ctx, 100); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now().UTC().Add(-400 * 24 * time.Hour).Truncate(24 * time.Hour).UnixMilli()
	for pass := 0; pass < 2; pass++ {
		if _, err := repo.RunLifecycle(ctx, map[string]int64{repository.LifecycleUsageDetail: cutoff}, 10); err != nil {
			t.Fatal(err)
		}
	}
	var records int
	if err := repo.SQL().QueryRow(`SELECT COUNT(1) FROM usage_events`).Scan(&records); err != nil || records != 1 {
		t.Fatalf("retention left %d request records, want only the recent one: %v", records, err)
	}

	body := getDashboardJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=all")
	if body.Window.Preset != "all" || body.Requests.Total != 2 || body.Tokens.Total != 42 || body.Requests.Failed != 1 {
		t.Fatalf("all-time window = %+v requests %+v tokens %d, want both requests", body.Window, body.Requests, body.Tokens.Total)
	}
	if body.Window.FromMS > old.UnixMilli() || len(body.Requests.Series) > 2*dashboardTargetBuckets {
		t.Fatalf("all-time window starts at %d with %d points; it must reach %d on a readable grid", body.Window.FromMS, len(body.Requests.Series), old.UnixMilli())
	}
	var seriesRequests int64
	for _, point := range body.Requests.Series {
		seriesRequests += point.Requests
	}
	if seriesRequests != 2 {
		t.Fatalf("all-time series holds %d requests, want 2", seriesRequests)
	}

	for _, panel := range []string{"dashboard/tail", "dashboard/models", "dashboard/providers"} {
		response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/"+panel+"?preset=all")
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s?preset=all status = %d body %s", panel, response.StatusCode, payload)
		}
		switch panel {
		case "dashboard/models":
			if !strings.Contains(string(payload), "old-model") {
				t.Fatalf("%s lost the usage whose request record was deleted: %s", panel, payload)
			}
		case "dashboard/providers":
			// Both records may share a credential, so the count is the assertion,
			// not a provider name the recent record also carries.
			var traffic struct {
				Providers   []struct{ Total int64 } `json:"providers"`
				Credentials []struct{ Total int64 } `json:"credentials"`
			}
			if err := json.Unmarshal(payload, &traffic); err != nil {
				t.Fatal(err)
			}
			var total int64
			for _, row := range traffic.Providers {
				total += row.Total
			}
			for _, row := range traffic.Credentials {
				total += row.Total
			}
			if total != 2 {
				t.Fatalf("%s counts %d requests, want both: %s", panel, total, payload)
			}
		}
	}

	// The request list reads request records, which do not reach that far, so it
	// does not offer the window at all rather than answering it with a fragment.
	response, _ := getJSON(t, client, baseURL+"/omc/api/v1/usage/events?preset=all")
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("request list accepted preset=all with status %d", response.StatusCode)
	}
}

func TestDashboardCustomRangeAccepted(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	base := now.Add(-3 * time.Hour)
	seedEvents(t, repo, base, []repository.UsageDecoded{
		{Event: eventFor("old", base, usage.TokenStats{TotalTokens: 5}, false)},
		{Event: eventFor("recent", now.Add(-time.Hour), usage.TokenStats{TotalTokens: 7}, false)},
	})
	from := now.Add(-2 * time.Hour).UnixMilli()
	response, payload := getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/management/dashboard?from=%d&to=%d", baseURL, from, now.UnixMilli()))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Window.Preset != "custom" {
		t.Fatalf("preset = %q", body.Window.Preset)
	}
	// The older record must fall outside the custom window.
	if body.Requests.Total != 1 {
		t.Fatalf("custom window should include only the recent event: %+v", body.Requests)
	}
}

func TestCacheRateNeverDoubleCountsOverlappingFields(t *testing.T) {
	t.Parallel()
	// CPA reports cached_tokens and cache_read_tokens for the same event; they
	// overlap. Summing them produced a 175% "cache rate" in the field.
	totals := repository.UsageTotals{
		InputTokens: 388_380, OutputTokens: 40_000, TotalTokens: 428_380,
		CacheReadTokens: 343_300, CachedTokens: 343_300,
	}
	numerator, denominator := cacheRateParts(totals)
	if numerator != 343_300 {
		t.Fatalf("overlapping cache fields were summed: numerator %d", numerator)
	}
	if denominator != 388_380 {
		t.Fatalf("denominator must be prompt tokens, got %d", denominator)
	}
	rate := float64(numerator) / float64(denominator) * 100
	if rate > 100 {
		t.Fatalf("cache rate exceeded 100%%: %.2f", rate)
	}
}

func TestCacheRateEdgeCases(t *testing.T) {
	t.Parallel()
	// Older CPA payloads carry only cached_tokens.
	numerator, denominator := cacheRateParts(repository.UsageTotals{
		InputTokens: 1000, TotalTokens: 1200, CachedTokens: 250,
	})
	if numerator != 250 || denominator != 1000 {
		t.Fatalf("cached_tokens fallback wrong: %d/%d", numerator, denominator)
	}
	// Anthropic-style payload: input_tokens excludes the cached prefix, so
	// cache_read legitimately exceeds input. The prompt side must widen to keep
	// the ratio bounded instead of reporting 150%.
	numerator, denominator = cacheRateParts(repository.UsageTotals{
		InputTokens: 1000, OutputTokens: 200, TotalTokens: 1200, CacheReadTokens: 9000,
	})
	if numerator != 9000 || denominator != 10000 {
		t.Fatalf("claude-style denominator wrong: %d/%d", numerator, denominator)
	}
	if float64(numerator)/float64(denominator) > 1 {
		t.Fatal("claude-style payload still yields an impossible rate")
	}
	// Cache writes are deliberately NOT added to the denominator: the persisted
	// row carries no canonical per-event breakdown, so the accounting convention
	// that produced its raw counts cannot be proven. See cacheRateParts.
	numerator, denominator = cacheRateParts(repository.UsageTotals{
		InputTokens: 200, OutputTokens: 300, TotalTokens: 2000,
		CacheReadTokens: 1000, CacheCreationTokens: 500,
	})
	if numerator != 1000 || denominator != 1200 {
		t.Fatalf("cache-write denominator changed: %d/%d", numerator, denominator)
	}
	// Nothing prompt-side at all: unusable denominator, so the UI shows a dash.
	numerator, denominator = cacheRateParts(repository.UsageTotals{OutputTokens: 90, TotalTokens: 90})
	if denominator != 0 || numerator != 0 {
		t.Fatalf("output-only payload must be unusable: %d/%d", numerator, denominator)
	}
}

func TestDashboardCacheRateIsBounded(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: usage.Event{
			InstanceID: "default", EventKey: "cache-heavy", RequestID: "cache-heavy", APIGroupKey: "sk-demo",
			Model: "claude-sonnet-4-5", AuthIndex: "auth-1", TimestampMS: now.Add(-time.Minute).UnixMilli(),
			// Claude-style payload where cached and cache_read overlap.
			InputTokens: 1000, OutputTokens: 200, TotalTokens: 1200,
			CacheReadTokens: 900, CachedTokens: 900, Generate: true,
		}},
	})
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=24h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Metrics.CacheRate == nil {
		t.Fatal("cache rate should be reported when prompt tokens exist")
	}
	if *body.Metrics.CacheRate > 100 {
		t.Fatalf("dashboard reported an impossible cache rate of %.2f%%", *body.Metrics.CacheRate)
	}
	if *body.Metrics.CacheRate != 90 {
		t.Fatalf("expected 900/1000 = 90%%, got %.2f", *body.Metrics.CacheRate)
	}
}

func TestDashboardCacheRateNeverReachesOneHundred(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	// A payload whose cache read equals the whole prompt: physically impossible
	// (the turn being asked for is never in the cache), so the aggregate must
	// hold the reading below 100% rather than paint a perfect hit rate.
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: usage.Event{
			InstanceID: "default", EventKey: "cache-full", RequestID: "cache-full", APIGroupKey: "sk-demo",
			Model: "gpt-5.4", AuthIndex: "auth-1", TimestampMS: now.Add(-time.Minute).UnixMilli(),
			InputTokens: 1000, OutputTokens: 200, TotalTokens: 1200,
			CacheReadTokens: 1000, CachedTokens: 1000, Generate: true,
		}},
	})
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=24h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Metrics.CacheRate == nil {
		t.Fatal("cache rate should be reported when prompt tokens exist")
	}
	if *body.Metrics.CacheRate >= 100 {
		t.Fatalf("cache rate reached an impossible reading: %.2f", *body.Metrics.CacheRate)
	}
	if *body.Metrics.CacheRate != 99.9 {
		t.Fatalf("expected the aggregate to stop at 99.9%%, got %.2f", *body.Metrics.CacheRate)
	}
}

// TestDashboardCacheRateStaysBoundedForMixedConventions pins the behaviour of a
// window that mixes providers: the rate stays bounded and below the presentation
// ceiling. The exact value is NOT asserted because the rollup carries no
// provider column, so a mixed window cannot be split by accounting convention;
// making the number exact needs a rollup schema change (see cacheRateParts).
func TestDashboardCacheRateStaysBoundedForMixedConventions(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	seedEvents(t, repo, now, []repository.UsageDecoded{
		// OpenAI-style: 800 of a 1000-token prompt was cached.
		{Event: usage.Event{
			InstanceID: "default", EventKey: "subset", RequestID: "subset", APIGroupKey: "sk-demo",
			Model: "gpt-5.4", AuthIndex: "auth-1", TimestampMS: now.Add(-2 * time.Minute).UnixMilli(),
			InputTokens: 1000, OutputTokens: 100, TotalTokens: 1100,
			CacheReadTokens: 800, CachedTokens: 800, Generate: true,
		}},
		// Anthropic-style: 200 new + 1000 read + 500 written.
		{Event: usage.Event{
			InstanceID: "default", EventKey: "independent", RequestID: "independent", APIGroupKey: "sk-demo",
			Model: "claude-sonnet-4-5", AuthIndex: "auth-2", TimestampMS: now.Add(-time.Minute).UnixMilli(),
			InputTokens: 200, OutputTokens: 300, TotalTokens: 2000,
			CacheReadTokens: 1000, CacheCreationTokens: 500, Generate: true,
		}},
	})
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=24h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Metrics.CacheRate == nil {
		t.Fatal("cache rate should be reported when prompt tokens exist")
	}
	if rate := *body.Metrics.CacheRate; rate < 0 || rate >= 100 {
		t.Fatalf("mixed window cache rate out of range: %.2f", rate)
	}
}

func TestDashboardSeriesIsZeroFilledAndStableAcrossRefresh(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	// Two records sitting in the same recent bucket: a GROUP BY would return a
	// single point and the sparkline would vanish.
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("sparse-1", now.Add(-time.Minute), usage.TokenStats{TotalTokens: 4}, false)},
		{Event: eventFor("sparse-2", now.Add(-2*time.Minute), usage.TokenStats{TotalTokens: 6}, false)},
	})

	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=24h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	// The grid must span the window regardless of how sparse the data is.
	if len(body.Requests.Series) < 2 {
		t.Fatalf("sparse data collapsed the series to %d points; sparkline would not render", len(body.Requests.Series))
	}
	if len(body.Requests.Series) != len(body.Tokens.Series) {
		t.Fatalf("request and token series disagree: %d vs %d", len(body.Requests.Series), len(body.Tokens.Series))
	}
	// Buckets must be evenly spaced, ordered, and inside the window.
	bucket := body.Window.BucketMS
	for index, point := range body.Requests.Series {
		if index > 0 {
			if point.TimeMS != body.Requests.Series[index-1].TimeMS+bucket {
				t.Fatalf("bucket %d is not evenly spaced: %d after %d", index, point.TimeMS, body.Requests.Series[index-1].TimeMS)
			}
		}
		if point.TimeMS < body.Window.FromMS || point.TimeMS > body.Window.ToMS {
			t.Fatalf("bucket %d outside the window", point.TimeMS)
		}
	}
	// Totals must survive the grid: nothing dropped, nothing double counted.
	var summed int64
	for _, point := range body.Requests.Series {
		summed += point.Requests
	}
	if summed != body.Requests.Total {
		t.Fatalf("series sums to %d but window total is %d", summed, body.Requests.Total)
	}
}

// The tail endpoint exists to be polled every few seconds, so the one property
// that matters is that it never disagrees with the full response about the
// numbers the KPI tiles print.
func TestDashboardTailMatchesFullWindowNumbers(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("tail-1", now.Add(-40*time.Minute), usage.TokenStats{InputTokens: 50, OutputTokens: 20, CacheReadTokens: 30, TotalTokens: 70}, false)},
		{Event: eventFor("tail-2", now.Add(-20*time.Minute), usage.TokenStats{TotalTokens: 30}, false)},
		{Event: eventFor("tail-3", now.Add(-3*time.Minute), usage.TokenStats{TotalTokens: 5}, true)},
	})
	// An absolute window keeps both calls on identical bounds; a relative
	// preset would slide between them.
	window := fmt.Sprintf("?from=%d&to=%d", now.Add(-time.Hour).UnixMilli(), now.UnixMilli())

	full := getDashboardJSON(t, client, baseURL+"/omc/api/v1/management/dashboard"+window)
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard/tail"+window)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("tail status = %d body %s", response.StatusCode, payload)
	}
	var tail dashboardTailResponse
	if err := json.Unmarshal(payload, &tail); err != nil {
		t.Fatal(err)
	}

	if tail.Window != full.Window {
		t.Fatalf("tail window %+v differs from full %+v", tail.Window, full.Window)
	}
	if tail.Requests.Total != full.Requests.Total || tail.Requests.Success != full.Requests.Success ||
		tail.Requests.Failed != full.Requests.Failed {
		t.Fatalf("tail request totals differ: %+v vs %+v", tail.Requests, full.Requests)
	}
	if tail.Tokens.Total != full.Tokens.Total || tail.Tokens.Input != full.Tokens.Input {
		t.Fatalf("tail token totals differ: %+v vs %+v", tail.Tokens, full.Tokens)
	}
	if tail.Metrics.RPM == nil || full.Metrics.RPM == nil || *tail.Metrics.RPM != *full.Metrics.RPM {
		t.Fatalf("tail rpm differs: %v vs %v", tail.Metrics.RPM, full.Metrics.RPM)
	}
	if tail.Metrics.AvgLatencyMS == nil || *tail.Metrics.AvgLatencyMS != *full.Metrics.AvgLatencyMS {
		t.Fatalf("tail latency differs: %v vs %v", tail.Metrics.AvgLatencyMS, full.Metrics.AvgLatencyMS)
	}

	// Only the series is trimmed, and it is trimmed from the same tail both
	// sides agree on.
	for name, pair := range map[string]struct {
		full, tail []dashboardSeriesPoint
	}{
		"requests": {full.Requests.Series, tail.Requests.Series},
		"tokens":   {full.Tokens.Series, tail.Tokens.Series},
	} {
		want := pair.full[max(0, len(pair.full)-dashboardTailBuckets):]
		if !reflect.DeepEqual(pair.tail, want) {
			t.Fatalf("%s tail %+v is not the last %d buckets of %+v", name, pair.tail, dashboardTailBuckets, want)
		}
	}

	if tail.Live.TailFromMS != tail.Requests.Series[0].TimeMS {
		t.Fatalf("tail_from_ms %d does not point at the first returned bucket %d",
			tail.Live.TailFromMS, tail.Requests.Series[0].TimeMS)
	}
	if tail.Live.SeriesStartMS != full.Requests.Series[0].TimeMS {
		t.Fatalf("series_start_ms %d does not match the full grid start %d",
			tail.Live.SeriesStartMS, full.Requests.Series[0].TimeMS)
	}
	if tail.Live.BucketMS != full.Window.BucketMS || tail.Live.AsOfMS != full.Window.ToMS {
		t.Fatalf("live pacing state wrong: %+v window %+v", tail.Live, full.Window)
	}
	// Coverage describes the collector, not the window. Shipping a zeroed block
	// here would let the UI paint "0 stored events" over a healthy pipeline.
	if strings.Contains(string(payload), "coverage") {
		t.Fatalf("tail response must omit coverage: %s", payload)
	}
}

// A window with no traffic still answers with a grid, because the client splices
// on bucket positions rather than on "did anything arrive".
func TestDashboardTailKeepsAnEmptyWindowRenderable(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startDashboardTestServer(t, nil)
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard/tail?preset=1h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var tail dashboardTailResponse
	if err := json.Unmarshal(payload, &tail); err != nil {
		t.Fatal(err)
	}
	if len(tail.Requests.Series) == 0 || tail.Requests.Series == nil || tail.Tokens.Series == nil {
		t.Fatalf("an empty tail must still carry a splicable grid: %s", payload)
	}
	for _, point := range tail.Requests.Series {
		if point.Requests != 0 || point.Failures != 0 || point.Tokens != 0 || point.CacheRate != nil {
			t.Fatalf("empty window invented traffic: %+v", point)
		}
	}
	if tail.Requests.SuccessRate != nil || tail.Metrics.RPM != nil {
		t.Fatal("rates must stay null without traffic")
	}
	if tail.Live.TailFromMS != tail.Requests.Series[0].TimeMS ||
		tail.Live.SeriesStartMS > tail.Live.TailFromMS || tail.Live.BucketMS != tail.Window.BucketMS {
		t.Fatalf("splice markers must describe the grid that was returned: %+v", tail.Live)
	}
}

func TestDashboardTailRejectsInvalidWindows(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startDashboardTestServer(t, nil)
	base := baseURL + "/omc/api/v1/management/dashboard/tail"
	for name, url := range map[string]string{
		"unknown preset":   base + "?preset=5minutes",
		"non numeric from": base + "?from=abc&to=1",
		"reversed range":   base + "?from=2000000000000&to=1000000000000",
	} {
		response, payload := getJSON(t, client, url)
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body %s", name, response.StatusCode, payload)
		}
	}
}

func TestFillDashboardBucketsFoldsEdgeBuckets(t *testing.T) {
	t.Parallel()
	const bucket = int64(60000)
	from := bucket*10 + 500 // unaligned start
	to := bucket * 14
	buckets := []repository.UsageBucket{
		{StartMS: bucket * 9, UsageMeasures: repository.UsageMeasures{UsageTotals: repository.UsageTotals{Requests: 3, TotalTokens: 30, CacheReadTokens: 7}}},
		{StartMS: bucket * 12, UsageMeasures: repository.UsageMeasures{UsageTotals: repository.UsageTotals{Requests: 5, TotalTokens: 50, CacheReadTokens: 11}}},
	}
	costs := []repository.UsageCostBucket{
		{StartMS: bucket * 9, CostNanos: 2_000_000_000},
		{StartMS: bucket * 12, CostNanos: 3_000_000_000},
	}
	points := fillDashboardBuckets(from, to, bucket, buckets, costs)
	if len(points) < 2 {
		t.Fatalf("expected a filled grid, got %d points", len(points))
	}
	var requests, tokens, cacheRead, costNanos int64
	for _, point := range points {
		requests += point.Requests
		tokens += point.Tokens
		cacheRead += point.CacheReadTokens
		costNanos += point.CostNanos
		if point.TimeMS%bucket != 0 {
			t.Fatalf("bucket start %d is not grid aligned", point.TimeMS)
		}
	}
	// The pre-window bucket must be folded into the first point rather than lost.
	if requests != 8 || tokens != 80 {
		t.Fatalf("edge buckets lost: requests=%d tokens=%d", requests, tokens)
	}
	// Cache and cost ride the same folding, so the tiles cannot disagree about
	// which bucket an edge event belongs to.
	if cacheRead != 18 {
		t.Fatalf("cache reads lost on fold: got %d, want 18", cacheRead)
	}
	if costNanos != 5_000_000_000 {
		t.Fatalf("cost lost on fold: got %d, want 5000000000", costNanos)
	}

	// A calendar day whose midnight sits a quarter past a grid line, read minutes after
	// midnight, reaches no grid line yet: its traffic still needs a point to plot.
	early := fillDashboardBuckets(bucket*20+bucket/4, bucket*20+bucket/2, bucket, buckets[1:], costs[1:])
	if len(early) != 1 || early[0].TimeMS != bucket*20+bucket/4 || early[0].Requests != 5 || early[0].CostNanos != 3_000_000_000 {
		t.Fatalf("a window before its first grid line lost its traffic: %+v", early)
	}
}

// TestDashboardSeriesCarriesPerBucketCacheAndCost pins the properties the four
// right-hand tiles depend on: each bucket must state its own cache reads, its
// own cache rate (computed via cacheRateParts, nil when there are no prompt
// tokens), and its own cost.
func TestDashboardSeriesCarriesPerBucketCacheAndCost(t *testing.T) {
	t.Parallel()
	const bucket = int64(60_000)
	from := bucket * 10
	to := bucket * 16
	buckets := []repository.UsageBucket{
		// OpenAI-style: 60 / 100 = 60%.
		{StartMS: bucket * 10, UsageMeasures: repository.UsageMeasures{UsageTotals: repository.UsageTotals{
			Requests: 4, InputTokens: 100, CacheReadTokens: 60, TotalTokens: 160,
		}}},
		// Anthropic-style: 900 / (100 + 900) = 90%.
		{StartMS: bucket * 11, UsageMeasures: repository.UsageMeasures{UsageTotals: repository.UsageTotals{
			Requests: 1, InputTokens: 100, CacheReadTokens: 900, TotalTokens: 200,
		}}},
		// Active bucket with prompt tokens and zero cache hits -> measured 0%, not nil.
		{StartMS: bucket * 12, UsageMeasures: repository.UsageMeasures{UsageTotals: repository.UsageTotals{
			Requests: 2, InputTokens: 200, OutputTokens: 50, CacheReadTokens: 0, TotalTokens: 250,
		}}},
		// Full cache hit -> capped at 99.9%.
		{StartMS: bucket * 13, UsageMeasures: repository.UsageMeasures{UsageTotals: repository.UsageTotals{
			Requests: 1, InputTokens: 100, CacheReadTokens: 100, TotalTokens: 120,
		}}},
		// Output-only bucket -> no prompt tokens, rate stays nil.
		{StartMS: bucket * 14, UsageMeasures: repository.UsageMeasures{UsageTotals: repository.UsageTotals{
			Requests: 1, InputTokens: 0, OutputTokens: 90, TotalTokens: 90,
		}}},
		// Edge bucket folded into bucket*16 (end of grid) with 100% cache hit over 100 tokens,
		// combined with an already-in-grid 0% bucket of 300 tokens -> 100 / 400 = 25% (not avg 50% by bucket).
		{StartMS: bucket * 16, UsageMeasures: repository.UsageMeasures{UsageTotals: repository.UsageTotals{
			Requests: 1, InputTokens: 300, CacheReadTokens: 0, TotalTokens: 300,
		}}},
		{StartMS: bucket * 17, UsageMeasures: repository.UsageMeasures{UsageTotals: repository.UsageTotals{
			Requests: 1, InputTokens: 100, CacheReadTokens: 100, TotalTokens: 100,
		}}},
	}
	costs := []repository.UsageCostBucket{{StartMS: bucket * 10, CostNanos: 1_500_000_000}}
	points := fillDashboardBuckets(from, to, bucket, buckets, costs)

	byTime := make(map[int64]dashboardSeriesPoint, len(points))
	for _, point := range points {
		byTime[point.TimeMS] = point
	}
	populated, ok := byTime[bucket*10]
	if !ok {
		t.Fatalf("expected a point at %d, got %d points", bucket*10, len(points))
	}
	if populated.CacheReadTokens != 60 {
		t.Fatalf("cache reads not carried per bucket: got %d, want 60", populated.CacheReadTokens)
	}
	if populated.CacheRate == nil || *populated.CacheRate != 60 {
		t.Fatalf("openai-style bucket cache rate = %v, want 60", populated.CacheRate)
	}
	if populated.CostNanos != 1_500_000_000 {
		t.Fatalf("cost not carried per bucket: got %d, want 1500000000", populated.CostNanos)
	}
	if b := byTime[bucket*11]; b.CacheRate == nil || *b.CacheRate != 90 {
		t.Fatalf("anthropic-style bucket cache rate = %v, want 90", b.CacheRate)
	}
	zeroHit := byTime[bucket*12]
	if zeroHit.CacheRate == nil || *zeroHit.CacheRate != 0 {
		t.Fatalf("zero-hit active bucket must report 0%% rather than nil: %v", zeroHit.CacheRate)
	}
	if raw, err := json.Marshal(zeroHit); err != nil || !strings.Contains(string(raw), `"cache_rate":0`) {
		t.Fatalf("zero-hit active bucket must serialize cache_rate:0 on wire, got %s (%v)", raw, err)
	}
	if b := byTime[bucket*13]; b.CacheRate == nil || *b.CacheRate != 99.9 {
		t.Fatalf("capped bucket cache rate = %v, want 99.9", b.CacheRate)
	}
	if b := byTime[bucket*14]; b.CacheRate != nil {
		t.Fatalf("output-only bucket must have nil cache_rate, got %v", *b.CacheRate)
	}
	// A bucket with no traffic or priced event must not borrow its neighbour's cost
	// or invent a 0% cache rate.
	empty := byTime[bucket*15]
	if empty.CostNanos != 0 || empty.CacheReadTokens != 0 || empty.CacheRate != nil {
		t.Fatalf("empty bucket fabricated data: cost=%d cacheRead=%d cacheRate=%v", empty.CostNanos, empty.CacheReadTokens, empty.CacheRate)
	}
	if raw, err := json.Marshal(empty); err != nil || strings.Contains(string(raw), `"cache_rate"`) {
		t.Fatalf("empty bucket must omit cache_rate on wire, got %s (%v)", raw, err)
	}
	if folded := byTime[bucket*16]; folded.CacheRate == nil || *folded.CacheRate != 25 {
		t.Fatalf("folded edge bucket must recompute rate from summed totals (100/400 = 25%%), got %v", folded.CacheRate)
	}
}

func TestDashboardEndpointSeriesIncludesPerBucketCacheRate(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC().Truncate(time.Minute)
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("high-cache", now.Add(-10*time.Minute), usage.TokenStats{
			InputTokens: 1000, OutputTokens: 100, CacheReadTokens: 900, TotalTokens: 1100,
		}, false)},
		{Event: eventFor("zero-cache", now.Add(-2*time.Minute), usage.TokenStats{
			InputTokens: 500, OutputTokens: 50, CacheReadTokens: 0, TotalTokens: 550,
		}, false)},
	})

	window := fmt.Sprintf("?from=%d&to=%d", now.Add(-20*time.Minute).UnixMilli(), now.UnixMilli())
	full := getDashboardJSON(t, client, baseURL+"/omc/api/v1/management/dashboard"+window)
	var rates []float64
	nilCount := 0
	for _, point := range full.Tokens.Series {
		if point.CacheRate == nil {
			nilCount++
		} else {
			rates = append(rates, *point.CacheRate)
		}
	}
	if nilCount == 0 {
		t.Fatal("expected idle buckets in tokens.series to leave cache_rate nil")
	}
	if len(rates) != 2 || rates[0] != 90 || rates[1] != 0 {
		t.Fatalf("tokens.series non-nil cache_rate values = %v, want [90 0]", rates)
	}

	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard/tail"+window)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("tail status = %d body %s", response.StatusCode, payload)
	}
	var tail dashboardTailResponse
	if err := json.Unmarshal(payload, &tail); err != nil {
		t.Fatal(err)
	}
	lastFull := full.Tokens.Series[len(full.Tokens.Series)-len(tail.Tokens.Series):]
	if !reflect.DeepEqual(tail.Tokens.Series, lastFull) {
		t.Fatalf("tail tokens.series %+v disagrees with full %+v", tail.Tokens.Series, lastFull)
	}
}

func TestDashboardBucketWidthStaysReadable(t *testing.T) {
	t.Parallel()
	// The contract is a bounded point count on a friendly step, not one exact
	// width per window.
	for _, span := range []time.Duration{
		time.Minute, 10 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour,
		7 * 24 * time.Hour, 30 * 24 * time.Hour, 90 * 24 * time.Hour,
	} {
		bucket := dashboardBucketWidth(span)
		if bucket <= 0 || span/bucket > dashboardTargetBuckets {
			t.Fatalf("%s -> %s keeps more than %d points", span, bucket, dashboardTargetBuckets)
		}
		// Every step must be a whole number of minutes to align with buckets.
		if bucket%time.Minute != 0 {
			t.Fatalf("%s -> %s is not minute aligned", span, bucket)
		}
	}
	if got := dashboardBucketWidth(time.Hour); got != 2*time.Minute {
		t.Fatalf("1h bucket = %s", got)
	}
	if got := dashboardBucketWidth(90 * 24 * time.Hour); got > 7*24*time.Hour {
		t.Fatalf("90d bucket too fine: %s", got)
	}
}

// A range with no end is open-ended: the end tracks the current time, so the
// newest bucket keeps appearing without the user touching anything.
func TestDashboardOpenEndedWindowTracksNow(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("open-1", now.Add(-30*time.Minute), usage.TokenStats{TotalTokens: 12}, false)},
	})
	base := baseURL + "/omc/api/v1/management/dashboard"

	response, payload := getJSON(t, client, base+"?from="+strconv.FormatInt(now.Add(-90*time.Minute).UnixMilli(), 10))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if !body.Window.OpenEnd || body.Window.Preset != "custom" {
		t.Fatalf("an end-less range must be reported as open: %+v", body.Window)
	}
	if body.Window.ToMS < now.Add(-time.Minute).UnixMilli() {
		t.Fatalf("open end must resolve to now, got %d", body.Window.ToMS)
	}
	if body.Requests.Total != 1 {
		t.Fatalf("the window must still cover the recent event: %+v", body.Requests)
	}

	// `to` with no `from` is not a window.
	if response, payload = getJSON(t, client, base+"?to="+strconv.FormatInt(now.UnixMilli(), 10)); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("to-without-from status = %d body %s", response.StatusCode, payload)
	}
}

// The Live preset is a fifteen-minute window: one bucket per minute, so the
// newest point moves on the scale the collector actually delivers at. Five
// minutes would be too narrow to read as a trend; an hour is too coarse to
// feel live.
func TestDashboardRealtimePresetIsFifteenMinutes(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("rt-now", now.Add(-30*time.Second), usage.TokenStats{TotalTokens: 5}, false)},
		{Event: eventFor("rt-mid", now.Add(-12*time.Minute), usage.TokenStats{TotalTokens: 7}, false)},
		{Event: eventFor("rt-out", now.Add(-40*time.Minute), usage.TokenStats{TotalTokens: 9}, false)},
	})

	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=15m")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body dashboardResponse
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Window.Preset != "15m" || body.Window.Minutes != 15 {
		t.Fatalf("window wrong: %+v", body.Window)
	}
	if body.Window.BucketMS != int64(time.Minute/time.Millisecond) {
		t.Fatalf("a 15m window must resolve to one-minute buckets, got %d", body.Window.BucketMS)
	}
	if body.Requests.Total != 2 {
		t.Fatalf("the 40-minute record must fall outside the window: %+v", body.Requests)
	}
	if len(body.Requests.Series) < 15 || len(body.Requests.Series) > 17 {
		t.Fatalf("expected roughly one point per minute, got %d", len(body.Requests.Series))
	}
	// The tail poll keeps the same resolution, which is what paces the client.
	response, payload = getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard/tail?preset=15m")
	var tail dashboardTailResponse
	if err := json.Unmarshal(payload, &tail); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || tail.Live.BucketMS != body.Window.BucketMS {
		t.Fatalf("tail pacing disagrees with the window: %d vs %d", tail.Live.BucketMS, body.Window.BucketMS)
	}
}

// A calendar preset is a unit of the deployment's calendar: "yesterday" is the
// closed day before today's local midnight, and "today" runs from that midnight to
// now. Closed units keep the full-unit grid, while running units size their buckets
// from the elapsed stretch so minutes after midnight do not collapse into a single
// 30-minute point, and compare against the same elapsed stretch of the previous unit.
func TestDashboardCalendarPresetsFollowTheCivilDay(t *testing.T) {
	t.Parallel()
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	recent := time.Now().In(shanghai).AddDate(0, 0, -2)
	midnight := time.Date(recent.Year(), recent.Month(), recent.Day(), 0, 0, 0, 0, shanghai)
	currentNow := midnight.Add(5 * time.Minute).UTC()
	client, baseURL, repo := startDashboardTestServer(t, nil, func(handler *Handler) {
		handler.nowFn = func() time.Time { return currentNow }
	})
	repo.Timezone().Apply(shanghai)
	seedEvents(t, repo, currentNow, []repository.UsageDecoded{
		// Unpriced yesterday event within the 00:00–00:05 same-stretch window.
		{Event: eventFor("cal-yesterday-early-unpriced", midnight.Add(-24*time.Hour+2*time.Minute), usage.TokenStats{TotalTokens: 15}, false)},
		// Yesterday afternoon: counts toward "yesterday" total, excluded from today's 00:00–00:05 pace comparison.
		{Event: eventFor("cal-yesterday-late", midnight.Add(-12*time.Hour), usage.TokenStats{TotalTokens: 50}, false)},
		// Unpriced today event at 00:03.
		{Event: eventFor("cal-today-unpriced", midnight.Add(3*time.Minute), usage.TokenStats{TotalTokens: 7}, false)},
		// Day before yesterday: counts toward yesterday's comparison window.
		{Event: eventFor("cal-older", midnight.Add(-36*time.Hour), usage.TokenStats{TotalTokens: 9}, false)},
	})
	// Seed one priced request in yesterday's 00:00–00:05 stretch and one priced request in today's
	// 00:00–00:05 stretch so both windows hold a mix of priced and unpriced rows.
	insertPriced := func(id string, at time.Time, tokens, costNanos int64) {
		t.Helper()
		ts := at.UnixMilli()
		if _, errExec := repo.SQL().ExecContext(context.Background(),
			`INSERT INTO usage_events
			 (instance_id, event_key, request_id, api_group_key, model, auth_index, timestamp_ms,
			  created_at_ms, input_tokens, total_tokens, cost_nanos, pricing_status)
			 VALUES ('default', ?, ?, 'group-cal', 'gpt-5', 'auth-1', ?, ?, ?, ?, ?, 'priced')`,
			id, id, ts, ts, tokens, tokens, costNanos); errExec != nil {
			t.Fatal(errExec)
		}
	}
	insertPriced("cal-yesterday-early-priced", midnight.Add(-24*time.Hour+1*time.Minute), 20, 250_000_000)
	insertPriced("cal-today-priced", midnight.Add(2*time.Minute), 13, 400_000_000)

	readRaw := func(path string) []byte {
		t.Helper()
		response, payload := getJSON(t, client, baseURL+path)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d body %s", path, response.StatusCode, payload)
		}
		return payload
	}
	read := func(preset string) dashboardResponse {
		t.Helper()
		payload := readRaw("/omc/api/v1/management/dashboard?preset=" + preset)
		var body dashboardResponse
		if err := json.Unmarshal(payload, &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	assertWireCostFields := func(label string, payload []byte, wantCmpRequests, wantCmpTokens int64) {
		t.Helper()
		var wire struct {
			Window struct {
				FromMS int64 `json:"from"`
				ToMS   int64 `json:"to"`
			} `json:"window"`
			Metrics struct {
				CostNanos      *int64 `json:"cost_nanos"`
				CostedRequests *int64 `json:"costed_requests"`
			} `json:"metrics"`
			Comparison *struct {
				FromMS                 int64    `json:"from"`
				ToMS                   int64    `json:"to"`
				Requests               int64    `json:"requests"`
				Tokens                 int64    `json:"tokens"`
				CostNanos              *int64   `json:"cost_nanos"`
				CostedRequests         *int64   `json:"costed_requests"`
				BaselineRequests       *float64 `json:"baseline_requests"`
				BaselineTokens         *float64 `json:"baseline_tokens"`
				BaselineCostNanos      *float64 `json:"baseline_cost_nanos"`
				BaselineCostedRequests *float64 `json:"baseline_costed_requests"`
			} `json:"comparison"`
		}
		if err := json.Unmarshal(payload, &wire); err != nil {
			t.Fatal(err)
		}
		if wire.Metrics.CostNanos == nil || *wire.Metrics.CostNanos != 400_000_000 || wire.Metrics.CostedRequests == nil || *wire.Metrics.CostedRequests != 1 {
			t.Fatalf("%s metrics wire cost fields wrong: %+v", label, wire.Metrics)
		}
		if wire.Comparison == nil || wire.Comparison.Requests != wantCmpRequests || wire.Comparison.Tokens != wantCmpTokens || wire.Comparison.CostNanos == nil || *wire.Comparison.CostNanos != 250_000_000 || wire.Comparison.CostedRequests == nil || *wire.Comparison.CostedRequests != 1 {
			t.Fatalf("%s comparison wire cost fields wrong: %+v", label, wire.Comparison)
		}
		scale := float64(wire.Window.ToMS-wire.Window.FromMS+1) / float64(wire.Comparison.ToMS-wire.Comparison.FromMS+1)
		wantBaselineReqs := float64(wantCmpRequests) * scale
		wantBaselineTokens := float64(wantCmpTokens) * scale
		wantBaselineCostNanos := float64(250_000_000) * scale
		wantBaselineCosted := float64(1) * scale
		if wire.Comparison.BaselineRequests == nil || math.Abs(*wire.Comparison.BaselineRequests-wantBaselineReqs) > 1e-6 ||
			wire.Comparison.BaselineTokens == nil || math.Abs(*wire.Comparison.BaselineTokens-wantBaselineTokens) > 1e-4 ||
			wire.Comparison.BaselineCostNanos == nil || math.Abs(*wire.Comparison.BaselineCostNanos-wantBaselineCostNanos) > 1e-2 ||
			wire.Comparison.BaselineCostedRequests == nil || math.Abs(*wire.Comparison.BaselineCostedRequests-wantBaselineCosted) > 1e-6 {
			t.Fatalf("%s comparison baseline wire values wrong (scale=%v): %+v", label, scale, wire.Comparison)
		}
	}

	yesterday := read("yesterday")
	if yesterday.Window.Preset != "yesterday" || yesterday.Window.FromMS != midnight.Add(-24*time.Hour).UnixMilli() || yesterday.Window.ToMS != midnight.UnixMilli()-1 {
		t.Fatalf("yesterday window wrong: %+v", yesterday.Window)
	}
	if yesterday.Window.BucketMS != (30 * time.Minute).Milliseconds() {
		t.Fatalf("closed yesterday must keep 30m buckets, got %d", yesterday.Window.BucketMS)
	}
	if yesterday.Requests.Total != 3 {
		t.Fatalf("yesterday must hold all three of its records: %+v", yesterday.Requests)
	}
	if yesterday.Comparison == nil || yesterday.Comparison.SameStretch || yesterday.Comparison.Requests != 1 || yesterday.Comparison.Tokens != 9 {
		t.Fatalf("yesterday comparison must cover the full day before yesterday: %+v", yesterday.Comparison)
	}

	todayPayload := readRaw("/omc/api/v1/management/dashboard?preset=today")
	// Full yesterday holds all 3 records (15 + 20 + 50 = 85 tokens); baseline scales by 5m / 24h.
	assertWireCostFields("today full", todayPayload, 3, 85)
	var today dashboardResponse
	if err := json.Unmarshal(todayPayload, &today); err != nil {
		t.Fatal(err)
	}
	if today.Window.FromMS != midnight.UnixMilli() || !today.Window.OpenEnd || today.Requests.Total != 2 {
		t.Fatalf("today window wrong: %+v requests %+v", today.Window, today.Requests)
	}
	if today.Window.BucketMS != time.Minute.Milliseconds() || len(today.Requests.Series) != 6 {
		t.Fatalf("today at 00:05 must use 1m buckets (6 points), got bucket=%d len=%d", today.Window.BucketMS, len(today.Requests.Series))
	}
	if today.Comparison == nil || today.Comparison.SameStretch || today.Comparison.Requests != 3 || today.Comparison.Tokens != 85 {
		t.Fatalf("today at 00:05 must draw comparison from full yesterday: %+v", today.Comparison)
	}
	expectedScale := float64(today.Window.ToMS-today.Window.FromMS+1) / float64(today.Comparison.ToMS-today.Comparison.FromMS+1)
	if math.Abs(today.Comparison.BaselineTokens-85*expectedScale) > 1e-6 {
		t.Fatalf("today baseline tokens = %v, want %v", today.Comparison.BaselineTokens, 85*expectedScale)
	}

	// Tail endpoint carries the same adaptive bucket width, full-period baseline and wire cost fields.
	tailPayload := readRaw("/omc/api/v1/management/dashboard/tail?preset=today")
	assertWireCostFields("today tail", tailPayload, 3, 85)
	var tailBody dashboardTailResponse
	if err := json.Unmarshal(tailPayload, &tailBody); err != nil {
		t.Fatal(err)
	}
	if tailBody.Live.BucketMS != today.Window.BucketMS || tailBody.Comparison == nil || tailBody.Comparison.Tokens != 85 {
		t.Fatalf("today tail disagreed with full response: live=%+v cmp=%+v", tailBody.Live, tailBody.Comparison)
	}

	// Exact local midnight (00:00:00.000) stays valid instead of failing with a zero-length window,
	// and Monday 00:00:00 / 1st-of-month 00:05 resolve fine-grained buckets rather than 6h/24h singletons.
	currentNow = midnight.UTC()
	atMidnight := read("today")
	if atMidnight.Window.BucketMS != time.Minute.Milliseconds() || len(atMidnight.Requests.Series) != 1 {
		t.Fatalf("exact midnight must succeed with 1m bucket: %+v len=%d", atMidnight.Window, len(atMidnight.Requests.Series))
	}

	sinceMonday := (int(recent.Weekday()) + 6) % 7
	mondayMorning := time.Date(recent.Year(), recent.Month(), recent.Day()-sinceMonday, 0, 5, 0, 0, shanghai)
	currentNow = mondayMorning.UTC()
	thisWeek := read("this_week")
	if thisWeek.Window.BucketMS != time.Minute.Milliseconds() || len(thisWeek.Requests.Series) != 6 {
		t.Fatalf("this_week at Monday 00:05 must use 1m buckets, got bucket=%d len=%d", thisWeek.Window.BucketMS, len(thisWeek.Requests.Series))
	}

	firstOfMonth := time.Date(recent.Year(), recent.Month(), 1, 0, 5, 0, 0, shanghai)
	currentNow = firstOfMonth.UTC()
	thisMonth := read("this_month")
	if thisMonth.Window.BucketMS != time.Minute.Milliseconds() || len(thisMonth.Requests.Series) != 6 {
		t.Fatalf("this_month at 00:05 on day 1 must use 1m buckets, got bucket=%d len=%d", thisMonth.Window.BucketMS, len(thisMonth.Requests.Series))
	}

	// Late in the day (> 12h elapsed), "today" converges to the same 30m grid as "yesterday".
	currentNow = midnight.Add(18 * time.Hour).UTC()
	lateToday := read("today")
	if lateToday.Window.BucketMS != (30 * time.Minute).Milliseconds() {
		t.Fatalf("late today must converge to 30m buckets, got %d", lateToday.Window.BucketMS)
	}

	// March 31 this_month compares against the full month of February rather than a partial stretch.
	marchEnd := time.Date(2026, time.March, 31, 9, 0, 0, 0, shanghai)
	marchFrom, marchTo, marchSameStretch, marchOK := dashboardComparisonBounds(dashboardWindow{
		Preset: "this_month",
		FromMS: time.Date(2026, time.March, 1, 0, 0, 0, 0, shanghai).UnixMilli(),
		ToMS:   marchEnd.UnixMilli(),
	}, shanghai)
	febStart := time.Date(2026, time.February, 1, 0, 0, 0, 0, shanghai).UnixMilli()
	febFullEnd := time.Date(2026, time.March, 1, 0, 0, 0, 0, shanghai).UnixMilli() - 1
	if !marchOK || marchSameStretch || marchFrom != febStart || marchTo != febFullEnd {
		t.Fatalf("March 31 this_month comparison must cover full February: from=%d to=%d sameStretch=%v", marchFrom, marchTo, marchSameStretch)
	}

	// All-time starts at the first recorded request, so no preceding comparison window exists.
	allTime := read("all")
	if allTime.Comparison != nil {
		t.Fatalf("all-time must omit comparison, got %+v", allTime.Comparison)
	}
}
