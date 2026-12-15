import React from 'react';
import { Popover, PopoverContent } from '@/shared/components/ui/popover';
import {
  TIP_CARD_POPUP_CLASS,
  TipCardView,
  TooltipContent,
  TooltipRoot,
  TOOLTIP_HOVER_GRACE_MS,
  TOOLTIP_PROTECTED_SWITCH_MS,
} from '@/shared/components/ui/tooltip';
import { readTipCard, tipCardText, type TipCard } from '../../../shared/components/common/tipCard';
import {
  CORRIDOR_BACKTRACK_PX,
  createHoverCorridor,
  distanceToPopup,
  isPointInHoverCorridor,
  isPointInTrough,
  isPositionedPopup,
  MAX_CORRIDOR_TRANSIT_MS,
  type CorridorPoint,
  type HoverCorridorSnapshot,
} from '../../../shared/components/common/tooltipCorridor';
import { RequestFailureDetail } from './RequestFailureDetail';
import { hoverIntentDelay, noteHintClosed, repeatsVisibleText } from '../../../shared/components/common/tooltipIntent';
import './requestMarks.css';

const TOOLTIP_SWITCH_DELAY_MS = 100;
/** The exit grace that lets the pointer cross from a cell into the open reading. */
const TOOLTIP_EXIT_GRACE_MS = TOOLTIP_HOVER_GRACE_MS;
const POPUP_CLASS = 'request-cell-tooltip';

/** Plain cells keep the virtualized mount cheap; one list-owned popup reads their current labels. */
export function RequestTooltip({ title, children }: {
  title: string;
  children: React.ReactElement<{ 'data-request-tooltip'?: string }>;
}) {
  return React.cloneElement(children, { 'data-request-tooltip': title });
}

/**
 * Spreads a structured hint onto a request cell: the plain reading on `data-request-tooltip`
 * (which marks the cell as having a hint) and the card the list's popup draws.
 */
export function requestTipCard(card: TipCard): { 'data-request-tooltip'?: string; 'data-request-tooltip-card'?: string } {
  const text = tipCardText(card);
  return text ? { 'data-request-tooltip': text, 'data-request-tooltip-card': JSON.stringify(card) } : {};
}

export interface ResolvedRequestTip {
  title: string;
  card?: TipCard | null;
}

interface TooltipTarget {
  element: HTMLElement;
  title: string;
  card: TipCard | null;
  isOpen: boolean;
}

function isSameTipCard(a: TipCard | null, b: TipCard | null): boolean {
  if (a === b) return true;
  if (!a || !b) return false;
  return JSON.stringify(a) === JSON.stringify(b);
}

export function RequestTooltipLayer({
  hostRef,
  replay,
  resolveTip,
  resolveRevision,
}: {
  hostRef: React.RefObject<HTMLDivElement | null>;
  replay?: 'calendar';
  /** Lazily resolves row cell tooltips on hover/focus so virtualized rows skip per-render formatting. */
  resolveTip?: (element: HTMLElement) => ResolvedRequestTip | null;
  /** Opaque revision token whose changes refresh any currently open lazy tooltip. */
  resolveRevision?: unknown;
}) {
  const [target, setTarget] = React.useState<TooltipTarget | null>(null);
  const popupId = React.useId();
  const popupRef = React.useRef<HTMLDivElement | null>(null);
  const committedTargetRef = React.useRef<{ element: HTMLElement | null; isOpen: boolean }>({
    element: null,
    isOpen: false,
  });
  const resolveTipRef = React.useRef(resolveTip);
  React.useLayoutEffect(() => {
    committedTargetRef.current = { element: target?.element ?? null, isOpen: Boolean(target?.isOpen) };
  }, [target]);
  React.useLayoutEffect(() => {
    resolveTipRef.current = resolveTip;
  }, [resolveTip]);

  const readElementTip = React.useCallback((element: HTMLElement): { title: string; card: TipCard | null } => {
    if (element.dataset.requestTip && resolveTipRef.current) {
      const resolved = resolveTipRef.current(element);
      if (resolved) return { title: resolved.title, card: resolved.card ?? null };
      return { title: '', card: null };
    }
    const title = element.dataset.requestTooltip ?? '';
    const card = element.dataset.requestTooltipCard ? readTipCard(element.dataset.requestTooltipCard) : null;
    return { title, card };
  }, []);

  React.useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    let pending: ReturnType<typeof setTimeout> | undefined;
    let hovered: HTMLElement | null = null;
    let activeElement: HTMLElement | null = null;
    let focused: HTMLElement | null = null;
    let pressed: HTMLElement | null = null;
    let lastPointerTarget: EventTarget | null = null;
    let lastTriggerPoint: CorridorPoint | null = null;
    let corridor: { snapshot: HoverCorridorSnapshot; startedAt: number; bestDistance: number } | null = null;
    let corridorExhausted = false;
    let isShowing = false;
    let isOnPopup = false;

    const cancelPending = () => {
      if (pending !== undefined) clearTimeout(pending);
      pending = undefined;
    };
    const findTarget = (node: EventTarget | null) => {
      if (!(node instanceof Element)) return null;
      const element = node.closest<HTMLElement>('[data-request-tooltip]');
      return element && host.contains(element) ? element : null;
    };
    const isInsidePopup = (node: EventTarget | null) =>
      (node instanceof Node && popupRef.current?.contains(node) === true) ||
      (node instanceof Element && node.closest(`.${POPUP_CLASS}`) !== null);
    const scheduleDismiss = () => {
      cancelPending();
      pending = setTimeout(() => {
        if (focused) activate(focused);
        else dismiss();
      }, TOOLTIP_EXIT_GRACE_MS);
    };
    const advanceCorridor = (point: CorridorPoint, fromPopup: boolean): boolean => {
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
    const activate = (element: HTMLElement) => {
      cancelPending();
      const { title, card } = readElementTip(element);
      const isHintless = !title || !host.contains(element)
        || (
          element.hasAttribute('data-request-tooltip-overflow') &&
          element.scrollWidth <= element.clientWidth + 1 &&
          element.scrollHeight <= element.clientHeight + 1
        )
        || (!element.dataset.requestFailure && !card && !element.dataset.requestTooltipCard && repeatsVisibleText(element, title));
      // A target with nothing to add closes whatever hint the pointer came from.
      if (isHintless) {
        dismiss();
        return;
      }
      isShowing = true;
      isOnPopup = false;
      activeElement = element;
      corridor = null;
      corridorExhausted = false;
      setTarget({ element, title, card, isOpen: true });
    };
    const dismiss = () => {
      const wasShowing = isShowing;
      cancelPending();
      lastPointerTarget = null;
      activeElement = null;
      corridor = null;
      corridorExhausted = false;
      isShowing = false;
      isOnPopup = false;
      if (wasShowing) {
        setTarget((current) => current?.isOpen ? { ...current, isOpen: false } : current);
      }
    };
    const handlePointerMove = (event: PointerEvent) => {
      if (event.pointerType === 'touch') return;
      const point: CorridorPoint = { x: event.clientX, y: event.clientY };
      if (isInsidePopup(event.target)) {
        isOnPopup = true;
        lastPointerTarget = event.target;
        corridor = null;
        corridorExhausted = false;
        cancelPending();
        return;
      }
      const wasOnPopup = isOnPopup;
      isOnPopup = false;
      const element = findTarget(event.target);
      if (element && element === activeElement) {
        lastTriggerPoint = point;
        corridor = null;
        corridorExhausted = false;
      }
      if (corridor && element !== activeElement) {
        if (advanceCorridor(point, false)) {
          lastPointerTarget = event.target;
          hovered = element;
          if (!element) {
            scheduleDismiss();
          } else if (element !== pressed) {
            cancelPending();
            const { clientX, clientY } = event;
            pending = setTimeout(() => {
              const current = element.isConnected ? element : findTarget(document.elementFromPoint(clientX, clientY));
              if (!current) return;
              hovered = current;
              activate(current);
            }, TOOLTIP_PROTECTED_SWITCH_MS);
          }
          return;
        }
      }
      if (event.target === lastPointerTarget) return;
      if (!element) {
        lastPointerTarget = null;
        return;
      }
      lastPointerTarget = event.target;
      if (element === hovered) return;
      hovered = element;
      cancelPending();
      if (element === pressed) return;
      if (committedTargetRef.current.isOpen && committedTargetRef.current.element === element) return;
      const isProtected = isShowing && element !== activeElement && advanceCorridor(point, wasOnPopup);
      const { clientX, clientY } = event;
      pending = setTimeout(() => {
        const current = element.isConnected ? element : findTarget(document.elementFromPoint(clientX, clientY));
        if (!current) return;
        hovered = current;
        activate(current);
      }, isProtected ? TOOLTIP_PROTECTED_SWITCH_MS : isShowing ? TOOLTIP_SWITCH_DELAY_MS : hoverIntentDelay());
    };
    const handlePointerOut = (event: PointerEvent) => {
      if (event.pointerType === 'touch') return;
      lastPointerTarget = null;
      const next = findTarget(event.relatedTarget);
      if (next === hovered && next !== null) return;
      const leftPopup = isInsidePopup(event.target);
      if (!findTarget(event.target) && !leftPopup) return;
      if (pressed && !pressed.contains(event.relatedTarget as Node | null)) pressed = null;
      hovered = null;
      if (isInsidePopup(event.relatedTarget)) {
        isOnPopup = true;
        corridor = null;
        corridorExhausted = false;
        cancelPending();
        return;
      }
      if (leftPopup) isOnPopup = false;
      if (isShowing && !focused) {
        advanceCorridor({ x: event.clientX, y: event.clientY }, leftPopup);
      }
      scheduleDismiss();
    };
    const handleFocusIn = (event: FocusEvent) => {
      const element = findTarget(event.target);
      focused = element && element.matches(':focus-visible') ? element : null;
      if (focused) activate(focused);
    };
    const handleFocusOut = (event: FocusEvent) => {
      // A press inside the popup focuses it so its text can be selected; the hint stays.
      focused = null;
      if (isInsidePopup(event.relatedTarget)) return;
      if (!hovered || hovered === pressed) dismiss();
    };
    const handlePointerDown = (event: PointerEvent) => {
      if (isInsidePopup(event.target)) return;
      lastPointerTarget = null;
      pressed = findTarget(event.target);
      dismiss();
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        hovered = null;
        focused = null;
        lastPointerTarget = null;
        dismiss();
      }
    };
    const handleGeometryChange = (event: Event) => {
      if (!isShowing && pending === undefined && hovered === null && focused === null) return;
      if (isInsidePopup(event.target)) return;
      hovered = null;
      focused = null;
      lastPointerTarget = null;
      dismiss();
    };
    document.addEventListener('pointermove', handlePointerMove, { passive: true });
    document.addEventListener('pointerout', handlePointerOut, { passive: true });
    host.addEventListener('focusin', handleFocusIn);
    host.addEventListener('focusout', handleFocusOut);
    const handleTouchStart = (event: TouchEvent) => {
      if (!isShowing || isInsidePopup(event.target)) return;
      dismiss();
    };
    document.addEventListener('pointerdown', handlePointerDown, true);
    document.addEventListener('touchstart', handleTouchStart, { capture: true, passive: true });
    document.addEventListener('keydown', handleKeyDown, true);
    document.addEventListener('scroll', handleGeometryChange, { capture: true, passive: true });
    document.addEventListener('visibilitychange', handleGeometryChange);
    window.addEventListener('blur', handleGeometryChange);
    window.addEventListener('resize', handleGeometryChange);
    return () => {
      cancelPending();
      document.removeEventListener('pointermove', handlePointerMove);
      document.removeEventListener('pointerout', handlePointerOut);
      host.removeEventListener('focusin', handleFocusIn);
      host.removeEventListener('focusout', handleFocusOut);
      document.removeEventListener('pointerdown', handlePointerDown, true);
      document.removeEventListener('touchstart', handleTouchStart, true);
      document.removeEventListener('keydown', handleKeyDown, true);
      document.removeEventListener('scroll', handleGeometryChange, true);
      document.removeEventListener('visibilitychange', handleGeometryChange);
      window.removeEventListener('blur', handleGeometryChange);
      window.removeEventListener('resize', handleGeometryChange);
    };
  }, [hostRef, readElementTip]);

  const element = target?.element;
  const isOpen = Boolean(target?.isOpen);
  const title = target?.title;
  const card = target?.card ?? null;
  const failureEventId = Number(element?.dataset.requestFailure) || null;

  const syncOpenElement = React.useCallback((activeElement: HTMLElement) => {
    const { title: nextTitle, card: nextCard } = readElementTip(activeElement);
    const isHintless = !hostRef.current?.contains(activeElement)
      || !nextTitle
      || (!activeElement.dataset.requestFailure && !nextCard && !activeElement.dataset.requestTooltipCard && repeatsVisibleText(activeElement, nextTitle));
    setTarget((current) => {
      if (current?.element !== activeElement || !current.isOpen) return current;
      if (isHintless) return { ...current, isOpen: false };
      if (current.title === nextTitle && isSameTipCard(current.card, nextCard)) return current;
      return { ...current, title: nextTitle, card: nextCard };
    });
  }, [hostRef, readElementTip]);

  React.useLayoutEffect(() => {
    if (!element || !isOpen) return;
    const previousDescription = element.getAttribute('aria-describedby');
    element.setAttribute('aria-describedby', [previousDescription, popupId].filter(Boolean).join(' '));
    const observer = new MutationObserver(() => syncOpenElement(element));
    if (hostRef.current) observer.observe(hostRef.current, {
      childList: true, subtree: true, attributes: true, attributeFilter: ['data-request-tooltip', 'data-request-tooltip-card', 'data-request-tip'],
    });
    return () => {
      observer.disconnect();
      if (previousDescription === null) element.removeAttribute('aria-describedby');
      else element.setAttribute('aria-describedby', previousDescription);
    };
  }, [element, isOpen, popupId, hostRef, syncOpenElement]);

  React.useEffect(() => {
    if (!element || !isOpen || !element.dataset.requestTip) return;
    syncOpenElement(element);
  }, [element, isOpen, resolveTip, resolveRevision, syncOpenElement]);

  if (!target) return null;

  const afterOpenChange = (hasOpened: boolean) => {
    if (hasOpened) return;
    noteHintClosed();
    setTarget((current) => current?.isOpen ? current : null);
  };

  if (failureEventId && title) {
    return (
      <Popover
        open={isOpen}
        onOpenChange={(next) => {
          if (!next) setTarget((current) => (current?.isOpen ? { ...current, isOpen: false } : current));
        }}
        afterOpenChange={afterOpenChange}
      >
        <PopoverContent
          ref={popupRef}
          anchor={target.element}
          placement="bottomLeft"
          initialFocus={false}
          finalFocus={false}
          className={`${POPUP_CLASS} request-failure-tooltip relative`}
        >
          <RequestFailureDetail id={popupId} eventId={failureEventId} statusLabel={title} replay={replay} />
        </PopoverContent>
      </Popover>
    );
  }

  return (
    <TooltipRoot open={isOpen} onOpenChangeComplete={afterOpenChange}>
      <TooltipContent ref={popupRef} id={popupId} role="tooltip" anchor={target.element} side="top" sideOffset={6} className={card ? `${POPUP_CLASS} ${TIP_CARD_POPUP_CLASS}` : POPUP_CLASS}>
        {card ? <TipCardView card={card} /> : title}
      </TooltipContent>
    </TooltipRoot>
  );
}
