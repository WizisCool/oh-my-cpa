package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/quota"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/statecoord"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

func TestQuotaHeaderSyncUpdatesOAuthManagementInRealTimeWithoutPollingOrAutoPause(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	baseNow := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	currentNow := baseNow

	var authFileReads atomic.Int32
	fixture := &autoPauseFixture{
		files: []map[string]any{
			{
				"id": "f-codex", "name": "codex-live.json", "auth_index": "codex-live",
				"type": "codex", "provider": "codex",
				"id_token": map[string]any{
					"chatgpt_account_id":                "acct-codex-live",
					"plan_type":                         "plus",
					"chatgpt_subscription_active_until": baseNow.Add(20 * 24 * time.Hour).Unix(),
				},
			},
			{
				"id": "f-claude", "name": "claude-live.json", "auth_index": "claude-live",
				"type": "claude", "provider": "claude",
				"organization_type": "claude_max", "rate_limit_tier": "default_claude_max_5x",
			},
			{
				"id": "f-ag", "name": "ag-live.json", "auth_index": "ag-live",
				"type": "antigravity", "provider": "antigravity",
			},
		},
		onAuthFilesRead: func() { authFileReads.Add(1) },
	}
	handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)
	handler.nowFn = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return currentNow
	}
	if err := handler.EnableStateCoordinator(ctx, StateCoordinatorOptions{RefreshInterval: time.Hour}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		handler.CloseAutoPause()
		handler.CloseStateCoordinator(context.Background())
	})

	// Both scheduled refresh and auto-pause are OFF: headers alone must keep OAuth Management current.
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{}`); err != nil {
		t.Fatal(err)
	}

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
				t.Fatal("timed out waiting for management-quota state_sync")
			}
		}
	}

	fetchOverview := func() map[string]QuotaItemDTO {
		t.Helper()
		resp, err := client.Get(appServer.URL + "/api/v1/management/quota")
		if err != nil {
			t.Fatalf("GET /api/v1/management/quota: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("quota overview status = %d, want 200", resp.StatusCode)
		}
		var body struct {
			Quotas []QuotaItemDTO `json:"quotas"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode quota overview: %v", err)
		}
		byIndex := make(map[string]QuotaItemDTO, len(body.Quotas))
		for _, item := range body.Quotas {
			byIndex[item.AuthIndex] = item
		}
		return byIndex
	}

	// Seed Claude with an earlier full refresh containing plan, grants, and seven_day_sonnet
	// plus a later failed refresh attempt that live headers must supersede.
	reset5h := baseNow.Add(4 * time.Hour)
	reset7d := baseNow.Add(6 * 24 * time.Hour)
	priorClaude := &quota.NormalizedQuota{
		AuthIndex:           "claude-live",
		Provider:            "claude",
		Status:              "healthy",
		ObservedAtMS:        baseNow.Add(-20 * time.Minute).UnixMilli(),
		Plan:                &quota.QuotaPlan{PlanType: "max", PlanLabel: "Claude Max", Tier: "elite", ExtraUsage: &quota.QuotaExtraUsage{IsEnabled: true, MonthlyLimitCents: 2500}},
		ResetGrants:         []quota.ClaudeResetGrant{{ID: "grant-1", ResetsTotal: 2, ResetsLeft: 1}},
		ResetGrantsObserved: true,
		Windows: []quota.QuotaWindow{
			{ID: "five_hour", Scope: "standard", UsedPercent: ptrFloat(15), RemainingPercent: ptrFloat(85), ResetAtMS: ptrInt64(reset5h.UnixMilli()), PeriodHours: ptrFloat(5), ResetAccuracy: "exact"},
			{ID: "seven_day", Scope: "standard", UsedPercent: ptrFloat(20), RemainingPercent: ptrFloat(80), ResetAtMS: ptrInt64(reset7d.UnixMilli()), PeriodHours: ptrFloat(168), ResetAccuracy: "exact"},
			{ID: "seven_day_sonnet", Scope: "model", Model: "claude-3-5-sonnet", UsedPercent: ptrFloat(12), RemainingPercent: ptrFloat(88), ResetAtMS: ptrInt64(reset7d.UnixMilli()), PeriodHours: ptrFloat(168), ResetAccuracy: "exact"},
		},
	}
	if err := handler.persistNormalizedQuotaSnapshot(ctx, priorClaude); err != nil {
		t.Fatal(err)
	}
	if err := handler.repo.SaveQuotaRefreshAttempt(ctx, repository.QuotaRefreshAttemptRecord{
		AuthIndex:     "claude-live",
		AttemptedAtMS: baseNow.Add(-2 * time.Minute).UnixMilli(),
		Outcome:       repository.QuotaRefreshAttemptFailed,
		Error:         "HTTP 429",
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Ingest live Codex (never previously refreshed) and Claude usage events with response headers.
	codexRaw := fmt.Sprintf(`{"request_id":"req-codex-1","auth_index":"codex-live","provider":"codex","timestamp":%q,"response_headers":{"x-codex-active-limit":"codex","x-codex-primary-used-percent":"28","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d","x-codex-secondary-used-percent":"14","x-codex-secondary-window-minutes":"10080","x-codex-secondary-reset-at":"%d"}}`,
		baseNow.Format(time.RFC3339), reset5h.Unix(), reset7d.Unix())
	claudeRaw := fmt.Sprintf(`{"request_id":"req-claude-1","auth_index":"claude-live","provider":"anthropic","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"0.37","anthropic-ratelimit-unified-5h-reset":"%d","anthropic-ratelimit-unified-7d-utilization":"0.24","anthropic-ratelimit-unified-7d-reset":"%d"}}`,
		baseNow.Format(time.RFC3339), reset5h.Unix(), reset7d.Unix())
	evCodex, err := usage.DecodeEvent(codexRaw, "default", baseNow)
	if err != nil {
		t.Fatal(err)
	}
	evClaude, err := usage.DecodeEvent(claudeRaw, "default", baseNow)
	if err != nil {
		t.Fatal(err)
	}

	handler.HandleIngestedUsageEvents([]usage.Event{evCodex, evClaude})
	awaitQuotaSync()

	// Zero upstream quota API calls should have been made.
	fixture.mu.Lock()
	totalUsageReads := fixture.usageReads["codex-live"] + fixture.usageReads["claude-live"]
	fixture.mu.Unlock()
	if totalUsageReads != 0 {
		t.Fatalf("expected 0 upstream quota API calls, got %d", totalUsageReads)
	}

	overview := fetchOverview()
	codexItem := overview["codex-live"]
	if codexItem.Status != "healthy" || codexItem.ObservedAtMS != baseNow.UnixMilli() || len(codexItem.Windows) != 2 {
		t.Fatalf("codex-live overview = %+v", codexItem)
	}
	if codexItem.Plan == nil || codexItem.Plan.PlanType != "plus" || codexItem.Plan.ExpiresSource != quota.PlanSourceCredentialSnapshot {
		t.Fatalf("codex-live plan = %+v, want plus snapshot hint", codexItem.Plan)
	}
	if *codexItem.Windows[0].RemainingPercent != 72 || *codexItem.Windows[0].ResetAtMS != reset5h.UnixMilli() {
		t.Fatalf("codex-live 5h = %+v, want 72%% remaining", codexItem.Windows[0])
	}
	if *codexItem.Windows[1].RemainingPercent != 86 || *codexItem.Windows[1].ResetAtMS != reset7d.UnixMilli() {
		t.Fatalf("codex-live weekly = %+v, want 86%% remaining", codexItem.Windows[1])
	}

	claudeItem := overview["claude-live"]
	if claudeItem.Status != "healthy" || claudeItem.ObservedAtMS != baseNow.UnixMilli() || len(claudeItem.Windows) != 3 {
		t.Fatalf("claude-live overview = status:%q observed:%d windows:%+v", claudeItem.Status, claudeItem.ObservedAtMS, claudeItem.Windows)
	}
	if claudeItem.Plan == nil || claudeItem.Plan.ExtraUsage == nil || !claudeItem.Plan.ExtraUsage.IsEnabled || len(claudeItem.ResetGrants) != 1 {
		t.Fatalf("claude-live lost prior plan/grants: plan=%+v grants=%+v", claudeItem.Plan, claudeItem.ResetGrants)
	}
	if claudeItem.Windows[0].ID != "five_hour" || *claudeItem.Windows[0].RemainingPercent != 63 {
		t.Fatalf("claude-live five_hour = %+v", claudeItem.Windows[0])
	}
	if claudeItem.Windows[1].ID != "seven_day" || *claudeItem.Windows[1].RemainingPercent != 76 {
		t.Fatalf("claude-live seven_day = %+v", claudeItem.Windows[1])
	}
	if claudeItem.Windows[2].ID != "seven_day_sonnet" || *claudeItem.Windows[2].RemainingPercent != 88 {
		t.Fatalf("claude-live seven_day_sonnet = %+v", claudeItem.Windows[2])
	}

	// 2. Unchanged headers with minor reset jitter skip both SQLite writes and CPA AuthFiles reads.
	histBefore, err := handler.repo.GetQuotaSnapshotHistory(ctx, "codex-live", 20)
	if err != nil || len(histBefore) != 1 {
		t.Fatalf("codex-live history before = %d, err=%v", len(histBefore), err)
	}
	readsBefore := authFileReads.Load()
	sameTS := baseNow.Add(30 * time.Second)
	sameRaw := fmt.Sprintf(`{"request_id":"req-codex-same","auth_index":"codex-live","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"28","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d","x-codex-secondary-used-percent":"14","x-codex-secondary-window-minutes":"10080","x-codex-secondary-reset-at":"%d"}}`,
		sameTS.Format(time.RFC3339), reset5h.Add(3*time.Second).Unix(), reset7d.Unix())
	evSame, err := usage.DecodeEvent(sameRaw, "default", sameTS)
	if err != nil {
		t.Fatal(err)
	}
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"codex-live": {signal: evSame.QuotaSignal, timestampMS: evSame.TimestampMS},
	})
	if readsAfter := authFileReads.Load(); readsAfter != readsBefore {
		t.Fatalf("unchanged header triggered %d CPA AuthFiles reads, want 0", readsAfter-readsBefore)
	}
	histAfter, err := handler.repo.GetQuotaSnapshotHistory(ctx, "codex-live", 20)
	if err != nil || len(histAfter) != 1 {
		t.Fatalf("unchanged header wrote redundant snapshot: len=%d err=%v", len(histAfter), err)
	}

	// 3. Delayed out-of-order header older than current snapshot never regresses usage.
	staleTS := baseNow.Add(-15 * time.Second)
	staleRaw := fmt.Sprintf(`{"request_id":"req-codex-old","auth_index":"codex-live","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"5","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
		staleTS.Format(time.RFC3339), reset5h.Unix())
	evOld, err := usage.DecodeEvent(staleRaw, "default", staleTS)
	if err != nil {
		t.Fatal(err)
	}
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"codex-live": {signal: evOld.QuotaSignal, timestampMS: evOld.TimestampMS},
	})
	latestMap, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-live"})
	if err != nil || latestMap["codex-live"].ObservedAtMS != baseNow.UnixMilli() {
		t.Fatalf("stale event regressed snapshot: %+v err=%v", latestMap["codex-live"], err)
	}

	// 4. Non-Codex/Claude credential (Antigravity) and unknown API key index never create snapshots
	// and are throttled from repeating CPA AuthFiles lookups.
	for _, bogus := range []string{"ag-live", "api-key-relay"} {
		bogusRaw := fmt.Sprintf(`{"request_id":"req-%s-1","auth_index":%q,"provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"50","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			bogus, bogus, baseNow.Format(time.RFC3339), reset5h.Unix())
		evBogus, err := usage.DecodeEvent(bogusRaw, "default", baseNow)
		if err != nil {
			t.Fatal(err)
		}
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			bogus: {signal: evBogus.QuotaSignal, timestampMS: evBogus.TimestampMS},
		})
		readsAfterFirst := authFileReads.Load()
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			bogus: {signal: evBogus.QuotaSignal, timestampMS: baseNow.Add(5 * time.Second).UnixMilli()},
		})
		if authFileReads.Load() != readsAfterFirst {
			t.Fatalf("%s repeated CPA AuthFiles read within ineligible TTL", bogus)
		}
		snaps, _ := handler.repo.GetLatestQuotaSnapshots(ctx, []string{bogus})
		if _, exists := snaps[bogus]; exists {
			t.Fatalf("%s must not persist header quota snapshot, got %+v", bogus, snaps[bogus])
		}
	}

	// 5. Credential replacement at the same auth_index drops the prior credential's plan and sub-windows.
	nowMu.Lock()
	currentNow = baseNow.Add(time.Minute)
	nowMu.Unlock()
	fixture.mu.Lock()
	fixture.files[1] = map[string]any{
		"id": "f-claude-replacement", "name": "claude-replacement.json", "auth_index": "claude-live",
		"type": "claude", "provider": "claude",
		"organization_type": "claude_pro", "rate_limit_tier": "default_claude_pro",
	}
	fixture.mu.Unlock()
	replaceRaw := fmt.Sprintf(`{"request_id":"req-claude-replace","auth_index":"claude-live","provider":"claude","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"0.10","anthropic-ratelimit-unified-5h-reset":"%d"}}`,
		currentNow.Format(time.RFC3339), reset5h.Unix())
	evReplace, err := usage.DecodeEvent(replaceRaw, "default", currentNow)
	if err != nil {
		t.Fatal(err)
	}
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"claude-live": {signal: evReplace.QuotaSignal, timestampMS: evReplace.TimestampMS},
	})
	overviewAfterSwap := fetchOverview()
	swapped := overviewAfterSwap["claude-live"]
	if swapped.Plan == nil || swapped.Plan.PlanType != "pro" || swapped.Plan.ExtraUsage != nil || len(swapped.ResetGrants) != 0 {
		t.Fatalf("replaced claude credential inherited prior plan/grants: plan=%+v grants=%+v", swapped.Plan, swapped.ResetGrants)
	}
	if len(swapped.Windows) != 1 || swapped.Windows[0].ID != "five_hour" || *swapped.Windows[0].RemainingPercent != 90 {
		t.Fatalf("replaced claude credential inherited prior windows: %+v", swapped.Windows)
	}
}

func TestQuotaHeaderSyncPersistsBreachReadingBeforeAutoPause(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	reset5h := now.Add(2 * time.Hour)
	var snapshotCheckedOnPatch atomic.Bool
	var snapshotUsedOnPatch atomic.Int64
	fixture := &autoPauseFixture{
		files: []map[string]any{
			{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
		},
	}
	handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)
	handler.nowFn = func() time.Time { return now }
	fixture.mu.Lock()
	fixture.onStatusPatch = func(disabled bool) {
		if !disabled {
			return
		}
		snaps, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-1"})
		if err != nil {
			return
		}
		if snap, ok := snaps["codex-1"]; ok {
			if norm := normalizedQuotaFromSnapshot("codex-1", snap); norm != nil && len(norm.Windows) == 1 && norm.Windows[0].UsedPercent != nil {
				snapshotUsedOnPatch.Store(int64(*norm.Windows[0].UsedPercent))
				snapshotCheckedOnPatch.Store(true)
			}
		}
	}
	fixture.mu.Unlock()
	t.Cleanup(func() { handler.CloseAutoPause() })

	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf(`{"request_id":"r-breach","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-active-limit":"codex","x-codex-primary-used-percent":"95","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
		now.Format(time.RFC3339), reset5h.Unix())
	ev, err := usage.DecodeEvent(raw, "default", now)
	if err != nil {
		t.Fatal(err)
	}
	handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
		"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS},
	})
	if !snapshotCheckedOnPatch.Load() || snapshotUsedOnPatch.Load() != 95 {
		t.Fatalf("expected 95%% breach reading persisted BEFORE CPA received disable patch; checked=%v used=%d",
			snapshotCheckedOnPatch.Load(), snapshotUsedOnPatch.Load())
	}

	resp, err := client.Get(appServer.URL + "/api/v1/management/quota")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Quotas []QuotaItemDTO `json:"quotas"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Quotas) != 1 {
		t.Fatalf("quotas len = %d, want 1", len(body.Quotas))
	}
	item := body.Quotas[0]
	if !item.Disabled || item.AutoPause == nil || !item.AutoPause.IsActive {
		t.Fatalf("expected active auto-pause on codex-1, got %+v", item)
	}
	if len(item.Windows) != 1 || *item.Windows[0].UsedPercent != 95 || *item.Windows[0].RemainingPercent != 5 {
		t.Fatalf("expected OAuth Management to display the 95%% header reading that triggered pause, got windows=%+v", item.Windows)
	}
}

func TestMergePendingQuotaSignalDoesNotPromoteStaleWindows(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC).UnixMilli()
	t2 := t0 + 3*time.Minute.Milliseconds()
	reset5h := t2 + 2*time.Hour.Milliseconds()
	reset7d := t2 + 5*24*time.Hour.Milliseconds()

	sig5h := quotaAutoPauseSignal{
		timestampMS: t0,
		signal: &usage.QuotaSignalSnapshot{
			Provider: "codex",
			Windows: []usage.QuotaSignalWindow{
				{ID: "five_hour", UsedPercent: 95, ResetAtMS: reset5h, PeriodHours: 5, ResetAccuracy: "exact"},
			},
		},
	}
	sigWeeklyLater := quotaAutoPauseSignal{
		timestampMS: t2,
		signal: &usage.QuotaSignalSnapshot{
			Provider: "codex",
			Windows: []usage.QuotaSignalWindow{
				{ID: "weekly", UsedPercent: 20, ResetAtMS: reset7d, PeriodHours: 168, ResetAccuracy: "exact"},
			},
		},
	}

	// A newer partial signal must never promote windows from an earlier timestamp.
	mergedLater := mergePendingQuotaSignal(sig5h, sigWeeklyLater)
	if mergedLater.timestampMS != t2 || mergedLater.signal == nil || len(mergedLater.signal.Windows) != 1 || mergedLater.signal.Windows[0].ID != "weekly" {
		t.Fatalf("mergePendingQuotaSignal(T0, T2) promoted stale window: %+v", mergedLater)
	}

	// An older signal arriving after a newer pending signal is ignored.
	mergedOlder := mergePendingQuotaSignal(sigWeeklyLater, sig5h)
	if mergedOlder.timestampMS != t2 || mergedOlder.signal == nil || len(mergedOlder.signal.Windows) != 1 || mergedOlder.signal.Windows[0].ID != "weekly" {
		t.Fatalf("mergePendingQuotaSignal(T2, T0) regressed newer signal: %+v", mergedOlder)
	}

	// Complementary windows from the exact same timestamp still merge safely.
	sigWeeklySameTS := quotaAutoPauseSignal{
		timestampMS: t0,
		signal: &usage.QuotaSignalSnapshot{
			Provider: "codex",
			Windows: []usage.QuotaSignalWindow{
				{ID: "weekly", UsedPercent: 20, ResetAtMS: reset7d, PeriodHours: 168, ResetAccuracy: "exact"},
			},
		},
	}
	mergedSame := mergePendingQuotaSignal(sig5h, sigWeeklySameTS)
	if mergedSame.timestampMS != t0 || mergedSame.signal == nil || len(mergedSame.signal.Windows) != 2 {
		t.Fatalf("mergePendingQuotaSignal(T0, T0) failed to merge equal-timestamp complementary windows: %+v", mergedSame)
	}

	// Different providers at the same timestamp never mix windows.
	sigClaudeSameTS := quotaAutoPauseSignal{
		timestampMS: t0,
		signal: &usage.QuotaSignalSnapshot{
			Provider: "claude",
			Windows: []usage.QuotaSignalWindow{
				{ID: "weekly", UsedPercent: 20, ResetAtMS: reset7d, PeriodHours: 168, ResetAccuracy: "exact"},
			},
		},
	}
	mergedCrossProvider := mergePendingQuotaSignal(sig5h, sigClaudeSameTS)
	if mergedCrossProvider.signal == nil || mergedCrossProvider.signal.Provider != "claude" || len(mergedCrossProvider.signal.Windows) != 1 {
		t.Fatalf("mergePendingQuotaSignal mixed providers: %+v", mergedCrossProvider)
	}
}

func TestQuotaHeaderSyncRejectsStaleWindowPromotionAcrossRestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t0 := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Minute)
	t2 := t0.Add(4 * time.Minute)
	reset5h := t2.Add(4 * time.Hour)
	reset7d := t2.Add(6 * 24 * time.Hour)

	fixture := &autoPauseFixture{
		files: []map[string]any{
			{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
		},
	}
	handler, appServer, client := newAutoPauseTestEnv(t, fixture, false)
	handler.nowFn = func() time.Time { return t2 }
	t.Cleanup(func() { handler.CloseAutoPause() })

	if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`); err != nil {
		t.Fatal(err)
	}

	// Seed SQLite directly (without populating in-memory lastAcceptedSignalMS) to
	// simulate a restart after a T1 recovery snapshot reset five_hour back to 0%.
	restoredAtT1 := &quota.NormalizedQuota{
		AuthIndex:    "codex-1",
		Provider:     "codex",
		Status:       "healthy",
		ObservedAtMS: t1.UnixMilli(),
		Windows: []quota.QuotaWindow{
			{ID: "five_hour", Scope: "standard", UsedPercent: ptrFloat(0), RemainingPercent: ptrFloat(100), ResetAtMS: ptrInt64(reset5h.UnixMilli()), PeriodHours: ptrFloat(5), ResetAccuracy: "exact"},
		},
	}
	if err := handler.repo.SaveQuotaSnapshot(ctx, quotaSnapshotRecordOf(restoredAtT1)); err != nil {
		t.Fatal(err)
	}

	// Enqueue a delayed T0 breaching 5h signal followed in the same batch by a T2
	// weekly-only signal. T0's stale 95% 5h window must NOT be promoted to T2.
	rawT0 := fmt.Sprintf(`{"request_id":"r-t0","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"95","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
		t0.Format(time.RFC3339), reset5h.Unix())
	rawT2 := fmt.Sprintf(`{"request_id":"r-t2","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-secondary-used-percent":"20","x-codex-secondary-window-minutes":"10080","x-codex-secondary-reset-at":"%d"}}`,
		t2.Format(time.RFC3339), reset7d.Unix())
	evT0, err := usage.DecodeEvent(rawT0, "default", t0)
	if err != nil {
		t.Fatal(err)
	}
	evT2, err := usage.DecodeEvent(rawT2, "default", t2)
	if err != nil {
		t.Fatal(err)
	}

	handler.HandleIngestedUsageEvents([]usage.Event{evT0, evT2})

	// Wait for the drain goroutine to finish the entire batch (including auto-pause
	// evaluation) on a live context rather than cancelling it via CloseAutoPause.
	deadline := time.Now().Add(3 * time.Second)
	for {
		handler.quotaAutoPause.mu.Lock()
		doneDraining := !handler.quotaAutoPause.draining && len(handler.quotaAutoPause.pending) == 0
		handler.quotaAutoPause.mu.Unlock()
		snaps, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-1"})
		if err != nil {
			t.Fatal(err)
		}
		if doneDraining && snaps["codex-1"].ObservedAtMS == t2.UnixMilli() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for T2 drain completion; drainingDone=%v latest=%+v", doneDraining, snaps["codex-1"])
		}
		time.Sleep(15 * time.Millisecond)
	}

	pauseRec, err := handler.repo.GetQuotaAutoPause(ctx, "codex-1")
	if err != nil {
		t.Fatal(err)
	}
	if pauseRec != nil && pauseRec.IsActivePause() {
		t.Fatalf("credential was falsely auto-paused by stale T0 window promoted to T2: %+v", pauseRec)
	}

	resp, err := client.Get(appServer.URL + "/api/v1/management/quota")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Quotas []QuotaItemDTO `json:"quotas"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Quotas) != 1 {
		t.Fatalf("quotas len = %d, want 1", len(body.Quotas))
	}
	item := body.Quotas[0]
	if item.Disabled {
		t.Fatalf("expected codex-1 to remain enabled, got %+v", item)
	}
	byID := make(map[string]quota.QuotaWindow, len(item.Windows))
	for _, w := range item.Windows {
		byID[w.ID] = w
	}
	w5h, ok := byID["five_hour"]
	if !ok || w5h.UsedPercent == nil || *w5h.UsedPercent != 0 {
		t.Fatalf("five_hour regressed from restored 0%%: %+v", byID)
	}
	w7d, ok := byID["weekly"]
	if !ok || w7d.UsedPercent == nil || *w7d.UsedPercent != 20 {
		t.Fatalf("weekly did not update to 20%%: %+v", byID)
	}

	// Verify recordAcceptedEvidence prunes older pending signals and HandleIngestedUsageEvents
	// drops events older than lastAcceptedSignalMS.
	state := &quotaAutoPauseState{
		pending: map[string]quotaAutoPauseSignal{
			"codex-1": {signal: evT0.QuotaSignal, timestampMS: t0.UnixMilli()},
		},
	}
	state.recordAcceptedEvidence("codex-1", t1.UnixMilli())
	if _, stillPending := state.pending["codex-1"]; stillPending {
		t.Fatalf("recordAcceptedEvidence failed to prune older pending signal")
	}
	guardHandler := &Handler{
		repo: handler.repo,
		quotaAutoPause: quotaAutoPauseState{
			lastAcceptedSignalMS: map[string]int64{"codex-1": t1.UnixMilli()},
			draining:             true,
		},
	}
	guardHandler.HandleIngestedUsageEvents([]usage.Event{evT0})
	if len(guardHandler.quotaAutoPause.pending) != 0 {
		t.Fatalf("HandleIngestedUsageEvents enqueued signal older than lastAcceptedSignalMS: %+v", guardHandler.quotaAutoPause.pending)
	}
}

func TestQuotaHeaderSyncReviewHardening(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("provider mismatch on delayed signal does not mark live Claude index ineligible", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)
		reset5h := now.Add(3 * time.Hour)
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-claude", "name": "claude-1.json", "auth_index": "shared-idx", "type": "claude", "provider": "claude"},
			},
		}
		handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
		handler.nowFn = func() time.Time { return now }
		t.Cleanup(func() { handler.CloseAutoPause() })

		if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{}`); err != nil {
			t.Fatal(err)
		}

		// Delayed Codex signal hits shared-idx now held by Claude -> must be rejected
		// WITHOUT caching index-wide ineligibility.
		codexRaw := fmt.Sprintf(`{"request_id":"r-mismatch","auth_index":"shared-idx","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"40","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			now.Format(time.RFC3339), reset5h.Unix())
		evCodex, err := usage.DecodeEvent(codexRaw, "default", now)
		if err != nil {
			t.Fatal(err)
		}
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"shared-idx": {signal: evCodex.QuotaSignal, timestampMS: evCodex.TimestampMS},
		})
		if handler.quotaAutoPause.isHeaderIneligible("shared-idx", now.UnixMilli()) {
			t.Fatal("delayed provider mismatch erroneously marked enabled Claude index ineligible")
		}
		if snapsAfterMismatch, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"shared-idx"}); err != nil || len(snapsAfterMismatch) != 0 {
			t.Fatalf("mismatched Codex header must not write a snapshot for Claude credential; snaps=%+v err=%v", snapsAfterMismatch, err)
		}

		// Immediately following valid Claude signal must succeed.
		claudeTS := now.Add(5 * time.Second)
		claudeRaw := fmt.Sprintf(`{"request_id":"r-claude-ok","auth_index":"shared-idx","provider":"anthropic","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"0.33","anthropic-ratelimit-unified-5h-reset":"%d"}}`,
			claudeTS.Format(time.RFC3339), reset5h.Unix())
		evClaude, err := usage.DecodeEvent(claudeRaw, "default", claudeTS)
		if err != nil {
			t.Fatal(err)
		}
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"shared-idx": {signal: evClaude.QuotaSignal, timestampMS: evClaude.TimestampMS},
		})
		snaps, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"shared-idx"})
		if err != nil || snaps["shared-idx"].Provider != "claude" {
			t.Fatalf("expected valid Claude header to persist immediately after mismatch; snap=%+v err=%v", snaps["shared-idx"], err)
		}
	})

	t.Run("partial header merges against fresh SQLite snapshot when full refresh commits during AuthFiles", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)
		t1 := t0.Add(time.Minute)
		t2 := t0.Add(2 * time.Minute)
		reset5h := t2.Add(4 * time.Hour)
		reset7d := t2.Add(6 * 24 * time.Hour)

		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
			},
		}
		handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
		handler.nowFn = func() time.Time { return t2 }
		t.Cleanup(func() { handler.CloseAutoPause() })

		// Initial T0 snapshot: 5h=10%, weekly=20%.
		if err := handler.persistNormalizedQuotaSnapshot(ctx, &quota.NormalizedQuota{
			AuthIndex:    "codex-1",
			Provider:     "codex",
			Status:       "healthy",
			ObservedAtMS: t0.UnixMilli(),
			Windows: []quota.QuotaWindow{
				{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: ptrFloat(10), RemainingPercent: ptrFloat(90), ResetAtMS: ptrInt64(reset5h.UnixMilli()), PeriodHours: ptrFloat(5), ResetAccuracy: "exact"},
				{ID: "weekly", Kind: "weekly", Scope: "standard", UsedPercent: ptrFloat(20), RemainingPercent: ptrFloat(80), ResetAtMS: ptrInt64(reset7d.UnixMilli()), PeriodHours: ptrFloat(168), ResetAccuracy: "exact"},
			},
		}); err != nil {
			t.Fatal(err)
		}

		// Simulate a concurrent full refresh committing T1 (5h=40%, weekly=20%) while AuthFiles is in flight.
		var injected sync.Once
		fixture.mu.Lock()
		fixture.onAuthFilesRead = func() {
			injected.Do(func() {
				_ = handler.persistNormalizedQuotaSnapshot(ctx, &quota.NormalizedQuota{
					AuthIndex:    "codex-1",
					Provider:     "codex",
					Status:       "healthy",
					ObservedAtMS: t1.UnixMilli(),
					Windows: []quota.QuotaWindow{
						{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: ptrFloat(40), RemainingPercent: ptrFloat(60), ResetAtMS: ptrInt64(reset5h.UnixMilli()), PeriodHours: ptrFloat(5), ResetAccuracy: "exact"},
						{ID: "weekly", Kind: "weekly", Scope: "standard", UsedPercent: ptrFloat(20), RemainingPercent: ptrFloat(80), ResetAtMS: ptrInt64(reset7d.UnixMilli()), PeriodHours: ptrFloat(168), ResetAccuracy: "exact"},
					},
				})
			})
		}
		fixture.mu.Unlock()

		// Weekly-only header at T2 (weekly=25%) must preserve T1's 40% five_hour, not regress to T0's 10%.
		rawWeekly := fmt.Sprintf(`{"request_id":"r-weekly","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-secondary-used-percent":"25","x-codex-secondary-window-minutes":"10080","x-codex-secondary-reset-at":"%d"}}`,
			t2.Format(time.RFC3339), reset7d.Unix())
		evWeekly, err := usage.DecodeEvent(rawWeekly, "default", t2)
		if err != nil {
			t.Fatal(err)
		}
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: evWeekly.QuotaSignal, timestampMS: evWeekly.TimestampMS},
		})

		snaps, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-1"})
		if err != nil {
			t.Fatal(err)
		}
		norm := normalizedQuotaFromSnapshot("codex-1", snaps["codex-1"])
		byID := make(map[string]quota.QuotaWindow, len(norm.Windows))
		for _, w := range norm.Windows {
			byID[w.ID] = w
		}
		if w := byID["five_hour"]; w.UsedPercent == nil || *w.UsedPercent != 40 {
			t.Fatalf("five_hour regressed across concurrent full refresh: %+v", byID)
		}
		if w := byID["weekly"]; w.UsedPercent == nil || *w.UsedPercent != 25 {
			t.Fatalf("weekly did not update to 25%%: %+v", byID)
		}
	})

	t.Run("transient AuthFiles outage retries live header update even with polling and auto-pause off", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 6, 16, 30, 0, 0, time.UTC)
		reset5h := now.Add(4 * time.Hour)
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
			},
			authFilesErrCode: http.StatusInternalServerError,
		}
		handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
		handler.nowFn = func() time.Time { return now }
		t.Cleanup(func() { handler.CloseAutoPause() })

		if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoRefresh, `{"interval_minutes":0,"refresh_on_reset":false}`); err != nil {
			t.Fatal(err)
		}
		if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{}`); err != nil {
			t.Fatal(err)
		}

		raw := fmt.Sprintf(`{"request_id":"r-retry","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"42","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			now.Format(time.RFC3339), reset5h.Unix())
		ev, err := usage.DecodeEvent(raw, "default", now)
		if err != nil {
			t.Fatal(err)
		}
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS},
		})
		if !handler.quotaAutoPause.hasRetrySignals(now.UnixMilli()) {
			t.Fatal("expected transient AuthFiles failure to retain header signal for retry when auto-pause is off")
		}

		// Restore CPA AuthFiles and run one scheduler tick -> retained header persists.
		fixture.mu.Lock()
		fixture.authFilesErrCode = 0
		fixture.mu.Unlock()
		if _, err := handler.runQuotaAutoRefreshRound(ctx); err != nil {
			t.Fatal(err)
		}
		snaps, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-1"})
		if err != nil {
			t.Fatal(err)
		}
		norm := normalizedQuotaFromSnapshot("codex-1", snaps["codex-1"])
		if norm == nil || len(norm.Windows) != 1 || *norm.Windows[0].UsedPercent != 42 {
			t.Fatalf("retained header signal did not persist after CPA recovery: %+v", norm)
		}
	})

	t.Run("stale trailing timer callback does not clobber replacement timer slot", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{}
		replacement := time.NewTimer(time.Hour)
		defer replacement.Stop()
		handler.quotaAutoPause.headerSyncTimer = replacement
		handler.quotaAutoPause.headerSyncTimerGen = 2
		handler.quotaAutoPause.headerSyncPending = true

		// Callback from earlier generation 1 arrives late after generation 2 took ownership.
		handler.flushQuotaHeaderStateSync(1)
		if handler.quotaAutoPause.headerSyncTimer != replacement || !handler.quotaAutoPause.headerSyncPending {
			t.Fatal("stale timer generation cleared replacement timer slot or pending flag")
		}
	})

	t.Run("transient snapshot write failure defers auto-pause until save succeeds on retry", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 6, 17, 0, 0, 0, time.UTC)
		reset5h := now.Add(3 * time.Hour)
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": "f-1", "name": "codex-1.json", "auth_index": "codex-1", "type": "codex", "provider": "codex"},
			},
		}
		handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
		handler.nowFn = func() time.Time { return now }
		t.Cleanup(func() { handler.CloseAutoPause() })

		if err := handler.repo.PutPreference(ctx, repository.PreferenceQuotaAutoPause, `{"five_hour_max_used_percent":90}`); err != nil {
			t.Fatal(err)
		}
		// Inject a transient SQLite failure on quota_snapshots inserts.
		if _, err := handler.repo.SQL().ExecContext(ctx, `
			CREATE TRIGGER fail_snapshot_insert BEFORE INSERT ON quota_snapshots
			BEGIN SELECT RAISE(ABORT, 'disk busy'); END`); err != nil {
			t.Fatal(err)
		}

		raw := fmt.Sprintf(`{"request_id":"r-fail-snap","auth_index":"codex-1","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"95","x-codex-primary-window-minutes":"300","x-codex-primary-reset-at":"%d"}}`,
			now.Format(time.RFC3339), reset5h.Unix())
		ev, err := usage.DecodeEvent(raw, "default", now)
		if err != nil {
			t.Fatal(err)
		}
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"codex-1": {signal: ev.QuotaSignal, timestampMS: ev.TimestampMS},
		})
		fixture.mu.Lock()
		patchesBeforeRecovery := fixture.statusPatchAttempts
		fixture.mu.Unlock()
		if patchesBeforeRecovery != 0 {
			t.Fatalf("expected auto-pause deferred while breaching snapshot save failed; got %d CPA disable patches", patchesBeforeRecovery)
		}

		// Recover SQLite and run one tick -> snapshot commits and credential pauses.
		if _, err := handler.repo.SQL().ExecContext(ctx, `DROP TRIGGER fail_snapshot_insert`); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.runQuotaAutoRefreshRound(ctx); err != nil {
			t.Fatal(err)
		}
		snaps, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"codex-1"})
		if err != nil || snaps["codex-1"].ObservedAtMS != now.UnixMilli() {
			t.Fatalf("expected breaching snapshot committed on retry; snaps=%+v err=%v", snaps, err)
		}
		pauseRec, err := handler.repo.GetQuotaAutoPause(ctx, "codex-1")
		if err != nil || pauseRec == nil || !pauseRec.IsActivePause() {
			t.Fatalf("expected auto-pause applied on retry after snapshot committed; pause=%+v err=%v", pauseRec, err)
		}
	})

	t.Run("recordOperationsAutoPauseSync clears header ineligibility on enable even when local sync fails", func(t *testing.T) {
		t.Parallel()
		handler := &Handler{}
		nowMS := time.Date(2026, 12, 6, 17, 15, 0, 0, time.UTC).UnixMilli()
		handler.quotaAutoPause.markHeaderIneligible("codex-1", nowMS)
		handler.recordOperationsAutoPauseSync("codex-1", false, errors.New("db busy"))
		if handler.quotaAutoPause.isHeaderIneligible("codex-1", nowMS) {
			t.Fatal("expected header ineligibility cleared on CPA enable even when local pause sync failed")
		}
	})

	t.Run("durable snapshot owner fingerprint isolates cross-restart replacements and keeps Claude replacement windows", func(t *testing.T) {
		t.Parallel()
		t0 := time.Date(2026, 12, 6, 17, 30, 0, 0, time.UTC)
		t1 := t0.Add(time.Minute)
		t2 := t0.Add(2 * time.Minute)
		reset5h := t2.Add(4 * time.Hour)
		reset7d := t2.Add(6 * 24 * time.Hour)

		fileA := management.AuthFile{ID: "id-a", Name: "claude-a.json", AuthIndex: "claude-slot", Type: "claude", Provider: "claude", Account: "acct-a"}
		fileB := management.AuthFile{ID: "id-b", Name: "claude-b.json", AuthIndex: "claude-slot", Type: "claude", Provider: "claude", Account: "acct-b", OrganizationType: "claude_pro", RateLimitTier: "default_claude_pro"}
		fixture := &autoPauseFixture{
			files: []map[string]any{
				{"id": fileB.ID, "name": fileB.Name, "auth_index": fileB.AuthIndex, "type": "claude", "provider": "claude", "account": fileB.Account, "organization_type": fileB.OrganizationType, "rate_limit_tier": fileB.RateLimitTier},
			},
		}
		handler, _, _ := newAutoPauseTestEnv(t, fixture, false)
		handler.nowFn = func() time.Time { return t2 }
		t.Cleanup(func() { handler.CloseAutoPause() })

		// Persist credential A's snapshot with A's durable owner fingerprint, then clear
		// in-memory headerIdentities to simulate a restart while priming Claude's read
		// gate with A to exercise the read-gate replacement path too.
		priorA := &quota.NormalizedQuota{
			AuthIndex:           "claude-slot",
			Provider:            "claude",
			Status:              "healthy",
			ObservedAtMS:        t0.UnixMilli(),
			Plan:                &quota.QuotaPlan{PlanType: "max", PlanLabel: "Claude Max", Tier: "elite"},
			ResetGrants:         []quota.ClaudeResetGrant{{ID: "grant-a", ResetsTotal: 2, ResetsLeft: 1}},
			ResetGrantsObserved: true,
			Windows: []quota.QuotaWindow{
				{ID: "five_hour", Scope: "standard", UsedPercent: ptrFloat(50), RemainingPercent: ptrFloat(50), ResetAtMS: ptrInt64(reset5h.UnixMilli()), PeriodHours: ptrFloat(5), ResetAccuracy: "exact"},
				{ID: "seven_day_sonnet", Scope: "model", Model: "claude-sonnet", UsedPercent: ptrFloat(30), RemainingPercent: ptrFloat(70), ResetAtMS: ptrInt64(reset7d.UnixMilli()), PeriodHours: ptrFloat(168), ResetAccuracy: "exact"},
			},
		}
		if err := handler.persistNormalizedQuotaSnapshotForFile(ctx, fileA, priorA); err != nil {
			t.Fatal(err)
		}
		handler.quotaAutoPause.mu.Lock()
		handler.quotaAutoPause.headerIdentities = nil
		handler.quotaAutoPause.mu.Unlock()
		_, _ = handler.quotaReadGates.claudeGate().readOptions("claude-slot", fileA, priorA, t0.UnixMilli())

		// First header for replacement B (5h only) must drop A's grants/plan/sonnet window.
		rawB5h := fmt.Sprintf(`{"request_id":"r-b-5h","auth_index":"claude-slot","provider":"claude","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"0.15","anthropic-ratelimit-unified-5h-reset":"%d"}}`,
			t1.Format(time.RFC3339), reset5h.Unix())
		evB5h, err := usage.DecodeEvent(rawB5h, "default", t1)
		if err != nil {
			t.Fatal(err)
		}
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"claude-slot": {signal: evB5h.QuotaSignal, timestampMS: evB5h.TimestampMS},
		})

		// Second header for replacement B (weekly only) must KEEP B's 5h window even though
		// Claude's read gate originally tracked A, and must NOT mark profile/grants fresh.
		rawB7d := fmt.Sprintf(`{"request_id":"r-b-7d","auth_index":"claude-slot","provider":"claude","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-7d-utilization":"0.25","anthropic-ratelimit-unified-7d-reset":"%d"}}`,
			t2.Format(time.RFC3339), reset7d.Unix())
		evB7d, err := usage.DecodeEvent(rawB7d, "default", t2)
		if err != nil {
			t.Fatal(err)
		}
		handler.processAutoPauseSignals(ctx, map[string]quotaAutoPauseSignal{
			"claude-slot": {signal: evB7d.QuotaSignal, timestampMS: evB7d.TimestampMS},
		})

		snaps, err := handler.repo.GetLatestQuotaSnapshots(ctx, []string{"claude-slot"})
		if err != nil {
			t.Fatal(err)
		}
		norm := normalizedQuotaFromSnapshot("claude-slot", snaps["claude-slot"])
		if norm.Plan == nil || norm.Plan.PlanType != "pro" || len(norm.ResetGrants) != 0 {
			t.Fatalf("replacement B inherited A's plan/grants: plan=%+v grants=%+v", norm.Plan, norm.ResetGrants)
		}
		byID := make(map[string]quota.QuotaWindow, len(norm.Windows))
		for _, w := range norm.Windows {
			byID[w.ID] = w
		}
		if _, leaked := byID["seven_day_sonnet"]; leaked {
			t.Fatalf("replacement B inherited A's seven_day_sonnet window: %+v", byID)
		}
		if w5h, ok := byID["five_hour"]; !ok || w5h.UsedPercent == nil || *w5h.UsedPercent != 15 {
			t.Fatalf("replacement B lost its own 5h window on second partial header: %+v", byID)
		}
		if w7d, ok := byID["seven_day"]; !ok || w7d.UsedPercent == nil || *w7d.UsedPercent != 25 {
			t.Fatalf("replacement B missing weekly window: %+v", byID)
		}
		opts, _ := handler.quotaReadGates.claudeGate().readOptions("claude-slot", fileB, norm, t2.UnixMilli())
		if opts.IsClaudeProfileFresh || opts.IsClaudeResetGrantsFresh {
			t.Fatalf("header saves must not mark Claude profile or reset grants fresh: %+v", opts)
		}
	})
}

func ptrFloat(v float64) *float64 { return &v }
func ptrInt64(v int64) *int64     { return &v }
