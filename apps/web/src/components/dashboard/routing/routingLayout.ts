/**
 * Where the live routing map puts its cards: a pure function of the map's width, what each column
 * holds and how they link. Lanes are drawn from the same numbers, so a card gliding to a new place and
 * the lanes that end on it move in the same frame, and steady drawing reads nothing back from the page.
 *
 * The models are the map's fixed centre: a compact stack in the middle of the plane, the way the
 * gateway once stood. Each outer card then stands by the models it links to - the clients gathered in
 * toward them, the credentials fanned out from them - so requests read as converging on the models
 * and spreading out to the providers. Because each side follows its own links, the two sides take
 * different shapes rather than mirroring each other. Every card keeps a full gap from its neighbours,
 * and a card linked to a model at its own height is moved off it, so no lane runs as a straight rail.
 * The plane's height is fixed for any traffic, so the board under the map never moves.
 */

export type RoutingColumn = 'client' | 'model' | 'target';

/** Four cards a column; the plane is sized for the tallest arrangement of four. */
export const MAX_ROUTING_ROWS = 4;
/** Below this width the map is a phone's: each card is its mark alone, and the lanes keep their run. */
export const COMPACT_MAP_WIDTH = 480;

const MAX_CARD_WIDTH = 248;
/** The breath above and below the cards, which also holds the outer cards' drift. */
const PAD_Y = 16;
/** The clients gather toward the models' centre; the credentials spread away from it. */
const CLIENT_FAN = 0.85;
const TARGET_FAN = 1.5;
/** How far an outer card leans off the model it links to, in rows, before spacing is resolved. */
const CLIENT_LEAN = 0.35;
const TARGET_LEAN = 0.45;
/** A lane whose ends sit closer than this share of a row reads as a straight rail. */
const MIN_BEND_ROWS = 0.3;
/**
 * The outer columns' span, in rows beyond one card. A column of four needs three; the row beyond it
 * is what lets a full outer column stand half a row off a full stack of models, so no lane is a rail.
 */
const OUTER_SPAN_ROWS = 4;
/**
 * The breath between the outer columns and the panel's edges, beyond the panel's own padding: the
 * map's cards should sit inside the card, never against its edge. A phone keeps less of it.
 */
export function planeInsetFor(width: number): number {
  return width < COMPACT_MAP_WIDTH ? 8 : width < 760 ? 16 : 28;
}

export interface RoutingMetrics {
  isCompact: boolean;
  cardWidth: number;
  cardHeight: number;
  /** The mark tile inside a card, inset 4px so its corner is concentric with the card's. */
  tile: number;
  /** One row of the lattice: a card and the gap under it. */
  pitch: number;
  planeHeight: number;
  /** Each column's left edge. */
  columnX: Record<RoutingColumn, number>;
}

export function routingMetrics(width: number): RoutingMetrics {
  const isCompact = width < COMPACT_MAP_WIDTH;
  const cardHeight = isCompact ? 40 : 48;
  const tile = cardHeight - 8;
  const pitch = cardHeight + (isCompact ? 10 : 12);
  const inset = planeInsetFor(width);
  const usable = Math.max(0, width - 2 * inset);
  // The lanes need a run between columns to bend in; the cards give way to it before it shrinks.
  const minRun = width < 760 ? 52 : 88;
  const cardWidth = isCompact ? cardHeight : Math.max(0, Math.min(MAX_CARD_WIDTH, (usable - 2 * minRun) / 3));
  const step = (usable - cardWidth) / 2;
  const planeHeight = Math.round(OUTER_SPAN_ROWS * pitch + cardHeight + 2 * PAD_Y);
  return {
    isCompact,
    cardWidth,
    cardHeight,
    tile,
    pitch,
    planeHeight,
    columnX: { client: inset, model: inset + Math.max(0, step), target: inset + Math.max(0, 2 * step) },
  };
}

export interface RoutingLayoutInput {
  width: number;
  /** Node ids per column, top to bottom; a leaving card holds its place while it fades. */
  columns: Record<RoutingColumn, readonly string[]>;
  links: ReadonlyArray<readonly [string, string]>;
}

/** Each card's top-left corner inside the plane. */
export type RoutingLayout = Map<string, { x: number; y: number }>;

/**
 * Places centres as close to `desired` as they can stand, in the given order, at least `gap` apart
 * and inside [`low`, `high`]: the least-squares answer. In gap-adjusted space (value - index * gap)
 * "at least `gap` apart" becomes "non-decreasing" and every centre shares one range, so pooling
 * adjacent violators and then clamping each pooled mean into that range is exact. A column that
 * cannot fit at `gap` is spread evenly across the bounds.
 */
export function spreadColumn(desired: readonly number[], gap: number, low: number, high: number): number[] {
  const count = desired.length;
  if (count === 0) return [];
  if (count > 1 && (count - 1) * gap > high - low) {
    return desired.map((_, index) => low + (index * (high - low)) / (count - 1));
  }
  const top = high - (count - 1) * gap;
  const blocks: Array<{ sum: number; size: number }> = [];
  desired.forEach((value, index) => {
    blocks.push({ sum: value - index * gap, size: 1 });
    while (blocks.length > 1) {
      const last = blocks[blocks.length - 1];
      const previous = blocks[blocks.length - 2];
      if (previous.sum / previous.size <= last.sum / last.size) break;
      previous.sum += last.sum;
      previous.size += last.size;
      blocks.pop();
    }
  });
  const placed: number[] = [];
  for (const block of blocks) {
    const mean = Math.min(top, Math.max(low, block.sum / block.size));
    for (let index = 0; index < block.size; index++) placed.push(mean + placed.length * gap);
  }
  return placed;
}

export function computeRoutingLayout({ width, columns, links }: RoutingLayoutInput): RoutingLayout {
  const metrics = routingMetrics(width);
  const { cardHeight, pitch, planeHeight, columnX } = metrics;
  const centre = planeHeight / 2;
  const low = PAD_Y + cardHeight / 2;
  const high = planeHeight - PAD_Y - cardHeight / 2;

  // The fixed centre: the models' compact stack.
  const y = new Map<string, number>();
  columns.model.forEach((id, index) => y.set(id, centre + (index - (columns.model.length - 1) / 2) * pitch));

  const linked = new Map<string, number[]>();
  for (const [from, to] of links) {
    const model = y.has(from) ? from : y.has(to) ? to : undefined;
    const other = model === from ? to : from;
    if (model === undefined || other === model) continue;
    (linked.get(other) ?? linked.set(other, []).get(other)!).push(y.get(model)!);
  }

  const minBend = MIN_BEND_ROWS * pitch;
  const place = (ids: readonly string[], fan: number, lean: number, quietSide: 1 | -1) => {
    // Cards that follow the same models straddle them as a group: an even group sits evenly either
    // side of its anchor, so every lane in it bends; an odd group leans off it by `lean`.
    const anchors = ids.map((id, index) => {
      const ys = linked.get(id);
      return ys && ys.length > 0 ? ys.reduce((sum, value) => sum + value, 0) / ys.length : centre + (index - (ids.length - 1) / 2) * pitch;
    });
    const desired = ids.map((_, index) => {
      const anchor = anchors[index];
      const group = anchors.map((other, otherIndex) => [other, otherIndex] as const).filter(([other]) => Math.abs(other - anchor) < 0.5);
      const rank = group.findIndex(([, otherIndex]) => otherIndex === index);
      const offset = anchor - centre;
      const side = Math.abs(offset) > 0.5 ? Math.sign(offset) : quietSide;
      const straddle = (rank - (group.length - 1) / 2) * pitch;
      const leanBy = group.length % 2 === 1 ? side * lean * pitch : 0;
      return centre + offset * fan + straddle + leanBy;
    });
    // A card level with a model it links to would draw a rail. Ask for it a bend's distance off that
    // model - on the side it already leans to - and solve the column again, so its neighbours make
    // room rather than the card being forced through them.
    const closest = (index: number, value: number) =>
      (linked.get(ids[index]) ?? []).reduce((best, model) => (Math.abs(model - value) < Math.abs(best - value) ? model : best), Infinity);
    let placed = spreadColumn(desired, pitch, low, high);
    for (let pass = 0; pass < 6; pass++) {
      let isStraight = false;
      placed.forEach((value, index) => {
        const nearest = closest(index, value);
        if (!Number.isFinite(nearest) || Math.abs(nearest - value) >= minBend - 0.5) return;
        isStraight = true;
        // Off the rail toward whichever side has room for it: the side it leans to, if it can.
        const roomAbove = (index === 0 ? value - low : value - placed[index - 1] - pitch);
        const roomBelow = (index === placed.length - 1 ? high - value : placed[index + 1] - value - pitch);
        const leaning = Math.abs(value - nearest) > 0.5 ? Math.sign(value - nearest) : Math.sign(desired[index] - nearest) || quietSide;
        const roomOf = (direction: number) => (direction < 0 ? roomAbove : roomBelow);
        const side = roomOf(leaning) >= minBend || roomOf(leaning) >= roomOf(-leaning) ? leaning : -leaning;
        desired[index] = nearest + side * minBend * 1.3;
      });
      if (!isStraight) break;
      placed = spreadColumn(desired, pitch, low, high);
    }
    // A packed column cannot make room card by card: shift it whole, within the plane, to wherever
    // its straightest lane bends the most.
    const leastBend = (values: number[]) =>
      values.reduce((least, value, index) => Math.min(least, Math.abs(closest(index, value) - value)), Infinity);
    if (leastBend(placed) < minBend - 0.5) {
      let best = placed;
      for (let step = 1; step <= 12; step++) {
        for (const direction of [quietSide, -quietSide]) {
          const shift = (direction * step * pitch) / 12;
          if (placed[0] + shift < low - 0.5 || placed[placed.length - 1] + shift > high + 0.5) continue;
          const shifted = placed.map((value) => value + shift);
          if (leastBend(shifted) > leastBend(best) + 0.5) best = shifted;
        }
      }
      placed = best;
    }
    ids.forEach((id, index) => y.set(id, placed[index]));
  };
  // With nothing to lean toward, the clients rise and the credentials fall, so a single chain reads
  // as one diagonal sweep across the map rather than a mirrored pair of bends.
  place(columns.client, CLIENT_FAN, CLIENT_LEAN, -1);
  place(columns.target, TARGET_FAN, TARGET_LEAN, 1);

  const layout: RoutingLayout = new Map();
  for (const column of ['client', 'model', 'target'] as const) {
    for (const id of columns[column]) {
      // Whole pixels at rest, so a card's text is never resampled between pixels.
      layout.set(id, { x: Math.round(columnX[column]), y: Math.round((y.get(id) ?? centre) - cardHeight / 2) });
    }
  }
  return layout;
}

interface Point { x: number; y: number }

/** A horizontal-tangent S-curve, the old map's lane. */
export function linkCurve(from: Point, to: Point): string {
  const dx = (to.x - from.x) * 0.5;
  return `M ${from.x.toFixed(1)} ${from.y.toFixed(1)} C ${(from.x + dx).toFixed(1)} ${from.y.toFixed(1)}, ${(to.x - dx).toFixed(1)} ${to.y.toFixed(1)}, ${to.x.toFixed(1)} ${to.y.toFixed(1)}`;
}

/** The lane from one card's right edge to the next card's left edge, both at mid-height. */
export function laneBetween(from: Point, to: Point, metrics: RoutingMetrics): string {
  const half = metrics.cardHeight / 2;
  return linkCurve({ x: from.x + metrics.cardWidth, y: from.y + half }, { x: to.x, y: to.y + half });
}

/** A `cubic-bezier(...)` motion token as a function of progress, for the glide the map drives itself. */
export function easingOf(easing: string): (progress: number) => number {
  const values = easing.match(/-?\d*\.?\d+/g)?.map(Number);
  if (!values || values.length !== 4) return (progress) => progress;
  const [x1, y1, x2, y2] = values;
  const at = (a: number, b: number, t: number) => 3 * a * t * (1 - t) ** 2 + 3 * b * t ** 2 * (1 - t) + t ** 3;
  return (progress) => {
    if (progress <= 0) return 0;
    if (progress >= 1) return 1;
    // Bisection on t: x(t) rises monotonically on [0, 1] for any CSS curve, and twenty halvings
    // land well inside a pixel without the overshoot Newton's method can take on a steep curve.
    let low = 0;
    let high = 1;
    let t = progress;
    for (let step = 0; step < 20; step++) {
      t = (low + high) / 2;
      if (at(x1, x2, t) < progress) low = t;
      else high = t;
    }
    return at(y1, y2, t);
  };
}
