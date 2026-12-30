import React from 'react';
import { cn } from '@/shared/lib/utils';

export interface PanelTitleProps {
  /** An optional glyph; it takes the muted ink so the title, not the icon, carries the weight. */
  icon?: React.ReactNode;
  children: React.ReactNode;
  /** Quiet metadata that qualifies the title (such as a row count), set beside it on the leading side. */
  meta?: React.ReactNode;
  /** A control that acts on this panel alone, pinned to the head's right edge. */
  extra?: React.ReactNode;
  /** Allow long localized titles to wrap across lines while keeping the leading glyph aligned to line 1. */
  wrap?: boolean;
}

/**
 * A card's head: glyph, title and the one control that acts on that card.
 *
 * Pages used to build this inline with a flex `div` per card, which is how the same head came to
 * have three gaps and two icon colours on one page. `extra` lives inside the title row here so
 * that it wraps below the title on a narrow card instead of overlapping it.
 */
export function PanelTitle({ icon, children, meta, extra, wrap = false }: PanelTitleProps) {
  return (
    <div className={cn('panel-title', wrap && 'is-wrapping')}>
      <span className="panel-title-main">
        {icon !== undefined && <span className={cn('panel-title-icon', wrap && 'glyph-lead')}>{icon}</span>}
        <span className={cn('panel-title-text glyph-label', !wrap && 'is-clipped')}>{children}</span>
        {meta !== undefined && meta !== null && <span className="panel-title-meta glyph-label">{meta}</span>}
      </span>
      {extra !== undefined && extra !== null && <span className="panel-title-extra">{extra}</span>}
    </div>
  );
}
