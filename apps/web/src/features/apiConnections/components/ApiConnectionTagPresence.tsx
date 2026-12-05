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
  /** Lets a badge draw without its refresh indicator during the entrance. */
  children: React.ReactNode | ((isEntering: boolean) => React.ReactNode);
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
  const [entrance, setEntrance] = React.useState<{ revision: number; content: React.ReactNode } | null>(null);
  const activeEntrance = enter !== INSTANT && entrance?.revision === revision ? entrance : null;
  const renderContent = (isEntering: boolean) => typeof children === 'function' ? children(isEntering) : children;
  const variants = React.useMemo(() => ({
    hidden: TAG_HIDDEN,
    shown: { ...TAG_SHOWN, transition: enter },
    exit: (isSwitchRemoval: boolean) => ({
      ...TAG_HIDDEN,
      transition: isSwitchRemoval ? leave : INSTANT,
    }),
  }), [enter, leave]);

  // A refresh can already be busy in the first visible frame. Snapshot the figure with a static
  // glyph, then hand off to the latest reading and refresh indicator when the entrance finishes.
  if (isSwitchChange && isVisible && !drawn.current.isVisible && enter !== INSTANT && !activeEntrance) {
    setEntrance({ revision, content: renderContent(true) });
  } else if (entrance && !activeEntrance) {
    setEntrance(null);
  }

  React.useLayoutEffect(() => {
    drawn.current = { revision, isVisible };
  }, [revision, isVisible]);

  return (
    <AnimatePresence initial={false} custom={isSwitchChange}>
      {(isVisible || activeEntrance) && (
        <m.span
          key="tag"
          className={className ? `${styles['tag-presence']} ${className}` : styles['tag-presence']}
          initial={activeEntrance ? 'hidden' : false}
          animate="shown"
          variants={variants}
          exit="exit"
          onAnimationComplete={(definition) => {
            if (definition === 'shown' && activeEntrance) {
              setEntrance((current) => current === activeEntrance ? null : current);
            }
          }}
        >
          {activeEntrance ? activeEntrance.content : renderContent(false)}
        </m.span>
      )}
    </AnimatePresence>
  );
}
