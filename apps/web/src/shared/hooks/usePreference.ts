import { useT } from '../i18n';
import React from 'react';
import { useQuery, useQueryClient, type QueryCache, type QueryClient } from '@tanstack/react-query';
import {
  api,
  apiErrorCode,
  describeError,
  getPreferencesResponseLayoutRevision,
  hasPreferencesResponseLayoutRevision,
  PARTIAL_PREFERENCE_RECONCILE_OPT,
  recordProviderLayoutRevision,
} from '../api/client';
import { QUERY_KEYS } from '../api/queryKeys';
import { useToast } from '../components/feedback';

export interface Preference<T> {
  value: T;
  /** False until the stored value has been read, so a page can wait instead of painting a default and correcting it. */
  ready: boolean;
  /**
   * True once the stored document has been read. Unlike `ready`, a failed read leaves it false:
   * a caller whose write is derived from the stored value must not build one on the fallback.
   */
  loaded: boolean;
  error?: unknown;
  retry: () => void;
  set: (next: T) => Promise<PreferenceWrite>;
}

/**
 * The outcome of one write, so a caller can tell a saved value from an optimistically shown one.
 *
 * A rejection would be the tidier shape, but this hook is used by callers that have nothing to do with
 * the result, and a rejected promise nobody handles is a console error rather than a signal. Reporting
 * it instead means the callers that care can wait, and the ones that do not are unchanged.
 */
export interface PreferenceWrite {
  ok: boolean;
}

const writeQueues = new Map<string, Promise<void>>();
const writeSeq = new Map<string, number>();
/**
 * The last value the server is known to hold for a key with writes queued, recorded when its
 * queue starts and advanced by each saved write; boxed so a key absent on the server is a known value.
 */
const confirmedValues = new Map<string, { value: unknown }>();
const deferredReconcileKeys = new WeakMap<QueryCache, Set<string>>();
const pendingReconcileKeys = new WeakMap<QueryCache, Set<string>>();
const reconcileGeneration = new WeakMap<QueryCache, number>();
const activeReconcilePromise = new WeakMap<QueryCache, Promise<boolean>>();

/**
 * Sentinel `dataUpdatedAt` value stored on `['preferences']` when the cache entry was created
 * only by optimistic local writes before any server preference read succeeded. Any real server
 * fetch or test seed writes a real wall-clock timestamp (`Date.now()`), flipping `loaded` true.
 */
const UNLOADED_PREFERENCES_TIMESTAMP = 1;

function isPreferencesCacheUnloaded(queryClient: QueryClient): boolean {
  const state = queryClient.getQueryState(QUERY_KEYS.preferences);
  return !state?.data || state.dataUpdatedAt === UNLOADED_PREFERENCES_TIMESTAMP;
}

function readPreferencesLoaded(queryClient: QueryClient): boolean {
  const state = queryClient.getQueryState(QUERY_KEYS.preferences);
  return state?.status === 'success' && state.dataUpdatedAt !== UNLOADED_PREFERENCES_TIMESTAMP;
}

function useIsPreferencesLoaded(queryClient: QueryClient): boolean {
  const subscribe = React.useCallback(
    (onStoreChange: () => void) =>
      queryClient.getQueryCache().subscribe((event) => {
        // Ignore observer-lifecycle events (`observerResultsUpdated`, `observerAdded`, etc.),
        // which TanStack Query dispatches synchronously during child renders.
        if (
          (event.type === 'updated' || event.type === 'removed') &&
          event.query.queryKey.length === 1 &&
          event.query.queryKey[0] === 'preferences'
        ) {
          onStoreChange();
        }
      }),
    [queryClient],
  );
  const getSnapshot = React.useCallback(() => readPreferencesLoaded(queryClient), [queryClient]);
  return React.useSyncExternalStore(subscribe, getSnapshot, () => false);
}

function queueDeferredReconcile(queryClient: QueryClient, key: string): void {
  const cache = queryClient.getQueryCache();
  let keys = deferredReconcileKeys.get(cache);
  if (!keys) {
    keys = new Set<string>();
    deferredReconcileKeys.set(cache, keys);
  }
  keys.add(key);
}

function arePreferenceValuesEqual(left: unknown, right: unknown): boolean {
  if (Object.is(left, right)) return true;
  if (typeof left !== typeof right || left === null || right === null) return false;
  if (typeof left !== 'object') return false;
  if (Array.isArray(left) || Array.isArray(right)) {
    if (!Array.isArray(left) || !Array.isArray(right) || left.length !== right.length) return false;
    return left.every((item, index) => arePreferenceValuesEqual(item, right[index]));
  }
  const leftObj = left as Record<string, unknown>;
  const rightObj = right as Record<string, unknown>;
  const leftKeys = Object.keys(leftObj);
  const rightKeys = Object.keys(rightObj);
  if (leftKeys.length !== rightKeys.length) return false;
  return leftKeys.every(
    (prop) => Object.prototype.hasOwnProperty.call(rightObj, prop) && arePreferenceValuesEqual(leftObj[prop], rightObj[prop]),
  );
}

export interface ReconcilePreferenceOptions {
  /** Load the preference document when the cache has not been populated yet. */
  loadIfMissing?: boolean;
  /** Subset of requested keys that must be freshly applied for the call to return true. */
  requiredKeys?: readonly string[];
}

/**
 * Reconciles selected server-side preference keys into the preferences cache without
 * overwriting unrelated keys or any key whose local write is currently in flight.
 *
 * Returns true only when every required key (defaulting to all requested keys) was
 * freshly applied from a non-superseded server read; returns false when the cache was
 * absent (unless `loadIfMissing` is set), the read failed, or any required key had to
 * be deferred behind a local write.
 */
export async function reconcilePreferenceKeys(
  queryClient: QueryClient,
  keys: readonly string[],
  options: ReconcilePreferenceOptions = {},
  depth = 0,
): Promise<boolean> {
  if (keys.length === 0) return true;
  const requestedKeys = Array.from(new Set(keys));
  const requiredKeys = options.requiredKeys
    ? Array.from(new Set(options.requiredKeys))
    : requestedKeys;
  const initialCached = queryClient.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences);
  const canPopulateMissing = Boolean(options.loadIfMissing);
  if (!initialCached && !canPopulateMissing) return false;

  const cache = queryClient.getQueryCache();
  let activeSet = pendingReconcileKeys.get(cache);
  if (!activeSet) {
    activeSet = new Set<string>();
    pendingReconcileKeys.set(cache, activeSet);
  }
  for (const key of requestedKeys) activeSet.add(key);

  const idleKeys: string[] = [];
  let hasDeferredRequiredKey = false;
  for (const key of activeSet) {
    if (writeQueues.has(key)) {
      queueDeferredReconcile(queryClient, key);
      if (requiredKeys.includes(key)) {
        hasDeferredRequiredKey = true;
      }
    } else {
      idleKeys.push(key);
    }
  }
  if (idleKeys.length === 0) {
    activeSet.clear();
    return !hasDeferredRequiredKey && requiredKeys.length === 0;
  }

  const generation = (reconcileGeneration.get(cache) ?? 0) + 1;
  reconcileGeneration.set(cache, generation);

  const seqBefore = new Map<string, number>();
  const snapshotBefore = new Map<string, unknown>();
  for (const key of idleKeys) {
    seqBefore.set(key, writeSeq.get(key) ?? 0);
    snapshotBefore.set(key, initialCached?.[key]);
  }

  let runPromise!: Promise<boolean>;
  runPromise = (async (): Promise<boolean> => {
    let fresh: Record<string, unknown>;
    try {
      fresh = await api.getCorePreferences(PARTIAL_PREFERENCE_RECONCILE_OPT);
    } catch {
      if (reconcileGeneration.get(cache) === generation) {
        activeSet.clear();
      }
      return false;
    }

    if (reconcileGeneration.get(cache) !== generation) {
      // A newer reconcile superseded this fetch and inherited our pending keys in
      // activeSet. Wait for that newer reconcile so callers never read stale cache
      // before the newer response lands.
      const newer = activeReconcilePromise.get(cache);
      if (newer && newer !== runPromise) {
        const newerApplied = await newer;
        return newerApplied && !hasDeferredRequiredKey;
      }
      return false;
    }
    activeSet.clear();

    const retryLater: string[] = [];
    const appliedKeys = new Set<string>();
    const wasUnloaded = isPreferencesCacheUnloaded(queryClient);
    const shouldHydrateAll = canPopulateMissing && wasUnloaded;
    let hydratedAll = shouldHydrateAll;
    queryClient.setQueryData<Record<string, unknown>>(
      QUERY_KEYS.preferences,
      (cached) => {
        if (!cached) {
          if (!canPopulateMissing) return cached;
          hydratedAll = true;
          for (const key of idleKeys) appliedKeys.add(key);
          return { ...fresh };
        }
        let next: Record<string, unknown> | undefined = shouldHydrateAll ? { ...fresh, ...cached } : undefined;
        for (const key of idleKeys) {
          const localWriteStarted =
            writeQueues.has(key) ||
            (writeSeq.get(key) ?? 0) !== seqBefore.get(key) ||
            !arePreferenceValuesEqual(cached[key], snapshotBefore.get(key));
          if (localWriteStarted) {
            if (writeQueues.has(key)) {
              queueDeferredReconcile(queryClient, key);
            } else {
              retryLater.push(key);
            }
            continue;
          }
          appliedKeys.add(key);
          const freshValue = fresh[key];
          if (!arePreferenceValuesEqual(cached[key], freshValue)) {
            next ??= { ...cached };
            if (freshValue === undefined) {
              delete next[key];
            } else {
              next[key] = freshValue;
            }
          }
        }
        return next ?? cached;
      },
      wasUnloaded && !shouldHydrateAll ? { updatedAt: UNLOADED_PREFERENCES_TIMESTAMP } : undefined,
    );
    if (hasPreferencesResponseLayoutRevision(fresh)) {
      const layoutRevision = getPreferencesResponseLayoutRevision(fresh);
      if (hydratedAll) {
        recordProviderLayoutRevision('all', layoutRevision);
      } else if (appliedKeys.size > 0) {
        recordProviderLayoutRevision(appliedKeys, layoutRevision);
      }
    }

    let retryOk = true;
    const requiredRetries = retryLater.filter((key) => requiredKeys.includes(key));
    if (retryLater.length > 0) {
      if (depth < 1) {
        const retryResult = await reconcilePreferenceKeys(
          queryClient,
          retryLater,
          { ...options, requiredKeys: requiredRetries },
          depth + 1,
        );
        if (requiredRetries.length > 0) {
          retryOk = retryResult;
        }
      } else if (requiredRetries.length > 0) {
        retryOk = false;
      }
    }
    if (hasDeferredRequiredKey || !retryOk) {
      return false;
    }
    return requiredKeys.every((key) => appliedKeys.has(key) || requiredRetries.includes(key));
  })();

  activeReconcilePromise.set(cache, runPromise);
  try {
    return await runPromise;
  } finally {
    if (activeReconcilePromise.get(cache) === runPromise) {
      activeReconcilePromise.delete(cache);
    }
  }
}

/**
 * usePreference reads and writes one server-stored console preference.
 *
 * These live in the database rather than in browser storage on purpose: an
 * incognito window, a browser data reset, a service restart and a container
 * rebuild all drop local browser storage, and an operator's chosen view should
 * survive them all. The write is optimistic into the shared query cache, so the
 * control answers on the frame it was used; writes are serialized per key so
 * rapid concurrent updates never arrive out of order at the server.
 */
export function usePreference<T>(
  key: string,
  fallback: T,
  parse: (raw: unknown) => T | undefined,
): Preference<T> {
  const toast = useToast();
  const t = useT();
  const queryClient = useQueryClient();
  const selectPreference = React.useCallback((preferences: Record<string, unknown>) => preferences[key], [key]);
  const { data: raw, isPending, isError, error, refetch } = useQuery({
    queryKey: ['preferences'],
    queryFn: api.getCorePreferences,
    select: selectPreference,
    staleTime: Infinity,
    meta: { silent: true },
  });
  const loaded = useIsPreferencesLoaded(queryClient);
  const retry = React.useCallback(() => {
    void refetch();
  }, [refetch]);

  // The parsed value must be reference-stable across renders. Callers feed it
  // straight into effect deps (e.g. the request-events column widths sync
  // `setColWidths(pref)` on change); a fresh object per render there turned
  // every render into the next effect run — an idle render loop that
  // re-reconciles the whole page (list, toolbar and the detail drawer)
  // hundreds of times per second without ever writing to the DOM. This
  // requires object-valued fallbacks and catch-free parsers to live at module
  // scope (see call sites); inline closures would defeat the memo.
  const stored = React.useMemo(() => parse(raw), [key, raw, parse]);
  const value = stored ?? fallback;

  const set = React.useCallback((next: T) => {
    // With no write in flight the cache holds the server's value, captured before the optimistic
    // write replaces it. A write queued behind others must not capture the cache: it holds an
    // earlier write's optimistic value, which the server may still refuse.
    if (!writeQueues.has(key)) {
      confirmedValues.set(key, { value: queryClient.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences)?.[key] });
    }
    const preserveUnloaded = isPreferencesCacheUnloaded(queryClient);
    queryClient.setQueryData<Record<string, unknown>>(
      QUERY_KEYS.preferences,
      (cached) => ({
        ...(cached ?? {}),
        [key]: next,
      }),
      preserveUnloaded ? { updatedAt: UNLOADED_PREFERENCES_TIMESTAMP } : undefined,
    );
    writeSeq.set(key, (writeSeq.get(key) ?? 0) + 1);
    const previousPromise = writeQueues.get(key) ?? Promise.resolve();
    let ok = true;
    const nextPromise = previousPromise
      .catch(() => {})
      .then(() => api.putPreference(key, next))
      .then(() => {
        confirmedValues.set(key, { value: next });
      })
      .catch((err: unknown) => {
        ok = false;
        const code = apiErrorCode(err) || describeError(err);
        const iconErrorKey = code === 'custom_icon_not_found' ? 'icons.error_missing' : code === 'custom_icon_invalid_name' ? 'icons.error_name' : undefined;
        const fontErrorKey = code === 'font_not_found' || code === 'font_invalid_reference' ? 'omc.font_error_missing' : undefined;
        const settingErrorKey = code === 'invalid_timezone'
          ? 'omc.timezone_invalid'
          : code === 'display_currency_unavailable'
            ? 'omc.exchange_missing'
          : code === 'invalid_quota_auto_refresh'
            ? 'omc.quota_auto_refresh_invalid'
            : code === 'invalid_quota_auto_pause'
              ? 'auto_pause.invalid'
              : code === 'invalid_update_check'
                ? 'omc.update_check_invalid'
                : code === 'invalid_exchange_rate_refresh'
                  ? 'omc.exchange_rate_refresh_invalid'
                  : iconErrorKey ?? fontErrorKey;
        toast.error(settingErrorKey ? t(settingErrorKey) : describeError(err));
        if (code === 'provider_stale_identity') {
          queueDeferredReconcile(queryClient, key);
        }
        // Put the control back to the last saved value. Without this the optimistic value
        // stays in the cache while the server still holds the old one, and
        // because these preferences never auto-refetch (`staleTime: Infinity`)
        // the console would keep showing a setting that was never saved - a
        // failure reported in a toast and contradicted by the control itself.
        //
        // Only when no newer write has been queued behind this one: that write
        // has already replaced the cache with its own optimistic value, and
        // rolling back now would erase the operator's latest intent - the
        // failure it may also report is the one that decides.
        //
        // And deliberately not by invalidating `['preferences']` instead: the
        // whole preference document is one cache entry, so a refetch would also
        // overwrite every *other* key's in-flight optimistic write with the
        // server's older value - trading this control's honesty for a flicker in
        // controls this write never touched.
        const confirmed = confirmedValues.get(key);
        if (writeQueues.get(key) === nextPromise && confirmed) {
          const rollbackUnloaded = isPreferencesCacheUnloaded(queryClient);
          queryClient.setQueryData<Record<string, unknown>>(
            QUERY_KEYS.preferences,
            (cached) => {
              const restored = { ...(cached ?? {}) };
              if (confirmed.value === undefined) {
                delete restored[key];
              } else {
                restored[key] = confirmed.value;
              }
              return restored;
            },
            rollbackUnloaded ? { updatedAt: UNLOADED_PREFERENCES_TIMESTAMP } : undefined,
          );
        }
      })
      .finally(() => {
        if (writeQueues.get(key) === nextPromise) {
          writeQueues.delete(key);
          confirmedValues.delete(key);
          const deferred = deferredReconcileKeys.get(queryClient.getQueryCache());
          if (deferred?.delete(key)) {
            void reconcilePreferenceKeys(queryClient, [key]);
          }
        }
      });
    writeQueues.set(key, nextPromise);
    // The queue holds the write itself; the caller gets the outcome of it. Reading `ok` when this
    // resolves is safe because the flag is set by the catch that has to have run first.
    return nextPromise.then(() => ({ ok }));
  }, [key, toast, queryClient, t]);

  return { value, ready: !isPending || isError, loaded, error: isError ? error : undefined, retry, set };
}

/**
 * useKeyedPreference reads and writes a single heavy server-persisted preference
 * (such as `playground_session` or `playground_presets`) on demand through
 * `GET /api/v1/preferences/{key}` so it never bloats the global preferences document
 * or HTML bootstrap snapshots for unrelated routes.
 */
export function useKeyedPreference<T>(
  key: string,
  fallback: T,
  parse: (raw: unknown) => T | undefined,
): Preference<T> {
  const toast = useToast();
  const t = useT();
  const queryClient = useQueryClient();
  const queryKey = React.useMemo(() => ['preference', key] as const, [key]);
  const { data, isPending, isError, error, refetch } = useQuery({
    queryKey,
    queryFn: () => api.getPreference(key),
    staleTime: Infinity,
    meta: { silent: true },
  });
  const loaded = React.useMemo(() => {
    const state = queryClient.getQueryState(queryKey);
    return state?.status === 'success' && state.dataUpdatedAt !== UNLOADED_PREFERENCES_TIMESTAMP;
  }, [queryClient, queryKey, data, isPending, isError]);
  const retry = React.useCallback(() => {
    void refetch();
  }, [refetch]);

  const raw = data?.found ? data.value : undefined;
  const stored = React.useMemo(() => parse(raw), [key, raw, parse]);
  const value = stored ?? fallback;

  const set = React.useCallback((next: T) => {
    if (!writeQueues.has(key)) {
      const existing = queryClient.getQueryData<{ found: boolean; value: unknown }>(queryKey);
      confirmedValues.set(key, { value: existing?.found ? existing.value : undefined });
    }
    const state = queryClient.getQueryState(queryKey);
    const preserveUnloaded = !state?.data || state.dataUpdatedAt === UNLOADED_PREFERENCES_TIMESTAMP;
    queryClient.setQueryData<{ found: boolean; value: unknown }>(
      queryKey,
      { found: true, value: next },
      preserveUnloaded ? { updatedAt: UNLOADED_PREFERENCES_TIMESTAMP } : undefined,
    );
    writeSeq.set(key, (writeSeq.get(key) ?? 0) + 1);
    const previousPromise = writeQueues.get(key) ?? Promise.resolve();
    let ok = true;
    const nextPromise = previousPromise
      .catch(() => {})
      .then(() => api.putPreference(key, next))
      .then(() => {
        confirmedValues.set(key, { value: next });
      })
      .catch((err: unknown) => {
        ok = false;
        toast.error(describeError(err));
        const confirmed = confirmedValues.get(key);
        if (writeQueues.get(key) === nextPromise && confirmed) {
          const rollbackState = queryClient.getQueryState(queryKey);
          const rollbackUnloaded = !rollbackState?.data || rollbackState.dataUpdatedAt === UNLOADED_PREFERENCES_TIMESTAMP;
          queryClient.setQueryData<{ found: boolean; value: unknown }>(
            queryKey,
            confirmed.value === undefined ? { found: false, value: undefined } : { found: true, value: confirmed.value },
            rollbackUnloaded ? { updatedAt: UNLOADED_PREFERENCES_TIMESTAMP } : undefined,
          );
        }
      })
      .finally(() => {
        if (writeQueues.get(key) === nextPromise) {
          writeQueues.delete(key);
          confirmedValues.delete(key);
        }
      });
    writeQueues.set(key, nextPromise);
    return nextPromise.then(() => ({ ok }));
  }, [key, queryClient, queryKey, toast, t]);

  return { value, ready: !isPending || isError, loaded, error: isError ? error : undefined, retry, set };
}
