package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

const (
	// GoogleUltraUsageURLPrefix is the official Google Generative Language v1alpha
	// endpoint prefix for Google AI Ultra per-user quota reads.
	GoogleUltraUsageURLPrefix = "https://generativelanguage.googleapis.com/v1alpha/models/"

	// GoogleUltraUsageURLSuffix is the exact custom method suffix permitted on
	// GoogleUltraUsageURLPrefix. Restricting both prefix and suffix prevents the
	// quota allowlist from admitting generation endpoints under the same host.
	GoogleUltraUsageURLSuffix = ":getUsagePerUserQuota"
)

// isValidGoogleUltraModelID verifies that model is a safe single-segment model
// identifier (`^[A-Za-z0-9._-]+$`, max 128 chars, excluding dot segments).
func isValidGoogleUltraModelID(model string) bool {
	if model == "" || len(model) > 128 || model == "." || model == ".." {
		return false
	}
	for i := 0; i < len(model); i++ {
		c := model[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

// GoogleUltraUsageURL constructs the per-user quota endpoint URL for a model id.
func GoogleUltraUsageURL(model string) string {
	return GoogleUltraUsageURLPrefix + strings.TrimSpace(model) + GoogleUltraUsageURLSuffix
}

// isAllowedGoogleUltraQuotaURL verifies that targetURL is strictly a Google AI
// Ultra `:getUsagePerUserQuota` read against a single safe model identifier.
func isAllowedGoogleUltraQuotaURL(parsed *url.URL, raw string) bool {
	if parsed == nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Host, "generativelanguage.googleapis.com") {
		return false
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.RawPath != "" {
		return false
	}
	if !strings.HasPrefix(raw, GoogleUltraUsageURLPrefix) || !strings.HasSuffix(raw, GoogleUltraUsageURLSuffix) {
		return false
	}
	model := strings.TrimSuffix(strings.TrimPrefix(raw, GoogleUltraUsageURLPrefix), GoogleUltraUsageURLSuffix)
	return isValidGoogleUltraModelID(model)
}

func defaultGoogleUltraPlan() *QuotaPlan {
	return &QuotaPlan{
		PlanType:  "google-ultra",
		PlanLabel: "Google AI Ultra",
		Tier:      "elite",
	}
}

type rawGoogleUltraQuotaItem struct {
	Type                   string `json:"type"`
	ResetTime              string `json:"resetTime"`
	ResetTimeAlt           string `json:"reset_time"`
	RemainingPercentage    any    `json:"remainingPercentage"`
	RemainingPercentageAlt any    `json:"remaining_percentage"`
	Total                  any    `json:"total"`
	Remaining              any    `json:"remaining"`
}

func toGoogleUltraPercent(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100 {
			return 0, false
		}
		return v, true
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 100 {
			return 0, false
		}
		return f, true
	case int:
		f := float64(v)
		if f < 0 || f > 100 {
			return 0, false
		}
		return f, true
	case int64:
		f := float64(v)
		if f < 0 || f > 100 {
			return 0, false
		}
		return f, true
	case json.Number:
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f > 100 {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

// ParseGoogleUltraModelUsage decodes a `:getUsagePerUserQuota` response body for
// one catalog model into per-model group QuotaWindow entries.
//
// Proto3 JSON omits scalar zeroes: an item carrying a valid non-empty `type`
// with `remainingPercentage` absent represents an exhausted bucket (0% remaining
// / 100% used). Missing/blank `type` or non-numeric / out-of-range percentages
// reject the payload instead of fabricating exhaustion. `PeriodHours` is left
// unset so cycle capacity and reset timelines never invent an unstated span.
func ParseGoogleUltraModelUsage(model string, raw []byte, nowMS int64) ([]QuotaWindow, error) {
	modelID := strings.TrimSpace(model)
	if !isValidGoogleUltraModelID(modelID) {
		return nil, errors.New("invalid Google AI Ultra model identifier")
	}
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, "{") {
		return nil, errors.New("invalid Google AI Ultra quota response")
	}
	var payload struct {
		QuotaItems    []rawGoogleUltraQuotaItem `json:"quotaItems"`
		QuotaItemsAlt []rawGoogleUltraQuotaItem `json:"quota_items"`
		Error         json.RawMessage           `json:"error"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, errors.New("invalid Google AI Ultra quota response")
	}
	if len(nonNullJSON(payload.Error)) > 0 {
		return nil, errors.New("Google AI Ultra quota request failed")
	}

	items := payload.QuotaItems
	if len(items) == 0 {
		items = payload.QuotaItemsAlt
	}
	if len(items) == 0 {
		return nil, nil
	}

	windows := make([]QuotaWindow, 0, len(items))
	seenCounts := make(map[string]int, len(items))

	for _, item := range items {
		itemType := strings.TrimSpace(item.Type)
		if itemType == "" {
			return nil, errors.New("invalid Google AI Ultra quota items")
		}
		resetRaw := strings.TrimSpace(item.ResetTime)
		if resetRaw == "" {
			resetRaw = strings.TrimSpace(item.ResetTimeAlt)
		}
		rawRemaining := item.RemainingPercentage
		if rawRemaining == nil {
			rawRemaining = item.RemainingPercentageAlt
		}

		var (
			limitVal     float64
			remCountVal  float64
			usedCountVal float64
			hasCounts    bool
		)
		if item.Total != nil {
			// Preserve optional int64 total/remaining counts (numbers or Proto3 int64 strings)
			// as native window amounts and compute remCountVal/limitVal directly when
			// remainingPercentage is absent so tiny positive remainders stay > 0.
			totalVal, totalOK := toFloat(item.Total)
			if !totalOK || math.IsNaN(totalVal) || math.IsInf(totalVal, 0) || totalVal <= 0 {
				return nil, errors.New("invalid Google AI Ultra quota items")
			}
			remVal := 0.0
			if item.Remaining != nil {
				parsedRem, remOK := toFloat(item.Remaining)
				if !remOK || math.IsNaN(parsedRem) || math.IsInf(parsedRem, 0) || parsedRem < 0 || parsedRem > totalVal {
					return nil, errors.New("invalid Google AI Ultra quota items")
				}
				remVal = parsedRem
			}
			limitVal = totalVal
			remCountVal = remVal
			usedCountVal = totalVal - remVal
			hasCounts = true
		}

		var remaining float64
		if rawRemaining != nil {
			parsed, ok := toGoogleUltraPercent(rawRemaining)
			if !ok {
				return nil, errors.New("invalid Google AI Ultra quota items")
			}
			remaining = clamp(parsed, 0, 100)
		} else if hasCounts {
			remaining = clamp((remCountVal/limitVal)*100, 0, 100)
		} else {
			// Proto3 JSON omits scalar zeroes; an item with a valid non-empty type
			// and omitted remainingPercentage represents 0% remaining.
			remaining = 0
		}
		used := clamp(100-remaining, 0, 100)

		baseID := fmt.Sprintf("google_ultra_%s_%s", modelID, strings.ToLower(itemType))
		seenCounts[baseID]++
		windowID := baseID
		if seenCounts[baseID] > 1 {
			windowID = fmt.Sprintf("%s_%d", baseID, seenCounts[baseID])
		}

		window := QuotaWindow{
			ID:               windowID,
			Label:            fmt.Sprintf("%s%s%s", modelID, quotaGroupLabelSeparator, itemType),
			Scope:            "group",
			Model:            modelID,
			ModelFamilies:    []string{modelID},
			UsedPercent:      &used,
			RemainingPercent: &remaining,
		}
		if hasCounts {
			limitCopy := limitVal
			usedCopy := usedCountVal
			window.Limit = &limitCopy
			window.Used = &usedCopy
		}
		if resetRaw != "" {
			if ts, err := time.Parse(time.RFC3339Nano, resetRaw); err == nil {
				if resetAtMS := ts.UnixMilli(); resetAtMS > 0 {
					window.ResetAtMS = &resetAtMS
					window.ResetLabel = formatResetInstant(resetAtMS, nowMS)
					window.ResetAccuracy = "exact"
				}
			}
		}

		windows = append(windows, window)
	}

	return windows, nil
}

// googleUltraStatusError returns a fixed, credential-safe diagnostic for
// non-2xx upstream quota responses without echoing free-form upstream bodies
// that could reflect opaque OAuth tokens into responses or stored refresh attempts.
func googleUltraStatusError(statusCode int) string {
	switch statusCode {
	case http.StatusUnauthorized:
		return "HTTP 401: Google AI Ultra authentication failed"
	case http.StatusForbidden:
		return "HTTP 403: Google AI Ultra access denied"
	case http.StatusTooManyRequests:
		return "HTTP 429: Google AI Ultra rate limited"
	case 0:
		return "Google AI Ultra quota request failed"
	default:
		return fmt.Sprintf("HTTP %d: Google AI Ultra quota request failed", statusCode)
	}
}

func isValidGoogleUltraHeaderValue(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f {
			return false
		}
	}
	return true
}

func normalizeGoogleUltraClientVersion(raw any) (string, error) {
	if raw == nil {
		return "", errors.New("google-ultra client-version is not configured; set oauth.providers.google-ultra.client-version")
	}
	var text string
	switch v := raw.(type) {
	case string:
		text = strings.TrimSpace(v)
	case json.Number:
		text = strings.TrimSpace(v.String())
	case bool:
		text = strconv.FormatBool(v)
	case int:
		text = strconv.Itoa(v)
	case int8:
		text = strconv.FormatInt(int64(v), 10)
	case int16:
		text = strconv.FormatInt(int64(v), 10)
	case int32:
		text = strconv.FormatInt(int64(v), 10)
	case int64:
		text = strconv.FormatInt(v, 10)
	case uint:
		text = strconv.FormatUint(uint64(v), 10)
	case uint8:
		text = strconv.FormatUint(uint64(v), 10)
	case uint16:
		text = strconv.FormatUint(uint64(v), 10)
	case uint32:
		text = strconv.FormatUint(uint64(v), 10)
	case uint64:
		text = strconv.FormatUint(v, 10)
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return "", errors.New("google-ultra client-version is invalid; update oauth.providers.google-ultra.client-version")
		}
		text = strconv.FormatFloat(f, 'f', -1, 32)
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return "", errors.New("google-ultra client-version is invalid; update oauth.providers.google-ultra.client-version")
		}
		text = strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return "", errors.New("google-ultra client-version is invalid; update oauth.providers.google-ultra.client-version")
	}
	if text == "" {
		return "", errors.New("google-ultra client-version is not configured; set oauth.providers.google-ultra.client-version")
	}
	if !isValidGoogleUltraHeaderValue(text) {
		return "", errors.New("google-ultra client-version is invalid; update oauth.providers.google-ultra.client-version")
	}
	return text, nil
}

func (s *Service) resolveGoogleUltraClientVersion(ctx context.Context) (string, error) {
	if s.client == nil {
		return "", errors.New("CPA client is not configured")
	}
	cfg, _, err := s.client.ConfigView(ctx)
	if err != nil {
		var httpErr *management.HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode > 0 {
			return "", fmt.Errorf("failed to read oauth.providers.google-ultra.client-version from CPA config (HTTP %d)", httpErr.StatusCode)
		}
		return "", errors.New("failed to read oauth.providers.google-ultra.client-version from CPA config")
	}
	raw, _ := management.ValueAt(cfg, []string{"oauth", "providers", "google-ultra", "client-version"})
	return normalizeGoogleUltraClientVersion(raw)
}

func (s *Service) resolveGoogleUltraProbeModels(ctx context.Context) ([]string, error) {
	if s.client == nil {
		return nil, errors.New("CPA client is not configured")
	}
	defs, _, err := s.client.OAuthChannelModelDefinitions(ctx, "google-ultra")
	if err != nil {
		var httpErr *management.HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode > 0 {
			return nil, fmt.Errorf("failed to load google-ultra model definitions (HTTP %d)", httpErr.StatusCode)
		}
		return nil, errors.New("failed to load google-ultra model definitions")
	}
	models := make([]string, 0, len(defs))
	seen := make(map[string]struct{}, len(defs))
	for _, def := range defs {
		id := strings.TrimSpace(def.ID)
		if !isValidGoogleUltraModelID(id) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	if len(models) == 0 {
		return nil, errors.New("no google-ultra models available for quota probe")
	}
	return models, nil
}

func (s *Service) fetchGoogleUltraQuota(ctx context.Context, file management.AuthFile, nowMS int64) (*QuotaPlan, []QuotaWindow, error) {
	if strings.TrimSpace(file.AuthIndex) == "" {
		return nil, nil, errors.New("google-ultra auth file missing auth_index")
	}

	clientVersion, err := s.resolveGoogleUltraClientVersion(ctx)
	if err != nil {
		return nil, nil, err
	}
	models, err := s.resolveGoogleUltraProbeModels(ctx)
	if err != nil {
		return nil, nil, err
	}

	headers := management.WithQuotaCredential(map[string]string{
		"Accept":            "application/json",
		"User-Agent":        clientVersion,
		"x-goog-api-client": clientVersion,
	})

	var (
		allWindows      []QuotaWindow
		unknownModels   []string
		sawEmptySuccess bool
		firstErr        error
		forbiddenErr    error
	)

	for _, model := range models {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, nil, ctxErr
		}
		targetURL := GoogleUltraUsageURL(model)
		resp, err := s.SafeApiCall(ctx, file.AuthIndex, http.MethodGet, targetURL, headers, "")
		if err != nil {
			if ctx.Err() != nil {
				return nil, nil, err
			}
			unknownModels = append(unknownModels, model)
			if firstErr == nil {
				var httpErr *management.HTTPError
				if errors.As(err, &httpErr) && httpErr.StatusCode > 0 {
					firstErr = errors.New(googleUltraStatusError(httpErr.StatusCode))
				} else {
					firstErr = errors.New("Google AI Ultra quota request failed")
				}
			}
			continue
		}
		normBody, bErr := resp.NormalizedBody()
		if bErr != nil {
			unknownModels = append(unknownModels, model)
			if firstErr == nil {
				firstErr = bErr
			}
			continue
		}
		if signal := rateLimitOf(resp, s.now()); signal != nil {
			return nil, nil, &RateLimitedError{
				Signal:  *signal,
				Message: googleUltraStatusError(resp.StatusCode),
			}
		}
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, nil, errors.New(googleUltraStatusError(resp.StatusCode))
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			modelWindows, parseErr := ParseGoogleUltraModelUsage(model, normBody, nowMS)
			if parseErr != nil {
				unknownModels = append(unknownModels, model)
				if firstErr == nil {
					firstErr = parseErr
				}
				continue
			}
			if len(modelWindows) > 0 {
				allWindows = append(allWindows, modelWindows...)
			} else {
				sawEmptySuccess = true
				unknownModels = append(unknownModels, model)
			}
			continue
		}

		unknownModels = append(unknownModels, model)
		errMsg := errors.New(googleUltraStatusError(resp.StatusCode))
		if resp.StatusCode == http.StatusForbidden && forbiddenErr == nil {
			forbiddenErr = errMsg
		}
		if firstErr == nil {
			firstErr = errMsg
		}
	}

	if len(allWindows) > 0 {
		// Preserve unreadable/unpopulated catalog models as unknown-remaining pools
		// so independent_pools never reports whole-credential exhaustion from
		// incomplete evidence when one model is 0% and another failed to read.
		for _, model := range unknownModels {
			allWindows = append(allWindows, QuotaWindow{
				ID:            fmt.Sprintf("google_ultra_%s_unknown", model),
				Label:         model,
				Scope:         "group",
				Model:         model,
				ModelFamilies: []string{model},
			})
		}
		return defaultGoogleUltraPlan(), allWindows, nil
	}
	if sawEmptySuccess && firstErr == nil {
		return defaultGoogleUltraPlan(), nil, nil
	}
	if forbiddenErr != nil {
		return nil, nil, forbiddenErr
	}
	if firstErr != nil {
		return nil, nil, firstErr
	}
	return nil, nil, errors.New("google-ultra quota endpoints unavailable")
}
