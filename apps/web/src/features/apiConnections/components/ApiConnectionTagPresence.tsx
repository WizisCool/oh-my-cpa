import React from 'react';
import { AnimatePresence, INSTANT, m, useSpringTransition } from '../../../shared/motion';
import styles from './ApiConnectionTable.module.css';

const TAG_HIDDEN = { width: 0, opacity: 0, x: -4 } as const;
const TAG_SHOWN = { width: 'auto', opacity: 1, x: 0 } as const;

interface ApiConnectionTagPresenceProps {
  isVisible: boolean;
  /** Advances only when the connection's switch is operated. */
  revision: number;
  /** Lets a tag that may shrink take part in the facts line's remaining width. */
  className?: string;
  children: React.ReactNode;
}

/**
 * One connection tag's presence, shared by every tag on a provider row.
 *
 * A tag animates only when its visibility changes in the render that carries a new switch
 * revision. First paint, balance refreshes, polling and list changes mount or remove it without
 * motion. The wrapper has no padding or edge, so Motion measures the tag's own width.
 */
export function ApiConnectionTagPresence({ isVisible, revision, className, children }: ApiConnectionTagPresenceProps) {
  const enter = useSpringTransition('settle');
  const leave = useSpringTransition('leave');
  const drawn = React.useRef({ revision, isVisible });
  const isSwitchChange = drawn.current.revision !== revision;
  const isSwitchArrival = isSwitchChange && isVisible && !drawn.current.isVisible;
  const [entering, setEntering] = React.useState<{ revision: number; children: React.ReactNode } | null>(null);
  const isEntering = entering?.revision === revision;
  const variants = React.useMemo(() => ({
    exit: (isSwitchRemoval: boolean) => ({
      ...TAG_HIDDEN,
      transition: isSwitchRemoval ? leave : INSTANT,
    }),
  }), [leave]);

  // Freeze what the entering tag draws. A balance refresh starts immediately and may swap the
  // badge's spinner or figure while Motion is still measuring `auto`; changing that content mid
  // flight retargets the width animation. The request is never delayed: only the new drawing waits
  // for the entrance to settle.
  if (isSwitchArrival && entering?.revision !== revision) {
    setEntering({ revision, children });
  }

  React.useEffect(() => {
    drawn.current = { revision, isVisible };
  }, [revision, isVisible]);

  return (
    <AnimatePresence initial={false} custom={isSwitchChange}>
      {(isVisible || (isEntering && !isSwitchChange)) && (
        <m.span
          key="tag"
          className={className ? `${styles['tag-presence']} ${className}` : styles['tag-presence']}
          initial={isEntering || isSwitchChange ? TAG_HIDDEN : false}
          animate={TAG_SHOWN}
          variants={variants}
          exit="exit"
          transition={enter}
          onAnimationComplete={() => setEntering((current) => (current?.revision === revision ? null : current))}
        >
          {isEntering ? entering.children : children}
        </m.span>
      )}
    </AnimatePresence>
  );
}
