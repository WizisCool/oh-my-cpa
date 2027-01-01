import type { BackupAuthorization, BackupArchive, BackupAutomation, BackupAutomationInput, DatabaseBackupJob, DatabaseBackupsResponse } from '../types/databaseBackup';
import { registerTestResetter } from '../utils/testReset';
import { markResponseNoStore } from './queryPersistence';
import type {
  RoutingBoard,
  RoutingModels,
  RoutingOutcome,
  RoutingPlanRequest,
  SessionAffinityReleaseResponse,
  SessionAffinityReleaseSelector,
} from '../types/routing';
import type { ExchangeRates } from '../types/currencyDisplay';
import type { OutboundProxyInput, OutboundProxySettings } from '../types/outboundProxy';
import type { GitHubTokenInput, GitHubTokenStatus, GitHubTokenTestResult } from '../types/githubToken';
import type { InsightsClientsResponse, InsightsCubeResponse, InsightsRhythmResponse } from '../types/insights';
import type { TrendsQuotaResponse, TrendsTelemetryResponse, TrendsUsageResponse } from '../types/trends';
import type {
  RankingBoard,
  RankingCompleteOutcome,
  RankingLeaderboardResponse,
  RankingPeriod,
  RankingPreviewSnapshot,
  RankingStatus,
  RankingSyncResult,
} from '../types/ranking';
import type { WarmupRunResponse, WarmupStateView, WarmupTaskInput } from '../types/warmup';
import type { ModelCatalogRefreshRequest, ModelCatalogRefreshResult, ModelSquareDirectory } from '../types/modelSquare';
import type { CustomIcon } from '../types/customIcons';
import type { IdentityDirectoryResponse } from '../types/identityDirectory';
import type { InstalledFont } from '../types/fonts';
import type { SafeProjectedStateSnapshot, StateEnvelope } from './stateLive';
import { getAppConfig } from '../types/config';
import { readSSE } from '../../features/agent/conversation/sse';
import { isDemoMode } from '../types/demoMode';
import {
  DiscoveredResource,
  DiscoveryResult,
  HealthStatus,
  ResourceOverridePayload,
} from '../types/resource';
import { ManagementOverview } from '../types/management';
import {
  ManagementAuthFilesResponse,
  ManagementAuthFileMutationResponse,
  ManagementAuthFileModel,
  ManagementAuthFileSafeFields,
  VertexImportResult,
} from '../types/managementAuthFile';
import {
  ManagementOAuthExcludedModelsMutationResponse,
  ManagementOAuthExcludedModelsResponse,
  ManagementOAuthModelAlias,
  ManagementOAuthModelAliasesResponse,
  ManagementOAuthModelAliasMutationResponse,
  ManagementOAuthProviderModelsResponse,
  ManagementOAuthRequestScopedErrorsMutationResponse,
  ManagementOAuthRequestScopedErrorsResponse,
} from '../types/managementOAuthModelAlias';
import { DashboardResponse, DashboardTailResponse, DashboardWindow, type WindowCredentialTraffic, type WindowProviderTraffic } from '../types/dashboard';
import { DashboardTokenHeatmap } from '../types/tokenHeatmap';
import { DashboardModelsResponse } from '../types/dashboardModels';
import { ErrorLogFile, type ServiceLogPage } from '../types/logs';
import { AUDIT_PAGE_SIZE, auditSearchParams, type AuditBucket, type AuditEvent, type AuditFilters, type AuditPage } from '../types/audit';
import {
  ConfigBackup,
  ConfigBackupList,
  ConfigBackupSettings,
  ConfigChange,
  ConfigPatchResponse,
  ConfigScalarsResponse,
  ConfigSourceResponse,
  ConfigSourceSaveResponse,
} from '../types/configManagement';
import { ClientAPIKeyItem, ClientKeyUsageItem, ProviderErrorRule, ProviderItem, SaveProviderPayload } from '../types/providers';
import { GatewayModelItem } from '../types/gatewayModels';
import { OAuthProviderItem, StartOAuthResponse, OAuthStatusResponse, OAuthCallbackResponse, OAuthCancelResponse, SIWCBindingStart, SIWCBindingStatus } from '../types/oauth';
import {
  QuotaOverviewResponse,
  CredentialQuotaDetailResponse,
  QuotaItem,
  QuotaCapacityHistory,
  QuotaSubscriptionCycleHistory,
  QuotaLedgerFleetResponse,
} from '../types/quota';
import {
  SystemInfoResponse,
  SystemReleasesResponse,
  SystemRepositoryResponse,
  SystemUpdatesResponse,
  SystemProductVersion,
  SystemMaintenanceResponse,
  SystemUpdaterResponse,
  ReleaseProduct,
  DataRetentionResponse,
} from '../types/system';
import {
  formatPluginScopedRoutePath,
  isValidPluginId,
  normalizePluginRouteSubpath,
  PLUGIN_LEGACY_MANAGEMENT_PREFIX,
  PLUGIN_OWNER_HEADER,
  pluginScopedRouteHeaders,
  type PluginConfigResponse,
  type PluginDeleteResponse,
  type PluginInstallResponse,
  type PluginItem,
  type PluginManagementRouteMethod,
  type PluginModelRefreshResult,
  type PluginSettings,
  type PluginSettingsUpdate,
  type PluginsResponse,
  type PluginStoreResponse,
} from '../types/plugin';
import type {
  PricingAttention,
  PricingChannel,
  PricingModelDetail,
  PricingModelUpdate,
  PricingResponse,
  PricingSyncScheduleResponse,
  ModelPrice,
  UpstreamModel,
} from '../types/pricing';


/** DEFAULT_LOG_PAGE is the page size a fresh tail read asks for. */
export const DEFAULT_LOG_PAGE = 2000;

export interface LogsResponse {
  lines: string[];
  latest_after: number;
  next_cursor: string;
  cursor_reset: boolean;
  limit: number;
}

export interface LogsStatus {
  logging_to_file: boolean;
  request_log: boolean;
}
import type { UsageRoutingResponse } from '../types/usageRouting';
import { UsageEventPage, UsageEventDetail, UsageFacetsResponse, parseUsageIngestRefresh, type UsageIngestRefresh } from '../types/usageEvents';

/** A batch quota refresh stream that ended before the server's closing frame; the caller names it in the reader's language. */
export class QuotaRefreshStreamCut extends Error {
  constructor() {
    super('quota refresh stream ended before done');
    this.name = 'QuotaRefreshStreamCut';
  }
}

export class ApiError extends Error {
  status: number;
  data: unknown;
  /**
   * True when the server refused the call because the deployment is the public
   * demonstration. A caller distinguishes it from a permission error or from a
   * failure, because the honest answer to the operator is "the demo does not do
   * this" rather than "your request was denied".
   */
  demoBlocked: boolean;

  constructor(message: string, status: number, data?: unknown, demoBlocked = false) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.data = data;
    this.demoBlocked = demoBlocked;
  }
}

type UnauthorizedHandler = () => void;
let unauthorizedHandler: UnauthorizedHandler | undefined;

export function setUnauthorizedHandler(handler: UnauthorizedHandler | undefined): void {
  unauthorizedHandler = handler;
}

/**
 * A successful write on a demo deployment is kept in memory and lost when the
 * instance is replaced, so the console has to say so. The handler is how the API
 * layer reports it without knowing that a message API exists.
 */
type DemoEventHandler = () => void;
let demoNoticeHandler: DemoEventHandler | undefined;

export function setDemoNoticeHandler(handler: DemoEventHandler | undefined): void {
  demoNoticeHandler = handler;
}

/**
 * The sentence a refused call carries, in the reader's own language.
 *
 * The server answers a refusal with English prose meant for a log and a CLI
 * ("demo mode - uploading a credential is disabled"). Echoing that into the console
 * put a second message beside the demo's own localized notice, so one refusal read as
 * two different failures in two languages. The refusal is therefore reported once, by
 * the notice, and the message a caller may still surface is the console's copy for it.
 */
type DemoRefusalLabel = string;
let demoRefusalLabel: DemoRefusalLabel | undefined;

export function setDemoRefusalLabel(label: DemoRefusalLabel | undefined): void {
  demoRefusalLabel = label;
}

function apiRoot(): string {
  const { apiBaseUrl } = getAppConfig();
  return apiBaseUrl.replace(/\/api\/v1\/?$/, '') || '';
}

function authUrl(path: string): string {
  return `${apiRoot()}/api/auth${path}`;
}

/**
 * The code the server puts on a refusal in demo mode. Declared here rather than read
 * from a header so the two sides cannot drift: the header says the same thing for a
 * caller that never parses a body.
 */
export const DEMO_REFUSED_CODE = 'demo_operation_refused';

async function readError(response: Response): Promise<{ data: unknown; message: string; demoBlocked: boolean }> {
  // Either signal is enough. The header survives a body that a proxy rewrote, and the
  // code survives a proxy that drops headers - and the code is the one the rest of the
  // facade already branches on, so a refusal is not a special case for a caller.
  const headerBlocked = response.headers.get('X-OMCPA-Demo-Blocked') !== null;
  let errorData: unknown = null;
  let message = `Request failed [HTTP ${response.status}]`;
  let codeBlocked = false;
  try {
    errorData = await response.json();
    if (typeof errorData === 'object' && errorData !== null) {
      const errorObj = errorData as Record<string, unknown>;
      if (typeof errorObj.message === 'string') {
        message = errorObj.message;
      } else if (typeof errorObj.error === 'string') {
        message = errorObj.error;
      }
      codeBlocked = errorObj.code === DEMO_REFUSED_CODE;
    }
  } catch {
    const text = await response.text().catch(() => '');
    if (text) message += `: ${text.slice(0, 100)}`;
  }
  const demoBlocked = headerBlocked || codeBlocked;
  return {
    data: errorData,
    message: demoBlocked && demoRefusalLabel ? demoRefusalLabel : message,
    demoBlocked,
  };
}

/**
 * apiErrorCode reads the machine-readable code off a failed facade call.
 *
 * The facade distinguishes "CPA cannot do this" from "CPA refused this" from
 * "CPA is unreachable", and the UI has to answer each differently: an offer to
 * flip a switch, a retry, or a connection state. Matching on the message text
 * would tie the whole page to English prose.
 */
export function apiErrorCode(err: unknown): string {
  if (err instanceof ApiError && err.data && typeof err.data === 'object') {
    const code = (err.data as { code?: unknown }).code;
    if (typeof code === 'string') return code;
  }
  return '';
}

/**
 * The sentence a failure carries, for a toast or an alert.
 *
 * An `ApiError`'s message is already the server's own (or the console's localized demo refusal),
 * and any other `Error` is a transport failure whose message is the useful part - `String(error)`
 * would prefix it with "Error: ", which is noise in a reading language that is not English.
 */
export function describeError(err: unknown): string {
  if (err instanceof Error) return err.message;
  return err === undefined || err === null ? '' : String(err);
}

/**
 * isAbortError distinguishes a request this console cancelled from a request that
 * failed. An aborted fetch rejects like a transport failure, so without this the
 * two are indistinguishable and a deliberate cancellation would be retried.
 */
export function isAbortError(err: unknown): boolean {
  return err instanceof DOMException && err.name === 'AbortError';
}

/**
 * isRetryableWriteFailure decides whether repeating a write could plausibly
 * succeed, which is a different question from whether its HTTP status looks
 * temporary.
 *
 * The facade maps several permanent CPA refusals onto 502 - a rejected body, a
 * failed management authentication, an endpoint CPA does not implement - so
 * status alone would classify them as transient. Those codes are named here
 * explicitly: retrying a refused write only repeats the refusal after making the
 * operator wait, and for a write with side effects that wait is the whole cost.
 */
export function isRetryableWriteFailure(err: unknown): boolean {
  if (isAbortError(err)) return false;
  if (!(err instanceof ApiError)) return false;
  switch (apiErrorCode(err)) {
    // The console is busy with another write and wrote nothing, so repeating the
    // request is the documented remedy rather than a gamble.
    case 'write_busy':
      return true;
    // Permanent refusals and missing capabilities, whatever status carried them.
    case 'cpa_rejected_request':
    case 'cpa_authentication_failed':
    case 'capability_missing':
    case 'cpa_v8_required':
    case 'cpa_management_disabled':
    case 'verification_not_applied':
      return false;
    default:
      break;
  }
  // Transport failures carry status 0. 502 without a named code is an upstream
  // failure whose cause the facade could not classify; the remaining statuses are
  // the standard temporary ones.
  return err.status === 0 || err.status === 502 || err.status === 503 || err.status === 504;
}

async function downloadBlob(url: string): Promise<Blob> {
  let response: Response;
  try {
    if (isDemoMode()) {
      const { interceptDemoRequest } = await import('../../features/demo/sandbox');
      const urlObj = new URL(url, window.location.origin);
      const { apiBaseUrl } = getAppConfig();
      const relativePath = urlObj.pathname.startsWith(apiBaseUrl)
        ? urlObj.pathname.slice(apiBaseUrl.length) || '/'
        : urlObj.pathname;
      const intercepted = await interceptDemoRequest(
        `${relativePath.startsWith('/') ? relativePath : `/${relativePath}`}${urlObj.search}`,
        { method: 'GET' },
        (p, o) => fetch(p.startsWith('/api') ? p : `${apiBaseUrl}${p}`, { ...o, credentials: 'same-origin' }),
      );
      if (intercepted) {
        if (!intercepted.ok) {
          const error = await readError(intercepted);
          throw new ApiError(error.message, intercepted.status, error.data, error.demoBlocked);
        }
        return intercepted.blob();
      }
    }
    response = await fetch(url, {
      method: 'GET',
      credentials: 'same-origin',
      headers: { Accept: 'application/json, text/plain, application/octet-stream' },
    });
  } catch (err: unknown) {
    if (err instanceof ApiError) throw err;
    const errorMsg = err instanceof Error ? err.message : String(err);
    throw new ApiError(`Network request failed (${errorMsg}); check that the backend is running`, 0);
  }
  if (!response.ok) {
    const error = await readError(response);
    if (response.status === 401) unauthorizedHandler?.();
    throw new ApiError(error.message, response.status, error.data, error.demoBlocked);
  }
  return response.blob();
}

/** The largest preference body sent with `keepalive`; see `api.putPreference`. */
const KEEPALIVE_PREFERENCE_BYTES = 8 * 1024;

const PROVIDER_LAYOUT_REVISION_HEADER = 'X-OMC-Provider-Layout-Revision';
const PARTIAL_PREFERENCE_RECONCILE = Symbol('partial-preference-reconcile');
export const PARTIAL_PREFERENCE_RECONCILE_OPT = { [PARTIAL_PREFERENCE_RECONCILE]: true } as const;
const POSITIONAL_PROVIDER_OVERLAY_KEYS = new Set([
  'provider_names',
  'provider_websites',
  'provider_test_models',
  'provider_balance_keys',
  'provider_balance_pins',
  'provider_icons',
  'provider_order',
  'routing_card_order',
  'dashboard_provider_order',
]);
const knownProviderLayoutRevisions = new Map<string, string>();
const responseProviderLayoutRevisions = new WeakMap<object, string | undefined>();

export function hasPreferencesResponseLayoutRevision(preferences: Record<string, unknown>): boolean {
  return responseProviderLayoutRevisions.has(preferences);
}

export function getPreferencesResponseLayoutRevision(preferences: Record<string, unknown>): string | undefined {
  return responseProviderLayoutRevisions.get(preferences);
}

export function recordProviderLayoutRevision(keys: Iterable<string> | 'all', revision: string | undefined): void {
  const normalized = revision?.trim() || undefined;
  const targets = keys === 'all' ? POSITIONAL_PROVIDER_OVERLAY_KEYS : keys;
  for (const key of targets) {
    if (!POSITIONAL_PROVIDER_OVERLAY_KEYS.has(key)) continue;
    if (normalized) {
      knownProviderLayoutRevisions.set(key, normalized);
    } else {
      knownProviderLayoutRevisions.delete(key);
    }
  }
}

// Ambient low-priority flag for speculative background/hover/idle prefetches so they pass
// Fetch API `priority: 'low'` without competing against user-initiated requests.
let lowPriorityFetchDepth = 0;

export function runWithLowFetchPriority<T>(fn: () => T): T {
  lowPriorityFetchDepth += 1;
  try {
    return fn();
  } finally {
    lowPriorityFetchDepth -= 1;
  }
}

export function registerBootstrapPreferences(
  data: { preferences?: Record<string, unknown>; time_zone?: { server_timezone?: string } },
  layoutRevision?: string,
): Record<string, unknown> {
  const rev = layoutRevision?.trim() || undefined;
  const result: Record<string, unknown> = {
    ...data.preferences,
    omc_server_timezone: data.time_zone?.server_timezone ?? 'UTC',
  };
  responseProviderLayoutRevisions.set(result, rev);
  recordProviderLayoutRevision('all', rev);
  return result;
}

export async function requestResponse(
  path: string,
  options: RequestInit = {},
  behavior?: { handleUnauthorized?: boolean },
): Promise<Response> {
  const { apiBaseUrl } = getAppConfig();
  const cleanPath = path.startsWith('/') ? path : `/${path}`;
  const authBaseUrl = `${apiRoot()}/api/auth`;
  const resolveUrl = (candidatePath: string) =>
    candidatePath.startsWith(apiBaseUrl) || candidatePath.startsWith(authBaseUrl)
      ? candidatePath
      : `${apiBaseUrl}${candidatePath}`;
  const url = resolveUrl(cleanPath);
  const effectivePriority = lowPriorityFetchDepth > 0 && !('priority' in options) ? 'low' : undefined;

  const rawFetch = async (targetPath: string, targetOptions: RequestInit = {}): Promise<Response> => {
    const normalized = targetPath.startsWith('/') ? targetPath : `/${targetPath}`;
    const targetUrl = resolveUrl(normalized);
    const targetHeaders: Record<string, string> = {
      Accept: 'application/json',
      ...(targetOptions.headers as Record<string, string> || {}),
    };
    if (targetOptions.body && typeof targetOptions.body === 'string' && !targetHeaders['Content-Type']) {
      targetHeaders['Content-Type'] = 'application/json';
    }
    const fetchInit: RequestInit & { priority?: 'high' | 'low' | 'auto' } = {
      ...targetOptions,
      credentials: 'same-origin',
      headers: targetHeaders,
      ...(effectivePriority ? { priority: effectivePriority } : {}),
    };
    return fetch(targetUrl, fetchInit);
  };

  let response: Response;
  const method = (options.method ?? 'GET').toUpperCase();
  try {
    if (isDemoMode() && !url.startsWith(authBaseUrl)) {
      const { interceptDemoRequest } = await import('../../features/demo/sandbox');
      const intercepted = await interceptDemoRequest(cleanPath, options, rawFetch);
      if (intercepted) {
        response = intercepted;
      } else if (method === 'GET' || method === 'HEAD') {
        response = await rawFetch(cleanPath, options);
      } else {
        response = new Response(
          JSON.stringify({
            code: 'demo_operation_refused',
            error: 'this operation is disabled in the demonstration',
          }),
          {
            status: 403,
            headers: {
              'Content-Type': 'application/json; charset=utf-8',
              'X-OMCPA-Demo': 'active',
            },
          },
        );
      }
    } else {
      response = await rawFetch(cleanPath, options);
    }
  } catch (err: unknown) {
    // A deliberate cancellation is rethrown as itself: wrapping it in the
    // transport-failure message would hide why the request ended.
    if (isAbortError(err)) throw err;
    const errorMsg = err instanceof Error ? err.message : String(err);
    throw new ApiError(`Network request failed (${errorMsg}); check that the backend is running`, 0);
  }
  if (!response.ok) {
    const error = await readError(response);
    if (response.status === 401 && behavior?.handleUnauthorized !== false) unauthorizedHandler?.();
    throw new ApiError(error.message, response.status, error.data, error.demoBlocked);
  }
  // Sandbox-handled mutations persist in the visitor's browser session; only server-side
  // non-persisted demo writes trigger the ephemeral warning.
  const isSandboxHandled = response.headers.get('X-OMCPA-Demo-Sandbox') === 'browser';
  if (isDemoMode() && !isSandboxHandled && method !== 'GET' && method !== 'HEAD' && !url.startsWith(authBaseUrl)) {
    demoNoticeHandler?.();
  }
  return response;
}

async function request<T>(path: string, options: RequestInit = {}): Promise<T> {
  const response = await requestResponse(path, options);
  if (response.status === 204) return {} as T;
  const data = await response.json() as T;
  const cc = response.headers.get('Cache-Control');
  if (cc && /\bno-store\b/i.test(cc)) {
    markResponseNoStore(data);
  }
  return data;
}

export interface AuthSession {
  authenticated: boolean;
}

// This marker controls the demo's sign-in presentation only; the public API remains
// sandboxed independently. Never send or retain the visitor's entered password.
const DEMO_AUTH_STORAGE_KEY = 'omc:demo-authenticated:v1';
let hasDemoSessionFallback = false;
let hasDemoStorageWriteFailure = false;

registerTestResetter(() => {
  unauthorizedHandler = undefined;
  demoNoticeHandler = undefined;
  demoRefusalLabel = undefined;
  hasDemoSessionFallback = false;
  hasDemoStorageWriteFailure = false;
});

function readDemoSession(): boolean {
  if (hasDemoStorageWriteFailure) return hasDemoSessionFallback;
  try {
    return window.sessionStorage.getItem(DEMO_AUTH_STORAGE_KEY) === '1'
      || window.localStorage.getItem(DEMO_AUTH_STORAGE_KEY) === '1';
  } catch {
    return hasDemoSessionFallback;
  }
}

function writeDemoSession(isAuthenticated: boolean, remember = false): void {
  hasDemoSessionFallback = isAuthenticated;
  try {
    window.sessionStorage.removeItem(DEMO_AUTH_STORAGE_KEY);
    window.localStorage.removeItem(DEMO_AUTH_STORAGE_KEY);
    if (isAuthenticated) {
      (remember ? window.localStorage : window.sessionStorage).setItem(DEMO_AUTH_STORAGE_KEY, '1');
    }
    hasDemoStorageWriteFailure = false;
  } catch {
    hasDemoStorageWriteFailure = true;
    // The current page can still sign in when browser storage is unavailable.
  }
}

export const api = {
  getWarmupSettings(): Promise<WarmupStateView> {
    return request('/management/quota/warmup/settings', { method: 'GET' });
  },
  /** The warmup state without the model catalog: stored tasks, runs and next triggers, no CPA read. */
  getWarmupSummary(): Promise<WarmupStateView> {
    return request('/management/quota/warmup/settings?include_catalog=false', { method: 'GET' });
  },
  createWarmupTask(input: WarmupTaskInput): Promise<WarmupStateView> {
    return request('/management/quota/warmup/tasks', { method: 'POST', body: JSON.stringify(input) });
  },
  updateWarmupTask(id: string, input: WarmupTaskInput): Promise<WarmupStateView> {
    return request(`/management/quota/warmup/tasks/${encodeURIComponent(id)}`, { method: 'PUT', body: JSON.stringify(input) });
  },
  deleteWarmupTask(id: string): Promise<WarmupStateView> {
    return request(`/management/quota/warmup/tasks/${encodeURIComponent(id)}`, { method: 'DELETE' });
  },
  clearWarmupRuns(taskIds: string[] = []): Promise<WarmupStateView> {
    const query = new URLSearchParams(taskIds.map((id) => ['task_id', id])).toString();
    return request(`/management/quota/warmup/runs${query ? `?${query}` : ''}`, { method: 'DELETE' });
  },
  runWarmupTask(id: string): Promise<WarmupRunResponse> {
    return request(`/management/quota/warmup/tasks/${encodeURIComponent(id)}/run`, { method: 'POST' });
  },

  async getCustomIcons(): Promise<CustomIcon[]> {
    const response = await request<{ icons: CustomIcon[] }>('/custom-icons');
    return response.icons;
  },
  async previewCustomIcon(data: string): Promise<{ data_url: string; mime_type: string }> {
    return request('/custom-icons/preview', { method: 'POST', body: JSON.stringify({ data }) });
  },
  async createCustomIcon(name: string, data: string): Promise<CustomIcon> {
    return request('/custom-icons', { method: 'POST', body: JSON.stringify({ name, data }) });
  },
  async updateCustomIcon(id: string, changes: { name?: string; data?: string }): Promise<CustomIcon> {
    return request(`/custom-icons/${encodeURIComponent(id)}`, { method: 'PATCH', body: JSON.stringify(changes) });
  },
  async deleteCustomIcon(id: string): Promise<void> {
    return request(`/custom-icons/${encodeURIComponent(id)}`, { method: 'DELETE' });
  },
  async getFonts(): Promise<InstalledFont[]> {
    const response = await request<{ fonts: InstalledFont[] }>('/fonts');
    return response.fonts;
  },
  /** The server downloads and stores the family locally so installed library fonts load from this origin. */
  async installGoogleFont(family: string, signal?: AbortSignal): Promise<InstalledFont> {
    return request('/fonts/google', { method: 'POST', body: JSON.stringify({ family }), signal });
  },
  async uploadFont(files: File[], family?: string): Promise<InstalledFont> {
    const formData = new FormData();
    if (family) formData.append('family', family);
    files.forEach((file) => formData.append('file', file, file.name));
    return request('/fonts/upload', { method: 'POST', body: formData });
  },
  async deleteFont(id: string): Promise<void> {
    return request(`/fonts/${encodeURIComponent(id)}`, { method: 'DELETE' });
  },
  customIconURL(id: string, revision: number): string {
    if (isDemoMode() && typeof window !== 'undefined') {
      const lookup = (window as unknown as { __OMCPA_DEMO_ICON_URLS__?: Record<string, string> }).__OMCPA_DEMO_ICON_URLS__;
      if (lookup?.[id]) return lookup[id];
    }
    return `${getAppConfig().apiBaseUrl}/custom-icons/${encodeURIComponent(id)}/content?revision=${revision}`;
  },
  async login(password: string, remember = false): Promise<AuthSession> {
    if (isDemoMode()) {
      writeDemoSession(true, remember);
      return { authenticated: true };
    }
    return request<AuthSession>(authUrl('/login'), {
      method: 'POST',
      body: JSON.stringify({ password, remember }),
    });
  },

  async getSession(): Promise<AuthSession> {
    if (isDemoMode()) return { authenticated: readDemoSession() };
    const controller = typeof AbortController === 'function' ? new AbortController() : null;
    const timeoutId = controller ? setTimeout(() => controller.abort(), 8000) : null;
    let response: Response;
    try {
      response = await fetch(authUrl('/session'), {
        method: 'GET',
        credentials: 'same-origin',
        headers: { Accept: 'application/json' },
        ...(controller ? { signal: controller.signal } : {}),
      });
    } catch (err: unknown) {
      if (timeoutId !== null) clearTimeout(timeoutId);
      const errorMsg = err instanceof Error ? err.message : String(err);
      throw new ApiError(`Network request failed (${errorMsg}); check that the backend is running`, 0);
    }
    try {
      if (!response.ok) {
        const error = await readError(response);
        // Session probes let AuthGate decide how to handle 401 under its own request generation
        // guard so a stale/abandoned probe can never sign out a newer login.
        throw new ApiError(error.message, response.status, error.data);
      }
      return await (response.json() as Promise<AuthSession>);
    } catch (err: unknown) {
      if (err instanceof ApiError) throw err;
      const errorMsg = err instanceof Error ? err.message : String(err);
      throw new ApiError(`Network request failed (${errorMsg}); check that the backend is running`, 0);
    } finally {
      if (timeoutId !== null) clearTimeout(timeoutId);
    }
  },

  async logout(): Promise<void> {
    if (isDemoMode()) {
      writeDemoSession(false);
      return;
    }
    await request<unknown>(authUrl('/logout'), { method: 'POST' });
  },

  async getManagementOverview(): Promise<ManagementOverview> {
    return request<ManagementOverview>('/management/overview', { method: 'GET' });
  },

  async getDashboard(query: string): Promise<DashboardResponse> {
    return request<DashboardResponse>(`/management/dashboard${query ? `?${query}` : ''}`, { method: 'GET' });
  },

  /**
   * getDashboardTail is the live poll: whole-window numbers, last few buckets.
   * It is the same window maths as getDashboard, so it must never be used to
   * render a series on its own — only to patch one.
   */
  async getDashboardTail(query: string): Promise<DashboardTailResponse> {
    return request<DashboardTailResponse>(`/management/dashboard/tail${query ? `?${query}` : ''}`, { method: 'GET' });
  },

  /**
   * getTokenHeatmap reads the daily token strip.
   *
   * It is a separate call from getDashboard because its span is a fixed fifty-three
   * whole weeks while the dashboard's window is not: folding it into the KPI response
   * would aggregate a year of history on every live tail poll. `timezone` is the effective OMC
   * IANA zone, which decides where each local day begins,
   * and a UTC offset would be wrong for every day on the far side of a daylight-saving
   * transition rather than only on the two transition days.
   */
  async getTokenHeatmap(timezone: string): Promise<DashboardTokenHeatmap> {
    const query = new URLSearchParams({ tz: timezone });
    return request<DashboardTokenHeatmap>(`/management/dashboard/token-heatmap?${query.toString()}`, { method: 'GET' });
  },

  /**
   * getDashboardModels reads the per-model breakdown behind the dashboard's token trend and
   * model-usage ranking.
   *
   * Its own call, for the reason the heatmap has one: it answers for the window the picker selected
   * but on its own cadence, and it walks the detail rows rather than the aggregation rollup, so
   * folding it into the KPI response would pay that cost on every live tail poll. `query` carries
   * the serialized window plus the caller's grouping view (`withGroupBy` appends it), because a
   * ranking read in one grouping cannot be reused for the other.
   */
  async getDashboardModels(query: string): Promise<DashboardModelsResponse> {
    return request<DashboardModelsResponse>(`/management/dashboard/models${query ? `?${query}` : ''}`, { method: 'GET' });
  },

  /**
   * getDashboardProviders reads per-provider request traffic for the window selected by the
   * dashboard range picker: a window total and rate per row, and the same traffic per bucket of
   * the `bucket_ms` grid for each row's activity strip.
   */
  async getDashboardProviders(query?: string): Promise<{
    window: DashboardWindow;
    bucket_ms: number;
    providers: WindowProviderTraffic[];
    /** API-key traffic by the key's runtime auth index (see `ProviderItem.auth_indexes`). */
    credentials?: WindowCredentialTraffic[];
    partial_errors: string[];
  }> {
    const search = query ? (query.startsWith('?') ? query : `?${query}`) : '';
    return request(`/management/dashboard/providers${search}`, { method: 'GET' });
  },

  async getExchangeRates(): Promise<ExchangeRates> {
    return request('/exchange-rates', { method: 'GET' });
  },

  async refreshExchangeRates(): Promise<ExchangeRates> {
    return request('/exchange-rates/refresh', { method: 'POST' });
  },

  /**
   * Heavy workspace documents loaded on demand via `api.getPreference(key)` instead of
   * riding inside hot `/preferences` fetches and HTML bootstrap payloads.
   */
  async getCorePreferences(context?: unknown): Promise<Record<string, unknown>> {
    return api.getPreferences(context, ['playground_session', 'playground_presets']);
  },

  /**
   * Stored console preferences, keyed by name. Server-side on purpose: a
   * reload, a service restart and a container rebuild all wipe browser state,
   * and the operator's working window should survive all three.
   */
  async getPreferences(context?: unknown, exclude?: readonly string[]): Promise<Record<string, unknown>> {
    const isPartialReconcile = Boolean(
      context && typeof context === 'object' && PARTIAL_PREFERENCE_RECONCILE in context,
    );
    const query = exclude && exclude.length > 0 ? `?exclude=${encodeURIComponent(exclude.join(','))}` : '';
    const response = await requestResponse(`/preferences${query}`, { method: 'GET' });
    const rev = response.headers.get(PROVIDER_LAYOUT_REVISION_HEADER)?.trim() || undefined;
    const data = await response.json() as { preferences?: Record<string, unknown>; time_zone?: { server_timezone: string } };
    const result: Record<string, unknown> = {
      ...data.preferences,
      omc_server_timezone: data.time_zone?.server_timezone ?? 'UTC',
    };
    const cc = response.headers.get('Cache-Control');
    if (cc && /\bno-store\b/i.test(cc)) {
      markResponseNoStore(result);
    }
    responseProviderLayoutRevisions.set(result, rev);
    if (!isPartialReconcile) {
      recordProviderLayoutRevision('all', rev);
    }
    return result;
  },

  /** Reads a single allowlisted preference document on demand (e.g. heavy Playground state). */
  async getPreference(key: string): Promise<{ found: boolean; value: unknown }> {
    const response = await requestResponse(`/preferences/${encodeURIComponent(key)}`, { method: 'GET' });
    const rev = response.headers.get(PROVIDER_LAYOUT_REVISION_HEADER)?.trim() || undefined;
    if (rev && POSITIONAL_PROVIDER_OVERLAY_KEYS.has(key)) {
      knownProviderLayoutRevisions.set(key, rev);
    }
    const data = await response.json() as { found?: boolean; value?: unknown };
    return { found: Boolean(data.found), value: data.found ? data.value : undefined };
  },

  /**
   * A preference is often the last thing changed before a reload, and a reload cancels every
   * ordinary request still in flight - the choice would be shown, then gone. `keepalive` lets the
   * browser finish the write after the page that sent it is gone. It is limited to small bodies
   * because all of a page's keepalive requests share one 64 KiB quota and a request past it is
   * refused outright; a larger document keeps the ordinary request.
   */
  async putPreference(key: string, value: unknown, expectedLayoutRevision?: string): Promise<void> {
    const body = JSON.stringify(value);
    const keepalive = new TextEncoder().encode(body).byteLength <= KEEPALIVE_PREFERENCE_BYTES;
    const layoutRev = expectedLayoutRevision?.trim() || (POSITIONAL_PROVIDER_OVERLAY_KEYS.has(key) ? knownProviderLayoutRevisions.get(key) : undefined);
    const response = await requestResponse(`/preferences/${key}`, {
      method: 'PUT',
      body,
      keepalive,
      ...(layoutRev ? { headers: { [PROVIDER_LAYOUT_REVISION_HEADER]: layoutRev } } : {}),
    });
    const nextRev = response.headers.get(PROVIDER_LAYOUT_REVISION_HEADER)?.trim();
    if (nextRev && POSITIONAL_PROVIDER_OVERLAY_KEYS.has(key)) {
      knownProviderLayoutRevisions.set(key, nextRev);
    }
  },

  /**
   * getLogs is one incremental read of CPA's log tail. `cursor` is preferred;
   * `after` is the fallback for builds without cursors.
   */
  async getLogs(params: { cursor?: string; after?: number; limit?: number }): Promise<LogsResponse> {
    const search = new URLSearchParams();
    if (params.cursor) search.set('cursor', params.cursor);
    if (params.after) search.set('after', String(params.after));
    search.set('limit', String(params.limit ?? DEFAULT_LOG_PAGE));
    return request<LogsResponse>(`/management/logs?${search.toString()}`, { method: 'GET' });
  },

  async getProjectedState(): Promise<StateEnvelope<SafeProjectedStateSnapshot>> {
    return request<StateEnvelope<SafeProjectedStateSnapshot>>('/management/state', { method: 'GET' });
  },

  async getConfigScalars(): Promise<ConfigScalarsResponse> {
    return request<ConfigScalarsResponse>('/management/config', { method: 'GET' });
  },

  async updateConfigScalar(key: string, value: unknown): Promise<{ status: string; key: string; value: unknown; version?: number }> {
    return request<{ status: string; key: string; value: unknown; version?: number }>(`/management/config/${encodeURIComponent(key)}`, {
      method: 'PUT',
      body: JSON.stringify({ value }),
    });
  },

  /**
   * getConfigSource reads the raw config.yaml.
   *
   * No step-up grant is sent: the session that reaches this call already has the
   * authority the old reveal grant re-checked (see managementConfigSourceGet),
   * and the reveal is still audited server-side.
   */
  async getConfigSource(): Promise<ConfigSourceResponse> {
    return request<ConfigSourceResponse>('/management/config/source', { method: 'GET' });
  },

  async updateConfigSource(yaml: string, revision?: string): Promise<ConfigSourceSaveResponse> {
    const headers: Record<string, string> = {};
    if (revision) {
      headers['If-Match'] = revision;
    }
    return request<ConfigSourceSaveResponse>('/management/config/source', {
      method: 'PUT',
      headers,
      body: JSON.stringify({ yaml, revision }),
    });
  },

  /**
   * patchConfig saves only the settings that changed, against the revision they
   * were edited from. CPA writes each one in place, so a concurrent edit of an
   * unrelated setting is not overwritten; the revision still refuses a save
   * prepared against a document that has moved.
   */
  async patchConfig(changes: ConfigChange[], revision: string): Promise<ConfigPatchResponse> {
    return request<ConfigPatchResponse>('/management/config', {
      method: 'PATCH',
      headers: { 'If-Match': revision },
      body: JSON.stringify({ changes, revision }),
    });
  },

  async listConfigBackups(): Promise<ConfigBackupList> {
    return request<ConfigBackupList>('/management/config/backups', { method: 'GET' });
  },

  /** `created` is false when the stored file matches the newest copy, which is then returned. */
  async createConfigBackup(): Promise<{ backup: ConfigBackup; created: boolean }> {
    return request<{ backup: ConfigBackup; created: boolean }>('/management/config/backups', { method: 'POST' });
  },

  async updateConfigBackupSettings(retention: number): Promise<{ settings: ConfigBackupSettings }> {
    return request<{ settings: ConfigBackupSettings }>('/management/config/backups/settings', {
      method: 'PUT',
      body: JSON.stringify({ retention }),
    });
  },

  async getConfigBackup(id: number): Promise<{ backup: ConfigBackup; yaml: string }> {
    return request<{ backup: ConfigBackup; yaml: string }>(`/management/config/backups/${id}`, { method: 'GET' });
  },

  /** The server writes the copy back itself; its content never reaches the browser. */
  async restoreConfigBackup(id: number): Promise<{ status: string; revision?: string }> {
    return request<{ status: string; revision?: string }>(`/management/config/backups/${id}/restore`, { method: 'POST' });
  },

  async deleteConfigBackup(id: number): Promise<{ status: string }> {
    return request<{ status: string }>(`/management/config/backups/${id}`, { method: 'DELETE' });
  },

  /**
   * `includeKeys` asks the server for the caller keys themselves, which only the key
   * page needs: it joins this list against the configuration document it edits, by the
   * key text, because neither a mask (not unique) nor an index (moves when CPA's list
   * changes) identifies a key. Every other reader renders the mask the server sends by
   * default, so reading this list never has to put a credential in a response body.
   * A caller that opts in gets it at its own cache entry - see the query keys on the
   * key page and the dashboard - because one entry cannot answer both contracts.
   */
  async getClientAPIKeys(includeKeys = false): Promise<{ keys: ClientAPIKeyItem[]; total: number }> {
    return request<{ keys: ClientAPIKeyItem[]; total: number }>(
      `/management/api-keys${includeKeys ? '?include_keys=true' : ''}`,
      { method: 'GET' },
    );
  },

  /**
   * The callable model directory for one client key.
   *
   * One endpoint, two workspaces: the Playground picks a model to request and the Agent picks a
   * model to reason with, but both read the same gateway directory, so the declaration lives
   * here rather than in either page's module.
   */
  async getModelSquare(signal?: AbortSignal): Promise<ModelSquareDirectory> {
    return request<ModelSquareDirectory>('/management/model-square', { method: 'GET', signal });
  },

  /**
   * Asks CPA to fetch its model catalogs now. Optional `include_plugins` or `plugin_id` also
   * refreshes runtime plugin model registrations on CPA v8.1.42+. A partial failure answers 502
   * with the same report, which `isModelCatalogRefreshResult` reads back out of the `ApiError`.
   */
  async refreshModelCatalogs(options?: ModelCatalogRefreshRequest): Promise<ModelCatalogRefreshResult> {
    const hasBody = Boolean(options?.include_plugins || options?.plugin_id?.trim());
    return request<ModelCatalogRefreshResult>('/management/model-square/refresh-catalogs', {
      method: 'POST',
      ...(hasBody ? { body: JSON.stringify(options) } : {}),
    });
  },

  async getGatewayModels(fingerprint: string, signal?: AbortSignal): Promise<{ models: GatewayModelItem[] }> {
    return request<{ models: GatewayModelItem[] }>(
      `/playground/models?client_key_fingerprint=${encodeURIComponent(fingerprint)}`,
      { method: 'GET', signal },
    );
  },

  async createClientAPIKey(key: string): Promise<{ status: string; index: number; key: string; fingerprint?: string; usage_fingerprint?: string; version?: number }> {
    return request<{ status: string; index: number; key: string; fingerprint?: string; usage_fingerprint?: string; version?: number }>('/management/api-keys', {
      method: 'POST',
      body: JSON.stringify({ key }),
    });
  },

  async updateClientAPIKey(
    index: number,
    key: string,
    expectedFingerprint?: string,
  ): Promise<{ status: string; index: number; key: string; fingerprint?: string; usage_fingerprint?: string; version?: number }> {
    return request<{ status: string; index: number; key: string; fingerprint?: string; usage_fingerprint?: string; version?: number }>(`/management/api-keys/${index}`, {
      method: 'PUT',
      body: JSON.stringify({
        key,
        ...(expectedFingerprint ? { expected_fingerprint: expectedFingerprint } : {}),
      }),
    });
  },

  async deleteClientAPIKey(
    index: number,
    expectedFingerprint?: string,
  ): Promise<{ status: string; deleted: number; version?: number }> {
    const query = expectedFingerprint
      ? `?expected_fingerprint=${encodeURIComponent(expectedFingerprint)}`
      : '';
    return request<{ status: string; deleted: number; version?: number }>(
      `/management/api-keys/${index}${query}`,
      { method: 'DELETE' },
    );
  },

  /**
   * Names or clears one key's operator-facing alias.
   *
   * Separate from the configuration write path on purpose: an alias is Oh My CPA
   * metadata, so renaming must not rewrite CPA's `api-keys` list and rotate the
   * configuration revision for every other editor.
   */
  async setClientKeyAlias(
    keyFingerprint: string,
    alias: string,
    version: number,
  ): Promise<{ status: string; alias?: { alias: string; version: number } }> {
    return request<{ status: string; alias?: { alias: string; version: number } }>(
      '/management/client-key-aliases',
      { method: 'PUT', body: JSON.stringify({ key_fingerprint: keyFingerprint, alias, version }) },
    );
  },

  /**
   * getInsightsCube reads one window of the Insights page whole: every dimension tuple's usage per
   * bucket, plus the comparison period's totals. The page pivots it in the browser, so its filters and
   * groupings never read again (`shared/types/insightsCube.ts`).
   */
  async getInsightsCube(query: string, signal?: AbortSignal): Promise<InsightsCubeResponse> {
    return request<InsightsCubeResponse>(`/management/insights/cube?${query}`, { method: 'GET', signal });
  },

  /** getInsightsRhythm reads a window's usage by local weekday and hour, narrowed by the page's filters. */
  async getInsightsRhythm(query: string, signal?: AbortSignal): Promise<InsightsRhythmResponse> {
    return request<InsightsRhythmResponse>(`/management/insights/rhythm?${query}`, { method: 'GET', signal });
  },

  /** getInsightsClients reads a window's usage by client program, narrowed like the rhythm read. */
  async getInsightsClients(query: string, signal?: AbortSignal): Promise<InsightsClientsResponse> {
    return request<InsightsClientsResponse>(`/management/insights/clients?${query}`, { method: 'GET', signal });
  },

  /** getTrendsQuota reads every active OAuth window's cycle burn, forecast and cycle history. */
  async getTrendsQuota(query: string, signal?: AbortSignal): Promise<TrendsQuotaResponse> {
    return request<TrendsQuotaResponse>(`/management/trends/quota${query ? `?${query}` : ''}`, { method: 'GET', signal });
  },

  /** getTrendsUsage reads a window's cumulative net-token trajectory, its group shares and its movers. */
  async getTrendsUsage(query: string, signal?: AbortSignal): Promise<TrendsUsageResponse> {
    return request<TrendsUsageResponse>(`/management/trends/usage?${query}`, { method: 'GET', signal });
  },

  /** getTrendsTelemetry reads a window's streaming speed, latency percentiles, failures and substitutions. */
  async getTrendsTelemetry(query: string, signal?: AbortSignal): Promise<TrendsTelemetryResponse> {
    return request<TrendsTelemetryResponse>(`/management/trends/telemetry?${query}`, { method: 'GET', signal });
  },

  async getClientKeyUsage(
    query: string,
  ): Promise<{ window: { from: number; to: number }; bucket_ms?: number; usage: ClientKeyUsageItem[] }> {
    return request<{ window: { from: number; to: number }; bucket_ms?: number; usage: ClientKeyUsageItem[] }>(
      `/management/client-key-usage${query ? `?${query}` : ''}`,
      { method: 'GET' },
    );
  },

  async getManagementProviders(
    includeKeys = false,
    options?: { signal?: AbortSignal; connection?: boolean },
  ): Promise<{ providers: ProviderItem[]; total: number }> {
    const params = new URLSearchParams();
    if (includeKeys) params.set('include_keys', 'true');
    if (options?.connection) params.set('connection', 'true');
    const query = params.toString();
    return request<{ providers: ProviderItem[]; total: number }>(
      `/management/providers${query ? `?${query}` : ''}`,
      { method: 'GET', signal: options?.signal },
    );
  },

  async getProviderBalances(options?: { providerId?: string; signal?: AbortSignal; connection?: boolean }): Promise<import('../types/providers').ProviderBalancesResponse> {
    const params = new URLSearchParams();
    if (options?.providerId) params.set('provider_id', options.providerId);
    if (options?.connection) params.set('connection', 'true');
    const query = params.toString();
    return request<import('../types/providers').ProviderBalancesResponse>(
      `/management/providers/balances${query ? `?${query}` : ''}`,
      {
        method: 'GET',
        signal: options?.signal,
      },
    );
  },

  async refreshProviderBalances(
    payload: import('../types/providers').RefreshProviderBalancesPayload = {},
    options?: { connection?: boolean },
  ): Promise<import('../types/providers').ProviderBalancesResponse> {
    const query = options?.connection ? '?connection=true' : '';
    return request<import('../types/providers').ProviderBalancesResponse>(`/management/providers/balances/refresh${query}`, {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

  async getIdentityDirectory(options?: { signal?: AbortSignal }): Promise<IdentityDirectoryResponse> {
    return request<IdentityDirectoryResponse>('/management/identity-directory', {
      method: 'GET',
      signal: options?.signal,
    });
  },

  /**
   * The create response names the row it added: positions are assigned
   * server-side, so the console cannot key a per-row override without it.
   */
  async createManagementProvider(payload: SaveProviderPayload): Promise<{ status: string; family: string; id: string; ids?: string[] }> {
    return request<{ status: string; family: string; id: string; ids?: string[] }>('/management/providers', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

  async updateManagementProvider(
    id: string,
    payload: SaveProviderPayload,
    options?: { connection?: boolean },
  ): Promise<{ status: string; id: string; ids?: string[] }> {
    const query = options?.connection ? '?connection=true' : '';
    return request<{ status: string; id: string; ids?: string[] }>(`/management/providers/${encodeURIComponent(id)}${query}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    });
  },

  /**
   * Names a provider row, or clears its name with an empty string. The name is the console's own
   * overlay and never reaches CPA's configuration. The expected identity is the row as the operator
   * saw it, so a position another session shifted answers 409 rather than renaming a neighbour.
   */
  async setManagementProviderName(
    id: string,
    name: string,
    options: { expectedAuthIndex?: string; expectedAuthIndexes?: string[]; expectedName?: string; connection?: boolean },
  ): Promise<{ status: string; id: string; name: string }> {
    const query = options.connection ? '?connection=true' : '';
    return request<{ status: string; id: string; name: string }>(`/management/providers/${encodeURIComponent(id)}/name${query}`, {
      method: 'PUT',
      body: JSON.stringify({
        name,
        ...(options.expectedAuthIndex ? { expected_auth_index: options.expectedAuthIndex } : {}),
        ...(options.expectedAuthIndexes?.length ? { expected_auth_indexes: options.expectedAuthIndexes } : {}),
        ...(options.expectedName ? { expected_name: options.expectedName } : {}),
      }),
    });
  },

  async deleteManagementProvider(
    id: string,
    options?: { connection?: boolean; expectedAuthIndex?: string; expectedAuthIndexes?: string[]; expectedName?: string },
  ): Promise<{ status: string; deleted?: string; ids?: string[] }> {
    const params = new URLSearchParams();
    if (options?.connection) params.set('connection', 'true');
    if (options?.expectedAuthIndex) params.set('expected_auth_index', options.expectedAuthIndex);
    if (options?.expectedName) params.set('expected_name', options.expectedName);
    for (const authIndex of options?.expectedAuthIndexes ?? []) {
      if (authIndex) params.append('expected_auth_indexes', authIndex);
    }
    const query = params.toString();
    return request<{ status: string; deleted?: string; ids?: string[] }>(`/management/providers/${encodeURIComponent(id)}${query ? `?${query}` : ''}`, {
      method: 'DELETE',
    });
  },

  async getRouting(options?: { fresh?: boolean; signal?: AbortSignal }): Promise<RoutingBoard> {
    const query = options?.fresh ? '?fresh=1' : '';
    return request<RoutingBoard>(`/management/routing${query}`, { method: 'GET', signal: options?.signal });
  },

  async getRoutingModels(signal?: AbortSignal): Promise<RoutingModels> {
    return request<RoutingModels>('/management/routing/models', { method: 'GET', signal });
  },

  /** Applies a routing plan prepared against `revision`; every target reports its own outcome. */
  async patchRouting(plan: RoutingPlanRequest): Promise<RoutingOutcome> {
    return request<RoutingOutcome>('/management/routing', { method: 'PATCH', body: JSON.stringify(plan) });
  },

  /** Releases CPA sticky session-affinity bindings for one session_id or credential. */
  async releaseSessionAffinity(selector: SessionAffinityReleaseSelector): Promise<SessionAffinityReleaseResponse> {
    const params = new URLSearchParams();
    if (selector.session_id?.trim()) {
      params.set('session_id', selector.session_id.trim());
    } else {
      if (selector.auth_index?.trim()) params.set('auth_index', selector.auth_index.trim());
      if (selector.name?.trim()) params.set('name', selector.name.trim());
    }
    return request<SessionAffinityReleaseResponse>(`/management/routing/session-affinity?${params.toString()}`, {
      method: 'DELETE',
    });
  },

  async patchManagementProviderStatus(
    family: string,
    index: number,
    disabled: boolean,
    options: { signal?: AbortSignal; expectedAuthIndex?: string; expectedAuthIndexes?: string[]; expectedName?: string; connection?: boolean } = {},
  ): Promise<{ status: string; disabled: boolean }> {
    const query = options.connection ? '?connection=true' : '';
    return request<{ status: string; disabled: boolean }>(`/management/providers/status${query}`, {
      method: 'PATCH',
      body: JSON.stringify({
        family,
        index,
        disabled,
        // Sent so a retry cannot toggle a different provider if the position
        // shifted underneath it. Omitted when the row carries neither, which the
        // server treats as "no precondition" rather than as a mismatch.
        ...(options.expectedAuthIndex ? { expected_auth_index: options.expectedAuthIndex } : {}),
        ...(options.expectedAuthIndexes?.length ? { expected_auth_indexes: options.expectedAuthIndexes } : {}),
        ...(options.expectedName ? { expected_name: options.expectedName } : {}),
      }),
      // The console abandons a toggle write when its deadline expires; without a
      // signal the request would keep running and settle against a value the
      // operator has already replaced.
      signal: options.signal,
    });
  },

  async pullProviderModels(payload: {
    provider_id?: string;
    family?: string;
    base_url?: string;
    api_key?: string;
    proxy_url?: string;
    headers?: Record<string, string>;
  }): Promise<{ models: string[]; total: number }> {
    return request<{ models: string[]; total: number }>('/management/providers/pull-models', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

  async probeProvider(payload: {
    provider_id?: string;
    family?: string;
    base_url?: string;
    api_key?: string;
    proxy_url?: string;
    model?: string;
    headers?: Record<string, string>;
    interactions?: boolean;
    use_max_completion_tokens?: boolean;
  }): Promise<{ ok: boolean; status_code?: number; model?: string; latency_ms?: number; error?: string }> {
    return request<{ ok: boolean; status_code?: number; model?: string; latency_ms?: number; error?: string }>('/management/providers/probe', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

    /** getLogsStatus answers why a tail is empty: CPA only logs to file on demand. */
  async getLogsStatus(): Promise<LogsStatus> {
    return request<LogsStatus>('/management/logs/status', { method: 'GET' });
  },

  /** getServiceLogs reads Oh My CPA's own recent log records, resuming after `after`. */
  async getServiceLogs(params: { after?: number; limit?: number }): Promise<ServiceLogPage> {
    const search = new URLSearchParams();
    if (params.after) search.set('after', String(params.after));
    if (params.limit) search.set('limit', String(params.limit));
    const query = search.toString();
    return request<ServiceLogPage>(`/management/service-logs${query ? `?${query}` : ''}`, { method: 'GET' });
  },

  async getAuditEvents(filters: AuditFilters, before?: string, signal?: AbortSignal): Promise<AuditPage> {
    const search = auditSearchParams(filters);
    if (before) search.set('before', before);
    search.set('limit', String(AUDIT_PAGE_SIZE));
    const data = await request<{ events?: AuditEvent[]; next_cursor?: string }>(
      `/management/audit/events?${search.toString()}`,
      { method: 'GET', signal },
    );
    return { events: data.events ?? [], nextCursor: data.next_cursor || undefined };
  },

  /**
   * getAuditSummary counts the trail by action prefix and outcome for the filters' window and
   * search. Category and outcome are not sent: both facets are derived from the one matrix.
   */
  async getAuditSummary(filters: AuditFilters, signal?: AbortSignal): Promise<AuditBucket[]> {
    const search = auditSearchParams({ ...filters, categories: [], outcome: 'all' });
    const query = search.toString();
    const data = await request<{ buckets?: AuditBucket[] }>(
      `/management/audit/summary${query ? `?${query}` : ''}`,
      { method: 'GET', signal },
    );
    return data.buckets ?? [];
  },

  /** exportAuditEvents downloads the filtered trail; the server records the export itself. */
  async exportAuditEvents(filters: AuditFilters): Promise<Blob> {
    const { apiBaseUrl } = getAppConfig();
    const query = auditSearchParams(filters).toString();
    return downloadBlob(`${apiBaseUrl}/management/audit/export${query ? `?${query}` : ''}`);
  },

  async clearLogs(): Promise<void> {
    await request<unknown>('/management/logs', { method: 'DELETE' });
  },

  async getRequestErrorLogs(): Promise<{ files: ErrorLogFile[] }> {
    const data = await request<{ files?: ErrorLogFile[] }>('/management/request-error-logs', { method: 'GET' });
    return { files: data.files ?? [] };
  },

  async downloadRequestErrorLog(name: string): Promise<Blob> {
    const { apiBaseUrl } = getAppConfig();
    return downloadBlob(`${apiBaseUrl}/management/request-error-logs/${encodeURIComponent(name)}`);
  },

  /** The log file CPA holds for one request id, as printed on a gateway log line. */
  async downloadRequestLogById(requestId: string): Promise<Blob> {
    const { apiBaseUrl } = getAppConfig();
    return downloadBlob(`${apiBaseUrl}/management/request-logs/${encodeURIComponent(requestId)}`);
  },

  async getUsageEvents(query: string, signal?: AbortSignal): Promise<UsageEventPage> {
    return request<UsageEventPage>(`/usage/events${query ? `?${query}` : ''}`, { method: 'GET', signal });
  },

  async getUsageEvent(id: number, replay?: 'calendar'): Promise<UsageEventDetail> {
    return request<UsageEventDetail>(`/usage/events/${id}${replay === 'calendar' ? '?replay=calendar' : ''}`, { method: 'GET' });
  },

  async downloadUsageEventRequestLog(id: number): Promise<Blob> {
    const { apiBaseUrl } = getAppConfig();
    return downloadBlob(`${apiBaseUrl}/usage/events/${id}/request-log`);
  },

  async getUsageFacets(query: string, signal?: AbortSignal): Promise<UsageFacetsResponse> {
    return request<UsageFacetsResponse>(`/usage/facets${query ? `?${query}` : ''}`, { method: 'GET', signal });
  },

  /**
   * getUsageRouting reads the live routing window: the whole minute, or with
   * `after` only the attempts recorded since that record.
   */
  async getUsageRouting(after?: number): Promise<UsageRoutingResponse> {
    return request<UsageRoutingResponse>(`/usage/routing${after ? `?after=${after}` : ''}`, { method: 'GET' });
  },

  async getUsageIngestStatus(): Promise<unknown> {
    return request<unknown>('/usage/ingest-status', { method: 'GET' });
  },

  /**
   * refreshUsageIngest asks the server to drain CPA's usage queue now and waits
   * until the captured records are queryable.
   *
   * The page's own GETs can only report what is already stored, so without this
   * a "refresh" could never show a request CPA accepted a moment ago.
   */
  async refreshUsageIngest(): Promise<UsageIngestRefresh> {
    const body = await request<unknown>('/usage/ingest/refresh', { method: 'POST' });
    return parseUsageIngestRefresh(body);
  },

  /** requestLogFileUrl points at the server-side CPA request-log proxy. */
  requestLogFileUrl(id: number): string {
    return `${getAppConfig().apiBaseUrl}/usage/events/${id}/request-log`;
  },

  async getManagementAuthFiles(params?: { name?: string; auth_index?: string }): Promise<ManagementAuthFilesResponse> {
    const search = new URLSearchParams();
    if (params?.name) search.set('name', params.name);
    if (params?.auth_index) search.set('auth_index', params.auth_index);
    const query = search.toString();
    return request<ManagementAuthFilesResponse>(`/management/auth-files${query ? `?${query}` : ''}`, { method: 'GET' });
  },

  async setManagementAuthFileStatus(name: string, disabled: boolean, authIndex?: string, waitForFlush = false): Promise<ManagementAuthFileMutationResponse> {
    return request<ManagementAuthFileMutationResponse>('/management/auth-files/status', {
      method: 'PATCH',
      ...(waitForFlush ? { headers: { 'X-OMC-Sync': '1' } } : {}),
      body: JSON.stringify({ name, disabled, ...(authIndex ? { auth_index: authIndex } : {}) }),
    });
  },

  async patchManagementAuthFileFields(name: string, fields: Record<string, unknown>, authIndex?: string): Promise<ManagementAuthFileMutationResponse> {
    return request<ManagementAuthFileMutationResponse>('/management/auth-files/fields', {
      method: 'PATCH',
      body: JSON.stringify({ name, ...(authIndex ? { auth_index: authIndex } : {}), ...fields }),
    });
  },

  /** Explicit token-consuming inference; only the outcome crosses the facade. */
  async verifyManagementAuthFile(name: string, authIndex?: string): Promise<{ status: string; verified: boolean }> {
    return request('/management/auth-files/verify', { method: 'POST', body: JSON.stringify({ name, auth_index: authIndex }) });
  },

  /** Renews one credential's tokens now. The answer is the outcome alone, never the credential. */
  async refreshManagementAuthFile(name: string, authIndex?: string): Promise<{ status: string }> {
    return request<{ status: string }>('/management/auth-files/refresh', {
      method: 'POST',
      body: JSON.stringify({ name, ...(authIndex ? { auth_index: authIndex } : {}) }),
    });
  },

  async importVertexServiceAccount(keyJson: string, location: string): Promise<VertexImportResult> {
    const search = location ? `?${new URLSearchParams({ location }).toString()}` : '';
    return request<VertexImportResult>(`/management/auth-files/vertex-import${search}`, { method: 'POST', body: keyJson });
  },

  async getManagementAuthFileSafeFields(name: string, authIndex?: string): Promise<ManagementAuthFileSafeFields> {
    const search = new URLSearchParams({ name });
    if (authIndex) search.set('auth_index', authIndex);
    return request<ManagementAuthFileSafeFields>(`/management/auth-files/safe-fields?${search.toString()}`, { method: 'GET' });
  },

  /**
   * Names or clears one credential. The name is Oh My CPA's own metadata, so this
   * never rewrites the auth file; `version` is the `display_name_version` the list
   * reported, which turns a concurrent rename into a 409.
   */
  async setManagementAuthFileDisplayName(
    name: string,
    displayName: string,
    version: number,
  ): Promise<{ status: string; display_name?: string; display_name_version?: number }> {
    return request<{ status: string; display_name?: string; display_name_version?: number }>(
      '/management/auth-files/display-name',
      { method: 'PUT', body: JSON.stringify({ name, display_name: displayName, version }) },
    );
  },

  async deleteManagementAuthFiles(names: string[]): Promise<ManagementAuthFileMutationResponse> {
    return request<ManagementAuthFileMutationResponse>('/management/auth-files', {
      method: 'DELETE',
      body: JSON.stringify({ names }),
    });
  },

  async uploadManagementAuthFiles(files: File[]): Promise<ManagementAuthFileMutationResponse> {
    const formData = new FormData();
    files.forEach((file) => formData.append('file', file, file.name));
    return request<ManagementAuthFileMutationResponse>('/management/auth-files', {
      method: 'POST',
      body: formData,
    });
  },

  async uploadManagementAuthJson(name: string, json: string): Promise<ManagementAuthFileMutationResponse> {
    return request<ManagementAuthFileMutationResponse>(`/management/auth-files?name=${encodeURIComponent(name)}`, {
      method: 'POST',
      body: json,
    });
  },

  async downloadManagementAuthFile(name: string): Promise<Blob> {
    const { apiBaseUrl } = getAppConfig();
    return downloadBlob(`${apiBaseUrl}/management/auth-files/download?name=${encodeURIComponent(name)}`);
  },

  async getManagementAuthFileModels(name: string): Promise<{ models: ManagementAuthFileModel[] }> {
    return request<{ models: ManagementAuthFileModel[] }>(`/management/auth-files/models?name=${encodeURIComponent(name)}`, { method: 'GET' });
  },

  async getManagementOAuthModelAliases(): Promise<ManagementOAuthModelAliasesResponse> {
    return request<ManagementOAuthModelAliasesResponse>('/management/auth-files/model-aliases', { method: 'GET' });
  },

  async patchManagementOAuthModelAliases(
    provider: string,
    aliases: ManagementOAuthModelAlias[],
  ): Promise<ManagementOAuthModelAliasMutationResponse> {
    return request<ManagementOAuthModelAliasMutationResponse>('/management/auth-files/model-aliases', {
      method: 'PATCH',
      body: JSON.stringify({ provider, aliases }),
    });
  },

  async getManagementOAuthExcludedModels(): Promise<ManagementOAuthExcludedModelsResponse> {
    return request<ManagementOAuthExcludedModelsResponse>('/management/auth-files/excluded-models', { method: 'GET' });
  },

  async patchManagementOAuthExcludedModels(
    provider: string,
    models: string[],
  ): Promise<ManagementOAuthExcludedModelsMutationResponse> {
    return request<ManagementOAuthExcludedModelsMutationResponse>('/management/auth-files/excluded-models', {
      method: 'PATCH',
      body: JSON.stringify({ provider, models }),
    });
  },

  async getManagementOAuthRequestScopedErrors(): Promise<ManagementOAuthRequestScopedErrorsResponse> {
    return request<ManagementOAuthRequestScopedErrorsResponse>('/management/auth-files/request-scoped-errors', { method: 'GET' });
  },

  async patchManagementOAuthRequestScopedErrors(
    provider: string,
    rules: ProviderErrorRule[],
  ): Promise<ManagementOAuthRequestScopedErrorsMutationResponse> {
    return request<ManagementOAuthRequestScopedErrorsMutationResponse>('/management/auth-files/request-scoped-errors', {
      method: 'PATCH',
      body: JSON.stringify({ provider, rules }),
    });
  },

  async getManagementOAuthProviderModels(provider: string): Promise<ManagementOAuthProviderModelsResponse> {
    return request<ManagementOAuthProviderModelsResponse>(
      `/management/auth-files/provider-models?provider=${encodeURIComponent(provider)}`,
      { method: 'GET' },
    );
  },

  async getHealth(): Promise<HealthStatus> {
    const { basePath } = getAppConfig();
    const normalizedBase = basePath === '/' ? '' : basePath;
    const url = `${normalizedBase}/api/healthz`;
    try {
      const res = await fetch(url, { credentials: 'same-origin', headers: { Accept: 'application/json' } });
      if (!res.ok) return { status: 'unhealthy', uptime_seconds: 0, cpa_connected: false };
      return await res.json();
    } catch {
      return { status: 'offline', uptime_seconds: 0, cpa_connected: false };
    }
  },

  async discoverDefaultInstance(): Promise<DiscoveryResult> {
    return request<DiscoveryResult>('/instances/default/discover', { method: 'POST' });
  },

  async getResources(params?: { status?: string; driver?: string; query?: string }): Promise<{ resources: DiscoveredResource[]; total: number }> {
    const search = new URLSearchParams();
    if (params?.status) search.set('status', params.status);
    if (params?.driver) search.set('driver', params.driver);
    if (params?.query) search.set('q', params.query);
    const queryStr = search.toString();
    const data = await request<unknown>(`/resources${queryStr ? `?${queryStr}` : ''}`, { method: 'GET' });
    if (Array.isArray(data)) return { resources: data as DiscoveredResource[], total: data.length };
    if (typeof data === 'object' && data !== null) {
      const obj = data as Record<string, unknown>;
      if (Array.isArray(obj.resources)) return { resources: obj.resources as DiscoveredResource[], total: typeof obj.total === 'number' ? obj.total : obj.resources.length };
      if (Array.isArray(obj.data)) return { resources: obj.data as DiscoveredResource[], total: typeof obj.total === 'number' ? obj.total : obj.data.length };
    }
    return { resources: [], total: 0 };
  },


  // OAuth
  async getOAuthProviders(): Promise<{ providers: OAuthProviderItem[] }> {
    return request<{ providers: OAuthProviderItem[] }>('/management/oauth/providers', { method: 'GET' });
  },

  async bindSIWC(target: { name: string; auth_index: string; rebind: boolean }): Promise<SIWCBindingStart> {
    return request<SIWCBindingStart>('/management/oauth/siwc/bind', { method: 'POST', body: JSON.stringify(target) });
  },

  async getSIWCBindingStatus(state: string): Promise<SIWCBindingStatus> {
    return request<SIWCBindingStatus>(`/management/oauth/siwc/status?state=${encodeURIComponent(state)}`, { method: 'GET' });
  },

  async submitSIWCCallback(state: string, redirectUrl: string): Promise<OAuthCallbackResponse> {
    return request<OAuthCallbackResponse>(`/management/oauth/siwc/callback?state=${encodeURIComponent(state)}`, {
      method: 'POST', body: JSON.stringify({ redirect_url: redirectUrl }),
    });
  },

  async cancelSIWCBinding(state: string): Promise<OAuthCancelResponse> {
    return request<OAuthCancelResponse>(`/management/oauth/siwc/session?state=${encodeURIComponent(state)}`, { method: 'DELETE' });
  },

  async startOAuthFlow(provider: string, proxyUrl?: string, recovery?: import('../types/oauth').OAuthRecoveryTarget): Promise<StartOAuthResponse> {
    return request<StartOAuthResponse>('/management/oauth/start', {
      method: 'POST',
      body: JSON.stringify({ provider, ...(proxyUrl?.trim() ? { proxy_url: proxyUrl.trim() } : {}), ...(recovery ? { name: recovery.name, auth_index: recovery.auth_index, verify: recovery.verify === true } : {}) }),
    });
  },

  async getOAuthStatus(sessionIdOrState?: string): Promise<OAuthStatusResponse> {
    const search = sessionIdOrState ? `?state=${encodeURIComponent(sessionIdOrState)}&session_id=${encodeURIComponent(sessionIdOrState)}` : '';
    return request<OAuthStatusResponse>(`/management/oauth/status${search}`, { method: 'GET' });
  },

  async handleOAuthCallback(payload: { provider: string; redirect_url: string }): Promise<OAuthCallbackResponse> {
    return request<OAuthCallbackResponse>('/management/oauth/callback', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

  async cancelOAuthSession(sessionId?: string): Promise<OAuthCancelResponse> {
    const search = sessionId ? `?session_id=${encodeURIComponent(sessionId)}` : '';
    return request<OAuthCancelResponse>(`/management/oauth/session${search}`, { method: 'DELETE' });
  },

  // Plugins
  async getPlugins(): Promise<PluginsResponse> {
    return request<PluginsResponse>('/management/plugins', { method: 'GET' });
  },

  /**
   * Invokes a plugin-owned management route through Plugin Host, preferring CPA
   * v8.1.29+'s scoped `/v8/management/plugin-routes/<id>/<subpath>` endpoint with
   * `runtime_generation` and `artifact_sha256` assertions from the plugin's v8 entry,
   * and falling back to `/v0/management<subpath>` (preserving `X-OMC-Plugin-ID` for
   * owner binding on v8 gateways) when runtime generation is unavailable.
   *
   * Plugin `401` responses are kept separate from console session expiry, and empty,
   * `HEAD`, or non-JSON success responses are returned without failing JSON decoding.
   */
  async invokePluginRoute<T = unknown>(
    plugin: Pick<PluginItem, 'id' | 'runtime_generation' | 'artifact_sha256'>,
    method: PluginManagementRouteMethod,
    routeOrSubpath: string,
    options: { query?: string; body?: BodyInit; headers?: Record<string, string>; signal?: AbortSignal } = {},
  ): Promise<T> {
    const subpath = normalizePluginRouteSubpath(routeOrSubpath);
    if (!subpath) {
      throw new Error('Invalid plugin management route path');
    }
    const pluginId = plugin.id?.trim() ?? '';
    if (!pluginId || !isValidPluginId(pluginId)) {
      throw new Error('Invalid plugin ID');
    }
    const scopedHeaders = pluginScopedRouteHeaders(plugin);
    let hostTarget: string;
    if (scopedHeaders) {
      const scopedTarget = formatPluginScopedRoutePath(pluginId, subpath);
      if (!scopedTarget) {
        throw new Error('Invalid plugin ID');
      }
      hostTarget = scopedTarget;
    } else {
      hostTarget = `${PLUGIN_LEGACY_MANAGEMENT_PREFIX}${subpath}`;
    }
    const ownerHeaderLower = PLUGIN_OWNER_HEADER.toLowerCase();
    const scopedHeaderNames = new Set(Object.keys(scopedHeaders ?? {}).map((key) => key.toLowerCase()));
    const headers: Record<string, string> = {};
    const seenHeaderNames = new Set<string>();
    for (const [key, value] of Object.entries(options.headers ?? {})) {
      const lower = key.toLowerCase();
      if ((lower === ownerHeaderLower || scopedHeaderNames.has(lower)) && value.trim() === '') {
        continue;
      }
      headers[key] = value;
      seenHeaderNames.add(lower);
    }
    if (scopedHeaders) {
      for (const [key, value] of Object.entries(scopedHeaders)) {
        if (!seenHeaderNames.has(key.toLowerCase())) {
          headers[key] = value;
        }
      }
    } else if (!seenHeaderNames.has(ownerHeaderLower)) {
      headers[PLUGIN_OWNER_HEADER] = pluginId;
    }
    const rawQuery = options.query?.replace(/^\?/, '') ?? '';
    const search = rawQuery ? `?${rawQuery}` : '';
    const response = await requestResponse(
      `/plugin-host${hostTarget}${search}`,
      {
        method,
        body: options.body,
        headers,
        signal: options.signal,
      },
      { handleUnauthorized: false },
    );
    if (method === 'HEAD' || response.status === 204 || response.status === 205) {
      return undefined as T;
    }
    const text = await response.text();
    if (!text) {
      return undefined as T;
    }
    const contentType = response.headers.get('content-type')?.toLowerCase() ?? '';
    if (contentType.includes('application/json') || contentType.includes('+json')) {
      return JSON.parse(text) as T;
    }
    if (!contentType) {
      try {
        return JSON.parse(text) as T;
      } catch {
        return text as T;
      }
    }
    return text as T;
  },

  /**
   * The gateway credential the console mirrors into browser storage for plugin
   * pages, which is where a page written for CPAMC looks for it.
   */
  async getCPACredential(): Promise<{ management_key: string }> {
    return request<{ management_key: string }>('/management/cpa-credential', { method: 'GET' });
  },

  async setPluginEnabled(id: string, enabled: boolean): Promise<{ status: string; id: string; enabled: boolean }> {
    return request<{ status: string; id: string; enabled: boolean }>(`/management/plugins/${encodeURIComponent(id)}/enabled`, {
      method: 'PATCH',
      body: JSON.stringify({ enabled }),
    });
  },

  async refreshPluginModels(id: string): Promise<PluginModelRefreshResult> {
    return request<PluginModelRefreshResult>(`/management/plugins/${encodeURIComponent(id)}/models/refresh`, {
      method: 'POST',
    });
  },

  async deletePlugin(id: string): Promise<PluginDeleteResponse> {
    return request<PluginDeleteResponse>(`/management/plugins/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },

  async getPluginConfig(id: string): Promise<PluginConfigResponse> {
    return request<PluginConfigResponse>(`/management/plugins/${encodeURIComponent(id)}/config`, { method: 'GET' });
  },

  async setPluginConfig(id: string, config: Record<string, unknown>): Promise<{ status: string; id: string }> {
    return request<{ status: string; id: string }>(`/management/plugins/${encodeURIComponent(id)}/config`, {
      method: 'PUT',
      body: JSON.stringify({ config }),
    });
  },

  async getPluginSettings(): Promise<PluginSettings> {
    return request<PluginSettings>('/management/plugins/settings', { method: 'GET' });
  },

  async updatePluginSettings(settings: PluginSettingsUpdate): Promise<PluginSettings> {
    return request<PluginSettings>('/management/plugins/settings', {
      method: 'PUT',
      body: JSON.stringify(settings),
    });
  },

  async getPluginStore(options: { refresh?: boolean; signal?: AbortSignal } = {}): Promise<PluginStoreResponse> {
    const query = options.refresh ? '?refresh=true' : '';
    return request<PluginStoreResponse>(`/management/plugin-store${query}`, { method: 'GET', signal: options.signal });
  },

  async installPlugin(id: string, options: { sourceId?: string; version?: string } = {}): Promise<PluginInstallResponse> {
    const body: Record<string, string> = {};
    if (options.sourceId) body.source_id = options.sourceId;
    if (options.version) body.version = options.version;
    return request<PluginInstallResponse>(`/management/plugin-store/${encodeURIComponent(id)}/install`, {
      method: 'POST',
      body: JSON.stringify(body),
    });
  },


  async startBackupAuthorization(input: { provider: 'drive' | 'onedrive'; client_id?: string; client_secret?: string; automatic_callback?: boolean }): Promise<BackupAuthorization> {
    return request('/management/system/database-backup-authorization', { method: 'POST', body: JSON.stringify(input) });
  },
  async getBackupAuthorization(id: string): Promise<BackupAuthorization> {
    return request(`/management/system/database-backup-authorization/${encodeURIComponent(id)}`);
  },
  async completeBackupAuthorization(id: string, callbackUrl: string): Promise<BackupAuthorization> {
    return request(`/management/system/database-backup-authorization/${encodeURIComponent(id)}/complete`, { method: 'POST', body: JSON.stringify({ callback_url: callbackUrl }) });
  },
  async cancelBackupAuthorization(id: string): Promise<void> {
    await requestResponse(`/management/system/database-backup-authorization/${encodeURIComponent(id)}`, { method: 'DELETE' });
  },
  databaseBackupOAuthCallbackUrl(): string {
    return new URL(authUrl('/database-backup/callback'), window.location.origin).href;
  },

  async getDatabaseBackupAutomation(): Promise<BackupAutomation> {
    return request('/management/system/database-backup-automation');
  },

  async saveDatabaseBackupAutomation(input: BackupAutomationInput): Promise<BackupAutomation> {
    return request('/management/system/database-backup-automation', { method: 'PUT', body: JSON.stringify(input) });
  },

  async runDatabaseBackupAutomation(): Promise<DatabaseBackupJob> {
    return request('/management/system/database-backup-automation/run', { method: 'POST', body: '{}' });
  },

  async probeDatabaseBackupDestination(id: string): Promise<{ ok: boolean }> {
    return request(`/management/system/database-backup-destinations/${encodeURIComponent(id)}/probe`, { method: 'POST', body: '{}' });
  },

  async getDatabaseBackupArchives(destinationId: string): Promise<{ items: BackupArchive[] }> {
    return request(`/management/system/database-backup-archives?destination_id=${encodeURIComponent(destinationId)}`);
  },

  async inspectDatabaseBackupArchive(destinationId: string, key: string, passphrase: string): Promise<DatabaseBackupJob> {
    return request('/management/system/database-backup-archives/inspect', { method: 'POST', body: JSON.stringify({ destination_id: destinationId, key, passphrase }) });
  },

  databaseBackupArchiveDownloadUrl(key: string): string {
    return `${getAppConfig().apiBaseUrl}/management/system/database-backup-archives/${encodeURIComponent(key)}/download`;
  },

  databaseBackupRecoveryProfileUrl(): string {
    return `${getAppConfig().apiBaseUrl}/management/system/database-backup-recovery-profile`;
  },

  async getDatabaseBackups(): Promise<DatabaseBackupsResponse> {
    return request('/management/system/database-backups');
  },

  async createDatabaseBackup(passphrase: string): Promise<DatabaseBackupJob> {
    return request('/management/system/database-backups', { method: 'POST', body: JSON.stringify({ passphrase }) });
  },

  databaseBackupDownloadUrl(id: string): string {
    return `${getAppConfig().apiBaseUrl}/management/system/database-backups/${encodeURIComponent(id)}/download`;
  },

  async downloadDatabaseBackup(id: string): Promise<Blob> {
    return downloadBlob(this.databaseBackupDownloadUrl(id));
  },

  async inspectDatabaseBackup(file: File, passphrase: string): Promise<DatabaseBackupJob> {
    const body = new FormData();
    body.append('passphrase', passphrase);
    body.append('file', file);
    return request('/management/system/database-restores', { method: 'POST', body });
  },

  async scheduleDatabaseRestore(id: string, digest: string): Promise<{ requires_restart: boolean }> {
    return request(`/management/system/database-restores/${encodeURIComponent(id)}/apply`, {
      method: 'POST', body: JSON.stringify({ digest }),
    });
  },

  async deleteDatabaseBackupJob(id: string): Promise<void> {
    await requestResponse(`/management/system/database-backup-jobs/${encodeURIComponent(id)}`, { method: 'DELETE' });
  },

  // System
  async getSystemInfo(): Promise<SystemInfoResponse> {
    return request<SystemInfoResponse>('/management/system', { method: 'GET' });
  },

  async downloadSystemDiagnostics(): Promise<Blob> {
    const { apiBaseUrl } = getAppConfig();
    return downloadBlob(`${apiBaseUrl}/management/system/diagnostics`);
  },

  async getSystemReleases(product: 'omc' | 'cpa'): Promise<SystemReleasesResponse> {
    return request<SystemReleasesResponse>(`/management/system/releases?product=${encodeURIComponent(product)}`, {
      method: 'GET',
    });
  },

  async getSystemRepository(): Promise<SystemRepositoryResponse> {
    return request<SystemRepositoryResponse>('/management/system/repository', { method: 'GET' });
  },

  async getSystemUpdates(): Promise<SystemUpdatesResponse> {
    return request<SystemUpdatesResponse>('/management/system/updates', { method: 'GET' });
  },

  async getSystemUpdater(): Promise<SystemUpdaterResponse> {
    return request<SystemUpdaterResponse>('/management/system/updater', { method: 'GET' });
  },

  /** Asks the updater to replace one product; 202 means admitted, not finished. */
  async applySystemUpdate(product: ReleaseProduct): Promise<SystemUpdaterResponse> {
    return request<SystemUpdaterResponse>('/management/system/updater/apply', {
      method: 'POST',
      body: JSON.stringify({ product }),
    });
  },

  async checkUpdates(): Promise<{
    omc_version: SystemProductVersion;
    cpa_version: SystemProductVersion;
    /** True when the floor answered from the stored index instead of reading the feed. */
    served_from_cache: boolean;
  }> {
    return request<{
      omc_version: SystemProductVersion;
      cpa_version: SystemProductVersion;
      served_from_cache: boolean;
    }>('/management/system/check-updates', { method: 'POST' });
  },

  async getSystemMaintenance(): Promise<SystemMaintenanceResponse> {
    return request<SystemMaintenanceResponse>('/management/system/maintenance', { method: 'GET' });
  },

  async runSystemMaintenance(action: 'checkpoint' | 'vacuum'): Promise<SystemMaintenanceResponse> {
    return request<SystemMaintenanceResponse>(`/management/system/maintenance/${encodeURIComponent(action)}`, {
      method: 'POST',
    });
  },

  async getOutboundProxy(): Promise<OutboundProxySettings> {
    return request<OutboundProxySettings>('/management/outbound-proxy', { method: 'GET' });
  },

  async setOutboundProxy(input: OutboundProxyInput): Promise<OutboundProxySettings> {
    return request<OutboundProxySettings>('/management/outbound-proxy', { method: 'PUT', body: JSON.stringify(input) });
  },

  async getGitHubToken(): Promise<GitHubTokenStatus> {
    return request<GitHubTokenStatus>('/management/github-token', { method: 'GET' });
  },

  async setGitHubToken(input: GitHubTokenInput): Promise<GitHubTokenStatus> {
    return request<GitHubTokenStatus>('/management/github-token', { method: 'PUT', body: JSON.stringify(input) });
  },

  async testGitHubToken(token?: string): Promise<GitHubTokenTestResult> {
    const trimmed = token?.trim();
    return request<GitHubTokenTestResult>('/management/github-token/test', {
      method: 'POST',
      body: JSON.stringify(trimmed ? { token: trimmed } : {}),
    });
  },

  async getDataRetention(): Promise<DataRetentionResponse> {
    return request<DataRetentionResponse>('/management/system/data-retention', { method: 'GET' });
  },

  /** `expectedRequestRecordDays` is the horizon the operator confirmed against; a different stored value is refused with 409. */
  async setDataRetention(requestRecordDays: number, expectedRequestRecordDays: number): Promise<DataRetentionResponse> {
    return request<DataRetentionResponse>('/management/system/data-retention', {
      method: 'PUT',
      body: JSON.stringify({ request_record_days: requestRecordDays, expected_request_record_days: expectedRequestRecordDays }),
    });
  },

  // Quota
  async getQuotaOverview(): Promise<QuotaOverviewResponse> {
    return request<QuotaOverviewResponse>('/management/quota', { method: 'GET' });
  },

  async refreshCredentialQuota(authIndex: string): Promise<{ status: string; quota: QuotaItem }> {
    return request<{ status: string; quota: QuotaItem }>('/management/quota/refresh', {
      method: 'POST',
      body: JSON.stringify({ auth_index: authIndex }),
    });
  },

  /**
   * Refreshes up to ten credentials, handing each reading to `onQuota` the moment the server has
   * it rather than when the slowest one is done. A stream that ends before the server's closing
   * frame was cut, and rejects after every reading it did carry has been handed over.
   */
  async batchRefreshCredentialQuotas(authIndexes: string[], onQuota: (quota: QuotaItem) => void): Promise<void> {
    const response = await requestResponse('/management/quota/refresh', {
      method: 'POST',
      headers: { Accept: 'text/event-stream' },
      body: JSON.stringify({ auth_indexes: authIndexes }),
    });
    if (!response.body) throw new QuotaRefreshStreamCut();
    for await (const frame of readSSE(response.body)) {
      if (frame.event === 'quota') onQuota(JSON.parse(frame.data) as QuotaItem);
      else if (frame.event === 'error') {
        let payload: { error?: string; message?: string; code?: string } | undefined;
        try {
          const parsed: unknown = JSON.parse(frame.data);
          if (parsed && typeof parsed === 'object') payload = parsed as { error?: string; message?: string; code?: string };
        } catch {
          payload = undefined;
        }
        const message = payload?.error || payload?.message || payload?.code || frame.data || 'quota refresh failed';
        throw new ApiError(message, response.status >= 400 ? response.status : 500, payload);
      }
      else if (frame.event === 'done') return;
    }
    throw new QuotaRefreshStreamCut();
  },

  async clearCredentialCooldown(authIndex: string): Promise<{ status: string; auth_index: string }> {
    return request<{ status: string; auth_index: string }>('/management/quota/clear-cooldown', {
      method: 'POST',
      body: JSON.stringify({ auth_index: authIndex }),
    });
  },

  async resetCredentialQuota(authIndex: string): Promise<{ status: string; auth_index: string }> {
    return request<{ status: string; auth_index: string }>('/management/quota/reset', {
      method: 'POST',
      body: JSON.stringify({ auth_index: authIndex }),
    });
  },

  async redeemCodexResetCredit(
    authIndex: string,
    creditId?: string,
  ): Promise<{ status: string; credit_id?: string; quota: QuotaItem; cooldown_cleared?: boolean; cooldown_error?: string }> {
    const trimmedCreditId = creditId?.trim();
    const payload = trimmedCreditId ? { auth_index: authIndex, credit_id: trimmedCreditId } : { auth_index: authIndex };
    return request<{ status: string; credit_id?: string; quota: QuotaItem; cooldown_cleared?: boolean; cooldown_error?: string }>('/management/quota/redeem-credit', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  },

  async getCredentialQuotaDetail(authIndex: string): Promise<CredentialQuotaDetailResponse> {
    return request<CredentialQuotaDetailResponse>(`/management/quota/${encodeURIComponent(authIndex)}`, {
      method: 'GET',
    });
  },

  async getQuotaCapacityHistory(authIndex: string, windowId: string): Promise<QuotaCapacityHistory> {
    return request<QuotaCapacityHistory>(`/management/quota/${encodeURIComponent(authIndex)}/capacity?window=${encodeURIComponent(windowId)}`, {
      method: 'GET',
    });
  },

  async getQuotaLedger(signal?: AbortSignal): Promise<QuotaLedgerFleetResponse> {
    return request<QuotaLedgerFleetResponse>('/management/quota/ledger', {
      method: 'GET',
      signal,
    });
  },

  async getQuotaSubscriptionCycle(authIndex: string): Promise<QuotaSubscriptionCycleHistory> {
    return request<QuotaSubscriptionCycleHistory>(`/management/quota/${encodeURIComponent(authIndex)}/subscription-cycle`, {
      method: 'GET',
    });
  },

  async updateResourceOverride(resourceId: string, payload: ResourceOverridePayload): Promise<{ status: string; resource?: DiscoveredResource }> {
    return request<{ status: string; resource?: DiscoveredResource }>(`/resources/${encodeURIComponent(resourceId)}/override`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    });
  },

  // Pricing: the price book, the cheap attention read the navigation polls, the stored
  // OpenRouter snapshot the model picker filters locally, one model's editor read, and the
  // operator's decisions. Model and channel names can contain "/", so they are always encoded.
  async getPricing(): Promise<PricingResponse> {
    return request<PricingResponse>('/pricing', { method: 'GET' });
  },

  async getPricingAttention(): Promise<PricingAttention> {
    return request<PricingAttention>('/pricing/attention', { method: 'GET' });
  },

  async getPricingCatalog(): Promise<{ models: UpstreamModel[] }> {
    return request<{ models: UpstreamModel[] }>('/pricing/catalog', { method: 'GET' });
  },

  async getPricingModel(model: string, channel?: string): Promise<PricingModelDetail> {
    const scope = channel ? `?${new URLSearchParams({ channel })}` : '';
    return request<PricingModelDetail>(`/pricing/models/${encodeURIComponent(model)}${scope}`, { method: 'GET' });
  },

  async updatePricingModel(model: string, payload: PricingModelUpdate, channel?: string): Promise<{ price: ModelPrice }> {
    const scope = channel ? `?${new URLSearchParams({ channel })}` : '';
    return request<{ price: ModelPrice }>(`/pricing/models/${encodeURIComponent(model)}${scope}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    });
  },

  async dismissPricingCandidate(model: string, upstreamId: string): Promise<{ dismissed: boolean }> {
    return request<{ dismissed: boolean }>(`/pricing/models/${encodeURIComponent(model)}/dismiss-candidate`, {
      method: 'POST',
      body: JSON.stringify({ upstream_id: upstreamId }),
    });
  },

  /** Prices a model's retained requests that had no price when they happened, at its current price. */
  async priceUnpricedUsage(model: string): Promise<{ priced: number }> {
    return request<{ priced: number }>(`/pricing/models/${encodeURIComponent(model)}/price-unpriced`, { method: 'POST' });
  },

  /** Prices every model's retained requests that had no price when they happened, each at its current price. */
  async priceAllUnpricedUsage(): Promise<{ priced: number }> {
    return request<{ priced: number }>('/pricing/price-unpriced', { method: 'POST' });
  },

  async deletePricingModel(model: string, channel?: string): Promise<{ deleted: boolean }> {
    const scope = channel ? `?${new URLSearchParams({ channel })}` : '';
    return request<{ deleted: boolean }>(`/pricing/models/${encodeURIComponent(model)}${scope}`, {
      method: 'DELETE',
    });
  },

  async updatePricingChannel(channel: string, payload: { multiplier: number; note: string }): Promise<{ channel: PricingChannel }> {
    return request<{ channel: PricingChannel }>(`/pricing/channels/${encodeURIComponent(channel)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    });
  },

  async deletePricingChannel(channel: string): Promise<{ deleted: boolean }> {
    return request<{ deleted: boolean }>(`/pricing/channels/${encodeURIComponent(channel)}`, {
      method: 'DELETE',
    });
  },

  async startPricingSync(): Promise<{ started: boolean }> {
    return request<{ started: boolean }>('/pricing/sync', { method: 'POST' });
  },

  async getPricingSyncSchedule(): Promise<PricingSyncScheduleResponse> {
    return request<PricingSyncScheduleResponse>('/pricing/sync-schedule', {
      method: 'GET',
    });
  },

  async updatePricingSyncSchedule(intervalHours: number): Promise<PricingSyncScheduleResponse> {
    return request<PricingSyncScheduleResponse>('/pricing/sync-schedule', {
      method: 'PUT',
      body: JSON.stringify({ interval_hours: intervalHours }),
    });
  },

  async getRankingStatus(signal?: AbortSignal): Promise<RankingStatus> {
    return request<RankingStatus>('/management/ranking/status', { method: 'GET', signal });
  },

  async getRankingLeaderboard(
    board: RankingBoard,
    period: RankingPeriod,
    refresh = false,
    limit?: number,
    offset?: number,
    signal?: AbortSignal,
  ): Promise<RankingLeaderboardResponse> {
    const params = new URLSearchParams({ board, period });
    if (limit !== undefined && limit > 0) params.set('limit', String(limit));
    if (offset !== undefined && offset > 0) params.set('offset', String(offset));
    if (refresh) params.set('refresh', 'true');
    return request<RankingLeaderboardResponse>(`/management/ranking/leaderboard?${params.toString()}`, {
      method: 'GET',
      signal,
    });
  },

  async getRankingPreview(day: 'today' | 'yesterday' | string = 'today'): Promise<RankingPreviewSnapshot> {
    const params = new URLSearchParams({ day });
    return request<RankingPreviewSnapshot>(`/management/ranking/preview?${params.toString()}`, {
      method: 'GET',
    });
  },

  async updateRankingSettings(payload: {
    reporting_enabled?: boolean;
    config_revision?: number;
  }): Promise<RankingStatus> {
    return request<RankingStatus>('/management/ranking/settings', {
      method: 'PUT',
      body: JSON.stringify(payload),
    });
  },

  async startRankingRegistration(): Promise<RankingStatus> {
    return request<RankingStatus>('/management/ranking/register/start', {
      method: 'POST',
      body: JSON.stringify({}),
    });
  },

  async completeRankingRegistration(): Promise<RankingCompleteOutcome> {
    return request<RankingCompleteOutcome>('/management/ranking/register/complete', {
      method: 'POST',
      body: JSON.stringify({}),
    });
  },

  async cancelRankingPendingRegistration(): Promise<RankingStatus> {
    return request<RankingStatus>('/management/ranking/register/pending', {
      method: 'DELETE',
    });
  },

  async syncRankingNow(payload?: {
    force_conflict_override?: boolean;
    target_day?: string;
  }): Promise<RankingSyncResult> {
    return request<RankingSyncResult>('/management/ranking/sync', {
      method: 'POST',
      body: JSON.stringify(payload ?? {}),
    });
  },

  async withdrawRanking(): Promise<RankingStatus> {
    return request<RankingStatus>('/management/ranking/withdraw', {
      method: 'POST',
      body: JSON.stringify({}),
    });
  },

  async resetRankingLocal(): Promise<RankingStatus> {
    return request<RankingStatus>('/management/ranking/reset', {
      method: 'POST',
    });
  },
};
