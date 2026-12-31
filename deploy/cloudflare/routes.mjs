/**
 * The request-to-dataset map.
 *
 * The console asks for a window by name - `preset=24h` - while the exported dataset
 * holds closed windows captured on a fixed instant. This module is the translation
 * between them, and it is deliberately explicit: every entry names the console surface
 * it serves, so a read that has no entry is a visible gap rather than a silent 404 on
 * a page somebody is looking at.
 *
 * The dataset itself is imported rather than fetched. It is generated, it is small
 * (around 400 KB) and it is the same for every request, so reading it at start-up of
 * the isolate costs less than any alternative and removes a moving part.
 */
import dataset from './data/responses.json' with { type: 'json' };

export const DATASET = dataset;

/** The instant the dataset's history is anchored to. */
export const REFERENCE_MS = dataset.reference_ms;

/**
 * Fixed-length presets, which the dataset holds as one captured window each.
 */
const PRESETS = new Set(['15m', '1h', '6h', '24h', '7d', '30d', '90d']);

/**
 * The window that starts at the first usage record. Only the dashboard offers it:
 * it reads permanent usage facts, while the key table reads request records.
 */
const ALL_TIME_PRESET = 'all';

/** The preset a request is asking for, defaulting to the console's own default. */
export function presetOf(url) {
  const preset = (url.searchParams.get('preset') ?? '24h').toLowerCase();
  return PRESETS.has(preset) ? preset : '24h';
}

/** The same, for the dashboard routes that also answer the all-time window. */
export function dashboardPresetOf(url) {
  const preset = (url.searchParams.get('preset') ?? '').toLowerCase();
  return preset === ALL_TIME_PRESET ? ALL_TIME_PRESET : presetOf(url);
}

/**
 * The Insights replay windows. The Worker rejects unsupported queries before
 * serving the relative-preset or all-time snapshot selected here.
 */
const INSIGHTS_PRESETS = new Set([
  '24h', '7d', '30d', '90d', 'all',
]);

/** The Insights preset a request is asking for. */
export function insightsPresetOf(url) {
  const preset = (url.searchParams.get('preset') ?? '').trim().toLowerCase();
  return INSIGHTS_PRESETS.has(preset) ? preset : '7d';
}

/** Insights reads are calendar reads, which the Worker moves by whole weeks. */
export const INSIGHTS_PATH_PREFIX = '/api/v1/management/insights/';
export const TRENDS_PATH_PREFIX = '/api/v1/management/trends/';

/**
 * Routes that take no parameter, mapped from their path.
 *
 * A route whose answer does not depend on the query is served from a fixed name, which
 * keeps this table readable and means a request with an unexpected parameter still
 * gets the surface's data rather than a 404.
 */
const FIXED_ROUTES = new Map([
  ['/api/v1/agent/session', 'agent-session'],
  ['/api/v1/agent/mcp', 'agent-mcp'],
  ['/api/v1/agent/runs/active', 'agent-run-active'],
  ['/api/v1/playground/runs/active', 'playground-run-active'],
  ['/api/v1/capabilities', 'capabilities'],
  ['/api/v1/playground/models', 'playground-models'],
  ['/api/v1/resources', 'resources'],
  ['/api/v1/preferences', 'preferences'],
  ['/api/v1/exchange-rates', 'exchange-rates'],
  ['/api/v1/custom-icons', 'custom-icons'],
  ['/api/v1/fonts', 'fonts'],
  ['/api/v1/custom-icons/00000000000000000000000000000001/content', 'custom-icon-content'],
  ['/api/v1/pricing', 'pricing'],
  ['/api/v1/pricing/attention', 'pricing-attention'],
  ['/api/v1/pricing/catalog', 'pricing-catalog'],
  ['/api/v1/management/model-square', 'model-square'],
  ['/api/v1/management/overview', 'overview'],
  [`${TRENDS_PATH_PREFIX}quota`, 'trends-quota'],
  ['/api/v1/management/ranking/status', 'ranking-status'],
  ['/api/v1/management/system', 'system'],
  ['/api/v1/management/system/releases', 'system-releases'],
  ['/api/v1/management/system/repository', 'system-repository'],
  ['/api/v1/management/system/updates', 'system-updates'],
  ['/api/v1/management/system/live', 'system-live'],
  ['/api/v1/events', 'v1-events-live'],
  ['/api/v1/management/state', 'management-state'],
  ['/api/v1/management/system/updater', 'system-updater'],
  ['/api/v1/management/system/maintenance', 'system-maintenance'],
  ['/api/v1/management/system/data-retention', 'system-data-retention'],
  ['/api/v1/management/config', 'config'],
  ['/api/v1/management/config/source', 'config-source'],
  ['/api/v1/management/config/backups', 'config-backups'],
  ['/api/v1/management/providers', 'providers'],
  ['/api/v1/management/providers/balances', 'provider-balances'],
  ['/api/v1/management/identity-directory', 'identity-directory'],
  ['/api/v1/management/routing', 'routing'],
  ['/api/v1/management/routing/models', 'routing-models'],
  ['/api/v1/management/api-keys', 'api-keys'],
  ['/api/v1/management/client-key-aliases', 'client-key-aliases'],
  ['/api/v1/management/plugins', 'plugins'],
  ['/api/v1/management/plugins/settings', 'plugins-settings'],
  ['/api/v1/management/plugin-store', 'plugin-store'],
  ['/api/v1/management/auth-files', 'auth-files'],
  ['/api/v1/management/auth-files/model-aliases', 'auth-files-model-aliases'],
  ['/api/v1/management/auth-files/excluded-models', 'auth-files-excluded-models'],
  ['/api/v1/management/auth-files/request-scoped-errors', 'auth-files-request-scoped-errors'],
  ['/api/v1/management/oauth/providers', 'oauth-providers'],
  ['/api/v1/management/quota', 'quota'],
  ['/api/v1/management/quota/ledger', 'quota-ledger'],
  ['/api/v1/management/quota/warmup/settings', 'warmup-settings'],
  ['/api/v1/management/logs/status', 'logs-status'],
  ['/api/v1/management/service-logs', 'service-logs'],
  ['/api/v1/management/request-error-logs', 'request-error-logs'],
  ['/api/v1/management/audit/events', 'audit-events'],
  ['/api/v1/management/audit/summary', 'audit-summary'],
  ['/api/v1/management/audit/export', 'audit-export'],
  ['/api/v1/usage/ingest-status', 'usage-ingest-status'],
  ['/api/v1/usage/facets', 'usage-facets'],
  ['/api/v1/usage/events', 'usage-events'],
  ['/api/v1/usage/live', 'usage-live'],
  ['/api/v1/usage/routing', 'usage-routing'],
  // The session endpoint sits under `/api/auth`, NOT under `/api/v1`: the console
  // builds it from its own auth root. Getting this wrong left every page on the login
  // card, because the console never learns it is signed in and renders the sign-in
  // view instead of the console - which is exactly the failure mode a missing session
  // has.
  ['/api/auth/session', 'session'],
  // The health check, which the console's header reads for `cpa_connected` to decide
  // whether it reports the gateway as reachable. It was answered by a hardcoded response
  // in the Worker first, which is why it went missing here: the hand-written answer hid
  // the fact that this table had no entry for it, and the header then read a body without
  // the field it needed.
  ['/api/healthz', 'healthz'],
  ['/api/events', 'events-live'],
]);

/**
 * Routes whose answer depends on which window the console is showing.
 *
 * They are checked before the fixed table because their paths are distinct, and the
 * name they produce carries the preset: `dashboard-7d` is a different captured window
 * from `dashboard-24h`, not the same response relabelled.
 */
const PRESET_ROUTES = new Map([
  ['/api/v1/management/providers', (url) => (url.searchParams.get('include_keys') === 'true' ? 'providers-with-keys' : 'providers')],
  ['/api/v1/management/api-keys', (url) => (url.searchParams.get('include_keys') === 'true' ? 'api-keys-with-keys' : 'api-keys')],
  ['/api/v1/management/dashboard', (url) => `dashboard-${dashboardPresetOf(url)}`],
  ['/api/v1/management/dashboard/tail', (url) => `dashboard-tail-${dashboardPresetOf(url)}`],
  ['/api/v1/management/dashboard/providers', (url) => `dashboard-providers-${dashboardPresetOf(url)}`],
  ['/api/v1/management/client-key-usage', (url) => `client-key-usage-${presetOf(url)}`],
]);

/** A request record's detail, for whichever record the console opened. */
const REQUEST_EVENT_DETAIL = '/api/v1/usage/events/{id}';

/** One installed plugin's settings document. */
const PLUGIN_CONFIG = '/api/v1/management/plugins/{id}/config';

/** One quota window's capacity details. */
const QUOTA_CAPACITY = '/api/v1/management/quota/{authIndex}/capacity';

/** One credential's subscription billing-cycle usage totals. */
const QUOTA_SUBSCRIPTION_CYCLE = '/api/v1/management/quota/{authIndex}/subscription-cycle';

/** One model's price editor read. */
const PRICING_MODEL = '/api/v1/pricing/models/{model}';

/** Routes that take a parameter the console chooses, with the value it sends. */
const PARAMETERISED_ROUTES = [
  // The heatmap answers in the viewer's own zone, so the timezone is part of the ask.
  // The dataset holds a UTC and a non-UTC capture; anything else is answered from UTC,
  // which is the same calendar for most viewers and never wrong about the totals.
  {
    path: '/api/v1/management/dashboard/token-heatmap',
    resolve: (url) =>
      (url.searchParams.get('tz') ?? 'UTC').toUpperCase() === 'UTC'
        ? 'dashboard-token-heatmap-utc'
        : 'dashboard-token-heatmap-kuala-lumpur',
  },
  { path: '/api/v1/management/insights/cube', resolve: (url) => `insights-cube-${insightsPresetOf(url)}` },
  { path: '/api/v1/management/insights/rhythm', resolve: (url) => `insights-rhythm-${insightsPresetOf(url)}` },
  { path: '/api/v1/management/insights/clients', resolve: (url) => `insights-clients-${insightsPresetOf(url)}` },
  { path: `${TRENDS_PATH_PREFIX}usage`, resolve: (url) => trendsResponseName(url, 'usage') },
  { path: `${TRENDS_PATH_PREFIX}telemetry`, resolve: (url) => trendsResponseName(url, 'telemetry') },
  {
    path: '/api/v1/management/ranking/leaderboard',
    resolve: (url) => {
      const board = (url.searchParams.get('board') ?? 'usage').toLowerCase();
      const period = (url.searchParams.get('period') ?? 'today').toLowerCase();
      const name = `ranking-leaderboard-${board}-${period}`;
      return Object.hasOwn(dataset.responses, name) ? name : 'ranking-leaderboard-usage-today';
    },
  },
  {
    path: '/api/v1/management/ranking/preview',
    resolve: (url) => ((url.searchParams.get('day') ?? '').toLowerCase() === 'yesterday' ? 'ranking-preview-yesterday' : 'ranking-preview-today'),
  },
  {
    path: '/api/v1/management/ranking/avatars/{id}',
    pattern: /^\/api\/v1\/management\/ranking\/avatars\/(\d+)$/,
    resolve: (url) => {
      const id = url.pathname.split('/').at(-1);
      const name = `ranking-avatar-${id}`;
      return Object.hasOwn(dataset.responses, name) ? name : 'ranking-avatar-1';
    },
  },
  {
    path: '/api/v1/management/dashboard/models',
    resolve: (url) => {
      const preset = dashboardPresetOf(url);
      // The console omits the parameter for the model view, which is also the server's default.
      const requested = url.searchParams.get('group_by');
      const grouping = requested === 'call' || requested === 'client' ? requested : 'model';
      return `dashboard-models-${grouping}-${preset}`;
    },
  },
  // One credential's model list. The dataset captured the console's own picker, and
  // the answer is the same for every credential because the fixture lists one model
  // set per provider family.
  { path: '/api/v1/management/auth-files/models', resolve: () => 'auth-files-models' },
  // One provider's model catalog, for the model rule editors. A provider the dataset
  // holds no catalog for answers as CPA does for one it keeps none for.
  {
    path: '/api/v1/management/auth-files/provider-models',
    resolve: (url) => {
      const name = `auth-files-provider-models-${(url.searchParams.get('provider') ?? '').toLowerCase()}`;
      return Object.hasOwn(dataset.responses, name) ? name : 'auth-files-provider-models-none';
    },
  },
  { path: '/api/v1/management/oauth/status', resolve: () => 'oauth-status' },
  { path: '/api/v1/management/logs', resolve: () => 'logs' },
  { path: '/api/v1/management/quota/auth-codex-01', resolve: () => 'quota-codex' },
  // One window's capacity details, captured for the windows the dataset estimates. Another
  // window has no answer rather than a different window's history.
  {
    path: QUOTA_CAPACITY,
    pattern: /^\/api\/v1\/management\/quota\/[A-Za-z0-9._-]+\/capacity$/,
    resolve: (url) => {
      const name = `quota-capacity-${url.pathname.split('/').at(-2)}-${url.searchParams.get('window') ?? ''}`;
      return Object.hasOwn(dataset.responses, name) ? name : undefined;
    },
  },
  // One credential's subscription billing-cycle consumption, captured for each standard demo
  // credential so switching to the Subscription cycle tab works on the static demo Worker too.
  {
    path: QUOTA_SUBSCRIPTION_CYCLE,
    pattern: /^\/api\/v1\/management\/quota\/[A-Za-z0-9._-]+\/subscription-cycle$/,
    resolve: (url) => {
      const name = `quota-subscription-cycle-${url.pathname.split('/').at(-2)}`;
      return Object.hasOwn(dataset.responses, name) ? name : undefined;
    },
  },
  // One installed plugin's settings document, captured per fixture plugin. A plugin the
  // dataset does not hold has no answer rather than another plugin's settings.
  {
    path: PLUGIN_CONFIG,
    pattern: /^\/api\/v1\/management\/plugins\/[A-Za-z0-9._-]+\/config$/,
    resolve: (url) => {
      const name = `plugin-config-${url.pathname.split('/').at(-2)}`;
      return Object.hasOwn(dataset.responses, name) ? name : undefined;
    },
  },
  // One model's editor read, captured per model the price book lists. The name arrives
  // encoded, because a model name can contain "/"; a model the dataset does not hold has no
  // answer rather than another model's price history.
  {
    path: PRICING_MODEL,
    pattern: /^\/api\/v1\/pricing\/models\/[^/]+$/,
    resolve: (url) => {
      let model;
      try {
        model = decodeURIComponent(url.pathname.split('/').at(-1));
      } catch {
        return undefined;
      }
      const name = `pricing-model-${model}`;
      return Object.hasOwn(dataset.responses, name) ? name : undefined;
    },
  },
  // Any request record the list shows. The dataset holds one capture, and the detail it
  // contains is shaped the same for every record, so answering the one capture for any id
  // is what keeps a visitor's click working: keyed to the captured id alone, every other
  // row answered "the demonstration does not answer /api/v1/usage/events/…" - an English
  // sentence about a route, shown to a visitor who clicked a request.
  { path: REQUEST_EVENT_DETAIL, pattern: /^\/api\/v1\/usage\/events\/(\d+)$/, resolve: () => 'usage-event-detail' },
];

function trendsResponseName(url, view) {
  const group = url.searchParams.get('group_by') || 'model';
  return `trends-${view}-${group === 'model' ? '' : `${group}-`}${insightsPresetOf(url)}`;
}

/**
 * The dataset entry that answers a request, or undefined when nothing does.
 *
 * The query is read for the parameters that actually select a response - the preset,
 * the grouping and the timezone - and ignored otherwise, because the console sends
 * filters that the captured windows already account for.
 */
export function responseNameFor(request) {
  const url = new URL(request.url);
  const path = url.pathname;

  const byPreset = PRESET_ROUTES.get(path);
  if (byPreset) return byPreset(url);

  const parameterised = PARAMETERISED_ROUTES.find((route) =>
    route.pattern ? route.pattern.test(path) : route.path === path,
  );
  if (parameterised) return parameterised.resolve(url);

  return FIXED_ROUTES.get(path);
}
