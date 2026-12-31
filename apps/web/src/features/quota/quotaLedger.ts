import type { TFunc } from '@/shared/i18n';
import { formatCurrency, USD_CURRENCY, type DisplayCurrency } from '@/shared/types/currencyDisplay';
import type {
  QuotaCycleInterval, QuotaCycleLedgerEntry, QuotaCycleUncertaintyReason, QuotaLedgerFleetItem, QuotaWindow,
} from '@/shared/types/quota';
import { formatQuotaDuration, inferQuotaWindowKind, quotaDetailWindowName, quotaFamilyLabel } from './quotaWindowNaming';
import { orderQuotaWindows, quotaWindowGroupKey, quotaWindowKindOf } from './quotaWindowSelection';

export function ledgerPercent(value: number): string {
  return `${Number(value.toFixed(2))}%`;
}

export function formatLedgerMoney(costNanos?: number, currency: DisplayCurrency = USD_CURRENCY, isEstimate = false): string {
  if (costNanos == null || !Number.isFinite(costNanos)) return '—';
  const amount = formatCurrency(costNanos / 1e9, currency);
  return isEstimate && costNanos > 0 && amount !== '—' ? `≈ ${amount}` : amount;
}

type Usage = Pick<QuotaCycleInterval, 'requests' | 'priced_requests' | 'cost_nanos'>;

/** Only a recorded subtotal is a lower bound. Extrapolations are estimates, even with partial pricing. */
export function recordedValue(usage: Usage, currency: DisplayCurrency = USD_CURRENCY): string {
  if (usage.requests && !usage.priced_requests) return '—';
  const value = formatLedgerMoney(usage.cost_nanos, currency);
  return usage.priced_requests < usage.requests && value !== '—' ? `≥ ${value}` : value;
}

export function cycleValues(cycle: QuotaCycleLedgerEntry, currency: DisplayCurrency = USD_CURRENCY) {
  const unavailable = cycle.uncertainty_reasons?.includes('usage_unavailable');
  return {
    per: formatLedgerMoney(cycle.per_percent?.cost_nanos, currency, true),
    full: formatLedgerMoney(cycle.full_value?.cost_nanos, currency, true),
    used: unavailable ? '—' : recordedValue(cycle.usage, currency),
    unused: cycle.is_current ? '—' : formatLedgerMoney(cycle.wasted?.cost_nanos, currency, true),
  };
}

export function pricingEvidence(usage: Usage, t: TFunc): string | undefined {
  if (usage.requests <= usage.priced_requests) return undefined;
  if (!usage.priced_requests) return t('quota.ledger_unpriced');
  const share = 100 * usage.priced_requests / usage.requests;
  // Do not round a small but real pricing gap away.
  if (share >= 99.995 || share < 0.005) return t('quota.ledger_partial_pricing');
  return t('quota.ledger_priced', { share: ledgerPercent(share) });
}

export function cycleEvidence(cycle: QuotaCycleLedgerEntry, t: TFunc): string[] {
  const reasons = new Set<QuotaCycleUncertaintyReason>(cycle.uncertainty_reasons);
  if (cycle.usage.requests > cycle.usage.priced_requests || cycle.wasted?.is_partial_cost
    || cycle.full_value?.is_partial_cost || cycle.per_percent?.is_partial_cost) reasons.add('partial_pricing');
  const descriptions = Array.from(reasons, (reason) => {
    if (reason === 'partial_pricing') return pricingEvidence(cycle.usage, t) ?? t('quota.ledger_partial_pricing');
    if (reason === 'unattributed_jump' && cycle.unattributed_percent) {
      return t('quota.ledger_unattributed_share', { share: ledgerPercent(cycle.unattributed_percent) });
    }
    return t(`quota.ledger_${reason}`);
  });
  return [...new Set(descriptions)];
}

export function intervalEvidence(interval: QuotaCycleInterval, t: TFunc) {
  return [
    interval.is_from_cycle_start && t('quota.ledger_from_start'),
    interval.is_coarse_jump && t('quota.ledger_coarse'),
    interval.is_unattributed && t('quota.ledger_unattributed_jump'),
    interval.is_mid_cycle_reset && t('quota.ledger_mid_cycle_reset'),
    pricingEvidence(interval, t),
  ].filter((note): note is string => Boolean(note));
}

export function ledgerFamilies(windows: readonly QuotaWindow[]) {
  const groups = new Map<string, QuotaWindow[]>();
  for (const window of orderQuotaWindows([...windows])) {
    const key = quotaWindowGroupKey(window);
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key)!.push(window);
  }
  return groups;
}

export function familyName(window: QuotaWindow, t: TFunc) {
  return quotaFamilyLabel(window) ?? (window.scope === 'code_review' ? t('omc.quota_family_code_review') : t('quota.col_plan'));
}

export function fleetWindow(item: QuotaLedgerFleetItem): QuotaWindow {
  const label = item.window_label || item.window_model || item.window_id;
  const scope = item.window_scope;
  return {
    id: item.window_id, label,
    kind: (item.window_kind || inferQuotaWindowKind(item.window_id, label)) as QuotaWindow['kind'],
    scope: scope === 'model' || scope === 'group' || scope === 'code_review' ? scope : 'standard',
    model: item.window_model, model_families: item.window_model_families,
    period_hours: item.period_hours ?? item.current?.period_hours ?? item.latest_completed?.period_hours,
    usage: item.current?.usage ?? item.latest_completed?.usage,
  };
}

const periods = ['five_hour', 'daily', 'weekly', 'monthly'] as const;

function fleetPeriod(item: QuotaLedgerFleetItem, t: TFunc) {
  const window = fleetWindow(item);
  const windowKind = quotaWindowKindOf(window);
  const kind = periods.find((period) => period === windowKind);
  if (kind) return { value: kind, label: t(`quota.slot_${kind}`), order: periods.indexOf(kind) };
  return {
    value: String(window.period_hours || window.id), order: periods.length,
    label: formatQuotaDuration(window.period_hours, t) ?? quotaDetailWindowName(window, t),
  };
}

export function filterFleetItems(
  items: readonly QuotaLedgerFleetItem[],
  providers: readonly string[],
  credentials: readonly string[],
): QuotaLedgerFleetItem[] {
  return items.filter((item) => (!providers.length || providers.includes(item.provider))
    && (!credentials.length || credentials.includes(item.auth_index)));
}

export function fleetPeriods(items: readonly QuotaLedgerFleetItem[], t: TFunc) {
  const groups = new Map<string, ReturnType<typeof fleetPeriod> & { items: QuotaLedgerFleetItem[] }>();
  for (const item of items) {
    const period = fleetPeriod(item, t);
    if (!groups.has(period.value)) groups.set(period.value, { ...period, items: [] });
    groups.get(period.value)!.items.push(item);
  }
  const options = [...groups.values()].sort((a, b) => a.order - b.order);
  const preferred = groups.get('weekly') ?? [...options].sort((a, b) => b.items.length - a.items.length)[0];
  return { options, preferred };
}

function comparisonException(item: QuotaLedgerFleetItem, t: TFunc) {
  const cycle = item.latest_completed;
  if (!cycle || cycle.is_current) return t('quota.ledger_no_completed');
  const reasons = cycle.uncertainty_reasons ?? [];
  if (reasons.includes('usage_unavailable')) return t('quota.ledger_usage_unavailable');
  if (reasons.includes('incomplete_observation')) return t('quota.ledger_incomplete_observation');
  const pricing = pricingEvidence(cycle.usage, t);
  if (pricing) return pricing;
  if (reasons.includes('unpriced')) return t('quota.ledger_unpriced');
  if (reasons.includes('partial_pricing') || cycle.wasted?.is_partial_cost || cycle.full_value?.is_partial_cost
    || cycle.per_percent?.is_partial_cost) return t('quota.ledger_partial_pricing');
  if (cycle.wasted?.cost_nanos == null) return cycleEvidence(cycle, t)[0] ?? t('quota.ledger_no_value');
  return null;
}

export function partitionFleet(items: readonly QuotaLedgerFleetItem[], t: TFunc) {
  const comparable: QuotaLedgerFleetItem[] = [];
  const other: { item: QuotaLedgerFleetItem; reason: string }[] = [];
  for (const item of items) {
    const reason = comparisonException(item, t);
    if (reason) other.push({ item, reason });
    else comparable.push(item);
  }
  comparable.sort((a, b) => b.latest_completed!.wasted!.cost_nanos! - a.latest_completed!.wasted!.cost_nanos!);
  return { comparable, other };
}
