import React from 'react';
import { claimTouchChartDismiss, releaseTouchChartDismiss } from '@/shared/components/ui/chart';
import { useDirection } from '@/shared/components/ui/direction';
import { TooltipReadout } from '../components/common/Tooltip';
import { useMotionPreference } from '@/shared/utils/motionPreference';
import dayjs from '../utils/time';
import { useTimeZone } from '../utils/TimeZoneProvider';
import { useTheme } from '../theme/ThemeContext';
import { sharedResizeObserverHub } from '../performance/resizeObserverHub';
import { sparkColor, type ChartTone } from './chartTheme';
import {
  buildMonotoneSparkline,
  clampSparklineTooltipX,
  fitSparklineDomain,
  resolveSparklineIndex,
  sparklineViewBoxToHostX,
  type SparklineFit,
} from './monotoneSparkline';
import type { DashboardSeriesPoint } from '../types/dashboard';

export interface DashboardTrendChartProps {
  points: DashboardSeriesPoint[];
  ariaLabel: string;
  pick: (point: DashboardSeriesPoint) => number | null | undefined;
  tone?: ChartTone;
  height?: number;
  /** Plots a ratio against its own range, each bucket weighted by its volume, instead of from zero. */
  fit?: SparklineFit & { weight: (point: DashboardSeriesPoint) => number };
  label?: (timeMs: number) => string;
  format?: (value: number) => string;
}

const PLAIN_NUMBER_FORMAT = new Intl.NumberFormat('en');
const LOGICAL_WIDTH = 240;
const TOOLTIP_FALLBACK_WIDTH = 136;

export const DashboardTrendChart: React.FC<DashboardTrendChartProps> = React.memo(function DashboardTrendChart({
  points,
  pick,
  ariaLabel,
  tone = 'accent',
  height = 46,
  fit,
  label,
  format,
}) {
  useTimeZone();
  const { theme } = useTheme();
  const { isReducedMotion } = useMotionPreference();
  const direction = useDirection();
  const gradientId = React.useId().replace(/:/g, '');
  const color = sparkColor(theme.palette, tone);

  const samples = React.useMemo(
    () =>
      points.map((point) => {
        const raw = pick(point);
        return {
          t: point.t,
          value: raw !== null && raw !== undefined && Number.isFinite(raw) ? Math.max(0, raw) : null,
          weight: fit ? fit.weight(point) : 0,
        };
      }),
    [points, pick, fit],
  );

  const hostRef = React.useRef<HTMLDivElement | null>(null);
  const tooltipRef = React.useRef<HTMLDivElement | null>(null);
  const [hoverState, setHoverState] = React.useState<{ index: number; hostWidth: number } | null>(null);
  const [isTouchEngaged, setIsTouchEngaged] = React.useState(false);
  const [tooltipWidth, setTooltipWidth] = React.useState(TOOLTIP_FALLBACK_WIDTH);
  const touchGestureRef = React.useRef<{
    x: number;
    y: number;
    wasVisible: boolean;
    indexBeforeTap: number | null;
    moved: boolean;
  } | null>(null);

  const dismissTouchTooltip = React.useCallback(() => {
    setHoverState(null);
    setIsTouchEngaged(false);
  }, []);

  React.useEffect(() => () => releaseTouchChartDismiss(dismissTouchTooltip), [dismissTouchTooltip]);

  // Escape dismisses a hover readout from wherever focus is: a reader who stopped on the line to
  // read the figure is not holding the chart's focus, and moving the pointer off is the only other
  // way to make it go (WCAG 2.1 SC 1.4.13, Dismissible). A pointer that is still on the line brings
  // the readout back on its next move, so this only answers the key.
  const hasReading = hoverState !== null;
  React.useEffect(() => {
    if (!hasReading) return undefined;
    const onEscape = (event: KeyboardEvent) => {
      // Another layer (a dialog, a menu) owns this Escape when it consumed it first.
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      setHoverState(null);
    };
    document.addEventListener('keydown', onEscape);
    return () => document.removeEventListener('keydown', onEscape);
  }, [hasReading]);

  React.useEffect(() => {
    if (!isTouchEngaged) return undefined;

    const onOutsidePointer = (event: Event) => {
      const host = hostRef.current;
      if (!host || !(event.target instanceof Node) || !host.contains(event.target)) {
        dismissTouchTooltip();
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') dismissTouchTooltip();
    };

    document.addEventListener('pointerdown', onOutsidePointer, true);
    document.addEventListener('touchstart', onOutsidePointer, { capture: true, passive: true });
    document.addEventListener('scroll', dismissTouchTooltip, { capture: true, passive: true });
    document.addEventListener('visibilitychange', dismissTouchTooltip);
    window.addEventListener('blur', dismissTouchTooltip);
    document.addEventListener('keydown', onKeyDown, true);
    return () => {
      document.removeEventListener('pointerdown', onOutsidePointer, true);
      document.removeEventListener('touchstart', onOutsidePointer, true);
      document.removeEventListener('scroll', dismissTouchTooltip, true);
      document.removeEventListener('visibilitychange', dismissTouchTooltip);
      window.removeEventListener('blur', dismissTouchTooltip);
      document.removeEventListener('keydown', onKeyDown, true);
    };
  }, [dismissTouchTooltip, isTouchEngaged]);

  // Pure logical coordinate geometry (`viewBox="0 0 240 H"` + `preserveAspectRatio="none"` +
  // `vectorEffect="non-scaling-stroke"`): zero DOM layout reads, zero ResizeObservers on mount,
  // and no scoped view-transition snapshotting (which shifts non-uniformly scaled SVG strokes
  // on fractional DPR and races initial loading layout).
  const geometry = React.useMemo(
    () => buildMonotoneSparkline(samples, LOGICAL_WIDTH, height, undefined, fit ? fitSparklineDomain(samples, fit) : undefined, direction),
    [samples, height, fit, direction],
  );

  const clampedActiveIndex =
    hoverState !== null && hoverState.index >= 0 && hoverState.index < geometry.points.length
      ? hoverState.index
      : null;

  const activePoint = clampedActiveIndex !== null ? geometry.points[clampedActiveIndex] ?? null : null;
  const { singlePoint } = geometry;
  const formatHeading = label ?? ((at: number) => dayjs(at).format('MM-DD HH:mm'));
  const formatValue = (val: number) => format?.(val) ?? PLAIN_NUMBER_FORMAT.format(val);
  const activeHeading = activePoint ? formatHeading(activePoint.t) : '';
  const activeValueText = activePoint
    ? (activePoint.value === null ? '—' : formatValue(activePoint.value))
    : '';

  React.useLayoutEffect(() => {
    if (clampedActiveIndex === null) return;
    const tip = tooltipRef.current;
    if (!tip) return;
    const w = Math.round(tip.offsetWidth);
    if (w > 0 && w !== tooltipWidth) {
      setTooltipWidth(w);
    }
  }, [clampedActiveIndex, activeHeading, activeValueText, tooltipWidth]);

  // Observe host width only while a tooltip is actively shown so initial mount and idle charts
  // pay zero ResizeObserver registration cost, while window/layout resizes keep `tooltipX` exact.
  const isTooltipActive = clampedActiveIndex !== null;
  React.useEffect(() => {
    if (!isTooltipActive) return undefined;
    const host = hostRef.current;
    if (!host) return undefined;
    return sharedResizeObserverHub.observe(
      host,
      ({ width }) => {
        if (width <= 0) return;
        setHoverState((prev) =>
          prev && Math.abs(prev.hostWidth - width) >= 1
            ? { index: prev.index, hostWidth: width }
            : prev,
        );
      },
      { freezeOnTransition: true, epsilonPx: 1 },
    );
  }, [isTooltipActive]);

  if (samples.length === 0) {
    return <div className="chart-placeholder" style={{ height }} aria-hidden="true" />;
  }

  const readHostWidth = (): number => {
    const host = hostRef.current;
    if (!host) return LOGICAL_WIDTH;
    const width = host.getBoundingClientRect().width;
    return width > 0 ? width : LOGICAL_WIDTH;
  };

  const pickHoverFromEvent = (clientX: number): { index: number; hostWidth: number } | null => {
    const host = hostRef.current;
    if (!host) return null;
    const rect = host.getBoundingClientRect();
    const hostWidth = rect.width > 0 ? rect.width : LOGICAL_WIDTH;
    const idx = resolveSparklineIndex(clientX - rect.left, hostWidth, geometry.points.length, undefined, LOGICAL_WIDTH, direction);
    return idx === null ? null : { index: idx, hostWidth };
  };

  const hostWidth = hoverState?.hostWidth ?? LOGICAL_WIDTH;
  const activeCursorPx = activePoint
    ? sparklineViewBoxToHostX(activePoint.x, hostWidth, LOGICAL_WIDTH)
    : hostWidth / 2;
  const activeLeftPct = activePoint ? `${(activePoint.x / LOGICAL_WIDTH) * 100}%` : '50%';
  const activeTopPct = activePoint && activePoint.y !== null ? `${(activePoint.y / height) * 100}%` : '50%';
  const tooltipX = activePoint
    ? clampSparklineTooltipX(activeCursorPx, hostWidth, tooltipWidth)
    : 0;

  return (
    <div className="chart-slot" style={{ minHeight: height }}>
      <div
        className="omc-chart-slot relative w-full min-w-0"
        style={{ height }}
      >
        <div
          ref={hostRef}
          data-slot="chart"
          role="img"
          aria-label={ariaLabel}
          tabIndex={geometry.points.length > 0 ? 0 : undefined}
          className="absolute inset-0 flex min-h-0 min-w-0 justify-center rounded-sm text-caption tabular-nums select-none touch-pan-y focus-visible:outline-none focus-visible:shadow-focus"
          onFocus={(event) => {
            if (hoverState !== null || geometry.points.length === 0) return;
            // Keyboard focus reveals the latest bucket readout without stealing pointer hover.
            if (typeof event.currentTarget.matches === 'function' && !event.currentTarget.matches(':focus-visible')) {
              return;
            }
            setHoverState({ index: geometry.points.length - 1, hostWidth: readHostWidth() });
          }}
          onBlur={() => {
            if (!isTouchEngaged) setHoverState(null);
          }}
          onKeyDown={(event) => {
            const count = geometry.points.length;
            if (count === 0) return;
            if (event.key === 'Escape') {
              if (hoverState !== null) {
                event.preventDefault();
                setHoverState(null);
              }
              return;
            }
            let nextIndex: number | null = null;
            if (event.key === 'ArrowLeft') {
              nextIndex = clampedActiveIndex === null
                ? (direction === 'rtl' ? 0 : count - 1)
                : Math.max(0, Math.min(count - 1, clampedActiveIndex + (direction === 'rtl' ? 1 : -1)));
            } else if (event.key === 'ArrowRight') {
              nextIndex = clampedActiveIndex === null
                ? (direction === 'rtl' ? count - 1 : 0)
                : Math.max(0, Math.min(count - 1, clampedActiveIndex + (direction === 'rtl' ? -1 : 1)));
            } else if (event.key === 'Home') {
              nextIndex = 0;
            } else if (event.key === 'End') {
              nextIndex = count - 1;
            }
            if (nextIndex !== null) {
              event.preventDefault();
              setHoverState({ index: nextIndex, hostWidth: readHostWidth() });
            }
          }}
          onPointerDown={(event) => {
            if (event.pointerType === 'touch') {
              claimTouchChartDismiss(dismissTouchTooltip);
              const next = pickHoverFromEvent(event.clientX);
              touchGestureRef.current = {
                x: event.clientX,
                y: event.clientY,
                wasVisible: isTouchEngaged && clampedActiveIndex !== null,
                indexBeforeTap: clampedActiveIndex,
                moved: false,
              };
              setIsTouchEngaged(true);
              setHoverState(next);
            } else {
              touchGestureRef.current = null;
            }
          }}
          onPointerMove={(event) => {
            if (event.pointerType === 'touch') {
              const gesture = touchGestureRef.current;
              if (!gesture) return;
              const dx = Math.abs(event.clientX - gesture.x);
              const dy = Math.abs(event.clientY - gesture.y);
              if (dx > 6 || dy > 6) gesture.moved = true;
              if (dy > 10 && dy > dx) {
                touchGestureRef.current = null;
                dismissTouchTooltip();
                return;
              }
              const next = pickHoverFromEvent(event.clientX);
              setHoverState((prev) =>
                prev && next && prev.index === next.index && Math.abs(prev.hostWidth - next.hostWidth) < 1
                  ? prev
                  : next,
              );
              return;
            }
            const next = pickHoverFromEvent(event.clientX);
            setHoverState((prev) =>
              prev && next && prev.index === next.index && Math.abs(prev.hostWidth - next.hostWidth) < 1
                ? prev
                : next,
            );
          }}
          onPointerUp={(event) => {
            if (event.pointerType === 'touch' && touchGestureRef.current) {
              const gesture = touchGestureRef.current;
              touchGestureRef.current = null;
              if (
                !gesture.moved &&
                gesture.wasVisible &&
                gesture.indexBeforeTap !== null &&
                gesture.indexBeforeTap === clampedActiveIndex
              ) {
                dismissTouchTooltip();
              }
            }
          }}
          onPointerLeave={(event) => {
            if (event.pointerType !== 'touch') {
              setHoverState(null);
            }
          }}
        >
          <svg
            width="100%"
            height="100%"
            viewBox={`0 0 ${LOGICAL_WIDTH} ${height}`}
            preserveAspectRatio="none"
            className="omc-sparkline-surface block h-full w-full overflow-visible"
            aria-hidden="true"
          >
            <defs>
              <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
                <stop offset="0%" stopColor={color} stopOpacity={0.2} />
                <stop offset="100%" stopColor={color} stopOpacity={0} />
              </linearGradient>
            </defs>
            {(geometry.linePath === '' || !geometry.hasPositiveValue) && (
              <line
                x1={geometry.x0}
                x2={geometry.x1}
                y1={geometry.yBottom}
                y2={geometry.yBottom}
                stroke="var(--border-soft)"
                strokeWidth={1}
                vectorEffect="non-scaling-stroke"
              />
            )}
            {singlePoint && geometry.hasPositiveValue && (
              <line
                x1={singlePoint.x}
                x2={singlePoint.x}
                y1={geometry.yTop}
                y2={geometry.yBottom}
                stroke={color}
                strokeOpacity={0.28}
                strokeDasharray="2 2"
                strokeWidth={1}
                vectorEffect="non-scaling-stroke"
              />
            )}
            {geometry.linePath !== '' && (
              <>
                {geometry.hasPositiveValue && (
                  <path d={geometry.areaPath} fill={`url(#${gradientId})`} />
                )}
                <path
                  d={geometry.linePath}
                  fill="none"
                  stroke={geometry.hasPositiveValue ? color : 'var(--border)'}
                  strokeWidth={1.5}
                  vectorEffect="non-scaling-stroke"
                />
              </>
            )}
            {activePoint && (
              <line
                x1={activePoint.x}
                x2={activePoint.x}
                y1={geometry.yTop}
                y2={geometry.yBottom}
                stroke="var(--border)"
                strokeWidth={1}
                vectorEffect="non-scaling-stroke"
              />
            )}
          </svg>
          {singlePoint && (
            <span
              aria-hidden="true"
              style={{
                position: 'absolute',
                left: `${(singlePoint.x / LOGICAL_WIDTH) * 100}%`,
                top: `${(singlePoint.y / height) * 100}%`,
                width: geometry.hasPositiveValue ? 7 : 5,
                height: geometry.hasPositiveValue ? 7 : 5,
                borderRadius: '50%',
                background: geometry.hasPositiveValue ? color : 'var(--muted)',
                boxShadow: geometry.hasPositiveValue
                  ? `0 0 0 6px color-mix(in srgb, ${color} 24%, transparent)`
                  : undefined,
                transform: 'translate(-50%, -50%)',
                pointerEvents: 'none',
              }}
            />
          )}
          {activePoint && activePoint.y !== null && (
            <span
              data-slot="sparkline-active-dot"
              aria-hidden="true"
              style={{
                position: 'absolute',
                left: activeLeftPct,
                top: activeTopPct,
                width: 7,
                height: 7,
                borderRadius: '50%',
                background: color,
                transform: 'translate(-50%, -50%)',
                pointerEvents: 'none',
              }}
            />
          )}
          <span className="sr-only" aria-live="polite" aria-atomic="true">
            {activePoint ? `${activeHeading}: ${activeValueText}` : ''}
          </span>
          {activePoint && (
            <div
              ref={tooltipRef}
              style={{
                position: 'absolute',
                top: 0,
                left: 0,
                transform: `translate3d(${tooltipX}px, 0, 0)`,
                transition: isReducedMotion ? 'none' : 'transform 110ms var(--ease-out)',
                pointerEvents: 'none',
                maxWidth: 'calc(100vw - 24px)',
                zIndex: 30,
                willChange: 'transform',
              }}
            >
              <div
                data-slot="chart-tooltip"
                className="omc-float-surface max-w-[min(300px,calc(100vw-24px))] rounded-lg bg-popover px-3 py-2 text-caption text-popover-foreground shadow-float pointer-events-none"
              >
                <TooltipReadout
                  heading={activeHeading}
                  rows={[
                    {
                      color: activePoint.value !== null ? color : undefined,
                      value: activeValueText,
                      tone: activePoint.value === null ? 'muted' : undefined,
                    },
                  ]}
                />
              </div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
});
