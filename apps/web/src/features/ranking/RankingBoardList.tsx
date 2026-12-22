import React from 'react';
import { flushSync } from 'react-dom';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Spinner } from '@/shared/components/ui/spinner';
import { Tag } from '../../shared/components/common/Tag';
import { RightOutlined } from '../../shared/components/icons';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import { sharedResizeObserverHub } from '../../shared/performance/resizeObserverHub';
import {
  RANKING_PAGE_SIZE,
  RANKING_VIRTUALIZE_THRESHOLD,
  RANKING_VIRTUAL_OVERSCAN_ROWS,
  RANKING_VIRTUAL_STRIDE_ROWS,
  computeRankingVirtualWindow,
  createRankingMetricRatioFn,
  isRankingScrollInsideBand,
  type RankingBoard,
  type RankingLeaderboardEntry,
  type RankingVirtualBand,
} from '../../shared/types/ranking';
import { RankingAvatar } from './RankingAvatar';
import { RankingClientList } from './rankingClients';
import { useRankingFormat, type RankingReading } from './useRankingFormat';
import styles from './RankingPage.module.css';

export const BOARD_LABEL_KEYS: Record<RankingBoard, MessageKey> = {
  cost: 'ranking.boards.cost',
  usage: 'ranking.boards.usage',
  cache: 'ranking.boards.cache',
  success: 'ranking.boards.success',
  ttft: 'ranking.boards.ttft',
};

export const BOARD_FORMULA_KEYS: Record<RankingBoard, MessageKey> = {
  cost: 'ranking.boards.formula_cost',
  usage: 'ranking.boards.formula_usage',
  cache: 'ranking.boards.formula_cache',
  success: 'ranking.boards.formula_success',
  ttft: 'ranking.boards.formula_ttft',
};

export const BOARD_METRIC_KEYS: Record<RankingBoard, MessageKey> = {
  cost: 'ranking.boards.cost_metric',
  usage: 'ranking.boards.usage_metric',
  cache: 'ranking.boards.cache_metric',
  success: 'ranking.boards.success_metric',
  ttft: 'ranking.boards.ttft_metric',
};

const ROW_HEIGHT_DESKTOP = 44;
const ROW_HEIGHT_PHONE = 48;
/**
 * How long after the last scroll event row hover styles stay quiet and slot DOM order stays
 * pinned (long enough not to flicker off between slow frames on throttled CPUs).
 */
const SCROLL_IDLE_MS = 250;
const FLASH_DURATION_MS = 1600;
const INITIAL_VIEWPORT_HEIGHT = 600;
/** Prefetch distance below the fold so scrolling into the next 50 standings feels seamless. */
const INFINITE_SCROLL_ROOT_MARGIN = '320px 0px';
const INFINITE_SCROLL_THRESHOLD_PX = 360;

/** A podium place (1 to 3) styles the row in its medal; every other standing has none. */
function podiumOf(entry: RankingLeaderboardEntry): number | undefined {
  return entry.rank <= 3 ? entry.rank : undefined;
}

/**
 * Finds the nearest scrollable ancestor without forcing style recalculations on known console
 * scroll containers (`[data-modal-scroll]` inside AppModal or `[data-scroll-root]` on AppLayout).
 */
function findScrollContainer(el: HTMLElement | null): HTMLElement | null {
  const known = el?.closest<HTMLElement>('[data-modal-scroll], [data-scroll-root]');
  if (known) return known;
  let node = el?.parentElement ?? null;
  while (node) {
    const overflowY = window.getComputedStyle(node).overflowY;
    if ((overflowY === 'auto' || overflowY === 'scroll') && node !== document.documentElement && node !== document.body) {
      return node;
    }
    node = node.parentElement;
  }
  return document.querySelector<HTMLElement>('[data-scroll-root]') ?? (document.scrollingElement as HTMLElement | null);
}

function measureScrollMargin(el: HTMLElement, scroller: HTMLElement, fallback = 0): number {
  const elRect = el.getBoundingClientRect();
  const scrollerRect = scroller.getBoundingClientRect();
  // Unlaid-out elements (hidden containers or jsdom without a layout engine) report an all-zero
  // rect whose `top` never shifts with `scrollTop`, so adding `scrollTop` would corrupt the margin.
  if (
    (elRect.width === 0 && elRect.height === 0)
    || (scrollerRect.width === 0 && scrollerRect.height === 0)
  ) {
    return fallback;
  }
  return Math.max(0, Math.round(elRect.top - scrollerRect.top + scroller.scrollTop));
}

function readViewportHeight(scroller: HTMLElement | null): number {
  if (!scroller) return INITIAL_VIEWPORT_HEIGHT;
  if (scroller === document.documentElement || scroller === document.body) {
    return window.innerHeight > 0 ? window.innerHeight : INITIAL_VIEWPORT_HEIGHT;
  }
  return scroller.clientHeight > 0 ? scroller.clientHeight : INITIAL_VIEWPORT_HEIGHT;
}

type RankingFormatFn = ReturnType<typeof useRankingFormat>;
type RatioFn = (entryMetric: string | null | undefined) => number;

interface RankingRowProps {
  entry: RankingLeaderboardEntry;
  board: RankingBoard;
  format: RankingFormatFn;
  ratioOf: RatioFn;
  isSelf: boolean;
  youTag: string;
  onOpenSeat?: (entry: RankingLeaderboardEntry) => void;
  rowRef?: React.Ref<HTMLDivElement>;
  /** Primitive positioning props keep `React.memo` shallow equality intact across scroll updates. */
  topPx?: number;
  rowHeight?: number;
  isFirstVirtual?: boolean;
  isAfterSelfVirtual?: boolean;
}

/**
 * One standing, drawn on the list's grid: the place, the seat, and its one reading with the bar
 * inside the row, so the list reads as a bar chart. Memoized with flat primitive props and hoisted
 * formatting helpers so scrolling, expanding, or drawer toggles never re-render unchanged rows.
 */
const RankingRow = React.memo<RankingRowProps>(function RankingRow({
  entry,
  board,
  format,
  ratioOf,
  isSelf,
  youTag,
  onOpenSeat,
  rowRef,
  topPx,
  rowHeight,
  isFirstVirtual,
  isAfterSelfVirtual,
}) {
  const reading: RankingReading = format(board, entry.metric);
  const ratio = ratioOf(entry.metric);
  const rowStyle = React.useMemo<React.CSSProperties | undefined>(
    () => (topPx !== undefined && rowHeight !== undefined
      ? { height: `${rowHeight}px`, transform: `translateY(${topPx}px)` }
      : undefined),
    [rowHeight, topPx],
  );
  const name = (
    <span className={styles['who-name']} data-tip={entry.display_name} data-tip-overflow="">{entry.display_name}</span>
  );

  return (
    <div
      ref={rowRef}
      role="row"
      className={styles['row']}
      style={rowStyle}
      data-ranking-client={entry.client_id}
      data-podium={podiumOf(entry)}
      data-self={isSelf ? 'true' : undefined}
      data-opens={onOpenSeat ? 'true' : undefined}
      data-first={isFirstVirtual ? 'true' : undefined}
      data-after-self={isAfterSelfVirtual ? 'true' : undefined}
      onClick={onOpenSeat ? () => onOpenSeat(entry) : undefined}
    >
      <span role="cell" className={styles['rank']} data-medal={entry.rank <= 3 ? entry.rank : undefined}>
        {entry.rank}
      </span>
      <span role="cell" className={styles['who']}>
        <RankingAvatar avatarUrl={entry.avatar_url} avatarId={entry.avatar_id} name={entry.display_name} size={24} />
        <span className={styles['who-text']}>
          {/* The reader's tag rides the name's own line, so a phone's second line of facts never pulls it adrift. */}
          <span className={styles['who-line']}>
            {onOpenSeat ? (
              <button type="button" className={styles['who-open']} aria-haspopup="dialog">{name}</button>
            ) : name}
            <RankingClientList slugs={entry.reporting_clients} className={styles['who-clients']} />
            {isSelf && <Tag tone="accent" size="small">{youTag}</Tag>}
          </span>
        </span>
      </span>
      <span role="cell" className={styles['metric']}>
        <span className={`rtl-mirror ${styles['bar']}`} aria-hidden="true">
          <span style={{ transform: `scaleX(${ratio})` }} />
        </span>
        <span className={`${styles['metric-value']} glyph-label`} data-tip={reading.tip}>{reading.shown}</span>
        {onOpenSeat && <RightOutlined className={`rtl-mirror ${styles['row-cue']}`} aria-hidden="true" />}
      </span>
    </div>
  );
});

interface VirtualizedRowsHandle {
  scrollToIndex: (index: number, behavior: 'auto' | 'smooth') => void;
  syncScroll: (scrollTop: number) => void;
  setScrollActive: (isActive: boolean) => void;
  isNearBottom: (scrollTop: number, thresholdPx: number) => boolean;
}

interface VirtualizedRowsProps {
  entries: readonly RankingLeaderboardEntry[];
  board: RankingBoard;
  format: RankingFormatFn;
  ratioOf: RatioFn;
  myClientId?: string;
  youTag: string;
  onOpenSeat?: (entry: RankingLeaderboardEntry) => void;
  onSelfRowMounted?: (node: HTMLDivElement) => void;
  isPhone: boolean;
  isSearching: boolean;
  rowsRef: React.RefObject<HTMLDivElement | null>;
  virtualRef: React.Ref<VirtualizedRowsHandle>;
}

/**
 * Stride-quantized, slot-recycled fixed-height virtualizer for leaderboard rows.
 *
 * Unlike per-pixel `flushSync` virtualization, scrolling within a 352px stride band performs O(1)
 * math with zero React renders or DOM writes, and crossing a stride boundary recycles departing
 * row DOM slots in place while `React.memo(RankingRow)` bails out on every surviving row. Visual
 * top-to-bottom DOM order is restored synchronously on Tab navigation or once scrolling settles.
 */
const VirtualizedRankingRows: React.FC<VirtualizedRowsProps> = ({
  entries,
  board,
  format,
  ratioOf,
  myClientId,
  youTag,
  onOpenSeat,
  onSelfRowMounted,
  isPhone,
  isSearching,
  rowsRef,
  virtualRef,
}) => {
  const rowHeight = isPhone ? ROW_HEIGHT_PHONE : ROW_HEIGHT_DESKTOP;
  const scrollerRef = React.useRef<HTMLElement | null>(null);
  const scrollTopRef = React.useRef(0);
  const scrollMarginRef = React.useRef(0);
  const viewportHeightRef = React.useRef(INITIAL_VIEWPORT_HEIGHT);
  const countRef = React.useRef(entries.length);
  const rowHeightRef = React.useRef(rowHeight);

  const bandRef = React.useRef<RankingVirtualBand | null>(null);
  const renderedRangeRef = React.useRef<{ start: number; end: number }>({ start: 0, end: -1 });
  const precomputedWindowRef = React.useRef<{
    count: number;
    rowHeight: number;
    scrollTop: number;
    scrollMargin: number;
    viewportHeight: number;
    win: ReturnType<typeof computeRankingVirtualWindow>;
  } | null>(null);

  // Free-list DOM slot pool: surviving rows keep their exact slot & DOM subtree while entering
  // rows reuse freed slots from departing rows instead of destroying/creating ~18 DOM nodes each.
  const slotPoolRef = React.useRef<{ byItem: Map<string, number>; free: number[]; nextId: number }>({
    byItem: new Map(),
    free: [],
    nextId: 0,
  });
  const slotElementsRef = React.useRef<Map<number, HTMLDivElement>>(new Map());
  const slotRefCallbacksRef = React.useRef<Map<number, React.RefCallback<HTMLDivElement>>>(new Map());
  const slotAssignedClientRef = React.useRef<WeakMap<HTMLDivElement, string>>(new WeakMap());
  const isScrollActiveRef = React.useRef(false);
  const hasOutOfOrderSlotsRef = React.useRef(false);
  const keyboardRestoreCleanupRef = React.useRef<(() => void) | null>(null);

  const [, setWindowTick] = React.useState(0);

  const detachKeyboardRestore = React.useCallback(() => {
    keyboardRestoreCleanupRef.current?.();
    keyboardRestoreCleanupRef.current = null;
  }, []);

  const attachKeyboardRestore = React.useCallback(() => {
    if (keyboardRestoreCleanupRef.current || typeof document === 'undefined') return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Tab' || !hasOutOfOrderSlotsRef.current) return;
      // Restore visual top-to-bottom DOM order synchronously before the browser resolves the next
      // sequential Tab target so keyboard focus never jumps out of rank order mid-scroll.
      isScrollActiveRef.current = false;
      flushSync(() => setWindowTick((tick) => tick + 1));
    };
    document.addEventListener('keydown', onKeyDown, true);
    keyboardRestoreCleanupRef.current = () => {
      document.removeEventListener('keydown', onKeyDown, true);
    };
  }, []);

  React.useEffect(() => detachKeyboardRestore, [detachKeyboardRestore]);

  const syncWindowIfChanged = React.useCallback((nextScrollTop = scrollTopRef.current) => {
    scrollTopRef.current = nextScrollTop;
    const count = countRef.current;
    const currentRowHeight = rowHeightRef.current;
    const scrollMargin = scrollMarginRef.current;
    const viewportHeight = viewportHeightRef.current;
    if (
      isRankingScrollInsideBand(bandRef.current, {
        count,
        rowHeight: currentRowHeight,
        scrollTop: nextScrollTop,
        scrollMargin,
        viewportHeight,
        overscanRows: RANKING_VIRTUAL_OVERSCAN_ROWS,
        strideRows: RANKING_VIRTUAL_STRIDE_ROWS,
      })
    ) {
      return;
    }
    const win = computeRankingVirtualWindow({
      count,
      rowHeight: currentRowHeight,
      scrollTop: nextScrollTop,
      scrollMargin,
      viewportHeight,
      overscanRows: RANKING_VIRTUAL_OVERSCAN_ROWS,
      strideRows: RANKING_VIRTUAL_STRIDE_ROWS,
    });
    bandRef.current = win.band;
    const prev = renderedRangeRef.current;
    if (prev.start !== win.startIndex || prev.end !== win.endIndex) {
      renderedRangeRef.current = { start: win.startIndex, end: win.endIndex };
      precomputedWindowRef.current = {
        count,
        rowHeight: currentRowHeight,
        scrollTop: nextScrollTop,
        scrollMargin,
        viewportHeight,
        win,
      };
      setWindowTick((tick) => tick + 1);
    }
  }, []);

  const refreshMarginAndViewport = React.useCallback(() => {
    const el = rowsRef.current;
    const scroller = scrollerRef.current?.isConnected ? scrollerRef.current : findScrollContainer(el);
    scrollerRef.current = scroller;
    if (!el || !scroller) return;
    viewportHeightRef.current = readViewportHeight(scroller);
    scrollMarginRef.current = measureScrollMargin(el, scroller, scrollMarginRef.current);
    syncWindowIfChanged(scroller.scrollTop);
  }, [rowsRef, syncWindowIfChanged]);

  React.useImperativeHandle(virtualRef, () => ({
    scrollToIndex: (index: number, behavior: 'auto' | 'smooth') => {
      const el = rowsRef.current;
      const scroller = scrollerRef.current?.isConnected ? scrollerRef.current : findScrollContainer(el);
      scrollerRef.current = scroller;
      if (!el || !scroller) return;
      const viewportHeight = readViewportHeight(scroller);
      viewportHeightRef.current = viewportHeight;
      const margin = measureScrollMargin(el, scroller, scrollMarginRef.current);
      scrollMarginRef.current = margin;
      const currentRowHeight = rowHeightRef.current;
      const clampedIndex = Math.max(0, Math.min(countRef.current - 1, index));
      const rowTop = margin + clampedIndex * currentRowHeight;
      const maxScroll = Math.max(0, scroller.scrollHeight - viewportHeight);
      const target = Math.max(0, Math.min(maxScroll, Math.round(rowTop - (viewportHeight - currentRowHeight) / 2)));
      const hasScrollTo = typeof scroller.scrollTo === 'function';
      if (hasScrollTo) {
        scroller.scrollTo({ top: target, behavior });
      } else {
        scroller.scrollTop = target;
      }
      // Sync synchronously when jumping instantly (or already at destination / jsdom); for smooth
      // scroll let the scroll frames mount the destination row right as it enters the viewport.
      if (behavior === 'auto' || !hasScrollTo || Math.abs(target - scroller.scrollTop) <= 1) {
        syncWindowIfChanged(target);
      }
    },
    syncScroll: (scrollTop: number) => {
      syncWindowIfChanged(scrollTop);
    },
    setScrollActive: (isActive: boolean) => {
      const wasActive = isScrollActiveRef.current;
      isScrollActiveRef.current = isActive;
      if (!wasActive && isActive) {
        attachKeyboardRestore();
        // Refresh scrollMargin once on scroll start while layout is clean so late notices or
        // banners mounted above the board never leave scrollMargin stale.
        const el = rowsRef.current;
        const scroller = scrollerRef.current?.isConnected ? scrollerRef.current : findScrollContainer(el);
        scrollerRef.current = scroller;
        if (el && scroller) {
          viewportHeightRef.current = readViewportHeight(scroller);
          scrollMarginRef.current = measureScrollMargin(el, scroller, scrollMarginRef.current);
        }
      } else if (!isActive) {
        if (wasActive && hasOutOfOrderSlotsRef.current) {
          // Keep the Tab restore listener and `hasOutOfOrderSlotsRef` armed until the deferred
          // transition actually commits visual DOM order in `useLayoutEffect`.
          React.startTransition(() => setWindowTick((tick) => tick + 1));
        } else if (!hasOutOfOrderSlotsRef.current) {
          detachKeyboardRestore();
        }
      }
    },
    isNearBottom: (scrollTop: number, thresholdPx: number) => {
      const totalHeight = countRef.current * rowHeightRef.current;
      return scrollTop + viewportHeightRef.current >= scrollMarginRef.current + totalHeight - thresholdPx;
    },
  }), [attachKeyboardRestore, detachKeyboardRestore, rowsRef, syncWindowIfChanged]);

  const getSlotRef = (slotId: number): React.RefCallback<HTMLDivElement> => {
    let cb = slotRefCallbacksRef.current.get(slotId);
    if (!cb) {
      cb = (node: HTMLDivElement | null) => {
        if (node) {
          slotElementsRef.current.set(slotId, node);
        } else {
          slotElementsRef.current.delete(slotId);
          slotRefCallbacksRef.current.delete(slotId);
        }
      };
      slotRefCallbacksRef.current.set(slotId, cb);
    }
    return cb;
  };

  const pre = precomputedWindowRef.current;
  const win = (
    pre
    && pre.count === entries.length
    && pre.rowHeight === rowHeight
    && pre.scrollTop === scrollTopRef.current
    && pre.scrollMargin === scrollMarginRef.current
    && pre.viewportHeight === viewportHeightRef.current
  )
    ? pre.win
    : computeRankingVirtualWindow({
        count: entries.length,
        rowHeight,
        scrollTop: scrollTopRef.current,
        scrollMargin: scrollMarginRef.current,
        viewportHeight: viewportHeightRef.current,
        overscanRows: RANKING_VIRTUAL_OVERSCAN_ROWS,
        strideRows: RANKING_VIRTUAL_STRIDE_ROWS,
      });

  const mountedCount = win.endIndex >= win.startIndex ? win.endIndex - win.startIndex + 1 : 0;
  const pool = slotPoolRef.current;
  const mountedIds = new Set<string>();
  for (let i = 0; i < mountedCount; i += 1) {
    mountedIds.add(entries[win.startIndex + i]!.client_id);
  }
  for (const [prevId, slotId] of pool.byItem) {
    if (!mountedIds.has(prevId)) {
      pool.byItem.delete(prevId);
      pool.free.push(slotId);
    }
  }

  // Assign recycled slots for the active window. While actively scrolling, emit slots in stable
  // `slotId` order so React updates recycled rows in place without `insertBefore` DOM moves
  // (which detach/reattach whole subtrees in Blink's layout tree). At rest (initial mount and
  // once scroll settles), emit in visual top-to-bottom order for Tab and screen-reader order.
  const assignments: Array<{ slotId: number; index: number; clientId: string; isSelf: boolean }> = new Array(mountedCount);
  for (let i = 0; i < mountedCount; i += 1) {
    const index = win.startIndex + i;
    const entry = entries[index]!;
    let slotId = pool.byItem.get(entry.client_id);
    if (slotId === undefined) {
      slotId = pool.free.length > 0 ? pool.free.pop()! : pool.nextId++;
      pool.byItem.set(entry.client_id, slotId);
    }
    assignments[i] = {
      slotId,
      index,
      clientId: entry.client_id,
      isSelf: Boolean(myClientId && entry.client_id === myClientId),
    };
  }

  let isVisualOrderMonotonic = true;
  for (let i = 1; i < assignments.length; i += 1) {
    if (assignments[i]!.slotId < assignments[i - 1]!.slotId) {
      isVisualOrderMonotonic = false;
      break;
    }
  }
  const isOutOfOrder = isScrollActiveRef.current && !isVisualOrderMonotonic;
  if (isOutOfOrder) {
    assignments.sort((a, b) => a.slotId - b.slotId);
  }

  const renderedRows: React.ReactNode[] = new Array(mountedCount);
  for (let i = 0; i < mountedCount; i += 1) {
    const { slotId, index, isSelf } = assignments[i]!;
    const entry = entries[index]!;
    const prev = index > 0 ? entries[index - 1] : undefined;
    const isAfterSelf = Boolean(myClientId && prev && prev.client_id === myClientId);
    renderedRows[i] = (
      <RankingRow
        key={`slot-${slotId}`}
        entry={entry}
        board={board}
        format={format}
        ratioOf={ratioOf}
        isSelf={isSelf}
        youTag={youTag}
        onOpenSeat={onOpenSeat}
        rowRef={getSlotRef(slotId)}
        topPx={index * rowHeight}
        rowHeight={rowHeight}
        isFirstVirtual={index === 0}
        isAfterSelfVirtual={isAfterSelf}
      />
    );
  }

  // Commit window tracking refs and out-of-order state only after React commits this render,
  // detach the Tab restore listener once visual DOM order is committed at rest, clear transient
  // focus or locate-flash attributes if a DOM slot was recycled to another seat, and deliver any
  // pending locateSelf flash once the self row mounts.
  React.useLayoutEffect(() => {
    countRef.current = entries.length;
    rowHeightRef.current = rowHeight;
    precomputedWindowRef.current = null;
    bandRef.current = win.band;
    renderedRangeRef.current = { start: win.startIndex, end: win.endIndex };
    hasOutOfOrderSlotsRef.current = isOutOfOrder;
    if (!isOutOfOrder && !isScrollActiveRef.current) {
      detachKeyboardRestore();
    }

    const activeEl = typeof document !== 'undefined' ? document.activeElement : null;
    for (let i = 0; i < assignments.length; i += 1) {
      const { slotId, clientId, isSelf } = assignments[i]!;
      const node = slotElementsRef.current.get(slotId);
      if (!node) continue;
      const prevClientId = slotAssignedClientRef.current.get(node);
      if (prevClientId !== undefined && prevClientId !== clientId) {
        if (activeEl && node.contains(activeEl)) {
          (activeEl as HTMLElement).blur?.();
        }
        if (node.dataset.flash) delete node.dataset.flash;
      }
      slotAssignedClientRef.current.set(node, clientId);
      if (isSelf) onSelfRowMounted?.(node);
    }
  });

  // Measure initial scrollMargin & viewport height on mount / layout-mode switch, and watch only
  // the scroll container's box via the shared ResizeObserver hub (never watching `rowsRef` or its
  // parents whose height grows on every infinite-scroll page append). Declared after the commit
  // ref sync above so `countRef` and `rowHeightRef` are always fresh before re-measuring.
  React.useLayoutEffect(() => {
    const el = rowsRef.current;
    const scroller = findScrollContainer(el);
    scrollerRef.current = scroller;
    if (!el || !scroller) return undefined;
    refreshMarginAndViewport();

    if (scroller === document.documentElement || scroller === document.body) {
      const onResize = () => refreshMarginAndViewport();
      window.addEventListener('resize', onResize, { passive: true });
      return () => window.removeEventListener('resize', onResize);
    }
    return sharedResizeObserverHub.observe(
      scroller,
      (size) => {
        if (size.height > 0) viewportHeightRef.current = size.height;
        const currentEl = rowsRef.current;
        if (currentEl) {
          scrollMarginRef.current = measureScrollMargin(currentEl, scroller, scrollMarginRef.current);
        }
        syncWindowIfChanged(scroller.scrollTop);
      },
      { freezeOnTransition: false, epsilonPx: 1 },
    );
  }, [isPhone, isSearching, refreshMarginAndViewport, rowsRef, syncWindowIfChanged]);

  return (
    <div
      ref={rowsRef}
      role="rowgroup"
      className={cn(styles['rows'], styles['rows-virtual'])}
      style={{ height: `${win.totalHeight}px` }}
    >
      {renderedRows}
    </div>
  );
};

export interface RankingBoardListHandle {
  locateSelf: () => void;
}

export interface RankingBoardListProps {
  board: RankingBoard;
  /** Opens a standing's seat; without it the rows are read only. */
  onOpenSeat?: (entry: RankingLeaderboardEntry) => void;
  /** The standings drawn, after the search. */
  entries: readonly RankingLeaderboardEntry[];
  /** Total entries on the board (may exceed `entries.length` while pages load incrementally). */
  totalEntries?: number;
  /** True when the server still has additional pages beyond `entries.length`. */
  hasMorePages?: boolean;
  /** True while the next page of standings is loading. */
  isLoadingMore?: boolean;
  /** True when fetching the next page failed so the footer offers an explicit retry. */
  isLoadMoreError?: boolean;
  /** True while a foreground/background refresh is settling so appends pause and resume cleanly. */
  isRefreshing?: boolean;
  /** Invoked when infinite scroll nears the bottom and needs the next page from the server. */
  onLoadMore?: () => void;
  /** Whether this instance's seat is among the board's published standings, searched or not. */
  isSelfListed: boolean;
  /** Whether entries are currently narrowed by a search query. */
  isSearching?: boolean;
  leaderMetric?: string;
  myClientId?: string;
  myEntry: RankingLeaderboardEntry | null;
  emptyText: string;
  /** Resets the rendered slice back to the initial top 50 whenever this key changes. */
  resetKey?: string;
  /** Imperative handle for locating and flashing the reader's own standing row. */
  listRef?: React.Ref<RankingBoardListHandle>;
}

/**
 * The leaderboard: one grid of standings starting with the top 50, lazily loading additional pages
 * via infinite scroll as the reader approaches the bottom, and switching to windowed virtualization
 * past 80 rows. The reader's own row is lit where it stands; when outside the currently visible
 * rows (or outside the published standings) while browsing, it follows the list so it remains
 * immediately reachable.
 */
export const RankingBoardList: React.FC<RankingBoardListProps> = React.memo(({
  board,
  onOpenSeat,
  entries,
  totalEntries,
  hasMorePages = false,
  isLoadingMore = false,
  isLoadMoreError = false,
  isRefreshing = false,
  onLoadMore,
  isSelfListed,
  isSearching = false,
  leaderMetric,
  myClientId,
  myEntry,
  emptyText,
  resetKey = '',
  listRef,
}) => {
  const { t } = useI18n();
  const format = useRankingFormat();
  const isPhone = useIsPhoneViewport();

  // Client-side progressive reveal cap: starts at top 50 even when all entries are already cached
  // in memory (e.g., full search/drawer cache or static demo export), growing in 50-row chunks as
  // the user scrolls down so initial mount stays fast and bounded.
  const [limitState, setLimitState] = React.useState<{ key: string; count: number }>({
    key: resetKey,
    count: RANKING_PAGE_SIZE,
  });
  const visibleLimit = limitState.key === resetKey ? limitState.count : RANKING_PAGE_SIZE;

  const loadedCount = entries.length;
  const totalCount = Math.max(loadedCount, totalEntries ?? loadedCount);
  const shownCount = Math.min(visibleLimit, loadedCount);
  const visibleEntries = React.useMemo(
    () => (shownCount < loadedCount ? entries.slice(0, shownCount) : entries),
    [entries, loadedCount, shownCount],
  );
  const hasMoreClientRows = shownCount < loadedCount;
  const hasMoreRemotePages = Boolean(hasMorePages && onLoadMore);
  const hasMore = hasMoreClientRows || hasMoreRemotePages || totalCount > shownCount;
  // Virtualize from the first page whenever the board itself exceeds the threshold so loading page 2
  // grows the existing virtual rowgroup in place without unmounting the DOM or disturbing scrollTop.
  const isVirtualized = totalCount > RANKING_VIRTUALIZE_THRESHOLD || visibleEntries.length > RANKING_VIRTUALIZE_THRESHOLD;

  const loadMoreLockRef = React.useRef(false);
  React.useEffect(() => {
    if (!isLoadingMore && !isRefreshing) loadMoreLockRef.current = false;
  }, [isLoadingMore, isRefreshing, shownCount, loadedCount]);

  const requestMore = React.useCallback(() => {
    if (isLoadingMore || isLoadMoreError || isRefreshing || loadMoreLockRef.current) return;
    if (hasMoreClientRows) {
      const nextLimit = visibleLimit + RANKING_PAGE_SIZE;
      setLimitState({ key: resetKey, count: nextLimit });
      // Prefetch the next remote page once the client buffer runs down to its last page.
      if (nextLimit >= loadedCount && hasMoreRemotePages) {
        loadMoreLockRef.current = true;
        onLoadMore?.();
      }
      return;
    }
    if (hasMoreRemotePages) {
      loadMoreLockRef.current = true;
      setLimitState({ key: resetKey, count: Math.max(visibleLimit, loadedCount) + RANKING_PAGE_SIZE });
      onLoadMore?.();
    }
  }, [
    hasMoreClientRows,
    hasMoreRemotePages,
    isLoadMoreError,
    isLoadingMore,
    isRefreshing,
    loadedCount,
    onLoadMore,
    resetKey,
    visibleLimit,
  ]);

  const handleRetryLoadMore = React.useCallback(() => {
    if (isLoadingMore || isRefreshing) return;
    loadMoreLockRef.current = true;
    setLimitState({ key: resetKey, count: Math.max(visibleLimit, loadedCount) + RANKING_PAGE_SIZE });
    onLoadMore?.();
  }, [isLoadingMore, isRefreshing, loadedCount, onLoadMore, resetKey, visibleLimit]);

  const selfVisibleIndex = React.useMemo(() => {
    if (!myClientId) return -1;
    // Fast O(1) check at the seat's own 1-based rank before scanning.
    if (myEntry && myEntry.rank >= 1 && myEntry.rank <= visibleEntries.length) {
      if (visibleEntries[myEntry.rank - 1]?.client_id === myClientId) return myEntry.rank - 1;
    }
    return visibleEntries.findIndex((entry) => entry.client_id === myClientId);
  }, [myClientId, myEntry, visibleEntries]);

  // Show the detached self row when the seat is outside published standings, or when browsing a
  // truncated top-N view where the seat ranks beyond the currently displayed slice.
  const showDetachedSelf = Boolean(myEntry && (!isSelfListed || (!isSearching && selfVisibleIndex === -1)));

  const ratioOf = React.useMemo(() => createRankingMetricRatioFn(board, leaderMetric), [board, leaderMetric]);
  const metricLabel = t(BOARD_METRIC_KEYS[board]);
  const youTag = t('ranking.table.you_tag');

  const boardRef = React.useRef<HTMLDivElement>(null);
  const rowsRef = React.useRef<HTMLDivElement>(null);
  const sentinelRef = React.useRef<HTMLDivElement>(null);
  const virtualRef = React.useRef<VirtualizedRowsHandle>(null);
  const flashTimerRef = React.useRef<number | undefined>(undefined);
  const flashRafRef = React.useRef<number | undefined>(undefined);
  const pendingHighlightClientIdRef = React.useRef<string | null>(null);
  const requestMoreRef = React.useRef(requestMore);
  const pagingStateRef = React.useRef({
    hasMore,
    isLoadingMore,
    isLoadMoreError,
    isRefreshing,
  });
  React.useEffect(() => {
    requestMoreRef.current = requestMore;
    pagingStateRef.current = { hasMore, isLoadingMore, isLoadMoreError, isRefreshing };
  }, [hasMore, isLoadMoreError, isLoadingMore, isRefreshing, requestMore]);

  const hasVisibleEntries = visibleEntries.length > 0;

  // Single passive, rAF-coalesced scroll driver:
  // 1. Toggles `.is-scrolling` via a local boolean (never tearing down on page appends so hover
  //    stays suppressed across infinite-scroll fetches and `findScrollContainer` runs once).
  // 2. Advances the stride-quantized virtualizer window without `flushSync`.
  // 3. Checks infinite-scroll bottom proximity from cached geometry with zero `getBoundingClientRect`
  //    forced layouts inside scroll frames.
  React.useEffect(() => {
    if (!hasVisibleEntries) return undefined;
    const rowsEl = rowsRef.current;
    const scroller = findScrollContainer(rowsEl);
    if (!rowsEl || !scroller) return undefined;

    let isScrolling = false;
    let idleTimer: number | undefined;
    let rafId = 0;
    const scrollingClass = styles['is-scrolling'];

    const onScrollFrame = () => {
      rafId = 0;
      const scrollTop = scroller.scrollTop;
      const virt = virtualRef.current;
      if (virt) virt.syncScroll(scrollTop);
      const paging = pagingStateRef.current;
      if (paging.hasMore && !paging.isLoadingMore && !paging.isLoadMoreError && !paging.isRefreshing) {
        if (virt) {
          if (virt.isNearBottom(scrollTop, INFINITE_SCROLL_THRESHOLD_PX)) {
            requestMoreRef.current();
          }
        } else if (typeof IntersectionObserver === 'undefined') {
          const viewportHeight = readViewportHeight(scroller);
          if (scroller.scrollHeight - viewportHeight - scrollTop <= INFINITE_SCROLL_THRESHOLD_PX) {
            requestMoreRef.current();
          }
        }
      }
    };

    const onScroll = () => {
      if (!isScrolling) {
        isScrolling = true;
        virtualRef.current?.setScrollActive(true);
        rowsEl.classList.add(scrollingClass);
      }
      if (idleTimer !== undefined) window.clearTimeout(idleTimer);
      idleTimer = window.setTimeout(() => {
        isScrolling = false;
        rowsEl.classList.remove(scrollingClass);
        virtualRef.current?.setScrollActive(false);
        idleTimer = undefined;
      }, SCROLL_IDLE_MS);
      if (rafId === 0) {
        rafId = window.requestAnimationFrame(onScrollFrame);
      }
    };

    scroller.addEventListener('scroll', onScroll, { passive: true });
    return () => {
      scroller.removeEventListener('scroll', onScroll);
      if (idleTimer !== undefined) window.clearTimeout(idleTimer);
      if (rafId !== 0) window.cancelAnimationFrame(rafId);
      rowsEl.classList.remove(scrollingClass);
      virtualRef.current?.setScrollActive(false);
    };
  }, [hasVisibleEntries, isVirtualized]);

  // Infinite-scroll sentinel observer: triggers lazy loading as soon as the sentinel enters the
  // prefetch band below the scroll container's viewport, and re-subscribes once a refresh settles
  // so paging continues without requiring another scroll.
  React.useEffect(() => {
    if (!hasMore || isLoadingMore || isLoadMoreError || isRefreshing) return undefined;
    const sentinel = sentinelRef.current;
    if (!sentinel || typeof IntersectionObserver === 'undefined') return undefined;
    const scroller = findScrollContainer(rowsRef.current ?? sentinel);
    const root = scroller && scroller !== document.documentElement && scroller !== document.body
      ? scroller
      : null;
    const observer = new IntersectionObserver(
      (observed) => {
        if (observed.some((entry) => entry.isIntersecting)) {
          requestMoreRef.current();
        }
      },
      { root, rootMargin: INFINITE_SCROLL_ROOT_MARGIN },
    );
    observer.observe(sentinel);
    return () => observer.disconnect();
  }, [hasMore, isLoadMoreError, isLoadingMore, isRefreshing, shownCount, loadedCount]);

  React.useEffect(() => {
    pendingHighlightClientIdRef.current = null;
  }, [board, myClientId, resetKey]);

  React.useEffect(() => () => {
    pendingHighlightClientIdRef.current = null;
    if (flashTimerRef.current !== undefined) window.clearTimeout(flashTimerRef.current);
    if (flashRafRef.current !== undefined) window.cancelAnimationFrame(flashRafRef.current);
  }, []);

  const applyFlashToRow = React.useCallback((row: HTMLElement, shouldScroll: boolean, behavior: 'auto' | 'smooth') => {
    if (shouldScroll) {
      row.scrollIntoView({ block: 'center', behavior });
    }
    row.dataset.flash = 'true';
    if (flashTimerRef.current !== undefined) window.clearTimeout(flashTimerRef.current);
    flashTimerRef.current = window.setTimeout(() => {
      delete row.dataset.flash;
      flashTimerRef.current = undefined;
    }, FLASH_DURATION_MS);
  }, []);

  const handleSelfRowMounted = React.useCallback((node: HTMLDivElement) => {
    if (!myClientId || pendingHighlightClientIdRef.current !== myClientId) return;
    pendingHighlightClientIdRef.current = null;
    applyFlashToRow(node, false, 'auto');
  }, [applyFlashToRow, myClientId]);

  const flashSelfRow = React.useCallback((shouldScroll: boolean, behavior: 'auto' | 'smooth') => {
    const row = boardRef.current?.querySelector<HTMLElement>('[role="row"][data-self]');
    if (!row) return false;
    pendingHighlightClientIdRef.current = null;
    applyFlashToRow(row, shouldScroll, behavior);
    return true;
  }, [applyFlashToRow]);

  React.useImperativeHandle(listRef, () => ({
    locateSelf: () => {
      const isReduced = document.documentElement.dataset.reducedMotion === 'true';
      const behavior: 'auto' | 'smooth' = isReduced ? 'auto' : 'smooth';
      if (isVirtualized && selfVisibleIndex >= 0 && virtualRef.current) {
        pendingHighlightClientIdRef.current = myClientId ?? null;
        virtualRef.current.scrollToIndex(selfVisibleIndex, behavior);
        if (flashRafRef.current !== undefined) window.cancelAnimationFrame(flashRafRef.current);
        flashRafRef.current = window.requestAnimationFrame(() => {
          flashRafRef.current = window.requestAnimationFrame(() => {
            if (myClientId && pendingHighlightClientIdRef.current === myClientId) {
              flashSelfRow(false, behavior);
            }
            flashRafRef.current = undefined;
          });
        });
        return;
      }
      pendingHighlightClientIdRef.current = null;
      flashSelfRow(true, behavior);
    },
  }), [flashSelfRow, isVirtualized, myClientId, selfVisibleIndex]);

  return (
    <div ref={boardRef} className={styles['board']}>
      <div role="table" aria-label={t('ranking.title')}>
        <div role="row" className={cn(styles['row'], styles['row-head'])}>
          <span role="columnheader" className={styles['rank']}>{t('ranking.table.rank')}</span>
          <span role="columnheader">{t('ranking.table.participant')}</span>
          <span role="columnheader" className={styles['metric']}>{metricLabel}</span>
        </div>

        {visibleEntries.length === 0 ? (
          <div className={styles['board-empty']}>
            {isLoadingMore ? (
              <span className={styles['board-more-loading']} data-testid="ranking-loading-more">
                <Spinner size="sm" aria-hidden="true" />
                <span>{t('ranking.table.loading_more')}</span>
              </span>
            ) : emptyText}
          </div>
        ) : isVirtualized ? (
          <VirtualizedRankingRows
            entries={visibleEntries}
            board={board}
            format={format}
            ratioOf={ratioOf}
            myClientId={myClientId}
            youTag={youTag}
            onOpenSeat={onOpenSeat}
            onSelfRowMounted={handleSelfRowMounted}
            isPhone={isPhone}
            isSearching={isSearching}
            rowsRef={rowsRef}
            virtualRef={virtualRef}
          />
        ) : (
          <div ref={rowsRef} role="rowgroup" className={styles['rows']}>
            {visibleEntries.map((entry) => (
              <RankingRow
                key={entry.client_id}
                entry={entry}
                board={board}
                format={format}
                ratioOf={ratioOf}
                isSelf={Boolean(myClientId && entry.client_id === myClientId)}
                youTag={youTag}
                onOpenSeat={onOpenSeat}
              />
            ))}
          </div>
        )}

        {showDetachedSelf && myEntry && (
          <div role="rowgroup" className={styles['rows-detached']}>
            <RankingRow
              entry={myEntry}
              board={board}
              format={format}
              ratioOf={ratioOf}
              isSelf
              youTag={youTag}
              onOpenSeat={onOpenSeat}
            />
          </div>
        )}
      </div>

      {visibleEntries.length > 0 && (hasMore || isLoadingMore || isLoadMoreError) && (
        <div ref={sentinelRef} className={styles['board-more']} data-testid="ranking-scroll-sentinel">
          <span className={styles['board-more-status']} data-testid="ranking-visible-status">
            {isLoadMoreError
              ? t('ranking.table.load_more_error')
              : t(isSearching ? 'ranking.table.showing_matches' : 'ranking.table.showing_of', {
                  shown: shownCount.toLocaleString('en-US'),
                  total: totalCount.toLocaleString('en-US'),
                })}
          </span>
          {isLoadingMore && (
            <span className={styles['board-more-loading']} data-testid="ranking-loading-more">
              <Spinner size="sm" aria-hidden="true" />
              <span>{t('ranking.table.loading_more')}</span>
            </span>
          )}
          {isLoadMoreError && !isLoadingMore && onLoadMore && (
            <Button
              variant="secondary"
              size="sm"
              disabled={isRefreshing}
              onClick={handleRetryLoadMore}
              data-testid="ranking-load-more-retry"
            >
              {t('common.retry')}
            </Button>
          )}
        </div>
      )}
    </div>
  );
});
