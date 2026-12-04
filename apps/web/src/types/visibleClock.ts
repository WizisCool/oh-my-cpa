/** One wall clock for visible countdown consumers; no background-tab ticks. */
export function createVisibleClock(intervalMS = 15_000) {
  let nowMS = Date.now();
  let hasIdleSnapshot = false;
  let timer: number | undefined;
  const listeners = new Set<() => void>();

  const tick = () => {
    nowMS = Date.now();
    listeners.forEach((listener) => listener());
  };
  const stop = () => {
    if (timer !== undefined) window.clearInterval(timer);
    timer = undefined;
  };
  const updateVisibility = () => {
    stop();
    if (document.visibilityState !== 'visible') return;
    tick();
    timer = window.setInterval(tick, intervalMS);
  };

  return {
    getSnapshot: () => nowMS,
    // Refresh once when waking from idle so initial render starts on the live clock instead of a
    // pre-unmount timestamp, while keeping repeated reads within the same render pass identical.
    getActiveSnapshot: () => {
      if (listeners.size === 0 && (!hasIdleSnapshot || Math.abs(Date.now() - nowMS) >= intervalMS)) {
        nowMS = Date.now();
        hasIdleSnapshot = true;
      }
      return nowMS;
    },
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      hasIdleSnapshot = false;
      if (listeners.size === 1) {
        document.addEventListener('visibilitychange', updateVisibility);
        updateVisibility();
      }
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
          stop();
          hasIdleSnapshot = false;
          document.removeEventListener('visibilitychange', updateVisibility);
        }
      };
    },
  };
}
