import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Tag } from '../../shared/components/common/Tag';
import { RightOutlined } from '../../shared/components/icons';
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import { FilterItem, FilterTransition } from '../../shared/motion/filter';
import {
  computeRankingMetricRatio,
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

interface RowContext {
  board: RankingBoard;
  leaderMetric?: string;
  myClientId?: string;
  onOpenSeat?: (entry: RankingLeaderboardEntry) => void;
}

/** A podium place (1 to 3) styles the row in its medal; every other standing has none. */
function podiumOf(entry: RankingLeaderboardEntry): number | undefined {
  return entry.rank <= 3 ? entry.rank : undefined;
}

/**
 * One standing, drawn on the list's grid: the place, the seat, and its one reading with the bar
 * inside the row, so the list reads as a bar chart. A row that opens its seat takes the press
 * anywhere along it; the name is the button a keyboard reaches.
 */
const RankingRowCells: React.FC<{ entry: RankingLeaderboardEntry; context: RowContext }> = ({ entry, context }) => {
  const { t } = useI18n();
  const format = useRankingFormat();
  const { board, leaderMetric, myClientId, onOpenSeat } = context;
  const reading: RankingReading = format(board, entry.metric);
  const ratio = computeRankingMetricRatio(entry.metric, board, leaderMetric);
  const isSelf = Boolean(myClientId && entry.client_id === myClientId);
  const name = (
    <span className={styles['who-name']} data-tip={entry.display_name} data-tip-overflow="">{entry.display_name}</span>
  );

  return (
    <>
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
            {isSelf && <Tag tone="accent" size="small">{t('ranking.table.you_tag')}</Tag>}
          </span>
        </span>
      </span>
      <span role="cell" className={styles['metric']}>
        <span className={styles['bar']} aria-hidden="true">
          <span style={{ transform: `scaleX(${ratio})` }} />
        </span>
        <span className={`${styles['metric-value']} glyph-label`} data-tip={reading.tip}>{reading.shown}</span>
        {onOpenSeat && <RightOutlined className={styles['row-cue']} aria-hidden="true" />}
      </span>
    </>
  );
};

export interface RankingBoardListProps {
  board: RankingBoard;
  /** Opens a standing's seat; without it the rows are read only. */
  onOpenSeat?: (entry: RankingLeaderboardEntry) => void;
  /** The standings drawn, after the search. */
  entries: readonly RankingLeaderboardEntry[];
  /** Whether this instance's seat is among the board's published standings, searched or not. */
  isSelfListed: boolean;
  leaderMetric?: string;
  myClientId?: string;
  myEntry: RankingLeaderboardEntry | null;
  emptyText: string;
}

/**
 * The leaderboard: one grid of every standing, the podium's three included with their medals, so
 * the search covers the whole board. Rows keep their client as key, so another board or period moves
 * the same people to their new places instead of swapping the list. The reader's own row is lit
 * where it stands; a seat outside the published standings follows the list.
 */
export const RankingBoardList: React.FC<RankingBoardListProps> = ({
  board,
  onOpenSeat,
  entries,
  isSelfListed,
  leaderMetric,
  myClientId,
  myEntry,
  emptyText,
}) => {
  const { t } = useI18n();
  const context = React.useMemo<RowContext>(
    () => ({ board, leaderMetric, myClientId, onOpenSeat }),
    [board, leaderMetric, myClientId, onOpenSeat],
  );
  const itemKeys = React.useMemo(() => entries.map((entry) => entry.client_id), [entries]);
  const metricLabel = t(BOARD_METRIC_KEYS[board]);

  return (
    <div className={styles['board']}>
      <div role="table" aria-label={t('ranking.title')}>
        <div role="row" className={cn(styles['row'], styles['row-head'])}>
          <span role="columnheader" className={styles['rank']}>{t('ranking.table.rank')}</span>
          <span role="columnheader">{t('ranking.table.participant')}</span>
          <span role="columnheader" className={styles['metric']}>{metricLabel}</span>
        </div>

        {entries.length === 0 ? (
          <div className={styles['board-empty']}>{emptyText}</div>
        ) : (
          <div role="rowgroup" className={styles['rows']}>
            <FilterTransition itemKeys={itemKeys}>
              {entries.map((entry) => (
                <FilterItem
                  key={entry.client_id}
                  role="row"
                  className={styles['row']}
                  data-ranking-client={entry.client_id}
                  data-podium={podiumOf(entry)}
                  data-self={myClientId && entry.client_id === myClientId ? 'true' : undefined}
                  data-opens={onOpenSeat ? 'true' : undefined}
                  onClick={onOpenSeat ? () => onOpenSeat(entry) : undefined}
                >
                  <RankingRowCells entry={entry} context={context} />
                </FilterItem>
              ))}
            </FilterTransition>
          </div>
        )}

        {myEntry && !isSelfListed && (
          <div role="rowgroup" className={styles['rows-detached']}>
            <div
              role="row"
              className={styles['row']}
              data-self="true"
              data-podium={podiumOf(myEntry)}
              data-opens={onOpenSeat ? 'true' : undefined}
              onClick={onOpenSeat ? () => onOpenSeat(myEntry) : undefined}
            >
              <RankingRowCells entry={myEntry} context={context} />
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
