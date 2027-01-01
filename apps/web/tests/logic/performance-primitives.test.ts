import assert from 'node:assert/strict';
import React from 'react';
import { MutationObserver, QueryClient, QueryObserver } from '@tanstack/react-query';
import { test } from 'vitest';
import { lineSlotChildren } from '../../src/shared/components/ui/line-slot.tsx';

import { ApiError } from '../../src/shared/api/client.ts';
import { MUTATION_KEYS, QUERY_KEYS } from '../../src/shared/api/queryKeys.ts';
import {
  createStateLiveChannel,
  parseStateSyncEvent,
  resolveStateEventsURL,
  type MinimalEventSource,
  type StateSyncEvent,
} from '../../src/shared/api/stateLive.ts';
import { buildOptimisticMutationOptions, defineOptimisticTarget } from '../../src/shared/hooks/optimisticMutation.ts';
import { reconcileStateSyncEvent, type StateVersionTracker } from '../../src/shared/hooks/useEventSource.ts';
import {
  createRouteScopedQueryClient,
  invalidateQueriesSilently,
  isQueryProgressWork,
  queryProgressSource,
} from '../../src/shared/utils/progressSources.ts';
import { createProgressController, type ProgressPresentation } from '../../src/shared/utils/progressController.ts';
import type { ProgressSource } from '../../src/shared/utils/progressTasks.ts';

import {
  HOT_ACTIVITY_ROUTES,
  PINNED_HOT_ROUTES,
  createCoalescedSignalGate,
  createFrameBudgetScheduler,
  createResizeObserverHub,
  createRouteRegistry,
  createRouteTransitionStore,
  createStreamStore,
  defineSwrQuery,
  invalidateSwrScopes,
  reconcileHotRouteSlots,
  type ObservedBoxSize,
} from '../../src/shared/performance/index.ts';
import {
  buildMonotoneSparkline,
  fitSparklineDomain,
  resolveSparklineIndex,
  sparklineViewBoxToHostX,
} from '../../src/shared/charts/monotoneSparkline.ts';
import { getIdentityDirectoryProjection } from '../../src/shared/hooks/useIdentityDirectory.ts';
import type { IdentityDirectoryResponse } from '../../src/shared/types/identityDirectory.ts';
import { dashboardWidgetSpec } from '../../src/shared/types/dashboardLayout.ts';
import { consumeWheel, installScrollSmoothing, isDiscreteWheel, keyScrollFor, pageDistance, routeWheel, WHEEL_LATCH_MS, type WheelSample } from '../../src/shared/utils/scrollSmoothing.ts';
import {
  buildGroupedOffsetsCache,
  buildGroupSegments,
  buildPrefixOffsets,
  computeGroupedVirtualWindow,
  computeGroupedVirtualWindowFromCache,
  computeVirtualWindow,
  computeVirtualWindowFromOffsets,
  isScrollInsideBand,
  updatePrefixOffsetsFrom,
} from '../../src/features/usage/components/requestVirtualWindow.ts';
import { formatRequestTimestamp, formatRequestTimestampWithIso } from '../../src/features/usage/components/requestTimestamp.ts';
import { configureTimeZone } from '../../src/shared/utils/time.ts';
import { isSameDrawing } from '../../src/shared/charts/useChartMorph.ts';
import {
  columnAt,
  columnBox,
  evenTickIndices,
  fitTicks,
  layoutColumns,
  niceAxis,
  readoutLeft,
  dockedReadoutLeft,
  segmentAt,
  stepColumn,
  stepSegment,
} from '../../src/shared/charts/stackedColumnsLayout.ts';
import { isSameReadout } from '../../src/shared/components/common/RollingNumber.tsx';
import { PAGE_SKELETON_REGISTRY } from '../../src/shared/components/common/PageLoading.tsx';
import {
  ROUTE_DESCRIPTORS,
  consoleRouteRegistry,
  prefetchLandingRouteData,
  retryTrendsQuery,
  trendsQuotaParamsFromSearch,
} from '../../src/routePreload.ts';
import { readTrendsView, trendsQuotaParams } from '../../src/features/trends/trendsLogic.ts';
import { buildNavGroupSpecs } from '../../src/shared/types/sidebarNav.ts';
import { dashboardHeatmapSwr } from '../../src/features/dashboard/components/dashboardQueries.ts';
import { createVisibleClock } from '../../src/shared/types/visibleClock.ts';

test('frame scheduler separates priority tiers across slices, caps per-slice jobs, and yields across frames', () => {
  let clock = 0;
  let hidden = false;
  let transitioning = false;
  const slices: Array<() => void> = [];
  const executed: string[] = [];
  let batches = 0;

  const scheduler = createFrameBudgetScheduler({
    frameBudgetMs: 8,
    maxJobsPerSlice: 2,
    now: () => clock,
    isHidden: () => hidden,
    isTransitionPending: () => transitioning,
    batchUpdates: (run) => {
      batches += 1;
      run();
    },
    scheduleSlice: (run) => {
      slices.push(run);
      return () => {
        const idx = slices.indexOf(run);
        if (idx >= 0) slices.splice(idx, 1);
      };
    },
  });

  scheduler.schedule('p2', () => {
    clock += 1;
    executed.push('p2-a');
  });
  const cancelCancelled = scheduler.schedule('p1', () => {
    executed.push('cancelled');
  });
  scheduler.schedule('p1', () => {
    clock += 1;
    executed.push('p1-a');
  });
  scheduler.schedule('p1', () => {
    clock += 1;
    executed.push('p1-b');
  });
  scheduler.schedule('p1', () => {
    clock += 1;
    executed.push('p1-c');
  });
  scheduler.schedule('p0', () => {
    clock += 1;
    executed.push('p0-a');
  });
  cancelCancelled();

  assert.equal(slices.length, 1);
  // Slice 1 runs p0-a and stops at the p0 -> p1 tier boundary without dequeuing p1-a.
  slices.shift()!();
  assert.deepEqual(executed, ['p0-a']);
  assert.equal(batches, 1);
  assert.equal(slices.length, 1);

  // Slice 2 runs at most maxJobsPerSlice (2) jobs from p1 in FIFO order, keeping p1-c queued.
  slices.shift()!();
  assert.deepEqual(executed, ['p0-a', 'p1-a', 'p1-b']);
  assert.equal(batches, 2);
  assert.equal(slices.length, 1);

  // While a route transition is pending, p1/p2 work yields while p0 still runs immediately.
  transitioning = true;
  scheduler.schedule('p0', () => {
    clock += 1;
    executed.push('p0-urgent');
  });
  slices.shift()!();
  assert.deepEqual(executed, ['p0-a', 'p1-a', 'p1-b', 'p0-urgent']);
  assert.equal(scheduler.pendingCount('p1'), 1);
  assert.equal(scheduler.pendingCount('p2'), 1);
  assert.equal(slices.length, 0, 'no idle spin while transition blocks p1/p2');

  // Completing the transition resumes p1-c, then yields at the p1 -> p2 boundary for p2-a.
  hidden = true;
  transitioning = false;
  scheduler.poke();
  assert.equal(slices.length, 0);

  hidden = false;
  scheduler.poke();
  assert.equal(slices.length, 1);
  slices.shift()!();
  assert.deepEqual(executed, ['p0-a', 'p1-a', 'p1-b', 'p0-urgent', 'p1-c']);
  assert.equal(slices.length, 1);
  slices.shift()!();
  assert.deepEqual(executed, ['p0-a', 'p1-a', 'p1-b', 'p0-urgent', 'p1-c', 'p2-a']);
  assert.equal(scheduler.pendingCount(), 0);
  scheduler.dispose();
});

test('resize observer hub multiplexes one observer, delivers cached size to late peers, and freezes during transitions', () => {
  let observeCalls = 0;
  let unobserveCalls = 0;
  let disconnectCalls = 0;
  let transitioning = false;
  const transitionListeners = new Set<() => void>();
  const frames: Array<FrameRequestCallback> = [];
  let observerCallback: ResizeObserverCallback | undefined;

  const hub = createResizeObserverHub({
    createObserver: (cb) => {
      observerCallback = cb;
      return {
        observe: () => { observeCalls += 1; },
        unobserve: () => { unobserveCalls += 1; },
        disconnect: () => { disconnectCalls += 1; },
      };
    },
    requestFrame: (cb) => {
      frames.push(cb);
      return frames.length;
    },
    cancelFrame: () => undefined,
    isTransitionPending: () => transitioning,
    subscribeTransition: (listener) => {
      transitionListeners.add(listener);
      return () => transitionListeners.delete(listener);
    },
  });

  const target = {} as Element;
  const seenA: ObservedBoxSize[] = [];
  const seenB: ObservedBoxSize[] = [];

  const unsubA = hub.observe(target, (size) => seenA.push(size), { epsilonPx: 1, freezeOnTransition: true });
  assert.equal(observeCalls, 1);
  assert.equal(hub.observedElementCount(), 1);

  const emitResize = (width: number, height: number) => {
    observerCallback?.(
      [{ target, contentRect: { width, height } as DOMRectReadOnly } as ResizeObserverEntry],
      {} as ResizeObserver,
    );
  };

  // Initial measurement delivers; 0x0 and sub-epsilon jitter are ignored for default subscribers,
  // while allowZeroHeight subscribers receive positive-width, zero-height boxes without affecting peers.
  emitResize(0, 0);
  assert.equal(seenA.length, 0);
  const zeroHeightSeen: ObservedBoxSize[] = [];
  const unsubZeroH = hub.observe(target, (size) => zeroHeightSeen.push(size), { allowZeroHeight: true });
  emitResize(480, 0);
  assert.equal(seenA.length, 0, 'default subscribers still ignore height === 0');
  assert.deepEqual(zeroHeightSeen, [{ width: 480, height: 0 }], 'allowZeroHeight subscriber receives width with 0 height');
  unsubZeroH();

  emitResize(480, 220);
  emitResize(480.4, 220.2);
  assert.deepEqual(seenA, [{ width: 480, height: 220 }]);

  // Second subscriber on the same element reuses the single observer and receives the known box on next frame.
  const unsubB = hub.observe(target, (size) => seenB.push(size), { freezeOnTransition: false });
  assert.equal(observeCalls, 1);
  assert.equal(frames.length, 1);
  frames.shift()!(16);
  assert.deepEqual(seenB, [{ width: 480.4, height: 220.2 }]);

  // During a pending route transition, frozen subscriber A defers while unfrozen B updates immediately.
  transitioning = true;
  emitResize(640, 260);
  assert.deepEqual(seenA, [{ width: 480, height: 220 }]);
  assert.deepEqual(seenB, [{ width: 480.4, height: 220.2 }, { width: 640, height: 260 }]);

  // Ending the transition flushes the latest deferred box to subscriber A on the next animation frame.
  transitioning = false;
  for (const listener of transitionListeners) listener();
  assert.equal(frames.length, 1);
  frames.shift()!(32);
  assert.deepEqual(seenA, [{ width: 480, height: 220 }, { width: 640, height: 260 }]);

  unsubA();
  assert.equal(unobserveCalls, 0);
  unsubB();
  assert.equal(unobserveCalls, 1);
  assert.equal(disconnectCalls, 1);
  assert.equal(hub.observedElementCount(), 0);
});

test('stream store bounds ring buffer, coalesces bursts per frame, and pauses while hidden', () => {
  let clock = 100;
  let visible = true;
  const visibilityListeners = new Set<() => void>();
  const frames: Array<() => void> = [];

  const store = createStreamStore<number, { items: number[]; dropped: number }>({
    initialState: { items: [], dropped: 0 },
    maxBufferSize: 3,
    now: () => clock,
    isVisible: () => visible,
    onVisibilityChange: (listener) => {
      visibilityListeners.add(listener);
      return () => visibilityListeners.delete(listener);
    },
    requestFrame: (cb) => {
      frames.push(cb);
      return frames.length;
    },
    cancelFrame: () => undefined,
    reduce: (state, batch, dropped) => ({
      items: [...state.items, ...batch],
      dropped: state.dropped + dropped,
    }),
  });

  let notifications = 0;
  const unsub = store.subscribe(() => { notifications += 1; });

  // Five pushes in one frame keep the newest 3 and record 2 dropped items, committing once.
  store.pushMany([1, 2, 3, 4]);
  store.push(5);
  assert.equal(frames.length, 1);
  assert.equal(notifications, 0);

  frames.shift()!();
  assert.deepEqual(store.getSnapshot(), { items: [3, 4, 5], dropped: 2 });
  assert.equal(notifications, 1);

  // Hidden pushes accumulate without scheduling rAF until visibility returns.
  visible = false;
  clock += 50;
  store.pushMany([6, 7]);
  assert.equal(frames.length, 0);
  assert.equal(store.pendingCount(), 2);

  visible = true;
  for (const listener of visibilityListeners) listener();
  assert.equal(frames.length, 1);
  frames.shift()!();
  assert.deepEqual(store.getSnapshot(), { items: [3, 4, 5, 6, 7], dropped: 2 });

  unsub();
  store.dispose();
});

test('coalesced signal gate fires immediately when idle and coalesces 25Hz SSE bursts without overlapping fetches', () => {
  let clock = 1_000;
  let busy = false;
  let visible = true;
  let emitted = 0;
  const timers: Array<{ ms: number; cb: () => void }> = [];

  const gate = createCoalescedSignalGate({
    coalesceMs: 250,
    now: () => clock,
    isBusy: () => busy,
    isVisible: () => visible,
    setTimer: (cb, ms) => {
      const entry = { ms, cb };
      timers.push(entry);
      return entry;
    },
    clearTimer: (handle) => {
      const idx = timers.indexOf(handle as { ms: number; cb: () => void });
      if (idx >= 0) timers.splice(idx, 1);
    },
    onEmit: () => {
      emitted += 1;
    },
  });

  // First signal after idle emits synchronously at 0ms latency.
  gate.onSignal();
  assert.equal(emitted, 1);

  // Twenty rapid SSE signals over 200ms while fetch is busy coalesce into a single pending flush.
  busy = true;
  for (let i = 0; i < 20; i += 1) {
    clock += 10;
    gate.onSignal();
  }
  assert.equal(emitted, 1, 'no overlapping emissions while busy or inside coalesce window');

  // Fetch settles at +200ms (50ms remaining in 250ms coalesce window) -> schedules one trailing timer.
  busy = false;
  gate.onSettled();
  assert.equal(emitted, 1);
  assert.equal(timers.length, 1);
  assert.equal(timers[0].ms, 50);

  // If the tab goes hidden before the trailing timer fires, pending stays queued until visible again.
  visible = false;
  clock += 50;
  timers.shift()!.cb();
  assert.equal(emitted, 1, 'hidden tab defers trailing flush');

  visible = true;
  clock += 300;
  gate.onVisibilityChange();
  assert.equal(emitted, 2, 'foregrounding flushes held signal immediately without waiting for fallback poll');
  gate.reset();
});

test('SWR query contract prevents stale out-of-order snapshot rollbacks and scopes tag invalidation', async () => {
  const queryClient = new QueryClient();
  let calls = 0;

  const contract = defineSwrQuery<{ window: string }, { revision: number; window: string }>({
    scope: 'perf-test-dashboard',
    tags: ['perf-test-usage'],
    staleTime: 30_000,
    placeholderStrategy: 'sameScope',
    key: (params) => ['perf-test-dashboard', params.window] as const,
    fetcher: async (params) => {
      calls += 1;
      return { revision: calls, window: params.window };
    },
  });

  await contract.prefetch(queryClient, { window: 'preset=1h' });
  assert.deepEqual(contract.readSnapshot(queryClient, { window: 'preset=1h' }), {
    revision: 1,
    window: 'preset=1h',
  });

  // Monotonic guard rejects an older out-of-order response from overwriting revision 5.
  contract.writeSnapshot(queryClient, { window: 'preset=1h' }, { revision: 5, window: 'preset=1h' });
  contract.writeSnapshot(
    queryClient,
    { window: 'preset=1h' },
    { revision: 2, window: 'preset=1h' },
    (current, candidate) => !current || (candidate?.revision ?? 0) >= current.revision,
  );
  assert.equal(contract.readSnapshot(queryClient, { window: 'preset=1h' })?.revision, 5);

  queryClient.setQueryData(['perf-test-usage', 'untagged'], { ok: true });
  await invalidateSwrScopes(queryClient, 'perf-test-usage');
  const state = queryClient.getQueryState(['perf-test-dashboard', 'preset=1h']);
  const directScopeState = queryClient.getQueryState(['perf-test-usage', 'untagged']);
  assert.equal(state?.isInvalidated, true);
  assert.equal(directScopeState?.isInvalidated, true);
  queryClient.clear();
});

test('route transition store reaches zero after overlapping transition starts before a prior settle frame runs', () => {
  const frames: Array<() => void> = [];
  let notifications = 0;
  const store = createRouteTransitionStore({
    requestFrame: (cb) => {
      frames.push(cb);
      return frames.length;
    },
    pokeScheduler: () => undefined,
  });
  const unsub = store.subscribe(() => { notifications += 1; });

  const releaseA = store.markTransitionStart();
  assert.equal(store.isPending(), true);
  assert.equal(notifications, 1);

  releaseA();
  // Start B before A's scheduled settle frame runs.
  const releaseB = store.markTransitionStart();
  assert.equal(store.isPending(), true);
  assert.equal(notifications, 1, 'no premature idle notification between A and B');

  // A's settle frame decrements 2 -> 1; store stays pending while B is active.
  frames.shift()!();
  assert.equal(store.isPending(), true);

  // B releases and its settle frame decrements 1 -> 0.
  releaseB();
  frames.shift()!();
  assert.equal(store.isPending(), false);
  assert.equal(notifications, 2);
  unsub();
});

test('route registry resolves exact and prefix routes, respects intent cooldown, and prewarms critical/high routes on idle', async () => {
  let now = 500;
  const loaded: string[] = [];
  const prefetched: string[] = [];
  const idleCallbacks: Array<() => void> = [];

  const registry = createRouteRegistry(
    [
      {
        path: '/dashboard',
        priority: 'critical',
        preloadChunk: async () => { loaded.push('/dashboard'); },
        prefetchData: async () => { prefetched.push('/dashboard'); },
      },
      {
        path: '/insights',
        priority: 'high',
        preloadChunk: async () => { loaded.push('/insights'); },
        prefetchData: async () => { prefetched.push('/insights'); },
      },
      {
        path: '/plugin-pages/',
        matchPrefix: true,
        priority: 'normal',
        preloadChunk: async () => { loaded.push('/plugin-pages/'); },
      },
    ],
    {
      intentCooldownMs: 2_000,
      now: () => now,
      scheduleIdle: (cb) => {
        idleCallbacks.push(cb);
        return () => {
          const idx = idleCallbacks.indexOf(cb);
          if (idx >= 0) idleCallbacks.splice(idx, 1);
        };
      },
    },
  );

  assert.equal(registry.resolve('/plugin-pages/demo/0')?.path, '/plugin-pages/');
  assert.equal(registry.resolve('/')?.path, '/dashboard');
  assert.equal(registry.resolve('/insights/?range=7d')?.path, '/insights');

  const queryClient = new QueryClient();
  registry.warmIntent('/insights?metric=tokens', { queryClient, pathname: '/insights', timeZone: 'UTC' });
  registry.warmIntent('/insights', { queryClient, pathname: '/insights', timeZone: 'UTC' });
  assert.deepEqual(prefetched, ['/insights'], 'intent cooldown suppresses duplicate data prefetches during hover sweep');

  now += 2_500;
  registry.warmIntent('/insights', { queryClient, pathname: '/insights', timeZone: 'UTC' });
  assert.deepEqual(prefetched, ['/insights', '/insights']);

  loaded.length = 0;
  const cancelIdle = registry.scheduleIdlePrewarm('/dashboard');
  while (idleCallbacks.length > 0) idleCallbacks.shift()!();
  assert.deepEqual(loaded, ['/insights'], 'idle prewarm skips active route and normal-priority plugin routes');
  cancelIdle();

  // Mobile/constrained devices skip speculative idle prewarming completely.
  loaded.length = 0;
  const mobileRegistry = createRouteRegistry(
    [
      {
        path: '/dashboard',
        priority: 'critical',
        preloadChunk: async () => { loaded.push('/dashboard'); },
      },
      {
        path: '/insights',
        priority: 'high',
        preloadChunk: async () => { loaded.push('/insights'); },
      },
    ],
    {
      canIdlePrewarm: () => false,
      scheduleIdle: (cb) => {
        idleCallbacks.push(cb);
        return () => undefined;
      },
    },
  );
  const cancelMobileIdle = mobileRegistry.scheduleIdlePrewarm('/dashboard');
  while (idleCallbacks.length > 0) idleCallbacks.shift()!();
  assert.deepEqual(loaded, [], 'constrained/mobile devices skip background idle prewarm');
  cancelMobileIdle();
  queryClient.clear();
});

test('live routing widget is available on mobile viewports and supports half-to-full spans', () => {
  const spec = dashboardWidgetSpec('routing');
  assert.equal(Boolean(spec.isPhoneOmitted), false);
  assert.deepEqual(spec.spans, [2, 3, 4]);
});

function makeWheelSample(overrides: Partial<WheelSample> = {}): WheelSample {
  return {
    deltaMode: 0,
    deltaX: 0,
    deltaY: 100,
    wheelDeltaY: -120,
    ctrlKey: false,
    shiftKey: false,
    altKey: false,
    metaKey: false,
    ...overrides,
  };
}

test('isDiscreteWheel recognizes mouse notches at 1x and fractional HiDPI scales without smoothing trackpads', () => {
  assert.equal(isDiscreteWheel(makeWheelSample(), { isApple: false, devicePixelRatio: 1 }), true);
  // Chromium divides legacy wheelDeltaY by fractional display scales (125%, 150%, 175%) and truncates.
  assert.equal(
    isDiscreteWheel(makeWheelSample({ wheelDeltaY: -96, deltaY: 100 }), { isApple: false, devicePixelRatio: 1.25 }),
    true,
  );
  assert.equal(
    isDiscreteWheel(makeWheelSample({ wheelDeltaY: -192, deltaY: 200 }), { isApple: false, devicePixelRatio: 1.25 }),
    true,
  );
  assert.equal(
    isDiscreteWheel(makeWheelSample({ wheelDeltaY: -80, deltaY: 100 }), { isApple: false, devicePixelRatio: 1.5 }),
    true,
  );
  assert.equal(
    isDiscreteWheel(makeWheelSample({ wheelDeltaY: -68, deltaY: 100 }), { isApple: false, devicePixelRatio: 1.75 }),
    true,
  );
  // Line/page delta modes are always discrete steps.
  assert.equal(
    isDiscreteWheel(makeWheelSample({ deltaMode: 1, deltaY: 3, wheelDeltaY: undefined }), { isApple: true }),
    true,
  );

  // Continuous trackpad streams, small sub-line deltas, Apple pixel streams, horizontal pans, and zoom stay native.
  assert.equal(
    isDiscreteWheel(makeWheelSample({ wheelDeltaY: -18, deltaY: 14.5 }), { isApple: false, devicePixelRatio: 1.25 }),
    false,
  );
  assert.equal(
    isDiscreteWheel(makeWheelSample({ wheelDeltaY: -96, deltaY: 24 }), { isApple: false, devicePixelRatio: 1.25 }),
    false,
  );
  assert.equal(isDiscreteWheel(makeWheelSample(), { isApple: true, devicePixelRatio: 2 }), false);
  assert.equal(isDiscreteWheel(makeWheelSample({ deltaX: 8 }), { isApple: false, devicePixelRatio: 1 }), false);
  assert.equal(isDiscreteWheel(makeWheelSample({ ctrlKey: true }), { isApple: false, devicePixelRatio: 1 }), false);
});

test('a turning wheel stays with the scroller it started on until it pauses or leaves it', () => {
  // The page contains the list; the pointer is over the list in every case but the last.
  const route = (
    latch: { scroller: string; at: number } | null,
    timeStamp: number,
    { canMove = ['page', 'list'], over = ['page', 'list'] }: { canMove?: string[]; over?: string[] } = {},
  ) => routeWheel(latch, timeStamp, {
    isOver: (scroller) => over.includes(scroller),
    canMove: (scroller) => canMove.includes(scroller),
    nearest: () => ['list', 'page'].find((scroller) => over.includes(scroller) && canMove.includes(scroller)) ?? null,
  });

  // A page scroll crossing the list carries on moving the page.
  assert.deepEqual(route({ scroller: 'page', at: 1000 }, 1100), { kind: 'latched', scroller: 'page' });
  // A spin that ran the list to its end stops there rather than carrying on into the page.
  assert.deepEqual(route({ scroller: 'list', at: 1000 }, 1100, { canMove: ['page'] }), { kind: 'hold', scroller: 'list' });
  // After a pause the wheel starts afresh from what is under the pointer: the list, or past its end the page.
  assert.deepEqual(route({ scroller: 'page', at: 1000 }, 1000 + WHEEL_LATCH_MS), { kind: 'fresh', scroller: 'list' });
  assert.deepEqual(route({ scroller: 'list', at: 1000 }, 1000 + WHEEL_LATCH_MS, { canMove: ['page'] }), { kind: 'fresh', scroller: 'page' });
  // A pointer that has left the bound scroller has started a new scroll as well.
  assert.deepEqual(route({ scroller: 'list', at: 1000 }, 1100, { over: ['page'] }), { kind: 'fresh', scroller: 'page' });
  assert.deepEqual(route(null, 1000, { canMove: [] }), { kind: 'none' });
});

test('pageDistance and keyScrollFor step by the unoccluded scroller height when scroll-padding-bottom is present', () => {
  // With clientHeight = 700 and 200px occluded by the expanded header, only 500px of rows are visible:
  // PageDown steps 460px (500 - 40) rather than 660px (700 - 40), so no rows are skipped.
  assert.equal(pageDistance(700, 200), 460);
  assert.deepEqual(keyScrollFor('PageDown', false, 700 - 200), { by: 460 });
});

test('optimistic mutation updates cache synchronously, rolls back on error, and invalidates only when final concurrent mutation settles', async () => {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const cacheKey = ['test-optimistic-toggle'] as const;
  const mutationKey = ['mutation', 'test-optimistic-toggle'] as const;
  queryClient.setQueryData(cacheKey, { enabled: false });

  const resolvers: Array<() => void> = [];
  let finalSettledCount = 0;

  const makeObserver = () =>
    new MutationObserver(
      queryClient,
      buildOptimisticMutationOptions<void, Error, boolean>(queryClient, {
        mutationKey,
        mutationFn: () =>
          new Promise<void>((resolve) => {
            resolvers.push(resolve);
          }),
        targets: [
          defineOptimisticTarget<boolean, { enabled: boolean }>(cacheKey, (_prev, enabled) => ({
            enabled,
          })),
        ],
        onFinalSettled: () => {
          finalSettledCount += 1;
        },
      }),
    );

  // Fire two rapid consecutive clicks (true -> false) before either network request resolves.
  const firstClick = makeObserver().mutate(true);
  // Optimistic setQueryData runs synchronously in 0 ticks (before any await)!
  assert.deepEqual(queryClient.getQueryData(cacheKey), { enabled: true });

  const secondClick = makeObserver().mutate(false);
  assert.deepEqual(queryClient.getQueryData(cacheKey), { enabled: false });

  // Flush microtasks so cancelQueries().then(...) advances into mutationFn and populates resolvers[].
  for (let tick = 0; tick < 6 && resolvers.length < 2; tick += 1) {
    await Promise.resolve();
  }
  assert.equal(resolvers.length, 2, 'both concurrent mutations entered mutationFn');

  // Reset invalidation flag before resolving the first mutation while the second is still active.
  await queryClient.invalidateQueries({ queryKey: cacheKey, refetchType: 'none' });
  queryClient.setQueryData(cacheKey, { enabled: false });

  // Resolve click 1 first: click 2 is still in flight (isMutating === 2), so invalidation MUST NOT fire.
  resolvers[0]!();
  await firstClick;
  assert.equal(finalSettledCount, 0, 'intermediate mutation settlement must not trigger final invalidation');
  assert.deepEqual(queryClient.getQueryData(cacheKey), { enabled: false }, 'second click state remains intact without flicker');

  // Resolve click 2 (last in queue, isMutating === 1): invalidation now fires once.
  resolvers[1]!();
  await secondClick;
  assert.equal(finalSettledCount, 1, 'final concurrent mutation triggers exactly one settle invalidation');
  assert.equal(queryClient.getQueryState(cacheKey)?.isInvalidated, true);

  // Verify atomic rollback on error.
  queryClient.setQueryData(cacheKey, { enabled: false });
  let capturedErrorMessage = '';
  const failingObserver = new MutationObserver(
    queryClient,
    buildOptimisticMutationOptions<void, Error, boolean>(queryClient, {
      mutationKey,
      mutationFn: async () => {
        assert.deepEqual(queryClient.getQueryData(cacheKey), { enabled: true }, 'optimistic state is visible while pending');
        throw new Error('upstream rejected toggle');
      },
      targets: [
        defineOptimisticTarget<boolean, { enabled: boolean }>(cacheKey, (_prev, enabled) => ({
          enabled,
        })),
      ],
      onError: (err) => {
        capturedErrorMessage = err.message;
      },
    }),
  );

  await assert.rejects(() => failingObserver.mutate(true));
  assert.deepEqual(queryClient.getQueryData(cacheKey), { enabled: false }, 'failed mutation rolls back to previous snapshot');
  assert.equal(capturedErrorMessage, 'upstream rejected toggle');
  queryClient.clear();
});

test('state SSE channel suspends when hidden and reconcileStateSyncEvent applies sync_error rollback while guarding active mutations', async () => {
  const queryClient = new QueryClient();
  let isVisible = true;
  let visibilityHandler: (() => void) | undefined;
  const listenersByType = new Map<string, Array<(evt: MessageEvent<string> | Event) => void>>();
  let closedCount = 0;
  const openedUrls: string[] = [];
  const scheduledTimers = new Map<number, () => void>();
  let nextTimerId = 1;

  const fakeSource: MinimalEventSource = {
    readyState: 1,
    addEventListener: (type, fn) => {
      const list = listenersByType.get(type) ?? [];
      list.push(fn);
      listenersByType.set(type, list);
    },
    close: () => {
      closedCount += 1;
    },
  };

  const channel = createStateLiveChannel({
    createSource: (url) => {
      openedUrls.push(url);
      return fakeSource;
    },
    url: () => '/api/events',
    isVisible: () => isVisible,
    onVisibilityChange: (handler) => {
      visibilityHandler = handler;
      return () => {
        visibilityHandler = undefined;
      };
    },
    setTimer: (handler) => {
      const id = nextTimerId++;
      scheduledTimers.set(id, handler);
      return id;
    },
    clearTimer: (timer) => {
      scheduledTimers.delete(timer as number);
    },
  });

  const received: StateSyncEvent[] = [];
  const tracker: StateVersionTracker = { lastVersion: 0 };
  const syncErrors: string[] = [];

  const unsub = channel.subscribe({
    onEvent: (evt) => {
      received.push(evt);
    },
  });
  assert.deepEqual(openedUrls, ['/api/events']);

  const emitFrame = (type: string, data: unknown) => {
    for (const handler of listenersByType.get(type) ?? []) {
      handler({ data: JSON.stringify(data) } as MessageEvent<string>);
    }
  };

  emitFrame('ready', { type: 'ready', version: 1, epoch: 'epoch-a' });
  assert.equal(channel.getState(), 'live');
  assert.equal(received.length, 1);
  await reconcileStateSyncEvent(queryClient, received[0]!, tracker);
  assert.equal(tracker.lastVersion, 1);
  assert.equal(tracker.lastEpoch, 'epoch-a');

  // Seed optimistic provider state (disabled: false) that upstream will reject via sync_error.
  queryClient.setQueryData(QUERY_KEYS.providers(false), {
    providers: [{ id: 'codex-0', family: 'codex', name: 'Codex', protocol: 'OpenAI Responses', disabled: false, disable_cooling: false, key_configured: true, proxy_configured: false }],
    total: 1,
  });

  // Start an in-flight providerStatus mutation and verify state_sync skips invalidation while active.
  let resolveActiveMutation!: () => void;
  const activeObserver = new MutationObserver(queryClient, {
    mutationKey: MUTATION_KEYS.providerStatus,
    mutationFn: () => new Promise<void>((resolve) => { resolveActiveMutation = resolve; }),
  });
  const activePromise = activeObserver.mutate();
  await reconcileStateSyncEvent(
    queryClient,
    { type: 'state_sync', version: 2, scopes: ['management-providers'] },
    tracker,
  );
  assert.equal(
    queryClient.getQueryState(QUERY_KEYS.providers(false))?.isInvalidated ?? false,
    false,
    'state_sync defers invalidating a scope while a newer optimistic mutation is in flight',
  );
  resolveActiveMutation();
  await activePromise;

  queryClient.setQueryData(QUERY_KEYS.oauthRequestScopedErrors, {
    request_scoped_errors: { copilot: [{ status: 429, match: ['optimistic'], action: 'continue' }] },
  });

  // Emit sync_error carrying authoritative disabled: true snapshot; verify immediate rollback + error notification.
  const syncErrorEvent: StateSyncEvent = {
    type: 'sync_error',
    version: 3,
    scopes: ['management-providers', 'management-oauth-request-scoped-errors'],
    code: 'config_rejected',
    error: 'CPA rejected codex update',
    data: {
      revision: 'rev-3',
      stored_layout: 'v8',
      scalars: {
        proxy_url: '',
        ws_auth: true,
        force_model_prefix: false,
        debug: false,
        request_log: false,
        logging_to_file: false,
        logs_max_total_size_mb: 0,
        error_logs_max_files: 10,
        routing_strategy: 'round-robin',
        request_retry: 0,
        max_retry_interval: 0,
        max_retry_credentials: 0,
        usage_statistics_enabled: true,
      },
      supported_keys: ['debug'],
      client_keys_total: 1,
      provider_statuses: [{ id: 'codex-0', family: 'codex', disabled: true }],
      auth_file_statuses: [{ name: 'codex-a.json', auth_index: 'idx-a', disabled: true }],
      oauth_model_aliases: {},
      oauth_excluded_models: {},
      oauth_request_scoped_errors: {
        copilot: [{ status: 400, match: ['server_rule'], action: 'stop' }],
      },
    },
  };
  await reconcileStateSyncEvent(queryClient, syncErrorEvent, tracker, (err) => {
    syncErrors.push(err.error ?? '');
  });

  const rolledBack = queryClient.getQueryData<{ providers: Array<{ id: string; disabled: boolean }> }>(
    QUERY_KEYS.providers(false),
  );
  assert.equal(rolledBack?.providers[0]?.disabled, true, 'sync_error snapshot rolls back optimistic provider status');
  const rolledBackErrors = queryClient.getQueryData<{ request_scoped_errors: Record<string, Array<{ status: number }>> }>(
    QUERY_KEYS.oauthRequestScopedErrors,
  );
  assert.equal(
    rolledBackErrors?.request_scoped_errors.copilot?.[0]?.status,
    400,
    'sync_error snapshot rolls back optimistic OAuth request-scoped error rules',
  );
  assert.deepEqual(syncErrors, ['CPA rejected codex update']);
  assert.equal(queryClient.getQueryState(QUERY_KEYS.providers(false))?.isInvalidated, true);
  assert.equal(queryClient.getQueryState(QUERY_KEYS.oauthRequestScopedErrors)?.isInvalidated, true);

  // When a snapshot reports oauth_request_scoped_errors as unavailable (omitted / null),
  // existing cached error rules must be retained; a loaded empty object clears them.
  const unavailableEvent = parseStateSyncEvent('sync_error', JSON.stringify({
    type: 'sync_error',
    version: 4,
    scopes: ['management-oauth-request-scoped-errors'],
    data: {
      ...syncErrorEvent.data,
      oauth_request_scoped_errors: null,
    },
  }));
  assert.ok(unavailableEvent && unavailableEvent.data?.oauth_request_scoped_errors === undefined);
  await reconcileStateSyncEvent(queryClient, unavailableEvent!, tracker);
  assert.equal(
    queryClient.getQueryData<{ request_scoped_errors: Record<string, Array<{ status: number }>> }>(
      QUERY_KEYS.oauthRequestScopedErrors,
    )?.request_scoped_errors.copilot?.[0]?.status,
    400,
    'unavailable snapshot retains cached error rules instead of wiping them',
  );
  const emptyLoadedEvent = parseStateSyncEvent('sync_error', JSON.stringify({
    type: 'sync_error',
    version: 5,
    scopes: ['management-oauth-request-scoped-errors'],
    data: {
      ...syncErrorEvent.data,
      oauth_request_scoped_errors: {},
    },
  }));
  await reconcileStateSyncEvent(queryClient, emptyLoadedEvent!, tracker);
  assert.deepEqual(
    queryClient.getQueryData<{ request_scoped_errors: Record<string, unknown[]> }>(
      QUERY_KEYS.oauthRequestScopedErrors,
    )?.request_scoped_errors,
    {},
    'loaded empty object clears cached error rules',
  );

  // Simulate an OMC process restart: tracker held version 3, reconnected stream emits ready at version 1.
  // The lower ready version must start a fresh epoch, invalidate cached state, and allow version 2 through!
  await queryClient.invalidateQueries({ queryKey: QUERY_KEYS.providers(false), refetchType: 'none' });
  queryClient.setQueryData(QUERY_KEYS.providers(false), {
    providers: [{ id: 'codex-0', family: 'codex', name: 'Codex', protocol: 'OpenAI Responses', disabled: true, disable_cooling: false, key_configured: true, proxy_configured: false }],
    total: 1,
  });
  await reconcileStateSyncEvent(queryClient, { type: 'ready', version: 1 }, tracker);
  assert.equal(tracker.lastVersion, 1, 'ready with lower version resets tracker to new server epoch');
  assert.equal(queryClient.getQueryState(QUERY_KEYS.providers(false))?.isInvalidated, true);

  // Reset invalidation and verify version 2 in the new epoch is NOT dropped.
  queryClient.setQueryData(QUERY_KEYS.providers(false), {
    providers: [{ id: 'codex-0', family: 'codex', name: 'Codex', protocol: 'OpenAI Responses', disabled: true, disable_cooling: false, key_configured: true, proxy_configured: false }],
    total: 1,
  });
  await reconcileStateSyncEvent(
    queryClient,
    { type: 'state_sync', version: 2, scopes: ['management-providers'] },
    tracker,
  );
  assert.equal(tracker.lastVersion, 2);
  assert.equal(queryClient.getQueryState(QUERY_KEYS.providers(false))?.isInvalidated, true);

  // Quota state_sync refreshes per-window history alongside the quota lists,
  // without forcing Dashboard management-overview to refetch on routine quota-only updates.
  queryClient.setQueryData(QUERY_KEYS.quota, { quotas: [] });
  queryClient.setQueryData([...QUERY_KEYS.trendsQuota, ''], { items: [] });
  const historyKey = [...QUERY_KEYS.quotaCapacity, 'seat', 'weekly'];
  queryClient.setQueryData(historyKey, { cycles: [] });
  queryClient.setQueryData(QUERY_KEYS.overview, { status: 'connected' });
  await reconcileStateSyncEvent(
    queryClient,
    { type: 'state_sync', version: 3, scopes: ['management-quota'] },
    tracker,
  );
  assert.equal(queryClient.getQueryState(QUERY_KEYS.quota)?.isInvalidated, true);
  assert.equal(queryClient.getQueryState([...QUERY_KEYS.trendsQuota, ''])?.isInvalidated, true);
  assert.equal(queryClient.getQueryState(historyKey)?.isInvalidated, true);
  assert.equal(queryClient.getQueryState(QUERY_KEYS.overview)?.isInvalidated, false);

  // Auth-file mutations still invalidate management-overview alongside auth-files.
  await reconcileStateSyncEvent(
    queryClient,
    { type: 'state_sync', version: 4, scopes: ['management-auth-files'] },
    tracker,
  );
  assert.equal(queryClient.getQueryState(QUERY_KEYS.overview)?.isInvalidated, true);

  // A saved background balance check invalidates the list and drawer without reloading CPA settings.
  const drawerBalanceKey = QUERY_KEYS.providerBalance('openai-compat-0');
  queryClient.setQueryData(QUERY_KEYS.providerBalances, { providers: [] });
  queryClient.setQueryData(drawerBalanceKey, { keys: [] });
  queryClient.setQueryData(QUERY_KEYS.providers(false), { providers: [], total: 0 });
  await reconcileStateSyncEvent(
    queryClient,
    { type: 'state_sync', version: 5, scopes: ['management-providers-balances'] },
    tracker,
  );
  assert.equal(queryClient.getQueryState(QUERY_KEYS.providerBalances)?.isInvalidated, true);
  assert.equal(queryClient.getQueryState(drawerBalanceKey)?.isInvalidated, true);
  assert.equal(queryClient.getQueryState(QUERY_KEYS.providers(false))?.isInvalidated, false);

  // Verify resolveStateEventsURL honors root and custom OMCPA_BASE_PATH via window.__OMCPA_CONFIG__.
  const g = globalThis as { window?: { __OMCPA_CONFIG__?: { basePath?: string; apiBaseUrl?: string } } };
  const prevWindow = g.window;
  try {
    g.window = { __OMCPA_CONFIG__: { basePath: '/', apiBaseUrl: '/api/v1' } };
    assert.equal(resolveStateEventsURL('/api/events'), '/api/events');
    g.window = { __OMCPA_CONFIG__: { basePath: '/omc', apiBaseUrl: '/omc/api/v1' } };
    assert.equal(resolveStateEventsURL('/api/events'), '/omc/api/events');
    assert.equal(resolveStateEventsURL('/events'), '/omc/api/v1/events');
  } finally {
    g.window = prevWindow;
  }

  // Hiding the tab closes the active EventSource slot immediately, and showing
  // it again reconnects carrying ?since_version=<v>&since_epoch=<epoch> for
  // epoch-bound incremental server-side missed_scopes reconciliation.
  const closedBeforeHide = closedCount;
  isVisible = false;
  visibilityHandler?.();
  assert.equal(closedCount, closedBeforeHide + 1);

  isVisible = true;
  visibilityHandler?.();
  assert.equal(openedUrls[openedUrls.length - 1], '/api/events?since_version=1&since_epoch=epoch-a');

  // Reconnect ready frame with matching epoch and selective missed_scopes
  // invalidates ONLY the scopes that changed while disconnected.
  queryClient.setQueryData(QUERY_KEYS.quota, { quotas: [] });
  queryClient.setQueryData(QUERY_KEYS.providers(false), { providers: [], total: 0 });
  const selectiveTracker: StateVersionTracker = { lastVersion: 5, lastEpoch: 'epoch-a' };
  await reconcileStateSyncEvent(
    queryClient,
    { type: 'ready', version: 7, epoch: 'epoch-a', missed_scopes: ['management-quota'] },
    selectiveTracker,
  );
  assert.equal(selectiveTracker.lastVersion, 7);
  assert.equal(queryClient.getQueryState(QUERY_KEYS.quota)?.isInvalidated, true);
  assert.equal(queryClient.getQueryState(QUERY_KEYS.providers(false))?.isInvalidated, false);

  // Reconnect ready frame with matching epoch and empty missed_scopes performs zero invalidations.
  queryClient.setQueryData(QUERY_KEYS.quota, { quotas: [] });
  await reconcileStateSyncEvent(
    queryClient,
    { type: 'ready', version: 8, epoch: 'epoch-a', missed_scopes: [] },
    selectiveTracker,
  );
  assert.equal(selectiveTracker.lastVersion, 8);
  assert.equal(queryClient.getQueryState(QUERY_KEYS.quota)?.isInvalidated, false);

  // Reconnect ready frame after an OMC restart (new server epoch) ALWAYS forces
  // broad reconciliation even when version numbers overlap or missed_scopes is present.
  queryClient.setQueryData(QUERY_KEYS.quota, { quotas: [] });
  queryClient.setQueryData(QUERY_KEYS.providers(false), { providers: [], total: 0 });
  await reconcileStateSyncEvent(
    queryClient,
    { type: 'ready', version: 8, epoch: 'epoch-b', missed_scopes: ['management-quota'] },
    selectiveTracker,
  );
  assert.equal(selectiveTracker.lastEpoch, 'epoch-b');
  assert.equal(queryClient.getQueryState(QUERY_KEYS.quota)?.isInvalidated, true);
  assert.equal(queryClient.getQueryState(QUERY_KEYS.providers(false))?.isInvalidated, true);

  unsub();
  queryClient.clear();
});

test('invalidateQueriesSilently keeps DataProgress bar idle when cached data reconciles in the background', async () => {
  let resolveFetch!: (val: { ok: boolean }) => void;
  const queryClient = new QueryClient();
  const progress = queryProgressSource(queryClient.getQueryCache() as never);
  const key = ['management-auth-files'] as const;

  // 1. Seed initial cached data and attach an observer (simulating an open OAuthManagementPage).
  queryClient.setQueryData(key, { ok: true });
  const observer = new QueryObserver(queryClient, {
    queryKey: key,
    queryFn: () => new Promise<{ ok: boolean }>((resolve) => { resolveFetch = resolve; }),
    staleTime: 30_000,
  });
  const observerUnsub = observer.subscribe(() => undefined);
  // Attach a synchronous cache subscriber calling progress.read() on every cache event
  // (including the synchronous 'invalidated' event where fetchStatus is still 'idle'),
  // mirroring DataProgress's useSyncExternalStore subscription.
  let sawNonEmptyDuringSilent = false;
  let checkingSilent = false;
  const cacheSubUnsub = queryClient.getQueryCache().subscribe(() => {
    const active = progress.read();
    if (checkingSilent && active.size > 0) {
      sawNonEmptyDuringSilent = true;
    }
  });

  // 2. Silent invalidation after an optimistic switch toggle starts a background fetch,
  //    but DataProgress reports 0 blocking tasks across every cache event!
  checkingSilent = true;
  const silentPromise = invalidateQueriesSilently(queryClient, { queryKey: key });
  assert.equal(progress.read().size, 0, 'silent background reconciliation must not trigger top progress bar');
  assert.equal(sawNonEmptyDuringSilent, false, 'useSyncExternalStore snapshot read on invalidate event must not strip silent marker');

  resolveFetch({ ok: true });
  await silentPromise;
  checkingSilent = false;

  // 3. Subsequent explicit manual invalidation on the same query DOES trigger the progress bar.
  const manualPromise = queryClient.invalidateQueries({ queryKey: key });
  assert.equal(progress.read().size, 1, 'explicit manual invalidation still reports progress');
  resolveFetch({ ok: true });
  await manualPromise;

  cacheSubUnsub();
  observerUnsub();
  queryClient.clear();
});

test('route-scoped progress ignores zero-observer prefetches, parked hot slots, and shared-key meta collisions', async () => {
  const queryClient = new QueryClient();
  let activeRoute: string | undefined = '/usage/events';
  const routeListeners = new Set<() => void>();
  const setRoute = (next: string) => {
    activeRoute = next;
    for (const listener of routeListeners) listener();
  };
  const progress = queryProgressSource(queryClient.getQueryCache() as never, {
    getActiveRouteKey: () => activeRoute,
    subscribeRouteChange: (listener) => {
      routeListeners.add(listener);
      return () => { routeListeners.delete(listener); };
    },
  });

  // 1. Zero-observer speculative prefetch must never raise DataProgress even without meta.silent.
  let resolvePrefetch!: (value: string) => void;
  const prefetchPromise = queryClient.prefetchQuery({
    queryKey: ['speculative-facets'],
    queryFn: () => new Promise<string>((resolve) => { resolvePrefetch = resolve; }),
  });
  assert.equal(progress.read().size, 0, 'zero-observer prefetch must not count as foreground work');
  resolvePrefetch('done');
  await prefetchPromise;

  // 2. A slow query inside /usage/events counts on /usage/events and drops out immediately upon switching to /dashboard.
  const eventsClient = createRouteScopedQueryClient(queryClient, '/usage/events');
  let resolveFacets!: (value: string) => void;
  const eventsObserver = new QueryObserver(eventsClient, {
    queryKey: ['usage-facets', '1h'],
    queryFn: () => new Promise<string>((resolve) => { resolveFacets = resolve; }),
  });
  const unsubEvents = eventsObserver.subscribe(() => undefined);
  assert.equal(progress.read().size, 1, 'active route query counts while on /usage/events');

  setRoute('/dashboard');
  assert.equal(progress.read().size, 0, 'parked /usage/events query drops out immediately on /dashboard');

  // 3. Shared key observed silently on /dashboard and non-silently on parked /oauth-management:
  //    last-writer-wins on query.meta must not leak /oauth-management non-silent state onto /dashboard.
  const dashClient = createRouteScopedQueryClient(queryClient, '/dashboard');
  const oauthClient = createRouteScopedQueryClient(queryClient, '/oauth-management');
  let resolveFiles!: (value: { files: unknown[] }) => void;
  const dashFilesObserver = new QueryObserver(dashClient, {
    queryKey: ['management-auth-files'],
    queryFn: () => new Promise<{ files: unknown[] }>((resolve) => { resolveFiles = resolve; }),
    meta: { silent: true },
  });
  const oauthFilesObserver = new QueryObserver(oauthClient, {
    queryKey: ['management-auth-files'],
    queryFn: () => new Promise<{ files: unknown[] }>((resolve) => { resolveFiles = resolve; }),
  });
  const unsubDashFiles = dashFilesObserver.subscribe(() => undefined);
  const unsubOauthFiles = oauthFilesObserver.subscribe(() => undefined);
  assert.equal(progress.read().size, 0, 'silent observer on /dashboard keeps shared key silent despite non-silent observer on parked /oauth-management');

  setRoute('/oauth-management');
  assert.equal(progress.read().size, 1, 'non-silent observer on /oauth-management reports progress when active');

  // 4. Unsubscribing all observers while a fetch is still settling drops it immediately (never tripped by !isPolled).
  unsubDashFiles();
  unsubOauthFiles();
  assert.equal(progress.read().size, 0, 'unsubscribed in-flight query must not light up DataProgress');

  // 5. Direct policy check: disabled active observer never raises the bar.
  assert.equal(
    isQueryProgressWork(
      {
        queryHash: '["disabled"]',
        state: { status: 'pending', fetchStatus: 'fetching', data: undefined, isInvalidated: false },
        observers: [{ options: { enabled: false, meta: { routeKey: '/dashboard' } } }],
      },
      '/dashboard',
    ),
    false,
  );

  resolveFacets('ok');
  resolveFiles({ files: [] });
  unsubEvents();
  queryClient.clear();
});

test('progressController clears abandoned route bars immediately and enforces a fade-out failsafe', () => {
  let now = 0;
  let nextTimerId = 1;
  let nextFrameId = 1;
  const timers = new Map<number, { at: number; cb: () => void }>();
  const frames = new Map<number, (ts: number) => void>();
  let tasks = new Set<string>(['query:events-facets']);
  const listeners = new Set<() => void>();
  const routeListeners = new Set<() => void>();
  const snapshots: ProgressPresentation[] = [];

  const source: ProgressSource = {
    read: () => tasks,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
    subscribeRouteChange: (listener) => {
      routeListeners.add(listener);
      return () => { routeListeners.delete(listener); };
    },
  };

  const advanceTime = (ms: number) => {
    now += ms;
    for (const [id, entry] of [...timers.entries()]) {
      if (entry.at <= now) {
        timers.delete(id);
        entry.cb();
      }
    }
    const pendingFrames = [...frames.entries()];
    frames.clear();
    for (const [, cb] of pendingFrames) cb(now);
  };

  const controller = createProgressController(source, {
    now: () => now,
    isHidden: () => false,
    isReducedMotion: () => false,
    completionDuration: 180,
    render: (presentation) => snapshots.push({ ...presentation }),
    requestFrame: (cb) => {
      const id = nextFrameId++;
      frames.set(id, cb);
      return id;
    },
    cancelFrame: (id) => { frames.delete(id); },
    setTimer: (cb, delay) => {
      const id = nextTimerId++;
      timers.set(id, { at: now + Math.max(0, delay), cb });
      return id;
    },
    clearTimer: (id) => { timers.delete(id); },
  });

  // 1. After 200ms show delay, Route A's slow task paints as running.
  advanceTime(220);
  assert.equal(snapshots.at(-1)?.state, 'running');

  // 2. Switching to an instant cached Route B (0 tasks) clears Route A's bar immediately.
  tasks = new Set();
  for (const listener of routeListeners) listener();
  assert.equal(snapshots.at(-1)?.state, 'hidden');
  assert.equal(snapshots.at(-1)?.value, 0);

  // 3. Starting Route B's own task later runs cleanly, continues smoothly if a same-route
  //    handover arrives mid-finishing (e.g. Suspense chunk -> page queries), finishes on
  //    settlement, and hides via the fade failsafe even if CSS transitionend never fires.
  tasks = new Set(['task:chunk']);
  for (const listener of listeners) listener();
  advanceTime(220);
  assert.equal(snapshots.at(-1)?.state, 'running');

  tasks = new Set();
  for (const listener of listeners) listener();
  assert.equal(snapshots.at(-1)?.state, 'finishing');

  // Same-route handover mid-finishing resumes running without blinking to hidden.
  tasks = new Set(['query:insights-cube']);
  for (const listener of listeners) listener();
  assert.equal(snapshots.at(-1)?.state, 'running');

  tasks = new Set();
  for (const listener of listeners) listener();
  assert.equal(snapshots.at(-1)?.state, 'finishing');

  advanceTime(200);
  assert.equal(snapshots.at(-1)?.state, 'done');
  assert.equal(snapshots.at(-1)?.value, 1);

  // Without calling controller.finishFade(), the failsafe timer resolves done -> hidden cleanly.
  advanceTime(500);
  assert.equal(snapshots.at(-1)?.state, 'hidden');

  controller.dispose();
});

test('a chart redraws for a new dataset, not for a parent re-render that only renews its handlers', () => {
  const groups = [{ id: 'a', values: [1, 2] }];
  const drawn: { groups: { id: string; values: number[] }[]; metric: string; onSelect?: () => undefined } = {
    groups,
    metric: 'tokens',
    onSelect: () => undefined,
  };
  assert.equal(isSameDrawing({ ...drawn, onSelect: () => undefined }, drawn), true);
  assert.equal(isSameDrawing({ ...drawn, groups: [...groups] }, drawn), false);
  assert.equal(isSameDrawing({ ...drawn, metric: 'cost' }, drawn), false);
  assert.equal(isSameDrawing({ groups, metric: 'tokens' }, drawn), false);
  assert.equal(isSameDrawing(drawn, { ...drawn, onSelect: undefined }), false);
});

test('stacked columns keep one segment per series, end at their totals and read on a round axis', () => {
  const [busy, quiet, empty] = layoutColumns([[2, 0, 6], [0, 1, 0], [null, 0, 0]], 8);
  // A series with nothing in a column keeps a zero-height slot where it would start, so it can ease.
  assert.deepEqual(busy!.segments, [
    { y: 0, h: 0.25, isCap: false },
    { y: 0.25, h: 0, isCap: false },
    { y: 0.25, h: 0.75, isCap: true },
  ]);
  assert.equal(busy!.top, 1);
  assert.deepEqual(quiet!.segments.map((segment) => segment.isCap), [false, true, false]);
  assert.equal(empty!.top, 0);
  assert.equal(empty!.segments.some((segment) => segment.isCap), false);

  // Beside a model carrying the bucket, thin shares are not drawn as hairlines; the segment beneath
  // draws their height, so the column still ends at its total and no hole opens where they sat. A
  // bucket made only of thin shares still draws its largest, standing on the baseline.
  const [dominated, faint, split] = layoutColumns([[96, 1, 0.5, 2.5], [0.25, 0.5, 0], [1, 40, 2, 50]], 100, 0.03);
  assert.deepEqual(dominated!.segments.map((segment) => segment.h), [1, 0, 0, 0]);
  assert.deepEqual(dominated!.segments.map((segment) => segment.isCap), [true, false, false, false]);
  assert.equal(dominated!.top, 1);
  assert.deepEqual(faint!.segments.map((segment) => [segment.y, segment.h]), [[0, 0], [0, 0.0075], [0.0075, 0]]);
  assert.equal(faint!.segments[1]!.isCap, true);
  assert.deepEqual(split!.segments.map((segment) => [segment.y, segment.h]), [[0, 0], [0, 0.43], [0.43, 0], [0.43, 0.5]]);
  assert.equal(split!.top, 0.93);

  assert.deepEqual(niceAxis(4_300_000), { max: 6_000_000, ticks: [0, 2_000_000, 4_000_000, 6_000_000] });
  assert.deepEqual(niceAxis(9.2), { max: 10, ticks: [0, 2.5, 5, 7.5, 10] });
  assert.deepEqual(niceAxis(0), { max: 1, ticks: [0] });

  assert.deepEqual(evenTickIndices(24, 8), [0, 4, 8, 12, 16, 20, 23]);
  assert.deepEqual(evenTickIndices(30, 8), [0, 5, 10, 15, 20, 25, 29]);
  assert.deepEqual(evenTickIndices(8, 8), [0, 1, 2, 3, 4, 5, 6, 7]);
  // The last label takes the place of one that would sit within half a step of it.
  assert.deepEqual(evenTickIndices(8, 7), [0, 2, 4, 7]);
  assert.deepEqual(evenTickIndices(1, 4), [0]);
  // A narrow plot keeps every so many of the chosen labels; an unmeasured one keeps them all.
  const hours = [0, 3, 6, 9, 12, 15, 18, 21];
  assert.deepEqual(fitTicks(hours, 1200), hours);
  assert.deepEqual(fitTicks(hours, 300), [0, 6, 12, 18]);
  assert.deepEqual(fitTicks(hours, 240), [0, 9, 18]);
  assert.deepEqual(fitTicks(hours, 100), [0, 12]);
  assert.deepEqual(fitTicks(hours, 0), hours);
});

test('a stacked column is read by its band, and its readout stands beside it inside the plot', () => {
  assert.equal(columnAt(-4, 300, 10), 0);
  assert.equal(columnAt(151, 300, 10), 5);
  assert.equal(columnAt(320, 300, 10), 9);
  // A sparse axis caps the column; a dense one gives up the gap before the column.
  assert.deepEqual(columnBox(0, 2, 300), { left: 61, width: 28 });
  const dense = columnBox(1, 100, 300);
  assert.ok(Math.abs(dense.width - 1.8) < 1e-9 && Math.abs(dense.left - 3.6) < 1e-9);

  // Right of its column while it fits there, else left of it, and never outside the plot.
  assert.equal(readoutLeft(1, 10, 300, 120), 33 + 24 + 8);
  assert.equal(readoutLeft(8, 10, 300, 120), 243 - 8 - 120);
  assert.equal(readoutLeft(0, 1, 100, 160), 0);
  // A docked readout centres over its column and stays inside the plot.
  assert.equal(dockedReadoutLeft(5, 10, 300, 120), 165 - 60);
  assert.equal(dockedReadoutLeft(0, 10, 300, 120), 0);
  assert.equal(dockedReadoutLeft(9, 10, 300, 120), 180);

  // A point reads the segment it is on, the nearest one in a gap, and the column whole above it.
  const [stack] = layoutColumns([[40, 0, 20, 10]], 100);
  assert.equal(segmentAt(stack, 0.1), 0);
  assert.equal(segmentAt(stack, 0.4), 0);
  assert.equal(segmentAt(stack, 0.55), 2);
  assert.equal(segmentAt(stack, 0.65), 3);
  assert.equal(segmentAt(stack, 0.75), null);
  assert.equal(stepSegment(stack, null, 'ArrowUp'), 0);
  assert.equal(stepSegment(stack, null, 'ArrowDown'), 3);
  assert.equal(stepSegment(stack, 0, 'ArrowUp'), 2);
  assert.equal(stepSegment(stack, 3, 'ArrowUp'), 3);
  assert.equal(stepSegment(layoutColumns([[0, 0]], 1)[0], null, 'ArrowUp'), null);

  assert.equal(stepColumn(null, 'ArrowRight', 5), 0);
  assert.equal(stepColumn(null, 'ArrowLeft', 5), 4);
  assert.equal(stepColumn(4, 'ArrowRight', 5), 4);
  assert.equal(stepColumn(2, 'Home', 5), 0);
  assert.equal(stepColumn(2, 'Enter', 5), null);
});

test('a rolling number re-renders only when the reading it prints changes', () => {
  const reading = { number: 1.2, suffix: 'M', format: { maximumFractionDigits: 1 } };
  assert.equal(isSameReadout({ ...reading, format: { maximumFractionDigits: 1 } }, reading), true);
  assert.equal(isSameReadout({ ...reading, number: 1.3 }, reading), false);
  assert.equal(isSameReadout({ ...reading, suffix: 'B' }, reading), false);
  assert.equal(isSameReadout({ ...reading, format: { maximumFractionDigits: 2 } }, reading), false);
  assert.equal(isSameReadout(undefined, reading), false);
  assert.equal(isSameReadout(undefined, undefined), true);
});

test('frame scheduler enforces per-tier maxJobsByPriority caps independently', () => {
  const slices: Array<() => void> = [];
  const executed: string[] = [];

  const scheduler = createFrameBudgetScheduler({
    frameBudgetMs: 100,
    maxJobsPerSlice: 4,
    maxJobsByPriority: { p0: 6, p1: 2, p2: 1 },
    scheduleSlice: (run) => {
      slices.push(run);
      return () => {
        const idx = slices.indexOf(run);
        if (idx >= 0) slices.splice(idx, 1);
      };
    },
  });

  for (let i = 0; i < 5; i += 1) scheduler.schedule('p0', () => executed.push(`p0-${i}`));
  for (let i = 0; i < 3; i += 1) scheduler.schedule('p1', () => executed.push(`p1-${i}`));
  for (let i = 0; i < 2; i += 1) scheduler.schedule('p2', () => executed.push(`p2-${i}`));

  // All 5 p0 jobs fit under p0 cap (6) in slice 1.
  slices.shift()!();
  assert.deepEqual(executed, ['p0-0', 'p0-1', 'p0-2', 'p0-3', 'p0-4']);

  // p1 runs 2 jobs in slice 2 and 1 job in slice 3.
  slices.shift()!();
  assert.deepEqual(executed.slice(5), ['p1-0', 'p1-1']);
  slices.shift()!();
  assert.deepEqual(executed.slice(7), ['p1-2']);

  // p2 runs strictly 1 heavy subtree per slice.
  slices.shift()!();
  assert.deepEqual(executed.slice(8), ['p2-0']);
  slices.shift()!();
  assert.deepEqual(executed.slice(9), ['p2-1']);
  assert.equal(scheduler.pendingCount(), 0);
  scheduler.dispose();
});

test('reconcileHotRouteSlots preserves slot order, keeps outlet identity on warm return, and pins dashboard during LRU eviction', () => {
  assert.equal(HOT_ACTIVITY_ROUTES.has('/dashboard'), true);
  assert.equal(HOT_ACTIVITY_ROUTES.has('/insights'), true);
  assert.equal(HOT_ACTIVITY_ROUTES.has('/trends'), true);
  assert.equal(HOT_ACTIVITY_ROUTES.has('/api-keys'), false, 'secret-bearing routes never enter hot route pool');
  assert.equal(PINNED_HOT_ROUTES.has('/dashboard'), true);

  const dashOutlet1 = { id: 'dash-1' };
  const dashLoc1 = { locationContext: { location: { pathname: '/dashboard', search: '', hash: '', state: null } } };
  const slots1 = reconcileHotRouteSlots([], { key: '/dashboard', outlet: dashOutlet1, locationContext: dashLoc1 });
  assert.equal(slots1.length, 1);
  assert.equal(slots1[0]?.outlet, dashOutlet1);

  // Navigating away to a non-hot route (null active) returns the exact same array reference.
  const afterNonHot = reconcileHotRouteSlots(slots1, null);
  assert.equal(afterNonHot, slots1);

  // Visiting /insights appends a second slot without reordering /dashboard.
  const insightsOutlet = { id: 'insights-1' };
  const insightsLoc = { locationContext: { location: { pathname: '/insights', search: '', hash: '', state: null } } };
  const slots2 = reconcileHotRouteSlots(slots1, { key: '/insights', outlet: insightsOutlet, locationContext: insightsLoc });
  assert.deepEqual(slots2.map((s) => s.key), ['/dashboard', '/insights']);

  // Returning to /dashboard with a newly allocated outlet wrapper keeps the original dashOutlet1 identity
  // and original dashLoc1 reference when location fields match, avoiding subtree reconciliation.
  const dashOutlet2 = { id: 'dash-2' };
  const dashLoc2 = { locationContext: { location: { pathname: '/dashboard', search: '', hash: '', state: null } } };
  const slots3 = reconcileHotRouteSlots(slots2, { key: '/dashboard', outlet: dashOutlet2, locationContext: dashLoc2 });
  assert.equal(slots3[0]?.outlet, dashOutlet1, 'preserves original outlet element identity on warm return');
  assert.equal(slots3[0]?.locationContext, dashLoc1, 'preserves snapshot identity when URL search/hash/state match');

  // Repeat render on the same active route returns the exact input array reference.
  const slots3Repeat = reconcileHotRouteSlots(slots3, { key: '/dashboard', outlet: dashOutlet2, locationContext: dashLoc2 });
  assert.equal(slots3Repeat, slots3);

  // Updating search params updates locationContext while still keeping outlet element identity.
  const dashLocFiltered = { locationContext: { location: { pathname: '/dashboard', search: '?key=k1', hash: '', state: null } } };
  const slots4 = reconcileHotRouteSlots(slots3, { key: '/dashboard', outlet: dashOutlet2, locationContext: dashLocFiltered });
  assert.equal(slots4[0]?.outlet, dashOutlet1);
  assert.equal(slots4[0]?.locationContext, dashLocFiltered);

  // LRU eviction with maxSlots=2 never evicts pinned /dashboard even when /dashboard is older than /insights.
  const slotsInsightsNewest = reconcileHotRouteSlots(slots4, { key: '/insights', outlet: insightsOutlet, locationContext: insightsLoc });
  const extraOutlet = { id: 'extra-1' };
  const extraLoc = { locationContext: { location: { pathname: '/extra', search: '', hash: '', state: null } } };
  const evicted = reconcileHotRouteSlots(
    slotsInsightsNewest,
    { key: '/extra', outlet: extraOutlet, locationContext: extraLoc },
    { maxSlots: 2, pinnedKeys: PINNED_HOT_ROUTES },
  );
  assert.deepEqual(evicted.map((s) => s.key), ['/dashboard', '/extra'], 'evicts unpinned /insights in place, keeping /dashboard pinned');

  // The shell sizes the pool to every hot route, so the three observability pages all stay warm.
  const trendsLoc = { locationContext: { location: { pathname: '/trends', search: '', hash: '', state: null } } };
  const allHot = reconcileHotRouteSlots(slotsInsightsNewest, { key: '/trends', outlet: { id: 'trends-1' }, locationContext: trendsLoc }, { maxSlots: HOT_ACTIVITY_ROUTES.size });
  assert.deepEqual(allHot.map((s) => s.key), ['/dashboard', '/insights', '/trends']);

  // Shrinking when all remaining non-active slots are pinned evicts the least-recently-used slot, not index 0.
  const allPinnedShrunk = reconcileHotRouteSlots(
    [
      { key: '/dashboard', outlet: dashOutlet1, locationContext: dashLoc1, lastActiveStep: 4 },
      { key: '/insights', outlet: insightsOutlet, locationContext: insightsLoc, lastActiveStep: 2 },
      { key: '/trends', outlet: { id: 'trends-1' }, locationContext: trendsLoc, lastActiveStep: 3 },
    ],
    { key: '/trends', outlet: { id: 'trends-2' }, locationContext: trendsLoc },
    { maxSlots: 2, pinnedKeys: new Set(['/dashboard', '/insights', '/trends']) },
  );
  assert.deepEqual(allPinnedShrunk.map((s) => s.key), ['/dashboard', '/trends'], 'evicts oldest pinned /insights rather than newer /dashboard');

  // Mobile mode caps to 1 active hot slot (releasing hidden chart trees) and drops slots on non-hot routes.
  const mobileSingle = reconcileHotRouteSlots(
    allHot,
    { key: '/insights', outlet: { id: 'insights-2' }, locationContext: insightsLoc },
    { maxSlots: 1, pinnedKeys: new Set(), dropWhenInactive: true },
  );
  assert.deepEqual(mobileSingle.map((s) => s.key), ['/insights']);
  assert.equal(mobileSingle[0]?.outlet, insightsOutlet, 'preserves outlet identity when shrinking pool to active route');
  const mobileCleared = reconcileHotRouteSlots(
    mobileSingle,
    null,
    { maxSlots: 1, pinnedKeys: new Set(), dropWhenInactive: true },
  );
  assert.deepEqual(mobileCleared, [], 'mobile releases off-screen hot route when navigating to a non-hot route');
});

test('buildMonotoneSparkline produces overshoot-free monotone paths and maps pointer x to nearest bucket', () => {
  const empty = buildMonotoneSparkline([], 240, 64);
  assert.equal(empty.points.length, 0);
  assert.equal(empty.linePath, '');

  const single = buildMonotoneSparkline([{ t: 1_000, value: 42 }], 240, 64);
  assert.equal(single.singlePoint?.value, 42);
  assert.equal(single.hasPositiveValue, true);
  assert.equal(single.points[0]?.x, 120);
  assert.equal(single.linePath, '');

  const flatZero = buildMonotoneSparkline(
    [{ t: 1, value: 0 }, { t: 2, value: 0 }, { t: 3, value: 0 }],
    240,
    64,
  );
  assert.equal(flatZero.hasPositiveValue, false);
  assert.ok(flatZero.linePath.startsWith('M6,62C'));
  assert.ok(flatZero.areaPath.endsWith('Z'));

  // Step series [0, 0, 100, 100] must never overshoot above yTop (6) or below yBottom (62).
  const step = buildMonotoneSparkline(
    [{ t: 1, value: 0 }, { t: 2, value: 0 }, { t: 3, value: 100 }, { t: 4, value: 100 }],
    240,
    64,
  );
  const coords = [...step.linePath.matchAll(/-?\d+(?:\.\d+)?/g)].map((m) => Number(m[0]));
  const ys = coords.filter((_, idx) => idx % 2 === 1);
  for (const y of ys) {
    assert.ok(y >= step.yTop - 1e-6 && y <= step.yBottom + 1e-6, `control point y=${y} stays within [${step.yTop}, ${step.yBottom}]`);
  }

  assert.equal(resolveSparklineIndex(-20, 240, 5), 0);
  assert.equal(resolveSparklineIndex(120, 240, 5), 2);
  assert.equal(resolveSparklineIndex(999, 240, 5), 4);
  // Scaled host width (480px vs 240 viewBox): first point at x=6 in viewBox sits at 12px in host space.
  assert.equal(resolveSparklineIndex(12, 480, 73), 0);
  assert.equal(sparklineViewBoxToHostX(6, 480, 240), 12);
  assert.equal(sparklineViewBoxToHostX(234, 480, 240), 468);

  const samples = [{ t: 1, value: 2 }, { t: 2, value: 8 }, { t: 3, value: 4 }];
  const ltr = buildMonotoneSparkline(samples, 240, 64);
  const rtl = buildMonotoneSparkline(samples, 240, 64, undefined, undefined, 'rtl');
  for (let i = 0; i < samples.length; i += 1) {
    assert.equal(rtl.points[i]!.x, 240 - ltr.points[i]!.x);
    assert.equal(rtl.points[i]!.y, ltr.points[i]!.y);
    const picked = resolveSparklineIndex(rtl.points[i]!.x, 240, samples.length, undefined, 240, 'rtl');
    assert.equal(rtl.points[picked!]!.t, samples[i]!.t);
  }
  assert.deepEqual(samples.map((sample) => sample.t), [1, 2, 3]);

  // A null sample (a ratio over an idle bucket) keeps its slot and readout, and the curve runs on
  // between its measured neighbours instead of breaking or dropping to 0%.
  const allNull = buildMonotoneSparkline(
    [{ t: 1, value: null }, { t: 2, value: null }, { t: 3, value: null }],
    240,
    64,
  );
  assert.equal(allNull.hasPositiveValue, false);
  assert.equal(allNull.linePath, '');
  assert.equal(allNull.singlePoint, null);

  const lone = buildMonotoneSparkline(
    [{ t: 1, value: null }, { t: 2, value: 40 }, { t: 3, value: null }],
    240,
    64,
  );
  assert.equal(lone.linePath, '');
  assert.equal(lone.singlePoint?.x, 120, 'a lone measured bucket is a dot at its own x');

  const bridged = buildMonotoneSparkline(
    [
      { t: 1, value: null },
      { t: 2, value: 90 },
      { t: 3, value: null },
      { t: 4, value: null },
      { t: 5, value: 50 },
      { t: 6, value: 80 },
    ],
    240,
    64,
    undefined,
    { min: 50, max: 100 },
  );
  assert.equal(bridged.points[0]?.y, null);
  assert.equal(bridged.points[2]?.y, null);
  assert.equal((bridged.linePath.match(/M/g) ?? []).length, 1, 'idle buckets never split the curve');
  assert.ok(bridged.linePath.startsWith('M51.6,'), 'the curve starts at the first measured bucket');
  assert.equal(bridged.points[4]?.y, bridged.yBottom, 'the domain floor maps to the plot bottom');

  // A ratio fits the range its volume sits in; a near-idle outlier rests on the edge instead of
  // stretching the scale, and a steady series zooms no further than minSpan.
  const fit = { minSpan: 10, floor: 0, ceiling: 100 };
  const steady = fitSparklineDomain(
    [
      { value: 90, weight: 1_000 },
      { value: 92, weight: 1_000 },
      { value: 5, weight: 3 },
      { value: null, weight: 0 },
    ],
    fit,
  );
  assert.deepEqual(steady, { min: 86, max: 96 });
  const clamped = buildMonotoneSparkline(
    [{ t: 1, value: 90 }, { t: 2, value: 5 }, { t: 3, value: 92 }],
    240,
    64,
    undefined,
    steady,
  );
  assert.equal(clamped.points[1]?.y, clamped.yBottom);
  assert.equal(clamped.points[1]?.value, 5);
  assert.deepEqual(fitSparklineDomain([{ value: 99, weight: 1 }], fit), { min: 90, max: 100 });
  assert.deepEqual(
    fitSparklineDomain([{ value: 20, weight: 500 }, { value: 80, weight: 500 }], fit),
    { min: 20, max: 80 },
    'a real swing carried by volume sets the scale',
  );
});

test('getIdentityDirectoryProjection caches derived Maps and Sets per response object via WeakMap', () => {
  const emptyA = getIdentityDirectoryProjection(undefined);
  const emptyB = getIdentityDirectoryProjection(undefined);
  assert.equal(emptyA, emptyB);

  const sample: IdentityDirectoryResponse = {
    catalog_status: {
      providers_known: true,
      credentials_known: true,
      plugins_known: true,
    },
    provider_icons: {},
    providers: [
      { id: 'openai-0', family: 'openai', name: 'OpenAI', protocol: 'OpenAI', disabled: false, key_configured: true },
    ],
    credentials: [],
    plugins: [],
    archived_credentials: [],
    archived_providers: [
      {
        provider_key: 'codex-plus',
        kind: 'oauth_plugin',
        name: 'Codex Plus',
        logo: 'https://example.test/logo.svg',
        icon_id: 'openai',
        is_plugin_owned: true,
        is_multi_portal: true,
        is_ambiguous: false,
      },
    ],
  };

  const first = getIdentityDirectoryProjection(sample);
  const second = getIdentityDirectoryProjection(sample);
  assert.equal(first, second, 'identical response object reuses cached projection in O(1)');
  assert.equal(first.providersByID.get('openai-0')?.name, 'OpenAI');
  assert.equal(first.pluginTitles.get('codex-plus'), 'Codex Plus');
  assert.equal(first.multiPortalKeys.has('codex-plus'), true);
});

test('every route descriptor and static navigation entry declares a registered skeleton archetype', () => {
  const registeredBodies = new Set(Object.keys(PAGE_SKELETON_REGISTRY));
  assert.ok(ROUTE_DESCRIPTORS.length > 0);
  for (const descriptor of ROUTE_DESCRIPTORS) {
    assert.ok(descriptor.loadingBody, `${descriptor.path} must declare loadingBody in ROUTE_DESCRIPTORS`);
    assert.ok(
      registeredBodies.has(descriptor.loadingBody),
      `${descriptor.path} references unregistered loadingBody=${descriptor.loadingBody}`,
    );
  }
  for (const group of buildNavGroupSpecs()) {
    for (const item of group.items) {
      const resolved = consoleRouteRegistry.resolve(item.key);
      assert.ok(resolved?.loadingBody, `nav item ${item.key} must resolve to a ROUTE_DESCRIPTOR with loadingBody`);
    }
  }
});

test('legacy API Connections bookmarks preload the canonical page and loading body', () => {
  const canonical = consoleRouteRegistry.resolve('/api-connections');
  const legacy = consoleRouteRegistry.resolve('/ai-providers?provider=relay#details');
  assert.equal(canonical?.loadingBody, 'directory');
  assert.equal(legacy?.loadingBody, canonical.loadingBody);
  assert.equal(legacy?.preloadChunk, canonical.preloadChunk);
});

test('lineSlotChildren coalesces contiguous text/number runs while preserving keys and leaving edge whitespace unwrapped', () => {
  const normalized = lineSlotChildren([
    React.createElement(React.Fragment, { key: 'frag-1' }, 'a-long-credential-name', ' (', 42, ')'),
    React.createElement('strong', { key: 'el-2' }, 'badge'),
  ]) as React.ReactElement<{ children?: React.ReactNode }>[];
  assert.equal(normalized.length, 2);
  assert.equal(normalized[0]?.type, React.Fragment);
  assert.equal(normalized[0]?.key, '.$frag-1');
  assert.equal(normalized[1]?.type, 'strong');
  assert.equal(normalized[1]?.key, '.$el-2');
  const inner = React.Children.toArray(normalized[0]?.props.children) as Array<React.ReactElement<{ children?: React.ReactNode; className?: string }> | string>;
  assert.equal(inner.length, 1);
  const only = inner[0] as React.ReactElement<{ children?: React.ReactNode; className?: string }>;
  assert.equal(only?.type, 'span');
  // The default wrap is clipped-safe: a slot ellipsizes the text, and the trimmed glyph box
  // would otherwise slice descenders and the parts of a CJK glyph outside the cap band.
  assert.equal(only?.props.className, 'glyph-label is-clipped');
  assert.equal(only?.props.children, 'a-long-credential-name (42)');

  // Incidental JSX whitespace adjacent to or between elements stays unwrapped so flex gaps
  // never treat it as an extra flex item, while interior text+number runs stay one span.
  const mixed = lineSlotChildren(
    [React.createElement('i', { key: 'icon' }), ' ', 'All', ' (', 12, ')', ' ', React.createElement('strong', { key: 'end' })],
    'glyph-label',
  ) as Array<React.ReactElement<{ children?: React.ReactNode; className?: string }> | string>;
  assert.equal(mixed.length, 5);
  assert.equal(mixed[1], ' ');
  assert.equal((mixed[2] as React.ReactElement<{ children?: React.ReactNode; className?: string }>).type, 'span');
  assert.equal((mixed[2] as React.ReactElement<{ children?: React.ReactNode; className?: string }>).props.children, 'All (12)');
  assert.equal(mixed[3], ' ');
});

test('trendsQuotaParamsFromSearch matches readTrendsView + trendsQuotaParams and landing prefetch targets /trends only', async () => {
  const cases = [
    '',
    '?provider=codex&model=gpt-5',
    '?auth_index=cred-2&provider=claude&provider=codex&provider=claude&auth_index=%20cred-2%20&auth_index=%20%20',
    '?bucket=hour&group=provider&quota_view=cycles',
  ];
  for (const search of cases) {
    const expected = trendsQuotaParams(readTrendsView(new URLSearchParams(search)).filters);
    assert.equal(trendsQuotaParamsFromSearch(search), expected, `mismatch for search=${search}`);
  }

  const trendsDescriptor = consoleRouteRegistry.resolve('/trends');
  assert.equal(trendsDescriptor?.prefetchData, undefined, 'hover intent on /trends must not invoke upstream CPA quota reads');

  const queryClient = new QueryClient();
  const seen: Array<{ queryKey: readonly unknown[]; retry: unknown }> = [];
  const originalPrefetch = queryClient.prefetchQuery.bind(queryClient);
  queryClient.prefetchQuery = (async (options: Parameters<typeof originalPrefetch>[0]) => {
    seen.push({ queryKey: options.queryKey, retry: options.retry });
  }) as typeof queryClient.prefetchQuery;

  prefetchLandingRouteData(queryClient, '/dashboard', '?provider=codex');
  prefetchLandingRouteData(queryClient, '/insights', '?provider=codex');
  assert.deepEqual(seen, [], 'non-trends landing routes must not prefetch trends-quota');

  prefetchLandingRouteData(queryClient, '/trends', '?model=gpt-5&provider=codex&auth_index=c1');
  prefetchLandingRouteData(queryClient, '/trends/', '?provider=codex');
  assert.deepEqual(seen, [
    { queryKey: ['trends-quota', 'provider=codex&auth_index=c1'], retry: retryTrendsQuery },
    { queryKey: ['trends-quota', 'provider=codex'], retry: retryTrendsQuery },
  ]);
  assert.equal(retryTrendsQuery(0, new Error('transient 500')), true);
  assert.equal(retryTrendsQuery(2, new Error('transient 500')), false);
  assert.equal(retryTrendsQuery(0, new ApiError('uncaptured', 404, { code: 'demo_uncaptured' })), false);
});

test('settlePendingRouteLoaders stays pending until in-flight imports settle and drains handled rejections cleanly', async () => {
  const { createNamedLoader, createRouteLoader, settlePendingRouteLoaders } = await import('../../src/shared/utils/routeLoader.ts');
  let release!: (mod: { Widget: () => null }) => void;
  const loadWidget = createNamedLoader(
    () =>
      new Promise<{ Widget: () => null }>((resolve) => {
        release = resolve;
      }),
    'Widget',
  );
  const pending = loadWidget();
  let waitCompleted = false;
  const wait = settlePendingRouteLoaders().then(() => {
    waitCompleted = true;
  });
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(waitCompleted, false, 'settlement must remain pending until the import resolves');
  release({ Widget: () => null });
  await wait;
  assert.equal(waitCompleted, true);
  assert.equal(typeof (await pending).default, 'function');

  // A rejected import whose caller handles the rejection still resolves settlement and allows retry.
  let failLoad!: (reason: Error) => void;
  let attempts = 0;
  const loadFlaky = createRouteLoader(() => {
    attempts += 1;
    if (attempts === 1) {
      return new Promise<{ default: () => null }>((_, reject) => {
        failLoad = reject;
      });
    }
    return Promise.resolve({ default: () => null });
  });
  const firstAttempt = loadFlaky().catch((err: unknown) => err);
  let rejectSettled = false;
  const drainRejected = settlePendingRouteLoaders().then(() => {
    rejectSettled = true;
  });
  await Promise.resolve();
  assert.equal(rejectSettled, false);
  failLoad(new Error('chunk network error'));
  await drainRejected;
  assert.equal(rejectSettled, true);
  assert.equal((await firstAttempt) instanceof Error, true);
  assert.equal(typeof (await loadFlaky()).default, 'function');
});

test('SWR query contract forwards route-gating overrides without clobbering defaults and keeps heatmap staleTime <= 30s', async () => {
  assert.ok(
    dashboardHeatmapSwr.descriptor.staleTime <= 30_000,
    `dashboardHeatmapSwr staleTime (${dashboardHeatmapSwr.descriptor.staleTime}ms) must be <= 30s so 120s off-screen returns revalidate immediately`,
  );

  let fetches = 0;
  const contract = defineSwrQuery<string, { rev: number }>({
    scope: 'perf-test-gating',
    staleTime: 60_000,
    key: (scope) => ['perf-test-gating', scope] as const,
    fetcher: async () => {
      fetches += 1;
      return { rev: fetches };
    },
  });

  const activeOpts = contract.queryOptions('main', {
    enabled: undefined,
    refetchInterval: 30_000,
    refetchOnWindowFocus: undefined,
  });
  assert.equal('enabled' in activeOpts, false, 'undefined overrides must be omitted so QueryClient defaults survive');
  assert.equal('refetchOnWindowFocus' in activeOpts, false);
  assert.equal(activeOpts.refetchInterval, 30_000);

  const pausedOpts = contract.queryOptions('main', {
    refetchInterval: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    subscribed: false,
  });
  assert.equal(pausedOpts.refetchInterval, false);
  assert.equal(pausedOpts.refetchOnWindowFocus, false);
  assert.equal(pausedOpts.refetchOnReconnect, false);
  assert.equal(pausedOpts.subscribed, false);

  // Detaching the observer (matching `subscribed: false`) prevents background invalidation fetches
  // while marking the cache invalidated so re-subscribing immediately revalidates.
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const observer = new QueryObserver(queryClient, contract.queryOptions('main'));
  const unsubscribe = observer.subscribe(() => undefined);
  await observer.refetch();
  assert.equal(fetches, 1);

  unsubscribe();
  await queryClient.invalidateQueries({ queryKey: ['perf-test-gating'] });
  assert.equal(fetches, 1, 'detached off-screen query must not fetch on invalidation');
  assert.equal(queryClient.getQueryState(['perf-test-gating', 'main'])?.isInvalidated, true);

  const resubscribe = observer.subscribe(() => undefined);
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(fetches, 2, 're-subscribing an invalidated query must immediately revalidate');
  resubscribe();
  queryClient.clear();
});

test('createVisibleClock refreshes idle active snapshots once per render pass while keeping parked snapshots frozen', () => {
  const realDateNow = Date.now;
  let fakeNow = Date.UTC(2026, 3, 20, 12, 0, 0);
  Date.now = () => fakeNow;
  try {
    const clock = createVisibleClock(15_000);
    assert.equal(clock.getSnapshot(), Date.UTC(2026, 3, 20, 12, 0, 0));

    // Advance time while idle (zero subscribers): parked getSnapshot stays frozen, while an active
    // mount's getActiveSnapshot samples the live clock once and stays referentially stable within
    // the render pass.
    fakeNow = Date.UTC(2026, 11, 1, 23, 59, 55);
    assert.equal(clock.getSnapshot(), Date.UTC(2026, 3, 20, 12, 0, 0));
    assert.equal(clock.getActiveSnapshot(), Date.UTC(2026, 11, 1, 23, 59, 55));

    fakeNow += 5;
    assert.equal(clock.getActiveSnapshot(), Date.UTC(2026, 11, 1, 23, 59, 55));
  } finally {
    Date.now = realDateNow;
  }
});

test('request virtual window cached prefix offsets and scroll bands stay bit-for-bit identical across dynamic height updates and grouping', () => {
  const itemCount = 500;
  const keys = Array.from({ length: itemCount }, (_, i) => i + 1);
  const heights = new Map<string | number, number>();
  for (let i = 0; i < itemCount; i += 1) {
    if (i % 7 === 0) heights.set(keys[i], 96);
    else if (i % 11 === 0) heights.set(keys[i], 124);
  }
  const getRowHeight = (index: number) => heights.get(keys[index]) ?? 72;
  const offsets = buildPrefixOffsets(itemCount, getRowHeight);
  const viewportHeight = 640;
  const overscanPx = 432;

  let cached = computeVirtualWindowFromOffsets({ offsets, itemCount, scrollTop: 0, viewportHeight, overscanPx });
  let fastPathHits = 0;
  for (let scrollTop = 0; scrollTop <= offsets[itemCount]; scrollTop += 19) {
    const oracle = computeVirtualWindow({
      itemCount,
      getRowHeight,
      scrollTop,
      viewportHeight,
      overscanPx,
    });
    if (isScrollInsideBand(cached.band, scrollTop, viewportHeight)) {
      fastPathHits += 1;
    } else {
      cached = computeVirtualWindowFromOffsets({ offsets, itemCount, scrollTop, viewportHeight, overscanPx });
    }
    assert.equal(cached.startIndex, oracle.startIndex, `startIndex mismatch at scrollTop=${scrollTop}`);
    assert.equal(cached.endIndex, oracle.endIndex, `endIndex mismatch at scrollTop=${scrollTop}`);
    assert.equal(cached.offsetTop, oracle.offsetTop, `offsetTop mismatch at scrollTop=${scrollTop}`);
    assert.equal(cached.totalHeight, oracle.totalHeight, `totalHeight mismatch at scrollTop=${scrollTop}`);
  }
  assert.ok(fastPathHits > 1500, `expected >1500 O(1) band hits, got ${fastPathHits}`);

  // Incremental prefix patch after a row height grows must match a full rebuild.
  heights.set(keys[42], 148);
  heights.set(keys[210], 84);
  updatePrefixOffsetsFrom(offsets, 42, itemCount, getRowHeight);
  const rebuilt = buildPrefixOffsets(itemCount, getRowHeight);
  assert.deepEqual([...offsets], [...rebuilt]);

  // Grouped cached window + band parity against computeGroupedVirtualWindow.
  const items = keys.map((id) => ({ id, group: `g-${id % 9}` }));
  const segments = buildGroupSegments(items, (item) => item.group);
  const groupHeights = new Map<string, number>([['g-2', 52], ['g-5', 44]]);
  const getHeaderHeight = (groupKey: string) => groupHeights.get(groupKey) ?? 39;
  const getItemHeight = (key: React.Key) => heights.get(key as number) ?? 72;
  const groupCache = buildGroupedOffsetsCache({ segments, getItemKey: (item) => item.id, getHeaderHeight, getItemHeight });
  let cachedGroup = computeGroupedVirtualWindowFromCache({ segments, cache: groupCache, scrollTop: 0, viewportHeight, overscanPx });
  for (let scrollTop = 0; scrollTop <= groupCache.totalHeight; scrollTop += 37) {
    const oracle = computeGroupedVirtualWindow({
      segments,
      getItemKey: (item) => item.id,
      getHeaderHeight,
      getItemHeight,
      scrollTop,
      viewportHeight,
      overscanPx,
    });
    if (!isScrollInsideBand(cachedGroup.band, scrollTop, viewportHeight)) {
      cachedGroup = computeGroupedVirtualWindowFromCache({ segments, cache: groupCache, scrollTop, viewportHeight, overscanPx });
    }
    assert.equal(cachedGroup.totalHeight, oracle.totalHeight);
    assert.equal(cachedGroup.rangeKey, oracle.rangeKey, `grouped rangeKey mismatch at scrollTop=${scrollTop}`);
    assert.equal(cachedGroup.slices.length, oracle.slices.length);
  }
});

test('formatRequestTimestamp and formatRequestTimestampWithIso match Intl across timezones, DST transitions, and edge dates', () => {
  const zones = ['UTC', 'Asia/Shanghai', 'America/New_York', 'Asia/Kathmandu', 'Pacific/Chatham'];
  const timestamps = [
    -500,
    0,
    500,
    Date.UTC(2024, 1, 29, 23, 59, 59, 999), // leap day
    Date.UTC(2024, 2, 10, 6, 59, 59, 999),  // 1ms before NY spring-forward
    Date.UTC(2024, 2, 10, 7, 0, 0, 0),      // exact NY spring-forward
    Date.UTC(2024, 2, 10, 7, 14, 59, 123),
    Date.UTC(2024, 10, 3, 5, 59, 59, 500),  // NY fall-back boundary
    Date.UTC(2024, 10, 3, 6, 0, 0, 5),
    Date.UTC(2024, 10, 3, 6, 30, 12, 456),
    Date.UTC(2025, 11, 31, 23, 59, 59, 999), // year rollover
    Date.UTC(2026, 3, 5, 13, 44, 59, 888),  // Chatham DST transition
    Date.UTC(2026, 3, 5, 13, 45, 0, 111),
  ];

  const intlOracle = (zone: string, ts: number) => {
    const fmt = new Intl.DateTimeFormat('en-US', {
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      second: '2-digit',
      hourCycle: 'h23',
      timeZone: zone,
    });
    const parts = Object.fromEntries(fmt.formatToParts(ts).map((p) => [p.type, p.value]));
    const hour = parts.hour === '24' ? '00' : parts.hour;
    const ms = String(((Math.trunc(ts) % 1000) + 1000) % 1000).padStart(3, '0');
    const shortTime = `${parts.month}-${parts.day} ${hour}:${parts.minute}:${parts.second}`;
    return {
      shortTime,
      fullTime: `${parts.year}-${shortTime}.${ms}`,
      isoTime: new Date(ts).toISOString(),
    };
  };

  try {
    for (const zone of zones) {
      configureTimeZone(zone);
      for (const ts of timestamps) {
        const expected = intlOracle(zone, ts);
        const got = formatRequestTimestamp(ts);
        assert.deepEqual(got, { shortTime: expected.shortTime, fullTime: expected.fullTime }, `zone=${zone} ts=${ts}`);
        const gotWithIso = formatRequestTimestampWithIso(ts);
        assert.deepEqual(gotWithIso, expected, `withIso zone=${zone} ts=${ts}`);
      }
    }
  } finally {
    configureTimeZone('UTC');
  }
});

test('installScrollSmoothing detaches all non-passive wheel and input listeners when disabled and reattaches when enabled', () => {
  const added = new Map<string, number>();
  const removed = new Map<string, number>();
  const origWindow = (globalThis as { window?: unknown }).window;
  const origNavigator = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
  const keyOf = (type: string, capture: boolean) => `${type}:${capture ? 'cap' : 'bub'}`;
  const fakeWindow = {
    addEventListener(type: string, _fn: unknown, opts?: boolean | AddEventListenerOptions) {
      const cap = typeof opts === 'boolean' ? opts : Boolean(opts?.capture);
      const k = keyOf(type, cap);
      added.set(k, (added.get(k) ?? 0) + 1);
    },
    removeEventListener(type: string, _fn: unknown, opts?: boolean | AddEventListenerOptions) {
      const cap = typeof opts === 'boolean' ? opts : Boolean(opts?.capture);
      const k = keyOf(type, cap);
      removed.set(k, (removed.get(k) ?? 0) + 1);
    },
    cancelAnimationFrame() {},
  };
  (globalThis as { window?: unknown }).window = fakeWindow;
  Object.defineProperty(globalThis, 'navigator', { value: { platform: 'Linux', userAgent: 'Linux' }, configurable: true });
  try {
    const controller = installScrollSmoothing();
    assert.equal(added.get('wheel:cap'), 1);
    assert.equal(added.get('wheel:bub'), 1);
    assert.equal(added.get('keydown:bub'), 1);
    assert.equal(added.get('pointerdown:cap'), 1);

    controller.setEnabled(false);
    assert.equal(removed.get('wheel:cap'), 1);
    assert.equal(removed.get('wheel:bub'), 1);
    assert.equal(removed.get('keydown:bub'), 1);
    assert.equal(removed.get('pointerdown:cap'), 1);

    // Redundant disable is a no-op.
    controller.setEnabled(false);
    assert.equal(removed.get('wheel:cap'), 1);

    // Re-enabling reattaches all 4 listeners.
    controller.setEnabled(true);
    assert.equal(added.get('wheel:cap'), 2);
    assert.equal(added.get('wheel:bub'), 2);

    controller.dispose();
    assert.equal(removed.get('wheel:cap'), 2);
    assert.equal(removed.get('wheel:bub'), 2);
    assert.equal(removed.get('keydown:bub'), 2);
    assert.equal(removed.get('pointerdown:cap'), 2);
  } finally {
    if (origWindow === undefined) delete (globalThis as { window?: unknown }).window;
    else (globalThis as { window?: unknown }).window = origWindow;
    if (origNavigator) Object.defineProperty(globalThis, 'navigator', origNavigator);
  }
});

test('installScrollSmoothing never latches on consumed wheels and expires boundary holds so newly mounted child lists remain scrollable', () => {
  const origWindow = (globalThis as { window?: unknown }).window;
  const origDocument = (globalThis as { document?: unknown }).document;
  const origElement = (globalThis as { Element?: unknown }).Element;
  const origGetComputedStyle = (globalThis as { getComputedStyle?: unknown }).getComputedStyle;
  const origRAF = (globalThis as { requestAnimationFrame?: unknown }).requestAnimationFrame;
  const origCAF = (globalThis as { cancelAnimationFrame?: unknown }).cancelAnimationFrame;
  const origNavigator = Object.getOwnPropertyDescriptor(globalThis, 'navigator');

  class FakeElement {
    isConnected = true;
    scrollTop = 0;
    scrollHeight = 0;
    clientHeight = 0;
    parentElement: FakeElement | null = null;
    firstElementChild: FakeElement | null = null;
    nextElementSibling: FakeElement | null = null;
    localName = 'div';
    className = '';
    overflowY = 'auto';
    overscrollBehaviorY = 'contain';
    contains(other: unknown): boolean {
      let cur = other as FakeElement | null;
      while (cur) {
        if (cur === this) return true;
        cur = cur.parentElement;
      }
      return false;
    }
  }

  let capListener: ((e: WheelEvent) => void) | undefined;
  let bubListener: ((e: WheelEvent) => void) | undefined;
  let nextFrameId = 1;
  const scheduledFrames = new Map<number, (now: number) => void>();

  const fakeWindow = {
    devicePixelRatio: 1,
    addEventListener(type: string, fn: (e: WheelEvent) => void, opts?: boolean | AddEventListenerOptions) {
      if (type !== 'wheel') return;
      const cap = typeof opts === 'boolean' ? opts : Boolean(opts?.capture);
      if (cap) capListener = fn;
      else bubListener = fn;
    },
    removeEventListener(type: string, _fn: unknown, opts?: boolean | AddEventListenerOptions) {
      if (type !== 'wheel') return;
      const cap = typeof opts === 'boolean' ? opts : Boolean(opts?.capture);
      if (cap) capListener = undefined;
      else bubListener = undefined;
    },
    cancelAnimationFrame(id: number) {
      scheduledFrames.delete(id);
    },
  };

  const makeWheel = (target: FakeElement, deltaY: number, timeStamp: number) => {
    let defaultPrevented = false;
    return {
      deltaMode: 0,
      deltaX: 0,
      deltaY,
      wheelDeltaY: -deltaY,
      ctrlKey: false,
      shiftKey: false,
      altKey: false,
      metaKey: false,
      cancelable: true,
      isTrusted: true,
      timeStamp,
      target,
      get defaultPrevented() {
        return defaultPrevented;
      },
      preventDefault() {
        defaultPrevented = true;
      },
    } as unknown as WheelEvent;
  };

  const flushFrames = (startMs: number) => {
    for (let step = 0; step < 3 && scheduledFrames.size > 0; step += 1) {
      const entries = [...scheduledFrames.entries()];
      scheduledFrames.clear();
      for (const [, cb] of entries) cb(startMs + step * 150);
    }
  };

  const dispatchWheel = (
    target: FakeElement,
    deltaY: number,
    timeStamp: number,
    onTarget?: (event: WheelEvent) => void,
  ) => {
    const event = makeWheel(target, deltaY, timeStamp);
    capListener?.(event);
    onTarget?.(event);
    bubListener?.(event);
    return event;
  };

  (globalThis as { window?: unknown }).window = fakeWindow;
  (globalThis as { document?: unknown }).document = { scrollingElement: null, body: new FakeElement() };
  (globalThis as { Element?: unknown }).Element = FakeElement;
  (globalThis as { getComputedStyle?: unknown }).getComputedStyle = (el: FakeElement) => ({
    overflowY: el.overflowY,
    overscrollBehaviorY: el.overscrollBehaviorY,
    scrollPaddingBottom: '0px',
  });
  (globalThis as { requestAnimationFrame?: unknown }).requestAnimationFrame = (cb: (now: number) => void) => {
    const id = nextFrameId++;
    scheduledFrames.set(id, cb);
    return id;
  };
  (globalThis as { cancelAnimationFrame?: unknown }).cancelAnimationFrame = (id: number) => {
    scheduledFrames.delete(id);
  };
  Object.defineProperty(globalThis, 'navigator', { value: { platform: 'Linux', userAgent: 'Linux' }, configurable: true });

  const controller = installScrollSmoothing({ durationMs: 100 });
  try {
    const appContent = new FakeElement();
    appContent.clientHeight = 600;
    appContent.scrollHeight = 616; // 16px outer overflow while list is still loading

    const loadingRow = new FakeElement();
    loadingRow.overflowY = 'visible';
    loadingRow.parentElement = appContent;

    // 1. A wheel notch consumed by a descendant (e.g. header fold) must NOT latch appContent.
    dispatchWheel(loadingRow, 120, 1000, (event) => {
      consumeWheel(event);
      event.preventDefault();
    });
    assert.equal(appContent.scrollTop, 0);

    // Mount the child virtual list right afterward (within WHEEL_LATCH_MS).
    const requestList = new FakeElement();
    requestList.clientHeight = 500;
    requestList.scrollHeight = 5000;
    requestList.parentElement = appContent;

    const listRow = new FakeElement();
    listRow.overflowY = 'visible';
    listRow.parentElement = requestList;

    // Next unconsumed wheel over the newly mounted list scrolls requestList immediately, not appContent.
    dispatchWheel(listRow, 120, 1100);
    flushFrames(1300);
    assert.equal(appContent.scrollTop, 0);
    assert.equal(requestList.scrollTop, 120);

    // 2. If appContent genuinely scrolled to its limit while loading, boundary `hold` must NOT
    // refresh latch.at forever: continuous wheeling releases to requestList once WHEEL_LATCH_MS elapses.
    requestList.scrollTop = 0;
    appContent.scrollTop = 0;
    dispatchWheel(loadingRow, 120, 2000);
    flushFrames(2200);
    assert.equal(appContent.scrollTop, 16);

    // Rapid notches inside WHEEL_LATCH_MS (2000..2499) hold at appContent's boundary without extending it.
    dispatchWheel(listRow, 120, 2150);
    dispatchWheel(listRow, 120, 2300);
    dispatchWheel(listRow, 120, 2450);
    flushFrames(2480);
    assert.equal(requestList.scrollTop, 0);

    // Once WHEEL_LATCH_MS passes since the last real movement (t=2000), the very next continuous notch
    // at t=2550 (only 100ms after the prior hold notch!) routes cleanly to requestList.
    dispatchWheel(listRow, 120, 2550);
    flushFrames(2750);
    assert.equal(requestList.scrollTop, 120);
  } finally {
    controller.dispose();
    if (origWindow === undefined) delete (globalThis as { window?: unknown }).window;
    else (globalThis as { window?: unknown }).window = origWindow;
    if (origDocument === undefined) delete (globalThis as { document?: unknown }).document;
    else (globalThis as { document?: unknown }).document = origDocument;
    if (origElement === undefined) delete (globalThis as { Element?: unknown }).Element;
    else (globalThis as { Element?: unknown }).Element = origElement;
    if (origGetComputedStyle === undefined) delete (globalThis as { getComputedStyle?: unknown }).getComputedStyle;
    else (globalThis as { getComputedStyle?: unknown }).getComputedStyle = origGetComputedStyle;
    if (origRAF === undefined) delete (globalThis as { requestAnimationFrame?: unknown }).requestAnimationFrame;
    else (globalThis as { requestAnimationFrame?: unknown }).requestAnimationFrame = origRAF;
    if (origCAF === undefined) delete (globalThis as { cancelAnimationFrame?: unknown }).cancelAnimationFrame;
    else (globalThis as { cancelAnimationFrame?: unknown }).cancelAnimationFrame = origCAF;
    if (origNavigator) Object.defineProperty(globalThis, 'navigator', origNavigator);
  }
});
