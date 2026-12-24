import { CurrencyDisplayProvider } from './shared/types/CurrencyDisplayContext';
import { TimeZoneProvider } from './shared/utils/TimeZoneProvider';
import React from 'react';
import {
  createBrowserRouter,
  RouterProvider,
  Navigate,
  Outlet,
  useLocation,
} from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { getAppConfig } from './shared/types/config';
import { AuthGate } from './shared/components/common/AuthGate';
import { RouteErrorPage } from './shared/components/common/RouteErrorPage';
import { DemoNotice } from './shared/components/common/DemoNotice';
import { ConfirmDialogHost, Toaster } from './shared/components/feedback';
import { TooltipProvider } from './shared/components/ui/tooltip';
// Eager: it stands in for the shell while the shell's own download and the stored preferences are
// in flight. It reads the locale, so a language change re-renders it rather than recreating the router.
import { ShellLoading } from './shared/components/common/ShellLoading';

import {
  AppLayout,
  UsageEventsPage,
  PricingPage,
  ApiConnectionsPage,
  ApiKeysPage,
  DashboardPage,
  InsightsPage,
  TrendsPage,
  RankingPage,
  AgentPage,
  AuthorizePage,
  PlaygroundPage,
  ModelSquarePage,
  RoutingPage,
  LogsPage,
  AuditPage,
  ConfigPage,
  OAuthManagementPage,
  LegacyOAuthManagementRedirect,
  SystemPage,
  PluginsPage,
  PluginPageHost,
  OmcSettingsPage,
} from './routePages';
import { ThemeProvider, ThemeServerSync } from './shared/theme/ThemeContext';
import { I18nProvider } from './shared/i18n';
import { ConsoleDirectionProvider } from './shared/i18n/ConsoleDirectionProvider';
import { TokenDisplayProvider } from './shared/types/tokenDisplayContext';
import { useScrollSmoothing } from './shared/hooks/useScrollSmoothing';
import { MotionPreferenceSync, MotionProvider } from './shared/hooks/useReducedMotionPreference';
import { useConsoleFonts } from './shared/hooks/useFonts';
import { DEFAULT_SWR_STALE_TIME_MS } from './shared/api/queryKeys';
import { hydrateBootstrapCache } from './shared/api/bootstrap';
import { armAuthenticatedQueryPersistence, hydrateShellQueryCache } from './shared/api/queryPersistence';
import { currentConsolePathname, prefetchLandingRouteData, preloadBootChunks, warmRouteIntent } from './routePreload';
import { getTimeZone } from './shared/utils/time';
import { useEventSource } from './shared/hooks/useEventSource';
import { consumeStandaloneRoute } from './shared/utils/reloadRecovery';

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // 30s SWR window delivers 0ms cached route/tab switches while background SSE
      // events (/api/events) push immediate invalidations on server-side mutations.
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      gcTime: 15 * 60_000,
      retry: 1,
      refetchOnWindowFocus: false,
    },
  },
});

// Synchronously seed preferences, timezone, health, plugins, updates, repository, pricing
// attention, and identity directory from the server-embedded secret-free HTML bootstrap snapshot
// (falling back to the allowlisted shell localStorage mirror for instant frame-0 paint),
// then kick off landing-route chunks, async IndexedDB hydration, and read-only telemetry before React mounts.
if (hydrateBootstrapCache(queryClient)) {
  hydrateShellQueryCache(queryClient);
  armAuthenticatedQueryPersistence(queryClient);
  const pathname = currentConsolePathname();
  const search = typeof window !== 'undefined' ? window.location.search : '';
  preloadBootChunks(pathname);
  prefetchLandingRouteData(queryClient, pathname, search);
  warmRouteIntent(pathname, { queryClient, pathname, search, timeZone: getTimeZone() });
}

export const App: React.FC = () => (
  <QueryClientProvider client={queryClient}>
    <I18nProvider>
      <ConsoleDirectionProvider>
        <ThemeProvider>
          <ThemedShell />
        </ThemeProvider>
      </ConsoleDirectionProvider>
    </I18nProvider>
  </QueryClientProvider>
);

/** Renders nothing; it only switches the console-wide wheel and keyboard glide (`useScrollSmoothing`). */
const ScrollSmoothingSync: React.FC = () => {
  useScrollSmoothing();
  return null;
};

/** Renders nothing; it keeps the document painted in the chosen typefaces (`useConsoleFonts`). */
const FontSync: React.FC = () => {
  useConsoleFonts();
  return null;
};

/** Renders nothing; maintains the authenticated tab-wide '/api/events' SSE reconciliation stream. */
const StateEventsSync: React.FC = () => {
  useEventSource('/api/events', { isEnabled: !getAppConfig().demo });
  return null;
};

/**
 * Restores the last whitelisted console route when an installed standalone PWA restarts at
 * `start_url` (`./`); regular browser tabs always land on `/dashboard` as before.
 */
const ConsoleIndexRedirect: React.FC = () => {
  const [target] = React.useState(() => consumeStandaloneRoute() ?? '/dashboard');
  return <Navigate to={target} replace />;
};

/** Preserve bookmarked connection details without re-encoding the query string. */
const LegacyApiConnectionsRedirect: React.FC = () => {
  const { search, hash } = useLocation();
  return <Navigate to={{ pathname: '/api-connections', search, hash }} replace />;
};

const ThemedShell: React.FC = () => (
  <MotionProvider>
    <TooltipProvider delay={350}>
      <ScrollSmoothingSync />
      <DemoNotice />
      <Toaster />
      <ConfirmDialogHost />
      <TokenDisplayProvider>
        <CurrencyDisplayProvider>
          <AppRoutes />
        </CurrencyDisplayProvider>
      </TokenDisplayProvider>
    </TooltipProvider>
  </MotionProvider>
);

const AppRoutes: React.FC = () => {
  const config = getAppConfig();
  const router = React.useMemo(() => createBrowserRouter(
    [{
      path: '/',
      element: (
        <React.Suspense fallback={<ShellLoading />}>
          <AppLayout />
        </React.Suspense>
      ),
      errorElement: <RouteErrorPage />,
      children: [
        { index: true, element: <ConsoleIndexRedirect /> },
        { path: 'dashboard', element: <DashboardPage /> },
        { path: 'insights', element: <InsightsPage /> },
        { path: 'trends', element: <TrendsPage /> },
        { path: 'ranking', element: <RankingPage /> },
        { path: 'playground', element: <PlaygroundPage /> },
        { path: 'agent', element: <AgentPage /> },
        { path: 'model-square', element: <ModelSquarePage /> },
        { path: 'api-connections', element: <ApiConnectionsPage /> },
        { path: 'ai-providers', element: <LegacyApiConnectionsRedirect /> },
        { path: 'api-keys', element: <ApiKeysPage /> },
        { path: 'routing', element: <RoutingPage /> },
        { path: 'oauth-management', element: <OAuthManagementPage /> },
        { path: 'auth-files', element: <LegacyOAuthManagementRedirect from="/auth-files" /> },
        { path: 'oauth', element: <LegacyOAuthManagementRedirect from="/oauth" /> },
        { path: 'quota', element: <LegacyOAuthManagementRedirect from="/quota" /> },
        { path: 'logs', element: <LogsPage /> },
        { path: 'audit', element: <AuditPage /> },
        { path: 'usage/events', element: <UsageEventsPage /> },
        { path: 'pricing', element: <PricingPage /> },
        { path: 'config', element: <ConfigPage /> },
        { path: 'omc-settings', element: <OmcSettingsPage /> },
        // One page under three addresses, so the store and the settings can be linked to
        // and listed in the navigation.
        { path: 'plugins', element: <PluginsPage /> },
        { path: 'plugins/store', element: <PluginsPage /> },
        { path: 'plugins/settings', element: <PluginsPage /> },
        { path: 'plugin-store', element: <Navigate to="/plugins/store" replace /> },
        { path: 'plugin-pages/:pluginId/:pageIndex', element: <PluginPageHost /> },
        { path: 'system', element: <SystemPage /> },
        { path: '*', element: <Navigate to="/dashboard" replace /> },
      ],
    }, {
      // The authorization screen stands outside the console's shell: see AuthorizePage.
      element: <React.Suspense fallback={<ShellLoading />}><Outlet /></React.Suspense>,
      errorElement: <RouteErrorPage />,
      children: [
        { path: 'authorize/:id', element: <AuthorizePage /> },
      ],
    }],
    { basename: config.basePath || undefined },
  ), [config.basePath]);

  return (
    <AuthGate>
      {/* Server-stored console preferences require a session; keep sync inside AuthGate alongside ThemeServerSync. */}
      <MotionPreferenceSync />
      <FontSync />
      {/* The deployment's copy of the theme can only be read and written with a session. Signed
          out, a theme change stays in this browser marked dirty, and this pushes it on sign-in;
          mounted outside the gate it sent the write anyway and reported the refusal in a toast. */}
      <ThemeServerSync />
      <StateEventsSync />
      <TimeZoneProvider fallback={<ShellLoading />}><RouterProvider router={router} /></TimeZoneProvider>
    </AuthGate>
  );
};
