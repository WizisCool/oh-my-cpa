package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

func getJSONWithHeaders(t *testing.T, client *http.Client, target string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, body
}

func makeAnalyticsEvent(key, apiKey, authIndex, provider, model string, at time.Time, tokens int64) usage.Event {
	ev := eventFor(key, at, usage.TokenStats{
		InputTokens:  tokens / 2,
		OutputTokens: tokens - tokens/2,
		TotalTokens:  tokens,
	}, false)
	ev.APIGroupKey = apiKey
	ev.APIKeyMask = security.MaskSecret(apiKey)
	ev.AuthIndex = authIndex
	ev.Provider = provider
	ev.Model = model
	alias := "alias-" + model
	ev.ModelAlias = &alias
	ev.Endpoint = "POST /v1/messages"
	ua := "claude-cli/2.1.0"
	ev.UserAgent = &ua
	ev.ClientAgent = usage.ClientAgentClaudeCode
	ev.ClientPrefix = "claude-cli/2."
	ev.Generate = true
	ttft := int64(40)
	ev.TTFTMS = &ttft
	ev.LatencyMS = 200
	return ev
}

// TestAnalyticsCacheFreshnessAfterInsert verifies that inserting new events via
// repo.InsertUsageEvents (or raw SQL) immediately reflects in the very next poll
// across dashboard, dashboard/tail, trends/usage, insights/cube, and sibling endpoints.
func TestAnalyticsCacheFreshnessAfterInsert(t *testing.T) {
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
	})
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	initial := makeAnalyticsEvent("fresh-1", "sk-fresh-key-0001", "auth-fresh-1", "claude", "claude-sonnet", now.Add(-10*time.Minute), 200)
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{initial}); err != nil {
		t.Fatal(err)
	}

	readDashboard := func(path string) (int64, int64) {
		t.Helper()
		resp, body := getJSON(t, client, baseURL+path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, resp.StatusCode, body)
		}
		var out dashboardResponse
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out.Requests.Total, out.Tokens.Total
	}
	readTail := func(path string) (int64, int64) {
		t.Helper()
		resp, body := getJSON(t, client, baseURL+path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, resp.StatusCode, body)
		}
		var out dashboardTailResponse
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out.Requests.Total, out.Tokens.Total
	}
	readTrendsUsage := func(path string) (int64, int64) {
		t.Helper()
		resp, body := getJSON(t, client, baseURL+path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, resp.StatusCode, body)
		}
		var out TrendsUsageResponseDTO
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out.Totals.Requests, out.Totals.TotalTokens
	}
	readInsightsCube := func(path string) (int64, int64) {
		t.Helper()
		resp, body := getJSON(t, client, baseURL+path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, resp.StatusCode, body)
		}
		var out insightsCubeResponse
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		var reqs, toks int64
		for _, row := range out.Rows {
			reqs += row[6]
			toks += row[14]
		}
		return reqs, toks
	}

	dashPath := "/omc/api/v1/management/dashboard?preset=24h"
	tailPath := "/omc/api/v1/management/dashboard/tail?preset=24h"
	trendsPath := "/omc/api/v1/management/trends/usage?preset=24h"
	cubePath := "/omc/api/v1/management/insights/cube?preset=24h"

	// Warm caches + verify consecutive hit.
	if r, tok := readDashboard(dashPath); r != 1 || tok != 200 {
		t.Fatalf("initial dashboard = (%d, %d), want (1, 200)", r, tok)
	}
	if r, tok := readTail(tailPath); r != 1 || tok != 200 {
		t.Fatalf("initial tail = (%d, %d), want (1, 200)", r, tok)
	}
	if r, tok := readTrendsUsage(trendsPath); r != 1 || tok != 200 {
		t.Fatalf("initial trends/usage = (%d, %d), want (1, 200)", r, tok)
	}
	if r, tok := readInsightsCube(cubePath); r != 1 || tok != 200 {
		t.Fatalf("initial insights/cube = (%d, %d), want (1, 200)", r, tok)
	}
	// Repeat to ensure all caches are actively hitting.
	_, _ = readDashboard(dashPath)
	_, _ = readTrendsUsage(trendsPath)
	_, _ = readInsightsCube(cubePath)
	if handler.AnalyticsCacheStats().Hits < 3 {
		t.Fatalf("expected cache hits before insert, got %+v", handler.AnalyticsCacheStats())
	}

	// Insert a fresh event via repo.InsertUsageEvents; EVERY endpoint must see it on the very next poll.
	second := makeAnalyticsEvent("fresh-2", "sk-fresh-key-0001", "auth-fresh-1", "claude", "claude-sonnet", time.Now().UTC(), 350)
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{second}); err != nil {
		t.Fatal(err)
	}

	if r, tok := readDashboard(dashPath); r != 2 || tok != 550 {
		t.Fatalf("dashboard after insert = (%d, %d), want (2, 550)", r, tok)
	}
	if r, tok := readTail(tailPath); r != 2 || tok != 550 {
		t.Fatalf("dashboard/tail after insert = (%d, %d), want (2, 550)", r, tok)
	}
	if r, tok := readTrendsUsage(trendsPath); r != 2 || tok != 550 {
		t.Fatalf("trends/usage after insert = (%d, %d), want (2, 550)", r, tok)
	}
	if r, tok := readInsightsCube(cubePath); r != 2 || tok != 550 {
		t.Fatalf("insights/cube after insert = (%d, %d), want (2, 550)", r, tok)
	}

	// Direct raw SQL insert bypassing Repository must ALSO invalidate via MAX(id) watermark.
	ts3 := time.Now().UTC().UnixMilli()
	if _, err := repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (
			instance_id, event_key, request_id, api_group_key, provider, model, auth_index,
			timestamp_ms, created_at_ms, input_tokens, output_tokens, total_tokens
		) VALUES ('default', 'fresh-raw-sql', 'req-raw', 'group-raw', 'claude', 'claude-sonnet', 'auth-fresh-1', ?, ?, 50, 50, 100)`,
		ts3, ts3,
	); err != nil {
		t.Fatal(err)
	}
	if r, tok := readDashboard(dashPath); r != 3 || tok != 650 {
		t.Fatalf("dashboard after raw SQL insert = (%d, %d), want (3, 650)", r, tok)
	}
	if r, tok := readTail(tailPath); r != 3 || tok != 650 {
		t.Fatalf("tail after raw SQL insert = (%d, %d), want (3, 650)", r, tok)
	}
}

// TestAnalyticsCachePartialHitsSharedBetweenDashboardAndTail verifies Layer 1
// sealed-segment reuse: dashboard & dashboard/tail share sealed prefix and
// sealed comparison segments even after live events arrive, and heatmap reuses
// sealed past days when a new event arrives today.
func TestAnalyticsCachePartialHitsSharedBetweenDashboardAndTail(t *testing.T) {
	// Anchor at 14:35 UTC so "today" has completed earlier hours/buckets and "yesterday" is sealed.
	fixedNow := time.Date(2026, 10, 21, 14, 35, 0, 0, time.UTC)
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.nowFn = func() time.Time { return fixedNow }
	})
	ctx := context.Background()

	seed := []usage.Event{
		makeAnalyticsEvent("y-1", "sk-shared-0001", "auth-s1", "claude", "claude-sonnet", fixedNow.Add(-24*time.Hour), 400),
		makeAnalyticsEvent("t-early", "sk-shared-0001", "auth-s1", "claude", "claude-sonnet", time.Date(2026, 10, 21, 8, 10, 0, 0, time.UTC), 300),
		makeAnalyticsEvent("t-live-1", "sk-shared-0001", "auth-s1", "claude", "claude-sonnet", fixedNow.Add(-2*time.Minute), 100),
	}
	if _, err := repo.InsertUsageEvents(ctx, seed); err != nil {
		t.Fatal(err)
	}

	// Warm dashboard?preset=today (populates sealed prefix + sealed yesterday comparison).
	resp, body := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard?preset=today")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dashboard status=%d body=%s", resp.StatusCode, body)
	}
	var dash dashboardResponse
	if err := json.Unmarshal(body, &dash); err != nil {
		t.Fatal(err)
	}
	if dash.Requests.Total != 2 || dash.Tokens.Total != 400 {
		t.Fatalf("initial today dashboard = (%d, %d), want (2, 400)", dash.Requests.Total, dash.Tokens.Total)
	}

	// Insert a new live event inside the current unsealed bucket, then poll dashboard/tail.
	liveEv := makeAnalyticsEvent("t-live-2", "sk-shared-0001", "auth-s1", "claude", "claude-sonnet", fixedNow.Add(-30*time.Second), 250)
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{liveEv}); err != nil {
		t.Fatal(err)
	}

	statsBefore := handler.AnalyticsCacheStats()
	tailResp, tailBody := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard/tail?preset=today")
	if tailResp.StatusCode != http.StatusOK {
		t.Fatalf("tail status=%d body=%s", tailResp.StatusCode, tailBody)
	}
	var tail dashboardTailResponse
	if err := json.Unmarshal(tailBody, &tail); err != nil {
		t.Fatal(err)
	}
	if tail.Requests.Total != 3 || tail.Tokens.Total != 650 {
		t.Fatalf("tail after live insert = (%d, %d), want (3, 650)", tail.Requests.Total, tail.Tokens.Total)
	}
	if tail.Comparison == nil || tail.Comparison.Tokens != 400 {
		t.Fatalf("tail sealed comparison = %+v, want 400 tokens from yesterday", tail.Comparison)
	}
	statsAfter := handler.AnalyticsCacheStats()
	if statsAfter.PartialHits <= statsBefore.PartialHits || statsAfter.SegmentHits <= statsBefore.SegmentHits {
		t.Fatalf("expected partial hit and sealed segment reuse on live tail poll; before=%+v after=%+v", statsBefore, statsAfter)
	}

	// Verify heatmap reuses sealed past 370 days when a new event arrives today.
	if r, b := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard/token-heatmap?tz=UTC"); r.StatusCode != http.StatusOK {
		t.Fatalf("warm heatmap status=%d body=%s", r.StatusCode, b)
	}
	liveEv2 := makeAnalyticsEvent("t-live-3", "sk-shared-0001", "auth-s1", "claude", "claude-sonnet", fixedNow.Add(-5*time.Second), 150)
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{liveEv2}); err != nil {
		t.Fatal(err)
	}
	hmBefore := handler.AnalyticsCacheStats()
	hmResp, hmBody := getJSON(t, client, baseURL+"/omc/api/v1/management/dashboard/token-heatmap?tz=UTC")
	if hmResp.StatusCode != http.StatusOK {
		t.Fatalf("heatmap status=%d body=%s", hmResp.StatusCode, hmBody)
	}
	var hm dashboardTokenHeatmapResponse
	if err := json.Unmarshal(hmBody, &hm); err != nil {
		t.Fatal(err)
	}
	var todayTokens, yesterdayTokens int64
	for _, day := range hm.Days {
		if day.Day == "2026-10-21" {
			todayTokens = day.Tokens
		}
		if day.Day == "2026-10-20" {
			yesterdayTokens = day.Tokens
		}
	}
	if todayTokens != 800 || yesterdayTokens != 400 {
		t.Fatalf("heatmap tokens today=%d yesterday=%d, want 800/400", todayTokens, yesterdayTokens)
	}
	hmAfter := handler.AnalyticsCacheStats()
	if hmAfter.PartialHits <= hmBefore.PartialHits || hmAfter.SegmentHits <= hmBefore.SegmentHits {
		t.Fatalf("expected heatmap partial hit reusing sealed past days; before=%+v after=%+v", hmBefore, hmAfter)
	}
}

// TestAnalyticsCacheCredentialAndPrincipalIsolation guarantees that distinct
// api_key / auth_index filters and distinct user sessions never cross-pollinate
// caches or ETags, and that no plaintext api_key or cookie ever enters cache keys
// or logs.
func TestAnalyticsCacheCredentialAndPrincipalIsolation(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	var handler *Handler
	clientA, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.logger = logger
	})
	clientB := signedInClient(t, baseURL+"/omc/api/auth/login", "management-secret-value")

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	const secretKeyA = "sk-private-alpha-secret-9991"
	const secretKeyB = "sk-private-beta-secret-8882"
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("iso-a1", secretKeyA, "auth-alpha", "claude", "model-a", now.Add(-15*time.Minute), 111),
		makeAnalyticsEvent("iso-b1", secretKeyB, "auth-beta", "codex", "model-b", now.Add(-15*time.Minute), 222),
		makeAnalyticsEvent("iso-b2", secretKeyB, "auth-beta", "codex", "model-b", now.Add(-12*time.Minute), 333),
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Dashboard & dashboard/models filtered by distinct api_key must never cross-cache.
	qA := url.QueryEscape(secretKeyA)
	qB := url.QueryEscape(secretKeyB)
	for _, endpoint := range []string{"/omc/api/v1/management/dashboard", "/omc/api/v1/management/dashboard/tail"} {
		respA, bodyA := getJSON(t, clientA, baseURL+endpoint+"?preset=24h&api_key="+qA)
		respB, bodyB := getJSON(t, clientA, baseURL+endpoint+"?preset=24h&api_key="+qB)
		respAll, bodyAll := getJSON(t, clientA, baseURL+endpoint+"?preset=24h")
		if respA.StatusCode != http.StatusOK || respB.StatusCode != http.StatusOK || respAll.StatusCode != http.StatusOK {
			t.Fatalf("%s statuses: A=%d B=%d All=%d", endpoint, respA.StatusCode, respB.StatusCode, respAll.StatusCode)
		}
		var outA, outB, outAll dashboardResponse
		_ = json.Unmarshal(bodyA, &outA)
		_ = json.Unmarshal(bodyB, &outB)
		_ = json.Unmarshal(bodyAll, &outAll)
		if outA.Tokens.Total != 111 || outB.Tokens.Total != 555 || outAll.Tokens.Total != 666 {
			t.Fatalf("%s token isolation failed: A=%d B=%d All=%d (want 111/555/666)", endpoint, outA.Tokens.Total, outB.Tokens.Total, outAll.Tokens.Total)
		}
		for _, r := range []*http.Response{respA, respB, respAll} {
			cc := r.Header.Get("Cache-Control")
			if cc != "private, no-cache" || strings.Contains(strings.ToLower(cc), "public") {
				t.Fatalf("%s Cache-Control = %q, want private, no-cache", endpoint, cc)
			}
		}
	}

	// 2. Trends usage & telemetry + Insights rhythm & clients filtered by auth_index and api_key.
	rTrendsA, bTrendsA := getJSON(t, clientA, baseURL+"/omc/api/v1/management/trends/usage?preset=24h&auth_index=auth-alpha")
	rTrendsB, bTrendsB := getJSON(t, clientA, baseURL+"/omc/api/v1/management/trends/usage?preset=24h&auth_index=auth-beta")
	if rTrendsA.StatusCode != http.StatusOK || rTrendsB.StatusCode != http.StatusOK {
		t.Fatalf("trends/usage statuses A=%d B=%d", rTrendsA.StatusCode, rTrendsB.StatusCode)
	}
	var tuA, tuB TrendsUsageResponseDTO
	_ = json.Unmarshal(bTrendsA, &tuA)
	_ = json.Unmarshal(bTrendsB, &tuB)
	if tuA.Totals.TotalTokens != 111 || tuB.Totals.TotalTokens != 555 {
		t.Fatalf("trends/usage auth_index isolation failed: A=%d B=%d", tuA.Totals.TotalTokens, tuB.Totals.TotalTokens)
	}

	_, bTelA := getJSON(t, clientA, baseURL+"/omc/api/v1/management/trends/telemetry?preset=24h&auth_index=auth-alpha")
	_, bTelB := getJSON(t, clientA, baseURL+"/omc/api/v1/management/trends/telemetry?preset=24h&auth_index=auth-beta")
	var telA, telB TrendsTelemetryResponseDTO
	_ = json.Unmarshal(bTelA, &telA)
	_ = json.Unmarshal(bTelB, &telB)
	if telA.Summary.TotalRequests != 1 || telB.Summary.TotalRequests != 2 {
		t.Fatalf("trends/telemetry auth_index isolation failed: A=%d B=%d", telA.Summary.TotalRequests, telB.Summary.TotalRequests)
	}

	_, bRhyA := getJSON(t, clientA, baseURL+"/omc/api/v1/management/insights/rhythm?preset=24h&api_key="+qA)
	_, bRhyB := getJSON(t, clientA, baseURL+"/omc/api/v1/management/insights/rhythm?preset=24h&api_key="+qB)
	var rhyA, rhyB insightsRhythmResponse
	_ = json.Unmarshal(bRhyA, &rhyA)
	_ = json.Unmarshal(bRhyB, &rhyB)
	sumRhythm := func(r insightsRhythmResponse) int64 {
		var s int64
		for _, c := range r.Cells {
			s += c.TotalTokens
		}
		return s
	}
	if sumRhythm(rhyA) != 111 || sumRhythm(rhyB) != 555 {
		t.Fatalf("insights/rhythm api_key isolation failed: A=%d B=%d", sumRhythm(rhyA), sumRhythm(rhyB))
	}

	// 3. Principal/session isolation: Client B's sealed request must get a different ETag than Client A,
	// and sending Client A's ETag from Client B must NOT return 304 Not Modified.
	closedFrom := now.Add(-time.Hour).UnixMilli()
	closedTo := now.Add(-5 * time.Minute).UnixMilli()
	sealedURL := fmt.Sprintf("%s/omc/api/v1/management/dashboard?from=%d&to=%d&api_key=%s", baseURL, closedFrom, closedTo, qA)
	respSessionA, _ := getJSON(t, clientA, sealedURL)
	etagA := respSessionA.Header.Get("ETag")
	if etagA == "" {
		t.Fatal("expected ETag for client A sealed response")
	}
	respSessionB, _ := getJSONWithHeaders(t, clientB, sealedURL, map[string]string{"If-None-Match": etagA})
	if respSessionB.StatusCode != http.StatusOK {
		t.Fatalf("client B using client A's ETag got status=%d, want 200 OK (no cross-session 304)", respSessionB.StatusCode)
	}
	etagB := respSessionB.Header.Get("ETag")
	if etagB == "" || etagB == etagA {
		t.Fatalf("distinct sessions must not share ETag: A=%q B=%q", etagA, etagB)
	}

	// 4. Inspect EVERY stored cache key AND log output: ZERO plaintext api_key allowed!
	handler.LogAnalyticsCacheStats()
	checkKeys := func(name string, lru *analyticsLRU) {
		lru.mu.Lock()
		defer lru.mu.Unlock()
		if len(lru.items) == 0 {
			t.Fatalf("expected populated %s cache", name)
		}
		for k := range lru.items {
			if strings.Contains(k, secretKeyA) || strings.Contains(k, secretKeyB) {
				t.Fatalf("%s cache key leaked plaintext api_key: %q", name, k)
			}
		}
	}
	checkKeys("responses", handler.analyticsCache.responses)
	checkKeys("segments", handler.analyticsCache.segments)
	if strings.Contains(logBuf.String(), secretKeyA) || strings.Contains(logBuf.String(), secretKeyB) {
		t.Fatalf("analytics cache logs leaked plaintext api_key: %s", logBuf.String())
	}
}

// TestAnalyticsCacheSealedWindowAndETagNotModified checks sealed historical
// window caching, strong ETag 304 revalidation, immunity to live future appends,
// and immediate invalidation on late backdated inserts or metadata mutations.
func TestAnalyticsCacheSealedWindowAndETagNotModified(t *testing.T) {
	fixedNow := time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC)
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.nowFn = func() time.Time { return fixedNow }
	})
	ctx := context.Background()

	yesterdayAt := time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("seal-y1", "sk-seal-0001", "auth-seal", "claude", "claude-sonnet", yesterdayAt, 500),
	}); err != nil {
		t.Fatal(err)
	}

	sealedURLs := []string{
		"/omc/api/v1/management/dashboard?preset=yesterday",
		"/omc/api/v1/management/dashboard/tail?preset=yesterday",
		"/omc/api/v1/management/dashboard/models?preset=yesterday",
		"/omc/api/v1/management/dashboard/providers?preset=yesterday",
		"/omc/api/v1/management/trends/usage?preset=yesterday",
		"/omc/api/v1/management/trends/telemetry?preset=yesterday",
		"/omc/api/v1/management/insights/cube?preset=yesterday",
		"/omc/api/v1/management/insights/rhythm?preset=yesterday",
		"/omc/api/v1/management/insights/clients?preset=yesterday",
	}

	etags := make(map[string]string, len(sealedURLs))
	for _, path := range sealedURLs {
		resp, body := getJSON(t, client, baseURL+path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", path, resp.StatusCode, body)
		}
		if got := resp.Header.Get("Cache-Control"); got != "private, no-cache" {
			t.Fatalf("%s Cache-Control=%q, want private, no-cache", path, got)
		}
		etag := resp.Header.Get("ETag")
		if etag == "" || !strings.HasPrefix(etag, `"`) || !strings.HasSuffix(etag, `"`) {
			t.Fatalf("%s expected strong quoted ETag, got %q", path, etag)
		}
		etags[path] = etag
	}

	// Re-request every sealed URL with If-None-Match -> 304 Not Modified + SealedHits + NotModified.
	before := handler.AnalyticsCacheStats()
	for _, path := range sealedURLs {
		resp, body := getJSONWithHeaders(t, client, baseURL+path, map[string]string{"If-None-Match": etags[path]})
		if resp.StatusCode != http.StatusNotModified || len(body) != 0 {
			t.Fatalf("GET %s with If-None-Match got status=%d len=%d, want 304 empty", path, resp.StatusCode, len(body))
		}
	}
	after := handler.AnalyticsCacheStats()
	if after.SealedHits-before.SealedHits != uint64(len(sealedURLs)) || after.NotModified-before.NotModified != uint64(len(sealedURLs)) {
		t.Fatalf("expected %d sealed 304 hits; before=%+v after=%+v", len(sealedURLs), before, after)
	}

	// Weak-prefixed ETag from a compressing proxy must also match via RFC 9110 weak comparison.
	weakResp, _ := getJSONWithHeaders(t, client, baseURL+sealedURLs[0], map[string]string{"If-None-Match": "W/" + etags[sealedURLs[0]]})
	if weakResp.StatusCode != http.StatusNotModified {
		t.Fatalf("weak If-None-Match got status=%d, want 304", weakResp.StatusCode)
	}

	// Custom closed window with identical [from, to] as preset=yesterday must keep preset="custom".
	yStart := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC).UnixMilli()
	yEnd := time.Date(2026, 10, 20, 23, 59, 59, 999_000_000, time.UTC).UnixMilli()
	customResp, customBody := getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/management/dashboard?from=%d&to=%d", baseURL, yStart, yEnd))
	if customResp.StatusCode != http.StatusOK {
		t.Fatalf("custom closed dashboard status=%d body=%s", customResp.StatusCode, customBody)
	}
	var customDash dashboardResponse
	if err := json.Unmarshal(customBody, &customDash); err != nil {
		t.Fatal(err)
	}
	if customDash.Window.Preset != "custom" {
		t.Fatalf("custom closed range collided with preset=yesterday: got preset=%q", customDash.Window.Preset)
	}

	// Inserting a live event TODAY (strictly after yesterday.ToMS) must NOT invalidate sealed yesterday reads!
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("seal-today", "sk-seal-0001", "auth-seal", "claude", "claude-sonnet", fixedNow.Add(-time.Minute), 999),
	}); err != nil {
		t.Fatal(err)
	}
	beforeLive := handler.AnalyticsCacheStats()
	resp, body := getJSON(t, client, baseURL+"/omc/api/v1/management/trends/usage?preset=yesterday")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sealed trends/usage after live insert status=%d body=%s", resp.StatusCode, body)
	}
	var tu TrendsUsageResponseDTO
	_ = json.Unmarshal(body, &tu)
	if tu.Totals.TotalTokens != 500 {
		t.Fatalf("yesterday tokens = %d, want 500", tu.Totals.TotalTokens)
	}
	afterLive := handler.AnalyticsCacheStats()
	if afterLive.SealedHits <= beforeLive.SealedHits {
		t.Fatalf("sealed yesterday should remain a sealed hit after today-only append; before=%+v after=%+v", beforeLive, afterLive)
	}

	// Inserting a LATE/BACKDATED event inside yesterday MUST immediately invalidate the sealed cache!
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("seal-y2-late", "sk-seal-0001", "auth-seal", "claude", "claude-sonnet", yesterdayAt.Add(time.Hour), 250),
	}); err != nil {
		t.Fatal(err)
	}
	respLate, bodyLate := getJSON(t, client, baseURL+"/omc/api/v1/management/trends/usage?preset=yesterday")
	if respLate.StatusCode != http.StatusOK {
		t.Fatalf("sealed trends/usage after late insert status=%d body=%s", respLate.StatusCode, bodyLate)
	}
	var tuLate TrendsUsageResponseDTO
	_ = json.Unmarshal(bodyLate, &tuLate)
	if tuLate.Totals.TotalTokens != 750 {
		t.Fatalf("yesterday tokens after late backdated event = %d, want 750", tuLate.Totals.TotalTokens)
	}

	// Client key alias update must immediately invalidate sealed insights/cube!
	fp, err := repo.UsageClientKeyFingerprint("sk-seal-0001")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.SetClientKeyAlias(ctx, "default", fp, "Renamed Seal Key", 0); err != nil {
		t.Fatal(err)
	}
	_, cubeBody := getJSON(t, client, baseURL+"/omc/api/v1/management/insights/cube?preset=yesterday")
	if !strings.Contains(string(cubeBody), "Renamed Seal Key") {
		t.Fatalf("expected insights/cube sealed cache to reflect updated alias, got: %s", cubeBody)
	}
}

// TestAnalyticsCacheRollbackSwitchRestoresNoStore verifies both the
// OMCPA_ANALYTICS_CACHE environment toggle and Handler.SetAnalyticsCacheEnabled.
func TestAnalyticsCacheRollbackSwitchRestoresNoStore(t *testing.T) {
	t.Run("env_disabled", func(t *testing.T) {
		t.Setenv("OMCPA_ANALYTICS_CACHE", "0")
		var handler *Handler
		client, baseURL, _ := startDashboardTestServer(t, nil, func(h *Handler) {
			handler = h
		})
		endpoints := []string{
			"/omc/api/v1/management/dashboard?preset=24h",
			"/omc/api/v1/management/dashboard/tail?preset=24h",
			"/omc/api/v1/management/dashboard/models?preset=24h",
			"/omc/api/v1/management/dashboard/providers?preset=24h",
			"/omc/api/v1/management/dashboard/token-heatmap?tz=UTC",
			"/omc/api/v1/management/insights/cube?preset=24h",
			"/omc/api/v1/management/insights/rhythm?preset=24h",
			"/omc/api/v1/management/insights/clients?preset=24h",
			"/omc/api/v1/management/trends/usage?preset=24h",
			"/omc/api/v1/management/trends/telemetry?preset=24h",
		}
		for _, ep := range endpoints {
			resp, body := getJSONWithHeaders(t, client, baseURL+ep, map[string]string{"If-None-Match": "*"})
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s status=%d body=%s", ep, resp.StatusCode, body)
			}
			if got := resp.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("%s Cache-Control=%q, want no-store", ep, got)
			}
			if got := resp.Header.Get("ETag"); got != "" {
				t.Fatalf("%s ETag=%q, want empty when cache disabled", ep, got)
			}
		}
		stats := handler.AnalyticsCacheStats()
		if stats.Enabled || stats.Bypassed != uint64(len(endpoints)) || stats.Entries != 0 || stats.Hits != 0 {
			t.Fatalf("unexpected disabled stats: %+v", stats)
		}
	})

	t.Run("runtime_toggle", func(t *testing.T) {
		var handler *Handler
		client, baseURL, _ := startDashboardTestServer(t, nil, func(h *Handler) {
			handler = h
		})
		urlStr := baseURL + "/omc/api/v1/management/dashboard?preset=yesterday"
		respOn, _ := getJSON(t, client, urlStr)
		if respOn.Header.Get("Cache-Control") != "private, no-cache" || respOn.Header.Get("ETag") == "" {
			t.Fatalf("expected enabled headers, got CC=%q ETag=%q", respOn.Header.Get("Cache-Control"), respOn.Header.Get("ETag"))
		}
		if handler.AnalyticsCacheStats().Entries == 0 {
			t.Fatal("expected populated cache before rollback")
		}

		handler.SetAnalyticsCacheEnabled(false)
		respOff, _ := getJSON(t, client, urlStr)
		if respOff.Header.Get("Cache-Control") != "no-store" || respOff.Header.Get("ETag") != "" {
			t.Fatalf("expected no-store after rollback, got CC=%q ETag=%q", respOff.Header.Get("Cache-Control"), respOff.Header.Get("ETag"))
		}
		stats := handler.AnalyticsCacheStats()
		if stats.Enabled || stats.Entries != 0 || stats.Bypassed == 0 {
			t.Fatalf("unexpected stats after runtime disable: %+v", stats)
		}

		handler.SetAnalyticsCacheEnabled(true)
		respBack, _ := getJSON(t, client, urlStr)
		if respBack.Header.Get("Cache-Control") != "private, no-cache" || respBack.Header.Get("ETag") == "" {
			t.Fatalf("expected headers restored on re-enable, got CC=%q ETag=%q", respBack.Header.Get("Cache-Control"), respBack.Header.Get("ETag"))
		}
	})
}

// TestAnalyticsCacheOpenEndedWindowAndConcurrency checks that open-ended windows
// keep advancing Window.ToMS on consecutive polls and that concurrent reads and
// writes stay race-free.
func TestAnalyticsCacheOpenEndedWindowAndConcurrency(t *testing.T) {
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
	})
	ctx := context.Background()
	start := time.Now().UTC().Add(-90 * time.Minute)
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("open-c1", "sk-open-0001", "auth-open", "claude", "claude-sonnet", start.Add(15*time.Minute), 120),
	}); err != nil {
		t.Fatal(err)
	}
	openURL := baseURL + "/omc/api/v1/management/dashboard?from=" + strconv.FormatInt(start.UnixMilli(), 10)
	_, b1 := getJSON(t, client, openURL)
	var d1 dashboardResponse
	_ = json.Unmarshal(b1, &d1)
	time.Sleep(5 * time.Millisecond)
	_, b2 := getJSON(t, client, openURL)
	var d2 dashboardResponse
	_ = json.Unmarshal(b2, &d2)
	if d2.Window.ToMS <= d1.Window.ToMS {
		t.Fatalf("open-ended window ToMS did not advance: first=%d second=%d", d1.Window.ToMS, d2.Window.ToMS)
	}
	if d2.Requests.Total != 1 || handler.AnalyticsCacheStats().Hits < 1 {
		t.Fatalf("expected open-ended cache hit with exact totals, got reqs=%d stats=%+v", d2.Requests.Total, handler.AnalyticsCacheStats())
	}

	// Concurrent reads across multiple endpoints while inserting live events (run with -race).
	var wg sync.WaitGroup
	paths := []string{
		"/omc/api/v1/management/dashboard?preset=24h",
		"/omc/api/v1/management/dashboard/tail?preset=24h",
		"/omc/api/v1/management/dashboard/models?preset=24h",
		"/omc/api/v1/management/dashboard/providers?preset=24h",
		"/omc/api/v1/management/trends/usage?preset=24h",
		"/omc/api/v1/management/insights/cube?preset=24h",
	}
	for g := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 6 {
				p := paths[(worker+i)%len(paths)]
				resp, body := getJSON(t, client, baseURL+p)
				if resp.StatusCode != http.StatusOK {
					t.Errorf("worker %d GET %s status=%d body=%s", worker, p, resp.StatusCode, body)
					return
				}
			}
		}(g)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 4 {
			ev := makeAnalyticsEvent(fmt.Sprintf("conc-%d", i), "sk-open-0001", "auth-open", "claude", "claude-sonnet", time.Now().UTC(), 50)
			if _, err := repo.InsertUsageEvents(ctx, []usage.Event{ev}); err != nil {
				t.Errorf("concurrent insert %d: %v", i, err)
				return
			}
		}
	}()
	wg.Wait()
	stats := handler.AnalyticsCacheStats()
	if stats.HitRatio <= 0 || stats.Entries == 0 {
		t.Fatalf("expected observable cache metrics after concurrent traffic: %+v", stats)
	}
}

func TestAnalyticsCacheLRUEvictionBounds(t *testing.T) {
	var evictions int
	lru := newAnalyticsLRU(3, 1024, 512, func() { evictions++ })
	now := time.Now()
	lru.set("k1", "v1", 100, time.Minute, now)
	lru.set("k2", "v2", 100, time.Minute, now)
	lru.set("k3", "v3", 100, time.Minute, now)
	// Touch k1 so k2 becomes least-recently-used.
	if _, ok := lru.get("k1", now); !ok {
		t.Fatal("expected k1 hit")
	}
	lru.set("k4", "v4", 100, time.Minute, now)
	if evictions != 1 {
		t.Fatalf("evictions = %d, want 1", evictions)
	}
	if _, ok := lru.get("k2", now); ok {
		t.Fatal("expected k2 to be evicted")
	}
	// Oversized entry exceeding maxEntryBytes is skipped.
	lru.set("huge", "v", 9999, time.Minute, now)
	if _, ok := lru.get("huge", now); ok {
		t.Fatal("expected oversized entry to be skipped")
	}
	// Expired entry is dropped on read.
	if _, ok := lru.get("k1", now.Add(2*time.Minute)); ok {
		t.Fatal("expected expired entry to miss")
	}
}

func seedLargeAnalyticsFixture(t *testing.T, totalEvents int) (*http.Client, string, *repository.Repository, *Handler, time.Time) {
	t.Helper()
	var captured *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		captured = h
	})
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	keyA, err := repo.UsageClientKeyFingerprint("sk-bench-key-alpha-0001")
	if err != nil {
		t.Fatal(err)
	}
	keyB, err := repo.UsageClientKeyFingerprint("sk-bench-key-beta-0002")
	if err != nil {
		t.Fatal(err)
	}

	// Bulk-seed totalEvents spread over the last 60 days across 12 models, 4 providers,
	// 6 credentials, and 3 API keys (including keyA and keyB).
	const spanMS = int64(60 * 24 * time.Hour / time.Millisecond)
	startMS := now.UnixMilli() - spanMS
	if _, err := repo.SQL().ExecContext(ctx, `
		WITH RECURSIVE seq(n) AS (
			VALUES(1)
			UNION ALL
			SELECT n + 1 FROM seq WHERE n < ?1
		)
		INSERT INTO usage_events (
			instance_id, event_key, api_group_key, api_key_mask, provider, endpoint, auth_type,
			request_id, user_agent, client_agent, client_prefix, model, model_alias,
			auth_index, timestamp_ms, created_at_ms, failed, generate, latency_ms, ttft_ms,
			input_tokens, output_tokens, reasoning_tokens, cached_tokens, cache_read_tokens,
			cache_creation_tokens, total_tokens, cost_nanos, pricing_status
		)
		SELECT
			'default',
			'bench-evt-' || n,
			CASE n % 3 WHEN 0 THEN ?2 WHEN 1 THEN ?3 ELSE 'hmac:bench-key-gamma' END,
			CASE n % 3 WHEN 0 THEN 'sk-al...0001' WHEN 1 THEN 'sk-be...0002' ELSE 'sk-ga...0003' END,
			CASE n % 4 WHEN 0 THEN 'claude' WHEN 1 THEN 'codex' WHEN 2 THEN 'gemini' ELSE 'openai-compatible-prod' END,
			CASE n % 3 WHEN 0 THEN 'POST /v1/messages' WHEN 1 THEN 'POST /v1/responses' ELSE 'POST /v1/chat/completions' END,
			CASE n % 2 WHEN 0 THEN 'oauth' ELSE 'api_key' END,
			'req-' || n,
			CASE n % 4 WHEN 0 THEN 'claude-cli/2.1.0' WHEN 1 THEN 'codex_cli_rs/0.50.0' WHEN 2 THEN 'opencode/1.2.0' ELSE 'openai-python/1.60.0' END,
			CASE n % 4 WHEN 0 THEN 'claude_code' WHEN 1 THEN 'codex_cli' WHEN 2 THEN 'opencode' ELSE 'openai_sdk' END,
			CASE n % 4 WHEN 0 THEN 'claude-cli/2.' WHEN 1 THEN 'codex_cli_rs/0.' WHEN 2 THEN 'opencode/1.' ELSE 'openai-python/1.' END,
			'model-' || (n % 12),
			'alias-' || (n % 6),
			'auth-' || (n % 6),
			?4 + ((n - 1) * ?5) / ?1,
			?4 + ((n - 1) * ?5) / ?1,
			CASE WHEN n % 20 = 0 THEN 1 ELSE 0 END,
			1,
			120 + (n % 800),
			35 + (n % 200),
			500 + (n % 1500),
			150 + (n % 600),
			CASE WHEN n % 3 = 0 THEN 80 ELSE 0 END,
			CASE WHEN n % 2 = 0 THEN 200 ELSE 0 END,
			CASE WHEN n % 2 = 0 THEN 200 ELSE 0 END,
			40,
			800 + (n % 2000),
			250000 + (n % 900000),
			'priced'
		FROM seq`,
		totalEvents, keyA, keyB, startMS, spanMS-2000,
	); err != nil {
		t.Fatalf("seed large usage fixture: %v", err)
	}

	// Fold roughly 75% of events into permanent facts so both fact tables and unfolded
	// tail records are exercised realistically.
	foldTarget := (totalEvents * 3) / 4
	folded := 0
	for folded < foldTarget {
		batch := min(5000, foldTarget-folded)
		n, err := repo.AggregateUsageFacts(ctx, batch)
		if err != nil {
			t.Fatalf("aggregate usage facts: %v", err)
		}
		if n == 0 {
			break
		}
		folded += n
	}

	return client, baseURL, repo, captured, now
}

func percentileDuration(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	cp := slices.Clone(samples)
	slices.Sort(cp)
	idx := int(float64(len(cp)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func measureEndpointLatencies(t *testing.T, client *http.Client, url string, runs int) (cold time.Duration, p50, p95 time.Duration) {
	t.Helper()
	start := time.Now()
	resp, payload := getJSON(t, client, url)
	cold = time.Since(start)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status=%d body=%s", url, resp.StatusCode, payload)
	}
	samples := make([]time.Duration, 0, runs)
	for range runs {
		s := time.Now()
		r, p := getJSON(t, client, url)
		elapsed := time.Since(s)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", url, r.StatusCode, p)
		}
		samples = append(samples, elapsed)
	}
	return cold, percentileDuration(samples, 0.50), percentileDuration(samples, 0.95)
}

func TestAnalyticsLatencyProfile(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping large-dataset latency profile in -short mode")
	}
	client, baseURL, repo, handler, now := seedLargeAnalyticsFixture(t, 60000)

	closedFrom := now.Add(-15 * 24 * time.Hour).Truncate(time.Hour).UnixMilli()
	closedTo := now.Add(-5 * 24 * time.Hour).Truncate(time.Hour).UnixMilli()

	scenarios := []struct {
		name     string
		path     string
		runs     int
		isSealed bool
	}{
		{
			name: "dashboard_30d_filtered_consecutive",
			path: "/omc/api/v1/management/dashboard?preset=30d&api_key=sk-bench-key-alpha-0001",
			runs: 20,
		},
		{
			name: "dashboard_tail_30d_filtered_consecutive",
			path: "/omc/api/v1/management/dashboard/tail?preset=30d&api_key=sk-bench-key-alpha-0001",
			runs: 20,
		},
		{
			name: "dashboard_models_30d_filtered_consecutive",
			path: "/omc/api/v1/management/dashboard/models?preset=30d&group_by=model&api_key=sk-bench-key-alpha-0001",
			runs: 20,
		},
		{
			name: "dashboard_providers_30d_consecutive",
			path: "/omc/api/v1/management/dashboard/providers?preset=30d",
			runs: 20,
		},
		{
			name: "dashboard_heatmap_consecutive",
			path: "/omc/api/v1/management/dashboard/token-heatmap?tz=UTC",
			runs: 20,
		},
		{
			name: "trends_usage_30d_filtered_consecutive",
			path: "/omc/api/v1/management/trends/usage?preset=30d&api_key=sk-bench-key-alpha-0001",
			runs: 20,
		},
		{
			name: "trends_telemetry_7d_filtered_consecutive",
			path: "/omc/api/v1/management/trends/telemetry?preset=7d&auth_index=auth-1",
			runs: 20,
		},
		{
			name: "insights_cube_30d_consecutive",
			path: "/omc/api/v1/management/insights/cube?preset=30d",
			runs: 15,
		},
		{
			name: "insights_rhythm_30d_filtered_consecutive",
			path: "/omc/api/v1/management/insights/rhythm?preset=30d&auth_index=auth-1",
			runs: 20,
		},
		{
			name: "insights_clients_30d_filtered_consecutive",
			path: "/omc/api/v1/management/insights/clients?preset=30d&auth_index=auth-1",
			runs: 20,
		},
		{
			name:     "sealed_dashboard_yesterday",
			path:     "/omc/api/v1/management/dashboard?preset=yesterday",
			runs:     20,
			isSealed: true,
		},
		{
			name:     "sealed_dashboard_closed_custom",
			path:     fmt.Sprintf("/omc/api/v1/management/dashboard?from=%d&to=%d", closedFrom, closedTo),
			runs:     20,
			isSealed: true,
		},
		{
			name:     "sealed_trends_usage_last_week",
			path:     "/omc/api/v1/management/trends/usage?preset=last_week",
			runs:     20,
			isSealed: true,
		},
		{
			name:     "sealed_insights_cube_last_week",
			path:     "/omc/api/v1/management/insights/cube?preset=last_week",
			runs:     15,
			isSealed: true,
		},
	}

	for _, sc := range scenarios {
		cold, p50, p95 := measureEndpointLatencies(t, client, baseURL+sc.path, sc.runs)
		t.Logf("%-44s cold=%8.2fms  p50=%8.2fms  p95=%8.2fms",
			sc.name,
			float64(cold.Microseconds())/1000.0,
			float64(p50.Microseconds())/1000.0,
			float64(p95.Microseconds())/1000.0,
		)
		if sc.isSealed && p95 > 50*time.Millisecond {
			t.Fatalf("sealed scenario %s p95=%s exceeds 50ms budget", sc.name, p95)
		}
	}

	// Live polling under active ingestion: warm dashboard, then insert a live event
	// before each dashboard/tail poll (measures sealed-prefix + comparison reuse).
	liveDashURL := baseURL + "/omc/api/v1/management/dashboard?preset=today"
	liveTailURL := baseURL + "/omc/api/v1/management/dashboard/tail?preset=today"
	if resp, payload := getJSON(t, client, liveDashURL); resp.StatusCode != http.StatusOK {
		t.Fatalf("warm live dashboard status=%d body=%s", resp.StatusCode, payload)
	}
	liveSamples := make([]time.Duration, 0, 15)
	for i := range 15 {
		ev := eventFor(fmt.Sprintf("live-poll-%d", i), time.Now().UTC(), usage.TokenStats{InputTokens: 50, OutputTokens: 25, TotalTokens: 75}, false)
		if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{ev}); err != nil {
			t.Fatal(err)
		}
		s := time.Now()
		resp, payload := getJSON(t, client, liveTailURL)
		elapsed := time.Since(s)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("live tail status=%d body=%s", resp.StatusCode, payload)
		}
		liveSamples = append(liveSamples, elapsed)
	}
	t.Logf("%-44s cold=%8s  p50=%8.2fms  p95=%8.2fms",
		"live_ingest_dashboard_tail_today",
		"n/a",
		float64(percentileDuration(liveSamples, 0.50).Microseconds())/1000.0,
		float64(percentileDuration(liveSamples, 0.95).Microseconds())/1000.0,
	)
	stats := handler.AnalyticsCacheStats()
	t.Logf("analytics_cache_stats: hits=%d sealed_hits=%d partial_hits=%d segment_hits=%d misses=%d entries=%d bytes=%d hit_ratio=%.4f",
		stats.Hits, stats.SealedHits, stats.PartialHits, stats.SegmentHits, stats.Misses, stats.Entries, stats.Bytes, stats.HitRatio)
	if stats.HitRatio < 0.85 {
		t.Fatalf("expected high cache hit ratio across latency profile, got %.4f (%+v)", stats.HitRatio, stats)
	}
}
