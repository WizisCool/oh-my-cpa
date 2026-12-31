// @vitest-environment node
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  api,
  ApiError,
  getPreferencesResponseLayoutRevision,
  PARTIAL_PREFERENCE_RECONCILE_OPT,
  recordProviderLayoutRevision,
  requestResponse,
  setUnauthorizedHandler,
} from '../src/shared/api/client';
import { databaseBackupErrorKey } from '../src/shared/utils/databaseBackupErrors';
import { trendsQuotaParams, trendsWindowParams, usageGroupBy } from '../src/features/trends/trendsLogic';
import { createPreferenceFixture, PREFERENCE_CONTRACT, type PreferenceWireCase } from '../../../scripts/acceptance/preferences-fixture.mjs';
import { createSystemUpdaterFixture, SYSTEM_UPDATER_CONTRACT } from '../../../scripts/acceptance/system-updater-fixture.mjs';
import { createWarmupFixture, WARMUP_CONTRACT } from '../../../scripts/acceptance/warmup-fixture.mjs';

afterEach(() => {
  setUnauthorizedHandler(undefined);
  vi.unstubAllGlobals();
});

function createStorage() {
  const entries = new Map<string, string>();
  return {
    getItem: (key: string) => entries.get(key) ?? null,
    setItem: (key: string, value: string) => { entries.set(key, value); },
    removeItem: (key: string) => { entries.delete(key); },
    clear: () => entries.clear(),
    values: () => [...entries.values()],
  };
}

describe('auth contract', () => {
  it('keeps demo sign-in in the browser, without transmitting or storing the entered password', async () => {
    const sessionStorage = createStorage();
    const localStorage = createStorage();
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/demo', demo: true }, sessionStorage, localStorage });
    const fetch = vi.fn(async () => new Response('{"authenticated":true}'));
    vi.stubGlobal('fetch', fetch);

    expect(await api.getSession()).toEqual({ authenticated: false });
    for (const password of ['', 'first example', '任意文字', '!@#$%^']) {
      expect(await api.login(password)).toEqual({ authenticated: true });
      expect(await api.getSession()).toEqual({ authenticated: true });
      expect([...sessionStorage.values(), ...localStorage.values()]).not.toContain(password);
      await api.logout();
      expect(await api.getSession()).toEqual({ authenticated: false });
    }
    expect(fetch).not.toHaveBeenCalled();
  });

  it('honors the demo keep-signed-in choice and clears it on sign-out', async () => {
    const sessionStorage = createStorage();
    const localStorage = createStorage();
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/demo', demo: true }, sessionStorage, localStorage });
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"authenticated":true}')));

    await api.login('anything');
    sessionStorage.clear();
    expect(await api.getSession()).toEqual({ authenticated: false });

    await api.login('anything else', true);
    sessionStorage.clear();
    expect(await api.getSession()).toEqual({ authenticated: true });
    await api.logout();
    expect(await api.getSession()).toEqual({ authenticated: false });
  });

  it('keeps the demo session in memory if storage reads work but writes fail', async () => {
    const sessionStorage = createStorage();
    const localStorage = createStorage();
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/demo', demo: true }, sessionStorage, localStorage });
    vi.spyOn(sessionStorage, 'setItem').mockImplementation(() => { throw new Error('storage full'); });

    await api.login('anything');
    expect(await api.getSession()).toEqual({ authenticated: true });
    await api.logout();
    expect(await api.getSession()).toEqual({ authenticated: false });
  });

  it('continues to use the server authentication endpoints outside demo mode', async () => {
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
    const fetch = vi.fn(async (_url: string, _options: RequestInit) => new Response('{"authenticated":true}', { headers: { 'Content-Type': 'application/json' } }));
    vi.stubGlobal('fetch', fetch);

    await api.getSession();
    await api.login('real-management-key', true);
    await api.logout();
    expect(fetch.mock.calls.map(([url]) => url)).toEqual(['/omc/api/auth/session', '/omc/api/auth/login', '/omc/api/auth/logout']);
    expect(fetch.mock.calls[1][1]).toMatchObject({
      method: 'POST',
      credentials: 'same-origin',
      body: JSON.stringify({ password: 'real-management-key', remember: true }),
    });
  });
});

describe('database backup contract', () => {
  it('reports a refused remote backup route distinctly', () => {
    expect(databaseBackupErrorKey('database_backup_proxy_unsupported', 'sys.backup_destination_failed')).toBe('sys.backup_error_proxy_unsupported');
  });

  it.each(['', '/', '/omc'])('keeps backup transfer and confirmation mount-aware at %s', async (basePath) => {
    const mount = basePath === '/' ? '' : basePath;
    const calls: { path: string; options: RequestInit }[] = [];
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath }, location: { origin: 'https://omc.example' } });
    vi.stubGlobal('fetch', async (path: string, options: RequestInit) => {
      calls.push({ path, options });
      return new Response(JSON.stringify(options.method === 'POST' ? { id: 'job', state: 'ready' } : { items: [] }), { headers: { 'Content-Type': 'application/json' } });
    });
    await api.getDatabaseBackups();
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-backups`);
    await api.createDatabaseBackup('independent backup passphrase');
    expect(JSON.parse(calls.at(-1)?.options.body as string)).toEqual({ passphrase: 'independent backup passphrase' });
    expect(calls.at(-1)?.options.credentials).toBe('same-origin');
    const file = new File(['encrypted content'], 'backup.omcbackup');
    await api.inspectDatabaseBackup(file, 'independent backup passphrase');
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-restores`);
    const body = calls.at(-1)?.options.body as FormData;
    expect([...body.keys()]).toEqual(['passphrase', 'file']);
    expect(body.get('passphrase')).toBe('independent backup passphrase');
    expect((body.get('file') as File).name).toBe(file.name);
    await api.scheduleDatabaseRestore('job/with slash', 'validated digest');
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-restores/job%2Fwith%20slash/apply`);
    expect(JSON.parse(calls.at(-1)?.options.body as string)).toEqual({ digest: 'validated digest' });
    expect(api.databaseBackupDownloadUrl('job')).toBe(`${mount}/api/v1/management/system/database-backups/job/download`);
    await api.startBackupAuthorization({ provider: 'onedrive' });
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-backup-authorization`);
    expect(JSON.parse(calls.at(-1)?.options.body as string)).toEqual({ provider: 'onedrive' });
    await api.getBackupAuthorization('authorization/id');
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-backup-authorization/authorization%2Fid`);
    await api.completeBackupAuthorization('authorization/id', 'http://localhost:53682/?code=fixture&state=state');
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-backup-authorization/authorization%2Fid/complete`);
    expect(JSON.parse(calls.at(-1)?.options.body as string)).toEqual({ callback_url: 'http://localhost:53682/?code=fixture&state=state' });
    await api.cancelBackupAuthorization('authorization/id');
    expect(calls.at(-1)?.options.method).toBe('DELETE');
    expect(api.databaseBackupOAuthCallbackUrl()).toBe(`https://omc.example${mount}/api/auth/database-backup/callback`);
    await api.getDatabaseBackupAutomation();
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-backup-automation`);
    await api.saveDatabaseBackupAutomation({ enabled: true, daily_at_minute: 180, keep_local: 7, keep_remote: 30, passphrase: 'automatic test passphrase', destinations: [] });
    expect(calls.at(-1)?.options.method).toBe('PUT');
    await api.runDatabaseBackupAutomation();
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-backup-automation/run`);
    await api.probeDatabaseBackupDestination('remote/one');
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-backup-destinations/remote%2Fone/probe`);
    await api.getDatabaseBackupArchives('remote/a&b');
    expect(calls.at(-1)?.path).toBe(`${mount}/api/v1/management/system/database-backup-archives?destination_id=remote%2Fa%26b`);
    await api.inspectDatabaseBackupArchive('remote', 'object', 'archive test passphrase');
    expect(JSON.parse(calls.at(-1)?.options.body as string)).toEqual({ destination_id: 'remote', key: 'object', passphrase: 'archive test passphrase' });
    expect(api.databaseBackupRecoveryProfileUrl()).toBe(`${mount}/api/v1/management/system/database-backup-recovery-profile`);
    expect(api.databaseBackupArchiveDownloadUrl('a/b')).toBe(`${mount}/api/v1/management/system/database-backup-archives/a%2Fb/download`);
  });
});

describe('preferences contract', () => {
  it('consumes the Go-certified corpus through the actual typed API client and stateful fixture', async () => {
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
    const authorized = createPreferenceFixture();
    const unauthorized = createPreferenceFixture({ authenticated: false });
    const unauthorizedHandler = vi.fn();
    setUnauthorizedHandler(unauthorizedHandler);
    const requests: { path: string; options: RequestInit }[] = [];
    let isAuthenticated = true;
    vi.stubGlobal('fetch', vi.fn(async (path: string, options: RequestInit) => {
      requests.push({ path, options });
      const fixture = isAuthenticated ? authorized : unauthorized;
      const response = fixture(new URL(path, 'http://127.0.0.1'), options.method ?? 'GET', typeof options.body === 'string' ? options.body : null);
      return new Response(JSON.stringify(response.json), { status: response.status, headers: response.headers });
    }));
    const cases: PreferenceWireCase[] = PREFERENCE_CONTRACT.cases;
    expect(cases.length).toBeGreaterThan(0);
    for (const entry of cases) {
      isAuthenticated = entry.authenticated;
      const key = entry.path.split('/').pop()!;
      const invoke = () => {
        if (entry.method === 'GET') return api.getPreferences();
        let value: unknown;
        try { value = JSON.parse(entry.body!); }
        catch { return requestResponse(`/preferences/${key}`, { method: 'PUT', body: entry.body! }); }
        return api.putPreference(key, value);
      };
      if (entry.status >= 400) {
        await expect(invoke(), entry.id).rejects.toMatchObject({ status: entry.status, message: entry.response.error, data: entry.response });
      } else if (entry.method === 'GET') {
        await expect(invoke(), entry.id).resolves.toEqual({ ...(entry.response.preferences as Record<string, unknown>), omc_server_timezone: (entry.response.time_zone as { server_timezone: string }).server_timezone });
      } else {
        await expect(invoke(), entry.id).resolves.toBeUndefined();
      }
      const request = requests.at(-1)!;
      expect(request.path, entry.id).toBe(entry.path);
      expect(request.options.method, entry.id).toBe(entry.method);
      expect(request.options.credentials, entry.id).toBe('same-origin');
      expect(request.options.headers, entry.id).toMatchObject({ Accept: 'application/json' });
      if (entry.body !== null) {
        expect(request.options.body, entry.id).toBe(entry.body);
        expect(request.options.headers, entry.id).toMatchObject({ 'Content-Type': 'application/json' });
      }
    }
    expect(requests).toHaveLength(cases.length);
    expect(unauthorizedHandler).toHaveBeenCalledTimes(2);
  });

  it('retains runtime base paths, UTF-8 keepalive admission and error classification', async () => {
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/console/nested' } });
    const requests: { path: string; options: RequestInit }[] = [];
    vi.stubGlobal('fetch', vi.fn(async (path: string, options: RequestInit) => {
      requests.push({ path, options });
      return new Response('{}', { headers: { 'Content-Type': 'application/json' } });
    }));
    const values = ['a'.repeat(8190), 'a'.repeat(8191), '汉'.repeat(2730), '汉'.repeat(2731)];
    for (const value of values) await api.putPreference('playground_session', value);
    expect(requests.map(request => request.options.keepalive)).toEqual([true, false, true, false]);
    expect(requests.every(request => request.path === '/console/nested/api/v1/preferences/playground_session')).toBe(true);
    expect(requests.map(request => JSON.parse(String(request.options.body)))).toEqual(values);
    const unauthorizedHandler = vi.fn();
    setUnauthorizedHandler(unauthorizedHandler);
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"error":"authentication required"}', { status: 401 })));
    await expect(api.getPreferences()).rejects.toBeInstanceOf(ApiError);
    expect(unauthorizedHandler).toHaveBeenCalledTimes(1);
  });

  it('reads certified non-UTC server metadata rather than silently using the fallback', async () => {
    const alternate = PREFERENCE_CONTRACT.alternate_server;
    const fixture = createPreferenceFixture({ serverTimezone: alternate.timezone });
    vi.stubGlobal('fetch', vi.fn(async (path: string, options: RequestInit) => {
      const response = fixture(new URL(path, 'http://127.0.0.1'), options.method ?? 'GET', null);
      expect(response.json).toEqual(alternate.response);
      return new Response(JSON.stringify(response.json), { status: response.status, headers: response.headers });
    }));
    await expect(api.getPreferences()).resolves.toEqual({ omc_server_timezone: alternate.response.time_zone.server_timezone });
  });

  it('propagates X-OMC-Provider-Layout-Revision per positional key without advancing unreconciled overlays', async () => {
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
    const requests: { path: string; options: RequestInit }[] = [];
    let serverRev = '7';
    vi.stubGlobal('fetch', vi.fn(async (path: string, options: RequestInit) => {
      requests.push({ path, options });
      if ((options.method ?? 'GET') === 'GET') {
        return new Response(JSON.stringify({ preferences: {}, time_zone: { server_timezone: 'UTC' } }), {
          headers: { 'Content-Type': 'application/json', 'X-OMC-Provider-Layout-Revision': serverRev },
        });
      }
      return new Response('{}', {
        headers: { 'Content-Type': 'application/json', 'X-OMC-Provider-Layout-Revision': serverRev },
      });
    }));
    await api.getPreferences();
    await api.putPreference('provider_icons', { 'codex-0': 'OpenAI' });
    await api.putPreference('theme', 'dark');
    expect((requests[1].options.headers as Record<string, string>)['X-OMC-Provider-Layout-Revision']).toBe('7');
    expect((requests[2].options.headers as Record<string, string>)['X-OMC-Provider-Layout-Revision']).toBeUndefined();

    serverRev = '8';
    const partial = await api.getPreferences(PARTIAL_PREFERENCE_RECONCILE_OPT);
    recordProviderLayoutRevision(['provider_icons'], getPreferencesResponseLayoutRevision(partial));
    await api.putPreference('provider_icons', { 'codex-0': 'Anthropic' });
    await api.putPreference('provider_order', ['codex-0']);
    expect((requests[4].options.headers as Record<string, string>)['X-OMC-Provider-Layout-Revision']).toBe('8');
    expect((requests[5].options.headers as Record<string, string>)['X-OMC-Provider-Layout-Revision']).toBe('7');
  });
});

describe('ranking contract', () => {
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
    expect(JSON.parse(calls[3]!.body!)).toEqual({ reporting_enabled: false, config_revision: 3 });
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
});

describe('system updater contract', () => {
  it('reads and applies updates over the handler-certified wire through the typed client', async () => {
    const fixture = createSystemUpdaterFixture();
    const calls: { path: string; options: RequestInit }[] = [];
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
    vi.stubGlobal('fetch', async (path: string, options: RequestInit) => {
      calls.push({ path, options });
      const result = fixture(new URL(path, 'http://127.0.0.1'), options.method ?? 'GET', options.body as string);
      return new Response(JSON.stringify(result.json), { status: result.status, headers: { 'Content-Type': 'application/json' } });
    });

    expect(await api.getSystemUpdater()).toEqual(SYSTEM_UPDATER_CONTRACT.ready);
    expect(calls.at(-1)?.path).toBe('/omc/api/v1/management/system/updater');

    for (const refusal of SYSTEM_UPDATER_CONTRACT.refusals) {
      await expect(api.applySystemUpdate(refusal.body.product as 'cpa')).rejects.toMatchObject({ status: refusal.status, data: refusal.response });
    }

    const accepted = await api.applySystemUpdate('omc');
    expect(accepted).toEqual({ ...SYSTEM_UPDATER_CONTRACT.ready, job: SYSTEM_UPDATER_CONTRACT.accepted.job });
    expect(calls.at(-1)?.path).toBe('/omc/api/v1/management/system/updater/apply');
    expect(calls.at(-1)?.options.method).toBe('POST');
    expect(JSON.parse(calls.at(-1)?.options.body as string)).toEqual(SYSTEM_UPDATER_CONTRACT.accepted.body);
    expect(calls.at(-1)?.options.credentials).toBe('same-origin');
  });
});

describe('trends contract', () => {
  it('sends Trends usage, telemetry, and quota query vocabulary under configured basePath', async () => {
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
    const requests: string[] = [];
    vi.stubGlobal('fetch', vi.fn(async (input: string) => {
      requests.push(input);
      return new Response(JSON.stringify({}), { status: 200, headers: { 'Content-Type': 'application/json' } });
    }));

    await api.getTrendsUsage(trendsWindowParams({ preset: '7d' }, 'auto', usageGroupBy('model', 'call'), {}));
    await api.getTrendsTelemetry(trendsWindowParams(
      { from: 1000, to: 5000 },
      'hour',
      usageGroupBy('provider', 'model'),
      { model: ['gpt-5'], provider: ['codex'], api_key: ['hmac:a'], auth_index: ['c1'], client_agent: ['claude-code'] },
    ));
    await api.getTrendsQuota(trendsQuotaParams({ model: ['gpt-5'], provider: ['codex'], auth_index: ['c1'] }));

    expect(requests).toHaveLength(3);
    const usageUrl = new URL(requests[0]!, 'http://127.0.0.1');
    expect(usageUrl.pathname).toBe('/omc/api/v1/management/trends/usage');
    expect(usageUrl.searchParams.get('preset')).toBe('7d');
    expect(usageUrl.searchParams.get('group_by')).toBe('call_point');
    expect(usageUrl.searchParams.has('bucket')).toBe(false);

    const telemetryUrl = new URL(requests[1]!, 'http://127.0.0.1');
    expect(telemetryUrl.pathname).toBe('/omc/api/v1/management/trends/telemetry');
    expect(telemetryUrl.searchParams.get('from')).toBe('1000');
    expect(telemetryUrl.searchParams.get('to')).toBe('5000');
    expect(telemetryUrl.searchParams.get('bucket')).toBe('hour');
    expect(telemetryUrl.searchParams.get('group_by')).toBe('provider');
    expect(telemetryUrl.searchParams.getAll('model')).toEqual(['gpt-5']);
    expect(telemetryUrl.searchParams.getAll('provider')).toEqual(['codex']);
    expect(telemetryUrl.searchParams.getAll('api_key')).toEqual(['hmac:a']);
    expect(telemetryUrl.searchParams.getAll('auth_index')).toEqual(['c1']);
    expect(telemetryUrl.searchParams.getAll('client_agent')).toEqual(['claude-code']);

    const quotaUrl = new URL(requests[2]!, 'http://127.0.0.1');
    expect(quotaUrl.pathname).toBe('/omc/api/v1/management/trends/quota');
    expect(quotaUrl.searchParams.getAll('provider')).toEqual(['codex']);
    expect(quotaUrl.searchParams.getAll('auth_index')).toEqual(['c1']);
    expect(quotaUrl.searchParams.has('model')).toBe(false);
  });

  it('propagates structured error codes from Trends endpoints', async () => {
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/' } });
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      JSON.stringify({ error: 'hourly range limited', code: 'insights_bucket_hour_limit' }),
      { status: 400, headers: { 'Content-Type': 'application/json' } },
    )));

    await expect(api.getTrendsTelemetry('preset=30d&bucket=hour')).rejects.toMatchObject({
      constructor: ApiError,
      status: 400,
      data: { code: 'insights_bucket_hour_limit' },
    });
  });
});

describe('warmup contract', () => {
  it('uses the handler-certified wire projection and strict refusals through the typed client', async () => {
    const fixture = createWarmupFixture();
    const calls: { path: string; options: RequestInit }[] = [];
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
    vi.stubGlobal('fetch', async (path: string, options: RequestInit) => {
      calls.push({ path, options });
      const result = fixture(new URL(path, 'http://127.0.0.1'), options.method ?? 'GET', options.body as string);
      return new Response(JSON.stringify(result.json), { status: result.status, headers: { 'Content-Type': 'application/json' } });
    });

    const state = await api.getWarmupSettings();
    expect(state).toEqual(WARMUP_CONTRACT.state);

    const runResp = await api.runWarmupTask('t_wire_test');
    expect(runResp.run).toEqual(WARMUP_CONTRACT.run);
    expect(calls.at(-1)?.options.method).toBe('POST');
    expect(calls.at(-1)?.options.credentials).toBe('same-origin');
    expect(calls.at(-1)?.path).toBe('/omc/api/v1/management/quota/warmup/tasks/t_wire_test/run');

    for (const refusal of WARMUP_CONTRACT.cases) {
      await expect(
        requestResponse('/management/quota/warmup/tasks', { method: 'POST', body: JSON.stringify(refusal.body) }),
      ).rejects.toMatchObject({ status: refusal.status, data: refusal.response });
    }
  });
});

describe('plugin scoped route contract', () => {
  it('resolves equivalent targets across v8 and legacy entries, preserves target plugin ownership and 64-bit generations, keeps plugin 401 separate from sign-out, and accepts non-JSON/empty responses', async () => {
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
    const sha = 'b'.repeat(64);
    const largeGen = '9007199254740993'; // Number.MAX_SAFE_INTEGER + 2
    const v8Plugin = { id: 'alpha', runtime_generation: largeGen, artifact_sha256: sha };
    const legacyPlugin = { id: 'alpha' };

    const calls: Array<{ url: string; method: string; headers: Record<string, string> }> = [];
    const responses: Response[] = [
      new Response(JSON.stringify({ ok: 1 }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
      new Response('plain-ok', { status: 200, headers: { 'Content-Type': 'text/plain; charset=utf-8' } }),
      new Response(null, { status: 200 }),
      new Response('', { status: 200 }),
      new Response(JSON.stringify({ nested: true }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
      new Response(JSON.stringify({ legacy: true }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
      new Response(JSON.stringify({ legacy: true }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
      new Response(JSON.stringify({ legacy: true }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
      new Response(JSON.stringify({ legacy: true }), { status: 200, headers: { 'Content-Type': 'application/json' } }),
      new Response(JSON.stringify({ error: 'plugin token expired' }), { status: 401, headers: { 'Content-Type': 'application/json' } }),
    ];
    vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
      calls.push({
        url: input,
        method: init?.method ?? 'GET',
        headers: (init?.headers as Record<string, string>) ?? {},
      });
      return responses.shift()!;
    }));

    const unauthorizedHandler = vi.fn();
    setUnauthorizedHandler(unauthorizedHandler);

    // Both /example/status and /v0/management/example/status select the exact same v8 scoped target
    // and preserve 64-bit runtime_generation above Number.MAX_SAFE_INTEGER without rounding.
    expect(await api.invokePluginRoute<{ ok: number }>(v8Plugin, 'GET', '/example/status')).toEqual({ ok: 1 });
    expect(await api.invokePluginRoute<string>(v8Plugin, 'POST', '/v0/management/example/status', {
      headers: { 'x-cpa-plugin-generation': '99' },
      query: '?',
    })).toBe('plain-ok');
    // HEAD and empty 200 responses resolve cleanly without JSON parse errors.
    expect(await api.invokePluginRoute<void>(v8Plugin, 'HEAD', '/example/status')).toBeUndefined();
    expect(await api.invokePluginRoute<void>(v8Plugin, 'POST', '/example/status')).toBeUndefined();
    // Single-pass prefix stripping: nested `/v0/management/v0/management/foo` strips only the outer prefix.
    expect(await api.invokePluginRoute<{ nested: boolean }>(v8Plugin, 'GET', '/v0/management/v0/management/foo')).toEqual({ nested: true });

    // Legacy fallback (omitted runtime_generation) targets /v0/management<subpath> AND preserves X-OMC-Plugin-ID
    // so v8 gateways still bind ownership to the selected plugin rather than another plugin sharing the path.
    expect(await api.invokePluginRoute(legacyPlugin, 'GET', '/example/status')).toEqual({ legacy: true });
    expect(await api.invokePluginRoute(legacyPlugin, 'GET', '/v0/management/example/status')).toEqual({ legacy: true });
    expect(await api.invokePluginRoute(legacyPlugin, 'GET', '/example/status', {
      headers: { 'x-omc-plugin-id': 'explicit-owner' },
    })).toEqual({ legacy: true });
    // Blank or whitespace-only owner headers must not suppress the selected plugin ID on legacy fallback.
    expect(await api.invokePluginRoute(legacyPlugin, 'GET', '/example/status', {
      headers: { 'x-omc-plugin-id': '   ' },
    })).toEqual({ legacy: true });

    // A plugin-returned 401 rejects with ApiError(401) without signing out the console session.
    await expect(api.invokePluginRoute(v8Plugin, 'GET', '/example/status')).rejects.toMatchObject({
      constructor: ApiError,
      status: 401,
    });
    expect(unauthorizedHandler).not.toHaveBeenCalled();

    // Invalid or empty plugin ID throws on BOTH v8 and legacy fallback paths instead of silently dropping ownership.
    await expect(
      api.invokePluginRoute({ id: '../evil', runtime_generation: largeGen }, 'GET', '/example/status'),
    ).rejects.toThrow('Invalid plugin ID');
    await expect(
      api.invokePluginRoute({ id: '../evil' }, 'GET', '/example/status'),
    ).rejects.toThrow('Invalid plugin ID');
    await expect(
      api.invokePluginRoute({ id: '' }, 'GET', '/example/status'),
    ).rejects.toThrow('Invalid plugin ID');

    expect(calls[0]!.url).toBe('/omc/api/v1/plugin-host/v8/management/plugin-routes/alpha/example/status');
    expect(calls[0]!.headers['X-CPA-Plugin-Generation']).toBe(largeGen);
    expect(calls[0]!.headers['X-CPA-Plugin-SHA256']).toBe(sha);
    expect(calls[0]!.headers['X-OMC-Plugin-ID']).toBeUndefined();

    expect(calls[1]!.url).toBe('/omc/api/v1/plugin-host/v8/management/plugin-routes/alpha/example/status');
    expect(calls[1]!.headers['x-cpa-plugin-generation']).toBe('99');
    expect(calls[1]!.headers['X-CPA-Plugin-Generation']).toBeUndefined();
    expect(calls[1]!.headers['X-CPA-Plugin-SHA256']).toBe(sha);

    expect(calls[4]!.url).toBe('/omc/api/v1/plugin-host/v8/management/plugin-routes/alpha/v0/management/foo');

    expect(calls[5]!.url).toBe('/omc/api/v1/plugin-host/v0/management/example/status');
    expect(calls[5]!.headers['X-CPA-Plugin-Generation']).toBeUndefined();
    expect(calls[5]!.headers['X-OMC-Plugin-ID']).toBe('alpha');
    expect(calls[6]!.url).toBe('/omc/api/v1/plugin-host/v0/management/example/status');
    expect(calls[6]!.headers['X-OMC-Plugin-ID']).toBe('alpha');
    expect(calls[7]!.headers['x-omc-plugin-id']).toBe('explicit-owner');
    expect(calls[7]!.headers['X-OMC-Plugin-ID']).toBeUndefined();
    expect(calls[8]!.headers['X-OMC-Plugin-ID']).toBe('alpha');
    expect(calls[8]!.headers['x-omc-plugin-id']).toBeUndefined();
  });
});

describe('plugin model refresh contract', () => {
  it('posts per-plugin refresh and optional catalog plugin refresh options under configured basePath', async () => {
    vi.stubGlobal('window', { __OMCPA_CONFIG__: { basePath: '/omc' } });
    const calls: Array<{ url: string; method: string; body?: string }> = [];
    vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
      calls.push({
        url: input,
        method: init?.method ?? 'GET',
        body: typeof init?.body === 'string' ? init.body : undefined,
      });
      if (input.includes('/models/refresh')) {
        return new Response(
          JSON.stringify({ status: 'ok', plugin_id: 'workbuddy', refreshed_auths: 2, registered_models: 15 }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(
        JSON.stringify({
          ok: true,
          catalogs: [
            { catalog: 'catalog', status: 'refreshed', changed_providers: [] },
            { catalog: 'codex-catalog', status: 'refreshed', changed_providers: [] },
            { catalog: 'devin-catalog', status: 'skipped', changed_providers: [] },
          ],
          changed_providers: [],
          plugins: [{ plugin_id: 'workbuddy', refreshed_auths: 2, registered_models: 15 }],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }));

    const pluginResult = await api.refreshPluginModels('workbuddy');
    expect(pluginResult).toEqual({ status: 'ok', plugin_id: 'workbuddy', refreshed_auths: 2, registered_models: 15 });
    expect(calls[0]).toEqual({
      url: '/omc/api/v1/management/plugins/workbuddy/models/refresh',
      method: 'POST',
      body: undefined,
    });

    await api.refreshModelCatalogs();
    expect(calls[1]).toEqual({
      url: '/omc/api/v1/management/model-square/refresh-catalogs',
      method: 'POST',
      body: undefined,
    });

    const catalogResult = await api.refreshModelCatalogs({ include_plugins: true });
    expect(calls[2]).toEqual({
      url: '/omc/api/v1/management/model-square/refresh-catalogs',
      method: 'POST',
      body: JSON.stringify({ include_plugins: true }),
    });
    expect(catalogResult.plugins).toEqual([{ plugin_id: 'workbuddy', refreshed_auths: 2, registered_models: 15 }]);
  });
});
