import React from 'react';
import type { UseMutationResult } from '@tanstack/react-query';
import { isDemoMode } from '../../../shared/types/demoMode';
import type { ProviderBalancesResponse, RefreshProviderBalancesPayload } from '../../../shared/types/providers';
import { collectUnfetchedEnabledBalanceTargets } from './apiConnectionBalances';

function sameStringSet(a: ReadonlySet<string>, b: ReadonlySet<string>): boolean {
  if (a.size !== b.size) return false;
  for (const value of a) {
    if (!b.has(value)) return false;
  }
  return true;
}

/**
 * Automatically refreshes unfetched balance readings for enabled official connections.
 *
 * Signatures recorded for a failed batch are released on error so unaffected enabled
 * connections can be retried once collection inputs change, while keeping the failed
 * input snapshot suppressed until then to prevent per-render retry loops.
 */
export function useAutoRefreshApiConnectionBalances({
  balancesData,
  disabledConnectionIds,
  isConnectionsReady,
  refreshMutation,
}: {
  balancesData: ProviderBalancesResponse | undefined;
  disabledConnectionIds: ReadonlySet<string>;
  isConnectionsReady: boolean;
  refreshMutation: Pick<
    UseMutationResult<ProviderBalancesResponse, unknown, RefreshProviderBalancesPayload>,
    'isPending' | 'mutate'
  >;
}) {
  const attemptedSignaturesRef = React.useRef<Set<string>>(new Set());
  const failedSnapshotRef = React.useRef<{
    data: ProviderBalancesResponse | undefined;
    disabledIds: ReadonlySet<string>;
  } | null>(null);
  const refreshMutate = refreshMutation.mutate;
  const isRefreshing = refreshMutation.isPending;

  React.useEffect(() => {
    if (isDemoMode() || !isConnectionsReady || isRefreshing) {
      return;
    }
    const failed = failedSnapshotRef.current;
    if (
      failed &&
      failed.data === balancesData &&
      sameStringSet(failed.disabledIds, disabledConnectionIds)
    ) {
      return;
    }
    failedSnapshotRef.current = null;

    const { connectionIds, signatures } = collectUnfetchedEnabledBalanceTargets(
      balancesData?.providers,
      disabledConnectionIds,
      attemptedSignaturesRef.current,
    );
    if (connectionIds.length === 0) return;

    for (const sig of signatures) attemptedSignaturesRef.current.add(sig);
    const snapshotData = balancesData;
    const snapshotDisabledIds = disabledConnectionIds;

    refreshMutate(
      { provider_ids: connectionIds },
      {
        onError: () => {
          for (const sig of signatures) {
            attemptedSignaturesRef.current.delete(sig);
          }
          failedSnapshotRef.current = {
            data: snapshotData,
            disabledIds: snapshotDisabledIds,
          };
        },
      },
    );
  }, [balancesData, disabledConnectionIds, isConnectionsReady, isRefreshing, refreshMutate]);
}
