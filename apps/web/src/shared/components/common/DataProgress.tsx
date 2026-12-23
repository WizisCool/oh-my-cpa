import React from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { useT } from '../../i18n';
import { progressTasks } from '../../utils/progressTasks';
import { mergeProgressSources, queryProgressSource } from '../../utils/progressSources';
import { ProgressBar } from './ProgressBar';

// v5 types `meta` through Register, so this declares app-wide query metadata.
// `silent` keeps a read the bar cannot classify by state from raising it (`isQueryProgressWork`),
// and `routeKey` attributes cached `HotRouteSlot` observers to their owning route.
declare module '@tanstack/react-query' {
  interface Register {
    queryMeta: {
      silent?: boolean;
      routeKey?: string;
    };
  }
}

export interface DataProgressProps {
  activeRouteKey?: string;
}

/**
 * DataProgress is the app-wide "work in flight" signal: one 2px bar along the shell's top edge,
 * whose length hints at the active route's reads and module downloads, while a moving marker
 * signals waiting.
 *
 * It exists so no view ever has to blank, dim or swap itself out to show that data is loading.
 */
export const DataProgress: React.FC<DataProgressProps> = ({ activeRouteKey }) => {
  const t = useT();
  const queryClient = useQueryClient();
  const routeScope = React.useMemo(() => {
    let current = activeRouteKey;
    const listeners = new Set<() => void>();
    return {
      get: () => current,
      set(next: string | undefined) {
        if (current === next) return;
        current = next;
        for (const listener of listeners) listener();
      },
      subscribe(listener: () => void) {
        listeners.add(listener);
        return () => { listeners.delete(listener); };
      },
    };
  }, []);

  React.useLayoutEffect(() => {
    routeScope.set(activeRouteKey);
  }, [activeRouteKey, routeScope]);

  const source = React.useMemo(
    () =>
      mergeProgressSources(
        queryProgressSource(queryClient.getQueryCache(), {
          getActiveRouteKey: routeScope.get,
          subscribeRouteChange: routeScope.subscribe,
        }),
        progressTasks,
      ),
    [queryClient, routeScope],
  );
  return <ProgressBar source={source} label={t('common.loading')} className="data-progress" />;
};
