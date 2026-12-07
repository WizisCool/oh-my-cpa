import React from 'react';
import { cn } from '@/shared/lib/utils';

import { sharedResizeObserverHub } from '../../../shared/performance/resizeObserverHub';
import { MOTION_ARRIVAL } from '../../../shared/theme/themeConfig';
import { isMotionReduced } from '../../../shared/utils/motionPreference';
import { REQUEST_STACK_WIDTH } from './requestColumns';
import {
  DEFAULT_REQUEST_GROUP_HEADER_HEIGHT,
  DEFAULT_REQUEST_ROW_HEIGHT,
  REQUEST_VIRTUAL_OVERSCAN_PX,
  buildGroupSegments,
  buildGroupedOffsetsCache,
  buildPrefixOffsets,
  computeGroupedVirtualWindowFromCache,
  computeVirtualWindowFromOffsets,
  isScrollInsideBand,
  updatePrefixOffsetsFrom,
  assignBandTones,
  planArrivalGlide,
  type BandTone,
  type GroupedOffsetsCache,
  type GroupedVirtualWindowWithBand,
  type VirtualScrollBand,
  type VirtualWindowWithBand,
} from './requestVirtualWindow';
import './RequestVirtualList.css';

const SCROLL_IDLE_MS = 800;
const MIN_THUMB_PX = 24;
const INITIAL_VIEWPORT_HEIGHT = 640;

export interface RequestListHandle {
  scrollTo: (options: { top: number }) => void;
}

export interface RequestGroupConfig<T> {
  key: (item: T) => string;
  title: (key: string, items: T[]) => React.ReactNode;
}

export interface RequestVirtualListProps<T> {
  items: readonly T[];
  getItemKey: (item: T) => React.Key;
  overscanPx?: number;
  group?: RequestGroupConfig<T>;
  onScroll?: React.UIEventHandler<HTMLDivElement>;
  renderItem: (item: T) => React.ReactNode;
}

interface ThumbGeometry {
  trackHeight: number;
  thumbHeight: number;
  scrollRange: number;
}

function readThumbGeometry(viewport: HTMLElement, track: HTMLElement): ThumbGeometry | null {
  const scrollRange = viewport.scrollHeight - viewport.clientHeight;
  if (scrollRange <= 1) return null;
  const trackHeight = track.clientHeight;
  if (trackHeight <= 0) return null;
  const visibleHeight = Math.max(1, trackHeight);
  const contentHeight = Math.max(visibleHeight, scrollRange + visibleHeight);
  const thumbHeight = Math.max(
    MIN_THUMB_PX,
    Math.round((visibleHeight / contentHeight) * trackHeight),
  );
  return { trackHeight, thumbHeight, scrollRange };
}

function readBlockSize(entry: ResizeObserverEntry): number {
  const borderBox = entry.borderBoxSize?.[0]?.blockSize;
  return typeof borderBox === 'number' && borderBox > 0 ? borderBox : entry.contentRect.height;
}

function RequestVirtualListInner<T>(
  {
    items,
    getItemKey,
    overscanPx = REQUEST_VIRTUAL_OVERSCAN_PX,
    group,
    onScroll,
    renderItem,
  }: RequestVirtualListProps<T>,
  ref: React.ForwardedRef<RequestListHandle>,
) {
  const rootRef = React.useRef<HTMLDivElement>(null);
  const viewportRef = React.useRef<HTMLDivElement>(null);
  const tailRef = React.useRef<HTMLDivElement>(null);
  const trackRef = React.useRef<HTMLDivElement>(null);
  const thumbRef = React.useRef<HTMLDivElement>(null);
  const drawThumbRef = React.useRef<(() => void) | null>(null);

  const getItemKeyRef = React.useRef(getItemKey);
  getItemKeyRef.current = getItemKey;
  const scrollTopRef = React.useRef(0);
  const viewportHeightRef = React.useRef(INITIAL_VIEWPORT_HEIGHT);
  const defaultRowHeightRef = React.useRef(DEFAULT_REQUEST_ROW_HEIGHT);
  const isStackedRef = React.useRef<boolean | null>(null);

  const rowHeightsRef = React.useRef<Map<React.Key, number>>(new Map());
  const groupHeaderHeightsRef = React.useRef<Map<string, number>>(new Map());
  const elementKeyMapRef = React.useRef<WeakMap<Element, { kind: 'row'; key: React.Key } | { kind: 'group'; key: string }>>(new WeakMap());
  const rowRefCallbacksRef = React.useRef<Map<React.Key, (node: HTMLDivElement | null) => void>>(new Map());
  const groupRefCallbacksRef = React.useRef<Map<string, (node: HTMLDivElement | null) => void>>(new Map());
  const rowElementsRef = React.useRef<Map<React.Key, HTMLDivElement>>(new Map());
  const groupElementsRef = React.useRef<Map<string, HTMLDivElement>>(new Map());
  // Free-list DOM slot pool for flat virtualized scrolling: surviving records keep their exact
  // slot & DOM element (preserving React.memo bailouts and arrival glides), while newly entering
  // records reuse slots released by departing records instead of destroying/creating DOM trees.
  const slotPoolRef = React.useRef<{ byItem: Map<React.Key, number>; free: number[]; nextId: number }>({
    byItem: new Map(),
    free: [],
    nextId: 0,
  });
  const slotElementsRef = React.useRef<Map<number, HTMLDivElement>>(new Map());
  const slotRefCallbacksRef = React.useRef<Map<number, (node: HTMLDivElement | null) => void>>(new Map());
  const slotObservedHeightRef = React.useRef<WeakMap<Element, number>>(new WeakMap());
  const arrivalAnimationsRef = React.useRef<WeakMap<Element, Set<Animation>>>(new WeakMap());
  const lastThumbScrollHeightRef = React.useRef(-1);
  const itemObserverRef = React.useRef<ResizeObserver | null>(null);

  const [, setRenderTick] = React.useState(0);
  const renderedSignatureRef = React.useRef('');
  const pendingAnchorDeltaRef = React.useRef(0);
  const scrollBandRef = React.useRef<VirtualScrollBand | null>(null);
  const scrollBandOverscanRef = React.useRef<number>(overscanPx);
  const layoutVersionRef = React.useRef(0);

  const segments = React.useMemo(
    () => (group ? buildGroupSegments(items, group.key) : []),
    [items, group],
  );

  // Cached prefix-sum geometry so scroll frames run in O(1) inside a stride band and O(log N)
  // across stride boundaries instead of allocating and summing Float64Arrays on every scroll event.
  const ungroupedCacheRef = React.useRef<{
    items: readonly T[];
    getItemKey: (item: T) => React.Key;
    defaultHeight: number;
    version: number;
    offsets: Float64Array;
    keyToIndex: Map<React.Key, number>;
  } | null>(null);
  const groupedCacheRef = React.useRef<{
    segments: readonly ReturnType<typeof buildGroupSegments<T>>[number][];
    getItemKey: (item: T) => React.Key;
    defaultHeight: number;
    version: number;
    cache: GroupedOffsetsCache;
  } | null>(null);
  const precomputedWinRef = React.useRef<{
    scrollTop: number;
    viewportHeight: number;
    overscanPx: number;
    version: number;
    items: readonly T[];
    getItemKey: (item: T) => React.Key;
    segments?: readonly ReturnType<typeof buildGroupSegments<T>>[number][];
    isGrouped: boolean;
    ungrouped?: VirtualWindowWithBand;
    grouped?: GroupedVirtualWindowWithBand;
  } | null>(null);

  // A record's band is its own and travels with it (RequestList.css), so an arrival at the top
  // turns no tone on the page over and no row is drawn again for it.
  const bandTonesRef = React.useRef<ReadonlyMap<React.Key, BandTone>>(new Map());
  const bandTones = React.useMemo(() => {
    const keyLists = group
      ? segments.map((segment) => segment.entries.map(({ item }) => getItemKey(item)))
      : [items.map(getItemKey)];
    const tones = new Map<React.Key, BandTone>();
    for (const keys of keyLists) {
      for (const [key, tone] of assignBandTones(keys, bandTonesRef.current)) tones.set(key, tone);
    }
    bandTonesRef.current = tones;
    return tones;
  }, [getItemKey, group, items, segments]);

  const getRowHeightByIndex = React.useCallback(
    (index: number) => {
      const key = getItemKey(items[index]);
      return rowHeightsRef.current.get(key) ?? defaultRowHeightRef.current;
    },
    [getItemKey, items],
  );

  const getRowHeightByKey = React.useCallback(
    (key: React.Key) => rowHeightsRef.current.get(key) ?? defaultRowHeightRef.current,
    [],
  );

  const getHeaderHeight = React.useCallback(
    (groupKey: string) => groupHeaderHeightsRef.current.get(groupKey) ?? DEFAULT_REQUEST_GROUP_HEADER_HEIGHT,
    [],
  );

  const ensureUngroupedOffsets = React.useCallback((): Float64Array => {
    const existing = ungroupedCacheRef.current;
    const defaultHeight = defaultRowHeightRef.current;
    const version = layoutVersionRef.current;
    if (
      existing
      && existing.items === items
      && existing.getItemKey === getItemKey
      && existing.defaultHeight === defaultHeight
      && existing.version === version
    ) {
      return existing.offsets;
    }
    const isSameKeys = existing && existing.items === items && existing.getItemKey === getItemKey;
    const keyToIndex = isSameKeys
      ? existing.keyToIndex
      : new Map<React.Key, number>();
    if (!isSameKeys) {
      for (let i = 0; i < items.length; i += 1) {
        keyToIndex.set(getItemKey(items[i]), i);
      }
    }
    const offsets = buildPrefixOffsets(items.length, getRowHeightByIndex);
    ungroupedCacheRef.current = { items, getItemKey, defaultHeight, version, offsets, keyToIndex };
    scrollBandRef.current = null;
    precomputedWinRef.current = null;
    return offsets;
  }, [getItemKey, getRowHeightByIndex, items]);

  const ensureGroupedCache = React.useCallback((): GroupedOffsetsCache => {
    const existing = groupedCacheRef.current;
    const defaultHeight = defaultRowHeightRef.current;
    const version = layoutVersionRef.current;
    if (
      existing
      && existing.segments === segments
      && existing.getItemKey === getItemKey
      && existing.defaultHeight === defaultHeight
      && existing.version === version
    ) {
      return existing.cache;
    }
    const cache = buildGroupedOffsetsCache({
      segments,
      getItemKey,
      getHeaderHeight,
      getItemHeight: getRowHeightByKey,
    });
    groupedCacheRef.current = { segments, getItemKey, defaultHeight, version, cache };
    scrollBandRef.current = null;
    precomputedWinRef.current = null;
    return cache;
  }, [getHeaderHeight, getItemKey, getRowHeightByKey, segments]);

  const syncWindowIfChanged = React.useCallback(() => {
    if (items.length === 0) {
      if (renderedSignatureRef.current !== 'all') {
        renderedSignatureRef.current = 'all';
        setRenderTick((tick) => tick + 1);
      }
      return;
    }
    const scrollTop = scrollTopRef.current;
    const viewportHeight = viewportHeightRef.current;
    // Fast O(1) path: while scrollTop remains inside the active stride band and geometry
    // has not changed, the mounted row range cannot change.
    const cacheValid = scrollBandOverscanRef.current === overscanPx && (group
      ? (groupedCacheRef.current?.segments === segments
        && groupedCacheRef.current?.getItemKey === getItemKey
        && groupedCacheRef.current?.version === layoutVersionRef.current
        && groupedCacheRef.current?.defaultHeight === defaultRowHeightRef.current)
      : (ungroupedCacheRef.current?.items === items
        && ungroupedCacheRef.current?.getItemKey === getItemKey
        && ungroupedCacheRef.current?.version === layoutVersionRef.current
        && ungroupedCacheRef.current?.defaultHeight === defaultRowHeightRef.current));
    if (cacheValid && isScrollInsideBand(scrollBandRef.current, scrollTop, viewportHeight)) {
      return;
    }

    if (group) {
      const cache = ensureGroupedCache();
      const groupedWin = computeGroupedVirtualWindowFromCache({
        segments,
        cache,
        scrollTop,
        viewportHeight,
        overscanPx,
      });
      scrollBandRef.current = groupedWin.band;
      scrollBandOverscanRef.current = overscanPx;
      if (groupedWin.rangeKey !== renderedSignatureRef.current) {
        renderedSignatureRef.current = groupedWin.rangeKey;
        precomputedWinRef.current = {
          scrollTop,
          viewportHeight,
          overscanPx,
          version: layoutVersionRef.current,
          items,
          getItemKey,
          segments,
          isGrouped: true,
          grouped: groupedWin,
        };
        setRenderTick((tick) => tick + 1);
      }
      return;
    }

    const offsets = ensureUngroupedOffsets();
    const win = computeVirtualWindowFromOffsets({
      offsets,
      itemCount: items.length,
      scrollTop,
      viewportHeight,
      overscanPx,
    });
    scrollBandRef.current = win.band;
    scrollBandOverscanRef.current = overscanPx;
    const nextSig = `${win.startIndex}:${win.endIndex}`;
    if (nextSig !== renderedSignatureRef.current) {
      renderedSignatureRef.current = nextSig;
      precomputedWinRef.current = {
        scrollTop,
        viewportHeight,
        overscanPx,
        version: layoutVersionRef.current,
        items,
        getItemKey,
        isGrouped: false,
        ungrouped: win,
      };
      setRenderTick((tick) => tick + 1);
    }
  }, [ensureGroupedCache, ensureUngroupedOffsets, getItemKey, group, items, overscanPx, segments]);

  React.useImperativeHandle(
    ref,
    () => ({
      scrollTo: ({ top }) => {
        const viewport = viewportRef.current;
        if (!viewport) return;
        if (viewport.scrollTop === top && scrollTopRef.current === top) return;
        viewport.scrollTop = top;
        scrollTopRef.current = viewport.scrollTop;
        syncWindowIfChanged();
        drawThumbRef.current?.();
      },
    }),
    [syncWindowIfChanged],
  );

  // Observe mounted rows & group headers post-layout with zero synchronous reflow.
  // When an overscanned row or group header strictly above the visible viewport top
  // measures taller or shorter than its estimate, compensate scrollTop in lockstep
  // with the committed row offsets so upward scrolling never shifts visible rows.
  React.useLayoutEffect(() => {
    if (typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver((entries) => {
      let hasChange = false;
      let anchorDelta = 0;
      let minChangedRowIndex = Number.POSITIVE_INFINITY;
      let hasGroupChange = false;
      const ungroupedCache = ungroupedCacheRef.current;
      const viewport = viewportRef.current;
      const canAnchor = Boolean(viewport && scrollTopRef.current > 0);
      let viewportTop: number | null = null;
      const readViewportTop = () => {
        if (viewportTop === null) {
          viewportTop = viewport?.getBoundingClientRect().top ?? 0;
        }
        return viewportTop;
      };

      for (const entry of entries) {
        const meta = elementKeyMapRef.current.get(entry.target);
        if (!meta) continue;
        const size = Math.round(readBlockSize(entry));
        if (!(size > 0)) continue;
        if (meta.kind === 'row') {
          slotObservedHeightRef.current.set(entry.target, size);
          const prev = rowHeightsRef.current.get(meta.key) ?? defaultRowHeightRef.current;
          if (Math.abs(size - prev) >= 1) {
            rowHeightsRef.current.set(meta.key, size);
            hasChange = true;
            if (ungroupedCache) {
              const rowIndex = ungroupedCache.keyToIndex.get(meta.key);
              if (rowIndex !== undefined && rowIndex < minChangedRowIndex) {
                minChangedRowIndex = rowIndex;
              }
            }
            if (canAnchor && entry.target.getBoundingClientRect().bottom <= readViewportTop() + 0.5) {
              anchorDelta += size - prev;
            }
          } else if (!rowHeightsRef.current.has(meta.key)) {
            rowHeightsRef.current.set(meta.key, size);
          }
        } else {
          const prev = groupHeaderHeightsRef.current.get(meta.key) ?? DEFAULT_REQUEST_GROUP_HEADER_HEIGHT;
          if (Math.abs(size - prev) >= 1) {
            groupHeaderHeightsRef.current.set(meta.key, size);
            hasChange = true;
            hasGroupChange = true;
            const sectionTop = entry.target.parentElement?.getBoundingClientRect().top
              ?? entry.target.getBoundingClientRect().top;
            if (canAnchor && sectionTop + prev <= readViewportTop() + 0.5) {
              anchorDelta += size - prev;
            }
          } else if (!groupHeaderHeightsRef.current.has(meta.key)) {
            groupHeaderHeightsRef.current.set(meta.key, size);
          }
        }
      }
      if (hasChange) {
        if (
          ungroupedCache
          && ungroupedCache.version === layoutVersionRef.current
          && ungroupedCache.defaultHeight === defaultRowHeightRef.current
          && ungroupedCache.getItemKey === getItemKeyRef.current
          && !hasGroupChange
          && Number.isFinite(minChangedRowIndex)
        ) {
          const defaultHeight = ungroupedCache.defaultHeight;
          const cachedItems = ungroupedCache.items;
          updatePrefixOffsetsFrom(
            ungroupedCache.offsets,
            minChangedRowIndex,
            cachedItems.length,
            (index) => {
              const item = cachedItems[index];
              const key = item !== undefined ? getItemKeyRef.current(item) : index;
              return rowHeightsRef.current.get(key) ?? defaultHeight;
            },
          );
          layoutVersionRef.current += 1;
          ungroupedCache.version = layoutVersionRef.current;
        } else {
          layoutVersionRef.current += 1;
        }
        scrollBandRef.current = null;
        precomputedWinRef.current = null;
        if (anchorDelta !== 0) {
          pendingAnchorDeltaRef.current += anchorDelta;
          scrollTopRef.current = Math.max(0, scrollTopRef.current + anchorDelta);
        }
        setRenderTick((tick) => tick + 1);
      }
    });
    itemObserverRef.current = observer;
    for (const element of slotElementsRef.current.values()) observer.observe(element);
    for (const element of rowElementsRef.current.values()) observer.observe(element);
    for (const element of groupElementsRef.current.values()) observer.observe(element);
    return () => {
      observer.disconnect();
      itemObserverRef.current = null;
    };
  }, []);

  // Observe the scroll viewport once via the shared hub; only re-render when the
  // stride-quantized item window or stacked layout mode actually changes.
  React.useLayoutEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport) return undefined;
    const headerSpace = Number(viewport.closest<HTMLElement>('.request-events-page')?.dataset.headerSpace) || 0;
    viewport.style.scrollPaddingBottom = headerSpace > 0 ? `${headerSpace}px` : '';
    if (tailRef.current) {
      tailRef.current.style.height = headerSpace > 0 ? `${headerSpace}px` : '0px';
    }
    if (trackRef.current) {
      trackRef.current.style.bottom = headerSpace > 0 ? `${3 + headerSpace}px` : '3px';
    }
    if (viewport.clientHeight > 0) {
      viewportHeightRef.current = viewport.clientHeight;
    }
    return sharedResizeObserverHub.observe(
      viewport,
      (size) => {
        viewportHeightRef.current = size.height;
        const isStacked = size.width > 0 && size.width <= REQUEST_STACK_WIDTH;
        if (isStackedRef.current !== null && isStackedRef.current !== isStacked) {
          rowHeightsRef.current.clear();
          defaultRowHeightRef.current = isStacked ? 96 : DEFAULT_REQUEST_ROW_HEIGHT;
          isStackedRef.current = isStacked;
          layoutVersionRef.current += 1;
          scrollBandRef.current = null;
          precomputedWinRef.current = null;
          setRenderTick((tick) => tick + 1);
          drawThumbRef.current?.();
          return;
        }
        isStackedRef.current = isStacked;
        const nextDefault = isStacked ? 96 : DEFAULT_REQUEST_ROW_HEIGHT;
        if (defaultRowHeightRef.current !== nextDefault) {
          defaultRowHeightRef.current = nextDefault;
          layoutVersionRef.current += 1;
          scrollBandRef.current = null;
          precomputedWinRef.current = null;
        }
        syncWindowIfChanged();
        drawThumbRef.current?.();
      },
      { freezeOnTransition: false, epsilonPx: 1 },
    );
  }, [syncWindowIfChanged]);

  // Overlay scrollbar thumb: driven directly in rAF without React state updates.
  React.useEffect(() => {
    const root = rootRef.current;
    const viewport = viewportRef.current;
    const track = trackRef.current;
    const thumb = thumbRef.current;
    if (!root || !viewport || !track || !thumb) return undefined;

    let frame = 0;
    let idleTimer = 0;
    let isScrollingAttr = false;
    let isGeometryDirty = true;
    let lastTrackHidden: boolean | null = null;
    let lastThumbHeight = -1;
    let lastThumbOffset = Number.NaN;
    let cachedScrollRange = 0;
    let cachedTravel = 0;

    // On scroll frames where container/content geometry has not changed, read scrollTop from
    // `scrollTopRef` and update only the compositor transform - zero synchronous layout reads.
    const draw = () => {
      frame = 0;
      if (isGeometryDirty) {
        isGeometryDirty = false;
        const scrollRange = viewport.scrollHeight - viewport.clientHeight;
        const shouldHide = scrollRange <= 1;
        if (lastTrackHidden !== shouldHide) {
          track.hidden = shouldHide;
          lastTrackHidden = shouldHide;
        }
        if (shouldHide) {
          cachedScrollRange = 0;
          cachedTravel = 0;
          return;
        }
        const trackHeight = track.clientHeight;
        if (trackHeight <= 0) {
          isGeometryDirty = true;
          return;
        }
        const visibleHeight = Math.max(1, trackHeight);
        const contentHeight = Math.max(visibleHeight, scrollRange + visibleHeight);
        const thumbHeight = Math.max(
          MIN_THUMB_PX,
          Math.round((visibleHeight / contentHeight) * trackHeight),
        );
        cachedScrollRange = scrollRange;
        cachedTravel = trackHeight - thumbHeight;
        if (thumbHeight !== lastThumbHeight) {
          thumb.style.height = `${thumbHeight}px`;
          lastThumbHeight = thumbHeight;
        }
      } else if (lastTrackHidden || cachedScrollRange <= 1) {
        return;
      }

      const offset = Math.round((scrollTopRef.current / cachedScrollRange) * cachedTravel);
      if (offset !== lastThumbOffset) {
        thumb.style.transform = `translateY(${offset}px)`;
        lastThumbOffset = offset;
      }
    };
    const scheduleDraw = () => {
      if (frame === 0) frame = requestAnimationFrame(draw);
    };
    const invalidateTrackGeometry = () => {
      isGeometryDirty = true;
      scheduleDraw();
    };
    drawThumbRef.current = invalidateTrackGeometry;

    const handleThumbPointerDown = (event: PointerEvent) => {
      if (event.button !== 0) return;
      const geometry = readThumbGeometry(viewport, track);
      if (!geometry) return;
      event.preventDefault();
      event.stopPropagation();
      const startY = event.clientY;
      const startScrollTop = viewport.scrollTop;
      const scrollPerPixel = geometry.scrollRange / Math.max(1, geometry.trackHeight - geometry.thumbHeight);
      thumb.setPointerCapture(event.pointerId);
      root.dataset.dragging = '';
      const handleMove = (move: PointerEvent) => {
        viewport.scrollTop = startScrollTop + (move.clientY - startY) * scrollPerPixel;
      };
      const handleRelease = () => {
        delete root.dataset.dragging;
        thumb.removeEventListener('pointermove', handleMove);
        thumb.removeEventListener('pointerup', handleRelease);
        thumb.removeEventListener('pointercancel', handleRelease);
      };
      thumb.addEventListener('pointermove', handleMove);
      thumb.addEventListener('pointerup', handleRelease);
      thumb.addEventListener('pointercancel', handleRelease);
    };

    const handleTrackPointerDown = (event: PointerEvent) => {
      if (event.button !== 0 || event.target !== track) return;
      const isAboveThumb = event.clientY < thumb.getBoundingClientRect().top;
      viewport.scrollBy({ top: (isAboveThumb ? -1 : 1) * viewport.clientHeight * 0.9 });
    };

    const markScrolling = () => {
      scheduleDraw();
      if (!isScrollingAttr) {
        isScrollingAttr = true;
        root.dataset.scrolling = '';
      }
      window.clearTimeout(idleTimer);
      idleTimer = window.setTimeout(() => {
        isScrollingAttr = false;
        delete root.dataset.scrolling;
      }, SCROLL_IDLE_MS);
    };

    const unsubTrack = sharedResizeObserverHub.observe(
      track,
      invalidateTrackGeometry,
      { freezeOnTransition: false, epsilonPx: 1 },
    );
    // The header fold adjusts `.request-list-tail` height even when `track` is hidden
    // (`display: none`), so observing the tail ensures scrollbar visibility recovers on expand.
    const tail = tailRef.current;
    const unsubTail = tail
      ? sharedResizeObserverHub.observe(
        tail,
        invalidateTrackGeometry,
        { freezeOnTransition: false, epsilonPx: 1 },
      )
      : null;
    viewport.addEventListener('scroll', markScrolling, { passive: true });
    thumb.addEventListener('pointerdown', handleThumbPointerDown);
    track.addEventListener('pointerdown', handleTrackPointerDown);
    scheduleDraw();

    return () => {
      unsubTrack();
      unsubTail?.();
      drawThumbRef.current = null;
      viewport.removeEventListener('scroll', markScrolling);
      thumb.removeEventListener('pointerdown', handleThumbPointerDown);
      track.removeEventListener('pointerdown', handleTrackPointerDown);
      if (frame !== 0) cancelAnimationFrame(frame);
      window.clearTimeout(idleTimer);
      delete root.dataset.scrolling;
      delete root.dataset.dragging;
    };
  }, []);

  const getSlotRef = (slotId: number) => {
    let attachSlot = slotRefCallbacksRef.current.get(slotId);
    if (!attachSlot) {
      attachSlot = (node: HTMLDivElement | null) => {
        const previous = slotElementsRef.current.get(slotId);
        if (previous && previous !== node) {
          itemObserverRef.current?.unobserve(previous);
          slotElementsRef.current.delete(slotId);
        }
        if (node) {
          slotElementsRef.current.set(slotId, node);
          itemObserverRef.current?.observe(node);
        } else {
          slotRefCallbacksRef.current.delete(slotId);
        }
      };
      slotRefCallbacksRef.current.set(slotId, attachSlot);
    }
    return attachSlot;
  };

  const getRowRef = (key: React.Key) => {
    let attachRow = rowRefCallbacksRef.current.get(key);
    if (!attachRow) {
      attachRow = (node: HTMLDivElement | null) => {
        const previous = rowElementsRef.current.get(key);
        if (previous && previous !== node) {
          itemObserverRef.current?.unobserve(previous);
          rowElementsRef.current.delete(key);
        }
        if (node) {
          elementKeyMapRef.current.set(node, { kind: 'row', key });
          rowElementsRef.current.set(key, node);
          itemObserverRef.current?.observe(node);
        } else {
          rowRefCallbacksRef.current.delete(key);
        }
      };
      rowRefCallbacksRef.current.set(key, attachRow);
    }
    return attachRow;
  };

  const getGroupRef = (groupKey: string) => {
    let attachGroup = groupRefCallbacksRef.current.get(groupKey);
    if (!attachGroup) {
      attachGroup = (node: HTMLDivElement | null) => {
        const previous = groupElementsRef.current.get(groupKey);
        if (previous && previous !== node) {
          itemObserverRef.current?.unobserve(previous);
          groupElementsRef.current.delete(groupKey);
        }
        if (node) {
          elementKeyMapRef.current.set(node, { kind: 'group', key: groupKey });
          groupElementsRef.current.set(groupKey, node);
          itemObserverRef.current?.observe(node);
        } else {
          groupRefCallbacksRef.current.delete(groupKey);
        }
      };
      groupRefCallbacksRef.current.set(groupKey, attachGroup);
    }
    return attachGroup;
  };

  const handleViewportScroll: React.UIEventHandler<HTMLDivElement> = React.useCallback(
    (event) => {
      scrollTopRef.current = event.currentTarget.scrollTop;
      syncWindowIfChanged();
      onScroll?.(event);
    },
    [onScroll, syncWindowIfChanged],
  );

  const itemClassName = (key: React.Key) =>
    cn('request-list-item', bandTones.get(key) === 'odd' ? 'is-odd' : 'is-even');

  let content: React.ReactNode;
  let totalScrollHeight = 0;
  let nextRenderedSignature = 'all';
  // Where each drawn row sits, in drawing order, for the arrival glide; the grouped stream has
  // headers that reflow around its rows, so its records land without one.
  let drawnTops: Map<React.Key, number> | null = null;
  let flatSlotAssignments: Array<{ slotId: number; key: React.Key }> | null = null;

  if (group) {
    if (slotPoolRef.current.byItem.size > 0 || slotPoolRef.current.free.length > 0) {
      slotPoolRef.current.byItem.clear();
      slotPoolRef.current.free.length = 0;
    }
    const precomputed = precomputedWinRef.current;
    const groupedWin = (
      precomputed
      && precomputed.isGrouped
      && precomputed.grouped
      && precomputed.items === items
      && precomputed.getItemKey === getItemKey
      && precomputed.segments === segments
      && precomputed.overscanPx === overscanPx
      && precomputed.version === layoutVersionRef.current
      && precomputed.scrollTop === scrollTopRef.current
      && precomputed.viewportHeight === viewportHeightRef.current
    )
      ? precomputed.grouped
      : computeGroupedVirtualWindowFromCache({
          segments,
          cache: ensureGroupedCache(),
          scrollTop: scrollTopRef.current,
          viewportHeight: viewportHeightRef.current,
          overscanPx,
        });
    precomputedWinRef.current = null;
    scrollBandRef.current = groupedWin.band;
    scrollBandOverscanRef.current = overscanPx;
    nextRenderedSignature = groupedWin.rangeKey;
    totalScrollHeight = groupedWin.totalHeight;
    content = segments.map((seg, segIndex) => {
      const slice = groupedWin.slices[segIndex];
      const hasMounted = slice && slice.endIndex >= slice.startIndex;
      const mountedEntries = hasMounted
        ? seg.entries.slice(slice.startIndex, slice.endIndex + 1)
        : [];
      return (
        <div key={seg.groupKey} className="request-group-section">
          <div ref={getGroupRef(seg.groupKey)} className="request-group-header">
            {group.title(seg.groupKey, seg.items)}
          </div>
          <div className="request-group-body" style={{ height: slice?.bodyHeight ?? 0 }}>
            {mountedEntries.map(({ item }, offset) => {
              const key = getItemKey(item);
              const rowTop = slice.offsets[slice.startIndex + offset] ?? 0;
              return (
                <div
                  key={key}
                  ref={getRowRef(key)}
                  className={itemClassName(key)}
                  style={{ transform: `translateY(${rowTop}px)` }}
                >
                  {renderItem(item)}
                </div>
              );
            })}
          </div>
        </div>
      );
    });
  } else {
    const precomputed = precomputedWinRef.current;
    const win = (
      precomputed
      && !precomputed.isGrouped
      && precomputed.ungrouped
      && precomputed.items === items
      && precomputed.getItemKey === getItemKey
      && precomputed.overscanPx === overscanPx
      && precomputed.version === layoutVersionRef.current
      && precomputed.scrollTop === scrollTopRef.current
      && precomputed.viewportHeight === viewportHeightRef.current
    )
      ? precomputed.ungrouped
      : computeVirtualWindowFromOffsets({
          offsets: ensureUngroupedOffsets(),
          itemCount: items.length,
          scrollTop: scrollTopRef.current,
          viewportHeight: viewportHeightRef.current,
          overscanPx,
        });
    precomputedWinRef.current = null;
    scrollBandRef.current = win.band;
    scrollBandOverscanRef.current = overscanPx;
    nextRenderedSignature = `${win.startIndex}:${win.endIndex}`;
    totalScrollHeight = win.totalHeight;
    const tops = new Map<React.Key, number>();
    drawnTops = tops;
    const mounted = win.endIndex >= win.startIndex ? items.slice(win.startIndex, win.endIndex + 1) : [];
    const pool = slotPoolRef.current;
    const mountedKeys = new Set<React.Key>();
    for (let i = 0; i < mounted.length; i += 1) {
      mountedKeys.add(getItemKey(mounted[i]));
    }
    for (const [prevKey, slotId] of pool.byItem) {
      if (!mountedKeys.has(prevKey)) {
        pool.byItem.delete(prevKey);
        pool.free.push(slotId);
      }
    }
    // Keep recycled slots in visual top-to-bottom item order so keyboard Tab traversal and
    // screen-reader reading order always match the rendered list without an idle reorder delay.
    const assignments: Array<{ slotId: number; key: React.Key }> = new Array(mounted.length);
    flatSlotAssignments = assignments;
    content = (
      <div className="request-list-spacer" style={{ height: win.totalHeight }}>
        {mounted.map((item, offset) => {
          const key = getItemKey(item);
          let slotId = pool.byItem.get(key);
          if (slotId === undefined) {
            slotId = pool.free.length > 0 ? pool.free.pop()! : pool.nextId++;
            pool.byItem.set(key, slotId);
          }
          const rowTop = win.offsets[win.startIndex + offset] ?? 0;
          tops.set(key, rowTop);
          assignments[offset] = { slotId, key };
          return (
            <div
              key={`slot-${slotId}`}
              ref={getSlotRef(slotId)}
              className={itemClassName(key)}
              style={{ transform: `translateY(${rowTop}px)` }}
            >
              {renderItem(item)}
            </div>
          );
        })}
      </div>
    );
  }

  // Keep itemKey <-> DOM element lookup maps synchronized with recycled flat slots before
  // ResizeObserver callbacks or arrival-glide animations read them. When a slot receives a new
  // item whose expected height differs from the slot's last observed box height (e.g. consecutive
  // 120px stacked rows when the default estimate is 96px), restart ResizeObserver on that node so
  // the replacement item is measured even when the DOM box dimensions did not change.
  React.useLayoutEffect(() => {
    if (!flatSlotAssignments) return;
    const activeEl = typeof document !== 'undefined' ? document.activeElement : null;
    const observer = itemObserverRef.current;
    rowElementsRef.current.clear();
    for (let i = 0; i < flatSlotAssignments.length; i += 1) {
      const { slotId, key } = flatSlotAssignments[i];
      const node = slotElementsRef.current.get(slotId);
      if (!node) continue;
      const prevMeta = elementKeyMapRef.current.get(node);
      const isRecycledToNewItem = prevMeta !== undefined && prevMeta.kind === 'row' && prevMeta.key !== key;
      if (isRecycledToNewItem) {
        if (activeEl && node.contains(activeEl)) {
          (activeEl as HTMLElement).blur?.();
        }
        const pendingAnimations = arrivalAnimationsRef.current.get(node);
        if (pendingAnimations) {
          arrivalAnimationsRef.current.delete(node);
          for (const animation of pendingAnimations) {
            animation.cancel?.();
          }
        }
      }
      elementKeyMapRef.current.set(node, { kind: 'row', key });
      rowElementsRef.current.set(key, node);
      if (isRecycledToNewItem && observer) {
        const lastObservedHeight = slotObservedHeightRef.current.get(node);
        const nextExpectedHeight = rowHeightsRef.current.get(key) ?? defaultRowHeightRef.current;
        if (lastObservedHeight !== undefined && Math.abs(lastObservedHeight - nextExpectedHeight) >= 1) {
          slotObservedHeightRef.current.delete(node);
          observer.unobserve(node);
          observer.observe(node);
        }
      }
    }
  });

  React.useLayoutEffect(() => {
    renderedSignatureRef.current = nextRenderedSignature;
    const anchorDelta = pendingAnchorDeltaRef.current;
    if (anchorDelta !== 0) {
      pendingAnchorDeltaRef.current = 0;
      const viewport = viewportRef.current;
      if (viewport) {
        viewport.scrollTop = Math.max(0, viewport.scrollTop + anchorDelta);
        scrollTopRef.current = viewport.scrollTop;
      }
    }
    if (lastThumbScrollHeightRef.current !== totalScrollHeight) {
      lastThumbScrollHeightRef.current = totalScrollHeight;
      drawThumbRef.current?.();
    }
  }, [items.length, nextRenderedSignature, totalScrollHeight]);

  // A record that lands while the reader follows the live edge is carried in rather than cut in:
  // the rows already drawn glide from where they stood to the place the arrival pushed them to,
  // and the arrival fades in at the head of that move. The glide is a transform added on top of
  // each row's own placement, so it runs on the compositor, never re-renders a row, and a second
  // arrival mid-glide composes with the first instead of restarting it.
  const drawnRef = React.useRef<{ items: readonly T[]; tops: ReadonlyMap<React.Key, number> | null } | null>(null);
  React.useLayoutEffect(() => {
    const previous = drawnRef.current;
    if (previous?.tops && drawnTops && previous.items !== items) {
      const previousKeys = new Set(previous.items.map(getItemKey));
      // An arrival is first drawn at an estimated height. Measuring it here, before the frame is
      // painted, and drawing again at once puts the rows it pushes where they really go, rather
      // than a frame later and mid-glide; the corrected draw is planned against the same previous one.
      let isRemeasured = false;
      for (const key of drawnTops.keys()) {
        if (previousKeys.has(key)) continue;
        const height = rowElementsRef.current.get(key)?.offsetHeight ?? 0;
        if (height > 0 && Math.abs(height - getRowHeightByKey(key)) >= 1) {
          rowHeightsRef.current.set(key, height);
          isRemeasured = true;
        }
      }
      if (isRemeasured) {
        layoutVersionRef.current += 1;
        scrollBandRef.current = null;
        precomputedWinRef.current = null;
        setRenderTick((tick) => tick + 1);
        return;
      }
      const viewport = viewportRef.current;
      // Rows are mounted only an overscan past the viewport, so a longer glide would start with the
      // bottom of the viewport empty.
      const maxTravel = Math.min(viewport?.clientHeight ?? 0, overscanPx);
      const moves = viewport && !isMotionReduced()
        ? planArrivalGlide({ previousKeys, previousTops: previous.tops, drawnTops, maxTravel })
        : null;
      const trackArrivalAnimation = (element: Element, animation: Animation | undefined) => {
        if (!animation) return;
        let active = arrivalAnimationsRef.current.get(element);
        if (!active) {
          active = new Set();
          arrivalAnimationsRef.current.set(element, active);
        }
        active.add(animation);
        const cleanup = () => {
          const current = arrivalAnimationsRef.current.get(element);
          if (!current) return;
          current.delete(animation);
          if (current.size === 0) arrivalAnimationsRef.current.delete(element);
        };
        if (typeof animation.addEventListener === 'function') {
          animation.addEventListener('finish', cleanup, { once: true });
          animation.addEventListener('cancel', cleanup, { once: true });
        } else {
          animation.onfinish = cleanup;
          animation.oncancel = cleanup;
        }
      };
      for (const move of moves ?? []) {
        const element = rowElementsRef.current.get(move.key);
        if (typeof element?.animate !== 'function') continue;
        if (move.from !== 0) {
          trackArrivalAnimation(
            element,
            element.animate(
              [{ transform: `translateY(${move.from}px)` }, { transform: 'translateY(0)' }],
              { duration: MOTION_ARRIVAL.duration, easing: MOTION_ARRIVAL.easing, composite: 'add' },
            ),
          );
        }
        if (move.isArrival) {
          trackArrivalAnimation(
            element,
            element.animate([{ opacity: 0 }, { opacity: 1 }], { duration: MOTION_ARRIVAL.duration, easing: MOTION_ARRIVAL.easing }),
          );
        }
      }
    }
    drawnRef.current = { items, tops: drawnTops };
  });

  return (
    <div ref={rootRef} className="request-virtual-root">
      <div
        ref={viewportRef}
        className="request-list"
        onScroll={handleViewportScroll}
      >
        {content}
        <div ref={tailRef} className="request-list-tail" aria-hidden="true" />
      </div>
      <div ref={trackRef} className="request-scroll-track" aria-hidden="true" hidden>
        <div ref={thumbRef} className="request-scroll-thumb" />
      </div>
    </div>
  );
}

export const RequestVirtualList = React.forwardRef(RequestVirtualListInner) as <T>(
  props: RequestVirtualListProps<T> & { ref?: React.Ref<RequestListHandle> },
) => React.ReactElement;
