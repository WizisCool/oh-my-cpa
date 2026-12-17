import React from 'react';
import { OVERLAY_Z } from '@/shared/components/ui/overlay-z';
import {
  DEFAULT_TOOLTIP_CLOSE_DELAY_MS,
  NestedTooltipScope,
  registerInteractiveTooltipHost,
  TIP_CARD_POPUP_CLASS,
  TipCardView,
  TooltipPrimitive,
  TOOLTIP_HOVER_GRACE_MS,
  TOOLTIP_PROTECTED_SWITCH_MS,
  useNestedTooltipHost,
  useTooltipGroup,
  type NestedTooltipHostValue,
} from '@/shared/components/ui/tooltip';
import { cn } from '@/shared/lib/utils';
import type { TipCard } from './tipCard';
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
} from './tooltipCorridor';
import { hasOpenPopup, hoverIntentDelay, isControl, noteHintClosed, repeatsVisibleText } from './tooltipIntent';

/** The card layout every multi-fact hint draws with; see docs/dev/design.md, Tooltips. */
export { TooltipReadout, type TooltipReadoutRow } from '@/shared/components/ui/tooltip';

export type TooltipPlacement =
  | 'top'
  | 'topLeft'
  | 'topRight'
  | 'bottom'
  | 'bottomLeft'
  | 'bottomRight'
  | 'left'
  | 'leftTop'
  | 'leftBottom'
  | 'right'
  | 'rightTop'
  | 'rightBottom';

export type TooltipHandle = HTMLElement;

type TriggerEvents = Pick<
  React.DOMAttributes<HTMLElement>,
  | 'onClick'
  | 'onKeyDown'
  | 'onKeyUp'
  | 'onMouseDown'
  | 'onMouseUp'
  | 'onTouchStart'
  | 'onFocus'
  | 'onBlur'
  | 'onMouseEnter'
  | 'onMouseLeave'
  | 'onPointerEnter'
  | 'onPointerLeave'
  | 'onPointerMove'
  | 'onPointerDown'
  | 'onPointerUp'
  | 'onContextMenu'
>;

export interface TooltipProps extends TriggerEvents, Omit<React.AriaAttributes, 'aria-describedby'> {
  children: React.ReactNode;
  /** A single phrase: the name of an icon control, or one sentence that explains a mark. */
  title?: React.ReactNode | (() => React.ReactNode);
  overlay?: React.ReactNode | (() => React.ReactNode);
  /**
   * More than one fact: a heading, label/value rows and quiet notes, drawn by the shared readout.
   * Use this instead of joining facts into one `title` string.
   */
  card?: TipCard | null;
  placement?: TooltipPlacement;
  open?: boolean;
  disabled?: boolean;
  /** Open delay override in milliseconds; defaults to the root `TooltipProvider` delay. */
  delay?: number;
  /** Alias for `delay` (milliseconds) when callers override hover open delay. */
  mouseEnterDelay?: number;
  /** Close delay override in milliseconds; every hint keeps at least `TOOLTIP_HOVER_GRACE_MS`. */
  closeDelay?: number;
  id?: string;
  className?: string;
  openClassName?: string;
  classNames?: { root?: string; container?: string };
  styles?: { root?: React.CSSProperties; container?: React.CSSProperties };
  style?: React.CSSProperties;
  afterOpenChange?: (open: boolean) => void;
  /**
   * A tap on the trigger reads the hint even though the trigger is a control: an info button whose
   * only job is the hint. Plain text and marks answer a tap without this.
   */
  isTapReadable?: boolean;
  /**
   * Only a visible keyboard focus opens the hint. For a trigger whose children carry hints of their
   * own: the pointer reads those, and a hover on the gaps between them must not open this one too.
   */
  isFocusOnly?: boolean;
  /**
   * The popup is a control surface rather than a picture: it holds focusable controls, so a
   * keyboard steps off the trigger into them and the card stays open while the keyboard is
   * working in it. It is a named non-modal dialog rather than a tooltip for that reason.
   * Every hint may be rested on by the pointer; this flag is about the controls inside.
   */
  isInteractive?: boolean;
}

/** The controls a keyboard may reach inside an interactive popup, in reading order. */
const FOCUSABLE_SELECTOR = 'button:not([disabled]), a[href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

/**
 * The tab stops of a subtree, in reading order. A disabled control is matched by the selector
 * above only when it is not one of the four it excludes, and an inert subtree holds none at all,
 * so the candidates are filtered before focus is moved to one.
 */
function tabStops(container: ParentNode): HTMLElement[] {
  return [...container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)]
    .filter((element) => !(element as HTMLButtonElement).disabled && !element.closest('[inert]'));
}

type TriggerHandle = HTMLElement | { nativeElement?: HTMLElement };
type ChildProps = React.HTMLAttributes<HTMLElement> & { ref?: React.Ref<TriggerHandle> };

function resolvePlacement(placement: TooltipPlacement = 'top'): {
  side: 'top' | 'bottom' | 'left' | 'right';
  align: 'start' | 'center' | 'end';
} {
  switch (placement) {
    case 'topLeft': return { side: 'top', align: 'start' };
    case 'topRight': return { side: 'top', align: 'end' };
    case 'bottom': return { side: 'bottom', align: 'center' };
    case 'bottomLeft': return { side: 'bottom', align: 'start' };
    case 'bottomRight': return { side: 'bottom', align: 'end' };
    case 'left': return { side: 'left', align: 'center' };
    case 'leftTop': return { side: 'left', align: 'start' };
    case 'leftBottom': return { side: 'left', align: 'end' };
    case 'right': return { side: 'right', align: 'center' };
    case 'rightTop': return { side: 'right', align: 'start' };
    case 'rightBottom': return { side: 'right', align: 'end' };
    case 'top':
    default:
      return { side: 'top', align: 'center' };
  }
}

function compose<E>(own: ((event: E) => void) | undefined, theirs: ((event: E) => void) | undefined) {
  return (event: E) => {
    own?.(event);
    theirs?.(event);
  };
}

function evaluateContent(source: React.ReactNode | (() => React.ReactNode)): React.ReactNode {
  return typeof source === 'function' ? source() : source;
}

export const Tooltip = React.forwardRef<TooltipHandle, TooltipProps>(
  (
    {
      children,
      open: heldOpen,
      disabled = false,
      delay,
      mouseEnterDelay,
      closeDelay,
      isTapReadable = false,
      isFocusOnly = false,
      isInteractive = false,
      title,
      overlay,
      card,
      placement = 'top',
      id,
      className,
      openClassName,
      classNames,
      styles,
      style,
      afterOpenChange,
      onClick,
      onMouseDown,
      onTouchStart,
      onFocus,
      onBlur,
      onMouseEnter,
      onMouseLeave,
      onPointerEnter,
      onPointerLeave,
      onPointerMove,
      onPointerDown,
      onPointerUp,
      onMouseUp,
      onKeyDown,
      onKeyUp,
      onContextMenu,
      ...forwardedProps
    },
    ref,
  ) => {
    const [isOpen, setIsOpen] = React.useState(false);
    const [popupTarget, setPopupTarget] = React.useState<HTMLElement | null>(null);
    const popupId = React.useId();
    const resolvedId = id ?? popupId;
    const triggerRef = React.useRef<HTMLElement | null>(null);
    const popupRef = React.useRef<HTMLDivElement | null>(null);
    const isPointerOnTriggerRef = React.useRef(false);
    const isPointerInPopupRef = React.useRef(false);
    const hasLandedInPopupRef = React.useRef(false);
    const lastTriggerPointRef = React.useRef<CorridorPoint | null>(null);
    const corridorRef = React.useRef<{ snapshot: HoverCorridorSnapshot; startedAt: number; bestDistance: number } | null>(null);
    const corridorCleanupRef = React.useRef<(() => void) | null>(null);
    const pendingEscapeCleanupRef = React.useRef<(() => void) | null>(null);
    const isOpenDeferredRef = React.useRef(false);
    const nestedPopupsRef = React.useRef<Set<HTMLElement>>(new Set());
    const nestedHoverCountRef = React.useRef(0);
    const popupRegistrationCleanupRef = React.useRef<(() => void) | null>(null);
    const group = useTooltipGroup();
    const nestedHost = useNestedTooltipHost();

    const openTimerRef = React.useRef<number | undefined>(undefined);
    const closeTimerRef = React.useRef<number | undefined>(undefined);
    const isPressedRef = React.useRef(false);
    const isOpenRef = React.useRef(false);
    const isRegisteredInGroupRef = React.useRef(false);
    const lastPointerRef = React.useRef<string>('mouse');
    const explicitOpenDelay = delay ?? mouseEnterDelay;
    const resolvedCloseDelay = closeDelay ?? group?.closeDelay ?? DEFAULT_TOOLTIP_CLOSE_DELAY_MS;
    // Every hint keeps the same exit grace, whatever a caller or the provider asks for: it is what
    // lets the pointer cross the gap into the popup, and a zero here would close the hint on the
    // way (WCAG 2.1 SC 1.4.13, Hoverable).
    const closeGraceMs = Math.max(resolvedCloseDelay, TOOLTIP_HOVER_GRACE_MS);
    const hasCard = Boolean(card && (card.heading || card.rows?.length || card.notes?.some(Boolean)));
    const hasContent =
      hasCard ||
      (title !== undefined && title !== null && title !== '' && title !== false) ||
      (overlay !== undefined && overlay !== null && overlay !== false);
    const isHoverEligible = hasContent && !disabled && heldOpen === undefined && !isFocusOnly;
    const isHoverEligibleRef = React.useRef(false);

    // A plain-text hint that only repeats the trigger's own visible words never opens.
    const isEcho = React.useCallback(
      (element: HTMLElement) => !hasCard && typeof title === 'string' && repeatsVisibleText(element, title),
      [hasCard, title],
    );
    const isEchoRef = React.useRef(isEcho);
    const isInsideOwnOrNestedPopup = React.useCallback((node: EventTarget | null) => {
      if (!(node instanceof Node)) return false;
      if (popupRef.current?.contains(node)) return true;
      for (const nested of nestedPopupsRef.current) {
        if (nested.contains(node)) return true;
      }
      return false;
    }, []);
    const clearCorridor = React.useCallback(() => {
      corridorRef.current = null;
      corridorCleanupRef.current?.();
      corridorCleanupRef.current = null;
    }, []);
    const cancelOpenTimer = React.useCallback(() => {
      if (openTimerRef.current !== undefined) window.clearTimeout(openTimerRef.current);
      openTimerRef.current = undefined;
      isOpenDeferredRef.current = false;
      pendingEscapeCleanupRef.current?.();
      pendingEscapeCleanupRef.current = null;
    }, []);
    const cancelTimers = React.useCallback(() => {
      cancelOpenTimer();
      if (closeTimerRef.current !== undefined) window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = undefined;
    }, [cancelOpenTimer]);
    const releaseNestedPointer = React.useCallback(() => {
      if (!isPointerInPopupRef.current) return;
      isPointerInPopupRef.current = false;
      nestedHost?.onNestedPointerLeave();
    }, [nestedHost]);
    const isPointerProtected = React.useCallback((x: number, y: number): boolean => {
      if (!isOpenRef.current) return false;
      if (isPointerInPopupRef.current || nestedHoverCountRef.current > 0) return true;
      const trigger = triggerRef.current;
      const popup = popupRef.current;
      if (!trigger || !isPositionedPopup(popup)) return false;
      const triggerRect = trigger.getBoundingClientRect();
      const popupRect = popup.getBoundingClientRect();
      if (isPointInRect({ x, y }, popupRect, 1)) return true;
      if (corridorRef.current) {
        return isPointInHoverCorridor({ x, y }, corridorRef.current.snapshot, triggerRect, popupRect);
      }
      if (isPointerOnTriggerRef.current && !hasLandedInPopupRef.current && lastTriggerPointRef.current) {
        return createHoverCorridor('approach', { x, y }, lastTriggerPointRef.current, triggerRect, popupRect, popup.dataset.side) !== null;
      }
      return false;
    }, []);
    const closeImmediately = React.useCallback(() => {
      clearCorridor();
      cancelTimers();
      releaseNestedPointer();
      isPointerOnTriggerRef.current = false;
      hasLandedInPopupRef.current = false;
      nestedHoverCountRef.current = 0;
      if (isOpenRef.current) {
        isOpenRef.current = false;
        if (isRegisteredInGroupRef.current) {
          isRegisteredInGroupRef.current = false;
          group?.noteClose(popupId);
        }
      }
      setIsOpen(false);
    }, [cancelTimers, clearCorridor, group, popupId, releaseNestedPointer]);
    const openImmediately = React.useCallback(() => {
      clearCorridor();
      cancelTimers();
      if (isOpenRef.current) return;
      isOpenRef.current = true;
      hasLandedInPopupRef.current = false;
      isRegisteredInGroupRef.current = true;
      group?.noteOpen(popupId, closeImmediately, {
        isInteractive,
        isPointerProtected,
      });
      setIsOpen(true);
    }, [cancelTimers, clearCorridor, closeImmediately, group, isInteractive, isPointerProtected, popupId]);
    // A pointer leaving a card the keyboard is working in does not end the reading: the card
    // closes when focus itself leaves, through the trigger's and the popup's own blur.
    const hasFocusInside = React.useCallback(() => {
      const active = document.activeElement;
      if (!(active instanceof Node)) return false;
      return Boolean(triggerRef.current?.contains(active) || isInsideOwnOrNestedPopup(active));
    }, [isInsideOwnOrNestedPopup]);
    const scheduleClose = React.useCallback(() => {
      cancelOpenTimer();
      if (!isOpenRef.current) return;
      if (isPointerInPopupRef.current || nestedHoverCountRef.current > 0) return;
      if (isInteractive && hasFocusInside()) return;
      if (closeTimerRef.current !== undefined) window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = window.setTimeout(() => {
        closeTimerRef.current = undefined;
        if (isPointerInPopupRef.current || nestedHoverCountRef.current > 0) return;
        if (isInteractive && hasFocusInside()) return;
        closeImmediately();
      }, closeGraceMs);
    }, [cancelOpenTimer, closeImmediately, closeGraceMs, hasFocusInside, isInteractive]);
    const startCorridorOrScheduleClose = React.useCallback(
      (kind: 'approach' | 'trough', leavePoint: CorridorPoint) => {
        clearCorridor();
        if (!isOpenRef.current) {
          cancelOpenTimer();
          return;
        }
        const trigger = triggerRef.current;
        const popup = popupRef.current;
        if (trigger && isPositionedPopup(popup)) {
          const triggerRect = trigger.getBoundingClientRect();
          const popupRect = popup.getBoundingClientRect();
          const snapshot = createHoverCorridor(
            kind,
            leavePoint,
            lastTriggerPointRef.current,
            triggerRect,
            popupRect,
            popup.dataset.side,
          );
          if (snapshot) {
            corridorRef.current = {
              snapshot,
              startedAt: performance.now(),
              bestDistance: distanceToPopup(leavePoint, popupRect, snapshot.side),
            };
            const onCorridorPointerMove = (event: PointerEvent) => {
              if (event.pointerType === 'touch') return;
              if (!isOpenRef.current) {
                clearCorridor();
                return;
              }
              const isOwnPopup = event.target instanceof Node && popupRef.current?.contains(event.target) === true;
              if (isOwnPopup || isInsideOwnOrNestedPopup(event.target)) {
                if (isOwnPopup) isPointerInPopupRef.current = true;
                hasLandedInPopupRef.current = true;
                clearCorridor();
                cancelTimers();
                return;
              }
              if (event.target instanceof Node && triggerRef.current?.contains(event.target)) {
                lastTriggerPointRef.current = { x: event.clientX, y: event.clientY };
                clearCorridor();
                cancelTimers();
                return;
              }
              const active = corridorRef.current;
              const currentTrigger = triggerRef.current;
              const currentPopup = popupRef.current;
              if (!active || !currentTrigger || !isPositionedPopup(currentPopup)) {
                clearCorridor();
                scheduleClose();
                return;
              }
              const point: CorridorPoint = { x: event.clientX, y: event.clientY };
              const nextTriggerRect = currentTrigger.getBoundingClientRect();
              const nextPopupRect = currentPopup.getBoundingClientRect();
              const inCorridor = isPointInHoverCorridor(point, active.snapshot, nextTriggerRect, nextPopupRect);
              const dist = distanceToPopup(point, nextPopupRect, active.snapshot.side);
              const inTrough = isPointInTrough(point, nextTriggerRect, nextPopupRect, active.snapshot.side);
              const isRetreating = !inTrough && dist > active.bestDistance + CORRIDOR_BACKTRACK_PX;
              const isExpired = performance.now() - active.startedAt > MAX_CORRIDOR_TRANSIT_MS;
              if (!inCorridor || isRetreating || isExpired) {
                clearCorridor();
                scheduleClose();
                return;
              }
              active.bestDistance = Math.min(active.bestDistance, dist);
              scheduleClose();
            };
            document.addEventListener('pointermove', onCorridorPointerMove, true);
            corridorCleanupRef.current = () => {
              document.removeEventListener('pointermove', onCorridorPointerMove, true);
            };
          }
        }
        scheduleClose();
      },
      [cancelOpenTimer, cancelTimers, clearCorridor, isInsideOwnOrNestedPopup, scheduleClose],
    );
    const nestedHostValue = React.useMemo<NestedTooltipHostValue | null>(() => {
      if (!isInteractive) return null;
      return {
        registerPopup: (element) => {
          nestedPopupsRef.current.add(element);
          return () => {
            nestedPopupsRef.current.delete(element);
          };
        },
        onNestedPointerEnter: () => {
          nestedHoverCountRef.current += 1;
          clearCorridor();
          cancelTimers();
        },
        onNestedPointerLeave: () => {
          nestedHoverCountRef.current = Math.max(0, nestedHoverCountRef.current - 1);
          if (!isPointerInPopupRef.current && nestedHoverCountRef.current === 0) {
            scheduleClose();
          }
        },
      };
    }, [cancelTimers, clearCorridor, isInteractive, scheduleClose]);
    const attachPopup = React.useCallback(
      (element: HTMLDivElement | null) => {
        popupRef.current = element;
        popupRegistrationCleanupRef.current?.();
        const cleanups: Array<() => void> = [];
        if (element && nestedHost) cleanups.push(nestedHost.registerPopup(element));
        if (element && nestedHostValue) cleanups.push(registerInteractiveTooltipHost(element, nestedHostValue));
        popupRegistrationCleanupRef.current = cleanups.length > 0
          ? () => {
              for (const cleanup of cleanups) cleanup();
            }
          : null;
      },
      [nestedHost, nestedHostValue],
    );

    React.useEffect(() => {
      if (!isOpen) return;
      const handleOutsidePress = (event: Event) => {
        const trigger = triggerRef.current;
        if (!trigger || !(event.target instanceof Node)) return;
        // A press on the hint is a reader selecting its text, not a press outside it.
        if (trigger.contains(event.target) || isInsideOwnOrNestedPopup(event.target)) return;
        closeImmediately();
      };
      const handleKeyDown = (event: KeyboardEvent) => {
        if (event.key !== 'Escape') return;
        // A card the keyboard is in gives the focus back to its trigger before it goes, so the
        // reader is where they started rather than at the top of the page.
        const trigger = triggerRef.current;
        if (trigger && isInsideOwnOrNestedPopup(document.activeElement)) trigger.focus();
        closeImmediately();
      };
      const handleScroll = (event: Event) => {
        if (isInsideOwnOrNestedPopup(event.target)) return;
        closeImmediately();
      };
      document.addEventListener('pointerdown', handleOutsidePress, true);
      document.addEventListener('touchstart', handleOutsidePress, { capture: true, passive: true });
      document.addEventListener('keydown', handleKeyDown, true);
      document.addEventListener('scroll', handleScroll, { capture: true, passive: true });
      document.addEventListener('visibilitychange', closeImmediately);
      window.addEventListener('blur', closeImmediately);
      return () => {
        document.removeEventListener('pointerdown', handleOutsidePress, true);
        document.removeEventListener('touchstart', handleOutsidePress, true);
        document.removeEventListener('keydown', handleKeyDown, true);
        document.removeEventListener('scroll', handleScroll, true);
        document.removeEventListener('visibilitychange', closeImmediately);
        window.removeEventListener('blur', closeImmediately);
      };
    }, [isOpen, closeImmediately, isInsideOwnOrNestedPopup]);

    const child = React.isValidElement<ChildProps>(children) ? children : <span>{children}</span>;
    const childProps = child.props;
    const childRef = childProps.ref;
    const attachTrigger = React.useCallback(
      (handle: TriggerHandle | null) => {
        const element = handle instanceof HTMLElement ? handle : handle?.nativeElement ?? null;
        triggerRef.current = element;
        if (typeof ref === 'function') ref(element);
        else if (ref) (ref as React.MutableRefObject<HTMLElement | null>).current = element;
        if (typeof childRef === 'function') childRef(handle);
        else if (childRef) (childRef as React.MutableRefObject<TriggerHandle | null>).current = handle;
      },
      [ref, childRef],
    );

    const isShown = hasContent && !disabled && (heldOpen ?? isOpen);
    const wasShownRef = React.useRef(false);
    const cleanupRef = React.useRef({ cancelTimers, clearCorridor, releaseNestedPointer, group, popupId });

    React.useLayoutEffect(() => {
      cleanupRef.current = { cancelTimers, clearCorridor, releaseNestedPointer, group, popupId };
    }, [cancelTimers, clearCorridor, releaseNestedPointer, group, popupId]);

    React.useEffect(() => () => {
      const {
        cancelTimers: stopTimers,
        clearCorridor: stopCorridor,
        releaseNestedPointer: releaseNested,
        group: activeGroup,
        popupId: activeId,
      } = cleanupRef.current;
      stopCorridor();
      stopTimers();
      releaseNested();
      popupRegistrationCleanupRef.current?.();
      popupRegistrationCleanupRef.current = null;
      wasShownRef.current = false;
      isOpenRef.current = false;
      if (isRegisteredInGroupRef.current) {
        isRegisteredInGroupRef.current = false;
        activeGroup?.noteClose(activeId);
      }
    }, []);

    React.useLayoutEffect(() => {
      isHoverEligibleRef.current = isHoverEligible;
      isEchoRef.current = isEcho;
      if (!isHoverEligible || (triggerRef.current && isEcho(triggerRef.current))) {
        cancelOpenTimer();
      }
      if (isShown && triggerRef.current) {
        setPopupTarget(triggerRef.current);
      }
      if ((disabled || heldOpen === false) && isOpenRef.current) {
        setIsOpen(false);
      }
      if (wasShownRef.current && !isShown) {
        clearCorridor();
        releaseNestedPointer();
        isPointerOnTriggerRef.current = false;
        hasLandedInPopupRef.current = false;
        nestedHoverCountRef.current = 0;
        if (isRegisteredInGroupRef.current) {
          isRegisteredInGroupRef.current = false;
          group?.noteClose(popupId);
        }
        noteHintClosed();
        isOpenRef.current = false;
        setPopupTarget(null);
        afterOpenChange?.(false);
      } else if (!wasShownRef.current && isShown) {
        isOpenRef.current = true;
        if (heldOpen === undefined && !isRegisteredInGroupRef.current) {
          isRegisteredInGroupRef.current = true;
          group?.noteOpen(popupId, closeImmediately, {
            isInteractive,
            isPointerProtected,
          });
        }
        afterOpenChange?.(true);
      }
      wasShownRef.current = isShown;
    }, [
      isShown,
      isHoverEligible,
      isEcho,
      disabled,
      afterOpenChange,
      cancelOpenTimer,
      clearCorridor,
      closeImmediately,
      group,
      heldOpen,
      isInteractive,
      isPointerProtected,
      popupId,
      releaseNestedPointer,
    ]);

    const resolveHoverDelay = () => {
      if (explicitOpenDelay !== undefined) return Math.max(0, explicitOpenDelay);
      if (group) return group.isWarm() ? 0 : Math.max(0, group.delay);
      return hoverIntentDelay();
    };

    const handleHoverIntent = (element: HTMLElement, point: CorridorPoint) => {
      if (!isHoverEligibleRef.current) return;
      triggerRef.current = element;
      lastTriggerPointRef.current = point;
      clearCorridor();
      if (closeTimerRef.current !== undefined) {
        window.clearTimeout(closeTimerRef.current);
        closeTimerRef.current = undefined;
      }
      if (isPressedRef.current || isOpenRef.current) return;
      if (hasOpenPopup(element) || isEchoRef.current(element)) return;

      const isGroupProtected = group?.isPointerProtected(point.x, point.y, popupId) ?? false;
      const isInteractiveActive = group?.hasActiveInteractive(popupId) ?? false;
      const isDeferred = isGroupProtected || isInteractiveActive;

      if (openTimerRef.current !== undefined) {
        if (isOpenDeferredRef.current && !isDeferred) {
          cancelOpenTimer();
        } else {
          return;
        }
      }

      const scheduleOpen = (waitMs: number, deferred: boolean) => {
        cancelOpenTimer();
        isOpenDeferredRef.current = deferred;
        const onPendingEscape = (event: KeyboardEvent) => {
          if (event.key !== 'Escape') return;
          cancelOpenTimer();
        };
        document.addEventListener('keydown', onPendingEscape, true);
        pendingEscapeCleanupRef.current = () => {
          document.removeEventListener('keydown', onPendingEscape, true);
        };
        openTimerRef.current = window.setTimeout(() => {
          cancelOpenTimer();
          if (
            !isHoverEligibleRef.current ||
            !element.isConnected ||
            isPressedRef.current ||
            hasOpenPopup(element) ||
            isEchoRef.current(element)
          ) {
            return;
          }
          const latest = lastTriggerPointRef.current ?? point;
          if (group?.isPointerProtected(latest.x, latest.y, popupId)) {
            scheduleOpen(closeGraceMs, true);
            return;
          }
          openImmediately();
        }, waitMs);
      };

      if (isDeferred) {
        const waitMs = explicitOpenDelay !== undefined
          ? Math.max(explicitOpenDelay, TOOLTIP_PROTECTED_SWITCH_MS)
          : TOOLTIP_PROTECTED_SWITCH_MS;
        scheduleOpen(waitMs, true);
        return;
      }

      const waitMs = resolveHoverDelay();
      if (waitMs === 0) {
        openImmediately();
        return;
      }
      scheduleOpen(waitMs, false);
    };

    const trigger = React.cloneElement(child, {
      ...forwardedProps,
      ref: attachTrigger,
      'aria-describedby': isShown
        ? [childProps['aria-describedby'], resolvedId].filter(Boolean).join(' ')
        : childProps['aria-describedby'],
      className: [childProps.className, className, isShown && (openClassName ?? 'omc-tooltip-open')]
        .filter(Boolean)
        .join(' ') || undefined,
      style: style ? { ...childProps.style, ...style } : childProps.style,
      onKeyDown: compose(compose(childProps.onKeyDown, onKeyDown), (event: React.KeyboardEvent<HTMLElement>) => {
        // A control the pointer may rest on is one a keyboard must also reach: Tab steps off the
        // trigger into the popup's own controls, which sit at the end of the document.
        if (!isInteractive || event.key !== 'Tab' || event.shiftKey || !isOpenRef.current) return;
        const first = popupRef.current ? tabStops(popupRef.current)[0] : undefined;
        if (!first) return;
        first.focus();
        // A transfer that did not take leaves the browser's own Tab alone.
        if (document.activeElement === first) event.preventDefault();
      }),
      onKeyUp: compose(childProps.onKeyUp, onKeyUp),
      onMouseDown: compose(childProps.onMouseDown, onMouseDown),
      onMouseUp: compose(childProps.onMouseUp, onMouseUp),
      onPointerUp: compose(childProps.onPointerUp, onPointerUp),
      onTouchStart: compose(childProps.onTouchStart, onTouchStart),
      onMouseEnter: compose(childProps.onMouseEnter, onMouseEnter),
      onMouseLeave: compose(childProps.onMouseLeave, onMouseLeave),
      onPointerEnter: compose(compose(childProps.onPointerEnter, onPointerEnter), (event: React.PointerEvent<HTMLElement>) => {
        if (event.pointerType === 'touch') return;
        isPointerOnTriggerRef.current = true;
        lastTriggerPointRef.current = { x: event.clientX, y: event.clientY };
        clearCorridor();
        if (isOpenRef.current && closeTimerRef.current !== undefined) {
          window.clearTimeout(closeTimerRef.current);
          closeTimerRef.current = undefined;
        }
      }),
      onContextMenu: compose(childProps.onContextMenu, onContextMenu),
      onPointerMove: compose(compose(childProps.onPointerMove, onPointerMove), (event: React.PointerEvent<HTMLElement>) => {
        if (event.pointerType === 'touch') return;
        isPointerOnTriggerRef.current = true;
        handleHoverIntent(event.currentTarget, { x: event.clientX, y: event.clientY });
      }),
      onPointerLeave: compose(compose(childProps.onPointerLeave, onPointerLeave), (event: React.PointerEvent<HTMLElement>) => {
        if (event.pointerType === 'touch') return;
        isPointerOnTriggerRef.current = false;
        isPressedRef.current = false;
        if (isInsideOwnOrNestedPopup(event.relatedTarget)) return;
        startCorridorOrScheduleClose('approach', { x: event.clientX, y: event.clientY });
      }),
      onPointerDown: compose(compose(childProps.onPointerDown, onPointerDown), (event: React.PointerEvent<HTMLElement>) => {
        lastPointerRef.current = event.pointerType;
        triggerRef.current = event.currentTarget;
        if (event.pointerType === 'touch') return;
        isPressedRef.current = true;
        closeImmediately();
      }),
      onClick: compose(compose(childProps.onClick, onClick), (event: React.MouseEvent<HTMLElement>) => {
        const isTap = lastPointerRef.current === 'touch';
        lastPointerRef.current = 'mouse';
        if (!isTap || !hasContent || disabled || isFocusOnly || heldOpen !== undefined) return;
        if (!isTapReadable && isControl(event.currentTarget)) return;
        if (isEcho(event.currentTarget)) return;
        if (isOpenRef.current) closeImmediately();
        else openImmediately();
      }),
      onFocus: compose(compose(childProps.onFocus, onFocus), (event: React.FocusEvent<HTMLElement>) => {
        const element = event.currentTarget;
        if (!hasContent || disabled || heldOpen !== undefined || !element.matches(':focus-visible') || hasOpenPopup(element) || isEcho(element)) return;
        triggerRef.current = element;
        openImmediately();
      }),
      // Focus moving into the hint is the reader using it, not leaving it: a press on the card
      // takes focus there so its text can be selected, and only a card with controls can hold it,
      // so the pointer guard covers the plain ones.
      onBlur: compose(compose(childProps.onBlur, onBlur), (event: React.FocusEvent<HTMLElement>) => {
        const next = event.relatedTarget;
        if (next instanceof Node && isInsideOwnOrNestedPopup(next)) return;
        if (isPointerInPopupRef.current || nestedHoverCountRef.current > 0) return;
        closeImmediately();
      }),
    });

    // The dialog takes its name from the trigger it belongs to: the caller's own label wins over
    // the child's, and a trigger named by an element is named by that element.
    const triggerLabel = (forwardedProps['aria-label'] ?? childProps['aria-label']) as string | undefined;
    const triggerLabelledBy = (forwardedProps['aria-labelledby'] ?? childProps['aria-labelledby']) as string | undefined;
    const { side, align } = resolvePlacement(placement);
    const renderedContent = !isShown ? null : hasCard && card ? <TipCardView card={card} /> : evaluateContent(title ?? overlay);

    return (
      <>
        {trigger}
        {isShown && popupTarget && renderedContent !== null && renderedContent !== undefined && renderedContent !== '' && (
          <TooltipPrimitive.Root open>
            <TooltipPrimitive.Portal>
              <TooltipPrimitive.Positioner
                anchor={popupTarget}
                side={side}
                align={align}
                sideOffset={6}
                collisionPadding={12}
                style={{ zIndex: OVERLAY_Z.tooltip, ...styles?.root }}
                className={cn(classNames?.root)}
              >
                <TooltipPrimitive.Popup
                  ref={attachPopup}
                  id={resolvedId}
                  // A hint the pointer may rest on holds focusable controls, which the tooltip
                  // pattern forbids: that branch is a named non-modal dialog instead, named by
                  // the trigger it belongs to when the trigger carries a label.
                  role={isInteractive ? 'dialog' : 'tooltip'}
                  aria-modal={isInteractive ? false : undefined}
                  aria-label={isInteractive && !triggerLabelledBy && triggerLabel ? triggerLabel : undefined}
                  aria-labelledby={isInteractive ? triggerLabelledBy : undefined}
                  data-slot="tooltip"
                  data-interactive={isInteractive || undefined}
                  style={styles?.container}
                  // The pointer may rest on the hint and read, select or copy it (WCAG 2.1 SC 1.4.13):
                  // entering cancels the exit grace, and leaving it starts the grace again, so
                  // travelling between the trigger and the card never loses the reading.
                  onPointerEnter={(event) => {
                    if (event.pointerType === 'touch') return;
                    if (!isPointerInPopupRef.current) {
                      isPointerInPopupRef.current = true;
                      nestedHost?.onNestedPointerEnter();
                    }
                    hasLandedInPopupRef.current = true;
                    clearCorridor();
                    cancelTimers();
                  }}
                  onPointerMove={(event) => {
                    if (event.pointerType === 'touch') return;
                    if (!isPointerInPopupRef.current) {
                      isPointerInPopupRef.current = true;
                      nestedHost?.onNestedPointerEnter();
                    }
                    hasLandedInPopupRef.current = true;
                    clearCorridor();
                    cancelTimers();
                  }}
                  onPointerLeave={(event) => {
                    if (event.pointerType === 'touch') return;
                    releaseNestedPointer();
                    if (isInsideOwnOrNestedPopup(event.relatedTarget) || nestedHoverCountRef.current > 0) return;
                    if (event.relatedTarget instanceof Node && triggerRef.current?.contains(event.relatedTarget)) {
                      clearCorridor();
                      cancelTimers();
                      return;
                    }
                    startCorridorOrScheduleClose('trough', { x: event.clientX, y: event.clientY });
                  }}
                  // A keyboard arriving in the card holds it open for as long as it stays there.
                  onFocus={isInteractive ? () => {
                    clearCorridor();
                    cancelTimers();
                  } : undefined}
                  onBlur={isInteractive ? (event: React.FocusEvent<HTMLDivElement>) => {
                    const next = event.relatedTarget;
                    if (!(next instanceof Node)) return;
                    if (isInsideOwnOrNestedPopup(next) || triggerRef.current?.contains(next)) return;
                    closeImmediately();
                  } : undefined}
                  // The portal sits at the end of the document, so its ends do not join the
                  // trigger's place in the tab order on their own: Shift+Tab on the first control
                  // returns to the trigger, and Tab on the last resumes after it. Leaving either
                  // way closes the card through the blur above and the trigger's own blur.
                  onKeyDown={isInteractive ? (event: React.KeyboardEvent<HTMLDivElement>) => {
                    if (event.key !== 'Tab') return;
                    const controls = tabStops(event.currentTarget);
                    const trigger = triggerRef.current;
                    const active = document.activeElement;
                    if (event.shiftKey) {
                      if (active !== controls[0] || !(trigger instanceof HTMLElement)) return;
                      trigger.focus();
                      if (document.activeElement === trigger) event.preventDefault();
                      return;
                    }
                    if (controls.length === 0 || active !== controls[controls.length - 1]) return;
                    if (!(trigger instanceof HTMLElement)) return;
                    // The card is the trigger's continuation: Tab resumes at the control after it,
                    // skipping the card's own controls, which the document order puts there. Past
                    // the last of those the visit ends and the card closes.
                    const order = tabStops(document);
                    const next = order
                      .slice(order.indexOf(trigger) + 1)
                      .find((element) => !event.currentTarget.contains(element));
                    if (!next) {
                      event.preventDefault();
                      closeImmediately();
                      if (active instanceof HTMLElement) active.blur();
                      return;
                    }
                    next.focus();
                    if (document.activeElement === next) event.preventDefault();
                  } : undefined}
                  className={cn(
                    'omc-float-surface max-w-[min(320px,calc(100vw-24px))] rounded-md bg-popover text-caption leading-tight text-popover-foreground shadow-float break-words',
                    hasCard ? TIP_CARD_POPUP_CLASS : 'px-2.5 py-1.5',
                    classNames?.container,
                  )}
                >
                  {isInteractive ? <NestedTooltipScope host={nestedHostValue}>{renderedContent}</NestedTooltipScope> : renderedContent}
                </TooltipPrimitive.Popup>
              </TooltipPrimitive.Positioner>
            </TooltipPrimitive.Portal>
          </TooltipPrimitive.Root>
        )}
      </>
    );
  },
);
Tooltip.displayName = 'Tooltip';
