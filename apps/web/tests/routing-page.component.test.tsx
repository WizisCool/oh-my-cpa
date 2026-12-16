import type { QueryClient } from '@tanstack/react-query';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { expect, it } from 'vitest';
import { RoutingPage } from '../src/features/routing/RoutingPage';
import type { RoutingBoard, RoutingMember } from '../src/shared/types/routing';
import type { ManagementAuthFile } from '../src/shared/types/managementAuthFile';
import { installOmcApi, json } from './support/omcApi';
import { renderWithOmc } from './support/render';

const member = (key: string, name: string, priority: number, kind: RoutingMember['kind'] = 'credential'): RoutingMember => ({
  key, kind, id: key.split(':')[1], family: 'codex', name, priority,
  weights: [{ index: 0, auth_index: `auth-${name}`, weight: null }],
  key_count: 1, is_disabled: false, is_unavailable: false, is_runtime_only: false,
});

const board: RoutingBoard = {
  revision: 'rev-1',
  settings: {
    strategy: 'round-robin', session_affinity: false, session_affinity_ttl: '', request_retry: 2,
    max_retry_credentials: 0, max_retry_interval: 30, disable_cooling: false, transient_error_cooldown_seconds: 0,
    force_model_prefix: false,
  },
  members: [
    member('credential:primary.json', 'Primary seat', 10),
    member('provider:claude-0', 'Anthropic Claude', 0, 'provider'),
    member('credential:backup.json', 'Backup seat', 0),
  ],
  partial: [],
};

function renderRoutingPage(client?: QueryClient) {
  const router = createMemoryRouter([
    { path: '/routing', element: <RoutingPage /> },
    { path: '/elsewhere', element: <h1>Other page</h1> },
  ], { initialEntries: ['/routing'] });
  return { ...renderWithOmc(<RouterProvider router={router} />, { client }), router };
}

async function arrangeAndApply(reply: Response | object) {
  const api = installOmcApi();
  api.on('GET', '/management/routing', () => board);
  api.on('PATCH', '/management/routing', () => reply);
  renderRoutingPage();

  const card = await screen.findByRole('listitem', { name: 'Backup seat' });
  card.focus();
  fireEvent.keyDown(card, { key: 'ArrowUp', altKey: true });
  await waitFor(() => expect(within(screen.getByRole('listitem', { name: 'Tier 1' })).getByRole('listitem', { name: 'Backup seat' })).toBeTruthy());
  fireEvent.click(screen.getByText('Fill first'));

  expect(await screen.findByText('2 changes')).toBeTruthy();
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }));
  return api;
}

it('applies an arrangement as one plan naming only what changed', async () => {
  const api = await arrangeAndApply({ is_complete: true, results: [], board: { ...board, revision: 'rev-2' } });
  expect(await screen.findByText('Routing applied')).toBeTruthy();
  const patches = api.requests.filter((request) => request.method === 'PATCH');
  expect(patches).toHaveLength(1);
  expect(patches[0].body).toEqual({
    revision: 'rev-1',
    settings: { strategy: 'fill-first' },
    members: [{ key: 'credential:backup.json', priority: 10 }],
  });
});

it('reports a plan refused for a changed board and offers a reload', async () => {
  await arrangeAndApply(json({ error: 'changed', code: 'routing_conflict' }, 409));
  expect(await screen.findByText('Routing changed elsewhere. Reload and arrange again.')).toBeTruthy();
  expect(screen.getByRole('button', { name: 'Reload' })).toBeTruthy();
});

it('steps a weight from its chip only while its editor is open', async () => {
  const api = installOmcApi();
  api.on('GET', '/management/routing', () => ({
    ...board,
    settings: { ...board.settings, strategy: 'weighted-round-robin' },
  }));
  renderRoutingPage();

  // One key, so the card carries one weight, and its editor is closed.
  const chip = await screen.findByRole('button', { name: 'Weight of Primary seat' });
  expect(chip.textContent).toBe('×1');

  // A wheel crossing the board belongs to its scroll: a routing weight does not change under a
  // reader who never opened it.
  fireEvent.wheel(chip, { deltaY: -100 });
  expect(chip.textContent).toBe('×1');

  fireEvent.click(chip);
  fireEvent.wheel(chip, { deltaY: -100 });
  expect(chip.textContent).toBe('×2');
});

const authFile = (name: string, email: string, displayName?: string): ManagementAuthFile => ({
  name, email, display_name: displayName, type: 'zcode', provider: 'zcode',
  disabled: false, unavailable: false, runtime_only: false, success: 0, failed: 0,
});

it('masks an account a credential is named after and reveals it on click', async () => {
  const account = 'operator@example.com';
  const api = installOmcApi({
    authFiles: [
      { file: authFile('zcode-acct.json', account), fields: {} },
      { file: authFile('zcode-named.json', account, 'Team seat'), fields: {} },
    ],
  });
  api.on('GET', '/management/routing', () => ({
    ...board,
    members: [
      { ...member('credential:zcode-acct.json', account, 10), family: 'zcode' },
      { ...member('credential:zcode-named.json', 'Team seat', 0), family: 'zcode' },
      member('provider:claude-0', 'Anthropic Claude', 0, 'provider'),
    ],
  }));
  renderRoutingPage();

  const card = await screen.findByRole('listitem', { name: 'op•••r@example.com' });
  expect(screen.queryByText(account)).toBeNull();

  fireEvent.click(within(card).getByText('op•••r@example.com'));
  expect(within(card).getByText(account)).toBeTruthy();
  // Revealing the card's text does not republish the name in the card's accessible name.
  expect(screen.getByRole('listitem', { name: 'op•••r@example.com' })).toBeTruthy();

  // The operator's own name for a credential is not identity material, so it stays whole and is no toggle.
  const named = screen.getByRole('listitem', { name: 'Team seat' });
  expect(within(named).queryByTitle('Show account')).toBeNull();
});

it('releases an explicit session-affinity binding from the policy panel', async () => {
  const api = installOmcApi();
  api.on('GET', '/management/routing', () => ({
    ...board,
    settings: { ...board.settings, session_affinity: true, session_affinity_ttl: '1h' },
  }));
  api.on('DELETE', '/management/routing/session-affinity', () => ({
    status: 'ok',
    session_id: 'sess-demo-1',
    removed: 2,
    cache_removed: 1,
    lcp_removed: 1,
    active: true,
  }));
  renderRoutingPage();

  const trigger = await screen.findByRole('button', { name: 'Release session' });
  fireEvent.click(trigger);

  const input = await screen.findByLabelText('Session ID');
  fireEvent.change(input, { target: { value: ' sess-demo-1 ' } });
  fireEvent.click(screen.getByRole('button', { name: 'Release session affinity' }));

  expect(await screen.findByText('Released 2 session-affinity bindings')).toBeTruthy();
  const deletes = api.requests.filter((request) => request.method === 'DELETE');
  expect(deletes).toHaveLength(1);
  expect(deletes[0].path).toBe('/management/routing/session-affinity');
  expect(deletes[0].query.get('session_id')).toBe('sess-demo-1');
});

it('preserves completed session-affinity releases and attempts remaining selectors when one credential fails', async () => {
  const api = installOmcApi();
  const multiKeyProvider: RoutingMember = {
    ...member('provider:claude-0', 'Anthropic Claude', 10, 'provider'),
    key_count: 3,
    weights: [
      { index: 0, auth_index: 'auth-a', weight: null },
      { index: 1, auth_index: 'auth-b', weight: null },
      { index: 2, auth_index: 'auth-c', weight: null },
    ],
  };
  api.on('GET', '/management/routing', () => ({
    ...board,
    settings: { ...board.settings, session_affinity: true, session_affinity_ttl: '1h' },
    members: [multiKeyProvider],
  }));
  api.on('DELETE', '/management/routing/session-affinity', (request) => {
    const authIndex = request.query.get('auth_index');
    if (authIndex === 'auth-b') {
      return json({ error: 'credential missing', code: 'credential_not_found' }, 404);
    }
    return {
      status: 'ok',
      auth_index: authIndex,
      removed: authIndex === 'auth-a' ? 2 : 1,
      cache_removed: 1,
      lcp_removed: 0,
      active: true,
    };
  });
  renderRoutingPage();

  const card = await screen.findByRole('listitem', { name: 'Anthropic Claude' });
  fireEvent.click(within(card).getByRole('button', { name: 'Change tier' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Release session affinity' }));

  expect(await screen.findByText(/Released 3 session-affinity bindings, but 1 credential failed/)).toBeTruthy();
  const deletes = api.requests.filter((request) => request.method === 'DELETE');
  expect(deletes.map((request) => request.query.get('auth_index'))).toEqual(['auth-a', 'auth-b', 'auth-c']);
});

it('disables other members session-affinity release actions while a release is pending', async () => {
  const api = installOmcApi();
  api.on('GET', '/management/routing', () => ({
    ...board,
    settings: { ...board.settings, session_affinity: true, session_affinity_ttl: '1h' },
  }));
  const held = api.hold('DELETE', '/management/routing/session-affinity');
  renderRoutingPage();

  const primaryCard = await screen.findByRole('listitem', { name: 'Primary seat' });
  fireEvent.click(within(primaryCard).getByRole('button', { name: 'Change tier' }));
  fireEvent.click(await screen.findByRole('button', { name: 'Release session affinity' }));
  await held.arrived;

  const backupCard = screen.getByRole('listitem', { name: 'Backup seat' });
  fireEvent.click(within(backupCard).getByRole('button', { name: 'Change tier' }));
  const backupRelease = await screen.findByRole('button', { name: 'Release session affinity' });
  expect((backupRelease as HTMLButtonElement).disabled).toBe(true);

  held.release({ status: 'ok', removed: 1, cache_removed: 1, lcp_removed: 0, active: true });
  expect(await screen.findByText('Released 1 session-affinity binding')).toBeTruthy();
});

it('saves weekly expiry priority boost policy and displays active boosted credentials', async () => {
  const api = installOmcApi({
    preferences: {
      omc_quota_priority_boost: { enabled: false, window_hours: 24, priority_delta: 10 },
    },
  });
  api.on('GET', '/management/routing', () => ({
    ...board,
    members: [
      {
        ...board.members[0]!,
        priority: 10,
        priority_boost: {
          original_priority: 0,
          boosted_priority: 10,
          reset_at_ms: Date.now() + 6 * 3600_000,
          boosted_at_ms: Date.now() - 60_000,
        },
      },
      board.members[1]!,
    ],
  }));
  api.on('PUT', '/preferences/omc_quota_priority_boost', (request) => ({
    key: 'omc_quota_priority_boost',
    value: request.body,
  }));
  renderRoutingPage();

  const panel = await screen.findByTestId('routing-priority-boost-panel');
  expect(within(panel).getByText('0 → 10')).toBeTruthy();

  const saveButton = within(panel).getByTestId('routing-priority-boost-save') as HTMLButtonElement;
  expect(saveButton.disabled).toBe(true);

  fireEvent.click(within(panel).getByRole('switch', { name: 'Auto-boost expiring accounts' }));
  await waitFor(() => expect(saveButton.disabled).toBe(false));
  fireEvent.click(saveButton);

  await waitFor(() => {
    expect(api.writes('/preferences/omc_quota_priority_boost')).toHaveLength(1);
  });
  expect(api.writes('/preferences/omc_quota_priority_boost')[0]?.body).toEqual({
    enabled: true,
    window_hours: 24,
    priority_delta: 10,
  });
});
