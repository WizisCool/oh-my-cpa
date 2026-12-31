package quota

import (
	"slices"
	"testing"
)

func TestBuildCycleLedgerCompletedExactAttributionAndWaste(t *testing.T) {
	t.Parallel()
	const usd = int64(1_000_000_000)
	// Cycle [5h, 10h) ends at 10h. Observed at 6h (15%), 8h (40%), confirmed idle at 9.9h.
	c := CycleCalibration{
		WindowKey:        "codex|five_hour|standard|",
		CycleResetAtMS:   10 * hourMS,
		PeriodHours:      5,
		PlanType:         "pro",
		PlanTier:         "elite",
		LastObservedAtMS: 10*hourMS - 5*60*1000,
		Points: []CalibrationPoint{
			point(6, 15, 10, 150_000, 15*usd/10), // 0->15%: $1.50 ($0.10/1%)
			point(8, 40, 30, 400_000, 4*usd),     // 15->40%: $2.50 ($0.10/1%)
		},
	}

	got := BuildCycleLedger(c, nil, 11*hourMS, nil)
	if got.IsCurrent {
		t.Fatalf("expected archived cycle, got IsCurrent=true")
	}
	if got.UsedPercent != 40 || got.UnusedPercent != 60 {
		t.Fatalf("used/unused = %.1f/%.1f, want 40/60", got.UsedPercent, got.UnusedPercent)
	}
	if got.PerPercent == nil || got.PerPercent.CostNanos == nil || *got.PerPercent.CostNanos != float64(usd/10) {
		t.Fatalf("per_percent = %+v, want $0.10/1%%", got.PerPercent)
	}
	if got.FullValue == nil || got.FullValue.CostNanos == nil || *got.FullValue.CostNanos != 10*usd || got.FullValue.Tokens != 1_000_000 {
		t.Fatalf("full_value = %+v, want $10 / 1M tokens", got.FullValue)
	}
	if got.Wasted == nil || got.Wasted.CostNanos == nil || *got.Wasted.CostNanos != 6*usd || got.Wasted.Tokens != 600_000 {
		t.Fatalf("wasted = %+v, want $6 / 600k tokens", got.Wasted)
	}
	if got.Usage.CostNanos+*got.Wasted.CostNanos != *got.FullValue.CostNanos {
		t.Fatalf("used (%d) + wasted (%d) != full (%d)", got.Usage.CostNanos, *got.Wasted.CostNanos, *got.FullValue.CostNanos)
	}
	if got.Confidence != CycleConfidenceHigh || len(got.UncertaintyReasons) != 0 {
		t.Fatalf("confidence = %q reasons=%v, want high with no uncertainty", got.Confidence, got.UncertaintyReasons)
	}
	if len(got.Intervals) != 2 || got.Intervals[0].DeltaPercent != 15 || got.Intervals[1].DeltaPercent != 25 || !got.Intervals[1].IsCoarseJump {
		t.Fatalf("intervals = %+v, want 15%% and 25%% coarse jump", got.Intervals)
	}
}

func TestBuildCycleLedgerPercentageJumpAttribution(t *testing.T) {
	t.Parallel()
	const usd = int64(1_000_000_000)

	t.Run("pure_external_jump_is_unavailable", func(t *testing.T) {
		c := CycleCalibration{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			LastObservedAtMS: 10*hourMS - 60_000,
			Points: []CalibrationPoint{
				point(7, 35, 0, 0, 0),
			},
		}
		got := BuildCycleLedger(c, nil, 11*hourMS, nil)
		if got.FullValue != nil || got.PerPercent != nil || got.Wasted != nil {
			t.Fatalf("pure external jump must not fabricate valuation: full=%+v per=%+v wasted=%+v", got.FullValue, got.PerPercent, got.Wasted)
		}
		if got.Confidence != CycleConfidenceUnavailable || got.UnattributedPercent != 35 {
			t.Fatalf("confidence=%q unattributed=%.1f, want unavailable / 35%%", got.Confidence, got.UnattributedPercent)
		}
		if !slices.Contains(got.UncertaintyReasons, CycleUncertaintyUnattributedJump) || !slices.Contains(got.UncertaintyReasons, CycleUncertaintyNoTraffic) {
			t.Fatalf("reasons = %v, want unattributed_jump and no_traffic", got.UncertaintyReasons)
		}
	})

	t.Run("mixed_external_jump_excluded_from_per_percent_rate", func(t *testing.T) {
		// 0->20% external (0 requests), then 20->50% local (30 requests, $3.00 -> $0.10/1%).
		c := CycleCalibration{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			LastObservedAtMS: 10*hourMS - 60_000,
			Points: []CalibrationPoint{
				point(6, 20, 0, 0, 0),
				point(8, 50, 30, 300_000, 3*usd),
			},
		}
		got := BuildCycleLedger(c, nil, 11*hourMS, nil)
		if got.PerPercent == nil || got.PerPercent.CostNanos == nil || *got.PerPercent.CostNanos != float64(usd/10) {
			t.Fatalf("per_percent = %+v, want $0.10/1%% from local 30%% interval only", got.PerPercent)
		}
		if got.FullValue == nil || got.FullValue.CostNanos == nil || *got.FullValue.CostNanos != 10*usd {
			t.Fatalf("full_value = %+v, want $10", got.FullValue)
		}
		if got.Wasted == nil || got.Wasted.CostNanos == nil || *got.Wasted.CostNanos != 5*usd {
			t.Fatalf("wasted = %+v, want $5 for remaining 50%%", got.Wasted)
		}
		if got.UnattributedPercent != 20 || !slices.Contains(got.UncertaintyReasons, CycleUncertaintyUnattributedJump) {
			t.Fatalf("unattributed=%.1f reasons=%v, want 20%% + unattributed_jump", got.UnattributedPercent, got.UncertaintyReasons)
		}
		if got.Confidence != CycleConfidenceMedium {
			t.Fatalf("confidence = %q, want medium (unattributed 20%% < attributable 30%%)", got.Confidence)
		}
		if len(got.Intervals) != 2 || !got.Intervals[0].IsUnattributed || got.Intervals[1].IsUnattributed {
			t.Fatalf("intervals = %+v, want first unattributed and second attributed", got.Intervals)
		}
	})
}

func TestBuildCycleLedgerBoundariesResetsAndOverflowFreeze(t *testing.T) {
	t.Parallel()
	const usd = int64(1_000_000_000)

	t.Run("mid_cycle_reset_splits_segments_without_negative_deltas", func(t *testing.T) {
		c := CycleCalibration{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			LastObservedAtMS: 10*hourMS - 60_000,
			Points: []CalibrationPoint{
				point(6, 50, 20, 500_000, 5*usd),
				point(7, 0, 20, 500_000, 5*usd), // reset credit redeemed
				point(9, 25, 30, 750_000, 75*usd/10),
			},
		}
		got := BuildCycleLedger(c, nil, 11*hourMS, nil)
		if got.UsedPercent != 25 || got.UnusedPercent != 75 {
			t.Fatalf("post-reset used/unused = %.1f/%.1f, want 25/75", got.UsedPercent, got.UnusedPercent)
		}
		if got.Usage.CostNanos != 75*usd/10 || got.Usage.Requests != 30 || got.Usage.Tokens != 750_000 {
			t.Fatalf("whole-cycle usage across reset = %+v, want $7.50 / 30 req / 750k tokens", got.Usage)
		}
		sum := SummarizeCycleHistory([]CycleLedgerEntry{got})
		if sum.TotalUsedCostNanos == nil || *sum.TotalUsedCostNanos != 75*usd/10 {
			t.Fatalf("summary total used cost across reset = %+v, want $7.50", sum)
		}
		if got.FullValue == nil || got.FullValue.CostNanos == nil || *got.FullValue.CostNanos != 10*usd {
			t.Fatalf("full_value = %+v, want $10 (consistent $0.10/1%% across both segments)", got.FullValue)
		}
		if !slices.Contains(got.UncertaintyReasons, CycleUncertaintyMidCycleReset) {
			t.Fatalf("reasons = %v, want mid_cycle_reset", got.UncertaintyReasons)
		}
		for _, iv := range got.Intervals {
			if iv.DeltaPercent < 0 || iv.Requests < 0 || iv.CostNanos < 0 {
				t.Fatalf("negative interval delta after mid-cycle reset: %+v", iv)
			}
		}

		// Pre-reset 100% exhaustion still excludes pre-reset overflow traffic while keeping both segments' quota usage.
		cOverflowReset := CycleCalibration{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			LastObservedAtMS: 10*hourMS - 60_000,
			Points: []CalibrationPoint{
				point(6, 100, 40, 1_000_000, 10*usd),
				point(6.5, 100, 50, 1_200_000, 12*usd), // pre-reset overflow excluded
				point(7, 0, 50, 1_200_000, 12*usd),     // mid-cycle reset
				point(9, 25, 60, 1_450_000, 145*usd/10),
			},
		}
		gotOR := BuildCycleLedger(cOverflowReset, nil, 11*hourMS, nil)
		if gotOR.UsedPercent != 25 || gotOR.Usage.CostNanos != 125*usd/10 || gotOR.Usage.Requests != 50 {
			t.Fatalf("overflow+reset usage = used:%.2f%% cost:%d reqs:%d, want 25%% / $12.50 / 50", gotOR.UsedPercent, gotOR.Usage.CostNanos, gotOR.Usage.Requests)
		}
	})

	t.Run("post_exhaustion_overflow_ignored_and_zero_waste", func(t *testing.T) {
		c := CycleCalibration{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			LastObservedAtMS: 7 * hourMS, // stopped early, but already hit 100% -> NOT incomplete!
			Points: []CalibrationPoint{
				point(7, 100, 50, 1_000_000, 10*usd),
				point(9, 100, 80, 1_800_000, 20*usd), // paid extra usage overflow
			},
		}
		got := BuildCycleLedger(c, nil, 11*hourMS, nil)
		if got.UsedPercent != 100 || got.UnusedPercent != 0 {
			t.Fatalf("used/unused = %.1f/%.1f, want 100/0", got.UsedPercent, got.UnusedPercent)
		}
		if got.FullValue == nil || got.FullValue.CostNanos == nil || *got.FullValue.CostNanos != 10*usd {
			t.Fatalf("full_value = %+v, want $10 frozen at first 100%%", got.FullValue)
		}
		if got.Wasted == nil || got.Wasted.CostNanos == nil || *got.Wasted.CostNanos != 0 {
			t.Fatalf("wasted = %+v, want $0 when exhausted", got.Wasted)
		}
		if slices.Contains(got.UncertaintyReasons, CycleUncertaintyIncompleteObservation) {
			t.Fatalf("100%% exhausted cycle must not be flagged incomplete_observation: %v", got.UncertaintyReasons)
		}
	})
}

func TestBuildCycleLedgerInsufficientSamplesPricingAndIncompleteObservation(t *testing.T) {
	t.Parallel()
	const usd = int64(1_000_000_000)

	t.Run("low_sample_and_incomplete_observation_mark_low_confidence", func(t *testing.T) {
		c := CycleCalibration{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			LastObservedAtMS: 6 * hourMS, // 4h gap before 10h reset
			Points: []CalibrationPoint{
				point(6, 2, 2, 20_000, 2*usd/10),
			},
		}
		got := BuildCycleLedger(c, nil, 11*hourMS, nil)
		if got.Confidence != CycleConfidenceLow {
			t.Fatalf("confidence = %q, want low", got.Confidence)
		}
		if !slices.Contains(got.UncertaintyReasons, CycleUncertaintyLowSample) ||
			!slices.Contains(got.UncertaintyReasons, CycleUncertaintyIncompleteObservation) {
			t.Fatalf("reasons = %v, want low_sample + incomplete_observation", got.UncertaintyReasons)
		}
	})

	t.Run("unpriced_and_partial_pricing_honest_flags", func(t *testing.T) {
		unpricedPt := CalibrationPoint{ObservedAtMS: 9 * hourMS, UsedPercent: 20, Requests: 10, PricedRequests: 0, Tokens: 200_000}
		cUnpriced := CycleCalibration{CycleResetAtMS: 10 * hourMS, PeriodHours: 5, LastObservedAtMS: 10*hourMS - 60_000, Points: []CalibrationPoint{unpricedPt}}
		gotU := BuildCycleLedger(cUnpriced, nil, 11*hourMS, nil)
		if gotU.FullValue == nil || gotU.FullValue.CostNanos != nil || gotU.FullValue.Tokens != 1_000_000 {
			t.Fatalf("unpriced full_value = %+v, want nil cost and 1M tokens", gotU.FullValue)
		}
		if !slices.Contains(gotU.UncertaintyReasons, CycleUncertaintyUnpriced) {
			t.Fatalf("reasons = %v, want unpriced", gotU.UncertaintyReasons)
		}

		partialPt := CalibrationPoint{ObservedAtMS: 9 * hourMS, UsedPercent: 20, Requests: 10, PricedRequests: 7, Tokens: 200_000, CostNanos: 2 * usd}
		cPartial := CycleCalibration{CycleResetAtMS: 10 * hourMS, PeriodHours: 5, LastObservedAtMS: 10*hourMS - 60_000, Points: []CalibrationPoint{partialPt}}
		gotP := BuildCycleLedger(cPartial, nil, 11*hourMS, nil)
		if gotP.FullValue == nil || !gotP.FullValue.IsPartialCost || gotP.Wasted == nil || !gotP.Wasted.IsPartialCost {
			t.Fatalf("partial pricing flags missing: full=%+v wasted=%+v", gotP.FullValue, gotP.Wasted)
		}
		if !slices.Contains(gotP.UncertaintyReasons, CycleUncertaintyPartialPricing) {
			t.Fatalf("reasons = %v, want partial_pricing", gotP.UncertaintyReasons)
		}
	})
}

func TestBuildWindowCycleHistoryPriorBasisPlanSwitchAndOwnerIsolation(t *testing.T) {
	t.Parallel()
	const usd = int64(1_000_000_000)

	// Newest-first stored cycles:
	// 1. Cycle 3 [15h, 20h): untouched 0% completed cycle (same plan pro/elite -> inherits $10 full value -> $10 wasted!)
	// 2. Cycle 2 [10h, 15h): calibrated 50% used ($5 used, $10 full, $5 wasted)
	// 3. Cycle 1 [5h, 10h): different owner fingerprint -> must be filtered out!
	cycles := []CycleCalibration{
		{
			CycleResetAtMS:   20 * hourMS,
			PeriodHours:      5,
			PlanType:         "pro",
			PlanTier:         "elite",
			OwnerFingerprint: "owner-a",
			LastObservedAtMS: 20*hourMS - 60_000,
			Points:           []CalibrationPoint{point(16, 0, 0, 0, 0)},
		},
		{
			CycleResetAtMS:   15 * hourMS,
			PeriodHours:      5,
			PlanType:         "pro",
			PlanTier:         "elite",
			OwnerFingerprint: "owner-a",
			LastObservedAtMS: 15*hourMS - 60_000,
			Points:           []CalibrationPoint{point(13, 50, 20, 500_000, 5*usd)},
		},
		{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			PlanType:         "pro",
			PlanTier:         "elite",
			OwnerFingerprint: "owner-other",
			LastObservedAtMS: 10*hourMS - 60_000,
			Points:           []CalibrationPoint{point(8, 80, 40, 800_000, 80*usd)},
		},
	}

	entries, summary := BuildWindowCycleHistory(cycles, nil, 21*hourMS, "owner-a")
	if len(entries) != 2 {
		t.Fatalf("entries len = %d, want 2 (owner-other excluded)", len(entries))
	}
	untouched := entries[0]
	if untouched.UsedPercent != 0 || untouched.FullValue == nil || untouched.FullValue.Basis != CapacityBasisPreviousWindow ||
		untouched.Wasted == nil || untouched.Wasted.CostNanos == nil || *untouched.Wasted.CostNanos != 10*usd {
		t.Fatalf("untouched cycle = %+v, want $10 wasted from prior cycle basis", untouched)
	}
	if !slices.Contains(untouched.UncertaintyReasons, CycleUncertaintyPriorCycleBasis) {
		t.Fatalf("untouched reasons = %v, want prior_cycle_basis", untouched.UncertaintyReasons)
	}
	if summary.CompletedCycles != 2 || summary.TotalWastedCostNanos == nil || *summary.TotalWastedCostNanos != 15*usd {
		t.Fatalf("summary = %+v, want 2 cycles and $15 total wasted", summary)
	}
}

func TestBuildCycleLedgerEvidenceMetadataAndSummaryPricing(t *testing.T) {
	t.Parallel()
	const usd = int64(1_000_000_000)

	t.Run("active_cycle_records_observation_bounds_sample_count_and_no_wasted_totals", func(t *testing.T) {
		c := CycleCalibration{
			CycleResetAtMS: 15 * hourMS,
			PeriodHours:    5,
			Points: []CalibrationPoint{
				point(11, 20, 10, 200_000, 2*usd),
				point(12, 50, 25, 500_000, 5*usd),
			},
		}
		live := &CycleLiveState{
			FromMS: 10 * hourMS, ResetAtMS: 15 * hourMS, PeriodHours: 5,
			UsedPercent: 50, ObservedAtMS: 12 * hourMS,
			Usage: &WindowUsage{FromMS: 10 * hourMS, ToMS: 12 * hourMS, Requests: 25, PricedRequests: 25, Tokens: 500_000, CostNanos: 5 * usd},
		}
		got := BuildCycleLedger(c, live, 13*hourMS, nil)
		if !got.IsCurrent {
			t.Fatalf("expected IsCurrent=true")
		}
		if got.Wasted != nil {
			t.Fatalf("active cycle must leave Wasted=nil, got %+v", got.Wasted)
		}
		if got.FirstObservedAtMS != 11*hourMS || got.LastObservedAtMS != 12*hourMS || got.SampleCount != 2 {
			t.Fatalf("evidence bounds = first:%d last:%d samples:%d, want %d/%d/2", got.FirstObservedAtMS, got.LastObservedAtMS, got.SampleCount, 11*hourMS, 12*hourMS)
		}
		if got.AttributedPercent != 50 {
			t.Fatalf("attributed_percent = %v, want 50", got.AttributedPercent)
		}
		if len(got.Intervals) != 2 || !got.Intervals[0].IsFromCycleStart || got.Intervals[1].IsFromCycleStart {
			t.Fatalf("intervals = %+v, want first interval marked IsFromCycleStart=true and second false", got.Intervals)
		}
	})

	t.Run("usage_unavailable_distinguished_from_zero_traffic", func(t *testing.T) {
		live := &CycleLiveState{
			FromMS: 10 * hourMS, ResetAtMS: 15 * hourMS, PeriodHours: 5,
			UsedPercent: 30, ObservedAtMS: 11 * hourMS, UsageUnavailable: true,
		}
		got := BuildCycleLedger(CycleCalibration{CycleResetAtMS: 15 * hourMS, PeriodHours: 5}, live, 12*hourMS, nil)
		if !slices.Contains(got.UncertaintyReasons, CycleUncertaintyUsageUnavailable) {
			t.Fatalf("reasons = %v, want usage_unavailable", got.UncertaintyReasons)
		}
		if slices.Contains(got.UncertaintyReasons, CycleUncertaintyNoTraffic) {
			t.Fatalf("reasons = %v, must not falsely emit no_traffic when usage is unavailable", got.UncertaintyReasons)
		}
	})

	t.Run("summary_marks_partial_cost_when_combining_priced_and_fully_unpriced_cycles", func(t *testing.T) {
		priced := CycleLedgerEntry{
			IsCurrent: false, UsedPercent: 50, UnusedPercent: 50,
			Usage: WindowUsage{Requests: 10, PricedRequests: 10, Tokens: 100_000, CostNanos: 5 * usd},
		}
		unpriced := CycleLedgerEntry{
			IsCurrent: false, UsedPercent: 50, UnusedPercent: 50,
			Usage: WindowUsage{Requests: 10, PricedRequests: 0, Tokens: 100_000, CostNanos: 0},
		}
		summary := SummarizeCycleHistory([]CycleLedgerEntry{priced, unpriced})
		if !summary.HasPartialCost {
			t.Fatalf("expected HasPartialCost=true when combining a priced cycle with a fully unpriced cycle: %+v", summary)
		}
	})

	t.Run("preserves_hundredth_percent_interval_precision", func(t *testing.T) {
		c := CycleCalibration{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			LastObservedAtMS: 10*hourMS - 60_000,
			Points: []CalibrationPoint{
				point(7, 0.01, 1, 1_000, usd/100),
			},
		}
		got := BuildCycleLedger(c, nil, 11*hourMS, nil)
		if len(got.Intervals) != 1 || got.Intervals[0].DeltaPercent != 0.01 || got.Intervals[0].ToPercent != 0.01 {
			t.Fatalf("fractional interval lost precision: %+v", got.Intervals)
		}
		if got.UsedPercent != 0.01 || got.AttributedPercent != 0.01 {
			t.Fatalf("fractional cycle percentages = used:%.4f attr:%.4f, want 0.01", got.UsedPercent, got.AttributedPercent)
		}
	})

	t.Run("retains_terminal_flat_usage_without_shifting_intervals_or_exhaustion_cutoff", func(t *testing.T) {
		term := point(9.9, 20, 12, 240_000, 24*usd/10)
		c := CycleCalibration{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			LastObservedAtMS: term.ObservedAtMS,
			TerminalPoint:    &term,
			Points: []CalibrationPoint{
				point(6, 20, 10, 200_000, 2*usd),
			},
		}
		got := BuildCycleLedger(c, nil, 11*hourMS, nil)
		if got.Usage.CostNanos != 24*usd/10 || got.Usage.Requests != 12 {
			t.Fatalf("archived terminal usage = %+v, want $2.40 / 12 req", got.Usage)
		}
		if got.PerPercent == nil || got.PerPercent.CostNanos == nil || *got.PerPercent.CostNanos != float64(usd/10) {
			t.Fatalf("per_percent shifted by terminal usage: %+v, want $0.10/1%%", got.PerPercent)
		}
		if got.FullValue == nil || got.FullValue.CostNanos == nil || *got.FullValue.CostNanos != 10*usd {
			t.Fatalf("full_value = %+v, want $10", got.FullValue)
		}
		if got.Wasted == nil || got.Wasted.CostNanos == nil || *got.Wasted.CostNanos != 76*usd/10 {
			t.Fatalf("wasted = %+v, want $7.60", got.Wasted)
		}

		// Exhausted cycle must ignore terminal point overflow.
		overflowTerm := point(9.9, 100, 80, 1_800_000, 20*usd)
		cFull := CycleCalibration{
			CycleResetAtMS:   10 * hourMS,
			PeriodHours:      5,
			LastObservedAtMS: overflowTerm.ObservedAtMS,
			TerminalPoint:    &overflowTerm,
			Points: []CalibrationPoint{
				point(7, 100, 50, 1_000_000, 10*usd),
			},
		}
		gotFull := BuildCycleLedger(cFull, nil, 11*hourMS, nil)
		if gotFull.Usage.CostNanos != 10*usd || gotFull.Usage.Requests != 50 {
			t.Fatalf("exhausted cycle leaked terminal overflow: %+v", gotFull.Usage)
		}
	})
}
