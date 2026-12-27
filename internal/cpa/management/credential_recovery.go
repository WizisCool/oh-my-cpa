package management

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrCredentialOutcomeUnknown marks a verify request CPA may have run although its answer never
// arrived, so a caller cannot read it as a refusal it may safely repeat.
var ErrCredentialOutcomeUnknown = errors.New("CPA credential request outcome is unknown")

// ErrVerificationNotApplied marks a 409 verification_not_applied response from CPA:
// upstream completed the verification inference request, but CPA kept an active
// cooldown or disabled state and did not mark the credential verified.
var ErrVerificationNotApplied = errors.New("CPA completed verification inference without applying it")

// CredentialRecoverySummary keeps absent evidence distinct from a confirmed false.
// It deliberately has no upstream free-form messages, account metadata or events.
type CredentialRecoverySummary struct {
	RequiresSignIn       *bool                   `json:"requires_sign_in,omitempty"`
	RenewalState         string                  `json:"renewal_state,omitempty"`
	RecoveryStage        string                  `json:"recovery_stage,omitempty"`
	AccessTokenExpiresAt string                  `json:"access_token_expires_at,omitempty"`
	NextRefreshAfter     string                  `json:"next_refresh_after,omitempty"`
	Adopted              *bool                   `json:"adopted,omitempty"`
	InferenceVerified    *bool                   `json:"inference_verified,omitempty"`
	RenewalVerified      *bool                   `json:"renewal_verified,omitempty"`
	RefreshError         *CredentialRefreshError `json:"refresh_error,omitempty"`
	NextAction           string                  `json:"next_action,omitempty"`
}

type CredentialRefreshError struct {
	Code       string `json:"code,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
}

// AllowedRefreshErrorCodes is the closed vocabulary of safe machine-readable
// CPA refresh_error.code values retained across HTTP and Agent/MCP reads.
// Any unrecognized, free-form, or secret-bearing code degrades to "refresh_failed".
var AllowedRefreshErrorCodes = []string{
	"invalid_grant",
	"refresh_token_reused",
	"refresh_token_expired",
	"refresh_token_invalidated",
	"token_expired",
	"invalid_rapt",
	"invalid_refresh_token",
	"refresh_outcome_unknown",
	"refresh_failed",
	"antigravity_terminal_oauth_grant",
	"account_on_hold",
	"tos_violation",
	"validation_required",
	"terminal_unauthorized",
	"alternate_token_unauthorized",
	"unclassified_unauthorized",
	"antigravity_tos_pool_paused",
	"transient_transport",
	"token_revoked",
	"invalid_client",
	"unauthorized",
}

var allowedRefreshErrorCodeSet = func() map[string]struct{} {
	set := make(map[string]struct{}, len(AllowedRefreshErrorCodes))
	for _, code := range AllowedRefreshErrorCodes {
		set[code] = struct{}{}
	}
	return set
}()

// SafeRenewalState returns state when it matches CPA's closed renewal-state
// vocabulary, or the empty string otherwise.
func SafeRenewalState(state string) string {
	switch strings.TrimSpace(state) {
	case "sign_in_required", "expired_sign_in_required", "retry_scheduled", "awaiting_first_renewal", "renewal_verified", "disabled":
		return strings.TrimSpace(state)
	default:
		return ""
	}
}

// SafeRecoveryStage returns stage when it matches CPA's closed recovery-stage
// vocabulary, or the empty string otherwise.
func SafeRecoveryStage(stage string) string {
	switch strings.TrimSpace(stage) {
	case "sign_in_required", "credential_saved", "quota_blocked", "loaded", "inference_verified", "renewal_verified":
		return strings.TrimSpace(stage)
	default:
		return ""
	}
}

func (s CredentialRecoverySummary) SafeRecoverySummary() CredentialRecoverySummary {
	s.RenewalState = SafeRenewalState(s.RenewalState)
	s.RecoveryStage = SafeRecoveryStage(s.RecoveryStage)
	s.AccessTokenExpiresAt = recoveryInstant(s.AccessTokenExpiresAt)
	s.NextRefreshAfter = recoveryInstant(s.NextRefreshAfter)
	if s.NextAction != "sign_in" {
		s.NextAction = ""
	}
	if s.RefreshError != nil {
		safe := *s.RefreshError
		// Codes are a closed vocabulary, not an arbitrary provider error or token.
		if _, ok := allowedRefreshErrorCodeSet[safe.Code]; !ok {
			safe.Code = "refresh_failed"
		}
		if safe.HTTPStatus < 400 || safe.HTTPStatus > 599 {
			safe.HTTPStatus = 0
		}
		s.RefreshError = &safe
	}
	return s
}

// RecoverySupported uses the lifecycle evidence introduced with targeted OAuth.
// Older gateways accepted auth-url while ignoring unknown selectors: never try
// that route without evidence that account pinning is understood.
func (s CredentialRecoverySummary) RecoverySupported() bool {
	return s.RequiresSignIn != nil && s.SafeRecoverySummary().RenewalState != ""
}

func recoveryInstant(raw string) string {
	instant, err := time.Parse(time.RFC3339, raw)
	if err != nil || instant.Unix() <= 0 {
		return ""
	}
	return instant.UTC().Format(time.RFC3339)
}

// VerifyAuthFile decodes only the outcome, never CPA's nested credential body.
func (c *Client) VerifyAuthFile(ctx context.Context, name, authIndex, model string) (bool, error) {
	var outcome struct {
		Verified bool `json:"verified"`
	}
	payload := struct {
		Name      string `json:"name,omitempty"`
		AuthIndex string `json:"auth_index,omitempty"`
		Model     string `json:"model,omitempty"`
	}{name, authIndex, model}
	if err := c.doJSONBody(ctx, http.MethodPost, "/credentials/verify", payload, &outcome); err != nil {
		if writeMayHaveMutatedCPA(err) {
			c.invalidateAuthFilesCache()
		}
		// CPA v8.1.8+ answers 409 verification_not_applied when upstream completed the
		// inference request but a racing cooldown or disable prevented applying it.
		// Match only the closed code before discarding the upstream body.
		var upstream *HTTPError
		if errors.As(err, &upstream) && isVerificationNotAppliedHTTPError(upstream) {
			return false, ErrVerificationNotApplied
		}
		safe := safeCredentialError(err)
		// Verify runs an inference, so one CPA may have run without its answer arriving is not a
		// refusal a caller may repeat. A cancellation keeps its own identity.
		if !errors.Is(safe, context.Canceled) && !errors.Is(safe, context.DeadlineExceeded) && requestMayHaveRun(err) {
			return false, ErrCredentialOutcomeUnknown
		}
		return false, safe
	}
	c.invalidateAuthFilesCache()
	return outcome.Verified, nil
}

func isVerificationNotAppliedHTTPError(upstream *HTTPError) bool {
	if upstream == nil || upstream.StatusCode != http.StatusConflict {
		return false
	}
	var payload struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(upstream.Body), &payload); err != nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(payload.Code), "verification_not_applied") {
		return true
	}
	errText := strings.TrimSpace(payload.Error)
	if strings.EqualFold(errText, "verification_not_applied") {
		return true
	}
	prefix := "verification_not_applied:"
	return len(errText) >= len(prefix) && strings.EqualFold(errText[:len(prefix)], prefix)
}

// Credential and OAuth failures may quote tokens, callback codes or profiles.
// Keep their HTTP status class, never the body or transport URL, across the adapter.
func safeCredentialError(err error) error {
	var upstream *HTTPError
	if errors.As(err, &upstream) {
		return &HTTPError{StatusCode: upstream.StatusCode}
	}
	if errors.Is(err, ErrManagementV8Required) || errors.Is(err, ErrManagementDisabled) {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return errors.New("CPA credential operation failed")
}

// requestMayHaveRun reports a failure after the request was handed over: the connection broke
// before the answer did, or a 2xx answer could not be read. Only a connection never made proves
// that CPA did nothing.
func requestMayHaveRun(err error) bool {
	if errors.Is(err, errUnreadableAnswer) {
		return true
	}
	var dial *net.OpError
	if errors.As(err, &dial) && dial.Op == "dial" {
		return false
	}
	var transport *url.Error
	return errors.As(err, &transport)
}
