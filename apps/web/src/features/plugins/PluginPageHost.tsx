import React from 'react';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { Button } from '@/shared/components/ui/button';
import { useQuery } from '@tanstack/react-query';
import { useNavigate, useParams } from 'react-router-dom';
import { api } from '../../shared/api/client';
import { languageLocale, useI18n } from '../../shared/i18n';
import { getAppConfig } from '../../shared/types/config';
import { useTheme } from '../../shared/theme/ThemeContext';
import { ExternalLinkOutlined, ReloadOutlined, SettingOutlined } from '../../shared/components/icons';
import { PluginHostSkeleton } from '../../shared/components/common/PageLoading';
import { LoadFailure } from '../../shared/components/feedback';
import { PluginLogo } from './components/PluginParts';
import { collectPluginPages, findPluginPage, pluginPageFrameURL } from './components/pluginPages';
import { mirrorCPAMCCredential } from './components/pluginHostCredential';
import styles from './components/PluginPageHost.module.css';
import shellURL from './components/pluginFrameShell.html?url&no-inline';
import { EmptyState } from '../../shared/components/common/EmptyState';
import { Tooltip } from '../../shared/components/common/Tooltip';
import { preloadRegisteredRoute, useTransitionNavigate } from '../../shared/performance/routeContract';

/**
 * One page a plugin registered, shown inside the console.
 *
 * The page is the plugin's own document, so it is a frame rather than console markup: the
 * console supplies the place, the heading and the way back to the plugin's settings, and
 * the plugin supplies everything inside. The frame is same-origin with the console, as it
 * is in CPA's management centre, because plugin pages build their requests from
 * `location.origin` and read the host's colour scheme and reading language from their
 * parent.
 */
export const PluginPageHost: React.FC = () => {
  const { t, lang } = useI18n();
  const rawNavigate = useNavigate();
  const { navigateTo } = useTransitionNavigate(rawNavigate);
  const { pluginId, pageIndex } = useParams();
  const { themeMode } = useTheme();
  const frameTheme: 'dark' | 'light' = themeMode === 'dark' ? 'dark' : 'light';
  const frameLanguage = languageLocale(lang);
  const [reloadCount, setReloadCount] = React.useState(0);
  const [frameState, setFrameState] = React.useState<'loading' | 'ready' | 'failed'>('loading');
  const isFrameLoading = frameState === 'loading';
  const shellRef = React.useRef<HTMLIFrameElement | null>(null);

  const pluginsQuery = useQuery({
    queryKey: ['management-plugins'],
    queryFn: api.getPlugins,
    staleTime: 15000,
  });
  const entries = React.useMemo(() => collectPluginPages(pluginsQuery.data?.plugins), [pluginsQuery.data]);
  const entry = findPluginPage(entries, pluginId, pageIndex);

  // A page written for CPAMC reads the gateway credential from browser storage, so the
  // console puts it there before the frame loads. The reveal is audited, and it is kept
  // for the session: every page after the first one opens without another read.
  const credentialQuery = useQuery({
    queryKey: ['cpa-credential'],
    enabled: Boolean(entry),
    staleTime: Infinity,
    gcTime: Infinity,
    retry: false,
    queryFn: async () => {
      const credential = await api.getCPACredential();
      try {
        mirrorCPAMCCredential(window.localStorage, window.location.origin, credential.management_key);
      } catch {
        // A browser that refuses storage leaves the plugin to ask for its own sign-in.
      }
      return credential;
    },
  });

  const frameURL = entry ? pluginPageFrameURL(getAppConfig().apiBaseUrl, entry.resourcePath) : '';
  const frameTitle = entry?.navLabel ?? '';

  // The shell document is the parent a plugin page reads the console's presentation from,
  // as CPAMC's own console document is. Both the colour mode and the reading language live
  // there, so a page that inherits them needs no host-specific knowledge.
  const latestShellContext = React.useRef({ theme: frameTheme, language: frameLanguage });
  const stateShellContext = React.useCallback(() => {
    const shellRoot = shellRef.current?.contentDocument?.documentElement;
    if (!shellRoot) return;
    const { theme, language } = latestShellContext.current;
    shellRoot.setAttribute('data-theme', theme);
    shellRoot.style.colorScheme = theme;
    shellRoot.setAttribute('lang', language);
  }, []);
  React.useEffect(() => {
    latestShellContext.current = { theme: frameTheme, language: frameLanguage };
    stateShellContext();
  }, [frameTheme, frameLanguage, stateShellContext]);

  React.useEffect(() => {
    setFrameState('loading');
  }, [frameURL, frameTitle, reloadCount]);

  if (pluginsQuery.isLoading) {
    return (
      <div className="terminal-page">
        <PluginHostSkeleton hasBar />
      </div>
    );
  }
  if (pluginsQuery.isError && !pluginsQuery.data) {
    return (
      <div className="terminal-page">
        <LoadFailure title={t('common.load_failed_title')} error={pluginsQuery.error} onRetry={() => void pluginsQuery.refetch()} />
      </div>
    );
  }
  if (!entry) {
    return (
      <div className={styles.unavailable} data-plugin-page-unavailable>
        <EmptyState title={t('plugin.page_unavailable')}>
          <Button
            variant="primary"
            onMouseEnter={() => preloadRegisteredRoute('/plugins')}
            onClick={() => navigateTo('/plugins')}
          >
            {t('plugin.page_open_management')}
          </Button>
        </EmptyState>
      </div>
    );
  }
  // The frame waits for the first credential read, so the plugin's first paint already
  // sees the mirror. A background refresh leaves a loaded page alone rather than
  // unmounting it.
  if (credentialQuery.isLoading) {
    return (
      <div className="terminal-page">
        <PluginHostSkeleton hasBar />
      </div>
    );
  }

  return (
    <div className={styles.page} data-plugin-page={entry.pluginId}>
      <div className={styles.bar}>
        <span className={styles.mark}><PluginLogo logo={entry.logo} /></span>
        <div className={styles.identity}>
          <span className={styles.title}>{entry.label}</span>
          <MetaLine className={styles.subtitle}>
            {entry.label !== entry.pluginName ? <b>{entry.pluginName}</b> : null}
            {entry.description || t('plugin.page_provided_by_plugin')}
          </MetaLine>
        </div>
        <span className={styles.actions}>
          <Tooltip title={t('plugin.page_reload')}>
            <Button
              size="sm"
              icon={<ReloadOutlined />}
              // A page whose credential could not be read recovers through the control the
              // operator already has: read it again, then load the plugin's document afresh.
              onClick={() => {
                const reread = credentialQuery.isError ? credentialQuery.refetch() : Promise.resolve();
                void reread.finally(() => setReloadCount((count) => count + 1));
              }}
              aria-label={t('plugin.page_reload')}
            />
          </Tooltip>
          <Tooltip title={t('plugin.page_open_new_tab')}>
            <Button size="sm" icon={<ExternalLinkOutlined />} href={frameURL} target="_blank" rel="noreferrer" aria-label={t('plugin.page_open_new_tab')} />
          </Tooltip>
          <Tooltip title={t('plugin.page_configure')}>
            <Button
              size="sm"
              icon={<SettingOutlined />}
              onMouseEnter={() => preloadRegisteredRoute('/plugins')}
              onClick={() => navigateTo(`/plugins?plugin=${encodeURIComponent(entry.pluginId)}`)}
              aria-label={t('plugin.page_configure')}
            />
          </Tooltip>
        </span>
      </div>
      <div className={styles.stage}>
        {frameState === 'failed' ? (
          <LoadFailure
            title={t('common.load_failed_title')}
            onRetry={() => setReloadCount((count) => count + 1)}
            data-testid="plugin-page-load-failure"
          />
        ) : (
          <>
            {isFrameLoading && <PluginHostSkeleton hasBar={false} className={styles.loading} />}
            <iframe
              key={`${entry.route}:${frameURL}:${frameTitle}:${reloadCount}`}
              ref={shellRef}
              // Shown only once the plugin's document has loaded: until then the frame is the
              // browser's blank canvas, which flashes against the console's surface.
              className={`${styles.frame} ${isFrameLoading ? styles['frame-pending'] : ''}`}
              title={frameTitle}
              src={shellURL}
              referrerPolicy="no-referrer"
              allow="clipboard-read; clipboard-write"
              onLoad={(event) => {
                // A network-loaded parent preserves CPA's theme contract without Firefox's
                // CSP misclassification of same-origin children inside srcdoc (issue #275).
                const pluginFrame = event.currentTarget.contentDocument?.querySelector('iframe');
                if (!pluginFrame) {
                  setFrameState('failed');
                  return;
                }
                stateShellContext();
                pluginFrame.title = frameTitle;
                pluginFrame.onload = () => {
                  setFrameState('ready');
                  stateShellContext();
                };
                pluginFrame.src = frameURL;
              }}
              data-plugin-page-frame
            />
          </>
        )}
      </div>
    </div>
  );
};
