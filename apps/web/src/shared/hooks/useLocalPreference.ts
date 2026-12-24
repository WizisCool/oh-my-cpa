import React from 'react';
import { QueryClientContext } from '@tanstack/react-query';
import { QUERY_KEYS } from '../api/queryKeys';
import { registerTestResetter } from '../utils/testReset';
import type { Preference, PreferenceWrite } from './usePreference';

/**
 * Prefix for browser-local UI preferences stored in `localStorage`.
 *
 * Security boundary: only non-sensitive device/viewport geometry and transient
 * workspace view/filter preferences belong here. Never store API keys, OAuth
 * tokens, auth files, credentials, or server-wide operational policies under
 * this namespace.
 */
export const LOCAL_PREFERENCE_STORAGE_PREFIX = 'omc:pref:';

/**
 * Pure browser/device UI preferences that persist in `localStorage` rather than
 * writing to SQLite on every click, filter edit, or resize drag. Legacy values
 * stored in SQLite `ui_preferences` prior to this migration are adopted once
 * automatically when `localStorage` has no entry yet.
 */
export const LOCAL_PREFERENCE_KEYS: ReadonlySet<string> = new Set([
  'omc_sidebar_collapsed',
  'omc_sidebar_width',
  'omc_drawer_widths',
  'omc_nav_folded',
  'usage_events_columns',
  'usage_events_view',
  'log_filters',
  'service_log_filters',
  'oauth_management_view_v1',
  'provider_list_view',
  'dashboard_range',
  'insights_range',
  'omc_heatmap_view',
  'omc_models_view',
  'omc_request_model_icons',
  'omc_dashboard_comparison',
  'agent_target',
]);

const memoryFallback = new Map<string, string>();
const listenersByKey = new Map<string, Set<() => void>>();
let isStorageListenerInstalled = false;

export function localPreferenceStorageKey(key: string): string {
  return `${LOCAL_PREFERENCE_STORAGE_PREFIX}${key}`;
}

function notifyKeyListeners(key: string): void {
  const listeners = listenersByKey.get(key);
  if (!listeners) return;
  for (const listener of listeners) listener();
}

function notifyAllListeners(): void {
  for (const listeners of listenersByKey.values()) {
    for (const listener of listeners) listener();
  }
}

function ensureStorageListener(): void {
  if (isStorageListenerInstalled || typeof window === 'undefined') return;
  isStorageListenerInstalled = true;
  window.addEventListener('storage', (event: StorageEvent) => {
    if (event.key === null) {
      memoryFallback.clear();
      notifyAllListeners();
      return;
    }
    if (!event.key.startsWith(LOCAL_PREFERENCE_STORAGE_PREFIX)) return;
    const key = event.key.slice(LOCAL_PREFERENCE_STORAGE_PREFIX.length);
    // Another tab updated localStorage, which is now authoritative for this key.
    memoryFallback.delete(key);
    notifyKeyListeners(key);
  });
}

function subscribeLocalPreference(key: string, listener: () => void): () => void {
  ensureStorageListener();
  let listeners = listenersByKey.get(key);
  if (!listeners) {
    listeners = new Set();
    listenersByKey.set(key, listeners);
  }
  listeners.add(listener);
  return () => {
    listeners?.delete(listener);
    if (listeners && listeners.size === 0) {
      listenersByKey.delete(key);
    }
  };
}

export function readRawLocalPreference(key: string): string | null {
  // Pending in-memory writes (when localStorage.setItem threw) take precedence over
  // stale persisted values until persistence succeeds or another tab updates storage.
  if (memoryFallback.has(key)) {
    return memoryFallback.get(key)!;
  }
  try {
    if (typeof window !== 'undefined' && typeof window.localStorage !== 'undefined') {
      const value = window.localStorage.getItem(localPreferenceStorageKey(key));
      if (value !== null) return value;
    }
  } catch {
    // Fall back to null in restricted browsing contexts when no pending value exists.
  }
  return null;
}

export function readLocalPreferenceValue<T>(
  key: string,
  parse: (raw: unknown) => T | undefined,
): T | undefined {
  const raw = readRawLocalPreference(key);
  if (raw === null) return undefined;
  try {
    return parse(JSON.parse(raw));
  } catch {
    return undefined;
  }
}

export function writeLocalPreferenceValue(key: string, value: unknown): boolean {
  let serialized: string;
  try {
    serialized = JSON.stringify(value);
  } catch {
    return false;
  }
  memoryFallback.set(key, serialized);
  try {
    if (typeof window !== 'undefined' && typeof window.localStorage !== 'undefined') {
      window.localStorage.setItem(localPreferenceStorageKey(key), serialized);
      memoryFallback.delete(key);
    }
  } catch {
    // Keep the value in memoryFallback for the active session when quota or privacy policy blocks writes.
  }
  notifyKeyListeners(key);
  return true;
}

export function removeLocalPreferenceValue(key: string): void {
  memoryFallback.delete(key);
  try {
    if (typeof window !== 'undefined' && typeof window.localStorage !== 'undefined') {
      window.localStorage.removeItem(localPreferenceStorageKey(key));
    }
  } catch {
    // Ignore storage access errors.
  }
  notifyKeyListeners(key);
}

registerTestResetter(() => {
  memoryFallback.clear();
  notifyAllListeners();
});

const NOOP_RETRY = () => undefined;

/**
 * useLocalPreference reads and writes a device-local UI preference in `localStorage`
 * synchronously on frame 0 without network round trips or SQLite writes.
 *
 * When no browser-local value exists yet and the shared server preferences cache
 * holds a legacy value written by an older OMC release, that value is adopted once
 * into `localStorage` so upgrades preserve existing operator layouts seamlessly.
 */
export function useLocalPreference<T>(
  key: string,
  fallback: T,
  parse: (raw: unknown) => T | undefined,
): Preference<T> {
  const queryClient = React.useContext(QueryClientContext);

  const subscribe = React.useCallback(
    (onStoreChange: () => void) => subscribeLocalPreference(key, onStoreChange),
    [key],
  );
  const getSnapshot = React.useCallback(() => readRawLocalPreference(key), [key]);
  const rawLocal = React.useSyncExternalStore(subscribe, getSnapshot, () => null);

  // Only watch legacy server preferences while localStorage has no entry for this key yet.
  const subscribeLegacy = React.useCallback(
    (onStoreChange: () => void) => {
      if (!queryClient || rawLocal !== null) return () => undefined;
      return queryClient.getQueryCache().subscribe((event) => {
        if (
          (event.type === 'updated' || event.type === 'removed') &&
          event.query.queryKey.length === 1 &&
          event.query.queryKey[0] === 'preferences'
        ) {
          onStoreChange();
        }
      });
    },
    [queryClient, rawLocal],
  );
  const getLegacySnapshot = React.useCallback(() => {
    if (!queryClient || rawLocal !== null) return undefined;
    return queryClient.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences)?.[key];
  }, [queryClient, key, rawLocal]);
  const legacyServerRaw = React.useSyncExternalStore(subscribeLegacy, getLegacySnapshot, () => undefined);

  const parsedLocal = React.useMemo(() => {
    if (rawLocal === null) return undefined;
    try {
      return parse(JSON.parse(rawLocal));
    } catch {
      return undefined;
    }
  }, [rawLocal, parse]);

  const parsedLegacy = React.useMemo(() => {
    if (parsedLocal !== undefined || legacyServerRaw === undefined) return undefined;
    return parse(legacyServerRaw);
  }, [parsedLocal, legacyServerRaw, parse]);

  // One-time migration: persist adopted legacy DB values into localStorage so future
  // reloads resolve synchronously on frame 0 even before `/api/v1/preferences` lands.
  React.useEffect(() => {
    if (rawLocal === null && parsedLegacy !== undefined) {
      writeLocalPreferenceValue(key, parsedLegacy);
    }
  }, [key, rawLocal, parsedLegacy]);

  const value = parsedLocal ?? parsedLegacy ?? fallback;

  const set = React.useCallback((next: T): Promise<PreferenceWrite> => {
    writeLocalPreferenceValue(key, next);
    return Promise.resolve({ ok: true });
  }, [key]);

  return {
    value,
    ready: true,
    loaded: true,
    error: undefined,
    retry: NOOP_RETRY,
    set,
  };
}
