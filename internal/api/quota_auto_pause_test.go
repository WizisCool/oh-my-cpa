package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/auth"
	"github.com/oh-my-cpa/oh-my-cpa/internal/config"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

type autoPauseFixture struct {
	mu                        sync.Mutex
	files                     []map[string]any
	authFilesErrCode          int
	statusPatchErrCode        int
	statusPatchErrBody        string
	statusPatchApplyBeforeErr bool
	statusPatchAttempts       int
	onAuthFilesRead           func()
	onStoredConfigRead        func()
	onStatusPatch             func(bool)
	statusPatches             []struct {
		name      string
		authIndex string
		disabled  bool
	}
	usageReads       map[string]int
	usageUsed        map[string]int
	usageErrCode     map[string]int
	weeklyUsed       map[string]int
	resetAtSec       map[string]int64
	weeklyResetAtSec map[string]int64
	onUsageRead      func()
}

func newAutoPauseTestEnv(t *testing.T, fixture *autoPauseFixture, isDemo bool) (*Handler, *httptest.Server, *http.Client) {
	t.Helper()
	const managementKey = "management-secret"
	fixture.mu.Lock()
	if fixture.usageReads == nil {
		fixture.usageReads = map[string]int{}
	}
	if fixture.usageUsed == nil {
		fixture.usageUsed = map[string]int{}
	}
	if fixture.usageErrCode == nil {
		fixture.usageErrCode = map[string]int{}
	}
	if fixture.weeklyUsed == nil {
		fixture.weeklyUsed = map[string]int{}
	}
	if fixture.resetAtSec == nil {
		fixture.resetAtSec = map[string]int64{}
	}
	if fixture.weeklyResetAtSec == nil {
		fixture.weeklyResetAtSec = map[string]int64{}
	}
	fixture.mu.Unlock()

	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/config/config-version":
			_, _ = writer.Write([]byte(`8`))
		case "/v8/management/config.yaml":
			writer.Header().Set("Content-Type", "application/yaml")
			if request.URL.Query().Get("raw") == "true" || request.URL.Query().Get("raw") == "1" {
				if fixture.onStoredConfigRead != nil {
					fixture.onStoredConfigRead()
				}
				const rawYAML = "config-version: 8\n"
				writer.Header().Set("ETag", rawConfigYAMLTag(rawYAML))
				_, _ = writer.Write([]byte(rawYAML))
				return
			}
			_, _ = writer.Write([]byte("observability:\n  logs:\n    debug: false\n"))
		case "/v8/management/config":
			_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}},"oauth":{"providers":{"google-ultra":{"client-version":"opencode/2.5.1"}}}}`))
		case "/v8/management/credentials":
			fixture.mu.Lock()
			onRead := fixture.onAuthFilesRead
			fixture.mu.Unlock()
			if onRead != nil {
				onRead()
			}
			fixture.mu.Lock()
			errCode := fixture.authFilesErrCode
			filesCopy := append([]map[string]any(nil), fixture.files...)
			fixture.mu.Unlock()
			if errCode != 0 {
				writer.WriteHeader(errCode)
				_, _ = writer.Write([]byte(`{"error":"temporary outage"}`))
				return
			}
			_ = json.NewEncoder(writer).Encode(map[string]any{"files": filesCopy})
		case "/v8/management/credentials/status":
			var req struct {
				Name      string `json:"name"`
				AuthIndex string `json:"auth_index"`
				Disabled  bool   `json:"disabled"`
			}
			if err := json.NewDecoder(request.Body).Decode(&req); err != nil {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			fixture.mu.Lock()
			fixture.statusPatchAttempts++
			onPatch := fixture.onStatusPatch
			patchErrCode := fixture.statusPatchErrCode
			patchErrBody := fixture.statusPatchErrBody
			applyBeforeErr := fixture.statusPatchApplyBeforeErr
			if applyBeforeErr {
				for i := range fixture.files {
					if fixture.files[i]["name"] == req.Name && (req.AuthIndex == "" || fixture.files[i]["auth_index"] == req.AuthIndex) {
						fixture.files[i]["disabled"] = req.Disabled
					}
				}
			}
			fixture.mu.Unlock()
			if onPatch != nil {
				onPatch(req.Disabled)
			}
			if patchErrCode != 0 {
				writer.WriteHeader(patchErrCode)
				if patchErrBody == "" {
					patchErrBody = `{"error":"status patch refused"}`
				}
				_, _ = writer.Write([]byte(patchErrBody))
				return
			}
			fixture.mu.Lock()
			fixture.statusPatches = append(fixture.statusPatches, struct {
				name      string
				authIndex string
				disabled  bool
			}{req.Name, req.AuthIndex, req.Disabled})
			for i := range fixture.files {
				if fixture.files[i]["name"] == req.Name && (req.AuthIndex == "" || fixture.files[i]["auth_index"] == req.AuthIndex) {
					fixture.files[i]["disabled"] = req.Disabled
				}
			}
			fixture.mu.Unlock()
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case "/v8/management/routing/cooldown/reset":
			_, _ = writer.Write([]byte(`{}`))
		case "/v8/management/requests/api-call":
			var payload struct {
				AuthIndex string `json:"auth_index"`
				URL       string `json:"url"`
			}
			_ = json.NewDecoder(request.Body).Decode(&payload)
			if strings.HasSuffix(payload.URL, "/rate-limit-reset-credits/consume") {
				_, _ = writer.Write([]byte(`{"status_code": 200, "body": {"code": "reset"}}`))
				return
			}
			if strings.Contains(payload.URL, "rate-limit-reset-credits") {
				nowSec := time.Now().Unix()
				_, _ = fmt.Fprintf(writer, `{"status_code": 200, "body": {"available_count": 1, "credits": [{"id": "cred-1", "status": "available", "reset_type": "codex_rate_limits", "granted_at": "%d", "expires_at": "%d"}]}}`, nowSec-60, nowSec+3600)
				return
			}
			if strings.Contains(payload.URL, "backend-api/wham/usage") {
				fixture.mu.Lock()
				fixture.usageReads[payload.AuthIndex]++
				used := fixture.usageUsed[payload.AuthIndex]
				weeklyUsed := fixture.weeklyUsed[payload.AuthIndex]
				errCode := fixture.usageErrCode[payload.AuthIndex]
				resetSec := fixture.resetAtSec[payload.AuthIndex]
				weeklyResetSec := fixture.weeklyResetAtSec[payload.AuthIndex]
				onUsageRead := fixture.onUsageRead
				fixture.mu.Unlock()
				if onUsageRead != nil {
					onUsageRead()
				}
				if errCode != 0 {
					_, _ = fmt.Fprintf(writer, `{"status_code": %d, "body": {"error":"upstream error"}}`, errCode)
					return
				}
				if resetSec <= 0 {
					resetSec = time.Now().Add(2 * time.Hour).Unix()
				}
				secondaryJSON := ""
				if weeklyResetSec > 0 || weeklyUsed > 0 {
					if weeklyResetSec <= 0 {
						weeklyResetSec = time.Now().Add(72 * time.Hour).Unix()
					}
					secondaryJSON = fmt.Sprintf(`,"secondary_window":{"used_percent":%d,"limit_window_seconds":604800,"reset_at":%d}`, weeklyUsed, weeklyResetSec)
				}
				_, _ = fmt.Fprintf(writer, `{"status_code": 200, "body": {
					"plan_type": "pro",
					"rate_limit": {"primary_window": {"used_percent": %d, "limit_window_seconds": 18000, "reset_at": %d}%s}
				}}`, used, resetSec, secondaryJSON)
				return
			}
			if strings.Contains(payload.URL, "oauth/usage") {
				fixture.mu.Lock()
				fixture.usageReads[payload.AuthIndex]++
				used := fixture.usageUsed[payload.AuthIndex]
				resetSec := fixture.resetAtSec[payload.AuthIndex]
				fixture.mu.Unlock()
				resetsAt := time.Unix(resetSec, 0).UTC().Format(time.RFC3339)
				if resetSec <= 0 {
					resetsAt = time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339)
				}
				_, _ = fmt.Fprintf(writer, `{"status_code": 200, "body": {
					"five_hour": {"utilization": %d, "resets_at": %q}
				}}`, used, resetsAt)
				return
			}
			if payload.URL == quota.GoogleUltraUsageURL {
				fixture.mu.Lock()
				fixture.usageReads[payload.AuthIndex]++
				used := fixture.usageUsed[payload.AuthIndex]
				errCode := fixture.usageErrCode[payload.AuthIndex]
				resetSec := fixture.resetAtSec[payload.AuthIndex]
				fixture.mu.Unlock()
				if errCode != 0 {
					_, _ = fmt.Fprintf(writer, `{"status_code": %d, "body": {"error":"upstream error"}}`, errCode)
					return
				}
				resetAt := time.Unix(resetSec, 0).UTC()
				if resetSec <= 0 {
					resetAt = time.Now().Add(16 * 24 * time.Hour).UTC()
				}
				remaining := max(0, 100-used)
				_, _ = fmt.Fprintf(writer, `{"status_code": 200, "body": {"remainingPercentage": %d, "resetTime": %q}}`, remaining, resetAt.Format(time.RFC3339))
				return
			}
			_, _ = writer.Write([]byte(`{"status_code": 404, "body": {}}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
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
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID: "default", Name: "Default", BaseURL: cpaServer.URL,
		UsageAddr:               strings.TrimPrefix(cpaServer.URL, "http://"),
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	authManager, err := auth.New(managementKey, "", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(config.Config{
		IsDemoMode: isDemo,
		CPA:        config.CPAConfig{BaseURL: cpaServer.URL, ManagementKey: managementKey},
	}, repo, cipher, nil, authManager)
	t.Cleanup(handler.CloseAutoPause)
	appServer := httptest.NewServer(handler.Router())
	t.Cleanup(appServer.Close)
	client := signedInClient(t, appServer.URL+"/api/auth/login", managementKey)
	return handler, appServer, client
}

func TestQuotaAutoPausePreferenceValidation(t *testing.T) {
	t.Parallel()
	fixture := &autoPauseFixture{}
	handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)

	put := func(body string) (int, string) {
		req, err := http.NewRequest(http.MethodPut, appServer.URL+"/api/v1/preferences/"+repository.PreferenceQuotaAutoPause, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var errResp struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&errResp)
		return resp.StatusCode, errResp.Error
	}

	for _, bad := range []string{
		`null`,
		`{"five_hour_max_used_percent":0}`,
		`{"weekly_max_used_percent":101}`,
		`{"monthly_max_used_percent":0}`,
		`{"monthly_max_used_percent":101}`,
		`{"five_hour_max_used_percent":90,"extra":1}`,
		`{"overrides":{"a1":{"mode":"bad"}}}`,
		`{"overrides":{"a1":{"mode":"custom","monthly_max_used_percent":101}}}`,
	} {
		status, msg := put(bad)
		if status != http.StatusBadRequest || msg != "invalid_quota_auto_pause" {
			t.Fatalf("%s: status=%d err=%q, want 400 invalid_quota_auto_pause", bad, status, msg)
		}
	}

	valid := `{"five_hour_max_used_percent":90,"weekly_max_used_percent":95,"monthly_max_used_percent":null,"overrides":{"c1":{"mode":"custom","five_hour_max_used_percent":80,"weekly_max_used_percent":null,"monthly_max_used_percent":99},"c2":{"mode":"off"}}}`
	status, msg := put(valid)
	if status != http.StatusOK {
		t.Fatalf("valid put failed: status=%d err=%q", status, msg)
	}
	stored, isStored, err := handler.repo.GetPreference(context.Background(), repository.PreferenceQuotaAutoPause)
	if err != nil || !isStored || !strings.Contains(stored, `"five_hour_max_used_percent":90`) || !strings.Contains(stored, `"monthly_max_used_percent":99`) {
		t.Fatalf("stored=%q isStored=%v err=%v", stored, isStored, err)
	}
}

func TestQuotaAutoPauseHeadersLifecycleSuppressionAndAutoResume(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	nowMu := sync.Mutex{}
	currentNow := now

	fixture := &autoPauseFixture{
		files: []map[string]any{
			{
				"id": "f-codex", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex",
				"id_token": map[string]any{"chatgpt_account_id": "acct-codex-1"},
			},
			{
				"id": "f-claude", "name": "claude-1.json", "auth_index": "claude-1", "type": "claude", "provider": "claude",
			},
			{
				"id": "f-manual-off", "name": "codex-manual.json", "auth_index": "codex-manual", "type": "codex", "provider": "codex",
				"disabled": true,
			},
		},
		usageUsed: map[string]int{"codex-1": 5},
	}
	handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)
	handler.nowFn = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentNow
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		currentNow = currentNow.Add(d)
		nowMu.Unlock()
	}

	// Disable scheduled refresh so we isolate auto-pause & auto-resume behavior.
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":true}`); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90,"weekly_max_used_percent":95}`); err != nil {
		t.Fatal(err)
	}

	// 1. Model-scoped Codex sub-limit (Spark) must NOT pause codex-1.
	sparkRaw := fmt.Sprintf(`{"request_id":"r-spark","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-active-limit":"codex_bengalfox","x-codex-primary-used-percent":"100","x-codex-primary-window-minutes":"300","x-codex-primary-reset-after-seconds":"1800"}}`, currentNow.Format(time.RFC3339))
	evSpark, err := usage.DecodeEvent(sparkRaw, "default", currentNow)
	if err != nil {
		t.Fatal(err)
	}
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"codex-1": {signal: evSpark.QuotaSignal, timestampMS: evSpark.TimestampMS},
	})
	if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec != nil {
		t.Fatalf("Spark sub-limit should not auto-pause, got %+v", rec)
	}

	// 2. Real Codex 5h header at 92% (>= 90%) pauses codex-1 immediately and surfaces in GET /api/v1/management/quota.
	codexResetAt := currentNow.Add(2 * time.Hour)
	codexRaw := fmt.Sprintf(`{"request_id":"r-codex","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-active-limit":"codex","x-codex-primary-used-percent":"92","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
		currentNow.Format(time.RFC3339), codexResetAt.Unix())
	evCodex, err := usage.DecodeEvent(codexRaw, "default", currentNow)
	if err != nil {
		t.Fatal(err)
	}
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"codex-1": {signal: evCodex.QuotaSignal, timestampMS: evCodex.TimestampMS},
	})

	pauseRec, err := handler.repo.GetQuotaAutoPause(ctx, "codex-1")
	if err != nil || pauseRec == nil || !pauseRec.IsActivePause() || pauseRec.RecoverAtMS != codexResetAt.UnixMilli()+60_000 {
		t.Fatalf("pauseRec = %+v err=%v", pauseRec, err)
	}

	// Verify GET /api/v1/management/quota reports AutoPause on codex-1 only.
	resp, err := client.Get(appServer.URL + "/api/v1/management/quota")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var overview struct {
		Quotas []QuotaItemDTO `json:"quotas"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&overview); err != nil {
		t.Fatal(err)
	}
	foundAutoPause := false
	for _, item := range overview.Quotas {
		if item.AuthIndex == "codex-1" {
			if !item.Disabled || item.AutoPause == nil || !item.AutoPause.IsActive || item.AutoPause.ThresholdPercent != 90 {
				t.Fatalf("codex-1 quota DTO = %+v", item)
			}
			// The console hides the per-credential editor on capabilities without auto-pause,
			// so this flag has to survive the projection for a credential that was paused.
			if !item.Capabilities.AutoPauseSupported {
				t.Fatalf("codex-1 capabilities = %+v, want auto_pause_supported", item.Capabilities)
			}
			foundAutoPause = true
		}
		if item.AuthIndex == "codex-manual" && item.AutoPause != nil {
			t.Fatalf("manually disabled credential should not report AutoPause: %+v", item.AutoPause)
		}
	}
	if !foundAutoPause {
		t.Fatal("codex-1 missing from quota overview")
	}

	// 3. Manual early resume via PATCH /api/v1/management/auth-files/status sets suppression for the cycle.
	patchReq, _ := http.NewRequest(http.MethodPatch, appServer.URL+"/api/v1/management/auth-files/status", strings.NewReader(`{"name":"codex-1.json","auth_index":"codex-1","disabled":false}`))
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := client.Do(patchReq)
	if err != nil {
		t.Fatal(err)
	}
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("manual resume status=%d", patchResp.StatusCode)
	}
	pauseRec, _ = handler.repo.GetQuotaAutoPause(ctx, "codex-1")
	if pauseRec == nil || pauseRec.IsActivePause() || pauseRec.SuppressedUntilMS == nil || *pauseRec.SuppressedUntilMS != codexResetAt.UnixMilli() {
		t.Fatalf("expected suppressed pause record after manual resume, got %+v", pauseRec)
	}

	// Another header in the same reset cycle (with +3s jitter) must stay suppressed!
	jitterRaw := fmt.Sprintf(`{"request_id":"r-codex-2","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"96","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
		currentNow.Format(time.RFC3339), codexResetAt.Add(3*time.Second).Unix())
	evJitter, _ := usage.DecodeEvent(jitterRaw, "default", currentNow)
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"codex-1": {signal: evJitter.QuotaSignal, timestampMS: evJitter.TimestampMS},
	})
	pauseRec, _ = handler.repo.GetQuotaAutoPause(ctx, "codex-1")
	if pauseRec == nil || pauseRec.IsActivePause() {
		t.Fatalf("expected re-pause to stay suppressed in same cycle, got %+v", pauseRec)
	}

	// 4. Next reset window (> suppressed_until_ms + 60s) re-arms auto-pause!
	nextResetAt := codexResetAt.Add(5 * time.Hour)
	nextCycleRaw := fmt.Sprintf(`{"request_id":"r-codex-3","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"93","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
		currentNow.Format(time.RFC3339), nextResetAt.Unix())
	evNext, _ := usage.DecodeEvent(nextCycleRaw, "default", currentNow)
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"codex-1": {signal: evNext.QuotaSignal, timestampMS: evNext.TimestampMS},
	})
	pauseRec, _ = handler.repo.GetQuotaAutoPause(ctx, "codex-1")
	if pauseRec == nil || !pauseRec.IsActivePause() || pauseRec.ResetAtMS != nextResetAt.UnixMilli() {
		t.Fatalf("expected new cycle to re-arm auto-pause, got %+v", pauseRec)
	}

	// 5. Before recover_at_ms, runQuotaAutoRefreshRound keeps codex-1 paused; after reset + 60s grace, it auto-resumes codex-1
	// and NEVER enables codex-manual.
	advance(time.Until(nextResetAt.Add(30*time.Second)) + nextResetAt.Sub(currentNow)) // set to nextResetAt + 30s
	nowMu.Lock()
	currentNow = nextResetAt.Add(30 * time.Second)
	nowMu.Unlock()
	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.AutoResumed != 0 {
		t.Fatalf("expected 0 resumed inside grace window, got %+v err=%v", round, err)
	}

	nowMu.Lock()
	currentNow = nextResetAt.Add(65 * time.Second)
	nowMu.Unlock()
	fixture.mu.Lock()
	fixture.resetAtSec["codex-1"] = nextResetAt.Add(5 * time.Hour).Unix()
	fixture.usageUsed["codex-1"] = 0
	fixture.mu.Unlock()

	round, err = handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.AutoResumed != 1 {
		t.Fatalf("expected 1 auto-resumed after grace, got %+v err=%v", round, err)
	}
	if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec != nil {
		t.Fatalf("expected pause row deleted after auto-resume, got %+v", rec)
	}
	fixture.mu.Lock()
	codexDisabled := fixture.files[0]["disabled"]
	manualDisabled := fixture.files[2]["disabled"]
	fixture.mu.Unlock()
	if codexDisabled != false {
		t.Fatalf("codex-1 should be re-enabled, disabled=%v", codexDisabled)
	}
	if manualDisabled != true {
		t.Fatalf("codex-manual must remain disabled, disabled=%v", manualDisabled)
	}

	// 6. Claude unified headers (0.94 >= 90%) also trigger auto-pause.
	claudeResetAt := currentNow.Add(3 * time.Hour)
	claudeRaw := fmt.Sprintf(`{"request_id":"r-claude","auth_index":"claude-1","provider":"claude","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"0.94","anthropic-ratelimit-unified-5h-reset":"%d"}}`,
		currentNow.Format(time.RFC3339), claudeResetAt.Unix())
	evClaude, _ := usage.DecodeEvent(claudeRaw, "default", currentNow)
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"claude-1": {signal: evClaude.QuotaSignal, timestampMS: evClaude.TimestampMS},
	})
	if claudePause, _ := handler.repo.GetQuotaAutoPause(ctx, "claude-1"); claudePause == nil || !claudePause.IsActivePause() {
		t.Fatalf("expected claude-1 auto-paused, got %+v", claudePause)
	}
}

func TestQuotaAutoPauseDirtyOnTrafficAndIdentityGuardAndCreditRedeem(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 10, 23, 14, 0, 0, 0, time.UTC)
	nowMu := sync.Mutex{}
	currentNow := now

	futureReset := now.Add(3 * time.Hour)
	fixture := &autoPauseFixture{
		files: []map[string]any{
			{
				"id": "f-codex-ws", "name": "codex-ws.json", "auth_index": "codex-ws", "type": "codex", "provider": "codex",
				"id_token": map[string]any{"chatgpt_account_id": "acct-ws"},
			},
			{
				"id": "f-replaced", "name": "codex-other.json", "auth_index": "codex-replaced", "type": "codex", "provider": "codex",
				"disabled": true,
				"id_token": map[string]any{"chatgpt_account_id": "acct-new"},
			},
		},
		usageUsed:  map[string]int{"codex-ws": 80},
		resetAtSec: map[string]int64{"codex-ws": futureReset.Unix()},
	}
	handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)
	handler.nowFn = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentNow
	}

	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`); err != nil {
		t.Fatal(err)
	}

	// Seed stale pause record with mismatched identity on codex-replaced -> auto-resume must delete stale row & never touch CPA.
	pausedAt := now.Add(-time.Hour).UnixMilli()
	if err := handler.repo.SaveQuotaAutoPause(ctx, repository.QuotaAutoPauseRecord{
		AuthIndex:        "codex-replaced",
		FileName:         "codex-replaced.json",
		Provider:         "codex",
		AccountID:        "acct-old",
		ReasonWindow:     "five_hour",
		UsedPercent:      95,
		ThresholdPercent: 90,
		PausedAtMS:       &pausedAt,
		ResetAtMS:        now.Add(-2 * time.Minute).UnixMilli(),
		RecoverAtMS:      now.Add(-time.Minute).UnixMilli(),
		UpdatedAtMS:      pausedAt,
	}); err != nil {
		t.Fatal(err)
	}

	// Seed prior snapshot 5m ago at 80% (within 15% of 90% threshold) for codex-ws.
	if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
		AuthIndex:    "codex-ws",
		Provider:     "codex",
		Status:       "healthy",
		WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","kind":"five_hour","scope":"standard","used_percent":80,"reset_at_ms":%d}]`, futureReset.UnixMilli()),
		ObservedAtMS: now.Add(-5 * time.Minute).UnixMilli(),
	}); err != nil {
		t.Fatal(err)
	}

	// Idle credential incurs 0 quota polls.
	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.Due != 0 || fixture.usageReads["codex-ws"] != 0 {
		t.Fatalf("idle round = %+v reads=%d err=%v", round, fixture.usageReads["codex-ws"], err)
	}
	// Identity guard should have deleted codex-replaced without touching CPA!
	if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-replaced"); rec != nil {
		t.Fatalf("expected mismatched pause deleted, got %+v", rec)
	}
	fixture.mu.Lock()
	replacedDisabled := fixture.files[1]["disabled"]
	fixture.mu.Unlock()
	if replacedDisabled != true {
		t.Fatalf("replaced credential must not be enabled on identity mismatch")
	}

	// Headerless traffic marks codex-ws dirty; next 1m tick refreshes it once and auto-pauses when upstream hits 92%.
	fixture.mu.Lock()
	fixture.usageUsed["codex-ws"] = 92
	fixture.mu.Unlock()
	handler.HandleIngestedUsageEvents([]usage.Event{{
		AuthIndex:   "codex-ws",
		Provider:    "codex",
		TimestampMS: now.Add(-10 * time.Second).UnixMilli(),
	}})
	round, err = handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.Refreshed != 1 || round.AutoPaused != 1 {
		t.Fatalf("dirty round = %+v err=%v", round, err)
	}
	if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-ws"); rec == nil || !rec.IsActivePause() {
		t.Fatalf("expected codex-ws auto-paused by Dirty-on-Traffic, got %+v", rec)
	}

	// Credit redemption releases auto-pause immediately and re-enables codex-ws on CPA.
	fixture.mu.Lock()
	fixture.usageUsed["codex-ws"] = 0
	fixture.mu.Unlock()
	redeemReq, _ := http.NewRequest(http.MethodPost, appServer.URL+"/api/v1/management/quota/redeem-credit", strings.NewReader(`{"auth_index":"codex-ws"}`))
	redeemReq.Header.Set("Content-Type", "application/json")
	redeemResp, err := client.Do(redeemReq)
	if err != nil {
		t.Fatal(err)
	}
	redeemResp.Body.Close()
	if redeemResp.StatusCode != http.StatusOK {
		t.Fatalf("redeem status=%d", redeemResp.StatusCode)
	}
	if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-ws"); rec != nil {
		t.Fatalf("expected auto-pause cleared after credit redemption, got %+v", rec)
	}
	fixture.mu.Lock()
	wsDisabled := fixture.files[0]["disabled"]
	fixture.mu.Unlock()
	if wsDisabled != false {
		t.Fatalf("expected codex-ws enabled after credit redemption, disabled=%v", wsDisabled)
	}
}

func TestQuotaAutoPauseDemoModeAndFailClosedAudit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Now().UTC()
	futureReset := now.Add(time.Hour)

	// Demo mode must never trigger CPA mutations.
	demoFixture := &autoPauseFixture{
		files: []map[string]any{
			{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
		},
	}
	demoHandler, _, _ := newAutoPauseTestEnv(t, demoFixture, true)
	_ = demoHandler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":50}`)
	raw := fmt.Sprintf(`{"request_id":"r-demo","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"99","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
		now.Format(time.RFC3339), futureReset.Unix())
	ev, _ := usage.DecodeEvent(raw, "default", now)
	demoHandler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS}})
	demoFixture.mu.Lock()
	demoPatches := len(demoFixture.statusPatches)
	demoFixture.mu.Unlock()
	if demoPatches != 0 {
		t.Fatalf("demo mode performed %d CPA status patches, want 0", demoPatches)
	}

	// Fail-closed audit: if audit_events cannot be written, CPA status must not be mutated.
	fixture := &autoPauseFixture{
		files: []map[string]any{
			{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
		},
	}
	handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
	_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":80}`)
	if _, err := handler.repo.SQL().ExecContext(ctx, `DROP TABLE audit_events`); err != nil {
		t.Fatal(err)
	}
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS}})
	fixture.mu.Lock()
	patches := len(fixture.statusPatches)
	fixture.mu.Unlock()
	if patches != 0 {
		t.Fatalf("expected 0 CPA patches when audit fails closed, got %d", patches)
	}

	// Persist-before-CPA-write: if quota_auto_pauses write fails, CPA status must never be mutated.
	compFixture := &autoPauseFixture{
		files: []map[string]any{
			{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
		},
	}
	compHandler, _, _ := newAutoPauseTestEnv(t, compFixture, false)
	_ = compHandler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":80}`)
	if _, err := compHandler.repo.SQL().ExecContext(ctx, `CREATE TRIGGER fail_pause_insert BEFORE INSERT ON quota_auto_pauses BEGIN SELECT RAISE(ABORT, 'disk full'); END;`); err != nil {
		t.Fatal(err)
	}
	compHandler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS}})
	compFixture.mu.Lock()
	compPatches := append([]struct {
		name      string
		authIndex string
		disabled  bool
	}(nil), compFixture.statusPatches...)
	finalDisabled := compFixture.files[0]["disabled"]
	compFixture.mu.Unlock()
	if len(compPatches) != 0 || finalDisabled == true {
		t.Fatalf("expected 0 CPA patches when pause persistence fails, got patches=%+v disabled=%v", compPatches, finalDisabled)
	}

	// 429 error-event fallback triggers immediate refresh and auto-pause.
	errFixture := &autoPauseFixture{
		files: []map[string]any{
			{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
		},
		usageUsed:  map[string]int{"codex-1": 94},
		resetAtSec: map[string]int64{"codex-1": futureReset.Unix()},
	}
	errHandler, _, _ := newAutoPauseTestEnv(t, errFixture, false)
	_ = errHandler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`)
	errHandler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"codex-1": {timestampMS: now.UnixMilli(), is429: true},
	})
	if rec, _ := errHandler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec == nil || !rec.IsActivePause() {
		t.Fatalf("expected 429 fallback to refresh and auto-pause, got %+v", rec)
	}
}

func TestQuotaAutoPauseReviewHardeningScenarios(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 10, 23, 15, 0, 0, 0, time.UTC)
	futureReset := now.Add(2 * time.Hour)

	t.Run("definitive CPA disable rejection rolls back pause row and omits raw CPA body from logs", func(t *testing.T) {
		var logBuf bytes.Buffer
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
			},
			statusPatchErrCode: http.StatusInternalServerError,
			statusPatchErrBody: `{"error":"secret-token-leak-123"}`,
		}
		handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
		handler.nowFn = func() time.Time { return now }
		handler.logger = slog.New(slog.NewTextHandler(&logBuf, nil))
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":80}`)

		raw := fmt.Sprintf(`{"request_id":"r-rej","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"92","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			now.Format(time.RFC3339), futureReset.Unix())
		ev, _ := usage.DecodeEvent(raw, "default", now)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS},
		})
		fixture.mu.Lock()
		attempts := fixture.statusPatchAttempts
		fixture.mu.Unlock()
		if attempts != 1 {
			t.Fatalf("expected 1 CPA status PATCH attempt, got %d", attempts)
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec != nil {
			t.Fatalf("expected rejected CPA disable to roll back pause row, got %+v", rec)
		}
		if strings.Contains(logBuf.String(), "secret-token-leak-123") {
			t.Fatalf("raw CPA response body leaked into logs: %s", logBuf.String())
		}

		// If CPA applied disabled=true before returning HTTP 500, live check keeps ownership for timed recovery.
		ambFixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-2", "name": "codex-2.json", "auth_index": "codex-2", "type": "codex", "provider": "codex"},
			},
			statusPatchErrCode:        http.StatusInternalServerError,
			statusPatchApplyBeforeErr: true,
		}
		ambHandler, _, _ := newAutoPauseTestEnv(t, ambFixture, false)
		currentAmbNow := now
		ambHandler.nowFn = func() time.Time { return currentAmbNow }
		_ = ambHandler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":80}`)
		ambRaw := fmt.Sprintf(`{"request_id":"r-amb","auth_index":"codex-2","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"92","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			now.Format(time.RFC3339), futureReset.Unix())
		evAmb, _ := usage.DecodeEvent(ambRaw, "default", now)
		ambHandler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-2": {signal: evAmb.QuotaSignal, timestampMS: evAmb.TimestampMS},
		})
		if rec, _ := ambHandler.repo.GetQuotaAutoPause(ctx, "codex-2"); rec == nil || !rec.IsActivePause() {
			t.Fatalf("expected post-application 500 to retain active pause ownership, got %+v", rec)
		}
		ambFixture.mu.Lock()
		ambFixture.statusPatchErrCode = 0
		ambFixture.statusPatchApplyBeforeErr = false
		ambFixture.mu.Unlock()
		currentAmbNow = futureReset.Add(2 * time.Minute)
		round, err := ambHandler.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoResumed != 1 {
			t.Fatalf("expected timed recovery after post-application 500, got %+v err=%v", round, err)
		}
	})

	t.Run("retains signal across transient AuthFiles outage and pauses once CPA recovers", func(t *testing.T) {
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
			},
			authFilesErrCode: http.StatusServiceUnavailable,
		}
		handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
		handler.nowFn = func() time.Time { return now }
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`)
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`)

		raw := fmt.Sprintf(`{"request_id":"r-retry","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"93","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			now.Format(time.RFC3339), futureReset.Unix())
		ev, _ := usage.DecodeEvent(raw, "default", now)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS},
		})
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec != nil {
			t.Fatalf("expected no pause during CPA outage, got %+v", rec)
		}

		// CPA recovers; next 1m round drains retained signal and disables codex-1.
		fixture.mu.Lock()
		fixture.authFilesErrCode = 0
		fixture.mu.Unlock()
		round, err := handler.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoPaused != 1 {
			t.Fatalf("recovery round = %+v err=%v", round, err)
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec == nil || !rec.IsActivePause() {
			t.Fatalf("expected codex-1 paused after CPA recovery, got %+v", rec)
		}
	})

	t.Run("revalidates live policy at write admission and skips when off override saved mid-flight", func(t *testing.T) {
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
			},
		}
		handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
		handler.nowFn = func() time.Time { return now }
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`)
		fixture.mu.Lock()
		fixture.onAuthFilesRead = func() {
			_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90,"overrides":{"codex-1":{"mode":"off"}}}`)
		}
		fixture.mu.Unlock()

		raw := fmt.Sprintf(`{"request_id":"r-race","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"95","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			now.Format(time.RFC3339), futureReset.Unix())
		ev, _ := usage.DecodeEvent(raw, "default", now)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS},
		})
		fixture.mu.Lock()
		patches := len(fixture.statusPatches)
		fixture.mu.Unlock()
		if patches != 0 {
			t.Fatalf("expected 0 CPA patches when off override saved before write admission, got %d", patches)
		}

		// Control: with identical evidence and no mid-flight off override, the CPA write proceeds.
		fixture.mu.Lock()
		fixture.onAuthFilesRead = nil
		fixture.mu.Unlock()
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS},
		})
		fixture.mu.Lock()
		controlPatches := len(fixture.statusPatches)
		fixture.mu.Unlock()
		if controlPatches != 1 {
			t.Fatalf("control expected 1 CPA patch without off override, got %d", controlPatches)
		}
	})

	t.Run("delayed pre-redemption header cutoff, stale reading guard, and name-only status sync", func(t *testing.T) {
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
			},
			usageUsed:  map[string]int{"codex-1": 0},
			resetAtSec: map[string]int64{"codex-1": futureReset.Unix()},
		}
		handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)
		currentNow := now
		handler.nowFn = func() time.Time { return currentNow }
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`)

		// Stale or deferred quota readings must never trigger auto-pause.
		used95 := 95.0
		resetMS := futureReset.UnixMilli()
		staleReading := &quota.NormalizedQuota{
			AuthIndex: "codex-1",
			Provider:  "codex",
			Status:    "stale",
			Windows:   []quota.QuotaWindow{{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: &used95, ResetAtMS: &resetMS}},
		}
		file := managementAuthFileForTest("f-1", "codex-1.json", "codex-1", "codex")
		if handler.evaluateAutoPauseForReading(ctx, file, staleReading, "manual_refresh") {
			t.Fatal("stale reading must not trigger auto-pause")
		}
		deferredReading := &quota.NormalizedQuota{
			AuthIndex:  "codex-1",
			Provider:   "codex",
			Status:     "healthy",
			IsDeferred: true,
			Windows:    staleReading.Windows,
		}
		if handler.evaluateAutoPauseForReading(ctx, file, deferredReading, "manual_refresh") {
			t.Fatal("deferred reading must not trigger auto-pause")
		}

		// Trigger real pause at T0, then redeem credit at T0 + 10s, then deliver delayed T0 + 1s header.
		preRedeemRaw := fmt.Sprintf(`{"request_id":"r-pre","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"95","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			currentNow.Format(time.RFC3339), futureReset.Unix())
		evPre, _ := usage.DecodeEvent(preRedeemRaw, "default", currentNow)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: evPre.QuotaSignal, timestampMS: evPre.TimestampMS},
		})
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec == nil || !rec.IsActivePause() {
			t.Fatalf("expected codex-1 active pause before redemption, got %+v", rec)
		}

		currentNow = now.Add(10 * time.Second)
		redeemReq, _ := http.NewRequest(http.MethodPost, appServer.URL+"/api/v1/management/quota/redeem-credit", strings.NewReader(`{"auth_index":"codex-1"}`))
		redeemReq.Header.Set("Content-Type", "application/json")
		redeemResp, err := client.Do(redeemReq)
		if err != nil {
			t.Fatal(err)
		}
		redeemResp.Body.Close()

		delayedTS := now.Add(time.Second).UnixMilli()
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: evPre.QuotaSignal, timestampMS: delayedTS},
		})
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec != nil {
			t.Fatalf("delayed pre-redemption header must not re-pause credential, got %+v", rec)
		}

		// A newer post-redemption breach pauses again, and name-only PATCH (without auth_index) suppresses it.
		currentNow = now.Add(20 * time.Second)
		postRaw := fmt.Sprintf(`{"request_id":"r-post","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"96","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			currentNow.Format(time.RFC3339), futureReset.Unix())
		evPost, _ := usage.DecodeEvent(postRaw, "default", currentNow)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: evPost.QuotaSignal, timestampMS: evPost.TimestampMS},
		})
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec == nil || !rec.IsActivePause() {
			t.Fatalf("expected post-redemption header to pause, got %+v", rec)
		}

		patchReq, _ := http.NewRequest(http.MethodPatch, appServer.URL+"/api/v1/management/auth-files/status", strings.NewReader(`{"name":"codex-1.json","disabled":false}`))
		patchReq.Header.Set("Content-Type", "application/json")
		patchResp, err := client.Do(patchReq)
		if err != nil {
			t.Fatal(err)
		}
		patchResp.Body.Close()
		if patchResp.StatusCode != http.StatusOK {
			t.Fatalf("name-only patch status=%d", patchResp.StatusCode)
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec == nil || rec.IsActivePause() || rec.SuppressedUntilMS == nil {
			t.Fatalf("expected name-only early enable to suppress active pause, got %+v", rec)
		}
	})

	t.Run("Claude replacement identity guard, coordinator flush failure preservation, and failed manual sync recovery", func(t *testing.T) {
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "c-1", "name": "claude-work.json", "auth_index": "claude-1", "type": "claude", "provider": "claude", "email": "alice@example.com"},
			},
		}
		handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)
		currentNow := now
		handler.nowFn = func() time.Time { return currentNow }
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`)

		claudeRaw := fmt.Sprintf(`{"request_id":"r-cl","auth_index":"claude-1","provider":"claude","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"0.94","anthropic-ratelimit-unified-5h-reset":"%d"}}`,
			currentNow.Format(time.RFC3339), futureReset.Unix())
		evClaude, _ := usage.DecodeEvent(claudeRaw, "default", currentNow)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"claude-1": {signal: evClaude.QuotaSignal, timestampMS: evClaude.TimestampMS},
		})
		pausedRec, _ := handler.repo.GetQuotaAutoPause(ctx, "claude-1")
		if pausedRec == nil || !pausedRec.IsActivePause() {
			t.Fatalf("expected claude-1 active pause, got %+v", pausedRec)
		}

		// Replace claude-work.json in place with a different disabled Claude account at the same name and auth_index.
		fixture.mu.Lock()
		fixture.files[0]["email"] = "bob@example.com"
		fixture.files[0]["id"] = "c-2"
		fixture.mu.Unlock()
		currentNow = futureReset.Add(2 * time.Minute)
		round, err := handler.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoResumed != 0 {
			t.Fatalf("replacement round = %+v err=%v", round, err)
		}
		fixture.mu.Lock()
		stillDisabled := fixture.files[0]["disabled"]
		fixture.mu.Unlock()
		if stillDisabled != true {
			t.Fatalf("replaced Claude account must stay disabled")
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "claude-1"); rec != nil {
			t.Fatalf("expected mismatched Claude pause deleted, got %+v", rec)
		}
		events, err := handler.repo.ListAuditEvents(ctx, 20)
		if err != nil {
			t.Fatal(err)
		}
		foundIdentityAudit := false
		for _, ev := range events {
			if ev.Action == "quota.auto_resume" && ev.TargetID == "claude-work.json" && ev.Result == "failure" && ev.Details["reason"] == "identity_mismatch" {
				foundIdentityAudit = true
				break
			}
		}
		if !foundIdentityAudit {
			t.Fatalf("expected visible identity_mismatch audit event when skipping auto-resume, got %+v", events)
		}

		// Coordinator deferred flush failure on manual enable keeps active pause ownership intact.
		if err := handler.EnableStateCoordinator(ctx, StateCoordinatorOptions{
			DebounceWindow: 20 * time.Millisecond,
			MaxBatchWait:   200 * time.Millisecond,
		}); err != nil {
			t.Fatalf("EnableStateCoordinator failed: %v", err)
		}
		t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

		fixture.mu.Lock()
		fixture.files[0]["disabled"] = false
		fixture.mu.Unlock()
		currentNow = now.Add(30 * time.Minute)
		nextReset := currentNow.Add(2 * time.Hour)
		claudeRaw2 := fmt.Sprintf(`{"request_id":"r-cl2","auth_index":"claude-1","provider":"claude","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"0.95","anthropic-ratelimit-unified-5h-reset":"%d"}}`,
			currentNow.Format(time.RFC3339), nextReset.Unix())
		evClaude2, _ := usage.DecodeEvent(claudeRaw2, "default", currentNow)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"claude-1": {signal: evClaude2.QuotaSignal, timestampMS: evClaude2.TimestampMS},
		})
		handler.refreshCoordinatorBaseline(ctx)
		fixture.mu.Lock()
		fixture.statusPatchErrCode = http.StatusInternalServerError
		attemptsBeforeFlush := fixture.statusPatchAttempts
		fixture.mu.Unlock()

		patchReq, _ := http.NewRequest(http.MethodPatch, appServer.URL+"/api/v1/management/auth-files/status", strings.NewReader(`{"name":"claude-work.json","auth_index":"claude-1","disabled":false}`))
		patchReq.Header.Set("Content-Type", "application/json")
		patchReq.Header.Set("X-OMC-Sync", "1")
		patchResp, err := client.Do(patchReq)
		if err != nil {
			t.Fatal(err)
		}
		patchResp.Body.Close()
		fixture.mu.Lock()
		attemptsAfterFlush := fixture.statusPatchAttempts
		fixture.mu.Unlock()
		if attemptsAfterFlush <= attemptsBeforeFlush || patchResp.StatusCode < 400 {
			t.Fatalf("expected coordinator flush attempt and failure status, got status=%d attempts=%d->%d", patchResp.StatusCode, attemptsBeforeFlush, attemptsAfterFlush)
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "claude-1"); rec == nil || !rec.IsActivePause() {
			t.Fatalf("failed coordinator flush must preserve active pause ownership, got %+v", rec)
		}

		// Failed manual disable ownership clear blocks auto-resume until DB sync recovers.
		fixture.mu.Lock()
		fixture.statusPatchErrCode = 0
		fixture.mu.Unlock()
		if _, err := handler.repo.SQL().ExecContext(ctx, `CREATE TRIGGER fail_pause_clear BEFORE DELETE ON quota_auto_pauses BEGIN SELECT RAISE(ABORT, 'db busy'); END;`); err != nil {
			t.Fatal(err)
		}
		handler.syncQuotaAutoPauseOnManualStatusChange(ctx, "claude-1", true)
		currentNow = nextReset.Add(2 * time.Minute)
		round, err = handler.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoResumed != 0 {
			t.Fatalf("unresolved manual disable must block auto-resume, got %+v err=%v", round, err)
		}
		if _, err := handler.repo.SQL().ExecContext(ctx, `DROP TRIGGER fail_pause_clear`); err != nil {
			t.Fatal(err)
		}
		round, err = handler.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoResumed != 0 {
			t.Fatalf("recovery flush should clear stale pause without enabling manual disable, got %+v err=%v", round, err)
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "claude-1"); rec != nil {
			t.Fatalf("expected pending manual disable sync flushed and cleared, got %+v", rec)
		}
	})

	t.Run("suppressed manual-refresh does not report disabled, newer header clears retrySignals, and policy_sync skips superseded snapshots", func(t *testing.T) {
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
			},
			usageUsed:  map[string]int{"codex-1": 95},
			resetAtSec: map[string]int64{"codex-1": futureReset.Unix()},
		}
		handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)
		currentNow := now
		handler.nowFn = func() time.Time { return currentNow }
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`)
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`)

		// Trigger pause then manually resume early so reset cycle is suppressed.
		raw95 := fmt.Sprintf(`{"request_id":"r-95","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"95","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			currentNow.Format(time.RFC3339), futureReset.Unix())
		ev95, _ := usage.DecodeEvent(raw95, "default", currentNow)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev95.QuotaSignal, timestampMS: ev95.TimestampMS},
		})
		handler.syncQuotaAutoPauseOnManualStatusChange(ctx, "codex-1", false)
		fixture.mu.Lock()
		fixture.files[0]["disabled"] = false
		fixture.mu.Unlock()

		// Manual refresh on suppressed credential must report disabled=false!
		refreshReq, _ := http.NewRequest(http.MethodPost, appServer.URL+"/api/v1/management/quota/refresh", strings.NewReader(`{"auth_index":"codex-1"}`))
		refreshReq.Header.Set("Content-Type", "application/json")
		refreshResp, err := client.Do(refreshReq)
		if err != nil {
			t.Fatal(err)
		}
		if refreshResp.StatusCode != http.StatusOK {
			refreshResp.Body.Close()
			t.Fatalf("refresh status=%d, want 200", refreshResp.StatusCode)
		}
		var refreshBody struct {
			Quota quota.NormalizedQuota `json:"quota"`
		}
		if err := json.NewDecoder(refreshResp.Body).Decode(&refreshBody); err != nil {
			refreshResp.Body.Close()
			t.Fatalf("decode refresh response: %v", err)
		}
		refreshResp.Body.Close()
		if refreshBody.Quota.AuthIndex != "codex-1" {
			t.Fatalf("refresh auth_index=%q, want codex-1", refreshBody.Quota.AuthIndex)
		}
		if refreshBody.Quota.Disabled {
			t.Fatalf("suppressed manual refresh must keep Disabled=false, got %+v", refreshBody.Quota)
		}

		// Newer healthy header clears older 95% retrySignals entry.
		_, _ = handler.repo.SQL().ExecContext(ctx, `DELETE FROM quota_snapshots`)
		_ = handler.repo.DeleteQuotaAutoPause(ctx, "codex-1")
		handler.quotaAutoPause.retainBatchForRetry(map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev95.QuotaSignal, timestampMS: ev95.TimestampMS},
		}, currentNow.UnixMilli())
		newerTS := currentNow.Add(5 * time.Second)
		raw40 := fmt.Sprintf(`{"request_id":"r-40","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"40","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			newerTS.Format(time.RFC3339), futureReset.Unix())
		ev40, _ := usage.DecodeEvent(raw40, "default", newerTS)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev40.QuotaSignal, timestampMS: ev40.TimestampMS},
		})
		round, err := handler.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoPaused != 0 {
			t.Fatalf("superseded retrySignal should not pause after newer healthy header, got %+v err=%v", round, err)
		}

		// policy_sync must not pause from a stale cached snapshot superseded by a newer 0% snapshot.
		used95 := 95.0
		resetMS := futureReset.UnixMilli()
		staleObsMS := currentNow.Add(10 * time.Second).UnixMilli()
		newerObsMS := currentNow.Add(20 * time.Second).UnixMilli()
		_ = handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
			AuthIndex:    "codex-1",
			Provider:     "codex",
			Status:       "healthy",
			WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","kind":"five_hour","scope":"standard","used_percent":0,"reset_at_ms":%d}]`, resetMS),
			ObservedAtMS: newerObsMS,
		})
		supersededReading := &quota.NormalizedQuota{
			AuthIndex:    "codex-1",
			Provider:     "codex",
			Status:       "warning",
			ObservedAtMS: staleObsMS,
			Windows:      []quota.QuotaWindow{{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: &used95, ResetAtMS: &resetMS}},
		}
		file := managementAuthFileForTest("f-1", "codex-1.json", "codex-1", "codex")
		if handler.evaluateAutoPauseForReading(ctx, file, supersededReading, "policy_sync") {
			t.Fatal("policy_sync must not pause from superseded snapshot")
		}

		// Unresolved pendingManualSync blocks credit redemption from re-enabling a manually disabled credential.
		pausedAt := currentNow.UnixMilli()
		_ = handler.repo.SaveQuotaAutoPause(ctx, repository.QuotaAutoPauseRecord{
			AuthIndex:        "codex-1",
			FileName:         "codex-1.json",
			Provider:         "codex",
			ReasonWindow:     "five_hour",
			UsedPercent:      95,
			ThresholdPercent: 90,
			PausedAtMS:       &pausedAt,
			ResetAtMS:        resetMS,
			RecoverAtMS:      resetMS + 60_000,
			UpdatedAtMS:      pausedAt,
		})
		fixture.mu.Lock()
		fixture.files[0]["disabled"] = true
		fixture.mu.Unlock()
		if _, err := handler.repo.SQL().ExecContext(ctx, `CREATE TRIGGER fail_redeem_clear BEFORE DELETE ON quota_auto_pauses BEGIN SELECT RAISE(ABORT, 'db busy'); END;`); err != nil {
			t.Fatal(err)
		}
		handler.syncQuotaAutoPauseOnManualStatusChange(ctx, "codex-1", true)
		redeemReq, _ := http.NewRequest(http.MethodPost, appServer.URL+"/api/v1/management/quota/redeem-credit", strings.NewReader(`{"auth_index":"codex-1"}`))
		redeemReq.Header.Set("Content-Type", "application/json")
		redeemResp, err := client.Do(redeemReq)
		if err != nil {
			t.Fatal(err)
		}
		redeemResp.Body.Close()
		fixture.mu.Lock()
		disabledAfterRedeem := fixture.files[0]["disabled"]
		fixture.mu.Unlock()
		if disabledAfterRedeem != true {
			t.Fatalf("unresolved manual disable must keep credential disabled after credit redemption")
		}
		_, _ = handler.repo.SQL().ExecContext(ctx, `DROP TRIGGER fail_redeem_clear`)
	})

	t.Run("PR908 review regressions: 100 disabled, ambiguous claim, pending_verify, durable manual disable across restart, credit safety, 429 pacing, and cooldown clear dirty read", func(t *testing.T) {
		// 1. Threshold 100 disabled in initial evaluation & live policy recheck; 99 active.
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
			},
			usageUsed:  map[string]int{"codex-1": 20},
			resetAtSec: map[string]int64{"codex-1": futureReset.Unix()},
		}
		handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)
		currentNow := now
		handler.nowFn = func() time.Time { return currentNow }
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`)
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":100,"weekly_max_used_percent":100}`)

		raw100 := fmt.Sprintf(`{"request_id":"r-100","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"100","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d","x-codex-secondary-used-percent":"100","x-codex-secondary-window-minutes":"10080","x-codex-secondary-reset-at":"%d"}}`,
			currentNow.Format(time.RFC3339), futureReset.Unix(), futureReset.Add(24*time.Hour).Unix())
		ev100, _ := usage.DecodeEvent(raw100, "default", currentNow)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev100.QuotaSignal, timestampMS: ev100.TimestampMS},
		})
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec != nil {
			t.Fatalf("threshold=100 must never pause, got %+v", rec)
		}

		// Queued/live breach cannot apply after threshold is raised from 90 to 100.
		if _, active := liveBreachThresholdPercent(quota.EffectiveAutoPauseThresholds{FiveHourMaxUsedPercent: new(100)}, &quota.AutoPauseBreach{
			WindowID: "five_hour", UsedPercent: 100, ThresholdPercent: 90, ResetAtMS: futureReset.UnixMilli(),
		}); active {
			t.Fatal("liveBreachThresholdPercent must treat 100 as disabled")
		}

		// 2. Tentative PendingVerify pause after inconclusive 5xx probe reconciles BEFORE reset is due.
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":99}`)
		fixture.mu.Lock()
		fixture.statusPatchErrCode = http.StatusInternalServerError
		fixture.authFilesErrCode = 0
		fixture.onAuthFilesRead = func() {
			fixture.mu.Lock()
			if fixture.statusPatchAttempts > 0 {
				fixture.authFilesErrCode = http.StatusInternalServerError
			}
			fixture.mu.Unlock()
		}
		fixture.mu.Unlock()
		// Manually call applyQuotaAutoPause directly so processAutoPauseSignals doesn't hit 500 listing first.
		breach99 := &quota.AutoPauseBreach{
			WindowID:         "five_hour",
			UsedPercent:      99,
			ThresholdPercent: 99,
			ResetAtMS:        futureReset.UnixMilli(),
			RecoverAtMS:      futureReset.Add(time.Minute).UnixMilli(),
		}
		if applied, err := handler.applyQuotaAutoPause(ctx, managementAuthFileForTest("f-1", "codex-1.json", "codex-1", "codex"), breach99, "usage_headers", currentNow.UnixMilli(), false); applied || err == nil {
			t.Fatalf("expected 5xx disable failure, got applied=%v err=%v", applied, err)
		}
		tentative, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1")
		if tentative == nil || !tentative.PendingVerify {
			t.Fatalf("expected PendingVerify tentative row after inconclusive probe, got %+v", tentative)
		}
		// Retain the breach as retrySignals (as processAutoPauseSignalsWithFiles does) and recover CPA before reset.
		handler.quotaAutoPause.retainBatchForRetry(map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev100.QuotaSignal, timestampMS: ev100.TimestampMS},
		}, currentNow.UnixMilli())
		fixture.mu.Lock()
		fixture.onAuthFilesRead = nil
		fixture.authFilesErrCode = 0
		fixture.statusPatchErrCode = 0
		fixture.files[0]["disabled"] = false
		fixture.mu.Unlock()

		// Next round (still far before futureReset!) clears unapplied PendingVerify and retries the breach.
		round, err := handler.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoPaused != 1 {
			t.Fatalf("expected tentative pause cleared and retried before reset, got %+v err=%v", round, err)
		}
		confirmed, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1")
		if confirmed == nil || confirmed.PendingVerify || !confirmed.IsActivePause() {
			t.Fatalf("expected confirmed active pause, got %+v", confirmed)
		}

		// 3. Ambiguous runtime index retains due pause ownership and resumes once unique.
		fixture.mu.Lock()
		fixture.files = append(fixture.files, map[string]any{
			"id": "f-dup", "name": "codex-dup.json", "auth_index": "codex-1", "type": "codex", "provider": "codex",
		})
		fixture.mu.Unlock()
		currentNow = futureReset.Add(2 * time.Minute)
		round, err = handler.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoResumed != 0 {
			t.Fatalf("ambiguous listing must not resume, got %+v err=%v", round, err)
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec == nil || !rec.IsActivePause() {
			t.Fatalf("ambiguous listing must retain pause ownership, got %+v", rec)
		}
		// Restore unique listing -> now auto-resumes cleanly.
		fixture.mu.Lock()
		fixture.files = fixture.files[:1]
		fixture.mu.Unlock()
		round, err = handler.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoResumed != 1 {
			t.Fatalf("unique listing should auto-resume retained pause, got %+v err=%v", round, err)
		}

		// 4. Name-only status PATCH resolves inside write gate (409 on ambiguous, durable manual disable across restart).
		currentNow = currentNow.Add(5 * time.Minute)
		nextReset := currentNow.Add(2 * time.Hour)
		rawPause := fmt.Sprintf(`{"request_id":"r-dur","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"99","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			currentNow.Format(time.RFC3339), nextReset.Unix())
		evPause, _ := usage.DecodeEvent(rawPause, "default", currentNow)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: evPause.QuotaSignal, timestampMS: evPause.TimestampMS},
		})
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec == nil || !rec.IsActivePause() {
			t.Fatalf("expected active pause before manual disable test, got %+v", rec)
		}

		// Missing name fails with 409 without touching CPA.
		fixture.mu.Lock()
		beforeMissing := fixture.statusPatchAttempts
		fixture.mu.Unlock()
		missReq, _ := http.NewRequest(http.MethodPatch, appServer.URL+"/api/v1/management/auth-files/status", strings.NewReader(`{"name":"missing.json","disabled":true}`))
		missReq.Header.Set("Content-Type", "application/json")
		missResp, err := client.Do(missReq)
		if err != nil {
			t.Fatal(err)
		}
		missResp.Body.Close()
		fixture.mu.Lock()
		afterMissing := fixture.statusPatchAttempts
		fixture.mu.Unlock()
		if missResp.StatusCode != http.StatusConflict || afterMissing != beforeMissing {
			t.Fatalf("missing selector status=%d attempts=%d->%d, want 409 with 0 CPA calls", missResp.StatusCode, beforeMissing, afterMissing)
		}

		// Name-only manual disable persists durable intent before CPA write and survives DB delete failure + restart!
		if _, err := handler.repo.SQL().ExecContext(ctx, `CREATE TRIGGER fail_restart_clear BEFORE DELETE ON quota_auto_pauses BEGIN SELECT RAISE(ABORT, 'db busy'); END;`); err != nil {
			t.Fatal(err)
		}
		disReq, _ := http.NewRequest(http.MethodPatch, appServer.URL+"/api/v1/management/auth-files/status", strings.NewReader(`{"name":"codex-1.json","disabled":true}`))
		disReq.Header.Set("Content-Type", "application/json")
		disResp, err := client.Do(disReq)
		if err != nil {
			t.Fatal(err)
		}
		disResp.Body.Close()
		if disResp.StatusCode != http.StatusOK {
			t.Fatalf("name-only manual disable status=%d, want 200", disResp.StatusCode)
		}
		// Simulate full OMC restart: fresh Handler sharing the same repo/DB (empty in-memory pendingManualSync).
		restarted := NewHandler(handler.cfg, handler.repo, handler.cipher, nil, handler.auth)
		restarted.nowFn = func() time.Time { return nextReset.Add(2 * time.Minute) }
		t.Cleanup(restarted.CloseAutoPause)
		round, err = restarted.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoResumed != 0 {
			t.Fatalf("restarted OMC must honor durable manual disable intent and not auto-resume, got %+v err=%v", round, err)
		}
		_, _ = handler.repo.SQL().ExecContext(ctx, `DROP TRIGGER fail_restart_clear`)
		round, err = restarted.runQuotaAutoRefreshRound(ctx)
		if err != nil || round.AutoResumed != 0 {
			t.Fatalf("recovery round must clear manual disable row without enabling, got %+v err=%v", round, err)
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec != nil {
			t.Fatalf("expected manual disable row cleared after DB recovery, got %+v", rec)
		}

		// 5. Credit redemption safety: failed refresh keeps paused; still-breached weekly keeps paused; post-cutoff header survives.
		fixture.mu.Lock()
		fixture.files[0]["disabled"] = false
		fixture.mu.Unlock()
		currentNow = nextReset.Add(5 * time.Minute)
		reset5h := currentNow.Add(2 * time.Hour)
		reset7d := currentNow.Add(48 * time.Hour)
		_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90,"weekly_max_used_percent":90}`)
		rawBreach := fmt.Sprintf(`{"request_id":"r-cr","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"95","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			currentNow.Format(time.RFC3339), reset5h.Unix())
		evBreach, _ := usage.DecodeEvent(rawBreach, "default", currentNow)
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: evBreach.QuotaSignal, timestampMS: evBreach.TimestampMS},
		})
		// (a) Post-redemption refresh fails (500) -> credential stays disabled and active pause preserved.
		fixture.mu.Lock()
		fixture.usageErrCode["codex-1"] = http.StatusBadGateway
		fixture.mu.Unlock()
		redeemFailReq, _ := http.NewRequest(http.MethodPost, appServer.URL+"/api/v1/management/quota/redeem-credit", strings.NewReader(`{"auth_index":"codex-1"}`))
		redeemFailReq.Header.Set("Content-Type", "application/json")
		redeemFailResp, err := client.Do(redeemFailReq)
		if err != nil {
			t.Fatal(err)
		}
		redeemFailResp.Body.Close()
		fixture.mu.Lock()
		disabledOnRefreshErr := fixture.files[0]["disabled"]
		fixture.usageErrCode["codex-1"] = 0
		fixture.mu.Unlock()
		if disabledOnRefreshErr != true {
			t.Fatalf("failed post-redemption refresh must keep credential disabled")
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec == nil || !rec.IsActivePause() {
			t.Fatalf("failed post-redemption refresh must keep active pause, got %+v", rec)
		}

		// (b) 5h credit redeemed, but weekly window still breaches 95% >= 90% -> keep disabled & update to weekly reset!
		fixture.mu.Lock()
		fixture.usageUsed["codex-1"] = 0
		fixture.resetAtSec["codex-1"] = reset5h.Unix()
		fixture.weeklyUsed["codex-1"] = 95
		fixture.weeklyResetAtSec["codex-1"] = reset7d.Unix()
		fixture.mu.Unlock()
		redeemWeeklyReq, _ := http.NewRequest(http.MethodPost, appServer.URL+"/api/v1/management/quota/redeem-credit", strings.NewReader(`{"auth_index":"codex-1"}`))
		redeemWeeklyReq.Header.Set("Content-Type", "application/json")
		redeemWeeklyResp, err := client.Do(redeemWeeklyReq)
		if err != nil {
			t.Fatal(err)
		}
		redeemWeeklyResp.Body.Close()
		fixture.mu.Lock()
		disabledOnWeeklyBreach := fixture.files[0]["disabled"]
		fixture.weeklyUsed["codex-1"] = 10
		fixture.mu.Unlock()
		if disabledOnWeeklyBreach != true {
			t.Fatalf("still-breached weekly window must keep credential disabled after 5h credit redemption")
		}
		if rec, _ := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); rec == nil || rec.ReasonWindow != "weekly" || rec.ResetAtMS != reset7d.UnixMilli() {
			t.Fatalf("expected pause updated to remaining weekly breach, got %+v", rec)
		}

		// (c) Healthy post-redemption reading re-enables cleanly, and header observed between cutoff and refresh completion stays eligible!
		fixture.mu.Lock()
		var headerDuringRefreshTS time.Time
		fixture.onUsageRead = func() {
			// Advance clock during post-redemption refresh so an event emitted while refresh runs has ts > cutoff.
			currentNow = currentNow.Add(2 * time.Second)
			headerDuringRefreshTS = currentNow
		}
		fixture.mu.Unlock()
		redeemOkReq, _ := http.NewRequest(http.MethodPost, appServer.URL+"/api/v1/management/quota/redeem-credit", strings.NewReader(`{"auth_index":"codex-1"}`))
		redeemOkReq.Header.Set("Content-Type", "application/json")
		redeemOkResp, err := client.Do(redeemOkReq)
		if err != nil {
			t.Fatal(err)
		}
		redeemOkResp.Body.Close()
		fixture.mu.Lock()
		fixture.onUsageRead = nil
		enabledAfterHealthyRedeem := fixture.files[0]["disabled"]
		fixture.mu.Unlock()
		if enabledAfterHealthyRedeem != false {
			t.Fatalf("healthy post-redemption reading must re-enable credential")
		}
		if handler.quotaAutoPause.isBeforeCreditResetCutoff("codex-1", headerDuringRefreshTS.UnixMilli()) {
			t.Fatalf("header observed after initial redemption cutoff (%d) must remain eligible", headerDuringRefreshTS.UnixMilli())
		}

		// 6. Retry batch skips stale 95% breach when newer 40% snapshot exists, and Codex 429 fallback paces repeats.
		currentNow = currentNow.Add(10 * time.Second)
		staleTS := currentNow
		newerSnapTS := currentNow.Add(3 * time.Second)
		staleBreachRaw := fmt.Sprintf(`{"request_id":"r-stale","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"95","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			staleTS.Format(time.RFC3339), reset5h.Unix())
		evStale, _ := usage.DecodeEvent(staleBreachRaw, "default", staleTS)
		_ = handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
			AuthIndex:    "codex-1",
			Provider:     "codex",
			Status:       "healthy",
			WindowsJSON:  fmt.Sprintf(`[{"id":"five_hour","kind":"five_hour","scope":"standard","used_percent":40,"reset_at_ms":%d}]`, reset5h.UnixMilli()),
			ObservedAtMS: newerSnapTS.UnixMilli(),
		})
		handler.quotaAutoPause.recordAcceptedEvidence("codex-1", newerSnapTS.UnixMilli())
		handler.quotaAutoPause.retainBatchForRetry(map[string]quotaAutoPauseSignal{
			"codex-1": {signal: evStale.QuotaSignal, timestampMS: evStale.TimestampMS},
		}, staleTS.UnixMilli())
		if retry := handler.quotaAutoPause.takeRetrySignals(newerSnapTS.UnixMilli()); len(retry) != 0 {
			t.Fatalf("expected stale retrySignal pruned by newer snapshot evidence, got %+v", retry)
		}
		// Also verify direct processAutoPauseSignalsWithFiles(isRetry=true) skips stale breach against DB snapshot.
		handler.quotaAutoPause.mu.Lock()
		delete(handler.quotaAutoPause.lastAcceptedSignalMS, "codex-1")
		handler.quotaAutoPause.mu.Unlock()
		filesMap, claimsMap := indexAuthFilesByAuthIndex([]management.AuthFile{managementAuthFileForTest("f-1", "codex-1.json", "codex-1", "codex")})
		if paused := handler.processAutoPauseSignalsWithFiles(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: evStale.QuotaSignal, timestampMS: evStale.TimestampMS},
		}, quota.AutoPauseSettings{FiveHourMaxUsedPercent: new(90)}, nil, filesMap, claimsMap, map[string]repository.QuotaSnapshotRecord{
			"codex-1": {AuthIndex: "codex-1", ObservedAtMS: newerSnapTS.UnixMilli()},
		}, true); paused != 0 {
			t.Fatalf("expected stale retry breach skipped when DB snapshot is newer, paused=%d", paused)
		}

		// Codex 429 fallback: first 429 fires immediately, second within spacing is paced.
		currentNow = currentNow.Add(30 * time.Second)
		fixture.mu.Lock()
		readsBefore429 := fixture.usageReads["codex-1"]
		fixture.usageUsed["codex-1"] = 20
		fixture.mu.Unlock()
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {timestampMS: currentNow.UnixMilli(), is429: true},
		})
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {timestampMS: currentNow.Add(5 * time.Second).UnixMilli(), is429: true},
		})
		fixture.mu.Lock()
		readsAfter429 := fixture.usageReads["codex-1"]
		fixture.mu.Unlock()
		if readsAfter429-readsBefore429 != 1 {
			t.Fatalf("Codex 429 fallback should fire once and pace repeats, reads delta=%d", readsAfter429-readsBefore429)
		}
	})
}

func TestQuotaAutoPauseNewEvidenceWhilePreparingStatusWrite(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now().UTC().Truncate(time.Second)
	reset := now.Add(time.Hour).Unix()
	backupStarted := make(chan struct{})
	allowBackup := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(allowBackup) }) }
	fixture := &autoPauseFixture{
		files: []map[string]any{{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex"}},
		onStoredConfigRead: func() {
			close(backupStarted)
			<-allowBackup
		},
	}
	handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
	defer release()
	handler.nowFn = func() time.Time { return now }
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`); err != nil {
		t.Fatal(err)
	}
	signal := func(at time.Time, used int) map[string]quotaAutoPauseSignal {
		raw := fmt.Sprintf(`{"request_id":"r-%d","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"%d","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`, used, at.Format(time.RFC3339), used, reset)
		event, err := usage.DecodeEvent(raw, "default", at)
		if err != nil || event.QuotaSignal == nil {
			t.Fatalf("decode quota signal: %+v, %v", event.QuotaSignal, err)
		}
		return map[string]quotaAutoPauseSignal{"codex-1": {signal: event.QuotaSignal, timestampMS: event.TimestampMS}}
	}
	handler.quotaAutoPause.retainBatchForRetry(signal(now.Add(-time.Minute), 95), now.UnixMilli())
	done := make(chan error, 1)
	go func() {
		_, err := handler.runQuotaAutoRefreshRound(ctx)
		done <- err
	}()
	select {
	case <-backupStarted:
	case err := <-done:
		t.Fatalf("round did not reach status-write preparation: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// The old breach already passed its live checks, but has not been sent to CPA.
	handler.processAutoPauseSignals(ctx, signal(now, 40))
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	writes := fixture.statusPatchAttempts
	fixture.mu.Unlock()
	if writes != 0 {
		t.Fatalf("sent %d status patches after accepting newer healthy quota evidence", writes)
	}
	if pause, err := handler.repo.GetQuotaAutoPause(ctx, "codex-1"); err != nil || pause != nil {
		t.Fatalf("cancelled write left tentative pause ownership: %+v, %v", pause, err)
	}
}

func TestQuotaAutoPauseCoordinatorPersistsManualDisableBeforeAck(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now()
	arrived := make(chan struct{})
	allowPatch := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(allowPatch) }) }
	fixture := &autoPauseFixture{
		files: []map[string]any{{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "disabled": true}},
		onStatusPatch: func(disabled bool) {
			if disabled {
				close(arrived)
				<-allowPatch
			}
		},
	}
	handler, server, client := newAutoPauseTestEnv(t, fixture, false)
	if err := handler.EnableStateCoordinator(ctx, StateCoordinatorOptions{DebounceWindow: time.Minute, MaxBatchWait: time.Minute}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })
	defer release()
	recovery := now.Add(2 * time.Hour)
	pausedAt := now.UnixMilli()
	provider, account := credentialAutoPauseIdentity(managementAuthFileForTest("f-1", "codex-1.json", "codex-1", "codex"))
	if err := handler.repo.SaveQuotaAutoPause(ctx, repository.QuotaAutoPauseRecord{
		AuthIndex: "codex-1", FileName: "codex-1.json", Provider: provider, AccountID: account,
		ReasonWindow: "five_hour", PausedAtMS: &pausedAt, ResetAtMS: recovery.Add(-time.Minute).UnixMilli(),
		RecoverAtMS: recovery.UnixMilli(), UpdatedAtMS: pausedAt,
	}); err != nil {
		t.Fatal(err)
	}

	// Use the default path (no sync header), with a name-only target.
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, server.URL+"/api/v1/management/auth-files/status", strings.NewReader(`{"name":"codex-1.json","disabled":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	type result struct {
		resp *http.Response
		err  error
	}
	finished := make(chan result, 1)
	go func() {
		resp, err := client.Do(req)
		finished <- result{resp: resp, err: err}
	}()
	select {
	case <-arrived:
	case outcome := <-finished:
		if outcome.resp == nil {
			t.Fatal(outcome.err)
		}
		outcome.resp.Body.Close()
		t.Fatalf("acknowledged status %d without flushing the manual disable", outcome.resp.StatusCode)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	pause, err := handler.repo.GetQuotaAutoPause(ctx, "codex-1")
	if err != nil || pause == nil || pause.ManualDisablePendingAtMS == nil {
		t.Fatalf("CPA write started without durable manual disable intent: pause=%+v err=%v", pause, err)
	}
	// A fresh handler sees the database and CPA, but none of the pending coordinator state.
	restarted := NewHandler(handler.cfg, handler.repo, handler.cipher, nil, handler.auth)
	restarted.nowFn = func() time.Time { return recovery }
	if round, err := restarted.runQuotaAutoRefreshRound(ctx); err != nil || round.AutoResumed != 0 {
		t.Fatalf("restarted before the flush completed: round=%+v err=%v", round, err)
	}
	fixture.mu.Lock()
	attempts := fixture.statusPatchAttempts
	fixture.mu.Unlock()
	if attempts != 1 {
		t.Fatalf("expected only the pending disable write, got %d CPA writes", attempts)
	}
	release()
	outcome := <-finished
	if outcome.err != nil {
		t.Fatal(outcome.err)
	}
	defer outcome.resp.Body.Close()
	if outcome.resp.StatusCode != http.StatusOK {
		t.Fatalf("manual disable status after flush = %d", outcome.resp.StatusCode)
	}
}

func TestQuotaAutoPauseCreditRedemptionRetriesFailedExtension(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			ctx := context.Background()
			now := time.Now().UTC().Truncate(time.Second)
			reset5h := now.Add(time.Hour)
			resetWeekly := now.Add(48 * time.Hour)
			const index = "codex-1"
			fixture := &autoPauseFixture{
				files: []map[string]any{
					{"id": "f-1", "name": "codex-1.json", "auth_index": index, "type": "codex", "disabled": true},
				},
				resetAtSec:       map[string]int64{index: reset5h.Unix()},
				weeklyUsed:       map[string]int{index: 95},
				weeklyResetAtSec: map[string]int64{index: resetWeekly.Unix()},
			}
			handler, server, client := newAutoPauseTestEnv(t, fixture, false)
			handler.nowFn = func() time.Time { return now }
			if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90,"weekly_max_used_percent":90}`); err != nil {
				t.Fatal(err)
			}
			provider, account := credentialAutoPauseIdentity(managementAuthFileForTest("f-1", "codex-1.json", index, "codex"))
			pausedAt := now.Add(-time.Minute).UnixMilli()
			oldRecovery := reset5h.Add(quota.AUTO_REFRESH_RESET_GRACE)
			if err := handler.repo.SaveQuotaAutoPause(ctx, repository.QuotaAutoPauseRecord{
				AuthIndex: index, FileName: "codex-1.json", Provider: provider, AccountID: account,
				ReasonWindow: "five_hour", UsedPercent: 95, ThresholdPercent: 90, PausedAtMS: &pausedAt,
				ResetAtMS: reset5h.UnixMilli(), RecoverAtMS: oldRecovery.UnixMilli(), UpdatedAtMS: pausedAt,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := handler.repo.SQL().ExecContext(ctx, `CREATE TRIGGER reject_pause_extension BEFORE UPDATE OF recover_at_ms ON quota_auto_pauses
				WHEN NEW.recover_at_ms > OLD.recover_at_ms BEGIN SELECT RAISE(ABORT, 'pause write failed'); END`); err != nil {
				t.Fatal(err)
			}
			if !restart {
				// When neither write lands, the running process still knows about the breach.
				if _, err := handler.repo.SQL().ExecContext(ctx, `CREATE TRIGGER reject_quota_snapshot BEFORE INSERT ON quota_snapshots
					BEGIN SELECT RAISE(ABORT, 'snapshot write failed'); END`); err != nil {
					t.Fatal(err)
				}
			}

			resp, body := doJSON(t, client, http.MethodPost, server.URL+"/api/v1/management/quota/redeem-credit", `{"auth_index":"codex-1"}`)
			var redeemed QuotaRedeemCreditResponseDTO
			if err := json.Unmarshal(body, &redeemed); err != nil || resp.StatusCode != http.StatusOK ||
				redeemed.Status != "ok" || redeemed.CreditID != "cred-1" || redeemed.Quota == nil || !redeemed.Quota.Disabled {
				t.Fatalf("redeem status=%d body=%s err=%v", resp.StatusCode, body, err)
			}
			if pause, err := handler.repo.GetQuotaAutoPause(ctx, index); err != nil || pause == nil || pause.RecoverAtMS != oldRecovery.UnixMilli() {
				t.Fatalf("expected extension write to fail, pause=%+v err=%v", pause, err)
			}
			if restart {
				handler = NewHandler(handler.cfg, handler.repo, handler.cipher, nil, handler.auth)
				handler.nowFn = func() time.Time { return now }
			}
			now = oldRecovery
			round, err := handler.runQuotaAutoRefreshRound(ctx)
			fixture.mu.Lock()
			attempts := fixture.statusPatchAttempts
			fixture.mu.Unlock()
			if err != nil || round.AutoResumed != 0 || attempts != 0 {
				t.Fatalf("resumed at the old deadline: round=%+v writes=%d err=%v", round, attempts, err)
			}

			if _, err := handler.repo.SQL().ExecContext(ctx, `DROP TRIGGER reject_pause_extension`); err != nil {
				t.Fatal(err)
			}
			if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.AutoResumed != 0 {
				t.Fatalf("resumed while retrying the extension: round=%+v err=%v", round, err)
			}
			weeklyRecovery := resetWeekly.Add(quota.AUTO_REFRESH_RESET_GRACE)
			if pause, err := handler.repo.GetQuotaAutoPause(ctx, index); err != nil || pause == nil || pause.ReasonWindow != "weekly" || pause.RecoverAtMS != weeklyRecovery.UnixMilli() {
				t.Fatalf("weekly recovery not persisted: pause=%+v err=%v", pause, err)
			}
			now = weeklyRecovery
			if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.AutoResumed != 1 {
				t.Fatalf("did not resume after the weekly reset: round=%+v err=%v", round, err)
			}
		})
	}
}

func managementAuthFileForTest(id, name, authIndex, provider string) management.AuthFile {
	return management.AuthFile{ID: id, Name: name, AuthIndex: authIndex, Type: provider, Provider: provider}
}

// TestQuotaAutoPauseSkipsProvidersWithoutWholeScheduleWindows covers credentials a
// threshold cannot honestly act on: Antigravity and plugin credentials publish one
// quota pool per model group, and OMC's only scheduling write disables the whole
// credential. Header evidence relayed for them is real but must not pause, or one
// exhausted pool would stop every model the credential still serves.
func TestQuotaAutoPauseSkipsProvidersWithoutWholeScheduleWindows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)

	fixture := &autoPauseFixture{
		files: []map[string]any{
			{"id": "f-ag", "name": "antigravity-1.json", "auth_index": "ag-1", "type": "antigravity", "provider": "antigravity"},
			{"id": "f-plugin", "name": "codebuddy-1.json", "auth_index": "plugin-1", "type": "codebuddy", "provider": "codebuddy",
				"supports_quota": true, "quota_provider": "codebuddy"},
		},
	}
	handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
	handler.nowFn = func() time.Time { return now }

	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90,"weekly_max_used_percent":95}`); err != nil {
		t.Fatal(err)
	}

	// Both credentials carry a fully utilized Codex 5-hour window in their headers.
	for _, authIndex := range []string{"ag-1", "plugin-1"} {
		raw := fmt.Sprintf(`{"request_id":"r-%s","auth_index":%q,"provider":"codex","timestamp":%q,"response_headers":{"x-codex-active-limit":"codex","x-codex-primary-used-percent":"99","x-codex-primary-window-minutes":"300","x-codex-primary-reset-after-seconds":"1800"}}`,
			authIndex, authIndex, now.Format(time.RFC3339))
		event, err := usage.DecodeEvent(raw, "default", now)
		if err != nil {
			t.Fatal(err)
		}
		if event.QuotaSignal == nil {
			t.Fatalf("%s: expected a decoded quota signal", authIndex)
		}
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			authIndex: {signal: event.QuotaSignal, timestampMS: event.TimestampMS},
		})
		if rec, err := handler.repo.GetQuotaAutoPause(ctx, authIndex); err != nil || rec != nil {
			t.Fatalf("%s: header evidence must not pause this provider, got %+v err=%v", authIndex, rec, err)
		}
	}

	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	for _, file := range fixture.files {
		if disabled, _ := file["disabled"].(bool); disabled {
			t.Fatalf("%v was disabled by auto-pause", file["name"])
		}
	}
	if fixture.statusPatchAttempts != 0 {
		t.Fatalf("CPA status writes attempted = %d, want 0", fixture.statusPatchAttempts)
	}
}

func TestQuotaAutoPauseGoogleUltraMonthly429AndResume(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 16, 0, 52, 0, 0, time.UTC)
	resetAt := now.Add(16*24*time.Hour + 15*time.Hour)

	fixture := &autoPauseFixture{
		files: []map[string]any{
			{
				"id":         "f-ultra-1",
				"name":       "google-ultra-user@example.com.json",
				"auth_index": "ultra-1",
				"type":       "google-ultra",
				"provider":   "google-ultra",
				"email":      "user@example.com",
			},
		},
		usageUsed:  map[string]int{"ultra-1": 100},
		resetAtSec: map[string]int64{"ultra-1": resetAt.Unix()},
	}
	handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
	handler.nowFn = func() time.Time { return now }

	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"monthly_max_used_percent":99}`); err != nil {
		t.Fatal(err)
	}

	// Simulate CPA emitting a 429 error event for the exhausted Google AI Ultra credential.
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"ultra-1": {timestampMS: now.UnixMilli(), is429: true},
	})

	rec, err := handler.repo.GetQuotaAutoPause(ctx, "ultra-1")
	if err != nil || rec == nil || !rec.IsActivePause() || rec.PendingVerify {
		t.Fatalf("expected active confirmed auto-pause record, got %+v err=%v", rec, err)
	}
	expectedRecover := resetAt.Add(quota.AUTO_REFRESH_RESET_GRACE).UnixMilli()
	if rec.ReasonWindow != "monthly" || rec.UsedPercent != 100 || rec.ThresholdPercent != 99 ||
		rec.ResetAtMS != resetAt.UnixMilli() || rec.RecoverAtMS != expectedRecover {
		t.Fatalf("unexpected google-ultra pause record: %+v", rec)
	}

	fixture.mu.Lock()
	reads := fixture.usageReads["ultra-1"]
	disabled, _ := fixture.files[0]["disabled"].(bool)
	fixture.mu.Unlock()
	if reads != 1 || !disabled {
		t.Fatalf("reads=%d disabled=%v, want 1 and true", reads, disabled)
	}

	// Before the monthly reset passes, an auto-refresh round must keep the credential paused.
	now = resetAt.Add(-time.Minute)
	if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.AutoResumed != 0 {
		t.Fatalf("early round = %+v err=%v, want no auto-resume before reset", round, err)
	}

	// Once the monthly reset + 60s grace passes, OMC automatically re-enables the credential.
	now = resetAt.Add(quota.AUTO_REFRESH_RESET_GRACE)
	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.AutoResumed != 1 {
		t.Fatalf("recovery round = %+v err=%v, want AutoResumed=1", round, err)
	}
	if after, err := handler.repo.GetQuotaAutoPause(ctx, "ultra-1"); err != nil || after != nil {
		t.Fatalf("expected pause row cleared after monthly auto-resume, got %+v err=%v", after, err)
	}
	fixture.mu.Lock()
	disabledAfter, _ := fixture.files[0]["disabled"].(bool)
	fixture.mu.Unlock()
	if disabledAfter {
		t.Fatal("google-ultra credential stayed disabled after monthly reset")
	}
}
