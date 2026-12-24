import React from 'react';
import { DirectionProvider } from '../src/shared/components/ui/direction';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { installOmcApi, json, type OmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';
import { usePreference } from '../src/shared/hooks/usePreference';
import { useUsageEventViewState } from '../src/features/usage/components/useUsageEventViewState';
import { useRequestColumnLayout } from '../src/features/usage/components/useRequestColumnLayout';
import { RequestColumnsPopover } from '../src/features/usage/components/RequestColumnsPopover';
import { RequestStreamHeader } from '../src/features/usage/components/RequestStreamHeader';
import { RequestRow } from '../src/features/usage/components/RequestRow';
import { setReducedMotionPreference } from '../src/shared/utils/motionPreference';
import { MOTION_ARRIVAL } from '../src/shared/theme/themeConfig';
import type { UsageEvent } from '../src/shared/types/usageEvents';
import { useOAuthManagementViewState } from '../src/features/oauth/useOAuthManagementViewState';
import { parseOAuthManagementView } from '../src/features/oauth/oauthWorkspaceLogic';
import { useApiConnectionOrder } from '../src/features/apiConnections/components/useApiConnectionOrder';
import type { ProviderItem } from '../src/shared/types/providers';

let api: OmcApi;
const writes = () => api.preferenceWrites();
const readLocalPref = (key: string) => {
  const raw = window.localStorage.getItem(`omc:pref:${key}`);
  return raw === null ? undefined : JSON.parse(raw);
};
const writeLocalPref = (key: string, value: unknown) => {
  window.localStorage.setItem(`omc:pref:${key}`, JSON.stringify(value));
};

function OAuthView() {
  const { queryState, setSearch, isViewLoaded } = useOAuthManagementViewState();
  return <>
    <output aria-label="view">{JSON.stringify(queryState)}</output>
    <button disabled={!isViewLoaded} onClick={() => setSearch({ provider: 'codex', page: null })}>Select Codex</button>
    <button disabled={!isViewLoaded} onClick={() => setSearch({ provider: 'antigravity', page: null })}>Select Antigravity</button>
    <button disabled={!isViewLoaded} onClick={() => setSearch({ provider: 'all', page: null })}>Select All</button>
    <button disabled={!isViewLoaded} onClick={() => setSearch({ layout: 'cards' })}>Cards OAuth</button>
    <button disabled={!isViewLoaded} onClick={() => setSearch({ q: 'ops', page: null })}>Search OAuth</button>
    <button disabled={!isViewLoaded} onClick={() => setSearch({ status: 'enabled', quota: 'attention', sort: 'priority-desc', page: null })}>Filter OAuth</button>
    <button disabled={!isViewLoaded} onClick={() => setSearch({ page_size: 24, page: null })}>Resize OAuth</button>
    <button disabled={!isViewLoaded} onClick={() => setSearch({ q: null, status: null, quota: null, sort: null, page: null })}>Reset OAuth</button>
  </>;
}

function RequestView() {
  const view = useUsageEventViewState();
  return <>
    <output aria-label="view">{JSON.stringify({ grouping: view.grouping, query: view.query })}</output>
    <button disabled={!view.isEnabled} onClick={() => view.changeGrouping('source')}>Group requests</button>
    <button disabled={!view.isEnabled} onClick={() => view.commit({ auth_type: ['oauth'], latency_min: ['300'] })}>Filter requests</button>
  </>;
}

const API_CONNECTION_ROWS = [
  { id: 'openai-compat-0', name: 'Low', priority: 1 },
  { id: 'openai-compat-1', name: 'Unset' },
  { id: 'openai-compat-2', name: 'High', priority: 9 },
] as ProviderItem[];

function ApiConnectionView() {
  const order = useApiConnectionOrder(API_CONNECTION_ROWS);
  return <>
    <output aria-label="view">{JSON.stringify({ sort: order.sort, ids: order.ordered.map((row) => row.id) })}</output>
    <button disabled={!order.loaded} onClick={() => void order.setSort('priority-desc')}>Sort connections</button>
    <button disabled={!order.loaded} onClick={() => order.move('openai-compat-1', 'openai-compat-2', 'before')}>Move connection</button>
  </>;
}

const mount = (children: React.ReactNode, route = '/') => renderWithOmc(children, { route, isStrict: true });

function readView() {
  return JSON.parse(screen.getByLabelText('view').textContent!);
}

beforeEach(() => {
  api = installOmcApi();
});

describe('list view preference persistence', () => {
  it('preserves old OAuth page sizes and normalizes unknown filter values', () => {
    expect(parseOAuthManagementView({ pageSize: 48, density: 'expanded' })).toEqual({ provider: 'all', pageSize: 48, layout: 'list', status: 'all', quota: 'all', sort: 'custom' });
    expect(parseOAuthManagementView({ provider: '   ', pageSize: '24', status: 'bogus', quota: 'bogus', sort: 'bogus', layout: 'bogus' })).toEqual({ provider: 'all', pageSize: 12, layout: 'list', status: 'all', quota: 'all', sort: 'custom' });
    expect(parseOAuthManagementView({ provider: 'CODEX', layout: 'cards', sort: 'quota-asc' })).toMatchObject({ provider: 'codex', layout: 'cards', sort: 'quota-asc' });
  });

  it('saves OAuth filters and sorting with page size locally, restores them with a fresh cache and persists reset without server writes', async () => {
    const first = mount(<OAuthView />);
    expect((screen.getByRole('button', { name: 'Filter OAuth' }) as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(screen.getByRole('button', { name: 'Filter OAuth' }));
    fireEvent.click(screen.getByRole('button', { name: 'Resize OAuth' }));
    await waitFor(() => expect(readLocalPref('oauth_management_view_v1')).toEqual({ provider: 'all', pageSize: 24, layout: 'list', status: 'enabled', quota: 'attention', sort: 'priority-desc' }));
    expect(writes()).toHaveLength(0);
    first.unmount();
    const second = mount(<OAuthView />);
    await waitFor(() => expect(readView()).toMatchObject({ provider: 'all', pageSize: 24, status: 'enabled', quota: 'attention', sort: 'priority-desc' }));
    expect(writes()).toHaveLength(0);
    fireEvent.click(screen.getByRole('button', { name: 'Reset OAuth' }));
    await waitFor(() => expect(readLocalPref('oauth_management_view_v1')).toEqual({ provider: 'all', pageSize: 24, layout: 'list', status: 'all', quota: 'all', sort: 'custom' }));
    second.unmount();
    mount(<OAuthView />);
    await waitFor(() => expect(readView()).toMatchObject({ provider: 'all', pageSize: 24, status: 'all', quota: 'all', sort: 'custom' }));
    expect(writes()).toHaveLength(0);
  });

  it('remembers selected OAuth provider including explicit all, while keeping deep links non-destructive', async () => {
    const first = mount(<OAuthView />);
    fireEvent.click(screen.getByRole('button', { name: 'Select Codex' }));
    await waitFor(() => expect(readLocalPref('oauth_management_view_v1')).toMatchObject({ provider: 'codex' }));
    expect(writes()).toHaveLength(0);
    first.unmount();

    // Entering bare route restores saved provider without writing.
    const second = mount(<OAuthView />);
    await waitFor(() => expect(readView().provider).toBe('codex'));
    second.unmount();

    // Opening a deep link overrides display without clobbering the saved provider, even when editing layout.
    const deepLink = mount(<OAuthView />, '/?provider=antigravity');
    expect(readView().provider).toBe('antigravity');
    fireEvent.click(screen.getByRole('button', { name: 'Cards OAuth' }));
    await waitFor(() => expect(readLocalPref('oauth_management_view_v1')).toMatchObject({ provider: 'codex', layout: 'cards' }));
    expect(readView()).toMatchObject({ provider: 'antigravity', layout: 'cards' });
    deepLink.unmount();

    // Explicit "all" saves and survives remount; resetting filters keeps the selected provider.
    const third = mount(<OAuthView />);
    await waitFor(() => expect(readView()).toMatchObject({ provider: 'codex', layout: 'cards' }));
    fireEvent.click(screen.getByRole('button', { name: 'Reset OAuth' }));
    await waitFor(() => expect(readLocalPref('oauth_management_view_v1')).toMatchObject({ provider: 'codex', layout: 'cards' }));
    fireEvent.click(screen.getByRole('button', { name: 'Select All' }));
    await waitFor(() => expect(readLocalPref('oauth_management_view_v1')).toMatchObject({ provider: 'all', layout: 'cards' }));
    third.unmount();

    mount(<OAuthView />);
    await waitFor(() => expect(readView()).toMatchObject({ provider: 'all', layout: 'cards' }));
    expect(writes()).toHaveLength(0);
  });

  it('preserves browser Back and Forward semantics across restored, switched, and unmounted OAuth routes', async () => {
    writeLocalPref('oauth_management_view_v1', { provider: 'codex', pageSize: 12, layout: 'list', status: 'all', quota: 'all', sort: 'custom' });
    const router = createMemoryRouter(
      [
        { path: '/oauth-management', element: <OAuthView /> },
        { path: '/dashboard', element: <div>Dashboard</div> },
      ],
      { initialEntries: ['/oauth-management'] },
    );
    const view = renderWithOmc(<RouterProvider router={router} />, { isStrict: true });
    try {
      await waitFor(() => expect(readView().provider).toBe('codex'));
      fireEvent.click(screen.getByRole('button', { name: 'Select Antigravity' }));
      await waitFor(() => expect(readView().provider).toBe('antigravity'));
      fireEvent.click(screen.getByRole('button', { name: 'Select All' }));
      await waitFor(() => expect(readView().provider).toBe('all'));
      expect(readLocalPref('oauth_management_view_v1')).toMatchObject({ provider: 'all' });

      // Leave OAuth management so the route unmounts, then step Back through history.
      await act(async () => { await router.navigate('/dashboard'); });
      expect(screen.getByText('Dashboard')).toBeTruthy();
      await act(async () => { await router.navigate(-1); });
      await waitFor(() => expect(readView().provider).toBe('all'));
      await act(async () => { await router.navigate(-1); });
      expect(readView().provider).toBe('antigravity');
      await act(async () => { await router.navigate(-1); });
      expect(readView().provider).toBe('codex');

      // Refining search while stepped back to the pinned bare entry stays on Codex without overwriting saved "all".
      fireEvent.click(screen.getByRole('button', { name: 'Search OAuth' }));
      await waitFor(() => expect(readView()).toMatchObject({ provider: 'codex', query: 'ops' }));
      expect(readLocalPref('oauth_management_view_v1')).toMatchObject({ provider: 'all' });

      // Leaving again and arriving via a fresh bare navigation reads the latest saved preference ("all").
      await act(async () => { await router.navigate('/dashboard'); });
      await act(async () => { await router.navigate('/oauth-management'); });
      await waitFor(() => expect(readView().provider).toBe('all'));

      // Starting from bare "all", selecting Codex, leaving to Dashboard, and stepping Back twice restores "all".
      fireEvent.click(screen.getByRole('button', { name: 'Select Codex' }));
      await waitFor(() => expect(readView().provider).toBe('codex'));
      await act(async () => { await router.navigate('/dashboard'); });
      await act(async () => { await router.navigate(-1); });
      await waitFor(() => expect(readView().provider).toBe('codex'));
      await act(async () => { await router.navigate(-1); });
      await waitFor(() => expect(readView().provider).toBe('all'));
    } finally {
      view.unmount();
    }
  });

  it('honors explicit OAuth link dimensions without saving navigation or one-shot intent', async () => {
    writeLocalPref('oauth_management_view_v1', { provider: 'codex', pageSize: 24, status: 'enabled', quota: 'attention', sort: 'priority-desc' });
    mount(<OAuthView />, '/?provider=claude&status=all&sort=name-desc&page=2&action=connect&connect_provider=codex');
    await waitFor(() => expect(readView()).toMatchObject({ provider: 'claude', pageSize: 24, status: 'all', quota: 'attention', sort: 'name-desc', page: 2, action: 'connect' }));
    expect(writes()).toHaveLength(0);
  });

  it('keeps OAuth controls immediately usable on frame 0 even when browser storage writes throw', async () => {
    const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('quota exceeded'); });
    try {
      mount(<OAuthView />);
      const filterButton = screen.getByRole('button', { name: 'Filter OAuth' }) as HTMLButtonElement;
      expect(filterButton.disabled).toBe(false);
      fireEvent.click(screen.getByRole('button', { name: 'Select Antigravity' }));
      expect(readView().provider).toBe('antigravity');
      fireEvent.click(filterButton);
      expect(readView()).toMatchObject({ provider: 'antigravity', status: 'enabled', quota: 'attention', sort: 'priority-desc' });
      fireEvent.click(screen.getByRole('button', { name: 'Resize OAuth' }));
      expect(readView().pageSize).toBe(24);
      fireEvent.click(screen.getByRole('button', { name: 'Reset OAuth' }));
      expect(readView()).toMatchObject({ provider: 'antigravity', status: 'all', quota: 'all', sort: 'custom', pageSize: 24 });
      expect(writes()).toHaveLength(0);
    } finally {
      spy.mockRestore();
    }
  });

  for (const route of ['/', '/?preset=24h&model=linked-model']) {
    it(`restores request grouping and advanced filters locally after remount from ${route}`, async () => {
      const first = mount(<RequestView />, route);
      expect((screen.getByRole('button', { name: 'Group requests' }) as HTMLButtonElement).disabled).toBe(false);
      fireEvent.click(screen.getByRole('button', { name: 'Group requests' }));
      fireEvent.click(screen.getByRole('button', { name: 'Filter requests' }));
      await waitFor(() => expect(readLocalPref('usage_events_view')).toMatchObject({ grouping: 'source' }));
      expect(writes()).toHaveLength(0);
      first.unmount();
      mount(<RequestView />);
      await waitFor(() => expect(readView()).toMatchObject({ grouping: 'source', query: { filters: { auth_type: ['oauth'] }, ranges: { latency: { min: 300 } } } }));
      expect(writes()).toHaveLength(0);
    });
  }
});

const SAMPLE_EVENT: UsageEvent = {
  id: 1,
  event_key: 'evt-1',
  request_id: 'req-001',
  timestamp_ms: 1_700_000_000_000,
  provider: 'openai',
  model: 'gpt-5',
  failed: false,
  generate: true,
  latency_ms: 1200,
  tokens: { input: 100, output: 50, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 150 },
  cost_usd: 0.01,
  has_request_log: false,
  api_key_alias: 'dev-key',
  client_agent: 'codex-cli',
};

const EMPTY_CREDENTIALS = new Map();

function RequestColumnsHarness() {
  const layout = useRequestColumnLayout(false);
  return (
    <div>
      {!layout.isStacked && (
        <RequestColumnsPopover
          orderedColumns={layout.orderedColumns}
          userHidden={layout.userHiddenSet}
          autoFolded={layout.autoFoldedColumns}
          visibleCount={layout.visibleCount}
          totalCount={layout.totalCount}
          isReady={layout.isReady}
          hasHiddenColumns={layout.hasHiddenColumns}
          hasCustomOrder={layout.hasCustomOrder}
          hasCustomWidths={layout.hasCustomWidths}
          onToggle={layout.handleToggleColumn}
          onShowAll={layout.handleShowAllColumns}
          onMove={layout.handleMoveColumn}
          onStep={layout.handleStepColumn}
          onResetOrder={layout.handleResetColumnOrder}
          onResetWidths={layout.handleResetAllWidths}
        />
      )}
      <section
        ref={layout.streamRef}
        data-testid="request-stream"
        data-hidden-columns={layout.hiddenColumnsAttr}
        data-seam-columns={layout.seamColumnsAttr}
        style={{ '--req-grid-columns': layout.gridTemplate } as React.CSSProperties}
      >
        <RequestStreamHeader
          columns={layout.orderedColumns}
          colWidths={layout.colWidths}
          resizeEdges={layout.resizeEdges}
          resizeGrips={layout.resizeGrips}
          handleResizeStart={layout.handleResizeStart}
          handleResetColumn={layout.handleResetColumn}
          handleResizeKeyDown={layout.handleResizeKeyDown}
          isSelecting={false}
          selectionState="none"
          onToggleAll={() => undefined}
        />
        <RequestRow
          event={SAMPLE_EVENT}
          credentials={EMPTY_CREDENTIALS}
          onOpen={() => undefined}
          onToggleSelect={() => undefined}
          columnOrder={layout.columnOrder}
        />
      </section>
    </div>
  );
}

const parseThemePref = (raw: unknown): string | undefined => (typeof raw === 'string' ? raw : undefined);

function UnrelatedThemeWriter() {
  const { set } = usePreference('omc_theme', 'system', parseThemePref);
  return <button type="button" onClick={() => void set('dark')}>Set dark theme</button>;
}

describe('request column visibility and ordering preferences', () => {
  it('persists column visibility and order locally, aligns headers with rows, preserves custom widths, and separates resets', async () => {
    writeLocalPref('usage_events_columns', { provider: 240, client: 180 });
    const first = mount(<RequestColumnsHarness />);
    const trigger = screen.getByTestId('request-columns-trigger') as HTMLButtonElement;
    expect(trigger.disabled).toBe(false);

    // Open popover and hide Client + Key while preserving existing width overrides.
    fireEvent.click(trigger);
    const popover = await screen.findByTestId('request-columns-popover');
    fireEvent.click(within(popover).getByRole('checkbox', { name: 'Client' }));
    fireEvent.click(within(popover).getByRole('checkbox', { name: 'Key' }));

    await waitFor(() => expect(readLocalPref('usage_events_columns')).toEqual({
      provider: 240,
      client: 180,
      hidden: ['key', 'client'],
    }));
    expect(writes()).toHaveLength(0);
    expect(trigger.textContent).toContain('10/12');
    const stream = screen.getByTestId('request-stream');
    expect(stream.getAttribute('data-hidden-columns')).toBe('key client');

    // Keyboard reorder: move Result one step earlier (before Timestamp).
    const resultRow = popover.querySelector('[data-column-row="result"]') as HTMLElement;
    const resultHandle = within(resultRow).getByRole('button', { name: /Result/ });
    fireEvent.keyDown(resultHandle, { key: 'ArrowUp' });

    const headerLabels = [...stream.querySelectorAll('.req-th-label')].map((el) => el.textContent);
    expect(headerLabels.slice(0, 2)).toEqual(['Result', 'Timestamp']);
    const rowCols = [...stream.querySelectorAll('.request-row > .req-col')];
    expect(rowCols[0].className).toContain('req-col-result');
    expect(rowCols[0].textContent).toContain('Success');
    expect(rowCols[1].className).toContain('req-col-time');
    expect(rowCols[1].textContent).toContain('req-001');
    expect(stream.style.getPropertyValue('--req-grid-columns')).toMatch(/^0px 76px 108px /);

    // Remount with fresh query cache restores visibility, order, and preserved widths.
    first.unmount();
    mount(<RequestColumnsHarness />);
    const reopenedTrigger = screen.getByTestId('request-columns-trigger') as HTMLButtonElement;
    expect(reopenedTrigger.disabled).toBe(false);
    expect(reopenedTrigger.textContent).toContain('10/12');
    expect(screen.getByTestId('request-stream').getAttribute('data-hidden-columns')).toBe('key client');
    expect([...screen.getByTestId('request-stream').querySelectorAll('.req-th-label')].slice(0, 2).map((el) => el.textContent))
      .toEqual(['Result', 'Timestamp']);

    // Show all restores visibility without losing custom widths or custom order.
    fireEvent.click(reopenedTrigger);
    const reopenedPopover = await screen.findByTestId('request-columns-popover');
    fireEvent.click(within(reopenedPopover).getByTestId('request-columns-show-all'));
    await waitFor(() => expect(readLocalPref('usage_events_columns')).toMatchObject({ provider: 240, client: 180 }));
    expect((readLocalPref('usage_events_columns') as Record<string, unknown>).hidden).toBeUndefined();
    expect(((readLocalPref('usage_events_columns') as { order?: string[] }).order ?? []).slice(0, 2)).toEqual(['result', 'time']);

    // Reset order restores canonical order while keeping custom widths.
    fireEvent.click(within(reopenedPopover).getByTestId('request-columns-reset-order'));
    await waitFor(() => expect(readLocalPref('usage_events_columns')).toEqual({ provider: 240, client: 180 }));

    // Hide one column, then reset widths: hidden choice survives width reset.
    fireEvent.click(within(reopenedPopover).getByRole('checkbox', { name: 'Client' }));
    fireEvent.click(within(reopenedPopover).getByTestId('request-columns-reset-widths'));
    await waitFor(() => expect(readLocalPref('usage_events_columns')).toEqual({ hidden: ['client'] }));
    expect(writes()).toHaveLength(0);
  });

  it('prevents hiding the last remaining visible column', async () => {
    writeLocalPref('usage_events_columns', {
      hidden: ['time', 'result', 'provider', 'mode', 'tps', 'latency', 'tokens', 'cost', 'cache', 'key', 'client'],
    });
    mount(<RequestColumnsHarness />);
    const trigger = screen.getByTestId('request-columns-trigger') as HTMLButtonElement;
    fireEvent.click(trigger);
    const popover = await screen.findByTestId('request-columns-popover');
    const modelCheckbox = within(popover).getByRole('checkbox', { name: 'Model' });
    expect(modelCheckbox.getAttribute('aria-disabled')).toBe('true');
    fireEvent.click(modelCheckbox);
    expect(writes()).toHaveLength(0);
    expect(screen.getByTestId('request-stream').getAttribute('data-hidden-columns')).not.toContain('model');
  });

  it('composes user-hidden columns with auto-folding without mutating user preferences and hides control when stacked', async () => {
    const observers = new Map<Element, ResizeObserverCallback>();
    vi.stubGlobal('ResizeObserver', class {
      private cb: ResizeObserverCallback;
      constructor(cb: ResizeObserverCallback) { this.cb = cb; }
      observe(target: Element) { observers.set(target, this.cb); }
      unobserve(target: Element) { observers.delete(target); }
      disconnect() {
        for (const [target, cb] of observers) {
          if (cb === this.cb) observers.delete(target);
        }
      }
    });
    const emitWidth = async (width: number) => {
      const stream = screen.getByTestId('request-stream');
      const cb = observers.get(stream);
      await act(async () => {
        cb?.([{ target: stream, contentRect: { width } } as unknown as ResizeObserverEntry], {} as ResizeObserver);
      });
    };

    mount(<RequestColumnsHarness />);
    const trigger = screen.getByTestId('request-columns-trigger') as HTMLButtonElement;

    // At 1240px, Client, Key, and Cache are auto-folded while still checked by the user.
    await emitWidth(1240);
    fireEvent.click(trigger);
    const popover = await screen.findByTestId('request-columns-popover');
    expect(within(popover).getByTestId('request-column-folded-client')).toBeTruthy();
    expect(within(popover).getByTestId('request-column-folded-key')).toBeTruthy();
    expect(within(popover).getByRole('checkbox', { name: 'Client' }).getAttribute('aria-checked')).toBe('true');

    // Hiding Tokens, Latency, and Cost frees enough width so Client, Key, and Cache unfold immediately.
    fireEvent.click(within(popover).getByRole('checkbox', { name: 'Tokens' }));
    fireEvent.click(within(popover).getByRole('checkbox', { name: 'Latency' }));
    fireEvent.click(within(popover).getByRole('checkbox', { name: 'Cost' }));
    await waitFor(() => expect(within(popover).queryByTestId('request-column-folded-client')).toBeNull());
    await waitFor(() => {
      expect(readLocalPref('usage_events_columns')).toEqual({ hidden: ['latency', 'tokens', 'cost'] });
    });
    expect(writes()).toHaveLength(0);

    // Entering stacked-card width hides the table-columns trigger without altering saved choices.
    await emitWidth(800);
    await waitFor(() => expect(screen.queryByTestId('request-columns-trigger')).toBeNull());
    await emitWidth(1500);
    const restoredTrigger = await screen.findByTestId('request-columns-trigger');
    expect(restoredTrigger.textContent).toContain('9/12');
    expect(writes()).toHaveLength(0);
    expect(readLocalPref('usage_events_columns')).toEqual({ hidden: ['latency', 'tokens', 'cost'] });
  });

  it.each(['ltr', 'rtl'] as const)('puts each %s grip on the edge facing the model and stops widening where the row has no room left', async (direction) => {
    let observe: ResizeObserverCallback | undefined;
    vi.stubGlobal('ResizeObserver', class {
      constructor(cb: ResizeObserverCallback) { observe = cb; }
      observe() {}
      unobserve() {}
      disconnect() {}
    });
    mount(<DirectionProvider direction={direction}><RequestColumnsHarness /></DirectionProvider>);
    const stream = screen.getByTestId('request-stream');
    await act(async () => {
      observe?.([{ target: stream, contentRect: { width: 1600 } } as unknown as ResizeObserverEntry], {} as ResizeObserver);
    });

    const grip = (id: string) => stream.querySelector(`.req-th-${id} .req-col-resizer`) as HTMLElement | null;
    expect(grip('provider')!.className).toContain('is-edge-end');
    expect(grip('tps')!.className).toContain('is-edge-start');
    expect(grip('model')).toBeNull();
    // Each grip identifies its column and announces its reachable rendered range.
    expect(grip('provider')!.getAttribute('aria-label')).toContain('Provider');
    expect(grip('tps')!.getAttribute('aria-label')).toContain('TPS');
    expect(grip('provider')!.getAttribute('aria-valuenow')).toBe('168');
    expect(grip('provider')!.getAttribute('aria-valuemin')).toBe('120');
    expect(grip('provider')!.getAttribute('aria-valuemax')).toBe('214');

    // The arrows move the physical boundary; inline-end reverses in RTL.
    const forwardKey = direction === 'rtl' ? 'ArrowLeft' : 'ArrowRight';
    for (let press = 0; press < 12; press += 1) fireEvent.keyDown(grip('provider')!, { key: forwardKey });
    fireEvent.keyDown(grip('tps')!, { key: forwardKey });
    // A 1600px list sits 46px above the grid floor, so the provider stops 46px wider and nothing folds.
    await waitFor(() => expect(readLocalPref('usage_events_columns')).toEqual({ provider: 214, tps: 88 }));
    expect(stream.getAttribute('data-hidden-columns')).toBe('');

    // On a 2200px wide list (+120px provider bonus), a saturated saved width (450px -> rendered 480px)
    // announces its rendered value and shrinks immediately on the first ArrowLeft without a dead zone.
    writeLocalPref('usage_events_columns', { provider: 450 });
    await act(async () => {
      observe?.([{ target: stream, contentRect: { width: 2200 } } as unknown as ResizeObserverEntry], {} as ResizeObserver);
    });
    expect(grip('provider')!.getAttribute('aria-valuemin')).toBe('240');
    expect(grip('provider')!.getAttribute('aria-valuemax')).toBe('480');
  });

  it('keeps local column toggles independent of server preference outages and unrelated writes', async () => {
    const read = api.hold('GET', '/preferences');
    const failedReadView = mount(<><RequestColumnsHarness /><UnrelatedThemeWriter /></>);
    const trigger = screen.getByTestId('request-columns-trigger') as HTMLButtonElement;
    // Local column preferences are immediately usable without blocking on `/preferences`.
    expect(trigger.disabled).toBe(false);
    await act(async () => { read.release(json({ error: 'read_unavailable' }, 503)); });
    fireEvent.click(trigger);
    const popover = await screen.findByTestId('request-columns-popover');
    fireEvent.click(within(popover).getByRole('checkbox', { name: 'Client' }));
    expect(screen.getByTestId('request-stream').getAttribute('data-hidden-columns')).toBe('client');
    expect(writes()).toHaveLength(0);

    // An unrelated server preference write does not disturb local column edits.
    fireEvent.click(screen.getByRole('button', { name: 'Set dark theme' }));
    await waitFor(() => expect(writes().filter((req) => req.key === 'omc_theme')).toHaveLength(1));
    expect(screen.getByTestId('request-stream').getAttribute('data-hidden-columns')).toBe('client');
    fireEvent.click(trigger);
    const reopenedPopover = await screen.findByTestId('request-columns-popover');
    fireEvent.click(within(reopenedPopover).getByRole('checkbox', { name: 'Key' }));
    expect(screen.getByTestId('request-stream').getAttribute('data-hidden-columns')).toBe('key client');
    expect(writes().filter((req) => req.key === 'usage_events_columns')).toHaveLength(0);
    failedReadView.unmount();
  });

  it('glides surviving columns and fades newly revealed columns in one move while honoring reduced motion', async () => {
    setReducedMotionPreference('off');
    try {
      mount(<RequestColumnsHarness />);
      const trigger = screen.getByTestId('request-columns-trigger') as HTMLButtonElement;
      await waitFor(() => expect(trigger.disabled).toBe(false));
      const stream = screen.getByTestId('request-stream');
      const header = stream.querySelector('.request-table-header') as HTMLElement;
      header.style.display = 'grid';

      const timeTh = stream.querySelector('.req-th-time') as HTMLElement;
      const resultTh = stream.querySelector('.req-th-result') as HTMLElement;
      const providerTh = stream.querySelector('.req-th-provider') as HTMLElement;
      const rect = (left: number, width: number) => ({
        left,
        right: left + width,
        top: 0,
        bottom: 32,
        width,
        height: 32,
        x: left,
        y: 0,
        toJSON: () => ({}),
      });
      const isTimeHidden = () => (stream.getAttribute('data-hidden-columns') ?? '').split(' ').includes('time');
      vi.spyOn(timeTh, 'getBoundingClientRect').mockImplementation(() => (isTimeHidden() ? rect(0, 0) : rect(20, 96)));
      vi.spyOn(resultTh, 'getBoundingClientRect').mockImplementation(() => (isTimeHidden() ? rect(20, 76) : rect(132, 76)));
      vi.spyOn(providerTh, 'getBoundingClientRect').mockImplementation(() => (isTimeHidden() ? rect(112, 210) : rect(224, 210)));

      const cancelSpy = vi.fn();
      const timeAnimate = vi.fn(() => ({ cancel: cancelSpy }) as unknown as Animation);
      const resultAnimate = vi.fn(() => ({ cancel: cancelSpy }) as unknown as Animation);
      const providerAnimate = vi.fn(() => ({ cancel: cancelSpy }) as unknown as Animation);
      timeTh.animate = timeAnimate;
      resultTh.animate = resultAnimate;
      providerTh.animate = providerAnimate;

      fireEvent.click(trigger);
      const popover = await screen.findByTestId('request-columns-popover');
      const timeCheckbox = within(popover).getByRole('checkbox', { name: 'Timestamp' });

      // Hiding Timestamp removes it immediately and glides Result & Provider left by 112px.
      fireEvent.click(timeCheckbox);
      await waitFor(() => expect(readLocalPref('usage_events_columns')).toEqual({ hidden: ['time'] }));
      expect(timeAnimate).not.toHaveBeenCalled();
      expect(resultAnimate).toHaveBeenCalledWith(
        [{ transform: 'translateX(112px)' }, { transform: 'translateX(0)' }],
        { duration: MOTION_ARRIVAL.duration, easing: MOTION_ARRIVAL.easing },
      );
      expect(providerAnimate).toHaveBeenCalledWith(
        [{ transform: 'translateX(112px)' }, { transform: 'translateX(0)' }],
        { duration: MOTION_ARRIVAL.duration, easing: MOTION_ARRIVAL.easing },
      );

      // Re-showing Timestamp cancels prior animations, fades Timestamp in, and glides others right.
      fireEvent.click(timeCheckbox);
      await waitFor(() => expect(readLocalPref('usage_events_columns')).toEqual({}));
      expect(cancelSpy).toHaveBeenCalled();
      expect(timeAnimate).toHaveBeenCalledWith(
        [{ opacity: 0 }, { opacity: 1 }],
        { duration: MOTION_ARRIVAL.duration, easing: MOTION_ARRIVAL.easing },
      );
      expect(resultAnimate).toHaveBeenLastCalledWith(
        [{ transform: 'translateX(-112px)' }, { transform: 'translateX(0)' }],
        { duration: MOTION_ARRIVAL.duration, easing: MOTION_ARRIVAL.easing },
      );

      // Reduced motion suppresses all column glide and fade animations.
      timeAnimate.mockClear();
      resultAnimate.mockClear();
      providerAnimate.mockClear();
      setReducedMotionPreference('on');
      fireEvent.click(timeCheckbox);
      await waitFor(() => expect(readLocalPref('usage_events_columns')).toEqual({ hidden: ['time'] }));
      expect(timeAnimate).not.toHaveBeenCalled();
      expect(resultAnimate).not.toHaveBeenCalled();
      expect(providerAnimate).not.toHaveBeenCalled();
    } finally {
      setReducedMotionPreference('system');
    }
  });

  it('sorts connections by priority over the custom order and turns a drag under it into the custom order', async () => {
    api.state.preferences.provider_order = { 'openai-compat-0': '0', 'openai-compat-1': '1', 'openai-compat-2': '2' };
    const first = mount(<ApiConnectionView />);
    await waitFor(() => expect((screen.getByRole('button', { name: 'Sort connections' }) as HTMLButtonElement).disabled).toBe(false));
    expect(readView()).toEqual({ sort: 'custom', ids: ['openai-compat-0', 'openai-compat-1', 'openai-compat-2'] });
    fireEvent.click(screen.getByRole('button', { name: 'Sort connections' }));
    await waitFor(() => expect(readLocalPref('provider_list_view')).toEqual({ sort: 'priority-desc' }));
    expect(readView()).toEqual({ sort: 'priority-desc', ids: ['openai-compat-2', 'openai-compat-0', 'openai-compat-1'] });
    first.unmount();
    mount(<ApiConnectionView />);
    await waitFor(() => expect(readView().sort).toBe('priority-desc'));
    // The drop is placed in the order on screen, which then becomes the stored custom order.
    fireEvent.click(screen.getByRole('button', { name: 'Move connection' }));
    await waitFor(() => expect(readLocalPref('provider_list_view')).toEqual({ sort: 'custom' }));
    expect(api.state.preferences.provider_order).toEqual({ 'openai-compat-1': '0', 'openai-compat-2': '1', 'openai-compat-0': '2' });
    expect(readView()).toEqual({ sort: 'custom', ids: ['openai-compat-1', 'openai-compat-2', 'openai-compat-0'] });
  });

  it('keeps the priority sort when a drag under it cannot store the order', async () => {
    writeLocalPref('provider_list_view', { sort: 'priority-desc' });
    mount(<ApiConnectionView />);
    await waitFor(() => expect((screen.getByRole('button', { name: 'Move connection' }) as HTMLButtonElement).disabled).toBe(false));
    api.on('PUT', /^\/preferences\/provider_order$/, () => json({ error: 'write_busy' }, 503));
    fireEvent.click(screen.getByRole('button', { name: 'Move connection' }));
    await screen.findByText('write_busy');
    await waitFor(() => expect(readView()).toEqual({ sort: 'priority-desc', ids: ['openai-compat-2', 'openai-compat-0', 'openai-compat-1'] }));
    expect(writes().map((write) => write.key)).toEqual(['provider_order']);
  });

  it('draws a drop under the priority sort where it landed while the order is still saving', async () => {
    api.state.preferences.provider_order = { 'openai-compat-0': '0', 'openai-compat-1': '1', 'openai-compat-2': '2' };
    writeLocalPref('provider_list_view', { sort: 'priority-desc' });
    const rows = [
      { id: 'openai-compat-0', name: 'First', priority: 5 },
      { id: 'openai-compat-1', name: 'Second', priority: 5 },
      { id: 'openai-compat-2', name: 'Low', priority: 1 },
    ] as ProviderItem[];
    function EqualPriorityView() {
      const order = useApiConnectionOrder(rows);
      return <>
        <output aria-label="view">{JSON.stringify(order.ordered.map((row) => row.id))}</output>
        <button disabled={!order.loaded} onClick={() => order.move('openai-compat-0', 'openai-compat-2', 'after')}>Drop below</button>
      </>;
    }
    mount(<EqualPriorityView />);
    await waitFor(() => expect((screen.getByRole('button', { name: 'Drop below' }) as HTMLButtonElement).disabled).toBe(false));
    const rankWrite = api.hold('PUT', /^\/preferences\/provider_order$/);
    fireEvent.click(screen.getByRole('button', { name: 'Drop below' }));
    await rankWrite.arrived;
    // The stored ranks already put Second ahead of First; the drop keeps First below Low regardless.
    expect(readView()).toEqual(['openai-compat-1', 'openai-compat-2', 'openai-compat-0']);
    await act(async () => { rankWrite.release(); });
    await waitFor(() => expect(readLocalPref('provider_list_view')).toEqual({ sort: 'custom' }));
    expect(readView()).toEqual(['openai-compat-1', 'openai-compat-2', 'openai-compat-0']);
  });

  it('keeps a sort the operator chose while a drag under the priority sort was still saving', async () => {
    writeLocalPref('provider_list_view', { sort: 'priority-desc' });
    function ChoosingView() {
      const order = useApiConnectionOrder(API_CONNECTION_ROWS);
      return <>
        <output aria-label="view">{JSON.stringify(order.sort)}</output>
        <button disabled={!order.loaded} onClick={() => order.move('openai-compat-1', 'openai-compat-2', 'before')}>Move connection</button>
        <button onClick={() => void order.setSort('custom')}>Choose custom</button>
        <button onClick={() => void order.setSort('priority-desc')}>Choose priority</button>
      </>;
    }
    mount(<ChoosingView />);
    await waitFor(() => expect((screen.getByRole('button', { name: 'Move connection' }) as HTMLButtonElement).disabled).toBe(false));
    const rankWrite = api.hold('PUT', /^\/preferences\/provider_order$/);
    fireEvent.click(screen.getByRole('button', { name: 'Move connection' }));
    await rankWrite.arrived;
    fireEvent.click(screen.getByRole('button', { name: 'Choose custom' }));
    fireEvent.click(screen.getByRole('button', { name: 'Choose priority' }));
    await waitFor(() => expect(readLocalPref('provider_list_view')).toEqual({ sort: 'priority-desc' }));
    await act(async () => { rankWrite.release(); });
    await waitFor(() => expect(writes().some((write) => write.key === 'provider_order')).toBe(true));
    expect(writes().filter((write) => write.key === 'provider_list_view')).toHaveLength(0);
    expect(readLocalPref('provider_list_view')).toEqual({ sort: 'priority-desc' });
    expect(readView()).toBe('priority-desc');
  });
});
