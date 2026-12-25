import React from 'react';
import { useInfiniteQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { AppModal } from '../../shared/components/common/AppModal';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { RankingStandingsPlaceholder } from '../../shared/components/common/PageLoading';
import { LoadingRegion, Placeholder } from '../../shared/components/common/Placeholder';
import { Tag } from '../../shared/components/common/Tag';
import { LoadFailure } from '../../shared/components/feedback';
import { RightOutlined } from '../../shared/components/icons';
import { useI18n } from '../../shared/i18n';
import {
  RANKING_PAGE_SIZE,
  RANKING_SPECIALTY_BOARDS,
  hasRankingSnapshotMismatch,
  mergeRankingLeaderboardPages,
  nextRankingPageOffset,
  rankingUTCDayStaleTime,
  type RankingBoard,
  type RankingLeaderboardEntry,
  type RankingLeaderboardResponse,
  type RankingPeriod,
  type RankingSpecialtyBoard,
} from '../../shared/types/ranking';
import { RankingAvatar } from './RankingAvatar';
import { BOARD_FORMULA_KEYS, BOARD_LABEL_KEYS, RankingBoardList } from './RankingBoardList';
import { useRankingFormat } from './useRankingFormat';
import styles from './RankingPage.module.css';

const SPECIALTY_STALE_TIME = rankingUTCDayStaleTime(30_000);

function rankOf(board: RankingLeaderboardResponse | undefined, myClientId: string | undefined): number | null {
  if (!board || !myClientId) return null;
  if (board.my_entry && board.my_entry.client_id === myClientId) return board.my_entry.rank;
  const listed = board.entries.find((entry) => entry.client_id === myClientId);
  return listed?.rank ?? board.my_entry?.rank ?? null;
}

function isClientListed(entries: readonly RankingLeaderboardEntry[], myClientId: string | undefined, myEntry: RankingLeaderboardEntry | null | undefined): boolean {
  if (!myClientId) return false;
  if (myEntry && myEntry.rank >= 1 && myEntry.rank <= entries.length && entries[myEntry.rank - 1]?.client_id === myClientId) {
    return true;
  }
  return entries.some((entry) => entry.client_id === myClientId);
}

export interface RankingSpecialtyRead {
  data?: RankingLeaderboardResponse;
  isError: boolean;
}

interface RankingSpecialtiesProps {
  boards: Readonly<Record<RankingSpecialtyBoard, RankingSpecialtyRead>>;
  myClientId?: string;
  onOpen: (board: RankingSpecialtyBoard) => void;
}

const PLACES = [1, 2, 3] as const;

/**
 * The specialty boards, read as category leaders beside either headline board: each card names the
 * board, its three places with their readings, and where the reader stands on it. Pressing a card
 * opens the board's full standings over the page, which stays as it was underneath.
 */
export const RankingSpecialties: React.FC<RankingSpecialtiesProps> = React.memo(({ boards, myClientId, onOpen }) => {
  const { t } = useI18n();
  const format = useRankingFormat();

  return (
    <section className={styles['specialties']} aria-labelledby="ranking-specialties-heading" data-testid="ranking-specialties">
      <h3 id="ranking-specialties-heading" className={styles['specialties-heading']}>{t('ranking.specialty.heading')}</h3>
      <ul className={styles['specialty-list']}>
        {RANKING_SPECIALTY_BOARDS.map((board) => {
          const { data, isError } = boards[board];
          const top = data?.entries.slice(0, 3) ?? [];
          const myRank = rankOf(data, myClientId);
          return (
            <li key={board} className={styles['specialty-item']}>
              <button
                type="button"
                className={styles['specialty']}
                onClick={() => onOpen(board)}
                aria-haspopup="dialog"
                data-testid={`ranking-specialty-${board}`}
              >
                <span className={styles['specialty-head']}>
                  <span className={`${styles['specialty-label']} glyph-label is-clipped`}>{t(BOARD_LABEL_KEYS[board])}</span>
                  {myRank !== null && (
                    <span className={styles['specialty-mine']}>
                      <Tag tone="accent" size="small">{t('ranking.table.you_tag')}</Tag>
                      {t('ranking.specialty.rank', { rank: String(myRank) })}
                    </span>
                  )}
                  <RightOutlined className={`rtl-mirror ${styles['specialty-cue']}`} aria-hidden="true" />
                </span>
                {/* The three places keep their height while the board loads, stands empty or fails. */}
                <span className={styles['specialty-places']}>
                  {top.length > 0 ? top.map((entry) => {
                    const reading = format(board, entry.metric);
                    return (
                      <span
                        key={entry.client_id}
                        className={styles['specialty-place']}
                        data-podium={entry.rank <= 3 ? entry.rank : undefined}
                        data-self={myClientId && entry.client_id === myClientId ? 'true' : undefined}
                      >
                        <span className={styles['rank']} data-medal={entry.rank <= 3 ? entry.rank : undefined}>{entry.rank}</span>
                        <RankingAvatar avatarUrl={entry.avatar_url} avatarId={entry.avatar_id} name={entry.display_name} size={20} />
                        <span className={styles['specialty-name']}>{entry.display_name}</span>
                        <span className={styles['specialty-value']} data-tip={reading.tip}>{reading.shown}</span>
                      </span>
                    );
                  }) : data ? (
                    <span className={styles['specialty-empty']}>{t('ranking.specialty.empty')}</span>
                  ) : isError ? (
                    // The card still opens its board, whose own read offers the retry.
                    <span className={styles['specialty-empty']}>{t('ranking.table.load_error_title')}</span>
                  ) : (
                    PLACES.map((place) => (
                      <span key={place} className={styles['specialty-place']}>
                        <Placeholder width={24} height={24} className="is-circle" />
                        <Placeholder width={20} height={20} className="is-circle" />
                        <span className={styles['specialty-name']}>
                          <Placeholder width={`${64 - place * 8}%`} className="placeholder-line" />
                        </span>
                        <Placeholder width={48} className="placeholder-line" />
                      </span>
                    ))
                  )}
                </span>
              </button>
            </li>
          );
        })}
      </ul>
    </section>
  );
});

export interface RankingSeatSource {
  board: RankingBoard;
  period: RankingPeriod;
  start: string;
  end: string | null;
}

interface RankingSpecialtyModalProps {
  board: RankingSpecialtyBoard | null;
  period: RankingPeriod;
  periodLabel: string;
  myClientId?: string;
  isRefreshPending?: boolean;
  onOpenSeat: (entry: RankingLeaderboardEntry, source?: RankingSeatSource) => void;
  onClose: () => void;
}

/** One specialty board's standings, opened from its card under the podium. */
export const RankingSpecialtyModal: React.FC<RankingSpecialtyModalProps> = React.memo(({
  board,
  period,
  periodLabel,
  myClientId,
  isRefreshPending = false,
  onOpenSeat,
  onClose,
}) => {
  const { t } = useI18n();
  const queryClient = useQueryClient();
  // Keep the last opened board while the modal plays its closing transition.
  const [lastBoard, setLastBoard] = React.useState<RankingSpecialtyBoard>(board ?? 'cache');
  React.useEffect(() => {
    if (board) setLastBoard(board);
  }, [board]);
  const shownBoard = board ?? lastBoard;
  const modalScope = `${shownBoard}|${period}`;

  const pagesQuery = useInfiniteQuery({
    queryKey: QUERY_KEYS.rankingLeaderboardPages(shownBoard, period),
    initialPageParam: 0,
    queryFn: ({ pageParam }) => api.getRankingLeaderboard(shownBoard, period, false, RANKING_PAGE_SIZE, pageParam),
    getNextPageParam: (lastPage, allPages, lastPageParam) =>
      nextRankingPageOffset(lastPage, allPages, lastPageParam, RANKING_PAGE_SIZE),
    staleTime: SPECIALTY_STALE_TIME,
    enabled: board !== null,
  });
  const {
    hasNextPage,
    isFetching,
    isFetchingNextPage,
    isFetchNextPageError,
    fetchNextPage,
  } = pagesQuery;
  const isRefetchingPages = isRefreshPending || (isFetching && !isFetchingNextPage);

  // If the server snapshot rolled between pages, drop the mismatched tail and refetch from offset 0
  // while keeping page 0 visible so the modal never stitches mixed snapshots or flashes ranks 51+.
  const hasSnapshotMismatch = hasRankingSnapshotMismatch(pagesQuery.data?.pages);
  React.useEffect(() => {
    if (!hasSnapshotMismatch || isFetching || isRefreshPending) return;
    const key = QUERY_KEYS.rankingLeaderboardPages(shownBoard, period);
    const firstPage = pagesQuery.data?.pages[0];
    queryClient.setQueryData(key, firstPage ? { pages: [firstPage], pageParams: [0] } : undefined);
    void queryClient.refetchQueries({ queryKey: key, exact: true });
  }, [hasSnapshotMismatch, isFetching, isRefreshPending, pagesQuery.data?.pages, period, queryClient, shownBoard]);

  const handleLoadMore = React.useCallback(() => {
    if (!hasNextPage || isFetching || isRefreshPending) return;
    void fetchNextPage();
  }, [fetchNextPage, hasNextPage, isFetching, isRefreshPending]);

  const data = React.useMemo(
    () => mergeRankingLeaderboardPages(pagesQuery.data?.pages),
    [pagesQuery.data?.pages],
  );
  const handleOpenRowSeat = React.useCallback((entry: RankingLeaderboardEntry) => {
    onOpenSeat(entry, data ? {
      board: data.board,
      period: data.period,
      start: data.start,
      end: data.end ?? null,
    } : undefined);
  }, [data, onOpenSeat]);
  const isError = pagesQuery.isError && !isFetchNextPageError;
  const error = pagesQuery.error;
  const entries = data?.entries ?? [];
  const isSelfListed = React.useMemo(
    () => Boolean(myClientId && ((data?.my_entry && data.my_entry.rank >= 1 && data.my_entry.rank <= data.total_entries) || isClientListed(entries, myClientId, data?.my_entry))),
    [data?.my_entry, data?.total_entries, entries, myClientId],
  );

  return (
    <AppModal
      open={board !== null}
      title={t(BOARD_LABEL_KEYS[shownBoard])}
      description={t(BOARD_FORMULA_KEYS[shownBoard])}
      onCancel={onClose}
      size="large"
      footer={null}
      destroyOnHidden
      data-testid="ranking-specialty-modal"
    >
      <div className={styles['specialty-modal']}>
        {!data && !isError && (
          <span className={styles['specialty-modal-meta-pending']}>
            <Placeholder width={160} className="placeholder-line is-meta" />
          </span>
        )}
        {data && (
          <MetaLine tone="quiet">
            <span>{periodLabel}</span>
            <span>
              {data.total_entries === 1
                ? t('ranking.table.participants_one')
                : t('ranking.table.participants_count', { count: String(data.total_entries) })}
            </span>
          </MetaLine>
        )}
        {isError && !data ? (
          <LoadFailure title={t('ranking.table.load_error_title')} error={error} onRetry={() => void pagesQuery.refetch()} />
        ) : !data ? (
          <LoadingRegion>
            <RankingStandingsPlaceholder rows={6} />
          </LoadingRegion>
        ) : (
          <>
            {isError && (
              <LoadFailure
                tone="warning"
                title={t('ranking.table.load_error_title')}
                error={error}
                onRetry={() => void pagesQuery.refetch()}
              />
            )}
            <RankingBoardList
              board={shownBoard}
              onOpenSeat={handleOpenRowSeat}
              entries={entries}
              totalEntries={data.total_entries}
              hasMorePages={Boolean(hasNextPage)}
              isLoadingMore={isFetchingNextPage}
              isLoadMoreError={isFetchNextPageError}
              isRefreshing={isRefetchingPages}
              onLoadMore={handleLoadMore}
              isSelfListed={isSelfListed}
              leaderMetric={entries[0]?.metric}
              myClientId={myClientId}
              myEntry={data.my_entry ?? null}
              emptyText={t('ranking.table.empty_title')}
              resetKey={modalScope}
            />
          </>
        )}
      </div>
    </AppModal>
  );
});
