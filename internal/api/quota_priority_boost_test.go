package api

import (
	"context"
	"encoding/json"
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
)

type priorityBoostFixture struct {
	mu                   sync.Mutex
	files                []map[string]any
	calls                []map[string]any
	ignorePriorityWrites bool
	garbleWriteResponses bool
	isListingDownAfter   bool
	isListingDown        bool
}

func (f *priorityBoostFixture) update(change func(*priorityBoostFixture)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *priorityBoostFixture) priorityOf(authIndex string) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, file := range f.files {
		if file["auth_index"] == authIndex {
			if p, ok := file["priority"].(int); ok {
				return p, true
			}
			return 0, true
		}
	}
	return 0, false
}

func (f *priorityBoostFixture) setPriority(authIndex string, priority int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, file := range f.files {
		if file["auth_index"] == authIndex {
			file["priority"] = priority
		}
	}
}

func newPriorityBoostTestEnv(t *testing.T, fixture *priorityBoostFixture, now time.Time) (*Handler, *httptest.Server, *http.Client) {
	t.Helper()
	const managementKey = "management-secret"

	cpaServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer "+managementKey {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		switch {
		case request.URL.Path == "/v8/management/config/config-version":
			_, _ = writer.Write([]byte(`8`))
		case request.URL.Path == "/v0/management/config.yaml" || request.URL.Path == "/v8/management/config.yaml":
			writer.Header().Set("Content-Type", "application/yaml")
			_, _ = writer.Write([]byte("config-version: 8\n"))
		case request.URL.Path == "/v8/management/config":
			_, _ = writer.Write([]byte(`{"routing":{"strategy":"round-robin"}}`))
		case request.URL.Path == "/v8/management/credentials" && request.Method == http.MethodGet:
			fixture.mu.Lock()
			if fixture.isListingDown {
				fixture.mu.Unlock()
				writer.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			payload := map[string]any{"files": fixture.files}
			data, _ := json.Marshal(payload)
			fixture.mu.Unlock()
			_, _ = writer.Write(data)
		case request.URL.Path == "/v8/management/credentials/fields" && request.Method == http.MethodPatch:
			var body map[string]any
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			name, _ := body["name"].(string)
			fixture.mu.Lock()
			fixture.calls = append(fixture.calls, body)
			for _, file := range fixture.files {
				if file["name"] == name && !fixture.ignorePriorityWrites {
					if rawPriority, ok := body["priority"].(float64); ok {
						file["priority"] = int(rawPriority)
					}
				}
			}
			isGarbled := fixture.garbleWriteResponses
			fixture.isListingDown = fixture.isListingDownAfter
			fixture.mu.Unlock()
			if isGarbled {
				_, _ = writer.Write([]byte(`{"status":`))
				return
			}
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
		case request.URL.Path == "/v8/management/credentials/status" && request.Method == http.MethodPatch:
			var body map[string]any
			if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			fixture.mu.Lock()
			for _, file := range fixture.files {
				if file["name"] == body["name"] {
					file["disabled"] = body["disabled"]
				}
			}
			fixture.mu.Unlock()
			_, _ = writer.Write([]byte(`{"status":"ok"}`))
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
		CPA: config.CPAConfig{BaseURL: cpaServer.URL, ManagementKey: managementKey},
	}, repo, cipher, slog.Default(), authManager)
	handler.nowFn = func() time.Time { return now }
	appServer := httptest.NewServer(handler.Router())
	t.Cleanup(appServer.Close)
	return handler, appServer, signedInClient(t, appServer.URL+"/api/auth/login", managementKey)
}

func saveWeeklyQuotaSnapshot(t *testing.T, repo *repository.Repository, authIndex, provider string, usedPercent float64, resetAtMS, observedAtMS int64) {
	t.Helper()
	rem := 100 - usedPercent
	windows := []quota.QuotaWindow{
		{
			ID:               "weekly",
			Kind:             "weekly",
			Scope:            "standard",
			UsedPercent:      &usedPercent,
			RemainingPercent: &rem,
			ResetAtMS:        &resetAtMS,
		},
	}
	rawWindows, err := json.Marshal(windows)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveQuotaSnapshot(context.Background(), repository.QuotaSnapshotRecord{
		ID:           "snap-" + authIndex,
		AuthIndex:    authIndex,
		Provider:     provider,
		ObservedAtMS: observedAtMS,
		CreatedAtMS:  observedAtMS,
		Status:       "healthy",
		WindowsJSON:  string(rawWindows),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestQuotaPriorityBoostPreferenceValidation(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	handler, appServer, httpClient := newPriorityBoostTestEnv(t, &priorityBoostFixture{}, now)

	for _, invalid := range []string{
		`{"enabled":true,"window_hours":0}`,
		`{"enabled":true,"window_hours":73}`,
		`{"enabled":true,"priority_delta":0}`,
		`{"enabled":true,"priority_delta":1001}`,
		`{"enabled":true,"extra":1}`,
	} {
		req, _ := http.NewRequest(http.MethodPut, appServer.URL+"/api/v1/preferences/"+repository.PreferenceQuotaPriorityBoost, strings.NewReader(invalid))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", appServer.URL)
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("PUT %s status = %d, want 400", invalid, resp.StatusCode)
		}
	}

	req, _ := http.NewRequest(http.MethodPut, appServer.URL+"/api/v1/preferences/"+repository.PreferenceQuotaPriorityBoost, strings.NewReader(`{"enabled":true,"window_hours":24,"priority_delta":10}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", appServer.URL)
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid PUT status = %d, want 200", resp.StatusCode)
	}

	req, _ = http.NewRequest(http.MethodPut, appServer.URL+"/api/v1/preferences/"+repository.PreferenceQuotaPriorityBoost, strings.NewReader(`{"Enabled":true,"Window_Hours":12}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", appServer.URL)
	resp, err = httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mixed-case PUT status = %d, want 200", resp.StatusCode)
	}
	stored, _, err := handler.repo.GetPreference(context.Background(), repository.PreferenceQuotaPriorityBoost)
	if err != nil {
		t.Fatal(err)
	}
	if settings := quota.ResolvePriorityBoostSettings(stored, true); !settings.Enabled || settings.WindowHours != 12 {
		t.Fatalf("stored %s resolves to %+v, want the enabled 12h policy that was accepted", stored, settings)
	}
}

func TestQuotaPriorityBoostLifecycleReconciliation(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	fixture := &priorityBoostFixture{
		files: []map[string]any{
			{"name": "expiring.json", "auth_index": "codex-expiring", "type": "codex", "provider": "codex", "email": "a@example.com", "priority": 0},
			{"name": "fresh.json", "auth_index": "codex-fresh", "type": "codex", "provider": "codex", "email": "b@example.com", "priority": 0},
			{"name": "exhausted.json", "auth_index": "codex-exhausted", "type": "codex", "provider": "codex", "email": "c@example.com", "priority": 0},
		},
	}
	handler, appServer, httpClient := newPriorityBoostTestEnv(t, fixture, now)
	ctx := context.Background()

	// Disable auto-refresh so the round only exercises priority boost reconciliation.
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaPriorityBoost, `{"enabled":true,"window_hours":24,"priority_delta":10}`); err != nil {
		t.Fatal(err)
	}

	in10h := now.Add(10 * time.Hour).UnixMilli()
	in72h := now.Add(72 * time.Hour).UnixMilli()
	saveWeeklyQuotaSnapshot(t, handler.repo, "codex-expiring", "codex", 35, in10h, nowMS)
	saveWeeklyQuotaSnapshot(t, handler.repo, "codex-fresh", "codex", 20, in72h, nowMS)
	saveWeeklyQuotaSnapshot(t, handler.repo, "codex-exhausted", "codex", 100, in10h, nowMS)

	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil {
		t.Fatalf("runQuotaAutoRefreshRound: %v", err)
	}
	if round.PriorityBoosted != 1 || round.PriorityRestored != 0 {
		t.Fatalf("round = %+v, want boosted=1 restored=0", round)
	}
	if p, _ := fixture.priorityOf("codex-expiring"); p != 10 {
		t.Fatalf("expiring priority = %d, want 10", p)
	}
	if p, _ := fixture.priorityOf("codex-fresh"); p != 0 {
		t.Fatalf("fresh priority = %d, want 0", p)
	}
	if p, _ := fixture.priorityOf("codex-exhausted"); p != 0 {
		t.Fatalf("exhausted priority = %d, want 0", p)
	}

	// GET /api/v1/management/routing projects the active priority_boost badge.
	resp, err := httpClient.Get(appServer.URL + "/api/v1/management/routing")
	if err != nil {
		t.Fatal(err)
	}
	var board routingBoardDTO
	if err := json.NewDecoder(resp.Body).Decode(&board); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	var foundBoost *routingPriorityBoostDTO
	for _, member := range board.Members {
		if member.ID == "expiring.json" {
			foundBoost = member.PriorityBoost
		}
	}
	if foundBoost == nil || foundBoost.OriginalPriority != 0 || foundBoost.BoostedPriority != 10 {
		t.Fatalf("routing board priority_boost = %+v, want 0->10", foundBoost)
	}

	// Changing priority_delta updates boosted priority relative to original_priority (no double stacking).
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaPriorityBoost, `{"enabled":true,"window_hours":24,"priority_delta":25}`); err != nil {
		t.Fatal(err)
	}
	round, err = handler.runQuotaAutoRefreshRound(ctx)
	if err != nil {
		t.Fatalf("delta change round: %v", err)
	}
	if round.PriorityBoosted != 1 {
		t.Fatalf("delta change round = %+v, want boosted=1", round)
	}
	if p, _ := fixture.priorityOf("codex-expiring"); p != 25 {
		t.Fatalf("priority after delta change = %d, want 25 (not 35)", p)
	}

	// Advancing clock past reset_at_ms restores original priority automatically.
	handler.nowFn = func() time.Time { return now.Add(11 * time.Hour) }
	round, err = handler.runQuotaAutoRefreshRound(ctx)
	if err != nil {
		t.Fatalf("post-reset round: %v", err)
	}
	if round.PriorityRestored != 1 {
		t.Fatalf("post-reset round = %+v, want restored=1", round)
	}
	if p, _ := fixture.priorityOf("codex-expiring"); p != 0 {
		t.Fatalf("priority after reset = %d, want 0", p)
	}
	if rec, _ := handler.repo.GetQuotaPriorityBoost(ctx, "codex-expiring"); rec != nil {
		t.Fatalf("expected boost record deleted after restore, got %+v", rec)
	}
}

func TestQuotaPriorityBoostDisableAndManualOverride(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	fixture := &priorityBoostFixture{
		files: []map[string]any{
			{"name": "acc1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex", "email": "1@example.com", "priority": 5},
			{"name": "acc2.json", "auth_index": "codex-2", "type": "codex", "provider": "codex", "email": "2@example.com", "priority": 5},
		},
	}
	handler, _, _ := newPriorityBoostTestEnv(t, fixture, now)
	ctx := context.Background()

	_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`)
	_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaPriorityBoost, `{"enabled":true,"window_hours":24,"priority_delta":10}`)

	in8h := now.Add(8 * time.Hour).UnixMilli()
	saveWeeklyQuotaSnapshot(t, handler.repo, "codex-1", "codex", 10, in8h, nowMS)
	saveWeeklyQuotaSnapshot(t, handler.repo, "codex-2", "codex", 10, in8h, nowMS)

	round, err := handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.PriorityBoosted != 2 {
		t.Fatalf("initial boost round = %+v, err=%v", round, err)
	}

	// Simulate manual priority edit on codex-1 (e.g. operator moved it to priority 2).
	fixture.setPriority("codex-1", 2)
	round, err = handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.PriorityBoosted != 0 || round.PriorityRestored != 0 {
		t.Fatalf("manual override round = %+v, err=%v", round, err)
	}
	if p, _ := fixture.priorityOf("codex-1"); p != 2 {
		t.Fatalf("codex-1 priority overwritten after manual override: %d", p)
	}
	// Turning the policy off restores codex-2 to 5 while leaving codex-1 at the operator's 2.
	_ = handler.repo.PutPreference(ctx, repository.PreferenceQuotaPriorityBoost, `{"enabled":false,"window_hours":24,"priority_delta":10}`)
	round, err = handler.runQuotaAutoRefreshRound(ctx)
	if err != nil || round.PriorityRestored != 1 {
		t.Fatalf("disable round = %+v, err=%v", round, err)
	}
	if p, _ := fixture.priorityOf("codex-2"); p != 5 {
		t.Fatalf("codex-2 priority after disable = %d, want 5", p)
	}
	if p, _ := fixture.priorityOf("codex-1"); p != 2 {
		t.Fatalf("codex-1 priority after disable = %d, want 2", p)
	}
}

func TestQuotaPriorityBoostLeavesPriorityChangedAfterRoundListing(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	fixture := &priorityBoostFixture{
		files: []map[string]any{
			{"name": "acc1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex", "email": "1@example.com", "priority": 0},
		},
	}
	handler, _, _ := newPriorityBoostTestEnv(t, fixture, now)
	ctx := context.Background()
	settings := quota.PriorityBoostSettings{Enabled: true, WindowHours: 24, PriorityDelta: 10}
	saveWeeklyQuotaSnapshot(t, handler.repo, "codex-1", "codex", 10, now.Add(8*time.Hour).UnixMilli(), nowMS)
	snapshots, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-1"})
	if err != nil {
		t.Fatal(err)
	}
	client, err := handler.capabilityClient(ctx)
	if err != nil {
		t.Fatal(err)
	}
	claims := map[string]int{"codex-1": 1}
	roundListing := func() map[string]management.AuthFile {
		listing, err := client.AuthFiles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		filesByIndex, _ := indexAuthFilesByAuthIndex(listing.Files)
		return filesByIndex
	}

	staleListing := roundListing()
	fixture.setPriority("codex-1", 50)
	if boosted, _ := handler.reconcilePriorityBoostsInRound(ctx, client, staleListing, claims, snapshots, settings, nowMS); boosted != 0 {
		t.Fatalf("boosted = %d, want 0", boosted)
	}
	if priority, _ := fixture.priorityOf("codex-1"); priority != 50 {
		t.Fatalf("priority = %d, want the operator's 50", priority)
	}

	if boosted, _ := handler.reconcilePriorityBoostsInRound(ctx, client, roundListing(), claims, snapshots, settings, nowMS); boosted != 1 {
		t.Fatalf("boosted = %d, want 1", boosted)
	}
	staleListing = roundListing()
	fixture.setPriority("codex-1", 70)
	settings.Enabled = false
	if _, restored := handler.reconcilePriorityBoostsInRound(ctx, client, staleListing, claims, snapshots, settings, nowMS); restored != 0 {
		t.Fatalf("restored = %d, want 0", restored)
	}
	if priority, _ := fixture.priorityOf("codex-1"); priority != 70 {
		t.Fatalf("priority = %d, want the operator's 70", priority)
	}
}

type weeklyBoostEnv struct {
	handler *Handler
	fixture *priorityBoostFixture
	now     time.Time
}

func newWeeklyBoostEnv(t *testing.T) weeklyBoostEnv {
	t.Helper()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	fixture := &priorityBoostFixture{
		files: []map[string]any{
			{"name": "acc1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex", "email": "1@example.com", "priority": 0},
		},
	}
	handler, _, _ := newPriorityBoostTestEnv(t, fixture, now)
	if err := handler.repo.PutPreference(context.Background(), repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`); err != nil {
		t.Fatal(err)
	}
	saveWeeklyQuotaSnapshot(t, handler.repo, "codex-1", "codex", 10, now.Add(10*time.Hour).UnixMilli(), now.UnixMilli())
	env := weeklyBoostEnv{handler: handler, fixture: fixture, now: now}
	env.setDelta(t, 10)
	return env
}

func (env weeklyBoostEnv) setDelta(t *testing.T, delta int) {
	t.Helper()
	policy, _ := json.Marshal(quota.PriorityBoostSettings{Enabled: true, WindowHours: 24, PriorityDelta: delta})
	if err := env.handler.repo.PutPreference(context.Background(), repository.PreferenceQuotaPriorityBoost, string(policy)); err != nil {
		t.Fatal(err)
	}
}

func (env weeklyBoostEnv) runRound(t *testing.T) quotaAutoRefreshRound {
	t.Helper()
	round, err := env.handler.runQuotaAutoRefreshRound(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return round
}

func (env weeklyBoostEnv) requirePriority(t *testing.T, want int) {
	t.Helper()
	if priority, _ := env.fixture.priorityOf("codex-1"); priority != want {
		t.Fatalf("priority = %d, want %d", priority, want)
	}
}

func (env weeklyBoostEnv) runPastReset(t *testing.T) quotaAutoRefreshRound {
	t.Helper()
	env.handler.nowFn = func() time.Time { return env.now.Add(11 * time.Hour) }
	return env.runRound(t)
}

func TestQuotaPriorityBoostKeepsOwnershipWhenAppliedWriteAnswersUnreadably(t *testing.T) {
	env := newWeeklyBoostEnv(t)
	env.fixture.update(func(fixture *priorityBoostFixture) { fixture.garbleWriteResponses = true })
	if round := env.runRound(t); round.PriorityBoosted != 1 {
		t.Fatalf("garbled boost round = %+v, want boosted=1", round)
	}
	env.fixture.update(func(fixture *priorityBoostFixture) { fixture.garbleWriteResponses = false })
	env.runRound(t)
	env.requirePriority(t, 10)

	if round := env.runPastReset(t); round.PriorityRestored != 1 {
		t.Fatalf("post-reset round = %+v, want restored=1", round)
	}
	env.requirePriority(t, 0)
}

func TestQuotaPriorityBoostRestoresAfterUnappliedDeltaChange(t *testing.T) {
	env := newWeeklyBoostEnv(t)
	env.runRound(t)
	env.setDelta(t, 25)
	env.fixture.update(func(fixture *priorityBoostFixture) { fixture.ignorePriorityWrites = true })
	if round := env.runRound(t); round.PriorityBoosted != 0 {
		t.Fatalf("unapplied delta round = %+v, want boosted=0", round)
	}
	env.fixture.update(func(fixture *priorityBoostFixture) { fixture.ignorePriorityWrites = false })

	if round := env.runPastReset(t); round.PriorityRestored != 1 {
		t.Fatalf("post-reset round = %+v, want restored=1", round)
	}
	env.requirePriority(t, 0)
}

func TestQuotaPriorityBoostRestoresAfterAppliedDeltaChangeWithoutReadback(t *testing.T) {
	env := newWeeklyBoostEnv(t)
	env.runRound(t)
	env.setDelta(t, 25)
	env.fixture.update(func(fixture *priorityBoostFixture) { fixture.isListingDownAfter = true })
	env.runRound(t)
	env.fixture.update(func(fixture *priorityBoostFixture) { fixture.isListingDownAfter, fixture.isListingDown = false, false })
	env.requirePriority(t, 25)

	env.runRound(t)
	if round := env.runPastReset(t); round.PriorityRestored != 1 {
		t.Fatalf("post-reset round = %+v, want restored=1", round)
	}
	env.requirePriority(t, 0)
}

func TestQuotaPriorityBoostRetriesNewBoostThatDidNotLandWithoutReadback(t *testing.T) {
	env := newWeeklyBoostEnv(t)
	env.fixture.update(func(fixture *priorityBoostFixture) {
		fixture.ignorePriorityWrites, fixture.isListingDownAfter = true, true
	})
	env.runRound(t)
	env.fixture.update(func(fixture *priorityBoostFixture) {
		fixture.ignorePriorityWrites, fixture.isListingDownAfter, fixture.isListingDown = false, false, false
	})
	env.requirePriority(t, 0)

	if round := env.runRound(t); round.PriorityBoosted != 1 {
		t.Fatalf("retry round = %+v, want boosted=1", round)
	}
	env.requirePriority(t, 10)
}

func TestQuotaPriorityBoostYieldsToManualEditWhileWritePending(t *testing.T) {
	env := newWeeklyBoostEnv(t)
	env.runRound(t)
	env.setDelta(t, 25)
	env.fixture.update(func(fixture *priorityBoostFixture) { fixture.isListingDownAfter = true })
	env.runRound(t)
	env.fixture.update(func(fixture *priorityBoostFixture) { fixture.isListingDownAfter, fixture.isListingDown = false, false })

	env.fixture.setPriority("codex-1", 70)
	env.runRound(t)
	if round := env.runPastReset(t); round.PriorityRestored != 0 {
		t.Fatalf("post-reset round = %+v, want restored=0", round)
	}
	env.requirePriority(t, 70)
}

func TestQuotaPriorityBoostRestoresCredentialPausedInSameRound(t *testing.T) {
	env := newWeeklyBoostEnv(t)
	env.runRound(t)
	env.requirePriority(t, 10)

	if err := env.handler.repo.PutPreference(context.Background(), repository.PreferenceQuotaAutoPause, `{"weekly_max_used_percent":5}`); err != nil {
		t.Fatal(err)
	}
	round := env.runRound(t)
	if round.AutoPaused != 1 || round.PriorityRestored != 1 {
		t.Fatalf("round = %+v, want one pause and one restore", round)
	}
	env.requirePriority(t, 0)
}
