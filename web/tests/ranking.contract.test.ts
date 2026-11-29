// @vitest-environment node
import { afterEach, expect, it, vi } from 'vitest';
import { api, ApiError } from '../src/api/client';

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
  await api.getRankingAvatars(true);
  await api.getRankingPreview('yesterday');
  await api.updateRankingSettings({ service_url: 'https://ranking.router-for.ai', reporting_enabled: false, config_revision: 3 });
  await api.startRankingRegistration({ avatar_id: null });
  await api.startRankingRegistration({ avatar_id: '04' });
  await api.completeRankingRegistration();
  await api.cancelRankingPendingRegistration();
  await api.syncRankingNow({ force_conflict_override: true, target_day: '2026-04-20' });
  await api.withdrawRanking();
  await api.resetRankingLocal();

  expect(calls).toHaveLength(12);
  expect(new URL(calls[0]!.url, 'http://127.0.0.1').pathname).toBe('/omc/api/v1/management/ranking/status');

  const lbUrl = new URL(calls[1]!.url, 'http://127.0.0.1');
  expect(lbUrl.pathname).toBe('/omc/api/v1/management/ranking/leaderboard');
  expect(lbUrl.searchParams.get('board')).toBe('ttft');
  expect(lbUrl.searchParams.get('period')).toBe('month');
  expect(lbUrl.searchParams.get('refresh')).toBe('true');

  expect(new URL(calls[2]!.url, 'http://127.0.0.1').pathname).toBe('/omc/api/v1/management/ranking/avatars');
  expect(new URL(calls[3]!.url, 'http://127.0.0.1').searchParams.get('day')).toBe('yesterday');
  expect(calls[4]!.method).toBe('PUT');
  expect(JSON.parse(calls[4]!.body!)).toEqual({
    service_url: 'https://ranking.router-for.ai',
    reporting_enabled: false,
    config_revision: 3,
  });
  // Unchanged/default avatar MUST omit avatar_id from the registration body.
  expect(JSON.parse(calls[5]!.body!)).toEqual({});
  expect(JSON.parse(calls[6]!.body!)).toEqual({ avatar_id: '04' });
  expect(calls[7]!.method).toBe('POST');
  expect(calls[8]!.method).toBe('DELETE');
  expect(JSON.parse(calls[9]!.body!)).toEqual({ force_conflict_override: true, target_day: '2026-04-20' });
  expect(calls[10]!.url).toContain('/management/ranking/withdraw');
  expect(calls[11]!.url).toContain('/management/ranking/reset');
});

it('propagates ranking_unavailable structured error code cleanly', async () => {
  vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/' } });
  vi.stubGlobal('fetch', vi.fn(async () => new Response(
    JSON.stringify({ error: 'cache warming up', code: 'ranking_unavailable' }),
    { status: 503, headers: { 'Content-Type': 'application/json' } },
  )));

  await expect(api.getRankingLeaderboard('overall', 'today')).rejects.toMatchObject({
    constructor: ApiError,
    status: 503,
    data: { code: 'ranking_unavailable' },
  });
});
