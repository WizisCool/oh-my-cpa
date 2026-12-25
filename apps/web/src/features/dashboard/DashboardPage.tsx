import { useDisplayCurrency } from '../../shared/types/CurrencyDisplayContext';
import { currencyReadout, formatCurrency } from '../../shared/types/currencyDisplay';
import { ActionMenu } from '../../shared/components/common/ActionMenu';
import { DeferredPanel } from '../../shared/components/common/DeferredPanel';
import { useTimeZone } from '../../shared/utils/TimeZoneProvider';
import React from 'react';
import { useNavigate } from 'react-router-dom';
import { Select } from '@/shared/components/ui/select';
import { Button } from '@/shared/components/ui/button';
import { AppstoreOutlined, ArrowDownOutlined, ArrowUpOutlined, HistoryOutlined, KeyOutlined, QuestionCircleOutlined, ReceiptOutlined, RightOutlined, SwapOutlined, TrophyOutlined } from '../../shared/components/icons';
import { calendarPresetLabel } from '../../shared/components/common/timeRange/presetGroups';
import { changeTrend, formatChange, formatCountBaseline } from '../../shared/types/insightsFormat';
import { useComparisonTip } from '../../shared/hooks/useCompareWindowLabel';
import { tipCard } from '../../shared/components/common/tipCard';
import { PageHeader } from '../../shared/components/common/PageHeader';
import { useQueryClient } from '@tanstack/react-query';
import dayjs from '../../shared/utils/time';
import { registerTestResetter } from '../../shared/utils/testReset';
import { api, ApiError } from '../../shared/api/client';
import { DEFAULT_SWR_STALE_TIME_MS } from '../../shared/api/queryKeys';
import { useT } from '../../shared/i18n';
import { PRICING_QUERY_KEYS } from '../pricing/components/pricingQueries';
import { usePreference } from '../../shared/hooks/usePreference';
import { useLocalPreference } from '../../shared/hooks/useLocalPreference';
import { useLiveRevision } from '../../shared/hooks/useLiveRevision';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { type ChartTone } from '../../shared/charts/chartTheme';
import { DashboardTrendChart } from '../../shared/charts/DashboardTrendChart';
import { maskKeyText } from '../../shared/utils/maskKey';
import { formatCacheRate, resolveCacheRateReadout } from '../../shared/theme/cacheScale';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import {
  formatTokenRate,
  formatTokens as formatTokensStyled,
  formatTokensFull,
  resolveCountFlowReadout,
  resolveTokenFlowReadout,
  resolveTokenRateFlowReadout,
} from '../../shared/types/tokenDisplay';
import { successRateTone } from '../../shared/types/usageEventMetrics';
import { TimeRangeControl } from './components/TimeRangeControl';
import { RollingNumber, RollingNumberGroup } from '../../shared/components/common/RollingNumber';
import { TokenHeatmap, TOKEN_HEATMAP_QUERY_KEY } from './components/TokenHeatmap';
import { RoutingPanel } from './components/routing/RoutingPanel';
import { RoutingPanelPlaceholder } from './components/routing/RoutingMapSkeleton';
import {
  CredentialQuota,
  CREDENTIAL_FILES_QUERY_KEY,
  CREDENTIAL_QUOTA_QUERY_KEY,
} from './components/CredentialQuota';
import { ModelTrendPanel, ModelUsagePanel, ModelPanelsProvider, DASHBOARD_MODELS_QUERY_KEY } from './components/ModelUsagePanels';
import { DashboardBoard, preloadDashboardBoardEditor } from './components/DashboardBoard';
import {
  CredentialQuotaPlaceholder,
  DashboardKpiTilePlaceholder,
  HeatmapPlaceholder,
  ModelTrendPlaceholder,
  ModelUsagePlaceholder,
  ProvidersPlaceholder,
} from './components/DashboardSkeleton';
import { DashboardProviders } from './components/DashboardProviders';
import { isCalendarPreset } from '../../shared/types/calendarPresets';
import {
  dashboardTailSwr,
  dashboardWindowSwr,
  managementOverviewSwr,
} from './components/dashboardQueries';
import { defineSwrQuery, invalidateSwrScopes, useSwrQuery } from '../../shared/performance/swrContract';
import { preloadRegisteredRoute, useIsRouteActive, useIsRoutePollingActive, useTransitionNavigate } from '../../shared/performance/routeContract';
import {
  applyTail,
  DASHBOARD_COMPARISON_PREFERENCE,
  DASHBOARD_RANGE_PREFERENCE,
  DEFAULT_DASHBOARD_COMPARISON,
  dashboardMetricComparison,
  dashboardRangeParams,
  DEFAULT_DASHBOARD_RANGE,
  isOpenCalendarPreset,
  isSlidingRange,
  previousCalendarPreset,
  requestListWindowParams,
  livePollInterval,
  parseDashboardComparisonPreference,
  parseDashboardRange,
  resolveCostCaption,
  type DashboardMetricDelta,
  type DashboardRange,
  type DashboardWindow,
  type DashboardResponse,
  type DashboardSeriesPoint,
} from '../../shared/types/dashboard';
import {
  DASHBOARD_LAYOUT_PREFERENCE,
  DEFAULT_DASHBOARD_LAYOUT,
  parseDashboardLayout,
  sameDashboardLayout,
  type DashboardLayout,
  type DashboardWidgetId,
} from '../../shared/types/dashboardLayout';
import { LoadFailure, Notice, useToast } from '../../shared/components/feedback';
import { EmptyState } from '../../shared/components/common/EmptyState';
import { Panel } from '../../shared/components/common/Panel';
import { LoadingRegion } from '../../shared/components/common/Placeholder';
import { ToolButton } from '../../shared/components/common/ToolButton';
import './components/dashboard.css';
import { Tooltip } from '../../shared/components/common/Tooltip';

const PLAIN_NUMBER_FORMAT = new Intl.NumberFormat('en');

function formatCount(value: number | null | undefined): string {
  if (value === null || value === undefined) return '—';
  return PLAIN_NUMBER_FORMAT.format(value);
}

function formatRate(value: number | null | undefined): string {
  if (value === null || value === undefined) return '—';
  return `${value.toFixed(2)}%`;
}

function pickRequests(point: DashboardSeriesPoint): number { return point.v ?? 0; }
function pickTokens(point: DashboardSeriesPoint): number { return point.tokens ?? 0; }
function pickCacheRate(point: DashboardSeriesPoint): number | null { return point.cache_rate ?? null; }
// Cache rate sits in a narrow band, so its sparkline fits that band; a token-heavy bucket counts
// for more than a stray request, and 10 points is the least it zooms to.
const CACHE_RATE_FIT = { minSpan: 10, floor: 0, ceiling: 100, weight: (point: DashboardSeriesPoint) => point.tokens ?? 0 };
/** The receipt reads the Insights cube and embeds fonts to export; none of it is paid for until it is opened. */
const loadReceiptShowcase = () => import('./components/receipt/ReceiptShowcase');
const preloadReceiptShowcase = () => void loadReceiptShowcase();
const ReceiptShowcase = React.lazy(loadReceiptShowcase);

function pickCost(point: DashboardSeriesPoint): number { return (point.cost_nanos ?? 0) / 1_000_000_000; }
function formatTrendTime(timeMs: number): string { return dayjs(timeMs).format('MM-DD HH:mm'); }

const Pip: React.FC<{ tone: ChartTone }> = ({ tone }) => (
  <i className={`legend-dot ${tone}`} />
);

function rateTone(successRate: number | null | undefined): ChartTone {
  return successRateTone(successRate);
}

const KpiDelta: React.FC<{
  delta: DashboardMetricDelta | null;
  formatPrevious: (value: number) => string;
  testId?: string;
}> = ({ delta, formatPrevious, testId }) => {
  const t = useT();
  const comparisonTip = useComparisonTip();
  if (!delta) return null;
  const { comparison, previousValue, window: compareWindow } = delta;
  const changeText = comparison.kind === 'change' ? formatChange(comparison.change) : null;
  const hasChange = comparison.kind === 'new' || changeText !== null;
  if (!hasChange) return null;
  const previousText = previousValue !== null ? formatPrevious(previousValue) : null;
  const card = comparisonTip({ comparison, compare: compareWindow, previous: previousText });
  return (
    <span
      className="tile-delta tile-delta-has-change"
      data-trend={changeTrend(comparison)}
      {...tipCard(card)}
      tabIndex={card ? 0 : undefined}
      data-testid={testId}
    >
      {comparison.kind === 'new' ? (
        <span className="tile-delta-none">{t('insights.change_new')}</span>
      ) : comparison.kind === 'change' && changeText !== null ? (
        <>
          {comparison.change > 0 && <ArrowUpOutlined aria-hidden="true" />}
          {comparison.change < 0 && <ArrowDownOutlined aria-hidden="true" />}
          {comparison.change === 0 ? (
            <span className="glyph-label">{changeText}</span>
          ) : (
            <>
              <span className="glyph-label" aria-hidden="true">{changeText.replace(/^[+−]/, '')}</span>
              <span className="sr-only">{changeText}</span>
            </>
          )}
          {comparison.isNoise && <span className="sr-only"> {t('insights.change_noise')}</span>}
        </>
      ) : null}
      {previousText && <span className="sr-only">, {t('insights.change_was', { value: previousText })}</span>}
    </span>
  );
};

let rememberedDashboardApiKey: string | undefined;

registerTestResetter(() => {
  rememberedDashboardApiKey = undefined;
});

const dashboardPricingAttentionSwr = defineSwrQuery({
  scope: 'pricing-attention',
  tags: ['pricing'],
  staleTime: DEFAULT_SWR_STALE_TIME_MS,
  silent: true,
  key: (_params: void) => PRICING_QUERY_KEYS.attention,
  fetcher: () => api.getPricingAttention(),
});

const dashboardClientKeysSwr = defineSwrQuery({
  scope: 'management-client-keys',
  staleTime: 60_000,
  silent: true,
  key: (_params: void) => ['management-client-keys'] as const,
  fetcher: () => api.getClientAPIKeys(),
});

export const DashboardPage: React.FC = () => {
  useTimeZone();
  const t = useT();
  const isPhone = useIsPhoneViewport();
  const isRouteActive = useIsRouteActive();
  const isPollingActive = useIsRoutePollingActive();
  const rawNavigate = useNavigate();
  const { navigateTo } = useTransitionNavigate(rawNavigate);
  const queryClient = useQueryClient();

  const { data: pricingAttention } = useSwrQuery(dashboardPricingAttentionSwr, undefined);
  const unpricedModels = pricingAttention?.unpriced?.length ?? 0;
  const { style: tokenStyle } = useTokenDisplayStyle();
  const { currency } = useDisplayCurrency();
  const formatTrendCost = React.useCallback((value: number) => formatCurrency(value, currency), [currency]);

  const { value: range, ready: rangeReady, loaded: isRangeStored, set: applyRange } = useLocalPreference<DashboardRange>(
    DASHBOARD_RANGE_PREFERENCE,
    DEFAULT_DASHBOARD_RANGE,
    parseDashboardRange,
  );
  const { value: showComparisonBadge, loaded: isComparisonStored, set: setShowComparisonBadge } = useLocalPreference<boolean>(
    DASHBOARD_COMPARISON_PREFERENCE,
    DEFAULT_DASHBOARD_COMPARISON,
    parseDashboardComparisonPreference,
  );

  const toast = useToast();
  const layoutPreference = usePreference<DashboardLayout>(
    DASHBOARD_LAYOUT_PREFERENCE,
    DEFAULT_DASHBOARD_LAYOUT,
    parseDashboardLayout,
  );
  const [layoutDraft, setLayoutDraft] = React.useState<DashboardLayout | null>(null);
  const isArranging = layoutDraft !== null;
  const layout = layoutDraft ?? layoutPreference.value;
  const hasCostHidden = layout.some((item) => item.id === 'cost' && item.hidden);
  const saveLayout = React.useCallback(async () => {
    const draft = layoutDraft;
    setLayoutDraft(null);
    if (!draft || sameDashboardLayout(draft, layoutPreference.value)) return;
    const { ok } = await layoutPreference.set(draft);
    if (ok) toast.success(t('dash.layout.saved'));
  }, [layoutDraft, layoutPreference, toast, t]);

  const [selectedApiKeyCandidate, setSelectedApiKeyState] = React.useState<string | undefined>(() => rememberedDashboardApiKey);
  const setSelectedApiKey = React.useCallback((next: string | undefined) => {
    rememberedDashboardApiKey = next;
    setSelectedApiKeyState(next);
  }, []);
  const [isReceiptOpen, setIsReceiptOpen] = React.useState(false);
  const openReceipt = React.useCallback(() => setIsReceiptOpen(true), []);

  // When Dashboard is parked off-screen, close unsaved arrangement drafts and transient modals
  // so returning to Dashboard always reveals the clean live board.
  React.useEffect(() => {
    if (isRouteActive) return;
    setIsReceiptOpen((open) => (open ? false : open));
    setLayoutDraft((draft) => (draft !== null ? null : draft));
  }, [isRouteActive]);

  const keysQuery = useSwrQuery(dashboardClientKeysSwr, undefined);

  const clientKeyOptions = React.useMemo(() => {
    return (keysQuery.data?.keys ?? [])
      .filter((k) => Boolean(k.usage_fingerprint))
      .map((k) => ({
        label: k.alias ? `${k.alias} (${maskKeyText(k.key)})` : maskKeyText(k.key),
        value: k.usage_fingerprint as string,
        // A phone's closed filter has room for a few glyphs: the alias, or the mask's tail - the end
        // of a key is what tells two `sk-cpa-` keys apart; the open list keeps the full label.
        short: k.alias || `••${maskKeyText(k.key).slice(-4)}`,
      }));
  }, [keysQuery.data]);

  // Apply a remembered key filter only while the selector options can actually display and clear it.
  const selectedApiKey = React.useMemo(() => {
    if (!selectedApiKeyCandidate) return undefined;
    return clientKeyOptions.some((option) => option.value === selectedApiKeyCandidate)
      ? selectedApiKeyCandidate
      : undefined;
  }, [selectedApiKeyCandidate, clientKeyOptions]);

  React.useEffect(() => {
    if (!keysQuery.isSuccess || !selectedApiKeyCandidate) return;
    if (!clientKeyOptions.some((option) => option.value === selectedApiKeyCandidate)) {
      setSelectedApiKey(undefined);
    }
  }, [keysQuery.isSuccess, selectedApiKeyCandidate, clientKeyOptions, setSelectedApiKey]);

  const rangeParams = dashboardRangeParams(range);
  const query = React.useMemo(() => {
    if (!selectedApiKey) return rangeParams;
    const separator = rangeParams ? `${rangeParams}&` : '';
    return `${separator}api_key=${encodeURIComponent(selectedApiKey)}`;
  }, [rangeParams, selectedApiKey]);

  // The drill-down reads the window the server last resolved, without re-creating the handler
  // on every live tail.
  const latestWindowRef = React.useRef<DashboardWindow | undefined>(undefined);
  const handleDrillDown = React.useCallback(() => {
    const search = requestListWindowParams(range, latestWindowRef.current);
    if (selectedApiKey) {
      search.set('api_key', selectedApiKey);
    }
    navigateTo(`/usage/events?${search.toString()}`);
  }, [range, selectedApiKey, navigateTo]);

  const sliding = isSlidingRange(range);

  const { data: full, isPlaceholderData, isError, error, refetch } = useSwrQuery(
    dashboardWindowSwr,
    query,
    {
      enabled: rangeReady,
      refetchInterval: false,
      // A closed calendar unit is still the server's to move: yesterday is another day once
      // midnight passes, so it is read again on return like a sliding window.
      refetchOnWindowFocus: sliding || isCalendarPreset(range.preset),
    },
  );

  const tailEnabled = isPollingActive && rangeReady && sliding && Boolean(full) && !isPlaceholderData;
  const tailBusyRef = React.useRef(false);
  const { revision: tailRevision, notifySettled: notifyTailSettled } = useLiveRevision({
    isEnabled: tailEnabled,
    fallbackPollMs: (full && livePollInterval(full.window.bucket_ms)) || 15_000,
    isBusyRef: tailBusyRef,
  });

  // SSE pushes new usage immediately via useLiveRevision; keep a slower
  // bucket-aligned clock tick so quiet sliding windows still age out expired
  // requests at the left boundary without duplicating high-frequency polling.
  const slidingWindowTickMs =
    full && Number.isFinite(full.window.bucket_ms) && full.window.bucket_ms > 0
      ? Math.min(Math.max(full.window.bucket_ms, 60_000), 120_000)
      : false;

  const tailQuery = useSwrQuery(dashboardTailSwr, query, {
    enabled: tailEnabled,
    refetchInterval: slidingWindowTickMs,
    refetchOnWindowFocus: false,
  });

  const refetchTail = tailQuery.refetch;
  const lastTailRevisionRef = React.useRef(tailRevision);
  React.useEffect(() => {
    if (!tailEnabled) {
      lastTailRevisionRef.current = tailRevision;
      return;
    }
    if (tailRevision === lastTailRevisionRef.current) return;
    lastTailRevisionRef.current = tailRevision;
    void refetchTail();
  }, [tailRevision, tailEnabled, refetchTail]);

  React.useEffect(() => {
    tailBusyRef.current = tailQuery.isFetching;
    if (!tailQuery.isFetching) notifyTailSettled();
  }, [tailQuery.isFetching, notifyTailSettled]);

  const merged = React.useMemo(() => (full ? applyTail(full, tailQuery.data) : undefined), [full, tailQuery.data]);
  const data = merged?.data;
  // Written once the window commits, so a drill-down never reads one from an abandoned render.
  const committedWindow = data?.window;
  React.useLayoutEffect(() => {
    latestWindowRef.current = committedWindow;
  }, [committedWindow]);
  // A calendar day is a window only the server resolves: until it has answered for this range,
  // the request list has no bounds to open on.
  const canDrillDown = !isCalendarPreset(range.preset) || (Boolean(data) && !isPlaceholderData);

  const bucketMinutes = React.useMemo(() => {
    const ms = data?.window.bucket_ms ?? 0;
    return ms > 0 ? ms / 60_000 : 1;
  }, [data?.window.bucket_ms]);
  const pickRequestRate = React.useCallback((point: DashboardSeriesPoint) => pickRequests(point) / bucketMinutes, [bucketMinutes]);
  const pickTokenRate = React.useCallback((point: DashboardSeriesPoint) => pickTokens(point) / bucketMinutes, [bucketMinutes]);
  const formatRequests = React.useCallback((value: number) => `${formatCount(value)} ${t('dash.unit_requests')}`, [t]);
  const formatTokens = React.useCallback((value: number) => `${formatTokensStyled(value, tokenStyle)} ${t('dash.unit_tokens')}`, [t, tokenStyle]);
  const formatRequestRate = React.useCallback((value: number) => `${value.toFixed(2)} ${t('dash.unit_requests_per_min')}`, [t]);
  const formatTokenRateLabel = React.useCallback((value: number) => `${formatTokenRate(value)} ${t('dash.unit_tokens_per_min')}`, [t]);

  const overviewQuery = useSwrQuery(managementOverviewSwr, undefined, {
    refetchInterval: 30_000,
  });

  const refreshAll = React.useCallback(() => {
    void invalidateSwrScopes(queryClient, 'dashboard');
    void queryClient.invalidateQueries({ queryKey: [TOKEN_HEATMAP_QUERY_KEY] });
    void queryClient.invalidateQueries({ queryKey: [DASHBOARD_MODELS_QUERY_KEY] });
    void queryClient.invalidateQueries({ queryKey: ['dashboard-providers'] });
    void queryClient.invalidateQueries({ queryKey: [CREDENTIAL_FILES_QUERY_KEY] });
    void queryClient.invalidateQueries({ queryKey: [CREDENTIAL_QUOTA_QUERY_KEY] });
    void refetch();
  }, [queryClient, refetch]);

  const healRef = React.useRef(0);
  React.useEffect(() => {
    if (!isPollingActive || !merged?.broken) return;
    const now = Date.now();
    if (now - healRef.current < 3000) return;
    healRef.current = now;
    void refetch();
  }, [isPollingActive, merged?.broken, refetch]);

  const arrangeActions = (
    <>
      <Button onClick={() => setLayoutDraft(DEFAULT_DASHBOARD_LAYOUT)} data-testid="dashboard-layout-reset">
        {t('dash.layout.reset')}
      </Button>
      <Button onClick={() => setLayoutDraft(null)}>{t('common.cancel')}</Button>
      <Button variant="primary" onClick={() => void saveLayout()} data-testid="dashboard-layout-done">
        {t('dash.layout.done')}
      </Button>
    </>
  );

  const compareButton = (
    <ToolButton
      icon={<SwapOutlined />}
      label={t(showComparisonBadge ? 'insights.compare_off' : 'insights.compare_on')}
      variant={showComparisonBadge ? 'active' : 'secondary'}
      aria-pressed={showComparisonBadge}
      disabled={!isComparisonStored || range.preset === 'all'}
      onClick={() => void setShowComparisonBadge(!showComparisonBadge)}
      data-testid="dashboard-compare"
    />
  );

  const header = (
    <PageHeader
      title={t('nav.dashboard')}
      // A phone's head is one row that fills the width: the window, the key filter when there are
      // keys to filter by, and the menu at the edge. Two controls of different widths floated on
      // two ragged lines read as misplaced.
      mobileActions={isArranging ? arrangeActions : (
        <div className="dashboard-phone-head">
          <TimeRangeControl range={range} onChange={applyRange} isDisabled={!isRangeStored} />
          {clientKeyOptions.length > 0 && (
            <Select
              allowClear
              className="dashboard-key-filter"
              placeholder={t('dash.filter_by_key_short')}
              aria-label={t('dash.filter_by_key')}
              value={selectedApiKey}
              onChange={setSelectedApiKey}
              options={clientKeyOptions}
              labelRender={({ value }) => clientKeyOptions.find((option) => option.value === value)?.short ?? null}
              prefix={<KeyOutlined className="dashboard-key-filter-icon" />}
            />
          )}
          <ActionMenu>
            {compareButton}
            {hasCostHidden && (
              <ToolButton
                icon={<ReceiptOutlined />}
                label={t('dash.receipt.open')}
                onClick={openReceipt}
                disabled={!data}
              />
            )}
            <ToolButton
              icon={<HistoryOutlined />}
              label={t('nav.usage_events')}
              onMouseEnter={() => preloadRegisteredRoute('/usage/events')}
              onFocus={() => preloadRegisteredRoute('/usage/events')}
              onClick={handleDrillDown}
              disabled={!canDrillDown}
            />
            <ToolButton
              icon={<TrophyOutlined />}
              label={t('nav.ranking')}
              onMouseEnter={() => preloadRegisteredRoute('/ranking')}
              onFocus={() => preloadRegisteredRoute('/ranking')}
              onClick={() => navigateTo('/ranking')}
            />
            <ToolButton
              icon={<AppstoreOutlined />}
              label={t('dash.layout.arrange')}
              onMouseEnter={preloadDashboardBoardEditor}
              onFocus={preloadDashboardBoardEditor}
              onClick={() => setLayoutDraft(layout)}
              disabled={!data}
            />
          </ActionMenu>
        </div>
      )}
      actions={isArranging ? arrangeActions : (
        <>
          <TimeRangeControl range={range} onChange={applyRange} isDisabled={!isRangeStored} />
          {clientKeyOptions.length > 0 && (
            <Select
              allowClear
              className="dashboard-key-filter"
              placeholder={t('dash.filter_by_key')}
              value={selectedApiKey}
              onChange={(val) => setSelectedApiKey(val)}
              options={clientKeyOptions}
              labelRender={({ value }) => clientKeyOptions.find((option) => option.value === value)?.short ?? null}
              prefix={<KeyOutlined className="dashboard-key-filter-icon" />}
            />
          )}
          {compareButton}
          {/* With the cost tile hidden, its receipt link moves to the toolbar. */}
          {hasCostHidden && (
            <ToolButton
              icon={<ReceiptOutlined />}
              label={t('dash.receipt.open')}
              onMouseEnter={preloadReceiptShowcase}
              onFocus={preloadReceiptShowcase}
              onClick={openReceipt}
              disabled={!data}
            />
          )}
          <ToolButton
            icon={<HistoryOutlined />}
            label={t('nav.usage_events')}
            onMouseEnter={() => preloadRegisteredRoute('/usage/events')}
            onFocus={() => preloadRegisteredRoute('/usage/events')}
            onClick={handleDrillDown}
            disabled={!canDrillDown}
          />
          <ToolButton
            icon={<TrophyOutlined />}
            label={t('nav.ranking')}
            onMouseEnter={() => preloadRegisteredRoute('/ranking')}
            onFocus={() => preloadRegisteredRoute('/ranking')}
            onClick={() => navigateTo('/ranking')}
            data-testid="dashboard-open-ranking"
          />
          <ToolButton
            icon={<AppstoreOutlined />}
            label={t('dash.layout.arrange')}
            onMouseEnter={preloadDashboardBoardEditor}
            onFocus={preloadDashboardBoardEditor}
            onClick={() => setLayoutDraft(layout)}
            disabled={!data}
            data-testid="dashboard-layout-arrange"
          />
        </>
      )}
    />
  );

  const requestsDelta = React.useMemo(() => (data ? dashboardMetricComparison(data, 'requests') : null), [data]);
  const tokensDelta = React.useMemo(() => (data ? dashboardMetricComparison(data, 'tokens') : null), [data]);
  const costDelta = React.useMemo(() => (data ? dashboardMetricComparison(data, 'cost') : null), [data]);
  const formatPreviousTokens = React.useCallback((value: number) => formatTokensStyled(value, tokenStyle), [tokenStyle]);

  if (!data && isError) {
    return (
      <div className="terminal-page dashboard-page">
        <PageHeader title={t('nav.dashboard')} />
        <LoadFailure
          title={t('dash.error_title')}
          detail={error instanceof ApiError ? error.message : t('dash.error_desc')}
          onRetry={() => void refetch()}
        />
      </div>
    );
  }

  const hasModelUsageHidden = layout.some((item) => item.id === 'model_usage' && item.hidden);
  const hasModelTrendHidden = layout.some((item) => item.id === 'model_trend' && item.hidden);
  const previousPreset = previousCalendarPreset(range.preset);
  const isQuietOpenCalendar = Boolean(
    data
    && !isPlaceholderData
    && data.coverage.has_usage
    && data.requests.total === 0
    && !selectedApiKey
    && isOpenCalendarPreset(range.preset),
  );

  const renderWidget = (id: DashboardWidgetId): React.ReactNode => {
    switch (id) {
      case 'requests':
        if (!data) return <DashboardKpiTilePlaceholder id="requests" index={0} />;
        return (
          <Panel className="dashboard-tile kpi-tile">
            <div className="tile-head">
              <div className="tile-label">{t('dash.total_requests')}</div>
              <Button
                variant="link"
                size="sm"
                className="tile-link"
                icon={<RightOutlined className="rtl-mirror" />}
                iconPlacement="end"
                onMouseEnter={() => preloadRegisteredRoute('/usage/events')}
                onClick={handleDrillDown}
                disabled={!canDrillDown}
              >
                {t('nav.usage_events')}
              </Button>
            </div>
            <div className="tile-value">
              <RollingNumber readout={resolveCountFlowReadout(data.requests.total)} />
              <KpiDelta delta={showComparisonBadge ? requestsDelta : null} formatPrevious={formatCountBaseline} testId="dashboard-requests-delta" />
            </div>
            <div className="tile-caption">
              <span className="tile-rate">
                <Pip tone={rateTone(data.requests.success_rate)} />
                <span className="glyph-label">{t('dash.success_rate_short')}</span>
                <b className="glyph-label">{formatRate(data.requests.success_rate)}</b>
              </span>
              <span className="tile-split">
                <span>{t('dash.success_label')} <b>{formatCount(data.requests.success)}</b></span>
                <span className={data.requests.failed > 0 ? 'is-danger' : 'is-zero'}>
                  {t('dash.failure_label')} <b>{formatCount(data.requests.failed)}</b>
                </span>
              </span>
            </div>
            <DashboardTrendChart
              ariaLabel={t('dash.total_requests')}
              points={data.requests.series}
              pick={pickRequests}
              tone="accent"
              height={64}
              label={formatTrendTime}
              format={formatRequests}
            />
          </Panel>
        );
      case 'tokens':
        if (!data) return <DashboardKpiTilePlaceholder id="tokens" index={1} />;
        return (
          <Panel className="dashboard-tile kpi-tile">
            <div className="tile-label">{t('dash.total_tokens')}</div>
            <div className="tile-value" data-tip={formatTokensFull(data.tokens.total)}>
              <RollingNumber readout={resolveTokenFlowReadout(data.tokens.total, tokenStyle)} />
              <KpiDelta delta={showComparisonBadge ? tokensDelta : null} formatPrevious={formatPreviousTokens} testId="dashboard-tokens-delta" />
            </div>
            <div className="tile-caption">
              <span>{t('dash.tokens_input')} <b data-tip={formatTokensFull(data.tokens.input)}>{formatTokensStyled(data.tokens.input, tokenStyle)}</b></span>
              <span>{t('dash.tokens_output')} <b data-tip={formatTokensFull(data.tokens.output)}>{formatTokensStyled(data.tokens.output, tokenStyle)}</b></span>
              <span>{t('dash.tokens_cache_read')} <b data-tip={formatTokensFull(data.tokens.cache_read)}>{formatTokensStyled(data.tokens.cache_read, tokenStyle)}</b></span>
              {data.tokens.reasoning > 0 && (
                <span>{t('dash.tokens_reasoning')} <b data-tip={formatTokensFull(data.tokens.reasoning)}>{formatTokensStyled(data.tokens.reasoning, tokenStyle)}</b></span>
              )}
            </div>
            <DashboardTrendChart
              ariaLabel={t('dash.total_tokens')}
              points={data.tokens.series}
              pick={pickTokens}
              tone="accent"
              height={64}
              label={formatTrendTime}
              format={formatTokens}
            />
          </Panel>
        );
      case 'rpm':
        if (!data) return <DashboardKpiTilePlaceholder id="rpm" index={2} />;
        return (
          <Panel className="dashboard-tile kpi-tile">
            <div className="tile-label">{t('dash.rpm')}</div>
            <div className="tile-value">
              <RollingNumber readout={resolveCountFlowReadout(data.metrics.rpm)} />
            </div>
            <div className="tile-caption">
              <span>{t('dash.total_requests')} <b>{formatCount(data.requests.total)}</b></span>
            </div>
            <DashboardTrendChart
              ariaLabel={t('dash.rpm')}
              points={data.requests.series}
              pick={pickRequestRate}
              tone="success"
              height={44}
              label={formatTrendTime}
              format={formatRequestRate}
            />
          </Panel>
        );
      case 'tpm':
        if (!data) return <DashboardKpiTilePlaceholder id="tpm" index={3} />;
        return (
          <Panel className="dashboard-tile kpi-tile">
            <div className="tile-label">{t('dash.tpm')}</div>
            <div className="tile-value" data-tip={data.metrics.tpm == null ? undefined : `${formatTokensFull(data.metrics.tpm)} ${t('dash.unit_tokens_per_min')}`}>
              <RollingNumber readout={resolveTokenRateFlowReadout(data.metrics.tpm)} />
            </div>
            <div className="tile-caption">
              <span>{t('dash.total_tokens')} <b data-tip={formatTokensFull(data.tokens.total)}>{formatTokensStyled(data.tokens.total, tokenStyle)}</b></span>
            </div>
            <DashboardTrendChart
              ariaLabel={t('dash.tpm')}
              points={data.tokens.series}
              pick={pickTokenRate}
              tone="warn"
              height={44}
              label={formatTrendTime}
              format={formatTokenRateLabel}
            />
          </Panel>
        );
      case 'cache_rate':
        if (!data) return <DashboardKpiTilePlaceholder id="cache_rate" index={4} />;
        return (
          <Panel className="dashboard-tile kpi-tile">
            <div className="tile-label">
              <span className="glyph-label">{t('dash.cache_rate')}</span>
              <Tooltip title={t('dash.cache_rate_hint')}>
                <QuestionCircleOutlined className="tile-help" />
              </Tooltip>
            </div>
            <div className="tile-value">
              <RollingNumber readout={resolveCacheRateReadout(data.metrics.cache_rate)} />
            </div>
            <div className="tile-caption">
              <span>{t('dash.tokens_cache_read')} <b data-tip={formatTokensFull(data.tokens.cache_read)}>{formatTokensStyled(data.tokens.cache_read, tokenStyle)}</b></span>
              <span>{t('dash.tokens_input')} <b data-tip={formatTokensFull(data.tokens.input)}>{formatTokensStyled(data.tokens.input, tokenStyle)}</b></span>
            </div>
            <DashboardTrendChart
              ariaLabel={t('dash.cache_rate')}
              points={data.tokens.series}
              pick={pickCacheRate}
              tone="neutral"
              height={44}
              fit={CACHE_RATE_FIT}
              label={formatTrendTime}
              format={formatCacheRate}
            />
          </Panel>
        );
      case 'cost': {
        if (!data) return <DashboardKpiTilePlaceholder id="cost" index={5} />;
        const costCaption = resolveCostCaption(data, unpricedModels);
        return (
          <Panel className="dashboard-tile kpi-tile">
            <div className="tile-head">
              <div className="tile-label">
                <span className="glyph-label">{t('dash.total_cost')}</span>
                <Tooltip title={t('dash.cost_hint')}>
                  <QuestionCircleOutlined className="tile-help" />
                </Tooltip>
              </div>
              {/* The receipt is offered where the spend is read, with the same weight as the requests tile's link. */}
              <Button
                variant="link"
                size="sm"
                className="tile-link"
                icon={<ReceiptOutlined />}
                onMouseEnter={preloadReceiptShowcase}
                onFocus={preloadReceiptShowcase}
                onClick={openReceipt}
                data-testid="dashboard-receipt"
              >
                {t('dash.receipt.open')}
              </Button>
            </div>
            <div className="tile-value">
              <RollingNumber readout={currencyReadout(data.metrics.cost, currency)} />
              <KpiDelta delta={showComparisonBadge ? costDelta : null} formatPrevious={formatTrendCost} testId="dashboard-cost-delta" />
            </div>
            <div className="tile-caption">
              {costCaption.kind === 'per_request' ? (
                <span>{t('dash.cost_per_request')} <bdi dir="ltr"><b>{formatCurrency(costCaption.perRequestUsd, currency)}</b></bdi></span>
              ) : costCaption.kind === 'partial' ? (
                <>
                  <Tooltip title={t('dash.cost_partial_note')}>
                    <span className="tile-caption-note is-partial" tabIndex={0}>
                      {!costCaption.showUnpricedLink && costCaption.pricedRequests !== null ? (
                        <>{t('dash.cost_priced_label')} <bdi dir="ltr"><b>{formatCount(costCaption.pricedRequests)}/{formatCount(costCaption.totalRequests)}</b></bdi></>
                      ) : (
                        t('dash.cost_partial_short')
                      )}
                    </span>
                  </Tooltip>
                  {costCaption.showUnpricedLink && (
                    <Button
                      variant="link"
                      size="sm"
                      className="tile-caption-link"
                      onMouseEnter={() => preloadRegisteredRoute('/pricing')}
                      onClick={() => navigateTo('/pricing')}
                      data-testid="dashboard-unpriced-link"
                    >
                      {t('dash.cost_unpriced_models', { n: unpricedModels })}
                    </Button>
                  )}
                </>
              ) : costCaption.showUnpricedLink ? (
                <>
                  <Tooltip title={t('dash.cost_placeholder_note')}>
                    <span className="tile-caption-note" tabIndex={0}>{t('dash.cost_placeholder_short')}</span>
                  </Tooltip>
                  <Button
                    variant="link"
                    size="sm"
                    className="tile-caption-link"
                    onMouseEnter={() => preloadRegisteredRoute('/pricing')}
                    onClick={() => navigateTo('/pricing')}
                    data-testid="dashboard-unpriced-link"
                  >
                    {t('dash.cost_unpriced_models', { n: unpricedModels })}
                  </Button>
                </>
              ) : (
                <span>{t('dash.cost_placeholder_empty')}</span>
              )}
            </div>
            <DashboardTrendChart
              ariaLabel={t('dash.total_cost')}
              points={data.tokens.series}
              pick={pickCost}
              tone="neutral"
              height={44}
              label={formatTrendTime}
              format={formatTrendCost}
            />
          </Panel>
        );
      }
      case 'routing':
        return (
          <DeferredPanel
            priority="p1"
            immediate={isArranging}
            fallback={<RoutingPanelPlaceholder />}
          >
            <RoutingPanel />
          </DeferredPanel>
        );
      case 'model_trend':
        return (
          <DeferredPanel
            priority="p1"
            immediate={isArranging}
            fallback={<ModelTrendPlaceholder />}
          >
            <ModelTrendPanel
              query={query}
              range={range}
              enabled={rangeReady}
              hasLensTabs={hasModelUsageHidden}
            />
          </DeferredPanel>
        );
      case 'model_usage':
        return (
          <DeferredPanel
            priority="p1"
            immediate={isArranging}
            fallback={<ModelUsagePlaceholder />}
          >
            <ModelUsagePanel query={query} range={range} enabled={rangeReady} hasViewToggle={hasModelTrendHidden} />
          </DeferredPanel>
        );
      case 'token_activity':
        return (
          <DeferredPanel
            priority="p2"
            immediate={isArranging}
            fallback={(
              <Panel className="dashboard-tile heatmap-panel">
                <div className="heatmap-inner">
                  <div className="heatmap-head">
                    <span className="tile-label">{t('dash.heatmap.title')}</span>
                  </div>
                  <HeatmapPlaceholder hasHeader={false} />
                </div>
              </Panel>
            )}
          >
            <TokenHeatmap />
          </DeferredPanel>
        );
      case 'credential_quota':
        return (
          <DeferredPanel
            priority="p2"
            immediate={isArranging}
            fallback={(
              <Panel className="dashboard-tile credential-quota-panel">
                <div className="quota-inner">
                  <div className="quota-head">
                    <span className="tile-label">{t('dash.quota.title')}</span>
                  </div>
                  <LoadingRegion>
                    <CredentialQuotaPlaceholder hasHeader={false} />
                  </LoadingRegion>
                </div>
              </Panel>
            )}
          >
            <CredentialQuota />
          </DeferredPanel>
        );
      case 'providers':
        return overviewQuery.data ? (
          <DeferredPanel
            priority="p2"
            immediate={isArranging}
            fallback={<ProvidersPlaceholder />}
          >
            <DashboardProviders overview={overviewQuery.data} query={query} range={range} enabled={rangeReady} />
          </DeferredPanel>
        ) : null;
    }
  };

  return (
    <div className="terminal-page dashboard-page">
      {header}

      {data && data.partial_errors.length > 0 && (
        <LoadFailure
          className="dashboard-alert"
          tone="warning"
          title={t('dash.partial_title')}
          detail={data.partial_errors.length === 1
            ? data.partial_errors[0]
            : <ul className="dashboard-alert-list">{data.partial_errors.map((error) => <li key={error}>{error}</li>)}</ul>}
          onRetry={refreshAll}
        />
      )}

      {isQuietOpenCalendar && !isArranging && (
        <Notice
          tone="info"
          className="dashboard-alert"
          data-testid="dashboard-calendar-quiet"
          title={t('dash.calendar_quiet')}
          action={(
            <>
              <Button size="sm" onClick={() => void applyRange({ preset: '24h' })} data-testid="dashboard-switch-24h">
                {t('dash.range.24h')}
              </Button>
              {previousPreset && (
                <Button size="sm" onClick={() => void applyRange({ preset: previousPreset })} data-testid="dashboard-switch-previous">
                  {calendarPresetLabel(t, previousPreset)}
                </Button>
              )}
            </>
          )}
        />
      )}

      <ModelPanelsProvider>
        <RollingNumberGroup>
          <LoadingRegion isLoading={!data}>
            <DashboardBoard
              layout={layout}
              isEditing={isArranging}
              isPhone={isPhone}
              renderWidget={renderWidget}
              onChange={setLayoutDraft}
            />
          </LoadingRegion>
        </RollingNumberGroup>
      </ModelPanelsProvider>

      {data && !data.coverage.has_usage && data.partial_errors.length === 0 && (
        <div className="terminal-panel dashboard-empty">
          <EmptyState title={t('dash.empty_title')} description={t('dash.empty_desc')} />
        </div>
      )}

      {data && (
        <div className="dashboard-footnote">
          <span>{t('dash.window_minutes', { n: data.window.minutes })}</span>
        </div>
      )}

      {isReceiptOpen && (
        <React.Suspense fallback={null}>
          <ReceiptShowcase
            range={range}
            onClose={() => setIsReceiptOpen(false)}
            keyFilter={selectedApiKey
              ? { id: selectedApiKey, label: clientKeyOptions.find((option) => option.value === selectedApiKey)?.label ?? selectedApiKey }
              : undefined}
          />
        </React.Suspense>
      )}
    </div>
  );
};

export type { DashboardResponse };
