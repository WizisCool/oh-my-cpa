import { ManagementQuotaObservation } from './managementAuthFile';

export interface QuotaWindow {
  id: string;
  label: string;
  group?: string;
  kind?: 'five_hour' | 'weekly' | 'daily' | 'monthly' | 'credit_usage' | 'model_scoped' | 'custom';
  /**
   * Which set of limits a window belongs to. `standard` is the credential's plan, `model` and
   * `group` are the per-model and per-family limits the provider publishes beside it, and
   * `code_review` is a separate allowance the provider meters outside the plan's windows.
   */
  scope: 'standard' | 'model' | 'group' | 'code_review';
  model?: string;
  model_families?: string[];
  used?: number;
  limit?: number;
  used_percent?: number;
  remaining_percent?: number;
  unlimited?: boolean;
  reset_at_ms?: number;
  reset_label?: string;
  period_hours?: number;
  reset_accuracy?: 'exact' | 'derived' | 'approximate';
  /** Per-window observation timestamp when partial live headers merge with carried prior windows. */
  observed_at_ms?: number;
  /** The provider's own words for the window's standing ("183 / 2,000 credits left"); a plugin's only amounts. */
  description?: string;
  /** A breakdown or other bucket that does not decide credential availability. */
  is_display_only?: boolean;
  /** What this deployment recorded for the credential in the window's current cycle, up to the observation. */
  usage?: QuotaWindowUsage;
  /** Estimated 100% full-window capacity scaled from recorded usage and used share. */
  capacity?: QuotaWindowCapacity;
  capacity_unavailable?: QuotaCapacityUnavailableReason;
}

export interface QuotaWindowUsage {
  from_ms: number;
  to_ms: number;
  requests: number;
  priced_requests: number;
  tokens: number;
  prompt_tokens?: number;
  cached_tokens?: number;
  cache_rate?: number;
  cost_nanos: number;
}

export interface QuotaWindowCapacity {
  basis: 'current_window' | 'previous_window' | 'pace';
  sample_requests: number;
  sample_priced_requests?: number;
  requests: number;
  tokens: number;
  cost_nanos?: number;
  cache_rate?: number;
}

/** One cycle of a window as the capacity details state it. */
export interface QuotaCapacityCycle {
  from_ms: number;
  reset_at_ms: number;
  /** The cycle's latest used share; for an earlier cycle, its last reading. */
  used_percent?: number;
  /** What this gateway recorded in the cycle. */
  usage?: QuotaWindowUsage;
}

export type QuotaCycleConfidence = 'high' | 'medium' | 'low' | 'unavailable';

export type QuotaCycleUncertaintyReason =
  | 'low_sample'
  | 'unattributed_jump'
  | 'partial_pricing'
  | 'unpriced'
  | 'mid_cycle_reset'
  | 'incomplete_observation'
  | 'prior_cycle_basis'
  | 'no_traffic'
  | 'usage_unavailable';

export interface QuotaCycleUnitValue {
  requests: number;
  tokens: number;
  cost_nanos?: number;
  is_partial_cost?: boolean;
}

export interface QuotaCycleValueTotals {
  basis?: 'current_window' | 'previous_window' | string;
  requests: number;
  tokens: number;
  cost_nanos?: number;
  is_partial_cost?: boolean;
}

export interface QuotaCycleInterval {
  from_ms: number;
  to_ms: number;
  from_percent: number;
  to_percent: number;
  delta_percent: number;
  requests: number;
  priced_requests: number;
  tokens: number;
  cost_nanos: number;
  per_percent?: QuotaCycleUnitValue;
  is_unattributed?: boolean;
  is_coarse_jump?: boolean;
  is_mid_cycle_reset?: boolean;
  is_from_cycle_start?: boolean;
}

export interface QuotaCycleLedgerEntry {
  from_ms: number;
  reset_at_ms: number;
  period_hours: number;
  is_current: boolean;
  plan_type?: string;
  plan_tier?: string;
  used_percent: number;
  unused_percent: number;
  first_observed_at_ms?: number;
  last_observed_at_ms: number;
  sample_count: number;
  usage: QuotaWindowUsage;
  per_percent?: QuotaCycleUnitValue;
  full_value?: QuotaCycleValueTotals;
  wasted?: QuotaCycleValueTotals;
  confidence: QuotaCycleConfidence;
  uncertainty_reasons?: QuotaCycleUncertaintyReason[];
  attributed_percent?: number;
  unattributed_percent?: number;
  intervals?: QuotaCycleInterval[];
}

export interface QuotaCycleHistorySummary {
  completed_cycles: number;
  estimable_cycles: number;
  avg_used_percent?: number;
  avg_unused_percent?: number;
  total_used_requests: number;
  total_used_tokens: number;
  total_used_cost_nanos?: number;
  total_full_cost_nanos?: number;
  total_wasted_cost_nanos?: number;
  total_wasted_tokens?: number;
  has_partial_cost?: boolean;
}

/** `GET /management/quota/{authIndex}/capacity?window=`: the cycle being read, the one before it, estimated full-window capacity, and the retained cycle ledger. */
export interface QuotaCapacityHistory {
  window_id: string;
  current: QuotaCapacityCycle | null;
  previous: QuotaCapacityCycle | null;
  capacity?: QuotaWindowCapacity;
  capacity_unavailable?: QuotaCapacityUnavailableReason;
  retained_cycle_limit?: number;
  cycles?: QuotaCycleLedgerEntry[];
  summary?: QuotaCycleHistorySummary;
}

export interface QuotaLedgerFleetSummary {
  total_windows: number;
  completed_wasted_cost_nanos?: number;
  completed_used_cost_nanos?: number;
  has_partial_cost?: boolean;
}

export interface QuotaLedgerFleetItem {
  auth_index: string;
  provider: string;
  oauth_provider?: string;
  display_name?: string;
  account_label?: string;
  plan_label?: string;
  plan_type?: string;
  plan_tier?: string;
  disabled?: boolean;
  window_id: string;
  window_label?: string;
  window_kind?: string;
  window_scope: string;
  window_model?: string;
  window_model_families?: string[];
  period_hours?: number;
  current?: QuotaCycleLedgerEntry;
  latest_completed?: QuotaCycleLedgerEntry;
  history_summary: QuotaCycleHistorySummary;
}

/** `GET /management/quota/ledger`: fleet-wide subscription quota value & unused-quota comparison. */
export interface QuotaLedgerFleetResponse {
  as_of_ms: number;
  retained_cycle_limit: number;
  summary: QuotaLedgerFleetSummary;
  items: QuotaLedgerFleetItem[];
}

export type QuotaSubscriptionCycleSource = 'live_subscription';

export type QuotaSubscriptionProjectionUnavailableReason =
  | 'no_traffic'
  | 'insufficient_elapsed'
  | 'usage_unavailable';

export interface QuotaSubscriptionPeriod {
  from_ms: number;
  to_ms: number;
  measured_at_ms?: number;
  elapsed_percent?: number;
  /** Request records behind the retention horizon could not split an edge, so usage was widened to whole fact buckets. */
  widened?: boolean;
  usage?: QuotaWindowUsage;
}

/** `GET /management/quota/{authIndex}/subscription-cycle`: actual consumption across subscription billing cycles plus pace projection. */
export interface QuotaSubscriptionCycleHistory {
  source: QuotaSubscriptionCycleSource;
  plan_label?: string;
  current: QuotaSubscriptionPeriod | null;
  previous: QuotaSubscriptionPeriod | null;
  projection?: QuotaWindowCapacity;
  projection_unavailable?: QuotaSubscriptionProjectionUnavailableReason;
}

export type QuotaCapacityUnavailableReason =
  | 'boundary_unknown'
  | 'expired'
  | 'no_reading'
  | 'low_usage'
  | 'no_traffic'
  | 'reset_mid_cycle'
  | 'scope_unknown'
  | 'history_unavailable'
  | 'usage_unavailable';

/** Paid usage beyond the plan; reported when it is off too. Amounts are in minor units. */
export interface QuotaExtraUsage {
  is_enabled: boolean;
  monthly_limit_cents: number;
  used_credits_cents: number;
  utilization_percent?: number;
  /** ISO 4217 code; absent means USD. */
  currency?: string;
  disabled_reason?: string;
  user_disabled?: boolean;
  spend_limit_reached?: boolean;
}

/** A dollar allowance beside the plan's windows; spending it does not exhaust the plan. */
export interface QuotaBalance {
  /** Upstream key; known ones have a localized name. */
  id: string;
  limit_usd?: number;
  used_usd?: number;
  remaining_usd?: number;
  utilization_percent?: number;
  reset_at_ms?: number;
}

/** One product's share of a usage total the provider meters as a whole. */
export interface QuotaUsageShare {
  name: string;
  share_percent?: number;
}

/** One figure of a plugin's quota summary; `format` says how `value` reads. */
export interface QuotaMetric {
  key: string;
  label: string;
  value: number;
  unit?: string;
  format?: string;
  currency?: string;
}

export interface QuotaPlan {
  /** Whether the provider reports an active subscription; absent when unknown. */
  subscription_active?: boolean;
  plan_type: string;
  plan_label: string;
  tier: 'elite' | 'premium' | 'standard' | 'free' | 'unknown';
  starts_at_ms?: number;
  expires_at_ms?: number;
  /** Authoritative upstream billing cadence when reported by the provider. */
  billing_period?: 'weekly' | 'monthly' | 'quarterly' | 'yearly';
  expires_label?: string;
  /** Where the expiry came from; absent on snapshots written before provenance was tracked. */
  expires_source?: 'live_subscription' | 'credential_snapshot';
  /** Whether upstream says the plan renews; absent when the source does not expose it. */
  auto_renews?: boolean;
  extra_usage?: QuotaExtraUsage;
  /** Prepaid credit standing; absent when the provider reports none. */
  credits?: QuotaCredits;
  balances?: QuotaBalance[];
  usage_breakdown?: QuotaUsageShare[];
  /** A plugin's quota summary, in the order it lists the figures. */
  metrics?: QuotaMetric[];
}

export interface QuotaCredits {
  /** Upstream's decimal text; absent when credits are unlimited. */
  balance?: string;
  unlimited?: boolean;
}

export interface CodexResetCredit {
  id: string;
  status: string;
  granted_at_ms?: number;
  expires_at_ms?: number;
}

export interface CodexResetCreditsInfo {
  available_count: number;
  applicable_available_count: number;
  credits?: CodexResetCredit[];
  error?: string;
}

// One Anthropic rate-limit reset grant, display-only. OMC lists grants beside
// the Claude quota; claiming one spends an entitlement and is not implemented.
export interface ClaudeResetGrant {
  id: string;
  label?: string;
  resets_total: number;
  resets_left: number;
  ends_at_ms?: number;
  clears?: string[];
}

export interface ActiveCooldown {
  is_active: boolean;
  reason?: string;
  recover_at_ms?: number;
  retry_after_seconds?: number;
  correlated_at_ms?: number;
  retry_at_ms?: number;
  backoff_level?: number;
  model?: string;
}

export interface QuotaRecommendation {
  status: 'healthy' | 'warning' | 'exhausted' | 'cooldown' | 'needs_reauth' | 'credits_available' | 'idle' | 'unpublished';
  priority: 'critical' | 'high' | 'medium' | 'low' | 'none';
  action: 'refresh' | 'clear_cooldown' | 'redeem_credit' | 'reauth' | 'none';
  reason: string;
}

export interface QuotaCapabilities {
  refresh_supported: boolean;
  clear_cooldown_supported: boolean;
  reset_credit_supported: boolean;
  /** This credential's windows gate its whole schedule, so a threshold pause cannot strand capacity. */
  auto_pause_supported: boolean;
}

/**
 * The last attempt to read a credential's quota, kept apart from the reading itself.
 *
 * A failed read never becomes an observation, so this is the only thing that can tell a page
 * "refreshed three minutes ago and it failed" while the numbers on screen are older than that.
 */
export interface QuotaRefreshAttempt {
  attempted_at_ms: number;
  outcome: 'succeeded' | 'failed';
  error?: string;
}

export interface QuotaAutoPause {
  is_active: boolean;
  reason_window?: 'five_hour' | 'weekly' | 'monthly' | string;
  used_percent: number;
  threshold_percent: number;
  paused_at_ms: number;
  reset_at_ms: number;
  recover_at_ms: number;
}

export interface QuotaItem {
  auth_index: string;
  name: string;
  type: string;
  provider: string;
  disabled: boolean;
  status: 'idle' | 'loading' | 'healthy' | 'warning' | 'exhausted' | 'cooldown' | 'error' | 'stale' | 'unpublished';
  observed_at_ms: number;
  plan?: QuotaPlan;
  windows: QuotaWindow[];
  reset_credits?: CodexResetCreditsInfo;
  reset_grants?: ClaudeResetGrant[];
  reset_grants_observed?: boolean;
  reset_grants_error?: string;
  active_cooldown?: ActiveCooldown;
  model_cooldowns?: ActiveCooldown[];
  /** Independent quota pools at 0% while at least one other pool still has capacity. */
  exhausted_pools?: string[];
  recommendation: QuotaRecommendation;
  capabilities: QuotaCapabilities;
  raw_signals?: Record<string, string>;
  error?: string;
  /** Absent until something has tried to read this credential; see QuotaRefreshAttempt. */
  last_refresh?: QuotaRefreshAttempt;
  /** Active OMC-managed proactive threshold pause, present only while auto-paused. */
  auto_pause?: QuotaAutoPause;

  // Backwards compatibility fields
  quota?: ManagementQuotaObservation;
  model_quotas?: Record<string, ManagementQuotaObservation>;
  quota_exceeded: boolean;
  quota_reason?: string;
  next_recover_at_ms?: number;
  next_retry_after_ms?: number;
}

export interface QuotaSnapshotHistoryItem {
  id: string;
  auth_index: string;
  provider: string;
  status: string;
  plan_type: string;
  plan_tier: string;
  windows_json: string;
  reset_credits_json?: string;
  observed_at_ms: number;
  created_at_ms: number;
}

export interface QuotaOverviewSummary {
  total_credentials: number;
  healthy_count: number;
  warning_count: number;
  exhausted_count: number;
  cooldown_count: number;
  attention_count: number;
  soonest_recovery_ms?: number;
}

export interface QuotaOverviewResponse {
  summary: QuotaOverviewSummary;
  quotas: QuotaItem[];
  total: number;
}

export interface CredentialQuotaDetailResponse {
  quota: QuotaItem;
  history: QuotaSnapshotHistoryItem[];
  model_quotas?: Record<string, ManagementQuotaObservation>;
  last_refresh?: QuotaRefreshAttempt;
  auto_pause?: QuotaAutoPause;
}
