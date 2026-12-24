import React from 'react';
import { flushSync } from 'react-dom';
import { Button } from '@/shared/components/ui/button';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { PasswordInput } from '@/shared/components/ui/input';
import { ArrowRightOutlined, LockOutlined, ReloadOutlined } from '../icons';
import { api, ApiError, setUnauthorizedHandler } from '../../api/client';
import { hasAuthenticatedBootstrap } from '../../api/bootstrap';
import { armAuthenticatedQueryPersistence, clearPersistedQueryCache, hydrateShellQueryCache } from '../../api/queryPersistence';
import { useQueryClient } from '@tanstack/react-query';
import { useI18n, useT } from '../../i18n';
import { BrandArtwork } from './BrandArtwork';
import { PreferenceMenus } from './PreferenceMenus';
import { ShellLoading } from './ShellLoading';
import { isDemoMode } from '../../types/demoMode';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { useToast } from '../feedback';
import { Notice } from '../feedback';
import { useProgressTask } from '../../hooks/useProgressTask';
import { progressTasks } from '../../utils/progressTasks';
import { ProgressBar } from './ProgressBar';
import { LoadingRegion, Placeholder } from './Placeholder';
import { useIsNarrowViewport } from '../../hooks/useIsNarrowViewport';
import { isMotionReduced } from '../../utils/motionPreference';
import type { OrbCue, SignInStageState } from './SignInStage';
import { ScrambleText } from './ScrambleText';
import { OptionalSurfaceBoundary } from './DeferredMount';
import { clearMirroredCPAMCCredential } from '../../../features/plugins/components/pluginHostCredential';
import { readKeepSignedIn, writeKeepSignedIn } from './keepSignedIn';
import { createNamedLoader, lazyRoute } from '../../utils/routeLoader';
import { currentConsolePathname, prefetchLandingRouteData, preloadBootChunks, warmRouteIntent } from '../../../routePreload';
import { parseTimeZone, primeTimeZone } from '../../utils/time';
import {
  clearReloadRecoveryState,
  isTransientSessionError,
  readAuthShellHint,
  writeAuthShellHint,
} from '../../utils/reloadRecovery';
import styles from './AuthGate.module.css';

const SESSION_RETRY_DELAYS_MS = [400, 1200] as const;
// Speculative boot/stage preloads eliminate HTTP waterfalls in real browsers; under Vitest they
// trigger unrendered full-app module transforms that contend with shared-worker suites.
const shouldPreloadChunks = import.meta.env.MODE !== 'test';

const loadSignInStage = createNamedLoader(() => import('./SignInStage'), 'SignInStage');
const LazySignInStage = lazyRoute<{ state: SignInStageState; failures: number; isKeyVisible: boolean; cue?: OrbCue }>(loadSignInStage);

type ViewTransitionDocument = Document & { startViewTransition?: (update: () => void) => { finished: Promise<void> } };

function enterConsole(update: () => void): void {
  const start = (document as ViewTransitionDocument).startViewTransition;
  if (typeof start !== 'function' || isMotionReduced()) {
    update();
    return;
  }
  const root = document.documentElement;
  root.dataset.signingIn = 'true';
  const transition = start.call(document, () => flushSync(update));
  const clear = () => { delete root.dataset.signingIn; };
  transition.finished.then(clear, clear);
}

const PASSWORD_MANAGER_ACCOUNT = 'management-key';

const AUTH_PLACEHOLDERS = [
  { width: '78%', height: 28, className: `placeholder-title ${styles['placeholder-title']}` },
  { width: '64%', className: `placeholder-line ${styles['placeholder-subtitle']}` },
  { width: 112, className: `placeholder-line is-meta ${styles['placeholder-label']}` },
  { height: 40, className: 'is-control' },
];

export const AuthGate: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const t = useT();
  const tRef = React.useRef(t);
  React.useEffect(() => {
    tRef.current = t;
  }, [t]);
  const toast = useToast();
  const queryClient = useQueryClient();
  const isDemo = isDemoMode();
  const [bootstrappedAuth] = React.useState<boolean>(() => !isDemo && hasAuthenticatedBootstrap());
  const [status, setStatus] = React.useState<'loading' | 'authenticated' | 'reconnecting' | 'unauthenticated'>(() => (
    bootstrappedAuth ? 'authenticated' : 'loading'
  ));
  const statusRef = React.useRef(status);
  statusRef.current = status;
  const [hasInitialShellHint] = React.useState<boolean>(readAuthShellHint);
  const checkGenerationRef = React.useRef(0);
  const retryTimerRef = React.useRef<number | null>(null);
  const [isRetryingSession, setIsRetryingSession] = React.useState(false);
  useDocumentTitle(status === 'unauthenticated' ? t('auth.submit') : null);
  const [error, setError] = React.useState<string>();
  const [isSubmitting, setIsSubmitting] = React.useState(false);
  const isSubmittingRef = React.useRef(false);
  const [isKeptSignedIn, setIsKeptSignedIn] = React.useState(readKeepSignedIn);

  const clearPendingRetry = React.useCallback(() => {
    if (retryTimerRef.current !== null) {
      window.clearTimeout(retryTimerRef.current);
      retryTimerRef.current = null;
    }
  }, []);

  const forgetGatewayCredential = React.useCallback(() => {
    clearMirroredCPAMCCredential();
    queryClient.removeQueries({ queryKey: ['cpa-credential'] });
    queryClient.removeQueries({ queryKey: ['usage-routing-window'] });
    queryClient.removeQueries({ queryKey: ['usage-routing'] });
  }, [queryClient]);

  const warmAuthenticatedBootstrap = React.useCallback(() => {
    hydrateShellQueryCache(queryClient);
    armAuthenticatedQueryPersistence(queryClient);
    const pathname = currentConsolePathname();
    const search = typeof window !== 'undefined' ? window.location.search : '';
    if (shouldPreloadChunks) preloadBootChunks(pathname);
    prefetchLandingRouteData(queryClient, pathname, search);
    void queryClient.fetchQuery({
      queryKey: ['preferences'],
      queryFn: api.getCorePreferences,
      staleTime: Infinity,
      meta: { silent: true },
    }).then((prefs) => {
      const selected = parseTimeZone(prefs?.omc_timezone) || '';
      const server = parseTimeZone(prefs?.omc_server_timezone) || 'UTC';
      const timeZone = primeTimeZone(selected, server);
      warmRouteIntent(pathname, { queryClient, pathname, search, timeZone });
    }).catch(() => undefined);
  }, [queryClient]);

  const [failures, setFailures] = React.useState(0);
  // What the reader does on the form, for the orb beside it to answer.
  const [cue, setCue] = React.useState<OrbCue>();
  const [isKeyVisible, setIsKeyVisible] = React.useState(false);
  // The key field leaves with the sign-in page and comes back hidden, so its visibility does too.
  React.useEffect(() => {
    if (status === 'authenticated') setIsKeyVisible(false);
  }, [status]);
  const sendCue = React.useCallback((kind: OrbCue['kind']) => setCue((previous) => ({ id: (previous?.id ?? 0) + 1, kind })), []);
  // A change of language re-flows the form's copy; the first language is the page's own.
  const { lang } = useI18n();
  const [languageChanges, setLanguageChanges] = React.useState(0);
  const langRef = React.useRef(lang);
  React.useEffect(() => {
    if (langRef.current === lang) return;
    langRef.current = lang;
    setLanguageChanges((count) => count + 1);
  }, [lang]);
  const [password, setPassword] = React.useState('');
  const [fieldError, setFieldError] = React.useState<string>();
  // A refused password is the field's own failure, so the field shows it until the next keystroke;
  // a rate limit or an unreachable gateway is not, and stays in the notice alone.
  const [isRejected, setIsRejected] = React.useState(false);
  const fieldRef = React.useRef<HTMLDivElement>(null);
  const inputRef = React.useRef<HTMLInputElement>(null);
  const isNarrow = useIsNarrowViewport();
  useProgressTask(status === 'loading' || isRetryingSession);
  useProgressTask(isSubmitting);

  const enterUnauthenticated = React.useCallback((message?: string) => {
    checkGenerationRef.current += 1;
    clearPendingRetry();
    setIsRetryingSession(false);
    clearReloadRecoveryState();
    void clearPersistedQueryCache();
    void queryClient.cancelQueries();
    queryClient.clear();
    forgetGatewayCredential();
    setError(message);
    if (shouldPreloadChunks) void loadSignInStage().catch(() => undefined);
    setStatus('unauthenticated');
  }, [clearPendingRetry, forgetGatewayCredential]);

  const checkSession = React.useCallback(async (options: { allowAutoRetry?: boolean; showSpinner?: boolean } = {}) => {
    const { allowAutoRetry = true, showSpinner = false } = options;
    clearPendingRetry();
    const generation = ++checkGenerationRef.current;
    if (showSpinner) setIsRetryingSession(true);

    const runAttempt = async (attempt: number): Promise<void> => {
      try {
        const session = await api.getSession();
        if (checkGenerationRef.current !== generation) return;
        if (!session.authenticated) {
          enterUnauthenticated(undefined);
          return;
        }
        writeAuthShellHint(true);
        setError(undefined);
        warmAuthenticatedBootstrap();
        setStatus('authenticated');
      } catch (err) {
        if (checkGenerationRef.current !== generation) return;
        if (err instanceof ApiError && err.status === 401) {
          enterUnauthenticated(undefined);
          return;
        }
        if (isTransientSessionError(err)) {
          const isOnline = typeof navigator === 'undefined' || navigator.onLine !== false;
          const nextDelay = allowAutoRetry && isOnline ? SESSION_RETRY_DELAYS_MS[attempt] : undefined;
          if (nextDelay !== undefined) {
            await new Promise<void>((resolve) => {
              retryTimerRef.current = window.setTimeout(() => {
                retryTimerRef.current = null;
                resolve();
              }, nextDelay);
            });
            if (checkGenerationRef.current !== generation) return;
            await runAttempt(attempt + 1);
            return;
          }
          // Keep transient transport errors in reconnect mode regardless of shell hint so
          // saved recovery state survives offline cold launches or mobile wake-ups.
          setError(err instanceof Error ? err.message : tRef.current('auth.connect_failed'));
          setStatus('reconnecting');
          return;
        }
        enterUnauthenticated(err instanceof Error ? err.message : tRef.current('auth.connect_failed'));
      }
    };

    try {
      await runAttempt(0);
    } finally {
      if (checkGenerationRef.current === generation) {
        setIsRetryingSession(false);
      }
    }
  }, [clearPendingRetry, enterUnauthenticated, warmAuthenticatedBootstrap]);

  React.useEffect(() => {
    // Download static shell + landing-route code chunks in parallel with session check.
    if (shouldPreloadChunks) preloadBootChunks();
    setUnauthorizedHandler(() => {
      if (statusRef.current === 'unauthenticated') return;
      enterUnauthenticated(undefined);
    });
    if (bootstrappedAuth) {
      // Server already verified the session cookie while rendering index.html and embedded
      // preferences/health/plugins synchronously; start landing route prefetch immediately.
      warmAuthenticatedBootstrap();
    } else {
      void checkSession({ allowAutoRetry: true });
    }
    return () => {
      checkGenerationRef.current += 1;
      clearPendingRetry();
      setUnauthorizedHandler(undefined);
    };
  }, [bootstrappedAuth, checkSession, clearPendingRetry, enterUnauthenticated, warmAuthenticatedBootstrap]);

  React.useEffect(() => {
    if (status !== 'reconnecting') return undefined;
    const retryOnRecovery = () => {
      if (isSubmittingRef.current) return;
      if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return;
      if (typeof navigator !== 'undefined' && navigator.onLine === false) return;
      void checkSession({ allowAutoRetry: false, showSpinner: true });
    };
    window.addEventListener('online', retryOnRecovery);
    document.addEventListener('visibilitychange', retryOnRecovery);
    return () => {
      window.removeEventListener('online', retryOnRecovery);
      document.removeEventListener('visibilitychange', retryOnRecovery);
    };
  }, [status, checkSession]);

  const login = async (values: { password: string }) => {
    // Take ownership of the gate immediately so any in-flight session probe cannot
    // resolve afterward and kick a freshly signed-in operator back to sign-in.
    checkGenerationRef.current += 1;
    clearPendingRetry();
    setIsRetryingSession(false);
    isSubmittingRef.current = true;
    setIsSubmitting(true);
    setError(undefined);
    try {
      await api.login(values.password, isKeptSignedIn);
      forgetGatewayCredential();
      // Rotate out any prior session epoch and clear/cancel earlier-session queries before
      // arming the freshly signed-in session so late prior-session responses can never persist.
      await clearPersistedQueryCache();
      await queryClient.cancelQueries();
      queryClient.clear();
      writeAuthShellHint(true);
      setPassword('');
      warmAuthenticatedBootstrap();
      enterConsole(() => setStatus('authenticated'));
      toast.success(t('auth.success'));
    } catch (err) {
      setError(err instanceof Error ? err.message : t('auth.failed'));
      setIsRejected(err instanceof ApiError && err.status === 401);
      setStatus('unauthenticated');
      setFailures((count) => count + 1);
    } finally {
      isSubmittingRef.current = false;
      setIsSubmitting(false);
    }
  };

  React.useEffect(() => {
    if (failures === 0) return;
    inputRef.current?.focus();
    inputRef.current?.select();
    if (isMotionReduced()) return;
    fieldRef.current?.animate?.(
      [{ transform: 'translateX(0)' }, { transform: 'translateX(-7px)' }, { transform: 'translateX(6px)' }, { transform: 'translateX(-3px)' }, { transform: 'translateX(0)' }],
      { duration: 360, easing: 'cubic-bezier(0.34, 1.4, 0.64, 1)' },
    );
  }, [failures]);

  const changeKeptSignedIn = (next: boolean) => {
    setIsKeptSignedIn(next);
    writeKeepSignedIn(next);
    sendCue('keep');
  };

  if (status === 'authenticated') return <>{children}</>;
  if (status === 'loading' && hasInitialShellHint) return <ShellLoading />;

  const isLoading = status === 'loading';
  const isReconnecting = status === 'reconnecting';
  // The stage is up while the session is still being checked, so its entrance has played by the time
  // the form can be used; returning visitors, who have a session, see the shell skeleton instead.
  const isStaged = !isReconnecting && !isNarrow;
  // Only a refused key is the stage's failure; a rate limit or an unreachable gateway stays in the notice.
  const stageState: SignInStageState = isSubmitting ? 'submitting' : error && isRejected ? 'failed' : 'idle';
  const rise = (order: number) => ({ '--rise': order }) as React.CSSProperties;
  /** Copy that re-flows in when the language changes, keyed so each change plays it once. */
  const swap = (text: string) => (languageChanges > 0 ? <span key={languageChanges} className={styles['swap']}>{text}</span> : text);

  return (
    <div className={styles['shell']} data-staged={isStaged || undefined}>
      <ProgressBar source={progressTasks} label={isLoading || isRetryingSession ? t('auth.checking') : t('common.loading')} className="auth-progress" />
      <header className={styles['header']}>
        <BrandArtwork shape="wordmark" height={22} className="app-brand-logo" />
        <div className={styles['menus']}><PreferenceMenus /></div>
      </header>
      <main className={styles['main']}>
        <section className={`auth-card ${styles['card']}`} aria-labelledby={isLoading ? undefined : 'auth-title'} aria-busy={isLoading || isRetryingSession || undefined}>
          {isLoading ? (
            <LoadingRegion isImmediate>
              {AUTH_PLACEHOLDERS.map((placeholder, row) => <Placeholder key={row} {...placeholder} row={row} />)}
              <div className={`placeholder-auth-check ${styles['placeholder-option']}`} aria-hidden="true">
                <Placeholder width={16} height={16} row={4} className="is-control" />
                <Placeholder width={88} row={4} className="placeholder-line" />
              </div>
              <Placeholder height={40} row={5} className="is-control" />
            </LoadingRegion>
          ) : isReconnecting ? (
            <>
              <h1 id="auth-title" className={`terminal-title auth-title ${styles['rise']}`} style={rise(0)}>
                {t('auth.reconnect_title')}
              </h1>
              {error && <Notice tone="warning" description={error} className="auth-alert" />}
              <div className={styles['reconnect-actions']}>
                <Button
                  variant="primary"
                  size="lg"
                  block
                  loading={isRetryingSession}
                  icon={<ReloadOutlined />}
                  onClick={() => void checkSession({ allowAutoRetry: false, showSpinner: true })}
                >
                  {t('auth.reconnect_retry')}
                </Button>
                <Button
                  variant="ghost"
                  size="lg"
                  block
                  onClick={() => enterUnauthenticated(undefined)}
                >
                  {t('auth.use_signin')}
                </Button>
              </div>
            </>
          ) : (
            <>
              <h1 id="auth-title" className={`terminal-title auth-title ${styles['rise']}`} style={rise(0)}><ScrambleText text={t('auth.title')} /></h1>
              <p className={`${styles['subtitle']} ${styles['rise']}`} style={rise(1)}>{swap(t('auth.subtitle'))}</p>
              {error && <Notice tone="error" description={error} className="auth-alert" />}
              {isDemo && <Notice tone="info" description={t('demo.login_hint')} className="auth-alert" />}
              <form
                className="auth-form"
                noValidate
                onSubmit={(event) => {
                  event.preventDefault();
                  if (!isDemo && !password) {
                    setFieldError(t('auth.required'));
                    inputRef.current?.focus();
                    return;
                  }
                  setFieldError(undefined);
                  void login({ password });
                }}
              >
                <input
                  type="text"
                  name="username"
                  autoComplete="username"
                  value={PASSWORD_MANAGER_ACCOUNT}
                  readOnly
                  tabIndex={-1}
                  aria-hidden="true"
                  className="sr-only"
                />
                <div ref={fieldRef} className={`mb-5 flex flex-col gap-2 ${styles['rise']}`} style={rise(2)}>
                  <label htmlFor="auth-password" className="text-caption text-muted-foreground tracking-caps">
                    {swap(t('auth.label'))}
                  </label>
                  <PasswordInput
                    ref={inputRef}
                    id="auth-password"
                    size="lg"
                    autoFocus
                    name="password"
                    required={!isDemo}
                    value={password}
                    aria-invalid={Boolean(fieldError) || isRejected || undefined}
                    aria-describedby={fieldError ? 'auth-password-error' : undefined}
                    prefix={<LockOutlined className="terminal-muted" />}
                    revealLabel={t('common.reveal_secret')}
                    hideLabel={t('common.hide_secret')}
                    onVisibleChange={setIsKeyVisible}
                    autoComplete="current-password"
                    spellCheck={false}
                    onChange={(event) => {
                      if (event.target.value.length > password.length) sendCue('key');
                      setPassword(event.target.value);
                      setIsRejected(false);
                      if (fieldError && event.target.value) setFieldError(undefined);
                    }}
                  />
                  {fieldError && (
                    <p id="auth-password-error" role="alert" className="m-0 text-caption text-danger">
                      {fieldError}
                    </p>
                  )}
                </div>
                <div className={`${styles['options']} ${styles['rise']}`} style={rise(3)}>
                  <Checkbox checked={isKeptSignedIn} onCheckedChange={changeKeptSignedIn}>
                    {swap(t('auth.keep_signed_in'))}
                  </Checkbox>
                </div>
                <div className={styles['rise']} style={rise(4)}>
                  <Button
                    variant="primary"
                    size="lg"
                    type="submit"
                    block
                    loading={isSubmitting}
                    icon={<ArrowRightOutlined className="rtl-mirror" />}
                    iconPlacement="end"
                    className={`auth-submit ${styles['submit']}`}
                  >
                    {swap(t(isDemo ? 'demo.enter' : 'auth.submit'))}
                  </Button>
                </div>
              </form>
            </>
          )}
        </section>
      </main>
      {isStaged && (
        <div className={styles['stage-slot']}>
          {/* The stage loads while the session is checked; a chunk that fails leaves the plain page. */}
          <OptionalSurfaceBoundary fallback={null}>
            <React.Suspense fallback={null}>
              <LazySignInStage state={stageState} failures={failures} isKeyVisible={isKeyVisible} cue={cue} />
            </React.Suspense>
          </OptionalSurfaceBoundary>
        </div>
      )}
    </div>
  );
};
