import React from 'react';
import { cn } from '@/shared/lib/utils';
import { useSelectionThumb } from '@/shared/components/ui/selection-thumb';
import { Count } from '../../shared/components/common/Count';
import { useT } from '../../shared/i18n';
import { MakerMark } from './ModelMarks';
import { formatCount, OTHER_MAKERS, type MakerCount, type ModelScope } from './modelListing';
import styles from './MakerRail.module.css';

export interface RailLens {
  kind: 'all' | 'used' | 'unpriced';
  label: string;
  /** `undefined` while the reading it counts is not in. */
  count?: number;
}

export interface MakerRailProps {
  lenses: readonly RailLens[];
  /** Every maker of the directory in the page's order, whatever the search has left of it. */
  makers: readonly MakerCount[];
  /** What the search and the filters leave each maker, which is what choosing it will list. */
  countOf: (id: string) => number;
  /** The lens in force, absent while the list is held to a maker. */
  lens?: RailLens['kind'];
  /** The entry the scope lights, which for a maker without a section of its own is the one that holds it. */
  activeMaker?: string;
  onScope: (scope: ModelScope) => void;
}

/**
 * What the list is held to: everything, what traffic or the price book says about it, or one maker.
 *
 * The makers keep their places while a search narrows them - one with nothing left goes quiet rather
 * than away - so the rail stays a map the hand learns. Beside the list it stands as a column; where
 * there is no room for one it is a strip above it.
 */
export const MakerRail = React.memo(function MakerRail({ lenses, makers, countOf, lens, activeMaker, onScope }: MakerRailProps) {
  const t = useT();
  const thumbRef = useSelectionThumb<HTMLDivElement>('[aria-pressed="true"]', 'aria-pressed');
  return (
    <div ref={thumbRef} className={cn(styles.rail, 'omc-thumb-host scroll-fade-x')} role="group" aria-label={t('models.filter_makers')}>
      {lenses.map(({ kind, label, count }) => (
        <button
          key={kind}
          type="button"
          className={styles.entry}
          data-maker={kind === 'all' ? '' : undefined}
          data-lens={kind}
          data-empty={count === 0 || undefined}
          aria-pressed={lens === kind}
          onClick={() => onScope({ kind })}
        >
          <span className={cn(styles.label, 'glyph-label is-clipped')}>{label}</span>
          <Count>{count !== undefined && formatCount(count)}</Count>
        </button>
      ))}
      <span className={styles.caption} aria-hidden="true"><span>{t('models.makers')}</span></span>
      {makers.map(({ id, maker }) => {
        const count = countOf(id);
        return (
          <button
            key={id}
            type="button"
            className={styles.entry}
            data-maker={id}
            data-empty={count === 0 || undefined}
            aria-pressed={activeMaker === id}
            onClick={() => onScope(activeMaker === id ? { kind: 'all' } : { kind: 'maker', id })}
          >
            <MakerMark section={id} size={16} />
            <span className={cn(styles.label, 'glyph-label is-clipped')}>{id === OTHER_MAKERS ? t('models.other_makers') : maker?.name}</span>
            {/* Always a figure, hidden at zero: a count that came and went would make the thumb measure itself again. */}
            <Count>{formatCount(count)}</Count>
          </button>
        );
      })}
    </div>
  );
});
