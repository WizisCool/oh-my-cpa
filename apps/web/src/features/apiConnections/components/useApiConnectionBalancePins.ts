import React from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { QUERY_KEYS } from '../../../shared/api/queryKeys';
import { reconcilePreferenceKeys, usePreference } from '../../../shared/hooks/usePreference';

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
  const queryClient = useQueryClient();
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
  /**
   * Keeps a pin on the credential it names after the key list is saved in a new order. The saved
   * keys say which stored credential each row came from, so the pin follows its own credential to
   * its new position, and goes when that credential is no longer in the list.
   *
   * A grouped save that changes the connection's key count re-keys every later connection on the
   * server, so this console's cached document still holds their old ids. Writing from that cache
   * would undo the server's re-keying, so such a save first reconciles the document it was given.
   */
  const reconcile = React.useCallback(async (
    connectionId: string,
    sourceIndexes: readonly (number | undefined)[],
    isConnectionRemapped = false,
    isIdentityMoved = false,
  ) => {
    if (isConnectionRemapped) {
      await reconcilePreferenceKeys(queryClient, [API_CONNECTION_BALANCE_PINS_PREFERENCE]);
      // The reconcile writes the re-keyed document into the query cache, and only the next render
      // would copy it into this ref, which the write below reaches first. Read it here so the save
      // carries the neighbours' new pins instead of the ones this console held before the remap.
      const fresh = queryClient.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences);
      latest.current = parsePinDocument(fresh?.[API_CONNECTION_BALANCE_PINS_PREFERENCE]);
    }
    // A move to another family re-keys the pin together with the connection, so the
    // stored value already names the credential; moving it again would name the row
    // next to it.
    if (isIdentityMoved) return;
    const move = movedPin(latest.current[connectionId], sourceIndexes);
    if (move === 'gone') unpin(connectionId);
    else if (move) pin(connectionId, move.index);
  }, [pin, unpin, queryClient]);
  return { pins, pin, unpin, reconcile, isReady: loaded };
}
