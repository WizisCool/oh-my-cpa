import React from 'react';
import type { QueryClient } from '@tanstack/react-query';
import type { NavigateOptions, To } from 'react-router-dom';
import type { RouteLoadingBody } from '../components/common/PageLoading';
import { bindSchedulerTransitionReader, sharedFrameScheduler } from './frameScheduler';
import { bindResizeHubTransitionSource } from './resizeObserverHub';
import { runWithLowFetchPriority } from '../api/client';

export type RoutePriority = 'critical' | 'high' | 'normal';
export type RouteTransitionMode = 'concurrent' | 'immediate';

export interface RoutePrefetchContext {
  readonly queryClient: QueryClient;
  readonly pathname: string;
  readonly search?: string;
  readonly timeZone: string;
  /** True when triggered speculatively (hover/focus/idle) rather than for the active landing route. */
  readonly isSpeculative?: boolean;
}

export interface RouteDescriptor {
  /** Canonical path (e.g. `'/dashboard'`) or prefix when `matchPrefix` is true (e.g. `'/plugin-pages/'`). */
  readonly path: string;
  readonly matchPrefix?: boolean;
  /** Prewarming tier: `critical` warms first on boot/idle, followed by `high`; `normal` warms on intent. */
  readonly priority: RoutePriority;
  /** Skeleton geometry frame rendered while the route's chunk downloads. */
  readonly loadingBody?: RouteLoadingBody;
  /** The page shows no title of its own, so the desktop top bar names it. Every other page is named by its heading. */
  readonly isTitledByShell?: boolean;
  /** Concurrent transition mode (`React.startTransition`) vs immediate synchronous navigation. */
  readonly transition?: RouteTransitionMode;
  /** Preloads the route's primary chunk and any critical lazy sub-chunks (e.g. ECharts modules). */
  readonly preloadChunk: () => Promise<unknown>;
  /**
   * Optional silent SWR data prewarmer invoked on authenticated navigation intent.
   * Must only read idempotent, secret-free, non-audited local endpoints (`meta: { silent: true }`).
   */
  readonly prefetchData?: (ctx: RoutePrefetchContext) => Promise<unknown> | void;
}

export interface RouteRegistryOptions {
  /** Cooldown window in ms preventing repeated intent prefetches on pointer sweep. Defaults to `2500`. */
  readonly intentCooldownMs?: number;
  /** Quiet delay in ms before starting speculative idle prewarming so cold boot settles first. */
  readonly idleInitialDelayMs?: number;
  readonly now?: () => number;
  readonly scheduleIdle?: (callback: () => void) => () => void;
  readonly isVisible?: () => boolean;
  /**
   * Decides whether speculative idle chunk prewarming should run on the current device/network.
   * Mobile / coarse-pointer / Save-Data devices skip background prewarming to avoid inflating
   * WebContent memory (and OS eviction pressure) or triggering aborted dynamic imports on suspend.
   */
  readonly canIdlePrewarm?: () => boolean;
}

export interface RouteRegistry {
  readonly descriptors: readonly RouteDescriptor[];
  resolve: (pathname: string) => RouteDescriptor | undefined;
  preloadChunk: (pathname: string) => Promise<void>;
  /** Synchronously reports whether the resolved route's JS chunk has already finished loading. */
  isChunkLoaded: (pathname: string) => boolean;
  /** Marks a route's chunk as loaded (e.g. once it has mounted through the router). */
  markChunkLoaded: (pathname: string) => void;
  warmIntent: (pathname: string, context?: RoutePrefetchContext) => void;
  /**
   * Progressively prewarms `critical` and `high` route chunks during browser idle periods,
   * and when `prefetchContext` is supplied, follows with low-priority read-only data warming.
   */
  scheduleIdlePrewarm: (
    excludePath?: string,
    prefetchContext?: Omit<RoutePrefetchContext, 'pathname' | 'isSpeculative'>,
  ) => () => void;
  resetCooldowns: () => void;
}

function normalizePathname(raw: string): string {
  // The router serves `/agent/` as `/agent`, so the registry has to know it by the same name.
  const withoutQuery = (raw.split('?')[0]?.split('#')[0] ?? '').replace(/\/+$/, '');
  if (!withoutQuery) return '/dashboard';
  return withoutQuery.startsWith('/') ? withoutQuery : `/${withoutQuery}`;
}

function defaultScheduleIdle(callback: () => void): () => void {
  const win = typeof window !== 'undefined'
    ? (window as Window & {
        requestIdleCallback?: (cb: () => void, opts?: { timeout: number }) => number;
        cancelIdleCallback?: (id: number) => void;
      })
    : undefined;
  if (win && typeof win.requestIdleCallback === 'function') {
    const handle = win.requestIdleCallback(callback, { timeout: 1200 });
    return () => win.cancelIdleCallback?.(handle);
  }
  const timer = setTimeout(callback, 120);
  return () => clearTimeout(timer);
}

function defaultCanIdlePrewarm(): boolean {
  if (typeof window === 'undefined') return true;
  if (typeof window.matchMedia === 'function') {
    if (window.matchMedia('(max-width: 900px)').matches) return false;
    if (window.matchMedia('(pointer: coarse)').matches) return false;
  }
  if (typeof navigator !== 'undefined') {
    const nav = navigator as Navigator & {
      connection?: { saveData?: boolean; effectiveType?: string };
      deviceMemory?: number;
    };
    if (nav.connection?.saveData) return false;
    if (nav.connection?.effectiveType === '2g' || nav.connection?.effectiveType === 'slow-2g') return false;
    if (typeof nav.deviceMemory === 'number' && nav.deviceMemory <= 2) return false;
  }
  return true;
}

/**
 * Central registry binding route descriptors to chunk preloading, intent data prewarming, and
 * idle-time progressive warmups.
 */
export function createRouteRegistry(
  descriptors: readonly RouteDescriptor[],
  options: RouteRegistryOptions = {},
): RouteRegistry {
  const intentCooldownMs = options.intentCooldownMs ?? 2500;
  // Delay speculative idle warming in real browsers so cold boot and landing-route fetches
  // never compete with background chunk downloads; unit tests supplying custom `scheduleIdle` run immediately.
  const idleInitialDelayMs = options.idleInitialDelayMs ?? (options.scheduleIdle ? 0 : 2500);
  const now = options.now ?? (() => (typeof performance !== 'undefined' ? performance.now() : Date.now()));
  const scheduleIdle = options.scheduleIdle ?? defaultScheduleIdle;
  const isVisible = options.isVisible ?? (() => typeof document === 'undefined' || document.visibilityState === 'visible');
  const canIdlePrewarm = options.canIdlePrewarm ?? defaultCanIdlePrewarm;

  const exactMap = new Map<string, RouteDescriptor>();
  const prefixList: RouteDescriptor[] = [];
  for (const descriptor of descriptors) {
    if (descriptor.matchPrefix) prefixList.push(descriptor);
    else exactMap.set(descriptor.path, descriptor);
  }
  prefixList.sort((left, right) => right.path.length - left.path.length);

  const lastIntentAt = new Map<string, number>();
  const loadedChunks = new Set<string>();

  const resolve = (rawPath: string): RouteDescriptor | undefined => {
    const pathname = normalizePathname(rawPath);
    const exact = exactMap.get(pathname);
    if (exact) return exact;
    return prefixList.find((entry) => pathname === entry.path || pathname.startsWith(entry.path));
  };

  const loadDescriptorChunk = async (descriptor: RouteDescriptor): Promise<void> => {
    try {
      await descriptor.preloadChunk();
      loadedChunks.add(descriptor.path);
    } catch {
      // Chunk preloads are advisory; navigation error boundaries handle real load failures.
    }
  };

  const preloadChunk = async (rawPath: string): Promise<void> => {
    const descriptor = resolve(rawPath);
    if (!descriptor) return;
    await loadDescriptorChunk(descriptor);
  };

  const isChunkLoaded = (rawPath: string): boolean => {
    const descriptor = resolve(rawPath);
    return descriptor ? loadedChunks.has(descriptor.path) : false;
  };

  const markChunkLoaded = (rawPath: string): void => {
    const descriptor = resolve(rawPath);
    if (descriptor) loadedChunks.add(descriptor.path);
  };

  const runPrefetchData = (descriptor: RouteDescriptor, rawPath: string, context: RoutePrefetchContext): Promise<void> => {
    if (!descriptor.prefetchData) return Promise.resolve();
    const key = `${descriptor.path}:${normalizePathname(rawPath)}`;
    const current = now();
    const previous = lastIntentAt.get(key);
    if (previous !== undefined && current - previous < intentCooldownMs) return Promise.resolve();
    lastIntentAt.set(key, current);
    const invoke = () => descriptor.prefetchData!(context);
    try {
      const result = context.isSpeculative ? runWithLowFetchPriority(invoke) : invoke();
      return Promise.resolve(result).then(() => undefined, () => undefined);
    } catch {
      // Prefetch hints are strictly advisory and must never disrupt navigation.
      return Promise.resolve();
    }
  };

  return {
    descriptors,
    resolve,
    preloadChunk,
    isChunkLoaded,
    markChunkLoaded,
    warmIntent(rawPath, context) {
      const descriptor = resolve(rawPath);
      if (!descriptor) return;
      void loadDescriptorChunk(descriptor);
      if (!context || !descriptor.prefetchData) return;
      void runPrefetchData(descriptor, rawPath, context);
    },
    scheduleIdlePrewarm(excludePath, prefetchContext) {
      if (!canIdlePrewarm()) return () => undefined;
      const skipped = excludePath ? normalizePathname(excludePath) : undefined;
      const ordered = [
        ...descriptors.filter((d) => d.priority === 'critical' && d.path !== skipped && !loadedChunks.has(d.path)),
        ...descriptors.filter((d) => d.priority === 'high' && d.path !== skipped && !loadedChunks.has(d.path)),
      ];
      // Restrict idle background data warming to the top 3 adjacent read-only workspaces;
      // all remaining routes warm data on pointer hover/down/focus so we never flood the network.
      const IDLE_DATA_ROUTES = new Set(['/usage/events', '/oauth-management', '/insights']);
      const dataQueue = prefetchContext
        ? descriptors.filter((d) => d.path !== skipped && IDLE_DATA_ROUTES.has(d.path) && typeof d.prefetchData === 'function')
        : [];
      if (ordered.length === 0 && dataQueue.length === 0) return () => undefined;

      let chunkIndex = 0;
      let dataIndex = 0;
      let cancelled = false;
      let delayTimer: ReturnType<typeof setTimeout> | undefined;
      let cancelCurrent: (() => void) | undefined;

      const cancelPending = () => {
        cancelled = true;
        if (delayTimer !== undefined) {
          clearTimeout(delayTimer);
          delayTimer = undefined;
        }
        cancelCurrent?.();
        cancelCurrent = undefined;
      };

      const onVisibilityOrHide = () => {
        if (!isVisible()) cancelPending();
      };

      const scheduleNext = () => {
        if (!cancelled && isVisible() && (chunkIndex < ordered.length || dataIndex < dataQueue.length)) {
          cancelCurrent = scheduleIdle(step);
        }
      };

      const step = () => {
        cancelCurrent = undefined;
        if (cancelled) return;
        if (!isVisible() || !canIdlePrewarm()) {
          cancelPending();
          return;
        }
        while (chunkIndex < ordered.length && loadedChunks.has(ordered[chunkIndex]!.path)) {
          chunkIndex += 1;
        }
        if (chunkIndex < ordered.length) {
          const next = ordered[chunkIndex++]!;
          void loadDescriptorChunk(next).finally(scheduleNext);
          return;
        }
        if (prefetchContext && dataIndex < dataQueue.length) {
          const next = dataQueue[dataIndex++]!;
          void runPrefetchData(next, next.path, {
            ...prefetchContext,
            pathname: next.path,
            isSpeculative: true,
          }).finally(scheduleNext);
        }
      };

      if (typeof document !== 'undefined') {
        document.addEventListener('visibilitychange', onVisibilityOrHide);
      }
      if (typeof window !== 'undefined') {
        window.addEventListener('pagehide', cancelPending);
      }
      if (idleInitialDelayMs > 0) {
        delayTimer = setTimeout(() => {
          delayTimer = undefined;
          if (!cancelled && isVisible()) cancelCurrent = scheduleIdle(step);
        }, idleInitialDelayMs);
      } else {
        cancelCurrent = scheduleIdle(step);
      }
      return () => {
        cancelPending();
        if (typeof document !== 'undefined') {
          document.removeEventListener('visibilitychange', onVisibilityOrHide);
        }
        if (typeof window !== 'undefined') {
          window.removeEventListener('pagehide', cancelPending);
        }
      };
    },
    resetCooldowns() {
      lastIntentAt.clear();
    },
  };
}

export interface RouteTransitionStoreOptions {
  readonly requestFrame?: (callback: () => void) => unknown;
  readonly pokeScheduler?: () => void;
}

/**
 * Lightweight external store tracking active route transitions so frame-budgeted mounts and
 * `ResizeObserver` notifications yield while a view change commits.
 */
export function createRouteTransitionStore(options: RouteTransitionStoreOptions = {}) {
  const requestFrame = options.requestFrame
    ?? ((cb: () => void) => (typeof requestAnimationFrame === 'function' ? requestAnimationFrame(() => cb()) : cb()));
  const pokeScheduler = options.pokeScheduler ?? (() => sharedFrameScheduler.poke());
  let activeCount = 0;
  const listeners = new Set<() => void>();

  const notify = () => {
    for (const listener of listeners) listener();
    pokeScheduler();
  };

  return {
    isPending: () => activeCount > 0,
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    markTransitionStart(): () => void {
      activeCount += 1;
      if (activeCount === 1) notify();
      let ended = false;
      const release = () => {
        if (ended) return;
        ended = true;
        clearTimeout(safetyTimer);
        requestFrame(() => {
          activeCount = Math.max(0, activeCount - 1);
          if (activeCount === 0) notify();
        });
      };
      // Safety ceiling guarantees an interrupted navigation never leaves background mounts frozen.
      const safetyTimer = setTimeout(release, 1200);
      return release;
    },
  };
}

export const routeTransitionStore = createRouteTransitionStore();

bindSchedulerTransitionReader(routeTransitionStore.isPending);
bindResizeHubTransitionSource(routeTransitionStore.isPending, routeTransitionStore.subscribe);

let activeRouteRegistry: RouteRegistry | undefined;

export function bindActiveRouteRegistry(registry: RouteRegistry | undefined): void {
  activeRouteRegistry = registry;
}

export function preloadRegisteredRoute(pathname: string): void {
  if (!activeRouteRegistry) return;
  void activeRouteRegistry.preloadChunk(pathname);
}

/**
 * Wraps `react-router`'s `navigate` in a concurrent React transition while publishing transition
 * activity to the shared frame scheduler and resize hub.
 */
export function useTransitionNavigate(
  navigate: (to: To, options?: NavigateOptions) => void | Promise<void>,
  registry: RouteRegistry | undefined = activeRouteRegistry,
) {
  const [isPending, startTransition] = React.useTransition();
  const pendingFinishRef = React.useRef<(() => void) | null>(null);

  // Runs after every committed render: when `startTransition` settles synchronously (because the
  // target route chunk was already prewarmed and `isPending` stayed `false`), the post-navigation
  // commit still releases `pendingFinishRef` immediately instead of stranding `routeTransitionStore`.
  React.useEffect(() => {
    if (!isPending && pendingFinishRef.current) {
      const finish = pendingFinishRef.current;
      pendingFinishRef.current = null;
      finish();
    }
  });

  React.useEffect(() => () => {
    if (pendingFinishRef.current) {
      const finish = pendingFinishRef.current;
      pendingFinishRef.current = null;
      finish();
    }
  }, []);

  const navigateTo = React.useCallback((to: To, options?: NavigateOptions) => {
    const targetPath = typeof to === 'string' ? to : to.pathname ?? '';
    const descriptor = targetPath && registry ? registry.resolve(targetPath) : undefined;
    if (targetPath && registry) {
      void registry.preloadChunk(targetPath);
    }
    if (descriptor?.transition === 'immediate') {
      void navigate(to, options);
      return;
    }
    pendingFinishRef.current?.();
    const finish = routeTransitionStore.markTransitionStart();
    pendingFinishRef.current = finish;
    startTransition(() => {
      const maybePromise = navigate(to, options);
      if (maybePromise && typeof (maybePromise as Promise<void>).finally === 'function') {
        void (maybePromise as Promise<void>).finally(() => {
          if (pendingFinishRef.current === finish) {
            pendingFinishRef.current = null;
            finish();
          }
        });
      }
    });
  }, [navigate, registry]);

  return { isPending, navigateTo };
}

/**
 * Secret-free console routes whose DOM and chart subtrees are preserved across intra-session
 * navigations inside bounded `content-visibility: hidden` route slots.
 *
 * Routes that host secret-bearing credential editors or passphrase/token forms (`/api-keys`,
 * `/api-connections`, `/config`, `/omc-settings`, `/plugins`, `/system`) are excluded so
 * sensitive drafts unmount immediately on departure. Retained workspaces with credential modals
 * (`/oauth-management`) explicitly close and unmount their overlays on route departure.
 */
export const HOT_ACTIVITY_ROUTES: ReadonlySet<string> = new Set([
  '/dashboard',
  '/usage/events',
  '/insights',
  '/trends',
  '/ranking',
  '/model-square',
  '/routing',
  '/oauth-management',
  '/logs',
  '/audit',
  '/pricing',
  '/playground',
  '/agent',
]);
export const PINNED_HOT_ROUTES: ReadonlySet<string> = new Set(['/dashboard']);

/**
 * Publishes whether the enclosing route slot is currently active on the committed React Router
 * tree (`true`) or hidden (`false`) synchronously on every route commit without waiting for the
 * post-paint deferred visibility pass.
 *
 * Reserve this context for security/overlay cleanup (such as immediately unmounting portalled
 * credential upload/import dialogs and clearing drafts on route departure) so ordinary cached
 * observability views still avoid re-renders on the navigation paint frame.
 */
export const RouteCommittedActiveContext = React.createContext<boolean>(true);

/**
 * Publishes whether the enclosing route container is currently visible (`true`) or cached
 * off-screen via `content-visibility: hidden` (`false`). Transitions post-paint on every route
 * switch without a debounce so rapid exit-and-return bounces still observe a clean activation
 * edge for stale-query revalidation.
 */
export const RouteActivityContext = React.createContext<boolean>(true);

/**
 * Publishes whether background polling/streams inside a cached route should remain active.
 * Debounces teardown briefly on route exit so rapid back-and-forth switches avoid tearing down
 * and re-establishing polling intervals and live streams.
 */
export const RoutePollingContext = React.createContext<boolean>(true);

export function useIsRouteCommittedActive(): boolean {
  return React.useContext(RouteCommittedActiveContext);
}

export function useIsRouteActive(): boolean {
  return React.useContext(RouteActivityContext);
}

export function useIsRoutePollingActive(): boolean {
  return React.useContext(RoutePollingContext);
}

export interface HotRouteSlotEntry<TOutlet = React.ReactNode, TLocationContext = unknown> {
  readonly key: string;
  readonly outlet: TOutlet;
  readonly locationContext: TLocationContext;
  readonly lastActiveStep: number;
}

export interface ReconcileHotRouteOptions {
  readonly maxSlots?: number;
  readonly pinnedKeys?: ReadonlySet<string>;
  /** When true and no hot route is active (`active === null`), drop all cached off-screen slots. */
  readonly dropWhenInactive?: boolean;
}

interface LocationFields {
  readonly pathname?: string;
  readonly search?: string;
  readonly hash?: string;
  readonly state?: unknown;
}

interface LocationEnvelopeLike {
  readonly location?: LocationFields;
  readonly locationContext?: {
    readonly location?: LocationFields;
  };
}

function extractLocationFields(value: unknown): LocationFields | undefined {
  if (!value || typeof value !== 'object') return undefined;
  const candidate = value as LocationEnvelopeLike;
  if (candidate.location && typeof candidate.location === 'object') return candidate.location;
  if (candidate.locationContext?.location && typeof candidate.locationContext.location === 'object') {
    return candidate.locationContext.location;
  }
  return undefined;
}

function isSameRouteLocation(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  const locA = extractLocationFields(a);
  const locB = extractLocationFields(b);
  if (!locA || !locB) return false;
  return (
    locA.pathname === locB.pathname &&
    locA.search === locB.search &&
    locA.hash === locB.hash &&
    Object.is(locA.state, locB.state)
  );
}

/**
 * Purely updates a bounded LRU pool of `<React.Activity>` / `content-visibility` route slots while
 * preserving array order and keeping the original `outlet` element reference (so React bails out of
 * reconciling thousands of unchanged fibers on warm route return unless URL search/state changed).
 */
export function reconcileHotRouteSlots<TOutlet, TLocationContext>(
  slots: readonly HotRouteSlotEntry<TOutlet, TLocationContext>[],
  active: { readonly key: string; readonly outlet: TOutlet; readonly locationContext: TLocationContext } | null,
  options: ReconcileHotRouteOptions = {},
): readonly HotRouteSlotEntry<TOutlet, TLocationContext>[] {
  if (!active) {
    if (options.dropWhenInactive) return slots.length === 0 ? slots : [];
    return slots;
  }
  const maxSlots = Math.max(1, options.maxSlots ?? 2);
  const pinnedKeys = options.pinnedKeys ?? PINNED_HOT_ROUTES;
  const nextStep = slots.reduce((max, item) => Math.max(max, item.lastActiveStep), 0) + 1;

  const existingIndex = slots.findIndex((item) => item.key === active.key);
  if (existingIndex >= 0) {
    const existing = slots[existingIndex]!;
    const isLatest = existing.lastActiveStep === nextStep - 1;
    const sameLocation = isSameRouteLocation(existing.locationContext, active.locationContext);
    if (sameLocation && isLatest && slots.length <= maxSlots) {
      return slots;
    }
    const nextEntry: HotRouteSlotEntry<TOutlet, TLocationContext> = {
      key: active.key,
      // Keep `existing.outlet` element identity so React skips top-down subtree reconciliation on warm return.
      outlet: existing.outlet,
      locationContext: sameLocation ? existing.locationContext : active.locationContext,
      lastActiveStep: isLatest ? existing.lastActiveStep : nextStep,
    };
    if (maxSlots === 1) {
      return [nextEntry];
    }
    const updated = [...slots];
    updated[existingIndex] = nextEntry;
    while (updated.length > maxSlots) {
      let evictIndex = -1;
      let oldestStep = Infinity;
      for (let i = 0; i < updated.length; i += 1) {
        const candidate = updated[i]!;
        if (candidate.key === active.key || pinnedKeys.has(candidate.key)) continue;
        if (candidate.lastActiveStep < oldestStep) {
          oldestStep = candidate.lastActiveStep;
          evictIndex = i;
        }
      }
      if (evictIndex < 0) {
        // Every remaining non-active candidate is pinned; evict the least recently used one.
        oldestStep = Infinity;
        for (let i = 0; i < updated.length; i += 1) {
          const candidate = updated[i]!;
          if (candidate.key === active.key) continue;
          if (candidate.lastActiveStep < oldestStep) {
            oldestStep = candidate.lastActiveStep;
            evictIndex = i;
          }
        }
      }
      if (evictIndex < 0) break;
      updated.splice(evictIndex, 1);
    }
    return updated;
  }

  const nextEntry: HotRouteSlotEntry<TOutlet, TLocationContext> = {
    key: active.key,
    outlet: active.outlet,
    locationContext: active.locationContext,
    lastActiveStep: nextStep,
  };

  if (maxSlots === 1) {
    return [nextEntry];
  }

  if (slots.length < maxSlots) {
    return [...slots, nextEntry];
  }

  const replaced = [...slots];
  while (replaced.length >= maxSlots) {
    let evictIndex = -1;
    let oldestStep = Infinity;
    for (let i = 0; i < replaced.length; i += 1) {
      const candidate = replaced[i]!;
      if (pinnedKeys.has(candidate.key)) continue;
      if (candidate.lastActiveStep < oldestStep) {
        oldestStep = candidate.lastActiveStep;
        evictIndex = i;
      }
    }
    if (evictIndex < 0) {
      // Every slot is pinned; replace the oldest slot only if maxSlots must be respected.
      evictIndex = 0;
      oldestStep = replaced[0]!.lastActiveStep;
      for (let i = 1; i < replaced.length; i += 1) {
        if (replaced[i]!.lastActiveStep < oldestStep) {
          oldestStep = replaced[i]!.lastActiveStep;
          evictIndex = i;
        }
      }
    }
    replaced.splice(evictIndex, 1);
  }
  replaced.push(nextEntry);
  return replaced;
}
