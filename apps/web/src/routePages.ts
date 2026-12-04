import React from 'react';
import { createNamedLoader, lazyRoute } from './shared/utils/routeLoader';

export const loadAppLayout = createNamedLoader(() => import('./shared/components/common/AppLayout'), 'AppLayout');
export const AppLayout = lazyRoute(loadAppLayout);

export const loadUsageEventsPage = createNamedLoader(() => import('./features/usage/UsageEventsPage'), 'UsageEventsPage');
export const UsageEventsPage = lazyRoute(loadUsageEventsPage);

export const loadPricingPage = createNamedLoader(() => import('./features/pricing/PricingPage'), 'PricingPage');
export const PricingPage = lazyRoute(loadPricingPage);

export const loadApiConnectionsPage = createNamedLoader(() => import('./features/apiConnections/ApiConnectionsPage'), 'ApiConnectionsPage');
export const ApiConnectionsPage = lazyRoute(loadApiConnectionsPage);

export const loadRoutingPage = createNamedLoader(() => import('./features/routing/RoutingPage'), 'RoutingPage');
export const RoutingPage = lazyRoute(loadRoutingPage);

export const loadApiKeysPage = createNamedLoader(() => import('./features/keys/ApiKeysPage'), 'ApiKeysPage');
export const ApiKeysPage = lazyRoute(loadApiKeysPage);

export const loadDashboardPage = createNamedLoader(() => import('./features/dashboard/DashboardPage'), 'DashboardPage');
export const DashboardPage = lazyRoute(loadDashboardPage);

export const loadInsightsPage = createNamedLoader(() => import('./features/insights/InsightsPage'), 'InsightsPage');
export const InsightsPage = lazyRoute(loadInsightsPage);

export const loadTrendsPage = createNamedLoader(() => import('./features/trends/TrendsPage'), 'TrendsPage');
export const TrendsPage = lazyRoute(loadTrendsPage);

export const loadRankingPage = createNamedLoader(() => import('./features/ranking/RankingPage'), 'RankingPage');
export const RankingPage = lazyRoute(loadRankingPage);

export const loadAgentPage = createNamedLoader(() => import('./features/agent/AgentPage'), 'AgentPage');
export const AgentPage = lazyRoute(loadAgentPage);

export const loadAuthorizePage = createNamedLoader(() => import('./features/agent/AuthorizePage'), 'AuthorizePage');
export const AuthorizePage = lazyRoute(loadAuthorizePage);

export const loadPlaygroundPage = createNamedLoader(() => import('./features/playground/PlaygroundPage'), 'PlaygroundPage');
export const PlaygroundPage = lazyRoute(loadPlaygroundPage);

export const loadModelSquarePage = createNamedLoader(() => import('./features/modelSquare/ModelSquarePage'), 'ModelSquarePage');
export const ModelSquarePage = lazyRoute(loadModelSquarePage);

export const loadLogsPage = createNamedLoader(() => import('./features/logs/LogsPage'), 'LogsPage');
export const LogsPage = lazyRoute(loadLogsPage);

export const loadAuditPage = createNamedLoader(() => import('./features/audit/AuditPage'), 'AuditPage');
export const AuditPage = lazyRoute(loadAuditPage);

export const loadConfigPage = createNamedLoader(() => import('./features/config/ConfigPage'), 'ConfigPage');
export const ConfigPage = lazyRoute(loadConfigPage);

export const loadOAuthManagementPage = createNamedLoader(() => import('./features/oauth/OAuthManagementPage'), 'OAuthManagementPage');
export const OAuthManagementPage = lazyRoute(loadOAuthManagementPage);

export const loadLegacyOAuthManagementRedirect = createNamedLoader(() => import('./features/oauth/LegacyOAuthManagementRedirect'), 'LegacyOAuthManagementRedirect');
// A redirect draws nothing while it downloads, so it needs no early render.
export const LegacyOAuthManagementRedirect = React.lazy(loadLegacyOAuthManagementRedirect);

export const loadSystemPage = createNamedLoader(() => import('./features/system/SystemPage'), 'SystemPage');
export const SystemPage = lazyRoute(loadSystemPage);

export const loadPluginPageHost = createNamedLoader(() => import('./features/plugins/PluginPageHost'), 'PluginPageHost');
export const PluginPageHost = lazyRoute(loadPluginPageHost);

export const loadPluginsPage = createNamedLoader(() => import('./features/plugins/PluginsPage'), 'PluginsPage');
export const PluginsPage = lazyRoute(loadPluginsPage);

export const loadOmcSettingsPage = createNamedLoader(() => import('./features/settings/OmcSettingsPage'), 'OmcSettingsPage');
export const OmcSettingsPage = lazyRoute(loadOmcSettingsPage);
