import { getAppConfig } from '../types/config';
import { isDemoMode } from '../types/demoMode';
import { createLiveChannel, createPageActivityMonitor, type ChannelDeps, type LiveChannelState } from './liveChannel';
import { stateLiveChannel } from './stateLive';
import { registerTestResetter } from '../utils/testReset';

/**
 * The live usage channel: one server-sent event stream per tab that says "stored
 * usage data changed", shared by every page that shows request records.
 *
 * The stream carries no records. A signal means "re-read", and each reader re-reads
 * with its own filters and cursor, so a merged or missed signal never loses a row -
 * the next read returns everything past the reader's boundary. That keeps this
 * module free of any knowledge of what a page shows.
 *
 * The reconnect, visibility and refusal behaviour is `createLiveChannel`'s; this module names
 * the event and keeps the read policy that turns signals into reads.
 */
export type UsageLiveState = LiveChannelState;
export type UsageLiveSignal = 'ready' | 'usage';

interface Listener {
  onSignal: (signal: UsageLiveSignal) => void;
  onState?: (state: UsageLiveState) => void;
}

/**
 * createUsageLiveChannel builds the shared channel over injectable browser
 * primitives, so the logic suite can drive reconnects and visibility without a
 * browser.
 */
export function createUsageLiveChannel(deps: ChannelDeps) {
  const channel = createLiveChannel({ ...deps, eventName: 'usage' });
  return {
    subscribe(listener: Listener) {
      return channel.subscribe({
        onSignal: (signal) => listener.onSignal(signal as UsageLiveSignal),
        onState: listener.onState,
      });
    },
    getState: channel.getState,
  };
}

/**
 * createLiveReadPolicy decides, for one reader, when a signal or a fallback tick
 * turns into a read.
 *
 * - A signal while a read is in flight (or a manual sync owns the next one) is held,
 *   not dropped and not stacked; when that read settles, exactly one more runs. However
 *   many records land during a slow read, they cost one follow-up read, and none is missed.
 * - A fallback tick runs only while no stream is open, the tab is visible and nothing
 *   is reading. It is skipped rather than queued, so a slow gateway cannot turn the
 *   cadence into a burst of reads the moment it answers.
 */
export function createLiveReadPolicy() {
  let isPending = false;
  return {
    /** A live signal arrived; true means read now. */
    onSignal(isBusy: boolean): boolean {
      if (isBusy) {
        isPending = true;
        return false;
      }
      isPending = false;
      return true;
    },
    /** The reader's read settled; true means the held signal is read now. */
    onSettled(isBusy: boolean): boolean {
      if (!isPending || isBusy) return false;
      isPending = false;
      return true;
    },
    /** One fallback tick; true means read now. */
    onTick({ isLive, isVisible, isBusy }: { isLive: boolean; isVisible: boolean; isBusy: boolean }): boolean {
      return !isLive && isVisible && !isBusy;
    },
    reset() {
      isPending = false;
    },
  };
}

interface UsageSignalChannel {
  subscribe(listener: Listener): () => void;
  getState(): UsageLiveState;
}

/**
 * Wraps the multiplexed `/api/events?usage=1` signal with an independent
 * standalone `/api/v1/usage/live` fallback that activates ONLY when multiplexed
 * usage is unavailable (e.g. during a server rollback or cap contention), without
 * ever tearing down or interrupting the shared `/api/events` connection.
 */
export function createFallbackUsageLiveChannel(
  primary: UsageSignalChannel,
  fallback: UsageSignalChannel,
): UsageSignalChannel {
  const listeners = new Set<Listener>();
  let primaryUnsub: (() => void) | null = null;
  let fallbackUnsub: (() => void) | null = null;
  let primaryState: UsageLiveState = 'connecting';
  let fallbackState: UsageLiveState = 'connecting';

  const effectiveState = (): UsageLiveState => {
    if (primaryState === 'live') return 'live';
    if (fallbackUnsub) return fallbackState;
    return primaryState;
  };

  const notifyState = () => {
    const next = effectiveState();
    for (const listener of listeners) listener.onState?.(next);
  };

  const notifySignal = (signal: UsageLiveSignal) => {
    for (const listener of listeners) listener.onSignal(signal);
  };

  const detachFallback = () => {
    if (!fallbackUnsub) return;
    fallbackUnsub();
    fallbackUnsub = null;
    fallbackState = 'connecting';
  };

  const attachFallback = () => {
    if (fallbackUnsub || listeners.size === 0) return;
    fallbackState = 'connecting';
    fallbackUnsub = fallback.subscribe({
      onSignal: (signal) => {
        if (primaryState !== 'live') notifySignal(signal);
      },
      onState: (next) => {
        fallbackState = next;
        if (primaryState !== 'live') notifyState();
      },
    });
  };

  const ensurePrimary = () => {
    if (primaryUnsub) return;
    primaryState = primary.getState();
    primaryUnsub = primary.subscribe({
      onSignal: (signal) => {
        notifySignal(signal);
      },
      onState: (next) => {
        primaryState = next;
        if (next === 'live') {
          detachFallback();
          notifyState();
        } else if (next === 'unavailable') {
          attachFallback();
          notifyState();
        } else {
          detachFallback();
          notifyState();
        }
      },
    });
    if (primaryState === 'unavailable') {
      attachFallback();
    }
  };

  const cleanupIfEmpty = () => {
    if (listeners.size > 0) return;
    detachFallback();
    primaryUnsub?.();
    primaryUnsub = null;
    primaryState = 'connecting';
  };

  return {
    subscribe(listener: Listener) {
      listeners.add(listener);
      ensurePrimary();
      const current = effectiveState();
      listener.onState?.(current);
      if (current === 'live') {
        listener.onSignal('ready');
      }
      return () => {
        if (!listeners.delete(listener)) return;
        cleanupIfEmpty();
      };
    },
    getState: () => (listeners.size > 0 ? effectiveState() : primary.getState()),
  };
}

let sharedChannel: UsageSignalChannel | null = null;

registerTestResetter(() => {
  sharedChannel = null;
});

/**
 * The tab's one live usage signal channel: prefers multiplexing onto `/api/events?usage=1`
 * so normal tabs use a single SSE socket, and falls back independently to
 * `/api/v1/usage/live` only if multiplexed usage is unavailable, without surrendering
 * an already-admitted state/updates stream.
 */
export function usageLiveChannel() {
  if (!sharedChannel) {
    const primary: UsageSignalChannel = {
      subscribe: (listener) => stateLiveChannel('/api/events').subscribeSignal('usage', listener),
      getState: () => stateLiveChannel('/api/events').getSignalState('usage'),
    };
    const activity = createPageActivityMonitor();
    const standalone = createUsageLiveChannel({
      createSource: (url) => new EventSource(url, { withCredentials: true }),
      url: () => `${getAppConfig().apiBaseUrl}/usage/live`,
      isVisible: activity.isActive,
      onVisibilityChange: activity.subscribe,
      setTimer: (handler, ms) => window.setTimeout(handler, ms),
      clearTimer: (timer) => window.clearTimeout(timer as number),
    });
    const combined = createFallbackUsageLiveChannel(primary, standalone);
    sharedChannel = {
      subscribe(listener: Listener) {
        if (isDemoMode()) {
          listener.onState?.('unavailable');
          return () => undefined;
        }
        return combined.subscribe(listener);
      },
      getState: () => (isDemoMode() ? 'unavailable' : combined.getState()),
    };
  }
  return sharedChannel;
}
