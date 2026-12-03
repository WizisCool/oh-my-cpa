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
import { useProviderIconOverrides } from '../components/providers/useProviderIconOverrides';
import { usePluginOAuthLogos } from '../hooks/usePluginOAuthLogos';
import { useIsPhoneViewport } from '../hooks/useIsPhoneViewport';
import { useTimeZone } from '../utils/TimeZoneProvider';
import { trafficGrid as resolveTrafficGrid } from '../components/dashboard/dashboardProvidersLogic';
import { useProviderList } from '../components/providers/useProviderList';
import { useProviderManagement } from '../components/providers/useProviderManagement';

import { ProviderTable } from '../components/providers/ProviderTable';
import { useProviderOrder } from '../components/providers/useProviderOrder';
import styles from './ProvidersPage.module.css';
import {
  DEFAULT_PROVIDER_FILTERS,
  needsAttention,
  providerTrafficById,
  summarizeProviders,
  totalProviderTraffic,
  type ProviderListFilters,
  type ProviderSortKey,
  type ProviderStatusFilter,
} from '../components/providers/providerOverview';
import { api, describeError } from '../api/client';
import { DEFAULT_SWR_STALE_TIME_MS, QUERY_KEYS } from '../api/queryKeys';
import { isDemoMode } from '../types/demoMode';
import type {
  ProviderBalanceItem,
  ProviderBalancesResponse,
  ProviderItem,
  RefreshProviderBalancesPayload,
} from '../types/providers';
import { formatKeyBalanceError, mergeProviderBalancesResponse, summarizeBalanceRefresh } from '../components/providers/providerBalances';
import { LoadFailure, useToast } from '../components/feedback';
import { SearchInput } from '../components/common/SearchInput';
import { Toolbar } from '../components/common/Toolbar';
import { Count } from '../components/common/Count';
import { SummaryStrip } from '../components/common/SummaryStrip';

const ProviderEditorDrawer = React.lazy(createRouteLoader(() =>
  import('../components/providers/ProviderEditorDrawer').then(module => ({ default: module.ProviderEditorDrawer }))));
const IconPickerModal = React.lazy(createRouteLoader(() =>
  import('../components/IconPickerModal').then(module => ({ default: module.IconPickerModal }))));

/**
 * The window the list's traffic column counts. It is the key list's window too, so the two pages
 * that report traffic per row agree on what "recent" means.
 */

const TRAFFIC_WINDOW_QUERY = 'preset=24h';

const STATUS_TILES: readonly { key: ProviderStatusFilter; tone: StatusTone; labelKey: MessageKey }[] = [
  { key: 'all', tone: 'neutral', labelKey: 'pro.stat_all' },
  { key: 'active', tone: 'success', labelKey: 'pro.status_active' },
  // Switching a provider off is the operator's choice, not a fault: the tile counts it without a verdict.
  { key: 'disabled', tone: 'neutral', labelKey: 'pro.status_disabled' },
  { key: 'attention', tone: 'danger', labelKey: 'pro.stat_attention' },
];

const SORT_LABELS: Record<ProviderSortKey, MessageKey> = {
  custom: 'omc.sort_custom',
  'priority-desc': 'af.sort_priority',
};

export const ProvidersPage: React.FC = () => {
  const t = useT();
  const isPhone = useIsPhoneViewport();
  const timeZone = useTimeZone();
  const toast = useToast();
  const queryClient = useQueryClient();

  const { providerIcons, writeProviderIcon, shiftCachedProviderIcons } = useProviderIconOverrides();
  // A plugin-registered provider's own logo outranks everything the console stores
  // for it, because the plugin owns that provider's identity.
  const pluginLogos = usePluginOAuthLogos();
  const {
    providers,
    providersLoading,
    providersError,
    providersErr,
    refetchProviders,
    settleProviderRow,
  } = useProviderList();
  const {
    createProviderMutation,
    deleteProviderMutation,
    updateProviderMutation,
    toggleProviderStatus,
    busyProviderIds,
    testingKeyIds,
    isTestingAllKeys,
    providerDrawerOpen,
    editingProvider,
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
    targetProviderForIcon,
    setTargetProviderForIcon,
    renameProvider,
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
    handleCloseProviderDrawer,
    handleOpenCreate,
    handleOpenEdit,
    handleSaveProvider,
    setFormIcon,
    setIsPullingModels,
  } = useProviderManagement({
    toast,
    t,
    providerIcons,
    writeProviderIcon,
    shiftCachedProviderIcons,
    settleProviderRow,
  });

  // A drill-down link names the provider it wants opened. The effect resolves it
  // against the loaded list rather than reopening on every render, so a closed
  // drawer stays closed while the same link is still in the address bar.
  const [searchParams] = useSearchParams();
  const targetProviderParam = searchParams.get('provider');
  const handledTargetRef = useRef<string | null>(null);

  React.useEffect(() => {
    if (!targetProviderParam || providersLoading || providers.length === 0) return;
    if (handledTargetRef.current === targetProviderParam) return;
    handledTargetRef.current = targetProviderParam;
    const norm = targetProviderParam.toLowerCase().trim();
    const matched = providers.find(
      (p) =>
        p.id.toLowerCase() === norm ||
        p.name?.toLowerCase() === norm ||
        p.upstream_name?.toLowerCase() === norm ||
        p.family?.toLowerCase() === norm
    );
    if (matched) {
      handleOpenEdit(matched);
    }
  }, [targetProviderParam, providersLoading, providers]);

  // Family labels and the picker's options both come from the family registry, so a
  // family the console manages cannot appear in one and not the other.
  const familyDisplayNames: Record<string, string> = Object.fromEntries(
    PROVIDER_FAMILIES.map((family) => [family.id, t(family.labelKey)]),
  );

  // The window's traffic per provider. It is the dashboard's own read, so a request is credited
  // to the same row here as in the dashboard's provider panel. A partial answer is withheld
  // rather than shown: a provider missing from it would read as having served nothing.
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
        (previous) => mergeProviderBalancesResponse(previous, data, variables),
      );
    },
  });

  const autoFetchedBalanceKeysRef = React.useRef<Set<string>>(new Set());
  React.useEffect(() => {
    if (isDemoMode() || refreshBalancesMutation.isPending) return;
    const items = balancesQuery.data?.providers;
    if (!items || items.length === 0) return;
    const missingProviderIds: string[] = [];
    const signatures: string[] = [];
    for (const item of items) {
      const unfetched = item.keys.filter((key) => key.status === 'unfetched');
      if (unfetched.length === 0) continue;
      const sig = `${item.provider_id}:${unfetched.map((key) => `${key.key_index}:${key.key_mask}`).join(',')}`;
      if (autoFetchedBalanceKeysRef.current.has(sig)) continue;
      missingProviderIds.push(item.provider_id);
      signatures.push(sig);
    }
    if (missingProviderIds.length === 0) return;
    for (const sig of signatures) autoFetchedBalanceKeysRef.current.add(sig);
    refreshBalancesMutation.mutate({ provider_ids: missingProviderIds });
  }, [balancesQuery.data, refreshBalancesMutation]);

  const balancesByProviderId = React.useMemo(() => {
    const map = new Map<string, ProviderBalanceItem>();
    for (const item of balancesQuery.data?.providers ?? []) {
      map.set(item.provider_id, item);
    }
    return map;
  }, [balancesQuery.data]);

  // A provider has a balance to refresh once the server can read it: DeepSeek always, OpenRouter
  // once its management key is stored.
  const hasBalanceProviders = balancesByProviderId.size > 0;

  const handleRefreshAllBalances = async () => {
    if (refreshBalancesMutation.isPending) return;
    try {
      const result = await refreshBalancesMutation.mutateAsync({});
      const outcome = summarizeBalanceRefresh(result);
      if (outcome.failed > 0 && outcome.failed === outcome.total) {
        toast.error((outcome.firstError && formatKeyBalanceError(outcome.firstError)) || t('pro.balance_error_short'));
      } else if (outcome.failed > 0) {
        toast.warning(t('pro.balance_refresh_partial', { failed: outcome.failed, count: outcome.total }));
      } else if (result.persist_error) {
        toast.warning(t('pro.balance_persist_warning'));
      } else {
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
      for (const id of balancesByProviderId.keys()) {
        combined.add(id);
      }
    }
    return combined;
  }, [refreshBalancesMutation.isPending, refreshBalancesMutation.variables, refreshingBalanceIds, balancesByProviderId]);

  const handleRefreshSingleProviderBalance = React.useCallback(async (provider: ProviderItem) => {
    if (refreshBalancesMutation.isPending || refreshingBalanceIdsRef.current.has(provider.id)) return;
    refreshingBalanceIdsRef.current.add(provider.id);
    setRefreshingBalanceIds(new Set(refreshingBalanceIdsRef.current));
    try {
      const response = await api.refreshProviderBalances({ provider_id: provider.id });
      queryClient.setQueryData<ProviderBalancesResponse>(
        QUERY_KEYS.providerBalances,
        (previous) => mergeProviderBalancesResponse(previous, response, { provider_id: provider.id }),
      );
      const refreshed = response.providers[0];
      const failedKey = refreshed?.keys.find((key) => key.status === 'error');
      if (failedKey) {
        toast.error(formatKeyBalanceError(failedKey) || t('pro.balance_error_short'));
      } else if (response.persist_error) {
        toast.warning(t('pro.balance_persist_warning'));
      } else {
        toast.success(t('pro.balance_refreshed_one_toast', { name: provider.name }));
      }
    } catch (err) {
      toast.error(describeError(err));
    } finally {
      refreshingBalanceIdsRef.current.delete(provider.id);
      setRefreshingBalanceIds(new Set(refreshingBalanceIdsRef.current));
    }
  }, [queryClient, refreshBalancesMutation.isPending, t, toast]);

  const handleStoredBalanceUpdated = React.useCallback((item: ProviderBalanceItem) => {
    queryClient.setQueryData<ProviderBalancesResponse>(
      QUERY_KEYS.providerBalances,
      (previous) => mergeProviderBalancesResponse(previous, { providers: [item] }, { provider_id: item.provider_id }),
    );
  }, [queryClient]);
  // Read defensively: the traffic column is an addition to the list, so a malformed answer must
  // leave the column unknown rather than take the page down with it.
  const windowProviders = Array.isArray(trafficQuery.data?.providers) && !trafficQuery.data.partial_errors?.length
    ? trafficQuery.data.providers
    : undefined;
  const windowCredentials = trafficQuery.data?.credentials;
  const traffic = React.useMemo(
    () => providerTrafficById(providers, windowProviders, Array.isArray(windowCredentials) ? windowCredentials : []),
    [providers, windowProviders, windowCredentials],
  );
  const windowTotals = React.useMemo(() => totalProviderTraffic(providers, traffic), [providers, traffic]);
  // The grid the window was answered on, shared by every row's strip; its labels are resolved once
  // rather than per row or per hint. A phone lists cards without a strip, so it skips the grid.
  const fromMs = trafficQuery.data?.window?.from ?? 0;
  const toMs = trafficQuery.data?.window?.to ?? 0;
  const bucketMs = trafficQuery.data?.bucket_ms ?? 0;
  const trafficGrid = React.useMemo(
    () => (traffic && !isPhone ? resolveTrafficGrid(fromMs, toMs, bucketMs, timeZone) : undefined),
    [traffic, isPhone, fromMs, toMs, bucketMs, timeZone],
  );

  const [filters, setFilters] = React.useState<ProviderListFilters>(DEFAULT_PROVIDER_FILTERS);
  const updateFilters = (patch: Partial<ProviderListFilters>) => setFilters((previous) => ({ ...previous, ...patch }));
  const isFiltered = filters.status !== 'all' || filters.family !== 'all' || filters.search.trim() !== '';

  // The same reading of "is this provider on?" the row's switch and label use, so a tile never
  // counts a row as enabled while the row itself shows the operator's newer intent.
  const providerOrder = useProviderOrder(providers);
  const overview = summarizeProviders(
    providerOrder.ordered,
    filters,
    (provider) => !provider.disabled,
    traffic,
  );
  const hasList = !providersLoading && !(providersError && providers.length === 0);

  const totalProviders = providers.length;
  const isProviderEnabled = (p: typeof providers[number]) => !p.disabled;
  const activeCount = providers.filter((p) => isProviderEnabled(p)).length;
  const attentionCount = providers.filter((p) => {
    const enabled = isProviderEnabled(p);
    return needsAttention(p, enabled, traffic?.get(p.id));
  }).length;
  const disabledCount = providers.filter((p) => !isProviderEnabled(p)).length;

  const summary = (hasList && totalProviders > 0) || providersLoading ? (
    <SummaryStrip>
      <SummaryStrip.Total>
        {t('af.meta_total', { n: providersLoading ? '—' : totalProviders })}
      </SummaryStrip.Total>
      <SummaryStrip.Divider />
      <SummaryStrip.Item tone="healthy">
        {t('af.meta_active', { n: providersLoading ? '—' : activeCount })}
      </SummaryStrip.Item>
      {(!providersLoading && attentionCount > 0) && (
        <>
          <SummaryStrip.Divider />
          <SummaryStrip.Item tone="attention">
            {t('omc.quota_filter_attention')} {attentionCount}
          </SummaryStrip.Item>
        </>
      )}
      {(!providersLoading && disabledCount > 0) && (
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
    <div className="terminal-page terminal-page-stack providers-page">
      <PageHeader
        title={t('pro.title')}
        mobileActions={(
          <>
            {hasBalanceProviders && (
              <RefreshButton
                label={t('pro.refresh_balances')}
                isRefreshing={refreshBalancesMutation.isPending}
                onRefresh={() => void handleRefreshAllBalances()}
              />
            )}
            <Button variant="primary" icon={<PlusOutlined />} onClick={handleOpenCreate}>{t('pro.add_provider')}</Button>
          </>
        )}
        actions={(
          <>
            {hasBalanceProviders && (
              <RefreshButton
                label={t('pro.refresh_balances')}
                isRefreshing={refreshBalancesMutation.isPending}
                onRefresh={() => void handleRefreshAllBalances()}
              />
            )}
            {/* Creating a provider writes the gateway's configuration, which the demonstration
                refuses; the drawer still opens so the form can be read. */}
            <Button variant="primary" icon={<PlusOutlined />} onClick={handleOpenCreate}>
              {t('pro.add_provider')}
            </Button>
          </>
        )}
      >
        {/* On a phone the status filter below states the same counts, one line further down. */}
        {!isPhone && summary}
      </PageHeader>

      {providersError && (
        <LoadFailure title={t('common.load_failed_title')} error={providersErr} onRetry={() => void refetchProviders()} />
      )}

      <section className={styles['provider-overview']}>
        <StatTiles
          ariaLabel={t('pro.status_filter')}
          testId="provider-stats"
          tileTestIdPrefix="provider-stat"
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
            className={styles['provider-search']}
            label={t('pro.search_placeholder')}
            value={filters.search}
            onChange={(text) => updateFilters({ search: text })}
          />
          <FilterDisclosure
            activeLabel={[
              filters.family !== 'all' && (familyDisplayNames[filters.family] ?? filters.family),
              providerOrder.sort !== 'custom' && t(SORT_LABELS[providerOrder.sort]),
            ]}
          >
            <Select
              className={styles['provider-family-filter']}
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
            <Select<ProviderSortKey>
              className={styles['provider-sort']}
              value={providerOrder.sort}
              aria-label={t('af.sort_label')}
              disabled={!providerOrder.isSortReady}
              popupMatchSelectWidth={false}
              onChange={(sort) => void providerOrder.setSort(sort)}
              options={(Object.keys(SORT_LABELS) as ProviderSortKey[]).map((sort) => ({ value: sort, label: t(SORT_LABELS[sort]) }))}
              data-testid="provider-sort"
            />
            {isFiltered && (
              <Button variant="link" size="sm" onClick={() => setFilters(DEFAULT_PROVIDER_FILTERS)}>
                {t('pro.clear_filters')}
              </Button>
            )}
          </FilterDisclosure>
          {/* The window's totals over every configured provider, whatever the filters show: the
              line answers "how busy is the gateway's provider pool", not "how busy is this view". */}
          <div className={styles['window-summary']} data-testid="provider-window-summary">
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

      <ProviderTable
        providers={overview.visible}
        providersLoading={providersLoading}
        isBlocked={providersError && providers.length === 0}
        emptyText={providers.length > 0 ? t('pro.providers_filter_empty') : t('pro.providers_empty')}
        traffic={traffic}
        trafficGrid={trafficGrid}
        balancesByProviderId={balancesByProviderId}
        refreshingBalanceIds={effectiveRefreshingBalanceIds}
        onRefreshBalance={(provider) => void handleRefreshSingleProviderBalance(provider)}
        providerIcons={providerIcons}
        pluginLogos={pluginLogos}
        toggleProviderStatus={toggleProviderStatus}
        busyProviderIds={busyProviderIds}
        deleteProviderMutation={deleteProviderMutation}
        handleOpenEdit={(provider) => {
          if (providerDrawerOpen || iconPickerOpen) return;
          handleOpenEdit(provider);
        }}
        setIconPickerOpen={(open) => {
          if (open && (providerDrawerOpen || iconPickerOpen)) return;
          setIconPickerOpen(open);
        }}
        setTargetProviderForIcon={(provider) => {
          if (provider && (providerDrawerOpen || iconPickerOpen)) return;
          setTargetProviderForIcon(provider);
        }}
        onRename={renameProvider}
        onMove={providerOrder.loaded ? providerOrder.move : undefined}
      />

      {/* Provider Rich Drawer */}
      <DeferredMount isActive={providerDrawerOpen}>
        <ProviderEditorDrawer
          familyDisplayNames={familyDisplayNames}
          storedBalance={editingProvider ? balancesByProviderId.get(editingProvider.id) : undefined}
          onStoredBalanceUpdated={handleStoredBalanceUpdated}
          createProviderMutation={createProviderMutation}
          updateProviderMutation={updateProviderMutation}
          providerDrawerOpen={providerDrawerOpen}
          editingProvider={editingProvider}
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
          setTargetProviderForIcon={setTargetProviderForIcon}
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
          handleCloseProviderDrawer={handleCloseProviderDrawer}
          handleSaveProvider={handleSaveProvider}
        />
      </DeferredMount>

      {/* LobeHub Icon Picker Modal */}
      <DeferredMount isActive={iconPickerOpen}>
        <IconPickerModal
          open={iconPickerOpen}
          currentIcon={
            targetProviderForIcon
              ? resolveProviderPickerIcon(targetProviderForIcon, { providerIcons, pluginLogos })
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
            setTargetProviderForIcon(null);
          }}
        />
      </DeferredMount>
    </div>
  );
};
