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
 * needs; elements pass through as flex items, and a fragment is unwrapped one level so its own
 * text is wrapped too - a caller that spreads a mark and a count through `<>` gets both handled.
 * The default wrap carries the descender room (`is-clipped`): a slot clips to an ellipsis, and
 * the trimmed `glyph-label` box ends at the baseline, so without it the tail of a `g` - and the
 * parts of a CJK glyph outside the cap-to-baseline band - are cut off. Only a caller whose text
 * never clips passes plain `glyph-label`.
 */
export function lineSlotChildren(children: React.ReactNode, wrapClassName = 'glyph-label is-clipped'): React.ReactNode {
  return React.Children.map(children, (child) => {
    if (typeof child === 'string') {
      // Leave whitespace-only text nodes unwrapped: flex containers ignore them, whereas a wrapper
      // span turns incidental JSX spacing into a phantom flex item with an extra gap.
      if (child.trim() === '') return child;
      return <span className={wrapClassName}>{child}</span>;
    }
    if (typeof child === 'number') {
      return <span className={wrapClassName}>{child}</span>;
    }
    if (React.isValidElement<{ children?: React.ReactNode }>(child) && child.type === React.Fragment) {
      const normalized = lineSlotChildren(child.props.children, wrapClassName);
      return child.key !== null ? <React.Fragment key={child.key}>{normalized}</React.Fragment> : <React.Fragment>{normalized}</React.Fragment>;
    }
    return child;
  });
}

export function LineSlot({ className, children, ...props }: React.HTMLAttributes<HTMLSpanElement>) {
  return (
    <span className={cn(LINE_SLOT_CLASS, className)} {...props}>
      {/* The slot clips to an ellipsis, so the trimmed label keeps its descender room. */}
      {lineSlotChildren(children, 'glyph-label is-clipped')}
    </span>
  );
}
