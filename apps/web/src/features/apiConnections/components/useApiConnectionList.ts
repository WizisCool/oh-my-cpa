import React from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../../shared/api/client';
import { QUERY_KEYS } from '../../../shared/api/queryKeys';
import type { ApiConnectionListData } from './apiConnectionModels';

/**
 * Loads the API Connections list with the credentials the editor needs.
 *
 * Optimistic switch toggles write directly into ['management-providers', true]
 * through useOptimisticProviderStatusMutation (cancelling in-flight reads via
 * cancelQueries and revalidating silently only when the final concurrent toggle
 * settles), so no separate generation counter is required.
 */
export function useApiConnectionList() {
  const queryClient = useQueryClient();

  const settleApiConnectionRow = React.useCallback(
    (id: string, isEnabled: boolean) => {
      queryClient.setQueryData<ApiConnectionListData>(
        QUERY_KEYS.providers(true),
        (previous) => {
          if (!previous) return previous;
          let didChange = false;
          const apiConnections = previous.providers.map((apiConnection) => {
            if (apiConnection.id !== id || apiConnection.disabled === !isEnabled) return apiConnection;
            didChange = true;
            return { ...apiConnection, disabled: !isEnabled };
          });
          return didChange ? { ...previous, providers: apiConnections } : previous;
        },
      );
    },
    [queryClient],
  );

  const {
    data: apiConnectionsData,
    isLoading: isApiConnectionsLoading,
    isError: hasApiConnectionsError,
    error: apiConnectionsErr,
    refetch: refetchApiConnections,
  } = useQuery({
    queryKey: QUERY_KEYS.providers(true),
    // The API Connections editor manages upstream credentials, so it is the one consumer that
    // opts back into plaintext key material (display is masked client-side) and groups keys by
    // their CPA v8 configuration group.
    queryFn: ({ signal }) => api.getManagementProviders(true, { signal, connection: true }),
    // This query deliberately opts into plaintext key material for the editor.
    // Do not retain it after the page has no observer, and always re-read on a
    // fresh mount rather than serving a cached copy of the credentials.
    staleTime: 0,
    gcTime: 0,
    refetchOnMount: 'always',
  });

  const apiConnections = apiConnectionsData?.providers || [];

  return {
    apiConnections,
    isApiConnectionsLoading,
    hasApiConnectionsError,
    apiConnectionsErr,
    refetchApiConnections,
    settleApiConnectionRow,
  };
}
