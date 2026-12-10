package quota

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"time"
)

const (
	PriorityBoostDefaultWindowHours = 24
	PriorityBoostMinWindowHours     = 1
	// A window as long as the weekly period would keep every credential boosted.
	PriorityBoostMaxWindowHours = 72

	PriorityBoostDefaultDelta = 10
	PriorityBoostMinDelta     = 1
	PriorityBoostMaxDelta     = 1000
)

var ErrInvalidPriorityBoostSettings = errors.New("invalid_quota_priority_boost")

// PriorityBoostSettings is the `omc_quota_priority_boost` preference.
type PriorityBoostSettings struct {
	Enabled       bool `json:"enabled"`
	WindowHours   int  `json:"window_hours"`
	PriorityDelta int  `json:"priority_delta"`
}

func DefaultPriorityBoostSettings() PriorityBoostSettings {
	return PriorityBoostSettings{
		Enabled:       false,
		WindowHours:   PriorityBoostDefaultWindowHours,
		PriorityDelta: PriorityBoostDefaultDelta,
	}
}

func isValidPriorityBoostWindowHours(hours int) bool {
	return hours >= PriorityBoostMinWindowHours && hours <= PriorityBoostMaxWindowHours
}

func isValidPriorityBoostDelta(delta int) bool {
	return delta >= PriorityBoostMinDelta && delta <= PriorityBoostMaxDelta
}

// ParsePriorityBoostSettings validates a preference write; it rejects unknown fields,
// trailing JSON and out-of-range values with ErrInvalidPriorityBoostSettings.
func ParsePriorityBoostSettings(raw []byte) (PriorityBoostSettings, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return PriorityBoostSettings{}, ErrInvalidPriorityBoostSettings
	}
	var doc struct {
		Enabled       *bool `json:"enabled"`
		WindowHours   *int  `json:"window_hours"`
		PriorityDelta *int  `json:"priority_delta"`
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&doc); err != nil {
		return PriorityBoostSettings{}, ErrInvalidPriorityBoostSettings
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return PriorityBoostSettings{}, ErrInvalidPriorityBoostSettings
	}

	settings := DefaultPriorityBoostSettings()
	if doc.Enabled != nil {
		settings.Enabled = *doc.Enabled
	}
	if doc.WindowHours != nil {
		if !isValidPriorityBoostWindowHours(*doc.WindowHours) {
			return PriorityBoostSettings{}, ErrInvalidPriorityBoostSettings
		}
		settings.WindowHours = *doc.WindowHours
	}
	if doc.PriorityDelta != nil {
		if !isValidPriorityBoostDelta(*doc.PriorityDelta) {
			return PriorityBoostSettings{}, ErrInvalidPriorityBoostSettings
		}
		settings.PriorityDelta = *doc.PriorityDelta
	}
	return settings, nil
}

// ResolvePriorityBoostSettings reads a stored preference, replacing each missing or
// out-of-range field with its default.
func ResolvePriorityBoostSettings(raw string, isStored bool) PriorityBoostSettings {
	settings := DefaultPriorityBoostSettings()
	if !isStored || strings.TrimSpace(raw) == "" {
		return settings
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) != nil {
		return settings
	}
	var enabled bool
	if json.Unmarshal(fields["enabled"], &enabled) == nil {
		settings.Enabled = enabled
	}
	var hours int
	if json.Unmarshal(fields["window_hours"], &hours) == nil && isValidPriorityBoostWindowHours(hours) {
		settings.WindowHours = hours
	}
	var delta int
	if json.Unmarshal(fields["priority_delta"], &delta) == nil && isValidPriorityBoostDelta(delta) {
		settings.PriorityDelta = delta
	}
	return settings
}

// PriorityBoostResetAt returns the reset instant of the soonest account-wide weekly
// window that resets within settings.WindowHours and has a usage reading below 100%.
func PriorityBoostResetAt(settings PriorityBoostSettings, windows []QuotaWindow, nowMS int64) (int64, bool) {
	if !settings.Enabled {
		return 0, false
	}
	limitMS := (time.Duration(settings.WindowHours) * time.Hour).Milliseconds()
	var soonestResetAtMS int64
	found := false
	for _, window := range windows {
		if _, isWeekly := classifyAutoPauseWindow(window); !isWeekly || window.ResetAtMS == nil {
			continue
		}
		resetAtMS := *window.ResetAtMS
		if remainingMS := resetAtMS - nowMS; remainingMS <= 0 || remainingMS > limitMS {
			continue
		}
		if used, hasReading := windowUsedPercent(window); !hasReading || used >= 100 {
			continue
		}
		if !found || resetAtMS < soonestResetAtMS {
			soonestResetAtMS = resetAtMS
			found = true
		}
	}
	return soonestResetAtMS, found
}

// ComputeBoostedPriority adds delta to basePriority, clamped to CPA's int32 priority range.
func ComputeBoostedPriority(basePriority, delta int) int {
	sum := int64(basePriority) + int64(delta)
	return int(max(math.MinInt32, min(math.MaxInt32, sum)))
}
