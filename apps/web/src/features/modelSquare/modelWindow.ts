/**
 * Which rows of a sectioned list are worth drawing.
 *
 * Every row has one height and every heading another, so a section's place is arithmetic. The list
 * keeps each section at its full height with its own sticky heading, and mounts only the rows near
 * the viewport; the browser does the rest of the scrolling without asking.
 */
export interface ListMetrics {
  row: number;
  heading: number;
  /** The air under a section, before the next one's heading. */
  gap: number;
}

export interface SectionBox {
  /** From the top of the list to the section's heading. */
  top: number;
  count: number;
  height: number;
}

export function layoutSections(counts: readonly number[], { row, heading, gap }: ListMetrics): SectionBox[] {
  let top = 0;
  return counts.map((count, index) => {
    const height = heading + count * row + (index < counts.length - 1 ? gap : 0);
    const box = { top, count, height };
    top += height;
    return box;
  });
}

/** The band of the list that is drawn, in pixels from its top. */
export interface ListBand { from: number; to: number }

/**
 * What is drawn beyond each edge of the viewport, and how far a scroll goes before the band follows.
 * A search draws the whole band anew, so it is no wider than a wheel's few steps need; a longer jump
 * is caught by drawing in the same frame (`coversView`).
 */
const OVERSCAN_PX = 240;
const STRIDE_PX = 160;

export function bandAround(viewTop: number, viewHeight: number): ListBand {
  return {
    from: Math.max(0, Math.floor((viewTop - OVERSCAN_PX) / STRIDE_PX) * STRIDE_PX),
    to: Math.ceil((viewTop + viewHeight + OVERSCAN_PX) / STRIDE_PX) * STRIDE_PX,
  };
}

/** Whether what the reader sees is already drawn, so the next band may take its time. */
export function coversView(band: ListBand, viewTop: number, viewHeight: number, listHeight: number): boolean {
  return band.from <= Math.max(0, viewTop) && band.to >= Math.min(listHeight, viewTop + viewHeight);
}

export function rowsInBand({ top, count }: SectionBox, { from, to }: ListBand, { row, heading }: ListMetrics): { start: number; end: number } {
  const clamp = (index: number) => Math.min(count, Math.max(0, index));
  const start = clamp(Math.floor((from - top - heading) / row));
  return { start, end: Math.max(start, clamp(Math.ceil((to - top - heading) / row))) };
}
