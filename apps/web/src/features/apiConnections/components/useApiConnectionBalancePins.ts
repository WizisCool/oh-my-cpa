import React from 'react';
import { usePreference } from '../../../shared/hooks/usePreference';
import { PROVIDER_BALANCE_PINS_PREFERENCE } from '../../../shared/types/providerIcons';

/**
 * Which credential each API connection's balance tag reports, as its positional id mapped to a key
 * index. It is stored beside the other positional provider overlays, so a save, delete, or family
 * move re-keys it atomically server-side with the connection it describes.
 *
 * The document holds decimal strings, the shape the server's re-keying writes; the console reads
 * them as numbers.
 */
export const API_CONNECTION_BALANCE_PINS_PREFERENCE = PROVIDER_BALANCE_PINS_PREFERENCE;

const NO_PINS: Record<string, string> = {};

/** Reads one entry's key index, as the pin document writes it or a hand-edited document spells it. */
function parseKeyIndex(value: unknown): number | undefined {
  const index = typeof value === 'string' && value.trim() !== '' ? Number(value) : value;
  return typeof index === 'number' && Number.isInteger(index) && index >= 0 ? index : undefined;
}

function parsePinDocument(raw: unknown): Record<string, string> {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return NO_PINS;
  const pins: Record<string, string> = {};
  for (const [id, value] of Object.entries(raw as Record<string, unknown>)) {
    const index = parseKeyIndex(value);
    if (index !== undefined) pins[id] = String(index);
  }
  return pins;
}

/**
 * Where a pin belongs after its connection's key list is saved in a new order. A pinned credential
 * that survived keeps the pin at its new position; one that is no longer in the list lets the pin
 * go, rather than naming whatever credential inherited the index.
 */
export function movedPin(
  pinned: string | undefined,
  sourceIndexes: readonly (number | undefined)[],
): { index: number } | 'gone' | null {
  if (pinned === undefined) return null;
  const at = sourceIndexes.indexOf(Number(pinned));
  if (at < 0) return 'gone';
  return at === Number(pinned) ? null : { index: at };
}

/** The pins the console draws with, by connection id. */
export function readBalanceKeyPins(document: Readonly<Record<string, string>>): Record<string, number> {
  const pins: Record<string, number> = {};
  for (const [id, value] of Object.entries(document)) {
    const index = parseKeyIndex(value);
    if (index !== undefined) pins[id] = index;
  }
  return pins;
}

/**
 * The pins as the console reads them, and the writes that follow the operator's choice.
 *
 * A write replaces the whole document, so nothing may be written before the stored one has been
 * read: the fallback is empty, and saving it would drop every other connection's pin. `isReady`
 * says when a write carries the document it means to; the controls that write exist only then.
 */
export function useApiConnectionBalancePins() {
  const { value: document, set, loaded } = usePreference<Record<string, string>>(
    API_CONNECTION_BALANCE_PINS_PREFERENCE,
    NO_PINS,
    parsePinDocument,
  );
  // A second action reads the document the first one wrote, not the one this render closed over.
  const latest = React.useRef(document);
  latest.current = document;
  const pins = React.useMemo(() => readBalanceKeyPins(document), [document]);
  const write = React.useCallback((next: Record<string, string>) => {
    latest.current = next;
    void set(next);
  }, [set]);
  const pin = React.useCallback((connectionId: string, keyIndex: number) => {
    write({ ...latest.current, [connectionId]: String(keyIndex) });
  }, [write]);
  const unpin = React.useCallback((connectionId: string) => {
    const next = { ...latest.current };
    delete next[connectionId];
    write(next);
  }, [write]);
  return { pins, pin, unpin, isReady: loaded };
}
