package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
)

// quotaAutoRefreshFixture is a gateway listing one credential per scheduling case and
// counting the usage reads and cooldown resets it is asked to make, per credential.
type quotaAutoRefreshFixture struct {
	mu               sync.Mutex
	reads            map[string]int
	resets           map[string]int
	isUsageFailed    bool
	isUsageExhausted bool
}

func (f *quotaAutoRefreshFixture) usageReads(authIndex string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[authIndex]
}

func (f *quotaAutoRefreshFixture) cooldownResets(authIndex string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resets[authIndex]
}

func newQuotaAutoRefreshHandler(t *testing.T, fixture *quotaAutoRefreshFixture) *Handler {
	t.Helper()
	const managementKey = "management-secret"
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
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
			_, _ = writer.Write([]byte("observability:\n  logs:\n    debug: false\n"))
		case "/v8/management/config":
			_, _ = writer.Write([]byte(`{"observability":{"logs":{"debug":false}}}`))
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files": [
				{"id": "f-reset", "name": "codex-reset.json", "auth_index": "codex-reset", "type": "codex", "provider": "codex"},
				{"id": "f-fresh", "name": "codex-fresh.json", "auth_index": "codex-fresh", "type": "codex", "provider": "codex"},
				{"id": "f-unread", "name": "codex-unread.json", "auth_index": "codex-unread", "type": "codex", "provider": "codex"},
				{"id": "f-off", "name": "codex-off.json", "auth_index": "codex-off", "type": "codex", "provider": "codex", "disabled": true},
				{"id": "f-meta", "name": "meta.json", "auth_index": "meta-reset", "type": "meta", "provider": "meta"},
				{"id": "f-dup-1", "name": "dup-1.json", "auth_index": "codex-dup", "type": "codex", "provider": "codex"},
				{"id": "f-dup-2", "name": "dup-2.json", "auth_index": "codex-dup", "type": "codex", "provider": "codex"}
			]}`))
		case "/v8/management/requests/api-call":
			var payload struct {
				AuthIndex string `json:"auth_index"`
				URL       string `json:"url"`
			}
			_ = json.NewDecoder(request.Body).Decode(&payload)
			if !strings.Contains(payload.URL, "backend-api/wham/usage") {
				_, _ = writer.Write([]byte(`{"status_code": 404, "body": {}}`))
				return
			}
			fixture.mu.Lock()
			fixture.reads[payload.AuthIndex]++
			isFailed := fixture.isUsageFailed
			usedPercent := 3
			if fixture.isUsageExhausted {
				usedPercent = 100
			}
			fixture.mu.Unlock()
			if isFailed {
				_, _ = writer.Write([]byte(`{"status_code": 500, "body": {"message": "upstream unavailable"}}`))
				return
			}
			_, _ = fmt.Fprintf(writer, `{"status_code": 200, "body": {
				"plan_type": "pro",
				"rate_limit": {"primary_window": {"used_percent": %d, "limit_window_seconds": 18000, "reset_after_seconds": 18000}}
			}}`, usedPercent)
		case "/v8/management/config/oauth/model-alias":
			// One provider-wide rule, so a cooldown stored before CPA resolved it is read as the
			// upstream model it reaches.
			_, _ = writer.Write([]byte(`{"codex":[{"name":"gpt-5","alias":"GPT-5-Fast"}]}`))
		case "/v8/management/routing/cooldown/reset":
			var payload struct {
				AuthIndex string `json:"auth_index"`
			}
			_ = json.NewDecoder(request.Body).Decode(&payload)
			fixture.mu.Lock()
			if fixture.resets == nil {
				fixture.resets = map[string]int{}
			}
			fixture.resets[payload.AuthIndex]++
			fixture.mu.Unlock()
			_, _ = writer.Write([]byte(`{}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(cpaServer.Close)

	handler := testHandler(t, "")
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := handler.repo.UpsertInstance(context.Background(), domain.CPAInstance{
		ID: "default", Name: "Default", BaseURL: cpaServer.URL,
		UsageAddr:               strings.TrimPrefix(cpaServer.URL, "http://"),
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return handler
}

func saveAutoRefreshSnapshot(t *testing.T, handler *Handler, authIndex, provider string, observedAtMS, resetAtMS int64) {
	t.Helper()
	windows := fmt.Sprintf(`[{"id":"five_hour","label":"5h","scope":"standard","used_percent":100,"reset_at_ms":%d}]`, resetAtMS)
	if err := handler.repo.SaveQuotaSnapshot(context.Background(), repository.QuotaSnapshotRecord{
		AuthIndex: authIndex, Provider: provider, Status: "exhausted", WindowsJSON: windows, ObservedAtMS: observedAtMS,
	}); err != nil {
		t.Fatal(err)
	}
}

func setAutoRefreshPolicy(t *testing.T, handler *Handler, policy string) {
	t.Helper()
	if err := handler.repo.PutPreference(context.Background(), repository.PreferenceQuotaAutoRefresh, policy); err != nil {
		t.Fatal(err)
	}
}

func TestQuotaAutoRefreshDefaultsReadResetsAndASixHourSchedule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	hour := time.Hour.Milliseconds()
	saveAutoRefreshSnapshot(t, handler, "codex-reset", "codex", nowMS-2*hour, nowMS-2*time.Minute.Milliseconds())
	saveAutoRefreshSnapshot(t, handler, "codex-fresh", "codex", nowMS-5*hour, nowMS+4*hour)

	// No stored policy: the reset credential is read after its reset, the one nobody has
	// read is read on schedule, and a five-hour-old reading is not yet six hours old.
	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.Due != 2 || round.Refreshed != 2 || round.ByReset != 1 {
		t.Fatalf("default round = %+v err=%v", round, err)
	}
	for authIndex, want := range map[string]int{"codex-reset": 1, "codex-unread": 1, "codex-fresh": 0, "codex-off": 0, "meta-reset": 0, "codex-dup": 0} {
		if got := fixture.usageReads(authIndex); got != want {
			t.Errorf("%s read %d times, want %d", authIndex, got, want)
		}
	}
}

func TestQuotaAutoRefreshReadsOnceAfterAReset(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	hour := time.Hour.Milliseconds()
	saveAutoRefreshSnapshot(t, handler, "codex-reset", "codex", nowMS-5*hour, nowMS-2*time.Minute.Milliseconds())
	saveAutoRefreshSnapshot(t, handler, "codex-fresh", "codex", nowMS-hour, nowMS+4*hour)
	saveAutoRefreshSnapshot(t, handler, "codex-off", "codex", nowMS-5*hour, nowMS-2*time.Minute.Milliseconds())
	saveAutoRefreshSnapshot(t, handler, "meta-reset", "meta", nowMS-5*hour, nowMS-2*time.Minute.Milliseconds())
	saveAutoRefreshSnapshot(t, handler, "codex-dup", "codex", nowMS-5*hour, nowMS-2*time.Minute.Milliseconds())

	setAutoRefreshPolicy(t, handler, `{"interval_minutes":0,"refresh_on_reset":true}`)
	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if round.Due != 1 || round.Refreshed != 1 || round.ByReset != 1 || round.Failed != 0 {
		t.Fatalf("round = %+v, want exactly the reset credential read", round)
	}
	for authIndex, want := range map[string]int{"codex-reset": 1, "codex-fresh": 0, "codex-unread": 0, "codex-off": 0, "meta-reset": 0, "codex-dup": 0} {
		if got := fixture.usageReads(authIndex); got != want {
			t.Errorf("%s read %d times, want %d", authIndex, got, want)
		}
	}
	snapshots, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-reset"})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot := snapshots["codex-reset"]; snapshot.ObservedAtMS < nowMS || snapshot.Status != "healthy" {
		t.Fatalf("stored reading = %+v, want a fresh healthy observation", snapshot)
	}

	// The fresh reading's reset is hours away, so the next tick has nothing to do.
	if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.Due != 0 {
		t.Fatalf("second round = %+v err=%v, want nothing due", round, err)
	}
	if got := fixture.usageReads("codex-reset"); got != 1 {
		t.Fatalf("codex-reset read %d times, want 1", got)
	}
}

func TestQuotaAutoRefreshDoesNotRepeatAFailedRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}, isUsageFailed: true}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	observedAtMS := nowMS - 5*time.Hour.Milliseconds()
	saveAutoRefreshSnapshot(t, handler, "codex-reset", "codex", observedAtMS, nowMS-2*time.Minute.Milliseconds())
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":0,"refresh_on_reset":true}`)

	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.Due != 1 || round.Failed != 1 || round.Refreshed != 0 {
		t.Fatalf("round = %+v err=%v, want one failed read", round, err)
	}
	snapshots, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-reset"})
	if err != nil {
		t.Fatal(err)
	}
	if snapshots["codex-reset"].ObservedAtMS != observedAtMS {
		t.Fatalf("a failed read replaced the stored observation: %+v", snapshots["codex-reset"])
	}
	if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.Due != 0 {
		t.Fatalf("second round = %+v err=%v, want the failed read not repeated", round, err)
	}
	if got := fixture.usageReads("codex-reset"); got != 1 {
		t.Fatalf("codex-reset read %d times, want 1", got)
	}
}

func TestQuotaAutoRefreshFollowsTheStoredPolicy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	saveAutoRefreshSnapshot(t, handler, "codex-reset", "codex", nowMS-5*time.Hour.Milliseconds(), nowMS-2*time.Minute.Milliseconds())
	saveAutoRefreshSnapshot(t, handler, "codex-fresh", "codex", nowMS-10*time.Minute.Milliseconds(), nowMS+4*time.Hour.Milliseconds())

	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`); err != nil {
		t.Fatal(err)
	}
	if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.Due != 0 || fixture.usageReads("codex-reset") != 0 {
		t.Fatalf("disabled policy round = %+v err=%v reads=%d", round, err, fixture.usageReads("codex-reset"))
	}

	// A schedule reads every enabled credential whose reading is older than the interval,
	// including one nobody has read yet.
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":60,"refresh_on_reset":false}`); err != nil {
		t.Fatal(err)
	}
	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.Due != 2 || round.Refreshed != 2 || round.ByReset != 0 {
		t.Fatalf("scheduled round = %+v err=%v", round, err)
	}
	for authIndex, want := range map[string]int{"codex-reset": 1, "codex-unread": 1, "codex-fresh": 0, "codex-off": 0, "meta-reset": 0, "codex-dup": 0} {
		if got := fixture.usageReads(authIndex); got != want {
			t.Errorf("%s read %d times, want %d", authIndex, got, want)
		}
	}
}

func TestQuotaAutoRefreshPreferenceIsValidatedOnWrite(t *testing.T) {
	t.Parallel()
	handler := testHandler(t, "")
	server := httptest.NewServer(handler.Router())
	defer server.Close()
	client := signedInClient(t, server.URL+"/api/auth/login", "management-secret")

	put := func(body string) (int, string) {
		t.Helper()
		request, err := http.NewRequest(http.MethodPut, server.URL+"/api/v1/preferences/"+repository.PreferenceQuotaAutoRefresh, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var decoded map[string]any
		_ = json.NewDecoder(response.Body).Decode(&decoded)
		message, _ := decoded["error"].(string)
		return response.StatusCode, message
	}
	for _, body := range []string{`{}`, `{"interval_minutes":1,"refresh_on_reset":true}`, `{"interval_minutes":30}`, `true`} {
		if status, message := put(body); status != http.StatusBadRequest || message != "invalid_quota_auto_refresh" {
			t.Fatalf("%s: status=%d error=%q, want 400 invalid_quota_auto_refresh", body, status, message)
		}
	}
	if status, _ := put(`{"interval_minutes":30,"refresh_on_reset":false}`); status != http.StatusOK {
		t.Fatalf("valid policy status = %d", status)
	}
	stored, isStored, err := handler.repo.GetPreference(context.Background(), repository.PreferenceQuotaAutoRefresh)
	if err != nil || !isStored || stored != `{"interval_minutes":30,"refresh_on_reset":false}` {
		t.Fatalf("stored=%q found=%t err=%v", stored, isStored, err)
	}
}

func TestQuotaAutoRefreshClearsOnlyRecoveredCooldowns(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	hour := time.Hour.Milliseconds()
	insertCooldown := func(eventKey, authIndex string, recoverAtMS int64) {
		t.Helper()
		insertAutoRefreshCooldown(t, handler, eventKey, authIndex, recoverAtMS, nowMS-24*hour)
	}
	// Recovered seven hours ago, outside the 6-hour lookback of the cooldown display.
	insertCooldown("fresh-expired", "codex-fresh", nowMS-7*hour)
	insertCooldown("unread-future", "codex-unread", nowMS+hour)
	// An older cooldown has passed, but a newer one still blocks the credential.
	insertCooldown("reset-past", "codex-reset", nowMS-7*hour)
	insertCooldown("reset-future", "codex-reset", nowMS+hour)
	// No stored readings and no schedule, so a cooldown is the only thing that can be due.
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":0,"refresh_on_reset":true}`)

	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.Due != 1 || round.CooldownsCleared != 1 || round.Failed != 0 || round.Refreshed != 0 {
		t.Fatalf("round = %+v err=%v, want only the recovered cooldown cleared", round, err)
	}
	for authIndex, want := range map[string]int{"codex-fresh": 1, "codex-unread": 0, "codex-reset": 0} {
		if got := fixture.cooldownResets(authIndex); got != want {
			t.Errorf("%s reset %d times, want %d", authIndex, got, want)
		}
	}
	var remaining int
	if err := handler.repo.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM error_events WHERE quota_exceeded = 1 AND auth_index = 'codex-fresh'`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("codex-fresh keeps %d rows of cooldown evidence, want 0", remaining)
	}
	if err := handler.repo.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM error_events WHERE quota_exceeded = 1 AND auth_index IN ('codex-unread', 'codex-reset')`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 3 {
		t.Fatalf("still-blocked credentials keep %d rows of cooldown evidence, want 3", remaining)
	}
	if clears := automaticCooldownClears(t, handler); len(clears) != 1 || clears["codex-fresh"] != "recovery_time_passed" {
		t.Fatalf("audited automatic clears = %v, want only codex-fresh after its recovery time", clears)
	}

	if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.Due != 0 {
		t.Fatalf("second round = %+v err=%v, want nothing due", round, err)
	}
}

// insertAutoRefreshCooldown stores the quota_exceeded evidence CPA leaves after a usage-limit 429.
func insertAutoRefreshCooldown(t *testing.T, handler *Handler, eventKey, authIndex string, recoverAtMS, timestampMS int64) {
	t.Helper()
	if _, err := handler.repo.SQL().ExecContext(context.Background(), `
		INSERT INTO error_events (
			instance_id, event_key, provider, model, auth_index, status_code, body,
			retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
			quota_reason, next_recover_at_ms, timestamp_ms, created_at_ms
		) VALUES (
			'default', ?, 'codex', 'gpt-5', ?, 429, 'usage limit reached',
			1, 'active', 0, 0, 1, 'usage_limit_reached', ?, ?, ?
		)
	`, eventKey, authIndex, recoverAtMS, timestampMS, timestampMS); err != nil {
		t.Fatalf("insert %s failed: %v", eventKey, err)
	}
}

func cooldownEvidenceRows(t *testing.T, handler *Handler, authIndex string) int {
	t.Helper()
	var rows int
	if err := handler.repo.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM error_events WHERE quota_exceeded = 1 AND auth_index = ?`, authIndex).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestQuotaAutoRefreshDoesNotClearExpiredCredentialWithActiveModel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	insertAutoRefreshCooldown(t, handler, "expired-global-active-model", "codex-fresh", nowMS-60000, nowMS-120000)
	_, err := handler.repo.SQL().ExecContext(ctx, `UPDATE error_events SET cooldown_model = 'gpt-5', model_quota_exceeded = 1, model_next_recover_at_ms = ? WHERE event_key = 'expired-global-active-model'`, nowMS+60000)
	if err != nil {
		t.Fatal(err)
	}
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":0,"refresh_on_reset":true}`)
	if _, err := handler.runQuotaAutoRefreshRound(ctx); err != nil {
		t.Fatal(err)
	}
	if got := fixture.cooldownResets("codex-fresh"); got != 0 {
		t.Fatalf("active model was reset %d times", got)
	}
}

func TestQuotaOverviewReportsModelCooldownWithoutBlockingCredential(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	_, err := handler.repo.SQL().ExecContext(ctx, `INSERT INTO error_events (instance_id,event_key,auth_index,cooldown_model,model_quota_exceeded,model_next_recover_at_ms,model_backoff_level,timestamp_ms,created_at_ms) VALUES ('default','model-only','codex-unread','gpt-5',1,?,6,?,?)`, nowMS+60000, nowMS, nowMS)
	if err != nil {
		t.Fatal(err)
	}
	client, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	overview, err := handler.buildQuotaOverview(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range overview.Quotas {
		if item.AuthIndex != "codex-unread" {
			continue
		}
		if item.ActiveCooldown != nil || item.Status == "cooldown" || len(item.ModelCooldowns) != 1 || item.ModelCooldowns[0].Model != "gpt-5" || item.ModelCooldowns[0].BackoffLevel != 6 {
			t.Fatalf("overview item = %+v", item)
		}
		router := chi.NewRouter()
		router.Get("/quota/{authIndex}", handler.getCredentialQuotaDetail)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/quota/codex-unread", nil))
		var detail struct {
			Quota struct {
				ModelCooldowns []struct {
					Model        string `json:"model"`
					BackoffLevel int    `json:"backoff_level"`
				} `json:"model_cooldowns"`
			} `json:"quota"`
		}
		if response.Code != http.StatusOK {
			t.Fatalf("detail HTTP status = %d, body = %s", response.Code, response.Body.String())
		}
		if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil || len(detail.Quota.ModelCooldowns) != 1 || detail.Quota.ModelCooldowns[0].Model != "gpt-5" || detail.Quota.ModelCooldowns[0].BackoffLevel != 6 {
			t.Fatalf("detail = %+v, %v", detail, err)
		}
		return
	}
	t.Fatal("missing codex-unread")
}

// CPA keys a model cooldown by the model an alias reaches, and only compared those keys without
// case after OMC had already stored events: both spellings of one model must read as one
// resting model, with the later recovery time and the newest spelling.
func TestQuotaOverviewMergesCooldownSpellingsOfOneModel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	handler := newQuotaAutoRefreshHandler(t, &quotaAutoRefreshFixture{reads: map[string]int{}})
	nowMS := time.Now().UnixMilli()
	insertCooldown := func(eventKey, model string, recordedAtMS, recoverAtMS int64) {
		t.Helper()
		if _, err := handler.repo.SQL().ExecContext(ctx, `INSERT INTO error_events (instance_id,event_key,auth_index,cooldown_model,model_quota_exceeded,model_next_recover_at_ms,model_backoff_level,timestamp_ms,created_at_ms) VALUES ('default',?,'codex-unread',?,1,?,6,?,?)`,
			eventKey, model, recoverAtMS, recordedAtMS, nowMS); err != nil {
			t.Fatal(err)
		}
	}
	insertCooldown("alias-row", "GPT-5-Fast", nowMS-60_000, nowMS+30*60_000)
	insertCooldown("canonical-row", "gpt-5", nowMS-30_000, nowMS+10*60_000)

	client, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	overview, err := handler.buildQuotaOverview(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range overview.Quotas {
		if item.AuthIndex != "codex-unread" {
			continue
		}
		if len(item.ModelCooldowns) != 1 || item.ModelCooldowns[0].Model != "gpt-5" || item.ModelCooldowns[0].RecoverAtMS == nil || *item.ModelCooldowns[0].RecoverAtMS != nowMS+30*60_000 {
			t.Fatalf("overview model cooldowns = %+v", item.ModelCooldowns)
		}
		router := chi.NewRouter()
		router.Get("/quota/{authIndex}", handler.getCredentialQuotaDetail)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/quota/codex-unread", nil))
		var detail struct {
			Quota struct {
				ModelCooldowns []struct {
					Model       string `json:"model"`
					RecoverAtMS *int64 `json:"recover_at_ms"`
				} `json:"model_cooldowns"`
			} `json:"quota"`
		}
		if response.Code != http.StatusOK {
			t.Fatalf("detail HTTP status = %d, body = %s", response.Code, response.Body.String())
		}
		if err := json.Unmarshal(response.Body.Bytes(), &detail); err != nil || len(detail.Quota.ModelCooldowns) != 1 {
			t.Fatalf("detail = %+v, %v", detail, err)
		}
		if got := detail.Quota.ModelCooldowns[0]; got.Model != "gpt-5" || got.RecoverAtMS == nil || *got.RecoverAtMS != nowMS+30*60_000 {
			t.Fatalf("detail model cooldown = %+v", got)
		}
		return
	}
	t.Fatal("missing codex-unread")
}

func TestQuotaReadDoesNotClearActiveModelCooldown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	insertAutoRefreshCooldown(t, handler, "global-and-model", "codex-unread", nowMS+time.Hour.Milliseconds(), nowMS-1000)
	_, err := handler.repo.SQL().ExecContext(ctx, `UPDATE error_events SET cooldown_model = 'gpt-5', model_quota_exceeded = 1, model_next_recover_at_ms = ? WHERE event_key = 'global-and-model'`, nowMS+time.Hour.Milliseconds())
	if err != nil {
		t.Fatal(err)
	}
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":60,"refresh_on_reset":false}`)
	if _, err := handler.runQuotaAutoRefreshRound(ctx); err != nil {
		t.Fatal(err)
	}
	if got := fixture.cooldownResets("codex-unread"); got != 0 {
		t.Fatalf("active model was reset %d times", got)
	}
	if rows := cooldownEvidenceRows(t, handler, "codex-unread"); rows != 1 {
		t.Fatalf("global evidence rows = %d, want 1", rows)
	}
}

func TestQuotaReadKeepsACredentialResetWhileAnotherModelMayBeResting(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	insertAutoRefreshCooldown(t, handler, "mirrored-credential", "codex-unread", nowMS+time.Hour.Milliseconds(), nowMS-1000)
	// A credential quota mirrored onto its model exposes no independent model limit,
	// so the row is excluded from the model-scoped view; CPA can still hold one
	// beneath it, which is why the credential reset must not run either.
	_, err := handler.repo.SQL().ExecContext(ctx, `UPDATE error_events SET cooldown_model = 'gpt-5', model_quota_exceeded = 1, model_quota_inherited = 1, model_next_recover_at_ms = ? WHERE event_key = 'mirrored-credential'`, nowMS+time.Hour.Milliseconds())
	if err != nil {
		t.Fatal(err)
	}
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":60,"refresh_on_reset":false}`)

	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if round.Refreshed == 0 {
		t.Fatalf("round = %+v, want a restored read to reach the release path", round)
	}
	if got := fixture.cooldownResets("codex-unread"); got != 0 {
		t.Fatalf("codex-unread reset %d times, want the credential reset withheld", got)
	}
	if rows := cooldownEvidenceRows(t, handler, "codex-unread"); rows != 1 {
		t.Fatalf("codex-unread keeps %d rows of cooldown evidence, want 1", rows)
	}
}

func TestQuotaReadReleasesACooldownOnceCapacityIsBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	hour := time.Hour.Milliseconds()
	// The provider reset the quota early: CPA still holds a recovery time days away.
	insertAutoRefreshCooldown(t, handler, "unread-reset-early", "codex-unread", nowMS+96*hour, nowMS-hour)
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":60,"refresh_on_reset":false}`)

	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.Refreshed != 3 || round.Failed != 0 {
		t.Fatalf("round = %+v err=%v, want the three unread credentials read", round, err)
	}
	for authIndex, want := range map[string]int{"codex-unread": 1, "codex-reset": 0, "codex-fresh": 0} {
		if got := fixture.cooldownResets(authIndex); got != want {
			t.Errorf("%s reset %d times, want %d", authIndex, got, want)
		}
	}
	if rows := cooldownEvidenceRows(t, handler, "codex-unread"); rows != 0 {
		t.Fatalf("codex-unread keeps %d rows of cooldown evidence, want 0", rows)
	}
	snapshots, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-unread"})
	if err != nil {
		t.Fatal(err)
	}
	if status := snapshots["codex-unread"].Status; status != "healthy" {
		t.Fatalf("stored reading status = %q, want healthy", status)
	}
	if clears := automaticCooldownClears(t, handler); len(clears) != 1 || clears["codex-unread"] != "capacity_restored" {
		t.Fatalf("audited automatic clears = %v, want only codex-unread after its read", clears)
	}
}

func TestQuotaReadKeepsTheCooldownWhileAWindowIsUsedUp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}, isUsageExhausted: true}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	nowMS := time.Now().UnixMilli()
	hour := time.Hour.Milliseconds()
	insertAutoRefreshCooldown(t, handler, "unread-exhausted", "codex-unread", nowMS+hour, nowMS-hour)
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":60,"refresh_on_reset":false}`)

	if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.Refreshed != 3 {
		t.Fatalf("round = %+v err=%v, want the three unread credentials read", round, err)
	}
	if got := fixture.cooldownResets("codex-unread"); got != 0 {
		t.Fatalf("codex-unread reset %d times, want 0", got)
	}
	if rows := cooldownEvidenceRows(t, handler, "codex-unread"); rows != 1 {
		t.Fatalf("codex-unread keeps %d rows of cooldown evidence, want 1", rows)
	}
	if clears := automaticCooldownClears(t, handler); len(clears) != 0 {
		t.Fatalf("audited automatic clears = %v, want none", clears)
	}
}

// automaticCooldownClears lists the audited automatic releases as auth_index -> reason.
func automaticCooldownClears(t *testing.T, handler *Handler) map[string]string {
	t.Helper()
	events, err := handler.repo.ListAuditEvents(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	clears := map[string]string{}
	for _, event := range events {
		if event.Action == "quota.clear_cooldown.automatic" && event.Result == "success" {
			clears[event.TargetID], _ = event.Details["reason"].(string)
		}
	}
	return clears
}

func TestQuotaRefreshPublishesManagementQuotaStateSync(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	fixture := &quotaAutoRefreshFixture{reads: map[string]int{}}
	handler := newQuotaAutoRefreshHandler(t, fixture)
	if err := handler.EnableStateCoordinator(ctx, StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { handler.CloseStateCoordinator(context.Background()) })

	sseEvents, unsubscribe, err := handler.stateCoord.Broker().Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unsubscribe)

	awaitQuotaSync := func() {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for {
			select {
			case ev := <-sseEvents:
				if ev.Type != statecoord.EventStateSync {
					continue
				}
				for _, scope := range ev.Scopes {
					if scope == "management-quota" {
						return
					}
				}
			case <-deadline:
				t.Fatal("timed out waiting for management-quota state_sync event")
			}
		}
	}

	// Background auto-refresh notifies subscribed tabs when a reading lands.
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":60,"refresh_on_reset":false}`)
	if round, err := handler.runQuotaAutoRefreshRound(ctx); err != nil || round.Refreshed == 0 {
		t.Fatalf("round = %+v err=%v, want refreshed readings", round, err)
	}
	awaitQuotaSync()

	// Manual single and SSE batch refresh publish management-quota state_sync too.
	server := httptest.NewServer(handler.Router())
	t.Cleanup(server.Close)
	client := signedInClient(t, server.URL+"/api/auth/login", "management-secret")

	singleResp, err := client.Post(server.URL+"/api/v1/management/quota/refresh", "application/json", strings.NewReader(`{"auth_index":"codex-fresh"}`))
	if err != nil {
		t.Fatalf("single refresh failed: %v", err)
	}
	singleResp.Body.Close()
	if singleResp.StatusCode != http.StatusOK {
		t.Fatalf("single refresh status = %d, want 200", singleResp.StatusCode)
	}
	awaitQuotaSync()

	batchReq, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/management/quota/refresh", strings.NewReader(`{"auth_indexes":["codex-fresh"]}`))
	if err != nil {
		t.Fatal(err)
	}
	batchReq.Header.Set("Content-Type", "application/json")
	batchReq.Header.Set("Accept", "text/event-stream")
	batchResp, err := client.Do(batchReq)
	if err != nil {
		t.Fatalf("batch refresh failed: %v", err)
	}
	defer batchResp.Body.Close()
	if batchResp.StatusCode != http.StatusOK {
		t.Fatalf("batch refresh status = %d, want 200", batchResp.StatusCode)
	}
	stream, err := io.ReadAll(batchResp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stream), "event: quota\n") ||
		strings.Contains(string(stream), `"status":"error"`) ||
		strings.Contains(string(stream), `"status":"stale"`) {
		t.Fatalf("batch stream lacks a successful quota frame: %s", stream)
	}
	if !strings.Contains(string(stream), "event: done\ndata: {\"status\":\"ok\",\"total\":1}\n\n") {
		t.Fatalf("batch stream lacks done total 1: %s", stream)
	}
	awaitQuotaSync()
}

func TestQuotaAutoRefreshCopilotPluginResetsDoNotCrowdOutCooldownClears(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()

	const copilotCount = QUOTA_AUTO_REFRESH_ROUND_LIMIT + 4
	files := make([]management.AuthFile, 0, copilotCount+1)
	for i := 0; i < copilotCount; i++ {
		files = append(files, management.AuthFile{
			ID:            fmt.Sprintf("copilot-plugin-%02d", i),
			Name:          fmt.Sprintf("copilot-%02d.json", i),
			AuthIndex:     fmt.Sprintf("copilot-%02d", i),
			Type:          "copilot",
			Provider:      "copilot",
			Label:         fmt.Sprintf("octo-%02d", i),
			SupportsQuota: true,
			QuotaPluginID: "copilot-quota-plugin",
		})
	}
	codexFile := management.AuthFile{
		ID:        "codex-cooled-1",
		Name:      "codex-cooled.json",
		AuthIndex: "z-codex-cooled", // lexicographically last to prove priority, not alpha order
		Type:      "codex",
		Provider:  "codex",
		Email:     "cooled@example.test",
	}
	files = append(files, codexFile)

	var mu sync.Mutex
	codexResets := 0
	copilotPluginReads := 0
	cpaServer := newFakeCPA(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v8/management/credentials":
			_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
		case "/v8/management/plugins/copilot-quota-plugin/quota":
			mu.Lock()
			copilotPluginReads++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"groups":[{"displayName":"Copilot","buckets":[{"bucketId":"premium","displayName":"Premium","window":"monthly","remainingFraction":0.8}]}]}`))
		case "/v8/management/routing/cooldown/reset":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["auth_index"] == codexFile.AuthIndex {
				mu.Lock()
				codexResets++
				mu.Unlock()
			}
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(cpaServer.Close)

	fixture := newProviderTestFixture(t)
	handler := fixture.handler
	handler.nowFn = func() time.Time { return now }
	pointPlaygroundAt(t, handler, cpaServer.URL)
	setAutoRefreshPolicy(t, handler, `{"interval_minutes":0,"refresh_on_reset":true}`)

	overdueResetMS := now.Add(-5 * time.Minute).UnixMilli()
	observedMS := now.Add(-15 * time.Minute).UnixMilli()
	used100, rem0 := 100.0, 0.0
	winRaw, _ := json.Marshal([]quota.QuotaWindow{{
		ID: "ag_Copilot_premium", Label: "Copilot · Premium", Group: "Copilot", Scope: "group",
		UsedPercent: &used100, RemainingPercent: &rem0, ResetAtMS: &overdueResetMS,
	}})
	for i := 0; i < copilotCount; i++ {
		if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
			AuthIndex:        files[i].AuthIndex,
			Provider:         "copilot",
			OwnerFingerprint: headerCredentialIdentity(files[i]),
			Status:           "exhausted",
			WindowsJSON:      string(winRaw),
			ObservedAtMS:     observedMS,
		}); err != nil {
			t.Fatal(err)
		}
	}
	insertAutoRefreshCooldown(t, handler, "expired-codex-cooldown", codexFile.AuthIndex, nowMS-2*time.Minute.Milliseconds(), nowMS-10*time.Minute.Milliseconds())

	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotCodexResets := codexResets
	gotCopilotReads := copilotPluginReads
	mu.Unlock()
	if round.CooldownsCleared != 1 || gotCodexResets != 1 {
		t.Fatalf("expired cooldown clear was crowded out by Copilot plugin resets: round=%+v codexResets=%d copilotReads=%d", round, gotCodexResets, gotCopilotReads)
	}
	if gotCopilotReads != QUOTA_AUTO_REFRESH_ROUND_LIMIT-1 {
		t.Fatalf("expected remaining %d round slots used by Copilot plugin resets, got %d (round=%+v)", QUOTA_AUTO_REFRESH_ROUND_LIMIT-1, gotCopilotReads, round)
	}
}
