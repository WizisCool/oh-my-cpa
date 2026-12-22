import { fieldControlId, fieldRowId } from './configFields';

const FOCUSABLE = 'input, textarea, select, button, [tabindex]';

/** Whether an element is drawn; a folded group keeps its rows mounted but hidden. */
export function isDrawn(element: Element): boolean {
  // A fold hides its rows by `visibility` and leaves them their boxes, so where the browser cannot be
  // asked it is that inherited value that tells, not whether there is a box.
  return element.checkVisibility?.({ visibilityProperty: true }) ?? getComputedStyle(element).visibility !== 'hidden';
}

/** Moves focus to a group a jump landed on, so the keyboard goes on from there and not from where it was. */
export function focusGroup(group: HTMLElement): void {
  group.tabIndex = -1;
  group.focus({ preventScroll: true });
}

/**
 * Puts the caret in a setting's control. A control that cannot take it - a stored secret's masked
 * box - or an editor that has no single box gives it to the first thing in the row that can. False
 * where the row is not on screen or holds nothing that can, so the caller can send focus elsewhere.
 */
export function focusFieldControl(fieldId: string): boolean {
  const row = document.getElementById(fieldRowId(fieldId));
  if (row && !isDrawn(row)) return false;
  const candidates = [document.getElementById(fieldControlId(fieldId)), ...document.querySelectorAll<HTMLElement>(`#${CSS.escape(fieldRowId(fieldId))} .setting-control :is(${FOCUSABLE})`)];
  const control = candidates.find((entry) => entry && !entry.matches(':disabled, [aria-hidden="true"], [tabindex="-1"]'));
  control?.focus({ preventScroll: true });
  return Boolean(control);
}
