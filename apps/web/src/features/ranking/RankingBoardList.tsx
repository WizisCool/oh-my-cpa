import React from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Spinner } from '@/shared/components/ui/spinner';
import { Tag } from '../../shared/components/common/Tag';
import { RightOutlined } from '../../shared/components/icons';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import {
  RANKING_PAGE_SIZE,
  RANKING_VIRTUALIZE_THRESHOLD,
  createRankingMetricRatioFn,
  type RankingBoard,
  type RankingLeaderboardEntry,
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
/** How long after the last scroll event row hover styles stay quiet to prevent frame drops. */
const SCROLL_IDLE_MS = 150;
const FLASH_DURATION_MS = 1600;
const VIRTUAL_OVERSCAN = 10;
const VIRTUAL_INITIAL_RECT = { width: 800, height: 600 };
/** Prefetch distance below the fold so scrolling into the next 50 standings feels seamless. */
const INFINITE_SCROLL_ROOT_MARGIN = '320px 0px';
const INFINITE_SCROLL_THRESHOLD_PX = 360;

/** A podium place (1 to 3) styles the row in its medal; every other standing has none. */
function podiumOf(entry: RankingLeaderboardEntry): number | undefined {
  return entry.rank <= 3 ? entry.rank : undefined;
}

/** Finds the nearest scrollable ancestor (modal scroll body or console `[data-scroll-root]`). */
function findScrollContainer(el: HTMLElement | null): HTMLElement | null {
  let node = el?.parentElement ?? null;
  while (node) {
    if (node.hasAttribute('data-scroll-root')) return node;
    const overflowY = window.getComputedStyle(node).overflowY;
    if ((overflowY === 'auto' || overflowY === 'scroll') && node !== document.documentElement && node !== document.body) {
      return node;
    }
    node = node.parentElement;
  }
  return document.querySelector<HTMLElement>('[data-scroll-root]') ?? (document.scrollingElement as HTMLElement | null);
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
  style?: React.CSSProperties;
  isFirstVirtual?: boolean;
  isAfterSelfVirtual?: boolean;
}

/**
 * One standing, drawn on the list's grid: the place, the seat, and its one reading with the bar
 * inside the row, so the list reads as a bar chart. Memoized with flat props and hoisted formatting
 * helpers so scrolling, expanding, or drawer toggles never re-render unchanged rows.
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
  style,
  isFirstVirtual,
  isAfterSelfVirtual,
}) {
  const reading: RankingReading = format(board, entry.metric);
  const ratio = ratioOf(entry.metric);
  const name = (
    <span className={styles['who-name']} data-tip={entry.display_name} data-tip-overflow="">{entry.display_name}</span>
  );

  return (
    <div
      ref={rowRef}
      role="row"
      className={styles['row']}
      style={style}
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
}

interface VirtualizedRowsProps {
  entries: readonly RankingLeaderboardEntry[];
  board: RankingBoard;
  format: RankingFormatFn;
  ratioOf: RatioFn;
  myClientId?: string;
  youTag: string;
  onOpenSeat?: (entry: RankingLeaderboardEntry) => void;
  onSelfRowRef?: React.RefCallback<HTMLDivElement>;
  isPhone: boolean;
  isSearching: boolean;
  rowsRef: React.RefObject<HTMLDivElement | null>;
  virtualRef: React.Ref<VirtualizedRowsHandle>;
}

const VirtualizedRankingRows: React.FC<VirtualizedRowsProps> = ({
  entries,
  board,
  format,
  ratioOf,
  myClientId,
  youTag,
  onOpenSeat,
  onSelfRowRef,
  isPhone,
  isSearching,
  rowsRef,
  virtualRef,
}) => {
  const [scrollMargin, setScrollMargin] = React.useState(0);
  const rowHeight = isPhone ? ROW_HEIGHT_PHONE : ROW_HEIGHT_DESKTOP;
  const scrollerRef = React.useRef<HTMLElement | null>(null);

  // Return the cached scroll container so TanStack Virtual's per-render _willUpdate never walks
  // ancestors or calls getComputedStyle while scrolling.
  const getScrollElement = React.useCallback(() => {
    if (scrollerRef.current && scrollerRef.current.isConnected) return scrollerRef.current;
    const resolved = findScrollContainer(rowsRef.current);
    scrollerRef.current = resolved;
    return resolved;
  }, [rowsRef]);

  React.useLayoutEffect(() => {
    const el = rowsRef.current;
    const scroller = findScrollContainer(el);
    scrollerRef.current = scroller;
    if (!el || !scroller) return undefined;
    const updateMargin = () => {
      const next = Math.max(0, Math.round(el.getBoundingClientRect().top - scroller.getBoundingClientRect().top + scroller.scrollTop));
      setScrollMargin((prev) => (prev === next ? prev : next));
    };
    updateMargin();
    if (typeof ResizeObserver === 'undefined') return undefined;
    const observer = new ResizeObserver(updateMargin);
    observer.observe(el);
    if (el.parentElement) observer.observe(el.parentElement);
    if (scroller !== document.documentElement && scroller !== document.body) {
      observer.observe(scroller);
      if (scroller.firstElementChild) observer.observe(scroller.firstElementChild);
    }
    return () => observer.disconnect();
  }, [rowsRef, entries.length, isPhone, isSearching]);

  // Never let TanStack Virtual write scrollTop during passive mount/init — only our explicit
  // imperative locateSelf() call may programmatically scroll the page container.
  const allowProgrammaticScrollRef = React.useRef(false);
  const scrollToFn = React.useCallback(
    (offset: number, options: { adjustments?: number; behavior?: ScrollBehavior }, instance: { scrollElement: HTMLElement | null }) => {
      if (!allowProgrammaticScrollRef.current) return;
      const el = instance.scrollElement;
      if (!el) return;
      const target = offset + (options.adjustments ?? 0);
      if (typeof el.scrollTo === 'function') {
        el.scrollTo({ top: target, behavior: options.behavior });
      } else {
        el.scrollTop = target;
      }
    },
    [],
  );

  const virtualizer = useVirtualizer({
    count: entries.length,
    getScrollElement,
    estimateSize: () => rowHeight,
    overscan: VIRTUAL_OVERSCAN,
    scrollMargin,
    initialRect: VIRTUAL_INITIAL_RECT,
    // Preserve live scroll position if virtualization mounts while the container is already scrolled;
    // TanStack Virtual defaults initialOffset to 0 and writes scrollTop = 0 on mount otherwise.
    initialOffset: () => getScrollElement()?.scrollTop ?? 0,
    scrollToFn,
  });

  // Invalidate cached item measurements when rowHeight changes across the 640px phone breakpoint
  // so virtual row offsets and total height match the rendered row height without moving scrollTop.
  const prevRowHeightRef = React.useRef(rowHeight);
  React.useLayoutEffect(() => {
    if (prevRowHeightRef.current !== rowHeight) {
      prevRowHeightRef.current = rowHeight;
      virtualizer.measure();
    }
  }, [rowHeight, virtualizer]);

  React.useImperativeHandle(virtualRef, () => ({
    scrollToIndex: (index: number, behavior: 'auto' | 'smooth') => {
      allowProgrammaticScrollRef.current = true;
      try {
        virtualizer.scrollToIndex(index, { align: 'center', behavior });
      } finally {
        allowProgrammaticScrollRef.current = false;
      }
    },
  }), [virtualizer]);

  const virtualItems = virtualizer.getVirtualItems();

  return (
    <div
      ref={rowsRef}
      role="rowgroup"
      className={cn(styles['rows'], styles['rows-virtual'])}
      style={{ height: `${virtualizer.getTotalSize()}px` }}
    >
      {virtualItems.map((vItem) => {
        const entry = entries[vItem.index]!;
        const isSelf = Boolean(myClientId && entry.client_id === myClientId);
        const prev = vItem.index > 0 ? entries[vItem.index - 1] : undefined;
        const isAfterSelf = Boolean(myClientId && prev && prev.client_id === myClientId);
        return (
          <RankingRow
            key={entry.client_id}
            entry={entry}
            board={board}
            format={format}
            ratioOf={ratioOf}
            isSelf={isSelf}
            youTag={youTag}
            onOpenSeat={onOpenSeat}
            rowRef={isSelf ? onSelfRowRef : undefined}
            isFirstVirtual={vItem.index === 0}
            isAfterSelfVirtual={isAfterSelf}
            style={{
              height: `${rowHeight}px`,
              transform: `translateY(${vItem.start - scrollMargin}px)`,
            }}
          />
        );
      })}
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
  React.useEffect(() => {
    requestMoreRef.current = requestMore;
  }, [requestMore]);

  // Suppress row hover repaints while actively scrolling without triggering React re-renders,
  // and also check proximity to the bottom on scroll as a fallback alongside IntersectionObserver.
  React.useEffect(() => {
    const rowsEl = rowsRef.current;
    const scroller = findScrollContainer(rowsEl);
    if (!rowsEl || !scroller) return undefined;
    let idleTimer: number | undefined;
    const scrollingClass = styles['is-scrolling'];
    const onScroll = () => {
      if (!rowsEl.classList.contains(scrollingClass)) {
        rowsEl.classList.add(scrollingClass);
      }
      if (idleTimer !== undefined) window.clearTimeout(idleTimer);
      idleTimer = window.setTimeout(() => {
        rowsEl.classList.remove(scrollingClass);
        idleTimer = undefined;
      }, SCROLL_IDLE_MS);
      if (hasMore && !isLoadingMore && !isLoadMoreError && !isRefreshing) {
        const sentinel = sentinelRef.current;
        if (sentinel) {
          const scrollerBottom = scroller === document.documentElement || scroller === document.body
            ? window.innerHeight
            : scroller.getBoundingClientRect().bottom;
          const sentinelTop = sentinel.getBoundingClientRect().top;
          if (sentinelTop - scrollerBottom <= INFINITE_SCROLL_THRESHOLD_PX) {
            requestMoreRef.current();
          }
        }
      }
    };
    scroller.addEventListener('scroll', onScroll, { passive: true });
    return () => {
      scroller.removeEventListener('scroll', onScroll);
      if (idleTimer !== undefined) window.clearTimeout(idleTimer);
      rowsEl.classList.remove(scrollingClass);
    };
  }, [hasMore, isLoadMoreError, isLoadingMore, isRefreshing, isVirtualized, totalCount]);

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

  const handleSelfRowRef = React.useCallback((node: HTMLDivElement | null) => {
    if (!node || !myClientId) return;
    if (pendingHighlightClientIdRef.current !== myClientId) return;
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
            onSelfRowRef={handleSelfRowRef}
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
