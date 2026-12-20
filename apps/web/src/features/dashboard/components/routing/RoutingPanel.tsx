import React from 'react';
import { cn } from '@/shared/lib/utils';

import { useQuery, useQueryClient } from '@tanstack/react-query';

import { api } from '../../../../shared/api/client';
import { Panel } from '../../../../shared/components/common/Panel';
import { LoadFailure } from '../../../../shared/components/feedback';
import { useLiveRevision } from '../../../../shared/hooks/useLiveRevision';
import { useProviderBranding } from '../../../../shared/hooks/useProviderBranding';
import { useT } from '../../../../shared/i18n';
import { resolveCacheRateReadout } from '../../../../shared/theme/cacheScale';
import { resolveCountFlowReadout, resolveTokenFlowReadout, resolveTpsFlowReadout } from '../../../../shared/types/tokenDisplay';
import { useTokenDisplayStyle } from '../../../../shared/types/tokenDisplayContext';
import { RollingNumber, RollingNumberGroup } from '../../../../shared/components/common/RollingNumber';
import { useIsRouteActive, useIsRoutePollingActive } from '../../../../shared/performance/routeContract';
import { EVENT_AUTO_REFRESH_MS } from '../../../../shared/types/usageEventCadence';
import type { UsageEvent } from '../../../../shared/types/usageEvents';
import {
  arrivedRoutes,
  buildRoutingTopology,
  groupRoutes,
  liveRecords,
  mergeRoutingRecords,
  newestRecordIdOf,
  pruneRoutingRecords,
  routesFinishedSince,
  routingPulse,
  type RoutingPulse,
  type RoutingTopology,
  type UsageRoutingCooldown,
  type UsageRoutingResponse,
} from '../../../../shared/types/usageRouting';
import { EmptyState } from '../../../../shared/components/common/EmptyState';
import { Tooltip } from '../../../../shared/components/common/Tooltip';
import { RoutingMap, type RoutingArrivals } from './RoutingMap';
import { RoutingMapSkeleton } from './RoutingMapSkeleton';
import type { IdentitySources } from './routingIdentity';
import styles from './RoutingPanel.module.css';
const NO_ARRIVALS: RoutingArrivals = { id: 0, routes: [] };
export const ROUTING_WINDOW_CACHE_KEY = ['usage-routing-window'] as const;
export const ROUTING_FETCH_QUERY_KEY = ['usage-routing'] as const;

interface RoutingRead {
  response: UsageRoutingResponse;
  after?: number;
  skewMs: number;
}

export interface RoutingWindow {
  records: Map<number, UsageEvent>;
  cooldowns: UsageRoutingCooldown[];
  windowMs: number;
  skewMs: number;
  after?: number;
}

/**
 * The minute's four live figures, set in one well at the card's head: what came in, how much it
 * carried, how fast it streamed back and how much of its prompt the cache served. Each rolls to its
 * next reading as the window moves.
 */
const RoutingPulseReadout = React.memo(function RoutingPulseReadout({ requests, pulse }: { requests: number; pulse: RoutingPulse }) {
  const t = useT();
  const { style } = useTokenDisplayStyle();
  const stats = [
    { key: 'requests', label: t('routing.pulse_requests'), readout: resolveCountFlowReadout(requests) },
    { key: 'tokens', label: t('routing.pulse_tokens'), readout: resolveTokenFlowReadout(pulse.tokens, style) },
    { key: 'tps', label: t('routing.pulse_tps'), readout: resolveTpsFlowReadout(pulse.tps) },
    { key: 'cache', label: t('routing.pulse_cache'), readout: resolveCacheRateReadout(pulse.cacheRate) },
  ];
  return (
    <dl className={styles['pulse']} aria-label={t('routing.pulse_window')} data-testid="routing-pulse">
      <RollingNumberGroup>
        {stats.map((stat) => (
          <div key={stat.key} className={styles['pulse-stat']} data-metric={stat.key} data-testid={`routing-pulse-${stat.key}`}>
            <dt className={styles['pulse-label']}>{stat.label}</dt>
            <dd className={styles['pulse-value']}><RollingNumber readout={stat.readout} /></dd>
          </div>
        ))}
      </RollingNumberGroup>
    </dl>
  );
});

/**
 * When the reader last started seeing the page (browser clock): `Infinity` while it is hidden, so
 * nothing replays then, and the moment it became visible otherwise. A panel that opens on a cached
 * window counts from now; one that opens cold counts from 0, because its first read is not replayed.
 */
function useShownSince(hasWarmSnapshot: boolean): React.MutableRefObject<number> {
  const shownSinceRef = React.useRef(
    typeof document !== 'undefined' && document.visibilityState === 'hidden'
      ? Infinity
      : hasWarmSnapshot ? Date.now() : 0,
  );
  React.useEffect(() => {
    const onChange = () => {
      shownSinceRef.current = document.visibilityState === 'visible' ? Date.now() : Infinity;
    };
    document.addEventListener('visibilitychange', onChange);
    return () => document.removeEventListener('visibilitychange', onChange);
  }, []);
  return shownSinceRef;
}

/**
 * Computes the exact millisecond delay until the earliest record or cooldown in `rolling` leaves
 * the active window, returning `null` when nothing is waiting to expire.
 *
 * Replacing the unconditional 1-second `setInterval` with an exact-expiry deadline eliminates
 * idle per-second React renders and SVG layout passes when no record ages out of the minute.
 */
export function nextRoutingExpiryDelayMs(rolling: RoutingWindow | undefined, nowServerMs: number): number | null {
  if (!rolling) return null;
  let earliestExpiryMs = Infinity;

  for (const record of rolling.records.values()) {
    const expiresAt = record.timestamp_ms + Math.max(0, record.latency_ms) + rolling.windowMs;
    if (expiresAt > nowServerMs && expiresAt < earliestExpiryMs) {
      earliestExpiryMs = expiresAt;
    }
  }
  for (const cooldown of rolling.cooldowns) {
    if (cooldown.until_at_ms > nowServerMs && cooldown.until_at_ms < earliestExpiryMs) {
      earliestExpiryMs = cooldown.until_at_ms;
    }
  }

  if (!Number.isFinite(earliestExpiryMs)) return null;
  // Coalesce closely-spaced expirations into 250ms buckets so bursts age out smoothly together.
  return Math.max(250, Math.ceil(earliestExpiryMs - nowServerMs) + 25);
}

function useExpiryClock(rolling: RoutingWindow | undefined, isRouteActive: boolean): number {
  const skewMs = rolling?.skewMs ?? 0;
  const [nowMs, setNowMs] = React.useState(() => Date.now() + skewMs);

  React.useEffect(() => {
    if (!isRouteActive) return;
    setNowMs(Date.now() + skewMs);
  }, [isRouteActive, rolling, skewMs]);

  React.useEffect(() => {
    if (!rolling || !isRouteActive) return undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;

    const scheduleNext = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return;
      const current = Date.now() + rolling.skewMs;
      const delayMs = nextRoutingExpiryDelayMs(rolling, current);
      if (delayMs === null) return;
      timer = setTimeout(() => {
        timer = undefined;
        setNowMs(Date.now() + rolling.skewMs);
        scheduleNext();
      }, delayMs);
    };

    const onVisibility = () => {
      if (timer !== undefined) {
        clearTimeout(timer);
        timer = undefined;
      }
      if (typeof document === 'undefined' || document.visibilityState === 'visible') {
        setNowMs(Date.now() + rolling.skewMs);
        scheduleNext();
      }
    };

    scheduleNext();
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisibility);
    return () => {
      if (timer !== undefined) clearTimeout(timer);
      if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [isRouteActive, rolling]);

  return nowMs;
}

/**
 * The dashboard's live routing card: the clients that called in the last minute, the models they
 * named and the credentials and providers CPA sent each attempt to, with every request recorded
 * while the reader watches travelling the links it took.
 *
 * Persisting the folded `RoutingWindow` in `QueryClient` (`ROUTING_WINDOW_CACHE_KEY`) lets route
 * revisits render the live topology at 0ms without flashing the skeleton or rolling back to an
 * outdated initial read, while `queryClient.clear()` / session sign-out automatically purges it.
 */
export const RoutingPanel = React.memo(function RoutingPanel() {
  const t = useT();
  const queryClient = useQueryClient();
  const isRouteActive = useIsRouteActive();
  const isPollingActive = useIsRoutePollingActive();

  const cachedWindow = queryClient.getQueryData<RoutingWindow>(ROUTING_WINDOW_CACHE_KEY);
  const [rolling, setRolling] = React.useState<RoutingWindow | undefined>(() => {
    if (!cachedWindow) return undefined;
    const pruned = pruneRoutingRecords(
      cachedWindow.records,
      Date.now() + cachedWindow.skewMs,
      cachedWindow.windowMs,
    );
    return { ...cachedWindow, records: pruned, after: newestRecordIdOf(pruned) ?? cachedWindow.after };
  });
  const rollingRef = React.useRef<RoutingWindow | undefined>(rolling);
  const afterRef = React.useRef<number | undefined>(rolling?.after);

  // On initial page open with no prior window, `shownSince` starts at 0; on warm remount with an
  // existing window, only requests finishing after remount replay.
  const shownSinceRef = useShownSince(Boolean(cachedWindow));

  const isFetchingRef = React.useRef(false);
  const { revision, liveState, notifySettled } = useLiveRevision({
    isEnabled: isPollingActive,
    fallbackPollMs: EVENT_AUTO_REFRESH_MS,
    isBusyRef: isFetchingRef,
  });

  const routing = useQuery<RoutingRead>({
    queryKey: ROUTING_FETCH_QUERY_KEY,
    queryFn: async () => {
      const after = afterRef.current;
      const response = await api.getUsageRouting(after);
      return { response, after, skewMs: response.as_of_ms - Date.now() };
    },
    subscribed: isPollingActive,
    refetchOnWindowFocus: isPollingActive,
    refetchOnReconnect: isPollingActive,
    staleTime: 15_000,
    gcTime: 5 * 60_000,
    meta: { silent: revision > 0 || Boolean(cachedWindow) },
  });

  const refetchRouting = routing.refetch;
  const lastRevisionRef = React.useRef(revision);
  React.useEffect(() => {
    if (!isPollingActive) {
      lastRevisionRef.current = revision;
      return;
    }
    if (revision === lastRevisionRef.current) return;
    lastRevisionRef.current = revision;
    void refetchRouting();
  }, [isPollingActive, revision, refetchRouting]);

  const wasRouteActiveRef = React.useRef(isRouteActive);
  React.useEffect(() => {
    const becameActive = isRouteActive && !wasRouteActiveRef.current;
    wasRouteActiveRef.current = isRouteActive;
    if (becameActive && isPollingActive && routing.isStale && !routing.isFetching) {
      void refetchRouting();
    }
  }, [isRouteActive, isPollingActive, routing.isStale, routing.isFetching, refetchRouting]);

  React.useLayoutEffect(() => {
    isFetchingRef.current = routing.isFetching;
    if (!routing.isFetching) notifySettled();
  }, [routing.isFetching, notifySettled]);

  const [arrivals, setArrivals] = React.useState<RoutingArrivals>(NO_ARRIVALS);
  // Ignore any prior mount's incremental `RoutingRead` when no matching folded window survived in cache,
  // while immediately adopting a prefetched full window (`after === undefined`).
  const initialRead = queryClient.getQueryData<RoutingRead>(ROUTING_FETCH_QUERY_KEY);
  const foldedRef = React.useRef<RoutingRead | undefined>(
    !cachedWindow && initialRead?.after !== undefined ? initialRead : undefined,
  );
  const read = routing.data;

  React.useEffect(() => {
    if (!read || foldedRef.current === read) return;
    foldedRef.current = read;
    const { response, after, skewMs } = read;
    const previous = rollingRef.current;
    // An incremental slice without a base window cannot reconstruct the full minute; reset cursor and re-read full.
    if (!previous && after !== undefined) {
      afterRef.current = undefined;
      void refetchRouting();
      return;
    }
    const isIncremental = previous !== undefined && after !== undefined && !response.has_more;
    const merged = mergeRoutingRecords(previous?.records, response.records, isIncremental);
    const records = pruneRoutingRecords(merged, response.as_of_ms, response.window_ms);
    const nextAfter = newestRecordIdOf(records) ?? after;
    afterRef.current = nextAfter;
    const next: RoutingWindow = {
      records,
      cooldowns: response.cooldowns,
      windowMs: response.window_ms,
      skewMs,
      after: nextAfter,
    };
    rollingRef.current = next;
    queryClient.setQueryData<RoutingWindow>(ROUTING_WINDOW_CACHE_KEY, next);
    setRolling(next);

    // The requests this read brought that the reader saw finish: the map plays each along its links.
    if (previous && response.records.length > 0) {
      const seen = newestRecordIdOf(previous.records) ?? 0;
      const fresh = routesFinishedSince(
        arrivedRoutes(groupRoutes(liveRecords(records, response.as_of_ms, response.window_ms)), seen),
        shownSinceRef.current + skewMs,
      );
      if (fresh.length > 0) setArrivals((last) => ({ id: last.id + 1, routes: fresh }));
    }
  }, [read, queryClient, refetchRouting, shownSinceRef]);

  const nowMs = useExpiryClock(rolling, isRouteActive);
  const { tpsMode } = useTokenDisplayStyle();
  const live = React.useMemo(
    () => (rolling ? liveRecords(rolling.records, nowMs, rolling.windowMs) : undefined),
    [rolling, nowMs],
  );
  const topology = React.useMemo<RoutingTopology | undefined>(
    () => (live && rolling ? buildRoutingTopology(live, rolling.cooldowns, nowMs) : undefined),
    [live, rolling, nowMs],
  );
  const pulse = React.useMemo(() => (live ? routingPulse(live, tpsMode) : undefined), [live, tpsMode]);

  const {
    credentials,
    providerIcons,
    pluginLogos,
    multiPortalKeys,
    pluginTitles,
    configuredProviders,
    archive,
    isProviderCatalogUnknown,
  } = useProviderBranding();
  const sources = React.useMemo<IdentitySources>(
    () => ({ credentials, providerIcons, configuredProviders, pluginLogos, multiPortalKeys, pluginTitles, isProviderCatalogUnknown, archive }),
    [credentials, providerIcons, configuredProviders, pluginLogos, multiPortalKeys, pluginTitles, isProviderCatalogUnknown, archive],
  );

  const isLive = liveState === 'live';
  const isEmpty = topology !== undefined && topology.requests === 0;

  return (
    <Panel className={cn('dashboard-tile', styles['panel'])} data-testid="dashboard-routing">
      <div className={styles['head']}>
        <span className={styles['title']}>
          <span className="tile-label">{t('routing.title')}</span>
          <Tooltip title={t(isLive ? 'events.live_pushed' : 'events.live_polling')}>
            <span className={styles['live']} data-testid="routing-live">
              <span className={cn(styles['live-dot'], isLive && styles['live-dot-on'])} aria-hidden="true" />
              <span className="glyph-label">{t(isLive ? 'routing.live' : 'routing.polling')}</span>
            </span>
          </Tooltip>
        </span>
        {topology && pulse && <RoutingPulseReadout requests={topology.requests} pulse={pulse} />}
      </div>

      {routing.isError && (
        <LoadFailure
          className={styles['alert']}
          tone={topology ? 'warning' : 'error'}
          title={t('routing.load_error')}
          error={routing.error}
          onRetry={() => void routing.refetch()}
        />
      )}
      {!topology && !routing.isError && <RoutingMapSkeleton />}
      {isEmpty && (
        <EmptyState
          size="compact"
          className={styles['empty']}
          title={t('routing.empty')}
          description={t('routing.empty_hint')}
          testId="routing-empty"
        />
      )}
      {topology && !isEmpty && (
        <RoutingMap
          topology={topology}
          nowMs={nowMs}
          skewMs={rolling?.skewMs ?? 0}
          sources={sources}
          arrivals={arrivals}
        />
      )}
    </Panel>
  );
});
