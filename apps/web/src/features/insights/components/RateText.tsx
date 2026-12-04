import React from 'react';
import { cacheScaleMix, formatCacheRate } from '../../../shared/theme/cacheScale';
import styles from '../insights.module.css';

/** A cache-read rate on the console's yellow-to-green ramp, or a dash where no prompt was read. */
export function CacheRateText({ rate }: { rate: number | null }) {
  if (rate === null) return <span className={styles['is-muted']}>—</span>;
  const mix = cacheScaleMix(rate);
  return (
    <span
      className={styles['rate-text']}
      style={{ '--rate-from': mix.from, '--rate-to': mix.to, '--rate-from-share': mix.fromShare } as React.CSSProperties}
    >
      {formatCacheRate(rate)}
    </span>
  );
}
