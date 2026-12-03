import type { ProviderItem } from '../../types/providers';
import { matchProviderFamily } from '../../types/providerFamilies';
import { successRateTone } from '../../types/usageEventMetrics';
import { aggregateProviders } from '../dashboard/dashboardProvidersLogic';
import type { TrafficBucket, WindowCredentialTraffic, WindowProviderTraffic } from '../../types/dashboard';

/** The status tiles, in reading order; each one is also the list's status filter. */
export const PROVIDER_STATUS_FILTERS = ['all', 'active', 'disabled', 'attention'] as const;
export type ProviderStatusFilter = (typeof PROVIDER_STATUS_FILTERS)[number];

/** One provider's traffic over the page's window. */
export interface ProviderTraffic {
  total: number;
  success: number;
  /** 0-100, or null when the window served nothing. */
  successRate: number | null;
  /** The same traffic per bucket of the window's grid, ascending, idle buckets omitted. */
  buckets: TrafficBucket[];
}

export interface ProviderListFilters {
  status: ProviderStatusFilter;
  /** A family id from `PROVIDER_FAMILIES`, the row's raw family otherwise, or `all`. */
  family: string;
  search: string;
}

export const DEFAULT_PROVIDER_FILTERS: ProviderListFilters = { status: 'all', family: 'all', search: '' };

/** The list's orders: the operator's dragged order, or CPA's routing priority, highest first. */
export const PROVIDER_SORTS = ['custom', 'priority-desc'] as const;
export type ProviderSortKey = (typeof PROVIDER_SORTS)[number];

/** The list's stored view. Filters stay per visit; the order is how the operator reads the list. */
export interface ProviderListView {
  sort: ProviderSortKey;
}

export const DEFAULT_PROVIDER_LIST_VIEW: ProviderListView = { sort: 'custom' };

export function parseProviderListView(raw: unknown): ProviderListView | undefined {
  if (raw === null || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const sort = (raw as Record<string, unknown>).sort;
  return { sort: PROVIDER_SORTS.find((key) => key === sort) ?? DEFAULT_PROVIDER_LIST_VIEW.sort };
}

/**
 * sortProviders orders an already custom-ordered list. Rows of equal priority keep that order, so
 * the operator's arrangement still decides within a priority. A row without a priority is CPA's
 * default, 0.
 */
export function sortProviders(providers: readonly ProviderItem[], sort: ProviderSortKey): ProviderItem[] {
  if (sort === 'custom') return [...providers];
  return [...providers].sort((left, right) => (right.priority ?? 0) - (left.priority ?? 0));
}

/** A model a row publishes: the name a client requests, and the request model it maps onto. */
export interface ProviderCallPoint {
  name: string;
  /** The request model behind an alias; absent when the entry publishes that model as itself. */
  upstream?: string;
}

/**
 * providerCallPoints lists what a provider publishes to clients, one entry per configured model:
 * its alias when it has one, else its request model. The request model follows an alias, because
 * the pair is what the entry maps and several entries can publish one upstream model under
 * different aliases.
 */
export function providerCallPoints(provider: ProviderItem): ProviderCallPoint[] {
  if (provider.model_entries?.length) {
    return provider.model_entries.map(({ alias, name }) => {
      const callPoint = alias || name;
      return callPoint === name ? { name: callPoint } : { name: callPoint, upstream: name };
    });
  }
  return (provider.models ?? []).map((name) => ({ name }));
}

export function providerKeyCount(provider: ProviderItem): number {
  return provider.key_entries?.length || (provider.key_configured ? 1 : 0);
}

export function providerHeaderCount(provider: ProviderItem): number {
  return provider.headers ? Object.keys(provider.headers).length : 0;
}

/** The family the protocol filter groups a row under: the registry's id when it resolves. */
export function providerFamilyKey(provider: ProviderItem): string {
  return matchProviderFamily(provider.family, provider.protocol)?.id ?? (provider.family || provider.protocol || '');
}

/**
 * providerTrafficById joins the window's per-provider traffic onto the configured rows.
 *
 * A row is credited with what its own keys served, by auth index (`windowCredentials`), never by
 * CPA's family label, which every key of a family and its OAuth channel share. The join is the
 * dashboard's own (`aggregateProviders`) rather than a second matcher: the providers page and the
 * dashboard's provider panel therefore always credit a request to the same row.
 * `undefined` means the window could not be read, which the page shows as unknown rather than
 * as zero traffic.
 */
export function providerTrafficById(
  providers: readonly ProviderItem[],
  windowProviders: readonly WindowProviderTraffic[] | undefined,
  windowCredentials: readonly WindowCredentialTraffic[] = [],
): Map<string, ProviderTraffic> | undefined {
  if (!windowProviders) return undefined;
  const joined = aggregateProviders({
    configuredProviders: [...providers],
    windowProviders: [...windowProviders],
    windowCredentials: [...windowCredentials],
  });
  const traffic = new Map<string, ProviderTraffic>();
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
 * A provider's health, the one verdict the status column, the phone card and the status tiles read.
 *
 * A switched-off provider is the operator's decision, not a fault, so it carries no verdict. A
 * switched-on one is unable to serve when it holds no key - CPA has nothing to authenticate with -
 * and degraded when its window's success rate falls below the console's healthy band
 * (`successRateTone`), the same band that colours the rate everywhere else.
 */
export type ProviderHealth =
  | { kind: 'disabled' }
  | { kind: 'no-key' }
  | { kind: 'degraded'; tone: 'warn' | 'danger' }
  | { kind: 'healthy' };

export function providerHealth(provider: ProviderItem, isEnabled: boolean, traffic: ProviderTraffic | undefined): ProviderHealth {
  if (!isEnabled) return { kind: 'disabled' };
  if (providerKeyCount(provider) === 0) return { kind: 'no-key' };
  const tone = successRateTone(traffic?.successRate);
  if (tone === 'warn' || tone === 'danger') return { kind: 'degraded', tone };
  return { kind: 'healthy' };
}

/** needsAttention answers "is this provider switched on but unable to serve well?". */
export function needsAttention(provider: ProviderItem, isEnabled: boolean, traffic: ProviderTraffic | undefined): boolean {
  const { kind } = providerHealth(provider, isEnabled, traffic);
  return kind === 'no-key' || kind === 'degraded';
}

/** Whether the search text names the row: its name, endpoint, prefix, id or one of its models. */
export function matchesProviderSearch(provider: ProviderItem, search: string): boolean {
  const needle = search.trim().toLowerCase();
  if (!needle) return true;
  const haystack = [
    provider.name,
    provider.upstream_name,
    provider.id,
    provider.base_url,
    provider.prefix,
    ...(provider.model_entries?.flatMap((model) => [model.name, model.alias]) ?? []),
    ...(provider.models ?? []),
  ];
  return haystack.some((value) => typeof value === 'string' && value.toLowerCase().includes(needle));
}

export interface ProviderOverview {
  /** Rows per status tile, counted under the family and search filters. */
  statusCounts: Record<ProviderStatusFilter, number>;
  /** Rows per family, counted under the status and search filters. */
  familyCounts: Record<string, number>;
  visible: ProviderItem[];
}

/**
 * summarizeProviders filters the list and counts each facet under the other facets' selection,
 * so a tile or an option reports how many rows choosing it would show.
 */
export function summarizeProviders(
  providers: readonly ProviderItem[],
  filters: ProviderListFilters,
  isEnabled: (provider: ProviderItem) => boolean,
  traffic: Map<string, ProviderTraffic> | undefined,
): ProviderOverview {
  const statusCounts: Record<ProviderStatusFilter, number> = { all: 0, active: 0, disabled: 0, attention: 0 };
  const familyCounts: Record<string, number> = {};
  const visible: ProviderItem[] = [];

  for (const provider of providers) {
    if (!matchesProviderSearch(provider, filters.search)) continue;
    const enabled = isEnabled(provider);
    const statuses: ProviderStatusFilter[] = ['all', enabled ? 'active' : 'disabled'];
    if (needsAttention(provider, enabled, traffic?.get(provider.id))) statuses.push('attention');
    const family = providerFamilyKey(provider);
    const isFamilyMatch = filters.family === 'all' || filters.family === family;
    const isStatusMatch = statuses.includes(filters.status);

    if (isFamilyMatch) {
      for (const status of statuses) statusCounts[status] += 1;
    }
    if (isStatusMatch) familyCounts[family] = (familyCounts[family] ?? 0) + 1;
    if (isFamilyMatch && isStatusMatch) visible.push(provider);
  }

  return { statusCounts, familyCounts, visible };
}

/** The whole list's traffic over the window, or undefined when the window is unknown. */
export function totalProviderTraffic(
  providers: readonly ProviderItem[],
  traffic: Map<string, ProviderTraffic> | undefined,
): Omit<ProviderTraffic, 'buckets'> | undefined {
  if (!traffic) return undefined;
  let total = 0;
  let success = 0;
  for (const provider of providers) {
    const row = traffic.get(provider.id);
    if (!row) continue;
    total += row.total;
    success += row.success;
  }
  return { total, success, successRate: total > 0 ? (success / total) * 100 : null };
}
