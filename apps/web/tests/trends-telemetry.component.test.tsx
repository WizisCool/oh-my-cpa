import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { Route, Routes, useLocation } from 'react-router-dom';
import { installOmcApi, type OmcApi } from './support/omcApi';
import { createTestQueryClient, openSelect, renderWithOmc, preferReducedMotionForTest } from './support/render';
import { TrendsPage } from '../src/features/trends/TrendsPage';
import { sharedResizeObserverHub } from '../src/shared/performance/resizeObserverHub';
import { preloadTrendsCharts } from '../src/shared/charts/lazyCharts';
import { sharedFrameScheduler } from '../src/shared/performance/frameScheduler';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import type {
  TrendsQuotaResponse,
  TrendsQuotaWindow,
  TrendsTelemetryBucket,
  TrendsTelemetryResponse,
  TrendsUsageResponse,
} from '../src/shared/types/trends';

const HOUR = 3_600_000;
const NOW = 2 * HOUR;
const WINDOW = { preset: '7d', from: 0, to: 3 * HOUR - 1, open_end: true, bucket: 'hour' as const, timezone: 'UTC', widened: false };

function quotaWindow(id: string, patch: Partial<TrendsQuotaWindow> = {}): TrendsQuotaWindow {
  return {
    window_id: id, label: id === '5h' ? '5-hour' : 'Weekly', period_hours: id === '5h' ? 5 : 168,
    cycle_start_ms: 0, cycle_reset_ms: 5 * HOUR, used_percent: 60, remaining_percent: 40,
    status: 'projected_exhaust', projected_exhaust_at_ms: 3 * HOUR, projected_end_percent: 100, burn_rate_per_hour: 30,
    current_requests: 30, current_net_tokens: 9000, current_total_tokens: 12000, current_cost_nanos: 0,
    buckets: [
      { start_ms: 0, end_ms: HOUR, used_percent: 25, delta_percent: 25, requests: 10, net_tokens: 3000, total_tokens: 4000, is_forecast: false },
      { start_ms: HOUR, end_ms: 2 * HOUR, used_percent: 60, delta_percent: 35, requests: 20, net_tokens: 6000, total_tokens: 8000, is_forecast: false },
      { start_ms: 2 * HOUR, end_ms: 5 * HOUR, used_percent: 100, delta_percent: 40, requests: 0, net_tokens: 0, total_tokens: 0, is_forecast: true },
    ],
    cycles: [],
    ...patch,
  };
}

const QUOTA: TrendsQuotaResponse = {
  as_of_ms: NOW,
  summary: { active_credentials: 1, observable_windows: 2, healthy_windows: 1, limit_reached_windows: 0, projected_exhaust_windows: 1, underutilized_windows: 0 },
  items: [{
    auth_index: 'c1', provider: 'codex', display_name: 'Team Codex', account_label: 'te…@x.com', status: 'active', observed_at_ms: NOW,
    // The weekly window burns slowly: its exhaustion instant falls after the reset, so it is no warning.
    windows: [quotaWindow('5h'), quotaWindow('weekly', { used_percent: 12, status: 'normal', projected_exhaust_at_ms: 8 * HOUR, projected_end_percent: 30 })],
  }],
};

function usageBucket(start: number, net: number, cum: number) {
  return {
    start_ms: start, requests: 5, net_tokens: net, total_tokens: net * 2, cost_nanos: 0, cum_net_tokens: cum, cum_total_tokens: cum * 2,
    cum_requests: 5, cum_cost_nanos: 0, compare_cum_net_tokens: cum / 2, prompt_tokens: net, completion_tokens: 0, reasoning_tokens: 0,
    cache_read_tokens: 0, cache_rate: 50, reasoning_share: 20,
  };
}

const USAGE: TrendsUsageResponse = {
  window: WINDOW,
  compare_window: { from: -3 * HOUR, to: -1 },
  group_by: 'call_point',
  totals: {
    requests: 15, failures: 1, net_tokens: 4500, total_tokens: 9000, cost_nanos: 0, prompt_tokens: 4500, completion_tokens: 0,
    reasoning_tokens: 0, cache_read_tokens: 4500, cache_creation_tokens: 0, cache_rate: 50, reasoning_share: null, priced_requests: 0, costed_requests: 0,
  },
  compare_totals: { requests: 10, net_tokens: 3000, total_tokens: 6000, cost_nanos: 0, baseline_requests: 12, baseline_net_tokens: 3600, baseline_total_tokens: 6000, baseline_cost_nanos: 0 },
  buckets: [usageBucket(0, 1000, 1000), usageBucket(HOUR, 1500, 2500), usageBucket(2 * HOUR, 2000, 4500)],
  series: [{ id: 'sonnet', label: 'sonnet', folded: false, requests: 15, net_tokens: 4500, total_tokens: 9000, cost_nanos: 0, buckets: [] }],
  movers: {
    metric: 'net_tokens',
    risers: [{
      id: 'sonnet', label: 'sonnet', net_tokens: 4500, requests: 15, baseline_net_tokens: 3000, baseline_requests: 10,
      delta_net_tokens: 1500, delta_requests: 5, delta_percent: 50, z_score: 2.4, status: 'rising',
    }],
    fallers: [],
  },
  coverage: { fact_requests: 15, detail_requests: 15 },
};

function telemetryBucket(start: number, patch: Partial<TrendsTelemetryBucket> = {}): TrendsTelemetryBucket {
  return {
    start_ms: start, total_requests: 5, success_requests: 5, failed_requests: 0, rate_limited_429: 0, upstream_5xx: 0,
    stream_truncated: 0, force_cooldown: 0, other_failures: 0, model_substituted: 0, tps_mean: 40, tps_p50: 40, tps_samples: 5,
    ttft_p50_ms: 700, ttft_p95_ms: 1400, ttft_samples: 5, latency_p50_ms: 3000, latency_p95_ms: 6000, latency_samples: 5, ...patch,
  };
}

const TELEMETRY: TrendsTelemetryResponse = {
  window: WINDOW,
  tps_mode: 'exclude_ttft',
  group_by: 'call_point',
  summary: { ...telemetryBucket(0), total_requests: 20, success_requests: 18, failed_requests: 2, rate_limited_429: 1, upstream_5xx: 1, model_substituted: 3, tps_p50: 42.3 },
  buckets: [telemetryBucket(0), telemetryBucket(HOUR, { rate_limited_429: 1, model_substituted: 3 }), telemetryBucket(2 * HOUR, { upstream_5xx: 1 })],
  series: [{ ...telemetryBucket(0), id: 'sonnet', label: 'sonnet', buckets: [telemetryBucket(0)] }],
  scatter: [],
  substitution_pairs: [{ requested_model: 'gpt-5', served_model: 'gpt-5-mini', provider: 'codex', count: 3 }],
  coverage: { fact_requests: 20, retained_requests: 12, retention_start_ms: HOUR, is_truncated_by_retention: true },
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

function mount(route = '/trends') {
  const client = createTestQueryClient();
  client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, retryDelay: 0 } });
  const result = renderWithOmc(
    <Routes>
      <Route path="/trends" element={<ThemeProvider><TrendsPage /><LocationProbe /></ThemeProvider>} />
      <Route path="/usage/events" element={<LocationProbe />} />
      <Route path="/oauth-management" element={<LocationProbe />} />
    </Routes>,
    { route, client },
  );
  return { ...result, client };
}

beforeAll(async () => { await preloadTrendsCharts(); });

beforeEach(() => {
  preferReducedMotionForTest();
  // Assert panel behavior, not how many real animation frames it takes to mount.
  vi.spyOn(sharedFrameScheduler, 'schedule').mockImplementation((_priority, mountPanel) => {
    mountPanel();
    return () => {};
  });
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
  api = installOmcApi();
  api.on('GET', '/management/trends/quota', () => QUOTA);
  api.on('GET', '/management/trends/usage', () => USAGE);
  api.on('GET', '/management/trends/telemetry', () => TELEMETRY);
});

describe('trends telemetry & failure attribution', () => {
  it('attributes failures by model/provider/credential, narrows to a clicked bucket, and inspects upstream error details in a drawer', async () => {
    const windowFailureGroups = [
      {
        model: 'gpt-5',
        provider: 'codex',
        auth_index: 'c1',
        total_requests: 10,
        model_total_requests: 12,
        provider_total_requests: 15,
        credential_total_requests: 10,
        failed_requests: 1,
        rate_limited_429: 1,
        upstream_5xx: 0,
        stream_truncated: 0,
        force_cooldown: 0,
        other_failures: 0,
        status_codes: [{ code: 429, count: 1 }],
        last_failed_at_ms: HOUR + 120_000,
      },
      {
        model: 'claude-sonnet',
        provider: 'anthropic',
        auth_index: 'c2',
        total_requests: 5,
        model_total_requests: 8,
        provider_total_requests: 5,
        credential_total_requests: 5,
        failed_requests: 1,
        rate_limited_429: 0,
        upstream_5xx: 1,
        stream_truncated: 0,
        force_cooldown: 0,
        other_failures: 0,
        status_codes: [{ code: 503, count: 1 }],
        last_failed_at_ms: 2 * HOUR + 60_000,
      },
    ];

    api.on('GET', '/management/trends/telemetry', (request) => {
      // Clicking the 01:00–02:00 cell sends a bounded slice query with top=1.
      if (request.query.get('top') === '1' && request.query.get('from') === String(HOUR)) {
        return {
          ...TELEMETRY,
          failure_groups: [windowFailureGroups[0]!],
          substitution_pairs: [],
        };
      }
      return {
        ...TELEMETRY,
        failure_groups: windowFailureGroups,
      };
    });
    api.on('GET', '/usage/events', () => ({
      window: { from: HOUR, to: 2 * HOUR - 1 },
      items: [
        {
          id: 901,
          event_key: 'ev-901',
          request_id: 'req-429-01',
          timestamp_ms: HOUR + 120_000,
          provider: 'codex',
          auth_index: 'c1',
          model: 'gpt-5',
          failed: true,
          fail_status_code: 429,
          generate: true,
          latency_ms: 420,
          tokens: { input: 0, output: 0, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 0 },
          has_request_log: false,
        },
      ],
      has_more: false,
      limit: 20,
    }));
    api.on('GET', '/usage/events/901', () => ({
      event: {
        id: 901,
        event_key: 'ev-901',
        request_id: 'req-429-01',
        timestamp_ms: HOUR + 120_000,
        provider: 'codex',
        auth_index: 'c1',
        model: 'gpt-5',
        failed: true,
        fail_status_code: 429,
        fail_code: 'force_cooldown',
        fail_body: '{"error":"quota rate limit exceeded"}',
        generate: true,
        latency_ms: 420,
        tokens: { input: 0, output: 0, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 0 },
        has_request_log: false,
      },
      related_errors: [],
      partial_errors: ['related_errors'],
    }));

    mount();
    const attribution = await screen.findByTestId('trends-failure-attribution', {}, { timeout: 5000 });
    expect(within(attribution).getAllByTestId('trends-failure-row')).toHaveLength(2);
    expect(within(attribution).getByRole('columnheader', { name: 'Model' })).toBeTruthy();
    expect(within(attribution).getByRole('columnheader', { name: 'Provider' })).toBeTruthy();
    expect(within(attribution).getByRole('columnheader', { name: 'Causes' })).toBeTruthy();
    expect(within(attribution).getByRole('columnheader', { name: 'Failures' })).toBeTruthy();
    expect(within(attribution).getByRole('columnheader', { name: 'Failure rate' })).toBeTruthy();
    // Failures and failure rate sit in separate table cells so digits align independently across rows.
    const modelRowCells = within(within(attribution).getAllByTestId('trends-failure-row')[0]!).getAllByRole('cell');
    expect(modelRowCells).toHaveLength(6);
    expect(modelRowCells[3]!.textContent).toBe('1');
    expect(modelRowCells[4]!.textContent).toBe('12.5%');
    expect(within(attribution).getByText('gpt-5')).toBeTruthy();
    expect(within(attribution).getByText('claude-sonnet')).toBeTruthy();

    // Switch breakdown dimension to Credential without extra network calls.
    const stability = screen.getByTestId('trends-stability');
    fireEvent.click(within(stability).getByRole('radio', { name: 'Credential' }));
    expect(within(attribution).getByRole('columnheader', { name: 'Credential' })).toBeTruthy();
    expect(within(attribution).getByRole('columnheader', { name: 'Provider & model' })).toBeTruthy();
    expect(within(attribution).getByText('c1')).toBeTruthy();
    expect(within(attribution).getByText('c2')).toBeTruthy();

    // Click the non-zero 01:00 cell in the 429 lane to focus that slice.
    const lane429 = screen.getByTestId('trends-lane-rate_limited_429');
    const laneCells = within(lane429.querySelector('[role="group"]') as HTMLElement).getAllByRole('button');
    fireEvent.click(laneCells[1]!);

    const scopeBar = await screen.findByTestId('trends-stability-scope');
    expect(within(scopeBar).getByText('01-01 01:00')).toBeTruthy();
    await waitFor(() => {
      expect(within(screen.getByTestId('trends-failure-attribution')).getAllByTestId('trends-failure-row')).toHaveLength(1);
    });

    // Open the in-place investigation drawer for the focused credential row.
    fireEvent.click(within(screen.getByTestId('trends-failure-attribution')).getByTestId('trends-failure-inspect'));
    const drawer = await screen.findByTestId('trends-stability-drawer');
    const eventList = await within(drawer).findByTestId('trends-stability-event-list');
    const usageEventsReq = api.requests.find((req) => req.path === '/usage/events');
    expect(usageEventsReq?.query.get('result')).toBe('failed');
    expect(usageEventsReq?.query.get('failure')).toBe('rate_limited_429');
    expect(usageEventsReq?.query.get('auth_index')).toBe('c1');
    expect(usageEventsReq?.query.get('from')).toBe(String(HOUR));
    expect(usageEventsReq?.query.get('to')).toBe(String(2 * HOUR - 1));

    // Expanding the failed request lazy-loads /usage/events/901 and renders the upstream error body
    // plus a warning notice when related_errors correlation partially failed.
    const details = eventList.querySelector('details') as HTMLDetailsElement;
    details.open = true;
    fireEvent(details, new Event('toggle'));
    expect(await within(drawer).findByText('{"error":"quota rate limit exceeded"}')).toBeTruthy();
    expect(within(drawer).getByTestId('trends-stability-related-partial')).toBeTruthy();

    // Footer CTA opens Request records with the exact narrowed scope.
    fireEvent.click(within(drawer).getByTestId('trends-stability-open-events'));
    await waitFor(() => expect(lastPath).toBe('/usage/events'));
    const navParams = new URLSearchParams(lastSearch);
    expect(navParams.get('result')).toBe('failed');
    expect(navParams.get('failure')).toBe('rate_limited_429');
    expect(navParams.get('auth_index')).toBe('c1');
    expect(navParams.get('from')).toBe(String(HOUR));
    expect(navParams.get('to')).toBe(String(2 * HOUR - 1));
  });

  it('hides stale whole-window rows while a slice is pending, preserves focus across open-ended live polls, and keeps drawer scope atomic', async () => {
    const wholeGroups = [
      {
        model: 'gpt-5',
        provider: 'codex',
        auth_index: 'c1',
        total_requests: 10,
        model_total_requests: 10,
        provider_total_requests: 10,
        credential_total_requests: 10,
        failed_requests: 1,
        rate_limited_429: 1,
        upstream_5xx: 0,
        stream_truncated: 0,
        force_cooldown: 0,
        other_failures: 0,
        status_codes: [{ code: 429, count: 1 }],
        last_failed_at_ms: HOUR + 120_000,
      },
      {
        model: 'afternoon-only-model',
        provider: 'anthropic',
        auth_index: 'c2',
        total_requests: 5,
        model_total_requests: 5,
        provider_total_requests: 5,
        credential_total_requests: 5,
        failed_requests: 1,
        rate_limited_429: 1,
        upstream_5xx: 0,
        stream_truncated: 0,
        force_cooldown: 0,
        other_failures: 0,
        status_codes: [{ code: 429, count: 1 }],
        last_failed_at_ms: 2 * HOUR + 60_000,
      },
    ];
    let pollShiftMs = 0;
    const liveTelemetry = () => ({
      ...TELEMETRY,
      window: { ...WINDOW, from: WINDOW.from + pollShiftMs, to: WINDOW.to + pollShiftMs, open_end: true },
      failure_groups: wholeGroups,
    });
    api.on('GET', '/management/trends/telemetry', (request) => {
      if (request.query.get('top') === '1') {
        return { ...liveTelemetry(), failure_groups: [wholeGroups[0]!], substitution_pairs: [] };
      }
      return liveTelemetry();
    });
    api.on('GET', '/usage/events', () => ({ window: { from: HOUR, to: 2 * HOUR - 1 }, items: [], has_more: false, limit: 20 }));

    const { client } = mount();
    const initialList = await screen.findByTestId('trends-failure-attribution', {}, { timeout: 5000 });
    expect(within(initialList).getByText('afternoon-only-model')).toBeTruthy();

    // Hold the slice telemetry response: whole-window afternoon-only-model must NOT show for the morning cell.
    const heldSlice = api.hold('GET', '/management/trends/telemetry');
    const lane429 = screen.getByTestId('trends-lane-rate_limited_429');
    const cells = within(lane429.querySelector('[role="group"]') as HTMLElement).getAllByRole('button');
    fireEvent.click(cells[1]!);

    await heldSlice.arrived;
    expect(screen.getByTestId('trends-stability-slice-loading')).toBeTruthy();
    expect(screen.queryByTestId('trends-failure-attribution')).toBeNull();
    expect((screen.getByTestId('trends-stability-inspect-scope') as HTMLButtonElement).disabled).toBe(true);

    // Release slice response: only gpt-5 renders.
    heldSlice.release({ ...liveTelemetry(), failure_groups: [wholeGroups[0]!], substitution_pairs: [] });
    const sliceList = await screen.findByTestId('trends-failure-attribution');
    expect(within(sliceList).getByText('gpt-5')).toBeTruthy();
    expect(within(sliceList).queryByText('afternoon-only-model')).toBeNull();

    // Open the drawer, then trigger a live poll that advances open-ended from/to: focus persists
    // and the drawer remains locked to the clicked cell scope without mixing whole-window groups.
    fireEvent.click(screen.getByTestId('trends-stability-inspect-scope'));
    const drawer = await screen.findByTestId('trends-stability-drawer');
    expect(within(drawer).getByText('01-01 01:00')).toBeTruthy();

    pollShiftMs = 60_000;
    await act(async () => {
      await client.invalidateQueries({ queryKey: ['trends-telemetry'] });
    });
    await waitFor(() => expect(screen.getByTestId('trends-stability-scope')).toBeTruthy());
    expect(within(screen.getByTestId('trends-stability-scope')).getByText('01-01 01:00')).toBeTruthy();
    expect(within(drawer).queryByText('afternoon-only-model')).toBeNull();
  });

  it('disables Trends filter actions in demo mode, fetches all cell events for demo rates, and marks unsupported demo lanes unavailable', async () => {
    const win = window as unknown as { __OMCPA_CONFIG__?: { demo?: boolean } };
    const previousConfig = win.__OMCPA_CONFIG__;
    win.__OMCPA_CONFIG__ = { ...previousConfig, demo: true };
    try {
      api.on('GET', '/management/trends/telemetry', () => ({
        ...TELEMETRY,
        summary: { ...TELEMETRY.summary, stream_truncated: 1 },
        buckets: TELEMETRY.buckets.map((b, i) => ({
          ...b,
          total_requests: i === 1 ? 10 : b.total_requests,
          stream_truncated: i === 1 ? 1 : 0,
        })),
        failure_groups: [
          {
            model: 'gpt-5',
            provider: 'codex',
            auth_index: 'c1',
            total_requests: 10,
            model_total_requests: 10,
            provider_total_requests: 10,
            credential_total_requests: 10,
            failed_requests: 1,
            rate_limited_429: 1,
            upstream_5xx: 0,
            stream_truncated: 1,
            force_cooldown: 0,
            other_failures: 0,
            status_codes: [{ code: 429, count: 1 }],
            last_failed_at_ms: HOUR + 120_000,
          },
        ],
      }));
      api.on('GET', '/usage/events', () => ({
        window: { from: HOUR, to: 2 * HOUR - 1 },
        // Partial/capped demo capture (2 items out of 10 cell requests): rate must stay omitted.
        items: [
          {
            id: 101,
            event_key: 'demo-101',
            timestamp_ms: HOUR + 120_000,
            provider: 'codex',
            auth_index: 'c1',
            model: 'gpt-5',
            failed: true,
            fail_status_code: 429,
            generate: true,
            latency_ms: 200,
            tokens: { input: 0, output: 0, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 0 },
            has_request_log: false,
          },
          {
            id: 102,
            event_key: 'demo-102',
            timestamp_ms: HOUR + 180_000,
            provider: 'codex',
            auth_index: 'c1',
            model: 'gpt-5',
            failed: false,
            generate: true,
            latency_ms: 200,
            tokens: { input: 0, output: 0, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 0 },
            has_request_log: false,
          },
        ],
        has_more: false,
        limit: 200,
      }));

      mount();
      const attribution = await screen.findByTestId('trends-failure-attribution', {}, { timeout: 5000 });
      const firstRow = within(attribution).getAllByTestId('trends-failure-row')[0]!;
      // Entity name is NOT a Trends filter button in demo mode, while Inspect & View Requests stay enabled.
      expect(within(firstRow).queryByRole('button', { name: 'gpt-5' })).toBeNull();
      expect((within(firstRow).getByTestId('trends-failure-inspect') as HTMLButtonElement).disabled).toBe(false);
      const eventsBtn = within(firstRow).getByTestId('trends-failure-events') as HTMLButtonElement;
      expect(eventsBtn.disabled).toBe(false);

      // Clicking a 429 cell in demo mode reads result=all and omits failure rate because only 2 of 10 requests were captured.
      const lane429 = screen.getByTestId('trends-lane-rate_limited_429');
      const cells429 = within(lane429.querySelector('[role="group"]') as HTMLElement).getAllByRole('button');
      fireEvent.click(cells429[1]!);

      await waitFor(() => {
        const req = api.requests.find((r) => r.path === '/usage/events');
        expect(req?.query.get('result')).toBe('all');
        expect(req?.query.get('replay')).toBe('calendar');
      });
      const slicedTable = await screen.findByTestId('trends-failure-attribution');
      expect(within(slicedTable).queryByRole('columnheader', { name: 'Failure rate' })).toBeNull();
      const slicedRow = within(slicedTable).getAllByTestId('trends-failure-row')[0]!;
      expect(within(slicedRow).getAllByRole('cell')).toHaveLength(5);
      expect(slicedRow.textContent).not.toMatch(/%/);
      expect(screen.getByTestId('trends-attribution-partial')).toBeTruthy();

      // Clicking a model_substituted cell with partial Demo capture shows the partial-capture notice even when 0 pairs were captured.
      const laneSub = screen.getByTestId('trends-lane-model_substituted');
      const cellsSub = within(laneSub.querySelector('[role="group"]') as HTMLElement).getAllByRole('button');
      fireEvent.click(cellsSub[1]!);
      expect(await screen.findByTestId('trends-substitutions-partial')).toBeTruthy();

      // Clicking a stream_truncated cell in demo mode reports slice attribution unavailable instead of fabricating zeros.
      const laneTrunc = screen.getByTestId('trends-lane-stream_truncated');
      const cellsTrunc = within(laneTrunc.querySelector('[role="group"]') as HTMLElement).getAllByRole('button');
      fireEvent.click(cellsTrunc[1]!);
      expect(await screen.findByText('Per-interval details for this failure type are not captured in the demo')).toBeTruthy();

      // View Requests link on a drillable Demo scope navigates with replay=calendar.
      fireEvent.click(screen.getByTestId('trends-stability-clear-focus'));
      const freshRow = (await within(await screen.findByTestId('trends-failure-attribution')).findAllByTestId('trends-failure-row'))[0]!;
      fireEvent.click(within(freshRow).getByTestId('trends-failure-events'));
      await waitFor(() => expect(lastPath).toBe('/usage/events'));
      expect(new URLSearchParams(lastSearch).get('replay')).toBe('calendar');
    } finally {
      win.__OMCPA_CONFIG__ = previousConfig;
    }
  });

  it('preserves selected cell interval across track resize, bounds open-ended lane drawers, retries substitution slice errors, and labels unassigned credentials', async () => {
    let resizeCb: ((rect: { width: number; height: number }) => void) | null = null;
    const observeSpy = vi.spyOn(sharedResizeObserverHub, 'observe').mockImplementation((_el, callback) => {
      resizeCb = callback;
      callback({ width: 100, height: 20 });
      return () => { resizeCb = null; };
    });
    const buckets9h = Array.from({ length: 9 }, (_, index) =>
      telemetryBucket(index * HOUR, {
        rate_limited_429: index === 1 ? 2 : 0,
        model_substituted: index === 2 ? 1 : 0,
      }),
    );
    const unassignedGroup = {
      model: 'gpt-5',
      provider: 'codex',
      auth_index: '',
      total_requests: 2,
      model_total_requests: 10,
      provider_total_requests: 10,
      failed_requests: 2,
      rate_limited_429: 2,
      upstream_5xx: 0,
      stream_truncated: 0,
      force_cooldown: 0,
      other_failures: 0,
      status_codes: [{ code: 429, count: 2 }],
      last_failed_at_ms: HOUR + 60_000,
    };
    let subSliceFailuresRemaining = 2;
    api.on('GET', '/management/trends/telemetry', (request) => {
      if (request.query.get('top') === '1' && request.query.get('from') === String(2 * HOUR)) {
        if (subSliceFailuresRemaining > 0) {
          subSliceFailuresRemaining -= 1;
          throw new Error('slice boom');
        }
        return {
          ...TELEMETRY,
          window: { ...WINDOW, from: 0, to: 9 * HOUR - 1, open_end: true },
          buckets: buckets9h,
          failure_groups: [],
          substitution_pairs: [{ requested_model: 'gpt-5', served_model: 'gpt-5-mini', provider: 'codex', count: 1 }],
        };
      }
      return {
        ...TELEMETRY,
        window: { ...WINDOW, from: 0, to: 9 * HOUR - 1, open_end: true },
        buckets: buckets9h,
        failure_groups: [unassignedGroup],
      };
    });
    api.on('GET', '/usage/events', () => ({ window: { from: 0, to: 9 * HOUR - 1 }, items: [], has_more: false, limit: 20 }));

    try {
      mount();
      const lane429 = await screen.findByTestId('trends-lane-rate_limited_429', {}, { timeout: 5000 });
      const cells = within(lane429.querySelector('[role="group"]') as HTMLElement).getAllByRole('button');
      expect(cells).toHaveLength(9);

      // Select bucket 1 (01:00–02:00), then narrow track to force 3 regrouped cells (0, 3, 6).
      fireEvent.click(cells[1]!);
      await waitFor(() => expect(within(screen.getByTestId('trends-stability-scope')).getByText('01-01 01:00')).toBeTruthy());

      act(() => resizeCb?.({ width: 8, height: 20 }));
      await waitFor(() => expect(within(lane429.querySelector('[role="group"]') as HTMLElement).getAllByRole('button')).toHaveLength(3));
      // Scope bar and drawer still retain the exact 01:00–02:00 interval instead of widening to the full window,
      // and the scope count comes from the matching slice response once the displayed cell is regrouped.
      expect(within(screen.getByTestId('trends-stability-scope')).getByText('01-01 01:00')).toBeTruthy();
      expect(within(screen.getByTestId('trends-stability-scope')).getByText('1 time')).toBeTruthy();

      // Switch to Credential dimension and inspect the unassigned credential: message must say unassigned, not redacted.
      const stability = screen.getByTestId('trends-stability');
      fireEvent.click(within(stability).getByRole('radio', { name: 'Credential' }));
      fireEvent.click(within(await screen.findByTestId('trends-failure-attribution')).getByTestId('trends-failure-inspect'));
      const unassignedDrawer = await screen.findByTestId('trends-stability-drawer');
      expect(within(unassignedDrawer).getByText('Unassigned records cannot be filtered by credential')).toBeTruthy();
      fireEvent.click(within(unassignedDrawer).getByRole('button', { name: /Close/i }));

      // Open a lane drawer without a selected cell on an open-ended window: query uses closed captured `to`.
      act(() => resizeCb?.({ width: 100, height: 20 }));
      fireEvent.click(screen.getByTestId('trends-stability-clear-focus'));
      fireEvent.click(screen.getByTestId('trends-lane-toggle-rate_limited_429'));
      fireEvent.click(screen.getByTestId('trends-stability-inspect-scope'));
      await screen.findByTestId('trends-stability-drawer');
      await waitFor(() => {
        const req = api.requests.find((r) => r.path === '/usage/events');
        expect(req?.query.get('to')).toBe(String(9 * HOUR - 1));
      });
      fireEvent.click(within(screen.getByTestId('trends-stability-drawer')).getByRole('button', { name: /Close/i }));

      // Click a substitution cell whose slice read fails once: section stays mounted with retry, and drawer omits "Last seen".
      const laneSub = screen.getByTestId('trends-lane-model_substituted');
      const subCells = within(laneSub.querySelector('[role="group"]') as HTMLElement).getAllByRole('button');
      fireEvent.click(subCells[2]!);
      const retryBtn = await within(stability).findByRole('button', { name: /Retry/i });
      fireEvent.click(retryBtn);
      expect(await within(stability).findByTestId('trends-substitutions')).toBeTruthy();

      fireEvent.click(screen.getByTestId('trends-stability-inspect-scope'));
      const subDrawer = await screen.findByTestId('trends-stability-drawer');
      expect(within(subDrawer).queryByText('Last seen')).toBeNull();
    } finally {
      observeSpy.mockRestore();
    }
  });

  it('distinguishes CPA unreachability with an inline Retry action both with and without stored snapshots', async () => {
    let phase: 'offline_empty' | 'offline_cached' | 'online' = 'offline_empty';
    api.on('GET', '/management/trends/quota', () => {
      if (phase === 'offline_empty') {
        return {
          ...QUOTA,
          summary: { ...QUOTA.summary, active_credentials: 0, observable_windows: 0, is_membership_unknown: true },
          items: [],
        };
      }
      if (phase === 'offline_cached') {
        return {
          ...QUOTA,
          summary: { ...QUOTA.summary, active_credentials: 0, is_membership_unknown: true },
          items: [{
            ...QUOTA.items[0]!,
            status: 'unknown',
            windows: [{ ...QUOTA.items[0]!.windows[0]!, status: 'normal', projected_exhaust_at_ms: undefined, projected_end_percent: undefined, burn_rate_per_hour: undefined }],
          }],
        };
      }
      return QUOTA;
    });

    mount();
    const emptyNotice = await screen.findByTestId('trends-quota-stale-notice', {}, { timeout: 5000 });
    expect(emptyNotice.textContent).toContain('Cannot reach CPA');
    expect(emptyNotice.textContent).toContain('Subscription quota cannot be read');
    expect(screen.getByTestId('trends-tile-quota').textContent).toContain('—');
    expect(screen.queryByTestId('trends-quota-notice-refresh')).toBeNull();

    phase = 'offline_cached';
    fireEvent.click(screen.getByTestId('trends-quota-notice-retry'));
    await waitFor(() => expect(screen.getByTestId('trends-quota-stale-notice').textContent).toContain('Showing the reading observed at'));
    expect(screen.getByTestId('trends-tile-quota').textContent).toContain('—');
    expect(screen.queryByTestId('trends-quota-notice-refresh')).toBeNull();
    expect((screen.getByTestId('trends-quota-refresh') as HTMLButtonElement).disabled).toBe(true);

    phase = 'online';
    fireEvent.click(screen.getByTestId('trends-quota-notice-retry'));
    await waitFor(() => expect(screen.queryByTestId('trends-quota-stale-notice')).toBeNull());
    expect(screen.getByTestId('trends-tile-quota').textContent).toContain('1');
    expect((screen.getByTestId('trends-quota-refresh') as HTMLButtonElement).disabled).toBe(false);
  });

  it('manually refreshes a healthy quota credential from the toolbar and updates to the latest forecast', async () => {
    const sseFrame = (event: string, data: unknown) => `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;
    const secondCred = {
      auth_index: 'c2',
      provider: 'claude',
      display_name: 'Team Claude',
      account_label: 'cl…@x.com',
      status: 'active',
      observed_at_ms: NOW,
      windows: [quotaWindow('5h', { used_percent: 20, remaining_percent: 80, status: 'normal', projected_exhaust_at_ms: 9 * HOUR, projected_end_percent: 50, burn_rate_per_hour: 10 })],
    };
    const disabledCred = {
      auth_index: 'c3',
      provider: 'codex',
      display_name: 'Paused Codex',
      account_label: 'pa…@x.com',
      status: 'disabled',
      observed_at_ms: NOW,
      windows: [quotaWindow('5h', { used_percent: 15, remaining_percent: 85, status: 'normal', projected_exhaust_at_ms: undefined, projected_end_percent: undefined, burn_rate_per_hour: undefined })],
    };
    const initialQuota: TrendsQuotaResponse = {
      ...QUOTA,
      items: [QUOTA.items[0]!, secondCred, disabledCred],
    };
    const updatedQuota: TrendsQuotaResponse = {
      ...QUOTA,
      as_of_ms: NOW + 30 * 60_000,
      items: [
        {
          ...QUOTA.items[0]!,
          observed_at_ms: NOW + 30 * 60_000,
          windows: [
            quotaWindow('5h', {
              used_percent: 72,
              remaining_percent: 28,
              status: 'projected_exhaust',
              projected_exhaust_at_ms: 2 * HOUR + 45 * 60_000,
              projected_end_percent: 100,
              burn_rate_per_hour: 36,
            }),
            QUOTA.items[0]!.windows[1]!,
          ],
        },
        secondCred,
        disabledCred,
      ],
    };
    api.on('GET', '/management/trends/quota', () => initialQuota);

    const { client } = mount();
    client.setQueryData(['management-quota'], { quotas: [] });
    await waitFor(() => expect(screen.getByTestId('trends-quota-used').textContent).toBe('60.0%'));
    expect(screen.queryByTestId('trends-quota-stale-notice')).toBeNull();

    const toolbarRefresh = screen.getByTestId('trends-quota-refresh') as HTMLButtonElement;
    expect(toolbarRefresh.disabled).toBe(false);
    expect(toolbarRefresh.getAttribute('aria-label')).toBe('Refresh quota: Team Codex');

    const heldRefresh = api.hold('POST', '/management/quota/refresh');
    fireEvent.click(toolbarRefresh);
    fireEvent.click(toolbarRefresh);
    const refreshReq = await heldRefresh.arrived;
    expect(refreshReq.body).toEqual({ auth_indexes: ['c1'] });
    expect(api.writes('/management/quota/refresh')).toHaveLength(1);
    expect(screen.getByTestId('trends-quota-refresh').getAttribute('aria-busy')).toBe('true');

    // Switching to another credential keeps its refresh control independent while c1 is still refreshing.
    await openSelect(screen.getByTestId('trends-quota-credential'));
    fireEvent.click(await screen.findByRole('option', { name: 'Team Claude' }));
    await waitFor(() => expect(screen.getByTestId('trends-quota-used').textContent).toBe('20.0%'));
    expect(screen.getByTestId('trends-quota-refresh').getAttribute('aria-busy')).toBeNull();

    // Disabled credentials keep the toolbar button visible in place, but disabled.
    await openSelect(screen.getByTestId('trends-quota-credential'));
    fireEvent.click(await screen.findByRole('option', { name: 'Paused Codex' }));
    await waitFor(() => expect(screen.getByTestId('trends-quota-used').textContent).toBe('15.0%'));
    expect((screen.getByTestId('trends-quota-refresh') as HTMLButtonElement).disabled).toBe(true);

    // Switching back to c1 still reflects its in-flight refresh until the recomputed forecast lands.
    await openSelect(screen.getByTestId('trends-quota-credential'));
    fireEvent.click(await screen.findByRole('option', { name: /^Team Codex/ }));
    await waitFor(() => expect(screen.getByTestId('trends-quota-refresh').getAttribute('aria-busy')).toBe('true'));

    const heldQuotaRead = api.hold('GET', '/management/trends/quota');
    heldRefresh.release(new Response(
      sseFrame('quota', { auth_index: 'c1', name: 'c1.json', status: 'healthy' }) +
      sseFrame('done', { status: 'ok', total: 1 }),
      { status: 200, headers: { 'Content-Type': 'text/event-stream; charset=utf-8' } },
    ));
    await heldQuotaRead.arrived;
    expect(screen.getByTestId('trends-quota-refresh').getAttribute('aria-busy')).toBe('true');

    api.on('GET', '/management/trends/quota', () => updatedQuota);
    heldQuotaRead.release(updatedQuota);

    await waitFor(() => expect(screen.getByTestId('trends-quota-used').textContent).toBe('72.0%'));
    const quotaPanel = screen.getByTestId('trends-quota');
    expect(within(quotaPanel).getByText('36.00%/h')).toBeTruthy();
    expect(within(quotaPanel).getByText('Hits limit').nextElementSibling?.textContent).toBe('02:45');
    await waitFor(() => expect(screen.getByTestId('trends-quota-refresh').getAttribute('aria-busy')).toBeNull());
    expect(client.getQueryState(['management-quota'])?.isInvalidated).toBe(true);
  });

  it('refreshes a stale quota credential directly from the notice, links management-quota cache, and reports failures', async () => {
    const sseFrame = (event: string, data: unknown) => `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;
    let isStale = true;
    api.on('GET', '/management/trends/quota', () => (
      isStale
        ? {
            ...QUOTA,
            items: [{
              ...QUOTA.items[0]!,
              status: 'stale',
              windows: [{ ...QUOTA.items[0]!.windows[0]!, status: 'normal', projected_exhaust_at_ms: undefined, projected_end_percent: undefined, burn_rate_per_hour: undefined }],
            }],
          }
        : QUOTA
    ));
    const heldRefresh = api.hold('POST', '/management/quota/refresh');

    const { client } = mount();
    client.setQueryData(['management-quota'], { quotas: [] });
    const notice = await screen.findByTestId('trends-quota-stale-notice', {}, { timeout: 5000 });
    expect(notice.textContent).not.toContain('Cannot reach CPA');
    const refreshBtn = screen.getByTestId('trends-quota-notice-refresh');

    // Rapid second click must not start a duplicate refresh while the first is in flight.
    fireEvent.click(refreshBtn);
    fireEvent.click(refreshBtn);
    const refreshReq = await heldRefresh.arrived;
    expect(refreshReq.body).toEqual({ auth_indexes: ['c1'] });
    expect(api.writes('/management/quota/refresh')).toHaveLength(1);

    // First attempt fails upstream: notice stays visible and failure reason is reported.
    heldRefresh.release(new Response(
      sseFrame('quota', { auth_index: 'c1', name: 'c1.json', status: 'error', error: 'HTTP 401 token expired' }) +
      sseFrame('done', { status: 'ok', total: 1 }),
      { status: 200, headers: { 'Content-Type': 'text/event-stream; charset=utf-8' } },
    ));
    const failureReport = await screen.findByTestId('quota-operation-report', {}, { timeout: 5000 });
    expect(failureReport.textContent).toContain('Team Codex');
    expect(failureReport.textContent).toContain('HTTP 401 token expired');
    expect(screen.getByTestId('trends-quota-stale-notice')).toBeTruthy();
    expect(client.getQueryState(['management-quota'])?.isInvalidated).toBe(true);

    // Second attempt succeeds: both caches invalidate and the stale notice clears.
    client.setQueryData(['management-quota'], { quotas: [] });
    api.on('POST', '/management/quota/refresh', () => {
      isStale = false;
      return new Response(
        sseFrame('quota', { auth_index: 'c1', name: 'c1.json', status: 'healthy' }) +
        sseFrame('done', { status: 'ok', total: 1 }),
        { status: 200, headers: { 'Content-Type': 'text/event-stream; charset=utf-8' } },
      );
    });
    fireEvent.click(screen.getByTestId('trends-quota-notice-refresh'));
    await waitFor(() => expect(screen.queryByTestId('trends-quota-stale-notice')).toBeNull());
    expect(client.getQueryState(['management-quota'])?.isInvalidated).toBe(true);
  });
});
