import React from 'react';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes, useNavigate, useSearchParams } from 'react-router-dom';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { installOmcApi, json, type OmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';
import { AppLayout } from '../src/shared/components/common/AppLayout';
import { HeaderNav } from '../src/shared/components/common/HeaderNav';
import { NavSelectionHighlight } from '../src/shared/components/common/NavSelectionHighlight';
import { useIsRouteActive } from '../src/shared/performance/routeContract';
import { consoleRouteRegistry } from '../src/routePreload';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import { SidebarNavSettings } from '../src/features/settings/components/SidebarNavSettings';
import { buildNavGroups } from '../src/shared/components/common/navigation';
import { UPDATE_STATUS_QUERY_KEY } from '../src/shared/hooks/useUpdateNotice';
import { LOCKED_NAV_KEYS, applyNavOrder, retainVisibleGroups } from '../src/shared/types/sidebarNav';

let api: OmcApi;

const MODEL_ORDER = [
  'Dashboard', 'Agent', 'Playground', 'Model Square',
  'API Connections', 'OAuth management', 'Key management', 'Routing',
  'Request Events', 'Logs', 'Audit trail',
  'Insights', 'Trends', 'Ranking', 'Model Pricing',
  'Plugin management', 'Plugin store',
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
  [...dialog.querySelectorAll('.settings-toggle-title')].map((node) => node.textContent);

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
    expect(container.querySelector('[data-testid="sidebar-nav-settings"] .settings-toggle-desc')?.textContent).toBe('1 hidden');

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
    expect(rowOrder(dialog).slice(4, 8)).toEqual(['Routing', 'OAuth management', 'API Connections', 'Key management']);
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

  it('opens every group by default', async () => {
    const surface = mountShell('/dashboard');
    await waitFor(() => expect(surface.container.querySelector('.app-menu [data-route-path="/plugins/store"]')).not.toBeNull());
    expect([...surface.container.querySelectorAll('.app-menu-group-title[data-nav-group]')].map((node) => node.getAttribute('data-nav-group')))
      .toEqual(['operate', 'gateway', 'records', 'observe', 'plugins', 'control']);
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
    fireEvent.click(within(flyout).getByRole('button', { name: 'Plugin store' }));
    await waitFor(() => expect(document.querySelector('.app-menu-flyout')).toBeNull());
    // Arriving opens the group, so the page gets its own icon on the rail.
    await waitFor(() => expect(api.preferenceWrites()).toContainEqual({ key: 'omc_nav_folded', value: [] }));
    await waitFor(() => expect(
      surface.container.querySelector('.app-menu [data-route-path="/plugins/store"]')?.classList.contains('app-menu-item-selected'),
    ).toBe(true));
    expect(surface.container.querySelector('button[data-nav-group="plugins"]')).toBeNull();
  });
});

describe('sidebar selection highlight', () => {
  const mockBox = (top: number, height = 32): DOMRect =>
    ({ top, bottom: top + height, left: 0, right: 200, width: 200, height, x: 0, y: top, toJSON: () => ({}) }) as DOMRect;

  function mountHighlight(selectedKey: string, groupKey: string | null, layoutKey = 'expanded|init') {
    const tree = (key: string, group: string | null, layout: string) => (
      <NavSelectionHighlight selectedKey={key} groupKey={group} layoutKey={layout}>
        <div>
          <div data-route-path="/dashboard">Dashboard</div>
          <div data-route-path="/agent">Agent</div>
          <div data-route-path="/logs">Logs</div>
        </div>
      </NavSelectionHighlight>
    );
    const view = render(tree(selectedKey, groupKey, layoutKey));
    const frame = view.container.querySelector<HTMLElement>('.app-menu-frame')!;
    frame.getBoundingClientRect = () => mockBox(0, 140);
    view.container.querySelector<HTMLElement>('[data-route-path="/dashboard"]')!.getBoundingClientRect = () => mockBox(24);
    view.container.querySelector<HTMLElement>('[data-route-path="/agent"]')!.getBoundingClientRect = () => mockBox(58);
    view.container.querySelector<HTMLElement>('[data-route-path="/logs"]')!.getBoundingClientRect = () => mockBox(108);
    return {
      ...view,
      layers: () => [...view.container.querySelectorAll<HTMLElement>('.app-menu-highlight')],
      rerenderState: (nextKey: string, nextGroup: string | null, nextLayout = layoutKey) =>
        view.rerender(tree(nextKey, nextGroup, nextLayout)),
    };
  }

  it('slides within a group, cross-fades across groups without blinking on rapid bounce, and clears ghost layers on layout shift', () => {
    const { layers, rerenderState } = mountHighlight('/dashboard', 'operate');
    // Re-apply initial layout after attaching geometry mocks to the mounted nodes.
    rerenderState('/dashboard', 'operate', 'expanded|ready');
    const [layer0, layer1] = layers();
    expect(layer0?.style.opacity).toBe('1');
    expect(layer0?.style.transform).toBe('translate3d(0, 24px, 0)');
    expect(layer1?.style.opacity).toBe('0');

    // Same-group navigation slides the active layer in place.
    rerenderState('/agent', 'operate', 'expanded|ready');
    expect(layer0?.style.opacity).toBe('1');
    expect(layer0?.style.transform).toBe('translate3d(0, 58px, 0)');
    expect(layer1?.style.opacity).toBe('0');

    // Cross-group navigation cross-fades onto the second layer.
    rerenderState('/logs', 'observe', 'expanded|ready');
    expect(layer0?.style.opacity).toBe('0');
    expect(layer1?.style.opacity).toBe('1');
    expect(layer1?.style.transform).toBe('translate3d(0, 108px, 0)');

    // Clicking back to the row whose layer is still fading out reverses opacity directly instead of snapping to 0.
    let snappedToZero = false;
    const descriptor = Object.getOwnPropertyDescriptor(CSSStyleDeclaration.prototype, 'opacity');
    const origSet = descriptor?.set;
    if (layer0 && origSet) {
      Object.defineProperty(layer0.style, 'opacity', {
        configurable: true,
        get: () => descriptor.get?.call(layer0.style),
        set: (value: string) => {
          if (value === '0') snappedToZero = true;
          origSet.call(layer0.style, value);
        },
      });
    }
    rerenderState('/agent', 'operate', 'expanded|ready');
    expect(snappedToZero).toBe(false);
    expect(layer0?.style.opacity).toBe('1');
    expect(layer1?.style.opacity).toBe('0');

    // A layout change (collapse/reorder) snaps cleanly and hides the inactive layer.
    rerenderState('/agent', 'operate', 'collapsed|ready');
    expect(layer0?.style.opacity).toBe('1');
    expect(layer1?.style.opacity).toBe('0');
  });

  it('brings a new selection into view but leaves the scroll alone when another group folds', () => {
    const { container, rerenderState } = mountHighlight('/dashboard', 'operate');
    // Draw the selection once with geometry attached, as the live rail has on its first frame.
    rerenderState('/dashboard', 'operate', 'expanded|ready');
    // The render container stands in for the rail's scroll viewport: 100px tall over 300px of rows.
    const scrollTo = vi.fn();
    Object.defineProperty(container, 'clientHeight', { configurable: true, value: 100 });
    Object.defineProperty(container, 'scrollHeight', { configurable: true, value: 300 });
    container.getBoundingClientRect = () => mockBox(0, 100);
    container.scrollTo = scrollTo as unknown as typeof container.scrollTo;
    container.querySelector<HTMLElement>('[data-route-path="/dashboard"]')!.getBoundingClientRect = () => mockBox(150);
    container.querySelector<HTMLElement>('[data-route-path="/logs"]')!.getBoundingClientRect = () => mockBox(220);

    // A fold elsewhere changes the layout key while the selection stays put and was already drawn.
    rerenderState('/dashboard', 'operate', 'expanded|plugins-folded');
    expect(scrollTo).not.toHaveBeenCalled();

    rerenderState('/logs', 'records', 'expanded|plugins-folded');
    expect(scrollTo).toHaveBeenCalledTimes(1);
  });

  it('answers brand logo clicks and preserves slide vs cross-fade in collapsed rail mode', async () => {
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

    // Collapse the rail: group headings disappear, while group identity still governs slide vs cross-fade.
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

    // Same-group move (/dashboard -> /model-square in Operate) slides the active layer.
    fireEvent.click(modelSquare);
    await waitFor(() => expect(modelSquare.classList.contains('app-menu-item-selected')).toBe(true));
    const [layer0, layer1] = [...surface.container.querySelectorAll<HTMLElement>('.app-menu-highlight')];
    expect(layer0?.style.opacity).toBe('1');
    expect(layer0?.style.transform).toBe('translate3d(0, 102px, 0)');
    expect(layer1?.style.opacity).toBe('0');

    // Cross-group move (/model-square in Operate -> /api-connections in Gateway) cross-fades to the second layer.
    fireEvent.click(apiConnections);
    await waitFor(() => expect(apiConnections.classList.contains('app-menu-item-selected')).toBe(true));
    expect(layer0?.style.opacity).toBe('0');
    expect(layer1?.style.opacity).toBe('1');
    expect(layer1?.style.transform).toBe('translate3d(0, 136px, 0)');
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
    expect(dashboardMounts).toBe(1);
    expect(dashNode.getAttribute('data-route-active')).toBe('true');

    // Navigate to secret-bearing /api-keys: Dashboard stays cached and inactive; /api-keys mounts fresh.
    fireEvent.click(surface.container.querySelector<HTMLElement>('[data-route-path="/api-keys"]')!);
    await screen.findByTestId('fake-api-keys');
    expect(apiKeysMounts).toBe(1);
    const dashSlot = surface.container.querySelector<HTMLElement>('[data-hot-route="/dashboard"]')!;
    expect(dashSlot.classList.contains('is-inactive')).toBe(true);
    expect(dashSlot.getAttribute('aria-hidden')).toBe('true');
    await waitFor(() => expect(dashNode.getAttribute('data-route-active')).toBe('false'));

    // Return to /dashboard: exact same DOM node & mount count preserved, while /api-keys unmounts immediately!
    fireEvent.click(surface.container.querySelector<HTMLElement>('[data-route-path="/dashboard"]')!);
    await waitFor(() => expect(dashSlot.classList.contains('is-inactive')).toBe(false));
    expect(apiKeysUnmounts).toBe(1);
    expect(screen.queryByTestId('fake-api-keys')).toBeNull();
    expect(screen.getByTestId('fake-dashboard')).toBe(dashNode);
    expect(dashboardMounts).toBe(1);
    await waitFor(() => expect(dashNode.getAttribute('data-route-active')).toBe('true'));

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

describe('mobile navigation sheet accessibility', () => {
  it('names the mobile navigation sheet via sr-only SheetTitle without redundant aria-label', async () => {
    vi.spyOn(consoleRouteRegistry, 'scheduleIdlePrewarm').mockReturnValue(() => undefined);
    vi.spyOn(consoleRouteRegistry, 'preloadChunk').mockResolvedValue(undefined);
    vi.spyOn(consoleRouteRegistry, 'warmIntent').mockImplementation(() => undefined);
    api.on('GET', '/management/system/repository', () => ({ stargazers_count: 0 }));
    api.on('GET', '/management/system/updates', () => ({ omc_version: { state: 'unchecked' }, cpa_version: { state: 'unchecked' } }));

    const originalMatchMedia = window.matchMedia;
    vi.spyOn(window, 'matchMedia').mockImplementation((query: string) => ({
      matches: query.includes('max-width: 900px'),
      media: query,
      onchange: null,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      addListener: () => undefined,
      removeListener: () => undefined,
      dispatchEvent: () => false,
    } as MediaQueryList));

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
      window.matchMedia = originalMatchMedia;
    }
  });
});
