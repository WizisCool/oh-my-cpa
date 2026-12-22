import type React from 'react';
import { hasOpenOverlay, useShortcut } from './shortcuts';

/** Marks an element as one record of a list, which J and K walk through. */
export const RECORD_ATTRIBUTE = 'data-record';

/**
 * What makes a row or card a record: J and K reach it, and Enter opens it. It takes focus from those
 * keys without adding a tab stop before every control inside it, and Enter on one of those controls
 * stays that control's own.
 */
export function recordProps(key: React.Key, onOpen: (record: HTMLElement) => void) {
  return {
    [RECORD_ATTRIBUTE]: String(key),
    tabIndex: -1,
    onKeyDown: (event: React.KeyboardEvent<HTMLElement>) => {
      if (event.key === 'Enter' && event.target === event.currentTarget) onOpen(event.currentTarget);
    },
  };
}

/** The records on screen in reading order, whichever layout or how many tables draw them. */
function visibleRecords(): HTMLElement[] {
  return [...document.querySelectorAll<HTMLElement>(`main [${RECORD_ATTRIBUTE}]`)]
    .filter((record) => record.checkVisibility?.() ?? true);
}

function reach(record: HTMLElement): void {
  record.focus({ preventScroll: true });
  record.scrollIntoView({ block: 'nearest' });
}

function findRecord(key: React.Key): HTMLElement | undefined {
  return visibleRecords().find((record) => record.getAttribute(RECORD_ATTRIBUTE) === String(key));
}

/**
 * Hands focus to the record a closing drawer showed, which may not be the one it was opened from.
 * False where the page does not draw that record, so focus can go back to what opened the drawer.
 */
export function returnToRecord(key: React.Key): boolean {
  if (!findRecord(key)) return false;
  // The page behind is inert until the drawer has let go of it.
  requestAnimationFrame(() => {
    // A drawer that closed by opening another surface has handed focus on already.
    const record = hasOpenOverlay() ? undefined : findRecord(key);
    if (record) reach(record);
  });
  return true;
}

/**
 * Walks the page's records with J and K, as the drawer that opens one of them does, so the hands stay
 * where they are between the list and the record. The shell binds the keys once; a list only spreads
 * `recordProps` on its rows.
 */
export function useRecordKeys(): void {
  const step = (direction: -1 | 1) => {
    const records = visibleRecords();
    if (records.length === 0) return;
    const current = document.activeElement?.closest<HTMLElement>(`[${RECORD_ATTRIBUTE}]`) ?? null;
    const index = current ? records.indexOf(current) : -1;
    if (index < 0) reach(direction === 1 ? records[0] : records[records.length - 1]);
    else reach(records[Math.min(records.length - 1, Math.max(0, index + direction))]);
  };
  useShortcut('j', () => step(1));
  useShortcut('k', () => step(-1));
}
