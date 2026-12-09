/**
 * Console-wide smoothing for the reader's own wheel and keyboard scrolls.
 *
 * A trackpad, a phone and macOS all deliver scrolls as a stream of small, already-smoothed offsets,
 * so the page glides. A notched mouse wheel on Windows or Linux delivers one 100px jump per notch,
 * and whether the browser animates that jump is the operating system's call: Chromium and Firefox
 * both stop animating it as soon as Windows' "Animation effects" is off. The same build therefore
 * glides on one desk and steps on the next, and the request list - a virtualized list that applies
 * every wheel delta itself - steps on every Windows desk regardless of the setting.
 *
 * This layer turns each discrete step into a glide over the `scroll` motion token
 * (`MOTION_SCROLL`) and leaves every continuous source alone: a trackpad
 * stream is already smooth, and re-smoothing it would only add latency. Touch input is never
 * intercepted, because a phone's own momentum is the smooth scroll and anything layered on top of it
 * fights the finger.
 *
 * Programmatic scrolls are not touched. A correction (`smoothScroll.ts`) must land before the next
 * statement runs, and a glide that is moving an element stops the moment anything else writes its
 * offset, so a correction always wins over a glide still in flight.
 */

import { MOTION_SCROLL } from '../theme/themeConfig';
import { easeOutCubic } from './smoothScroll';

/** Pixels one line of a line-mode wheel delta (Firefox) moves; Chromium's own line height for wheels. */
export const WHEEL_LINE_PX = 40;

/** Pixels an arrow key moves, matching what Chromium and Firefox scroll per key press. */
export const ARROW_KEY_PX = 40;

/**
 * How long after a continuous wheel event a stream is still treated as continuous.
 *
 * A trackpad occasionally emits a delta that happens to look like a notch; inside a stream that has
 * already shown itself to be continuous, that one event must not be smoothed and lag behind its
 * neighbours.
 */
export const CONTINUOUS_STREAM_MS = 200;

/**
 * How long a turning wheel stays bound to the scroller it started on.
 *
 * A wheel that is moving the page keeps moving the page when a list that scrolls on its own passes
 * under the pointer, and a wheel that has run a list to its end stops there instead of carrying on
 * into the page. Browsers bind a wheel this way natively (Chromium's scroll latch, Firefox's wheel
 * transaction); a layer that picks a scroller for every notch afresh would lose it. The window is
 * Chromium's latch for a notched wheel: notches of one spin arrive well inside it, and a reader who
 * pauses to look at what is under the pointer has started a new scroll.
 */
export const WHEEL_LATCH_MS = 500;

/** The scroller a wheel is bound to, and when it last turned. */
export interface WheelLatch<T> {
  scroller: T;
  at: number;
}

/**
 * Where a notch goes: on to the scroller the wheel is bound to (`latched`), nowhere because that
 * scroller has reached its end (`hold`), to the nearest scroller that can move (`fresh`), or to
 * nothing at all.
 */
export type WheelRoute<T> =
  | { kind: 'latched' | 'hold' | 'fresh'; scroller: T }
  | { kind: 'none' };

/**
 * routeWheel decides which scroller a notch belongs to.
 *
 * A latch holds while the wheel keeps turning and the pointer is still over the scroller it is bound
 * to; once it lapses, or the pointer has left that scroller, the notch starts a new scroll from
 * whatever is under the pointer, the way the first notch did.
 */
export function routeWheel<T>(
  latch: WheelLatch<T> | null,
  timeStamp: number,
  probe: { isOver: (scroller: T) => boolean; canMove: (scroller: T) => boolean; nearest: () => T | null },
): WheelRoute<T> {
  if (latch && timeStamp - latch.at < WHEEL_LATCH_MS && probe.isOver(latch.scroller)) {
    return { kind: probe.canMove(latch.scroller) ? 'latched' : 'hold', scroller: latch.scroller };
  }
  const scroller = probe.nearest();
  return scroller ? { kind: 'fresh', scroller } : { kind: 'none' };
}

/**
 * A notch's legacy `wheelDeltaY` is a multiple of 120 on every engine that reports it; a trackpad's
 * is an arbitrary value. The legacy field is the only signal that separates the two in pixel mode.
 */
const WHEEL_NOTCH = 120;

/** The parts of a `WheelEvent` the classification reads, so it can be decided without a DOM. */
export interface WheelSample {
  deltaMode: number;
  deltaX: number;
  deltaY: number;
  wheelDeltaY?: number;
  ctrlKey: boolean;
  shiftKey: boolean;
  altKey: boolean;
  metaKey: boolean;
}

/**
 * isDiscreteWheel decides whether a wheel event is a notch that steps rather than a stream that
 * already glides.
 *
 * Line and page modes are always notches. In pixel mode a notch is recognised by its legacy delta,
 * except on Apple platforms, where the operating system already accelerates and smooths every
 * pixel-mode source and the reader reports the console as smooth. Zoom (Ctrl/⌘), horizontal
 * (Shift, or any horizontal component) and Alt-modified wheels keep their native meaning.
 */
export function isDiscreteWheel(
  sample: WheelSample,
  { isApple, devicePixelRatio = 1 }: { isApple: boolean; devicePixelRatio?: number },
): boolean {
  if (sample.ctrlKey || sample.metaKey || sample.altKey || sample.shiftKey) return false;
  if (sample.deltaY === 0 || sample.deltaX !== 0) return false;
  if (sample.deltaMode !== 0) return true;
  if (isApple) return false;
  if (typeof sample.wheelDeltaY === 'number' && sample.wheelDeltaY !== 0) {
    if (sample.wheelDeltaY % WHEEL_NOTCH === 0) return true;
    // Under fractional display scaling or browser zoom (125%, 150%, 175%), Chromium divides
    // legacy wheelDeltaY by the scale factor and truncates to an integer (e.g. -96 at 1.25x).
    if (devicePixelRatio > 0 && devicePixelRatio !== 1 && Math.abs(sample.deltaY) >= WHEEL_LINE_PX) {
      const physicalDelta = sample.wheelDeltaY * devicePixelRatio;
      const nearestNotch = Math.round(physicalDelta / WHEEL_NOTCH) * WHEEL_NOTCH;
      if (nearestNotch !== 0 && Math.abs(physicalDelta - nearestNotch) <= Math.ceil(devicePixelRatio)) {
        return true;
      }
    }
    return false;
  }
  // An engine without the legacy field: a notch is a whole, large step; a trackpad's deltas are
  // small or fractional.
  return Number.isInteger(sample.deltaY) && Math.abs(sample.deltaY) >= WHEEL_LINE_PX;
}

/** wheelDistance converts a wheel delta to pixels, so every mode glides by what it would have jumped. */
export function wheelDistance(sample: Pick<WheelSample, 'deltaMode' | 'deltaY'>, viewportHeight: number): number {
  if (sample.deltaMode === 1) return sample.deltaY * WHEEL_LINE_PX;
  if (sample.deltaMode === 2) return sample.deltaY * pageDistance(viewportHeight);
  return sample.deltaY;
}

/**
 * pageDistance is one Page Down: the viewport less a 40px overlap, and never less than seven eighths
 * of it, which is the overlap rule both Chromium and Firefox use so the last line read stays on screen.
 */
export function pageDistance(viewportHeight: number, occludedPx = 0): number {
  const visibleHeight = Math.max(0, viewportHeight - Math.max(0, occludedPx));
  return Math.max(visibleHeight * 0.875, visibleHeight - ARROW_KEY_PX);
}

/**
 * Visible scroller height after subtracting any occluded bottom band published via
 * `scroll-padding-bottom` (for example, while the request header is expanded above a
 * permanently fullscreen-sized stream).
 */
export function visibleScrollerHeight(element: Element): number {
  const inlinePadding = element instanceof HTMLElement ? element.style.scrollPaddingBottom : '';
  const rawPadding = inlinePadding || getComputedStyle(element).scrollPaddingBottom;
  const occludedPx = Number.parseFloat(rawPadding);
  return Math.max(0, element.clientHeight - (Number.isFinite(occludedPx) && occludedPx > 0 ? occludedPx : 0));
}

/** Where a key moves a scroller: by a distance, or to one of its ends. */
export type KeyScroll = { by: number } | { to: 'start' | 'end' };

/** keyScrollFor maps a key press to a scroll, or null when the key does not scroll. */
export function keyScrollFor(key: string, shiftKey: boolean, viewportHeight: number): KeyScroll | null {
  switch (key) {
    case 'ArrowDown':
      return shiftKey ? null : { by: ARROW_KEY_PX };
    case 'ArrowUp':
      return shiftKey ? null : { by: -ARROW_KEY_PX };
    case 'PageDown':
      return { by: pageDistance(viewportHeight) };
    case 'PageUp':
      return { by: -pageDistance(viewportHeight) };
    case ' ':
      return { by: shiftKey ? -pageDistance(viewportHeight) : pageDistance(viewportHeight) };
    case 'Home':
      return shiftKey ? null : { to: 'start' };
    case 'End':
      return shiftKey ? null : { to: 'end' };
    default:
      return null;
  }
}

/**
 * glidePosition is the offset for one frame of a glide.
 *
 * Like `scrollTopAt`, a pure function of elapsed time rather than an accumulator, so a dropped frame
 * cannot drift the glide, and it returns the destination exactly once the token's duration has
 * elapsed. The easing decelerates from a non-zero start: a curve that starts at rest (the console's
 * `ease` token does) would stall at every notch of a wheel that is still turning, because each notch
 * restarts the glide from where it is.
 */
export function glidePosition(from: number, to: number, elapsedMs: number, durationMs: number): number {
  if (durationMs <= 0 || elapsedMs >= durationMs) return to;
  return from + (to - from) * easeOutCubic(elapsedMs / durationMs);
}

/**
 * A wheel event nested virtual lists coordinate through. Custom virtualized list holders apply a
 * wheel delta in one jump unless an earlier listener has claimed the event with this flag, which
 * prevents outer and inner virtualized lists from both consuming the same wheel tick.
 */
type ClaimableEvent = Event & { _virtualHandled?: boolean };

function hasVirtualHolderInner(element: Element): boolean {
  for (let child = element.firstElementChild; child; child = child.nextElementSibling) {
    if (child.localName !== 'div') continue;
    for (let grand = child.firstElementChild; grand; grand = grand.nextElementSibling) {
      const cls = typeof grand.className === 'string' ? grand.className : grand.getAttribute('class');
      if (cls !== null && cls.includes('-holder-inner')) return true;
    }
  }
  return false;
}

/**
 * A virtualized list's holder clips its overflow (`overflow-y: hidden`) and owns its wheel; its
 * `scrollTop` is the list's offset, but it is not the list's state. The filler inside it is the
 * library's structural signature, but is also present when virtualization is disabled. Native
 * holders expose `auto` overflow; their scroll listener reconciles offsets in React, so the browser
 * must own their wheel rather than racing a second offset writer.
 */
function isVirtualHolderWithStyle(element: Element, overflowY: string): boolean {
  return overflowY === 'hidden' && (virtualScrollDrivers.has(element) || hasVirtualHolderInner(element));
}

function isVirtualHolder(element: Element): boolean {
  return isVirtualHolderWithStyle(element, getComputedStyle(element).overflowY);
}

function maxScrollTop(element: Element): number {
  return Math.max(0, element.scrollHeight - element.clientHeight);
}

function inspectVerticalScroller(element: Element, checkLibraryHolder: boolean): {
  isScrollable: boolean;
  isVirtual: boolean;
  isNonVirtualLibraryHolder: boolean;
  containsOverscroll: boolean;
  maxScroll: number;
} {
  const maxScroll = maxScrollTop(element);
  if (maxScroll < 1) {
    return {
      isScrollable: false,
      isVirtual: false,
      isNonVirtualLibraryHolder: false,
      containsOverscroll: false,
      maxScroll: 0,
    };
  }
  const style = getComputedStyle(element);
  const overflowY = style.overflowY;
  const isOverflowScroller = overflowY === 'auto' || overflowY === 'scroll' || overflowY === 'overlay';
  const isDocScroller = !isOverflowScroller
    && element === document.scrollingElement
    && overflowY !== 'hidden'
    && getComputedStyle(document.body).overflowY !== 'hidden';
  const isVirtual = !isOverflowScroller && !isDocScroller && isVirtualHolderWithStyle(element, overflowY);
  const isScrollable = isOverflowScroller || isDocScroller || isVirtual;
  if (!isScrollable) {
    return {
      isScrollable: false,
      isVirtual: false,
      isNonVirtualLibraryHolder: false,
      containsOverscroll: false,
      maxScroll,
    };
  }
  const behaviour = style.overscrollBehaviorY;
  return {
    isScrollable: true,
    isVirtual,
    isNonVirtualLibraryHolder: checkLibraryHolder && !isVirtual && hasVirtualHolderInner(element),
    containsOverscroll: behaviour === 'contain' || behaviour === 'none',
    maxScroll,
  };
}

/**
 * The editable controls and composite widgets that own their keys. An arrow in a listbox moves the
 * selection, a Space on a button presses it; scrolling as well would answer one key press twice.
 */
const KEY_OWNER_SELECTOR = [
  'input',
  'textarea',
  'select',
  '[contenteditable]:not([contenteditable="false"])',
  '[role="listbox"]',
  '[role="menu"]',
  '[role="menubar"]',
  '[role="grid"]',
  '[role="treegrid"]',
  '[role="tree"]',
  '[role="tablist"]',
  '[role="slider"]',
  '[role="spinbutton"]',
  '[role="radiogroup"]',
  '[role="combobox"]',
  '[role="textbox"]',
  '[role="application"]',
].join(',');

const SPACE_OWNER_SELECTOR = 'button, a[href], summary, [role="button"], [role="link"], [role="checkbox"], [role="switch"]';

/** Wheel events a component has consumed; see `consumeWheel`. */
const consumedWheels = new WeakSet<Event>();
/** Wheel events this layer took over from a virtualized list, which therefore did not move for them. */
const claimedWheels = new WeakSet<Event>();

/** A list that exposes its own offset setter can accept a glide without synthetic wheel events. */
const virtualScrollDrivers = new WeakMap<Element, (top: number) => void>();

/**
 * registerVirtualScrollDriver lets a virtualized list take a glide as offsets rather than as wheel
 * events.
 *
 * A list that keeps its offset in its own state applies a wheel delta on its next frame, so a glide
 * that drove it that way would start a frame late and spend a second frame on every step. Being
 * handed the offset directly, the list commits the position itself and stays the only writer of it.
 */
export function registerVirtualScrollDriver(element: Element, scrollTo: (top: number) => void): () => void {
  virtualScrollDrivers.set(element, scrollTo);
  return () => {
    if (virtualScrollDrivers.get(element) === scrollTo) virtualScrollDrivers.delete(element);
  };
}

/**
 * consumeWheel tells the smoothing layer that a component has given this wheel event a meaning of
 * its own and nothing must scroll for it.
 *
 * `preventDefault` cannot say this from a React handler: React attaches its wheel listener as
 * passive, so the call is ignored and `defaultPrevented` stays false. A component that turns a notch
 * into something other than a scroll - the request list collapsing its header - calls this with the
 * native event instead.
 *
 * Returns whether the layer had taken the event over from a virtualized list. When it had, the list
 * did not apply the notch either, so nothing moved; when it had not (smoothing is off, or the notch
 * was not one this layer glides), the list has already scheduled its own jump and the caller still
 * has to undo it.
 */
export function consumeWheel(event: Event): boolean {
  consumedWheels.add(event);
  return claimedWheels.has(event);
}

interface Glide {
  from: number;
  to: number;
  /**
   * When the glide's curve starts, set on its first frame rather than at input. The first frame then
   * already shows progress: an input lands partway through a frame, so a clock started at input would
   * spend the next frame at or near zero, and a wheel still turning would stall at every notch.
   */
  startedAt: number | null;
  /** The offset this glide last wrote or requested, so a write by anyone else is detectable. */
  written: number;
  /**
   * Whether the scroller is a virtualized list's holder, which is moved through the list rather than
   * by writing its offset. Writing `scrollTop` there is undone: the list keeps the offset in React
   * state and re-applies it from an updater that runs after the next write, so every frame of the
   * glide would be dragged back one frame and the glide would read its own echo as a foreign write.
   * The list is instead handed each frame's step as a wheel event of its own, which it applies
   * through the same functional update it applies a real wheel with - one authority over the offset,
   * and the rows it renders always match the offset it shows.
   */
  isVirtual: boolean;
  /** An explicitly registered list's own offset setter, instead of its deferred wheel handler. */
  scrollVirtualTo?: (top: number) => void;
  /** Steps handed to a virtual list before the glide's first frame; see `handFirstStep`. */
  framesAhead: number;
  /**
   * The span of offsets a virtual list may report while it catches up: from where the glide (or the
   * chain of retargeted glides it continues) started to every offset it has asked for since. The list
   * applies a step on its next frame and shows it once React commits, two frames behind on a light
   * page and more on a busy one, so its reported offset trails the glide. Anywhere inside the span is
   * that lag; outside it, something else moved the list.
   */
  span: { low: number; high: number };
  /**
   * Frames left for a virtual glide that has asked for its destination while its list catches up.
   * A notch arriving meanwhile continues the chain from where the glide asked the list to be:
   * starting from where the list has got to would add whatever it still holds on top of the notch.
   * Once the list is within a rounding of the destination there is nothing left worth keeping.
   */
  settleFrames?: number;
}

/**
 * A write by someone else - a correction, the scrollbar thumb, a virtualizer re-applying the row it
 * holds - shows up as an offset more than this far from the one the glide wrote. Fractional offsets
 * round differently across engines and zoom levels, so an exact comparison would cancel every glide.
 */
const FOREIGN_WRITE_PX = 2;

/**
 * How many frames a finished virtual glide waits for its list to catch up. The list's lag is counted
 * in frames, not milliseconds - a busy page runs fewer frames, not shorter ones - so the wait is too,
 * with ample room over the two frames the list needs.
 */
const VIRTUAL_SETTLE_FRAMES = 20;

/**
 * How far a glide's first frame advances its curve: one frame at 60Hz. A fixed value rather than a
 * measured interval, because the interval around an input is the least regular one - a frame the
 * input forced, or one a long task delayed - and a first step taken from it would lurch.
 */
const FIRST_FRAME_MS = 1000 / 60;

/** isForeignWrite decides whether something other than the glide has moved its scroller. */
function isForeignWrite(offset: number, glide: Glide): boolean {
  if (!glide.isVirtual) return Math.abs(offset - glide.written) > FOREIGN_WRITE_PX;
  return offset < glide.span.low - FOREIGN_WRITE_PX || offset > glide.span.high + FOREIGN_WRITE_PX;
}

/**
 * handStep hands a virtualized list one step of a glide.
 *
 * The list defers every wheel delta to its next animation frame, and any wheel it sees - the reader's
 * own notch included, although this layer has claimed it - cancels that frame before it decides to
 * ignore the event. The deltas it has collected are kept and applied by the next frame it schedules,
 * so a step of zero re-arms a cancelled frame without moving anything.
 */
function handStep(element: Element, deltaY: number): void {
  element.dispatchEvent(new WheelEvent('wheel', { deltaY, cancelable: true }));
}

function extendSpan(glide: Glide, position: number): void {
  glide.span = { low: Math.min(glide.span.low, position), high: Math.max(glide.span.high, position) };
}

export interface ScrollSmoothing {
  setEnabled: (isEnabled: boolean) => void;
  dispose: () => void;
}

interface ResolvedScroller {
  scroller: Element;
  isVirtual: boolean;
  maxScroll: number;
}

interface PendingWheel {
  event: WheelEvent;
  scroller: Element;
  isVirtual: boolean;
  maxScroll: number;
  distance: number;
  isHold: boolean;
}

interface ActiveLatch extends WheelLatch<Element> {
  isVirtual: boolean;
}

interface PlannedWrite {
  element: Element;
  glide: Glide;
  position: number;
  stepPx: number;
  isDone: boolean;
}

/**
 * installScrollSmoothing attaches the console-wide wheel and keyboard listeners.
 *
 * Wheel handling is split across two phases on `window`. The capture phase runs before any element
 * listener: it decides whether the event is a notch this layer will glide and, when the scroller is a
 * virtualized list, claims it so the list does not jump as well. The bubble phase runs after every
 * element listener: a component that called `preventDefault` natively, or `consumeWheel` from React
 * (the request list does, to collapse its header on the first notch instead of scrolling), has said
 * the scroll must not happen, and the glide is dropped. Only then does this layer take the scroll
 * over.
 */
export function installScrollSmoothing({ durationMs = MOTION_SCROLL.duration }: { durationMs?: number } = {}): ScrollSmoothing {
  let isEnabled = true;
  let isDisposed = false;
  let isAttached = false;
  let lastContinuousAt = Number.NEGATIVE_INFINITY;
  let pendingWheel: PendingWheel | null = null;
  let latch: ActiveLatch | null = null;
  let lastPointerTarget: Element | null = null;
  let frame = 0;
  const glides = new Map<Element, Glide>();
  const plannedWrites: PlannedWrite[] = [];
  const isApple = /Mac|iPhone|iPad|iPod/.test(
    (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData?.platform || navigator.platform || '',
  );

  /** The destination a scroller is heading to: a glide's target, or where it already is. */
  const destinationOf = (element: Element) => glides.get(element)?.to ?? element.scrollTop;

  const canMoveInWithMax = (element: Element, direction: number, maxScroll: number) => {
    const destination = destinationOf(element);
    return direction > 0 ? destination < maxScroll - 0.5 : destination > 0.5;
  };

  /**
   * The nearest scroller from `start` outward that can still move in `direction`. The walk reaches
   * the document's own scroller last, and stops early at a scroller that contains its overscroll,
   * as the native scroll would.
   */
  const findScroller = (start: Element | null, direction: number): ResolvedScroller | null => {
    for (let element = start; element; element = element.parentElement) {
      const info = inspectVerticalScroller(element, true);
      if (!info.isScrollable) continue;
      // A nonvirtual library holder still mirrors scroll offsets through deferred React state.
      // Driving its offset frame by frame races that updater, which can undo the glide's last step.
      if (info.isNonVirtualLibraryHolder) return null;
      if (canMoveInWithMax(element, direction, info.maxScroll)) {
        return { scroller: element, isVirtual: info.isVirtual, maxScroll: info.maxScroll };
      }
      if (info.containsOverscroll) return null;
    }
    return null;
  };

  const applyGlideWrite = (element: Element, glide: Glide, position: number, stepPx: number, isDone: boolean) => {
    if (glide.isVirtual) {
      if (stepPx !== 0) {
        if (glide.scrollVirtualTo) glide.scrollVirtualTo(position);
        else handStep(element, stepPx);
        glide.written = position;
        extendSpan(glide, position);
      }
      if (isDone) glide.settleFrames = VIRTUAL_SETTLE_FRAMES;
    } else {
      if (isDone || Math.abs(position - glide.written) >= 0.25) {
        element.scrollTop = position;
        // `position` is already clamped to [0, maxScroll] from the read phase; avoiding an
        // immediate post-write `element.scrollTop` readback eliminates per-frame layout thrashing
        // while staying well inside FOREIGN_WRITE_PX (2px) for subpixel browser rounding.
        glide.written = position;
      }
      if (isDone) glides.delete(element);
    }
  };

  const step = (now: number) => {
    frame = 0;
    const isSingle = glides.size === 1;
    if (!isSingle) plannedWrites.length = 0;

    // Phase 1 (Read): gather scrollTop and maxScrollTop before any DOM write so no frame
    // triggers read-after-write synchronous layout across active scrollers.
    for (const [element, glide] of glides) {
      if (!element.isConnected) {
        glides.delete(element);
        continue;
      }
      const currentTop = element.scrollTop;
      if (isForeignWrite(currentTop, glide)) {
        glides.delete(element);
        continue;
      }
      if (glide.settleFrames !== undefined) {
        // The list only moves toward the destination now, so the span it may report narrows to what
        // is left of that way; a correction moving it anywhere else ends the chain.
        glide.span = { low: Math.min(currentTop, glide.written), high: Math.max(currentTop, glide.written) };
        glide.settleFrames -= 1;
        if (Math.abs(currentTop - glide.written) <= FOREIGN_WRITE_PX || glide.settleFrames <= 0) glides.delete(element);
        continue;
      }
      // Content can grow or shrink under a glide (a virtualized list measures rows as they render),
      // so the destination is re-clamped every frame rather than trusted from the input.
      const maxScroll = maxScrollTop(element);
      glide.to = Math.min(glide.to, maxScroll);
      glide.startedAt ??= now - FIRST_FRAME_MS * (glide.framesAhead + 1);
      const elapsed = now - glide.startedAt;
      const isDone = elapsed >= durationMs;
      const rawPosition = glidePosition(glide.from, glide.to, elapsed, durationMs);
      if (glide.isVirtual) {
        const rounded = isDone ? Math.round(glide.to) : Math.round(rawPosition);
        const stepPx = rounded - glide.written;
        if (isSingle) {
          applyGlideWrite(element, glide, rounded, stepPx, isDone);
        } else {
          plannedWrites.push({ element, glide, position: rounded, stepPx, isDone });
        }
      } else {
        const clampedPos = rawPosition <= 0 ? 0 : rawPosition >= maxScroll ? maxScroll : rawPosition;
        if (isSingle) {
          applyGlideWrite(element, glide, clampedPos, 0, isDone);
        } else {
          plannedWrites.push({ element, glide, position: clampedPos, stepPx: 0, isDone });
        }
      }
    }

    // Phase 2 (Write): commit all scroller updates after every read has completed.
    if (!isSingle && plannedWrites.length > 0) {
      for (let i = 0; i < plannedWrites.length; i += 1) {
        const write = plannedWrites[i];
        applyGlideWrite(write.element, write.glide, write.position, write.stepPx, write.isDone);
      }
      plannedWrites.length = 0;
    }

    if (glides.size > 0) frame = requestAnimationFrame(step);
  };

  /**
   * handFirstStep starts a virtual glide from inside the input event.
   *
   * A step handed over during a frame is applied on the list's next frame and shown on the one after,
   * so a glide that waited for its own first frame would start a frame later than the list's native
   * jump would have. Handed over now, the first step lands on the frame the jump would have, and the
   * glide adds no latency. A glide that continues a chain hands nothing: the list still holds the
   * previous glide's last step, and adding the new one would show two frames of travel at once. It
   * re-arms the list's frame instead, which the reader's notch has just cancelled.
   *
   * Either way the glide's own frame is then requested again, after the list's: frames run in the
   * order they were requested, and a step handed over before the list's frame has run would cancel
   * that frame and leave one frame on screen without movement.
   */
  const handFirstStep = (element: Element, glide: Glide, continuesChain: boolean) => {
    if (continuesChain) {
      if (!glide.scrollVirtualTo) handStep(element, 0);
    } else {
      const rounded = Math.round(glidePosition(glide.from, glide.to, FIRST_FRAME_MS, durationMs));
      if (rounded !== glide.written) {
        if (glide.scrollVirtualTo) glide.scrollVirtualTo(rounded);
        else handStep(element, rounded - glide.written);
        glide.written = rounded;
        extendSpan(glide, rounded);
      }
      glide.framesAhead = 1;
    }
    if (frame) cancelAnimationFrame(frame);
    frame = requestAnimationFrame(step);
  };

  const glideTo = (element: Element, destination: number, knownVirtual?: boolean, knownMaxScroll?: number) => {
    const maxScroll = knownMaxScroll ?? maxScrollTop(element);
    const to = Math.min(Math.max(destination, 0), maxScroll);
    const current = glides.get(element);
    const isVirtual = knownVirtual ?? isVirtualHolder(element);
    // A virtual list's offset trails the glide, so a retarget continues from where the glide asked it
    // to be rather than from where it has got to, and keeps the span the list may still be crossing.
    const continuesChain = isVirtual && current !== undefined;
    const from = continuesChain ? current.written : element.scrollTop;
    const span = continuesChain ? current.span : { low: from, high: from };
    // A new step retargets the glide from where it is now, so a turning wheel accelerates instead of
    // queueing notches behind each other.
    const glide: Glide = {
      from, to, startedAt: null, written: from, isVirtual, framesAhead: 0, span,
      scrollVirtualTo: isVirtual ? virtualScrollDrivers.get(element) : undefined,
    };
    glides.set(element, glide);
    if (isVirtual) {
      handFirstStep(element, glide, continuesChain);
    } else if (!frame) {
      frame = requestAnimationFrame(step);
    }
  };

  const onWheelCapture = (event: WheelEvent) => {
    pendingWheel = null;
    // The steps this layer hands a virtual list are wheel events too; they are already smooth.
    if (!isEnabled || !event.cancelable || !event.isTrusted) return;
    const rawWheelDeltaY = (event as WheelEvent & { wheelDeltaY?: number }).wheelDeltaY;
    const needsDpr = event.deltaMode === 0 && !isApple && typeof rawWheelDeltaY === 'number' && rawWheelDeltaY !== 0 && rawWheelDeltaY % WHEEL_NOTCH !== 0;
    if (!isDiscreteWheel(event, { isApple, devicePixelRatio: needsDpr ? (window.devicePixelRatio || 1) : 1 })) {
      lastContinuousAt = event.timeStamp;
      latch = null;
      return;
    }
    if (event.timeStamp - lastContinuousAt < CONTINUOUS_STREAM_MS) return;
    const target = event.target instanceof Element ? event.target : null;
    const direction = Math.sign(event.deltaY);
    let resolvedMaxScroll = 0;
    let resolvedIsVirtual = false;
    let latchedMaxScroll: number | null = null;
    const readLatchedMaxScroll = (element: Element) => {
      if (latchedMaxScroll === null) latchedMaxScroll = maxScrollTop(element);
      return latchedMaxScroll;
    };
    const route = routeWheel(latch, event.timeStamp, {
      isOver: (element) =>
        element.isConnected && target !== null && element.contains(target) && readLatchedMaxScroll(element) >= 1,
      canMove: (element) => {
        if (latch && latch.scroller === element && element !== document.scrollingElement) {
          const maxScroll = readLatchedMaxScroll(element);
          if (maxScroll < 1) return false;
          resolvedMaxScroll = maxScroll;
          resolvedIsVirtual = latch.isVirtual;
          return canMoveInWithMax(element, direction, maxScroll);
        }
        const info = inspectVerticalScroller(element, false);
        if (!info.isScrollable) return false;
        resolvedMaxScroll = info.maxScroll;
        resolvedIsVirtual = info.isVirtual;
        return canMoveInWithMax(element, direction, info.maxScroll);
      },
      nearest: () => {
        const found = findScroller(target, direction);
        if (!found) return null;
        resolvedMaxScroll = found.maxScroll;
        resolvedIsVirtual = found.isVirtual;
        return found.scroller;
      },
    });
    if (route.kind === 'none') {
      latch = null;
      return;
    }
    const { scroller } = route;
    if (route.kind === 'hold') {
      resolvedIsVirtual = latch?.scroller === scroller ? latch.isVirtual : isVirtualHolder(scroller);
    }
    const distance = wheelDistance(event, event.deltaMode === 2 ? visibleScrollerHeight(scroller) : scroller.clientHeight);
    // A bound wheel passes over whatever lies inside its scroller, so a virtualized list it crosses
    // must not take the notch for itself.
    if (route.kind !== 'fresh' || resolvedIsVirtual) {
      (event as ClaimableEvent)._virtualHandled = true;
      claimedWheels.add(event);
    }
    pendingWheel = {
      event,
      scroller,
      isVirtual: resolvedIsVirtual,
      maxScroll: resolvedMaxScroll,
      distance,
      isHold: route.kind === 'hold',
    };
  };

  const onWheelBubble = (event: WheelEvent) => {
    const pending = pendingWheel;
    pendingWheel = null;
    if (!pending || pending.event !== event) return;
    if (event.defaultPrevented || consumedWheels.has(event)) {
      if (consumedWheels.has(event) && event.cancelable) event.preventDefault();
      // A descendant turned this notch into its own gesture (such as folding the request header),
      // so nothing scrolled and any prior scroll latch belongs to an earlier gesture.
      latch = null;
      return;
    }
    event.preventDefault();
    if (!pending.isHold) {
      // Commit/refresh the latch only when this notch actually scrolls the target scroller;
      // holding at a boundary must expire WHEEL_LATCH_MS after the last real movement rather
      // than renewing forever while the reader tries to scroll a newly mounted child list.
      latch = { scroller: pending.scroller, at: event.timeStamp, isVirtual: pending.isVirtual };
      glideTo(pending.scroller, destinationOf(pending.scroller) + pending.distance, pending.isVirtual, pending.maxScroll);
    }
  };

  const onPointerDown = (event: PointerEvent) => {
    lastPointerTarget = event.target instanceof Element ? event.target : null;
  };

  const onKeyDown = (event: KeyboardEvent) => {
    if (!isEnabled || event.defaultPrevented || event.isComposing) return;
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    const probe = keyScrollFor(event.key, event.shiftKey, 0);
    if (!probe) return;
    const focused = event.target instanceof Element ? event.target : null;
    if (focused?.closest(KEY_OWNER_SELECTOR)) return;
    if (event.key === ' ' && focused?.closest(SPACE_OWNER_SELECTOR)) return;
    // With nothing focused the browser scrolls the region the reader last clicked in, so start there.
    const isUnfocused = !focused || focused === document.body || focused === document.documentElement;
    const start = isUnfocused
      ? lastPointerTarget?.isConnected
        ? lastPointerTarget
        : document.querySelector('[data-scroll-root]')
      : focused;
    const direction = 'by' in probe ? Math.sign(probe.by) : probe.to === 'end' ? 1 : -1;
    const found = findScroller(start, direction);
    if (!found) return;
    const { scroller, isVirtual, maxScroll } = found;
    const move = keyScrollFor(event.key, event.shiftKey, visibleScrollerHeight(scroller));
    if (!move) return;
    event.preventDefault();
    if ('by' in move) {
      glideTo(scroller, destinationOf(scroller) + move.by, isVirtual, maxScroll);
    } else {
      glideTo(scroller, move.to === 'start' ? 0 : maxScroll, isVirtual, maxScroll);
    }
  };

  const attachListeners = () => {
    if (isAttached || isDisposed) return;
    isAttached = true;
    window.addEventListener('wheel', onWheelCapture, { capture: true, passive: false });
    window.addEventListener('wheel', onWheelBubble, { passive: false });
    window.addEventListener('keydown', onKeyDown);
    window.addEventListener('pointerdown', onPointerDown, { capture: true, passive: true });
  };

  const detachListeners = () => {
    if (!isAttached) return;
    isAttached = false;
    window.removeEventListener('wheel', onWheelCapture, { capture: true });
    window.removeEventListener('wheel', onWheelBubble);
    window.removeEventListener('keydown', onKeyDown);
    window.removeEventListener('pointerdown', onPointerDown, { capture: true });
  };

  attachListeners();

  return {
    setEnabled: (next) => {
      if (isDisposed || isEnabled === next) return;
      isEnabled = next;
      if (!next) {
        // Removing non-passive wheel listeners when smoothing is off restores native
        // compositor-thread scrolling across the entire document.
        detachListeners();
        if (frame) {
          cancelAnimationFrame(frame);
          frame = 0;
        }
        pendingWheel = null;
        glides.clear();
        latch = null;
      } else {
        attachListeners();
      }
    },
    dispose: () => {
      isDisposed = true;
      isEnabled = false;
      detachListeners();
      if (frame) cancelAnimationFrame(frame);
      frame = 0;
      pendingWheel = null;
      glides.clear();
      latch = null;
    },
  };
}
