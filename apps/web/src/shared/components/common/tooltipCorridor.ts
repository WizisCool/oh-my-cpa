/**
 * Geometry for keeping an open tooltip reachable while the pointer travels from its trigger
 * to its popup (WCAG 2.1 SC 1.4.13, Hoverable).
 *
 * A plain fixed exit timer fails in two everyday layouts:
 *   1. A sibling tooltip trigger sits in the `sideOffset` gap or on the diagonal path toward a
 *      wider dialog/card popup (e.g., a balance card whose controls sit at the far edge). Because
 *      the active tooltip keeps the shared group warm, brushing that sibling opens it in 0ms and
 *      closes the card before the pointer arrives.
 *   2. Moving slowly across the gap or diagonally across a wider card takes longer than a short
 *      fixed grace timer, dismissing the card mid-flight while the pointer is aimed straight at it.
 *
 * The corridor is the union of:
 *   - the rectangular trough directly between the overlapping edges of trigger and popup; and
 *   - the safe approach quadrilateral from the pointer's exit apex on the trigger to the popup's
 *     facing silhouette.
 */

export type CorridorSide = 'top' | 'bottom' | 'left' | 'right';

export interface CorridorRect {
  left: number;
  right: number;
  top: number;
  bottom: number;
  width: number;
  height: number;
}

export interface CorridorPoint {
  x: number;
  y: number;
}

export interface HoverCorridorSnapshot {
  kind: 'approach' | 'trough';
  side: CorridorSide;
  /** The pointer location on (or just leaving) the trigger where the transit began. */
  apex: CorridorPoint;
  /** The first pointer location observed outside the trigger. */
  leavePoint: CorridorPoint;
}

/**
 * Upper bound on extending a tooltip's exit grace while the pointer moves through its corridor,
 * so even a slow trackpad or magnifier diagonal crossing finishes comfortably without ever letting
 * repeated in-corridor jitter keep a tooltip open indefinitely.
 */
export const MAX_CORRIDOR_TRANSIT_MS = 1200;

/** Distance (px) a pointer may back away from the popup inside the approach cone before exit resumes. */
export const CORRIDOR_BACKTRACK_PX = 6;

const TROUGH_PAD_PX = 2;
const APEX_PAD_PX = 4;
const EDGE_PAD_PX = 2;

export function hasUsableRect(rect: CorridorRect | null | undefined): rect is CorridorRect {
  return Boolean(rect && rect.width > 0 && rect.height > 0);
}

/** True when the positioner has finished Floating UI layout (Base UI paints opacity: 0 before it). */
export function isPositionedPopup(popup: HTMLElement | null): popup is HTMLElement {
  if (!popup || !popup.isConnected) return false;
  if (popup.parentElement?.style.opacity === '0') return false;
  return hasUsableRect(popup.getBoundingClientRect());
}

export function resolvePopupSide(
  trigger: CorridorRect,
  popup: CorridorRect,
  explicitSide?: string | null,
): CorridorSide {
  if (
    explicitSide === 'top' ||
    explicitSide === 'bottom' ||
    explicitSide === 'left' ||
    explicitSide === 'right'
  ) {
    return explicitSide;
  }
  if (popup.bottom <= trigger.top + TROUGH_PAD_PX) return 'top';
  if (popup.top >= trigger.bottom - TROUGH_PAD_PX) return 'bottom';
  if (popup.right <= trigger.left + TROUGH_PAD_PX) return 'left';
  if (popup.left >= trigger.right - TROUGH_PAD_PX) return 'right';
  const dx = (popup.left + popup.right) / 2 - (trigger.left + trigger.right) / 2;
  const dy = (popup.top + popup.bottom) / 2 - (trigger.top + trigger.bottom) / 2;
  if (Math.abs(dy) >= Math.abs(dx)) return dy <= 0 ? 'top' : 'bottom';
  return dx <= 0 ? 'left' : 'right';
}

export function isPointInRect(point: CorridorPoint, rect: CorridorRect, pad = 0): boolean {
  return (
    point.x >= rect.left - pad &&
    point.x <= rect.right + pad &&
    point.y >= rect.top - pad &&
    point.y <= rect.bottom + pad
  );
}

/** Remaining primary-axis distance from `point` to the popup edge facing `trigger`. */
export function distanceToPopup(
  point: CorridorPoint,
  popup: CorridorRect,
  side: CorridorSide,
): number {
  switch (side) {
    case 'top':
      return Math.max(0, point.y - popup.bottom);
    case 'bottom':
      return Math.max(0, popup.top - point.y);
    case 'left':
      return Math.max(0, point.x - popup.right);
    case 'right':
      return Math.max(0, popup.left - point.x);
  }
}

/**
 * The rectangular gap directly between the overlapping edges of trigger and popup.
 * Crossing straight across the `sideOffset` gap always passes through this band.
 */
export function isPointInTrough(
  point: CorridorPoint,
  trigger: CorridorRect,
  popup: CorridorRect,
  side: CorridorSide,
  pad = TROUGH_PAD_PX,
): boolean {
  if (side === 'top' || side === 'bottom') {
    const overlapLeft = Math.max(trigger.left, popup.left);
    const overlapRight = Math.min(trigger.right, popup.right);
    if (overlapLeft > overlapRight) return false;
    const minY = side === 'top' ? Math.min(popup.bottom, trigger.top) : Math.min(trigger.bottom, popup.top);
    const maxY = side === 'top' ? Math.max(popup.bottom, trigger.top) : Math.max(trigger.bottom, popup.top);
    return (
      point.x >= overlapLeft - pad &&
      point.x <= overlapRight + pad &&
      point.y >= minY - pad &&
      point.y <= maxY + pad
    );
  }
  const overlapTop = Math.max(trigger.top, popup.top);
  const overlapBottom = Math.min(trigger.bottom, popup.bottom);
  if (overlapTop > overlapBottom) return false;
  const minX = side === 'left' ? Math.min(popup.right, trigger.left) : Math.min(trigger.right, popup.left);
  const maxX = side === 'left' ? Math.max(popup.right, trigger.left) : Math.max(trigger.right, popup.left);
  return (
    point.x >= minX - pad &&
    point.x <= maxX + pad &&
    point.y >= overlapTop - pad &&
    point.y <= overlapBottom + pad
  );
}

function hasIntersectingEdge(
  px: number,
  py: number,
  x1: number,
  y1: number,
  x2: number,
  y2: number,
): boolean {
  return (y1 >= py) !== (y2 >= py) && px <= ((x2 - x1) * (py - y1)) / (y2 - y1) + x1;
}

function isPointInQuad(
  point: CorridorPoint,
  x1: number,
  y1: number,
  x2: number,
  y2: number,
  x3: number,
  y3: number,
  x4: number,
  y4: number,
): boolean {
  let inside = false;
  if (hasIntersectingEdge(point.x, point.y, x1, y1, x2, y2)) inside = !inside;
  if (hasIntersectingEdge(point.x, point.y, x2, y2, x3, y3)) inside = !inside;
  if (hasIntersectingEdge(point.x, point.y, x3, y3, x4, y4)) inside = !inside;
  if (hasIntersectingEdge(point.x, point.y, x4, y4, x1, y1)) inside = !inside;
  return inside;
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), max);
}

function isLeavingOppositeSide(
  apex: CorridorPoint,
  leavePoint: CorridorPoint,
  trigger: CorridorRect,
  side: CorridorSide,
): boolean {
  switch (side) {
    case 'top':
      if (leavePoint.y > trigger.bottom) return true;
      return (
        leavePoint.y >= trigger.bottom - 1 &&
        leavePoint.x >= trigger.left &&
        leavePoint.x <= trigger.right &&
        leavePoint.y >= apex.y
      );
    case 'bottom':
      if (leavePoint.y < trigger.top) return true;
      return (
        leavePoint.y <= trigger.top + 1 &&
        leavePoint.x >= trigger.left &&
        leavePoint.x <= trigger.right &&
        leavePoint.y <= apex.y
      );
    case 'left':
      if (leavePoint.x > trigger.right) return true;
      return (
        leavePoint.x >= trigger.right - 1 &&
        leavePoint.y >= trigger.top &&
        leavePoint.y <= trigger.bottom &&
        leavePoint.x >= apex.x
      );
    case 'right':
      if (leavePoint.x < trigger.left) return true;
      return (
        leavePoint.x <= trigger.left + 1 &&
        leavePoint.y >= trigger.top &&
        leavePoint.y <= trigger.bottom &&
        leavePoint.x <= apex.x
      );
  }
}

/**
 * True when `point` lies inside the safe approach cone from the trigger exit `apex` toward `popup`.
 * Rejects exits out the side opposite the popup and movements retreating behind the exit apex.
 */
export function isPointInApproachPolygon(
  point: CorridorPoint,
  apex: CorridorPoint,
  leavePoint: CorridorPoint,
  trigger: CorridorRect,
  popup: CorridorRect,
  side: CorridorSide,
): boolean {
  if (isLeavingOppositeSide(apex, leavePoint, trigger, side)) return false;
  const ax = clamp(apex.x, trigger.left, trigger.right);
  const ay = clamp(apex.y, trigger.top, trigger.bottom);
  switch (side) {
    case 'top': {
      const baseY = Math.min(ay + APEX_PAD_PX, trigger.bottom);
      if (point.y > baseY || baseY < popup.bottom - 1) return false;
      const leftY = ax < popup.left ? popup.top : popup.bottom;
      const rightY = ax > popup.right ? popup.top : popup.bottom;
      return isPointInQuad(
        point,
        ax - EDGE_PAD_PX,
        baseY,
        popup.left - EDGE_PAD_PX,
        leftY,
        popup.right + EDGE_PAD_PX,
        rightY,
        ax + EDGE_PAD_PX,
        baseY,
      );
    }
    case 'bottom': {
      const baseY = Math.max(ay - APEX_PAD_PX, trigger.top);
      if (point.y < baseY || baseY > popup.top + 1) return false;
      const leftY = ax < popup.left ? popup.bottom : popup.top;
      const rightY = ax > popup.right ? popup.bottom : popup.top;
      return isPointInQuad(
        point,
        ax - EDGE_PAD_PX,
        baseY,
        popup.left - EDGE_PAD_PX,
        leftY,
        popup.right + EDGE_PAD_PX,
        rightY,
        ax + EDGE_PAD_PX,
        baseY,
      );
    }
    case 'left': {
      const baseX = Math.min(ax + APEX_PAD_PX, trigger.right);
      if (point.x > baseX || baseX < popup.right - 1) return false;
      const topX = ay < popup.top ? popup.left : popup.right;
      const bottomX = ay > popup.bottom ? popup.left : popup.right;
      return isPointInQuad(
        point,
        baseX,
        ay - EDGE_PAD_PX,
        topX,
        popup.top - EDGE_PAD_PX,
        bottomX,
        popup.bottom + EDGE_PAD_PX,
        baseX,
        ay + EDGE_PAD_PX,
      );
    }
    case 'right': {
      const baseX = Math.max(ax - APEX_PAD_PX, trigger.left);
      if (point.x < baseX || baseX > popup.left + 1) return false;
      const topX = ay < popup.top ? popup.right : popup.left;
      const bottomX = ay > popup.bottom ? popup.right : popup.left;
      return isPointInQuad(
        point,
        baseX,
        ay - EDGE_PAD_PX,
        topX,
        popup.top - EDGE_PAD_PX,
        bottomX,
        popup.bottom + EDGE_PAD_PX,
        baseX,
        ay + EDGE_PAD_PX,
      );
    }
  }
}

/**
 * Evaluates whether `point` is still protected by an active hover corridor between `trigger` and `popup`.
 */
export function isPointInHoverCorridor(
  point: CorridorPoint,
  corridor: HoverCorridorSnapshot,
  trigger: CorridorRect,
  popup: CorridorRect,
): boolean {
  if (!hasUsableRect(trigger) || !hasUsableRect(popup)) return false;
  if (isPointInRect(point, popup, 1) || isPointInRect(point, trigger, 0)) return true;
  if (isPointInTrough(point, trigger, popup, corridor.side)) return true;
  if (corridor.kind === 'trough') return false;
  return isPointInApproachPolygon(point, corridor.apex, corridor.leavePoint, trigger, popup, corridor.side);
}

function isMovingTowardPopup(
  apex: CorridorPoint,
  leavePoint: CorridorPoint,
  side: CorridorSide,
): boolean {
  switch (side) {
    case 'top':
      return leavePoint.y < apex.y;
    case 'bottom':
      return leavePoint.y > apex.y;
    case 'left':
      return leavePoint.x < apex.x;
    case 'right':
      return leavePoint.x > apex.x;
  }
}

/**
 * Starts a hover corridor when the pointer leaves `trigger` (approach) or `popup` (trough back
 * to trigger), returning `null` if the pointer is already outside the protected zone.
 */
export function createHoverCorridor(
  kind: 'approach' | 'trough',
  leavePoint: CorridorPoint,
  lastTriggerPoint: CorridorPoint | null,
  trigger: CorridorRect,
  popup: CorridorRect,
  explicitSide?: string | null,
): HoverCorridorSnapshot | null {
  if (!hasUsableRect(trigger) || !hasUsableRect(popup)) return null;
  const side = resolvePopupSide(trigger, popup, explicitSide);
  const hasLastTriggerPoint =
    kind === 'approach' && lastTriggerPoint !== null && isPointInRect(lastTriggerPoint, trigger, 2);
  const apex = hasLastTriggerPoint ? lastTriggerPoint : leavePoint;
  if (kind === 'approach' && isLeavingOppositeSide(apex, leavePoint, trigger, side)) return null;
  if (
    kind === 'approach' &&
    hasLastTriggerPoint &&
    !isPointInRect(leavePoint, popup, 1) &&
    !isPointInRect(leavePoint, trigger, 0) &&
    !isPointInTrough(leavePoint, trigger, popup, side) &&
    !isMovingTowardPopup(apex, leavePoint, side)
  ) {
    return null;
  }
  const snapshot: HoverCorridorSnapshot = { kind, side, apex, leavePoint };
  return isPointInHoverCorridor(leavePoint, snapshot, trigger, popup) ? snapshot : null;
}
