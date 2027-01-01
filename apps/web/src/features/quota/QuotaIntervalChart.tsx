import React from 'react';
import { niceAxis, stepColumn } from '@/shared/charts/stackedColumnsLayout';
import { SectionHeading } from '@/shared/components/common/SectionHeading';
import { ResponsiveSegmented } from '@/shared/components/common/ResponsiveSegmented';
import { TooltipReadout } from '@/shared/components/common/Tooltip';
import { useDirection } from '@/shared/components/ui/direction';
import { useT } from '@/shared/i18n';
import { useDisplayCurrency } from '@/shared/types/CurrencyDisplayContext';
import type { QuotaCycleInterval } from '@/shared/types/quota';
import { formatTokens, formatTokensFull } from '@/shared/types/tokenDisplay';
import { useTokenDisplayStyle } from '@/shared/types/tokenDisplayContext';
import { formatLedgerMoney, intervalEvidence, ledgerPercent } from './quotaLedger';
import styles from './QuotaIntervalChart.module.css';

type Measure = 'cost_nanos' | 'tokens';

export function QuotaIntervalChart({ intervals }: { intervals: readonly QuotaCycleInterval[] }) {
  const t = useT();
  const { currency } = useDisplayCurrency();
  const { style } = useTokenDisplayStyle();
  const isRtl = useDirection() === 'rtl';
  const stripeId = React.useId();
  const [preferred, setPreferred] = React.useState<Measure>('cost_nanos');
  const [at, setAt] = React.useState<number | null>(null);
  const attributed = intervals.filter((i) => !i.is_mid_cycle_reset && !i.is_unattributed && i.delta_percent > 0 && i.per_percent);
  if (attributed.length < 3) return null;
  const options = [
    { value: 'cost_nanos' as const, label: t('quota.ledger_value_per') },
    { value: 'tokens' as const, label: t('quota.ledger_tokens_per') },
  ].filter(({ value }) => (value !== 'cost_nanos' || currency.rate !== null)
    && attributed.filter((i) => i.per_percent?.[value] != null).length >= 3
    && attributed.some((i) => (i.per_percent?.[value] ?? 0) > 0));
  if (!options.length) return null;
  const { value: measure, label } = options.find((option) => option.value === preferred) ?? options[0];
  const format = (value: number, exact = false) => measure === 'cost_nanos'
    ? formatLedgerMoney(value, currency, exact)
    : exact ? formatTokensFull(value) : formatTokens(value, style);
  const peak = Math.max(...attributed.map((i) => i.per_percent?.[measure] ?? 0));
  const scale = measure === 'cost_nanos' ? (currency.rate ?? 1) / 1e9 : 1;
  const axis = niceAxis(peak * scale, 3);
  // A reset occupies a narrow break, not a backwards bar. Unattributed jumps keep their entire width.
  const total = intervals.reduce((sum, i) => sum + i.delta_percent, 0);
  const widths = intervals.map((i) => i.is_mid_cycle_reset ? total * 0.025 : i.delta_percent);
  const extent = widths.reduce((sum, width) => sum + width, 0);
  let offset = 0;
  const bars = intervals.map((interval, index) => {
    const width = 100 * widths[index] / extent;
    const x = isRtl ? 100 - offset - width : offset;
    offset += width;
    const value = interval.is_unattributed || interval.is_mid_cycle_reset ? undefined : interval.per_percent?.[measure];
    return { interval, value, width, x, height: 100 * (value ?? 0) * scale / axis.max };
  });
  const current = at === null ? undefined : bars[at];
  const read = (event: React.PointerEvent<HTMLDivElement>) => {
    const rect = event.currentTarget.getBoundingClientRect();
    const x = (event.clientX - rect.left) * 100 / rect.width;
    const index = bars.findIndex((bar) => x >= bar.x && x <= bar.x + bar.width);
    if (index >= 0) setAt(index);
  };
  return (
    <div className={styles.chart} data-testid="quota-interval-chart">
      <SectionHeading as="h4" title={t('quota.ledger_breakdown')} hint={t('quota.ledger_distribution_hint')}
        extra={options.length > 1 ? (
          <ResponsiveSegmented<Measure> phoneMaxInline={1} size="sm" aria-label={t('quota.ledger_per')} options={options} value={measure}
            onChange={(value) => { setPreferred(value); setAt(null); }} />
        ) : <span>{label}</span>} />
      <div className={styles.graph}>
        <div className={styles.axis} aria-hidden="true">
          {axis.ticks.map((tick) => <bdi key={tick} style={{ bottom: `${100 * tick / axis.max}%` }} dir="ltr">{format(tick / scale)}</bdi>)}
        </div>
        <div className={styles.plot} tabIndex={0} role="group" aria-label={label}
          onFocus={() => setAt((index) => index ?? 0)} onBlur={() => setAt(null)}
          onPointerMove={(event) => { if (event.pointerType !== 'touch') read(event); }}
          onPointerDown={(event) => { event.currentTarget.focus({ preventScroll: true }); read(event); }}
          onPointerLeave={(event) => { if (event.pointerType !== 'touch') setAt(null); }}
          onPointerCancel={() => setAt(null)}
          onKeyDown={(event) => {
            if (event.key === 'Escape' && current) {
              event.preventDefault();
              event.stopPropagation();
              setAt(null);
              return;
            }
            const key = isRtl && event.key === 'ArrowLeft' ? 'ArrowRight' : isRtl && event.key === 'ArrowRight' ? 'ArrowLeft' : event.key;
            const next = stepColumn(at, key, bars.length);
            if (next === null) return;
            event.preventDefault();
            setAt(next);
          }}>
          <svg width="100%" height="100%" aria-hidden="true">
            <defs>
              <pattern id={stripeId} width="6" height="6" patternUnits="userSpaceOnUse">
                <path d="M0 6L6 0" stroke="var(--muted)" strokeOpacity="0.4" />
              </pattern>
            </defs>
            {axis.ticks.map((tick) => {
              const y = `${100 - 100 * tick / axis.max}%`;
              return <line key={tick} x1="0" x2="100%" y1={y} y2={y} stroke="var(--border-soft)" />;
            })}
            {bars.map(({ interval, value, x, width, height }, index) => {
              const center = `${x + width / 2}%`;
              if (interval.is_mid_cycle_reset) return <line key={index} x1={center} x2={center} y2="100%" stroke="var(--muted)" strokeDasharray="3 3" />;
              return <g key={index}>
                {at === index && <rect x={`${x}%`} width={`${width}%`} height="100%" fill="var(--hover-inset)" />}
                {value == null ? (
                  <rect x={`${x}%`} width={`${width}%`} height="100%" fill={`url(#${stripeId})`} />
                ) : (
                  <g className={styles.bar} opacity={at != null && at !== index ? 0.5 : 1}>
                    <rect x={`${x}%`} width={`${width}%`} y={`${100 - height}%`} height={`${height}%`}
                      fillOpacity={at === index ? 0.55 : 0.24} />
                    <line x1={`${x}%`} x2={`${x + width}%`} y1={`${100 - height}%`} y2={`${100 - height}%`} />
                  </g>
                )}
              </g>;
            })}
          </svg>
          <div className={styles.ends} aria-hidden="true">
            <bdi>{ledgerPercent(intervals[0].from_percent)}</bdi>
            {bars.slice(0, -1).map(({ x, width, interval }, i) => {
              const edge = isRtl ? x : x + width;
              if (interval.is_mid_cycle_reset || bars[i + 1].interval.is_mid_cycle_reset
                || width < 15 || bars[i + 1].width < 15) return null;
              return <bdi key={i} className={styles.boundary} style={{ left: `${edge}%` }}>{ledgerPercent(interval.to_percent)}</bdi>;
            })}
            <bdi>{ledgerPercent(intervals[intervals.length - 1].to_percent)}</bdi>
          </div>
          <div aria-live="polite">
            {current && <div className={styles.readout} style={current.x + current.width / 2 > 50 ? { left: 0 } : { right: 0 }}>
              <TooltipReadout heading={<bdi dir="ltr">{ledgerPercent(current.interval.from_percent)} – {ledgerPercent(current.interval.to_percent)}</bdi>}
                rows={current.interval.is_mid_cycle_reset || current.interval.is_unattributed ? [] : [
                  { name: label, value: current.value == null ? '—' : format(current.value, true) },
                  { name: t('quota.capacity_requests'), value: formatTokensFull(current.interval.requests) },
                  { name: t('quota.capacity_tokens_label'), value: formatTokensFull(current.interval.tokens) },
                ]}
                notes={intervalEvidence(current.interval, t)} />
            </div>}
          </div>
        </div>
      </div>
    </div>
  );
}
