import React from 'react';
import { AppDrawer } from '../../shared/components/common/AppDrawer';
import { Placeholder } from '../../shared/components/common/Placeholder';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { Tag } from '../../shared/components/common/Tag';
import {
  ArrowDownOutlined,
  ArrowUpOutlined,
  BarChartOutlined,
  CrownOutlined,
  DollarOutlined,
  FieldTimeOutlined,
  LayersOutlined,
  RightOutlined,
  SafetyCertificateOutlined,
  SwapOutlined,
} from '../../shared/components/icons';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useI18n } from '../../shared/i18n';
import {
  RANKING_BOARDS,
  computeRankingMetricRatio,
  rankingNeighborGap,
  rankingTopPercent,
  type RankingBoard,
  type RankingLeaderboardEntry,
  type RankingNeighborGap,
  type RankingPrimaryBoard,
  type RankingReadings,
} from '../../shared/types/ranking';
import { RankingAvatar } from './RankingAvatar';
import { BOARD_LABEL_KEYS, BOARD_METRIC_KEYS } from './RankingBoardList';
import { RankingPlaceBadge } from './RankingPodium';
import { RankingClientList } from './rankingClients';
import { RankingWithdrawAction, type RankingWithdraw } from './RankingWithdrawAction';
import { useRankingFormat } from './useRankingFormat';
import styles from './RankingPage.module.css';

const BOARD_ICONS: Record<RankingBoard, React.ReactNode> = {
  cost: <DollarOutlined />,
  usage: <BarChartOutlined />,
  cache: <LayersOutlined />,
  success: <SafetyCertificateOutlined />,
  ttft: <FieldTimeOutlined />,
};

/** The place on a board as one short tag: the race the seat is in, in the board's own reading. */
function useGapTag(board: RankingPrimaryBoard, gap: RankingNeighborGap | null) {
  const { t } = useI18n();
  const format = useRankingFormat();
  if (!gap) return null;
  const rank = String(gap.neighbor.rank);
  if (gap.kind === 'tied') {
    return { icon: <SwapOutlined />, text: t('ranking.mine.tied', { rank }) };
  }
  const amount = format(board, gap.gap).shown;
  return gap.kind === 'ahead'
    ? { icon: <CrownOutlined />, text: t('ranking.mine.ahead', { rank, gap: amount }) }
    : { icon: <ArrowUpOutlined />, text: t('ranking.mine.behind', { rank, gap: amount }) };
}

interface RankingMyStandingProps {
  board: RankingPrimaryBoard;
  entries: readonly RankingLeaderboardEntry[];
  totalEntries?: number;
  entry: RankingLeaderboardEntry;
  neighbor?: RankingLeaderboardEntry | null;
  onLocate: () => void;
}

/**
 * The reader's own place, said once under the podium at the weight of a standing: the place on the
 * list's own coin, the reading, the race to the place above (with the face of the seat they are
 * chasing) and how far up the board they stand. Pressing it brings their row into view below.
 */
export const RankingMyStanding: React.FC<RankingMyStandingProps> = React.memo(({ board, entries, totalEntries, entry, neighbor, onLocate }) => {
  const { t } = useI18n();
  const format = useRankingFormat();
  const gap = React.useMemo(
    () => rankingNeighborGap(entries, entry.client_id, board, entry, neighbor),
    [board, entries, entry, neighbor],
  );
  const gapTag = useGapTag(board, gap);
  const reading = format(board, entry.metric);
  const top = rankingTopPercent(entry.rank, totalEntries ?? entries.length);
  const place = entry.rank <= 3 ? entry.rank : undefined;
  // A phone gives the banner two rows, so the face can stand as tall as both lines beside it.
  const isPhone = useIsPhoneViewport();

  return (
    <button
      type="button"
      className={styles['mine']}
      onClick={onLocate}
      data-place={place}
      data-testid="ranking-my-standing"
    >
      <span className={styles['stand-avatar']}>
        <RankingAvatar avatarUrl={entry.avatar_url} avatarId={entry.avatar_id} name={entry.display_name} size={isPhone ? 40 : 24} />
      </span>
      {/* One line on a wide board; on a phone the label and place stack beside the face with the
          reading at the trailing edge, and the tags take the full width under them. */}
      <span className={styles['mine-main']}>
        <span className={styles['mine-line']}>
          <span className={styles['mine-label']}>{t('ranking.seat.mine')}</span>
          <span className={styles['mine-place']}>{t('ranking.specialty.rank', { rank: String(entry.rank) })}</span>
        </span>
        <span className={styles['mine-tags']}>
          {gapTag && (
            <Tag size="small" icon={gapTag.icon} data-testid="ranking-my-gap">
              {gap && gap.kind !== 'ahead' && (
                <RankingAvatar
                  avatarUrl={gap.neighbor.avatar_url}
                  avatarId={gap.neighbor.avatar_id}
                  name={gap.neighbor.display_name}
                  size={14}
                />
              )}
              {gapTag.text}
            </Tag>
          )}
          {top !== null && (
            <Tag size="small" className={styles['medal-tag']} data-medal={place}>
              {t('ranking.seat.top', { percent: String(top) })}
            </Tag>
          )}
        </span>
      </span>
      <span className={styles['mine-value']} data-tip={reading.tip}>{reading.shown}</span>
      <span className={styles['mine-cue']}>
        <ArrowDownOutlined aria-hidden="true" />
        <span className="glyph-label">{t('ranking.mine.locate')}</span>
      </span>
    </button>
  );
});

interface RankingSeatDrawerProps {
  /** The seat opened, from any board, or null while closed; it names who, not where they stand. */
  entry: RankingLeaderboardEntry | null;
  board: RankingPrimaryBoard;
  /** True when `entry` came from the active headline board and period so its known rank can show while full readings load. */
  isEntryFromCurrentBoard?: boolean;
  readings: RankingReadings;
  /** Boards whose read failed with no standings to show. */
  failedBoards: ReadonlySet<RankingBoard>;
  /** Names the period and its UTC days, as the board's own line does. */
  periodLabel: string;
  myClientId?: string;
  /** Offered on the reader's own seat while they still hold it and the console may act on it. */
  withdraw?: RankingWithdraw;
  onOpenBoard: (board: RankingBoard) => void;
  onClose: () => void;
  /** Names the seat that left, so only its own drawer closes if another seat was opened meanwhile. */
  onWithdrawn: (clientId: string) => void;
}

/**
 * One seat's period on every board. The head says who it is, with its place on the board it was
 * opened from as a tag; below it, one card per board carries the seat's reading, its place with the podium's
 * metal, a bar against the board's leader and how far up the board that place is. The list keeps
 * one figure per seat; this is where the rest live. Another board's card opens that board.
 */
export const RankingSeatDrawer: React.FC<RankingSeatDrawerProps> = React.memo(({
  entry,
  board,
  isEntryFromCurrentBoard = false,
  readings,
  failedBoards,
  periodLabel,
  myClientId,
  withdraw,
  onOpenBoard,
  onClose,
  onWithdrawn,
}) => {
  const { t } = useI18n();
  const format = useRankingFormat();
  // The drawer keeps drawing the seat it opened with while it closes.
  const [shown, setShown] = React.useState(entry);
  if (entry && entry !== shown) setShown(entry);
  const seat = entry ?? shown;

  // The headline board's index holds the reader's own standing even outside the published entries.
  // While the full board is still loading, show the clicked row's known rank (when from this board
  // and period) or a pending placeholder instead of flashing "Not ranked".
  const boardStandings = readings[board];
  const isBoardFailed = !boardStandings && failedBoards.has(board);
  const standing = seat
    ? (boardStandings ? boardStandings.get(seat.client_id) : (isEntryFromCurrentBoard && seat.rank > 0 ? seat : undefined))
    : undefined;
  const isStandingPending = Boolean(seat && !boardStandings && !isBoardFailed && !standing);
  const isSelf = Boolean(seat && myClientId && seat.client_id === myClientId);
  const place = standing && standing.rank <= 3 ? standing.rank : undefined;

  return (
    <AppDrawer
      open={entry !== null}
      title={t('ranking.seat.title')}
      onClose={onClose}
      width="medium"
      widthKey="ranking-seat"
      data-testid="ranking-seat-drawer"
    >
      {seat && (
        <div className={styles['drawer']}>
          <section className={styles['seat-hero']} data-place={place}>
            <span className={styles['stand-avatar']}>
              <RankingAvatar avatarUrl={seat.avatar_url} avatarId={seat.avatar_id} name={seat.display_name} size={56} />
              {place !== undefined && <RankingPlaceBadge place={place} />}
            </span>
            <div className={styles['seat-hero-text']}>
              <span className={styles['seat-hero-name']} data-tip={seat.display_name} data-tip-overflow="">{seat.display_name}</span>
              <span className={styles['seat-hero-tags']}>
                {isStandingPending ? (
                  <Placeholder width={88} height={22} />
                ) : (
                  <Tag
                    icon={place === 1 ? <CrownOutlined /> : undefined}
                    className={styles['medal-tag']}
                    data-medal={place}
                    data-testid="ranking-seat-rank"
                  >
                    {standing
                      ? t('ranking.seat.board_rank', { board: t(BOARD_LABEL_KEYS[board]), rank: String(standing.rank) })
                      : isBoardFailed
                        ? t('ranking.seat.load_failed')
                        : t('ranking.seat.unranked')}
                  </Tag>
                )}
                {isSelf && <Tag tone="accent">{t('ranking.table.you_tag')}</Tag>}
                <RankingClientList slugs={seat.reporting_clients} />
              </span>
            </div>
          </section>

          <section className={styles['drawer-section']}>
            <SectionHeading title={t('ranking.seat.standings')} description={periodLabel} />
            <div className={styles['seat-cards-frame']}>
              <div className={styles['seat-cards']}>
                {RANKING_BOARDS.map((item) => {
                  const standings = readings[item];
                  const onBoard = standings?.get(seat.client_id);
                  const leader = standings?.values().next().value;
                  const reading = onBoard ? format(item, onBoard.metric) : null;
                  const top = onBoard && standings ? rankingTopPercent(onBoard.rank, standings.size) : null;
                  const ratio = onBoard ? computeRankingMetricRatio(onBoard.metric, item, leader?.metric) : 0;
                  const isCurrent = item === board;
                  const isFailed = !standings && failedBoards.has(item);
                  const content = (
                    <>
                      <span className={styles['seat-card-head']}>
                        <span className={styles['seat-card-mark']} aria-hidden="true">{BOARD_ICONS[item]}</span>
                        <span className={styles['seat-card-label']}>{t(BOARD_LABEL_KEYS[item])}</span>
                        {!isCurrent && <RightOutlined className={`rtl-mirror ${styles['seat-card-cue']}`} aria-hidden="true" />}
                      </span>
                      <span className={styles['seat-card-metric']}>{t(BOARD_METRIC_KEYS[item])}</span>
                      <span
                        className={styles['seat-card-value']}
                        data-tip={reading ? (reading.tip ?? reading.shown) : undefined}
                        data-tip-overflow={reading && !reading.tip ? '' : undefined}
                      >
                        {isFailed ? (
                          <span className={styles['seat-card-unranked']}>{t('ranking.seat.load_failed')}</span>
                        ) : !standings ? (
                          <Placeholder width={96} height={20} />
                        ) : reading ? reading.shown : (
                          <span className={styles['seat-card-unranked']}>{t('ranking.seat.unranked')}</span>
                        )}
                      </span>
                      <span className={`rtl-mirror ${styles['seat-card-bar']}`} aria-hidden="true">
                        <span style={{ transform: `scaleX(${ratio})` }} />
                      </span>
                      <span className={styles['seat-card-foot']}>
                        {isFailed ? null : !standings ? (
                          <Placeholder width={56} height={20} />
                        ) : onBoard && (
                          <>
                            <Tag
                              size="small"
                              icon={onBoard.rank === 1 ? <CrownOutlined /> : undefined}
                              className={styles['medal-tag']}
                              data-medal={onBoard.rank <= 3 ? onBoard.rank : undefined}
                            >
                              {t('ranking.specialty.rank', { rank: String(onBoard.rank) })}
                            </Tag>
                            {top !== null && <Tag size="small">{t('ranking.seat.top', { percent: String(top) })}</Tag>}
                          </>
                        )}
                      </span>
                    </>
                  );
                  const cardProps = {
                    className: styles['seat-card'],
                    'data-podium': onBoard && onBoard.rank <= 3 ? onBoard.rank : undefined,
                    'data-current': isCurrent ? 'true' : undefined,
                    'data-board': item,
                    'data-testid': `ranking-seat-board-${item}`,
                  };
                  return isCurrent ? (
                    <div key={item} {...cardProps}>{content}</div>
                  ) : (
                    <button key={item} type="button" {...cardProps} onClick={() => onOpenBoard(item)}>{content}</button>
                  );
                })}
              </div>
            </div>
          </section>

          {isSelf && withdraw && (
            <section className={styles['drawer-section']}>
              <SectionHeading title={t('ranking.drawer.danger_section')} />
              <div className={styles['danger-actions']}>
                {/* The seat leaves every board, so the drawer that showed it closes with it. */}
                <RankingWithdrawAction withdraw={withdraw} onWithdrawn={() => onWithdrawn(seat.client_id)} data-testid="ranking-seat-withdraw-btn" />
              </div>
            </section>
          )}
        </div>
      )}
    </AppDrawer>
  );
});
