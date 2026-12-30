import React from 'react';
import { cn } from '@/shared/lib/utils';
import { useI18n } from '../../i18n';
import { BulbOutlined, RightOutlined } from '../icons';
import { Fold } from '../common/Fold';
import { StreamingMarkdown } from './StreamingMarkdown';
import { formatDuration } from './conversationLabels';
import styles from './Workspace.module.css';

export interface ReasoningBlockProps {
  text?: string;
  /** Reasoning is still arriving. */
  isThinking: boolean;
  /** False when the caller already names the live phase in a separate status row. */
  shouldShowThinkingLabel?: boolean;
  /**
   * `block` sits in an answer above its text; `row` is one step on a run ledger's rail, a full-width
   * row whose caret closes the line.
   */
  variant?: 'block' | 'row';
  /** How long the model reasoned, once it has finished; the settled label names it. */
  durationMS?: number;
}

/**
 * A model's reasoning, as a disclosure.
 *
 * It opens while reasoning streams, because reading it live is the reason to show it at all, and
 * it starts closed for an answer that has already finished. The initial state is read once, at
 * mount; a live block folds when reasoning finishes, and a settled block stays under the reader's
 * control. The text has no frame: it is the model's own writing, set on the page in a quieter ink.
 *
 * Folding is a transition, never a cut: the body keeps the height it had while live and folds from
 * it (`Fold`), so the answer below rises with the fold rather than jumping by the reasoning's
 * height while the reader may be mid-line.
 */
export const ReasoningBlock = React.memo(function ReasoningBlock({ text, isThinking, shouldShowThinkingLabel = true, variant = 'block', durationMS }: ReasoningBlockProps) {
  const { t } = useI18n();
  const [isOpen, setIsOpen] = React.useState(isThinking);
  // The live window is shorter than a settled one; a block folding at the end of reasoning keeps
  // the live height until it has folded, so it never grows on its way closed.
  const [isHoldingLiveHeight, setIsHoldingLiveHeight] = React.useState(false);
  const contentID = React.useId();
  const [body, setBody] = React.useState<HTMLDivElement | null>(null);
  const contentRef = React.useRef<HTMLDivElement | null>(null);
  const isFollowingRef = React.useRef(true);
  const [scrollState, setScrollState] = React.useState({ isFollowing: true, hasHiddenHistory: false });
  const hasText = !!text;
  const wasThinkingRef = React.useRef(isThinking);

  // Live reasoning is a rolling read: it stays pinned to its newest output until the reader scrolls
  // up, and a stream that finishes folds the block back so the answer reads first.
  React.useEffect(() => {
    if (wasThinkingRef.current && !isThinking) {
      setIsHoldingLiveHeight(true);
      setIsOpen(false);
    }
    wasThinkingRef.current = isThinking;
  }, [isThinking]);
  React.useLayoutEffect(() => {
    const content = contentRef.current;
    if (!isOpen || !isThinking || !body || !content) return;
    let lastScrollTop = body.scrollTop;
    const followContent = () => {
      const maxScrollTop = Math.max(0, body.scrollHeight - body.clientHeight);
      // A resize can arrive before the pending scroll event. Read movement before correcting
      // either callback, but allow the browser to clamp the old offset when content shrinks.
      const previousTop = Math.min(lastScrollTop, maxScrollTop);
      const isAtLatest = maxScrollTop - body.scrollTop <= 8;
      if (body.scrollTop < previousTop && !isAtLatest) isFollowingRef.current = false;
      else if (body.scrollTop > previousTop && isAtLatest) isFollowingRef.current = true;
      if (isFollowingRef.current) body.scrollTop = maxScrollTop;
      lastScrollTop = body.scrollTop;
      const next = { isFollowing: isFollowingRef.current, hasHiddenHistory: body.scrollTop > 1 };
      setScrollState(current => current.isFollowing === next.isFollowing && current.hasHiddenHistory === next.hasHiddenHistory ? current : next);
    };
    // Markdown commits its streaming cache and animated text after this component's effects.
    // Observe the unbounded content as well as the viewport; a capped body stops resizing.
    const observer = new ResizeObserver(followContent);
    observer.observe(content, { box: 'border-box' });
    observer.observe(body, { box: 'border-box' });
    body.addEventListener('scroll', followContent, { passive: true });
    followContent();
    return () => {
      observer.disconnect();
      body.removeEventListener('scroll', followContent);
    };
  }, [body, hasText, isOpen, isThinking]);

  const isLiveLabel = isThinking && shouldShowThinkingLabel;
  const label = isLiveLabel
    ? t('conversation.thinking')
    : durationMS !== undefined && !isThinking
      ? t('conversation.thought_for', { duration: formatDuration(durationMS) })
      : t('conversation.thought_process');
  return (
    <div className={cn(styles['reasoning'], isThinking && styles['is-thinking'])} data-variant={variant}>
      <button
        type="button"
        className={styles['reasoning-toggle']}
        data-reasoning-toggle
        aria-expanded={isOpen && hasText}
        // Reasoning may be under way, or over, without any of its text having been sent.
        disabled={!hasText}
        aria-controls={contentID}
        onClick={() => {
          if (!isOpen && isThinking) isFollowingRef.current = true;
          setIsHoldingLiveHeight(false);
          setIsOpen(value => !value);
        }}
      >
        <span className={styles['reasoning-mark']} data-step-mark aria-hidden="true"><BulbOutlined /></span>
        <span className={cn(styles['reasoning-label'], isLiveLabel && styles['live-text'], 'glyph-label is-clipped')}>{label}</span>
        {hasText && <RightOutlined className={`rtl-mirror ${styles['reasoning-caret']}`} aria-hidden="true" />}
      </button>
      <Fold isOpen={isOpen && hasText} id={contentID}>
        <div
          ref={setBody}
          className={styles['reasoning-body']}
          data-reasoning-body
          data-live-height={isThinking || isHoldingLiveHeight || undefined}
          data-following={scrollState.isFollowing || undefined}
          data-hidden-history={scrollState.hasHiddenHistory || undefined}
        >
          <div ref={contentRef} className={styles['reasoning-content']}>
            <StreamingMarkdown content={text ?? ''} isStreaming={isThinking} externalImageLabel={t('conversation.external_image')} className={styles['reasoning-text']} />
          </div>
        </div>
      </Fold>
    </div>
  );
});
