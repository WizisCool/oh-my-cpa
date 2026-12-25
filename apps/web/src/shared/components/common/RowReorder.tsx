import React from 'react';
import { useDirection } from '../ui/direction';
import { cn } from '@/shared/lib/utils';
import {
  DndContext,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type CollisionDetection,
  type DragEndEvent,
  type Modifier,
} from '@dnd-kit/core';
import { SortableContext, rectSortingStrategy, useSortable, verticalListSortingStrategy } from '@dnd-kit/sortable';
import { useSortableMotion } from '../../hooks/useSortableMotion';
import { HolderOutlined } from '../icons';
import { Tooltip } from './Tooltip';
import { useT } from '../../i18n';
import { applyKeyOrder, moveKey, nearestSlot, type DropSide } from '../../types/displayOrder';

/** A list runs one way; a grid of cards wraps, so a card travels both ways inside it. */
export type ReorderLayout = 'list' | 'grid';

interface ReorderState {
  isEnabled: boolean;
  layout: ReorderLayout;
  /** A row is in hand: its place belongs to the drag until it is let go. */
  isHeld: boolean;
  onStep: (key: string, direction: -1 | 1) => void;
}

const ReorderContext = React.createContext<ReorderState>({ isEnabled: false, layout: 'list', isHeld: false, onStep: () => undefined });

/** The list runs one way and has two ends: a row travels up or down, and no further than the list. */
const alongTheList: Modifier = ({ transform, draggingNodeRect, containerNodeRect }) => {
  if (!draggingNodeRect || !containerNodeRect) return { ...transform, x: 0 };
  const top = containerNodeRect.top - draggingNodeRect.top;
  const bottom = containerNodeRect.bottom - draggingNodeRect.bottom;
  return { ...transform, x: 0, y: Math.min(Math.max(transform.y, top), bottom) };
};
/** A grid wraps its cards into rows, so a card travels both ways, and no further than the grid. */
const withinTheGrid: Modifier = ({ transform, draggingNodeRect, containerNodeRect }) => {
  if (!draggingNodeRect || !containerNodeRect) return transform;
  const clamp = (value: number, low: number, high: number) => Math.min(Math.max(value, low), high);
  return {
    ...transform,
    x: clamp(transform.x, containerNodeRect.left - draggingNodeRect.left, containerNodeRect.right - draggingNodeRect.right),
    y: clamp(transform.y, containerNodeRect.top - draggingNodeRect.top, containerNodeRect.bottom - draggingNodeRect.bottom),
  };
};
const MODIFIERS: Record<ReorderLayout, Modifier[]> = { list: [alongTheList], grid: [withinTheGrid] };
const STRATEGIES = { list: verticalListSortingStrategy, grid: rectSortingStrategy } as const;

/** Blocks of mixed heights held by their head go by top edges (see `nearestSlot`). */
const slotCollision: CollisionDetection = ({ active, collisionRect, droppableRects, droppableContainers }) => {
  const spans = droppableContainers.flatMap((container) => {
    const rect = droppableRects.get(container.id);
    return rect ? [{ key: String(container.id), top: rect.top, bottom: rect.bottom }] : [];
  });
  const key = nearestSlot(String(active.id), spans, collisionRect.top);
  const container = droppableContainers.find((entry) => String(entry.id) === key);
  return container ? [{ id: container.id, data: { droppableContainer: container } }] : [];
};
const COLLISIONS = { center: closestCenter, slot: slotCollision } as const;

export interface RowReorderProps {
  /** The rows' keys in the order they are drawn. */
  items: readonly string[];
  /** False while the list is in an order the operator did not set, such as a column sort. */
  isEnabled: boolean;
  /** Where a dropped row landed: beside `target`, on the side it was moved towards. */
  onMove: (key: string, target: string, side: DropSide) => void;
  /** A keyboard move from the focused handle, one place earlier or later; only past a drawn row. */
  onStep: (key: string, direction: -1 | 1) => void;
  /** `grid` for wrapped cards: they move both ways, and every arrow key steps a card. */
  layout?: ReorderLayout;
  /** `slot` for blocks of mixed heights held by their head, such as whole sections. */
  collision?: keyof typeof COLLISIONS;
  children: React.ReactNode;
}

/**
 * Rows the operator reorders from a handle, sorted live: the row in hand follows the pointer, the
 * others make room as it passes them, and the drop keeps the order on screen. Only the handle starts
 * a drag, so pointing at, clicking or selecting text in a row never rearranges anything. A focused
 * handle moves its row a place with the arrow keys.
 */
export function RowReorder({ items, isEnabled, onMove, onStep, layout = 'list', collision = 'center', children }: RowReorderProps) {
  const sensors = useSensors(useSensor(PointerSensor, { activationConstraint: { distance: 4 } }));
  const ids = React.useMemo(() => [...items], [items]);
  // Held rows are moved by the pointer's own transforms; the list's animation has to keep out of
  // their way until they are let go, or the two write the same transform.
  const [isHeld, setIsHeld] = React.useState(false);

  const handleStart = () => {
    document.body.classList.add('is-row-dragging');
    setIsHeld(true);
  };
  const finish = () => {
    document.body.classList.remove('is-row-dragging');
    setIsHeld(false);
  };
  const handleEnd = ({ active, over }: DragEndEvent) => {
    finish();
    if (!over || over.id === active.id) return;
    const from = ids.indexOf(String(active.id));
    const to = ids.indexOf(String(over.id));
    if (from < 0 || to < 0) return;
    onMove(String(active.id), String(over.id), from < to ? 'after' : 'before');
  };

  // A step past the last drawn row would move it among rows a fold or filter hides, out of view and
  // out of focus, so a step only ever trades places with a drawn neighbour.
  const step = React.useCallback((key: string, direction: -1 | 1) => {
    const index = ids.indexOf(key);
    if (index >= 0 && ids[index + direction] !== undefined) onStep(key, direction);
  }, [ids, onStep]);
  const value = React.useMemo(() => ({ isEnabled, layout, isHeld, onStep: step }), [isEnabled, layout, isHeld, step]);
  return (
    <DndContext sensors={sensors} collisionDetection={COLLISIONS[collision]} modifiers={MODIFIERS[layout]} onDragStart={handleStart} onDragEnd={handleEnd} onDragCancel={finish}>
      <SortableContext items={ids} strategy={STRATEGIES[layout]} disabled={!isEnabled}>
        <ReorderContext.Provider value={value}>{children}</ReorderContext.Provider>
      </SortableContext>
    </DndContext>
  );
}

/**
 * The rows in the order to draw them, and the move a drop makes.
 *
 * A drop has to show the new order in the same frame the drag lets go of the rows, or they slide back
 * to their old places and then jump to the new ones when the stored order arrives a tick later. So
 * the order the drop chose is held here until the list it was made from changes (the stored order
 * has arrived) or the write settles (it may have been refused and rolled back).
 */
export function useReorderList<T>(
  items: readonly T[],
  keyOf: (item: T) => string,
  onMove: (key: string, target: string, side: DropSide) => unknown,
): {
  ordered: readonly T[];
  move: (key: string, target: string, side: DropSide) => void;
  /** A keyboard step: past the neighbour in the drawn order, one place earlier or later. */
  step: (key: string, direction: -1 | 1) => void;
} {
  const signature = items.map(keyOf).join('\u0000');
  const [pending, setPending] = React.useState<{ signature: string; keys: readonly string[] } | null>(null);
  const held = pending?.signature === signature ? pending : null;
  const ordered = React.useMemo(() => (held ? applyKeyOrder(items, keyOf, held.keys) : items), [held, items, keyOf]);
  const move = (key: string, target: string, side: DropSide) => {
    const keys = ordered.map(keyOf);
    const next = moveKey(keys, key, target, side);
    if (next === keys) return;
    const hold = { signature, keys: next };
    setPending(hold);
    void Promise.resolve(onMove(key, target, side)).finally(() => setPending((current) => (current === hold ? null : current)));
  };
  const step = (key: string, direction: -1 | 1) => {
    const index = ordered.findIndex((item) => keyOf(item) === key);
    const neighbour = ordered[index + direction];
    if (index >= 0 && neighbour !== undefined) move(key, keyOf(neighbour), direction < 0 ? 'before' : 'after');
  };
  return { ordered, move, step };
}

export interface ReorderRow {
  /** Spread on the row: its node, its travel and whether it is the row in hand. */
  row: {
    ref: (element: HTMLElement | null) => void;
    style?: React.CSSProperties;
    'data-reorder-key': string;
    'data-dragging'?: 'true';
  };
  /** Passed to the row's `ReorderHandle`. */
  handle: ReorderHandleProps;
  /** A row of this list is in hand; the list's own animation waits until it is let go. */
  isHeld: boolean;
}

/** One row's part in the reorder: the row's props and its handle's. */
export function useReorderRow(key: string): ReorderRow {
  const { isEnabled, layout, isHeld, onStep } = React.useContext(ReorderContext);
  const motion = useSortableMotion();
  const { setNodeRef, setActivatorNodeRef, listeners, transform, transition, isDragging } = useSortable({ id: key, disabled: !isEnabled, ...motion });
  const style: React.CSSProperties | undefined = transform || transition
    ? { transform: transform ? `translate3d(${layout === 'grid' ? Math.round(transform.x) : 0}px, ${Math.round(transform.y)}px, 0)` : undefined, transition }
    : undefined;
  return {
    row: {
      ref: setNodeRef,
      style,
      'data-reorder-key': key,
      'data-dragging': isDragging ? 'true' : undefined,
    },
    handle: {
      isEnabled,
      layout,
      isDragging,
      activatorRef: setActivatorNodeRef,
      onPointerDown: listeners?.onPointerDown as React.PointerEventHandler | undefined,
      onStep: (direction) => onStep(key, direction),
    },
    isHeld,
  };
}

export interface ReorderHandleProps {
  isEnabled: boolean;
  /** A grid card steps with every arrow key; a list row with up and down. */
  layout?: ReorderLayout;
  isDragging: boolean;
  activatorRef: (element: HTMLElement | null) => void;
  onPointerDown?: React.PointerEventHandler;
  onStep: (direction: -1 | 1) => void;
}

/**
 * The grip a row is dragged by. On a wide screen it takes no width: it is a strip along the row's
 * leading edge that stays out of sight until the pointer reaches that edge, or the keyboard focuses
 * it, so a list that is rarely rearranged does not carry a column of grips. `inline` is the phone's
 * form, where no pointer can reveal it: a glyph at the end of the row's controls.
 */
export function ReorderHandle({
  isEnabled, layout = 'list', isDragging, activatorRef, onPointerDown, onStep, name, variant = 'edge', className,
}: ReorderHandleProps & { name: string; variant?: 'edge' | 'inline'; className?: string }) {
  const t = useT();
  const direction = useDirection();
  if (!isEnabled) return null;
  const steps: Record<string, -1 | 1> = layout === 'grid'
    ? { ArrowUp: -1, ArrowLeft: direction === 'rtl' ? 1 : -1, ArrowDown: 1, ArrowRight: direction === 'rtl' ? -1 : 1 }
    : { ArrowUp: -1, ArrowDown: 1 };
  const button = (
    <button
      type="button"
      ref={activatorRef}
      className={cn('reorder-handle', `is-${variant}`, isDragging && 'is-active', className)}
      aria-label={`${t('common.reorder_handle')}: ${name}`}
      aria-keyshortcuts={Object.keys(steps).join(' ')}
      onPointerDown={onPointerDown}
      onKeyDown={(event) => {
        const direction = steps[event.key];
        if (direction === undefined) return;
        event.preventDefault();
        onStep(direction);
      }}
      onClick={(event) => event.stopPropagation()}
      data-reorder-handle
    >
      <HolderOutlined aria-hidden="true" />
    </button>
  );
  return isDragging ? button : <Tooltip title={t('common.reorder_handle')}>{button}</Tooltip>;
}

/**
 * A table whose rows are rendered through a shared `DataTable` row wrapper cannot hand the
 * handle's props directly to the cell that draws it, so the row publishes them here and the cell
 * reads them.
 */
export const RowHandleContext = React.createContext<ReorderHandleProps | null>(null);

/** The handle of the row this cell is in; nothing outside a reorderable row. */
export function RowContextHandle({ name, variant, className }: { name: string; variant?: 'edge' | 'inline'; className?: string }) {
  const handle = React.useContext(RowHandleContext);
  return handle ? <ReorderHandle {...handle} name={name} variant={variant} className={className} /> : null;
}
