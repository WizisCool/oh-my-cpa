import React from 'react';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { RouterProvider, createMemoryRouter } from 'react-router-dom';
import { installOmcApi, json } from './support/omcApi';
import { preferReducedMotionForTest, renderWithOmc } from './support/render';
import { WarmupSettingsDrawer } from '../src/features/oauth/credentials/CredentialWarmup';
import { OAuthManagementPage } from '../src/features/oauth/OAuthManagementPage';
import type { ManagementAuthFile } from '../src/shared/types/managementAuthFile';
import type { WarmupRun, WarmupStateView, WarmupTask } from '../src/shared/types/warmup';
import { createWarmupFixture } from '../../../scripts/acceptance/warmup-fixture.mjs';
import { canSaveWarmupTask, defaultWarmupTaskInput, hasCustomTaskName, WARMUP_TASK_ORDER_PREFERENCE } from '../src/shared/types/warmup';

function mount(children: React.ReactNode) {
  const omc = installOmcApi();
  omc.serve(/\/warmup(\/|$)/, createWarmupFixture());
  const surface = renderWithOmc(children, { isStrict: true });
  return { ...surface, omc, get requests() { return omc.requests; } };
}

it('validates task drafts and recognises server-made names', () => {
  const draft = defaultWarmupTaskInput({
    timezone: 'UTC',
    providers: [{
      provider: 'claude',
      accounts: [{
        auth_index: 'exact-claude',
        name: 'claude.json',
        provider: 'claude',
        models: ['claude-sonnet-4-6', 'claude-haiku-4-5'],
        auto_model: 'claude-haiku-4-5',
        windows: [{ id: 'five_hour', label: '5h', used_percent: null }],
      }],
    }],
  });
  expect(canSaveWarmupTask(draft)).toBe(true);
  expect(canSaveWarmupTask({ ...draft, provider: '' })).toBe(false);
  expect(canSaveWarmupTask({ ...draft, trigger: { kind: 'daily', time: '24:00', time_zone: 'UTC' } })).toBe(false);
  // A server-made name is frozen at save time, so it reads as unnamed and follows later edits.
  expect(hasCustomTaskName({ ...draft, name: 'claude.json (five_hour)' })).toBe(false);
  // Names saved before the parenthesised form still read as generated.
  expect(hasCustomTaskName({ ...draft, name: 'claude.json \u00b7 five_hour' })).toBe(false);
  expect(hasCustomTaskName({ ...draft, name: 'Morning' })).toBe(true);
});

it('runs a task manually and clears its history', async () => {
  const surface = mount(<WarmupSettingsDrawer open onClose={vi.fn()} />);
  await screen.findByText('claude.json 窗口重置后 (5h)');

  fireEvent.click(await screen.findByRole('button', { name: 'Send once now' }));
  const history = await screen.findByTestId('warmup-last-result');
  expect(await within(history).findByText('Succeeded')).toBeTruthy();
  expect(surface.requests.filter((request) => request.method === 'POST' && request.path.endsWith('/run'))).toHaveLength(1);

  fireEvent.click(screen.getByTestId('warmup-clear-runs'));
  // The trigger and the confirmation's verb share a name; the confirmation opens last.
  fireEvent.click((await screen.findAllByRole('button', { name: 'Clear history' })).at(-1)!);
  await screen.findByText('No runs recorded yet');
  const clears = surface.requests.filter((request) => request.method === 'DELETE' && request.path.includes('/warmup/runs'));
  expect(clears).toHaveLength(1);
  expect(clears[0].query.getAll('task_id')).toEqual([]);
  surface.unmount();
});

it('creates a new warmup task from the settings drawer', async () => {
  const surface = mount(<WarmupSettingsDrawer open onClose={vi.fn()} />);
  await screen.findByText('claude.json 窗口重置后 (5h)');

  fireEvent.click(screen.getByTestId('warmup-add-task'));
  const dialog = await screen.findByTestId('warmup-task-editor');
  // A grouped window names its model group as well as its period, which does not fit one row
  // of options: laid out as a row, each label was truncated to its middle and two providers'
  // five-hour windows read alike.
  expect(within(dialog).getByRole('radiogroup', { name: 'Target window' }).getAttribute('aria-orientation')).toBe('vertical');
  // The default Auto model (`value: ""`) is rendered in the select trigger, not left blank.
  expect(within(dialog).getByRole('combobox', { name: 'Warmup model' }).textContent).toContain('Auto (claude-haiku-4-5)');
  fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'Morning Claude Warmup' } });
  fireEvent.click(screen.getByRole('button', { name: 'Save' }));
  await screen.findByText('Morning Claude Warmup');

  const creates = surface.requests.filter((request) => request.method === 'POST' && request.path.endsWith('/tasks'));
  expect(creates).toHaveLength(1);
  expect(creates[0].body).toMatchObject({
    name: 'Morning Claude Warmup',
    enabled: true,
    provider: 'claude',
    auth_index: 'exact-claude',
    trigger: { kind: 'window', window: 'five_hour' },
  });
  surface.unmount();
});

it('keeps an open draft when a background refresh fails', async () => {
  const surface = mount(<WarmupSettingsDrawer open onClose={vi.fn()} />);
  await screen.findByText('claude.json 窗口重置后 (5h)');

  fireEvent.click(screen.getByTestId('warmup-add-task'));
  const dialog = await screen.findByTestId('warmup-task-editor');
  fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'Unsaved draft' } });

  surface.omc.on('GET', /\/warmup\/settings$/, () => json({ code: 'warmup_unavailable', error: 'warmup_unavailable' }, 503));
  await act(() => surface.client.refetchQueries({ queryKey: ['quota-warmup-settings'] }));
  // The query tells its observers on the next task, so the failure reaches the drawer only then.
  await act(() => new Promise((resolve) => setTimeout(resolve, 0)));

  expect(surface.client.getQueryState(['quota-warmup-settings'])?.status).toBe('error');
  expect(within(screen.getByTestId('warmup-task-editor')).getByLabelText('Name')).toHaveProperty('value', 'Unsaved draft');
  surface.unmount();
});

it('groups warmup tasks by provider, supports drag-handle reordering per group, and persists order in preferences', async () => {
  const omc = installOmcApi();
  omc.serve(/\/warmup(\/|$)/, createWarmupFixture({
    initialTasks: [
      {
        id: 't_claude_first',
        name: 'Claude first',
        enabled: true,
        provider: 'claude',
        auth_index: 'exact-claude',
        account: 'claude-a.json',
        model: '',
        trigger: { kind: 'window', window: 'five_hour' },
        created_at: '2026-10-13T05:00:00Z',
        updated_at: '2026-10-13T05:00:00Z',
      },
      {
        id: 't_codex_only',
        name: 'Codex task',
        enabled: true,
        provider: 'codex',
        auth_index: 'exact-codex',
        account: 'codex.json',
        model: '',
        trigger: { kind: 'window', window: 'weekly' },
        created_at: '2026-10-13T05:01:00Z',
        updated_at: '2026-10-13T05:01:00Z',
      },
      {
        id: 't_claude_second',
        name: 'Claude second',
        enabled: true,
        provider: 'claude',
        auth_index: 'exact-claude-2',
        account: 'claude-b.json',
        model: '',
        trigger: { kind: 'window', window: 'seven_day' },
        created_at: '2026-10-13T05:02:00Z',
        updated_at: '2026-10-13T05:02:00Z',
      },
    ],
  }));
  const surface = renderWithOmc(<WarmupSettingsDrawer open onClose={vi.fn()} />, { isStrict: true });

  await screen.findByTestId('warmup-status');
  const claudeSection = screen.getByTestId('warmup-provider-claude');
  const codexSection = screen.getByTestId('warmup-provider-codex');
  const claudeRowIds = () => Array.from(claudeSection.querySelectorAll<HTMLElement>('[data-reorder-key]')).map((el) => el.dataset.reorderKey);
  expect(claudeRowIds()).toEqual(['t_claude_first', 't_claude_second']);
  // Single-task provider group does not render a drag handle.
  expect(codexSection.querySelectorAll('[data-reorder-handle]')).toHaveLength(0);

  const firstHandle = await within(claudeSection).findByRole('button', { name: /Claude first/ });
  fireEvent.keyDown(firstHandle, { key: 'ArrowDown' });

  expect(claudeRowIds()).toEqual(['t_claude_second', 't_claude_first']);
  await waitFor(() => {
    const prefWrites = omc.requests.filter((r) => r.method === 'PUT' && r.path === `/preferences/${WARMUP_TASK_ORDER_PREFERENCE}`);
    expect(prefWrites).toHaveLength(1);
    expect(prefWrites[0].body).toEqual({ claude: ['t_claude_second', 't_claude_first'] });
  });
  surface.unmount();
});

function oauthFile(name: string, authIndex: string, type: string, patch: Partial<ManagementAuthFile> = {}): ManagementAuthFile {
  return { name, auth_index: authIndex, type, provider: type, disabled: false, unavailable: false, runtime_only: false, success: 0, failed: 0, ...patch };
}

function warmupTask(id: string, authIndex: string, provider: string, patch: Partial<WarmupTask> = {}): WarmupTask {
  return {
    id, name: '', enabled: true, provider, auth_index: authIndex, account: '', model: '',
    trigger: { kind: 'daily', time: '08:00', time_zone: 'UTC' },
    created_at: '2026-10-13T05:00:00Z', updated_at: '2026-10-13T05:00:00Z',
    ...patch,
  };
}

function warmupRun(id: string, task: WarmupTask, outcome: WarmupRun['outcome'], at: string, message?: string): WarmupRun {
  return {
    id, task_id: task.id, task_name: task.name, at, outcome, source: 'schedule',
    provider: task.provider, auth_index: task.auth_index, account: task.account, model: 'gpt-5.4-mini', message,
  };
}

/** OAuth Management with four credentials: two warming up, one failing, one paused; and a broken one. */
function mountFleet(layout: 'list' | 'cards' = 'list') {
  preferReducedMotionForTest();
  window.localStorage.setItem('omc-lang', 'en');
  const files = [
    oauthFile('alpha.json', 'alpha', 'codex'),
    oauthFile('bravo.json', 'bravo', 'codex'),
    oauthFile('charlie.json', 'charlie', 'claude'),
    oauthFile('delta.json', 'delta', 'codex'),
    oauthFile('echo.json', 'echo', 'claude', { status: 'error', status_message: 'token revoked' }),
  ];
  const daily = warmupTask('t-alpha-daily', 'alpha', 'codex');
  const window5h = warmupTask('t-alpha-window', 'alpha', 'codex', { trigger: { kind: 'window', window: 'five_hour' } });
  const failing = warmupTask('t-bravo', 'bravo', 'codex', { name: 'Morning Bravo' });
  const paused = warmupTask('t-charlie', 'charlie', 'claude', { enabled: false });
  const state: WarmupStateView = {
    tasks: [daily, window5h, failing, paused],
    runs: [
      warmupRun('r-bravo', failing, 'failed', '2026-10-13T08:00:00Z', 'model_unavailable'),
      warmupRun('r-charlie', paused, 'failed', '2026-10-13T07:00:00Z', 'credential_disabled'),
      warmupRun('r-alpha', daily, 'ok', '2026-10-13T06:00:00Z'),
    ],
    next: { 't-alpha-daily': '2026-10-14T08:00:00.000Z', 't-alpha-window': null, 't-bravo': '2026-10-14T08:00:00.000Z', 't-charlie': null },
    timeline: [],
    catalog: {
      timezone: 'UTC',
      providers: [{
        provider: 'codex',
        accounts: ['alpha', 'bravo'].map((index) => ({
          auth_index: index, name: `${index}.json`, provider: 'codex', models: ['gpt-5.4-mini'], auto_model: 'gpt-5.4-mini', windows: [],
        })),
      }],
    },
  };
  const api = installOmcApi({ authFiles: files.map((file) => ({ file, fields: {} })) });
  api.on('GET', '/management/quota', () => ({ quotas: [] }));
  let served = state;
  api.on('GET', '/management/quota/warmup/settings', () => served);
  const router = createMemoryRouter([{ path: '*', element: <OAuthManagementPage /> }], {
    initialEntries: [layout === 'cards' ? '/oauth-management?layout=cards' : '/oauth-management'],
  });
  const view = renderWithOmc(<RouterProvider router={router} />);
  const badgeOf = (name: string) => {
    const record = screen.getAllByTestId('oauth-credential-record').find((entry) => entry.getAttribute('data-file-name') === name)!;
    return within(record).queryByTestId('oauth-credential-warmup');
  };
  return {
    ...view,
    api,
    state,
    badgeOf,
    serve: (next: WarmupStateView) => { served = next; },
  };
}

const attentionOf = (testId: string) => within(screen.getByTestId(testId)).queryByTestId('oauth-provider-attention')?.getAttribute('aria-label') ?? null;

it.each(['list', 'cards'] as const)('marks each credential\'s warmup in the %s view and says a failure in words without touching its health', async (layout) => {
  const fleet = mountFleet(layout);
  try {
    await waitFor(() => expect(fleet.badgeOf('bravo.json')?.getAttribute('data-warmup-state')).toBe('failed'));
    const alphaBadge = fleet.badgeOf('alpha.json')!;
    const bravoBadge = fleet.badgeOf('bravo.json')!;
    const charlieBadge = fleet.badgeOf('charlie.json')!;
    expect(alphaBadge.getAttribute('data-warmup-state')).toBe('enabled');
    expect(alphaBadge.className).toContain('tag');
    expect(alphaBadge.className).toContain('is-icon-only');
    expect(alphaBadge.textContent).toBe('');
    expect(alphaBadge.getAttribute('aria-label')).toContain('Warmup (2)');
    expect(bravoBadge.getAttribute('aria-label')).toContain('Warmup failed');
    // A paused task's old failure is history: the credential reads paused and flags nothing.
    expect(charlieBadge.getAttribute('data-warmup-state')).toBe('paused');
    expect(charlieBadge.getAttribute('aria-label')).toContain('Warmup paused');
    expect(fleet.badgeOf('delta.json')).toBeNull();
    // The marks never change with what went wrong: the failure is the credential's notice, and only its own.
    const notices = screen.getAllByTestId('oauth-credential-notice');
    expect(notices.map((notice) => notice.textContent)).toEqual(['Warmup failed']);
    expect(within(bravoBadge.closest<HTMLElement>('[data-testid="oauth-credential-record"]')!).getByTestId('oauth-credential-notice')).toBe(notices[0]);
    // Keyboard focus / hover on the icon tag surfaces its warmup TipCard readout.
    fireEvent.keyDown(document, { key: 'Tab' });
    act(() => alphaBadge.focus());
    const okTip = await screen.findByRole('tooltip');
    expect(okTip.textContent).toContain('Warmup (2)');
    expect(okTip.className).toContain('max-w-[min(420px,calc(100vw-24px))]');
    const okValue = okTip.querySelector('.text-success');
    expect(okValue?.textContent).toContain('Succeeded');
    // Warmup status/timestamp values stay on one line while long trigger labels shrink/truncate if tight.
    expect(okValue?.className).toContain('whitespace-nowrap');
    expect(okValue?.className).not.toContain('overflow-wrap:anywhere');
    expect(okValue?.parentElement?.className).toContain('shrink-0');
    const okLabelWrap = okValue?.parentElement?.previousElementSibling;
    expect(okLabelWrap?.className).toContain('min-w-0');
    expect(okLabelWrap?.className).not.toContain('shrink-0');
    expect(okLabelWrap?.firstElementChild?.className).toContain('min-w-0');
    expect(okLabelWrap?.firstElementChild?.className).not.toContain('max-w-[196px]');
    expect(okTip.innerHTML).not.toContain('--trend-up');
    act(() => alphaBadge.blur());
    act(() => bravoBadge.focus());
    const tip = await screen.findByRole('tooltip');
    expect(tip.textContent).toContain('Warmup failed');
    expect(tip.textContent).toContain('Morning Bravo');
    expect(tip.textContent).toContain('model_unavailable');
    act(() => bravoBadge.blur());
    // The failing warmup is not a credential problem: only the broken credential needs attention.
    const health = screen.getByTestId('oauth-health-filter');
    expect(within(health).getByRole('button', { name: /Needs attention/ }).textContent).toContain('1');
    // The tabs flag the warmup apart from the credential's own health.
    expect(attentionOf('oauth-provider-all')).toBe('1 need attention, 1 warmup issue');
    expect(attentionOf('oauth-provider-codex')).toBe('1 warmup issue');
    expect(attentionOf('oauth-provider-claude')).toBe('1 need attention');
    // A notice outside the health verdicts is still findable: the filter lists the ones in scope.
    fireEvent.click(screen.getByTestId('oauth-filter-toggle'));
    fireEvent.click(await screen.findByRole('combobox', { name: 'Notice' }));
    fireEvent.click(await screen.findByRole('option', { name: 'Warmup issue (1)' }));
    await waitFor(() => expect(screen.getAllByTestId('oauth-credential-record').map((record) => record.getAttribute('data-file-name'))).toEqual(['bravo.json']));
  } finally {
    fleet.unmount();
  }
});

it('opens a credential\'s warmup tasks and manages them from there', async () => {
  const fleet = mountFleet();
  try {
    await waitFor(() => expect(fleet.badgeOf('bravo.json')).not.toBeNull());
    // The page polls the summary, which reads stored state without CPA's model catalog.
    const summaries = fleet.api.requests.filter((request) => request.path === '/management/quota/warmup/settings');
    expect(summaries.length).toBeGreaterThan(0);
    expect(summaries.every((request) => request.query.get('include_catalog') === 'false')).toBe(true);

    fireEvent.click(fleet.badgeOf('bravo.json')!);
    const detail = await screen.findByTestId('oauth-credential-warmup-detail');
    const entry = within(detail).getByTestId('credential-warmup-task-t-bravo');
    expect(within(entry).getByText('Morning Bravo')).toBeTruthy();
    expect(within(entry).getByText('Daily at 08:00 (UTC)')).toBeTruthy();
    expect(within(entry).getByText('Enabled')).toBeTruthy();
    expect(within(entry).getByText('Failed')).toBeTruthy();
    expect(within(entry).getByText('model_unavailable')).toBeTruthy();
    expect(within(entry).getByText('Next run')).toBeTruthy();
    // The badge opens its own popover, not the credential's drawer.
    expect(fleet.api.requests.some((request) => request.path === '/management/auth-files/safe-fields')).toBe(false);

    fireEvent.click(within(detail).getByRole('button', { name: 'Manage warmup tasks' }));
    const scope = await screen.findByTestId('warmup-scope');
    expect(scope.textContent).toContain('Tasks for bravo.json');
    expect(await screen.findByTestId('warmup-task-t-bravo')).toBeTruthy();
    expect(screen.queryByTestId('warmup-task-t-alpha-daily')).toBeNull();
    // A task added here starts on this credential rather than on the first one listed.
    fireEvent.click(screen.getByRole('button', { name: 'New task' }));
    const editor = await screen.findByTestId('warmup-task-editor');
    expect(within(editor).getByRole('combobox', { name: 'Credential' }).textContent).toContain('bravo.json');
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(screen.queryByTestId('warmup-task-editor')).toBeNull());
    // The drawer reads the full state, models included, for its editor.
    expect(fleet.api.requests.some((request) => request.path === '/management/quota/warmup/settings' && !request.query.has('include_catalog'))).toBe(true);
    fireEvent.click(screen.getByRole('button', { name: 'Show all tasks' }));
    expect(await screen.findByTestId('warmup-task-t-alpha-daily')).toBeTruthy();
  } finally {
    fleet.unmount();
  }
});

it('disables reordering while scoped and leaves credential unset when scoped target is absent from catalog', async () => {
  const fleet = mountFleet();
  try {
    await waitFor(() => expect(fleet.badgeOf('alpha.json')).not.toBeNull());
    // alpha.json has two tasks under codex; while scoped, reordering stays off so hidden tasks keep their saved order.
    fireEvent.click(fleet.badgeOf('alpha.json')!);
    fireEvent.click(await screen.findByRole('button', { name: 'Manage warmup tasks' }));
    const codexGroup = await screen.findByTestId('warmup-provider-codex');
    expect(codexGroup.querySelectorAll('[data-reorder-handle]')).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: 'Show all tasks' }));
    await waitFor(() => expect(screen.getByTestId('warmup-provider-codex').querySelectorAll('[data-reorder-handle]').length).toBeGreaterThan(0));
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    await waitFor(() => expect(screen.queryByTestId('warmup-status')).toBeNull());

    // charlie.json is not in the catalog: creating a task while scoped does not silently select another credential.
    fireEvent.click(fleet.badgeOf('charlie.json')!);
    fireEvent.click(await screen.findByRole('button', { name: 'Manage warmup tasks' }));
    await screen.findByTestId('warmup-scope');
    fireEvent.click(screen.getByRole('button', { name: 'New task' }));
    const editor = await screen.findByTestId('warmup-task-editor');
    expect(within(editor).getByRole('combobox', { name: 'Credential' }).textContent).not.toContain('alpha.json');
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true);
  } finally {
    fleet.unmount();
  }
});

it('clears the warmup dot when the warmup recovers and keeps it for what remains', async () => {
  const fleet = mountFleet();
  try {
    await waitFor(() => expect(attentionOf('oauth-provider-codex')).toBe('1 warmup issue'));
    const [failing] = fleet.state.tasks.filter((entry) => entry.id === 't-bravo');
    fleet.serve({ ...fleet.state, runs: [warmupRun('r-bravo-ok', failing, 'ok', '2026-10-13T09:00:00Z'), ...fleet.state.runs] });
    // A state_sync for the warmup scope invalidates the warmup prefix, as the console's SSE handler does.
    await act(() => fleet.client.invalidateQueries({ queryKey: ['quota-warmup-settings'] }));
    await waitFor(() => expect(fleet.badgeOf('bravo.json')?.getAttribute('data-warmup-state')).toBe('enabled'));
    expect(attentionOf('oauth-provider-codex')).toBeNull();
    // The broken credential still needs a hand, so the dot on every account stays, saying only that.
    expect(attentionOf('oauth-provider-all')).toBe('1 need attention');
  } finally {
    fleet.unmount();
  }
});

it('shows a warmup read failure banner with retry while preserving cached badges on background failures', async () => {
  const fleet = mountFleet();
  try {
    await waitFor(() => expect(fleet.badgeOf('bravo.json')?.getAttribute('data-warmup-state')).toBe('failed'));
    // Simulate a failed background refresh: cached badges stay visible while the warning banner offers retry.
    fleet.api.on('GET', '/management/quota/warmup/settings', () => json({ error: 'warmup_unavailable' }, 503));
    await act(() => fleet.client.refetchQueries({ queryKey: ['quota-warmup-settings', 'summary'] }));
    await screen.findByText('Could not read warmup state');
    expect(fleet.badgeOf('bravo.json')?.getAttribute('data-warmup-state')).toBe('failed');
    expect(attentionOf('oauth-provider-codex')).toBe('1 warmup issue');

    // Recovering via Retry clears the error banner.
    fleet.api.on('GET', '/management/quota/warmup/settings', () => fleet.state);
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(screen.queryByText('Could not read warmup state')).toBeNull());
    expect(fleet.badgeOf('bravo.json')?.getAttribute('data-warmup-state')).toBe('failed');
  } finally {
    fleet.unmount();
  }
});
