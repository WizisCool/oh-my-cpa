import * as React from 'react';
import { cn } from '@/shared/lib/utils';

/**
 * A one-line slot for a label that may be bare text or a rich node, such as a mark beside a name.
 *
 * A block slot sets its content on a text line: an inline-flex node sits on the baseline and the
 * line box grows by the font's descent below it, so the node lands above the slot's centre, and
 * further still when a CJK fallback brings a deeper descent. As a flex row the slot centres every
 * node on its own box, and wrapped text is a `glyph-label` so it is centred by the band the eye
 * reads as the word's middle rather than by its font's ascent and descent. Bare text is wrapped so
 * it keeps its ellipsis, and only the last part gives way when space runs out, so a mark never
 * shrinks beside a long name.
 */
export const LINE_SLOT_CLASS =
  'flex min-w-0 items-center gap-1.5 overflow-hidden whitespace-nowrap [&>*]:min-w-0 [&>*]:shrink-0 [&>*]:truncate [&>*:last-child]:shrink';

/**
 * Wraps bare text among a slot's children so it can truncate, in the class the caller's layout
 * needs; contiguous strings and numbers coalesce into a single span so flex containers with `gap`
 * never split a mixed label like `{t('all')} ({count})` or `['v', 2, '.0']` into separate flex
 * items. Elements pass through as flex items, and a fragment is unwrapped one level so its own
 * text is wrapped too - a caller that spreads a mark and a count through `<>` gets both handled.
 * The default wrap carries the descender room (`is-clipped`): a slot clips to an ellipsis, and
 * the trimmed `glyph-label` box ends at the baseline, so without it the tail of a `g` - and the
 * parts of a CJK glyph outside the cap-to-baseline band - are cut off. Only a caller whose text
 * never clips passes plain `glyph-label`.
 */
export function lineSlotChildren(children: React.ReactNode, wrapClassName = 'glyph-label is-clipped'): React.ReactNode {
  const items = React.Children.toArray(children);
  if (items.length === 0) return children;

  const out: React.ReactNode[] = [];
  let textRun: Array<string | number> = [];

  const flushTextRun = () => {
    if (textRun.length === 0) return;
    // Leave leading, trailing, or standalone whitespace-only nodes unwrapped: flex containers
    // ignore them, whereas wrapping incidental JSX spacing beside an element creates a phantom
    // flex item with an extra gap or leaks leading spaces into the label's textContent.
    let start = 0;
    let end = textRun.length;
    while (start < end && typeof textRun[start] === 'string' && (textRun[start] as string).trim() === '') {
      out.push(textRun[start]);
      start += 1;
    }
    const trailing: string[] = [];
    while (end > start && typeof textRun[end - 1] === 'string' && (textRun[end - 1] as string).trim() === '') {
      trailing.push(textRun[end - 1] as string);
      end -= 1;
    }
    if (start < end) {
      const content = end - start === 1 ? textRun[start] : textRun.slice(start, end).join('');
      out.push(<span key={`text-${out.length}`} className={wrapClassName}>{content}</span>);
    }
    for (let i = trailing.length - 1; i >= 0; i -= 1) {
      out.push(trailing[i]);
    }
    textRun = [];
  };

  for (const child of items) {
    if (typeof child === 'string' || typeof child === 'number') {
      textRun.push(child);
      continue;
    }
    flushTextRun();
    if (React.isValidElement<{ children?: React.ReactNode }>(child) && child.type === React.Fragment) {
      const normalized = lineSlotChildren(child.props.children, wrapClassName);
      out.push(
        child.key !== null
          ? <React.Fragment key={child.key}>{normalized}</React.Fragment>
          : <React.Fragment key={`frag-${out.length}`}>{normalized}</React.Fragment>,
      );
      continue;
    }
    out.push(child);
  }
  flushTextRun();

  return out.length === 1 ? out[0] : out;
}

export function LineSlot({ className, children, ...props }: React.HTMLAttributes<HTMLSpanElement>) {
  return (
    <span className={cn(LINE_SLOT_CLASS, className)} {...props}>
      {/* The slot clips to an ellipsis, so the trimmed label keeps its descender room. */}
      {lineSlotChildren(children, 'glyph-label is-clipped')}
    </span>
  );
}
