import React from 'react';
import { usePreference } from '../../../shared/hooks/usePreference';

/**
 * Which credential each API connection's balance tag reports, as its positional id mapped to a key
 * index. It is stored beside the other positional provider overlays, so a delete or a family move
 * re-keys it with the row it describes instead of pinning the next row to a dead choice.
 *
 * The document holds decimal strings, the shape the server's re-keying writes; the console reads
 * them as numbers.
 */
export const API_CONNECTION_BALANCE_PINS_PREFERENCE = 'provider_balance_pins';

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

/** The pins the console draws with, by connection id. */
export function readBalanceKeyPins(document: Readonly<Record<string, string>>): Record<string, number> {
  const pins: Record<string, number> = {};
  for (const [id, value] of Object.entries(document)) {
    const index = parseKeyIndex(value);
    if (index !== undefined) pins[id] = index;
  }
  return pins;
}

/** The pins as the console reads them, and the writes that follow the operator's choice. */
export function useApiConnectionBalancePins() {
  const { value: document, set } = usePreference<Record<string, string>>(
    API_CONNECTION_BALANCE_PINS_PREFERENCE,
    NO_PINS,
    parsePinDocument,
  );
  // Rapid pin changes read the previous optimistic document, not the one this render closed over.
  const latest = React.useRef(document);
  latest.current = document;
  const pins = React.useMemo(() => readBalanceKeyPins(document), [document]);
  const pin = React.useCallback((connectionId: string, keyIndex: number) => {
    void set({ ...latest.current, [connectionId]: String(keyIndex) });
  }, [set]);
  const unpin = React.useCallback((connectionId: string) => {
    const next = { ...latest.current };
    delete next[connectionId];
    void set(next);
  }, [set]);
  return { pins, pin, unpin };
}
