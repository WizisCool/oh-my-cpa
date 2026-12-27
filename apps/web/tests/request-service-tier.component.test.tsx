import React from 'react';
import { useState, type ReactNode } from 'react';
import { createMemoryRouter, RouterProvider } from 'react-router-dom';
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  RequestBackToTop,
  RequestCollapsibleHeader,
  RequestFoldToggle,
  RequestRestoreButton,
} from '../src/features/usage/components/RequestFoldControls';
import { RequestVirtualList } from '../src/features/usage/components/RequestVirtualList';
import { useRequestListScroll } from '../src/features/usage/components/useRequestListScroll';
import { UsageEventsPage } from '../src/features/usage/UsageEventsPage';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import { setReducedMotionPreference } from '../src/shared/utils/motionPreference';
import usageEventMessages from '../src/shared/i18n/locales/en/usageEvents';
import { StructuredUsageView } from '../src/features/usage/components/StructuredUsageView';
import { UsageEventDrawer } from '../src/features/usage/components/UsageEventDrawer';
import { TurnRecordDrawer } from '../src/features/playground/TurnRecordDrawer';
import type { Turn } from '../src/features/playground/state';
import * as downloadUtils from '../src/shared/utils/download';
import { CostBreakdownView } from '../src/features/pricing/components/CostBreakdownView';
import type { RequestCostBreakdown } from '../src/shared/types/pricing';
import { RequestRow } from '../src/features/usage/components/RequestRow';
import { CurrencyDisplayProvider } from '../src/shared/types/CurrencyDisplayContext';
import { EXCHANGE_RATES_QUERY_KEY } from '../src/shared/types/currencyDisplay';
import { TokenDisplayProvider } from '../src/shared/types/tokenDisplayContext';
import { USAGE_FACET_KEYS, type UsageEvent } from '../src/shared/types/usageEvents';
import { installOmcApi } from './support/omcApi';
import { createTestQueryClient, renderWithOmc } from './support/render';

function renderTier(overrides: Partial<UsageEvent>, renderContent?: (event: UsageEvent) => ReactNode) {
  const event: UsageEvent = {
    id: 274, event_key: 'codex-fast', timestamp_ms: 1_800_000_000_000,
    provider: 'codex', model: 'fixture-model', failed: false, generate: true,
    latency_ms: 1000, has_request_log: false,
    service_tier: 'priority', response_service_tier: 'default',
    tokens: { input: 100, output: 10, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 110 },
    ...overrides,
  };
  const preferences = { omc_models_view: 'model', omc_request_model_icons: false };
  installOmcApi({ preferences: { ...preferences } });
  const client = createTestQueryClient();
  client.setDefaultOptions({ queries: { retry: false, gcTime: Infinity, staleTime: Infinity } });
  client.setQueryData(['usage-event', event.id], { event, related_errors: [] });
  client.setQueryData(['preferences'], preferences);
  return renderWithOmc(<TokenDisplayProvider>
    {renderContent ? renderContent(event) : <RequestRow event={event} credentials={new Map()} onOpen={() => undefined} onToggleSelect={() => undefined} />}
  </TokenDisplayProvider>, { client });
}

it('marks Codex priority and outbound/response Fast tiers accurately', () => {
  const first = renderTier({ resolved_service_tier: 'priority', resolved_service_tier_source: 'request' });
  expect(screen.getByTestId('request-fast-tier').getAttribute('aria-label')).toMatch(/请求服务等级 priority|requested service tier priority/);
  first.unmount();

  const second = renderTier({ service_tier: 'auto', effective_service_tier: 'priority', resolved_service_tier: 'priority', resolved_service_tier_source: 'outbound' });
  expect(screen.getByTestId('request-fast-tier').getAttribute('aria-label')).toMatch(/出站服务等级 priority|outbound service tier priority/);
  second.unmount();

  const third = renderTier({ provider: 'openai', resolved_service_tier: 'default', resolved_service_tier_source: 'response' });
  expect(screen.queryByTestId('request-fast-tier')).toBeNull();
  third.unmount();
});

it('shows the client, outbound and response tiers separately in request details and cost breakdown', async () => {
  const breakdown: RequestCostBreakdown = {
    status: 'priced', stored_nanos: 6_000_000, service_tier: 'priority', service_tier_source: 'outbound', recomputed_matches: true,
    price_version: { id: 1, available: true, effective_from_ms: 0, price: { model: 'fixture-model', upstream_id: '', channel: '', prompt_price_per_1m: 2, completion_price_per_1m: 10, cache_read_price_per_1m: 0, cache_write_price_per_1m: 0, price_multiplier: 1, source: 'manual', tiers: [{ service_tiers: ['priority'], prompt_price_per_1m: 4 }] } },
  };
  renderTier({ service_tier: 'auto', effective_service_tier: 'priority', response_service_tier: 'default', resolved_service_tier: 'priority', resolved_service_tier_source: 'outbound' }, event => <>
    <UsageEventDrawer eventId={event.id} credentials={new Map()} onClose={() => undefined} />
    <CostBreakdownView breakdown={breakdown} model="fixture-model" />
  </>);
  fireEvent.click(await screen.findByRole('tab', { name: /^(?:Raw fields|原始字段)$/ }));
  expect(await screen.findByText(/priority.*(?:based on outbound request|按出站判断)/)).toBeTruthy();
  expect(screen.getByText(/^(?:Outbound tier|出站档位)$/)).toBeTruthy();
  expect(screen.getByTestId('cost-service-tier').textContent).toMatch(/priced from outbound request|按出站档位计价/);
});

it('paints the duration from its ramp in the row and drawer, and leaves TTFT in the secondary ink', async () => {
  const { container } = renderTier({ latency_ms: 65_000, ttft_ms: 3_000 }, event => <>
    <RequestRow event={event} credentials={new Map()} onOpen={() => undefined} onToggleSelect={() => undefined} />
    <UsageEventDrawer eventId={event.id} credentials={new Map()} onClose={() => undefined} />
  </>);
  // The row, the drawer's headline and its timing card read the same duration on the same ramp.
  const duration = await screen.findAllByText('65.00 s');
  expect(duration).toHaveLength(3);
  for (const readout of duration) {
    expect(readout.style.getPropertyValue('--duration-from')).toBe('var(--timing-green)');
    expect(readout.style.getPropertyValue('--duration-to')).toBe('var(--timing-orange)');
    expect(readout.style.getPropertyValue('--duration-from-share')).toBe('0%');
  }
  const ttft = container.querySelector('.req-ttft-val');
  expect(ttft?.textContent).toBe('TTFT 3.00 s');
  expect(ttft?.className).not.toContain('req-timing-value');
  const ramps = [...document.querySelectorAll<HTMLElement>('.req-timing-value')];
  expect(ramps).toHaveLength(3);
  // The first-token wait is drawn in its own secondary segment, never on the duration ramp.
  expect(screen.getByText(usageEventMessages['events.timing_wait']).closest('.req-timing-value')).toBeNull();
});

it('reads structured detail in the drawer without merging observations into canonical totals or estimated costs', async () => {
  renderTier({ cost_usd: 0.25, structured_usage: {
    tokens: { text_input_tokens: 0, image_input_tokens: 12 },
    cache_details: { by_ttl: { '5m': 0 } },
    tool_usage_details: { web_search_calls: 0, code_execution_calls: 2 },
    web_search_requests: 0,
    image_count: 0,
    requested_image_details: { size: '1024x1024', quality: 'high' },
    image_details: { size: '1536x1024' },
    media_counts: { audio_seconds: 0 },
    iterations: [{ output_tokens: 0, cache_creation: { by_ttl: { '1h': 5 } } }],
    cost_details: { cost: 0, upstream_inference_cost: 0.0000000000001, is_byok: false, cost_in_usd_ticks: 0 },
    is_partial: true,
  } }, event => <UsageEventDrawer eventId={event.id} credentials={new Map()} onClose={() => undefined} />);
  fireEvent.click(await screen.findByRole('tab', { name: /^Usage$/ }));
  const details = within(await screen.findByRole('region', { name: 'Upstream usage details' }));
  const valueFor = (label: string) => within(details.getByText(label).parentElement!).getByRole('definition').textContent;
  expect(valueFor('Text input tokens')).toBe('0');
  expect(valueFor('Web search calls')).toBe('0');
  expect(valueFor('Reported cost')).toBe('0');
});

it('keeps legacy structured usage unknown instead of fabricating zero-valued counters', () => {
  renderWithOmc(<StructuredUsageView />);
  expect(within(screen.getByRole('region', { name: 'Upstream usage details' })).getByText('Not captured')).toBeTruthy();
});

it('propagates replay=calendar to usage-event detail reads with a separate query cache key', async () => {
  const api = installOmcApi();
  const client = createTestQueryClient();
  client.setDefaultOptions({ queries: { retry: false, gcTime: Infinity, staleTime: Infinity } });
  const baseEvent: UsageEvent = {
    id: 274, event_key: 'codex-fast', timestamp_ms: 1_800_000_000_000,
    provider: 'codex', model: 'fixture-model', failed: false, generate: true,
    latency_ms: 1000, has_request_log: false,
    tokens: { input: 10, output: 10, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 20 },
  };
  client.setQueryData(['usage-event', 274], { event: baseEvent, related_errors: [] });
  api.on('GET', '/usage/events/274', (req) => ({
    event: { ...baseEvent, request_id: req.query.get('replay') === 'calendar' ? 'req-cal' : 'req-ord' },
    related_errors: [],
  }));
  renderWithOmc(
    <TokenDisplayProvider>
      <UsageEventDrawer eventId={274} credentials={new Map()} onClose={() => undefined} replay="calendar" />
    </TokenDisplayProvider>,
    { client },
  );
  await waitFor(() => expect(api.requests.some((r) => r.path === '/usage/events/274' && r.query.get('replay') === 'calendar')).toBe(true));
});

it('downloads OMC record logs (.log and .json) for any event and previews CPA raw logs with switch guidance', async () => {
  const saveSpy = vi.spyOn(downloadUtils, 'saveBlob').mockImplementation(() => undefined);
  try {
    const api = installOmcApi({
      preferences: { omc_models_view: 'model', omc_request_model_icons: false },
      logsStatus: { logging_to_file: true, request_log: false },
    });
    const client = createTestQueryClient();
    client.setDefaultOptions({ queries: { retry: false, gcTime: Infinity, staleTime: Infinity } });
    const eventWithoutRaw: UsageEvent = {
      id: 301, event_key: 'evt-301', timestamp_ms: 1_800_000_000_000,
      provider: 'codex', model: 'fixture-model', failed: false, generate: true,
      latency_ms: 900, has_request_log: false,
      tokens: { input: 80, output: 20, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 100 },
    };
    client.setQueryData(['usage-event', 301], { event: eventWithoutRaw, related_errors: [] });
    client.setQueryData(['preferences'], { omc_models_view: 'model', omc_request_model_icons: false });

    const first = renderWithOmc(
      <TokenDisplayProvider>
        <UsageEventDrawer eventId={301} credentials={new Map()} onClose={() => undefined} />
      </TokenDisplayProvider>,
      { client },
    );

    // Every record gets OMC record log download (.log and .json) at the bottom of the scrollable drawer body.
    expect(screen.queryByTestId('drawer-view-raw-log')).toBeNull();
    const recordDownloadBtn = await screen.findByTestId('drawer-download-record-log');
    expect(document.querySelector('.request-detail [data-slot="sheet-footer"]')).toBeNull();
    expect(recordDownloadBtn.closest('[data-slot="sheet-body"]')).not.toBeNull();
    fireEvent.click(recordDownloadBtn);
    expect(saveSpy).toHaveBeenCalledTimes(1);
    expect(saveSpy.mock.calls[0][1]).toBe('record-event-301.log');
    expect(await saveSpy.mock.calls[0][0].text()).toMatch(/=== (?:Request details|请求详情) ===/);

    fireEvent.click(screen.getByTestId('drawer-record-log-menu'));
    fireEvent.click(await screen.findByRole('menuitem', { name: /JSON \(\.json\)/ }));
    expect(saveSpy).toHaveBeenCalledTimes(2);
    expect(saveSpy.mock.calls[1][1]).toBe('record-event-301.json');
    expect(JSON.parse(await saveSpy.mock.calls[1][0].text()).schema).toBe('omc.request.log.v1');
    first.unmount();

    // When a request has a CPA request id, the drawer opens LogFileViewer and guides enabling request_log when off.
    const eventWithRaw: UsageEvent = { ...eventWithoutRaw, id: 302, event_key: 'evt-302', request_id: 'req-302', has_request_log: true };
    client.setQueryData(['usage-event', 302], { event: eventWithRaw, related_errors: [] });
    api.on('GET', '/usage/events/302/request-log', () => new Response('=== CPA RAW TRACE ===\nPOST /v1/responses\n', { status: 200 }));

    const PagedDrawer = () => {
      const [eventId, setEventId] = React.useState(302);
      return <UsageEventDrawer eventId={eventId} events={[eventWithRaw, eventWithoutRaw]} onSelectEvent={setEventId} credentials={new Map()} onClose={() => undefined} />;
    };
    renderWithOmc(<TokenDisplayProvider><PagedDrawer /></TokenDisplayProvider>, { client });

    fireEvent.click(await screen.findByTestId('drawer-view-raw-log'));
    expect((await screen.findByText(/=== CPA RAW TRACE ===/)).tagName).toBe('PRE');
    expect(api.requests.some((r) => r.path === '/usage/events/302/request-log')).toBe(true);

    // Closing the nested raw-log viewer returns focus to the still-open request drawer.
    fireEvent.click(screen.getByRole('button', { name: /^(?:Close|关闭)$/ }));

    // Switch to Diagnostics: CPA request_log off notice offers a one-click enable button.
    fireEvent.click(await screen.findByRole('tab', { name: /^(?:Diagnostics|诊断)$/ }));
    const enableBtn = await screen.findByTestId('enable-cpa-request-log');
    fireEvent.click(enableBtn);
    await waitFor(() => expect(api.writes('/management/config/request_log')).toHaveLength(1));
    expect(api.writes('/management/config/request_log')[0].body).toEqual({ value: true });
    await waitFor(() => expect(screen.queryByTestId('enable-cpa-request-log')).toBeNull());

    // Paging on compares the same tab from one request to the next.
    fireEvent.click(screen.getByTestId('drawer-next'));
    await waitFor(() => expect(screen.getByRole('group', { name: /^2/ })).toBeTruthy());
    expect(screen.getByRole('tab', { name: /^(?:Diagnostics|诊断)$/ }).getAttribute('aria-selected')).toBe('true');
  } finally {
    saveSpy.mockRestore();
  }
});

describe('request stream virtualization and desktop/mobile header fold', () => {
  const originalMatchMedia = window.matchMedia;
  const originalAnimate = Element.prototype.animate;

  afterEach(() => {
    window.matchMedia = originalMatchMedia;
    Element.prototype.animate = originalAnimate;
    setReducedMotionPreference('system');
  });

  function installTouchMatchMedia(isCoarse: boolean) {
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query === '(any-pointer: coarse)' ? isCoarse : false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }));
  }

  function StreamHarness({
    items,
    arrivedCount,
    onParentRender,
    isLoading = false,
    viewScope = 'preset=1h',
    grouping = 'time',
  }: {
    items: UsageEvent[];
    arrivedCount?: number;
    onParentRender?: () => void;
    isLoading?: boolean;
    viewScope?: string;
    grouping?: string;
  }) {
    onParentRender?.();
    const scroll = useRequestListScroll({ viewScope, cursor: undefined, grouping });
    scroll.observeLatest(items);
    if (arrivedCount !== undefined) {
      scroll.noteFetchedBoundaryID(scroll.getHeldBoundaryID());
    }
    const displayed = scroll.resolveDisplayedItems(items);
    const pendingCount = scroll.pendingArrivals(arrivedCount);
    return (
      <div ref={scroll.pageRef} className="request-events-page">
        <RequestCollapsibleHeader collapse={scroll.collapse} pageRef={scroll.pageRef}>
          <div className="request-header-content">
            <input aria-label="Search requests" />
            <RequestFoldToggle collapse={scroll.collapse} onToggle={scroll.handleToggleExpand} />
          </div>
        </RequestCollapsibleHeader>
        <div className="request-stream-slot">
          <section className="request-stream">
            <div ref={scroll.scrollAreaRef} className="request-table-scroll-area">
              {isLoading ? (
                <div className="request-loading">loading...</div>
              ) : (
                <RequestVirtualList
                  key={`${viewScope}:${grouping}`}
                  ref={scroll.listRef}
                  overscanPx={144}
                  items={displayed}
                  getItemKey={(item) => item.id}
                  onScroll={scroll.handleScroll}
                  renderItem={(item) => <div data-testid="virtual-req-row">row-{item.id}</div>}
                />
              )}
            </div>
            <footer className="request-pagination">
              <RequestRestoreButton collapse={scroll.collapse} onRestore={scroll.handleToggleExpand} />
            </footer>
          </section>
          <RequestBackToTop scrolledDown={scroll.scrolledDown} pendingCount={pendingCount} onBackToTop={scroll.handleBackToTop} />
        </div>
      </div>
    );
  }

  function makeSyntheticEvents(count: number): UsageEvent[] {
    return Array.from({ length: count }, (_, index) => ({
      id: count - index,
      event_key: `evt-${index}`,
      timestamp_ms: 1_800_000_000_000 - index * 1_000,
      provider: 'openai',
      model: 'gpt-5',
      failed: false,
      generate: true,
      latency_ms: 420,
      has_request_log: false,
      tokens: { input: 10, output: 10, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 20 },
    }));
  }

  it('folds and restores on desktop wheel gestures without re-rendering parent on scroll thresholds, and respects reduced motion', () => {
    installTouchMatchMedia(false);
    let animateCalls = 0;
    Element.prototype.animate = vi.fn().mockImplementation(() => {
      animateCalls += 1;
      return {
        cancel: vi.fn(),
        finished: Promise.resolve(),
      } as unknown as Animation;
    });

    let parentRenders = 0;
    const events = makeSyntheticEvents(80);
    const { container } = renderWithOmc(
      <StreamHarness items={events} onParentRender={() => { parentRenders += 1; }} />,
    );

    const header = container.querySelector<HTMLElement>('.request-collapsible-header')!;
    const scrollArea = container.querySelector<HTMLElement>('.request-table-scroll-area')!;
    const list = container.querySelector<HTMLElement>('.request-list')!;
    Object.defineProperty(header, 'offsetHeight', { configurable: true, value: 132 });
    Object.defineProperty(list, 'clientHeight', { configurable: true, value: 500 });
    Object.defineProperty(list, 'scrollHeight', { configurable: true, value: 5_760 });

    // Virtualization mounts only the overscanned window, not all 80 rows.
    const mountedInitial = screen.getAllByTestId('virtual-req-row');
    expect(mountedInitial.length).toBeLessThan(30);
    expect(mountedInitial[0].textContent).toBe('row-80');

    const rendersBeforeScroll = parentRenders;
    // Wheel-down at the top collapses the header via compositor WAAPI.
    act(() => {
      scrollArea.dispatchEvent(new WheelEvent('wheel', { deltaY: 100, bubbles: true, cancelable: true }));
    });
    expect(header.classList.contains('is-collapsed')).toBe(true);
    expect(animateCalls).toBeGreaterThan(0);

    // Scrolling past HOLD_FROM_PX (60px) updates only ViewFlag subscribers without re-rendering StreamHarness.
    list.scrollTop = 720;
    fireEvent.scroll(list);
    expect(parentRenders).toBe(rendersBeforeScroll);
    expect(container.querySelector('.req-back-to-top-btn')).not.toBeNull();
    expect(screen.getAllByTestId('virtual-req-row')[0].textContent).not.toBe('row-80');

    // Under reduced motion, wheel-up at the top restores immediately without calling Element.animate.
    setReducedMotionPreference('on');
    const callsBeforeReduced = animateCalls;
    list.scrollTop = 0;
    fireEvent.scroll(list);
    act(() => {
      scrollArea.dispatchEvent(new WheelEvent('wheel', { deltaY: -80, bubbles: true, cancelable: true }));
    });
    expect(header.classList.contains('is-collapsed')).toBe(false);
    expect(animateCalls).toBe(callsBeforeReduced);
    // A trackpad flick drifts sideways and coasts into the top as a tail of small deltas; their sum
    // still restores the header.
    act(() => {
      scrollArea.dispatchEvent(new WheelEvent('wheel', { deltaY: 100, bubbles: true, cancelable: true }));
    });
    expect(header.classList.contains('is-collapsed')).toBe(true);
    act(() => {
      for (const deltaY of [-9, -8, -6, -5]) {
        scrollArea.dispatchEvent(new WheelEvent('wheel', { deltaY, deltaX: 1.5, bubbles: true, cancelable: true }));
      }
    });
    expect(header.classList.contains('is-collapsed')).toBe(false);
  });

  it('auto-collapses on mobile downward touch scroll and restores on top pull-down or footer restore tap', () => {
    installTouchMatchMedia(true);
    const events = makeSyntheticEvents(60);
    const { container } = renderWithOmc(<StreamHarness items={events} />);

    const page = container.querySelector<HTMLElement>('.request-events-page')!;
    const header = container.querySelector<HTMLElement>('.request-collapsible-header')!;
    const scrollArea = container.querySelector<HTMLElement>('.request-table-scroll-area')!;
    const list = container.querySelector<HTMLElement>('.request-list')!;
    page.dataset.headerSpace = '220';
    Object.defineProperty(list, 'clientHeight', { configurable: true, value: 600 });
    // Overflow (200px) smaller than headerSpace (220px) + 140px must NOT auto-collapse or clamp scrollTop.
    Object.defineProperty(list, 'scrollHeight', { configurable: true, value: 800 });
    list.scrollTop = 64;
    fireEvent.scroll(list);
    expect(header.classList.contains('is-collapsed')).toBe(false);

    Object.defineProperty(list, 'scrollHeight', { configurable: true, value: 4_320 });
    const searchInput = screen.getByLabelText('Search requests');
    searchInput.focus();
    expect(document.activeElement).toBe(searchInput);

    // Downward touch scroll past 50px with ample overflow auto-collapses the header, marks it inert,
    // and rescues focus from any active header control onto the visible restore button.
    list.scrollTop = 96;
    fireEvent.scroll(list);
    expect(header.classList.contains('is-collapsed')).toBe(true);
    expect(header.hasAttribute('inert')).toBe(true);
    expect(document.activeElement).toBe(container.querySelector('.req-restore-header-btn'));

    // Returning to row 1 and pulling down >= 28px restores the header on touch screens.
    list.scrollTop = 0;
    fireEvent.scroll(list);
    fireEvent.touchStart(scrollArea, {
      touches: [{ identifier: 1, clientX: 180, clientY: 220 }],
    });
    fireEvent.touchMove(scrollArea, {
      touches: [{ identifier: 1, clientX: 182, clientY: 256 }],
    });
    fireEvent.touchEnd(scrollArea, { touches: [] });
    expect(header.classList.contains('is-collapsed')).toBe(false);

    // Activating the focused expand button transfers keyboard focus to the footer restore button, and back on restore.
    const expandBtn = container.querySelector<HTMLElement>('[data-fold-control="expand"]')!;
    const restoreBtn = container.querySelector<HTMLElement>('.req-restore-header-btn')!;
    expandBtn.focus();
    expect(document.activeElement).toBe(expandBtn);
    fireEvent.click(expandBtn);
    expect(header.classList.contains('is-collapsed')).toBe(true);
    expect(restoreBtn.style.display).not.toBe('none');
    expect(document.activeElement).toBe(restoreBtn);
    fireEvent.click(restoreBtn);
    expect(header.classList.contains('is-collapsed')).toBe(false);
    expect(header.hasAttribute('inert')).toBe(false);
    expect(document.activeElement).toBe(expandBtn);
  });

  it('compensates scrollTop when an overscanned row above the viewport measures taller than default', () => {
    const callbacks: ResizeObserverCallback[] = [];
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(callback: ResizeObserverCallback) {
          callbacks.push(callback);
        }
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    );

    installTouchMatchMedia(false);
    const events = makeSyntheticEvents(40);
    const { container } = renderWithOmc(<StreamHarness items={events} />);
    const list = container.querySelector<HTMLElement>('.request-list')!;
    vi.spyOn(list, 'getBoundingClientRect').mockReturnValue({
      top: 100, bottom: 500, left: 0, right: 800, width: 800, height: 400, x: 0, y: 100, toJSON: () => ({}),
    });

    list.scrollTop = 300;
    fireEvent.scroll(list);

    const rows = container.querySelectorAll<HTMLElement>('.request-list-item');
    const aboveRow = rows[0]!;
    vi.spyOn(aboveRow, 'getBoundingClientRect').mockReturnValue({
      top: -10, bottom: 90, left: 0, right: 800, width: 800, height: 100, x: 0, y: -10, toJSON: () => ({}),
    });

    act(() => {
      for (const callback of callbacks) {
        callback(
          [{ target: aboveRow, contentRect: { width: 800, height: 100 } } as unknown as ResizeObserverEntry],
          {} as ResizeObserver,
        );
      }
    });

    // Default row height is 72px; measuring 100px above viewportTop (100) adds +28px to scrollTop.
    expect(list.scrollTop).toBe(328);
  });

  it('holds scrolled rows steady when live updates arrive and reveals them on back-to-top', () => {
    installTouchMatchMedia(false);
    const initial = makeSyntheticEvents(40);
    let pushItems: ((next: UsageEvent[], arrived: number) => void) | undefined;
    function LiveHarness() {
      const [state, setState] = useState<{ items: UsageEvent[]; arrivedCount?: number }>({
        items: initial,
      });
      pushItems = (next, arrived) => setState({ items: next, arrivedCount: arrived });
      return <StreamHarness items={state.items} arrivedCount={state.arrivedCount} />;
    }
    const { container } = renderWithOmc(<LiveHarness />);
    const list = container.querySelector<HTMLElement>('.request-list')!;

    list.scrollTop = 240;
    fireEvent.scroll(list);
    const snapshotBeforeArrival = screen.getAllByTestId('virtual-req-row').map((el) => el.textContent);

    const newer: UsageEvent[] = [
      { ...initial[0], id: 42, event_key: 'evt-new-2' },
      { ...initial[0], id: 41, event_key: 'evt-new-1' },
      ...initial,
    ];
    act(() => {
      pushItems!(newer, 2);
    });

    // Held rows and scroll offset remain frozen while reading down the list.
    expect(list.scrollTop).toBe(240);
    expect(screen.getAllByTestId('virtual-req-row').map((el) => el.textContent)).toEqual(snapshotBeforeArrival);
    expect(screen.queryByText('row-42')).toBeNull();
    const backBtn = container.querySelector<HTMLButtonElement>('.req-back-to-top-btn.is-live');
    expect(backBtn).not.toBeNull();
    expect(backBtn?.textContent).toContain('2 new records');

    fireEvent.click(backBtn!);
    expect(screen.getAllByTestId('virtual-req-row')[0].textContent).toBe('row-42');
  });

  it('bands records within each group, so interleaved groups still alternate from their header', () => {
    const items = [
      { id: 'a1', group: 'A' },
      { id: 'b1', group: 'B' },
      { id: 'a2', group: 'A' },
      { id: 'a3', group: 'A' },
    ];
    const { container } = renderWithOmc(
      <RequestVirtualList
        items={items}
        getItemKey={(item) => item.id}
        group={{ key: (item) => item.group, title: (key) => key }}
        renderItem={(item) => <div data-testid="grouped-row">{item.id}</div>}
      />,
    );
    expect(screen.getAllByTestId('grouped-row').map((row) => row.textContent)).toEqual(['a1', 'a2', 'a3', 'b1']);
    const bandsByGroup = [...container.querySelectorAll('.request-group-body')].map((body) =>
      [...body.querySelectorAll('.request-list-item')].map((row) => (row.classList.contains('is-odd') ? 'odd' : 'even')));
    expect(bandsByGroup).toEqual([['odd', 'even', 'odd'], ['odd']]);
  });

  it('loads records and facets concurrently on the WAL read pool and cancels obsolete reads when the window changes', async () => {
    const api = installOmcApi({
      preferences: { usage_events_view: { preset: '24h', limit: 100, grouping: 'time' } },
    });
    api.on('GET', '/usage/ingest-status', () => ({ enabled: false }));
    api.on('GET', '/usage/events', () => ({ items: makeSyntheticEvents(2), has_more: false }));
    api.on('GET', '/usage/facets', () => ({
      facets: Object.fromEntries(USAGE_FACET_KEYS.map(key => [key, []])),
    }));
    const firstPage = api.hold('GET', '/usage/events');
    const firstFacets = api.hold('GET', '/usage/facets');
    const router = createMemoryRouter([{ path: '/usage/events', element: <UsageEventsPage /> }], {
      initialEntries: ['/usage/events?preset=30d'],
    });
    const { container } = renderWithOmc(<ThemeProvider><TokenDisplayProvider><RouterProvider router={router} /></TokenDisplayProvider></ThemeProvider>);

    // Both queries issue in parallel without serializing facets behind the first page read.
    await firstPage.arrived;
    const obsoleteFacets = await firstFacets.arrived;
    expect(api.requests.filter(request => request.path === '/usage/facets')).toHaveLength(1);
    firstPage.release();
    await waitFor(() => expect(container.querySelector('.request-pagination')?.textContent).toContain('Page 1, 2 records'));

    const nextPage = api.hold('GET', '/usage/events');
    const nextFacets = api.hold('GET', '/usage/facets');
    await act(async () => { await router.navigate('/usage/events?preset=90d'); });
    const obsoletePage = await nextPage.arrived;
    const obsoleteMidFacets = await nextFacets.arrived;
    expect(obsoleteFacets.init.signal?.aborted).toBe(true);

    const latestPage = api.hold('GET', '/usage/events');
    const latestFacets = api.hold('GET', '/usage/facets');
    await act(async () => { await router.navigate('/usage/events?preset=7d'); });
    await latestPage.arrived;
    const finalFacetsReq = await latestFacets.arrived;
    expect(obsoletePage.init.signal?.aborted).toBe(true);
    expect(obsoleteMidFacets.init.signal?.aborted).toBe(true);
    expect(finalFacetsReq.query.get('preset')).toBe('7d');
    firstFacets.release();
    nextPage.release();
    nextFacets.release();
    latestPage.release();
    latestFacets.release();
    await waitFor(() => expect(container.querySelector('.request-pagination')?.textContent).not.toContain('Updating'));
  });

  it('refetches live SSE signals in place without blinking Updating in the footer, while still showing Updating on page changes', async () => {
    const sseListeners = new Map<string, Set<() => void>>();
    vi.stubGlobal('EventSource', class {
      static readonly CLOSED = 2;
      readyState = 1;
      addEventListener(type: string, handler: () => void) {
        const set = sseListeners.get(type) ?? new Set();
        set.add(handler);
        sseListeners.set(type, set);
      }
      removeEventListener(type: string, handler: () => void) {
        sseListeners.get(type)?.delete(handler);
      }
      close() {}
    });

    const initialEvents = makeSyntheticEvents(2);
    const api = installOmcApi({
      preferences: {
        omc_models_view: 'model',
        omc_request_model_icons: false,
        usage_events_view: { preset: '24h', limit: 100, grouping: 'time' },
      },
    });
    api.on('GET', '/usage/ingest-status', () => ({ enabled: true, healthy: true, collector: { mode: 'subscribe', running: true, captured: 2 }, stats: { pending: 0 } }));
    api.on('GET', '/usage/facets', () => ({ facets: Object.fromEntries(USAGE_FACET_KEYS.map(key => [key, []])) }));
    api.on('GET', '/usage/events', (req) => {
      const cursor = req.query.get('cursor');
      if (cursor === 'page-2') {
        return { items: [{ ...initialEvents[0], id: 99, event_key: 'evt-p2' }], has_more: false };
      }
      return { items: initialEvents, has_more: true, next_cursor: 'page-2' };
    });

    const router = createMemoryRouter([{ path: '/usage/events', element: <UsageEventsPage /> }], { initialEntries: ['/usage/events?preset=24h'] });
    const { container } = renderWithOmc(<ThemeProvider><TokenDisplayProvider><RouterProvider router={router} /></TokenDisplayProvider></ThemeProvider>);

    const pagination = () => container.querySelector<HTMLElement>('.request-pagination')!;
    await waitFor(() => expect(pagination().textContent).toContain('Page 1, 2 records'));

    // Connect SSE (`ready` sets liveState = 'live'), then hold the next `/usage/events` fetch
    // and emit a `usage` signal as the demo Worker and live gateway do.
    const liveReadHold = api.hold('GET', '/usage/events');
    act(() => {
      for (const listener of sseListeners.get('ready') ?? []) listener();
      for (const listener of sseListeners.get('usage') ?? []) listener();
    });
    await liveReadHold.arrived;

    // Footer must remain calm: no "Updating", no "Previous results", refresh button not busy,
    // and Next page stays clickable during a background live refresh.
    expect(pagination().textContent).not.toContain('Updating');
    expect(pagination().textContent).not.toContain('Previous results');
    const refreshBtn = screen.getByRole('button', { name: 'Refresh' });
    expect(refreshBtn.getAttribute('aria-busy')).toBe('false');
    const nextBtn = screen.getByRole('button', { name: 'Next' });
    expect((nextBtn as HTMLButtonElement).disabled).toBe(false);

    await act(async () => {
      liveReadHold.release();
      await Promise.resolve();
    });

    // By contrast, navigating to page 2 IS a reader view change and DOES show Updating while pending.
    const nextPageHold = api.hold('GET', '/usage/events');
    fireEvent.click(nextBtn);
    const nextPageRequest = await nextPageHold.arrived;
    expect(nextPageRequest.query.get('cursor')).toBe('page-2');
    await waitFor(() => expect(pagination().textContent).toContain('Updating'));

    nextPageHold.release();
    await waitFor(() => {
      expect(pagination().textContent).toContain('Page 2, 1 records');
      expect(pagination().textContent).not.toContain('Updating');
    });

    for (const limit of [25, 50]) {
      fireEvent.click(screen.getByRole('combobox', { name: 'Page size' }));
      expect(screen.getAllByRole('option').map(option => option.textContent)).toEqual([
        '25 / page', '50 / page', '100 / page', '250 / page', '500 / page',
      ]);
      fireEvent.click(screen.getByRole('option', { name: `${limit} / page` }));
      await waitFor(() => expect(pagination().textContent).toContain('Page 1, 2 records'));
      await waitFor(() => expect(JSON.parse(window.localStorage.getItem('omc:pref:usage_events_view')!)).toEqual(
        expect.objectContaining({ limit }),
      ));
      expect(api.preferenceWrites().filter(write => write.key === 'usage_events_view')).toHaveLength(0);
      expect(api.requests.filter(request => request.path === '/usage/events').at(-1)?.query.get('limit')).toBe(String(limit));
      expect(api.requests.filter(request => request.path === '/usage/events').at(-1)?.query.has('cursor')).toBe(false);
    }
  });

  it('resolves lazy cell tooltip cards on demand for tokens, aliased/substituted models, metered cost, cache rate, and TPS', async () => {
    const richEvent: UsageEvent = {
      ...makeSyntheticEvents(1)[0],
      id: 701,
      event_key: 'evt-lazy-tips',
      model: 'gpt-5-upstream',
      model_alias: 'gpt-5-alias',
      response_model: 'gpt-5-served',
      model_substituted: true,
      latency_ms: 2000,
      ttft_ms: 200,
      cost_usd: 0.042,
      pricing_status: 'priced',
      plugin_usage: { plugin_id: 'workbuddy', name: 'credits', value: 3, unit: 'credits' },
      tokens: {
        input: 1000,
        output: 500,
        reasoning: 100,
        cached: 400,
        cache_read: 400,
        cache_creation: 0,
        total: 1500,
      },
    };
    const api = installOmcApi({
      preferences: {
        omc_models_view: 'call',
        omc_request_model_icons: false,
        omc_display_currency: 'CNY',
        usage_events_view: { preset: '24h', limit: 100, grouping: 'time' },
      },
    });
    api.on('GET', '/usage/ingest-status', () => ({ enabled: true, healthy: true, collector: { mode: 'subscribe', running: true, captured: 1 }, stats: { pending: 0 } }));
    api.on('GET', '/usage/facets', () => ({ facets: Object.fromEntries(USAGE_FACET_KEYS.map(key => [key, []])) }));
    api.on('GET', '/usage/events', () => ({ items: [richEvent], has_more: false }));
    api.on('GET', '/exchange-rates', () => ({
      base_currency: 'USD',
      source: 'frankfurter_v2',
      refresh_interval_hours: 6,
      rates: [{ currency: 'CNY', rate: 7.0, date: '2026-01-01' }],
      updated_at_ms: 1_800_000_000_000,
      attempted_at_ms: 1_800_000_000_000,
      next_refresh_at_ms: 1_800_021_600_000,
      last_error: '',
    }));

    const client = createTestQueryClient();
    const router = createMemoryRouter([{ path: '/usage/events', element: <UsageEventsPage /> }], { initialEntries: ['/usage/events?preset=24h'] });
    const { container } = renderWithOmc(
      <ThemeProvider>
        <CurrencyDisplayProvider>
          <TokenDisplayProvider>
            <RouterProvider router={router} />
          </TokenDisplayProvider>
        </CurrencyDisplayProvider>
      </ThemeProvider>,
      { client },
    );

    await waitFor(() => expect(container.querySelector('.request-row')).not.toBeNull());
    // Lazy rows omit serialized JSON tip cards from the DOM until hovered or focused.
    expect(container.querySelector('[data-request-tooltip-card]')).toBeNull();
    const row = container.querySelector<HTMLElement>('.request-row')!;
    expect(row.dataset.requestEventId).toBe('701');

    const hoverCell = async (selector: string) => {
      const target = row.querySelector<HTMLElement>(selector)!;
      expect(target).not.toBeNull();
      fireEvent.pointerMove(target, { pointerType: 'mouse', clientX: 20, clientY: 20 });
      await waitFor(() => expect(document.querySelector('.request-cell-tooltip')).not.toBeNull(), { timeout: 2000 });
      const text = document.querySelector('.request-cell-tooltip')!.textContent ?? '';
      fireEvent.keyDown(document, { key: 'Escape' });
      await waitFor(() => expect(document.querySelector('.request-cell-tooltip')).toBeNull(), { timeout: 2000 });
      return text;
    };

    const tokensText = await hoverCell('.req-tokens');
    expect(tokensText).toContain('1,500');

    const modelText = await hoverCell('.req-model-name');
    expect(modelText).toContain('gpt-5-alias');
    expect(modelText).toContain('gpt-5-upstream');
    expect(modelText).toContain('gpt-5-served');

    // Open the metered-cost tooltip and verify a background exchange-rate update
    // refreshes the exact open popup node in place without closing or re-hovering.
    const costCell = row.querySelector<HTMLElement>('.req-cost-meter')!;
    fireEvent.pointerMove(costCell, { pointerType: 'mouse', clientX: 20, clientY: 20 });
    await waitFor(() => expect(document.querySelector('.request-cell-tooltip')?.textContent).toContain('¥0.29'), { timeout: 2000 });
    const openPopup = document.querySelector<HTMLElement>('.request-cell-tooltip')!;
    act(() => {
      client.setQueryData(EXCHANGE_RATES_QUERY_KEY, {
        base_currency: 'USD',
        source: 'frankfurter_v2',
        refresh_interval_hours: 6,
        rates: [{ currency: 'CNY', rate: 10.0, date: '2026-01-02' }],
        updated_at_ms: 1_800_000_060_000,
        attempted_at_ms: 1_800_000_060_000,
        next_refresh_at_ms: 1_800_021_660_000,
        last_error: '',
      });
    });
    await waitFor(() => {
      expect(openPopup.isConnected).toBe(true);
      expect(openPopup.textContent).toContain('¥0.42');
    }, { timeout: 2000 });
    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => expect(document.querySelector('.request-cell-tooltip')).toBeNull(), { timeout: 2000 });

    const cacheText = await hoverCell('.req-cache-pill');
    expect(cacheText).toContain('400');

    const tpsText = await hoverCell('.req-tps-val');
    expect(tpsText).toContain('250.00 t/s');
  });

  it('recycles flat virtual list row DOM slots in visual order, cancels recycled arrival animations, and restarts measurement on tall slots', () => {
    const callbacks: ResizeObserverCallback[] = [];
    const observed: Element[] = [];
    const unobserved: Element[] = [];
    vi.stubGlobal(
      'ResizeObserver',
      class {
        constructor(callback: ResizeObserverCallback) {
          callbacks.push(callback);
        }
        observe(target: Element) {
          observed.push(target);
        }
        unobserve(target: Element) {
          unobserved.push(target);
        }
        disconnect() {}
      },
    );

    const startedAnimations: Array<{ target: HTMLElement; cancel: ReturnType<typeof vi.fn> }> = [];
    const animateDescriptor = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'animate');
    Object.defineProperty(HTMLElement.prototype, 'animate', {
      configurable: true,
      writable: true,
      value(this: HTMLElement) {
        const cancel = vi.fn();
        startedAnimations.push({ target: this, cancel });
        return { cancel, addEventListener: vi.fn() } as unknown as Animation;
      },
    });

    try {
      installTouchMatchMedia(false);
      const events = makeSyntheticEvents(80);
      let setHarnessItems: ((next: UsageEvent[]) => void) | undefined;
      function RecycleHarness() {
        const [items, setItems] = useState<UsageEvent[]>(events);
        setHarnessItems = setItems;
        return <StreamHarness items={items} />;
      }
      const { container } = renderWithOmc(<RecycleHarness />);
      const list = container.querySelector<HTMLElement>('.request-list')!;
      Object.defineProperty(list, 'clientHeight', { configurable: true, value: 500 });
      Object.defineProperty(list, 'scrollHeight', { configurable: true, value: 5_760 });

      const initialRows = [...container.querySelectorAll<HTMLElement>('.request-list-item')];
      const initialSlotNodes = new Set(initialRows);
      expect(initialSlotNodes.size).toBeGreaterThan(0);
      const tailNode = container.querySelector<HTMLElement>('.request-list-tail')!;
      expect(observed).toContain(tailNode);

      // Measure the first slot at a non-default height (120px vs 72px default).
      const tallSlot = initialRows[0]!;
      act(() => {
        for (const callback of callbacks) {
          callback(
            [{ target: tallSlot, contentRect: { width: 800, height: 120 } } as unknown as ResizeObserverEntry],
            {} as ResizeObserver,
          );
        }
      });

      // Prepending an arrival starts glide/fade animations without cancelling surviving records' slots.
      const arrival: UsageEvent = { ...events[0], id: 81 };
      act(() => {
        setHarnessItems?.([arrival, ...events]);
      });
      expect(startedAnimations.length).toBeGreaterThan(0);
      for (const entry of startedAnimations) {
        expect(entry.cancel).not.toHaveBeenCalled();
      }
      observed.length = 0;
      unobserved.length = 0;

      // Scrolling deep down reuses existing slot DOM nodes, cancels the previous records' active
      // arrival animations before paint, keeps visual descending ID order immediately for keyboard
      // traversal, and restarts ResizeObserver on the recycled tall slot.
      list.scrollTop = 2_880;
      fireEvent.scroll(list);
      const midSlotNodes = [...container.querySelectorAll<HTMLElement>('.request-list-item')];
      const midSlotSet = new Set(midSlotNodes);
      const reusedCount = midSlotNodes.filter((node) => initialSlotNodes.has(node)).length;
      expect(reusedCount).toBe(initialSlotNodes.size);
      expect(screen.queryByText('row-81')).toBeNull();
      const midIds = screen.getAllByTestId('virtual-req-row').map((el) => Number(el.textContent?.replace('row-', '')));
      for (let i = 1; i < midIds.length; i += 1) {
        expect(midIds[i]).toBe(midIds[i - 1] - 1);
      }
      const recycledAnimated = startedAnimations.filter((entry) => midSlotSet.has(entry.target));
      expect(recycledAnimated.length).toBeGreaterThan(0);
      for (const entry of recycledAnimated) {
        expect(entry.cancel).toHaveBeenCalledTimes(1);
      }
      expect(unobserved).toContain(tallSlot);
      expect(observed).toContain(tallSlot);

      // Returning to the top restores row-81 at index 0.
      list.scrollTop = 0;
      fireEvent.scroll(list);
      expect(screen.getAllByTestId('virtual-req-row')[0].textContent).toBe('row-81');
    } finally {
      if (animateDescriptor) {
        Object.defineProperty(HTMLElement.prototype, 'animate', animateDescriptor);
      } else {
        delete (HTMLElement.prototype as { animate?: unknown }).animate;
      }
    }
  });

  it('ignores auto-collapse wheels while loading or non-overflowing and re-arms top-edge wheel after grouping/scope remount', () => {
    installTouchMatchMedia(false);
    setReducedMotionPreference('on');
    const events = makeSyntheticEvents(80);
    let updateHarness: ((next: { items: UsageEvent[]; isLoading: boolean; grouping?: string }) => void) | undefined;
    function LoadingTransitionHarness() {
      const [state, setState] = useState<{ items: UsageEvent[]; isLoading: boolean; grouping?: string }>({
        items: [],
        isLoading: true,
        grouping: 'time',
      });
      updateHarness = setState;
      return <StreamHarness items={state.items} isLoading={state.isLoading} grouping={state.grouping} />;
    }
    const { container } = renderWithOmc(<LoadingTransitionHarness />);

    const header = container.querySelector<HTMLElement>('.request-collapsible-header')!;
    const scrollArea = container.querySelector<HTMLElement>('.request-table-scroll-area')!;

    // Wheeling down/up while loading must not fold the header or consume the event.
    const loadingDown = new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true });
    act(() => {
      scrollArea.dispatchEvent(loadingDown);
    });
    expect(header.classList.contains('is-collapsed')).toBe(false);
    expect(loadingDown.defaultPrevented).toBe(false);

    // Once loaded with a non-overflowing list (scrollHeight === clientHeight), wheel-down still does not fold.
    act(() => {
      updateHarness?.({ items: events.slice(0, 2), isLoading: false, grouping: 'time' });
    });
    let list = container.querySelector<HTMLElement>('.request-list')!;
    Object.defineProperty(list, 'clientHeight', { configurable: true, value: 500 });
    Object.defineProperty(list, 'scrollHeight', { configurable: true, value: 500 });
    act(() => {
      scrollArea.dispatchEvent(new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true }));
    });
    expect(header.classList.contains('is-collapsed')).toBe(false);

    // Once overflowing records arrive, wheel-down folds the header cleanly.
    act(() => {
      updateHarness?.({ items: events, isLoading: false, grouping: 'time' });
    });
    list = container.querySelector<HTMLElement>('.request-list')!;
    Object.defineProperty(list, 'clientHeight', { configurable: true, value: 500 });
    Object.defineProperty(list, 'scrollHeight', { configurable: true, value: 5_760 });
    act(() => {
      scrollArea.dispatchEvent(new WheelEvent('wheel', { deltaY: 120, bubbles: true, cancelable: true }));
    });
    expect(header.classList.contains('is-collapsed')).toBe(true);

    // Scroll deep down (detaching the top-edge wheel listener), then switch grouping (which remounts the list at 0).
    list.scrollTop = 720;
    fireEvent.scroll(list);
    act(() => {
      updateHarness?.({ items: events, isLoading: false, grouping: 'source' });
    });

    // Top-edge wheel-up must immediately restore the collapsed header on the remounted list.
    act(() => {
      scrollArea.dispatchEvent(new WheelEvent('wheel', { deltaY: -120, bubbles: true, cancelable: true }));
    });
    expect(header.classList.contains('is-collapsed')).toBe(false);
  });

  it('surfaces account_id on API-key request rows and drawer details while omitting it for legacy records', async () => {
    const withAccount: UsageEvent = {
      ...makeSyntheticEvents(1)[0],
      id: 801,
      event_key: 'evt-acct',
      request_id: 'req-acct',
      provider: 'codex',
      auth_type: 'apikey',
      auth_index: 'cx-1',
      account_id: 'team-prod',
      provider_key_mask: 'sk-proj••••••••9999',
    };
    const legacyEvent: UsageEvent = {
      ...makeSyntheticEvents(1)[0],
      id: 802,
      event_key: 'evt-legacy',
      request_id: 'req-legacy',
      provider: 'codex',
      auth_type: 'apikey',
      auth_index: 'cx-2',
    };

    const api = installOmcApi({
      preferences: {
        usage_events_view: { preset: '24h', limit: 100, grouping: 'time' },
      },
    });
    api.on('GET', '/usage/ingest-status', () => ({ enabled: true, healthy: true, collector: { mode: 'subscribe', running: true, captured: 2 }, stats: { pending: 0 } }));
    api.on('GET', '/usage/facets', () => ({
      facets: {
        ...Object.fromEntries(USAGE_FACET_KEYS.map(key => [key, []])),
        account_ids: [{ value: 'team-prod', requests: 1 }],
      },
    }));
    api.on('GET', '/usage/events', () => ({ items: [withAccount, legacyEvent], has_more: false }));
    api.on('GET', '/usage/events/801', () => ({ event: withAccount }));
    api.on('GET', '/usage/events/802', () => ({ event: legacyEvent }));

    const client = createTestQueryClient();
    const router = createMemoryRouter([{ path: '/usage/events', element: <UsageEventsPage /> }], { initialEntries: ['/usage/events?preset=24h'] });
    const { container } = renderWithOmc(
      <ThemeProvider>
        <CurrencyDisplayProvider>
          <TokenDisplayProvider>
            <RouterProvider router={router} />
          </TokenDisplayProvider>
        </CurrencyDisplayProvider>
      </ThemeProvider>,
      { client },
    );

    await waitFor(() => expect(container.querySelectorAll('.request-row')).toHaveLength(2));
    const rows = container.querySelectorAll<HTMLElement>('.request-row');
    expect(within(rows[0]).getByTestId('request-account-id').textContent).toBe('team-prod');
    expect(within(rows[1]).queryByTestId('request-account-id')).toBeNull();

    // Open detail drawer on the v8.1.34+ record -> Account ID appears in overview route badge (with accessible tooltip label) and Raw fields.
    fireEvent.click(rows[0]);
    const dialog = await screen.findByRole('dialog');
    await waitFor(() => expect(dialog.querySelector<HTMLElement>('.req-route-badge[aria-label="Account ID: team-prod"]')).not.toBeNull());
    expect(dialog.querySelector<HTMLElement>('.req-route-badge[aria-label="Account ID: team-prod"]')?.getAttribute('tabindex')).toBe('0');
    fireEvent.click(within(dialog).getByRole('tab', { name: 'Raw fields' }));
    expect(await within(dialog).findByText('Account ID')).toBeTruthy();

    // Switch to the legacy record -> Account ID row is absent in Raw fields.
    fireEvent.click(within(dialog).getByRole('button', { name: 'Next' }));
    await waitFor(() => expect(within(dialog).getByText('req-legacy')).toBeTruthy());
    fireEvent.click(within(dialog).getByRole('tab', { name: 'Raw fields' }));
    expect(within(dialog).queryByText('Account ID')).toBeNull();
  });

  it('shows observed upstream targets beside route facts and keeps legacy records unknown without substituting base URLs', async () => {
    const withTarget = {
      id: 901,
      event_key: 'evt-upstream-901',
      request_id: 'req-upstream-901',
      timestamp_ms: 1_800_000_000_000,
      provider: 'anthropic',
      model: 'claude-sonnet-4-5',
      endpoint: 'POST /v1/chat/completions',
      upstream_origin: 'https://relay.example.com:8443',
      upstream_endpoint: 'POST /v1/messages',
      upstream_transport: 'websocket_relay' as const,
      failed: false,
      generate: true,
      latency_ms: 600,
      has_request_log: false,
      tokens: { input: 50, output: 20, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 70 },
    };
    const legacyRecord: UsageEvent = {
      id: 902,
      event_key: 'evt-upstream-legacy',
      request_id: 'req-upstream-legacy',
      timestamp_ms: 1_800_000_001_000,
      provider: 'anthropic',
      model: 'claude-sonnet-4-5',
      endpoint: 'POST /v1/chat/completions',
      failed: false,
      generate: true,
      latency_ms: 500,
      has_request_log: false,
      tokens: { input: 30, output: 10, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 40 },
    };
    const configuredProviders = [
      { id: 'anthropic', type: 'claude', name: 'Anthropic', base_url: 'https://configured-intent.example.invalid' },
    ];
    installOmcApi({ preferences: { omc_models_view: 'model', omc_request_model_icons: false } });
    const client = createTestQueryClient();
    client.setDefaultOptions({ queries: { retry: false, gcTime: Infinity, staleTime: Infinity } });
    client.setQueryData(['usage-event', 901], { event: withTarget, related_errors: [] });
    client.setQueryData(['usage-event', 902], { event: legacyRecord, related_errors: [] });

    const PagedDrawer = () => {
      const [eventId, setEventId] = React.useState(901);
      return (
        <UsageEventDrawer
          eventId={eventId}
          events={[withTarget, legacyRecord]}
          onSelectEvent={setEventId}
          credentials={new Map()}
          configuredProviders={configuredProviders}
          onClose={() => undefined}
        />
      );
    };
    renderWithOmc(<TokenDisplayProvider><PagedDrawer /></TokenDisplayProvider>, { client });

    // Present target appears in the Overview Route card with mono identifiers and localized transport.
    const overviewTarget = await screen.findByTestId('detail-upstream-target');
    const originEl = within(overviewTarget).getByText('https://relay.example.com:8443');
    const endpointEl = within(overviewTarget).getByText('POST /v1/messages');
    expect(originEl.className).toContain('terminal-mono');
    expect(originEl.getAttribute('dir')).toBe('ltr');
    expect(endpointEl.className).toContain('terminal-mono');
    expect(endpointEl.getAttribute('dir')).toBe('ltr');
    expect(within(overviewTarget).getByText('WebSocket relay')).toBeTruthy();

    // Raw fields tab also lists all three upstream fields with mono identifiers.
    fireEvent.click(screen.getByRole('tab', { name: 'Raw fields' }));
    const rawPanel = await screen.findByRole('tabpanel', { name: 'Raw fields' });
    const rawOrigin = within(rawPanel).getByText('https://relay.example.com:8443');
    const rawEndpoint = within(rawPanel).getByText('POST /v1/messages');
    expect(rawOrigin.className).toContain('terminal-mono');
    expect(rawOrigin.getAttribute('dir')).toBe('ltr');
    expect(rawEndpoint.className).toContain('terminal-mono');
    expect(rawEndpoint.getAttribute('dir')).toBe('ltr');
    expect(within(rawPanel).getByText('WebSocket relay')).toBeTruthy();

    // Legacy / absent record keeps Raw fields honest ("Not captured"), omits Overview target,
    // and never substitutes the provider's configured base URL.
    fireEvent.click(screen.getByTestId('drawer-next'));
    await waitFor(() => expect(screen.getByText('req-upstream-legacy')).toBeTruthy());
    const rawOriginRow = within(rawPanel).getByText('Upstream origin').parentElement!;
    expect(within(rawOriginRow).getByText('Not captured')).toBeTruthy();
    const rawEndpointRow = within(rawPanel).getByText('Upstream endpoint').parentElement!;
    expect(within(rawEndpointRow).getByText('Not captured')).toBeTruthy();
    const rawTransportRow = within(rawPanel).getByText('Upstream transport').parentElement!;
    expect(within(rawTransportRow).getByText('Not captured')).toBeTruthy();
    expect(screen.queryByText(/configured-intent\.example\.invalid/)).toBeNull();

    fireEvent.click(screen.getByRole('tab', { name: 'Overview' }));
    expect(screen.queryByTestId('detail-upstream-target')).toBeNull();
    expect(screen.queryByText(/configured-intent\.example\.invalid/)).toBeNull();
  });
});

describe('A Playground turn opens its own request record in place', () => {
  const requestID = '01a2b806-8d9b-76fc-869d-fe0f855d8a50';
  const turnEnded = (endedAt: number): Turn => {
    const user = { role: 'user' as const, content: [{ type: 'text' as const, text: 'hello' }] };
    return {
      id: 'turn', request: { model: 'fixture-model', client_key_fingerprint: 'fingerprint', messages: [user] }, user, reply: 'hi',
      status: 'success', startedAt: endedAt - 1_000, endedAt, durationMS: 1_000, requestID, keyLabel: 'key', events: [], eventBytes: 0, isTruncated: false,
    };
  };
  const renderTurn = (turn: Turn) => {
    const api = installOmcApi({ preferences: { omc_models_view: 'model' } });
    const items: Partial<UsageEvent>[] = [];
    const record = {
      id: 77, event_key: 'turn', request_id: requestID, timestamp_ms: turn.startedAt, provider: 'claude', model: 'fixture-model', failed: false,
      generate: true, latency_ms: 1_000, has_request_log: false,
      tokens: { input: 1, output: 1, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 2 },
    };
    api.on('GET', '/usage/events', () => ({ items: [...items], has_more: false }));
    api.on('GET', '/usage/events/77', () => ({ event: record, related_errors: [] }));
    renderWithOmc(<TokenDisplayProvider><TurnRecordDrawer turn={turn} onClose={() => undefined} /></TokenDisplayProvider>);
    return { api, arrive: () => items.push(record) };
  };
  afterEach(() => { vi.useRealTimers(); });

  it('waits for the record of a turn that has only just finished', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { api, arrive } = renderTurn(turnEnded(Date.now()));
    expect(await screen.findByText("Waiting for this request's record to arrive")).toBeTruthy();
    arrive();
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    expect(await screen.findByText(requestID)).toBeTruthy();
    const lookup = api.requests.find((request) => request.path === '/usage/events');
    expect(lookup?.query.get('request_id')).toBe(requestID);
  });

  it('says an older record is missing and finds it on retry', async () => {
    const { arrive } = renderTurn(turnEnded(Date.now() - 3_600_000));
    expect(await screen.findByText('No record found for this request')).toBeTruthy();
    arrive();
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(await screen.findByText(requestID)).toBeTruthy();
  });
});
