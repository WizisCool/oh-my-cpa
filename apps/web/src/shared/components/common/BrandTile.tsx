import React from 'react';
import { cn } from '@/shared/lib/utils';
import styles from './BrandTile.module.css';

export interface BrandTileProps extends React.HTMLAttributes<HTMLSpanElement> {
  /** The tile's box in pixels: the mark's own size, not a control's height. */
  size: number;
}

/**
 * The quiet tile a brand mark stands on, whichever ground it is drawn on.
 *
 * One material - the palette's ink washed over whatever is behind it - so a logo reads the same on
 * the page, on a card, on a provider's band and in a drawer head, in every palette and both modes.
 * The tile is a picture, not a control: a pressable mark is an `IconTileButton`.
 */
export const BrandTile = React.forwardRef<HTMLSpanElement, BrandTileProps>(
  ({ size, className, style, children, ...props }, ref) => (
    <span
      ref={ref}
      className={cn(styles.tile, className)}
      style={{ width: size, height: size, ...style }}
      {...props}
    >
      {children}
    </span>
  ),
);
BrandTile.displayName = 'BrandTile';
