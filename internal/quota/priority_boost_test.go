package quota

import (
	"math"
	"testing"
	"time"
)

func TestParseAndResolvePriorityBoostSettings(t *testing.T) {
	got, err := ParsePriorityBoostSettings([]byte(`{"enabled":true,"window_hours":24,"priority_delta":15}`))
	if err != nil {
		t.Fatalf("ParsePriorityBoostSettings valid: %v", err)
	}
	if !got.Enabled || got.WindowHours != 24 || got.PriorityDelta != 15 {
		t.Fatalf("unexpected settings: %+v", got)
	}

	defaults, err := ParsePriorityBoostSettings([]byte(`{"enabled":true}`))
	if err != nil {
		t.Fatalf("ParsePriorityBoostSettings partial: %v", err)
	}
	if !defaults.Enabled || defaults.WindowHours != PriorityBoostDefaultWindowHours || defaults.PriorityDelta != PriorityBoostDefaultDelta {
		t.Fatalf("unexpected defaults: %+v", defaults)
	}

	for _, invalid := range []string{
		``,
		`[]`,
		`{"enabled":true,"unknown":1}`,
		`{"enabled":true,"window_hours":0}`,
		`{"enabled":true,"window_hours":73}`,
		`{"enabled":true,"priority_delta":0}`,
		`{"enabled":true,"priority_delta":1001}`,
		`{"enabled":true}{}`,
	} {
		if _, err := ParsePriorityBoostSettings([]byte(invalid)); err == nil {
			t.Errorf("expected error for %q", invalid)
		}
	}

	resolved := ResolvePriorityBoostSettings(`{"enabled":true,"window_hours":999,"priority_delta":25}`, true)
	if !resolved.Enabled || resolved.WindowHours != PriorityBoostDefaultWindowHours || resolved.PriorityDelta != 25 {
		t.Fatalf("ResolvePriorityBoostSettings should keep valid fields and default invalid ones: %+v", resolved)
	}
	if unstored := ResolvePriorityBoostSettings("", false); unstored != DefaultPriorityBoostSettings() {
		t.Fatalf("ResolvePriorityBoostSettings unstored = %+v, want default", unstored)
	}
}

func TestPriorityBoostResetAt(t *testing.T) {
	nowMS := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	in12h := nowMS + (12 * time.Hour).Milliseconds()
	in20h := nowMS + (20 * time.Hour).Milliseconds()
	in24h := nowMS + (24 * time.Hour).Milliseconds()
	in25h := nowMS + (25 * time.Hour).Milliseconds()
	inPast := nowMS - time.Minute.Milliseconds()
	used40 := 40.0
	used100 := 100.0
	period168 := 168.0
	enabled := PriorityBoostSettings{Enabled: true, WindowHours: 24, PriorityDelta: 10}
	weekly := func(resetAtMS *int64, usedPercent *float64) QuotaWindow {
		return QuotaWindow{ID: "weekly", Kind: "weekly", Scope: "standard", UsedPercent: usedPercent, ResetAtMS: resetAtMS}
	}

	cases := []struct {
		name          string
		settings      PriorityBoostSettings
		windows       []QuotaWindow
		wantResetAtMS int64
		wantEligible  bool
	}{
		{"disabled policy", DefaultPriorityBoostSettings(), []QuotaWindow{weekly(&in12h, &used40)}, 0, false},
		{"soonest weekly window wins", enabled, []QuotaWindow{
			{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: &used40, ResetAtMS: &in12h},
			{ID: "seven_day", Kind: "weekly", Scope: "standard", UsedPercent: &used40, ResetAtMS: &in20h},
			weekly(&in12h, &used40),
		}, in12h, true},
		{"window edge matches", enabled, []QuotaWindow{
			{ID: "weekly", Scope: "standard", PeriodHours: &period168, UsedPercent: &used40, ResetAtMS: &in24h},
		}, in24h, true},
		{"beyond the window", enabled, []QuotaWindow{weekly(&in25h, &used40)}, 0, false},
		{"already reset", enabled, []QuotaWindow{weekly(&inPast, &used40)}, 0, false},
		{"exhausted", enabled, []QuotaWindow{weekly(&in12h, &used100)}, 0, false},
		{"no usage reading", enabled, []QuotaWindow{weekly(&in12h, nil)}, 0, false},
		{"not an account-wide weekly window", enabled, []QuotaWindow{
			{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: &used40, ResetAtMS: &in12h},
			{ID: "seven_day_opus", Kind: "weekly", Scope: "model", UsedPercent: &used40, ResetAtMS: &in12h},
			{ID: "seven_day_oauth_apps", Kind: "weekly", Scope: "standard", UsedPercent: &used40, ResetAtMS: &in12h},
		}, 0, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			resetAtMS, isEligible := PriorityBoostResetAt(testCase.settings, testCase.windows, nowMS)
			if resetAtMS != testCase.wantResetAtMS || isEligible != testCase.wantEligible {
				t.Fatalf("PriorityBoostResetAt = (%d, %v), want (%d, %v)", resetAtMS, isEligible, testCase.wantResetAtMS, testCase.wantEligible)
			}
		})
	}
}

func TestComputeBoostedPriority(t *testing.T) {
	if got := ComputeBoostedPriority(-5, 10); got != 5 {
		t.Fatalf("ComputeBoostedPriority(-5, 10) = %d, want 5", got)
	}
	if got := ComputeBoostedPriority(math.MaxInt32-3, 10); got != math.MaxInt32 {
		t.Fatalf("ComputeBoostedPriority overflow = %d, want MaxInt32", got)
	}
}
