import { ensureAnimationFrameShim, releaseAnimationFramesOnExit } from './support/animationFrame';
import { afterAll, afterEach, beforeEach, vi } from 'vitest';
import { resetSettledRemoteSources } from '../src/shared/components/common/RemoteImage';
import { resetHintWarmup } from '../src/shared/components/common/tooltipIntent';
import { settlePendingRouteLoaders } from '../src/shared/utils/routeLoader';
import { runTestResetters } from '../src/shared/utils/testReset';
import { finishOmcApi } from './support/omcApi';

const initialHref = typeof window !== 'undefined' ? window.location.href : '/';

const isBrowserEnvironment = typeof window !== 'undefined';

class TestResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}

class TestEventSource {
  static readonly CLOSED = 2;
  readyState = 0;
  addEventListener() {}
  removeEventListener() {}
  close() {}
}

const defaultMatchMedia = (query: string) => ({
  matches: false,
  media: query,
  onchange: null,
  addListener() {},
  removeListener() {},
  addEventListener() {},
  removeEventListener() {},
  dispatchEvent() { return true; },
});

function installJsdomShims() {
  if (!isBrowserEnvironment) return;
  if (typeof globalThis.ResizeObserver === 'undefined') {
    (globalThis as Record<string, unknown>).ResizeObserver = TestResizeObserver;
  }
  if (typeof globalThis.EventSource === 'undefined') {
    (globalThis as Record<string, unknown>).EventSource = TestEventSource;
  }
  if (!window.matchMedia) {
    (window as unknown as Record<string, unknown>).matchMedia = defaultMatchMedia;
  }
}

installJsdomShims();
const cleanup = isBrowserEnvironment
  ? (await import('@testing-library/react')).cleanup
  : undefined;
const clearTestQueryClients = isBrowserEnvironment
  ? (await import('./support/render')).clearTestQueryClients
  : undefined;

// A file's timers end with it. Pending component timers that unmounting does not cancel can
// outlive the last test of a file; fired after the jsdom environment is gone, React looks for a
// window and the run reports an uncaught error that no test caused. Nothing a test asserts can
// depend on a timer that outlives its file.
if (isBrowserEnvironment) {
  const pendingTimers = new Set<ReturnType<typeof setTimeout>>();
  const nativeGetComputedStyle = window.getComputedStyle;
  window.getComputedStyle = ((elt: Element, _pseudoElt?: string | null) =>
    nativeGetComputedStyle.call(window, elt)) as typeof window.getComputedStyle;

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
  const cancel = globalThis.clearTimeout;
  globalThis.setTimeout = ((handler: (...args: unknown[]) => void, timeout?: number, ...args: unknown[]) => {
    const handle = schedule(() => {
      pendingTimers.delete(handle);
      handler(...args);
    }, timeout);
    pendingTimers.add(handle);
    return handle;
  }) as typeof setTimeout;
  globalThis.clearTimeout = ((handle: ReturnType<typeof setTimeout>) => {
    pendingTimers.delete(handle);
    cancel(handle);
  }) as typeof clearTimeout;

  // The setup file runs again in the same jsdom worker. Restore the originals so the
  // next file does not wrap this file's functions and keep its timer set alive.
  afterAll(() => {
    for (const handle of pendingTimers) cancel(handle);
    pendingTimers.clear();
    releaseAnimationFramesOnExit();
    globalThis.setTimeout = schedule;
    globalThis.clearTimeout = cancel;
    window.getComputedStyle = nativeGetComputedStyle;
  });
}

// jsdom has no layout observers or media queries; UI primitives and the console's responsive
// hooks need both to exist, and nothing here measures through them.
beforeEach(() => {
  if (!isBrowserEnvironment) return;
  window.localStorage.setItem('omc-lang', 'en');
  installJsdomShims();
});

// Vitest globals are deliberately disabled, so RTL cleanup is explicit. Queries
// and response rendezvous, not synthetic geometry or blanket error suppression,
// define readiness in this layer.
afterEach(async () => {
  if (vi.isFakeTimers()) {
    vi.useRealTimers();
  }
  try {
    cleanup?.();
    clearTestQueryClients?.();
    resetSettledRemoteSources();
    resetHintWarmup();
    await settlePendingRouteLoaders();
  } finally {
    if (vi.isFakeTimers()) {
      vi.useRealTimers();
    }
    vi.unstubAllGlobals();
    installJsdomShims();
    vi.restoreAllMocks();
    runTestResetters();
    if (isBrowserEnvironment) {
      ensureAnimationFrameShim();
      if (document.activeElement instanceof HTMLElement && document.activeElement !== document.body) {
        document.activeElement.blur();
      }
      window.getSelection()?.removeAllRanges();
      window.localStorage.clear();
      window.sessionStorage.clear();
      if (window.location.href !== initialHref) {
        window.history.replaceState(null, '', initialHref);
      }
      document.documentElement.className = '';
      document.documentElement.style.cssText = '';
      document.documentElement.lang = '';
      document.documentElement.removeAttribute('dir');
      delete document.documentElement.dataset.reducedMotion;
      delete window.__OMCPA_CONFIG__;
    }
    finishOmcApi();
  }
});
