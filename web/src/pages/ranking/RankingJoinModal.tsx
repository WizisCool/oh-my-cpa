import React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/components/ui/button';
import { api, apiErrorCode, describeError } from '../../api/client';
import { QUERY_KEYS } from '../../api/queryKeys';
import { AppModal } from '../../components/common/AppModal';
import { StatusLabel } from '../../components/common/StatusLabel';
import { Tag } from '../../components/common/Tag';
import { Notice, useToast } from '../../components/feedback';
import {
  ExternalLinkOutlined,
  GithubOutlined,
  ReloadOutlined,
} from '../../components/icons';
import { useI18n } from '../../i18n';
import {
  computePreviewModelShares,
  type RankingCompleteOutcome,
  type RankingStatus,
} from '../../types/ranking';
import {
  navigateAuthorizationWindow,
  openAuthorizationWindow,
  subscribeAuthorizationOutcome,
} from './githubAuthorization';
import { RankingAvatar } from './RankingAvatar';
import { RankingTerms } from './RankingTerms';
import styles from './RankingPage.module.css';

export interface RankingJoinModalProps {
  open: boolean;
  mode: 'join' | 'rejoin' | 'profile';
  status: RankingStatus;
  onClose: () => void;
  onStatusUpdated: (next: RankingStatus) => void;
}

/** Only without a window of its own (refused by the browser, or resumed after a reload) does the tab ask on a timer. */
const OAUTH_POLL_INTERVAL_MS = 2500;
const WINDOW_WATCH_INTERVAL_MS = 500;

export const RankingJoinModal: React.FC<RankingJoinModalProps> = ({
  open,
  mode,
  status,
  onClose,
  onStatusUpdated,
}) => {
  const { t } = useI18n();
  const toast = useToast();
  const queryClient = useQueryClient();

  const [selectedAvatarId, setSelectedAvatarId] = React.useState<string | null>(null);
  const [isPreviewExpanded, setIsPreviewExpanded] = React.useState(false);
  // Joining or rejoining starts with the terms; a seat changing its profile has already agreed.
  const [step, setStep] = React.useState<'terms' | 'profile'>(mode === 'profile' ? 'profile' : 'terms');
  const [isAgreed, setIsAgreed] = React.useState(false);
  // The authorization window this tab opened, while it is open; and whether the reader closed it
  // before GitHub answered.
  const [authWindow, setAuthWindow] = React.useState<Window | null>(null);
  const [isWindowClosed, setIsWindowClosed] = React.useState(false);

  React.useEffect(() => {
    if (open) {
      setSelectedAvatarId(null);
      setIsPreviewExpanded(false);
      setIsWindowClosed(false);
      setStep(mode === 'profile' ? 'profile' : 'terms');
      setIsAgreed(false);
    }
  }, [open, mode]);

  /** Opens the authorization window on the reader's click and, once the address is known, sends it to GitHub. */
  const openAuthorization = React.useCallback((authorizeURL?: string) => {
    const opened = openAuthorizationWindow();
    if (opened && authorizeURL) navigateAuthorizationWindow(opened, authorizeURL);
    if (!opened && authorizeURL) window.open(authorizeURL, '_blank', 'noopener,noreferrer');
    setAuthWindow(opened);
    setIsWindowClosed(false);
    return opened;
  }, []);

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

  const startMutation = useMutation({
    mutationFn: (_opened: Window | null) => api.startRankingRegistration(selectedAvatarId ? { avatar_id: selectedAvatarId } : undefined),
    onSuccess: (next, opened) => {
      onStatusUpdated(next);
      const authorizeURL = next.pending_oauth?.authorize_url;
      if (opened && !opened.closed && authorizeURL) navigateAuthorizationWindow(opened, authorizeURL);
      else if (opened) opened.close();
    },
    onError: (err, opened) => {
      opened?.close();
      setAuthWindow(null);
      toast.error(describeError(err));
    },
  });

  const handleCompleteOutcome = React.useCallback((result: RankingCompleteOutcome) => {
    if (isCompletedRef.current) return;
    onStatusUpdated(result.status);
    if (result.outcome !== 'pending') setAuthWindow(null);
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
      // The return page settled it first and is telling this tab how; only the status is behind.
      if (apiErrorCode(err) === 'no_pending_registration') {
        void api.getRankingStatus().then(onStatusUpdated, () => undefined);
        return;
      }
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

  const checkNow = React.useCallback(() => {
    if (isCompletingRef.current || isCompletedRef.current) return;
    completeRef.current();
  }, []);

  // The return page hands this tab the outcome as soon as GitHub has answered.
  React.useEffect(() => {
    if (!open || !isPendingActive) return undefined;
    return subscribeAuthorizationOutcome(handleCompleteOutcome);
  }, [open, isPendingActive, handleCompleteOutcome]);

  // A window closed before the outcome arrived is asked about once: the reader may have answered
  // GitHub and closed it by hand, or given up.
  React.useEffect(() => {
    if (!open || !isPendingActive || !authWindow) return undefined;
    const timer = window.setInterval(() => {
      if (!authWindow.closed) return;
      setAuthWindow(null);
      setIsWindowClosed(true);
      checkNow();
    }, WINDOW_WATCH_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [open, isPendingActive, authWindow, checkNow]);

  // Coming back to this tab is the other moment an answer may have arrived unseen.
  React.useEffect(() => {
    if (!open || !isPendingActive) return undefined;
    const onVisible = () => {
      if (document.visibilityState === 'visible') checkNow();
    };
    document.addEventListener('visibilitychange', onVisible);
    return () => document.removeEventListener('visibilitychange', onVisible);
  }, [open, isPendingActive, checkNow]);

  React.useEffect(() => {
    if (!open || !isPendingActive || authWindow) return undefined;
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'hidden') return;
      checkNow();
    }, OAUTH_POLL_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [open, isPendingActive, authWindow, checkNow]);

  const title = mode === 'profile'
    ? t('ranking.modal.profile_title')
    : mode === 'rejoin'
      ? t('ranking.modal.rejoin_title')
      : t('ranking.modal.join_title');

  const missingServerID = status.cpa_server_id_checked && !status.cpa_server_id;

  const previewAvatarId = selectedAvatarId
    ?? (mode === 'profile' ? status.avatar_id : undefined)
    ?? avatarsQuery.data?.default_avatar_id;
  const previewDisplayName = status.display_name || t('ranking.modal.seat_preview_placeholder');

  const previewShares = React.useMemo(
    () => computePreviewModelShares((previewQuery.data?.items ?? []).slice(0, 8)),
    [previewQuery.data?.items],
  );

  const footer = isPendingActive ? (
    <>
      <Button
        variant="ghost"
        loading={cancelMutation.isPending}
        onClick={() => cancelMutation.mutate()}
        data-testid="ranking-cancel-oauth"
      >
        {t('ranking.action.cancel_oauth')}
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
        variant="primary"
        icon={<ExternalLinkOutlined />}
        onClick={() => openAuthorization(status.pending_oauth?.authorize_url)}
        data-testid="ranking-open-authorize"
      >
        {t('ranking.action.open_authorize')}
      </Button>
    </>
  ) : step === 'terms' ? (
    <Button
      variant="primary"
      disabled={!isAgreed}
      onClick={() => setStep('profile')}
      data-testid="ranking-terms-continue"
    >
      {t('ranking.terms.continue')}
    </Button>
  ) : (
    <Button
      variant="primary"
      icon={<GithubOutlined />}
      loading={startMutation.isPending}
      disabled={missingServerID}
      onClick={() => {
        // Opened on the click itself, so the browser does not take it for an unrequested popup.
        const opened = openAuthorization();
        startMutation.mutate(opened);
      }}
      data-testid="ranking-start-oauth"
    >
      {t('ranking.modal.start_github')}
    </Button>
  );

  return (
    <AppModal
      open={open}
      title={title}
      onCancel={onClose}
      size="medium"
      footer={footer}
      onBack={!isPendingActive && step === 'profile' && mode !== 'profile' ? () => setStep('terms') : undefined}
      footerStart={isPendingActive || step !== 'terms' ? undefined : (
        <Button
          variant="link"
          onClick={() => setIsPreviewExpanded((prev) => !prev)}
          aria-expanded={isPreviewExpanded}
          data-testid="ranking-modal-preview-toggle"
        >
          {t('ranking.modal.preview_toggle')}
        </Button>
      )}
      data-testid="ranking-join-modal"
    >
      <div className={styles['join']}>
        {missingServerID && (
          <Notice
            tone="warning"
            title={t('ranking.strip.cpa_server_id_missing')}
            data-testid="ranking-modal-server-id-missing"
          />
        )}

        {isPendingActive ? (
          <div className={styles['join-waiting']} data-testid="ranking-oauth-waiting">
            <span className={styles['join-waiting-pulse']} aria-hidden="true">
              <GithubOutlined />
            </span>
            <StatusLabel tone={isWindowClosed ? 'neutral' : 'accent'}>
              {t(isWindowClosed ? 'ranking.return.window_closed' : 'ranking.modal.waiting_github')}
            </StatusLabel>
            <p className={styles['join-note']}>{t('ranking.modal.oauth_hint')}</p>
          </div>
        ) : step === 'terms' ? (
          <RankingTerms
            serviceURL={status.service_url}
            isDefaultService={status.is_default_service}
            isAgreed={isAgreed}
            onAgreedChange={setIsAgreed}
            isPreviewExpanded={isPreviewExpanded}
            previewShares={previewShares}
            isPreviewLoaded={Boolean(previewQuery.data)}
          />
        ) : (
          <>
            <div className={styles['join-seat']} aria-live="polite">
              <RankingAvatar avatarId={previewAvatarId} name={previewDisplayName} size={32} />
              <span className={styles['join-seat-name']}>{previewDisplayName}</span>
              <Tag tone="accent" size="small">{t('ranking.table.you_tag')}</Tag>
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
                className={styles['avatar-grid']}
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
                      aria-label={`#${item.avatar_id}`}
                      data-selected={isSelected ? 'true' : undefined}
                      className={styles['avatar-option']}
                      onClick={() => setSelectedAvatarId(isSelected ? null : item.avatar_id)}
                      data-testid={`ranking-avatar-opt-${item.avatar_id}`}
                    >
                      <RankingAvatar avatarId={item.avatar_id} name={item.avatar_id} size={36} />
                    </button>
                  );
                })}
              </div>
            )}

          </>
        )}
      </div>
    </AppModal>
  );
};
