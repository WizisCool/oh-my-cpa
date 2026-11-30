import React from 'react';
import { Link } from 'react-router-dom';
import { useQueryClient } from '@tanstack/react-query';
import { Button } from '@/components/ui/button';
import { api, apiErrorCode, describeError } from '../../api/client';
import { QUERY_KEYS } from '../../api/queryKeys';
import { BrandArtwork } from '../../components/common/BrandArtwork';
import { PreferenceMenus } from '../../components/common/PreferenceMenus';
import type { StatusTone } from '../../components/common/StatusLabel';
import { Tag } from '../../components/common/Tag';
import { LoadFailure } from '../../components/feedback';
import {
  CheckOutlined,
  CloseOutlined,
  ExclamationCircleOutlined,
  GithubOutlined,
  RightOutlined,
} from '../../components/icons';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { useI18n } from '../../i18n';
import type { MessageKey } from '../../i18n/catalog';
import { isDemoMode } from '../../types/demoMode';
import type { RankingCompleteOutcome, RankingStatus } from '../../types/ranking';
import { announceAuthorizationOutcome } from './githubAuthorization';
import { RankingAvatar } from './RankingAvatar';
import styles from './RankingPage.module.css';

/** Polls while the ranking service has not yet recorded GitHub's answer, which it normally has. */
const MAX_PENDING_POLLS = 8;

type Settlement =
  | { kind: 'working' }
  | { kind: 'outcome'; outcome: RankingCompleteOutcome }
  | { kind: 'settled'; status: RankingStatus }
  | { kind: 'failed'; error: unknown };

const sleep = (ms: number) => new Promise((resolve) => window.setTimeout(resolve, ms));

/** Settles the registration, or gives up with null once the page that asked has gone. */
async function settleRegistration(isAlive: () => boolean): Promise<Exclude<Settlement, { kind: 'working' }> | null> {
  let last: RankingCompleteOutcome | null = null;
  for (let poll = 0; poll < MAX_PENDING_POLLS; poll += 1) {
    if (!isAlive()) return null;
    try {
      last = await api.completeRankingRegistration();
    } catch (error) {
      // Another tab already settled it; the status says how it stands now.
      if (apiErrorCode(error) === 'no_pending_registration') {
        if (!isAlive()) return null;
        try {
          return { kind: 'settled', status: await api.getRankingStatus() };
        } catch (statusError) {
          return { kind: 'failed', error: statusError };
        }
      }
      return { kind: 'failed', error };
    }
    if (last.outcome !== 'pending') return { kind: 'outcome', outcome: last };
    if (!isAlive()) return null;
    await sleep(Math.min(5, Math.max(1, last.retry_after_seconds ?? 1.5)) * 1000);
  }
  return last ? { kind: 'outcome', outcome: last } : { kind: 'failed', error: null };
}

function titleOf(settlement: Settlement): MessageKey {
  if (settlement.kind === 'working') return 'ranking.return.working';
  if (settlement.kind === 'failed') return 'ranking.return.failed';
  if (settlement.kind === 'settled') return settlement.status.client_id ? 'ranking.return.joined' : 'ranking.return.none';
  switch (settlement.outcome.outcome) {
    case 'completed': return settlement.outcome.created ? 'ranking.return.joined' : 'ranking.return.updated';
    case 'pending': return 'ranking.modal.waiting_github';
    case 'denied': return 'ranking.toast.oauth_denied';
    case 'expired': return 'ranking.toast.oauth_expired';
    case 'closed': return 'ranking.toast.oauth_closed';
    default: return 'ranking.return.failed';
  }
}

function toneOf(settlement: Settlement): StatusTone {
  if (settlement.kind === 'working') return 'accent';
  if (settlement.kind === 'failed') return 'danger';
  if (settlement.kind === 'settled') return settlement.status.client_id ? 'success' : 'neutral';
  switch (settlement.outcome.outcome) {
    case 'completed': return 'success';
    case 'pending': return 'accent';
    case 'denied': return 'neutral';
    case 'expired':
    case 'closed': return 'warn';
    default: return 'danger';
  }
}

/**
 * Where the ranking service sends the authorization window once GitHub has answered.
 *
 * It stands outside the console's shell, in the sign-in page's frame, because it is a pass-through:
 * it finishes the registration under the operator's session, hands the outcome to the tab that
 * started it, and closes. Only when no tab took the outcome (the starting tab is gone, or the
 * browser keeps the window open) does the reader see it here, with the way back to the board.
 */
export function RankingGitHubReturnPage() {
  const { t } = useI18n();
  const queryClient = useQueryClient();
  const isDemo = isDemoMode();
  const [settlement, setSettlement] = React.useState<Settlement>({ kind: 'working' });
  const startedRef = React.useRef(false);
  // Cleared on unmount and set again by StrictMode's second setup, so the single run that
  // startedRef allows survives the rehearsal but stops polling once the page is really gone.
  const aliveRef = React.useRef(true);

  React.useEffect(() => {
    aliveRef.current = true;
    return () => {
      aliveRef.current = false;
    };
  }, []);

  const run = React.useCallback(async () => {
    const isAlive = () => aliveRef.current;
    setSettlement({ kind: 'working' });
    const next = await settleRegistration(isAlive);
    if (!next || !isAlive()) return;
    const status = next.kind === 'outcome' ? next.outcome.status : next.kind === 'settled' ? next.status : null;
    if (status) queryClient.setQueryData(QUERY_KEYS.rankingStatus, status);
    if (next.kind === 'outcome' && next.outcome.outcome === 'completed') {
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.rankingLeaderboardPrefix });
    }
    if (next.kind === 'outcome' && next.outcome.outcome !== 'pending') {
      const isTaken = await announceAuthorizationOutcome(next.outcome);
      if (!isAlive()) return;
      if (isTaken) window.close();
    } else if (next.kind === 'settled') {
      // The tab that settled it has already said how; a window it opened has nothing left to show.
      window.close();
    }
    setSettlement(next);
  }, [queryClient]);

  React.useEffect(() => {
    if (isDemo || startedRef.current) return;
    startedRef.current = true;
    void run();
  }, [isDemo, run]);

  const title = t(isDemo ? 'ranking.return.none' : titleOf(settlement));
  useDocumentTitle(title);

  const seat = settlement.kind === 'outcome' && settlement.outcome.outcome === 'completed'
    ? settlement.outcome.status
    : settlement.kind === 'settled' && settlement.status.client_id
      ? settlement.status
      : null;
  const failureMessage = settlement.kind === 'outcome'
    && ['disabled', 'withdrawn', 'error'].includes(settlement.outcome.outcome)
    ? settlement.outcome.error_message || describeError(settlement.outcome.error_code)
    : null;

  const tone = isDemo ? 'neutral' : toneOf(settlement);
  const isWorking = !isDemo && settlement.kind === 'working';
  // The service still had no answer from GitHub when polling stopped: the reader may ask again.
  const isStalled = !isDemo && settlement.kind === 'outcome' && settlement.outcome.outcome === 'pending';
  const markIcon = isWorking || isStalled
    ? <GithubOutlined />
    : tone === 'success'
      ? <CheckOutlined />
      : tone === 'neutral'
        ? <CloseOutlined />
        : <ExclamationCircleOutlined />;

  return (
    <div className="auth-shell" data-testid="ranking-github-return">
      <header className="auth-header">
        <BrandArtwork shape="wordmark" height={22} className="app-brand-logo" />
        <div className="auth-header-menus"><PreferenceMenus /></div>
      </header>
      <main className="auth-main">
        <section
          className={`auth-card ${styles['return-card']}`}
          aria-labelledby="ranking-return-title"
          aria-busy={isWorking || undefined}
          data-tone={tone}
        >
          {/* One mark answers the moment: GitHub while the answer is on its way, then the seat it
              bound, or the outcome's own glyph. Each arrives in place of the last. */}
          <div className={styles['return-mark']} aria-hidden="true">
            {seat ? (
              <span key="seat" className={styles['return-seat']}>
                <RankingAvatar avatarUrl={seat.avatar_url} avatarId={seat.avatar_id} name={seat.display_name ?? ''} size={56} />
                <span className={styles['return-badge']}><CheckOutlined /></span>
              </span>
            ) : (
              <span key={isWorking ? 'working' : tone} className={styles['return-glyph']} data-working={isWorking || undefined}>
                {markIcon}
              </span>
            )}
          </div>

          <h1 id="ranking-return-title" className={`auth-title ${styles['return-title']}`}>
            {title}
          </h1>

          <div className={styles['return-detail']} aria-live="polite">
            {isDemo && t('ranking.strip.demo_readonly')}
            {seat && (
              <span className={styles['return-seat-line']}>
                <span className={styles['join-seat-name']}>{seat.display_name}</span>
                <Tag tone="accent" size="small">{t('ranking.table.you_tag')}</Tag>
              </span>
            )}
            {failureMessage}
            {isStalled && (
              <Button className={styles['return-retry']} onClick={() => void run()} data-testid="ranking-github-return-retry">
                {t('common.retry')}
              </Button>
            )}
            {settlement.kind === 'failed' && (
              <LoadFailure title={t('ranking.return.failed')} error={settlement.error} onRetry={() => void run()} />
            )}
          </div>

          {/* The way back keeps its place while the answer is on its way, so the page never shifts. */}
          <div className={styles['return-action']} data-hidden={isWorking || undefined}>
            <Button
              variant="primary"
              className={styles['return-back']}
              icon={<RightOutlined />}
              iconPlacement="end"
              tabIndex={isWorking ? -1 : undefined}
              render={<Link to="/ranking" />}
              data-testid="ranking-github-return-back"
            >
              {t('ranking.return.back')}
            </Button>
          </div>
        </section>
      </main>
    </div>
  );
}
