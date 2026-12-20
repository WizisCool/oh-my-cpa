import type { QueryCache, QueryClient } from '@tanstack/react-query';
import type { ProgressSource } from './progressTasks';

/** Several sources read as one: the union of their ids, which must not collide across sources. */
export function mergeProgressSources(...sources: ProgressSource[]): ProgressSource {
  const routeSubscribers = sources
    .map((source) => source.subscribeRouteChange)
    .filter((fn): fn is NonNullable<ProgressSource['subscribeRouteChange']> => typeof fn === 'function');
  return {
    read() {
      const ids = new Set<string>();
      for (const source of sources) for (const id of source.read()) ids.add(id);
      return ids;
    },
    subscribe(listener) {
      const unsubscribers = sources.map((source) => source.subscribe(listener));
      return () => { for (const unsubscribe of unsubscribers) unsubscribe(); };
    },
    ...(routeSubscribers.length > 0
      ? {
          subscribeRouteChange(listener) {
            const unsubscribers = routeSubscribers.map((subscribe) => subscribe(listener));
            return () => { for (const unsubscribe of unsubscribers) unsubscribe(); };
          },
        }
      : {}),
  };
}

type RefetchInterval = number | false | undefined | ((query: never) => number | false | undefined);
type EnabledOption = boolean | ((query: never) => boolean) | undefined;

const silentBackgroundQueries = new Set<string>();

/**
 * Invalidates a query for background SWR reconciliation without lighting the app-wide top-edge
 * DataProgress bar while cached data is already rendered on screen. If no fetch starts (for
 * example, no active observer), the marker is skipped cleanly; once a fetch begins, the marker
 * clears automatically as soon as fetchStatus returns to idle.
 */
export async function invalidateQueriesSilently(
  queryClient: {
    getQueryCache(): {
      findAll(filters?: { queryKey?: readonly unknown[]; exact?: boolean }): Array<{
        queryHash: string;
        state: { data: unknown; fetchStatus: string };
      }>;
      subscribe(listener: (event: { type?: string; query?: { queryHash: string; state: { fetchStatus: string } } }) => void): () => void;
    };
    invalidateQueries(filters?: { queryKey?: readonly unknown[]; exact?: boolean }): Promise<void>;
  },
  filters: { queryKey: readonly unknown[]; exact?: boolean },
): Promise<void> {
  const cache = queryClient.getQueryCache();
  const candidates = cache
    .findAll(filters)
    .filter((query) => query.state.data !== undefined)
    .map((query) => query.queryHash);

  if (candidates.length === 0) {
    await queryClient.invalidateQueries(filters);
    return;
  }

  const candidateSet = new Set(candidates);
  const startedFetching = new Set<string>();
  for (const hash of candidateSet) {
    silentBackgroundQueries.add(hash);
  }

  const unsubscribe = cache.subscribe((event) => {
    const query = event.query;
    if (!query || !candidateSet.has(query.queryHash) || !silentBackgroundQueries.has(query.queryHash)) return;
    if (query.state.fetchStatus === 'fetching') {
      startedFetching.add(query.queryHash);
    } else if (startedFetching.has(query.queryHash)) {
      // Only clear once this specific query's background fetch ran and returned to idle.
      silentBackgroundQueries.delete(query.queryHash);
    }
  });

  try {
    await queryClient.invalidateQueries(filters);
  } finally {
    unsubscribe();
    for (const query of cache.findAll(filters)) {
      if (query.state.fetchStatus !== 'fetching') {
        silentBackgroundQueries.delete(query.queryHash);
      }
    }
  }
}

export interface ProgressQueryMeta {
  silent?: boolean;
  routeKey?: string;
}

export interface ProgressQueryObserver {
  options: {
    enabled?: EnabledOption;
    refetchInterval?: RefetchInterval;
    meta?: ProgressQueryMeta;
  };
}

/** The slice of a query the bar reads; structural so the policy is tested without a client. */
export interface ProgressQuery {
  queryHash: string;
  meta?: ProgressQueryMeta;
  state: { status: string; fetchStatus: string; data: unknown; isInvalidated: boolean };
  observers: ReadonlyArray<ProgressQueryObserver>;
}

/**
 * Wraps a `QueryClient` so every query observer mounted under a cached `HotRouteSlot` carries
 * `meta.routeKey` automatically, without altering cache storage or requiring per-query annotations.
 * Methods are bound lazily to the real client so private class fields (`#queryCache`) remain valid.
 */
export function createRouteScopedQueryClient(client: QueryClient, routeKey: string): QueryClient {
  const defaultMeta = Object.freeze({ routeKey });
  const silentMeta = Object.freeze({ silent: true, routeKey });
  const loudMeta = Object.freeze({ silent: false, routeKey });
  const boundMethods = new Map<PropertyKey, unknown>();

  const defaultQueryOptions: QueryClient['defaultQueryOptions'] = (options) => {
    const defaulted = client.defaultQueryOptions(options);
    const existingMeta = defaulted.meta as Record<string, unknown> | undefined;
    if (existingMeta && existingMeta.routeKey === routeKey) {
      return defaulted;
    }
    let nextMeta: Record<string, unknown>;
    if (!existingMeta) {
      nextMeta = defaultMeta;
    } else if (Object.keys(existingMeta).length === 1 && 'silent' in existingMeta) {
      nextMeta = existingMeta.silent ? silentMeta : loudMeta;
    } else {
      nextMeta = { ...existingMeta, routeKey };
    }
    return { ...defaulted, meta: nextMeta };
  };

  return new Proxy(client, {
    get(target, prop) {
      if (prop === 'defaultQueryOptions') return defaultQueryOptions;
      if (boundMethods.has(prop)) return boundMethods.get(prop);
      const value = Reflect.get(target, prop, target);
      if (typeof value === 'function') {
        const bound = value.bind(target);
        boundMethods.set(prop, bound);
        return bound;
      }
      return value;
    },
  });
}

function isObserverEnabled(query: ProgressQuery, observer: ProgressQueryObserver): boolean {
  const { enabled } = observer.options;
  if (typeof enabled === 'function') return enabled(query as never) !== false;
  return enabled !== false;
}

/** Whether any visible reader re-reads this query on a timer right now. */
function isPolledBy(query: ProgressQuery, observers: readonly ProgressQueryObserver[]): boolean {
  return observers.some(({ options: { refetchInterval } }) => {
    const interval = typeof refetchInterval === 'function' ? refetchInterval(query as never) : refetchInterval;
    return typeof interval === 'number' && interval > 0;
  });
}

/**
 * Whether a fetch is work the reader is waiting on.
 *
 * Only queries observed by an enabled reader on the currently active route (or unscoped shell
 * readers) count: speculative prefetches, unsubscribed parked routes (`observers.length === 0`),
 * and observers belonging exclusively to hidden `HotRouteSlot`s never raise the global bar.
 *
 * `meta.silent` is evaluated per visible observer rather than via TanStack Query's last-writer-wins
 * `query.meta`, so a shared key (such as `management-auth-files` or `management-plugins`) remains
 * silent on a route whose observer marks it silent even after another route mounted a non-silent
 * observer on the same key.
 */
export function isQueryProgressWork(query: ProgressQuery, activeRouteKey?: string): boolean {
  if (query.state.fetchStatus !== 'fetching') {
    return false;
  }
  if (silentBackgroundQueries.has(query.queryHash) && query.state.data !== undefined) {
    return false;
  }
  const visibleObservers = query.observers.filter((observer) => {
    if (!isObserverEnabled(query, observer)) return false;
    const ownerRoute = observer.options.meta?.routeKey;
    return !activeRouteKey || !ownerRoute || ownerRoute === activeRouteKey;
  });
  if (visibleObservers.length === 0) {
    return false;
  }
  if (visibleObservers.every((observer) => observer.options.meta?.silent === true)) {
    return false;
  }
  const { data, isInvalidated, status } = query.state;
  return data === undefined || (isInvalidated && status === 'success') || !isPolledBy(query, visibleObservers);
}

export interface QueryProgressSourceOptions {
  getActiveRouteKey?: () => string | undefined;
  subscribeRouteChange?: (listener: () => void) => () => void;
}

/** The queries the bar counts, by hash. */
export function queryProgressSource(
  cache: Pick<QueryCache, 'subscribe'> & { getAll(): ProgressQuery[] },
  options?: QueryProgressSourceOptions,
): ProgressSource {
  return {
    read() {
      const activeRouteKey = options?.getActiveRouteKey?.();
      const ids = new Set<string>();
      for (const query of cache.getAll()) {
        if (isQueryProgressWork(query, activeRouteKey)) ids.add(`query:${query.queryHash}`);
      }
      return ids;
    },
    subscribe: (listener) => cache.subscribe(listener),
    ...(options?.subscribeRouteChange ? { subscribeRouteChange: options.subscribeRouteChange } : {}),
  };
}
