// @vitest-environment node
import { afterEach, expect, it, vi } from 'vitest';
import { api, ApiError } from '../src/shared/api/client';

afterEach(() => vi.unstubAllGlobals());

it('sends Ranking API requests under configured basePath with expected verbs and payloads', async () => {
  vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
  const calls: Array<{ url: string; method: string; body?: string }> = [];
  vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
    calls.push({ url: input, method: init?.method ?? 'GET', body: typeof init?.body === 'string' ? init.body : undefined });
    return new Response(JSON.stringify({}), { status: 200, headers: { 'Content-Type': 'application/json' } });
  }));

  await api.getRankingStatus();
  await api.getRankingLeaderboard('ttft', 'month', true);
  await api.getRankingPreview('yesterday');
  await api.updateRankingSettings({ reporting_enabled: false, config_revision: 3 });
  await api.startRankingRegistration();
  await api.completeRankingRegistration();
  await api.cancelRankingPendingRegistration();
  await api.syncRankingNow({ force_conflict_override: true, target_day: '2026-04-20' });
  await api.withdrawRanking();
  await api.resetRankingLocal();

  expect(calls).toHaveLength(10);
  expect(new URL(calls[0]!.url, 'http://127.0.0.1').pathname).toBe('/omc/api/v1/management/ranking/status');

  const lbUrl = new URL(calls[1]!.url, 'http://127.0.0.1');
  expect(lbUrl.pathname).toBe('/omc/api/v1/management/ranking/leaderboard');
  expect(lbUrl.searchParams.get('board')).toBe('ttft');
  expect(lbUrl.searchParams.get('period')).toBe('month');
  expect(lbUrl.searchParams.get('refresh')).toBe('true');

  expect(new URL(calls[2]!.url, 'http://127.0.0.1').searchParams.get('day')).toBe('yesterday');
  expect(calls[3]!.method).toBe('PUT');
  expect(JSON.parse(calls[3]!.body!)).toEqual({
    reporting_enabled: false,
    config_revision: 3,
  });
  // Registration never names an avatar: the seat shows its GitHub one.
  expect(JSON.parse(calls[4]!.body!)).toEqual({});
  expect(calls[5]!.method).toBe('POST');
  expect(calls[6]!.method).toBe('DELETE');
  expect(JSON.parse(calls[7]!.body!)).toEqual({ force_conflict_override: true, target_day: '2026-04-20' });
  expect(calls[8]!.url).toContain('/management/ranking/withdraw');
  expect(calls[9]!.url).toContain('/management/ranking/reset');
  expect(calls[9]!.body).toBeUndefined();
});

it('propagates ranking_unavailable structured error code cleanly', async () => {
  vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/' } });
  vi.stubGlobal('fetch', vi.fn(async () => new Response(
    JSON.stringify({ error: 'cache warming up', code: 'ranking_unavailable' }),
    { status: 503, headers: { 'Content-Type': 'application/json' } },
  )));

  await expect(api.getRankingLeaderboard('cost', 'today')).rejects.toMatchObject({
    constructor: ApiError,
    status: 503,
    data: { code: 'ranking_unavailable' },
  });
});
