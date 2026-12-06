package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

func fetchJSONErr(client *http.Client, target string) (*http.Response, []byte, error) {
	resp, err := client.Get(target)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp, nil, err
	}
	return resp, body, nil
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
		h.SetAnalyticsCacheEnabled(true)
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
		h.SetAnalyticsCacheEnabled(true)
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
		h.SetAnalyticsCacheEnabled(true)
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
		h.SetAnalyticsCacheEnabled(true)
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
			h.SetAnalyticsCacheEnabled(true)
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

	t.Run("env_unrecognized_warns_and_defaults_enabled", func(t *testing.T) {
		t.Setenv("OMCPA_ANALYTICS_CACHE", "maybe-typo")
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
		var handler *Handler
		client, baseURL, _ := startDashboardTestServer(t, nil, func(h *Handler) {
			handler = h
			h.logger = logger
		})
		urlStr := baseURL + "/omc/api/v1/management/dashboard?preset=yesterday"
		for range 2 {
			resp, _ := getJSON(t, client, urlStr)
			if resp.Header.Get("Cache-Control") != "private, no-cache" || resp.Header.Get("ETag") == "" {
				t.Fatalf("unrecognized env value must default enabled, got CC=%q ETag=%q", resp.Header.Get("Cache-Control"), resp.Header.Get("ETag"))
			}
		}
		if !handler.AnalyticsCacheStats().Enabled {
			t.Fatal("expected cache stats to report Enabled=true on unrecognized env value")
		}
		if count := strings.Count(logBuf.String(), "unrecognized analytics cache toggle"); count != 1 {
			t.Fatalf("expected deduplicated warning log once, got count=%d logs=%s", count, logBuf.String())
		}
	})
}

// TestAnalyticsCacheOpenEndedWindowAndConcurrency checks that open-ended windows
// keep advancing Window.ToMS on consecutive polls and that concurrent reads and
// writes stay race-free.
func TestAnalyticsCacheOpenEndedWindowAndConcurrency(t *testing.T) {
	var handler *Handler
	var clockMS atomic.Int64
	start := time.Date(2026, time.September, 10, 12, 0, 0, 0, time.UTC).Add(-90 * time.Minute)
	clockMS.Store(start.Add(45 * time.Minute).UnixMilli())
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.SetAnalyticsCacheEnabled(true)
		h.nowFn = func() time.Time { return time.UnixMilli(clockMS.Load()).UTC() }
	})
	ctx := context.Background()
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("open-c1", "sk-open-0001", "auth-open", "claude", "claude-sonnet", start.Add(15*time.Minute), 120),
	}); err != nil {
		t.Fatal(err)
	}
	openURL := baseURL + "/omc/api/v1/management/dashboard?from=" + strconv.FormatInt(start.UnixMilli(), 10)
	_, b1 := getJSON(t, client, openURL)
	var d1 dashboardResponse
	_ = json.Unmarshal(b1, &d1)
	clockMS.Add(1_000)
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
	errCh := make(chan error, 32)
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
				resp, body, err := fetchJSONErr(client, baseURL+p)
				if err != nil {
					errCh <- fmt.Errorf("worker %d GET %s: %w", worker, p, err)
					return
				}
				if resp.StatusCode != http.StatusOK {
					errCh <- fmt.Errorf("worker %d GET %s status=%d body=%s", worker, p, resp.StatusCode, body)
					return
				}
			}
		}(g)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 4 {
			ev := makeAnalyticsEvent(fmt.Sprintf("conc-%d", i), "sk-open-0001", "auth-open", "claude", "claude-sonnet", time.UnixMilli(clockMS.Load()).UTC(), 50)
			if _, err := repo.InsertUsageEvents(ctx, []usage.Event{ev}); err != nil {
				errCh <- fmt.Errorf("concurrent insert %d: %w", i, err)
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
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
		h.SetAnalyticsCacheEnabled(true)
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
	handler.nowFn = func() time.Time { return now }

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
		ev := eventFor(fmt.Sprintf("live-poll-%d", i), now.Add(-time.Duration(i+1)*time.Second), usage.TokenStats{InputTokens: 50, OutputTokens: 25, TotalTokens: 75}, false)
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
	if stats.HitRatio < 0.85 || stats.SealedHits == 0 {
		t.Fatalf("expected high cache hit ratio and sealed hits across latency profile, got ratio=%.4f sealed_hits=%d (%+v)", stats.HitRatio, stats.SealedHits, stats)
	}
}

// TestAnalyticsCachePrincipalIgnoresManagementAuthorization verifies finding #3:
// management routes authenticate solely via session cookie, so an arbitrary
// Authorization header must never merge cache scopes or ETags across sessions,
// and unauthenticated or Set-Cookie responses must stay non-cacheable (no-store).
func TestAnalyticsCachePrincipalIgnoresManagementAuthorization(t *testing.T) {
	var handler *Handler
	clientA, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.SetAnalyticsCacheEnabled(true)
	})
	clientB := signedInClient(t, baseURL+"/omc/api/auth/login", "management-secret-value")
	now := time.Now().UTC().Truncate(time.Second)
	ev := makeAnalyticsEvent("auth-scope-1", "sk-scope-key-0001", "auth-scope-1", "claude", "claude-sonnet", now.Add(-36*time.Hour), 300)
	if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{ev}); err != nil {
		t.Fatal(err)
	}

	target := baseURL + "/omc/api/v1/management/dashboard?preset=yesterday"
	spoofedHeaders := map[string]string{"Authorization": "Bearer identical-spoofed-header"}

	respA, bodyA := getJSONWithHeaders(t, clientA, target, spoofedHeaders)
	if respA.StatusCode != http.StatusOK {
		t.Fatalf("clientA status=%d body=%s", respA.StatusCode, bodyA)
	}
	etagA := respA.Header.Get("ETag")
	if etagA == "" {
		t.Fatalf("expected non-empty ETag for clientA")
	}
	if cc := respA.Header.Get("Cache-Control"); cc != "private, no-cache" {
		t.Fatalf("expected Cache-Control=private, no-cache, got %q", cc)
	}
	if vary := respA.Header.Get("Vary"); !strings.Contains(vary, "Cookie") {
		t.Fatalf("expected Vary to include Cookie, got %q", vary)
	}

	// Session B sends the SAME spoofed Authorization header AND clientA's ETag:
	// it must NOT share clientA's principal scope or receive 304 Not Modified.
	headersB := map[string]string{
		"Authorization": "Bearer identical-spoofed-header",
		"If-None-Match": etagA,
	}
	respB, bodyB := getJSONWithHeaders(t, clientB, target, headersB)
	if respB.StatusCode != http.StatusOK {
		t.Fatalf("clientB with clientA ETag + shared spoofed Authorization returned status=%d, want 200", respB.StatusCode)
	}
	etagB := respB.Header.Get("ETag")
	if etagB == "" || etagB == etagA {
		t.Fatalf("expected distinct session-bound ETag for clientB: etagA=%q etagB=%q", etagA, etagB)
	}
	if !bytes.Equal(bodyA, bodyB) {
		t.Fatalf("expected identical JSON payload across sessions")
	}

	// Authenticated session without Set-Cookie is cacheable; adding Set-Cookie disables caching.
	parsedBase, err := url.Parse(baseURL + "/omc/")
	if err != nil {
		t.Fatal(err)
	}
	sessionCookies := clientA.Jar.Cookies(parsedBase)
	if len(sessionCookies) == 0 {
		t.Fatal("expected authenticated clientA jar to carry session cookie")
	}
	authReq := httptest.NewRequest(http.MethodGet, "/omc/api/v1/management/dashboard?preset=yesterday", nil)
	for _, c := range sessionCookies {
		authReq.AddCookie(c)
	}
	recClean := httptest.NewRecorder()
	if scope, ok := handler.analyticsRequestCacheable(recClean, authReq); !ok || !strings.HasPrefix(scope, "c:") {
		t.Fatalf("expected authenticated session without Set-Cookie to be cacheable, got scope=%q ok=%t", scope, ok)
	}
	recSetCookie := httptest.NewRecorder()
	recSetCookie.Header().Add("Set-Cookie", "omc_session=rotated; HttpOnly")
	if scope, ok := handler.analyticsRequestCacheable(recSetCookie, authReq); ok || scope != "" {
		t.Fatalf("expected authenticated session with Set-Cookie not cacheable, got scope=%q ok=%t", scope, ok)
	}

	// Independent unauthenticated control cases (with and without Authorization header).
	unauthReq := httptest.NewRequest(http.MethodGet, "/omc/api/v1/management/dashboard?preset=yesterday", nil)
	if scope, ok := handler.analyticsRequestCacheable(httptest.NewRecorder(), unauthReq); ok || scope != "" {
		t.Fatalf("expected unauthenticated management request not cacheable, got scope=%q ok=%t", scope, ok)
	}
	unauthReq.Header.Set("Authorization", "Bearer bogus-token")
	if scope, ok := handler.analyticsRequestCacheable(httptest.NewRecorder(), unauthReq); ok || scope != "" {
		t.Fatalf("expected unauthenticated management request with Authorization header not cacheable, got scope=%q ok=%t", scope, ok)
	}
	// Capability path still scopes Authorization cleanly.
	capReq := httptest.NewRequest(http.MethodGet, "/omc/api/v1/capabilities/dashboard", nil)
	capReq.Header.Set("Authorization", "Bearer cap-token-1")
	if scope, ok := handler.analyticsRequestCacheable(httptest.NewRecorder(), capReq); !ok || !strings.HasPrefix(scope, "b:") {
		t.Fatalf("expected capability bearer request to get bearer scope, got scope=%q ok=%t", scope, ok)
	}

	// Length-prefixed filter digest prevents %00/%01 delimiter collisions.
	r1 := httptest.NewRequest(http.MethodGet, "/omc/api/v1/management/trends/usage?model=a%01b", nil)
	r2 := httptest.NewRequest(http.MethodGet, "/omc/api/v1/management/trends/usage?model=a&model=b", nil)
	r3 := httptest.NewRequest(http.MethodGet, "/omc/api/v1/management/trends/usage?model=a%00provider%01b", nil)
	r4 := httptest.NewRequest(http.MethodGet, "/omc/api/v1/management/trends/usage?model=a&provider=b", nil)
	if handler.analyticsFilterDigest(r1) == handler.analyticsFilterDigest(r2) {
		t.Fatalf("expected distinct filter digests for model=a%%01b vs model=a&model=b")
	}
	if handler.analyticsFilterDigest(r3) == handler.analyticsFilterDigest(r4) {
		t.Fatalf("expected distinct filter digests for model=a%%00provider%%01b vs model=a&provider=b")
	}
}

// TestAnalyticsCacheSlidingByteWeightAccountsForRetainedSlices verifies finding #2:
// insightsCube and trendsTelemetry sliding cache entries charge retained Go slice
// memory rather than only JSON payload bytes so the 32 MiB LRU budget holds.
func TestAnalyticsCacheSlidingByteWeightAccountsForRetainedSlices(t *testing.T) {
	rows := make([][]int64, 4000)
	prevRows := make([][]int64, 2000)
	for i := range rows {
		rows[i] = make([]int64, len(insightsCubeColumns))
	}
	for i := range prevRows {
		prevRows[i] = make([]int64, len(insightsCubeColumns))
	}
	cube := insightsCubeResponse{
		BucketStarts: make([]int64, 720),
		Rows:         rows,
		PreviousRows: prevRows,
		Dims: insightsDims{
			Models:      []string{"m1", "m2"},
			Providers:   []string{"p1"},
			CallPoints:  []string{"POST /v1/messages"},
			Credentials: []insightsCredential{{AuthIndex: "c1", AuthType: "oauth"}},
			Keys:        []insightsKey{{ID: "k1", Alias: "alpha", Mask: "sk-al...0001", IsClientKey: true}},
		},
	}
	const dummyPayloadLen = 100_000
	cubeWeight := estimateInsightsCubeSlidingBytes(cube, dummyPayloadLen)
	minExpected := int64(dummyPayloadLen) + int64(len(rows)+len(prevRows))*(24+int64(len(insightsCubeColumns))*8)
	if cubeWeight < minExpected {
		t.Fatalf("estimateInsightsCubeSlidingBytes = %d, want >= %d", cubeWeight, minExpected)
	}

	telemetry := TrendsTelemetryResponseDTO{
		Buckets: make([]TrendsTelemetryBucketDTO, 200),
		Scatter: make([]TrendsTelemetryScatterPointDTO, 240),
		Series: []TrendsTelemetryGroupSeriesDTO{
			{Buckets: make([]TrendsTelemetryBucketDTO, 200)},
			{Buckets: make([]TrendsTelemetryBucketDTO, 200)},
		},
	}
	teleWeight := estimateTrendsTelemetrySlidingBytes(telemetry, 50_000)
	if teleWeight <= 100_000 {
		t.Fatalf("estimateTrendsTelemetrySlidingBytes = %d, expected substantial retained-slice weight > 100000", teleWeight)
	}
}

// TestAnalyticsCacheSealedInvalidationTwoEventBackdatedThenLive verifies finding #12:
// when event 101 is backdated inside a sealed window and event 102 is inserted
// after it (pushing MAX(timestamp_ms) past sealedEndMS), MinUsageEventTimestampAfterID
// catches event 101 across all sealed endpoints. Also checks same-MAX(id) timestamp
// mutation via raw SQL.
func TestAnalyticsCacheSealedInvalidationTwoEventBackdatedThenLive(t *testing.T) {
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.SetAnalyticsCacheEnabled(true)
	})
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Hour)
	closedFrom := now.Add(-5 * 24 * time.Hour)
	closedTo := now.Add(-3 * 24 * time.Hour)
	midClosed := closedFrom.Add(12 * time.Hour)

	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("seal2-init", "sk-seal-0001", "auth-seal-1", "claude", "claude-sonnet", midClosed, 100),
	}); err != nil {
		t.Fatal(err)
	}

	q := fmt.Sprintf("from=%d&to=%d", closedFrom.UnixMilli(), closedTo.UnixMilli())
	dashURL := baseURL + "/omc/api/v1/management/dashboard?" + q
	modelsURL := baseURL + "/omc/api/v1/management/dashboard/models?" + q
	providersURL := baseURL + "/omc/api/v1/management/dashboard/providers?" + q
	// The heatmap buckets by the deployment's zone, which defaults to the machine's own, so the
	// days asserted below are pinned to UTC like every other heatmap read in this file.
	heatmapURL := baseURL + "/omc/api/v1/management/dashboard/token-heatmap?days=10&tz=UTC"
	cubeURL := baseURL + "/omc/api/v1/management/insights/cube?" + q
	trendsURL := baseURL + "/omc/api/v1/management/trends/usage?" + q

	// Warm all sealed caches and verify sealed hits.
	for _, u := range []string{dashURL, modelsURL, providersURL, heatmapURL, cubeURL, trendsURL} {
		for range 2 {
			resp, body := getJSON(t, client, u)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s status=%d body=%s", u, resp.StatusCode, body)
			}
		}
	}
	if stats := handler.AnalyticsCacheStats(); stats.SealedHits < 4 {
		t.Fatalf("expected sealed hits after warm-up, got %+v", stats)
	}

	// Insert TWO events before any read: event #101 backdated INSIDE the sealed window,
	// followed by event #102 LIVE at now (so MAX(timestamp_ms) > closedTo).
	backdated := makeAnalyticsEvent("seal2-backdated-101", "sk-seal-0001", "auth-seal-1", "claude", "claude-sonnet", midClosed.Add(time.Hour), 400)
	live := makeAnalyticsEvent("seal2-live-102", "sk-seal-0001", "auth-seal-1", "claude", "claude-sonnet", now.Add(-5*time.Minute), 900)
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{backdated, live}); err != nil {
		t.Fatal(err)
	}

	// Every endpoint must observe the backdated event (total requests=2, tokens=500 in closed window).
	_, body := getJSON(t, client, dashURL)
	var dash dashboardResponse
	if err := json.Unmarshal(body, &dash); err != nil {
		t.Fatal(err)
	}
	if dash.Requests.Total != 2 || dash.Tokens.Total != 500 {
		t.Fatalf("dashboard missed backdated 101 behind live 102: reqs=%d tokens=%d want (2,500)", dash.Requests.Total, dash.Tokens.Total)
	}

	_, body = getJSON(t, client, modelsURL)
	var modelsRes dashboardModelsResponse
	if err := json.Unmarshal(body, &modelsRes); err != nil {
		t.Fatal(err)
	}
	if len(modelsRes.Models) != 1 || modelsRes.Models[0].Requests != 2 || modelsRes.Models[0].Tokens != 500 {
		t.Fatalf("dashboard/models missed backdated 101: %+v", modelsRes.Models)
	}

	_, body = getJSON(t, client, providersURL)
	var provRes dashboardProvidersResponse
	if err := json.Unmarshal(body, &provRes); err != nil {
		t.Fatal(err)
	}
	if len(provRes.Providers) != 1 || provRes.Providers[0].Total != 2 {
		t.Fatalf("dashboard/providers missed backdated 101: %+v", provRes.Providers)
	}

	_, body = getJSON(t, client, heatmapURL)
	var heatRes dashboardTokenHeatmapResponse
	if err := json.Unmarshal(body, &heatRes); err != nil {
		t.Fatal(err)
	}
	// The backdated event is an hour after the first, so the two straddle midnight when the
	// first lands at 23:00; the assertion sums the days they fall on rather than assuming one.
	eventDays := map[string]bool{
		midClosed.UTC().Format("2006-01-02"):                true,
		midClosed.Add(time.Hour).UTC().Format("2006-01-02"): true,
	}
	var heatReqs, heatToks int64
	foundHeat := 0
	for _, day := range heatRes.Days {
		if eventDays[day.Day] {
			foundHeat++
			heatReqs += int64(day.Requests)
			heatToks += int64(day.Tokens)
		}
	}
	if foundHeat != len(eventDays) {
		t.Fatalf("expected days %v in heatmap response, found %d", eventDays, foundHeat)
	}
	if heatReqs != 2 || heatToks != 500 {
		t.Fatalf("heatmap past days %v missed backdated 101: reqs=%d tokens=%d want (2,500)", eventDays, heatReqs, heatToks)
	}

	_, body = getJSON(t, client, cubeURL)
	var cubeRes insightsCubeResponse
	if err := json.Unmarshal(body, &cubeRes); err != nil {
		t.Fatal(err)
	}
	var cubeReqs, cubeToks int64
	for _, row := range cubeRes.Rows {
		cubeReqs += row[6]
		cubeToks += row[14]
	}
	if cubeReqs != 2 || cubeToks != 500 {
		t.Fatalf("insights/cube missed backdated 101: reqs=%d tokens=%d want (2,500)", cubeReqs, cubeToks)
	}

	_, body = getJSON(t, client, trendsURL)
	var trendsRes TrendsUsageResponseDTO
	if err := json.Unmarshal(body, &trendsRes); err != nil {
		t.Fatal(err)
	}
	if trendsRes.Totals.Requests != 2 || trendsRes.Totals.TotalTokens != 500 {
		t.Fatalf("trends/usage missed backdated 101: reqs=%d tokens=%d want (2,500)", trendsRes.Totals.Requests, trendsRes.Totals.TotalTokens)
	}

	// Raw SQL update moving the top row's timestamp INTO the sealed window (MAX(id)
	// unchanged, MAX(timestamp_ms) changed) must also invalidate sealed responses.
	if _, err := repo.SQL().ExecContext(ctx, `
		UPDATE usage_events SET timestamp_ms = ?1 WHERE event_key = 'seal2-live-102'`,
		midClosed.Add(2*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	_, body = getJSON(t, client, dashURL)
	var dashAfterRaw dashboardResponse
	if err := json.Unmarshal(body, &dashAfterRaw); err != nil {
		t.Fatal(err)
	}
	if dashAfterRaw.Requests.Total != 3 || dashAfterRaw.Tokens.Total != 1400 {
		t.Fatalf("sealed cache missed same-MAX(id) timestamp move: reqs=%d tokens=%d want (3,1400)", dashAfterRaw.Requests.Total, dashAfterRaw.Tokens.Total)
	}
}

// TestAnalyticsCacheProvidersOAuthParity verifies finding #6:
// cached /dashboard/providers (cold, warm, and partial sealed-prefix + live-tail
// merge) matches uncached QueryUsageProviderBuckets field-for-field, keeping OAuth
// rows (even with non-empty auth_index) in Providers and out of Credentials.
func TestAnalyticsCacheProvidersOAuthParity(t *testing.T) {
	// Pin clock at 15:00 UTC so -4h..-1m all stay within the same UTC calendar day.
	fixedNow := time.Date(2026, 10, 21, 15, 0, 0, 0, time.UTC)
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.SetAnalyticsCacheEnabled(true)
		h.nowFn = func() time.Time { return fixedNow }
	})
	repo.Timezone().Apply(time.UTC)
	ctx := context.Background()
	now := fixedNow

	oauthEv := makeAnalyticsEvent("prov-oauth-1", "sk-prov-1", "auth-oauth-99", "claude", "claude-sonnet", now.Add(-4*time.Hour), 300)
	oauthEv.AuthType = "oauth"
	apiKeyEv := makeAnalyticsEvent("prov-key-1", "sk-prov-1", "auth-key-88", "openai-compatible-prod", "gpt-5", now.Add(-3*time.Hour), 500)
	apiKeyEv.AuthType = "apikey"
	legacyEv := makeAnalyticsEvent("prov-legacy-1", "sk-prov-1", "auth-legacy-77", "gemini", "gemini-2.5-pro", now.Add(-2*time.Hour), 200)
	legacyEv.AuthType = ""

	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{oauthEv, apiKeyEv, legacyEv}); err != nil {
		t.Fatal(err)
	}

	path := baseURL + "/omc/api/v1/management/dashboard/providers?preset=today"
	readProviders := func() dashboardProvidersResponse {
		t.Helper()
		resp, body := getJSON(t, client, path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET providers status=%d body=%s", resp.StatusCode, body)
		}
		var out dashboardProvidersResponse
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Warm sealed prefix cache, then add a live tail OAuth + API-key pair so the
	// next read exercises sealed-prefix + live-tail merging via queryUsageFactsCached.
	_ = readProviders()
	liveOAuth := makeAnalyticsEvent("prov-oauth-live", "sk-prov-1", "auth-oauth-99", "claude", "claude-sonnet", now.Add(-2*time.Minute), 150)
	liveOAuth.AuthType = "oauth"
	liveAPIKey := makeAnalyticsEvent("prov-key-live", "sk-prov-1", "auth-key-88", "openai-compatible-prod", "gpt-5", now.Add(-1*time.Minute), 250)
	liveAPIKey.AuthType = "apikey"
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{liveOAuth, liveAPIKey}); err != nil {
		t.Fatal(err)
	}

	cachedMerged := readProviders()
	cachedWarm := readProviders()

	handler.SetAnalyticsCacheEnabled(false)
	uncached := readProviders()

	if !reflect.DeepEqual(cachedMerged, uncached) {
		t.Fatalf("cached merged providers mismatch:\ngot:  %+v\nwant: %+v", cachedMerged, uncached)
	}
	if !reflect.DeepEqual(cachedWarm, uncached) {
		t.Fatalf("cached warm providers mismatch:\ngot:  %+v\nwant: %+v", cachedWarm, uncached)
	}
	for _, cred := range cachedMerged.Credentials {
		if cred.AuthIndex == "auth-oauth-99" {
			t.Fatalf("OAuth auth_index must not leak into Credentials: %+v", cachedMerged.Credentials)
		}
	}
	foundOAuthProvider := false
	for _, prov := range cachedMerged.Providers {
		if prov.ID == "claude" && prov.Total == 2 {
			foundOAuthProvider = true
		}
	}
	if !foundOAuthProvider {
		t.Fatalf("expected OAuth claude traffic in Providers (2 reqs), got %+v", cachedMerged.Providers)
	}
	foundAPIKeyCred := false
	for _, cred := range cachedMerged.Credentials {
		if cred.AuthIndex == "auth-key-88" && cred.Total == 2 {
			foundAPIKeyCred = true
		}
	}
	if !foundAPIKeyCred {
		t.Fatalf("expected API-key credential auth-key-88 (2 reqs), got %+v", cachedMerged.Credentials)
	}
}

// TestAnalyticsCacheOpenCustomCompareGridAndScaling verifies findings #8 and #9:
// on an open-ended custom window (`from` set, no `to`) as `now` advances:
//   - insights/cube recomputes PreviousRows when the comparison bucket grid shifts
//     across a 30m boundary (finding #8).
//   - trends/usage updates the adjusted prior span so CompareWindow and
//     baselineScale stay exact (finding #9, 77m/77m rather than stale 77m/75m).
func TestAnalyticsCacheOpenCustomCompareGridAndScaling(t *testing.T) {
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.SetAnalyticsCacheEnabled(true)
	})
	ctx := context.Background()
	// Anchor T0 at an exact hour boundary: 10:15:00Z -> T0-75m = 09:00:00Z (aligned
	// on a 30m boundary), and advancing now by +2m shifts compare start to 08:58:00Z
	// (crossing the 09:00 30m bucket boundary while staying inside the 08:45..09:00
	// 15m quarter-hour band!).
	t0 := time.Date(2026, 4, 10, 10, 15, 0, 0, time.UTC)
	var clockMu sync.Mutex
	curNow := t0.Add(75 * time.Minute) // 11:30:00Z -> span 75m, compare [09:00:00Z, 10:14:59.999Z]
	handler.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}

	// Seed events inside compare window (at 09:35Z, well inside both [09:00,10:15) and [08:58,10:15))
	// and inside current window (at 10:40Z).
	compEv := makeAnalyticsEvent("open-cmp-1", "sk-open-1", "auth-open-1", "claude", "claude-sonnet", t0.Add(-40*time.Minute), 600)
	curEv := makeAnalyticsEvent("open-cur-1", "sk-open-1", "auth-open-1", "claude", "claude-sonnet", t0.Add(25*time.Minute), 900)
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{compEv, curEv}); err != nil {
		t.Fatal(err)
	}

	fromParam := strconv.FormatInt(t0.UnixMilli(), 10)
	cubeURL := baseURL + "/omc/api/v1/management/insights/cube?from=" + fromParam
	trendsURL := baseURL + "/omc/api/v1/management/trends/usage?from=" + fromParam

	// Warm both caches at T1 = T0 + 75m.
	if resp, body := getJSON(t, client, cubeURL); resp.StatusCode != http.StatusOK {
		t.Fatalf("warm cube T1 status=%d body=%s", resp.StatusCode, body)
	}
	if resp, body := getJSON(t, client, trendsURL); resp.StatusCode != http.StatusOK {
		t.Fatalf("warm trends T1 status=%d body=%s", resp.StatusCode, body)
	}

	// Advance clock by +2m to T2 = T0 + 77m -> compare window shifts to [08:58:00Z, 10:14:59.999Z].
	clockMu.Lock()
	curNow = t0.Add(77 * time.Minute)
	clockMu.Unlock()

	// Compare cached T2 vs uncached T2 for insights/cube (#8).
	_, cubeCachedBytes := getJSON(t, client, cubeURL)
	var cubeCached insightsCubeResponse
	if err := json.Unmarshal(cubeCachedBytes, &cubeCached); err != nil {
		t.Fatal(err)
	}
	// Compare cached T2 vs uncached T2 for trends/usage (#9), verifying it took
	// the sliding cache rebuild hit path and still produced exact baseline scaling.
	hitsBeforeTrendsT2 := handler.AnalyticsCacheStats().Hits
	_, trendsCachedBytes := getJSON(t, client, trendsURL)
	var trendsCached TrendsUsageResponseDTO
	if err := json.Unmarshal(trendsCachedBytes, &trendsCached); err != nil {
		t.Fatal(err)
	}
	if got := handler.AnalyticsCacheStats().Hits; got <= hitsBeforeTrendsT2 {
		t.Fatalf("expected trends/usage T2 to take the sliding rebuild hit path (hits before=%d after=%d)", hitsBeforeTrendsT2, got)
	}

	handler.SetAnalyticsCacheEnabled(false)
	_, cubeUncachedBytes := getJSON(t, client, cubeURL)
	var cubeUncached insightsCubeResponse
	if err := json.Unmarshal(cubeUncachedBytes, &cubeUncached); err != nil {
		t.Fatal(err)
	}
	_, trendsUncachedBytes := getJSON(t, client, trendsURL)
	var trendsUncached TrendsUsageResponseDTO
	if err := json.Unmarshal(trendsUncachedBytes, &trendsUncached); err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(cubeCached.PreviousRows, cubeUncached.PreviousRows) {
		t.Fatalf("insights/cube PreviousRows bucket index drifted on open custom compare shift:\ncached:   %+v\nuncached: %+v",
			cubeCached.PreviousRows, cubeUncached.PreviousRows)
	}
	if !reflect.DeepEqual(cubeCached.Compare, cubeUncached.Compare) {
		t.Fatalf("insights/cube Compare mismatch: cached=%+v uncached=%+v", cubeCached.Compare, cubeUncached.Compare)
	}

	if !reflect.DeepEqual(trendsCached.CompareWindow, trendsUncached.CompareWindow) {
		t.Fatalf("trends/usage CompareWindow mismatch: cached=%+v uncached=%+v", trendsCached.CompareWindow, trendsUncached.CompareWindow)
	}
	if trendsCached.CompareTotals == nil || trendsUncached.CompareTotals == nil {
		t.Fatalf("expected non-nil CompareTotals in trends/usage: cached=%+v uncached=%+v", trendsCached.CompareTotals, trendsUncached.CompareTotals)
	}
	if !reflect.DeepEqual(trendsCached.CompareTotals, trendsUncached.CompareTotals) {
		t.Fatalf("trends/usage baseline scaled with stale prior span:\ncached:   %+v\nuncached: %+v",
			trendsCached.CompareTotals, trendsUncached.CompareTotals)
	}
	if !reflect.DeepEqual(trendsCached.Buckets, trendsUncached.Buckets) {
		t.Fatalf("trends/usage buckets mismatch:\ncached:   %+v\nuncached: %+v",
			trendsCached.Buckets, trendsUncached.Buckets)
	}
}

// TestAnalyticsCacheTrendsTelemetryWidenedAndRetentionBoundary verifies finding #10:
// sliding reuse of /trends/telemetry preserves retention truncation and widened
// state when a window starts behind DetailHorizonMS, and recomputes immediately
// when a rolling window's FromMS crosses DetailHorizonMS.
func TestAnalyticsCacheTrendsTelemetryWidenedAndRetentionBoundary(t *testing.T) {
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.SetAnalyticsCacheEnabled(true)
	})
	ctx := context.Background()
	base := time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	curNow := base
	handler.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}

	// Seed an old event (30h ago) and a retained event (2h ago), fold into facts,
	// then run lifecycle with horizon = base - 23h58m so:
	// - at T1 = base, preset=24h has FromMS = base - 24h < horizon (IsTruncatedByRetention = true)
	// - at T2 = base + 3m, preset=24h has FromMS = base - 23h57m > horizon (IsTruncatedByRetention = false)
	oldEv := makeAnalyticsEvent("tele-old", "sk-tele-1", "auth-tele-1", "claude", "claude-sonnet", base.Add(-30*time.Hour), 400)
	nearOldEv := makeAnalyticsEvent("tele-pre-horizon", "sk-tele-1", "auth-tele-1", "claude", "claude-sonnet", base.Add(-23*time.Hour-59*time.Minute), 200)
	retainedEv := makeAnalyticsEvent("tele-recent", "sk-tele-1", "auth-tele-1", "claude", "claude-sonnet", base.Add(-2*time.Hour), 800)
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{oldEv, nearOldEv, retainedEv}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AggregateUsageFacts(ctx, 100); err != nil {
		t.Fatal(err)
	}
	horizon := base.Add(-23*time.Hour - 58*time.Minute).UnixMilli()
	cutoffs := map[string]int64{repository.LifecycleUsageDetail: horizon}
	// Pass 1 publishes horizon, pass 2 deletes expired events below horizon.
	for range 2 {
		if _, err := repo.RunLifecycle(ctx, cutoffs, 10); err != nil {
			t.Fatal(err)
		}
	}

	// Part A: Open custom window starting behind horizon (widened + truncated).
	openFrom := base.Add(-36*time.Hour - 13*time.Minute).UnixMilli()
	openURL := baseURL + "/omc/api/v1/management/trends/telemetry?from=" + strconv.FormatInt(openFrom, 10)
	_, openT1Bytes := getJSON(t, client, openURL)
	var openT1 TrendsTelemetryResponseDTO
	if err := json.Unmarshal(openT1Bytes, &openT1); err != nil {
		t.Fatal(err)
	}
	if !openT1.Coverage.IsTruncatedByRetention {
		t.Fatalf("expected open telemetry window to be truncated by retention: %+v", openT1.Coverage)
	}

	// Advance clock by 2 minutes; cached T2 must match uncached T2 exactly.
	clockMu.Lock()
	curNow = base.Add(2 * time.Minute)
	clockMu.Unlock()
	_, openT2CachedBytes := getJSON(t, client, openURL)
	var openT2Cached TrendsTelemetryResponseDTO
	if err := json.Unmarshal(openT2CachedBytes, &openT2Cached); err != nil {
		t.Fatal(err)
	}
	handler.SetAnalyticsCacheEnabled(false)
	_, openT2UncachedBytes := getJSON(t, client, openURL)
	var openT2Uncached TrendsTelemetryResponseDTO
	if err := json.Unmarshal(openT2UncachedBytes, &openT2Uncached); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(openT2Cached.Window, openT2Uncached.Window) || !reflect.DeepEqual(openT2Cached.Coverage, openT2Uncached.Coverage) {
		t.Fatalf("open widened telemetry mismatch:\ncached:   win=%+v cov=%+v\nuncached: win=%+v cov=%+v",
			openT2Cached.Window, openT2Cached.Coverage, openT2Uncached.Window, openT2Uncached.Coverage)
	}

	// Part B: Rolling 24h window whose FromMS crosses horizon as now advances from base to base+3m.
	handler.SetAnalyticsCacheEnabled(true)
	clockMu.Lock()
	curNow = base
	clockMu.Unlock()
	rollingURL := baseURL + "/omc/api/v1/management/trends/telemetry?preset=24h"
	_, rollT1Bytes := getJSON(t, client, rollingURL)
	var rollT1 TrendsTelemetryResponseDTO
	if err := json.Unmarshal(rollT1Bytes, &rollT1); err != nil {
		t.Fatal(err)
	}
	if !rollT1.Coverage.IsTruncatedByRetention {
		t.Fatalf("expected rolling 24h at T1 to be truncated by retention: %+v", rollT1.Coverage)
	}

	clockMu.Lock()
	curNow = base.Add(3 * time.Minute)
	clockMu.Unlock()
	_, rollT2CachedBytes := getJSON(t, client, rollingURL)
	var rollT2Cached TrendsTelemetryResponseDTO
	if err := json.Unmarshal(rollT2CachedBytes, &rollT2Cached); err != nil {
		t.Fatal(err)
	}
	if rollT2Cached.Coverage.IsTruncatedByRetention {
		t.Fatalf("rolling 24h crossed DetailHorizonMS at T2, expected IsTruncatedByRetention=false, got true (%+v)", rollT2Cached.Coverage)
	}
	handler.SetAnalyticsCacheEnabled(false)
	_, rollT2UncachedBytes := getJSON(t, client, rollingURL)
	var rollT2Uncached TrendsTelemetryResponseDTO
	if err := json.Unmarshal(rollT2UncachedBytes, &rollT2Uncached); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rollT2Cached.Coverage, rollT2Uncached.Coverage) {
		t.Fatalf("rolling telemetry coverage mismatch after crossing horizon:\ncached:   %+v\nuncached: %+v",
			rollT2Cached.Coverage, rollT2Uncached.Coverage)
	}
}

// TestAnalyticsCacheSlidingETagUpdatesWhenWindowAdvances verifies finding #11:
// when a sliding hit updates window.to_ms under an unchanged watermark, computeETag
// hashes the freshly serialized payload so If-None-Match with the prior ETag
// returns 200 OK with the new window.to_ms and a new ETag, while repeating at the
// same timestamp returns 304 Not Modified.
func TestAnalyticsCacheSlidingETagUpdatesWhenWindowAdvances(t *testing.T) {
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.SetAnalyticsCacheEnabled(true)
	})
	base := time.Date(2026, 4, 10, 12, 10, 0, 0, time.UTC)
	var clockMu sync.Mutex
	curNow := base
	handler.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}

	if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{
		makeAnalyticsEvent("etag-slide-1", "sk-etag-1", "auth-etag-1", "claude", "claude-sonnet", base.Add(-2*time.Hour), 250),
	}); err != nil {
		t.Fatal(err)
	}

	extractWindowTo := func(body []byte) int64 {
		t.Helper()
		var envelope struct {
			Window struct {
				To int64 `json:"to"`
			} `json:"window"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			t.Fatalf("unmarshal window envelope: %v body=%s", err, body)
		}
		return envelope.Window.To
	}

	endpoints := []string{
		"/omc/api/v1/management/dashboard?preset=today",
		"/omc/api/v1/management/insights/cube?preset=today",
		"/omc/api/v1/management/insights/rhythm?preset=today",
		"/omc/api/v1/management/insights/clients?preset=today",
		"/omc/api/v1/management/trends/usage?preset=today",
		"/omc/api/v1/management/trends/telemetry?preset=today",
	}

	t1 := base
	t2 := base.Add(5 * time.Second)
	for _, ep := range endpoints {
		clockMu.Lock()
		curNow = t1
		clockMu.Unlock()

		resp1, body1 := getJSON(t, client, baseURL+ep)
		if resp1.StatusCode != http.StatusOK {
			t.Fatalf("GET %s T1 status=%d body=%s", ep, resp1.StatusCode, body1)
		}
		etag1 := resp1.Header.Get("ETag")
		if etag1 == "" {
			t.Fatalf("GET %s T1 missing ETag", ep)
		}
		if gotTo1 := extractWindowTo(body1); gotTo1 != t1.UnixMilli() {
			t.Fatalf("GET %s T1 window.to=%d, want %d", ep, gotTo1, t1.UnixMilli())
		}

		// Advance clock by 5 seconds (watermark unchanged, same bucket grid).
		clockMu.Lock()
		curNow = t2
		clockMu.Unlock()

		resp2, body2 := getJSONWithHeaders(t, client, baseURL+ep, map[string]string{"If-None-Match": etag1})
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("GET %s T2 with stale etag1 returned %d, want 200 (window.to changed)", ep, resp2.StatusCode)
		}
		etag2 := resp2.Header.Get("ETag")
		if etag2 == "" || etag2 == etag1 {
			t.Fatalf("GET %s T2 expected updated ETag: etag1=%q etag2=%q", ep, etag1, etag2)
		}
		if gotTo2 := extractWindowTo(body2); gotTo2 != t2.UnixMilli() {
			t.Fatalf("GET %s T2 window.to=%d, want %d", ep, gotTo2, t2.UnixMilli())
		}
		if bytes.Equal(body1, body2) {
			t.Fatalf("GET %s expected body to reflect advanced window.to", ep)
		}

		// Repeating at the exact same T2 with etag2 must return 304 Not Modified.
		resp3, _ := getJSONWithHeaders(t, client, baseURL+ep, map[string]string{"If-None-Match": etag2})
		if resp3.StatusCode != http.StatusNotModified {
			t.Fatalf("GET %s T2 repeat with etag2 returned %d, want 304", ep, resp3.StatusCode)
		}
	}
}

// TestAnalyticsCacheConcurrentWriteSnapshotConsistency exercises finding #7:
// concurrent usage ingestion + fact folding alongside multi-query cached reads
// must never race, error, or return torn responses where totals disagree with
// their own bucket rows or coverage bounds.
func TestAnalyticsCacheConcurrentWriteSnapshotConsistency(t *testing.T) {
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		h.SetAnalyticsCacheEnabled(true)
	})
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	// Seed an initial event inside the sealed prefix and one near the tail.
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("conc-snap-0", "sk-conc-1", "auth-conc-1", "claude", "claude-sonnet", now.Add(-6*time.Hour), 100),
		makeAnalyticsEvent("conc-snap-1", "sk-conc-1", "auth-conc-1", "claude", "claude-sonnet", now.Add(-5*time.Minute), 100),
	}); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	writerStarted := make(chan struct{})
	readerValidated := make(chan struct{})
	readersDone := make(chan struct{})
	var validateOnce sync.Once
	var verifiedCycles atomic.Int64
	var writerWG, readersWG sync.WaitGroup
	errCh := make(chan error, 64)

	// Writer goroutine continuously inserts live events and folds usage facts.
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		defer close(stop)
		for i := range 30 {
			ev := makeAnalyticsEvent(fmt.Sprintf("conc-snap-w-%d", i), "sk-conc-1", "auth-conc-1", "claude", "claude-sonnet", time.Now().UTC(), 100)
			if _, err := repo.InsertUsageEvents(ctx, []usage.Event{ev}); err != nil {
				errCh <- fmt.Errorf("insert %d: %w", i, err)
				return
			}
			if i == 0 {
				close(writerStarted)
			}
			if i%5 == 0 {
				if _, err := repo.AggregateUsageFacts(ctx, 50); err != nil {
					errCh <- fmt.Errorf("aggregate %d: %w", i, err)
					return
				}
			}
			// Keep writer active until at least one reader cycle completes after the first write.
			if i == 15 {
				select {
				case <-readerValidated:
				case <-readersDone:
					return
				}
			}
		}
		select {
		case <-readerValidated:
		case <-readersDone:
		}
	}()

	// Reader goroutines hammer dashboard, trends/usage, and insights/clients.
	for range 3 {
		readersWG.Add(1)
		go func() {
			defer readersWG.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				resp, body, err := fetchJSONErr(client, baseURL+"/omc/api/v1/management/trends/usage?preset=today")
				if err != nil {
					errCh <- fmt.Errorf("trends/usage: %w", err)
					return
				}
				if resp.StatusCode != http.StatusOK {
					errCh <- fmt.Errorf("trends/usage status=%d body=%s", resp.StatusCode, body)
					return
				}
				var tr TrendsUsageResponseDTO
				if err := json.Unmarshal(body, &tr); err != nil {
					errCh <- err
					return
				}
				var bucketSum int64
				for _, b := range tr.Buckets {
					bucketSum += b.Requests
				}
				if bucketSum != tr.Totals.Requests {
					errCh <- fmt.Errorf("torn trends/usage snapshot: bucketSum=%d totals=%d", bucketSum, tr.Totals.Requests)
					return
				}

				resp, body, err = fetchJSONErr(client, baseURL+"/omc/api/v1/management/dashboard?preset=today")
				if err != nil {
					errCh <- fmt.Errorf("dashboard: %w", err)
					return
				}
				if resp.StatusCode != http.StatusOK {
					errCh <- fmt.Errorf("dashboard status=%d body=%s", resp.StatusCode, body)
					return
				}
				var d dashboardResponse
				if err := json.Unmarshal(body, &d); err != nil {
					errCh <- err
					return
				}
				var reqSeriesSum int64
				for _, pt := range d.Requests.Series {
					reqSeriesSum += pt.Requests
				}
				if reqSeriesSum != d.Requests.Total {
					errCh <- fmt.Errorf("torn dashboard snapshot: seriesSum=%d total=%d", reqSeriesSum, d.Requests.Total)
					return
				}

				resp, body, err = fetchJSONErr(client, baseURL+"/omc/api/v1/management/insights/clients?preset=today")
				if err != nil {
					errCh <- fmt.Errorf("insights/clients: %w", err)
					return
				}
				if resp.StatusCode != http.StatusOK {
					errCh <- fmt.Errorf("insights/clients status=%d body=%s", resp.StatusCode, body)
					return
				}
				var ic insightsClientsResponse
				if err := json.Unmarshal(body, &ic); err != nil {
					errCh <- err
					return
				}
				if ic.Coverage.TotalRequests < ic.Coverage.RetainedRequests {
					errCh <- fmt.Errorf("torn insights/clients coverage: total=%d < retained=%d", ic.Coverage.TotalRequests, ic.Coverage.RetainedRequests)
					return
				}

				select {
				case <-writerStarted:
					verifiedCycles.Add(1)
					validateOnce.Do(func() { close(readerValidated) })
				default:
				}
			}
		}()
	}

	go func() {
		readersWG.Wait()
		close(readersDone)
	}()

	writerWG.Wait()
	<-readersDone
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if verifiedCycles.Load() == 0 {
		t.Fatal("expected at least one full reader consistency verification cycle while writer was active")
	}
}

// TestAnalyticsCacheTrendsUsageSealedWidenedHorizonInvalidation verifies that a
// sealed /trends/usage response widened to a 15-minute fact boundary behind
// DetailHorizonMS registers its sealed guard at the widened effective end so a
// late event arriving inside the widened overhang invalidates the cache.
func TestAnalyticsCacheTrendsUsageSealedWidenedHorizonInvalidation(t *testing.T) {
	fixedNow := time.Date(2026, 4, 10, 15, 0, 0, 0, time.UTC)
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.SetAnalyticsCacheEnabled(true)
		h.nowFn = func() time.Time { return fixedNow }
	})
	repo.Timezone().Apply(time.UTC)
	ctx := context.Background()

	// Sealed pre-horizon window [10:00, 10:07] widens to [10:00, 10:15) behind horizon 12:00.
	winFrom := time.Date(2026, 4, 8, 10, 0, 0, 0, time.UTC)
	winTo := time.Date(2026, 4, 8, 10, 7, 0, 0, time.UTC)
	horizon := time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC)

	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("twu-init", "sk-twu-1", "auth-twu-1", "claude", "claude-sonnet", winFrom.Add(2*time.Minute), 200),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AggregateUsageFacts(ctx, 100); err != nil {
		t.Fatal(err)
	}
	cutoffs := map[string]int64{repository.LifecycleUsageDetail: horizon.UnixMilli()}
	for range 2 {
		if _, err := repo.RunLifecycle(ctx, cutoffs, 10); err != nil {
			t.Fatal(err)
		}
	}

	u := fmt.Sprintf("%s/omc/api/v1/management/trends/usage?from=%d&to=%d", baseURL, winFrom.UnixMilli(), winTo.UnixMilli())
	readTotals := func() TrendsUsageResponseDTO {
		t.Helper()
		resp, body := getJSON(t, client, u)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", u, resp.StatusCode, body)
		}
		var out TrendsUsageResponseDTO
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Warm sealed cache and verify sealed hit.
	first := readTotals()
	if first.Totals.Requests != 1 || !first.Window.Widened {
		t.Fatalf("expected widened initial trends/usage with 1 request, got reqs=%d window=%+v", first.Totals.Requests, first.Window)
	}
	sealedBefore := handler.AnalyticsCacheStats().SealedHits
	_ = readTotals()
	if handler.AnalyticsCacheStats().SealedHits <= sealedBefore {
		t.Fatalf("expected sealed hit on repeat trends/usage read, stats=%+v", handler.AnalyticsCacheStats())
	}

	// Insert late event at 10:10 (strictly after requested to=10:07, inside widened 15m bucket [10:00, 10:15)).
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("twu-late-overhang", "sk-twu-1", "auth-twu-1", "claude", "claude-sonnet", winFrom.Add(10*time.Minute), 300),
	}); err != nil {
		t.Fatal(err)
	}

	after := readTotals()
	if after.Totals.Requests != 2 {
		t.Fatalf("sealed trends/usage missed late event in 15m widened overhang: got totals.requests=%d, want 2", after.Totals.Requests)
	}
	handler.SetAnalyticsCacheEnabled(false)
	uncached := readTotals()
	if after.Totals.Requests != uncached.Totals.Requests {
		t.Fatalf("cached vs uncached totals.requests mismatch: cached=%d uncached=%d", after.Totals.Requests, uncached.Totals.Requests)
	}
}

// TestAnalyticsCacheTrendsTelemetrySealedWidenedHorizonInvalidation verifies that
// a sealed /trends/telemetry response whose pre-horizon fact query widened to a
// 15-minute boundary invalidates immediately when a late event lands inside the
// widened overhang (updating coverage.fact_requests while keeping requested window.to).
func TestAnalyticsCacheTrendsTelemetrySealedWidenedHorizonInvalidation(t *testing.T) {
	fixedNow := time.Date(2026, 4, 10, 15, 0, 0, 0, time.UTC)
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, nil, func(h *Handler) {
		handler = h
		h.SetAnalyticsCacheEnabled(true)
		h.nowFn = func() time.Time { return fixedNow }
	})
	repo.Timezone().Apply(time.UTC)
	ctx := context.Background()

	winFrom := time.Date(2026, 4, 8, 10, 0, 0, 0, time.UTC)
	winTo := time.Date(2026, 4, 8, 10, 7, 0, 0, time.UTC)
	horizon := time.Date(2026, 4, 8, 12, 0, 0, 0, time.UTC)

	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("twt-init", "sk-twt-1", "auth-twt-1", "claude", "claude-sonnet", winFrom.Add(2*time.Minute), 200),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.AggregateUsageFacts(ctx, 100); err != nil {
		t.Fatal(err)
	}
	cutoffs := map[string]int64{repository.LifecycleUsageDetail: horizon.UnixMilli()}
	for range 2 {
		if _, err := repo.RunLifecycle(ctx, cutoffs, 10); err != nil {
			t.Fatal(err)
		}
	}

	u := fmt.Sprintf("%s/omc/api/v1/management/trends/telemetry?from=%d&to=%d", baseURL, winFrom.UnixMilli(), winTo.UnixMilli())
	readTelemetry := func() TrendsTelemetryResponseDTO {
		t.Helper()
		resp, body := getJSON(t, client, u)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status=%d body=%s", u, resp.StatusCode, body)
		}
		var out TrendsTelemetryResponseDTO
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Warm sealed cache and verify sealed hit.
	first := readTelemetry()
	if first.Coverage.FactRequests != 1 || !first.Coverage.IsTruncatedByRetention || !first.Window.Widened {
		t.Fatalf("expected widened truncated telemetry with fact_requests=1, got cov=%+v win=%+v", first.Coverage, first.Window)
	}
	if first.Window.ToMS != winTo.UnixMilli() {
		t.Fatalf("telemetry response window.to=%d, want requested %d", first.Window.ToMS, winTo.UnixMilli())
	}
	sealedBefore := handler.AnalyticsCacheStats().SealedHits
	_ = readTelemetry()
	if handler.AnalyticsCacheStats().SealedHits <= sealedBefore {
		t.Fatalf("expected sealed hit on repeat trends/telemetry read, stats=%+v", handler.AnalyticsCacheStats())
	}

	// Insert late event at 10:10 (strictly past requested to=10:07, inside widened [10:00, 10:15)).
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		makeAnalyticsEvent("twt-late-overhang", "sk-twt-1", "auth-twt-1", "claude", "claude-sonnet", winFrom.Add(10*time.Minute), 300),
	}); err != nil {
		t.Fatal(err)
	}

	after := readTelemetry()
	if after.Coverage.FactRequests != 2 {
		t.Fatalf("sealed trends/telemetry missed late event in 15m widened overhang: got coverage.fact_requests=%d, want 2", after.Coverage.FactRequests)
	}
	if after.Window.ToMS != winTo.UnixMilli() {
		t.Fatalf("telemetry response window.to changed to %d, want requested %d", after.Window.ToMS, winTo.UnixMilli())
	}
	handler.SetAnalyticsCacheEnabled(false)
	uncached := readTelemetry()
	if after.Coverage.FactRequests != uncached.Coverage.FactRequests {
		t.Fatalf("cached vs uncached coverage.fact_requests mismatch: cached=%d uncached=%d", after.Coverage.FactRequests, uncached.Coverage.FactRequests)
	}
}
