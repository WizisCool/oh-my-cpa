import React from 'react';

export interface PanelTitleProps {
  /** An optional glyph; it takes the muted ink so the title, not the icon, carries the weight. */
  icon?: React.ReactNode;
  children: React.ReactNode;
  /** Quiet metadata that qualifies the title (such as a row count), set beside it on the leading side. */
  meta?: React.ReactNode;
  /** A control that acts on this panel alone, pinned to the head's right edge. */
  extra?: React.ReactNode;
}

/**
 * A card's head: glyph, title and the one control that acts on that card.
 *
 * Pages used to build this inline with a flex `div` per card, which is how the same head came to
 * have three gaps and two icon colours on one page. `extra` lives inside the title row here so
 * that it wraps below the title on a narrow card instead of overlapping it.
 */
export function PanelTitle({ icon, children, meta, extra }: PanelTitleProps) {
  return (
    <div className="panel-title">
      <span className="panel-title-main">
        {icon !== undefined && <span className="panel-title-icon">{icon}</span>}
        <span className="panel-title-text glyph-label is-clipped">{children}</span>
        {meta !== undefined && meta !== null && <span className="panel-title-meta glyph-label">{meta}</span>}
      </span>
      {extra !== undefined && extra !== null && <span className="panel-title-extra">{extra}</span>}
    </div>
  );
}
