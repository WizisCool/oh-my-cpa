package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage/ingest"
)

func TestUsageEventsSurfaceCostUSD(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	ctx := context.Background()
	// Seed model prices: $2/1M prompt, $10/1M completion, multiplier 1.5
	if err := repo.UpsertModelPrices(ctx, []pricing.ModelPrice{
		{
			Model:            "test-model",
			PromptPricePer1M: 2.0,
			CompletionPer1M:  10.0,
			PriceMultiplier:  1.5,
			Source:           pricing.SourceManual,
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Insert 2 events: 1 with priced model, 1 with unpriced model
	timestamp := time.Now().UnixMilli()
	if _, err := repo.InsertUsageEvents(ctx, []usage.Event{
		{
			InstanceID:  "default",
			EventKey:    "evt-priced",
			Model:       "test-model",
			Generate:    true,
			TimestampMS: timestamp,
			InputTokens: 1_000_000,
			TotalTokens: 1_000_000,
		},
		{
			InstanceID:  "default",
			EventKey:    "evt-unpriced",
			Model:       "unknown-model",
			Generate:    true,
			TimestampMS: timestamp - 1000,
			InputTokens: 500,
			TotalTokens: 500,
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Test GET /omc/api/v1/usage/events
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/omc/api/v1/usage/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected status: %d", resp.StatusCode)
	}

	var page struct {
		Items []struct {
			ID       int64    `json:"id"`
			EventKey string   `json:"event_key"`
			Model    string   `json:"model"`
			CostUSD  *float64 `json:"cost_usd"`
		} `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		t.Fatal(err)
	}

	if len(page.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(page.Items))
	}

	var pricedFound, unpricedFound bool
	var pricedID int64
	for _, item := range page.Items {
		if item.EventKey == "evt-priced" {
			pricedFound = true
			pricedID = item.ID
			if item.CostUSD == nil {
				t.Fatalf("expected cost_usd to be non-nil for priced event")
			}
			// 1M * 2.0 / 1M * 1.5 = 3.0
			expected := 3.0
			if diff := *item.CostUSD - expected; diff < -1e-6 || diff > 1e-6 {
				t.Fatalf("expected cost_usd ~ 3.0, got %v", *item.CostUSD)
			}
		} else if item.EventKey == "evt-unpriced" {
			unpricedFound = true
			if item.CostUSD != nil {
				t.Fatalf("expected cost_usd to be nil for unpriced event, got %v", *item.CostUSD)
			}
		}
	}

	if !pricedFound || !unpricedFound {
		t.Fatalf("missing expected events in response: priced=%v, unpriced=%v", pricedFound, unpricedFound)
	}

	// Test GET /omc/api/v1/usage/events/{id} for the priced event
	detailReq, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/omc/api/v1/usage/events/%d", baseURL, pricedID), nil)
	if err != nil {
		t.Fatal(err)
	}
	detailResp, err := client.Do(detailReq)
	if err != nil {
		t.Fatal(err)
	}
	defer detailResp.Body.Close()

	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("detail status: %d", detailResp.StatusCode)
	}

	var detailBody struct {
		Event map[string]any `json:"event"`
	}
	if err := json.NewDecoder(detailResp.Body).Decode(&detailBody); err != nil {
		t.Fatal(err)
	}

	costVal, exists := detailBody.Event["cost_usd"]
	if !exists || costVal == nil {
		t.Fatalf("detail response missing cost_usd: %+v", detailBody.Event)
	}
	costFloat, ok := costVal.(float64)
	if !ok || costFloat < 2.99 || costFloat > 3.01 {
		t.Fatalf("expected detail cost_usd ~ 3.0, got %v (%T)", costVal, costVal)
	}
}

func TestUsageEventPluginMeterFromInboxToListAndDetail(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	ctx := context.Background()
	if err := repo.UpsertModelPrices(ctx, []pricing.ModelPrice{
		{Model: "fixture-priced-model", PromptPricePer1M: 2, PriceMultiplier: 1, Source: pricing.SourceManual},
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	payload := func(id, executorType, value string, stream bool) string {
		measurement := ""
		if value != "" {
			measurement = fmt.Sprintf(`,"measurements":[{"name":"omc-workbuddy-oauth:credits","unit":"credits","value":%s}]`, value)
		}
		return fmt.Sprintf(`{"request_id":%q,"timestamp":%q,"provider":"workbuddy","executor_type":%q,"stream":%t,"model":"fixture-priced-model","tokens":{"input_tokens":1000000,"total_tokens":1000000}%s}`,
			id, now.Format(time.RFC3339Nano), executorType, stream, measurement)
	}
	const workbuddy = "plugin:omc-workbuddy-oauth"
	raw := []string{
		payload("fraction", workbuddy, "0.01", true),
		payload("zero", workbuddy, "0", false),
		payload("legacy", workbuddy, "", false),
		payload("same-provider-other-plugin", "plugin:other-workbuddy", "0.01", false),
		payload("same-provider-no-executor", "", "", false),
	}
	if _, err := repo.AppendUsageInbox(ctx, "default", "http_pull", raw, now); err != nil {
		t.Fatal(err)
	}
	processor, err := ingest.NewProcessor(repo, nil, 10, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := processor.ProcessOnce(ctx); err != nil || n != len(raw) {
		t.Fatalf("processed = %d, err = %v", n, err)
	}

	get := func(path string, dest any) {
		t.Helper()
		resp, err := client.Get(baseURL + "/omc/api/v1/usage/events" + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d", path, resp.StatusCode)
		}
		if err := json.NewDecoder(resp.Body).Decode(dest); err != nil {
			t.Fatal(err)
		}
	}
	wantValues := map[string]string{
		"fraction": "0.01", "zero": "0", "legacy": "",
		"same-provider-other-plugin": "unsupported", "same-provider-no-executor": "unsupported",
	}
	var page struct {
		Items []struct {
			usageEventResponse
			Plugin     json.RawMessage `json:"plugin_usage"`
			Structured json.RawMessage `json:"structured_usage"`
		} `json:"items"`
	}
	get("", &page)
	if len(page.Items) != len(wantValues) {
		t.Fatalf("listed %d items, want %d", len(page.Items), len(wantValues))
	}
	for _, item := range page.Items {
		want, ok := wantValues[item.RequestID]
		if !ok || item.CostUSD == nil || *item.CostUSD != 2 || item.Tokens.Total != 1_000_000 || len(item.Structured) != 0 {
			t.Fatalf("unexpected list row: %+v", item)
		}
		var detail struct {
			Event struct {
				usageEventResponse
				Plugin json.RawMessage `json:"plugin_usage"`
			} `json:"event"`
		}
		get(fmt.Sprintf("/%d", item.ID), &detail)
		var listMeter, detailMeter map[string]json.RawMessage
		if want == "unsupported" {
			if len(item.Plugin) != 0 || len(detail.Event.Plugin) != 0 {
				t.Fatalf("%s: unrelated execution got a meter", item.RequestID)
			}
			continue
		}
		if err := json.Unmarshal(item.Plugin, &listMeter); err != nil {
			t.Fatalf("%s: decoding list meter: %v", item.RequestID, err)
		}
		if err := json.Unmarshal(detail.Event.Plugin, &detailMeter); err != nil {
			t.Fatalf("%s: decoding detail meter: %v", item.RequestID, err)
		}
		if !reflect.DeepEqual(listMeter, detailMeter) ||
			string(listMeter["plugin_id"]) != `"omc-workbuddy-oauth"` ||
			string(listMeter["name"]) != `"omc-workbuddy-oauth:credits"` ||
			string(listMeter["unit"]) != `"credits"` || string(listMeter["value"]) != want ||
			detail.Event.CostUSD == nil || *detail.Event.CostUSD != 2 {
			t.Fatalf("%s: list=%s detail=%s want value=%q", item.RequestID, item.Plugin, detail.Event.Plugin, want)
		}
	}
}

func TestUsageEventsListFilterAndCursor(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("e1", now.Add(-5*time.Minute), usage.TokenStats{TotalTokens: 5}, false)},
		{Event: eventFor("e2", now.Add(-4*time.Minute), usage.TokenStats{TotalTokens: 6}, true)},
		{Event: eventFor("e3", now.Add(-3*time.Minute), usage.TokenStats{TotalTokens: 7}, false)},
	})
	listURL := baseURL + "/omc/api/v1/usage/events?preset=24h"

	response, payload := getJSON(t, client, listURL)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var page struct {
		Items      []usageEventResponse `json:"items"`
		NextCursor string               `json:"next_cursor"`
		HasMore    bool                 `json:"has_more"`
		Limit      int                  `json:"limit"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 || page.Limit != repository.DefaultUsageEventLimit {
		t.Fatalf("listing wrong: %d items limit %d", len(page.Items), page.Limit)
	}
	// Newest first.
	if page.Items[0].EventKey != "e3" || page.Items[2].EventKey != "e1" {
		t.Fatalf("ordering wrong: %s .. %s", page.Items[0].EventKey, page.Items[2].EventKey)
	}
	if page.HasMore {
		t.Fatal("no more pages expected")
	}

	// Result filter.
	_, payload = getJSON(t, client, listURL+"&result=failed")
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].EventKey != "e2" {
		t.Fatalf("failed filter wrong: %#v", page.Items)
	}

	// Model + auth index filters, and an impossible combination.
	_, payload = getJSON(t, client, listURL+"&model=gemini-2.5-pro&auth_index=auth-1")
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("matching filters dropped rows: %d", len(page.Items))
	}
	_, payload = getJSON(t, client, listURL+"&model=does-not-exist")
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 0 {
		t.Fatal("non-matching model must return no rows")
	}

	// Keyset pagination: limit 2 then follow the cursor.
	_, payload = getJSON(t, client, listURL+"&limit=2")
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || !page.HasMore || page.NextCursor == "" {
		t.Fatalf("first page wrong: %d hasMore=%v cursor=%q", len(page.Items), page.HasMore, page.NextCursor)
	}
	_, payload = getJSON(t, client, listURL+"&limit=2&cursor="+page.NextCursor)
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].EventKey != "e1" {
		t.Fatalf("second page wrong: %#v", page.Items)
	}

	// A tampered cursor must be rejected, not silently ignored.
	response, payload = getJSON(t, client, listURL+"&cursor=not-a-cursor")
	if response.StatusCode != http.StatusInternalServerError && response.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad cursor status = %d", response.StatusCode)
	}
	if !strings.Contains(strings.ToLower(string(payload)), "cursor") {
		t.Fatalf("bad cursor message = %s", payload)
	}
}

// The console's "N records arrived" pill asks the server to count what has been
// recorded since the reader stopped following. It is a request-time-ordered list
// whose arrivals can sort anywhere, so the count cannot be derived from the page.
func TestUsageEventsArrivalCount(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("older", now.Add(-5*time.Minute), usage.TokenStats{TotalTokens: 5}, false)},
	})
	listURL := baseURL + "/omc/api/v1/usage/events?preset=24h"

	var page struct {
		Items        []usageEventResponse `json:"items"`
		ArrivedCount int64                `json:"arrived_count"`
	}
	_, payload := getJSON(t, client, listURL)
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(page.Items))
	}
	if page.ArrivedCount != 0 {
		t.Fatalf("arrived_count = %d without asking for it, want 0", page.ArrivedCount)
	}
	boundary := page.Items[0].ID

	// One record with a newer request time and one that ran long and only just
	// finished: both were recorded after the boundary, so both must be counted
	// even though only one of them is newer in request time.
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("newer", now.Add(-time.Minute), usage.TokenStats{TotalTokens: 5}, false)},
		{Event: eventFor("slow-arrival", now.Add(-40*time.Minute), usage.TokenStats{TotalTokens: 5}, false)},
	})

	_, payload = getJSON(t, client, listURL+"&since="+strconv.FormatInt(boundary, 10))
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatal(err)
	}
	if page.ArrivedCount != 2 {
		t.Fatalf("arrived_count = %d, want both records recorded after the boundary", page.ArrivedCount)
	}

	// A malformed boundary is refused rather than ignored: dropping it silently
	// would report "nothing new" forever.
	response, payload := getJSON(t, client, listURL+"&since=not-a-number")
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad since status = %d body %s", response.StatusCode, payload)
	}
}

// The list view is an identity surface: it names who called and what it cost.
// Client IP, the forwarded-for chain and the full endpoint stay in the
// single-record detail where diagnosis actually needs them. The user agent is
// list-safe because ingestion minimizes it to a product label before storage.
func TestUsageEventListOmitsDiagnosticFields(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	event := eventFor("private-scope", now.Add(-time.Minute), usage.TokenStats{TotalTokens: 4}, false)
	event.Endpoint = "https://internal-relay.example.internal/v1/responses"
	clientIP := "192.0.2.44"
	forwarded := "203.0.113.9"
	agent := "secret-client/9.9 (fixture)"
	event.ClientIP = &clientIP
	event.XForwardedFor = &forwarded
	event.UserAgent = &agent
	event.APIGroupLabel = "api_key"
	event.APIKeyMask = "sk-12345••••••••7890"
	seedEvents(t, repo, now, []repository.UsageDecoded{{Event: event}})
	listURL := baseURL + "/omc/api/v1/usage/events?preset=24h"

	response, payload := getJSON(t, client, listURL)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	for _, forbidden := range []string{"client_ip", "x_forwarded_for", "endpoint", "192.0.2.", "203.0.113.", "internal-relay"} {
		if strings.Contains(string(payload), forbidden) {
			t.Fatalf("list payload leaked diagnostic field %q: %s", forbidden, payload)
		}
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(payload, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("expected one listed record, got %d", len(list.Items))
	}
	// Identity attribution itself must survive: provider, credential index and
	// the caller group are the legitimate list fields.
	for _, required := range []string{"provider", "auth_index", "api_group_key", "source"} {
		if _, ok := list.Items[0][required]; !ok {
			t.Fatalf("list payload dropped identity field %q", required)
		}
	}
	// The user agent is allowed on the list, but only in its minimized
	// product-label form: the diagnostic suffix must have been stripped.
	if got := list.Items[0]["user_agent"]; got != "secret-client/9.9" {
		t.Fatalf("list user_agent = %v, want minimized product label", got)
	}
	// The list names the client by its normalised identifier and says what kind it is.
	if got, category := list.Items[0]["client_agent"], list.Items[0]["client_agent_category"]; got != "secret-client" || category != "sdk" {
		t.Fatalf("list client = %v/%v, want secret-client/sdk", got, category)
	}
	// The caller key reaches the console as a display mask only: the raw key is
	// never stored, and the mask is not the identity used for grouping.
	if got := list.Items[0]["api_key_mask"]; got != "sk-12345••••••••7890" {
		t.Fatalf("list api_key_mask = %v", got)
	}

	// The same record on the detail view keeps diagnosis data behind one id.
	id := int64(list.Items[0]["id"].(float64))
	_, detail := getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/usage/events/%d", baseURL, id))
	// Protected detail keeps the diagnostic address and proxy chain, while the
	// user agent is still reduced before persistence.
	for _, expected := range []string{"client_ip", "x_forwarded_for", "user_agent", "endpoint", "192.0.2.44", "203.0.113.9", "secret-client", "api_key_mask", "sk-12345••••••••7890"} {
		if !strings.Contains(string(detail), expected) {
			t.Fatalf("detail payload missing diagnostic field %q: %s", expected, detail)
		}
	}
}

func TestUsageEventListPreservesExplicitNonStreamingFlag(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	stream := false
	nonStream := eventFor("explicit-non-stream", now.Add(-time.Minute), usage.TokenStats{TotalTokens: 4}, false)
	nonStream.Stream = &stream
	legacy := eventFor("legacy-stream-unknown", now.Add(-2*time.Minute), usage.TokenStats{TotalTokens: 5}, false)
	seedEvents(t, repo, now, []repository.UsageDecoded{{Event: nonStream}, {Event: legacy}})

	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/usage/events?preset=24h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(payload, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("expected two listed records, got %d", len(list.Items))
	}
	seen := make(map[string]bool, len(list.Items))
	for _, item := range list.Items {
		value, present := item["stream"]
		requestID, _ := item["request_id"].(string)
		seen[requestID] = true
		switch requestID {
		case "explicit-non-stream":
			if !present || value != false {
				t.Fatalf("explicit non-stream flag = %#v, present=%v", value, present)
			}
		case "legacy-stream-unknown":
			if present {
				t.Fatalf("legacy stream flag should be omitted, got %#v", value)
			}
		default:
			t.Fatalf("unexpected request id in stream-flag list: %q", requestID)
		}
	}
	if !seen["explicit-non-stream"] || !seen["legacy-stream-unknown"] {
		t.Fatalf("stream-flag list omitted an expected record: %v", seen)
	}
}

func TestUsageEventsRejectBadLimits(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startDashboardTestServer(t, nil)
	for _, suffix := range []string{
		"limit=0", "limit=-5", "limit=abc", "result=maybe",
		"regex=x", "regex=model:", "regex=client_ip:x", "regex=model:%28", "regex=model:a&regex=model:b",
	} {
		response, payload := getJSON(t, client, baseURL+"/omc/api/v1/usage/events?preset=24h&"+suffix)
		if response.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: status = %d body %s", suffix, response.StatusCode, payload)
		}
	}
}

func TestUsageEventsAcceptAFieldPattern(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startDashboardTestServer(t, nil)
	// The pattern keeps its own colons and anchors; only the first colon separates it from the field.
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/usage/events?preset=24h&regex="+url.QueryEscape(`model:^(?i)no-such:model$`))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(payload, &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("a pattern nothing matches returned %d records", len(page.Items))
	}
}

func TestUsageEventDetailIncludesCorrelatedErrors(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("detail-1", now.Add(-time.Minute), usage.TokenStats{TotalTokens: 3}, true)},
	})
	page, err := repo.ListUsageEvents(context.Background(), repository.UsageEventFilter{
		InstanceID: "default", FromMS: now.Add(-time.Hour).UnixMilli(), ToMS: now.UnixMilli(),
	})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("seed listing failed: %v %#v", err, page.Items)
	}
	eventID := page.Items[0].ID

	if err := repo.CaptureErrorEvent(context.Background(), "default",
		`{"timestamp":"`+now.Add(-90*time.Second).Format(time.RFC3339)+`","status_code":429,"body":"exhausted","auth_index":"auth-1"}`, now); err != nil {
		t.Fatal(err)
	}
	// An error far outside the correlation window must not be attached.
	if err := repo.CaptureErrorEvent(context.Background(), "default",
		`{"timestamp":"`+now.Add(-time.Hour).Format(time.RFC3339)+`","status_code":500,"body":"ancient","auth_index":"auth-1"}`, now); err != nil {
		t.Fatal(err)
	}

	response, payload := getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/usage/events/%d", baseURL, eventID))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var detail struct {
		Event         usageEventResponse `json:"event"`
		RelatedErrors []map[string]any   `json:"related_errors"`
	}
	if err := json.Unmarshal(payload, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Event.EventKey != "detail-1" {
		t.Fatalf("event wrong: %+v", detail.Event)
	}
	if len(detail.RelatedErrors) != 1 {
		t.Fatalf("correlated errors wrong: %#v", detail.RelatedErrors)
	}
	if code, _ := detail.RelatedErrors[0]["status_code"].(float64); int(code) != 429 {
		t.Fatalf("correlated status wrong: %#v", detail.RelatedErrors[0])
	}
}

func TestUsageEventDetailNotFound(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startDashboardTestServer(t, nil)
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/usage/events/999999")
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	response, payload = getJSON(t, client, baseURL+"/omc/api/v1/usage/events/zero")
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("non numeric id status = %d body %s", response.StatusCode, payload)
	}
}

func TestUsageEventRequestLogProxiedFromCPA(t *testing.T) {
	t.Parallel()
	var requested atomic.Value
	requested.Store("")
	client, baseURL, repo := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.URL.Path, "/v8/management/observability/logs/requests/") {
			requested.Store(strings.TrimPrefix(request.URL.Path, "/v8/management/observability/logs/requests/"))
			writer.Header().Set("Content-Type", "text/plain")
			_, _ = writer.Write([]byte("=== REQUEST INFO ===\nTimestamp: now\n"))
			return
		}
		writer.WriteHeader(http.StatusNotFound)
	})
	now := time.Now().UTC()
	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: eventFor("loggable", now.Add(-time.Minute), usage.TokenStats{TotalTokens: 1}, false)},
	})
	page, err := repo.ListUsageEvents(context.Background(), repository.UsageEventFilter{
		InstanceID: "default", FromMS: now.Add(-time.Hour).UnixMilli(), ToMS: now.UnixMilli(),
	})
	if err != nil || len(page.Items) == 0 {
		t.Fatalf("seed failed: %v", err)
	}
	id := page.Items[0].ID

	response, payload := getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/usage/events/%d/request-log", baseURL, id))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	if !strings.Contains(string(payload), "REQUEST INFO") {
		t.Fatalf("log body wrong: %s", payload)
	}
	if disposition := response.Header.Get("Content-Disposition"); !strings.Contains(disposition, "attachment") ||
		!strings.Contains(disposition, "loggable.log") {
		t.Fatalf("disposition wrong: %q", disposition)
	}
	if response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("download must be nosniff")
	}
	if got := requested.Load().(string); got != "loggable" {
		t.Fatalf("CPA fetched the wrong id: %q", got)
	}
}

func TestUsageEventRequestLogMapsCPAGaps(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, func(writer http.ResponseWriter, request *http.Request) {
		// CPA answers 404 for an unknown log: that is a capability/lookup miss,
		// not an empty file, and must not be rendered as success.
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte(`{"error":"log file not found"}`))
	})
	now := time.Now().UTC()
	event := eventFor("nolog", now.Add(-time.Minute), usage.TokenStats{TotalTokens: 1}, false)
	if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{event}); err != nil {
		t.Fatal(err)
	}
	page, err := repo.ListUsageEvents(context.Background(), repository.UsageEventFilter{
		InstanceID: "default", FromMS: now.Add(-time.Hour).UnixMilli(), ToMS: now.UnixMilli(),
	})
	if err != nil || len(page.Items) == 0 {
		t.Fatal("seed failed")
	}
	response, payload := getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/usage/events/%d/request-log", baseURL, page.Items[0].ID))
	// The console tells "CPA kept no file" apart from an outage by this code.
	if response.StatusCode != http.StatusNotFound || !strings.Contains(string(payload), `"code":"request_log_not_found"`) {
		t.Fatalf("missing upstream log = %d %s, want 404 request_log_not_found", response.StatusCode, payload)
	}
}

// The list names the status a failure ended with; the upstream body can quote
// account detail, so only the single-record view carries it.
func TestUsageEventFailureDetailStaysOnTheDetailView(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	event := eventFor("overloaded", now.Add(-time.Minute), usage.TokenStats{}, true)
	event.FailStatusCode = 502
	event.FailCode = usage.FailureForceCooldown
	event.FailBody = `{"error":{"code":"server_is_overloaded"}}`
	event.ResponseHeaders = `{"cf-ray":"fixture-ray-NRT","set-cookie":"fixture=1"}`
	event.AccessProvider = "config-inline"
	event.IsNativeKey = true
	event.UpstreamEndpoint = "POST /v1/messages"
	event.UpstreamOrigin = "https://api.anthropic.com"
	event.UpstreamTransport = usage.UpstreamTransportHTTP
	observed, err := usage.DecodeEvent(`{"request_id":"detail-evidence","tokens":{"text_input_tokens":0},"web_search_requests":0,"tool_usage_details":{"web_search_calls":0,"private_payload":"fixture-private-evidence"},"requested_image_details":{"size":"1024x1024"},"image_details":{"size":"1536x1024"},"iterations":[{"output_tokens":0,"cache_creation":{"by_ttl":{"5m":0}}}],"cost_details":{"cost":0,"is_byok":false}}`, "default", now)
	if err != nil {
		t.Fatal(err)
	}
	event.StructuredUsage = observed.StructuredUsage
	if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{event}); err != nil {
		t.Fatal(err)
	}
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/usage/events?range=1h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d body %s", response.StatusCode, payload)
	}
	var list struct {
		Items []struct {
			ID             int64 `json:"id"`
			FailStatusCode int   `json:"fail_status_code"`
		} `json:"items"`
	}
	if err := json.Unmarshal(payload, &list); err != nil || len(list.Items) != 1 {
		t.Fatalf("list decode: %v %s", err, payload)
	}
	if list.Items[0].FailStatusCode != 502 {
		t.Fatalf("list fail status = %d, want 502", list.Items[0].FailStatusCode)
	}
	if strings.Contains(string(payload), "server_is_overloaded") || strings.Contains(string(payload), "fail_body") ||
		strings.Contains(string(payload), "response_headers") || strings.Contains(string(payload), "access_provider") ||
		strings.Contains(string(payload), "is_native_key") || strings.Contains(string(payload), "structured_usage") || strings.Contains(string(payload), "fail_code") ||
		strings.Contains(string(payload), "upstream_endpoint") || strings.Contains(string(payload), "upstream_origin") || strings.Contains(string(payload), "upstream_transport") {
		t.Fatalf("list leaked detail-only fields: %s", payload)
	}
	response, payload = getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/usage/events/%d", baseURL, list.Items[0].ID))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d body %s", response.StatusCode, payload)
	}
	var detail struct {
		Event struct {
			FailCode          usage.FailureCode             `json:"fail_code"`
			FailStatusCode    int                           `json:"fail_status_code"`
			FailBody          string                        `json:"fail_body"`
			ResponseHeaders   []usage.ResponseHeader        `json:"response_headers"`
			AccessProvider    string                        `json:"access_provider"`
			IsNativeKey       bool                          `json:"is_native_key"`
			StructuredUsage   *usage.StructuredUsageDetails `json:"structured_usage"`
			UpstreamEndpoint  string                        `json:"upstream_endpoint"`
			UpstreamOrigin    string                        `json:"upstream_origin"`
			UpstreamTransport usage.UpstreamTransport       `json:"upstream_transport"`
		} `json:"event"`
	}
	if err := json.Unmarshal(payload, &detail); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(detail.Event.StructuredUsage, event.StructuredUsage) || strings.Contains(string(payload), "fixture-private-evidence") {
		t.Fatalf("unsafe or incomplete structured projection: %s", payload)
	}
	if detail.Event.AccessProvider != "config-inline" || !detail.Event.IsNativeKey {
		t.Fatalf("detail access = (%q, %v), want (config-inline, true)", detail.Event.AccessProvider, detail.Event.IsNativeKey)
	}
	if detail.Event.UpstreamEndpoint != "POST /v1/messages" || detail.Event.UpstreamOrigin != "https://api.anthropic.com" || detail.Event.UpstreamTransport != usage.UpstreamTransportHTTP {
		t.Fatalf("detail upstream target = (%q, %q, %q), want (POST /v1/messages, https://api.anthropic.com, http)",
			detail.Event.UpstreamEndpoint, detail.Event.UpstreamOrigin, detail.Event.UpstreamTransport)
	}
	if detail.Event.FailStatusCode != 502 || detail.Event.FailCode != usage.FailureForceCooldown || detail.Event.FailBody != event.FailBody {
		t.Fatalf("detail failure = %d %q", detail.Event.FailStatusCode, detail.Event.FailBody)
	}
	if len(detail.Event.ResponseHeaders) != 1 || detail.Event.ResponseHeaders[0] != (usage.ResponseHeader{Name: "cf-ray", Value: "fixture-ray-NRT"}) {
		t.Fatalf("detail headers = %v, want the filtered snapshot", detail.Event.ResponseHeaders)
	}
}

func TestUsageEventDetailFailureClassificationAllowlist(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		code usage.FailureCode
		want usage.FailureCode
	}{
		{usage.FailureRequestScoped, usage.FailureRequestScoped},
		{usage.FailureStreamTruncated, usage.FailureStreamTruncated},
		{usage.FailureForceCooldown, usage.FailureForceCooldown},
		{"", ""},
		{"future_classification", ""},
	} {
		row := repository.UsageEventRow{Failed: true, FailCode: test.code, FailStatusCode: 400, FailBody: "request_scoped"}
		detail := projectUsageEventDetail(row, projectUsageEvent(row))
		got, hasCode := detail["fail_code"]
		if hasCode != (test.want != "") || (hasCode && got != test.want) {
			t.Fatalf("project code %q = %v (%v), want %q", test.code, got, hasCode, test.want)
		}
		if detail["fail_status_code"] != 400 || detail["fail_body"] != row.FailBody {
			t.Fatalf("failure evidence changed: %+v", detail)
		}
	}
	if row := (repository.UsageEventRow{FailCode: usage.FailureRequestScoped}); projectUsageEventDetail(row, projectUsageEvent(row))["fail_code"] != nil {
		t.Fatal("success projected a failure code")
	}
}

func TestUsageEventDetailUpstreamTargetProjection(t *testing.T) {
	t.Parallel()
	// Present valid fields are projected on detail and omitted from list.
	present := repository.UsageEventRow{
		UpstreamEndpoint:  "POST /v1/responses",
		UpstreamOrigin:    "https://relay.example.com:8443",
		UpstreamTransport: usage.UpstreamTransportWebsocketRelay,
	}
	detail := projectUsageEventDetail(present, projectUsageEvent(present))
	if detail["upstream_endpoint"] != "POST /v1/responses" ||
		detail["upstream_origin"] != "https://relay.example.com:8443" ||
		detail["upstream_transport"] != usage.UpstreamTransportWebsocketRelay {
		t.Fatalf("present upstream detail projection = %+v", detail)
	}

	// Absent / legacy rows omit all three keys rather than emitting empty strings.
	legacy := projectUsageEventDetail(repository.UsageEventRow{}, projectUsageEvent(repository.UsageEventRow{}))
	for _, key := range []string{"upstream_endpoint", "upstream_origin", "upstream_transport"} {
		if _, exists := legacy[key]; exists {
			t.Fatalf("legacy detail emitted %s: %+v", key, legacy)
		}
	}

	// Projection boundary enforces sanitization even for manually constructed rows.
	unsafe := repository.UsageEventRow{
		UpstreamEndpoint:  "POST /v1/keys/sk-fixture-secret",
		UpstreamOrigin:    "https://user:pass@api.example.com",
		UpstreamTransport: usage.UpstreamTransport("grpc"),
	}
	projectedUnsafe := projectUsageEventDetail(unsafe, projectUsageEvent(unsafe))
	for _, key := range []string{"upstream_endpoint", "upstream_origin", "upstream_transport"} {
		if _, exists := projectedUnsafe[key]; exists {
			t.Fatalf("unsafe row projected %s: %+v", key, projectedUnsafe)
		}
	}
}

func TestUsageEventRequestLogRejectsTraversalIDs(t *testing.T) {
	t.Parallel()
	client, baseURL, _ := startDashboardTestServer(t, nil)
	// The path parameter is numeric, so a traversal payload cannot even route
	// here; and an unknown id must not reach CPA with a fabricated path.
	for _, raw := range []string{"..%2F..%2Fetc%2Fpasswd", "1/../../etc", "0", "-1", "abc"} {
		response, payload := getJSON(t, client, baseURL+"/omc/api/v1/usage/events/"+raw+"/request-log")
		if response.StatusCode == http.StatusOK {
			t.Fatalf("traversal id %q was served: %s", raw, payload)
		}
	}
}

func TestUsageFacetsListOnlyPresentValues(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()
	event := eventFor("f1", now.Add(-time.Minute), usage.TokenStats{TotalTokens: 1}, false)
	event.APIGroupLabel = "api_key"
	event.APIKeyMask = "sk-12345••••••••7890"
	seedEvents(t, repo, now, []repository.UsageDecoded{{Event: event}})
	response, payload := getJSON(t, client, baseURL+"/omc/api/v1/usage/facets?preset=24h")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d body %s", response.StatusCode, payload)
	}
	var body struct {
		Facets repository.UsageFacets `json:"facets"`
	}
	if err := json.Unmarshal(payload, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Facets.Models) != 1 || body.Facets.Models[0].Value != "gemini-2.5-pro" {
		t.Fatalf("models facet wrong: %#v", body.Facets.Models)
	}
	if body.Facets.Models[0].Requests != 1 {
		t.Fatalf("facet count wrong: %#v", body.Facets.Models[0])
	}
	// The caller-key facet is what the filter dropdown lists, so it must carry
	// the display mask instead of the stored group fingerprint.
	if len(body.Facets.APIGroupKey) != 1 || body.Facets.APIGroupKey[0].Mask != "sk-12345••••••••7890" {
		t.Fatalf("api key facet mask wrong: %#v", body.Facets.APIGroupKey)
	}
	if strings.Contains(body.Facets.APIGroupKey[0].Value, "sk-12345") {
		t.Fatalf("facet value must stay the stored identity: %#v", body.Facets.APIGroupKey[0])
	}
	// Empty dimensions must be present as empty arrays, not null.
	encoded := string(payload)
	if !strings.Contains(encoded, `"executors":[]`) {
		t.Fatalf("empty facet must serialise as []: %s", encoded)
	}
}

func TestUsageEndpointsRequireSession(t *testing.T) {
	t.Parallel()
	_, baseURL, _ := startDashboardTestServer(t, nil)
	for _, path := range []string{
		"/omc/api/v1/management/dashboard",
		"/omc/api/v1/management/dashboard/tail",
		"/omc/api/v1/management/logs",
		"/omc/api/v1/management/logs/status",
		"/omc/api/v1/management/request-error-logs",
		"/omc/api/v1/preferences",
		"/omc/api/v1/usage/events",
		"/omc/api/v1/usage/facets",
		"/omc/api/v1/usage/ingest-status",
		"/omc/api/v1/usage/events/1",
		// Reading the raw configuration source is the most sensitive config action
		// and no longer asks for the management key a second time, so the session
		// check is the boundary that has to hold.
		"/omc/api/v1/management/config/source",
	} {
		response, err := http.Get(baseURL + path)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s unauthenticated status = %d", path, response.StatusCode)
		}
	}
}

func TestSanitizeLogNameCannotBreakHeader(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`a"b`, "x\r\nY: z", "../../etc/passwd", "   ", "🙂🙂", strings.Repeat("a", 300)} {
		name := sanitizeLogName(raw)
		if strings.ContainsAny(name, "\r\n\"") {
			t.Fatalf("unsafe log name %q from %q", name, raw)
		}
		if !strings.HasSuffix(name, ".log") {
			t.Fatalf("log name lost extension: %q", name)
		}
		if len(name) > 90 {
			t.Fatalf("log name too long: %d", len(name))
		}
	}
}

// The drawer's Client IP names the caller. Behind the tunnel the stored peer is the
// connector's loopback, and a record written before the gateway resolved forwarded
// headers carries the caller only in the chain, so the detail view reads the last hop
// when the chain was not truncated at ingestion. A peer the gateway accepted directly
// is the caller already and stays untouched, and an absent address stays JSON null.
func TestUsageEventDetailNamesTheCallerBehindTheTunnel(t *testing.T) {
	t.Parallel()
	client, baseURL, repo := startDashboardTestServer(t, nil)
	now := time.Now().UTC()

	connectorPeer, forwarded := "127.0.0.1", "203.0.113.7, 198.51.100.9"
	behindTunnel := eventFor("caller-tunnel", now.Add(-time.Minute), usage.TokenStats{TotalTokens: 3}, false)
	behindTunnel.ClientIP = &connectorPeer
	behindTunnel.XForwardedFor = &forwarded

	directPeer, directForwarded := "203.0.113.50", "203.0.113.7"
	direct := eventFor("caller-direct", now.Add(-2*time.Minute), usage.TokenStats{TotalTokens: 3}, false)
	direct.ClientIP = &directPeer
	direct.XForwardedFor = &directForwarded

	oversizedHops := make([]string, security.MaxForwardedForHops+1)
	for index := 0; index < security.MaxForwardedForHops; index++ {
		oversizedHops[index] = "198.51.100.9"
	}
	oversizedHops[security.MaxForwardedForHops] = "203.0.113.7"
	oversizedChain := strings.Join(oversizedHops, ", ")

	truncatedRaw, err := json.Marshal(map[string]any{
		"request_id":      "caller-truncated",
		"timestamp":       now.Add(-3 * time.Minute),
		"provider":        "openai",
		"model":           "gpt-4.1",
		"client_ip":       "127.0.0.1",
		"x_forwarded_for": oversizedChain,
		"tokens":          map[string]any{"total_tokens": 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	truncatedEvent, err := usage.DecodeEvent(string(truncatedRaw), "default", now)
	if err != nil {
		t.Fatalf("decode truncated-chain event: %v", err)
	}

	resolvedRaw, err := json.Marshal(map[string]any{
		"request_id":         "caller-resolved",
		"timestamp":          now.Add(-4 * time.Minute),
		"provider":           "openai",
		"model":              "gpt-4.1",
		"client_ip":          "127.0.0.1",
		"resolved_client_ip": "203.0.113.7",
		"x_forwarded_for":    oversizedChain,
		"tokens":             map[string]any{"total_tokens": 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	resolvedEvent, err := usage.DecodeEvent(string(resolvedRaw), "default", now)
	if err != nil {
		t.Fatalf("decode resolved-ip event: %v", err)
	}

	missingAddress := eventFor("caller-missing", now.Add(-5*time.Minute), usage.TokenStats{TotalTokens: 3}, false)

	seedEvents(t, repo, now, []repository.UsageDecoded{
		{Event: behindTunnel},
		{Event: direct},
		{Event: truncatedEvent},
		{Event: resolvedEvent},
		{Event: missingAddress},
	})
	page, err := repo.ListUsageEvents(context.Background(), repository.UsageEventFilter{
		InstanceID: "default", FromMS: now.Add(-time.Hour).UnixMilli(), ToMS: now.UnixMilli(),
	})
	if err != nil {
		t.Fatalf("seed listing failed: %v", err)
	}
	ids := make(map[string]int64, len(page.Items))
	for _, item := range page.Items {
		ids[item.EventKey] = item.ID
	}

	for _, test := range []struct {
		eventKey   string
		wantClient any
		wantHops   int
	}{
		{"caller-tunnel", "198.51.100.9", 2},
		{"caller-direct", directPeer, 1},
		{"caller-truncated", "127.0.0.1", security.MaxForwardedForHops},
		{"caller-resolved", "203.0.113.7", security.MaxForwardedForHops},
		{"caller-missing", nil, 0},
	} {
		response, payload := getJSON(t, client, fmt.Sprintf("%s/omc/api/v1/usage/events/%d", baseURL, ids[test.eventKey]))
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d body %s", test.eventKey, response.StatusCode, payload)
		}
		var detail struct {
			Event map[string]any `json:"event"`
		}
		if err := json.Unmarshal(payload, &detail); err != nil {
			t.Fatal(err)
		}
		gotClient, present := detail.Event["client_ip"]
		if !present {
			t.Fatalf("%s: response missing client_ip key: %s", test.eventKey, payload)
		}
		if gotClient != test.wantClient {
			t.Fatalf("%s: client_ip = %#v, want %#v", test.eventKey, gotClient, test.wantClient)
		}
		if test.wantHops > 0 {
			gotChain, _ := detail.Event["x_forwarded_for"].(string)
			if hops := strings.Split(gotChain, ","); len(hops) != test.wantHops {
				t.Fatalf("%s: stored x_forwarded_for has %d hops (%q), want %d", test.eventKey, len(hops), gotChain, test.wantHops)
			}
		}
	}
}
