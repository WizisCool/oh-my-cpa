import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { Route, Routes, useLocation } from 'react-router-dom';
import { installOmcApi, json, type OmcApi } from './support/omcApi';
import { createTestQueryClient, openSelect, renderWithOmc, preferReducedMotionForTest } from './support/render';
import type { QueryClient } from '@tanstack/react-query';
import type { QuotaCycleLedgerEntry, QuotaLedgerFleetItem } from '../src/shared/types/quota';
import { InsightsPage } from '../src/features/insights/InsightsPage';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import type { InsightsClientsResponse, InsightsCubeResponse, InsightsRhythmCell, InsightsRhythmResponse } from '../src/shared/types/insights';
import { RhythmGrid } from '../src/features/insights/components/RhythmGrid';
import { preloadInsightsCharts } from '../src/shared/charts/lazyCharts';
import { sharedFrameScheduler } from '../src/shared/performance/frameScheduler';

const COLUMNS = [
  'bucket', 'key', 'call_point', 'model', 'provider', 'credential',
  'requests', 'failures', 'input_tokens', 'output_tokens', 'reasoning_tokens', 'cached_tokens',
  'cache_read_tokens', 'cache_creation_tokens', 'total_tokens', 'latency_sum_ms', 'ttft_sum_ms',
  'ttft_count', 'cost_nanos', 'priced_requests', 'costed_requests', 'peak_tps_milli',
];

function row(bucket: number, key: number, model: number, requests: number, tokens: number): number[] {
  // Half of every prompt is a cache read, so the net scope halves the token total.
  return [bucket, key, model, model, 0, 0, requests, 0, tokens, 0, 0, 0, tokens / 2, 0, tokens, requests * 200, 0, 0, requests * 1_000_000, requests, requests, 0];
}

const CUBE: InsightsCubeResponse = {
  window: { preset: '7d', from: 0, to: 2 * 86_400_000 - 1, open_end: true, bucket: 'day', timezone: 'UTC', widened: false },
  compare_window: { from: -2 * 86_400_000, to: -1 },
  bucket_starts: [0, 86_400_000],
  dims: {
    keys: [{ id: 'hmac:a', alias: 'Design team', mask: 'sk-…aaaa', is_client_key: true }, { id: 'hmac:b', mask: 'sk-…bbbb', is_client_key: true }],
    call_points: ['gpt-5', 'sonnet'],
    models: ['gpt-5', 'sonnet'],
    providers: ['codex'],
    credentials: [{ auth_index: 'c1', auth_type: 'oauth' }],
  },
  columns: COLUMNS,
  rows: [row(0, 0, 0, 30, 3000), row(1, 0, 1, 10, 1000), row(1, 1, 0, 5, 500)],
  previous_rows: [row(0, 0, 0, 20, 2000)],
  coverage: { fact_requests: 45, detail_requests: 0 },
};

const CLIENTS: InsightsClientsResponse = {
  window: CUBE.window,
  // The window held 40 requests; the 36 still kept as records are what the clients add up to.
  coverage: { total_requests: 40, retained_requests: 36 },
  clients: [{
    id: 'claude-code', category: 'agent', raw_prefix: 'claude-cli/2.0', requests: 30, failures: 0,
    input_tokens: 3000, output_tokens: 0, reasoning_tokens: 0, cached_tokens: 0, cache_read_tokens: 1500,
    cache_creation_tokens: 0, total_tokens: 3000, latency_sum_ms: 6000, ttft_sum_ms: 0, ttft_count: 0,
    cost_nanos: 0, priced_requests: 0, costed_requests: 0,
  }, ...(['oh-my-cpa', 'hindsight', 'node-http'] as const).map((id, index) => {
    // Oh My CPA sends fewer tokens than Claude Code but none of them from cache, so it leads the net scope.
    const tokens = id === 'oh-my-cpa' ? 2000 : 10;
    return {
      id, category: (id === 'node-http' ? 'sdk' : 'agent') as 'sdk' | 'agent', requests: 3 - index, failures: 0,
      input_tokens: tokens, output_tokens: 0, reasoning_tokens: 0, cached_tokens: 0, cache_read_tokens: 0,
      cache_creation_tokens: 0, total_tokens: tokens, latency_sum_ms: 0, ttft_sum_ms: 0, ttft_count: 0,
      cost_nanos: 0, priced_requests: 0, costed_requests: 0,
    };
  })],
};

let api: OmcApi;
let lastSearch = '';
let lastPath = '';

function LocationProbe() {
  const location = useLocation();
  lastSearch = location.search;
  lastPath = location.pathname;
  return null;
}

function mount(route = '/insights', client?: QueryClient) {
  return renderWithOmc(
    <Routes>
      <Route path="/insights" element={<ThemeProvider><InsightsPage /><LocationProbe /></ThemeProvider>} />
      <Route path="/usage/events" element={<LocationProbe />} />
    </Routes>,
    { route, client },
  );
}

/** The client ranking's names, top first. */
function clientOrder(): string[] {
  return within(screen.getByTestId('insights-ranking-client')).getAllByRole('listitem')
    .map((item) => item.querySelector('[class*="value-name"]')?.textContent ?? '');
}

const tile = (metric: string) => screen.getByTestId(`insights-tile-${metric}`);

beforeAll(async () => { await preloadInsightsCharts(); });

beforeEach(() => {
  preferReducedMotionForTest();
  // Assert panel behavior, not how many real animation frames it takes to mount.
  vi.spyOn(sharedFrameScheduler, 'schedule').mockImplementation((_priority, mountPanel) => {
    mountPanel();
    return () => {};
  });
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
  api = installOmcApi();
  api.on('GET', '/management/insights/cube', () => CUBE);
  api.on('GET', '/management/insights/clients', () => CLIENTS);
  api.on('GET', '/management/insights/rhythm', () => ({
    window: CUBE.window,
    cells: Array.from({ length: 168 }, (_, index) => ({ weekday: Math.floor(index / 24), hour: index % 24, requests: index === 9 ? 4 : 0, total_tokens: 0, cost_nanos: 0 })),
  }));
  api.on('GET', '/management/quota/ledger', () => ({
    as_of_ms: 0,
    retained_cycle_limit: 24,
    summary: { total_windows: 0 },
    items: [],
  }));
});

describe('insights page', () => {
  it('reads one cube for the stored window, narrows to a ranked key without re-reading the cube, and switches metrics', async () => {
    window.localStorage.setItem('omc:pref:insights_range', JSON.stringify({ preset: 'this_week' }));
    mount('/insights?group=key&metric=cache_rate');
    await waitFor(() => expect(within(tile('requests')).getByText('45')).toBeTruthy());
    expect(within(tile('requests')).getByText('125%')).toBeTruthy();
    expect(tile('tokens').getAttribute('aria-pressed')).toBe('true');

    const ranking = await screen.findByTestId('insights-ranking-key');
    fireEvent.click(within(ranking).getByText('Design team'));
    await waitFor(() => expect(within(tile('requests')).getByText('40')).toBeTruthy());
    expect(new URLSearchParams(lastSearch).getAll('key')).toEqual(['hmac:a']);

    const chip = screen.getByTestId('insights-filter-bar');
    fireEvent.click(within(chip).getByRole('button', { name: 'Remove filter' }));
    await waitFor(() => expect(within(tile('requests')).getByText('45')).toBeTruthy());
    expect(api.requests.filter((request) => request.path === '/management/insights/cube')).toHaveLength(1);

    fireEvent.click(tile('latency'));
    await waitFor(() => expect(tile('latency').getAttribute('aria-pressed')).toBe('true'));
    expect(new URLSearchParams(lastSearch).get('metric')).toBe('latency');

    // The change line keeps its place when the comparison is turned off, so nothing below it moves.
    const parts = tile('requests').children.length;
    fireEvent.click(screen.getByTestId('insights-compare'));
    await waitFor(() => expect(within(tile('requests')).queryByText('125%')).toBeNull());
    expect(tile('requests').children).toHaveLength(parts);

    // Narrowed to a model only one key called, every ranking stays where the reader left it.
    const places = () => [...screen.getByTestId('insights-ranking-key').parentElement!.children].map((panel) => panel.getAttribute('data-testid'));
    const order = ['insights-ranking-model', 'insights-ranking-client', 'insights-ranking-key', 'insights-ranking-provider', 'insights-ranking-credential'];
    expect(places()).toEqual(order);
    fireEvent.click(within(screen.getByTestId('insights-ranking-model')).getByText('sonnet'));
    await waitFor(() => expect(within(screen.getByTestId('insights-ranking-key')).queryByText('sk-…bbbb')).toBeNull());
    expect(places()).toEqual(order);
  });

  it('isolates a series from the legend or chart click and resets on background click', async () => {
    mount('/insights?metric=tokens&group=key');
    // The trend chart is a lazy chunk; under a full suite its first import can outlast the default wait.
    const chart = await screen.findByTestId('insights-trend-chart', undefined, { timeout: 5000 });
    const names = () => JSON.parse(chart.getAttribute('data-series') ?? '[]') as string[];

    const legend = screen.getByTestId('insights-trend-legend');
    const buttons = within(legend).getAllByRole('button');
    expect(names()).toEqual(['Design team', 'sk-…bbbb']);

    fireEvent.click(buttons[0]!);
    await waitFor(() => expect(names()).toEqual(['Design team']));

    fireEvent.click(chart);
    await waitFor(() => expect(names()).toEqual(['Design team', 'sk-…bbbb']));
  });

  it('switches the token scope across the tiles and the client ranking, and keeps it in the link', async () => {
    mount('/insights');
    await waitFor(() => expect(within(tile('tokens')).getByText('Tokens')).toBeTruthy());
    const allReading = within(tile('tokens')).getByText((_, element) => element?.getAttribute('data-tip') === '4,500').textContent;
    const clients = await screen.findByTestId('insights-ranking-client');
    expect(within(clients).getByText('Claude Code')).toBeTruthy();
    // Clients the icon catalog lacks carry their own marks: the console's brand, Hindsight's eye, the Node.js hexagon.
    const markOf = (name: string) => within(clients).getByText(name).parentElement!.querySelector('svg');
    expect(markOf('Oh My CPA')).toBeTruthy();
    expect(markOf('Hindsight')?.getAttribute('data-mark')).toBe('hindsight');
    expect(markOf('Hindsight')?.querySelector('linearGradient')?.id).toBeTruthy();
    expect(markOf('Node HTTP')?.getAttribute('data-mark')).toBe('node-http');
    expect(screen.getByTestId('insights-client-coverage').textContent).toContain('90.0%');
    expect(clientOrder().slice(0, 2)).toEqual(['Claude Code', 'Oh My CPA']);

    fireEvent.click(within(screen.getByTestId('insights-token-scope')).getByText('Net'));
    await waitFor(() => expect(within(tile('tokens')).getByText('Net tokens')).toBeTruthy());
    await waitFor(() => expect(clientOrder().slice(0, 2)).toEqual(['Oh My CPA', 'Claude Code']));
    expect(new URLSearchParams(lastSearch).get('scope')).toBe('net');
    const netReading = within(tile('tokens')).getByText((_, element) => element?.getAttribute('data-tip') === '2,250').textContent;
    expect(netReading).not.toBe(allReading);

    fireEvent.click(within(screen.getByTestId('insights-token-scope')).getByText('With cache'));
    await waitFor(() => expect(new URLSearchParams(lastSearch).has('scope')).toBe(false));
  });

  it('opens a client\'s requests by its normalised identifier', async () => {
    mount('/insights');
    const clients = await screen.findByTestId('insights-ranking-client');
    await waitFor(() => expect(within(clients).getByText('Claude Code')).toBeTruthy());
    fireEvent.click(within(within(clients).getAllByRole('listitem')[0]!).getByRole('button', { name: 'View requests' }));
    await waitFor(() => expect(lastPath).toBe('/usage/events'));
    const search = new URLSearchParams(lastSearch);
    expect(search.getAll('client_agent')).toEqual(['claude-code']);
    expect(search.get('from')).toBe('0');
    expect(search.has('ua')).toBe(false);
  });

  it('narrows the whole page to a chosen client and keeps the other clients ranked', async () => {
    mount('/insights');
    const clients = await screen.findByTestId('insights-ranking-client');
    await waitFor(() => expect(within(clients).getByText('Claude Code')).toBeTruthy());
    const row = within(within(clients).getAllByRole('listitem')[0]!).getByRole('button', { pressed: false });
    fireEvent.click(row);
    await waitFor(() => expect(new URLSearchParams(lastSearch).getAll('client')).toEqual(['claude-code']));
    await waitFor(() => expect(api.requests.some((request) => request.path === '/management/insights/cube'
      && request.query.getAll('client_agent').join() === 'claude-code')).toBe(true));
    await waitFor(() => expect(api.requests.some((request) => request.path === '/management/insights/rhythm'
      && request.query.getAll('client_agent').join() === 'claude-code')).toBe(true));
    expect(api.requests.filter((request) => request.path === '/management/insights/clients')
      .every((request) => !request.query.has('client_agent'))).toBe(true);
    expect(within(screen.getByTestId('insights-filter-bar')).getByText('Claude Code')).toBeTruthy();
    await waitFor(() => expect(within(within(clients).getAllByRole('listitem')[0]!).getByRole('button', { pressed: true })).toBeTruthy());
  });

  it('offers a retry when the client attribution fails to load', async () => {
    api.on('GET', '/management/insights/clients', () => json({ error: 'records unavailable' }, 500));
    const client = createTestQueryClient();
    client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, retryDelay: 0 } });
    mount('/insights', client);
    const clients = await screen.findByTestId('insights-ranking-client');
    await waitFor(() => expect(within(clients).getByText('Client attribution could not be loaded')).toBeTruthy());
    expect(within(clients).queryByText('No usage in this window')).toBeNull();

    api.on('GET', '/management/insights/clients', () => CLIENTS);
    fireEvent.click(within(clients).getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(within(clients).getByText('Claude Code')).toBeTruthy());
  });

  it('keeps the client drill-down closed while the cube still holds the previous window', async () => {
    api.state.preferences.insights_range = { preset: '7d' };
    mount('/insights');
    const clients = await screen.findByTestId('insights-ranking-client');
    await waitFor(() => expect(within(clients).getByText('Claude Code')).toBeTruthy());
    const drill = () => within(within(clients).getAllByRole('listitem')[0]!).getByRole('button', { name: 'View requests' }) as HTMLButtonElement;
    expect(drill().disabled).toBe(false);

    // The new window's clients answer at once; its cube is held back.
    const month = { ...CUBE.window, preset: '30d', from: -28 * 86_400_000 };
    api.on('GET', '/management/insights/clients', () => ({ ...CLIENTS, window: month }));
    const cube = api.hold('GET', '/management/insights/cube');
    fireEvent.click(screen.getAllByRole('button', { name: /Last 7 days/ })[0]!);
    fireEvent.click(await screen.findByText('Last 30 days'));
    await cube.arrived;
    await waitFor(() => expect(api.requests.filter((request) => request.path === '/management/insights/clients')).toHaveLength(2));
    await waitFor(() => expect(within(clients).getByText('Claude Code')).toBeTruthy());
    expect(drill().disabled).toBe(true);

    cube.release({ ...CUBE, window: month });
    await waitFor(() => expect(drill().disabled).toBe(false));
    fireEvent.click(drill());
    await waitFor(() => expect(lastPath).toBe('/usage/events'));
    expect(new URLSearchParams(lastSearch).get('from')).toBe(String(month.from));
  });

  it('offers a retry when the usage by hour fails to load', async () => {
    api.on('GET', '/management/insights/rhythm', () => json({ error: 'records unavailable' }, 500));
    const client = createTestQueryClient();
    client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, retryDelay: 0 } });
    mount('/insights', client);
    // Three reads (two retries) must fail first; under a full suite that can outlast the default wait.
    const failure = await screen.findByText('Usage by hour could not be loaded', undefined, { timeout: 5000 });
    const frame = failure.closest('section') ?? document.body;

    api.on('GET', '/management/insights/rhythm', () => ({
      window: CUBE.window,
      cells: Array.from({ length: 168 }, (_, index) => ({ weekday: Math.floor(index / 24), hour: index % 24, requests: index === 9 ? 4 : 0, total_tokens: 0, cost_nanos: 0 })),
    }));
    fireEvent.click(within(frame as HTMLElement).getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(screen.queryByText('Usage by hour could not be loaded')).toBeNull());
  });

  it('opens the detail of a model and narrows the page to it from the drawer', async () => {
    mount('/insights');
    const models = await screen.findByTestId('insights-ranking-model');
    fireEvent.click(within(models).getAllByRole('button', { name: 'Open details' })[0]!);
    const drawer = await screen.findByTestId('insights-entity-drawer');
    expect(['call_point', 'model']).toContain(drawer.getAttribute('data-dimension'));
    // A model is read across the keys that called it and the providers that served it.
    expect(within(drawer).getByText('Design team')).toBeTruthy();
    expect(within(drawer).getByText('Cache read rate')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Filter to this' }));
    await waitFor(() => {
      const search = new URLSearchParams(lastSearch);
      expect([...search.getAll('call_point'), ...search.getAll('model')]).toEqual(['gpt-5']);
    });
  });

  it('offers no filter or request list for a value with a blank identity', async () => {
    // Records that named no model are one group in the ranking, with nothing a filter could hold.
    api.on('GET', '/management/insights/cube', () => ({ ...CUBE, dims: { ...CUBE.dims, call_points: ['gpt-5', ''], models: ['gpt-5', ''] } }));
    mount('/insights');
    const models = await screen.findByTestId('insights-ranking-model');
    const opens = within(models).getAllByRole('button', { name: 'Open details' });
    fireEvent.click(opens[opens.length - 1]!);
    const drawer = await screen.findByTestId('insights-entity-drawer');
    expect(drawer.getAttribute('data-dimension')).toMatch(/call_point|model/);
    expect((screen.getByRole('button', { name: 'Filter to this' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('button', { name: 'View requests ›' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('opens on the model summary sorted by tokens with multi-column header sort and model search on desktop and phone', async () => {
    const fastGpt = row(0, 0, 0, 30, 3000);
    fastGpt[9] = 1800; // 1800 output over 6000ms -> 300 t/s
    fastGpt[16] = 30 * 500; // 500ms avg TTFT
    fastGpt[17] = 30;
    fastGpt[18] = 12_500_000_000; // $12.50
    fastGpt[21] = 450_000; // 450 t/s peak
    const extraGpt = row(1, 1, 0, 5, 500);
    extraGpt[9] = 300; // 300 output over 1000ms -> combined 2100 / 7s = 300 t/s
    extraGpt[16] = 5 * 500;
    extraGpt[17] = 5;
    extraGpt[18] = 2_500_000_000; // $2.50 -> combined $15.00
    extraGpt[21] = 320_000; // lower than 450_000, so peak remains 450 t/s
    const slowSonnet = row(1, 0, 1, 10, 6000);
    slowSonnet[9] = 450; // 450 output over 9000ms -> 50.0 t/s, total tokens 6450 > gpt-5's 5600
    slowSonnet[15] = 10 * 900;
    slowSonnet[16] = 10 * 1200; // 1.20s avg TTFT
    slowSonnet[17] = 10;
    slowSonnet[18] = 25_000_000_000; // $25.00
    slowSonnet[21] = 85_400; // 85.4 t/s peak
    api.on('GET', '/management/insights/cube', () => ({ ...CUBE, rows: [fastGpt, slowSonnet, extraGpt] }));

    // Desktop defaults to Model summary with Tokens ahead of Requests and sorted by Tokens descending.
    const desktop = mount('/insights');
    const desktopPanel = await screen.findByTestId('insights-matrix');
    expect(within(desktopPanel).getByText('Model summary')).toBeTruthy();
    const headers = within(desktopPanel).getAllByRole('columnheader');
    expect(headers.map((th) => th.textContent)).toEqual([
      'Call model', 'Tokens', 'Requests', 'Cache hit rate', 'Cost', 'Avg TTFT', 'Avg TPS', 'Peak TPS',
    ]);
    expect(headers[1]!.getAttribute('aria-sort')).toBe('descending');
    expect(headers.filter((th) => th.hasAttribute('aria-sort'))).toHaveLength(1);
    for (const label of ['Call model', 'Tokens', 'Requests', 'Cache hit rate', 'Cost', 'Avg TTFT', 'Avg TPS', 'Peak TPS']) {
      expect(within(desktopPanel).getByRole('button', { name: label })).toBeTruthy();
    }
    const desktopOrder = () => within(desktopPanel).getAllByRole('row').slice(1)
      .map((tr) => tr.getAttribute('data-row-key'));
    // sonnet has more total tokens (6.45K vs 5.6K) despite fewer requests (10 vs 35).
    expect(desktopOrder()).toEqual(['sonnet', 'gpt-5']);
    expect(within(desktopPanel).queryByText('Reasoning share')).toBeNull();
    expect(within(desktopPanel).queryByText('Avg latency')).toBeNull();
    expect(within(desktopPanel).getByText('300 t/s')).toBeTruthy();
    expect(within(desktopPanel).getByText('50.0 t/s')).toBeTruthy();
    expect(within(desktopPanel).getByText('450 t/s')).toBeTruthy();
    expect(within(desktopPanel).getByText('85.4 t/s')).toBeTruthy();
    expect(within(desktopPanel).getByText('500ms')).toBeTruthy();
    expect(within(desktopPanel).getByText('1.20s')).toBeTruthy();
    expect(within(desktopPanel).getByText('$15.00')).toBeTruthy();
    expect(within(desktopPanel).getByText('$25.00')).toBeTruthy();
    expect(desktopPanel.querySelector('[data-slot="segmented-item"][data-tip="Chart"]')).toBeTruthy();

    // Clicking column headers re-sorts across numeric and text dimensions and moves aria-sort cleanly.
    fireEvent.click(within(desktopPanel).getByRole('button', { name: 'Tokens' }));
    expect(desktopOrder()).toEqual(['gpt-5', 'sonnet']);
    expect(within(desktopPanel).getAllByRole('columnheader')[1]!.getAttribute('aria-sort')).toBe('ascending');

    fireEvent.click(within(desktopPanel).getByRole('button', { name: 'Requests' }));
    expect(desktopOrder()).toEqual(['gpt-5', 'sonnet']);
    expect(within(desktopPanel).getAllByRole('columnheader')[2]!.getAttribute('aria-sort')).toBe('descending');
    expect(within(desktopPanel).getAllByRole('columnheader')[1]!.hasAttribute('aria-sort')).toBe(false);

    fireEvent.click(within(desktopPanel).getByRole('button', { name: 'Cost' }));
    expect(desktopOrder()).toEqual(['sonnet', 'gpt-5']);

    fireEvent.click(within(desktopPanel).getByRole('button', { name: 'Call model' }));
    expect(desktopOrder()).toEqual(['gpt-5', 'sonnet']);
    expect(within(desktopPanel).getAllByRole('columnheader')[0]!.getAttribute('aria-sort')).toBe('ascending');
    fireEvent.click(within(desktopPanel).getByRole('button', { name: 'Call model' }));
    expect(desktopOrder()).toEqual(['sonnet', 'gpt-5']);
    expect(within(desktopPanel).getAllByRole('columnheader')[0]!.getAttribute('aria-sort')).toBe('descending');
    expect(within(desktopPanel).getByRole('status').textContent).toBe('Sorted by Call model, descending');

    // In KeyTable (without a pinned default sort), a third header click restores default order and announces it.
    const keysPanel = screen.getByTestId('insights-keys');
    expect(within(keysPanel).getByRole('status').textContent).toBe('');
    const keyReqBtn = within(keysPanel).getByRole('button', { name: 'Requests' });
    fireEvent.click(keyReqBtn);
    expect(within(keysPanel).getByRole('status').textContent).toBe('Sorted by Requests, descending');
    fireEvent.click(keyReqBtn);
    expect(within(keysPanel).getByRole('status').textContent).toBe('Sorted by Requests, ascending');
    fireEvent.click(keyReqBtn);
    expect(within(keysPanel).getByRole('status').textContent).toBe('Default sort order restored');

    // Searching by model name narrows rows, shows filtered count and empty state, and clears cleanly.
    const searchInput = within(desktopPanel).getByRole('textbox', { name: 'Search models' });
    fireEvent.change(searchInput, { target: { value: 'gpt' } });
    expect(desktopOrder()).toEqual(['gpt-5']);
    expect(within(desktopPanel).getByText('1 / 2')).toBeTruthy();
    fireEvent.change(searchInput, { target: { value: 'nonexistent' } });
    expect(within(desktopPanel).getByText('No matching values')).toBeTruthy();
    fireEvent.change(searchInput, { target: { value: '' } });
    expect(desktopOrder()).toEqual(['sonnet', 'gpt-5']);

    // Toggling the page's Net token scope leaves the Model summary Tokens column on total tokens.
    expect(within(desktopPanel).getByText('5.6K')).toBeTruthy();
    fireEvent.click(within(screen.getByTestId('insights-token-scope')).getByText('Net'));
    await waitFor(() => expect(within(desktopPanel).getByText('5.6K')).toBeTruthy());
    desktop.unmount();

    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: query === '(max-width: 640px)', media: query, onchange: null, addListener() {}, removeListener() {},
      addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    }));
    try {
      mount('/insights');
      const panel = await screen.findByTestId('insights-matrix');
      const order = () => {
        const text = panel.textContent ?? '';
        return text.indexOf('sonnet') < text.indexOf('gpt-5') ? ['sonnet', 'gpt-5'] : ['gpt-5', 'sonnet'];
      };
      await waitFor(() => expect(order()).toEqual(['sonnet', 'gpt-5']));
      expect(within(panel).getByText('Model summary')).toBeTruthy();
      // A phone row reads one metric, the chosen one, beside its traffic and one figure that explains it.
      const phoneRow = (name: string) => within(within(panel).getByRole('button', { name }).closest<HTMLElement>('[data-testid="phone-row"]')!);
      expect(phoneRow('gpt-5').getByText('5.6K')).toBeTruthy();
      expect(phoneRow('gpt-5').getByText('35 requests')).toBeTruthy();
      expect(phoneRow('gpt-5').getByText('$15.00')).toBeTruthy();
      expect(within(panel).queryByText(/t\/s/)).toBeNull();
      expect(within(panel).queryByText('Reasoning')).toBeNull();
      expect(within(panel).queryByText('Avg latency')).toBeNull();
      const viewOption = (name: string) => panel.querySelector<HTMLElement>(`[data-slot="segmented-item"][data-tip="${name}"]`);
      expect(viewOption('Chart')).toBeNull();

      // Sorting by Requests puts gpt-5 (35) ahead of sonnet (10).
      await openSelect(within(panel).getByRole('combobox', { name: 'Sort by' }));
      fireEvent.click(await screen.findByRole('option', { name: 'Requests' }));
      await waitFor(() => expect(order()).toEqual(['gpt-5', 'sonnet']));

      // Sorting by Cost puts sonnet ($25.00) ahead of gpt-5 ($15.00).
      await openSelect(within(panel).getByRole('combobox', { name: 'Sort by' }));
      fireEvent.click(await screen.findByRole('option', { name: 'Cost' }));
      await waitFor(() => expect(order()).toEqual(['sonnet', 'gpt-5']));

      // Sorting by Peak TPS puts the higher-peak model first; reversing puts the slower one first.
      await openSelect(within(panel).getByRole('combobox', { name: 'Sort by' }));
      fireEvent.click(await screen.findByRole('option', { name: 'Peak TPS' }));
      await waitFor(() => expect(order()).toEqual(['gpt-5', 'sonnet']));
      expect(phoneRow('gpt-5').getByText('450 t/s')).toBeTruthy();
      expect(phoneRow('gpt-5').getByText('TTFT 500ms')).toBeTruthy();
      expect(within(panel).queryByText('$15.00')).toBeNull();
      fireEvent.click(within(panel).getByRole('button', { name: 'Sort ascending' }));
      await waitFor(() => expect(order()).toEqual(['sonnet', 'gpt-5']));
      expect(within(panel).getByRole('button', { name: 'Sort descending' })).toBeTruthy();

      // Searching on phone narrows the cards and clears back to both models.
      const phoneSearch = within(panel).getByRole('textbox', { name: 'Search models' });
      fireEvent.change(phoneSearch, { target: { value: 'sonnet' } });
      await waitFor(() => expect(within(panel).queryByRole('button', { name: 'gpt-5' })).toBeNull());
      expect(within(panel).getByRole('button', { name: 'sonnet' })).toBeTruthy();
      fireEvent.change(phoneSearch, { target: { value: '' } });
      await waitFor(() => expect(within(panel).getByRole('button', { name: 'gpt-5' })).toBeTruthy());

      fireEvent.click(viewOption('Table')!);
      await waitFor(() => expect(within(panel).queryByRole('combobox', { name: 'Sort by' })).toBeNull());
      expect(within(panel).getByText('Key usage mix')).toBeTruthy();
      expect(within(panel).getByText('Tokens')).toBeTruthy();
      fireEvent.click(viewOption('Model summary')!);
      await waitFor(() => expect(within(panel).getByRole('combobox', { name: 'Sort by' })).toBeTruthy());
      expect(within(panel).getByText('Model summary')).toBeTruthy();

      // Tapping a model card opens its detail drawer, which holds the metrics the row leaves out.
      fireEvent.click(within(panel).getByRole('button', { name: 'sonnet' }));
      const drawer = await screen.findByTestId('insights-entity-drawer');
      expect(within(drawer).getByText('50.0 t/s')).toBeTruthy();
      expect(within(drawer).getByText('85.4 t/s')).toBeTruthy();
      expect(within(drawer).getByText('Design team')).toBeTruthy();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('keeps the page frame and displays error details when the cube fails to load', async () => {
    api.on('GET', '/management/insights/cube', () => json({ error: 'hour buckets cover at most 14 days' }, 400));
    mount();
    expect(await screen.findByText('Insights could not be loaded')).toBeTruthy();
    expect(screen.getByText(/hour buckets cover at most 14 days/)).toBeTruthy();
  });

  it('waits for the cube before fetching rhythm and clients when a provider filter is active', async () => {
    const cube = api.hold('GET', '/management/insights/cube');
    mount('/insights?provider=codex');
    await cube.arrived;
    expect(api.requests.filter((request) => request.path === '/management/insights/rhythm')).toHaveLength(0);
    expect(api.requests.filter((request) => request.path === '/management/insights/clients')).toHaveLength(0);

    cube.release(CUBE);
    await waitFor(() => expect(api.requests.filter((request) => request.path === '/management/insights/rhythm')).toHaveLength(1));
    await waitFor(() => expect(api.requests.filter((request) => request.path === '/management/insights/clients')).toHaveLength(1));
    const rhythm = api.requests.find((request) => request.path === '/management/insights/rhythm');
    const clients = api.requests.find((request) => request.path === '/management/insights/clients');
    expect(rhythm?.query.getAll('auth_index')).toEqual(['c1']);
    expect(clients?.query.getAll('auth_index')).toEqual(['c1']);
  });

  it('ranks clients over every credential of a connection while one client narrows the cube', async () => {
    // The connection served by c1 and c2; the chosen client only ever used c1.
    const c2Row = row(1, 1, 1, 4, 400);
    c2Row[5] = 1;
    const allClients: InsightsCubeResponse = {
      ...CUBE,
      dims: { ...CUBE.dims, credentials: [{ auth_index: 'c1', auth_type: 'oauth' }, { auth_index: 'c2', auth_type: 'oauth' }] },
      rows: [...CUBE.rows, c2Row],
    };
    api.on('GET', '/management/insights/cube', (request) => (request.query.has('client_agent') ? CUBE : allClients));
    mount('/insights?provider=codex&client=claude-code');
    await waitFor(() => expect(api.requests.some((request) => request.path === '/management/insights/clients')).toBe(true));
    const rhythm = await waitFor(() => {
      const found = api.requests.find((request) => request.path === '/management/insights/rhythm');
      expect(found).toBeTruthy();
      return found!;
    });
    const clients = api.requests.filter((request) => request.path === '/management/insights/clients');
    expect(rhythm.query.getAll('auth_index')).toEqual(['c1']);
    expect(rhythm.query.getAll('client_agent')).toEqual(['claude-code']);
    expect(clients.map((request) => request.query.getAll('auth_index'))).toEqual([['c1', 'c2']]);
    expect(clients[0]!.query.has('client_agent')).toBe(false);
    // A client's request list reads like its ranking row: every credential of the connection.
    const panel = await screen.findByTestId('insights-ranking-client');
    await waitFor(() => expect(within(panel).getByText('Claude Code')).toBeTruthy());
    const viewRequests = within(within(panel).getAllByRole('listitem')[1]!).getByRole('button', { name: 'View requests' });
    await waitFor(() => expect((viewRequests as HTMLButtonElement).disabled).toBe(false));
    fireEvent.click(viewRequests);
    await waitFor(() => expect(lastPath).toBe('/usage/events'));
    expect(new URLSearchParams(lastSearch).getAll('auth_index')).toEqual(['c1', 'c2']);
  });

  it('traces traffic flow nodes with shared Base UI tooltips, Escape dismissal, and node/ribbon click filtering', async () => {
    mount('/insights');
    const flowChart = await screen.findByTestId('insights-flow-chart', undefined, { timeout: 5000 });
    const modelButton = within(flowChart).getByRole('button', { name: /^sonnet(?!.*→)/ });

    // Focusing a node opens the shared portaled Base UI tooltip readout; Escape dismisses it.
    fireEvent.focus(modelButton);
    const tooltip = await screen.findByRole('tooltip');
    expect(within(tooltip).getByText('Total')).toBeTruthy();

    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('tooltip')).toBeNull());

    // Clicking a node narrows the URL filter and marks the node pressed immediately.
    fireEvent.click(modelButton);
    await waitFor(() => expect(new URLSearchParams(lastSearch).getAll('call_point')).toEqual(['sonnet']));
    expect(modelButton.getAttribute('aria-pressed')).toBe('true');
    expect(modelButton.getAttribute('data-selected')).toBe('true');

    // Clicking the same node again toggles the filter back off cleanly.
    fireEvent.click(modelButton);
    await waitFor(() => expect(new URLSearchParams(lastSearch).getAll('call_point')).toEqual([]));
    expect(modelButton.getAttribute('aria-pressed')).toBe('false');

    // Clicking a stage-1 ribbon between two multi-node columns narrows to both endpoints; clicking again clears both.
    const stage1Ribbon = flowChart.querySelector<SVGPathElement>('[data-ribbon="true"][data-ribbon-key="0:hmac:a->1:sonnet"]');
    expect(stage1Ribbon).toBeTruthy();
    expect(stage1Ribbon?.getAttribute('role')).toBe('button');
    expect(stage1Ribbon?.getAttribute('tabindex')).toBe('0');
    expect(stage1Ribbon?.getAttribute('aria-label')).toContain('sonnet');
    fireEvent.click(stage1Ribbon!);
    await waitFor(() => {
      const params = new URLSearchParams(lastSearch);
      expect(params.getAll('key')).toEqual(['hmac:a']);
      expect(params.getAll('call_point')).toEqual(['sonnet']);
    });
    expect(stage1Ribbon?.getAttribute('aria-pressed')).toBe('true');
    fireEvent.click(stage1Ribbon!);
    await waitFor(() => {
      const params = new URLSearchParams(lastSearch);
      expect(params.getAll('key')).toEqual([]);
      expect(params.getAll('call_point')).toEqual([]);
    });

    // Keyboard users can focus and activate a ribbon with Enter/Space to replace or clear the pair filter.
    fireEvent.keyDown(document, { key: 'Tab' });
    fireEvent.focus(stage1Ribbon!);
    expect(await screen.findByRole('tooltip')).toBeTruthy();
    fireEvent.keyDown(stage1Ribbon!, { key: 'Enter' });
    await waitFor(() => {
      const params = new URLSearchParams(lastSearch);
      expect(params.getAll('key')).toEqual(['hmac:a']);
      expect(params.getAll('call_point')).toEqual(['sonnet']);
    });
    fireEvent.keyDown(stage1Ribbon!, { key: ' ' });
    await waitFor(() => {
      const params = new URLSearchParams(lastSearch);
      expect(params.getAll('key')).toEqual([]);
      expect(params.getAll('call_point')).toEqual([]);
    });
    fireEvent.blur(stage1Ribbon!);

    // Touch tap toggles the filter without leaving a focus-driven highlight or tooltip behind.
    fireEvent.pointerDown(modelButton, { pointerType: 'touch' });
    fireEvent.focus(modelButton);
    fireEvent.pointerUp(modelButton, { pointerType: 'touch' });
    fireEvent.click(modelButton);
    await waitFor(() => expect(new URLSearchParams(lastSearch).getAll('call_point')).toEqual(['sonnet']));
    expect(screen.queryByRole('tooltip')).toBeNull();
    fireEvent.pointerDown(modelButton, { pointerType: 'touch' });
    fireEvent.pointerUp(modelButton, { pointerType: 'touch' });
    fireEvent.click(modelButton);
    await waitFor(() => expect(new URLSearchParams(lastSearch).getAll('call_point')).toEqual([]));
    expect(modelButton.getAttribute('data-state')).toBe('rest');
  });
});

describe('insights rhythm token scope', () => {
  const week = { ...CUBE.window, from: 0, to: 7 * 86_400_000 - 1 };
  // Monday 09:00 sent 400 tokens, all of them cache; Monday 10:00 sent 60, 50 of them net.
  const cells = (hasNet: boolean): InsightsRhythmCell[] => Array.from({ length: 168 }, (_, index) => {
    const total = index === 33 ? 400 : index === 34 ? 60 : 0;
    const net = index === 34 ? 50 : 0;
    return { weekday: Math.floor(index / 24), hour: index % 24, requests: total > 0 ? 1 : 0, total_tokens: total, cost_nanos: 0, ...(hasNet ? { net_tokens: net } : {}) };
  });
  const tips = (data: InsightsRhythmResponse) => {
    renderWithOmc(<ThemeProvider><RhythmGrid data={data} measure="tokens" tokenScope="net" isLoading={false} isUncaptured={false} /></ThemeProvider>);
    fireEvent.click(within(screen.getByTestId('insights-rhythm')).getByText('By weekday'));
    return screen.getAllByRole('gridcell').map((cell) => cell.getAttribute('data-tip') ?? '');
  };

  it('reads a zero net column as zero, under the net label', () => {
    const read = tips({ window: week, cells: cells(true) });
    expect(read.every((tip) => tip.includes('Net tokens: '))).toBe(true);
    expect(read.some((tip) => /Net tokens: 50$/.test(tip))).toBe(true);
    expect(read.some((tip) => /: 400$/.test(tip))).toBe(false);
  });

  it('reads every token, labelled so, when the reply has no net column', () => {
    const read = tips({ window: week, cells: cells(false) });
    expect(read.some((tip) => tip.includes('Net tokens'))).toBe(false);
    expect(read.some((tip) => /\nTokens: 400$/.test(tip))).toBe(true);
  });
});

describe('unused subscription quota', () => {
  const reset = Date.parse('2026-10-10T08:00:00Z');
  const week = 168 * 3_600_000;
  const completed: QuotaCycleLedgerEntry = {
    from_ms: reset - week, reset_at_ms: reset, is_current: false, period_hours: 168, used_percent: 40, unused_percent: 60,
    sample_count: 8, last_observed_at_ms: reset, confidence: 'high',
    usage: { from_ms: reset - week, to_ms: reset, requests: 40, priced_requests: 40, tokens: 1000, cost_nanos: 2e9 },
    wasted: { requests: 60, tokens: 1500, cost_nanos: 3e9 },
  };
  const current = { ...completed, from_ms: reset, reset_at_ms: reset + week, is_current: true, wasted: undefined };
  const item: QuotaLedgerFleetItem = {
    auth_index: 'c1', provider: 'codex', display_name: 'First seat', window_id: 'weekly', window_kind: 'weekly', window_scope: 'standard',
    current, latest_completed: completed,
    history_summary: { completed_cycles: 1, estimable_cycles: 1, total_used_requests: 40, total_used_tokens: 1000 },
  };
  const items = [item,
    { ...item, auth_index: 'c10', display_name: 'Second seat', latest_completed: { ...completed, wasted: { ...completed.wasted!, cost_nanos: 6e9 } } },
    { ...item, window_kind: 'five_hour', window_id: 'short', display_name: 'Short window', provider: 'codex-alt', auth_index: 'c3' },
    { ...item, display_name: 'New seat', auth_index: 'c4', latest_completed: undefined },
    { ...item, display_name: 'Partial seat', auth_index: 'c5', latest_completed: { ...completed, usage: { ...completed.usage, priced_requests: 20 } } },
  ];
  beforeEach(() => {
    api.on('GET', '/management/quota/ledger', () => ({ items, retained_cycle_limit: 24, as_of_ms: reset, summary: { total_windows: items.length } }));
  });

  it('starts on weekly, ranks completed values, discloses exceptions and opens the exact completed cycle', async () => {
    api.on('GET', '/management/quota/c1/capacity', () => ({ window_id: 'weekly', current: null, previous: null, cycles: [current, completed] }));
    api.on('GET', '/management/quota/c10/capacity', () => ({ window_id: 'weekly', current: null, previous: null, cycles: [items[1].latest_completed] }));
    mount();
    const panel = await screen.findByTestId('insights-unused-quota');
    const read = within(panel);
    const ranked = read.getAllByRole('button', { name: /seat/i });
    expect(ranked).toHaveLength(2);
    expect(ranked[0].textContent).toContain('Second seat');
    expect(ranked[1].textContent).toContain('First seat');
    expect(read.queryByText('New seat')).toBeNull();
    fireEvent.click(read.getByRole('button', { name: 'Other windows (2)' }));
    expect(read.getByText('No completed cycle yet')).toBeTruthy();
    expect(read.getByText('50% of requests priced')).toBeTruthy();
    fireEvent.click(read.getByRole('radio', { name: '5 hours' }));
    expect(read.getByText('Short window')).toBeTruthy();
    expect(read.queryByText('First seat')).toBeNull();
    fireEvent.click(read.getByRole('radio', { name: 'Weekly' }));
    fireEvent.click(read.getByRole('button', { name: /First seat/ }));
    const drawer = await screen.findByTestId('quota-ledger-drawer');
    expect(await within(drawer).findByText('Completed')).toBeTruthy();
    expect(drawer.querySelector('[data-cycle-reset]')?.getAttribute('data-cycle-reset')).toBe(String(reset));
    expect(api.requests.find((r) => r.path === '/management/quota/c1/capacity')?.query.get('window')).toBe('weekly');
    fireEvent.click(within(drawer).getByTestId('drawer-previous'));
    expect(await within(drawer).findByText('Second seat')).toBeTruthy();
    await waitFor(() => expect(drawer.textContent).toContain('$6.00'));
  });

  it('matches provider and credential by exact identity, retaining cached values when the read fails', async () => {
    const client = createTestQueryClient();
    mount('/insights?provider=codex&credential=c1', client);
    const panel = await screen.findByTestId('insights-unused-quota');
    expect(within(panel).getByText('First seat')).toBeTruthy();
    expect(within(panel).queryByText('Second seat')).toBeNull();
    expect(within(panel).queryByRole('radio', { name: '5 hours' })).toBeNull();
    api.on('GET', '/management/quota/ledger', () => json({ error: 'refresh failed' }, 500));
    await client.invalidateQueries({ queryKey: ['management-quota-ledger'] });
    expect(await within(panel).findByText('Could not load quota values')).toBeTruthy();
    expect(within(panel).getByText('First seat')).toBeTruthy();
  });

  it('limits the ranking until expanded and returns to the bounded list', async () => {
    const many = Array.from({ length: 10 }, (_, i) => ({ ...item, auth_index: `seat-${i}`, display_name: `Seat ${i}` }));
    api.on('GET', '/management/quota/ledger', () => ({ items: many, summary: { total_windows: many.length } }));
    mount();
    const read = within(await screen.findByTestId('insights-unused-quota'));
    const rows = () => read.getAllByRole('button', { name: /Seat [0-9]/ });
    expect(rows()).toHaveLength(8);
    fireEvent.click(read.getByRole('button', { name: 'All 10' }));
    expect(rows()).toHaveLength(10);
    fireEvent.click(read.getByRole('button', { name: 'Show less' }));
    expect(rows()).toHaveLength(8);
  });
});
