import React from 'react';
import { useMutation, useQueries, useQuery, useQueryClient, type UseQueryResult } from '@tanstack/react-query';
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
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import { isDemoMode } from '../../shared/types/demoMode';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import {
  RANKING_BOARDS,
  RANKING_PERIODS,
  RANKING_PRIMARY_BOARDS,
  RANKING_SPECIALTY_BOARDS,
  describeRankingRollover,
  describeRankingWindow,
  filterRankingEntries,
  formatRankingCount,
  formatRankingExactCount,
  formatRankingUTCDay,
  indexRankingReadings,
  isRankingPeriod,
  isRankingSpecialtyBoard,
  rankingParticipationTone,
  rankingUTCDayStaleTime,
  type RankingBoard,
  type RankingLeaderboardEntry,
  type RankingLeaderboardResponse,
  type RankingPeriod,
  type RankingPrimaryBoard,
  type RankingSpecialtyBoard,
  type RankingStatus,
} from '../../shared/types/ranking';
import dayjs, { formatTimeZoneOffset } from '../../shared/utils/time';
import { useTimeZone } from '../../shared/utils/TimeZoneProvider';
import { RankingAvatar } from './RankingAvatar';
import { BOARD_FORMULA_KEYS, BOARD_LABEL_KEYS, RankingBoardList } from './RankingBoardList';
import { RankingAttribution } from './RankingMark';
import { RankingPodium } from './RankingPodium';
import { RankingJoinModal } from './RankingJoinModal';
import { RankingManageDrawer } from './RankingManageDrawer';
import { canWithdrawRanking, useRankingWithdraw } from './RankingWithdrawAction';
import { RankingMyStanding, RankingSeatDrawer } from './RankingSeatDrawer';
import { RankingSpecialties, RankingSpecialtyModal, type RankingSpecialtyRead } from './RankingSpecialties';
import styles from './RankingPage.module.css';

/** The headline board a URL without one opens, and the one a retired board's link lands on. */
const DEFAULT_BOARD: RankingPrimaryBoard = 'usage';

/** Each board's standings and whether its read failed; a stable reference keeps the result memoized. */
function selectBoardReads(results: UseQueryResult<RankingLeaderboardResponse>[]): RankingSpecialtyRead[] {
  return results.map((result) => ({ data: result.data, isError: result.isError }));
}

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

type JoinMode = 'join' | 'rejoin' | 'sync';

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
  const [joinModalMode, setJoinModalMode] = React.useState<JoinMode | null>(null);
  const [isManageOpen, setIsManageOpen] = React.useState(false);
  const [openSeat, setOpenSeat] = React.useState<RankingLeaderboardEntry | null>(null);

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
  // view and flashes once so the eye lands on it.
  const boardBodyRef = React.useRef<HTMLDivElement>(null);
  const [locateRequest, setLocateRequest] = React.useState(0);
  const locateMyRow = React.useCallback(() => setLocateRequest((count) => count + 1), []);
  React.useEffect(() => {
    if (locateRequest === 0) return undefined;
    const row = boardBodyRef.current?.querySelector<HTMLElement>('[role="row"][data-self]');
    if (!row) return undefined;
    const isReduced = document.documentElement.dataset.reducedMotion === 'true';
    row.scrollIntoView({ block: 'center', behavior: isReduced ? 'auto' : 'smooth' });
    row.dataset.flash = 'true';
    const timer = window.setTimeout(() => delete row.dataset.flash, 1600);
    return () => {
      window.clearTimeout(timer);
      delete row.dataset.flash;
    };
  }, [locateRequest]);

  // A seat's drawer leads on to any board it names: a headline board takes the page, a specialty
  // board opens over it.
  const openBoardFromSeat = React.useCallback((next: RankingBoard) => {
    setOpenSeat(null);
    if (isRankingSpecialtyBoard(next)) openSpecialtyBoard(next);
    else setParam('board', next, DEFAULT_BOARD);
  }, [openSpecialtyBoard, setParam]);

  const statusQuery = useQuery({
    queryKey: QUERY_KEYS.rankingStatus,
    queryFn: () => api.getRankingStatus(),
    staleTime: STATUS_STALE_TIME,
  });

  const leaderboardQuery = useQuery({
    queryKey: QUERY_KEYS.rankingLeaderboard(board, period),
    queryFn: () => api.getRankingLeaderboard(board, period, false),
    staleTime: LEADERBOARD_STALE_TIME,
    // Only the same board may stand in while another period loads: a usage board's
    // token counts must never be drawn as spend.
    placeholderData: (prev) => (prev?.board === board ? prev : undefined),
  });

  // Every board of the period is read together: the specialty cards show their leaders, and each
  // headline standing reads the seat's figures on the other boards beside its own.
  const boardReads = useQueries({
    queries: RANKING_BOARDS.map((item) => ({
      queryKey: QUERY_KEYS.rankingLeaderboard(item, period),
      queryFn: () => api.getRankingLeaderboard(item, period, false),
      staleTime: LEADERBOARD_STALE_TIME,
    })),
    combine: selectBoardReads,
  });

  // A refresh writes back to the boards it asked for, and never over a status a seat action
  // published while it was on its way.
  const refreshAllMutation = useMutation({
    // Each read lands on its own: one board failing never throws away the others' fresh standings.
    mutationFn: async (target: { period: RankingPeriod; startedAt: number }) => {
      const [nextStatus, ...nextBoards] = await Promise.allSettled([
        api.getRankingStatus(),
        ...RANKING_BOARDS.map((item) => api.getRankingLeaderboard(item, target.period, true)),
      ]);
      return { nextStatus, nextBoards };
    },
    onSuccess: ({ nextStatus, nextBoards }, target) => {
      const statusUpdatedAt = queryClient.getQueryState(QUERY_KEYS.rankingStatus)?.dataUpdatedAt ?? 0;
      if (nextStatus.status === 'fulfilled' && statusUpdatedAt <= target.startedAt) {
        queryClient.setQueryData(QUERY_KEYS.rankingStatus, nextStatus.value);
      }
      for (const next of nextBoards) {
        if (next.status !== 'fulfilled') continue;
        // A withdrawal or sync that landed meanwhile already refetched this board; keep its newer standings.
        const key = QUERY_KEYS.rankingLeaderboard(next.value.board, target.period);
        const boardUpdatedAt = queryClient.getQueryState(key)?.dataUpdatedAt ?? 0;
        if (boardUpdatedAt <= target.startedAt) queryClient.setQueryData(key, next.value);
      }
      const failure = [nextStatus, ...nextBoards].find((result) => result.status === 'rejected');
      if (failure?.status === 'rejected') toast.error(describeError(failure.reason));
    },
  });

  const handleStatusUpdated = React.useCallback((next: RankingStatus) => {
    // A read already on its way predates the action; cancelling it keeps it from landing over this.
    void queryClient.cancelQueries({ queryKey: QUERY_KEYS.rankingStatus, exact: true });
    queryClient.setQueryData(QUERY_KEYS.rankingStatus, next);
  }, [queryClient]);
  const withdraw = useRankingWithdraw(handleStatusUpdated);

  const status = statusQuery.data;
  const leaderboard = leaderboardQuery.data;
  const isReadOnly = isDemo || Boolean(status?.is_demo);
  const myClientId = leaderboard?.my_client_id || status?.client_id;
  const myEntry = leaderboard?.my_entry ?? null;
  const allEntries = React.useMemo(() => leaderboard?.entries ?? [], [leaderboard?.entries]);
  const filteredEntries = React.useMemo(() => filterRankingEntries(allEntries, searchText), [allEntries, searchText]);
  const isSelfListed = Boolean(myClientId && allEntries.some((entry) => entry.client_id === myClientId));
  const isSearching = searchText.trim() !== '';
  // Readings come from the period the drawn standings cover, so a board standing in for the period
  // being loaded never borrows the new period's figures.
  const shownPeriod = leaderboard?.period ?? period;
  const readings = React.useMemo(
    () => indexRankingReadings(boardReads.map((read) => read.data), shownPeriod),
    [boardReads, shownPeriod],
  );
  // A board whose read failed with nothing to show tells the drawer so, rather than loading forever.
  const failedBoards = React.useMemo(
    () => new Set(RANKING_BOARDS.filter((item, index) => boardReads[index]?.isError && !readings[item])),
    [boardReads, readings],
  );
  const specialtyReads = React.useMemo(() => {
    const reads = {} as Record<RankingSpecialtyBoard, RankingSpecialtyRead>;
    for (const item of RANKING_SPECIALTY_BOARDS) reads[item] = boardReads[RANKING_BOARDS.indexOf(item)];
    return reads;
  }, [boardReads]);

  // Periods cut on UTC boundaries, which rarely fall at a reader's own midnight; the board says when
  // the next cut lands, and takes the new period's standings once it has (the server never serves a
  // copy fetched before the cut).
  const nowMS = useVisibleNow();
  const zone = useTimeZone();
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
  const rolloverTip = rollover ? (() => {
    const offset = formatTimeZoneOffset(zone, rollover.atMS);
    return tipCard({
      heading: t('ranking.rollover.tip_heading'),
      rows: [
        { label: 'UTC', value: dayjs(rollover.atMS).tz('UTC').format('MM-DD HH:mm') },
        offset && offset !== 'UTC+0' ? { label: offset, value: dayjs(rollover.atMS).format('MM-DD HH:mm') } : null,
      ].filter((row): row is { label: string; value: string } => row !== null),
      notes: [t('ranking.rollover.tip_note')],
    });
  })() : {};
  const boardMeta = leaderboard ? (
    <MetaLine tone="quiet" className={styles['board-meta']}>
      <span>
        {leaderboard.total_entries === 1
          ? t('ranking.table.participants_one')
          : t('ranking.table.participants_count', { count: String(leaderboard.total_entries) })}
      </span>
      {/* A phone keeps the count beside the period; the window and the update time stay on wider screens. */}
      {!isPhone && boardWindow && <span>{t(boardWindow.key, boardWindow.params)}</span>}
      {rollover && (
        // Focusable, so the cut's exact instants reach the keyboard as they reach the pointer.
        <span className={styles['board-rollover']} tabIndex={0} data-testid="ranking-rollover" {...rolloverTip}>
          {t(rollover.phraseKey, { countdown: t(rollover.countdown.key, rollover.countdown.params) })}
        </span>
      )}
      {leaderboard.generated_at && !isPhone && (
        <span>{t('ranking.table.updated_at', { time: dayjs(leaderboard.generated_at).format('HH:mm') })}</span>
      )}
    </MetaLine>
  ) : null;

  const leaderboardErrorDetail = leaderboardQuery.isError
    ? apiErrorCode(leaderboardQuery.error) === 'ranking_unavailable'
      ? t('ranking.table.load_error_unavailable')
      : describeError(leaderboardQuery.error)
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
            <TabsTrigger key={item} value={item} className={styles['board-tab']}>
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
  const seatAction = status && mySeatEntry ? (
    <Button
      className={isPhone ? undefined : styles['seat-button']}
      size={isPhone ? 'icon' : 'default'}
      icon={(
        <span className={styles['seat-button-avatar']} data-tone={seatTone}>
          <RankingAvatar avatarUrl={status.avatar_url} avatarId={status.avatar_id} name={status.display_name ?? ''} size={20} />
        </span>
      )}
      onClick={() => setOpenSeat(mySeatEntry)}
      aria-label={t('ranking.action.seat_label', { name: status.display_name ?? '' })}
      aria-haspopup="dialog"
      data-testid="ranking-seat-btn"
    >
      {!isPhone && <span className={styles['seat-button-name']}>{status.display_name}</span>}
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
                if (!refreshAllMutation.isPending) refreshAllMutation.mutate({ period, startedAt: Date.now() });
              }}
              isRefreshing={refreshAllMutation.isPending || leaderboardQuery.isFetching}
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
        {isPhone && leaderboardQuery.isError && !leaderboard && (
          <div className={styles['board-bar']}>{periodControl}</div>
        )}
        {leaderboardQuery.isError && !leaderboard ? (
          <LoadFailure
            title={t('ranking.table.load_error_title')}
            detail={leaderboardErrorDetail}
            onRetry={() => void leaderboardQuery.refetch()}
          />
        ) : !leaderboard ? (
          <LoadingRegion>
            <RankingBoardPlaceholder barEnd={isPhone ? periodControl : undefined} />
          </LoadingRegion>
        ) : (
          <div ref={boardBodyRef} className={styles['board-body']} data-fetching={leaderboardQuery.isFetching ? 'true' : undefined}>
            {leaderboardQuery.isError && (
              <LoadFailure
                tone="warning"
                title={t('ranking.table.load_error_title')}
                detail={leaderboardErrorDetail}
                onRetry={() => void leaderboardQuery.refetch()}
              />
            )}
            {/* The specialty boards stand beside the standings on a wide board and between the
                podium and the list on a narrow one, so they never push the list below its fold. */}
            <div className={styles['board-main']}>
              {!isSearching && (
                <RankingPodium board={board} entries={allEntries} myClientId={myClientId} onOpenSeat={setOpenSeat} />
              )}
              {!isSearching && myEntry && (
                <RankingMyStanding board={board} entries={allEntries} entry={myEntry} onLocate={locateMyRow} />
              )}
              <div className={styles['board-bar']}>
                {boardMeta}
                {isPhone && periodControl}
                {(allEntries.length > SEARCH_THRESHOLD || isSearching) && (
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
                onOpenSeat={setOpenSeat}
                entries={filteredEntries}
                isSelfListed={isSelfListed}
                leaderMetric={allEntries[0]?.metric}
                myClientId={myClientId}
                myEntry={myEntry}
                emptyText={isSearching ? t('ranking.table.filter_empty_title') : t('ranking.table.empty_title')}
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
        readings={readings}
        failedBoards={failedBoards}
        periodLabel={boardWindow
          ? `${t(PERIOD_LABEL_KEYS[shownPeriod])} (${t(boardWindow.key, boardWindow.params)})`
          : t(PERIOD_LABEL_KEYS[shownPeriod])}
        myClientId={myClientId}
        withdraw={status && !isReadOnly && canWithdrawRanking(status) ? withdraw : undefined}
        onOpenBoard={openBoardFromSeat}
        onClose={() => setOpenSeat(null)}
        onWithdrawn={(clientId) => setOpenSeat((current) => (current?.client_id === clientId ? null : current))}
      />

      <RankingSpecialtyModal
        board={openSpecialty}
        period={period}
        periodLabel={t(PERIOD_LABEL_KEYS[period])}
        myClientId={myClientId}
        onOpenSeat={(entry) => {
          setParam('specialty', null, null);
          setOpenSeat(entry);
        }}
        onClose={() => setParam('specialty', null, null)}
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
