import React from 'react';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { createMemoryRouter, MemoryRouter, Route, RouterProvider, Routes, useBlocker, useNavigate, useSearchParams } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { DirectionProvider } from '@base-ui/react/direction-provider';
import { installOmcApi, json, type OmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';
import { AppLayout } from '../src/shared/components/common/AppLayout';
import { HeaderNav } from '../src/shared/components/common/HeaderNav';
import { useIsRouteActive, useIsRouteCommittedActive } from '../src/shared/performance/routeContract';
import { consoleRouteRegistry } from '../src/routePreload';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import { SidebarNavSettings } from '../src/features/settings/components/SidebarNavSettings';
import { buildNavGroups } from '../src/shared/components/common/navigation';
import { UPDATE_STATUS_QUERY_KEY } from '../src/shared/hooks/useUpdateNotice';
import { LOCKED_NAV_KEYS, applyNavOrder, retainVisibleGroups } from '../src/shared/types/sidebarNav';

let api: OmcApi;

const MODEL_ORDER = [
  'Dashboard', 'Agent', 'Playground', 'Model Square',
  'API Connections', 'OAuth Management', 'Key Management', 'Routing',
  'Request Records', 'Logs', 'Audit Trail',
  'Insights', 'Trends', 'Ranking', 'Model Pricing',
  'Plugin Management', 'Plugin Store',
  'Config', 'OMC Settings', 'System Information',
];

const mount = () => renderWithOmc(<SidebarNavSettings />, { isStrict: true });

async function openPanel() {
  fireEvent.click(screen.getByRole('button', { name: 'Manage entries' }));
  const dialog = await screen.findByTestId('sidebar-nav-dialog');
  await screen.findByRole('switch', { name: 'Dashboard' });
  return dialog;
}

async function readySwitch(accessibilityName: string) {
  const control = await screen.findByRole('switch', { name: accessibilityName });
  await waitFor(() => expect(control.hasAttribute('disabled')).toBe(false));
  return control;
}

async function readyButton(accessibilityName: string) {
  const button = await screen.findByRole('button', { name: accessibilityName });
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false));
  return button;
}

const rowOrder = (dialog: HTMLElement) =>
  [...dialog.querySelectorAll('.setting-title')].map((node) => node.textContent);

beforeEach(() => {
  api = installOmcApi();
});

describe('sidebar layout panel', () => {
  it('lists rail entries in model order, locks OMC Settings, hides entries, and resets visibility', async () => {
    const { container } = mount();
    const dialog = await openPanel();
    expect(rowOrder(dialog)).toEqual(MODEL_ORDER);
    const settingsToggle = screen.getByRole('switch', { name: 'OMC Settings' });
    expect(settingsToggle.hasAttribute('disabled')).toBe(true);
    expect(LOCKED_NAV_KEYS.has('/omc-settings')).toBe(true);

    const agent = await readySwitch('Agent');
    fireEvent.click(agent);
    await waitFor(() => expect(api.preferenceWrites()).toHaveLength(1));
    expect(api.preferenceWrites()[0]).toEqual({ key: 'omc_nav_hidden', value: ['/agent'] });

    const railKeys = retainVisibleGroups(buildNavGroups([]), new Set(['/agent']))
      .flatMap((group) => group.items.map((item) => item.key));
    expect(railKeys).not.toContain('/agent');
    expect(container.querySelector('[data-testid="sidebar-nav-settings"] .setting-desc')?.textContent).toBe('1 hidden');

    fireEvent.click(screen.getByRole('button', { name: 'Show all' }));
    await waitFor(() => expect(api.preferenceWrites()).toHaveLength(2));
    expect(api.preferenceWrites()[1]).toEqual({ key: 'omc_nav_hidden', value: [] });
  });

  it('honors legacy API Connections layout preferences without rewriting them', async () => {
    api.state.preferences.omc_nav_hidden = ['/ai-providers'];
    api.state.preferences.omc_nav_order = {
      gateway: ['/routing', '/oauth-management', '/ai-providers', '/api-keys'],
    };
    mount();
    const dialog = await openPanel();
    const connectionSwitch = await readySwitch('API Connections');
    expect(connectionSwitch.getAttribute('aria-checked')).toBe('false');
    expect(rowOrder(dialog).slice(4, 8)).toEqual(['Routing', 'OAuth Management', 'API Connections', 'Key Management']);
    expect(api.preferenceWrites()).toHaveLength(0);
  });

  it('reorders entries within their group and resets order without affecting visibility', async () => {
    api.state.preferences.omc_nav_hidden = ['/agent'];
    mount();
    const dialog = await openPanel();
    fireEvent.click(await readyButton('Move earlier: Playground'));
    await waitFor(() => expect(api.preferenceWrites()).toHaveLength(1));
    expect(api.preferenceWrites()[0]).toEqual({
      key: 'omc_nav_order',
      value: { operate: ['/dashboard', '/playground', '/agent', '/model-square'] },
    });
    expect(rowOrder(dialog).slice(0, 4)).toEqual(['Dashboard', 'Playground', 'Agent', 'Model Square']);

    const railKeys = applyNavOrder(buildNavGroups([]), { operate: ['/dashboard', '/playground', '/agent', '/model-square'] })
      .flatMap((group) => group.items.map((item) => item.key));
    expect(railKeys.slice(0, 4)).toEqual(['/dashboard', '/playground', '/agent', '/model-square']);

    fireEvent.click(await readyButton('Reset order'));
    await waitFor(() => expect(api.preferenceWrites()).toHaveLength(2));
    expect(api.preferenceWrites()[1]).toEqual({ key: 'omc_nav_order', value: {} });
    expect(rowOrder(dialog)).toEqual(MODEL_ORDER);
    expect(screen.getByRole('switch', { name: 'Agent' }).getAttribute('aria-checked')).toBe('false');
  });
});

describe('desktop sidebar preference', () => {
  it('widens the RTL leading rail when its physical left edge moves left', async () => {
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));
    api.state.preferences.omc_sidebar_width = 280;
    renderWithOmc(<DirectionProvider direction="rtl"><ThemeProvider><AppLayout /></ThemeProvider></DirectionProvider>, { route: '/dashboard' });
    const edge = await screen.findByRole('separator', { name: 'Resize sidebar' });
    fireEvent.keyDown(edge, { key: 'Home' });
    await waitFor(() => expect(api.preferenceWrites()).toContainEqual({ key: 'omc_sidebar_width', value: 320 }));
    fireEvent.keyDown(edge, { key: 'ArrowLeft' });
    await waitFor(() => expect(api.preferenceWrites().at(-1)).toEqual({ key: 'omc_sidebar_width', value: 320 }));
    fireEvent.keyDown(edge, { key: 'ArrowRight' });
    await waitFor(() => expect(api.preferenceWrites().at(-1)).toEqual({ key: 'omc_sidebar_width', value: 296 }));
  });

  it('waits for hydration before admitting a toggle and rolls back on write failure', async () => {
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));
    api.state.preferences.omc_sidebar_collapsed = true;
    const read = api.hold('GET', '/preferences');
    renderWithOmc(<ThemeProvider><AppLayout /></ThemeProvider>, { route: '/dashboard', isStrict: true });
    await read.arrived;
    const toggle = screen.getByRole('button', { name: 'Collapse sidebar' });
    expect((toggle as HTMLButtonElement).disabled).toBe(true);
    await act(async () => { read.release(); });
    await waitFor(() => expect((screen.getByRole('button', { name: 'Expand sidebar' }) as HTMLButtonElement).disabled).toBe(false));
  });

  it('draws the rail at its stored width, resizes it within its range, and forgets it on a click', async () => {
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));
    api.state.preferences.omc_sidebar_width = 280;
    const surface = renderWithOmc(<ThemeProvider><AppLayout /></ThemeProvider>, { route: '/dashboard', isStrict: true });
    const edge = await screen.findByRole('separator', { name: 'Resize sidebar' });
    const shell = surface.container.querySelector<HTMLElement>('.app-shell')!;
    expect(shell.style.getPropertyValue('--sider-width')).toBe('280px');
    expect(edge.getAttribute('aria-valuemin')).toBe('200');
    expect(edge.getAttribute('aria-valuemax')).toBe('320');

    fireEvent.keyDown(edge, { key: 'Home' });
    await waitFor(() => expect(api.preferenceWrites()).toContainEqual({ key: 'omc_sidebar_width', value: 320 }));
    await waitFor(() => expect(shell.style.getPropertyValue('--sider-width')).toBe('320px'));
    // Enter is the keyboard's click on the edge.
    fireEvent.keyDown(edge, { key: 'Enter' });
    await waitFor(() => expect(api.preferenceWrites().at(-1)).toEqual({ key: 'omc_sidebar_width', value: 236 }));

    fireEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }));
    await waitFor(() => expect(screen.queryByRole('separator', { name: 'Resize sidebar' })).toBeNull());
  });

  it.each([
    { outcomes: [503, 503], settled: 280 },
    { outcomes: [200, 503], settled: 320 },
    { outcomes: [503, 200], settled: 200 },
  ])('settles two queued width writes answered $outcomes on the last saved width $settled', async ({ outcomes, settled }) => {
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));
    api.state.preferences.omc_sidebar_width = 280;
    const widthWrites = [api.hold('PUT', '/preferences/omc_sidebar_width'), api.hold('PUT', '/preferences/omc_sidebar_width')];
    const collapseWrite = api.hold('PUT', '/preferences/omc_sidebar_collapsed');
    const surface = renderWithOmc(<ThemeProvider><AppLayout /></ThemeProvider>, { route: '/dashboard', isStrict: true });
    const edge = await screen.findByRole('separator', { name: 'Resize sidebar' });
    const shell = surface.container.querySelector<HTMLElement>('.app-shell')!;
    const cached = () => surface.client.getQueryData<Record<string, unknown>>(['preferences']);
    const answer = (status: number) => status === 200 ? undefined : json({ error: 'write_busy' }, status);

    fireEvent.keyDown(edge, { key: 'Home' });
    await widthWrites[0].arrived;
    await waitFor(() => expect(shell.style.getPropertyValue('--sider-width')).toBe('320px'));
    fireEvent.keyDown(edge, { key: 'End' });
    await waitFor(() => expect(shell.style.getPropertyValue('--sider-width')).toBe('200px'));
    // Another key's write in flight keeps its own optimistic value through this key's rollback.
    const collapse = screen.getByRole('button', { name: 'Collapse sidebar' });
    await waitFor(() => expect((collapse as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(collapse);
    await collapseWrite.arrived;

    await act(async () => { widthWrites[0].release(answer(outcomes[0])); });
    await widthWrites[1].arrived;
    await act(async () => { widthWrites[1].release(answer(outcomes[1])); });
    await waitFor(() => expect(cached()?.omc_sidebar_width).toBe(settled));
    expect(cached()?.omc_sidebar_collapsed).toBe(true);
    expect(api.state.preferences.omc_sidebar_width).toBe(settled);
    expect(api.preferenceWrites().filter(write => write.key === 'omc_sidebar_width').map(write => write.value)).toEqual([320, 200]);

    // The collapse was never saved either, so it returns to the absent key's default and the rail reappears.
    await act(async () => { collapseWrite.release(answer(503)); });
    await waitFor(() => expect(cached()).not.toHaveProperty('omc_sidebar_collapsed'));
    await screen.findByRole('separator', { name: 'Resize sidebar' });
    expect(shell.style.getPropertyValue('--sider-width')).toBe(`${settled}px`);
  });
});

it('keeps plugin and system update reminders independent as observations change', async () => {
  api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
  let hasPluginUpdate = true;
  api.on('GET', '/management/system/updates', () => ({
    omc_version: { product: 'omc', state: 'update_available', latest_version: 'v1.1.0' },
    cpa_version: { product: 'cpa', state: 'up_to_date' },
    plugin_update_available: hasPluginUpdate,
  }));
  api.state.preferences.omc_nav_folded = ['plugins'];
  const surface = renderWithOmc(<ThemeProvider><AppLayout /></ThemeProvider>, { route: '/dashboard', isStrict: true });
  const dot = (route: string) => surface.container.querySelector(`[data-route-path="${route}"] [data-testid="nav-update-dot"]`);
  const groupDot = () => surface.container.querySelector('[data-nav-group="plugins"] [data-testid="nav-update-dot"]');
  // Folded, the plugin pages' reminder rides the group's heading.
  await waitFor(() => {
    expect(dot('/system')).not.toBeNull();
    expect(groupDot()).not.toBeNull();
  });
  expect(surface.container.querySelector('[data-route-path="/plugins"]')).toBeNull();

  fireEvent.click(surface.container.querySelector<HTMLElement>('[data-nav-group="plugins"]')!);
  await waitFor(() => expect(api.preferenceWrites()).toContainEqual({ key: 'omc_nav_folded', value: [] }));
  await waitFor(() => expect(dot('/plugins')).not.toBeNull());
  expect(groupDot()).toBeNull();
  expect(dot('/plugins/store')).toBeNull();

  hasPluginUpdate = false;
  await act(async () => { await surface.client.invalidateQueries({ queryKey: UPDATE_STATUS_QUERY_KEY }); });
  await waitFor(() => expect(dot('/plugins')).toBeNull());
  expect(dot('/system')).not.toBeNull();

  fireEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }));
  await screen.findByRole('button', { name: 'Expand sidebar' });
  hasPluginUpdate = true;
  await act(async () => { await surface.client.invalidateQueries({ queryKey: UPDATE_STATUS_QUERY_KEY }); });
  await waitFor(() => expect(dot('/plugins')).not.toBeNull());
  expect(dot('/system')).not.toBeNull();
});

describe('sidebar folds', () => {
  const mountShell = (route: string) => {
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));
    return renderWithOmc(<ThemeProvider><AppLayout /></ThemeProvider>, { route, isStrict: true });
  };
  const heading = (container: HTMLElement, groupKey: string) =>
    container.querySelector<HTMLElement>(`.app-menu-group-title[data-nav-group="${groupKey}"]`)!;

  it('opens every group by default with its caption and mounts DataProgress at the shell top edge', async () => {
    const surface = mountShell('/dashboard');
    await waitFor(() => expect(surface.container.querySelector('.app-menu [data-route-path="/plugins/store"]')).not.toBeNull());
    expect([...surface.container.querySelectorAll('.app-menu-group-title[data-nav-group]')].map((node) => node.getAttribute('data-nav-group')))
      .toEqual(['operate', 'gateway', 'records', 'observe', 'plugins', 'control']);
    expect(within(screen.getByRole('group', { name: 'Operate' })).getAllByRole('button').map((node) => node.textContent))
      .toEqual(['Dashboard', 'Agent', 'Playground', 'Model Square']);
    const progress = surface.container.querySelector('.app-shell > .data-progress');
    expect(progress).not.toBeNull();
    expect(surface.container.querySelector('main .data-progress')).toBeNull();
    // NavSelectionHighlight reads its immediate parent as the scrolling viewport.
    expect(surface.container.querySelector('.app-sider-viewport > .app-menu-frame')).not.toBeNull();
  });

  it('opens a folded group on arrival once, keeps a fold made afterwards, and marks the current section', async () => {
    api.state.preferences.omc_nav_folded = ['plugins', 'records'];
    const surface = mountShell('/logs');
    await waitFor(() => expect(api.preferenceWrites()).toContainEqual({ key: 'omc_nav_folded', value: ['plugins'] }));
    await waitFor(() => expect(heading(surface.container, 'records').getAttribute('aria-expanded')).toBe('true'));
    expect(surface.container.querySelector('[data-route-path="/logs"]')).not.toBeNull();

    fireEvent.click(heading(surface.container, 'records'));
    await waitFor(() => expect(api.preferenceWrites().at(-1)).toEqual({ key: 'omc_nav_folded', value: ['plugins', 'records'] }));
    await waitFor(() => expect(surface.container.querySelector('[data-route-path="/logs"]')).toBeNull());
    expect(heading(surface.container, 'records').hasAttribute('data-has-current')).toBe(true);
    expect(heading(surface.container, 'observe').hasAttribute('data-has-current')).toBe(false);
  });

  it.each([
    ['/dashboard', null],
    ['/agent', 'Agent'],
  ])('names a page in the top bar only where it has no heading of its own (%s)', async (route, title) => {
    const surface = mountShell(route);
    await waitFor(() => expect(surface.container.querySelector(`[data-route-path="${route}"]`)?.getAttribute('aria-current')).toBe('page'));
    expect(surface.container.querySelector('.app-header-title')?.textContent ?? null).toBe(title);
  });

  it('searches pages, settings and actions inside the sidebar and preserves the centred Ctrl+K palette', async () => {
    api.state.preferences.omc_nav_folded = ['records'];
    const surface = mountShell('/dashboard');
    const sider = () => surface.container.querySelector<HTMLElement>('.app-sider')!;
    const searchInput = within(sider()).getByTestId<HTMLInputElement>('sidebar-search');
    expect(searchInput.placeholder).toBe('Search');
    expect(screen.getAllByTestId('command-open')).toHaveLength(1);
    expect(screen.getByTestId('command-open').closest('.app-sider')).toBeTruthy();

    // Typing a CPA setting searches the unified command index right inside the sidebar with zero modal.
    fireEvent.focus(searchInput);
    fireEvent.change(searchInput, { target: { value: 'request-retry' } });
    const railResults = await within(sider()).findByTestId('sidebar-search-results');
    expect(screen.queryByTestId('command-palette')).toBeNull();
    expect(within(railResults).getAllByRole('option')[0].textContent).toContain('request-retry');

    // Pressing Ctrl+K carries the active sidebar query seamlessly into the centred 640px palette.
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const palette = await screen.findByTestId('command-palette');
    expect(palette.getAttribute('data-slot')).toBe('dialog-content');
    const paletteInput = within(palette).getByRole<HTMLInputElement>('combobox', { name: 'Search and commands' });
    expect(paletteInput.value).toBe('request-retry');
    expect(searchInput.value).toBe('');
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    await waitFor(() => expect(screen.queryByTestId('command-palette')).toBeNull());

    // Activating the results footer button carries the query and preserves focus return on Escape.
    fireEvent.change(searchInput, { target: { value: 'proxy' } });
    const footerButton = await within(sider()).findByTestId('sidebar-open-palette');
    footerButton.focus();
    expect(document.activeElement).toBe(footerButton);
    fireEvent.click(footerButton);
    const paletteFromFooter = await screen.findByTestId('command-palette');
    expect(within(paletteFromFooter).getByRole<HTMLInputElement>('combobox', { name: 'Search and commands' }).value).toBe('proxy');
    fireEvent.keyDown(document.activeElement ?? paletteFromFooter, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByTestId('command-palette')).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(searchInput));

    // Typing a page name and pressing Enter navigates directly in place without touching saved folds.
    fireEvent.change(searchInput, { target: { value: 'logs' } });
    await within(sider()).findByTestId('sidebar-search-results');
    await waitFor(() => expect(within(sider()).getAllByRole('option')[0].textContent).toContain('Logs'));
    fireEvent.keyDown(searchInput, { key: 'Enter' });
    await waitFor(() => expect(searchInput.value).toBe(''));
    await waitFor(() => expect(
      sider().querySelector('[data-route-path="/logs"]')?.getAttribute('aria-current'),
    ).toBe('page'));

    // Collapsing folds the rail search down to an icon button that still opens the centred palette.
    await waitFor(() => expect((screen.getByRole('button', { name: 'Collapse sidebar' }) as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }));
    await screen.findByRole('button', { name: 'Expand sidebar' });
    const collapsedTrigger = within(sider()).getByRole('button', { name: 'Search and commands' });
    expect(collapsedTrigger.textContent).toBe('');
    fireEvent.click(collapsedTrigger);
    expect((await screen.findByTestId('command-palette')).getAttribute('data-slot')).toBe('dialog-content');
  });

  it('shows a folded group as one mark on the collapsed rail whose flyout reaches its pages', async () => {
    api.state.preferences.omc_nav_folded = ['plugins'];
    const surface = mountShell('/dashboard');
    await waitFor(() => expect((screen.getByRole('button', { name: 'Collapse sidebar' }) as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }));
    await screen.findByRole('button', { name: 'Expand sidebar' });

    expect(surface.container.querySelector('.app-menu [data-route-path="/plugins"]')).toBeNull();
    expect(surface.container.querySelector('[data-route-path="/logs"]')).not.toBeNull();
    const mark = surface.container.querySelector<HTMLElement>('button[data-nav-group="plugins"]')!;
    expect(mark.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(mark);
    const flyout = await waitFor(() => {
      const node = document.querySelector<HTMLElement>('.app-menu-flyout');
      expect(node).not.toBeNull();
      return node!;
    });
    fireEvent.click(within(flyout).getByRole('button', { name: 'Plugin Store' }));
    await waitFor(() => expect(document.querySelector('.app-menu-flyout')).toBeNull());
    // Arriving opens the group, so the page gets its own icon on the rail.
    await waitFor(() => expect(api.preferenceWrites()).toContainEqual({ key: 'omc_nav_folded', value: [] }));
    await waitFor(() => expect(
      surface.container.querySelector('.app-menu [data-route-path="/plugins/store"]')?.classList.contains('app-menu-item-selected'),
    ).toBe(true));
    expect(surface.container.querySelector('button[data-nav-group="plugins"]')).toBeNull();
  });

  it('enters an RTL collapsed flyout with ArrowLeft and returns focus with ArrowRight', async () => {
    api.state.preferences.omc_nav_folded = ['plugins'];
    api.state.preferences.omc_sidebar_collapsed = true;
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));
    const surface = renderWithOmc(<DirectionProvider direction="rtl"><ThemeProvider><AppLayout /></ThemeProvider></DirectionProvider>, { route: '/dashboard' });
    const mark = await waitFor(() => {
      const node = surface.container.querySelector<HTMLElement>('button.app-menu-group-icon[data-nav-group="plugins"]');
      expect(node).not.toBeNull();
      return node!;
    });
    fireEvent.click(mark);
    const flyout = await screen.findByRole('dialog', { name: mark.getAttribute('aria-label')! });
    fireEvent.keyDown(mark, { key: 'ArrowLeft' });
    await waitFor(() => expect(flyout.contains(document.activeElement)).toBe(true));
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowRight' });
    await waitFor(() => expect(document.activeElement).toBe(mark));
    expect(screen.queryByRole('dialog', { name: mark.getAttribute('aria-label')! })).toBeNull();
  });
});

describe('sidebar selection highlight', () => {
  const mockBox = (top: number, height = 32): DOMRect =>
    ({ top, bottom: top + height, left: 0, right: 200, width: 200, height, x: 0, y: top, toJSON: () => ({}) }) as DOMRect;

  it('answers brand logo clicks and glides one highlight within and between groups', async () => {
    vi.spyOn(consoleRouteRegistry, 'scheduleIdlePrewarm').mockReturnValue(() => undefined);
    vi.spyOn(consoleRouteRegistry, 'preloadChunk').mockResolvedValue(undefined);
    vi.spyOn(consoleRouteRegistry, 'warmIntent').mockImplementation(() => undefined);
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));
    const surface = renderWithOmc(<ThemeProvider><AppLayout /></ThemeProvider>, { route: '/logs', isStrict: true });
    await waitFor(() => expect((screen.getByRole('button', { name: 'Collapse sidebar' }) as HTMLButtonElement).disabled).toBe(false));

    // Clicking the expanded brand logo navigates to /dashboard and updates rail selection.
    const brand = surface.container.querySelector<HTMLElement>('.app-brand')!;
    fireEvent.click(brand);
    await waitFor(() => {
      expect(surface.container.querySelector('[data-route-path="/dashboard"]')?.classList.contains('app-menu-item-selected')).toBe(true);
    });

    // Collapse the rail: group headings disappear, and the highlight still travels the whole rail.
    fireEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }));
    await screen.findByRole('button', { name: 'Expand sidebar' });
    expect(surface.container.querySelector('.app-menu-group-title')).toBeNull();

    const frame = surface.container.querySelector<HTMLElement>('.app-menu-frame')!;
    const agent = surface.container.querySelector<HTMLElement>('[data-route-path="/agent"]')!;
    const modelSquare = surface.container.querySelector<HTMLElement>('[data-route-path="/model-square"]')!;
    const apiConnections = surface.container.querySelector<HTMLElement>('[data-route-path="/api-connections"]')!;
    frame.getBoundingClientRect = () => mockBox(0, 600);
    surface.container.querySelector<HTMLElement>('[data-route-path="/dashboard"]')!.getBoundingClientRect = () => mockBox(0);
    agent.getBoundingClientRect = () => mockBox(34);
    modelSquare.getBoundingClientRect = () => mockBox(102);
    apiConnections.getBoundingClientRect = () => mockBox(136);

    // Same-group move (/dashboard -> /model-square in Operate) slides the layer.
    fireEvent.click(modelSquare);
    await waitFor(() => expect(modelSquare.classList.contains('app-menu-item-selected')).toBe(true));
    const layers = surface.container.querySelectorAll<HTMLElement>('.app-menu-highlight');
    expect(layers).toHaveLength(1);
    const layer = layers[0]!;
    expect(layer.style.opacity).toBe('1');
    expect(layer.style.transform).toBe('translate3d(0, 102px, 0)');

    // Cross-group move (/model-square in Operate -> /api-connections in Gateway) carries the same layer on.
    fireEvent.click(apiConnections);
    await waitFor(() => expect(apiConnections.classList.contains('app-menu-item-selected')).toBe(true));
    expect(layer.style.opacity).toBe('1');
    expect(layer.style.transform).toBe('translate3d(0, 136px, 0)');
  });
});

describe('hot route slot caching and security boundary', () => {
  it('preserves Dashboard DOM across intra-session navigations while unmounting non-hot views immediately', async () => {
    vi.spyOn(consoleRouteRegistry, 'scheduleIdlePrewarm').mockReturnValue(() => undefined);
    vi.spyOn(consoleRouteRegistry, 'preloadChunk').mockResolvedValue(undefined);
    vi.spyOn(consoleRouteRegistry, 'warmIntent').mockImplementation(() => undefined);
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));

    let dashboardMounts = 0;
    let apiKeysMounts = 0;
    let apiKeysUnmounts = 0;

    function FakeDashboard() {
      const isRouteActive = useIsRouteActive();
      const navigate = useNavigate();
      const [searchParams, setSearchParams] = useSearchParams();
      React.useEffect(() => {
        dashboardMounts += 1;
      }, []);
      return (
        <div
          data-testid="fake-dashboard"
          data-route-active={String(isRouteActive)}
          data-filter={searchParams.get('filter') ?? ''}
        >
          <button type="button" onClick={() => setSearchParams({ filter: 'gpt-5' })}>Filter gpt-5</button>
          <button type="button" onClick={() => navigate(-1)}>Go back</button>
          <button type="button" onClick={() => navigate('/usage/events')}>Drill down</button>
        </div>
      );
    }

    function FakeApiKeys() {
      React.useEffect(() => {
        apiKeysMounts += 1;
        return () => {
          apiKeysUnmounts += 1;
        };
      }, []);
      return <div data-testid="fake-api-keys">Keys</div>;
    }

    const surface = renderWithOmc(
      <ThemeProvider>
        <MemoryRouter initialEntries={['/dashboard']}>
          <Routes>
            <Route element={<AppLayout />}>
              <Route path="/dashboard" element={<FakeDashboard />} />
              <Route path="/api-keys" element={<FakeApiKeys />} />
              <Route path="/usage/events" element={<div data-testid="fake-events">Events</div>} />
            </Route>
          </Routes>
        </MemoryRouter>
      </ThemeProvider>,
    );

    const dashNode = await screen.findByTestId('fake-dashboard');
    await waitFor(() => expect(dashboardMounts).toBe(1));
    expect(dashNode.getAttribute('data-route-active')).toBe('true');

    // Navigate to secret-bearing /api-keys: Dashboard stays cached and inactive; /api-keys mounts fresh.
    // `navigateToKey` defers navigation via rAF + setTimeout + startTransition outside `act()`, so
    // `findByTestId` can resolve on the commit's MutationObserver before passive `useEffect` flushes.
    fireEvent.click(surface.container.querySelector<HTMLElement>('[data-route-path="/api-keys"]')!);
    await screen.findByTestId('fake-api-keys');
    await waitFor(() => expect(apiKeysMounts).toBe(1));
    const dashSlot = surface.container.querySelector<HTMLElement>('[data-hot-route="/dashboard"]')!;
    expect(dashSlot.classList.contains('is-inactive')).toBe(true);
    expect(dashSlot.getAttribute('aria-hidden')).toBe('true');
    await waitFor(() => expect(dashNode.getAttribute('data-route-active')).toBe('false'));

    // Return to /dashboard: exact same DOM node & mount count preserved, while /api-keys unmounts immediately!
    fireEvent.click(surface.container.querySelector<HTMLElement>('[data-route-path="/dashboard"]')!);
    await waitFor(() => {
      expect(dashSlot.classList.contains('is-inactive')).toBe(false);
      expect(apiKeysUnmounts).toBe(1);
    });
    expect(screen.queryByTestId('fake-api-keys')).toBeNull();
    expect(screen.getByTestId('fake-dashboard')).toBe(dashNode);
    await waitFor(() => expect(dashNode.getAttribute('data-route-active')).toBe('true'));
    expect(dashboardMounts).toBe(1);

    // Verify search parameter updates and history Back inside the cached slot stay synchronized without remounting.
    fireEvent.click(screen.getByRole('button', { name: 'Filter gpt-5' }));
    await waitFor(() => expect(dashNode.getAttribute('data-filter')).toBe('gpt-5'));
    expect(dashboardMounts).toBe(1);
    fireEvent.click(screen.getByRole('button', { name: 'Go back' }));
    await waitFor(() => expect(dashNode.getAttribute('data-filter')).toBe(''));
    expect(dashboardMounts).toBe(1);

    // Verify frozen router context inside cached slot still navigates cleanly.
    fireEvent.click(screen.getByRole('button', { name: 'Drill down' }));
    await screen.findByTestId('fake-events');
  });

  it('clears sidebar intended selection when cancelling a blocked departure to a hot-mounted route', async () => {
    vi.spyOn(consoleRouteRegistry, 'scheduleIdlePrewarm').mockReturnValue(() => undefined);
    vi.spyOn(consoleRouteRegistry, 'preloadChunk').mockResolvedValue(undefined);
    vi.spyOn(consoleRouteRegistry, 'warmIntent').mockImplementation(() => undefined);
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));

    let blockerReady = false;
    function FakeRoutingBlocker() {
      const blocker = useBlocker(({ currentLocation, nextLocation }) => (
        currentLocation.pathname !== nextLocation.pathname
      ));
      React.useEffect(() => {
        blockerReady = true;
      }, [blocker]);
      return (
        <div data-testid="fake-routing">
          {blocker.state === 'blocked' && (
            <button type="button" onClick={() => blocker.reset()}>Cancel Leave</button>
          )}
        </div>
      );
    }

    const router = createMemoryRouter(
      [
        {
          element: <AppLayout />,
          children: [
            { path: '/dashboard', element: <div data-testid="fake-dashboard-hot">Dashboard</div> },
            { path: '/routing', element: <FakeRoutingBlocker /> },
          ],
        },
      ],
      { initialEntries: ['/dashboard'] },
    );

    const surface = renderWithOmc(
      <ThemeProvider>
        <RouterProvider router={router} />
      </ThemeProvider>,
    );

    await screen.findByTestId('fake-dashboard-hot');
    fireEvent.click(surface.container.querySelector<HTMLElement>('[data-route-path="/routing"]')!);
    await screen.findByTestId('fake-routing');

    const routingItem = surface.container.querySelector<HTMLElement>('[data-route-path="/routing"]')!;
    const dashboardItem = surface.container.querySelector<HTMLElement>('[data-route-path="/dashboard"]')!;
    await waitFor(() => {
      expect(router.state.location.pathname).toBe('/routing');
      expect(routingItem.getAttribute('aria-current')).toBe('page');
      expect(blockerReady).toBe(true);
    });
    // Allow useBlocker's second effect (setBlockerKey -> router.getBlocker) to commit.
    await act(async () => {
      await new Promise((resolve) => window.setTimeout(resolve, 0));
    });

    // Click hot-mounted /dashboard: useBlocker intercepts departure and keeps intended selection
    // while confirmation is pending; cancelling resets the blocker and restores /routing selection.
    fireEvent.click(dashboardItem);
    const cancelBtn = await screen.findByRole('button', { name: 'Cancel Leave' });
    expect(dashboardItem.getAttribute('aria-current')).toBe('page');
    fireEvent.click(cancelBtn);

    await waitFor(() => {
      expect(routingItem.getAttribute('aria-current')).toBe('page');
      expect(dashboardItem.getAttribute('aria-current')).toBeNull();
    });
  });

  it('disposes credential-dialog state synchronously on committed departure even across a rapid round trip before rAF', async () => {
    vi.spyOn(consoleRouteRegistry, 'scheduleIdlePrewarm').mockReturnValue(() => undefined);
    vi.spyOn(consoleRouteRegistry, 'preloadChunk').mockResolvedValue(undefined);
    vi.spyOn(consoleRouteRegistry, 'warmIntent').mockImplementation(() => undefined);
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));

    function FakeOAuthDialogs() {
      const isCommittedActive = useIsRouteCommittedActive();
      const [isUploadOpen, setIsUploadOpen] = React.useState(false);
      React.useLayoutEffect(() => {
        if (!isCommittedActive) setIsUploadOpen(false);
      }, [isCommittedActive]);
      return (
        <div data-testid="fake-oauth" data-upload-open={String(isUploadOpen)}>
          <button type="button" onClick={() => setIsUploadOpen(true)}>Open Upload</button>
          {isCommittedActive && isUploadOpen && <div data-testid="oauth-upload-dialog">Upload Draft</div>}
        </div>
      );
    }

    const router = createMemoryRouter(
      [
        {
          element: <AppLayout />,
          children: [
            { path: '/oauth-management', element: <FakeOAuthDialogs /> },
            { path: '/dashboard', element: <div data-testid="fake-dash">Dash</div> },
          ],
        },
      ],
      { initialEntries: ['/oauth-management'] },
    );

    renderWithOmc(
      <ThemeProvider>
        <RouterProvider router={router} />
      </ThemeProvider>,
    );

    await screen.findByTestId('fake-oauth');
    fireEvent.click(screen.getByRole('button', { name: 'Open Upload' }));
    expect(screen.getByTestId('oauth-upload-dialog')).toBeTruthy();

    // Freeze requestAnimationFrame so deferred RouteActivityContext transitions cannot fire,
    // then leave /oauth-management and immediately return in the same tick.
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 1);
    try {
      await act(async () => {
        await router.navigate('/dashboard');
      });
      expect(screen.queryByTestId('oauth-upload-dialog')).toBeNull();
      await act(async () => {
        await router.navigate('/oauth-management');
      });
      expect(screen.queryByTestId('oauth-upload-dialog')).toBeNull();
      expect(screen.getByTestId('fake-oauth').getAttribute('data-upload-open')).toBe('false');
    } finally {
      rafSpy.mockRestore();
    }
  });

  it('requires hover dwell before speculative sidebar prefetch while pointerdown warms immediately', async () => {
    vi.spyOn(consoleRouteRegistry, 'scheduleIdlePrewarm').mockReturnValue(() => undefined);
    vi.spyOn(consoleRouteRegistry, 'preloadChunk').mockResolvedValue(undefined);
    const warmSpy = vi.spyOn(consoleRouteRegistry, 'warmIntent').mockImplementation(() => undefined);
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));

    const surface = renderWithOmc(<ThemeProvider><AppLayout /></ThemeProvider>, { route: '/dashboard', isStrict: true });
    await waitFor(() => expect(surface.container.querySelector('[data-route-path="/usage/events"]')).not.toBeNull());

    const nav = surface.container.querySelector<HTMLElement>('.app-menu-nav')!;
    const eventsItem = surface.container.querySelector<HTMLElement>('[data-route-path="/usage/events"]')!;
    const insightsItem = surface.container.querySelector<HTMLElement>('[data-route-path="/insights"]')!;
    const trendsItem = surface.container.querySelector<HTMLElement>('[data-route-path="/trends"]')!;

    // Sweeping the pointer rapidly across menu rows must not flood warmIntent.
    fireEvent.mouseOver(eventsItem);
    fireEvent.mouseOver(insightsItem);
    fireEvent.mouseOver(trendsItem);
    fireEvent.mouseLeave(nav);
    await new Promise((resolve) => window.setTimeout(resolve, 140));
    expect(warmSpy).not.toHaveBeenCalled();

    // Dwelling on a single item warms it after the hover-intent threshold.
    fireEvent.mouseOver(insightsItem);
    expect(warmSpy).not.toHaveBeenCalled();
    await waitFor(() => expect(warmSpy).toHaveBeenCalledWith('/insights', expect.objectContaining({ pathname: '/insights' })));

    // PointerDown warms immediately with zero delay.
    warmSpy.mockClear();
    fireEvent.pointerDown(eventsItem);
    expect(warmSpy).toHaveBeenCalledWith('/usage/events', expect.objectContaining({ pathname: '/usage/events' }));
  });
});

describe('HeaderNav demo sandbox lazy loading', () => {
  it('subscribes dynamically in demo mode, tracks dirty changes, and resets sandbox state cleanly', async () => {
    window.__OMCPA_CONFIG__ = { demo: true };
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    const sandbox = await import('../src/features/demo/sandbox');
    sandbox.resetDemoSandbox();
    try {
      const onLogout = vi.fn();
      const surface = renderWithOmc(
        <ThemeProvider>
          <HeaderNav onLogout={onLogout} />
        </ThemeProvider>,
        { isStrict: true },
      );
      const resetQueriesSpy = vi.spyOn(surface.client, 'resetQueries');

      fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));
      expect(onLogout).toHaveBeenCalledOnce();
      expect(screen.getByTestId('demo-sandbox-badge').textContent).toBe('SANDBOX');
      expect(screen.queryByTestId('demo-sandbox-reset')).toBeNull();

      await act(async () => {
        await sandbox.interceptDemoRequest(
          '/preferences/omc_theme',
          { method: 'PUT', body: JSON.stringify('dark') },
          async () => new Response('{}', { status: 200 }),
        );
      });

      await waitFor(() => {
        expect(screen.getByTestId('demo-sandbox-badge').textContent).toBe('SANDBOX (1)');
      });
      const resetButton = await screen.findByTestId('demo-sandbox-reset');
      fireEvent.click(resetButton);
      const confirmDialog = await screen.findByRole('dialog');
      fireEvent.click(within(confirmDialog).getByRole('button', { name: 'Reset sandbox' }));

      await waitFor(() => {
        expect(screen.getByTestId('demo-sandbox-badge').textContent).toBe('SANDBOX');
      });
      expect(screen.queryByTestId('demo-sandbox-reset')).toBeNull();
      expect(resetQueriesSpy).toHaveBeenCalledTimes(1);
      expect(sandbox.getDemoSandboxSnapshot().changeCount).toBe(0);
      await screen.findByText('Demo sandbox restored to baseline');
    } finally {
      sandbox.resetDemoSandbox();
    }
  });

  it('cleans up demo sandbox subscription without leaking when unmounted before resolution', async () => {
    window.__OMCPA_CONFIG__ = { demo: true };
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    const sandbox = await import('../src/features/demo/sandbox');
    sandbox.resetDemoSandbox();
    const subscribeSpy = vi.spyOn(sandbox, 'subscribeDemoSandbox');
    const errorSpy = vi.spyOn(console, 'error');
    try {
      const surface = renderWithOmc(
        <ThemeProvider>
          <HeaderNav />
        </ThemeProvider>,
      );
      surface.unmount();
      // Flush microtasks for the in-flight dynamic import to settle after unmount.
      await act(async () => {
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(subscribeSpy).not.toHaveBeenCalled();
      expect(errorSpy).not.toHaveBeenCalled();
    } finally {
      sandbox.resetDemoSandbox();
    }
  });

  it('never subscribes to the demo sandbox in normal mode', async () => {
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    const sandbox = await import('../src/features/demo/sandbox');
    const subscribeSpy = vi.spyOn(sandbox, 'subscribeDemoSandbox');
    renderWithOmc(
      <ThemeProvider>
        <HeaderNav />
      </ThemeProvider>,
      { isStrict: true },
    );
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(screen.queryByTestId('demo-sandbox-badge')).toBeNull();
    expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy();
    expect(subscribeSpy).not.toHaveBeenCalled();
  });
});

/** Answers the shell's width queries for a width the test moves; returns the way back to the real ones. */
function mockViewportWidth(width: () => number) {
  const originalMatchMedia = window.matchMedia;
  vi.spyOn(window, 'matchMedia').mockImplementation((query: string) => ({
    get matches() { return width() <= Number(/max-width: (\d+)px/.exec(query)?.[1] ?? -1); },
    media: query,
    onchange: null,
    addEventListener: (_type: string, listener: EventListenerOrEventListenerObject) => window.addEventListener('resize', listener),
    removeEventListener: (_type: string, listener: EventListenerOrEventListenerObject) => window.removeEventListener('resize', listener),
    addListener: () => undefined,
    removeListener: () => undefined,
    dispatchEvent: () => false,
  } as MediaQueryList));
  return () => { window.matchMedia = originalMatchMedia; };
}

describe('mobile navigation sheet accessibility', () => {
  it('names the mobile navigation sheet via sr-only SheetTitle without redundant aria-label', async () => {
    vi.spyOn(consoleRouteRegistry, 'scheduleIdlePrewarm').mockReturnValue(() => undefined);
    vi.spyOn(consoleRouteRegistry, 'preloadChunk').mockResolvedValue(undefined);
    vi.spyOn(consoleRouteRegistry, 'warmIntent').mockImplementation(() => undefined);
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));

    const restoreViewport = mockViewportWidth(() => 800);

    try {
      renderWithOmc(<ThemeProvider><AppLayout /></ThemeProvider>, { route: '/dashboard', isStrict: true });
      fireEvent.click(screen.getByRole('button', { name: 'Open navigation' }));

      const sheet = await screen.findByRole('dialog', { name: 'Navigation' });
      expect(sheet.getAttribute('aria-label')).toBeNull();
      const titleId = sheet.getAttribute('aria-labelledby');
      expect(titleId).toBeTruthy();
      const titleEl = document.getElementById(titleId!);
      expect(titleEl?.classList.contains('sr-only')).toBe(true);
      expect(titleEl?.textContent).toBe('Navigation');
    } finally {
      restoreViewport();
    }
  });
});

describe('search across the shell breakpoints', () => {
  it.each([800, 390])('keeps an open palette while its field gives way to the top bar icon at %ipx', async (narrowWidth) => {
    vi.spyOn(consoleRouteRegistry, 'scheduleIdlePrewarm').mockReturnValue(() => undefined);
    vi.spyOn(consoleRouteRegistry, 'preloadChunk').mockResolvedValue(undefined);
    vi.spyOn(consoleRouteRegistry, 'warmIntent').mockImplementation(() => undefined);
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));
    let width = 1440;
    const restoreViewport = mockViewportWidth(() => width);

    try {
      renderWithOmc(<ThemeProvider><AppLayout /></ThemeProvider>, { route: '/dashboard', isStrict: true });
      expect(screen.getByTestId('command-open').closest('.app-sider')).toBeTruthy();
      fireEvent.click(screen.getByTestId('command-open'));
      await screen.findByTestId('command-palette');
      const field = screen.getByRole<HTMLInputElement>('combobox', { name: 'Search and commands' });
      fireEvent.change(field, { target: { value: 'quota' } });

      width = narrowWidth;
      act(() => { window.dispatchEvent(new Event('resize')); });

      expect(screen.getByTestId('command-open').closest('.app-header')).toBeTruthy();
      expect(screen.getByTestId('command-palette').getAttribute('data-slot')).toBe('dialog-content');
      const kept = screen.getByRole<HTMLInputElement>('combobox', { name: 'Search and commands' });
      expect(kept.value).toBe('quota');
      expect(document.activeElement).toBe(kept);
    } finally {
      restoreViewport();
    }
  });
});
