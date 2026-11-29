import React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { api, describeError } from '../../api/client';
import { QUERY_KEYS } from '../../api/queryKeys';
import { AppDrawer } from '../../components/common/AppDrawer';
import { ConfirmAction } from '../../components/common/ConfirmAction';
import { CopyButton } from '../../components/common/CopyButton';
import { EmptyState } from '../../components/common/EmptyState';
import { FactList } from '../../components/common/FactList';
import { MetaLine } from '../../components/common/MetaLine';
import { ResponsiveSegmented } from '../../components/common/ResponsiveSegmented';
import { SectionHeading } from '../../components/common/SectionHeading';
import { SettingRow } from '../../components/common/SettingRow';
import { StatusLabel } from '../../components/common/StatusLabel';
import { Switch } from '../../components/common/Switch';
import { Notice, useToast } from '../../components/feedback';
import {
  EditOutlined,
  ExternalLinkOutlined,
  RollbackOutlined,
  SaveOutlined,
  StopOutlined,
  SyncOutlined,
} from '../../components/icons';
import { useI18n } from '../../i18n';
import { useTokenDisplayStyle } from '../../types/tokenDisplayContext';
import {
  formatRankingCount,
  formatRankingDuration,
  rankingDayTone,
  rankingParticipationTone,
  type RankingDaySyncStatus,
  type RankingStatus,
} from '../../types/ranking';
import dayjs from '../../utils/time';
import { RankingAvatar } from './RankingAvatar';
import styles from './RankingPage.module.css';

export interface RankingManageDrawerProps {
  open: boolean;
  status: RankingStatus;
  onClose: () => void;
  onStatusUpdated: (next: RankingStatus) => void;
  onOpenProfileModal: () => void;
}

export const RankingManageDrawer: React.FC<RankingManageDrawerProps> = ({
  open,
  status,
  onClose,
  onStatusUpdated,
  onOpenProfileModal,
}) => {
  const { t, lang } = useI18n();
  const toast = useToast();
  const queryClient = useQueryClient();
  const { style: tokenStyle } = useTokenDisplayStyle();

  const [previewDay, setPreviewDay] = React.useState<'today' | 'yesterday'>('today');
  const [serviceUrlDraft, setServiceUrlDraft] = React.useState(status.service_url);

  React.useEffect(() => {
    if (open) {
      setServiceUrlDraft(status.service_url);
    }
  }, [open, status.service_url]);

  const previewQuery = useQuery({
    queryKey: QUERY_KEYS.rankingPreview(previewDay),
    queryFn: () => api.getRankingPreview(previewDay),
    enabled: open,
    staleTime: 15_000,
  });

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

  const saveServiceMutation = useMutation({
    mutationFn: (serviceUrl: string) => api.updateRankingSettings({
      service_url: serviceUrl.trim(),
      config_revision: status.config_revision,
    }),
    onSuccess: (next) => {
      onStatusUpdated(next);
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingAvatars });
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
      toast.success(t('ranking.toast.service_saved'));
    },
    onError: (err) => toast.error(describeError(err)),
  });

  const syncMutation = useMutation({
    mutationFn: (payload?: { force_conflict_override?: boolean; target_day?: string }) => api.syncRankingNow(payload),
    onSuccess: (res) => {
      onStatusUpdated(res.status);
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

  const canEditService = !status.has_credential && !status.pending_oauth;
  const serviceChanged = serviceUrlDraft.trim() !== status.service_url;
  const canToggleReporting = status.participation_state === 'active' || status.participation_state === 'paused';
  const canWithdraw = status.has_credential && status.participation_state !== 'withdrawn';
  const canSync = status.has_credential
    && status.usage_ingest_active
    && status.reporting_enabled
    && status.participation_state === 'active';

  const renderDayCard = (label: string, day: RankingDaySyncStatus) => {
    const needsForceOverride = day.status === 'conflict' || day.status === 'regression_hold';
    return (
      <div className={styles['ranking-day-card']} key={day.utc_day} data-testid={`ranking-day-${day.utc_day}`}>
        <div className={styles['ranking-day-head']}>
          <span className={styles['ranking-day-title']}>
            {label} ({day.utc_day})
          </span>
          <StatusLabel tone={rankingDayTone(day.status)}>
            {t(`ranking.day_status.${day.status}` as Parameters<typeof t>[0])}
          </StatusLabel>
        </div>
        <FactList
          emphasis="quiet"
          facts={[
            {
              key: 'local',
              label: t('ranking.drawer.local_stats'),
              value: `${formatRankingCount(String(day.local_tokens), tokenStyle, lang)} / ${day.local_requests.toLocaleString('en-US')}`,
            },
            {
              key: 'committed',
              label: t('ranking.drawer.committed_stats'),
              value: day.committed_revision > 0
                ? `#${day.committed_revision} (${formatRankingCount(String(day.committed_tokens), tokenStyle, lang)})`
                : '—',
            },
          ]}
        />
        {day.has_ingest_gap && (
          <Notice tone="info" title={t('ranking.drawer.ingest_gap_note')} />
        )}
        {day.status === 'conflict' && (
          <Notice
            tone="warning"
            title={t('ranking.drawer.conflict_note', { remote: String(day.remote_conflict_revision ?? day.committed_revision) })}
          />
        )}
        {day.status === 'regression_hold' && (
          <Notice tone="warning" title={t('ranking.drawer.regression_note')} />
        )}
        {day.last_error_message && day.status !== 'conflict' && day.status !== 'regression_hold' && (
          <Notice tone="error" title={day.last_error_message} />
        )}
        {needsForceOverride && canSync && (
          <div>
            <ConfirmAction
              title={t('ranking.drawer.force_sync_confirm_title')}
              description={t('ranking.drawer.force_sync_confirm_desc')}
              confirmLabel={t('ranking.action.force_sync')}
              onConfirm={async () => {
                await syncMutation.mutateAsync({ force_conflict_override: true, target_day: day.utc_day });
              }}
            >
              <Button size="sm" variant="secondary" icon={<SyncOutlined />} loading={syncMutation.isPending}>
                {t('ranking.action.force_sync')}
              </Button>
            </ConfirmAction>
          </div>
        )}
      </div>
    );
  };

  const identityFacts = [
    ...(status.client_id
      ? [{
          key: 'seat',
          label: t('ranking.drawer.seat_id'),
          value: (
            <MetaLine>
              <code>{status.client_id}</code>
              <CopyButton text={status.client_id} />
            </MetaLine>
          ),
        }]
      : []),
    ...(status.cpa_server_id || status.bound_server_id
      ? [{
          key: 'server',
          label: t('ranking.drawer.cpa_server_id'),
          value: <code>{status.cpa_server_id || status.bound_server_id}</code>,
        }]
      : []),
    {
      key: 'service',
      label: t('ranking.drawer.service_url'),
      value: (
        <MetaLine>
          <span>{status.service_url}</span>
          <Button
            variant="ghost"
            size="icon-sm"
            icon={<ExternalLinkOutlined />}
            href={status.service_url}
            target="_blank"
            rel="noopener noreferrer"
            aria-label={t('ranking.action.open_external')}
          />
        </MetaLine>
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
      <div className={styles['ranking-drawer-body']}>
        <section className={styles['ranking-drawer-section']}>
          <SectionHeading
            title={t('ranking.drawer.identity_section')}
            extra={(
              <StatusLabel tone={rankingParticipationTone(status.participation_state, status.reporting_enabled)}>
                {t(`ranking.status.${status.participation_state}` as Parameters<typeof t>[0])}
              </StatusLabel>
            )}
          />
          {status.display_name && (
            <div className={styles['ranking-participant-cell']}>
              <RankingAvatar avatarId={status.avatar_id} name={status.display_name} size={36} />
              <div className={styles['ranking-status-body']}>
                <span className={styles['ranking-status-name']}>{status.display_name}</span>
                {status.last_sync_at_ms && (
                  <MetaLine>
                    <span>{t('ranking.strip.last_sync', { time: dayjs(status.last_sync_at_ms).format('MM-DD HH:mm') })}</span>
                  </MetaLine>
                )}
              </div>
            </div>
          )}
          <FactList facts={identityFacts} emphasis="quiet" />
          {status.has_credential && status.participation_state !== 'disabled' && (
            <div>
              <Button
                size="sm"
                icon={<EditOutlined />}
                onClick={onOpenProfileModal}
                data-testid="ranking-update-profile"
              >
                {t('ranking.action.update_profile')}
              </Button>
            </div>
          )}
          {canEditService && (
            <div className={styles['ranking-service-row']}>
              <Input
                value={serviceUrlDraft}
                onChange={(event) => setServiceUrlDraft(event.target.value)}
                placeholder={t('ranking.modal.service_placeholder')}
                className={styles['ranking-service-input']}
                data-testid="ranking-drawer-service-url"
              />
              <Button
                icon={<SaveOutlined />}
                disabled={!serviceChanged || !serviceUrlDraft.trim()}
                loading={saveServiceMutation.isPending}
                onClick={() => saveServiceMutation.mutate(serviceUrlDraft)}
                data-testid="ranking-drawer-save-service"
              >
                {t('ranking.action.save_service')}
              </Button>
            </div>
          )}
        </section>

        <section className={styles['ranking-drawer-section']}>
          <SectionHeading
            title={t('ranking.drawer.reporting_section')}
            extra={canSync ? (
              <Button
                size="sm"
                icon={<SyncOutlined spin={syncMutation.isPending} />}
                loading={syncMutation.isPending}
                onClick={() => syncMutation.mutate({})}
                data-testid="ranking-drawer-sync-now"
              >
                {t('ranking.action.sync_now')}
              </Button>
            ) : undefined}
          />
          {canToggleReporting && (
            <SettingRow
              label={t('ranking.drawer.reporting_switch')}
              control={(
                <Switch
                  checked={status.reporting_enabled}
                  disabled={!status.usage_ingest_active && !status.reporting_enabled}
                  loading={toggleReportingMutation.isPending}
                  onChange={(checked) => toggleReportingMutation.mutate(checked)}
                  aria-label={t('ranking.drawer.reporting_switch')}
                  data-testid="ranking-reporting-switch"
                />
              )}
            />
          )}
          {renderDayCard(t('ranking.drawer.today_label'), status.today)}
          {renderDayCard(t('ranking.drawer.yesterday_label'), status.yesterday)}
        </section>

        <section className={styles['ranking-drawer-section']}>
          <SectionHeading
            title={t('ranking.drawer.preview_section')}
            extra={(
              <ResponsiveSegmented
                size="small"
                value={previewDay}
                onChange={(val) => setPreviewDay(val as 'today' | 'yesterday')}
                options={[
                  { value: 'today', label: t('ranking.periods.today') },
                  { value: 'yesterday', label: t('ranking.periods.yesterday') },
                ]}
              />
            )}
          />
          {previewQuery.data && previewQuery.data.items.length > 0 ? (
            <>
              <MetaLine>
                <span>{previewQuery.data.utc_day}</span>
                <span>
                  {previewQuery.data.source === 'usage_facts_daily'
                    ? t('ranking.drawer.preview_source_facts')
                    : t('ranking.drawer.preview_source_events')}
                </span>
                <span>{`${t('ranking.table.tokens')} ${formatRankingCount(String(previewQuery.data.total_tokens), tokenStyle, lang)}`}</span>
              </MetaLine>
              <div className={styles['ranking-preview-list']} data-testid="ranking-preview-list">
                {previewQuery.data.items.map((item) => (
                  <div key={item.model} className={styles['ranking-preview-row']}>
                    <span className={styles['ranking-preview-model']}>{item.model}</span>
                    <MetaLine>
                      <span>{`${t('ranking.table.tokens')} ${formatRankingCount(item.total_tokens, tokenStyle, lang)}`}</span>
                      <span>{`${t('ranking.table.requests')} ${item.request_count}`}</span>
                      {item.ttft_avg_ms !== null && (
                        <span>{`${t('ranking.table.ttft')} ${formatRankingDuration(item.ttft_avg_ms)}`}</span>
                      )}
                      {item.latency_avg_ms !== null && (
                        <span>{`${t('ranking.table.latency')} ${formatRankingDuration(item.latency_avg_ms)}`}</span>
                      )}
                    </MetaLine>
                  </div>
                ))}
              </div>
            </>
          ) : (
            <EmptyState size="compact" title={t('ranking.drawer.preview_empty')} />
          )}
        </section>

        {(canWithdraw || status.has_credential) && (
          <section className={styles['ranking-drawer-section']}>
            <SectionHeading title={t('ranking.drawer.danger_section')} />
            <div className={styles['ranking-danger-actions']}>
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
              {status.has_credential && (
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
                    variant="destructive-secondary"
                    icon={<RollbackOutlined />}
                    loading={resetMutation.isPending}
                    data-testid="ranking-reset-btn"
                  >
                    {t('ranking.action.reset')}
                  </Button>
                </ConfirmAction>
              )}
            </div>
          </section>
        )}
      </div>
    </AppDrawer>
  );
};
