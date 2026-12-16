package quota

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
)

const (
	AutoPauseMinPercent   = 1
	AutoPauseMaxPercent   = 100
	MaxAutoPauseOverrides = 2000

	AutoPauseModeInherit = "inherit"
	AutoPauseModeCustom  = "custom"
	AutoPauseModeOff     = "off"

	// AutoPauseNearThresholdMarginPercent tightens Dirty-on-Traffic polling from
	// 2 minutes to 1 minute once a credential's last known usage is within this
	// margin of its pause threshold.
	AutoPauseNearThresholdMarginPercent = 15
)

// ErrInvalidAutoPauseSettings rejects an auto-pause policy document that cannot be
// enforced safely by the runtime evaluator.
var ErrInvalidAutoPauseSettings = errors.New("invalid_quota_auto_pause")

// AutoPauseOverride is a per-credential override keyed by auth_index.
type AutoPauseOverride struct {
	Mode                   string `json:"mode"`
	FiveHourMaxUsedPercent *int   `json:"five_hour_max_used_percent,omitempty"`
	WeeklyMaxUsedPercent   *int   `json:"weekly_max_used_percent,omitempty"`
	MonthlyMaxUsedPercent  *int   `json:"monthly_max_used_percent,omitempty"`
}

// AutoPauseSettings is the proactive auto-pause policy stored in `omc_quota_auto_pause`.
type AutoPauseSettings struct {
	FiveHourMaxUsedPercent *int                         `json:"five_hour_max_used_percent"`
	WeeklyMaxUsedPercent   *int                         `json:"weekly_max_used_percent"`
	MonthlyMaxUsedPercent  *int                         `json:"monthly_max_used_percent"`
	Overrides              map[string]AutoPauseOverride `json:"overrides,omitempty"`
}

// EffectiveAutoPauseThresholds holds the resolved thresholds for one credential.
type EffectiveAutoPauseThresholds struct {
	FiveHourMaxUsedPercent *int
	WeeklyMaxUsedPercent   *int
	MonthlyMaxUsedPercent  *int
}

func isActiveAutoPauseThreshold(v *int) bool {
	return v != nil && *v >= AutoPauseMinPercent && *v < AutoPauseMaxPercent
}

// ThresholdForWindow returns the active threshold percentage (1-99) for a standard
// window kind. A configured threshold of 100 disables auto-pause for that window.
func (t EffectiveAutoPauseThresholds) ThresholdForWindow(windowID string) (int, bool) {
	var v *int
	switch windowID {
	case "five_hour":
		v = t.FiveHourMaxUsedPercent
	case "weekly":
		v = t.WeeklyMaxUsedPercent
	case "monthly":
		v = t.MonthlyMaxUsedPercent
	}
	if !isActiveAutoPauseThreshold(v) {
		return 0, false
	}
	return *v, true
}

// IsActive reports whether at least one active threshold (1-99) is configured for this credential.
func (t EffectiveAutoPauseThresholds) IsActive() bool {
	return isActiveAutoPauseThreshold(t.FiveHourMaxUsedPercent) ||
		isActiveAutoPauseThreshold(t.WeeklyMaxUsedPercent) ||
		isActiveAutoPauseThreshold(t.MonthlyMaxUsedPercent)
}

// DefaultAutoPauseSettings returns the opt-in default policy (no thresholds set).
func DefaultAutoPauseSettings() AutoPauseSettings {
	return AutoPauseSettings{}
}

// AnyEnabled reports whether global settings or any per-credential custom override
// has an active threshold (1-99) configured.
func (s AutoPauseSettings) AnyEnabled() bool {
	if isActiveAutoPauseThreshold(s.FiveHourMaxUsedPercent) ||
		isActiveAutoPauseThreshold(s.WeeklyMaxUsedPercent) ||
		isActiveAutoPauseThreshold(s.MonthlyMaxUsedPercent) {
		return true
	}
	for _, override := range s.Overrides {
		if override.Mode == AutoPauseModeCustom &&
			(isActiveAutoPauseThreshold(override.FiveHourMaxUsedPercent) ||
				isActiveAutoPauseThreshold(override.WeeklyMaxUsedPercent) ||
				isActiveAutoPauseThreshold(override.MonthlyMaxUsedPercent)) {
			return true
		}
	}
	return false
}

// EffectiveFor resolves the active thresholds for one credential auth_index.
func (s AutoPauseSettings) EffectiveFor(authIndex string) EffectiveAutoPauseThresholds {
	key := strings.TrimSpace(authIndex)
	if key != "" && len(s.Overrides) > 0 {
		if override, ok := s.Overrides[key]; ok {
			switch override.Mode {
			case AutoPauseModeOff:
				return EffectiveAutoPauseThresholds{}
			case AutoPauseModeCustom:
				return EffectiveAutoPauseThresholds{
					FiveHourMaxUsedPercent: copyIntPtr(override.FiveHourMaxUsedPercent),
					WeeklyMaxUsedPercent:   copyIntPtr(override.WeeklyMaxUsedPercent),
					MonthlyMaxUsedPercent:  copyIntPtr(override.MonthlyMaxUsedPercent),
				}
			}
		}
	}
	return EffectiveAutoPauseThresholds{
		FiveHourMaxUsedPercent: copyIntPtr(s.FiveHourMaxUsedPercent),
		WeeklyMaxUsedPercent:   copyIntPtr(s.WeeklyMaxUsedPercent),
		MonthlyMaxUsedPercent:  copyIntPtr(s.MonthlyMaxUsedPercent),
	}
}

func copyIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func validateThresholdPercent(v *int) bool {
	if v == nil {
		return true
	}
	return *v >= AutoPauseMinPercent && *v <= AutoPauseMaxPercent
}

// ParseAutoPauseSettings strictly decodes and validates a stored auto-pause policy.
func ParseAutoPauseSettings(raw []byte) (AutoPauseSettings, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
	}
	var doc struct {
		FiveHourMaxUsedPercent *int                         `json:"five_hour_max_used_percent"`
		WeeklyMaxUsedPercent   *int                         `json:"weekly_max_used_percent"`
		MonthlyMaxUsedPercent  *int                         `json:"monthly_max_used_percent"`
		Overrides              map[string]AutoPauseOverride `json:"overrides"`
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
	}
	if !validateThresholdPercent(doc.FiveHourMaxUsedPercent) ||
		!validateThresholdPercent(doc.WeeklyMaxUsedPercent) ||
		!validateThresholdPercent(doc.MonthlyMaxUsedPercent) {
		return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
	}
	if len(doc.Overrides) > MaxAutoPauseOverrides {
		return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
	}
	var normalizedOverrides map[string]AutoPauseOverride
	if len(doc.Overrides) > 0 {
		seenKeys := make(map[string]struct{}, len(doc.Overrides))
		normalizedOverrides = make(map[string]AutoPauseOverride, len(doc.Overrides))
		for rawKey, ov := range doc.Overrides {
			key := strings.TrimSpace(rawKey)
			if key == "" || len([]rune(key)) > 256 {
				return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
			}
			if _, dup := seenKeys[key]; dup {
				return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
			}
			seenKeys[key] = struct{}{}
			switch ov.Mode {
			case AutoPauseModeInherit, AutoPauseModeOff:
				if !validateThresholdPercent(ov.FiveHourMaxUsedPercent) ||
					!validateThresholdPercent(ov.WeeklyMaxUsedPercent) ||
					!validateThresholdPercent(ov.MonthlyMaxUsedPercent) {
					return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
				}
				// Canonicalize inherit/off overrides without thresholds.
				if ov.Mode == AutoPauseModeOff {
					normalizedOverrides[key] = AutoPauseOverride{Mode: AutoPauseModeOff}
				}
			case AutoPauseModeCustom:
				if !validateThresholdPercent(ov.FiveHourMaxUsedPercent) ||
					!validateThresholdPercent(ov.WeeklyMaxUsedPercent) ||
					!validateThresholdPercent(ov.MonthlyMaxUsedPercent) {
					return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
				}
				normalizedOverrides[key] = AutoPauseOverride{
					Mode:                   AutoPauseModeCustom,
					FiveHourMaxUsedPercent: copyIntPtr(ov.FiveHourMaxUsedPercent),
					WeeklyMaxUsedPercent:   copyIntPtr(ov.WeeklyMaxUsedPercent),
					MonthlyMaxUsedPercent:  copyIntPtr(ov.MonthlyMaxUsedPercent),
				}
			default:
				return AutoPauseSettings{}, ErrInvalidAutoPauseSettings
			}
		}
		if len(normalizedOverrides) == 0 {
			normalizedOverrides = nil
		}
	}
	return AutoPauseSettings{
		FiveHourMaxUsedPercent: copyIntPtr(doc.FiveHourMaxUsedPercent),
		WeeklyMaxUsedPercent:   copyIntPtr(doc.WeeklyMaxUsedPercent),
		MonthlyMaxUsedPercent:  copyIntPtr(doc.MonthlyMaxUsedPercent),
		Overrides:              normalizedOverrides,
	}, nil
}

// ResolveAutoPauseSettings leniently loads a stored policy for background evaluation.
func ResolveAutoPauseSettings(raw string, isStored bool) AutoPauseSettings {
	defaults := DefaultAutoPauseSettings()
	if !isStored || strings.TrimSpace(raw) == "" {
		return defaults
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) != nil {
		return defaults
	}
	var settings AutoPauseSettings
	if v := bytes.TrimSpace(fields["five_hour_max_used_percent"]); len(v) > 0 && !bytes.Equal(v, []byte("null")) {
		var pct int
		if json.Unmarshal(v, &pct) == nil && validateThresholdPercent(&pct) {
			settings.FiveHourMaxUsedPercent = &pct
		}
	}
	if v := bytes.TrimSpace(fields["weekly_max_used_percent"]); len(v) > 0 && !bytes.Equal(v, []byte("null")) {
		var pct int
		if json.Unmarshal(v, &pct) == nil && validateThresholdPercent(&pct) {
			settings.WeeklyMaxUsedPercent = &pct
		}
	}
	if v := bytes.TrimSpace(fields["monthly_max_used_percent"]); len(v) > 0 && !bytes.Equal(v, []byte("null")) {
		var pct int
		if json.Unmarshal(v, &pct) == nil && validateThresholdPercent(&pct) {
			settings.MonthlyMaxUsedPercent = &pct
		}
	}
	if v := bytes.TrimSpace(fields["overrides"]); len(v) > 0 && !bytes.Equal(v, []byte("null")) {
		var rawOverrides map[string]json.RawMessage
		if json.Unmarshal(v, &rawOverrides) == nil && len(rawOverrides) > 0 {
			parsed := make(map[string]AutoPauseOverride, len(rawOverrides))
			for rawKey, rawOv := range rawOverrides {
				if len(parsed) >= MaxAutoPauseOverrides {
					break
				}
				key := strings.TrimSpace(rawKey)
				if key == "" || len([]rune(key)) > 256 {
					continue
				}
				var ov AutoPauseOverride
				if json.Unmarshal(rawOv, &ov) != nil {
					continue
				}
				switch ov.Mode {
				case AutoPauseModeOff:
					parsed[key] = AutoPauseOverride{Mode: AutoPauseModeOff}
				case AutoPauseModeCustom:
					if !validateThresholdPercent(ov.FiveHourMaxUsedPercent) {
						ov.FiveHourMaxUsedPercent = nil
					}
					if !validateThresholdPercent(ov.WeeklyMaxUsedPercent) {
						ov.WeeklyMaxUsedPercent = nil
					}
					if !validateThresholdPercent(ov.MonthlyMaxUsedPercent) {
						ov.MonthlyMaxUsedPercent = nil
					}
					parsed[key] = AutoPauseOverride{
						Mode:                   AutoPauseModeCustom,
						FiveHourMaxUsedPercent: copyIntPtr(ov.FiveHourMaxUsedPercent),
						WeeklyMaxUsedPercent:   copyIntPtr(ov.WeeklyMaxUsedPercent),
						MonthlyMaxUsedPercent:  copyIntPtr(ov.MonthlyMaxUsedPercent),
					}
				}
			}
			if len(parsed) > 0 {
				settings.Overrides = parsed
			}
		}
	}
	return settings
}

// AutoPauseBreach captures the threshold breach that justifies pausing a credential.
type AutoPauseBreach struct {
	WindowID         string
	UsedPercent      float64
	ThresholdPercent int
	ResetAtMS        int64
	RecoverAtMS      int64
}

// classifyAutoPauseWindow decides whether a window is an account-wide 5-hour,
// weekly, or monthly limit that gates a credential's whole schedule.
//
// A window is named by the kind its provider declares, or by its ID for the providers
// that name the slot instead, and only a window with no declared kind falls back to its
// stated length: xAI's credit window and Meta's usage window report how long they are
// rather than a fixed kind, so a 5-hour, weekly, or monthly window there is still
// recognized. Everything else stays out -- a declared custom kind, a model-scoped quota,
// a model-group pool, or a daily bucket -- because reaching a threshold in those says
// nothing about the credential's whole schedule.
func classifyAutoPauseWindow(window QuotaWindow) (string, bool) {
	if window.Scope != "standard" || window.IsDisplayOnly {
		return "", false
	}
	switch window.ID {
	case "seven_day_oauth_apps", "seven_day_cowork":
		return "", false
	case "five_hour":
		return "five_hour", true
	case "weekly", "seven_day":
		return "weekly", true
	case "monthly":
		return "monthly", true
	}
	switch window.Kind {
	case "five_hour":
		return "five_hour", true
	case "weekly":
		return "weekly", true
	case "monthly":
		return "monthly", true
	}
	// A kind the provider declares is authoritative: Codex reports a primary window of
	// 16200 seconds as `custom_4.5h`, and reading that as the five-hour limit would pause a
	// credential on a window the provider says is not that limit.
	if window.Kind != "" {
		return "", false
	}
	if window.PeriodHours == nil {
		return "", false
	}
	// The same tolerances the window-kind classifiers use elsewhere: a stated length
	// is rounded to the period it names, a seven-day span may arrive either as a week
	// or as the 6-to-8-day billing span upstream reported, and a calendar month spans
	// 28 to 32 days (672 to 768 hours).
	switch hours := *window.PeriodHours; {
	case math.Abs(hours-5) < 1:
		return "five_hour", true
	case hours >= 144 && hours <= 192:
		return "weekly", true
	case hours >= 672 && hours <= 768:
		return "monthly", true
	default:
		return "", false
	}
}

func windowUsedPercent(window QuotaWindow) (float64, bool) {
	if window.UsedPercent != nil {
		v := *window.UsedPercent
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return clamp(v, 0, 100), true
	}
	if window.RemainingPercent != nil {
		v := *window.RemainingPercent
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return clamp(100-v, 0, 100), true
	}
	return 0, false
}

// EvaluateAutoPause checks whether any standard 5h/weekly/monthly window meets or exceeds
// its threshold AND has a valid future reset_at_ms. Multiple breached windows pick
// the latest reset_at_ms + AUTO_REFRESH_RESET_GRACE.
func EvaluateAutoPause(thresholds EffectiveAutoPauseThresholds, windows []QuotaWindow, nowMS int64) *AutoPauseBreach {
	if !thresholds.IsActive() || len(windows) == 0 {
		return nil
	}
	var best *AutoPauseBreach
	graceMS := AUTO_REFRESH_RESET_GRACE.Milliseconds()
	for _, window := range windows {
		windowKind, ok := classifyAutoPauseWindow(window)
		if !ok {
			continue
		}
		threshold, active := thresholds.ThresholdForWindow(windowKind)
		if !active {
			continue
		}
		used, ok := windowUsedPercent(window)
		if !ok || used < float64(threshold) {
			continue
		}
		if window.ResetAtMS == nil || *window.ResetAtMS <= nowMS {
			continue
		}
		resetAtMS := *window.ResetAtMS
		overage := used - float64(threshold)
		if best == nil ||
			resetAtMS > best.ResetAtMS ||
			(resetAtMS == best.ResetAtMS && overage > best.UsedPercent-float64(best.ThresholdPercent)) {
			recoverAtMS := int64(math.MaxInt64)
			if resetAtMS <= math.MaxInt64-graceMS {
				recoverAtMS = resetAtMS + graceMS
			}
			best = &AutoPauseBreach{
				WindowID:         windowKind,
				UsedPercent:      used,
				ThresholdPercent: threshold,
				ResetAtMS:        resetAtMS,
				RecoverAtMS:      recoverAtMS,
			}
		}
	}
	return best
}

// ShouldDirtyRefreshNearThreshold reports whether any standard 5h/weekly/monthly window is
// within AutoPauseNearThresholdMarginPercent of its configured pause threshold.
func ShouldDirtyRefreshNearThreshold(thresholds EffectiveAutoPauseThresholds, windows []QuotaWindow) bool {
	if !thresholds.IsActive() || len(windows) == 0 {
		return false
	}
	for _, window := range windows {
		windowKind, ok := classifyAutoPauseWindow(window)
		if !ok {
			continue
		}
		threshold, active := thresholds.ThresholdForWindow(windowKind)
		if !active {
			continue
		}
		used, ok := windowUsedPercent(window)
		if !ok {
			continue
		}
		if used >= float64(threshold-AutoPauseNearThresholdMarginPercent) {
			return true
		}
	}
	return false
}
