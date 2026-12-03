import type { TFunc } from '../../i18n';
import {
  currencySymbol,
  formatCurrency,
  isDisplayCurrency,
  USD_CURRENCY,
  type DisplayCurrency,
} from '../../types/currencyDisplay';
import type {
  DeepSeekBalance,
  DeepSeekCurrencyBalance,
  ProviderBalanceItem,
  ProviderBalancesResponse,
  ProviderItem,
  ProviderKeyBalance,
  RefreshProviderBalancesPayload,
} from '../../types/providers';
import { formatErrorCode, formatTimeAgo } from '../../utils/format';
import zonedDate from '../../utils/time';
import type { TipCard, TipRow } from '../common/tipCard';

export interface ProviderBalanceBadgeSummary {
  text: string;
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
): { text: string; unavailableText?: string; tone?: 'warn' | 'danger' } {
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
    staticText,
    tone: summary.tone,
    status: primary.status,
    label: t('pro.balance_badge_label', { summary: staticText }),
  };
}

export function buildApiConnectionBalanceTipCard(
  item: ProviderBalanceItem,
  t: TFunc,
  nowMS = Date.now(),
): TipCard {
  const heading = item.official_provider === 'deepseek'
    ? t('pro.balance_title_deepseek')
    : t('pro.balance_title_openrouter');
  const rows: TipRow[] = [];
  const notes: string[] = [];

  if (item.keys.length > 1) {
    for (const key of item.keys) {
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
 * Folds a refresh into the cached balances. A full refresh describes every provider and a
 * targeted one only those it read; neither replaces a reading with an older one of the same
 * keys, because refreshes from the page and the editor can finish in either order.
 */
export function mergeApiConnectionBalancesResponse(
  previous: ProviderBalancesResponse | undefined,
  incoming: ProviderBalancesResponse,
  requestPayload?: RefreshProviderBalancesPayload,
): ProviderBalancesResponse {
  if (!previous) return incoming;
  const isTargeted = Boolean(
    requestPayload?.provider_id ||
    (requestPayload?.provider_ids && requestPayload.provider_ids.length > 0),
  );
  const cachedById = new Map(previous.providers.map((item) => [item.provider_id, item] as const));
  if (!isTargeted) {
    return {
      ...incoming,
      providers: incoming.providers.map((item) => {
        const cached = cachedById.get(item.provider_id);
        return cached ? newerProviderBalanceReading(cached, item) : item;
      }),
    };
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
  return { providers: merged };
}

export function filterEnabledConnectionBalances(
  items: readonly ProviderBalanceItem[] | undefined,
  disabledConnectionIds: ReadonlySet<string>,
): Map<string, ProviderBalanceItem> {
  const map = new Map<string, ProviderBalanceItem>();
  for (const item of items ?? []) {
    if (item.disabled || disabledConnectionIds.has(item.provider_id)) continue;
    map.set(item.provider_id, item);
  }
  return map;
}

export function collectUnfetchedEnabledBalanceTargets(
  items: readonly ProviderBalanceItem[] | undefined,
  disabledConnectionIds: ReadonlySet<string>,
  attemptedSignatures: ReadonlySet<string>,
): { connectionIds: string[]; signatures: string[] } {
  const connectionIds: string[] = [];
  const signatures: string[] = [];
  for (const item of items ?? []) {
    if (item.disabled || disabledConnectionIds.has(item.provider_id)) continue;
    const unfetched = item.keys.filter((key) => key.status === 'unfetched');
    if (unfetched.length === 0) continue;
    const sig = `${item.provider_id}:${unfetched.map((key) => `${key.key_index}:${key.key_mask}`).join(',')}`;
    if (attemptedSignatures.has(sig)) continue;
    connectionIds.push(item.provider_id);
    signatures.push(sig);
  }
  return { connectionIds, signatures };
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
