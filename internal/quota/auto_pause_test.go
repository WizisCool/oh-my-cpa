package quota

import (
	"errors"
	"testing"
	"time"
)

func intPtr(v int) *int { return &v }

func TestParseAutoPauseSettingsIsStrict(t *testing.T) {
	valid := []string{
		`{}`,
		`{"five_hour_max_used_percent":null,"weekly_max_used_percent":null}`,
		`{"five_hour_max_used_percent":90,"weekly_max_used_percent":95}`,
		`{"five_hour_max_used_percent":1,"weekly_max_used_percent":100,"overrides":{"a1":{"mode":"custom","five_hour_max_used_percent":80},"a2":{"mode":"off"},"a3":{"mode":"inherit"}}}`,
	}
	for _, raw := range valid {
		if _, err := ParseAutoPauseSettings([]byte(raw)); err != nil {
			t.Fatalf("%s: unexpected err=%v", raw, err)
		}
	}

	got, err := ParseAutoPauseSettings([]byte(`{"five_hour_max_used_percent":90,"overrides":{"a1":{"mode":"inherit"},"a2":{"mode":"off","five_hour_max_used_percent":50}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Overrides["a1"]; ok {
		t.Fatalf("inherit override should normalize away, got %+v", got.Overrides)
	}
	if ov, ok := got.Overrides["a2"]; !ok || ov.Mode != AutoPauseModeOff || ov.FiveHourMaxUsedPercent != nil {
		t.Fatalf("off override = %+v, want stripped thresholds", ov)
	}

	invalid := []string{
		``,
		`null`,
		`[]`,
		`{"five_hour_max_used_percent":0}`,
		`{"five_hour_max_used_percent":101}`,
		`{"weekly_max_used_percent":-1}`,
		`{"five_hour_max_used_percent":90,"unknown":1}`,
		`{"overrides":{"":{"mode":"off"}}}`,
		`{"overrides":{"a1":{"mode":"invalid"}}}`,
		`{"overrides":{"a1":{"mode":"custom","five_hour_max_used_percent":0}}}`,
		`{"overrides":{"a1":{"mode":"custom","extra":1}}}`,
		`{"overrides":{"a1":{"mode":"inherit"}," a1":{"mode":"off"}}}`,
		`{"five_hour_max_used_percent":90}]`,
		`{}{}`,
	}
	for _, raw := range invalid {
		if _, err := ParseAutoPauseSettings([]byte(raw)); !errors.Is(err, ErrInvalidAutoPauseSettings) {
			t.Fatalf("%q: err=%v, want ErrInvalidAutoPauseSettings", raw, err)
		}
	}
}

func TestAutoPauseSettingsEffectiveFor(t *testing.T) {
	settings := AutoPauseSettings{
		FiveHourMaxUsedPercent: intPtr(90),
		WeeklyMaxUsedPercent:   intPtr(95),
		Overrides: map[string]AutoPauseOverride{
			"custom-1": {Mode: AutoPauseModeCustom, FiveHourMaxUsedPercent: intPtr(75)},
			"off-1":    {Mode: AutoPauseModeOff},
		},
	}

	def := settings.EffectiveFor("other")
	if def.FiveHourMaxUsedPercent == nil || *def.FiveHourMaxUsedPercent != 90 || def.WeeklyMaxUsedPercent == nil || *def.WeeklyMaxUsedPercent != 95 {
		t.Fatalf("default effective = %+v", def)
	}

	cust := settings.EffectiveFor("custom-1")
	if cust.FiveHourMaxUsedPercent == nil || *cust.FiveHourMaxUsedPercent != 75 || cust.WeeklyMaxUsedPercent != nil {
		t.Fatalf("custom effective = %+v", cust)
	}

	off := settings.EffectiveFor("off-1")
	if off.IsActive() {
		t.Fatalf("off effective should be inactive, got %+v", off)
	}
}

func TestEvaluateAutoPause(t *testing.T) {
	const nowMS = int64(1_700_000_000_000)
	hour := time.Hour.Milliseconds()
	future5h := nowMS + 2*hour
	future7d := nowMS + 48*hour
	past := nowMS - 1000

	thresholds := EffectiveAutoPauseThresholds{
		FiveHourMaxUsedPercent: intPtr(90),
		WeeklyMaxUsedPercent:   intPtr(95),
	}

	t.Run("ignores non-standard scopes and auxiliary allowances", func(t *testing.T) {
		windows := []QuotaWindow{
			{ID: "code_review_5h", Kind: "five_hour", Scope: "code_review", UsedPercent: floatPtr(99), ResetAtMS: &future5h},
			{ID: "seven_day_sonnet", Kind: "weekly", Scope: "model", UsedPercent: floatPtr(99), ResetAtMS: &future7d},
			{ID: "seven_day_oauth_apps", Kind: "weekly", Scope: "standard", UsedPercent: floatPtr(99), ResetAtMS: &future7d},
			{ID: "seven_day_cowork", Kind: "weekly", Scope: "standard", UsedPercent: floatPtr(99), ResetAtMS: &future7d},
			{ID: "ag_gemini", Kind: "five_hour", Scope: "group", UsedPercent: floatPtr(99), ResetAtMS: &future5h},
		}
		if got := EvaluateAutoPause(thresholds, windows, nowMS); got != nil {
			t.Fatalf("expected nil breach, got %+v", got)
		}
	})

	t.Run("does not pause without valid future reset_at", func(t *testing.T) {
		windows := []QuotaWindow{
			{ID: "five_hour", Scope: "standard", UsedPercent: floatPtr(95), ResetAtMS: nil},
			{ID: "seven_day", Scope: "standard", UsedPercent: floatPtr(98), ResetAtMS: &past},
		}
		if got := EvaluateAutoPause(thresholds, windows, nowMS); got != nil {
			t.Fatalf("expected nil breach without future reset_at, got %+v", got)
		}
	})

	t.Run("picks latest reset_at plus 60s grace across multiple breached windows", func(t *testing.T) {
		windows := []QuotaWindow{
			{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: floatPtr(92), ResetAtMS: &future5h},
			{ID: "seven_day", Scope: "standard", UsedPercent: floatPtr(95), ResetAtMS: &future7d},
		}
		got := EvaluateAutoPause(thresholds, windows, nowMS)
		if got == nil {
			t.Fatal("expected breach")
		}
		if got.WindowID != "weekly" || got.ResetAtMS != future7d || got.RecoverAtMS != future7d+60_000 {
			t.Fatalf("breach = %+v", got)
		}
	})

	t.Run("treats threshold 100 as disabled while preserving 1-99", func(t *testing.T) {
		disabled100 := EffectiveAutoPauseThresholds{
			FiveHourMaxUsedPercent: intPtr(100),
			WeeklyMaxUsedPercent:   intPtr(100),
		}
		if disabled100.IsActive() {
			t.Fatal("100 thresholds must be inactive")
		}
		if (AutoPauseSettings{FiveHourMaxUsedPercent: intPtr(100)}).AnyEnabled() {
			t.Fatal("AnyEnabled must ignore 100 threshold")
		}
		windows := []QuotaWindow{
			{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: floatPtr(100), ResetAtMS: &future5h},
			{ID: "seven_day", Kind: "weekly", Scope: "standard", UsedPercent: floatPtr(100), ResetAtMS: &future7d},
		}
		if got := EvaluateAutoPause(disabled100, windows, nowMS); got != nil {
			t.Fatalf("expected nil breach for 100 thresholds, got %+v", got)
		}
		if ShouldDirtyRefreshNearThreshold(disabled100, windows) {
			t.Fatal("ShouldDirtyRefreshNearThreshold must return false when thresholds are 100")
		}

		// Weekly threshold 100 must not extend a valid 5-hour breach to the weekly reset.
		mixed := EffectiveAutoPauseThresholds{
			FiveHourMaxUsedPercent: intPtr(99),
			WeeklyMaxUsedPercent:   intPtr(100),
		}
		if !mixed.IsActive() {
			t.Fatal("99 five-hour threshold should be active")
		}
		got := EvaluateAutoPause(mixed, windows, nowMS)
		if got == nil || got.WindowID != "five_hour" || got.ThresholdPercent != 99 || got.ResetAtMS != future5h {
			t.Fatalf("expected 5h-only breach when weekly=100, got %+v", got)
		}
	})

	t.Run("computes used_percent from remaining_percent when needed", func(t *testing.T) {
		windows := []QuotaWindow{
			{ID: "five_hour", Kind: "five_hour", Scope: "standard", RemainingPercent: floatPtr(8), ResetAtMS: &future5h},
		}
		got := EvaluateAutoPause(thresholds, windows, nowMS)
		if got == nil || got.WindowID != "five_hour" || got.UsedPercent != 92 || got.ThresholdPercent != 90 {
			t.Fatalf("breach = %+v", got)
		}
	})
}
