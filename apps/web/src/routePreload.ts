import type { QueryClient } from '@tanstack/react-query';
import { api, apiErrorCode } from './shared/api/client';
import { DEFAULT_SWR_STALE_TIME_MS, QUERY_KEYS } from './shared/api/queryKeys';
import { preloadDashboardCharts, preloadInsightsCharts, preloadTrendsCharts } from './shared/charts/lazyCharts';
import {
  dashboardHeatmapSwr,
  dashboardModelsSwr,
  dashboardWindowSwr,
  managementOverviewSwr,
} from './features/dashboard/components/dashboardQueries';
import { PRICING_QUERY_KEYS } from './features/pricing/components/pricingQueries';
import { readAuditFilters } from './shared/types/audit';
import { EXCHANGE_RATES_QUERY_KEY } from './shared/types/currencyDisplay';
import { FONTS_QUERY_KEY } from './shared/types/fonts';
import { GITHUB_TOKEN_QUERY_KEY } from './shared/types/githubToken';
import {
  bindActiveRouteRegistry,
  createRouteRegistry,
  type RouteDescriptor,
  type RoutePrefetchContext,
} from './shared/performance/routeContract';
import {
  loadAppLayout,
  loadUsageEventsPage,
  loadPricingPage,
  loadApiConnectionsPage,
  loadApiKeysPage,
  loadRoutingPage,
  loadDashboardPage,
  loadInsightsPage,
  loadTrendsPage,
  loadRankingPage,
  loadAgentPage,
  loadAuthorizePage,
  loadPlaygroundPage,
  loadModelSquarePage,
  loadLogsPage,
  loadAuditPage,
  loadConfigPage,
  loadOAuthManagementPage,
  loadLegacyOAuthManagementRedirect,
  loadSystemPage,
  loadPluginsPage,
  loadPluginPageHost,
  loadOmcSettingsPage,
} from './routePages';
import {
  DASHBOARD_RANGE_PREFERENCE,
  dashboardRangeParams,
  DEFAULT_DASHBOARD_RANGE,
  parseDashboardRange,
} from './shared/types/dashboard';
import { withGroupBy } from './shared/types/dashboardModels';
import {
  DEFAULT_INSIGHTS_RANGE,
  INSIGHTS_RANGE_PREFERENCE,
  insightsRangeParams,
  parseInsightsRange,
} from './shared/types/insights';
import {
  DEFAULT_MODEL_CHART_VIEW,
  parseModelChartView,
} from './shared/types/tokenDisplay';
import { MODEL_VIEW_PREFERENCE } from './shared/types/tokenDisplayContext';
import { getAppConfig } from './shared/types/config';
import { usageEventParams } from './shared/types/usageEvents';
import { eventWindowQuery, hasExplicitEventQuery, readEventQuery } from './shared/types/usageEventQuery';
import {
  DEFAULT_USAGE_EVENTS_VIEW,
  USAGE_EVENTS_VIEW_PREFERENCE,
  parseUsageEventsView,
  urlParamsFromUsageEventsView,
} from './shared/types/usageEventViewPreference';
import { readLocalPreferenceValue } from './shared/hooks/useLocalPreference';

function readCachedPreferences(ctx: RoutePrefetchContext): Record<string, unknown> | undefined {
  return ctx.queryClient.getQueryData<Record<string, unknown>>(['preferences']);
}

async function prefetchDashboardData(ctx: RoutePrefetchContext): Promise<void> {
  const prefs = readCachedPreferences(ctx);
  const localRange = readLocalPreferenceValue(DASHBOARD_RANGE_PREFERENCE, parseDashboardRange);
  const localModelView = readLocalPreferenceValue(MODEL_VIEW_PREFERENCE, parseModelChartView);
  if (!prefs && localRange === undefined && localModelView === undefined) return;
  const range = localRange ?? parseDashboardRange(prefs?.[DASHBOARD_RANGE_PREFERENCE]) ?? DEFAULT_DASHBOARD_RANGE;
  const modelView = localModelView ?? parseModelChartView(prefs?.[MODEL_VIEW_PREFERENCE]) ?? DEFAULT_MODEL_CHART_VIEW;
  const query = dashboardRangeParams(range);
  const tasks: Promise<unknown>[] = [
    dashboardWindowSwr.prefetch(ctx.queryClient, query),
    dashboardModelsSwr.prefetch(ctx.queryClient, withGroupBy(query, modelView)),
    dashboardHeatmapSwr.prefetch(ctx.queryClient, ctx.timeZone),
    managementOverviewSwr.prefetch(ctx.queryClient),
  ];
  // On direct landing-route boot (non-speculative), start secondary Dashboard widgets in parallel
  // instead of waiting for deferred widget mounts.
  if (!ctx.isSpeculative) {
    tasks.push(
      ctx.queryClient.prefetchQuery({
        queryKey: ['dashboard-providers', query],
        queryFn: () => api.getDashboardProviders(query),
        staleTime: DEFAULT_SWR_STALE_TIME_MS,
        meta: { silent: true },
      }),
      ctx.queryClient.prefetchQuery({
        queryKey: ['management-client-keys'],
        queryFn: () => api.getClientAPIKeys(),
        staleTime: 60_000,
        meta: { silent: true },
      }),
      ctx.queryClient.prefetchQuery({
        queryKey: QUERY_KEYS.authFiles,
        queryFn: () => api.getManagementAuthFiles(),
        staleTime: DEFAULT_SWR_STALE_TIME_MS,
        meta: { silent: true },
      }),
      ctx.queryClient.prefetchQuery({
        queryKey: QUERY_KEYS.quota,
        queryFn: api.getQuotaOverview,
        staleTime: DEFAULT_SWR_STALE_TIME_MS,
        meta: { silent: true },
      }),
      ctx.queryClient.prefetchQuery({
        queryKey: ['usage-routing'],
        queryFn: async () => {
          const response = await api.getUsageRouting();
          return { response, after: undefined, skewMs: response.as_of_ms - Date.now() };
        },
        staleTime: 15_000,
        meta: { silent: true },
      }),
    );
  }
  await Promise.allSettled(tasks);
}

async function prefetchInsightsData(ctx: RoutePrefetchContext): Promise<void> {
  const prefs = readCachedPreferences(ctx);
  const localRange = readLocalPreferenceValue(INSIGHTS_RANGE_PREFERENCE, parseInsightsRange);
  if (!prefs && localRange === undefined) return;
  const range = localRange ?? parseInsightsRange(prefs?.[INSIGHTS_RANGE_PREFERENCE]) ?? DEFAULT_INSIGHTS_RANGE;
  const cubeParams = insightsRangeParams(range, 'auto');
  const rhythmParams = insightsRangeParams(range);
  await Promise.allSettled([
    ctx.queryClient.prefetchQuery({
      queryKey: ['insights-cube', cubeParams],
      queryFn: ({ signal }) => api.getInsightsCube(cubeParams, signal),
      staleTime: 60_000,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: ['insights-rhythm', rhythmParams],
      queryFn: ({ signal }) => api.getInsightsRhythm(rhythmParams, signal),
      staleTime: 60_000,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: ['insights-clients', rhythmParams],
      queryFn: ({ signal }) => api.getInsightsClients(rhythmParams, signal),
      staleTime: 60_000,
      meta: { silent: true },
    }),
  ]);
}

async function prefetchPricingData(ctx: RoutePrefetchContext): Promise<void> {
  await ctx.queryClient.prefetchQuery({
    queryKey: PRICING_QUERY_KEYS.book,
    queryFn: api.getPricing,
    staleTime: 60_000,
    meta: { silent: true },
  });
}

async function prefetchUsageEventsData(ctx: RoutePrefetchContext): Promise<void> {
  const searchParams = new URLSearchParams(ctx.search ?? '');
  let targetParams = searchParams;
  if (!hasExplicitEventQuery(searchParams)) {
    const localView = readLocalPreferenceValue(USAGE_EVENTS_VIEW_PREFERENCE, parseUsageEventsView);
    const prefs = readCachedPreferences(ctx);
    if (localView === undefined && !prefs) return;
    const viewPref = localView ?? parseUsageEventsView(prefs?.[USAGE_EVENTS_VIEW_PREFERENCE]) ?? DEFAULT_USAGE_EVENTS_VIEW;
    targetParams = urlParamsFromUsageEventsView(viewPref);
  }
  const query = readEventQuery(targetParams);
  const queryString = usageEventParams({
    ...query,
    ...eventWindowQuery(query),
    ...(query.replay ? { replay: query.replay } : {}),
  });
  await Promise.allSettled([
    ctx.queryClient.prefetchQuery({
      queryKey: ['usage-events', queryString],
      queryFn: ({ signal }) => api.getUsageEvents(queryString, signal),
      staleTime: 60_000,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: ['usage-ingest-status'],
      queryFn: api.getUsageIngestStatus,
      staleTime: 60_000,
      meta: { silent: true },
    }),
  ]);
}

async function prefetchModelSquareData(ctx: RoutePrefetchContext): Promise<void> {
  await Promise.allSettled([
    ctx.queryClient.prefetchQuery({
      queryKey: QUERY_KEYS.modelSquare,
      queryFn: ({ signal }) => api.getModelSquare(signal),
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: PRICING_QUERY_KEYS.book,
      queryFn: () => api.getPricing(),
      staleTime: 60_000,
      meta: { silent: true },
    }),
  ]);
}

async function prefetchApiConnectionsData(ctx: RoutePrefetchContext): Promise<void> {
  const tasks: Promise<unknown>[] = [
    ctx.queryClient.prefetchQuery({
      queryKey: QUERY_KEYS.providerBalances,
      queryFn: ({ signal }) => api.getProviderBalances({ signal, connection: true }),
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: ['dashboard-providers', 'preset=24h'],
      queryFn: () => api.getDashboardProviders('preset=24h'),
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
  ];
  // Only warm the sanitized projection on speculative hover/idle; clicking directly into
  // /api-connections mounts `useApiConnectionList`, which fetches plaintext + mirrors sanitized.
  if (ctx.isSpeculative) {
    tasks.unshift(
      ctx.queryClient.prefetchQuery({
        queryKey: QUERY_KEYS.providers(false),
        queryFn: ({ signal }) => api.getManagementProviders(false, { signal, connection: true }),
        staleTime: DEFAULT_SWR_STALE_TIME_MS,
        meta: { silent: true },
      }),
    );
  }
  await Promise.allSettled(tasks);
}

async function prefetchApiKeysData(ctx: RoutePrefetchContext): Promise<void> {
  // Never prefetch plaintext client keys; warm only secret-free 24h key usage counts.
  await ctx.queryClient.prefetchQuery({
    queryKey: QUERY_KEYS.clientKeyUsage,
    queryFn: () => api.getClientKeyUsage('preset=24h'),
    staleTime: 60_000,
    meta: { silent: true },
  });
}

async function prefetchRoutingData(ctx: RoutePrefetchContext): Promise<void> {
  const tasks: Promise<unknown>[] = [
    ctx.queryClient.prefetchQuery({
      queryKey: QUERY_KEYS.routing,
      queryFn: ({ signal }) => api.getRouting({ signal }),
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: QUERY_KEYS.authFiles,
      queryFn: () => api.getManagementAuthFiles(),
      staleTime: 60_000,
      meta: { silent: true },
    }),
  ];
  // /management/routing/models fans out across per-credential model catalogs on
  // cold caches; avoid triggering it on speculative sidebar hover.
  if (!ctx.isSpeculative) {
    tasks.push(
      ctx.queryClient.prefetchQuery({
        queryKey: ['management-routing-models'],
        queryFn: ({ signal }) => api.getRoutingModels(signal),
        staleTime: DEFAULT_SWR_STALE_TIME_MS,
        meta: { silent: true },
      }),
    );
  }
  await Promise.allSettled(tasks);
}

async function prefetchOAuthManagementData(ctx: RoutePrefetchContext): Promise<void> {
  await Promise.allSettled([
    ctx.queryClient.prefetchQuery({
      queryKey: QUERY_KEYS.authFiles,
      queryFn: () => api.getManagementAuthFiles(),
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: QUERY_KEYS.quota,
      queryFn: api.getQuotaOverview,
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: QUERY_KEYS.warmupSummary,
      queryFn: api.getWarmupSummary,
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
  ]);
}

async function prefetchLogsData(ctx: RoutePrefetchContext): Promise<void> {
  await ctx.queryClient.prefetchQuery({
    queryKey: QUERY_KEYS.logsStatus,
    queryFn: api.getLogsStatus,
    staleTime: DEFAULT_SWR_STALE_TIME_MS,
    meta: { silent: true },
  });
}

async function prefetchAuditData(ctx: RoutePrefetchContext): Promise<void> {
  const filters = readAuditFilters(new URLSearchParams(ctx.search ?? ''));
  await Promise.allSettled([
    ctx.queryClient.prefetchInfiniteQuery({
      queryKey: ['audit-events', filters],
      queryFn: ({ pageParam, signal }) => api.getAuditEvents(filters, pageParam, signal),
      initialPageParam: undefined as string | undefined,
      getNextPageParam: (page: Awaited<ReturnType<typeof api.getAuditEvents>>) => page.nextCursor,
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: ['audit-summary', filters.range, filters.search],
      queryFn: ({ signal }) => api.getAuditSummary(filters, signal),
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
  ]);
}

async function prefetchConfigData(ctx: RoutePrefetchContext): Promise<void> {
  await Promise.allSettled([
    ctx.queryClient.prefetchQuery({
      queryKey: QUERY_KEYS.config,
      queryFn: () => api.getConfigScalars(),
      staleTime: 60_000,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: ['management-config-backups'],
      queryFn: () => api.listConfigBackups(),
      staleTime: 60_000,
      meta: { silent: true },
    }),
  ]);
}

async function prefetchOmcSettingsData(ctx: RoutePrefetchContext): Promise<void> {
  await Promise.allSettled([
    ctx.queryClient.prefetchQuery({
      queryKey: EXCHANGE_RATES_QUERY_KEY,
      queryFn: api.getExchangeRates,
      staleTime: 60_000,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: PRICING_QUERY_KEYS.syncSchedule,
      queryFn: api.getPricingSyncSchedule,
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: GITHUB_TOKEN_QUERY_KEY,
      queryFn: api.getGitHubToken,
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: ['outbound-proxy'],
      queryFn: api.getOutboundProxy,
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: ['management-system-data-retention'],
      queryFn: api.getDataRetention,
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: FONTS_QUERY_KEY,
      queryFn: api.getFonts,
      staleTime: 60_000,
      meta: { silent: true },
    }),
  ]);
}

async function prefetchSystemData(ctx: RoutePrefetchContext): Promise<void> {
  const tasks: Promise<unknown>[] = [
    ctx.queryClient.prefetchQuery({
      queryKey: ['management-system-updater'],
      queryFn: api.getSystemUpdater,
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
    ctx.queryClient.prefetchQuery({
      queryKey: ['database-backup-automation'],
      queryFn: () => api.getDatabaseBackupAutomation(),
      staleTime: DEFAULT_SWR_STALE_TIME_MS,
      meta: { silent: true },
    }),
  ];
  // /management/system aggregates live CPA health, plugins, and SQLite metrics;
  // skip it on speculative sidebar hover and fetch on direct navigation.
  if (!ctx.isSpeculative) {
    tasks.unshift(
      ctx.queryClient.prefetchQuery({
        queryKey: ['management-system-info'],
        queryFn: api.getSystemInfo,
        staleTime: DEFAULT_SWR_STALE_TIME_MS,
        meta: { silent: true },
      }),
    );
  }
  await Promise.allSettled(tasks);
}

async function prefetchPlaygroundData(ctx: RoutePrefetchContext): Promise<void> {
  await ctx.queryClient.prefetchQuery({
    queryKey: ['management-client-keys'],
    queryFn: () => api.getClientAPIKeys(),
    staleTime: 60_000,
    meta: { silent: true },
  });
}

/**
 * Declarative route registry for the console's views.
 *
 * `prefetchData` is restricted strictly to idempotent, secret-free, non-audited read endpoints
 * (using `fetch(..., { priority: 'low' })` when speculative) so hover/idle warming never exposes
 * plaintext credentials, never touches audit trails, and yields immediately to user clicks.
 */
export const ROUTE_DESCRIPTORS: readonly RouteDescriptor[] = [
  {
    path: '/dashboard',
    priority: 'critical',
    loadingBody: 'dashboard',
    preloadChunk: () => Promise.all([loadDashboardPage(), preloadDashboardCharts()]),
    prefetchData: prefetchDashboardData,
  },
  {
    path: '/usage/events',
    priority: 'high',
    loadingBody: 'requests',
    preloadChunk: loadUsageEventsPage,
    prefetchData: prefetchUsageEventsData,
  },
  {
    path: '/insights',
    priority: 'high',
    loadingBody: 'insights',
    preloadChunk: () => Promise.all([loadInsightsPage(), preloadInsightsCharts()]),
    prefetchData: prefetchInsightsData,
  },
  {
    path: '/trends',
    priority: 'high',
    loadingBody: 'trends',
    preloadChunk: () => Promise.all([loadTrendsPage(), preloadTrendsCharts()]),
  },
  {
    path: '/oauth-management',
    priority: 'high',
    loadingBody: 'fleet',
    preloadChunk: loadOAuthManagementPage,
    prefetchData: prefetchOAuthManagementData,
  },
  {
    path: '/routing',
    priority: 'high',
    loadingBody: 'routing',
    preloadChunk: loadRoutingPage,
    prefetchData: prefetchRoutingData,
  },
  {
    path: '/api-connections',
    priority: 'high',
    loadingBody: 'directory',
    preloadChunk: loadApiConnectionsPage,
    prefetchData: prefetchApiConnectionsData,
  },
  {
    path: '/api-keys',
    priority: 'high',
    loadingBody: 'directory',
    preloadChunk: loadApiKeysPage,
    prefetchData: prefetchApiKeysData,
  },
  {
    path: '/model-square',
    priority: 'high',
    loadingBody: 'catalog',
    preloadChunk: loadModelSquarePage,
    prefetchData: prefetchModelSquareData,
  },
  {
    path: '/pricing',
    priority: 'high',
    loadingBody: 'table',
    preloadChunk: loadPricingPage,
    prefetchData: prefetchPricingData,
  },
  {
    path: '/logs',
    priority: 'high',
    loadingBody: 'logs',
    preloadChunk: loadLogsPage,
    prefetchData: prefetchLogsData,
  },
  {
    path: '/audit',
    priority: 'high',
    loadingBody: 'directory',
    preloadChunk: loadAuditPage,
    prefetchData: prefetchAuditData,
  },
  {
    path: '/config',
    priority: 'high',
    loadingBody: 'workbench',
    preloadChunk: loadConfigPage,
    prefetchData: prefetchConfigData,
  },
  {
    path: '/omc-settings',
    priority: 'high',
    loadingBody: 'settings',
    preloadChunk: loadOmcSettingsPage,
    prefetchData: prefetchOmcSettingsData,
  },
  {
    path: '/plugins',
    priority: 'high',
    loadingBody: 'plugins',
    preloadChunk: loadPluginsPage,
  },
  {
    path: '/system',
    priority: 'high',
    loadingBody: 'system',
    preloadChunk: loadSystemPage,
    prefetchData: prefetchSystemData,
  },
  {
    path: '/playground',
    priority: 'high',
    loadingBody: 'workspace',
    preloadChunk: loadPlaygroundPage,
    prefetchData: prefetchPlaygroundData,
  },
  {
    path: '/ranking',
    priority: 'high',
    loadingBody: 'ranking',
    preloadChunk: loadRankingPage,
  },
  // Old bookmarks still need the destination chunk during the authenticated cold boot.
  { path: '/ai-providers', priority: 'normal', loadingBody: 'directory', preloadChunk: loadApiConnectionsPage },
  { path: '/auth-files', priority: 'normal', loadingBody: 'fleet', preloadChunk: loadLegacyOAuthManagementRedirect },
  { path: '/oauth', priority: 'normal', loadingBody: 'fleet', preloadChunk: loadLegacyOAuthManagementRedirect },
  { path: '/quota', priority: 'normal', loadingBody: 'fleet', preloadChunk: loadLegacyOAuthManagementRedirect },
  { path: '/agent', priority: 'normal', loadingBody: 'workspace', isTitledByShell: true, preloadChunk: loadAgentPage },
  { path: '/plugins/store', priority: 'normal', loadingBody: 'plugins-store', preloadChunk: loadPluginsPage },
  { path: '/plugins/settings', priority: 'normal', loadingBody: 'plugins-settings', preloadChunk: loadPluginsPage },
  { path: '/plugin-pages/', matchPrefix: true, priority: 'normal', loadingBody: 'frame', preloadChunk: loadPluginPageHost },
  { path: '/authorize/', matchPrefix: true, priority: 'normal', loadingBody: 'authorize', preloadChunk: loadAuthorizePage },
];

export const consoleRouteRegistry = createRouteRegistry(ROUTE_DESCRIPTORS);
bindActiveRouteRegistry(consoleRouteRegistry);

/** Preloads route and sub-panel code chunks without issuing API requests. */
export function preloadRoute(path: string): void {
  void consoleRouteRegistry.preloadChunk(path);
}

/** Preloads route chunks and optional silent SWR telemetry queries on navigation intent. */
export function warmRouteIntent(path: string, context?: RoutePrefetchContext): void {
  consoleRouteRegistry.warmIntent(path, context);
}

/** Resolves the app-internal route path from `window.location.pathname` respecting `basePath`. */
export function currentConsolePathname(): string {
  if (typeof window === 'undefined') return '/dashboard';
  const basePath = (getAppConfig().basePath || '').replace(/\/+$/, '');
  const raw = window.location.pathname || '/';
  if (basePath && (raw === basePath || raw.startsWith(`${basePath}/`))) {
    return raw.slice(basePath.length) || '/';
  }
  return raw;
}

/** Extracts the `/management/trends/quota` filter query string from a `/trends` URL search string. */
export function trendsQuotaParamsFromSearch(search: string): string {
  if (!search) return '';
  const source = new URLSearchParams(search);
  const params = new URLSearchParams();
  for (const key of ['provider', 'auth_index'] as const) {
    const seen = new Set<string>();
    for (const raw of source.getAll(key)) {
      const value = raw.trim();
      if (!value || seen.has(value)) continue;
      seen.add(value);
      params.append(key, value);
    }
  }
  return params.toString();
}

/** Retry policy shared between `/trends` cold-boot prefetch and `TrendsPage` queries. */
export function retryTrendsQuery(count: number, error: unknown): boolean {
  return apiErrorCode(error) !== 'demo_uncaptured' && count < 2;
}

function normalizeConsolePath(pathname: string): string {
  const trimmed = pathname.replace(/\/+$/, '');
  return trimmed || '/';
}

/**
 * Prefetches preference-independent landing-route data on authenticated cold boot so requests
 * start in parallel with `/preferences` instead of waiting for `TimeZoneProvider`, `AppLayout`,
 * and page mount (and before competing analytics queries contend for the single SQLite connection).
 *
 * Intentionally separate from `ROUTE_DESCRIPTORS.prefetchData`, which runs on sidebar hover intent
 * and must never touch upstream CPA endpoints.
 */
export function prefetchLandingRouteData(
  queryClient: QueryClient,
  pathname = currentConsolePathname(),
  search = typeof window !== 'undefined' ? window.location.search : '',
): void {
  if (normalizeConsolePath(pathname) === '/trends') {
    const quotaQuery = trendsQuotaParamsFromSearch(search);
    void queryClient.prefetchQuery({
      queryKey: [...QUERY_KEYS.trendsQuota, quotaQuery],
      queryFn: ({ signal }) => api.getTrendsQuota(quotaQuery, signal),
      staleTime: 30_000,
      retry: retryTrendsQuery,
      meta: { silent: true },
    }).catch(() => undefined);
  }
}

/**
 * Starts downloading `AppLayout` and the landing route's code chunks in parallel with session
 * verification so cold boots eliminate the serial `session -> preferences -> AppLayout -> page -> charts`
 * waterfall without adding static imports to `index.html`.
 */
export function preloadBootChunks(pathname = currentConsolePathname()): void {
  if (pathname.startsWith('/authorize/')) return;
  void loadAppLayout().catch(() => undefined);
  void consoleRouteRegistry.preloadChunk(pathname);
}
