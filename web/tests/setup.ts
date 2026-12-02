import { afterAll, afterEach, beforeEach, vi } from 'vitest';
import { resetSettledRemoteSources } from '../src/components/common/RemoteImage';
import { resetHintWarmup } from '../src/components/common/tooltipIntent';
import { settlePendingRouteLoaders } from '../src/utils/routeLoader';
import { finishOmcApi } from './support/omcApi';

const isBrowserEnvironment = typeof window !== 'undefined';
const cleanup = isBrowserEnvironment
  ? (await import('@testing-library/react')).cleanup
  : undefined;
const clearTestQueryClients = isBrowserEnvironment
  ? (await import('./support/render')).clearTestQueryClients
  : undefined;

// A file's timers end with it. antd's Form debounces its error list with a 10 ms timer that
// unmounting does not cancel, so the last test of a file can leave one behind; fired after the
// jsdom environment is gone, React looks for a window and the run reports an uncaught error that
// no test caused. Nothing a test asserts can depend on a timer that outlives its file.
const pendingTimers = new Set<ReturnType<typeof setTimeout>>();
if (isBrowserEnvironment) {
  const nativeGetComputedStyle = window.getComputedStyle.bind(window);
  window.getComputedStyle = ((elt: Element, _pseudoElt?: string | null) =>
    nativeGetComputedStyle(elt)) as typeof window.getComputedStyle;

  if (typeof window.PointerEvent === 'undefined') {
    class MockPointerEvent extends MouseEvent {
      readonly pointerId: number;
      readonly pointerType: string;
      constructor(type: string, params: PointerEventInit = {}) {
        super(type, params);
        this.pointerId = params.pointerId ?? 1;
        this.pointerType = params.pointerType ?? 'mouse';
      }
    }
    window.PointerEvent = MockPointerEvent as unknown as typeof PointerEvent;
    globalThis.PointerEvent = window.PointerEvent;
  }
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.setPointerCapture ??= () => {};
  Element.prototype.releasePointerCapture ??= () => {};
  Element.prototype.scrollIntoView ??= () => {};

  const schedule = globalThis.setTimeout;
  globalThis.setTimeout = ((handler: (...args: unknown[]) => void, timeout?: number, ...args: unknown[]) => {
    const handle = schedule(() => {
      pendingTimers.delete(handle);
      handler(...args);
    }, timeout);
    pendingTimers.add(handle);
    return handle;
  }) as typeof setTimeout;
}
afterAll(() => {
  for (const handle of pendingTimers) clearTimeout(handle);
  pendingTimers.clear();
});

// jsdom has no layout observers or media queries; antd and the console's responsive
// hooks need both to exist, and nothing here measures through them.
beforeEach(() => {
  if (!isBrowserEnvironment) return;
  window.localStorage.setItem('omc-lang', 'en');
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  // jsdom has no event streams, and the console opens one from the shell and from pages that
  // show live usage. A source that never signals is exactly "no live data", which every reader
  // already handles with its polling fallback; without it the constructor throws on every mount
  // and the attempt itself becomes the slowest thing in a long test.
  vi.stubGlobal('EventSource', class {
    static readonly CLOSED = 2;
    readyState = 0;
    addEventListener() {}
    removeEventListener() {}
    close() {}
  });
  if (!window.matchMedia) {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false, media: query, onchange: null, addListener() {}, removeListener() {},
      addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    }));
  }
});

// Vitest globals are deliberately disabled, so RTL cleanup is explicit. Queries
// and response rendezvous, not synthetic geometry or blanket error suppression,
// define readiness in this layer.
afterEach(async () => {
  try {
    cleanup?.();
    clearTestQueryClients?.();
    resetSettledRemoteSources();
    resetHintWarmup();
    await settlePendingRouteLoaders();
  } finally {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    if (isBrowserEnvironment) {
      window.localStorage.clear();
      delete window.__OMCPA_CONFIG__;
    }
    finishOmcApi();
  }
});
