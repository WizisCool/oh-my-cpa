import React from 'react';
import { cn } from '@/lib/utils';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/components/ui/button';
import { api, describeError } from '../../api/client';
import { QUERY_KEYS } from '../../api/queryKeys';
import { AppDrawer } from '../../components/common/AppDrawer';
import { ConfirmAction } from '../../components/common/ConfirmAction';
import { CopyButton } from '../../components/common/CopyButton';
import { FactList } from '../../components/common/FactList';
import { MetaLine } from '../../components/common/MetaLine';
import { SectionHeading } from '../../components/common/SectionHeading';
import { StatusLabel } from '../../components/common/StatusLabel';
import { Switch } from '../../components/common/Switch';
import { ToolButton } from '../../components/common/ToolButton';
import { Notice, useToast } from '../../components/feedback';
import {
  ExternalLinkOutlined,
  EyeOutlined,
  GithubOutlined,
  RollbackOutlined,
  StopOutlined,
  SyncOutlined,
} from '../../components/icons';
import { useI18n } from '../../i18n';
import { useTokenDisplayStyle } from '../../types/tokenDisplayContext';
import {
  formatCompactServerId,
  formatRankingCount,
  rankingDayTone,
  rankingParticipationTone,
  type RankingDaySyncStatus,
  type RankingStatus,
} from '../../types/ranking';
import dayjs from '../../utils/time';
import { RankingAvatar } from './RankingAvatar';
import { RankingPreviewModal } from './RankingPreviewModal';
import styles from './RankingPage.module.css';

export interface RankingManageDrawerProps {
  open: boolean;
  status: RankingStatus;
  onClose: () => void;
  onStatusUpdated: (next: RankingStatus) => void;
  onOpenSyncModal: () => void;
}

export const RankingManageDrawer: React.FC<RankingManageDrawerProps> = ({
  open,
  status,
  onClose,
  onStatusUpdated,
  onOpenSyncModal,
}) => {
  const { t, lang } = useI18n();
  const toast = useToast();
  const queryClient = useQueryClient();
  const { style: tokenStyle } = useTokenDisplayStyle();

  const [isPreviewOpen, setIsPreviewOpen] = React.useState(false);

  React.useEffect(() => {
    if (!open) setIsPreviewOpen(false);
  }, [open]);

  const toggleReportingMutation = useMutation({
    mutationFn: (enabled: boolean) => api.updateRankingSettings({
      reporting_enabled: enabled,
      config_revision: status.config_revision,
    }),
    onSuccess: (next, enabled) => {
      onStatusUpdated(next);
      toast.success(enabled ? t('ranking.toast.resumed') : t('ranking.toast.paused'));
    },
    onError: (err) => toast.error(describeError(err)),
  });

  const syncMutation = useMutation({
    mutationFn: (payload?: { force_conflict_override?: boolean; target_day?: string }) => api.syncRankingNow(payload),
    onSuccess: (res) => {
      onStatusUpdated(res.status);
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
      // A day that failed outweighs one that went up; each day's row shows which is which.
      if (res.failed_days.length > 0) {
        toast.error(res.status.last_error_message || t('ranking.day_status.error'));
      } else if (res.synced_days.length > 0) {
        toast.success(t('ranking.toast.synced'));
      } else {
        toast.info(t('ranking.toast.synced_noop'));
      }
    },
    onError: (err) => toast.error(describeError(err)),
  });

  const withdrawMutation = useMutation({
    mutationFn: () => api.withdrawRanking(),
    onSuccess: (next) => {
      onStatusUpdated(next);
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
      toast.success(t('ranking.toast.withdrawn'));
    },
    onError: (err) => toast.error(describeError(err)),
  });

  const resetMutation = useMutation({
    mutationFn: () => api.resetRankingLocal(),
    onSuccess: (next) => {
      onStatusUpdated(next);
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
      toast.success(t('ranking.toast.reset'));
      onClose();
    },
    onError: (err) => toast.error(describeError(err)),
  });

  const canResetBinding = status.has_credential || status.participation_state === 'service_url_mismatch';
  const canToggleReporting = status.participation_state === 'active' || status.participation_state === 'paused';
  const canWithdraw = status.has_credential && status.participation_state !== 'withdrawn';
  const canSync = status.has_credential
    && status.usage_ingest_active
    && status.reporting_enabled
    && status.participation_state === 'active';

  const dayNotes = (day: RankingDaySyncStatus): React.ReactNode[] => {
    const notes: React.ReactNode[] = [];
    if (day.has_ingest_gap) {
      notes.push(<Notice key="gap" tone="info" title={t('ranking.drawer.ingest_gap_note')} />);
    }
    if (day.status === 'conflict' || day.status === 'regression_hold') {
      notes.push(
        <Notice
          key="hold"
          tone="warning"
          title={day.status === 'conflict'
            ? t('ranking.drawer.conflict_note', { remote: String(day.remote_conflict_revision ?? day.committed_revision) })
            : t('ranking.drawer.regression_note')}
          action={canSync ? (
            <ConfirmAction
              title={t('ranking.drawer.force_sync_confirm_title')}
              description={t('ranking.drawer.force_sync_confirm_desc')}
              confirmLabel={t('ranking.action.force_sync')}
              onConfirm={async () => {
                await syncMutation.mutateAsync({ force_conflict_override: true, target_day: day.utc_day });
              }}
            >
              <Button size="sm" icon={<SyncOutlined />} loading={syncMutation.isPending}>
                {t('ranking.action.force_sync')}
              </Button>
            </ConfirmAction>
          ) : undefined}
        />,
      );
    } else if (day.last_error_message) {
      notes.push(<Notice key="error" tone="error" title={day.last_error_message} />);
    }
    return notes;
  };

  const renderDay = (label: string, day: RankingDaySyncStatus) => (
    <React.Fragment key={day.utc_day}>
      <div role="row" className={styles['day-row']} data-testid={`ranking-day-${day.utc_day}`}>
        <span role="cell" className={styles['day-name']}>
          <span>{label}</span>
          <span className={styles['day-date']}>{day.utc_day}</span>
        </span>
        <span role="cell" className={styles['day-num']} data-tip={t('ranking.strip.today_requests', { requests: day.local_requests.toLocaleString('en-US') })}>
          {formatRankingCount(String(day.local_tokens), tokenStyle, lang)}
        </span>
        <span role="cell" className={styles['day-num']}>
          {day.committed_revision > 0 ? (
            <span data-tip={t('ranking.drawer.revision_tag', { rev: String(day.committed_revision) })}>
              {formatRankingCount(String(day.committed_tokens), tokenStyle, lang)}
            </span>
          ) : (
            <span className={styles['day-none']}>—</span>
          )}
        </span>
        <span role="cell" className={styles['day-state']}>
          <StatusLabel tone={rankingDayTone(day.status)}>
            {t(`ranking.day_status.${day.status}` as Parameters<typeof t>[0])}
          </StatusLabel>
        </span>
      </div>
      {dayNotes(day).map((note, index) => (
        <div key={index} className={styles['day-note']}>{note}</div>
      ))}
    </React.Fragment>
  );

  const canSyncProfile = status.has_credential && status.participation_state !== 'disabled';
  const fullServerId = status.cpa_server_id || status.bound_server_id || '';
  const identityFacts = [
    ...(status.client_id
      ? [{
          key: 'seat',
          label: t('ranking.drawer.seat_id'),
          value: (
            <span className={styles['fact-inline']}>
              <code>{status.client_id}</code>
              <CopyButton text={status.client_id} />
            </span>
          ),
        }]
      : []),
    ...(fullServerId
      ? [{
          key: 'server',
          label: t('ranking.drawer.cpa_server_id'),
          value: (
            <span className={styles['fact-inline']}>
              <code data-tip={fullServerId}>{formatCompactServerId(fullServerId)}</code>
              <CopyButton text={fullServerId} />
            </span>
          ),
        }]
      : []),
    {
      key: 'service',
      label: t('ranking.drawer.service_url'),
      value: (
        <span className={styles['fact-inline']}>
          <span className={styles['fact-text']} data-tip={status.service_url} data-tip-overflow="">{status.service_url}</span>
          <ToolButton
            variant="ghost"
            size="icon-sm"
            icon={<ExternalLinkOutlined />}
            label={t('ranking.action.open_external')}
            href={status.service_url}
            target="_blank"
            rel="noopener noreferrer"
          />
        </span>
      ),
    },
  ];

  return (
    <AppDrawer
      open={open}
      title={t('ranking.drawer.title')}
      onClose={onClose}
      width="medium"
      widthKey="ranking-manage"
      data-testid="ranking-manage-drawer"
    >
      <div className={styles['drawer']}>
        <section className={styles['drawer-section']}>
          <div className={styles['seat-head']}>
            <RankingAvatar avatarUrl={status.avatar_url} avatarId={status.avatar_id} name={status.display_name} size={40} />
            <span className={styles['seat-head-text']}>
              {status.display_name && <span className={styles['seat-head-name']}>{status.display_name}</span>}
              <MetaLine>
                <StatusLabel tone={rankingParticipationTone(status.participation_state, status.reporting_enabled)}>
                  {t(`ranking.status.${status.participation_state}` as Parameters<typeof t>[0])}
                </StatusLabel>
                {status.last_sync_at_ms && (
                  <span>{t('ranking.strip.last_sync', { time: dayjs(status.last_sync_at_ms).format('MM-DD HH:mm') })}</span>
                )}
              </MetaLine>
            </span>
            {canSyncProfile && (
              <ToolButton
                variant="ghost"
                icon={<GithubOutlined />}
                label={t('ranking.action.sync_profile')}
                onClick={onOpenSyncModal}
                data-testid="ranking-sync-profile"
              />
            )}
          </div>
          <FactList facts={identityFacts} emphasis="quiet" />
        </section>

        <section className={styles['drawer-section']}>
          <SectionHeading
            title={t('ranking.drawer.reporting_section')}
            extra={(
              <span className={styles['drawer-tools']}>
                <ToolButton
                  size="sm"
                  variant="ghost"
                  icon={<EyeOutlined />}
                  label={t('ranking.action.open_preview')}
                  onClick={() => setIsPreviewOpen(true)}
                  data-testid="ranking-open-preview-btn"
                />
                {canSync && (
                  <Button
                    size="sm"
                    icon={<SyncOutlined />}
                    loading={syncMutation.isPending}
                    onClick={() => syncMutation.mutate({})}
                    data-testid="ranking-drawer-sync-now"
                  >
                    {t('ranking.action.report_now')}
                  </Button>
                )}
              </span>
            )}
          />
          {canToggleReporting && (
            <label className={styles['setting-row']}>
              <span>{t('ranking.drawer.reporting_switch')}</span>
              <Switch
                checked={status.reporting_enabled}
                disabled={!status.usage_ingest_active && !status.reporting_enabled}
                loading={toggleReportingMutation.isPending}
                onChange={(checked) => toggleReportingMutation.mutate(checked)}
                aria-label={t('ranking.drawer.reporting_switch')}
                data-testid="ranking-reporting-switch"
              />
            </label>
          )}
          <div role="table" className={styles['days']} aria-label={t('ranking.drawer.reporting_section')}>
            <div role="row" className={cn(styles['day-row'], styles['day-head'])}>
              <span role="columnheader" />
              <span role="columnheader" className={styles['day-num']}>{t('ranking.drawer.local_stats')}</span>
              <span role="columnheader" className={styles['day-num']}>{t('ranking.drawer.committed_stats')}</span>
              <span role="columnheader" />
            </div>
            {renderDay(t('ranking.drawer.today_label'), status.today)}
            {renderDay(t('ranking.drawer.yesterday_label'), status.yesterday)}
          </div>
        </section>

        {canResetBinding && (
          <section className={styles['drawer-section']}>
            <SectionHeading title={t('ranking.drawer.danger_section')} />
            <div className={styles['danger-actions']}>
              {canWithdraw && (
                <ConfirmAction
                  title={t('ranking.drawer.withdraw_confirm_title')}
                  description={t('ranking.drawer.withdraw_confirm_desc')}
                  confirmLabel={t('ranking.action.withdraw')}
                  isDanger
                  onConfirm={async () => {
                    await withdrawMutation.mutateAsync();
                  }}
                >
                  <Button
                    variant="destructive-secondary"
                    icon={<StopOutlined />}
                    loading={withdrawMutation.isPending}
                    data-testid="ranking-withdraw-btn"
                  >
                    {t('ranking.action.withdraw')}
                  </Button>
                </ConfirmAction>
              )}

              <ConfirmAction
                title={t('ranking.drawer.reset_confirm_title')}
                description={t('ranking.drawer.reset_confirm_desc')}
                confirmLabel={t('ranking.action.reset')}
                isDanger
                onConfirm={async () => {
                  await resetMutation.mutateAsync();
                }}
              >
                <Button
                  variant="ghost"
                  icon={<RollbackOutlined />}
                  disabled={status.reporting_enabled && status.participation_state === 'active'}
                  loading={resetMutation.isPending}
                  data-testid="ranking-reset-btn"
                >
                  {t('ranking.action.reset')}
                </Button>
              </ConfirmAction>
            </div>
          </section>
        )}
      </div>

      <RankingPreviewModal
        open={open && isPreviewOpen}
        onClose={() => setIsPreviewOpen(false)}
      />
    </AppDrawer>
  );
};
