/**
 * The shared server-sent event channel behind a console surface.
 *
 * Two surfaces use it - live usage data and the stored update observations - and both need the
 * same lifecycle, so it lives here once rather than twice: one stream per tab shared by every
 * reader, a signal that means "re-read" and carries nothing, a reconnect that is the browser's
 * job until the server refuses the stream, and a hidden tab that holds no server slot.
 *
 * States:
 * - `connecting`: opening, or the browser is reconnecting after a drop or after the
 *   server ended the stream's lifetime. Readers keep their fallback poll.
 * - `live`: the stream is open. Readers rely on signals.
 * - `unavailable`: the server answered without a stream - 204 when the deployment has no
 *   source (a demonstration, or a build without one), or 503 at the reader limit.
 *   EventSource does not retry a non-200 answer, so this module retries after
 *   `UNAVAILABLE_RETRY_MS`; readers poll meanwhile.
 *
 * The stream is closed while the tab is hidden and reopened when it is shown. Reopening emits
 * `ready`, which every reader treats as a signal, so a tab returning from the background
 * catches up.
 */
export type LiveChannelState = 'connecting' | 'live' | 'unavailable';

export const UNAVAILABLE_RETRY_MS = 30_000;

/** EventSource.CLOSED, spelled out so the logic suite runs where EventSource does not exist. */
const EVENT_SOURCE_CLOSED = 2;

interface Listener {
  onSignal: (signal: string) => void;
  onState?: (state: LiveChannelState) => void;
}

export interface LiveChannelDeps {
  /** The event name the server sends for a change, beside `ready`. */
  eventName: string;
  createSource: (url: string) => EventSource;
  url: () => string;
  isVisible: () => boolean;
  onVisibilityChange: (handler: () => void) => () => void;
  setTimer: (handler: () => void, ms: number) => unknown;
  clearTimer: (timer: unknown) => void;
}

export interface PageActivityTargets {
  readonly doc?: Pick<Document, 'visibilityState' | 'addEventListener' | 'removeEventListener'> | null;
  readonly win?: Pick<Window, 'addEventListener' | 'removeEventListener'> | null;
}

export interface PageActivityMonitor {
  readonly isActive: () => boolean;
  readonly subscribe: (handler: () => void) => () => void;
}

/**
 * Tracks whether the document is actively foregrounded and eligible to hold live SSE sockets.
 *
 * Beyond `visibilitychange`, this also listens to `pagehide`/`pageshow` and Page Lifecycle
 * `freeze`/`resume` events so iOS Safari and mobile Chromium release `EventSource` connections
 * before suspension or bfcache entry, and cleanly reopen them on return.
 */
export function createPageActivityMonitor(targets: PageActivityTargets = {}): PageActivityMonitor {
  const doc = targets.doc !== undefined ? targets.doc : (typeof document !== 'undefined' ? document : null);
  const win = targets.win !== undefined ? targets.win : (typeof window !== 'undefined' ? window : null);
  let isSuspended = false;
  let activeSubscriptions = 0;

  const isActive = () => !isSuspended && (!doc || doc.visibilityState === 'visible');

  const subscribe = (handler: () => void): (() => void) => {
    // Starting a new monitoring lifetime after all listeners detached cannot rely on a
    // previous `isSuspended` flag because `pageshow`/`resume` may have fired while unsubscribed.
    if (activeSubscriptions === 0) {
      isSuspended = false;
    }
    activeSubscriptions += 1;
    let isDetached = false;
    const onVisibility = () => {
      if (!doc || doc.visibilityState === 'visible') {
        isSuspended = false;
      }
      handler();
    };
    const onSuspend = () => {
      isSuspended = true;
      handler();
    };
    const onResume = () => {
      isSuspended = false;
      handler();
    };
    doc?.addEventListener('visibilitychange', onVisibility);
    doc?.addEventListener('freeze', onSuspend);
    doc?.addEventListener('resume', onResume);
    win?.addEventListener('pagehide', onSuspend);
    win?.addEventListener('pageshow', onResume);
    return () => {
      if (isDetached) return;
      isDetached = true;
      activeSubscriptions = Math.max(0, activeSubscriptions - 1);
      doc?.removeEventListener('visibilitychange', onVisibility);
      doc?.removeEventListener('freeze', onSuspend);
      doc?.removeEventListener('resume', onResume);
      win?.removeEventListener('pagehide', onSuspend);
      win?.removeEventListener('pageshow', onResume);
    };
  };

  return { isActive, subscribe };
}

/**
 * The browser primitives a channel is built over. Each consumer supplies its own event name, so
 * the per-surface modules declare only this shape and the shared implementation owns the
 * lifecycle.
 */
export type ChannelDeps = Omit<LiveChannelDeps, 'eventName'>;

/** createLiveChannel builds a channel over injectable browser primitives, so the logic suite can drive reconnects and visibility without a browser. */
export function createLiveChannel(deps: LiveChannelDeps) {
  const listeners = new Set<Listener>();
  let source: EventSource | null = null;
  let state: LiveChannelState = 'connecting';
  let retryTimer: unknown = null;
  let detachVisibility: (() => void) | null = null;

  const setState = (next: LiveChannelState) => {
    if (next === state) return;
    state = next;
    for (const listener of listeners) listener.onState?.(next);
  };
  const signal = (kind: string) => {
    for (const listener of listeners) listener.onSignal(kind);
  };

  const close = () => {
    if (retryTimer !== null) {
      deps.clearTimer(retryTimer);
      retryTimer = null;
    }
    if (source) {
      source.close();
      source = null;
    }
  };

  const open = () => {
    if (source || retryTimer !== null || listeners.size === 0 || !deps.isVisible()) return;
    setState('connecting');
    let opened: EventSource;
    try {
      opened = deps.createSource(deps.url());
    } catch {
      setState('unavailable');
      retryTimer = deps.setTimer(() => { retryTimer = null; open(); }, UNAVAILABLE_RETRY_MS);
      return;
    }
    source = opened;
    opened.addEventListener('ready', () => {
      if (source !== opened) return;
      setState('live');
      signal('ready');
    });
    opened.addEventListener(deps.eventName, () => {
      if (source !== opened) return;
      signal(deps.eventName);
    });
    opened.addEventListener('error', () => {
      if (source !== opened) return;
      // CONNECTING means the browser is already retrying (a dropped connection, or the server
      // ending the stream's lifetime). CLOSED means it gave up: the answer was not a stream, so
      // retrying is this module's job.
      if (opened.readyState === EVENT_SOURCE_CLOSED) {
        source = null;
        setState('unavailable');
        retryTimer = deps.setTimer(() => { retryTimer = null; open(); }, UNAVAILABLE_RETRY_MS);
      } else {
        setState('connecting');
      }
    });
  };

  const handleVisibility = () => {
    if (deps.isVisible()) open();
    else {
      close();
      setState('connecting');
    }
  };

  return {
    subscribe(listener: Listener): () => void {
      listeners.add(listener);
      listener.onState?.(state);
      if (!detachVisibility) detachVisibility = deps.onVisibilityChange(handleVisibility);
      open();
      return () => {
        if (!listeners.delete(listener)) return;
        if (listeners.size > 0) return;
        close();
        detachVisibility?.();
        detachVisibility = null;
        state = 'connecting';
      };
    },
    getState: () => state,
  };
}

export interface SignalChannel<TSignal extends string = string> {
  subscribe(listener: {
    onSignal: (signal: TSignal) => void;
    onState?: (state: LiveChannelState) => void;
  }): () => void;
  getState(): LiveChannelState;
}

/**
 * Combines a multiplexed primary signal channel with an independent standalone
 * fallback channel. The fallback activates ONLY when the primary reports
 * `unavailable` and stays admitted across transient primary `connecting` rotations
 * until multiplexed delivery is confirmed `live` again or the last reader leaves.
 */
export function createFallbackSignalChannel<TSignal extends string>(
  primary: SignalChannel<TSignal>,
  fallback: SignalChannel<TSignal>,
): SignalChannel<TSignal> {
  type TypedListener = {
    onSignal: (signal: TSignal) => void;
    onState?: (state: LiveChannelState) => void;
  };
  const listeners = new Set<TypedListener>();
  let primaryUnsub: (() => void) | null = null;
  let fallbackUnsub: (() => void) | null = null;
  let primaryState: LiveChannelState = 'connecting';
  let fallbackState: LiveChannelState = 'connecting';

  const effectiveState = (): LiveChannelState => {
    if (primaryState === 'live') return 'live';
    if (fallbackUnsub) return fallbackState;
    return primaryState;
  };

  const notifyState = () => {
    const next = effectiveState();
    for (const listener of listeners) listener.onState?.(next);
  };

  const notifySignal = (signal: TSignal) => {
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
          // Keep an already-admitted standalone fallback alive across transient
          // primary reconnects (`connecting`) until primary confirms `live`.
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
    subscribe(listener: TypedListener) {
      listeners.add(listener);
      ensurePrimary();
      const current = effectiveState();
      listener.onState?.(current);
      if (current === 'live') {
        listener.onSignal('ready' as TSignal);
      }
      return () => {
        if (!listeners.delete(listener)) return;
        cleanupIfEmpty();
      };
    },
    getState: () => (listeners.size > 0 ? effectiveState() : primary.getState()),
  };
}
