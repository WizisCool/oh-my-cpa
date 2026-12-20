import React from 'react';
import { Popover, PopoverContent, PopoverTrigger } from '@/shared/components/ui/popover';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { useBlocker } from 'react-router-dom';
import { cn } from '@/shared/lib/utils';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError, apiErrorCode, describeError } from '../../shared/api/client';
import { DEFAULT_SWR_STALE_TIME_MS } from '../../shared/api/queryKeys';
import { useIsRouteActive, useIsRoutePollingActive } from '../../shared/performance/routeContract';
import { useT } from '../../shared/i18n';
import type { MessageKey, TFunc } from '../../shared/i18n/catalog';
import { AppModal } from '../../shared/components/common/AppModal';
import { PageHeader } from '../../shared/components/common/PageHeader';
import { RoutingSkeleton } from '../../shared/components/common/PageLoading';
import { SearchSelect } from '../../shared/components/common/SearchSelect';
import { EmptyState } from '../../shared/components/common/EmptyState';
import { ConfigDirtyBar } from '../config/components/ConfigDirtyBar';
import { ModelMark } from '../../shared/components/ModelMark';
import { renderFacetOption } from '../usage/components/RequestFacetMark';
import { LoadFailure, Notice, useConfirmModal, useToast } from '../../shared/components/feedback';
import { useProviderBranding } from '../../shared/hooks/useProviderBranding';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import {
  isValidCooldownStatusCode,
  routingMemberAffinitySelectors,
  type RoutingBoard,
  type RoutingMember,
  type RoutingOutcome,
  type RoutingPlanRequest,
  type RoutingSettingKey,
  type SessionAffinityReleaseSelector,
} from '../../shared/types/routing';
import type { ManagementAuthFile } from '../../shared/types/managementAuthFile';
import {
  diffPlan,
  draftFromBoard,
  moveMember,
  resolveRoute,
  splitMember,
  stepMember,
  tierIndexOf,
  type RoutingChange,
  type RoutingDraft,
  type RoutingDropTarget,
  type RoutingTier,
} from '../../shared/types/routingPlan';
import { PolicyStrip } from './PolicyStrip';
import { TierLadder, type MemberLabel } from './TierLadder';
import { maskCredentialIdentities } from '../../shared/types/usageEventIdentity';
import { maskEmailAddresses } from '../../shared/utils/maskAccount';
import styles from './RoutingPage.module.css';

const renderModelMark = (_key: string, model: string) => <ModelMark model={model} size={16} />;

export const ROUTING_QUERY_KEY = ['management-routing'] as const;
const ROUTING_MODELS_QUERY_KEY = ['management-routing-models'] as const;

const SETTING_LABELS: Record<RoutingSettingKey, MessageKey> = {
  strategy: 'orch.strategy',
  session_affinity: 'cfg.f_affinity',
  session_affinity_ttl: 'cfg.f_affinity_ttl',
  request_retry: 'cfg.request_retry',
  max_retry_credentials: 'cfg.max_retry_credentials',
  max_retry_interval: 'cfg.max_retry_interval',
  disable_cooling: 'cfg.f_disable_cooling',
  transient_error_cooldown_seconds: 'cfg.f_transient_cooldown',
  cooldown_status_code: 'cfg.f_cooldown_status_code',
};

const RESULT_GROUPS: Record<string, MessageKey> = {
  failed: 'orch.result_failed',
  uncertain: 'orch.result_uncertain',
  not_attempted: 'orch.result_not_attempted',
};

function describeValue(t: TFunc, value: unknown): string {
  if (value === null || value === undefined || value === '') return t('orch.value_default');
  if (typeof value === 'boolean') return t(value ? 'orch.value_on' : 'orch.value_off');
  return String(value);
}

function describeSettingValue(t: TFunc, field: string | undefined, value: unknown): string {
  if (field === 'cooldown_status_code' && value === 0) {
    return t('orch.value_default_code', { code: 429 });
  }
  return describeValue(t, value);
}

function describeChange(t: TFunc, change: RoutingChange, displayName: (key: string) => string): string {
  if (change.kind === 'setting') {
    const from = describeSettingValue(t, change.field, change.from);
    const to = describeSettingValue(t, change.field, change.to);
    return t('orch.change_setting', { name: t(SETTING_LABELS[change.field as RoutingSettingKey]), from, to });
  }
  const from = describeValue(t, change.from);
  const to = describeValue(t, change.to);
  return t(change.kind === 'priority' ? 'orch.change_priority' : 'orch.change_weight', { name: displayName(change.key), from, to });
}

/**
 * CPA's priority tiers as one arrangement.
 *
 * Every move, weight and setting is a local draft until it is applied as one plan against the
 * revision it was arranged on. A background read that finds the board changed underneath a draft
 * keeps the draft and says so; applying it then is refused rather than written over the other
 * change.
 */
export function RoutingPage() {
  const branding = useProviderBranding();
  const t = useT();
  const toast = useToast();
  const modal = useConfirmModal();
  const queryClient = useQueryClient();
  const isPhone = useIsPhoneViewport();
  const isRouteActive = useIsRouteActive();
  const isPollingActive = useIsRoutePollingActive();

  const freshFetchCountRef = React.useRef(0);
  const [isAwaitingReadback, setIsAwaitingReadback] = React.useState(false);
  const boardQuery = useQuery({
    queryKey: ROUTING_QUERY_KEY,
    queryFn: (context) => (
      // Explicit post-write/manual fresh readbacks must never consume AbortSignal so leaving
      // the route mid-readback cannot cancel and revert to cached pre-write data.
      freshFetchCountRef.current > 0
        ? api.getRouting({ fresh: true })
        : api.getRouting({ signal: context.signal })
    ),
    staleTime: DEFAULT_SWR_STALE_TIME_MS,
    subscribed: isPollingActive || isAwaitingReadback,
  });
  const [baseline, setBaseline] = React.useState<RoutingBoard | null>(() => boardQuery.data ?? null);
  const [draft, setDraft] = React.useState<RoutingDraft | null>(() => (boardQuery.data ? draftFromBoard(boardQuery.data) : null));
  const [cooldownStatusDraft, setCooldownStatusDraft] = React.useState<string | null>(null);
  const [landedKey, setLandedKey] = React.useState<string | null>(null);
  const [announcement, setAnnouncement] = React.useState('');
  const [lensModel, setLensModel] = React.useState<string | undefined>(undefined);
  const [isReleaseSessionOpen, setIsReleaseSessionOpen] = React.useState(false);
  const [releaseSessionId, setReleaseSessionId] = React.useState('');
  const pageRef = React.useRef<HTMLDivElement>(null);
  const updateDirtyHeight = React.useCallback((height: number) => {
    pageRef.current?.style.setProperty('--routing-dirty-height', `${height}px`);
  }, []);

  const diff = React.useMemo(() => (baseline && draft ? diffPlan(baseline, draft) : null), [baseline, draft]);
  const hasCooldownStatusDraft = cooldownStatusDraft !== null;
  const isDirty = Boolean((diff && diff.changes.length > 0) || hasCooldownStatusDraft);
  const latest = boardQuery.data;
  const hasRemoteChange = Boolean(latest && baseline && latest.revision !== baseline.revision);

  // A fresh read replaces the arrangement only while nothing is drafted on top of it. Whether a
  // draft exists is read at the moment the read arrives, not followed: discarding a draft must not
  // by itself re-adopt an older read.
  const isDirtyRef = React.useRef(isDirty);
  isDirtyRef.current = isDirty;
  const isAwaitingReadbackRef = React.useRef(isAwaitingReadback);
  isAwaitingReadbackRef.current = isAwaitingReadback;
  React.useEffect(() => {
    if (latest && latest !== baseline && !isDirtyRef.current && !isAwaitingReadbackRef.current) {
      setBaseline(latest);
      setDraft(draftFromBoard(latest));
      setCooldownStatusDraft(null);
      setIsAwaitingReadback(false);
    }
  }, [latest, baseline]);

  const modelsQuery = useQuery({
    queryKey: ROUTING_MODELS_QUERY_KEY,
    queryFn: ({ signal }) => api.getRoutingModels(signal),
    staleTime: 30_000,
    subscribed: isPollingActive,
  });
  // A credential's board name is the gateway's label for it, which may be the account itself. The
  // auth-file read supplies the identities to mask out of that name, as every other surface that
  // names a credential does; the board stays the same for every reader, the Agent included.
  const authFilesQuery = useQuery({
    queryKey: ['management-auth-files'],
    queryFn: () => api.getManagementAuthFiles(),
    staleTime: 60_000,
    subscribed: isPollingActive,
  });
  const credentialFiles = React.useMemo(() => {
    const byName = new Map<string, ManagementAuthFile>();
    for (const file of authFilesQuery.data?.files ?? []) {
      if (file.name) byName.set(file.name, file);
    }
    return byName;
  }, [authFilesQuery.data]);
  const modelOptions = React.useMemo(() => {
    const names = new Set<string>();
    for (const models of Object.values(modelsQuery.data?.models ?? {})) {
      for (const model of models) names.add(model);
    }
    // Each model leads with its maker's mark, drawn as the request filters and the dashboard draw it;
    // the search still reads the plain name in `title`.
    return [...names].sort().map((name) => ({
      value: name,
      title: name,
      label: renderFacetOption(renderModelMark, 'model', { value: name, label: name }),
    }));
  }, [modelsQuery.data]);

  const members = React.useMemo(() => new Map((baseline?.members ?? []).map((member) => [member.key, member])), [baseline]);
  // A credential whose name repeats an identity the file reports is printed masked, with the full
  // name one click away on its card; a name that repeats nothing is printed whole and is no toggle.
  const labels = React.useMemo(() => {
    const shown = new Map<string, MemberLabel>();
    for (const member of baseline?.members ?? []) {
      if (member.kind !== 'credential') continue;
      // The credential's own identities mask first, keeping a prefix the name carries; an address
      // the name still holds is masked from the name itself, so a pending or failed auth-file read
      // cannot publish one.
      const masked = maskEmailAddresses(maskCredentialIdentities(member.name, credentialFiles.get(member.id)));
      if (masked !== member.name) shown.set(member.key, { masked, full: member.name });
    }
    return shown;
  }, [baseline, credentialFiles]);
  const displayName = React.useCallback(
    (key: string) => labels.get(key)?.masked ?? members.get(key)?.name ?? key,
    [labels, members],
  );
  // The route is always drawn; a chosen model narrows it once the members' models are read.
  const lens = React.useMemo(
    () => (lensModel && modelsQuery.data ? { model: lensModel, models: modelsQuery.data } : null),
    [lensModel, modelsQuery.data],
  );
  const preview = React.useMemo(() => (baseline && draft ? resolveRoute(baseline, draft, lens) : null), [baseline, draft, lens]);

  const adopt = React.useCallback((board: RoutingBoard) => {
    setBaseline(board);
    setDraft(draftFromBoard(board));
    setCooldownStatusDraft(null);
    setIsAwaitingReadback(false);
    queryClient.setQueryData(ROUTING_QUERY_KEY, board);
  }, [queryClient]);

  const rearrange = (key: string, next: (tiers: RoutingTier[]) => RoutingTier[]) => {
    if (!draft || !baseline || applyMutation.isPending || isAwaitingReadback) return;
    const tiers = next(draft.tiers);
    if (tiers.map((tier) => tier.memberKeys.join()).join('|') === draft.tiers.map((tier) => tier.memberKeys.join()).join('|')) return;
    const arrangement = { ...draft, tiers };
    if (!diffPlan(baseline, arrangement)) {
      toast.warning(t('orch.priority_conflict'));
      return;
    }
    setDraft(arrangement);
    setLandedKey(key);
    setAnnouncement(t('orch.moved', { name: displayName(key), n: tierIndexOf(tiers, key) + 1 }));
  };

  const refetchFreshBoard = React.useCallback(async () => {
    // Keep freshness enabled across every automatic retry attempt of this refetch
    // so a transient failure on attempt 1 cannot retry against a cached projection.
    freshFetchCountRef.current += 1;
    try {
      return await boardQuery.refetch({ cancelRefetch: true });
    } finally {
      freshFetchCountRef.current -= 1;
    }
  }, [boardQuery]);

  const applyMutation = useMutation({
    mutationFn: (plan: RoutingPlanRequest) => api.patchRouting(plan),
    onMutate: () => queryClient.cancelQueries({ queryKey: ROUTING_QUERY_KEY }),
    onSuccess: async (outcome: RoutingOutcome) => {
      void queryClient.invalidateQueries({ queryKey: ['management-providers'] });
      void queryClient.invalidateQueries({ queryKey: ['management-providers-sanitized'] });
      void queryClient.invalidateQueries({ queryKey: ['management-auth-files'] });
      void queryClient.invalidateQueries({ queryKey: ['management-identity-directory'] });
      if (outcome.board) {
        await queryClient.cancelQueries({ queryKey: ROUTING_QUERY_KEY });
        adopt(outcome.board);
      } else {
        // A submitted plan is no longer a safe baseline. Keep editing and another apply blocked
        // until a successful read confirms what landed, even when that read initially fails.
        setIsAwaitingReadback(true);
        const readback = await refetchFreshBoard();
        if (readback.isSuccess && readback.data) adopt(readback.data);
      }
      if (outcome.is_complete) {
        toast.success(t('orch.applied'));
        return;
      }
      toast.warning(t('orch.partial'), {
        items: outcome.results
          .filter((result) => result.status !== 'applied')
          .map((result) => ({
            name: result.key === 'settings' ? t('orch.settings_target') : displayName(result.key),
            group: t(RESULT_GROUPS[result.status] ?? 'orch.result_failed'),
          })),
      });
    },
    onError: (error) => {
      const code = error instanceof ApiError ? (error.data as { code?: string } | undefined)?.code : undefined;
      if (code === 'routing_conflict') {
        toast.error(t('orch.conflict'), {
          key: 'routing-conflict',
          actions: <Button size="sm" onClick={() => { toast.dismiss('routing-conflict'); void reload(); }}>{t('orch.reload')}</Button>,
        });
        return;
      }
      toast.error(t('orch.apply_failed'), { error });
    },
  });

  const isAffinityUnsupportedError = (error: unknown) => (
    apiErrorCode(error) === 'session_affinity_release_unsupported' || (error instanceof ApiError && error.status === 501)
  );

  const releaseAffinityMutation = useMutation({
    mutationFn: async (selectors: SessionAffinityReleaseSelector[]) => {
      let removed = 0;
      let active = false;
      let succeeded = 0;
      let failed = 0;
      let firstError: unknown = null;
      for (let index = 0; index < selectors.length; index += 1) {
        try {
          const result = await api.releaseSessionAffinity(selectors[index]!);
          removed += result.removed;
          if (result.active) active = true;
          succeeded += 1;
        } catch (error) {
          if (isAffinityUnsupportedError(error)) {
            if (succeeded === 0) throw error;
            failed += selectors.length - index;
            if (firstError === null) firstError = error;
            break;
          }
          failed += 1;
          if (firstError === null) firstError = error;
        }
      }
      if (succeeded === 0 && firstError !== null) {
        throw firstError;
      }
      return { removed, active, failed, firstError };
    },
    onSuccess: ({ removed, active, failed, firstError }) => {
      if (failed > 0) {
        toast.warning(t('orch.affinity_release_partial', {
          n: removed,
          failed,
          msg: describeError(firstError),
        }));
        return;
      }
      if (!active) {
        toast.info(t('orch.affinity_release_inactive'));
      } else if (removed > 0) {
        toast.success(t('orch.affinity_release_success', { n: removed }));
      } else {
        toast.info(t('orch.affinity_release_none'));
      }
    },
    onError: (error) => {
      if (isAffinityUnsupportedError(error)) {
        toast.error(t('orch.affinity_release_unsupported'));
        return;
      }
      toast.error(t('orch.affinity_release_failed', { msg: describeError(error) }));
    },
  });

  const handleReleaseMemberAffinity = React.useCallback((member: RoutingMember) => {
    const selectors = routingMemberAffinitySelectors(member);
    if (selectors.length === 0 || releaseAffinityMutation.isPending) return;
    releaseAffinityMutation.mutate(selectors);
  }, [releaseAffinityMutation]);

  const handleReleaseSessionSubmit = React.useCallback(() => {
    const sessionId = releaseSessionId.trim();
    if (!sessionId || releaseAffinityMutation.isPending) return;
    releaseAffinityMutation.mutate([{ session_id: sessionId }], {
      onSuccess: () => {
        setReleaseSessionId('');
        setIsReleaseSessionOpen(false);
      },
    });
  }, [releaseAffinityMutation, releaseSessionId]);

  const reload = async () => {
    const result = await refetchFreshBoard();
    if (result.isSuccess && result.data) adopt(result.data);
  };

  const isEditingDisabled = applyMutation.isPending || isAwaitingReadback;
  const shouldProtectDraft = isRouteActive && (isDirty || isEditingDisabled);
  const [isBlockingDeparture, setIsBlockingDeparture] = React.useState(false);
  React.useEffect(() => {
    if (!isRouteActive) {
      setIsBlockingDeparture(false);
      setIsReleaseSessionOpen(false);
    }
  }, [isRouteActive]);
  const handleConfirmLeave = React.useCallback(() => {
    // When awaiting post-write readback, keep the readback guard active until a
    // replacement read succeeds, then adopt that board so returning does not stay stuck.
    if (isAwaitingReadback) {
      void refetchFreshBoard().then((result) => {
        if (result.isSuccess && result.data) adopt(result.data);
      });
      return;
    }
    if (latest) adopt(latest);
  }, [adopt, isAwaitingReadback, latest, refetchFreshBoard]);
  React.useEffect(() => {
    if (!shouldProtectDraft) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [shouldProtectDraft]);

  // Until the board is read and its draft seeded, the real head and the board's workspace.
  const loadingFrame = (
    <div className="terminal-page terminal-page-stack" data-testid="routing-page">
      <PageHeader title={t('orch.title')} />
      <RoutingSkeleton hasHeader={false} />
    </div>
  );
  if (boardQuery.isPending && !baseline) return loadingFrame;
  if (boardQuery.isError && !baseline) {
    return (
      <div className="terminal-page terminal-page-stack" data-testid="routing-page">
        <PageHeader title={t('orch.title')} />
        <LoadFailure title={t('orch.load_failed')} error={boardQuery.error} onRetry={() => void reload()} />
      </div>
    );
  }
  if (!baseline || !draft || !preview) return loadingFrame;
  if (!diff) {
    return <Notice tone="warning" title={t('orch.priority_conflict')} />;
  }

  const review = (
    <Popover>
      <PopoverTrigger render={<Button size="sm" variant="link">{t('orch.review')}</Button>} />
      <PopoverContent placement="topLeft">
        <ul className={styles['review']}>
          {diff.changes.map((change, index) => <li key={index}>{describeChange(t, change, displayName)}</li>)}
        </ul>
      </PopoverContent>
    </Popover>
  );

  const hasInvalidCooldownStatus = hasCooldownStatusDraft || Boolean(
    diff?.request.settings?.cooldown_status_code !== undefined
    && !isValidCooldownStatusCode(draft.settings.cooldown_status_code),
  );
  const changeCount = diff.changes.length + (hasCooldownStatusDraft && diff.request.settings?.cooldown_status_code === undefined ? 1 : 0);
  const saveDisabledReason = isAwaitingReadback
    ? t('orch.readback_pending')
    : hasInvalidCooldownStatus
      ? t('cfg.f_cooldown_status_code_err_range')
      : undefined;

  return (
    <div ref={pageRef} className={cn('terminal-page terminal-page-stack', isDirty && styles['has-dirty-bar'])} data-testid="routing-page">
      <PageHeader title={t('orch.title')} />
      {isAwaitingReadback && !boardQuery.isFetching && (
        <LoadFailure tone="warning" title={t('orch.readback_pending')} error={boardQuery.error} onRetry={() => void reload()} />
      )}
      {hasRemoteChange && isDirty && !isAwaitingReadback && (
        <Notice tone="warning" title={t('orch.remote_change')} action={<Button size="sm" onClick={() => void reload()}>{t('orch.reload')}</Button>} />
      )}
      {baseline.partial.length > 0 && (
        <Notice tone="warning" title={t('orch.partial_board', { sources: baseline.partial.join(', ') })} />
      )}
      <div className={styles['workspace']}>
        {baseline.members.length === 0 ? (
          <EmptyState title={t('orch.empty')} description={t('orch.empty_desc')} />
        ) : (
          <section className={styles['board']} aria-label={t('orch.board')}>
            <TierLadder branding={branding}
              tiers={draft.tiers}
              members={members}
              labels={labels}
              tierPriorities={diff.tierPriorities}
              strategy={draft.settings.strategy}
              weights={draft.weights}
              preview={preview}
              isLens={lens !== null}
              canDrag={!isPhone && !isEditingDisabled}
              disabled={isEditingDisabled}
              landedKey={landedKey}
              entry={(
                <SearchSelect
                  label={t('orch.lens')}
                  className={styles['lens']}
                  value={lensModel}
                  placeholder={t('orch.lens_placeholder')}
                  showSearch={{ optionFilterProp: 'title' }}
                  allowClear
                  loading={modelsQuery.isFetching}
                  options={modelOptions}
                  onChange={(value) => setLensModel((value as string | undefined) || undefined)}
                />
              )}
              exit={draft.settings.request_retry > 0 ? t('orch.exit_retry', { rounds: draft.settings.request_retry }) : t('orch.exit_now')}
              onMove={(key, target: RoutingDropTarget) => rearrange(key, (tiers) => moveMember(tiers, key, target))}
              onStep={(key, direction) => rearrange(key, (tiers) => stepMember(tiers, key, direction))}
              onSplit={(key, side) => rearrange(key, (tiers) => splitMember(tiers, key, side))}
              onWeights={(key, weights) => setDraft({ ...draft, weights: { ...draft.weights, [key]: weights } })}
              onReleaseAffinity={handleReleaseMemberAffinity}
              isReleasingAffinity={releaseAffinityMutation.isPending}
            />
            {modelsQuery.isError && (
              <LoadFailure tone="warning" title={t('orch.lens_failed')} error={modelsQuery.error} onRetry={() => void modelsQuery.refetch()} />
            )}
            {lens && preview.steps.length === 0 && (
              <p className={styles['lens-note']}>{t('orch.lens_none')}</p>
            )}
            <div className="sr-only" aria-live="polite">{announcement}</div>
          </section>
        )}
        <aside className={styles['aside']}>
          <PolicyStrip
            settings={draft.settings}
            cooldownStatusDraft={cooldownStatusDraft}
            onCooldownStatusDraftChange={setCooldownStatusDraft}
            disabled={isEditingDisabled}
            onChange={(settings) => setDraft({ ...draft, settings })}
            onOpenReleaseSession={() => setIsReleaseSessionOpen(true)}
          />
        </aside>
      </div>
      <AppModal
        open={isRouteActive && isReleaseSessionOpen}
        size="small"
        title={t('orch.release_session_title')}
        description={t('orch.release_session_desc')}
        okText={t('orch.release_affinity')}
        cancelText={t('common.cancel')}
        confirmLoading={releaseAffinityMutation.isPending}
        okButtonProps={{ disabled: releaseSessionId.trim() === '' }}
        onOk={handleReleaseSessionSubmit}
        onCancel={() => {
          if (releaseAffinityMutation.isPending) return;
          setIsReleaseSessionOpen(false);
        }}
      >
        <div className={styles['session-release-field']}>
          <label htmlFor="routing-release-session-id" className={styles['policy-label']}>
            {t('orch.release_session_id_label')}
          </label>
          <Input
            id="routing-release-session-id"
            value={releaseSessionId}
            placeholder={t('orch.release_session_id_placeholder')}
            disabled={releaseAffinityMutation.isPending}
            onChange={(event) => setReleaseSessionId(event.target.value)}
            onPressEnter={() => {
              if (releaseSessionId.trim() !== '') {
                handleReleaseSessionSubmit();
              }
            }}
          />
        </div>
      </AppModal>
      <ConfigDirtyBar
        isDirty={isDirty}
        isSaving={applyMutation.isPending}
        disabled={isAwaitingReadback || hasInvalidCooldownStatus}
        disabledReason={saveDisabledReason}
        isDiscardDisabled={isAwaitingReadback}
        onHeightChange={updateDirtyHeight}
        label={t('orch.changes', { n: changeCount })}
        extra={diff.changes.length > 0 ? review : undefined}
        confirmTitle={t('orch.confirm_title')}
        confirmDescription={t('orch.confirm_desc')}
        onSave={() => applyMutation.mutate({ revision: baseline.revision, ...diff.request })}
        onDiscard={() => latest && adopt(latest)}
      />
      {isRouteActive && (shouldProtectDraft || isBlockingDeparture) && (
        <RoutingDepartureBlocker
          when={shouldProtectDraft}
          modal={modal}
          t={t}
          onConfirmLeave={handleConfirmLeave}
          onBlockedChange={setIsBlockingDeparture}
        />
      )}
    </div>
  );
}

function RoutingDepartureBlocker({
  when,
  modal,
  t,
  onConfirmLeave,
  onBlockedChange,
}: {
  when: boolean;
  modal: ReturnType<typeof useConfirmModal>;
  t: ReturnType<typeof useT>;
  onConfirmLeave: () => void;
  onBlockedChange: (blocked: boolean) => void;
}) {
  const dismissedRef = React.useRef(false);
  const routeBlocker = useBlocker(({ currentLocation, nextLocation }) => (
    when && !dismissedRef.current && currentLocation.pathname !== nextLocation.pathname
  ));
  const isBlocked = routeBlocker.state === 'blocked';
  React.useEffect(() => {
    onBlockedChange(isBlocked);
    return () => onBlockedChange(false);
  }, [isBlocked, onBlockedChange]);
  React.useEffect(() => {
    if (routeBlocker.state !== 'blocked') return;
    const confirmation = modal.confirm({
      title: t('orch.leave_title'),
      content: t('orch.leave_desc'),
      okText: t('orch.leave_confirm'),
      cancelText: t('common.cancel'),
      onOk: () => {
        onConfirmLeave();
        dismissedRef.current = true;
        routeBlocker.proceed();
      },
      onCancel: () => routeBlocker.reset(),
    });
    return () => confirmation.destroy();
  }, [modal, onConfirmLeave, routeBlocker, t]);
  return null;
}

export default RoutingPage;
