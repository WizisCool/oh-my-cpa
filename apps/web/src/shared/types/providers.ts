import type { TrafficBucket } from './dashboard';

export interface ClientAPIKeyItem {
  index: number;
  /** The key's display mask, or the key itself for a reader that opted in to the
   *  values (`?include_keys=true`, which only the key page does: it joins this list
   *  against the draft it edits, by the key text). Every other reader renders the
   *  mask, so it never has to hold a credential. */
  key: string;
  /** Legacy keys-page identity, computed under the "client-key" purpose. It does
   *  not match any usage record. */
  fingerprint: string;
  /** The identity this key has in the usage records (`api_group_key`), derived
   *  under the "usage-api-key" purpose. Only this value joins to a request, so it
   *  is what an alias is stored against and what "view requests" filters by.
   *  Absent when the fingerprint could not be computed. */
  usage_fingerprint?: string;
  length: number;
  /** Operator-assigned name; absent when the key is unnamed. */
  alias?: string;
  /** Version a rename must cite; 0 when no alias exists. */
  alias_version: number;
}

/** One key's observed traffic within the queried window. */
export interface ClientKeyUsageItem {
  key_fingerprint: string;
  requests: number;
  failed: number;
  total_tokens: number;
  /** 0 when the window holds no matching record. */
  last_used_ms: number;
  /** The same traffic on the response's `bucket_ms` grid, ascending, idle buckets omitted. */
  buckets?: TrafficBucket[];
}

/** A present empty block opts in; omitted/null subfields inherit group values. */
export interface ProviderConnectionPoolSettings {
  enabled?: boolean | null;
  idle_conn_timeout?: string | null;
  max_idle_conns_per_host?: number | null;
}

export interface ProviderConnectionPoolGroup {
  group_name?: string;
  group_size: number;
  defaults: ProviderConnectionPoolSettings | null;
}

/** CPA's four-state image generation setting (`false | true | "chat" | "passthrough"`). */
export const DISABLE_IMAGE_GENERATION_MODES = ['false', 'true', 'chat', 'passthrough'] as const;
export type DisableImageGenerationMode = (typeof DISABLE_IMAGE_GENERATION_MODES)[number];

/** Codex connection/key override: `'inherit'` delegates to the enclosing scope (group -> global). */
export const DISABLE_IMAGE_GENERATION_OVERRIDES = ['inherit', ...DISABLE_IMAGE_GENERATION_MODES] as const;
export type DisableImageGenerationOverride = (typeof DISABLE_IMAGE_GENERATION_OVERRIDES)[number];

export interface ProviderKeyEntry {
  connection_pool?: ProviderConnectionPoolSettings | null;
  effective_connection_pool?: ProviderConnectionPoolSettings | null;
  /** Codex-only: stored per-key override for `disable-image-generation`. */
  disable_image_generation?: DisableImageGenerationOverride;
  index: number;
  api_key: string;
  account_id?: string;
  proxy_url?: string;
  weight?: number;
}

export interface ThinkingSupportConfig {
  levels?: string[];
}

/**
 * A model entry's settings beyond its name, alias, image flag and thinking levels. On a save it
 * states the whole entry: a setting left out is cleared.
 */
export interface ProviderModelOptions {
 openapi?: boolean;
  display_name?: string;
  max_context_length?: number;
  force_mapping?: boolean;
  is_compat?: boolean;
  support_configuration_update?: boolean;
  input_modalities?: string[];
  output_modalities?: string[];
  use_max_completion_tokens?: boolean;
  thinking_min?: number;
  thinking_max?: number;
  thinking_zero_allowed?: boolean;
  thinking_dynamic_allowed?: boolean;
}

/** The model settings only some families' entries have; the rest exist on every family. */
export type ProviderModelOptionField =
 | 'openapi'
  | 'max_context_length'
  | 'is_compat'
  | 'support_configuration_update'
  | 'modalities'
  | 'use_max_completion_tokens';

export interface ProviderModelItem {
  name: string;
  alias?: string;
  image?: boolean;
  thinking?: ThinkingSupportConfig;
  options?: ProviderModelOptions;
}

/** How a provider treats a setting the gateway also has globally. */
export type ProviderOverride = 'inherit' | 'enabled' | 'disabled';

export const PROVIDER_ERROR_RULE_ACTIONS = ['stop', 'stop-and-cooldown', 'continue', 'continue-and-cooldown'] as const;
export type ProviderErrorRuleAction = (typeof PROVIDER_ERROR_RULE_ACTIONS)[number];

/** One request-scoped error rule. `action` is a string because a stored rule may name an action
 *  this console does not know; such a rule is shown and kept, not rewritten. */
export interface ProviderErrorRule {
  status: number;
  match?: string[];
  match_regex?: string[];
  action: string;
}

export interface ProviderRuntimePolicy {
  cooling: ProviderOverride;
  /** Absent when the provider inherits the global retry count. */
  request_retry?: number;
  error_rules?: ProviderErrorRule[];
  /** Reported by the server; ignored on a write. */
  supports_error_rules?: boolean;
}

/** The request-behaviour switches a family has; a family reports only its own. */
export interface ProviderBehavior {
 openapi?: ProviderOverride;
 openapi_location?: string;
  alpha_search?: boolean;
  /** Codex and xAI: serve downstream WebSocket requests over the upstream WebSocket transport. */
  websockets?: boolean;
  /** Codex-only: convert plain HTTP /v1/responses requests onto the upstream WebSocket transport. */
  http_to_websockets?: boolean;
  codex_cloaking?: ProviderOverride;
  /** Codex-only: connection-level override for `multimedia.disable-image-generation`. */
  disable_image_generation?: DisableImageGenerationOverride;
  rebuild_mid_system_message?: boolean;
  /** Claude-only: trust the key's custom base URL with Anthropic native tool search. */
  native_tool_search?: boolean;
  support_prompt_cache_key?: boolean;
  /** Gemini and Interactions: preserve Vertex AI bare-Tink thought signatures for Vertex-backed relays. */
  allow_vertex_signatures?: boolean;
  /** Vertex-only: native Vertex Interactions API routing for the key. */
  interactions?: boolean;
  /** Vertex-only: stream function-call argument deltas for Responses and native Gemini. */
  stream_function_call_arguments?: boolean;
}

export type ProviderBehaviorSwitch = keyof ProviderBehavior;

export interface ProviderItem {
  connection_pool?: ProviderConnectionPoolGroup;
  id: string;
  /** Positional runtime IDs belonging to this grouped API connection, in stored group order. */
  connection_member_ids?: string[];
  family: string;
  name: string;
  /** The name this provider carries in CPA's own configuration, before any local
   *  custom name replaced it. CPA labels the usage queue with
   *  "openai-compatible-<upstream name>", so a stored request record joins on this
   *  rather than on the custom name. Absent for the families CPA labels by family. */
  upstream_name?: string;
  protocol: string;
  base_url?: string;
  /** Provider-level default `account-id` on `openai-compatibility` connections. */
  account_id?: string;
  /** Distinct non-empty effective `account-id` values configured across this connection's keys. */
  key_account_ids?: string[];
  /** The provider's own homepage. Oh My CPA management metadata rather than a CPA
   *  field, so it is stored beside the display name and always an absolute
   *  http/https URL or absent. */
  website?: string;
  test_model?: string;
  /** A stored account key reads this provider's balance (OpenRouter's management key). */
  balance_key_configured?: boolean;
  /** The stored account key's mask; the key itself is write-only. */
  balance_key_mask?: string;
  prefix?: string;
  priority?: number;
  disable_cooling?: boolean;
  auth_index?: string;
  /** Runtime auth index of every key the provider holds. A request record names the index of the
   *  key that served it, so this - not the family label - is what credits traffic to the row. */
  auth_indexes?: string[];
  /** Secret-free membership tokens for write preconditions when queried with connection=true:
   *  each key's live runtime auth_index, or a keyed-HMAC stored-key token when CPA omits one. */
  membership_tokens?: string[];
  models?: string[];
  model_entries?: ProviderModelItem[];
  disabled: boolean;
  key_configured: boolean;
  api_key?: string;
  key_entries?: ProviderKeyEntry[];
  headers?: Record<string, string>;
  proxy_configured?: boolean;
  runtime_policy?: ProviderRuntimePolicy;
  behavior?: ProviderBehavior;
}

export interface SaveProviderKeyItem {
  /** Omit to keep, null to remove, {} to opt in with inherited/default fields. */
  connection_pool?: ProviderConnectionPoolSettings | null;
  /** Codex-only: omit to keep, `'inherit'` to inherit group, or an explicit mode. */
  disable_image_generation?: DisableImageGenerationOverride;
  api_key?: string;
  account_id?: string;
  proxy_url?: string;
  source_index?: number;
  weight?: number;
}

export interface SaveProviderModelItem {
  name: string;
  alias?: string;
  image?: boolean;
  thinking?: ThinkingSupportConfig;
  options?: ProviderModelOptions;
}

export interface SaveProviderPayload {
  /** Edits the group default, independently of each key override. */
  connection_pool?: ProviderConnectionPoolSettings | null;
  family: string;
  expected_auth_index?: string;
  expected_auth_indexes?: string[];
  expected_name?: string;
  name: string;
  /** Provider-level default `account-id` for `openai-compatibility`; empty clears it. */
  account_id?: string;
  base_url?: string;
  prefix?: string;
  priority?: number;
  disable_cooling?: boolean;
  api_key?: string;
  keys?: SaveProviderKeyItem[];
  models?: string[];
  model_entries?: SaveProviderModelItem[];
  headers?: Record<string, string>;
  disabled?: boolean;
  /** Absent leaves the stored website alone; an empty string clears it. */
  website?: string;
  /** Absent preserves the saved choice; empty selects automatic. */
  test_model?: string;
  /** Write-only account key for the provider's balance: absent keeps the stored key, empty removes it. */
  balance_key?: string;
  /** Authoritative for cooling, retry and error rules when present; `disable_cooling` is then ignored. */
  runtime_policy?: ProviderRuntimePolicy;
  /** Sets only the switches it names. */
  behavior?: ProviderBehavior;
}

export interface DeepSeekCurrencyBalance {
  currency: string;
  total_balance: string;
  granted_balance: string;
  topped_up_balance: string;
}

export interface DeepSeekBalance {
  is_available: boolean;
  balances: DeepSeekCurrencyBalance[];
}

/** OpenRouter account credits, read with the provider's stored management key. */
export interface OpenRouterCredits {
  total_credits: number;
  total_usage: number;
  remaining_credits: number;
}

/** One OpenCode Go usage limit: the share of it used (0-100) and when it resets. */
export interface OpenCodeGoMeter {
  used_percent: number;
  is_limited: boolean;
  resets_at_ms: number;
}

/** OpenCode Go's three limits, read with the connection's API key: 5-hour (rolling), weekly and monthly. */
export interface OpenCodeGoUsage {
  rolling: OpenCodeGoMeter;
  weekly: OpenCodeGoMeter;
  monthly: OpenCodeGoMeter;
}

export type ProviderKeyBalanceStatus = 'ok' | 'error' | 'unfetched';

export interface ProviderKeyBalance {
  key_index: number;
  key_mask: string;
  status: ProviderKeyBalanceStatus;
  observed_at_ms?: number;
  error?: string;
  http_status?: number;
  deepseek?: DeepSeekBalance;
  openrouter?: OpenRouterCredits;
  opencode_go?: OpenCodeGoUsage;
}

export interface ProviderBalanceItem {
  provider_id: string;
  official_provider: 'deepseek' | 'openrouter' | 'opencode' | string;
  display_name: string;
  base_url: string;
  disabled?: boolean;
  keys: ProviderKeyBalance[];
}

export interface DeepSeekHolidayYear {
  year: number;
  off_days: string[];
}

export interface ProviderBalancesResponse {
  providers: ProviderBalanceItem[];
  persist_error?: string;
  deepseek_holidays?: DeepSeekHolidayYear[];
}

export interface RefreshProviderBalanceKeyInput {
  key_index?: number;
  api_key: string;
  proxy_url?: string;
}

export interface RefreshProviderBalancesPayload {
  provider_id?: string;
  provider_ids?: string[];
  include_disabled?: boolean;
  base_url?: string;
  api_key?: string;
  proxy_url?: string;
  key_index?: number;
  keys?: RefreshProviderBalanceKeyInput[];
  /** A draft provider's account key, for a provider whose balance needs one (OpenRouter). */
  balance_key?: string;
}

