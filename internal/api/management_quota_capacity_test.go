package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/crypto"
	"github.com/oh-my-cpa/oh-my-cpa/internal/domain"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
)

func capacityTestHandler(t *testing.T) *Handler {
	t.Helper()
	const managementKey = "management-secret"
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[{"id":"f-1","name":"codex-1.json","auth_index":"codex-1","type":"codex","provider":"codex"}]}`))
		case "/v8/management/config/oauth/model-alias":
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
		ID: "default", Name: "Default", BaseURL: cpaServer.URL, UsageAddr: "127.0.0.1:8317",
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return handler
}

func insertCapacityUsage(t *testing.T, handler *Handler, key string, timestampMS, tokens int64, costNanos any) {
	t.Helper()
	if _, err := handler.repo.SQL().ExecContext(context.Background(),
		`INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
		 VALUES ('default', ?, 'group', 'codex-1', ?, ?, ?, ?)`,
		key, timestampMS, timestampMS, tokens, costNanos,
	); err != nil {
		t.Fatal(err)
	}
}

func capacityReading(observedAtMS, resetAtMS int64, periodHours, usedPercent float64) *quota.NormalizedQuota {
	window := func(id, kind, scope string) quota.QuotaWindow {
		used, reset, period := usedPercent, resetAtMS, periodHours
		return quota.QuotaWindow{ID: id, Kind: kind, Scope: scope, UsedPercent: &used, ResetAtMS: &reset, PeriodHours: &period, ResetAccuracy: "exact"}
	}
	return &quota.NormalizedQuota{
		AuthIndex: "codex-1", Provider: "codex", Status: "healthy", ObservedAtMS: observedAtMS,
		Windows: []quota.QuotaWindow{window("five_hour", "five_hour", "standard"), window("code_review", "custom", "code_review")},
	}
}

func observeCapacity(t *testing.T, handler *Handler, reading *quota.NormalizedQuota, nowMS int64) quota.QuotaWindow {
	t.Helper()
	if err := handler.persistNormalizedQuotaSnapshot(context.Background(), reading); err != nil {
		t.Fatal(err)
	}
	handler.attachQuotaCapacity(context.Background(), reading, nowMS)
	return reading.Windows[0]
}

func TestWindowCapacityScopedUsagePrefersServedModel(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	ctx := context.Background()
	nowMS := time.Now().UnixMilli()
	for _, row := range []struct {
		key, requested, served string
		tokens                 int64
	}{
		{"sonnet", "fast", "claude-sonnet-4-5-20250929", 100},
		{"opus", "claude-sonnet-4-5", "claude-opus-4-1", 900},
		{"unknown-alias", "fast", "", 200},
	} {
		insertCapacityUsage(t, handler, row.key, nowMS-120_000, row.tokens, row.tokens*1000)
		if _, err := handler.repo.SQL().ExecContext(ctx, `UPDATE usage_events SET model=?,response_model=? WHERE event_key=?`, row.requested, row.served, row.key); err != nil {
			t.Fatal(err)
		}
	}
	reading := capacityReading(nowMS-60_000, nowMS+2*3600*1000, 5, 20)
	reading.Provider = "claude"
	reading.Windows = reading.Windows[:1]
	reading.Windows[0].Scope = "model"
	reading.Windows[0].Model = "claude-sonnet-4-5"
	window := observeCapacity(t, handler, reading, nowMS)
	if window.Usage == nil || window.Usage.Requests != 1 || window.Usage.Tokens != 100 {
		t.Fatalf("scoped window = %+v, want only the served Sonnet request", window)
	}
	if window.Capacity == nil || window.Capacity.Requests != 5 || window.Capacity.Tokens != 500 || window.Capacity.CostNanos == nil || *window.Capacity.CostNanos != 500_000 {
		t.Fatalf("scoped capacity = %+v, want 5 requests / 500 tokens / 500k nanos", window.Capacity)
	}
}

func getCapacityHistory(t *testing.T, handler *Handler, query string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/management/quota/codex-1/capacity"+query, nil)
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("authIndex", "codex-1")
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
	recorder := httptest.NewRecorder()
	handler.getQuotaCapacityHistory(recorder, request)
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", recorder.Body.String(), err)
	}
	return recorder.Code, body
}

func TestQuotaCapacityHistoryRoute(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	const hour = int64(3600 * 1000)
	nowMS := time.Now().UnixMilli()
	previousReset := nowMS - 2*hour
	previousStart := previousReset - 5*hour
	for step, percent := range []float64{20, 40} {
		observedAtMS := previousStart + int64(step+1)*hour
		insertCapacityUsage(t, handler, fmt.Sprintf("previous-%d", step), observedAtMS-hour/2, 1_000_000, 1_000_000_000)
		observeCapacity(t, handler, capacityReading(observedAtMS, previousReset, 5, percent), observedAtMS)
	}
	currentReset := nowMS + 3*hour
	currentStart := currentReset - 5*hour
	insertCapacityUsage(t, handler, "current", currentStart+hour/2, 500_000, 500_000_000)
	observeCapacity(t, handler, capacityReading(nowMS-60_000, currentReset, 5, 10), nowMS)
	if _, err := handler.repo.SQL().ExecContext(context.Background(), `DELETE FROM usage_events WHERE timestamp_ms < ?`, currentStart); err != nil {
		t.Fatal(err)
	}

	status, body := getCapacityHistory(t, handler, "?window=five_hour")
	if status != http.StatusOK {
		t.Fatalf("status = %d (%v), want 200", status, body)
	}
	previous, _ := body["previous"].(map[string]any)
	previousUsage, _ := previous["usage"].(map[string]any)
	if previous["from_ms"] != float64(previousStart) || previous["used_percent"] != float64(40) || previousUsage["requests"] != float64(2) || previousUsage["tokens"] != float64(2_000_000) {
		t.Fatalf("previous = %v, want the frozen cycle from %d with 2 requests", previous, previousStart)
	}
	current, _ := body["current"].(map[string]any)
	currentUsage, _ := current["usage"].(map[string]any)
	if current["from_ms"] != float64(currentStart) || current["reset_at_ms"] != float64(currentReset) || currentUsage["requests"] != float64(1) {
		t.Fatalf("current = %v, want the live cycle from %d with 1 request", current, currentStart)
	}
	capMap, ok := body["capacity"].(map[string]any)
	if !ok || capMap["basis"] != quota.CapacityBasisCurrentWindow || capMap["tokens"] != float64(5_000_000) || capMap["cost_nanos"] != float64(5_000_000_000) {
		t.Fatalf("capacity = %v, want 5M tokens and $5.00 full capacity", body["capacity"])
	}

	for _, probe := range []struct {
		query  string
		status int
	}{
		{"", http.StatusBadRequest},
		{"?window=missing", http.StatusNotFound},
		{"?window=code_review", http.StatusNotFound},
	} {
		if status, body := getCapacityHistory(t, handler, probe.query); status != probe.status {
			t.Errorf("%q: status = %d (%v), want %d", probe.query, status, body, probe.status)
		}
	}
	if _, err := handler.repo.SQL().ExecContext(context.Background(), "DROP TABLE quota_capacity_cycles"); err != nil {
		t.Fatal(err)
	}
	if status, body := getCapacityHistory(t, handler, "?window=five_hour"); status != http.StatusInternalServerError {
		t.Fatalf("unreadable evidence: status = %d (%v), want 500", status, body)
	}
}

func TestWindowCapacityUnreadableEvidence(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	nowMS := time.Now().UnixMilli()
	if _, err := handler.repo.SQL().ExecContext(context.Background(), "DROP TABLE quota_capacity_cycles"); err != nil {
		t.Fatal(err)
	}
	reading := capacityReading(nowMS-60_000, nowMS+3600*1000, 5, 20)
	handler.attachQuotaCapacity(context.Background(), reading, nowMS)
	if window := reading.Windows[0]; window.Capacity != nil || window.CapacityUnavailable != quota.CapacityReasonHistoryUnavailable {
		t.Fatalf("window = %+v, want history_unavailable", window)
	}
}

func TestWindowCapacityDoesNotPersistFailedCooldownObservation(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	ctx := context.Background()
	nowMS := time.Now().UnixMilli()
	current := capacityReading(nowMS, nowMS+3600*1000, 5, 20)
	current.Status = "cooldown"
	current.Error = "upstream timed out"
	if err := handler.persistNormalizedQuotaSnapshot(ctx, current); err != nil {
		t.Fatal(err)
	}
	history, err := handler.repo.GetQuotaSnapshotHistory(ctx, "codex-1", 50)
	if err != nil || len(history) != 0 {
		t.Fatalf("failed reading stored: %+v error=%v", history, err)
	}
	cycles, err := handler.repo.LoadCapacityCycles(ctx, "codex-1")
	if err != nil || len(cycles) != 0 {
		t.Fatalf("failed reading calibrated: %+v error=%v", cycles, err)
	}
}

func TestQuotaCapacityHistorySkipsOverlappingSupersededCycle(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	const day = int64(24 * 3600 * 1000)
	nowMS := time.Now().UnixMilli()

	supersededReset := nowMS + day
	supersededStart := supersededReset - 7*day
	insertCapacityUsage(t, handler, "pre-sub", supersededStart+day, 61_400_000, 10_650_000_000)
	observeCapacity(t, handler, capacityReading(nowMS-2*day, supersededReset, 168, 7), nowMS-2*day)

	activeReset := nowMS + 6*day
	activeStart := activeReset - 7*day
	insertCapacityUsage(t, handler, "active-sub", activeStart+day/2, 455_000_000, 103_720_000_000)
	observeCapacity(t, handler, capacityReading(nowMS-60_000, activeReset, 168, 53), nowMS)

	status, body := getCapacityHistory(t, handler, "?window=five_hour")
	if status != http.StatusOK {
		t.Fatalf("status = %d (%v), want 200", status, body)
	}
	if body["previous"] != nil {
		t.Fatalf("overlapping pre-subscription cycle leaked as previous = %v, want nil", body["previous"])
	}
	current, _ := body["current"].(map[string]any)
	currentUsage, _ := current["usage"].(map[string]any)
	if current["from_ms"] != float64(activeStart) || currentUsage["cost_nanos"] != float64(103_720_000_000) {
		t.Fatalf("current = %v, want active cycle from %d with $103.72", current, activeStart)
	}
}

func insertTraffic(t *testing.T, handler *Handler, model string, count int, fromMS int64) {
	t.Helper()
	for index := range count {
		key := fmt.Sprintf("%s-%d-%d", model, fromMS, index)
		insertCapacityUsage(t, handler, key, fromMS+int64(index), 1000, 1_000_000)
		if _, err := handler.repo.SQL().ExecContext(context.Background(), `UPDATE usage_events SET model=?, input_tokens=1000 WHERE event_key=?`, model, key); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWindowCapacityHandlesMixedModelsRetentionAndHealthGates(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	now := time.Now().UnixMilli()
	reset := now + 2*3600*1000

	// Single snapshot with mixed models immediately sizes full 100% window capacity.
	insertTraffic(t, handler, "gemini-4-hydrogen", 10, now-25_000)
	insertTraffic(t, handler, "gemini-4-carbon", 10, now-15_000)
	reading := capacityReading(now-10_000, reset, 5, 25)
	shared := reading.Windows
	window := observeCapacity(t, handler, reading, now)
	if window.Usage == nil || window.Usage.Requests != 20 || window.Usage.CostNanos != 20_000_000 {
		t.Fatalf("recorded usage = %+v", window.Usage)
	}
	if window.Capacity == nil || window.Capacity.Basis != quota.CapacityBasisCurrentWindow ||
		window.Capacity.Requests != 80 || window.Capacity.Tokens != 80_000 ||
		window.Capacity.CostNanos == nil || *window.Capacity.CostNanos != 80_000_000 {
		t.Fatalf("mixed-model capacity = %+v", window.Capacity)
	}
	if shared[0].Usage != nil || shared[0].Capacity != nil {
		t.Fatal("mutated caller's slice")
	}
	if scoped := reading.Windows[1]; scoped.Usage != nil || scoped.Capacity != nil || scoped.CapacityUnavailable != "" {
		t.Fatalf("feature window changed: %+v", scoped)
	}
	stored, err := handler.repo.GetLatestQuotaSnapshots(context.Background(), []string{"codex-1"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored["codex-1"].WindowsJSON, "capacity") {
		t.Fatal("capacity was persisted into upstream snapshot")
	}

	// Retention pruning and idle refreshes keep both recorded usage and capacity stable.
	if _, err := handler.repo.SQL().ExecContext(context.Background(), `DELETE FROM usage_events`); err != nil {
		t.Fatal(err)
	}
	idle := observeCapacity(t, handler, capacityReading(now-5000, reset, 5, 25), now)
	if !reflect.DeepEqual(idle.Capacity, window.Capacity) || idle.Usage == nil || idle.Usage.Requests != 20 {
		t.Fatalf("idle refresh after retention drifted: usage=%+v capacity=%+v", idle.Usage, idle.Capacity)
	}

	// Hitting 100% freezes capacity at the exhaustion cutoff while still picking up pre-100% late arrivals before the next snapshot.
	observeCapacity(t, handler, capacityReading(now-4000, reset, 5, 100), now)
	insertCapacityUsage(t, handler, "late-pre-full", now-4500, 5000, 5_000_000)
	insertCapacityUsage(t, handler, "paid-overflow", now-3000, 99_000, 99_000_000)
	overflowing := capacityReading(now-2000, reset, 5, 100)
	handler.attachQuotaCapacity(context.Background(), overflowing, now)
	if got := overflowing.Windows[0]; got.Capacity == nil || got.Capacity.Tokens != 25_000 || got.Usage == nil || got.Usage.Tokens != 124_000 {
		t.Fatalf("attachQuotaCapacity before snapshot heal = usage:%+v capacity:%+v", got.Usage, got.Capacity)
	}

	// Persisting the post-100% snapshot preserves full 124k cycle usage across retention while keeping capacity at 25k.
	savedOverflow := observeCapacity(t, handler, overflowing, now)
	if _, err := handler.repo.SQL().ExecContext(context.Background(), `DELETE FROM usage_events`); err != nil {
		t.Fatal(err)
	}
	afterPrune := capacityReading(now-2000, reset, 5, 100)
	handler.attachQuotaCapacity(context.Background(), afterPrune, now)
	if got := afterPrune.Windows[0]; got.Usage == nil || got.Usage.Tokens != 124_000 || got.Capacity == nil || got.Capacity.Tokens != 25_000 || savedOverflow.Capacity == nil || savedOverflow.Capacity.Tokens != 25_000 {
		t.Fatalf("post-100%% retention lost total usage or inflated capacity: %+v", got)
	}

	// Fresh next cycle with 0% used falls back to the previous completed cycle's 100% capacity.
	nextCycle := observeCapacity(t, handler, capacityReading(reset+1000, reset+5*3600*1000, 5, 0), reset+1000)
	if nextCycle.Capacity == nil || nextCycle.Capacity.Basis != quota.CapacityBasisPreviousWindow || nextCycle.Capacity.Tokens != 25_000 {
		t.Fatalf("fresh cycle fallback = %+v, want previous_window 25k tokens", nextCycle.Capacity)
	}

	// Failed refresh during cooldown withholds live capacity estimates.
	if err := handler.repo.SaveQuotaRefreshAttempt(context.Background(), repository.QuotaRefreshAttemptRecord{
		AuthIndex: "codex-1", AttemptedAtMS: reset + 2000, Outcome: repository.QuotaRefreshAttemptFailed, Error: "temporary gateway failure",
	}); err != nil {
		t.Fatal(err)
	}
	status, body := getCapacityHistory(t, handler, "?window=five_hour")
	if status != http.StatusOK || body["capacity"] != nil || body["capacity_unavailable"] != quota.CapacityReasonNoReading {
		t.Fatalf("failed refresh reused capacity: %d %v", status, body)
	}

	if _, err := handler.repo.SQL().ExecContext(context.Background(), `INSERT INTO error_events (
		instance_id, event_key, provider, model, auth_index, status_code, body,
		retryable, auth_status, auth_disabled, auth_unavailable, quota_exceeded,
		quota_reason, next_recover_at_ms, timestamp_ms, created_at_ms
	) VALUES ('default', 'cooldown-1', 'codex', 'gpt-6.1-sol', 'codex-1', 429, 'Rate limit', 1, 'active', 0, 0, 1, 'rate limited', ?, ?, ?)`,
		reset+60_000, reset+1500, reset+1500,
	); err != nil {
		t.Fatal(err)
	}
	client, err := handler.capabilityClient(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	overview, err := handler.buildQuotaOverview(context.Background(), client)
	if err != nil || len(overview.Quotas) != 1 {
		t.Fatalf("overview = %+v, %v", overview, err)
	}
	if item := overview.Quotas[0]; item.Status != "cooldown" || item.Windows[0].Capacity != nil || item.Windows[0].CapacityUnavailable != quota.CapacityReasonNoReading {
		t.Fatalf("overview failed refresh during cooldown = %+v", item)
	}

	for _, st := range []string{"stale", "error"} {
		failed := capacityReading(now-5000, reset, 5, 25)
		failed.Status = st
		handler.attachQuotaCapacity(context.Background(), failed, now)
		if failed.Windows[0].Capacity != nil {
			t.Fatalf("%s observation estimated capacity: %+v", st, failed)
		}
	}
	expired := capacityReading(now-5000, reset, 5, 25)
	handler.attachQuotaCapacity(context.Background(), expired, reset)
	if expired.Windows[0].Capacity != nil || expired.Windows[0].CapacityUnavailable != quota.CapacityReasonExpired {
		t.Fatalf("expired = %+v", expired.Windows[0])
	}
}

func TestAttachQuotaCapacityReconcilesPreResetLateUsageAndLongRunningTail(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	ctx := context.Background()
	const hour = int64(3600 * 1000)
	now := time.Now().UnixMilli()
	reset := now + hour
	cycleStart := reset - 5*hour

	// Pre-reset 50% -> mid-cycle 0% reset (with 10 recorded requests) -> post-reset 10% (with 2 new requests = 12 total -> capacity 20).
	insertTraffic(t, handler, "gemini-4-hydrogen", 10, cycleStart+hour)
	observeCapacity(t, handler, capacityReading(cycleStart+2*hour, reset, 5, 50), now)
	observeCapacity(t, handler, capacityReading(cycleStart+3*hour, reset, 5, 0), now)
	insertTraffic(t, handler, "gemini-4-hydrogen", 2, cycleStart+3*hour+10_000)
	observeCapacity(t, handler, capacityReading(cycleStart+3*hour+60_000, reset, 5, 10), now)

	// Prune 9 of the 10 pre-reset rows so reconstruction via checkpoint wins over raw live scan.
	if _, err := handler.repo.SQL().ExecContext(ctx, `DELETE FROM usage_events WHERE id IN (SELECT id FROM usage_events ORDER BY id ASC LIMIT 9)`); err != nil {
		t.Fatal(err)
	}
	// A delayed pre-reset request arrives after the 10% checkpoint, plus a long-running request that started 20m before the checkpoint and finished after it.
	insertCapacityUsage(t, handler, "delayed-pre-reset", cycleStart+2*hour+30_000, 1000, 1_000_000)
	if _, err := handler.repo.SQL().ExecContext(ctx, `INSERT INTO usage_events (
		instance_id, event_key, api_group_key, auth_index, model, timestamp_ms, latency_ms, created_at_ms, input_tokens, total_tokens, cost_nanos
	) VALUES ('default', 'long-tail-post-checkpoint', 'group', 'codex-1', 'gemini-4-hydrogen', ?, ?, ?, 1000, 1000, 1000000)`,
		cycleStart+3*hour+60_000-20*60*1000, 25*60*1000, now,
	); err != nil {
		t.Fatal(err)
	}

	readBack := capacityReading(cycleStart+4*hour, reset, 5, 10)
	handler.attachQuotaCapacity(ctx, readBack, now)
	got := readBack.Windows[0]
	// Total usage = 10 original + 2 post-reset + 1 delayed pre-reset + 1 long-running post-checkpoint = 14 requests.
	// Post-reset segment = 14 total - 11 reconciled reset baseline = 3 requests at 10% => 30 estimated requests (not 40 from stale baseline 10, nor 20 from dropped long-tail).
	if got.Usage == nil || got.Usage.Requests != 14 {
		t.Fatalf("reconstructed usage = %+v, want 14 requests (including delayed pre-reset and >15m long-running tail)", got.Usage)
	}
	if got.Capacity == nil || got.Capacity.Requests != 30 {
		t.Fatalf("post-reset capacity = %+v, want 30 requests after reconciling reset baseline", got.Capacity)
	}
}

func getSubscriptionCycle(t *testing.T, handler *Handler, authIndex string) (int, map[string]any) {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/management/quota/"+authIndex+"/subscription-cycle", nil)
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("authIndex", authIndex)
	request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
	recorder := httptest.NewRecorder()
	handler.getQuotaSubscriptionCycle(recorder, request)
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q: %v", recorder.Body.String(), err)
	}
	return recorder.Code, body
}

func TestQuotaSubscriptionCycleSurvivesUsageDetailPruning(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	ctx := context.Background()
	start := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, time.November, 16, 0, 0, 0, 0, time.UTC) // exactly 50% elapsed
	handler.nowFn = func() time.Time { return now }

	startMS := start.UnixMilli()
	endMS := end.UnixMilli()
	reading := capacityReading(now.UnixMilli()-60_000, now.UnixMilli()+2*3600*1000, 5, 40)
	reading.Plan = &quota.QuotaPlan{
		PlanType:      "pro",
		PlanLabel:     "Pro 200",
		Tier:          "elite",
		StartsAtMS:    &startMS,
		ExpiresAtMS:   &endMS,
		ExpiresSource: quota.PlanSourceLiveSubscription,
	}
	if err := handler.persistNormalizedQuotaSnapshot(ctx, reading); err != nil {
		t.Fatal(err)
	}

	insertEvent := func(key, auth string, at time.Time, prompt, cached, total int64, cost any, status string) {
		t.Helper()
		if _, err := handler.repo.SQL().ExecContext(ctx, `
			INSERT INTO usage_events (
				instance_id, event_key, api_group_key, auth_index, provider, model,
				timestamp_ms, created_at_ms, input_tokens, output_tokens, cached_tokens, cache_read_tokens, total_tokens,
				cost_nanos, pricing_status
			) VALUES ('default', ?, 'group', ?, 'codex', 'gpt-5', ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			key, auth, at.UnixMilli(), at.UnixMilli(), prompt, total-prompt, cached, cached, total, cost, status,
		); err != nil {
			t.Fatal(err)
		}
	}

	// Previous cycle (Oct 1 - Nov 1): 2 requests, 100% priced, $12 total, 80% cache rate.
	insertEvent("prev-1", "codex-1", time.Date(2026, time.October, 10, 10, 0, 0, 0, time.UTC), 1000, 800, 1200, int64(5_000_000_000), "priced")
	insertEvent("prev-2", "codex-1", time.Date(2026, time.October, 22, 15, 0, 0, 0, time.UTC), 1000, 800, 1200, int64(7_000_000_000), "priced")
	// Unrelated credential in same period must be excluded.
	insertEvent("other-cred", "codex-2", time.Date(2026, time.November, 5, 12, 0, 0, 0, time.UTC), 9000, 0, 9999, int64(99_000_000_000), "priced")
	// Current cycle (Nov 1 - Nov 16): 1 old folded/pruned event + 1 recent retained event (partial pricing: 1 priced $30, 1 unpriced).
	insertEvent("curr-old", "codex-1", time.Date(2026, time.November, 2, 12, 0, 0, 0, time.UTC), 2000, 1800, 2500, int64(30_000_000_000), "priced")
	insertEvent("curr-new", "codex-1", time.Date(2026, time.November, 15, 18, 0, 0, 0, time.UTC), 2000, 1400, 2500, nil, "unpriced")

	// Fold everything into permanent usage_facts_15m/daily, then prune usage_events older than Nov 10
	// and advance the retention horizon to prove subscription totals survive detail pruning.
	if _, err := handler.repo.AggregateUsageFacts(ctx, 100); err != nil {
		t.Fatal(err)
	}
	horizonMS := time.Date(2026, time.November, 10, 0, 0, 0, 0, time.UTC).UnixMilli()
	if _, err := handler.repo.SQL().ExecContext(ctx, `DELETE FROM usage_events WHERE timestamp_ms < ?`, horizonMS); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.repo.SQL().ExecContext(ctx, `
		INSERT INTO data_lifecycle_state (policy, horizon_ms, deleted_rows, last_run_at_ms)
		VALUES (?, ?, 3, ?)
		ON CONFLICT(policy) DO UPDATE SET horizon_ms = excluded.horizon_ms`,
		repository.LifecycleUsageDetail, horizonMS, now.UnixMilli(),
	); err != nil {
		t.Fatal(err)
	}

	code, body := getSubscriptionCycle(t, handler, "codex-1")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %+v", code, body)
	}
	if body["source"] != quota.SubscriptionCycleSourceLive || body["plan_label"] != "Pro 200" {
		t.Fatalf("header fields = %+v", body)
	}
	prev := body["previous"].(map[string]any)
	prevUsage := prev["usage"].(map[string]any)
	if prevUsage["requests"] != float64(2) || prevUsage["priced_requests"] != float64(2) || prevUsage["tokens"] != float64(2400) || prevUsage["cost_nanos"] != float64(12_000_000_000) || prevUsage["cache_rate"] != float64(80) {
		t.Fatalf("previous usage after pruning = %+v", prevUsage)
	}
	curr := body["current"].(map[string]any)
	currUsage := curr["usage"].(map[string]any)
	if curr["elapsed_percent"] != float64(50) || currUsage["requests"] != float64(2) || currUsage["priced_requests"] != float64(1) || currUsage["tokens"] != float64(5000) || currUsage["cost_nanos"] != float64(30_000_000_000) || currUsage["cache_rate"] != float64(80) {
		t.Fatalf("current usage after pruning = %+v", curr)
	}
	proj := body["projection"].(map[string]any)
	if proj["basis"] != quota.SubscriptionProjectionBasisPace || proj["requests"] != float64(4) || proj["tokens"] != float64(10000) || proj["cost_nanos"] != float64(60_000_000_000) || proj["sample_priced_requests"] != float64(1) {
		t.Fatalf("projection = %+v", proj)
	}

	// Missing snapshot returns 404; empty authIndex returns 400.
	if notFoundCode, _ := getSubscriptionCycle(t, handler, "missing-cred"); notFoundCode != http.StatusNotFound {
		t.Fatalf("missing credential status = %d, want 404", notFoundCode)
	}
	if badCode, _ := getSubscriptionCycle(t, handler, ""); badCode != http.StatusBadRequest {
		t.Fatalf("empty authIndex status = %d, want 400", badCode)
	}
}

func TestQuotaSubscriptionCycleRequiresVerifiedPeriodAndHandlesEarlyCycle(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	ctx := context.Background()
	start := time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, time.November, 1, 6, 0, 0, 0, time.UTC) // 6h into cycle (< 24h guard)
	handler.nowFn = func() time.Time { return now }

	// Credentials without upstream billing start/end dates return 404.
	claudeReading := capacityReading(now.UnixMilli()-60_000, now.UnixMilli()+2*3600*1000, 5, 15)
	claudeReading.AuthIndex = "claude-1"
	claudeReading.Provider = "claude"
	claudeReading.Plan = &quota.QuotaPlan{PlanType: "max", PlanLabel: "Claude Max", Tier: "elite"}
	if err := handler.persistNormalizedQuotaSnapshot(ctx, claudeReading); err != nil {
		t.Fatal(err)
	}
	if code, _ := getSubscriptionCycle(t, handler, "claude-1"); code != http.StatusNotFound {
		t.Fatalf("credential without billing period status = %d, want 404", code)
	}

	// Codex with verified live start+end early in the cycle returns 200 with nil previous and insufficient_elapsed.
	startMS, endMS := start.UnixMilli(), end.UnixMilli()
	earlyReading := capacityReading(now.UnixMilli()-60_000, now.UnixMilli()+2*3600*1000, 5, 15)
	earlyReading.AuthIndex = "codex-early"
	earlyReading.Plan = &quota.QuotaPlan{
		PlanType:      "plus",
		PlanLabel:     "Plus",
		Tier:          "standard",
		StartsAtMS:    &startMS,
		ExpiresAtMS:   &endMS,
		ExpiresSource: quota.PlanSourceLiveSubscription,
	}
	if err := handler.persistNormalizedQuotaSnapshot(ctx, earlyReading); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.repo.SQL().ExecContext(ctx, `
		INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, provider, model, timestamp_ms, created_at_ms, input_tokens, total_tokens, cost_nanos, pricing_status)
		VALUES ('default', 'c-1', 'group', 'codex-early', 'codex', 'gpt-5', ?, ?, 500, 800, 2000000000, 'priced')`,
		now.UnixMilli()-3600*1000, now.UnixMilli()-3600*1000,
	); err != nil {
		t.Fatal(err)
	}

	code, body := getSubscriptionCycle(t, handler, "codex-early")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %+v", code, body)
	}
	if body["source"] != quota.SubscriptionCycleSourceLive {
		t.Fatalf("source = %v, want live_subscription", body["source"])
	}
	if body["previous"] != nil {
		t.Fatalf("previous = %+v, want nil when previous cycle has no traffic", body["previous"])
	}
	if body["projection"] != nil || body["projection_unavailable"] != quota.SubscriptionProjectionReasonInsufficientTime {
		t.Fatalf("early cycle projection = (%v, %v), want nil + insufficient_elapsed", body["projection"], body["projection_unavailable"])
	}
}

func TestQuotaSubscriptionCyclePreservesEffectiveBoundsAfterPruning(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	ctx := context.Background()
	start := time.Date(2026, time.November, 1, 0, 7, 0, 0, time.UTC) // non-15m-aligned start
	end := time.Date(2026, time.December, 1, 0, 7, 0, 0, time.UTC)
	now := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)
	handler.nowFn = func() time.Time { return now }

	startMS, endMS := start.UnixMilli(), end.UnixMilli()
	reading := capacityReading(now.UnixMilli()-60_000, now.UnixMilli()+2*3600*1000, 5, 30)
	reading.AuthIndex = "codex-unaligned"
	reading.Plan = &quota.QuotaPlan{
		PlanType:      "pro",
		PlanLabel:     "Pro",
		Tier:          "elite",
		StartsAtMS:    &startMS,
		ExpiresAtMS:   &endMS,
		ExpiresSource: quota.PlanSourceLiveSubscription,
	}
	if err := handler.persistNormalizedQuotaSnapshot(ctx, reading); err != nil {
		t.Fatal(err)
	}

	insert := func(key string, at time.Time, tokens int64) {
		t.Helper()
		if _, err := handler.repo.SQL().ExecContext(ctx, `
			INSERT INTO usage_events (
				instance_id, event_key, api_group_key, auth_index, provider, model,
				timestamp_ms, created_at_ms, input_tokens, total_tokens, cost_nanos, pricing_status
			) VALUES ('default', ?, 'group', 'codex-unaligned', 'codex', 'gpt-5', ?, ?, ?, ?, 1000000000, 'priced')`,
			key, at.UnixMilli(), at.UnixMilli(), tokens, tokens,
		); err != nil {
			t.Fatal(err)
		}
	}
	insert("prev-mid", time.Date(2026, time.October, 15, 12, 0, 0, 0, time.UTC), 100)
	insert("before-start", time.Date(2026, time.November, 1, 0, 3, 0, 0, time.UTC), 200) // previous cycle, same 00:00..00:15 bucket
	insert("after-start", time.Date(2026, time.November, 1, 0, 8, 0, 0, time.UTC), 300)  // current cycle, same 00:00..00:15 bucket

	// Before detail pruning: exact millisecond boundaries separate 00:03 and 00:08 with widened=false.
	code, before := getSubscriptionCycle(t, handler, "codex-unaligned")
	if code != http.StatusOK {
		t.Fatalf("before pruning status = %d, body = %+v", code, before)
	}
	beforeCurr := before["current"].(map[string]any)
	beforeCurrUsage := beforeCurr["usage"].(map[string]any)
	beforePrev := before["previous"].(map[string]any)
	beforePrevUsage := beforePrev["usage"].(map[string]any)
	if beforeCurr["widened"] == true || beforePrev["widened"] == true {
		t.Fatalf("expected non-widened periods before pruning: curr=%+v prev=%+v", beforeCurr, beforePrev)
	}
	if beforeCurrUsage["from_ms"] != float64(startMS) || beforeCurrUsage["requests"] != float64(1) || beforeCurrUsage["tokens"] != float64(300) {
		t.Fatalf("before pruning current usage = %+v, want exact start and 1 req / 300 tokens", beforeCurrUsage)
	}
	if beforePrevUsage["to_ms"] != float64(startMS) || beforePrevUsage["requests"] != float64(2) || beforePrevUsage["tokens"] != float64(300) {
		t.Fatalf("before pruning previous usage = %+v, want exact end and 2 req / 300 tokens", beforePrevUsage)
	}

	// Fold into 15-minute facts and prune details before Nov 2 00:00 UTC.
	if _, err := handler.repo.AggregateUsageFacts(ctx, 100); err != nil {
		t.Fatal(err)
	}
	horizonMS := time.Date(2026, time.November, 2, 0, 0, 0, 0, time.UTC).UnixMilli()
	if _, err := handler.repo.SQL().ExecContext(ctx, `DELETE FROM usage_events WHERE timestamp_ms < ?`, horizonMS); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.repo.SQL().ExecContext(ctx, `
		INSERT INTO data_lifecycle_state (policy, horizon_ms, deleted_rows, last_run_at_ms)
		VALUES (?, ?, 3, ?)
		ON CONFLICT(policy) DO UPDATE SET horizon_ms = excluded.horizon_ms`,
		repository.LifecycleUsageDetail, horizonMS, now.UnixMilli(),
	); err != nil {
		t.Fatal(err)
	}

	// After detail pruning: effective quarter-hour bounds and widened flags are preserved,
	// and previous.usage.to_ms stays strictly disjoint from current.usage.from_ms (no double-counting).
	code, after := getSubscriptionCycle(t, handler, "codex-unaligned")
	if code != http.StatusOK {
		t.Fatalf("after pruning status = %d, body = %+v", code, after)
	}
	afterCurr := after["current"].(map[string]any)
	afterCurrUsage := afterCurr["usage"].(map[string]any)
	afterPrev := after["previous"].(map[string]any)
	afterPrevUsage := afterPrev["usage"].(map[string]any)
	wantNovAligned := float64(time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	wantOctAligned := float64(time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC).UnixMilli())
	if afterCurr["widened"] != true || afterPrev["widened"] != true {
		t.Fatalf("expected widened=true after pruning unaligned cycle: curr=%+v prev=%+v", afterCurr, afterPrev)
	}
	if afterCurrUsage["from_ms"] != wantNovAligned || afterCurrUsage["requests"] != float64(2) || afterCurrUsage["tokens"] != float64(500) {
		t.Fatalf("after pruning current usage = %+v, want widened Nov 1 00:00 and 2 req / 500 tokens", afterCurrUsage)
	}
	if afterPrevUsage["from_ms"] != wantOctAligned || afterPrevUsage["to_ms"] != wantNovAligned || afterPrevUsage["requests"] != float64(1) || afterPrevUsage["tokens"] != float64(100) {
		t.Fatalf("after pruning previous usage = %+v, want disjoint [Oct 1 00:00, Nov 1 00:00) and 1 req / 100 tokens", afterPrevUsage)
	}
}

func TestQuotaSubscriptionCycleSlicesRenewedMonthlyTenure(t *testing.T) {
	t.Parallel()
	handler := capacityTestHandler(t)
	ctx := context.Background()

	// Reproduces issue #756: active_start stays at original signup (09/20) across
	// renewals while active_until advances to 12/20 with billing_period="monthly".
	subStart := time.Date(2026, time.September, 20, 8, 20, 0, 0, time.UTC)
	subEnd := time.Date(2026, time.December, 20, 8, 20, 0, 0, time.UTC)
	now := time.Date(2026, time.November, 26, 8, 20, 0, 0, time.UTC) // 6 / 30 days = 20% elapsed in current month
	handler.nowFn = func() time.Time { return now }

	startMS, endMS := subStart.UnixMilli(), subEnd.UnixMilli()
	reading := capacityReading(now.UnixMilli()-60_000, now.UnixMilli()+2*3600*1000, 5, 30)
	reading.AuthIndex = "codex-renewed"
	reading.Plan = &quota.QuotaPlan{
		PlanType:      "plus",
		PlanLabel:     "Plus",
		Tier:          "standard",
		StartsAtMS:    &startMS,
		ExpiresAtMS:   &endMS,
		BillingPeriod: quota.BillingPeriodMonthly,
		ExpiresSource: quota.PlanSourceLiveSubscription,
	}
	if err := handler.persistNormalizedQuotaSnapshot(ctx, reading); err != nil {
		t.Fatal(err)
	}

	insert := func(key string, at time.Time, tokens, costNanos int64) {
		t.Helper()
		if _, err := handler.repo.SQL().ExecContext(ctx, `
			INSERT INTO usage_events (
				instance_id, event_key, api_group_key, auth_index, provider, model,
				timestamp_ms, created_at_ms, input_tokens, total_tokens, cost_nanos, pricing_status
			) VALUES ('default', ?, 'group', 'codex-renewed', 'codex', 'gpt-5', ?, ?, ?, ?, ?, 'priced')`,
			key, at.UnixMilli(), at.UnixMilli(), tokens, tokens, costNanos,
		); err != nil {
			t.Fatal(err)
		}
	}
	// Month 1 (09/20 - 10/20): excluded from both current and previous cycles.
	insert("month-1", time.Date(2026, time.September, 25, 12, 0, 0, 0, time.UTC), 1000, 10_000_000_000)
	// Month 2 (10/20 - 11/20): lands in previous cycle.
	insert("month-2", time.Date(2026, time.October, 25, 12, 0, 0, 0, time.UTC), 2000, 25_000_000_000)
	// Month 3 (11/20 - 12/20): lands in current cycle.
	insert("month-3", time.Date(2026, time.November, 23, 12, 0, 0, 0, time.UTC), 3000, 15_000_000_000)

	code, body := getSubscriptionCycle(t, handler, "codex-renewed")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %+v", code, body)
	}
	wantCurrFrom := float64(time.Date(2026, time.November, 20, 8, 20, 0, 0, time.UTC).UnixMilli())
	wantCurrTo := float64(subEnd.UnixMilli())
	wantPrevFrom := float64(time.Date(2026, time.October, 20, 8, 20, 0, 0, time.UTC).UnixMilli())

	curr := body["current"].(map[string]any)
	currUsage := curr["usage"].(map[string]any)
	if curr["from_ms"] != wantCurrFrom || curr["to_ms"] != wantCurrTo || curr["elapsed_percent"] != float64(20) {
		t.Fatalf("current period = %+v, want [Nov 20, Dec 20) at 20%% elapsed", curr)
	}
	if currUsage["requests"] != float64(1) || currUsage["tokens"] != float64(3000) || currUsage["cost_nanos"] != float64(15_000_000_000) {
		t.Fatalf("current usage = %+v, want only month-3 ($15)", currUsage)
	}

	prev, ok := body["previous"].(map[string]any)
	if !ok {
		t.Fatalf("previous = %v, want non-nil Oct 20 - Nov 20 cycle", body["previous"])
	}
	prevUsage := prev["usage"].(map[string]any)
	if prev["from_ms"] != wantPrevFrom || prev["to_ms"] != wantCurrFrom {
		t.Fatalf("previous period = %+v, want [Oct 20, Nov 20)", prev)
	}
	if prevUsage["requests"] != float64(1) || prevUsage["tokens"] != float64(2000) || prevUsage["cost_nanos"] != float64(25_000_000_000) {
		t.Fatalf("previous usage = %+v, want only month-2 ($25)", prevUsage)
	}

	proj := body["projection"].(map[string]any)
	if proj["cost_nanos"] != float64(75_000_000_000) || proj["requests"] != float64(5) || proj["tokens"] != float64(15000) {
		t.Fatalf("projection = %+v, want $75 / 5 req / 15k tokens scaled from 20%% elapsed", proj)
	}
}

func TestQuotaCapacityHistoryLedgerAndFleetComparison(t *testing.T) {
	t.Parallel()
	const (
		managementKey = "management-secret"
		hour          = int64(3600 * 1000)
		usd           = int64(1_000_000_000)
	)
	now := time.Date(2026, time.December, 15, 13, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()

	// Two Codex credentials: codex-unused (20% used per completed cycle -> $16 unused)
	// and codex-tight (95% used per completed cycle -> $0.50 unused).
	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[
				{"id":"f-1","name":"codex-waste.json","auth_index":"codex-waste","type":"codex","provider":"codex","account_type":"oauth","email":"waste@example.test","priority":0,"status":"ready"},
				{"id":"f-2","name":"codex-fast.json","auth_index":"codex-fast","type":"codex","provider":"codex","account_type":"oauth","email":"fast@example.test","priority":1,"status":"ready"}
			]}`))
		case "/v8/management/config/oauth/model-alias":
			_, _ = writer.Write([]byte(`{}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(cpaServer.Close)

	handler := testHandler(t, "")
	handler.nowFn = func() time.Time { return now }
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := handler.repo.UpsertInstance(ctx, domain.CPAInstance{
		ID: "default", Name: "Default", BaseURL: cpaServer.URL, UsageAddr: "127.0.0.1:8317",
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	insertUsage := func(authIndex, key string, atMS, tokens, costNanos int64) {
		t.Helper()
		if _, err := handler.repo.SQL().ExecContext(ctx,
			`INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
			 VALUES ('default', ?, 'group', ?, ?, ?, ?, ?)`,
			key, authIndex, atMS, atMS, tokens, costNanos,
		); err != nil {
			t.Fatal(err)
		}
	}
	saveReading := func(authIndex string, observedAtMS, resetAtMS int64, used float64) {
		t.Helper()
		period := 5.0
		rem := 100 - used
		reading := &quota.NormalizedQuota{
			AuthIndex: authIndex, Provider: "codex", Status: "healthy", ObservedAtMS: observedAtMS,
			Plan: &quota.QuotaPlan{PlanType: "pro", PlanLabel: "Pro", Tier: "elite"},
			Windows: []quota.QuotaWindow{{
				ID: "five_hour", Kind: "five_hour", Scope: "standard",
				UsedPercent: &used, RemainingPercent: &rem, ResetAtMS: &resetAtMS, PeriodHours: &period, ResetAccuracy: "exact",
			}},
		}
		if err := handler.persistNormalizedQuotaSnapshot(ctx, reading); err != nil {
			t.Fatal(err)
		}
	}

	// Seed 13 completed cycles + 1 active cycle for codex-waste (verifies >=12 retained history & $16 unused per completed cycle).
	currentReset := nowMS + 2*hour
	currentStart := currentReset - 5*hour
	for c := 13; c >= 1; c-- {
		cReset := currentStart - int64(c-1)*5*hour
		cStart := cReset - 5*hour
		insertUsage("codex-waste", fmt.Sprintf("w-hist-%d", c), cStart+hour, 200_000, 4*usd)
		saveReading("codex-waste", cStart+2*hour, cReset, 20)
		saveReading("codex-waste", cReset-10*60*1000, cReset, 20)
	}
	insertUsage("codex-waste", "w-cur-1", currentStart+30*60*1000, 50_000, 1*usd)
	saveReading("codex-waste", currentStart+hour, currentReset, 5)
	insertUsage("codex-waste", "w-cur-2", currentStart+2*hour, 100_000, 2*usd)
	saveReading("codex-waste", nowMS, currentReset, 15)

	// Seed codex-fast: 1 completed cycle (95% used -> $0.50 unused) + active cycle.
	fastReset := nowMS + 3*hour + 30*60*1000
	fastStart := fastReset - 5*hour
	insertUsage("codex-fast", "f-hist-1", fastStart-4*hour, 950_000, 95*usd/10)
	saveReading("codex-fast", fastStart-10*60*1000, fastStart, 95)
	insertUsage("codex-fast", "f-cur-1", fastStart+15*60*1000, 200_000, 2*usd)
	saveReading("codex-fast", fastStart+30*60*1000, fastReset, 20)
	insertUsage("codex-fast", "f-cur-2", fastStart+60*60*1000, 400_000, 4*usd)
	saveReading("codex-fast", nowMS, fastReset, 60)

	// 1. Inspect /capacity for codex-waste: 14 cycles returned (1 current + 13 completed >= 12),
	//    populated observation bounds/sample_count/attributed_percent, and settled completed unused value.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/management/quota/codex-waste/capacity?window=five_hour", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("authIndex", "codex-waste")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	handler.getQuotaCapacityHistory(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("capacity status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var capResp QuotaCapacityHistoryResponseDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &capResp); err != nil {
		t.Fatalf("decode capacity: %v", err)
	}
	if capResp.RetainedCycleLimit != repository.CapacityRetainedCycles || len(capResp.Cycles) != 14 {
		t.Fatalf("retained=%d cycles=%d, want 24 and 14", capResp.RetainedCycleLimit, len(capResp.Cycles))
	}
	active := capResp.Cycles[0]
	if !active.IsCurrent || active.Wasted != nil || active.SampleCount != 2 || active.AttributedPercent != 15 || active.FirstObservedAtMS != currentStart+hour {
		t.Fatalf("active cycle = %+v, want current with Wasted=nil, SampleCount=2, AttributedPercent=15", active)
	}
	if len(active.Intervals) != 2 || !active.Intervals[0].IsFromCycleStart || active.Intervals[1].IsFromCycleStart {
		t.Fatalf("active intervals = %+v, want first marked IsFromCycleStart", active.Intervals)
	}
	if capResp.Summary == nil || capResp.Summary.CompletedCycles != 13 {
		t.Fatalf("summary = %+v, want 13 completed cycles", capResp.Summary)
	}

	// 2. Inspect /quota/ledger fleet comparison: sorted by latest completed unused monetary value
	//    descending (codex-waste $16 before codex-fast $0.50), with zero raw email/filename leakage.
	ledgerReq := httptest.NewRequest(http.MethodGet, "/api/v1/management/quota/ledger", nil)
	ledgerRec := httptest.NewRecorder()
	handler.getQuotaLedger(ledgerRec, ledgerReq)
	if ledgerRec.Code != http.StatusOK {
		t.Fatalf("ledger status = %d, body = %s", ledgerRec.Code, ledgerRec.Body.String())
	}
	bodyText := ledgerRec.Body.String()
	if strings.Contains(bodyText, "waste@example.test") || strings.Contains(bodyText, "codex-waste.json") {
		t.Fatalf("fleet ledger leaked private email or auth file name: %s", bodyText)
	}
	var ledgerResp QuotaLedgerFleetResponseDTO
	if err := json.Unmarshal(ledgerRec.Body.Bytes(), &ledgerResp); err != nil {
		t.Fatalf("decode ledger: %v", err)
	}
	if len(ledgerResp.Items) != 2 || ledgerResp.Items[0].AuthIndex != "codex-waste" || ledgerResp.Items[1].AuthIndex != "codex-fast" {
		t.Fatalf("fleet items order = %+v, want codex-waste before codex-fast", ledgerResp.Items)
	}
	if ledgerResp.Summary.TotalWindows != 2 {
		t.Fatalf("fleet summary = %+v, want 2 windows", ledgerResp.Summary)
	}
	if ledgerResp.Items[0].LatestCompleted == nil || ledgerResp.Items[0].LatestCompleted.Wasted == nil || ledgerResp.Items[0].LatestCompleted.Wasted.CostNanos == nil || *ledgerResp.Items[0].LatestCompleted.Wasted.CostNanos != 16*usd {
		t.Fatalf("codex-waste latest completed wasted = %+v, want $16", ledgerResp.Items[0].LatestCompleted)
	}

	// 3. Snapshot ownership mismatch on /capacity must omit foreign cycles from the replacement account.
	if _, err := handler.repo.SQL().ExecContext(ctx, `
		UPDATE quota_snapshots SET owner_fingerprint = 'previous-account-fp' WHERE auth_index = 'codex-waste'`); err != nil {
		t.Fatalf("mutate snapshot owner: %v", err)
	}
	mismatchReq := httptest.NewRequest(http.MethodGet, "/api/v1/management/quota/codex-waste/capacity?window=five_hour", nil)
	mismatchRctx := chi.NewRouteContext()
	mismatchRctx.URLParams.Add("authIndex", "codex-waste")
	mismatchReq = mismatchReq.WithContext(context.WithValue(mismatchReq.Context(), chi.RouteCtxKey, mismatchRctx))
	mismatchRec := httptest.NewRecorder()
	handler.getQuotaCapacityHistory(mismatchRec, mismatchReq)
	if mismatchRec.Code != http.StatusOK {
		t.Fatalf("mismatch capacity status = %d, body = %s", mismatchRec.Code, mismatchRec.Body.String())
	}
	var mismatchResp QuotaCapacityHistoryResponseDTO
	if err := json.Unmarshal(mismatchRec.Body.Bytes(), &mismatchResp); err != nil {
		t.Fatalf("decode mismatch capacity: %v", err)
	}
	if len(mismatchResp.Cycles) != 0 {
		t.Fatalf("owner mismatch must omit foreign cycles, got %+v", mismatchResp.Cycles)
	}
}

func TestQuotaLedgerOwnerSwitchLiveIsolationAndUnpricedComparableOrdering(t *testing.T) {
	t.Parallel()
	const (
		managementKey = "management-secret"
		hour          = int64(3600 * 1000)
		usd           = int64(1_000_000_000)
	)
	now := time.Date(2026, time.December, 16, 13, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()

	cpaServer := newFakeCPA(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/v8/management/credentials":
			_, _ = writer.Write([]byte(`{"files":[
				{"id":"f-swap","name":"codex-swap.json","auth_index":"codex-swap","type":"codex","provider":"codex","account_type":"oauth","email":"owner-b@example.test","priority":0,"status":"ready"},
				{"id":"f-dis","name":"codex-disabled.json","auth_index":"codex-disabled","type":"codex","provider":"codex","account_type":"oauth","email":"paused@example.test","priority":1,"status":"disabled","disabled":true}
			]}`))
		case "/v8/management/config/oauth/model-alias":
			_, _ = writer.Write([]byte(`{}`))
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(cpaServer.Close)

	handler := testHandler(t, "")
	handler.nowFn = func() time.Time { return now }
	cipher, err := crypto.New("01234567890123456789012345678901")
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, nonce, err := cipher.Encrypt([]byte(managementKey))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := handler.repo.UpsertInstance(ctx, domain.CPAInstance{
		ID: "default", Name: "Default", BaseURL: cpaServer.URL, UsageAddr: "127.0.0.1:8317",
		ManagementKeyCiphertext: ciphertext, ManagementKeyNonce: nonce, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	reset := nowMS + 2*hour
	start := reset - 5*hour
	obsA := start + hour
	obsB := start + 2*hour
	period := 5.0

	// Account A logs $50 before obsA and writes a snapshot tagged with owner A.
	if _, err := handler.repo.SQL().ExecContext(ctx,
		`INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
		 VALUES ('default', 'swap-a-1', 'group', 'codex-swap', ?, ?, 5000000, ?)`,
		start+30*60*1000, start+30*60*1000, 50*usd,
	); err != nil {
		t.Fatal(err)
	}
	ownerAFP := headerCredentialIdentity(management.AuthFile{ID: "f-swap", Name: "codex-swap.json", AuthIndex: "codex-swap", Type: "codex", Provider: "codex", AccountType: "oauth", Email: "owner-a@example.test"})
	ownerBFP := headerCredentialIdentity(management.AuthFile{ID: "f-swap", Name: "codex-swap.json", AuthIndex: "codex-swap", Type: "codex", Provider: "codex", AccountType: "oauth", Email: "owner-b@example.test"})
	winA, _ := json.Marshal([]quota.QuotaWindow{{
		ID: "five_hour", Kind: "five_hour", Scope: "standard",
		UsedPercent: new(float64(50)), RemainingPercent: new(float64(50)), ResetAtMS: &reset, PeriodHours: &period, ResetAccuracy: "exact",
	}})
	if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
		ID: "swap-snap-a", AuthIndex: "codex-swap", Provider: "codex", Status: "healthy",
		OwnerFingerprint: ownerAFP,
		WindowsJSON:      string(winA), ObservedAtMS: obsA, CreatedAtMS: obsA,
	}); err != nil {
		t.Fatal(err)
	}

	// Account B replaces Account A on the same auth_index and same window reset,
	// logging $1 before obsB and $0.50 between obsB and flat obsB2 (exercising
	// both whole-window and checkpoint-tail live queries).
	if _, err := handler.repo.SQL().ExecContext(ctx,
		`INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
		 VALUES ('default', 'swap-b-1', 'group', 'codex-swap', ?, ?, 100000, ?)`,
		obsA+30*60*1000, obsA+30*60*1000, 1*usd,
	); err != nil {
		t.Fatal(err)
	}
	winB, _ := json.Marshal([]quota.QuotaWindow{{
		ID: "five_hour", Kind: "five_hour", Scope: "standard",
		UsedPercent: new(float64(10)), RemainingPercent: new(float64(90)), ResetAtMS: &reset, PeriodHours: &period, ResetAccuracy: "exact",
	}})
	if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
		ID: "swap-snap-b", AuthIndex: "codex-swap", Provider: "codex", Status: "healthy",
		OwnerFingerprint: ownerBFP,
		WindowsJSON:      string(winB), ObservedAtMS: obsB, CreatedAtMS: obsB,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.repo.SQL().ExecContext(ctx,
		`INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
		 VALUES ('default', 'swap-b-2', 'group', 'codex-swap', ?, ?, 50000, ?)`,
		obsB+15*60*1000, obsB+15*60*1000, 5*usd/10,
	); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
		ID: "swap-snap-b-2", AuthIndex: "codex-swap", Provider: "codex", Status: "healthy",
		OwnerFingerprint: ownerBFP,
		WindowsJSON:      string(winB), ObservedAtMS: nowMS, CreatedAtMS: nowMS,
	}); err != nil {
		t.Fatal(err)
	}

	// 1. /capacity live ledger must count only Account B's $1.50 (excluding Account A's $50).
	capReq := httptest.NewRequest(http.MethodGet, "/api/v1/management/quota/codex-swap/capacity?window=five_hour", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("authIndex", "codex-swap")
	capReq = capReq.WithContext(context.WithValue(capReq.Context(), chi.RouteCtxKey, rctx))
	capRec := httptest.NewRecorder()
	handler.getQuotaCapacityHistory(capRec, capReq)
	if capRec.Code != http.StatusOK {
		t.Fatalf("capacity status = %d, body = %s", capRec.Code, capRec.Body.String())
	}
	var capResp QuotaCapacityHistoryResponseDTO
	if err := json.Unmarshal(capRec.Body.Bytes(), &capResp); err != nil {
		t.Fatalf("decode capacity: %v", err)
	}
	if len(capResp.Cycles) != 1 || capResp.Cycles[0].Usage.CostNanos != 15*usd/10 || capResp.Cycles[0].Usage.Requests != 2 {
		t.Fatalf("capacity live cycle leaked prior owner usage: %+v", capResp.Cycles)
	}

	// Disabled OAuth credential retains its completed-cycle ledger entry with Disabled=true.
	disabledFP := headerCredentialIdentity(management.AuthFile{ID: "f-dis", Name: "codex-disabled.json", AuthIndex: "codex-disabled", Type: "codex", Provider: "codex", AccountType: "oauth", Email: "paused@example.test", Disabled: true})
	if _, err := handler.repo.SQL().ExecContext(ctx,
		`INSERT INTO usage_events (instance_id, event_key, api_group_key, auth_index, timestamp_ms, created_at_ms, total_tokens, cost_nanos)
		 VALUES ('default', 'dis-hist-1', 'group', 'codex-disabled', ?, ?, 200000, ?)`,
		start-3*hour, start-3*hour, 2*usd,
	); err != nil {
		t.Fatal(err)
	}
	disWin, _ := json.Marshal([]quota.QuotaWindow{{
		ID: "five_hour", Kind: "five_hour", Scope: "standard",
		UsedPercent: new(float64(20)), RemainingPercent: new(float64(80)), ResetAtMS: &start, PeriodHours: &period, ResetAccuracy: "exact",
	}})
	if err := handler.repo.SaveQuotaSnapshot(ctx, repository.QuotaSnapshotRecord{
		ID: "dis-snap-1", AuthIndex: "codex-disabled", Provider: "codex", Status: "healthy",
		OwnerFingerprint: disabledFP,
		WindowsJSON:      string(disWin), ObservedAtMS: start - 5*60*1000, CreatedAtMS: start - 5*60*1000,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. /quota/ledger fleet endpoint must likewise exclude Account A's $50
	//    and retain disabled OAuth credentials with Disabled=true.
	ledgerReq := httptest.NewRequest(http.MethodGet, "/api/v1/management/quota/ledger", nil)
	ledgerRec := httptest.NewRecorder()
	handler.getQuotaLedger(ledgerRec, ledgerReq)
	if ledgerRec.Code != http.StatusOK {
		t.Fatalf("ledger status = %d, body = %s", ledgerRec.Code, ledgerRec.Body.String())
	}
	var ledgerResp QuotaLedgerFleetResponseDTO
	if err := json.Unmarshal(ledgerRec.Body.Bytes(), &ledgerResp); err != nil {
		t.Fatalf("decode ledger: %v", err)
	}
	if len(ledgerResp.Items) != 2 {
		t.Fatalf("fleet ledger items = %+v, want 2 items (including disabled)", ledgerResp.Items)
	}
	var swapItem, disabledItem *QuotaLedgerFleetItemDTO
	for i := range ledgerResp.Items {
		switch ledgerResp.Items[i].AuthIndex {
		case "codex-swap":
			swapItem = &ledgerResp.Items[i]
		case "codex-disabled":
			disabledItem = &ledgerResp.Items[i]
		}
	}
	if swapItem == nil || swapItem.Current == nil || swapItem.Current.Usage.CostNanos != 15*usd/10 {
		t.Fatalf("fleet ledger live cycle leaked prior owner usage: %+v", swapItem)
	}
	if disabledItem == nil || !disabledItem.Disabled || disabledItem.LatestCompleted == nil {
		t.Fatalf("disabled OAuth credential missing or flag cleared in fleet ledger: %+v", disabledItem)
	}

	// 3. Comparable completed ordering must exclude unpriced cycles even when a priced prior basis exists.
	wastedCost := 10 * usd
	unpricedPriorBasis := &QuotaCycleLedgerEntryDTO{
		IsCurrent:          false,
		Usage:              QuotaWindowUsageDTO{Requests: 1, PricedRequests: 0},
		Wasted:             &QuotaCycleValueTotalsDTO{Basis: quota.CapacityBasisPreviousWindow, CostNanos: &wastedCost},
		UncertaintyReasons: []string{quota.CycleUncertaintyPriorCycleBasis, quota.CycleUncertaintyUnpriced},
	}
	if _, ok := isComparableCompletedUnusedCost(unpricedPriorBasis); ok {
		t.Fatalf("unpriced completed cycle with inherited prior basis must not be treated as comparable")
	}
}
