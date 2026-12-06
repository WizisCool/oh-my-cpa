package quota

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
	"github.com/oh-my-cpa/oh-my-cpa/internal/warmup"
)

func TestMergeHeaderQuotaReadingPreservesRichMetadataAndMatchesCapacityKeys(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	nowMS := now.UnixMilli()
	reset5h := now.Add(3 * time.Hour).UnixMilli()
	reset7d := now.Add(5 * 24 * time.Hour).UnixMilli()

	t.Run("codex merges standard windows and preserves plan, credits, warmup and sub-limits", func(t *testing.T) {
		file := management.AuthFile{
			AuthIndex: "codex-1",
			Name:      "codex-1.json",
			Type:      "codex",
			Provider:  "codex",
		}
		old5hUsed := 20.0
		old5hRem := 80.0
		old5hPeriod := 5.0
		sparkUsed := 60.0
		sparkRem := 40.0
		prior := &NormalizedQuota{
			AuthIndex:    "codex-1",
			Provider:     "codex",
			Status:       "healthy",
			ObservedAtMS: now.Add(-10 * time.Minute).UnixMilli(),
			Plan: &QuotaPlan{
				PlanType:      "pro",
				PlanLabel:     "Pro 200",
				Tier:          "elite",
				ExpiresSource: PlanSourceLiveSubscription,
				Credits:       &QuotaCredits{Balance: "42.50"},
			},
			ResetCredits: &CodexResetCreditsInfo{AvailableCount: 2},
			WarmupEvidence: &warmup.Observation{
				Provider: "codex",
			},
			Windows: []QuotaWindow{
				{
					ID: "five_hour", Label: "5小时用量上限 (5-Hour)", Kind: "five_hour", Scope: "standard",
					UsedPercent: &old5hUsed, RemainingPercent: &old5hRem, ResetAtMS: &reset5h,
					PeriodHours: &old5hPeriod, ResetAccuracy: "exact",
				},
				{
					ID: "addl_0_p", Label: "GPT-5.3-Codex-Spark 5小时配额", Kind: "model_scoped", Scope: "model", Model: "GPT-5.3-Codex-Spark",
					UsedPercent: &sparkUsed, RemainingPercent: &sparkRem,
				},
			},
		}

		signal := &usage.QuotaSignalSnapshot{
			Provider: "codex",
			Windows: []usage.QuotaSignalWindow{
				{ID: "five_hour", UsedPercent: 34, ResetAtMS: reset5h, PeriodHours: 5, ResetAccuracy: "derived"},
				{ID: "weekly", UsedPercent: 48, ResetAtMS: reset7d, PeriodHours: 168, ResetAccuracy: "exact"},
			},
		}
		merged, ok := MergeHeaderQuotaReading(file, prior, signal, nowMS, nowMS)
		if !ok || merged == nil {
			t.Fatalf("expected merged codex reading, got ok=%v merged=%+v", ok, merged)
		}
		if merged.ObservedAtMS != nowMS || merged.Status != "healthy" {
			t.Fatalf("merged status/observed = %q / %d, want healthy / %d", merged.Status, merged.ObservedAtMS, nowMS)
		}
		if merged.Plan == nil || merged.Plan.PlanType != "pro" || merged.Plan.ExpiresSource != PlanSourceLiveSubscription {
			t.Fatalf("live plan was not preserved: %+v", merged.Plan)
		}
		if merged.ResetCredits == nil || merged.ResetCredits.AvailableCount != 2 {
			t.Fatalf("reset credits were not preserved: %+v", merged.ResetCredits)
		}
		if merged.WarmupEvidence == nil || merged.WarmupEvidence.Provider != "codex" {
			t.Fatalf("warmup evidence was not preserved: %+v", merged.WarmupEvidence)
		}
		if len(merged.Windows) != 3 {
			t.Fatalf("merged windows len = %d, want 3 (five_hour, addl_0_p, weekly): %+v", len(merged.Windows), merged.Windows)
		}
		if w := merged.Windows[0]; w.ID != "five_hour" || *w.UsedPercent != 34 || *w.RemainingPercent != 66 || w.ResetAccuracy != "derived" || !SupportsWindowCapacity("codex", w) {
			t.Fatalf("updated five_hour = %+v", w)
		}
		if merged.Windows[1].ID != "addl_0_p" || *merged.Windows[1].UsedPercent != 60 {
			t.Fatalf("model-scoped window was not preserved: %+v", merged.Windows[1])
		}
		if w := merged.Windows[2]; w.ID != "weekly" || *w.UsedPercent != 48 || *w.RemainingPercent != 52 || w.ResetAccuracy != "exact" || CapacityWindowKey("codex", w) != "codex|weekly|standard|" {
			t.Fatalf("added weekly window = %+v (key=%q)", w, CapacityWindowKey("codex", w))
		}
	})

	t.Run("claude maps weekly header to seven_day and preserves grants, extra usage and sonnet window", func(t *testing.T) {
		file := management.AuthFile{
			AuthIndex: "claude-1",
			Name:      "claude-1.json",
			Type:      "claude",
			Provider:  "claude",
		}
		old5h := 15.0
		old7d := 22.0
		sonnet := 10.0
		p5, p168 := 5.0, 168.0
		prior := &NormalizedQuota{
			AuthIndex:           "claude-1",
			Provider:            "claude",
			Status:              "healthy",
			ObservedAtMS:        now.Add(-5 * time.Minute).UnixMilli(),
			Plan:                &QuotaPlan{PlanType: "max", PlanLabel: "Claude Max", Tier: "elite", ExtraUsage: &QuotaExtraUsage{IsEnabled: true, MonthlyLimitCents: 5000}},
			ResetGrants:         []ClaudeResetGrant{{ID: "grant-1", ResetsTotal: 2, ResetsLeft: 1}},
			ResetGrantsObserved: true,
			Windows: []QuotaWindow{
				{ID: "five_hour", Scope: "standard", UsedPercent: &old5h, ResetAtMS: &reset5h, PeriodHours: &p5, ResetAccuracy: "exact"},
				{ID: "seven_day", Scope: "standard", UsedPercent: &old7d, ResetAtMS: &reset7d, PeriodHours: &p168, ResetAccuracy: "exact"},
				{ID: "seven_day_sonnet", Scope: "model", Model: "claude-3-5-sonnet", UsedPercent: &sonnet, PeriodHours: &p168, ResetAccuracy: "exact"},
			},
		}

		signal := &usage.QuotaSignalSnapshot{
			Provider: "claude",
			Windows: []usage.QuotaSignalWindow{
				{ID: "five_hour", UsedPercent: 85, ResetAtMS: reset5h, PeriodHours: 5, ResetAccuracy: "exact"},
				{ID: "weekly", UsedPercent: 40, ResetAtMS: reset7d, PeriodHours: 168, ResetAccuracy: "exact"},
			},
		}
		merged, ok := MergeHeaderQuotaReading(file, prior, signal, nowMS, nowMS)
		if !ok || merged == nil {
			t.Fatalf("expected merged claude reading")
		}
		if merged.Status != "warning" {
			t.Fatalf("status = %q, want warning (15%% remaining)", merged.Status)
		}
		if !merged.ResetGrantsObserved || len(merged.ResetGrants) != 1 || merged.Plan.ExtraUsage == nil || !merged.Plan.ExtraUsage.IsEnabled {
			t.Fatalf("claude grants/extra usage not preserved: plan=%+v grants=%+v observed=%v", merged.Plan, merged.ResetGrants, merged.ResetGrantsObserved)
		}
		if len(merged.Windows) != 3 {
			t.Fatalf("expected 3 windows without duplicating weekly/seven_day, got %+v", merged.Windows)
		}
		if merged.Windows[0].ID != "five_hour" || *merged.Windows[0].UsedPercent != 85 {
			t.Fatalf("five_hour = %+v", merged.Windows[0])
		}
		if w := merged.Windows[1]; w.ID != "seven_day" || *w.UsedPercent != 40 || *w.RemainingPercent != 60 || !SupportsWindowCapacity("claude", w) || CapacityWindowKey("claude", w) != "claude|seven_day|standard|" {
			t.Fatalf("seven_day = %+v (key=%q)", w, CapacityWindowKey("claude", w))
		}
		if merged.Windows[2].ID != "seven_day_sonnet" || *merged.Windows[2].UsedPercent != 10 {
			t.Fatalf("seven_day_sonnet = %+v", merged.Windows[2])
		}
	})

	t.Run("first observation populates CPA snapshot plan hints and rejects mismatched/plugin/disabled credentials", func(t *testing.T) {
		expirySec := now.Add(20 * 24 * time.Hour).Unix()
		codexFile := management.AuthFile{
			AuthIndex: "codex-new",
			Name:      "codex-new.json",
			Type:      "codex",
			Provider:  "codex",
			IDToken:   json.RawMessage(`{"plan_type":"plus","chatgpt_subscription_active_until":` + jsonNumber(expirySec) + `}`),
		}
		codexSig := &usage.QuotaSignalSnapshot{
			Provider: "codex",
			Windows:  []usage.QuotaSignalWindow{{ID: "five_hour", UsedPercent: 10, ResetAtMS: reset5h, PeriodHours: 5, ResetAccuracy: "exact"}},
		}
		codexMerged, ok := MergeHeaderQuotaReading(codexFile, nil, codexSig, nowMS, nowMS)
		if !ok || codexMerged.Plan == nil || codexMerged.Plan.PlanType != "plus" || codexMerged.Plan.ExpiresSource != PlanSourceCredentialSnapshot {
			t.Fatalf("codex first header plan = %+v (ok=%v)", codexMerged, ok)
		}

		claudeFile := management.AuthFile{
			AuthIndex:        "claude-new",
			Name:             "claude-new.json",
			Type:             "claude",
			Provider:         "claude",
			OrganizationType: "claude_max",
			RateLimitTier:    "default_claude_max_5x",
		}
		claudeSig := &usage.QuotaSignalSnapshot{
			Provider: "claude",
			Windows:  []usage.QuotaSignalWindow{{ID: "five_hour", UsedPercent: 100, ResetAtMS: reset5h, PeriodHours: 5, ResetAccuracy: "exact"}},
		}
		claudeMerged, ok := MergeHeaderQuotaReading(claudeFile, nil, claudeSig, nowMS, nowMS)
		if !ok || claudeMerged.Status != "exhausted" || claudeMerged.Plan == nil || claudeMerged.Plan.PlanType != "max" {
			t.Fatalf("claude first header reading = %+v (ok=%v)", claudeMerged, ok)
		}

		// Provider mismatch, disabled, and plugin credentials must all be rejected.
		if _, ok := MergeHeaderQuotaReading(claudeFile, nil, codexSig, nowMS, nowMS); ok {
			t.Fatal("expected codex signal rejected for claude file")
		}
		disabledFile := codexFile
		disabledFile.Disabled = true
		if _, ok := MergeHeaderQuotaReading(disabledFile, nil, codexSig, nowMS, nowMS); ok {
			t.Fatal("expected disabled file rejected")
		}
		pluginFile := management.AuthFile{AuthIndex: "p-1", Type: "codebuddy", Provider: "codebuddy", SupportsQuota: true, QuotaProvider: "codebuddy"}
		if _, ok := MergeHeaderQuotaReading(pluginFile, nil, codexSig, nowMS, nowMS); ok {
			t.Fatal("expected plugin file rejected")
		}
	})
}

func TestShouldPersistHeaderQuotaUpdateDeduplicationAndTriggers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	reset5h := now.Add(4 * time.Hour).UnixMilli()
	used20 := 20.0
	rem80 := 80.0
	p5 := 5.0
	prior := &NormalizedQuota{
		AuthIndex:    "codex-1",
		Provider:     "codex",
		Status:       "healthy",
		ObservedAtMS: now.UnixMilli(),
		Windows: []QuotaWindow{
			{
				ID: "five_hour", Kind: "five_hour", Scope: "standard",
				UsedPercent: &used20, RemainingPercent: &rem80, ResetAtMS: &reset5h,
				PeriodHours: &p5, ResetAccuracy: "derived",
			},
		},
	}

	// Same percentage with 3-second derived reset jitter within heartbeat -> skip write.
	sameSig := &usage.QuotaSignalSnapshot{
		Provider: "codex",
		Windows:  []usage.QuotaSignalWindow{{ID: "five_hour", UsedPercent: 20, ResetAtMS: reset5h + 3_000, PeriodHours: 5, ResetAccuracy: "derived"}},
	}
	if HeaderSignalNeedsUpdate(prior, sameSig, now.Add(30*time.Second).UnixMilli(), nil, now.Add(30*time.Second).UnixMilli(), false) {
		t.Fatal("expected unchanged header with 3s reset jitter within heartbeat to skip write")
	}

	// Out-of-order older header -> skip write even if percentage differs.
	olderSig := &usage.QuotaSignalSnapshot{
		Provider: "codex",
		Windows:  []usage.QuotaSignalWindow{{ID: "five_hour", UsedPercent: 55, ResetAtMS: reset5h, PeriodHours: 5, ResetAccuracy: "exact"}},
	}
	if HeaderSignalNeedsUpdate(prior, olderSig, now.Add(-10*time.Second).UnixMilli(), nil, now.Add(10*time.Second).UnixMilli(), false) {
		t.Fatal("expected older out-of-order header to be ignored")
	}

	// 1% tick -> persist immediately.
	tickSig := &usage.QuotaSignalSnapshot{
		Provider: "codex",
		Windows:  []usage.QuotaSignalWindow{{ID: "five_hour", UsedPercent: 21, ResetAtMS: reset5h, PeriodHours: 5, ResetAccuracy: "derived"}},
	}
	if !HeaderSignalNeedsUpdate(prior, tickSig, now.Add(5*time.Second).UnixMilli(), nil, now.Add(5*time.Second).UnixMilli(), false) {
		t.Fatal("expected 1% usage tick to persist immediately")
	}

	// Reset rollover (>60s) -> persist immediately even at same percent.
	rolloverSig := &usage.QuotaSignalSnapshot{
		Provider: "codex",
		Windows:  []usage.QuotaSignalWindow{{ID: "five_hour", UsedPercent: 20, ResetAtMS: reset5h + 5*3600*1000, PeriodHours: 5, ResetAccuracy: "exact"}},
	}
	if !HeaderSignalNeedsUpdate(prior, rolloverSig, now.Add(5*time.Second).UnixMilli(), nil, now.Add(5*time.Second).UnixMilli(), false) {
		t.Fatal("expected cycle rollover reset shift to persist immediately")
	}

	// Superseding a failed refresh attempt -> persist immediately even when unchanged,
	// but only once: once prior.ObservedAtMS > lastAttempt.AttemptedAtMS, later equivalent
	// headers must fall back to the 5-minute heartbeat.
	failedAttempt := &ReadAttempt{AttemptedAtMS: now.Add(10 * time.Second).UnixMilli(), IsFailed: true, Failure: "HTTP 429"}
	recoveredAt := now.Add(20 * time.Second).UnixMilli()
	if !HeaderSignalNeedsUpdate(prior, sameSig, recoveredAt, failedAttempt, recoveredAt, false) {
		t.Fatal("expected live header newer than failed attempt to persist immediately")
	}
	priorAfterRecovery := *prior
	priorAfterRecovery.ObservedAtMS = recoveredAt
	laterWithinHeartbeat := now.Add(40 * time.Second).UnixMilli()
	if HeaderSignalNeedsUpdate(&priorAfterRecovery, sameSig, laterWithinHeartbeat, failedAttempt, laterWithinHeartbeat, false) {
		t.Fatal("expected failed attempt already superseded by prior observation not to bypass heartbeat")
	}

	// Partial header merge preserves per-window ObservedAtMS on carried windows and
	// does not spam persists on unchanged weekly headers while a carried 5h window
	// remains past its reset.
	pastReset5h := now.Add(-2 * time.Minute).UnixMilli()
	futureReset7d := now.Add(6 * 24 * time.Hour).UnixMilli()
	used15 := 15.0
	rem85 := 85.0
	p168 := 168.0
	t0 := now.Add(-10 * time.Minute).UnixMilli()
	t2 := now.UnixMilli()
	priorPartial := &NormalizedQuota{
		AuthIndex:    "codex-partial",
		Provider:     "codex",
		Status:       "healthy",
		ObservedAtMS: t0,
		Windows: []QuotaWindow{
			{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: &used20, RemainingPercent: &rem80, ResetAtMS: &pastReset5h, PeriodHours: &p5, ResetAccuracy: "exact"},
			{ID: "weekly", Kind: "weekly", Scope: "standard", UsedPercent: &used15, RemainingPercent: &rem85, ResetAtMS: &futureReset7d, PeriodHours: &p168, ResetAccuracy: "exact"},
		},
	}
	codexFile := management.AuthFile{AuthIndex: "codex-partial", Type: "codex", Provider: "codex"}
	weeklyOnlySig := &usage.QuotaSignalSnapshot{
		Provider: "codex",
		Windows:  []usage.QuotaSignalWindow{{ID: "weekly", UsedPercent: 25, ResetAtMS: futureReset7d, PeriodHours: 168, ResetAccuracy: "exact"}},
	}
	mergedPartial, ok := MergeHeaderQuotaReading(codexFile, priorPartial, weeklyOnlySig, t2, t2)
	if !ok {
		t.Fatal("expected weekly-only partial merge to succeed")
	}
	if WindowObservedAtMS(mergedPartial.Windows[0], mergedPartial.ObservedAtMS) != t0 {
		t.Fatalf("carried five_hour observed_at_ms = %d, want %d", WindowObservedAtMS(mergedPartial.Windows[0], mergedPartial.ObservedAtMS), t0)
	}
	if WindowObservedAtMS(mergedPartial.Windows[1], mergedPartial.ObservedAtMS) != t2 {
		t.Fatalf("incoming weekly observed_at_ms = %d, want %d", WindowObservedAtMS(mergedPartial.Windows[1], mergedPartial.ObservedAtMS), t2)
	}
	sameWeeklyLater := now.Add(30 * time.Second).UnixMilli()
	if HeaderSignalNeedsUpdate(mergedPartial, weeklyOnlySig, sameWeeklyLater, nil, sameWeeklyLater, false) {
		t.Fatal("unchanged weekly header should not persist repeatedly just because carried five_hour is outlived")
	}
	// ReadingOutlivedReset must still flag the carried pre-reset 5h window even
	// after the weekly-only header moved snapshot ObservedAtMS past 5h's reset.
	if !ReadingOutlivedReset(mergedPartial, t2) {
		t.Fatal("expected ReadingOutlivedReset to detect expired carried five_hour window")
	}

	// Per-window heartbeat: if weekly updates keep advancing prior.ObservedAtMS,
	// an unchanged 5h header >= 5m after 5h's own observation still triggers a write.
	weeklyRecentAt := now.Add(6 * time.Minute).UnixMilli()
	mergedRecentWeekly, ok := MergeHeaderQuotaReading(codexFile, mergedPartial, &usage.QuotaSignalSnapshot{
		Provider: "codex",
		Windows:  []usage.QuotaSignalWindow{{ID: "weekly", UsedPercent: 26, ResetAtMS: futureReset7d, PeriodHours: 168, ResetAccuracy: "exact"}},
	}, weeklyRecentAt, weeklyRecentAt)
	if !ok {
		t.Fatal("expected weekly update merge to succeed")
	}
	fiveHourHeartbeatAt := weeklyRecentAt + 2_000
	fiveHourUnchangedSig := &usage.QuotaSignalSnapshot{
		Provider: "codex",
		Windows:  []usage.QuotaSignalWindow{{ID: "five_hour", UsedPercent: 20, ResetAtMS: pastReset5h, PeriodHours: 5, ResetAccuracy: "exact"}},
	}
	if !HeaderSignalNeedsUpdate(mergedRecentWeekly, fiveHourUnchangedSig, fiveHourHeartbeatAt, nil, fiveHourHeartbeatAt, false) {
		t.Fatal("expected unchanged 5h header >=5m after its own observation to trigger per-window heartbeat")
	}

	// Preserve exact header duration (e.g. 744h for a 31-day monthly window).
	monthReset := now.Add(31 * 24 * time.Hour).UnixMilli()
	monthMerged, ok := MergeHeaderQuotaReading(codexFile, nil, &usage.QuotaSignalSnapshot{
		Provider: "codex",
		Windows:  []usage.QuotaSignalWindow{{ID: "monthly", UsedPercent: 12, ResetAtMS: monthReset, PeriodHours: 744, ResetAccuracy: "exact"}},
	}, t2, t2)
	if !ok || len(monthMerged.Windows) != 1 || monthMerged.Windows[0].PeriodHours == nil || *monthMerged.Windows[0].PeriodHours != 744 {
		t.Fatalf("expected 744h period preserved on monthly header window, got %+v", monthMerged)
	}

	// Heartbeat elapsed (>= 5m) -> persist to refresh observed_at_ms.
	afterHeartbeat := now.Add(HeaderQuotaHeartbeatInterval).UnixMilli()
	if !HeaderSignalNeedsUpdate(prior, sameSig, afterHeartbeat, nil, afterHeartbeat, false) {
		t.Fatal("expected unchanged header after heartbeat interval to persist")
	}
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
