import React from 'react';
import { cn } from '@/shared/lib/utils';
import { useT } from '../../i18n';
import { successRateTone } from '../../types/usageEventMetrics';
import { Tooltip, TooltipReadout } from './Tooltip';
import type { ActivityBlock } from '../../../features/dashboard/components/dashboardProvidersLogic';
import styles from './ActivityStrip.module.css';

const PLAIN_NUMBER_FORMAT = new Intl.NumberFormat('en');
export interface ActivityStripProps {
  blocks: ActivityBlock[];
  labels: readonly string[];
  /** The row's name, for the strip's accessible label. */
  name: string;
  className?: string;
}

/**
 * A row's window as a row of bars, oldest on the left and the present on the right.
 *
 * The window rate beside it averages the present into the past: a provider that served all day
 * and has failed for the last hour still reads healthy. Each bar is one bucket: its height and the
 * depth of its green are the bucket's volume and, below the console's healthy band
 * (`successRateTone`), its cap is the share that failed, in the band's tone. When and how much the
 * row served, and where in the window its failures sit, read at a glance. The dashboard's
 * provider panel and the providers list draw the same strip, so a window reads the same on both.
 */
export const ActivityStrip = React.memo(function ActivityStrip({ blocks, labels, name, className }: ActivityStripProps) {
  const t = useT();
  const history = React.useMemo(() => blocks.flatMap((block, index) => {
    if (block.total <= 0 || block.successRate === null) return [];
    const requests = PLAIN_NUMBER_FORMAT.format(block.total);
    const rate = `${block.successRate.toFixed(1)}%`;
    return [{
      key: block.startMs,
      label: labels[index],
      requests,
      rate,
      tone: successRateTone(block.successRate),
      text: `${labels[index]}: ${t('dash.providers_activity_block', { n: requests, rate })}`,
    }];
  }), [blocks, labels, t]);
  // Bars are drawn against the row's own busiest bucket. The square root keeps a quiet hour from
  // vanishing beside a busy one, and a floor keeps a single request a visible bar.
  const peak = React.useMemo(() => blocks.reduce((max, block) => Math.max(max, block.total), 0), [blocks]);
  const idleCount = blocks.length - history.length;
  const idleNote = history.length > 0 && idleCount > 0
    ? t('dash.providers_activity_idle_other', { n: idleCount })
    : null;
  const historyText = history.length > 0
    ? `${history.map((reading) => reading.text).join('; ')}${idleNote ? `; ${idleNote}` : ''}`
    : t('dash.providers_activity_idle');
  // The keyboard reading of the whole window: one row per active bucket, its time on the left and
  // the request count and success rate as two aligned columns on the right.
  const historyHint = () => history.length > 0
    ? (
      <TooltipReadout
        className={styles['history']}
        heading={t('dash.providers_activity', { name })}
        rows={history.map((reading) => ({
          key: String(reading.key),
          name: reading.label,
          value: reading.requests,
          share: <span className={reading.tone === 'warn' ? 'text-warn' : reading.tone === 'danger' ? 'text-danger' : undefined}>{reading.rate}</span>,
        }))}
        notes={idleNote ? [idleNote] : undefined}
      />
    )
    : t('dash.providers_activity_idle');
  return (
    <Tooltip
      title={historyHint}
      isFocusOnly
      classNames={{ root: styles['history-tooltip'] }}
    >
      {/* One focus stop gives keyboard and screen-reader users the whole history without turning
          two dozen decorative bars into two dozen tab stops. A pointer reads one bar at a
          time: the gaps between bars belong to the strip, so a hover hint here would open over
          the reading of the bar the pointer crossed onto. */}
      <div
        className={cn(styles['strip'], className)}
        role="img"
        tabIndex={0}
        aria-label={`${t('dash.providers_activity', { name })}: ${historyText}`}
      >
        {blocks.map((block, index) => {
          const tone = block.successRate === null ? 'idle' : successRateTone(block.successRate);
          const card = block.successRate === null
            ? { heading: labels[index], notes: [t('dash.providers_activity_idle')] }
            : {
              heading: labels[index],
              rows: [
                { label: t('dash.providers_activity_requests'), value: PLAIN_NUMBER_FORMAT.format(block.total) },
                {
                  label: t('dash.success_rate_short'),
                  value: `${block.successRate.toFixed(1)}%`,
                  tone: tone === 'warn' || tone === 'danger' ? tone : undefined,
                },
              ],
            };
          const fill = peak > 0 && block.total > 0 ? Math.max(0.25, Math.sqrt(block.total / peak)) : 0;
          const fail = tone === 'warn' || tone === 'danger' ? block.failure / block.total : 0;
          const geometry = { '--bar-fill': fill, '--bar-fail': fail } as React.CSSProperties;
          return (
            <Tooltip key={block.startMs} card={card}>
              {/* A bar is a reading, not a second action for the row it sits in: tapping it
                  opens its hint instead of following the row to the row's own action. */}
              <span
                aria-hidden="true"
                className={cn(styles['bar'], styles[`tone-${tone}`])}
                style={geometry}
                onClick={(event) => event.stopPropagation()}
              />
            </Tooltip>
          );
        })}
      </div>
    </Tooltip>
  );
});
