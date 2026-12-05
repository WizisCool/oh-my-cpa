import type { TipCard } from '../../../shared/components/common/tipCard';
import type { TFunc } from '../../../shared/i18n/catalog';
import { LANGUAGES, type Lang } from '../../../shared/i18n/language';
import { formatCurrency, type DisplayCurrency } from '../../../shared/types/currencyDisplay';
import type { UsageEvent } from '../../../shared/types/usageEvents';
import { tokenAccountingMessage } from './TokenAccountingNote';

const measurementFormatters = new Map(LANGUAGES.map(({ id, locale }) => [
  id, new Intl.NumberFormat(locale, { maximumSignificantDigits: 17 }),
]));

type RequestCostReading =
  | { kind: 'estimated'; value: string }
  | { kind: 'unpriced'; reason: string }
  | { kind: 'metered'; value: string | null; estimate: TipCard };

export function requestCostReading(
  event: Pick<UsageEvent, 'plugin_usage' | 'cost_usd' | 'token_accounting'>,
  currency: DisplayCurrency,
  lang: Lang,
  t: TFunc,
): RequestCostReading {
  const priced = event.cost_usd != null;
  const amount = priced ? formatCurrency(event.cost_usd, currency) : null;
  const unpricedReason = () => event.token_accounting && event.token_accounting.status !== 'complete'
    ? tokenAccountingMessage(t, event.token_accounting)
    : t('events.cost_unpriced');

  const meter = event.plugin_usage;
  if (!meter) {
    return amount === null ? { kind: 'unpriced', reason: unpricedReason() } : { kind: 'estimated', value: amount };
  }

  let value: string | null = null;
  if (meter.value != null) {
    const reading = measurementFormatters.get(lang)?.format(meter.value) ?? String(meter.value);
    value = meter.unit === 'credits'
      ? t(meter.value === 1 ? 'events.credit_amount_one' : 'events.credit_amount', { value: reading })
      : `${reading} ${meter.unit}`;
  }
  return {
    kind: 'metered',
    value,
    estimate: {
      rows: [{ label: t('events.model_cost_estimate'), value: amount ?? t('events.cost_unpriced_short'), isFigure: priced }],
      notes: priced ? undefined : [unpricedReason()],
    },
  };
}
