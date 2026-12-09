import React from 'react';
import { cn } from '@/shared/lib/utils';
import styles from './Fold.module.css';

export interface FoldProps {
  isOpen: boolean;
  children: React.ReactNode;
  id?: string;
  className?: string;
}

/**
 * A disclosure body that unfolds from its own height instead of appearing.
 *
 * The body is mounted the first time it opens and kept afterwards, so closing can fold it away
 * rather than cut it, and a list of collapsed cards does not pay for every closed body up front.
 * A body that mounts already open is shown at once; one opened later mounts folded on one commit
 * and flips `data-open` after a paint so the browser always has a committed `0fr` start state to
 * transition from. The caller's class sits inside the clipping row and its shadow bleed gutter, so
 * outer `--shadow-edge` rings and drop shadows are never clipped during the transition and never
 * pop in when it finishes.
 */
export function Fold({ isOpen, children, id, className }: FoldProps) {
  const [hasOpened, setHasOpened] = React.useState(isOpen);
  const [isShown, setIsShown] = React.useState(isOpen);

  React.useEffect(() => {
    if (!isOpen) {
      setIsShown(false);
      return undefined;
    }
    if (!hasOpened) {
      setHasOpened(true);
      return undefined;
    }
    if (isShown) return undefined;
    let innerFrame = 0;
    const outerFrame = requestAnimationFrame(() => {
      innerFrame = requestAnimationFrame(() => setIsShown(true));
    });
    return () => {
      cancelAnimationFrame(outerFrame);
      cancelAnimationFrame(innerFrame);
    };
  }, [isOpen, hasOpened, isShown]);

  if (!hasOpened) return null;
  return (
    <div id={id} className={styles['fold']} data-open={isShown || undefined}>
      <div className={styles['fold-inner']}>
        <div className={styles['fold-bleed']}>
          <div className={cn(styles['fold-content'], className)}>{children}</div>
        </div>
      </div>
    </div>
  );
}
