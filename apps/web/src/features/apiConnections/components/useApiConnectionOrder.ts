import React from 'react';
import { usePreference } from '../../../shared/hooks/usePreference';
import { useLocalPreference } from '../../../shared/hooks/useLocalPreference';
import { applyKeyOrder, moveKey, parseRankOrder, rankedKeys, ranksOf, type DropSide } from '../../../shared/types/displayOrder';
import type { ProviderItem } from '../../../shared/types/providers';
import {
  DEFAULT_API_CONNECTION_LIST_VIEW,
  parseApiConnectionListView,
  sortApiConnections,
  type ApiConnectionListView,
  type ApiConnectionSortKey,
} from './apiConnectionOverview';

export const API_CONNECTION_ORDER_PREFERENCE = 'provider_order';
export const API_CONNECTION_LIST_VIEW_PREFERENCE = 'provider_list_view';
const NO_RANKS: Record<string, string> = {};

/**
 * The connections in the order the list draws them, and the moves that rearrange them.
 *
 * The custom order is the one the operator dragged. Its document ranks positional ids, which the
 * server re-keys with the names and icons when a delete moves later entries down. A connection it
 * does not rank (one added since) follows the ranked ones in the gateway's own order. A priority
 * sort is drawn over the custom order, which still decides within a priority.
 *
 * A move rewrites every rank from the whole list as drawn, filters notwithstanding, so ranks of
 * deleted rows do not linger. Under the priority sort that drawn order becomes the custom one and
 * the list returns to it, as the OAuth list does, so the row lands where it was dropped.
 */
export function useApiConnectionOrder(apiConnections: readonly ProviderItem[]) {
  const { value: ranks, loaded, set } = usePreference<Record<string, string>>(API_CONNECTION_ORDER_PREFERENCE, NO_RANKS, parseRankOrder);
  const view = useLocalPreference<ApiConnectionListView>(API_CONNECTION_LIST_VIEW_PREFERENCE, DEFAULT_API_CONNECTION_LIST_VIEW, parseApiConnectionListView);
  const sort = view.value.sort;
  // The dropped order, drawn until both writes settle. Under the priority sort the stored ranks alone
  // reorder equal priorities before the list turns custom, so without it the row would jump back first.
  const [pending, setPending] = React.useState<readonly string[] | null>(null);
  const ordered = React.useMemo(() => {
    const sorted = sortApiConnections(
      applyKeyOrder(apiConnections, (apiConnection) => apiConnection.id, rankedKeys(apiConnections.map((apiConnection) => apiConnection.id), ranks)),
      sort,
    );
    return pending ? applyKeyOrder(sorted, (apiConnection) => apiConnection.id, pending) : sorted;
  }, [apiConnections, ranks, sort, pending]);
  const setView = view.set;
  const writeSort = React.useCallback((next: ApiConnectionSortKey) => setView({ ...view.value, sort: next }), [setView, view.value]);
  // Counts the operator's own choices of sort, so a drag's automatic return to the custom order
  // never overrides one made while the drag's ranks were still saving.
  const selectionRef = React.useRef(0);
  const setSort = React.useCallback((next: ApiConnectionSortKey) => {
    selectionRef.current += 1;
    setPending(null);
    return writeSort(next);
  }, [writeSort]);
  const move = React.useCallback((key: string, target: string, side: DropSide) => {
    if (!loaded) return undefined;
    const order = ordered.map((apiConnection) => apiConnection.id);
    const next = moveKey(order, key, target, side);
    if (next === order) return undefined;
    // The two documents roll back independently, so the list turns custom only once the ranks are
    // stored; a refused save leaves the sort it had, and releasing the hold shows the restored order.
    const selection = selectionRef.current;
    setPending(next);
    return set(ranksOf(next))
      .then((saved) => (saved.ok && sort !== 'custom' && selectionRef.current === selection ? writeSort('custom') : saved))
      .finally(() => setPending((current) => (current === next ? null : current)));
  }, [loaded, ordered, set, sort, writeSort]);
  return { ordered, move, loaded, sort, setSort, isSortReady: view.ready };
}
