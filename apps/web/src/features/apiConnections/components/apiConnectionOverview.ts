import type { ProviderItem } from '../../../shared/types/providers';
import type { FormKeyItem } from './apiConnectionModels';
import { matchProviderFamily } from '../../../shared/types/providerFamilies';
import { successRateTone } from '../../../shared/types/usageEventMetrics';
import { aggregateProviders } from '../../dashboard/components/dashboardProvidersLogic';
import type { TrafficBucket, WindowCredentialTraffic, WindowProviderTraffic } from '../../../shared/types/dashboard';

/** The status tiles, in reading order; each one is also the list's status filter. */
export const API_CONNECTION_STATUS_FILTERS = ['all', 'active', 'disabled', 'attention'] as const;
export type ApiConnectionStatusFilter = (typeof API_CONNECTION_STATUS_FILTERS)[number];

/** One connection's traffic over the page's window. */
export interface ApiConnectionTraffic {
  total: number;
  success: number;
  /** 0-100, or null when the window served nothing. */
  successRate: number | null;
  /** The same traffic per bucket of the window's grid, ascending, idle buckets omitted. */
  buckets: TrafficBucket[];
}

export interface ApiConnectionListFilters {
  status: ApiConnectionStatusFilter;
  /** A family id from `PROVIDER_FAMILIES`, the row's raw family otherwise, or `all`. */
  family: string;
  search: string;
}

export const DEFAULT_API_CONNECTION_FILTERS: ApiConnectionListFilters = { status: 'all', family: 'all', search: '' };

/** The list's orders: the operator's dragged order, or CPA's routing priority, highest first. */
export const API_CONNECTION_SORTS = ['custom', 'priority-desc'] as const;
export type ApiConnectionSortKey = (typeof API_CONNECTION_SORTS)[number];

/** The list's stored view. Filters stay per visit; the order is how the operator reads the list. */
export interface ApiConnectionListView {
  sort: ApiConnectionSortKey;
}

export const DEFAULT_API_CONNECTION_LIST_VIEW: ApiConnectionListView = { sort: 'custom' };

export function parseApiConnectionListView(raw: unknown): ApiConnectionListView | undefined {
  if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const sort = (raw as Record<string, unknown>).sort;
  return { sort: API_CONNECTION_SORTS.find((key) => key === sort) ?? DEFAULT_API_CONNECTION_LIST_VIEW.sort };
}

/**
 * sortApiConnections orders an already custom-ordered list. Rows of equal priority keep that order, so
 * the operator's arrangement still decides within a priority. A row without a priority is CPA's
 * default, 0.
 */
export function sortApiConnections(apiConnections: readonly ProviderItem[], sort: ApiConnectionSortKey): ProviderItem[] {
  if (sort === 'custom') return [...apiConnections];
  return [...apiConnections].sort((left, right) => (right.priority ?? 0) - (left.priority ?? 0));
}

/** A model a row publishes: the name a client requests, and the request model it maps onto. */
export interface ApiConnectionCallPoint {
  name: string;
  /** The request model behind an alias; absent when the entry publishes that model as itself. */
  upstream?: string;
}

/**
 * apiConnectionCallPoints lists what a connection publishes to clients, one entry per configured model:
 * its alias when it has one, else its request model. The request model follows an alias, because
 * the pair is what the entry maps and several entries can publish one upstream model under
 * different aliases.
 */
export function apiConnectionCallPoints(apiConnection: ProviderItem): ApiConnectionCallPoint[] {
  if (apiConnection.model_entries?.length) {
    return apiConnection.model_entries.map(({ alias, name }) => {
      const callPoint = alias || name;
      return callPoint === name ? { name: callPoint } : { name: callPoint, upstream: name };
    });
  }
  return (apiConnection.models ?? []).map((name) => ({ name }));
}

export function apiConnectionKeyCount(apiConnection: ProviderItem): number {
  return (
    apiConnection.key_entries?.length
    || apiConnection.membership_tokens?.length
    || apiConnection.auth_indexes?.length
    || (apiConnection.key_configured ? 1 : 0)
  );
}

export function apiConnectionHeaderCount(apiConnection: ProviderItem): number {
  return apiConnection.headers ? Object.keys(apiConnection.headers).length : 0;
}

/**
 * Distinct non-empty effective `account-id` values configured on this connection's keys.
 * Uses `key_entries` when revealed (falling back to the provider default on
 * `openai-compatibility`), otherwise the server-supplied `key_account_ids` summary.
 */
export function apiConnectionAccountIDs(apiConnection: ProviderItem): string[] {
  const seen = new Set<string>();
  const ordered: string[] = [];
  const push = (raw?: string) => {
    const trimmed = raw?.trim();
    if (!trimmed || seen.has(trimmed)) return;
    seen.add(trimmed);
    ordered.push(trimmed);
  };
  const defaultID = apiConnection.family === 'openai-compatibility' ? apiConnection.account_id : undefined;
  if (apiConnection.key_entries?.length) {
    for (const entry of apiConnection.key_entries) {
      push(entry.account_id?.trim() || defaultID);
    }
  } else if (apiConnection.key_account_ids?.length) {
    for (const id of apiConnection.key_account_ids) push(id);
  }
  if (ordered.length === 0) push(defaultID);
  return ordered;
}

/**
 * Per-key logical account lines for the key-count badge tooltip when any key carries an
 * effective `account-id`. Returns `undefined` when no account ID is configured.
 */
export function apiConnectionKeyAccountItems(
  apiConnection: ProviderItem,
  keyLabel: (index: number) => string,
  formatKeyAccount: (key: string, accountId: string) => string = (key, id) => `${key}: ${id}`,
): string[] | undefined {
  const defaultID = apiConnection.family === 'openai-compatibility' ? apiConnection.account_id?.trim() : '';
  if (apiConnection.key_entries?.length) {
    let hasAny = false;
    const rows = apiConnection.key_entries.map((entry, idx) => {
      const effective = entry.account_id?.trim() || defaultID || '';
      if (effective) hasAny = true;
      const label = keyLabel(idx + 1);
      return effective ? formatKeyAccount(label, effective) : label;
    });
    return hasAny ? rows : undefined;
  }
  const summary = apiConnectionAccountIDs(apiConnection);
  return summary.length > 0 ? summary : undefined;
}

/**
 * Updates one key's `accountId` and explicit operator intent when the operator edits the field.
 * Distinguishes unchanged, inherit, set, and clear so explicit clears survive protocol switches
 * independently of the provider default.
 */
export function editKeyAccountId(
  item: FormKeyItem,
  nextValue: string,
  currentFamily: string,
): FormKeyItem {
  const trimmed = nextValue.trim();
  const stored = item.storedAccountId;
  if (currentFamily === 'openai-compatibility') {
    if (trimmed === '') {
      const action = stored ? 'clear' : 'inherit';
      return { ...item, accountId: nextValue, accountIdAction: action };
    }
    const action = stored !== undefined && trimmed === stored ? 'unchanged' : 'set';
    return { ...item, accountId: nextValue, accountIdAction: action };
  }
  if (trimmed === '') {
    const isFreshNativeBlank = stored === undefined && (item.accountIdAction ?? 'unchanged') === 'unchanged';
    return { ...item, accountId: nextValue, accountIdAction: isFreshNativeBlank ? 'unchanged' : 'clear' };
  }
  const action = stored !== undefined && stored !== '' && trimmed === stored ? 'unchanged' : 'set';
  return { ...item, accountId: nextValue, accountIdAction: action };
}

/**
 * Transitions key drafts when the editor switches between `openai-compatibility` and a native
 * protocol, preserving `unchanged`, `inherit`, `set`, and `clear` states across repeated switches.
 */
export function transitionKeysAccountIDForFamily(
  keys: readonly FormKeyItem[],
  previousFamily: string,
  nextFamily: string,
  providerDefaultAccountID: string,
): FormKeyItem[] {
  if (previousFamily === 'openai-compatibility' && nextFamily !== 'openai-compatibility') {
    const inherited = providerDefaultAccountID.trim();
    return keys.map((item) => {
      const action = item.accountIdAction ?? 'unchanged';
      if (action === 'clear') {
        return { ...item, accountId: '', accountIdAction: 'clear' };
      }
      if (action === 'set' || (item.accountId || '').trim() !== '') {
        return item;
      }
      return { ...item, accountId: inherited, accountIdAction: 'inherit' };
    });
  }
  if (previousFamily !== 'openai-compatibility' && nextFamily === 'openai-compatibility') {
    return keys.map((item) => {
      const action = item.accountIdAction ?? 'unchanged';
      if (action === 'inherit') {
        return { ...item, accountId: '', accountIdAction: 'inherit' };
      }
      if (action === 'clear') {
        return { ...item, accountId: '', accountIdAction: 'clear' };
      }
      return item;
    });
  }
  return [...keys];
}

/**
 * Computes the provider-level `account_id` edit for `openai-compatibility` saves and for
 * compatibility -> native protocol moves where the operator changed the provider default before
 * switching families. Returns `undefined` when untouched on an existing connection so unrelated
 * saves cannot overwrite a concurrently updated label, and `""` when intentionally cleared.
 */
export function resolveProviderAccountIdEdit(options: {
  draftAccountId: string;
  targetFamily: string;
  editingConnection: Pick<ProviderItem, 'family' | 'account_id'> | null;
}): string | undefined {
  const isSourceCompat = options.editingConnection?.family === 'openai-compatibility';
  if (options.targetFamily !== 'openai-compatibility' && !isSourceCompat) return undefined;
  const trimmed = options.draftAccountId.trim();
  if (!options.editingConnection) {
    return trimmed || undefined;
  }
  const initial = isSourceCompat ? (options.editingConnection.account_id || '').trim() : '';
  return trimmed === initial ? undefined : trimmed;
}

/**
 * Computes one key's `account_id` edit payload from its explicit `accountIdAction`:
 * - `set`: sends trimmed non-empty value
 * - `clear`: sends `""` on native targets (and on compatibility targets when clearing a stored override)
 * - `inherit`: omits `account_id` so CPA's guarded snapshot applies the live override or default
 * - `unchanged`: omits `account_id` on stored keys (and sends `""` only for brand-new keys added
 *   directly on a native form during a compatibility -> native move)
 */
export function resolveKeyAccountIdEdit(
  key: Pick<FormKeyItem, 'accountId' | 'storedAccountId' | 'accountIdAction'>,
  options: {
    isEditing: boolean;
    targetFamily?: string;
    isMovingFromCompatToNative: boolean;
  },
): string | undefined {
  const trimmed = (key.accountId || '').trim();
  const action = key.accountIdAction ?? 'unchanged';
  const isTargetCompat = options.targetFamily === 'openai-compatibility' && !options.isMovingFromCompatToNative;

  if (action === 'set') {
    return trimmed;
  }
  if (action === 'clear') {
    if (isTargetCompat) {
      return key.storedAccountId ? '' : undefined;
    }
    return '';
  }
  if (action === 'inherit') {
    return options.isEditing && (isTargetCompat || options.isMovingFromCompatToNative)
      ? undefined
      : (trimmed || undefined);
  }
  // action === 'unchanged'
  if (!options.isEditing) {
    return trimmed || undefined;
  }
  if (key.storedAccountId === undefined) {
    return options.isMovingFromCompatToNative ? trimmed : (trimmed || undefined);
  }
  return trimmed === key.storedAccountId ? undefined : trimmed;
}

/** The family the protocol filter groups a row under: the registry's id when it resolves. */
export function apiConnectionFamilyKey(apiConnection: ProviderItem): string {
  return matchProviderFamily(apiConnection.family, apiConnection.protocol)?.id ?? (apiConnection.family || apiConnection.protocol || '');
}

/**
 * apiConnectionTrafficById joins the window's per-provider traffic onto the configured rows.
 *
 * A row is credited with what its own keys served, by auth index (`windowCredentials`), never by
 * CPA's family label, which every key of a family and its OAuth channel share. The join is the
 * dashboard's own (`aggregateProviders`) rather than a second matcher: the API Connections page and the
 * dashboard's provider panel therefore always credit a request to the same row.
 * `undefined` means the window could not be read, which the page shows as unknown rather than
 * as zero traffic.
 */
export function apiConnectionTrafficById(
  apiConnections: readonly ProviderItem[],
  windowProviders: readonly WindowProviderTraffic[] | undefined,
  windowCredentials: readonly WindowCredentialTraffic[] = [],
): Map<string, ApiConnectionTraffic> | undefined {
  if (!windowProviders) return undefined;
  const joined = aggregateProviders({
    configuredProviders: [...apiConnections],
    windowProviders: [...windowProviders],
    windowCredentials: [...windowCredentials],
  });
  const traffic = new Map<string, ApiConnectionTraffic>();
  for (const row of joined) {
    if (!row.providerId) continue;
    traffic.set(row.providerId, {
      total: row.total,
      success: row.success,
      successRate: row.successRate,
      buckets: row.buckets,
    });
  }
  return traffic;
}

/**
 * A connection's health, the one verdict the status column, the phone card and the status tiles read.
 *
 * A switched-off connection is the operator's decision, not a fault, so it carries no verdict. A
 * switched-on one is flagged when no key is configured, or marked degraded when its window's
 * success rate falls below the console's healthy band
 * (`successRateTone`), the same band that colours the rate everywhere else.
 */
export type ApiConnectionHealth =
  | { kind: 'disabled' }
  | { kind: 'no-key' }
  | { kind: 'degraded'; tone: 'warn' | 'danger' }
  | { kind: 'healthy' };

export function apiConnectionHealth(apiConnection: ProviderItem, isEnabled: boolean, traffic: ApiConnectionTraffic | undefined): ApiConnectionHealth {
  if (!isEnabled) return { kind: 'disabled' };
  if (apiConnectionKeyCount(apiConnection) === 0) return { kind: 'no-key' };
  const tone = successRateTone(traffic?.successRate);
  if (tone === 'warn' || tone === 'danger') return { kind: 'degraded', tone };
  return { kind: 'healthy' };
}

/** needsAttention answers "is this connection switched on but unable to serve well?". */
export function needsAttention(apiConnection: ProviderItem, isEnabled: boolean, traffic: ApiConnectionTraffic | undefined): boolean {
  const { kind } = apiConnectionHealth(apiConnection, isEnabled, traffic);
  return kind === 'no-key' || kind === 'degraded';
}

/** Whether the search text names the row: its name, endpoint, prefix, account id, id or one of its models. */
export function matchesApiConnectionSearch(apiConnection: ProviderItem, search: string): boolean {
  const needle = search.trim().toLowerCase();
  if (!needle) return true;
  const haystack = [
    apiConnection.name,
    apiConnection.upstream_name,
    apiConnection.id,
    apiConnection.base_url,
    apiConnection.prefix,
    apiConnection.account_id,
    ...apiConnectionAccountIDs(apiConnection),
    ...(apiConnection.model_entries?.flatMap((model) => [model.name, model.alias]) ?? []),
    ...(apiConnection.models ?? []),
  ];
  return haystack.some((value) => typeof value === 'string' && value.toLowerCase().includes(needle));
}

export interface ApiConnectionOverview {
  /** Rows per status tile, counted under the family and search filters. */
  statusCounts: Record<ApiConnectionStatusFilter, number>;
  /** Rows per family, counted under the status and search filters. */
  familyCounts: Record<string, number>;
  visible: ProviderItem[];
}

/**
 * summarizeApiConnections filters the list and counts each facet under the other facets' selection,
 * so a tile or an option reports how many rows choosing it would show.
 */
export function summarizeApiConnections(
  apiConnections: readonly ProviderItem[],
  filters: ApiConnectionListFilters,
  isEnabled: (apiConnection: ProviderItem) => boolean,
  traffic: Map<string, ApiConnectionTraffic> | undefined,
): ApiConnectionOverview {
  const statusCounts: Record<ApiConnectionStatusFilter, number> = { all: 0, active: 0, disabled: 0, attention: 0 };
  const familyCounts: Record<string, number> = {};
  const visible: ProviderItem[] = [];

  for (const apiConnection of apiConnections) {
    if (!matchesApiConnectionSearch(apiConnection, filters.search)) continue;
    const enabled = isEnabled(apiConnection);
    const statuses: ApiConnectionStatusFilter[] = ['all', enabled ? 'active' : 'disabled'];
    if (needsAttention(apiConnection, enabled, traffic?.get(apiConnection.id))) statuses.push('attention');
    const family = apiConnectionFamilyKey(apiConnection);
    const isFamilyMatch = filters.family === 'all' || filters.family === family;
    const isStatusMatch = statuses.includes(filters.status);

    if (isFamilyMatch) {
      for (const status of statuses) statusCounts[status] += 1;
    }
    if (isStatusMatch) familyCounts[family] = (familyCounts[family] ?? 0) + 1;
    if (isFamilyMatch && isStatusMatch) visible.push(apiConnection);
  }

  return { statusCounts, familyCounts, visible };
}

/** The whole list's traffic over the window, or undefined when the window is unknown. */
export function totalApiConnectionTraffic(
  apiConnections: readonly ProviderItem[],
  traffic: Map<string, ApiConnectionTraffic> | undefined,
): Omit<ApiConnectionTraffic, 'buckets'> | undefined {
  if (!traffic) return undefined;
  let total = 0;
  let success = 0;
  for (const apiConnection of apiConnections) {
    const row = traffic.get(apiConnection.id);
    if (!row) continue;
    total += row.total;
    success += row.success;
  }
  return { total, success, successRate: total > 0 ? (success / total) * 100 : null };
}

/**
 * The connection an address names. An auth index follows its connection wherever the list puts it, so
 * it is asked first; an id is a place in CPA's list and a name or a family can be shared, so each
 * answers only where nothing more exact did. An auth index two connections share names neither.
 */
export function findAddressedConnection(connections: readonly ProviderItem[], address: string): ProviderItem | undefined {
  const target = address.trim().toLowerCase();
  const holders = connections.filter(({ auth_index, auth_indexes = [] }) => (
    [auth_index, ...auth_indexes].some((index) => index?.toLowerCase() === target)
  ));
  if (holders.length > 0) return holders.length === 1 ? holders[0] : undefined;
  const namings: ((connection: ProviderItem) => readonly (string | undefined)[])[] = [
    ({ id }) => [id],
    ({ connection_member_ids = [] }) => connection_member_ids,
    ({ name }) => [name],
    ({ upstream_name }) => [upstream_name],
    ({ family }) => [family],
  ];
  for (const naming of namings) {
    const match = connections.find((connection) => naming(connection).some((name) => name?.toLowerCase() === target));
    if (match) return match;
  }
  return undefined;
}
