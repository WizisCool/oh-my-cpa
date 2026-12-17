package quota

import "github.com/oh-my-cpa/oh-my-cpa/internal/warmup"

// QuotaWindow represents a normalized quota usage window (e.g. 5-hour rolling, weekly, model-specific).
type QuotaWindow struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Group preserves the raw upstream group boundary for grouped quotas (such
	// as Antigravity and plugin payloads) so display separators inside a group
	// name never merge distinct pools across live reads or persisted snapshots.
	Group            string   `json:"group,omitempty"`
	Kind             string   `json:"kind,omitempty"` // "five_hour", "weekly", "daily", "monthly", "model_scoped", "credit_usage", "custom"
	Scope            string   `json:"scope"`          // "standard", "model", "group"
	Model            string   `json:"model,omitempty"`
	Used             *float64 `json:"used,omitempty"`
	Limit            *float64 `json:"limit,omitempty"`
	UsedPercent      *float64 `json:"used_percent,omitempty"`      // 0..100
	RemainingPercent *float64 `json:"remaining_percent,omitempty"` // 0..100
	IsUnlimited      bool     `json:"unlimited,omitempty"`
	ResetAtMS        *int64   `json:"reset_at_ms,omitempty"`
	ResetLabel       string   `json:"reset_label,omitempty"`
	PeriodHours      *float64 `json:"period_hours,omitempty"`
	ResetAccuracy    string   `json:"reset_accuracy,omitempty"` // "exact", "derived", "approximate"
	// ObservedAtMS records when this specific window was last observed when a
	// snapshot merges partial live headers with carried prior windows. Nil means
	// the window was observed at its enclosing snapshot's ObservedAtMS.
	ObservedAtMS *int64 `json:"observed_at_ms,omitempty"`
	// Description is the provider's own words for the window's standing, such as
	// "183 / 2,000 credits left". A plugin bucket publishes its amounts only here,
	// so it is the one figure a plugin window has beside its percentage.
	Description string `json:"description,omitempty"`
	// IsDisplayOnly marks a breakdown or other bucket that does not decide credential availability.
	IsDisplayOnly bool `json:"is_display_only,omitempty"`

	ModelFamilies []string `json:"model_families,omitempty"`

	// Usage and estimated full-window capacity are read-time projections. Upstream
	// percentages and reset times remain the authority for quota availability.
	Usage               *WindowUsage    `json:"usage,omitempty"`
	Capacity            *WindowCapacity `json:"capacity,omitempty"`
	CapacityUnavailable string          `json:"capacity_unavailable,omitempty"`
}

// QuotaExtraUsage represents paid usage beyond the plan (Claude Extra Usage,
// xAI pay-as-you-go). It is reported when disabled too: whether a credential
// can overflow into paid usage is itself the fact an operator looks for.
type QuotaExtraUsage struct {
	IsEnabled          bool     `json:"is_enabled"`
	MonthlyLimitCents  int64    `json:"monthly_limit_cents"`
	UsedCreditsCents   int64    `json:"used_credits_cents"`
	UtilizationPercent *float64 `json:"utilization_percent,omitempty"`
	// Currency is the ISO 4217 code of the amounts above; empty means USD.
	Currency            string `json:"currency,omitempty"`
	DisabledReason      string `json:"disabled_reason,omitempty"`
	IsUserDisabled      bool   `json:"user_disabled,omitempty"`
	IsSpendLimitReached bool   `json:"spend_limit_reached,omitempty"`
}

// QuotaBalance is a dollar-denominated allowance published beside the plan's
// windows, such as Claude's cloud session credits. It is a balance rather than
// a window: spending it down does not make the credential's plan unusable, so
// it never feeds the remaining-percent recommendation.
type QuotaBalance struct {
	// ID is the upstream key; the console names known ones.
	ID                 string   `json:"id"`
	LimitUSD           *float64 `json:"limit_usd,omitempty"`
	UsedUSD            *float64 `json:"used_usd,omitempty"`
	RemainingUSD       *float64 `json:"remaining_usd,omitempty"`
	UtilizationPercent *float64 `json:"utilization_percent,omitempty"`
	ResetAtMS          *int64   `json:"reset_at_ms,omitempty"`
}

// QuotaUsageShare is one product's share of a usage total the provider meters
// as a whole. A share is not a limit of its own, so it is not a window.
type QuotaUsageShare struct {
	Name         string   `json:"name"`
	SharePercent *float64 `json:"share_percent,omitempty"`
}

// Plan expiry provenance. A credential's id_token only carries the subscription
// window recorded at its last upstream subscription check, so a freshly minted
// token can still describe an already-superseded period. Callers must therefore
// keep a live reading distinguishable from that snapshot.
const (
	// PlanSourceLiveSubscription is a subscription window read from the provider's
	// live subscription endpoint during this refresh.
	PlanSourceLiveSubscription = "live_subscription"
	// PlanSourceCredentialSnapshot is the window embedded in the credential's
	// id_token. It is a lower bound of the real expiry: upstream only ever moves
	// the window forward, so a stale snapshot can understate it but never
	// overstate it.
	PlanSourceCredentialSnapshot = "credential_snapshot"
)

// Upstream-reported subscription billing cadences.
const (
	BillingPeriodWeekly    = "weekly"
	BillingPeriodMonthly   = "monthly"
	BillingPeriodQuarterly = "quarterly"
	BillingPeriodYearly    = "yearly"
)

// QuotaPlan represents the normalized subscription plan and tier.
type QuotaPlan struct {
	IsSubscriptionActive *bool            `json:"subscription_active,omitempty"`
	PlanType             string           `json:"plan_type"`                // e.g. "pro", "plus", "ultra", "team", "free"
	PlanLabel            string           `json:"plan_label"`               // e.g. "Pro 200", "Pro", "Ultra", "Team"
	Tier                 string           `json:"tier"`                     // "elite", "premium", "standard", "free", "unknown"
	StartsAtMS           *int64           `json:"starts_at_ms,omitempty"`   // epoch ms
	ExpiresAtMS          *int64           `json:"expires_at_ms,omitempty"`  // epoch ms
	BillingPeriod        string           `json:"billing_period,omitempty"` // "weekly", "monthly", "quarterly", "yearly"
	ExpiresLabel         string           `json:"expires_label,omitempty"`
	ExtraUsage           *QuotaExtraUsage `json:"extra_usage,omitempty"`

	// ExpiresSource names where ExpiresAtMS came from; see the PlanSource
	// constants. Empty on snapshots written before provenance was tracked.
	ExpiresSource string `json:"expires_source,omitempty"`
	// IsAutoRenewing reports whether upstream says the plan will renew. Nil when
	// the source does not expose it.
	IsAutoRenewing *bool `json:"auto_renews,omitempty"`
	// Credits is the account's prepaid credit standing. Nil when the provider
	// reports none.
	Credits *QuotaCredits `json:"credits,omitempty"`
	// Balances are dollar allowances outside the plan's windows.
	Balances []QuotaBalance `json:"balances,omitempty"`
	// UsageBreakdown splits the plan's shared usage by product.
	UsageBreakdown []QuotaUsageShare `json:"usage_breakdown,omitempty"`
	// Metrics are the figures a plugin publishes beside its windows (its quota
	// summary), in the order it lists them.
	Metrics []QuotaMetric `json:"metrics,omitempty"`
}

// QuotaMetric is one figure of a plugin's quota summary, such as its credit
// balance. Format says how Value reads ("number", "currency", "percent").
type QuotaMetric struct {
	Key      string  `json:"key"`
	Label    string  `json:"label"`
	Value    float64 `json:"value"`
	Unit     string  `json:"unit,omitempty"`
	Format   string  `json:"format,omitempty"`
	Currency string  `json:"currency,omitempty"`
}

// QuotaCredits is a prepaid credit balance, or the statement that credits are
// unlimited. Balance is upstream's decimal text and is empty when unlimited.
type QuotaCredits struct {
	Balance     string `json:"balance,omitempty"`
	IsUnlimited bool   `json:"unlimited,omitempty"`
}

// CodexResetCredit represents an individual Codex rate limit reset credit.
type CodexResetCredit struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	GrantedAtMS *int64 `json:"granted_at_ms,omitempty"`
	ExpiresAtMS *int64 `json:"expires_at_ms,omitempty"`
}

// CodexResetCreditsInfo contains summary of rate limit reset credits for Codex.
type CodexResetCreditsInfo struct {
	AvailableCount           int                `json:"available_count"`
	ApplicableAvailableCount int                `json:"applicable_available_count"`
	Credits                  []CodexResetCredit `json:"credits,omitempty"`
	Error                    string             `json:"error,omitempty"`
	// hasAvailableCount separates a published zero from a payload that states no
	// count, which the wire value alone cannot do.
	hasAvailableCount bool
}

// ActiveCooldown represents CPA-correlated cooldown or rate-limit event for an auth index.
type ActiveCooldown struct {
	IsActive          bool   `json:"is_active"`
	Reason            string `json:"reason,omitempty"`
	RecoverAtMS       *int64 `json:"recover_at_ms,omitempty"`
	RetryAfterSeconds *int64 `json:"retry_after_seconds,omitempty"`
	CorrelatedAtMS    *int64 `json:"correlated_at_ms,omitempty"`
	RetryAtMS         *int64 `json:"retry_at_ms,omitempty"`
	BackoffLevel      int    `json:"backoff_level,omitempty"`
	Model             string `json:"model,omitempty"`
}

// QuotaRecommendation represents intelligent, actionable status and guidance.
type QuotaRecommendation struct {
	Status   string `json:"status"`   // "healthy", "warning", "exhausted", "cooldown", "needs_reauth", "credits_available", "idle", "unpublished"
	Priority string `json:"priority"` // "critical", "high", "medium", "low", "none"
	Action   string `json:"action"`   // "refresh", "clear_cooldown", "redeem_credit", "reauth", "none"
	Reason   string `json:"reason"`
}

// QuotaCapabilities flags which operations are supported for this credential.
type QuotaCapabilities struct {
	RefreshSupported       bool `json:"refresh_supported"`
	ClearCooldownSupported bool `json:"clear_cooldown_supported"`
	ResetCreditSupported   bool `json:"reset_credit_supported"`
	// AutoPauseSupported reports that this credential's windows gate the whole
	// schedule -- one account-wide 5-hour or weekly window, not a pool per model
	// group -- so pausing on a threshold cannot strand capacity it still serves.
	AutoPauseSupported bool `json:"auto_pause_supported"`
}

// Quota reading statuses that mean more than the window arithmetic does.
//
// A credential's status is recomputed on every read, so only the one that records what the last
// read produced is persisted and consulted again.
const (
	// QuotaStatusUnpublished marks a read that succeeded while the provider published no quota
	// window. It is stored on the observation and seeded back into evaluation, because it is
	// evidence about the provider rather than about the absence of a read: without it the console
	// cannot tell a credential whose read returned nothing from one that was never read, and it
	// asks the operator to repeat the read that already happened.
	QuotaStatusUnpublished = "unpublished"
)

// NormalizedQuota is the unified DTO representing all quota dimensions for a credential.
type NormalizedQuota struct {
	WarmupEvidence *warmup.Observation    `json:"warmup_evidence,omitempty"`
	AuthIndex      string                 `json:"auth_index"`
	Name           string                 `json:"name"`
	Type           string                 `json:"type"`
	Provider       string                 `json:"provider"`
	Disabled       bool                   `json:"disabled"`
	Status         string                 `json:"status"` // "idle", "loading", "healthy", "warning", "exhausted", "error", "stale", "unpublished"
	ObservedAtMS   int64                  `json:"observed_at_ms"`
	Plan           *QuotaPlan             `json:"plan,omitempty"`
	Windows        []QuotaWindow          `json:"windows"`
	ResetCredits   *CodexResetCreditsInfo `json:"reset_credits,omitempty"`
	// ResetGrants lists Anthropic rate-limit reset grants beside the Claude
	// quota, display-only: claiming one spends an entitlement and is out of scope.
	ResetGrants []ClaudeResetGrant `json:"reset_grants,omitempty"`
	// ResetGrantsObserved reports that a supplementary Claude reset-grants read
	// succeeded, so an empty grant list is distinguishable from an unavailable read.
	ResetGrantsObserved bool `json:"reset_grants_observed,omitempty"`
	// ResetGrantsError carries a short sanitized status code when the supplementary
	// Claude reset-grants read failed, so a refusal or outage is not mistaken for zero.
	ResetGrantsError string           `json:"reset_grants_error,omitempty"`
	ActiveCooldown   *ActiveCooldown  `json:"active_cooldown,omitempty"`
	ModelCooldowns   []ActiveCooldown `json:"model_cooldowns,omitempty"`
	// ExhaustedPools lists independent quota pools at 0% while at least one
	// other pool still has remaining capacity.
	ExhaustedPools []string            `json:"exhausted_pools,omitempty"`
	Recommendation QuotaRecommendation `json:"recommendation"`
	Capabilities   QuotaCapabilities   `json:"capabilities"`
	RawSignals     map[string]string   `json:"raw_signals,omitempty"`
	Error          string              `json:"error,omitempty"`
	// RateLimit is set when the provider refused the read for asking too often. It schedules the
	// next read and never leaves the process: the reading's Error already tells the operator.
	RateLimit *RateLimitSignal `json:"-"`
	// HasFailedRead separates forecast eligibility from cooldown presentation.
	HasFailedRead bool `json:"-"`
	// IsDeferred marks a reading answered without a read; see Service.DeferredReading.
	IsDeferred bool `json:"-"`
	// ClaudeProfileObserved reports that this reading received a live response from
	// Claude's profile endpoint, so the provider gate only stamps profile freshness on success.
	ClaudeProfileObserved bool `json:"-"`
}

// QuotaOverviewSummary provides fleet-wide counts and stats.
type QuotaOverviewSummary struct {
	TotalCredentials  int    `json:"total_credentials"`
	HealthyCount      int    `json:"healthy_count"`
	WarningCount      int    `json:"warning_count"`
	ExhaustedCount    int    `json:"exhausted_count"`
	CooldownCount     int    `json:"cooldown_count"`
	AttentionCount    int    `json:"attention_count"`
	SoonestRecoveryMS *int64 `json:"soonest_recovery_ms,omitempty"`
}

// QuotaOverviewResponse is the API response for the quota overview endpoint.
type QuotaOverviewResponse struct {
	Summary QuotaOverviewSummary `json:"summary"`
	Quotas  []NormalizedQuota    `json:"quotas"`
}
