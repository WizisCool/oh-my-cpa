import React from 'react';
import { useViewSearchParams, type ViewChangeOptions } from '../../shared/hooks/useViewSearchParams';
import { usePreference } from '../../shared/hooks/usePreference';
import { OAUTH_MANAGEMENT_VIEW_PREFERENCE, writeStoredOAuthLayout } from '../../shared/types/oauth';
import {
  DEFAULT_OAUTH_MANAGEMENT_VIEW,
  parseOAuthManagementView,
  parseOAuthWorkspaceQuery,
  updateWorkspaceSearch,
} from './oauthWorkspaceLogic';

export function useOAuthManagementViewState() {
  const [searchParams, setSearchParams] = useViewSearchParams();
  const preference = usePreference(
    OAUTH_MANAGEMENT_VIEW_PREFERENCE,
    DEFAULT_OAUTH_MANAGEMENT_VIEW,
    parseOAuthManagementView,
  );
  // Mirror the saved layout for cold-boot skeletons before `/api/preferences` returns.
  React.useEffect(() => {
    if (preference.loaded) writeStoredOAuthLayout(preference.value.layout);
  }, [preference.loaded, preference.value.layout]);
  // Links override only the dimensions they name; the saved view supplies the rest.
  const resolvedParams = React.useMemo(() => {
    const next = new URLSearchParams(searchParams);
    for (const key of ['status', 'quota', 'sort', 'layout'] as const) {
      if (!next.has(key)) next.set(key, preference.value[key]);
    }
    if (!next.has('page_size')) next.set('page_size', String(preference.value.pageSize));
    return next;
  }, [searchParams, preference.value]);
  const queryState = React.useMemo(() => parseOAuthWorkspaceQuery(resolvedParams), [resolvedParams]);

  const intentRef = React.useRef(0);
  React.useEffect(() => () => { intentRef.current += 1; }, []);
  const setSearch = React.useCallback((changes: Record<string, string | number | null | undefined>, options?: ViewChangeOptions) => {
    const intent = ++intentRef.current;
    const nextParams = updateWorkspaceSearch(searchParams, changes);
    const viewKeys = ['status', 'quota', 'sort', 'page_size', 'layout'];
    if (preference.loaded && viewKeys.some((key) => key in changes)) {
      const next = parseOAuthWorkspaceQuery(updateWorkspaceSearch(resolvedParams, changes));
      void preference.set({ pageSize: next.pageSize, layout: next.layout, status: next.status, quota: next.quota, sort: next.sort }).then(({ ok }) => {
        // An unsaved URL override must not hide the preference's rollback. A later
        // edit or navigation owns the URL by then and must never be undone here.
        if (ok || intentRef.current !== intent) return;
        setSearchParams((current) => current.toString() === nextParams.toString() ? searchParams : current, { replace: true });
      });
    }
    // Each change is a step of Back; a search typed out folds into one.
    const isTyping = Object.keys(changes).every((key) => key === 'q' || key === 'page');
    setSearchParams(nextParams, options ?? (isTyping && 'q' in changes ? { coalesce: 'q' } : undefined));
  }, [searchParams, setSearchParams, resolvedParams, preference.loaded, preference.set]);

  return { searchParams, setSearchParams, queryState, setSearch, isViewLoaded: preference.ready };
}
