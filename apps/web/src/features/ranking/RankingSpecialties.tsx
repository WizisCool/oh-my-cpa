import React from 'react';
import { useQueries } from '@tanstack/react-query';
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
  RANKING_SPECIALTY_BOARDS,
  rankingUTCDayStaleTime,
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
  const listed = board.entries.find((entry) => entry.client_id === myClientId);
  return listed?.rank ?? board.my_entry?.rank ?? null;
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
export const RankingSpecialties: React.FC<RankingSpecialtiesProps> = ({ boards, myClientId, onOpen }) => {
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
                  <RightOutlined className={styles['specialty-cue']} aria-hidden="true" />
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
};

interface RankingSpecialtyModalProps {
  board: RankingSpecialtyBoard | null;
  period: RankingPeriod;
  periodLabel: string;
  myClientId?: string;
  onOpenSeat: (entry: RankingLeaderboardEntry) => void;
  onClose: () => void;
}

/** One specialty board's full standings, opened from its card under the podium. */
export const RankingSpecialtyModal: React.FC<RankingSpecialtyModalProps> = ({
  board,
  period,
  periodLabel,
  myClientId,
  onOpenSeat,
  onClose,
}) => {
  const { t } = useI18n();
  // The modal keeps drawing the board it opened with while it closes.
  const [shownBoard, setShownBoard] = React.useState<RankingSpecialtyBoard>(board ?? 'cache');
  React.useEffect(() => {
    if (board) setShownBoard(board);
  }, [board]);
  const query = useQueries({
    queries: [{
      queryKey: QUERY_KEYS.rankingLeaderboard(shownBoard, period),
      queryFn: () => api.getRankingLeaderboard(shownBoard, period, false),
      staleTime: SPECIALTY_STALE_TIME,
      enabled: board !== null,
    }],
  })[0];
  const data = query.data;
  const entries = data?.entries ?? [];

  return (
    <AppModal
      open={board !== null}
      title={t(BOARD_LABEL_KEYS[shownBoard])}
      description={t(BOARD_FORMULA_KEYS[shownBoard])}
      onCancel={onClose}
      size="large"
      footer={null}
      data-testid="ranking-specialty-modal"
    >
      <div className={styles['specialty-modal']}>
        {!data && !query.isError && (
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
        {query.isError && !data ? (
          <LoadFailure title={t('ranking.table.load_error_title')} error={query.error} onRetry={() => void query.refetch()} />
        ) : !data ? (
          <LoadingRegion>
            <RankingStandingsPlaceholder rows={6} />
          </LoadingRegion>
        ) : (
          <>
            {query.isError && (
              <LoadFailure
                tone="warning"
                title={t('ranking.table.load_error_title')}
                error={query.error}
                onRetry={() => void query.refetch()}
              />
            )}
            <RankingBoardList
              board={shownBoard}
              onOpenSeat={onOpenSeat}
              entries={entries}
              isSelfListed={Boolean(myClientId && entries.some((entry) => entry.client_id === myClientId))}
              leaderMetric={entries[0]?.metric}
              myClientId={myClientId}
              myEntry={data.my_entry ?? null}
              emptyText={t('ranking.table.empty_title')}
            />
          </>
        )}
      </div>
    </AppModal>
  );
};
