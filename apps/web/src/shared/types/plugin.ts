/** A setting a plugin declares in its manifest; the value lives in the plugin's settings document. */
export interface PluginConfigField {
  name: string;
  /** `string`, `number`, `integer`, `boolean`, `enum`, `array` or `object`; anything else is edited as text. */
  type: string;
  enum_values?: string[];
  description?: string;
  /** The value the plugin uses while the key is unset; absent when the manifest declares none. */
  default?: unknown;
}

export interface PluginMetadata {
  name?: string;
  version?: string;
  author?: string;
  /** Inline image or absolute HTTP(S) URL loaded by the browser. */
  logo?: string;
}

/** One login portal's own display text, as the plugin declared it. */
export interface PluginOAuthProviderEntry {
  /** The login identifier sent to CPA, which may differ from the credential family. */
  identifier: string;
  name?: string;
  /** Inline image or absolute HTTP(S) URL, like the plugin-wide logo. */
  logo?: string;
}

/** A page a plugin serves itself, shown inside the console. */
export interface PluginPage {
  /** CPA's own resource path, `/v0/resource/plugins/<id>/...`; the console reads it through its plugin host. */
  path: string;
  label: string;
  description?: string;
}

export type PluginManagementRouteMethod = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' | 'HEAD';

/** One active management route owned by a loaded plugin on CPA v8.1.29+. */
export interface PluginManagementRoute {
  method: PluginManagementRouteMethod;
  /** CPA's canonical `/v0/management/<subpath>` route key; scoped calls use `/v8/management/plugin-routes/<id>/<subpath>`. */
  path: string;
}

export interface PluginItem {
  id: string;
  path?: string;
  configured: boolean;
  registered: boolean;
  /** Runtime execution priority reported on CPA v8.1.29+ for registered plugins (`0` is preserved). */
  priority?: number;
  /** True when CPA panic-fused this loaded plugin (`false` is preserved; omitted when unregistered or unsupported). */
  fused?: boolean;
  /** Lowercase 64-character hex SHA-256 digest of the loaded plugin artifact. */
  artifact_sha256?: string;
  /** Per-process monotonic positive uint64 runtime generation (base-10 string) on CPA v8.1.29+; omitted when unregistered or 0. */
  runtime_generation?: string;
  enabled: boolean;
  /** Enabled here, registered with the running host, and the plugin system switched on. */
  effective_enabled: boolean;
  /** CPA's legacy name for an auth-provider capability, not proof of interactive OAuth login. */
  supports_oauth?: boolean;
  oauth_provider?: string;
  /** Every login identifier declared by this plugin; older CPA responses only name the primary. */
  oauth_providers?: string[];
  /** The name and logo a plugin publishes for one login portal, beyond the bare identifier. */
  oauth_provider_entries?: PluginOAuthProviderEntry[];
  supports_quota?: boolean;
  quota_provider?: string;
  /** Present only while the plugin is running: a stopped plugin serves nothing. */
  pages?: PluginPage[];
  /** Active plugin-owned management routes on CPA v8.1.29+ (empty when disabled or fused; absent when unregistered or unsupported). */
  management_routes?: PluginManagementRoute[];
  logo?: string;
  repository_url?: string;
  config_fields: PluginConfigField[];
  metadata?: PluginMetadata;
}

export interface PluginsResponse {
  plugins_enabled: boolean;
  plugins_dir: string;
  plugins: PluginItem[];
  total: number;
}

export interface PluginConfigResponse {
  id: string;
  config: Record<string, unknown>;
}

export interface PluginDeleteResponse {
  status: string;
  id: string;
  file_deleted: boolean;
  configured_removed: boolean;
  restart_required: boolean;
}

/** Runtime model registration refresh outcome for one plugin (CPA v8.1.42+). */
export interface PluginModelRefreshResult {
  status?: string;
  plugin_id: string;
  refreshed_auths: number;
  registered_models: number;
}

export function isPluginModelRefreshResult(value: unknown): value is PluginModelRefreshResult {
  if (!value || typeof value !== 'object') return false;
  const item = value as Partial<PluginModelRefreshResult>;
  return typeof item.plugin_id === 'string'
    && item.plugin_id.trim().length > 0
    && typeof item.refreshed_auths === 'number'
    && Number.isInteger(item.refreshed_auths)
    && item.refreshed_auths >= 0
    && typeof item.registered_models === 'number'
    && Number.isInteger(item.registered_models)
    && item.registered_models >= 0
    && (item.status === undefined || typeof item.status === 'string');
}

export interface PluginStoreSource {
  id: string;
  name: string;
  url: string;
  is_official: boolean;
  /** Oh My CPA's own registry; decided by the server from the URL. */
  is_omc: boolean;
}

export interface PluginStoreSourceError {
  source_id: string;
  source_name: string;
  source_url: string;
  message: string;
}

/** Publisher-owned catalog presentation; cannot override identity or installation fields. */
export interface PluginStoreLocale {
  name?: string;
  description?: string;
  author?: string;
  homepage?: string;
  license?: string;
  tags?: string[];
}

export interface StorePluginItem {
  /** Unique across registries: two registries may list the same plugin id. */
  store_id: string;
  source_id: string;
  source_name: string;
  id: string;
  name: string;
  description?: string;
  author?: string;
  version?: string;
  repository_url?: string;
  homepage?: string;
  license?: string;
  tags: string[];
  locales?: Record<string, PluginStoreLocale>;
  /** Inline image or absolute HTTP(S) URL, under the same rule as an installed plugin's logo. */
  logo?: string;
  install_type?: string;
  platforms: string[];
  /** CPA's built-in registry listed the entry; decided by the server from the source id. */
  is_official: boolean;
  /** The entry's repository is published by the gateway vendor; decided by the server. */
  is_official_repository: boolean;
  /** From Oh My CPA's own registry, which the console keeps configured; also decided by the server. */
  is_omc: boolean;
  /** The entry's repository is in Oh My CPA's own organization; decided by the server. */
  is_omc_repository: boolean;
  auth_required: boolean;
  auth_configured: boolean;
  installed: boolean;
  installed_version?: string;
  /** `matched` when this registry supplied the installed copy, `different` when another one did. */
  install_source_status?: string;
  effective_enabled: boolean;
  update_available: boolean;
}

export interface PluginStoreResponse {
  plugins_enabled: boolean;
  plugins_dir: string;
  sources: PluginStoreSource[];
  source_errors: PluginStoreSourceError[];
  plugins: StorePluginItem[];
  total: number;
}

export interface PluginInstallResponse {
  status: string;
  id: string;
  version?: string;
  source_name?: string;
  plugins_enabled: boolean;
  restart_required: boolean;
}

export type PluginStoreAuthType = 'none' | 'bearer' | 'github-token' | 'basic' | 'header';
export type PluginStoreAuthTarget = 'registry' | 'metadata' | 'artifact';

/** A store authentication rule. It names environment variables; it never holds a secret. */
export interface PluginStoreAuthRule {
  match: string;
  apply_to: PluginStoreAuthTarget[];
  type: PluginStoreAuthType;
  token_env?: string;
  username_env?: string;
  password_env?: string;
  header_name?: string;
  header_value_env?: string;
  allow_insecure: boolean;
}

export interface PluginSettings {
  revision: string;
  enabled: boolean;
  dir: string;
  store_sources: string[];
  store_auth: PluginStoreAuthRule[];
  /** The registry Oh My CPA manages itself; it is not an entry of `store_sources`. */
  omc_source_url: string;
  omc_source_enabled: boolean;
}

/** The fields a save owns; the managed source's address and switch are the server's. */
export type PluginSettingsUpdate = Pick<PluginSettings, 'revision' | 'enabled' | 'store_sources' | 'store_auth'>;

/** The name a plugin is called by in the console: its registered name, then its id. */
export function pluginDisplayName(plugin: { id: string; metadata?: { name?: string } }): string {
  return plugin.metadata?.name?.trim() || plugin.id;
}

export const PLUGIN_LEGACY_MANAGEMENT_PREFIX = '/v0/management';
export const PLUGIN_SCOPED_ROUTE_PREFIX = '/v8/management/plugin-routes';
export const PLUGIN_GENERATION_HEADER = 'X-CPA-Plugin-Generation';
export const PLUGIN_SHA256_HEADER = 'X-CPA-Plugin-SHA256';
export const PLUGIN_OWNER_HEADER = 'X-OMC-Plugin-ID';

const PLUGIN_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
const PLUGIN_SHA256_PATTERN = /^[0-9a-f]{64}$/;
const PLUGIN_GENERATION_PATTERN = /^[1-9][0-9]{0,19}$/;
const MAX_UINT64_DECIMAL = '18446744073709551615';

/** Reports whether pluginId matches CPA's plugin identifier contract. */
export function isValidPluginId(pluginId: string): boolean {
  return PLUGIN_ID_PATTERN.test(pluginId.trim());
}

/** Validates a positive base-10 uint64 runtime generation string without float64 rounding. */
export function normalizePluginRuntimeGeneration(raw: string | undefined): string | undefined {
  if (typeof raw !== 'string') return undefined;
  const trimmed = raw.trim();
  if (!PLUGIN_GENERATION_PATTERN.test(trimmed)) return undefined;
  if (trimmed.length === MAX_UINT64_DECIMAL.length && trimmed > MAX_UINT64_DECIMAL) return undefined;
  return trimmed;
}

function isCanonicalPluginRouteSubpath(subpath: string): boolean {
  if (
    subpath.length <= 1 ||
    subpath.length > 2048 ||
    !subpath.startsWith('/') ||
    subpath.endsWith('/') ||
    subpath.includes('..') ||
    subpath.includes('//') ||
    /[\u0000-\u0020\u007f-\u009f\s:*%\\;?#]/.test(subpath)
  ) {
    return false;
  }
  const segments = subpath.slice(1).split('/');
  return !segments.some((segment) => segment === '' || segment === '.' || segment === '..');
}

/** Normalizes a plugin-owned `/v0/management/<subpath>` or `/<subpath>` into canonical `/<subpath>` (stripping at most one `/v0/management` prefix). */
export function normalizePluginRouteSubpath(routeOrSubpath: string): string | null {
  const trimmed = routeOrSubpath.trim();
  const subpath = trimmed.startsWith(`${PLUGIN_LEGACY_MANAGEMENT_PREFIX}/`)
    ? trimmed.slice(PLUGIN_LEGACY_MANAGEMENT_PREFIX.length)
    : trimmed;
  return isCanonicalPluginRouteSubpath(subpath) ? subpath : null;
}

/** Builds CPA v8.1.29+'s scoped `/v8/management/plugin-routes/<id>/<subpath>` from an already-normalized canonical subpath. */
export function formatPluginScopedRoutePath(pluginId: string, canonicalSubpath: string): string | null {
  const id = pluginId.trim();
  if (!PLUGIN_ID_PATTERN.test(id)) return null;
  if (!isCanonicalPluginRouteSubpath(canonicalSubpath)) return null;
  return `${PLUGIN_SCOPED_ROUTE_PREFIX}/${id}${canonicalSubpath}`;
}

/** Builds CPA v8.1.29+'s scoped `/v8/management/plugin-routes/<id>/<subpath>` target, or null when invalid. */
export function pluginScopedRoutePath(pluginId: string, routeOrSubpath: string): string | null {
  const subpath = normalizePluginRouteSubpath(routeOrSubpath);
  if (!subpath) return null;
  return formatPluginScopedRoutePath(pluginId, subpath);
}

/** Builds `X-CPA-Plugin-Generation` and optional `X-CPA-Plugin-SHA256` headers from a v8 plugin entry. */
export function pluginScopedRouteHeaders(
  plugin: Pick<PluginItem, 'runtime_generation' | 'artifact_sha256'>,
): Record<string, string> | null {
  const generation = normalizePluginRuntimeGeneration(plugin.runtime_generation);
  if (!generation) {
    return null;
  }
  const headers: Record<string, string> = {
    [PLUGIN_GENERATION_HEADER]: generation,
  };
  const digest = plugin.artifact_sha256?.trim().toLowerCase();
  if (digest && PLUGIN_SHA256_PATTERN.test(digest)) {
    headers[PLUGIN_SHA256_HEADER] = digest;
  }
  return headers;
}
