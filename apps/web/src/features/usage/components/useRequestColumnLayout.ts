import React from 'react';
import { useDirection } from '@/shared/components/ui/direction';

import { useLocalPreference } from '../../../shared/hooks/useLocalPreference';
import { useTextSize } from '../../../shared/hooks/useTextSize';
import { TEXT } from '../../../shared/theme/typography';
import type { DropSide } from '../../../shared/types/displayOrder';
import { isMotionReduced } from '../../../shared/utils/motionPreference';
import {
  animateColumnGlide,
  cancelColumnAnimations,
  captureColumnPositions,
  type ColumnPositions,
} from './requestColumnMotion';
import {
  DEFAULT_USAGE_EVENTS_COLUMNS_DOC,
  LIST_GRID_CHROME,
  REQUEST_COLUMNS,
  REQUEST_COLUMN_IDS,
  REQUEST_STACK_WIDTH,
  USAGE_EVENTS_COLUMNS_PREFERENCE,
  buildGridTemplateColumns,
  computeGridMinWidth,
  foldRequestColumns,
  isDefaultRequestColumnOrder,
  moveRequestColumn,
  orderedRequestColumns,
  parseUsageEventsColumnPreference,
  parseUsageEventsColumnsDoc,
  requestColumnGrip,
  requestSpareRoom,
  resolveResizeEdges,
  resolveSeamColumns,
  serializeUsageEventsColumns,
  setRequestColumnHidden,
  stepRequestColumn,
  type RequestColumnGrip,
  type RequestColumnId,
  type RequestColumnWidths,
  type RequestSpareRoom,
  type UsageEventsColumnsPreferenceDoc,
  withSpareRoom,
} from './requestColumns';

/**
 * The request list's column layout: operator-chosen visibility, order, and widths,
 * composed with the columns the list's measured width has room for, projected onto
 * one shared CSS grid track list.
 *
 * The header and the rows are separate grids on one track list. Neither reserves
 * a scrollbar gutter: the virtual list draws its own overlay scrollbar and loses
 * no width to a native one, so padding the header for one moves its tracks off
 * the rows'.
 *
 * Server preferences are written only after the initial read succeeds (`loaded`),
 * so a transient preference read failure never overwrites unread server state with
 * defaults; in that state controls remain usable for the current session only.
 *
 * Widths, folding and spare room are reckoned at the standard type scale, in which the
 * columns are measured and the preference is stored. On the large optical tier the list is
 * drawn at the caption step's ratio, measured widths are read back at the standard scale and a
 * grip's travel is divided by it, so a column holds the same characters on every screen.
 */
export function useRequestColumnLayout(isSelecting: boolean) {
  const direction = useDirection();
  const inlineSign = direction === 'rtl' ? -1 : 1;
  const scale = useTextSize('caption') / TEXT.caption;
  const scaleRef = React.useRef(scale);
  const {
    value: prefDoc,
    ready: isReady,
    loaded: isLoaded,
    set: setPrefDoc,
  } = useLocalPreference<UsageEventsColumnsPreferenceDoc>(
    USAGE_EVENTS_COLUMNS_PREFERENCE,
    DEFAULT_USAGE_EVENTS_COLUMNS_DOC,
    parseUsageEventsColumnsDoc,
  );

  // Session-only fallback used only when the initial preference read failed (`ready && !loaded`).
  const [localDoc, setLocalDoc] = React.useState<UsageEventsColumnsPreferenceDoc | null>(null);
  const effectiveDoc = isLoaded ? prefDoc : (localDoc ?? prefDoc);

  const parsed = React.useMemo(() => parseUsageEventsColumnPreference(effectiveDoc), [effectiveDoc]);
  const [dragWidth, setDragWidth] = React.useState<{ colId: RequestColumnId; width: number } | null>(null);

  const colWidths = React.useMemo<RequestColumnWidths>(
    () => (dragWidth ? { ...parsed.widths, [dragWidth.colId]: dragWidth.width } : parsed.widths),
    [parsed.widths, dragWidth],
  );
  const hiddenColumns = parsed.hidden;
  const columnOrder = parsed.order;

  const userHiddenSet = React.useMemo<ReadonlySet<RequestColumnId>>(
    () => new Set(hiddenColumns),
    [hiddenColumns],
  );
  const orderedColumns = React.useMemo(
    () => orderedRequestColumns(columnOrder),
    [columnOrder],
  );

  // Latest committed state ref so pointer-up and rapid callbacks compose onto current values.
  const latestRef = React.useRef({
    widths: parsed.widths,
    hidden: hiddenColumns,
    order: columnOrder,
    isReady,
    isLoaded,
  });

  // Which additional columns the list's width leaves out, held as a joined string so
  // resizing only re-renders when a column actually folds or unfolds, not on every pixel.
  const [foldedKey, setFoldedKey] = React.useState('');
  const [isStacked, setIsStacked] = React.useState(false);
  const [spareRoom, setSpareRoom] = React.useState<RequestSpareRoom>(() => requestSpareRoom(null));
  const [measuredWidth, setMeasuredWidth] = React.useState<number | null>(null);
  const streamNodeRef = React.useRef<HTMLElement | null>(null);
  const streamWidth = React.useRef<number | null>(null);
  // Folding reads the committed widths alone: a drag in progress never folds or unfolds a column.
  const widthsRef = React.useRef(parsed.widths);
  const userHiddenRef = React.useRef(userHiddenSet);
  const pendingMotionPositionsRef = React.useRef<ColumnPositions | null>(null);
  const activeColumnAnimationsRef = React.useRef<Animation[]>([]);

  const snapshotColumnsForMotion = React.useCallback(() => {
    if (pendingMotionPositionsRef.current) return;
    const stream = streamNodeRef.current;
    if (!stream || isMotionReduced()) return;
    const captured = captureColumnPositions(stream);
    if (captured.size > 0) {
      pendingMotionPositionsRef.current = captured;
    }
  }, []);

  const commitDoc = React.useCallback(
    (next: UsageEventsColumnsPreferenceDoc, options?: { animate?: boolean }) => {
      if (!latestRef.current.isReady) return Promise.resolve({ ok: false });
      if (options?.animate) snapshotColumnsForMotion();
      // Update latestRef synchronously so back-to-back toggles or keyboard steps in the
      // same render tick compose onto the newest intent rather than overwriting each other.
      const nextParsed = parseUsageEventsColumnPreference(next);
      latestRef.current = {
        ...latestRef.current,
        widths: nextParsed.widths,
        hidden: nextParsed.hidden,
        order: nextParsed.order,
      };
      if (!latestRef.current.isLoaded) {
        setLocalDoc(next);
        return Promise.resolve({ ok: true });
      }
      return setPrefDoc(next);
    },
    [setPrefDoc, snapshotColumnsForMotion],
  );

  const refold = React.useCallback(() => {
    const width = streamWidth.current;
    const standardWidth = width === null ? null : width / scaleRef.current;
    setMeasuredWidth(standardWidth);
    // The stacked records follow the list's drawn width, as its container query does.
    setIsStacked(width !== null && width > 0 && width <= REQUEST_STACK_WIDTH);
    const room = requestSpareRoom(standardWidth);
    setSpareRoom((previous) => (
      previous.gap === room.gap && previous.padInline === room.padInline && previous.providerExtra === room.providerExtra
        ? previous
        : room
    ));
    setFoldedKey([...foldRequestColumns(standardWidth, widthsRef.current, userHiddenRef.current)].join(' '));
  }, []);

  React.useLayoutEffect(() => {
    if (scaleRef.current === scale) return;
    scaleRef.current = scale;
    refold();
  }, [scale, refold]);

  const observer = React.useRef<ResizeObserver | null>(null);
  const streamRef = React.useCallback((node: HTMLElement | null) => {
    streamNodeRef.current = node;
    observer.current?.disconnect();
    observer.current = null;
    if (!node) {
      cancelColumnAnimations(activeColumnAnimationsRef.current);
      activeColumnAnimationsRef.current = [];
      pendingMotionPositionsRef.current = null;
      return;
    }
    if (typeof ResizeObserver === 'undefined') return;
    // Measure once synchronously on attach so stacked narrow viewports render stacked on first paint
    // without relying on a CSS container query (`container-type: inline-size`) over the virtual list.
    const initialWidth = node.getBoundingClientRect().width;
    if (initialWidth > 0 && initialWidth !== streamWidth.current) {
      streamWidth.current = initialWidth;
      refold();
    }
    observer.current = new ResizeObserver(([entry]) => {
      // The list also changes height on every frame of the header's fold, and
      // only its width decides what fits.
      if (entry.contentRect.width === streamWidth.current) return;
      streamWidth.current = entry.contentRect.width;
      refold();
    });
    observer.current.observe(node);
  }, [refold]);

  React.useEffect(
    () => () => {
      cancelColumnAnimations(activeColumnAnimationsRef.current);
      activeColumnAnimationsRef.current = [];
      pendingMotionPositionsRef.current = null;
    },
    [],
  );

  const autoFoldedColumns = React.useMemo<ReadonlySet<RequestColumnId>>(
    () => new Set(foldedKey ? (foldedKey.split(' ') as RequestColumnId[]) : []),
    [foldedKey],
  );
  const effectiveHiddenSet = React.useMemo<ReadonlySet<RequestColumnId>>(() => {
    if (autoFoldedColumns.size === 0) return userHiddenSet;
    if (userHiddenSet.size === 0) return autoFoldedColumns;
    const merged = new Set(userHiddenSet);
    for (const id of autoFoldedColumns) merged.add(id);
    return merged;
  }, [userHiddenSet, autoFoldedColumns]);

  const hiddenColumnsAttr = React.useMemo(
    () => [...effectiveHiddenSet].join(' '),
    [effectiveHiddenSet],
  );
  const seamColumnsAttr = React.useMemo(
    () => resolveSeamColumns(effectiveHiddenSet, columnOrder).join(' '),
    [effectiveHiddenSet, columnOrder],
  );
  const resizeEdges = React.useMemo(
    () => resolveResizeEdges(columnOrder, effectiveHiddenSet),
    [columnOrder, effectiveHiddenSet],
  );
  const resizeRef = React.useRef({ edges: resizeEdges, excluded: effectiveHiddenSet });
  resizeRef.current = { edges: resizeEdges, excluded: effectiveHiddenSet };

  // The selection track opens only while a choice is under way; at rest its width goes to the data.
  const chrome = React.useMemo(() => ({ ...LIST_GRID_CHROME, isSelectionClosed: !isSelecting }), [isSelecting]);
  // The row lays out the widths with a wide list's spare room; the widths themselves, which the
  // grips, the saved preference and an exported sheet read, stay the operator's.
  const laidOutWidths = React.useMemo(() => withSpareRoom(colWidths, spareRoom), [colWidths, spareRoom]);
  const gridGap = Math.round(spareRoom.gap * scale);
  const gridPadInline = Math.round(spareRoom.padInline * scale);
  const gridTemplate = React.useMemo(
    () => buildGridTemplateColumns(laidOutWidths, chrome, effectiveHiddenSet, columnOrder, scale),
    [laidOutWidths, chrome, effectiveHiddenSet, columnOrder, scale],
  );
  const gridMinWidth = React.useMemo(
    () => Math.round(computeGridMinWidth(laidOutWidths, spareRoom.gap, spareRoom.padInline, chrome, effectiveHiddenSet) * scale),
    [laidOutWidths, spareRoom, chrome, effectiveHiddenSet, scale],
  );
  const resizeGrips = React.useMemo<ReadonlyMap<RequestColumnId, RequestColumnGrip>>(() => {
    const grips = new Map<RequestColumnId, RequestColumnGrip>();
    for (const colId of resizeEdges.keys()) {
      grips.set(colId, requestColumnGrip(colId, colWidths, effectiveHiddenSet, measuredWidth));
    }
    return grips;
  }, [resizeEdges, colWidths, effectiveHiddenSet, measuredWidth]);

  // Keep refs synchronized after commit (never during render), reconcile responsive folding
  // before paint so hiding a column immediately unfolds newly fitting columns in the same frame,
  // and run the single-move FLIP glide once tracks have settled.
  React.useLayoutEffect(() => {
    latestRef.current = {
      widths: parsed.widths,
      hidden: hiddenColumns,
      order: columnOrder,
      isReady,
      isLoaded,
    };
    widthsRef.current = parsed.widths;
    userHiddenRef.current = userHiddenSet;

    const width = streamWidth.current;
    const nextFoldedKey = [...foldRequestColumns(width === null ? null : width / scaleRef.current, parsed.widths, userHiddenSet)].join(' ');
    if (nextFoldedKey !== foldedKey) {
      setFoldedKey(nextFoldedKey);
      return;
    }

    const previous = pendingMotionPositionsRef.current;
    if (!previous) return;
    pendingMotionPositionsRef.current = null;
    cancelColumnAnimations(activeColumnAnimationsRef.current);
    activeColumnAnimationsRef.current = [];
    const stream = streamNodeRef.current;
    if (!stream || isMotionReduced()) return;
    activeColumnAnimationsRef.current = animateColumnGlide(stream, previous);
  }, [
    parsed.widths,
    hiddenColumns,
    columnOrder,
    isReady,
    isLoaded,
    colWidths,
    userHiddenSet,
    foldedKey,
    effectiveDoc,
    gridTemplate,
    hiddenColumnsAttr,
  ]);

  /** Where one column's grip may take it, from the committed layout. */
  const resizeLimits = React.useCallback((colId: RequestColumnId) => {
    const widths = latestRef.current.widths;
    const { edges, excluded } = resizeRef.current;
    const width = streamWidth.current;
    const grip = requestColumnGrip(colId, widths, excluded, width === null ? null : width / scaleRef.current);
    return {
      width: grip.start,
      // Moving toward inline-start widens a leading grip; physical travel reverses in RTL.
      direction: (edges.get(colId) === 'start' ? -1 : 1) * inlineSign,
      min: grip.min,
      max: grip.max,
    };
  }, [inlineSign]);

  const handleResizeStart = React.useCallback(
    (colId: RequestColumnId, e: React.PointerEvent<HTMLSpanElement>) => {
      e.preventDefault();
      e.stopPropagation();
      const target = e.currentTarget;
      target.setPointerCapture(e.pointerId);

      const { width: startWidth, direction, min, max } = resizeLimits(colId);
      const startX = e.clientX;
      let latestWidth = startWidth;
      setDragWidth({ colId, width: latestWidth });

      const onPointerMove = (moveEvent: PointerEvent) => {
        const travel = (moveEvent.clientX - startX) / scaleRef.current;
        latestWidth = Math.round(Math.min(max, Math.max(min, startWidth + direction * travel)));
        setDragWidth({ colId, width: latestWidth });
      };

      const onPointerUp = (upEvent: PointerEvent) => {
        try {
          target.releasePointerCapture(upEvent.pointerId);
        } catch {}
        target.removeEventListener('pointermove', onPointerMove);
        target.removeEventListener('pointerup', onPointerUp);
        target.removeEventListener('pointercancel', onPointerUp);

        setDragWidth(null);
        if (latestWidth === startWidth) return;
        const current = latestRef.current;
        const nextWidths = { ...current.widths, [colId]: latestWidth };
        void commitDoc(serializeUsageEventsColumns(nextWidths, current.hidden, current.order));
      };

      target.addEventListener('pointermove', onPointerMove);
      target.addEventListener('pointerup', onPointerUp);
      target.addEventListener('pointercancel', onPointerUp);
    },
    [commitDoc, resizeLimits],
  );

  const handleResetColumn = React.useCallback(
    (colId: RequestColumnId) => {
      const current = latestRef.current;
      if (current.widths[colId] === undefined) return;
      const nextWidths = { ...current.widths };
      delete nextWidths[colId];
      void commitDoc(serializeUsageEventsColumns(nextWidths, current.hidden, current.order), { animate: true });
    },
    [commitDoc],
  );

  const handleResetAllWidths = React.useCallback(() => {
    const current = latestRef.current;
    if (Object.keys(current.widths).length === 0) return;
    void commitDoc(serializeUsageEventsColumns({}, current.hidden, current.order), { animate: true });
  }, [commitDoc]);

  const handleToggleColumn = React.useCallback(
    (colId: RequestColumnId, isVisible: boolean) => {
      const current = latestRef.current;
      const nextHidden = setRequestColumnHidden(current.hidden, colId, !isVisible);
      if (
        nextHidden.length === current.hidden.length
        && nextHidden.every((id, index) => id === current.hidden[index])
      ) {
        return;
      }
      void commitDoc(serializeUsageEventsColumns(current.widths, nextHidden, current.order), { animate: true });
    },
    [commitDoc],
  );

  const handleShowAllColumns = React.useCallback(() => {
    const current = latestRef.current;
    if (current.hidden.length === 0) return;
    void commitDoc(serializeUsageEventsColumns(current.widths, [], current.order), { animate: true });
  }, [commitDoc]);

  const handleMoveColumn = React.useCallback(
    (colId: RequestColumnId, targetId: RequestColumnId, side: DropSide) => {
      const current = latestRef.current;
      const nextOrder = moveRequestColumn(current.order, colId, targetId, side);
      if (nextOrder === current.order) return undefined;
      return commitDoc(serializeUsageEventsColumns(current.widths, current.hidden, nextOrder), { animate: true });
    },
    [commitDoc],
  );

  const handleStepColumn = React.useCallback(
    (colId: RequestColumnId, direction: -1 | 1) => {
      const current = latestRef.current;
      const nextOrder = stepRequestColumn(current.order, colId, direction);
      if (nextOrder === current.order) return undefined;
      return commitDoc(serializeUsageEventsColumns(current.widths, current.hidden, nextOrder), { animate: true });
    },
    [commitDoc],
  );

  const handleResetColumnOrder = React.useCallback(() => {
    const current = latestRef.current;
    if (isDefaultRequestColumnOrder(current.order)) return;
    void commitDoc(serializeUsageEventsColumns(current.widths, current.hidden, REQUEST_COLUMN_IDS), { animate: true });
  }, [commitDoc]);

  const handleResizeKeyDown = React.useCallback(
    (colId: RequestColumnId, e: React.KeyboardEvent) => {
      const current = latestRef.current;
      const { width: currentWidth, direction, min, max } = resizeLimits(colId);
      // The arrows move the grip, so on a left-edge grip the left arrow widens.
      const step = e.key === 'ArrowLeft' ? -10 : e.key === 'ArrowRight' ? 10 : 0;
      let nextWidth: number | null = null;
      if (step !== 0) {
        e.preventDefault();
        nextWidth = Math.min(max, Math.max(min, currentWidth + direction * step));
        if (nextWidth === currentWidth) nextWidth = null;
      } else if (e.key === 'Enter' || e.key === 'Escape') {
        handleResetColumn(colId);
        return;
      }
      if (nextWidth !== null) {
        e.preventDefault();
        const nextWidths = { ...current.widths, [colId]: nextWidth };
        void commitDoc(serializeUsageEventsColumns(nextWidths, current.hidden, current.order));
      }
    },
    [commitDoc, handleResetColumn, resizeLimits],
  );

  return {
    isReady,
    isStacked,
    colWidths,
    orderedColumns,
    columnOrder,
    hiddenColumns,
    userHiddenSet,
    autoFoldedColumns,
    visibleCount: REQUEST_COLUMNS.length - hiddenColumns.length,
    totalCount: REQUEST_COLUMNS.length,
    gridTemplate,
    gridMinWidth,
    gridGap,
    gridPadInline,
    hiddenColumnsAttr,
    seamColumnsAttr,
    resizeEdges,
    resizeGrips,
    isResizing: dragWidth !== null,
    streamRef,
    hasCustomWidths: Object.keys(parsed.widths).length > 0,
    hasHiddenColumns: hiddenColumns.length > 0,
    hasCustomOrder: !isDefaultRequestColumnOrder(columnOrder),
    handleToggleColumn,
    handleShowAllColumns,
    handleMoveColumn,
    handleStepColumn,
    handleResetColumnOrder,
    handleResizeStart,
    handleResetColumn,
    handleResetAllWidths,
    handleResizeKeyDown,
  };
}
