import type { Shortcut } from '../../keyboard/shortcuts';
import type { BrandMark } from '../../types/brandMark';

/**
 * A tooltip that says more than one thing, as data: a heading, label/value rows and quiet notes.
 *
 * Dense lists hang their hints on plain attributes (`data-tip`, `data-request-tooltip`) so a row
 * mounts no React wrapper; one delegated layer reads the hovered element. A structured hint travels
 * the same way, as JSON beside the attribute, and the layer draws it with `TooltipReadout` - the
 * one layout every tooltip with more than one fact uses. The attribute itself keeps a plain reading
 * of the card: it is what decides that the element has a hint at all.
 */
export type TipTone = 'up' | 'down' | 'success' | 'warn' | 'danger' | 'muted';

export interface TipRow {
  label?: string;
  value: string;
  /** Recolours the value: a rise or fall, a degraded or failing reading, or a figure that is only context. */
  tone?: TipTone;
  /** The swatch of the mark this row reads, a CSS colour: a bar segment or a chart series. */
  color?: string;
  /** Who the row is about: a connection's or a maker's mark ahead of its name. */
  mark?: BrandMark;
  /** Reasoning efforts, drawn as their own tags in place of `value`, which stays their plain reading. */
  efforts?: readonly string[];
  /** The shortcut that does what the label names, drawn as key caps in place of `value`. */
  keys?: Shortcut;
  /** The row's part of the whole, beside its value. */
  share?: string;
  /** A compact single-line reading (count, measure, timestamp or status): drawn with tabular numerals, on one line. */
  isFigure?: boolean;
  /** A machine identifier or code token (e.g. a model id): drawn in the mono role. */
  isMono?: boolean;
  /** A share (0-100) drawn as a bar under the row, for a reading too small to draw where it sits. */
  meter?: { value: number; color?: string };
}

export interface TipCard {
  heading?: string;
  rows?: readonly TipRow[];
  /** Quiet sentences under the rows: how a figure was derived, or a caveat. One line each. */
  notes?: readonly (string | false | null | undefined)[];
}

/** The card's text, one fact per line: the attribute value and the reading a test can match. */
export function tipCardText(card: TipCard): string {
  return [
    card.heading,
    ...(card.rows ?? []).map((row) => {
      const value = row.share ? `${row.value} (${row.share})` : row.value;
      return row.label ? `${row.label}: ${value}` : value;
    }),
    ...(card.notes ?? []),
  ].filter((line): line is string => typeof line === 'string' && line !== '').join('\n');
}

function isEmpty(card: TipCard): boolean {
  return !card.heading && !card.rows?.length && !card.notes?.some(Boolean);
}

/**
 * Spreads a card onto an element for the document-level `data-tip` layer:
 * `<span {...tipCard({ heading, rows })}>`. An empty card spreads nothing, so the element has no hint.
 */
export function tipCard(card: TipCard | null | undefined): { 'data-tip'?: string; 'data-tip-card'?: string } {
  if (!card || isEmpty(card)) return {};
  return { 'data-tip': tipCardText(card), 'data-tip-card': JSON.stringify(card) };
}

/** Reads the card a delegated layer found on an element; malformed JSON reads as no card. */
export function readTipCard(raw: string | undefined): TipCard | null {
  if (!raw) return null;
  try {
    const parsed: unknown = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? (parsed as TipCard) : null;
  } catch {
    return null;
  }
}
