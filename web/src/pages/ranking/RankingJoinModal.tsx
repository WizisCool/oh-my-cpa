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
  mode: 'join' | 'rejoin' | 'sync';
  status: RankingStatus;
  onClose: () => void;
  onStatusUpdated: (next: RankingStatus) => void;
}

/** Used when the ranking service will not redirect back to OMC, or no popup handle is held. */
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

  const [isPreviewExpanded, setIsPreviewExpanded] = React.useState(false);
  // Joining or rejoining asks for the terms first; a seat syncing from GitHub has already agreed.
  const isSync = mode === 'sync';
  const [isAgreed, setIsAgreed] = React.useState(false);
  // The authorization window this tab opened, while it is open; and whether the reader closed it
  // before GitHub answered.
  const [authWindow, setAuthWindow] = React.useState<Window | null>(null);
  const authWindowRef = React.useRef<Window | null>(null);
  authWindowRef.current = authWindow;
  const [isWindowClosed, setIsWindowClosed] = React.useState(false);

  React.useEffect(() => {
    if (open) {
      setIsPreviewExpanded(false);
      setIsWindowClosed(false);
      setIsAgreed(false);
    }
  }, [open]);

  /** Opens the authorization window on the reader's click and, once the address is known, sends it to GitHub. */
  const openAuthorization = React.useCallback((authorizeURL?: string) => {
    const opened = openAuthorizationWindow();
    if (opened && authorizeURL) navigateAuthorizationWindow(opened, authorizeURL);
    if (!opened && authorizeURL) window.open(authorizeURL, '_blank', 'noopener,noreferrer');
    setAuthWindow(opened);
    setIsWindowClosed(false);
    return opened;
  }, []);

  const previewQuery = useQuery({
    queryKey: QUERY_KEYS.rankingPreview('today'),
    queryFn: () => api.getRankingPreview('today'),
    enabled: open && isPreviewExpanded,
    staleTime: 30_000,
  });

  const startMutation = useMutation({
    mutationFn: (_opened: Window | null) => api.startRankingRegistration(),
    onSuccess: (next, opened) => {
      nextAutoCheckAtRef.current = 0;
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
    const retryAfterSeconds = result.retry_after_seconds ?? 0;
    if (retryAfterSeconds > 0 && (result.outcome === 'pending' || result.outcome === 'error')) {
      nextAutoCheckAtRef.current = Date.now() + retryAfterSeconds * 1000;
    } else {
      nextAutoCheckAtRef.current = 0;
    }
    onStatusUpdated(result.status);
    if (result.outcome !== 'pending') {
      if (result.outcome !== 'error') {
        try {
          if (authWindowRef.current && !authWindowRef.current.closed) authWindowRef.current.close();
        } catch {
          // Best-effort: browsers may block closing a cross-origin popup.
        }
        setAuthWindow(null);
      } else if (!result.status.pending_oauth) {
        setAuthWindow(null);
      }
    }
    if (result.outcome === 'completed') {
      isCompletedRef.current = true;
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
      toast.success(isSync ? t('ranking.toast.profile_synced') : t('ranking.toast.joined'));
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
  }, [isSync, onClose, onStatusUpdated, queryClient, t, toast]);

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
  const expectsReturnRedirect = Boolean(status.pending_oauth?.has_return_redirect);
  const shouldWaitForReturnPage = Boolean(authWindow && expectsReturnRedirect);
  const completeRef = React.useRef(completeMutation.mutate);
  const isCompletingRef = React.useRef(completeMutation.isPending);
  completeRef.current = completeMutation.mutate;
  isCompletingRef.current = completeMutation.isPending;

  const isCompletedRef = React.useRef(false);
  const nextAutoCheckAtRef = React.useRef(0);
  React.useEffect(() => {
    if (open) {
      isCompletedRef.current = false;
      nextAutoCheckAtRef.current = 0;
    }
  }, [open]);

  const checkNow = React.useCallback(() => {
    if (isCompletingRef.current || isCompletedRef.current) return;
    if (Date.now() < nextAutoCheckAtRef.current) return;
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
    // When upstream renders a static completion page inside a floating popup, the main tab stays
    // visible behind it; focusing the main window signals the user has returned from GitHub.
    if (!expectsReturnRedirect) window.addEventListener('focus', checkNow);
    return () => {
      document.removeEventListener('visibilitychange', onVisible);
      if (!expectsReturnRedirect) window.removeEventListener('focus', checkNow);
    };
  }, [open, isPendingActive, expectsReturnRedirect, checkNow]);

  React.useEffect(() => {
    if (!open || !isPendingActive || shouldWaitForReturnPage) return undefined;
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'hidden') return;
      checkNow();
    }, OAUTH_POLL_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [open, isPendingActive, shouldWaitForReturnPage, checkNow]);

  const title = isSync
    ? t('ranking.modal.sync_title')
    : mode === 'rejoin'
      ? t('ranking.modal.rejoin_title')
      : t('ranking.modal.join_title');

  const missingServerID = status.cpa_server_id_checked && !status.cpa_server_id;

  const seatName = status.display_name || t('ranking.modal.seat_preview_placeholder');

  const previewShares = React.useMemo(
    () => computePreviewModelShares(previewQuery.data?.items ?? []).slice(0, 8),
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
  ) : (
    <Button
      variant="primary"
      icon={<GithubOutlined />}
      loading={startMutation.isPending}
      disabled={missingServerID || (!isSync && !isAgreed)}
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
      footerStart={isPendingActive || isSync ? undefined : (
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
        ) : isSync ? (
          <>
            <div className={styles['join-seat']}>
              <RankingAvatar avatarUrl={status.avatar_url} avatarId={status.avatar_id} name={seatName} size={32} />
              <span className={styles['join-seat-name']}>{seatName}</span>
              <Tag tone="accent" size="small">{t('ranking.table.you_tag')}</Tag>
            </div>
            <p className={styles['join-note']}>{t('ranking.modal.sync_note')}</p>
          </>
        ) : (
          <RankingTerms
            serviceURL={status.service_url}
            isDefaultService={status.is_default_service}
            isAgreed={isAgreed}
            onAgreedChange={setIsAgreed}
            isPreviewExpanded={isPreviewExpanded}
            previewShares={previewShares}
            isPreviewLoaded={Boolean(previewQuery.data)}
          />
        )}
      </div>
    </AppModal>
  );
};
