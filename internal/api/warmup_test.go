package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/capability"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

type warmupFixture struct {
	provider string
	models   []string
	// oauthProvider is the login portal CPA reports for the credential, when it reports one.
	oauthProvider string
	// credentialFile is what CPA serves when the credential file is downloaded.
	credentialFile string
	// globalAliases is CPA's oauth model-alias map as JSON.
	globalAliases     string
	onVerify          func(name, authIndex, model string)
	verifyStatus      int
	verifyReason      string
	isTimedOut        bool
	isActive          bool
	isSlidingWhenIdle bool
	isDisabled        bool
	isUnavailable     bool
	failCredReads     bool
	usageHTTPStatus   int
	agFiveRemaining   float64
	agWeeklyRemaining float64
	agFiveResetAt     time.Time
	agWeeklyResetAt   time.Time
	clockFn           func() time.Time
	resetAt           time.Time
	mu                sync.Mutex
	sends             int
	modelReads        int
	usageReads        int
	// cpaRequests counts every request the fake CPA answers past its version probe.
	cpaRequests   int
	lastModel     string
	lastAuthIndex string
	entered       chan struct{}
	release       chan struct{}
}

func newWarmupHandler(t *testing.T, fixture *warmupFixture) *Handler {
	t.Helper()
	provider := fixture.provider
	if provider == "" {
		provider = "claude"
	}
	models := fixture.models
	if len(models) == 0 {
		switch provider {
		case "codex":
			models = []string{"gpt-5.4", "gpt-5.4-mini"}
		case "antigravity":
			models = []string{"gemini-3.8-flash", "gemini-4-carbon"}
		default:
			models = []string{"claude-haiku-4-5", "claude-sonnet-4-6"}
		}
	}
	modelItems := make([]map[string]string, 0, len(models))
	for _, m := range models {
		modelItems = append(modelItems, map[string]string{"id": m})
	}
	modelsJSON, _ := json.Marshal(map[string]any{"models": modelItems})
	var handler *Handler
	currentClock := func() time.Time {
		if fixture.clockFn != nil {
			return fixture.clockFn().UTC()
		}
		if handler != nil {
			return handler.now().UTC()
		}
		return time.Now().UTC()
	}

	server := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		fixture.mu.Lock()
		fixture.cpaRequests++
		fixture.mu.Unlock()
		switch request.URL.Path {
		case "/v8/management/credentials":
			fixture.mu.Lock()
			isDisabled := fixture.isDisabled
			isUnavailable := fixture.isUnavailable
			failCred := fixture.failCredReads
			fixture.mu.Unlock()
			if failCred {
				writer.WriteHeader(http.StatusBadGateway)
				_, _ = writer.Write([]byte(`{"error":"upstream_down"}`))
				return
			}
			projectField := ""
			if provider == "antigravity" {
				projectField = `,"project_id":"ag-test-project"`
			}
			_, _ = fmt.Fprintf(writer, `{"files":[{"id":"%s-file","name":"%s.json","type":"%s","provider":"%s","oauth_provider":"%s","auth_index":"exact-%s","source":"file","disabled":%t,"unavailable":%t%s}]}`, provider, provider, provider, provider, fixture.oauthProvider, provider, isDisabled, isUnavailable, projectField)
		case "/v8/management/credentials/models":
			fixture.mu.Lock()
			fixture.modelReads++
			fixture.mu.Unlock()
			_, _ = writer.Write(modelsJSON)
		case "/v8/management/credentials/verify":
			var payload struct {
				Name      string `json:"name"`
				AuthIndex string `json:"auth_index"`
				Model     string `json:"model"`
			}
			_ = json.NewDecoder(request.Body).Decode(&payload)
			now := currentClock()
			fixture.mu.Lock()
			fixture.sends++
			fixture.lastModel = payload.Model
			fixture.lastAuthIndex = payload.AuthIndex
			isTimedOut := fixture.isTimedOut
			verifyStatus := fixture.verifyStatus
			verifyReason := fixture.verifyReason
			if verifyStatus == 0 && verifyReason == "" && !isTimedOut {
				fixture.isActive = true
				if fixture.resetAt.IsZero() || !fixture.resetAt.After(now) {
					fixture.resetAt = now.Add(5 * time.Hour)
				}
			}
			fixture.mu.Unlock()
			if fixture.onVerify != nil {
				fixture.onVerify(payload.Name, payload.AuthIndex, payload.Model)
			}
			if fixture.entered != nil {
				close(fixture.entered)
				select {
				case <-fixture.release:
				case <-request.Context().Done():
				}
			}
			if isTimedOut {
				writer.WriteHeader(http.StatusGatewayTimeout)
				_, _ = writer.Write([]byte(`{"error":"upstream timeout"}`))
				return
			}
			if verifyStatus != 0 || verifyReason != "" {
				status := verifyStatus
				if status == 0 {
					status = 429
				}
				reason := verifyReason
				if reason == "" {
					reason = "rate_limited"
				}
				_ = json.NewEncoder(writer).Encode(map[string]any{
					"verified":    false,
					"status_code": status,
					"reason":      reason,
					"model":       payload.Model,
				})
				return
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"verified":    true,
				"status_code": 200,
				"model":       payload.Model,
			})
		case "/v8/management/requests/api-call":
			var payload struct {
				AuthIndex string `json:"auth_index"`
				URL       string `json:"url"`
			}
			_ = json.NewDecoder(request.Body).Decode(&payload)
			if payload.URL == "https://api.anthropic.com/api/oauth/profile" {
				_, _ = writer.Write([]byte(`{"status_code":200,"body":{"account":{"has_claude_max":true}}}`))
				return
			}
			if payload.URL == quota.MetaUsageURL {
				fixture.mu.Lock()
				fixture.usageReads++
				resetAt := fixture.resetAt
				fixture.mu.Unlock()
				fmt.Fprintf(writer, `{"status_code":200,"body":{"subs_usage":{"window":{"used_percent":0,"resets_at":%d,"window_duration_mins":300}}}}`, resetAt.Unix())
				return
			}
			if strings.Contains(payload.URL, "retrieveUserQuotaSummary") {
				fixture.mu.Lock()
				fixture.usageReads++
				status := fixture.usageHTTPStatus
				fiveRem := fixture.agFiveRemaining
				weekRem := fixture.agWeeklyRemaining
				fiveReset := fixture.agFiveResetAt
				weekReset := fixture.agWeeklyResetAt
				fixture.mu.Unlock()
				if status != 0 && status != http.StatusOK {
					_ = json.NewEncoder(writer).Encode(map[string]any{
						"status_code": status,
						"body":        map[string]any{"message": "upstream failure"},
					})
					return
				}
				now := currentClock()
				if fiveReset.IsZero() {
					fiveReset = now.Add(5 * time.Hour)
				}
				if weekReset.IsZero() {
					weekReset = now.Add(7 * 24 * time.Hour)
				}
				body := map[string]any{
					"groups": []map[string]any{{
						"displayName": "Gemini Models",
						"buckets": []map[string]any{
							{
								"bucketId":          "gemini-week",
								"displayName":       "Weekly Limit",
								"window":            "weekly",
								"remainingFraction": weekRem,
								"resetTime":         weekReset.UTC().Format(time.RFC3339),
							},
							{
								"bucketId":          "gemini-5h",
								"displayName":       "Five Hour Limit",
								"window":            "5h",
								"remainingFraction": fiveRem,
								"resetTime":         fiveReset.UTC().Format(time.RFC3339),
							},
						},
					}},
				}
				_ = json.NewEncoder(writer).Encode(map[string]any{"status_code": 200, "body": body})
				return
			}
			if strings.Contains(payload.URL, "loadCodeAssist") {
				_, _ = writer.Write([]byte(`{"status_code":200,"body":{"currentTier":{"id":"ultra-lite"}}}`))
				return
			}
			if strings.HasPrefix(payload.URL, "https://api.anthropic.com/api/oauth/usage") || payload.URL == "https://chatgpt.com/backend-api/wham/usage" {
				now := currentClock()
				fixture.mu.Lock()
				if !strings.Contains(payload.URL, "cedar_ember") {
					fixture.usageReads++
				}
				status := fixture.usageHTTPStatus
				isActive := fixture.isActive
				isSliding := fixture.isSlidingWhenIdle
				resetAt := fixture.resetAt
				if isActive && !resetAt.IsZero() && !resetAt.After(now) {
					isActive = false
					fixture.isActive = false
				}
				fixture.mu.Unlock()
				if status != 0 && status != http.StatusOK {
					_ = json.NewEncoder(writer).Encode(map[string]any{
						"status_code": status,
						"body":        map[string]any{"message": "upstream failure"},
					})
					return
				}
				if resetAt.IsZero() {
					resetAt = now.Add(5 * time.Hour)
				}
				if provider == "codex" {
					var fiveReset, weeklyReset any
					if isActive {
						fiveReset = resetAt.Unix()
						weeklyReset = resetAt.Add(7 * 24 * time.Hour).Unix()
					} else if isSliding {
						fiveReset = now.Add(5 * time.Hour).Unix()
						weeklyReset = now.Add(7 * 24 * time.Hour).Unix()
					}
					body := map[string]any{
						"plan_type": "plus",
						"rate_limit": map[string]any{
							"allowed":       true,
							"limit_reached": false,
							"primary_window": map[string]any{
								"used_percent":         0,
								"limit_window_seconds": 18000,
								"reset_at":             fiveReset,
							},
							"secondary_window": map[string]any{
								"used_percent":         0,
								"limit_window_seconds": 604800,
								"reset_at":             weeklyReset,
							},
						},
					}
					_ = json.NewEncoder(writer).Encode(map[string]any{"status_code": 200, "body": body})
					return
				}
				five, week := "null", "null"
				if isActive {
					five = `{"utilization":2,"resets_at":"` + resetAt.UTC().Format(time.RFC3339) + `"}`
					week = `{"utilization":5,"resets_at":"` + resetAt.Add(7*24*time.Hour).UTC().Format(time.RFC3339) + `"}`
				}
				_ = json.NewEncoder(writer).Encode(map[string]any{
					"status_code": 200,
					"body":        json.RawMessage(`{"five_hour":` + five + `,"seven_day":` + week + `,"extra_usage":{"is_enabled":true}}`),
				})
				return
			}
			_, _ = writer.Write([]byte(`{"status_code":404,"body":{}}`))
		case "/v8/management/credentials/download":
			if fixture.credentialFile == "" {
				writer.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = writer.Write([]byte(fixture.credentialFile))
		case "/v8/management/config/oauth/model-alias":
			if fixture.globalAliases == "" {
				writer.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = writer.Write([]byte(fixture.globalAliases))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	handler = testHandler(t, "")
	handler.repo.Timezone().Apply(time.UTC)
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte("management-secret"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 13, 6, 0, 0, 0, time.UTC)
	handler.nowFn = func() time.Time { return now }
	if err = handler.repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default",
		BaseURL:                 server.URL,
		UsageAddr:               strings.TrimPrefix(server.URL, "http://"),
		ManagementKeyCiphertext: ciphertext,
		ManagementKeyNonce:      nonce,
		CreatedAt:               now,
		UpdatedAt:               now,
	}); err != nil {
		t.Fatal(err)
	}
	return handler
}

func warmupHTTPClient(t *testing.T, handler *Handler) (*http.Client, string) {
	t.Helper()
	server := httptest.NewServer(handler.Router())
	t.Cleanup(server.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	response, err := client.Post(server.URL+"/api/auth/login", "application/json", strings.NewReader(`{"password":"management-secret"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("login %d", response.StatusCode)
	}
	return client, server.URL
}

func TestWarmupHandlerCertifiesWireCorpus(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../scripts/acceptance/contracts/warmup.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		Version int            `json:"version"`
		State   map[string]any `json:"state"`
		Run     map[string]any `json:"run"`
		Cases   []struct {
			ID       string          `json:"id"`
			Body     json.RawMessage `json:"body"`
			Status   int             `json:"status"`
			Response map[string]any  `json:"response"`
		} `json:"cases"`
	}
	if err = json.Unmarshal(raw, &corpus); err != nil || corpus.Version != 1 {
		t.Fatalf("invalid corpus: %v", err)
	}

	var clock atomic.Int64
	baseTime := time.Date(2026, 10, 13, 6, 0, 0, 0, time.UTC)
	clock.Store(baseTime.UnixMilli())
	fixture := &warmupFixture{
		onVerify: func(_, _, _ string) {
			clock.Add(100)
		},
	}
	handler := newWarmupHandler(t, fixture)
	handler.nowFn = func() time.Time { return time.UnixMilli(clock.Load()).UTC() }

	task := warmup.Task{
		ID:        "t_wire_test",
		Name:      "claude.json 窗口重置后 (5h)",
		Enabled:   true,
		Provider:  "claude",
		AuthIndex: "exact-claude",
		Account:   "claude.json",
		Model:     "",
		Trigger:   warmup.Trigger{Kind: "window", Window: "five_hour"},
		CreatedAt: "2026-10-13T06:00:00Z",
		UpdatedAt: "2026-10-13T06:00:00Z",
	}
	if err := handler.repo.WriteWarmupTask(context.Background(), "default", task, baseTime.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	caller, baseURL := warmupHTTPClient(t, handler)
	response, err := caller.Get(baseURL + "/api/v1/management/quota/warmup/settings")
	if err != nil {
		t.Fatal(err)
	}
	var actualState map[string]any
	_ = json.NewDecoder(response.Body).Decode(&actualState)
	_ = response.Body.Close()
	if !reflect.DeepEqual(actualState, corpus.State) {
		t.Fatalf("state projection differs\nactual=%#v\nexpected=%#v", actualState, corpus.State)
	}

	runResp, err := caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks/t_wire_test/run", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	var actualRunResp map[string]any
	_ = json.NewDecoder(runResp.Body).Decode(&actualRunResp)
	_ = runResp.Body.Close()
	if runResp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected run status: %d", runResp.StatusCode)
	}
	actualRun, _ := actualRunResp["run"].(map[string]any)
	actualRun["id"] = "r_wire_test"
	if !reflect.DeepEqual(actualRun, corpus.Run) {
		t.Fatalf("run projection differs\nactual=%#v\nexpected=%#v", actualRun, corpus.Run)
	}

	for _, entry := range corpus.Cases {
		t.Run(entry.ID, func(t *testing.T) {
			resp, err := caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks", "application/json", bytes.NewReader(entry.Body))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var actual map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&actual)
			if resp.StatusCode != entry.Status || !reflect.DeepEqual(actual, entry.Response) {
				t.Fatalf("status=%d body=%v; want %d %v", resp.StatusCode, actual, entry.Status, entry.Response)
			}
		})
	}

	unauthResp, err := http.Get(baseURL + "/api/v1/management/quota/warmup/settings")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status %d", unauthResp.StatusCode)
	}
}

func TestWarmupTaskLifecycleAndManualExecution(t *testing.T) {
	t.Parallel()
	fixture := &warmupFixture{provider: "claude", isActive: true}
	handler := newWarmupHandler(t, fixture)
	caller, baseURL := warmupHTTPClient(t, handler)

	createBody := `{"name":"","enabled":true,"provider":"claude","auth_index":"exact-claude","account":"claude.json","model":"","trigger":{"kind":"daily","time":"08:55","time_zone":"UTC"}}`
	resp, err := caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks", "application/json", strings.NewReader(createBody))
	if err != nil {
		t.Fatal(err)
	}
	var state warmup.StateView
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || len(state.Tasks) != 1 {
		t.Fatalf("create status=%d tasks=%+v", resp.StatusCode, state.Tasks)
	}
	task := state.Tasks[0]
	if task.Name != "claude.json (08:55)" || state.Next[task.ID] == nil || *state.Next[task.ID] != "2026-10-13T08:55:00.000Z" {
		t.Fatalf("unexpected created task or next schedule: task=%+v next=%v", task, state.Next[task.ID])
	}

	// Update task to fixed interval
	updateBody := `{"name":"Custom Every","enabled":true,"provider":"claude","auth_index":"exact-claude","account":"claude.json","model":"claude-sonnet-4-6","trigger":{"kind":"every","hours":5,"anchor":"2026-10-13T06:00:00Z"}}`
	req, _ := http.NewRequest(http.MethodPut, baseURL+"/api/v1/management/quota/warmup/tasks/"+task.ID, strings.NewReader(updateBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err = caller.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || state.Tasks[0].Name != "Custom Every" || state.Tasks[0].Model != "claude-sonnet-4-6" {
		t.Fatalf("update failed: status=%d task=%+v", resp.StatusCode, state.Tasks)
	}

	// Manual trigger sends immediately via CPA VerifyAuthFile even when window is active and extra_usage is enabled
	resp, err = caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks/"+task.ID+"/run", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	var runOut warmup.RunResponse
	_ = json.NewDecoder(resp.Body).Decode(&runOut)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || runOut.Run.Outcome != "ok" || runOut.Run.Source != "manual" || runOut.Run.Model != "claude-sonnet-4-6" {
		t.Fatalf("manual run failed: status=%d run=%+v", resp.StatusCode, runOut.Run)
	}
	fixture.mu.Lock()
	if fixture.sends != 1 || fixture.lastModel != "claude-sonnet-4-6" || fixture.lastAuthIndex != "exact-claude" {
		t.Fatalf("unexpected verify call: sends=%d model=%s auth=%s", fixture.sends, fixture.lastModel, fixture.lastAuthIndex)
	}
	fixture.mu.Unlock()

	// Clear run history for this task
	req, _ = http.NewRequest(http.MethodDelete, baseURL+"/api/v1/management/quota/warmup/runs?task_id="+task.ID, nil)
	resp, err = caller.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	state = warmup.StateView{}
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(state.Runs) != 0 || len(state.Tasks) != 1 {
		t.Fatalf("clear runs failed: status=%d runs=%+v", resp.StatusCode, state.Runs)
	}

	// Delete task
	req, _ = http.NewRequest(http.MethodDelete, baseURL+"/api/v1/management/quota/warmup/tasks/"+task.ID, nil)
	resp, err = caller.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(state.Tasks) != 0 {
		t.Fatalf("delete failed: status=%d tasks=%+v", resp.StatusCode, state.Tasks)
	}
}

func TestWarmupRefusesDisabledCredentialWithoutAskingCPAForModelsTwice(t *testing.T) {
	t.Parallel()
	fixture := &warmupFixture{provider: "codex", isDisabled: true}
	handler := newWarmupHandler(t, fixture)
	caller, baseURL := warmupHTTPClient(t, handler)

	// A credential that lists no models is asked once, and the answer serves both the account
	// and the provider scan of every later catalog build.
	for range 2 {
		resp, err := caller.Get(baseURL + "/api/v1/management/quota/warmup/settings")
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("settings status=%d", resp.StatusCode)
		}
	}
	fixture.mu.Lock()
	modelReads := fixture.modelReads
	fixture.mu.Unlock()
	if modelReads != 1 {
		t.Fatalf("model reads = %d, want 1", modelReads)
	}

	createBody := `{"name":"","enabled":true,"provider":"codex","auth_index":"exact-codex","account":"codex.json","model":"","trigger":{"kind":"window","window":"five_hour"}}`
	resp, err := caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks", "application/json", strings.NewReader(createBody))
	if err != nil {
		t.Fatal(err)
	}
	var state warmup.StateView
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || len(state.Tasks) != 1 {
		t.Fatalf("create status=%d tasks=%+v", resp.StatusCode, state.Tasks)
	}

	// A credential the operator turned off is reported as such instead of being woken up.
	resp, err = caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks/"+state.Tasks[0].ID+"/run", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	var runOut warmup.RunResponse
	_ = json.NewDecoder(resp.Body).Decode(&runOut)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || runOut.Run.Outcome != "failed" || runOut.Run.Message != "credential_disabled" {
		t.Fatalf("disabled run status=%d run=%+v", resp.StatusCode, runOut.Run)
	}
	fixture.mu.Lock()
	sends := fixture.sends
	fixture.mu.Unlock()
	if sends != 0 {
		t.Fatalf("disabled credential received %d warmup requests", sends)
	}
}

func TestWarmupAutoModelRanksOAuthAliasesByTheirUpstream(t *testing.T) {
	t.Parallel()
	// The operator's aliases are names of their own choosing: a provider-wide one renaming an
	// older full model, and one in the credential file pointing at the mini model. By name alone
	// "zeta" sorts first. Auto must judge each alias by the model it reaches, credential rules
	// before provider ones, and still send the alias, the name CPA routes.
	fixture := &warmupFixture{
		provider:       "codex",
		models:         []string{"gpt-5.2", "gpt-5.4", "zeta", "aaa"},
		globalAliases:  `{"codex":[{"name":"gpt-5.1","alias":"zeta"}]}`,
		credentialFile: `{"type":"codex","model_aliases":[{"name":"gpt-5.4-mini","alias":"aaa"}]}`,
	}
	handler := newWarmupHandler(t, fixture)
	caller, baseURL := warmupHTTPClient(t, handler)

	resp, err := caller.Get(baseURL + "/api/v1/management/quota/warmup/settings")
	if err != nil {
		t.Fatal(err)
	}
	var state warmup.StateView
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	var autoModel string
	for _, group := range state.Catalog.Providers {
		for _, account := range group.Accounts {
			if account.AuthIndex == "exact-codex" {
				autoModel = account.AutoModel
			}
		}
	}
	if autoModel != "aaa" {
		t.Fatalf("auto model = %q, want aaa (the alias of gpt-5.4-mini)", autoModel)
	}
}

func TestWarmupCatalogExcludesImageGenerationModels(t *testing.T) {
	t.Parallel()
	fixture := &warmupFixture{provider: "codex", models: []string{"gpt-image-1", "gpt-5.4"}}
	handler := newWarmupHandler(t, fixture)
	caller, baseURL := warmupHTTPClient(t, handler)

	resp, err := caller.Get(baseURL + "/api/v1/management/quota/warmup/settings")
	if err != nil {
		t.Fatal(err)
	}
	var state warmup.StateView
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || state.Catalog == nil {
		t.Fatalf("settings status=%d catalog=%+v", resp.StatusCode, state.Catalog)
	}
	codex := state.Catalog.Providers[0]
	if len(codex.Accounts) != 1 {
		t.Fatalf("accounts = %+v", codex.Accounts)
	}
	// Auto would otherwise rank the image model first on its letters alone.
	if got := codex.Accounts[0].Models; !reflect.DeepEqual(got, []string{"gpt-5.4"}) {
		t.Fatalf("models = %v, want [gpt-5.4]", got)
	}
	if got := codex.Accounts[0].AutoModel; got != "gpt-5.4" {
		t.Fatalf("auto_model = %q, want gpt-5.4", got)
	}
}

func TestWarmupAutoPrefersTheCheapestPricedModel(t *testing.T) {
	t.Parallel()
	// "turbo" reads as a light tier by name, and the price book is what says Luna is cheaper. The
	// free model is not the answer either: a zero rate is a model that never starts a window.
	fixture := &warmupFixture{provider: "codex", models: []string{"gpt-6.1-turbo", "gpt-6.1-luna", "codex-auto-review"}}
	handler := newWarmupHandler(t, fixture)
	ctx := context.Background()
	if _, err := handler.repo.ReplacePricingModels(ctx, map[string]string{
		"gpt-6.1-turbo":     "gpt-6.1-turbo",
		"gpt-6.1-luna":      "gpt-6.1-luna",
		"codex-auto-review": "codex-auto-review",
	}); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.UpsertModelPrices(ctx, []pricing.ModelPrice{
		{Model: "gpt-6.1-turbo", PromptPricePer1M: 2.5, CompletionPer1M: 15, PriceMultiplier: 1, Source: pricing.SourceManual},
		{Model: "gpt-6.1-luna", PromptPricePer1M: 0.2, CompletionPer1M: 1.2, PriceMultiplier: 1, Source: pricing.SourceManual},
		{Model: "codex-auto-review", PromptPricePer1M: 0, CompletionPer1M: 0, PriceMultiplier: 1, Source: pricing.SourceManual},
	}); err != nil {
		t.Fatal(err)
	}
	handler.SetPricing(pricing.NewService(handler.repo, nil, nil))
	caller, baseURL := warmupHTTPClient(t, handler)

	if got := warmupAutoModel(t, caller, baseURL); got != "gpt-6.1-luna" {
		t.Fatalf("auto_model = %q, want gpt-6.1-luna", got)
	}

	// A channel's own rate outranks the shared book for that provider.
	if err := handler.repo.UpsertChannelModelPrice(ctx, pricing.ModelPrice{Channel: "codex", Model: "gpt-6.1-turbo",
		PromptPricePer1M: 0, CompletionPer1M: 0.5, PriceMultiplier: 1, Source: pricing.SourceManual}); err != nil {
		t.Fatal(err)
	}
	handler.warmupRuntime.mu.Lock()
	handler.warmupRuntime.prices = nil
	handler.warmupRuntime.mu.Unlock()
	if got := warmupAutoModel(t, caller, baseURL); got != "gpt-6.1-turbo" {
		t.Fatalf("auto_model with a channel rate = %q, want gpt-6.1-turbo", got)
	}
}

// warmupAutoModel reads the Auto answer the settings endpoint reports for the fixture's credential.
func warmupAutoModel(t *testing.T, caller *http.Client, baseURL string) string {
	t.Helper()
	resp, err := caller.Get(baseURL + "/api/v1/management/quota/warmup/settings")
	if err != nil {
		t.Fatal(err)
	}
	var state warmup.StateView
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || state.Catalog == nil || len(state.Catalog.Providers) == 0 || len(state.Catalog.Providers[0].Accounts) != 1 {
		t.Fatalf("settings status=%d catalog=%+v", resp.StatusCode, state.Catalog)
	}
	return state.Catalog.Providers[0].Accounts[0].AutoModel
}

func TestWarmupCatalogReportsTheIssuingPortal(t *testing.T) {
	t.Parallel()
	// A plugin that fronts several brands reports which login portal issued the credential, and the
	// catalogue has to carry it: the row's mark is drawn from the portal, not from the family.
	fixture := &warmupFixture{provider: "codex", oauthProvider: "codex-cn"}
	handler := newWarmupHandler(t, fixture)
	caller, baseURL := warmupHTTPClient(t, handler)

	resp, err := caller.Get(baseURL + "/api/v1/management/quota/warmup/settings")
	if err != nil {
		t.Fatal(err)
	}
	var state warmup.StateView
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || state.Catalog == nil || len(state.Catalog.Providers[0].Accounts) != 1 {
		t.Fatalf("settings status=%d catalog=%+v", resp.StatusCode, state.Catalog)
	}
	if got := state.Catalog.Providers[0].Accounts[0].OAuthProvider; got != "codex-cn" {
		t.Fatalf("oauth_provider = %q, want codex-cn", got)
	}
}

func TestWarmupClearRunsScope(t *testing.T) {
	t.Parallel()
	fixture := &warmupFixture{provider: "claude"}
	handler := newWarmupHandler(t, fixture)
	caller, baseURL := warmupHTTPClient(t, handler)

	createBody := `{"name":"","enabled":true,"provider":"claude","auth_index":"exact-claude","account":"claude.json","model":"","trigger":{"kind":"every","hours":5,"anchor":"2026-10-13T06:00:00Z"}}`
	resp, err := caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks", "application/json", strings.NewReader(createBody))
	if err != nil {
		t.Fatal(err)
	}
	var state warmup.StateView
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || len(state.Tasks) != 1 {
		t.Fatalf("create status=%d tasks=%+v", resp.StatusCode, state.Tasks)
	}
	resp, err = caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks/"+state.Tasks[0].ID+"/run", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	var runBody warmup.RunResponse
	_ = json.NewDecoder(resp.Body).Decode(&runBody)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(runBody.State.Runs) != 1 {
		t.Fatalf("manual run status=%d runs=%+v", resp.StatusCode, runBody.State.Runs)
	}

	// A selection that names no task must not widen into "every task".
	req, _ := http.NewRequest(http.MethodDelete, baseURL+"/api/v1/management/quota/warmup/runs?task_id=", nil)
	resp, err = caller.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("blank task_id status=%d, want 400", resp.StatusCode)
	}
	resp, err = caller.Get(baseURL + "/api/v1/management/quota/warmup/settings")
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if len(state.Runs) != 1 {
		t.Fatalf("a refused clear removed runs: %+v", state.Runs)
	}

	// Without a selection the request means every task, which is what the settings drawer asks for.
	req, _ = http.NewRequest(http.MethodDelete, baseURL+"/api/v1/management/quota/warmup/runs", nil)
	resp, err = caller.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	state = warmup.StateView{}
	_ = json.NewDecoder(resp.Body).Decode(&state)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(state.Runs) != 0 {
		t.Fatalf("clear all status=%d runs=%+v", resp.StatusCode, state.Runs)
	}
}

func TestWarmupInFlightRunRefusesConcurrentRunAndDelete(t *testing.T) {
	t.Parallel()
	fixture := &warmupFixture{
		entered:    make(chan struct{}),
		release:    make(chan struct{}),
		isTimedOut: true,
	}
	handler := newWarmupHandler(t, fixture)
	ctx := context.Background()
	state, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
		Enabled:   true,
		Provider:  "claude",
		AuthIndex: "exact-claude",
		Trigger:   warmup.Trigger{Kind: "window", Window: "five_hour"},
	})
	if err != nil || len(state.Tasks) != 1 {
		t.Fatalf("save task: %v", err)
	}
	taskID := state.Tasks[0].ID

	done := make(chan warmup.RunResponse, 1)
	go func() {
		res, _ := handler.triggerWarmupTask(ctx, taskID)
		done <- res
	}()
	<-fixture.entered

	if _, err := handler.triggerWarmupTask(ctx, taskID); err != errWarmupTaskBusy {
		t.Fatalf("expected busy conflict, got %v", err)
	}
	// The run in flight writes its record when it ends, so its task cannot be deleted under it.
	if _, err := handler.removeWarmupTask(ctx, taskID); err != errWarmupTaskBusy {
		t.Fatalf("expected busy conflict on delete, got %v", err)
	}
	close(fixture.release)
	res := <-done
	if res.Run.Outcome != "unknown" {
		t.Fatalf("expected unknown outcome on gateway timeout, got %+v", res.Run)
	}
	// Once the run has ended, the task and its history go together.
	state, err = handler.removeWarmupTask(ctx, taskID)
	if err != nil || len(state.Tasks) != 0 || len(state.Runs) != 0 {
		t.Fatalf("delete after the run: tasks=%+v runs=%+v err=%v", state.Tasks, state.Runs, err)
	}
}

// A run acts on its task as it stands when the run starts, not as the round or the console read it
// a moment earlier: one changed since sends what it names now, one switched off since does not run
// on schedule, and one deleted since does not run at all.
func TestWarmupRunRereadsItsTask(t *testing.T) {
	t.Parallel()
	fixture := &warmupFixture{}
	handler := newWarmupHandler(t, fixture)
	ctx := context.Background()
	input := warmup.TaskInput{
		Enabled:   true,
		Provider:  "claude",
		AuthIndex: "exact-claude",
		Trigger:   warmup.Trigger{Kind: "window", Window: "five_hour"},
	}
	state, err := handler.saveWarmupTask(ctx, "", input)
	if err != nil || len(state.Tasks) != 1 {
		t.Fatalf("save task: %v", err)
	}
	read := state.Tasks[0]
	client, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	catalog, files := handler.warmupCatalogWithFiles(ctx, client)
	sent := func() (int, string) {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		return fixture.sends, fixture.lastModel
	}

	changed := input
	changed.Model = "claude-sonnet-4-6"
	if _, err := handler.saveWarmupTask(ctx, read.ID, changed); err != nil {
		t.Fatal(err)
	}
	run, err := handler.executeTaskRun(ctx, client, &catalog, files, read, "manual", "", "")
	if sends, model := sent(); err != nil || run.Model != "claude-sonnet-4-6" || sends != 1 || model != "claude-sonnet-4-6" {
		t.Fatalf("the changed task ran as read: run=%+v sends=%d model=%s err=%v", run, sends, model, err)
	}

	changed.Enabled = false
	if _, err := handler.saveWarmupTask(ctx, read.ID, changed); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.executeTaskRun(ctx, client, &catalog, files, read, "schedule", "", ""); err != errWarmupTaskNotFound {
		t.Fatalf("a task switched off since it was read ran on schedule: %v", err)
	}

	if _, err := handler.removeWarmupTask(ctx, read.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.executeTaskRun(ctx, client, &catalog, files, read, "manual", "", ""); err != errWarmupTaskNotFound {
		t.Fatalf("a deleted task ran: %v", err)
	}
	runs, err := handler.repo.ListWarmupRuns(ctx, warmupInstanceID)
	if sends, _ := sent(); err != nil || sends != 1 || len(runs) != 0 {
		t.Fatalf("a withdrawn task reached CPA or left a record: sends=%d runs=%+v err=%v", sends, runs, err)
	}
}

func TestMetaWindowWarmupAuditsFreshReadingAfterReset(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	fixture := &warmupFixture{provider: "meta", credentialFile: `{"type":"meta","dca_token":"dca:fixture"}`}
	handler := newWarmupHandler(t, fixture)
	reset := handler.now().Add(time.Hour)
	fixture.resetAt = reset
	if _, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
		Provider: "meta", AuthIndex: "exact-meta", Enabled: true,
		Trigger: warmup.Trigger{Kind: "window", Window: "meta_window"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	handler.nowFn = func() time.Time { return reset.Add(warmup.WINDOW_GRACE) }
	fixture.mu.Lock()
	fixture.resetAt = reset.Add(5 * time.Hour)
	fixture.mu.Unlock()
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	events, err := handler.repo.ListAuditEvents(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	attempts, outcomes := 0, 0
	for _, event := range events {
		if event.Action == "quota.refresh" && event.TargetID == "exact-meta" && event.Details["upstream_action"] == "key_exchange" && event.Details["source"] == "warmup" {
			if event.Result == "attempt" {
				attempts++
			}
			if event.Result == "success" {
				outcomes++
			}
		}
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if attempts != 2 || outcomes != 2 || fixture.usageReads != 2 || fixture.sends != 1 {
		t.Fatalf("audit attempts=%d, outcomes=%d, quota reads=%d, warmups=%d", attempts, outcomes, fixture.usageReads, fixture.sends)
	}
}

func TestWarmupQuotaRefusesMetaWithoutAuditAndSkipsCopilotDownload(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("meta fails closed when audit insert fails", func(t *testing.T) {
		fixture := &warmupFixture{provider: "meta", credentialFile: `{"type":"meta","dca_token":"dca:fixture"}`}
		handler := newWarmupHandler(t, fixture)
		if _, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
			Provider: "meta", AuthIndex: "exact-meta", Enabled: true,
			Trigger: warmup.Trigger{Kind: "window", Window: "meta_window"},
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.repo.SQL().Exec(`CREATE TRIGGER reject_meta_warmup_audit BEFORE INSERT ON audit_events
			WHEN NEW.action = 'quota.refresh' AND NEW.target_id = 'exact-meta' AND NEW.result = 'attempt'
			BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
			t.Fatal(err)
		}
		if err := handler.runCredentialWarmupRound(ctx); err != nil {
			t.Fatal(err)
		}
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		if fixture.usageReads != 0 || fixture.sends != 0 {
			t.Fatalf("meta warmup read without audit: usageReads=%d sends=%d", fixture.usageReads, fixture.sends)
		}
	})

	t.Run("built-in copilot and display-only window tasks are rejected on create and update", func(t *testing.T) {
		fixture := &warmupFixture{provider: "copilot", credentialFile: `{"type":"copilot","refresh_token":"private-github"}`}
		handler := newWarmupHandler(t, fixture)

		// Built-in Copilot rejects window tasks regardless of window ID or enabled state.
		for _, tc := range []warmup.TaskInput{
			{Provider: "copilot", AuthIndex: "exact-copilot", Enabled: true, Trigger: warmup.Trigger{Kind: "window", Window: "copilot_premium"}},
			{Provider: "copilot", AuthIndex: "exact-copilot", Enabled: false, Trigger: warmup.Trigger{Kind: "window", Window: "copilot_premium"}},
			{Provider: "copilot", AuthIndex: "exact-copilot", Enabled: true, Trigger: warmup.Trigger{Kind: "window", Window: "monthly"}},
		} {
			if _, err := handler.saveWarmupTask(ctx, "", tc); err == nil {
				t.Fatalf("expected saveWarmupTask to reject built-in Copilot window task: %+v", tc)
			}
		}

		// Daily tasks on Copilot remain allowed, but updating one into a window task is rejected.
		created, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
			Provider: "copilot", AuthIndex: "exact-copilot", Enabled: true,
			Trigger: warmup.Trigger{Kind: "daily", Time: "08:00", TimeZone: "UTC"},
		})
		if err != nil || len(created.Tasks) != 1 {
			t.Fatalf("expected daily Copilot warmup task to succeed, got state=%+v err=%v", created, err)
		}
		if _, err := handler.saveWarmupTask(ctx, created.Tasks[0].ID, warmup.TaskInput{
			Provider: "copilot", AuthIndex: "exact-copilot", Enabled: true,
			Trigger: warmup.Trigger{Kind: "window", Window: "monthly"},
		}); err == nil {
			t.Fatal("expected updating a Copilot task into a window trigger to be rejected")
		}

		// Any display-only window on another provider is also rejected.
		metaFixture := &warmupFixture{provider: "meta", credentialFile: `{"type":"meta","dca_token":"dca:fixture"}`}
		metaHandler := newWarmupHandler(t, metaFixture)
		metaFile := management.AuthFile{ID: "meta-file", Name: "meta.json", Type: "meta", Provider: "meta", AuthIndex: "exact-meta"}
		if err := metaHandler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
			AuthIndex:        "exact-meta",
			Provider:         "meta",
			OwnerFingerprint: headerCredentialIdentity(metaFile),
			Status:           "healthy",
			WindowsJSON:      `[{"id":"meta_breakdown","label":"Breakdown","kind":"monthly","scope":"standard","remaining_percent":50,"is_display_only":true}]`,
			ObservedAtMS:     metaHandler.now().UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := metaHandler.saveWarmupTask(ctx, "", warmup.TaskInput{
			Provider: "meta", AuthIndex: "exact-meta", Enabled: true,
			Trigger: warmup.Trigger{Kind: "window", Window: "meta_breakdown"},
		}); err == nil {
			t.Fatal("expected display-only window warmup task to be rejected")
		}

		// Plugin-hosted Copilot window tasks are also rejected (all Copilot window warmup is unsupported).
		pluginServer := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/credentials":
				_, _ = w.Write([]byte(`{"files":[{"id":"copilot-plugin-file","name":"copilot-plugin.json","auth_index":"plugin-copilot","type":"copilot","provider":"copilot","supports_quota":true,"quota_plugin_id":"copilot-quota-plugin"}]}`))
			case "/v8/management/credentials/models":
				_, _ = w.Write([]byte(`{"models":[{"id":"gpt-5.4-mini"}]}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(pluginServer.Close)
		pluginFixture := newProviderTestFixture(t)
		pointPlaygroundAt(t, pluginFixture.handler, pluginServer.URL)
		if _, err := pluginFixture.handler.saveWarmupTask(ctx, "", warmup.TaskInput{
			Provider: "copilot", AuthIndex: "plugin-copilot", Enabled: true,
			Trigger: warmup.Trigger{Kind: "window", Window: "plugin_monthly"},
		}); err == nil {
			t.Fatal("expected plugin-hosted Copilot window task to be rejected")
		}
	})

	t.Run("pre-existing copilot window task in SQLite never downloads credential or triggers inference", func(t *testing.T) {
		fixture := &warmupFixture{provider: "copilot", credentialFile: `{"type":"copilot","refresh_token":"private-github"}`}
		handler := newWarmupHandler(t, fixture)
		if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
			AuthIndex:    "exact-copilot",
			Provider:     "copilot",
			Status:       "healthy",
			WindowsJSON:  `[{"id":"copilot_premium","label":"Premium","kind":"monthly","scope":"standard","remaining_percent":5.7,"used_percent":94.3,"is_display_only":true,"description":"1150.9 / 20000"}]`,
			ObservedAtMS: handler.now().UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
		state, err := handler.warmupState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if acc := findCatalogAccount(state.Catalog, warmup.Task{Provider: "copilot", AuthIndex: "exact-copilot"}); acc == nil || len(acc.Windows) != 0 {
			t.Fatalf("display-only Copilot window leaked into warmup catalog: %+v", acc)
		}
		// Simulate a legacy/pre-existing row directly in SQLite to confirm runtime defense-in-depth.
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, warmup.Task{
			ID: "legacy-copilot-window", Name: "Legacy Copilot", Enabled: true,
			Provider: "copilot", AuthIndex: "exact-copilot", Account: "copilot.json",
			Trigger: warmup.Trigger{Kind: "window", Window: "copilot_premium"},
		}, handler.now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if err := handler.runCredentialWarmupRound(ctx); err != nil {
			t.Fatal(err)
		}
		events, err := handler.repo.ListAuditEvents(ctx, 20)
		if err != nil {
			t.Fatal(err)
		}
		for _, event := range events {
			if event.Action == "quota.refresh" && event.TargetID == "exact-copilot" {
				t.Fatalf("unexpected Copilot warmup quota audit event: %+v", event)
			}
		}
		fixture.mu.Lock()
		gotReads, gotSends := fixture.usageReads, fixture.sends
		fixture.mu.Unlock()
		if gotReads != 0 || gotSends != 0 {
			t.Fatalf("pre-existing copilot window task triggered read/send: usageReads=%d sends=%d", gotReads, gotSends)
		}

		// Operator can still purely disable a legacy copilot_premium task, while
		// re-enabling or retargeting it remains rejected with 400.
		putLegacy := func(body string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/management/quota/warmup/tasks/legacy-copilot-window", strings.NewReader(body))
			routeCtx := chi.NewRouteContext()
			routeCtx.URLParams.Add("id", "legacy-copilot-window")
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
			handler.updateWarmupTask(rec, req)
			return rec
		}
		if rec := putLegacy(`{"enabled":false,"provider":"copilot","auth_index":"exact-copilot","account":"copilot.json","trigger":{"kind":"window","window":"copilot_premium"}}`); rec.Code != http.StatusOK {
			t.Fatalf("expected pure disable of legacy copilot_premium task to return 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		persistedLegacy, err := handler.repo.ReadWarmupTask(ctx, warmupInstanceID, "legacy-copilot-window")
		if err != nil || persistedLegacy == nil || persistedLegacy.Enabled {
			t.Fatalf("expected legacy copilot_premium task to persist enabled=false, got task=%+v err=%v", persistedLegacy, err)
		}
		if rec := putLegacy(`{"enabled":true,"provider":"copilot","auth_index":"exact-copilot","account":"copilot.json","trigger":{"kind":"window","window":"copilot_premium"}}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected re-enabling legacy copilot_premium task to fail with 400, got %d body=%s", rec.Code, rec.Body.String())
		}
		if rec := putLegacy(`{"enabled":false,"provider":"copilot","auth_index":"exact-copilot","account":"other.json","trigger":{"kind":"window","window":"copilot_premium"}}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected retargeting legacy copilot_premium task while disabled to fail with 400, got %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("copilot window warmup is refused for both built-in and plugin-hosted credentials", func(t *testing.T) {
		now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
		var mu sync.Mutex
		pluginReads, apiCalls, downloadCalls, verifyCalls := 0, 0, 0, 0
		var onCopilotCredList func()

		pluginFile := management.AuthFile{
			ID: "copilot-plugin-1", Name: "copilot-1.json", AuthIndex: "copilot-plugin",
			Type: "copilot", Provider: "copilot", Label: "octoalice",
			SupportsQuota: true, QuotaPluginID: "copilot-quota-plugin",
		}
		builtInFile := management.AuthFile{
			ID: "copilot-builtin-1", Name: "copilot-2.json", AuthIndex: "copilot-builtin",
			Type: "copilot", Provider: "copilot", Label: "octobob",
		}

		cpaServer := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/credentials":
				mu.Lock()
				hook := onCopilotCredList
				mu.Unlock()
				if hook != nil {
					hook()
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"files": []management.AuthFile{pluginFile, builtInFile}})
			case "/v8/management/credentials/models":
				_, _ = w.Write([]byte(`{"models":[{"id":"gpt-5.4-mini"}]}`))
			case "/v8/management/plugins/copilot-quota-plugin/quota":
				mu.Lock()
				pluginReads++
				mu.Unlock()
				_, _ = w.Write([]byte(`{"groups":[{"displayName":"Copilot","buckets":[{"bucketId":"premium","displayName":"Premium","window":"monthly","remainingFraction":0.5}]}]}`))
			case "/v8/management/credentials/download":
				mu.Lock()
				downloadCalls++
				mu.Unlock()
				_, _ = w.Write([]byte(`{"type":"copilot","username":"octoalice","refresh_token":"private-github"}`))
			case "/v8/management/requests/api-call":
				mu.Lock()
				apiCalls++
				mu.Unlock()
				w.WriteHeader(http.StatusForbidden)
			case "/v8/management/credentials/verify":
				mu.Lock()
				verifyCalls++
				mu.Unlock()
				_, _ = w.Write([]byte(`{"verified":true,"status_code":200}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(cpaServer.Close)

		fixture := newProviderTestFixture(t)
		handler := fixture.handler
		handler.nowFn = func() time.Time { return now }
		pointPlaygroundAt(t, handler, cpaServer.URL)

		assertWarmupHTTPError := func(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode, label string) {
			t.Helper()
			if rec.Code != wantStatus {
				t.Fatalf("%s: status = %d, want %d body=%s", label, rec.Code, wantStatus, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s: decode JSON error: %v body=%s", label, err, rec.Body.String())
			}
			if body["code"] != wantCode || body["error"] != wantCode {
				t.Fatalf("%s: JSON error = %+v, want code=%q error=%q", label, body, wantCode, wantCode)
			}
		}

		// 1. Creating a Copilot window warmup task is rejected via HTTP with 400
		//    invalid_parameters for BOTH plugin-hosted and built-in Copilot credentials.
		for _, tc := range []struct {
			name string
			body string
		}{
			{"plugin-hosted copilot window create", `{"enabled":true,"provider":"copilot","auth_index":"copilot-plugin","account":"copilot-1.json","trigger":{"kind":"window","window":"ag_Copilot_premium"}}`},
			{"built-in copilot window create", `{"enabled":true,"provider":"copilot","auth_index":"copilot-builtin","account":"copilot-2.json","trigger":{"kind":"window","window":"copilot_premium"}}`},
		} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/management/quota/warmup/tasks", strings.NewReader(tc.body))
			handler.createWarmupTask(rec, req)
			assertWarmupHTTPError(t, rec, http.StatusBadRequest, "invalid_parameters", tc.name)
		}

		// 2. Even when a pre-existing plugin-hosted Copilot window task and a due
		//    snapshot exist in SQLite, warmup catalog hides its windows, the scheduler
		//    never reserves ResetKeys or calls CPA, and direct scheduled executeTaskRun
		//    refuses pre-dispatch.
		dueResetMS := now.Add(-10 * time.Minute).UnixMilli()
		periodHours := 24.0
		used := 100.0
		rem := 0.0
		winRaw, err := json.Marshal([]quota.QuotaWindow{{
			ID: "ag_Copilot_premium", Label: "Copilot · Premium", Scope: "group",
			UsedPercent: &used, RemainingPercent: &rem, ResetAtMS: &dueResetMS, PeriodHours: &periodHours,
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
			AuthIndex:        "copilot-plugin",
			Provider:         "copilot",
			OwnerFingerprint: headerCredentialIdentity(pluginFile),
			Status:           "exhausted",
			WindowsJSON:      string(winRaw),
			ObservedAtMS:     now.Add(-20 * time.Minute).UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
		legacyPluginTask := warmup.Task{
			ID:        "legacy-copilot-plugin-window",
			Name:      "Legacy Plugin Copilot",
			Enabled:   true,
			Provider:  "copilot",
			AuthIndex: "copilot-plugin",
			Account:   "copilot-1.json",
			Trigger:   warmup.Trigger{Kind: "window", Window: "ag_Copilot_premium"},
		}
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, legacyPluginTask, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		persistedLegacyPlugin, err := handler.repo.ReadWarmupTask(ctx, warmupInstanceID, legacyPluginTask.ID)
		if err != nil || persistedLegacyPlugin == nil || persistedLegacyPlugin.Version <= 0 {
			t.Fatalf("reload persisted legacyPluginTask with positive version: got %+v err=%v", persistedLegacyPlugin, err)
		}

		afterState, err := handler.warmupState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if acc := findCatalogAccount(afterState.Catalog, *persistedLegacyPlugin); acc == nil || len(acc.Windows) != 0 {
			t.Fatalf("Copilot plugin windows must not appear in warmup catalog: %+v", acc)
		}

		// Reset counters after warmupState populated the OAuth model catalog cache
		// so we assert strictly 0 upstream calls during the scheduler round & dispatch.
		mu.Lock()
		pluginReads, apiCalls, downloadCalls, verifyCalls = 0, 0, 0, 0
		mu.Unlock()

		if err := handler.runCredentialWarmupRound(ctx); err != nil {
			t.Fatal(err)
		}
		mgmtClient, err := handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Pass the reloaded persisted task (Version > 0) so sameWarmupTaskScheduleTarget
		// passes and executeTaskRun exercises the Copilot window eligibility gate directly.
		if _, err := handler.executeTaskRun(ctx, mgmtClient, &warmup.Catalog{}, map[string]management.AuthFile{"copilot-plugin": pluginFile}, *persistedLegacyPlugin, "schedule", now.Format(time.RFC3339), "reset-key-1"); !errors.Is(err, errWarmupPreDispatchRefused) {
			t.Fatalf("expected scheduled executeTaskRun for Copilot window task to refuse with errWarmupPreDispatchRefused, got %v", err)
		}
		marks, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, legacyPluginTask.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(marks.ResetKeys) != 0 || marks.LastReset != "" {
			t.Fatalf("Copilot window task must not consume reset keys or mutate marks: %+v", marks)
		}
		runs, err := handler.repo.ListWarmupRuns(ctx, warmupInstanceID)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) != 0 {
			t.Fatalf("Copilot window task must not record or execute runs: %+v", runs)
		}
		mu.Lock()
		gotPluginReads, gotAPICalls, gotDownloads, gotVerifies := pluginReads, apiCalls, downloadCalls, verifyCalls
		mu.Unlock()
		if gotPluginReads != 0 || gotAPICalls != 0 || gotDownloads != 0 || gotVerifies != 0 {
			t.Fatalf("Copilot window task triggered upstream calls: pluginReads=%d apiCalls=%d downloads=%d verifies=%d", gotPluginReads, gotAPICalls, gotDownloads, gotVerifies)
		}

		// 3. Operator can still purely disable the pre-existing Copilot window task,
		//    while re-enabling or retargeting it remains rejected with 400.
		putWarmupTask := func(body string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPut, "/api/v1/management/quota/warmup/tasks/"+legacyPluginTask.ID, strings.NewReader(body))
			routeCtx := chi.NewRouteContext()
			routeCtx.URLParams.Add("id", legacyPluginTask.ID)
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx))
			handler.updateWarmupTask(rec, req)
			return rec
		}
		if rec := putWarmupTask(`{"enabled":false,"provider":"copilot","auth_index":"copilot-plugin","account":"copilot-1.json","trigger":{"kind":"window","window":"ag_Copilot_premium"}}`); rec.Code != http.StatusOK {
			t.Fatalf("expected pure disable of legacy Copilot window task to return 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		persisted, err := handler.repo.ReadWarmupTask(ctx, warmupInstanceID, legacyPluginTask.ID)
		if err != nil || persisted == nil || persisted.Enabled {
			t.Fatalf("expected disabled task to persist enabled=false, got task=%+v err=%v", persisted, err)
		}
		assertWarmupHTTPError(t,
			putWarmupTask(`{"enabled":true,"provider":"copilot","auth_index":"copilot-plugin","account":"copilot-1.json","trigger":{"kind":"window","window":"ag_Copilot_premium"}}`),
			http.StatusBadRequest, "invalid_parameters", "re-enabling copilot window task",
		)
		assertWarmupHTTPError(t,
			putWarmupTask(`{"enabled":false,"provider":"copilot","auth_index":"copilot-plugin","account":"copilot-1.json","trigger":{"kind":"window","window":"other_window"}}`),
			http.StatusBadRequest, "invalid_parameters", "retargeting copilot window task while disabled",
		)

		// 4. Concurrent pure-disable race: if another request converts the task to a
		//    valid daily schedule after pure-disable read existing and before the
		//    save transaction executes, the pure-disable exemption must fail closed
		//    with 409 resource_conflict without overwriting the new daily schedule.
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, legacyPluginTask, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		dailyReplacement := legacyPluginTask
		dailyReplacement.Enabled = true
		dailyReplacement.Trigger = warmup.Trigger{Kind: "daily", Time: "09:00", TimeZone: "UTC"}
		var raceSwapErr error
		raceSwapped := false
		mu.Lock()
		onCopilotCredList = func() {
			mu.Lock()
			if raceSwapped {
				mu.Unlock()
				return
			}
			raceSwapped = true
			mu.Unlock()
			raceSwapErr = handler.repo.WriteWarmupTask(ctx, warmupInstanceID, dailyReplacement, now.UnixMilli())
		}
		mu.Unlock()
		beforeConflictEvents, err := handler.repo.ListAuditEvents(ctx, 100)
		if err != nil {
			t.Fatal(err)
		}
		beforeSuccessUpdates := 0
		for _, ev := range beforeConflictEvents {
			if ev.Action == "warmup.task.update" && ev.TargetID == legacyPluginTask.ID && ev.Result == "success" {
				beforeSuccessUpdates++
			}
		}
		conflictRec := putWarmupTask(`{"enabled":false,"provider":"copilot","auth_index":"copilot-plugin","account":"copilot-1.json","trigger":{"kind":"window","window":"ag_Copilot_premium"}}`)
		mu.Lock()
		onCopilotCredList = nil
		mu.Unlock()
		if raceSwapErr != nil {
			t.Fatalf("concurrent daily replacement setup failed: %v", raceSwapErr)
		}
		assertWarmupHTTPError(t, conflictRec, http.StatusConflict, "resource_conflict", "stale pure-disable after concurrent daily conversion")
		afterConflict, err := handler.repo.ReadWarmupTask(ctx, warmupInstanceID, legacyPluginTask.ID)
		if err != nil || afterConflict == nil || !afterConflict.Enabled || afterConflict.Trigger.Kind != "daily" || afterConflict.Trigger.Time != "09:00" {
			t.Fatalf("stale pure-disable clobbered concurrent daily schedule: got %+v err=%v", afterConflict, err)
		}
		afterConflictEvents, err := handler.repo.ListAuditEvents(ctx, 100)
		if err != nil {
			t.Fatal(err)
		}
		afterSuccessUpdates, failureUpdates := 0, 0
		for _, ev := range afterConflictEvents {
			if ev.Action == "warmup.task.update" && ev.TargetID == legacyPluginTask.ID {
				switch ev.Result {
				case "success":
					afterSuccessUpdates++
				case "failure":
					failureUpdates++
				}
			}
		}
		if afterSuccessUpdates != beforeSuccessUpdates || failureUpdates == 0 {
			t.Fatalf("409 resource_conflict must record failure and never a new success audit: beforeSuccess=%d afterSuccess=%d failures=%d", beforeSuccessUpdates, afterSuccessUpdates, failureUpdates)
		}
	})

	t.Run("warmup slot rollback, LastReset restoration, and retarget guards protect window tasks", func(t *testing.T) {
		now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
		var mu sync.Mutex
		verifyCalls := 0
		var onCredList func()
		var onVerify func()

		codexFile := management.AuthFile{
			ID: "codex-rb-1", Name: "codex-a.json", AuthIndex: "codex-a",
			Type: "codex", Provider: "codex", Email: "alice@example.test",
		}
		claudeFile := management.AuthFile{
			ID: "claude-rb-2", Name: "claude-b.json", AuthIndex: "claude-b",
			Type: "claude", Provider: "claude", Email: "bob@example.test",
		}

		cpaServer := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/credentials":
				mu.Lock()
				hook := onCredList
				mu.Unlock()
				if hook != nil {
					hook()
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"files": []management.AuthFile{codexFile, claudeFile}})
			case "/v8/management/credentials/models":
				_, _ = w.Write([]byte(`{"models":[{"id":"gpt-5.4-mini"}]}`))
			case "/v8/management/credentials/verify":
				mu.Lock()
				verifyCalls++
				hook := onVerify
				mu.Unlock()
				if hook != nil {
					hook()
				}
				_, _ = w.Write([]byte(`{"verified":true,"status_code":200}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(cpaServer.Close)

		fixture := newProviderTestFixture(t)
		handler := fixture.handler
		handler.nowFn = func() time.Time { return now }
		pointPlaygroundAt(t, handler, cpaServer.URL)

		saved, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
			Provider: "codex", AuthIndex: "codex-a", Enabled: true,
			Trigger: warmup.Trigger{Kind: "window", Window: "five_hour"},
		})
		if err != nil || len(saved.Tasks) != 1 {
			t.Fatalf("saveWarmupTask failed: state=%+v err=%v", saved, err)
		}
		task := saved.Tasks[0]

		// Non-idle due window: prior LastReset passed 5m ago while the current
		// snapshot (observed 10s ago, after WINDOW_GRACE and within SLIDING_CONFIRM_INTERVAL)
		// reports the next reset 5h in the future at 0% usage. Reservation advances
		// LastReset from prevLastReset to nextResetISO, and rollback restores prevLastReset.
		prevLastReset := warmup.FormatISO(now.Add(-5 * time.Minute))
		nextResetAt := now.Add(5 * time.Hour)
		nextResetMS := nextResetAt.UnixMilli()
		nextResetISO := warmup.FormatISO(nextResetAt)
		periodHours := 5.0
		used := 0.0
		rem := 100.0
		winRaw, _ := json.Marshal([]quota.QuotaWindow{{
			ID: "five_hour", Label: "5h window", Scope: "standard",
			UsedPercent: &used, RemainingPercent: &rem, ResetAtMS: &nextResetMS, PeriodHours: &periodHours,
		}})
		if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
			AuthIndex:        "codex-a",
			Provider:         "codex",
			OwnerFingerprint: headerCredentialIdentity(codexFile),
			Status:           "healthy",
			WindowsJSON:      string(winRaw),
			ObservedAtMS:     now.Add(-10 * time.Second).UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, task.ID, now.UnixMilli(), func(m warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			m.LastReset = prevLastReset
			m.ResetKeys = nil
			return m, true, nil
		}); err != nil {
			t.Fatal(err)
		}

		// (a) Pre-dispatch WriteWarmupRun failure after non-idle reservation advances
		//     LastReset to nextResetISO: verify the reservation updated LastReset
		//     and rollback cleanly removes ResetKeys and restores prevLastReset.
		if _, err := handler.repo.SQL().Exec(`CREATE TABLE observed_marks_history(doc TEXT);
			CREATE TRIGGER record_marks_updates AFTER UPDATE ON credential_warmup_state BEGIN
				INSERT INTO observed_marks_history(doc) VALUES(NEW.document_json);
			END;
			CREATE TRIGGER fail_warmup_run_insert BEFORE INSERT ON credential_warmup_runs BEGIN
				SELECT RAISE(ABORT, 'run intent unavailable');
			END`); err != nil {
			t.Fatal(err)
		}
		if err := handler.runCredentialWarmupRound(ctx); err != nil {
			t.Fatal(err)
		}
		rows, err := handler.repo.SQL().Query(`SELECT doc FROM observed_marks_history ORDER BY rowid ASC`)
		if err != nil {
			t.Fatal(err)
		}
		var historyDocs []warmup.TaskMarks
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var m warmup.TaskMarks
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				t.Fatal(err)
			}
			historyDocs = append(historyDocs, m)
		}
		rows.Close()
		if _, err := handler.repo.SQL().Exec(`DROP TRIGGER fail_warmup_run_insert; DROP TRIGGER record_marks_updates; DROP TABLE observed_marks_history`); err != nil {
			t.Fatal(err)
		}
		if len(historyDocs) < 2 {
			t.Fatalf("expected reservation + rollback state transitions, got %+v", historyDocs)
		}
		reservedSnap := historyDocs[len(historyDocs)-2]
		if reservedSnap.LastReset != nextResetISO || !slices.Contains(reservedSnap.ResetKeys, prevLastReset) {
			t.Fatalf("reservation did not advance non-idle LastReset: got %+v want LastReset=%q ResetKeys containing %q", reservedSnap, nextResetISO, prevLastReset)
		}
		afterIntentFailMarks, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(afterIntentFailMarks.ResetKeys) != 0 || afterIntentFailMarks.LastReset != prevLastReset {
			t.Fatalf("pre-dispatch WriteWarmupRun failure must roll back ResetKeys and restore LastReset=%q, got %+v", prevLastReset, afterIntentFailMarks)
		}
		mu.Lock()
		gotVerifies := verifyCalls
		mu.Unlock()
		if gotVerifies != 0 {
			t.Fatalf("expected 0 verifies when WriteWarmupRun failed, got %d", gotVerifies)
		}

		// (b) Canceled ReadWarmupTask wraps errWarmupPreDispatchRefused + context.Canceled,
		//     and detached releaseReservedWarmupSlot still restores prevLastReset and clears
		//     ResetKeys even when passed an already-canceled context.
		mgmtClient, err := handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		staleFiles := map[string]management.AuthFile{"codex-a": codexFile, "claude-b": claudeFile}
		if _, err := handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, task.ID, now.UnixMilli(), func(m warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			m.LastReset = nextResetISO
			m.ResetKeys = []string{prevLastReset}
			return m, true, nil
		}); err != nil {
			t.Fatal(err)
		}
		canceledCtx, cancelImmediate := context.WithCancel(ctx)
		cancelImmediate()
		if _, err := handler.executeTaskRun(canceledCtx, mgmtClient, &warmup.Catalog{}, staleFiles, task, "schedule", now.Format(time.RFC3339), prevLastReset); !errors.Is(err, errWarmupPreDispatchRefused) || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled ReadWarmupTask to wrap errWarmupPreDispatchRefused + context.Canceled, got %v", err)
		}
		if _, err := handler.releaseReservedWarmupSlot(canceledCtx, task, []string{prevLastReset}, prevLastReset, nextResetISO, true, now.UnixMilli()); err != nil {
			t.Fatalf("detached rollback failed under canceled ctx: %v", err)
		}
		afterCanceledRollback, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(afterCanceledRollback.ResetKeys) != 0 || afterCanceledRollback.LastReset != prevLastReset {
			t.Fatalf("detached rollback under canceled ctx must clear ResetKeys and restore LastReset=%q, got %+v", prevLastReset, afterCanceledRollback)
		}

		// (c) Account-only display rename (same AuthIndex/Provider/Trigger) must NOT
		//     block rollback or refuse dispatch / LastSent writeback.
		renamed := task
		renamed.Account = "renamed-display-label.json"
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, renamed, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, task.ID, now.UnixMilli(), func(m warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			m.LastReset = nextResetISO
			m.ResetKeys = []string{prevLastReset}
			return m, true, nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.releaseReservedWarmupSlot(ctx, task, []string{prevLastReset}, prevLastReset, nextResetISO, true, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		afterRenameRollback, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(afterRenameRollback.ResetKeys) != 0 || afterRenameRollback.LastReset != prevLastReset {
			t.Fatalf("account-only rename must still allow slot rollback: got %+v", afterRenameRollback)
		}
		if run, err := handler.executeTaskRun(ctx, mgmtClient, &warmup.Catalog{}, staleFiles, task, "schedule", now.Format(time.RFC3339), prevLastReset); err != nil || run.Outcome != "ok" {
			t.Fatalf("account-only rename must not refuse scheduled dispatch: run=%+v err=%v", run, err)
		}
		afterRenameSendMarks, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterRenameSendMarks.LastSent == "" {
			t.Fatalf("account-only rename must allow LastSent writeback, got %+v", afterRenameSendMarks)
		}

		// (d) Concurrent retarget while /verify is in flight: credential A's run
		//     completes and is recorded, but UpdateWarmupMarksIfTask refuses to
		//     clobber credential B's LastSent.
		newTargetLastReset := now.Add(4 * time.Hour).Format(time.RFC3339)
		newTargetMarks := warmup.TaskMarks{
			LastReset: newTargetLastReset,
			ResetKeys: []string{"claude-new-target-key"},
		}
		retargeted := task
		retargeted.Provider = "claude"
		retargeted.AuthIndex = "claude-b"
		retargeted.Account = "claude-b.json"
		retargeted.Trigger = warmup.Trigger{Kind: "window", Window: "five_hour"}
		var retargetErr error
		mu.Lock()
		onVerify = func() {
			if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, retargeted, now.UnixMilli()); err != nil {
				retargetErr = err
				return
			}
			_, retargetErr = handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, task.ID, now.UnixMilli(), func(warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
				return newTargetMarks, true, nil
			})
		}
		mu.Unlock()
		inFlightRun, err := handler.executeTaskRun(ctx, mgmtClient, &warmup.Catalog{}, staleFiles, renamed, "schedule", now.Format(time.RFC3339), "in-flight-key")
		mu.Lock()
		onVerify = nil
		mu.Unlock()
		if retargetErr != nil {
			t.Fatalf("in-flight retarget setup failed: %v", retargetErr)
		}
		if err != nil || inFlightRun.Outcome != "ok" || inFlightRun.AuthIndex != "codex-a" {
			t.Fatalf("expected in-flight run for credential A to finish ok, got run=%+v err=%v", inFlightRun, err)
		}
		afterInFlightMarks, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterInFlightMarks.LastSent != "" || afterInFlightMarks.LastReset != newTargetLastReset || !slices.Equal(afterInFlightMarks.ResetKeys, newTargetMarks.ResetKeys) {
			t.Fatalf("in-flight completion for old credential clobbered retargeted task marks: got %+v want %+v", afterInFlightMarks, newTargetMarks)
		}

		// (e) Concurrent retarget before dispatch or reconciliation:
		//     1) Direct executeTaskRun refuses with errWarmupPreDispatchRefused and
		//        stale releaseReservedWarmupSlot refuses to clobber newTargetMarks;
		//     2) Real production runCredentialWarmupRound that loaded task A before
		//        concurrent retarget A -> B must NOT apply stale reconciliation or
		//        dispatch against B's marks;
		//     3) Real production runCredentialWarmupRound that loaded task A before
		//        same-millisecond retarget A -> B -> A must NOT apply stale
		//        reconciliation, reservation, or dispatch against the new A generation.
		mu.Lock()
		verifyCallsBefore := verifyCalls
		mu.Unlock()
		if _, err := handler.executeTaskRun(ctx, mgmtClient, &warmup.Catalog{}, staleFiles, task, "schedule", now.Format(time.RFC3339), "old-codex-key"); !errors.Is(err, errWarmupPreDispatchRefused) {
			t.Fatalf("expected retargeted scheduled executeTaskRun to refuse with errWarmupPreDispatchRefused, got %v", err)
		}
		if _, err := handler.releaseReservedWarmupSlot(ctx, task, []string{"old-codex-key", "claude-new-target-key"}, "", newTargetLastReset, true, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		afterDirectRollback, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterDirectRollback.LastReset != newTargetLastReset || !slices.Equal(afterDirectRollback.ResetKeys, newTargetMarks.ResetKeys) {
			t.Fatalf("stale rollback clobbered retargeted task marks: got %+v want %+v", afterDirectRollback, newTargetMarks)
		}

		// Drive real runCredentialWarmupRound across A -> B retarget after ListWarmupTasks
		// and before reconciliation: old account A has a fresh snapshot whose ResetAt
		// (now + 6h) would overwrite LastReset if stale reconciliation ran.
		staleReconcileResetMS := now.Add(6 * time.Hour).UnixMilli()
		used20, rem80 := 20.0, 80.0
		staleWinRaw, _ := json.Marshal([]quota.QuotaWindow{{
			ID: "five_hour", Label: "5h window", Scope: "standard",
			UsedPercent: &used20, RemainingPercent: &rem80, ResetAtMS: &staleReconcileResetMS, PeriodHours: &periodHours,
		}})
		if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
			AuthIndex:        "codex-a",
			Provider:         "codex",
			OwnerFingerprint: headerCredentialIdentity(codexFile),
			Status:           "healthy",
			WindowsJSON:      string(staleWinRaw),
			ObservedAtMS:     now.Add(-10 * time.Second).UnixMilli(),
		}); err != nil {
			t.Fatal(err)
		}
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, task, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		var roundRetargetErr error
		roundRetargetDone := false
		mu.Lock()
		onCredList = func() {
			mu.Lock()
			if roundRetargetDone {
				mu.Unlock()
				return
			}
			roundRetargetDone = true
			mu.Unlock()
			if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, retargeted, now.UnixMilli()); err != nil {
				roundRetargetErr = err
				return
			}
			_, roundRetargetErr = handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, task.ID, now.UnixMilli(), func(warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
				return newTargetMarks, true, nil
			})
		}
		mu.Unlock()
		if err := handler.runCredentialWarmupRound(ctx); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		onCredList = nil
		mu.Unlock()
		if roundRetargetErr != nil {
			t.Fatalf("round A->B retarget setup failed: %v", roundRetargetErr)
		}
		afterRoundAB, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterRoundAB.LastReset != newTargetLastReset || !slices.Equal(afterRoundAB.ResetKeys, newTargetMarks.ResetKeys) {
			t.Fatalf("real runCredentialWarmupRound applied stale reconciliation after A->B retarget: got %+v want %+v", afterRoundAB, newTargetMarks)
		}

		// Drive real runCredentialWarmupRound across same-millisecond A -> B -> A retarget:
		// task ends back on codex-a/five_hour, but its monotonic schedule generation advanced,
		// so the stale round holding A's prior generation must NOT mutate freshAMarks or send.
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, task, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		taskA1, err := handler.repo.ReadWarmupTask(ctx, warmupInstanceID, task.ID)
		if err != nil || taskA1 == nil {
			t.Fatalf("read taskA1: %+v err=%v", taskA1, err)
		}
		freshALastReset := warmup.FormatISO(now.Add(3 * time.Hour))
		freshAMarks := warmup.TaskMarks{
			LastReset: freshALastReset,
			ResetKeys: []string{"fresh-a-gen-key"},
		}
		var abaErr error
		abaDone := false
		mu.Lock()
		onCredList = func() {
			mu.Lock()
			if abaDone {
				mu.Unlock()
				return
			}
			abaDone = true
			mu.Unlock()
			if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, retargeted, now.UnixMilli()); err != nil {
				abaErr = err
				return
			}
			if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, task, now.UnixMilli()); err != nil {
				abaErr = err
				return
			}
			_, abaErr = handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, task.ID, now.UnixMilli(), func(warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
				return freshAMarks, true, nil
			})
		}
		mu.Unlock()
		if err := handler.runCredentialWarmupRound(ctx); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		onCredList = nil
		mu.Unlock()
		if abaErr != nil {
			t.Fatalf("round A->B->A retarget setup failed: %v", abaErr)
		}
		afterRoundABA, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterRoundABA.LastReset != freshALastReset || !slices.Equal(afterRoundABA.ResetKeys, freshAMarks.ResetKeys) {
			t.Fatalf("real runCredentialWarmupRound clobbered marks after A->B->A retarget: got %+v want %+v", afterRoundABA, freshAMarks)
		}
		if _, err := handler.executeTaskRun(ctx, mgmtClient, &warmup.Catalog{}, staleFiles, *taskA1, "schedule", now.Format(time.RFC3339), "stale-a1-key"); !errors.Is(err, errWarmupPreDispatchRefused) {
			t.Fatalf("expected executeTaskRun with stale A1 generation after A->B->A to refuse, got %v", err)
		}
		if _, err := handler.releaseReservedWarmupSlot(ctx, *taskA1, []string{"fresh-a-gen-key"}, "", freshALastReset, true, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		afterStaleABARollback, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterStaleABARollback.LastReset != freshALastReset || !slices.Equal(afterStaleABARollback.ResetKeys, freshAMarks.ResetKeys) {
			t.Fatalf("stale A1 rollback clobbered new A generation marks: got %+v want %+v", afterStaleABARollback, freshAMarks)
		}
		mu.Lock()
		gotVerifies = verifyCalls - verifyCallsBefore
		mu.Unlock()
		if gotVerifies != 0 {
			t.Fatalf("expected 0 verifies sent across A->B and A->B->A retarget guards, got %d", gotVerifies)
		}

		// (f) Daily/every schedule branch also rolls back LastDue atomically when
		//     pre-dispatch refuses (WriteWarmupRun failure or canceled ReadWarmupTask),
		//     and refuses to clobber a retargeted task's LastDue.
		prevLastDue := warmup.FormatISO(now.Add(-24 * time.Hour).Add(-5 * time.Minute))
		expectedDueISO := warmup.FormatISO(now.Add(-5 * time.Minute))
		dailyTask := warmup.Task{
			ID:        "daily-rollback-task",
			Name:      "Daily Codex",
			Enabled:   true,
			Provider:  "codex",
			AuthIndex: "codex-a",
			Account:   "codex-a.json",
			Trigger:   warmup.Trigger{Kind: "daily", Time: "11:55", TimeZone: "UTC"},
			CreatedAt: warmup.FormatISO(now.Add(-48 * time.Hour)),
			UpdatedAt: warmup.FormatISO(now.Add(-48 * time.Hour)),
		}
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, dailyTask, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		loadedDaily, err := handler.repo.ReadWarmupTask(ctx, warmupInstanceID, dailyTask.ID)
		if err != nil || loadedDaily == nil {
			t.Fatalf("reload dailyTask: %+v err=%v", loadedDaily, err)
		}
		dailyTask = *loadedDaily
		if _, err := handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, dailyTask.ID, now.UnixMilli(), func(m warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			m.LastDue = prevLastDue
			return m, true, nil
		}); err != nil {
			t.Fatal(err)
		}
		// Disable the window task so this round exercises only dailyTask.
		disabledWindow := retargeted
		disabledWindow.Enabled = false
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, disabledWindow, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}

		mu.Lock()
		dailyVerifiesBefore := verifyCalls
		mu.Unlock()
		if _, err := handler.repo.SQL().Exec(`CREATE TABLE observed_daily_marks(doc TEXT);
			CREATE TRIGGER record_daily_marks AFTER UPDATE ON credential_warmup_state BEGIN
				INSERT INTO observed_daily_marks(doc) VALUES(NEW.document_json);
			END;
			CREATE TRIGGER fail_daily_run_insert BEFORE INSERT ON credential_warmup_runs BEGIN
				SELECT RAISE(ABORT, 'daily run intent unavailable');
			END`); err != nil {
			t.Fatal(err)
		}
		if err := handler.runCredentialWarmupRound(ctx); err != nil {
			t.Fatal(err)
		}
		dailyRows, err := handler.repo.SQL().Query(`SELECT doc FROM observed_daily_marks ORDER BY rowid ASC`)
		if err != nil {
			t.Fatal(err)
		}
		var dailyHistory []warmup.TaskMarks
		for dailyRows.Next() {
			var raw string
			if err := dailyRows.Scan(&raw); err != nil {
				t.Fatal(err)
			}
			var m warmup.TaskMarks
			if err := json.Unmarshal([]byte(raw), &m); err != nil {
				t.Fatal(err)
			}
			dailyHistory = append(dailyHistory, m)
		}
		dailyRows.Close()
		if _, err := handler.repo.SQL().Exec(`DROP TRIGGER fail_daily_run_insert; DROP TRIGGER record_daily_marks; DROP TABLE observed_daily_marks`); err != nil {
			t.Fatal(err)
		}
		if len(dailyHistory) < 2 || dailyHistory[len(dailyHistory)-2].LastDue != expectedDueISO {
			t.Fatalf("expected daily reservation to advance LastDue to %q before rollback, got %+v", expectedDueISO, dailyHistory)
		}
		afterDailyFail, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, dailyTask.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterDailyFail.LastDue != prevLastDue {
			t.Fatalf("expected daily pre-dispatch failure to restore LastDue=%q, got %+v", prevLastDue, afterDailyFail)
		}

		// Canceled ReadWarmupTask + detached releaseReservedWarmupDueSlot under canceled ctx.
		if _, err := handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, dailyTask.ID, now.UnixMilli(), func(m warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			m.LastDue = expectedDueISO
			return m, true, nil
		}); err != nil {
			t.Fatal(err)
		}
		canceledDailyCtx, cancelDaily := context.WithCancel(ctx)
		cancelDaily()
		if _, err := handler.executeTaskRun(canceledDailyCtx, mgmtClient, &warmup.Catalog{}, staleFiles, dailyTask, "schedule", expectedDueISO, ""); !isWarmupPreDispatchRefusal(err) || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected canceled daily ReadWarmupTask to classify as pre-dispatch refusal + context.Canceled, got %v", err)
		}
		if _, err := handler.releaseReservedWarmupDueSlot(canceledDailyCtx, dailyTask, prevLastDue, expectedDueISO, now.UnixMilli()); err != nil {
			t.Fatalf("detached daily LastDue rollback failed under canceled ctx: %v", err)
		}
		afterCanceledDaily, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, dailyTask.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterCanceledDaily.LastDue != prevLastDue {
			t.Fatalf("expected detached daily rollback under canceled ctx to restore LastDue=%q, got %+v", prevLastDue, afterCanceledDaily)
		}
		mu.Lock()
		gotDailyVerifies := verifyCalls - dailyVerifiesBefore
		mu.Unlock()
		if gotDailyVerifies != 0 {
			t.Fatalf("expected 0 verifies on pre-dispatch daily refusal, got %d", gotDailyVerifies)
		}

		// Ownership guard: if the daily task was retargeted before rollback runs,
		// releaseReservedWarmupDueSlot must NOT overwrite the new target's LastDue.
		retargetedDaily := dailyTask
		retargetedDaily.Provider = "claude"
		retargetedDaily.AuthIndex = "claude-b"
		retargetedDaily.Account = "claude-b.json"
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, retargetedDaily, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, dailyTask.ID, now.UnixMilli(), func(m warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			m.LastDue = expectedDueISO
			return m, true, nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.releaseReservedWarmupDueSlot(ctx, dailyTask, prevLastDue, expectedDueISO, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		afterRetargetDaily, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, dailyTask.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterRetargetDaily.LastDue != expectedDueISO {
			t.Fatalf("stale daily rollback clobbered retargeted task LastDue: got %+v want %q", afterRetargetDaily, expectedDueISO)
		}

		// (g) Pure disable after window slot reservation keeps Version stable so
		//     pre-dispatch refusal (errWarmupTaskNotFound) still cleanly releases
		//     ResetKeys/LastReset, leaving the same-hour slot available on re-enable.
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, task, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		activeTask, err := handler.repo.ReadWarmupTask(ctx, warmupInstanceID, task.ID)
		if err != nil || activeTask == nil {
			t.Fatalf("reload active window task: %+v err=%v", activeTask, err)
		}
		if _, err := handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, activeTask.ID, now.UnixMilli(), func(warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			return warmup.TaskMarks{LastReset: nextResetISO, ResetKeys: []string{prevLastReset}}, true, nil
		}); err != nil {
			t.Fatal(err)
		}
		disabledSameTarget := *activeTask
		disabledSameTarget.Enabled = false
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, disabledSameTarget, now.UnixMilli()+1000); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.executeTaskRun(ctx, mgmtClient, &warmup.Catalog{}, staleFiles, *activeTask, "schedule", now.Format(time.RFC3339), prevLastReset); !errors.Is(err, errWarmupTaskNotFound) {
			t.Fatalf("expected disabled scheduled task to refuse with errWarmupTaskNotFound, got %v", err)
		}
		if _, err := handler.releaseReservedWarmupSlot(ctx, *activeTask, []string{prevLastReset}, prevLastReset, nextResetISO, true, now.UnixMilli()+1000); err != nil {
			t.Fatal(err)
		}
		afterDisableRollback, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, activeTask.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(afterDisableRollback.ResetKeys) != 0 || afterDisableRollback.LastReset != prevLastReset {
			t.Fatalf("pure disable after reservation must still release ResetKeys and restore LastReset=%q, got %+v", prevLastReset, afterDisableRollback)
		}

		// (h) Pure disable during an in-flight manual warmup run keeps Version stable
		//     so successful CPA verify still records LastSent (preventing duplicate
		//     sends against a stale idle snapshot after re-enable).
		reenabledSameTarget := *activeTask
		reenabledSameTarget.Enabled = true
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, reenabledSameTarget, now.UnixMilli()+2000); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.repo.UpdateWarmupMarks(ctx, warmupInstanceID, activeTask.ID, now.UnixMilli()+2000, func(warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			return warmup.TaskMarks{LastReset: prevLastReset}, true, nil
		}); err != nil {
			t.Fatal(err)
		}
		var disableMidFlightErr error
		mu.Lock()
		onVerify = func() {
			midDisabled := reenabledSameTarget
			midDisabled.Enabled = false
			disableMidFlightErr = handler.repo.WriteWarmupTask(ctx, warmupInstanceID, midDisabled, now.UnixMilli()+3000)
		}
		mu.Unlock()
		manualRun, err := handler.executeTaskRun(ctx, mgmtClient, &warmup.Catalog{}, staleFiles, reenabledSameTarget, "manual", "", "")
		mu.Lock()
		onVerify = nil
		mu.Unlock()
		if disableMidFlightErr != nil {
			t.Fatalf("mid-flight pure disable failed: %v", disableMidFlightErr)
		}
		if err != nil || manualRun.Outcome != "ok" {
			t.Fatalf("expected manual run disabled mid-flight to complete ok, run=%+v err=%v", manualRun, err)
		}
		afterManualDisableMarks, err := handler.repo.ReadWarmupMarks(ctx, warmupInstanceID, activeTask.ID)
		if err != nil {
			t.Fatal(err)
		}
		if afterManualDisableMarks.LastSent == "" {
			t.Fatalf("pure disable during successful manual verify must still persist LastSent, got %+v", afterManualDisableMarks)
		}
	})

	t.Run("agent quota_warmup_task_save preview and approval disables legacy copilot_premium with mismatched filename or account-only target", func(t *testing.T) {
		now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
		copilotFile := management.AuthFile{
			ID: "copilot-legacy-1", Name: "copilot-live.json", AuthIndex: "exact-copilot",
			Type: "copilot", Provider: "copilot", Label: "octoalice",
		}
		cpaServer := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/credentials":
				_ = json.NewEncoder(w).Encode(map[string]any{"files": []management.AuthFile{copilotFile}})
			case "/v8/management/credentials/models":
				_, _ = w.Write([]byte(`{"models":[{"id":"gpt-5.4-mini"}]}`))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		t.Cleanup(cpaServer.Close)

		fixture := newProviderTestFixture(t)
		handler := fixture.handler
		handler.nowFn = func() time.Time { return now }
		pointPlaygroundAt(t, handler, cpaServer.URL)
		if err := handler.ensureAgent(); err != nil {
			t.Fatal(err)
		}
		legacyTask := warmup.Task{
			ID:        "legacy-copilot-premium",
			Name:      "Legacy Copilot",
			Enabled:   true,
			Provider:  "copilot",
			AuthIndex: "exact-copilot",
			Account:   "legacy-display-label",
			Trigger:   warmup.Trigger{Kind: "window", Window: "copilot_premium"},
		}
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, legacyTask, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}

		principal := capability.Principal{ID: handler.auth.CapabilityIdentity(), Adapter: "agent", IsAdmin: true}
		// 1. Omitted account succeeds BOTH preview and approved execution, keeping stored Account.
		omitAccountBody := `{"action":"warmup_save","warmup_task":{"id":"legacy-copilot-premium","name":"","enabled":false,"provider":"copilot","auth_index":"exact-copilot","account":"","model":"","trigger":{"kind":"window","window":"copilot_premium"}}}`
		previewRes, err := handler.agent.executor.Invoke(ctx, principal, "quota_mutate", json.RawMessage(omitAccountBody), "")
		if err != nil || previewRes.Status != "pending" || previewRes.OperationID == "" {
			t.Fatalf("expected omitted-account pure disable preview to succeed, res=%+v err=%v", previewRes, err)
		}
		decided, err := handler.agent.executor.Decide(ctx, principal, previewRes.OperationID, true, "")
		if err != nil || decided.Status != "success" {
			t.Fatalf("expected approved pure disable to succeed, op=%+v err=%v", decided, err)
		}
		persisted, err := handler.repo.ReadWarmupTask(ctx, warmupInstanceID, legacyTask.ID)
		if err != nil || persisted == nil || persisted.Enabled || persisted.Account != "legacy-display-label" {
			t.Fatalf("expected legacy task disabled with preserved account label, got %+v err=%v", persisted, err)
		}

		// 2. Legacy Account-only task (AuthIndex == "") must still purely disable
		//    even when the live catalog has a matching credential with AuthIndex set.
		accountOnlyTask := warmup.Task{
			ID:        "legacy-copilot-account-only",
			Name:      "Legacy Account-Only Copilot",
			Enabled:   true,
			Provider:  "copilot",
			AuthIndex: "",
			Account:   "copilot-live.json",
			Trigger:   warmup.Trigger{Kind: "window", Window: "copilot_premium"},
		}
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, accountOnlyTask, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		accountOnlyBody := `{"action":"warmup_save","warmup_task":{"id":"legacy-copilot-account-only","name":"","enabled":false,"provider":"copilot","auth_index":"","account":"copilot-live.json","model":"","trigger":{"kind":"window","window":"copilot_premium"}}}`
		acctPreview, err := handler.agent.executor.Invoke(ctx, principal, "quota_mutate", json.RawMessage(accountOnlyBody), "")
		if err != nil || acctPreview.Status != "pending" || acctPreview.OperationID == "" {
			t.Fatalf("expected account-only pure disable preview to succeed, res=%+v err=%v", acctPreview, err)
		}
		acctDecided, err := handler.agent.executor.Decide(ctx, principal, acctPreview.OperationID, true, "")
		if err != nil || acctDecided.Status != "success" {
			t.Fatalf("expected approved account-only pure disable to succeed, op=%+v err=%v", acctDecided, err)
		}
		persistedAcctOnly, err := handler.repo.ReadWarmupTask(ctx, warmupInstanceID, accountOnlyTask.ID)
		if err != nil || persistedAcctOnly == nil || persistedAcctOnly.Enabled || persistedAcctOnly.AuthIndex != "" || persistedAcctOnly.Account != "copilot-live.json" {
			t.Fatalf("expected account-only legacy task disabled without catalog AuthIndex fill, got %+v err=%v", persistedAcctOnly, err)
		}

		// 3. Explicitly tampering Account to CPA filename must be rejected at preview AND save.
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, legacyTask, now.UnixMilli()); err != nil {
			t.Fatal(err)
		}
		tamperBody := `{"action":"warmup_save","warmup_task":{"id":"legacy-copilot-premium","name":"","enabled":false,"provider":"copilot","auth_index":"exact-copilot","account":"copilot-live.json","model":"","trigger":{"kind":"window","window":"copilot_premium"}}}`
		tamperRes, err := handler.agent.executor.Invoke(ctx, principal, "quota_mutate", json.RawMessage(tamperBody), "")
		if err != nil || tamperRes.Status != "error" || tamperRes.Code != "invalid_parameters" || tamperRes.Detail != "invalid_window" {
			t.Fatalf("expected tampered account disable preview rejection, res=%+v err=%v", tamperRes, err)
		}
		if _, err := handler.saveWarmupTask(ctx, legacyTask.ID, warmup.TaskInput{
			Enabled: false, Provider: "copilot", AuthIndex: "exact-copilot", Account: "copilot-live.json",
			Trigger: warmup.Trigger{Kind: "window", Window: "copilot_premium"},
		}); err == nil {
			t.Fatal("expected direct saveWarmupTask to reject explicitly tampered account on legacy copilot_premium")
		}
	})
}

func TestWarmupRefreshBackoffAndCatalogIsolatedAcrossCredentialReplacement(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC)

	var mu sync.Mutex
	currentFile := management.AuthFile{
		ID: "meta-id-a", Name: "meta-a.json", AuthIndex: "exact-meta",
		Type: "meta", Provider: "meta", Email: "alice@example.test",
	}
	credentialRaw := `{"type":"meta","email":"alice@example.test","dca_token":"dca:alice"}`
	usageReads := 0

	cpaServer := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		liveFile := currentFile
		credRaw := credentialRaw
		mu.Unlock()
		switch r.URL.Path {
		case "/v8/management/credentials":
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []management.AuthFile{liveFile}})
		case "/v8/management/credentials/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"meta-mini"}]}`))
		case "/v8/management/credentials/download":
			_, _ = w.Write([]byte(credRaw))
		case "/v8/management/requests/api-call":
			mu.Lock()
			usageReads++
			mu.Unlock()
			resetSec := now.Add(4 * time.Hour).Unix()
			_, _ = fmt.Fprintf(w, `{"status_code":200,"body":{"subs_tier_name":"Muse Pro","is_subs_active":true,"subs_usage":{"window":{"used_percent":20,"window_duration_mins":300,"resets_at":%d},"weekly":{"used_percent":10}}}}`, resetSec)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	fixture := newProviderTestFixture(t)
	handler := fixture.handler
	handler.nowFn = func() time.Time { return now }
	pointPlaygroundAt(t, handler, cpaServer.URL)

	// Persist Alice's snapshot with her owner fingerprint.
	if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
		AuthIndex:        "exact-meta",
		Provider:         "meta",
		OwnerFingerprint: headerCredentialIdentity(currentFile),
		Status:           "healthy",
		WindowsJSON:      fmt.Sprintf(`[{"id":"meta_window","label":"5-hour window","scope":"standard","used_percent":25,"remaining_percent":75,"reset_at_ms":%d}]`, now.Add(-2*time.Minute).UnixMilli()),
		ObservedAtMS:     now.Add(-10 * time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
		Provider: "meta", AuthIndex: "exact-meta", Enabled: true,
		Trigger: warmup.Trigger{Kind: "window", Window: "meta_window"},
	}); err != nil {
		t.Fatal(err)
	}

	// Trigger an audit failure on Alice so Alice enters the 5-minute warmup refresh backoff.
	if _, err := handler.repo.SQL().Exec(`CREATE TRIGGER fail_meta_alice_audit BEFORE INSERT ON audit_events
		WHEN NEW.action = 'quota.refresh' AND NEW.target_id = 'exact-meta' AND NEW.result = 'attempt'
		BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	if !handler.warmupRefreshBackoffActive(currentFile, now) {
		t.Fatal("expected Alice to enter warmup refresh backoff after failed audit")
	}

	// Restore audit writes and replace exact-meta with Bob without advancing the clock.
	if _, err := handler.repo.SQL().Exec(`DROP TRIGGER fail_meta_alice_audit`); err != nil {
		t.Fatal(err)
	}
	bobFile := management.AuthFile{
		ID: "meta-id-b", Name: "meta-b.json", AuthIndex: "exact-meta",
		Type: "meta", Provider: "meta", Email: "bob@example.test",
	}
	mu.Lock()
	currentFile = bobFile
	credentialRaw = `{"type":"meta","email":"bob@example.test","dca_token":"dca:bob"}`
	mu.Unlock()

	// Warmup catalog must not expose Alice's stored window onto Bob.
	state, err := handler.warmupState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if acc := findCatalogAccount(state.Catalog, warmup.Task{Provider: "meta", AuthIndex: "exact-meta"}); acc == nil || len(acc.Windows) != 0 || acc.SnapshotAt != "" {
		t.Fatalf("warmup catalog leaked Alice's snapshot onto Bob: %+v", acc)
	}

	// Bob must not inherit Alice's backoff and refreshes immediately in the same minute.
	if handler.warmupRefreshBackoffActive(bobFile, now) {
		t.Fatal("Bob unexpectedly inherited Alice's warmup refresh backoff")
	}
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotReads := usageReads
	mu.Unlock()
	if gotReads != 1 {
		t.Fatalf("expected Bob to refresh immediately without Alice's backoff, usageReads=%d", gotReads)
	}
}

func TestWarmupWindowTriggerIdleAndResetGrace(t *testing.T) {
	t.Parallel()
	fixture := &warmupFixture{provider: "claude", isActive: false}
	handler := newWarmupHandler(t, fixture)
	ctx := context.Background()
	now := time.Date(2026, 10, 13, 6, 15, 0, 0, time.UTC)
	handler.nowFn = func() time.Time { return now }

	state, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
		Enabled:   true,
		Provider:  "claude",
		AuthIndex: "exact-claude",
		Trigger:   warmup.Trigger{Kind: "window", Window: "five_hour"},
	})
	if err != nil {
		t.Fatal(err)
	}
	taskID := state.Tasks[0].ID

	// Round 0: If the Claude provider read gate is paused for 2 minutes by another credential's 429,
	// the deferred read must not trigger a 5-minute warmup failure backoff; once the 2-minute pause
	// expires, the round reads quota and fires immediately.
	gate := handler.quotaReadGates.claudeGate()
	gate.mu.Lock()
	gate.pausedUntilMS = now.Add(QUOTA_RATE_LIMIT_PROVIDER_PAUSE).UnixMilli()
	gate.mu.Unlock()
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 0 || fixture.usageReads != 0 {
		t.Fatalf("expected deferred read during provider pause to skip upstream read and send, got sends=%d usageReads=%d", fixture.sends, fixture.usageReads)
	}
	fixture.mu.Unlock()

	// Round 1 at +2m01s (provider pause expired, well under the 5m failure backoff): refreshes quota and fires once.
	now = now.Add(QUOTA_RATE_LIMIT_PROVIDER_PAUSE + time.Second)
	resetTarget := now.Add(5 * time.Hour)
	fixture.mu.Lock()
	fixture.resetAt = resetTarget
	fixture.mu.Unlock()

	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 1 || fixture.lastModel != "claude-haiku-4-5" {
		t.Fatalf("expected 1 auto-model send on idle window, got sends=%d model=%s", fixture.sends, fixture.lastModel)
	}
	fixture.mu.Unlock()

	// Round 2 at +30s: Does not re-fire in the same idle hour or before POST_SEND_SETTLE
	now = now.Add(30 * time.Second)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 1 {
		t.Fatalf("unexpected duplicate send at +30s: %d", fixture.sends)
	}
	fixture.mu.Unlock()

	// Round 3 at +65s (after POST_SEND_SETTLE): refreshes quota to observe new active resets_at, records LastReset, does not fire
	now = now.Add(35 * time.Second)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	marks, err := handler.repo.ReadWarmupMarks(ctx, "default", taskID)
	if err != nil || marks.LastReset != warmup.FormatISO(resetTarget) {
		t.Fatalf("expected LastReset=%s, got %+v (err=%v)", warmup.FormatISO(resetTarget), marks, err)
	}
	fixture.mu.Lock()
	if fixture.sends != 1 {
		t.Fatalf("unexpected send while window active: %d", fixture.sends)
	}
	fixture.mu.Unlock()

	// Round 4 at resetTarget + 10s (before 30s grace): refreshes quota, does not fire yet
	nextReset := resetTarget.Add(5 * time.Hour)
	fixture.mu.Lock()
	fixture.resetAt = nextReset
	fixture.mu.Unlock()
	now = resetTarget.Add(10 * time.Second)
	// Keep snapshot before resetTarget so we test the 30s grace on resetTarget first
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}

	// Simulate window still reporting resetTarget until resetTarget + 31s
	marks.LastReset = resetTarget.Format(time.RFC3339)
	_ = handler.repo.WriteWarmupMarks(ctx, "default", taskID, marks, now.UnixMilli())
	account := &warmup.CatalogAccount{
		AuthIndex:  "exact-claude",
		SnapshotAt: warmup.FormatISO(resetTarget.Add(-time.Minute)),
		Windows: []warmup.QuotaWindow{
			{ID: "five_hour", Label: "5h", ResetsAt: resetTarget.Format(time.RFC3339)},
		},
	}
	dueBeforeGrace := warmup.CurrentWindowDue(state.Tasks[0], account, marks, resetTarget.Add(10*time.Second))
	if dueBeforeGrace == nil || dueBeforeGrace.At != warmup.FormatISO(resetTarget.Add(warmup.WINDOW_GRACE)) {
		t.Fatalf("expected due at resetTarget+30s, got %+v", dueBeforeGrace)
	}
}

func TestWarmupDailyAndEveryCatchup(t *testing.T) {
	t.Parallel()
	fixture := &warmupFixture{provider: "codex"}
	handler := newWarmupHandler(t, fixture)
	ctx := context.Background()
	createdAt := time.Date(2026, 10, 13, 6, 0, 0, 0, time.UTC)
	now := createdAt
	handler.nowFn = func() time.Time { return now }

	state, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
		Enabled:   true,
		Provider:  "codex",
		AuthIndex: "exact-codex",
		Trigger:   warmup.Trigger{Kind: "daily", Time: "08:00", TimeZone: "UTC"},
	})
	if err != nil {
		t.Fatal(err)
	}
	taskID := state.Tasks[0].ID

	// Jump to 08:05 (5 minutes past 08:00 -> > 90s lag -> source = "catchup")
	now = time.Date(2026, 10, 13, 8, 5, 0, 0, time.UTC)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	runs, err := handler.repo.ListWarmupRuns(ctx, "default")
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected 1 catchup run, got %+v (err=%v)", runs, err)
	}
	if runs[0].TaskID != taskID || runs[0].Outcome != "ok" || runs[0].Source != "catchup" || runs[0].Model != "gpt-5.4-mini" {
		t.Fatalf("unexpected catchup run: %+v", runs[0])
	}

	// Second tick at 08:06 must not replay the same daily slot
	now = time.Date(2026, 10, 13, 8, 6, 0, 0, time.UTC)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 1 {
		t.Fatalf("daily slot replayed: sends=%d", fixture.sends)
	}
	fixture.mu.Unlock()
}

func TestWarmupRestartRecoversInterruptedRuns(t *testing.T) {
	t.Parallel()
	handler := newWarmupHandler(t, &warmupFixture{})
	ctx := context.Background()
	run := warmup.Run{
		ID:        "r_interrupted",
		TaskID:    "t_1",
		TaskName:  "Interrupted Task",
		At:        "2026-10-13T06:00:00Z",
		Outcome:   "running",
		Source:    "manual",
		Provider:  "claude",
		AuthIndex: "exact-claude",
		Account:   "claude.json",
		Model:     "claude-haiku-4-5",
	}
	if err := handler.repo.WriteWarmupRun(ctx, "default", run); err != nil {
		t.Fatal(err)
	}
	state, err := handler.warmupState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Runs) != 1 || state.Runs[0].Outcome != "unknown" || state.Runs[0].Message != "interrupted_by_restart" {
		t.Fatalf("interrupted run was not recovered: %+v", state.Runs)
	}
}

func TestWarmupDemoRefusesDirectOperationAdapters(t *testing.T) {
	t.Parallel()
	handler := newWarmupHandler(t, &warmupFixture{})
	handler.cfg.IsDemoMode = true
	ctx := context.Background()
	if _, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
		Enabled:   true,
		Provider:  "claude",
		AuthIndex: "exact-claude",
		Trigger:   warmup.Trigger{Kind: "window", Window: "five_hour"},
	}); err == nil || err.Error() != "demo_operation_refused" {
		t.Fatalf("demo saveWarmupTask: %v", err)
	}
	if _, err := handler.removeWarmupTask(ctx, "t_1"); err == nil || err.Error() != "demo_operation_refused" {
		t.Fatalf("demo removeWarmupTask: %v", err)
	}
	if _, err := handler.triggerWarmupTask(ctx, "t_1"); err == nil || err.Error() != "demo_operation_refused" {
		t.Fatalf("demo triggerWarmupTask: %v", err)
	}
}

func TestWarmupCodexSlidingIdleAndCycleRolloverFiresOnSchedule(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 13, 11, 3, 0, 0, time.UTC)
	fixture := &warmupFixture{
		provider:          "codex",
		isSlidingWhenIdle: true,
		clockFn:           func() time.Time { return now },
	}
	handler := newWarmupHandler(t, fixture)
	handler.nowFn = func() time.Time { return now }
	ctx := context.Background()
	caller, baseURL := warmupHTTPClient(t, handler)

	state := postWarmupTaskWire(t, caller, baseURL, map[string]any{
		"enabled":    true,
		"provider":   "codex",
		"auth_index": "exact-codex",
		"trigger":    map[string]any{"kind": "window", "window": "five_hour"},
	})
	taskID := state.Tasks[0].ID

	// Round 1 at 11:03:00Z: reads initial snapshot (reset_at = 16:03:00Z, used_percent = 0) and records baseline.
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 0 || fixture.usageReads != 1 {
		t.Fatalf("round 1: sends=%d usageReads=%d, want 0 and 1", fixture.sends, fixture.usageReads)
	}
	fixture.mu.Unlock()

	// Round 2 at 11:04:00Z (+60s): confirmation read sees reset_at slid to 16:04:00Z -> fires immediately.
	now = now.Add(time.Minute)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	lockedFirstReset := now.Add(5 * time.Hour)
	fixture.mu.Lock()
	if fixture.sends != 1 || fixture.lastModel != "gpt-5.4-mini" || fixture.usageReads != 2 {
		t.Fatalf("round 2: sends=%d model=%q usageReads=%d, want 1 gpt-5.4-mini and 2", fixture.sends, fixture.lastModel, fixture.usageReads)
	}
	fixture.mu.Unlock()
	codexSettingsAfterRound2 := getWarmupSettingsWire(t, caller, baseURL)
	if len(codexSettingsAfterRound2.Runs) != 1 || codexSettingsAfterRound2.Runs[0].TaskID != taskID || codexSettingsAfterRound2.Runs[0].Outcome != "ok" || codexSettingsAfterRound2.Runs[0].Source != "schedule" {
		t.Fatalf("expected recorded scheduled Codex run over HTTP, got %+v", codexSettingsAfterRound2.Runs)
	}

	// Round 3 at 11:05:05Z (after POST_SEND_SETTLE): reads locked reset_at (16:04:00Z) with 0% usage and confirms active cycle.
	now = now.Add(65 * time.Second)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	readsAfterSettle := fixture.usageReads
	fixture.mu.Unlock()
	if readsAfterSettle != 3 {
		t.Fatalf("expected 1 post-send settle read (total 3), got %d", readsAfterSettle)
	}
	codexSettingsAfterSettle := getWarmupSettingsWire(t, caller, baseURL)
	if gotNext := codexSettingsAfterSettle.Next[taskID]; gotNext == nil || *gotNext != warmup.FormatISO(lockedFirstReset.Add(warmup.WINDOW_GRACE)) {
		t.Fatalf("unexpected Codex HTTP next after settle: %v", gotNext)
	}

	// Mid-cycle ticks make no redundant quota reads and send nothing.
	for _, step := range []time.Duration{time.Minute, time.Hour, 2 * time.Hour} {
		now = now.Add(step)
		if err := handler.runCredentialWarmupRound(ctx); err != nil {
			t.Fatal(err)
		}
	}
	fixture.mu.Lock()
	if fixture.sends != 1 || fixture.usageReads != 3 {
		t.Fatalf("mid-cycle: sends=%d usageReads=%d, want 1 and 3", fixture.sends, fixture.usageReads)
	}
	fixture.mu.Unlock()

	// Five-hour rollover at lockedFirstReset + 35s: upstream returns a fresh sliding 5h boundary, and warmup fires on schedule.
	now = lockedFirstReset.Add(35 * time.Second)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 2 || fixture.usageReads != 4 {
		t.Fatalf("post-rollover: sends=%d usageReads=%d, want 2 and 4", fixture.sends, fixture.usageReads)
	}
	fixture.mu.Unlock()
	codexSettingsAfterRollover := getWarmupSettingsWire(t, caller, baseURL)
	if len(codexSettingsAfterRollover.Runs) != 2 || codexSettingsAfterRollover.Runs[0].Outcome != "ok" || codexSettingsAfterRollover.Runs[0].ResetKey != warmup.FormatISO(lockedFirstReset) {
		t.Fatalf("expected second scheduled Codex run for %s over HTTP, got %+v", warmup.FormatISO(lockedFirstReset), codexSettingsAfterRollover.Runs)
	}
}

func TestWarmupAntigravityGroupedWindowRolloverFiresAndHonorsRefreshBackoff(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 13, 11, 4, 0, 0, time.UTC)
	fiveReset1 := time.Date(2026, 11, 13, 12, 27, 0, 0, time.UTC)
	weekReset1 := time.Date(2026, 11, 18, 17, 21, 0, 0, time.UTC)
	fixture := &warmupFixture{
		provider:          "antigravity",
		agFiveRemaining:   0.77,
		agWeeklyRemaining: 0.30,
		agFiveResetAt:     fiveReset1,
		agWeeklyResetAt:   weekReset1,
		clockFn:           func() time.Time { return now },
	}
	handler := newWarmupHandler(t, fixture)
	handler.nowFn = func() time.Time { return now }
	ctx := context.Background()

	// Seed initial Antigravity quota observation so grouped window IDs are present in the catalog.
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	client, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if handler.refreshWarmupQuota(ctx, client, findWarmupTestFile(t, handler, ctx, "exact-antigravity")) != warmupQuotaRefreshed {
		t.Fatal("initial antigravity quota seed failed")
	}
	caller, baseURL := warmupHTTPClient(t, handler)

	fiveState := postWarmupTaskWire(t, caller, baseURL, map[string]any{
		"enabled":    true,
		"provider":   "antigravity",
		"auth_index": "exact-antigravity",
		"model":      "gemini-3.8-flash",
		"trigger":    map[string]any{"kind": "window", "window": "ag_Gemini Models_gemini-5h"},
	})
	fiveTaskID := fiveState.Tasks[0].ID

	allState := postWarmupTaskWire(t, caller, baseURL, map[string]any{
		"enabled":    true,
		"provider":   "antigravity",
		"auth_index": "exact-antigravity",
		"model":      "gemini-3.8-flash",
		"trigger":    map[string]any{"kind": "window", "window": "ag_Gemini Models_gemini-week"},
	})
	var weekTaskID string
	for _, task := range allState.Tasks {
		if task.ID != fiveTaskID {
			weekTaskID = task.ID
		}
	}
	initialSettings := getWarmupSettingsWire(t, caller, baseURL)
	if got5h := initialSettings.Next[fiveTaskID]; got5h == nil || *got5h != warmup.FormatISO(fiveReset1.Add(warmup.WINDOW_GRACE)) {
		t.Fatalf("unexpected 5h HTTP next instant: %v", got5h)
	}
	if gotWeek := initialSettings.Next[weekTaskID]; gotWeek == nil || *gotWeek != warmup.FormatISO(weekReset1.Add(warmup.WINDOW_GRACE)) {
		t.Fatalf("unexpected weekly HTTP next instant: %v", gotWeek)
	}
	if len(initialSettings.Runs) != 0 {
		t.Fatalf("expected 0 initial HTTP runs, got %d", len(initialSettings.Runs))
	}

	// Phase 1: Normal rollover at fiveReset1 + 35s — upstream reports 100% remaining and next reset +5h.
	fiveReset2 := fiveReset1.Add(5 * time.Hour)
	fixture.mu.Lock()
	fixture.agFiveRemaining = 1.0
	fixture.agFiveResetAt = fiveReset2
	fixture.mu.Unlock()
	now = fiveReset1.Add(35 * time.Second)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 1 || fixture.lastModel != "gemini-3.8-flash" {
		t.Fatalf("phase 1 rollover: sends=%d model=%q, want 1 gemini-3.8-flash", fixture.sends, fixture.lastModel)
	}
	fixture.mu.Unlock()
	rolloverSettings := getWarmupSettingsWire(t, caller, baseURL)
	if got5h := rolloverSettings.Next[fiveTaskID]; got5h == nil || *got5h != warmup.FormatISO(fiveReset2.Add(warmup.WINDOW_GRACE)) {
		t.Fatalf("unexpected 5h HTTP next instant after rollover: %v", got5h)
	}
	if gotWeek := rolloverSettings.Next[weekTaskID]; gotWeek == nil || *gotWeek != warmup.FormatISO(weekReset1.Add(warmup.WINDOW_GRACE)) {
		t.Fatalf("unexpected weekly HTTP next instant after 5h rollover: %v", gotWeek)
	}
	if len(rolloverSettings.Runs) != 1 || rolloverSettings.Runs[0].TaskID != fiveTaskID || rolloverSettings.Runs[0].Outcome != "ok" || rolloverSettings.Runs[0].ResetKey != warmup.FormatISO(fiveReset1) {
		t.Fatalf("expected Antigravity 5h HTTP run without firing weekly task (%s), got %+v", weekTaskID, rolloverSettings.Runs)
	}

	// Settle post-send quota reading for cycle 2.
	now = now.Add(65 * time.Second)
	fixture.mu.Lock()
	fixture.agFiveRemaining = 0.99
	fixture.mu.Unlock()
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}

	// Phase 2: At fiveReset2 + 35s, simulate a transient upstream 500 on quota read: backoff activates for 5m without burning the reset key.
	fixture.mu.Lock()
	fixture.usageHTTPStatus = http.StatusInternalServerError
	readsBeforeFailure := fixture.usageReads
	fixture.mu.Unlock()
	now = fiveReset2.Add(35 * time.Second)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	now = fiveReset2.Add(95 * time.Second)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	// One failed Antigravity quota read tries the 3 regional Cloud Code endpoints, then backs off for 5m.
	if fixture.sends != 1 || fixture.usageReads != readsBeforeFailure+3 {
		t.Fatalf("during 5m backoff: sends=%d usageReads=%d, want 1 and %d", fixture.sends, fixture.usageReads, readsBeforeFailure+3)
	}
	fiveReset3 := fiveReset2.Add(5 * time.Hour)
	fixture.usageHTTPStatus = http.StatusOK
	fixture.agFiveRemaining = 1.0
	fixture.agFiveResetAt = fiveReset3
	fixture.mu.Unlock()

	now = fiveReset2.Add(warmupRefreshBackoff + 40*time.Second)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 2 {
		t.Fatalf("after recovery: sends=%d, want 2", fixture.sends)
	}
	fixture.mu.Unlock()

	// Settle post-send quota reading for cycle 3, then simulate an external quota refresh (e.g. RunQuotaAutoRefresh)
	// landing right after fiveReset3 before the warmup round ticks: warmup must still fire.
	now = now.Add(65 * time.Second)
	fixture.mu.Lock()
	fixture.agFiveRemaining = 0.99
	fixture.mu.Unlock()
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}

	fiveReset4 := fiveReset3.Add(5 * time.Hour)
	now = fiveReset3.Add(40 * time.Second)
	fixture.mu.Lock()
	fixture.agFiveRemaining = 1.0
	fixture.agFiveResetAt = fiveReset4
	fixture.mu.Unlock()
	if handler.refreshWarmupQuota(ctx, client, findWarmupTestFile(t, handler, ctx, "exact-antigravity")) != warmupQuotaRefreshed {
		t.Fatal("external post-reset refresh failed")
	}
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 3 {
		t.Fatalf("expected external refresh before warmup tick to still fire 5h task, got sends=%d", fixture.sends)
	}
	fixture.mu.Unlock()

	// Settle post-send quota reading for cycle 4, then manually run the 5h task at fiveReset4 + 20s:
	// when a fresh 0%-usage snapshot arrives at fiveReset4 + 30s and the scheduler ticks at +31s,
	// the manual post-reset send must retire fiveReset4 so only 1 CPA send occurs for that boundary.
	now = now.Add(65 * time.Second)
	fixture.mu.Lock()
	fixture.agFiveRemaining = 0.99
	fixture.mu.Unlock()
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fiveReset5 := fiveReset4.Add(5 * time.Hour)
	now = fiveReset4.Add(20 * time.Second)
	manualResp, err := caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks/"+fiveTaskID+"/run", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = manualResp.Body.Close()
	if manualResp.StatusCode != http.StatusOK {
		t.Fatalf("manual run status=%d, want 200", manualResp.StatusCode)
	}
	fixture.mu.Lock()
	if fixture.sends != 4 {
		t.Fatalf("expected manual post-reset run to send once (total 4), got %d", fixture.sends)
	}
	fixture.agFiveRemaining = 1.0
	fixture.agFiveResetAt = fiveReset5
	fixture.mu.Unlock()
	now = fiveReset4.Add(30 * time.Second)
	if handler.refreshWarmupQuota(ctx, client, findWarmupTestFile(t, handler, ctx, "exact-antigravity")) != warmupQuotaRefreshed {
		t.Fatal("post-manual refresh failed")
	}
	now = fiveReset4.Add(31 * time.Second)
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	if fixture.sends != 4 {
		t.Fatalf("scheduler resent after post-reset manual send: sends=%d, want 4", fixture.sends)
	}
	fixture.mu.Unlock()

	// Updating only the display Account when AuthIndex stays unchanged must preserve ResetKeys/LastSent,
	// whereas switching Trigger.Window resets marks to the newly selected window's boundary.
	marksBeforeRename, err := handler.repo.ReadWarmupMarks(ctx, "default", fiveTaskID)
	if err != nil || len(marksBeforeRename.ResetKeys) == 0 {
		t.Fatalf("expected non-empty ResetKeys before rename, got %+v (err=%v)", marksBeforeRename, err)
	}
	if _, err := handler.saveWarmupTask(ctx, fiveTaskID, warmup.TaskInput{
		Enabled:   true,
		Provider:  "antigravity",
		AuthIndex: "exact-antigravity",
		Account:   "renamed-display-label",
		Model:     "gemini-3.8-flash",
		Trigger:   warmup.Trigger{Kind: "window", Window: "ag_Gemini Models_gemini-5h"},
	}); err != nil {
		t.Fatal(err)
	}
	marksAfterRename, err := handler.repo.ReadWarmupMarks(ctx, "default", fiveTaskID)
	if err != nil || !reflect.DeepEqual(marksAfterRename.ResetKeys, marksBeforeRename.ResetKeys) || marksAfterRename.LastSent != marksBeforeRename.LastSent {
		t.Fatalf("Account display rename with stable AuthIndex wiped marks: before=%+v after=%+v", marksBeforeRename, marksAfterRename)
	}
	if _, err := handler.saveWarmupTask(ctx, fiveTaskID, warmup.TaskInput{
		Enabled:   true,
		Provider:  "antigravity",
		AuthIndex: "exact-antigravity",
		Account:   "renamed-display-label",
		Model:     "gemini-3.8-flash",
		Trigger:   warmup.Trigger{Kind: "window", Window: "ag_Gemini Models_gemini-week"},
	}); err != nil {
		t.Fatal(err)
	}
	marksAfterWindowSwitch, err := handler.repo.ReadWarmupMarks(ctx, "default", fiveTaskID)
	if err != nil || len(marksAfterWindowSwitch.ResetKeys) != 0 || marksAfterWindowSwitch.LastReset != warmup.FormatISO(weekReset1) {
		t.Fatalf("switching target window did not atomically reset marks to weekly boundary: %+v (err=%v)", marksAfterWindowSwitch, err)
	}

	// Re-enabling a task concurrently with a scheduler ResetKeys update must read-modify-write inside
	// a single SQLite transaction so a newly recorded ResetKey is never overwritten.
	if _, err := handler.saveWarmupTask(ctx, fiveTaskID, warmup.TaskInput{
		Enabled:   false,
		Provider:  "antigravity",
		AuthIndex: "exact-antigravity",
		Account:   "renamed-display-label",
		Model:     "gemini-3.8-flash",
		Trigger:   warmup.Trigger{Kind: "window", Window: "ag_Gemini Models_gemini-week"},
	}); err != nil {
		t.Fatal(err)
	}
	concurrentResetKey := warmup.FormatISO(weekReset1)
	enteredSchedulerTx := make(chan struct{})
	releaseSchedulerTx := make(chan struct{})
	schedulerDone := make(chan error, 1)
	go func() {
		_, txErr := handler.repo.UpdateWarmupMarks(ctx, "default", fiveTaskID, now.UnixMilli(), func(current warmup.TaskMarks) (warmup.TaskMarks, bool, error) {
			close(enteredSchedulerTx)
			<-releaseSchedulerTx
			current.ResetKeys = append(current.ResetKeys, concurrentResetKey)
			return current, true, nil
		})
		schedulerDone <- txErr
	}()
	<-enteredSchedulerTx
	saveDone := make(chan error, 1)
	go func() {
		_, saveErr := handler.saveWarmupTask(ctx, fiveTaskID, warmup.TaskInput{
			Enabled:   true,
			Provider:  "antigravity",
			AuthIndex: "exact-antigravity",
			Account:   "renamed-display-label",
			Model:     "gemini-3.8-flash",
			Trigger:   warmup.Trigger{Kind: "window", Window: "ag_Gemini Models_gemini-week"},
		})
		saveDone <- saveErr
	}()
	// Give saveWarmupTask time to finish catalog/audit work and wait at the single-writer transaction boundary.
	time.Sleep(25 * time.Millisecond)
	close(releaseSchedulerTx)
	if err := <-schedulerDone; err != nil {
		t.Fatalf("concurrent scheduler UpdateWarmupMarks failed: %v", err)
	}
	if err := <-saveDone; err != nil {
		t.Fatalf("concurrent saveWarmupTask failed: %v", err)
	}
	marksAfterConcurrentReenable, err := handler.repo.ReadWarmupMarks(ctx, "default", fiveTaskID)
	if err != nil || !slices.Contains(marksAfterConcurrentReenable.ResetKeys, concurrentResetKey) {
		t.Fatalf("concurrent task re-enable overwrote scheduler ResetKey %q: %+v (err=%v)", concurrentResetKey, marksAfterConcurrentReenable, err)
	}

	// If an intervening save switches the persisted target before another save's transaction runs,
	// WriteWarmupTaskWithMarks must compare against the in-transaction persisted task rather than
	// retaining the intervening target's LastReset.
	enteredTargetTx := make(chan struct{})
	releaseTargetTx := make(chan struct{})
	interveningDone := make(chan error, 1)
	if _, err := handler.saveWarmupTask(ctx, fiveTaskID, warmup.TaskInput{
		Enabled:   true,
		Provider:  "antigravity",
		AuthIndex: "exact-antigravity",
		Account:   "label-before",
		Model:     "gemini-3.8-flash",
		Trigger:   warmup.Trigger{Kind: "window", Window: "ag_Gemini Models_gemini-5h"},
	}); err != nil {
		t.Fatal(err)
	}
	go func() {
		txErr := handler.repo.WriteWarmupTaskWithMarks(ctx, "default", warmup.Task{
			ID:        fiveTaskID,
			Name:      "intervening-weekly",
			Enabled:   true,
			Provider:  "antigravity",
			AuthIndex: "exact-antigravity",
			Account:   "label-before",
			Model:     "gemini-3.8-flash",
			Trigger:   warmup.Trigger{Kind: "window", Window: "ag_Gemini Models_gemini-week"},
			UpdatedAt: warmup.FormatISO(now),
		}, true, now.UnixMilli(), nil, func(_ *warmup.Task, _ warmup.TaskMarks) (*warmup.TaskMarks, error) {
			close(enteredTargetTx)
			<-releaseTargetTx
			weeklyMarks := warmup.TaskMarks{LastReset: warmup.FormatISO(weekReset1)}
			return &weeklyMarks, nil
		})
		interveningDone <- txErr
	}()
	<-enteredTargetTx
	renameSaveDone := make(chan error, 1)
	go func() {
		_, saveErr := handler.saveWarmupTask(ctx, fiveTaskID, warmup.TaskInput{
			Enabled:   true,
			Provider:  "antigravity",
			AuthIndex: "exact-antigravity",
			Account:   "label-after",
			Model:     "gemini-3.8-flash",
			Trigger:   warmup.Trigger{Kind: "window", Window: "ag_Gemini Models_gemini-5h"},
		})
		renameSaveDone <- saveErr
	}()
	time.Sleep(25 * time.Millisecond)
	close(releaseTargetTx)
	if err := <-interveningDone; err != nil {
		t.Fatalf("intervening target switch failed: %v", err)
	}
	if err := <-renameSaveDone; err != nil {
		t.Fatalf("concurrent rename save failed: %v", err)
	}
	marksAfterInterveningTarget, err := handler.repo.ReadWarmupMarks(ctx, "default", fiveTaskID)
	if err != nil || marksAfterInterveningTarget.LastReset != warmup.FormatISO(fiveReset5) {
		t.Fatalf("concurrent save retained intervening weekly LastReset instead of 5h boundary %s: %+v (err=%v)", warmup.FormatISO(fiveReset5), marksAfterInterveningTarget, err)
	}
}

func findWarmupTestFile(t *testing.T, handler *Handler, ctx context.Context, authIndex string) management.AuthFile {
	t.Helper()
	client, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, files := handler.warmupCatalogWithFiles(ctx, client)
	file, ok := files[authIndex]
	if !ok {
		t.Fatalf("missing test file %q", authIndex)
	}
	return file
}

func postWarmupTaskWire(t *testing.T, caller *http.Client, baseURL string, payload map[string]any) warmup.StateView {
	t.Helper()
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := caller.Post(baseURL+"/api/v1/management/quota/warmup/tasks", "application/json", bytes.NewReader(rawPayload))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /warmup/tasks status=%d, want 201", resp.StatusCode)
	}
	return decodeWarmupStateWire(t, resp)
}

func getWarmupSettingsWire(t *testing.T, caller *http.Client, baseURL string) warmup.StateView {
	t.Helper()
	resp, err := caller.Get(baseURL + "/api/v1/management/quota/warmup/settings")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /warmup/settings status=%d, want 200", resp.StatusCode)
	}
	return decodeWarmupStateWire(t, resp)
}

func decodeWarmupStateWire(t *testing.T, resp *http.Response) warmup.StateView {
	t.Helper()
	var wireMap map[string]any
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(buf.Bytes(), &wireMap); err != nil {
		t.Fatalf("invalid warmup settings JSON: %v", err)
	}
	if bytes.Contains(buf.Bytes(), []byte("period_hours")) || bytes.Contains(buf.Bytes(), []byte("periodHours")) {
		t.Fatalf("internal window PeriodHours leaked onto HTTP wire response: %s", buf.String())
	}
	for _, requiredKey := range []string{"tasks", "runs", "next", "timeline"} {
		if _, ok := wireMap[requiredKey]; !ok {
			t.Fatalf("missing required wire key %q in %s", requiredKey, buf.String())
		}
	}
	var state warmup.StateView
	if err := json.Unmarshal(buf.Bytes(), &state); err != nil {
		t.Fatalf("unmarshal warmup StateView wire payload: %v", err)
	}
	return state
}

func TestWarmupRoundOnlyResolvesEnabledTaskAccounts(t *testing.T) {
	t.Parallel()
	var (
		modelReads    atomic.Int64
		downloadReads atomic.Int64
	)
	const totalAccounts = 20
	files := make([]map[string]any, totalAccounts)
	for i := range totalAccounts {
		files[i] = map[string]any{
			"name":       fmt.Sprintf("codex-%02d.json", i),
			"auth_index": fmt.Sprintf("idx-%02d", i),
			"type":       "codex",
			"provider":   "codex",
			"status":     "active",
			"updated_at": "2026-04-01T00:00:00Z",
		}
	}
	server := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/credentials":
			_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
		case "/v8/management/credentials/models":
			modelReads.Add(1)
			_, _ = w.Write([]byte(`{"models":[{"id":"gpt-5.4-mini"}]}`))
		case "/v8/management/credentials/download":
			downloadReads.Add(1)
			_, _ = w.Write([]byte(`{}`))
		case "/v8/management/config/oauth/model-alias":
			w.Header().Set("ETag", `"warmup-etag-1"`)
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer server.Close()

	fixture := newProviderTestFixture(t)
	pointPlaygroundAt(t, fixture.handler, server.URL)
	ctx := context.Background()
	now := time.Date(2026, 4, 2, 10, 0, 0, 0, time.UTC)
	fixture.handler.nowFn = func() time.Time { return now }

	if err := fixture.handler.repo.WriteWarmupTask(ctx, warmupInstanceID, warmup.Task{
		ID:        "task-only-one",
		Name:      "Single Account",
		Enabled:   true,
		Provider:  "codex",
		AuthIndex: "idx-00",
		Account:   "codex-00.json",
		Model:     "gpt-5.4-mini",
		Trigger:   warmup.Trigger{Kind: "daily", Time: "23:59", TimeZone: "UTC"},
		CreatedAt: warmup.FormatISO(now),
		UpdatedAt: warmup.FormatISO(now),
	}, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}

	if err := fixture.handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	if modelReads.Load() != 1 || downloadReads.Load() != 1 {
		t.Fatalf("warmup round scanned unrelated accounts: models=%d downloads=%d, want 1/1", modelReads.Load(), downloadReads.Load())
	}

	// Second round hits the shared watermark cache with zero per-credential calls.
	if err := fixture.handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	if modelReads.Load() != 1 || downloadReads.Load() != 1 {
		t.Fatalf("second warmup round missed watermark cache: models=%d downloads=%d, want 1/1", modelReads.Load(), downloadReads.Load())
	}
}

func TestWarmupSummaryReadsStoredStateWithoutAskingCPA(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &warmupFixture{provider: "claude"}
	handler := newWarmupHandler(t, fixture)
	caller, baseURL := warmupHTTPClient(t, handler)

	readSummary := func(query string) (int, map[string]any) {
		t.Helper()
		resp, err := caller.Get(baseURL + "/api/v1/management/quota/warmup/settings" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body
	}
	cpaRequests := func() int {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		return fixture.cpaRequests
	}

	// No task: the page's poll answers an empty state and never reaches CPA.
	status, empty := readSummary("?include_catalog=false")
	if status != http.StatusOK || cpaRequests() != 0 {
		t.Fatalf("empty summary status=%d cpa requests=%d", status, cpaRequests())
	}
	for _, key := range []string{"tasks", "runs", "timeline"} {
		if list, ok := empty[key].([]any); !ok || len(list) != 0 {
			t.Fatalf("empty summary %s = %#v, want []", key, empty[key])
		}
	}
	if next, ok := empty["next"].(map[string]any); !ok || len(next) != 0 {
		t.Fatalf("empty summary next = %#v, want {}", empty["next"])
	}
	if status, _ := readSummary("?include_catalog=maybe"); status != http.StatusBadRequest {
		t.Fatalf("invalid include_catalog status=%d, want 400", status)
	}

	inputs := []warmup.TaskInput{
		{Enabled: true, Provider: "claude", AuthIndex: "exact-claude", Trigger: warmup.Trigger{Kind: "window", Window: "five_hour"}},
		{Enabled: true, Provider: "claude", AuthIndex: "exact-claude", Trigger: warmup.Trigger{Kind: "daily", Time: "08:00", TimeZone: "UTC"}},
		{Enabled: true, Provider: "claude", AuthIndex: "exact-claude", Trigger: warmup.Trigger{Kind: "every", Hours: 5, Anchor: "2026-10-13T05:00:00Z"}},
		{Enabled: false, Provider: "claude", AuthIndex: "exact-claude", Trigger: warmup.Trigger{Kind: "daily", Time: "09:00", TimeZone: "UTC"}},
	}
	for _, input := range inputs {
		if _, err := handler.saveWarmupTask(ctx, "", input); err != nil {
			t.Fatal(err)
		}
	}
	// An idle window stored in SQLite is what a window trigger's next run is read from.
	client, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	files, err := client.AuthFiles(ctx)
	if err != nil || len(files.Files) != 1 {
		t.Fatalf("auth files = %+v err=%v", files, err)
	}
	if outcome := handler.refreshWarmupQuota(ctx, client, files.Files[0]); outcome != warmupQuotaRefreshed {
		t.Fatalf("quota refresh outcome = %v", outcome)
	}

	full, err := handler.warmupState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	before := cpaRequests()
	summary, err := handler.warmupSummaryState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after := cpaRequests(); after != before {
		t.Fatalf("summary asked CPA %d times", after-before)
	}
	if len(summary.Tasks) != 4 || !reflect.DeepEqual(summary.Next, full.Next) || len(summary.Timeline) != len(full.Timeline) {
		t.Fatalf("summary next=%v timeline=%d, full next=%v timeline=%d", summary.Next, len(summary.Timeline), full.Next, len(full.Timeline))
	}
	var windowNext, dailyNext, everyNext, pausedNext *string
	for _, task := range summary.Tasks {
		switch {
		case !task.Enabled:
			pausedNext = summary.Next[task.ID]
		case task.Trigger.Kind == "window":
			windowNext = summary.Next[task.ID]
		case task.Trigger.Kind == "daily":
			dailyNext = summary.Next[task.ID]
		case task.Trigger.Kind == "every":
			everyNext = summary.Next[task.ID]
		}
	}
	if windowNext == nil || dailyNext == nil || *dailyNext != "2026-10-13T08:00:00.000Z" || everyNext == nil || *everyNext != "2026-10-13T10:00:00.000Z" || pausedNext != nil {
		t.Fatalf("summary next: window=%v daily=%v every=%v paused=%v", windowNext, dailyNext, everyNext, pausedNext)
	}
	if summary.Catalog == nil || summary.Catalog.TimeZone != "UTC" || len(summary.Catalog.Providers) != 1 || len(summary.Catalog.Providers[0].Accounts) != 1 {
		t.Fatalf("summary catalog = %+v", summary.Catalog)
	}
	if account := summary.Catalog.Providers[0].Accounts[0]; account.AuthIndex != "exact-claude" || account.SnapshotAt == "" || len(account.Windows) == 0 {
		t.Fatalf("summary account = %+v", account)
	}

	// Over HTTP the same read stays local.
	before = cpaRequests()
	if status, body := readSummary("?include_catalog=false"); status != http.StatusOK || len(body["tasks"].([]any)) != 4 {
		t.Fatalf("summary over HTTP status=%d body=%v", status, body)
	}
	if after := cpaRequests(); after != before {
		t.Fatalf("summary over HTTP asked CPA %d times", after-before)
	}
}

func TestWarmupMutationsAndRunsPublishStateSync(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	handler := newWarmupHandler(t, &warmupFixture{provider: "claude"})
	// Only the broadcast is under test, so the coordinator never loads CPA's configuration.
	handler.stateCoord = statecoord.New(statecoord.Options[projectedConfigState]{})
	t.Cleanup(func() { _ = handler.stateCoord.Close(context.Background()) })
	events, unsubscribe, err := handler.stateCoord.Broker().Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unsubscribe)

	countWarmupSyncs := func() int {
		t.Helper()
		count := 0
		for {
			select {
			case ev := <-events:
				if ev.Type == statecoord.EventStateSync && slices.Contains(ev.Scopes, warmupStateScope) {
					count++
				}
			case <-time.After(200 * time.Millisecond):
				return count
			}
		}
	}
	_ = countWarmupSyncs()

	state, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
		Enabled: true, Provider: "claude", AuthIndex: "exact-claude",
		Trigger: warmup.Trigger{Kind: "daily", Time: "08:00", TimeZone: "UTC"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := countWarmupSyncs(); got != 1 {
		t.Fatalf("save published %d warmup syncs, want 1", got)
	}
	taskID := state.Tasks[0].ID

	// A run is heard when it starts and again when its outcome is written.
	if _, err := handler.triggerWarmupTask(ctx, taskID); err != nil {
		t.Fatal(err)
	}
	if got := countWarmupSyncs(); got != 2 {
		t.Fatalf("run published %d warmup syncs, want 2", got)
	}
	if _, err := handler.removeWarmupRuns(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := countWarmupSyncs(); got != 1 {
		t.Fatalf("clearing runs published %d warmup syncs, want 1", got)
	}
	if _, err := handler.removeWarmupTask(ctx, taskID); err != nil {
		t.Fatal(err)
	}
	if got := countWarmupSyncs(); got != 1 {
		t.Fatalf("delete published %d warmup syncs, want 1", got)
	}
}

func TestWarmupLatestRunsSurviveGlobalHistoryCap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	handler := newWarmupHandler(t, &warmupFixture{provider: "claude"})

	// One task has an older failure; five noisier tasks push 250 newer runs ahead of it.
	quietTask := warmup.Task{
		ID: "task-quiet", Name: "Quiet", Enabled: true, Provider: "claude",
		AuthIndex: "exact-claude", Account: "claude.json",
		Trigger: warmup.Trigger{Kind: "daily", Time: "08:00", TimeZone: "UTC"},
	}
	if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, quietTask, 1); err != nil {
		t.Fatal(err)
	}
	quietFailure := warmup.Run{
		ID: "run-quiet-fail", TaskID: quietTask.ID, TaskName: quietTask.Name,
		At: "2026-10-01T00:00:00.000Z", Outcome: "failed", Source: "schedule",
		Provider: "claude", AuthIndex: "exact-claude", Account: "claude.json",
		Model: "claude-haiku-4-5", Message: "quota_exhausted",
	}
	if err := handler.repo.WriteWarmupRun(ctx, warmupInstanceID, quietFailure); err != nil {
		t.Fatal(err)
	}

	baseTime := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	for i := range 5 {
		noisyID := fmt.Sprintf("task-noisy-%d", i)
		if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, warmup.Task{
			ID: noisyID, Name: noisyID, Enabled: true, Provider: "claude",
			AuthIndex: "exact-claude", Account: "claude.json",
			Trigger: warmup.Trigger{Kind: "every", Hours: 1, Anchor: "2026-10-10T00:00:00Z"},
		}, int64(i+2)); err != nil {
			t.Fatal(err)
		}
		for j := range 50 {
			at := baseTime.Add(time.Duration(i*50+j) * time.Minute)
			if err := handler.repo.WriteWarmupRun(ctx, warmupInstanceID, warmup.Run{
				ID: fmt.Sprintf("run-%d-%d", i, j), TaskID: noisyID, TaskName: noisyID,
				At: warmup.FormatISO(at), Outcome: "ok", Source: "schedule",
				Provider: "claude", AuthIndex: "exact-claude", Account: "claude.json",
				Model: "claude-haiku-4-5",
			}); err != nil {
				t.Fatal(err)
			}
		}
	}

	summary, err := handler.warmupSummaryState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(summary.Runs) != 200 {
		t.Fatalf("bounded Runs len = %d, want 200", len(summary.Runs))
	}
	for _, run := range summary.Runs {
		if run.TaskID == quietTask.ID {
			t.Fatalf("expected quiet task run to be pushed past global 200-run cap")
		}
	}
	got, ok := summary.LatestRuns[quietTask.ID]
	if !ok || got.ID != quietFailure.ID || got.Outcome != "failed" || got.Message != "quota_exhausted" {
		t.Fatalf("LatestRuns[%s] = %+v (ok=%v), want %+v", quietTask.ID, got, ok, quietFailure)
	}
}

func TestWarmupSummaryResolvesFallbackCredentialsWithoutAskingCPA(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &warmupFixture{provider: "claude"}
	handler := newWarmupHandler(t, fixture)

	// Store a fresh quota snapshot under the current auth_index ("exact-claude") for claude.json.
	client, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	files, err := client.AuthFiles(ctx)
	if err != nil || len(files.Files) != 1 {
		t.Fatalf("auth files = %+v err=%v", files, err)
	}
	liveFile := files.Files[0]
	if outcome := handler.refreshWarmupQuota(ctx, client, liveFile); outcome != warmupQuotaRefreshed {
		t.Fatalf("quota refresh outcome = %v", outcome)
	}

	// Write two window tasks: one with a stale auth_index and one with a blank auth_index,
	// both naming the credential by its file name.
	staleTask := warmup.Task{
		ID: "task-stale", Name: "Stale index", Enabled: true, Provider: "claude",
		AuthIndex: "stale-claude-old", Account: liveFile.Name,
		Trigger: warmup.Trigger{Kind: "window", Window: "five_hour"},
	}
	blankTask := warmup.Task{
		ID: "task-blank", Name: "Blank index", Enabled: true, Provider: "claude",
		AuthIndex: "", Account: liveFile.Name,
		Trigger: warmup.Trigger{Kind: "window", Window: "five_hour"},
	}
	if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, staleTask, 1); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, blankTask, 2); err != nil {
		t.Fatal(err)
	}

	full, err := handler.warmupState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if full.Next[staleTask.ID] == nil || full.Next[blankTask.ID] == nil {
		t.Fatalf("full state next = %+v, want non-nil due times", full.Next)
	}

	cpaRequests := func() int {
		fixture.mu.Lock()
		defer fixture.mu.Unlock()
		return fixture.cpaRequests
	}

	// 1. SQLite archived_credentials fallback: old generation stale-claude-old superseded by exact-claude.
	if err := handler.repo.UpsertArchivedCredentials(ctx, warmupInstanceID, []repository.ArchivedCredential{
		{
			AuthIndex: "stale-claude-old", Kind: "oauth", ProviderKey: "claude", ProviderFamily: "claude",
			FileName: liveFile.Name, UpdatedAtMS: 1000,
		},
		{
			AuthIndex: liveFile.AuthIndex, Kind: "oauth", ProviderKey: "claude", ProviderFamily: "claude",
			FileName: liveFile.Name, UpdatedAtMS: 2000,
		},
	}); err != nil {
		t.Fatal(err)
	}
	before := cpaRequests()
	summary, err := handler.warmupSummaryState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after := cpaRequests(); after != before {
		t.Fatalf("archived fallback summary asked CPA %d times", after-before)
	}
	if !reflect.DeepEqual(summary.Next, full.Next) {
		t.Fatalf("archived fallback next = %+v, want %+v", summary.Next, full.Next)
	}

	// 2. Ready stateCoord cached AuthFiles fallback: resolves without touching CPA.
	coord := statecoord.New(statecoord.Options[projectedConfigState]{
		Load: func(context.Context) (projectedConfigState, error) {
			return projectedConfigState{AuthFiles: []management.AuthFile{liveFile}}, nil
		},
		Clone: cloneProjectedConfigState,
	})
	t.Cleanup(func() { _ = coord.Close(context.Background()) })
	if err := coord.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	handler.stateCoord = coord

	before = cpaRequests()
	summaryCoord, err := handler.warmupSummaryState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after := cpaRequests(); after != before {
		t.Fatalf("stateCoord fallback summary asked CPA %d times", after-before)
	}
	if !reflect.DeepEqual(summaryCoord.Next, full.Next) {
		t.Fatalf("stateCoord fallback next = %+v, want %+v", summaryCoord.Next, full.Next)
	}
}

func TestWarmupSummaryDoesNotJoinMaskedArchivedEmailCollisions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &warmupFixture{provider: "claude"}
	handler := newWarmupHandler(t, fixture)

	// Store a quota snapshot only for alise@example.com.json (idx-alise).
	// alice@example.com.json and alise@example.com.json share the same masked archive filename.
	obsMS := handler.now().UTC().UnixMilli()
	if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
		AuthIndex:    "idx-alise",
		Provider:     "claude",
		Status:       "ok",
		WindowsJSON:  `[{"id":"five_hour","label":"5h","used_percent":0,"resets_at":""}]`,
		ObservedAtMS: obsMS,
	}); err != nil {
		t.Fatal(err)
	}
	// Record colliding masked archive entries in distinct batches so idx-alise is strictly newer.
	if err := handler.repo.UpsertArchivedCredentials(ctx, warmupInstanceID, []repository.ArchivedCredential{{
		AuthIndex: "idx-alice-stale", Kind: "oauth", ProviderKey: "claude", ProviderFamily: "claude",
		FileName: "alice@example.com.json", UpdatedAtMS: 1000,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.UpsertArchivedCredentials(ctx, warmupInstanceID, []repository.ArchivedCredential{{
		AuthIndex: "idx-alise", Kind: "oauth", ProviderKey: "claude", ProviderFamily: "claude",
		FileName: "alise@example.com.json", UpdatedAtMS: 2000,
	}}); err != nil {
		t.Fatal(err)
	}

	aliceStale := warmup.Task{
		ID: "task-alice-stale", Name: "Alice stale", Enabled: true, Provider: "claude",
		AuthIndex: "idx-alice-stale", Account: "alice@example.com.json",
		Trigger: warmup.Trigger{Kind: "window", Window: "five_hour"},
	}
	aliceBlank := warmup.Task{
		ID: "task-alice-blank", Name: "Alice blank", Enabled: true, Provider: "claude",
		AuthIndex: "", Account: "alice@example.com.json",
		Trigger: warmup.Trigger{Kind: "window", Window: "five_hour"},
	}
	if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, aliceStale, 1); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.WriteWarmupTask(ctx, warmupInstanceID, aliceBlank, 2); err != nil {
		t.Fatal(err)
	}

	// Without unmasked stored identity (discovered_resources or ready stateCoord), colliding
	// masked archive entries must never attach idx-alise's snapshot to alice@example.com.json.
	summary, err := handler.warmupSummaryState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Next[aliceStale.ID] != nil || summary.Next[aliceBlank.ID] != nil {
		t.Fatalf("masked archive collision leaked alise snapshot onto alice tasks: next=%+v", summary.Next)
	}

	// Once an unmasked discovered_resources entry exists for alice's current credential, it resolves cleanly.
	if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
		AuthIndex:    "idx-alice-new",
		Provider:     "claude",
		Status:       "ok",
		WindowsJSON:  `[{"id":"five_hour","label":"5h","used_percent":0,"resets_at":""}]`,
		ObservedAtMS: obsMS,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.repo.UpsertDiscoveredResources(ctx, warmupInstanceID, []domain.DiscoveredResource{
		{
			ResourceKey: "auth-file:alice", CPAResourceType: "auth-file", CPAAuthIndex: "idx-alice-new",
			CPAResourceName: "alice@example.com.json", CPADriver: "claude", ProtocolDriver: "claude",
			Status: domain.ResourceStatusUnclaimed,
		},
		{
			ResourceKey: "auth-file:alise", CPAResourceType: "auth-file", CPAAuthIndex: "idx-alise",
			CPAResourceName: "alise@example.com.json", CPADriver: "claude", ProtocolDriver: "claude",
			Status: domain.ResourceStatusUnclaimed,
		},
	}, handler.now().UTC(), false); err != nil {
		t.Fatal(err)
	}

	resolved, err := handler.warmupSummaryState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Next[aliceStale.ID] == nil || resolved.Next[aliceBlank.ID] == nil {
		t.Fatalf("expected unmasked discovered_resources fallback to resolve alice tasks, got next=%+v", resolved.Next)
	}
}

func TestWarmupScheduledDispatchRefreshesExternallyEnabledCredential(t *testing.T) {
	t.Parallel()
	fixture := &warmupFixture{provider: "codex", isDisabled: true}
	handler := newWarmupHandler(t, fixture)
	// Activate a coordinator so handler.readCacheTTL enables the 1.5s authFiles cache.
	handler.stateCoord = statecoord.New(statecoord.Options[projectedConfigState]{
		Load:  func(context.Context) (projectedConfigState, error) { return projectedConfigState{}, nil },
		Clone: cloneProjectedConfigState,
	})
	t.Cleanup(func() { _ = handler.stateCoord.Close(context.Background()) })

	ctx := context.Background()
	now := time.Date(2026, 10, 13, 6, 0, 0, 0, time.UTC)
	handler.nowFn = func() time.Time { return now }

	state, err := handler.saveWarmupTask(ctx, "", warmup.TaskInput{
		Enabled:   true,
		Provider:  "codex",
		AuthIndex: "exact-codex",
		Trigger:   warmup.Trigger{Kind: "daily", Time: "08:00", TimeZone: "UTC"},
	})
	if err != nil {
		t.Fatal(err)
	}
	taskID := state.Tasks[0].ID

	// Advance to due time and prime the 1.5s authFiles read cache while CPA still
	// reports the credential disabled.
	now = time.Date(2026, 10, 13, 8, 1, 0, 0, time.UTC)
	client, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, cachedFiles := handler.warmupCatalogWithFiles(ctx, client)
	if !cachedFiles["exact-codex"].Disabled {
		t.Fatalf("expected warm catalog snapshot to record exact-codex disabled")
	}

	// First: if the pre-dispatch fresh read fails while the disabled snapshot is
	// warm, the scheduled run must refuse pre-dispatch and release its LastDue
	// reservation instead of recording credential_disabled and burning the slot.
	fixture.mu.Lock()
	fixture.failCredReads = true
	fixture.mu.Unlock()
	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	if runs, err := handler.repo.ListWarmupRuns(ctx, warmupInstanceID); err != nil || len(runs) != 0 {
		t.Fatalf("failed fresh read burned scheduled warmup slot: runs=%+v err=%v", runs, err)
	}

	// Second: once CPA recovers and reports the credential enabled while the 1.5s
	// read cache still holds the disabled snapshot, the next round dispatches cleanly.
	fixture.mu.Lock()
	fixture.failCredReads = false
	fixture.isDisabled = false
	fixture.mu.Unlock()

	if err := handler.runCredentialWarmupRound(ctx); err != nil {
		t.Fatal(err)
	}
	runs, err := handler.repo.ListWarmupRuns(ctx, warmupInstanceID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("expected 1 scheduled warmup run, got %+v (err=%v)", runs, err)
	}
	if runs[0].TaskID != taskID || runs[0].Outcome != "ok" {
		t.Fatalf("scheduled slot consumed with stale disabled snapshot: %+v", runs[0])
	}
	fixture.mu.Lock()
	sends := fixture.sends
	fixture.mu.Unlock()
	if sends != 1 {
		t.Fatalf("expected 1 live warmup send after external CPA enable, got %d", sends)
	}
}
