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
  closeAuthorizationWindow,
  navigateAuthorizationWindow,
  openAuthorizationWindow,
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

/** Polling interval while waiting for GitHub authorization. */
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
  const [isWindowClosed, setIsWindowClosed] = React.useState(false);
  const attemptEpochRef = React.useRef(0);
  const isAttemptSettledRef = React.useRef(false);
  const isCompletingRef = React.useRef(false);
  const nextPollDelayRef = React.useRef(OAUTH_POLL_INTERVAL_MS);
  const reschedulePollRef = React.useRef<(() => void) | null>(null);

  const closePopup = React.useCallback(() => {
    const current = authWindowRef.current;
    authWindowRef.current = null;
    setAuthWindow(null);
    closeAuthorizationWindow(current);
  }, []);

  React.useEffect(() => {
    attemptEpochRef.current += 1;
    isCompletingRef.current = false;
    if (open) {
      isAttemptSettledRef.current = false;
      setIsPreviewExpanded(false);
      setIsWindowClosed(false);
      setIsAgreed(false);
      nextPollDelayRef.current = OAUTH_POLL_INTERVAL_MS;
    }
  }, [open]);

  /** Opens the authorization window on the reader's click and, once the address is known, sends it to GitHub. */
  const openAuthorization = React.useCallback((authorizeURL?: string) => {
    const opened = openAuthorizationWindow();
    if (opened && authorizeURL) navigateAuthorizationWindow(opened, authorizeURL);
    if (!opened && authorizeURL) window.open(authorizeURL, '_blank', 'noopener,noreferrer');
    authWindowRef.current = opened;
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
      attemptEpochRef.current += 1;
      isAttemptSettledRef.current = false;
      isCompletingRef.current = false;
      nextPollDelayRef.current = OAUTH_POLL_INTERVAL_MS;
      onStatusUpdated(next);
      const authorizeURL = next.pending_oauth?.authorize_url;
      if (opened && !opened.closed && authorizeURL) navigateAuthorizationWindow(opened, authorizeURL);
      else if (opened) {
        closeAuthorizationWindow(opened);
        if (authWindowRef.current === opened) {
          authWindowRef.current = null;
          setAuthWindow(null);
        }
      }
    },
    onError: (err, opened) => {
      closeAuthorizationWindow(opened);
      authWindowRef.current = null;
      setAuthWindow(null);
      toast.error(describeError(err));
    },
  });

  const handleCompleteOutcome = React.useCallback((result: RankingCompleteOutcome) => {
    if (isAttemptSettledRef.current) return;
    const isTerminal = result.outcome !== 'pending' && !result.status.pending_oauth;
    if (isTerminal) {
      attemptEpochRef.current += 1;
      isAttemptSettledRef.current = true;
      isCompletingRef.current = false;
      closePopup();
    }
    onStatusUpdated(result.status);
    if (result.outcome === 'pending') {
      nextPollDelayRef.current = Math.max(
        OAUTH_POLL_INTERVAL_MS,
        Math.min(15, result.retry_after_seconds ?? 0) * 1000,
      );
      return;
    }
    if (result.outcome === 'completed') {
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
    } else if (result.outcome === 'seat_limit') {
      toast.warning(t('ranking.toast.oauth_seat_limit'));
    } else if (result.outcome === 'disabled' || result.outcome === 'withdrawn' || result.outcome === 'error') {
      if (result.retry_after_seconds) {
        nextPollDelayRef.current = Math.max(
          OAUTH_POLL_INTERVAL_MS,
          Math.min(30, result.retry_after_seconds) * 1000,
        );
      }
      toast.error(result.error_message || describeError(result.error_code));
    }
  }, [closePopup, isSync, onClose, onStatusUpdated, queryClient, t, toast]);

  const completeMutation = useMutation({
    mutationFn: (_epoch: number) => api.completeRankingRegistration(),
    onMutate: () => {
      isCompletingRef.current = true;
    },
    onSuccess: (result, epoch) => {
      if (epoch !== attemptEpochRef.current) return;
      handleCompleteOutcome(result);
    },
    onError: (err, epoch) => {
      if (epoch !== attemptEpochRef.current) return;
      // Another tab settled or cancelled the registration; reconcile status and stop polling.
      if (apiErrorCode(err) === 'no_pending_registration') {
        attemptEpochRef.current += 1;
        isAttemptSettledRef.current = true;
        isCompletingRef.current = false;
        closePopup();
        const refreshEpoch = attemptEpochRef.current;
        void api.getRankingStatus().then((next) => {
          if (refreshEpoch !== attemptEpochRef.current) return;
          onStatusUpdated(next);
          if (!isSync && next.client_id && (next.participation_state === 'active' || next.participation_state === 'paused')) {
            void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
            onClose();
          }
        }, () => undefined);
        return;
      }
      toast.error(describeError(err));
    },
    onSettled: (_data, _err, epoch) => {
      if (epoch !== attemptEpochRef.current) return;
      isCompletingRef.current = false;
      if (!isAttemptSettledRef.current) {
        reschedulePollRef.current?.();
      }
    },
  });

  const cancelMutation = useMutation({
    mutationFn: () => api.cancelRankingPendingRegistration(),
    onSuccess: (next) => {
      attemptEpochRef.current += 1;
      isAttemptSettledRef.current = true;
      isCompletingRef.current = false;
      closePopup();
      onStatusUpdated(next);
    },
    onError: (err) => {
      toast.error(describeError(err));
    },
  });

  const isPendingActive = Boolean(status.pending_oauth && !status.pending_oauth.is_expired);
  const completeRef = React.useRef(completeMutation.mutate);
  completeRef.current = completeMutation.mutate;

  const checkNow = React.useCallback((): boolean => {
    if (isCompletingRef.current || isAttemptSettledRef.current) return false;
    isCompletingRef.current = true;
    completeRef.current(attemptEpochRef.current);
    return true;
  }, []);

  // A window closed before the outcome arrived is asked about once: the reader may have answered
  // GitHub and closed it by hand, or given up.
  React.useEffect(() => {
    if (!open || !isPendingActive || !authWindow) return undefined;
    const timer = window.setInterval(() => {
      if (!authWindow.closed) return;
      authWindowRef.current = null;
      setAuthWindow(null);
      setIsWindowClosed(true);
      checkNow();
    }, WINDOW_WATCH_INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [open, isPendingActive, authWindow, checkNow]);

  // Returning to this tab or focusing the console window checks immediately for a settled answer.
  React.useEffect(() => {
    if (!open || !isPendingActive) return undefined;
    const onVisible = () => {
      if (document.visibilityState === 'visible') checkNow();
    };
    const onFocus = () => checkNow();
    document.addEventListener('visibilitychange', onVisible);
    window.addEventListener('focus', onFocus);
    return () => {
      document.removeEventListener('visibilitychange', onVisible);
      window.removeEventListener('focus', onFocus);
    };
  }, [open, isPendingActive, checkNow]);

  // Poll register/complete while waiting on GitHub and close the popup automatically once settled.
  // Each next timeout is scheduled in onSettled so server retry_after_seconds delays take effect immediately.
  React.useEffect(() => {
    if (!open || !isPendingActive) return undefined;
    let cancelled = false;
    let timer: number | undefined;
    const clearTimer = () => {
      if (timer !== undefined) {
        window.clearTimeout(timer);
        timer = undefined;
      }
    };
    const schedule = () => {
      if (cancelled) return;
      clearTimer();
      timer = window.setTimeout(() => {
        timer = undefined;
        if (cancelled) return;
        checkNow();
      }, nextPollDelayRef.current);
    };
    reschedulePollRef.current = schedule;
    schedule();
    return () => {
      cancelled = true;
      clearTimer();
      if (reschedulePollRef.current === schedule) reschedulePollRef.current = null;
    };
  }, [open, isPendingActive, checkNow]);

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
        onClick={checkNow}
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
              {t(isWindowClosed ? 'ranking.modal.window_closed' : 'ranking.modal.waiting_github')}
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
