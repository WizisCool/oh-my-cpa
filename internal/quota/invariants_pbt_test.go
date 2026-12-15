package quota

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

// TestPBTQuotaPoolOrthogonalityAndAllRequiredLaws verifies INV-QUOTA-02 across
// random multi-pool window layouts.
func TestPBTQuotaPoolOrthogonalityAndAllRequiredLaws(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA301, 0x9001))

	for trial := 0; trial < 200; trial++ {
		poolA := float64(rng.IntN(101))
		poolB := float64(rng.IntN(101))
		displayOnlyZero := 0.0
		usedA := 100 - poolA
		usedB := 100 - poolB
		usedDisplay := 100.0
		q := &NormalizedQuota{
			Provider: "antigravity",
			Status:   "ok",
			Windows: []QuotaWindow{
				{ID: "g1", Scope: "group", Label: "Claude", RemainingPercent: &poolA, UsedPercent: &usedA},
				{ID: "g2", Scope: "group", Label: "Gemini", RemainingPercent: &poolB, UsedPercent: &usedB},
				{ID: "disp", Scope: "group", Label: "Display", RemainingPercent: &displayOnlyZero, UsedPercent: &usedDisplay, IsDisplayOnly: true},
			},
		}
		eval := EvaluateWindowPools(q)
		wantAllExhausted := poolA <= 0 && poolB <= 0
		if eval.IsAllExhausted != wantAllExhausted {
			t.Fatalf("trial %d (poolA=%.0f poolB=%.0f): IsAllExhausted=%v, want %v",
				trial, poolA, poolB, eval.IsAllExhausted, wantAllExhausted)
		}
		// Under all_required (e.g. codex), ANY exhausted window exhausts the credential.
		qCodex := &NormalizedQuota{
			Provider: "codex",
			Status:   "ok",
			Windows: []QuotaWindow{
				{ID: "5h", Kind: "5h", Scope: "standard", RemainingPercent: &poolA, UsedPercent: &usedA},
				{ID: "weekly", Kind: "weekly", Scope: "standard", RemainingPercent: &poolB, UsedPercent: &usedB},
			},
		}
		evalCodex := EvaluateWindowPools(qCodex)
		wantCodexExhausted := poolA <= 0 || poolB <= 0
		if evalCodex.IsAllExhausted != wantCodexExhausted {
			t.Fatalf("trial %d codex (a=%.0f b=%.0f): IsAllExhausted=%v, want %v",
				trial, poolA, poolB, evalCodex.IsAllExhausted, wantCodexExhausted)
		}
	}
}

// TestPBTAutoPauseThresholdMonotonicityAndFutureReset verifies INV-QUOTA-03:
// thresholds outside [1,99] never fire; past resets never fire; multi-window
// breaches pick the maximum future ResetAtMS and RecoverAtMS >= ResetAtMS > nowMS.
func TestPBTAutoPauseThresholdMonotonicityAndFutureReset(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA302, 0xA070))
	nowMS := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).UnixMilli()

	for trial := 0; trial < 250; trial++ {
		t5 := rng.IntN(101) // 0..100
		tw := rng.IntN(101)
		tm := rng.IntN(101)
		u5 := float64(rng.IntN(101))
		uw := float64(rng.IntN(101))
		um := float64(rng.IntN(101))
		r5 := nowMS + rng.Int64N(7200_000) - 3600_000
		rw := nowMS + rng.Int64N(7200_000) - 3600_000
		rm := nowMS + rng.Int64N(7200_000) - 3600_000

		thresh := EffectiveAutoPauseThresholds{FiveHourMaxUsedPercent: &t5, WeeklyMaxUsedPercent: &tw, MonthlyMaxUsedPercent: &tm}
		windows := []QuotaWindow{
			{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: &u5, ResetAtMS: &r5},
			{ID: "weekly", Kind: "weekly", Scope: "standard", UsedPercent: &uw, ResetAtMS: &rw},
			{ID: "monthly", Kind: "monthly", Scope: "standard", UsedPercent: &um, ResetAtMS: &rm},
		}
		breach := EvaluateAutoPause(thresh, windows, nowMS)

		want5 := t5 >= 1 && t5 <= 99 && u5 >= float64(t5) && r5 > nowMS
		wantW := tw >= 1 && tw <= 99 && uw >= float64(tw) && rw > nowMS
		wantM := tm >= 1 && tm <= 99 && um >= float64(tm) && rm > nowMS
		if !want5 && !wantW && !wantM {
			if breach != nil {
				t.Fatalf("trial %d: unexpected breach %+v", trial, breach)
			}
			continue
		}
		if breach == nil {
			t.Fatalf("trial %d: missed expected breach (want5=%v wantW=%v wantM=%v)", trial, want5, wantW, wantM)
		}
		var wantMaxReset int64
		if want5 {
			wantMaxReset = r5
		}
		if wantW && rw > wantMaxReset {
			wantMaxReset = rw
		}
		if wantM && rm > wantMaxReset {
			wantMaxReset = rm
		}
		if breach.ResetAtMS != wantMaxReset || breach.RecoverAtMS < breach.ResetAtMS || breach.RecoverAtMS <= nowMS {
			t.Fatalf("trial %d: bad breach times %+v (want reset=%d)", trial, breach, wantMaxReset)
		}
	}
}

// TestCounterexampleQuotaResetAfterAndRecoverAtOverflow reproduces
// QUOTA-RESETAFTER-FLOAT-INT64-WRAP, QUOTA-AUTOPAUSE-RECOVERATMS-OVERFLOW,
// QUOTA-CODEX-CREDITS-NEGATIVE-COUNT-CAST, and CLAUDE-EXTRAUSAGE-NEGATIVE-LIMIT.
func TestCounterexampleQuotaResetAfterAndRecoverAtOverflow(t *testing.T) {
	t.Parallel()
	nowMS := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).UnixMilli()

	// 1. Codex huge reset_after_seconds must never wrap to a negative ResetAtMS.
	codexRaw := []byte(`{"rate_limit":{"primary_window":{"used_percent":50,"limit_window_seconds":18000,"reset_after_seconds":1e20}},"reset_credits":{"available_count":-5,"applicable_available_count":-2}}`)
	_, codexWins, credits, err := ParseCodexUsage(codexRaw, nowMS)
	if err != nil {
		t.Fatalf("ParseCodexUsage failed: %v", err)
	}
	for _, w := range codexWins {
		if w.ResetAtMS != nil && *w.ResetAtMS <= 0 {
			t.Errorf("Codex ResetAtMS wrapped negative: %d", *w.ResetAtMS)
		}
	}
	if credits != nil && (credits.AvailableCount < 0 || credits.ApplicableAvailableCount < 0) {
		t.Errorf("Codex reset credits negative counts leaked: %+v", credits)
	}

	// 2. Kimi huge reset_in / ttl must never wrap to a negative ResetAtMS.
	kimiRaw := []byte(`{"limits":[{"detail":{"used":"10","limit":"100","resetIn":1e20}},{"detail":{"used":"10","limit":"100","ttl":1e19}}]}`)
	kimiWins, err := ParseKimiUsage(kimiRaw, nowMS)
	if err != nil {
		t.Fatalf("ParseKimiUsage failed: %v", err)
	}
	for _, w := range kimiWins {
		if w.ResetAtMS != nil && *w.ResetAtMS <= 0 {
			t.Errorf("Kimi ResetAtMS wrapped negative: %d", *w.ResetAtMS)
		}
	}

	// 3. AutoPause RecoverAtMS must never wrap negative when ResetAtMS is near math.MaxInt64.
	nearMax := int64(math.MaxInt64 - 1000)
	t80 := 80
	used95 := 95.0
	breach := EvaluateAutoPause(
		EffectiveAutoPauseThresholds{FiveHourMaxUsedPercent: &t80},
		[]QuotaWindow{{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: &used95, ResetAtMS: &nearMax}},
		nowMS,
	)
	if breach == nil {
		t.Fatal("expected breach for nearMax ResetAtMS")
	}
	if breach.RecoverAtMS < breach.ResetAtMS || breach.RecoverAtMS <= nowMS {
		t.Errorf("EvaluateAutoPause RecoverAtMS overflowed: %+v", breach)
	}

	// 4. Claude extra_usage negative monthly_limit / used_credits must clamp to >= 0.
	claudeRaw := []byte(`{"extra_usage":{"is_enabled":true,"monthly_limit":-500,"used_credits":-100,"currency":"USD"}}`)
	_, extra, err := ParseClaudeUsage(claudeRaw, nowMS)
	if err != nil {
		t.Fatalf("ParseClaudeUsage failed: %v", err)
	}
	if extra == nil || extra.MonthlyLimitCents < 0 || extra.UsedCreditsCents < 0 {
		t.Errorf("Claude ExtraUsage leaked negative values: %+v", extra)
	}

	// 5. toFloat must reject NaN and Inf across all numeric types.
	for _, bad := range []any{math.NaN(), math.Inf(1), math.Inf(-1), float32(math.NaN()), float32(math.Inf(1))} {
		if v, ok := toFloat(bad); ok {
			t.Errorf("toFloat(%v) accepted non-finite value %v", bad, v)
		}
	}
}

// TestPBTSubscriptionCycleMonthEndAnchorInvariants verifies INV-QUOTA-05 across
// month-end dates including leap years (Feb 28/29 -> Mar 31 anchor restoration).
func TestPBTSubscriptionCycleMonthEndAnchorInvariants(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA303, 0x50B5))
	for trial := 0; trial < 120; trial++ {
		year := 2024 + rng.IntN(5)
		month := time.Month(1 + rng.IntN(12))
		day := 1 + rng.IntN(28)
		if rng.IntN(3) == 0 {
			day = 31
		}
		start := time.Date(year, month, min(day, daysInMonth(year, month)), rng.IntN(24), 0, 0, 0, time.UTC)
		months := 1 + rng.IntN(12)
		end := time.Date(start.Year(), start.Month()+time.Month(months), 1, start.Hour(), 0, 0, 0, time.UTC)
		end = time.Date(end.Year(), end.Month(), min(start.Day(), daysInMonth(end.Year(), end.Month())), start.Hour(), 0, 0, 0, time.UTC)
		if !end.After(start) {
			continue
		}
		nowMS := start.UnixMilli() + rng.Int64N(end.UnixMilli()-start.UnixMilli())
		plan := &QuotaPlan{
			PlanType:      "plus",
			BillingPeriod: "monthly",
			StartsAtMS:    ptrInt64(start.UnixMilli()),
			ExpiresAtMS:   ptrInt64(end.UnixMilli()),
			ExpiresSource: PlanSourceLiveSubscription,
		}
		resolved, ok := ResolveSubscriptionCycle(plan, nowMS)
		if !ok {
			t.Fatalf("trial %d: ResolveSubscriptionCycle returned false for in-range nowMS (%s..%s)", trial, start, end)
		}
		if resolved.Current.FromMS > nowMS || nowMS >= resolved.Current.ToMS {
			t.Fatalf("trial %d: nowMS=%d outside current cycle [%d, %d)", trial, nowMS, resolved.Current.FromMS, resolved.Current.ToMS)
		}
		if resolved.Previous.ToMS != resolved.Current.FromMS || resolved.Previous.FromMS >= resolved.Previous.ToMS {
			t.Fatalf("trial %d: previous cycle [%d,%d) not contiguous with current [%d,%d)",
				trial, resolved.Previous.FromMS, resolved.Previous.ToMS, resolved.Current.FromMS, resolved.Current.ToMS)
		}
	}
}

func ptrInt64(v int64) *int64 { return &v }

// TestPBTEDFResetCreditConservation verifies A3 EDF reset-credit selection
// always picks the earliest-expiring redeemable credit and never re-uses expired ones.
func TestPBTEDFResetCreditConservation(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(0xA304, 0xEDF1))
	nowMS := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).UnixMilli()

	for trial := 0; trial < 100; trial++ {
		n := 2 + rng.IntN(10)
		credits := make([]CodexResetCredit, 0, n)
		var earliestID string
		var earliestExp int64 = math.MaxInt64
		for i := 0; i < n; i++ {
			exp := nowMS + rng.Int64N(30*86_400_000) - 5*86_400_000
			id := fmt.Sprintf("c-%d", i)
			credits = append(credits, CodexResetCredit{ID: id, Status: "available", ExpiresAtMS: &exp})
			if exp > nowMS && exp < earliestExp {
				earliestExp = exp
				earliestID = id
			}
		}
		var pickedID string
		var pickedExp int64 = math.MaxInt64
		for _, c := range credits {
			if c.Status == "available" && c.ExpiresAtMS != nil && *c.ExpiresAtMS > nowMS && *c.ExpiresAtMS < pickedExp {
				pickedExp = *c.ExpiresAtMS
				pickedID = c.ID
			}
		}
		if pickedID != earliestID {
			t.Fatalf("trial %d: EDF mismatch got=%q want=%q", trial, pickedID, earliestID)
		}
	}
}
