import { Flame, Leaf } from 'lucide-react';
import { GlyphBadge } from '../../../shared/components/common/GlyphBadge';
import { GaugeOutlined, ReloadOutlined, WalletOutlined } from '../../../shared/components/icons';
import { TipCardView } from '../../../shared/components/ui/tooltip';
import { useVisibleNow } from '../../../shared/hooks/useVisibleNow';
import { useT } from '../../../shared/i18n';
import type { DeepSeekHolidayYear, ProviderBalanceItem } from '../../../shared/types/providers';
import { balanceCopyKeys, buildApiConnectionBalanceTipCard, type ProviderBalanceBadgeSummary } from './apiConnectionBalances';
import { BalanceFigure } from './BalanceFigure';
import { deepSeekPricingPeriod, type DeepSeekPricingPeriod } from './deepSeekPricingPeriod';
import styles from './ApiConnectionTable.module.css';

const PRICE_LABELS = {
  peak: 'pro.deepseek_price_peak',
  offPeak: 'pro.deepseek_price_off_peak',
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

function BalanceBadge({ item, summary, isRefreshing, isStatic, onRefresh, period }: BalanceBadgeProps & { period?: DeepSeekPricingPeriod }) {
  const t = useT();
  const priceLabel = period && t(PRICE_LABELS[period]);
  const marker = period === 'peak'
    ? <Flame className={styles['tone-warn']} size={12} aria-hidden="true" />
    : period === 'offPeak'
      ? <Leaf className={styles['tone-success']} size={12} aria-hidden="true" />
      : null;
  const label = onRefresh
    ? t(balanceCopyKeys(item.official_provider).badgeRefreshLabel, { summary: summary.staticText })
    : summary.label;
  // A static badge sits inside the row's own control and has no tooltip, so the window it names
  // stands beside the glyph as a word instead of folding into the accessible name alone.
  const announced = priceLabel && !isStatic ? t('pro.balance_with_price', { balance: label, price: priceLabel }) : label;
  const card = isStatic ? undefined : buildApiConnectionBalanceTipCard(item, t);
  const badge = (
    <GlyphBadge
      glyph={isRefreshing ? <ReloadOutlined spin /> : item.official_provider === 'opencode' ? <GaugeOutlined /> : <WalletOutlined />}
      label={announced}
      card={card && (priceLabel ? (
        <TipCardView card={card} leadingRow={{
          name: t('pro.deepseek_price_period'),
          value: <span className={styles['price-period']}>{marker}{priceLabel}</span>,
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
  return period ? (
    <span className={styles['price-period']}>
      {badge}
      {marker}
      {isStatic && priceLabel}
    </span>
  ) : badge;
}
