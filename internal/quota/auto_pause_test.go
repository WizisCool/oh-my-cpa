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
		`{"five_hour_max_used_percent":null,"weekly_max_used_percent":null,"monthly_max_used_percent":null}`,
		`{"five_hour_max_used_percent":90,"weekly_max_used_percent":95,"monthly_max_used_percent":99}`,
		`{"five_hour_max_used_percent":1,"weekly_max_used_percent":100,"monthly_max_used_percent":100,"overrides":{"a1":{"mode":"custom","five_hour_max_used_percent":80,"monthly_max_used_percent":99},"a2":{"mode":"off"},"a3":{"mode":"inherit"}}}`,
	}
	for _, raw := range valid {
		if _, err := ParseAutoPauseSettings([]byte(raw)); err != nil {
			t.Fatalf("%s: unexpected err=%v", raw, err)
		}
	}

	got, err := ParseAutoPauseSettings([]byte(`{"five_hour_max_used_percent":90,"monthly_max_used_percent":98,"overrides":{"a1":{"mode":"inherit"},"a2":{"mode":"off","five_hour_max_used_percent":50,"monthly_max_used_percent":95}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got.MonthlyMaxUsedPercent == nil || *got.MonthlyMaxUsedPercent != 98 {
		t.Fatalf("MonthlyMaxUsedPercent = %v, want 98", got.MonthlyMaxUsedPercent)
	}
	if _, ok := got.Overrides["a1"]; ok {
		t.Fatalf("inherit override should normalize away, got %+v", got.Overrides)
	}
	if ov, ok := got.Overrides["a2"]; !ok || ov.Mode != AutoPauseModeOff || ov.FiveHourMaxUsedPercent != nil || ov.MonthlyMaxUsedPercent != nil {
		t.Fatalf("off override = %+v, want stripped thresholds", ov)
	}

	invalid := []string{
		``,
		`null`,
		`[]`,
		`{"five_hour_max_used_percent":0}`,
		`{"five_hour_max_used_percent":101}`,
		`{"weekly_max_used_percent":-1}`,
		`{"monthly_max_used_percent":0}`,
		`{"monthly_max_used_percent":101}`,
		`{"five_hour_max_used_percent":90,"unknown":1}`,
		`{"overrides":{"":{"mode":"off"}}}`,
		`{"overrides":{"a1":{"mode":"invalid"}}}`,
		`{"overrides":{"a1":{"mode":"custom","five_hour_max_used_percent":0}}}`,
		`{"overrides":{"a1":{"mode":"custom","monthly_max_used_percent":101}}}`,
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
		MonthlyMaxUsedPercent:  intPtr(99),
		Overrides: map[string]AutoPauseOverride{
			"custom-1": {Mode: AutoPauseModeCustom, FiveHourMaxUsedPercent: intPtr(75), MonthlyMaxUsedPercent: intPtr(92)},
			"off-1":    {Mode: AutoPauseModeOff},
		},
	}

	def := settings.EffectiveFor("other")
	if def.FiveHourMaxUsedPercent == nil || *def.FiveHourMaxUsedPercent != 90 ||
		def.WeeklyMaxUsedPercent == nil || *def.WeeklyMaxUsedPercent != 95 ||
		def.MonthlyMaxUsedPercent == nil || *def.MonthlyMaxUsedPercent != 99 {
		t.Fatalf("default effective = %+v", def)
	}

	cust := settings.EffectiveFor("custom-1")
	if cust.FiveHourMaxUsedPercent == nil || *cust.FiveHourMaxUsedPercent != 75 ||
		cust.WeeklyMaxUsedPercent != nil ||
		cust.MonthlyMaxUsedPercent == nil || *cust.MonthlyMaxUsedPercent != 92 {
		t.Fatalf("custom effective = %+v", cust)
	}

	off := settings.EffectiveFor("off-1")
	if off.IsActive() {
		t.Fatalf("off effective should be inactive, got %+v", off)
	}

	monthlyOnly := AutoPauseSettings{
		Overrides: map[string]AutoPauseOverride{
			"ultra-1": {Mode: AutoPauseModeCustom, MonthlyMaxUsedPercent: intPtr(99)},
		},
	}
	if !monthlyOnly.AnyEnabled() || !monthlyOnly.EffectiveFor("ultra-1").IsActive() {
		t.Fatalf("monthly-only override should enable auto-pause: %+v", monthlyOnly)
	}
	resolved := ResolveAutoPauseSettings(`{"monthly_max_used_percent":97,"overrides":{"ultra-1":{"mode":"custom","monthly_max_used_percent":99},"bad":{"mode":"custom","monthly_max_used_percent":105}}}`, true)
	if resolved.MonthlyMaxUsedPercent == nil || *resolved.MonthlyMaxUsedPercent != 97 {
		t.Fatalf("resolved monthly = %v, want 97", resolved.MonthlyMaxUsedPercent)
	}
	if got := resolved.EffectiveFor("ultra-1").MonthlyMaxUsedPercent; got == nil || *got != 99 {
		t.Fatalf("resolved ultra-1 monthly = %v, want 99", got)
	}
	if got := resolved.EffectiveFor("bad").MonthlyMaxUsedPercent; got != nil {
		t.Fatalf("resolved bad monthly = %v, want nil", got)
	}
}

func TestEvaluateAutoPause(t *testing.T) {
	t.Parallel()
	const nowMS = int64(1_700_000_000_000)
	hour := time.Hour.Milliseconds()
	future5h := nowMS + 2*hour
	future7d := nowMS + 48*hour
	future30d := nowMS + 16*24*hour
	past := nowMS - 1000

	thresholds := EffectiveAutoPauseThresholds{
		FiveHourMaxUsedPercent: intPtr(90),
		WeeklyMaxUsedPercent:   intPtr(95),
		MonthlyMaxUsedPercent:  intPtr(98),
	}

	t.Run("ignores non-standard scopes and auxiliary allowances", func(t *testing.T) {
		windows := []QuotaWindow{
			{ID: "code_review_5h", Kind: "five_hour", Scope: "code_review", UsedPercent: floatPtr(99), ResetAtMS: &future5h},
			{ID: "seven_day_sonnet", Kind: "weekly", Scope: "model", UsedPercent: floatPtr(99), ResetAtMS: &future7d},
			{ID: "seven_day_oauth_apps", Kind: "weekly", Scope: "standard", UsedPercent: floatPtr(99), ResetAtMS: &future7d},
			{ID: "seven_day_cowork", Kind: "weekly", Scope: "standard", UsedPercent: floatPtr(99), ResetAtMS: &future7d},
			{ID: "ag_gemini", Kind: "five_hour", Scope: "group", UsedPercent: floatPtr(99), ResetAtMS: &future5h},
			{ID: "google_ultra_gemini-4-neon_tokens", Kind: "monthly", Scope: "group", UsedPercent: floatPtr(100), ResetAtMS: &future30d},
		}
		if got := EvaluateAutoPause(thresholds, windows, nowMS); got != nil {
			t.Fatalf("expected nil breach, got %+v", got)
		}
	})

	t.Run("gates the account-wide window of every supported provider", func(t *testing.T) {
		// Each supported provider reads an account-wide 5-hour, weekly, or monthly
		// window, named by its kind or by its stated length. Its other windows (a
		// daily bucket, a model-scoped quota, a declared custom window) stay out of it.
		cases := []struct {
			name    string
			window  QuotaWindow
			gates   string
			reasons string
		}{
			{"kimi 5-hour", QuotaWindow{ID: "kimi_0", Kind: "five_hour", Scope: "standard"}, "five_hour", ""},
			{"kimi weekly", QuotaWindow{ID: "kimi_1", Kind: "weekly", Scope: "standard"}, "weekly", ""},
			{"kimi monthly ratio", QuotaWindow{ID: "kimi_ratio_limit_month_total", Kind: "monthly", Scope: "standard", PeriodHours: floatPtr(720)}, "monthly", ""},
			{"kimi model-scoped", QuotaWindow{ID: "kimi_2", Kind: "five_hour", Scope: "model", Model: "kimi-k2"}, "", "a model quota does not gate the credential"},
			{"kimi custom period", QuotaWindow{ID: "kimi_3", Kind: "custom", Scope: "standard", PeriodHours: floatPtr(5)}, "", "a declared custom kind is not the five-hour limit"},
			{"codex custom 4.5-hour primary", QuotaWindow{ID: "custom_4.5h", Kind: "custom", Scope: "standard", PeriodHours: floatPtr(4.5)}, "", "Codex declares a 16200-second primary window as custom"},
			{"codex custom 5-hour-period weekly", QuotaWindow{ID: "custom_7d", Kind: "custom", Scope: "standard", PeriodHours: floatPtr(168)}, "", "a declared custom kind is not the weekly limit"},
			{"codex custom 30-day period", QuotaWindow{ID: "custom_30d", Kind: "custom", Scope: "standard", PeriodHours: floatPtr(720)}, "", "a declared custom kind is not the monthly limit"},
			{"codex free monthly", QuotaWindow{ID: "monthly", Kind: "monthly", Scope: "standard", PeriodHours: floatPtr(720)}, "monthly", ""},
			{"google-ultra pooled monthly", QuotaWindow{ID: "monthly", Kind: "monthly", Scope: "standard"}, "monthly", ""},
			{"devin weekly", QuotaWindow{ID: "devin_weekly", Kind: "weekly", Scope: "standard"}, "weekly", ""},
			{"devin daily", QuotaWindow{ID: "devin_daily", Kind: "daily", Scope: "standard"}, "", "a daily window is not a threshold window"},
			{"xai weekly credit", QuotaWindow{ID: "xai_credit_usage", Scope: "standard", PeriodHours: floatPtr(168)}, "weekly", ""},
			{"xai 5-hour credit", QuotaWindow{ID: "xai_credit_usage", Scope: "standard", PeriodHours: floatPtr(5)}, "five_hour", "a stated length names the window"},
			{"xai 28-day monthly credit", QuotaWindow{ID: "xai_credit_usage", Scope: "standard", PeriodHours: floatPtr(672)}, "monthly", "a 28-day calendar billing span is monthly"},
			{"xai 31-day monthly credit", QuotaWindow{ID: "xai_credit_usage", Scope: "standard", PeriodHours: floatPtr(744)}, "monthly", "a 31-day calendar billing span is monthly"},
			{"xai non-weekly credit", QuotaWindow{ID: "xai_credit_usage", Scope: "standard", PeriodHours: floatPtr(24)}, "", "only a 5-hour, weekly, or monthly length gates"},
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
			{ID: "monthly", Kind: "monthly", Scope: "standard", UsedPercent: floatPtr(99), ResetAtMS: &future30d},
		}
		got := EvaluateAutoPause(thresholds, windows, nowMS)
		if got == nil {
			t.Fatal("expected breach")
		}
		if got.WindowID != "monthly" || got.ResetAtMS != future30d || got.RecoverAtMS != future30d+60_000 {
			t.Fatalf("breach = %+v", got)
		}
	})

	t.Run("treats threshold 100 as disabled while preserving 1-99", func(t *testing.T) {
		disabled100 := EffectiveAutoPauseThresholds{
			FiveHourMaxUsedPercent: intPtr(100),
			WeeklyMaxUsedPercent:   intPtr(100),
			MonthlyMaxUsedPercent:  intPtr(100),
		}
		if disabled100.IsActive() {
			t.Fatal("100 thresholds must be inactive")
		}
		if (AutoPauseSettings{MonthlyMaxUsedPercent: intPtr(100)}).AnyEnabled() {
			t.Fatal("AnyEnabled must ignore 100 monthly threshold")
		}
		windows := []QuotaWindow{
			{ID: "five_hour", Kind: "five_hour", Scope: "standard", UsedPercent: floatPtr(100), ResetAtMS: &future5h},
			{ID: "seven_day", Kind: "weekly", Scope: "standard", UsedPercent: floatPtr(100), ResetAtMS: &future7d},
			{ID: "monthly", Kind: "monthly", Scope: "standard", UsedPercent: floatPtr(100), ResetAtMS: &future30d},
		}
		if got := EvaluateAutoPause(disabled100, windows, nowMS); got != nil {
			t.Fatalf("expected nil breach for 100 thresholds, got %+v", got)
		}
		if ShouldDirtyRefreshNearThreshold(disabled100, windows) {
			t.Fatal("ShouldDirtyRefreshNearThreshold must return false when thresholds are 100")
		}

		// Weekly and monthly thresholds at 100 must not extend a valid 5-hour breach.
		mixed := EffectiveAutoPauseThresholds{
			FiveHourMaxUsedPercent: intPtr(99),
			WeeklyMaxUsedPercent:   intPtr(100),
			MonthlyMaxUsedPercent:  intPtr(100),
		}
		if !mixed.IsActive() {
			t.Fatal("99 five-hour threshold should be active")
		}
		got := EvaluateAutoPause(mixed, windows, nowMS)
		if got == nil || got.WindowID != "five_hour" || got.ThresholdPercent != 99 || got.ResetAtMS != future5h {
			t.Fatalf("expected 5h-only breach when weekly/monthly=100, got %+v", got)
		}
	})

	t.Run("computes used_percent from remaining_percent and tightens monthly dirty refresh", func(t *testing.T) {
		windows := []QuotaWindow{
			{ID: "five_hour", Kind: "five_hour", Scope: "standard", RemainingPercent: floatPtr(8), ResetAtMS: &future5h},
		}
		got := EvaluateAutoPause(thresholds, windows, nowMS)
		if got == nil || got.WindowID != "five_hour" || got.UsedPercent != 92 || got.ThresholdPercent != 90 {
			t.Fatalf("breach = %+v", got)
		}

		monthlyOnly := EffectiveAutoPauseThresholds{MonthlyMaxUsedPercent: intPtr(99)}
		ultraNear := []QuotaWindow{{ID: "monthly", Kind: "monthly", Scope: "standard", RemainingPercent: floatPtr(10), ResetAtMS: &future30d}}
		if !ShouldDirtyRefreshNearThreshold(monthlyOnly, ultraNear) {
			t.Fatal("expected monthly window at 90% used (within 15% of 99%) to tighten dirty refresh")
		}
		ultraExhausted := []QuotaWindow{{ID: "monthly", Kind: "monthly", Scope: "standard", RemainingPercent: floatPtr(0), ResetAtMS: &future30d}}
		breach := EvaluateAutoPause(monthlyOnly, ultraExhausted, nowMS)
		if breach == nil || breach.WindowID != "monthly" || breach.UsedPercent != 100 || breach.ThresholdPercent != 99 || breach.RecoverAtMS != future30d+60_000 {
			t.Fatalf("ultra monthly breach = %+v", breach)
		}
	})
}
