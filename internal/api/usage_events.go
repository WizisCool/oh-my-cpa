package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
	"github.com/oh-my-cpa/oh-my-cpa/internal/repository"
	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

// usageEventResponse trims a stored row into what the browser needs.
//
// The detail table keeps client IP, forwarded-for and the full endpoint for
// operator diagnosis; list payloads still never carry those. The user agent is
// the one network field the list does expose: it is stored already reduced to a
// short redacted product label (security.MinimizeUserAgent on the persistence
// path), so it names the calling client without carrying the raw header.
type usageEventResponse struct {
	AccountingStatus string                 `json:"accounting_status"`
	Accounting       *usage.TokenAccounting `json:"token_accounting,omitempty"`
	ID               int64                  `json:"id"`
	EventKey         string                 `json:"event_key"`
	RequestID        string                 `json:"request_id,omitempty"`
	TimestampMS      int64                  `json:"timestamp_ms"`
	Provider         string                 `json:"provider"`
	Endpoint         string                 `json:"endpoint,omitempty"`
	ExecutorType     string                 `json:"executor_type,omitempty"`
	AuthType         string                 `json:"auth_type,omitempty"`
	AuthIndex        string                 `json:"auth_index,omitempty"`
	// AccountID is the optional operator-configured API-key account-id
	// propagated by CPA v8.1.34+. Empty for records written before v8.1.34 or
	// credentials without an account-id.
	AccountID     string `json:"account_id,omitempty"`
	APIGroupKey   string `json:"api_group_key,omitempty"`
	APIGroupLabel string `json:"api_group_label,omitempty"`
	// APIKeyAlias is the operator-assigned name for the caller key, resolved
	// server-side from the fingerprint in APIGroupKey. It is a display label
	// only: APIGroupKey stays the filter identity, so renaming a key never
	// changes what a saved filter or a drill-down link selects. Empty when the
	// key has not been named.
	APIKeyAlias string `json:"api_key_alias,omitempty"`
	// APIKeyMask is the display-only label for the caller key. The request
	// record keeps only a fingerprint, so records ingested before the mask
	// column existed omit it.
	APIKeyMask string `json:"api_key_mask,omitempty"`
	// ProviderKeyMask is the display-only mask of the upstream credential that
	// answered the request, resolved at read time from the credential lists CPA
	// currently reports (see usage_provider_key_masks.go). It is empty whenever
	// the credential cannot be identified - a rotated or deleted key, an
	// unclaimed or ambiguously claimed index, an OAuth credential, or a gateway
	// that could not be read - in which case the console prints nothing rather
	// than a guess. A provider that is merely switched off is not one of those
	// cases: its current state does not change which key answered.
	ProviderKeyMask           string `json:"provider_key_mask,omitempty"`
	Source                    string `json:"source,omitempty"`
	UserAgent                 string `json:"user_agent,omitempty"`
	ClientAgent               string `json:"client_agent,omitempty"`
	ClientAgentCategory       string `json:"client_agent_category,omitempty" enums:"agent,sdk,unknown"` // the glyph for a client without brand artwork
	Model                     string `json:"model"`
	ModelAlias                string `json:"model_alias,omitempty"`
	ReasoningEffort           string `json:"reasoning_effort,omitempty"`
	ServiceTier               string `json:"service_tier,omitempty"`
	EffectiveServiceTier      string `json:"effective_service_tier,omitempty"`
	ResponseServiceTier       string `json:"response_service_tier,omitempty"`
	ResolvedServiceTier       string `json:"resolved_service_tier,omitempty"`
	ResolvedServiceTierSource string `json:"resolved_service_tier_source,omitempty"`
	// ResponseModel is the model the upstream reported having served. Absent
	// when it reported none, which is not a claim that the request's model ran.
	ResponseModel    string `json:"response_model,omitempty"`
	ModelSubstituted bool   `json:"model_substituted,omitempty"`
	Failed           bool   `json:"failed"`
	// FailStatusCode is the HTTP status a failed request ended with; absent when
	// CPA reported none. The error body stays on the single-record view.
	FailStatusCode int    `json:"fail_status_code,omitempty"`
	Generate       bool   `json:"generate"`
	Stream         *bool  `json:"stream,omitempty"`
	LatencyMS      int64  `json:"latency_ms"`
	TTFTMS         *int64 `json:"ttft_ms,omitempty"`
	Tokens         struct {
		Input         int64 `json:"input"`
		Output        int64 `json:"output"`
		Reasoning     int64 `json:"reasoning"`
		Cached        int64 `json:"cached"`
		CacheRead     int64 `json:"cache_read"`
		CacheCreation int64 `json:"cache_creation"`
		Total         int64 `json:"total"`
	} `json:"tokens"`
	ResourceID     *string              `json:"resource_id,omitempty"`
	ResourceName   *string              `json:"resource_name,omitempty"`
	HasRequestLog  bool                 `json:"has_request_log"`
	CostUSD        *float64             `json:"cost_usd,omitempty"`
	PluginUsage    *pluginUsageResponse `json:"plugin_usage,omitempty"`
	PricingStatus  string               `json:"pricing_status"`
	PriceVersionID *int64               `json:"price_version_id,omitempty"`
}

// pluginUsageResponse is the primary meter of a supported execution. A missing
// value means CPA did not report it; it is distinct from an observed zero.
type pluginUsageResponse struct {
	PluginID string   `json:"plugin_id"`
	Name     string   `json:"name"`
	Unit     string   `json:"unit"`
	Value    *float64 `json:"value,omitempty"`
}

func projectUsageEvent(row repository.UsageEventRow) usageEventResponse {
	var item usageEventResponse
	item.Accounting = row.Accounting
	item.AccountingStatus = "legacy"
	if row.Accounting != nil {
		item.AccountingStatus = row.Accounting.Status
	}
	item.ID = row.ID
	item.EventKey = row.EventKey
	item.RequestID = row.RequestID
	item.TimestampMS = row.TimestampMS
	item.Provider = row.Provider
	item.ExecutorType = row.ExecutorType
	item.AuthType = row.AuthType
	item.AuthIndex = row.AuthIndex
	item.AccountID = row.AccountID
	item.APIGroupKey = row.APIGroupKey
	item.APIGroupLabel = row.APIGroupLabel
	// Legacy rows carry the old filler; the console only ever shows the current
	// one, so the conversion happens once, here, rather than in the UI.
	item.APIKeyMask = security.NormalizeMask(row.APIKeyMask)
	item.Source = row.Source
	if row.UserAgent != nil {
		item.UserAgent = *row.UserAgent
	}
	item.ClientAgent = row.ClientAgent
	if row.ClientAgent != "" {
		item.ClientAgentCategory = string(usage.ClientAgentCategoryForID(row.ClientAgent))
	}
	item.Model = row.Model
	item.ReasoningEffort = row.ReasoningEffort
	item.ServiceTier = row.ServiceTier
	item.EffectiveServiceTier = row.EffectiveServiceTier
	item.ResponseServiceTier = row.ResponseServiceTier
	item.ResolvedServiceTier, item.ResolvedServiceTierSource = pricing.ResolveServiceTier(row.Provider, row.ExecutorType, row.ResponseServiceTier, row.ServiceTier, row.EffectiveServiceTier)
	item.ResponseModel = row.ResponseModel
	item.ModelSubstituted = row.ModelSubstituted
	item.Failed = row.Failed
	item.FailStatusCode = row.FailStatusCode
	item.Generate = row.Generate
	item.Stream = row.Stream
	item.LatencyMS = row.LatencyMS
	item.TTFTMS = row.TTFTMS
	item.ResourceID = row.ResourceID
	item.ResourceName = row.ResourceName
	item.HasRequestLog = row.HasRequestLog
	item.CostUSD = row.CostUSD
	if p := row.PluginUsage; p != nil {
		item.PluginUsage = &pluginUsageResponse{PluginID: p.PluginID, Name: p.Measurement.Name, Unit: p.Measurement.Unit, Value: p.Measurement.Value}
	}
	item.PricingStatus = row.PricingStatus
	item.PriceVersionID = row.PriceVersionID
	item.Tokens = usageEventTokens(row)
	if row.ModelAlias != nil {
		item.ModelAlias = *row.ModelAlias
	}
	// The endpoint can embed a base URL the operator considers private, so it is
	// only surfaced on the single-record view.
	return item
}

func usageEventTokens(row repository.UsageEventRow) (tokens struct {
	Input         int64 `json:"input"`
	Output        int64 `json:"output"`
	Reasoning     int64 `json:"reasoning"`
	Cached        int64 `json:"cached"`
	CacheRead     int64 `json:"cache_read"`
	CacheCreation int64 `json:"cache_creation"`
	Total         int64 `json:"total"`
}) {
	tokens.Input = row.Tokens.InputTokens
	tokens.Output = row.Tokens.OutputTokens
	tokens.Reasoning = row.Tokens.ReasoningTokens
	tokens.Cached = row.Tokens.CachedTokens
	tokens.CacheRead = row.Tokens.CacheReadTokens
	tokens.CacheCreation = row.Tokens.CacheCreationTokens
	tokens.Total = row.Tokens.TotalTokens
	return tokens
}

// maxUsageFilterParamLength bounds one filter value. Every column the console
// filters on is stored bounded (the widest is 256 characters), so a longer term
// cannot match anything and is refused rather than silently returning nothing.
const maxUsageFilterParamLength = 256

// usageEventMultiParams reads one repeated query parameter into a bounded list.
//
// Repeated parameters are the multi-select wire format: `?model=a&model=b` means
// "a or b", and a single occurrence keeps working so dashboard drill-down links
// written before multi-select existed are unchanged. Values are never split on a
// comma: a comma is a legal character in a model name, a source label and a
// caller mask, so splitting would corrupt the very values being filtered on.
func usageEventMultiParams(query url.Values, key string) ([]string, error) {
	raw := query[key]
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) > repository.MaxUsageEventFilterValues {
		return nil, fmt.Errorf("%s accepts at most %d values", key, repository.MaxUsageEventFilterValues)
	}
	values := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, value := range raw {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if utf8.RuneCountInString(trimmed) > maxUsageFilterParamLength {
			return nil, fmt.Errorf("%s values must be at most %d characters", key, maxUsageFilterParamLength)
		}
		if _, duplicate := seen[trimmed]; duplicate {
			continue
		}
		seen[trimmed] = struct{}{}
		values = append(values, trimmed)
	}
	return values, nil
}

// usageEventTextParam reads one optional substring filter.
func usageEventTextParam(query url.Values, key string) (string, error) {
	values, err := usageEventMultiParams(query, key)
	if err != nil {
		return "", err
	}
	if len(values) == 0 {
		return "", nil
	}
	if len(values) > 1 {
		return "", fmt.Errorf("%s accepts a single value", key)
	}
	return values[0], nil
}

// usageEventBoundParam reads one inclusive numeric bound. A present-but-empty
// parameter (`?min_latency=`) clears the bound, which is what the console emits
// when the operator empties a range field, so it is not an error.
func usageEventBoundParam(query url.Values, key string) (*int64, error) {
	raw, present := query[key]
	if !present {
		return nil, nil
	}
	trimmed := strings.TrimSpace(raw[len(raw)-1])
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%s must be an integer", key)
	}
	if parsed < 0 {
		return nil, fmt.Errorf("%s cannot be negative", key)
	}
	return &parsed, nil
}

// usageEventCostBoundParam converts a decimal USD bound into the nanos the cost
// column is stored in. The digits are scaled in string form rather than through
// float64 so the conversion is exact: a bound of 0.1 must not land one nano
// below the value it was meant to include.
func usageEventCostBoundParam(query url.Values, key string) (*int64, error) {
	raw, present := query[key]
	if !present {
		return nil, nil
	}
	trimmed := strings.TrimSpace(raw[len(raw)-1])
	if trimmed == "" {
		return nil, nil
	}
	nanos, err := parseUSDAmountNanos(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%s %s", key, err.Error())
	}
	return &nanos, nil
}

// parseUSDAmountNanos converts a non-negative decimal dollar amount of at most
// nine fractional digits into integer nanos.
//
// Precision is refused rather than rounded. A bound of 0.0000001 USD is a real
// constraint that this column cannot express, and rounding it to zero would turn
// "cost at most a tenth of a nano-dollar" into "cost at most nothing" - a
// silently wrong answer in place of a validation error.
func parseUSDAmountNanos(value string) (int64, error) {
	whole, fraction, hasPoint := strings.Cut(value, ".")
	if whole == "" && !hasPoint {
		return 0, errors.New("must be a non-negative decimal amount")
	}
	// At least one digit is required somewhere: "." and "" both parse as zero on
	// their own, and neither is an amount the operator typed on purpose.
	if strings.IndexFunc(whole+fraction, func(r rune) bool { return r >= '0' && r <= '9' }) < 0 {
		return 0, errors.New("must be a non-negative decimal amount")
	}
	for _, digit := range whole + fraction {
		if digit < '0' || digit > '9' {
			return 0, errors.New("must be a non-negative decimal amount")
		}
	}
	if len(fraction) > 9 {
		return 0, errors.New("supports at most nine decimal places")
	}
	if whole == "" {
		whole = "0"
	}
	// Leading zeros are dropped after scaling, where the only zeros in play are
	// padding: trimming the whole part earlier would move the decimal point.
	digits := strings.TrimLeft(whole+fraction+strings.Repeat("0", 9-len(fraction)), "0")
	if digits == "" {
		return 0, nil
	}
	nanos, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, errors.New("is out of range")
	}
	return nanos, nil
}

// usageEventRangeValid rejects a range whose ends cross, which no record can
// satisfy. Accepting it would present an empty list as a data problem.
func usageEventRangeValid(key string, min, max *int64) error {
	if min == nil || max == nil {
		return nil
	}
	if *min > *max {
		return fmt.Errorf("%s must not be greater than %s", key+"_min", key+"_max")
	}
	return nil
}

// usageEventFilterFromRequest translates the console's query string into the
// shared filter vocabulary. Every failure is the caller's: an unparsable bound,
// an unknown enum or a reversed range is a malformed request, not a server
// fault, so the messages are written to be shown next to the field.
func usageEventFilterFromRequest(request *http.Request, window dashboardWindow) (repository.UsageEventFilter, error) {
	query := request.URL.Query()
	filter := repository.UsageEventFilter{
		InstanceID:      defaultInstanceID(),
		FromMS:          window.FromMS,
		ToMS:            window.ToMS,
		Result:          strings.ToLower(strings.TrimSpace(query.Get("result"))),
		CostState:       strings.ToLower(strings.TrimSpace(query.Get("cost"))),
		ServedModel:     strings.ToLower(strings.TrimSpace(query.Get("served"))),
		Transport:       strings.ToLower(strings.TrimSpace(query.Get("transport"))),
		FailureCategory: strings.ToLower(strings.TrimSpace(query.Get("failure"))),
		Cursor:          query.Get("cursor"),
	}
	multi := []struct {
		key    string
		target *[]string
	}{
		{"model", &filter.Models},
		{"response_model", &filter.ResponseModels},
		{"model_alias", &filter.ModelAliases},
		{"provider", &filter.Providers},
		{"api_key", &filter.APIGroupKeys},
		{"auth_index", &filter.AuthIndexes},
		{"account_id", &filter.AccountIDs},
		{"source", &filter.Sources},
		{"auth_type", &filter.AuthTypes},
		{"executor", &filter.ExecutorTypes},
		{"reasoning", &filter.ReasoningEfforts},
		{"service_tier", &filter.ServiceTiers},
		{"resolved_service_tier", &filter.ResolvedServiceTiers},
		{"client_agent", &filter.ClientAgents},
	}
	for _, dimension := range multi {
		values, err := usageEventMultiParams(query, dimension.key)
		if err != nil {
			return filter, err
		}
		*dimension.target = values
	}

	text := []struct {
		key    string
		target *string
	}{
		{"q", &filter.Search},
		{"endpoint", &filter.Endpoint},
		{"ua", &filter.UserAgent},
		{"request_id", &filter.RequestID},
	}
	for _, entry := range text {
		value, err := usageEventTextParam(query, entry.key)
		if err != nil {
			return filter, err
		}
		*entry.target = value
	}

	// One parameter carries the field and the pattern as `field:pattern`, so a
	// pattern can never be applied to a field it was not written for by a link
	// that lost half of a pair. It is read whole: it is not a list to be split or
	// deduplicated, and everything after the first colon is the pattern.
	if patterns := query["regex"]; len(patterns) > 1 {
		return filter, errors.New("regex accepts a single value")
	}
	if raw := query.Get("regex"); raw != "" {
		field, pattern, isPair := strings.Cut(raw, ":")
		if !isPair || pattern == "" {
			return filter, errors.New("regex must be field:pattern")
		}
		filter.RegexField, filter.RegexPattern = strings.ToLower(strings.TrimSpace(field)), pattern
		if err := repository.ValidateUsageRegex(filter.RegexField, filter.RegexPattern); err != nil {
			return filter, errors.New(strings.TrimPrefix(err.Error(), repository.ErrUsageFilterInvalid.Error()+": "))
		}
	}

	numeric := []struct {
		key    string
		target **int64
	}{
		{"latency_min", &filter.MinLatencyMS},
		{"latency_max", &filter.MaxLatencyMS},
		{"tokens_min", &filter.MinTokens},
		{"tokens_max", &filter.MaxTokens},
	}
	for _, entry := range numeric {
		value, err := usageEventBoundParam(query, entry.key)
		if err != nil {
			return filter, err
		}
		*entry.target = value
	}
	for _, entry := range []struct {
		key    string
		target **int64
	}{
		{"cost_min", &filter.MinCostNanos},
		{"cost_max", &filter.MaxCostNanos},
	} {
		value, err := usageEventCostBoundParam(query, entry.key)
		if err != nil {
			return filter, err
		}
		*entry.target = value
	}

	if err := usageEventRangeValid("latency", filter.MinLatencyMS, filter.MaxLatencyMS); err != nil {
		return filter, err
	}
	if err := usageEventRangeValid("tokens", filter.MinTokens, filter.MaxTokens); err != nil {
		return filter, err
	}
	if err := usageEventRangeValid("cost", filter.MinCostNanos, filter.MaxCostNanos); err != nil {
		return filter, err
	}
	if rawLimit := strings.TrimSpace(query.Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 {
			return filter, errors.New("limit must be a positive integer")
		}
		filter.Limit = parsed
	}
	return filter, nil
}

// UsageEventListResponseDTO returns paginated usage request records within a window.
type UsageEventListResponseDTO struct {
	Window       dashboardWindow      `json:"window"`
	Items        []usageEventResponse `json:"items"`
	NextCursor   string               `json:"next_cursor"`
	HasMore      bool                 `json:"has_more"`
	Limit        int                  `json:"limit"`
	ArrivedCount int64                `json:"arrived_count"`
}

// UsageEventDetailDTO documents the single-record detail projection returned by GET /v1/usage/events/{id}.
type UsageEventDetailDTO struct {
	usageEventResponse
	FailBody        string                 `json:"fail_body"`
	ResponseHeaders []usage.ResponseHeader `json:"response_headers"`
	AccessProvider  string                 `json:"access_provider"`
	IsNativeKey     bool                   `json:"is_native_key"`
	// ClientIP is the address that names the caller, not the peer that delivered the
	// request: it is the address CPA resolved from the forwarded headers when it
	// publishes one, and otherwise the stored peer, except that a record holding only
	// the tunnel connector's loopback is read as the last valid hop of an untruncated
	// forwarded chain (see usage.ClientAddress).
	ClientIP        string                          `json:"client_ip"`
	XForwardedFor   string                          `json:"x_forwarded_for"`
	FailCode        string                          `json:"fail_code,omitempty"`
	StructuredUsage *structuredUsageDetailsResponse `json:"structured_usage,omitempty"`
	// UpstreamEndpoint, UpstreamOrigin and UpstreamTransport hold CPA's last
	// observed safe upstream hop for this attempt. Absent means no safe target
	// was observed (older CPA or rejected target), never the configured base URL.
	UpstreamEndpoint  string `json:"upstream_endpoint,omitempty"`
	UpstreamOrigin    string `json:"upstream_origin,omitempty"`
	UpstreamTransport string `json:"upstream_transport,omitempty" enums:"http,websocket,websocket_relay"`
}

// UsageEventDetailResponseDTO wraps a single usage event detail, correlated errors, and cost breakdown.
type UsageEventDetailResponseDTO struct {
	Event         UsageEventDetailDTO              `json:"event"`
	RelatedErrors []repository.ErrorEventRow       `json:"related_errors,omitempty"`
	CostBreakdown *repository.RequestCostBreakdown `json:"cost_breakdown,omitempty"`
	PartialErrors []string                         `json:"partial_errors,omitempty"`
}

// UsageFacetsResponseDTO returns available filter facets over a dashboard time window.
type UsageFacetsResponseDTO struct {
	Window dashboardWindow        `json:"window"`
	Facets repository.UsageFacets `json:"facets"`
}

// listUsageEvents serves the shared request-record query used by the detail
// table, drill-downs and (later) ranking and export.
//
// @Summary Query usage request events
// @Description List usage request records with keyset cursor pagination and multi-dimensional filtering.
// @Tags Usage
// @Produce json
// @Security CookieAuth
// @Param preset query string false "Time range preset"
// @Param from query integer false "Custom window start timestamp in Unix milliseconds"
// @Param to query integer false "Custom window end timestamp in Unix milliseconds"
// @Param result query string false "Result filter" Enums(all, success, failed)
// @Param cost query string false "Cost state filter" Enums(priced, unpriced)
// @Param served query string false "Served model filter" Enums(substituted, matched)
// @Param transport query string false "Transport filter" Enums(websocket, sse, http)
// @Param failure query string false "Failure category filter" Enums(rate_limited_429, upstream_5xx, stream_truncated, force_cooldown, other_failures)
// @Param cursor query string false "Keyset pagination cursor"
// @Param since query integer false "Record ID boundary for arrived_count"
// @Param limit query integer false "Page size"
// @Param q query string false "Search text"
// @Param model query []string false "Upstream model filters" collectionFormat(multi)
// @Param response_model query []string false "Upstream served model filters" collectionFormat(multi)
// @Param model_alias query []string false "Call point filters" collectionFormat(multi)
// @Param provider query []string false "Provider filters" collectionFormat(multi)
// @Param api_key query []string false "Client API key fingerprint filters" collectionFormat(multi)
// @Param auth_index query []string false "Credential auth_index filters" collectionFormat(multi)
// @Param account_id query []string false "Configured API-key account ID filters" collectionFormat(multi)
// @Param client_agent query []string false "Normalized client agent or SDK family filters" collectionFormat(multi)
// @Success 200 {object} UsageEventListResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/usage/events [get]
func (h *Handler) listUsageEvents(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	if h.repo == nil {
		writeError(writer, http.StatusServiceUnavailable, "database is unavailable")
		return
	}
	window, windowErr := dashboardWindowFromRequest(request, time.Now().UTC())
	if windowErr != "" {
		writeError(writer, http.StatusBadRequest, windowErr)
		return
	}
	filter, filterErr := usageEventFilterFromRequest(request, window)
	if filterErr != nil {
		writeError(writer, http.StatusBadRequest, filterErr.Error())
		return
	}
	if !validEventResult(filter.Result) {
		writeError(writer, http.StatusBadRequest, "result must be one of all, success or failed")
		return
	}
	if !validCostState(filter.CostState) {
		writeError(writer, http.StatusBadRequest, "cost must be one of priced or unpriced")
		return
	}
	if !validServedModel(filter.ServedModel) {
		writeError(writer, http.StatusBadRequest, "served must be one of substituted or matched")
		return
	}
	if !validTransport(filter.Transport) {
		writeError(writer, http.StatusBadRequest, "transport must be one of websocket, sse or http")
		return
	}
	if !validFailureCategory(filter.FailureCategory) {
		writeError(writer, http.StatusBadRequest, "failure must be one of rate_limited_429, upstream_5xx, stream_truncated, force_cooldown or other_failures")
		return
	}
	if err := repository.ValidUsageCursor(filter.Cursor); err != nil {
		writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	// `since` asks only for a count of what has been recorded past the reader's
	// own boundary (a row id, not a timestamp). It is optional, and an
	// unparseable value is refused rather than ignored: silently dropping it would
	// report "nothing new" forever.
	if rawSince := strings.TrimSpace(request.URL.Query().Get("since")); rawSince != "" {
		since, parseErr := strconv.ParseInt(rawSince, 10, 64)
		if parseErr != nil || since < 0 {
			writeError(writer, http.StatusBadRequest, "since must be a non-negative record id")
			return
		}
		filter.SinceID = since
	}
	if h.repo != nil && (len(filter.APIGroupKeys) > 0 || len(filter.Models) > 0 || len(filter.ResponseModels) > 0 ||
		len(filter.ModelAliases) > 0 || len(filter.Providers) > 0 || len(filter.AuthIndexes) > 0 || len(filter.ClientAgents) > 0) {
		dimFilters := map[repository.UsageDimension][]string{
			repository.UsageDimensionKey:           filter.APIGroupKeys,
			repository.UsageDimensionModel:         filter.Models,
			repository.UsageDimensionResponseModel: filter.ResponseModels,
			repository.UsageDimensionCallPoint:     filter.ModelAliases,
			repository.UsageDimensionProvider:      filter.Providers,
			repository.UsageDimensionCredential:    filter.AuthIndexes,
		}
		resolvedAgents, err := h.repo.ResolveTrendsDimensionFilters(request.Context(), filter.InstanceID, filter.FromMS, filter.ToMS, dimFilters, filter.ClientAgents)
		if err != nil {
			h.writeUsageQueryError(writer, err)
			return
		}
		filter.APIGroupKeys = dimFilters[repository.UsageDimensionKey]
		filter.Models = dimFilters[repository.UsageDimensionModel]
		filter.ResponseModels = dimFilters[repository.UsageDimensionResponseModel]
		filter.ModelAliases = dimFilters[repository.UsageDimensionCallPoint]
		filter.Providers = dimFilters[repository.UsageDimensionProvider]
		filter.AuthIndexes = dimFilters[repository.UsageDimensionCredential]
		filter.ClientAgents = resolvedAgents
	}
	page, err := h.repo.ListUsageEventsWithPluginUsage(request.Context(), filter)
	if err != nil {
		// A filter the repository refuses is still a malformed request. Its own
		// message names internal columns, so the response stays generic.
		if errors.Is(err, repository.ErrUsageFilterInvalid) {
			writeError(writer, http.StatusBadRequest, "invalid usage event filter")
			return
		}
		// A cursor from before the list was ordered by request time can name a row
		// that no longer exists, and its timestamp is unrecoverable. Conflict tells
		// the console to drop its cursor and reload the first page; serving a page
		// from an unknown position would be worse than an error.
		if errors.Is(err, repository.ErrUsageCursorStale) {
			writeJSON(writer, http.StatusConflict, map[string]any{
				"error": "the pagination cursor is no longer valid; reload the first page",
				"code":  "cursor_stale",
			})
			return
		}
		h.writeUsageQueryError(writer, err)
		return
	}

	items := make([]usageEventResponse, 0, len(page.Items))
	for _, row := range page.Items {
		items = append(items, projectUsageEvent(row))
	}
	h.attachClientKeyAliases(request, items)
	// Which provider key answered is resolved after projection, like the caller key
	// alias, because it is a read-time label over credentials CPA currently holds
	// rather than a fact stored with the record.
	h.attachProviderKeyMasks(request, items)
	writeJSON(writer, http.StatusOK, UsageEventListResponseDTO{
		Window:       window,
		Items:        items,
		NextCursor:   page.NextCursor,
		HasMore:      page.HasMore,
		Limit:        page.Limit,
		ArrivedCount: page.ArrivedCount,
	})
}

// attachClientKeyAliases fills in the operator-assigned name for every caller key
// on the page, in one batched lookup.
//
// One query per record would add a round trip per row for what is only a label,
// so the distinct fingerprints of the page are resolved together. The lookup is
// best effort: a failure leaves `api_key_alias` empty and the console falls back
// to the mask, because losing a cosmetic name must not fail the request list
// itself. Aliases are Oh My CPA metadata and never carry key material, so nothing
// sensitive is read or returned here.
func (h *Handler) attachClientKeyAliases(request *http.Request, items []usageEventResponse) {
	if h.repo == nil || len(items) == 0 {
		return
	}
	fingerprints := make([]string, 0, len(items))
	for _, item := range items {
		// Only client-key callers can have an alias. A provider or endpoint
		// fallback identity is not a key, so looking it up would be meaningless.
		if item.APIGroupLabel == "api_key" && item.APIGroupKey != "" {
			fingerprints = append(fingerprints, item.APIGroupKey)
		}
	}
	if len(fingerprints) == 0 {
		return
	}
	aliases, err := h.repo.ClientKeyAliasesFor(request.Context(), defaultInstanceID(), fingerprints)
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("client key alias resolution failed", "error", err.Error())
		}
		return
	}
	for index := range items {
		if items[index].APIGroupLabel != "api_key" {
			continue
		}
		if alias, ok := aliases[items[index].APIGroupKey]; ok {
			items[index].APIKeyAlias = alias
		}
	}
}

// getUsageEvent returns one record plus the credential errors that happened
// around it, which is what makes a failed request diagnosable in one call.
//
// @Summary Get usage event details
// @Description Retrieve full single-record diagnostics, correlated credential errors, and cost breakdown for an event ID.
// @Tags Usage
// @Produce json
// @Security CookieAuth
// @Param id path integer true "Usage event ID"
// @Success 200 {object} UsageEventDetailResponseDTO
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Router /v1/usage/events/{id} [get]
func (h *Handler) getUsageEvent(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	id, err := parseEventID(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	row, err := h.repo.GetUsageEvent(request.Context(), id)
	if errors.Is(err, repository.ErrNotFound) {
		writeError(writer, http.StatusNotFound, "usage event not found")
		return
	}
	if err != nil {
		writeInternalError(writer, err)
		return
	}

	// The detail view is enriched exactly as the list is - the provider key mask and the
	// caller key's alias: the two must not disagree about which credential answered or
	// what the caller key is called, and the drawer is where an operator goes to check
	// the claim a row made.
	items := []usageEventResponse{projectUsageEvent(row)}
	applyProviderKeyMask(&items[0], h.resolveProviderKeyMasks(request, items))
	h.attachClientKeyAliases(request, items)
	response := map[string]any{"event": projectUsageEventDetail(row, items[0])}
	// partial_errors carries stable section codes, not prose: the console decides
	// which section each one degrades and says so in the viewer's language.
	var partialErrors []string
	if row.AuthIndex != "" {
		correlated, corrErr := h.repo.CorrelatedErrorEvents(request.Context(), row.AuthIndex, row.TimestampMS, 2*60*1000)
		if corrErr != nil {
			partialErrors = append(partialErrors, "related_errors")
		} else {
			response["related_errors"] = correlated
		}
	}
	// The breakdown explains the stored amount from the versions it locked; it is
	// an explanation, so losing it degrades the drawer rather than failing it.
	if breakdown, costErr := h.repo.GetUsageEventCostBreakdown(request.Context(), row.ID); costErr != nil {
		slog.Warn("request cost breakdown unavailable", "id", row.ID, "error", costErr)
		partialErrors = append(partialErrors, "cost_breakdown")
	} else {
		response["cost_breakdown"] = breakdown
	}
	if len(partialErrors) > 0 {
		response["partial_errors"] = partialErrors
	}
	writeJSON(writer, http.StatusOK, response)
}

// projectUsageEventDetail is the single-record view: the list projection of the row,
// already enriched the way the list enriches it, plus the endpoint and client
// metadata the list view deliberately omits.
func projectUsageEventDetail(row repository.UsageEventRow, item usageEventResponse) map[string]any {
	var clientIP *string
	if row.ClientIP != nil {
		forwardedFor := ""
		if row.XForwardedFor != nil {
			forwardedFor = *row.XForwardedFor
		}
		if resolved := usage.ClientAddress(*row.ClientIP, forwardedFor); resolved != "" {
			clientIP = &resolved
		}
	}
	detail := map[string]any{
		"id":                           item.ID,
		"event_key":                    item.EventKey,
		"request_id":                   item.RequestID,
		"timestamp_ms":                 item.TimestampMS,
		"provider":                     item.Provider,
		"endpoint":                     row.Endpoint,
		"executor_type":                item.ExecutorType,
		"auth_type":                    item.AuthType,
		"auth_index":                   item.AuthIndex,
		"api_group_key":                item.APIGroupKey,
		"api_group_label":              item.APIGroupLabel,
		"api_key_mask":                 item.APIKeyMask,
		"source":                       item.Source,
		"model":                        item.Model,
		"model_alias":                  item.ModelAlias,
		"reasoning_effort":             item.ReasoningEffort,
		"service_tier":                 item.ServiceTier,
		"effective_service_tier":       item.EffectiveServiceTier,
		"response_service_tier":        item.ResponseServiceTier,
		"resolved_service_tier":        item.ResolvedServiceTier,
		"resolved_service_tier_source": item.ResolvedServiceTierSource,
		"response_model":               item.ResponseModel,
		"model_substituted":            item.ModelSubstituted,
		"failed":                       item.Failed,
		"fail_status_code":             item.FailStatusCode,
		"fail_body":                    row.FailBody,
		"response_headers":             responseHeadersOrEmpty(row.ResponseHeaders),
		"access_provider":              row.AccessProvider,
		"is_native_key":                row.IsNativeKey,
		"generate":                     item.Generate,
		"stream":                       item.Stream,
		"latency_ms":                   item.LatencyMS,
		"ttft_ms":                      item.TTFTMS,
		"tokens":                       item.Tokens,
		"accounting_status":            item.AccountingStatus,
		"token_accounting":             item.Accounting,
		"resource_id":                  item.ResourceID,
		"resource_name":                item.ResourceName,
		"has_request_log":              item.HasRequestLog,
		"cost_usd":                     row.CostUSD,
		"pricing_status":               row.PricingStatus,
		"price_version_id":             row.PriceVersionID,
		"client_ip":                    clientIP,
		"x_forwarded_for":              row.XForwardedFor,
		"user_agent":                   row.UserAgent,
	}
	if item.ClientAgent != "" {
		detail["client_agent"] = item.ClientAgent
		detail["client_agent_category"] = item.ClientAgentCategory
	}
	if item.APIKeyAlias != "" {
		detail["api_key_alias"] = item.APIKeyAlias
	}
	if item.PluginUsage != nil {
		detail["plugin_usage"] = item.PluginUsage
	}
	if code := usage.NormalizeFailureCode(row.FailCode); row.Failed && code != "" {
		detail["fail_code"] = code
	}
	if details := projectStructuredUsage(row.StructuredUsage); details != nil {
		detail["structured_usage"] = details
	}
	if endpoint := usage.NormalizeUpstreamEndpoint(row.UpstreamEndpoint); endpoint != "" {
		detail["upstream_endpoint"] = endpoint
	}
	if origin := usage.NormalizeUpstreamOrigin(row.UpstreamOrigin); origin != "" {
		detail["upstream_origin"] = origin
	}
	if transport := usage.NormalizeUpstreamTransport(row.UpstreamTransport); transport != "" {
		detail["upstream_transport"] = transport
	}
	if item.AccountID != "" {
		detail["account_id"] = item.AccountID
	}
	// Present only when a credential was actually identified: an absent key and an
	// empty one read differently to a consumer, and the console prints no key line
	// for a record it cannot attribute.
	if item.ProviderKeyMask != "" {
		detail["provider_key_mask"] = item.ProviderKeyMask
	}
	return detail
}

// responseHeadersOrEmpty keeps the field an array for a record that kept none.
func responseHeadersOrEmpty(stored string) []usage.ResponseHeader {
	if headers := usage.DecodeResponseHeaders(stored); headers != nil {
		return headers
	}
	return []usage.ResponseHeader{}
}

const requestLogNotFoundCode = "request_log_not_found"

// downloadUsageEventRequestLog proxies CPA's raw request log for one record.
//
// The browser never learns CPA's management key or the log endpoint: it asks us
// by event id, and we fetch it server-side. The id is validated, and the
// download is an explicit action rather than something a list view triggers.
//
// @Summary Download request log for a usage event
// @Description Fetch CPA's raw request log corresponding to the specified usage event ID.
// @Tags Usage
// @Produce text/plain
// @Security CookieAuth
// @Param id path integer true "Usage event ID"
// @Success 200 {string} string "Plain-text request log"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 404 {object} ErrorResponseDTO
// @Failure 409 {object} ErrorResponseDTO
// @Failure 500 {object} ErrorResponseDTO
// @Failure 502 {object} ErrorResponseDTO
// @Router /v1/usage/events/{id}/request-log [get]
func (h *Handler) downloadUsageEventRequestLog(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	id, err := parseEventID(request)
	if err != nil {
		writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	row, err := h.repo.GetUsageEvent(request.Context(), id)
	if errors.Is(err, repository.ErrNotFound) {
		writeError(writer, http.StatusNotFound, "usage event not found")
		return
	}
	if err != nil {
		writeInternalError(writer, err)
		return
	}
	if strings.TrimSpace(row.RequestID) == "" {
		writeError(writer, http.StatusConflict, "this record has no CPA request id to look up")
		return
	}

	client, ok := h.managementClientOrError(writer, request)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), h.queryTimeout())
	defer cancel()
	payload, _, fetchErr := client.DownloadRequestLog(ctx, row.RequestID)
	if fetchErr != nil {
		_ = h.recordAudit(request, "request_log.download", "request_log", row.RequestID, "failure", map[string]any{"error": fetchErr.Error()})
		// CPA writes a per-request file only while request logging is on, and
		// otherwise keeps just its newest few error logs. A 404 here is that
		// file's absence, which the console explains differently from an outage.
		var httpErr *management.HTTPError
		if errors.As(fetchErr, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
			writeJSON(writer, http.StatusNotFound, map[string]string{
				"error": "CPA holds no log file for this request",
				"code":  requestLogNotFoundCode,
			})
			return
		}
		writeCPAFacadeError(writer, fetchErr)
		return
	}
	if auditErr := h.recordAudit(request, "request_log.download", "request_log", row.RequestID, "success", map[string]any{"size_bytes": len(payload)}); auditErr != nil {
		writeError(writer, http.StatusInternalServerError, "audit log failure; request log download aborted")
		return
	}
	name := sanitizeLogName(row.RequestID)
	writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	writer.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, name))
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	if request.Method == http.MethodHead {
		return
	}
	_, _ = writer.Write(payload)
}

// listUsageFacets returns the filter values actually present in a window.
//
// @Summary List usage filter facets
// @Description Return distinct filter values observed within the requested time window.
// @Tags Usage
// @Produce json
// @Security CookieAuth
// @Param preset query string false "Time range preset"
// @Param from query integer false "Custom window start timestamp in Unix milliseconds"
// @Param to query integer false "Custom window end timestamp in Unix milliseconds"
// @Param If-None-Match header string false "ETag from a previous response"
// @Success 200 {object} UsageFacetsResponseDTO
// @Success 304 "Not Modified"
// @Failure 400 {object} ErrorResponseDTO
// @Failure 401 {object} ErrorResponseDTO
// @Failure 503 {object} ErrorResponseDTO
// @Router /v1/usage/facets [get]
func (h *Handler) listUsageFacets(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Cache-Control", "no-store")
	window, windowErr := dashboardWindowFromRequest(request, time.Now().UTC())
	if windowErr != "" {
		writeError(writer, http.StatusBadRequest, windowErr)
		return
	}
	facets, err := h.repo.GetUsageFacets(request.Context(), defaultInstanceID(), window.FromMS, window.ToMS)
	if err != nil {
		h.writeUsageQueryError(writer, err)
		return
	}
	aliasesOK := h.attachFacetAliases(request, &facets)
	dto := UsageFacetsResponseDTO{Window: window, Facets: facets}
	if !aliasesOK {
		writeJSON(writer, http.StatusOK, dto)
		return
	}
	h.writePrivateCachedJSON(writer, request, "usage-facets", dto)
}

// attachFacetAliases labels the caller-key facet options with their names.
//
// The facet's `value` is a fingerprint, so without this the dropdown would offer
// identities the operator never chose while the rows they filter now show names.
// One batched lookup covers every option, and the label is best effort: a failure
// leaves the mask in place rather than failing the dropdown.
func (h *Handler) attachFacetAliases(request *http.Request, facets *repository.UsageFacets) bool {
	if h.repo == nil || facets == nil || len(facets.APIGroupKey) == 0 {
		return true
	}
	fingerprints := make([]string, 0, len(facets.APIGroupKey))
	for _, option := range facets.APIGroupKey {
		if option.Value != "" {
			fingerprints = append(fingerprints, option.Value)
		}
	}
	aliases, err := h.repo.ClientKeyAliasesFor(request.Context(), defaultInstanceID(), fingerprints)
	if err != nil {
		if h.logger != nil {
			h.logger.Warn("client key alias resolution for facets failed", "error", err.Error())
		}
		return false
	}
	for index := range facets.APIGroupKey {
		if alias, ok := aliases[facets.APIGroupKey[index].Value]; ok {
			facets.APIGroupKey[index].Alias = alias
		}
	}
	return true
}

// writeUsageQueryError turns a missing-schema state into something the UI can
// explain, instead of a 500 on a fresh install before the first capture.
// validEventResult mirrors the repository's accepted result vocabulary.
func validEventResult(value string) bool {
	switch value {
	case "", repository.ResultAll, repository.ResultSuccess, repository.ResultFailed:
		return true
	default:
		return false
	}
}

// validServedModel mirrors the repository's accepted served-model vocabulary.
func validServedModel(value string) bool {
	switch value {
	case repository.ServedModelAny, repository.ServedModelSubstituted, repository.ServedModelMatched:
		return true
	default:
		return false
	}
}

// validTransport mirrors the repository's accepted transport vocabulary.
func validTransport(value string) bool {
	switch value {
	case repository.TransportAny, repository.TransportWebsocket, repository.TransportSSE, repository.TransportHTTP:
		return true
	default:
		return false
	}
}

// validFailureCategory mirrors the repository's accepted failure category vocabulary.
func validFailureCategory(value string) bool {
	switch value {
	case repository.FailureCategoryAny,
		repository.FailureCategoryRateLimited429,
		repository.FailureCategoryUpstream5xx,
		repository.FailureCategoryStreamTruncated,
		repository.FailureCategoryForceCooldown,
		repository.FailureCategoryOther:
		return true
	default:
		return false
	}
}

// validCostState mirrors the repository's accepted cost-availability vocabulary.
func validCostState(value string) bool {
	switch value {
	case repository.CostStateAny, repository.CostStatePriced, repository.CostStateUnpriced:
		return true
	default:
		return false
	}
}

func (h *Handler) writeUsageQueryError(writer http.ResponseWriter, err error) {
	if strings.Contains(strings.ToLower(err.Error()), "no such table") {
		writeError(writer, http.StatusServiceUnavailable, "usage tables are not initialised yet")
		return
	}
	writeInternalError(writer, err)
}

var logNamePattern = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func parseEventID(request *http.Request) (int64, error) {
	raw := strings.TrimSpace(chi.URLParam(request, "id"))
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("usage event id must be a positive integer")
	}
	return id, nil
}

// sanitizeLogName keeps a CPA request id from injecting quote or separator
// characters into a Content-Disposition header.
func sanitizeLogName(requestID string) string {
	cleaned := logNamePattern.ReplaceAllString(strings.TrimSpace(requestID), "-")
	cleaned = strings.Trim(cleaned, ".-_")
	if cleaned == "" {
		cleaned = "request"
	}
	if len(cleaned) > 80 {
		cleaned = cleaned[:80]
	}
	return cleaned + ".log"
}

// compile-time assertion that the management client offers the log download.
var _ = (*management.Client).DownloadRequestLog
