import React from 'react';
import { useQueries } from '@tanstack/react-query';
import { api } from '../../api/client';
import { QUERY_KEYS } from '../../api/queryKeys';
import { AppModal } from '../../components/common/AppModal';
import { MetaLine } from '../../components/common/MetaLine';
import { RankingStandingsPlaceholder } from '../../components/common/PageLoading';
import { LoadingRegion, Placeholder } from '../../components/common/Placeholder';
import { Tag } from '../../components/common/Tag';
import { LoadFailure } from '../../components/feedback';
import { RightOutlined } from '../../components/icons';
import { useI18n } from '../../i18n';
import {
  BOARD_METRIC_KIND,
  formatRankingMetric,
  rankingUTCDayStaleTime,
  type RankingBoard,
  type RankingLeaderboardResponse,
  type RankingPeriod,
} from '../../types/ranking';
import { useTokenDisplayStyle } from '../../types/tokenDisplayContext';
import { RankingAvatar } from './RankingAvatar';
import { BOARD_FORMULA_KEYS, BOARD_LABEL_KEYS, RankingBoardList } from './RankingBoardList';
import { RankingPlaceBadge } from './RankingPodium';
import styles from './RankingPage.module.css';

/** The quality parts of the overall score, each also ranked on its own. */
export const SPECIALTY_BOARDS = ['cache', 'success', 'ttft'] as const satisfies readonly RankingBoard[];
const SPECIALTY_STALE_TIME = rankingUTCDayStaleTime(60_000);
export type RankingSpecialty = (typeof SPECIALTY_BOARDS)[number];

export function isRankingSpecialty(board: RankingBoard): board is RankingSpecialty {
  return (SPECIALTY_BOARDS as readonly RankingBoard[]).includes(board);
}

function rankOf(board: RankingLeaderboardResponse | undefined, myClientId: string | undefined): number | null {
  if (!board || !myClientId) return null;
  const listed = board.entries.find((entry) => entry.client_id === myClientId);
  return listed?.rank ?? board.my_entry?.rank ?? null;
}

interface RankingSpecialtiesProps {
  period: RankingPeriod;
  myClientId?: string;
  onOpen: (board: RankingSpecialty) => void;
}

/**
 * The overall board's specialty boards, read as category leaders under its podium: each card names
 * the board, its leader and reading, and where the reader stands on it. Pressing a card opens the
 * board's full standings over the page, which stays as it was underneath.
 */
export const RankingSpecialties: React.FC<RankingSpecialtiesProps> = ({ period, myClientId, onOpen }) => {
  const { t, lang } = useI18n();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const queries = useQueries({
    queries: SPECIALTY_BOARDS.map((board) => ({
      queryKey: QUERY_KEYS.rankingLeaderboard(board, period),
      queryFn: () => api.getRankingLeaderboard(board, period, false),
      staleTime: SPECIALTY_STALE_TIME,
      placeholderData: (prev: RankingLeaderboardResponse | undefined) => prev,
    })),
  });
  const pointsUnit = t('ranking.boards.points_unit');

  return (
    <section className={styles['specialties']} aria-labelledby="ranking-specialties-heading" data-testid="ranking-specialties">
      <h3 id="ranking-specialties-heading" className={styles['specialties-heading']}>{t('ranking.specialty.heading')}</h3>
      <ul className={styles['specialty-list']}>
        {SPECIALTY_BOARDS.map((board, index) => {
          const data = queries[index]?.data;
          const leader = data?.entries[0];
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
                  <span className={styles['specialty-label']}>{t(BOARD_LABEL_KEYS[board])}</span>
                  {myRank !== null && (
                    <span className={styles['specialty-mine']}>
                      <Tag tone="accent" size="small">{t('ranking.table.you_tag')}</Tag>
                      {t('ranking.specialty.rank', { rank: String(myRank) })}
                    </span>
                  )}
                  <RightOutlined className={styles['specialty-cue']} aria-hidden="true" />
                </span>
                {/* The leader's line keeps its height while the board loads, stands empty or fails. */}
                <span className={styles['specialty-leader']}>
                  {leader ? (
                    <>
                      <span className={styles['stand-avatar']}>
                        <RankingAvatar avatarUrl={leader.avatar_url} avatarId={leader.avatar_id} name={leader.display_name} size={28} />
                        <RankingPlaceBadge place={1} />
                      </span>
                      <span className={styles['specialty-name']}>{leader.display_name}</span>
                      <span className={styles['specialty-value']}>
                        {formatRankingMetric(leader.metric, BOARD_METRIC_KIND[board], { style: tokenStyle, lang, pointsUnit })}
                      </span>
                    </>
                  ) : data ? (
                    <span className={styles['specialty-empty']}>{t('ranking.specialty.empty')}</span>
                  ) : queries[index]?.isError ? (
                    // The card still opens its board, whose own read offers the retry.
                    <span className={styles['specialty-empty']}>{t('ranking.table.load_error_title')}</span>
                  ) : (
                    <>
                      <Placeholder width={28} height={28} className="is-circle" />
                      <span className={styles['specialty-name']}>
                        <Placeholder width="64%" className="placeholder-line" />
                      </span>
                      <Placeholder width={48} className="placeholder-line" />
                    </>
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
  board: RankingSpecialty | null;
  period: RankingPeriod;
  periodLabel: string;
  myClientId?: string;
  onClose: () => void;
}

/** One specialty board's full standings, opened from its card under the overall podium. */
export const RankingSpecialtyModal: React.FC<RankingSpecialtyModalProps> = ({
  board,
  period,
  periodLabel,
  myClientId,
  onClose,
}) => {
  const { t } = useI18n();
  // The modal keeps drawing the board it opened with while it closes.
  const [shownBoard, setShownBoard] = React.useState<RankingSpecialty>(board ?? 'cache');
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
            <RankingStandingsPlaceholder board="single" rows={6} />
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
