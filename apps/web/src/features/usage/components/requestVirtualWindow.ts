import type React from 'react';

export const DEFAULT_REQUEST_ROW_HEIGHT = 72;
export const DEFAULT_REQUEST_GROUP_HEADER_HEIGHT = 39;
export const REQUEST_VIRTUAL_OVERSCAN_PX = 576;
export const REQUEST_VIRTUAL_STRIDE_ROWS = 4;

export interface VirtualWindow {
  readonly totalHeight: number;
  readonly startIndex: number;
  readonly endIndex: number;
  readonly offsetTop: number;
  readonly offsets: Float64Array;
}

export interface GroupSegmentEntry<T> {
  readonly item: T;
  readonly index: number;
}

export interface GroupSegment<T> {
  readonly groupKey: string;
  readonly items: T[];
  readonly entries: GroupSegmentEntry<T>[];
}

export interface VirtualGroupSlice {
  readonly bodyHeight: number;
  readonly startIndex: number;
  readonly endIndex: number;
  readonly offsetTop: number;
  readonly offsets: Float64Array;
}

export interface GroupedVirtualWindow {
  readonly totalHeight: number;
  readonly slices: readonly VirtualGroupSlice[];
  readonly rangeKey: string;
}

/**
 * Groups items in first-seen key order while preserving each item's original index,
 * matching the grouping semantics expected by the request stream's source and UA modes.
 */
export function buildGroupSegments<T>(
  items: readonly T[],
  getGroupKey: (item: T) => string,
): GroupSegment<T>[] {
  const map = new Map<string, GroupSegment<T>>();
  for (let index = 0; index < items.length; index += 1) {
    const item = items[index];
    const groupKey = getGroupKey(item);
    let segment = map.get(groupKey);
    if (!segment) {
      segment = { groupKey, items: [], entries: [] };
      map.set(groupKey, segment);
    }
    segment.items.push(item);
    segment.entries.push({ item, index });
  }
  return [...map.values()];
}

const EMPTY_OFFSETS = new Float64Array(1);

function findFirstOverlapping(offsets: Float64Array, count: number, targetPx: number): number {
  let low = 0;
  let high = count - 1;
  let answer = count - 1;
  while (low <= high) {
    const mid = (low + high) >>> 1;
    if (offsets[mid + 1] > targetPx) {
      answer = mid;
      high = mid - 1;
    } else {
      low = mid + 1;
    }
  }
  return answer;
}

function findLastOverlapping(offsets: Float64Array, start: number, count: number, targetPx: number): number {
  let low = start;
  let high = count - 1;
  let answer = start;
  while (low <= high) {
    const mid = (low + high) >>> 1;
    if (offsets[mid] < targetPx) {
      answer = mid;
      low = mid + 1;
    } else {
      high = mid - 1;
    }
  }
  return answer;
}

export interface VirtualScrollBand {
  /** Exclusive lower bound on clamped scrollTop where the current stride window stays identical. */
  readonly minScrollTop: number;
  /** Exclusive upper bound on clamped scrollTop where the current stride window stays identical. */
  readonly maxScrollTop: number;
  readonly totalHeight: number;
  readonly viewportHeight: number;
}

export interface VirtualWindowWithBand extends VirtualWindow {
  readonly band: VirtualScrollBand;
}

export interface GroupedOffsetsCache {
  readonly segOffsets: Float64Array[];
  readonly segBodyStarts: Float64Array;
  readonly totalHeight: number;
}

export interface GroupedVirtualWindowWithBand extends GroupedVirtualWindow {
  readonly band: VirtualScrollBand;
}

/** Builds cumulative row-top offsets (`offsets[i]` is row `i`'s Y top, `offsets[count]` is total height). */
export function buildPrefixOffsets(
  itemCount: number,
  getRowHeight: (index: number) => number,
): Float64Array {
  if (itemCount <= 0) return EMPTY_OFFSETS;
  const offsets = new Float64Array(itemCount + 1);
  for (let i = 0; i < itemCount; i += 1) {
    offsets[i + 1] = offsets[i] + Math.max(1, getRowHeight(i));
  }
  return offsets;
}

/** Incrementally updates cumulative offsets in place starting from the first modified row index. */
export function updatePrefixOffsetsFrom(
  offsets: Float64Array,
  fromIndex: number,
  itemCount: number,
  getRowHeight: (index: number) => number,
): void {
  const start = Math.max(0, fromIndex);
  for (let i = start; i < itemCount; i += 1) {
    offsets[i + 1] = offsets[i] + Math.max(1, getRowHeight(i));
  }
}

/** Reports whether `scrollTop` stays strictly inside a previously computed stride band (O(1)). */
export function isScrollInsideBand(
  band: VirtualScrollBand | null,
  scrollTop: number,
  viewportHeight: number,
): boolean {
  if (!band) return false;
  const safeViewport = Math.max(1, viewportHeight);
  if (safeViewport !== band.viewportHeight) return false;
  const clamped = Math.max(0, Math.min(scrollTop, Math.max(0, band.totalHeight - safeViewport)));
  return clamped > band.minScrollTop && clamped < band.maxScrollTop;
}

/**
 * Computes the overscanned, stride-quantized mounted row window from precomputed prefix offsets
 * in O(log N) with zero typed-array allocations, and returns the exact scroll band inside which
 * the returned `(startIndex, endIndex)` cannot change.
 */
export function computeVirtualWindowFromOffsets({
  offsets,
  itemCount,
  scrollTop,
  viewportHeight,
  overscanPx = REQUEST_VIRTUAL_OVERSCAN_PX,
  strideRows = REQUEST_VIRTUAL_STRIDE_ROWS,
}: {
  offsets: Float64Array;
  itemCount: number;
  scrollTop: number;
  viewportHeight: number;
  overscanPx?: number;
  strideRows?: number;
}): VirtualWindowWithBand {
  const safeViewport = Math.max(1, viewportHeight);
  if (itemCount <= 0) {
    return {
      totalHeight: 0,
      startIndex: 0,
      endIndex: -1,
      offsetTop: 0,
      offsets: EMPTY_OFFSETS,
      band: {
        minScrollTop: Number.NEGATIVE_INFINITY,
        maxScrollTop: Number.POSITIVE_INFINITY,
        totalHeight: 0,
        viewportHeight: safeViewport,
      },
    };
  }

  const stride = Math.max(1, strideRows);
  const totalHeight = offsets[itemCount];
  const clampedScrollTop = Math.max(0, Math.min(scrollTop, Math.max(0, totalHeight - safeViewport)));
  const visibleStartPx = Math.max(0, clampedScrollTop - overscanPx);
  const visibleEndPx = clampedScrollTop + safeViewport + overscanPx;

  const rawStart = findFirstOverlapping(offsets, itemCount, visibleStartPx);
  const rawEnd = findLastOverlapping(offsets, rawStart, itemCount, visibleEndPx);

  const startIndex = Math.floor(rawStart / stride) * stride;
  const endIndex = Math.min(itemCount - 1, Math.ceil((rawEnd + 1) / stride) * stride - 1);

  // Derive the exact open scrollTop interval where both `startIndex` and `endIndex` stay invariant.
  const startLowerScroll = startIndex === 0 ? Number.NEGATIVE_INFINITY : offsets[startIndex] + overscanPx;
  const startUpperScroll = startIndex + stride >= itemCount
    ? Number.POSITIVE_INFINITY
    : offsets[startIndex + stride] + overscanPx;
  const minRawEnd = Math.floor(endIndex / stride) * stride;
  const endLowerScroll = minRawEnd <= startIndex
    ? Number.NEGATIVE_INFINITY
    : offsets[minRawEnd] - safeViewport - overscanPx;
  const endUpperScroll = endIndex + 1 >= itemCount
    ? Number.POSITIVE_INFINITY
    : offsets[endIndex + 1] - safeViewport - overscanPx;

  return {
    totalHeight,
    startIndex,
    endIndex,
    offsetTop: offsets[startIndex],
    offsets,
    band: {
      minScrollTop: Math.max(startLowerScroll, endLowerScroll),
      maxScrollTop: Math.min(startUpperScroll, endUpperScroll),
      totalHeight,
      viewportHeight: safeViewport,
    },
  };
}

/**
 * Computes the overscanned, stride-quantized mounted row window for an ungrouped stream.
 *
 * Returning per-row `offsets` lets each mounted row position itself at its stable scroll-space
 * Y coordinate, so advancing `startIndex` never shifts or repaints surviving rows.
 */
export function computeVirtualWindow({
  itemCount,
  getRowHeight,
  scrollTop,
  viewportHeight,
  overscanPx = REQUEST_VIRTUAL_OVERSCAN_PX,
  strideRows = REQUEST_VIRTUAL_STRIDE_ROWS,
}: {
  itemCount: number;
  getRowHeight: (index: number) => number;
  scrollTop: number;
  viewportHeight: number;
  overscanPx?: number;
  strideRows?: number;
}): VirtualWindow {
  if (itemCount <= 0) {
    return { totalHeight: 0, startIndex: 0, endIndex: -1, offsetTop: 0, offsets: EMPTY_OFFSETS };
  }
  const offsets = buildPrefixOffsets(itemCount, getRowHeight);
  const { totalHeight, startIndex, endIndex, offsetTop } = computeVirtualWindowFromOffsets({
    offsets,
    itemCount,
    scrollTop,
    viewportHeight,
    overscanPx,
    strideRows,
  });
  return { totalHeight, startIndex, endIndex, offsetTop, offsets };
}

/** Builds cached per-segment prefix offsets for a grouped stream. */
export function buildGroupedOffsetsCache<T>({
  segments,
  getItemKey,
  getHeaderHeight,
  getItemHeight,
}: {
  segments: readonly GroupSegment<T>[];
  getItemKey: (item: T) => React.Key;
  getHeaderHeight: (groupKey: string) => number;
  getItemHeight: (key: React.Key) => number;
}): GroupedOffsetsCache {
  const segOffsets: Float64Array[] = new Array(segments.length);
  const segBodyStarts = new Float64Array(segments.length);
  let cursorY = 0;

  for (let s = 0; s < segments.length; s += 1) {
    const seg = segments[s];
    cursorY += Math.max(1, getHeaderHeight(seg.groupKey));
    segBodyStarts[s] = cursorY;
    const count = seg.entries.length;
    const local = new Float64Array(count + 1);
    for (let i = 0; i < count; i += 1) {
      local[i + 1] = local[i] + Math.max(1, getItemHeight(getItemKey(seg.entries[i].item)));
    }
    segOffsets[s] = local;
    cursorY += local[count];
  }

  return { segOffsets, segBodyStarts, totalHeight: cursorY };
}

/** Computes grouped virtual slices from precomputed segment offsets and returns the invariant scroll band. */
export function computeGroupedVirtualWindowFromCache<T>({
  segments,
  cache,
  scrollTop,
  viewportHeight,
  overscanPx = REQUEST_VIRTUAL_OVERSCAN_PX,
  strideRows = REQUEST_VIRTUAL_STRIDE_ROWS,
}: {
  segments: readonly GroupSegment<T>[];
  cache: GroupedOffsetsCache;
  scrollTop: number;
  viewportHeight: number;
  overscanPx?: number;
  strideRows?: number;
}): GroupedVirtualWindowWithBand {
  const safeViewport = Math.max(1, viewportHeight);
  if (segments.length === 0) {
    return {
      totalHeight: 0,
      slices: [],
      rangeKey: '',
      band: {
        minScrollTop: Number.NEGATIVE_INFINITY,
        maxScrollTop: Number.POSITIVE_INFINITY,
        totalHeight: 0,
        viewportHeight: safeViewport,
      },
    };
  }

  const stride = Math.max(1, strideRows);
  const { segOffsets, segBodyStarts, totalHeight } = cache;
  const clampedScrollTop = Math.max(0, Math.min(scrollTop, Math.max(0, totalHeight - safeViewport)));
  const visibleStartPx = Math.max(0, clampedScrollTop - overscanPx);
  const visibleEndPx = clampedScrollTop + safeViewport + overscanPx;

  const slices: VirtualGroupSlice[] = new Array(segments.length);
  const keyParts: string[] = [];
  let minScrollTop = Number.NEGATIVE_INFINITY;
  let maxScrollTop = Number.POSITIVE_INFINITY;

  for (let s = 0; s < segments.length; s += 1) {
    const seg = segments[s];
    const count = seg.entries.length;
    const local = segOffsets[s];
    const bodyHeight = local[count];
    const bodyStart = segBodyStarts[s];
    const bodyEnd = bodyStart + bodyHeight;

    if (count === 0) {
      slices[s] = { bodyHeight, startIndex: 0, endIndex: -1, offsetTop: 0, offsets: local };
      continue;
    }

    if (bodyEnd <= visibleStartPx) {
      // Strictly above the visible window; stays unmounted while visibleStartPx >= bodyEnd.
      minScrollTop = Math.max(minScrollTop, bodyEnd + overscanPx);
      slices[s] = { bodyHeight, startIndex: 0, endIndex: -1, offsetTop: 0, offsets: local };
      continue;
    }

    if (bodyStart >= visibleEndPx) {
      // Strictly below the visible window; stays unmounted while visibleEndPx <= bodyStart.
      maxScrollTop = Math.min(maxScrollTop, bodyStart - safeViewport - overscanPx);
      slices[s] = { bodyHeight, startIndex: 0, endIndex: -1, offsetTop: 0, offsets: local };
      continue;
    }

    const localStartPx = Math.max(0, visibleStartPx - bodyStart);
    const localEndPx = Math.min(bodyHeight, visibleEndPx - bodyStart);
    const rawStart = findFirstOverlapping(local, count, localStartPx);
    const rawEnd = findLastOverlapping(local, rawStart, count, localEndPx);
    const startIndex = Math.floor(rawStart / stride) * stride;
    const endIndex = Math.min(count - 1, Math.ceil((rawEnd + 1) / stride) * stride - 1);

    // Track exact entry/exit boundaries for this active segment.
    const segStartLower = startIndex === 0
      ? Number.NEGATIVE_INFINITY
      : bodyStart + local[startIndex] + overscanPx;
    const segStartUpper = startIndex + stride >= count
      ? bodyEnd + overscanPx
      : bodyStart + local[startIndex + stride] + overscanPx;
    const minRawEnd = Math.floor(endIndex / stride) * stride;
    const segEndLower = minRawEnd === 0
      ? bodyStart - safeViewport - overscanPx
      : minRawEnd <= startIndex
        ? Number.NEGATIVE_INFINITY
        : bodyStart + local[minRawEnd] - safeViewport - overscanPx;
    const segEndUpper = endIndex + 1 >= count
      ? Number.POSITIVE_INFINITY
      : bodyStart + local[endIndex + 1] - safeViewport - overscanPx;

    minScrollTop = Math.max(minScrollTop, segStartLower, segEndLower);
    maxScrollTop = Math.min(maxScrollTop, segStartUpper, segEndUpper);

    slices[s] = {
      bodyHeight,
      startIndex,
      endIndex,
      offsetTop: local[startIndex],
      offsets: local,
    };
    keyParts.push(`${s}:${startIndex}-${endIndex}`);
  }

  return {
    totalHeight,
    slices,
    rangeKey: keyParts.join(','),
    band: {
      minScrollTop,
      maxScrollTop,
      totalHeight,
      viewportHeight: safeViewport,
    },
  };
}

/**
 * Computes per-group virtualized item slices while keeping every group section and sticky
 * header in native CSS flow.
 */
export function computeGroupedVirtualWindow<T>({
  segments,
  getItemKey,
  getHeaderHeight,
  getItemHeight,
  scrollTop,
  viewportHeight,
  overscanPx = REQUEST_VIRTUAL_OVERSCAN_PX,
  strideRows = REQUEST_VIRTUAL_STRIDE_ROWS,
}: {
  segments: readonly GroupSegment<T>[];
  getItemKey: (item: T) => React.Key;
  getHeaderHeight: (groupKey: string) => number;
  getItemHeight: (key: React.Key) => number;
  scrollTop: number;
  viewportHeight: number;
  overscanPx?: number;
  strideRows?: number;
}): GroupedVirtualWindow {
  if (segments.length === 0) {
    return { totalHeight: 0, slices: [], rangeKey: '' };
  }
  const cache = buildGroupedOffsetsCache({ segments, getItemKey, getHeaderHeight, getItemHeight });
  const { totalHeight, slices, rangeKey } = computeGroupedVirtualWindowFromCache({
    segments,
    cache,
    scrollTop,
    viewportHeight,
    overscanPx,
    strideRows,
  });
  return { totalHeight, slices, rangeKey };
}

/** How one drawn row enters the arrival glide. */
export interface ArrivalMove {
  readonly key: React.Key;
  /** The row's offset from its new place when the glide starts: the place it was drawn before. */
  readonly from: number;
  /** A record the list did not hold before, which fades in as it glides. */
  readonly isArrival: boolean;
}

/**
 * Plans the glide that carries newly arrived records into the drawn rows.
 *
 * A row drawn both times starts from where it stood. An arrival has no place of its own to start
 * from, so it travels with the row beneath it (with the row above it when it lands at the end), and
 * the stack reads as one move. `null` means the change is not an arrival to animate: nothing drawn
 * before is still drawn (another page or view), nothing new is drawn (a record left the list, or
 * rows only moved off screen), or a row would travel more than `maxTravel` - a backlog released at
 * once lands as it is rather than streaking past.
 */
export function planArrivalGlide({
  previousKeys,
  previousTops,
  drawnTops,
  maxTravel,
}: {
  previousKeys: ReadonlySet<React.Key>;
  /** Rows drawn last time and where. */
  previousTops: ReadonlyMap<React.Key, number>;
  /** Rows drawn now and where, in drawing order. */
  drawnTops: ReadonlyMap<React.Key, number>;
  maxTravel: number;
}): ArrivalMove[] | null {
  const drawn = [...drawnTops];
  const froms: (number | null)[] = drawn.map(([key, top]) => {
    if (previousKeys.has(key)) {
      const previousTop = previousTops.get(key);
      return previousTop === undefined ? 0 : previousTop - top;
    }
    return null;
  });
  const isArrival = froms.map((from) => from === null);
  if (!isArrival.includes(true) || !drawn.some(([key]) => previousTops.has(key))) return null;

  let below: number | null = null;
  for (let index = froms.length - 1; index >= 0; index -= 1) {
    if (froms[index] === null) froms[index] = below;
    else below = froms[index];
  }
  let above = 0;
  const moves = drawn.map(([key], index): ArrivalMove => {
    const from = froms[index] ?? above;
    above = from;
    return { key, from, isArrival: isArrival[index] };
  });
  return moves.some((move) => Math.abs(move.from) > maxTravel) ? null : moves;
}

export type BandTone = 'odd' | 'even';

/**
 * Gives each record the band it keeps for as long as it stays in the list.
 *
 * The tones alternate down the list from the first record that already had one, so an arrival above
 * it takes the tone opposite its neighbour and no record already drawn changes; only a record landing
 * mid-list turns the ones below it over. A list that keeps nothing starts afresh on `odd`.
 */
export function assignBandTones(
  keys: readonly React.Key[],
  previous: ReadonlyMap<React.Key, BandTone>,
): Map<React.Key, BandTone> {
  const anchor = keys.findIndex((key) => previous.has(key));
  const anchorTone = anchor < 0 ? 'odd' : previous.get(keys[anchor])!;
  const from = Math.max(0, anchor);
  const tones = new Map<React.Key, BandTone>();
  keys.forEach((key, index) => {
    const isSame = (index - from) % 2 === 0;
    tones.set(key, isSame === (anchorTone === 'odd') ? 'odd' : 'even');
  });
  return tones;
}
