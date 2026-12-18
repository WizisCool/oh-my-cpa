import type { QuotaItem, QuotaWindow } from './quota';

export type QuotaPoolMode = 'all_required' | 'independent_pools';

export interface QuotaPoolIdentity {
  key: string;
  label: string;
}

export type QuotaPoolResolver = (window: QuotaWindow) => QuotaPoolIdentity;

export type QuotaEvaluationInput = Pick<QuotaItem, 'windows'> & Partial<Pick<QuotaItem, 'provider' | 'type' | 'plan' | 'exhausted_pools'>>;

export interface QuotaEvaluationPolicy {
  provider: string;
  mode: QuotaPoolMode;
  poolOf?: QuotaPoolResolver;
  matches?: (item: QuotaEvaluationInput) => boolean;
}

export const QUOTA_GROUP_LABEL_SEPARATOR = ' \u00b7 '; // separator-ok: parses the stored Antigravity label

/**
 * Provider-specific subscription quota evaluation strategies.
 *
 * Keep aligned with `quotaEvaluationPolicies` in `internal/quota/policy.go`.
 * Add, adjust, or remove entries here when upstream subscription policies change.
 */
function hasOnlyLegacyGroupWindows(item: QuotaEvaluationInput): boolean {
  let hasGroup = false;
  for (const window of item.windows ?? []) {
    const scope = (window.scope ?? '').trim().toLowerCase();
    if (scope === 'standard') return false;
    if (scope === 'group') hasGroup = true;
  }
  return hasGroup;
}

export const QUOTA_EVALUATION_POLICIES: readonly QuotaEvaluationPolicy[] = [
  {
    provider: 'antigravity',
    mode: 'independent_pools',
    poolOf: groupScopeQuotaPool,
  },
  {
    provider: 'google-ultra',
    mode: 'independent_pools',
    poolOf: groupScopeQuotaPool,
    // Keep independent-pool evaluation only for stored legacy per-model group
    // readings until a refresh replaces them with the pooled monthly window.
    matches: hasOnlyLegacyGroupWindows,
  },
];

export function groupScopeQuotaPool(window: QuotaWindow): QuotaPoolIdentity {
  const scope = (window.scope ?? '').trim().toLowerCase();
  if (scope === 'group') {
    const label = window.label ?? '';
    const sepIndex = label.indexOf(QUOTA_GROUP_LABEL_SEPARATOR);
    const group = (sepIndex >= 0 ? label.slice(0, sepIndex) : label).trim()
      || window.model_families?.join(', ').trim()
      || window.id.trim();
    return group ? { key: `group:${group.toLowerCase()}`, label: group } : { key: '', label: '' };
  }
  if (scope === 'model') {
    const name = (window.model || window.label || window.id).trim();
    return name ? { key: `model:${name.toLowerCase()}`, label: name } : { key: '', label: '' };
  }
  const normalizedScope = scope || 'standard';
  return { key: `scope:${normalizedScope}`, label: normalizedScope };
}

function normalizedQuotaProvider(item: Partial<Pick<QuotaItem, 'provider' | 'type'>>): string {
  const type = (item.type ?? '').trim().toLowerCase();
  const provider = (item.provider ?? '').trim().toLowerCase();
  if (type === 'antigravity' || provider === 'antigravity') return 'antigravity';
  if (
    type === 'google-ultra'
    || type === 'google_ultra'
    || type === 'google-ai-ultra'
    || provider === 'google-ultra'
    || provider === 'google_ultra'
    || provider === 'google-ai-ultra'
  ) {
    return 'google-ultra';
  }
  return provider || type;
}

function windowRemainingShare(window: QuotaWindow): number | undefined {
  const remaining = window.remaining_percent ?? (window.used_percent != null ? 100 - window.used_percent : undefined);
  return remaining != null && Number.isFinite(remaining) ? remaining : undefined;
}

export interface QuotaPoolEvaluation {
  policy: QuotaEvaluationPolicy;
  exhaustedPools: string[];
  exhaustedPoolKeys: Set<string>;
  availablePools: string[];
  availablePoolKeys: Set<string>;
  hasReadable: boolean;
  hasCapacity: boolean;
  isAllExhausted: boolean;
  isPartiallyExhausted: boolean;
  availableMinRemaining: number;
  overallMinRemaining: number;
}

export function resolveQuotaEvaluationPolicy(
  item: QuotaEvaluationInput,
  policies: readonly QuotaEvaluationPolicy[] = QUOTA_EVALUATION_POLICIES,
): QuotaEvaluationPolicy {
  const provider = normalizedQuotaProvider(item);
  for (const policy of policies) {
    const target = policy.provider.trim().toLowerCase();
    if (target && target !== provider) continue;
    if (policy.matches && !policy.matches(item)) continue;
    return policy;
  }
  return { provider, mode: 'all_required' };
}

export function evaluateQuotaWindows(
  item: QuotaEvaluationInput,
  policies: readonly QuotaEvaluationPolicy[] = QUOTA_EVALUATION_POLICIES,
): QuotaPoolEvaluation {
  const policy = resolveQuotaEvaluationPolicy(item, policies);
  const windows = item.windows?.filter((window) => !window.is_display_only) ?? [];
  if (windows.length === 0) {
    return {
      policy,
      exhaustedPools: [],
      exhaustedPoolKeys: new Set(),
      availablePools: [],
      availablePoolKeys: new Set(),
      hasReadable: false,
      hasCapacity: false,
      isAllExhausted: false,
      isPartiallyExhausted: false,
      availableMinRemaining: 100,
      overallMinRemaining: 100,
    };
  }

  if (policy.mode !== 'independent_pools') {
    let minRemaining = 100;
    let hasReadable = false;
    let hasUnstated = false;
    for (const window of windows) {
      const rem = windowRemainingShare(window);
      if (rem == null) {
        hasUnstated = true;
        continue;
      }
      if (!hasReadable || rem < minRemaining) minRemaining = rem;
      hasReadable = true;
    }
    return {
      policy,
      exhaustedPools: [],
      exhaustedPoolKeys: new Set(),
      availablePools: [],
      availablePoolKeys: new Set(),
      hasReadable,
      hasCapacity: hasReadable && !hasUnstated && minRemaining > 0,
      isAllExhausted: hasReadable && minRemaining <= 0,
      isPartiallyExhausted: false,
      availableMinRemaining: minRemaining,
      overallMinRemaining: minRemaining,
    };
  }

  const resolver = policy.poolOf ?? groupScopeQuotaPool;
  const pools: Array<{ key: string; label: string; minRemaining: number; hasReadable: boolean; hasUnstated: boolean }> = [];
  const byKey = new Map<string, number>();

  for (const window of windows) {
    const { key, label } = resolver(window);
    if (!key) continue;
    let idx = byKey.get(key);
    if (idx == null) {
      idx = pools.length;
      byKey.set(key, idx);
      pools.push({ key, label: label || key, minRemaining: 100, hasReadable: false, hasUnstated: false });
    }
    const rem = windowRemainingShare(window);
    const pool = pools[idx]!;
    if (rem == null) {
      pool.hasUnstated = true;
      continue;
    }
    if (!pool.hasReadable || rem < pool.minRemaining) pool.minRemaining = rem;
    pool.hasReadable = true;
  }

  const exhaustedPools: string[] = [];
  const exhaustedPoolKeys = new Set<string>();
  const availablePools: string[] = [];
  const availablePoolKeys = new Set<string>();
  let hasReadable = false;
  let hasCapacity = false;
  let availableMinRemaining = 100;
  let hasAvailableMin = false;
  let overallMinRemaining = 100;
  let hasOverallMin = false;

  for (const pool of pools) {
    if (!pool.hasReadable) continue;
    hasReadable = true;
    if (!hasOverallMin || pool.minRemaining < overallMinRemaining) {
      overallMinRemaining = pool.minRemaining;
      hasOverallMin = true;
    }
    if (pool.minRemaining <= 0) {
      exhaustedPools.push(pool.label);
      exhaustedPoolKeys.add(pool.key);
    } else {
      availablePools.push(pool.label);
      availablePoolKeys.add(pool.key);
      if (!hasAvailableMin || pool.minRemaining < availableMinRemaining) {
        availableMinRemaining = pool.minRemaining;
        hasAvailableMin = true;
      }
      if (!pool.hasUnstated) {
        hasCapacity = true;
      }
    }
  }

  const isAllExhausted = hasReadable && pools.length > 0 && exhaustedPools.length === pools.length;
  const isPartiallyExhausted = hasReadable && exhaustedPools.length > 0 && !isAllExhausted;
  return {
    policy,
    exhaustedPools,
    exhaustedPoolKeys,
    availablePools,
    availablePoolKeys,
    hasReadable,
    hasCapacity,
    isAllExhausted,
    isPartiallyExhausted,
    availableMinRemaining: isAllExhausted ? 0 : availableMinRemaining,
    overallMinRemaining,
  };
}

export interface QuotaPartialExhaustion {
  exhaustedPools: string[];
  hasKnownAvailable: boolean;
}

export function quotaPartialExhaustionOf(
  item: QuotaEvaluationInput | undefined,
  policies: readonly QuotaEvaluationPolicy[] = QUOTA_EVALUATION_POLICIES,
): QuotaPartialExhaustion {
  if (!item) return { exhaustedPools: [], hasKnownAvailable: false };
  const evaluation = evaluateQuotaWindows(item, policies);
  if (evaluation.hasReadable) {
    return {
      exhaustedPools: evaluation.isPartiallyExhausted ? evaluation.exhaustedPools : [],
      hasKnownAvailable: evaluation.hasCapacity,
    };
  }
  return {
    exhaustedPools: item.exhausted_pools && item.exhausted_pools.length > 0 ? item.exhausted_pools : [],
    hasKnownAvailable: false,
  };
}

export function quotaExhaustedPoolsOf(
  item: QuotaEvaluationInput | undefined,
  policies: readonly QuotaEvaluationPolicy[] = QUOTA_EVALUATION_POLICIES,
): string[] {
  return quotaPartialExhaustionOf(item, policies).exhaustedPools;
}

/** A gating window counts as spent under the same `<= 0` threshold as `evaluateQuotaWindows`. */
function isSpentWindow(window: QuotaWindow): boolean {
  if (window.is_display_only) return false;
  const remaining = windowRemainingShare(window);
  return remaining != null && remaining <= 0;
}

/**
 * When an exhausted credential serves again: once every spent gating window in a required group has
 * reset, or, for independent pools, as soon as the earliest exhausted pool across `item.windows`
 * finishes resetting (a single-pool view still resumes as soon as any pool recovers). `windows`
 * narrows the required-group branch to the windows a view draws; undefined when no reset time is known.
 */
export function quotaRecoveryAtMS(
  item: QuotaEvaluationInput,
  windows: readonly QuotaWindow[] = item.windows ?? [],
): number | undefined {
  const policy = resolveQuotaEvaluationPolicy(item);
  if (policy.mode === 'independent_pools' && (item.windows?.length ?? 0) > 0) {
    const evaluation = evaluateQuotaWindows(item, [policy]);
    if (evaluation.exhaustedPoolKeys.size === 0) return undefined;
    const resolver = policy.poolOf ?? groupScopeQuotaPool;
    const byPool = new Map<string, { resets: number[]; hasMissingReset: boolean }>();
    for (const window of item.windows) {
      if (!isSpentWindow(window)) continue;
      const poolKey = resolver(window).key;
      if (!poolKey || !evaluation.exhaustedPoolKeys.has(poolKey)) continue;
      const entry = byPool.get(poolKey) ?? { resets: [], hasMissingReset: false };
      byPool.set(poolKey, entry);
      if (window.reset_at_ms) entry.resets.push(window.reset_at_ms);
      else entry.hasMissingReset = true;
    }
    const pools = [...byPool.values()].filter((entry) => entry.resets.length > 0);
    const complete = pools.filter((entry) => !entry.hasMissingReset);
    const recoveries = (complete.length > 0 ? complete : pools).map((entry) => Math.max(...entry.resets));
    return recoveries.length > 0 ? Math.min(...recoveries) : undefined;
  }
  const resets = windows
    .filter((window) => isSpentWindow(window) && window.reset_at_ms)
    .map((window) => window.reset_at_ms!);
  return resets.length > 0 ? Math.max(...resets) : undefined;
}
