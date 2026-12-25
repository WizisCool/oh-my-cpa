import { expect, test } from 'vitest';
import { defaultWarmupTaskInput, groupWarmupAccounts, groupWarmupTasks, type WarmupCatalog, type WarmupCatalogAccount, type WarmupRun, type WarmupStateView, type WarmupTask } from '../../src/shared/types/warmup';
import type { ManagementAuthFile } from '../../src/shared/types/managementAuthFile';
import { formatInstant } from '../../src/features/oauth/credentials/warmupFormat';
import { getDateTimeFormatter } from '../../src/shared/utils/dateTimeFormat';
import { buildOAuthWorkspaceProjection } from '../../src/features/oauth/oauthWorkspaceLogic';
import {
  credentialWarmupByRecord,
  isTaskInScope,
  latestRunsByTask,
  matchWarmupTasks,
  pinnedWarmupTasks,
  summarizeCredentialWarmup,
  warmupIssueKeys,
  warmupTargetOf,
  type CredentialWarmupTask,
} from '../../src/features/oauth/credentials/warmupStatus';

function account(authIndex: string, provider: string, patch: Partial<WarmupCatalogAccount> = {}): WarmupCatalogAccount {
  return {
    auth_index: authIndex,
    name: `${authIndex}.json`,
    provider,
    models: ['gpt-5.1-codex'],
    auto_model: 'gpt-5.1-codex',
    windows: [],
    ...patch,
  };
}

test('warmup timestamps preserve shared calendar formatting without a route-level formatter dependency', () => {
  const instant = '2026-12-20T22:45:00Z';
  const options = { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' } as const;
  for (const locale of ['en', 'fa-IR', 'fa', 'zh-CN', 'ru']) {
    for (const zone of ['UTC', 'Asia/Tehran', '', 'invalid-zone']) {
      const timeZone = !zone || zone === 'invalid-zone' ? 'UTC' : zone;
      expect(formatInstant(instant, zone, locale)).toBe(getDateTimeFormatter(locale, { ...options, timeZone }).format(Date.parse(instant)));
    }
  }
  expect(formatInstant(instant, 'Asia/Tehran', 'fa-IR')).not.toMatch(/[۰-۹]/);
  expect(formatInstant(null, 'UTC', 'fa-IR')).toBe('');
  expect(formatInstant('invalid-date', 'UTC', 'en')).toBe('invalid-date');
});

test('groupWarmupAccounts keeps the catalogue order and names each provider', () => {
  const catalog: WarmupCatalog = {
    timezone: 'UTC',
    providers: [
      { provider: 'codex', accounts: [account('codex-1', 'codex'), account('codex-2', 'codex')] },
      // A provider whose every credential was filtered out has no heading of its own.
      { provider: 'claude', accounts: [] },
      { provider: 'harbor', accounts: [account('harbor-1', 'harbor', { oauth_provider: 'harbor-cn' })] },
    ],
  };

  const groups = groupWarmupAccounts(catalog, new Map([['harbor', 'Harbor Labs']]));

  expect(groups.map((group) => group.provider)).toEqual(['codex', 'harbor']);
  expect(groups.map((group) => group.label)).toEqual(['Codex', 'Harbor Labs']);
  expect(groups[0].accounts.map((entry) => entry.auth_index)).toEqual(['codex-1', 'codex-2']);
  // The portal is what a credential's own mark is drawn from, so it travels with the account.
  expect(groups[1].accounts[0].oauth_provider).toBe('harbor-cn');
});

test('groupWarmupAccounts answers a missing catalogue with no groups', () => {
  expect(groupWarmupAccounts(undefined)).toEqual([]);
});

test('defaultWarmupTaskInput starts a new task on the first credential the picker offers', () => {
  const catalog: WarmupCatalog = {
    timezone: 'Asia/Shanghai',
    providers: [
      { provider: 'claude', accounts: [account('claude-off', 'claude', { disabled: true })] },
      { provider: 'codex', accounts: [account('codex-1', 'codex')] },
    ],
  };

  expect(defaultWarmupTaskInput(catalog)).toMatchObject({
    provider: 'codex',
    auth_index: 'codex-1',
    trigger: { kind: 'window', time_zone: 'Asia/Shanghai' },
  });
  // With nothing to choose, the draft names no credential rather than one the picker refuses.
  expect(defaultWarmupTaskInput({ ...catalog, providers: catalog.providers.slice(0, 1) }).auth_index).toBe('');
});

test('groupWarmupTasks groups tasks by provider in catalogue order', () => {
  const catalog: WarmupCatalog = {
    timezone: 'UTC',
    providers: [
      { provider: 'claude', accounts: [account('claude-1', 'claude')] },
      { provider: 'codex', accounts: [account('codex-1', 'codex')] },
    ],
  };
  const makeTask = (id: string, provider: string): WarmupTask => ({
    id,
    name: id,
    enabled: true,
    provider,
    auth_index: `${provider}-1`,
    account: `${provider}.json`,
    model: '',
    trigger: { kind: 'window', window: 'five_hour' },
    created_at: '2026-10-13T05:00:00Z',
    updated_at: '2026-10-13T05:00:00Z',
  });
  const groups = groupWarmupTasks([
    makeTask('t_codex_1', 'codex'),
    makeTask('t_claude_1', 'claude'),
    makeTask('t_custom_1', 'harbor'),
    makeTask('t_codex_2', 'codex'),
  ], catalog, new Map([['harbor', 'Harbor Labs']]));

  expect(groups.map((group) => ({ provider: group.provider, label: group.label, ids: group.tasks.map((t) => t.id) }))).toEqual([
    { provider: 'claude', label: 'Claude', ids: ['t_claude_1'] },
    { provider: 'codex', label: 'Codex', ids: ['t_codex_1', 't_codex_2'] },
    { provider: 'harbor', label: 'Harbor Labs', ids: ['t_custom_1'] },
  ]);
});

function authFile(name: string, authIndex: string, type: string, patch: Partial<ManagementAuthFile> = {}): ManagementAuthFile {
  return { name, auth_index: authIndex, type, provider: type, disabled: false, unavailable: false, runtime_only: false, success: 0, failed: 0, ...patch };
}

function task(id: string, patch: Partial<WarmupTask> = {}): WarmupTask {
  return {
    id,
    name: '',
    enabled: true,
    provider: 'codex',
    auth_index: '',
    account: '',
    model: '',
    trigger: { kind: 'daily', time: '08:00', time_zone: 'UTC' },
    created_at: '2026-10-13T05:00:00Z',
    updated_at: '2026-10-13T05:00:00Z',
    ...patch,
  };
}

function run(id: string, taskId: string, outcome: WarmupRun['outcome'], at: string, message?: string): WarmupRun {
  return { id, task_id: taskId, task_name: taskId, at, outcome, source: 'schedule', provider: 'codex', auth_index: '', account: '', model: 'gpt-5.4-mini', message };
}

function records() {
  return buildOAuthWorkspaceProjection([
    authFile('a.json', 'a', 'codex'),
    authFile('b.json', 'b', 'claude'),
    authFile('dup-1.json', 'dup', 'codex'),
    authFile('dup-2.json', 'dup', 'codex'),
    authFile('twin.json', 'twin-1', 'codex'),
    authFile('twin.json', 'twin-2', 'codex'),
  ], [], []).records;
}

test('warmup tasks attach to the one credential the server would send from', () => {
  const list = records();
  const keyOf = (index: string) => list.find((record) => record.authIndex === index)!.key;
  const matched = matchWarmupTasks(list, [
    task('by-index', { auth_index: 'a' }),
    // An auth index outranks a provider spelling, as it does when the task runs.
    task('by-index-any-provider', { auth_index: 'b', provider: 'codex' }),
    task('by-name', { account: 'b.json', provider: 'claude' }),
    task('by-name-wrong-provider', { account: 'b.json', provider: 'codex' }),
    // An index no credential carries any more falls back to the file name, as the server does.
    task('stale-index', { auth_index: 'gone', account: 'a.json', provider: 'codex' }),
    // Two credentials claim these, so neither draws them.
    task('shared-index', { auth_index: 'dup' }),
    task('shared-name', { account: 'twin.json' }),
  ]);
  const ids = (key: string) => matched.get(key)?.map((entry) => entry.id) ?? [];
  expect(ids(keyOf('a'))).toEqual(['by-index', 'stale-index']);
  expect(ids(keyOf('b'))).toEqual(['by-index-any-provider', 'by-name']);
  expect(list.filter((record) => record.authIndex === 'dup' || record.fileName === 'twin.json').flatMap((record) => ids(record.key))).toEqual([]);
  expect([...matched.values()].flat().map((entry) => entry.id)).not.toContain('by-name-wrong-provider');

  // The drawer, narrowed to one credential, lists the same tasks and those the page drew on it.
  // A pinned task remains in scope only while its target selectors stay unchanged.
  const stalePinned = task('pinned', { provider: 'claude', auth_index: 'gone', account: 'b.json' });
  const target = {
    ...warmupTargetOf(list.find((record) => record.authIndex === 'b')!, 'b'),
    pinnedTasks: pinnedWarmupTasks([stalePinned]),
  };
  expect(isTaskInScope(task('by-index', { auth_index: 'b' }), target)).toBe(true);
  expect(isTaskInScope(task('other', { auth_index: 'a', account: 'b.json', provider: 'claude' }), target)).toBe(false);
  expect(isTaskInScope(stalePinned, target)).toBe(true);
  // Editing a pinned task to target another credential removes it from the old credential's scope.
  expect(isTaskInScope({ ...stalePinned, provider: 'codex', auth_index: 'a', account: 'a.json' }, target)).toBe(false);
  // Re-saving a pinned task onto the scoped credential's current index keeps it in scope.
  expect(isTaskInScope({ ...stalePinned, auth_index: 'b' }, target)).toBe(true);
});

test('a task reads its newest run and honours per-task latest_runs past the bounded history', () => {
  const latest = latestRunsByTask([
    run('r3', 't1', 'ok', '2026-10-13T08:00:00Z'),
    run('r2', 't1', 'failed', '2026-10-13T07:00:00Z'),
    run('r1', 't2', 'unknown', '2026-10-13T06:00:00Z'),
    run('r0', 't2', 'failed', '2026-10-13T09:00:00Z'),
  ], {
    t3: run('r-old-fail', 't3', 'failed', '2026-10-01T00:00:00Z', 'quota_exhausted'),
  });
  expect(latest.get('t1')?.id).toBe('r3');
  expect(latest.get('t2')?.id).toBe('r0');
  expect(latest.get('t3')).toMatchObject({ id: 'r-old-fail', outcome: 'failed', message: 'quota_exhausted' });

  const list = records();
  const keyA = list.find((record) => record.authIndex === 'a')!.key;
  const fromLatest = credentialWarmupByRecord(list, {
    tasks: [task('t-old', { auth_index: 'a' })],
    runs: [],
    latest_runs: { 't-old': run('r-old-fail', 't-old', 'failed', '2026-10-01T00:00:00Z', 'quota_exhausted') },
    next: { 't-old': null },
  });
  expect(fromLatest.get(keyA)).toMatchObject({ state: 'failed', hasIssue: true });
  expect([...warmupIssueKeys(fromLatest)]).toEqual([keyA]);
});

test('a credential\'s warmup reads its most urgent task, and a paused failure is history', () => {
  const entry = (id: string, enabled: boolean, outcome?: WarmupRun['outcome']): CredentialWarmupTask => ({
    task: task(id, { enabled }),
    latest: outcome ? run(`r-${id}`, id, outcome, '2026-10-13T08:00:00Z') : undefined,
    next: null,
  });
  const read = (...tasks: CredentialWarmupTask[]) => {
    const summary = summarizeCredentialWarmup(tasks);
    return summary && { state: summary.state, enabledCount: summary.enabledCount, hasIssue: summary.hasIssue };
  };
  expect(read()).toBeUndefined();
  // A run in flight leads; another task's failure still flags the provider meanwhile.
  expect(read(entry('a', true, 'running'), entry('b', true, 'failed'))).toEqual({ state: 'running', enabledCount: 2, hasIssue: true });
  // A manual run of a paused task is shown while it sends.
  expect(read(entry('a', false, 'running'))).toEqual({ state: 'running', enabledCount: 0, hasIssue: false });
  expect(read(entry('a', true, 'failed'), entry('b', true, 'unknown'))).toEqual({ state: 'failed', enabledCount: 2, hasIssue: true });
  expect(read(entry('a', true, 'failed'), entry('b', true, 'ok'))).toEqual({ state: 'failed', enabledCount: 2, hasIssue: true });
  expect(read(entry('a', true, 'unknown'), entry('b', true))).toEqual({ state: 'unknown', enabledCount: 2, hasIssue: true });
  expect(read(entry('a', true, 'ok'), entry('b', true), entry('c', false, 'failed'))).toEqual({ state: 'enabled', enabledCount: 2, hasIssue: false });
  expect(read(entry('a', false, 'failed'), entry('b', false, 'unknown'))).toEqual({ state: 'paused', enabledCount: 0, hasIssue: false });
});

test('a warmup issue clears once a later run succeeds or the history is cleared', () => {
  const list = records();
  const keyA = list.find((record) => record.authIndex === 'a')!.key;
  const keyB = list.find((record) => record.authIndex === 'b')!.key;
  const base: WarmupStateView = {
    tasks: [task('t-a', { auth_index: 'a' }), task('t-b', { auth_index: 'b', provider: 'claude', enabled: false })],
    runs: [
      run('r2', 't-b', 'failed', '2026-10-13T07:30:00Z'),
      run('r1', 't-a', 'failed', '2026-10-13T07:00:00Z', 'model_unavailable'),
    ],
    next: { 't-a': '2026-10-14T08:00:00.000Z', 't-b': null },
    timeline: [],
    catalog: { providers: [], timezone: 'Asia/Shanghai' },
  };
  const failing = credentialWarmupByRecord(list, base);
  expect(failing.get(keyA)).toMatchObject({ state: 'failed', hasIssue: true, timeZone: 'Asia/Shanghai' });
  expect(failing.get(keyA)?.tasks[0]).toMatchObject({ next: '2026-10-14T08:00:00.000Z', latest: { message: 'model_unavailable' } });
  // A paused task's failure leaves the credential quiet and its provider unflagged.
  expect(failing.get(keyB)).toMatchObject({ state: 'paused', hasIssue: false });
  expect([...warmupIssueKeys(failing)]).toEqual([keyA]);

  const recovered = credentialWarmupByRecord(list, { ...base, runs: [run('r3', 't-a', 'ok', '2026-10-13T08:00:00Z'), ...base.runs] });
  expect(recovered.get(keyA)).toMatchObject({ state: 'enabled', hasIssue: false });
  expect(warmupIssueKeys(recovered).size).toBe(0);

  const cleared = credentialWarmupByRecord(list, { ...base, runs: [] });
  expect(cleared.get(keyA)).toMatchObject({ state: 'enabled', hasIssue: false });
  // A credential with no task has no entry at all.
  expect(cleared.size).toBe(2);
  expect(credentialWarmupByRecord(list, undefined).size).toBe(0);
});
