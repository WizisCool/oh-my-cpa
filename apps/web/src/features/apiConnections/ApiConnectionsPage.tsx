import type { MessageKey } from '../../shared/i18n/catalog';
import { ClearFiltersButton, FilterDisclosure } from '../../shared/components/common/FilterDisclosure';
import React, { useRef } from 'react';
import { useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import { Select } from '@/shared/components/ui/select';
import { Button } from '@/shared/components/ui/button';
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowDownOutlined, PlusOutlined } from '../../shared/components/icons';
import { PageHeader } from '../../shared/components/common/PageHeader';
import { RefreshButton } from '../../shared/components/common/RefreshButton';
import { StatTiles } from '../../shared/components/common/StatTiles';
import { StatusLabel, type StatusTone } from '../../shared/components/common/StatusLabel';

import { useT } from '../../shared/i18n';
import { LobeIcon } from '../../shared/components/LobeIcon';
import { getProviderDefaultIcon } from '../../shared/types/providerIconIds';
import { DeferredMount } from '../../shared/components/common/DeferredMount';
import { createRouteLoader } from '../../shared/utils/routeLoader';
import { resolveProviderPickerIcon } from '../../shared/types/brandMark';
import { lookupProviderFamily, PROVIDER_FAMILIES } from '../../shared/types/providerFamilies';
import { SUCCESS_RATE_HEALTHY_PERCENT, successRateTone } from '../../shared/types/usageEventMetrics';
import { useApiConnectionIconOverrides } from './components/useApiConnectionIconOverrides';
import { usePluginOAuthLogos } from '../../shared/hooks/usePluginOAuthLogos';
import { useIsRoutePollingActive } from '../../shared/performance/routeContract';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useTimeZone } from '../../shared/utils/TimeZoneProvider';
import { trafficGrid as resolveTrafficGrid } from '../dashboard/components/dashboardProvidersLogic';
import { useApiConnectionList } from './components/useApiConnectionList';
import { useApiConnectionManagement } from './components/useApiConnectionManagement';

import { ApiConnectionTable } from './components/ApiConnectionTable';
import { useApiConnectionOrder } from './components/useApiConnectionOrder';
import { useApiConnectionBalancePins } from './components/useApiConnectionBalancePins';
import styles from './ApiConnectionsPage.module.css';
import {
  findAddressedConnection,
  DEFAULT_API_CONNECTION_FILTERS,
  needsAttention,
  apiConnectionTrafficById,
  summarizeApiConnections,
  totalApiConnectionTraffic,
  type ApiConnectionListFilters,
  type ApiConnectionSortKey,
  type ApiConnectionStatusFilter,
} from './components/apiConnectionOverview';
import { api, describeError } from '../../shared/api/client';
import { DEFAULT_SWR_STALE_TIME_MS, QUERY_KEYS } from '../../shared/api/queryKeys';
import type {
  ProviderBalanceItem,
  ProviderItem,
} from '../../shared/types/providers';
import {
  balanceCopyKeys,
  filterEnabledConnectionBalances,
  formatKeyBalanceError,
  isStoredConnectionDisabled,
  summarizeBalanceRefresh,
  updateApiConnectionBalancesCache,
} from './components/apiConnectionBalances';
import { LoadFailure, useToast } from '../../shared/components/feedback';
import { SearchInput } from '../../shared/components/common/SearchInput';
import { Toolbar } from '../../shared/components/common/Toolbar';
import { Count } from '../../shared/components/common/Count';
import { SummaryStrip } from '../../shared/components/common/SummaryStrip';

const ApiConnectionEditorDrawer = React.lazy(createRouteLoader(() =>
  import('./components/ApiConnectionEditorDrawer').then(module => ({ default: module.ApiConnectionEditorDrawer }))));
const IconPickerModal = React.lazy(createRouteLoader(() =>
  import('../../shared/components/IconPickerModal').then(module => ({ default: module.IconPickerModal }))));

/**
 * The window the list's traffic column counts. It is the key list's window too, so the two pages
 * that report traffic per row agree on what "recent" means.
 */

const TRAFFIC_WINDOW_QUERY = 'preset=24h';

const STATUS_TILES: readonly { key: ApiConnectionStatusFilter; tone: StatusTone; labelKey: MessageKey }[] = [
  { key: 'all', tone: 'neutral', labelKey: 'pro.stat_all' },
  { key: 'active', tone: 'success', labelKey: 'pro.status_active' },
  // Switching a connection off is the operator's choice, not a fault: the tile counts it without a verdict.
  { key: 'disabled', tone: 'neutral', labelKey: 'pro.status_disabled' },
  { key: 'attention', tone: 'danger', labelKey: 'pro.stat_attention' },
];

const SORT_LABELS: Record<ApiConnectionSortKey, MessageKey> = {
  custom: 'omc.sort_custom',
  'priority-desc': 'af.sort_priority',
};

export const ApiConnectionsPage: React.FC = () => {
  const t = useT();
  const isPhone = useIsPhoneViewport();
  const timeZone = useTimeZone();
  const toast = useToast();
  const queryClient = useQueryClient();

  const { providerIcons, writeApiConnectionIcon, shiftCachedApiConnectionIcons } = useApiConnectionIconOverrides();
  // A plugin-registered provider's own logo outranks everything the console stores
  // for it, because the plugin owns that provider's identity.
  const pluginLogos = usePluginOAuthLogos();
  const {
    apiConnections,
    isApiConnectionsLoading,
    isPlaintextReady,
    isFetchingApiConnections,
    hasApiConnectionsError,
    apiConnectionsErr,
    refetchApiConnections,
    settleApiConnectionRow,
    ensurePlaintextProvider,
  } = useApiConnectionList();
  // Which credential each row's balance tag reports. Declared before the editor, whose save
  // carries the key list that moves a pin to the credential it names.
  const balanceKeyPins = useApiConnectionBalancePins();

  const {
    createApiConnectionMutation,
    deleteApiConnectionMutation,
    updateApiConnectionMutation,
    toggleApiConnectionStatus,
    busyApiConnectionIds,
    testingKeyIds,
    keyProbeResults,
    isTestingAllKeys,
    isApiConnectionDrawerOpen,
    editingApiConnection,
    formFamily,
    setFormFamily,
    formName,
    setFormName,
    formAccountID,
    setFormAccountID,
    formBaseURL,
    setFormBaseURL,
    formWebsite,
    setFormWebsite,
    formBalanceKey,
    setFormBalanceKey,
    isBalanceKeyRemoved,
    setIsBalanceKeyRemoved,
    formPrefix,
    setFormPrefix,
    formPriority,
    setFormPriority,
    formDisabled,
    setFormDisabled,
    formConnectionPool,
    setFormConnectionPool,
    formPolicy,
    setFormPolicy,
    formBehavior,
    setFormBehavior,
    policySectionOpen,
    setPolicySectionOpen,
    isPolicyChecked,
    formKeys,
    setFormKeys,
    formHeaders,
    setFormHeaders,
    formModels,
    setFormModels,
    formTestModel,
    setFormTestModel,
    formIcon,
    iconManuallySelected,
    setIconManuallySelected,
    iconPickerOpen,
    setIconPickerOpen,
    targetApiConnectionForIcon,
    setTargetApiConnectionForIcon,
    renameApiConnection,
    keysSectionOpen,
    setKeysSectionOpen,
    headersSectionOpen,
    setHeadersSectionOpen,
    modelsSectionOpen,
    setModelsSectionOpen,
    balanceSectionOpen,
    setBalanceSectionOpen,
    expandedKeyIds,
    setExpandedKeyIds,
    expandedModelIds,
    setExpandedModelIds,
    endpointModels,
    setEndpointModels,
    isPullingModels,
    modelFetchSeqRef,
    websiteInputState,
    handlePullModels,
    isModelPickerOpen,
    setIsModelPickerOpen,
    handleAddPickedModels,
    toggleModelExpanded,
    handleAddModel,
    updateModelImage,
    toggleThinkingLevel,
    setThinkingLevels,
    handleSelectIcon,
    toggleKeyExpanded,
    handleKeyAdd,
    handleTestKey,
    handleTestAllKeys,
    handleCloseApiConnectionDrawer,
    handleOpenCreate,
    handleOpenEdit,
    handleSaveApiConnection,
    setFormIcon,
    setIsPullingModels,
  } = useApiConnectionManagement({
    toast,
    t,
    providerIcons,
    writeApiConnectionIcon,
    shiftCachedApiConnectionIcons,
    settleApiConnectionRow,
  });

  const pendingEditIntentRef = useRef<number>(0);
  const mountedRef = useRef<boolean>(true);
  const drawerOpenRef = useRef<boolean>(isApiConnectionDrawerOpen);
  const iconPickerOpenRef = useRef<boolean>(iconPickerOpen);
  React.useEffect(() => {
    drawerOpenRef.current = isApiConnectionDrawerOpen;
  }, [isApiConnectionDrawerOpen]);
  React.useEffect(() => {
    iconPickerOpenRef.current = iconPickerOpen;
  }, [iconPickerOpen]);
  React.useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      pendingEditIntentRef.current += 1;
    };
  }, []);

  const handleOpenCreateOwned = React.useCallback(() => {
    pendingEditIntentRef.current += 1;
    handleOpenCreate();
  }, [handleOpenCreate]);

  // A drill-down link names the connection it wants opened. The effect resolves it against the
  // loaded list and takes it out of the address as it opens, so a closed drawer stays closed and
  // the same link opens it again. Replacing via `navigate` instead of `setSearchParams` keeps
  // `location.hash` intact (`useSearchParams` navigates to `"?" + params`, which clears hash).
  const [searchParams] = useSearchParams();
  const location = useLocation();
  const navigate = useNavigate();
  const replaceSearchParamsPreservingHash = React.useCallback((next: URLSearchParams) => {
    const query = next.toString();
    navigate(
      {
        pathname: location.pathname,
        search: query ? `?${query}` : '',
        hash: location.hash,
      },
      { replace: true, state: location.state },
    );
  }, [location.hash, location.pathname, location.state, navigate]);
  // Consumed once per navigation entry (`location.key`) so urgent drawer state updates cannot
  // re-run this effect before React Router's transition clears the one-shot query parameters.
  const consumedIntentKeyRef = useRef<string | null>(null);
  const wantsAddAction = searchParams.get('action') === 'add';
  const addressedConnection = searchParams.get('provider');
  React.useEffect(() => {
    if (!wantsAddAction && !addressedConnection) {
      consumedIntentKeyRef.current = null;
      return;
    }
    if (consumedIntentKeyRef.current === location.key) return;
    if (wantsAddAction) {
      consumedIntentKeyRef.current = location.key;
      const next = new URLSearchParams(searchParams);
      next.delete('action');
      next.delete('provider');
      replaceSearchParamsPreservingHash(next);
      handleOpenCreateOwned();
      return;
    }
    let matched: ProviderItem | undefined;
    // An address still being looked up gives way to an editor opened meanwhile, and to its draft.
    if (!isApiConnectionDrawerOpen) {
      if (!isPlaintextReady) return;
      matched = findAddressedConnection(apiConnections, addressedConnection!);
      // The palette may know a connection this list is only now reading.
      if (!matched && isFetchingApiConnections) return;
    }
    consumedIntentKeyRef.current = location.key;
    const next = new URLSearchParams(searchParams);
    next.delete('provider');
    replaceSearchParamsPreservingHash(next);
    if (matched) handleOpenEdit(matched);
  }, [
    addressedConnection,
    apiConnections,
    handleOpenCreateOwned,
    handleOpenEdit,
    isApiConnectionDrawerOpen,
    isFetchingApiConnections,
    isPlaintextReady,
    location.key,
    replaceSearchParamsPreservingHash,
    searchParams,
    wantsAddAction,
  ]);

  // Family labels and the picker's options both come from the family registry, so a
  // family the console manages cannot appear in one and not the other.
  const familyDisplayNames: Record<string, string> = Object.fromEntries(
    PROVIDER_FAMILIES.map((family) => [family.id, t(family.labelKey)]),
  );

  // The window's traffic per provider. It is the dashboard's own read, so a request is credited
  // to the same row here as in the dashboard's provider panel. A partial answer is withheld
  // rather than shown: a connection missing from it would read as having served nothing.
  const trafficQuery = useQuery({
    queryKey: ['dashboard-providers', TRAFFIC_WINDOW_QUERY],
    queryFn: () => api.getDashboardProviders(TRAFFIC_WINDOW_QUERY),
    staleTime: 30_000,
    placeholderData: keepPreviousData,
    meta: { silent: true },
  });

  const isRoutePollingActive = useIsRoutePollingActive();
  const balancesQuery = useQuery({
    queryKey: QUERY_KEYS.providerBalances,
    queryFn: ({ signal }) => api.getProviderBalances({ signal, connection: true }),
    staleTime: DEFAULT_SWR_STALE_TIME_MS,
    placeholderData: keepPreviousData,
    meta: { silent: true },
    // Check for calendar updates on a long-lived page without re-querying upstream balances.
    refetchInterval: ({ state }) => isRoutePollingActive && state.data?.providers.some(
      (provider) => provider.official_provider === 'deepseek',
    ) ? 60 * 60_000 : false,
  });

  const refreshBalancesMutation = useMutation({
    mutationFn: () => api.refreshProviderBalances({}, { connection: true }),
    onSuccess: (data) => updateApiConnectionBalancesCache(queryClient, data),
  });

  const enabledConnectionIds = React.useMemo(
    () => new Set(apiConnections.filter((conn) => !conn.disabled).map((conn) => conn.id)),
    [apiConnections],
  );

  const balancesByConnectionId = React.useMemo(
    () => filterEnabledConnectionBalances(balancesQuery.data?.providers, enabledConnectionIds),
    [balancesQuery.data, enabledConnectionIds],
  );

  // An API connection has a balance to refresh once it is enabled and the server can read it:
  // DeepSeek and OpenCode Go always, OpenRouter once its management key is stored.
  const hasConnectionBalances = balancesByConnectionId.size > 0;

  const handleRefreshAllBalances = async () => {
    if (refreshBalancesMutation.isPending) return;
    try {
      const result = await refreshBalancesMutation.mutateAsync();
      const outcome = summarizeBalanceRefresh(result);
      if (outcome.failedKeys > 0 && outcome.okKeys === 0) {
        toast.error((outcome.firstError && formatKeyBalanceError(outcome.firstError)) || t('pro.balance_error_short'));
      } else if (outcome.failed > 0) {
        toast.warning(t('pro.balance_refresh_partial', { failed: outcome.failed, count: outcome.total }));
      } else if (result.persist_error) {
        toast.warning(t('pro.balance_persist_warning'));
      } else if (outcome.total > 0) {
        toast.success(t('pro.balance_refreshed_toast', { count: outcome.total }));
      }
    } catch (err) {
      toast.error(describeError(err));
    }
  };

  const [refreshingBalanceIds, setRefreshingBalanceIds] = React.useState<Set<string>>(() => new Set());
  // Counts, not a set: every switch operation owns one refresh, and rapid switches may overlap.
  const refreshingBalanceCountsRef = React.useRef<Map<string, number>>(new Map());

  const effectiveRefreshingBalanceIds = React.useMemo(() => {
    if (!refreshBalancesMutation.isPending) return refreshingBalanceIds;
    return new Set([...refreshingBalanceIds, ...balancesByConnectionId.keys()]);
  }, [refreshBalancesMutation.isPending, refreshingBalanceIds, balancesByConnectionId]);

  const runConnectionBalanceRefresh = React.useCallback(async (apiConnection: ProviderItem, announce: boolean) => {
    const counts = refreshingBalanceCountsRef.current;
    counts.set(apiConnection.id, (counts.get(apiConnection.id) ?? 0) + 1);
    setRefreshingBalanceIds(new Set(counts.keys()));
    try {
      // A switch write settles before this runs, so the targeted read must also accept the row
      // when a later switch in the same burst has already turned it off.
      const response = await api.refreshProviderBalances(
        { provider_id: apiConnection.id, include_disabled: true },
        { connection: true },
      );
      await updateApiConnectionBalancesCache(queryClient, response, { provider_id: apiConnection.id });
      const refreshed = response.providers[0];
      const failedKey = refreshed?.keys.find((key) => key.status === 'error');
      if (failedKey) {
        toast.error(formatKeyBalanceError(failedKey) || t('pro.balance_error_short'));
      } else if (response.persist_error) {
        toast.warning(t('pro.balance_persist_warning'));
      } else if (announce) {
        toast.success(t(balanceCopyKeys(refreshed?.official_provider ?? '').refreshedOneToast, { name: apiConnection.name }));
      }
      return Boolean(refreshed?.keys.length);
    } catch (err) {
      toast.error(describeError(err));
      return false;
    } finally {
      const remaining = (counts.get(apiConnection.id) ?? 1) - 1;
      if (remaining > 0) counts.set(apiConnection.id, remaining);
      else counts.delete(apiConnection.id);
      setRefreshingBalanceIds(new Set(counts.keys()));
    }
  }, [queryClient, t, toast]);

  const handleRefreshConnectionBalance = React.useCallback(async (apiConnection: ProviderItem) => {
    if (apiConnection.disabled || refreshBalancesMutation.isPending || refreshingBalanceCountsRef.current.has(apiConnection.id)) return;
    await runConnectionBalanceRefresh(apiConnection, true);
  }, [refreshBalancesMutation.isPending, runConnectionBalanceRefresh]);

  // A switch refreshes once per applied toggle. It stays quiet on success because the switch and
  // the refreshed tag already say what happened; a failure still reports itself.
  const handleToggleBalance = React.useCallback((apiConnection: ProviderItem) => (
    runConnectionBalanceRefresh(apiConnection, false)
  ), [runConnectionBalanceRefresh]);

  const handleStoredBalanceUpdated = React.useCallback((item: ProviderBalanceItem) => (
    updateApiConnectionBalancesCache(queryClient, { providers: [item] }, { provider_id: item.provider_id })
  ), [queryClient]);
  // Read defensively: the traffic column is an addition to the list, so a malformed answer must
  // leave the column unknown rather than take the page down with it.
  const windowProviders = Array.isArray(trafficQuery.data?.providers) && !trafficQuery.data.partial_errors?.length
    ? trafficQuery.data.providers
    : undefined;
  const windowCredentials = trafficQuery.data?.credentials;
  const traffic = React.useMemo(
    () => apiConnectionTrafficById(apiConnections, windowProviders, Array.isArray(windowCredentials) ? windowCredentials : []),
    [apiConnections, windowProviders, windowCredentials],
  );
  const windowTotals = React.useMemo(() => totalApiConnectionTraffic(apiConnections, traffic), [apiConnections, traffic]);
  // The grid the window was answered on, shared by every row's strip; its labels are resolved once
  // rather than per row or per hint. A phone lists cards without a strip, so it skips the grid.
  const fromMs = trafficQuery.data?.window?.from ?? 0;
  const toMs = trafficQuery.data?.window?.to ?? 0;
  const bucketMs = trafficQuery.data?.bucket_ms ?? 0;
  const trafficGrid = React.useMemo(
    () => (traffic && !isPhone ? resolveTrafficGrid(fromMs, toMs, bucketMs, timeZone) : undefined),
    [traffic, isPhone, fromMs, toMs, bucketMs, timeZone],
  );

  const [filters, setFilters] = React.useState<ApiConnectionListFilters>(DEFAULT_API_CONNECTION_FILTERS);
  const updateFilters = (patch: Partial<ApiConnectionListFilters>) => setFilters((previous) => ({ ...previous, ...patch }));
  const isFiltered = filters.status !== 'all' || filters.family !== 'all' || filters.search.trim() !== '';

  // The same reading of "is this connection on?" the row's switch and label use, so a tile never
  // counts a row as enabled while the row itself shows the operator's newer intent.
  const apiConnectionOrder = useApiConnectionOrder(apiConnections);
  const overview = summarizeApiConnections(
    apiConnectionOrder.ordered,
    filters,
    (apiConnection) => !apiConnection.disabled,
    traffic,
  );
  const hasList = !isApiConnectionsLoading && !(hasApiConnectionsError && apiConnections.length === 0);

  const totalApiConnections = apiConnections.length;
  const isApiConnectionEnabled = (p: typeof apiConnections[number]) => !p.disabled;
  const activeCount = apiConnections.filter((p) => isApiConnectionEnabled(p)).length;
  const attentionCount = apiConnections.filter((p) => {
    const enabled = isApiConnectionEnabled(p);
    return needsAttention(p, enabled, traffic?.get(p.id));
  }).length;
  const disabledCount = apiConnections.filter((p) => !isApiConnectionEnabled(p)).length;

  const summary = (hasList && totalApiConnections > 0) || isApiConnectionsLoading ? (
    <SummaryStrip>
      <SummaryStrip.Total>
        {t('af.meta_total', { n: isApiConnectionsLoading ? '—' : totalApiConnections })}
      </SummaryStrip.Total>
      <SummaryStrip.Divider />
      <SummaryStrip.Item tone="healthy">
        {t('af.meta_active', { n: isApiConnectionsLoading ? '—' : activeCount })}
      </SummaryStrip.Item>
      {(!isApiConnectionsLoading && attentionCount > 0) && (
        <>
          <SummaryStrip.Divider />
          <SummaryStrip.Item tone="attention">
            {t('omc.quota_filter_attention')} {attentionCount}
          </SummaryStrip.Item>
        </>
      )}
      {(!isApiConnectionsLoading && disabledCount > 0) && (
        <>
          <SummaryStrip.Divider />
          <SummaryStrip.Item tone="disabled">
            {t('af.meta_disabled', { n: disabledCount })}
          </SummaryStrip.Item>
        </>
      )}
    </SummaryStrip>
  ) : undefined;

  // Families present in the list, in the registry's order, then any the registry does not know.
  const familyOptions = [
    ...PROVIDER_FAMILIES.map((family) => family.id),
    ...Object.keys(overview.familyCounts).filter((family) => !lookupProviderFamily(family)),
  ].filter((family) => family === filters.family || (overview.familyCounts[family] ?? 0) > 0);
  const selectedFamilyLabel = filters.family === 'all' ? undefined : familyDisplayNames[filters.family] ?? filters.family;

  const rateTone = successRateTone(windowTotals?.successRate);

  return (
    <div className="terminal-page terminal-page-stack api-connections-page">
      <PageHeader
        title={t('pro.connections_title')}
        mobileActions={(
          <>
            {hasConnectionBalances && (
              <RefreshButton
                label={t('pro.refresh_balances')}
                isRefreshing={refreshBalancesMutation.isPending}
                onRefresh={() => void handleRefreshAllBalances()}
              />
            )}
            <Button variant="primary" icon={<PlusOutlined />} onClick={handleOpenCreateOwned}>{t('pro.add_connection')}</Button>
          </>
        )}
        actions={(
          <>
            {hasConnectionBalances && (
              <RefreshButton
                label={t('pro.refresh_balances')}
                isRefreshing={refreshBalancesMutation.isPending}
                onRefresh={() => void handleRefreshAllBalances()}
              />
            )}
            {/* Creating an API connection writes the gateway's configuration, which the demonstration
                refuses; the drawer still opens so the form can be read. */}
            <Button variant="primary" icon={<PlusOutlined />} onClick={handleOpenCreateOwned}>
              {t('pro.add_connection')}
            </Button>
          </>
        )}
      >
        {/* On a phone the status filter below states the same counts, one line further down. */}
        {!isPhone && summary}
      </PageHeader>

      {hasApiConnectionsError && (
        <LoadFailure title={t('common.load_failed_title')} error={apiConnectionsErr} onRetry={() => void refetchApiConnections()} />
      )}

      <section className={styles['api-connection-overview']}>
        <StatTiles
          ariaLabel={t('pro.status_filter')}
          testId="api-connection-stats"
          tileTestIdPrefix="api-connection-stat"
          selected={filters.status}
          onSelect={(status) => updateFilters({ status })}
          tiles={STATUS_TILES.map((tile) => ({
            key: tile.key,
            label: t(tile.labelKey),
            value: hasList ? overview.statusCounts[tile.key] : undefined,
            tone: tile.tone,
            hint: tile.key === 'attention' ? t('pro.stat_attention_hint', { n: SUCCESS_RATE_HEALTHY_PERCENT }) : undefined,
          }))}
        />

        <Toolbar variant="ruled" className="logs-toolbar">
          <SearchInput
            className={styles['api-connection-search']}
            label={t('pro.search_placeholder')}
            value={filters.search}
            onChange={(text) => updateFilters({ search: text })}
          />
          <FilterDisclosure
            activeLabel={[
              selectedFamilyLabel,
              apiConnectionOrder.sort !== 'custom' && { label: t(SORT_LABELS[apiConnectionOrder.sort]), icon: <ArrowDownOutlined /> },
            ]}
            clear={isFiltered && (
              <ClearFiltersButton size="sm" label={t('pro.clear_filters')} onClick={() => setFilters(DEFAULT_API_CONNECTION_FILTERS)} />
            )}
          >
            <Select
              className={styles['api-connection-family-filter']}
              value={filters.family}
              aria-label={t('pro.family_filter')}
              popupMatchSelectWidth={false}
              labelRender={isPhone && selectedFamilyLabel ? () => selectedFamilyLabel : undefined}
              onChange={(family: string) => updateFilters({ family })}
              options={[
                { value: 'all', label: t('pro.family_all') },
                ...familyOptions.map((family) => {
                  const meta = lookupProviderFamily(family);
                  return {
                    value: family,
                    label: (
                      <span className={styles['family-option']}>
                        <span className={styles['family-option-main']}>
                          {meta && <LobeIcon iconId={meta.iconId} size={14} variant="mono" />}
                          <span className="glyph-label is-clipped">{familyDisplayNames[family] ?? family}</span>
                        </span>
                        <Count>{overview.familyCounts[family] ?? 0}</Count>
                      </span>
                    ),
                  };
                }),
              ]}
            />
            {/* An order, not a filter: clearing the filters keeps it. Under the priority sort a drag
                still works and makes the drawn order the custom one. */}
            <Select<ApiConnectionSortKey>
              className={styles['api-connection-sort']}
              value={apiConnectionOrder.sort}
              aria-label={t('af.sort_label')}
              disabled={!apiConnectionOrder.isSortReady}
              popupMatchSelectWidth={false}
              onChange={(sort) => void apiConnectionOrder.setSort(sort)}
              options={(Object.keys(SORT_LABELS) as ApiConnectionSortKey[]).map((sort) => ({ value: sort, label: t(SORT_LABELS[sort]) }))}
              data-testid="api-connection-sort"
            />
          </FilterDisclosure>
          {/* The window's totals over every configured connection, whatever the filters show: the
              line answers "how busy is the gateway's apiConnection pool", not "how busy is this view". */}
          <div className={styles['window-summary']} data-testid="api-connection-window-summary">
            <span className={styles['window-label']}>{t('pro.window_24h')}</span>
            {windowTotals ? (
              <>
                <span>{t('pro.traffic_requests', { n: windowTotals.total.toLocaleString('en') })}</span>
                {windowTotals.successRate !== null && (
                  <StatusLabel tone={rateTone}>
                    {t('pro.window_success_rate', { rate: windowTotals.successRate.toFixed(1) })}
                  </StatusLabel>
                )}
              </>
            ) : (
              <span>{trafficQuery.isPending ? '…' : t('pro.traffic_unknown')}</span>
            )}
          </div>
        </Toolbar>
      </section>

      <ApiConnectionTable
        apiConnections={overview.visible}
        isApiConnectionsLoading={isApiConnectionsLoading}
        isBlocked={hasApiConnectionsError && apiConnections.length === 0}
        emptyText={apiConnections.length > 0 ? t('pro.connections_filter_empty') : t('pro.connections_empty')}
        traffic={traffic}
        trafficGrid={trafficGrid}
        balancesByConnectionId={balancesByConnectionId}
        deepSeekHolidays={balancesQuery.data?.deepseek_holidays}
        refreshingBalanceIds={effectiveRefreshingBalanceIds}
        balanceKeyPins={balanceKeyPins.pins}
        onPinBalanceKey={balanceKeyPins.isReady ? balanceKeyPins.pin : undefined}
        onUnpinBalanceKey={balanceKeyPins.isReady ? balanceKeyPins.unpin : undefined}
        onRefreshBalance={(apiConnection) => void handleRefreshConnectionBalance(apiConnection)}
        onToggleBalance={handleToggleBalance}
        providerIcons={providerIcons}
        pluginLogos={pluginLogos}
        toggleApiConnectionStatus={toggleApiConnectionStatus}
        busyApiConnectionIds={busyApiConnectionIds}
        deleteApiConnectionMutation={deleteApiConnectionMutation}
        handleOpenEdit={(apiConnection) => {
          if (isApiConnectionDrawerOpen || iconPickerOpen) return;
          const intent = ++pendingEditIntentRef.current;
          if (isPlaintextReady) {
            handleOpenEdit(apiConnection);
            return;
          }
          void ensurePlaintextProvider(apiConnection).then((result) => {
            if (
              !mountedRef.current
              || pendingEditIntentRef.current !== intent
              || drawerOpenRef.current
              || iconPickerOpenRef.current
            ) {
              return;
            }
            if (!result.ok) {
              toast.error(
                result.reason === 'missing'
                  ? t('pro.error_stale_identity')
                  : describeError(result.error) || t('common.load_failed_title'),
              );
              return;
            }
            handleOpenEdit(result.provider);
          });
        }}
        setIconPickerOpen={(open) => {
          if (open && (isApiConnectionDrawerOpen || iconPickerOpen)) return;
          if (open) pendingEditIntentRef.current += 1;
          setIconPickerOpen(open);
        }}
        setTargetApiConnectionForIcon={(apiConnection) => {
          if (apiConnection && (isApiConnectionDrawerOpen || iconPickerOpen)) return;
          if (apiConnection) pendingEditIntentRef.current += 1;
          setTargetApiConnectionForIcon(apiConnection);
        }}
        onRename={renameApiConnection}
        onMove={apiConnectionOrder.loaded ? apiConnectionOrder.move : undefined}
      />

      <DeferredMount isActive={isApiConnectionDrawerOpen}>
        <ApiConnectionEditorDrawer
          familyDisplayNames={familyDisplayNames}
          storedBalance={editingApiConnection ? balancesByConnectionId.get(editingApiConnection.id) : undefined}
          balanceKeyPin={editingApiConnection ? balanceKeyPins.pins[editingApiConnection.id] : undefined}
          onPinBalanceKey={editingApiConnection && balanceKeyPins.isReady
            ? (keyIndex) => balanceKeyPins.pin(editingApiConnection.id, keyIndex)
            : undefined}
          onUnpinBalanceKey={editingApiConnection && balanceKeyPins.isReady
            ? () => balanceKeyPins.unpin(editingApiConnection.id)
            : undefined}
          isStoredConnectionDisabled={isStoredConnectionDisabled(editingApiConnection, apiConnections)}
          onStoredBalanceUpdated={handleStoredBalanceUpdated}
          createApiConnectionMutation={createApiConnectionMutation}
          updateApiConnectionMutation={updateApiConnectionMutation}
          isApiConnectionDrawerOpen={isApiConnectionDrawerOpen}
          editingApiConnection={editingApiConnection}
          formFamily={formFamily}
          setFormFamily={setFormFamily}
          formName={formName}
          setFormName={setFormName}
          formAccountID={formAccountID}
          setFormAccountID={setFormAccountID}
          formBaseURL={formBaseURL}
          setFormBaseURL={setFormBaseURL}
          formWebsite={formWebsite}
          setFormWebsite={setFormWebsite}
          formBalanceKey={formBalanceKey}
          setFormBalanceKey={setFormBalanceKey}
          isBalanceKeyRemoved={isBalanceKeyRemoved}
          setIsBalanceKeyRemoved={setIsBalanceKeyRemoved}
          formPrefix={formPrefix}
          setFormPrefix={setFormPrefix}
          formPriority={formPriority}
          setFormPriority={setFormPriority}
          formDisabled={formDisabled}
          setFormDisabled={setFormDisabled}
          formConnectionPool={formConnectionPool}
          setFormConnectionPool={setFormConnectionPool}
          formPolicy={formPolicy}
          setFormPolicy={setFormPolicy}
          formBehavior={formBehavior}
          setFormBehavior={setFormBehavior}
          policySectionOpen={policySectionOpen}
          setPolicySectionOpen={setPolicySectionOpen}
          isPolicyChecked={isPolicyChecked}
          formKeys={formKeys}
          setFormKeys={setFormKeys}
          formHeaders={formHeaders}
          setFormHeaders={setFormHeaders}
          formModels={formModels}
          setFormModels={setFormModels}
          formTestModel={formTestModel}
          setFormTestModel={setFormTestModel}
          formIcon={formIcon}
          iconManuallySelected={iconManuallySelected}
          setIconManuallySelected={setIconManuallySelected}
          setIconPickerOpen={setIconPickerOpen}
          setTargetApiConnectionForIcon={setTargetApiConnectionForIcon}
          setFormIcon={setFormIcon}
          setIsPullingModels={setIsPullingModels}
          keysSectionOpen={keysSectionOpen}
          setKeysSectionOpen={setKeysSectionOpen}
          headersSectionOpen={headersSectionOpen}
          setHeadersSectionOpen={setHeadersSectionOpen}
          modelsSectionOpen={modelsSectionOpen}
          setModelsSectionOpen={setModelsSectionOpen}
          balanceSectionOpen={balanceSectionOpen}
          setBalanceSectionOpen={setBalanceSectionOpen}
          expandedKeyIds={expandedKeyIds}
          setExpandedKeyIds={setExpandedKeyIds}
          expandedModelIds={expandedModelIds}
          setExpandedModelIds={setExpandedModelIds}
          endpointModels={endpointModels}
          setEndpointModels={setEndpointModels}
          isPullingModels={isPullingModels}
          modelFetchSeqRef={modelFetchSeqRef}
          websiteInputState={websiteInputState}
          handlePullModels={handlePullModels}
          isModelPickerOpen={isModelPickerOpen}
          setIsModelPickerOpen={setIsModelPickerOpen}
          handleAddPickedModels={handleAddPickedModels}
          toggleModelExpanded={toggleModelExpanded}
          handleAddModel={handleAddModel}
          updateModelImage={updateModelImage}
          toggleThinkingLevel={toggleThinkingLevel}
          setThinkingLevels={setThinkingLevels}
          toggleKeyExpanded={toggleKeyExpanded}
          handleKeyAdd={handleKeyAdd}
          testingKeyIds={testingKeyIds}
          keyProbeResults={keyProbeResults}
          isTestingAllKeys={isTestingAllKeys}
          handleTestKey={handleTestKey}
          handleTestAllKeys={handleTestAllKeys}
          handleCloseApiConnectionDrawer={handleCloseApiConnectionDrawer}
          handleSaveApiConnection={handleSaveApiConnection}
        />
      </DeferredMount>

      {/* LobeHub Icon Picker Modal */}
      <DeferredMount isActive={iconPickerOpen}>
        <IconPickerModal
          open={iconPickerOpen}
          currentIcon={
            targetApiConnectionForIcon
              ? resolveProviderPickerIcon(targetApiConnectionForIcon, { providerIcons, pluginLogos })
              : formIcon
          }
          onSelect={handleSelectIcon}
          onDeleted={(id) => {
            if (formIcon === `custom:${id}`) {
              setFormIcon(getProviderDefaultIcon(formFamily, formName, formBaseURL));
              setIconManuallySelected(false);
            }
          }}
          onClose={() => {
            setIconPickerOpen(false);
            setTargetApiConnectionForIcon(null);
          }}
        />
      </DeferredMount>
    </div>
  );
};
