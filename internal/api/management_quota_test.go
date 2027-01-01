package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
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
)

func TestQuotaCapabilityRequiresCredentialAuditBeforeDownload(t *testing.T) {
	t.Parallel()
	var handler *Handler
	_, _, repo := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v8/management/credentials":
			io.WriteString(w, `{"files":[{"name":"copilot.json","auth_index":"copilot-fixture","type":"copilot"}]}`)
		case "/v8/management/credentials/download":
			t.Error("downloaded a credential without an audit attempt")
			w.WriteHeader(http.StatusForbidden)
		default:
			io.WriteString(w, `{}`)
		}
	}, func(h *Handler) { handler = h })
	if _, err := repo.SQL().Exec(`CREATE TRIGGER reject_quota_attempt BEFORE INSERT ON audit_events
		WHEN NEW.action = 'quota.refresh' AND NEW.target_type = 'quota' AND NEW.target_id = 'copilot-fixture' AND NEW.result = 'attempt'
		BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.operationsService().RefreshQuota(t.Context(), "copilot-fixture"); err == nil || err.Error() != auditWriteFailedCode {
		t.Fatalf("expected credential audit refusal, got %v", err)
	}
}

func TestCopilotQuotaAuditAndBackgroundExclusions(t *testing.T) {
	t.Parallel()
	var handler *Handler
	var repo *repository.Repository
	var downloads, upstreamCalls int
	client, baseURL, testRepo := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/credentials":
			io.WriteString(w, `{"files":[{"name":"copilot.json","auth_index":"copilot-fixture","type":"copilot","provider":"copilot","email":"dev@example.test"}]}`)
		case "/v8/management/credentials/download":
			downloads++
			events, err := repo.ListAuditEvents(context.Background(), 50)
			if err != nil {
				t.Error(err)
			}
			attempts := 0
			for _, event := range events {
				if event.Action == "quota.refresh" && event.TargetType == "quota" && event.TargetID == "copilot-fixture" && event.Result == "attempt" && event.Details["upstream_action"] == "quota_read" {
					attempts++
				}
			}
			if attempts < downloads {
				t.Errorf("downloaded Copilot credential #%d with only %d attempt audits", downloads, attempts)
			}
			io.WriteString(w, `{"type":"copilot","email":"dev@example.test","refresh_token":"private-github-token","access_token":"private-inference"}`)
		case "/v8/management/requests/api-call":
			upstreamCalls++
			io.WriteString(w, `{"status_code":200,"body":{"quota_snapshots":{"premium_interactions":{"percent_remaining":5.7,"quota_remaining":1150.9,"entitlement":20000}}}}`)
		default:
			io.WriteString(w, `{}`)
		}
	}, func(h *Handler) { handler = h })
	repo = testRepo

	// 1. Background auto-refresh must skip Copilot completely.
	if _, err := handler.runQuotaAutoRefreshRound(t.Context()); err != nil {
		t.Fatal(err)
	}
	if downloads != 0 || upstreamCalls != 0 {
		t.Fatalf("auto-refresh touched Copilot: downloads=%d upstream=%d", downloads, upstreamCalls)
	}

	// 2. Post-verify quota refresh must skip Copilot completely.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/management/auth-files/verify", nil)
	handler.refreshQuotaAfterVerify(req, handler.testAuthFileForCopilot(), time.Second)
	if downloads != 0 || upstreamCalls != 0 {
		t.Fatalf("post-verify touched Copilot: downloads=%d upstream=%d", downloads, upstreamCalls)
	}

	// 3. HTTP single refresh and batch refresh audit attempt before download and outcome after.
	for _, body := range []string{`{"auth_index":"copilot-fixture"}`, `{"auth_indexes":["copilot-fixture"]}`} {
		resp, err := client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || strings.Contains(string(raw), "private-") {
			t.Fatalf("unexpected Copilot HTTP refresh response: %d %s", resp.StatusCode, raw)
		}
	}

	// 4. Capability refresh audits both attempt and outcome with source=capability.
	if _, err := handler.operationsService().RefreshQuota(t.Context(), "copilot-fixture"); err != nil {
		t.Fatalf("capability RefreshQuota failed: %v", err)
	}

	events, err := repo.ListAuditEvents(t.Context(), 50)
	if err != nil {
		t.Fatal(err)
	}
	attempts, successes, capabilitySuccess := 0, 0, 0
	for _, event := range events {
		if event.Action != "quota.refresh" || event.TargetType != "quota" || event.TargetID != "copilot-fixture" {
			continue
		}
		if event.Result == "attempt" && event.Details["provider"] == "copilot" && event.Details["upstream_action"] == "quota_read" {
			attempts++
		}
		if event.Result == "success" {
			successes++
			if event.Details["source"] == "capability" {
				capabilitySuccess++
			}
		}
	}
	if downloads != 3 || upstreamCalls != 3 || attempts != 3 || successes != 3 || capabilitySuccess != 1 {
		t.Fatalf("downloads=%d upstream=%d attempts=%d successes=%d capSuccess=%d", downloads, upstreamCalls, attempts, successes, capabilitySuccess)
	}
}

func (h *Handler) testAuthFileForCopilot() management.AuthFile {
	return management.AuthFile{Name: "copilot.json", AuthIndex: "copilot-fixture", Type: "copilot", Provider: "copilot"}
}

func TestCredentialQuotaOutcomeAuditFailureWithholdsResponse(t *testing.T) {
	t.Parallel()
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/credentials":
			io.WriteString(w, `{"files":[{"name":"copilot.json","auth_index":"copilot-fixture","type":"copilot","provider":"copilot"}]}`)
		case "/v8/management/credentials/download":
			io.WriteString(w, `{"type":"copilot","refresh_token":"private-github-token"}`)
		case "/v8/management/requests/api-call":
			io.WriteString(w, `{"status_code":200,"body":{"quota_snapshots":{"premium_interactions":{"percent_remaining":5.7,"quota_remaining":1150.9,"entitlement":20000}}}}`)
		default:
			io.WriteString(w, `{}`)
		}
	}, func(h *Handler) { handler = h })

	// Permit the pre-read attempt audit, but fail every outcome audit write.
	if _, err := repo.SQL().Exec(`CREATE TRIGGER reject_quota_outcome BEFORE INSERT ON audit_events
		WHEN NEW.action = 'quota.refresh' AND NEW.target_type = 'quota' AND NEW.target_id = 'copilot-fixture' AND NEW.result IN ('success', 'failure')
		BEGIN SELECT RAISE(ABORT, 'outcome audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}

	// 1. HTTP single refresh withholds quota body and returns 500 audit_write_failed.
	resp, err := client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"copilot-fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(raw), auditWriteFailedCode) || strings.Contains(string(raw), "1150.9") || strings.Contains(string(raw), "copilot_premium") {
		t.Fatalf("single refresh leaked unaudited reading: status=%d body=%s", resp.StatusCode, raw)
	}

	// 2. HTTP batch JSON refresh withholds quota body and returns 500 audit_write_failed.
	resp, err = client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_indexes":["copilot-fixture"]}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(raw), auditWriteFailedCode) || strings.Contains(string(raw), "1150.9") || strings.Contains(string(raw), "copilot_premium") {
		t.Fatalf("batch JSON refresh leaked unaudited reading: status=%d body=%s", resp.StatusCode, raw)
	}

	// 3. HTTP batch SSE refresh omits the quota/done frames and emits an error frame.
	sseReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, baseURL+"/omc/api/v1/management/quota/refresh", bytes.NewBufferString(`{"auth_indexes":["copilot-fixture"]}`))
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("Content-Type", "application/json")
	sseReq.Header.Set("Accept", "text/event-stream")
	resp, err = client.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	bodyStr := string(raw)
	if !strings.Contains(bodyStr, "event: error") || !strings.Contains(bodyStr, auditWriteFailedCode) || strings.Contains(bodyStr, "event: quota") || strings.Contains(bodyStr, "event: done") || strings.Contains(bodyStr, "1150.9") {
		t.Fatalf("batch SSE refresh leaked unaudited reading: status=%d body=%s", resp.StatusCode, bodyStr)
	}

	// 4. Capability RefreshQuota returns audit_write_failed and withholds the reading.
	got, err := handler.operationsService().RefreshQuota(t.Context(), "copilot-fixture")
	if err == nil || err.Error() != auditWriteFailedCode || len(got.Windows) != 0 {
		t.Fatalf("capability RefreshQuota leaked unaudited reading: quota=%+v err=%v", got, err)
	}

	// None of the unaudited readings may have been persisted to SQLite.
	snapshots, err := repo.GetLatestQuotaSnapshots(t.Context(), []string{"copilot-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 0 {
		t.Fatalf("unaudited reading persisted to snapshots: %+v", snapshots)
	}
}

func TestQuotaSnapshotOwnerFingerprintIsolationOnReplacement(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("copilot replacement with same auth_index and filename isolated by label", func(t *testing.T) {
		var mu sync.Mutex
		currentFile := `{"name":"copilot.json","auth_index":"shared-idx","type":"copilot","provider":"copilot","label":"alice"}`
		credentialBody := `{"type":"copilot","username":"alice","refresh_token":"private-alice"}`
		githubStatus := http.StatusOK
		githubBody := `{"login":"alice","quota_snapshots":{"premium_interactions":{"percent_remaining":25,"quota_remaining":25,"entitlement":100}}}`

		var handler *Handler
		client, baseURL, _ := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			mu.Lock()
			fileJSON, credJSON, status, body := currentFile, credentialBody, githubStatus, githubBody
			mu.Unlock()
			switch r.URL.Path {
			case "/v8/management/credentials":
				io.WriteString(w, `{"files":[`+fileJSON+`]}`)
			case "/v8/management/credentials/download":
				io.WriteString(w, credJSON)
			case "/v8/management/requests/api-call":
				fmt.Fprintf(w, `{"status_code":%d,"body":%s}`, status, body)
			default:
				io.WriteString(w, `{}`)
			}
		}, func(h *Handler) { handler = h })

		// 1. Refresh Alice so her snapshot is persisted with her Copilot label fingerprint.
		resp, err := client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"shared-idx"}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("alice refresh status=%d", resp.StatusCode)
		}

		// 2. Replace the same auth_index and filename with Bob (different Label, no email/account).
		mu.Lock()
		currentFile = `{"name":"copilot.json","auth_index":"shared-idx","type":"copilot","provider":"copilot","label":"bob"}`
		credentialBody = `{"type":"copilot","username":"bob","refresh_token":"private-bob"}`
		mu.Unlock()

		// Overview must not expose Alice's windows or status on Bob.
		overviewResp, overviewRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/quota")
		if overviewResp.StatusCode != http.StatusOK {
			t.Fatalf("overview status=%d body=%s", overviewResp.StatusCode, overviewRaw)
		}
		var overview struct {
			Quotas []QuotaItemDTO `json:"quotas"`
		}
		if err := json.Unmarshal(overviewRaw, &overview); err != nil || len(overview.Quotas) != 1 {
			t.Fatalf("decode overview: %v %s", err, overviewRaw)
		}
		if overview.Quotas[0].Status != "idle" || len(overview.Quotas[0].Windows) != 0 {
			t.Fatalf("overview leaked previous owner snapshot onto replacement: %+v", overview.Quotas[0])
		}

		// Detail and history must not expose Alice's snapshot or history on Bob.
		detailResp, detailRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/quota/shared-idx")
		if detailResp.StatusCode != http.StatusOK {
			t.Fatalf("detail status=%d body=%s", detailResp.StatusCode, detailRaw)
		}
		var detail CredentialQuotaDetailResponseDTO
		if err := json.Unmarshal(detailRaw, &detail); err != nil {
			t.Fatalf("decode detail: %v %s", err, detailRaw)
		}
		if detail.Quota.Status != "idle" || len(detail.Quota.Windows) != 0 || len(detail.History) != 0 {
			t.Fatalf("detail leaked previous owner snapshot/history: %+v", detail)
		}

		// Trends must not surface Alice's windows under Bob.
		trends, err := handler.readTrendsQuota(ctx, nil, []string{"shared-idx"}, handler.now().UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		if len(trends.Items) != 1 || len(trends.Items[0].Windows) != 0 || trends.Items[0].ObservedAtMS != 0 {
			t.Fatalf("trends leaked previous owner snapshot: %+v", trends.Items)
		}

		// Disabled refresh on Bob must not carry Alice's windows.
		mu.Lock()
		currentFile = `{"name":"copilot.json","auth_index":"shared-idx","type":"copilot","provider":"copilot","label":"bob","disabled":true}`
		mu.Unlock()
		resp, err = client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"shared-idx"}`))
		if err != nil {
			t.Fatal(err)
		}
		var disabledOut QuotaSingleRefreshResponseDTO
		err = json.NewDecoder(resp.Body).Decode(&disabledOut)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || disabledOut.Quota == nil || len(disabledOut.Quota.Windows) != 0 || disabledOut.Quota.Status != "idle" {
			t.Fatalf("disabled refresh carried previous owner windows: status=%d quota=%+v err=%v", resp.StatusCode, disabledOut.Quota, err)
		}

		// Failed refresh on enabled Bob must return status=error with no windows (not stale with Alice's windows).
		mu.Lock()
		currentFile = `{"name":"copilot.json","auth_index":"shared-idx","type":"copilot","provider":"copilot","label":"bob"}`
		githubStatus = http.StatusBadGateway
		githubBody = `{"message":"upstream down"}`
		mu.Unlock()
		resp, err = client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"shared-idx"}`))
		if err != nil {
			t.Fatal(err)
		}
		var failedOut QuotaSingleRefreshResponseDTO
		err = json.NewDecoder(resp.Body).Decode(&failedOut)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || failedOut.Quota == nil || failedOut.Quota.Status != "error" || len(failedOut.Quota.Windows) != 0 {
			t.Fatalf("failed refresh fell back to previous owner windows: status=%d quota=%+v err=%v", resp.StatusCode, failedOut.Quota, err)
		}
	})

	t.Run("meta replacement with same auth_index isolated across overview, detail, and refresh fallback", func(t *testing.T) {
		var mu sync.Mutex
		currentFile := `{"name":"meta.json","auth_index":"shared-meta","type":"meta","provider":"meta","email":"alice@example.test"}`
		credentialBody := `{"type":"meta","email":"alice@example.test","dca_token":"dca:alice-token"}`
		metaStatus := http.StatusOK
		metaBody := `{"subs_tier_name":"Muse Pro","is_subs_active":true,"subs_usage":{"window":{"used_percent":40,"window_duration_mins":300},"weekly":{"used_percent":20}}}`

		client, baseURL, _ := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			mu.Lock()
			fileJSON, credJSON, status, body := currentFile, credentialBody, metaStatus, metaBody
			mu.Unlock()
			switch r.URL.Path {
			case "/v8/management/credentials":
				io.WriteString(w, `{"files":[`+fileJSON+`]}`)
			case "/v8/management/credentials/download":
				io.WriteString(w, credJSON)
			case "/v8/management/requests/api-call":
				fmt.Fprintf(w, `{"status_code":%d,"body":%s}`, status, body)
			default:
				io.WriteString(w, `{}`)
			}
		})

		resp, err := client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"shared-meta"}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("meta alice refresh status=%d", resp.StatusCode)
		}

		// Replace with Bob's Meta credential at the same auth_index and fail Bob's upstream refresh.
		mu.Lock()
		currentFile = `{"name":"meta.json","auth_index":"shared-meta","type":"meta","provider":"meta","email":"bob@example.test"}`
		credentialBody = `{"type":"meta","email":"bob@example.test","dca_token":"dca:bob-token"}`
		metaStatus = http.StatusBadGateway
		metaBody = `{"message":"temporary failure"}`
		mu.Unlock()

		overviewResp, overviewRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/quota")
		if overviewResp.StatusCode != http.StatusOK || strings.Contains(string(overviewRaw), "Muse Pro") {
			t.Fatalf("meta overview leaked old owner snapshot: status=%d body=%s", overviewResp.StatusCode, overviewRaw)
		}
		detailResp, detailRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/quota/shared-meta")
		var detail CredentialQuotaDetailResponseDTO
		if err := json.Unmarshal(detailRaw, &detail); err != nil || detailResp.StatusCode != http.StatusOK || len(detail.Quota.Windows) != 0 || len(detail.History) != 0 {
			t.Fatalf("meta detail leaked old owner snapshot: status=%d detail=%+v err=%v", detailResp.StatusCode, detail, err)
		}
		resp, err = client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"shared-meta"}`))
		if err != nil {
			t.Fatal(err)
		}
		var failedOut QuotaSingleRefreshResponseDTO
		err = json.NewDecoder(resp.Body).Decode(&failedOut)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || failedOut.Quota == nil || failedOut.Quota.Status != "error" || len(failedOut.Quota.Windows) != 0 {
			t.Fatalf("meta failed refresh carried old owner windows: status=%d quota=%+v err=%v", resp.StatusCode, failedOut.Quota, err)
		}
	})
}

func TestMetaOutcomeAuditFailureDefersCooldownClearAndSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	recoverAt := now.Add(30 * time.Minute)

	var resetCalls int
	var resetMu sync.Mutex
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/credentials":
			io.WriteString(w, `{"files":[{"name":"meta-cooldown.json","auth_index":"meta-cool","type":"meta","provider":"meta","email":"owner@example.test","status":"error","unavailable":true}]}`)
		case "/v8/management/credentials/download":
			io.WriteString(w, `{"type":"meta","email":"owner@example.test","dca_token":"dca:cool-fixture"}`)
		case "/v8/management/requests/api-call":
			io.WriteString(w, `{"status_code":200,"body":{"subs_tier_name":"Muse Pro","is_subs_active":true,"subs_usage":{"window":{"used_percent":10,"window_duration_mins":300},"weekly":{"used_percent":15}}}}`)
		case "/v8/management/routing/cooldown/reset":
			resetMu.Lock()
			resetCalls++
			resetMu.Unlock()
			io.WriteString(w, `{"status":"ok"}`)
		default:
			io.WriteString(w, `{}`)
		}
	}, func(h *Handler) { handler = h })

	// Seed credential-scoped cooldown evidence for meta-cool.
	credQuota := fmt.Sprintf(`{"timestamp":%q,"auth_index":"meta-cool","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":2}}}`,
		now.Format(time.RFC3339), recoverAt.Format(time.RFC3339))
	if err := repo.CaptureErrorEvent(ctx, "default", credQuota, now); err != nil {
		t.Fatal(err)
	}

	// Block outcome audit writes while allowing attempt audit writes.
	if _, err := repo.SQL().Exec(`CREATE TRIGGER reject_meta_cool_outcome BEFORE INSERT ON audit_events
		WHEN NEW.action = 'quota.refresh' AND NEW.target_type = 'quota' AND NEW.target_id = 'meta-cool' AND NEW.result IN ('success', 'failure')
		BEGIN SELECT RAISE(ABORT, 'outcome audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}

	// 1. HTTP single refresh must fail closed without clearing CPA cooldown, local evidence, or persisting snapshot.
	resp, err := client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"meta-cool"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("single refresh status=%d, want 500", resp.StatusCode)
	}

	// 2. HTTP batch refresh must fail closed without clearing cooldown or persisting snapshot.
	resp, err = client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_indexes":["meta-cool"]}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("batch refresh status=%d, want 500", resp.StatusCode)
	}

	// 3. Capability RefreshQuota must fail closed without clearing cooldown or persisting snapshot.
	if _, err := handler.operationsService().RefreshQuota(ctx, "meta-cool"); err == nil || err.Error() != auditWriteFailedCode {
		t.Fatalf("capability RefreshQuota err=%v, want %s", err, auditWriteFailedCode)
	}

	// 4. Warmup refreshWarmupQuota must fail closed without clearing cooldown or persisting snapshot.
	mgmtClient, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	metaFile := management.AuthFile{Name: "meta-cooldown.json", AuthIndex: "meta-cool", Type: "meta", Provider: "meta", Email: "owner@example.test", Status: "error", Unavailable: true}
	if outcome := handler.refreshWarmupQuota(ctx, mgmtClient, metaFile); outcome != warmupQuotaFailed {
		t.Fatalf("warmup refresh outcome=%v, want warmupQuotaFailed", outcome)
	}

	// 5. Post-verify refreshQuotaAfterVerify must skip persisting Meta snapshot when outcome audit fails.
	verifyReq := httptest.NewRequest(http.MethodPost, "/api/v1/management/auth-files/verify", nil)
	handler.refreshQuotaAfterVerify(verifyReq, metaFile, 2*time.Second)

	resetMu.Lock()
	callsDuringAuditFailure := resetCalls
	resetMu.Unlock()
	if callsDuringAuditFailure != 0 {
		t.Fatalf("ResetQuota called %d times while outcome audit failed, want 0", callsDuringAuditFailure)
	}
	hasEvidence, err := repo.HasCooldownEvidence(ctx, "meta-cool")
	if err != nil || !hasEvidence {
		t.Fatalf("local cooldown evidence lost despite outcome audit failure: hasEvidence=%t err=%v", hasEvidence, err)
	}
	snapshots, err := repo.GetLatestQuotaSnapshots(ctx, []string{"meta-cool"})
	if err != nil || len(snapshots) != 0 {
		t.Fatalf("unaudited Meta snapshot persisted: snapshots=%+v err=%v", snapshots, err)
	}

	// Once outcome audits recover, refresh clears cooldown, wipes local evidence, and persists the snapshot.
	if _, err := repo.SQL().Exec(`DROP TRIGGER reject_meta_cool_outcome`); err != nil {
		t.Fatal(err)
	}
	resp, err = client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"meta-cool"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("recovered refresh status=%d, want 200", resp.StatusCode)
	}
	resetMu.Lock()
	callsAfterRecovery := resetCalls
	resetMu.Unlock()
	if callsAfterRecovery != 1 {
		t.Fatalf("ResetQuota calls after audit recovery = %d, want 1", callsAfterRecovery)
	}
	hasEvidence, err = repo.HasCooldownEvidence(ctx, "meta-cool")
	if err != nil || hasEvidence {
		t.Fatalf("cooldown evidence not cleared after audited recovery: hasEvidence=%t err=%v", hasEvidence, err)
	}
	snapshots, err = repo.GetLatestQuotaSnapshots(ctx, []string{"meta-cool"})
	if err != nil || len(snapshots) != 1 {
		t.Fatalf("expected 1 persisted snapshot after audit recovery, got %+v err=%v", snapshots, err)
	}
}

func TestPluginHostedCopilotAutoRefreshAndVerifyWithoutDownload(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	var pluginCalls, downloadCalls, apiCalls, resetCalls int
	var mu sync.Mutex
	pluginPayload := `{"groups":[{"displayName":"Group A","buckets":[{"bucketId":"a","displayName":"Monthly","window":"monthly","remainingFraction":0}]},{"displayName":"Group B","buckets":[{"bucketId":"b","displayName":"Monthly","window":"monthly","remainingFraction":0.8}]}]}`
	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v8/management/credentials":
			io.WriteString(w, `{"files":[{"name":"copilot-plugin.json","auth_index":"copilot-plugin","type":"copilot","provider":"copilot","runtime_only":true,"supports_quota":true,"quota_plugin_id":"copilot-quota-plugin"}]}`)
		case r.URL.Path == "/v8/management/credentials/download":
			mu.Lock()
			downloadCalls++
			mu.Unlock()
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/v8/management/requests/api-call":
			mu.Lock()
			apiCalls++
			mu.Unlock()
			w.WriteHeader(http.StatusForbidden)
		case r.URL.Path == "/v8/management/routing/cooldown/reset":
			mu.Lock()
			resetCalls++
			mu.Unlock()
			io.WriteString(w, `{"status":"ok"}`)
		case r.URL.Path == "/v8/management/plugins/copilot-quota-plugin/quota":
			mu.Lock()
			pluginCalls++
			payload := pluginPayload
			mu.Unlock()
			io.WriteString(w, payload)
		default:
			io.WriteString(w, `{}`)
		}
	}, func(h *Handler) { handler = h })

	// Seed credential-wide cooldown evidence to confirm that plugin-hosted
	// Copilot refreshes evaluate multi-group pools independently (Group A 0%,
	// Group B 80% -> warning) while never triggering automatic CPA cooldown clears.
	now := handler.now().UTC()
	credCooldown := fmt.Sprintf(`{"timestamp":%q,"auth_index":"copilot-plugin","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":2}}}`,
		now.Format(time.RFC3339), now.Add(10*time.Minute).Format(time.RFC3339))
	if err := repo.CaptureErrorEvent(ctx, "default", credCooldown, now); err != nil {
		t.Fatal(err)
	}

	// 1. Background auto-refresh reads plugin-hosted Copilot via CPA plugin endpoint.
	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if round.Refreshed != 1 {
		t.Fatalf("expected plugin-hosted Copilot to auto-refresh, got round=%+v", round)
	}

	// 2. Manual HTTP refresh uses plugin endpoint without credential-download audit.
	resp, err := client.Post(baseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"copilot-plugin"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("plugin-hosted Copilot HTTP refresh status=%d", resp.StatusCode)
	}

	// 3. Post-verify refresh also uses plugin endpoint for plugin-hosted Copilot.
	verifyReq := httptest.NewRequest(http.MethodPost, "/api/v1/management/auth-files/verify", nil)
	handler.refreshQuotaAfterVerify(verifyReq, management.AuthFile{
		Name: "copilot-plugin.json", AuthIndex: "copilot-plugin", Type: "copilot", Provider: "copilot",
		RuntimeOnly: true, SupportsQuota: true, QuotaPluginID: "copilot-quota-plugin",
	}, 2*time.Second)

	mu.Lock()
	gotPlugin, gotDownloads, gotAPI, gotResets := pluginCalls, downloadCalls, apiCalls, resetCalls
	mu.Unlock()
	if gotPlugin != 3 || gotDownloads != 0 || gotAPI != 0 || gotResets != 0 {
		t.Fatalf("pluginCalls=%d downloadCalls=%d apiCalls=%d resetCalls=%d, want 3/0/0/0", gotPlugin, gotDownloads, gotAPI, gotResets)
	}
	hasCopilotCooldown, err := repo.HasCooldownEvidence(ctx, "copilot-plugin")
	if err != nil || !hasCopilotCooldown {
		t.Fatalf("expected plugin-hosted Copilot cooldown evidence to stay intact without automatic clear: hasEvidence=%t err=%v", hasCopilotCooldown, err)
	}

	// Verify stored snapshot readback preserves independent_pools warning status
	// with only Group A marked exhausted (after clearing local test cooldown evidence).
	if err := repo.ClearCooldownEvidence(ctx, "copilot-plugin"); err != nil {
		t.Fatal(err)
	}
	overviewResp, overviewBody := getJSON(t, client, baseURL+"/omc/api/v1/management/quota")
	if overviewResp.StatusCode != http.StatusOK {
		t.Fatalf("quota overview status=%d body=%s", overviewResp.StatusCode, overviewBody)
	}
	var overview struct {
		Quotas []struct {
			AuthIndex      string   `json:"auth_index"`
			Status         string   `json:"status"`
			ExhaustedPools []string `json:"exhausted_pools"`
		} `json:"quotas"`
	}
	if err := json.Unmarshal(overviewBody, &overview); err != nil {
		t.Fatal(err)
	}
	if len(overview.Quotas) != 1 || overview.Quotas[0].Status != "warning" || !slices.Equal(overview.Quotas[0].ExhaustedPools, []string{"Group A"}) {
		t.Fatalf("expected stored plugin Copilot snapshot to evaluate as warning with ExhaustedPools=[Group A], got %+v", overview.Quotas)
	}

	events, err := repo.ListAuditEvents(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Action == "quota.refresh" && event.TargetID == "copilot-plugin" && event.Details["upstream_action"] == "quota_read" {
			t.Fatalf("plugin-hosted Copilot must not emit credential-download audit: %+v", event)
		}
	}

	// 4. Bare SupportsQuota=true or declarative-only QuotaProbe on Copilot (no
	// QuotaProvider/QuotaPluginID) stays on the audited built-in path and off auto-refresh.
	for _, builtInCopilot := range []management.AuthFile{
		{Name: "copilot.json", AuthIndex: "copilot-bare", Type: "copilot", Provider: "copilot", SupportsQuota: true},
		{Name: "copilot.json", AuthIndex: "copilot-probe", Type: "copilot", Provider: "copilot", SupportsQuota: true, QuotaProbe: json.RawMessage(`{"kind":"declarative"}`)},
	} {
		if action := quotaCredentialActionForFile(builtInCopilot); action == "" {
			t.Fatalf("built-in Copilot %q must remain gated by credential-download audit", builtInCopilot.AuthIndex)
		}
		if quota.IsAutoRefreshFile(builtInCopilot) {
			t.Fatalf("built-in Copilot %q must stay excluded from auto-refresh", builtInCopilot.AuthIndex)
		}
	}

	// 5. Copilot identity fingerprint keeps 4-field stability when Label is empty
	// and isolates replacements whenever Label is present or changes.
	_, bareCopilotID := credentialAutoPauseIdentity(management.AuthFile{ID: "same-id", Type: "copilot", Provider: "copilot"})
	_, bareCodexID := credentialAutoPauseIdentity(management.AuthFile{ID: "same-id", Type: "codex", Provider: "codex"})
	_, aliceCopilotID := credentialAutoPauseIdentity(management.AuthFile{ID: "same-id", Type: "copilot", Provider: "copilot", Label: "octoalice"})
	_, bobCopilotID := credentialAutoPauseIdentity(management.AuthFile{ID: "same-id", Type: "copilot", Provider: "copilot", Label: "octobob"})
	if bareCopilotID == "" || bareCopilotID != bareCodexID {
		t.Fatalf("empty-label Copilot fingerprint must match 4-field legacy fingerprint: copilot=%q codex=%q", bareCopilotID, bareCodexID)
	}
	if aliceCopilotID == bareCopilotID || aliceCopilotID == bobCopilotID {
		t.Fatalf("labeled Copilot fingerprints must distinguish empty and different labels: bare=%q alice=%q bob=%q", bareCopilotID, aliceCopilotID, bobCopilotID)
	}

	// 6. Plugin quota read re-verifies live CPA credential identity before
	// returning or persisting a snapshot; if auth_index was swapped during
	// fetchPluginQuota, the reading fails closed with 0 persisted snapshots.
	t.Run("plugin quota read withholds snapshot when auth_index is replaced during fetch", func(t *testing.T) {
		var swapMu sync.Mutex
		liveLabel := "octoalice"
		swapDuringFetch := true
		swapClient, swapBaseURL, swapRepo := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/credentials":
				swapMu.Lock()
				label := liveLabel
				swapMu.Unlock()
				fmt.Fprintf(w, `{"files":[{"name":"copilot-plugin.json","auth_index":"copilot-swap","type":"copilot","provider":"copilot","label":%q,"runtime_only":true,"supports_quota":true,"quota_plugin_id":"copilot-quota-plugin"}]}`, label)
			case "/v8/management/plugins/copilot-quota-plugin/quota":
				swapMu.Lock()
				if swapDuringFetch {
					liveLabel = "octobob"
				}
				swapMu.Unlock()
				io.WriteString(w, `{"groups":[{"displayName":"Alpha · Fast","buckets":[{"bucketId":"a","displayName":"Monthly","window":"monthly","remainingFraction":0}]},{"displayName":"Alpha · Slow","buckets":[{"bucketId":"b","displayName":"Monthly","window":"monthly","remainingFraction":0.8}]}]}`)
			default:
				io.WriteString(w, `{}`)
			}
		})

		resp, err := swapClient.Post(swapBaseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"copilot-swap"}`))
		if err != nil {
			t.Fatal(err)
		}
		var swappedReading QuotaSingleRefreshResponseDTO
		_ = json.NewDecoder(resp.Body).Decode(&swappedReading)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || swappedReading.Quota == nil || swappedReading.Quota.Status != "error" || len(swappedReading.Quota.Windows) != 0 || !strings.Contains(swappedReading.Quota.Error, "plugin quota credential changed during refresh") {
			t.Fatalf("expected swapped plugin refresh to withhold reading, code=%d reading=%+v", resp.StatusCode, swappedReading.Quota)
		}
		snaps, err := swapRepo.GetLatestQuotaSnapshots(ctx, []string{"copilot-swap"})
		if err != nil || len(snaps) != 0 {
			t.Fatalf("expected 0 snapshots persisted for swapped plugin read, got %+v err=%v", snaps, err)
		}

		// Control case: no swap during fetch -> succeeds and persists snapshot.
		swapMu.Lock()
		swapDuringFetch = false
		swapMu.Unlock()
		okResp, err := swapClient.Post(swapBaseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"copilot-swap"}`))
		if err != nil {
			t.Fatal(err)
		}
		var okReading QuotaSingleRefreshResponseDTO
		_ = json.NewDecoder(okResp.Body).Decode(&okReading)
		okResp.Body.Close()
		if okResp.StatusCode != http.StatusOK || okReading.Quota == nil || okReading.Quota.Status != "warning" || !slices.Equal(okReading.Quota.ExhaustedPools, []string{"Alpha · Fast"}) {
			t.Fatalf("control plugin refresh failed: code=%d reading=%+v", okResp.StatusCode, okReading.Quota)
		}
		snaps, err = swapRepo.GetLatestQuotaSnapshots(ctx, []string{"copilot-swap"})
		if err != nil || len(snaps) != 1 {
			t.Fatalf("expected 1 snapshot persisted on unchanged control read, got %+v err=%v", snaps, err)
		}
	})

	// 7. Copilot with QuotaProvider hint (no QuotaPluginID) resolves dynamically
	// against CPA's live plugin catalog across manual refresh and auto-refresh:
	//   - unmatched hint (even with QuotaProbe): audited built-in manual read succeeds,
	//     automatic refresh refuses with 0 token downloads;
	//   - transient /v8/management/plugins 500: both manual & auto fail closed with 0 downloads;
	//   - matching registered quota plugin: uses plugin endpoint with 0 downloads & no download audit.
	t.Run("copilot quota_provider hint resolves live plugin catalog across manual and auto refresh", func(t *testing.T) {
		var mu sync.Mutex
		pluginMode := "empty" // "empty" | "error" | "matched"
		downloads := 0
		pluginQuotaCalls := 0
		cpaServer := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/credentials":
				io.WriteString(w, `{"files":[{"name":"copilot-hint.json","auth_index":"copilot-hint","type":"copilot","provider":"copilot","label":"octoalice","supports_quota":true,"quota_provider":"copilot","quota_probe":{"kind":"declarative"}}]}`)
			case "/v8/management/plugins":
				mu.Lock()
				mode := pluginMode
				mu.Unlock()
				switch mode {
				case "error":
					w.WriteHeader(http.StatusInternalServerError)
					io.WriteString(w, `{"error":"plugins unavailable","internal_path":"/srv/private/plugins/config.yaml"}`)
				case "matched":
					io.WriteString(w, `{"plugins":[{"id":"copilot-quota-plugin","registered":true,"enabled":true,"supports_quota":true,"quota_provider":"copilot"}]}`)
				default:
					io.WriteString(w, `{"plugins":[]}`)
				}
			case "/v8/management/plugins/copilot-quota-plugin/quota":
				mu.Lock()
				pluginQuotaCalls++
				mu.Unlock()
				io.WriteString(w, `{"groups":[{"displayName":"Copilot","buckets":[{"bucketId":"premium","displayName":"Premium","window":"monthly","remainingFraction":0.6}]}]}`)
			case "/v8/management/credentials/download":
				mu.Lock()
				downloads++
				mu.Unlock()
				io.WriteString(w, `{"type":"copilot","username":"octoalice","refresh_token":"private-github"}`)
			case "/v8/management/requests/api-call":
				io.WriteString(w, `{"status_code":200,"body":{"login":"octoalice","copilot_plan":"pro","quota_snapshots":{"premium_interactions":{"percent_remaining":70}}}}`)
			default:
				io.WriteString(w, `{}`)
			}
		}))
		t.Cleanup(cpaServer.Close)

		fixture := newProviderTestFixture(t)
		handler := fixture.handler
		pointPlaygroundAt(t, handler, cpaServer.URL)
		mgmtClient, err := handler.capabilityClient(ctx)
		if err != nil {
			t.Fatal(err)
		}
		hintFile := management.AuthFile{
			Name: "copilot-hint.json", AuthIndex: "copilot-hint", Type: "copilot", Provider: "copilot",
			Label: "octoalice", SupportsQuota: true, QuotaProvider: "copilot", QuotaProbe: json.RawMessage(`{"kind":"declarative"}`),
		}

		// (a) Unmatched hint: auto-refresh refuses with 0 downloads; manual refresh
		// writes fail-closed credential-read attempt+outcome audits and succeeds via built-in reader.
		if _, err := handler.refreshAutomaticQuotaReading(ctx, handler.newQuotaService(mgmtClient), hintFile, nil); err == nil {
			t.Fatal("expected auto-refresh to refuse Copilot with unmatched quota_provider hint")
		}
		if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.Refreshed != 0 {
			t.Fatalf("expected auto-refresh round to skip unmatched Copilot hint, round=%+v err=%v", round, err)
		}
		mu.Lock()
		gotDownloads := downloads
		mu.Unlock()
		if gotDownloads != 0 {
			t.Fatalf("auto-refresh downloaded token on unmatched Copilot hint: %d", gotDownloads)
		}

		req := httptest.NewRequest(http.MethodPost, "/api/management/quota/refresh", bytes.NewBufferString(`{"auth_index":"copilot-hint"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.refreshCredentialQuota(rec, req)
		var manualResp QuotaSingleRefreshResponseDTO
		_ = json.Unmarshal(rec.Body.Bytes(), &manualResp)
		if rec.Code != http.StatusOK || manualResp.Quota == nil || manualResp.Quota.Status != "healthy" || len(manualResp.Quota.Windows) != 1 || manualResp.Quota.Windows[0].ID != "copilot_premium" {
			t.Fatalf("expected manual refresh of unmatched Copilot hint to succeed via audited built-in reader, code=%d body=%s", rec.Code, rec.Body.String())
		}
		events, err := handler.repo.ListAuditEvents(ctx, 50)
		if err != nil {
			t.Fatal(err)
		}
		sawAttempt, sawSuccess := false, false
		for _, ev := range events {
			if ev.Action == "quota.refresh" && ev.TargetID == "copilot-hint" {
				if ev.Result == "attempt" && ev.Details["upstream_action"] == "quota_read" {
					sawAttempt = true
				}
				if ev.Result == "success" {
					sawSuccess = true
				}
			}
		}
		if !sawAttempt || !sawSuccess {
			t.Fatalf("expected fail-closed quota_read attempt and success audits on manual fallback, events=%+v", events)
		}

		// (b) Transient /v8/management/plugins 500 with internal diagnostic body:
		//     fail closed with 0 downloads across auto-refresh, single refresh,
		//     batch JSON, and batch SSE without leaking raw upstream diagnostics
		//     into HTTP responses or persisted last_refresh.error.
		const secretDiagnostic = "/srv/private/plugins/config.yaml"
		mu.Lock()
		pluginMode = "error"
		downloads = 0
		mu.Unlock()
		if _, err := handler.refreshAutomaticQuotaReading(ctx, handler.newQuotaService(mgmtClient), hintFile, nil); err == nil {
			t.Fatal("expected auto-refresh to fail closed on transient plugins 500")
		} else if err.Error() != "failed to verify plugin quota route" || strings.Contains(err.Error(), secretDiagnostic) {
			t.Fatalf("auto-refresh error leaked raw upstream text: %q", err.Error())
		}

		// 1) Single refresh JSON
		errReq := httptest.NewRequest(http.MethodPost, "/api/management/quota/refresh", bytes.NewBufferString(`{"auth_index":"copilot-hint"}`))
		errReq.Header.Set("Content-Type", "application/json")
		errRec := httptest.NewRecorder()
		handler.refreshCredentialQuota(errRec, errReq)
		if strings.Contains(errRec.Body.String(), secretDiagnostic) {
			t.Fatalf("single refresh response leaked internal diagnostic: %s", errRec.Body.String())
		}
		var errResp QuotaSingleRefreshResponseDTO
		_ = json.Unmarshal(errRec.Body.Bytes(), &errResp)
		if errResp.Quota == nil || errResp.Quota.Error != "failed to verify plugin quota route" {
			t.Fatalf("single refresh must expose fixed public error, got %+v", errResp.Quota)
		}

		// 2) Batch JSON
		batchReq := httptest.NewRequest(http.MethodPost, "/api/management/quota/refresh", bytes.NewBufferString(`{"auth_indexes":["copilot-hint"]}`))
		batchReq.Header.Set("Content-Type", "application/json")
		batchRec := httptest.NewRecorder()
		handler.refreshCredentialQuota(batchRec, batchReq)
		if strings.Contains(batchRec.Body.String(), secretDiagnostic) {
			t.Fatalf("batch JSON response leaked internal diagnostic: %s", batchRec.Body.String())
		}
		var batchResp QuotaBatchRefreshResponseDTO
		_ = json.Unmarshal(batchRec.Body.Bytes(), &batchResp)
		if len(batchResp.Quotas) != 1 || batchResp.Quotas[0].Error != "failed to verify plugin quota route" {
			t.Fatalf("batch JSON must expose fixed public error, got %+v", batchResp.Quotas)
		}

		// 3) Batch SSE
		sseReq := httptest.NewRequest(http.MethodPost, "/api/management/quota/refresh", bytes.NewBufferString(`{"auth_indexes":["copilot-hint"]}`))
		sseReq.Header.Set("Content-Type", "application/json")
		sseReq.Header.Set("Accept", "text/event-stream")
		sseRec := httptest.NewRecorder()
		handler.refreshCredentialQuota(sseRec, sseReq)
		sseBody := sseRec.Body.String()
		if strings.Contains(sseBody, secretDiagnostic) || !strings.Contains(sseBody, `"error":"failed to verify plugin quota route"`) {
			t.Fatalf("batch SSE response leaked diagnostics or missed fixed error: %s", sseBody)
		}

		// Verify persisted last_refresh.error and overview DTO are equally sanitized and 0 downloads occurred.
		attempts, err := handler.repo.GetQuotaRefreshAttempts(ctx, []string{"copilot-hint"})
		if err != nil {
			t.Fatal(err)
		}
		if attempt, ok := attempts["copilot-hint"]; !ok || attempt.Error != "failed to verify plugin quota route" || strings.Contains(attempt.Error, secretDiagnostic) {
			t.Fatalf("persisted last_refresh.error must be fixed public message, got %+v", attempts)
		}
		overview, err := handler.buildQuotaOverview(ctx, mgmtClient)
		if err != nil {
			t.Fatal(err)
		}
		if len(overview.Quotas) != 1 || overview.Quotas[0].LastRefresh == nil || overview.Quotas[0].LastRefresh.Error != "failed to verify plugin quota route" {
			t.Fatalf("overview last_refresh.error must be fixed public message, got %+v", overview.Quotas)
		}
		mu.Lock()
		gotDownloads = downloads
		mu.Unlock()
		if gotDownloads != 0 {
			t.Fatalf("transient plugins 500 must perform 0 downloads, got %d", gotDownloads)
		}

		// (c) Matching registered quota plugin: routes through plugin endpoint with 0 downloads.
		mu.Lock()
		pluginMode = "matched"
		downloads = 0
		pluginQuotaCalls = 0
		mu.Unlock()
		matchReq := httptest.NewRequest(http.MethodPost, "/api/management/quota/refresh", bytes.NewBufferString(`{"auth_index":"copilot-hint"}`))
		matchReq.Header.Set("Content-Type", "application/json")
		matchRec := httptest.NewRecorder()
		handler.refreshCredentialQuota(matchRec, matchReq)
		var matchResp QuotaSingleRefreshResponseDTO
		_ = json.Unmarshal(matchRec.Body.Bytes(), &matchResp)
		mu.Lock()
		gotDownloads = downloads
		gotPluginCalls := pluginQuotaCalls
		mu.Unlock()
		if matchRec.Code != http.StatusOK || gotDownloads != 0 || gotPluginCalls != 1 || matchResp.Quota == nil || matchResp.Quota.Status != "healthy" {
			t.Fatalf("matched plugin Copilot hint must use plugin endpoint with 0 downloads: code=%d downloads=%d pluginCalls=%d reading=%+v", matchRec.Code, gotDownloads, gotPluginCalls, matchResp.Quota)
		}
	})

	// 8. Automatic cooldown release on eligible providers (e.g. Codex) must fail
	// closed when the pre-reset attempt audit cannot be written, without breaking
	// the quota reading itself.
	t.Run("automatic cooldown clear skips CPA reset when pre-write audit fails", func(t *testing.T) {
		var resetMu sync.Mutex
		codexResets := 0
		var codexHandler *Handler
		codexClient, codexBaseURL, codexRepo := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v8/management/credentials":
				io.WriteString(w, `{"files":[{"name":"codex.json","auth_index":"codex-cool","type":"codex","provider":"codex"}]}`)
			case "/v8/management/requests/api-call":
				io.WriteString(w, `{"status_code":200,"body":{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_at":1900000000}}}}`)
			case "/v8/management/routing/cooldown/reset":
				resetMu.Lock()
				codexResets++
				resetMu.Unlock()
				io.WriteString(w, `{"status":"ok"}`)
			default:
				io.WriteString(w, `{}`)
			}
		}, func(h *Handler) { codexHandler = h })

		cNow := codexHandler.now().UTC()
		cCooldown := fmt.Sprintf(`{"timestamp":%q,"auth_index":"codex-cool","auth_status":{"quota":{"exceeded":true,"reason":"credential_quota","next_recover_at":%q,"backoff_level":1}}}`,
			cNow.Format(time.RFC3339), cNow.Add(10*time.Minute).Format(time.RFC3339))
		if err := codexRepo.CaptureErrorEvent(ctx, "default", cCooldown, cNow); err != nil {
			t.Fatal(err)
		}
		if _, err := codexRepo.SQL().Exec(`CREATE TRIGGER reject_auto_cooldown_attempt BEFORE INSERT ON audit_events
			WHEN NEW.action = 'quota.clear_cooldown.automatic' AND NEW.target_id = 'codex-cool' AND NEW.result = 'attempt'
			BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
			t.Fatal(err)
		}

		resp, err := codexClient.Post(codexBaseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"codex-cool"}`))
		if err != nil {
			t.Fatal(err)
		}
		var readBody QuotaSingleRefreshResponseDTO
		_ = json.NewDecoder(resp.Body).Decode(&readBody)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || readBody.Quota == nil || len(readBody.Quota.Windows) == 0 {
			t.Fatalf("quota reading must still succeed when automatic cooldown audit fails: code=%d body=%+v", resp.StatusCode, readBody.Quota)
		}
		resetMu.Lock()
		gotBefore := codexResets
		resetMu.Unlock()
		if gotBefore != 0 {
			t.Fatalf("expected 0 CPA cooldown resets when pre-write audit failed, got %d", gotBefore)
		}
		hasEv, err := codexRepo.HasCooldownEvidence(ctx, "codex-cool")
		if err != nil || !hasEv {
			t.Fatalf("expected local cooldown evidence to remain intact when audit failed: hasEv=%t err=%v", hasEv, err)
		}

		// Dropping the trigger allows the next refresh to audit attempt+outcome and clear cooldown.
		if _, err := codexRepo.SQL().Exec(`DROP TRIGGER reject_auto_cooldown_attempt`); err != nil {
			t.Fatal(err)
		}
		resp2, err := codexClient.Post(codexBaseURL+"/omc/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"codex-cool"}`))
		if err != nil {
			t.Fatal(err)
		}
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("recovery refresh status=%d, want 200", resp2.StatusCode)
		}
		resetMu.Lock()
		gotAfter := codexResets
		resetMu.Unlock()
		if gotAfter != 1 {
			t.Fatalf("expected 1 CPA cooldown reset after audit recovered, got %d", gotAfter)
		}
		hasEv, err = codexRepo.HasCooldownEvidence(ctx, "codex-cool")
		if err != nil || hasEv {
			t.Fatalf("expected local cooldown evidence cleared after audited reset: hasEv=%t err=%v", hasEv, err)
		}
		auditEvents, err := codexRepo.ListAuditEvents(ctx, 20)
		if err != nil {
			t.Fatal(err)
		}
		var sawAttempt, sawSuccess bool
		for _, ev := range auditEvents {
			if ev.Action == "quota.clear_cooldown.automatic" && ev.TargetID == "codex-cool" {
				if ev.Result == "attempt" {
					sawAttempt = true
				}
				if ev.Result == "success" {
					sawSuccess = true
				}
			}
		}
		if !sawAttempt || !sawSuccess {
			t.Fatalf("expected both attempt and success audit events for automatic cooldown clear, attempt=%t success=%t", sawAttempt, sawSuccess)
		}
	})
}

func TestManagementQuotaEndpoints(t *testing.T) {
	t.Parallel()
	const managementKey = "management-secret"

	// Derive credit expiries from a single test-start instant so credit-1 stays
	// eligible and earlier than credit-2 regardless of the calendar date.
	now := time.Now().UTC().Truncate(time.Second)
	creditGrantedAt := now.Add(-24 * time.Hour).Unix()
	credit1ExpiresAt := now.Add(24 * time.Hour).Unix()
	credit2ExpiresAt := now.Add(48 * time.Hour).Unix()
	credit3ExpiresAt := now.Add(12 * time.Hour).Unix()

	var cpaResetCalledWith string
	var shouldFailReset bool
	var cpaApiCallCalledWith string
	var cpaConsumeMethod string
	var cpaConsumeHeader map[string]string
	var cpaConsumeBody string

	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")

		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{
				"files": [
					{
						"id": "file-1",
						"name": "codex-main.json",
						"auth_index": "codex-idx-1",
						"type": "codex",
						"provider": "codex",
						"disabled": false,
						"id_token": {
							"chatgpt_account_id": "acct-e2e",
							"chatgpt_subscription_active_until": 1800000000
						}
					},
					{
						"id": "file-2",
						"name": "claude-team.json",
						"auth_index": "claude-idx-2",
						"type": "claude",
						"provider": "claude",
						"disabled": false
					}
				]
			}`))

		case "/v8/management/routing/cooldown/reset":
			var payload struct {
				AuthIndex string `json:"auth_index"`
			}
			_ = json.NewDecoder(request.Body).Decode(&payload)
			cpaResetCalledWith = payload.AuthIndex
			if shouldFailReset {
				writer.WriteHeader(http.StatusBadGateway)
				_, _ = writer.Write([]byte(`{"error":"private-upstream-diagnostic"}`))
				return
			}
			_, _ = writer.Write([]byte(`{"status":"ok"}`))

		case "/v8/management/requests/api-call":
			var payload struct {
				AuthIndex string            `json:"auth_index"`
				URL       string            `json:"url"`
				Method    string            `json:"method"`
				Header    map[string]string `json:"header"`
				Data      string            `json:"data"`
			}
			_ = json.NewDecoder(request.Body).Decode(&payload)
			_ = cpaApiCallCalledWith
			cpaApiCallCalledWith = payload.URL

			// The consume check must precede the details check and name the real path:
			// the two endpoints share a prefix, so a typo here silently routes the redeem
			// call into the details response and the test passes without exercising it.
			if strings.HasSuffix(payload.URL, "/rate-limit-reset-credits/consume") {
				cpaConsumeMethod = payload.Method
				cpaConsumeHeader = payload.Header
				cpaConsumeBody = payload.Data
				_, _ = writer.Write([]byte(`{
					"status_code": 200,
					"body": {"code": "reset"}
				}`))
			} else if strings.Contains(payload.URL, "rate-limit-reset-credits") {
				_, _ = fmt.Fprintf(writer, `{
					"status_code": 200,
					"body": {
						"available_count": 2,
						"credits": [
							{
								"id": "credit-1",
								"status": "available",
								"reset_type": "codex_rate_limits",
								"granted_at": "%d",
								"expires_at": "%d"
							},
							{
								"id": "credit-2",
								"status": "available",
								"reset_type": "codex_rate_limits",
								"granted_at": "%d",
								"expires_at": "%d"
							},
							{
								"id": "credit-3",
								"status": "used",
								"reset_type": "codex_rate_limits",
								"granted_at": "%d",
								"expires_at": "%d"
							}
						]
					}
				}`, creditGrantedAt, credit1ExpiresAt, creditGrantedAt, credit2ExpiresAt, creditGrantedAt, credit3ExpiresAt)
			} else if strings.Contains(payload.URL, "backend-api/wham/usage") {
				_, _ = writer.Write([]byte(`{
					"status_code": 200,
					"body": {
						"plan_type": "pro",
						"rate_limit": {
							"primary_window": {
								"used_percent": 15,
								"limit_window_seconds": 18000,
								"reset_after_seconds": 3600
							}
						},
						"rate_limit_reset_credits": {
							"available_count": 2,
							"applicable_available_count": 1
						}
					}
				}`))
			} else {
				_, _ = writer.Write([]byte(`{"status_code": 200, "body": {}}`))
			}

		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cpaServer.Close()

	handler := testHandler(t, "")
	appServer := httptest.NewServer(handler.Router())
	defer appServer.Close()

	// Configure CPA instance
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default",
		BaseURL:                 cpaServer.URL,
		UsageAddr:               strings.TrimPrefix(cpaServer.URL, "http://"),
		ManagementKeyCiphertext: ciphertext,
		ManagementKeyNonce:      nonce,
		CreatedAt:               now,
		UpdatedAt:               now,
	}); err != nil {
		t.Fatal(err)
	}

	client := signedInClient(t, appServer.URL+"/api/auth/login", "management-secret")

	// 1. GET /api/v1/management/quota
	quotaResp, err := client.Get(appServer.URL + "/api/v1/management/quota")
	if err != nil {
		t.Fatalf("GET /api/v1/management/quota failed: %v", err)
	}
	defer quotaResp.Body.Close()

	if quotaResp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", quotaResp.StatusCode)
	}

	var overview quota.QuotaOverviewResponse
	if err := json.NewDecoder(quotaResp.Body).Decode(&overview); err != nil {
		t.Fatalf("decode overview failed: %v", err)
	}

	if overview.Summary.TotalCredentials != 2 {
		t.Fatalf("total credentials = %d, want 2", overview.Summary.TotalCredentials)
	}
	if len(overview.Quotas) != 2 {
		t.Fatalf("len(quotas) = %d, want 2", len(overview.Quotas))
	}

	// 2. POST /api/v1/management/quota/refresh for codex-idx-1
	refResp, err := client.Post(appServer.URL+"/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_index":"codex-idx-1"}`))
	if err != nil {
		t.Fatalf("POST /refresh failed: %v", err)
	}
	defer refResp.Body.Close()

	if refResp.StatusCode != http.StatusOK {
		t.Fatalf("refresh status = %d, want 200", refResp.StatusCode)
	}

	var refreshResult struct {
		Status string                `json:"status"`
		Quota  quota.NormalizedQuota `json:"quota"`
	}
	if err := json.NewDecoder(refResp.Body).Decode(&refreshResult); err != nil {
		t.Fatalf("decode refresh result failed: %v", err)
	}

	if refreshResult.Quota.Plan == nil || refreshResult.Quota.Plan.Tier != "elite" {
		t.Errorf("plan = %+v, want elite", refreshResult.Quota.Plan)
	}
	if refreshResult.Quota.Plan == nil || refreshResult.Quota.Plan.ExpiresAtMS == nil {
		t.Errorf("plan expiry missing, want id_token fallback: %+v", refreshResult.Quota.Plan)
	}
	if len(refreshResult.Quota.Windows) != 1 || *refreshResult.Quota.Windows[0].UsedPercent != 15.0 {
		t.Errorf("windows = %+v, want 15%% used", refreshResult.Quota.Windows)
	}
	if refreshResult.Quota.ResetCredits == nil || refreshResult.Quota.ResetCredits.AvailableCount != 2 {
		t.Errorf("reset credits = %+v, want 2", refreshResult.Quota.ResetCredits)
	}
	if refreshResult.Quota.ResetCredits == nil || len(refreshResult.Quota.ResetCredits.Credits) != 2 {
		t.Errorf("reset credit rows = %+v, want 2 available credits after filtering", refreshResult.Quota.ResetCredits)
	}

	// Refreshed plan must survive the snapshot round-trip (renewal time persists).
	overviewAfter, err := client.Get(appServer.URL + "/api/v1/management/quota")
	if err != nil {
		t.Fatalf("GET /quota after refresh failed: %v", err)
	}
	defer overviewAfter.Body.Close()
	var overviewAfterBody quota.QuotaOverviewResponse
	if err := json.NewDecoder(overviewAfter.Body).Decode(&overviewAfterBody); err != nil {
		t.Fatalf("decode overview after refresh failed: %v", err)
	}
	for _, item := range overviewAfterBody.Quotas {
		if item.AuthIndex != "codex-idx-1" {
			continue
		}
		if item.Plan == nil || item.Plan.PlanType != "pro" {
			t.Errorf("snapshot plan = %+v, want pro", item.Plan)
		}
		if item.Plan == nil || item.Plan.ExpiresAtMS == nil || *item.Plan.ExpiresAtMS != 1800000000000 {
			t.Errorf("snapshot plan expiry = %+v, want 1800000000000", item.Plan)
		}
		if item.ResetCredits == nil || item.ResetCredits.AvailableCount != 2 {
			t.Errorf("snapshot reset credits = %+v, want 2", item.ResetCredits)
		}
	}

	// 3. POST /api/v1/management/quota/clear-cooldown
	ccResp, err := client.Post(appServer.URL+"/api/v1/management/quota/clear-cooldown", "application/json", bytes.NewBufferString(`{"auth_index":"codex-idx-1"}`))
	if err != nil {
		t.Fatalf("POST /clear-cooldown failed: %v", err)
	}
	defer ccResp.Body.Close()

	if ccResp.StatusCode != http.StatusOK {
		t.Fatalf("clear-cooldown status = %d, want 200", ccResp.StatusCode)
	}
	if cpaResetCalledWith != "codex-idx-1" {
		t.Errorf("cpaResetCalledWith = %q, want codex-idx-1", cpaResetCalledWith)
	}

	// 4. POST /api/v1/management/quota/redeem-credit
	// A spent credit does not clear the gateway cooldown by itself, so redeeming
	// also resets it; the marker is cleared first to prove the redeem step made
	// the call rather than the clear-cooldown step above.
	cpaResetCalledWith = ""
	redeemResp, err := client.Post(appServer.URL+"/api/v1/management/quota/redeem-credit", "application/json", bytes.NewBufferString(`{"auth_index":"codex-idx-1"}`))
	if err != nil {
		t.Fatalf("POST /redeem-credit failed: %v", err)
	}
	defer redeemResp.Body.Close()

	if redeemResp.StatusCode != http.StatusOK {
		t.Fatalf("redeem-credit status = %d, want 200", redeemResp.StatusCode)
	}
	var redeemResult struct {
		Status          string `json:"status"`
		CreditID        string `json:"credit_id"`
		CooldownCleared bool   `json:"cooldown_cleared"`
	}
	if err := json.NewDecoder(redeemResp.Body).Decode(&redeemResult); err != nil {
		t.Fatalf("decode redeem result failed: %v", err)
	}
	if redeemResult.Status != "ok" || redeemResult.CreditID != "credit-1" || !redeemResult.CooldownCleared {
		t.Errorf("redeem result = %+v, want status ok, credit_id credit-1, cooldown cleared", redeemResult)
	}
	if cpaResetCalledWith != "codex-idx-1" {
		t.Errorf("redeem cpaResetCalledWith = %q, want codex-idx-1", cpaResetCalledWith)
	}
	if cpaConsumeMethod != http.MethodPost {
		t.Errorf("consume method = %q, want POST", cpaConsumeMethod)
	}
	if cpaConsumeHeader["Authorization"] != "Bearer $TOKEN$" {
		t.Errorf("consume Authorization = %q, want the CPA credential marker", cpaConsumeHeader["Authorization"])
	}
	if cpaConsumeHeader["Chatgpt-Account-Id"] != "acct-e2e" {
		t.Errorf("consume Chatgpt-Account-Id = %q, want acct-e2e", cpaConsumeHeader["Chatgpt-Account-Id"])
	}
	if !strings.Contains(cpaConsumeBody, "redeem_request_id") {
		t.Errorf("consume body = %q, want a redeem_request_id", cpaConsumeBody)
	}
	var selectedCredit struct {
		CreditID string `json:"credit_id"`
	}
	if err := json.Unmarshal([]byte(cpaConsumeBody), &selectedCredit); err != nil {
		t.Fatal(err)
	}
	if selectedCredit.CreditID != "credit-1" {
		t.Errorf("consume credit_id = %q, want the earliest-expiring available credit", selectedCredit.CreditID)
	}

	// Explicit credit_id spends the requested card instead of the earliest one.
	explicitResp, err := client.Post(appServer.URL+"/api/v1/management/quota/redeem-credit", "application/json", bytes.NewBufferString(`{"auth_index":"codex-idx-1","credit_id":"credit-2"}`))
	if err != nil {
		t.Fatalf("POST /redeem-credit with explicit credit_id failed: %v", err)
	}
	defer explicitResp.Body.Close()
	if explicitResp.StatusCode != http.StatusOK {
		t.Fatalf("explicit redeem status = %d, want 200", explicitResp.StatusCode)
	}
	var explicitResult struct {
		Status   string `json:"status"`
		CreditID string `json:"credit_id"`
	}
	if err := json.NewDecoder(explicitResp.Body).Decode(&explicitResult); err != nil {
		t.Fatalf("decode explicit redeem result failed: %v", err)
	}
	if explicitResult.Status != "ok" || explicitResult.CreditID != "credit-2" {
		t.Errorf("explicit redeem result = %+v, want status ok and credit_id credit-2", explicitResult)
	}
	if err := json.Unmarshal([]byte(cpaConsumeBody), &selectedCredit); err != nil {
		t.Fatal(err)
	}
	if selectedCredit.CreditID != "credit-2" {
		t.Errorf("explicit consume credit_id = %q, want credit-2", selectedCredit.CreditID)
	}

	// Redemption remains successful when the separate gateway clear fails, but
	// the ordinary response must not expose CPA's raw diagnostic body.
	shouldFailReset = true
	failedClearResp, err := client.Post(appServer.URL+"/api/v1/management/quota/redeem-credit", "application/json", bytes.NewBufferString(`{"auth_index":"codex-idx-1"}`))
	if err != nil {
		t.Fatalf("POST /redeem-credit with failed cooldown clear: %v", err)
	}
	failedClearBody, readErr := io.ReadAll(failedClearResp.Body)
	failedClearResp.Body.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if failedClearResp.StatusCode != http.StatusOK {
		t.Fatalf("failed clear status = %d, want 200", failedClearResp.StatusCode)
	}
	var failedClearResult struct {
		Status          string `json:"status"`
		CooldownCleared bool   `json:"cooldown_cleared"`
		CooldownError   string `json:"cooldown_error"`
	}
	if err := json.Unmarshal(failedClearBody, &failedClearResult); err != nil {
		t.Fatal(err)
	}
	if failedClearResult.Status != "ok" || failedClearResult.CooldownCleared || failedClearResult.CooldownError != "cooldown_clear_failed" {
		t.Fatalf("failed clear result = %+v, want successful redemption with a stable cooldown error", failedClearResult)
	}
	if strings.Contains(string(failedClearBody), "private-upstream-diagnostic") {
		t.Fatal("redemption response exposed the upstream diagnostic")
	}
	shouldFailReset = false

	// 5. GET /api/v1/management/quota/{authIndex}
	detailResp, err := client.Get(appServer.URL + "/api/v1/management/quota/codex-idx-1")
	if err != nil {
		t.Fatalf("GET /quota/codex-idx-1 failed: %v", err)
	}
	defer detailResp.Body.Close()

	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d, want 200", detailResp.StatusCode)
	}

	var detailResult struct {
		Quota   quota.NormalizedQuota            `json:"quota"`
		History []repository.QuotaSnapshotRecord `json:"history"`
	}
	if err := json.NewDecoder(detailResp.Body).Decode(&detailResult); err != nil {
		t.Fatalf("decode detail failed: %v", err)
	}

	if len(detailResult.History) == 0 {
		t.Errorf("expected snapshot history to be persisted")
	}
}

func TestQuotaSnapshotRoundTripsResetGrants(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	ctx := context.Background()
	nowMS := time.Now().UnixMilli()
	persisted := &quota.NormalizedQuota{
		AuthIndex:    "claude-idx-9",
		Provider:     "claude",
		Status:       "healthy",
		ObservedAtMS: nowMS,
		ResetGrants: []quota.ClaudeResetGrant{{
			ID: "grant-1", Label: "five_hour", ResetsTotal: 2, ResetsLeft: 1,
			EndsAtMS: func() *int64 { ends := nowMS + 3600000; return &ends }(),
		}},
	}
	if err := handler.persistNormalizedQuotaSnapshot(ctx, persisted); err != nil {
		t.Fatalf("persist snapshot: %v", err)
	}
	restored := handler.loadPriorNormalizedQuota(ctx, management.AuthFile{AuthIndex: "claude-idx-9", Type: "claude"})
	if restored == nil {
		t.Fatal("snapshot missing after persist")
	}
	if len(restored.ResetGrants) != 1 || restored.ResetGrants[0].ID != "grant-1" || restored.ResetGrants[0].ResetsLeft != 1 {
		t.Fatalf("grants after roundtrip = %+v, want the persisted grant", restored.ResetGrants)
	}
}

func TestQuotaOverviewAdvertisesPluginRefresh(t *testing.T) {
	t.Parallel()
	const managementKey = "management-secret"
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v8/management/credentials" {
			_, _ = writer.Write([]byte(`{"files": [{
				"id": "file-plugin-1", "name": "review.json", "auth_index": "plugin-idx-1",
				"type": "codebuddy", "provider": "codebuddy", "disabled": false,
				"supports_quota": true, "quota_provider": "codebuddy"
			}]}`))
			return
		}
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer cpaServer.Close()

	handler := testHandler(t, "")
	appServer := httptest.NewServer(handler.Router())
	defer appServer.Close()

	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := handler.repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID: "default", Name: "Default", BaseURL: cpaServer.URL,
		UsageAddr:               strings.TrimPrefix(cpaServer.URL, "http://"),
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	client := signedInClient(t, appServer.URL+"/api/auth/login", "management-secret")

	quotaResp, err := client.Get(appServer.URL + "/api/v1/management/quota")
	if err != nil {
		t.Fatalf("GET overview failed: %v", err)
	}
	defer quotaResp.Body.Close()
	if quotaResp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", quotaResp.StatusCode)
	}
	var overview quota.QuotaOverviewResponse
	if err := json.NewDecoder(quotaResp.Body).Decode(&overview); err != nil {
		t.Fatalf("decode overview failed: %v", err)
	}
	if len(overview.Quotas) != 1 {
		t.Fatalf("len(quotas) = %d, want 1", len(overview.Quotas))
	}
	if !overview.Quotas[0].Capabilities.RefreshSupported {
		t.Fatalf("plugin credential capabilities = %+v, want refresh supported",
			overview.Quotas[0].Capabilities)
	}
}

func TestQuotaSnapshotRoundTripsPlanLabelsWithoutRewritingHistory(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ provider, planType, label, tier string }{
		{"kimi", "standard", "Kimi For Coding", "standard"},
		{"codex", "pro_max", "Pro 500", "elite"},
	} {
		t.Run(test.provider, func(t *testing.T) {
			handler := capacityTestHandler(t)
			ctx := context.Background()
			prior := &quota.NormalizedQuota{AuthIndex: "fixture-plan", Provider: test.provider, Status: "healthy", ObservedAtMS: 1_800_000_000_000, Plan: &quota.QuotaPlan{PlanType: test.planType, PlanLabel: "Previous label", Tier: test.tier}}
			if err := handler.persistNormalizedQuotaSnapshot(ctx, prior); err != nil {
				t.Fatal(err)
			}
			current := &quota.NormalizedQuota{AuthIndex: prior.AuthIndex, Provider: test.provider, Status: "healthy", ObservedAtMS: prior.ObservedAtMS + 1, Plan: &quota.QuotaPlan{PlanType: test.planType, PlanLabel: test.label, Tier: test.tier}}
			if err := handler.persistNormalizedQuotaSnapshot(ctx, current); err != nil {
				t.Fatal(err)
			}
			restored := handler.loadPriorNormalizedQuota(ctx, management.AuthFile{AuthIndex: prior.AuthIndex, Type: test.provider})
			if restored == nil || restored.Plan == nil || restored.Plan.PlanType != test.planType || restored.Plan.PlanLabel != test.label || restored.Plan.Tier != test.tier {
				t.Fatalf("plan was not preserved: %+v", restored)
			}
			history, err := handler.repo.GetQuotaSnapshotHistory(ctx, prior.AuthIndex, 10)
			if err != nil || len(history) != 2 {
				t.Fatalf("history count = %d, err = %v", len(history), err)
			}
			if oldPlan := planFromSnapshot(history[1]); oldPlan == nil || oldPlan.PlanLabel != "Previous label" {
				t.Fatalf("historical plan was rewritten: %+v", oldPlan)
			}
		})
	}
}

func TestBatchQuotaRefreshPreservesEmptyQuotasAndTotal(t *testing.T) {
	t.Parallel()
	fakeCPA := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(request.URL.Path, "/v8/management/credentials") {
			_, _ = writer.Write([]byte(`{"files":[]}`))
			return
		}
		_, _ = writer.Write([]byte(`{}`))
	}))
	t.Cleanup(fakeCPA.Close)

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
	ciphertext, nonce, err := cipher.Encrypt([]byte("cpa-management-secret"))
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default",
		BaseURL:                 fakeCPA.URL,
		ManagementKeyCiphertext: ciphertext,
		ManagementKeyNonce:      nonce,
		CreatedAt:               time.Now().UTC(),
		UpdatedAt:               time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	authManager, err := auth.New("app-admin-secret", "", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(config.Config{BasePath: "", CPA: config.CPAConfig{BaseURL: fakeCPA.URL, ManagementKey: "app-admin-secret"}}, repo, cipher, nil, authManager)
	appServer := httptest.NewServer(handler.Router())
	t.Cleanup(appServer.Close)

	client := signedInClient(t, appServer.URL+"/api/auth/login", "app-admin-secret")
	resp, err := client.Post(appServer.URL+"/api/v1/management/quota/refresh", "application/json", bytes.NewBufferString(`{"auth_indexes":["unknown-idx-1","unknown-idx-2"]}`))
	if err != nil {
		t.Fatalf("POST /quota/refresh failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var rawBody bytes.Buffer
	if _, err := rawBody.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	const want = `{"status":"ok","quotas":[],"total":0}`
	if strings.TrimSpace(rawBody.String()) != want {
		t.Fatalf("body = %s, want %s", strings.TrimSpace(rawBody.String()), want)
	}
}

// Preflight refusals happen before POST /consume and carry stable error codes so
// clients can separate "no credit was touched" from an uncertain consume outcome.
func TestRedeemQuotaCreditDistinguishesPreflightRefusalsFromUnknownConsumeOutcome(t *testing.T) {
	t.Parallel()
	const managementKey = "management-secret"
	now := time.Now().UTC().Truncate(time.Second)
	validExpiry := now.Add(24 * time.Hour).Unix()

	for _, tc := range []struct {
		name             string
		requestBody      string
		bankStatus       int
		bankBody         string
		consumeBody      string
		wantHTTPStatus   int
		wantCode         string
		wantConsumeCalls int
	}{
		{
			name:             "unreadable credit bank refuses without consuming",
			requestBody:      `{"auth_index":"codex-idx-1"}`,
			bankStatus:       http.StatusServiceUnavailable,
			bankBody:         `{}`,
			wantHTTPStatus:   http.StatusBadGateway,
			wantCode:         quotaResetCreditBankUnreadableCode,
			wantConsumeCalls: 0,
		},
		{
			name:             "no eligible credit refuses without consuming",
			requestBody:      `{"auth_index":"codex-idx-1"}`,
			bankStatus:       http.StatusOK,
			bankBody:         `{"available_count":0,"credits":[]}`,
			wantHTTPStatus:   http.StatusConflict,
			wantCode:         quotaResetCreditUnavailableCode,
			wantConsumeCalls: 0,
		},
		{
			name:             "unavailable explicit credit refuses without falling back to another card",
			requestBody:      `{"auth_index":"codex-idx-1","credit_id":"credit-gone"}`,
			bankStatus:       http.StatusOK,
			bankBody:         fmt.Sprintf(`{"available_count":1,"credits":[{"id":"credit-1","status":"available","reset_type":"codex_rate_limits","expires_at":"%d"}]}`, validExpiry),
			wantHTTPStatus:   http.StatusConflict,
			wantCode:         quotaResetCreditNotAvailableCode,
			wantConsumeCalls: 0,
		},
		{
			name:             "unconfirmed consume response remains an unknown outcome without preflight code",
			requestBody:      `{"auth_index":"codex-idx-1"}`,
			bankStatus:       http.StatusOK,
			bankBody:         fmt.Sprintf(`{"available_count":1,"credits":[{"id":"credit-1","status":"available","reset_type":"codex_rate_limits","expires_at":"%d"}]}`, validExpiry),
			consumeBody:      `{}`,
			wantHTTPStatus:   http.StatusBadGateway,
			wantCode:         "",
			wantConsumeCalls: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			consumeCalls := 0
			cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.Header.Get("Authorization") != "Bearer "+managementKey {
					writer.WriteHeader(http.StatusUnauthorized)
					return
				}
				writer.Header().Set("Content-Type", "application/json")
				switch request.URL.Path {
				case "/v8/management/credentials":
					_, _ = writer.Write([]byte(`{"files":[{"id":"file-1","name":"codex-main.json","auth_index":"codex-idx-1","type":"codex","provider":"codex","disabled":false}]}`))
				case "/v8/management/requests/api-call":
					var payload struct {
						URL string `json:"url"`
					}
					_ = json.NewDecoder(request.Body).Decode(&payload)
					if strings.HasSuffix(payload.URL, "/rate-limit-reset-credits/consume") {
						consumeCalls++
						_, _ = fmt.Fprintf(writer, `{"status_code":200,"body":%s}`, tc.consumeBody)
						return
					}
					if strings.Contains(payload.URL, "rate-limit-reset-credits") {
						_, _ = fmt.Fprintf(writer, `{"status_code":%d,"body":%s}`, tc.bankStatus, tc.bankBody)
						return
					}
					_, _ = writer.Write([]byte(`{"status_code":200,"body":{}}`))
				default:
					writer.WriteHeader(http.StatusNotFound)
				}
			}))
			defer cpaServer.Close()

			handler := testHandler(t, "")
			appServer := httptest.NewServer(handler.Router())
			defer appServer.Close()

			cipher, err := crypto.New("01234567890123456789012345678901")
			if err != nil {
				t.Fatal(err)
			}
			ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
			if err != nil {
				t.Fatal(err)
			}
			if err := handler.repo.UpsertInstance(context.Background(), domain.CPAInstance{
				ID:                      "default",
				Name:                    "Default",
				BaseURL:                 cpaServer.URL,
				UsageAddr:               strings.TrimPrefix(cpaServer.URL, "http://"),
				ManagementKeyCiphertext: ciphertext,
				ManagementKeyNonce:      nonce,
				CreatedAt:               now,
				UpdatedAt:               now,
			}); err != nil {
				t.Fatal(err)
			}

			client := signedInClient(t, appServer.URL+"/api/auth/login", managementKey)
			resp, err := client.Post(appServer.URL+"/api/v1/management/quota/redeem-credit", "application/json", bytes.NewBufferString(tc.requestBody))
			if err != nil {
				t.Fatalf("POST /redeem-credit failed: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != tc.wantHTTPStatus {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tc.wantHTTPStatus)
			}
			var payload ErrorResponseDTO
			if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
				t.Fatalf("decode error payload: %v", err)
			}
			if payload.Code != tc.wantCode {
				t.Errorf("code = %q, want %q (error=%q)", payload.Code, tc.wantCode, payload.Error)
			}
			if payload.Error == "" {
				t.Errorf("error message is empty, want human-readable diagnostic")
			}
			if consumeCalls != tc.wantConsumeCalls {
				t.Errorf("consume calls = %d, want %d", consumeCalls, tc.wantConsumeCalls)
			}
		})
	}
}

func TestQuotaOverviewAndDetailRecomputeProviderAvailability(t *testing.T) {
	t.Parallel()
	const managementKey = "management-secret"
	now := time.Now().UTC().Truncate(time.Second)

	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		if request.URL.Path == "/v8/management/credentials" {
			_, _ = writer.Write([]byte(`{"files":[
				{"id":"ag-1","name":"student-pro.json","auth_index":"ag-partial","type":"antigravity","provider":"antigravity","disabled":false},
				{"id":"ag-2","name":"all-spent.json","auth_index":"ag-spent","type":"antigravity","provider":"antigravity","disabled":false},
				{"id":"wb-1","name":"workbuddy-ai.json","auth_index":"wb-extra","type":"workbuddy","provider":"workbuddy","oauth_provider":"workbuddy-ai","quota_plugin_id":"omc-workbuddy-oauth","quota_provider":"workbuddy","supports_quota":true},
				{"id":"wb-2","name":"workbuddy.json","auth_index":"wb-legacy","type":"workbuddy","provider":"workbuddy","quota_provider":"workbuddy","supports_quota":true}
			]}`))
			return
		}
		if request.URL.Path == "/v8/management/plugins" {
			_, _ = writer.Write([]byte(`{"plugins":[{"id":"omc-workbuddy-oauth","registered":true,"supports_quota":true,"quota_provider":"workbuddy"}]}`))
			return
		}
		_, _ = writer.Write([]byte(`{}`))
	}))
	defer cpaServer.Close()

	handler := testHandler(t, "")
	appServer := httptest.NewServer(handler.Router())
	defer appServer.Close()

	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default",
		BaseURL:                 cpaServer.URL,
		UsageAddr:               strings.TrimPrefix(cpaServer.URL, "http://"),
		ManagementKeyCiphertext: ciphertext,
		ManagementKeyNonce:      nonce,
		CreatedAt:               now,
		UpdatedAt:               now,
	}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	obsMS := now.UnixMilli()
	rem := func(v float64) *float64 { return &v }
	resetMS := now.Add(3 * time.Hour).UnixMilli()
	// Persist legacy snapshots marked "exhausted" to prove read-time recomputation
	// fixes existing Antigravity snapshots without requiring a migration or manual refresh.
	partialWinJSON, _ := json.Marshal([]quota.QuotaWindow{
		{ID: "ag_gem_5h", Label: "Gemini Models · 5小时限制 (5-Hour)", Scope: "group", RemainingPercent: rem(26), ResetAtMS: &resetMS},
		{ID: "ag_gem_7d", Label: "Gemini Models · 每周限制 (Weekly)", Scope: "group", RemainingPercent: rem(82), ResetAtMS: &resetMS},
		{ID: "ag_claude_5h", Label: "Claude and GPT models · 5小时限制 (5-Hour)", Scope: "group", RemainingPercent: rem(0), ResetAtMS: &resetMS},
		{ID: "ag_claude_7d", Label: "Claude and GPT models · 每周限制 (Weekly)", Scope: "group", RemainingPercent: rem(50), ResetAtMS: &resetMS},
	})
	spentWinJSON, _ := json.Marshal([]quota.QuotaWindow{
		{ID: "ag_gem_5h", Label: "Gemini Models · 5小时限制 (5-Hour)", Scope: "group", RemainingPercent: rem(0), ResetAtMS: &resetMS},
		{ID: "ag_claude_5h", Label: "Claude and GPT models · 5小时限制 (5-Hour)", Scope: "group", RemainingPercent: rem(0), ResetAtMS: &resetMS},
	})
	workBuddyWinJSON, _ := json.Marshal([]quota.QuotaWindow{
		{ID: "ag_WorkBuddy_bucket_0_0", Label: "WorkBuddy · Total credits", Scope: "group", RemainingPercent: rem(100.0 / 773 * 100), ResetAtMS: &resetMS},
		{ID: "ag_WorkBuddy_bucket_0_1", Label: "WorkBuddy · Credits", Scope: "group", RemainingPercent: rem(0), ResetAtMS: &resetMS},
		{ID: "ag_WorkBuddy_bucket_0_2", Label: "WorkBuddy · Extra credits", Scope: "group", RemainingPercent: rem(100.0 / 273 * 100)},
	})
	for _, snap := range []repository.QuotaSnapshotRecord{
		{AuthIndex: "ag-partial", Provider: "antigravity", Status: "exhausted", WindowsJSON: string(partialWinJSON), ObservedAtMS: obsMS},
		{AuthIndex: "ag-spent", Provider: "antigravity", Status: "exhausted", WindowsJSON: string(spentWinJSON), ObservedAtMS: obsMS},
		{AuthIndex: "wb-extra", Provider: "workbuddy", Status: "exhausted", WindowsJSON: string(workBuddyWinJSON), ObservedAtMS: obsMS},
		{AuthIndex: "wb-legacy", Provider: "workbuddy", Status: "exhausted", WindowsJSON: string(workBuddyWinJSON), ObservedAtMS: obsMS},
	} {
		if err := handler.repo.SaveQuotaSnapshot(ctx, snap); err != nil {
			t.Fatal(err)
		}
	}

	client := signedInClient(t, appServer.URL+"/api/auth/login", managementKey)
	resp, err := client.Get(appServer.URL + "/api/v1/management/quota")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview status = %d", resp.StatusCode)
	}
	var overview struct {
		Summary quota.QuotaOverviewSummary `json:"summary"`
		Quotas  []QuotaItemDTO             `json:"quotas"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&overview); err != nil {
		t.Fatal(err)
	}
	if overview.Summary.ExhaustedCount != 1 || overview.Summary.WarningCount != 3 {
		t.Fatalf("summary = %+v, want exhausted_count=1 warning_count=3", overview.Summary)
	}
	byIndex := make(map[string]QuotaItemDTO, len(overview.Quotas))
	for _, q := range overview.Quotas {
		byIndex[q.AuthIndex] = q
	}
	partial := byIndex["ag-partial"]
	if partial.Status != "warning" || partial.QuotaExceeded || len(partial.ExhaustedPools) != 1 || partial.ExhaustedPools[0] != "Claude and GPT models" {
		t.Fatalf("partial item = status:%q quota_exceeded:%v exhausted_pools:%v", partial.Status, partial.QuotaExceeded, partial.ExhaustedPools)
	}
	spent := byIndex["ag-spent"]
	if spent.Status != "exhausted" || !spent.QuotaExceeded || len(spent.ExhaustedPools) != 0 {
		t.Fatalf("spent item = status:%q quota_exceeded:%v exhausted_pools:%v", spent.Status, spent.QuotaExceeded, spent.ExhaustedPools)
	}

	detailResp, err := client.Get(appServer.URL + "/api/v1/management/quota/ag-partial")
	if err != nil {
		t.Fatal(err)
	}
	defer detailResp.Body.Close()
	if detailResp.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d", detailResp.StatusCode)
	}
	var detail struct {
		Quota quota.NormalizedQuota `json:"quota"`
	}
	if err := json.NewDecoder(detailResp.Body).Decode(&detail); err != nil {
		t.Fatal(err)
	}
	if detail.Quota.Status != "warning" || len(detail.Quota.ExhaustedPools) != 1 || detail.Quota.ExhaustedPools[0] != "Claude and GPT models" {
		t.Fatalf("detail quota = status:%q exhausted_pools:%v", detail.Quota.Status, detail.Quota.ExhaustedPools)
	}

	assertWorkBuddyWindows := func(windows []quota.QuotaWindow) {
		t.Helper()
		if len(windows) != 3 || windows[0].IsDisplayOnly || !windows[1].IsDisplayOnly || !windows[2].IsDisplayOnly {
			t.Fatalf("WorkBuddy windows = %+v; want the full breakdown with only Total credits gating", windows)
		}
	}
	for _, index := range []string{"wb-extra", "wb-legacy"} {
		workBuddy := byIndex[index]
		if workBuddy.Status != "warning" || workBuddy.QuotaExceeded {
			t.Fatalf("WorkBuddy overview = %+v", workBuddy)
		}
		assertWorkBuddyWindows(workBuddy.Windows)
	}
	wbResp, err := client.Get(appServer.URL + "/api/v1/management/quota/wb-extra")
	if err != nil {
		t.Fatal(err)
	}
	defer wbResp.Body.Close()
	var wbDetail struct {
		Quota quota.NormalizedQuota `json:"quota"`
	}
	if err := json.NewDecoder(wbResp.Body).Decode(&wbDetail); err != nil {
		t.Fatal(err)
	}
	if wbResp.StatusCode != http.StatusOK || wbDetail.Quota.Status != "warning" {
		t.Fatalf("WorkBuddy detail: HTTP %d, quota = %+v", wbResp.StatusCode, wbDetail.Quota)
	}
	assertWorkBuddyWindows(wbDetail.Quota.Windows)
}

func TestGoogleUltraQuotaRefreshViaAPICall(t *testing.T) {
	t.Parallel()
	const managementKey = "management-secret"
	const opaqueMarker = "ya29.synthetic-opaque-google-credential-marker"
	now := time.Now().UTC().Truncate(time.Second)
	resetTime := now.Add(14 * 24 * time.Hour).Format(time.RFC3339)

	var (
		mu                          sync.Mutex
		apiCallCount, refreshCount  int
		gotURLs                     []string
		gotUserAgent, gotAuthHeader string
		returnUnauthorized          bool
		returnOuterBadGateway       bool
	)

	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[
				{"id":"gu-1","name":"google-ultra-user@example.com.json","auth_index":"ultra-e2e-1","type":"google-ultra","provider":"google-ultra","disabled":false}
			]}`))
		case "/v8/management/config":
			_, _ = writer.Write([]byte(`{"oauth":{"providers":{"google-ultra":{"client-version":"opencode/2.5.1"}}}}`))
		case "/v8/management/credentials/refresh":
			mu.Lock()
			refreshCount++
			mu.Unlock()
			_, _ = writer.Write([]byte(`{"ok":true}`))
		case "/v8/management/requests/api-call":
			var req struct {
				AuthIndex string            `json:"auth_index"`
				Method    string            `json:"method"`
				URL       string            `json:"url"`
				Header    map[string]string `json:"header"`
			}
			if err := json.NewDecoder(request.Body).Decode(&req); err != nil {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			apiCallCount++
			gotURLs = append(gotURLs, req.URL)
			gotUserAgent = req.Header["User-Agent"]
			gotAuthHeader = req.Header["Authorization"]
			fail401 := returnUnauthorized
			failOuter502 := returnOuterBadGateway
			mu.Unlock()
			if failOuter502 {
				writer.WriteHeader(http.StatusBadGateway)
				_, _ = writer.Write([]byte(`{"error":"outer gateway body ` + opaqueMarker + `"}`))
				return
			}
			if fail401 {
				_, _ = writer.Write([]byte(`{"status_code":401,"header":{"content-type":["application/json"]},"body":{"error":{"code":401,"message":"UNAUTHENTICATED ` + opaqueMarker + `"}}}`))
				return
			}
			_, _ = writer.Write([]byte(`{"status_code":200,"header":{"content-type":["application/json"]},"body":{"remainingPercentage":82.4,"resetTime":"` + resetTime + `","modelUsages":[{"modelId":"gemini-4-hydrogen","usedPercentage":30.5},{"modelId":"gemini-4-neon","usedPercentage":69.5}]}}`))
		default:
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	defer cpaServer.Close()

	handler := testHandler(t, "")
	appServer := httptest.NewServer(handler.Router())
	defer appServer.Close()

	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default",
		BaseURL:                 cpaServer.URL,
		UsageAddr:               strings.TrimPrefix(cpaServer.URL, "http://"),
		ManagementKeyCiphertext: ciphertext,
		ManagementKeyNonce:      nonce,
		CreatedAt:               now,
		UpdatedAt:               now,
	}); err != nil {
		t.Fatal(err)
	}

	client := signedInClient(t, appServer.URL+"/api/auth/login", managementKey)
	resp, payload := doJSON(t, client, http.MethodPost, appServer.URL+"/api/v1/management/quota/refresh", `{"auth_index":"ultra-e2e-1"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("refresh status = %d, payload = %s", resp.StatusCode, string(payload))
	}

	mu.Lock()
	gotCalls, gotRefreshes := apiCallCount, refreshCount
	snapURLs := append([]string(nil), gotURLs...)
	snapUA, snapAuth := gotUserAgent, gotAuthHeader
	mu.Unlock()

	if gotCalls != 1 || gotRefreshes != 0 {
		t.Fatalf("apiCallCount=%d refreshCount=%d, want 1 and 0", gotCalls, gotRefreshes)
	}
	wantURLs := []string{quota.GoogleUltraUsageURL}
	if !slices.Equal(snapURLs, wantURLs) {
		t.Fatalf("urls = %v, want %v", snapURLs, wantURLs)
	}
	if snapAuth != "Bearer $TOKEN$" || snapUA != "opencode/2.5.1" {
		t.Fatalf("headers = auth:%q ua:%q", snapAuth, snapUA)
	}

	var refreshed struct {
		Quota quota.NormalizedQuota `json:"quota"`
	}
	if err := json.Unmarshal(payload, &refreshed); err != nil {
		t.Fatalf("decode refresh response: %v", err)
	}
	if refreshed.Quota.Provider != "google-ultra" || refreshed.Quota.Status != "healthy" || len(refreshed.Quota.ExhaustedPools) != 0 {
		t.Fatalf("refreshed quota = %+v", refreshed.Quota)
	}
	if refreshed.Quota.Plan == nil || refreshed.Quota.Plan.PlanLabel != "Google AI Ultra" {
		t.Fatalf("plan = %+v", refreshed.Quota.Plan)
	}
	if len(refreshed.Quota.Plan.UsageBreakdown) != 2 || refreshed.Quota.Plan.UsageBreakdown[0].Name != "gemini-4-neon" || *refreshed.Quota.Plan.UsageBreakdown[0].SharePercent != 69.5 {
		t.Fatalf("usage_breakdown = %+v", refreshed.Quota.Plan.UsageBreakdown)
	}
	wantResetAtMS := now.Add(14 * 24 * time.Hour).UnixMilli()
	if len(refreshed.Quota.Windows) != 1 || refreshed.Quota.Windows[0].ID != "monthly" || refreshed.Quota.Windows[0].Kind != "monthly" || refreshed.Quota.Windows[0].Scope != "standard" || refreshed.Quota.Windows[0].PeriodHours != nil || *refreshed.Quota.Windows[0].RemainingPercent != 82.4 || *refreshed.Quota.Windows[0].UsedPercent != 17.6 {
		t.Fatalf("windows = %+v", refreshed.Quota.Windows)
	}
	if refreshed.Quota.Windows[0].ResetAtMS == nil || *refreshed.Quota.Windows[0].ResetAtMS != wantResetAtMS || refreshed.Quota.Windows[0].ResetAccuracy != "exact" {
		t.Fatalf("monthly reset = %v (%q), want %d (exact)", refreshed.Quota.Windows[0].ResetAtMS, refreshed.Quota.Windows[0].ResetAccuracy, wantResetAtMS)
	}
	if !refreshed.Quota.Capabilities.RefreshSupported || !refreshed.Quota.Capabilities.AutoPauseSupported {
		t.Fatalf("capabilities = %+v", refreshed.Quota.Capabilities)
	}

	// An upstream 401 fails read-only without mutating credential tokens or echoing opaque upstream messages.
	mu.Lock()
	returnUnauthorized = true
	mu.Unlock()

	resp401, payload401 := doJSON(t, client, http.MethodPost, appServer.URL+"/api/v1/management/quota/refresh", `{"auth_index":"ultra-e2e-1"}`)
	if resp401.StatusCode != http.StatusOK {
		t.Fatalf("401 refresh status = %d, payload = %s", resp401.StatusCode, string(payload401))
	}
	if strings.Contains(string(payload401), opaqueMarker) {
		t.Fatalf("quota refresh response leaked opaque upstream error message: %s", string(payload401))
	}
	mu.Lock()
	afterRefreshes := refreshCount
	mu.Unlock()
	if afterRefreshes != 0 {
		t.Fatalf("quota refresh must not invoke CPA credentials/refresh on 401; got %d calls", afterRefreshes)
	}
	attempts, err := handler.repo.GetQuotaRefreshAttempts(context.Background(), []string{"ultra-e2e-1"})
	if err != nil {
		t.Fatalf("get refresh attempts: %v", err)
	}
	if attempt, ok := attempts["ultra-e2e-1"]; !ok || attempt.Outcome != "failed" || strings.Contains(attempt.Error, opaqueMarker) {
		t.Fatalf("persisted attempt missing or leaked opaque marker: ok=%v attempt=%+v", ok, attempt)
	}

	// An outer HTTP 502 from CPA /requests/api-call must not leak its response body into the response or persisted attempt.
	mu.Lock()
	returnUnauthorized = false
	returnOuterBadGateway = true
	mu.Unlock()

	resp502, payload502 := doJSON(t, client, http.MethodPost, appServer.URL+"/api/v1/management/quota/refresh", `{"auth_index":"ultra-e2e-1"}`)
	if resp502.StatusCode != http.StatusOK {
		t.Fatalf("502 refresh status = %d, payload = %s", resp502.StatusCode, string(payload502))
	}
	if strings.Contains(string(payload502), opaqueMarker) {
		t.Fatalf("outer 502 quota refresh response leaked CPA body: %s", string(payload502))
	}
	attempts502, err := handler.repo.GetQuotaRefreshAttempts(context.Background(), []string{"ultra-e2e-1"})
	if err != nil {
		t.Fatalf("get refresh attempts after 502: %v", err)
	}
	if attempt, ok := attempts502["ultra-e2e-1"]; !ok || attempt.Outcome != "failed" || !strings.Contains(attempt.Error, "502") || strings.Contains(attempt.Error, opaqueMarker) {
		t.Fatalf("persisted 502 attempt invalid or leaked body: ok=%v attempt=%+v", ok, attempt)
	}
}

func TestCodexQuotaRefreshHonorsCredentialUserAgentAndPatchInvalidation(t *testing.T) {
	// Asserts exact cache hit counts against management's process-global
	// 16-gateway credential cache; running in parallel with dozens of other
	// httptest gateways can trigger full gateway-map eviction mid-test.
	const managementKey = "management-secret"
	const customUA = "example-quota-client/1.0"
	const rotatedUA = "rotated-quota-client/2.0"

	type observedCall struct {
		authIndex string
		url       string
		userAgent string
		auth      string
	}
	var (
		mu             sync.Mutex
		downloadCounts = map[string]int{}
		storedFiles    = map[string]map[string]any{
			"codex-custom.json": {
				"type":    "codex",
				"headers": map[string]any{"User-Agent": customUA, "Authorization": "Bearer wrong-secret"},
			},
			"codex-default.json": {
				"type": "codex",
			},
		}
		observed []observedCall
	)

	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[
				{"id":"cx-1","name":"codex-custom.json","auth_index":"codex-custom","type":"codex","provider":"codex","updated_at":"2026-12-17T10:00:00Z","disabled":false},
				{"id":"cx-2","name":"codex-default.json","auth_index":"codex-default","type":"codex","provider":"codex","updated_at":"2026-12-17T10:00:00Z","disabled":false}
			]}`))
		case request.Method == http.MethodGet && request.URL.Path == "/v8/management/credentials/download":
			name := request.URL.Query().Get("name")
			mu.Lock()
			downloadCounts[name]++
			doc, ok := storedFiles[name]
			var encoded []byte
			if ok {
				encoded, _ = json.Marshal(doc)
			}
			mu.Unlock()
			if !ok {
				writer.WriteHeader(http.StatusNotFound)
				_, _ = writer.Write([]byte(`{"error":"not_found"}`))
				return
			}
			_, _ = writer.Write(encoded)
		case request.Method == http.MethodPatch && request.URL.Path == "/v8/management/credentials/fields":
			var patch map[string]any
			if err := json.NewDecoder(request.Body).Decode(&patch); err != nil {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			name, _ := patch["name"].(string)
			mu.Lock()
			if doc, ok := storedFiles[name]; ok {
				if rawHeaders, hasHeaders := patch["headers"]; hasHeaders {
					if rawHeaders == nil {
						delete(doc, "headers")
					} else if hdrMap, ok := rawHeaders.(map[string]any); ok {
						existing, _ := doc["headers"].(map[string]any)
						if existing == nil {
							existing = map[string]any{}
						}
						for k, v := range hdrMap {
							if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
								existing[k] = strings.TrimSpace(s)
							} else {
								delete(existing, k)
							}
						}
						if len(existing) == 0 {
							delete(doc, "headers")
						} else {
							doc["headers"] = existing
						}
					}
				}
			}
			mu.Unlock()
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case request.Method == http.MethodPost && request.URL.Path == "/v8/management/requests/api-call":
			var req struct {
				AuthIndex string            `json:"auth_index"`
				URL       string            `json:"url"`
				Header    map[string]string `json:"header"`
			}
			if err := json.NewDecoder(request.Body).Decode(&req); err != nil {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			observed = append(observed, observedCall{
				authIndex: req.AuthIndex,
				url:       req.URL,
				userAgent: req.Header["User-Agent"],
				auth:      req.Header["Authorization"],
			})
			mu.Unlock()
			switch req.URL {
			case quota.CodexUsageURL:
				_, _ = writer.Write([]byte(`{"status_code":200,"body":{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":15,"limit_window_seconds":18000,"reset_after_seconds":3600}}}}`))
			case quota.CodexResetCreditsURL:
				_, _ = writer.Write([]byte(`{"status_code":200,"body":{"available_count":1,"credits":[{"id":"cr-1","status":"available","reset_type":"codex_rate_limits"}]}}`))
			default:
				_, _ = writer.Write([]byte(`{"status_code":200,"body":{}}`))
			}
		default:
			_, _ = writer.Write([]byte(`{}`))
		}
	}))
	defer cpaServer.Close()

	handler := testHandler(t, "")
	appServer := httptest.NewServer(handler.Router())
	defer appServer.Close()

	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if err := handler.repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID:                      "default",
		Name:                    "Default",
		BaseURL:                 cpaServer.URL,
		UsageAddr:               strings.TrimPrefix(cpaServer.URL, "http://"),
		ManagementKeyCiphertext: ciphertext,
		ManagementKeyNonce:      nonce,
		CreatedAt:               now,
		UpdatedAt:               now,
	}); err != nil {
		t.Fatal(err)
	}

	client := signedInClient(t, appServer.URL+"/api/auth/login", managementKey)

	refreshAndCheck := func(authIndex, wantUA string) {
		t.Helper()
		mu.Lock()
		observed = nil
		mu.Unlock()

		resp, payload := doJSON(t, client, http.MethodPost, appServer.URL+"/api/v1/management/quota/refresh", fmt.Sprintf(`{"auth_index":%q}`, authIndex))
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("refresh %s status=%d payload=%s", authIndex, resp.StatusCode, string(payload))
		}
		mu.Lock()
		calls := slices.Clone(observed)
		mu.Unlock()
		var sawUsage, sawResetCredits bool
		for _, call := range calls {
			if call.userAgent != wantUA {
				t.Errorf("%s %s User-Agent = %q, want %q", authIndex, call.url, call.userAgent, wantUA)
			}
			if call.auth != management.QuotaTokenPlaceholder {
				t.Errorf("%s %s Authorization = %q, want CPA placeholder", authIndex, call.url, call.auth)
			}
			if call.url == quota.CodexUsageURL {
				sawUsage = true
			}
			if call.url == quota.CodexResetCreditsURL {
				sawResetCredits = true
			}
		}
		if !sawUsage || !sawResetCredits {
			t.Fatalf("%s missing expected calls: usage=%v resetCredits=%v (calls=%+v)", authIndex, sawUsage, sawResetCredits, calls)
		}
	}

	// 1. Custom UA credential uses customUA on both wham/usage and wham/rate-limit-reset-credits.
	refreshAndCheck("codex-custom", customUA)
	// 2. Credential without UA override uses updated default CodexUserAgent.
	refreshAndCheck("codex-default", quota.CodexUserAgent)
	// 3. Repeat refresh reuses watermark cache without re-downloading.
	refreshAndCheck("codex-custom", customUA)
	mu.Lock()
	customDownloadsBeforePatch := downloadCounts["codex-custom.json"]
	mu.Unlock()
	if customDownloadsBeforePatch != 1 {
		t.Fatalf("custom downloads before patch = %d, want 1 (watermark cache hit)", customDownloadsBeforePatch)
	}

	// 4. Updating headers.User-Agent via PATCH /auth-files/fields invalidates cache immediately.
	patchResp, patchBody := doJSON(t, client, http.MethodPatch, appServer.URL+"/api/v1/management/auth-files/fields",
		fmt.Sprintf(`{"name":"codex-custom.json","auth_index":"codex-custom","headers":{"User-Agent":%q}}`, rotatedUA))
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("patch UA status=%d body=%s", patchResp.StatusCode, string(patchBody))
	}
	refreshAndCheck("codex-custom", rotatedUA)

	// 5. Removing headers.User-Agent restores the built-in fallback immediately.
	clearResp, clearBody := doJSON(t, client, http.MethodPatch, appServer.URL+"/api/v1/management/auth-files/fields",
		`{"name":"codex-custom.json","auth_index":"codex-custom","headers":{"User-Agent":""}}`)
	if clearResp.StatusCode != http.StatusOK {
		t.Fatalf("clear UA status=%d body=%s", clearResp.StatusCode, string(clearBody))
	}
	refreshAndCheck("codex-custom", quota.CodexUserAgent)
}

func TestQuotaRefreshSurfacesSnapshotPersistFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	var mu sync.Mutex
	claudeEmail := "alice@example.test"
	claudeName := "claude-alice.json"
	claudeUsagePct := 20.0

	var handler *Handler
	client, baseURL, repo := startDashboardTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/credentials":
			mu.Lock()
			cEmail, cName := claudeEmail, claudeName
			mu.Unlock()
			fmt.Fprintf(w, `{"files":[
				{"name":"codex-main.json","auth_index":"codex-persist-fail","type":"codex","provider":"codex","email":"dev@example.test"},
				{"name":"codex-fresh.json","auth_index":"codex-no-prior","type":"codex","provider":"codex","email":"fresh@example.test"},
				{"name":%q,"auth_index":"claude-replaced","type":"claude","provider":"claude","email":%q}
			]}`, cName, cEmail)
		case "/v8/management/requests/api-call":
			var payload struct {
				AuthIndex string `json:"auth_index"`
				URL       string `json:"url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			switch {
			case payload.AuthIndex == "claude-replaced" && strings.Contains(payload.URL, "/api/oauth/profile"):
				io.WriteString(w, `{"status_code":200,"body":{"account":{"has_claude_pro":true}}}`)
			case payload.AuthIndex == "claude-replaced" && strings.Contains(payload.URL, "/api/oauth/usage"):
				mu.Lock()
				pct := claudeUsagePct
				mu.Unlock()
				fmt.Fprintf(w, `{"status_code":200,"body":{"five_hour":{"utilization":%.0f,"resets_at":%q}}}`,
					pct, time.Now().UTC().Add(4*time.Hour).Format(time.RFC3339))
			case payload.AuthIndex == "claude-replaced" && strings.Contains(payload.URL, "reset"):
				io.WriteString(w, `{"status_code":200,"body":{"eligible":false,"grants":[]}}`)
			default:
				io.WriteString(w, `{"status_code":200,"body":{"plan_type":"plus","rate_limit":{"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_after_seconds":14400}}}}`)
			}
		default:
			io.WriteString(w, `{}`)
		}
	}, func(h *Handler) {
		handler = h
		zero := time.Duration(0)
		h.claudeResetGrantsDelay = &zero
	})

	// Prime the Claude gate with Alice's reading, then replace its stored snapshot with a legacy
	// (empty owner_fingerprint) snapshot and swap CPA's auth_index to Bob.
	respPrime, primeBody := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/quota/refresh", `{"auth_index":"claude-replaced"}`)
	if respPrime.StatusCode != http.StatusOK {
		t.Fatalf("prime claude refresh status=%d body=%s", respPrime.StatusCode, string(primeBody))
	}
	if _, err := repo.SQL().Exec(`UPDATE quota_snapshots SET owner_fingerprint = '' WHERE auth_index = 'claude-replaced'`); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	claudeEmail = "bob@example.test"
	claudeName = "claude-bob.json"
	claudeUsagePct = 5.0
	mu.Unlock()

	// Seed an older Codex snapshot (with prior WarmupEvidence) that has outlived its reset.
	priorObserved := handler.now().Add(-16 * time.Hour).UnixMilli()
	priorReset := handler.now().Add(-12 * time.Hour).UnixMilli()
	priorWarmupJSON := fmt.Sprintf(`{"observed_at_ms":%d,"five_hour":{"used_percent":80,"reset_at_ms":%d}}`, priorObserved, priorReset)
	if err := repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
		AuthIndex:        "codex-persist-fail",
		Provider:         "codex",
		Status:           "healthy",
		PlanType:         "plus",
		WindowsJSON:      fmt.Sprintf(`[{"id":"five_hour","label":"5h","kind":"five_hour","scope":"standard","used_percent":80,"remaining_percent":20,"period_hours":5,"reset_at_ms":%d,"reset_accuracy":"exact"}]`, priorReset),
		WarmupJSON:       priorWarmupJSON,
		OwnerFingerprint: headerCredentialIdentity(management.AuthFile{Name: "codex-main.json", AuthIndex: "codex-persist-fail", Type: "codex", Provider: "codex", Email: "dev@example.test"}),
		ObservedAtMS:     priorObserved,
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate a storage failure during snapshot persistence (e.g., schema drift or DB write error).
	if _, err := repo.SQL().Exec(`CREATE TRIGGER reject_quota_snapshot_insert BEFORE INSERT ON quota_snapshots
		WHEN NEW.auth_index IN ('codex-persist-fail', 'codex-no-prior', 'claude-replaced')
		BEGIN SELECT RAISE(ABORT, 'simulated quota persistence failure'); END`); err != nil {
		t.Fatal(err)
	}

	// 1. Single-target POST /quota/refresh must return 500 with stable error code instead of 200 OK.
	resp, body := doJSON(t, client, http.MethodPost, baseURL+"/omc/api/v1/management/quota/refresh", `{"auth_index":"codex-persist-fail"}`)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("single refresh status = %d, want 500; body=%s", resp.StatusCode, string(body))
	}
	if !strings.Contains(string(body), quotaSnapshotPersistFailedCode) {
		t.Fatalf("single refresh missing code %q: %s", quotaSnapshotPersistFailedCode, string(body))
	}
	if strings.Contains(string(body), "simulated quota persistence failure") {
		t.Fatalf("single refresh leaked raw SQLite error: %s", string(body))
	}

	postBatchSSE := func(authIndexes string) string {
		t.Helper()
		sseReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/omc/api/v1/management/quota/refresh",
			bytes.NewBufferString(authIndexes))
		if err != nil {
			t.Fatal(err)
		}
		sseReq.Header.Set("Content-Type", "application/json")
		sseReq.Header.Set("Accept", "text/event-stream")
		sseResp, err := client.Do(sseReq)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(sseResp.Body)
		sseResp.Body.Close()
		if sseResp.StatusCode != http.StatusOK {
			t.Fatalf("batch SSE status = %d, want 200; body=%s", sseResp.StatusCode, string(raw))
		}
		return string(raw)
	}

	decodeFirstSSEQuota := func(sseBody string) (string, quota.NormalizedQuota) {
		t.Helper()
		for _, line := range strings.Split(sseBody, "\n") {
			if strings.HasPrefix(line, "data: ") {
				rawJSON := strings.TrimPrefix(line, "data: ")
				var parsed quota.NormalizedQuota
				if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
					t.Fatalf("decode SSE quota frame: %v; raw=%s", err, rawJSON)
				}
				return rawJSON, parsed
			}
		}
		t.Fatalf("SSE response had no data frame: %s", sseBody)
		return "", quota.NormalizedQuota{}
	}

	// 2. Batch SSE refresh with prior snapshot restores prior windows and prior WarmupEvidence
	// instead of flashing unpersisted live values or mixing live WarmupEvidence with prior windows.
	priorRaw, priorGot := decodeFirstSSEQuota(postBatchSSE(`{"auth_indexes":["codex-persist-fail"]}`))
	if priorGot.Status != "stale" || priorGot.Error != quotaSnapshotPersistFailedCode || priorGot.ObservedAtMS != priorObserved {
		t.Fatalf("batch SSE refresh with prior = status:%q error:%q observed:%d, want stale/%s/%d; raw=%s",
			priorGot.Status, priorGot.Error, priorGot.ObservedAtMS, quotaSnapshotPersistFailedCode, priorObserved, priorRaw)
	}
	if len(priorGot.Windows) != 1 || priorGot.Windows[0].RemainingPercent == nil || *priorGot.Windows[0].RemainingPercent != 20 {
		t.Fatalf("batch SSE refresh did not restore prior windows: %+v", priorGot.Windows)
	}
	if priorGot.WarmupEvidence == nil || priorGot.WarmupEvidence.ObservedAtMS != priorObserved || priorGot.WarmupEvidence.FiveHour.UsedPercent == nil || *priorGot.WarmupEvidence.FiveHour.UsedPercent != 80 {
		t.Fatalf("batch SSE refresh did not restore prior warmup_evidence: %+v", priorGot.WarmupEvidence)
	}

	// 3. Batch SSE refresh with NO prior snapshot emits status=error, "windows":[], and no warmup_evidence.
	noPriorRaw, noPriorGot := decodeFirstSSEQuota(postBatchSSE(`{"auth_indexes":["codex-no-prior"]}`))
	if noPriorGot.Status != "error" || noPriorGot.Error != quotaSnapshotPersistFailedCode || noPriorGot.WarmupEvidence != nil {
		t.Fatalf("batch SSE no-prior refresh = status:%q error:%q warmup:%+v; raw=%s",
			noPriorGot.Status, noPriorGot.Error, noPriorGot.WarmupEvidence, noPriorRaw)
	}
	if !strings.Contains(noPriorRaw, `"windows":[]`) || strings.Contains(noPriorRaw, `"windows":null`) {
		t.Fatalf("batch SSE no-prior refresh must serialize windows as []: %s", noPriorRaw)
	}

	// 4. Replaced Claude credential whose legacy snapshot was rejected by the Claude gate must NOT
	// restore the previous owner's windows or plan on persistence failure.
	replacedRaw, replacedGot := decodeFirstSSEQuota(postBatchSSE(`{"auth_indexes":["claude-replaced"]}`))
	if replacedGot.Status != "error" || replacedGot.Error != quotaSnapshotPersistFailedCode || replacedGot.Plan != nil || len(replacedGot.Windows) != 0 {
		t.Fatalf("replaced Claude credential leaked predecessor observation: %+v; raw=%s", replacedGot, replacedRaw)
	}
	if !strings.Contains(replacedRaw, `"windows":[]`) || strings.Contains(replacedRaw, `"windows":null`) {
		t.Fatalf("replaced Claude credential must serialize windows as []: %s", replacedRaw)
	}

	// 5. Overview must reflect the failed refresh attempt alongside the preserved prior snapshot.
	overviewResp, overviewRaw := getJSON(t, client, baseURL+"/omc/api/v1/management/quota")
	if overviewResp.StatusCode != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", overviewResp.StatusCode, string(overviewRaw))
	}
	var overview struct {
		Quotas []QuotaItemDTO `json:"quotas"`
	}
	if err := json.Unmarshal(overviewRaw, &overview); err != nil {
		t.Fatalf("decode overview: %v %s", err, string(overviewRaw))
	}
	var got *QuotaItemDTO
	for i := range overview.Quotas {
		if overview.Quotas[i].AuthIndex == "codex-persist-fail" {
			got = &overview.Quotas[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("codex-persist-fail missing from overview: %s", string(overviewRaw))
	}
	if got.Status != "stale" || got.LastRefresh == nil || got.LastRefresh.Outcome != repository.QuotaRefreshAttemptFailed || got.LastRefresh.Error != quotaSnapshotPersistFailedCode {
		t.Fatalf("overview after persist failure = status:%q last_refresh:%+v, want stale + failed attempt", got.Status, got.LastRefresh)
	}
	if got.ObservedAtMS != priorObserved {
		t.Fatalf("observed_at_ms = %d, want preserved prior %d", got.ObservedAtMS, priorObserved)
	}
}
