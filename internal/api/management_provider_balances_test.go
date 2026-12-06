package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/outbound"
	"github.com/oh-my-cpa/oh-my-cpa/internal/providerid"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (fn roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func jsonHTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestDeepSeekHolidaysCoverDisabledProviders(t *testing.T) {
	fixture := newProviderTestFixture(t)
	fixture.handler.nowFn = func() time.Time { return time.Date(2026, time.December, 31, 10, 0, 0, 0, time.UTC) }

	calendars := fixture.handler.deepSeekHolidays([]balanceProviderTarget{{
		spec:     providerid.Spec{ID: providerid.IDDeepSeek},
		disabled: true,
	}})
	if len(calendars) != 2 || calendars[1].Year != 2027 {
		t.Fatalf("expected the disabled DeepSeek row to keep its pricing calendars, got %+v", calendars)
	}
}

func TestProviderBalancesListRefreshAndCache(t *testing.T) {
	fixture := newProviderTestFixture(t)
	fixture.handler.nowFn = func() time.Time { return time.Date(2026, time.December, 31, 10, 0, 0, 0, time.UTC) }

	const (
		deepSeekKey        = "deepseek-fixture-token-alpha"
		openRouterKey      = "openrouter-fixture-token-alpha"
		openRouterMgmtKey  = "openrouter-fixture-token-admin"
		deepSeekRotatedKey = "deepseek-fixture-token-rotated"
		openRouterID       = "openai-compat-2"
	)

	fixture.state.mu.Lock()
	fixture.state.oaiProviders = append(fixture.state.oaiProviders,
		map[string]any{
			"name":     "Official DeepSeek",
			"base-url": "https://api.deepseek.com/v1",
			"disabled": false,
			"api-key-entries": []map[string]any{
				{"api-key": deepSeekKey},
			},
			"models": []map[string]string{{"name": "deepseek-chat"}},
		},
		map[string]any{
			"name":     "Official OpenRouter",
			"base-url": "https://openrouter.ai/api/v1",
			"disabled": false,
			"api-key-entries": []map[string]any{
				{"api-key": openRouterKey},
			},
			"models": []map[string]string{{"name": "openai/gpt-5"}},
		},
	)
	fixture.state.mu.Unlock()

	var (
		mu       sync.Mutex
		requests []string
	)
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		requests = append(requests, req.Method+" "+req.URL.String()+" auth="+req.Header.Get("Authorization"))
		mu.Unlock()

		switch req.URL.String() {
		case deepSeekBalanceEndpoint:
			return jsonHTTPResponse(http.StatusOK, `{
				"is_available": true,
				"balance_infos": [
					{"currency": "CNY", "total_balance": "110.00", "granted_balance": "10.00", "topped_up_balance": "100.00"}
				]
			}`), nil
		case openRouterCreditsURL:
			if req.Header.Get("Authorization") != "Bearer "+openRouterMgmtKey {
				return jsonHTTPResponse(http.StatusForbidden, `{"error":{"code":403,"message":"Only management keys can perform this operation"}}`), nil
			}
			return jsonHTTPResponse(http.StatusOK, `{"data": {"total_credits": 100.5, "total_usage": 25.75}}`), nil
		default:
			t.Errorf("unexpected upstream request URL: %s", req.URL.String())
			return nil, fmt.Errorf("unexpected upstream request URL: %s", req.URL.String())
		}
	})

	listBalances := func(label string) ProviderBalancesResponseDTO {
		t.Helper()
		resp, rawBody := doJSON(t, fixture.client, http.MethodGet, fixture.baseURL+providersEndpoint+"/balances", "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s GET /balances status = %d body=%s", label, resp.StatusCode, rawBody)
		}
		var out ProviderBalancesResponseDTO
		if err := json.Unmarshal([]byte(rawBody), &out); err != nil {
			t.Fatalf("%s decode balances: %v", label, err)
		}
		return out
	}
	saveBalanceKey := func(value string) {
		t.Helper()
		body := fmt.Sprintf(`{"family":"openai-compatibility","name":"Official OpenRouter","base_url":"https://openrouter.ai/api/v1","balance_key":%q}`, value)
		resp, rawBody := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/"+openRouterID, body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("save balance key status = %d body=%s", resp.StatusCode, rawBody)
		}
	}

	// 1. Without a management key OpenRouter has no balance; DeepSeek is listed unfetched, offline.
	initial := listBalances("initial")
	if len(initial.Providers) != 1 || initial.Providers[0].OfficialProvider != "deepseek" || initial.Providers[0].Keys[0].Status != "unfetched" {
		t.Fatalf("expected only an unfetched DeepSeek entry, got %+v", initial.Providers)
	}
	if len(initial.DeepSeekHolidays) != 2 || initial.DeepSeekHolidays[1].Year != 2027 || !slices.Contains(initial.DeepSeekHolidays[1].OffDays, "2027-01-01") {
		t.Fatalf("expected the upcoming Beijing-year holiday calendar in the cached response, got %+v", initial.DeepSeekHolidays)
	}
	if len(requests) != 0 {
		t.Fatalf("GET /balances must not perform outbound calls, got %v", requests)
	}

	// 2. A saved management key is sealed in Oh My CPA, reported only as configured and masked,
	// and never written into CPA's provider config.
	saveBalanceKey(openRouterMgmtKey)
	revealed := websiteOfProvider(t, fixture.client, fixture.baseURL, openRouterID)
	if !revealed.BalanceKeyConfigured {
		t.Fatalf("expected balance key configured after save, got %+v", revealed)
	}
	resp, rawBody := doJSON(t, fixture.client, http.MethodGet, fixture.baseURL+providersEndpoint+"?include_keys=true", "")
	if resp.StatusCode != http.StatusOK || strings.Contains(string(rawBody), openRouterMgmtKey) || !strings.Contains(string(rawBody), `"balance_key_mask"`) {
		t.Fatalf("key-management list must mask the balance key: status=%d body=%s", resp.StatusCode, rawBody)
	}
	fixture.state.mu.Lock()
	cpaEntry := fmt.Sprint(fixture.state.oaiProviders[2])
	fixture.state.mu.Unlock()
	if strings.Contains(cpaEntry, openRouterMgmtKey) {
		t.Fatalf("balance key leaked into CPA config: %s", cpaEntry)
	}
	sealed, _, err := fixture.handler.repo.GetPreference(context.Background(), repository.PreferenceProviderBalanceKeys)
	if err != nil || sealed == "" || strings.Contains(sealed, openRouterMgmtKey) {
		t.Fatalf("balance key must be stored sealed: err=%v stored=%q", err, sealed)
	}
	withKey := listBalances("with key")
	if len(withKey.Providers) != 2 || withKey.Providers[1].ProviderID != openRouterID || len(withKey.Providers[1].Keys) != 1 || withKey.Providers[1].Keys[0].Status != "unfetched" {
		t.Fatalf("expected an unfetched OpenRouter entry once its key is stored, got %+v", withKey.Providers)
	}

	// 3. POST /balances/refresh reads DeepSeek with its API key and OpenRouter's credits with the
	// management key alone.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /balances/refresh status = %d body=%s", resp.StatusCode, rawBody)
	}
	var refreshed ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &refreshed); err != nil {
		t.Fatalf("decode refreshed balances: %v", err)
	}
	dsKey := refreshed.Providers[0].Keys[0]
	if dsKey.Status != "ok" || dsKey.DeepSeek == nil || !dsKey.DeepSeek.IsAvailable || dsKey.DeepSeek.Balances[0].TotalBalance != "110.00" {
		t.Fatalf("unexpected deepseek reading: %+v", dsKey)
	}
	orKey := refreshed.Providers[1].Keys[0]
	if orKey.Status != "ok" || orKey.OpenRouter == nil || orKey.OpenRouter.TotalCredits != 100.5 || orKey.OpenRouter.RemainingCredits != 74.75 {
		t.Fatalf("unexpected openrouter credits reading: %+v", orKey)
	}
	for _, secret := range []string{deepSeekKey, openRouterKey, openRouterMgmtKey} {
		if strings.Contains(string(rawBody), secret) {
			t.Fatalf("balance response leaked raw key %q: %s", secret, rawBody)
		}
	}
	mu.Lock()
	for _, line := range requests {
		if strings.Contains(line, openRouterKey) {
			t.Fatalf("an OpenRouter API key must never be sent for a balance read: %s", line)
		}
	}
	callsAfterRefresh := len(requests)
	mu.Unlock()

	// 4. A subsequent GET /balances reads the SQLite cache without hitting upstream again.
	cached := listBalances("cached")
	if cached.Providers[0].Keys[0].Status != "ok" || cached.Providers[1].Keys[0].OpenRouter == nil || cached.Providers[1].Keys[0].OpenRouter.RemainingCredits != 74.75 {
		t.Fatalf("cached balances mismatch: %+v", cached.Providers)
	}
	mu.Lock()
	callsAfterCachedGet := len(requests)
	mu.Unlock()
	if callsAfterCachedGet != callsAfterRefresh {
		t.Fatalf("cached GET /balances triggered outbound requests: before=%d after=%d", callsAfterRefresh, callsAfterCachedGet)
	}

	// 5. Rotating the DeepSeek key misses the old fingerprint and resets that key to unfetched.
	fixture.state.mu.Lock()
	fixture.state.oaiProviders[1]["api-key-entries"] = []map[string]any{
		{"api-key": deepSeekRotatedKey},
	}
	fixture.state.mu.Unlock()
	if rotated := listBalances("rotated"); rotated.Providers[0].Keys[0].Status != "unfetched" {
		t.Fatalf("expected rotated key to become unfetched, got %+v", rotated.Providers[0].Keys[0])
	}

	// 6. A save that moves the row off OpenRouter clears its management key even when the
	// client never mentions the field, and a key for such an endpoint is refused.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/"+openRouterID,
		`{"family":"openai-compatibility","name":"Official OpenRouter","base_url":"https://relay.example.test/v1","balance_key":"sk-or-v1-elsewhere"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for a balance key on a relay endpoint, got %d (%s)", resp.StatusCode, rawBody)
	}
	resp, rawBody = doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/"+openRouterID,
		`{"family":"openai-compatibility","name":"Official OpenRouter","base_url":"https://relay.example.test/v1"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("move off OpenRouter status = %d body=%s", resp.StatusCode, rawBody)
	}
	if websiteOfProvider(t, fixture.client, fixture.baseURL, openRouterID).BalanceKeyConfigured {
		t.Fatal("moving off OpenRouter must clear the stored balance key")
	}
	saveBalanceKey(openRouterMgmtKey)
	if !websiteOfProvider(t, fixture.client, fixture.baseURL, openRouterID).BalanceKeyConfigured {
		t.Fatal("expected the balance key stored again on the OpenRouter endpoint")
	}

	// 7. Clearing the management key turns OpenRouter's balance off again.
	saveBalanceKey("")
	if cleared := listBalances("cleared"); len(cleared.Providers) != 1 || cleared.Providers[0].OfficialProvider != "deepseek" {
		t.Fatalf("expected OpenRouter to leave the balance list once its key is cleared, got %+v", cleared.Providers)
	}
	if websiteOfProvider(t, fixture.client, fixture.baseURL, openRouterID).BalanceKeyConfigured {
		t.Fatal("cleared balance key still reported as configured")
	}
}

func TestProviderBalancesScheduledRefreshSharesQuotaInterval(t *testing.T) {
	fixture := newProviderTestFixture(t)
	handler := fixture.handler
	ctx := t.Context()
	unsavedAttempts := make(map[string]int64)
	var elapsedMS atomic.Int64
	start := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	handler.nowFn = func() time.Time { return start.Add(time.Duration(elapsedMS.Load()) * time.Millisecond) }

	connection := func(name, baseURL string, disabled bool, keys ...string) map[string]any {
		entries := make([]map[string]string, 0, len(keys))
		for _, key := range keys {
			entries = append(entries, map[string]string{"api-key": key})
		}
		return map[string]any{"name": name, "base-url": baseURL, "disabled": disabled, "api-key-entries": entries}
	}
	fixture.state.mu.Lock()
	fixture.state.oaiProviders = []map[string]any{
		connection("DeepSeek", "https://api.deepseek.com/v1", false, "ds-active-a", "ds-active-b"),
		connection("OpenCode Go", "https://opencode.ai/zen/go/v1", false, "oc-active"),
		connection("OpenRouter", "https://openrouter.ai/api/v1", false, "or-inference"),
		connection("Disabled", "https://api.deepseek.com/v1", true, "ds-disabled"),
		connection("OpenCode Zen", "https://opencode.ai/zen/v1", false, "oc-zen"),
	}
	fixture.state.mu.Unlock()

	var mu sync.Mutex
	var seen []string
	handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		key := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		seen = append(seen, key)
		mu.Unlock()
		switch req.URL.String() {
		case deepSeekBalanceEndpoint:
			return jsonHTTPResponse(http.StatusOK, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"11","granted_balance":"1","topped_up_balance":"10"}]}`), nil
		case openCodeGoUsageURL:
			return jsonHTTPResponse(http.StatusServiceUnavailable, `{}`), nil
		case openRouterCreditsURL:
			return jsonHTTPResponse(http.StatusOK, `{"data":{"total_credits":20,"total_usage":7}}`), nil
		default:
			return nil, fmt.Errorf("unexpected provider endpoint %s", req.URL)
		}
	})
	checkRound := func(elapsed time.Duration, want ...string) {
		t.Helper()
		elapsedMS.Store(elapsed.Milliseconds())
		seen = nil
		if err := handler.runProviderBalanceAutoRefreshRound(ctx, unsavedAttempts); err != nil {
			t.Fatal(err)
		}
		slices.Sort(seen)
		if !slices.Equal(seen, want) {
			t.Fatalf("outbound keys after %s = %v, want %v", elapsed, seen, want)
		}
	}

	setAutoRefreshPolicy(t, handler, `{"interval_minutes":0,"refresh_on_reset":true}`)
	checkRound(0)
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":10,"refresh_on_reset":false}`)
	if _, err := handler.repo.SQL().ExecContext(ctx, `CREATE TRIGGER reject_balance_audit BEFORE INSERT ON audit_events
		WHEN NEW.action = 'provider.balance_check' AND NEW.result = 'attempt'
		BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err := handler.runProviderBalanceAutoRefreshRound(ctx, unsavedAttempts); err == nil || len(seen) != 0 {
		t.Fatalf("failed audit must block scheduled balance requests: err=%v calls=%d", err, len(seen))
	}
	if _, err := handler.repo.SQL().ExecContext(ctx, `DROP TRIGGER reject_balance_audit`); err != nil {
		t.Fatal(err)
	}
	checkRound(time.Minute, "ds-active-a", "ds-active-b", "oc-active")
	checkRound(6 * time.Minute)

	// A newly configured OpenRouter account key is fetched on the next tick. Its inference key
	// cannot substitute for it, and the other connections (including a failed read) are still fresh.
	body := `{"family":"openai-compatibility","name":"OpenRouter","base_url":"https://openrouter.ai/api/v1","balance_key":"or-management"}`
	response, raw := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/openai-compat-2", body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("save OpenRouter balance key = %d: %s", response.StatusCode, raw)
	}
	checkRound(7*time.Minute, "or-management")

	// A targeted manual check updates the same cache and postpones only that key's scheduled read.
	elapsedMS.Store((8 * time.Minute).Milliseconds())
	response, raw = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{"provider_id":"openai-compat-0","key_index":0}`)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("manual refresh = %d: %s", response.StatusCode, raw)
	}

	// Shortening the interval is honored without restarting the worker.
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":5,"refresh_on_reset":false}`)
	checkRound(9*time.Minute, "ds-active-b", "oc-active")
	checkRound(12*time.Minute, "or-management")

	response, raw = doJSON(t, fixture.client, http.MethodGet, fixture.baseURL+providersEndpoint+"/balances", "")
	var balances ProviderBalancesResponseDTO
	if response.StatusCode != http.StatusOK || json.Unmarshal([]byte(raw), &balances) != nil || len(balances.Providers) != 3 {
		t.Fatalf("cached provider balances = %d: %s", response.StatusCode, raw)
	}
	for _, provider := range balances.Providers {
		switch provider.OfficialProvider {
		case "deepseek":
			if len(provider.Keys) != 2 || provider.Keys[0].ObservedAtMS != start.Add(8*time.Minute).UnixMilli() || provider.Keys[1].ObservedAtMS != start.Add(9*time.Minute).UnixMilli() {
				t.Fatalf("incorrect per-key observations: %+v", provider.Keys)
			}
		case "opencode":
			if provider.Keys[0].Status != "error" || provider.Keys[0].HTTPStatus != http.StatusServiceUnavailable {
				t.Fatalf("failed scheduled checks should be visible in the cached reading: %+v", provider.Keys)
			}
		case "openrouter":
			if credits := provider.Keys[0].OpenRouter; credits == nil || credits.RemainingCredits != 13 {
				t.Fatalf("scheduled credits not cached: %+v", provider.Keys)
			}
		}
	}

	setAutoRefreshPolicy(t, handler, `{"interval_minutes":0,"refresh_on_reset":true}`)
	checkRound(time.Hour)
}

func TestProviderBalancesScheduledRefreshBacksOffAfterCacheWriteFailure(t *testing.T) {
	fixture := newProviderTestFixture(t)
	handler := fixture.handler
	ctx := t.Context()
	unsavedAttempts := make(map[string]int64)
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	handler.nowFn = func() time.Time { return now }
	fixture.state.mu.Lock()
	fixture.state.oaiProviders = []map[string]any{{
		"name": "DeepSeek", "base-url": "https://api.deepseek.com/v1", "api-keys": []string{"ds-active"},
	}}
	fixture.state.mu.Unlock()
	var calls atomic.Int32
	handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		return jsonHTTPResponse(http.StatusServiceUnavailable, `{}`), nil
	})
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":10,"refresh_on_reset":false}`)
	if _, err := handler.repo.SQL().ExecContext(ctx, `CREATE TRIGGER reject_balance_cache BEFORE INSERT ON ui_preferences
		WHEN NEW.pref_key = 'omc_provider_balances' BEGIN SELECT RAISE(ABORT, 'cache unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err := handler.runProviderBalanceAutoRefreshRound(ctx, unsavedAttempts); err == nil || calls.Load() != 1 {
		t.Fatalf("expected a failed cache write after one attempt: calls=%d, err=%v", calls.Load(), err)
	}
	if _, err := handler.repo.SQL().ExecContext(ctx, `DROP TRIGGER reject_balance_cache`); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err := handler.runProviderBalanceAutoRefreshRound(ctx, unsavedAttempts); err != nil || calls.Load() != 1 {
		t.Fatalf("cache write failure must not trigger another request next tick: calls=%d, err=%v", calls.Load(), err)
	}
	now = now.Add(9 * time.Minute)
	if err := handler.runProviderBalanceAutoRefreshRound(ctx, unsavedAttempts); err != nil || calls.Load() != 2 {
		t.Fatalf("expected a retry at the configured interval: calls=%d, err=%v", calls.Load(), err)
	}
}

func TestProviderBalancesErrorRedactionAndDraftValidation(t *testing.T) {
	fixture := newProviderTestFixture(t)
	const (
		secretKey   = "deepseek-secret-echoed-by-upstream-9999"
		privateNote = "private-account-holder@corp.example"
	)

	var transportCalls atomic.Int32
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		transportCalls.Add(1)
		return jsonHTTPResponse(http.StatusUnauthorized, `{"error":{"message":"invalid token: `+secretKey+` (`+privateNote+`)"}}`), nil
	})

	// Non-official URL is rejected before any outbound request.
	resp, rawBody := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"base_url": "https://relay.example.test/v1",
		"api_key": "`+secretKey+`"
	}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-official base_url, got %d (%s)", resp.StatusCode, rawBody)
	}
	if calls := transportCalls.Load(); calls != 0 {
		t.Fatalf("expected 0 outbound calls for rejected draft base_url, got %d", calls)
	}

	// Draft check must not reflect an unvalidated caller-supplied provider_id.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"provider_id": "caller-secret-provider-id",
		"base_url": "https://api.deepseek.com/v1",
		"api_key": "`+secretKey+`"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with per-key error for draft check, got %d (%s)", resp.StatusCode, rawBody)
	}
	if calls := transportCalls.Load(); calls != 1 {
		t.Fatalf("expected 1 outbound call for official draft check, got %d", calls)
	}
	if strings.Contains(string(rawBody), secretKey) || strings.Contains(string(rawBody), privateNote) || strings.Contains(string(rawBody), "caller-secret-provider-id") {
		t.Fatalf("draft balance response leaked upstream text or unvalidated provider_id: %s", rawBody)
	}
	var draftResp ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &draftResp); err != nil {
		t.Fatalf("decode draft response: %v", err)
	}
	if len(draftResp.Providers) != 1 || len(draftResp.Providers[0].Keys) != 1 {
		t.Fatalf("unexpected draft provider/keys count: %+v", draftResp)
	}
	gotKey := draftResp.Providers[0].Keys[0]
	if gotKey.Status != "error" || gotKey.HTTPStatus != http.StatusUnauthorized || gotKey.Error != "HTTP 401: unauthorized" {
		t.Fatalf("expected fixed 401 diagnostic, got %+v", gotKey)
	}
}

func TestProviderBalancesUpstreamValidationAndTransportDiagnostic(t *testing.T) {
	fixture := newProviderTestFixture(t)
	const secretKey = "openrouter-fixture-validation-key"

	// Invalid DeepSeek currency/amount payloads must be rejected and never returned/cached.
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusOK, `{
			"is_available": true,
			"balance_infos": [
				{"currency": "CNY injected", "total_balance": "110.00", "granted_balance": "0.00", "topped_up_balance": "110.00"}
			]
		}`), nil
	})
	resp, rawBody := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"base_url": "https://api.deepseek.com/v1",
		"api_key": "`+secretKey+`"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST invalid deepseek payload status = %d body=%s", resp.StatusCode, rawBody)
	}
	var dsOut ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &dsOut); err != nil {
		t.Fatalf("decode ds invalid payload response: %v", err)
	}
	if dsOut.Providers[0].Keys[0].Status != "error" || dsOut.Providers[0].Keys[0].DeepSeek != nil {
		t.Fatalf("expected rejected invalid deepseek payload, got %+v", dsOut.Providers[0].Keys[0])
	}

	// A draft OpenRouter check needs the management key; API keys cannot read its credits.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"base_url": "https://openrouter.ai/api/v1",
		"api_key": "`+secretKey+`"
	}`)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(rawBody), "balance_key_required") {
		t.Fatalf("expected 400 balance_key_required for an OpenRouter draft without a management key, got %d (%s)", resp.StatusCode, rawBody)
	}
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"base_url": "https://api.deepseek.com/v1",
		"api_key": "`+secretKey+`",
		"balance_key": "`+secretKey+`"
	}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for a balance_key on DeepSeek, got %d (%s)", resp.StatusCode, rawBody)
	}

	for _, body := range []string{
		`{"base_url": "https://openrouter.ai/api/v1", "balance_key": "` + secretKey + `", "api_key": "sk-or-v1-inference"}`,
		`{"base_url": "https://openrouter.ai/api/v1", "balance_key": "` + secretKey + `", "keys": [{"api_key": "sk-or-v1-inference"}]}`,
	} {
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for inference keys on an OpenRouter draft, got %d (%s)", resp.StatusCode, rawBody)
		}
	}

	// Finite totals whose difference overflows are refused rather than sent as a non-finite figure.
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusOK, `{"data": {"total_credits": 1e308, "total_usage": -1e308}}`), nil
	})
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"base_url": "https://openrouter.ai/api/v1",
		"balance_key": "`+secretKey+`"
	}`)
	var overflowOR ProviderBalancesResponseDTO
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(rawBody), &overflowOR) != nil ||
		overflowOR.Providers[0].Keys[0].Status != "error" || overflowOR.Providers[0].Keys[0].OpenRouter != nil {
		t.Fatalf("expected an overflowing credits reading to be refused, got %d (%s)", resp.StatusCode, rawBody)
	}

	// An incomplete credits reading ({"data":{}}) must be rejected rather than reported as zero.
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != openRouterCreditsURL {
			t.Errorf("unexpected upstream request URL: %s", req.URL.String())
		}
		return jsonHTTPResponse(http.StatusOK, `{"data": {}}`), nil
	})
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"base_url": "https://openrouter.ai/api/v1",
		"balance_key": "`+secretKey+`"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST incomplete openrouter credits status = %d body=%s", resp.StatusCode, rawBody)
	}
	var incompleteOR ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &incompleteOR); err != nil {
		t.Fatalf("decode incomplete openrouter response: %v", err)
	}
	if got := incompleteOR.Providers[0].Keys[0]; got.Status != "error" || got.OpenRouter != nil || strings.Contains(string(rawBody), secretKey) {
		t.Fatalf("expected rejected incomplete credits reading without the key, got %+v (%s)", got, rawBody)
	}

	// An ordinary API key entered as the management key is refused by OpenRouter with 403.
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusForbidden, `{"error":{"code":403,"message":"Only management keys can perform this operation"}}`), nil
	})
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"base_url": "https://openrouter.ai/api/v1",
		"balance_key": "`+secretKey+`"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST forbidden openrouter credits status = %d body=%s", resp.StatusCode, rawBody)
	}
	var forbiddenOR ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &forbiddenOR); err != nil {
		t.Fatalf("decode forbidden openrouter response: %v", err)
	}
	if got := forbiddenOR.Providers[0].Keys[0]; got.Status != "error" || got.HTTPStatus != http.StatusForbidden || got.Error != "HTTP 403: forbidden" {
		t.Fatalf("expected fixed 403 diagnostic, got %+v", got)
	}

	const sensitiveTransportText = "proxy dial tcp 10.9.8.7:8888: user:secret-pass rejected"
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return nil, errors.New(sensitiveTransportText)
	})
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"base_url": "https://api.deepseek.com/v1",
		"api_key": "`+secretKey+`"
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST transport failure status = %d body=%s", resp.StatusCode, rawBody)
	}
	if strings.Contains(string(rawBody), sensitiveTransportText) {
		t.Fatalf("transport error leaked raw diagnostic: %s", rawBody)
	}
	var errOut ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &errOut); err != nil {
		t.Fatalf("decode transport failure response: %v", err)
	}
	if errOut.Providers[0].Keys[0].Error != "upstream balance request failed" {
		t.Fatalf("expected fixed transport diagnostic, got %q", errOut.Providers[0].Keys[0].Error)
	}
}

func TestProviderBalancesOpenCodeGoUsage(t *testing.T) {
	fixture := newProviderTestFixture(t)
	const (
		goKey  = "opencode-go-fixture-key-alpha"
		zenKey = "opencode-zen-fixture-key-alpha"
	)
	fixture.state.mu.Lock()
	fixture.state.oaiProviders = append(fixture.state.oaiProviders,
		map[string]any{
			"name":            "OpenCode Go",
			"base-url":        "https://opencode.ai/zen/go/v1",
			"api-key-entries": []map[string]any{{"api-key": goKey}},
			"models":          []map[string]string{{"name": "kimi-k3"}},
		},
		map[string]any{
			"name":            "OpenCode Zen",
			"base-url":        "https://opencode.ai/zen/v1",
			"api-key-entries": []map[string]any{{"api-key": zenKey}},
			"models":          []map[string]string{{"name": "kimi-k3"}},
		},
	)
	fixture.state.mu.Unlock()

	var calls atomic.Int32
	usageBody := `{"usage": {
		"rolling": {"status": "ok", "percent": 30, "resetsAt": "2026-11-21T15:00:00.000Z"},
		"weekly": {"status": "rate-limited", "percent": 100, "resetsAt": "2026-11-23T00:00:00.000Z"},
		"monthly": {"status": "ok", "percent": 49.6, "resetsAt": "2026-12-01T00:00:00.000Z"}
	}}`
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.URL.String() != openCodeGoUsageURL || req.Header.Get("Authorization") != "Bearer "+goKey {
			t.Errorf("unexpected usage request %s auth=%q", req.URL, req.Header.Get("Authorization"))
			return jsonHTTPResponse(http.StatusUnauthorized, `{}`), nil
		}
		return jsonHTTPResponse(http.StatusOK, usageBody), nil
	})

	// Only the Go lane is a usage target; the Zen lane on the same host is not.
	resp, rawBody := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh status = %d body=%s", resp.StatusCode, rawBody)
	}
	var refreshed ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &refreshed); err != nil {
		t.Fatalf("decode refresh: %v", err)
	}
	if len(refreshed.Providers) != 1 || refreshed.Providers[0].OfficialProvider != "opencode" || calls.Load() != 1 {
		t.Fatalf("expected one OpenCode Go target read once, got %+v (calls=%d)", refreshed.Providers, calls.Load())
	}
	got := refreshed.Providers[0].Keys[0]
	want := OpenCodeGoUsageDTO{
		Rolling: OpenCodeGoMeterDTO{UsedPercent: 30, ResetsAtMS: time.Date(2026, 11, 21, 15, 0, 0, 0, time.UTC).UnixMilli()},
		Weekly:  OpenCodeGoMeterDTO{UsedPercent: 100, IsLimited: true, ResetsAtMS: time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC).UnixMilli()},
		Monthly: OpenCodeGoMeterDTO{UsedPercent: 50, ResetsAtMS: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli()},
	}
	if got.Status != "ok" || got.OpenCodeGo == nil || *got.OpenCodeGo != want || strings.Contains(string(rawBody), goKey) {
		t.Fatalf("unexpected OpenCode Go reading: %+v (%s)", got, rawBody)
	}

	// The cached list serves the reading without another request.
	resp, rawBody = doJSON(t, fixture.client, http.MethodGet, fixture.baseURL+providersEndpoint+"/balances", "")
	var cached ProviderBalancesResponseDTO
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(rawBody), &cached) != nil ||
		len(cached.Providers) != 1 || cached.Providers[0].Keys[0].OpenCodeGo == nil || *cached.Providers[0].Keys[0].OpenCodeGo != want || calls.Load() != 1 {
		t.Fatalf("expected the cached OpenCode Go reading, got %d (%s) calls=%d", resp.StatusCode, rawBody, calls.Load())
	}

	// A Zen draft is refused before any request; a Go draft is read with the typed key.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh",
		`{"base_url": "https://opencode.ai/zen/v1", "api_key": "`+zenKey+`"}`)
	if resp.StatusCode != http.StatusBadRequest || calls.Load() != 1 {
		t.Fatalf("expected 400 for a Zen draft without outbound calls, got %d (%s)", resp.StatusCode, rawBody)
	}

	// A key without a Go subscription and a malformed reading both come back as fixed errors.
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"not subscribed", http.StatusForbidden, `{"type":"error","error":{"type":"EntitlementError","message":"OpenCode Go subscription required."}}`, "HTTP 403: forbidden"},
		{"percent out of range", http.StatusOK, strings.Replace(usageBody, `"percent": 30`, `"percent": 130`, 1), "invalid OpenCode Go usage response"},
		{"unknown status", http.StatusOK, strings.Replace(usageBody, `"status": "ok"`, `"status": "paused"`, 1), "invalid OpenCode Go usage response"},
		{"missing meter", http.StatusOK, `{"usage": {"rolling": {"status": "ok", "percent": 1, "resetsAt": "2026-11-21T15:00:00Z"}}}`, "invalid OpenCode Go usage response"},
		{"bad reset", http.StatusOK, strings.Replace(usageBody, `"2026-11-21T15:00:00.000Z"`, `"soon"`, 1), "invalid OpenCode Go usage response"},
	} {
		fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return jsonHTTPResponse(tc.status, tc.body), nil
		})
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh",
			`{"base_url": "https://opencode.ai/inference/go/openai/v1", "keys": [{"api_key": "`+goKey+`"}]}`)
		var out ProviderBalancesResponseDTO
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(rawBody), &out) != nil {
			t.Fatalf("%s: draft status = %d body=%s", tc.name, resp.StatusCode, rawBody)
		}
		if key := out.Providers[0].Keys[0]; key.Status != "error" || key.OpenCodeGo != nil || key.Error != tc.wantErr {
			t.Fatalf("%s: expected %q, got %+v", tc.name, tc.wantErr, key)
		}
	}
}

func TestProviderBalancesRouteScopedCacheAndPartialPruningGuards(t *testing.T) {
	fixture := newProviderTestFixture(t)
	const (
		sharedKey   = "deepseek-shared-key-alpha"
		proxySecret = "proxy-user:proxy-pass-secret"
	)

	var proxyHits atomic.Int32
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxyServer.Close()
	proxiedRoute := strings.Replace(proxyServer.URL, "http://", "http://"+proxySecret+"@", 1)

	fixture.state.mu.Lock()
	fixture.state.oaiProviders = append(fixture.state.oaiProviders,
		map[string]any{
			"name":     "DeepSeek Direct",
			"base-url": "https://api.deepseek.com/v1",
			"disabled": false,
			"api-key-entries": []map[string]any{
				{"api-key": sharedKey},
			},
		},
		map[string]any{
			"name":     "DeepSeek Proxied",
			"base-url": "https://api.deepseek.com/v1",
			"disabled": false,
			"api-key-entries": []map[string]any{
				{"api-key": sharedKey, "proxy-url": proxiedRoute},
			},
		},
		map[string]any{
			"name":     "DeepSeek Explicit Direct",
			"base-url": "https://api.deepseek.com/v1",
			"disabled": false,
			"api-key-entries": []map[string]any{
				{"api-key": sharedKey, "proxy-url": "direct"},
			},
		},
	)
	fixture.state.mu.Unlock()

	// The inherited route falls back to the environment's proxy; pin it to direct so a
	// developer's HTTPS_PROXY cannot change the fingerprints this test computes.
	previousProxy := providerEnvironmentProxy
	providerEnvironmentProxy = func(*http.Request) (*url.URL, error) { return nil, nil }
	t.Cleanup(func() { providerEnvironmentProxy = previousProxy })

	// Refreshing with key_index but no provider_id/provider_ids must be rejected with 400.
	resp, rawBody := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{"key_index":0}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 when key_index has no provider_id, got %d (%s)", resp.StatusCode, rawBody)
	}
	// A negative selector is refused, and a selector naming no key is not found, rather than
	// widening the refresh to every key or answering with no readings.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{"provider_id":"openai-compat-1","key_index":-1}`)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(rawBody), "invalid_key_index") {
		t.Fatalf("expected 400 invalid_key_index, got %d (%s)", resp.StatusCode, rawBody)
	}
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{"provider_id":"openai-compat-1","key_index":5}`)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(rawBody), "provider_key_not_found") {
		t.Fatalf("expected 404 provider_key_not_found, got %d (%s)", resp.StatusCode, rawBody)
	}

	// Refresh direct and explicit "direct" rows via the stub transport.
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		return jsonHTTPResponse(http.StatusOK, `{
			"is_available": true,
			"balance_infos": [{"currency":"CNY","total_balance":"55.00","granted_balance":"5.00","topped_up_balance":"50.00"}]
		}`), nil
	})
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{"provider_ids":["openai-compat-1","openai-compat-3"]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh direct rows status = %d body=%s", resp.StatusCode, rawBody)
	}

	// Refresh the proxied row through the HTTP endpoint against the controlled proxy server fixture.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{"provider_id":"openai-compat-2"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh proxied row status = %d body=%s", resp.StatusCode, rawBody)
	}
	if hits := proxyHits.Load(); hits != 1 {
		t.Fatalf("expected controlled proxy fixture to receive 1 CONNECT request, got %d", hits)
	}
	if strings.Contains(string(rawBody), proxySecret) {
		t.Fatalf("POST /balances/refresh leaked proxy credentials: %s", rawBody)
	}
	var proxiedResp ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &proxiedResp); err != nil {
		t.Fatalf("decode proxied refresh response: %v", err)
	}
	if len(proxiedResp.Providers) != 1 || proxiedResp.Providers[0].Keys[0].Status != "error" {
		t.Fatalf("expected proxied refresh error reading, got %+v", proxiedResp)
	}

	// Batch draft with top-level proxy_url applies that proxy to entries omitting per-key proxy_url.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{
		"base_url": "https://api.deepseek.com/v1",
		"proxy_url": "`+proxiedRoute+`",
		"keys": [{"api_key": "`+sharedKey+`"}]
	}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("batch draft top-level proxy status = %d body=%s", resp.StatusCode, rawBody)
	}
	if hits := proxyHits.Load(); hits != 2 {
		t.Fatalf("expected batch draft to propagate top-level proxy_url (hits=2), got %d", hits)
	}

	// Verify route-scoped cache identities: direct=ok, proxied=error, explicit-direct=ok without proxy secret leakage.
	proxiedFP := fixture.handler.providerBalanceKeyFingerprint(providerid.IDDeepSeek, sharedKey, "explicit:"+proxiedRoute)
	directFP := fixture.handler.providerBalanceKeyFingerprint(providerid.IDDeepSeek, sharedKey, "inherited:direct")
	explicitDirectFP := fixture.handler.providerBalanceKeyFingerprint(providerid.IDDeepSeek, sharedKey, "explicit:direct")
	if proxiedFP == "" || directFP == "" || explicitDirectFP == "" || proxiedFP == directFP || explicitDirectFP == directFP {
		t.Fatalf("expected distinct non-empty route fingerprints: inherited=%q explicitDirect=%q proxied=%q", directFP, explicitDirectFP, proxiedFP)
	}

	resp, rawBody = doJSON(t, fixture.client, http.MethodGet, fixture.baseURL+providersEndpoint+"/balances", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /balances status = %d body=%s", resp.StatusCode, rawBody)
	}
	if strings.Contains(string(rawBody), proxySecret) {
		t.Fatalf("GET /balances leaked proxy credentials: %s", rawBody)
	}
	var listed ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &listed); err != nil {
		t.Fatalf("decode GET /balances: %v", err)
	}
	if listed.Providers[0].Keys[0].Status != "ok" || listed.Providers[1].Keys[0].Status != "error" || listed.Providers[2].Keys[0].Status != "ok" {
		t.Fatalf("expected inherited=ok, proxied=error, explicit-direct=ok, got %+v", listed.Providers)
	}

	// Changing deployment outbound policy invalidates inherited route cache while leaving explicit "direct" intact.
	store := repository.OutboundProxyStore{Repo: fixture.handler.repo, Cipher: fixture.handler.cipher}
	if _, err := store.Save(context.Background(), 0, repository.OutboundProxySettings{
		Mode: outbound.ModeProxy,
		URL:  proxyServer.URL,
	}); err != nil {
		t.Fatalf("save outbound proxy policy: %v", err)
	}
	prevTransport := fixture.handler.outboundTransport
	fixture.handler.SetOutboundTransport(outbound.NewTransport(store))
	resp, rawBody = doJSON(t, fixture.client, http.MethodGet, fixture.baseURL+providersEndpoint+"/balances", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /balances after policy change status = %d body=%s", resp.StatusCode, rawBody)
	}
	var afterPolicyChange ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &afterPolicyChange); err != nil {
		t.Fatalf("decode after policy change: %v", err)
	}
	if afterPolicyChange.Providers[0].Keys[0].Status != "unfetched" {
		t.Fatalf("expected inherited provider to become unfetched after outbound proxy change, got %+v", afterPolicyChange.Providers[0].Keys[0])
	}
	if afterPolicyChange.Providers[2].Keys[0].Status != "ok" {
		t.Fatalf("expected explicit direct route to survive outbound proxy change, got %+v", afterPolicyChange.Providers[2].Keys[0])
	}
	// Restore direct outbound transport for remaining persistence tests.
	if _, err := store.Save(context.Background(), 1, repository.OutboundProxySettings{Mode: outbound.ModeDirect}); err != nil {
		t.Fatalf("restore direct policy: %v", err)
	}
	fixture.handler.SetOutboundTransport(prevTransport)

	dsSpec, ok := providerid.Lookup(providerid.IDDeepSeek)
	if !ok {
		t.Fatal("missing deepseek spec")
	}

	// Out-of-order stale observation must not overwrite a newer cached reading.
	newerTime := time.Now().UnixMilli()
	olderTime := newerTime - 60_000
	directTarget := balanceProviderTarget{
		providerID: "openai-compat-1",
		spec:       dsSpec,
		keys: []balanceKeySpec{{
			index:       0,
			apiKey:      sharedKey,
			fingerprint: directFP,
		}},
	}
	freshDS := &DeepSeekBalanceDTO{
		IsAvailable: true,
		Balances:    []DeepSeekCurrencyBalanceDTO{{Currency: "CNY", TotalBalance: "99.00", GrantedBalance: "0.00", ToppedUpBalance: "99.00"}},
	}
	staleDS := &DeepSeekBalanceDTO{
		IsAvailable: true,
		Balances:    []DeepSeekCurrencyBalanceDTO{{Currency: "CNY", TotalBalance: "11.00", GrantedBalance: "0.00", ToppedUpBalance: "11.00"}},
	}
	mgmtClient := fixture.handler.mustTestManagementClient(t)
	if err := fixture.handler.persistProviderBalanceResults(context.Background(), mgmtClient, []balanceProviderTarget{directTarget}, []ProviderBalanceItemDTO{{
		ProviderID:       "openai-compat-1",
		OfficialProvider: "deepseek",
		Keys:             []ProviderKeyBalanceDTO{{Status: "ok", ObservedAtMS: newerTime, DeepSeek: freshDS}},
	}}); err != nil {
		t.Fatalf("persist newer reading: %v", err)
	}
	if err := fixture.handler.persistProviderBalanceResults(context.Background(), mgmtClient, []balanceProviderTarget{directTarget}, []ProviderBalanceItemDTO{{
		ProviderID:       "openai-compat-1",
		OfficialProvider: "deepseek",
		Keys:             []ProviderKeyBalanceDTO{{Status: "ok", ObservedAtMS: olderTime, DeepSeek: staleDS}},
	}}); err != nil {
		t.Fatalf("persist stale reading: %v", err)
	}
	cacheAfterStale, _ := fixture.handler.loadProviderBalanceCache(context.Background())
	if got := cacheAfterStale[directFP]; got.ObservedAtMS != newerTime || got.DeepSeek == nil || got.DeepSeek.Balances[0].TotalBalance != "99.00" {
		t.Fatalf("stale observation overwrote newer reading: %+v", got)
	}

	// Partial provider read (one family returns 500 -> known == false) must skip pruning cached entries.
	partialCPA := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "codex") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/openai-compatibility") {
			_, _ = w.Write([]byte(`{"openai-compatibility":[{"name":"DeepSeek Direct","base-url":"https://api.deepseek.com/v1","api-key-entries":[{"api-key":"` + sharedKey + `"}]}]}`))
			return
		}
		if strings.HasSuffix(r.URL.Path, "/v8/providers") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer partialCPA.Close()
	partialClient, err := management.NewClient(partialCPA.URL, "cpa-management-key", 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.handler.persistProviderBalanceResults(context.Background(), partialClient, []balanceProviderTarget{directTarget}, []ProviderBalanceItemDTO{{
		ProviderID:       "openai-compat-1",
		OfficialProvider: "deepseek",
		Keys:             []ProviderKeyBalanceDTO{{Status: "ok", ObservedAtMS: newerTime + 1000, DeepSeek: freshDS}},
	}}); err != nil {
		t.Fatalf("persist under partial CPA read: %v", err)
	}
	cacheAfterPartial, _ := fixture.handler.loadProviderBalanceCache(context.Background())
	if _, ok := cacheAfterPartial[proxiedFP]; !ok {
		t.Fatalf("partial CPA read wrongly pruned cached entry for unseen provider")
	}

	// Concurrent addition: when a new key is added before commit, re-reading the active inventory
	// preserves that key's cached balance instead of pruning it against a stale pre-refresh list.
	if err := fixture.handler.persistProviderBalanceResults(context.Background(), mgmtClient, []balanceProviderTarget{directTarget}, []ProviderBalanceItemDTO{{
		ProviderID:       "openai-compat-1",
		OfficialProvider: "deepseek",
		Keys:             []ProviderKeyBalanceDTO{{Status: "ok", ObservedAtMS: newerTime + 1500, DeepSeek: freshDS}},
	}}); err != nil {
		t.Fatalf("persist with complete inventory: %v", err)
	}
	cacheAfterComplete, _ := fixture.handler.loadProviderBalanceCache(context.Background())
	if _, ok := cacheAfterComplete[proxiedFP]; !ok {
		t.Fatalf("expected active proxied entry present in current inventory to survive commit")
	}

	// Oversized cache document reports PersistError instead of failing silently.
	hugePadding := strings.Repeat("A", repository.MaxPreferenceValueBytes)
	bigResult := []ProviderBalanceItemDTO{{
		ProviderID:       "openai-compat-1",
		OfficialProvider: "deepseek",
		Keys: []ProviderKeyBalanceDTO{{
			Status:       "ok",
			ObservedAtMS: newerTime + 2000,
			Error:        hugePadding,
		}},
	}}
	if err := fixture.handler.persistProviderBalanceResults(context.Background(), mgmtClient, []balanceProviderTarget{directTarget}, bigResult); err == nil {
		t.Fatalf("expected persist error when encoded balance cache exceeds MaxPreferenceValueBytes")
	}
}

func (h *Handler) mustTestManagementClient(t *testing.T) *management.Client {
	t.Helper()
	ctx := context.Background()
	instance, err := h.repo.GetInstance(ctx, defaultInstanceID())
	if err != nil {
		t.Fatalf("GetInstance: %v", err)
	}
	client, err := h.clientForInstance(ctx, instance)
	if err != nil {
		t.Fatalf("clientForInstance: %v", err)
	}
	return client
}

// A cache or key overlay that cannot be read says nothing about which readings exist, so a
// refresh must neither replace the cache nor prune readings against it.
func TestProviderBalancesUnreadableDocumentsAreNotOverwritten(t *testing.T) {
	fixture := newProviderTestFixture(t)
	ctx := context.Background()
	dsSpec, ok := providerid.Lookup(providerid.IDDeepSeek)
	if !ok {
		t.Fatal("missing deepseek spec")
	}
	target := balanceProviderTarget{
		providerID: "openai-compat-0",
		spec:       dsSpec,
		keys:       []balanceKeySpec{{apiKey: "deepseek-unreadable-key", fingerprint: "fp-target"}},
	}
	result := []ProviderBalanceItemDTO{{
		ProviderID:       "openai-compat-0",
		OfficialProvider: "deepseek",
		Keys:             []ProviderKeyBalanceDTO{{Status: "ok", ObservedAtMS: time.Now().UnixMilli()}},
	}}
	mgmtClient := fixture.handler.mustTestManagementClient(t)

	const unreadable = `{not json`
	if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalances, unreadable); err != nil {
		t.Fatal(err)
	}
	if err := fixture.handler.persistProviderBalanceResults(ctx, mgmtClient, []balanceProviderTarget{target}, result); err == nil {
		t.Fatal("expected a persist error when the cache cannot be read")
	}
	if raw, _, _ := fixture.handler.repo.GetPreference(ctx, repository.PreferenceProviderBalances); raw != unreadable {
		t.Fatalf("an unreadable cache was overwritten: %q", raw)
	}

	// With a readable cache but an unreadable key overlay, an OpenRouter reading whose key
	// cannot be confirmed survives the commit instead of being pruned as inactive.
	fixture.state.mu.Lock()
	fixture.state.oaiProviders = append(fixture.state.oaiProviders, map[string]any{
		"name":            "Official OpenRouter",
		"base-url":        "https://openrouter.ai/api/v1",
		"api-key-entries": []map[string]any{{"api-key": "openrouter-inference-key"}},
	})
	fixture.state.mu.Unlock()
	seeded, _ := json.Marshal(map[string]cachedProviderKeyBalance{
		"fp-openrouter": {OfficialProvider: "openrouter", Status: "ok", ObservedAtMS: 1, OpenRouter: &OpenRouterCreditsDTO{TotalCredits: 1}},
	})
	if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalances, string(seeded)); err != nil {
		t.Fatal(err)
	}
	if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalanceKeys, unreadable); err != nil {
		t.Fatal(err)
	}
	if err := fixture.handler.persistProviderBalanceResults(ctx, mgmtClient, []balanceProviderTarget{target}, result); err != nil {
		t.Fatalf("persist with unreadable key overlay: %v", err)
	}
	cache, err := fixture.handler.loadProviderBalanceCache(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, kept := cache["fp-openrouter"]; !kept {
		t.Fatal("an unreadable key overlay pruned an OpenRouter reading")
	}
	if _, stored := cache["fp-target"]; !stored {
		t.Fatal("the refreshed reading was not stored")
	}
}

func TestProviderBalancesSkipsDisabledExceptExplicitDrawerQuery(t *testing.T) {
	fixture := newProviderTestFixture(t)

	const (
		enabledDSKey      = "deepseek-enabled-key"
		disabledDSKey     = "deepseek-disabled-key"
		disabledCodexDS   = "deepseek-codex-disabled-key"
		disabledORKey     = "openrouter-disabled-api-key"
		disabledORMgmtKey = "openrouter-disabled-mgmt-key"
		enabledDSID       = "openai-compat-1"
		disabledDSID      = "openai-compat-2"
		disabledORID      = "openai-compat-3"
		disabledCodexDSID = "codex-1"
	)

	fixture.state.mu.Lock()
	fixture.state.oaiProviders = append(fixture.state.oaiProviders,
		map[string]any{
			"name":            "Enabled DeepSeek",
			"base-url":        "https://api.deepseek.com/v1",
			"disabled":        false,
			"api-key-entries": []map[string]any{{"api-key": enabledDSKey}},
		},
		map[string]any{
			"name":            "Disabled DeepSeek",
			"base-url":        "https://api.deepseek.com/v1",
			"disabled":        true,
			"api-key-entries": []map[string]any{{"api-key": disabledDSKey}},
		},
		map[string]any{
			"name":            "Disabled OpenRouter",
			"base-url":        "https://openrouter.ai/api/v1",
			"disabled":        true,
			"api-key-entries": []map[string]any{{"api-key": disabledORKey}},
		},
	)
	fixture.state.codexProviders = append(fixture.state.codexProviders, map[string]any{
		"prefix":          "disabled-ds",
		"auth-index":      "c-ds-disabled",
		"base-url":        "https://api.deepseek.com/v1",
		"api-key":         disabledCodexDS,
		"excluded-models": []string{"*"},
	})
	fixture.state.mu.Unlock()

	// Store management key on the disabled OpenRouter provider.
	resp, rawBody := doJSON(t, fixture.client, http.MethodPut, fixture.baseURL+providersEndpoint+"/"+disabledORID,
		fmt.Sprintf(`{"family":"openai-compatibility","name":"Disabled OpenRouter","base_url":"https://openrouter.ai/api/v1","disabled":true,"balance_key":%q}`, disabledORMgmtKey))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save disabled openrouter balance key status = %d body=%s", resp.StatusCode, rawBody)
	}

	var (
		mu          sync.Mutex
		calledAuths []string
	)
	fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		calledAuths = append(calledAuths, req.Header.Get("Authorization"))
		mu.Unlock()

		switch req.URL.String() {
		case deepSeekBalanceEndpoint:
			return jsonHTTPResponse(http.StatusOK, `{
				"is_available": true,
				"balance_infos": [
					{"currency": "CNY", "total_balance": "42.00", "granted_balance": "2.00", "topped_up_balance": "40.00"}
				]
			}`), nil
		case openRouterCreditsURL:
			return jsonHTTPResponse(http.StatusOK, `{"data": {"total_credits": 50.0, "total_usage": 12.5}}`), nil
		default:
			return nil, fmt.Errorf("unexpected URL: %s", req.URL.String())
		}
	})

	getBalances := func(suffix string) ProviderBalancesResponseDTO {
		t.Helper()
		resp, rawBody := doJSON(t, fixture.client, http.MethodGet, fixture.baseURL+providersEndpoint+"/balances"+suffix, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET /balances%s status = %d body=%s", suffix, resp.StatusCode, rawBody)
		}
		var out ProviderBalancesResponseDTO
		if err := json.Unmarshal([]byte(rawBody), &out); err != nil {
			t.Fatalf("decode GET /balances%s: %v", suffix, err)
		}
		return out
	}

	// 1. Default listing excludes all disabled providers.
	listed := getBalances("")
	if len(listed.Providers) != 1 || listed.Providers[0].ProviderID != enabledDSID {
		t.Fatalf("expected only enabled provider %s in default list, got %+v", enabledDSID, listed.Providers)
	}

	// 2. Refresh-all ({}) queries only enabled providers.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /balances/refresh {} status = %d body=%s", resp.StatusCode, rawBody)
	}
	var batchOut ProviderBalancesResponseDTO
	if err := json.Unmarshal([]byte(rawBody), &batchOut); err != nil {
		t.Fatalf("decode batch refresh: %v", err)
	}
	if len(batchOut.Providers) != 1 || batchOut.Providers[0].ProviderID != enabledDSID {
		t.Fatalf("expected only enabled provider refreshed, got %+v", batchOut.Providers)
	}
	mu.Lock()
	if len(calledAuths) != 1 || calledAuths[0] != "Bearer "+enabledDSKey {
		t.Fatalf("expected only enabled key queried, got %v", calledAuths)
	}
	calledAuths = nil
	mu.Unlock()

	// 3. Explicit targeted refresh without include_disabled is refused with 409 provider_disabled and makes 0 outbound calls.
	for _, body := range []string{
		fmt.Sprintf(`{"provider_id":%q}`, disabledDSID),
		fmt.Sprintf(`{"provider_id":%q}`, disabledORID),
		fmt.Sprintf(`{"provider_id":%q}`, disabledCodexDSID),
		fmt.Sprintf(`{"provider_ids":[%q,%q]}`, enabledDSID, disabledORID),
	} {
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", body)
		var errDTO ErrorResponseDTO
		if err := json.Unmarshal(rawBody, &errDTO); err != nil {
			t.Fatalf("decode 409 error response for %s: %v (%s)", body, err, rawBody)
		}
		if resp.StatusCode != http.StatusConflict || errDTO.Code != "provider_disabled" {
			t.Fatalf("expected 409 code=provider_disabled for %s, got status=%d code=%q (%s)", body, resp.StatusCode, errDTO.Code, rawBody)
		}
	}
	mu.Lock()
	if len(calledAuths) != 0 {
		t.Fatalf("refused disabled refreshes must make 0 outbound calls, got %v", calledAuths)
	}
	mu.Unlock()

	// 4. Manual drawer refresh (include_disabled: true) queries disabled providers, persists cache, and returns disabled: true.
	for _, tc := range []struct {
		id       string
		wantAuth string
	}{
		{id: disabledDSID, wantAuth: "Bearer " + disabledDSKey},
		{id: disabledORID, wantAuth: "Bearer " + disabledORMgmtKey},
		{id: disabledCodexDSID, wantAuth: "Bearer " + disabledCodexDS},
	} {
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh",
			fmt.Sprintf(`{"provider_id":%q,"include_disabled":true}`, tc.id))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("manual disabled refresh for %s status = %d body=%s", tc.id, resp.StatusCode, rawBody)
		}
		var manualOut ProviderBalancesResponseDTO
		if err := json.Unmarshal([]byte(rawBody), &manualOut); err != nil {
			t.Fatalf("decode manual refresh for %s: %v", tc.id, err)
		}
		if len(manualOut.Providers) != 1 || manualOut.Providers[0].ProviderID != tc.id || !manualOut.Providers[0].Disabled || manualOut.Providers[0].Keys[0].Status != "ok" {
			t.Fatalf("unexpected manual refresh response for %s: %+v", tc.id, manualOut.Providers)
		}
		mu.Lock()
		if len(calledAuths) != 1 || calledAuths[0] != tc.wantAuth {
			t.Fatalf("expected %s queried with %s, got %v", tc.id, tc.wantAuth, calledAuths)
		}
		calledAuths = nil
		mu.Unlock()
	}

	// 5. Drawer GET (?provider_id=...) reads the cached balance for a disabled provider without outbound calls,
	// while default GET still omits disabled providers.
	drawerDS := getBalances("?provider_id=" + disabledDSID)
	if len(drawerDS.Providers) != 1 || !drawerDS.Providers[0].Disabled || drawerDS.Providers[0].Keys[0].Status != "ok" {
		t.Fatalf("expected cached reading for disabled drawer GET, got %+v", drawerDS.Providers)
	}
	drawerOR := getBalances("?provider_id=" + disabledORID)
	if len(drawerOR.Providers) != 1 || !drawerOR.Providers[0].Disabled || drawerOR.Providers[0].Keys[0].OpenRouter == nil || drawerOR.Providers[0].Keys[0].OpenRouter.RemainingCredits != 37.5 {
		t.Fatalf("expected cached OpenRouter reading for disabled drawer GET, got %+v", drawerOR.Providers)
	}
	if stillExcluded := getBalances(""); len(stillExcluded.Providers) != 1 || stillExcluded.Providers[0].ProviderID != enabledDSID {
		t.Fatalf("default GET /balances must continue omitting disabled providers, got %+v", stillExcluded.Providers)
	}

	// 6. Refreshing the enabled provider does not prune the disabled providers' cached balances;
	// re-enabling a disabled provider immediately surfaces its cached reading without re-querying.
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("second batch refresh status = %d body=%s", resp.StatusCode, rawBody)
	}
	mu.Lock()
	calledAuths = nil
	mu.Unlock()

	fixture.state.mu.Lock()
	fixture.state.oaiProviders[2]["disabled"] = false
	fixture.state.oaiProviders[1]["disabled"] = true
	fixture.state.mu.Unlock()

	afterToggle := getBalances("")
	if len(afterToggle.Providers) != 1 || afterToggle.Providers[0].ProviderID != disabledDSID || afterToggle.Providers[0].Keys[0].Status != "ok" {
		t.Fatalf("expected re-enabled provider to recover cached reading, got %+v", afterToggle.Providers)
	}

	// 7. When every balance-capable provider is disabled, {} returns 200 with an empty providers slice and 0 outbound calls.
	fixture.state.mu.Lock()
	fixture.state.oaiProviders[2]["disabled"] = true
	fixture.state.mu.Unlock()
	resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh", `{}`)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(rawBody), `"providers":[]`) {
		t.Fatalf("expected 200 empty providers when all disabled, got %d (%s)", resp.StatusCode, rawBody)
	}
	mu.Lock()
	if len(calledAuths) != 0 {
		t.Fatalf("expected 0 outbound calls when all disabled, got %v", calledAuths)
	}
	mu.Unlock()
}

func TestGroupedProviderBalancesPerMemberEndpointClassificationAndLegacyOpenRouterKeys(t *testing.T) {
	t.Run("mixed_endpoint_group_never_sends_relay_key_to_deepseek_and_control_sends_both", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{
					"name":     "mixed-ds-relay",
					"base-url": "https://api.deepseek.com/v1",
					"keys": []any{
						map[string]any{"api-key": "sk-ds-primary"},
						map[string]any{"api-key": "sk-relay-sibling", "base-url": "https://relay.example.test/v1"},
					},
				},
				{
					"name":     "mixed-relay-ds",
					"base-url": "https://relay.example.test/v1",
					"keys": []any{
						map[string]any{"api-key": "sk-relay-first"},
						map[string]any{"api-key": "sk-ds-second", "base-url": "https://api.deepseek.com/v1"},
					},
				},
				{
					"name":     "both-ds",
					"base-url": "https://api.deepseek.com/v1",
					"keys": []any{
						map[string]any{"api-key": "sk-ds-ctrl-0"},
						map[string]any{"api-key": "sk-ds-ctrl-1"},
					},
				},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], nil)
		fixture.state.mu.Unlock()

		var (
			mu          sync.Mutex
			calledAuths []string
		)
		fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			calledAuths = append(calledAuths, req.Header.Get("Authorization"))
			mu.Unlock()
			return jsonHTTPResponse(http.StatusOK, `{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"9.50","granted_balance":"0.00","topped_up_balance":"9.50"}]}`), nil
		})

		// 1. GET /balances?connection=true classifies each key by its own member endpoint and preserves group-relative indices.
		resp, rawBody := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"/balances?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET grouped balances = %d %s", resp.StatusCode, rawBody)
		}
		var listed ProviderBalancesResponseDTO
		if err := json.Unmarshal(rawBody, &listed); err != nil {
			t.Fatal(err)
		}
		byID := make(map[string]ProviderBalanceItemDTO, len(listed.Providers))
		for _, item := range listed.Providers {
			byID[item.ProviderID] = item
		}
		if len(byID["codex-0"].Keys) != 1 || byID["codex-0"].Keys[0].KeyIndex != 0 {
			t.Fatalf("mixed-ds-relay keys = %+v, want only key_index 0", byID["codex-0"].Keys)
		}
		if len(byID["codex-2"].Keys) != 1 || byID["codex-2"].Keys[0].KeyIndex != 1 {
			t.Fatalf("mixed-relay-ds keys = %+v, want only key_index 1", byID["codex-2"].Keys)
		}
		if len(byID["codex-4"].Keys) != 2 || byID["codex-4"].Keys[0].KeyIndex != 0 || byID["codex-4"].Keys[1].KeyIndex != 1 {
			t.Fatalf("both-ds control keys = %+v, want key_index 0 and 1", byID["codex-4"].Keys)
		}

		// 2. Refresh all grouped connections sends ONLY official DeepSeek keys (never relay keys!).
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true", `{}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST grouped balances refresh = %d %s", resp.StatusCode, rawBody)
		}
		mu.Lock()
		gotAuths := slices.Clone(calledAuths)
		calledAuths = nil
		mu.Unlock()
		slices.Sort(gotAuths)
		wantAuths := []string{
			"Bearer sk-ds-ctrl-0",
			"Bearer sk-ds-ctrl-1",
			"Bearer sk-ds-primary",
			"Bearer sk-ds-second",
		}
		if !slices.Equal(gotAuths, wantAuths) {
			t.Fatalf("queried DeepSeek auths = %v, want %v (relay keys must never be sent)", gotAuths, wantAuths)
		}

		// 3. Key-specific refresh on mixed-relay-ds (codex-2): key_index 1 succeeds, key_index 0 (relay) returns 404.
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true",
			`{"provider_id":"codex-2","key_index":0}`)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("relay key_index=0 refresh = %d %s, want 404", resp.StatusCode, rawBody)
		}
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true",
			`{"provider_id":"codex-2","key_index":1}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("deepseek key_index=1 refresh = %d %s, want 200", resp.StatusCode, rawBody)
		}
		mu.Lock()
		singleAuths := slices.Clone(calledAuths)
		mu.Unlock()
		if !slices.Equal(singleAuths, []string{"Bearer sk-ds-second"}) {
			t.Fatalf("key_index=1 refresh auths = %v, want [Bearer sk-ds-second]", singleAuths)
		}
	})

	t.Run("openrouter_anchor_authoritative_single_legacy_reused_and_conflicting_legacy_refused", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {
				{
					"name":     "or-anchor-wins",
					"base-url": "https://openrouter.ai/api/v1",
					"keys":     []any{map[string]any{"api-key": "sk-or-a1"}, map[string]any{"api-key": "sk-or-a2"}},
				},
				{
					"name":     "or-legacy-single",
					"base-url": "https://openrouter.ai/api/v1",
					"keys":     []any{map[string]any{"api-key": "sk-or-b1"}, map[string]any{"api-key": "sk-or-b2"}},
				},
				{
					"name":     "or-legacy-conflict",
					"base-url": "https://openrouter.ai/api/v1",
					"keys":     []any{map[string]any{"api-key": "sk-or-c1"}, map[string]any{"api-key": "sk-or-c2"}, map[string]any{"api-key": "sk-or-c3"}},
				},
			},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], nil)
		fixture.state.mu.Unlock()

		seal := func(plain string) string {
			s, err := fixture.handler.sealProviderBalanceKey(plain)
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		balanceKeysDoc, _ := json.Marshal(map[string]string{
			"codex-0": seal("sk-or-mgmt-anchor"),
			"codex-1": seal("sk-or-mgmt-old-ignored"),
			"codex-3": seal("sk-or-mgmt-legacy-single"),
			"codex-5": seal("sk-or-mgmt-conflict-1"),
			"codex-6": seal("sk-or-mgmt-conflict-2"),
		})
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalanceKeys, string(balanceKeysDoc)); err != nil {
			t.Fatal(err)
		}

		var (
			mu          sync.Mutex
			calledAuths []string
		)
		fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			calledAuths = append(calledAuths, req.Header.Get("Authorization"))
			mu.Unlock()
			return jsonHTTPResponse(http.StatusOK, `{"data":{"total_credits":100.0,"total_usage":25.0}}`), nil
		})

		// 1. GET /providers?connection=true shows masks for anchor-wins and legacy-single,
		// and does not mark conflicting-legacy configured or leak either secret.
		resp, rawBody := getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"?connection=true&include_keys=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET grouped providers = %d %s", resp.StatusCode, rawBody)
		}
		if strings.Contains(string(rawBody), "sk-or-mgmt-") {
			t.Fatalf("raw OpenRouter management key leaked in provider list: %s", rawBody)
		}
		var provList ManagementProviderListResponseDTO
		if err := json.Unmarshal(rawBody, &provList); err != nil {
			t.Fatal(err)
		}
		provByID := make(map[string]ProviderItemDTO, len(provList.Providers))
		for _, item := range provList.Providers {
			provByID[item.ID] = item
		}
		if !provByID["codex-0"].BalanceKeyConfigured || !provByID["codex-2"].BalanceKeyConfigured {
			t.Fatalf("expected anchor and single-legacy OpenRouter connections configured: codex-0=%+v codex-2=%+v", provByID["codex-0"], provByID["codex-2"])
		}
		if provByID["codex-4"].BalanceKeyConfigured || provByID["codex-4"].BalanceKeyMask != "" {
			t.Fatalf("conflicting legacy OpenRouter connection must not silently pick a key: %+v", provByID["codex-4"])
		}

		// 2. Bulk GET /balances?connection=true includes codex-0 & codex-2 and omits ambiguous codex-4.
		resp, rawBody = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"/balances?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET grouped balances = %d %s", resp.StatusCode, rawBody)
		}
		var balList ProviderBalancesResponseDTO
		if err := json.Unmarshal(rawBody, &balList); err != nil {
			t.Fatal(err)
		}
		if len(balList.Providers) != 2 || balList.Providers[0].ProviderID != "codex-0" || balList.Providers[1].ProviderID != "codex-2" {
			t.Fatalf("grouped OpenRouter GET list = %+v, want [codex-0, codex-2]", balList.Providers)
		}

		// 3. Targeted GET and POST refresh on conflicting codex-4 return 409 provider_balance_key_ambiguous without outbound calls or key leakage.
		resp, rawBody = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"/balances?connection=true&provider_id=codex-4")
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(rawBody), providerBalanceKeyAmbiguousCode) {
			t.Fatalf("targeted GET conflicting OpenRouter = %d %s, want 409 %s", resp.StatusCode, rawBody, providerBalanceKeyAmbiguousCode)
		}
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true", `{"provider_id":"codex-4"}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(rawBody), providerBalanceKeyAmbiguousCode) {
			t.Fatalf("targeted POST conflicting OpenRouter = %d %s, want 409 %s", resp.StatusCode, rawBody, providerBalanceKeyAmbiguousCode)
		}
		if strings.Contains(string(rawBody), "sk-or-mgmt-") {
			t.Fatalf("raw OpenRouter key leaked in 409 error: %s", rawBody)
		}

		// 4. Bulk POST refresh queries anchor key for codex-0 and single legacy key for codex-2, never querying ambiguous codex-4.
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true", `{}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("bulk POST grouped OpenRouter = %d %s", resp.StatusCode, rawBody)
		}
		mu.Lock()
		gotAuths := slices.Clone(calledAuths)
		mu.Unlock()
		slices.Sort(gotAuths)
		wantAuths := []string{
			"Bearer sk-or-mgmt-anchor",
			"Bearer sk-or-mgmt-legacy-single",
		}
		if !slices.Equal(gotAuths, wantAuths) {
			t.Fatalf("OpenRouter refresh auths = %v, want %v", gotAuths, wantAuths)
		}
	})

	t.Run("mixed_status_deepseek_group_excludes_disabled_key_by_default_and_includes_on_opt_in", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "mixed-status-ds",
				"base-url": "https://api.deepseek.com/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-ds-enabled"},
					map[string]any{"api-key": "sk-ds-disabled", "excluded-models": []any{"*"}},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], nil)
		fixture.state.mu.Unlock()

		var (
			mu          sync.Mutex
			calledAuths []string
		)
		fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			calledAuths = append(calledAuths, req.Header.Get("Authorization"))
			mu.Unlock()
			return jsonHTTPResponse(http.StatusOK, `{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"5.00","granted_balance":"0.00","topped_up_balance":"5.00"}]}`), nil
		})

		// 1. Default POST refresh without include_disabled must send ONLY enabled key 0.
		resp, rawBody := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true", `{}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("default grouped refresh = %d %s", resp.StatusCode, rawBody)
		}
		mu.Lock()
		gotAuths := slices.Clone(calledAuths)
		calledAuths = nil
		mu.Unlock()
		if !slices.Equal(gotAuths, []string{"Bearer sk-ds-enabled"}) {
			t.Fatalf("default refresh sent disabled member key: %v", gotAuths)
		}

		// 2. Targeted key_index=1 (disabled) without include_disabled returns 409 provider_disabled.
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true", `{"provider_id":"codex-0","key_index":1}`)
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(rawBody), "provider_disabled") {
			t.Fatalf("disabled key_index=1 refresh = %d %s, want 409 provider_disabled", resp.StatusCode, rawBody)
		}

		// 3. Opt-in include_disabled=true refreshes BOTH keys with original group-relative indexes 0 and 1.
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true", `{"provider_id":"codex-0","include_disabled":true}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("include_disabled grouped refresh = %d %s", resp.StatusCode, rawBody)
		}
		var out ProviderBalancesResponseDTO
		if err := json.Unmarshal(rawBody, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Providers) != 1 || len(out.Providers[0].Keys) != 2 || out.Providers[0].Keys[0].KeyIndex != 0 || out.Providers[0].Keys[1].KeyIndex != 1 {
			t.Fatalf("include_disabled keys = %+v, want indices 0 and 1", out.Providers)
		}
		mu.Lock()
		gotAuths = slices.Clone(calledAuths)
		mu.Unlock()
		slices.Sort(gotAuths)
		if !slices.Equal(gotAuths, []string{"Bearer sk-ds-disabled", "Bearer sk-ds-enabled"}) {
			t.Fatalf("include_disabled auths = %v", gotAuths)
		}
	})

	t.Run("grouped_openrouter_reading_with_relay_anchor_is_retained_in_cache", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		ctx := context.Background()
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "or-relay-anchor",
				"base-url": "https://openrouter.ai/api/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-relay-anchor", "base-url": "https://relay.example.test/v1"},
					map[string]any{"api-key": "sk-or-member"},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], nil)
		fixture.state.mu.Unlock()

		sealed, err := fixture.handler.sealProviderBalanceKey("sk-or-mgmt-anchor-kept")
		if err != nil {
			t.Fatal(err)
		}
		doc, _ := json.Marshal(map[string]string{"codex-0": sealed})
		if err := fixture.handler.repo.PutPreference(ctx, repository.PreferenceProviderBalanceKeys, string(doc)); err != nil {
			t.Fatal(err)
		}
		fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			return jsonHTTPResponse(http.StatusOK, `{"data":{"total_credits":50.0,"total_usage":10.0}}`), nil
		})

		resp, rawBody := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true", `{"provider_id":"codex-0"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("grouped OpenRouter refresh = %d %s", resp.StatusCode, rawBody)
		}

		// Subsequent grouped GET must find the cached reading (not pruned to unfetched!).
		resp, rawBody = getJSON(t, fixture.client, fixture.baseURL+providersEndpoint+"/balances?connection=true")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("grouped OpenRouter GET = %d %s", resp.StatusCode, rawBody)
		}
		var out ProviderBalancesResponseDTO
		if err := json.Unmarshal(rawBody, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Providers) != 1 || len(out.Providers[0].Keys) != 1 || out.Providers[0].Keys[0].Status != "ok" || out.Providers[0].Keys[0].OpenRouter == nil || out.Providers[0].Keys[0].OpenRouter.RemainingCredits != 40.0 {
			t.Fatalf("cached grouped OpenRouter reading was pruned or missing: %+v", out.Providers)
		}
	})

	t.Run("mixed_official_vendors_key_index_0_ignores_disabled_sibling_vendor", func(t *testing.T) {
		fixture := newProviderTestFixture(t)
		fixture.state.mu.Lock()
		fixture.state.storedGroups = map[string][]map[string]any{
			"codex": {{
				"name":     "mixed-official",
				"base-url": "https://api.deepseek.com/v1",
				"keys": []any{
					map[string]any{"api-key": "sk-ds-live", "base-url": "https://api.deepseek.com/v1"},
					map[string]any{"api-key": "sk-oc-disabled", "base-url": "https://opencode.ai/zen/go/v1", "excluded-models": []any{"*"}},
				},
			}},
		}
		fixture.state.codexProviders = flattenGroups("codex", fixture.state.storedGroups["codex"], nil)
		fixture.state.mu.Unlock()

		var mu sync.Mutex
		var calledAuths []string
		fixture.handler.outboundTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			mu.Lock()
			calledAuths = append(calledAuths, req.Header.Get("Authorization"))
			mu.Unlock()
			return jsonHTTPResponse(http.StatusOK, `{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"9.00","granted_balance":"0.00","topped_up_balance":"9.00"}]}`), nil
		})

		// 1. Targeted key_index=0 refreshes enabled DeepSeek key 0 without being blocked by disabled OpenCode Go key 1!
		resp, rawBody := doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true", `{"provider_id":"codex-0","key_index":0}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("key_index=0 refresh with disabled sibling vendor = %d %s", resp.StatusCode, rawBody)
		}
		mu.Lock()
		gotAuths := slices.Clone(calledAuths)
		calledAuths = nil
		mu.Unlock()
		if !slices.Equal(gotAuths, []string{"Bearer sk-ds-live"}) {
			t.Fatalf("key_index=0 called wrong auths: %v", gotAuths)
		}

		// 2. Index-less refresh on codex-0 refreshes enabled DeepSeek key 0 and skips disabled OpenCode Go sibling!
		resp, rawBody = doJSON(t, fixture.client, http.MethodPost, fixture.baseURL+providersEndpoint+"/balances/refresh?connection=true", `{"provider_id":"codex-0"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("index-less refresh on mixed enabled/disabled vendors = %d %s", resp.StatusCode, rawBody)
		}
		mu.Lock()
		gotAuths = slices.Clone(calledAuths)
		mu.Unlock()
		if !slices.Equal(gotAuths, []string{"Bearer sk-ds-live"}) {
			t.Fatalf("index-less refresh called wrong auths: %v", gotAuths)
		}
	})
}
