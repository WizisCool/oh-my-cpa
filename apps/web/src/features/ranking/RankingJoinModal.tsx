import React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/shared/components/ui/button';
import { api, apiErrorCode, describeError } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { AppModal } from '../../shared/components/common/AppModal';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { Tag } from '../../shared/components/common/Tag';
import { Notice, useToast } from '../../shared/components/feedback';
import {
  ExternalLinkOutlined,
  GithubOutlined,
  ReloadOutlined,
} from '../../shared/components/icons';
import { useI18n } from '../../shared/i18n';
import {
  computePreviewModelShares,
  rankingUTCDayStaleTime,
  type RankingCompleteOutcome,
  type RankingStatus,
} from '../../shared/types/ranking';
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
/** Maximum delay accepted by browser setTimeout (2^31 - 1 ms) without wrapping to 0. */
const MAX_TIMEOUT_MS = 2_147_483_647;
const WINDOW_WATCH_INTERVAL_MS = 500;
const JOIN_PREVIEW_STALE_TIME = rankingUTCDayStaleTime(30_000);

function pollDelayFromRetryAfter(retryAfterSeconds?: number): number {
  const seconds = typeof retryAfterSeconds === 'number' && Number.isFinite(retryAfterSeconds) && retryAfterSeconds > 0
    ? retryAfterSeconds
    : 0;
  return Math.max(OAUTH_POLL_INTERVAL_MS, Math.min(MAX_TIMEOUT_MS, seconds * 1000));
}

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
    staleTime: JOIN_PREVIEW_STALE_TIME,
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
      nextPollDelayRef.current = pollDelayFromRetryAfter(result.retry_after_seconds);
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
        nextPollDelayRef.current = pollDelayFromRetryAfter(result.retry_after_seconds);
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
      // Another tab settled or cancelled the registration; reconcile status before marking settled.
      if (apiErrorCode(err) === 'no_pending_registration') {
        closePopup();
        attemptEpochRef.current += 1;
        const refreshEpoch = attemptEpochRef.current;
        isCompletingRef.current = true;
        void api.getRankingStatus().then((next) => {
          if (refreshEpoch !== attemptEpochRef.current) return;
          isCompletingRef.current = false;
          const isStillPending = Boolean(next.pending_oauth && !next.pending_oauth.is_expired);
          if (!isStillPending) {
            isAttemptSettledRef.current = true;
          }
          onStatusUpdated(next);
          if (!isSync && next.client_id && (next.participation_state === 'active' || next.participation_state === 'paused')) {
            void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
            onClose();
            return;
          }
          if (isStillPending) {
            reschedulePollRef.current?.();
          }
        }, (statusErr) => {
          if (refreshEpoch !== attemptEpochRef.current) return;
          isCompletingRef.current = false;
          toast.error(describeError(statusErr));
          reschedulePollRef.current?.();
        });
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

  // Poll register/complete while waiting on GitHub, check immediately on tab return/focus, and
  // pause automatic background polling when hidden unless our authorization popup is still open
  // (closing a script-free cross-origin popup requires polling while the popup is in front).
  // Each next timeout is scheduled in onSettled so server retry_after_seconds delays apply immediately.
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
    const isHiddenWithoutPopup = () => (
      document.visibilityState === 'hidden'
      && !(authWindowRef.current && !authWindowRef.current.closed)
    );
    const schedule = () => {
      if (cancelled) return;
      clearTimer();
      if (isHiddenWithoutPopup()) return;
      timer = window.setTimeout(() => {
        timer = undefined;
        if (cancelled || isHiddenWithoutPopup()) return;
        checkNow();
      }, nextPollDelayRef.current);
    };
    const onVisibilityChange = () => {
      if (document.visibilityState === 'hidden') {
        if (isHiddenWithoutPopup()) clearTimer();
        return;
      }
      if (!checkNow() && !isCompletingRef.current && !isAttemptSettledRef.current) {
        schedule();
      }
    };
    const onFocus = () => checkNow();
    reschedulePollRef.current = schedule;
    schedule();
    document.addEventListener('visibilitychange', onVisibilityChange);
    window.addEventListener('focus', onFocus);
    return () => {
      cancelled = true;
      clearTimer();
      document.removeEventListener('visibilitychange', onVisibilityChange);
      window.removeEventListener('focus', onFocus);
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
