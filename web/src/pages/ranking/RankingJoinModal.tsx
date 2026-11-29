import React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { api, describeError } from '../../api/client';
import { QUERY_KEYS } from '../../api/queryKeys';
import { AppModal } from '../../components/common/AppModal';
import { EmptyState } from '../../components/common/EmptyState';
import { Fold } from '../../components/common/Fold';
import { MetaLine } from '../../components/common/MetaLine';
import { StatusLabel } from '../../components/common/StatusLabel';
import { Tag } from '../../components/common/Tag';
import { Notice, useToast } from '../../components/feedback';
import {
  ExternalLinkOutlined,
  GithubOutlined,
  ReloadOutlined,
  SaveOutlined,
} from '../../components/icons';
import { useI18n } from '../../i18n';
import { useTokenDisplayStyle } from '../../types/tokenDisplayContext';
import {
  computePreviewModelShares,
  formatRankingCount,
  formatRankingDuration,
  formatRankingExactCount,
  type RankingCompleteOutcome,
  type RankingStatus,
} from '../../types/ranking';
import { RankingAvatar } from './RankingAvatar';
import styles from './RankingPage.module.css';

export interface RankingJoinModalProps {
  open: boolean;
  mode: 'join' | 'rejoin' | 'profile';
  status: RankingStatus;
  onClose: () => void;
  onStatusUpdated: (next: RankingStatus) => void;
}

const OAUTH_POLL_INTERVAL_MS = 2500;

export const RankingJoinModal: React.FC<RankingJoinModalProps> = ({
  open,
  mode,
  status,
  onClose,
  onStatusUpdated,
}) => {
  const { t, lang } = useI18n();
  const toast = useToast();
  const queryClient = useQueryClient();
  const { style: tokenStyle } = useTokenDisplayStyle();

  const [selectedAvatarId, setSelectedAvatarId] = React.useState<string | null>(null);
  const [serviceUrlDraft, setServiceUrlDraft] = React.useState(status.service_url);
  const [isPreviewExpanded, setIsPreviewExpanded] = React.useState(false);

  React.useEffect(() => {
    if (open) {
      setSelectedAvatarId(null);
      setServiceUrlDraft(status.service_url);
      setIsPreviewExpanded(false);
    }
  }, [open, status.service_url]);

  const avatarsQuery = useQuery({
    queryKey: QUERY_KEYS.rankingAvatars,
    queryFn: () => api.getRankingAvatars(false),
    enabled: open,
    staleTime: 10 * 60_000,
    retry: 1,
  });

  const previewQuery = useQuery({
    queryKey: QUERY_KEYS.rankingPreview('today'),
    queryFn: () => api.getRankingPreview('today'),
    enabled: open && isPreviewExpanded,
    staleTime: 30_000,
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
    onError: (err) => {
      toast.error(describeError(err));
    },
  });

  const startMutation = useMutation({
    mutationFn: () => api.startRankingRegistration(selectedAvatarId ? { avatar_id: selectedAvatarId } : undefined),
    onSuccess: (next) => {
      onStatusUpdated(next);
      if (next.pending_oauth?.authorize_url) {
        window.open(next.pending_oauth.authorize_url, '_blank', 'noopener,noreferrer');
      }
    },
    onError: (err) => {
      toast.error(describeError(err));
    },
  });

  const handleCompleteOutcome = React.useCallback((result: RankingCompleteOutcome) => {
    onStatusUpdated(result.status);
    if (result.outcome === 'completed') {
      isCompletedRef.current = true;
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
      toast.success(mode === 'profile' ? t('ranking.toast.profile_updated') : t('ranking.toast.joined'));
      onClose();
      return;
    }
    if (result.outcome === 'denied') {
      toast.info(t('ranking.toast.oauth_denied'));
    } else if (result.outcome === 'expired') {
      toast.warning(t('ranking.toast.oauth_expired'));
    } else if (result.outcome === 'closed') {
      toast.warning(t('ranking.toast.oauth_closed'));
    } else if (result.outcome === 'disabled' || result.outcome === 'withdrawn' || result.outcome === 'error') {
      toast.error(result.error_message || describeError(result.error_code));
    }
  }, [mode, onClose, onStatusUpdated, queryClient, t, toast]);

  const completeMutation = useMutation({
    mutationFn: () => api.completeRankingRegistration(),
    onSuccess: handleCompleteOutcome,
    onError: (err) => {
      toast.error(describeError(err));
    },
  });

  const cancelMutation = useMutation({
    mutationFn: () => api.cancelRankingPendingRegistration(),
    onSuccess: (next) => {
      onStatusUpdated(next);
    },
    onError: (err) => {
      toast.error(describeError(err));
    },
  });

  const isPendingActive = Boolean(status.pending_oauth && !status.pending_oauth.is_expired);
  const completeRef = React.useRef(completeMutation.mutate);
  const isCompletingRef = React.useRef(completeMutation.isPending);
  completeRef.current = completeMutation.mutate;
  isCompletingRef.current = completeMutation.isPending;

  const isCompletedRef = React.useRef(false);
  React.useEffect(() => {
    if (open) isCompletedRef.current = false;
  }, [open]);

  React.useEffect(() => {
    if (!open || !isPendingActive) return undefined;
    const timer = window.setInterval(() => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return;
      if (isCompletingRef.current || isCompletedRef.current) return;
      completeRef.current();
    }, OAUTH_POLL_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [open, isPendingActive]);

  const title = mode === 'profile'
    ? t('ranking.modal.profile_title')
    : mode === 'rejoin'
      ? t('ranking.modal.rejoin_title')
      : t('ranking.modal.join_title');

  const canChangeServiceUrl = mode === 'join' && !status.has_credential && !status.pending_oauth;
  const serviceChanged = serviceUrlDraft.trim() !== status.service_url;
  const missingServerID = status.cpa_server_id_checked && !status.cpa_server_id;

  const previewAvatarId = selectedAvatarId
    ?? (mode === 'profile' ? status.avatar_id : undefined)
    ?? avatarsQuery.data?.default_avatar_id;
  const previewDisplayName = status.display_name || t('ranking.modal.seat_preview_placeholder');

  const avatarSelectionNote = selectedAvatarId
    ? t('ranking.modal.avatar_selected', { id: selectedAvatarId })
    : mode === 'profile'
      ? t('ranking.modal.avatar_keep_current')
      : t('ranking.modal.avatar_use_default');

  const previewShares = React.useMemo(
    () => computePreviewModelShares((previewQuery.data?.items ?? []).slice(0, 8)),
    [previewQuery.data?.items],
  );

  return (
    <AppModal
      open={open}
      title={title}
      onCancel={onClose}
      size="medium"
      footer={null}
      data-testid="ranking-join-modal"
    >
      <div className={styles['ranking-modal-body']}>
        {missingServerID && (
          <Notice
            tone="warning"
            title={t('ranking.strip.cpa_server_id_missing')}
            data-testid="ranking-modal-server-id-missing"
          />
        )}

        <div className={styles['ranking-scope-box']}>
          <div className={styles['ranking-scope-heading']}>{t('ranking.modal.scope_heading')}</div>
          <p className={styles['ranking-scope-text']}>{t('ranking.modal.scope_summary')}</p>
        </div>

        {canChangeServiceUrl && (
          <div className={styles['ranking-drawer-section']}>
            <div className={styles['ranking-scope-heading']}>{t('ranking.modal.service_heading')}</div>
            <div className={styles['ranking-service-row']}>
              <Input
                value={serviceUrlDraft}
                onChange={(event) => setServiceUrlDraft(event.target.value)}
                placeholder={t('ranking.modal.service_placeholder')}
                className={styles['ranking-service-input']}
                data-testid="ranking-modal-service-url"
              />
              <Button
                size="default"
                icon={<SaveOutlined />}
                disabled={!serviceChanged || !serviceUrlDraft.trim()}
                loading={saveServiceMutation.isPending}
                onClick={() => saveServiceMutation.mutate(serviceUrlDraft)}
              >
                {t('ranking.action.save_service')}
              </Button>
            </div>
          </div>
        )}

        {!isPendingActive ? (
          <>
            <div className={styles['ranking-drawer-section']}>
              <div className={styles['ranking-seat-preview']}>
                <span className={styles['ranking-seat-preview-label']}>
                  {t('ranking.modal.seat_preview_label')}
                </span>
                <div className={styles['ranking-seat-preview-row']}>
                  <RankingAvatar avatarId={previewAvatarId} name={previewDisplayName} size={36} />
                  <span className={styles['ranking-status-name']}>{previewDisplayName}</span>
                  <Tag tone="accent">{t('ranking.table.you_tag')}</Tag>
                </div>
              </div>

              <div className={styles['ranking-avatar-choice-bar']}>
                <span className={styles['ranking-scope-heading']}>{t('ranking.modal.avatar_heading')}</span>
                <MetaLine>
                  <span>{avatarSelectionNote}</span>
                  {selectedAvatarId && (
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => setSelectedAvatarId(null)}
                    >
                      {mode === 'profile' ? t('ranking.modal.avatar_keep_current') : t('ranking.modal.avatar_use_default')}
                    </Button>
                  )}
                </MetaLine>
              </div>

              {avatarsQuery.isError ? (
                <Notice
                  tone="info"
                  title={t('ranking.modal.avatar_load_failed')}
                  action={(
                    <Button size="sm" icon={<ReloadOutlined />} onClick={() => void avatarsQuery.refetch()}>
                      {t('common.retry')}
                    </Button>
                  )}
                />
              ) : (
                <div
                  className={styles['ranking-avatar-grid']}
                  role="radiogroup"
                  aria-label={t('ranking.modal.avatar_heading')}
                  data-testid="ranking-avatar-grid"
                >
                  {(avatarsQuery.data?.avatars ?? []).map((item) => {
                    const isSelected = selectedAvatarId === item.avatar_id;
                    return (
                      <button
                        key={item.avatar_id}
                        type="button"
                        role="radio"
                        aria-checked={isSelected}
                        data-selected={isSelected ? 'true' : undefined}
                        className={styles['ranking-avatar-option']}
                        onClick={() => setSelectedAvatarId(isSelected ? null : item.avatar_id)}
                        data-testid={`ranking-avatar-opt-${item.avatar_id}`}
                      >
                        <RankingAvatar avatarId={item.avatar_id} name={item.avatar_id} size={36} />
                      </button>
                    );
                  })}
                </div>
              )}
            </div>

            <Fold isOpen={isPreviewExpanded} className={styles['ranking-drawer-section']}>
              {previewShares.length > 0 ? (
                <div className={styles['ranking-preview-list']}>
                  {previewShares.map(({ item, barRatio, sharePercent }) => (
                    <div key={item.model} className={styles['ranking-preview-row']}>
                      <div className={styles['ranking-preview-head']}>
                        <span className={styles['ranking-preview-model']}>{item.model}</span>
                        <span className={styles['ranking-preview-volume']}>
                          <span>{formatRankingCount(item.total_tokens, tokenStyle, lang)}</span>
                          <span className={styles['ranking-preview-share']}>{sharePercent}</span>
                        </span>
                      </div>
                      <span className={styles['ranking-preview-track']} aria-hidden="true">
                        <span
                          className={styles['ranking-preview-fill']}
                          style={{ transform: `scaleX(${barRatio})` }}
                        />
                      </span>
                      <MetaLine className={styles['ranking-preview-meta']}>
                        <span>{`${t('ranking.table.requests')} ${formatRankingExactCount(item.request_count)}`}</span>
                        {item.ttft_avg_ms !== null && (
                          <span>{`${t('ranking.table.ttft')} ${formatRankingDuration(item.ttft_avg_ms)}`}</span>
                        )}
                      </MetaLine>
                    </div>
                  ))}
                </div>
              ) : previewQuery.data ? (
                <EmptyState size="compact" title={t('ranking.drawer.preview_empty')} />
              ) : null}
            </Fold>

            <div className={styles['ranking-oauth-actions']}>
              <Button
                variant="primary"
                icon={<GithubOutlined />}
                loading={startMutation.isPending}
                disabled={missingServerID || saveServiceMutation.isPending || serviceChanged}
                onClick={() => startMutation.mutate()}
                data-testid="ranking-start-oauth"
              >
                {t('ranking.modal.start_github')}
              </Button>
              <Button
                variant="ghost"
                onClick={() => setIsPreviewExpanded((prev) => !prev)}
                data-testid="ranking-modal-preview-toggle"
              >
                {t('ranking.modal.preview_toggle')}
              </Button>
            </div>
          </>
        ) : (
          <div className={styles['ranking-oauth-waiting']} data-testid="ranking-oauth-waiting">
            <StatusLabel tone="accent">{t('ranking.modal.waiting_github')}</StatusLabel>
            <p className={styles['ranking-scope-text']}>{t('ranking.modal.oauth_hint')}</p>
            <div className={styles['ranking-oauth-actions']}>
              <Button
                variant="primary"
                icon={<ExternalLinkOutlined />}
                href={status.pending_oauth?.authorize_url}
                target="_blank"
                rel="noopener noreferrer"
                data-testid="ranking-open-authorize"
              >
                {t('ranking.action.open_authorize')}
              </Button>
              <Button
                icon={<ReloadOutlined />}
                loading={completeMutation.isPending}
                onClick={() => completeMutation.mutate()}
                data-testid="ranking-check-oauth"
              >
                {t('ranking.action.check_oauth')}
              </Button>
              <Button
                variant="ghost"
                loading={cancelMutation.isPending}
                onClick={() => cancelMutation.mutate()}
                data-testid="ranking-cancel-oauth"
              >
                {t('ranking.action.cancel_oauth')}
              </Button>
            </div>
          </div>
        )}
      </div>
    </AppModal>
  );
};
