import React from 'react';
import { Tag } from '../../components/common/Tag';
import { CrownOutlined } from '../../components/icons';
import { useI18n } from '../../i18n';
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
import { BOARD_METRIC_KEYS } from './RankingBoardList';
import styles from './RankingPage.module.css';

const PLACES = [1, 2, 3] as const;

interface RankingPodiumProps {
  board: RankingBoard;
  /** The board's published standings; the first three take the stand. */
  entries: readonly RankingLeaderboardEntry[];
  myClientId?: string;
}

/**
 * The place a podium avatar wears on its corner. The champion wears a crown; second and third wear
 * a ribboned medal with the place struck on its disc, the way a medal names its place, so the two
 * differ by number as well as by metal. Each is drawn in its place's metal; its place is named for
 * a reader.
 */
export const RankingPlaceBadge: React.FC<{ place: number }> = ({ place }) => {
  const { t } = useI18n();
  const label = t('ranking.specialty.rank', { rank: String(place) });
  const faceId = React.useId();
  if (place === 1) {
    return (
      <span className={styles['stand-medal']} role="img" aria-label={label}>
        <CrownOutlined aria-hidden="true" />
      </span>
    );
  }
  return (
    <span className={styles['stand-medal']} data-shape="medal" role="img" aria-label={label}>
      <svg viewBox="0 0 24 26" aria-hidden="true">
        <defs>
          <linearGradient id={faceId} x1="0.2" y1="0" x2="0.8" y2="1">
            <stop offset="0" className={styles['medal-shine']} />
            <stop offset="0.48" className={styles['medal-metal']} />
            <stop offset="1" className={styles['medal-deep']} />
          </linearGradient>
        </defs>
        <path className={styles['medal-ribbon']} d="M4.5 1h5.5l3 8.5h-5.5zM14 1h5.5l-3 8.5h-5.5z" />
        <circle className={styles['medal-disc']} cx="12" cy="16.5" r="8" fill={`url(#${faceId})`} />
        <circle className={styles['medal-groove']} cx="12" cy="16.5" r="6.1" />
        <text className={styles['medal-place']} x="12" y="16.5" textAnchor="middle" dominantBaseline="central">
          {place}
        </text>
      </svg>
    </span>
  );
};

/**
 * The top three as a stand of cards above the list, each washed in its medal's hue. The DOM reads
 * first to third; the grid stands the champion in the middle, a step taller than the two beside
 * it. The cards keep their places across boards and periods, so a switch refills the same stand
 * and only its figures and bars change.
 */
export const RankingPodium: React.FC<RankingPodiumProps> = ({ board, entries, myClientId }) => {
  const { t, lang } = useI18n();
  const { style: tokenStyle } = useTokenDisplayStyle();
  if (entries.length === 0) return null;
  const kind = BOARD_METRIC_KIND[board];
  const pointsUnit = t('ranking.boards.points_unit');
  const metricLabel = t(BOARD_METRIC_KEYS[board]);
  const leaderMetric = entries[0]?.metric;

  return (
    <ol className={styles['podium']} aria-label={t('ranking.table.podium_label')} data-testid="ranking-podium">
      {PLACES.map((place) => {
        const entry = entries[place - 1];
        if (!entry) return <li key={place} className={styles['stand-vacant']} data-place={place} aria-hidden="true" />;
        const isSelf = Boolean(myClientId && entry.client_id === myClientId);
        const formatted = formatRankingMetric(entry.metric, kind, { style: tokenStyle, lang, pointsUnit });
        const exact = formatRankingExactMetric(entry.metric, kind, pointsUnit);
        const ratio = computeRankingMetricRatio(entry.metric, board, leaderMetric);
        const details = entry.details;
        const tokens = formatRankingCount(details?.total_tokens, tokenStyle, lang);
        const exactTokens = formatRankingExactCount(details?.total_tokens);
        return (
          <li key={place} className={styles['stand']} data-place={place} data-ranking-stand={entry.client_id}>
            <span className={styles['stand-place']} aria-hidden="true">{place}</span>
            <div className={styles['stand-head']}>
              <span className={styles['stand-avatar']}>
                <RankingAvatar avatarUrl={entry.avatar_url} avatarId={entry.avatar_id} name={entry.display_name} size={place === 1 ? 48 : 40} />
                <RankingPlaceBadge place={place} />
              </span>
              <div className={styles['stand-who']}>
                <span className={styles['stand-name']} data-tip={entry.display_name} data-tip-overflow="">
                  {entry.display_name}
                </span>
                {isSelf ? (
                  <Tag tone="accent" size="small">{t('ranking.table.you_tag')}</Tag>
                ) : (
                  <span className={styles['stand-label']}>{metricLabel}</span>
                )}
              </div>
            </div>
            <div className={styles['stand-reading']}>
              <span className={styles['stand-value']} data-tip={exact !== formatted ? exact : undefined}>{formatted}</span>
              <span className={styles['stand-bar']} aria-hidden="true">
                <span style={{ transform: `scaleX(${ratio})` }} />
              </span>
            </div>
            {details && (
              <dl className={styles['stand-facts']}>
                <div>
                  <dt>{t('ranking.table.tokens')}</dt>
                  <dd data-tip={exactTokens !== tokens ? exactTokens : undefined}>{tokens}</dd>
                </div>
                <div>
                  <dt>{t('ranking.table.success_rate')}</dt>
                  <dd>{formatRankingPercent(details.success_rate)}</dd>
                </div>
                <div>
                  <dt>{t('ranking.table.ttft')}</dt>
                  <dd>{formatRankingDuration(details.ttft_mean_ms)}</dd>
                </div>
              </dl>
            )}
          </li>
        );
      })}
    </ol>
  );
};
