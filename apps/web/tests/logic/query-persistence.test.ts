import { QueryClient } from '@tanstack/react-query';
import { describe, expect, it } from 'vitest';
import {
  MAX_PERSISTED_QUERY_AGE_MS,
  SWR_SHELL_STORAGE_KEY,
  clearPersistedQueryCache,
  hydrateShellQueryCache,
  isPersistableQueryKey,
  isShellPersistableQueryKey,
  sanitizeShellEntryData,
} from '../../src/shared/api/queryPersistence';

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

describe('queryPersistence allowlist and shell hydration', () => {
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

  it('hydrates fresh shell entries, ignores expired or mismatched namespaces, and never overwrites newer bootstrap data', () => {
    const storage = createMemoryStorage();
    const now = 1_700_000_000_000;
    const namespace = '/omc|0.5.2';

    storage.setItem(SWR_SHELL_STORAGE_KEY, JSON.stringify({
      namespace,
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

    // Namespace mismatch discards stale deployment data cleanly.
    const otherClient = new QueryClient();
    expect(hydrateShellQueryCache(otherClient, { storage, now: () => now, namespace: '/omc|0.5.3' })).toBe(0);
    expect(storage.getItem(SWR_SHELL_STORAGE_KEY)).toBeNull();
  });

  it('marks localStorage-hydrated preferences stale for one background revalidation without clobbering fresher bootstrap preferences', async () => {
    const storage = createMemoryStorage();
    const now = 1_700_000_000_000;
    const namespace = '/omc|0.5.2';

    storage.setItem(SWR_SHELL_STORAGE_KEY, JSON.stringify({
      namespace,
      entries: {
        preferences: { queryKey: ['preferences'], data: { omc_token_style: 'compact' }, updatedAt: now - 5_000 },
      },
    }));

    // Case 1: Hydrated solely from localStorage (no HTML bootstrap preferences) -> paints
    // synchronously on frame 0 AND triggers one background fetch even with staleTime: Infinity.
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

    // Case 2: Fresher HTML bootstrap preferences already seeded -> NOT invalidated, 0 fetches.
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

  it('strips playground conversation/preset documents defensively before persisting preferences to localStorage', () => {
    const raw = {
      omc_token_style: 'compact',
      playground_session: { turns: [{ id: 't1', prompt: 'secret prompt' }] },
      playground_presets: [{ id: 'p1', name: 'preset' }],
    };
    const sanitized = sanitizeShellEntryData(['preferences'], raw);
    expect(sanitized).toEqual({ omc_token_style: 'compact' });
    // Non-preference entries pass through untouched.
    const health = { status: 'ok', playground_session: 'ignored' };
    expect(sanitizeShellEntryData(['health'], health)).toBe(health);
  });

  it('clears persisted shell storage on sign-out / unauthorized reset', async () => {
    const storage = createMemoryStorage();
    storage.setItem(SWR_SHELL_STORAGE_KEY, JSON.stringify({ namespace: '/|dev', entries: {} }));
    await clearPersistedQueryCache(storage);
    expect(storage.getItem(SWR_SHELL_STORAGE_KEY)).toBeNull();
  });
});
