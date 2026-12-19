import React from 'react';

import { useMutation, useQuery } from '@tanstack/react-query';

import { api, describeError } from '../../../shared/api/client';
import { useT } from '../../../shared/i18n';
import { EVENT_AUTO_REFRESH_MS, EVENT_SYNC_NOTICE_MS } from '../../../shared/types/usageEventCadence';
import { eventWindowQuery } from '../../../shared/types/usageEventQuery';
import type { UsageEventQuery } from '../../../shared/types/usageEvents';
import { useLiveRevision } from '../../../shared/hooks/useLiveRevision';
import { useIsRoutePollingActive } from '../../../shared/performance/routeContract';
import { registerTestResetter } from '../../../shared/utils/testReset';
import { shouldAnnounceStuckSync, syncOutcomeMessage, syncShortfallReason } from './syncPresentation';

// Persists across remounts so manual refreshes never collide with a prior
// mount's 5-minute facet cache entry while normal revisits reuse the warm entry.
let latestFacetWindowRevision = 0;

registerTestResetter(() => {
  latestFacetWindowRevision = 0;
});
import { useToast } from '../../../shared/components/feedback';

interface IngestStatus {
  enabled?: boolean;
  healthy?: boolean;
  collector?: {
    mode?: string;
    running?: boolean;
    captured?: number;
    coverage_gaps?: number;
    last_error?: string;
  };
  stats?: { pending?: number };
}

/**
 * The pipeline behind the request list: its status, its manual refresh, and the
 * live SSE stream (with fallback polling) that re-reads the list.
 *
 * They are one hook because they share their writers. A manual sync re-reads the
 * list, the facets and the pipeline status, and the live channel advances the
 * same counters - so splitting them would mean two owners of one revision.
 */
export function useUsageEventSync({
  query,
  isFetchingRef,
}: {
  query: UsageEventQuery;
  /**
   * The list query's in-flight state, read through a ref rather than closing over
   * it. Naming `isFetching` in the interval's dependency list rebuilt the timer on
   * every fetch, which reset the interval each time and turned a 10-second poll
   * into "10 seconds after the last response finished" - the cadence the operator
   * asked for is wall-clock, not round-trip dependent.
   */
  isFetchingRef: { current: boolean };
}) {
  const t = useT();
  const toast = useToast();
  const isPollingActive = useIsRoutePollingActive();
  // The list's re-read counter for a manual sync; the live revision below is added
  // to it, so either writer re-reads the list.
  const [refresh, setRefresh] = React.useState(0);

  /**
   * Facets are read on their own revision, not on the list's poll counter.
   *
   * Keying the facet query on every poll re-issued ten grouped scans each
   * ten-second tick - the most expensive query on the page - to answer a question
   * whose answer barely moves. Facets describe which values exist in a window, so
   * they only need re-reading when the window is *redefined* (a new preset or
   * range) or the operator asks for a refresh. A filter change is neither: the
   * facet read carries no filter, so it must not cost another ten scans.
   *
   * The window itself is sent unresolved, like the list's (see
   * `eventWindowQuery`), so a preset reads as the same parameters on every visit.
   * The revision is therefore stamped with the moment the window was defined: a
   * preset re-entered later is a new cache entry rather than the five-minute-old
   * dropdown of its previous visit, and a manual refresh moves the stamp so the
   * counts the operator just asked for are recomputed.
   */
  const [facetWindowRevision, setFacetWindowRevision] = React.useState(() => latestFacetWindowRevision);
  const { preset, from, to, replay } = query;
  const facetWindow = React.useMemo(
    () => ({ ...eventWindowQuery({ preset, from, to }), ...(replay ? { replay } : {}) }),
    [preset, from, to, replay],
  );
  const facetRevision = facetWindowRevision;

  const ingest = useQuery({
    queryKey: ['usage-ingest-status'],
    queryFn: api.getUsageIngestStatus,
    refetchInterval: isPollingActive ? 15_000 : false,
    subscribed: isPollingActive,
    staleTime: 60_000,
  });
  const status = ingest.data as IngestStatus | undefined;

  /**
   * A manual refresh asks the gateway for its newest records first, then re-reads
   * what was stored.
   *
   * The two steps are one action on purpose: refreshing only the reads would
   * redraw exactly the same rows, while the records the operator is looking for
   * are still sitting in CPA's queue. Everything on screen is refreshed after the
   * pull - list, facets and pipeline status - so the page never mixes pre- and
   * post-sync data. The turn finishes either way: when the gateway could not be
   * drained, the stored data is still re-read and the failure is reported on top
   * of it.
   */
  const syncMutation = useMutation({
    mutationFn: () => api.refreshUsageIngest(),
    onSettled: () => {
      setRefresh((value) => value + 1);
      latestFacetWindowRevision += 1;
      setFacetWindowRevision(latestFacetWindowRevision);
      void ingest.refetch();
    },
  });

  // A manual sync is in flight. The poll is held during it so the list cannot be
  // refreshed from data the sync is about to replace, which would show the old
  // page right after the operator asked for the new one.
  const isSyncing = syncMutation.isPending;
  // A sync that is still running after a visible delay has stopped looking like
  // "working on it": say so, so the page never looks frozen.
  const [isSyncStuck, setIsSyncStuck] = React.useState(false);
  React.useEffect(() => {
    if (!isSyncing) {
      setIsSyncStuck(false);
      return;
    }
    const timer = setTimeout(() => setIsSyncStuck(true), EVENT_SYNC_NOTICE_MS);
    return () => clearTimeout(timer);
  }, [isSyncing]);

  // New records reach the list as they are stored: the live channel signals each
  // committed batch and the list re-reads at once. The fixed cadence remains only
  // as the fallback while no stream is open. Both read the in-flight state through
  // refs - a read in flight or a manual sync owning the next refresh holds the
  // signal until it settles (`notifySettled`), rather than stacking reads.
  const isSyncingRef = React.useRef(false);
  isSyncingRef.current = isSyncing;
  const isBusyRef = React.useMemo(
    () => ({ get current() { return isFetchingRef.current || isSyncingRef.current; } }),
    [isFetchingRef],
  );
  const { revision: liveRevision, notifySettled } = useLiveRevision({
    isEnabled: isPollingActive,
    fallbackPollMs: EVENT_AUTO_REFRESH_MS,
    isBusyRef,
  });

  const { mutate: requestSync, isPending: isSyncPending } = syncMutation;
  React.useEffect(() => {
    // A sync still running after a visible delay has stopped looking like "working
    // on it" and started looking like a frozen page.
    if (shouldAnnounceStuckSync(isSyncPending, isSyncStuck)) {
      void toast.warning(t('events.sync_still_running'));
    }
  }, [isSyncPending, isSyncStuck, toast, t]);
  const handleManualRefresh = React.useCallback(() => {
    requestSync(undefined, {
      onSuccess: (outcome) => {
        // Which of the three outcomes this was - and how loudly to say it - is
        // decided in `syncPresentation`. The reported bug lived here: a pull that
        // could not drain CPA was shown as a success because "the request
        // completed" was read as "the records were fetched".
        const outcomeMessage = syncOutcomeMessage({
          ...outcome,
          error: outcome.synced
            ? outcome.error
            : syncShortfallReason(outcome, t('events.sync_unknown_reason')),
        });
        const text = t(outcomeMessage.key, outcomeMessage.vars);
        if (outcomeMessage.tone === 'info') toast.info(text);
        else if (outcomeMessage.tone === 'success') toast.success(text);
        else toast.warning(text);
      },
      onError: (error: unknown) => {
        const msg = describeError(error);
        toast.error(t('events.sync_failed', { msg }));
      },
    });
  }, [toast, requestSync, t]);

  return {
    ingest,
    status,
    isSyncing,
    facetWindow,
    facetRevision,
    refresh: refresh + liveRevision,
    liveRevision,
    notifySettled,
    handleManualRefresh,
  };
}
