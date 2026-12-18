import dayjs from '../../shared/utils/time';
import type { TFunc } from '../../shared/i18n';
import type { ClaudeResetGrant, CodexResetCredit, QuotaItem, QuotaMetric, QuotaPlan, QuotaWindow } from '../../shared/types/quota';
import { formatUsd } from '../../shared/types/pricingDisplay';
import { quotaWindowFullName, quotaWindowKindOf } from './quotaWindowSelection';

const FIVE_HOURS_MS = 5 * 3_600_000;
// Absorbs integer-second reset truncation and minor clock skew at observation without masking
// active cycles observed shortly after starting.
const UNSTARTED_CODEX_WINDOW_TOLERANCE_MS = 5_000;
const RESET_CREDIT_CLOCK_MAX_DELAY_MS = 60_000;

const pad2 = (n: number): string => (n < 10 ? `0${n}` : String(n));

/**
 * Short absolute time used across the quota card, e.g. "09/30 01:05".
 * Numeric and locale-neutral on purpose so every language shares one layout.
 */
export function formatShortDateTime(ms: number): string {
  return Number.isFinite(ms) ? dayjs(ms).format('MM/DD HH:mm') : '--';
}

/** "GMT+8" style label for the effective OMC timezone (dynamically derived). */
export function formatGmtOffsetLabel(now: Date = new Date()): string {
  const totalMinutes = dayjs(now).utcOffset();
  const sign = totalMinutes >= 0 ? '+' : '-';
  const abs = Math.abs(totalMinutes);
  return `GMT${sign}${Math.floor(abs / 60)}${abs % 60 ? `:${pad2(abs % 60)}` : ''}`;
}

/**
 * Live countdown until `targetMS`, e.g. "in 4 hours" / "in 28 days".
 * Returns null once the target has passed (caller decides the expired copy).
 */
export function formatCountdown(targetMS: number, nowMS: number, t: TFunc): string | null {
  const diff = targetMS - nowMS;
  if (diff <= 0) return null;
  const totalMinutes = Math.ceil(diff / 60000);
  if (totalMinutes < 60) return t('quota.in_minutes', { n: totalMinutes });
  const hours = Math.floor(totalMinutes / 60);
  if (hours < 24) {
    const mins = totalMinutes % 60;
    return mins > 0 ? t('quota.in_hours_min', { h: hours, m: mins }) : t('quota.in_hours', { n: hours });
  }
  const days = Math.floor(hours / 24);
  const remH = hours % 24;
  return remH > 0 ? t('quota.in_days_min', { d: days, h: remH }) : t('quota.in_days', { n: days });
}

/**
 * An instant with its countdown in parentheses, "09/30 01:05 (24d left)"; the plain date when no
 * countdown applies (already expired / unknown target).
 */
export function formatTimeWithCountdown(targetMS: number, nowMS: number, t: TFunc): string {
  const date = formatShortDateTime(targetMS);
  const countdown = formatCountdown(targetMS, nowMS, t);
  return countdown ? t('quota.time_with_countdown', { time: date, countdown }) : date;
}

/**
 * Renewal cell for a plan whose expiry came from the credential's id_token
 * rather than a live subscription read. Upstream only ever moves that window
 * forward, so the recorded instant is a lower bound of the real expiry: it is
 * marked "≥" with its provenance and never given a countdown, which would read
 * as a verified deadline.
 */
export function formatSnapshotRenewalBound(targetMS: number): string {
  return `≥ ${formatShortDateTime(targetMS)}`;
}

/** Relative "x minutes ago" for observation timestamps; the console's one relative-age reading. */
export { formatTimeAgo as formatObservedAgo } from '../../shared/utils/format';

type QuotaShare = Partial<Pick<QuotaWindow, 'id' | 'remaining_percent' | 'used_percent' | 'unlimited'>>;

/** The share a window has left, clamped to 0-100, derived from usage when needed. */
export function quotaRemainingPercent(window: QuotaShare): number | undefined {
  if (window.unlimited) return undefined;
  const remaining = window.remaining_percent ?? (window.used_percent != null ? 100 - window.used_percent : undefined);
  if (remaining == null || !Number.isFinite(remaining)) return undefined;
  const scale = window.id === 'copilot_premium' ? 10 : 1;
  return Math.round(Math.max(0, Math.min(100, remaining)) * scale) / scale;
}

/** The remaining share of a window, as the progress bar prints it. */
export function quotaRemainingText(window: QuotaShare): string {
  const remaining = quotaRemainingPercent(window);
  return remaining == null ? '--' : `${remaining}%`;
}

/**
 * The marker a reset reading carries when upstream did not state the instant exactly.
 * One helper, so the row, the Drawer cell and the tooltip cannot disagree about it.
 */
export function resetAccuracyMarker(resetAccuracy?: string): string {
  return resetAccuracy && resetAccuracy !== 'exact' ? '~' : '';
}

/**
 * The short reset line under a list row's bar: the countdown alone, because the row has no
 * width for a date as well. The exact instant stays in the cell's tooltip.
 *
 * A derived or approximate instant keeps its `~` here too, and never turns into a bare
 * "recovered" claim once it passes: the row would otherwise assert a recovery that only an
 * exact upstream reset time can support. It falls back to what upstream itself stated.
 */
export function quotaResetCountdown(
  window: { reset_at_ms?: number; reset_label?: string; reset_accuracy?: string },
  nowMS: number,
  t: TFunc,
): string {
  const approximate = resetAccuracyMarker(window.reset_accuracy);
  if (!window.reset_at_ms) return window.reset_label ? `${approximate}${window.reset_label}` : '';
  const countdown = formatCountdown(window.reset_at_ms, nowMS, t);
  if (countdown) return `${approximate}${countdown}`;
  if (approximate) return window.reset_label ? `${approximate}${window.reset_label}` : '';
  return t('quota.recovered');
}

/**
 * Whether a Codex five-hour reading represents an unstarted (idle) window rather than an active
 * cycle.
 *
 * OpenAI's usage endpoint returns `used_percent: 0` both before a five-hour window starts (where
 * `reset_at` tracks `now + 5h` on every read) and after small requests start the window with usage
 * still rounding to `0%` (where `reset_at` is fixed to `start + 5h` and counts down). Only an
 * absent reset or one still ~5h out from the observation indicates an unstarted window; once the
 * reset has counted down below that window, both list and detail views must show the countdown.
 */
export function isUnusedFullCodexFiveHourWindow(
  provider: string | undefined,
  window: QuotaWindow,
  observedAtMS: number | undefined,
  nowMS: number,
): boolean {
  if (provider?.trim().toLowerCase() !== 'codex') return false;
  if (window.scope !== 'standard' || quotaWindowKindOf(window) !== 'five_hour') return false;
  if (window.used_percent !== 0 || (window.remaining_percent ?? 100) !== 100) return false;
  if (window.usage && window.usage.requests > 0) return false;
  if (window.reset_at_ms == null) return true;
  if (window.reset_at_ms <= nowMS) return false;
  const referenceMS = observedAtMS != null && observedAtMS > 0 ? observedAtMS : nowMS;
  return window.reset_at_ms - referenceMS >= FIVE_HOURS_MS - UNSTARTED_CODEX_WINDOW_TOLERANCE_MS;
}

/** The message an empty window list carries, as the dictionary key that states it. */
export type QuotaEmptyStateKey =
  | 'quota.credential_disabled'
  | 'quota.no_live_probe'
  | 'quota.usage_not_published'
  | 'quota.reading_failed'
  | 'quota.not_observed_yet';

/**
 * Which message a credential with no window carries.
 *
 * The cases are exclusive and ordered by who owns the reason: a disabled credential is not read at
 * all, a provider without a live probe has nothing to read, and the rest are all readings that were
 * attempted — upstream answered and published no window, the attempt failed, or nobody has tried
 * yet. They must not share copy: one is worth repeating, one has a failure to report, and the last
 * one already ran.
 */
export function quotaEmptyStateKey(
  item: Pick<QuotaItem, 'disabled' | 'capabilities' | 'status' | 'last_refresh'>,
): QuotaEmptyStateKey {
  if (item.disabled) return 'quota.credential_disabled';
  if (item.capabilities?.refresh_supported === false) return 'quota.no_live_probe';
  if (item.status === 'unpublished') return 'quota.usage_not_published';
  if (item.last_refresh?.outcome === 'failed') return 'quota.reading_failed';
  return 'quota.not_observed_yet';
}

/**
 * The localized name of a window kind, falling back to whatever the provider labelled it.
 */
export function quotaWindowLabel(kind: string | undefined, label: string | undefined, t: TFunc): string {
  if (kind === 'five_hour') return t('quota.window_five_hour');
  if (kind === 'weekly') return t('quota.window_weekly');
  if (kind === 'daily') return t('quota.window_daily');
  if (kind === 'monthly') return t('quota.window_monthly');
  if (kind === 'credit_usage') return t('quota.window_credit_usage');
  return label || '';
}

/**
 * Localizes the backend's sentinel unknown-plan label (`\u672a\u77e5\u5957\u9910`) without altering
 * custom/provider plan titles, beyond the trailing "plan" some providers add: it stands under
 * the console's own "Plan", so "Free plan" reads "Free" like every other provider's.
 */
export function quotaPlanLabel(plan: Pick<QuotaPlan, 'plan_label'> | undefined, t: TFunc): string | undefined {
  const raw = plan?.plan_label?.trim();
  if (!raw) return undefined;
  if (raw === '\u672a\u77e5\u5957\u9910') return t('quota.plan_unknown');
  return raw.replace(/\s+plan$/i, '') || raw;
}

/**
 * When a window resets, as "09/24 20:11 (4h left)". A derived or approximate instant
 * keeps its `~`, so a compact row cannot read as a verified deadline.
 */
export function quotaResetText(
  window: { reset_at_ms?: number; reset_label?: string; reset_accuracy?: string },
  nowMS: number,
  t: TFunc,
): string {
  const approximate = resetAccuracyMarker(window.reset_accuracy);
  if (window.reset_at_ms) return `${approximate}${formatTimeWithCountdown(window.reset_at_ms, nowMS, t)}`;
  return window.reset_label ? `${approximate}${window.reset_label}` : '';
}

/** A quota amount in its own currency; USD keeps the console's magnitude-aware format. */
/**
 * A plugin summary figure as its plugin means it: money only when the plugin names the currency
 * (a guessed one would print the amount in the wrong money), a percentage, or a count with its unit.
 */
export function formatQuotaMetric(metric: QuotaMetric): string {
  if (metric.format === 'currency' && metric.currency) return formatQuotaMoney(metric.value, metric.currency);
  if (metric.format === 'percent') return `${Math.round(metric.value * 10) / 10}%`;
  const figure = metric.value.toLocaleString('en-US', { maximumFractionDigits: 2 });
  return metric.unit ? `${figure} ${metric.unit}` : figure;
}

/**
 * A plugin's own words for a window's standing, in the console's language where their shape is
 * known ("183 / 2,000 credits left") and as written otherwise.
 */
export function quotaWindowDescription(window: Pick<QuotaWindow, 'description'>, t: TFunc): string | undefined {
  const text = window.description?.trim();
  if (!text) return undefined;
  const credits = /^([\d.,]+)\s*\/\s*([\d.,]+)\s+credits\s+left$/i.exec(text);
  return credits ? t('quota.credits_left', { left: credits[1], total: credits[2] }) : text;
}

/**
 * The payload a plugin reading was built from, as diagnostic lines: each bucket's standing in the
 * plugin's own words, then its summary. Empty for a reading that carries neither, which is every
 * built-in provider's, whose diagnostics are the upstream signals instead.
 */
export function quotaPayloadSummary(item: Pick<QuotaItem, 'windows' | 'plan'>): Array<[label: string, value: string]> {
  const windows = item.windows ?? [];
  const metrics = item.plan?.metrics ?? [];
  if (!windows.some((window) => window.description) && metrics.length === 0) return [];
  return [
    ...windows.map((window): [string, string] => [
      quotaWindowFullName(window),
      [
        quotaRemainingText(window),
        window.description,
        window.reset_at_ms ? new Date(window.reset_at_ms).toISOString() : '',
      ].filter(Boolean).join('\n'),
    ]),
    ...metrics.map((metric): [string, string] => [`summary.${metric.key || metric.label}`, formatQuotaMetric(metric)]),
  ];
}

export function formatQuotaMoney(amount: number | undefined, currency?: string): string {
  if (amount == null || !Number.isFinite(amount)) return '—';
  if (!currency || currency === 'USD') return formatUsd(amount);
  try {
    return new Intl.NumberFormat('en-US', { style: 'currency', currency }).format(amount);
  } catch {
    return `${amount.toFixed(2)} ${currency}`;
  }
}

function creditSortTimestamp(ms: number | undefined): number {
  return ms != null && Number.isFinite(ms) && ms > 0 ? ms : Number.MAX_SAFE_INTEGER;
}

function compareCreditID(left: string, right: string): number {
  if (left < right) return -1;
  if (left > right) return 1;
  return 0;
}

/**
 * Available Codex reset credits ordered soonest-expiring first so an operator can plan manual
 * redemptions without missing an earlier expiry; undated entries trail deterministically.
 */
export function orderCodexResetCredits(credits: readonly CodexResetCredit[] | undefined): CodexResetCredit[] {
  return (credits ?? [])
    .filter((credit) => !credit.status || credit.status.trim() === 'available')
    .slice()
    .sort((left, right) => {
      const expDiff = creditSortTimestamp(left.expires_at_ms) - creditSortTimestamp(right.expires_at_ms);
      if (expDiff !== 0) return expDiff;
      const grantDiff = creditSortTimestamp(left.granted_at_ms) - creditSortTimestamp(right.granted_at_ms);
      if (grantDiff !== 0) return grantDiff;
      return compareCreditID(left.id.trim(), right.id.trim());
    });
}

/**
 * Whether a single Codex reset credit can be explicitly selected and spent at `nowMS`.
 * Mirrors the backend preflight gate: non-empty ID, available status, and not expired.
 */
export function isCodexResetCreditEligible(credit: CodexResetCredit, nowMS: number): boolean {
  if (!credit.id || credit.id.trim() === '') return false;
  if (credit.status && credit.status.trim() !== 'available') return false;
  if (credit.expires_at_ms != null && Number.isFinite(credit.expires_at_ms) && credit.expires_at_ms > 0 && credit.expires_at_ms <= nowMS) {
    return false;
  }
  return true;
}

/**
 * Delay in milliseconds until the earliest upcoming eligible Codex reset credit expires,
 * capped so open dialogs keep long countdowns fresh without overflowing 32-bit timers.
 * Returns `null` when no eligible credit has a future expiration.
 */
export function nextCodexResetCreditExpiryDelayMS(
  credits: readonly CodexResetCredit[] | undefined,
  nowMS: number,
  maxDelayMS = RESET_CREDIT_CLOCK_MAX_DELAY_MS,
): number | null {
  let earliestExpiryMS = Number.POSITIVE_INFINITY;
  for (const credit of credits ?? []) {
    if (!isCodexResetCreditEligible(credit, nowMS)) continue;
    const expiresAt = credit.expires_at_ms;
    if (expiresAt != null && Number.isFinite(expiresAt) && expiresAt > nowMS && expiresAt < earliestExpiryMS) {
      earliestExpiryMS = expiresAt;
    }
  }
  if (!Number.isFinite(earliestExpiryMS)) return null;
  return Math.max(1, Math.min(Math.ceil(earliestExpiryMS - nowMS), maxDelayMS));
}

export interface SelectedCodexResetCredit {
  /** Earliest-expiring eligible credit (auto-default), or null if none can be spent. */
  defaultCredit: CodexResetCredit | null;
  /** Currently active choice: the user's pick when still eligible, otherwise `defaultCredit`. */
  selectedCredit: CodexResetCredit | null;
  /** Number of eligible credits available to pick from. */
  eligibleCount: number;
}

/**
 * Resolves the active Codex reset credit choice from an already-ordered list.
 * Automatically defaults to the earliest-expiring eligible card and falls back to it
 * whenever the user's previous pick disappears or expires.
 */
export function resolveSelectedCodexResetCredit(
  orderedCredits: readonly CodexResetCredit[],
  pickedId: string | null | undefined,
  nowMS: number,
): SelectedCodexResetCredit {
  const eligible = orderedCredits.filter((credit) => isCodexResetCreditEligible(credit, nowMS));
  const defaultCredit = eligible[0] ?? null;
  const trimmedPick = pickedId?.trim();
  const matched = trimmedPick
    ? eligible.find((credit) => credit.id.trim() === trimmedPick) ?? null
    : null;
  return {
    defaultCredit,
    selectedCredit: matched ?? defaultCredit,
    eligibleCount: eligible.length,
  };
}

export interface FormattedCodexResetCreditExpiry {
  /** Primary scannable status, e.g. "28天后到期" / "28d left" / "已过期" / "—". */
  primary: string;
  /** Exact short timestamp ("12/25 02:42"), omitted for undated credits. */
  dateText: string | null;
  isExpired: boolean;
  hasExpiry: boolean;
}

export function formatCodexResetCreditExpiry(
  credit: CodexResetCredit,
  nowMS: number,
  t: TFunc,
): FormattedCodexResetCreditExpiry {
  const hasExpiry = credit.expires_at_ms != null && Number.isFinite(credit.expires_at_ms) && credit.expires_at_ms > 0;
  if (!hasExpiry) {
    return { primary: '—', dateText: null, isExpired: false, hasExpiry: false };
  }
  const expiresAt = credit.expires_at_ms!;
  const dateText = formatShortDateTime(expiresAt);
  const countdown = formatCountdown(expiresAt, nowMS, t);
  if (!countdown) {
    return { primary: t('quota.reset_credit_expired'), dateText, isExpired: true, hasExpiry: true };
  }
  return { primary: t('quota.reset_credit_expires', { when: countdown }), dateText, isExpired: false, hasExpiry: true };
}

function isLiveClaudeResetGrant(grant: ClaudeResetGrant, nowMS?: number): boolean {
  if (!Number.isFinite(grant.resets_left) || grant.resets_left <= 0) return false;
  if (nowMS != null && grant.ends_at_ms != null && Number.isFinite(grant.ends_at_ms) && grant.ends_at_ms > 0 && grant.ends_at_ms <= nowMS) {
    return false;
  }
  return true;
}

/**
 * Live Claude reset grants ordered soonest-expiring first, matching Codex credit ordering;
 * undated entries trail deterministically by grant ID. When `nowMS` is provided, cached grants
 * whose `ends_at_ms` has passed are excluded.
 */
export function orderClaudeResetGrants(grants: readonly ClaudeResetGrant[] | undefined, nowMS?: number): ClaudeResetGrant[] {
  return (grants ?? [])
    .filter((grant) => isLiveClaudeResetGrant(grant, nowMS))
    .slice()
    .sort((left, right) => {
      const endDiff = creditSortTimestamp(left.ends_at_ms) - creditSortTimestamp(right.ends_at_ms);
      if (endDiff !== 0) return endDiff;
      return compareCreditID(left.id.trim(), right.id.trim());
    });
}

/** Total remaining resets across all live, unexpired Claude reset grants. */
export function claudeResetGrantTotalLeft(grants: readonly ClaudeResetGrant[] | undefined, nowMS?: number): number {
  let total = 0;
  for (const grant of grants ?? []) {
    if (isLiveClaudeResetGrant(grant, nowMS)) {
      total += grant.resets_left;
    }
  }
  return total;
}

/** Formats a supplementary reset-credits or reset-grants read failure for operator display. */
export function formatResetReadError(rawError: string | undefined, t: TFunc): string | null {
  const trimmed = rawError?.trim();
  if (!trimmed) return null;
  if (trimmed === 'rate_limited') return t('quota.reset_read_error_rate_limited');
  if (trimmed === 'auth_error') return t('quota.reset_read_error_auth');
  if (trimmed === 'upstream_error') return t('quota.reset_read_error_upstream');
  if (trimmed === 'invalid_payload') return t('quota.reset_read_error_invalid');
  return t('quota.reset_read_error_detail', { reason: trimmed });
}
