import React from 'react';
import type { ProviderBalanceBadgeSummary } from './apiConnectionBalances';
import styles from './BalanceFigure.module.css';

/**
 * A balance reading as the row's badge and the editor's closed head print it: one figure, or for
 * a reading of several limits (OpenCode Go's 5-hour and weekly) each limit's short name and
 * figure, side by side with a hairline rule between them. Bars stay in the tooltip; the badge
 * has no room to draw one legibly.
 */
export function BalanceFigure({ summary }: { summary: ProviderBalanceBadgeSummary }) {
  if (!summary.segments?.length) return <span>{summary.text}</span>;
  return (
    <span className={styles['figure']}>
      {summary.segments.map((segment, index) => (
        <React.Fragment key={segment.key}>
          {index > 0 && <span className={styles['rule']} aria-hidden="true" />}
          <span className={styles['segment']} data-tone={segment.tone}>
            <span className={styles['label']}>{segment.label}</span>
            {segment.value}
          </span>
        </React.Fragment>
      ))}
    </span>
  );
}
