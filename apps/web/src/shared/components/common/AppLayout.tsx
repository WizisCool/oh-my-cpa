import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Sheet, SheetBody, SheetContent, SheetTitle } from '@/shared/components/ui/sheet';
import { Collapsible, CollapsiblePanel, CollapsibleTrigger } from '@/shared/components/ui/collapsible';
import { Button } from '@/shared/components/ui/button';
import {
  DownOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
} from '../icons';
import {
  UNSAFE_DataRouterStateContext,
  UNSAFE_LocationContext,
  UNSAFE_RouteContext,
  useLocation,
  useMatches,
  useNavigate,
  useOutlet,
} from 'react-router-dom';
import { HeaderNav } from './HeaderNav';
import { NARROW_VIEWPORT_QUERY } from '../../hooks/useIsNarrowViewport';
import { useDocumentTitle } from '../../hooks/useDocumentTitle';
import { DataProgress } from './DataProgress';
import { RouteSkeleton, SuspenseFallback, type RouteLoadingHandle } from './PageLoading';
import { CpaUpgradeRequired } from './CpaUpgradeRequired';
import { CpaManagementDisabled } from './CpaManagementDisabled';
import { QueryClientContext, useQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { createRouteScopedQueryClient } from '../../utils/progressSources';
import { api } from '../../api/client';
import { BrandArtwork } from './BrandArtwork';
import { AttentionDot, FlaggedMark } from './AttentionDot';
import { OverlayScrollArea } from './OverlayScrollArea';
import { useT } from '../../i18n';
import { useDirection } from '../ui/direction';
import { CommandLauncher } from '../../../features/command/CommandLauncher';
import { PricingEditorProvider } from '../../../features/pricing/components/PricingEditorContext';
import { useToast } from '../feedback';
import { consoleRouteRegistry, warmRouteIntent } from '../../../routePreload';
import {
  HOT_ACTIVITY_ROUTES,
  PINNED_HOT_ROUTES,
  RouteActivityContext,
  RouteCommittedActiveContext,
  RoutePollingContext,
  reconcileHotRouteSlots,
  useTransitionNavigate,
  type HotRouteSlotEntry,
} from '../../performance/routeContract';
import { useTimeZone } from '../../utils/TimeZoneProvider';
import { collectPluginPages, PLUGIN_PAGE_ROUTE_PREFIX } from '../../../features/plugins/components/pluginPages';
import { clearMirroredCPAMCCredential } from '../../../features/plugins/components/pluginHostCredential';
import { clearPersistedQueryCache } from '../../api/queryPersistence';
import { buildNavGroups } from './navigation';
import {
  DEFAULT_FOLDED_NAV,
  NAV_FOLDED_PREFERENCE,
  navEntryLabel,
  parseFoldedNavGroups,
  parseSiderWidth,
  setNavGroupFolded,
  SIDER_COLLAPSED_WIDTH,
  SIDER_WIDTH,
  SIDER_WIDTH_PREFERENCE,
  type NavEntry,
  type NavGroup,
} from '../../types/sidebarNav';
import { useLocalPreference } from '../../hooks/useLocalPreference';
import { useNavLayout } from '../../hooks/useNavLayout';
import { usePendingUpdates } from '../../hooks/useUpdateNotice';
import { Tooltip } from './Tooltip';
import { NavSelectionHighlight } from './NavSelectionHighlight';
import { CollapsedNavGroups } from './CollapsedNavGroups';
import { PanelResizeHandle } from './PanelResizeHandle';
import {
  clearReloadRecoveryState,
  consumeScrollSnapshot,
  saveScrollSnapshot,
  saveStandaloneRoute,
} from '../../utils/reloadRecovery';

/**
 * Routes that own their scroll columns rather than scrolling the content area.
 *
 * A conversation workspace pins its composer to the bottom of the viewport and scrolls the
 * transcript and the side panel independently, which only works when the route fills the
 * content area's height instead of growing it.
 */
const WORKSPACE_ROUTES = new Set(['/playground', '/agent']);
// Desktop preserves all secret-free console routes so every revisit is an instant DOM flip;
// mobile preserves Dashboard plus 4 recent workspaces within a bounded memory envelope.
const DESKTOP_MAX_HOT_SLOTS = HOT_ACTIVITY_ROUTES.size;
const MOBILE_MAX_HOT_SLOTS = 5;
const MOBILE_DRAWER_PRELOAD_ROUTES = ['/usage/events', '/oauth-management', '/insights', '/routing'] as const;
const NAV_HOVER_INTENT_MS = 100;

/** A plugin page is a frame that fills the content area and scrolls inside itself. */
function isWorkspaceRoute(pathname: string): boolean {
  return WORKSPACE_ROUTES.has(pathname) || pathname.startsWith(`${PLUGIN_PAGE_ROUTE_PREFIX}/`);
}

/**
 * The key a route's view is mounted under. Plugin management's tabs are addresses of one
 * page, so moving between them must not remount it: the store listing it has read and the
 * settings drawer it has open belong to the page, not to the tab.
 */
function routeViewKey(pathname: string): string {
  return pathname === '/plugins' || pathname.startsWith('/plugins/') ? '/plugins' : pathname;
}

/**
 * The entry's icon with the update dot on its corner.
 *
 * The dot rides the icon rather than the label because the icon is the one part of an entry
 * all three renderings keep: the expanded rail, the collapsed rail and the phone sheet. A folded
 * group has no rows to carry it, so its heading - or its mark on the collapsed rail - does.
 */
function flagIcon(icon: React.ReactNode): React.ReactNode {
  return <FlaggedMark testId="nav-update-dot">{icon}</FlaggedMark>;
}

/**
 * The frame a route declared for its module download: an explicit route `handle` wins if set,
 * otherwise `consoleRouteRegistry` (`ROUTE_DESCRIPTORS` in `routePreload.ts`) is the single
 * source of truth shared with `ShellLoading`.
 */
function RouteLoading() {
  const matches = useMatches();
  const location = useLocation();
  const explicit = (matches.at(-1)?.handle as RouteLoadingHandle | undefined)?.loading;
  const loading = explicit ?? consoleRouteRegistry.resolve(location.pathname)?.loadingBody ?? 'list';
  return (
    <SuspenseFallback>
      <RouteSkeleton body={loading} />
    </SuspenseFallback>
  );
}

function isNarrowViewport(): boolean {
  return typeof window !== 'undefined' && window.matchMedia(NARROW_VIEWPORT_QUERY).matches;
}

function parseSidebarCollapsed(raw: unknown): boolean | undefined {
  return typeof raw === 'boolean' ? raw : undefined;
}

const SUPPORTS_CONTENT_VISIBILITY_HIDDEN =
  typeof CSS !== 'undefined' && typeof CSS.supports === 'function' && CSS.supports('content-visibility', 'hidden');

type RouterLocationContextValue = React.ContextType<typeof UNSAFE_LocationContext>;
type RouterRouteContextValue = React.ContextType<typeof UNSAFE_RouteContext>;

interface HotRouteContextSnapshot {
  readonly locationContext: RouterLocationContextValue;
  readonly routeContext: RouterRouteContextValue;
}

interface HotRouteSlotProps {
  readonly routeKey: string;
  readonly isActive: boolean;
  readonly isWorkspace: boolean;
  readonly outlet: React.ReactElement;
  readonly routerSnapshot: HotRouteContextSnapshot;
}

interface HotRoutePollingBoundaryProps {
  readonly isActive: boolean;
  readonly outlet: React.ReactElement;
  readonly routerSnapshot: HotRouteContextSnapshot;
}

/**
 * Isolates post-paint `RouteActivityContext` updates inside a dedicated boundary whose `outlet`
 * element reference stays frozen, so React bails out of reconciling thousands of unchanged fibers
 * inside cached observability pages while still notifying `useIsRouteActive()` subscribers.
 *
 * Also freezes both `UNSAFE_LocationContext` and `UNSAFE_RouteContext` for the slot so hooks inside
 * cached pages (`useNavigate`, `useSearchParams`, `useLocation`) never re-run when another route
 * becomes active.
 */
const HotRoutePollingBoundary = React.memo<HotRoutePollingBoundaryProps>(function HotRoutePollingBoundary({
  isActive,
  outlet,
  routerSnapshot,
}) {
  const [isVisibleActive, setIsVisibleActive] = React.useState(isActive);
  const [isPollingActive, setIsPollingActive] = React.useState(isActive);
  // Freeze React Router's DataRouterStateContext for inactive slots so hooks like `useBlocker`
  // (RoutingPage, OAuthManagementPage) and `useMatches` never re-render hidden views on every navigation.
  const liveDataRouterState = React.useContext(UNSAFE_DataRouterStateContext);
  const frozenDataRouterStateRef = React.useRef(liveDataRouterState);
  if (isActive) {
    frozenDataRouterStateRef.current = liveDataRouterState;
  }
  const effectiveDataRouterState = isActive ? liveDataRouterState : frozenDataRouterStateRef.current;

  // Actual route visibility transitions right after the paint frame with zero debounce so leaving
  // and rapidly returning always produces a true `false -> true` edge for draft cleanup and
  // stale-query revalidation while keeping the navigation paint frame itself free of child renders.
  React.useEffect(() => {
    if (isVisibleActive === isActive) return undefined;
    let timerId: ReturnType<typeof setTimeout> | undefined;
    const frameId = typeof requestAnimationFrame === 'function'
      ? requestAnimationFrame(() => {
          timerId = setTimeout(() => {
            React.startTransition(() => setIsVisibleActive(isActive));
          }, 0);
        })
      : undefined;
    if (frameId === undefined) {
      timerId = setTimeout(() => {
        React.startTransition(() => setIsVisibleActive(isActive));
      }, 0);
    }
    return () => {
      if (frameId !== undefined && typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(frameId);
      }
      if (timerId !== undefined) clearTimeout(timerId);
    };
  }, [isActive, isVisibleActive]);

  // Polling teardown alone uses a brief settle delay so rapid back-and-forth switches skip
  // interval/stream teardown and re-setup.
  React.useEffect(() => {
    if (isPollingActive === isActive) return undefined;
    const settleDelayMs = isActive ? 0 : 180;
    let timerId: ReturnType<typeof setTimeout> | undefined;
    const frameId = typeof requestAnimationFrame === 'function'
      ? requestAnimationFrame(() => {
          timerId = setTimeout(() => {
            React.startTransition(() => setIsPollingActive(isActive));
          }, settleDelayMs);
        })
      : undefined;
    if (frameId === undefined) {
      timerId = setTimeout(() => {
        React.startTransition(() => setIsPollingActive(isActive));
      }, settleDelayMs);
    }
    return () => {
      if (frameId !== undefined && typeof cancelAnimationFrame === 'function') {
        cancelAnimationFrame(frameId);
      }
      if (timerId !== undefined) clearTimeout(timerId);
    };
  }, [isActive, isPollingActive]);

  const body = React.useMemo(
    () => (
      <UNSAFE_DataRouterStateContext.Provider value={effectiveDataRouterState}>
        <UNSAFE_RouteContext.Provider value={routerSnapshot.routeContext}>
          <UNSAFE_LocationContext.Provider value={routerSnapshot.locationContext}>
            <React.Suspense fallback={<RouteLoading />}>
              {outlet}
            </React.Suspense>
          </UNSAFE_LocationContext.Provider>
        </UNSAFE_RouteContext.Provider>
      </UNSAFE_DataRouterStateContext.Provider>
    ),
    [outlet, routerSnapshot, effectiveDataRouterState],
  );

  return (
    <RouteCommittedActiveContext.Provider value={isActive}>
      <RouteActivityContext.Provider value={isVisibleActive}>
        <RoutePollingContext.Provider value={isPollingActive}>
          {body}
        </RoutePollingContext.Provider>
      </RouteActivityContext.Provider>
    </RouteCommittedActiveContext.Provider>
  );
});

/**
 * Keeps a visited hot observability route's DOM, ComputedStyle, and LayoutObject cache intact via
 * `content-visibility: hidden` (`faster-spa-view-transitions`).
 *
 * Crucially:
 * 1. Where `content-visibility: hidden` is supported, skipped subtrees are already excluded from
 *    focus, tab order, hit-testing, and assistive trees by the browser without toggling `inert`
 *    (which in Blink invalidates inherited `ComputedStyle` across thousands of descendants).
 * 2. Background polling state (`RouteActivityContext`) transitions after the paint frame settles
 *    so the navigation frame itself performs zero child component re-renders.
 */
const HotRouteSlot = React.memo<HotRouteSlotProps>(function HotRouteSlot({
  routeKey,
  isActive,
  isWorkspace,
  outlet,
  routerSnapshot,
}) {
  const parentQueryClient = useQueryClient();
  // Scope every query observer mounted inside this cached slot to `routeKey` with zero child
  // re-renders so `DataProgress` immediately ignores parked off-screen routes on route switch.
  const routeQueryClient = React.useMemo(
    () => createRouteScopedQueryClient(parentQueryClient, routeKey),
    [parentQueryClient, routeKey],
  );
  return (
    <div
      data-hot-route={routeKey}
      aria-hidden={!isActive || undefined}
      inert={!SUPPORTS_CONTENT_VISIBILITY_HIDDEN && !isActive ? true : undefined}
      className={cn('route-transition', 'route-cached-view', isWorkspace && 'workspace-route', !isActive && 'is-inactive')}
    >
      <QueryClientContext.Provider value={routeQueryClient}>
        <HotRoutePollingBoundary
          isActive={isActive}
          outlet={outlet}
          routerSnapshot={routerSnapshot}
        />
      </QueryClientContext.Provider>
    </div>
  );
});

/**
 * One route's view, mounted under the route's key. It settles in on `route-enter` (`.route-transition`
 * in `index.css`), the entrance every page change shares with the cached `HotRouteSlot`.
 */
function RouteView({ isWorkspace, children }: { readonly isWorkspace: boolean; readonly children: React.ReactNode }) {
  return (
    <div className={cn('route-transition', isWorkspace && 'workspace-route')}>
      <React.Suspense fallback={<RouteLoading />}>{children}</React.Suspense>
    </div>
  );
}

export const AppLayout: React.FC = () => {
  const t = useT();
  const direction = useDirection();
  const toast = useToast();
  const rawNavigate = useNavigate();
  const { navigateTo, isPending: isNavigationPending } = useTransitionNavigate(rawNavigate, consoleRouteRegistry);
  const location = useLocation();
  const outlet = useOutlet();
  const locationContext = React.useContext(UNSAFE_LocationContext);
  const routeContext = React.useContext(UNSAFE_RouteContext);
  const queryClient = useQueryClient();
  const timeZone = useTimeZone();
  const sidebarPreference = useLocalPreference('omc_sidebar_collapsed', false, parseSidebarCollapsed);
  const isCollapsed = sidebarPreference.value;
  const setIsCollapsed = (next: boolean) => {
    if (sidebarPreference.loaded) void sidebarPreference.set(next);
  };
  const siderWidthPreference = useLocalPreference<number>(SIDER_WIDTH_PREFERENCE, SIDER_WIDTH.default, parseSiderWidth);
  const siderRef = React.useRef<HTMLElement>(null);
  const [searchSlot, setSearchSlot] = React.useState<HTMLElement | null>(null);
  const [searchResultsSlot, setSearchResultsSlot] = React.useState<HTMLElement | null>(null);
  const [isSidebarSearching, setIsSidebarSearching] = React.useState(false);
  const [isMobile, setIsMobile] = React.useState(isNarrowViewport);
  const [isMobileNavOpen, setIsMobileNavOpen] = React.useState(false);

  React.useEffect(() => {
    const onResize = () => {
      const narrow = isNarrowViewport();
      setIsMobile(narrow);
      if (!narrow) setIsMobileNavOpen(false);
    };
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, []);

  // The content column owns the scroll position, so reset it on navigation.
  // Without this a short page inherits the previous page's scroll offset and
  // appears blank below the fold. On initial boot after a mobile tab discard,
  // restore the saved scroll offset for the same route instead.
  const contentRef = React.useRef<HTMLElement | null>(null);
  const hasContentScroll = React.useRef(false);
  const pathnameRef = React.useRef(location.pathname);
  const scrollSaveTimerRef = React.useRef<number | null>(null);
  const isLoggingOutRef = React.useRef(false);
  const hasBootRestoredScrollRef = React.useRef(false);
  const pendingBootScrollRef = React.useRef<{ path: string; scrollTop: number } | null>(null);

  React.useLayoutEffect(() => {
    pathnameRef.current = location.pathname;
  }, [location.pathname]);

  React.useEffect(() => {
    const node = contentRef.current;
    if (scrollSaveTimerRef.current !== null) {
      window.clearTimeout(scrollSaveTimerRef.current);
      scrollSaveTimerRef.current = null;
    }
    saveStandaloneRoute(location.pathname);

    if (!hasBootRestoredScrollRef.current && pendingBootScrollRef.current === null) {
      // Wait for the index redirect (`ConsoleIndexRedirect`) to land on a real console route
      // before consuming the saved scroll offset so standalone PWA relaunches still restore it.
      if (location.pathname === '/' || location.pathname === '') {
        return undefined;
      }
      const savedScrollTop = consumeScrollSnapshot(location.pathname);
      if (savedScrollTop && savedScrollTop > 0) {
        pendingBootScrollRef.current = { path: location.pathname, scrollTop: savedScrollTop };
      } else {
        hasBootRestoredScrollRef.current = true;
      }
    }

    const pendingRestore = pendingBootScrollRef.current;
    if (pendingRestore) {
      if (pendingRestore.path !== location.pathname) {
        pendingBootScrollRef.current = null;
        hasBootRestoredScrollRef.current = true;
      } else {
        if (!node) return undefined;
        const targetScrollTop = pendingRestore.scrollTop;
        let isStopped = false;
        let frameId = 0;
        let settleDeadline: number | null = null;
        let maxWaitDeadline: number | null = null;
        let lastMaxScroll = -1;
        const observedNodes = new Set<Element>();
        const clearSettleDeadline = () => {
          if (settleDeadline !== null) {
            window.clearTimeout(settleDeadline);
            settleDeadline = null;
          }
        };
        const clearMaxWaitDeadline = () => {
          if (maxWaitDeadline !== null) {
            window.clearTimeout(maxWaitDeadline);
            maxWaitDeadline = null;
          }
        };
        const scheduleMaxWaitDeadline = () => {
          if (isStopped || document.visibilityState !== 'visible') return;
          if (maxWaitDeadline === null) {
            maxWaitDeadline = window.setTimeout(finish, 10_000);
          }
        };
        const onRestoreVisibilityChange = () => {
          if (isStopped) return;
          if (document.visibilityState === 'hidden') {
            clearSettleDeadline();
            clearMaxWaitDeadline();
          } else {
            scheduleMaxWaitDeadline();
            apply();
          }
        };
        const onKeyDown = (event: KeyboardEvent) => {
          if (event.metaKey || event.ctrlKey || event.altKey) return;
          const target = event.target as HTMLElement | null;
          if (target && (target.isContentEditable || target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.tagName === 'SELECT')) {
            return;
          }
          if (
            event.key === 'ArrowDown' ||
            event.key === 'ArrowUp' ||
            event.key === 'PageDown' ||
            event.key === 'PageUp' ||
            event.key === 'Home' ||
            event.key === 'End' ||
            event.key === ' '
          ) {
            finish();
          }
        };
        const detach = () => {
          if (isStopped) return;
          isStopped = true;
          if (frameId) cancelAnimationFrame(frameId);
          clearSettleDeadline();
          clearMaxWaitDeadline();
          resizeObserver?.disconnect();
          mutationObserver?.disconnect();
          observedNodes.clear();
          node.removeEventListener('wheel', finish);
          node.removeEventListener('touchstart', finish);
          node.removeEventListener('pointerdown', finish);
          window.removeEventListener('keydown', onKeyDown);
          document.removeEventListener('visibilitychange', onRestoreVisibilityChange);
        };
        const finish = () => {
          pendingBootScrollRef.current = null;
          hasBootRestoredScrollRef.current = true;
          detach();
        };
        const apply = () => {
          if (isStopped) return;
          if (document.visibilityState === 'hidden') {
            clearSettleDeadline();
            clearMaxWaitDeadline();
            return;
          }
          scheduleMaxWaitDeadline();
          const maxScroll = Math.max(0, node.scrollHeight - node.clientHeight);
          const didGrow = maxScroll > lastMaxScroll;
          lastMaxScroll = maxScroll;
          if (maxScroll > 0) {
            node.scrollTop = Math.min(targetScrollTop, maxScroll);
            hasContentScroll.current = node.scrollTop !== 0;
          }
          if (maxScroll >= targetScrollTop && node.scrollTop >= targetScrollTop - 2) {
            finish();
            return;
          }
          // Keep observers active until the 10s visible deadline, user input, navigation, or
          // reaching the target offset; if a cold route finishes loading data later inside that
          // window, ResizeObserver / MutationObserver still restores the saved position.
          if (didGrow && maxScroll >= targetScrollTop) {
            clearSettleDeadline();
            settleDeadline = window.setTimeout(finish, 1500);
          }
        };
        const resizeObserver = typeof ResizeObserver === 'function' ? new ResizeObserver(apply) : null;
        const observeChildren = () => {
          if (!resizeObserver) return;
          const currentChildren = new Set<Element>([node]);
          for (const child of Array.from(node.children)) {
            currentChildren.add(child);
          }
          for (const existing of observedNodes) {
            if (!currentChildren.has(existing)) {
              resizeObserver.unobserve(existing);
              observedNodes.delete(existing);
            }
          }
          for (const next of currentChildren) {
            if (!observedNodes.has(next)) {
              resizeObserver.observe(next);
              observedNodes.add(next);
            }
          }
        };
        observeChildren();
        const mutationObserver = typeof MutationObserver === 'function'
          ? new MutationObserver(() => {
              observeChildren();
              apply();
            })
          : null;
        mutationObserver?.observe(node, { childList: true, subtree: true });
        node.addEventListener('wheel', finish, { passive: true });
        node.addEventListener('touchstart', finish, { passive: true });
        node.addEventListener('pointerdown', finish, { passive: true });
        window.addEventListener('keydown', onKeyDown, { passive: true });
        document.addEventListener('visibilitychange', onRestoreVisibilityChange);
        scheduleMaxWaitDeadline();
        frameId = requestAnimationFrame(apply);
        // Cleanup detaches listeners/observers without marking restoration finished so
        // React StrictMode's extra setup-cleanup-setup cycle resumes with `pendingBootScrollRef`.
        return detach;
      }
    }

    // Even a no-op scrollTo flushes pending layout on navigation. Scroll events already
    // tell us whether a reset is needed, without measuring the newly mounted page.
    if (node && hasContentScroll.current) node.scrollTo({ top: 0, behavior: 'auto' });
    hasContentScroll.current = false;
    return undefined;
  }, [location.pathname]);

  React.useEffect(() => {
    const persistSnapshot = () => {
      if (isLoggingOutRef.current) return;
      const currentPath = pathnameRef.current;
      const pending = pendingBootScrollRef.current;
      const scrollTop = pending && pending.path === currentPath
        ? pending.scrollTop
        : (contentRef.current?.scrollTop ?? 0);
      saveScrollSnapshot(currentPath, scrollTop);
      saveStandaloneRoute(currentPath);
    };
    const onVisibility = () => {
      if (document.visibilityState === 'hidden') persistSnapshot();
    };
    window.addEventListener('pagehide', persistSnapshot);
    document.addEventListener('visibilitychange', onVisibility);
    return () => {
      window.removeEventListener('pagehide', persistSnapshot);
      document.removeEventListener('visibilitychange', onVisibility);
      if (scrollSaveTimerRef.current !== null) {
        window.clearTimeout(scrollSaveTimerRef.current);
        scrollSaveTimerRef.current = null;
      }
    };
  }, []);

  const { data: health } = useQuery({
    queryKey: ['health'],
    queryFn: api.getHealth,
    // Poll every 60s when the gateway is healthy and connected, tightening to 15s
    // automatically whenever CPA is degraded, offline, disabled, or unsupported.
    refetchInterval: (query) => {
      const data = query.state.data;
      if (data?.status === 'ok' && data.cpa_connected && data.cpa_management_api === 'v8') {
        return 60_000;
      }
      return 15_000;
    },
  });

  const logoutMutation = useMutation({
    mutationFn: api.logout,
    onSuccess: async () => {
      isLoggingOutRef.current = true;
      if (scrollSaveTimerRef.current !== null) {
        window.clearTimeout(scrollSaveTimerRef.current);
        scrollSaveTimerRef.current = null;
      }
      pendingBootScrollRef.current = null;
      clearMirroredCPAMCCredential();
      clearReloadRecoveryState();
      await clearPersistedQueryCache();
      window.location.reload();
    },
    onError: (err: Error) => toast.error(t('shell.logout_failed', { msg: err.message })),
  });

  // The title names only a page the path really is; the menu still highlights the dashboard
  // for a path no entry owns, but the tab then reads as the console rather than as a page.
  // The navigation needs the plugin list on every route, to offer the pages plugins
  // registered; it is read once the gateway is known to answer management requests.
  const isCpaManageable = health !== undefined && health.cpa_management_api !== 'unsupported' && health.cpa_management_api !== 'disabled';
  const { data: pluginList } = useQuery({
    queryKey: ['management-plugins'],
    queryFn: api.getPlugins,
    enabled: isCpaManageable,
    staleTime: 60_000,
    meta: { silent: true },
  });
  const navGroups = React.useMemo(() => buildNavGroups(collectPluginPages(pluginList?.plugins)), [pluginList]);
  const navEntries = React.useMemo(() => navGroups.flatMap((group) => group.items), [navGroups]);
  // The rail draws the entries the operator has not hidden, in the order they arranged them.
  // Everything else on this shell reads the full model, so a page reached by a URL - or by a link
  // into it - still names itself in the document title and the group it belongs to.
  const { visibleGroups: visibleNavGroups } = useNavLayout(navGroups);

  const currentEntry = navEntries
    .filter((entry) => location.pathname === entry.key || location.pathname.startsWith(`${entry.key}/`))
    .sort((a, b) => b.key.length - a.key.length)[0];
  const selectedKey = currentEntry?.key ?? '/dashboard';
  const currentLabel = currentEntry ? navEntryLabel(currentEntry, t) : t('common.management');
  useDocumentTitle(currentLabel);
  const { products: pendingProducts, hasPluginUpdate } = usePendingUpdates();
  const hasSystemUpdate = pendingProducts.length > 0;
  const isCollapsedRail = !isMobile && isCollapsed;
  // A page is named once: by its own heading, or by the top bar where it has none. Under 900px the
  // rail is away and a heading scrolls off, so there the bar always says where the reader is.
  const isNamedInTopBar = isMobile || consoleRouteRegistry.resolve(location.pathname)?.isTitledByShell === true;
  const pendingUpdateRoutes = React.useMemo(() => {
    const routes = new Set<string>();
    if (hasSystemUpdate) routes.add('/system');
    if (hasPluginUpdate) routes.add('/plugins');
    return routes;
  }, [hasSystemUpdate, hasPluginUpdate]);

  // A page change runs as a transition, so `location` - and the selection derived from it - waits
  // for the target page to load. The rail answers the click at once instead: it marks the entry the
  // hand chose until the transition settles, whether it committed or was overtaken.
  const [intendedKey, setIntendedKey] = React.useState<string | null>(null);
  const dataRouterState = React.useContext(UNSAFE_DataRouterStateContext);
  const hasBlockedNavigation = React.useMemo(() => {
    if (!dataRouterState?.blockers) return false;
    for (const blocker of dataRouterState.blockers.values()) {
      if (blocker.state === 'blocked' || blocker.state === 'proceeding') return true;
    }
    return false;
  }, [dataRouterState]);
  const pendingNavRef = React.useRef<{ raf: number | null; timer: number | null } | null>(null);
  const cancelPendingNav = React.useCallback(() => {
    const pending = pendingNavRef.current;
    if (!pending) return;
    if (pending.raf !== null) window.cancelAnimationFrame(pending.raf);
    if (pending.timer !== null) window.clearTimeout(pending.timer);
    pendingNavRef.current = null;
  }, []);
  React.useEffect(() => cancelPendingNav, [cancelPendingNav]);
  React.useEffect(() => {
    if (!isNavigationPending && !pendingNavRef.current && !hasBlockedNavigation) {
      setIntendedKey(null);
    }
  }, [intendedKey, isNavigationPending, hasBlockedNavigation, location.pathname, location.search]);
  const menuSelectedKey = intendedKey ?? selectedKey;

  const hotSlotKeysRef = React.useRef<ReadonlySet<string>>(new Set());

  const navigateToKey = (key: string) => {
    setIsMobileNavOpen(false);
    const currentAddress = `${location.pathname}${location.search}`;
    if (key !== currentAddress || intendedKey !== null) {
      cancelPendingNav();
      const targetPath = key.split('?')[0] || key;
      const targetViewKey = routeViewKey(targetPath);
      // A link to one record of a page marks that page's entry, which has no such address of its own.
      const railKey = navEntries.some((entry) => entry.key === key) ? key : targetPath;
      const isHotMounted = hotSlotKeysRef.current.has(targetViewKey);
      const isChunkReady = isHotMounted || consoleRouteRegistry.isChunkLoaded(targetPath);
      if (key === currentAddress) {
        setIntendedKey(null);
        return;
      }
      if (isHotMounted) {
        // Already mounted in a cached HotRouteSlot: skip chunk/data prewarming and
        // commit through `navigateTo` so `isNavigationPending` holds `intendedKey`
        // until React Router commits either the destination or a departure blocker.
        setIntendedKey(railKey);
        navigateTo(key);
        return;
      }
      warmRouteIntent(targetPath, { queryClient, pathname: targetPath, timeZone });
      if (isChunkReady) {
        // Preloaded route chunk commits immediately with zero artificial frame delay.
        setIntendedKey(railKey);
        navigateTo(key);
        return;
      }
      setIntendedKey(railKey);
      // Let the rail's urgent click frame paint and hand `.app-menu-highlight`'s transform/opacity
      // transition to the GPU compositor before React starts downloading a cold destination chunk.
      const pending: { raf: number | null; timer: number | null } = { raf: null, timer: null };
      pendingNavRef.current = pending;
      pending.raf = window.requestAnimationFrame(() => {
        pending.raf = null;
        pending.timer = window.setTimeout(() => {
          if (pendingNavRef.current === pending) {
            pendingNavRef.current = null;
            navigateTo(key);
          }
        }, 0);
      });
    }
  };

  const goToDashboard = () => navigateToKey('/dashboard');

  // The palette's commands are rebuilt only when what they lead to changes, not on every render.
  const latestActions = React.useRef({ navigateToKey, setIsCollapsed, isCollapsed });
  latestActions.current = { navigateToKey, setIsCollapsed, isCollapsed };
  const runNavigate = React.useCallback((path: string) => latestActions.current.navigateToKey(path), []);
  const runToggleSidebar = React.useCallback(() => latestActions.current.setIsCollapsed(!latestActions.current.isCollapsed), []);
  const refreshAll = React.useCallback(() => {
    void queryClient.invalidateQueries();
    toast.success(t('common.refresh'));
  }, [queryClient, t, toast]);

  // Which groups are folded is the operator's, per account. Arriving on a page in a folded group -
  // by a link, the address bar or the collapsed rail's flyout - opens that group once so the rail
  // shows where they are; folding it again afterwards holds until they go somewhere else.
  const foldPreference = useLocalPreference<readonly string[]>(NAV_FOLDED_PREFERENCE, DEFAULT_FOLDED_NAV, parseFoldedNavGroups);
  const foldedGroups = foldPreference.value;
  const setFoldedGroups = foldPreference.set;
  const foldedSet = React.useMemo(() => new Set(foldedGroups), [foldedGroups]);
  const setGroupFolded = (groupKey: string, isFolded: boolean) => {
    if (!foldPreference.loaded || foldedSet.has(groupKey) === isFolded) return;
    void setFoldedGroups(setNavGroupFolded(foldedGroups, groupKey, isFolded));
  };
  const unfoldedForKeyRef = React.useRef<string | null>(null);
  React.useEffect(() => {
    if (!foldPreference.loaded || unfoldedForKeyRef.current === selectedKey) return;
    unfoldedForKeyRef.current = selectedKey;
    const group = visibleNavGroups.find((candidate) => candidate.items.some((entry) => entry.key === selectedKey));
    if (group && foldedGroups.includes(group.key)) void setFoldedGroups(setNavGroupFolded(foldedGroups, group.key, false));
  }, [foldPreference.loaded, selectedKey, visibleNavGroups, foldedGroups, setFoldedGroups]);

  React.useEffect(() => {
    consoleRouteRegistry.markChunkLoaded(location.pathname);
  }, [location.pathname]);

  React.useEffect(() => {
    if (isMobile) return undefined;
    return consoleRouteRegistry.scheduleIdlePrewarm(location.pathname, { queryClient, timeZone });
  }, [isMobile, location.pathname, queryClient, timeZone]);

  // On mobile, opening the navigation sheet signals imminent route choice; warm top route chunks
  // opportunistically unless the user is on Save-Data or 2G.
  React.useEffect(() => {
    if (!isMobile || !isMobileNavOpen) return;
    const nav = typeof navigator !== 'undefined'
      ? (navigator as Navigator & { connection?: { saveData?: boolean; effectiveType?: string } })
      : undefined;
    if (nav?.connection?.saveData) return;
    if (nav?.connection?.effectiveType === '2g' || nav?.connection?.effectiveType === 'slow-2g') return;
    for (const route of MOBILE_DRAWER_PRELOAD_ROUTES) {
      if (route !== location.pathname) void consoleRouteRegistry.preloadChunk(route);
    }
  }, [isMobile, isMobileNavOpen, location.pathname]);

  const hoverPreloadTimerRef = React.useRef<number | null>(null);
  const hoverPreloadPathRef = React.useRef<string | null>(null);
  const cancelHoverPreload = React.useCallback(() => {
    if (hoverPreloadTimerRef.current !== null) {
      window.clearTimeout(hoverPreloadTimerRef.current);
      hoverPreloadTimerRef.current = null;
    }
    hoverPreloadPathRef.current = null;
  }, []);
  React.useEffect(() => cancelHoverPreload, [cancelHoverPreload]);

  const warmMenuPath = React.useCallback((path: string) => {
    if (path === location.pathname) return;
    warmRouteIntent(path, { queryClient, pathname: path, timeZone, isSpeculative: true });
  }, [location.pathname, queryClient, timeZone]);

  const preloadMenuTargetImmediate = (event: React.SyntheticEvent) => {
    cancelHoverPreload();
    const target = event.target;
    const path = target instanceof Element ? target.closest('[data-route-path]')?.getAttribute('data-route-path') : null;
    if (path) warmMenuPath(path);
  };

  const preloadMenuTargetOnHover = (event: React.MouseEvent) => {
    const target = event.target;
    const path = target instanceof Element ? target.closest('[data-route-path]')?.getAttribute('data-route-path') : null;
    if (!path || path === location.pathname) {
      cancelHoverPreload();
      return;
    }
    if (hoverPreloadPathRef.current === path && hoverPreloadTimerRef.current !== null) return;
    cancelHoverPreload();
    hoverPreloadPathRef.current = path;
    hoverPreloadTimerRef.current = window.setTimeout(() => {
      hoverPreloadTimerRef.current = null;
      const targetPath = hoverPreloadPathRef.current;
      hoverPreloadPathRef.current = null;
      if (targetPath) warmMenuPath(targetPath);
    }, NAV_HOVER_INTENT_MS);
  };

  const selectedGroupKey = visibleNavGroups.find((group) => group.items.some((entry) => entry.key === menuSelectedKey))?.key ?? null;
  const flaggedGroups = React.useMemo(
    () => new Set(visibleNavGroups.filter((group) => group.items.some((entry) => pendingUpdateRoutes.has(entry.key))).map((group) => group.key)),
    [visibleNavGroups, pendingUpdateRoutes],
  );
  // A page in a folded group has no row: the collapsed rail marks the group's own mark instead, and
  // the open rail marks nothing, its heading saying the page is inside.
  const isSelectedFolded = selectedGroupKey !== null && foldedSet.has(selectedGroupKey);
  const highlightKey = isSidebarSearching ? '' : !isSelectedFolded ? menuSelectedKey : isCollapsedRail ? `group:${selectedGroupKey}` : '';
  const navLayoutKey = [
    isCollapsedRail ? 'collapsed' : 'expanded',
    ...visibleNavGroups.map((group) => `${group.key}:${foldedSet.has(group.key) ? '' : group.items.map((entry) => entry.key).join(',')}`),
  ].join('|');

  const renderNavItem = (entry: NavEntry) => {
    const isSelected = entry.key === menuSelectedKey;
    const isFlagged = pendingUpdateRoutes.has(entry.key);
    const label = navEntryLabel(entry, t);
    const accessibleLabel = isFlagged ? `${label} (${t('nav.update_available')})` : label;
    const button = (
      <button
        key={entry.key}
        type="button"
        data-route-path={entry.key}
        data-selected={isSelected ? '' : undefined}
        aria-current={isSelected ? 'page' : undefined}
        aria-label={isCollapsedRail ? accessibleLabel : undefined}
        className={cn('app-menu-item', isSelected && 'app-menu-item-selected')}
        onClick={() => navigateToKey(entry.key)}
      >
        <span className="app-menu-item-icon" aria-hidden="true">
          {isFlagged ? flagIcon(entry.icon) : entry.icon}
        </span>
        {!isCollapsedRail && (
          <span className="app-menu-item-label glyph-label is-clipped">
            {label}
            {isFlagged && <span className="sr-only"> ({t('nav.update_available')})</span>}
          </span>
        )}
      </button>
    );
    if (!isCollapsedRail) return button;
    return (
      <Tooltip key={entry.key} placement={direction === 'rtl' ? 'left' : 'right'} title={accessibleLabel}>
        {button}
      </Tooltip>
    );
  };

  // The collapsed rail's flyout lists a folded group's pages with their names, whatever the rail's state.
  const renderFlyoutEntries = (entries: readonly NavEntry[]) => entries.map((entry) => {
    const isSelected = entry.key === menuSelectedKey;
    const isFlagged = pendingUpdateRoutes.has(entry.key);
    const label = navEntryLabel(entry, t);
    return (
      <button
        key={entry.key}
        type="button"
        data-route-path={entry.key}
        aria-current={isSelected ? 'page' : undefined}
        className={cn('app-menu-item', isSelected && 'app-menu-item-selected')}
        onClick={() => navigateToKey(entry.key)}
      >
        <span className="app-menu-item-icon" aria-hidden="true">{isFlagged ? flagIcon(entry.icon) : entry.icon}</span>
        <span className="app-menu-item-label glyph-label is-clipped">
          {label}
          {isFlagged && <span className="sr-only"> ({t('nav.update_available')})</span>}
        </span>
      </button>
    );
  });

  const renderGroup = (group: NavGroup) => {
    const isFolded = foldedSet.has(group.key);
    const isFlagged = isFolded && flaggedGroups.has(group.key);
    return (
      <Collapsible
        key={group.key}
        className="app-menu-group"
        open={!isFolded}
        onOpenChange={(open) => setGroupFolded(group.key, !open)}
      >
        <CollapsibleTrigger
          className="app-menu-group-title"
          data-nav-group={group.key}
          data-has-current={group.key === selectedGroupKey ? '' : undefined}
        >
          <span id={`nav-group-${group.key}`} className="app-menu-group-name glyph-label is-clipped">{t(group.labelKey)}</span>
          <DownOutlined className="app-menu-group-chevron" aria-hidden="true" />
          {isFlagged && (
            <span className="app-menu-group-dot" data-testid="nav-update-dot">
              <AttentionDot />
              <span className="sr-only"> ({t('nav.update_available')})</span>
            </span>
          )}
        </CollapsibleTrigger>
        <CollapsiblePanel className="app-menu-group-list" role="group" aria-labelledby={`nav-group-${group.key}`}>
          {group.items.map(renderNavItem)}
        </CollapsiblePanel>
      </Collapsible>
    );
  };

  const navTargets = {
    onMouseOver: preloadMenuTargetOnHover,
    onMouseLeave: cancelHoverPreload,
    onPointerDown: preloadMenuTargetImmediate,
    onFocus: preloadMenuTargetImmediate,
    onTouchStart: preloadMenuTargetImmediate,
  };

  const renderMenu = (withRailResults: boolean) => (
    <nav aria-label={t('header.nav_sheet')} className="app-menu-nav" {...navTargets}>
      <OverlayScrollArea className="app-sider-scroll" viewportClassName="app-sider-viewport">
        {withRailResults && <div ref={setSearchResultsSlot} hidden={!isSidebarSearching} />}
        <NavSelectionHighlight selectedKey={highlightKey} layoutKey={navLayoutKey} hidden={withRailResults && isSidebarSearching}>
          <div className="app-menu">
            {isCollapsedRail ? (
              <CollapsedNavGroups
                groups={visibleNavGroups}
                folded={foldedSet}
                currentGroupKey={selectedGroupKey}
                flaggedGroups={flaggedGroups}
                renderIcon={renderNavItem}
                renderEntries={renderFlyoutEntries}
              />
            ) : visibleNavGroups.map(renderGroup)}
          </div>
        </NavSelectionHighlight>
      </OverlayScrollArea>
    </nav>
  );

  const brand = (
    <button
      type="button"
      className="app-brand"
      onClick={goToDashboard}
      aria-label="Dashboard"
    >
      {/* The wordmark spells the product name, so the text that used to sit beside the
          mark is gone: it would say the same thing twice. 20px keeps its cap height in
          step with the navigation text rather than dominating it. */}
      <BrandArtwork shape="wordmark" height={20} className="app-brand-logo" />
    </button>
  );

  const siderWidth = isMobile ? 0 : isCollapsed ? SIDER_COLLAPSED_WIDTH : siderWidthPreference.value;
  const latestSiderWidth = React.useRef(siderWidthPreference);
  latestSiderWidth.current = siderWidthPreference;
  const siderBounds = React.useCallback(() => ({ min: SIDER_WIDTH.min, max: SIDER_WIDTH.max }), []);
  const siderDefaultWidth = React.useCallback(() => SIDER_WIDTH.default, []);
  const commitSiderWidth = React.useCallback((width: number) => { void latestSiderWidth.current.set(width); }, []);
  const resetSiderWidth = React.useCallback(() => { void latestSiderWidth.current.set(SIDER_WIDTH.default); }, []);
  const describeSiderWidth = React.useCallback((px: number) => t('common.drawer_width', { px }), [t]);

  React.useLayoutEffect(() => {
    document.documentElement.style.setProperty('--app-sider-width', `${siderWidth}px`);
  }, [siderWidth]);

  const isCpaUnsupported = health?.cpa_management_api === 'unsupported';
  const isCpaManagementDisabled = health?.cpa_management_api === 'disabled';
  const isGatewayBlocked = isCpaUnsupported || isCpaManagementDisabled;
  const activeRouteKey = routeViewKey(location.pathname);
  const isWorkspaceView = isWorkspaceRoute(location.pathname);
  const isActiveHotRoute = !isGatewayBlocked && outlet !== null && HOT_ACTIVITY_ROUTES.has(activeRouteKey);

  const [hotSlots, setHotSlots] = React.useState<readonly HotRouteSlotEntry<React.ReactElement, HotRouteContextSnapshot>[]>([]);
  const effectiveHotSlots = isGatewayBlocked
    ? []
    : reconcileHotRouteSlots(
        hotSlots,
        isActiveHotRoute
          ? { key: activeRouteKey, outlet, locationContext: { locationContext, routeContext } }
          : null,
        // Desktop preserves all visited secret-free routes in a bounded LRU pool with
        // Dashboard pinned; mobile preserves 5 slots so Dashboard and frequent tabs switch
        // instantaneously without inflating WebContent memory.
        isMobile
          ? { maxSlots: MOBILE_MAX_HOT_SLOTS, pinnedKeys: PINNED_HOT_ROUTES, dropWhenInactive: false }
          : { maxSlots: DESKTOP_MAX_HOT_SLOTS, pinnedKeys: PINNED_HOT_ROUTES },
      );

  React.useEffect(() => {
    hotSlotKeysRef.current = new Set(effectiveHotSlots.map((slot) => slot.key));
    if (effectiveHotSlots !== hotSlots) {
      if (effectiveHotSlots.length === 0 && hotSlots.length === 0) return;
      setHotSlots(effectiveHotSlots);
    }
  }, [effectiveHotSlots, hotSlots]);

  return (
    <div
      className="app-shell"
      style={{ '--sider-width': `${siderWidth}px` } as React.CSSProperties}
    >
      {/* App-wide in-flight indicator along the shell's top edge, so no page needs its own spinner swap. */}
      <DataProgress activeRouteKey={activeRouteKey} />
      {!isMobile && (
        <aside ref={siderRef} className={cn('app-sider', isCollapsed && 'app-sider-collapsed')}>
          {isCollapsed ? (
            <button
              type="button"
              className="app-brand app-brand-collapsed"
              onClick={() => setIsCollapsed(false)}
              aria-label="Expand Sider"
            >
              {/* 58px cannot hold the wordmark at a legible size, so the collapsed rail
                  shows the square mark. */}
              <BrandArtwork shape="mark" height={20} />
            </button>
          ) : brand}
          <div ref={setSearchSlot} className="app-sider-search" />
          {renderMenu(true)}
        </aside>
      )}
      {/* The handle sits beside the rail rather than in it: the rail clips its contents, and the
          grip straddles the seam with the page. The live width goes on the shell, which the rail
          and the handle both read. */}
      {!isMobile && !isCollapsed && siderWidthPreference.loaded && (
        <PanelResizeHandle
          edge="end"
          liveProperty="--sider-live"
          panel={() => siderRef.current}
          label={t('header.resize_sidebar')}
          describe={describeSiderWidth}
          bounds={siderBounds}
          defaultWidth={siderDefaultWidth}
          onCommit={commitSiderWidth}
          onReset={resetSiderWidth}
        />
      )}
      <div className="app-body">
        <header className="app-header">
          <div className="app-header-frame">
            <div className="app-header-left">
              {isMobile ? (
                <Button variant="ghost" icon={<MenuUnfoldOutlined className="rtl-mirror" />} onClick={() => setIsMobileNavOpen(true)} aria-label={t('header.open_nav')} />
              ) : (
                <Tooltip title={isCollapsed ? t('header.expand_sidebar') : t('header.collapse_sidebar')}>
                  <Button variant="ghost" icon={isCollapsed ? <MenuUnfoldOutlined className="rtl-mirror" /> : <MenuFoldOutlined className="rtl-mirror" />} onClick={() => setIsCollapsed(!isCollapsed)} disabled={!sidebarPreference.loaded} aria-label={t(isCollapsed ? 'header.expand_sidebar' : 'header.collapse_sidebar')} />
                </Tooltip>
              )}
              {isNamedInTopBar && (
                <span className="app-header-title glyph-label is-clipped" data-tip={currentLabel} data-tip-overflow="">{currentLabel}</span>
              )}
            </div>
            <HeaderNav
              launcher={(
                // Keyed, as the phone's row puts it in another place among its neighbours.
                <CommandLauncher
                  key="launcher"
                  navGroups={navGroups}
                  isGatewayReady={isCpaManageable}
                  railSlot={searchSlot}
                  railResultsSlot={searchResultsSlot}
                  isRailCollapsed={isCollapsedRail}
                  onSidebarSearchActiveChange={setIsSidebarSearching}
                  onNavigate={runNavigate}
                  onRefresh={refreshAll}
                  onToggleSidebar={isMobile ? undefined : runToggleSidebar}
                />
              )}
              isDiscovering={false}
              onDiscover={refreshAll}
              onLogout={() => logoutMutation.mutate()}
              isLoggingOut={logoutMutation.isPending}
            />
          </div>
        </header>
        <main
          className={cn('app-content', isWorkspaceView && 'is-workspace')}
          ref={contentRef}
          data-scroll-root
          onScroll={(event) => {
            if (event.target === event.currentTarget) {
              const scrollTop = event.currentTarget.scrollTop;
              const pathAtScroll = location.pathname;
              hasContentScroll.current = scrollTop !== 0;
              if (isLoggingOutRef.current) return;
              const pending = pendingBootScrollRef.current;
              if (pending && pending.path === pathAtScroll) return;
              if (scrollSaveTimerRef.current !== null) window.clearTimeout(scrollSaveTimerRef.current);
              scrollSaveTimerRef.current = window.setTimeout(() => {
                scrollSaveTimerRef.current = null;
                if (isLoggingOutRef.current) return;
                const activePending = pendingBootScrollRef.current;
                if (activePending && activePending.path === pathAtScroll) return;
                saveScrollSnapshot(pathAtScroll, scrollTop);
              }, 250);
            }
          }}
        >
          {isCpaUnsupported ? (
            <RouteView key={activeRouteKey} isWorkspace={isWorkspaceView}>
              <CpaUpgradeRequired />
            </RouteView>
          ) : isCpaManagementDisabled ? (
            <RouteView key={activeRouteKey} isWorkspace={isWorkspaceView}>
              <CpaManagementDisabled />
            </RouteView>
          ) : (
            <PricingEditorProvider routeKey={activeRouteKey}>
              {effectiveHotSlots.map((slot) => (
                <HotRouteSlot
                  key={slot.key}
                  routeKey={slot.key}
                  isActive={isActiveHotRoute && slot.key === activeRouteKey}
                  isWorkspace={isWorkspaceRoute(slot.key)}
                  outlet={slot.outlet}
                  routerSnapshot={slot.locationContext}
                />
              ))}
              {/* Non-cached routes keep keyed mount/unmount semantics so secret-bearing views
                  and draft forms tear down immediately on navigation. */}
              {!isActiveHotRoute && (
                <RouteView key={activeRouteKey} isWorkspace={isWorkspaceView}>
                  {outlet}
                </RouteView>
              )}
            </PricingEditorProvider>
          )}
        </main>
      </div>
      {isMobile && (
        /* The sheet carries the same parts as the rail - brand and nav - because it is the
           rail at a phone width, not a menu of links. The width is bounded in both `px` and
           `vw`: at a 320px viewport a fixed 320px sheet leaves no page visible behind the mask,
           and the reader loses the sense that this is a layer over where they were. The
           safe-area inset keeps the rail's labels clear of a landscape notch. */
        <Sheet
          open={isMobileNavOpen}
          onOpenChange={(next) => {
            if (!next) setIsMobileNavOpen(false);
          }}
        >
          <SheetContent
            side="start"
            surface="ground"
            style={{ width: 'min(320px, 86vw)' }}
            className="mobile-nav-drawer"
          >
            <SheetTitle className="sr-only">{t('header.nav_sheet')}</SheetTitle>
            <SheetBody className="flex flex-col p-0">
              {brand}
              {renderMenu(false)}
            </SheetBody>
          </SheetContent>
        </Sheet>
      )}
    </div>
  );
};
