/**
 * The geometry of `StackedColumns`, kept free of React and the DOM so it can be held by logic tests.
 *
 * Heights are fractions of the value axis, not pixels: the stylesheet turns them into lengths, so a
 * column follows its card's height without measuring it, and a transition between two drawings is a
 * transition between two fractions.
 */

/** One stacked segment: where it starts and how tall it is, as fractions of the axis. */
export interface ColumnSegment {
  y: number;
  /** Zero for a series with nothing here, and for a sliver too thin to draw apart from its neighbours. */
  h: number;
  /** The column's top drawn segment: it takes no gap above it, so the column ends where it is drawn. */
  isCap: boolean;
}

export interface ColumnLayout {
  segments: ColumnSegment[];
  /** Where the column's drawing ends, as a fraction of the axis. */
  top: number;
}

/** A segment shorter than this, in pixels, cannot be told apart from the gap around it. */
export const SLIVER_PX = 5;

/**
 * Stacks every column foot first. A series with nothing in a column keeps a zero-height segment where
 * its slot would start, so the same segment is on screen in every drawing and can ease to its next
 * height instead of appearing.
 *
 * A share of the column thinner than `minShare` of the axis is not drawn: beside a model carrying
 * almost all of a bucket, a handful of others would otherwise stack up as hairlines, each with its own
 * gap, and stripe the column's top. It keeps its order in the stack and its row in the readout, and
 * its height is drawn by the segment beneath it (the first drawn one when it sits at the foot): the
 * column still ends at its total on the axis, and no hidden share leaves a hole between drawn ones. A
 * column made only of slivers still draws its largest, so a bucket with traffic never reads as empty.
 */
export function layoutColumns(values: ReadonlyArray<ReadonlyArray<number | null>>, axisMax: number, minShare = 0): ColumnLayout[] {
  const max = axisMax > 0 ? axisMax : 1;
  return values.map((column) => {
    const amounts = column.map((value) => Math.max(0, value ?? 0));
    const isDrawn = amounts.map((amount) => amount > 0 && amount / max >= minShare);
    if (!isDrawn.includes(true)) {
      const largest = amounts.reduce((best, amount, index) => (amount > (amounts[best] ?? 0) ? index : best), 0);
      if ((amounts[largest] ?? 0) > 0) isDrawn[largest] = true;
    }
    const cap = isDrawn.lastIndexOf(true);
    const drawnAmounts = amounts.map(() => 0);
    let holder = isDrawn.indexOf(true);
    amounts.forEach((amount, index) => {
      if (isDrawn[index]) holder = index;
      if (holder >= 0) drawnAmounts[holder]! += amount;
    });
    let base = 0;
    const segments = drawnAmounts.map((amount, index) => {
      const segment = { y: base / max, h: amount / max, isCap: index === cap };
      base += amount;
      return segment;
    });
    return { segments, top: base / max };
  });
}

/** The same columns with nothing in them: where a drawing grows from the first time it is seen. */
export function flatLayouts(layouts: readonly ColumnLayout[]): ColumnLayout[] {
  return layouts.map((layout) => ({ segments: layout.segments.map((segment) => ({ ...segment, y: 0, h: 0 })), top: 0 }));
}

/**
 * A value axis that ends on a round step: `count` steps at most, each 1, 2, 2.5 or 5 times a power of
 * ten, so the gridlines read as figures someone would write down.
 */
export function niceAxis(max: number, count = 4): { max: number; ticks: number[] } {
  if (!(max > 0) || !Number.isFinite(max)) return { max: 1, ticks: [0] };
  const raw = max / Math.max(1, count);
  const magnitude = 10 ** Math.floor(Math.log10(raw));
  const step = ([1, 2, 2.5, 5, 10].find((factor) => raw <= factor * magnitude) ?? 10) * magnitude;
  const top = Math.ceil(max / step - 1e-9) * step;
  const ticks: number[] = [];
  for (let index = 0; index * step <= top + step / 2; index += 1) ticks.push(Number((index * step).toPrecision(12)));
  return { max: top, ticks };
}

/**
 * At most `count` column indexes for the time axis, one every so many columns from the first, so the
 * labels fall on a regular rhythm. The last column is labelled too, taking the place of the label
 * before it when the two would sit closer than half a step.
 */
export function evenTickIndices(columns: number, count: number): number[] {
  if (columns <= 0) return [];
  if (columns === 1) return [0];
  const step = Math.ceil((columns - 1) / Math.max(1, count - 1));
  const ticks: number[] = [];
  for (let index = 0; index < columns; index += step) ticks.push(index);
  const last = columns - 1;
  if (ticks.at(-1) !== last) {
    if (ticks.length > 1 && last - ticks.at(-1)! <= step / 2) ticks.pop();
    ticks.push(last);
  }
  return ticks;
}

/** The least room a time label is given, in pixels: a `MM-DD` or `HH:mm` label and air either side. */
export const TICK_SPACING_PX = 64;

/**
 * Thins a chart's chosen time labels to what a plot `width` pixels wide can hold apart, keeping every
 * so many from the first. An unmeasured plot keeps them all.
 */
export function fitTicks(indices: readonly number[], width: number): readonly number[] {
  if (width <= 0) return indices;
  const budget = Math.max(2, Math.floor(width / TICK_SPACING_PX));
  if (indices.length <= budget) return indices;
  const step = Math.ceil(indices.length / budget);
  return indices.filter((_, position) => position % step === 0);
}

/** The widest a column is drawn, so a handful of buckets never fills the card with slabs. */
export const MAX_COLUMN_WIDTH = 28;
/** The widest gap between two columns; it gives way first on a dense axis, before the columns thin. */
export const MAX_COLUMN_GAP = 6;
/** The share of a bucket's band the gap may take on a dense axis. */
const GAP_SHARE = 0.4;

/** A column's place within the plot, in pixels: the stylesheet's own formula, for the readout. */
export function columnBox(index: number, columns: number, width: number): { left: number; width: number } {
  const band = columns > 0 ? width / columns : 0;
  const bar = Math.min(MAX_COLUMN_WIDTH, band - Math.min(MAX_COLUMN_GAP, band * GAP_SHARE));
  return { left: band * index + (band - bar) / 2, width: bar };
}

/** The column under a point `x` pixels into a plot `width` wide. */
export function columnAt(x: number, width: number, columns: number): number | null {
  if (columns <= 0 || width <= 0) return null;
  return Math.min(columns - 1, Math.max(0, Math.floor((x / width) * columns)));
}

/**
 * Where the readout stands: beside the column, on its right while it fits there, else on its left,
 * and inside the plot whichever side it takes.
 */
export function readoutLeft(index: number, columns: number, width: number, readoutWidth: number, offset = 8): number {
  const box = columnBox(index, columns, width);
  const right = box.left + box.width + offset;
  const left = box.left - offset - readoutWidth;
  const x = right + readoutWidth <= width || left < 0 ? right : left;
  return Math.max(0, Math.min(x, width - readoutWidth));
}

/**
 * Below this plot width the readout (at most 300px) cannot stand beside a column without covering
 * most of the plot, so it docks above or below the plot instead.
 */
export const DOCKED_PLOT_PX = 600;

/** Where a docked readout stands: centred over its column, inside the plot's width. */
export function dockedReadoutLeft(index: number, columns: number, width: number, readoutWidth: number): number {
  const box = columnBox(index, columns, width);
  const x = box.left + box.width / 2 - readoutWidth / 2;
  return Math.max(0, Math.min(x, width - readoutWidth));
}

/**
 * The segment a point `share` of the axis up a column falls on, by rank: the drawn segment holding it,
 * or the nearest one when it falls in a gap. Above the column's drawing the column is read whole.
 */
export function segmentAt(layout: ColumnLayout | undefined, share: number): number | null {
  if (!layout || share > layout.top) return null;
  let best: number | null = null;
  let bestDistance = Infinity;
  layout.segments.forEach((segment, rank) => {
    if (segment.h <= 0) return;
    const distance = share < segment.y ? segment.y - share : Math.max(0, share - (segment.y + segment.h));
    if (distance < bestDistance) {
      best = rank;
      bestDistance = distance;
    }
  });
  return best;
}

/**
 * The segment ArrowUp or ArrowDown moves to within a column, among the drawn ones: up from the whole
 * column starts at the foot, down from it at the top.
 */
export function stepSegment(layout: ColumnLayout | undefined, current: number | null, key: string): number | null {
  const drawn = (layout?.segments ?? []).flatMap((segment, rank) => (segment.h > 0 ? [rank] : []));
  if (drawn.length === 0) return null;
  const position = current === null ? -1 : drawn.indexOf(current);
  if (position < 0) return key === 'ArrowUp' ? drawn[0]! : drawn.at(-1)!;
  return drawn[Math.min(drawn.length - 1, Math.max(0, position + (key === 'ArrowUp' ? 1 : -1)))]!;
}

/** The column a reading key moves to; `null` when the key is not one the chart reads. */
export function stepColumn(current: number | null, key: string, columns: number): number | null {
  if (columns <= 0) return null;
  if (key === 'Home') return 0;
  if (key === 'End') return columns - 1;
  if (key !== 'ArrowLeft' && key !== 'ArrowRight') return null;
  if (current === null) return key === 'ArrowLeft' ? columns - 1 : 0;
  return Math.min(columns - 1, Math.max(0, current + (key === 'ArrowLeft' ? -1 : 1)));
}
