package quota

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

// GoogleUltraUsageURL is the official Google Generative Language v1alpha
// account-level endpoint for Google AI Ultra pooled monthly allowance reads.
const GoogleUltraUsageURL = "https://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota"

const (
	googleUltraMaxModelUsageIDLen = 160
	googleUltraMaxModelUsages     = 64
)

func defaultGoogleUltraPlan() *QuotaPlan {
	return &QuotaPlan{
		PlanType:  "google-ultra",
		PlanLabel: "Google AI Ultra",
		Tier:      "elite",
	}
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

// googleUltraUsedPercent derives used percentage from remaining without IEEE 754
// drift (e.g. 100 - 94.9 = 5.1 rather than 5.099999999999994) while preserving
// sub-hundredth positive remainders.
func googleUltraUsedPercent(remaining float64) float64 {
	used := math.Round((100-remaining)*1e6) / 1e6
	if used == 0 {
		return 0
	}
	return clamp(used, 0, 100)
}

func parseGoogleUltraOptionalString(raw json.RawMessage) string {
	if len(nonNullJSON(raw)) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return ""
	}
	return strings.TrimSpace(text)
}

func isValidGoogleUltraBreakdownModelID(model string) bool {
	if model == "" || len(model) > googleUltraMaxModelUsageIDLen {
		return false
	}
	for i := 0; i < len(model); i++ {
		if model[i] < 0x20 || model[i] == 0x7f {
			return false
		}
	}
	return true
}

func parseGoogleUltraModelUsagesJSON(raw json.RawMessage) []QuotaUsageShare {
	if len(raw) == 0 {
		return nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || len(entries) == 0 {
		return nil
	}
	shares := make([]QuotaUsageShare, 0, min(len(entries), googleUltraMaxModelUsages))
	for _, entry := range entries {
		if len(shares) >= googleUltraMaxModelUsages {
			break
		}
		var item struct {
			ModelID           json.RawMessage `json:"modelId"`
			ModelIDAlt        json.RawMessage `json:"model_id"`
			UsedPercentage    any             `json:"usedPercentage"`
			UsedPercentageAlt any             `json:"used_percentage"`
		}
		if err := json.Unmarshal(entry, &item); err != nil {
			continue
		}
		modelID := parseGoogleUltraOptionalString(item.ModelID)
		if modelID == "" {
			modelID = parseGoogleUltraOptionalString(item.ModelIDAlt)
		}
		if !isValidGoogleUltraBreakdownModelID(modelID) {
			continue
		}
		rawUsed := item.UsedPercentage
		if rawUsed == nil {
			rawUsed = item.UsedPercentageAlt
		}
		if rawUsed == nil {
			continue
		}
		pct, ok := toGoogleUltraPercent(rawUsed)
		if !ok || pct <= 0 {
			continue
		}
		shareVal := clamp(pct, 0, 100)
		shares = append(shares, QuotaUsageShare{
			Name:         modelID,
			SharePercent: &shareVal,
		})
	}
	if len(shares) == 0 {
		return nil
	}
	slices.SortFunc(shares, func(a, b QuotaUsageShare) int {
		if c := cmp.Compare(*b.SharePercent, *a.SharePercent); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return shares
}

// ParseGoogleUltraUsage decodes an account-level `GET /v1alpha:getUsagePerUserQuota`
// response into the shared Google AI Ultra monthly allowance window and optional
// per-model consumption share breakdown (`QuotaPlan.UsageBreakdown`).
//
// `modelUsages[].usedPercentage` reports each model's share of already-consumed
// quota, not an independent model limit, so it is attached to `UsageBreakdown`
// (and omitted when overall usage is 0%) rather than emitted as quota windows.
//
// When `remainingPercentage` is absent (e.g. `{}` or a partial response), this
// returns `(plan, nil, nil)` so the caller records an unpublished reading rather
// than fabricating exhaustion; only an explicit numeric `0` marks the pooled
// monthly allowance exhausted. Optional `resetTime` and `modelUsages` fields are
// decoded leniently so malformed optional metadata never drops a valid allowance
// reading. `PeriodHours` is left unset because upstream states a calendar reset
// instant, not a fixed cycle duration.
func ParseGoogleUltraUsage(raw []byte, nowMS int64) (*QuotaPlan, []QuotaWindow, error) {
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, "{") {
		return nil, nil, errors.New("invalid Google AI Ultra quota response")
	}
	var payload struct {
		RemainingPercentage    any             `json:"remainingPercentage"`
		RemainingPercentageAlt any             `json:"remaining_percentage"`
		ResetTime              json.RawMessage `json:"resetTime"`
		ResetTimeAlt           json.RawMessage `json:"reset_time"`
		ModelUsages            json.RawMessage `json:"modelUsages"`
		ModelUsagesAlt         json.RawMessage `json:"model_usages"`
		Error                  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, errors.New("invalid Google AI Ultra quota response")
	}
	if len(nonNullJSON(payload.Error)) > 0 {
		return nil, nil, errors.New("Google AI Ultra quota request failed")
	}

	rawRemaining := payload.RemainingPercentage
	if rawRemaining == nil {
		rawRemaining = payload.RemainingPercentageAlt
	}
	plan := defaultGoogleUltraPlan()
	if rawRemaining == nil {
		return plan, nil, nil
	}
	parsed, ok := toGoogleUltraPercent(rawRemaining)
	if !ok {
		return nil, nil, errors.New("invalid Google AI Ultra quota response")
	}
	remaining := clamp(parsed, 0, 100)
	used := googleUltraUsedPercent(remaining)

	resetRaw := parseGoogleUltraOptionalString(payload.ResetTime)
	if resetRaw == "" {
		resetRaw = parseGoogleUltraOptionalString(payload.ResetTimeAlt)
	}
	var resetAtMS *int64
	if resetRaw != "" {
		if ts, err := time.Parse(time.RFC3339Nano, resetRaw); err == nil {
			if ms := ts.UnixMilli(); ms > 0 {
				resetAtMS = &ms
			}
		}
	}

	if used > 0 {
		rawModels := nonNullJSON(payload.ModelUsages)
		if len(rawModels) == 0 {
			rawModels = nonNullJSON(payload.ModelUsagesAlt)
		}
		if breakdown := parseGoogleUltraModelUsagesJSON(rawModels); len(breakdown) > 0 {
			plan.UsageBreakdown = breakdown
		}
	}

	window := QuotaWindow{
		ID:               "monthly",
		Label:            "Monthly allowance",
		Kind:             "monthly",
		Scope:            "standard",
		UsedPercent:      &used,
		RemainingPercent: &remaining,
	}
	if resetAtMS != nil {
		window.ResetAtMS = resetAtMS
		window.ResetLabel = formatResetInstant(*resetAtMS, nowMS)
		window.ResetAccuracy = "exact"
	}

	return plan, []QuotaWindow{window}, nil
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

func (s *Service) fetchGoogleUltraQuota(ctx context.Context, file management.AuthFile, nowMS int64) (*QuotaPlan, []QuotaWindow, error) {
	if strings.TrimSpace(file.AuthIndex) == "" {
		return nil, nil, errors.New("google-ultra auth file missing auth_index")
	}

	clientVersion, err := s.resolveGoogleUltraClientVersion(ctx)
	if err != nil {
		return nil, nil, err
	}

	headers := management.WithQuotaCredential(map[string]string{
		"Accept":     "application/json",
		"User-Agent": clientVersion,
	})

	resp, err := s.SafeApiCall(ctx, file.AuthIndex, http.MethodGet, GoogleUltraUsageURL, headers, "")
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, err
		}
		var httpErr *management.HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode > 0 {
			return nil, nil, errors.New(googleUltraStatusError(httpErr.StatusCode))
		}
		return nil, nil, errors.New("Google AI Ultra quota request failed")
	}
	normBody, bErr := resp.NormalizedBody()
	if bErr != nil {
		return nil, nil, bErr
	}
	if signal := rateLimitOf(resp, s.now()); signal != nil {
		return nil, nil, &RateLimitedError{
			Signal:  *signal,
			Message: googleUltraStatusError(resp.StatusCode),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil, errors.New(googleUltraStatusError(resp.StatusCode))
	}
	return ParseGoogleUltraUsage(normBody, nowMS)
}
