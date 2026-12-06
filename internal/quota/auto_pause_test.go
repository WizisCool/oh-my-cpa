package quota

import (
	"errors"
	"testing"
	"time"
)

func intPtr(v int) *int { return &v }

func TestParseAutoPauseSettingsIsStrict(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

	t.Run("gates the account-wide window of every supported provider", func(t *testing.T) {
		// Each supported provider reads one account-wide 5-hour or weekly window, named by
		// its kind or by its stated length. Its other windows (a daily bucket, a
		// model-scoped quota, a monthly allowance) stay out of it.
		cases := []struct {
			name    string
			window  QuotaWindow
			gates   string
			reasons string
		}{
			{"kimi 5-hour", QuotaWindow{ID: "kimi_0", Kind: "five_hour", Scope: "standard"}, "five_hour", ""},
			{"kimi weekly", QuotaWindow{ID: "kimi_1", Kind: "weekly", Scope: "standard"}, "weekly", ""},
			{"kimi model-scoped", QuotaWindow{ID: "kimi_2", Kind: "five_hour", Scope: "model", Model: "kimi-k2"}, "", "a model quota does not gate the credential"},
			{"kimi custom period", QuotaWindow{ID: "kimi_3", Kind: "custom", Scope: "standard", PeriodHours: floatPtr(5)}, "", "a declared custom kind is not the five-hour limit"},
			{"codex custom 4.5-hour primary", QuotaWindow{ID: "custom_4.5h", Kind: "custom", Scope: "standard", PeriodHours: floatPtr(4.5)}, "", "Codex declares a 16200-second primary window as custom"},
			{"codex custom 5-hour-period weekly", QuotaWindow{ID: "custom_7d", Kind: "custom", Scope: "standard", PeriodHours: floatPtr(168)}, "", "a declared custom kind is not the weekly limit"},
			{"devin weekly", QuotaWindow{ID: "devin_weekly", Kind: "weekly", Scope: "standard"}, "weekly", ""},
			{"devin daily", QuotaWindow{ID: "devin_daily", Kind: "daily", Scope: "standard"}, "", "a daily window is not a threshold window"},
			{"xai weekly credit", QuotaWindow{ID: "xai_credit_usage", Scope: "standard", PeriodHours: floatPtr(168)}, "weekly", ""},
			{"xai 5-hour credit", QuotaWindow{ID: "xai_credit_usage", Scope: "standard", PeriodHours: floatPtr(5)}, "five_hour", "a stated length names the window"},
			{"xai non-weekly credit", QuotaWindow{ID: "xai_credit_usage", Scope: "standard", PeriodHours: floatPtr(24)}, "", "only a 5-hour or weekly length gates"},
			{"meta weekly", QuotaWindow{ID: "meta_weekly", Kind: "weekly", Scope: "standard"}, "weekly", ""},
			{"meta 5-hour usage window", QuotaWindow{ID: "meta_window", Scope: "standard", PeriodHours: floatPtr(300.0 / 60)}, "five_hour", "Meta states a length, not a kind"},
			{"meta 7-day usage window", QuotaWindow{ID: "meta_window", Scope: "standard", PeriodHours: floatPtr(10080.0 / 60)}, "weekly", ""},
			{"meta 3-hour usage window", QuotaWindow{ID: "meta_window", Scope: "standard", PeriodHours: floatPtr(180.0 / 60)}, "", "a length that names no threshold window does not gate"},
		}
		for _, tc := range cases {
			window := tc.window
			window.UsedPercent = floatPtr(99)
			window.ResetAtMS = &future7d
			got := EvaluateAutoPause(thresholds, []QuotaWindow{window}, nowMS)
			switch {
			case tc.gates == "":
				if got != nil {
					t.Errorf("%s: expected no breach (%s), got %+v", tc.name, tc.reasons, got)
				}
			case got == nil:
				t.Errorf("%s: expected a %s breach", tc.name, tc.gates)
			case got.WindowID != tc.gates:
				t.Errorf("%s: breach window = %q, want %q", tc.name, got.WindowID, tc.gates)
			}
		}
	})

	t.Run("never pauses a credential whose windows are model-group pools", func(t *testing.T) {
		// An Antigravity or plugin credential publishes one pool per model group. OMC's
		// only scheduling write is the whole-credential disable, so even full exhaustion
		// of every pool must not pause: the console offers no rule that could act.
		windows := []QuotaWindow{
			{ID: "ag_Gemini Models_5h", Label: "Gemini Models · 5h", Scope: "group", ModelFamilies: []string{"gemini"}, UsedPercent: floatPtr(100), RemainingPercent: floatPtr(0), ResetAtMS: &future5h},
			{ID: "ag_Gemini Models_weekly", Label: "Gemini Models · Weekly", Scope: "group", ModelFamilies: []string{"gemini"}, UsedPercent: floatPtr(100), RemainingPercent: floatPtr(0), ResetAtMS: &future7d},
			{ID: "ag_Claude and GPT models_5h", Label: "Claude and GPT models · 5h", Scope: "group", ModelFamilies: []string{"claude", "gpt"}, UsedPercent: floatPtr(100), RemainingPercent: floatPtr(0), ResetAtMS: &future5h},
			{ID: "ag_Claude and GPT models_weekly", Label: "Claude and GPT models · Weekly", Scope: "group", ModelFamilies: []string{"claude", "gpt"}, UsedPercent: floatPtr(100), RemainingPercent: floatPtr(0), ResetAtMS: &future7d},
		}
		if got := EvaluateAutoPause(thresholds, windows, nowMS); got != nil {
			t.Fatalf("expected no breach for model-group pools, got %+v", got)
		}
		if ShouldDirtyRefreshNearThreshold(thresholds, windows) {
			t.Fatal("model-group pools must not tighten Dirty-on-Traffic polling")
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
