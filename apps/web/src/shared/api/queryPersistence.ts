import type { QueryClient, QueryKey } from '@tanstack/react-query';
import { getAppConfig } from '../types/config';
import { isDemoMode } from '../types/demoMode';
import { parseTimeZone, primeTimeZone } from '../utils/time';
import { registerTestResetter } from '../utils/testReset';
import { QUERY_KEYS } from './queryKeys';

/**
 * Strict allowlist browser SWR query persistence (synchronous localStorage shell mirror
 * plus asynchronous IndexedDB snapshot store).
 *
 * Security boundary (default-deny):
 *   - ONLY explicitly allowlisted, strictly secret-free, handwritten-DTO query keys may
 *     enter browser storage.
 *   - Plaintext API keys (`['management-providers', true]`, `['management-client-keys', 'with-keys']`),
 *     raw config YAML (`['management-config-source']`), config backups, CPA credentials,
 *     Agent/Playground conversations, and audit/log tails are NEVER persisted.
 *   - All entries are namespaced by `(basePath, appVersion)`, bounded in age and count,
 *     and wiped immediately on logout or 401/unauthenticated transitions.
 */

export const SWR_SHELL_STORAGE_KEY = 'omc:swr-shell:v1';
export const SWR_IDB_DATABASE_NAME = 'omc-swr-cache-v1';
export const SWR_IDB_STORE_NAME = 'queries';
export const MAX_PERSISTED_QUERY_AGE_MS = 30 * 60_000;
export const MAX_PERSISTED_IDB_ENTRIES = 48;
export const MAX_PERSISTED_ENTRY_BYTES = 2 * 1024 * 1024;
const PERSIST_DEBOUNCE_MS = 300;
const UNLOADED_PREFERENCES_TIMESTAMP = 1;

/** Small shell-critical queries mirrored synchronously in localStorage for 0ms cold paint. */
const SHELL_PERSISTABLE_ROOTS: ReadonlySet<string> = new Set([
  'preferences',
  'health',
  'system-updates',
  'system-repository',
  'pricing-attention',
]);

/** Single-element exact query keys persisted in IndexedDB. */
const IDB_EXACT_SINGLE_ROOTS: ReadonlySet<string> = new Set([
  'management-identity-directory',
  'management-plugins',
  'management-plugin-store',
  'management-overview',
  'management-auth-files',
  'management-quota',
  'management-providers-sanitized',
  'management-routing',
  'management-routing-models',
  'model-square',
  'pricing',
  'pricing-catalog',
  'exchange-rates',
  'fonts',
  'custom-icons',
]);

/** Two-element `[root, stringParam]` analytics/facet keys persisted in IndexedDB. */
const IDB_PARAMETERIZED_STRING_ROOTS: ReadonlySet<string> = new Set([
  'dashboard',
  'dashboard-models',
  'dashboard-token-heatmap',
  'dashboard-providers',
  'insights-cube',
  'insights-rhythm',
  'insights-clients',
  'trends-usage',
  'trends-telemetry',
  'usage-facets',
]);

export interface PersistedQueryEntry {
  readonly id: string;
  readonly namespace: string;
  readonly queryKey: QueryKey;
  readonly data: unknown;
  readonly updatedAt: number;
}

interface ShellStorageEnvelope {
  readonly namespace: string;
  readonly entries: Record<string, { queryKey: QueryKey; data: unknown; updatedAt: number }>;
}

/**
 * Default-deny allowlist deciding whether a TanStack Query key is strictly secret-free
 * and eligible for browser SWR persistence.
 */
export function isPersistableQueryKey(queryKey: QueryKey): boolean {
  if (!Array.isArray(queryKey) || queryKey.length === 0) return false;
  const root = queryKey[0];
  if (typeof root !== 'string') return false;

  if (queryKey.length === 1) {
    return SHELL_PERSISTABLE_ROOTS.has(root) || IDB_EXACT_SINGLE_ROOTS.has(root);
  }
  if (queryKey.length === 2) {
    const second = queryKey[1];
    // Never persist key-revealing projections.
    if (root === 'management-providers') return second === false;
    if (root === 'management-client-keys') return second === 'masked';
    if (IDB_PARAMETERIZED_STRING_ROOTS.has(root)) {
      return typeof second === 'string' && second.length <= 512;
    }
  }
  return false;
}

export function isShellPersistableQueryKey(queryKey: QueryKey): boolean {
  return Array.isArray(queryKey) && queryKey.length === 1 && typeof queryKey[0] === 'string' && SHELL_PERSISTABLE_ROOTS.has(queryKey[0]);
}

export function currentPersistenceNamespace(): string {
  const { basePath, version } = getAppConfig();
  return `${basePath || '/'}|${version || 'dev'}`;
}

export function serializePersistedQueryId(namespace: string, queryKey: QueryKey): string {
  return `${namespace}\x00${JSON.stringify(queryKey)}`;
}

function estimatePayloadBytes(value: unknown): number {
  try {
    return JSON.stringify(value).length;
  } catch {
    return Number.POSITIVE_INFINITY;
  }
}

function safeLocalStorage(): Storage | null {
  try {
    return typeof window !== 'undefined' && typeof window.localStorage !== 'undefined'
      ? window.localStorage
      : null;
  } catch {
    return null;
  }
}

function safeIndexedDB(): IDBFactory | null {
  try {
    return typeof window !== 'undefined' && typeof window.indexedDB !== 'undefined'
      ? window.indexedDB
      : null;
  } catch {
    return null;
  }
}

function applyPersistedEntryIfFresher(
  queryClient: QueryClient,
  namespace: string,
  queryKey: QueryKey,
  data: unknown,
  updatedAt: number,
  now: number,
): boolean {
  if (!isPersistableQueryKey(queryKey)) return false;
  if (!Number.isFinite(updatedAt) || updatedAt <= UNLOADED_PREFERENCES_TIMESTAMP) return false;
  if (now - updatedAt > MAX_PERSISTED_QUERY_AGE_MS || updatedAt > now + 60_000) return false;
  const existing = queryClient.getQueryState(queryKey);
  if (existing && existing.data !== undefined && existing.dataUpdatedAt >= updatedAt) {
    return false;
  }
  persistedTimestamps.set(serializePersistedQueryId(namespace, queryKey), updatedAt);
  queryClient.setQueryData(queryKey, data, { updatedAt });
  if (queryKey.length === 1 && queryKey[0] === QUERY_KEYS.preferences[0] && data && typeof data === 'object') {
    const prefs = data as Record<string, unknown>;
    const selected = parseTimeZone(prefs.omc_timezone) || '';
    const server = parseTimeZone(prefs.omc_server_timezone) || 'UTC';
    primeTimeZone(selected, server);
    // Preferences use `staleTime: Infinity`; mark the localStorage-hydrated copy invalidated
    // without dropping its frame-0 data so authenticated sessions still perform one background
    // ETag/304 revalidation (and pick up X-OMC-Provider-Layout-Revision) when HTML bootstrap
    // did not already provide a fresher snapshot.
    void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.preferences, refetchType: 'none' });
  }
  return true;
}

/**
 * Synchronously seeds small shell-critical queries (`preferences`, `health`, `updates`,
 * `repository`, `pricing-attention`) from localStorage before React mounts when no fresher
 * server bootstrap data is already in cache.
 */
export function hydrateShellQueryCache(
  queryClient: QueryClient,
  options: { storage?: Storage | null; now?: () => number; namespace?: string } = {},
): number {
  if (isDemoMode()) return 0;
  const storage = options.storage !== undefined ? options.storage : safeLocalStorage();
  if (!storage) return 0;
  const namespace = options.namespace ?? currentPersistenceNamespace();
  const now = (options.now ?? (() => Date.now()))();
  try {
    const raw = storage.getItem(SWR_SHELL_STORAGE_KEY);
    if (!raw) return 0;
    const parsed = JSON.parse(raw) as Partial<ShellStorageEnvelope> | null;
    if (!parsed || parsed.namespace !== namespace || !parsed.entries || typeof parsed.entries !== 'object') {
      storage.removeItem(SWR_SHELL_STORAGE_KEY);
      return 0;
    }
    let hydrated = 0;
    for (const entry of Object.values(parsed.entries)) {
      if (!entry || !Array.isArray(entry.queryKey) || !isShellPersistableQueryKey(entry.queryKey)) continue;
      if (applyPersistedEntryIfFresher(queryClient, namespace, entry.queryKey, entry.data, entry.updatedAt, now)) {
        hydrated += 1;
      }
    }
    return hydrated;
  } catch {
    try {
      storage.removeItem(SWR_SHELL_STORAGE_KEY);
    } catch {
      // Ignore storage cleanup failures.
    }
    return 0;
  }
}

const EXCLUDED_SHELL_PREFERENCE_KEYS: ReadonlySet<string> = new Set([
  'playground_session',
  'playground_presets',
]);

/**
 * Strips heavy/conversation preference keys defensively before persisting `['preferences']`
 * to localStorage so Playground conversations can never enter the shell mirror even if a
 * caller populates them into the shared preferences cache entry.
 */
export function sanitizeShellEntryData(queryKey: QueryKey, data: unknown): unknown {
  if (
    queryKey.length === 1
    && queryKey[0] === QUERY_KEYS.preferences[0]
    && data
    && typeof data === 'object'
    && !Array.isArray(data)
  ) {
    const source = data as Record<string, unknown>;
    let needsCopy = false;
    for (const key of EXCLUDED_SHELL_PREFERENCE_KEYS) {
      if (Object.prototype.hasOwnProperty.call(source, key)) {
        needsCopy = true;
        break;
      }
    }
    if (!needsCopy) return data;
    const cleaned: Record<string, unknown> = {};
    for (const [key, value] of Object.entries(source)) {
      if (!EXCLUDED_SHELL_PREFERENCE_KEYS.has(key)) {
        cleaned[key] = value;
      }
    }
    return cleaned;
  }
  return data;
}

function writeShellEntry(
  namespace: string,
  queryKey: QueryKey,
  data: unknown,
  updatedAt: number,
  storage: Storage | null = safeLocalStorage(),
): void {
  if (!storage || !isShellPersistableQueryKey(queryKey)) return;
  try {
    let envelope: ShellStorageEnvelope = { namespace, entries: {} };
    const raw = storage.getItem(SWR_SHELL_STORAGE_KEY);
    if (raw) {
      const parsed = JSON.parse(raw) as Partial<ShellStorageEnvelope> | null;
      if (parsed && parsed.namespace === namespace && parsed.entries && typeof parsed.entries === 'object') {
        envelope = { namespace, entries: { ...parsed.entries } };
      }
    }
    const key = String(queryKey[0]);
    envelope.entries[key] = { queryKey, data: sanitizeShellEntryData(queryKey, data), updatedAt };
    storage.setItem(SWR_SHELL_STORAGE_KEY, JSON.stringify(envelope));
  } catch {
    // Ignore quota or privacy storage failures.
  }
}

function openSwrDatabase(idb: IDBFactory): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const req = idb.open(SWR_IDB_DATABASE_NAME, 1);
    req.onupgradeneeded = () => {
      const db = req.result;
      if (!db.objectStoreNames.contains(SWR_IDB_STORE_NAME)) {
        db.createObjectStore(SWR_IDB_STORE_NAME, { keyPath: 'id' });
      }
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error ?? new Error('indexeddb open failed'));
  });
}

let dbPromise: Promise<IDBDatabase> | null = null;

function getSwrDatabase(): Promise<IDBDatabase | null> {
  const idb = safeIndexedDB();
  if (!idb) return Promise.resolve(null);
  if (!dbPromise) {
    dbPromise = openSwrDatabase(idb).catch(() => {
      dbPromise = null;
      return null as unknown as IDBDatabase;
    });
  }
  return dbPromise.then((db) => db ?? null);
}

/**
 * Asynchronously hydrates allowlisted non-secret queries from IndexedDB into `queryClient`
 * without overwriting fresher bootstrap or live network responses.
 */
export async function hydrateIndexedDBQueryCache(
  queryClient: QueryClient,
  options: { now?: () => number; namespace?: string } = {},
): Promise<number> {
  if (isDemoMode()) return 0;
  const db = await getSwrDatabase();
  if (!db) return 0;
  const namespace = options.namespace ?? currentPersistenceNamespace();
  const now = (options.now ?? (() => Date.now()))();
  return new Promise<number>((resolve) => {
    try {
      const tx = db.transaction(SWR_IDB_STORE_NAME, 'readwrite');
      const store = tx.objectStore(SWR_IDB_STORE_NAME);
      const getAllReq = store.getAll();
      let hydrated = 0;
      getAllReq.onsuccess = () => {
        const records = Array.isArray(getAllReq.result) ? (getAllReq.result as PersistedQueryEntry[]) : [];
        for (const entry of records) {
          const isStaleNamespace = entry.namespace !== namespace;
          const isExpired = !Number.isFinite(entry.updatedAt) || now - entry.updatedAt > MAX_PERSISTED_QUERY_AGE_MS;
          if (isStaleNamespace || isExpired || !isPersistableQueryKey(entry.queryKey)) {
            store.delete(entry.id);
            continue;
          }
          if (applyPersistedEntryIfFresher(queryClient, namespace, entry.queryKey, entry.data, entry.updatedAt, now)) {
            hydrated += 1;
          }
        }
      };
      tx.oncomplete = () => resolve(hydrated);
      tx.onerror = () => resolve(hydrated);
      tx.onabort = () => resolve(hydrated);
    } catch {
      resolve(0);
    }
  });
}

let isPersistenceArmed = false;
let hasHydratedIdbThisSession = false;
let pendingIdbWrites = new Map<string, PersistedQueryEntry>();
const persistedTimestamps = new Map<string, number>();
let flushTimer: ReturnType<typeof setTimeout> | null = null;
const attachedClients = new WeakSet<QueryClient>();

const CLEAR_IDB_TIMEOUT_MS = 500;

async function flushPendingIdbWrites(): Promise<void> {
  flushTimer = null;
  if (!isPersistenceArmed || pendingIdbWrites.size === 0) {
    pendingIdbWrites.clear();
    return;
  }
  const batch = Array.from(pendingIdbWrites.values());
  pendingIdbWrites.clear();
  const db = await getSwrDatabase();
  if (!db || !isPersistenceArmed) return;
  try {
    await new Promise<void>((resolve) => {
      const tx = db.transaction(SWR_IDB_STORE_NAME, 'readwrite');
      const store = tx.objectStore(SWR_IDB_STORE_NAME);
      for (const entry of batch) {
        store.put(entry);
      }
      const getAllReq = store.getAll();
      getAllReq.onsuccess = () => {
        const all = Array.isArray(getAllReq.result) ? (getAllReq.result as PersistedQueryEntry[]) : [];
        if (all.length > MAX_PERSISTED_IDB_ENTRIES) {
          all.sort((a, b) => a.updatedAt - b.updatedAt);
          const overflow = all.length - MAX_PERSISTED_IDB_ENTRIES;
          for (let i = 0; i < overflow; i += 1) {
            store.delete(all[i].id);
          }
        }
      };
      tx.oncomplete = () => resolve();
      tx.onerror = () => resolve();
      tx.onabort = () => resolve();
    });
  } catch {
    // Ignore IndexedDB quota or transient browser errors.
  }
}

function scheduleIdbFlush(): void {
  if (flushTimer !== null) return;
  flushTimer = setTimeout(() => {
    void flushPendingIdbWrites();
  }, PERSIST_DEBOUNCE_MS);
}

function persistQuerySnapshot(queryKey: QueryKey, data: unknown, dataUpdatedAt: number): void {
  if (data === undefined || dataUpdatedAt <= UNLOADED_PREFERENCES_TIMESTAMP) return;
  if (!isPersistableQueryKey(queryKey)) return;
  const namespace = currentPersistenceNamespace();
  const id = serializePersistedQueryId(namespace, queryKey);
  if (persistedTimestamps.get(id) === dataUpdatedAt) return;
  if (isShellPersistableQueryKey(queryKey)) {
    persistedTimestamps.set(id, dataUpdatedAt);
    writeShellEntry(namespace, queryKey, data, dataUpdatedAt);
    return;
  }
  if (estimatePayloadBytes(data) > MAX_PERSISTED_ENTRY_BYTES) return;
  persistedTimestamps.set(id, dataUpdatedAt);
  pendingIdbWrites.set(id, {
    id,
    namespace,
    queryKey,
    data,
    updatedAt: dataUpdatedAt,
  });
  scheduleIdbFlush();
}

/**
 * Arms browser SWR persistence for an authenticated non-demo session: attaches one
 * QueryCache subscriber to persist allowlisted successful reads, syncs any fresh
 * shell queries already seeded by HTML bootstrap, and kicks off async IndexedDB
 * hydration once per session.
 */
export function armAuthenticatedQueryPersistence(queryClient: QueryClient): void {
  if (isDemoMode() || import.meta.env.MODE === 'test') return;
  isPersistenceArmed = true;
  if (!attachedClients.has(queryClient)) {
    attachedClients.add(queryClient);
    queryClient.getQueryCache().subscribe((event) => {
      if (!isPersistenceArmed || event.type !== 'updated') return;
      if (event.action.type !== 'success' && event.action.type !== 'setState') return;
      const { queryKey, state } = event.query;
      if (state.status !== 'success') return;
      persistQuerySnapshot(queryKey, state.data, state.dataUpdatedAt);
    });
  }
  // Snapshot any fresh shell-critical queries seeded synchronously by HTML bootstrap
  // before the cache subscriber attached so subsequent cold loads stay up to date.
  for (const root of SHELL_PERSISTABLE_ROOTS) {
    const queryKey: QueryKey = [root];
    const state = queryClient.getQueryState(queryKey);
    if (state?.status === 'success' && !state.isInvalidated) {
      persistQuerySnapshot(queryKey, state.data, state.dataUpdatedAt);
    }
  }
  if (!hasHydratedIdbThisSession) {
    hasHydratedIdbThisSession = true;
    void hydrateIndexedDBQueryCache(queryClient);
  }
}

/**
 * Disarms persistence and wipes all persisted shell & IndexedDB SWR entries.
 * Must be invoked on sign-out and any 401/unauthenticated transition.
 * Resolves once IndexedDB clearing settles (bounded by a short timeout so
 * sign-out navigation never hangs if IndexedDB is blocked).
 */
export function clearPersistedQueryCache(storage: Storage | null = safeLocalStorage()): Promise<void> {
  isPersistenceArmed = false;
  hasHydratedIdbThisSession = false;
  pendingIdbWrites.clear();
  persistedTimestamps.clear();
  if (flushTimer !== null) {
    clearTimeout(flushTimer);
    flushTimer = null;
  }
  try {
    storage?.removeItem(SWR_SHELL_STORAGE_KEY);
  } catch {
    // Ignore storage removal errors.
  }
  const clearIdb = getSwrDatabase().then((db) => {
    if (!db) return;
    return new Promise<void>((resolve) => {
      try {
        const tx = db.transaction(SWR_IDB_STORE_NAME, 'readwrite');
        tx.objectStore(SWR_IDB_STORE_NAME).clear();
        tx.oncomplete = () => resolve();
        tx.onerror = () => resolve();
        tx.onabort = () => resolve();
      } catch {
        resolve();
      }
    });
  }).catch(() => undefined);

  return new Promise<void>((resolve) => {
    const timer = setTimeout(resolve, CLEAR_IDB_TIMEOUT_MS);
    void clearIdb.finally(() => {
      clearTimeout(timer);
      resolve();
    });
  });
}

registerTestResetter(() => {
  isPersistenceArmed = false;
  hasHydratedIdbThisSession = false;
  pendingIdbWrites.clear();
  persistedTimestamps.clear();
  if (flushTimer !== null) {
    clearTimeout(flushTimer);
    flushTimer = null;
  }
  dbPromise = null;
});
