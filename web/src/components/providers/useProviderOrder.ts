import React from 'react';
import { usePreference } from '../../hooks/usePreference';
import { applyKeyOrder, moveKey, parseRankOrder, rankedKeys, ranksOf, type DropSide } from '../../types/displayOrder';
import type { ProviderItem } from '../../types/providers';
import {
  DEFAULT_PROVIDER_LIST_VIEW,
  parseProviderListView,
  sortProviders,
  type ProviderListView,
  type ProviderSortKey,
} from './providerOverview';

export const PROVIDER_ORDER_PREFERENCE = 'provider_order';
export const PROVIDER_LIST_VIEW_PREFERENCE = 'provider_list_view';
const NO_RANKS: Record<string, string> = {};

/**
 * The providers in the order the list draws them, and the moves that rearrange them.
 *
 * The custom order is the one the operator dragged. Its document ranks positional ids, which the
 * server re-keys with the names and icons when a delete moves later entries down. A provider it
 * does not rank (one added since) follows the ranked ones in the gateway's own order. A priority
 * sort is drawn over the custom order, which still decides within a priority.
 *
 * A move rewrites every rank from the whole list as drawn, filters notwithstanding, so ranks of
 * deleted rows do not linger. Under the priority sort that drawn order becomes the custom one and
 * the list returns to it, as the OAuth list does, so the row lands where it was dropped.
 */
export function useProviderOrder(providers: readonly ProviderItem[]) {
  const { value: ranks, loaded, set } = usePreference<Record<string, string>>(PROVIDER_ORDER_PREFERENCE, NO_RANKS, parseRankOrder);
  const view = usePreference<ProviderListView>(PROVIDER_LIST_VIEW_PREFERENCE, DEFAULT_PROVIDER_LIST_VIEW, parseProviderListView);
  const sort = view.value.sort;
  // The dropped order, drawn until both writes settle. Under the priority sort the stored ranks alone
  // reorder equal priorities before the list turns custom, so without it the row would jump back first.
  const [pending, setPending] = React.useState<readonly string[] | null>(null);
  const ordered = React.useMemo(() => {
    const sorted = sortProviders(
      applyKeyOrder(providers, (provider) => provider.id, rankedKeys(providers.map((provider) => provider.id), ranks)),
      sort,
    );
    return pending ? applyKeyOrder(sorted, (provider) => provider.id, pending) : sorted;
  }, [providers, ranks, sort, pending]);
  const setView = view.set;
  const setSort = React.useCallback((next: ProviderSortKey) => setView({ ...view.value, sort: next }), [setView, view.value]);
  const move = React.useCallback((key: string, target: string, side: DropSide) => {
    if (!loaded) return undefined;
    const order = ordered.map((provider) => provider.id);
    const next = moveKey(order, key, target, side);
    if (next === order) return undefined;
    // The two documents roll back independently, so the list turns custom only once the ranks are
    // stored; a refused save leaves the sort it had, and releasing the hold shows the restored order.
    setPending(next);
    return set(ranksOf(next))
      .then((saved) => (saved.ok && sort !== 'custom' ? setSort('custom') : saved))
      .finally(() => setPending((current) => (current === next ? null : current)));
  }, [loaded, ordered, set, sort, setSort]);
  return { ordered, move, loaded, sort, setSort, isSortReady: view.ready };
}
