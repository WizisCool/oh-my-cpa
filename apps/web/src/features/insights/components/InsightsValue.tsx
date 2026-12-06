import React from 'react';
import { cn } from '@/shared/lib/utils';
import { KeyOutlined } from '../../../shared/components/icons';
import type { InsightsDimension } from '../../../shared/types/insightsCube';
import type { InsightsLabels } from '../../../shared/hooks/useInsightsLabels';
import styles from '../insights.module.css';

interface InsightsValueProps {
  dimension: InsightsDimension;
  id: string;
  labels: InsightsLabels;
  /** Prints the secondary line (a key's mask, a credential's provider) beside the name. */
  hasDetail?: boolean;
  className?: string;
}

/**
 * One value as the page names it everywhere: its mark, then its name. A model shows its maker, a
 * provider and a credential their brand, and a key the key glyph, so a row is recognised before it
 * is read and the same value looks the same in a ranking, a chip, a table and the drawer.
 */
export const InsightsValue: React.FC<InsightsValueProps> = ({ dimension, id, labels, hasDetail = false, className }) => {
  const isNonKey = dimension === 'key' && labels.isNonKey(id);
  const mark = dimension === 'key' ? <KeyOutlined aria-hidden="true" /> : labels.mark(dimension, id);
  const detail = hasDetail ? labels.detail(dimension, id) : undefined;
  return (
    <span className={cn(styles['value'], className)} data-tip={id}>
      <span className={cn(styles['value-mark'], dimension === 'key' && styles['value-mark-glyph'])} aria-hidden="true">{mark}</span>
      <span className={cn(styles['value-name'], 'glyph-label is-clipped', isNonKey && styles['is-muted'])}>{labels.label(dimension, id)}</span>
      {detail && <span className={cn(styles['value-detail'], 'glyph-label is-clipped')}>{detail}</span>}
    </span>
  );
};
