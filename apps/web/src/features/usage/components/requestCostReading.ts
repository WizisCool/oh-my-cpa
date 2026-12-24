import type { TipCard } from '../../../shared/components/common/tipCard';
import type { TFunc } from '../../../shared/i18n/catalog';
import { LANGUAGES, type Lang } from '../../../shared/i18n/language';
import { formatCurrency, type DisplayCurrency } from '../../../shared/types/currencyDisplay';
import type { UsageEvent } from '../../../shared/types/usageEvents';
import { tokenAccountingMessage } from './TokenAccountingNote';

const measurementFormatters = new Map(LANGUAGES.map(({ id, locale }) => [
  id, new Intl.NumberFormat(locale, { maximumSignificantDigits: 17, numberingSystem: id === 'fa' ? 'latn' : undefined }),
]));

type RequestCostReading =
  | { kind: 'estimated'; value: string }
  | { kind: 'unpriced'; reason: string }
  /** `amount` and `unit` are the reading's two halves, which a narrow column stacks. */
  | { kind: 'metered'; value: string; amount: string; unit: string; estimate: TipCard };

export type RequestCostDisplay =
  | { kind: 'estimated'; value: string }
  | { kind: 'unpriced'; reason?: undefined }
  | { kind: 'metered'; value: string; amount: string; unit: string; estimate?: undefined };

/** Lightweight display-only projection for virtualized rows; tooltip cards resolve on demand. */
export function requestCostDisplay(
  event: Pick<UsageEvent, 'plugin_usage' | 'cost_usd'>,
  currency: DisplayCurrency,
  lang: Lang,
  t: TFunc,
): RequestCostDisplay {
  const meter = event.plugin_usage;
  if (!meter || meter.value == null) {
    return event.cost_usd == null
      ? { kind: 'unpriced' }
      : { kind: 'estimated', value: formatCurrency(event.cost_usd, currency) };
  }
  const amount = measurementFormatters.get(lang)?.format(meter.value) ?? String(meter.value);
  const unit = meter.unit === 'credits'
    ? t(meter.value === 1 ? 'events.credit_unit_one' : 'events.credit_unit')
    : meter.unit;
  return {
    kind: 'metered',
    value: `${amount} ${unit}`,
    amount,
    unit,
  };
}

export function requestCostReading(
  event: Pick<UsageEvent, 'plugin_usage' | 'cost_usd' | 'token_accounting'>,
  currency: DisplayCurrency,
  lang: Lang,
  t: TFunc,
): RequestCostReading {
  const priced = event.cost_usd != null;
  const estimate = priced ? formatCurrency(event.cost_usd, currency) : null;
  const unpricedReason = () => event.token_accounting && event.token_accounting.status !== 'complete'
    ? tokenAccountingMessage(t, event.token_accounting)
    : t('events.cost_unpriced');

  const meter = event.plugin_usage;
  // A meter that reported no reading is not evidence of zero usage, so the
  // request falls back to the price-book estimate every request already has.
  if (!meter || meter.value == null) {
    return estimate === null ? { kind: 'unpriced', reason: unpricedReason() } : { kind: 'estimated', value: estimate };
  }

  const amount = measurementFormatters.get(lang)?.format(meter.value) ?? String(meter.value);
  const unit = meter.unit === 'credits'
    ? t(meter.value === 1 ? 'events.credit_unit_one' : 'events.credit_unit')
    : meter.unit;
  return {
    kind: 'metered',
    value: `${amount} ${unit}`,
    amount,
    unit,
    estimate: {
      rows: [{ label: t('events.model_cost_estimate'), value: estimate ?? t('events.cost_unpriced_short'), isFigure: priced }],
      notes: priced ? undefined : [unpricedReason()],
    },
  };
}
