/**
 * The live usage channel and the read policy that turns its signals into reads.
 *
 * The channel is driven over injected primitives - a fake EventSource, a visibility
 * switch and a manual timer - so reconnects, a stream the server refused, and a tab
 * going to the background are asserted without a browser.
 */
import assert from 'node:assert/strict';
import { test } from 'vitest';

import { createPageActivityMonitor, UNAVAILABLE_RETRY_MS } from '../../src/shared/api/liveChannel.ts';
import {
  createFallbackUsageLiveChannel,
  createLiveReadPolicy,
  createUsageLiveChannel,
  type UsageLiveSignal,
  type UsageLiveState,
} from '../../src/shared/api/usageLive.ts';

const CONNECTING = 0;
const OPEN = 1;
const CLOSED = 2;

class FakeSource {
  readyState = CONNECTING;
  isClosed = false;
  private handlers = new Map<string, Array<() => void>>();
  addEventListener(name: string, handler: () => void) {
    this.handlers.set(name, [...(this.handlers.get(name) ?? []), handler]);
  }
  emit(name: string) {
    for (const handler of this.handlers.get(name) ?? []) handler();
  }
  close() {
    this.isClosed = true;
    this.readyState = CLOSED;
  }
}

function harness() {
  const sources: FakeSource[] = [];
  const timers: Array<{ handler: () => void; ms: number; isCleared: boolean }> = [];
  let isVisible = true;
  let visibilityHandler: (() => void) | null = null;
  const channel = createUsageLiveChannel({
    createSource: () => {
      const source = new FakeSource();
      sources.push(source);
      return source as unknown as EventSource;
    },
    url: () => '/omc/api/v1/usage/live',
    isVisible: () => isVisible,
    onVisibilityChange: (handler) => {
      visibilityHandler = handler;
      return () => {
        visibilityHandler = null;
      };
    },
    setTimer: (handler, ms) => {
      const timer = { handler, ms, isCleared: false };
      timers.push(timer);
      return timer;
    },
    clearTimer: (timer) => {
      (timer as { isCleared: boolean }).isCleared = true;
    },
  });
  const signals: UsageLiveSignal[] = [];
  const states: UsageLiveState[] = [];
  const listener = { onSignal: (signal: UsageLiveSignal) => signals.push(signal), onState: (state: UsageLiveState) => states.push(state) };
  return {
    channel,
    sources,
    timers,
    signals,
    states,
    listener,
    setVisible(next: boolean) {
      isVisible = next;
      visibilityHandler?.();
    },
  };
}

test('every reader of a tab shares one stream, closed when the last one leaves', () => {
  const h = harness();
  const leaveA = h.channel.subscribe(h.listener);
  const leaveB = h.channel.subscribe({ onSignal: () => {} });
  assert.equal(h.sources.length, 1, 'a second reader must not open a second stream');
  leaveA();
  assert.equal(h.sources[0].isClosed, false, 'the stream stays while a reader remains');
  leaveB();
  assert.equal(h.sources[0].isClosed, true);
});

test('ready makes the channel live and is itself a signal, so a reconnect catches up', () => {
  const h = harness();
  h.channel.subscribe(h.listener);
  h.sources[0].readyState = OPEN;
  h.sources[0].emit('ready');
  h.sources[0].emit('usage');
  assert.equal(h.channel.getState(), 'live');
  assert.deepEqual(h.signals, ['ready', 'usage']);
});

test('a dropped stream the browser is retrying reads as connecting, without a second source', () => {
  const h = harness();
  h.channel.subscribe(h.listener);
  h.sources[0].emit('ready');
  h.sources[0].readyState = CONNECTING;
  h.sources[0].emit('error');
  assert.equal(h.channel.getState(), 'connecting', 'readers fall back to polling while it reconnects');
  assert.equal(h.sources.length, 1);
  assert.equal(h.timers.length, 0, 'the browser owns this retry');
});

test('a refused stream is unavailable and is retried by the channel, since EventSource will not', () => {
  const h = harness();
  h.channel.subscribe(h.listener);
  h.sources[0].readyState = CLOSED;
  h.sources[0].emit('error');
  assert.equal(h.channel.getState(), 'unavailable');
  assert.equal(h.timers.length, 1);
  assert.equal(h.timers[0].ms, UNAVAILABLE_RETRY_MS);
  h.timers[0].handler();
  assert.equal(h.sources.length, 2, 'the retry opens a fresh stream');
});

test('a hidden tab closes its stream and reopens it when shown', () => {
  const h = harness();
  h.channel.subscribe(h.listener);
  h.sources[0].emit('ready');
  h.setVisible(false);
  assert.equal(h.sources[0].isClosed, true, 'a hidden reader must not hold a server slot');
  assert.equal(h.channel.getState(), 'connecting');
  h.setVisible(true);
  assert.equal(h.sources.length, 2);
  h.sources[1].emit('ready');
  assert.deepEqual(h.signals, ['ready', 'ready'], 'the return is a signal of its own');
});

test('events from a stream that was replaced are ignored', () => {
  const h = harness();
  h.channel.subscribe(h.listener);
  const stale = h.sources[0];
  h.setVisible(false);
  h.setVisible(true);
  stale.emit('usage');
  assert.deepEqual(h.signals, []);
});

test('a signal during a read is held and costs exactly one follow-up read', () => {
  const policy = createLiveReadPolicy();
  assert.equal(policy.onSignal(false), true, 'an idle reader reads at once');
  assert.equal(policy.onSignal(true), false);
  assert.equal(policy.onSignal(true), false);
  assert.equal(policy.onSignal(true), false);
  assert.equal(policy.onSettled(true), false, 'still busy: hold on');
  assert.equal(policy.onSettled(false), true, 'the held signals become one read');
  assert.equal(policy.onSettled(false), false, 'and only one');
});

test('the fallback tick runs only while no stream is open, someone is looking and nothing is reading', () => {
  const policy = createLiveReadPolicy();
  const base = { isLive: false, isVisible: true, isBusy: false };
  assert.equal(policy.onTick(base), true);
  assert.equal(policy.onTick({ ...base, isLive: true }), false, 'a live stream replaces the poll');
  assert.equal(policy.onTick({ ...base, isVisible: false }), false, 'a hidden tab has no reader');
  assert.equal(policy.onTick({ ...base, isBusy: true }), false, 'a busy read skips the tick rather than queueing it');
});

test('page activity monitor closes SSE streams on pagehide/freeze and reopens on pageshow/resume', () => {
  const docHandlers = new Map<string, Set<() => void>>();
  const winHandlers = new Map<string, Set<() => void>>();
  let visibilityState: DocumentVisibilityState = 'visible';
  const fakeDoc = {
    get visibilityState() {
      return visibilityState;
    },
    addEventListener: (name: string, fn: () => void) => {
      const set = docHandlers.get(name) ?? new Set<() => void>();
      set.add(fn);
      docHandlers.set(name, set);
    },
    removeEventListener: (name: string, fn: () => void) => {
      docHandlers.get(name)?.delete(fn);
    },
  };
  const fakeWin = {
    addEventListener: (name: string, fn: () => void) => {
      const set = winHandlers.get(name) ?? new Set<() => void>();
      set.add(fn);
      winHandlers.set(name, set);
    },
    removeEventListener: (name: string, fn: () => void) => {
      winHandlers.get(name)?.delete(fn);
    },
  };

  const sources: FakeSource[] = [];
  const activity = createPageActivityMonitor({
    doc: fakeDoc as unknown as Document,
    win: fakeWin as unknown as Window,
  });
  const channel = createUsageLiveChannel({
    createSource: () => {
      const source = new FakeSource();
      sources.push(source);
      return source as unknown as EventSource;
    },
    url: () => '/api/v1/usage/live',
    isVisible: activity.isActive,
    onVisibilityChange: activity.subscribe,
    setTimer: () => 0,
    clearTimer: () => {},
  });

  const unsub = channel.subscribe({ onSignal: () => {} });
  assert.equal(sources.length, 1);
  assert.equal(sources[0].isClosed, false);

  for (const fn of winHandlers.get('pagehide') ?? []) fn();
  assert.equal(activity.isActive(), false);
  assert.equal(sources[0].isClosed, true, 'pagehide must close the SSE socket for bfcache/suspension');

  for (const fn of winHandlers.get('pageshow') ?? []) fn();
  assert.equal(activity.isActive(), true);
  assert.equal(sources.length, 2, 'pageshow reopens the stream');

  for (const fn of docHandlers.get('freeze') ?? []) fn();
  assert.equal(sources[1].isClosed, true, 'freeze closes the SSE socket');

  visibilityState = 'hidden';
  for (const fn of docHandlers.get('resume') ?? []) fn();
  assert.equal(sources.length, 2, 'resume while still hidden keeps the socket closed');

  visibilityState = 'visible';
  for (const fn of docHandlers.get('visibilitychange') ?? []) fn();
  assert.equal(sources.length, 3, 'returning visible reopens the socket');

  // Unsubscribing after pagehide drops the pageshow listener; resubscribing once visible must
  // reset stale suspension state and open a fresh stream.
  for (const fn of winHandlers.get('pagehide') ?? []) fn();
  assert.equal(sources[2].isClosed, true);
  unsub();
  assert.equal(winHandlers.get('pageshow')?.size ?? 0, 0);

  const resub = channel.subscribe({ onSignal: () => {} });
  assert.equal(activity.isActive(), true, 'new monitoring lifetime resets stale suspension state');
  assert.equal(sources.length, 4, 'resubscribing on a visible page opens a fresh stream');
  resub();
  assert.equal(sources[3].isClosed, true);
});

test('fallback usage channel activates standalone stream independently only when multiplexed usage is unavailable', () => {
  let primaryState: UsageLiveState = 'connecting';
  let primaryListener: { onSignal: (s: UsageLiveSignal) => void; onState?: (s: UsageLiveState) => void } | null = null;
  let primaryUnsubs = 0;

  let fallbackState: UsageLiveState = 'connecting';
  let fallbackListener: { onSignal: (s: UsageLiveSignal) => void; onState?: (s: UsageLiveState) => void } | null = null;
  let fallbackSubscribes = 0;
  let fallbackUnsubs = 0;

  const combined = createFallbackUsageLiveChannel(
    {
      subscribe(listener) {
        primaryListener = listener;
        listener.onState?.(primaryState);
        return () => {
          primaryListener = null;
          primaryUnsubs += 1;
        };
      },
      getState: () => primaryState,
    },
    {
      subscribe(listener) {
        fallbackSubscribes += 1;
        fallbackListener = listener;
        listener.onState?.(fallbackState);
        return () => {
          fallbackListener = null;
          fallbackUnsubs += 1;
        };
      },
      getState: () => fallbackState,
    },
  );

  const signals: UsageLiveSignal[] = [];
  const states: UsageLiveState[] = [];
  const unsub = combined.subscribe({
    onSignal: (s) => signals.push(s),
    onState: (s) => states.push(s),
  });

  // While primary is connecting or live, standalone fallback stays completely dormant.
  assert.equal(fallbackSubscribes, 0);
  primaryState = 'live';
  primaryListener!.onState?.('live');
  primaryListener!.onSignal('ready');
  assert.equal(fallbackSubscribes, 0);
  assert.equal(combined.getState(), 'live');

  // When primary reports usage unavailable (e.g. rollback or state 503), standalone fallback
  // activates independently WITHOUT tearing down primary.
  primaryState = 'unavailable';
  primaryListener!.onState?.('unavailable');
  assert.equal(primaryUnsubs, 0, 'primary stream is never torn down');
  assert.equal(fallbackSubscribes, 1, 'standalone fallback activates on primary unavailable');
  fallbackState = 'live';
  fallbackListener!.onState?.('live');
  fallbackListener!.onSignal('usage');
  assert.equal(combined.getState(), 'live');
  assert.deepEqual(signals, ['ready', 'usage']);

  // Primary rotating/reconnecting (`connecting`) must keep the admitted standalone fallback alive
  // so the standalone slot is never surrendered before multiplexed usage is confirmed live.
  primaryState = 'connecting';
  primaryListener!.onState?.('connecting');
  assert.equal(fallbackUnsubs, 0, 'admitted fallback stays live across primary connecting');
  assert.equal(combined.getState(), 'live');
  fallbackListener!.onSignal('usage');
  assert.deepEqual(signals, ['ready', 'usage', 'usage']);

  // Once primary confirms live again, standalone fallback detaches cleanly.
  primaryState = 'live';
  primaryListener!.onState?.('live');
  assert.equal(fallbackUnsubs, 1);
  assert.equal(combined.getState(), 'live');

  unsub();
  assert.equal(primaryUnsubs, 1);
});
