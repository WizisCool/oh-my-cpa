import { Link } from 'react-router-dom';

import { useT } from '../../shared/i18n';
import { formatTokensFull } from '../../shared/types/tokenDisplay';
import type { PricingUsage } from '../../shared/types/pricing';
import { formatUsd } from '../../shared/types/pricingDisplay';
import styles from './PricingPage.module.css';
import { Tooltip } from '../../shared/components/common/Tooltip';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { ConfirmAction } from '../../shared/components/common/ConfirmAction';

/** The request-records dimension a row's traffic was grouped on: the model for a price, the provider for a channel. */
export interface UsageCellScope {
  key: 'model' | 'provider';
  value: string;
}

/**
 * usageRecordsLink opens the request records on exactly the traffic a cell counts: the same
 * 30-day window the book aggregates over, narrowed to one model or channel, and optionally to
 * the requests the book could not price.
 */
export function usageRecordsLink(scope: UsageCellScope, unpricedOnly = false): string {
  const params = new URLSearchParams({ preset: '30d' });
  params.set(scope.key, scope.value);
  if (unpricedOnly) params.set('cost', 'unpriced');
  return `/usage/events?${params.toString()}`;
}

/** Pricing a model's unpriced requests at its current price, offered once the model has one. */
export interface UsageCellPricing {
  model: string;
  isPending: boolean;
  onConfirm: () => void;
}

/**
 * A row's traffic and spend over the book's window, in two lines: the spend, then the requests.
 * Traffic with no price shows a dash for the spend and counts the unpriced requests beside the
 * total, since a zero would claim those calls were free. On a model that has a price now, that
 * count opens the offer to price them.
 */
export function UsageCell({ usage, scope, pricing }: { usage: PricingUsage; scope?: UsageCellScope; pricing?: UsageCellPricing }) {
  const t = useT();
  if (usage.requests === 0) return <span className={styles.dimmed}>{t('pricing.usage.none')}</span>;
  const unpriced = usage.requests - usage.priced_requests;
  const requests = t('pricing.usage.requests', { n: formatTokensFull(usage.requests) });
  const partial = t('pricing.usage.partial', { n: formatTokensFull(unpriced) });
  return (
    <span className={styles.usage}>
      <strong>{usage.cost_usd == null ? '—' : formatUsd(usage.cost_usd)}</strong>
      <MetaLine className={styles['usage-line']}>
        {scope ? (
          <Link className={styles['usage-requests']} to={usageRecordsLink(scope)}>{requests}</Link>
        ) : (
          <span className={styles['usage-requests']}>{requests}</span>
        )}
        {unpriced > 0 && pricing ? (
          <ConfirmAction
            title={t('pricing.reprice.confirm', { model: pricing.model })}
            description={(
              <>
                {t('pricing.reprice.confirm_note')}
                {scope && (
                  <Link className={styles['usage-records-link']} to={usageRecordsLink(scope, true)}>
                    {t('pricing.reprice.view')}
                  </Link>
                )}
              </>
            )}
            confirmLabel={t('pricing.reprice.action')}
            isConfirming={pricing.isPending}
            onConfirm={pricing.onConfirm}
          >
            <button type="button" className={styles['usage-unpriced']} data-testid="pricing-usage-unpriced">
              {partial}
            </button>
          </ConfirmAction>
        ) : unpriced > 0 && (
          <Tooltip title={t('pricing.unpriced_note')}>
            {scope ? (
              <Link className={styles['usage-unpriced']} to={usageRecordsLink(scope, true)} data-testid="pricing-usage-unpriced">
                {partial}
              </Link>
            ) : (
              <span className={styles['usage-unpriced']} data-testid="pricing-usage-unpriced">{partial}</span>
            )}
          </Tooltip>
        )}
      </MetaLine>
    </span>
  );
}
