import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, expect, it, vi } from 'vitest';
import { QUERY_KEYS } from '../src/shared/api/queryKeys';
import { reconcileStateSyncEvent } from '../src/shared/hooks/useEventSource';
import { ModelSquarePage } from '../src/features/modelSquare/ModelSquarePage';
import { ModelMark } from '../src/shared/components/ModelMark';
import { MODEL_ICONS_PREFERENCE } from '../src/shared/types/modelIcons';
import * as clipboard from '../src/shared/utils/clipboard';
import type { ModelSquareDirectory } from '../src/shared/types/modelSquare';
import { installOmcApi, json, type OmcApi } from './support/omcApi';
import { createTestQueryClient, renderWithOmc } from './support/render';

const CUSTOM = 'custom:0123456789abcdef0123456789abcdef';
const DIRECTORY: ModelSquareDirectory = {
  models: ['gpt-5', 'mystery-x'].map(id => ({ id, call_point: id, vision: 'unknown' })),
  model_info: {},
  providers: [],
  partial: [],
  routes: [],
};

beforeEach(() => {
  // jsdom has no IntersectionObserver; the picker only uses it to defer artwork requests.
  vi.stubGlobal('IntersectionObserver', class { observe() {} disconnect() {} });
});

function renderPage(preferences: Record<string, unknown> = {}, directory = DIRECTORY, client = createTestQueryClient(), route = '/model-square'): OmcApi {
  const api = installOmcApi({ preferences });
  api.on('GET', '/management/model-square', () => directory);
  api.on('GET', '/pricing', () => json({ error: 'unavailable' }, 503));
  api.on('GET', '/usage/facets', () => json({ error: 'unavailable' }, 503));
  api.on('GET', '/custom-icons', () => ({ icons: [] }));
  renderWithOmc(<ModelSquarePage />, { route, client });
  return api;
}

const row = (model: string) => waitFor(() => {
  const line = document.querySelector<HTMLElement>(`[data-model-row="${model}"]`);
  expect(line).not.toBeNull();
  return line!;
});
const details = (model: string) => screen.getByRole('button', { name: `View information for ${model}` });
const pickIconFor = async (model: string) => {
  await row(model);
  fireEvent.click(details(model));
  fireEvent.click(await screen.findByTestId('model-profile-icon'));
  return screen.findByRole('dialog', { name: 'Select model icon' });
};

it('picks a model icon from the details, and keeps the picker open when the save fails', async () => {
  const api = renderPage({ [MODEL_ICONS_PREFERENCE]: { 'mystery-x': 'Gemini' } });
  await row('gpt-5');
  api.on('PUT', `/preferences/${MODEL_ICONS_PREFERENCE}`, () => json({ error: 'write_failed' }, 500));
  const dialog = await pickIconFor('gpt-5');
  expect(within(dialog).queryByTestId('icon-picker-reset')).toBeNull();
  fireEvent.click(dialog.querySelector('[data-icon-id="Claude"]')!);
  await waitFor(() => expect(api.preferenceWrites()).toHaveLength(1));
  expect(screen.getByRole('dialog', { name: 'Select model icon' })).toBeTruthy();

  api.on('PUT', `/preferences/${MODEL_ICONS_PREFERENCE}`, (request, state) => {
    state.preferences[MODEL_ICONS_PREFERENCE] = request.body;
    return { key: MODEL_ICONS_PREFERENCE, value: request.body };
  });
  fireEvent.click(dialog.querySelector('[data-icon-id="Claude"]')!);
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Select model icon' })).toBeNull());
  // The write merges into the stored document rather than replacing another model's choice.
  expect(api.preferenceWrites().at(-1)?.value).toEqual({ 'mystery-x': 'Gemini', 'gpt-5': 'Claude' });
  await waitFor(async () => expect((await row('gpt-5')).innerHTML).toMatch(/claude/i));
});

it('resets an icon to the maker\'s own', async () => {
  const api = renderPage({ [MODEL_ICONS_PREFERENCE]: { 'gpt-5': CUSTOM, 'mystery-x': 'Gemini' } });
  const dialog = await pickIconFor('gpt-5');
  fireEvent.click(within(dialog).getByTestId('icon-picker-reset'));
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Select model icon' })).toBeNull());
  expect(api.preferenceWrites().at(-1)).toEqual({ key: MODEL_ICONS_PREFERENCE, value: { 'mystery-x': 'Gemini' } });
});

it('draws the icon an operator chose for a model wherever the console marks it', async () => {
  installOmcApi({ preferences: { [MODEL_ICONS_PREFERENCE]: { 'team/fast': 'Gemini' } } });
  const { container } = renderWithOmc(<>
    <ModelMark model="team/fast" fallbackModel="gpt-5" size={16} className="chosen" />
    <ModelMark model="gpt-5" size={16} className="maker" />
  </>);
  await waitFor(() => expect(container.querySelector('.chosen img, .chosen svg')?.outerHTML ?? '').toMatch(/gemini/i));
  expect(container.querySelector('.maker img, .maker svg')?.outerHTML ?? '').not.toMatch(/gemini/i);
});

it('an alias with one upstream shows the icon chosen for that upstream but resets only its own', async () => {
  const api = renderPage({ [MODEL_ICONS_PREFERENCE]: { 'gpt-5': 'Gemini' } }, {
    ...DIRECTORY,
    models: [{ id: 'team/fast', call_point: 'team/fast', vision: 'unknown' }],
    routes: [{ provider_id: 'relay', upstream_model: 'gpt-5', call_point: 'team/fast' }],
  });
  api.on('PUT', `/preferences/${MODEL_ICONS_PREFERENCE}`, (request, state) => {
    state.preferences[MODEL_ICONS_PREFERENCE] = request.body;
    return { key: MODEL_ICONS_PREFERENCE, value: request.body };
  });
  const line = await row('team/fast');
  await waitFor(() => expect(line.innerHTML).toMatch(/gemini/i));
  let dialog = await pickIconFor('team/fast');
  expect(screen.getByTestId('model-profile-icon').innerHTML).toMatch(/gemini/i);
  expect(within(dialog).queryByTestId('icon-picker-reset')).toBeNull();
  expect(dialog.querySelector('[data-icon-id="Gemini"]')?.getAttribute('aria-pressed')).toBe('true');
  fireEvent.click(dialog.querySelector('[data-icon-id="Claude"]')!);
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Select model icon' })).toBeNull());
  expect(api.preferenceWrites().at(-1)?.value).toEqual({ 'gpt-5': 'Gemini', 'team/fast': 'Claude' });

  fireEvent.click(screen.getByTestId('model-profile-icon'));
  dialog = await screen.findByRole('dialog', { name: 'Select model icon' });
  expect(within(dialog).getByTestId('icon-picker-reset')).toBeTruthy();
});

it('gates icon writes until the preferences document has loaded', async () => {
  const api = installOmcApi();
  api.on('GET', '/preferences', () => json({ error: 'unavailable' }, 503));
  api.on('GET', '/management/model-square', () => DIRECTORY);
  api.on('GET', '/pricing', () => json({ error: 'unavailable' }, 503));
  api.on('GET', '/usage/facets', () => json({ error: 'unavailable' }, 503));
  api.on('GET', '/custom-icons', () => ({ icons: [] }));
  renderWithOmc(<ModelSquarePage />, { route: '/model-square' });

  const dialog = await pickIconFor('gpt-5');
  fireEvent.click(dialog.querySelector('[data-icon-id="Claude"]')!);
  await act(async () => { await Promise.resolve(); });
  expect(api.preferenceWrites()).toHaveLength(0);
  expect(screen.getByRole('dialog', { name: 'Select model icon' })).toBeTruthy();
});

it('cancels an in-flight preferences read before updating model_icons so a late response cannot erase the pick', async () => {
  const client = createTestQueryClient();
  const api = renderPage({ [MODEL_ICONS_PREFERENCE]: { 'gpt-5': 'OpenAI' } }, DIRECTORY, client);
  await row('mystery-x');

  const staleRead = api.hold('GET', '/preferences');
  void client.invalidateQueries({ queryKey: QUERY_KEYS.preferences });
  await staleRead.arrived;

  const dialog = await pickIconFor('mystery-x');
  fireEvent.click(dialog.querySelector('[data-icon-id="Claude"]')!);
  await waitFor(() => expect(api.preferenceWrites()).toHaveLength(1));
  expect(api.preferenceWrites()[0].value).toEqual({ 'gpt-5': 'OpenAI', 'mystery-x': 'Claude' });

  staleRead.release(json({ preferences: { [MODEL_ICONS_PREFERENCE]: { 'gpt-5': 'OpenAI' } }, time_zone: { server_timezone: 'UTC' } }));
  await act(async () => { await Promise.resolve(); });
  expect(client.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences)?.[MODEL_ICONS_PREFERENCE]).toEqual({
    'gpt-5': 'OpenAI',
    'mystery-x': 'Claude',
  });
});

it('reconciles remote model_icons on state_sync while preserving unrelated and pending local preference edits', async () => {
  const client = createTestQueryClient();
  const api = installOmcApi({ preferences: { [MODEL_ICONS_PREFERENCE]: { 'gpt-5': 'OpenAI' }, omc_theme: 'dark' } });
  api.on('GET', '/management/model-square', () => DIRECTORY);
  api.on('GET', '/pricing', () => json({ error: 'unavailable' }, 503));
  api.on('GET', '/usage/facets', () => json({ error: 'unavailable' }, 503));
  api.on('GET', '/custom-icons', () => ({ icons: [] }));
  renderWithOmc(<><ModelMark model="gpt-5" size={16} className="live-model-mark" /><ModelSquarePage /></>, { route: '/model-square', client });
  const gptRow = await row('gpt-5');

  // Unrelated local optimistic edit in the shared preferences document survives icon reconciliation.
  client.setQueryData<Record<string, unknown>>(QUERY_KEYS.preferences, (cached) => ({ ...(cached ?? {}), omc_theme: 'light' }));
  api.state.preferences[MODEL_ICONS_PREFERENCE] = { 'gpt-5': 'Claude' };
  const tracker = { lastVersion: 1 };
  await act(async () => {
    await reconcileStateSyncEvent(client, { type: 'state_sync', version: 2, scopes: ['management-identity-directory'] }, tracker);
  });
  await waitFor(() => expect(gptRow.innerHTML).toMatch(/claude/i));
  await waitFor(() => expect(document.querySelector('.live-model-mark')?.innerHTML ?? '').toMatch(/claude/i));
  expect(client.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences)?.omc_theme).toBe('light');

  // A pending local model_icons write is preserved if a remote state_sync arrives before it settles,
  // and deferred reconciliation catches up if that local write fails.
  const pendingPut = api.hold('PUT', `/preferences/${MODEL_ICONS_PREFERENCE}`);
  const dialog = await pickIconFor('mystery-x');
  fireEvent.click(dialog.querySelector('[data-icon-id="Gemini"]')!);
  await pendingPut.arrived;

  api.state.preferences[MODEL_ICONS_PREFERENCE] = { 'gpt-5': 'DeepSeek' };
  await act(async () => {
    await reconcileStateSyncEvent(client, { type: 'state_sync', version: 3, scopes: ['management-identity-directory'] }, tracker);
  });
  expect(client.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences)?.[MODEL_ICONS_PREFERENCE]).toEqual({
    'gpt-5': 'Claude',
    'mystery-x': 'Gemini',
  });

  pendingPut.release(json({ error: 'write_failed' }, 500));
  await waitFor(() => expect(gptRow.innerHTML).toMatch(/deepseek/i));
  expect(client.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences)?.[MODEL_ICONS_PREFERENCE]).toEqual({
    'gpt-5': 'DeepSeek',
  });
});

const FAMILY: ModelSquareDirectory = { ...DIRECTORY, models: ['gpt-9', 'gpt-8', 'gpt-7', 'gpt-6', 'gpt-5', 'claude-opus-5'].map(id => ({ id, call_point: id, vision: 'unknown' })) };

it('opens a row anywhere but on its name, which copies, and pages through the list in its own order', async () => {
  const writeText = vi.fn<(text: string) => void>();
  vi.spyOn(clipboard, 'copyText').mockImplementation(async (text) => { writeText(text); return true; });
  renderPage({}, FAMILY);
  const first = await row('gpt-9');
  fireEvent.click(first.querySelector('[data-copy-model]')!);
  await waitFor(() => expect(writeText).toHaveBeenCalledWith('gpt-9'));
  expect(document.querySelector('[data-slot="sheet-title"]')).toBeNull();

  // The name's hint prints C, so the key answers on the name itself as well as on its row.
  const second = await row('gpt-8');
  for (const [target, model] of [[second.querySelector<HTMLElement>('[data-copy-model]')!, 'gpt-8'], [first, 'gpt-9']] as const) {
    writeText.mockClear();
    target.focus();
    fireEvent.keyDown(target, { key: 'c' });
    await waitFor(() => expect(writeText).toHaveBeenCalledExactlyOnceWith(model));
  }

  // A copy still being written does not undo the move made while it was.
  let finishCopy = () => {};
  vi.spyOn(clipboard, 'copyText').mockImplementation(text => { writeText(text); return new Promise(resolve => { finishCopy = () => resolve(true); }); });
  const list = first.closest<HTMLElement>('[role="table"]')!;
  const query = list.querySelector.bind(list);
  vi.spyOn(list, 'querySelector').mockImplementation((selector: string) => (selector.endsWith(':hover') ? second : query(selector)));
  first.focus();
  fireEvent.pointerMove(second);
  writeText.mockClear();
  fireEvent.keyDown(first, { key: 'c' });
  expect(writeText).toHaveBeenCalledExactlyOnceWith('gpt-8');
  const third = await row('gpt-7');
  third.focus();
  await act(async () => finishCopy());
  writeText.mockClear();
  fireEvent.keyDown(third, { key: 'c' });
  expect(writeText).toHaveBeenCalledExactlyOnceWith('gpt-7');

  fireEvent.click(first.querySelector('[role="cell"]:last-child')!);
  const title = () => document.querySelector('[data-slot="sheet-title"]')?.textContent;
  await waitFor(() => expect(title()).toBe('gpt-9'));
  fireEvent.click(screen.getByTestId('drawer-next'));
  await waitFor(() => expect(title()).toBe('gpt-8'));
});

it('chooses with the keys a desktop list uses, and compares two to four', async () => {
  renderPage({}, FAMILY);
  const cell = async (model: string) => (await row(model)).querySelector('[role="cell"]:last-child')!;
  fireEvent.click(await cell('gpt-9'), { ctrlKey: true });
  const compare = () => screen.getByTestId<HTMLButtonElement>('model-compare-open');
  expect(compare().disabled).toBe(true);
  fireEvent.click(await cell('gpt-7'), { shiftKey: true });
  expect(screen.getByText('3 selected')).toBeTruthy();
  fireEvent.click(await cell('gpt-5'), { shiftKey: true });
  expect(screen.getByText('5 selected')).toBeTruthy();
  expect(compare().disabled).toBe(true);
  // While choosing, a plain click picks.
  fireEvent.click(await cell('gpt-5'));
  expect(compare().disabled).toBe(false);
  fireEvent.click(compare());
  const comparison = await screen.findByRole('dialog', { name: 'Model comparison' });
  expect(within(comparison).getAllByRole('columnheader').map(head => head.textContent)).toEqual(['gpt-9', 'gpt-8', 'gpt-7', 'gpt-6']);
});

it('opens the name an address asks for once, and searches for one that is no longer advertised', async () => {
  renderPage({}, FAMILY, undefined, '/model-square?model=gpt-7');
  await waitFor(() => expect(document.querySelector('[data-slot="sheet-title"]')?.textContent).toBe('gpt-7'));
  cleanup();
  renderPage({}, FAMILY, undefined, '/model-square?model=gpt-retired');
  expect(await screen.findByText('No matching models')).toBeTruthy();
  expect(screen.getByRole<HTMLInputElement>('textbox', { name: /Search models/ }).value).toBe('gpt-retired');
});

it('stands the connections of a name side by side, and lets one go as it is switched off elsewhere', async () => {
  const relay = (id: string, name: string) => ({ id, family: 'openai-compatibility', name, endpoint_host: `${id}.example`, is_oauth: false });
  const serving = (...providers: ReturnType<typeof relay>[]): ModelSquareDirectory => ({ ...DIRECTORY, providers, routes: providers.map(({ id }) => ({ provider_id: id, upstream_model: 'gpt-5', call_point: 'gpt-5' })) });
  let directory = serving(...['North', 'South', 'East', 'West', 'Home'].map(name => relay(name.toLowerCase(), name)));
  const client = createTestQueryClient();
  const api = renderPage({}, directory, client);
  api.on('GET', '/management/model-square', () => directory);
  const cell = async () => (await row('gpt-5')).querySelector<HTMLElement>('[role="cell"]:last-child')!;
  // Past four, the last place counts the rest; the names are all there to be read.
  expect((await cell()).textContent).toBe('+2');
  expect((await cell()).getAttribute('aria-label')).toBe('North, South, East, West, Home');
  expect((await cell()).dataset.tip).toBe('North: north.example\nSouth: south.example\nEast: east.example\nWest: west.example\nHome: home.example');

  directory = serving(relay('north', 'North'));
  await act(async () => { await reconcileStateSyncEvent(client, { type: 'state_sync', version: 2, scopes: ['management-providers'] }, { lastVersion: 1 }); });
  await waitFor(async () => expect((await cell()).textContent).toBe('North'));
});

it('sends include_plugins on catalog refresh and reports per-plugin outcomes alongside built-in catalogs', async () => {
  const api = renderPage();
  await row('gpt-5');

  // 1. CPA v8.1.42+ success with per-plugin refresh outcomes keeps the built-in success wording.
  api.on('POST', '/management/model-square/refresh-catalogs', (request) => {
    expect(request.body).toEqual({ include_plugins: true });
    return {
      ok: true,
      catalogs: [
        { catalog: 'catalog', status: 'refreshed', changed_providers: ['claude'] },
        { catalog: 'codex-catalog', status: 'refreshed', changed_providers: ['codex'] },
        { catalog: 'devin-catalog', status: 'refreshed', changed_providers: [] },
      ],
      changed_providers: ['claude', 'codex'],
      plugins: [
        { plugin_id: 'workbuddy', refreshed_auths: 2, registered_models: 12 },
      ],
    };
  });
  const refreshBtn = screen.getByRole('button', { name: 'Refresh catalogs' });
  fireEvent.click(refreshBtn);
  expect(await screen.findByText('Model catalogs refreshed')).toBeTruthy();
  expect(screen.getByText('Plugin models refreshed')).toBeTruthy();
  expect(screen.getByText('workbuddy')).toBeTruthy();
  expect(screen.getByText('12 models registered, models updated for 2 credentials')).toBeTruthy();

  // 2. Partial 502 plugin refresh failure reports the plugin failure alongside the built-in catalogs (including all-skipped).
  api.on('POST', '/management/model-square/refresh-catalogs', () => json({
    ok: false,
    code: 'catalog_refresh_failed',
    plugin_error_code: 'plugin_model_refresh_failed',
    catalogs: [
      { catalog: 'catalog', status: 'skipped', changed_providers: [] },
      { catalog: 'codex-catalog', status: 'skipped', changed_providers: [] },
      { catalog: 'devin-catalog', status: 'skipped', changed_providers: [] },
    ],
    changed_providers: [],
    plugins: [
      { plugin_id: 'alpha', refreshed_auths: 1, registered_models: 4 },
    ],
  }, 502));
  fireEvent.click(refreshBtn);
  expect(await screen.findByText('Some plugin models could not be refreshed')).toBeTruthy();
  expect(screen.getByText('CPA could not refresh some plugin models')).toBeTruthy();
  expect(screen.getByText('alpha')).toBeTruthy();
  expect(screen.getByText('4 models registered, models updated for 1 credential')).toBeTruthy();

  // 3. Unconfirmed outcome (e.g. provenance refresh failure) retains refreshed plugin outcomes on the warning toast.
  api.on('POST', '/management/model-square/refresh-catalogs', () => json({
    ok: false,
    code: 'catalog_refresh_failed',
    catalogs: [
      { catalog: 'catalog', status: 'refreshed', changed_providers: ['claude'] },
      { catalog: 'codex-catalog', status: 'refreshed', changed_providers: [] },
      { catalog: 'devin-catalog', status: 'skipped', changed_providers: [] },
    ],
    changed_providers: ['claude'],
    plugins: [
      { plugin_id: 'beta', refreshed_auths: 1, registered_models: 3 },
    ],
  }, 502));
  fireEvent.click(refreshBtn);
  expect(await screen.findByText('CPA did not confirm the catalog refresh')).toBeTruthy();
  expect(screen.getByText('beta')).toBeTruthy();
  expect(screen.getByText('3 models registered, models updated for 1 credential')).toBeTruthy();
});
