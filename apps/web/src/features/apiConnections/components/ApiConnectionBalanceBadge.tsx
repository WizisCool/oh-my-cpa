import React from 'react';
import { Flame, Leaf } from 'lucide-react';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { GlyphBadge } from '../../../shared/components/common/GlyphBadge';
import { GaugeOutlined, ReloadOutlined, WalletOutlined } from '../../../shared/components/icons';
import { TipCardView } from '../../../shared/components/ui/tooltip';
import { useVisibleNow } from '../../../shared/hooks/useVisibleNow';
import { useT } from '../../../shared/i18n';
import type { DeepSeekHolidayYear, ProviderBalanceItem } from '../../../shared/types/providers';
import { balanceCopyKeys, buildApiConnectionBalanceTipCard, type ProviderBalanceBadgeSummary } from './apiConnectionBalances';
import { BalanceFigure } from './BalanceFigure';
import { deepSeekPricingPeriod, type DeepSeekPricingPeriod } from './deepSeekPricingPeriod';
import { ApiConnectionTagPresence } from './ApiConnectionTagPresence';
import styles from './ApiConnectionTable.module.css';

const PRICE_LABELS = {
  peak: 'pro.deepseek_price_peak',
  offPeak: 'pro.deepseek_price_off_peak',
  unknown: 'pro.deepseek_price_unknown',
} as const;

const PRICE_TIPS = {
  peak: 'pro.deepseek_price_peak_tip',
  offPeak: 'pro.deepseek_price_off_peak_tip',
  unknown: 'pro.deepseek_price_unknown',
} as const;

interface BalanceBadgeProps {
  item: ProviderBalanceItem;
  summary: ProviderBalanceBadgeSummary;
  calendars?: readonly DeepSeekHolidayYear[];
  isRefreshing: boolean;
  isStatic?: boolean;
  onRefresh?: () => void;
}

export function ApiConnectionBalanceBadge(props: BalanceBadgeProps) {
  return props.item.official_provider === 'deepseek'
    ? <DeepSeekBalanceBadge {...props} />
    : <BalanceBadge {...props} />;
}

function DeepSeekBalanceBadge(props: BalanceBadgeProps) {
  const nowMS = useVisibleNow();
  return <BalanceBadge {...props} period={deepSeekPricingPeriod(nowMS, props.calendars)} />;
}

function priceMarker(period: DeepSeekPricingPeriod) {
  return period === 'peak'
    ? <Flame className={styles['tone-warn']} size={12} aria-hidden="true" />
    : period === 'offPeak'
      ? <Leaf className={styles['tone-success']} size={12} aria-hidden="true" />
      : null;
}

/** DeepSeek's current price period, drawn with the provider's name and explained on demand. */
export function DeepSeekPriceMarker({ calendars, isVisible, revision, isInsideAction = false, descriptionId }: {
  calendars?: readonly DeepSeekHolidayYear[];
  isVisible: boolean;
  revision: number;
  /** The marker shares a phone card's editor button: no nested focus stop, and a tap reads the hint. */
  isInsideAction?: boolean;
  /** The hidden description the parent action points to when the marker shares its focus stop. */
  descriptionId?: string;
}) {
  const t = useT();
  const nowMS = useVisibleNow();
  const period = deepSeekPricingPeriod(nowMS, calendars);
  const generatedDescriptionId = React.useId();
  const resolvedDescriptionId = descriptionId ?? generatedDescriptionId;
  const tip = t(PRICE_TIPS[period]);
  if (period === 'unknown') {
    return isInsideAction ? <span id={resolvedDescriptionId} className="sr-only">{tip}</span> : null;
  }
  return (
    <ApiConnectionTagPresence isVisible={isVisible} revision={revision}>
      {isInsideAction && <span id={resolvedDescriptionId} className="sr-only">{tip}</span>}
      <Tooltip title={tip} isTapReadable={isInsideAction}>
        <span
          className={styles['price-marker']}
          role={isInsideAction ? undefined : 'img'}
          tabIndex={isInsideAction ? undefined : 0}
          aria-label={isInsideAction ? undefined : tip}
          aria-hidden={isInsideAction || undefined}
          data-testid="deepseek-price-marker"
          onClick={isInsideAction ? (event) => event.stopPropagation() : undefined}
        >
          {priceMarker(period)}
        </span>
      </Tooltip>
    </ApiConnectionTagPresence>
  );
}

function BalanceBadge({ item, summary, isRefreshing, isStatic, onRefresh, period }: BalanceBadgeProps & { period?: DeepSeekPricingPeriod }) {
  const t = useT();
  const priceLabel = period && t(PRICE_LABELS[period]);
  const label = onRefresh
    ? t(balanceCopyKeys(item.official_provider).badgeRefreshLabel, { summary: summary.staticText })
    : summary.label;
  const card = isStatic ? undefined : buildApiConnectionBalanceTipCard(item, t);
  const badge = (
    <GlyphBadge
      glyph={isRefreshing ? <ReloadOutlined spin /> : item.official_provider === 'opencode' ? <GaugeOutlined /> : <WalletOutlined />}
      label={priceLabel ? t('pro.balance_with_price', { balance: label, price: priceLabel }) : label}
      card={card && (priceLabel ? (
        <TipCardView card={card} leadingRow={{
          name: t('pro.deepseek_price_period'),
          value: <span className={styles['price-period']}>{priceMarker(period)}{priceLabel}</span>,
          isText: true,
        }} />
      ) : card)}
      tone={summary.tone}
      isBusy={isRefreshing}
      isStatic={isStatic}
      onClick={onRefresh}
      data-testid="api-connection-balance-badge"
    >
      {isStatic && !summary.segments ? <span>{summary.staticText}</span> : <BalanceFigure summary={summary} />}
    </GlyphBadge>
  );
  return badge;
}
