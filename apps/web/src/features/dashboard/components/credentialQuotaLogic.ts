import type { TFunc } from '../../../shared/i18n';
import { credentialBrandIdentity, credentialProviderFamily, type CredentialBrandIdentity } from '../../../shared/types/credentialIdentity';
import { quotaWindowParts } from '../../quota/quotaWindowSelection';
import type { ManagementAuthFile } from '../../../shared/types/managementAuthFile';
import type { QuotaItem, QuotaWindow } from '../../../shared/types/quota';
import { evaluateQuotaWindows, groupScopeQuotaPool, quotaPartialExhaustionOf, resolveQuotaEvaluationPolicy } from '../../../shared/types/quotaPolicy';
import { credentialTitle } from '../../../shared/types/usageEventIdentity';

/*
 * This module reads the two management responses directly and shares no code with the credential
 * workspace. Keeping the dashboard's reading of the wire types to itself means the workspace can
 * change how it selects, labels or acts on quota without moving this panel.
 */

/**
 * What a credential can do for the next request, most urgent first.
 *
 * The first four cannot serve at all, and they are ordered by who has to act: a sign-in only the
 * operator can repeat, then the two that recover on their own clock, then a failure with no
 * recovery time to offer. `low` still serves and is the one worth knowing about before it stops.
 */
export type CredentialQuotaState = 'reauth' | 'cooldown' | 'exhausted' | 'problem' | 'model-cooldown' | 'low' | 'healthy' | 'unread';

const STATE_ORDER: CredentialQuotaState[] = ['reauth', 'cooldown', 'exhausted', 'problem', 'model-cooldown', 'low', 'healthy', 'unread'];
const BLOCKED_STATES = new Set<CredentialQuotaState>(['reauth', 'cooldown', 'exhausted', 'problem']);

/** The remaining shares at which a window stops reading as plentiful, and then as nearly spent. */
export const QUOTA_AMPLE_PERCENT = 70;
export const QUOTA_LOW_PERCENT = 25;

export type QuotaWindowPeriod = 'five_hour' | 'daily' | 'weekly' | 'monthly';

/** The share a window has left, 0-100, derived from usage when only that is published. */
export function quotaWindowRemaining(window: QuotaWindow): number | undefined {
  const remaining = window.remaining_percent ?? (window.used_percent != null ? 100 - window.used_percent : undefined);
  return remaining == null ? undefined : Math.round(Math.max(0, Math.min(100, remaining)));
}

/**
 * Which period a window meters. Providers that send no `kind` still send the hours it covers,
 * which is the language-independent fact a short label can be chosen from.
 */
export function quotaWindowPeriod(window: QuotaWindow): QuotaWindowPeriod | undefined {
  if (window.kind === 'five_hour' || window.kind === 'daily' || window.kind === 'weekly' || window.kind === 'monthly') return window.kind;
  const hours = window.period_hours;
  if (hours == null) return undefined;
  if (Math.abs(hours - 5) < 1) return 'five_hour';
  if (Math.abs(hours - 24) < 1) return 'daily';
  if (Math.abs(hours - 168) < 1) return 'weekly';
  if (hours >= 24 * 28 && hours <= 24 * 31) return 'monthly';
  return undefined;
}

const PERIOD_ORDER: (QuotaWindowPeriod | undefined)[] = ['five_hour', 'daily', 'weekly', 'monthly', undefined];

/**
 * Which of a row's two places a window takes: the short one for limits that refill within a day,
 * the long one for the weekly and monthly ones. A period with no name is placed by its hours, and
 * one without hours takes whichever place is free.
 */
function slotOf(window: QuotaWindow): 0 | 1 | undefined {
  const period = quotaWindowPeriod(window);
  if (period === 'five_hour' || period === 'daily') return 0;
  if (period === 'weekly' || period === 'monthly') return 1;
  if (window.period_hours != null) return window.period_hours <= 24 ? 0 : 1;
  return undefined;
}

function familyOf(window: QuotaWindow): string {
  return window.scope === 'group' ? `group:${quotaWindowParts(window).group}` : window.scope === 'model' ? `model:${window.model || window.label}` : window.scope;
}

/**
 * The family a row reads - the credential's own plan when it publishes one, otherwise the first
 * available family the provider reports (skipping exhausted pools on independent-pool providers
 * while other pools still serve) - placed into its two fixed slots, short limit first. A slot the
 * credential has no limit for stays empty, so every row's five-hour reading sits under the one
 * above it whichever limits each credential reports. Per-model and side allowances belong to the
 * workspace's detail view.
 */
function pickRowWindows(
  windows: QuotaWindow[],
  item?: Pick<QuotaItem, 'provider' | 'type' | 'plan' | 'windows'>,
): [QuotaWindow?, QuotaWindow?] {
  let first = windows.find((window) => window.scope === 'standard');
  if (!first && windows.length > 0) {
    const policy = item ? resolveQuotaEvaluationPolicy(item) : undefined;
    if (policy?.mode === 'independent_pools') {
      const evaluation = evaluateQuotaWindows({ ...item, windows }, [policy]);
      if (!evaluation.isAllExhausted && evaluation.exhaustedPoolKeys.size > 0) {
        const resolver = policy.poolOf ?? groupScopeQuotaPool;
        first = windows.find((window) => evaluation.availablePoolKeys.has(resolver(window).key))
          ?? windows.find((window) => !evaluation.exhaustedPoolKeys.has(resolver(window).key));
      }
    }
    first ??= windows[0];
  }
  if (!first) return [];
  const family = familyOf(first);
  const seenIds = new Set<string>();
  const candidates = windows
    .filter((window) => familyOf(window) === family)
    .filter((window) => {
      if (!window.id) return true;
      if (seenIds.has(window.id)) return false;
      seenIds.add(window.id);
      return true;
    })
    .sort((left, right) => PERIOD_ORDER.indexOf(quotaWindowPeriod(left)) - PERIOD_ORDER.indexOf(quotaWindowPeriod(right)));
  const slots: [QuotaWindow?, QuotaWindow?] = [];
  const unplaced: QuotaWindow[] = [];
  for (const window of candidates) {
    const slot = slotOf(window);
    if (slot === undefined) unplaced.push(window);
    else if (!slots[slot]) slots[slot] = window;
  }
  for (const window of unplaced) {
    if (!slots[0]) slots[0] = window;
    else if (!slots[1]) slots[1] = window;
  }
  return slots;
}

/**
 * The name a row prints: the operator's own name for the credential, else the account behind it in
 * the console's one mask, else the file name when it reports no account.
 *
 * The dashboard is screenshotted and shared like the request list, so it prints the mask every
 * other surface prints; the whole address stays in the credential workspace, whose row reveal owns
 * it. Masking where the row is built means the label and its tooltip cannot disagree.
 */
function credentialLabel(file: ManagementAuthFile): string {
  return credentialTitle(file) || (file.name || '').trim() || '—';
}

function isDisabled(file: ManagementAuthFile): boolean {
  return file.disabled === true || file.status?.trim().toLowerCase() === 'disabled';
}

function isUnavailable(file: ManagementAuthFile): boolean {
  return file.unavailable === true || file.status?.trim().toLowerCase() === 'error';
}

export interface CredentialQuotaRow {
  key: string;
  fileName: string;
  /** The masked account when the credential names one, otherwise its file name. */
  primary: string;
  /** The issuing portal over the credential family, so the row draws the brand that issued it. */
  credential: CredentialBrandIdentity;
  state: CredentialQuotaState;
  /** The credential's own model family in two fixed places: the short limit, then the long one. */
  slots: [QuotaWindow?, QuotaWindow?];
  /** The tightest of `slots`, which is the limit that stops the credential first. */
  bindingWindow?: QuotaWindow;
  remainingPercent?: number;
  /** When a blocked credential serves again, where the gateway or the provider stated it. */
  recoverAtMS?: number;
  /** The gateway's own words for a problem, for the reader who wants the cause. */
  detail?: string;
  recommendationStatus?: string;
  recommendationReason?: string;
  itemStatus?: string;
  exhaustedPools?: string[];
  hasKnownAvailablePool?: boolean;
}

export interface CredentialQuotaBoard {
  /** Every enabled credential, most urgent first. */
  rows: CredentialQuotaRow[];
  servingCount: number;
  blockedCount: number;
  disabledCount: number;
}

export function isCredentialQuotaBlocked(state: CredentialQuotaState): boolean {
  return BLOCKED_STATES.has(state);
}

export function resolveCredentialQuotaStatusDetail(row: CredentialQuotaRow, t: TFunc): string | undefined {
  if (row.detail) return row.detail;
  if (
    row.exhaustedPools
    && row.exhaustedPools.length > 0
    && row.state !== 'cooldown'
    && row.state !== 'reauth'
    && row.state !== 'problem'
    && row.itemStatus !== 'stale'
    && row.itemStatus !== 'error'
  ) {
    const descKey = row.hasKnownAvailablePool ? 'quota.partial_exhausted_desc' : 'quota.partial_exhausted_unknown_desc';
    return t(descKey, { pools: row.exhaustedPools.join(', ') });
  }
  if (row.recommendationReason && !/[^\x00-\x7f]/.test(row.recommendationReason)) {
    return row.recommendationReason;
  }
  switch (row.recommendationStatus) {
    case 'cooldown':
      return t('quota.cooldown_active_desc');
    case 'needs_reauth':
      return t('recovery.sign_in_hint');
    case 'exhausted':
      return t('quota.status_exceeded');
    case 'credits_available':
      return row.remainingPercent === 0 || row.itemStatus === 'exhausted'
        ? t('quota.status_exceeded')
        : t('quota.low_quota_hint');
    case 'idle':
      return t('quota.not_observed_yet');
    case 'unpublished':
      return t('quota.usage_not_published');
    case 'warning':
      if (row.itemStatus === 'stale') return t('quota.reading_outlived_reset');
      if (row.itemStatus === 'error' || row.state === 'problem') return t('quota.reading_failed');
      if (row.exhaustedPools && row.exhaustedPools.length > 0) {
        const descKey = row.hasKnownAvailablePool ? 'quota.partial_exhausted_desc' : 'quota.partial_exhausted_unknown_desc';
        return t(descKey, { pools: row.exhaustedPools.join(', ') });
      }
      return t('quota.low_quota_hint');
    default:
      return row.state === 'problem' ? t('quota.reading_failed') : undefined;
  }
}

function resolveState(
  file: ManagementAuthFile,
  item: QuotaItem | undefined,
  remainingPercent: number | undefined,
  isAllPoolsExhausted = true,
): CredentialQuotaState {
  if (item?.recommendation?.action === 'reauth' || item?.recommendation?.status === 'needs_reauth') return 'reauth';
  if (item?.active_cooldown?.is_active || item?.status === 'cooldown') return 'cooldown';
  if ((item?.status === 'exhausted' || remainingPercent === 0) && isAllPoolsExhausted) return 'exhausted';
  if (isUnavailable(file) || item?.status === 'error') return 'problem';
  if ((item?.model_cooldowns?.length ?? 0) > 0) return 'model-cooldown';
  if (remainingPercent == null) return 'unread';
  return remainingPercent < QUOTA_LOW_PERCENT ? 'low' : 'healthy';
}

/**
 * An exhausted credential serves again once every spent window in a required group has reset;
 * for independent-pool providers it resumes as soon as the earliest exhausted pool finishes resetting.
 */
function resolveRecovery(state: CredentialQuotaState, item: QuotaItem | undefined, windows: QuotaWindow[]): number | undefined {
  if (state === 'cooldown') return item?.active_cooldown?.recover_at_ms ?? item?.next_recover_at_ms;
  if (state !== 'exhausted') return undefined;
  const policy = item ? resolveQuotaEvaluationPolicy(item) : undefined;
  if (policy?.mode === 'independent_pools' && (item?.windows.length ?? 0) > 0) {
    const resolver = policy.poolOf ?? groupScopeQuotaPool;
    const byPool = new Map<string, { resets: number[]; hasMissingReset: boolean }>();
    for (const window of item!.windows) {
      if (quotaWindowRemaining(window) !== 0) continue;
      const poolKey = resolver(window).key;
      if (!poolKey) continue;
      let entry = byPool.get(poolKey);
      if (!entry) {
        entry = { resets: [], hasMissingReset: false };
        byPool.set(poolKey, entry);
      }
      if (window.reset_at_ms) entry.resets.push(window.reset_at_ms);
      else entry.hasMissingReset = true;
    }
    const poolRecoveries: number[] = [];
    for (const entry of byPool.values()) {
      if (entry.hasMissingReset || entry.resets.length === 0) continue;
      poolRecoveries.push(Math.max(...entry.resets));
    }
    if (poolRecoveries.length > 0) return Math.min(...poolRecoveries);
    const fallbackRecoveries = [...byPool.values()]
      .filter((entry) => entry.resets.length > 0)
      .map((entry) => Math.max(...entry.resets));
    return fallbackRecoveries.length > 0 ? Math.min(...fallbackRecoveries) : undefined;
  }
  const resets = windows
    .filter((window) => quotaWindowRemaining(window) === 0 && window.reset_at_ms)
    .map((window) => window.reset_at_ms!);
  return resets.length > 0 ? Math.max(...resets) : undefined;
}

/**
 * Joins the credential list with its stored quota readings into one urgency-ordered board.
 *
 * The dashboard asks one question of a credential fleet - what can still serve, and what is about
 * to stop - so the order is the answer: on a deployment with fifty credentials the handful that
 * need a decision are the rows in view, and the healthy remainder is a scroll away. Disabled credentials are
 * the operator's own decision and are only counted; the runtime entries CPA lists for configured
 * API keys are not subscriptions and carry no quota, so they are left to the provider table.
 */
export function buildCredentialQuotaBoard(
  files: ManagementAuthFile[],
  quotas: QuotaItem[],
  multiPortalKeys?: ReadonlySet<string>,
): CredentialQuotaBoard {
  const quotaByAuthIndex = new Map<string, QuotaItem>();
  for (const item of quotas) {
    if (item.auth_index && !quotaByAuthIndex.has(item.auth_index)) quotaByAuthIndex.set(item.auth_index, item);
  }

  const rows: CredentialQuotaRow[] = [];
  let disabledCount = 0;
  for (const file of files) {
    if (file.runtime_only) continue;
    if (isDisabled(file)) {
      disabledCount += 1;
      continue;
    }
    const item = file.auth_index ? quotaByAuthIndex.get(file.auth_index) : undefined;
    const evaluation = item ? evaluateQuotaWindows(item) : undefined;
    const slots = pickRowWindows(item?.windows.filter((window) => !window.is_display_only) ?? [], item);
    const windows = slots.filter((window): window is QuotaWindow => window !== undefined);
    let bindingWindow: QuotaWindow | undefined;
    let remainingPercent: number | undefined;
    for (const window of windows) {
      const remaining = quotaWindowRemaining(window);
      if (remaining != null && (remainingPercent == null || remaining < remainingPercent)) {
        remainingPercent = remaining;
        bindingWindow = window;
      }
    }
    const isAllPoolsExhausted = evaluation?.hasReadable ? evaluation.isAllExhausted : true;
    const state = resolveState(file, item, remainingPercent, isAllPoolsExhausted);
    const partial = item ? quotaPartialExhaustionOf(item) : undefined;
    rows.push({
      key: file.auth_index || file.name,
      fileName: file.name,
      primary: credentialLabel(file),
      credential: credentialBrandIdentity(credentialProviderFamily(file), file, multiPortalKeys),
      state,
      slots,
      bindingWindow,
      remainingPercent,
      recoverAtMS: resolveRecovery(state, item, windows),
      detail: (file.status_message || item?.error || '').trim() || undefined,
      recommendationStatus: item?.recommendation?.status,
      recommendationReason: item?.recommendation?.reason?.trim() || undefined,
      itemStatus: item?.status,
      exhaustedPools: partial && partial.exhaustedPools.length > 0 ? partial.exhaustedPools : undefined,
      hasKnownAvailablePool: partial?.hasKnownAvailable,
    });
  }

  rows.sort((left, right) => (
    STATE_ORDER.indexOf(left.state) - STATE_ORDER.indexOf(right.state)
      || (left.remainingPercent ?? 101) - (right.remainingPercent ?? 101)
      || left.primary.localeCompare(right.primary, undefined, { numeric: true, sensitivity: 'base' })
  ));

  const blockedCount = rows.filter((row) => isCredentialQuotaBlocked(row.state)).length;
  return { rows, servingCount: rows.length - blockedCount, blockedCount, disabledCount };
}

/**
 * The credentials a live quota refresh can be asked about: enabled, addressable by an auth index
 * no other credential shares, and from a provider the gateway can read on demand.
 */
export function credentialQuotaRefreshTargets(files: ManagementAuthFile[], quotas: QuotaItem[]): string[] {
  const refreshable = new Set(
    quotas.filter((item) => item.auth_index && item.capabilities?.refresh_supported).map((item) => item.auth_index),
  );
  const occurrences = new Map<string, number>();
  for (const file of files) {
    if (file.auth_index) occurrences.set(file.auth_index, (occurrences.get(file.auth_index) ?? 0) + 1);
  }
  return files
    .filter((file) => !file.runtime_only && !isDisabled(file))
    .map((file) => file.auth_index ?? '')
    .filter((authIndex) => authIndex && occurrences.get(authIndex) === 1 && refreshable.has(authIndex));
}
