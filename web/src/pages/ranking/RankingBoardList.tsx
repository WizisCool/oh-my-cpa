import React from 'react';
import clsx from 'clsx';
import { MetaLine } from '../../components/common/MetaLine';
import { Tag } from '../../components/common/Tag';
import { useI18n } from '../../i18n';
import type { MessageKey } from '../../i18n/catalog';
import { FilterItem, FilterTransition } from '../../motion/filter';
import { useTokenDisplayStyle } from '../../types/tokenDisplayContext';
import {
  BOARD_METRIC_KIND,
  computeRankingMetricRatio,
  formatRankingCount,
  formatRankingDuration,
  formatRankingExactCount,
  formatRankingExactMetric,
  formatRankingMetric,
  formatRankingPercent,
  type RankingBoard,
  type RankingLeaderboardEntry,
} from '../../types/ranking';
import { RankingAvatar } from './RankingAvatar';
import { RankingClientList } from './rankingClients';
import styles from './RankingPage.module.css';

export const BOARD_LABEL_KEYS: Record<RankingBoard, MessageKey> = {
  overall: 'ranking.boards.overall',
  usage: 'ranking.boards.usage',
  cache: 'ranking.boards.cache',
  success: 'ranking.boards.success',
  ttft: 'ranking.boards.ttft',
};

export const BOARD_FORMULA_KEYS: Record<RankingBoard, MessageKey> = {
  overall: 'ranking.boards.formula_overall',
  usage: 'ranking.boards.formula_usage',
  cache: 'ranking.boards.formula_cache',
  success: 'ranking.boards.formula_success',
  ttft: 'ranking.boards.formula_ttft',
};

export const BOARD_METRIC_KEYS: Record<RankingBoard, MessageKey> = {
  overall: 'ranking.boards.overall_metric',
  usage: 'ranking.boards.usage_metric',
  cache: 'ranking.boards.cache_metric',
  success: 'ranking.boards.success_metric',
  ttft: 'ranking.boards.ttft_metric',
};

/** How long a row the reader was taken to stays lit before it settles back. */
const LOCATED_MS = 1400;

interface RowContext {
  board: RankingBoard;
  leaderMetric?: string;
  myClientId?: string;
}

/** A podium place (1 to 3) styles the row in its medal; every other standing has none. */
function podiumOf(entry: RankingLeaderboardEntry): number | undefined {
  return entry.rank <= 3 ? entry.rank : undefined;
}

function exactTip(exact: string, formatted: string): string | undefined {
  return exact !== formatted ? exact : undefined;
}

/**
 * One standing, drawn on the list's grid. The overall board reads across its detail columns; every
 * other board ranks one figure, so its bar takes the free width and the list reads as a bar chart.
 */
const RankingRowCells: React.FC<{ entry: RankingLeaderboardEntry; context: RowContext; isStatic?: boolean }> = ({
  entry,
  context,
  isStatic = false,
}) => {
  const { t, lang } = useI18n();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const { board, leaderMetric, myClientId } = context;
  const kind = BOARD_METRIC_KIND[board];
  const pointsUnit = t('ranking.boards.points_unit');
  const formatted = formatRankingMetric(entry.metric, kind, { style: tokenStyle, lang, pointsUnit });
  const exact = formatRankingExactMetric(entry.metric, kind, pointsUnit);
  const ratio = computeRankingMetricRatio(entry.metric, board, leaderMetric);
  const isSelf = Boolean(myClientId && entry.client_id === myClientId);
  const details = board === 'overall' ? entry.details : null;
  const count = (raw: string | undefined) => {
    const shown = formatRankingCount(raw, tokenStyle, lang);
    return <span data-tip={exactTip(formatRankingExactCount(raw), shown)}>{shown}</span>;
  };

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
            <span className={styles['who-name']} data-tip={entry.display_name} data-tip-overflow="">{entry.display_name}</span>
            <RankingClientList slugs={entry.reporting_clients} className={styles['who-clients']} isStatic={isStatic} />
            {isSelf && <Tag tone="accent" size="small">{t('ranking.table.you_tag')}</Tag>}
          </span>
          {details && (
            <MetaLine className={styles['who-sub']}>
              <span>{formatRankingCount(details.total_tokens, tokenStyle, lang)}</span>
              <span>{formatRankingPercent(details.success_rate)}</span>
            </MetaLine>
          )}
        </span>
      </span>
      <span role="cell" className={styles['metric']}>
        <span className={styles['bar']} aria-hidden="true">
          <span style={{ transform: `scaleX(${ratio})` }} />
        </span>
        <span className={styles['metric-value']} data-tip={exactTip(exact, formatted)}>{formatted}</span>
      </span>
      {board === 'overall' && (
        <>
          <span role="cell" className={styles['num']} data-col="tokens">{count(details?.total_tokens)}</span>
          <span role="cell" className={styles['num']} data-col="requests">{count(details?.request_count)}</span>
          <span role="cell" className={styles['num']} data-col="success">{formatRankingPercent(details?.success_rate)}</span>
          <span role="cell" className={styles['num']} data-col="cache">{formatRankingPercent(details?.cache_read_rate)}</span>
          <span role="cell" className={styles['num']} data-col="ttft">{formatRankingDuration(details?.ttft_mean_ms)}</span>
          <span role="cell" className={styles['num']} data-col="latency">{formatRankingDuration(details?.latency_mean_ms)}</span>
        </>
      )}
    </>
  );
};

export interface RankingBoardListProps {
  board: RankingBoard;
  /** The standings drawn, after the search. */
  entries: readonly RankingLeaderboardEntry[];
  /** Whether this instance's seat is among the board's published standings, searched or not. */
  isSelfListed: boolean;
  /** Whether the reader's row docks at the foot of the screen while out of view; one list on a page docks. */
  canDock?: boolean;
  leaderMetric?: string;
  myClientId?: string;
  myEntry: RankingLeaderboardEntry | null;
  isSearching: boolean;
  onClearSearch: () => void;
  emptyText: string;
}

/**
 * The leaderboard: one grid of every standing, the podium's three included with their medals, so
 * the detail columns and the search cover the whole board. Rows keep their client as key, so another board or period moves
 * the same people to their new places instead of swapping the list.
 *
 * The reader's own standing docks at the foot of the screen while its row is out of view, and
 * pressing it brings the row back. A seat outside the published standings follows the list instead.
 */
export const RankingBoardList: React.FC<RankingBoardListProps> = ({
  board,
  entries,
  isSelfListed,
  canDock = true,
  leaderMetric,
  myClientId,
  myEntry,
  isSearching,
  onClearSearch,
  emptyText,
}) => {
  const { t } = useI18n();
  const listRef = React.useRef<HTMLDivElement>(null);
  const [isSelfInView, setSelfInView] = React.useState(true);
  const [locatedClientId, setLocatedClientId] = React.useState<string | null>(null);
  const locateTimerRef = React.useRef<number | null>(null);
  const context = React.useMemo<RowContext>(() => ({ board, leaderMetric, myClientId }), [board, leaderMetric, myClientId]);
  const itemKeys = React.useMemo(() => entries.map((entry) => entry.client_id), [entries]);
  const isSelfDrawn = Boolean(myClientId && itemKeys.includes(myClientId));

  React.useEffect(() => () => {
    if (locateTimerRef.current !== null) window.clearTimeout(locateTimerRef.current);
  }, []);

  // The dock follows the reader's own row: it is there exactly while that row is not.
  React.useEffect(() => {
    if (!isSelfListed || !myClientId) return undefined;
    if (!isSelfDrawn) {
      setSelfInView(false);
      return undefined;
    }
    const row = listRef.current?.querySelector(`[data-ranking-client="${CSS.escape(myClientId)}"]`);
    if (!row || typeof IntersectionObserver === 'undefined') {
      setSelfInView(true);
      return undefined;
    }
    const observer = new IntersectionObserver(([record]) => setSelfInView(record.isIntersecting), { threshold: 0.6 });
    observer.observe(row);
    return () => observer.disconnect();
  }, [isSelfDrawn, isSelfListed, myClientId]);

  const locateSelf = React.useCallback(() => {
    if (!myClientId) return;
    if (isSearching) onClearSearch();
    setLocatedClientId(myClientId);
    if (locateTimerRef.current !== null) window.clearTimeout(locateTimerRef.current);
    locateTimerRef.current = window.setTimeout(() => setLocatedClientId(null), LOCATED_MS);
    window.requestAnimationFrame(() => {
      const row = listRef.current?.querySelector(`[data-ranking-client="${CSS.escape(myClientId)}"]`);
      if (row instanceof HTMLElement) {
        const isReduced = document.documentElement.getAttribute('data-reduced-motion') === 'true';
        row.scrollIntoView({ behavior: isReduced ? 'auto' : 'smooth', block: 'center' });
      }
    });
  }, [isSearching, myClientId, onClearSearch]);

  const isDocked = canDock && isSelfListed && Boolean(myEntry) && !isSelfInView;
  const metricLabel = t(BOARD_METRIC_KEYS[board]);

  return (
    <div ref={listRef} className={styles['board']} data-board={board === 'overall' ? 'overall' : 'single'}>
      <div role="table" aria-label={t('ranking.title')}>
        <div role="row" className={clsx(styles['row'], styles['row-head'])}>
          <span role="columnheader" className={styles['rank']}>{t('ranking.table.rank')}</span>
          <span role="columnheader">{t('ranking.table.participant')}</span>
          <span role="columnheader" className={styles['metric']}>{metricLabel}</span>
          {board === 'overall' && (
            <>
              <span role="columnheader" className={styles['num']} data-col="tokens">{t('ranking.table.tokens')}</span>
              <span role="columnheader" className={styles['num']} data-col="requests">{t('ranking.table.requests')}</span>
              <span role="columnheader" className={styles['num']} data-col="success">{t('ranking.table.success_rate')}</span>
              <span role="columnheader" className={styles['num']} data-col="cache">{t('ranking.table.cache_rate')}</span>
              <span role="columnheader" className={styles['num']} data-col="ttft">{t('ranking.table.ttft')}</span>
              <span role="columnheader" className={styles['num']} data-col="latency">{t('ranking.table.latency')}</span>
            </>
          )}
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
                  data-located={locatedClientId === entry.client_id ? 'true' : undefined}
                >
                  <RankingRowCells entry={entry} context={context} />
                </FilterItem>
              ))}
            </FilterTransition>
          </div>
        )}

        {myEntry && !isSelfListed && (
          <div role="rowgroup" className={styles['rows-detached']}>
            <div role="row" className={styles['row']} data-self="true" data-podium={podiumOf(myEntry)}>
              <RankingRowCells entry={myEntry} context={context} />
            </div>
          </div>
        )}
      </div>

      {myEntry && isSelfListed && canDock && (
        <div className={styles['dock']} data-visible={isDocked ? 'true' : undefined} aria-hidden={!isDocked}>
          <div className={styles['dock-clip']}>
            <button
              type="button"
              className={clsx(styles['row'], styles['dock-row'])}
              data-self="true"
              data-podium={podiumOf(myEntry)}
              tabIndex={isDocked ? 0 : -1}
              onClick={locateSelf}
              aria-label={t('ranking.table.locate_me')}
              data-testid="ranking-locate-me"
            >
              <RankingRowCells entry={myEntry} context={context} isStatic />
            </button>
          </div>
        </div>
      )}
    </div>
  );
};
