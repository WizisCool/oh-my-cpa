package usage

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"
)

// QuotaSignalWindow represents one account-level quota reading extracted from an
// upstream response header before diagnostic header truncation.
type QuotaSignalWindow struct {
	ID          string
	UsedPercent float64
	ResetAtMS   int64
}

// QuotaSignalSnapshot holds real-time account-level quota headers observed on a
// decoded usage event. It stays transient in memory and is never persisted on the row.
type QuotaSignalSnapshot struct {
	Provider string
	Windows  []QuotaSignalWindow
}

// ExtractQuotaSignal reads Codex or Claude account-level quota headers from the raw
// CPA response_headers payload prior to FilterResponseHeaders truncation.
func ExtractQuotaSignal(raw json.RawMessage, provider string, baseMS int64) *QuotaSignalSnapshot {
	headers := decodeRawResponseHeaderMap(raw)
	if len(headers) == 0 {
		return nil
	}

	var windows []QuotaSignalWindow
	detectedProvider := strings.ToLower(strings.TrimSpace(provider))

	if codexWindows := extractCodexHeaderWindows(headers, baseMS); len(codexWindows) > 0 {
		windows = append(windows, codexWindows...)
		if detectedProvider == "" {
			detectedProvider = "codex"
		}
	}
	if claudeWindows := extractClaudeHeaderWindows(headers, baseMS); len(claudeWindows) > 0 {
		windows = append(windows, claudeWindows...)
		if detectedProvider == "" {
			detectedProvider = "claude"
		}
	}
	if len(windows) == 0 {
		return nil
	}
	return &QuotaSignalSnapshot{
		Provider: detectedProvider,
		Windows:  windows,
	}
}

func decodeRawResponseHeaderMap(raw json.RawMessage) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	var object map[string]any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&object); err != nil || len(object) == 0 {
		return nil
	}
	out := make(map[string]string, len(object))
	for rawKey, rawVal := range object {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if key == "" {
			continue
		}
		if text := firstHeaderScalar(rawVal); text != "" {
			out[key] = text
		}
	}
	return out
}

func firstHeaderScalar(raw any) string {
	switch v := raw.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case []any:
		for _, item := range v {
			if s := firstHeaderScalar(item); s != "" {
				return s
			}
		}
		return ""
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	default:
		return ""
	}
}

func extractCodexHeaderWindows(headers map[string]string, baseMS int64) []QuotaSignalWindow {
	// Skip model-scoped sub-limits (such as Spark / codex_bengalfox / code_review)
	// so they never overwrite or trigger account-level 5h/weekly thresholds.
	if activeLimit := strings.TrimSpace(headers["x-codex-active-limit"]); activeLimit != "" && !strings.EqualFold(activeLimit, "codex") {
		return nil
	}

	var windows []QuotaSignalWindow
	if w, ok := parseCodexHeaderWindow(
		headers,
		baseMS,
		"five_hour",
		"x-codex-primary-used-percent",
		"x-codex-primary-reset-at",
		"x-codex-primary-reset-after-seconds",
		"x-codex-primary-window-minutes",
	); ok {
		windows = append(windows, w)
	}
	if w, ok := parseCodexHeaderWindow(
		headers,
		baseMS,
		"weekly",
		"x-codex-secondary-used-percent",
		"x-codex-secondary-reset-at",
		"x-codex-secondary-reset-after-seconds",
		"x-codex-secondary-window-minutes",
	); ok {
		windows = append(windows, w)
	}
	return windows
}

func parseCodexHeaderWindow(
	headers map[string]string,
	baseMS int64,
	defaultID string,
	usedKey string,
	resetAtKey string,
	resetAfterKey string,
	windowMinutesKey string,
) (QuotaSignalWindow, bool) {
	used, hasUsed := parseHeaderPercent(headers[usedKey], false)
	if !hasUsed {
		return QuotaSignalWindow{}, false
	}
	windowID := defaultID
	if rawMinutes := headers[windowMinutesKey]; rawMinutes != "" {
		minutes, ok := parseHeaderFloat(rawMinutes)
		if !ok || minutes <= 0 {
			return QuotaSignalWindow{}, false
		}
		switch {
		case minutes >= 270 && minutes <= 330:
			windowID = "five_hour"
		case minutes >= 9000 && minutes <= 11000:
			windowID = "weekly"
		default:
			return QuotaSignalWindow{}, false
		}
	}
	var resetAtMS int64
	if rawResetAt := headers[resetAtKey]; rawResetAt != "" {
		resetAtMS = parseHeaderInstantMS(rawResetAt)
	}
	if resetAtMS <= 0 && baseMS > 0 {
		if afterSec, ok := parseHeaderFloat(headers[resetAfterKey]); ok && afterSec > 0 {
			resetAtMS = baseMS + int64(math.Round(afterSec*1000))
		}
	}
	if resetAtMS <= 0 {
		return QuotaSignalWindow{}, false
	}
	return QuotaSignalWindow{
		ID:          windowID,
		UsedPercent: used,
		ResetAtMS:   resetAtMS,
	}, true
}

func extractClaudeHeaderWindows(headers map[string]string, _ int64) []QuotaSignalWindow {
	var windows []QuotaSignalWindow
	if w, ok := parseClaudeHeaderWindow(
		headers,
		"five_hour",
		"anthropic-ratelimit-unified-5h-utilization",
		"anthropic-ratelimit-unified-5h-reset",
	); ok {
		windows = append(windows, w)
	}
	if w, ok := parseClaudeHeaderWindow(
		headers,
		"weekly",
		"anthropic-ratelimit-unified-7d-utilization",
		"anthropic-ratelimit-unified-7d-reset",
	); ok {
		windows = append(windows, w)
	}
	return windows
}

func parseClaudeHeaderWindow(headers map[string]string, windowID, utilKey, resetKey string) (QuotaSignalWindow, bool) {
	used, hasUsed := parseHeaderPercent(headers[utilKey], true)
	if !hasUsed {
		return QuotaSignalWindow{}, false
	}
	resetAtMS := parseHeaderInstantMS(headers[resetKey])
	if resetAtMS <= 0 {
		return QuotaSignalWindow{}, false
	}
	return QuotaSignalWindow{
		ID:          windowID,
		UsedPercent: used,
		ResetAtMS:   resetAtMS,
	}, true
}

func parseHeaderFloat(raw string) (float64, bool) {
	trimmed := strings.TrimSpace(strings.TrimSuffix(raw, "%"))
	if trimmed == "" {
		return 0, false
	}
	val, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return 0, false
	}
	return val, true
}

func parseHeaderPercent(raw string, scaleUnitFraction bool) (float64, bool) {
	val, ok := parseHeaderFloat(raw)
	if !ok || val < 0 {
		return 0, false
	}
	if scaleUnitFraction {
		val *= 100
	}
	if val > 100 {
		val = 100
	}
	return val, true
}

// maxQuotaHeaderInstantMS bounds parsed epoch milliseconds (~year 33,658) so
// huge upstream header numbers cannot wrap float64->int64 or overflow grace adds.
const maxQuotaHeaderInstantMS = 1_000_000_000_000_000

func parseHeaderInstantMS(raw string) int64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "null") {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, trimmed); err == nil {
			ms := t.UnixMilli()
			if ms <= 0 || ms > maxQuotaHeaderInstantMS {
				return 0
			}
			return ms
		}
	}
	num, ok := parseHeaderFloat(trimmed)
	if !ok || num <= 0 {
		return 0
	}
	if num >= 1_000_000_000_000 {
		if num > maxQuotaHeaderInstantMS {
			return 0
		}
		return int64(math.Round(num))
	}
	if num >= 1_000_000_000 {
		ms := math.Round(num * 1000)
		if ms > maxQuotaHeaderInstantMS {
			return 0
		}
		return int64(ms)
	}
	return 0
}
