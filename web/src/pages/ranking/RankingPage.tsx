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
import { Tag } from '../../components/common/Tag';
import { Toolbar } from '../../components/common/Toolbar';
import { Tooltip } from '../../components/common/Tooltip';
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

function renderRankCell(rank: number): React.ReactNode {
  if (rank === 1) {
    return (
      <span className={styles['ranking-rank-cell']}>
        <span className={clsx(styles['ranking-rank-badge'], styles['ranking-rank-gold'])}>#1</span>
      </span>
    );
  }
  if (rank === 2) {
    return (
      <span className={styles['ranking-rank-cell']}>
        <span className={clsx(styles['ranking-rank-badge'], styles['ranking-rank-silver'])}>#2</span>
      </span>
    );
  }
  if (rank === 3) {
    return (
      <span className={styles['ranking-rank-cell']}>
        <span className={clsx(styles['ranking-rank-badge'], styles['ranking-rank-bronze'])}>#3</span>
      </span>
    );
  }
  return <span className={styles['ranking-rank-cell']}>#{rank}</span>;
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

  const filteredEntries = React.useMemo(
    () => filterRankingEntries(leaderboard?.entries ?? [], searchText),
    [leaderboard?.entries, searchText],
  );

  const locateMyRow = React.useCallback(() => {
    if (!myClientId) return;
    if (searchText.trim()) setSearchText('');
    window.requestAnimationFrame(() => {
      const el = document.querySelector(`[data-ranking-client="${CSS.escape(myClientId)}"]`);
      if (el instanceof HTMLElement) {
        el.scrollIntoView({ behavior: 'smooth', block: 'center' });
      }
    });
  }, [myClientId, searchText]);

  const columns: ColumnsType<RankingLeaderboardEntry> = React.useMemo(() => {
    const base: ColumnsType<RankingLeaderboardEntry> = [
      {
        key: 'rank',
        title: t('ranking.table.rank'),
        width: 84,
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
        sortOrder: board === 'ttft' ? 'ascending' : 'descending',
        render: (_, entry) => {
          const formatted = formatRankingMetric(entry.metric, metricKind, {
            style: tokenStyle,
            lang,
            pointsUnit,
          });
          const exact = formatRankingExactMetric(entry.metric, metricKind, pointsUnit);
          return (
            <span
              className={styles['ranking-metric-cell']}
              data-tip={exact !== formatted ? exact : undefined}
            >
              {formatted}
            </span>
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
  }, [board, lang, metricKind, myClientId, pointsUnit, t, tokenStyle]);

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

  return (
    <div className={clsx('terminal-page', styles['ranking-page'])} data-testid="ranking-page">
      <PageHeader
        title={t('ranking.title')}
        subtitle={t('ranking.subtitle')}
        actions={(
          <>
            {status?.service_url && (
              <Tooltip title={t('ranking.action.open_external')}>
                <Button
                  variant="ghost"
                  size="icon"
                  icon={<ExternalLinkOutlined />}
                  href={status.service_url}
                  target="_blank"
                  rel="noopener noreferrer"
                  aria-label={t('ranking.action.open_external')}
                />
              </Tooltip>
            )}
            <RefreshButton
              onRefresh={() => refreshAllMutation.mutate()}
              isRefreshing={refreshAllMutation.isPending || leaderboardQuery.isFetching}
            />
          </>
        )}
      />

      {status && (
        <Panel className={styles['ranking-status-panel']} data-testid="ranking-status-strip">
          <div className={styles['ranking-status-main']}>
            <div className={styles['ranking-status-identity']}>
              {status.display_name && (
                <RankingAvatar avatarId={status.avatar_id} name={status.display_name} size={40} />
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
                {status.participation_state === 'not_joined' ? (
                  <p className={styles['ranking-status-prompt']}>{t('ranking.strip.join_prompt')}</p>
                ) : (
                  <MetaLine>
                    {myEntry
                      ? <span>{t('ranking.strip.my_rank', { rank: String(myEntry.rank) })}</span>
                      : status.client_id && leaderboard
                        ? <span>{t('ranking.strip.outside_top')}</span>
                        : null}
                    {status.last_sync_at_ms && (
                      <span>{t('ranking.strip.last_sync', { time: dayjs(status.last_sync_at_ms).format('MM-DD HH:mm') })}</span>
                    )}
                    {status.today.local_requests > 0 && (
                      <span>
                        {t('ranking.strip.today_summary', {
                          requests: status.today.local_requests.toLocaleString('en-US'),
                        })}
                      </span>
                    )}
                  </MetaLine>
                )}
              </div>
            </div>

            <div className={styles['ranking-status-actions']}>
              {!isDemo && !status.is_demo && status.participation_state === 'not_joined' && (
                <Button
                  variant="primary"
                  icon={<GithubOutlined />}
                  onClick={() => setJoinModalMode('join')}
                  data-testid="ranking-join-btn"
                >
                  {t('ranking.action.join')}
                </Button>
              )}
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

      <Panel className={styles['ranking-controls-panel']}>
        <div className={styles['ranking-controls-bar']}>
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
          <Tooltip title={t(BOARD_FORMULA_KEYS[board])}>
            <Button
              variant="ghost"
              size="sm"
              icon={<InfoCircleOutlined />}
              aria-label={t('ranking.boards.formula_title')}
            >
              {t('ranking.boards.formula_title')}
            </Button>
          </Tooltip>
        </div>

        <Toolbar
          variant="ruled"
          end={(
            <>
              {myEntry && (
                <Button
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
            </>
          )}
        >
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
        </Toolbar>

        {leaderboardQuery.isError && !leaderboard ? (
          <LoadFailure
            title={t('ranking.table.load_error_title')}
            detail={leaderboardErrorDetail}
            onRetry={() => void leaderboardQuery.refetch()}
          />
        ) : (
          <>
            {leaderboardQuery.isError && leaderboard && (
              <LoadFailure
                tone="warning"
                title={t('ranking.table.load_error_title')}
                detail={leaderboardErrorDetail}
                onRetry={() => void leaderboardQuery.refetch()}
              />
            )}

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
                  className: myClientId && entry.client_id === myClientId ? styles['ranking-row-self'] : undefined,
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
                  return (
                    <article
                      className={clsx(styles['ranking-phone-card'], isSelf && styles['ranking-phone-card-self'])}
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

            {leaderboard && (
              <div className={styles['ranking-table-foot']}>
                <MetaLine>
                  <span>
                    {t('ranking.table.showing', {
                      shown: String(filteredEntries.length),
                      total: String(leaderboard.total_entries),
                    })}
                  </span>
                  {utcWindowLabel && <span>{utcWindowLabel}</span>}
                </MetaLine>
                {leaderboard.generated_at && (
                  <span>
                    {t('ranking.table.cached_at', {
                      time: dayjs(leaderboard.generated_at).format('MM-DD HH:mm:ss'),
                    })}
                  </span>
                )}
              </div>
            )}
          </>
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
