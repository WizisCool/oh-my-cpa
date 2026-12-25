import type { MessageKey } from '../../../shared/i18n/catalog';
import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import React from 'react';
import { Segmented } from '@/shared/components/ui/segmented';
import { TooltipContent, TooltipReadout, TooltipRoot } from '@/shared/components/ui/tooltip';
import { RightOutlined } from '../../../shared/components/icons';
import { ApiError } from '../../../shared/api/client';
import { useLocalPreference } from '../../../shared/hooks/useLocalPreference';
import { useIsRouteActive } from '../../../shared/performance/routeContract';
import { sharedResizeObserverHub } from '../../../shared/performance/resizeObserverHub';
import { useSwrQuery } from '../../../shared/performance/swrContract';
import { createOptionalChunkLoader } from '../../../shared/utils/chunkRecovery';
import { createNamedLoader, lazyRoute } from '../../../shared/utils/routeLoader';
import {
  dashboardHeatmapSwr,
  TOKEN_HEATMAP_QUERY_KEY,
} from './dashboardQueries';
import { Link } from 'react-router-dom';
import { heatmapRampMax, heatmapRampPosition } from '../../../shared/theme/heatmapRamp';
import { languageLocale, useT, useI18n, type Lang } from '../../../shared/i18n';
import { formatTokens, formatTokensFull } from '../../../shared/types/tokenDisplay';
import { useTokenDisplayStyle } from '../../../shared/types/tokenDisplayContext';
import {
  buildHeatmapGrid,
  createHeatmapCellClassifier,
  DEFAULT_HEATMAP_VIEW,
  fitHeatmapField,
  HEATMAP_VIEW_PREFERENCE,
  heatmapColumnCount,
  heatmapDrillDown,
  heatmapFocusDay,
  heatmapMonthLabels,
  heatmapMoveFocus,
  parseHeatmapView,
  type DashboardTokenHeatmap,
  type DashboardTokenHeatmapDay,
  type HeatmapCell,
  type HeatmapFlatGeometry,
  type HeatmapView,
  type HeatmapViewportHint,
} from '../../../shared/types/tokenHeatmap';
import type { Heatmap3DActiveAnchor, Heatmap3DTransitionMode, TokenHeatmap3DProps } from './TokenHeatmap3D';
import { isMotionReduced } from '../../../shared/utils/motionPreference';
import { LoadFailure } from '../../../shared/components/feedback';
import { formatCalendarDay } from '../../../shared/utils/dateTimeFormat';
import { OptionalSurfaceBoundary } from '../../../shared/components/common/DeferredMount';
import { Panel } from '../../../shared/components/common/Panel';
import { LoadingRegion } from '../../../shared/components/common/Placeholder';
import { HeatmapPlaceholder } from './DashboardSkeleton';
import './dashboard.css';

const importTokenHeatmap3D = createOptionalChunkLoader(
  () => import('./TokenHeatmap3D'),
  /\/assets\/TokenHeatmap3D-[^/]+\.js$/,
);
const loadTokenHeatmap3D = createNamedLoader(importTokenHeatmap3D, 'TokenHeatmap3D');
const LazyTokenHeatmap3D = lazyRoute<TokenHeatmap3DProps>(loadTokenHeatmap3D);

const FULL_NUMBER_FORMAT = new Intl.NumberFormat('en');
const TOOLTIP_DAY_OPTIONS: Intl.DateTimeFormatOptions = Object.freeze({ year: 'numeric', month: 'long', day: 'numeric' });
const MONTH_LABEL_OPTIONS: Intl.DateTimeFormatOptions = Object.freeze({ month: 'short' });
const CELL_DAY_OPTIONS: Intl.DateTimeFormatOptions = Object.freeze({ year: 'numeric', month: 'short', day: 'numeric' });

/**
 * The weekday labels, Monday first, matching the grid's rows.
 *
 * GitHub omits alternating labels to save width. They are all printed here because a full
 * week of labels is what makes the rows readable without counting them - which is the whole
 * reason the grid has rows.
 */
const WEEKDAY_KEYS: readonly MessageKey[] = [
  'dash.heatmap.dow.mon',
  'dash.heatmap.dow.tue',
  'dash.heatmap.dow.wed',
  'dash.heatmap.dow.thu',
  'dash.heatmap.dow.fri',
  'dash.heatmap.dow.sat',
  'dash.heatmap.dow.sun',
];

/**
 * A scroll offset past any width the field can have, which the browser clamps to the newest
 * column.
 *
 * It has to fit a signed 32-bit integer. WebKit converts an assigned `scrollLeft` to one, so
 * `Number.MAX_SAFE_INTEGER` wraps to -1 there and clamps to the *oldest* column: every iOS
 * browser opened the field a year in the past while Chromium opened it on today.
 */
const HEATMAP_SCROLL_END = 1_000_000;

/** Quiet-stop weights of the legend's swatches, from an empty day to the window's busiest. */
/** Steps of the measured ramp; `dashboard.css` carries one `.is-q*` rule per step. */
const HEATMAP_RAMP_STEPS = 20;
const HEATMAP_LEGEND_STEPS = [20, 15, 10, 5, 0];

/**
 * The panel's own refresh cadence.
 *
 * Today's total keeps growing as the day is used, so the strip is not static between
 * visits the way a per-day figure would be. Five minutes is chosen against the cost
 * of the read - a bounded scan over the retention window - rather than against the
 * dashboard's poll cadence, which is for a windowed aggregate that changes every few
 * seconds.
 */
const TOKEN_HEATMAP_REFRESH_MS = 5 * 60_000;

/**
 * Grouped digits, deliberately outside the console's token unit style.
 *
 * Two readouts still need this. A request count is not a token volume, so the token unit
 * style has nothing to say about it; and an accessible name always carries the exact count,
 * because a screen reader given "100K" hears a rounded claim with no way to ask for the
 * number it rounded. Every token volume that is *read* goes through the shared display layer
 * instead - see the tooltip below.
 */
function full(value: number): string {
  return FULL_NUMBER_FORMAT.format(value);
}

/**
 * formatDay renders a `YYYY-MM-DD` key as a localized date.
 *
 * The key is a calendar position, not a browser-local instant. An explicit UTC
 * carrier keeps labels unchanged even where a local midnight or whole day was skipped.
 */
function formatDay(day: string, lang: Lang, options: Intl.DateTimeFormatOptions): string {
  return formatCalendarDay(day, languageLocale(lang), options);
}

/**
 * The heatmap tooltip's content: the date, the two quantities, and the link that opens the day.
 *
 * A component rather than a string because the rows are a two-column list with the values
 * right-aligned - "Requests 6" and "Tokens 6,000" only mean something read against each other.
 * The structure is semantic (`dl`/`dt`/`dd`) so the pairing survives being read aloud, which a
 * pair of styled `div`s would not.
 *
 * The drill-down is React Router's `Link`, which renders a real `<a href>`: the day's request list
 * is a place, so it has to be openable in a new tab, copyable and announced as a link. It is a
 * `Link` rather than a bare anchor because the app can be served under a configured basename: an
 * anchor whose `href` is the router-internal path skips that basename and lands outside the app.
 * A `Link` resolves through the router, so the rendered `href` carries the prefix.
 *
 * The cell itself never navigates - see the cell's own comment for why.
 *
 * The token volume prints in the console's unit style, like every other token readout on the page.
 * The panel used to print its own exact form here, which made this one number ignore `omc_token_style`
 * while the KPI tiles directly above it obeyed it. The exact count is not lost: it is the value's own
 * `title`, the same arrangement the model panels' tooltips use, because an abbreviation is only safe
 * to print while the number it rounded stays reachable.
 */
export const HeatmapTooltipContent: React.FC<{
  day: DashboardTokenHeatmapDay;
  lang: Lang;
  href: string;
  /** False for non-blocking 3D hover previews so moving upward to back cylinders is unobstructed. */
  showLink?: boolean;
}> = ({ day, lang, href, showLink = true }) => {
  const t = useT();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const date = formatDay(day.day, lang, TOOLTIP_DAY_OPTIONS);
  const isRecorded = day.requests > 0 || day.tokens > 0;
  const compactTokens = formatTokens(day.tokens, tokenStyle);
  const exactTokens = formatTokensFull(day.tokens);
  return (
    <TooltipReadout
      heading={date}
      rows={
        isRecorded
          ? [
              { name: t('dash.heatmap.tip_requests'), value: full(day.requests) },
              {
                name: t('dash.heatmap.tip_tokens'),
                value: (
                  <span data-tip={exactTokens !== compactTokens ? exactTokens : undefined}>
                    {compactTokens}
                  </span>
                ),
              },
            ]
          : [{ value: t('dash.heatmap.tip_no_requests') }]
      }
      footer={
        isRecorded && showLink ? (
          <Link className="heatmap-tip-link inline-flex items-center gap-1" to={href}>
            {t('dash.heatmap.open_requests')}
            <RightOutlined className="rtl-mirror heatmap-tip-link-icon" />
          </Link>
        ) : undefined
      }
    />
  );
};

interface HeatmapPopupTarget {
  day: string;
  element: HTMLElement;
  timezone: string;
  isOpen: boolean;
}

/**
 * Only the selected cell needs popup machinery. A portal keeps the grid's DOM and focus
 * stable while giving the floating tooltip a real, stationary anchor for placement and scroll
 * tracking.
 */
const ActiveHeatmapTooltip: React.FC<{
  target: HeatmapPopupTarget;
  entry: DashboardTokenHeatmapDay;
  lang: Lang;
  onClose: () => void;
}> = ({ target, entry, lang, onClose }) => {
  const popupRef = React.useRef<HTMLDivElement | null>(null);
  const popupId = React.useId();
  const { element, isOpen } = target;

  React.useLayoutEffect(() => {
    if (!isOpen) return;
    element.setAttribute('aria-describedby', popupId);
    element.classList.add('omc-tooltip-open');
    return () => {
      element.removeAttribute('aria-describedby');
      element.classList.remove('omc-tooltip-open');
    };
  }, [element, isOpen, popupId, entry]);

  React.useEffect(() => {
    if (!isOpen) return;
    const dismissOutside = (event: PointerEvent) => {
      const node = event.target;
      if (!(node instanceof Node) || element.contains(node) || popupRef.current?.contains(node)) return;
      onClose();
    };
    const dismissEscape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      if (popupRef.current?.contains(document.activeElement)) element.focus({ preventScroll: true });
      onClose();
    };
    document.addEventListener('pointerdown', dismissOutside, true);
    document.addEventListener('keydown', dismissEscape);
    return () => {
      document.removeEventListener('pointerdown', dismissOutside, true);
      document.removeEventListener('keydown', dismissEscape);
    };
  }, [element, isOpen, onClose]);

  if (!isOpen) return null;

  return (
    <TooltipRoot open>
      <TooltipContent
        ref={popupRef}
        id={popupId}
        anchor={element}
        side="top"
        sideOffset={6}
        interactive
        className="min-w-[180px] max-w-none rounded-lg px-3 py-2"
      >
        <HeatmapTooltipContent day={entry} lang={lang} href={heatmapDrillDown(entry)} />
      </TooltipContent>
    </TooltipRoot>
  );
};

/**
 * Anchors the shared OMC `TooltipReadout` above the active 3D cylinder using a virtual point
 * anchor so 60fps canvas motion never mounts per-bar DOM nodes or triggers React frame updates.
 */
const ActiveHeatmap3DTooltip: React.FC<{
  anchorState: Heatmap3DActiveAnchor;
  entry: DashboardTokenHeatmapDay;
  lang: Lang;
  onClose: () => void;
}> = ({ anchorState, entry, lang, onClose }) => {
  const popupRef = React.useRef<HTMLDivElement | null>(null);
  const popupId = React.useId();
  const { canvas, x, y, pinned } = anchorState;

  const virtualAnchor = React.useMemo(() => ({
    contextElement: canvas,
    getBoundingClientRect: () => {
      const rect = canvas.getBoundingClientRect();
      const left = rect.left + x;
      const top = rect.top + y;
      return {
        x: left,
        y: top,
        left,
        top,
        right: left,
        bottom: top,
        width: 0,
        height: 0,
        toJSON: () => ({ x: left, y: top, left, top, right: left, bottom: top, width: 0, height: 0 }),
      } as DOMRect;
    },
  }), [canvas, x, y]);

  React.useEffect(() => {
    if (!pinned) return undefined;
    const dismissOutside = (event: PointerEvent) => {
      const node = event.target;
      if (!(node instanceof Node) || canvas.contains(node) || popupRef.current?.contains(node)) return;
      onClose();
    };
    const dismissEscape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      if (popupRef.current?.contains(document.activeElement)) canvas.focus({ preventScroll: true });
      onClose();
    };
    document.addEventListener('pointerdown', dismissOutside, true);
    document.addEventListener('keydown', dismissEscape);
    return () => {
      document.removeEventListener('pointerdown', dismissOutside, true);
      document.removeEventListener('keydown', dismissEscape);
    };
  }, [canvas, onClose, pinned]);

  return (
    <TooltipRoot open>
      <TooltipContent
        ref={popupRef}
        id={popupId}
        anchor={virtualAnchor}
        side="top"
        sideOffset={6}
        interactive={pinned}
        className="min-w-[180px] max-w-none rounded-lg px-3 py-2"
      >
        <HeatmapTooltipContent
          day={entry}
          lang={lang}
          href={heatmapDrillDown(entry)}
          showLink={pinned}
        />
      </TooltipContent>
    </TooltipRoot>
  );
};

/**
 * The prefix every grid query shares, so the page's refresh button can invalidate it.
 *
 * A revision in the query key would be a *new* cache entry, and a refresh that failed would
 * then have no previous data to keep - it would paint the first-load error over a grid that was
 * on screen a moment ago. Invalidation re-runs the existing entry instead, so the grid stays and
 * the warning is additive. A prefix is enough because the full key also carries the viewer's
 * zone, which the page has no reason to know.
 */
export { TOKEN_HEATMAP_QUERY_KEY };

const GRID_EXIT_TRANSITION_MS = 140;
/**
 * Backstop for a 3D exit whose frames stopped (route parked, tab hidden). The canvas reports its
 * own end; its choreography (`ISO_EXIT_MS` in the lazy 3D module, 440ms) finishes well inside this.
 */
const ISO_EXIT_FALLBACK_MS = 900;
/** How long the footer hint stays lit after a plain wheel over the 3D canvas scrolled the page. */
const HINT_CUE_MS = 1400;

/** The modifier a wheel needs to zoom, named the way the platform's keyboard prints it. */
const ZOOM_MODIFIER_KEY = typeof navigator !== 'undefined'
  && /Mac|iPhone|iPad|iPod/.test(
    (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData?.platform || navigator.platform || '',
  )
  ? '⌘'
  : 'Ctrl';

function pixels(value: string): number {
  const parsed = Number.parseFloat(value);
  return Number.isFinite(parsed) ? parsed : 0;
}

/**
 * Measures where the grid's squares sit inside the stage, for the 3D tip-over to start or land on.
 *
 * Read from the laid-out DOM rather than re-derived from tokens: the fractional tracks, a stretched
 * week gap and the current scroll offset are all already resolved there. Called only at a view
 * switch, so the one layout read it may force is never on a hot path.
 */
function measureFlatGeometry(
  stage: HTMLElement | null,
  scroller: HTMLElement | null,
  grid: HTMLElement | null,
  columns: number,
): HeatmapFlatGeometry | null {
  if (!stage || !scroller || !grid || columns <= 0) return null;
  const stageRect = stage.getBoundingClientRect();
  const gridRect = grid.getBoundingClientRect();
  if (!(gridRect.width > 0) || !(gridRect.height > 0)) return null;
  const gridStyle = getComputedStyle(grid);
  const columnGap = pixels(gridStyle.columnGap);
  const rowGap = pixels(gridStyle.rowGap);
  const colPitch = (gridRect.width + columnGap) / columns;
  const rowPitch = (gridRect.height + rowGap) / 7;
  const cell = rowPitch - rowGap;
  const firstCell = grid.querySelector<HTMLElement>('.heatmap-cell');
  const radius = firstCell ? pixels(getComputedStyle(firstCell).borderTopLeftRadius) : 0;
  const gutter = scroller.querySelector<HTMLElement>('.heatmap-weekdays');
  const clipLeft = gutter ? gutter.getBoundingClientRect().right - stageRect.left : 0;
  const month = scroller.querySelector<HTMLElement>('.heatmap-month');
  if (!(cell > 0) || !(colPitch > 0)) return null;
  return {
    originX: gridRect.left - stageRect.left,
    originY: gridRect.top - stageRect.top,
    colPitch,
    rowPitch,
    cell,
    radius,
    clipLeft,
    monthTop: month ? month.getBoundingClientRect().top - stageRect.top : null,
  };
}

type HeatmapViewPhase = 'idle-grid' | 'to-3d' | 'idle-3d' | 'to-grid';

export const TokenHeatmap: React.FC = React.memo(function TokenHeatmap() {
  const t = useT();
  const { lang } = useI18n();

  const timezone = useTimeZone();
  const isRouteActive = useIsRouteActive();
  const parseView = React.useRef(parseHeatmapView).current;
  const viewPref = useLocalPreference<HeatmapView>(HEATMAP_VIEW_PREFERENCE, DEFAULT_HEATMAP_VIEW, parseView);
  const view = viewPref.value;
  // Never mount the lazy 3D surface until its chunk has resolved so a failed import keeps Grid live.
  const [viewPhase, setViewPhase] = React.useState<HeatmapViewPhase>(
    () => (view === '3d' && loadTokenHeatmap3D.loaded() ? 'idle-3d' : 'idle-grid'),
  );
  const viewPhaseRef = React.useRef<HeatmapViewPhase>(viewPhase);
  viewPhaseRef.current = viewPhase;
  const [threeDFailure, setThreeDFailure] = React.useState<'load' | 'context' | null>(null);
  const [threeDRetrySeq, setThreeDRetrySeq] = React.useState(0);
  const [focusDay, setFocusDay] = React.useState<string | null>(null);
  const [popupTarget, setPopupTarget] = React.useState<HeatmapPopupTarget | null>(null);
  const [active3d, setActive3d] = React.useState<Heatmap3DActiveAnchor | null>(null);
  React.useEffect(() => {
    if (!isRouteActive) {
      setPopupTarget((current) => (current?.isOpen ? { ...current, isOpen: false } : current));
      setActive3d(null);
    }
  }, [isRouteActive]);
  const stageRef = React.useRef<HTMLDivElement | null>(null);
  const gridRef = React.useRef<HTMLDivElement | null>(null);
  const scrollRef = React.useRef<HTMLDivElement | null>(null);
  const isPinnedToNewest = React.useRef(true);
  const gridMetricsRef = React.useRef({
    isScrollable: false,
    fieldWidth: 0,
    cell: 0,
    columnGap: 0,
    scrollLeft: 0,
    newestOffset: 0,
  });
  /** Single source of truth for the visible week range shared across 2D grid and 3D canvas. */
  const sharedViewportRef = React.useRef<HeatmapViewportHint | null>(null);
  /** Queued viewport handed synchronously to the 2D scroll container when returning from 3D. */
  const pendingGridViewportRef = React.useRef<HeatmapViewportHint | null>(null);
  /** The grid's squares as last measured for a tip-over; the 3D view reads it on every motion frame. */
  const flatGeometryRef = React.useRef<HeatmapFlatGeometry | null>(null);
  /** Set when a grid mounting under a 3D exit has to be measured once it has scrolled into place. */
  const isFlatMeasurePendingRef = React.useRef(false);
  const hintRef = React.useRef<HTMLSpanElement | null>(null);
  /** The legend's swatch row, which the 3D view overlays with its stepped columns. */
  const [legendHost, setLegendHost] = React.useState<HTMLSpanElement | null>(null);
  const hintCueTimerRef = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const interactiveSwitchRef = React.useRef(false);
  const transitionTimerRef = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const switchSeqRef = React.useRef(0);
  const { data, isError, error, isFetching, refetch } = useSwrQuery(dashboardHeatmapSwr, timezone, {
    refetchInterval: TOKEN_HEATMAP_REFRESH_MS,
    refetchOnWindowFocus: true,
  });

  const cells = React.useMemo(() => (data ? buildHeatmapGrid(data.days) : []), [data]);
  const columns = React.useMemo(() => heatmapColumnCount(cells), [cells]);

  const clearTransitionTimer = React.useCallback(() => {
    if (transitionTimerRef.current !== undefined) {
      clearTimeout(transitionTimerRef.current);
      transitionTimerRef.current = undefined;
    }
  }, []);

  React.useEffect(() => () => {
    clearTransitionTimer();
    if (hintCueTimerRef.current !== undefined) clearTimeout(hintCueTimerRef.current);
  }, [clearTransitionTimer]);

  const getFlatGeometry = React.useCallback(() => flatGeometryRef.current, []);

  const measureGridGeometry = React.useCallback(() => {
    flatGeometryRef.current = measureFlatGeometry(stageRef.current, scrollRef.current, gridRef.current, columns);
  }, [columns]);

  /** A plain wheel over the canvas scrolled the page: light the hint that names the zoom modifier. */
  const cueZoomHint = React.useCallback(() => {
    const hint = hintRef.current;
    if (!hint) return;
    hint.setAttribute('data-cued', '');
    if (hintCueTimerRef.current !== undefined) clearTimeout(hintCueTimerRef.current);
    hintCueTimerRef.current = setTimeout(() => {
      hintCueTimerRef.current = undefined;
      hint.removeAttribute('data-cued');
    }, HINT_CUE_MS);
  }, []);

  const captureGridViewportHint = React.useCallback((): HeatmapViewportHint => {
    const metrics = gridMetricsRef.current;
    const total = Math.max(columns, 1);
    if (!metrics.isScrollable || !(metrics.cell > 0)) {
      return { startColumn: 0, endColumn: total - 1, totalColumns: total, isPinnedToNewest: true };
    }
    const pitch = metrics.cell + metrics.columnGap;
    const visibleColumns = Math.max(1, Math.min(total, (metrics.fieldWidth + metrics.columnGap) / pitch));
    const maxStart = Math.max(0, total - visibleColumns);
    const scrollLeft = scrollRef.current ? scrollRef.current.scrollLeft : metrics.scrollLeft;
    const pinned = isPinnedToNewest.current || scrollLeft >= metrics.newestOffset - 2;
    const startColumn = pinned ? maxStart : Math.min(Math.max(0, scrollLeft / pitch), maxStart);
    const endColumn = Math.min(total - 1, startColumn + visibleColumns - 1);
    return {
      startColumn,
      endColumn,
      totalColumns: total,
      isPinnedToNewest: pinned,
    };
  }, [columns]);

  // Read through a ref so a new week count never re-runs a switch that is already under way.
  const switchHelpersRef = React.useRef({ captureGridViewportHint, measureGridGeometry });
  switchHelpersRef.current = { captureGridViewportHint, measureGridGeometry };

  // Synchronise `viewPhase` with `view` (both interactive switches and stored preference hydration).
  React.useEffect(() => {
    clearTransitionTimer();
    const seq = ++switchSeqRef.current;
    const isInteractive = interactiveSwitchRef.current;
    interactiveSwitchRef.current = false;

    if (view === '3d') {
      setThreeDFailure(null);
      if (viewPhaseRef.current === 'idle-3d') return;
      const reduced = isMotionReduced();
      void loadTokenHeatmap3D().then(
        () => {
          if (switchSeqRef.current !== seq) return;
          if (!isInteractive || reduced) {
            setViewPhase('idle-3d');
            return;
          }
          // Measured at the last moment the grid is still the view, so the canvas's first frame is
          // the squares on screen now (a reader may have scrolled while the module loaded).
          if (viewPhaseRef.current === 'idle-grid') {
            sharedViewportRef.current = switchHelpersRef.current.captureGridViewportHint();
            switchHelpersRef.current.measureGridGeometry();
          }
          setViewPhase('to-3d');
          transitionTimerRef.current = setTimeout(() => {
            transitionTimerRef.current = undefined;
            if (switchSeqRef.current === seq) setViewPhase('idle-3d');
          }, GRID_EXIT_TRANSITION_MS);
        },
        () => {
          if (switchSeqRef.current !== seq) return;
          clearTransitionTimer();
          setThreeDFailure('load');
          setViewPhase('idle-grid');
        },
      );
      return;
    }

    // Target view is 'grid'.
    setThreeDFailure(null);
    if (viewPhaseRef.current === 'idle-grid') return;
    if (!isInteractive || isMotionReduced()) {
      setViewPhase('idle-grid');
      return;
    }
    setViewPhase('to-grid');
    transitionTimerRef.current = setTimeout(() => {
      transitionTimerRef.current = undefined;
      if (switchSeqRef.current === seq) setViewPhase('idle-grid');
    }, ISO_EXIT_FALLBACK_MS);
  }, [clearTransitionTimer, threeDRetrySeq, view]);

  const handle3dExitComplete = React.useCallback(() => {
    clearTransitionTimer();
    setViewPhase((current) => (current === 'to-grid' ? 'idle-grid' : current));
  }, [clearTransitionTimer]);

  const handle3dUnavailable = React.useCallback(() => {
    clearTransitionTimer();
    setActive3d(null);
    setThreeDFailure('context');
    setViewPhase('idle-grid');
  }, [clearTransitionTimer]);

  const handleRetry3d = React.useCallback(() => {
    interactiveSwitchRef.current = true;
    setThreeDFailure(null);
    setThreeDRetrySeq((count) => count + 1);
  }, []);

  const handle3dViewportSync = React.useCallback((viewport: HeatmapViewportHint) => {
    sharedViewportRef.current = viewport;
    if (pendingGridViewportRef.current) pendingGridViewportRef.current = viewport;
  }, []);

  const showGrid = viewPhase === 'idle-grid' || viewPhase === 'to-3d' || viewPhase === 'to-grid';
  const show3d = viewPhase === 'idle-3d' || viewPhase === 'to-3d' || viewPhase === 'to-grid';
  const transitionMode3d: Heatmap3DTransitionMode =
    viewPhase === 'to-3d' ? 'entering' : viewPhase === 'to-grid' ? 'exiting' : 'idle';

  const entries = React.useMemo(() => {
    const map = new Map<string, DashboardTokenHeatmapDay>();
    for (const entry of data?.days ?? []) map.set(entry.day, entry);
    return map;
  }, [data]);
  React.useEffect(() => {
    if (popupTarget && (popupTarget.timezone !== timezone || !entries.has(popupTarget.day) || !popupTarget.element.isConnected)) {
      setPopupTarget(null);
    }
  }, [entries, popupTarget, timezone]);
  React.useEffect(() => {
    setActive3d(null);
  }, [timezone]);
  // The ramp is scaled to the window's own busiest day, so the shade is relative to what this
  // deployment actually does rather than to a fixed token count. Zero means nothing in the window
  // carried traffic, which is the case the component skips the ramp for entirely.
  const rampMax = React.useMemo(
    () => heatmapRampMax((data?.days ?? []).map((entry) => entry.tokens)),
    [data],
  );
  const monthLabels = React.useMemo(
    () => heatmapMonthLabels(cells, columns, (day) => formatDay(day, lang, MONTH_LABEL_OPTIONS)),
    [cells, columns, lang],
  );
  const resolvedFocus = heatmapFocusDay(cells, focusDay);
  // The tab stop and the open tooltip are separate facts: the keyboard can walk the field without
  // opening anything, and a click opens the cell it hit whatever the tab stop was.

  // The tab stop holds real DOM focus, not just state: a roving tabindex that only moves
  // a class leaves the operator tabbing into a panel whose focus ring is painted somewhere
  // else. The effect runs after the grid has re-rendered with the new day, and only when
  // focus is already inside it, so it never steals focus from the page.
  React.useEffect(() => {
    if (focusDay === null) return;
    const host = gridRef.current;
    if (!host || !host.contains(document.activeElement)) return;
    const cell = host.querySelector<HTMLElement>(`[data-day="${focusDay}"]`);
    if (cell && document.activeElement !== cell) {
      cell.focus();
      // The panel sits below the fold on a short window, so the focused cell is brought into
      // view or an arrow key would walk the focus off the visible area with nothing to show.
      cell.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }
  }, [focusDay]);

  /**
   * Sizes the cells to the panel and keeps today in view.
   *
   * The DOM order stays oldest-to-newest - it is what the arrow keys, the month axis and a screen
   * reader describe - so the newest column is scrolled to instead.
   *
   * The field stays pinned to that edge until the reader scrolls away from it: a phone rotated
   * after load, or a panel that only gets its final width a frame later, would otherwise leave
   * the newest weeks off screen again. Once the reader has chosen an older week, neither a
   * resize nor a background re-read moves the field.
   */
  React.useEffect(() => {
    if (!showGrid || cells.length === 0) return undefined;
    const container = scrollRef.current;
    if (!container) return undefined;
    const stage = stageRef.current;
    let fittedWidth = -1;
    let fittedHeight = -1;
    let isScrollable = false;
    let newestOffset = 0;
    let pinFrame: number | undefined;
    let measureFrame: number | undefined;
    const appliedVars = { fieldMin: '', cell: '', columnGap: '' };

    // A grid mounting under a 3D exit is measured once, after its scroll offset has landed, so the
    // plane stands up onto exactly the squares the grid will show.
    const measureForExit = () => {
      if (!isFlatMeasurePendingRef.current) return;
      if (measureFrame !== undefined) cancelAnimationFrame(measureFrame);
      measureFrame = requestAnimationFrame(() => {
        measureFrame = undefined;
        if (!isFlatMeasurePendingRef.current || !container.isConnected) return;
        isFlatMeasurePendingRef.current = false;
        measureGridGeometry();
      });
    };

    const setVar = (key: keyof typeof appliedVars, name: string, nextValue: string) => {
      if (appliedVars[key] === nextValue) return;
      appliedVars[key] = nextValue;
      const target = key === 'fieldMin' && stage ? stage : container;
      if (nextValue === '') target.style.removeProperty(name);
      else target.style.setProperty(name, nextValue);
    };

    const markOlderWeeks = (hasOlderWeeks: boolean) => {
      if (container.hasAttribute('data-has-older') !== hasOlderWeeks) {
        container.toggleAttribute('data-has-older', hasOlderWeeks);
      }
    };

    let cachedStyleBand: 'narrow' | 'wide' | null = null;
    let cachedTokens = { gutter: 0, gap: 0, axis: 0, target: 0, max: 0 };

    const readLayoutTokens = () => {
      const band: 'narrow' | 'wide' = typeof window !== 'undefined' && window.innerWidth <= 900 ? 'narrow' : 'wide';
      if (cachedStyleBand === band) return cachedTokens;
      const tokens = getComputedStyle(container);
      const readToken = (name: string) => Number.parseFloat(tokens.getPropertyValue(name)) || 0;
      cachedStyleBand = band;
      cachedTokens = {
        gutter: readToken('--heatmap-label') + readToken('--heatmap-label-gap'),
        gap: readToken('--heatmap-gap'),
        axis: readToken('--heatmap-axis'),
        target: readToken('--heatmap-cell-target'),
        max: readToken('--heatmap-cell-max'),
      };
      return cachedTokens;
    };

    const fitCells = (width: number, height: number): boolean => {
      const { gutter, gap, axis, target, max } = readLayoutTokens();
      const fieldWidth = width - gutter;
      const fit = fitHeatmapField(fieldWidth, height - axis, columns, target, gap, max);
      const cell = fit?.cell ?? (fieldWidth - (columns - 1) * gap) / columns;
      setVar('fieldMin', '--heatmap-field-min', `${axis + 7 * cell + 6 * gap}px`);
      if (fit === null) {
        setVar('cell', '--heatmap-cell', '');
        setVar('columnGap', '--heatmap-column-gap', '');
        newestOffset = 0;
        gridMetricsRef.current = {
          isScrollable: false,
          fieldWidth,
          cell,
          columnGap: gap,
          scrollLeft: 0,
          newestOffset: 0,
        };
      } else {
        setVar('cell', '--heatmap-cell', `${fit.cell}px`);
        setVar('columnGap', '--heatmap-column-gap', `${fit.columnGap}px`);
        newestOffset = Math.max(0, gutter + columns * fit.cell + (columns - 1) * fit.columnGap - width);
        gridMetricsRef.current = {
          isScrollable: true,
          fieldWidth,
          cell: fit.cell,
          columnGap: fit.columnGap,
          scrollLeft: gridMetricsRef.current.scrollLeft,
          newestOffset,
        };
      }
      return fit !== null;
    };

    const recordReaderPosition = () => {
      // Ignore synthetic scroll-0 resets while the grid is transitioning in/out beneath the 3D layer,
      // or pre-layout scroll events fired before a queued programmatic pin finishes.
      if (viewPhaseRef.current !== 'idle-grid' || pinFrame !== undefined) return;
      const offset = container.scrollLeft;
      gridMetricsRef.current.scrollLeft = offset;
      isPinnedToNewest.current = offset >= newestOffset - 2;
      markOlderWeeks(offset > 1);
      sharedViewportRef.current = captureGridViewportHint();
    };

    // Use the shared ResizeObserver hub and schedule scrollLeft pinning after browser layout rather
    // than reading/writing scrollLeft synchronously after mutating inherited CSS custom properties,
    // which previously forced 200ms+ full-document UpdateLayoutTree passes across all 371 cells.
    const unsubscribe = sharedResizeObserverHub.observe(
      container,
      ({ width, height }) => {
        const w = Math.round(width);
        const h = Math.round(height);
        if (w <= 0) return;
        if (w !== fittedWidth || Math.abs(h - fittedHeight) > 1) {
          fittedWidth = w;
          fittedHeight = h;
          isScrollable = fitCells(width, height);
        }
        if (container.hasAttribute('data-scrollable') !== isScrollable) {
          container.toggleAttribute('data-scrollable', isScrollable);
        }
        if (!isScrollable) {
          pendingGridViewportRef.current = null;
          markOlderWeeks(false);
          measureForExit();
          return;
        }
        const pendingViewport = pendingGridViewportRef.current;
        if (pendingViewport) {
          pendingGridViewportRef.current = null;
          const metrics = gridMetricsRef.current;
          const pitch = metrics.cell + metrics.columnGap;
          const visibleCols = pitch > 0 ? (metrics.fieldWidth + metrics.columnGap) / pitch : columns;
          const focusCenter = (pendingViewport.startColumn + pendingViewport.endColumn) / 2;
          const targetOffset = pendingViewport.isPinnedToNewest
            ? HEATMAP_SCROLL_END
            : pendingViewport.startColumn <= 0.5
              ? 0
              : Math.min(newestOffset, Math.max(0, (focusCenter - visibleCols / 2 + 0.5) * pitch));
          isPinnedToNewest.current = pendingViewport.isPinnedToNewest || targetOffset >= newestOffset - 2;
          gridMetricsRef.current.scrollLeft = Math.min(targetOffset, newestOffset);
          markOlderWeeks(targetOffset > 1);
          if (pinFrame !== undefined) cancelAnimationFrame(pinFrame);
          pinFrame = requestAnimationFrame(() => {
            pinFrame = undefined;
            if (!container.isConnected) return;
            container.scrollLeft = targetOffset;
          });
          measureForExit();
          return;
        }
        if (isPinnedToNewest.current) {
          markOlderWeeks(newestOffset > 1);
          if (pinFrame !== undefined) cancelAnimationFrame(pinFrame);
          pinFrame = requestAnimationFrame(() => {
            pinFrame = undefined;
            if (!container.isConnected || !isPinnedToNewest.current) return;
            // Write `scrollLeft` without immediately reading `container.scrollLeft` back: reading
            // after mutating DOM/styles forced a synchronous ~150ms full-document layout pass, while
            // `newestOffset > 1` already predicts older-week overflow and the passive `'scroll'`
            // listener reconciles any manual scroll offset after layout.
            container.scrollLeft = HEATMAP_SCROLL_END;
          });
        }
        measureForExit();
      },
      { freezeOnTransition: true, epsilonPx: 1 },
    );

    container.addEventListener('scroll', recordReaderPosition, { passive: true });
    return () => {
      unsubscribe();
      if (pinFrame !== undefined) cancelAnimationFrame(pinFrame);
      if (measureFrame !== undefined) cancelAnimationFrame(measureFrame);
      container.removeEventListener('scroll', recordReaderPosition);
    };
  }, [captureGridViewportHint, cells.length, columns, measureGridGeometry, showGrid]);

  // Stable across renders that do not move the tab stop, which is what lets the grid's elements be
  // reused: an inline arrow here would be a new identity every render and would invalidate the
  // `cellRows` memo below on every one of them.
  const handleCellFocus = React.useCallback((day: string) => {
    setFocusDay((current) => (heatmapFocusDay(cells, current) === day ? current : day));
  }, [cells]);
  const handleGridFocus = React.useCallback((event: React.FocusEvent<HTMLDivElement>) => {
    if (!(event.target instanceof HTMLElement)) return;
    const day = event.target.dataset.day;
    if (day) handleCellFocus(day);
  }, [handleCellFocus]);

  const closePopup = React.useCallback(() => {
    setPopupTarget((current) => current?.isOpen ? { ...current, isOpen: false } : current);
  }, []);

  const close3dPopup = React.useCallback(() => {
    setActive3d(null);
  }, []);

  const preload3D = React.useCallback(() => {
    void loadTokenHeatmap3D().catch(() => undefined);
  }, []);

  const handleViewChange = React.useCallback((next: HeatmapView) => {
    if (next === view) return;
    // Snapshot the visible week span synchronously BEFORE React commits any mount/unmount so
    // neither side can race with ResizeObserver or unmounting scroll containers.
    if (next === '3d') {
      if (viewPhaseRef.current === 'idle-grid') {
        sharedViewportRef.current = captureGridViewportHint();
        measureGridGeometry();
      }
      pendingGridViewportRef.current = null;
      isFlatMeasurePendingRef.current = false;
    } else if (viewPhaseRef.current === 'to-3d' || viewPhaseRef.current === 'idle-grid') {
      // The grid never left (either entering 3D hasn't unmounted it yet, or a failed 3D load
      // kept it live): leave its scroll position and measured geometry alone.
      pendingGridViewportRef.current = null;
      isFlatMeasurePendingRef.current = false;
    } else {
      pendingGridViewportRef.current = sharedViewportRef.current;
      flatGeometryRef.current = null;
      isFlatMeasurePendingRef.current = true;
    }
    interactiveSwitchRef.current = true;
    setPopupTarget(null);
    setActive3d(null);
    void viewPref.set(next);
  }, [captureGridViewportHint, measureGridGeometry, view, viewPref]);

  const handleCellClick = (event: React.MouseEvent<HTMLDivElement>) => {
    if (!(event.target instanceof Element)) return;
    const element = event.target.closest<HTMLElement>('[role="gridcell"]');
    const day = element?.dataset.day;
    if (!element || !day || !gridRef.current?.contains(element) || !entries.has(day)) return;
    setPopupTarget((current) => ({ day, element, timezone, isOpen: current?.element !== element || !current.isOpen }));
  };

  const handleKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    if (!resolvedFocus) return;
    if (!(event.target instanceof Element) || !event.target.matches('[role="gridcell"]')) return;
    // Every function of a cell is reachable from the keyboard: a grid that can only be explored
    // with a pointer is one an operator without one cannot use. Enter and Space activate the cell
    // the way a click does - opening its tooltip - rather than navigating, so the keyboard and the
    // pointer offer the same thing.
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      const cell = gridRef.current?.querySelector<HTMLElement>(`[data-day="${resolvedFocus}"]`);
      cell?.click();
      return;
    }
    const keys = ['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', 'Home', 'End'] as const;
    const key = keys.find((candidate) => candidate === event.key);
    if (!key) return;
    // The arrow keys would otherwise scroll the grid, and the operator's keyboard focus
    // with it.
    event.preventDefault();
    const next = heatmapMoveFocus(cells, resolvedFocus, key);
    if (!next) return;
    setFocusDay(next);
  };

  /**
   * The cells grouped into their weekday rows.
   *
   * WAI-ARIA requires every `gridcell` to be owned by a `row`, and every `row` by the grid; a bare
   * grid of `gridcell`s is a violation even though it renders correctly, because assistive
   * technology has no row to announce positions against. The rows carry `display: contents`, so they
   * add the ownership the tree needs without becoming boxes: each cell keeps its own `gridColumn`
   * and `gridRow`, and the layout is exactly what it was.
   */
  const cellsByRow = React.useMemo(() => {
    const rows: HeatmapCell[][] = Array.from({ length: WEEKDAY_KEYS.length }, () => []);
    for (const cell of cells) rows[cell.row]?.push(cell);
    return rows;
  }, [cells]);


  const classifyCell = React.useMemo(
    () => createHeatmapCellClassifier(data?.first_stored_ms ?? null, data?.as_of_ms ?? null),
    [data?.first_stored_ms, data?.as_of_ms, timezone],
  );

  /**
   * The cell elements, memoized so the panel's own re-renders do not rebuild them.
   *
   * There are ~370 of them and their only per-cell inputs are the day's totals, its ramp weight and
   * its place in the tab order, so a re-render driven by anything else - a refetch landing, a theme
   * or language change, the failure state clearing - can reuse the same elements instead of
   * reconciling the whole grid. The focused day is a dependency rather than a re-render input,
   * because moving the tab stop genuinely does change one cell.
   */
  const renderCell = React.useCallback((cell: HeatmapCell) => {
      const entry = entries.get(cell.day);
      const state = classifyCell(entry);
      // The name follows the cell's *state*, not the response's shape. The server emits a
      // zero-valued entry for every day in the window, so keying on the entry's presence announced
      // "0 requests, 0 tokens" for a day nothing is stored for - asserting a measurement that does
      // not exist, and disagreeing with the cell's own tooltip and colour. A measured day reports
      // its counts; every other day says nothing is stored, in the words the tooltip uses.
      const formattedDay = entry ? formatDay(entry.day, lang, CELL_DAY_OPTIONS) : '';
      const label = entry
        ? state === 'measured'
          ? t('dash.heatmap.cell_label', {
            day: formattedDay,
            requests: full(entry.requests),
            tokens: full(entry.tokens),
          })
          : t('dash.heatmap.cell_label_empty', { day: formattedDay })
        : undefined;
      // The continuous ramp: the weight of the quiet stop, as a percentage. A measured cell carries
      // it as a custom property and CSS mixes the two stops; every other state is drawn by its class
      // and gets no ramp at all, so "no traffic" can never be confused with a light measured shade.
      // Quantised to the ramp's twenty-one steps, which a reader cannot tell apart, so that cells
      // of a step carry identical styles and the browser computes each step's colour once instead
      // of once per cell (see `.heatmap-cell.is-q*`).
      const quietStep = state === 'measured'
        ? Math.round((1 - heatmapRampPosition(entry?.tokens ?? 0, rampMax)) * HEATMAP_RAMP_STEPS)
        : null;
      const node = (
        <div
          key={cell.day}
          data-day={cell.day}
          role="gridcell"
          className={`heatmap-cell is-${state}${quietStep === null ? '' : ` is-measured is-q${quietStep}`} is-interactive`}
          // Only interactive cells take a tab stop. A field where every cell were focusable would
          // put ~370 stops in the tab order, and one where a dead cell were focusable would make
          // the keyboard promise an interaction that cannot happen.
          tabIndex={cell.day === resolvedFocus ? 0 : -1}
          aria-label={label}
        />
      );
      return node;
  }, [entries, rampMax, t, lang, resolvedFocus, classifyCell]);

  const formatAriaLabel = React.useCallback((day: string) => {
    const entry = entries.get(day);
    if (!entry) return '';
    const state = classifyCell(entry);
    const formattedDay = formatDay(entry.day, lang, CELL_DAY_OPTIONS);
    return state === 'measured'
      ? t('dash.heatmap.cell_label', {
        day: formattedDay,
        requests: full(entry.requests),
        tokens: full(entry.tokens),
      })
      : t('dash.heatmap.cell_label_empty', { day: formattedDay });
  }, [classifyCell, entries, lang, t]);

  const cellRows = React.useMemo(
    // A cell carries no inline style, so cells of one ramp step share one computed style: the row
    // places its cells (`grid-row: inherit`) and the grid's flow gives each the next column. A
    // column the row has no day for - the start of a partial week - is held by an inert gap.
    // Skipped completely when settled in 3D so zero per-day DOM nodes stay mounted off-view.
    () => (!showGrid
      ? null
      : cellsByRow.map((row, index) => (
        <div key={index} className="heatmap-row" role="row" style={{ gridRow: index + 1 }}>
          {row.flatMap((cell, at) => {
            const gap = cell.column - (at === 0 ? 0 : row[at - 1]!.column + 1);
            return gap > 0
              ? [<span key={`gap-${cell.day}`} className="heatmap-gap" aria-hidden="true" style={{ gridColumn: `span ${gap}` }} />, renderCell(cell)]
              : [renderCell(cell)];
          })}
        </div>
      ))),
    [cellsByRow, renderCell, showGrid],
  );

  // A first load that failed has no grid to keep, so it says so and offers the retry
  // instead of leaving a skeleton up forever.
  if (isError && !data) {
    return (
      <Panel className="dashboard-tile heatmap-panel">
        <div className="heatmap-inner">
          <div className="heatmap-head">
            <span className="tile-label">{t('dash.heatmap.title')}</span>
          </div>
          <LoadFailure
            className="heatmap-alert"
            title={t('dash.heatmap.error')}
            detail={error instanceof ApiError ? error.message : t('dash.error_desc')}
            onRetry={() => void refetch()}
          />
        </div>
      </Panel>
    );
  }

  return (
    <Panel
      className="dashboard-tile heatmap-panel"
      // The sizing travels as custom properties, not as per-cell inline styles: a style
      // attribute on each of 372 cells is 372 objects for React to diff on every render and
      // defeats the browser's style-sharing for identical elements.
    >
      <div className="heatmap-inner">
      <div className="heatmap-head">
        <span className="tile-label">{t('dash.heatmap.title')}</span>
        {data && (
          <div
            className="heatmap-view-toggle"
            onPointerEnter={view !== '3d' ? preload3D : undefined}
            onFocus={view !== '3d' ? preload3D : undefined}
          >
            <Segmented
              size="sm"
              value={view}
              options={[
                { value: 'grid', label: t('dash.heatmap.view_grid') },
                { value: '3d', label: t('dash.heatmap.view_3d') },
              ]}
              onChange={(next) => handleViewChange(next as HeatmapView)}
              aria-label={t('dash.heatmap.view_label')}
            />
          </div>
        )}
      </div>

      {!data ? (
        <LoadingRegion>
          <HeatmapPlaceholder hasHeader={false} />
        </LoadingRegion>
      ) : (
        <>
          {/* A refresh that failed, or one still in flight over existing data, is reported
              on its own line: the field below stays readable, so the warning has to be
              additive rather than replacing it. */}
          {isError && (
            <LoadFailure
              className="heatmap-alert heatmap-stale-alert"
              tone="warning"
              title={t('dash.heatmap.stale')}
              onRetry={() => void refetch()}
            />
          )}

          {view === '3d' && threeDFailure && (
            <LoadFailure
              className="heatmap-alert heatmap-stale-alert"
              tone="warning"
              title={t(threeDFailure === 'context' ? 'dash.heatmap.context_3d_error' : 'dash.heatmap.load_3d_error')}
              onRetry={threeDFailure === 'load' ? handleRetry3d : undefined}
            />
          )}

          {/* Shared locked-geometry stage: 2D grid and 3D canvas occupy the exact same rectangle so
              switching views causes zero width/height shift and can cross-morph cleanly in place. */}
          <div className="heatmap-stage" ref={stageRef} dir="ltr">
            {showGrid && (
              /* The week count travels as a custom property on the scroll container, so the grid, the
                 weekday gutter and the month axis all build the same tracks from one value. */
              <div
                className={`heatmap-scroll${viewPhase === 'to-3d' ? ' is-exiting' : viewPhase === 'to-grid' ? ' is-entering' : ''}`}
                ref={scrollRef}
                aria-hidden={show3d && view === '3d' ? true : undefined}
                style={{ '--heatmap-columns': columns } as React.CSSProperties}
              >
                {/* The month axis mirrors the body below - a pinned corner, then the same tracks - so a
                    label sits over the column it names at any scroll offset. */}
                <div className="heatmap-months" aria-hidden="true">
                  <span className="heatmap-corner" />
                  <div className="heatmap-month-track">
                    {monthLabels.map((entry) => (
                      <span
                        key={entry.column}
                        className={`heatmap-month${entry.column === columns - 1 ? ' is-last' : ''}`}
                        style={{ gridColumn: entry.column + 1 }}
                      >
                        {entry.label}
                      </span>
                    ))}
                  </div>
                </div>

                <div className="heatmap-body">
                  {/* The weekday labels are a column of single letters (or two, in Chinese).
                      GitHub prints only alternating ones; a full week is what makes the rows
                      readable without counting them. */}
                  <div className="heatmap-weekdays" aria-hidden="true">
                    {WEEKDAY_KEYS.map((key, row) => (
                      <span key={key} className="heatmap-weekday" style={{ gridRow: row + 1 }}>{t(key)}</span>
                    ))}
                  </div>

                  <div
                    ref={gridRef}
                    className="heatmap-grid"
                    role="grid"
                    aria-label={t('dash.heatmap.grid_label', { n: data.days.length })}
                    aria-readonly="true"
                    onKeyDown={handleKeyDown}
                    onClick={handleCellClick}
                    onFocus={handleGridFocus}
                  >
                    {cellRows}
                  </div>
                  {!show3d && popupTarget && popupTarget.timezone === timezone && entries.has(popupTarget.day) && (
                    <ActiveHeatmapTooltip
                      key={popupTarget.day}
                      target={popupTarget}
                      entry={entries.get(popupTarget.day)!}
                      lang={lang}
                      onClose={closePopup}
                    />
                  )}
                </div>
              </div>
            )}

            {show3d && (
              <>
                <OptionalSurfaceBoundary key={threeDRetrySeq} fallback={null}>
                  <React.Suspense fallback={null}>
                    <LazyTokenHeatmap3D
                      cells={cells}
                      columns={columns}
                      entries={entries}
                      classifyCell={classifyCell}
                      rampMax={rampMax}
                      monthLabels={monthLabels}
                      formatAriaLabel={formatAriaLabel}
                      canvasLabel={t('dash.heatmap.canvas_label')}
                      pinnedDay={active3d?.pinned ? active3d.day : null}
                      initialViewport={sharedViewportRef.current}
                      transitionMode={transitionMode3d}
                      getFlatGeometry={getFlatGeometry}
                      onExitComplete={handle3dExitComplete}
                      onViewportSync={handle3dViewportSync}
                      onWheelPassThrough={cueZoomHint}
                      onUnavailable={handle3dUnavailable}
                      legendHost={legendHost}
                      onActiveChange={setActive3d}
                    />
                  </React.Suspense>
                </OptionalSurfaceBoundary>
                {view === '3d' && active3d && entries.has(active3d.day) && (
                  <ActiveHeatmap3DTooltip
                    key={`${active3d.day}:${active3d.pinned ? 'pin' : 'hover'}`}
                    anchorState={active3d}
                    entry={entries.get(active3d.day)!}
                    lang={lang}
                    onClose={close3dPopup}
                  />
                )}
              </>
            )}
          </div>

          {/* The key names only the ramp's direction. The shade is relative to the window's own
              busiest day, so the swatches carry no quantities; those are in each cell's tooltip
              and accessible name. Both 2D cells and 3D rounded square prisms share the same
              rounded-square legend geometry. */}
          <div className="heatmap-foot">
            {view === '3d' && !threeDFailure && (
              <span className="heatmap-hint" ref={hintRef}>
                <span className="heatmap-hint-pointer">{t('dash.heatmap.hint_3d', { key: ZOOM_MODIFIER_KEY })}</span>
                <span className="heatmap-hint-touch">{t('dash.heatmap.hint_3d_touch')}</span>
              </span>
            )}
            <div className="heatmap-legend" aria-hidden="true">
              <span>{t('dash.heatmap.legend_less')}</span>
              <span className="heatmap-legend-scale" ref={setLegendHost}>
                {HEATMAP_LEGEND_STEPS.map((step) => (
                  <i key={step} className={`heatmap-legend-swatch is-q${step}`} />
                ))}
              </span>
              <span>{t('dash.heatmap.legend_more')}</span>
            </div>
          </div>
          {isFetching && !isError && <span className="heatmap-progress" aria-hidden="true" />}
        </>
      )}

      </div>
    </Panel>
  );
});

export type { DashboardTokenHeatmap };
