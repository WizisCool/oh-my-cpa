import type { TFunc } from '@/shared/i18n';
import { formatCurrency, USD_CURRENCY, type DisplayCurrency } from '@/shared/types/currencyDisplay';
import type {
  QuotaCycleInterval, QuotaCycleLedgerEntry, QuotaCycleUncertaintyReason, QuotaWindow,
} from '@/shared/types/quota';
import { quotaFamilyLabel } from './quotaWindowNaming';
import { orderQuotaWindows, quotaWindowGroupKey } from './quotaWindowSelection';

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

function pricingEvidence(usage: Usage, t: TFunc): string | undefined {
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
