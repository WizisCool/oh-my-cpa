import type { MessageKey } from '../../shared/i18n/catalog';
import { useTimeZone } from '../../shared/utils/TimeZoneProvider';
import React from 'react';
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from '@/shared/components/ui/popover';
import { Button } from '@/shared/components/ui/button';
import { StatusLabel, type StatusTone } from '../../shared/components/common/StatusLabel';
import { cn } from '@/shared/lib/utils';
import { TablePlaceholder } from '../../shared/components/common/ContentPlaceholder';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import dayjs from '../../shared/utils/time';
import { api } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { useI18n } from '../../shared/i18n';
import { selectModelIcons } from '../../shared/types/modelIcons';
import { useDisplayCurrency } from '../../shared/types/CurrencyDisplayContext';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import { tipCardText } from '../../shared/components/common/tipCard';
import {
  usageEventParams,
  isUsageFacetsResponse,
  parseUsageRegex,
  type UsageEvent,
  type UsageEventPage,
} from '../../shared/types/usageEvents';
import {
  EVENT_FILTER_KEYS,
  eventWindow,
  eventWindowQuery,
  type EventFilterKey,
} from '../../shared/types/usageEventQuery';
import {
  createProviderNameResolver,
  credentialOptionLabel,
  resolveProviderInfo,
  type ResolvedProviderInfo,
} from '../../shared/types/usageEventIdentity';
import {
  UNKNOWN_EVENT_GROUP,
  eventCredentialIdentity,
  eventProviderIdentity,
  formatEventSourceGroupTitle,
  providersWithMultipleAuthSources,
} from '../../shared/types/usageEventGrouping';
import { useRequestColumnLayout } from './components/useRequestColumnLayout';
import { useUsageEventViewState } from './components/useUsageEventViewState';
import { RequestBackToTop, RequestCollapsibleHeader, RequestFoldToggle } from './components/RequestFoldControls';
import { RequestVirtualList, type RequestGroupConfig } from './components/RequestVirtualList';
import { useRequestListScroll } from './components/useRequestListScroll';
import { useUsageEventSync } from './components/useUsageEventSync';
import { isListStale, isViewChange } from './components/pollingPolicy';
import { chipDisplayValue } from './components/chipDisplay';
import { clientDisplayName, eventClientId } from '../../shared/types/clientAgents';
import { ClientMark } from '../../shared/components/common/ClientMark';
import {
  buildRequestCacheTip,
  buildRequestModelTipCard,
  buildRequestTokensTipCard,
  buildRequestTpsTip,
  RequestRowView,
  type RequestRowContext,
} from './components/RequestRow';
import { requestCostReading } from './components/requestCostReading';
import { RequestTooltipLayer, type ResolvedRequestTip } from './components/RequestTooltip';
import { useProviderBranding } from '../../shared/hooks/useProviderBranding';
import { useIsRoutePollingActive } from '../../shared/performance/routeContract';
import { UsageEventDrawer } from './components/UsageEventDrawer';
import { RequestFilterDrawer } from './components/RequestFilterDrawer';
import { RequestFilterChips } from './components/RequestFilterChips';
import { RequestPagination } from './components/RequestPagination';
import { RequestStreamHeader } from './components/RequestStreamHeader';
import { REGEX_FIELD_LABELS } from './components/RequestFilterDrawer';
import { createFacetMarkRenderer } from './components/RequestFacetMark';
import { RequestSelectionBar } from './components/RequestSelectionBar';
const LazyRequestExportDialog = React.lazy(() =>
  import('./components/RequestExportDialog').then((module) => ({ default: module.RequestExportDialog })),
);
import {
  loadedSelectionState,
  setLoadedSelection,
  toggleSelection,
} from './components/requestSelection';
import { RequestToolbar } from './components/RequestToolbar';
import { RequestColumnsPopover } from './components/RequestColumnsPopover';
import './UsageEventsPage.css';
import { RefreshButton } from '../../shared/components/common/RefreshButton';
import { ToolButton } from '../../shared/components/common/ToolButton';
import type { SelectionAnchor } from '../../shared/types/rowSelection';
import { CheckSquareOutlined } from '../../shared/components/icons';
import { LoadFailure, Notice, useToast } from '../../shared/components/feedback';
import { useOpenPriceEditor } from '../pricing/components/PricingEditorContext';
import { EmptyState } from '../../shared/components/common/EmptyState';
import { FactList } from '../../shared/components/common/FactList';

const EMPTY_MODEL_ICONS: Record<string, string> = {};

/**
 * A chip names the dimension and the value it holds, in the operator's words.
 * The credential dimension resolves to a file name and the caller dimension to
 * its readable mask, because the stored value for both is a fingerprint that
 * nobody recognises - but the chip must still remove the value it was given,
 * not the label it displayed. The credential's file name is its display form,
 * with its account masked where the name repeats it.
 */
const CHIP_LABELS: Record<EventFilterKey, MessageKey> = {
  model: 'events.filter_chip_model',
  response_model: 'events.filter_chip_response_model',
  model_alias: 'events.filter_chip_model_alias',
  provider: 'events.filter_chip_provider',
  auth_index: 'events.filter_chip_credential',
  account_id: 'events.filter_chip_account_id',
  auth_type: 'events.filter_chip_auth_type',
  reasoning: 'events.filter_chip_reasoning',
  service_tier: 'events.filter_chip_service_tier',
  resolved_service_tier: 'events.filter_chip_resolved_service_tier',
  source: 'events.filter_chip_source',
  api_key: 'events.filter_chip_caller',
  executor: 'events.filter_chip_executor',
  q: 'events.filter_chip_search',
  ua: 'events.filter_chip_ua',
  endpoint: 'events.filter_chip_endpoint',
  request_id: 'events.filter_chip_request_id',
  regex: 'events.filter_chip_regex',
  latency_min: 'events.filter_chip_latency_min',
  latency_max: 'events.filter_chip_latency_max',
  tokens_min: 'events.filter_chip_tokens_min',
  tokens_max: 'events.filter_chip_tokens_max',
  cost_min: 'events.filter_chip_cost_min',
  cost_max: 'events.filter_chip_cost_max',
  cost: 'events.filter_chip_cost_state',
  served: 'events.filter_chip_served_model',
  transport: 'events.filter_chip_transport',
  failure: 'events.filter_chip_failure',
  client_agent: 'events.filter_chip_client_agent',
};

export const UsageEventsPage: React.FC = () => {
  const isPollingActive = useIsRoutePollingActive();
  const timeZone = useTimeZone();
  const { lang, t } = useI18n();
  const toast = useToast();
  const openPriceEditor = useOpenPriceEditor();
  const { currency } = useDisplayCurrency();
  const { style: tokenStyle, tpsMode, modelView, showModelIcons } = useTokenDisplayStyle();
  const rowContext = React.useMemo<RequestRowContext>(
    () => ({
      timeZone,
      lang,
      t,
      toast,
      openPriceEditor,
      currency,
      tokenStyle,
      tpsMode,
      modelView,
      showModelIcons,
    }),
    [timeZone, lang, t, toast, openPriceEditor, currency, tokenStyle, tpsMode, modelView, showModelIcons],
  );
  // Read model icon overrides once at page level so virtualized rows do not mount
  // individual TanStack QueryObserver subscriptions while scrolling.
  const { data: modelIconsData } = useQuery({
    queryKey: QUERY_KEYS.preferences,
    queryFn: api.getCorePreferences,
    select: selectModelIcons,
    staleTime: Infinity,
    meta: { silent: true },
  });
  const modelIcons = modelIconsData ?? EMPTY_MODEL_ICONS;
  const {
    signature,
    query,
    committedParams,
    rejectedParams,
    committedView,
    filterCount,
    search,
    setSearch,
    grouping,
    changeGrouping,
    commit,
    setFilter,
    removeFilterValue,
    clearFilters,
    setTimeWindow,
    setResult,
    setPageSize,
    resetSearchQueue,
    isEnabled,
  } = useUsageEventViewState();

  // The records picked for export, kept as the rows themselves rather than their
  // ids: a selection outlives the page it was made on, and a poll may replace the
  // loaded rows before the image is drawn.
  const [selection, setSelection] = React.useState<ReadonlyMap<number, UsageEvent>>(() => new Map());
  // A choice is under way from the toolbar's button or the first pick until it is cleared; only then
  // does the list carry a selection column, and a plain click on a row picks it.
  const [isSelectMode, setIsSelectMode] = React.useState(false);
  const isSelecting = isSelectMode || selection.size > 0;

  const {
    isReady: isColumnsReady,
    isStacked,
    colWidths,
    orderedColumns,
    columnOrder,
    userHiddenSet,
    autoFoldedColumns,
    visibleCount,
    totalCount,
    gridTemplate,
    gridMinWidth,
    gridGap,
    gridPadInline,
    hiddenColumnsAttr,
    seamColumnsAttr,
    resizeEdges,
    resizeGrips,
    isResizing,
    streamRef,
    hasCustomWidths,
    hasHiddenColumns,
    hasCustomOrder,
    handleToggleColumn,
    handleShowAllColumns,
    handleMoveColumn,
    handleStepColumn,
    handleResetColumnOrder,
    handleResizeStart,
    handleResetColumn,
    handleResetAllWidths,
    handleResizeKeyDown,
  } = useRequestColumnLayout(isSelecting);

  // The sync hook's poll reads the list's in-flight state through this ref rather
  // than closing over it; the interval it installs explains why the dependency
  // list cannot name the flag.
  const isFetchingRef = React.useRef(false);
  const {
    ingest,
    status,
    isSyncing,
    facetWindow,
    facetRevision,
    refresh,
    liveRevision,
    notifySettled,
    handleManualRefresh,
  } = useUsageEventSync({ query, isFetchingRef });
  // The header's estimate of the window, re-read on every live update. It is display only:
  // the reads below send the window unresolved, so the server decides what "now" is.
  const displayWindow = React.useMemo(() => eventWindow(query, Date.now()), [query, refresh]);


  // viewScope identifies the view the reader is looking at: the filters and
  // window they picked, plus which page of it. The live-refresh counter is
  // deliberately absent. It used to be part of this scope, so every refresh looked
  // like a brand-new view: pagination fell back to page one and the list was
  // remounted by its key, which threw a reader who was halfway down the list
  // back to the top every few seconds.
  const viewScope = signature;
  const [pagination, setPagination] = React.useState<{ scope: string; cursors: string[] }>({
    scope: viewScope,
    cursors: [],
  });
  const cursors = pagination.scope === viewScope ? pagination.cursors : [];
  const cursor = cursors.at(-1);
  const liveEdge = useRequestListScroll({ viewScope, cursor, grouping });
  const {
    pageRef,
    scrollAreaRef,
    listRef,
    isNativeScroll,
    collapse,
    scrolledDown,
    observeLatest,
    getHeldBoundaryID,
    noteFetchedBoundaryID,
    resolveDisplayedItems,
    pendingArrivals,
    markPageNavigation,
    handleScroll,
    handleBackToTop,
    handleToggleExpand,
    scrollListToTop,
    schedulePageNavigationReset,
  } = liveEdge;
  const listHostRef = React.useRef<HTMLDivElement>(null);
  const [selected, setSelected] = React.useState<number | null>(null);
  const [isFilterDrawerOpen, setIsFilterDrawerOpen] = React.useState(false);
  const [isExportOpen, setIsExportOpen] = React.useState(false);
  /** The row last picked without Shift, which a Shift click runs from. */
  const selectionAnchorRef = React.useRef<SelectionAnchor<number> | null>(null);

  const isQueryEnabled = isEnabled;
  // While the reader is holding rows, ask the server how much has been recorded
  // since the newest row id they are holding. The anchor is an id rather than a
  // timestamp because the list is sorted by request time: the records ingested
  // most recently are not the ones at the top, so "new" has to be asked as
  // "recorded after what I can see". The count is scoped to the same filters and
  // window as the list, and only adds `arrived_count` to the response - it never
  // changes which rows come back, so the reader's place is untouched.
  //
  // A held page always contains the rows the reader was looking at, so the
  // boundary is derivable on any page, not just the first.
  //
  // The window travels as the reader chose it; `eventWindowQuery` explains why a
  // bound resolved on the browser's clock must never reach the server.
  const baseEventParams = React.useMemo(
    () => ({
      ...query,
      ...eventWindowQuery(query),
      ...(query.replay ? { replay: query.replay } : {}),
      cursor,
    }),
    [cursor, query],
  );
  const queryString = React.useMemo(() => usageEventParams(baseEventParams), [baseEventParams]);
  // Only a read caused solely by a live signal is silent: a filter/page change
  // or manual sync is one the operator asked for. Keeping `refresh` out of the
  // query key lets live signals refetch the current view in place instead of
  // minting a new key with `isPlaceholderData: true` (which flashed "Updating"
  // in the pagination footer on every live tick).
  const readCauseRef = React.useRef({ queryString, refresh, liveRevision, isLiveRead: false });
  if (readCauseRef.current.queryString !== queryString || readCauseRef.current.refresh !== refresh) {
    const previous = readCauseRef.current;
    readCauseRef.current = {
      queryString,
      refresh,
      liveRevision,
      isLiveRead: previous.queryString === queryString && refresh - previous.refresh === liveRevision - previous.liveRevision,
    };
  }
  const result = useQuery({
    queryKey: ['usage-events', queryString],
    queryFn: async ({ signal }) => {
      const heldBoundaryID = getHeldBoundaryID();
      const params = heldBoundaryID !== undefined
        ? usageEventParams({ ...baseEventParams, since: heldBoundaryID })
        : queryString;
      const page = await api.getUsageEvents(params, signal);
      noteFetchedBoundaryID(heldBoundaryID);
      return page;
    },
    enabled: isQueryEnabled,
    subscribed: isPollingActive,
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    meta: { silent: readCauseRef.current.isLiveRead },
  });
  const facetParams = usageEventParams(facetWindow);
  const facets = useQuery({
    queryKey: ['usage-facets', facetParams, facetRevision],
    queryFn: async ({ signal }) => {
      const response = await api.getUsageFacets(facetParams, signal);
      // A response missing a facet is treated as a failed load, not as an empty
      // window: an empty dropdown for a dimension that certainly has values is
      // the one way this control can lie about the data.
      if (!isUsageFacetsResponse(response)) {
        throw new Error('usage facets response is incomplete');
      }
      return response;
    },
    // Runs concurrently with the bounded page read on the backend's WAL read pool.
    enabled: isQueryEnabled,
    subscribed: isPollingActive,
    placeholderData: keepPreviousData,
    // Facets scan the window once to count its dimensions. They change
    // only when the window moves - not on every poll - and the cache keeps the
    // dropdowns populated while a poll is in flight.
    staleTime: 5 * 60_000,
  });
  const refetchEvents = result.refetch;
  const lastRefreshTriggerRef = React.useRef({ queryString, refresh });
  React.useEffect(() => {
    if (!isPollingActive) return;
    const previous = lastRefreshTriggerRef.current;
    lastRefreshTriggerRef.current = { queryString, refresh };
    if (!isQueryEnabled) return;
    if (previous.queryString !== queryString) {
      void refetchEvents({ cancelRefetch: false });
      return;
    }
    if (previous.refresh === refresh) return;
    void refetchEvents();
  }, [isPollingActive, isQueryEnabled, queryString, refresh, refetchEvents]);

  // Assigned after the read it describes, so the poll's interval always observes
  // the latest value without naming it in its dependency list.
  isFetchingRef.current = result.isFetching;
  const wasFetchingRef = React.useRef(false);
  // A record that landed while this read was in flight was held for it; it is read now.
  React.useEffect(() => {
    if (result.isFetching) {
      wasFetchingRef.current = true;
      return;
    }
    if (wasFetchingRef.current) {
      wasFetchingRef.current = false;
      readCauseRef.current.isLiveRead = false;
    }
    notifySettled();
  }, [result.isFetching, notifySettled]);
  const isVisibleFetching = result.isFetching && !readCauseRef.current.isLiveRead;

  const handlePrevPage = React.useCallback(() => {
    if (!cursors.length || isVisibleFetching) return;
    markPageNavigation();
    setPagination({ scope: viewScope, cursors: cursors.slice(0, -1) });
    scrollListToTop();
    schedulePageNavigationReset();
  }, [cursors, isVisibleFetching, markPageNavigation, schedulePageNavigationReset, scrollListToTop, viewScope]);

  const handleNextPage = React.useCallback(() => {
    if (!result.data?.has_more || !result.data?.next_cursor || isVisibleFetching || result.isError) return;
    markPageNavigation();
    setPagination({ scope: viewScope, cursors: [...cursors, result.data.next_cursor] });
    scrollListToTop();
    schedulePageNavigationReset();
  }, [cursors, isVisibleFetching, markPageNavigation, result.data, result.isError, schedulePageNavigationReset, scrollListToTop, viewScope]);


  // keepPreviousData covers in-flight changes; retain the last successful page
  // after a failed query too, with an explicit stale-data label.
  const [lastPage, setLastPage] = React.useState<UsageEventPage>();
  React.useEffect(() => {
    if (result.data && !result.isPlaceholderData) setLastPage(result.data);
  }, [result.data, result.isPlaceholderData]);
  const displayedPage = result.data || (result.isError ? lastPage : undefined);

  // A poll is not a view change. `stale` used to flip on every poll, because the
  // sliding window advances each time and that reads as placeholder data; the
  // label and the "updating" note then blinked every few seconds. Compare the
  // identity the reader chose instead - filters plus page - and let the resolved
  // window move underneath it.
  const queryIdentity = `${signature}:${cursor ?? ''}`;
  const [fetchedIdentity, setFetchedIdentity] = React.useState(queryIdentity);
  React.useEffect(() => {
    if (result.data && !result.isPlaceholderData) setFetchedIdentity(queryIdentity);
  }, [result.data, result.isPlaceholderData, queryIdentity]);
  const stale = isListStale({
    isViewChange: isViewChange(fetchedIdentity, queryIdentity),
    isError: result.isError,
    hasLastPage: !!lastPage,
  });

  const latestItems = displayedPage?.items;
  observeLatest(latestItems);
  const events = resolveDisplayedItems(latestItems);

  // Read through a ref so the row's toggle keeps one identity: a new callback per
  // poll would re-render every memoized row on screen.
  const eventsRef = React.useRef(events);
  eventsRef.current = events;
  const eventsById = React.useMemo(() => {
    const map = new Map<number, UsageEvent>();
    for (let i = 0; i < events.length; i += 1) {
      map.set(events[i].id, events[i]);
    }
    return map;
  }, [events]);
  const eventsByIdRef = React.useRef(eventsById);
  eventsByIdRef.current = eventsById;
  const tipContext = React.useMemo(
    () => ({ currency, lang, t, tpsMode, isCallView: modelView === 'call' }),
    [currency, lang, t, tpsMode, modelView],
  );
  const tipContextRef = React.useRef(tipContext);
  tipContextRef.current = tipContext;
  const tipRevision = React.useMemo(() => ({ tipContext, eventsById }), [tipContext, eventsById]);
  const resolveRequestTip = React.useCallback((element: HTMLElement): ResolvedRequestTip | null => {
    const tipKind = element.dataset.requestTip;
    if (!tipKind) return null;
    const rowEl = element.closest<HTMLElement>('[data-request-event-id]');
    if (!rowEl) return null;
    const event = eventsByIdRef.current.get(Number(rowEl.dataset.requestEventId));
    if (!event) return null;
    const ctx = tipContextRef.current;
    switch (tipKind) {
      case 'tokens': {
        const card = buildRequestTokensTipCard(event, ctx.t);
        const title = tipCardText(card);
        return title ? { title, card } : null;
      }
      case 'model': {
        const card = buildRequestModelTipCard(event, ctx.isCallView, ctx.t);
        if (!card) return null;
        const title = tipCardText(card);
        return title ? { title, card } : null;
      }
      case 'cost-metered': {
        const reading = requestCostReading(event, ctx.currency, ctx.lang, ctx.t);
        if (reading.kind !== 'metered') return null;
        const title = tipCardText(reading.estimate);
        return title ? { title, card: reading.estimate } : null;
      }
      case 'cost-unpriced': {
        const reading = requestCostReading(event, ctx.currency, ctx.lang, ctx.t);
        return reading.kind === 'unpriced' && reading.reason ? { title: reading.reason } : null;
      }
      case 'cache': {
        const title = buildRequestCacheTip(event, ctx.t);
        return title ? { title } : null;
      }
      case 'tps': {
        const title = buildRequestTpsTip(event, ctx.tpsMode, ctx.t);
        return title ? { title } : null;
      }
      default:
        return null;
    }
  }, []);
  const selectionRef = React.useRef(selection);
  selectionRef.current = selection;
  const handleToggleSelect = React.useCallback((id: number, isRange: boolean) => {
    const pick = toggleSelection(selectionRef.current, eventsRef.current, id, selectionAnchorRef.current, isRange);
    selectionAnchorRef.current = pick.anchor;
    setSelection(pick.selection);
  }, []);
  const handleToggleAll = React.useCallback((isSelected: boolean) => {
    selectionAnchorRef.current = null;
    setSelection((previous) => setLoadedSelection(previous, eventsRef.current, isSelected));
  }, []);
  const clearSelectedRows = React.useCallback(() => {
    selectionAnchorRef.current = null;
    setSelection((previous) => (previous.size === 0 ? previous : new Map()));
  }, []);
  const clearSelection = React.useCallback(() => {
    clearSelectedRows();
    setIsSelectMode(false);
  }, [clearSelectedRows]);
  // A selection belongs to the view it was made in. Paging keeps it; a different
  // filter or window shows other records, and rows nobody can see must not ride
  // along into an export.
  React.useEffect(clearSelectedRows, [clearSelectedRows, signature]);
  const pendingCount = pendingArrivals(result.data?.arrived_count);

  // Safe credential metadata and historical archive come from the consolidated
  // identity directory so live and deleted credentials resolve identically.
  const {
    credentials,
    isCredentialsUnavailable,
    providerIcons,
    pluginLogos,
    multiPortalKeys,
    pluginTitles,
    configuredProviders,
    archivedProvidersByKey,
    archive,
    isProviderCatalogUnproven,
    refetchProviders,
  } = useProviderBranding();
  // Resolves CPA's stored provider key to the name the operator configured, so
  // the filter names a line the same way the providers page does.
  const providerName = React.useMemo(
    () => createProviderNameResolver(configuredProviders, pluginTitles, archivedProvidersByKey),
    [configuredProviders, pluginTitles, archivedProvidersByKey],
  );
  // Records resolve by runtime credential index, not a projected positional id.
  // A routine catalog refetch does not withdraw an identity already resolved.
  const renderFacetMark = React.useMemo(
    () => createFacetMarkRenderer({ credentials, providerIcons, configuredProviders, pluginLogos, multiPortalKeys, isProviderCatalogUnknown: isProviderCatalogUnproven, archive }),
    [credentials, providerIcons, configuredProviders, pluginLogos, multiPortalKeys, isProviderCatalogUnproven, archive],
  );
  // Deduplicates provider resolution across rows sharing the same identity tuple and keeps
  // ResolvedProviderInfo references stable for memoized ProviderBrandIcon renders.
  const resolveProviderCached = React.useMemo(() => {
    const cache = new Map<string, ResolvedProviderInfo>();
    return (event: UsageEvent): ResolvedProviderInfo => {
      const key = `${event.auth_type ?? ''}\0${event.auth_index ?? ''}\0${event.provider ?? ''}\0${event.resource_name ?? ''}\0${event.source ?? ''}`;
      const cached = cache.get(key);
      if (cached) return cached;
      const resolved = resolveProviderInfo(
        event,
        credentials,
        providerIcons,
        configuredProviders,
        pluginLogos,
        isProviderCatalogUnproven,
        pluginTitles,
        multiPortalKeys,
        archive,
      );
      if (cache.size >= 512) cache.clear();
      cache.set(key, resolved);
      return resolved;
    };
  }, [credentials, providerIcons, configuredProviders, pluginLogos, isProviderCatalogUnproven, pluginTitles, multiPortalKeys, archive]);

  const credentialNames = React.useMemo(
    () => new Map([...credentials].map(([index, file]) => [index, credentialOptionLabel(file)] as const)),
    [credentials],
  );

  const describeChip = React.useCallback(
    (key: EventFilterKey, values: string[]): { label: string; display?: string } => {
      if (key === 'regex') {
        const regex = parseUsageRegex(values[0]);
        return {
          label: regex
            ? t(CHIP_LABELS.regex, { field: t(REGEX_FIELD_LABELS[regex.field]), val: regex.pattern })
            : (values[0] ?? ''),
        };
      }
      // Which value to show is decided in `chipDisplay`: the stored value is a
      // fingerprint for the credential and caller dimensions and a provider key for
      // the provider dimension, and each resolves to the form the operator
      // recognises. The sentence around it stays in the dictionary.
      const shown = chipDisplayValue({
        key,
        value: values[0] ?? '',
        credentialNames,
        callerFacets: facets.data?.facets.api_group_keys,
        resolveProviderName: providerName,
        costLabels: {
          priced: t('events.cost_priced'),
          unpriced: t('events.cost_unpriced_short'),
        },
        servedLabels: {
          substituted: t('events.served_substituted'),
          matched: t('events.served_matched'),
        },
        clientAgentName: (value) => clientDisplayName(value, t),
        transportLabels: {
          websocket: t('events.transport_websocket'),
          sse: t('events.transport_sse'),
          http: t('events.transport_http'),
        },
        failureLabels: {
          rate_limited_429: t('events.failure_rate_limited_429'),
          upstream_5xx: t('events.failure_upstream_5xx'),
          stream_truncated: t('events.failure_stream_truncated'),
          force_cooldown: t('events.failure_force_cooldown'),
          other_failures: t('events.failure_other_failures'),
        },
      });
      return { label: t(CHIP_LABELS[key], { val: shown }) };
    },
    [credentialNames, facets.data, t, providerName],
  );

  const activeFilters = React.useMemo(
    () => EVENT_FILTER_KEYS.filter((key) => (committedParams[key]?.length ?? 0) > 0),
    [committedParams],
  );
  // The result verdict is a filter too, but it is not a URL parameter, so it has
  // to be counted separately: a list narrowed to failures with the Reset button
  // hidden would be a filter the operator can only clear by guessing.
  const hasActiveFilter = activeFilters.length > 0 || query.result !== 'all';

  const openFilterDrawer = React.useCallback(() => setIsFilterDrawerOpen(true), []);
  const closeFilterDrawer = React.useCallback(() => setIsFilterDrawerOpen(false), []);
  const closeEventDrawer = React.useCallback(() => setSelected(null), []);
  const closeExportDialog = React.useCallback(() => setIsExportOpen(false), []);
  const handleRetryProviders = React.useCallback(() => { void refetchProviders(); }, [refetchProviders]);
  const resolveCredentialName = React.useCallback(
    (authIndex: string) => credentialOptionLabel(credentials.get(authIndex)) || authIndex,
    [credentials],
  );
  const handleApplyFilterDrawer = React.useCallback((next: { params: Partial<Record<EventFilterKey, string[]>>; result: typeof query.result }) => {
    // Apply replaces every filter dimension, so a keystroke queued in the
    // search box must not land on top of the applied view.
    resetSearchQueue();
    commit(next.params, { result: next.result });
    setIsFilterDrawerOpen(false);
  }, [commit, resetSearchQueue]);
  const getEventKey = React.useCallback((event: UsageEvent) => event.id, []);
  const columnsControl = React.useMemo(
    () => (!isStacked ? (
      <RequestColumnsPopover
        orderedColumns={orderedColumns}
        userHidden={userHiddenSet}
        autoFolded={autoFoldedColumns}
        visibleCount={visibleCount}
        totalCount={totalCount}
        isReady={isColumnsReady}
        hasHiddenColumns={hasHiddenColumns}
        hasCustomOrder={hasCustomOrder}
        hasCustomWidths={hasCustomWidths}
        onToggle={handleToggleColumn}
        onShowAll={handleShowAllColumns}
        onMove={handleMoveColumn}
        onStep={handleStepColumn}
        onResetOrder={handleResetColumnOrder}
        onResetWidths={handleResetAllWidths}
      />
    ) : undefined),
    [
      isStacked,
      orderedColumns,
      userHiddenSet,
      autoFoldedColumns,
      visibleCount,
      totalCount,
      isColumnsReady,
      hasHiddenColumns,
      hasCustomOrder,
      hasCustomWidths,
      handleToggleColumn,
      handleShowAllColumns,
      handleMoveColumn,
      handleStepColumn,
      handleResetColumnOrder,
      handleResetAllWidths,
    ],
  );
  const streamStyle = React.useMemo(
    () =>
      ({
        '--req-grid-columns': gridTemplate,
        '--req-grid-gap': `${gridGap}px`,
        '--req-pad-inline': `${gridPadInline}px`,
        '--req-min-width': `${gridMinWidth}px`,
      }) as React.CSSProperties,
    [gridGap, gridMinWidth, gridPadInline, gridTemplate],
  );

  /**
   * Clear-all is offered in two places (the bar and the chip strip) and must
   * mean the same thing in both: filters and result go, the time window and the
   * layout choices stay. Resetting the window too would move the reader to a
   * different hour without saying so.
   */
  /**
   * One source grouping replaces what used to be two.
   *
   * "By provider" and "by auth source" were the same axis read at two zoom
   * levels, so the merged mode buckets on provider plus credential and then
   * decides per provider whether the credential half is worth printing: a line
   * that served every request through one credential gains nothing from
   * repeating it, while a line split across two must name them or both buckets
   * read as the same source.
   */
  const unknownProviderLabel = t('events.unknown_provider');
  const unknownCredentialLabel = t('events.unknown_credential');
  const multipleAuthSources = React.useMemo(
    () => providersWithMultipleAuthSources(events, credentials, providerName, unknownProviderLabel),
    [credentials, events, providerName, unknownProviderLabel],
  );

  const group = React.useMemo<RequestGroupConfig<UsageEvent> | undefined>(() => {
    if (grouping === 'time') return undefined;
    return {
      key: (event: UsageEvent) => {
        if (grouping === 'ua') return eventClientId(event) ?? UNKNOWN_EVENT_GROUP;
        const provider = eventProviderIdentity(event, providerName, unknownProviderLabel).key;
        const credential = eventCredentialIdentity(event, credentials, unknownCredentialLabel).key;
        return JSON.stringify([provider, credential]);
      },
      title: (_key: string, items: UsageEvent[]) => {
        if (grouping === 'ua') {
          const clientId = eventClientId(items[0]);
          return (
            <div className="request-group-title">
              <strong className="request-group-client">
                {clientId ? (
                  <span className="req-client-mark" aria-hidden="true">
                    <ClientMark id={clientId} category={items[0].client_agent_category} />
                  </span>
                ) : null}
                <span>{clientId ? clientDisplayName(clientId, t) : t('events.unknown_ua')}</span>
              </strong>
              <span>{t('events.record_count', { n: items.length })}</span>
            </div>
          );
        }
        const provider = eventProviderIdentity(items[0], providerName, unknownProviderLabel);
        const credential = eventCredentialIdentity(items[0], credentials, unknownCredentialLabel);
        return (
          <div className="request-group-title">
            <strong>
              {formatEventSourceGroupTitle(
                provider.label,
                credential.label,
                multipleAuthSources.has(provider.key),
              )}
            </strong>
            <span>{t('events.record_count', { n: items.length })}</span>
          </div>
        );
      },
    };
  }, [credentials, grouping, multipleAuthSources, providerName, t, unknownCredentialLabel, unknownProviderLabel]);

  const renderRequestRow = React.useCallback(
    (event: UsageEvent) => (
      <RequestRowView
        event={event}
        credentials={credentials}
        providerIcons={providerIcons}
        configuredProviders={configuredProviders}
        pluginLogos={pluginLogos}
        multiPortalKeys={multiPortalKeys}
        pluginTitles={pluginTitles}
        isProviderCatalogUnknown={isProviderCatalogUnproven}
        archive={archive}
        modelIcons={modelIcons}
        resolveProvider={resolveProviderCached}
        isLazyTooltips
        onOpen={setSelected}
        isSelected={selected === event.id}
        isChecked={selection.has(event.id)}
        isSelecting={isSelecting}
        onToggleSelect={handleToggleSelect}
        columnOrder={columnOrder}
        rowContext={rowContext}
      />
    ),
    [
      columnOrder,
      configuredProviders,
      credentials,
      handleToggleSelect,
      isProviderCatalogUnproven,
      isSelecting,
      modelIcons,
      multiPortalKeys,
      pluginLogos,
      pluginTitles,
      providerIcons,
      archive,
      resolveProviderCached,
      rowContext,
      selected,
      selection,
    ],
  );
  const ingestTone: StatusTone =
    !status || ingest.isError
      ? 'neutral'
      : status.enabled === false
        ? 'neutral'
        : status.healthy === true && !status.collector?.coverage_gaps
          ? 'success'
          : 'warn';
  const ingestLabel =
    !status || ingest.isError
      ? 'events.ingest_unknown'
      : status.enabled === false
        ? 'events.ingest_disabled'
        : ingestTone === 'success'
          ? 'events.ingest_healthy'
          : 'events.ingest_attention';


  const [hasOpenedFilterDrawer, setHasOpenedFilterDrawer] = React.useState(false);
  const [hasOpenedEventDrawer, setHasOpenedEventDrawer] = React.useState(false);
  const [hasOpenedExport, setHasOpenedExport] = React.useState(false);
  if (isFilterDrawerOpen && !hasOpenedFilterDrawer) setHasOpenedFilterDrawer(true);
  if (selected !== null && !hasOpenedEventDrawer) setHasOpenedEventDrawer(true);
  if (isExportOpen && !hasOpenedExport) setHasOpenedExport(true);

  return (
    <div ref={pageRef} className="terminal-page is-wide usage-events-page request-events-page">
      <RequestCollapsibleHeader collapse={collapse} pageRef={pageRef}>
        <div className="request-header-content">
          <header className="terminal-page-head">
            <div className="terminal-page-heading">
              <h1 className="terminal-title">{t('events.title')}</h1>
              <p className="terminal-subtitle request-window">
                {dayjs(displayWindow.from).format('MM-DD HH:mm')} — {dayjs(displayWindow.to).format('MM-DD HH:mm')}
              </p>
            </div>
            <div className="request-actions">
              <Popover>
                <PopoverTrigger
                  render={
                    <Button variant="ghost" className="request-ingest-trigger">
                      <StatusLabel tone={ingestTone}>{t(ingestLabel)}</StatusLabel>
                    </Button>
                  }
                />
                <PopoverContent placement="bottomRight">
                  <PopoverTitle className="m-0 mb-2 text-body font-semibold text-foreground">
                    {t('events.ingest_status')}
                  </PopoverTitle>
                  <div className="request-ingest">
                    <FactList
                      emphasis="quiet"
                      facts={[
                        { key: 'mode', label: t('events.collector_mode'), value: status?.collector?.mode || '—' },
                        { key: 'captured', label: t('events.captured'), value: status?.collector?.captured ?? '—' },
                        { key: 'gaps', label: t('events.coverage_gaps'), value: status?.collector?.coverage_gaps ?? '—' },
                        { key: 'pending', label: t('events.pending'), value: status?.stats?.pending ?? '—' },
                      ]}
                    />
                    <p>{t('events.delivery_semantics_hint')}</p>
                    {status?.collector?.last_error && <p>{status.collector.last_error}</p>}
                  </div>
                </PopoverContent>
              </Popover>
              <ToolButton
                icon={<CheckSquareOutlined />}
                label={t('events.select_requests')}
                variant={isSelecting ? 'active' : 'secondary'}
                aria-pressed={isSelecting}
                onClick={() => (isSelecting ? clearSelection() : setIsSelectMode(true))}
              />
              <RequestFoldToggle collapse={collapse} onToggle={handleToggleExpand} />
              <RefreshButton
                isRefreshing={isSyncing || isVisibleFetching}
                disabled={isSyncing}
                onRefresh={handleManualRefresh}
              />
            </div>
          </header>
          {rejectedParams.length > 0 && (
            <Notice
              tone="warning"
              title={t('events.rejected_filters', { n: rejectedParams.length })}
              description={`${rejectedParams.join(', ')} — ${t('events.rejected_filters_hint')}`}
            />
          )}
          {result.isError && (
            <LoadFailure
              title={t('events.load_error')}
              error={result.error}
              onRetry={() => {
                readCauseRef.current.isLiveRead = false;
                void result.refetch();
              }}
            />
          )}
          <RequestToolbar
            search={search}
            onSearchChange={setSearch}
            query={query}
            onTimeWindowChange={setTimeWindow}
            onResultChange={setResult}
            committedParams={committedParams}
            renderFacetMark={renderFacetMark}
            onFilterChange={setFilter}
            facets={facets.data?.facets}
            facetsFailed={facets.isError}
            credentials={credentials}
            resolveProviderName={providerName}
            filterCount={filterCount}
            onOpenFilters={openFilterDrawer}
            hasActiveFilter={hasActiveFilter}
            activeFilterCount={activeFilters.length}
            onClearFilters={clearFilters}
            grouping={grouping}
            onGroupingChange={changeGrouping}
            columnsControl={columnsControl}
          />
          <RequestFilterChips
            committed={committedParams}
            describe={describeChip}
            onRemove={removeFilterValue}
            onClearAll={clearFilters}
          />
          {hasOpenedFilterDrawer && (
            <RequestFilterDrawer
              open={isFilterDrawerOpen}
              onClose={closeFilterDrawer}
              committed={committedView}
              facets={facets.data?.facets}
              facetsFailed={facets.isError}
              credentialName={resolveCredentialName}
              providerName={providerName}
              renderFacetMark={renderFacetMark}
              onApply={handleApplyFilterDrawer}
            />
          )}
          {isCredentialsUnavailable && (
            <div className="request-detail-note" role="status">
              {t('events.credentials_unavailable')}
            </div>
          )}
        </div>
      </RequestCollapsibleHeader>
      <div className={cn('request-stream-slot', isSelecting && 'has-selection-dock')}>
        <section
          ref={streamRef}
          className={cn('request-stream', isStacked && 'is-stacked', isSelecting && 'is-selecting', isResizing && 'is-resizing')}
          data-hidden-columns={hiddenColumnsAttr}
          data-seam-columns={seamColumnsAttr}
          aria-label={t('events.title')}
          aria-busy={isVisibleFetching}
          style={streamStyle}
        >
          <div ref={scrollAreaRef} className="request-table-scroll-area">
            <RequestStreamHeader
              columns={orderedColumns}
              colWidths={colWidths}
              resizeEdges={resizeEdges}
              resizeGrips={resizeGrips}
              handleResizeStart={handleResizeStart}
              handleResetColumn={handleResetColumn}
              handleResizeKeyDown={handleResizeKeyDown}
              isSelecting={isSelecting}
              selectionState={loadedSelectionState(selection, events)}
              onToggleAll={handleToggleAll}
            />
            <div ref={listHostRef} className="request-list-host">
              <RequestTooltipLayer hostRef={listHostRef} replay={query.replay} resolveTip={resolveRequestTip} resolveRevision={tipRevision} />
              {!isQueryEnabled || result.isLoading ? (
                <TablePlaceholder rows={8} className="request-loading" />
              ) : events.length ? (
                <RequestVirtualList<UsageEvent>
                  ref={listRef}
                  key={`${viewScope}:${grouping}`}
                  overscanPx={isNativeScroll ? 640 : 576}
                  items={events}
                  getItemKey={getEventKey}
                  group={group}
                  onScroll={handleScroll}
                  renderItem={renderRequestRow}
                />
              ) : !result.isError ? (
                <EmptyState
                  title={t('events.empty_title')}
                  description={t(hasActiveFilter ? 'events.empty_filtered' : 'events.empty_hint')}
                />
              ) : (
                <div className="request-empty-error">{t('events.load_error')}</div>
              )}
            </div>
          </div>
          <RequestPagination
            collapse={collapse}
            onRestoreHeader={handleToggleExpand}
            stale={stale}
            isPlaceholderData={result.isPlaceholderData}
            page={cursors.length + 1}
            count={events.length}
            limit={query.limit!}
            isFetching={isVisibleFetching}
            isError={result.isError}
            hasMore={!!result.data?.has_more}
            hasNextCursor={!!result.data?.next_cursor}
            hasPrev={cursors.length > 0}
            onPageSizeChange={setPageSize}
            onPrev={handlePrevPage}
            onNext={handleNextPage}
            dock={isSelecting && (
              <RequestSelectionBar
                count={selection.size}
                isEveryLoadedSelected={loadedSelectionState(selection, events) === 'all'}
                onSelectLoaded={() => handleToggleAll(true)}
                onClear={clearSelection}
                onExport={() => setIsExportOpen(true)}
              />
            )}
          />
        </section>
        <RequestBackToTop scrolledDown={scrolledDown} pendingCount={pendingCount} onBackToTop={handleBackToTop} />
      </div>
      {hasOpenedEventDrawer && (
        <UsageEventDrawer
          credentials={credentials}
          eventId={selected}
          onClose={closeEventDrawer}
          events={events}
          onSelectEvent={setSelected}
          providerIcons={providerIcons}
          configuredProviders={configuredProviders}
          pluginLogos={pluginLogos}
          multiPortalKeys={multiPortalKeys}
          pluginTitles={pluginTitles}
          isProviderCatalogUnknown={isProviderCatalogUnproven}
          archive={archive}
          replay={query.replay}
        />
      )}
      {hasOpenedExport && (
        <React.Suspense fallback={null}>
          <LazyRequestExportDialog
            open={isExportOpen}
            onClose={closeExportDialog}
            selection={selection}
            colWidths={colWidths}
            credentials={credentials}
            providerIcons={providerIcons}
            configuredProviders={configuredProviders}
            pluginLogos={pluginLogos}
            multiPortalKeys={multiPortalKeys}
            pluginTitles={pluginTitles}
            isProviderUnproven={isProviderCatalogUnproven}
            onRetryProviders={handleRetryProviders}
            archive={archive}
          />
        </React.Suspense>
      )}
    </div>
  );
};
