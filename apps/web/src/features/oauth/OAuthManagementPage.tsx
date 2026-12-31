import type { OAuthRecoveryTarget, OAuthStatusOutcome } from '../../shared/types/oauth';
import React from 'react';
import { useLocation } from 'react-router-dom';
import { Select } from '@/shared/components/ui/select';
import { Button } from '@/shared/components/ui/button';
import { ButtonGroup } from '@/shared/components/ui/button-group';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/shared/components/ui/dropdown-menu';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import { ListPlaceholder, LoadingRegion } from '../../shared/components/common/Placeholder';
import { CardsPlaceholder } from '../../shared/components/common/PageLoading';
import {
  BranchesOutlined,
  CloudUploadOutlined,
  LoginOutlined,
  PauseCircleOutlined,
  TimerResetOutlined,
  UploadOutlined,
} from '../../shared/components/icons';
import { keepPreviousData, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { useT } from '../../shared/i18n';
import { useDebouncedSearch } from '../../shared/hooks/useDebouncedSearch';
import { useOAuthManagementViewState } from './useOAuthManagementViewState';
import { useVisibleNow } from '../../shared/hooks/useVisibleNow';
import { useIsRouteCommittedActive, useIsRoutePollingActive } from '../../shared/performance/routeContract';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { pluginMultiPortalKeys, pluginOAuthProviderLogos, pluginOAuthProviderTitles } from '../../shared/types/pluginOAuthProviders';
import { storeListingsByPluginId } from '../plugins/components/pluginStoreLogic';
import { BatchActionBar } from './credentials/BatchActionBar';
import { useCredentialRename } from './credentials/useCredentialRename';
import { WarmupSettingsDrawer } from './credentials/CredentialWarmup';
import {
  credentialWarmupByRecord,
  pinnedWarmupTasks,
  warmupIssueKeys,
  warmupTargetOf,
  type WarmupCredentialTarget,
} from './credentials/warmupStatus';
import { classifyOAuthStatusOutcome, oauthProviderChoices } from './oauthProviderLogic';
import { providerDisplayName } from '../../shared/types/providerMetadata';
import { CredentialQuotaBody } from '../quota/CredentialQuotaBody';
import { quotaPlanLabel } from '../quota/quotaFormat';
import { isEstimableQuotaWindow } from '../quota/quotaWindowSelection';
import { QuotaCapacityScope } from '../quota/QuotaCapacityButton';
import { buildCredentialSections, credentialOrderKey, orderBySection, providersInSectionOrder, type QuotaColumnSort } from './credentialSections';
import { useCredentialOrder } from './useCredentialOrder';
import { useOAuthSectionOrder } from './useOAuthSectionOrder';
import { moveKey, type DropSide } from '../../shared/types/displayOrder';
import { useOAuthSessions } from './useOAuthSessions';
import { OAuthSessionStrip } from './OAuthSessionStrip';
import { isSIWCPending, siwcTargetKey, useSIWCBindings } from '../../shared/hooks/useSIWCBindings';
import { siwcBadgeState } from './credentials/siwcBadge';
import { useOAuthWorkspaceActions } from './useOAuthWorkspaceActions';
import {
  buildOAuthWorkspaceProjection,
  consumeOneShotIntent,
  describeOAuthCompletion,
  filterOAuthWorkspaceRecords,
  findCompletedCredentialRecord,
  maskedCredentialLabel,
  pageOfRecord,
  resolveAuthorizationProviderId,
  resolveOAuthCompletion,
  resolveOAuthWorkspaceDiagnostics,
  sortOAuthWorkspaceRecords,
  DEFAULT_OAUTH_SORT,
  workspaceProviderOptions,
  withoutListFilters,
  type OAuthCompletionResult,
  type OAuthWorkspaceRecord,
} from './oauthWorkspaceLogic';
import { healthCounts, matchesHealthLens, providerSummaries } from './fleetPresentation';
import { FleetToolbar } from './FleetHeader';
import { ProviderStrip } from './ProviderStrip';
import { CredentialList, type CredentialGroup } from './CredentialList';
import { CredentialCards } from './CredentialCards';
import { credentialFacts, credentialNoticeIds, noticeNames, type CredentialActions, type CredentialFix, type DetailSection } from './credentialFacts';
import styles from './OAuthManagementPage.module.css';
import { CredentialMark } from '../../shared/components/LobeIcon';
import { PageHeader } from '../../shared/components/common/PageHeader';
import { LoadFailure, Notice, useToast } from '../../shared/components/feedback';
import { EmptyState } from '../../shared/components/common/EmptyState';
import { ActionMenu } from '../../shared/components/common/ActionMenu';
import { DepartureGuard } from '../../shared/components/common/DepartureGuard';
import { recordPager } from '../../shared/components/common/DrawerPager';
import { Pager } from '../../shared/components/common/Pager';
import { DeferredMount } from '../../shared/components/common/DeferredMount';
import { createRouteLoader } from '../../shared/utils/routeLoader';
import { pickRows, type SelectionAnchor } from '../../shared/types/rowSelection';
import { invalidateQueriesSilently } from '../../shared/utils/progressSources';
import { LazyQuotaLedgerDrawer } from '../quota/LazyQuotaLedgerDrawer';
const AuthFileDetailDrawer = React.lazy(createRouteLoader(() =>
  import('./credentials/AuthFileDetailDrawer').then(module => ({ default: module.AuthFileDetailDrawer }))));
const QuotaAutoPauseDrawer = React.lazy(createRouteLoader(() =>
  import('./credentials/QuotaAutoPauseDrawer').then(module => ({ default: module.QuotaAutoPauseDrawer }))));
const OAuthModelRulesDrawer = React.lazy(createRouteLoader(() =>
  import('./credentials/OAuthModelRulesDrawer').then(module => ({ default: module.OAuthModelRulesDrawer }))));
const AuthJsonUploadModal = React.lazy(createRouteLoader(() =>
  import('./credentials/AuthJsonUploadModal').then(module => ({ default: module.AuthJsonUploadModal }))));
const VertexImportModal = React.lazy(createRouteLoader(() =>
  import('./credentials/VertexImportModal').then(module => ({ default: module.VertexImportModal }))));
const OAuthConnectPanel = React.lazy(createRouteLoader(() =>
  import('./OAuthConnectPanel').then(module => ({ default: module.OAuthConnectPanel }))));
const SIWCDialog = React.lazy(createRouteLoader(() =>
  import('./credentials/SIWCDialog').then(module => ({ default: module.SIWCDialog }))));

interface CompletionPending {
  providerId: string;
  snapshot: Set<string>;
  startedAt: number;
  outcome?: OAuthStatusOutcome;
  persistedInline?: boolean;
  panelOpenGen?: number;
}

interface SelectedIdentity {
  key: string;
  name: string;
  authIndex?: string;
}

export const OAuthManagementPage: React.FC = () => {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const visibleNow = useVisibleNow();
  const isRouteActive = useIsRouteCommittedActive();
  const isRouteActiveRef = React.useRef(isRouteActive);
  React.useLayoutEffect(() => {
    isRouteActiveRef.current = isRouteActive;
    return () => { isRouteActiveRef.current = false; };
  }, [isRouteActive]);
  const isPollingActive = useIsRoutePollingActive();
  const [isConnectOpen, setIsConnectOpen] = React.useState(false);
  const isPhone = useIsPhoneViewport();

  const filesQuery = useQuery({
    queryKey: ['management-auth-files'],
    queryFn: () => api.getManagementAuthFiles(),
    refetchInterval: isPollingActive ? 60_000 : false,
    subscribed: isPollingActive,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
  });
  // The overview reads stored observations and CPA's credential list, never a provider, so polling
  // it spends no quota; it is what brings a reading the background refresh stored onto an open page.
  const quotaQuery = useQuery({
    queryKey: ['management-quota'],
    queryFn: api.getQuotaOverview,
    refetchInterval: isPollingActive ? 60_000 : false,
    subscribed: isPollingActive,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
  });
  // What each credential's warmup tasks are doing. The summary reads stored state only, never CPA,
  // and a state_sync brings a scheduled run's start and outcome without waiting for the poll.
  const warmupQuery = useQuery({
    queryKey: QUERY_KEYS.warmupSummary,
    queryFn: api.getWarmupSummary,
    refetchInterval: isPollingActive ? 60_000 : false,
    subscribed: isPollingActive,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
  });
  const pluginsQuery = useQuery({
    queryKey: ['management-plugins'],
    queryFn: api.getPlugins,
    subscribed: isPollingActive,
    staleTime: 30_000,
  });
  // Which plugin published a sign-in is a store fact, so the login cards read the same
  // catalogue the plugin management page reads, under the same query key. It is enabled
  // only while the drawer is open: the catalogue is what its groups and badges are drawn
  // from, and a registry read is not worth making before there are cards to draw.
  const storeQuery = useQuery({
    queryKey: ['management-plugin-store'],
    queryFn: ({ signal }) => api.getPluginStore({ signal }),
    enabled: isConnectOpen && Boolean(pluginsQuery.data?.plugins.length),
    staleTime: 5 * 60_000,
  });
  const pluginCatalog = React.useMemo(() => storeListingsByPluginId(storeQuery.data?.plugins), [storeQuery.data]);

  const choices = React.useMemo(
    () => oauthProviderChoices(pluginsQuery.data?.plugins, t, pluginCatalog),
    [pluginsQuery.data?.plugins, t, pluginCatalog],
  );
  const pluginTitles = React.useMemo(() => pluginOAuthProviderTitles(pluginsQuery.data?.plugins), [pluginsQuery.data?.plugins]);
  const pluginLogos = React.useMemo(
    () => pluginOAuthProviderLogos(pluginsQuery.data?.plugins),
    [pluginsQuery.data?.plugins],
  );
  const multiPortalKeys = React.useMemo(() => pluginMultiPortalKeys(pluginsQuery.data?.plugins), [pluginsQuery.data?.plugins]);
  const projection = React.useMemo(
    () => buildOAuthWorkspaceProjection(
      filesQuery.data?.files ?? [],
      quotaQuery.data?.quotas ?? [],
      choices,
      multiPortalKeys,
    ),
    [choices, filesQuery.data?.files, multiPortalKeys, quotaQuery.data?.quotas],
  );
  const isFilesSettled = filesQuery.isSuccess && filesQuery.fetchStatus === 'idle' && !filesQuery.isPlaceholderData;
  const isQuotaSettled = quotaQuery.isSuccess && quotaQuery.fetchStatus === 'idle' && !quotaQuery.isPlaceholderData;
  const hasDiagnosticQueryError = filesQuery.isError || quotaQuery.isError;
  const [settledQuotaOnly, setSettledQuotaOnly] = React.useState(0);
  const diagnostics = resolveOAuthWorkspaceDiagnostics(projection, {
    isFilesSettled,
    isQuotaSettled,
    hasError: hasDiagnosticQueryError,
    previousQuotaOnly: settledQuotaOnly,
  });
  if (diagnostics.quotaOnly !== settledQuotaOnly) {
    setSettledQuotaOnly(diagnostics.quotaOnly);
  }
  const records = projection.records;
  const recordsRef = React.useRef(records);
  React.useEffect(() => {
    recordsRef.current = records;
  }, [records]);

  const warmupByRecord = React.useMemo(() => credentialWarmupByRecord(records, warmupQuery.data), [records, warmupQuery.data]);
  const warmupIssues = React.useMemo(() => warmupIssueKeys(warmupByRecord), [warmupByRecord]);
  const siwcBindings = useSIWCBindings();
  // Recompute with the visible clock so expiring reset grants stay in sync with rendered notices.
  const noticesByRecord = React.useMemo(() => {
    const sources = {
      siwcBadge: (record: OAuthWorkspaceRecord) => siwcBadgeState(record.file, siwcBindings.sessions[siwcTargetKey(record.file)]),
      warmup: (record: OAuthWorkspaceRecord) => warmupByRecord.get(record.key),
    };
    return new Map(records.map((record) => [record.key, credentialNoticeIds(record, sources, visibleNow, t)]));
  }, [records, siwcBindings.sessions, t, visibleNow, warmupByRecord]);
  const providerOptions = React.useMemo(() => workspaceProviderOptions(records, choices), [choices, records]);
  // The section arrangement is over every provider the workspace has, not just the page on screen, so
  // a drag moves the providers themselves and the pages are cut in that order.
  const sectionProviders = React.useMemo(() => providersInSectionOrder(records), [records]);
  const providerAvailability = React.useMemo(() => ({
    availableProviders: sectionProviders,
    files: filesQuery.data?.files,
    isPluginsPending: pluginsQuery.isPending,
    isQuotaPending: quotaQuery.isPending,
  }), [filesQuery.data?.files, pluginsQuery.isPending, quotaQuery.isPending, sectionProviders]);
  const location = useLocation();
  const { searchParams, setSearchParams, queryState, setSearch, isViewLoaded } = useOAuthManagementViewState(providerAvailability);
  const scopeProvider = queryState.provider;
  // The scope is everything the provider, the search and the filters let through; the health band
  // counts it, and its lens narrows it to one verdict.
  const filteredRecords = React.useMemo(
    () => filterOAuthWorkspaceRecords(records, queryState.query, scopeProvider, queryState.status, queryState.quota),
    [scopeProvider, queryState.query, queryState.quota, queryState.status, records],
  );
  const { notice } = queryState;
  const scopedRecords = React.useMemo(
    () => (notice === 'all' ? filteredRecords : filteredRecords.filter((record) => noticesByRecord.get(record.key)?.includes(notice))),
    [filteredRecords, notice, noticesByRecord],
  );
  // Counted under every other filter in force, so each option says how many picking it would show. The
  // one picked stays listed when it runs out.
  const noticeOptions = React.useMemo(() => {
    const carried = filteredRecords.filter((record) => matchesHealthLens(record, queryState.health)).flatMap((record) => noticesByRecord.get(record.key) ?? []);
    return noticeNames(t)
      .map((entry) => ({ ...entry, count: carried.filter((id) => id === entry.id).length }))
      .filter((entry) => entry.count > 0 || entry.id === notice);
  }, [filteredRecords, notice, noticesByRecord, queryState.health, t]);
  const scopeCounts = React.useMemo(() => healthCounts(scopedRecords), [scopedRecords]);
  const sortedRecords = React.useMemo(
    () => sortOAuthWorkspaceRecords(scopedRecords.filter((record) => matchesHealthLens(record, queryState.health)), queryState.sort),
    [queryState.health, queryState.sort, scopedRecords],
  );
  // A page is cut from the record order, which keeps a provider's credentials together, so a page
  // groups into the same sections the next page continues.
  const credentialOrder = useCredentialOrder();
  const sectionOrder = useOAuthSectionOrder(sectionProviders);
  const isCustomOrder = queryState.sort === 'custom';
  const quotaDirection = queryState.sort === 'quota-asc' ? 'asc' : queryState.sort === 'quota-desc' ? 'desc' : undefined;
  // A quota order ranks each provider's credentials by the share left in their tightest limit.
  const quotaColumnSorts = React.useMemo(() => {
    const sorts: Partial<Record<string, QuotaColumnSort>> = {};
    if (quotaDirection) sectionProviders.forEach((provider) => { sorts[provider] = { key: 'quota', direction: quotaDirection }; });
    return sorts;
  }, [quotaDirection, sectionProviders]);
  const visibleRecords = React.useMemo(
    () => orderBySection(
      sortedRecords,
      quotaColumnSorts,
      isCustomOrder ? credentialOrder.value : undefined,
      sectionOrder.ordered,
    ),
    [sortedRecords, quotaColumnSorts, isCustomOrder, credentialOrder.value, sectionOrder.ordered],
  );
  // A drag rearranges the provider's whole list, filters and pages notwithstanding, starting from
  // the order on screen; under another sort that order becomes the custom one. The document then
  // names exactly the credentials the provider has, so deleted ones do not linger in it.
  const reorderCredential = React.useCallback((record: OAuthWorkspaceRecord, target: OAuthWorkspaceRecord, side: DropSide) => {
    if (!credentialOrder.loaded) return undefined;
    const provider = record.displayProvider;
    const arranged = orderBySection(
      sortOAuthWorkspaceRecords(records.filter((entry) => entry.displayProvider === provider), queryState.sort),
      {},
      isCustomOrder ? credentialOrder.value : undefined,
    );
    const keys = [...new Set(arranged.map(credentialOrderKey))];
    const next = moveKey(keys, credentialOrderKey(record), credentialOrderKey(target), side);
    if (next === keys) return undefined;
    const saved = credentialOrder.set({ ...credentialOrder.value, [provider]: [...next] });
    if (!isCustomOrder) setSearch({ sort: null });
    return saved;
  }, [credentialOrder, isCustomOrder, queryState.sort, records, setSearch]);

  const pageSize = queryState.pageSize;
  const maxPage = Math.max(1, Math.ceil(visibleRecords.length / pageSize));
  const page = Math.min(queryState.page, maxPage);
  const pagedRecords = React.useMemo(
    () => visibleRecords.slice((page - 1) * pageSize, page * pageSize),
    [page, pageSize, visibleRecords],
  );

  React.useEffect(() => {
    if (!filesQuery.data || queryState.page <= maxPage) return;
    // A clamp corrects the entry in force; pushed, Back would land on the page past the end again.
    setSearch({ page: maxPage === 1 ? null : maxPage }, { replace: true });
  }, [filesQuery.data, maxPage, queryState.page, setSearch]);

  const [resetSearchToken, setResetSearchToken] = React.useState(0);
  const [searchValue, setSearchValue] = useDebouncedSearch(
    queryState.query,
    (value) => setSearch({ q: value || null, page: null }),
    resetSearchToken,
  );

  // Consume one-shot navigation intent so it cannot reopen the panel on a later render.
  const [pendingIntent, setPendingIntent] = React.useState<{ connect: boolean; provider?: string; focusQuota: boolean }>();
  const [pendingFocusQuota, setPendingFocusQuota] = React.useState(false);
  React.useEffect(() => {
    if (!queryState.action && !queryState.focus) return;
    setPendingIntent({
      connect: queryState.action === 'connect',
      provider: queryState.connectProvider,
      focusQuota: queryState.focus === 'quota',
    });
    if (queryState.focus === 'quota') setPendingFocusQuota(true);
    setSearchParams(consumeOneShotIntent(searchParams), { replace: true });
  }, [queryState.action, queryState.connectProvider, queryState.focus, searchParams, setSearchParams]);

  const [connectProviderId, setConnectProviderId] = React.useState('');
  const [connectRecoveryTarget, setConnectRecoveryTarget] = React.useState<OAuthRecoveryTarget>();
  React.useEffect(() => {
    if (!pendingIntent || searchParams.has('action') || searchParams.has('focus')) return;
    if (pendingIntent.connect) {
      setConnectProviderId(pendingIntent.provider ?? '');
      setIsConnectOpen(true);
    }
    setPendingIntent(undefined);
  }, [pendingIntent, searchParams]);

  React.useEffect(() => {
    if (!pendingFocusQuota) return;
    if (filesQuery.isError) {
      setPendingFocusQuota(false);
      return;
    }
    if (!filesQuery.data) return;
    const frame = window.requestAnimationFrame(() => {
      document.querySelector('[data-quota-focus-anchor]')?.scrollIntoView({ block: 'start' });
      setPendingFocusQuota(false);
    });
    return () => window.cancelAnimationFrame(frame);
  }, [filesQuery.data, filesQuery.isError, pendingFocusQuota]);

  const [pendingRevealKey, setPendingRevealKey] = React.useState<string>();
  React.useEffect(() => {
    if (!pendingRevealKey) return;
    const frame = window.requestAnimationFrame(() => {
      const target = document.querySelector(`[data-identity="${CSS.escape(pendingRevealKey)}"]`);
      if (target) {
        target.scrollIntoView({ block: 'center' });
        setPendingRevealKey(undefined);
      } else if (filesQuery.data && !pagedRecords.some((record) => record.key === pendingRevealKey)) {
        setPendingRevealKey(undefined);
      }
    });
    return () => window.cancelAnimationFrame(frame);
  }, [filesQuery.data, pagedRecords, pendingRevealKey]);

  const [completionPending, setCompletionPending] = React.useState<Record<string, CompletionPending>>({});
  const [panelResult, setPanelResult] = React.useState<OAuthCompletionResult>();
  const preStartSnapshotRef = React.useRef<Record<string, Set<string>>>({});
  const recoveryAttemptRef = React.useRef<Record<string, number>>({});
  const announceCompletionRef = React.useRef<(result: OAuthCompletionResult, options?: { allowInline?: boolean }) => void>(() => undefined);
  const panelOpenGenRef = React.useRef(0);
  const prevConnectOpenRef = React.useRef(isConnectOpen);
  const connectPanelStateRef = React.useRef<{
    open: boolean;
    openGen: number;
    providerId: string;
    recoveryTarget?: OAuthRecoveryTarget;
  }>({ open: isConnectOpen, openGen: 0, providerId: connectProviderId, recoveryTarget: connectRecoveryTarget });
  const handleAuthorizationCompleted = React.useCallback((
    providerId: string,
    recovery?: OAuthRecoveryTarget,
    outcome?: OAuthStatusOutcome,
  ) => {
    if (recovery) {
      const attempt = recoveryAttemptRef.current[providerId] ?? 0;
      const initialPanel = connectPanelStateRef.current;
      const initialOpenGen = initialPanel.open ? initialPanel.openGen : undefined;
      const matchesDisplayedRecovery = () => {
        const panel = connectPanelStateRef.current;
        if (!panel.open || initialOpenGen === undefined || panel.openGen !== initialOpenGen || panel.providerId !== providerId) return false;
        const active = panel.recoveryTarget;
        return active?.name === recovery.name && active?.auth_index === recovery.auth_index;
      };
      const outcomeKind = classifyOAuthStatusOutcome(outcome);
      const hasConflictingOutcomeRef = Boolean(
        outcome?.credential && (
          (outcome.credential.name && outcome.credential.name !== recovery.name)
          || (outcome.credential.auth_index && recovery.auth_index && outcome.credential.auth_index !== recovery.auth_index)
        ),
      );
      const recordKey = hasConflictingOutcomeRef
        ? undefined
        : findCompletedCredentialRecord(recordsRef.current, {
          name: recovery.name,
          auth_index: recovery.auth_index,
        })?.key;
      if (outcomeKind && outcomeKind !== 'adopted') {
        const result: OAuthCompletionResult = { providerId, kind: outcomeKind, recordKey, outcome };
        if (matchesDisplayedRecovery()) {
          setPanelResult(result);
        } else {
          announceCompletionRef.current(result, { allowInline: false });
        }
        return;
      }
      void api.getManagementAuthFiles({ name: recovery.name, auth_index: recovery.auth_index }).then((result) => {
        if ((recoveryAttemptRef.current[providerId] ?? 0) !== attempt) return;
        if (result.files.length !== 1) { toast.warning(t('recovery.read_failed')); return; }
        if (matchesDisplayedRecovery()) {
          if (outcomeKind === 'adopted') {
            setPanelResult({ providerId, kind: 'adopted', recordKey, outcome });
          }
          return;
        }
        toast.info(t('recovery.complete'));
      }).catch(() => {
        if ((recoveryAttemptRef.current[providerId] ?? 0) !== attempt) return;
        toast.warning(t('recovery.read_failed'));
      });
      return;
    }
    const outcomeKind = classifyOAuthStatusOutcome(outcome);
    const panel = connectPanelStateRef.current;
    const isDisplayedUntargeted = panel.open && panel.providerId === providerId && !panel.recoveryTarget;
    const panelOpenGen = isDisplayedUntargeted ? panel.openGen : undefined;
    let persistedInline = false;
    if (isDisplayedUntargeted && outcomeKind && outcomeKind !== 'adopted') {
      const initialKey = findCompletedCredentialRecord(recordsRef.current, outcome?.credential)?.key;
      setPanelResult({ providerId, kind: outcomeKind, recordKey: initialKey, outcome });
      persistedInline = true;
    }
    const snapshot = preStartSnapshotRef.current[providerId]
      ?? new Set(recordsRef.current.map((record) => record.key));
    setCompletionPending((previous) => ({
      ...previous,
      [providerId]: { providerId, snapshot, startedAt: Date.now(), outcome, persistedInline, panelOpenGen },
    }));
  }, [t, toast]);
  const [siwcRecordKey, setSIWCRecordKey] = React.useState<string>();
  const sessions = useOAuthSessions(choices, handleAuthorizationCompleted, { shouldNotifyCompletion: false });
  const rememberPreStartSnapshot = React.useCallback((providerId: string) => {
    recoveryAttemptRef.current[providerId] = (recoveryAttemptRef.current[providerId] ?? 0) + 1;
    setPanelResult(undefined);
    setCompletionPending((previous) => {
      if (!(providerId in previous)) return previous;
      const next = { ...previous };
      delete next[providerId];
      return next;
    });
    preStartSnapshotRef.current[providerId] = new Set(recordsRef.current.map((record) => record.key));
  }, []);
  const startSession = React.useCallback((providerId: string, proxyUrl?: string, recovery?: OAuthRecoveryTarget) => {
    rememberPreStartSnapshot(providerId);
    return sessions.start(providerId, proxyUrl, recovery);
  }, [rememberPreStartSnapshot, sessions]);
  const startDefaultRouteSession = React.useCallback((providerId: string, recovery?: OAuthRecoveryTarget) => {
    rememberPreStartSnapshot(providerId);
    return sessions.startDefaultRoute(providerId, recovery);
  }, [rememberPreStartSnapshot, sessions]);
  const displayedRecoveryTarget = sessions.states[connectProviderId]?.recoveryTarget ?? connectRecoveryTarget;
  React.useLayoutEffect(() => {
    if (isConnectOpen !== prevConnectOpenRef.current) {
      panelOpenGenRef.current += 1;
      prevConnectOpenRef.current = isConnectOpen;
    }
    connectPanelStateRef.current = {
      open: isConnectOpen,
      openGen: panelOpenGenRef.current,
      providerId: connectProviderId,
      recoveryTarget: displayedRecoveryTarget,
    };
  }, [connectProviderId, displayedRecoveryTarget, isConnectOpen]);
  const isRecoverySupported = Boolean(displayedRecoveryTarget && records.some((record) =>
    record.fileName === displayedRecoveryTarget.name
    && record.authIndex === displayedRecoveryTarget.auth_index
    && record.file.recovery_supported,
  ));
  const sessionController = React.useMemo(
    () => ({ ...sessions, start: startSession, startDefaultRoute: startDefaultRouteSession }),
    [sessions, startDefaultRouteSession, startSession],
  );

  // Sessions outlive the drawer, so an ordinary route departure must be an
  // explicit operator decision. The browser handles hard unloads; the router
  // blocker mounts only while this route is active with pending auth (or an
  // already-blocked transition awaiting resolution) so hidden hot slots never
  // leave stale blockers registered with React Router.
  const hasPendingAuthorization = sessions.activeProviders.length > 0 || Object.values(siwcBindings.sessions).some(isSIWCPending);
  const [isBlockingDeparture, setIsBlockingDeparture] = React.useState(false);
  React.useLayoutEffect(() => {
    if (!isRouteActive) setIsBlockingDeparture(false);
  }, [isRouteActive]);
  React.useEffect(() => {
    if (!hasPendingAuthorization) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [hasPendingAuthorization]);

  React.useEffect(() => {
    if (Object.keys(completionPending).length === 0 || filesQuery.isFetching) return;
    const settled: string[] = [];
    const nextResults: Array<{ result: OAuthCompletionResult; persistedInline: boolean; panelOpenGen?: number }> = [];
    for (const [providerId, pending] of Object.entries(completionPending)) {
      if (!filesQuery.isError && filesQuery.dataUpdatedAt <= pending.startedAt) continue;
      nextResults.push({
        result: resolveOAuthCompletion(pending, records, filesQuery.isError),
        persistedInline: Boolean(pending.persistedInline),
        panelOpenGen: pending.panelOpenGen,
      });
      settled.push(providerId);
    }
    if (settled.length === 0) return;
    const panel = connectPanelStateRef.current;
    nextResults.forEach(({ result, persistedInline, panelOpenGen }) => {
      const stillSameInlinePanel = panelOpenGen !== undefined
        && panel.open
        && panel.openGen === panelOpenGen
        && panel.providerId === result.providerId
        && !panel.recoveryTarget;
      if (persistedInline) {
        if (stillSameInlinePanel) {
          setPanelResult(result);
          return;
        }
        announceCompletionRef.current(result, { allowInline: false });
        return;
      }
      announceCompletionRef.current(result, { allowInline: stillSameInlinePanel });
    });
    setCompletionPending((previous) => {
      const next = { ...previous };
      settled.forEach((providerId) => delete next[providerId]);
      return next;
    });
    settled.forEach((providerId) => delete preStartSnapshotRef.current[providerId]);
  }, [
    completionPending,
    filesQuery.dataUpdatedAt,
    filesQuery.isError,
    filesQuery.isFetching,
    records,
  ]);

  const [selectedKeys, setSelectedKeys] = React.useState<string[]>([]);
  const selectedKeySet = React.useMemo(() => new Set(selectedKeys), [selectedKeys]);
  // A choice is under way from the toolbar's button or the first pick until it is cleared; only then
  // do the credentials carry checkboxes, and a plain click on one picks it.
  const [isSelectMode, setIsSelectMode] = React.useState(false);
  const isSelecting = isSelectMode || selectedKeys.length > 0;
  /** The credential last picked without Shift, where the next Shift run starts. */
  const selectionAnchor = React.useRef<SelectionAnchor<string> | null>(null);
  const selectedRecords = React.useMemo(
    () => records.filter((record) => selectedKeySet.has(record.key) && record.canSelectForFileBatch),
    [records, selectedKeySet],
  );
  React.useEffect(() => {
    const selectableKeys = new Set(records.filter((record) => record.canSelectForFileBatch).map((record) => record.key));
    setSelectedKeys((previous) => {
      const next = previous.filter((key) => selectableKeys.has(key));
      return next.length === previous.length ? previous : next;
    });
  }, [records]);

  const selectableFilteredRecords = React.useMemo(
    () => visibleRecords.filter((record) => record.canSelectForFileBatch),
    [visibleRecords],
  );
  const hasUnselectedFilteredRecords = selectableFilteredRecords.some((record) => !selectedKeySet.has(record.key));

  const [selectedIdentity, setSelectedIdentity] = React.useState<SelectedIdentity>();
  const [drawerSection, setDrawerSection] = React.useState<DetailSection>('overview');
  const selectedRecord = selectedIdentity
    ? records.find((record) => record.key === selectedIdentity.key)
    : undefined;
  const hasSelectedRecordRef = React.useRef(Boolean(selectedRecord));
  hasSelectedRecordRef.current = Boolean(selectedRecord);
  const [ledger, setLedger] = React.useState<{
    key: string; windowId?: string; phase: 'waiting' | 'reading' | 'closing';
  }>();
  const ledgerRecord = ledger && records.find((record) => record.key === ledger.key);
  const openLedger = React.useCallback((authIndex: string, windowId?: string) => {
    if (!isRouteActiveRef.current) return;
    const record = recordsRef.current.find((entry) => entry.hasUniqueAuthIndex && entry.authIndex === authIndex);
    if (record) setLedger({ key: record.key, windowId, phase: hasSelectedRecordRef.current ? 'waiting' : 'reading' });
  }, []);
  const clearLedger = React.useCallback(() => setLedger(undefined), []);
  React.useEffect(() => {
    if (ledger && !ledgerRecord) setLedger(undefined);
  }, [ledger, ledgerRecord]);
  const siwcRecord = siwcRecordKey ? records.find((record) => record.key === siwcRecordKey) : undefined;
  React.useEffect(() => {
    if (selectedIdentity && !selectedRecord) setSelectedIdentity(undefined);
  }, [selectedIdentity, selectedRecord]);

  const [isWarmupSettingsOpen, setIsWarmupSettingsOpen] = React.useState(false);
  // Reached from one credential's warmup, the settings open at that credential's tasks.
  const [warmupTarget, setWarmupTarget] = React.useState<WarmupCredentialTarget>();
  const [isAutoPauseOpen, setIsAutoPauseOpen] = React.useState(false);
  const [isModelRulesOpen, setIsModelRulesOpen] = React.useState(false);
  const [isVertexImportOpen, setIsVertexImportOpen] = React.useState(false);
  const [isUploadOpen, setIsUploadOpen] = React.useState(false);
  const fileNames = React.useMemo(() => new Set(records.map((record) => record.fileName)), [records]);

  const onTargetGone = React.useCallback((recordKey: string) => {
    setSelectedIdentity((current) => (current?.key === recordKey ? undefined : current));

  }, []);
  const actions = useOAuthWorkspaceActions(records, selectedKeys, setSelectedKeys, onTargetGone);

  // The two polled reads are invalidated rather than refetched: a refetch of a polled query is
  // indistinguishable from its poll, so it would not raise the loading bar the reader asked for.
  const reloadWorkspace = React.useCallback(() => {
    void Promise.all([
      queryClient.invalidateQueries({ queryKey: ['management-auth-files'], exact: true }),
      queryClient.invalidateQueries({ queryKey: ['management-quota'], exact: true }),
      queryClient.invalidateQueries({ queryKey: QUERY_KEYS.warmup }),
      pluginsQuery.refetch(),
    ]);
  }, [pluginsQuery, queryClient]);

  const fleetCounts = React.useMemo(() => healthCounts(records), [records]);
  const railSummaries = React.useMemo(
    () => providerSummaries(records, sectionOrder.ordered, warmupIssues),
    [records, sectionOrder.ordered, warmupIssues],
  );
  const hiddenSelectionCount = selectedRecords.filter(
    (record) => !pagedRecords.some((pageRecord) => pageRecord.key === record.key),
  ).length;
  const eligibleFilteredRefreshCount = React.useMemo(
    () => new Set(visibleRecords.filter((record) => record.canRefreshQuota).map((record) => record.authIndex)).size,
    [visibleRecords],
  );

  const displayProviderForAuthorization = React.useCallback((providerId: string) => (
    records.find((record) => record.authorizationProviderId === providerId)?.displayProvider ?? providerId
  ), [records]);

  const hasActiveOverlay = Boolean(selectedRecord || ledgerRecord)
    || isConnectOpen
    || isUploadOpen
    || isVertexImportOpen
    || Boolean(siwcRecord)
    || isWarmupSettingsOpen
    || isAutoPauseOpen
    || isModelRulesOpen;

  const openConnect = () => {
    if (hasActiveOverlay) return;
    setConnectRecoveryTarget(undefined);
    for (const provider of Object.keys(sessions.states)) { if (!sessions.activeProviders.includes(provider)) sessions.reset(provider); }
    const selectedProvider = scopeProvider !== 'all'
      ? resolveAuthorizationProviderId(scopeProvider, choices)
      : undefined;
    setConnectProviderId(selectedProvider ?? '');
    setIsConnectOpen(true);
  };

  const openCredential = (record: OAuthWorkspaceRecord, section: DetailSection = 'overview') => {
    if (hasActiveOverlay) return;
    setDrawerSection(section);
    setSelectedIdentity({ key: record.key, name: record.fileName, authIndex: record.authIndex });
  };

  // The drawer pages through everything the filters let through, in the order on screen, and the list
  // behind it follows to the page the record is on.
  const credentialPager = recordPager(visibleRecords.map((record) => record.key), selectedRecord?.key, (key) => {
    const record = visibleRecords.find((entry) => entry.key === key);
    if (!record) return;
    setSelectedIdentity({ key: record.key, name: record.fileName, authIndex: record.authIndex });
    const target = pageOfRecord(visibleRecords, key, pageSize);
    if (target !== page) setSearch({ page: target === 1 ? null : target }, { replace: true });
  });
  const ledgerPager = ledgerRecord && !selectedRecord ? recordPager(
    visibleRecords.filter((entry) => entry.hasUniqueAuthIndex && entry.quota?.windows?.some(isEstimableQuotaWindow))
      .map((entry) => entry.key),
    ledgerRecord.key,
    (key) => {
      setLedger({ key, phase: 'reading' });
      const target = pageOfRecord(visibleRecords, key, pageSize);
      if (target !== page) setSearch({ page: target === 1 ? null : target }, { replace: true });
    },
  ) : undefined;
  const consumedCredentialKeyRef = React.useRef<string | null>(null);
  const requestedCredential = searchParams.get('credential');
  React.useEffect(() => {
    if (!requestedCredential) {
      consumedCredentialKeyRef.current = null;
      return;
    }
    // Consume at most once per navigation entry (`location.key`) so opening the drawer
    // (`hasActiveOverlay` flipping true) cannot re-run this effect before React Router's
    // transition commits and clobber the target `page` parameter.
    if (!isRouteActive || consumedCredentialKeyRef.current === location.key) return;
    let record: OAuthWorkspaceRecord | undefined;
    // An address still being looked up gives way to what was opened meanwhile, and to its draft.
    if (!hasActiveOverlay) {
      // The saved view decides which page the credential is on.
      if (!filesQuery.data || !isViewLoaded) return;
      record = records.find((entry) => entry.authIndex === requestedCredential && entry.hasUniqueAuthIndex);
      // The palette may know a credential this list is only now reading.
      if (!record && filesQuery.isFetching) return;
      // A search typed just before would otherwise land after it and hide the credential again.
      setResetSearchToken((value) => value + 1);
    }
    if (record && visibleRecords.length < records.length && !visibleRecords.includes(record)) {
      // Hidden by a filter, it would open over a list it is not in. The filters open for this visit;
      // the saved view keeps them.
      consumedCredentialKeyRef.current = location.key;
      setSearchParams(withoutListFilters(searchParams), { replace: true });
      return;
    }
    consumedCredentialKeyRef.current = location.key;
    const next = consumeOneShotIntent(searchParams);
    if (record) {
      const target = pageOfRecord(visibleRecords, record.key, pageSize);
      if (target > 1) next.set('page', String(target));
      else next.delete('page');
    }
    setSearchParams(next, { replace: true });
    if (!record) return;
    setDrawerSection('overview');
    setSelectedIdentity({ key: record.key, name: record.fileName, authIndex: record.authIndex });
  }, [filesQuery.data, filesQuery.isFetching, hasActiveOverlay, isRouteActive, isViewLoaded, location.key, pageSize, records, requestedCredential, searchParams, setSearchParams, visibleRecords]);

  const openConnectForRecord = (record: OAuthWorkspaceRecord) => {
    const providerId = record.authorizationProviderId;
    if (!providerId || choices.find((choice) => choice.id === providerId)?.pluginPageRoute) {
      toast.warning(t('omc.reauth_unavailable', { provider: record.displayProvider }));
      return;
    }
    if (!record.canEditFile) { toast.warning(t('recovery.target_changed')); return; }
    if (sessions.activeProviders.includes(providerId)) {
      const activeTarget = sessions.states[providerId]?.recoveryTarget;
      if (activeTarget?.name !== record.fileName || activeTarget?.auth_index !== record.authIndex) {
        toast.warning(t('recovery.session_conflict'));
        return;
      }
    } else {
      sessions.reset(providerId);
    }
    setConnectRecoveryTarget({ name: record.fileName, auth_index: record.authIndex });
    setSelectedIdentity(undefined);
    setConnectProviderId(providerId);
    setIsConnectOpen(true);
  };

  const closeConnect = React.useCallback(() => {
    panelOpenGenRef.current += 1;
    prevConnectOpenRef.current = false;
    connectPanelStateRef.current = {
      ...connectPanelStateRef.current,
      open: false,
      openGen: panelOpenGenRef.current,
    };
    setIsConnectOpen(false);
    setPanelResult(undefined);
  }, []);

  // Leaving the workspace must immediately close every portalled overlay and clear
  // sensitive upload/import drafts on the committed departure so even a rapid round trip
  // before the next animation frame cannot preserve unfinished credential dialogs.
  React.useLayoutEffect(() => {
    if (isRouteActive) return;
    closeConnect();
    setIsUploadOpen(false);
    setIsVertexImportOpen(false);
    setSelectedIdentity(undefined);
    setLedger(undefined);
    setSIWCRecordKey(undefined);
    setIsWarmupSettingsOpen(false);
    setIsAutoPauseOpen(false);
    setIsModelRulesOpen(false);
  }, [closeConnect, isRouteActive]);

  const revealCompletedCredential = (providerId: string, recordKey?: string) => {
    const completedRecord = recordKey
      ? records.find((record) => record.key === recordKey)
      : undefined;
    const displayProvider = completedRecord?.displayProvider
      || displayProviderForAuthorization(providerId);
    if (recordKey) {
      const providerRecords = orderBySection(
        sortOAuthWorkspaceRecords(
          records.filter((record) => record.displayProvider === displayProvider),
          queryState.sort,
        ),
        quotaColumnSorts,
        isCustomOrder ? credentialOrder.value : undefined,
        sectionOrder.ordered,
      );
      const targetPage = pageOfRecord(providerRecords, recordKey, pageSize);
      setResetSearchToken((value) => value + 1);
      setSearch({
        provider: displayProvider,
        q: null,
        status: null,
        quota: null,
        health: null,
        notice: null,
        page: targetPage > 1 ? targetPage : null,
      });
      setPendingRevealKey(recordKey);
    } else {
      setSearch({ provider: displayProvider, page: null });
    }
    closeConnect();
  };
  const revealLatestRef = React.useRef(revealCompletedCredential);
  revealLatestRef.current = revealCompletedCredential;
  const displayedResult = panelResult?.providerId === connectProviderId ? panelResult : undefined;
  const displayedCompletionFeedback = displayedResult && displayedResult.kind !== 'new'
    ? describeOAuthCompletion(displayedResult, t)
    : undefined;
  const displayedRecoveryRecordKey = displayedRecoveryTarget
    ? findCompletedCredentialRecord(records, {
      name: displayedRecoveryTarget.name,
      auth_index: displayedRecoveryTarget.auth_index,
    })?.key
    : undefined;
  const announceCompletion = (result: OAuthCompletionResult, options?: { allowInline?: boolean }) => {
    if (
      options?.allowInline !== false
      && isConnectOpen
      && connectProviderId === result.providerId
      && sessions.states[result.providerId]?.status === 'success'
    ) {
      setPanelResult(result);
      return;
    }
    const key = `omc-oauth-complete-${result.providerId}`;
    const feedback = describeOAuthCompletion(result, t);
    const actions = (
      <Button
        size="sm"
        onClick={() => {
          toast.dismiss(key);
          revealLatestRef.current(result.providerId, result.recordKey);
        }}
      >
        {t('omc.view_credentials')}
      </Button>
    );
    if (!feedback) {
      toast.success(t('omc.oauth_success_new_credential'), { key, actions });
      return;
    }
    if (feedback.tone === 'error') toast.error(feedback.title, { key, detail: feedback.detail, actions });
    else if (feedback.tone === 'warning') toast.warning(feedback.title, { key, detail: feedback.detail, actions });
    else toast.success(feedback.title, { key, detail: feedback.detail, actions });
  };
  // The effect that settles a sign-in runs before this render's handlers exist, and the action
  // must reveal against the records on screen when it is clicked, not when the toast opened.
  announceCompletionRef.current = announceCompletion;

  const quotaBodyForRecord = (record: OAuthWorkspaceRecord): React.ReactNode => {
    if (record.quota) {
      const isRefreshing = Boolean(record.authIndex && actions.busyQuotaIndexes.has(record.authIndex));
      return (
        <CredentialQuotaBody
          item={record.quota}
          credentialLabel={maskedCredentialLabel(record)}
          credentialMark={<CredentialMark credential={{ provider: record.displayProvider, hint: record.file.name }} pluginLogos={pluginLogos} size={22} />}
          nowMS={visibleNow}
          isDemo={false}
          isRefreshing={isRefreshing}
          onRefresh={() => void actions.refreshQuotaForRecord(record)}
          onRedeemCredit={(_authIndex, creditId) => actions.redeemCredit(record, creditId)}
        />
      );
    }
    const quotaMessage = record.quotaMatch === 'missing-index'
      ? t('omc.quota_missing_index')
      : record.quotaMatch === 'ambiguous-file-index' || record.quotaMatch === 'ambiguous-quota-index'
        ? t('omc.quota_ambiguous')
        : t('omc.fleet_no_reading');
    return (
      <Notice
        tone={record.quotaMatch === 'missing-quota' ? 'info' : 'warning'}
        title={quotaMessage}
        action={record.canRefreshQuota ? (
          <Button size="sm" onClick={() => void actions.refreshQuotaForRecord(record)}>
            {t('quota.btn_refresh_quota')}
          </Button>
        ) : undefined}
      />
    );
  };

  const renameCredential = useCredentialRename();
  const isPending = filesQuery.isPending && !filesQuery.data;
  const groups: CredentialGroup[] = buildCredentialSections(pagedRecords, visibleRecords, sectionOrder.ordered)
    .map((section) => ({ ...section, title: providerDisplayName(section.provider, pluginTitles) }));
  const openWarmupForRecord = (record: OAuthWorkspaceRecord) => {
    const matched = warmupByRecord.get(record.key)?.tasks.map((item) => item.task) ?? [];
    setWarmupTarget({ ...warmupTargetOf(record, maskedCredentialLabel(record)), pinnedTasks: pinnedWarmupTasks(matched) });
    setIsWarmupSettingsOpen(true);
  };
  const credentialActions: CredentialActions = {
    isBusy: (record) => actions.isRecordBusy(record),
    isFileBusy: (record) => actions.isFileBusy(record),
    isTogglingStatus: (record) => actions.isTogglingStatus(record),
    isRefreshingQuota: (record) => Boolean(record.authIndex && actions.busyQuotaIndexes.has(record.authIndex)),
    siwcBadge: (record) => siwcBadgeState(record.file, siwcBindings.sessions[siwcTargetKey(record.file)]),
    onSelect: (targets, isSelected) => {
      const keys = targets.map((record) => record.key);
      // Choosing one credential by its menu is a pick like any other: it anchors the next Shift run.
      selectionAnchor.current = targets.length === 1 ? { key: keys[0], isSelected, changed: [] } : null;
      setSelectedKeys((previous) => (isSelected
        ? Array.from(new Set([...previous, ...keys]))
        : previous.filter((key) => !keys.includes(key))));
    },
    onPick: (record, isRange) => {
      // A run follows the order the page draws: its providers in turn, each one's credentials as listed.
      const order = groups.flatMap((group) => group.records).filter((row) => row.canSelectForFileBatch).map((row) => row.key);
      const pick = pickRows(selectedKeySet, order, record.key, selectionAnchor.current, isRange);
      selectionAnchor.current = pick.anchor;
      setSelectedKeys([...pick.selected]);
    },
    onToggle: (record) => void actions.toggleOne(record),
    onDownload: (record) => actions.download(record),
    onDelete: (record) => void actions.deleteOne(record),
    onOpen: openCredential,
    onRename: (record, displayName) => renameCredential(record.file, displayName),
    onRefreshQuota: (record) => void actions.refreshQuotaForRecord(record),
    onClearCooldown: (record) => void actions.clearCooldown(record),
    onReleaseSessionAffinity: (record) => void actions.releaseSessionAffinity(record),
    onRedeemCredit: (record, creditId) => actions.redeemCredit(record, creditId),
    onReauthenticate: openConnectForRecord,
    onOpenSIWC: (record) => {
      if (hasActiveOverlay) return;
      setSIWCRecordKey(record.key);
    },
    warmup: (record) => warmupByRecord.get(record.key),
    onManageWarmup: (record) => {
      if (!hasActiveOverlay) openWarmupForRecord(record);
    },
  };
  /** A fix from the open drawer: what it can do in place it does there, the rest takes the drawer's place. */
  const fixFromDrawer = (record: OAuthWorkspaceRecord, fix: CredentialFix) => {
    switch (fix) {
      case 'refresh': void actions.refreshQuotaForRecord(record); break;
      case 'clear-cooldown': void actions.clearCooldown(record); break;
      case 'renewal': setDrawerSection('renewal'); break;
      case 'signin': openConnectForRecord(record); break;
      case 'siwc':
        setSelectedIdentity(undefined);
        setSIWCRecordKey(record.key);
        break;
      case 'warmup':
        setSelectedIdentity(undefined);
        openWarmupForRecord(record);
        break;
    }
  };

  const selectablePage = pagedRecords.filter((record) => record.canSelectForFileBatch);
  const selectedOnPage = selectablePage.filter((record) => selectedKeySet.has(record.key)).length;
  const changeScope = (provider: string) => setSearch({ provider, page: null });
  const railProps = {
    summaries: railSummaries,
    total: records.length,
    attention: fleetCounts.attention,
    warmupAttention: warmupIssues.size,
    active: scopeProvider,
    onChange: changeScope,
    onConnect: openConnect,
    pluginLogos,
    pluginTitles,
    reorder: sectionOrder.reorder,
    isOverlayBlocked: hasActiveOverlay,
    isSelectionDisabled: !isViewLoaded,
  };
  const clearSelection = () => {
    selectionAnchor.current = null;
    setSelectedKeys([]);
    setIsSelectMode(false);
  };
  const pageSelection = isSelecting && queryState.layout === 'cards' && (
    <Checkbox
      checked={selectablePage.length > 0 && selectedOnPage === selectablePage.length}
      indeterminate={selectedOnPage > 0 && selectedOnPage < selectablePage.length}
      disabled={!isViewLoaded || selectablePage.length === 0}
      onCheckedChange={(checked) => credentialActions.onSelect(selectablePage, checked)}
      aria-label={t('omc.fleet_select_page')}
      data-testid="oauth-select-page"
    >
      {t('af.select_page')}
    </Checkbox>
  );
  const allRefreshCount = new Set(records.filter((record) => record.canRefreshQuota).map((record) => record.authIndex)).size;
  const viewProps = {
    groups,
    pluginLogos,
    selectedKeys: selectedKeySet,
    isSelecting,
    nowMS: visibleNow,
    actions: credentialActions,
  };

  const modelRulesButton = (
    <Button
      icon={<BranchesOutlined />}
      disabled={actions.isOperating}
      onClick={() => {
        if (hasActiveOverlay) return;
        setIsModelRulesOpen(true);
      }}
      data-testid="oauth-model-rules"
    >
      {t('af.rules_open')}
    </Button>
  );
  const warmupButton = (
    <Button
      icon={<TimerResetOutlined />}
      onClick={() => {
        if (hasActiveOverlay) return;
        setWarmupTarget(undefined);
        setIsWarmupSettingsOpen(true);
      }}
      data-testid="oauth-warmup-settings"
    >
      {t('warmup.settings')}
    </Button>
  );
  const autoPauseButton = (
    <Button icon={<PauseCircleOutlined />} onClick={() => { if (!hasActiveOverlay) setIsAutoPauseOpen(true); }} data-testid="oauth-auto-pause-settings">
      {t('auto_pause.settings')}
    </Button>
  );
  // Signing in is how a credential usually arrives, so it is the button; a file or a Vertex key are
  // the other ways in, under its caret.
  const connectButton = (
    <ButtonGroup>
      <Button variant="primary" icon={<LoginOutlined />} onClick={openConnect}>{t('omc.connect_account')}</Button>
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <Button variant="primary" data-split-caret="" icon={<DropdownCaret />} aria-label={t('omc.fleet_add_other')} data-testid="oauth-add-menu" />
          }
        />
        <DropdownMenuContent placement="bottomRight">
          <DropdownMenuGroup>
            <DropdownMenuItem
              icon={<UploadOutlined />}
              disabled={actions.isOperating}
              onClick={() => { if (!hasActiveOverlay) setIsUploadOpen(true); }}
            >
              {t('af.upload')}
            </DropdownMenuItem>
            <DropdownMenuItem
              icon={<CloudUploadOutlined />}
              disabled={actions.isOperating}
              onClick={() => { if (!hasActiveOverlay) setIsVertexImportOpen(true); }}
            >
              {t('af.vertex_open')}
            </DropdownMenuItem>
          </DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>
    </ButtonGroup>
  );

  return (
    <div className={`terminal-page oauth-management-page ${styles.page} ${selectedKeys.length > 0 ? 'has-fleet-selection' : ''}`}>
      <PageHeader
        title={t('nav.auth_files')}
        actions={(
          <>
            {/* Disabling a model and warming windows up are routine tasks, so both entries carry words. */}
            {modelRulesButton}
            {warmupButton}
            {autoPauseButton}
            {connectButton}
          </>
        )}
        // A phone's head row holds the scope, the two settings behind a menu, and the way in.
        mobileActions={(
          <>
            <ProviderStrip {...railProps} />
            <ActionMenu>
              {modelRulesButton}
              {warmupButton}
              {autoPauseButton}
            </ActionMenu>
            {connectButton}
          </>
        )}
      />

      <OAuthSessionStrip
        sessions={sessions}
        choices={choices}
        onOpen={(providerId, recoveryTarget) => {
          if (hasActiveOverlay) return;
          setConnectRecoveryTarget(recoveryTarget);
          setConnectProviderId(providerId);
          setIsConnectOpen(true);
        }}
      />

      {diagnostics.hasIssues && (
        <Notice
          className={styles['diagnostic-bar']}
          tone="warning"
          title={t('af.status_problem')}
          description={t('omc.sync_diagnostics_desc', {
            duplicateIndexes: diagnostics.duplicateIndexes,
            duplicateFiles: diagnostics.duplicateFiles,
            missingIndexes: diagnostics.missingIndexes,
            quotaOnly: diagnostics.quotaOnly,
          })}
          action={<Button size="sm" onClick={reloadWorkspace}>{t('common.retry')}</Button>}
        />
      )}

      {filesQuery.isError && (
        <LoadFailure className={styles['diagnostic-bar']} title={t('af.error')} error={filesQuery.error} onRetry={() => void filesQuery.refetch()} />
      )}
      {quotaQuery.isError && (
        <LoadFailure className={styles['diagnostic-bar']} tone="warning" title={t('omc.quota_read_failed')} error={quotaQuery.error} onRetry={() => void quotaQuery.refetch()} />
      )}
      {warmupQuery.isError && (
        <LoadFailure className={styles['diagnostic-bar']} tone="warning" title={t('warmup.load_failed')} error={warmupQuery.error} onRetry={() => void warmupQuery.refetch()} />
      )}
      {pluginsQuery.isError && (
        <LoadFailure
          className={styles['diagnostic-bar']}
          tone="warning"
          title={t('omc.plugin_discovery_failed')}
          detail={t('omc.plugin_builtins_retained')}
          onRetry={() => void pluginsQuery.refetch()}
        />
      )}

      <div className={styles.workspace}>
        {!isPhone && <ProviderStrip {...railProps} />}
        <FleetToolbar
          pageSelection={pageSelection}
          search={searchValue}
          onSearch={setSearchValue}
          counts={scopeCounts}
          isPending={isPending}
          lens={queryState.health}
          onLens={(lens) => setSearch({ health: lens === 'all' ? null : lens, page: null })}
          status={queryState.status}
          quota={queryState.quota}
          notice={notice}
          notices={noticeOptions}
          sort={queryState.sort}
          isViewLoaded={isViewLoaded}
          onFilters={(changes) => setSearch({
            ...('status' in changes ? { status: changes.status === 'all' ? null : changes.status } : {}),
            ...('quota' in changes ? { quota: changes.quota === 'all' ? null : changes.quota } : {}),
            ...('notice' in changes ? { notice: changes.notice === 'all' ? null : changes.notice } : {}),
            page: null,
          })}
          onSort={(sort) => setSearch({ sort: sort === DEFAULT_OAUTH_SORT ? null : sort, page: null })}
          onReset={() => {
            setResetSearchToken((value) => value + 1);
            setSearch({ q: null, status: null, quota: null, sort: null, health: null, notice: null, page: null });
          }}
          layout={queryState.layout}
          onLayout={(layout) => setSearch({ layout })}
          isSelecting={isSelecting}
          onSelecting={() => {
            if (isSelecting) clearSelection();
            else setIsSelectMode(true);
          }}
          refresh={{
            filtered: eligibleFilteredRefreshCount,
            page: pagedRecords.filter((record) => record.canRefreshQuota).length,
            all: allRefreshCount,
            isBusy: actions.busyQuotaIndexes.size > 0,
            isDisabled: visibleRecords.length === 0,
            onRefresh: (scope) => void actions.refreshQuota(scope, visibleRecords, pagedRecords, records),
          }}
        />

          {isPending ? (
            <LoadingRegion>
              {queryState.layout === 'cards' ? <CardsPlaceholder count={6} /> : <ListPlaceholder rows={6} isFramed />}
            </LoadingRegion>
          ) : visibleRecords.length === 0 ? (
            <div className={styles.empty}>
              <EmptyState title={records.length === 0 ? t('af.empty_all') : t('af.empty_filter')} />
            </div>
          ) : (
            <>
              <QuotaCapacityScope isBlocked={hasActiveOverlay} onOpenLedger={openLedger}>
                {queryState.layout === 'cards'
                  ? <CredentialCards {...viewProps} />
                  : (
                    <CredentialList
                      {...viewProps}
                      onReorder={credentialOrder.loaded && !quotaDirection ? reorderCredential : undefined}
                      onReorderGroup={sectionOrder.reorder}
                    />
                  )}
              </QuotaCapacityScope>
              <div className={styles.pagination}>
                <span>{t('omc.result_count', { n: visibleRecords.length, total: records.length })}</span>
                <Select
                  value={pageSize}
                  disabled={!isViewLoaded}
                  onChange={(size) => setSearch({ page_size: size as 12 | 24 | 48, page: null })}
                  style={{ width: 110 }}
                  options={[12, 24, 48].map((size) => ({ value: size, label: t('af.page_size_n', { n: size }) }))}
                />
                <Pager
                  page={page}
                  pageSize={pageSize}
                  total={visibleRecords.length}
                  hasQuickJumper
                  onChange={(nextPage) => setSearch({ page: nextPage === 1 ? null : nextPage })}
                />
              </div>
            </>
          )}
      </div>

      {/* Batch actions dock at the foot of the view while a selection exists, over whatever is scrolled. */}
      {selectedRecords.length > 0 && (
        <div className={styles.dock}>
          <BatchActionBar
            selectedCount={selectedRecords.length}
            selectablePageCount={selectablePage.length}
            selectedPageCount={selectedOnPage}
            selectableFilteredCount={selectableFilteredRecords.length}
            canSelectFiltered={hasUnselectedFilteredRecords}
            isSelectionReady={isViewLoaded}
            onSelectFiltered={() => {
              const keys = selectableFilteredRecords.map((record) => record.key);
              selectionAnchor.current = null;
              setSelectedKeys((previous) => Array.from(new Set([...previous, ...keys])));
            }}
            hiddenCount={hiddenSelectionCount}
            isMutating={actions.isOperating}
            onSelectPage={(isSelected) => credentialActions.onSelect(selectablePage, isSelected)}
            onClearSelection={clearSelection}
            onEnable={() => actions.batchStatus(false, selectedRecords)}
            onDisable={() => actions.batchStatus(true, selectedRecords)}
            onRefresh={() => actions.batchRefresh(selectedRecords)}
            canRefresh
            onReleaseSessionAffinity={() => actions.batchReleaseSessionAffinity(selectedRecords)}
            canReleaseSessionAffinity={selectedRecords.some((record) => record.canReleaseSessionAffinity)}
            onDelete={() => actions.batchDelete(selectedRecords)}
          />
        </div>
      )}

      {isRouteActive && (hasPendingAuthorization || isBlockingDeparture) && (
        <DepartureGuard
          when={hasPendingAuthorization}
          title={t('omc.leave_active_auth_title')}
          description={t('omc.leave_active_auth_desc')}
          confirmLabel={t('omc.leave_anyway')}
          onBlockedChange={setIsBlockingDeparture}
        />
      )}

      {isRouteActive && (
        <>
          <DeferredMount isActive={isConnectOpen}>
            <OAuthConnectPanel
              open={isConnectOpen}
              choices={choices}
              selectedProviderId={connectProviderId || undefined}
              recoveryTarget={connectRecoveryTarget}
              isRecoverySupported={isRecoverySupported}
              onSelectProvider={(providerId) => { setConnectRecoveryTarget(undefined); setConnectProviderId(providerId); }}
              onClose={closeConnect}
              completionFeedback={displayedCompletionFeedback}
              onViewCredentials={(providerId) => revealCompletedCredential(
                providerId,
                displayedResult ? displayedResult.recordKey : displayedRecoveryRecordKey,
              )}
              sessions={sessionController}
            />
          </DeferredMount>

          <DeferredMount isActive={isUploadOpen}>
            <AuthJsonUploadModal
              open={isUploadOpen}
              existingNames={fileNames}
              onClose={() => setIsUploadOpen(false)}
              onChooseFiles={(files) => {
                setIsUploadOpen(false);
                actions.upload(files);
              }}
              onUploaded={actions.reloadWorkspace}
            />
          </DeferredMount>

          <DeferredMount isActive={isVertexImportOpen}>
            <VertexImportModal open={isVertexImportOpen} onClose={() => setIsVertexImportOpen(false)} onImported={actions.reloadWorkspace} />
          </DeferredMount>

          <DeferredMount isActive={Boolean(selectedRecord)}>
            <AuthFileDetailDrawer
              file={selectedRecord?.file ?? null}
              pager={credentialPager}
              record={selectedRecord?.key}
              open={Boolean(selectedRecord)}
              isSuspended={Boolean(ledgerRecord)}
              afterOpenChange={(isOpen) => {
                if (!isOpen && ledger?.phase === 'waiting') setLedger({ ...ledger, phase: 'reading' });
              }}
              onClose={() => setSelectedIdentity(undefined)}
              onSaved={() => {
                void Promise.all([
                  queryClient.invalidateQueries({ queryKey: ['management-auth-files'] }),
                  queryClient.invalidateQueries({ queryKey: QUERY_KEYS.quota }),
                  queryClient.invalidateQueries({ queryKey: QUERY_KEYS.trendsQuota }),
                  queryClient.invalidateQueries({ queryKey: ['management-overview'] }),
                ]);
              }}
              onDownload={() => {
                const latest = selectedRecord
                  ? recordsRef.current.find((record) => record.key === selectedRecord.key)
                  : undefined;
                if (latest) actions.download(latest);
              }}
              onRecover={selectedRecord ? () => openConnectForRecord(selectedRecord) : undefined}
              initialSection={drawerSection}
              canEdit={Boolean(selectedRecord?.canEditFile)}
              provider={selectedRecord?.displayProvider}
              autoPauseSupported={selectedRecord?.quota?.capabilities?.auto_pause_supported}
              pluginLogos={pluginLogos}
              quotaContent={selectedRecord && (
                <QuotaCapacityScope isBlocked={Boolean(ledgerRecord)} onOpenLedger={openLedger}>
                  {quotaBodyForRecord(selectedRecord)}
                </QuotaCapacityScope>
              )}
              facts={selectedRecord ? credentialFacts(selectedRecord, credentialActions, visibleNow, t) : undefined}
              onFix={selectedRecord ? (fix) => fixFromDrawer(selectedRecord, fix) : undefined}
            />
          </DeferredMount>

          {ledgerRecord && ledger && ledger.phase !== 'waiting' && (
            <LazyQuotaLedgerDrawer
              open={ledger.phase === 'reading'}
              onClose={() => setLedger({ ...ledger, phase: 'closing' })}
              afterOpenChange={(isOpen) => { if (!isOpen) setLedger(undefined); }}
              onLoadError={clearLedger}
              owner={{
                authIndex: ledgerRecord.authIndex!,
                credentialName: maskedCredentialLabel(ledgerRecord),
                mark: <CredentialMark credential={{ provider: ledgerRecord.displayProvider, hint: ledgerRecord.file.name }} pluginLogos={pluginLogos} size={20} />,
              }}
              provider={providerDisplayName(ledgerRecord.displayProvider, pluginTitles)}
              plan={quotaPlanLabel(ledgerRecord.quota?.plan, t)}
              windows={ledgerRecord.quota?.windows?.filter(isEstimableQuotaWindow) ?? []}
              initialWindowId={ledger.windowId}
              pager={ledgerPager}
              record={selectedRecord ? undefined : ledgerRecord.key}
            />
          )}

          <DeferredMount isActive={Boolean(siwcRecord)}>
            <SIWCDialog file={siwcRecord?.file} canEdit={Boolean(siwcRecord?.canEditFile)} bindings={siwcBindings} onClose={() => setSIWCRecordKey(undefined)} />
          </DeferredMount>
          <DeferredMount isActive={isWarmupSettingsOpen}>
            <WarmupSettingsDrawer open={isWarmupSettingsOpen} target={warmupTarget} onClose={() => setIsWarmupSettingsOpen(false)} />
          </DeferredMount>
          <DeferredMount isActive={isAutoPauseOpen}>
            <QuotaAutoPauseDrawer
              open={isAutoPauseOpen}
              onClose={() => setIsAutoPauseOpen(false)}
              records={records}
              nowMS={visibleNow}
              pluginLogos={pluginLogos}
              onResumeCredential={actions.resumeOne}
            />
          </DeferredMount>
          <DeferredMount isActive={isModelRulesOpen}>
            <OAuthModelRulesDrawer
              open={isModelRulesOpen}
              onClose={() => setIsModelRulesOpen(false)}
              initialProvider={scopeProvider === 'all' ? undefined : scopeProvider}
              onSaved={() => {
                void Promise.all([
                  invalidateQueriesSilently(queryClient, { queryKey: ['auth-file-models'] }),
                  invalidateQueriesSilently(queryClient, { queryKey: QUERY_KEYS.modelSquare }),
                  invalidateQueriesSilently(queryClient, { queryKey: ['management-overview'] }),
                ]);
              }}
              providerOptions={providerOptions.filter((provider) => provider !== 'all')}
              pluginLogos={pluginLogos}
              pluginTitles={pluginTitles}
            />
          </DeferredMount>
        </>
      )}
    </div>
  );
};
