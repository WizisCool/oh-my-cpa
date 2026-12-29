import { focusSettingControl, isDrawn } from '../../../shared/utils/settingArrival';
import { fieldControlId, fieldRowId } from './configFields';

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
  const control = document.getElementById(fieldControlId(fieldId));
  return row ? focusSettingControl(row, control) : Boolean(control && focusSettingControl(control, control));
}
