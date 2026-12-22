import { hasOpenOverlay, useShortcut } from './shortcuts';

/** Marks an element as one record of a list, which J and K walk through. */
export const RECORD_ATTRIBUTE = 'data-record';

/** The records on screen in reading order, whichever layout or how many tables draw them. */
function visibleRecords(): HTMLElement[] {
  return [...document.querySelectorAll<HTMLElement>(`main [${RECORD_ATTRIBUTE}]`)]
    .filter((record) => record.checkVisibility?.() ?? true);
}

function reach(record: HTMLElement): void {
  record.focus({ preventScroll: true });
  record.scrollIntoView({ block: 'nearest' });
}

/** Puts focus on one record of the page, where a drawer that paged on from it should return. */
export function focusRecord(key: string | undefined): void {
  // A drawer that closed by opening another surface has handed focus on already.
  if (hasOpenOverlay()) return;
  const record = key === undefined ? undefined : visibleRecords().find((entry) => entry.getAttribute(RECORD_ATTRIBUTE) === key);
  if (record) reach(record);
}

/**
 * Walks the page's records with J and K, as the drawer that opens one of them does, so the hands stay
 * where they are between the list and the record. The shell binds the keys once; a list only marks
 * its rows with `data-record` and `tabIndex={-1}`, which lets them take focus from the keys without
 * adding a tab stop before every control inside them, and opens the focused row on Enter.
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
