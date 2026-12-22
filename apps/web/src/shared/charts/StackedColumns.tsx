import * as React from 'react';
import { useDirection } from '../components/ui/direction';
import { cn } from '@/shared/lib/utils';
import { TooltipReadout, type TooltipReadoutRow } from '../components/common/Tooltip';
import { SPRINGS, animate, useMotionValue } from '../motion';
import { isMotionReduced } from '../utils/motionPreference';
import { sharedResizeObserverHub } from '../performance/resizeObserverHub';
import {
  columnAt,
  DOCKED_PLOT_PX,
  dockedReadoutLeft,
  fitTicks,
  flatLayouts,
  layoutColumns,
  niceAxis,
  readoutLeft,
  segmentAt,
  SLIVER_PX,
  stepColumn,
  stepSegment,
  type ColumnLayout,
} from './stackedColumnsLayout';
import styles from './StackedColumns.module.css';

export interface StackedSeries {
  id: string;
  /**
   * What the segment is the same as in the next drawing. The dashboard keys by rank, so a regrouping
   * re-divides each column; a chart whose series keep their identity across drawings keys by id, so
   * a series picked out of the stack slides to the baseline.
   */
  key: string;
  color: string;
}

export interface StackedReadout {
  heading?: React.ReactNode;
  rows: readonly TooltipReadoutRow[];
  notes?: readonly React.ReactNode[];
}

/** A stretch of columns marked behind the bars, such as the hours a day peaks in. */
export interface StackedBand {
  from: number;
  to: number;
  label?: string;
}

export interface StackedColumnsProps extends Omit<React.ComponentProps<'div'>, 'children' | 'onClick'> {
  /** Stack order, foot first. */
  series: readonly StackedSeries[];
  /** One row per column, one value per series in `series` order. */
  values: ReadonlyArray<ReadonlyArray<number | null>>;
  /** The chart's accessible name. */
  label: string;
  /** The columns worth a time label; a narrow plot shows every so many of them. */
  tickIndices: readonly number[];
  tickLabel: (index: number) => string;
  /** The readout for a column, and the series read in it when one is. */
  readout: (index: number, seriesId: string | null) => StackedReadout | null;
  /** Draws a value axis with gridlines; without it the columns stand on a baseline alone. */
  formatValue?: (value: number) => string;
  /** A series the reader chose: it stays lit in every column, and the others step back while nothing is read. */
  focusedId?: string | null;
  /** Columns drawn stepped back while nothing is read, such as the hours outside a peak. */
  restColumns?: ReadonlySet<number>;
  bands?: readonly StackedBand[];
  onPickSeries?: (id: string) => void;
  onClear?: () => void;
  /** A mouse sweep across at least two columns: `from` and `to` are inclusive column indexes. */
  onBrush?: (from: number, to: number) => void;
  /** Pixels; without it the chart fills its parent. */
  height?: number;
}

/** Past this many segments an eased redraw would cost more than a frame, so the drawing lands. */
const EASED_SEGMENT_LIMIT = 900;
/** Travel, in pixels, before a press becomes a sweep rather than a click on a column. */
const SWEEP_THRESHOLD = 4;
/** How far above a column's drawing a cursor still reads it, in pixels; higher is empty plot. */
const REACH_PX = 8;
/** The air between a docked readout and the plot it reads. */
const DOCK_GAP_PX = 8;

/**
 * What is being read: a column, and the series in it when the pointer or the keys are on one. The
 * series is held by id, so a redraw that reorders the stack keeps reading the same series.
 *
 * A finger's reading is pinned: it stays when the finger lifts, so the readout can be read and its
 * rows chosen, until a tap elsewhere or a scroll lets it go.
 */
interface Reading {
  at: number;
  id: string | null;
  isPinned?: boolean;
}

/** The lowest top edge of the boxes that clip the chart, the viewport's included. */
function clipTop(element: HTMLElement): number {
  let top = 0;
  for (let node = element.parentElement; node; node = node.parentElement) {
    if (/(auto|scroll|hidden|clip)/.test(getComputedStyle(node).overflowY)) top = Math.max(top, node.getBoundingClientRect().top);
  }
  return top;
}

/**
 * StackedColumns draws one stacked column per bucket and is read by running along it.
 *
 * The column under the pointer (or the keyboard's reading position) is picked up onto a lit plate
 * while the others step back - their colour mixed toward the ground, never faded - and one readout
 * glides beside it on the console's spring. A plot too narrow to hold the readout beside a column
 * docks it above the plot instead (below it when the screen has no room above), so it never covers
 * the columns or sits under the finger reading them. A new drawing eases every segment to its new height a
 * beat after its left neighbour, and the first drawing grows out of the baseline once the chart is
 * on screen.
 *
 * Segments are spans laid out by the stylesheet from fractions of the axis, so the chart takes its
 * card's height without measuring it. Reading a column re-renders the readout only: the columns are
 * one memoized layer, and the column being read is marked on its element directly.
 */
export function StackedColumns({
  series,
  values,
  label,
  tickIndices,
  tickLabel,
  readout,
  formatValue,
  focusedId = null,
  restColumns,
  bands,
  onPickSeries,
  onClear,
  onBrush,
  height,
  className,
  style,
  ...rest
}: StackedColumnsProps) {
  const direction = useDirection();
  const count = values.length;
  const physicalIndex = (index: number) => direction === 'rtl' ? count - 1 - index : index;
  const hasAxis = formatValue !== undefined;
  const maxTotal = React.useMemo(
    () => values.reduce((max, column) => Math.max(max, column.reduce<number>((sum, value) => sum + Math.max(0, value ?? 0), 0)), 0),
    [values],
  );
  const axis = React.useMemo(
    () => (hasAxis ? niceAxis(maxTotal, 4) : { max: maxTotal > 0 ? maxTotal : 1, ticks: [] as number[] }),
    [hasAxis, maxTotal],
  );
  const rootRef = React.useRef<HTMLDivElement | null>(null);
  const plotRef = React.useRef<HTMLDivElement | null>(null);

  // The plot's height decides which shares are too thin to draw as segments of their own; its width
  // decides where the readout stands.
  const [plotSize, setPlotSize] = React.useState({ width: 0, height: 0 });
  React.useEffect(() => {
    const plot = plotRef.current;
    if (!plot) return undefined;
    return sharedResizeObserverHub.observe(plot, ({ width, height: next }) => {
      const size = { width: Math.round(width), height: Math.round(next) };
      setPlotSize((current) => (current.width === size.width && current.height === size.height ? current : size));
    }, { epsilonPx: 1 });
  }, []);
  const minShare = plotSize.height > 0 ? SLIVER_PX / plotSize.height : 0;
  const layouts = React.useMemo(() => layoutColumns(values, axis.max, minShare), [values, axis.max, minShare]);
  const columnsRef = React.useRef<HTMLDivElement | null>(null);
  const ringRef = React.useRef<HTMLSpanElement | null>(null);
  const readoutRef = React.useRef<HTMLDivElement | null>(null);
  const brushRef = React.useRef<HTMLSpanElement | null>(null);

  // Grow out of the baseline once, the first time the chart is on screen.
  const [isGrown, setIsGrown] = React.useState(() => typeof IntersectionObserver === 'undefined' || isMotionReduced());
  React.useEffect(() => {
    const root = rootRef.current;
    if (isGrown || !root) return undefined;
    const observer = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) {
        setIsGrown(true);
        observer.disconnect();
      }
    }, { threshold: 0.2 });
    observer.observe(root);
    return () => observer.disconnect();
  }, [isGrown]);
  const shownLayouts = React.useMemo(() => (isGrown ? layouts : flatLayouts(layouts)), [isGrown, layouts]);

  const [reading, setReading] = React.useState<Reading | null>(null);
  const at = reading !== null && reading.at < count ? reading.at : null;
  const readRank = at === null || !reading?.id ? -1 : series.findIndex((item) => item.id === reading.id);
  // A series no longer drawn in the column - gone from the stack or now too thin - is not read.
  const rank = at !== null && readRank >= 0 && (shownLayouts[at]?.segments[readRank]?.h ?? 0) > 0 ? readRank : null;
  const pickedId = rank === null ? null : series[rank]?.id ?? null;
  const isPinned = at !== null && reading?.isPinned === true;
  const idAt = (index: number | null) => (index === null ? null : series[index]?.id ?? null);
  const read = React.useCallback((next: Reading | null) => {
    setReading((current) => (
      current?.at === next?.at && current?.id === next?.id && current?.isPinned === next?.isPinned ? current : next
    ));
  }, []);
  const clearReading = React.useCallback(() => setReading(null), []);
  const isDocked = plotSize.width > 0 && plotSize.width < DOCKED_PLOT_PX;

  // The plate and the readout move on motion values written straight to their elements, so a
  // move re-renders nothing.
  const plateAt = useMotionValue(0);
  const plateTop = useMotionValue(0);
  const readoutX = useMotionValue(0);
  React.useEffect(() => {
    const write = () => {
      ringRef.current?.style.setProperty('--at', String(plateAt.get()));
      ringRef.current?.style.setProperty('--top', String(plateTop.get()));
      if (readoutRef.current) readoutRef.current.style.transform = `translate3d(${readoutX.get()}px, 0, 0)`;
    };
    write();
    const stops = [plateAt.on('change', write), plateTop.on('change', write), readoutX.on('change', write)];
    return () => stops.forEach((stop) => stop());
  }, [plateAt, plateTop, readoutX]);

  const wasReadingRef = React.useRef(false);
  // Whether the readout's side was chosen for a pinned reading, whose rows are taller.
  const wasDockPinnedRef = React.useRef(false);
  React.useLayoutEffect(() => {
    const plot = plotRef.current;
    const card = readoutRef.current;
    if (at === null || !plot || !card) {
      wasReadingRef.current = false;
      return;
    }
    const width = plot.clientWidth;
    // A docked readout takes its side when a reading starts and keeps it while the reading moves, so
    // a column with more rows never sends it across the plot. Pinning grows its rows, so it chooses
    // again then.
    if (!isDocked) {
      delete card.dataset.dock;
    } else if (!wasReadingRef.current || card.dataset.dock === undefined || wasDockPinnedRef.current !== isPinned) {
      wasDockPinnedRef.current = isPinned;
      card.dataset.dock = 'above';
      const box = plot.getBoundingClientRect();
      const roomAbove = box.top - DOCK_GAP_PX - clipTop(plot);
      const roomBelow = window.innerHeight - box.bottom - DOCK_GAP_PX;
      card.dataset.dock = roomAbove >= card.offsetHeight || roomAbove >= roomBelow ? 'above' : 'below';
    }
    const position = physicalIndex(at);
    const x = isDocked
      ? dockedReadoutLeft(position, count, width, card.offsetWidth)
      : readoutLeft(position, count, width, card.offsetWidth);
    const top = shownLayouts[at]?.top ?? 0;
    // The plate is where the hand is, so it lands at once. The readout glides after it on the
    // shortest spring, and is placed at once when a reading starts: flying in from where the last
    // reading ended would cross the plot for nothing.
    plateAt.jump(position);
    plateTop.jump(top);
    if (wasReadingRef.current && !isMotionReduced()) animate(readoutX, x, SPRINGS.answer);
    else readoutX.jump(x);
    wasReadingRef.current = true;
  }, [at, count, direction, shownLayouts, plotSize.width, isDocked, isPinned, plateAt, plateTop, readoutX]);

  React.useLayoutEffect(() => {
    const column = at === null ? null : columnsRef.current?.children[at] ?? null;
    const segment = rank === null ? null : column?.children[rank] ?? null;
    column?.setAttribute('data-on', '');
    segment?.setAttribute('data-picked', '');
    return () => {
      column?.removeAttribute('data-on');
      segment?.removeAttribute('data-picked');
    };
  }, [at, rank, count]);

  // A pinned reading stays until the reader taps elsewhere or scrolls, so a phone can read it.
  React.useEffect(() => {
    if (!isPinned) return undefined;
    const onOutside = (event: Event) => {
      if (!(event.target instanceof Node) || !rootRef.current?.contains(event.target)) clearReading();
    };
    document.addEventListener('pointerdown', onOutside, true);
    document.addEventListener('scroll', clearReading, { capture: true, passive: true });
    return () => {
      document.removeEventListener('pointerdown', onOutside, true);
      document.removeEventListener('scroll', clearReading, true);
    };
  }, [clearReading, isPinned]);

  const columnAtClient = (clientX: number) => {
    const plot = plotRef.current;
    if (!plot) return null;
    const box = plot.getBoundingClientRect();
    const index = columnAt(clientX - box.left, box.width, count);
    return index === null ? null : physicalIndex(index);
  };

  const isInReadout = (target: EventTarget) => target instanceof Node && readoutRef.current?.contains(target) === true;

  // A cursor reads the segment it is on, the column whole just above its drawing, and nothing in the
  // empty plot higher up. A segment under the cursor is the one drawn there, read from the element
  // itself: while a new drawing eases in, the layout already describes where segments are going.
  const readingAtPoint = (target: EventTarget, clientX: number, clientY: number): Reading | null => {
    const plot = plotRef.current;
    if (!plot) return null;
    const box = plot.getBoundingClientRect();
    // The axes beside and under the plot read nothing, so a click there clears rather than chooses.
    if (clientX < box.left || clientX > box.right || clientY > box.bottom) return null;
    const index = columnAtClient(clientX);
    if (index === null || box.height <= 0) return null;
    const hit = target instanceof HTMLElement && target.dataset.rank !== undefined && target.parentElement?.parentElement === columnsRef.current
      ? target
      : null;
    if (hit) {
      const column = Array.prototype.indexOf.call(columnsRef.current?.children ?? [], hit.parentElement);
      if (column >= 0) return { at: column, id: idAt(Number(hit.dataset.rank)) };
    }
    const layout = shownLayouts[index];
    const share = (box.bottom - clientY) / box.height;
    if (!layout || share > layout.top + REACH_PX / box.height) return null;
    return { at: index, id: idAt(segmentAt(layout, share)) };
  };

  // A finger is wider than a column's segments and hides what it touches, so it reads the whole
  // column under it at any height, pinned; the readout's rows are where it chooses a series.
  const touchReadingAt = (clientX: number): Reading | null => {
    const index = columnAtClient(clientX);
    return index === null ? null : { at: index, id: null, isPinned: true };
  };

  // A sweep is drawn by moving one band - no render per column crossed - and committed on release.
  const sweepRef = React.useRef<{ pointerId: number; originX: number; start: number; current: number; isActive: boolean } | null>(null);
  const drawSweep = () => {
    const sweep = sweepRef.current;
    const band = brushRef.current;
    if (!sweep || !band) return;
    band.style.setProperty('--from', String(Math.min(physicalIndex(sweep.start), physicalIndex(sweep.current))));
    band.style.setProperty('--to', String(Math.max(physicalIndex(sweep.start), physicalIndex(sweep.current))));
  };
  const endSweep = (shouldCommit: boolean) => {
    const sweep = sweepRef.current;
    if (!sweep) return;
    sweepRef.current = null;
    const plot = plotRef.current;
    if (plot?.hasPointerCapture(sweep.pointerId)) plot.releasePointerCapture(sweep.pointerId);
    plot?.removeAttribute('data-sweeping');
    brushRef.current?.removeAttribute('data-shown');
    if (!sweep.isActive || !shouldCommit) return;
    const from = Math.min(sweep.start, sweep.current);
    const to = Math.max(sweep.start, sweep.current);
    if (to > from) onBrush?.(from, to);
    // The click that follows a sweep's release is the sweep's own, not a click on the chart.
    const swallow = (event: MouseEvent) => event.stopPropagation();
    window.addEventListener('click', swallow, { capture: true, once: true });
    window.setTimeout(() => window.removeEventListener('click', swallow, { capture: true }), 0);
  };
  React.useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      if (sweepRef.current?.isActive) {
        endSweep(false);
        return;
      }
      // A pointer reading is dismissed from wherever focus is, since a reader who stopped on the
      // columns is not holding the plot's focus (WCAG 2.1 SC 1.4.13, Dismissible). The plot's own
      // handler owns the key while it holds focus: it hands focus back before the readout goes.
      const plot = plotRef.current;
      if (at === null) return;
      if (plot && plot.contains(document.activeElement)) return;
      clearReading();
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  });

  const onPointerDown = (event: React.PointerEvent<HTMLDivElement>) => {
    if (isInReadout(event.target)) return;
    const index = columnAtClient(event.clientX);
    if (index === null) return;
    if (event.pointerType === 'touch') {
      read(touchReadingAt(event.clientX));
      return;
    }
    if (onBrush && event.button === 0) {
      sweepRef.current = { pointerId: event.pointerId, originX: event.clientX, start: index, current: index, isActive: false };
    }
  };

  const onPointerMove = (event: React.PointerEvent<HTMLDivElement>) => {
    const sweep = sweepRef.current;
    if (sweep && event.pointerId === sweep.pointerId) {
      // Released outside the chart before the sweep began, so the release was never heard here.
      if ((event.buttons & 1) === 0) {
        endSweep(false);
      } else {
        if (!sweep.isActive) {
          if (Math.abs(event.clientX - sweep.originX) < SWEEP_THRESHOLD) return;
          sweep.isActive = true;
          event.currentTarget.setPointerCapture(event.pointerId);
          event.currentTarget.setAttribute('data-sweeping', '');
          drawSweep();
          brushRef.current?.setAttribute('data-shown', '');
          clearReading();
        }
        const index = columnAtClient(event.clientX);
        if (index !== null && index !== sweep.current) {
          sweep.current = index;
          drawSweep();
        }
        return;
      }
    }
    if (isInReadout(event.target)) return;
    if (event.pointerType === 'touch') {
      // A finger held down runs along the columns; one that started on the readout is choosing a row.
      if (isPinned) read(touchReadingAt(event.clientX));
      return;
    }
    read(readingAtPoint(event.target, event.clientX, event.clientY));
  };

  const onKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    // A key pressed on a pinned readout's row belongs to that button: Enter and Space press it, and
    // the reading keys would unpin the readout and take the focused row with it. Escape lets the
    // reading go and hands focus back to the plot first, so focus is never left on a removed row.
    if (isInReadout(event.target)) {
      if (event.key === 'Escape') {
        plotRef.current?.focus();
        clearReading();
      }
      return;
    }
    if (event.key === 'Escape') {
      clearReading();
      return;
    }
    if ((event.key === 'Enter' || event.key === ' ') && pickedId !== null && onPickSeries) {
      event.preventDefault();
      onPickSeries(pickedId);
      return;
    }
    if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
      if (at === null) return;
      event.preventDefault();
      read({ at, id: idAt(stepSegment(shownLayouts[at], rank, event.key)) });
      return;
    }
    const key = direction === 'rtl' ? (event.key === 'ArrowLeft' ? 'ArrowRight' : event.key === 'ArrowRight' ? 'ArrowLeft' : event.key) : event.key;
    const next = stepColumn(at, key, count);
    if (next === null) return;
    event.preventDefault();
    read({ at: next, id: null });
  };

  const current = at === null ? null : readout(at, pickedId);
  const isEased = count * Math.max(1, series.length) <= EASED_SEGMENT_LIMIT;
  const seriesIds = React.useMemo(() => new Set(series.map((item) => item.id)), [series]);
  const pick = isPinned && onPickSeries ? { keys: seriesIds, pressedKey: focusedId, onPick: onPickSeries } : undefined;
  // The last pointer pressed on the chart: a tap reads, so the click that follows it chooses nothing.
  const pressTypeRef = React.useRef('');

  return (
    <div
      dir="ltr"
      data-direction={direction}
      ref={rootRef}
      className={cn(styles['chart'], hasAxis && styles['has-axis'], className)}
      style={{ ...style, height, '--n': Math.max(1, count) } as React.CSSProperties}
      onPointerDownCapture={(event) => {
        pressTypeRef.current = event.pointerType;
      }}
      // A click chooses the model under it; anywhere else it clears the choice. It reads the point
      // itself: the move that brought the cursor there may not have rendered its reading yet. A tap
      // on the plot only reads, so only a tap on the axes clears.
      onClick={(event) => {
        if (isInReadout(event.target)) return;
        if (pressTypeRef.current === 'touch' && event.target instanceof Node && plotRef.current?.contains(event.target)) return;
        const id = readingAtPoint(event.target, event.clientX, event.clientY)?.id ?? null;
        if (id !== null && onPickSeries) onPickSeries(id);
        else onClear?.();
      }}
      {...rest}
    >
      {hasAxis && (
        <div className={styles['value-axis']} aria-hidden="true">
          {axis.ticks.map((tick) => (
            <span key={tick} className={styles['value-tick']} style={{ bottom: `${(tick / axis.max) * 100}%` }}>
              {formatValue(tick)}
            </span>
          ))}
        </div>
      )}
      <div
        ref={plotRef}
        className={styles['plot']}
        role="group"
        tabIndex={0}
        aria-label={label}
        data-reading={at !== null || undefined}
        data-picking={rank !== null || undefined}
        data-choosing={focusedId !== null || undefined}
        data-has-rest={restColumns && restColumns.size > 0 ? '' : undefined}
        data-eased={isEased || undefined}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={(event) => {
          if (sweepRef.current?.pointerId === event.pointerId) endSweep(true);
        }}
        onPointerCancel={(event) => {
          endSweep(false);
          if (event.pointerType === 'touch') clearReading();
        }}
        onLostPointerCapture={() => endSweep(false)}
        onPointerLeave={(event) => {
          if (event.pointerType !== 'touch' && !sweepRef.current?.isActive) clearReading();
        }}
        onKeyDown={onKeyDown}
        onBlur={(event) => {
          if (!(event.relatedTarget instanceof Node && event.currentTarget.contains(event.relatedTarget))) clearReading();
        }}
      >
        {axis.ticks.map((tick) => (
          <span key={tick} className={styles['gridline']} style={{ bottom: `${(tick / axis.max) * 100}%` }} aria-hidden="true" />
        ))}
        {!hasAxis && <span className={styles['baseline']} aria-hidden="true" />}
        {bands?.map((band) => (
          <span
            key={band.from}
            className={styles['band']}
            style={{ '--from': Math.min(physicalIndex(band.from), physicalIndex(band.to)), '--to': Math.max(physicalIndex(band.from), physicalIndex(band.to)) } as React.CSSProperties}
            aria-hidden="true"
          >
            {band.label}
          </span>
        ))}
        <span ref={ringRef} className={styles['plate']} style={{ '--at': 0, '--top': 0 } as React.CSSProperties} aria-hidden="true" />
        <Columns ref={columnsRef} layouts={shownLayouts} series={series} focusedId={focusedId} restColumns={restColumns} direction={direction} />
        {onBrush && <span ref={brushRef} className={styles['brush']} style={{ '--from': 0, '--to': 0 } as React.CSSProperties} aria-hidden="true" />}
        <div
          dir={direction}
          ref={readoutRef}
          className={styles['readout']}
          data-shown={current ? '' : undefined}
          data-pinned={isPinned || undefined}
          aria-live="polite"
        >
          {current && (
            <TooltipReadout
              heading={current.heading}
              rows={current.rows}
              notes={current.notes}
              activeKey={pickedId ?? focusedId ?? undefined}
              pick={pick}
            />
          )}
        </div>
      </div>
      <div className={styles['time-axis']} aria-hidden="true">
        {fitTicks(tickIndices, plotSize.width).map((index) => (
          <span
            key={index}
            className={styles['time-tick']}
            data-edge={count > 1 ? (physicalIndex(index) === 0 ? 'start' : physicalIndex(index) === count - 1 ? 'end' : undefined) : undefined}
            style={{ '--i': physicalIndex(index) } as React.CSSProperties}
          >
            {tickLabel(index)}
          </span>
        ))}
      </div>
    </div>
  );
}

interface ColumnsProps {
  direction: 'ltr' | 'rtl';
  layouts: readonly ColumnLayout[];
  series: readonly StackedSeries[];
  focusedId: string | null;
  restColumns?: ReadonlySet<number>;
}

const Columns = React.memo(React.forwardRef<HTMLDivElement, ColumnsProps>(function Columns({ layouts, series, focusedId, restColumns, direction }, ref) {
  return (
    <div ref={ref} className={styles['columns']}>
      {layouts.map((layout, index) => (
        <div
          key={index}
          className={styles['column']}
          data-rest={restColumns?.has(index) || undefined}
          style={{ '--i': direction === 'rtl' ? layouts.length - 1 - index : index } as React.CSSProperties}
        >
          {layout.segments.map((segment, rank) => {
            const item = series[rank];
            if (!item) return null;
            return (
              <span
                key={item.key}
                className={styles['segment']}
                data-rank={rank}
                data-cap={segment.isCap || undefined}
                data-empty={segment.h > 0 ? undefined : ''}
                data-chosen={focusedId === item.id || undefined}
                style={{
                  '--c': item.color,
                  bottom: `${segment.y * 100}%`,
                  height: `calc(${segment.h * 100}% - var(--segment-gap))`,
                } as React.CSSProperties}
              />
            );
          })}
        </div>
      ))}
    </div>
  );
}));
