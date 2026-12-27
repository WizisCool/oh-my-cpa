package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

type oauthCPAState struct {
	mu           sync.Mutex
	lastCallback map[string]string
	resetIndex   string
	cancelled    string
	// lastAuthURLQuery records the is_webui value CPA received on the most
	// recent authorization-URL request.
	lastAuthURLQuery string
	lastStatusState  string
	startCalls       int
	startMethod      string
	startQuery       string
	startBody        map[string]any
	startStatus      int
	startResponse    string
	statusResponse   map[string]any
	credentialsBody  string
	credentialsError int
	lastCredsQuery   string
}

func startOAuthTestServer(t *testing.T) (*http.Client, string, *oauthCPAState, *repository.Repository) {
	t.Helper()
	state := &oauthCPAState{lastCallback: map[string]string{}}

	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		path := request.URL.Path

		provider := request.URL.Query().Get("provider")
		if path == "/v8/management/oauth/auth-url" {
			state.startCalls++
			state.startMethod = request.Method
			state.startQuery = request.URL.RawQuery
			if request.Method == http.MethodPost {
				_ = json.NewDecoder(request.Body).Decode(&state.startBody)
				provider, _ = state.startBody["provider"].(string)
			}
			if state.startStatus != 0 {
				writer.WriteHeader(state.startStatus)
				_, _ = writer.Write([]byte(state.startResponse))
				return
			}
		}
		switch {
		case path == "/v8/management/config/config-version":
			_, _ = writer.Write([]byte("8"))
		case path == "/v8/management/oauth/auth-url" && provider == "nostate":
			_, _ = writer.Write([]byte(`{"url":"https://auth.example.test/authorize?client_id=nostate"}`))
		case path == "/v8/management/oauth/auth-url":
			isWebUI := request.URL.Query().Get("is_webui")
			if state.startBody["is_webui"] == true {
				isWebUI = "true"
			}
			state.lastAuthURLQuery = isWebUI
			stateVal := "cpa-state-123"
			if isWebUI == "true" {
				stateVal = "cpa-state-webui"
			}
			// A device grant answers with its flow label and the code the
			// operator confirms on the vendor page, exactly as CPA does.
			authURL := "https://auth.example.test/authorize?client_id=123"
			extra := ""
			switch provider {
			case "meta":
				extra = `,"flow":"device","user_code":"META-1234","expires_in":900`
			case "copilot":
				authURL = "https://github.com/login/device"
				extra = `,"flow":"device","user_code":"WDJB-MJHT","expires_in":900,"access_token":"OPAQUE-COPILOT-TOKEN","refresh_token":"OPAQUE-COPILOT-REFRESH"`
			}
			_, _ = writer.Write([]byte(fmt.Sprintf(`{"url":%q,"state":%q%s}`, authURL, stateVal, extra)))
		case path == "/v8/management/oauth/status":
			reqState := request.URL.Query().Get("state")
			if reqState == "" {
				reqState = request.URL.Query().Get("session_id")
			}
			state.lastStatusState = reqState
			if state.statusResponse != nil {
				_ = json.NewEncoder(writer).Encode(state.statusResponse)
				return
			}
			// A session whose browser auto-callback already finished the
			// exchange reports completed, so the facade can reconcile a
			// repeated manual submission.
			if reqState == "already-done" {
				_, _ = writer.Write([]byte(`{"status":"ok"}`))
				return
			}
			_, _ = writer.Write([]byte(fmt.Sprintf(`{"status":"wait","message":"waiting for callback: %s"}`, reqState)))
		case path == "/v8/management/oauth/callback":
			var body map[string]string
			_ = json.NewDecoder(request.Body).Decode(&body)
			state.lastCallback = body
			if strings.Contains(body["redirect_url"], "error=invalid") {
				writer.WriteHeader(http.StatusBadRequest)
				_, _ = writer.Write([]byte(`{"error":"invalid redirect_url","status":"error"}`))
				return
			}
			// Simulate the CPA auto-callback race: the browser redirect has
			// already completed the flow, so a repeated manual submission for
			// the same state must surface 409 instead of a second success.
			if strings.Contains(body["redirect_url"], "state=already-done") {
				writer.WriteHeader(http.StatusConflict)
				_, _ = writer.Write([]byte(`{"error":"oauth flow is already completed","status":"error"}`))
				return
			}
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case path == "/v8/management/oauth/session" && request.Method == http.MethodDelete:
			state.cancelled = request.URL.Query().Get("state")
			if state.cancelled == "" {
				state.cancelled = request.URL.Query().Get("session_id")
			}
			// A session that already completed or expired cannot be cancelled,
			// and CPA says so rather than pretending it was.
			if strings.HasPrefix(state.cancelled, "already-done") {
				_, _ = writer.Write([]byte(`{"status":"ok","cancelled":false}`))
				return
			}
			_, _ = writer.Write([]byte(`{"status":"ok","cancelled":true}`))
		case path == "/v8/management/routing/cooldown/reset":
			var body map[string]string
			_ = json.NewDecoder(request.Body).Decode(&body)
			state.resetIndex = body["auth_index"]
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case path == "/v8/management/credentials":
			state.lastCredsQuery = request.URL.RawQuery
			if state.credentialsError != 0 {
				writer.WriteHeader(state.credentialsError)
				_, _ = writer.Write([]byte(`{"error":"credentials unavailable"}`))
				return
			}
			if state.credentialsBody != "" {
				_, _ = writer.Write([]byte(state.credentialsBody))
				return
			}
			_, _ = writer.Write([]byte(`{"files":[{"id":"af-1","name":"claude.json","auth_index":"cpa-auth-idx-1","provider":"claude","quota":{"signals":{"remaining":"1000"}},"model_quotas":{"claude-sonnet":{"signals":{"status":"healthy"}}}}]}`))
		default:
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	db, err := repository.Open(context.Background(), apiMemoryDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := repository.New(db)
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}

	ciphertext, nonce, err := cipher.Encrypt([]byte("cpa-key"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default",
		BaseURL:                 cpaServer.URL,
		ManagementKeyCiphertext: ciphertext,
		ManagementKeyNonce:      nonce,
		CreatedAt:               now,
		UpdatedAt:               now,
	}); err != nil {
		t.Fatal(err)
	}

	authManager, err := auth.New("management-secret-value", "/omc", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(config.Config{BasePath: "/omc", Version: "test"}, repo, cipher, nil, authManager)
	appServer := httptest.NewServer(handler.Router())
	t.Cleanup(appServer.Close)

	client := signedInClient(t, appServer.URL+"/omc/api/auth/login", "management-secret-value")

	return client, appServer.URL, state, repo
}

func TestOAuthStatusFailureMessage(t *testing.T) {
	t.Parallel()
	client, baseURL, state, _ := startOAuthTestServer(t)
	for _, test := range []struct {
		name     string
		upstream map[string]any
		status   string
		message  string
	}{
		{
			name:     "plugin failure reason",
			upstream: map[string]any{"status": "error", "error": "no active GLM Coding Plan or ZCode gift plan"},
			status:   "error", message: "no active GLM Coding Plan or ZCode gift plan",
		},
		{
			name:     "account diagnostic remains actionable",
			upstream: map[string]any{"status": "error", "error": "account has no active plan"},
			status:   "error", message: "account has no active plan",
		},
		{
			name:     "message takes precedence",
			upstream: map[string]any{"status": "error", "message": "  missing login response field  ", "error": "other failure"},
			status:   "error", message: "missing login response field",
		},
		{
			name:     "blank message falls back to error",
			upstream: map[string]any{"status": "error", "message": " \t ", "error": "  HTTP 401 code 1001  "},
			status:   "error", message: "HTTP 401 code 1001",
		},
		{
			name:     "failure alias",
			upstream: map[string]any{"status": " Failed ", "error": "plan required"},
			status:   "error", message: "plan required",
		},
		{
			name:     "no reason retains frontend fallback",
			upstream: map[string]any{"status": "error", "message": " ", "error": "\t"},
			status:   "error",
		},
		{
			name:     "success omits upstream text",
			upstream: map[string]any{"status": "success", "message": "private account", "error": "private code"},
			status:   "ok",
		},
		{
			name:     "pending omits upstream text",
			upstream: map[string]any{"status": "pending", "message": "private account", "error": "private code", "auth_id": "runtime-pending-1", "saved": true, "adopted": false, "adoption_error": "should stay hidden"},
			status:   "wait",
		},
		{
			name:     "redacts OAuth material and account details",
			upstream: map[string]any{"status": "error", "error": `access_token=fixture-token; code="fixture-code"; state=fixture-state; session_id=fixture-session; account_id=fixture-account; person@example.test; https://user:pass@callback.example.test/path?code=fixture-url-code&state=fixture-url-state ; Bearer fixture-bearer`},
			status:   "error", message: `access_token=[redacted]; code=[redacted]; state=[redacted]; session_id=[redacted]; account_id=[redacted]; [redacted]; https://callback.example.test/path ; Bearer [redacted]`,
		},
		{
			name:     "redacts echoed session identity",
			upstream: map[string]any{"status": "error", "error": "flow fixture-oauth-state failed"},
			status:   "error", message: "flow [redacted] failed",
		},
		{
			name:     "bounded Unicode reason",
			upstream: map[string]any{"status": "error", "error": strings.Repeat("套餐缺失", 100)},
			status:   "error", message: strings.Repeat("套餐缺失", 75),
		},
		{
			name:     "redaction precedes truncation",
			upstream: map[string]any{"status": "error", "error": strings.Repeat("x", 280) + " access_token=" + strings.Repeat("s", 100)},
			status:   "error", message: strings.Repeat("x", 280) + " access_token=[redac",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			state.mu.Lock()
			state.statusResponse = test.upstream
			state.mu.Unlock()
			response, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/oauth/status?state=fixture-oauth-state")
			if response.StatusCode != http.StatusOK || response.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("poll OAuth status = %d headers %v body %s", response.StatusCode, response.Header, raw)
			}
			var got map[string]string
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			wantFields := 1
			if test.message != "" {
				wantFields++
			}
			if len(got) != wantFields || got["status"] != test.status || got["message"] != test.message {
				t.Fatalf("OAuth status = %s, want status %q message %q", raw, test.status, test.message)
			}
			if !utf8.ValidString(got["message"]) || utf8.RuneCountInString(got["message"]) > 300 {
				t.Fatalf("failure message is not bounded UTF-8: %q", got["message"])
			}
		})
	}
}

func TestOAuthFlowLifecycle(t *testing.T) {
	t.Parallel()
	client, baseURL, state, repo := startOAuthTestServer(t)

	// 1. List OAuth providers
	resp, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/oauth/providers")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list providers status = %d body %s", resp.StatusCode, payload)
	}
	var provRes struct {
		Providers []OAuthProviderDTO `json:"providers"`
	}
	if err := json.Unmarshal(payload, &provRes); err != nil || len(provRes.Providers) < 3 {
		t.Fatalf("unexpected providers response: %s", payload)
	}

	// 2. Start OAuth flow for codex
	startBody := `{"provider":"codex"}`
	resp, payload = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/start", startBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("start oauth status = %d body %s", resp.StatusCode, payload)
	}
	var startRes struct {
		URL       string `json:"url"`
		State     string `json:"state"`
		SessionID string `json:"session_id"`
		Provider  string `json:"provider"`
	}
	if err := json.Unmarshal(payload, &startRes); err != nil || startRes.URL == "" || startRes.SessionID != "cpa-state-webui" || startRes.State != "cpa-state-webui" {
		t.Fatalf("invalid start response: %s", payload)
	}

	// 2b. Reject invalid provider
	badResp, _ := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/start", `{"provider":"../../bad"}`)
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad provider, got %d", badResp.StatusCode)
	}

	// 3. Poll OAuth status with state
	statusURL := fmt.Sprintf("%s/omc/api/v1/management/oauth/status?state=%s", baseURL, startRes.State)
	resp, payload = getJSON(t, client, statusURL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("poll oauth status = %d body %s", resp.StatusCode, payload)
	}
	var pollRes struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(payload, &pollRes); err != nil || pollRes.Status != "wait" || pollRes.Message != "" {
		t.Fatalf("unexpected poll status: %s", payload)
	}

	// Session routing must be preserved without reflecting private state in text.
	state.mu.Lock()
	polledState := state.lastStatusState
	state.mu.Unlock()
	if polledState != startRes.State {
		t.Fatalf("polled state = %q, want the active authorization", polledState)
	}

	// 3b. Legacy CPA aliases ("success"/"pending") normalize to the facade contract.
	if got := normalizeOAuthStatus("success"); got != "ok" {
		t.Fatalf("normalize success = %q, want ok", got)
	}
	if got := normalizeOAuthStatus("pending"); got != "wait" {
		t.Fatalf("normalize pending = %q, want wait", got)
	}
	if got := normalizeOAuthStatus("ok"); got != "ok" {
		t.Fatalf("normalize ok = %q, want ok", got)
	}

	// 4. Reject legacy code/state callback without redirect_url
	legacyBody := `{"code":"oauth-code-1234","state":"csrf-state-5678"}`
	resp, _ = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/callback", legacyBody)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for legacy code/state callback without redirect_url, got %d", resp.StatusCode)
	}

	// 4b. Handle OAuth callback with provider & redirect_url
	redirectBody := `{"provider":"codex","redirect_url":"http://127.0.0.1:56121/callback?code=xyz&state=abc"}`
	resp, _ = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/callback", redirectBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("redirect callback status = %d", resp.StatusCode)
	}
	state.mu.Lock()
	lastRedirectCb := state.lastCallback
	state.mu.Unlock()
	if lastRedirectCb["provider"] != "codex" || lastRedirectCb["redirect_url"] != "http://127.0.0.1:56121/callback?code=xyz&state=abc" {
		t.Fatalf("CPA received wrong redirect callback: %#v", lastRedirectCb)
	}
	if len(lastRedirectCb) != 2 || lastRedirectCb["code"] != "" || lastRedirectCb["state"] != "" {
		t.Fatalf("redirect callback must only carry provider and redirect_url, got: %#v", lastRedirectCb)
	}

	// 4c. Propagate upstream CPA error faithfully
	errBody := `{"provider":"codex","redirect_url":"http://127.0.0.1:56121/callback?error=invalid"}`
	resp, payload = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/callback", errBody)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected error propagation status = 502, got %d body %s", resp.StatusCode, payload)
	}

	// 4d. A repeated submission after the CPA auto-callback completed the
	// flow must be idempotent: CPA answers 409, the facade re-checks the
	// session state (now ok) and reports success with completed=true.
	replayBody := `{"provider":"codex","redirect_url":"http://127.0.0.1:8317/codex/callback?code=replayed&state=already-done"}`
	resp, replayPayload := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/callback", replayBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected idempotent success status = 200, got %d body %s", resp.StatusCode, replayPayload)
	}
	var replayRes struct {
		Status    string `json:"status"`
		Completed bool   `json:"completed"`
	}
	if err := json.Unmarshal(replayPayload, &replayRes); err != nil || replayRes.Status != "ok" || !replayRes.Completed {
		t.Fatalf("expected completed replay response, got %s", replayPayload)
	}

	// 5. Cancel OAuth session with state
	cancelURL := fmt.Sprintf("%s/omc/api/v1/management/oauth/session?state=%s", baseURL, startRes.State)
	resp, cancelPayload := doJSON(t, client, http.MethodDelete, cancelURL, "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel status = %d", resp.StatusCode)
	}
	state.mu.Lock()
	cancelledID := state.cancelled
	state.mu.Unlock()
	if cancelledID != startRes.State {
		t.Fatalf("CPA cancel session mismatch: %s vs %s", cancelledID, startRes.State)
	}
	var cancelRes struct {
		Cancelled bool `json:"cancelled"`
	}
	if err := json.Unmarshal(cancelPayload, &cancelRes); err != nil || !cancelRes.Cancelled {
		t.Fatalf("expected a confirmed cancellation, got %s", cancelPayload)
	}

	// 5a. A session CPA could not cancel must not be reported as cancelled: the
	// console would otherwise claim a sign-in was abandoned that may have just
	// saved a credential.
	resp, payload = doJSON(t, client, http.MethodDelete, baseURL+"/omc/api/v1/management/oauth/session?state=already-done", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("uncancellable session status = %d body %s", resp.StatusCode, payload)
	}
	var uncancelledRes struct {
		Cancelled bool `json:"cancelled"`
	}
	if err := json.Unmarshal(payload, &uncancelledRes); err != nil || uncancelledRes.Cancelled {
		t.Fatalf("expected cancelled=false for a finished session, got %s", payload)
	}

	// 5b. Start OAuth flow without state from CPA (verifies no random UUID generated)
	noStateResp, noStatePayload := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/start", `{"provider":"nostate"}`)
	if noStateResp.StatusCode != http.StatusOK {
		t.Fatalf("nostate start status = %d", noStateResp.StatusCode)
	}
	var noStateRes struct {
		URL       string `json:"url"`
		State     string `json:"state"`
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(noStatePayload, &noStateRes); err != nil || noStateRes.State != "" || noStateRes.SessionID != "" {
		t.Fatalf("expected empty state and session_id when CPA returns none, got %#v", noStateRes)
	}

	// 6. Verify audit records
	events, err := repo.ListAuditEvents(context.Background(), 10)
	if err != nil || len(events) == 0 {
		t.Fatalf("audit events missing: %v", err)
	}
	actions := make(map[string]bool)
	for _, e := range events {
		actions[e.Action] = true
	}
	for _, act := range []string{"oauth.start", "oauth.callback", "oauth.cancel"} {
		if !actions[act] {
			t.Errorf("expected audit action %s, got %#v", act, events)
		}
	}
}

func TestQuotaOverviewAndReset(t *testing.T) {
	t.Parallel()
	client, baseURL, state, repo := startOAuthTestServer(t)

	// 1. GET quota overview
	resp, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/quota")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get quota status = %d body %s", resp.StatusCode, payload)
	}
	var qRes struct {
		Quotas []QuotaItemDTO `json:"quotas"`
		Total  int            `json:"total"`
	}
	if err := json.Unmarshal(payload, &qRes); err != nil || len(qRes.Quotas) != 1 {
		t.Fatalf("unexpected quota overview: %s", payload)
	}
	item := qRes.Quotas[0]
	if item.AuthIndex != "cpa-auth-idx-1" || item.Quota == nil {
		t.Fatalf("quota item mismatch: %#v", item)
	}

	// 2. POST reset-quota with valid auth_index
	resetBody := `{"auth_index":"cpa-auth-idx-1"}`
	resp, _ = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/quota/reset", resetBody)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("reset quota status = %d", resp.StatusCode)
	}
	state.mu.Lock()
	resetAuth := state.resetIndex
	state.mu.Unlock()
	if resetAuth != "cpa-auth-idx-1" {
		t.Fatalf("CPA received wrong auth_index for reset: %s", resetAuth)
	}

	// 3. POST reset-quota with empty auth_index must return 400
	resp, _ = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/quota/reset", `{"auth_index":""}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty auth_index, got %d", resp.StatusCode)
	}

	// 4. Verify audit for quota.reset
	events, err := repo.ListAuditEvents(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	foundReset := false
	for _, e := range events {
		if e.Action == "quota.reset" && e.TargetID == "cpa-auth-idx-1" {
			foundReset = true
			break
		}
	}
	if !foundReset {
		t.Fatalf("expected audit for quota.reset, got %#v", events)
	}
}

// The OAuth registry decides three things per provider: which management path is
// called, which flow shape the console renders, and whether CPA is asked to open
// its loopback callback. A provider wired into only one of those places works
// until the moment it is used, so the wiring is asserted here rather than
// discovered on the login page.
func TestOAuthProviderRegistryWiring(t *testing.T) {
	t.Parallel()
	client, baseURL, state, _ := startOAuthTestServer(t)

	resp, payload := getJSON(t, client, baseURL+"/omc/api/v1/management/oauth/providers")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list providers status = %d body %s", resp.StatusCode, payload)
	}
	var listRes struct {
		Providers []OAuthProviderDTO `json:"providers"`
	}
	if err := json.Unmarshal(payload, &listRes); err != nil {
		t.Fatal(err)
	}
	flows := make(map[string]string, len(listRes.Providers))
	names := make(map[string]string, len(listRes.Providers))
	for _, provider := range listRes.Providers {
		flows[provider.ID] = provider.Flow
		names[provider.ID] = provider.Name
	}
	if flows["devin"] != "redirect" {
		t.Fatalf("devin flow = %q, want redirect", flows["devin"])
	}
	if flows["meta"] != "device" {
		t.Fatalf("meta flow = %q, want device", flows["meta"])
	}
	if flows["copilot"] != "device" || names["copilot"] != "GitHub Copilot" {
		t.Fatalf("copilot provider = (%q, %q), want (device, GitHub Copilot)", flows["copilot"], names["copilot"])
	}
	if flows["google-ultra"] != "redirect" || names["google-ultra"] != "Google AI Ultra" {
		t.Fatalf("google-ultra provider = (%q, %q), want (redirect, Google AI Ultra)", flows["google-ultra"], names["google-ultra"])
	}
	if flows["kimi"] != "device" || flows["codex"] != "redirect" {
		t.Fatalf("existing providers changed flow: %#v", flows)
	}

	// The loopback flag is what makes CPA serve the redirect locally. Devin needs
	// it, and a device grant must never receive it: there is no redirect for a
	// forwarder to receive, and asking would make CPA bind an unused port.
	isWebUIFor := func(provider string) string {
		state.mu.Lock()
		state.lastAuthURLQuery = ""
		state.mu.Unlock()
		body := `{"provider":"` + provider + `"}`
		resp, payload := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/start", body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("start %s status = %d body %s", provider, resp.StatusCode, payload)
		}
		state.mu.Lock()
		defer state.mu.Unlock()
		return state.lastAuthURLQuery
	}

	if query := isWebUIFor("devin"); query != "true" {
		t.Fatalf("devin is_webui = %q, want true", query)
	}
	if query := isWebUIFor("google-ultra"); query != "true" {
		t.Fatalf("google-ultra is_webui = %q, want true", query)
	}
	if query := isWebUIFor("meta"); query != "" {
		t.Fatalf("meta must not request the loopback callback, got is_webui=%q", query)
	}
	if query := isWebUIFor("copilot"); query != "" {
		t.Fatalf("copilot must not request the loopback callback, got is_webui=%q", query)
	}

	// A device grant's code and flow reach the browser, which is what lets the
	// card show the code the operator has to confirm.
	_, payload = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/start", `{"provider":"meta"}`)
	var metaStart struct {
		Flow     string `json:"flow"`
		UserCode string `json:"user_code"`
		Expires  int    `json:"expires_in"`
	}
	if err := json.Unmarshal(payload, &metaStart); err != nil {
		t.Fatal(err)
	}
	if metaStart.Flow != "device" || metaStart.UserCode != "META-1234" || metaStart.Expires != 900 {
		t.Fatalf("device grant metadata was dropped: %s", payload)
	}

	// Copilot uses the same device-code projection and never forwards tokens across the facade.
	_, payload = doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/start", `{"provider":"copilot"}`)
	var copilotStart StartOAuthResponseDTO
	if err := json.Unmarshal(payload, &copilotStart); err != nil {
		t.Fatal(err)
	}
	if copilotStart.Provider != "copilot" || copilotStart.URL != "https://github.com/login/device" || copilotStart.Flow != "device" || copilotStart.UserCode != "WDJB-MJHT" || copilotStart.ExpiresIn != 900 || copilotStart.State == "" || copilotStart.SessionID != copilotStart.State {
		t.Fatalf("copilot device grant metadata was dropped: %s", payload)
	}
	for _, secret := range []string{"OPAQUE-COPILOT-TOKEN", "OPAQUE-COPILOT-REFRESH", "access_token", "refresh_token"} {
		if strings.Contains(string(payload), secret) {
			t.Fatalf("copilot start response leaked %q: %s", secret, payload)
		}
	}
}

// The facade is the lowest layer that can prove request forwarding, mandatory
// attempt auditing, and the response/audit boundary together.
func TestOAuthStartProxyBoundary(t *testing.T) {
	t.Parallel()
	const proxyURL = "socks5h://route-user:route-pass@127.0.0.1:1080"
	for _, scenario := range []string{"selected", "default", "invalid", "query", "audit", "missing", "method", "unimplemented", "rejected", "reflected"} {
		t.Run(scenario, func(t *testing.T) {
			client, baseURL, state, repo := startOAuthTestServer(t)
			body := `{"provider":"anthropic","proxy_url":"` + proxyURL + `"}`
			endpoint := baseURL + "/omc/api/v1/management/oauth/start"
			wantStatus, wantCalls := http.StatusOK, 1
			switch scenario {
			case "default":
				body = `{"provider":"anthropic"}`
			case "invalid":
				body = `{"provider":"anthropic","proxy_url":"http://route-user:route-pass@host:0"}`
				wantStatus, wantCalls = 400, 0
			case "query":
				endpoint += "?proxy_url=forbidden"
				wantStatus, wantCalls = 400, 0
			case "audit":
				_, err := repo.SQL().Exec(`CREATE TRIGGER reject_oauth_attempt BEFORE INSERT ON audit_events WHEN NEW.action = 'oauth.start' AND NEW.result = 'attempt' BEGIN SELECT RAISE(FAIL, 'audit unavailable'); END`)
				if err != nil {
					t.Fatal(err)
				}
				wantStatus, wantCalls = 500, 0
			case "missing":
				state.startStatus = 404
				wantStatus = 501
			case "method":
				state.startStatus = 405
				wantStatus = 501
			case "unimplemented":
				state.startStatus = 501
				wantStatus = 501
			case "rejected":
				state.startStatus = 400
				wantStatus = 502
			case "reflected":
				state.startStatus = 200
				wantStatus = 502
			}
			if state.startStatus != 0 {
				state.startResponse = `{"url":"https://auth.example.test/?proxy_url=` + proxyURL + `","state":"route-pass","error":"` + proxyURL + `"}`
			}
			if scenario == "invalid" {
				for _, invalid := range []string{"://bad-url", "not-a-url", "ftp://127.0.0.1:21", "http://:8080", "http://127.0.0.1:99999", "http://127.0.0.1:0", "http://127.0.0.1:", "socks5://127.0.0.1", "socks5h://127.0.0.1", "direct", "none", "https://proxy.example.test/path", "https://proxy.example.test/?q=value", "https://proxy.example.test/#fragment", "http://route-user:route-pass@host:bad"} {
					requestBody, _ := json.Marshal(map[string]string{"provider": "codex", "proxy_url": invalid})
					response, _ := doJSON(t, client, http.MethodPost, endpoint, string(requestBody))
					if response.StatusCode != 400 {
						t.Fatal("invalid session proxy must be rejected before CPA")
					}
				}
			}
			response, payload := doJSON(t, client, http.MethodPost, endpoint, body)
			if response.StatusCode != wantStatus {
				t.Fatalf("status = %d, want %d", response.StatusCode, wantStatus)
			}
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.startCalls != wantCalls {
				t.Fatalf("OAuth calls = %d, want %d", state.startCalls, wantCalls)
			}
			if scenario == "selected" {
				want := `{"is_webui":true,"provider":"claude","proxy_url":"` + proxyURL + `"}`
				got, _ := json.Marshal(state.startBody)
				if state.startMethod != http.MethodPost || state.startQuery != "" || string(got) != want {
					t.Fatal("selected proxy must use the exact mapped POST JSON contract without a query")
				}
			}
			if scenario == "default" && (state.startMethod != http.MethodGet || state.startBody != nil) {
				t.Fatal("omission must preserve the GET default")
			}
			events, err := repo.ListAuditEvents(context.Background(), 10)
			if err != nil {
				t.Fatal(err)
			}
			auditJSON, _ := json.Marshal(events)
			for _, surface := range []string{string(payload), string(auditJSON)} {
				for _, secret := range []string{proxyURL, "route-user", "route-pass"} {
					if strings.Contains(surface, secret) {
						t.Fatal("proxy material escaped into a response or audit")
					}
				}
			}
			startEvents := events[:0]
			for _, event := range events {
				if event.Action == "oauth.start" {
					startEvents = append(startEvents, event)
				}
			}
			if wantCalls > 0 && (len(startEvents) != 2 || startEvents[1].Result != "attempt") {
				t.Fatal("start requires an attempt audit before its result")
			}
			if wantStatus == 501 && !strings.Contains(string(payload), "oauth_proxy_upgrade_required") {
				t.Fatal("selected proxy on older CPA needs an explicit upgrade error")
			}
		})
	}
}

func TestOAuthStatusCompletedOutcomeProjection(t *testing.T) {
	t.Parallel()
	client, baseURL, state, _ := startOAuthTestServer(t)

	t.Run("saved_and_adopted_resolves_auth_id_without_leaking_runtime_id", func(t *testing.T) {
		state.mu.Lock()
		state.credentialsError = 0
		state.credentialsBody = `{"files":[{"id":"runtime-claude-secret-99","name":"claude-team.json","auth_index":"idx-claude-99","provider":"claude"},{"id":"runtime-claude-other","name":"claude-other.json","auth_index":"idx-claude-other","provider":"claude"}]}`
		state.statusResponse = map[string]any{
			"status":             "ok",
			"auth_id":            "runtime-claude-secret-99",
			"saved":              true,
			"adopted":            true,
			"recovery_stage":     "loaded",
			"renewal_state":      "awaiting_first_renewal",
			"requires_sign_in":   false,
			"inference_verified": false,
			"renewal_verified":   false,
			"quota_blocked":      false,
		}
		state.mu.Unlock()

		response, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/oauth/status?state=claude-state-1")
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d body %s", response.StatusCode, raw)
		}
		if strings.Contains(string(raw), "runtime-claude-secret-99") || strings.Contains(string(raw), `"auth_id"`) {
			t.Fatalf("raw auth_id leaked into browser status DTO: %s", raw)
		}
		var got OAuthStatusResponseDTO
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Status != "ok" || got.Outcome == nil || got.Outcome.Credential == nil {
			t.Fatalf("missing resolved outcome: %s", raw)
		}
		if got.Outcome.Credential.Name != "claude-team.json" || got.Outcome.Credential.AuthIndex != "idx-claude-99" {
			t.Fatalf("credential = %+v, want claude-team.json / idx-claude-99", got.Outcome.Credential)
		}
		if got.Outcome.Saved == nil || !*got.Outcome.Saved || got.Outcome.Adopted == nil || !*got.Outcome.Adopted {
			t.Fatalf("saved/adopted = %v/%v, want true/true", got.Outcome.Saved, got.Outcome.Adopted)
		}
		if got.Outcome.RecoveryStage != "loaded" || got.Outcome.RenewalState != "awaiting_first_renewal" {
			t.Fatalf("stage/renewal = %q/%q", got.Outcome.RecoveryStage, got.Outcome.RenewalState)
		}
		if got.Outcome.RequiresSignIn == nil || *got.Outcome.RequiresSignIn ||
			got.Outcome.InferenceVerified == nil || *got.Outcome.InferenceVerified ||
			got.Outcome.RenewalVerified == nil || *got.Outcome.RenewalVerified ||
			got.Outcome.QuotaBlocked == nil || *got.Outcome.QuotaBlocked {
			t.Fatalf("explicit false booleans were lost: %s", raw)
		}
		state.mu.Lock()
		credsQuery := state.lastCredsQuery
		state.mu.Unlock()
		if credsQuery != "name=runtime-claude-secret-99" {
			t.Fatalf("credentials lookup query = %q, want name=runtime-claude-secret-99", credsQuery)
		}
	})

	t.Run("saved_not_adopted_sanitizes_errors_and_handles_missing_runtime_entry", func(t *testing.T) {
		state.mu.Lock()
		state.credentialsError = 0
		state.credentialsBody = `{"files":[]}`
		state.statusResponse = map[string]any{
			"status":             "ok",
			"auth_id":            "runtime-antigravity-42",
			"saved":              true,
			"adopted":            false,
			"recovery_stage":     "credential_saved",
			"renewal_state":      "https://evil.test/?token=SECRET-ENUM",
			"adoption_error":     "Credential saved for runtime-antigravity-42 (alice@example.test) but adoption failed: Bearer OPAQUE-SECRET state=state-secret-42",
			"verification_error": "Verify failed for auth_id=runtime-antigravity-42 access_token=OPAQUE-VERIFY",
		}
		state.mu.Unlock()

		response, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/oauth/status?state=state-secret-42")
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d body %s", response.StatusCode, raw)
		}
		for _, forbidden := range []string{"runtime-antigravity-42", "alice@example.test", "OPAQUE-SECRET", "OPAQUE-VERIFY", "state-secret-42", "SECRET-ENUM"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("response leaked %q: %s", forbidden, raw)
			}
		}
		var got OAuthStatusResponseDTO
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Outcome == nil || got.Outcome.Credential != nil {
			t.Fatalf("expected unadopted outcome without matched credential: %s", raw)
		}
		if got.Outcome.Saved == nil || !*got.Outcome.Saved || got.Outcome.Adopted == nil || *got.Outcome.Adopted {
			t.Fatalf("saved/adopted = %v/%v, want true/false", got.Outcome.Saved, got.Outcome.Adopted)
		}
		if got.Outcome.RecoveryStage != "credential_saved" || got.Outcome.RenewalState != "" {
			t.Fatalf("stage/renewal = %q/%q", got.Outcome.RecoveryStage, got.Outcome.RenewalState)
		}
		if !strings.Contains(got.Outcome.AdoptionError, "adoption failed") || !strings.Contains(got.Outcome.VerificationError, "Verify failed") {
			t.Fatalf("sanitized messages dropped actionable reason: %+v", got.Outcome)
		}
	})

	t.Run("short_alphanumeric_auth_id_is_redacted_without_shape_heuristic", func(t *testing.T) {
		state.mu.Lock()
		state.credentialsError = 0
		state.credentialsBody = `{"files":[]}`
		state.statusResponse = map[string]any{
			"status":             "ok",
			"auth_id":            "abcd",
			"saved":              true,
			"adopted":            false,
			"recovery_stage":     "credential_saved",
			"adoption_error":     "Cannot load abcd",
			"verification_error": "Verify failed for abcd",
		}
		state.mu.Unlock()

		response, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/oauth/status?state=short-id-state")
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d body %s", response.StatusCode, raw)
		}
		if strings.Contains(string(raw), "abcd") {
			t.Fatalf("short runtime auth_id leaked into response: %s", raw)
		}
		var got OAuthStatusResponseDTO
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Outcome == nil || got.Outcome.AdoptionError != "Cannot load [redacted]" || got.Outcome.VerificationError != "Verify failed for [redacted]" {
			t.Fatalf("unexpected redacted errors: %+v", got.Outcome)
		}
	})

	t.Run("adoption_failed_and_lookup_error_still_return_200_outcome", func(t *testing.T) {
		state.mu.Lock()
		state.credentialsError = http.StatusBadGateway
		state.statusResponse = map[string]any{
			"status":         "ok",
			"auth_id":        "runtime-devin-7",
			"saved":          false,
			"adopted":        false,
			"recovery_stage": "unknown_stage_secret",
			"adoption_error": "Runtime rejected credential",
		}
		state.mu.Unlock()

		response, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/oauth/status?state=devin-state-7")
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d body %s", response.StatusCode, raw)
		}
		if strings.Contains(string(raw), "runtime-devin-7") || strings.Contains(string(raw), "unknown_stage_secret") {
			t.Fatalf("response leaked raw fields: %s", raw)
		}
		var got OAuthStatusResponseDTO
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Outcome == nil || got.Outcome.Credential != nil || got.Outcome.Saved == nil || *got.Outcome.Saved || got.Outcome.Adopted == nil || *got.Outcome.Adopted {
			t.Fatalf("unexpected outcome: %s", raw)
		}
		if got.Outcome.RecoveryStage != "" || got.Outcome.AdoptionError != "Runtime rejected credential" {
			t.Fatalf("unexpected stage/error: %+v", got.Outcome)
		}
	})

	t.Run("ambiguous_auth_id_match_omits_credential_ref", func(t *testing.T) {
		state.mu.Lock()
		state.credentialsError = 0
		state.credentialsBody = `{"files":[{"id":"dup-id-1","name":"a.json","auth_index":"idx-a"},{"id":"dup-id-1","name":"b.json","auth_index":"idx-b"}]}`
		state.statusResponse = map[string]any{
			"status":  "ok",
			"auth_id": "dup-id-1",
			"saved":   true,
			"adopted": true,
		}
		state.mu.Unlock()

		response, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/oauth/status?state=dup-state")
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d body %s", response.StatusCode, raw)
		}
		var got OAuthStatusResponseDTO
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Outcome == nil || got.Outcome.Credential != nil || got.Outcome.Adopted == nil || !*got.Outcome.Adopted {
			t.Fatalf("ambiguous match must omit credential ref while preserving outcome: %s", raw)
		}
	})

	t.Run("missing_id_entry_never_echoes_raw_auth_id_as_name", func(t *testing.T) {
		state.mu.Lock()
		state.credentialsError = 0
		state.credentialsBody = `{"files":[{"name":"raw-runtime-id-99","auth_index":"idx-no-id"}]}`
		state.statusResponse = map[string]any{
			"status":  "ok",
			"auth_id": "raw-runtime-id-99",
			"saved":   true,
			"adopted": true,
		}
		state.mu.Unlock()

		response, raw := getJSON(t, client, baseURL+"/omc/api/v1/management/oauth/status?state=no-id-state")
		if response.StatusCode != http.StatusOK {
			t.Fatalf("status = %d body %s", response.StatusCode, raw)
		}
		if strings.Contains(string(raw), "raw-runtime-id-99") {
			t.Fatalf("raw auth_id leaked via name-only fallback: %s", raw)
		}
		var got OAuthStatusResponseDTO
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Outcome == nil || got.Outcome.Credential != nil {
			t.Fatalf("entry without id must not produce credential ref: %s", raw)
		}
	})

	t.Run("callback_replay_preserves_resolved_completion_outcome", func(t *testing.T) {
		state.mu.Lock()
		state.credentialsError = 0
		state.credentialsBody = `{"files":[{"id":"runtime-replay-1","name":"devin-main.json","auth_index":"idx-devin-1","provider":"devin"}]}`
		state.statusResponse = map[string]any{
			"status":         "ok",
			"auth_id":        "runtime-replay-1",
			"saved":          true,
			"adopted":        true,
			"recovery_stage": "loaded",
		}
		state.mu.Unlock()

		replayBody := `{"provider":"devin","redirect_url":"http://127.0.0.1:8317/devin/callback?code=replayed&state=already-done"}`
		response, raw := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/oauth/callback", replayBody)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("replay status = %d body %s", response.StatusCode, raw)
		}
		if strings.Contains(string(raw), "runtime-replay-1") {
			t.Fatalf("callback replay leaked raw auth_id: %s", raw)
		}
		var got OAuthCallbackResponseDTO
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if !got.Completed || got.Outcome == nil || got.Outcome.Credential == nil || got.Outcome.Credential.Name != "devin-main.json" || got.Outcome.Credential.AuthIndex != "idx-devin-1" {
			t.Fatalf("callback replay dropped outcome: %s", raw)
		}
	})
}
