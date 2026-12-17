package quota

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
)

// RETRY_AFTER_MAX bounds how long one Retry-After header can hold reads back. A provider that
// names an absurd delay, or a clock-skewed HTTP date far in the future, must not silence a
// credential for longer than the reset-driven retry window could ever use.
const RETRY_AFTER_MAX = time.Hour

// RateLimitSignal is an upstream refusal to answer because the caller asked too often.
//
// It is not a quota reading: a 429 from the usage endpoint says nothing about the credential's
// windows, only that the next read has to wait. RetryAfter is zero when the provider named no
// delay, and the caller then chooses its own backoff.
type RateLimitSignal struct {
	StatusCode int
	RetryAfter time.Duration
}

// ClaudeResetGrantsState pairs a provider gate's remembered reset-grants result
// with its observed status and error code so queued or retrying reads carry the
// newest grant observation rather than an older prior snapshot.
type ClaudeResetGrantsState struct {
	Grants   []ClaudeResetGrant
	Observed bool
	Error    string
}

// CloneClaudeResetGrants returns a deep copy of grants so cached gate state and
// callers never share mutable slice or pointer fields.
func CloneClaudeResetGrants(grants []ClaudeResetGrant) []ClaudeResetGrant {
	if grants == nil {
		return nil
	}
	cloned := make([]ClaudeResetGrant, len(grants))
	for i, grant := range grants {
		if grant.EndsAtMS != nil {
			endsAtMS := *grant.EndsAtMS
			grant.EndsAtMS = &endsAtMS
		}
		grant.Clears = slices.Clone(grant.Clears)
		cloned[i] = grant
	}
	return cloned
}

// CloneClaudeProfilePlan returns a deep copy of the subscription-identity fields
// on plan while omitting usage-derived fields (ExtraUsage, Balances, Credits,
// UsageBreakdown, Metrics) so every usage read derives those from its own response.
// Returns nil when plan is nil or has no typed PlanType.
func CloneClaudeProfilePlan(plan *QuotaPlan) *QuotaPlan {
	if plan == nil || plan.PlanType == "" {
		return nil
	}
	cloned := &QuotaPlan{
		PlanType:      plan.PlanType,
		PlanLabel:     plan.PlanLabel,
		Tier:          plan.Tier,
		BillingPeriod: plan.BillingPeriod,
		ExpiresLabel:  plan.ExpiresLabel,
		ExpiresSource: plan.ExpiresSource,
	}
	if plan.IsSubscriptionActive != nil {
		active := *plan.IsSubscriptionActive
		cloned.IsSubscriptionActive = &active
	}
	if plan.StartsAtMS != nil {
		startsAtMS := *plan.StartsAtMS
		cloned.StartsAtMS = &startsAtMS
	}
	if plan.ExpiresAtMS != nil {
		expiresAtMS := *plan.ExpiresAtMS
		cloned.ExpiresAtMS = &expiresAtMS
	}
	if plan.IsAutoRenewing != nil {
		renews := *plan.IsAutoRenewing
		cloned.IsAutoRenewing = &renews
	}
	return cloned
}

// ApplyClaudeProfileIdentity overlays Claude plan identity fields onto
// a copy of existing without mutating prior plans or overwriting stale usage fields.
func ApplyClaudeProfileIdentity(existing, profile *QuotaPlan) *QuotaPlan {
	profileCopy := CloneClaudeProfilePlan(profile)
	if profileCopy == nil {
		return existing
	}
	if existing == nil {
		return profileCopy
	}
	updated := *existing
	updated.PlanType = profileCopy.PlanType
	updated.PlanLabel = profileCopy.PlanLabel
	updated.Tier = profileCopy.Tier
	updated.BillingPeriod = profileCopy.BillingPeriod
	updated.ExpiresLabel = profileCopy.ExpiresLabel
	updated.ExpiresSource = profileCopy.ExpiresSource
	updated.IsSubscriptionActive = profileCopy.IsSubscriptionActive
	updated.StartsAtMS = profileCopy.StartsAtMS
	updated.ExpiresAtMS = profileCopy.ExpiresAtMS
	updated.IsAutoRenewing = profileCopy.IsAutoRenewing
	return &updated
}

// ReadOptions names the supplementary reads a refresh may leave out because the caller holds a
// recent answer for them. The zero value reads everything.
type ReadOptions struct {
	// IsClaudeProfileFresh reuses the cached Claude profile plan instead of reading the profile.
	IsClaudeProfileFresh bool
	// ClaudeProfilePlan is the gate's last observed Claude profile plan for this credential.
	// When IsClaudeProfileFresh is true it is reused directly; when false it serves as the
	// fallback preserved on a failed profile or primary usage read, superseding an older prior.
	ClaudeProfilePlan *QuotaPlan
	// SuppressPriorClaudeProfile withholds prior.Plan as a fallback when the gate knows a
	// different credential replaced the previous one at the same auth_index and has not yet
	// completed its own live profile observation.
	SuppressPriorClaudeProfile bool
	// IsClaudeResetGrantsFresh carries the cached reset grants instead of listing them.
	IsClaudeResetGrantsFresh bool
	// ClaudeResetGrants is the gate's last known grant state for this credential. When
	// IsClaudeResetGrantsFresh is true it is reused directly; when false it serves as the
	// fallback preserved on a failed grants read, superseding an older prior snapshot.
	ClaudeResetGrants *ClaudeResetGrantsState
	// ResolvedPluginRoute pins a caller's already-resolved plugin-vs-built-in
	// routing decision (e.g. established before writing a credential-read audit)
	// so RefreshCredentialQuotaWith cannot observe a different plugin catalog
	// mid-refresh and bypass admission auditing.
	ResolvedPluginRoute *PluginQuotaRoute
}

// RateLimitedError is a read the provider refused with a rate limit. Its text is the same
// "HTTP 429..." the console has always shown, so a reading's error is unchanged; the signal
// rides beside it for the caller that schedules the next read.
type RateLimitedError struct {
	Signal  RateLimitSignal
	Message string
}

func (e *RateLimitedError) Error() string { return e.Message }

// rateLimitOf reports a rate-limited response and the delay it asked for, or nil.
func rateLimitOf(resp management.ApiCallResponse, now time.Time) *RateLimitSignal {
	if resp.StatusCode != http.StatusTooManyRequests {
		return nil
	}
	return &RateLimitSignal{StatusCode: resp.StatusCode, RetryAfter: ParseRetryAfter(resp.Header, now)}
}

// rateLimitedErrorOf turns a rate-limited response into the read's error.
func rateLimitedErrorOf(resp management.ApiCallResponse, now time.Time) error {
	signal := rateLimitOf(resp, now)
	if signal == nil {
		return nil
	}
	body, _ := resp.NormalizedBody()
	return &RateLimitedError{Signal: *signal, Message: sanitizeError(resp.StatusCode, body)}
}

// ParseRetryAfter reads a Retry-After header as either delta-seconds or an HTTP date.
//
// The header map has been through CPA's JSON relay, so its key casing is whatever the upstream
// sent. A missing, malformed or past value is zero; a value beyond RETRY_AFTER_MAX is clamped.
func ParseRetryAfter(header map[string][]string, now time.Time) time.Duration {
	value := ""
	for key, values := range header {
		if strings.EqualFold(key, "Retry-After") && len(values) > 0 {
			value = strings.TrimSpace(values[0])
			break
		}
	}
	if value == "" {
		return 0
	}
	var delay time.Duration
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		if seconds > int64(RETRY_AFTER_MAX/time.Second) {
			return RETRY_AFTER_MAX
		}
		delay = time.Duration(seconds) * time.Second
	} else if instant, err := http.ParseTime(value); err == nil {
		delay = instant.Sub(now)
	} else {
		return 0
	}
	return min(max(delay, 0), RETRY_AFTER_MAX)
}

// RateLimitOfError extracts the signal a rate-limited read carried, or nil.
func RateLimitOfError(err error) *RateLimitSignal {
	var rateLimited *RateLimitedError
	if errors.As(err, &rateLimited) {
		signal := rateLimited.Signal
		return &signal
	}
	return nil
}

// DeferredReading answers a read the caller did not send because the provider is still asking
// it to wait: the previous numbers marked stale, with the wait as the reason. Nothing went
// upstream, so the reading is flagged and its caller records no attempt.
func (s *Service) DeferredReading(file management.AuthFile, prior *NormalizedQuota, retryAt time.Time) *NormalizedQuota {
	now := s.Now()
	result := newReading(file, prior, now.UnixMilli())
	wait := max(retryAt.Sub(now).Round(time.Second), time.Second)
	applyReadFailure(result, prior, fmt.Errorf("HTTP %d: rate limited upstream, next read in %s", http.StatusTooManyRequests, wait))
	result.Plan = withClaudeSnapshotPlan(result.Plan, file)
	result.RateLimit = nil
	result.IsDeferred = true
	EvaluateStatusAndRecommendation(result, now.UnixMilli())
	return result
}
