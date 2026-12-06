const CONTROLLER_KEY = Symbol.for('omc.test.rafController');

interface RafController {
  ensureGlobals: () => void;
  unrefTimer: () => void;
}

/**
 * Installs a worker-scoped requestAnimationFrame implementation on jsdom's shared window.
 * jsdom@30 looks up setInterval/clearInterval dynamically on globalThis; when a fake-timer test
 * mocks setInterval and tears down before a 16ms frame fires (for instance via module-cached
 * motion-dom schedulers or partial toFake configs), jsdom's internal active-frame counter never
 * decrements back to 0 and permanently deadlocks requestAnimationFrame for the worker.
 *
 * Pending callbacks must never be discarded between tests or files in an isolate:false worker:
 * motion-dom and Base UI schedulers flip module/hook state before calling requestAnimationFrame
 * and only reset that state when their callback executes or is explicitly cancelled.
 */
function ensureRafController(): RafController | undefined {
  if (typeof window === 'undefined') return undefined;
  const globalRecord = globalThis as Record<PropertyKey, unknown>;
  const existing = globalRecord[CONTROLLER_KEY] as RafController | undefined;
  if (existing) return existing;

  const nativeSetTimeout = globalThis.setTimeout;
  const nativeClearTimeout = globalThis.clearTimeout;
  const nativeNow = performance.now.bind(performance);

  let nextHandle = 1;
  const callbacks = new Map<number, FrameRequestCallback>();
  let pendingInBatch: Set<number> | null = null;
  let frameTimer: ReturnType<typeof setTimeout> | null = null;

  function dispatchBatch(): void {
    frameTimer = null;
    if (typeof window === 'undefined' || typeof document === 'undefined') {
      callbacks.clear();
      pendingInBatch = null;
      return;
    }
    if (callbacks.size === 0) return;
    const timestamp = nativeNow();
    const batch = [...callbacks.entries()];
    callbacks.clear();
    const activeHandles = new Set(batch.map(([handle]) => handle));
    pendingInBatch = activeHandles;
    try {
      for (const [handle, callback] of batch) {
        if (!activeHandles.delete(handle)) continue;
        try {
          callback(timestamp);
        } catch (error) {
          nativeSetTimeout(() => {
            throw error;
          }, 0);
        }
      }
    } finally {
      if (pendingInBatch === activeHandles) {
        pendingInBatch = null;
      }
    }
  }

  function requestAnimationFrameShim(callback: FrameRequestCallback): number {
    if (typeof callback !== 'function') {
      throw new TypeError("Failed to execute 'requestAnimationFrame' on 'Window': parameter 1 is not of type 'Function'.");
    }
    const handle = nextHandle++;
    callbacks.set(handle, callback);
    if (frameTimer === null) {
      frameTimer = nativeSetTimeout(dispatchBatch, 16);
    } else if (typeof frameTimer === 'object' && frameTimer !== null && 'ref' in frameTimer) {
      (frameTimer as { ref?: () => void }).ref?.();
    }
    return handle;
  }

  function cancelAnimationFrameShim(handle: number): void {
    const normalized = Number(handle);
    if (!Number.isFinite(normalized)) return;
    callbacks.delete(normalized);
    pendingInBatch?.delete(normalized);
    if (callbacks.size === 0 && frameTimer !== null) {
      nativeClearTimeout(frameTimer);
      frameTimer = null;
    }
  }

  function ensureGlobals(): void {
    if (typeof window === 'undefined') return;
    if (window.requestAnimationFrame !== requestAnimationFrameShim) {
      window.requestAnimationFrame = requestAnimationFrameShim;
    }
    if (window.cancelAnimationFrame !== cancelAnimationFrameShim) {
      window.cancelAnimationFrame = cancelAnimationFrameShim;
    }
    if (globalThis.requestAnimationFrame !== requestAnimationFrameShim) {
      globalThis.requestAnimationFrame = requestAnimationFrameShim;
    }
    if (globalThis.cancelAnimationFrame !== cancelAnimationFrameShim) {
      globalThis.cancelAnimationFrame = cancelAnimationFrameShim;
    }
  }

  function unrefTimer(): void {
    if (typeof frameTimer === 'object' && frameTimer !== null && 'unref' in frameTimer) {
      (frameTimer as { unref?: () => void }).unref?.();
    }
  }

  ensureGlobals();

  const controller: RafController = {
    ensureGlobals,
    unrefTimer,
  };

  globalRecord[CONTROLLER_KEY] = controller;
  return controller;
}

const rafController = ensureRafController();

export function ensureAnimationFrameShim(): void {
  rafController?.ensureGlobals();
}

export function releaseAnimationFramesOnExit(): void {
  rafController?.unrefTimer();
}
