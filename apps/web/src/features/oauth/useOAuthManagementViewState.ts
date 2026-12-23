import React from 'react';
import { useQueryClient, type QueryCache, type QueryClient } from '@tanstack/react-query';
import { useLocation } from 'react-router-dom';
import { useViewSearchParams, type ViewChangeOptions } from '../../shared/hooks/useViewSearchParams';
import { useLocalPreference } from '../../shared/hooks/useLocalPreference';
import type { ManagementAuthFile } from '../../shared/types/managementAuthFile';
import { OAUTH_MANAGEMENT_VIEW_PREFERENCE, writeStoredOAuthLayout } from '../../shared/types/oauth';
import {
  applyOAuthManagementViewChanges,
  DEFAULT_OAUTH_MANAGEMENT_VIEW,
  hasOAuthManagementViewChange,
  OAUTH_VIEW_PREFERENCE_QUERY_KEYS,
  parseOAuthManagementView,
  parseOAuthWorkspaceQuery,
  resolveOAuthWorkspaceProvider,
  updateWorkspaceSearch,
} from './oauthWorkspaceLogic';

const MAX_HISTORY_PROVIDER_ENTRIES = 200;
// Scoped to the app's shared QueryCache so snapshots survive OAuth route unmounts and remounts
// (including across route-scoped QueryClient proxies) without leaking across isolated test renders.
const historyProvidersByClient = new WeakMap<QueryCache, Map<string, string>>();

type ViewParamSnapshot = Record<(typeof OAUTH_VIEW_PREFERENCE_QUERY_KEYS)[number], string | null>;

function captureViewParams(params: URLSearchParams): ViewParamSnapshot {
  const snapshot = {} as ViewParamSnapshot;
  for (const key of OAUTH_VIEW_PREFERENCE_QUERY_KEYS) {
    snapshot[key] = params.get(key);
  }
  return snapshot;
}

function restoreViewParams(current: URLSearchParams, confirmed: ViewParamSnapshot): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const key of OAUTH_VIEW_PREFERENCE_QUERY_KEYS) {
    const value = confirmed[key];
    if (value === null) next.delete(key);
    else next.set(key, value);
  }
  return next;
}

function getHistoryProviders(queryClient: QueryClient): Map<string, string> {
  const cache = queryClient.getQueryCache();
  let entries = historyProvidersByClient.get(cache);
  if (!entries) {
    entries = new Map();
    historyProvidersByClient.set(cache, entries);
  }
  return entries;
}

function rememberHistoryProvider(queryClient: QueryClient, locationKey: string, provider: string): void {
  const entries = getHistoryProviders(queryClient);
  entries.delete(locationKey);
  entries.set(locationKey, provider);
  while (entries.size > MAX_HISTORY_PROVIDER_ENTRIES) {
    const oldest = entries.keys().next().value;
    if (oldest === undefined) break;
    entries.delete(oldest);
  }
}

export interface OAuthViewProviderAvailability {
  availableProviders: readonly string[];
  files?: readonly ManagementAuthFile[];
  isPluginsPending?: boolean;
  isQuotaPending?: boolean;
}

export function useOAuthManagementViewState(availability?: OAuthViewProviderAvailability) {
  const queryClient = useQueryClient();
  const location = useLocation();
  const [searchParams, setSearchParams] = useViewSearchParams();
  const preference = useLocalPreference(
    OAUTH_MANAGEMENT_VIEW_PREFERENCE,
    DEFAULT_OAUTH_MANAGEMENT_VIEW,
    parseOAuthManagementView,
  );
  // Mirror the saved layout for cold-boot skeletons before `/api/preferences` returns.
  React.useEffect(() => {
    if (preference.loaded) writeStoredOAuthLayout(preference.value.layout);
  }, [preference.loaded, preference.value.layout]);

  const hasUrlProvider = searchParams.has('provider');
  const pinnedProvider = hasUrlProvider ? undefined : getHistoryProviders(queryClient).get(location.key);

  // Links override only the dimensions they name; the saved view supplies the rest.
  const resolvedParams = React.useMemo(() => {
    const next = new URLSearchParams(searchParams);
    if (!next.has('provider')) next.set('provider', pinnedProvider ?? preference.value.provider);
    for (const key of ['status', 'quota', 'sort', 'layout'] as const) {
      if (!next.has(key)) next.set(key, preference.value[key]);
    }
    if (!next.has('page_size')) next.set('page_size', String(preference.value.pageSize));
    return next;
  }, [searchParams, pinnedProvider, preference.value]);
  const rawQueryState = React.useMemo(() => parseOAuthWorkspaceQuery(resolvedParams), [resolvedParams]);
  const effectiveProvider = React.useMemo(
    () => (availability
      ? resolveOAuthWorkspaceProvider(rawQueryState.provider, { hasUrlProvider, ...availability })
      : rawQueryState.provider),
    [availability, hasUrlProvider, rawQueryState.provider],
  );
  const queryState = React.useMemo(
    () => (effectiveProvider === rawQueryState.provider ? rawQueryState : { ...rawQueryState, provider: effectiveProvider }),
    [effectiveProvider, rawQueryState],
  );

  // Capture a bare history entry's provider when leaving it via route navigation or unmount,
  // so stepping Back restores that entry's original scope even across OAuth route unmounts.
  const activeEntryRef = React.useRef({
    key: location.key,
    hasUrlProvider,
    loaded: preference.loaded,
    provider: effectiveProvider,
  });
  React.useEffect(() => {
    const previous = activeEntryRef.current;
    if (previous.key !== location.key && !previous.hasUrlProvider && previous.loaded) {
      const entries = getHistoryProviders(queryClient);
      if (!entries.has(previous.key)) rememberHistoryProvider(queryClient, previous.key, previous.provider);
    }
    activeEntryRef.current = {
      key: location.key,
      hasUrlProvider,
      loaded: preference.loaded,
      provider: effectiveProvider,
    };
  }, [effectiveProvider, hasUrlProvider, location.key, preference.loaded, queryClient]);
  React.useEffect(() => () => {
    const latest = activeEntryRef.current;
    if (latest.hasUrlProvider || !latest.loaded) return;
    const entries = getHistoryProviders(queryClient);
    if (!entries.has(latest.key)) rememberHistoryProvider(queryClient, latest.key, latest.provider);
  }, [queryClient]);

  const intentRef = React.useRef(0);
  const pendingWritesRef = React.useRef(0);
  // Last URL state for saved view dimensions before any unconfirmed optimistic write in the current
  // burst, so consecutive failed writes roll every rejected view param back to confirmed state.
  const confirmedViewParamsRef = React.useRef<ViewParamSnapshot | null>(null);
  // React Router's `setSearchParams` closes over the render's `searchParams`; read live URL state
  // through refs when rolling back an async write so we never navigate back to a stale closure.
  const latestSearchParamsRef = React.useRef(searchParams);
  latestSearchParamsRef.current = searchParams;
  const latestSetSearchParamsRef = React.useRef(setSearchParams);
  latestSetSearchParamsRef.current = setSearchParams;
  React.useEffect(() => () => { intentRef.current += 1; }, []);
  const setSearch = React.useCallback((changes: Record<string, string | number | null | undefined>, options?: ViewChangeOptions) => {
    const intent = ++intentRef.current;
    // Preserve a pinned history entry's effective provider if the user refines search/filters/layout
    // on it without switching providers, so the new step does not jump to a later saved provider.
    const urlChanges = !hasUrlProvider
      && pinnedProvider !== undefined
      && !('provider' in changes)
      && pinnedProvider !== preference.value.provider
      ? { provider: effectiveProvider, ...changes }
      : changes;
    const nextParams = updateWorkspaceSearch(searchParams, urlChanges);

    if (!options?.replace && !hasUrlProvider && preference.loaded) {
      rememberHistoryProvider(queryClient, location.key, effectiveProvider);
    }

    if (preference.loaded && hasOAuthManagementViewChange(changes)) {
      if (pendingWritesRef.current === 0) {
        confirmedViewParamsRef.current = captureViewParams(searchParams);
      }
      pendingWritesRef.current += 1;
      const nextPreference = applyOAuthManagementViewChanges(preference.value, changes);
      void preference.set(nextPreference).then(({ ok }) => {
        pendingWritesRef.current = Math.max(0, pendingWritesRef.current - 1);
        if (ok) {
          confirmedViewParamsRef.current = pendingWritesRef.current > 0 ? captureViewParams(nextParams) : null;
          return;
        }
        const confirmed = confirmedViewParamsRef.current;
        if (pendingWritesRef.current === 0) {
          confirmedViewParamsRef.current = null;
        }
        // An unsaved URL override must not hide the preference's rollback. A later
        // edit or navigation owns the URL by then and must never be undone here.
        if (intentRef.current !== intent || !confirmed) return;
        const current = latestSearchParamsRef.current;
        if (current.toString() !== nextParams.toString()) return;
        latestSetSearchParamsRef.current(restoreViewParams(current, confirmed), { replace: true });
      });
    }
    // Each change is a step of Back; a search typed out folds into one.
    const isTyping = Object.keys(changes).every((key) => key === 'q' || key === 'page');
    setSearchParams(nextParams, options ?? (isTyping && 'q' in changes ? { coalesce: 'q' } : undefined));
  }, [
    effectiveProvider,
    hasUrlProvider,
    location.key,
    pinnedProvider,
    preference.loaded,
    preference.set,
    preference.value,
    queryClient,
    searchParams,
    setSearchParams,
  ]);

  return { searchParams, setSearchParams, queryState, setSearch, isViewLoaded: preference.ready };
}
