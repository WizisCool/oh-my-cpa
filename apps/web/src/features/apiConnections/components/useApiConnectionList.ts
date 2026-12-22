import React from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../../shared/api/client';
import { QUERY_KEYS } from '../../../shared/api/queryKeys';
import type { ProviderItem } from '../../../shared/types/providers';
import type { ApiConnectionListData } from './apiConnectionModels';

export type PlaintextProviderResult =
  | { ok: true; provider: ProviderItem }
  | { ok: false; reason: 'missing' | 'error'; error?: unknown };

/**
 * Mirrors the Go backend's `security.PublicURL`: accepts only HTTP(S) URLs and
 * strips userinfo, query parameters, fragments, and trailing slashes.
 */
function sanitizePublicURL(value: string | undefined): string | undefined {
  if (value === undefined) return undefined;
  const trimmed = value.trim();
  if (!trimmed) return '';
  try {
    const parsed = new URL(trimmed);
    if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || !parsed.host) {
      return '';
    }
    parsed.username = '';
    parsed.password = '';
    parsed.search = '';
    parsed.hash = '';
    return parsed.toString().replace(/\/+$/, '');
  } catch {
    return '';
  }
}

/**
 * Mirrors the backend's ordinary `!includeKeys` projection (`groupProviderConnections` +
 * `listManagementProviders`): strips plaintext keys, balance-key masks, and custom headers
 * (which can carry Authorization tokens) and sanitizes `base_url` before mirroring into the
 * long-lived sanitized cache (`QUERY_KEYS.providers(false)`). Plaintext credentials remain
 * strictly confined to `QUERY_KEYS.providers(true)` with `gcTime: 0`.
 */
function sanitizeApiConnectionList(data: ApiConnectionListData): ApiConnectionListData {
  return {
    ...data,
    providers: data.providers.map((provider): ProviderItem => {
      const {
        key_entries: _keyEntries,
        api_key: _apiKey,
        balance_key_mask: _balanceKeyMask,
        headers: _headers,
        ...safe
      } = provider;
      return {
        ...safe,
        ...(safe.base_url !== undefined ? { base_url: sanitizePublicURL(safe.base_url) } : {}),
      };
    }),
  };
}

function sameStringList(left: readonly string[] | undefined, right: readonly string[] | undefined): boolean {
  if (!left?.length && !right?.length) return true;
  if (!left || !right || left.length !== right.length) return false;
  return left.every((value, index) => value === right[index]);
}

function sameApiConnectionIdentity(target: ProviderItem, candidate: ProviderItem): boolean {
  if (candidate.id !== target.id || candidate.family !== target.family) return false;
  if (target.membership_tokens?.length) {
    if (!sameStringList(target.membership_tokens, candidate.membership_tokens)) return false;
  } else if (target.auth_indexes?.length) {
    if (!sameStringList(target.auth_indexes, candidate.auth_indexes)) return false;
  } else if (target.auth_index && candidate.auth_index !== target.auth_index) {
    return false;
  }
  const targetName = target.upstream_name || target.name;
  const candidateName = candidate.upstream_name || candidate.name;
  if (targetName && candidateName && targetName !== candidateName) return false;
  return true;
}

/**
 * Loads the API Connections list with the credentials the editor needs.
 *
 * Renders immediately from the sanitized cache (`QUERY_KEYS.providers(false)`) as placeholder data
 * when warm, while `QUERY_KEYS.providers(true)` (`gcTime: 0`) re-reads plaintext credentials for
 * the editor without retaining secrets after unmount.
 *
 * Optimistic switch toggles write directly into both caches through
 * useOptimisticProviderStatusMutation (cancelling in-flight reads via cancelQueries and
 * revalidating silently only when the final concurrent toggle settles).
 */
export function useApiConnectionList() {
  const queryClient = useQueryClient();

  const settleApiConnectionRow = React.useCallback(
    (id: string, isEnabled: boolean) => {
      const patch = (previous: ApiConnectionListData | undefined) => {
        if (!previous) return previous;
        let didChange = false;
        const apiConnections = previous.providers.map((apiConnection) => {
          if (apiConnection.id !== id || apiConnection.disabled === !isEnabled) return apiConnection;
          didChange = true;
          return { ...apiConnection, disabled: !isEnabled };
        });
        return didChange ? { ...previous, providers: apiConnections } : previous;
      };
      queryClient.setQueryData<ApiConnectionListData>(QUERY_KEYS.providers(true), patch);
      queryClient.setQueryData<ApiConnectionListData>(QUERY_KEYS.providers(false), patch);
    },
    [queryClient],
  );

  const {
    data: apiConnectionsData,
    isLoading: isApiConnectionsLoading,
    isPlaceholderData,
    isFetching: isFetchingApiConnections,
    isError: hasApiConnectionsError,
    error: apiConnectionsErr,
    refetch: refetchApiConnections,
  } = useQuery<ApiConnectionListData>({
    queryKey: QUERY_KEYS.providers(true),
    // The API Connections editor manages upstream credentials, so it is the one consumer that
    // opts back into plaintext key material (display is masked client-side) and groups keys by
    // their CPA v8 configuration group.
    queryFn: ({ signal }) => api.getManagementProviders(true, { signal, connection: true }),
    // Render the table immediately from the sanitized projection while plaintext loads.
    placeholderData: () => queryClient.getQueryData<ApiConnectionListData>(QUERY_KEYS.providers(false)),
    // This query deliberately opts into plaintext key material for the editor.
    // Do not retain it after the page has no observer, and always re-read on a
    // fresh mount rather than serving a cached copy of the credentials.
    staleTime: 0,
    gcTime: 0,
    refetchOnMount: 'always',
  });

  // Mirror the secret-free projection whenever fresh plaintext data lands so subsequent revisits
  // render on frame 1 without retaining any plaintext key material after unmount.
  React.useEffect(() => {
    if (!apiConnectionsData || isPlaceholderData) return;
    queryClient.setQueryData<ApiConnectionListData>(
      QUERY_KEYS.providers(false),
      sanitizeApiConnectionList(apiConnectionsData),
    );
  }, [apiConnectionsData, isPlaceholderData, queryClient]);

  const apiConnections = apiConnectionsData?.providers || [];
  const isPlaintextReady = !isApiConnectionsLoading && !isPlaceholderData;

  const ensurePlaintextProvider = React.useCallback(
    async (target: ProviderItem): Promise<PlaintextProviderResult> => {
      const cached = queryClient.getQueryData<ApiConnectionListData>(QUERY_KEYS.providers(true));
      const existing = cached?.providers.find((item) => sameApiConnectionIdentity(target, item));
      if (existing) return { ok: true, provider: existing };
      const fresh = await refetchApiConnections();
      if (fresh.isError) return { ok: false, reason: 'error', error: fresh.error };
      const match = fresh.data?.providers.find((item) => sameApiConnectionIdentity(target, item));
      if (!match) return { ok: false, reason: 'missing' };
      return { ok: true, provider: match };
    },
    [queryClient, refetchApiConnections],
  );

  return {
    apiConnections,
    isApiConnectionsLoading,
    isPlaintextReady,
    isFetchingApiConnections,
    hasApiConnectionsError,
    apiConnectionsErr,
    refetchApiConnections,
    settleApiConnectionRow,
    ensurePlaintextProvider,
  };
}
