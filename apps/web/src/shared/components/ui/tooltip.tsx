import * as React from 'react';
import { useDirection } from './direction';
import { Tooltip as TooltipPrimitive } from '@base-ui/react/tooltip';
import {
  CORRIDOR_BACKTRACK_PX,
  createHoverCorridor,
  distanceToPopup,
  isPointInHoverCorridor,
  isPointInRect,
  isPointInTrough,
  isPositionedPopup,
  MAX_CORRIDOR_TRANSIT_MS,
  type CorridorPoint,
  type HoverCorridorSnapshot,
} from '@/shared/components/common/tooltipCorridor';
import { hasOpenPopup, hoverIntentDelay, noteHintClosed, repeatsVisibleText } from '@/shared/components/common/tooltipIntent';
import { EffortTag } from '@/shared/components/common/Tag';
import { readTipCard, type TipCard, type TipTone } from '@/shared/components/common/tipCard';
import { OVERLAY_Z } from '@/shared/components/ui/overlay-z';
import { cn } from '@/shared/lib/utils';

export const DEFAULT_TOOLTIP_DELAY_MS = 350;
/**
 * Two-column structured `TipCard` popups need wider breathing room than single-column prose hints
 * so label/value rows (task triggers + timestamps, reset credits, model IDs) fit on one line while
 * short cards still hug their content. Shared across every tooltip surface so routes stay aligned.
 */
export const TIP_CARD_POPUP_CLASS = 'max-w-[min(420px,calc(100vw-24px))] px-3 py-2';
/**
 * The exit grace every hint keeps after the pointer leaves its trigger, and the one a browsing card
 * has always kept. It is what lets a slow pointer cross the gap into the popup instead of losing
 * the hint on the way (WCAG 2.1 SC 1.4.13, Hoverable); the hint then stays while the pointer is on
 * it and closes this long after leaving both.
 */
export const TOOLTIP_HOVER_GRACE_MS = 160;
/** Delay applied to a sibling trigger while an open tooltip owns the pointer or holds an interactive dialog. */
export const TOOLTIP_PROTECTED_SWITCH_MS = TOOLTIP_HOVER_GRACE_MS + 40;
export const DEFAULT_TOOLTIP_CLOSE_DELAY_MS = TOOLTIP_HOVER_GRACE_MS;
export const DEFAULT_TOOLTIP_TIMEOUT_MS = 400;

export interface TooltipActiveRegistration {
  isValid?: () => boolean;
  /** True for control-surface popups (`Tooltip isInteractive`) that must not be preempted in 0ms. */
  isInteractive?: boolean;
  /** True when the pointer at `(x, y)` is inside this tooltip's popup or active hover corridor. */
  isPointerProtected?: (x: number, y: number) => boolean;
}

export interface TooltipGroupContextValue {
  delay: number;
  closeDelay: number;
  timeout: number;
  isWarm: () => boolean;
  /** True when another active tooltip in the group owns the pointer at `(x, y)`. */
  isPointerProtected: (x: number, y: number, excludeId?: string) => boolean;
  /** True when another active tooltip in the group is an interactive dialog surface. */
  hasActiveInteractive: (excludeId?: string) => boolean;
  noteOpen: (id: string, close: () => void, meta?: (() => boolean) | TooltipActiveRegistration) => void;
  noteClose: (id: string) => void;
}

const TooltipGroupContext = React.createContext<TooltipGroupContextValue | null>(null);

export function useTooltipGroup(): TooltipGroupContextValue | null {
  return React.useContext(TooltipGroupContext);
}

export interface NestedTooltipHostValue {
  registerPopup: (element: HTMLElement) => () => void;
  onNestedPointerEnter: () => void;
  onNestedPointerLeave: () => void;
}

const NestedTooltipHostContext = React.createContext<NestedTooltipHostValue | null>(null);

export function useNestedTooltipHost(): NestedTooltipHostValue | null {
  return React.useContext(NestedTooltipHostContext);
}

const interactiveTooltipHosts = new WeakMap<HTMLElement, NestedTooltipHostValue>();

/**
 * Registers an interactive browsing card's popup DOM node so document-delegated hints triggered
 * inside it can attach to the same nested-popup ownership lifecycle as `NestedTooltipScope`.
 */
export function registerInteractiveTooltipHost(element: HTMLElement, host: NestedTooltipHostValue): () => void {
  interactiveTooltipHosts.set(element, host);
  return () => {
    if (interactiveTooltipHosts.get(element) === host) {
      interactiveTooltipHosts.delete(element);
    }
  };
}

/**
 * Hints named inside a control-surface popup (`Tooltip isInteractive`) belong to that popup, not
 * to the page's group: in the group, opening one would close the card that holds it.
 */
export function NestedTooltipScope({
  host = null,
  children,
}: {
  host?: NestedTooltipHostValue | null;
  children: React.ReactNode;
}) {
  return (
    <TooltipGroupContext.Provider value={null}>
      <NestedTooltipHostContext.Provider value={host}>
        {children}
      </NestedTooltipHostContext.Provider>
    </TooltipGroupContext.Provider>
  );
}

/**
 * Root provider that coordinates Base UI's `FloatingDelayGroup` and OMC's intent-gated tooltip
 * wrappers so hovering across adjacent toolbar controls shares one warmup window without
 * redundant waits, while keeping per-mount state isolated across tests.
 */
function TooltipProvider({
  delay = DEFAULT_TOOLTIP_DELAY_MS,
  closeDelay = DEFAULT_TOOLTIP_CLOSE_DELAY_MS,
  timeout = DEFAULT_TOOLTIP_TIMEOUT_MS,
  children,
}: TooltipPrimitive.Provider.Props) {
  const activeRef = React.useRef<{
    id: string;
    close: () => void;
    isValid?: () => boolean;
    isInteractive?: boolean;
    isPointerProtected?: (x: number, y: number) => boolean;
  } | null>(null);
  const isWarmRef = React.useRef(false);
  const cooldownTimerRef = React.useRef<number | undefined>(undefined);

  const clearCooldown = React.useCallback(() => {
    if (cooldownTimerRef.current !== undefined) {
      window.clearTimeout(cooldownTimerRef.current);
      cooldownTimerRef.current = undefined;
    }
  }, []);

  React.useEffect(() => () => {
    clearCooldown();
    activeRef.current = null;
    isWarmRef.current = false;
  }, [clearCooldown]);

  const groupValue = React.useMemo<TooltipGroupContextValue>(() => {
    const readValidActive = () => {
      const active = activeRef.current;
      if (!active) return null;
      if (active.isValid && !active.isValid()) {
        activeRef.current = null;
        isWarmRef.current = false;
        clearCooldown();
        active.close();
        return null;
      }
      return active;
    };
    return {
      delay,
      closeDelay,
      timeout,
      isWarm: () => {
        if (readValidActive()) return true;
        return isWarmRef.current;
      },
      isPointerProtected: (x, y, excludeId) => {
        const active = readValidActive();
        if (!active || active.id === excludeId) return false;
        return active.isPointerProtected?.(x, y) ?? false;
      },
      hasActiveInteractive: (excludeId) => {
        const active = readValidActive();
        if (!active || active.id === excludeId) return false;
        return Boolean(active.isInteractive);
      },
      noteOpen: (id, close, meta) => {
        clearCooldown();
        const prev = activeRef.current;
        const normalized = typeof meta === 'function' ? { isValid: meta } : meta;
        activeRef.current = {
          id,
          close,
          isValid: normalized?.isValid,
          isInteractive: normalized?.isInteractive,
          isPointerProtected: normalized?.isPointerProtected,
        };
        isWarmRef.current = true;
        if (prev && prev.id !== id) {
          prev.close();
        }
      },
      noteClose: (id) => {
        // Only start the cooldown when releasing the currently active registration;
        // if the provider already tore down (or another tooltip is active), do nothing.
        if (activeRef.current?.id !== id) {
          return;
        }
        activeRef.current = null;
        clearCooldown();
        if (timeout > 0) {
          isWarmRef.current = true;
          cooldownTimerRef.current = window.setTimeout(() => {
            cooldownTimerRef.current = undefined;
            if (activeRef.current === null) {
              isWarmRef.current = false;
            }
          }, timeout);
        } else {
          isWarmRef.current = false;
        }
      },
    };
  }, [clearCooldown, closeDelay, delay, timeout]);

  return (
    <TooltipGroupContext.Provider value={groupValue}>
      <TooltipPrimitive.Provider delay={delay} closeDelay={closeDelay} timeout={timeout}>
        {children}
      </TooltipPrimitive.Provider>
    </TooltipGroupContext.Provider>
  );
}

function TooltipRoot<Payload = unknown>({
  open: controlledOpen,
  disabled,
  onOpenChange,
  actionsRef: callerActionsRef,
  ...props
}: TooltipPrimitive.Root.Props<Payload>) {
  const group = useTooltipGroup();
  const id = React.useId();
  const localActionsRef = React.useRef<TooltipPrimitive.Root.Actions | null>(null);
  const wasOpenRef = React.useRef(false);
  const isControlledShown = controlledOpen === true && !disabled;

  const actionsRef = React.useMemo<React.RefObject<TooltipPrimitive.Root.Actions | null>>(
    () => ({
      get current() {
        return localActionsRef.current;
      },
      set current(value) {
        localActionsRef.current = value;
        if (callerActionsRef) {
          callerActionsRef.current = value;
        }
      },
    }),
    [callerActionsRef],
  );

  const cleanupRef = React.useRef({ group, id });
  React.useLayoutEffect(() => {
    cleanupRef.current = { group, id };
  }, [group, id]);

  // Synchronize committed visibility for controlled callers without registering disabled roots.
  React.useLayoutEffect(() => {
    if (controlledOpen === undefined) return;
    if (isControlledShown && !wasOpenRef.current) {
      wasOpenRef.current = true;
      group?.noteOpen(id, () => localActionsRef.current?.close());
    } else if (!isControlledShown && wasOpenRef.current) {
      wasOpenRef.current = false;
      group?.noteClose(id);
      noteHintClosed();
    }
  }, [controlledOpen, isControlledShown, group, id]);

  React.useEffect(() => () => {
    if (wasOpenRef.current) {
      wasOpenRef.current = false;
      cleanupRef.current.group?.noteClose(cleanupRef.current.id);
    }
  }, []);

  return (
    <TooltipPrimitive.Root
      {...props}
      open={controlledOpen}
      disabled={disabled}
      actionsRef={actionsRef}
      onOpenChange={(nextOpen, details) => {
        onOpenChange?.(nextOpen, details);
        if (controlledOpen !== undefined || details.isCanceled) return;
        if (nextOpen) {
          wasOpenRef.current = true;
          group?.noteOpen(id, () => localActionsRef.current?.close());
        } else if (wasOpenRef.current) {
          wasOpenRef.current = false;
          group?.noteClose(id);
          noteHintClosed();
        }
      }}
    />
  );
}

const TooltipTrigger = TooltipPrimitive.Trigger;

export interface TooltipContentProps extends Omit<TooltipPrimitive.Popup.Props, 'className'> {
  side?: TooltipPrimitive.Positioner.Props['side'];
  align?: TooltipPrimitive.Positioner.Props['align'];
  sideOffset?: number;
  anchor?: TooltipPrimitive.Positioner.Props['anchor'];
  /**
   * The popup takes pointer events, so the pointer can move from the trigger into it to read,
   * select and copy the hint (WCAG 2.1 SC 1.4.13, Hoverable). Only a readout that follows the
   * pointer and must not block the marks beneath it opts out.
   */
  interactive?: boolean;
  className?: string;
}

function TooltipContent({
  side = 'top',
  align = 'center',
  sideOffset = 6,
  anchor,
  interactive = true,
  className,
  children,
  ...props
}: TooltipContentProps) {
  return (
    <TooltipPrimitive.Portal>
      <TooltipPrimitive.Positioner
        anchor={anchor}
        side={side}
        align={align}
        sideOffset={sideOffset}
        collisionPadding={12}
        style={{ zIndex: OVERLAY_Z.tooltip }}
        className={cn(!interactive && 'pointer-events-none')}
      >
        <TooltipPrimitive.Popup
          data-slot="tooltip"
          className={cn(
            'omc-float-surface max-w-[min(340px,calc(100vw-24px))] rounded-md bg-popover px-2.5 py-1.5 text-caption leading-tight text-popover-foreground shadow-float break-words',
            className,
          )}
          {...props}
        >
          {children}
        </TooltipPrimitive.Popup>
      </TooltipPrimitive.Positioner>
    </TooltipPrimitive.Portal>
  );
}

export interface TooltipReadoutRow {
  key?: string;
  name?: React.ReactNode;
  color?: string;
  /** A brand's own artwork ahead of the name, in the place a swatch would take. */
  mark?: React.ReactNode;
  indicator?: 'dot' | 'line' | 'dashed';
  value: React.ReactNode;
  share?: React.ReactNode;
  note?: React.ReactNode;
  isTotal?: boolean;
  tone?: TipTone;
  /** A name rather than a figure (a model alias, a time range): it may wrap instead of overflowing. */
  isText?: boolean;
  /** A machine identifier or code token (e.g. a model id): drawn in the mono role. */
  isMono?: boolean;
  /** A share (0-100) drawn as a bar under the row; `color` is the fill, the secondary ink without one. */
  meter?: { value: number; color?: string };
}

export interface TooltipReadoutProps {
  heading?: React.ReactNode;
  rows?: readonly TooltipReadoutRow[];
  /** Quiet sentences under the rows: how the figures were derived, or a caveat. */
  notes?: readonly React.ReactNode[];
  footer?: React.ReactNode;
  /**
   * The row the reader is pointing at in the mark beneath, by `key`: the other contributors step
   * back to the hint ink, so the one under the pointer reads first without the rest leaving.
   */
  activeKey?: string;
  /**
   * Makes the rows whose `key` is in `keys` buttons that choose that contributor, the way a chart
   * readout pinned by a tap lets a finger choose a series too thin to hit in the drawing.
   */
  pick?: TooltipReadoutPick;
  className?: string;
}

export interface TooltipReadoutPick {
  keys: ReadonlySet<string>;
  /** The contributor already chosen: its row is drawn picked up and pressed. */
  pressedKey?: string | null;
  onPick: (key: string) => void;
}

const VALUE_TONES: Record<TipTone, string> = {
  up: 'text-[var(--trend-up)]',
  down: 'text-[var(--trend-down)]',
  success: 'text-success',
  warn: 'text-warn',
  danger: 'text-danger',
  muted: 'text-fg-2 font-normal',
};

/**
 * The one layout for a tooltip that carries more than a single phrase: a heading, label/value rows
 * with the labels muted and the values tabular at the trailing edge, then quiet notes. Charts, heatmap cells,
 * rhythm and matrix grids, comparison badges and delegated `data-tip-card` hints all draw through it,
 * so facts are never strung together on one line with separators.
 */
function TooltipReadout({ heading, rows = [], notes, footer, activeKey, pick, className }: TooltipReadoutProps) {
  const direction = useDirection();
  const hasActive = activeKey !== undefined && rows.some((row) => row.key === activeKey);
  const hasNames = rows.some((row) => row.name !== undefined && row.name !== '');
  const hasSwatches = rows.some((row) => Boolean(row.color));
  const hasMeta = rows.some((row) => row.share !== undefined || row.note !== undefined);
  const shownNotes = (notes ?? []).filter((note) => note !== undefined && note !== null && note !== false && note !== '');

  return (
    <div dir={direction} data-slot="tooltip-readout" className={cn('flex flex-col gap-1.5 min-w-[120px]', className)}>
      {heading !== undefined && heading !== '' && (
        <div
          className={cn(
            'text-caption font-medium tabular-nums',
            rows.length > 0 || shownNotes.length > 0 || footer
              ? 'pb-1.5 text-fg-2 border-b-[length:var(--hairline)] border-b-float-rule'
              : 'text-foreground',
          )}
        >
          {heading}
        </div>
      )}
      {rows.length > 0 && <div className="flex flex-col gap-1.5">
        {rows.map((row, index) => {
          const indicator = row.indicator ?? 'dot';
          const isReceded = hasActive && !row.isTotal && row.key !== activeKey;
          const pickKey = pick && !row.isTotal && row.key !== undefined && pick.keys.has(row.key) ? row.key : undefined;
          const Row = pickKey === undefined ? 'div' : 'button';
          const line = (
            <Row
              key={row.key ?? index}
              {...(pickKey === undefined ? {} : {
                type: 'button' as const,
                'aria-pressed': pick?.pressedKey === pickKey,
                onClick: () => pick?.onPick(pickKey),
              })}
              className={cn(
                'flex gap-3 tabular-nums text-caption leading-tight',
                row.isText && row.mark === undefined ? 'items-baseline' : 'items-center',
                hasNames ? 'justify-between' : 'justify-start gap-2',
                row.isTotal && index > 0 && 'mt-0.5 pt-1 border-t-[length:var(--hairline)] border-t-float-rule',
                // A row a finger can choose is an item in an open menu: it grows to a control's
                // height, 4px inside the readout's edge with the concentric corner, and is lit when chosen.
                pickKey !== undefined && [
                  '-mx-2 min-h-7 cursor-pointer appearance-none rounded-md border-0 bg-transparent px-2 text-start outline-none',
                  'transition-[background-color,box-shadow] duration-[var(--motion-fast)]',
                  'hover:bg-hover focus-visible:shadow-focus',
                  'aria-pressed:bg-[var(--select-surface)] aria-pressed:shadow-selected',
                ],
              )}
            >
              {(hasNames || row.color) && (
                <span className={cn('inline-flex items-center gap-1.5', row.isText ? 'shrink-0' : 'min-w-0')}>
                  {row.mark}
                  {row.color ? (
                    indicator === 'dashed' ? (
                      <span
                        aria-hidden="true"
                        className="w-2.5 shrink-0 border-t-[1.5px] border-dashed"
                        style={{ borderColor: row.color }}
                      />
                    ) : indicator === 'line' ? (
                      <span
                        aria-hidden="true"
                        className="w-1 h-3 shrink-0 rounded-xs"
                        style={{ backgroundColor: row.color }}
                      />
                    ) : (
                      <span
                        aria-hidden="true"
                        className="size-2 shrink-0 rounded-xs"
                        style={{ backgroundColor: row.color }}
                      />
                    )
                  ) : hasSwatches ? (
                    <span aria-hidden="true" className="size-2 shrink-0 opacity-0" />
                  ) : null}
                  {row.name !== undefined && (
                    <span
                      className={cn(
                        row.isText ? 'max-w-[196px] truncate' : 'min-w-0 truncate',
                        row.isTotal || isReceded ? 'text-muted-foreground' : hasSwatches || row.mark !== undefined ? 'text-foreground' : 'text-fg-2',
                        row.isTotal && 'font-medium',
                      )}
                    >
                      {row.name}
                    </span>
                  )}
                </span>
              )}
              <span className={cn('inline-flex items-baseline gap-1.5', row.isText ? 'min-w-0 shrink' : 'shrink-0', hasNames && 'ms-auto')}>
                <span
                  dir={row.isMono ? 'ltr' : !row.isText ? 'auto' : undefined}
                  className={cn(
                    isReceded ? 'text-muted-foreground' : 'text-foreground',
                    row.isMono
                      ? cn('font-mono [overflow-wrap:anywhere]', direction === 'rtl' ? 'text-left' : 'text-right')
                      : row.isText
                        ? 'font-medium text-end [overflow-wrap:anywhere]'
                        : 'tabular-nums whitespace-nowrap',
                    row.tone && VALUE_TONES[row.tone],
                  )}
                >
                  {row.value}
                </span>
                {hasMeta && (row.share !== undefined || row.note !== undefined) && (
                  <span dir="auto" className="min-w-[4ch] text-end tabular-nums text-fg-2 whitespace-nowrap">
                    {row.share ?? row.note}
                  </span>
                )}
              </span>
            </Row>
          );
          if (!row.meter) return line;
          const share = Math.max(0, Math.min(100, row.meter.value));
          return (
            <div key={row.key ?? index} className="flex flex-col gap-1">
              {line}
              {/* The figure above reads the share, so the bar is hidden from assistive technology. */}
              <span aria-hidden="true" className="meter" style={{ background: 'var(--float-rule)' }}>
                <span className="meter-fill" style={{ width: `${share}%`, background: row.meter.color }} />
              </span>
            </div>
          );
        })}
      </div>}
      {shownNotes.length > 0 && (
        <div
          className={cn(
            'flex flex-col gap-0.5 text-caption leading-tight text-muted-foreground',
            // A note is the quiet last line of the figures it annotates, so a rule above it would
            // separate one reading in two. The card's footer already opens with a rule, which is
            // the one division a readout with controls needs.
            rows.length > 0 && footer === undefined && 'pt-1.5 border-t-[length:var(--hairline)] border-t-float-rule',
          )}
        >
          {shownNotes.map((note, index) => <p key={index} className="m-0">{note}</p>)}
        </div>
      )}
      {footer && (
        <div className="pt-1.5 border-t-[length:var(--hairline)] border-t-float-rule">
          {footer}
        </div>
      )}
    </div>
  );
}

// This layer is part of the console's first script and the icon catalogue is not. A page that hands
// over a mark has drawn it already, so by then the catalogue is there.
const CardMark = React.lazy(() => import('@/shared/components/LobeIcon').then((icons) => ({ default: icons.ProviderBrandIcon })));
// The caps come with the shell for the same reason.
const CardKeys = React.lazy(() => import('@/shared/components/common/Kbd').then(({ Kbd }) => ({ default: Kbd })));

/** Draws a serialised `TipCard` (see `shared/components/common/tipCard.ts`) with the shared readout. */
function TipCardView({ card, leadingRow, heading, footer }: {
  card: TipCard;
  leadingRow?: TooltipReadoutRow;
  /** A laid-out heading of the caller's own, such as one carrying the controls that browse the card. */
  heading?: React.ReactNode;
  footer?: React.ReactNode;
}) {
  return (
    <TooltipReadout
      heading={heading ?? card.heading}
      // A card's values are whatever a caller wrote, model names included, so they may wrap rather
      // than run past the popup; a row that says it is a figure is short enough never to.
      rows={[...(leadingRow ? [leadingRow] : []), ...(card.rows ?? []).map((row) => ({
        name: row.label,
        value: row.keys ? <React.Suspense fallback={row.value}><CardKeys keys={row.keys} /></React.Suspense>
          : row.efforts ? <span className="inline-flex flex-wrap justify-end gap-1">{row.efforts.map((effort) => <EffortTag key={effort} effort={effort} />)}</span> : row.value,
        tone: row.tone,
        color: row.color,
        mark: row.mark && (
          <React.Suspense fallback={<span aria-hidden="true" className="size-3.5 shrink-0" />}>
            <CardMark mark={row.mark} size={14} />
          </React.Suspense>
        ),
        share: row.share,
        isText: !row.isFigure,
        isMono: row.isMono,
        meter: row.meter,
      }))]}
      notes={(card.notes ?? []).filter((note): note is string => typeof note === 'string' && note !== '')}
      footer={footer}
    />
  );
}

interface DelegatedTipState {
  element: HTMLElement;
  describedBy: HTMLElement;
  host: NestedTooltipHostValue | null;
  text: string;
  card: TipCard | null;
  side: TooltipPrimitive.Positioner.Props['side'];
  isOpen: boolean;
}

const DELEGATED_SWITCH_DELAY_MS = 80;
/** The exit grace that lets the pointer cross from the trigger into the open card. */
const DELEGATED_EXIT_GRACE_MS = TOOLTIP_HOVER_GRACE_MS;

const DELEGATED_INTERACTIVE_SELECTOR =
  'button:not(:disabled):not([aria-disabled="true"]), a[href]:not([aria-disabled="true"]), input:not(:disabled), select:not(:disabled), textarea:not(:disabled), summary, [role="button"]:not([aria-disabled="true"]), [role="menuitem"]:not([aria-disabled="true"]), [role="option"]:not([aria-disabled="true"]), [role="tab"]:not([aria-disabled="true"]), [role="radio"]:not([aria-disabled="true"]), [role="switch"]:not(:disabled):not([aria-disabled="true"])';

const DELEGATED_FOCUS_OWNER_SELECTOR = [
  DELEGATED_INTERACTIVE_SELECTOR,
  'a[href]',
  '[role="link"]',
  '[role="checkbox"]',
  '[role="treeitem"]',
  '[role="gridcell"]',
  '[contenteditable="true"]',
  '[tabindex]:not([tabindex="-1"])',
].join(', ');

const INTERACTIVE_TOOLTIP_CARD_SELECTOR = '[data-slot="tooltip"][data-interactive="true"]';

function isOverflowing(element: HTMLElement): boolean {
  return element.scrollWidth > element.clientWidth + 1 || element.scrollHeight > element.clientHeight + 1;
}

/**
 * Single document-level delegated tooltip layer for `data-tip` and `data-tip-overflow` elements.
 * Replaces native browser `title` attributes across dense tables, badges, grids, and truncated labels
 * with zero per-cell React wrapper overhead.
 */
function DelegatedTooltipLayer() {
  const [target, setTarget] = React.useState<DelegatedTipState | null>(null);
  const popupId = React.useId();
  const popupRef = React.useRef<HTMLDivElement | null>(null);
  const nestedHostRef = React.useRef<NestedTooltipHostValue | null>(null);
  const nestedPopupCleanupRef = React.useRef<(() => void) | null>(null);
  const group = useTooltipGroup();
  const groupRef = React.useRef(group);
  React.useLayoutEffect(() => {
    groupRef.current = group;
  }, [group]);

  const syncNestedPopupRegistration = React.useCallback((popup: HTMLDivElement | null, host: NestedTooltipHostValue | null) => {
    nestedPopupCleanupRef.current?.();
    nestedPopupCleanupRef.current = popup && host ? host.registerPopup(popup) : null;
  }, []);

  const attachDelegatedPopup = React.useCallback((node: HTMLDivElement | null) => {
    popupRef.current = node;
    syncNestedPopupRegistration(node, nestedHostRef.current);
  }, [syncNestedPopupRegistration]);

  React.useLayoutEffect(() => {
    const host = target?.isOpen ? target.host : null;
    nestedHostRef.current = host;
    syncNestedPopupRegistration(popupRef.current, host);
    return () => {
      nestedHostRef.current = null;
      syncNestedPopupRegistration(null, null);
    };
  }, [syncNestedPopupRegistration, target]);

  React.useEffect(() => {
    let pending: ReturnType<typeof setTimeout> | undefined;
    let hovered: HTMLElement | null = null;
    let activeElement: HTMLElement | null = null;
    let activeHost: NestedTooltipHostValue | null = null;
    let focused: HTMLElement | null = null;
    let isShowing = false;
    let isGroupRegistered = false;
    // Whether the pointer is resting on the open card. Its own flag, because a pointer that
    // crossed the gap to reach the card has already left its trigger (`hovered` is null), and the
    // move that leaves the card again must still start the exit grace.
    let isOnPopup = false;
    let isNestedPointerActive = false;
    let hasLandedInPopup = false;
    let lastPoint: CorridorPoint | null = null;
    let lastTriggerPoint: CorridorPoint | null = null;
    let corridor: { snapshot: HoverCorridorSnapshot; startedAt: number; bestDistance: number } | null = null;
    let corridorExhausted = false;

    const cancel = () => {
      if (pending !== undefined) clearTimeout(pending);
      pending = undefined;
    };

    const releaseNestedPointer = () => {
      if (!isNestedPointerActive) return;
      isNestedPointerActive = false;
      activeHost?.onNestedPointerLeave();
    };

    const findTipElement = (node: EventTarget | null): HTMLElement | null => {
      if (!(node instanceof Element)) return null;
      return node.closest<HTMLElement>('[data-tip]');
    };

    const isInsidePopup = (node: EventTarget | null): boolean =>
      node instanceof Node && popupRef.current?.contains(node) === true;

    const findInteractiveHost = (element: HTMLElement): NestedTooltipHostValue | null => {
      const card = element.closest<HTMLElement>(INTERACTIVE_TOOLTIP_CARD_SELECTOR);
      return card ? (interactiveTooltipHosts.get(card) ?? null) : null;
    };

    const isInsideInteractiveCard = (element: HTMLElement): boolean =>
      element.closest(INTERACTIVE_TOOLTIP_CARD_SELECTOR) !== null;

    const isPointerProtected = (x: number, y: number): boolean => {
      if (!isShowing) return false;
      if (isOnPopup) return true;
      const popup = popupRef.current;
      if (!activeElement || !isPositionedPopup(popup)) return false;
      const triggerRect = activeElement.getBoundingClientRect();
      const popupRect = popup.getBoundingClientRect();
      if (isPointInRect({ x, y }, popupRect, 1)) return true;
      if (corridor) {
        return isPointInHoverCorridor({ x, y }, corridor.snapshot, triggerRect, popupRect);
      }
      if (!corridorExhausted && hovered === activeElement && !hasLandedInPopup && lastTriggerPoint) {
        return createHoverCorridor('approach', { x, y }, lastTriggerPoint, triggerRect, popupRect, popup.dataset.side) !== null;
      }
      return false;
    };

    const canShow = (element: HTMLElement): string | null => {
      const text = element.dataset.tip?.trim();
      if (!text || !element.isConnected) return null;
      if (hasOpenPopup(element)) return null;
      if (element.hasAttribute('data-tip-overflow')) {
        if (!isOverflowing(element)) return null;
      } else if (!element.dataset.tipCard && repeatsVisibleText(element, text)) {
        return null;
      }
      return text;
    };

    const resolveSide = (element: HTMLElement): TooltipPrimitive.Positioner.Props['side'] => {
      const raw = element.dataset.tipSide;
      if (raw === 'inline-end') return document.documentElement.dir === 'rtl' ? 'left' : 'right';
      if (raw === 'inline-start') return document.documentElement.dir === 'rtl' ? 'right' : 'left';
      if (raw === 'bottom' || raw === 'left' || raw === 'right' || raw === 'top') return raw;
      return 'top';
    };

    const hide = () => {
      const wasShowing = isShowing;
      const wasGroupRegistered = isGroupRegistered;
      cancel();
      releaseNestedPointer();
      isShowing = false;
      isGroupRegistered = false;
      isOnPopup = false;
      hasLandedInPopup = false;
      activeElement = null;
      activeHost = null;
      corridor = null;
      corridorExhausted = false;
      if (wasShowing) {
        if (wasGroupRegistered) groupRef.current?.noteClose(popupId);
        noteHintClosed();
        setTarget((prev) => (prev?.isOpen ? { ...prev, isOpen: false } : prev));
      }
    };

    const show = (element: HTMLElement, describedBy: HTMLElement = element) => {
      cancel();
      if (describedBy !== element && (!describedBy.isConnected || hasOpenPopup(describedBy))) {
        hide();
        return;
      }
      const text = canShow(element);
      // A target with nothing to add closes whatever hint the pointer came from.
      if (!text) {
        hide();
        return;
      }
      releaseNestedPointer();
      isShowing = true;
      isOnPopup = false;
      hasLandedInPopup = false;
      activeElement = element;
      const host = findInteractiveHost(element);
      activeHost = host;
      corridor = null;
      corridorExhausted = false;
      // Mirrors NestedTooltipScope for document-delegated hints: a trigger inside an interactive
      // browsing card belongs to that card, so opening it must not close the host via the outer group.
      if (isInsideInteractiveCard(element)) {
        if (isGroupRegistered) {
          isGroupRegistered = false;
          groupRef.current?.noteClose(popupId);
        }
      } else {
        isGroupRegistered = true;
        groupRef.current?.noteOpen(popupId, hide, {
          isValid: () => element.isConnected && describedBy.isConnected,
          isPointerProtected,
        });
      }
      setTarget({
        element,
        describedBy,
        host,
        text,
        card: readTipCard(element.dataset.tipCard),
        side: resolveSide(element),
        isOpen: true,
      });
    };

    const scheduleDeferredShow = (element: HTMLElement, delayMs: number) => {
      cancel();
      pending = setTimeout(() => {
        pending = undefined;
        if (hovered !== element) return;
        const point = lastPoint;
        if (point && !isInsideInteractiveCard(element) && groupRef.current?.isPointerProtected(point.x, point.y, popupId)) {
          scheduleDeferredShow(element, DELEGATED_EXIT_GRACE_MS);
          return;
        }
        show(element);
      }, delayMs);
    };

    const advanceOwnCorridor = (point: CorridorPoint, fromPopup: boolean): boolean => {
      if (!isShowing || focused || !activeElement || corridorExhausted) return false;
      const popup = popupRef.current;
      if (!isPositionedPopup(popup)) {
        corridor = null;
        return false;
      }
      const triggerRect = activeElement.getBoundingClientRect();
      const popupRect = popup.getBoundingClientRect();
      if (!corridor) {
        const snapshot = createHoverCorridor(
          fromPopup ? 'trough' : 'approach',
          point,
          lastTriggerPoint,
          triggerRect,
          popupRect,
          popup.dataset.side,
        );
        if (!snapshot) {
          corridorExhausted = true;
          return false;
        }
        corridor = {
          snapshot,
          startedAt: performance.now(),
          bestDistance: distanceToPopup(point, popupRect, snapshot.side),
        };
        return true;
      }
      if (!isPointInHoverCorridor(point, corridor.snapshot, triggerRect, popupRect)) {
        corridor = null;
        corridorExhausted = true;
        return false;
      }
      const dist = distanceToPopup(point, popupRect, corridor.snapshot.side);
      const inTrough = isPointInTrough(point, triggerRect, popupRect, corridor.snapshot.side);
      const isRetreating = !inTrough && dist > corridor.bestDistance + CORRIDOR_BACKTRACK_PX;
      if (isRetreating || performance.now() - corridor.startedAt > MAX_CORRIDOR_TRANSIT_MS) {
        corridor = null;
        corridorExhausted = true;
        return false;
      }
      corridor.bestDistance = Math.min(corridor.bestDistance, dist);
      return true;
    };

    const onPointerMove = (event: PointerEvent) => {
      if (event.pointerType === 'touch') return;
      const point: CorridorPoint = { x: event.clientX, y: event.clientY };
      lastPoint = point;
      // The pointer is reading the open card: keep it up while it is there.
      if (isInsidePopup(event.target)) {
        isOnPopup = true;
        if (!isNestedPointerActive && activeHost) {
          isNestedPointerActive = true;
          activeHost.onNestedPointerEnter();
        }
        hasLandedInPopup = true;
        corridor = null;
        corridorExhausted = false;
        hovered = null;
        cancel();
        return;
      }
      const element = findTipElement(event.target);
      if (element && element === activeElement) {
        lastTriggerPoint = point;
        corridor = null;
        corridorExhausted = false;
      }
      // Leaving the card is a move even when it lands on nothing: the pointer is no longer on a
      // trigger, so `hovered` alone cannot tell that the reading has to end.
      const wasOnPopup = isOnPopup;
      isOnPopup = false;
      if (wasOnPopup) releaseNestedPointer();
      if (element === hovered && !wasOnPopup) {
        if (isShowing && !focused && corridor && element !== activeElement && advanceOwnCorridor(point, false)) {
          cancel();
          if (element) scheduleDeferredShow(element, TOOLTIP_PROTECTED_SWITCH_MS);
          else pending = setTimeout(hide, DELEGATED_EXIT_GRACE_MS);
        }
        return;
      }
      hovered = element;
      cancel();
      if (!element) {
        if (isShowing && !focused) {
          advanceOwnCorridor(point, wasOnPopup);
          pending = setTimeout(hide, DELEGATED_EXIT_GRACE_MS);
        }
        return;
      }
      if (isShowing && element === activeElement) {
        corridor = null;
        return;
      }
      if (isShowing && element !== activeElement && advanceOwnCorridor(point, wasOnPopup)) {
        scheduleDeferredShow(element, TOOLTIP_PROTECTED_SWITCH_MS);
        return;
      }
      if (!isShowing && !isInsideInteractiveCard(element)) {
        const isGroupProtected = groupRef.current?.isPointerProtected(point.x, point.y, popupId) ?? false;
        const isInteractiveActive = groupRef.current?.hasActiveInteractive(popupId) ?? false;
        if (isGroupProtected || isInteractiveActive) {
          scheduleDeferredShow(element, TOOLTIP_PROTECTED_SWITCH_MS);
          return;
        }
      }
      const openDelay = isShowing
        ? DELEGATED_SWITCH_DELAY_MS
        : groupRef.current
          ? (groupRef.current.isWarm() ? 0 : Math.max(0, groupRef.current.delay))
          : hoverIntentDelay();
      if (openDelay === 0) {
        show(element);
      } else {
        scheduleDeferredShow(element, openDelay);
      }
    };

    const findFocusedOverflowTip = (focusTarget: HTMLElement): HTMLElement | null => {
      if (hasOpenPopup(focusTarget)) return null;
      for (const child of focusTarget.querySelectorAll<HTMLElement>('[data-tip][data-tip-overflow]')) {
        const owner = child.closest<HTMLElement>(DELEGATED_FOCUS_OWNER_SELECTOR);
        if (owner && owner !== focusTarget) continue;
        if (canShow(child)) return child;
      }
      return null;
    };

    const onFocusIn = (event: FocusEvent) => {
      if (isInsidePopup(event.target)) {
        cancel();
        return;
      }
      const focusTarget = event.target instanceof HTMLElement ? event.target : null;
      if (!focusTarget || !focusTarget.matches(':focus-visible')) {
        focused = null;
        return;
      }
      if (focusTarget.hasAttribute('data-tip')) {
        focused = focusTarget;
        show(focusTarget);
        return;
      }
      // Keyboard focus lands on a button/link, not the clipped text span inside it; reveal the
      // control's own truncated overflow label without crossing into nested interactive controls.
      const overflowChild = findFocusedOverflowTip(focusTarget);
      focused = overflowChild;
      if (overflowChild) show(overflowChild, focusTarget);
    };

    const onFocusOut = (event: FocusEvent) => {
      // A press inside the card focuses it so its text can be selected; that is not the trigger
      // losing its reading.
      focused = null;
      if (isInsidePopup(event.relatedTarget)) return;
      if (!hovered) hide();
    };

    let activeTouchElement: HTMLElement | null = null;
    let touchStartPos: { x: number; y: number } | null = null;

    const isInteractiveTarget = (element: HTMLElement): boolean =>
      element.closest(DELEGATED_INTERACTIVE_SELECTOR) !== null;

    const onPointerDown = (event: PointerEvent) => {
      if (isInsidePopup(event.target)) return;
      hovered = null;
      if (event.pointerType === 'touch') {
        const element = findTipElement(event.target);
        touchStartPos = { x: event.clientX, y: event.clientY };
        if (!element || isInteractiveTarget(element) || element === activeTouchElement) {
          activeTouchElement = null;
          hide();
        }
        return;
      }
      activeTouchElement = null;
      hide();
    };

    const onPointerUp = (event: PointerEvent) => {
      if (event.pointerType !== 'touch' || !touchStartPos) return;
      const moved =
        Math.abs(event.clientX - touchStartPos.x) > 8 ||
        Math.abs(event.clientY - touchStartPos.y) > 8;
      touchStartPos = null;
      if (moved) return;
      const element = findTipElement(event.target);
      if (element && !isInteractiveTarget(element) && element !== activeTouchElement) {
        activeTouchElement = element;
        show(element);
      }
    };

    const onTouchStartOutside = (event: TouchEvent) => {
      if (!isShowing || isInsidePopup(event.target)) return;
      const element = findTipElement(event.target);
      if (!element || element !== activeTouchElement) {
        activeTouchElement = null;
        hide();
      }
    };

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && (isShowing || pending !== undefined)) {
        hovered = null;
        focused = null;
        hide();
      }
    };

    const onViewportChange = (event?: Event) => {
      if (!isShowing && pending === undefined) return;
      if (event?.type === 'scroll' && isInsidePopup(event.target)) return;
      hovered = null;
      focused = null;
      activeTouchElement = null;
      hide();
    };

    document.addEventListener('pointermove', onPointerMove, { passive: true });
    document.addEventListener('focusin', onFocusIn);
    document.addEventListener('focusout', onFocusOut);
    document.addEventListener('pointerdown', onPointerDown, true);
    document.addEventListener('pointerup', onPointerUp, true);
    document.addEventListener('touchstart', onTouchStartOutside, { capture: true, passive: true });
    document.addEventListener('keydown', onKeyDown, true);
    document.addEventListener('scroll', onViewportChange, { capture: true, passive: true });
    document.addEventListener('visibilitychange', onViewportChange);
    window.addEventListener('blur', onViewportChange);
    window.addEventListener('resize', onViewportChange);
    return () => {
      cancel();
      releaseNestedPointer();
      if (isShowing) {
        isShowing = false;
        if (isGroupRegistered) {
          isGroupRegistered = false;
          groupRef.current?.noteClose(popupId);
        }
      }
      document.removeEventListener('pointermove', onPointerMove);
      document.removeEventListener('focusin', onFocusIn);
      document.removeEventListener('focusout', onFocusOut);
      document.removeEventListener('pointerdown', onPointerDown, true);
      document.removeEventListener('pointerup', onPointerUp, true);
      document.removeEventListener('touchstart', onTouchStartOutside, true);
      document.removeEventListener('keydown', onKeyDown, true);
      document.removeEventListener('scroll', onViewportChange, true);
      document.removeEventListener('visibilitychange', onViewportChange);
      window.removeEventListener('blur', onViewportChange);
      window.removeEventListener('resize', onViewportChange);
    };
  }, [popupId]);

  React.useLayoutEffect(() => {
    if (!target?.isOpen || !target.describedBy.isConnected) return;
    const el = target.describedBy;
    const prev = el.getAttribute('aria-describedby');
    const tokens = prev ? prev.split(/\s+/).filter(Boolean) : [];
    if (!tokens.includes(popupId)) el.setAttribute('aria-describedby', [...tokens, popupId].join(' '));
    return () => {
      const current = el.getAttribute('aria-describedby');
      if (!current) return;
      const next = current.split(/\s+/).filter((id) => id && id !== popupId);
      if (next.length > 0) el.setAttribute('aria-describedby', next.join(' '));
      else el.removeAttribute('aria-describedby');
    };
  }, [popupId, target]);

  if (!target || !target.element.isConnected) return null;

  return (
    <TooltipPrimitive.Root
      open={target.isOpen}
      onOpenChangeComplete={(open) => {
        if (!open) setTarget((current) => (current && !current.isOpen ? null : current));
      }}
    >
      <TooltipContent
        ref={attachDelegatedPopup}
        id={popupId}
        anchor={target.element}
        side={target.side}
        sideOffset={6}
        className={target.card ? TIP_CARD_POPUP_CLASS : 'whitespace-pre-line'}
      >
        {target.card ? <TipCardView card={target.card} /> : target.text}
      </TooltipContent>
    </TooltipPrimitive.Root>
  );
}

export {
  TooltipProvider,
  TooltipRoot,
  TooltipTrigger,
  TooltipContent,
  TooltipReadout,
  TipCardView,
  DelegatedTooltipLayer,
  TooltipPrimitive,
};
