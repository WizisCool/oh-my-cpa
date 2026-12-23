import React from 'react';
import { cn } from '@/shared/lib/utils';
import { ModelMarkdown } from './ModelMarkdown';
import { hasDocumentReferences, mendTail, splitMarkdownBlocks } from './markdownBlocks';
import styles from './Workspace.module.css';

export interface StreamingMarkdownProps {
  content: string;
  /** True while more of this text is still arriving. */
  isStreaming?: boolean;
  externalImageLabel: string;
  className?: string;
}

/**
 * Model output that may still be arriving, drawn as one document out of many parses.
 *
 * Finished blocks (`splitMarkdownBlocks`) each render through a memoised `ModelMarkdown` keyed by
 * position: blocks only ever append, so a key never changes meaning and a finished block is parsed
 * once. Only the tail is parsed per commit, mended for display (`mendTail`) and deferred, so a slow
 * parse of a long tail yields to typing. An answer that uses reference links or footnotes is drawn
 * as one parse once it settles, because only the whole document can resolve them.
 */
export const StreamingMarkdown = React.memo(function StreamingMarkdown({ content, isStreaming = false, externalImageLabel, className }: StreamingMarkdownProps) {
  const isWhole = !isStreaming && hasDocumentReferences(content);
  const blocks = React.useMemo(() => (isWhole ? undefined : splitMarkdownBlocks(content)), [content, isWhole]);
  const tail = blocks?.tail ?? '';
  const deferredTail = React.useDeferredValue(tail);
  // A deferred tail from before a block was finished would repeat that block's text for a frame;
  // the tail only grows between splits, so anything that is not its prefix is stale.
  const visibleTail = isStreaming && tail.startsWith(deferredTail) ? deferredTail : tail;
  const shownTail = isStreaming ? mendTail(visibleTail) : visibleTail;
  return (
    <div className={cn(styles['markdown'], className)} data-streaming={isStreaming ? '' : undefined}>
      {blocks ? (
        <>
          {blocks.stable.map((block, index) => (
            <ModelMarkdown key={index} content={block} externalImageLabel={externalImageLabel} isBare />
          ))}
          {shownTail && <ModelMarkdown key="tail" content={shownTail} isStreaming={isStreaming} externalImageLabel={externalImageLabel} isBare />}
        </>
      ) : (
        <ModelMarkdown content={content} externalImageLabel={externalImageLabel} isBare />
      )}
    </div>
  );
});
