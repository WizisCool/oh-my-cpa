import React from 'react';
import { useQueryClient, type QueryClient } from '@tanstack/react-query';
import {
  QUERY_KEYS,
  resolveMutationKeysForScope,
  resolveQueryKeysForScopes,
} from '../api/queryKeys';
import {
  stateLiveChannel,
  type SafeProjectedStateSnapshot,
  type StateSyncEvent,
} from '../api/stateLive';
import type { LiveChannelState } from '../api/liveChannel';
import type { ConfigScalarsResponse } from '../types/configManagement';
import type { ManagementAuthFilesResponse } from '../types/managementAuthFile';
import type {
  ManagementOAuthExcludedModelsResponse,
  ManagementOAuthModelAliasesResponse,
  ManagementOAuthRequestScopedErrorsResponse,
} from '../types/managementOAuthModelAlias';
import type { ProviderItem } from '../types/providers';
import { useToast } from '../components/feedback';
import { invalidateQueriesSilently } from '../utils/progressSources';
import { useT } from '../i18n';
import { MODEL_ICONS_PREFERENCE } from '../types/modelIcons';
import { PROVIDER_BALANCE_PINS_PREFERENCE, PROVIDER_ICONS_PREFERENCE } from '../types/providerIcons';
import { reconcilePreferenceKeys } from './usePreference';

const IDENTITY_ICON_PREFERENCE_KEYS = [
  MODEL_ICONS_PREFERENCE,
  PROVIDER_ICONS_PREFERENCE,
  PROVIDER_BALANCE_PINS_PREFERENCE,
  'provider_order',
  'routing_card_order',
  'dashboard_provider_order',
] as const;

export interface StateVersionTracker {
  lastVersion: number;
  lastEpoch?: string;
}

interface ProvidersCacheShape {
  providers: ProviderItem[];
  total: number;
  version?: number;
}

/**
 * Applies the authoritative sanitized snapshot carried on an SSE sync_error frame
 * directly into safe React Query caches so rolled-back controls snap back immediately
 * while background revalidation fetches full projections (such as key-bearing views).
 */
export function applyAuthoritativeSafeSnapshot(
  queryClient: QueryClient,
  snapshot: SafeProjectedStateSnapshot,
  version: number,
): void {
  queryClient.setQueryData(QUERY_KEYS.projectedState, {
    version,
    data: snapshot,
  });

  queryClient.setQueryData<ConfigScalarsResponse>(QUERY_KEYS.config, (current) => {
    if (!current) return current;
    return {
      ...current,
      scalars: snapshot.scalars,
      supported_keys: snapshot.supported_keys,
      revision: snapshot.revision || current.revision,
    };
  });

  const statusById = new Map(snapshot.provider_statuses.map((item) => [item.id, item]));
  if (statusById.size > 0) {
    for (const includeKeys of [false, true] as const) {
      queryClient.setQueryData<ProvidersCacheShape>(
        QUERY_KEYS.providers(includeKeys),
        (current) => {
          if (!current) return current;
          let changed = false;
          const providers = current.providers.map((provider) => {
            const memberIds =
              provider.connection_member_ids && provider.connection_member_ids.length > 0
                ? provider.connection_member_ids
                : [provider.id];
            const isGrouped = Boolean(provider.connection_member_ids && provider.connection_member_ids.length > 0);
            if (isGrouped && provider.auth_indexes && provider.auth_indexes.length !== memberIds.length) {
              return provider;
            }
            const memberStatuses = [];
            for (let i = 0; i < memberIds.length; i++) {
              const memberStatus = statusById.get(memberIds[i]);
              if (!memberStatus || memberStatus.family !== provider.family) {
                return provider;
              }
              const expectedAuthIndex = isGrouped
                ? provider.auth_indexes?.[i]
                : provider.auth_index;
              if (
                expectedAuthIndex &&
                memberStatus.auth_index &&
                memberStatus.auth_index !== expectedAuthIndex
              ) {
                return provider;
              }
              memberStatuses.push(memberStatus);
            }
            const authoritativeDisabled = memberStatuses.every((status) => status.disabled);
            if (provider.disabled === authoritativeDisabled) {
              return provider;
            }
            changed = true;
            return { ...provider, disabled: authoritativeDisabled };
          });
          return changed ? { ...current, providers, version } : current;
        },
      );
    }
  }

  if (snapshot.auth_file_statuses.length > 0) {
    const authStatusByKey = new Map(
      snapshot.auth_file_statuses.map((item) => [
        item.auth_index ? `${item.name}|${item.auth_index}` : item.name,
        item.disabled,
      ]),
    );
    const authStatusByName = new Map(
      snapshot.auth_file_statuses.map((item) => [item.name, item.disabled]),
    );
    queryClient.setQueryData<ManagementAuthFilesResponse>(QUERY_KEYS.authFiles, (current) => {
      if (!current) return current;
      let changed = false;
      const files = current.files.map((file) => {
        const compositeKey = file.auth_index ? `${file.name}|${file.auth_index}` : file.name;
        const authoritativeDisabled =
          authStatusByKey.get(compositeKey) ?? authStatusByName.get(file.name);
        if (authoritativeDisabled === undefined || file.disabled === authoritativeDisabled) {
          return file;
        }
        changed = true;
        return { ...file, disabled: authoritativeDisabled };
      });
      return changed ? { ...current, files } : current;
    });
  }

  queryClient.setQueryData<ManagementOAuthModelAliasesResponse>(
    QUERY_KEYS.oauthModelAliases,
    (current) => (current ? { ...current, aliases: snapshot.oauth_model_aliases } : current),
  );

  queryClient.setQueryData<ManagementOAuthExcludedModelsResponse>(
    QUERY_KEYS.oauthExcludedModels,
    (current) =>
      current ? { ...current, excluded_models: snapshot.oauth_excluded_models } : current,
  );

  if (snapshot.oauth_request_scoped_errors !== undefined) {
    const nextErrorRules = snapshot.oauth_request_scoped_errors;
    queryClient.setQueryData<ManagementOAuthRequestScopedErrorsResponse>(
      QUERY_KEYS.oauthRequestScopedErrors,
      (current) => (current ? { ...current, request_scoped_errors: nextErrorRules } : current),
    );
  }
}

/**
 * Pure event reconciliation handler shared by useEventSource and deterministic logic tests.
 */
export async function reconcileStateSyncEvent(
  queryClient: QueryClient,
  event: StateSyncEvent,
  tracker: StateVersionTracker,
  onSyncError?: (event: StateSyncEvent) => void,
): Promise<void> {
  const incomingVersion = event.version ?? 0;

  if (event.type === 'ready') {
    const incomingEpoch = event.epoch;
    const epochChanged =
      Boolean(tracker.lastEpoch) &&
      Boolean(incomingEpoch) &&
      incomingEpoch !== tracker.lastEpoch;
    const missedUpdates =
      epochChanged ||
      (tracker.lastVersion > 0 &&
        (incomingVersion > tracker.lastVersion ||
          (incomingVersion > 0 && incomingVersion < tracker.lastVersion)));
    if (incomingEpoch) {
      tracker.lastEpoch = incomingEpoch;
    }
    if (incomingVersion > 0) {
      // Adopt the server's current version even when lower than lastVersion so an OMC
      // process restart (which resets Bootstrap version to 1) starts a fresh epoch
      // rather than causing the monotonic guard below to drop subsequent events.
      tracker.lastVersion = incomingVersion;
    }
    if (missedUpdates) {
      // Selective scope invalidation applies only when the server's broker epoch
      // matches and its version history covered the disconnect gap. An epoch
      // mismatch (for example after an OMC restart) always forces broad reconciliation.
      if (!epochChanged && event.missed_scopes !== undefined) {
        if (event.missed_scopes.length === 0) {
          return;
        }
        const shouldReconcileIcons =
          event.missed_scopes.includes('management-identity-directory') ||
          event.missed_scopes.includes('management-providers');
        const keys = resolveQueryKeysForScopes(event.missed_scopes);
        await Promise.all([
          ...keys.map((queryKey) => invalidateQueriesSilently(queryClient, { queryKey })),
          ...(shouldReconcileIcons
            ? [reconcilePreferenceKeys(queryClient, IDENTITY_ICON_PREFERENCE_KEYS)]
            : []),
        ]);
        return;
      }
      const keys = resolveQueryKeysForScopes([]);
      await Promise.all([
        ...keys.map((queryKey) => invalidateQueriesSilently(queryClient, { queryKey })),
        reconcilePreferenceKeys(queryClient, IDENTITY_ICON_PREFERENCE_KEYS),
      ]);
    }
    return;
  }

  // Monotonic version guard: ignore out-of-order frames older than what we already reconciled,
  // except sync_error which always forces authoritative recovery.
  if (event.type !== 'sync_error' && incomingVersion > 0 && incomingVersion < tracker.lastVersion) {
    return;
  }
  if (incomingVersion > tracker.lastVersion) {
    tracker.lastVersion = incomingVersion;
  }

  if (event.type === 'sync_error') {
    if (event.data) {
      applyAuthoritativeSafeSnapshot(queryClient, event.data, incomingVersion);
    }
    const syncScopes = event.scopes ?? [];
    const shouldReconcileIcons =
      syncScopes.length === 0 ||
      syncScopes.includes('management-identity-directory') ||
      syncScopes.includes('management-providers');
    const keys = resolveQueryKeysForScopes(syncScopes);
    await Promise.all([
      ...keys.map((queryKey) => invalidateQueriesSilently(queryClient, { queryKey })),
      ...(shouldReconcileIcons
        ? [reconcilePreferenceKeys(queryClient, IDENTITY_ICON_PREFERENCE_KEYS)]
        : []),
    ]);
    onSyncError?.(event);
    return;
  }

  if (event.type === 'state_sync') {
    const scopes = event.scopes ?? [];
    // Filter out scopes that currently have an active optimistic mutation in flight
    // so an earlier batch's state_sync does not race a brand-new user click.
    const idleScopes = scopes.filter((scope) => {
      const mutationKeys = resolveMutationKeysForScope(scope);
      return mutationKeys.every((mutationKey) => queryClient.isMutating({ mutationKey }) === 0);
    });
    if (scopes.length > 0 && idleScopes.length === 0) {
      return;
    }
    const shouldReconcileIcons =
      idleScopes.length === 0 ||
      idleScopes.includes('management-identity-directory') ||
      idleScopes.includes('management-providers');
    const keys = resolveQueryKeysForScopes(idleScopes);
    await Promise.all([
      ...keys.map((queryKey) => invalidateQueriesSilently(queryClient, { queryKey })),
      ...(shouldReconcileIcons
        ? [reconcilePreferenceKeys(queryClient, IDENTITY_ICON_PREFERENCE_KEYS)]
        : []),
    ]);
  }
}

export interface UseEventSourceOptions {
  readonly isEnabled?: boolean;
  readonly onEvent?: (event: StateSyncEvent) => void;
}

/**
 * Global SSE subscription hook (defaults to '/api/events').
 * Listens for Go StateCoordinator sync_error rollback events and external/background
 * state_sync invalidations, automatically reconciling TanStack Query caches and surfacing
 * localized error toasts on asynchronous write-behind failures.
 */
export function useEventSource(
  endpoint = '/api/events',
  options: UseEventSourceOptions = {},
): { state: LiveChannelState } {
  const { isEnabled = true, onEvent } = options;
  const queryClient = useQueryClient();
  const toast = useToast();
  const t = useT();
  const [channelState, setChannelState] = React.useState<LiveChannelState>('connecting');
  const trackerRef = React.useRef<StateVersionTracker>({ lastVersion: 0 });
  const onEventRef = React.useRef(onEvent);
  const toastRef = React.useRef(toast);
  const tRef = React.useRef(t);

  React.useEffect(() => {
    onEventRef.current = onEvent;
    toastRef.current = toast;
    tRef.current = t;
  });

  React.useEffect(() => {
    if (!isEnabled) {
      setChannelState('connecting');
      return undefined;
    }
    const channel = stateLiveChannel(endpoint);
    return channel.subscribe({
      onState: setChannelState,
      onEvent: (event) => {
        onEventRef.current?.(event);
        void reconcileStateSyncEvent(queryClient, event, trackerRef.current, (errEvent) => {
          const detail = errEvent.error || errEvent.code || 'sync_error';
          toastRef.current.error(tRef.current('common.sync_reverted', { msg: detail }));
        });
      },
    });
  }, [endpoint, isEnabled, queryClient]);

  return { state: isEnabled ? channelState : 'connecting' };
}
