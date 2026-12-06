import React from 'react';
import { cn } from '@/shared/lib/utils';
import { lineSlotChildren } from '@/shared/components/ui/line-slot';
import selectionStyles from './selection.module.css';
import styles from './ChartLegend.module.css';

export interface ChartLegendItem {
  id: string;
  /** The swatch; omitted for a reference line, which draws `isDashed` instead. */
  color?: string;
  isDashed?: boolean;
  content: React.ReactNode;
  /** A toggle when present; without it the entry is a plain key to the figure. */
  onToggle?: () => void;
  isPressed?: boolean;
  isDimmed?: boolean;
  /** Overrides the toggle's tooltip, for an entry that toggles something other than a filter. */
  title?: string;
  testId?: string;
}

interface ChartLegendProps {
  items: readonly ChartLegendItem[];
  label: string;
  className?: string;
  testId?: string;
}

/**
 * A figure's legend: one bounded entry per series, so a swatch can only belong to the name inside its
 * own bounded box. An entry that can be toggled is a button in the console's selection style; the
 * rest - a remainder, a reference line - are plain keys.
 */
export const ChartLegend: React.FC<ChartLegendProps> = ({ items, label, className, testId }) => {
  return (
    <ul className={cn(styles['legend'], className)} aria-label={label} data-testid={testId}>
      {items.map((item) => {
        const mark = item.isDashed
          ? <i className={cn(styles['swatch'], styles['swatch-dashed'])} aria-hidden="true" />
          : <i className={styles['swatch']} style={{ background: item.color }} aria-hidden="true" />;
        const content = lineSlotChildren(item.content, 'glyph-label');
        return (
          <li key={item.id} data-testid={item.testId}>
            {item.onToggle ? (
              <button
                type="button"
                className={cn(styles['button'], selectionStyles['selection-control'])}
                aria-pressed={Boolean(item.isPressed)}
                data-dimmed={Boolean(item.isDimmed)}
                data-tip={item.title}
                onClick={item.onToggle}
              >
                {mark}
                {content}
              </button>
            ) : (
              <>
                {mark}
                {content}
              </>
            )}
          </li>
        );
      })}
    </ul>
  );
};
