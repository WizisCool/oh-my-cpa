import { api } from '../../../shared/api/client';
import { defineSwrQuery } from '../../../shared/performance/swrContract';
import type { DashboardResponse, DashboardTailResponse } from '../../../shared/types/dashboard';
import {
  DASHBOARD_MODELS_QUERY_KEY,
  DASHBOARD_MODELS_REFRESH_MS,
  type DashboardModelsResponse,
} from '../../../shared/types/dashboardModels';
import type { DashboardTokenHeatmap } from '../../../shared/types/tokenHeatmap';
import type { ManagementOverview } from '../../../shared/types/management';

export const TOKEN_HEATMAP_QUERY_KEY = 'dashboard-token-heatmap';

export const dashboardWindowSwr = defineSwrQuery<string, DashboardResponse>({
  scope: 'dashboard',
  tags: ['usage', 'dashboard'],
  staleTime: 60_000,
  key: (query) => ['dashboard', query] as const,
  fetcher: (query) => api.getDashboard(query),
});

/**
 * Keyed strictly by `['dashboard-tail', query]` (never by ephemeral component `revision`),
 * so live SSE updates patch in place without proliferating QueryCache entries and route
 * remounts retain the freshest tail snapshot instead of rolling figures back to the base read.
 */
export const dashboardTailSwr = defineSwrQuery<string, DashboardTailResponse>({
  scope: 'dashboard-tail',
  tags: ['usage', 'dashboard'],
  staleTime: 30_000,
  placeholderStrategy: 'sameScope',
  silent: true,
  key: (query) => ['dashboard-tail', query] as const,
  fetcher: (query) => api.getDashboardTail(query),
});

export const dashboardModelsSwr = defineSwrQuery<string, DashboardModelsResponse>({
  scope: DASHBOARD_MODELS_QUERY_KEY,
  tags: ['usage', 'dashboard'],
  staleTime: DASHBOARD_MODELS_REFRESH_MS / 2,
  silent: true,
  key: (modelsQuery) => [DASHBOARD_MODELS_QUERY_KEY, modelsQuery] as const,
  fetcher: (modelsQuery) => api.getDashboardModels(modelsQuery),
});

export const dashboardHeatmapSwr = defineSwrQuery<string, DashboardTokenHeatmap>({
  scope: TOKEN_HEATMAP_QUERY_KEY,
  tags: ['usage', 'dashboard'],
  // Keep quick route returns (<30s) at 0ms cache while ensuring parked off-screen revisits
  // revalidate fresh daily totals on activation instead of waiting for the 5-minute poll.
  staleTime: 30_000,
  gcTime: 10 * 60_000,
  silent: true,
  key: (timezone) => [TOKEN_HEATMAP_QUERY_KEY, timezone] as const,
  fetcher: (timezone) => api.getTokenHeatmap(timezone),
});

export const managementOverviewSwr = defineSwrQuery<void, ManagementOverview>({
  scope: 'management-overview',
  tags: ['dashboard'],
  staleTime: 60_000,
  silent: true,
  key: () => ['management-overview'] as const,
  fetcher: () => api.getManagementOverview(),
});
