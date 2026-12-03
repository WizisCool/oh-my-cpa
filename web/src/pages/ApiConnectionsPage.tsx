import type { MessageKey } from '../i18n/catalog';
import { FilterDisclosure } from '../components/common/FilterDisclosure';
import React, { useRef } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Select } from '@/components/ui/select';
import { Button } from '@/components/ui/button';
import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { PlusOutlined } from '../components/icons';
import { PageHeader } from '../components/common/PageHeader';
import { RefreshButton } from '../components/common/RefreshButton';
import { StatTiles } from '../components/common/StatTiles';
import { StatusLabel, type StatusTone } from '../components/common/StatusLabel';

import { useT } from '../i18n';
import { getProviderDefaultIcon } from '../types/providerIconIds';
import { DeferredMount } from '../components/common/DeferredMount';
import { createRouteLoader } from '../utils/routeLoader';
import { resolveProviderPickerIcon } from '../types/brandMark';
import { lookupProviderFamily, PROVIDER_FAMILIES } from '../types/providerFamilies';
import { SUCCESS_RATE_HEALTHY_PERCENT, successRateTone } from '../types/usageEventMetrics';
import { useApiConnectionIconOverrides } from '../components/apiConnections/useApiConnectionIconOverrides';
import { usePluginOAuthLogos } from '../hooks/usePluginOAuthLogos';
import { useIsPhoneViewport } from '../hooks/useIsPhoneViewport';
import { useTimeZone } from '../utils/TimeZoneProvider';
import { trafficGrid as resolveTrafficGrid } from '../components/dashboard/dashboardProvidersLogic';
import { useApiConnectionList } from '../components/apiConnections/useApiConnectionList';
import { useApiConnectionManagement } from '../components/apiConnections/useApiConnectionManagement';

import { ApiConnectionTable } from '../components/apiConnections/ApiConnectionTable';
import { useApiConnectionOrder } from '../components/apiConnections/useApiConnectionOrder';
import styles from './ApiConnectionsPage.module.css';
import {
  DEFAULT_API_CONNECTION_FILTERS,
  needsAttention,
  apiConnectionTrafficById,
  summarizeApiConnections,
  totalApiConnectionTraffic,
  type ApiConnectionListFilters,
  type ApiConnectionSortKey,
  type ApiConnectionStatusFilter,
} from '../components/apiConnections/apiConnectionOverview';
import { api, describeError } from '../api/client';
import { DEFAULT_SWR_STALE_TIME_MS, QUERY_KEYS } from '../api/queryKeys';
import { isDemoMode } from '../types/demoMode';
import type {
  ProviderBalanceItem,
  ProviderBalancesResponse,
  ProviderItem,
  RefreshProviderBalancesPayload,
} from '../types/providers';
import {
  collectUnfetchedEnabledBalanceTargets,
  filterEnabledConnectionBalances,
  formatKeyBalanceError,
  mergeApiConnectionBalancesResponse,
  summarizeBalanceRefresh,
} from '../components/apiConnections/apiConnectionBalances';
import { LoadFailure, useToast } from '../components/feedback';
import { SearchInput } from '../components/common/SearchInput';
import { Toolbar } from '../components/common/Toolbar';
import { Count } from '../components/common/Count';
import { SummaryStrip } from '../components/common/SummaryStrip';

const ApiConnectionEditorDrawer = React.lazy(createRouteLoader(() =>
  import('../components/apiConnections/ApiConnectionEditorDrawer').then(module => ({ default: module.ApiConnectionEditorDrawer }))));
const IconPickerModal = React.lazy(createRouteLoader(() =>
  import('../components/IconPickerModal').then(module => ({ default: module.IconPickerModal }))));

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
    hasApiConnectionsError,
    apiConnectionsErr,
    refetchApiConnections,
    settleApiConnectionRow,
  } = useApiConnectionList();
  const {
    createApiConnectionMutation,
    deleteApiConnectionMutation,
    updateApiConnectionMutation,
    toggleApiConnectionStatus,
    busyApiConnectionIds,
    testingKeyIds,
    isTestingAllKeys,
    isApiConnectionDrawerOpen,
    editingApiConnection,
    formFamily,
    setFormFamily,
    formName,
    setFormName,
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

  // A drill-down link names the connection it wants opened. The effect resolves it
  // against the loaded list rather than reopening on every render, so a closed
  // drawer stays closed while the same link is still in the address bar.
  const [searchParams] = useSearchParams();
  const targetApiConnectionParam = searchParams.get('provider');
  const handledTargetRef = useRef<string | null>(null);

  React.useEffect(() => {
    if (!targetApiConnectionParam || isApiConnectionsLoading || apiConnections.length === 0) return;
    if (handledTargetRef.current === targetApiConnectionParam) return;
    handledTargetRef.current = targetApiConnectionParam;
    const norm = targetApiConnectionParam.toLowerCase().trim();
    const matched = apiConnections.find(
      (p) =>
        p.id.toLowerCase() === norm ||
        p.name?.toLowerCase() === norm ||
        p.upstream_name?.toLowerCase() === norm ||
        p.family?.toLowerCase() === norm
    );
    if (matched) {
      handleOpenEdit(matched);
    }
  }, [targetApiConnectionParam, isApiConnectionsLoading, apiConnections]);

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

  const balancesQuery = useQuery({
    queryKey: QUERY_KEYS.providerBalances,
    queryFn: ({ signal }) => api.getProviderBalances({ signal }),
    staleTime: DEFAULT_SWR_STALE_TIME_MS,
    placeholderData: keepPreviousData,
    meta: { silent: true },
  });

  const refreshBalancesMutation = useMutation({
    mutationFn: (payload: RefreshProviderBalancesPayload = {}) => api.refreshProviderBalances(payload),
    onSuccess: (data, variables) => {
      queryClient.setQueryData<ProviderBalancesResponse>(
        QUERY_KEYS.providerBalances,
        (previous) => mergeApiConnectionBalancesResponse(previous, data, variables),
      );
    },
  });

  const disabledConnectionIds = React.useMemo(
    () => new Set(apiConnections.filter((conn) => conn.disabled).map((conn) => conn.id)),
    [apiConnections],
  );

  const autoFetchedBalanceKeysRef = React.useRef<Set<string>>(new Set());
  React.useEffect(() => {
    if (
      isDemoMode() ||
      isApiConnectionsLoading ||
      (hasApiConnectionsError && apiConnections.length === 0) ||
      refreshBalancesMutation.isPending
    ) {
      return;
    }
    const { connectionIds, signatures } = collectUnfetchedEnabledBalanceTargets(
      balancesQuery.data?.providers,
      disabledConnectionIds,
      autoFetchedBalanceKeysRef.current,
    );
    if (connectionIds.length === 0) return;
    for (const sig of signatures) autoFetchedBalanceKeysRef.current.add(sig);
    refreshBalancesMutation.mutate({ provider_ids: connectionIds });
  }, [
    apiConnections.length,
    balancesQuery.data,
    disabledConnectionIds,
    hasApiConnectionsError,
    isApiConnectionsLoading,
    refreshBalancesMutation,
  ]);

  const balancesByConnectionId = React.useMemo(
    () => filterEnabledConnectionBalances(balancesQuery.data?.providers, disabledConnectionIds),
    [balancesQuery.data, disabledConnectionIds],
  );

  // An API connection has a balance to refresh once it is enabled and the server can read it:
  // DeepSeek always, OpenRouter once its management key is stored.
  const hasConnectionBalances = balancesByConnectionId.size > 0;

  const handleRefreshAllBalances = async () => {
    if (refreshBalancesMutation.isPending) return;
    try {
      const result = await refreshBalancesMutation.mutateAsync({});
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
  const refreshingBalanceIdsRef = React.useRef<Set<string>>(new Set());

  const effectiveRefreshingBalanceIds = React.useMemo(() => {
    if (!refreshBalancesMutation.isPending) return refreshingBalanceIds;
    const combined = new Set(refreshingBalanceIds);
    const targetedIds = refreshBalancesMutation.variables?.provider_ids;
    if (targetedIds && targetedIds.length > 0) {
      for (const id of targetedIds) {
        combined.add(id);
      }
    } else if (refreshBalancesMutation.variables?.provider_id) {
      combined.add(refreshBalancesMutation.variables.provider_id);
    } else {
      for (const id of balancesByConnectionId.keys()) {
        combined.add(id);
      }
    }
    return combined;
  }, [refreshBalancesMutation.isPending, refreshBalancesMutation.variables, refreshingBalanceIds, balancesByConnectionId]);

  const handleRefreshConnectionBalance = React.useCallback(async (apiConnection: ProviderItem) => {
    if (apiConnection.disabled || refreshBalancesMutation.isPending || refreshingBalanceIdsRef.current.has(apiConnection.id)) return;
    refreshingBalanceIdsRef.current.add(apiConnection.id);
    setRefreshingBalanceIds(new Set(refreshingBalanceIdsRef.current));
    try {
      const response = await api.refreshProviderBalances({ provider_id: apiConnection.id });
      queryClient.setQueryData<ProviderBalancesResponse>(
        QUERY_KEYS.providerBalances,
        (previous) => mergeApiConnectionBalancesResponse(previous, response, { provider_id: apiConnection.id }),
      );
      const refreshed = response.providers[0];
      const failedKey = refreshed?.keys.find((key) => key.status === 'error');
      if (failedKey) {
        toast.error(formatKeyBalanceError(failedKey) || t('pro.balance_error_short'));
      } else if (response.persist_error) {
        toast.warning(t('pro.balance_persist_warning'));
      } else {
        toast.success(t('pro.balance_refreshed_one_toast', { name: apiConnection.name }));
      }
    } catch (err) {
      toast.error(describeError(err));
    } finally {
      refreshingBalanceIdsRef.current.delete(apiConnection.id);
      setRefreshingBalanceIds(new Set(refreshingBalanceIdsRef.current));
    }
  }, [queryClient, refreshBalancesMutation.isPending, t, toast]);

  const handleStoredBalanceUpdated = React.useCallback((item: ProviderBalanceItem) => {
    queryClient.setQueryData<ProviderBalancesResponse>(
      QUERY_KEYS.providerBalances,
      (previous) => mergeApiConnectionBalancesResponse(previous, { providers: [item] }, { provider_id: item.provider_id }),
    );
  }, [queryClient]);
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
            <Button variant="primary" icon={<PlusOutlined />} onClick={handleOpenCreate}>{t('pro.add_connection')}</Button>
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
            <Button variant="primary" icon={<PlusOutlined />} onClick={handleOpenCreate}>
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
              filters.family !== 'all' && (familyDisplayNames[filters.family] ?? filters.family),
              apiConnectionOrder.sort !== 'custom' && t(SORT_LABELS[apiConnectionOrder.sort]),
            ]}
          >
            <Select
              className={styles['api-connection-family-filter']}
              value={filters.family}
              aria-label={t('pro.family_filter')}
              popupMatchSelectWidth={false}
              onChange={(family: string) => updateFilters({ family })}
              options={[
                { value: 'all', label: t('pro.family_all') },
                ...familyOptions.map((family) => ({
                  value: family,
                  label: (
                    <span className={styles['family-option']}>
                      <span>{familyDisplayNames[family] ?? family}</span>
                      <Count>{overview.familyCounts[family] ?? 0}</Count>
                    </span>
                  ),
                })),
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
            {isFiltered && (
              <Button variant="link" size="sm" onClick={() => setFilters(DEFAULT_API_CONNECTION_FILTERS)}>
                {t('pro.clear_filters')}
              </Button>
            )}
          </FilterDisclosure>
          {/* The window's totals over every configured connection, whatever the filters show: the
              line answers "how busy is the gateway's apiConnection pool", not "how busy is this view". */}
          <div className={styles['window-summary']} data-testid="api-connection-window-summary">
            <span className={styles['window-label']}>{t('pro.window_24h')}</span>
            {windowTotals ? (
              <>
                <span>{t('pro.traffic_requests', { n: windowTotals.total.toLocaleString() })}</span>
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
        refreshingBalanceIds={effectiveRefreshingBalanceIds}
        onRefreshBalance={(apiConnection) => void handleRefreshConnectionBalance(apiConnection)}
        providerIcons={providerIcons}
        pluginLogos={pluginLogos}
        toggleApiConnectionStatus={toggleApiConnectionStatus}
        busyApiConnectionIds={busyApiConnectionIds}
        deleteApiConnectionMutation={deleteApiConnectionMutation}
        handleOpenEdit={(apiConnection) => {
          if (isApiConnectionDrawerOpen || iconPickerOpen) return;
          handleOpenEdit(apiConnection);
        }}
        setIconPickerOpen={(open) => {
          if (open && (isApiConnectionDrawerOpen || iconPickerOpen)) return;
          setIconPickerOpen(open);
        }}
        setTargetApiConnectionForIcon={(apiConnection) => {
          if (apiConnection && (isApiConnectionDrawerOpen || iconPickerOpen)) return;
          setTargetApiConnectionForIcon(apiConnection);
        }}
        onRename={renameApiConnection}
        onMove={apiConnectionOrder.loaded ? apiConnectionOrder.move : undefined}
      />

      <DeferredMount isActive={isApiConnectionDrawerOpen}>
        <ApiConnectionEditorDrawer
          familyDisplayNames={familyDisplayNames}
          storedBalance={editingApiConnection ? balancesByConnectionId.get(editingApiConnection.id) : undefined}
          onStoredBalanceUpdated={handleStoredBalanceUpdated}
          createApiConnectionMutation={createApiConnectionMutation}
          updateApiConnectionMutation={updateApiConnectionMutation}
          isApiConnectionDrawerOpen={isApiConnectionDrawerOpen}
          editingApiConnection={editingApiConnection}
          formFamily={formFamily}
          setFormFamily={setFormFamily}
          formName={formName}
          setFormName={setFormName}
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
