// Package usage decodes CPA usage and error payloads into storable events.
//
// The wire format mirrors CLIProxyAPI's internal/redisqueue payloads: one JSON
// object per queued record, plus two control notifications that carry no
// request data.
package usage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// ErrMissingRequestID rejects payloads that cannot be attributed to a request.
// CPA always sets it; a blank value means an unexpected or truncated record.
var ErrMissingRequestID = errors.New("usage payload is missing request_id")

// Control kinds reported by Classify.
const (
	ControlNone = iota
	ControlSupportRefresh
	ControlRefresh
)

// Classification tells the ingest runner whether a raw message is real data or
// a CPA notification.
type Classification struct {
	// IsControl marks messages that must never become usage events.
	IsControl bool
	// SupportRefresh records that CPA announced refresh notifications, which
	// lets the runner trust later refresh messages as genuine.
	SupportRefresh bool
	// Refresh signals that CPA-side configuration or credentials changed, so
	// metadata caches should be re-read.
	Refresh bool
}

// Classify inspects a raw payload without decoding the whole thing.
//
// Real usage records always contain "request_id", so that substring test is the
// hot path. Only the rare remainder pays for a strict single-field parse; a
// loose check would let malformed records masquerade as control traffic.
func Classify(raw string) Classification {
	if strings.Contains(raw, `"request_id"`) {
		return Classification{}
	}
	key, value, ok := singleBoolField(raw)
	if !ok {
		return Classification{}
	}
	switch key {
	case "support_refresh":
		if value {
			return Classification{IsControl: true, SupportRefresh: true}
		}
	case "refresh":
		if value {
			return Classification{IsControl: true, SupportRefresh: true, Refresh: true}
		}
	}
	return Classification{}
}

// singleBoolField accepts only an object with exactly one boolean field, so
// `{"refresh":true,"other":1}` is treated as data rather than a control.
func singleBoolField(raw string) (string, bool, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "{") || !strings.HasSuffix(trimmed, "}") {
		return "", false, false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil || len(fields) != 1 {
		return "", false, false
	}
	for key, value := range fields {
		if strings.TrimSpace(string(value)) != "true" {
			return key, false, true
		}
		return key, true, true
	}
	return "", false, false
}

// TokenStats mirrors CPA's token accounting block.
//
// CacheReadPresent distinguishes a genuine zero from an older CPA build that
// omitted the field entirely; collapsing the two would misreport cache hits.
type TokenStats struct {
	InputTokens            int64 `json:"input_tokens"`
	OutputTokens           int64 `json:"output_tokens"`
	ReasoningTokens        int64 `json:"reasoning_tokens"`
	CachedTokens           int64 `json:"cached_tokens"`
	CacheReadTokens        int64 `json:"cache_read_tokens"`
	CacheReadTokensPresent bool  `json:"cache_read_tokens_present"`
	CacheCreationTokens    int64 `json:"cache_creation_tokens"`
	TotalTokens            int64 `json:"total_tokens"`
}

// Payload is one CPA usage record as published to the queue.
type Payload struct {
	AccountingVersion json.RawMessage `json:"accounting_version"`
	TokenBreakdown    json.RawMessage `json:"token_breakdown"`
	Timestamp         time.Time       `json:"timestamp"`
	LatencyMS         int64           `json:"latency_ms"`
	TTFTMS            *int64          `json:"ttft_ms"`
	Source            string          `json:"source"`
	AuthIndex         string          `json:"auth_index"`
	AccountID         string          `json:"account_id,omitempty"`
	ClientIP          *string         `json:"client_ip"`
	ResolvedClientIP  *string         `json:"resolved_client_ip"`
	XForwardedFor     *string         `json:"x_forwarded_for"`
	UserAgent         *string         `json:"user_agent"`
	Tokens            TokenStats      `json:"tokens"`
	Stream            *bool           `json:"stream"`
	Failed            bool            `json:"failed"`
	Fail              FailDetail      `json:"fail"`
	Generate          *bool           `json:"generate"`
	Provider          string          `json:"provider"`
	ExecutorType      string          `json:"executor_type"`
	Model             string          `json:"model"`
	Alias             *string         `json:"alias"`
	Endpoint          string          `json:"endpoint"`
	AuthType          string          `json:"auth_type"`
	APIKey            string          `json:"api_key"`
	// AccessProvider names the CPA access provider that authenticated the
	// caller, and IsNativeKey reports whether the caller's key came from
	// CPA's native configured-key provider. Both describe caller
	// authentication, never the upstream credential that executed the
	// request. Older gateways omit both; empty and false then mean unknown,
	// never a negative answer.
	AccessProvider       string          `json:"access_provider,omitempty"`
	IsNativeKey          bool            `json:"is_native_key,omitempty"`
	RequestID            string          `json:"request_id"`
	ReasoningEffort      string          `json:"reasoning_effort"`
	ServiceTier          string          `json:"service_tier"`
	EffectiveServiceTier string          `json:"effective_service_tier"`
	ResponseServiceTier  string          `json:"response_service_tier,omitempty"`
	ResponseModel        string          `json:"response_model,omitempty"`
	ResponseHeaders      json.RawMessage `json:"response_headers,omitempty"`
	// UpstreamEndpoint, UpstreamOrigin and UpstreamTransport carry CPA v8.1.38+'s
	// last observed safe upstream hop for this attempt. Decoded via RawMessage so
	// a nonconforming JSON type drops only the diagnostic field without rejecting
	// the usage accounting record. Absence means no safe target was observed
	// (older gateway or rejected target), never the configured credential base URL.
	UpstreamEndpoint  json.RawMessage `json:"upstream_endpoint,omitempty"`
	UpstreamOrigin    json.RawMessage `json:"upstream_origin,omitempty"`
	UpstreamTransport json.RawMessage `json:"upstream_transport,omitempty"`
}

// FailDetail is how CPA reports why a request failed. A successful record
// carries status 200 and no body; an older CPA build carries neither.
type FailDetail struct {
	StatusCode int         `json:"status_code"`
	Body       string      `json:"body"`
	Code       FailureCode `json:"code,omitempty"`
}

// FailureCode is an allowlisted classification published on a CPA usage record.
type FailureCode string

const (
	FailureRequestScoped   FailureCode = "request_scoped"
	FailureStreamTruncated FailureCode = "stream_truncated"
	FailureForceCooldown   FailureCode = "force_cooldown"
)

// NormalizeFailureCode keeps only CPA classifications with known request semantics.
// Unknown values carry no attribution evidence and must not become free-text storage.
func NormalizeFailureCode(code FailureCode) FailureCode {
	switch code {
	case FailureRequestScoped, FailureStreamTruncated, FailureForceCooldown:
		return code
	default:
		return ""
	}
}

// MaxFailBodyRunes bounds the stored upstream error body. Provider errors
// are a few hundred bytes of JSON; an HTML error page from a gateway is not
// worth keeping past the part that names the failure.
const MaxFailBodyRunes = 4096

// Event is the decoded row for usage_events.
type Event struct {
	StructuredUsage    *StructuredUsageDetails
	PluginMeasurements []PluginMeasurement
	Accounting         *TokenAccounting
	// QuotaSignal holds real-time account-level quota headers extracted prior to
	// diagnostic header truncation; it is transient in memory and never persisted.
	QuotaSignal   *QuotaSignalSnapshot `json:"-"`
	InstanceID    string
	EventKey      string
	APIGroupKey   string
	APIGroupLabel string
	// APIKeyMask is the display mask of the client key CPA published. It is not
	// an identity: grouping, filtering and credential binding all use
	// APIGroupKey, because two different keys can share a mask.
	APIKeyMask string
	Provider   string
	Endpoint   string
	AuthType   string
	RequestID  string
	// AccessProvider and IsNativeKey mirror the payload fields above; empty
	// and false mean the publishing gateway predates them.
	AccessProvider string
	IsNativeKey    bool
	// ClientIP is the address that identifies the caller, not the peer that
	// delivered the request: a gateway that trusts its connector publishes the
	// address it resolved from the forwarded headers, and that is the one kept.
	ClientIP      *string
	XForwardedFor *string
	UserAgent     *string
	// ClientAgent and ClientPrefix are the canonical low-cardinality caller agent
	// or SDK family and its drill-down User-Agent prefix, resolved at ingestion
	// before UserAgent and Endpoint are minimized.
	ClientAgent          string
	ClientPrefix         string
	Model                string
	ModelAlias           *string
	ReasoningEffort      string
	ServiceTier          string
	EffectiveServiceTier string
	ResponseServiceTier  string
	// ResponseModel is the model the upstream reported having served. Empty
	// means unknown, never "same as requested": not every upstream declares one.
	ResponseModel string
	// ModelSubstituted records that ResponseModel names a different model than
	// the request did. It is decided here, once, so the stored verdict cannot
	// drift from the rule that produced it.
	ModelSubstituted bool
	// FailStatusCode and FailBody are the status a failed request ended with
	// and the upstream's error body. Both are zero for a successful request and
	// for a record whose CPA published no failure detail.
	FailStatusCode int
	FailBody       string
	// FailCode is explicit request-level attribution, never credential health.
	FailCode FailureCode
	// ResponseHeaders is the diagnostic part of the upstream's response headers
	// in its stored form (EncodeResponseHeaders); empty when none were kept.
	ResponseHeaders string
	// UpstreamEndpoint, UpstreamOrigin and UpstreamTransport retain CPA's last
	// observed safe upstream hop as request-detail evidence only.
	UpstreamEndpoint    string
	UpstreamOrigin      string
	UpstreamTransport   UpstreamTransport
	ExecutorType        string
	TimestampMS         int64
	Source              string
	AuthIndex           string
	AccountID           string
	Failed              bool
	Generate            bool
	Stream              *bool
	LatencyMS           int64
	TTFTMS              *int64
	InputTokens         int64
	OutputTokens        int64
	ReasoningTokens     int64
	CachedTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	TotalTokens         int64
}

// clientAddress picks the address that names the caller of one record.
//
// The raw peer is the connector when the gateway sits behind a tunnel, which says
// nothing about who called; a gateway that trusts the connector resolves the caller
// from the forwarded headers and publishes it separately, so that value wins whenever
// it is present. Older gateways publish only the peer, and then the peer is the best
// answer there is.
func clientAddress(payload Payload) *string {
	if resolved := normalizePointer(payload.ResolvedClientIP, security.NormalizeClientIP); resolved != nil {
		return resolved
	}
	return normalizePointer(payload.ClientIP, security.NormalizeClientIP)
}

// DecodeEvent converts a raw queue message into an Event.
//
// observedAt is the pop time and backfills a missing/zero record timestamp: a
// record without a usable timestamp would otherwise be invisible to every
// time-windowed dashboard query.
func DecodeEvent(raw string, instanceID string, observedAt time.Time) (Event, error) {
	return DecodeEventWithFingerprinter(raw, instanceID, observedAt, nil)
}

// DecodeEventWithFingerprinter decodes a queue record while ensuring values that
// can identify a client credential are either keyed or replaced by a marker.
func DecodeEventWithFingerprinter(raw string, instanceID string, observedAt time.Time, fingerprinter security.Fingerprinter) (Event, error) {
	var payload Payload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return Event{}, fmt.Errorf("decode usage payload: %w", err)
	}
	requestID := boundedSafe(payload.RequestID, 256)
	if requestID == "" {
		return Event{}, ErrMissingRequestID
	}

	timestamp := payload.Timestamp
	if timestamp.IsZero() {
		timestamp = observedAt
	}
	groupKey, groupLabel := apiGroupIdentity(payload, fingerprinter)
	clientMatch := ClassifyClientAgent(valueOf(payload.UserAgent), payload.Endpoint)
	event := Event{
		InstanceID:    boundedSafe(instanceID, 256),
		EventKey:      requestID,
		APIGroupKey:   groupKey,
		APIGroupLabel: groupLabel,
		// Display-only: the recognisable mask of the client key CPA published.
		// Identity stays the keyed fingerprint in APIGroupKey; the mask never
		// reaches the fingerprint or the binding logic.
		APIKeyMask:           security.MaskSecret(payload.APIKey),
		Provider:             boundedSafe(payload.Provider, 256),
		Endpoint:             security.PublicEndpoint(payload.Endpoint),
		AuthType:             normalizeAuthType(payload.AuthType),
		RequestID:            requestID,
		AccessProvider:       boundedSafe(payload.AccessProvider, 256),
		IsNativeKey:          payload.IsNativeKey,
		ClientIP:             clientAddress(payload),
		XForwardedFor:        normalizePointer(payload.XForwardedFor, security.NormalizeForwardedFor),
		UserAgent:            security.MinimizeUserAgent(valueOf(payload.UserAgent)),
		ClientAgent:          clientMatch.PersistedID(),
		ClientPrefix:         clientMatch.RawPrefix,
		Model:                orUnknown(boundedSafe(payload.Model, 256)),
		ModelAlias:           cleanBoundedString(payload.Alias, 256),
		ReasoningEffort:      boundedSafe(payload.ReasoningEffort, 128),
		ServiceTier:          boundedSafe(payload.ServiceTier, 128),
		EffectiveServiceTier: boundedSafe(payload.EffectiveServiceTier, 128),
		ResponseServiceTier:  boundedSafe(payload.ResponseServiceTier, 128),
		ExecutorType:         boundedSafe(payload.ExecutorType, 128),
		TimestampMS:          timestamp.UnixMilli(),
		Source:               security.FingerprintOrRedacted(fingerprinter, "usage-source", payload.Source),
		AuthIndex:            boundedSafe(payload.AuthIndex, 256),
		AccountID:            boundedSafe(payload.AccountID, 256),
		Failed:               payload.Failed,
		// Older CPA builds have no generate flag. Only a successful websocket
		// executor call with no tokens at all counts as a warm-up.
		Generate:            generate(payload.Generate, payload.Failed, payload.ExecutorType, payload.Tokens),
		Stream:              payload.Stream,
		LatencyMS:           nonNegative(payload.LatencyMS),
		TTFTMS:              nonNegativePointer(payload.TTFTMS),
		InputTokens:         nonNegative(payload.Tokens.InputTokens),
		OutputTokens:        nonNegative(payload.Tokens.OutputTokens),
		ReasoningTokens:     nonNegative(payload.Tokens.ReasoningTokens),
		CachedTokens:        nonNegative(payload.Tokens.CachedTokens),
		CacheReadTokens:     nonNegative(payload.Tokens.CacheReadTokens),
		CacheCreationTokens: nonNegative(payload.Tokens.CacheCreationTokens),
		TotalTokens:         totalTokens(payload.Tokens),
	}
	event.StructuredUsage, event.PluginMeasurements = decodeStructuredUsage([]byte(raw), event.ExecutorType)
	event.Accounting = decodeTokenAccounting(payload.AccountingVersion, payload.TokenBreakdown, payload.Tokens)
	if accounting := event.Accounting; accounting != nil && accounting.Status == "complete" {
		breakdown := accounting.Breakdown
		event.InputTokens, event.OutputTokens = breakdown.Input.TotalTokens, breakdown.Output.TotalTokens
		event.CacheReadTokens, event.CacheCreationTokens = breakdown.Input.CacheReadTokens, breakdown.Input.CacheWriteTokens
		event.CachedTokens = breakdown.Input.CacheReadTokens
		event.ReasoningTokens, event.TotalTokens = breakdown.Output.ReasoningTokens, breakdown.TotalTokens
	}
	event.ResponseModel = boundedSafe(payload.ResponseModel, 256)
	event.ModelSubstituted = isServedModelSubstituted(event.Model, event.ModelAlias, event.ResponseModel)
	event.FailStatusCode, event.FailBody, event.FailCode = failDetail(payload)
	event.QuotaSignal = ExtractQuotaSignal(payload.ResponseHeaders, event.Provider, event.TimestampMS)
	event.ResponseHeaders = responseHeadersFromPayload(payload.ResponseHeaders)
	event.UpstreamEndpoint = NormalizeUpstreamEndpoint(decodeOptionalString(payload.UpstreamEndpoint))
	event.UpstreamOrigin = NormalizeUpstreamOrigin(decodeOptionalString(payload.UpstreamOrigin))
	event.UpstreamTransport = NormalizeUpstreamTransport(UpstreamTransport(decodeOptionalString(payload.UpstreamTransport)))
	return event, nil
}

// failDetail keeps CPA's failure only for a failed record: CPA stamps status
// 200 on every success, which would otherwise read as a recorded outcome.
func failDetail(payload Payload) (int, string, FailureCode) {
	if !payload.Failed {
		return 0, "", ""
	}
	statusCode := payload.Fail.StatusCode
	if statusCode < 100 || statusCode > 599 {
		statusCode = 0
	}
	return statusCode, boundedSafe(payload.Fail.Body, MaxFailBodyRunes), NormalizeFailureCode(payload.Fail.Code)
}

type errorQuotaPayload struct {
	Exceeded      bool       `json:"exceeded"`
	Reason        string     `json:"reason"`
	NextRecoverAt *time.Time `json:"next_recover_at"`
	BackoffLevel  int        `json:"backoff_level"`
}

// ErrorPayload is one CPA credential error notification.
type ErrorPayload struct {
	Timestamp  time.Time `json:"timestamp"`
	Provider   string    `json:"provider"`
	Model      string    `json:"model"`
	AuthID     string    `json:"auth_id"`
	AuthIndex  string    `json:"auth_index"`
	StatusCode int       `json:"status_code"`
	Body       string    `json:"body"`
	Code       string    `json:"code"`
	Retryable  bool      `json:"retryable"`
	AuthStatus struct {
		// CPA reports this as a numeric status enum; only the message and the
		// boolean flags carry meaning for storage. json.RawMessage keeps a
		// future format change here from rejecting the whole record.
		Status         json.RawMessage    `json:"status"`
		StatusMessage  string             `json:"status_message"`
		Disabled       bool               `json:"disabled"`
		Unavailable    bool               `json:"unavailable"`
		NextRetryAfter *time.Time         `json:"next_retry_after"`
		Quota          *errorQuotaPayload `json:"quota"`
		Model          *struct {
			Name           string             `json:"name"`
			NextRetryAfter *time.Time         `json:"next_retry_after"`
			Quota          *errorQuotaPayload `json:"quota"`
		} `json:"model"`
	} `json:"auth_status"`
}

// ErrorEvent is the decoded row for error_events.
type ErrorEvent struct {
	InstanceID            string
	EventKey              string
	RequestID             string
	Provider              string
	Model                 string
	AuthID                string
	AuthIndex             string
	StatusCode            int
	Code                  string
	Body                  string
	Retryable             bool
	AuthStatus            string
	AuthDisabled          bool
	AuthUnavailable       bool
	QuotaExceeded         bool
	QuotaReason           string
	NextRetryAfterMS      *int64
	NextRecoverAtMS       *int64
	BackoffLevel          int
	CooldownModel         string `json:",omitempty"`
	AuthQuotaAggregate    bool   `json:",omitempty"`
	ModelQuotaInherited   bool   `json:",omitempty"`
	ModelQuotaExceeded    bool   `json:",omitempty"`
	ModelQuotaReason      string `json:",omitempty"`
	ModelNextRetryAfterMS *int64 `json:",omitempty"`
	ModelNextRecoverAtMS  *int64 `json:",omitempty"`
	ModelBackoffLevel     int    `json:",omitempty"`
	TimestampMS           int64
}

// DecodeErrorEvent converts a raw errors-channel message into an ErrorEvent.
// Error notifications carry no request id, so the hash keys the row instead.
func DecodeErrorEvent(raw string, instanceID string, observedAt time.Time) (ErrorEvent, error) {
	return DecodeErrorEventWithFingerprinter(raw, instanceID, observedAt, nil)
}

// DecodeErrorEventWithFingerprinter keeps the error event key stable without
// deriving it from an exposed raw payload digest when a keyed service exists.
func DecodeErrorEventWithFingerprinter(raw string, instanceID string, observedAt time.Time, fingerprinter security.Fingerprinter) (ErrorEvent, error) {
	var payload ErrorPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return ErrorEvent{}, fmt.Errorf("decode error event: %w", err)
	}
	timestamp := payload.Timestamp
	if timestamp.IsZero() {
		timestamp = observedAt
	}
	eventKey := "err-" + Hash(security.RedactPayload(raw))[:24]
	if fingerprinted, err := security.Fingerprint(fingerprinter, "error-event", raw); err == nil && strings.HasPrefix(fingerprinted, "hmac:") && len(fingerprinted) >= len("hmac:")+24 {
		eventKey = "err-" + fingerprinted[len("hmac:"):len("hmac:")+24]
	}
	event := ErrorEvent{
		InstanceID:      boundedSafe(instanceID, 256),
		EventKey:        eventKey,
		Provider:        boundedSafe(payload.Provider, 256),
		Model:           boundedSafe(payload.Model, 256),
		AuthID:          boundedSafe(payload.AuthID, 256),
		AuthIndex:       boundedSafe(payload.AuthIndex, 256),
		StatusCode:      payload.StatusCode,
		Code:            boundedSafe(payload.Code, 256),
		Body:            security.RedactText(strings.TrimSpace(payload.Body)),
		Retryable:       payload.Retryable,
		AuthStatus:      security.RedactText(boundedSafe(payload.AuthStatus.StatusMessage, 512)),
		AuthDisabled:    payload.AuthStatus.Disabled,
		AuthUnavailable: payload.AuthStatus.Unavailable,
		TimestampMS:     timestamp.UnixMilli(),
	}
	if payload.AuthStatus.NextRetryAfter != nil {
		value := payload.AuthStatus.NextRetryAfter.UnixMilli()
		event.NextRetryAfterMS = &value
	}
	if quota := payload.AuthStatus.Quota; quota != nil {
		event.QuotaExceeded = quota.Exceeded
		event.QuotaReason = security.RedactText(boundedSafe(quota.Reason, 512))
		event.BackoffLevel = quota.BackoffLevel
		if quota.NextRecoverAt != nil {
			value := quota.NextRecoverAt.UnixMilli()
			event.NextRecoverAtMS = &value
		}
	}
	if model := payload.AuthStatus.Model; model != nil {
		event.CooldownModel = boundedSafe(model.Name, 256)
		// CPA aggregates model quota into auth.Quota with reason "quota";
		// credential-scoped quota uses "credential_quota" instead.
		if quota := payload.AuthStatus.Quota; quota != nil {
			event.AuthQuotaAggregate = quota.Reason == "quota"
			if quota.Exceeded && quota.Reason == "credential_quota" && model.Quota != nil && model.Quota.Exceeded {
				credentialUntil := quota.NextRecoverAt
				if retry := payload.AuthStatus.NextRetryAfter; retry != nil && (credentialUntil == nil || retry.After(*credentialUntil)) {
					credentialUntil = retry
				}
				// CPA also projects a credential cooldown onto the reporting model.
				// The notification does not expose an independent model shadow.
				event.ModelQuotaInherited = credentialUntil != nil &&
					(model.NextRetryAfter == nil || !model.NextRetryAfter.After(*credentialUntil)) &&
					(model.Quota.NextRecoverAt == nil || !model.Quota.NextRecoverAt.After(*credentialUntil))
			}
		}
		if model.NextRetryAfter != nil {
			value := model.NextRetryAfter.UnixMilli()
			event.ModelNextRetryAfterMS = &value
		}
		if quota := model.Quota; quota != nil {
			event.ModelQuotaExceeded = quota.Exceeded
			event.ModelQuotaReason = security.RedactText(boundedSafe(quota.Reason, 512))
			event.ModelBackoffLevel = quota.BackoffLevel
			if quota.NextRecoverAt != nil {
				value := quota.NextRecoverAt.UnixMilli()
				event.ModelNextRecoverAtMS = &value
			}
		}
	}
	return event, nil
}

// Hash identifies a raw message for diagnostics and inbox dedupe reporting.
func Hash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func apiGroupIdentity(payload Payload, fingerprinter security.Fingerprinter) (string, string) {
	if apiKey := trim(payload.APIKey); apiKey != "" {
		return security.FingerprintOrRedacted(fingerprinter, "usage-api-key", apiKey), "api_key"
	}
	if provider := boundedSafe(payload.Provider, 256); provider != "" {
		return provider, "provider"
	}
	if endpoint := security.PublicEndpoint(payload.Endpoint); endpoint != "" {
		return endpoint, "endpoint"
	}
	return "unknown", "unknown"
}

// normalizeAuthType matches CPA's stored vocabulary where api keys are "apikey".
func normalizeAuthType(value string) string {
	trimmed := strings.ToLower(trim(value))
	if trimmed == "api_key" {
		return "apikey"
	}
	return trimmed
}

func generate(flag *bool, failed bool, executorType string, tokens TokenStats) bool {
	if flag != nil {
		return *flag
	}
	if !failed && strings.EqualFold(trim(executorType), "CodexWebsocketsExecutor") && tokensAllZero(tokens) {
		return false
	}
	return true
}

func tokensAllZero(tokens TokenStats) bool {
	return tokens.InputTokens == 0 && tokens.OutputTokens == 0 &&
		tokens.ReasoningTokens == 0 && tokens.CachedTokens == 0 &&
		tokens.CacheReadTokens == 0 && tokens.CacheCreationTokens == 0 &&
		tokens.TotalTokens == 0
}

// totalTokens falls back to input+output when a CPA build reports neither a
// total nor a consistent one, so the dashboard never under-counts silently.
func totalTokens(tokens TokenStats) int64 {
	if tokens.TotalTokens > 0 {
		return tokens.TotalTokens
	}
	if sum := tokens.InputTokens + tokens.OutputTokens; sum > 0 {
		return sum
	}
	return 0
}

func orUnknown(value string) string {
	if trimmed := trim(value); trimmed != "" {
		return trimmed
	}
	return "unknown"
}

func boundedSafe(value string, limit int) string {
	value = security.RedactText(value)
	value = strings.TrimSpace(value)
	if limit > 0 && len([]rune(value)) > limit {
		value = string([]rune(value)[:limit])
	}
	return value
}

func valueOf(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func cleanBoundedString(value *string, limit int) *string {
	if value == nil {
		return nil
	}
	cleaned := boundedSafe(*value, limit)
	if cleaned == "" {
		return nil
	}
	return &cleaned
}

func normalizePointer(value *string, normalize func(string) *string) *string {
	if value == nil {
		return nil
	}
	return normalize(*value)
}

func nonNegative(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

func nonNegativePointer(value *int64) *int64 {
	if value == nil {
		return nil
	}
	cleaned := nonNegative(*value)
	return &cleaned
}

func trim(value string) string { return strings.TrimSpace(value) }

// decodeOptionalString decodes an optional JSON string field while isolating
// malformed or non-string values so optional diagnostics never reject a record.
func decodeOptionalString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return value
}
