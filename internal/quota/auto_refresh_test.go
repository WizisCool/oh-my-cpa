package quota

import (
	"errors"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

func TestParseAutoRefreshSettingsIsStrict(t *testing.T) {
	t.Parallel()
	valid := map[string]AutoRefreshSettings{
		`{"interval_minutes":0,"refresh_on_reset":true}`:     {IntervalMinutes: 0, IsRefreshOnResetEnabled: true},
		`{"interval_minutes":30,"refresh_on_reset":false}`:   {IntervalMinutes: 30, IsRefreshOnResetEnabled: false},
		`{"interval_minutes":5,"refresh_on_reset":true}`:     {IntervalMinutes: 5, IsRefreshOnResetEnabled: true},
		`{"interval_minutes":1440,"refresh_on_reset":false}`: {IntervalMinutes: 1440},
	}
	for raw, want := range valid {
		got, err := ParseAutoRefreshSettings([]byte(raw))
		if err != nil || got != want {
			t.Fatalf("%s: got %+v err=%v, want %+v", raw, got, err, want)
		}
	}
	for _, raw := range []string{
		``,
		`null`,
		`{}`,
		`{"interval_minutes":30}`,
		`{"refresh_on_reset":true}`,
		`{"interval_minutes":4,"refresh_on_reset":true}`,
		`{"interval_minutes":1441,"refresh_on_reset":true}`,
		`{"interval_minutes":-1,"refresh_on_reset":true}`,
		`{"interval_minutes":"30","refresh_on_reset":true}`,
		`{"interval_minutes":30,"refresh_on_reset":true,"extra":1}`,
		`{"interval_minutes":30,"refresh_on_reset":true}{}`,
	} {
		if _, err := ParseAutoRefreshSettings([]byte(raw)); !errors.Is(err, ErrInvalidAutoRefreshSettings) {
			t.Fatalf("%q: err=%v, want ErrInvalidAutoRefreshSettings", raw, err)
		}
	}
}

func TestResolveAutoRefreshSettingsFallsBackToDefaults(t *testing.T) {
	t.Parallel()
	defaults := DefaultAutoRefreshSettings()
	if defaults.IntervalMinutes != 360 || !defaults.IsRefreshOnResetEnabled {
		t.Fatalf("defaults = %+v, want a six-hour schedule and reset-driven reads on", defaults)
	}
	for _, input := range []struct {
		raw      string
		isStored bool
	}{{"", false}, {`{"interval_minutes":30,"refresh_on_reset":false}`, false}, {"", true}, {`"future"`, true}, {`{}`, true}, {`null`, true}} {
		if got := ResolveAutoRefreshSettings(input.raw, input.isStored); got != defaults {
			t.Fatalf("%+v resolved to %+v, want defaults", input, got)
		}
	}
	// A newer build's extra field, or one field this build cannot honour, must not turn
	// the operator's choice for the other field back into the default.
	for raw, want := range map[string]AutoRefreshSettings{
		`{"interval_minutes":0,"refresh_on_reset":false,"future_field":1}`: {},
		`{"refresh_on_reset":false}`:                                       {IntervalMinutes: 360},
		`{"interval_minutes":3,"refresh_on_reset":false}`:                  {IntervalMinutes: 360},
		`{"interval_minutes":45,"refresh_on_reset":"no"}`:                  {IntervalMinutes: 45, IsRefreshOnResetEnabled: true},
		`{"interval_minutes":"30","refresh_on_reset":true}`:                defaults,
		`{"interval_minutes":15,"refresh_on_reset":null}`:                  {IntervalMinutes: 15, IsRefreshOnResetEnabled: true},
	} {
		if got := ResolveAutoRefreshSettings(raw, true); got != want {
			t.Fatalf("%s resolved to %+v, want %+v", raw, got, want)
		}
	}
	stored := ResolveAutoRefreshSettings(`{"interval_minutes":60,"refresh_on_reset":false}`, true)
	if stored.IntervalMinutes != 60 || stored.IsRefreshOnResetEnabled || !stored.IsEnabled() {
		t.Fatalf("stored = %+v", stored)
	}
	if (AutoRefreshSettings{}).IsEnabled() {
		t.Fatal("both triggers off must not be enabled")
	}
}

func TestAutoRefreshTrigger(t *testing.T) {
	t.Parallel()
	const nowMS = int64(10_000_000_000)
	minute := time.Minute.Milliseconds()
	resetOnly := AutoRefreshSettings{IsRefreshOnResetEnabled: true}
	intervalOnly := AutoRefreshSettings{IntervalMinutes: 30}
	both := AutoRefreshSettings{IntervalMinutes: 30, IsRefreshOnResetEnabled: true}
	read := func(observedAgoMS int64, resetsAgoMS ...int64) AutoRefreshCandidate {
		candidate := AutoRefreshCandidate{Provider: "codex", IsSupported: true, LastObservedAtMS: nowMS - observedAgoMS}
		for _, ago := range resetsAgoMS {
			candidate.ResetAtMS = append(candidate.ResetAtMS, nowMS-ago)
		}
		return candidate
	}

	cases := []struct {
		name      string
		settings  AutoRefreshSettings
		candidate AutoRefreshCandidate
		want      string
	}{
		{"reset passed beyond grace after the reading", resetOnly, read(3*60*minute, 2*minute), AutoRefreshTriggerReset},
		{"reset inside the grace waits", resetOnly, read(3*60*minute, minute/2), AutoRefreshTriggerNone},
		{"reset still ahead", resetOnly, read(10*minute, -60*minute), AutoRefreshTriggerNone},
		{"reading already after the reset", resetOnly, read(minute/2, 5*minute), AutoRefreshTriggerNone},
		{"one passed reset among future ones", resetOnly, read(3*60*minute, -7*24*60*minute, 2*minute), AutoRefreshTriggerReset},
		{"never read is not reset-driven", resetOnly, AutoRefreshCandidate{Provider: "codex", IsSupported: true}, AutoRefreshTriggerNone},
		{"reset trigger off", intervalOnly, read(10*minute, 2*minute), AutoRefreshTriggerNone},
		{"interval elapsed", intervalOnly, read(31 * minute), AutoRefreshTriggerInterval},
		{"reading stamped after its tick is due on the tick that ends the interval", intervalOnly, read(30*minute - 5_000), AutoRefreshTriggerInterval},
		{"interval not elapsed", intervalOnly, read(29 * minute), AutoRefreshTriggerNone},
		{"never read is due on schedule", intervalOnly, AutoRefreshCandidate{Provider: "claude", IsSupported: true}, AutoRefreshTriggerInterval},
		{"reset wins over interval", both, read(31*minute, 2*minute), AutoRefreshTriggerReset},
		{"disabled credential", both, func() AutoRefreshCandidate { c := read(31*minute, 2*minute); c.IsDisabled = true; return c }(), AutoRefreshTriggerNone},
		{"unsupported provider", both, func() AutoRefreshCandidate { c := read(31*minute, 2*minute); c.IsSupported = false; return c }(), AutoRefreshTriggerNone},
		{"meta is never read on its own", both, func() AutoRefreshCandidate { c := read(31*minute, 2*minute); c.Provider = "meta"; return c }(), AutoRefreshTriggerNone},
		{"copilot requires a manual read", both, func() AutoRefreshCandidate { c := read(31*minute, 2*minute); c.Provider = "copilot"; return c }(), AutoRefreshTriggerNone},
		{"plugin-hosted copilot stays eligible for automatic read", both, func() AutoRefreshCandidate {
			c := read(31*minute, 2*minute)
			c.Provider = "copilot"
			c.IsPluginQuota = true
			return c
		}(), AutoRefreshTriggerReset},
		{"failed reset attempt is not repeated", both, func() AutoRefreshCandidate {
			c := read(3*60*minute, 2*minute)
			c.LastAttemptAtMS = nowMS - minute/2
			return c
		}(), AutoRefreshTriggerNone},
		{"failed attempt delays the interval", intervalOnly, func() AutoRefreshCandidate {
			c := read(60 * minute)
			c.LastAttemptAtMS = nowMS - 10*minute
			return c
		}(), AutoRefreshTriggerNone},
		{"failed reset read is retried after the backoff", resetOnly, func() AutoRefreshCandidate {
			c := read(3*60*minute, 20*minute)
			c.LastAttemptAtMS = nowMS - 15*minute
			return c
		}(), AutoRefreshTriggerReset},
		{"failed reset read is not retried inside the backoff", resetOnly, func() AutoRefreshCandidate {
			c := read(3*60*minute, 20*minute)
			c.LastAttemptAtMS = nowMS - 5*minute
			return c
		}(), AutoRefreshTriggerNone},
		{"failed reset read stops after the retry window", resetOnly, func() AutoRefreshCandidate {
			c := read(5*60*minute, 2*60*minute)
			c.LastAttemptAtMS = nowMS - 30*minute
			return c
		}(), AutoRefreshTriggerNone},
		{"attempt before a later reset still allows it", resetOnly, func() AutoRefreshCandidate {
			c := read(3*60*minute, 2*minute)
			c.LastAttemptAtMS = nowMS - 60*minute
			return c
		}(), AutoRefreshTriggerReset},
		// Cooldown-expired trigger: a CPA cooldown whose RecoverAtMS is in the past fires
		// regardless of the interval and reset settings, because the entitlement is intact
		// but the gateway keeps the credential blocked until the evidence is cleared.
		{"expired cooldown triggers clear even with all other triggers off", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(30 * minute)
			c.ActiveCooldownExpiredAtMS = nowMS - 2*minute
			c.IsSupported = true
			c.Provider = "codex"
			return c
		}(), AutoRefreshTriggerCooldownExpired},
		{"expired cooldown is checked before interval", intervalOnly, func() AutoRefreshCandidate {
			c := read(60 * minute)
			c.ActiveCooldownExpiredAtMS = nowMS - 5*minute
			c.IsSupported = true
			c.Provider = "claude"
			return c
		}(), AutoRefreshTriggerCooldownExpired},
		{"cooldown not yet expired does not trigger", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(30 * minute)
			c.ActiveCooldownExpiredAtMS = nowMS + 5*minute
			c.IsSupported = true
			c.Provider = "codex"
			return c
		}(), AutoRefreshTriggerNone},
		{"zero ActiveCooldownExpiredAtMS does not trigger", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(30 * minute)
			c.ActiveCooldownExpiredAtMS = 0
			c.IsSupported = true
			c.Provider = "codex"
			return c
		}(), AutoRefreshTriggerNone},
		{"expired cooldown is cleared for a provider without a probe", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(30 * minute)
			c.ActiveCooldownExpiredAtMS = nowMS - 2*minute
			c.IsSupported = false
			return c
		}(), AutoRefreshTriggerCooldownExpired},
		{"expired cooldown is cleared for meta, which is never read on its own", both, func() AutoRefreshCandidate {
			c := read(31*minute, 2*minute)
			c.ActiveCooldownExpiredAtMS = nowMS - 2*minute
			c.Provider = "meta"
			return c
		}(), AutoRefreshTriggerCooldownExpired},
		{"a due reset read goes before an expired cooldown", both, func() AutoRefreshCandidate {
			c := read(31*minute, 2*minute)
			c.ActiveCooldownExpiredAtMS = nowMS - 2*minute
			return c
		}(), AutoRefreshTriggerReset},
		{"a failed clear waits out the retry backoff", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(30 * minute)
			c.ActiveCooldownExpiredAtMS = nowMS - 20*minute
			c.LastClearAttemptAtMS = nowMS - 5*minute
			return c
		}(), AutoRefreshTriggerNone},
		{"a failed clear is retried after the backoff", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(30 * minute)
			c.ActiveCooldownExpiredAtMS = nowMS - 20*minute
			c.LastClearAttemptAtMS = nowMS - 15*minute
			return c
		}(), AutoRefreshTriggerCooldownExpired},
		{"successful cooldown clear does not back off subsequent dirty read", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(3 * minute)
			c.LastClearAttemptAtMS = nowMS - minute
			c.AutoPauseEnabled = true
			c.DirtyAtMS = nowMS - 10_000
			return c
		}(), AutoRefreshTriggerDirty},
		{"expired cooldown on disabled credential does not trigger", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(30 * minute)
			c.ActiveCooldownExpiredAtMS = nowMS - 2*minute
			c.IsDisabled = true
			c.IsSupported = true
			c.Provider = "codex"
			return c
		}(), AutoRefreshTriggerNone},
		{"dirty-on-traffic idle credential incurs zero polls", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(5 * minute)
			c.AutoPauseEnabled = true
			c.DirtyAtMS = c.LastObservedAtMS
			return c
		}(), AutoRefreshTriggerNone},
		{"dirty-on-traffic waits 2m when far from threshold", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(1 * minute)
			c.AutoPauseEnabled = true
			c.DirtyAtMS = nowMS - 5_000
			return c
		}(), AutoRefreshTriggerNone},
		{"dirty-on-traffic fires after 2m when dirty", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(2 * minute)
			c.AutoPauseEnabled = true
			c.DirtyAtMS = nowMS - 30_000
			return c
		}(), AutoRefreshTriggerDirty},
		{"dirty-on-traffic tightens to 1m when near threshold", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(1 * minute)
			c.AutoPauseEnabled = true
			c.IsNearAutoPause = true
			c.DirtyAtMS = nowMS - 10_000
			return c
		}(), AutoRefreshTriggerDirty},
		{"dirty-on-traffic skips when auto-pause is not enabled", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(10 * minute)
			c.DirtyAtMS = nowMS - 10_000
			return c
		}(), AutoRefreshTriggerNone},
		{"dirty-on-traffic respects meta exclusion", AutoRefreshSettings{}, func() AutoRefreshCandidate {
			c := read(10 * minute)
			c.Provider = "meta"
			c.AutoPauseEnabled = true
			c.DirtyAtMS = nowMS - 10_000
			return c
		}(), AutoRefreshTriggerNone},
		{"partial weekly header after 5h reset keeps carried 5h reset due", resetOnly, AutoRefreshCandidate{
			Provider:         "codex",
			IsSupported:      true,
			LastObservedAtMS: nowMS - 10_000, // weekly-only header arrived after 5h reset + grace
			WindowResets: []WindowReset{
				{ResetAtMS: nowMS - 2*minute, ObservedAtMS: nowMS - 10*minute}, // carried pre-reset 5h
				{ResetAtMS: nowMS + 6*24*60*minute, ObservedAtMS: nowMS - 10_000},
			},
		}, AutoRefreshTriggerReset},
		{"header observing new 5h cycle satisfies reset trigger", resetOnly, AutoRefreshCandidate{
			Provider:         "codex",
			IsSupported:      true,
			LastObservedAtMS: nowMS - 10_000,
			WindowResets: []WindowReset{
				{ResetAtMS: nowMS + 5*60*minute, ObservedAtMS: nowMS - 10_000},
				{ResetAtMS: nowMS + 6*24*60*minute, ObservedAtMS: nowMS - 10_000},
			},
		}, AutoRefreshTriggerNone},
	}
	for _, tc := range cases {
		if got := AutoRefreshTrigger(tc.settings, tc.candidate, nowMS); got != tc.want {
			t.Errorf("%s: trigger = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestWindowResetTimesSkipsUnstatedResets(t *testing.T) {
	t.Parallel()
	reset := int64(42)
	zero := int64(0)
	got := WindowResetTimes([]QuotaWindow{{ID: "a", ResetAtMS: &reset}, {ID: "b"}, {ID: "c", ResetAtMS: &zero}})
	if len(got) != 1 || got[0] != reset {
		t.Fatalf("resets = %v, want [42]", got)
	}
}

func TestIsAutoRefreshFile(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		file management.AuthFile
		want bool
	}{
		{"built-in codex", management.AuthFile{Type: "codex"}, true},
		{"built-in meta", management.AuthFile{Type: "meta"}, false},
		{"built-in meta with plugin flag still stays manual", management.AuthFile{Type: "meta", SupportsQuota: true, QuotaProvider: "meta"}, false},
		{"built-in copilot", management.AuthFile{Type: "copilot"}, false},
		{"bare supports_quota copilot stays manual", management.AuthFile{Type: "copilot", SupportsQuota: true}, false},
		{"plugin-hosted copilot", management.AuthFile{Type: "copilot", SupportsQuota: true, QuotaProvider: "copilot"}, true},
		{"plugin-id copilot", management.AuthFile{Type: "copilot", QuotaPluginID: "copilot-quota"}, true},
	}
	for _, tc := range cases {
		if got := IsAutoRefreshFile(tc.file); got != tc.want {
			t.Errorf("%s: IsAutoRefreshFile = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAutoRefreshTriggerPrioritizesExpiredCooldownForCopilot(t *testing.T) {
	t.Parallel()
	settings := DefaultAutoRefreshSettings()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC).UnixMilli()
	overdueReset := now - (5 * time.Minute).Milliseconds()
	observed := now - (10 * time.Minute).Milliseconds()
	expiredCooldown := now - (2 * time.Minute).Milliseconds()

	// Plugin-hosted Copilot with BOTH an overdue window reset and an expired
	// cooldown clears the expired cooldown first (Copilot reads skip automatic
	// capacity-restored cooldown clears).
	copilotCandidate := AutoRefreshCandidate{
		Provider:                  "copilot",
		IsPluginQuota:             true,
		IsSupported:               true,
		LastObservedAtMS:          observed,
		ResetAtMS:                 []int64{overdueReset},
		ActiveCooldownExpiredAtMS: expiredCooldown,
	}
	if got := AutoRefreshTrigger(settings, copilotCandidate, now); got != AutoRefreshTriggerCooldownExpired {
		t.Fatalf("plugin Copilot with overdue reset + expired cooldown: got %q, want %q", got, AutoRefreshTriggerCooldownExpired)
	}

	// Once a failed clear enters backoff, the plugin reset read still proceeds.
	copilotCandidate.LastClearAttemptAtMS = now - time.Minute.Milliseconds()
	if got := AutoRefreshTrigger(settings, copilotCandidate, now); got != AutoRefreshTriggerReset {
		t.Fatalf("plugin Copilot with backed-off cooldown clear: got %q, want %q", got, AutoRefreshTriggerReset)
	}

	// Non-Copilot providers keep prioritizing reset reads because a restored read
	// releases the cooldown as well.
	codexCandidate := copilotCandidate
	codexCandidate.Provider = "codex"
	codexCandidate.IsPluginQuota = false
	codexCandidate.LastClearAttemptAtMS = 0
	if got := AutoRefreshTrigger(settings, codexCandidate, now); got != AutoRefreshTriggerReset {
		t.Fatalf("codex with overdue reset + expired cooldown: got %q, want %q", got, AutoRefreshTriggerReset)
	}
}
