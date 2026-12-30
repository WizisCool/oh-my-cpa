import React from 'react';
import { AuiIf, ThreadPrimitive, useAuiState, useThreadViewport } from '@assistant-ui/react';
import type { MessageState } from '@assistant-ui/react';
import { cn } from '@/shared/lib/utils';
import { ArrowDownOutlined } from '../icons';
import { usePrefersReducedMotion } from '../../hooks/usePrefersReducedMotion';
import styles from './Workspace.module.css';

export interface AssistantThreadProps {
  /** Shown instead of the transcript while the thread has no messages. */
  empty?: React.ReactNode;
  /** Rendered inside the thread root, where a selection toolbar can scope itself. */
  toolbar?: React.ReactNode;
  latestLabel: string;
  /** Takes only the height its content needs, for a page that centres an empty thread with its composer. */
  isCompact?: boolean;
  testId?: string;
  /**
   * How far above its resting place "back to latest" sits, in pixels: a composer that grows a
   * tray (the queue) lifts it, so it never covers the controls of what it leads back to.
   */
  latestOffset?: number;
  /** Draws one message; the page decides how a user and an assistant message look. */
  children: (value: { message: MessageState }) => React.ReactNode;
}

/**
 * The transcript both workspaces share, on assistant-ui's own thread primitives.
 *
 * The viewport follows the newest message while the reader is at the bottom and holds their place
 * once they scroll away, and "back to latest" exists only while they are away - all of it the
 * primitive's own behaviour, so neither page keeps scroll state of its own. The messages stand on
 * the workspace's lane inside a full-width scroll box, which keeps the scrollbar at the pane's edge.
 */
export const AssistantThread = React.memo(function AssistantThread({ empty, latestLabel, isCompact = false, testId, toolbar, latestOffset = 0, children }: AssistantThreadProps) {
  const isReducedMotion = usePrefersReducedMotion();
  // A message the operator sent returns the conversation to its newest end, even when they sent it
  // from a follow-up chip while reading further up: the answer to what they just said follows
  // below, and the primitive alone would keep following the reader's place instead.
  const viewport = useThreadViewport();
  // Read through a ref: an effect that depended on the viewport's identity would cancel its own
  // pending frame when the store re-renders, and by then the send it was scrolling for is spent.
  const viewportRef = React.useRef(viewport);
  viewportRef.current = viewport;
  const sentMessages = useAuiState(state => state.thread.messages.filter(message => message.role === 'user').length);
  const previousSent = React.useRef(sentMessages);
  React.useEffect(() => {
    const isNew = sentMessages > previousSent.current;
    previousSent.current = sentMessages;
    if (!isNew) return;
    const frame = requestAnimationFrame(() => viewportRef.current.scrollToBottom({ behavior: isReducedMotion ? 'instant' : 'smooth' }));
    return () => cancelAnimationFrame(frame);
  }, [sentMessages, isReducedMotion]);
  return (
    <ThreadPrimitive.Root
      className={cn(styles['conversation'], isCompact && styles['is-compact'])}
      style={latestOffset ? { '--latest-offset': `${latestOffset}px` } as React.CSSProperties : undefined}
    >
      <ThreadPrimitive.Viewport className={styles['transcript']} data-testid={testId} autoScroll>
        {empty && <AuiIf condition={state => state.thread.isEmpty}>{empty}</AuiIf>}
        <div className={cn(styles['lane'], styles['transcript-column'])}>
          <ThreadPrimitive.Messages>{children}</ThreadPrimitive.Messages>
        </div>
      </ThreadPrimitive.Viewport>
      <ThreadPrimitive.ScrollToBottom className={styles['latest']} behavior={isReducedMotion ? 'instant' : 'smooth'}>
        <ArrowDownOutlined aria-hidden="true" />
        <span className="glyph-label">{latestLabel}</span>
      </ThreadPrimitive.ScrollToBottom>
      {toolbar}
    </ThreadPrimitive.Root>
  );
});
