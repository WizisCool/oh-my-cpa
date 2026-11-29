import React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useSearchParams } from 'react-router-dom';
import clsx from 'clsx';
import { Button } from '@/components/ui/button';
import type { ColumnsType } from '@/components/ui/table';
import { api, apiErrorCode, describeError } from '../../api/client';
import { QUERY_KEYS } from '../../api/queryKeys';
import { MetaLine } from '../../components/common/MetaLine';
import { PageHeader } from '../../components/common/PageHeader';
import { Panel } from '../../components/common/Panel';
import { RefreshButton } from '../../components/common/RefreshButton';
import { ResponsiveList } from '../../components/common/ResponsiveList';
import { ResponsiveSegmented } from '../../components/common/ResponsiveSegmented';
import { SearchInput } from '../../components/common/SearchInput';
import { StatusLabel } from '../../components/common/StatusLabel';
import { SummaryStrip } from '../../components/common/SummaryStrip';
import { Tag } from '../../components/common/Tag';
import { tipCard } from '../../components/common/tipCard';
import { ToolButton } from '../../components/common/ToolButton';
import { LoadFailure, Notice, useToast } from '../../components/feedback';
import {
  CompassOutlined,
  ExternalLinkOutlined,
  GithubOutlined,
  InfoCircleOutlined,
  SettingOutlined,
  SyncOutlined,
} from '../../components/icons';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { useI18n } from '../../i18n';
import type { MessageKey } from '../../i18n/catalog';
import { isDemoMode } from '../../types/demoMode';
import { useTokenDisplayStyle } from '../../types/tokenDisplayContext';
import {
  BOARD_METRIC_KIND,
  RANKING_BOARDS,
  RANKING_PERIODS,
  computeRankingMetricRatio,
  filterRankingEntries,
  formatRankingCount,
  formatRankingDuration,
  formatRankingExactCount,
  formatRankingExactMetric,
  formatRankingMetric,
  formatRankingPercent,
  isRankingBoard,
  isRankingPeriod,
  rankingParticipationTone,
  type RankingBoard,
  type RankingLeaderboardEntry,
  type RankingPeriod,
  type RankingStatus,
} from '../../types/ranking';
import dayjs from '../../utils/time';
import { RankingAvatar } from './RankingAvatar';
import { RankingJoinModal } from './RankingJoinModal';
import { RankingManageDrawer } from './RankingManageDrawer';
import styles from './RankingPage.module.css';

const BOARD_LABEL_KEYS: Record<RankingBoard, MessageKey> = {
  overall: 'ranking.boards.overall',
  usage: 'ranking.boards.usage',
  cache: 'ranking.boards.cache',
  success: 'ranking.boards.success',
  ttft: 'ranking.boards.ttft',
};

const BOARD_METRIC_KEYS: Record<RankingBoard, MessageKey> = {
  overall: 'ranking.boards.overall_metric',
  usage: 'ranking.boards.usage_metric',
  cache: 'ranking.boards.cache_metric',
  success: 'ranking.boards.success_metric',
  ttft: 'ranking.boards.ttft_metric',
};

const BOARD_FORMULA_KEYS: Record<RankingBoard, MessageKey> = {
  overall: 'ranking.boards.formula_overall',
  usage: 'ranking.boards.formula_usage',
  cache: 'ranking.boards.formula_cache',
  success: 'ranking.boards.formula_success',
  ttft: 'ranking.boards.formula_ttft',
};

const PERIOD_LABEL_KEYS: Record<RankingPeriod, MessageKey> = {
  today: 'ranking.periods.today',
  yesterday: 'ranking.periods.yesterday',
  week: 'ranking.periods.week',
  month: 'ranking.periods.month',
  year: 'ranking.periods.year',
  all: 'ranking.periods.all',
};

function rankTierClass(rank: number): string | undefined {
  if (rank === 1) return styles['ranking-rank-gold'];
  if (rank === 2) return styles['ranking-rank-silver'];
  if (rank === 3) return styles['ranking-rank-bronze'];
  return undefined;
}

function renderRankCell(rank: number): React.ReactNode {
  const tier = rankTierClass(rank);
  if (tier) {
    return (
      <span className={styles['ranking-rank-cell']}>
        <span className={clsx(styles['ranking-rank-badge'], tier)}>#{rank}</span>
      </span>
    );
  }
  return <span className={clsx(styles['ranking-rank-cell'], styles['ranking-rank-plain'])}>#{rank}</span>;
}

export const RankingPage: React.FC = () => {
  const { t, lang } = useI18n();
  const toast = useToast();
  const queryClient = useQueryClient();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const isDemo = isDemoMode();
  const [searchParams, setSearchParams] = useSearchParams();

  useDocumentTitle(t('ranking.title'));

  const boardParam = searchParams.get('board');
  const periodParam = searchParams.get('period');
  const board: RankingBoard = isRankingBoard(boardParam) ? boardParam : 'overall';
  const period: RankingPeriod = isRankingPeriod(periodParam) ? periodParam : 'today';

  const [searchText, setSearchText] = React.useState('');
  const [joinModalMode, setJoinModalMode] = React.useState<'join' | 'rejoin' | 'profile' | null>(null);
  const [isManageOpen, setIsManageOpen] = React.useState(false);
  const [locatedClientId, setLocatedClientId] = React.useState<string | null>(null);
  const locateTimerRef = React.useRef<number | null>(null);

  React.useEffect(() => () => {
    if (locateTimerRef.current !== null) {
      window.clearTimeout(locateTimerRef.current);
    }
  }, []);

  const setBoard = React.useCallback((next: RankingBoard) => {
    setSearchParams((prev) => {
      const updated = new URLSearchParams(prev);
      if (next === 'overall') updated.delete('board');
      else updated.set('board', next);
      return updated;
    }, { replace: true });
  }, [setSearchParams]);

  const setPeriod = React.useCallback((next: RankingPeriod) => {
    setSearchParams((prev) => {
      const updated = new URLSearchParams(prev);
      if (next === 'today') updated.delete('period');
      else updated.set('period', next);
      return updated;
    }, { replace: true });
  }, [setSearchParams]);

  const statusQuery = useQuery({
    queryKey: QUERY_KEYS.rankingStatus,
    queryFn: () => api.getRankingStatus(),
    staleTime: 15_000,
  });

  const leaderboardQuery = useQuery({
    queryKey: QUERY_KEYS.rankingLeaderboard(board, period),
    queryFn: () => api.getRankingLeaderboard(board, period, false),
    staleTime: 30_000,
    placeholderData: (prev) => prev,
  });

  const refreshAllMutation = useMutation({
    mutationFn: async () => {
      const [nextStatus, nextBoard] = await Promise.all([
        api.getRankingStatus(),
        api.getRankingLeaderboard(board, period, true),
      ]);
      return { nextStatus, nextBoard };
    },
    onSuccess: ({ nextStatus, nextBoard }) => {
      queryClient.setQueryData(QUERY_KEYS.rankingStatus, nextStatus);
      queryClient.setQueryData(QUERY_KEYS.rankingLeaderboard(board, period), nextBoard);
    },
    onError: (err) => toast.error(describeError(err)),
  });

  const quickSyncMutation = useMutation({
    mutationFn: () => api.syncRankingNow(),
    onSuccess: (res) => {
      queryClient.setQueryData(QUERY_KEYS.rankingStatus, res.status);
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
      if (res.synced_days.length > 0) {
        toast.success(t('ranking.toast.synced'));
      } else if (res.failed_days.length > 0) {
        toast.error(res.status.last_error_message || t('ranking.day_status.error'));
      } else {
        toast.info(t('ranking.toast.synced_noop'));
      }
    },
    onError: (err) => toast.error(describeError(err)),
  });

  const handleStatusUpdated = React.useCallback((next: RankingStatus) => {
    queryClient.setQueryData(QUERY_KEYS.rankingStatus, next);
  }, [queryClient]);

  const status = statusQuery.data;
  const leaderboard = leaderboardQuery.data;
  const myClientId = leaderboard?.my_client_id || status?.client_id;
  const myEntry = leaderboard?.my_entry ?? null;
  const metricKind = BOARD_METRIC_KIND[board];
  const pointsUnit = t('ranking.boards.points_unit');
  const allEntries = leaderboard?.entries ?? [];
  const leaderMetric = allEntries[0]?.metric;

  const filteredEntries = React.useMemo(
    () => filterRankingEntries(allEntries, searchText),
    [allEntries, searchText],
  );

  // Only show the Top-3 podium when viewing an unfiltered board with at least 3 participants
  // so sparse 1-2 entry boards never display hollow placeholder slots.
  const podiumEntries = React.useMemo(
    () => (!searchText.trim() && filteredEntries.length >= 3 ? filteredEntries.slice(0, 3) : []),
    [filteredEntries, searchText],
  );

  const focusClientRow = React.useCallback((clientId: string) => {
    if (!clientId) return;
    if (searchText.trim()) setSearchText('');
    setLocatedClientId(clientId);
    if (locateTimerRef.current !== null) {
      window.clearTimeout(locateTimerRef.current);
    }
    locateTimerRef.current = window.setTimeout(() => {
      setLocatedClientId((cur) => (cur === clientId ? null : cur));
    }, 1500);
    window.requestAnimationFrame(() => {
      const el = document.querySelector(`[data-ranking-client="${CSS.escape(clientId)}"]`);
      if (el instanceof HTMLElement) {
        const isReduced = document.documentElement.getAttribute('data-reduced-motion') === 'true';
        el.scrollIntoView({ behavior: isReduced ? 'auto' : 'smooth', block: 'center' });
      }
    });
  }, [searchText]);

  const locateMyRow = React.useCallback(() => {
    if (!myClientId) return;
    focusClientRow(myClientId);
  }, [focusClientRow, myClientId]);

  const columns: ColumnsType<RankingLeaderboardEntry> = React.useMemo(() => {
    const base: ColumnsType<RankingLeaderboardEntry> = [
      {
        key: 'rank',
        title: t('ranking.table.rank'),
        width: 78,
        render: (_, entry) => renderRankCell(entry.rank),
      },
      {
        key: 'participant',
        title: t('ranking.table.participant'),
        render: (_, entry) => {
          const isSelf = Boolean(myClientId && entry.client_id === myClientId);
          return (
            <div className={styles['ranking-participant-cell']}>
              <RankingAvatar avatarId={entry.avatar_id} name={entry.display_name} size={28} />
              <span className={styles['ranking-participant-name']}>{entry.display_name}</span>
              {isSelf && <Tag tone="accent">{t('ranking.table.you_tag')}</Tag>}
            </div>
          );
        },
      },
      {
        key: 'metric',
        title: t(BOARD_METRIC_KEYS[board]),
        align: 'right',
        width: board === 'overall' ? 136 : 184,
        sortOrder: board === 'ttft' ? 'ascending' : 'descending',
        render: (_, entry) => {
          const isSelf = Boolean(myClientId && entry.client_id === myClientId);
          const formatted = formatRankingMetric(entry.metric, metricKind, {
            style: tokenStyle,
            lang,
            pointsUnit,
          });
          const exact = formatRankingExactMetric(entry.metric, metricKind, pointsUnit);
          const ratio = computeRankingMetricRatio(entry.metric, board, leaderMetric);
          return (
            <div className={styles['ranking-metric-stack']}>
              <span
                className={styles['ranking-metric-cell']}
                data-tip={exact !== formatted ? exact : undefined}
              >
                {formatted}
              </span>
              <span className={styles['ranking-metric-track']} aria-hidden="true">
                <span
                  className={clsx(
                    styles['ranking-metric-fill'],
                    isSelf
                      ? styles['ranking-metric-fill-accent']
                      : entry.rank === 1
                        ? styles['ranking-metric-fill-gold']
                        : undefined,
                  )}
                  style={{ transform: `scaleX(${ratio})` }}
                />
              </span>
            </div>
          );
        },
      },
    ];

    if (board !== 'overall') {
      return base;
    }

    return [
      ...base,
      {
        key: 'tokens',
        title: t('ranking.table.tokens'),
        align: 'right',
        render: (_, entry) => {
          const raw = entry.details?.total_tokens;
          const formatted = formatRankingCount(raw, tokenStyle, lang);
          const exact = formatRankingExactCount(raw);
          return (
            <span className={styles['ranking-num-cell']} data-tip={exact !== formatted ? exact : undefined}>
              {formatted}
            </span>
          );
        },
      },
      {
        key: 'requests',
        title: t('ranking.table.requests'),
        align: 'right',
        render: (_, entry) => {
          const raw = entry.details?.request_count;
          const formatted = formatRankingCount(raw, tokenStyle, lang);
          const exact = formatRankingExactCount(raw);
          return (
            <span className={styles['ranking-num-cell']} data-tip={exact !== formatted ? exact : undefined}>
              {formatted}
            </span>
          );
        },
      },
      {
        key: 'success_rate',
        title: t('ranking.table.success_rate'),
        align: 'right',
        render: (_, entry) => (
          <span className={styles['ranking-num-cell']}>
            {formatRankingPercent(entry.details?.success_rate)}
          </span>
        ),
      },
      {
        key: 'cache_rate',
        title: t('ranking.table.cache_rate'),
        align: 'right',
        render: (_, entry) => (
          <span className={styles['ranking-num-cell']}>
            {formatRankingPercent(entry.details?.cache_read_rate)}
          </span>
        ),
      },
      {
        key: 'ttft',
        title: t('ranking.table.ttft'),
        align: 'right',
        render: (_, entry) => (
          <span className={styles['ranking-num-cell']}>
            {formatRankingDuration(entry.details?.ttft_mean_ms)}
          </span>
        ),
      },
      {
        key: 'latency',
        title: t('ranking.table.latency'),
        align: 'right',
        render: (_, entry) => (
          <span className={styles['ranking-num-cell']}>
            {formatRankingDuration(entry.details?.latency_mean_ms)}
          </span>
        ),
      },
    ];
  }, [board, lang, leaderMetric, metricKind, myClientId, pointsUnit, t, tokenStyle]);

  const statusNotice = React.useMemo(() => {
    if (!status) return null;
    if (isDemo || status.is_demo) {
      return <Notice tone="info" title={t('ranking.strip.demo_readonly')} data-testid="ranking-demo-notice" />;
    }
    if (status.participation_state === 'pending_oauth') {
      return (
        <Notice
          tone={status.pending_oauth?.is_expired ? 'warning' : 'info'}
          title={status.pending_oauth?.is_expired
            ? t('ranking.strip.pending_expired')
            : t('ranking.strip.pending_oauth_notice')}
          action={(
            <Button size="sm" onClick={() => setJoinModalMode(status.has_credential ? 'rejoin' : 'join')}>
              {t('ranking.action.resume_oauth')}
            </Button>
          )}
        />
      );
    }
    if (status.participation_state === 'server_id_mismatch') {
      return <Notice tone="warning" title={t('ranking.strip.server_id_mismatch_notice')} />;
    }
    if (status.participation_state === 'disabled') {
      return <Notice tone="error" title={t('ranking.strip.disabled_notice')} />;
    }
    if (status.participation_state === 'auth_invalid') {
      return <Notice tone="error" title={t('ranking.strip.auth_invalid_notice')} />;
    }
    if (status.cpa_server_id_checked && !status.cpa_server_id && status.participation_state === 'not_joined') {
      return <Notice tone="warning" title={t('ranking.strip.cpa_server_id_missing')} />;
    }
    if (!status.usage_ingest_active && (status.participation_state === 'active' || status.participation_state === 'paused')) {
      return <Notice tone="warning" title={t('ranking.strip.ingest_disabled_notice')} />;
    }
    return null;
  }, [isDemo, status, t]);

  const canQuickSync = Boolean(
    status
    && !isDemo
    && !status.is_demo
    && status.has_credential
    && status.usage_ingest_active
    && status.reporting_enabled
    && status.participation_state === 'active',
  );

  const utcWindowLabel = leaderboard
    ? leaderboard.end
      ? t('ranking.table.utc_window', { start: leaderboard.start, end: leaderboard.end })
      : t('ranking.table.utc_since', { start: leaderboard.start })
    : null;

  const leaderboardErrorDetail = leaderboardQuery.isError
    ? apiErrorCode(leaderboardQuery.error) === 'ranking_unavailable'
      ? t('ranking.table.load_error_unavailable')
      : describeError(leaderboardQuery.error)
    : undefined;

  const myMetricFormatted = myEntry
    ? formatRankingMetric(myEntry.metric, metricKind, { style: tokenStyle, lang, pointsUnit })
    : null;
  const myMetricExact = myEntry
    ? formatRankingExactMetric(myEntry.metric, metricKind, pointsUnit)
    : null;

  const localTodayTip = React.useMemo(() => {
    if (!status) return {};
    const today = status.today;
    const revText = today.committed_revision > 0
      ? `${t('ranking.drawer.revision_tag', { rev: String(today.committed_revision) })} (${formatRankingCount(String(today.committed_tokens), tokenStyle, lang)})`
      : t('ranking.drawer.not_synced_yet');
    return tipCard({
      heading: `${t('ranking.drawer.today_label')} (${today.utc_day})`,
      rows: [
        { label: t('ranking.table.tokens'), value: formatRankingExactCount(String(today.local_tokens)) },
        { label: t('ranking.table.requests'), value: today.local_requests.toLocaleString('en-US') },
        { label: t('ranking.drawer.committed_stats'), value: revText },
      ],
      notes: [t('ranking.strip.local_scope_note')],
    });
  }, [lang, status, t, tokenStyle]);

  const isNotJoined = status?.participation_state === 'not_joined';

  return (
    <div className={clsx('terminal-page', styles['ranking-page'])} data-testid="ranking-page">
      <PageHeader
        title={t('ranking.title')}
        subtitle={leaderboard ? (
          <SummaryStrip
            total={leaderboard.total_entries === 1
              ? t('ranking.table.participants_one')
              : t('ranking.table.participants_count', { count: String(leaderboard.total_entries) })}
            items={[
              utcWindowLabel ? { key: 'window', label: utcWindowLabel } : false,
            ]}
          />
        ) : t('ranking.subtitle')}
        actions={(
          <>
            {status?.service_url && (
              <ToolButton
                variant="ghost"
                icon={<ExternalLinkOutlined />}
                label={t('ranking.action.open_external')}
                href={status.service_url}
                target="_blank"
                rel="noopener noreferrer"
              />
            )}
            <RefreshButton
              onRefresh={() => refreshAllMutation.mutate()}
              isRefreshing={refreshAllMutation.isPending || leaderboardQuery.isFetching}
            />
          </>
        )}
      />

      {status && (
        <Panel className={styles['ranking-cockpit']} data-testid="ranking-status-strip">
          {isNotJoined ? (
            <div className={styles['ranking-invite-row']}>
              <div className={styles['ranking-invite-copy']}>
                <div className={styles['ranking-status-head']}>
                  <StatusLabel
                    tone={rankingParticipationTone(status.participation_state, status.reporting_enabled)}
                    data-testid="ranking-participation-state"
                  >
                    {t(`ranking.status.${status.participation_state}` as Parameters<typeof t>[0])}
                  </StatusLabel>
                  {!status.is_default_service && (
                    <Tag>{t('ranking.modal.service_custom')}</Tag>
                  )}
                </div>
                <p className={styles['ranking-status-prompt']}>{t('ranking.strip.join_prompt')}</p>
                <MetaLine className={styles['ranking-invite-meta']}>
                  <span>{t('ranking.strip.join_benefit_daily')}</span>
                  <span>{t('ranking.strip.join_benefit_control')}</span>
                </MetaLine>
              </div>
              <div className={styles['ranking-status-actions']}>
                {!isDemo && !status.is_demo && (
                  <Button
                    variant="primary"
                    icon={<GithubOutlined />}
                    onClick={() => setJoinModalMode('join')}
                    data-testid="ranking-join-btn"
                  >
                    {t('ranking.action.join')}
                  </Button>
                )}
                {!isDemo && !status.is_demo && (
                  <Button
                    icon={<SettingOutlined />}
                    onClick={() => setIsManageOpen(true)}
                    data-testid="ranking-manage-btn"
                  >
                    {t('ranking.action.manage')}
                  </Button>
                )}
              </div>
            </div>
          ) : (
            <div className={styles['ranking-cockpit-main']}>
              <div className={styles['ranking-cockpit-identity']}>
                {status.display_name && (
                  <RankingAvatar avatarId={status.avatar_id} name={status.display_name} size={44} />
                )}
                <div className={styles['ranking-status-body']}>
                  <div className={styles['ranking-status-head']}>
                    {status.display_name && (
                      <span className={styles['ranking-status-name']}>{status.display_name}</span>
                    )}
                    <StatusLabel
                      tone={rankingParticipationTone(status.participation_state, status.reporting_enabled)}
                      data-testid="ranking-participation-state"
                    >
                      {t(`ranking.status.${status.participation_state}` as Parameters<typeof t>[0])}
                    </StatusLabel>
                    {!status.is_default_service && (
                      <Tag>{t('ranking.modal.service_custom')}</Tag>
                    )}
                  </div>
                  {status.last_sync_at_ms && (
                    <MetaLine>
                      <span>{t('ranking.strip.last_sync', { time: dayjs(status.last_sync_at_ms).format('MM-DD HH:mm') })}</span>
                    </MetaLine>
                  )}
                </div>
              </div>

              <div className={styles['ranking-cockpit-metrics']}>
                <div className={styles['ranking-kpi-cell']}>
                  <span className={styles['ranking-kpi-label']}>{t('ranking.strip.standing_label')}</span>
                  {myEntry ? (
                    <div className={styles['ranking-kpi-value-row']}>
                      <span className={clsx(styles['ranking-kpi-rank'], rankTierClass(myEntry.rank))}>
                        #{myEntry.rank}
                      </span>
                      {myMetricFormatted && (
                        <span
                          className={styles['ranking-kpi-sub-strong']}
                          data-tip={myMetricExact && myMetricExact !== myMetricFormatted ? myMetricExact : undefined}
                        >
                          {myMetricFormatted}
                        </span>
                      )}
                    </div>
                  ) : (
                    <span className={styles['ranking-kpi-muted']}>
                      {status.client_id && leaderboard ? t('ranking.strip.outside_top') : '—'}
                    </span>
                  )}
                </div>

                <div className={styles['ranking-kpi-cell']} {...localTodayTip}>
                  <span className={styles['ranking-kpi-label']}>{t('ranking.strip.today_label')}</span>
                  <div className={styles['ranking-kpi-value-row']}>
                    <span className={styles['ranking-kpi-value']}>
                      {formatRankingCount(String(status.today.local_tokens), tokenStyle, lang)}
                    </span>
                    <span className={styles['ranking-kpi-sub']}>
                      {t('ranking.strip.today_requests', {
                        requests: status.today.local_requests.toLocaleString('en-US'),
                      })}
                    </span>
                  </div>
                </div>
              </div>

              <div className={styles['ranking-status-actions']}>
                {!isDemo && !status.is_demo && status.participation_state === 'pending_oauth' && (
                  <Button
                    variant="primary"
                    icon={<GithubOutlined />}
                    onClick={() => setJoinModalMode(status.has_credential ? 'rejoin' : 'join')}
                    data-testid="ranking-resume-oauth-btn"
                  >
                    {t('ranking.action.resume_oauth')}
                  </Button>
                )}
                {!isDemo && !status.is_demo && status.participation_state === 'withdrawn' && (
                  <Button
                    variant="primary"
                    icon={<GithubOutlined />}
                    onClick={() => setJoinModalMode('rejoin')}
                    data-testid="ranking-rejoin-btn"
                  >
                    {t('ranking.action.rejoin')}
                  </Button>
                )}
                {canQuickSync && (
                  <Button
                    icon={<SyncOutlined spin={quickSyncMutation.isPending} />}
                    loading={quickSyncMutation.isPending}
                    onClick={() => quickSyncMutation.mutate()}
                    data-testid="ranking-sync-now-btn"
                  >
                    {t('ranking.action.sync_now')}
                  </Button>
                )}
                {!isDemo && !status.is_demo && (
                  <Button
                    icon={<SettingOutlined />}
                    onClick={() => setIsManageOpen(true)}
                    data-testid="ranking-manage-btn"
                  >
                    {t('ranking.action.manage')}
                  </Button>
                )}
              </div>
            </div>
          )}

          {statusNotice}
        </Panel>
      )}

      {statusQuery.isError && (
        <LoadFailure
          title={t('ranking.table.load_error_title')}
          error={statusQuery.error}
          onRetry={() => void statusQuery.refetch()}
        />
      )}

      <Panel className={styles['ranking-board-panel']}>
        <div className={styles['ranking-command-bar']}>
          <ResponsiveSegmented
            value={board}
            maxInline={5}
            onChange={(val) => setBoard(val as RankingBoard)}
            options={RANKING_BOARDS.map((item) => ({
              value: item,
              label: t(BOARD_LABEL_KEYS[item]),
            }))}
            data-testid="ranking-board-tabs"
          />
          <ResponsiveSegmented
            size="small"
            value={period}
            maxInline={6}
            onChange={(val) => setPeriod(val as RankingPeriod)}
            options={RANKING_PERIODS.map((item) => ({
              value: item,
              label: t(PERIOD_LABEL_KEYS[item]),
            }))}
            data-testid="ranking-period-tabs"
          />
        </div>

        <div className={styles['ranking-sub-bar']}>
          <div className={styles['ranking-formula-inline']}>
            <InfoCircleOutlined className={styles['ranking-formula-icon']} aria-hidden="true" />
            <span>{t(BOARD_FORMULA_KEYS[board])}</span>
          </div>
          <div className={styles['ranking-sub-actions']}>
            {myEntry && (
              <Button
                variant="ghost"
                size="sm"
                icon={<CompassOutlined />}
                onClick={locateMyRow}
                data-testid="ranking-locate-me"
              >
                {t('ranking.table.locate_me')}
              </Button>
            )}
            <SearchInput
              value={searchText}
              onChange={setSearchText}
              label={t('ranking.table.search_placeholder')}
              className={styles['ranking-search']}
              data-testid="ranking-search-input"
            />
          </div>
        </div>

        {leaderboardQuery.isError && !leaderboard ? (
          <LoadFailure
            title={t('ranking.table.load_error_title')}
            detail={leaderboardErrorDetail}
            onRetry={() => void leaderboardQuery.refetch()}
          />
        ) : (
          <div
            className={styles['ranking-board-content']}
            data-fetching={leaderboardQuery.isFetching && leaderboard ? 'true' : undefined}
          >
            {leaderboardQuery.isError && leaderboard && (
              <LoadFailure
                tone="warning"
                title={t('ranking.table.load_error_title')}
                detail={leaderboardErrorDetail}
                onRetry={() => void leaderboardQuery.refetch()}
              />
            )}

            {podiumEntries.length === 3 && (
              <section
                className={styles['ranking-podium']}
                aria-label={t('ranking.table.podium_label')}
                data-testid="ranking-podium"
              >
                {podiumEntries.map((entry) => {
                  const isSelf = Boolean(myClientId && entry.client_id === myClientId);
                  const metricFormatted = formatRankingMetric(entry.metric, metricKind, {
                    style: tokenStyle,
                    lang,
                    pointsUnit,
                  });
                  const metricExact = formatRankingExactMetric(entry.metric, metricKind, pointsUnit);
                  const ratio = computeRankingMetricRatio(entry.metric, board, leaderMetric);
                  return (
                    <button
                      key={entry.client_id}
                      type="button"
                      className={clsx(
                        styles['ranking-podium-card'],
                        entry.rank === 1 && styles['ranking-podium-first'],
                        entry.rank === 2 && styles['ranking-podium-second'],
                        entry.rank === 3 && styles['ranking-podium-third'],
                        isSelf && styles['ranking-podium-self'],
                      )}
                      onClick={() => focusClientRow(entry.client_id)}
                    >
                      <div className={styles['ranking-podium-head']}>
                        <span className={clsx(styles['ranking-rank-badge'], rankTierClass(entry.rank))}>
                          #{entry.rank}
                        </span>
                        <RankingAvatar avatarId={entry.avatar_id} name={entry.display_name} size={36} />
                        <div className={styles['ranking-podium-identity']}>
                          <span className={styles['ranking-podium-name']}>{entry.display_name}</span>
                          {isSelf && <Tag tone="accent">{t('ranking.table.you_tag')}</Tag>}
                        </div>
                      </div>

                      <div className={styles['ranking-podium-metric-block']}>
                        <span
                          className={styles['ranking-podium-metric']}
                          data-tip={metricExact !== metricFormatted ? metricExact : undefined}
                        >
                          {metricFormatted}
                        </span>
                        <span className={styles['ranking-podium-track']} aria-hidden="true">
                          <span
                            className={clsx(
                              styles['ranking-metric-fill'],
                              isSelf
                                ? styles['ranking-metric-fill-accent']
                                : entry.rank === 1
                                  ? styles['ranking-metric-fill-gold']
                                  : entry.rank === 3
                                    ? styles['ranking-metric-fill-bronze']
                                    : undefined,
                            )}
                            style={{ transform: `scaleX(${ratio})` }}
                          />
                        </span>
                      </div>

                      {board === 'overall' && entry.details && (
                        <dl className={styles['ranking-podium-stats']}>
                          <div>
                            <dt>{t('ranking.table.tokens')}</dt>
                            <dd>{formatRankingCount(entry.details.total_tokens, tokenStyle, lang)}</dd>
                          </div>
                          <div>
                            <dt>{t('ranking.table.success_rate')}</dt>
                            <dd>{formatRankingPercent(entry.details.success_rate)}</dd>
                          </div>
                          <div>
                            <dt>{t('ranking.table.ttft')}</dt>
                            <dd>{formatRankingDuration(entry.details.ttft_mean_ms)}</dd>
                          </div>
                        </dl>
                      )}
                    </button>
                  );
                })}
              </section>
            )}

            <div className={styles['ranking-table-wrap']}>
              <ResponsiveList<RankingLeaderboardEntry>
                columns={columns}
                dataSource={filteredEntries}
                rowKey="client_id"
                isLoading={leaderboardQuery.isLoading && !leaderboard}
                emptyText={searchText.trim()
                  ? t('ranking.table.filter_empty_title')
                  : t('ranking.table.empty_title')}
                tableProps={{
                  scroll: board === 'overall' ? { x: 860 } : undefined,
                  onRow: (entry) => ({
                    className: clsx(
                      myClientId && entry.client_id === myClientId && styles['ranking-row-self'],
                      locatedClientId === entry.client_id && styles['ranking-row-located'],
                    ) || undefined,
                    'data-ranking-client': entry.client_id,
                  } as React.HTMLAttributes<HTMLTableRowElement>),
                }}
                phone={{
                  render: (entry) => {
                    const isSelf = Boolean(myClientId && entry.client_id === myClientId);
                    const metricFormatted = formatRankingMetric(entry.metric, metricKind, {
                      style: tokenStyle,
                      lang,
                      pointsUnit,
                    });
                    const ratio = computeRankingMetricRatio(entry.metric, board, leaderMetric);
                    return (
                      <article
                        className={clsx(
                          styles['ranking-phone-card'],
                          isSelf && styles['ranking-phone-card-self'],
                          locatedClientId === entry.client_id && styles['ranking-row-located'],
                        )}
                        data-ranking-client={entry.client_id}
                      >
                        <div className={styles['ranking-phone-head']}>
                          <div className={styles['ranking-phone-identity']}>
                            {renderRankCell(entry.rank)}
                            <RankingAvatar avatarId={entry.avatar_id} name={entry.display_name} size={28} />
                            <span className={styles['ranking-participant-name']}>{entry.display_name}</span>
                            {isSelf && <Tag tone="accent">{t('ranking.table.you_tag')}</Tag>}
                          </div>
                          <span className={styles['ranking-phone-metric']}>{metricFormatted}</span>
                        </div>
                        <span className={styles['ranking-podium-track']} aria-hidden="true">
                          <span
                            className={clsx(
                              styles['ranking-metric-fill'],
                              isSelf
                                ? styles['ranking-metric-fill-accent']
                                : entry.rank === 1
                                  ? styles['ranking-metric-fill-gold']
                                  : undefined,
                            )}
                            style={{ transform: `scaleX(${ratio})` }}
                          />
                        </span>
                        {board === 'overall' && entry.details && (
                          <dl className={styles['ranking-phone-grid']}>
                            <div className={styles['ranking-phone-item']}>
                              <dt>{t('ranking.table.tokens')}</dt>
                              <dd>{formatRankingCount(entry.details.total_tokens, tokenStyle, lang)}</dd>
                            </div>
                            <div className={styles['ranking-phone-item']}>
                              <dt>{t('ranking.table.requests')}</dt>
                              <dd>{formatRankingCount(entry.details.request_count, tokenStyle, lang)}</dd>
                            </div>
                            <div className={styles['ranking-phone-item']}>
                              <dt>{t('ranking.table.success_rate')}</dt>
                              <dd>{formatRankingPercent(entry.details.success_rate)}</dd>
                            </div>
                            <div className={styles['ranking-phone-item']}>
                              <dt>{t('ranking.table.cache_rate')}</dt>
                              <dd>{formatRankingPercent(entry.details.cache_read_rate)}</dd>
                            </div>
                            <div className={styles['ranking-phone-item']}>
                              <dt>{t('ranking.table.ttft')}</dt>
                              <dd>{formatRankingDuration(entry.details.ttft_mean_ms)}</dd>
                            </div>
                            <div className={styles['ranking-phone-item']}>
                              <dt>{t('ranking.table.latency')}</dt>
                              <dd>{formatRankingDuration(entry.details.latency_mean_ms)}</dd>
                            </div>
                          </dl>
                        )}
                      </article>
                    );
                  },
                }}
              />
            </div>

            {leaderboard && (
              <div className={styles['ranking-table-foot']}>
                <span>
                  {t('ranking.table.showing', {
                    shown: String(filteredEntries.length),
                    total: String(leaderboard.total_entries),
                  })}
                </span>
                {leaderboard.generated_at && (
                  <span>
                    {t('ranking.table.cached_at', {
                      time: dayjs(leaderboard.generated_at).format('MM-DD HH:mm:ss'),
                    })}
                  </span>
                )}
              </div>
            )}
          </div>
        )}
      </Panel>

      {status && !isDemo && !status.is_demo && (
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
            onOpenProfileModal={() => {
              setIsManageOpen(false);
              setJoinModalMode('profile');
            }}
          />
        </>
      )}
    </div>
  );
};
