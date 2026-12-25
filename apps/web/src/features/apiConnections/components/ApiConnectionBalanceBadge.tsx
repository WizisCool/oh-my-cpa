import React from 'react';
import { useDirection } from '@/shared/components/ui/direction';
import { Flame, Leaf } from 'lucide-react';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { GlyphBadge } from '../../../shared/components/common/GlyphBadge';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { GaugeOutlined, LeftOutlined, PinOutlined, ReloadOutlined, RightOutlined, WalletOutlined } from '../../../shared/components/icons';
import { Button } from '../../../shared/components/ui/button';
import { TooltipReadout } from '../../../shared/components/ui/tooltip';
import { useVisibleNow } from '../../../shared/hooks/useVisibleNow';
import { useWheelStep } from '../../../shared/hooks/useWheelStep';
import { useT } from '../../../shared/i18n';
import type { DeepSeekHolidayYear, ProviderBalanceItem } from '../../../shared/types/providers';
import {
  balanceCopyKeys,
  buildApiConnectionKeyReadout,
  formatBalanceObservedTime,
  pickProviderBalanceKey,
  type ProviderBalanceBadgeSummary,
} from './apiConnectionBalances';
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
  /** The reading of `pinnedKeyIndex`, or of the key the badge chooses on its own. */
  summary: ProviderBalanceBadgeSummary;
  calendars?: readonly DeepSeekHolidayYear[];
  isRefreshing: boolean;
  isStatic?: boolean;
  onRefresh?: () => void;
  /**
   * The credential the tag reports. A provider with several keys reads them one at a time in its
   * tooltip, and the tag keeps the one the operator fixed it to.
   */
  pinnedKeyIndex?: number;
  onPinKey?: (keyIndex: number) => void;
  onUnpinKey?: () => void;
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

/**
 * A provider's reading as a card the pointer may rest on: the credential's own figures, which
 * credential they belong to, and the controls that act on the reading itself. A provider with
 * several credentials is browsed one at a time, turned with the wheel, the two arrows or the
 * keyboard, and the reading on the tag follows its own pin rather than the turning.
 */
function BalanceCard({ item, startIndex, pinnedKeyIndex, period, priceLabel, nowMS, isRefreshing, onRefresh, onPinKey, onUnpinKey }: {
  item: ProviderBalanceItem;
  /** The credential the card opens on: the one the tag reports. */
  startIndex: number;
  pinnedKeyIndex?: number;
  period?: DeepSeekPricingPeriod;
  priceLabel?: string;
  nowMS: number;
  isRefreshing: boolean;
  onRefresh?: () => void;
  onPinKey?: (keyIndex: number) => void;
  onUnpinKey?: () => void;
}) {
  const t = useT();
  const [root, setRoot] = React.useState<HTMLDivElement | null>(null);
  const direction = useDirection();
  const [browsed, setBrowsed] = React.useState(startIndex);
  const total = item.keys.length;
  const isMultiKey = total > 1;
  // A refresh can drop the credential in view; the card then shows the primary one, and the
  // counter, the pressed pin and the pin's argument all follow that resolved credential rather
  // than the gone index. Turning resumes from it too.
  const key = pickProviderBalanceKey(item, browsed);
  const position = key ? item.keys.findIndex((entry) => entry.key_index === key.key_index) : -1;
  const step = React.useCallback((delta: number) => {
    setBrowsed((current) => {
      const resolved = pickProviderBalanceKey(item, current);
      const at = resolved ? item.keys.findIndex((entry) => entry.key_index === resolved.key_index) : 0;
      const next = item.keys[Math.min(Math.max(at + delta, 0), total - 1)];
      return next ? next.key_index : current;
    });
  }, [item.keys, total]);
  // Only a reading of several credentials is browsed, so only that one takes the wheel.
  useWheelStep(root, (isUp) => step(isUp ? -1 : 1), isMultiKey);

  const readout = key ? buildApiConnectionKeyReadout(item.official_provider, key, t, nowMS) : { rows: [], notes: [] };
  const notes = [...readout.notes];
  if (key?.observed_at_ms) notes.push(formatBalanceObservedTime(key.observed_at_ms, nowMS, t));
  const isPinnedHere = pinnedKeyIndex !== undefined && key !== undefined && pinnedKeyIndex === key.key_index;
  const refreshLabel = t(balanceCopyKeys(item.official_provider).refreshOne);
  const pinLabel = t(isPinnedHere ? 'pro.balance_key_unpin' : 'pro.balance_key_pin');
  // The pin keeps one place in the head for every credential, pressed on the one the tag reports,
  // so turning the card never moves it or the refresh in the footer.
  const pin = isMultiKey && (onPinKey || onUnpinKey) ? (
    <ToolButton
      className={styles['key-browser-pin']}
      variant={isPinnedHere ? 'active' : 'ghost'}
      size="icon-sm"
      icon={<PinOutlined />}
      label={pinLabel}
      aria-pressed={isPinnedHere}
      onClick={() => (isPinnedHere ? onUnpinKey?.() : key && onPinKey?.(key.key_index))}
    />
  ) : null;

  return (
    <div
      ref={setRoot}
      className={styles['key-browser-card']}
      data-testid="balance-key-card"
      onKeyDown={isMultiKey ? (event) => {
        if (event.key === (direction === 'rtl' ? 'ArrowRight' : 'ArrowLeft') || event.key === 'ArrowUp') {
          event.preventDefault();
          step(-1);
        } else if (event.key === (direction === 'rtl' ? 'ArrowLeft' : 'ArrowRight') || event.key === 'ArrowDown') {
          event.preventDefault();
          step(1);
        }
      } : undefined}
    >
      <TooltipReadout
        heading={(
          <span className={styles['key-browser-head']}>
            <span className={styles['key-browser-mask']}>
              {isMultiKey
                ? key?.key_mask || t('pro.key_label', { n: (key?.key_index ?? 0) + 1 })
                : t(balanceCopyKeys(item.official_provider).tipHeading)}
            </span>
            {pin}
          </span>
        )}
        rows={[
          ...(period && priceLabel ? [{
            name: t('pro.deepseek_price_period'),
            value: <span className={styles['price-period']}>{priceMarker(period)}<span className="glyph-label">{priceLabel}</span></span>,
            isText: true,
          }] : []),
          ...readout.rows.map((row) => ({
            name: row.label,
            value: row.value,
            tone: row.tone,
            color: row.color,
            share: row.share,
            isText: !row.isFigure,
            meter: row.meter,
          })),
        ]}
        notes={notes}
        footer={(
          <span className={styles['key-browser-foot']}>
            {isMultiKey ? (
              <span className={styles['key-browser-nav']}>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  icon={<LeftOutlined className="rtl-mirror" />}
                  aria-label={t('pro.balance_key_prev')}
                  disabled={position <= 0}
                  // At either end the arrow stays focusable, so the card keeps the keyboard and
                  // the arrow keys keep turning the credential the other way.
                  focusableWhenDisabled
                  onClick={() => step(-1)}
                />
                <span className={styles['key-browser-count']} aria-live="polite">{t('pro.balance_key_counter', { current: position + 1, total })}</span>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  icon={<RightOutlined className="rtl-mirror" />}
                  aria-label={t('pro.balance_key_next')}
                  disabled={position >= total - 1}
                  focusableWhenDisabled
                  onClick={() => step(1)}
                />
              </span>
            ) : <span />}
            <span className={styles['key-browser-actions']}>
              {onRefresh && (
                // The glyph turns while the read is in flight; the button stays put rather than
                // greying out under the pointer, and a second press waits for the first.
                <ToolButton
                  variant="ghost"
                  size="icon-sm"
                  icon={<ReloadOutlined spin={isRefreshing} />}
                  label={refreshLabel}
                  aria-busy={isRefreshing}
                  onClick={() => { if (!isRefreshing) onRefresh(); }}
                />
              )}
            </span>
          </span>
        )}
      />
    </div>
  );
}

function BalanceBadge({
  item,
  summary,
  isRefreshing,
  isStatic,
  onRefresh,
  period,
  pinnedKeyIndex,
  onPinKey,
  onUnpinKey,
}: BalanceBadgeProps & { period?: DeepSeekPricingPeriod }) {
  const t = useT();
  const nowMS = useVisibleNow();
  const priceLabel = period && t(PRICE_LABELS[period]);
  const label = onRefresh
    ? t(balanceCopyKeys(item.official_provider).badgeRefreshLabel, { summary: summary.staticText })
    : summary.label;
  const card = isStatic ? undefined : (
    <BalanceCard
      item={item}
      startIndex={summary.keyIndex}
      pinnedKeyIndex={pinnedKeyIndex}
      period={period}
      priceLabel={priceLabel}
      nowMS={nowMS}
      isRefreshing={isRefreshing}
      onRefresh={onRefresh}
      onPinKey={onPinKey}
      onUnpinKey={onUnpinKey}
    />
  );

  return (
    <GlyphBadge
      glyph={isRefreshing ? <ReloadOutlined spin /> : item.official_provider === 'opencode' ? <GaugeOutlined /> : <WalletOutlined />}
      label={priceLabel ? t('pro.balance_with_price', { balance: label, price: priceLabel }) : label}
      card={card}
      isCardInteractive
      tone={summary.tone}
      isBusy={isRefreshing}
      isStatic={isStatic}
      onClick={onRefresh}
      data-testid="api-connection-balance-badge"
    >
      {isStatic && !summary.segments ? <span>{summary.staticText}</span> : <BalanceFigure summary={summary} />}
    </GlyphBadge>
  );
}
