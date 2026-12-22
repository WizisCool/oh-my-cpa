import { fieldControlId, fieldRowId } from './configFields';

const FOCUSABLE = 'input, textarea, select, button, [tabindex]';

/** Whether an element is drawn; a folded group keeps its rows mounted but hidden. */
export function isDrawn(element: Element): boolean {
  return element.checkVisibility?.({ visibilityProperty: true }) ?? true;
}

/**
 * Puts the caret in a setting's control. A control that cannot take it - a stored secret's masked
 * box - or an editor that has no single box gives it to the first thing in the row that can.
 */
export function focusFieldControl(fieldId: string): void {
  const named = document.getElementById(fieldControlId(fieldId));
  const candidates = [named, ...document.querySelectorAll<HTMLElement>(`#${CSS.escape(fieldRowId(fieldId))} .setting-control :is(${FOCUSABLE})`)];
  candidates
    .find((control) => control && !control.matches(':disabled, [aria-hidden="true"], [tabindex="-1"]'))
    ?.focus({ preventScroll: true });
}
