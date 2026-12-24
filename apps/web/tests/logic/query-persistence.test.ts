import { QueryClient } from '@tanstack/react-query';
import { afterEach, describe, expect, it } from 'vitest';
import {
  MAX_PERSISTED_QUERY_AGE_MS,
  SWR_SESSION_EPOCH_KEY,
  SWR_SHELL_STORAGE_KEY,
  armAuthenticatedQueryPersistence,
  clearPersistedQueryCache,
  hydrateShellQueryCache,
  isPersistableQueryData,
  isPersistableQueryKey,
  isShellPersistableQueryKey,
  markResponseNoStore,
  readStoredSessionEpoch,
  sanitizeShellEntryData,
  writeShellEntry,
} from '../../src/shared/api/queryPersistence';
import { resolveOAuthSkeletonLayout } from '../../src/shared/types/oauth';
import { removeLocalPreferenceValue, writeLocalPreferenceValue } from '../../src/shared/hooks/useLocalPreference';

function createMemoryStorage(): Storage {
  const map = new Map<string, string>();
  return {
    get length() { return map.size; },
    clear() { map.clear(); },
    getItem(key: string) { return map.get(key) ?? null; },
    key(index: number) { return [...map.keys()][index] ?? null; },
    removeItem(key: string) { map.delete(key); },
    setItem(key: string, value: string) { map.set(key, value); },
  };
}

afterEach(async () => {
  await clearPersistedQueryCache(null);
  removeLocalPreferenceValue('oauth_management_view_v1');
});

describe('queryPersistence allowlist, session epoch, and shell hydration', () => {
  it('allows strictly secret-free projections and refuses all key-bearing, draft, and sensitive queries', () => {
    expect(isPersistableQueryKey(['preferences'])).toBe(true);
    expect(isPersistableQueryKey(['health'])).toBe(true);
    expect(isPersistableQueryKey(['management-identity-directory'])).toBe(true);
    expect(isPersistableQueryKey(['management-providers', false])).toBe(true);
    expect(isPersistableQueryKey(['management-client-keys', 'masked'])).toBe(true);
    expect(isPersistableQueryKey(['model-square'])).toBe(true);
    expect(isPersistableQueryKey(['pricing'])).toBe(true);
    expect(isPersistableQueryKey(['dashboard', 'preset=24h'])).toBe(true);
    expect(isPersistableQueryKey(['insights-cube', 'preset=7d'])).toBe(true);
    expect(isShellPersistableQueryKey(['preferences'])).toBe(true);
    expect(isShellPersistableQueryKey(['dashboard', 'preset=24h'])).toBe(false);

    // Default-deny security boundary: plaintext keys, raw config, credentials, backups, agent/playground.
    expect(isPersistableQueryKey(['management-providers', true])).toBe(false);
    expect(isPersistableQueryKey(['management-providers'])).toBe(false);
    expect(isPersistableQueryKey(['management-client-keys', 'with-keys'])).toBe(false);
    expect(isPersistableQueryKey(['management-client-keys'])).toBe(false);
    expect(isPersistableQueryKey(['management-config-source'])).toBe(false);
    expect(isPersistableQueryKey(['management-config-backups'])).toBe(false);
    expect(isPersistableQueryKey(['cpa-credential'])).toBe(false);
    expect(isPersistableQueryKey(['agent-session'])).toBe(false);
    expect(isPersistableQueryKey(['preference', 'playground_session'])).toBe(false);
    expect(isPersistableQueryKey(['audit-events', { range: '24h' }])).toBe(false);
    expect(isPersistableQueryKey(['dashboard', 'x'.repeat(600)])).toBe(false);
  });

  it('rejects degraded or incomplete catalog/overview payloads from browser persistence', () => {
    expect(isPersistableQueryData(['management-identity-directory'], {
      catalog_status: { providers_known: true, credentials_known: true, plugins_known: true },
    })).toBe(true);
    expect(isPersistableQueryData(['management-identity-directory'], {
      catalog_status: { providers_known: true, credentials_known: false, plugins_known: true },
    })).toBe(false);
    expect(isPersistableQueryData(['management-overview'], { status: 'connected', partial_errors: [] })).toBe(true);
    expect(isPersistableQueryData(['management-overview'], { status: 'degraded', partial_errors: [] })).toBe(false);
    expect(isPersistableQueryData(['management-overview'], { status: 'connected', partial_errors: ['quota'] })).toBe(false);
    expect(isPersistableQueryData(['exchange-rates'], { rates: [], last_error: '' })).toBe(true);
    expect(isPersistableQueryData(['exchange-rates'], { rates: [], last_error: 'upstream timeout' })).toBe(false);
    expect(isPersistableQueryData(['management-routing'], { partial: ['auth_files'] })).toBe(false);
    expect(isPersistableQueryData(['management-routing-models'], { unknown: ['m1'] })).toBe(false);
    expect(isPersistableQueryData(['dashboard-providers', 'preset=24h'], { partial_errors: ['upstream'] })).toBe(false);
    expect(isPersistableQueryData(['dashboard-providers', 'preset=24h'], { partial_errors: [] })).toBe(true);

    // Any response tagged with Cache-Control: no-store (e.g. degraded pricing or system-updates)
    // is automatically rejected from browser SWR persistence.
    const degradedUpdates = { omc_version: { state: 'indeterminate' } };
    markResponseNoStore(degradedUpdates);
    expect(isPersistableQueryData(['system-updates'], degradedUpdates)).toBe(false);
    const degradedPricing = { models: [], partial: [] };
    markResponseNoStore(degradedPricing);
    expect(isPersistableQueryData(['pricing'], degradedPricing)).toBe(false);
  });

  it('hydrates fresh shell entries bound to matching session epoch, ignores expired/mismatched namespaces, and never overwrites newer bootstrap data', () => {
    const storage = createMemoryStorage();
    const now = 1_700_000_000_000;
    const namespace = '/omc|0.5.2';
    const sessionEpoch = 'epoch-1';

    storage.setItem(SWR_SESSION_EPOCH_KEY, sessionEpoch);
    storage.setItem(SWR_SHELL_STORAGE_KEY, JSON.stringify({
      namespace,
      sessionEpoch,
      entries: {
        preferences: { queryKey: ['preferences'], data: { omc_token_style: 'compact' }, updatedAt: now - 5_000 },
        health: { queryKey: ['health'], data: { status: 'ok' }, updatedAt: now - 5_000 },
        'system-updates': { queryKey: ['system-updates'], data: { stale: true }, updatedAt: now - MAX_PERSISTED_QUERY_AGE_MS - 1 },
        secret: { queryKey: ['cpa-credential'], data: { management_key: 'leaked' }, updatedAt: now - 1_000 },
      },
    }));

    const client = new QueryClient();
    // Seed fresher server bootstrap data for `health` before hydrating localStorage.
    client.setQueryData(['health'], { status: 'fresh-bootstrap' }, { updatedAt: now });

    const count = hydrateShellQueryCache(client, { storage, now: () => now, namespace });
    expect(count).toBe(1);
    expect(client.getQueryData(['preferences'])).toEqual({ omc_token_style: 'compact' });
    expect(client.getQueryData(['health'])).toEqual({ status: 'fresh-bootstrap' });
    expect(client.getQueryData(['system-updates'])).toBeUndefined();
    expect(client.getQueryData(['cpa-credential'])).toBeUndefined();

    // Session epoch mismatch discards old-session snapshots even when namespace matches.
    const nextSessionClient = new QueryClient();
    expect(hydrateShellQueryCache(nextSessionClient, { storage, now: () => now, namespace, sessionEpoch: 'epoch-2' })).toBe(0);
    expect(storage.getItem(SWR_SHELL_STORAGE_KEY)).toBeNull();
  });

  it('marks localStorage-hydrated preferences stale for one background revalidation without clobbering fresher bootstrap preferences', async () => {
    const storage = createMemoryStorage();
    const now = 1_700_000_000_000;
    const namespace = '/omc|0.5.2';
    const sessionEpoch = 'epoch-reval';

    storage.setItem(SWR_SESSION_EPOCH_KEY, sessionEpoch);
    storage.setItem(SWR_SHELL_STORAGE_KEY, JSON.stringify({
      namespace,
      sessionEpoch,
      entries: {
        preferences: { queryKey: ['preferences'], data: { omc_token_style: 'compact' }, updatedAt: now - 5_000 },
      },
    }));

    const coldClient = new QueryClient();
    expect(hydrateShellQueryCache(coldClient, { storage, now: () => now, namespace })).toBe(1);
    expect(coldClient.getQueryData(['preferences'])).toEqual({ omc_token_style: 'compact' });
    let coldFetches = 0;
    const revalidated = await coldClient.fetchQuery({
      queryKey: ['preferences'],
      queryFn: async () => {
        coldFetches += 1;
        return { omc_token_style: 'full' };
      },
      staleTime: Infinity,
    });
    expect(coldFetches).toBe(1);
    expect(revalidated).toEqual({ omc_token_style: 'full' });

    const warmClient = new QueryClient();
    warmClient.setQueryData(['preferences'], { omc_token_style: 'bootstrap' }, { updatedAt: now });
    expect(hydrateShellQueryCache(warmClient, { storage, now: () => now, namespace })).toBe(0);
    let warmFetches = 0;
    const kept = await warmClient.fetchQuery({
      queryKey: ['preferences'],
      queryFn: async () => {
        warmFetches += 1;
        return { omc_token_style: 'unexpected' };
      },
      staleTime: Infinity,
    });
    expect(warmFetches).toBe(0);
    expect(kept).toEqual({ omc_token_style: 'bootstrap' });
  });

  it('stops cross-tab shell writes immediately once another tab revokes SWR_SESSION_EPOCH_KEY on logout', async () => {
    const sharedStorage = createMemoryStorage();
    const client = new QueryClient();
    armAuthenticatedQueryPersistence(client, { storage: sharedStorage, allowInTest: true });
    const epoch = readStoredSessionEpoch(sharedStorage);
    expect(epoch).toBeTruthy();

    // Active session can write shell entries.
    expect(writeShellEntry('/|dev', ['health'], { status: 'ok' }, Date.now(), {
      storage: sharedStorage,
      expectedEpoch: epoch,
    })).toBe(true);
    expect(sharedStorage.getItem(SWR_SHELL_STORAGE_KEY)).toBeTruthy();

    // Simulate Tab A logging out (clearing shared epoch + shell envelope) while Tab B's
    // module state has not yet processed a storage event.
    sharedStorage.removeItem(SWR_SESSION_EPOCH_KEY);
    sharedStorage.removeItem(SWR_SHELL_STORAGE_KEY);

    // Tab B attempting to commit an in-flight response is rejected at commit time.
    expect(writeShellEntry('/|dev', ['health'], { status: 'late-tab-b' }, Date.now(), {
      storage: sharedStorage,
      expectedEpoch: epoch,
    })).toBe(false);
    expect(sharedStorage.getItem(SWR_SHELL_STORAGE_KEY)).toBeNull();

    // Subsequent cache updates in Tab B are also ignored because it self-disarmed.
    client.setQueryData(['health'], { status: 'after-logout' });
    expect(sharedStorage.getItem(SWR_SHELL_STORAGE_KEY)).toBeNull();
  });

  it('never persists a late network completion whose fetch started in an earlier session generation', async () => {
    const sharedStorage = createMemoryStorage();
    const client = new QueryClient();
    armAuthenticatedQueryPersistence(client, { storage: sharedStorage, allowInTest: true });

    let resolveEarlierFetch!: (value: { status: string }) => void;
    const earlierFetchPromise = client.fetchQuery({
      queryKey: ['health'],
      queryFn: () => new Promise<{ status: string }>((resolve) => {
        resolveEarlierFetch = resolve;
      }),
    });

    // Session rotates (401 -> sign-out -> fresh login re-arms with a new epoch).
    await clearPersistedQueryCache(sharedStorage);
    armAuthenticatedQueryPersistence(client, { storage: sharedStorage, allowInTest: true });
    expect(sharedStorage.getItem(SWR_SHELL_STORAGE_KEY)).toBeNull();

    // Even if the earlier request ignored cancellation and resolves after re-arming,
    // its fetch started in an older generation so it must not be written under the new epoch.
    resolveEarlierFetch({ status: 'stale-earlier-session' });
    await earlierFetchPromise;
    expect(sharedStorage.getItem(SWR_SHELL_STORAGE_KEY)).toBeNull();

    // A fresh request started in the current session persists normally.
    await client.fetchQuery({
      queryKey: ['system-repository'],
      queryFn: async () => ({ stargazers_count: 42 }),
    });
    const envelope = JSON.parse(sharedStorage.getItem(SWR_SHELL_STORAGE_KEY) || '{}') as { entries?: Record<string, unknown> };
    expect(envelope.entries?.['system-repository']).toBeDefined();
    expect(envelope.entries?.['health']).toBeUndefined();
  });

  it('strips playground conversation/preset documents defensively before persisting preferences to localStorage', () => {
    const raw = {
      omc_token_style: 'compact',
      playground_session: { turns: [{ id: 't1', prompt: 'secret prompt' }] },
      playground_presets: [{ id: 'p1', name: 'preset' }],
    };
    const sanitized = sanitizeShellEntryData(['preferences'], raw);
    expect(sanitized).toEqual({ omc_token_style: 'compact' });
    const health = { status: 'ok', playground_session: 'ignored' };
    expect(sanitizeShellEntryData(['health'], health)).toBe(health);
  });

  it('clears persisted shell storage and session epoch on sign-out / unauthorized reset', async () => {
    const storage = createMemoryStorage();
    storage.setItem(SWR_SESSION_EPOCH_KEY, 'epoch-active');
    storage.setItem(SWR_SHELL_STORAGE_KEY, JSON.stringify({ namespace: '/|dev', sessionEpoch: 'epoch-active', entries: {} }));
    await clearPersistedQueryCache(storage);
    expect(storage.getItem(SWR_SESSION_EPOCH_KEY)).toBeNull();
    expect(storage.getItem(SWR_SHELL_STORAGE_KEY)).toBeNull();
  });

  it('resolves browser-local OAuth layout ahead of stale cached server preferences', () => {
    writeLocalPreferenceValue('oauth_management_view_v1', { layout: 'cards' });
    // Even when cached server preferences still say 'list', local layout wins.
    expect(resolveOAuthSkeletonLayout({ oauth_management_view_v1: { layout: 'list' } }, '')).toBe('cards');
    // Explicit URL query parameter still takes top priority.
    expect(resolveOAuthSkeletonLayout({ oauth_management_view_v1: { layout: 'list' } }, '?layout=list')).toBe('list');
  });
});
