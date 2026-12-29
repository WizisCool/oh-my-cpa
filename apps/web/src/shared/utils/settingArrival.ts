const FOCUSABLE = 'input, textarea, select, button, [tabindex]';
const activeArrivalHandlers = new WeakMap<Element, EventListener>();

/** Whether an element is drawn; a folded group keeps its rows mounted but hidden. */
export function isDrawn(element: Element): boolean {
  // A fold hides its rows by `visibility` and leaves them their boxes, so where the browser cannot be
  // asked it is that inherited value that tells, not whether there is a box.
  return element.checkVisibility?.({ visibilityProperty: true }) ?? getComputedStyle(element).visibility !== 'hidden';
}

/**
 * Puts the caret in a setting row's control: `preferred` where it can take it, else the first thing
 * in the row that can. False where the row holds nothing that can, so the caller can send focus
 * elsewhere.
 */
export function focusSettingControl(row: Element, preferred?: Element | null): boolean {
  const candidates = [preferred, ...row.querySelectorAll<HTMLElement>(`.setting-control :is(${FOCUSABLE})`)];
  const control = candidates.find((entry): entry is HTMLElement => entry instanceof HTMLElement
    && !entry.matches(':disabled, [aria-disabled="true"], [aria-hidden="true"], [tabindex="-1"]'));
  control?.focus({ preventScroll: true });
  return Boolean(control);
}

/** Lights the row a link, a search result or a listed change led to, for as long as the glow takes. */
export function lightSettingRow(row: Element): void {
  const previous = activeArrivalHandlers.get(row);
  if (previous) {
    row.removeEventListener('animationend', previous);
    activeArrivalHandlers.delete(row);
  }
  if (row.hasAttribute('data-arrived')) {
    row.removeAttribute('data-arrived');
    // Flush style before re-adding the attribute so a repeat visit restarts the keyframe animation.
    if (row instanceof HTMLElement) void row.offsetWidth;
  }
  const clear: EventListener = (event) => {
    if (event.target !== row) return;
    row.removeEventListener('animationend', clear);
    if (activeArrivalHandlers.get(row) === clear) activeArrivalHandlers.delete(row);
    row.removeAttribute('data-arrived');
  };
  activeArrivalHandlers.set(row, clear);
  row.addEventListener('animationend', clear);
  row.setAttribute('data-arrived', '');
}
