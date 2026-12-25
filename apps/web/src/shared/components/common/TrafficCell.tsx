import { cn } from '@/shared/lib/utils';
import { useT } from '../../i18n';
import { successRateTone } from '../../types/usageEventMetrics';
import type { TrafficBucket } from '../../types/dashboard';
import { activityBlocks, type TrafficGrid } from '../../../features/dashboard/components/dashboardProvidersLogic';
import { ActivityStrip } from './ActivityStrip';
import { Meter } from './Meter';
import { Tooltip } from './Tooltip';
import styles from './TrafficCell.module.css';

export interface TrafficCellProps {
  /** The row's traffic over the page's window; `undefined` while it is unknown. */
  traffic: { total: number; successRate: number | null } | undefined;
  /**
   * The same window bucket by bucket, when the page read it per bucket. It replaces the rate's
   * meter: the strip carries the rate too, and also where in the window the failures sit.
   */
  activity?: { name: string; buckets: readonly TrafficBucket[]; grid: TrafficGrid };
}

/**
 * A row's request count and success rate over the page's window, with the window drawn under it:
 * bucket by bucket where the page has the buckets, otherwise the rate as a meter. The Gateway lists (providers, client keys) both show it, so a reader compares the
 * same reading in the same shape on either page.
 */
export function TrafficCell({ traffic, activity }: TrafficCellProps) {
  const t = useT();
  if (!traffic) {
    const hint = t('pro.traffic_unknown');
    // The dash is focusable and named, so a keyboard reaches the hint and a screen reader hears it.
    return (
      <Tooltip title={hint}>
        <span className={styles['muted']} tabIndex={0} role="img" aria-label={hint}>—</span>
      </Tooltip>
    );
  }
  const strip = activity
    ? (
      <ActivityStrip
        className={styles['strip']}
        name={activity.name}
        blocks={activityBlocks(activity.buckets, activity.grid.fromMs, activity.grid.toMs, activity.grid.bucketMs)}
        labels={activity.grid.labels}
      />
    )
    : null;
  // A quiet window keeps the cell's shape where the page draws strips: the column reads as one
  // set of bars down every row, and a row's height never depends on whether it served.
  if (traffic.total === 0) {
    if (!strip) return <span className={styles['muted']}>{t('pro.traffic_none')}</span>;
    return (
      <div className={styles['traffic']}>
        <div className={styles['line']}><span className={styles['idle']}>{t('pro.traffic_none')}</span></div>
        {strip}
      </div>
    );
  }
  // The rate's colour is the console's one band (successRateTone), carried by the number as
  // well as by the strip or meter: at a measured 0% the meter has no width to paint.
  const tone = successRateTone(traffic.successRate);
  const rate = traffic.successRate ?? 0;
  return (
    <div className={styles['traffic']}>
      <div className={styles['line']}>
        <span className={styles['requests']}>{t('pro.traffic_requests', { n: traffic.total.toLocaleString('en') })}</span>
        <span className={cn(styles['rate'], styles[`tone-${tone}`])}>{`${rate.toFixed(1)}%`}</span>
      </div>
      {strip ?? <Meter className={styles['meter']} value={rate} color={`var(--${tone === 'neutral' ? 'meta' : tone})`} />}
    </div>
  );
}
