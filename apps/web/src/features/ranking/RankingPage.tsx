import React from 'react';
import { useInfiniteQuery, useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Tabs, TabsList, TabsTrigger } from '@/shared/components/ui/tabs';
import { api, apiErrorCode, describeError } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { PageHeader } from '../../shared/components/common/PageHeader';
import { Panel } from '../../shared/components/common/Panel';
import { RankingBoardPlaceholder } from '../../shared/components/common/PageLoading';
import { LoadingRegion, Placeholder } from '../../shared/components/common/Placeholder';
import { RefreshButton } from '../../shared/components/common/RefreshButton';
import { ResponsiveSegmented } from '../../shared/components/common/ResponsiveSegmented';
import { SearchInput } from '../../shared/components/common/SearchInput';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { tipCard } from '../../shared/components/common/tipCard';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { Tooltip } from '../../shared/components/common/Tooltip';
import { LoadFailure, Notice, useToast } from '../../shared/components/feedback';
import {
  ExternalLinkOutlined,
  GithubOutlined,
  InfoCircleOutlined,
  SettingOutlined,
} from '../../shared/components/icons';
import { useDocumentTitle } from '../../shared/hooks/useDocumentTitle';
import { useVisibleNow } from '../../shared/hooks/useVisibleNow';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useIsRoutePollingActive } from '../../shared/performance/routeContract';
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import { isDemoMode } from '../../shared/types/demoMode';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import {
  RANKING_BOARDS,
  RANKING_PAGE_SIZE,
  RANKING_PERIODS,
  RANKING_PRIMARY_BOARDS,
  RANKING_SPECIALTY_BOARDS,
  describeRankingRollover,
  describeRankingWindow,
  filterRankingEntries,
  formatRankingCount,
  formatRankingExactCount,
  formatRankingUTCDay,
  hasRankingSnapshotMismatch,
  indexRankingReadings,
  isRankingPeriod,
  isRankingSpecialtyBoard,
  mergeRankingLeaderboardPages,
  mergeRefreshedRankingPages,
  nextRankingPageOffset,
  rankingParticipationTone,
  rankingUTCDayStaleTime,
  type RankingBoard,
  type RankingLeaderboardEntry,
  type RankingLeaderboardResponse,
  type RankingPagesCacheData,
  type RankingPeriod,
  type RankingPrimaryBoard,
  type RankingReadings,
  type RankingSpecialtyBoard,
  type RankingStatus,
} from '../../shared/types/ranking';
import dayjs, { formatTimeZoneOffset } from '../../shared/utils/time';
import { useTimeZone } from '../../shared/utils/TimeZoneProvider';
import { RankingAvatar } from './RankingAvatar';
import {
  BOARD_FORMULA_KEYS,
  BOARD_LABEL_KEYS,
  RankingBoardList,
  type RankingBoardListHandle,
} from './RankingBoardList';
import { RankingAttribution } from './RankingMark';
import { RankingPodium } from './RankingPodium';
import { RankingJoinModal } from './RankingJoinModal';
import { RankingManageDrawer } from './RankingManageDrawer';
import { canWithdrawRanking, useRankingWithdraw } from './RankingWithdrawAction';
import { RankingMyStanding, RankingSeatDrawer } from './RankingSeatDrawer';
import { RankingSpecialties, RankingSpecialtyModal, type RankingSeatSource, type RankingSpecialtyRead } from './RankingSpecialties';
import styles from './RankingPage.module.css';

/** The headline board a URL without one opens, and the one a retired board's link lands on. */
const DEFAULT_BOARD: RankingPrimaryBoard = 'usage';

const EMPTY_FAILED_BOARDS: ReadonlySet<RankingBoard> = new Set();
const EMPTY_ENTRIES: readonly RankingLeaderboardEntry[] = [];

const PERIOD_LABEL_KEYS: Record<RankingPeriod, MessageKey> = {
  today: 'ranking.periods.today',
  yesterday: 'ranking.periods.yesterday',
  week: 'ranking.periods.week',
  month: 'ranking.periods.month',
  year: 'ranking.periods.year',
  all: 'ranking.periods.all',
};

/** Past this many standings the board can be searched; a short board is read by eye. */
const SEARCH_THRESHOLD = 12;

const STATUS_STALE_TIME = rankingUTCDayStaleTime(15_000);
const LEADERBOARD_STALE_TIME = rankingUTCDayStaleTime(30_000);
const SPECIALTY_CARD_LIMIT = 3;

type JoinMode = 'join' | 'rejoin' | 'sync';

interface OpenSeatState {
  entry: RankingLeaderboardEntry;
  sourceBoard: RankingBoard;
  sourcePeriod: RankingPeriod;
  sourceStart: string | null;
  sourceEnd: string | null;
}

function pickFresherSpecialtyRead(
  full: { data?: RankingLeaderboardResponse; dataUpdatedAt: number; isError: boolean },
  summary: { data?: RankingLeaderboardResponse; dataUpdatedAt: number; isError: boolean },
): RankingSpecialtyRead {
  const data = full.data && summary.data
    ? (summary.dataUpdatedAt >= full.dataUpdatedAt ? summary.data : full.data)
    : (summary.data ?? full.data);
  return { data, isError: !data && (full.isError || summary.isError) };
}

/**
 * Isolated UTC rollover watcher so the 15-second visible clock tick never re-renders RankingPage
 * or its standings rows, while still invalidating boards, status, and previews on UTC boundaries.
 */
const RankingRolloverWatcher: React.FC<{ period: RankingPeriod }> = React.memo(({ period }) => {
  const queryClient = useQueryClient();
  const nowMS = useVisibleNow();
  const utcDay = formatRankingUTCDay(nowMS);
  const rollover = describeRankingRollover(period, nowMS);
  const rolloverAtMS = rollover?.atMS;

  const passedRolloverRef = React.useRef({ period, atMS: rolloverAtMS });
  React.useEffect(() => {
    const previous = passedRolloverRef.current;
    passedRolloverRef.current = { period, atMS: rolloverAtMS };
    if (previous.period === period && previous.atMS !== undefined && rolloverAtMS !== undefined && rolloverAtMS > previous.atMS) {
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
    }
  }, [period, queryClient, rolloverAtMS]);

  // Local Today/Yesterday totals and day-relative previews roll on every 00:00 UTC cut, even while
  // the reader is viewing a longer leaderboard period such as week, month, year or all-time.
  const passedUTCDayRef = React.useRef(utcDay);
  React.useEffect(() => {
    const previousDay = passedUTCDayRef.current;
    passedUTCDayRef.current = utcDay;
    if (previousDay && utcDay && utcDay > previousDay) {
      // Cancel in-flight reads before invalidating so a pending initial pre-midnight fetch
      // (`data === undefined`) is discarded rather than deduplicated onto the new UTC day.
      void queryClient.cancelQueries({ queryKey: QUERY_KEYS.rankingStatus, exact: true });
      void queryClient.cancelQueries({ queryKey: QUERY_KEYS.rankingPreviewPrefix });
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingStatus, exact: true });
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingPreviewPrefix });
    }
  }, [queryClient, utcDay]);

  return null;
});

/** Isolated rollover countdown label that ticks on its own without re-rendering the board. */
const RankingRolloverCountdown: React.FC<{ period: RankingPeriod }> = React.memo(({ period }) => {
  const { t } = useI18n();
  const nowMS = useVisibleNow();
  const zone = useTimeZone();
  const rollover = describeRankingRollover(period, nowMS);
  if (!rollover) return null;
  const offset = formatTimeZoneOffset(zone, rollover.atMS);
  const rolloverTip = tipCard({
    heading: t('ranking.rollover.tip_heading'),
    rows: [
      { label: 'UTC', value: dayjs(rollover.atMS).tz('UTC').format('MM-DD HH:mm') },
      offset && offset !== 'UTC+0' ? { label: offset, value: dayjs(rollover.atMS).format('MM-DD HH:mm') } : null,
    ].filter((row): row is { label: string; value: string } => row !== null),
    notes: [t('ranking.rollover.tip_note')],
  });
  return (
    // Focusable, so the cut's exact instants reach the keyboard as they reach the pointer.
    <span className={styles['board-rollover']} tabIndex={0} data-testid="ranking-rollover" {...rolloverTip}>
      {t(rollover.phraseKey, { countdown: t(rollover.countdown.key, rollover.countdown.params) })}
    </span>
  );
});

export const RankingPage: React.FC = () => {
  const { t, lang } = useI18n();
  const toast = useToast();
  const queryClient = useQueryClient();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const isDemo = isDemoMode();
  const isPhone = useIsPhoneViewport();
  const [searchParams, setSearchParams] = useSearchParams();

  useDocumentTitle(t('ranking.title'));

  const boardParam = searchParams.get('board');
  const periodParam = searchParams.get('period');
  const specialtyParam = searchParams.get('specialty');
  // `board` names a headline board and `specialty` a specialty board open over it; anything else,
  // the retired overall board included, opens the default headline board.
  const board: RankingPrimaryBoard = boardParam === 'cost' ? 'cost' : DEFAULT_BOARD;
  const openSpecialty = isRankingSpecialtyBoard(specialtyParam) ? specialtyParam : null;
  const period: RankingPeriod = isRankingPeriod(periodParam) ? periodParam : 'today';

  const [searchText, setSearchText] = React.useState('');
  const deferredSearch = React.useDeferredValue(searchText);
  const [joinModalMode, setJoinModalMode] = React.useState<JoinMode | null>(null);
  const [isManageOpen, setIsManageOpen] = React.useState(false);
  const [openSeatState, setOpenSeatState] = React.useState<OpenSeatState | null>(null);
  const openSeat = openSeatState?.entry ?? null;

  const setParam = React.useCallback((key: 'board' | 'period' | 'specialty', value: string | null, fallback: string | null) => {
    setSearchParams((prev) => {
      const updated = new URLSearchParams(prev);
      if (value === fallback || value === null) updated.delete(key);
      else updated.set(key, value);
      return updated;
    }, { replace: true });
  }, [setSearchParams]);

  const openSpecialtyBoard = React.useCallback((next: RankingSpecialtyBoard) => setParam('specialty', next, null), [setParam]);

  // The reader's place leads to their row in the standings: the row is brought to the middle of the
  // view and flashes once so the eye lands on it (works for top-50, detached self, and virtualized lists).
  const boardListRef = React.useRef<RankingBoardListHandle>(null);
  const locateMyRow = React.useCallback(() => boardListRef.current?.locateSelf(), []);

  // A seat's drawer leads on to any board it names: a headline board takes the page, a specialty
  // board opens over it.
  const openBoardFromSeat = React.useCallback((next: RankingBoard) => {
    setOpenSeatState(null);
    if (isRankingSpecialtyBoard(next)) openSpecialtyBoard(next);
    else setParam('board', next, DEFAULT_BOARD);
  }, [openSpecialtyBoard, setParam]);

  const handleCloseSeat = React.useCallback(() => setOpenSeatState(null), []);
  const handleWithdrawnSeat = React.useCallback(
    (clientId: string) => setOpenSeatState((current) => (current?.entry.client_id === clientId ? null : current)),
    [],
  );
  const handleOpenSpecialtySeat = React.useCallback((entry: RankingLeaderboardEntry, source?: RankingSeatSource) => {
    const sourceBoard: RankingBoard = source?.board ?? openSpecialty ?? board;
    setParam('specialty', null, null);
    setOpenSeatState({
      entry,
      sourceBoard,
      sourcePeriod: source?.period ?? period,
      sourceStart: source?.start ?? null,
      sourceEnd: source?.end ?? null,
    });
  }, [board, openSpecialty, period, setParam]);
  const handleCloseSpecialty = React.useCallback(() => setParam('specialty', null, null), [setParam]);

  const isPollingActive = useIsRoutePollingActive();
  const statusQuery = useQuery({
    queryKey: QUERY_KEYS.rankingStatus,
    queryFn: ({ signal }) => api.getRankingStatus(signal),
    staleTime: STATUS_STALE_TIME,
    subscribed: isPollingActive,
  });

  const isSeatOpen = openSeat !== null;
  const isFullBoardNeeded = isSeatOpen || searchText.trim() !== '';
  const lastSeatActionAtRef = React.useRef(0);

  // Paginated infinite query for the active headline board: loads top 50 initially (~1.5 KiB gzip)
  // and lazily fetches subsequent 50-entry pages via offset/limit as the reader scrolls down.
  const primaryPagesQuery = useInfiniteQuery({
    queryKey: QUERY_KEYS.rankingLeaderboardPages(board, period),
    initialPageParam: 0,
    queryFn: ({ pageParam, signal }) => api.getRankingLeaderboard(board, period, false, RANKING_PAGE_SIZE, pageParam, signal),
    getNextPageParam: (lastPage, allPages, lastPageParam) =>
      nextRankingPageOffset(lastPage, allPages, lastPageParam, RANKING_PAGE_SIZE),
    staleTime: LEADERBOARD_STALE_TIME,
    subscribed: isPollingActive,
  });
  const {
    hasNextPage: hasMorePrimaryPages,
    isFetching: isFetchingPrimary,
    isFetchingNextPage: isFetchingMorePrimary,
    isFetchNextPageError: isPrimaryNextPageError,
    fetchNextPage: fetchNextPrimaryPage,
  } = primaryPagesQuery;
  const mergedPrimaryPages = React.useMemo(
    () => mergeRankingLeaderboardPages(primaryPagesQuery.data?.pages),
    [primaryPagesQuery.data?.pages],
  );

  // Full board queries: loaded lazily only when searching across all standings or opening a
  // participant's cross-board seat drawer.
  const boardQueries = useQueries({
    queries: RANKING_BOARDS.map((item) => ({
      queryKey: QUERY_KEYS.rankingLeaderboard(item, period),
      queryFn: ({ signal }) => api.getRankingLeaderboard(item, period, false, undefined, undefined, signal),
      staleTime: LEADERBOARD_STALE_TIME,
      enabled: isSeatOpen || (item === board && isFullBoardNeeded),
    })),
    subscribed: isPollingActive,
  });
  const [usageQuery, costQuery, cacheQuery, successQuery, ttftQuery] = boardQueries;
  const fullLeaderboardQuery = board === 'cost' ? costQuery : usageQuery;

  // Lightweight top-3 summaries for the three specialty leader cards so initial loads and period
  // switches avoid transferring & parsing thousands of off-screen rows for specialty boards.
  const specialtySummaryQueries = useQueries({
    queries: RANKING_SPECIALTY_BOARDS.map((item) => ({
      queryKey: QUERY_KEYS.rankingLeaderboardSummary(item, period),
      queryFn: ({ signal }) => api.getRankingLeaderboard(item, period, false, SPECIALTY_CARD_LIMIT, undefined, signal),
      staleTime: LEADERBOARD_STALE_TIME,
    })),
    subscribed: isPollingActive,
  });
  const [cacheSummaryQuery, successSummaryQuery, ttftSummaryQuery] = specialtySummaryQueries;

  const prefetchPrimaryBoard = React.useCallback((targetBoard: RankingPrimaryBoard) => {
    if (targetBoard === board) return;
    void queryClient.prefetchInfiniteQuery({
      queryKey: QUERY_KEYS.rankingLeaderboardPages(targetBoard, period),
      initialPageParam: 0,
      queryFn: ({ pageParam }: { pageParam: number }) =>
        api.getRankingLeaderboard(targetBoard, period, false, RANKING_PAGE_SIZE, pageParam),
      getNextPageParam: (
        lastPage: RankingLeaderboardResponse,
        allPages: readonly RankingLeaderboardResponse[],
        lastPageParam: number,
      ) => nextRankingPageOffset(lastPage, allPages, lastPageParam, RANKING_PAGE_SIZE),
      staleTime: LEADERBOARD_STALE_TIME,
    });
  }, [board, period, queryClient]);

  // A refresh writes back to the boards it asked for, and never over a status a seat action
  // published while it was on its way. In-flight page appends are cancelled before fetching so
  // an older append can neither defeat Refresh nor overwrite the refreshed page 0.
  const refreshAllMutation = useMutation({
    // Each read lands on its own: one board failing never throws away the others' fresh standings.
    mutationFn: async (target: { period: RankingPeriod; startedAt: number; fetchFull: boolean; openSpecialty: RankingSpecialtyBoard | null }) => {
      await Promise.all(
        RANKING_BOARDS.map((item) =>
          queryClient.cancelQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPages(item, target.period), exact: true }),
        ),
      );
      const boardTasks = RANKING_BOARDS.map(async (item) => {
        const limit = target.fetchFull
          ? undefined
          : isRankingSpecialtyBoard(item)
            ? (target.openSpecialty === item ? RANKING_PAGE_SIZE : SPECIALTY_CARD_LIMIT)
            : RANKING_PAGE_SIZE;
        const data = await api.getRankingLeaderboard(item, target.period, true, limit);
        return { data, isFull: limit === undefined };
      });
      const [nextStatus, ...nextBoards] = await Promise.allSettled([
        api.getRankingStatus(),
        ...boardTasks,
      ]);
      return { nextStatus, nextBoards };
    },
    onSuccess: ({ nextStatus, nextBoards }, target) => {
      const statusUpdatedAt = queryClient.getQueryState(QUERY_KEYS.rankingStatus)?.dataUpdatedAt ?? 0;
      if (nextStatus.status === 'fulfilled' && statusUpdatedAt <= target.startedAt) {
        queryClient.setQueryData(QUERY_KEYS.rankingStatus, nextStatus.value);
      }
      // A withdrawal, join, or sync landed while Refresh was in flight; let its invalidations win.
      if (lastSeatActionAtRef.current <= target.startedAt) {
        for (const next of nextBoards) {
          if (next.status !== 'fulfilled') continue;
          const { data, isFull } = next.value;
          const fullKey = QUERY_KEYS.rankingLeaderboard(data.board, target.period);
          const pagesKey = QUERY_KEYS.rankingLeaderboardPages(data.board, target.period);
          const fullState = queryClient.getQueryState(fullKey);
          const fullUpdatedAt = fullState?.dataUpdatedAt ?? 0;
          const pagesUpdatedAt = queryClient.getQueryState(pagesKey)?.dataUpdatedAt ?? 0;
          const pagesWritable = pagesUpdatedAt <= target.startedAt;

          if (isFull) {
            if (fullUpdatedAt <= target.startedAt) {
              queryClient.setQueryData(fullKey, data);
            }
          } else if (fullUpdatedAt > 0 || fullState?.fetchStatus === 'fetching') {
            void queryClient.invalidateQueries({ queryKey: fullKey, exact: true });
          }

          if (isRankingSpecialtyBoard(data.board)) {
            const summaryKey = QUERY_KEYS.rankingLeaderboardSummary(data.board, target.period);
            const summaryUpdatedAt = queryClient.getQueryState(summaryKey)?.dataUpdatedAt ?? 0;
            if (summaryUpdatedAt <= target.startedAt) {
              queryClient.setQueryData(summaryKey, data);
            }
            if (isFull || target.openSpecialty === data.board) {
              if (pagesWritable) {
                queryClient.setQueryData<RankingPagesCacheData>(pagesKey, (existing) =>
                  mergeRefreshedRankingPages(existing, data, isFull),
                );
              }
            } else if (pagesUpdatedAt > 0) {
              void queryClient.invalidateQueries({ queryKey: pagesKey, exact: true });
            }
          } else if (pagesWritable) {
            queryClient.setQueryData<RankingPagesCacheData>(pagesKey, (existing) =>
              mergeRefreshedRankingPages(existing, data, isFull),
            );
          }
        }
      }
      const failure = [nextStatus, ...nextBoards].find((result) => result.status === 'rejected');
      if (failure?.status === 'rejected') toast.error(describeError(failure.reason));
    },
  });

  // Never start a page append while a background refetch or manual Refresh is settling, otherwise
  // TanStack Query cancels the refetch and retains the stale page 0.
  const isPrimaryPagingPaused = refreshAllMutation.isPending || (isFetchingPrimary && !isFetchingMorePrimary);
  const handleLoadMorePrimary = React.useCallback(() => {
    if (!hasMorePrimaryPages || isFetchingPrimary || refreshAllMutation.isPending) return;
    void fetchNextPrimaryPage();
  }, [fetchNextPrimaryPage, hasMorePrimaryPages, isFetchingPrimary, refreshAllMutation.isPending]);

  // If the server standings snapshot rolled between pages, collapse back to page 0 and refetch
  // cleanly from offset 0 so rows from two different snapshots are never stitched together.
  const hasPrimarySnapshotMismatch = hasRankingSnapshotMismatch(primaryPagesQuery.data?.pages);
  React.useEffect(() => {
    if (!hasPrimarySnapshotMismatch || isFetchingPrimary || refreshAllMutation.isPending) return;
    const key = QUERY_KEYS.rankingLeaderboardPages(board, period);
    const firstPage = primaryPagesQuery.data?.pages[0];
    queryClient.setQueryData(key, firstPage ? { pages: [firstPage], pageParams: [0] } : undefined);
    void queryClient.refetchQueries({ queryKey: key, exact: true });
  }, [board, hasPrimarySnapshotMismatch, isFetchingPrimary, period, primaryPagesQuery.data?.pages, queryClient, refreshAllMutation.isPending]);

  // Use the full dataset while searching or inspecting cross-board seat details; during normal
  // browsing serve the incrementally lazy-loaded pages. Derive error, detail, and Retry from the
  // exact same active query so Retry always retries the query that produced the error.
  const currentLeaderboardData = isFullBoardNeeded
    ? (fullLeaderboardQuery.data ?? mergedPrimaryPages)
    : (mergedPrimaryPages ?? fullLeaderboardQuery.data);
  const isLeaderboardPending = isFullBoardNeeded
    ? (fullLeaderboardQuery.isPending && !mergedPrimaryPages)
    : primaryPagesQuery.isPending;
  const isLeaderboardFetching = (isFetchingPrimary && !isFetchingMorePrimary) || fullLeaderboardQuery.isFetching;
  const activeErrorQuery = isFullBoardNeeded ? fullLeaderboardQuery : primaryPagesQuery;
  const isLeaderboardError = isFullBoardNeeded
    ? fullLeaderboardQuery.isError
    : (primaryPagesQuery.isError && !isPrimaryNextPageError);
  const leaderboardError = isLeaderboardError ? activeErrorQuery.error : null;
  const refetchActiveLeaderboard = React.useCallback(() => activeErrorQuery.refetch(), [activeErrorQuery]);

  // Only the same board may stand in while another period loads: a usage board's
  // token counts must never be drawn as spend.
  const [lastSameBoard, setLastSameBoard] = React.useState<RankingLeaderboardResponse | undefined>(undefined);
  React.useEffect(() => {
    if (currentLeaderboardData) {
      setLastSameBoard(currentLeaderboardData);
    } else if (lastSameBoard && lastSameBoard.board !== board) {
      setLastSameBoard(undefined);
    }
  }, [board, currentLeaderboardData, lastSameBoard]);
  const leaderboard = currentLeaderboardData
    ?? (isLeaderboardPending && lastSameBoard?.board === board ? lastSameBoard : undefined);
  const openHeadlineSeat = React.useCallback(
    (entry: RankingLeaderboardEntry) => setOpenSeatState({
      entry,
      sourceBoard: leaderboard?.board ?? board,
      sourcePeriod: leaderboard?.period ?? period,
      sourceStart: leaderboard?.start ?? null,
      sourceEnd: leaderboard?.end ?? null,
    }),
    [board, leaderboard?.board, leaderboard?.end, leaderboard?.period, leaderboard?.start, period],
  );

  const handleStatusUpdated = React.useCallback((next: RankingStatus) => {
    lastSeatActionAtRef.current = Date.now();
    // A read already on its way predates the action; cancelling it keeps it from landing over this.
    void queryClient.cancelQueries({ queryKey: QUERY_KEYS.rankingStatus, exact: true });
    queryClient.setQueryData(QUERY_KEYS.rankingStatus, next);
  }, [queryClient]);
  const withdraw = useRankingWithdraw(handleStatusUpdated);

  const status = statusQuery.data;
  const isReadOnly = isDemo || Boolean(status?.is_demo);
  const myClientId = leaderboard?.my_client_id || status?.client_id;
  const myEntry = leaderboard?.my_entry ?? null;
  const myNeighbor = leaderboard?.my_neighbor ?? null;
  const allEntries = React.useMemo(() => leaderboard?.entries ?? [], [leaderboard?.entries]);
  // Stabilize the top-3 podium reference across infinite-scroll page appends so loading ranks 51+
  // never re-renders `RankingPodium`.
  const podiumFirst = allEntries[0];
  const podiumSecond = allEntries[1];
  const podiumThird = allEntries[2];
  const podiumEntries = React.useMemo<readonly RankingLeaderboardEntry[]>(() => {
    if (!podiumFirst) return EMPTY_ENTRIES;
    if (!podiumSecond) return [podiumFirst];
    if (!podiumThird) return [podiumFirst, podiumSecond];
    return [podiumFirst, podiumSecond, podiumThird];
  }, [podiumFirst, podiumSecond, podiumThird]);
  // When the server already provides `my_neighbor`, keep `RankingMyStanding`'s `entries` prop
  // stably empty so appending pages 2..N never triggers redundant gap scans or banner re-renders.
  const myStandingEntries = myNeighbor ? EMPTY_ENTRIES : allEntries;
  const trimmedSearch = deferredSearch.trim();
  const isSearching = trimmedSearch !== '';
  const filteredEntries = React.useMemo(
    () => (isSearching ? filterRankingEntries(allEntries, deferredSearch) : allEntries),
    [allEntries, deferredSearch, isSearching],
  );
  const isSelfListed = React.useMemo(() => {
    if (!myClientId) return false;
    // When viewing a top-50 truncated payload, a seat with my_entry inside total_entries is listed on the board.
    if (myEntry && leaderboard && myEntry.rank >= 1 && myEntry.rank <= leaderboard.total_entries) {
      return true;
    }
    if (myEntry && myEntry.rank >= 1 && myEntry.rank <= allEntries.length && allEntries[myEntry.rank - 1]?.client_id === myClientId) {
      return true;
    }
    return allEntries.some((entry) => entry.client_id === myClientId);
  }, [allEntries, leaderboard, myClientId, myEntry]);

  // Cross-board indexing runs lazily only while a seat drawer is open (and preserves the last
  // indexed map only while the drawer animates closed), avoiding 5-board Map work during normal browsing.
  // Anchor to a response from the currently selected period (never retained previous-period standings)
  // so opening a drawer on a new period never shows stale readings and surfaces settled errors immediately.
  const seatAnchor = currentLeaderboardData
    ?? (board === 'cost' ? costQuery.data : usageQuery.data)
    ?? usageQuery.data
    ?? costQuery.data
    ?? cacheQuery.data
    ?? successQuery.data
    ?? ttftQuery.data;
  const seatWindow = seatAnchor
    ? describeRankingWindow(seatAnchor.period, seatAnchor.start, seatAnchor.end, seatAnchor.generated_at.slice(0, 4))
    : null;
  const seatPeriod = seatAnchor?.period ?? period;
  const liveSeatPeriodLabel = seatWindow
    ? `${t(PERIOD_LABEL_KEYS[seatPeriod])} (${t(seatWindow.key, seatWindow.params)})`
    : t(PERIOD_LABEL_KEYS[seatPeriod]);

  const [lastSeatState, setLastSeatState] = React.useState<{
    readings: RankingReadings;
    failed: ReadonlySet<RankingBoard>;
    periodLabel: string;
  }>({
    readings: {},
    failed: EMPTY_FAILED_BOARDS,
    periodLabel: '',
  });
  const liveSeatState = React.useMemo(() => {
    if (!isSeatOpen) return null;
    const boardData = [usageQuery.data, costQuery.data, cacheQuery.data, successQuery.data, ttftQuery.data] as const;
    const boardErrors = [usageQuery.isError, costQuery.isError, cacheQuery.isError, successQuery.isError, ttftQuery.isError] as const;
    const nextReadings = seatAnchor ? indexRankingReadings(boardData, seatAnchor) : {};
    const nextFailed = new Set<RankingBoard>();
    for (let i = 0; i < RANKING_BOARDS.length; i += 1) {
      const item = RANKING_BOARDS[i]!;
      if (boardErrors[i] && !nextReadings[item]) nextFailed.add(item);
    }
    return {
      readings: nextReadings,
      failed: nextFailed.size > 0 ? nextFailed : EMPTY_FAILED_BOARDS,
      periodLabel: liveSeatPeriodLabel,
    };
  }, [
    isSeatOpen,
    seatAnchor,
    liveSeatPeriodLabel,
    usageQuery.data,
    costQuery.data,
    cacheQuery.data,
    successQuery.data,
    ttftQuery.data,
    usageQuery.isError,
    costQuery.isError,
    cacheQuery.isError,
    successQuery.isError,
    ttftQuery.isError,
  ]);
  React.useEffect(() => {
    if (liveSeatState) setLastSeatState(liveSeatState);
  }, [liveSeatState]);
  const { readings, failed: failedBoards, periodLabel: seatPeriodLabel } = liveSeatState ?? lastSeatState;

  const specialtyReads = React.useMemo<Record<RankingSpecialtyBoard, RankingSpecialtyRead>>(() => ({
    cache: pickFresherSpecialtyRead(
      { data: cacheQuery.data, dataUpdatedAt: cacheQuery.dataUpdatedAt, isError: cacheQuery.isError },
      { data: cacheSummaryQuery.data, dataUpdatedAt: cacheSummaryQuery.dataUpdatedAt, isError: cacheSummaryQuery.isError },
    ),
    success: pickFresherSpecialtyRead(
      { data: successQuery.data, dataUpdatedAt: successQuery.dataUpdatedAt, isError: successQuery.isError },
      { data: successSummaryQuery.data, dataUpdatedAt: successSummaryQuery.dataUpdatedAt, isError: successSummaryQuery.isError },
    ),
    ttft: pickFresherSpecialtyRead(
      { data: ttftQuery.data, dataUpdatedAt: ttftQuery.dataUpdatedAt, isError: ttftQuery.isError },
      { data: ttftSummaryQuery.data, dataUpdatedAt: ttftSummaryQuery.dataUpdatedAt, isError: ttftSummaryQuery.isError },
    ),
  }), [
    cacheQuery.data,
    cacheQuery.dataUpdatedAt,
    cacheQuery.isError,
    cacheSummaryQuery.data,
    cacheSummaryQuery.dataUpdatedAt,
    cacheSummaryQuery.isError,
    successQuery.data,
    successQuery.dataUpdatedAt,
    successQuery.isError,
    successSummaryQuery.data,
    successSummaryQuery.dataUpdatedAt,
    successSummaryQuery.isError,
    ttftQuery.data,
    ttftQuery.dataUpdatedAt,
    ttftQuery.isError,
    ttftSummaryQuery.data,
    ttftSummaryQuery.dataUpdatedAt,
    ttftSummaryQuery.isError,
  ]);

  const statusNotice = React.useMemo(() => {
    if (!status) return null;
    if (isReadOnly) {
      return <Notice tone="info" title={t('ranking.strip.demo_readonly')} data-testid="ranking-demo-notice" />;
    }
    switch (status.participation_state) {
      case 'pending_oauth':
        return status.pending_oauth?.is_expired ? <Notice tone="warning" title={t('ranking.strip.pending_expired')} /> : null;
      case 'server_id_mismatch':
        return <Notice tone="warning" title={t('ranking.strip.server_id_mismatch_notice')} />;
      case 'service_url_mismatch':
        return <Notice tone="warning" title={t('ranking.strip.service_url_mismatch_notice')} />;
      case 'disabled':
        return <Notice tone="error" title={t('ranking.strip.disabled_notice')} />;
      case 'auth_invalid':
        return <Notice tone="error" title={t('ranking.strip.auth_invalid_notice')} />;
      case 'not_joined':
        return status.cpa_server_id_checked && !status.cpa_server_id
          ? <Notice tone="warning" title={t('ranking.strip.cpa_server_id_missing')} />
          : null;
      case 'active':
      case 'paused':
        return status.usage_ingest_active ? null : <Notice tone="warning" title={t('ranking.strip.ingest_disabled_notice')} />;
      default:
        return null;
    }
  }, [isReadOnly, status, t]);

  const todayTip = React.useMemo(() => {
    if (!status) return {};
    const today = status.today;
    return tipCard({
      heading: `${t('ranking.drawer.today_label')} (${today.utc_day})`,
      rows: [
        { label: t('ranking.table.tokens'), value: formatRankingExactCount(String(today.local_tokens)) },
        { label: t('ranking.table.requests'), value: today.local_requests.toLocaleString('en-US') },
        {
          label: t('ranking.drawer.committed_stats'),
          value: today.committed_revision > 0
            ? formatRankingExactCount(String(today.committed_tokens))
            : t('ranking.drawer.not_synced_yet'),
        },
      ],
      notes: [t('ranking.strip.local_scope_note')],
    });
  }, [status, t]);

  // A seat the reader still holds: bound to GitHub, with a name the board shows.
  const hasSeat = Boolean(
    status?.has_credential && status.client_id && status.display_name && status.participation_state !== 'withdrawn',
  );
  const seatTone = status ? rankingParticipationTone(status.participation_state, status.reporting_enabled) : 'neutral';

  // The page's one finishing action follows where the seat stands.
  const primaryAction = (() => {
    if (!status || isReadOnly) return null;
    switch (status.participation_state) {
      case 'not_joined':
        return (
          <Button variant="primary" icon={<GithubOutlined />} onClick={() => setJoinModalMode('join')} data-testid="ranking-join-btn">
            {t('ranking.action.join')}
          </Button>
        );
      case 'withdrawn':
        return (
          <Button variant="primary" icon={<GithubOutlined />} onClick={() => setJoinModalMode('rejoin')} data-testid="ranking-rejoin-btn">
            {t('ranking.action.rejoin')}
          </Button>
        );
      case 'pending_oauth':
        return (
          <Button
            variant="primary"
            icon={<GithubOutlined />}
            onClick={() => setJoinModalMode(status.has_credential ? 'rejoin' : 'join')}
            data-testid="ranking-resume-oauth-btn"
          >
            {t('ranking.action.resume_oauth')}
          </Button>
        );
      default:
        return null;
    }
  })();

  const seatLine = status ? (
    <MetaLine>
      <StatusLabel
        tone={rankingParticipationTone(status.participation_state, status.reporting_enabled)}
        data-testid="ranking-participation-state"
      >
        {t(`ranking.status.${status.participation_state}` as MessageKey)}
      </StatusLabel>
      {status.has_credential && (
        <span className={styles['seat-today']} {...todayTip}>
          {t('ranking.strip.today_tokens', { tokens: formatRankingCount(String(status.today.local_tokens), tokenStyle, lang) })}
        </span>
      )}
      {status.last_sync_at_ms && !isPhone && (
        <span>{t('ranking.strip.last_sync', { time: dayjs(status.last_sync_at_ms).format('MM-DD HH:mm') })}</span>
      )}
      {!status.is_default_service && <span>{t('ranking.modal.service_custom')}</span>}
    </MetaLine>
  ) : statusQuery.isPending ? (
    // The seat line holds its row while the status loads, so the board below never moves.
    <span className="placeholder-seat-line">
      <Placeholder width={232} className="placeholder-line is-meta" />
    </span>
  ) : undefined;

  const boardWindow = leaderboard
    ? describeRankingWindow(leaderboard.period, leaderboard.start, leaderboard.end, leaderboard.generated_at.slice(0, 4))
    : null;
  const boardMeta = leaderboard ? (
    <MetaLine tone="quiet" className={styles['board-meta']}>
      <span>
        {leaderboard.total_entries === 1
          ? t('ranking.table.participants_one')
          : t('ranking.table.participants_count', { count: String(leaderboard.total_entries) })}
      </span>
      {/* A phone keeps the count beside the period; the window and the update time stay on wider screens. */}
      {!isPhone && boardWindow && <span>{t(boardWindow.key, boardWindow.params)}</span>}
      <RankingRolloverCountdown period={period} />
      {leaderboard.generated_at && !isPhone && (
        <span>{t('ranking.table.updated_at', { time: dayjs(leaderboard.generated_at).format('HH:mm') })}</span>
      )}
    </MetaLine>
  ) : null;

  const leaderboardErrorDetail = isLeaderboardError
    ? apiErrorCode(leaderboardError) === 'ranking_unavailable'
      ? t('ranking.table.load_error_unavailable')
      : describeError(leaderboardError)
    : undefined;

  // On a phone the tabs keep the head's rule to themselves and the period joins the board's own line.
  const periodControl = (
    <ResponsiveSegmented
      size="sm"
      value={period}
      maxInline={6}
      onChange={(val) => setParam('period', String(val), 'today')}
      options={RANKING_PERIODS.map((item) => ({ value: item, label: t(PERIOD_LABEL_KEYS[item]) }))}
      data-testid="ranking-period-tabs"
    />
  );

  const boardTabs = (
    <div className={styles['board-title']}>
      <Tabs className={styles['board-tabs-root']} value={board} onValueChange={(next) => setParam('board', String(next), DEFAULT_BOARD)}>
        <TabsList className={cn(styles['board-tabs'], 'scroll-fade-x')} aria-label={t('ranking.title')} data-testid="ranking-board-tabs">
          {RANKING_PRIMARY_BOARDS.map((item) => (
            <TabsTrigger
              key={item}
              value={item}
              className={styles['board-tab']}
              onMouseEnter={() => prefetchPrimaryBoard(item)}
              onFocus={() => prefetchPrimaryBoard(item)}
            >
              {t(BOARD_LABEL_KEYS[item])}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>
      <Tooltip card={{ heading: t(BOARD_LABEL_KEYS[board]), notes: [t(BOARD_FORMULA_KEYS[board])] }}>
        <button type="button" className={styles['formula']} aria-label={t('ranking.table.formula_label')}>
          <InfoCircleOutlined />
        </button>
      </Tooltip>
    </div>
  );

  // A held seat opens the reader's own standing across the boards, so its way in carries their face
  // and name (the face alone on a phone); an exception on the seat marks the avatar's corner. The
  // seat's settings sit on their own tool beside it.
  const mySeatEntry = React.useMemo<RankingLeaderboardEntry | null>(() => {
    if (myEntry) return myEntry;
    if (!hasSeat || !status?.client_id) return null;
    return {
      rank: 0,
      client_id: status.client_id,
      display_name: status.display_name ?? '',
      avatar_id: status.avatar_id ?? '',
      avatar_url: status.avatar_url,
      reporting_clients: [],
      metric: '',
    };
  }, [hasSeat, myEntry, status]);
  const openMySeat = React.useCallback(() => {
    if (!mySeatEntry) return;
    setOpenSeatState({
      entry: mySeatEntry,
      sourceBoard: myEntry && leaderboard ? leaderboard.board : board,
      sourcePeriod: myEntry && leaderboard ? leaderboard.period : period,
      sourceStart: myEntry && leaderboard ? leaderboard.start : null,
      sourceEnd: myEntry && leaderboard ? (leaderboard.end ?? null) : null,
    });
  }, [board, leaderboard, myEntry, mySeatEntry, period]);
  const seatAction = status && mySeatEntry ? (
    <Button
      className={isPhone ? undefined : styles['seat-button']}
      size={isPhone ? 'icon' : 'default'}
      icon={(
        <span className={styles['seat-button-avatar']} data-tone={seatTone}>
          <RankingAvatar avatarUrl={status.avatar_url} avatarId={status.avatar_id} name={status.display_name ?? ''} size={20} />
        </span>
      )}
      onClick={openMySeat}
      aria-label={t('ranking.action.seat_label', { name: status.display_name ?? '' })}
      aria-haspopup="dialog"
      data-testid="ranking-seat-btn"
    >
      {!isPhone && <span className={`${styles['seat-button-name']} glyph-label is-clipped`}>{status.display_name}</span>}
    </Button>
  ) : null;
  const settingsAction = status && !isReadOnly ? (
    <ToolButton
      icon={<SettingOutlined />}
      label={t('ranking.action.manage')}
      onClick={() => setIsManageOpen(true)}
      aria-haspopup="dialog"
      data-testid="ranking-manage-btn"
    />
  ) : null;

  return (
    <div className={cn('terminal-page', styles['ranking-page'])} data-testid="ranking-page">
      <RankingRolloverWatcher period={period} />
      <PageHeader
        title={t('ranking.title')}
        subtitle={seatLine}
        // A phone's top bar already refreshes the page, and the service's site is a desktop errand:
        // the head keeps the reader's own seat and its settings, on the status line's row.
        mobileActions={statusQuery.isPending ? (
          <Placeholder width={32} height={32} className="is-control" />
        ) : (primaryAction ?? seatAction ?? settingsAction) ? (
          <>
            {seatAction}
            {settingsAction}
            {primaryAction}
          </>
        ) : null}
        actions={(
          <>
            {status?.service_url && (
              <ToolButton
                icon={<ExternalLinkOutlined />}
                label={t('ranking.action.open_external')}
                href={status.service_url}
                target="_blank"
                rel="noopener noreferrer"
              />
            )}
            <RefreshButton
              onRefresh={() => {
                // One refresh at a time: a later one could otherwise land first and lose to the earlier one's guard.
                if (!refreshAllMutation.isPending) {
                  refreshAllMutation.mutate({
                    period,
                    startedAt: Date.now(),
                    fetchFull: isFullBoardNeeded,
                    openSpecialty,
                  });
                }
              }}
              isRefreshing={refreshAllMutation.isPending || isLeaderboardFetching}
            />
            {settingsAction}
            {seatAction}
            {primaryAction}
          </>
        )}
      />

      {statusNotice && <div data-testid="ranking-status-strip">{statusNotice}</div>}

      {statusQuery.isError && (
        <LoadFailure
          title={t('ranking.table.load_error_title')}
          error={statusQuery.error}
          onRetry={() => void statusQuery.refetch()}
        />
      )}

      <Panel
        className={styles['board-panel']}
        title={boardTabs}
        extra={isPhone ? undefined : periodControl}
      >
        {/* On a phone the period lives in the board's own bar; while the board failed to load it
            stands alone, so another period can still be chosen. */}
        {isPhone && isLeaderboardError && !leaderboard && (
          <div className={styles['board-bar']}>{periodControl}</div>
        )}
        {isLeaderboardError && !leaderboard ? (
          <LoadFailure
            title={t('ranking.table.load_error_title')}
            detail={leaderboardErrorDetail}
            onRetry={() => void refetchActiveLeaderboard()}
          />
        ) : !leaderboard ? (
          <LoadingRegion>
            <RankingBoardPlaceholder barEnd={isPhone ? periodControl : undefined} />
          </LoadingRegion>
        ) : (
          <div
            className={styles['board-body']}
            data-has-aside={!isSearching ? 'true' : undefined}
            data-fetching={isLeaderboardFetching ? 'true' : undefined}
          >
            {isLeaderboardError && (
              <LoadFailure
                tone="warning"
                title={t('ranking.table.load_error_title')}
                detail={leaderboardErrorDetail}
                onRetry={() => void refetchActiveLeaderboard()}
              />
            )}
            {/* The specialty boards stand beside the standings on a wide board and between the
                podium and the list on a narrow one, so they never push the list below its fold. */}
            <div className={styles['board-main']}>
              {!isSearching && (
                <RankingPodium board={board} entries={podiumEntries} myClientId={myClientId} onOpenSeat={openHeadlineSeat} />
              )}
              {!isSearching && myEntry && (
                <RankingMyStanding
                  board={board}
                  entries={myStandingEntries}
                  totalEntries={leaderboard.total_entries}
                  entry={myEntry}
                  neighbor={myNeighbor}
                  onLocate={locateMyRow}
                />
              )}
              <div className={styles['board-bar']}>
                {boardMeta}
                {isPhone && periodControl}
                {(leaderboard.total_entries > SEARCH_THRESHOLD || allEntries.length > SEARCH_THRESHOLD || searchText.trim() !== '') && (
                  <SearchInput
                    value={searchText}
                    onChange={setSearchText}
                    label={t('ranking.table.search_placeholder')}
                    className={styles['board-search']}
                    data-testid="ranking-search-input"
                  />
                )}
              </div>
              <RankingBoardList
                board={board}
                onOpenSeat={openHeadlineSeat}
                entries={filteredEntries}
                totalEntries={isSearching ? undefined : leaderboard.total_entries}
                hasMorePages={!isSearching && Boolean(hasMorePrimaryPages)}
                isLoadingMore={isSearching ? (!fullLeaderboardQuery.data && fullLeaderboardQuery.isFetching) : isFetchingMorePrimary}
                isLoadMoreError={!isSearching && isPrimaryNextPageError}
                isRefreshing={!isSearching && isPrimaryPagingPaused}
                onLoadMore={isSearching ? undefined : handleLoadMorePrimary}
                isSelfListed={isSelfListed}
                isSearching={isSearching}
                leaderMetric={allEntries[0]?.metric}
                myClientId={myClientId}
                myEntry={myEntry}
                emptyText={isSearching ? t('ranking.table.filter_empty_title') : t('ranking.table.empty_title')}
                resetKey={`${board}|${period}|${trimmedSearch}`}
                listRef={boardListRef}
              />
            </div>
            {!isSearching && (
              <aside className={styles['board-aside']}>
                <RankingSpecialties boards={specialtyReads} myClientId={myClientId} onOpen={openSpecialtyBoard} />
              </aside>
            )}
            <RankingAttribution />
          </div>
        )}
      </Panel>

      <RankingSeatDrawer
        entry={openSeat}
        board={board}
        isEntryFromCurrentBoard={Boolean(
          openSeatState
          && seatAnchor
          && openSeatState.sourceBoard === board
          && openSeatState.sourcePeriod === seatAnchor.period
          && openSeatState.sourceStart !== null
          && openSeatState.sourceStart === seatAnchor.start
          && openSeatState.sourceEnd === (seatAnchor.end ?? null),
        )}
        readings={readings}
        failedBoards={failedBoards}
        periodLabel={seatPeriodLabel || liveSeatPeriodLabel}
        myClientId={myClientId}
        withdraw={status && !isReadOnly && canWithdrawRanking(status) ? withdraw : undefined}
        onOpenBoard={openBoardFromSeat}
        onClose={handleCloseSeat}
        onWithdrawn={handleWithdrawnSeat}
      />

      <RankingSpecialtyModal
        board={openSpecialty}
        period={period}
        periodLabel={t(PERIOD_LABEL_KEYS[period])}
        myClientId={myClientId}
        isRefreshPending={refreshAllMutation.isPending}
        onOpenSeat={handleOpenSpecialtySeat}
        onClose={handleCloseSpecialty}
      />

      {status && !isReadOnly && (
        <>
          <RankingJoinModal
            open={joinModalMode !== null}
            mode={joinModalMode ?? 'join'}
            status={status}
            onClose={() => setJoinModalMode(null)}
            onStatusUpdated={handleStatusUpdated}
          />
          <RankingManageDrawer
            open={isManageOpen}
            status={status}
            onClose={() => setIsManageOpen(false)}
            onStatusUpdated={handleStatusUpdated}
            withdraw={withdraw}
            onOpenSyncModal={() => {
              setIsManageOpen(false);
              setJoinModalMode('sync');
            }}
          />
        </>
      )}
    </div>
  );
};
