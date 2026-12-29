import React from 'react';
import { cn } from '@/shared/lib/utils';
import { useSelectionThumb } from '../ui/selection-thumb';
import styles from './Workbench.module.css';

export interface WorkbenchSection<Id extends string = string> {
  id: Id;
  label: string;
  icon: React.ReactNode;
  /** What the section has to say at its trailing edge, such as the dot of an unsaved edit. */
  mark?: React.ReactNode;
}

export interface WorkbenchProps<Id extends string> {
  sections: readonly WorkbenchSection<Id>[];
  /** Absent while the column shows something that is no section, such as search results. */
  currentId?: Id;
  onSelect: (id: Id) => void;
  /** The rail's accessible name. */
  label: string;
  isInert?: boolean;
  className?: string;
  /** The settings column, one `.workbench-main`. */
  children: React.ReactNode;
}

/**
 * The frame both settings pages stand on: a rail that picks a section beside the one column that
 * shows it. CPA's configuration and the console's own settings sit next to each other in the
 * sidebar, so the rail and the column hold their places when a reader moves between the two.
 *
 * The current section's wash glides between rows (`useSelectionThumb`). Under 900px the rail is a
 * strip over the column and keeps the current section in view.
 */
export function Workbench<Id extends string>({ sections, currentId, onSelect, label, isInert, className, children }: WorkbenchProps<Id>) {
  const railRef = useSelectionThumb<HTMLElement>('[aria-current]', 'aria-current');

  React.useEffect(() => {
    const rail = railRef.current;
    if (!rail) return undefined;
    const reveal = () => {
      if (rail.scrollWidth <= rail.clientWidth) return;
      rail.querySelector('[aria-current]')?.scrollIntoView({ block: 'nearest', inline: 'center' });
    };
    reveal();
    if (typeof ResizeObserver === 'undefined') return undefined;
    let lastWidth = rail.clientWidth;
    const observer = new ResizeObserver(() => {
      if (rail.clientWidth === lastWidth) return;
      lastWidth = rail.clientWidth;
      reveal();
    });
    observer.observe(rail);
    return () => observer.disconnect();
  }, [currentId, railRef]);

  return (
    <div className={cn('workbench', className)} inert={isInert}>
      <nav ref={railRef} className={cn('omc-thumb-host omc-thumb-wash scroll-fade-x', styles['rail'])} aria-label={label}>
        {sections.map((section) => (
          <button
            key={section.id}
            type="button"
            className={styles['entry']}
            aria-current={section.id === currentId ? 'page' : undefined}
            onClick={() => onSelect(section.id)}
          >
            <span className={styles['glyph']} aria-hidden="true">{section.icon}</span>
            <span className={cn(styles['label'], 'glyph-label is-clipped')} data-tip={section.label} data-tip-overflow="">
              {section.label}
            </span>
            {section.mark}
          </button>
        ))}
      </nav>
      {children}
    </div>
  );
}

/**
 * Which way a section's settings arrive when the current section changes: `forward` for one further
 * down the rail, `back` for one further up, nothing on the first draw. It goes on a keyed
 * `.workbench-section` as `data-enter`.
 */
export function useSectionEntrance(index: number): 'forward' | 'back' | undefined {
  const [shown, setShown] = React.useState<{ index: number; entrance?: 'forward' | 'back' }>({ index });
  if (shown.index !== index) setShown({ index, entrance: index > shown.index ? 'forward' : 'back' });
  return shown.entrance;
}
