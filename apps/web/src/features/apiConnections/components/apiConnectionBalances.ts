import type { QueryClient } from '@tanstack/react-query';
import { QUERY_KEYS } from '../../../shared/api/queryKeys';
import type { MessageKey, TFunc } from '../../../shared/i18n';
import { quotaResetCountdown } from '../../quota/quotaFormat';
import { quotaRemainingStroke, QUOTA_LOW_PERCENT } from '../../quota/quotaThresholds';
import {
  currencySymbol,
  formatCurrency,
  isDisplayCurrency,
  USD_CURRENCY,
  type DisplayCurrency,
} from '../../../shared/types/currencyDisplay';
import type {
  DeepSeekBalance,
  DeepSeekCurrencyBalance,
  OpenCodeGoMeter,
  OpenCodeGoUsage,
  ProviderBalanceItem,
  ProviderBalancesResponse,
  ProviderItem,
  ProviderKeyBalance,
  RefreshProviderBalancesPayload,
} from '../../../shared/types/providers';
import { formatErrorCode, formatTimeAgo } from '../../../shared/utils/format';
import zonedDate from '../../../shared/utils/time';
import type { TipCard, TipRow } from '../../../shared/components/common/tipCard';

/** One figure of a reading that has more than one, such as OpenCode Go's 5-hour and weekly limits. */
export interface ProviderBalanceSegment {
  key: string;
  label: string;
  value: string;
  tone?: 'warn' | 'danger';
}

export interface ProviderBalanceBadgeSummary {
  text: string;
  /** Set when the reading is several figures, drawn side by side with a rule between them. */
  segments?: readonly ProviderBalanceSegment[];
  /** Phone-safe static text that adds a non-color unavailable indicator when no tooltip exists. */
  staticText: string;
  label: string;
  status: 'ok' | 'error' | 'unfetched';
  tone?: 'warn' | 'danger';
}

export function formatProviderCurrencyAmount(currency: string, raw: string | number): string {
  const code = currency.trim().toUpperCase();
  const num = typeof raw === 'number' ? raw : Number(raw);
  if (Number.isFinite(num)) {
    if (isDisplayCurrency(code)) {
      const display: DisplayCurrency = { code, rate: 1 };
      return formatCurrency(num, display);
    }
    const digits = Math.abs(num) > 0 && Math.abs(num) < 0.01 ? 4 : 2;
    const formatted = Math.abs(num).toLocaleString('en', {
      minimumFractionDigits: 2,
      maximumFractionDigits: digits,
    });
    const sign = num < 0 ? '-' : '';
    return code ? `${sign}${code} ${formatted}` : `${sign}${formatted}`;
  }
  const rawText = String(raw).trim();
  if (isDisplayCurrency(code)) {
    return `${currencySymbol(code)}${rawText}`;
  }
  return code ? `${code} ${rawText}` : rawText;
}

/**
 * The words a provider's reading goes by: DeepSeek and OpenRouter report an account balance,
 * OpenCode Go the usage limits of a subscription.
 */
export function balanceCopyKeys(officialProvider: string) {
  if (officialProvider === 'opencode') {
    return {
      title: 'pro.usage_title_opencode',
      // The tooltip lists shares left, so its heading says so once rather than every row.
      tipHeading: 'pro.usage_tip_heading',
      refreshOne: 'pro.usage_refresh_one',
      badgeLabel: 'pro.usage_badge_label',
      badgeRefreshLabel: 'pro.usage_badge_refresh_label',
      refreshedOneToast: 'pro.usage_refreshed_one_toast',
      keyRequired: 'pro.usage_key_required',
    } as const satisfies Record<string, MessageKey>;
  }
  return {
    title: officialProvider === 'deepseek' ? 'pro.balance_title_deepseek' : 'pro.balance_title_openrouter',
    tipHeading: officialProvider === 'deepseek' ? 'pro.balance_title_deepseek' : 'pro.balance_title_openrouter',
    refreshOne: 'pro.balance_refresh_one',
    badgeLabel: 'pro.balance_badge_label',
    badgeRefreshLabel: 'pro.balance_badge_refresh_label',
    refreshedOneToast: 'pro.balance_refreshed_one_toast',
    keyRequired: 'pro.balance_key_required',
  } as const satisfies Record<string, MessageKey>;
}

/**
 * OpenCode Go's limits, shortest first. The row's badge always shows the 5-hour and monthly
 * shares; the weekly one joins them only once it runs low, since a used-up weekly limit stops
 * requests too.
 */
export const OPENCODE_GO_WINDOWS = [
  { id: 'rolling', kind: 'five_hour', name: 'quota.window_five_hour', short: 'pro.usage_short_rolling', isAlwaysShown: true },
  { id: 'weekly', kind: 'weekly', name: 'quota.window_weekly', short: 'pro.usage_short_weekly', isAlwaysShown: false },
  { id: 'monthly', kind: 'monthly', name: 'quota.window_monthly', short: 'pro.usage_short_monthly', isAlwaysShown: true },
] as const satisfies ReadonlyArray<{
  id: keyof OpenCodeGoUsage;
  kind: 'five_hour' | 'weekly' | 'monthly';
  name: MessageKey;
  short: MessageKey;
  isAlwaysShown: boolean;
}>;

/** The share of a limit still left, as the OAuth quota reads its windows; a limited meter has none. */
export function openCodeGoRemainingPercent(meter: OpenCodeGoMeter): number {
  if (meter.is_limited) return 0;
  return Math.round(Math.max(0, Math.min(100, 100 - meter.used_percent)));
}

/**
 * A share left in words: quiet while requests still go through, warn once it is nearly gone, danger
 * when it is used up and the subscription stops serving. The bars keep the quota's three colour
 * bands; text this small takes a tone only for an exception.
 */
function remainingTone(remaining: number): 'warn' | 'danger' | undefined {
  if (remaining <= 0) return 'danger';
  if (remaining < QUOTA_LOW_PERCENT) return 'warn';
  return undefined;
}

function openCodeGoSegments(usage: OpenCodeGoUsage, t: TFunc): ProviderBalanceSegment[] {
  return OPENCODE_GO_WINDOWS.flatMap((window) => {
    const remaining = openCodeGoRemainingPercent(usage[window.id]);
    if (!window.isAlwaysShown && remaining >= QUOTA_LOW_PERCENT) return [];
    return [{ key: window.id, label: t(window.short), value: `${remaining}%`, tone: remainingTone(remaining) }];
  });
}

export function pickPrimaryDeepSeekCurrency(ds: DeepSeekBalance): DeepSeekCurrencyBalance | undefined {
  return ds.balances.find((item) => Number(item.total_balance) > 0) ?? ds.balances[0];
}

export function pickPrimaryKeyBalance(item: ProviderBalanceItem): ProviderKeyBalance | undefined {
  return (
    item.keys.find((key) => key.status === 'ok') ??
    item.keys.find((key) => key.status === 'error') ??
    item.keys[0]
  );
}

/**
 * What a provider save writes for the write-only balance key: a typed key replaces the stored
 * one, a removal clears it, and an endpoint that reads no balance key clears one left behind
 * from an earlier endpoint. Anything else leaves the stored key alone.
 */
export function balanceKeyEdit({
  isRequired,
  draft,
  isRemoved,
  isStored,
}: {
  isRequired: boolean;
  draft: string;
  isRemoved: boolean;
  isStored: boolean;
}): string | undefined {
  if (!isRequired) return isStored ? '' : undefined;
  const typed = draft.trim();
  if (typed) return typed;
  return isRemoved && isStored ? '' : undefined;
}

export function formatObservedBalanceTime(observedAtMS: number): string {
  return zonedDate(observedAtMS).format('YYYY-MM-DD HH:mm');
}

export function formatKeyBalanceError(key: ProviderKeyBalance): string {
  const raw = (key.error ?? '').trim();
  if (!key.http_status) return raw;
  const httpPrefix = `HTTP ${key.http_status}`;
  if (raw.startsWith(httpPrefix)) return raw;
  return formatErrorCode({ status: key.http_status, parameter: raw || undefined });
}

function singleKeySummaryText(
  officialProvider: string,
  key: ProviderKeyBalance,
  t: TFunc,
): { text: string; unavailableText?: string; tone?: 'warn' | 'danger'; segments?: ProviderBalanceSegment[] } {
  if (key.status === 'unfetched') return { text: '—' };
  if (key.status === 'error') return { text: t('pro.balance_error_short'), tone: 'warn' };
  if (officialProvider === 'deepseek' && key.deepseek) {
    const primary = pickPrimaryDeepSeekCurrency(key.deepseek);
    const amount = primary
      ? formatProviderCurrencyAmount(primary.currency, primary.total_balance)
      : t(key.deepseek.is_available ? 'pro.balance_available' : 'pro.balance_unavailable');
    if (!key.deepseek.is_available) {
      return {
        text: amount,
        unavailableText: primary ? `${amount} (${t('pro.balance_unavailable')})` : amount,
        tone: 'danger',
      };
    }
    if (primary && Number(primary.total_balance) <= 0) return { text: amount, tone: 'warn' };
    return { text: amount };
  }
  if (officialProvider === 'openrouter' && key.openrouter) {
    const remaining = key.openrouter.remaining_credits;
    return { text: formatCurrency(remaining, USD_CURRENCY), tone: remaining <= 0 ? 'warn' : undefined };
  }
  if (officialProvider === 'opencode' && key.opencode_go) {
    // Each figure carries its own tone, so a used-up weekly limit does not paint a healthy
    // 5-hour one beside it.
    const segments = openCodeGoSegments(key.opencode_go, t);
    return {
      text: segments.map((segment) => t('pro.usage_segment', { window: segment.label, value: segment.value })).join(', '),
      segments,
    };
  }
  return { text: '—' };
}

export function summarizeApiConnectionBalanceBadge(
  item: ProviderBalanceItem | undefined,
  t: TFunc,
): ProviderBalanceBadgeSummary | undefined {
  if (!item || item.keys.length === 0) return undefined;
  const primary = pickPrimaryKeyBalance(item);
  if (!primary) return undefined;
  if (primary.status === 'unfetched') {
    return {
      text: '—',
      staticText: '—',
      status: 'unfetched',
      label: t('pro.balance_not_queried'),
    };
  }
  const summary = singleKeySummaryText(item.official_provider, primary, t);
  const staticText = summary.unavailableText ?? summary.text;
  return {
    text: summary.text,
    ...(summary.segments ? { segments: summary.segments } : {}),
    staticText,
    tone: summary.tone,
    status: primary.status,
    label: t(balanceCopyKeys(item.official_provider).badgeLabel, { summary: staticText }),
  };
}

export function buildApiConnectionBalanceTipCard(
  item: ProviderBalanceItem,
  t: TFunc,
  nowMS = Date.now(),
): TipCard {
  const heading = t(balanceCopyKeys(item.official_provider).tipHeading);
  const rows: TipRow[] = [];
  const notes: string[] = [];

  if (item.keys.length > 1) {
    for (const key of item.keys) {
      // A usage reading has no one figure to stand for it, so each key names itself on a line of
      // its own and lists all three limits under it, the way a single key does.
      if (item.official_provider === 'opencode' && key.status === 'ok' && key.opencode_go) {
        rows.push({
          label: key.key_mask || t('pro.key_label', { n: key.key_index + 1 }),
          value: t('pro.key_label', { n: key.key_index + 1 }),
          tone: 'muted',
        });
        rows.push(...openCodeGoTipRows(key.opencode_go, t, nowMS));
        continue;
      }
      const summary = singleKeySummaryText(item.official_provider, key, t);
      rows.push({
        label: key.key_mask || t('pro.key_label', { n: key.key_index + 1 }),
        value: summary.unavailableText ?? summary.text,
        tone: summary.tone === 'danger' ? 'danger' : summary.tone === 'warn' ? 'warn' : undefined,
        isFigure: true,
      });
      if (key.status === 'error') {
        const errText = formatKeyBalanceError(key);
        if (errText) notes.push(`${key.key_mask}: ${errText}`);
      }
    }
  } else if (item.keys.length === 1) {
    const key = item.keys[0];
    if (key.status === 'error') {
      const errText = formatKeyBalanceError(key);
      if (errText) notes.push(errText);
    } else if (key.status === 'unfetched') {
      notes.push(t('pro.balance_not_queried'));
    } else if (item.official_provider === 'deepseek' && key.deepseek) {
      rows.push({
        label: t('pro.col_status'),
        value: t(key.deepseek.is_available ? 'pro.balance_available' : 'pro.balance_unavailable'),
        tone: key.deepseek.is_available ? undefined : 'danger',
      });
      const multiCurrency = key.deepseek.balances.length > 1;
      for (const bal of key.deepseek.balances) {
        rows.push({
          label: multiCurrency ? t('pro.balance_total_currency', { currency: bal.currency }) : t('pro.balance_total'),
          value: formatProviderCurrencyAmount(bal.currency, bal.total_balance),
          tone: Number(bal.total_balance) <= 0 ? 'warn' : undefined,
          isFigure: true,
        });
        rows.push({
          label: t('pro.balance_topped_up'),
          value: formatProviderCurrencyAmount(bal.currency, bal.topped_up_balance),
          isFigure: true,
        });
        rows.push({
          label: t('pro.balance_granted'),
          value: formatProviderCurrencyAmount(bal.currency, bal.granted_balance),
          isFigure: true,
        });
      }
    } else if (item.official_provider === 'openrouter' && key.openrouter) {
      const credits = key.openrouter;
      rows.push(
        {
          label: t('pro.balance_remaining_credits'),
          value: formatCurrency(credits.remaining_credits, USD_CURRENCY),
          tone: credits.remaining_credits <= 0 ? 'warn' : undefined,
          isFigure: true,
        },
        {
          label: t('pro.balance_total_credits'),
          value: formatCurrency(credits.total_credits, USD_CURRENCY),
          isFigure: true,
        },
        {
          label: t('pro.balance_total_usage'),
          value: formatCurrency(credits.total_usage, USD_CURRENCY),
          isFigure: true,
        },
      );
    } else if (item.official_provider === 'opencode' && key.opencode_go) {
      rows.push(...openCodeGoTipRows(key.opencode_go, t, nowMS));
    }
  }

  const latestObserved = item.keys.reduce((max, key) => Math.max(max, key.observed_at_ms ?? 0), 0);
  if (latestObserved > 0) {
    notes.push(t('pro.balance_updated_at', {
      time: `${formatTimeAgo(latestObserved, nowMS, t)} (${formatObservedBalanceTime(latestObserved)})`,
    }));
  }

  return { heading, rows, notes };
}

/** One OpenCode Go key's three limits as tooltip rows: the share left, its bar and its reset. */
function openCodeGoTipRows(usage: OpenCodeGoUsage, t: TFunc, nowMS: number): TipRow[] {
  return OPENCODE_GO_WINDOWS.map((window) => {
    const meter = usage[window.id];
    const remaining = openCodeGoRemainingPercent(meter);
    const reset = quotaResetCountdown({ reset_at_ms: meter.resets_at_ms }, nowMS, t);
    return {
      label: t(window.name),
      value: `${remaining}%`,
      tone: remainingTone(remaining),
      share: !reset || reset === t('quota.recovered') ? reset || undefined : t('quota.capacity_resets', { when: reset }),
      isFigure: true,
      meter: { value: remaining, color: quotaRemainingStroke(remaining) },
    };
  });
}

function latestObservedMS(item: ProviderBalanceItem): number {
  return item.keys.reduce((max, key) => Math.max(max, key.observed_at_ms ?? 0), 0);
}

function keySetSignature(item: ProviderBalanceItem): string {
  return item.keys.map((key) => `${key.key_index}:${key.key_mask}`).join(',');
}

/** The newer of two readings of one provider; a reading of different keys always wins. */
export function newerProviderBalanceReading(
  cached: ProviderBalanceItem,
  next: ProviderBalanceItem,
): ProviderBalanceItem {
  const isOlderReading = keySetSignature(next) === keySetSignature(cached)
    && latestObservedMS(next) < latestObservedMS(cached);
  return isOlderReading ? cached : next;
}

/**
 * Folds a refresh into the cached balances. A targeted refresh describes only what it read; a full
 * refresh describes the providers that were eligible when it started. Neither replaces a reading
 * with an older one of the same keys, and a full response cannot discard a provider it omitted:
 * a switch may have enabled and refreshed that provider while the full request was in flight.
 */
export function mergeApiConnectionBalancesResponse(
  previous: ProviderBalancesResponse | undefined,
  incoming: ProviderBalancesResponse,
  requestPayload?: RefreshProviderBalancesPayload,
): ProviderBalancesResponse {
  if (!previous) return incoming;
  const calendar = incoming.deepseek_holidays ?? previous.deepseek_holidays;
  const calendarFields = calendar ? { deepseek_holidays: calendar } : {};
  const isTargeted = Boolean(
    requestPayload?.provider_id ||
    (requestPayload?.provider_ids && requestPayload.provider_ids.length > 0),
  );
  if (!isTargeted) {
    const incomingById = new Map(incoming.providers.map((item) => [item.provider_id, item] as const));
    const merged = previous.providers.map((item) => {
      const next = incomingById.get(item.provider_id);
      return next ? newerProviderBalanceReading(item, next) : item;
    });
    const existingIds = new Set(previous.providers.map((item) => item.provider_id));
    for (const item of incoming.providers) {
      if (!existingIds.has(item.provider_id)) merged.push(item);
    }
    return { ...incoming, ...calendarFields, providers: merged };
  }
  const byId = new Map<string, ProviderBalanceItem>();
  for (const item of incoming.providers) {
    byId.set(item.provider_id, item);
  }
  const merged = previous.providers.map((item) => {
    const next = byId.get(item.provider_id);
    return next ? newerProviderBalanceReading(item, next) : item;
  });
  const existingIds = new Set(previous.providers.map((item) => item.provider_id));
  for (const item of incoming.providers) {
    if (!existingIds.has(item.provider_id)) {
      merged.push(item);
    }
  }
  return { ...calendarFields, providers: merged };
}

export async function updateApiConnectionBalancesCache(
  queryClient: QueryClient,
  response: ProviderBalancesResponse,
  requestPayload?: RefreshProviderBalancesPayload,
): Promise<void> {
  // A scheduled or navigation refetch may still be returning the pre-refresh observation.
  await queryClient.cancelQueries({ queryKey: QUERY_KEYS.providerBalances, exact: true });
  queryClient.setQueryData<ProviderBalancesResponse>(
    QUERY_KEYS.providerBalances,
    (previous) => mergeApiConnectionBalancesResponse(previous, response, requestPayload),
  );
}

export function filterEnabledConnectionBalances(
  items: readonly ProviderBalanceItem[] | undefined,
  enabledConnectionIds: ReadonlySet<string>,
): Map<string, ProviderBalanceItem> {
  const map = new Map<string, ProviderBalanceItem>();
  for (const item of items ?? []) {
    // A reading can have been fetched while the connection was disabled. Only the live list
    // decides visibility, so optimistic switch flips don't have to wait for a second status.
    if (enabledConnectionIds.has(item.provider_id)) map.set(item.provider_id, item);
  }
  return map;
}

/**
 * Resolves a connection's current saved disabled state from the live connection list rather than
 * the stale editor snapshot taken when the drawer opened.
 */
export function isStoredConnectionDisabled(
  editingConnection: Pick<ProviderItem, 'id' | 'disabled'> | null,
  liveConnections: readonly Pick<ProviderItem, 'id' | 'disabled'>[],
): boolean {
  if (!editingConnection) return false;
  const live = liveConnections.find((item) => item.id === editingConnection.id);
  return live ? live.disabled : Boolean(editingConnection.disabled);
}

/**
 * How a refresh went. Keys are counted on their own, so a provider with one good and one failed
 * key makes the refresh partial rather than failed; `failed` counts the providers with a failure.
 */
export function summarizeBalanceRefresh(response: ProviderBalancesResponse): {
  total: number;
  failed: number;
  okKeys: number;
  failedKeys: number;
  firstError?: ProviderKeyBalance;
} {
  let failed = 0;
  let okKeys = 0;
  let failedKeys = 0;
  let firstError: ProviderKeyBalance | undefined;
  for (const item of response.providers) {
    let hasFailure = false;
    for (const key of item.keys) {
      if (key.status === 'ok') okKeys += 1;
      if (key.status !== 'error') continue;
      failedKeys += 1;
      hasFailure = true;
      firstError ??= key;
    }
    if (hasFailure) failed += 1;
  }
  return { total: response.providers.length, failed, okKeys, failedKeys, firstError };
}
