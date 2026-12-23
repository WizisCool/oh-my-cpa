import React from 'react';

/**
 * The commit clock a run store paces itself on. Injected so a test can drive frames by hand; the
 * browser default is `requestAnimationFrame` plus the page's visibility.
 */
export interface RunStoreScheduler {
  requestFrame: (callback: (time: number) => void) => number;
  cancelFrame: (handle: number) => void;
  now: () => number;
  isHidden: () => boolean;
  /** Calls `listener` whenever the page is hidden or shown; returns the unsubscribe. */
  onVisibilityChange: (listener: () => void) => () => void;
}

/**
 * The least time between two commits: about 30 a second. A stream delivers one event per token,
 * often faster than the screen refreshes, and every commit re-renders what reads the store, so the
 * floor caps that work however fast the gateway writes. Painting more often than this does not
 * read as smoother text.
 */
export const RUN_STORE_MIN_COMMIT_MS = 33;
/**
 * Frame timestamps jitter by a few milliseconds; without slack a 60Hz frame landing at 32.9ms
 * would wait for the next one and the cadence would fall to 20 a second.
 */
const FRAME_SLACK_MS = 4;

export interface RunStore<S, E> {
  /** The committed state: what React has been, or is about to be, shown. */
  getSnapshot: () => S;
  /** The newest state, including what has not been committed yet. */
  getState: () => S;
  subscribe: (listener: () => void) => () => void;
  /** Folds an event into the next state and schedules a commit on the frame clock. */
  dispatch: (event: E) => void;
  /** Replaces the state outright and commits it at once: a new run, a reset, a settle. */
  reset: (state: S) => void;
  /** Commits whatever is pending now, so a settled run never loses its trailing frame. */
  flush: () => void;
  /** Stops listening to the page's visibility and cancels a pending frame. */
  dispose: () => void;
}

function browserScheduler(): RunStoreScheduler {
  const hasFrames = typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function';
  const hasDocument = typeof document !== 'undefined';
  return {
    requestFrame: hasFrames
      ? callback => window.requestAnimationFrame(callback)
      : callback => setTimeout(() => callback(Date.now()), 16) as unknown as number,
    cancelFrame: hasFrames ? handle => window.cancelAnimationFrame(handle) : handle => clearTimeout(handle),
    now: () => (typeof performance !== 'undefined' ? performance.now() : Date.now()),
    isHidden: () => hasDocument && document.hidden,
    onVisibilityChange: listener => {
      if (!hasDocument) return () => {};
      document.addEventListener('visibilitychange', listener);
      return () => document.removeEventListener('visibilitychange', listener);
    },
  };
}

/**
 * A run's live state, kept outside React.
 *
 * Events fold into a pending state through the same pure reducer a test calls, and a commit
 * publishes it to subscribers on the next animation frame at most every
 * `RUN_STORE_MIN_COMMIT_MS`. While the page is hidden nothing commits - nobody can see it, and a
 * background tab painting a stream is battery spent on nothing - and one commit runs when the page
 * is shown again. A page component that only needs to know whether a run is going reads that
 * through a selector and is not re-rendered by the tokens.
 */
export function createRunStore<S, E>(
  reduce: (state: S, event: E) => S,
  initial: S,
  scheduler: RunStoreScheduler = browserScheduler(),
): RunStore<S, E> {
  let committed = initial;
  let pending = initial;
  let frame: number | undefined;
  let lastCommitAt = Number.NEGATIVE_INFINITY;
  const listeners = new Set<() => void>();

  const commit = () => {
    if (frame !== undefined) scheduler.cancelFrame(frame);
    frame = undefined;
    if (committed === pending) return;
    committed = pending;
    lastCommitAt = scheduler.now();
    for (const listener of [...listeners]) listener();
  };

  const onFrame = () => {
    frame = undefined;
    if (committed === pending || scheduler.isHidden()) return;
    if (scheduler.now() - lastCommitAt + FRAME_SLACK_MS < RUN_STORE_MIN_COMMIT_MS) {
      frame = scheduler.requestFrame(onFrame);
      return;
    }
    commit();
  };

  const schedule = () => {
    if (frame !== undefined || scheduler.isHidden()) return;
    frame = scheduler.requestFrame(onFrame);
  };

  let stopVisibility: (() => void) | undefined;

  const ensureVisibility = () => {
    if (stopVisibility) return;
    stopVisibility = scheduler.onVisibilityChange(() => {
      if (!scheduler.isHidden() && committed !== pending) commit();
    });
  };

  const releaseVisibility = () => {
    if (!stopVisibility) return;
    stopVisibility();
    stopVisibility = undefined;
  };

  return {
    getSnapshot: () => committed,
    getState: () => pending,
    subscribe: listener => {
      if (listeners.size === 0) ensureVisibility();
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) releaseVisibility();
      };
    },
    dispatch: event => {
      const next = reduce(pending, event);
      if (next === pending) return;
      pending = next;
      schedule();
    },
    reset: state => {
      pending = state;
      commit();
    },
    flush: commit,
    dispose: () => {
      releaseVisibility();
      if (frame !== undefined) scheduler.cancelFrame(frame);
      frame = undefined;
    },
  };
}

export interface RunSelectorOptions {
  /**
   * Commits this reader's updates as a transition, so a keystroke in the composer is never queued
   * behind a transcript render. A transition may show the previous value for a frame, so it suits
   * the transcript, never the control that decides whether a send is allowed.
   */
  isTransition?: boolean;
}

/** Store-shaped enough for a selector: what `RunStore` offers React. */
export interface RunSnapshotSource<S> {
  getSnapshot: () => S;
  subscribe: (listener: () => void) => () => void;
}

/**
 * Reads a slice of a run store. The component re-renders only when the selected value changes by
 * `equals`, so a page that selects `isRunning` stays still while the answer streams.
 */
export function useRunSelector<S, T>(
  store: RunSnapshotSource<S>,
  selector: (state: S) => T,
  equals: (a: T, b: T) => boolean = Object.is,
  options: RunSelectorOptions = {},
): T {
  const selectorRef = React.useRef(selector);
  const equalsRef = React.useRef(equals);
  selectorRef.current = selector;
  equalsRef.current = equals;
  const cacheRef = React.useRef<{ state: S; selector: (state: S) => T; value: T } | undefined>(undefined);

  const select = React.useCallback((state: S): T => {
    const cache = cacheRef.current;
    if (cache && cache.state === state && cache.selector === selectorRef.current) return cache.value;
    const next = selectorRef.current(state);
    const value = cache && equalsRef.current(cache.value, next) ? cache.value : next;
    cacheRef.current = { state, selector: selectorRef.current, value };
    return value;
  }, []);

  const isTransition = options.isTransition === true;
  const getSnapshot = React.useCallback(() => select(store.getSnapshot()), [store, select]);
  const subscribeSync = React.useCallback(
    (listener: () => void) => (isTransition ? () => {} : store.subscribe(listener)),
    [store, isTransition],
  );
  const synced = React.useSyncExternalStore(subscribeSync, getSnapshot, getSnapshot);

  const [deferred, setDeferred] = React.useState<{ store: RunSnapshotSource<S>; value: T }>(() => ({ store, value: getSnapshot() }));
  React.useEffect(() => {
    if (!isTransition) return undefined;
    const update = () => {
      const value = getSnapshot();
      React.startTransition(() => {
        setDeferred(current => (current.store === store && equalsRef.current(current.value, value) ? current : { store, value }));
      });
    };
    update();
    return store.subscribe(update);
  }, [store, isTransition, getSnapshot]);

  if (!isTransition) return synced;
  // A store swapped under a transition reader is read directly for the first render.
  return deferred.store === store ? deferred.value : getSnapshot();
}

/** Equality for selectors that build a small object or array of primitives. */
export function shallowEqual<T>(a: T, b: T): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== 'object' || typeof b !== 'object' || a === null || b === null) return false;
  if (Array.isArray(a) !== Array.isArray(b)) return false;
  const keysA = Object.keys(a as object);
  const keysB = Object.keys(b as object);
  if (keysA.length !== keysB.length) return false;
  return keysA.every(key => Object.prototype.hasOwnProperty.call(b, key)
    && Object.is((a as Record<string, unknown>)[key], (b as Record<string, unknown>)[key]));
}
