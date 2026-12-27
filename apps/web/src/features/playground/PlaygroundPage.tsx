import React from 'react';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/shared/components/ui/dropdown-menu';
import { Button } from '@/shared/components/ui/button';
import type { AssistantRuntime } from '@assistant-ui/react';
import { ThreadPrimitive } from '@assistant-ui/react';
import { useQuery } from '@tanstack/react-query';
import { Link, useNavigate } from 'react-router-dom';
import { cn } from '@/shared/lib/utils';
import { api } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { DownloadOutlined, LayoutOutlined, MessageOutlined, PlayCircleOutlined } from '../../shared/components/icons';
import { AssistantThread } from '../../shared/components/workspace/AssistantThread';
import { ModelMark } from '../../shared/components/workspace/ModelMark';
import type { ModelCatalogueFacts } from '../../shared/components/workspace/TargetChip';
import { WorkspaceLayout } from '../../shared/components/workspace/WorkspaceLayout';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { readRecentModels, rememberRecentModel } from '../../shared/components/workspace/recentModels';
import { exportFileName } from '../agent/conversation/export';
import { PRICING_QUERY_KEYS } from '../pricing/components/pricingQueries';
import { useConversationExport } from '../../shared/components/workspace/useConversationExport';
import { saveBlob } from '../../shared/utils/download';
import { useKeyedPreference } from '../../shared/hooks/usePreference';
import { useIsRouteActive, useIsRoutePollingActive } from '../../shared/performance/routeContract';
import { NARROW_VIEWPORT_QUERY } from '../../shared/hooks/useIsNarrowViewport';
import { useI18n } from '../../shared/i18n';
import { getAppConfig } from '../../shared/types/config';
import { isDemoMode } from '../../shared/types/demoMode';
import { useDemoArrivalToast } from '../../shared/components/common/DemoNotice';
import { gatewayCallPointOf } from '../../shared/types/gatewayModels';
import { referenceContextWindow } from '../../shared/types/modelSquare';
import type { ClientAPIKeyItem } from '../../shared/types/providers';
import { failureCode } from './api';
import { playgroundErrorKey } from './errors';
import type { PlaygroundErrorAction } from './errors';
import { InspectPanel } from './InspectPanel';
import { SetupPanel } from './SetupPanel';
import { PlaygroundComposerArea } from './PlaygroundComposerArea';
import { PlaygroundMessage, PlaygroundTurnContext } from './PlaygroundTurn';
import type { PlaygroundTurnActions } from './PlaygroundTurn';
import { PlaygroundImageAdapter } from './attachments';
import { PlaygroundRuntimeProvider } from './runtime';
import { RerunDialog } from './RerunDialog';
import {
  buildChatRequest, buildHistory, createID, DEFAULT_PLAYGROUND_ENDPOINT, DEFAULT_PLAYGROUND_PARAMETERS, DEFAULT_PLAYGROUND_SESSION,
  endpointOf, hasOmittedImage, MAX_REQUEST_BYTES, parametersFromSession, parsePlaygroundSession, playgroundUserAgent,
  PLAYGROUND_SESSION_PREFERENCE, readCustomBody, rerunTurn, sessionDocument, usageLink, utf8ByteLength,
} from './state';
import type { Content, Message, PlaygroundEndpoint, PlaygroundParameters, PlaygroundSession, PlaygroundTarget, Turn } from './state';
import {
  DEFAULT_PLAYGROUND_PRESETS, matchingPreset, parametersFromPreset, parsePlaygroundPresets, PLAYGROUND_PRESETS_PREFERENCE,
  presetFromParameters, withoutPreset, withPreset,
} from './presets';
import type { PlaygroundPreset } from './presets';
import { usePlaygroundRun } from './usePlaygroundRun';
import styles from './PlaygroundPage.module.css';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { LoadFailure, Notice, useToast } from '../../shared/components/feedback';
import { Tooltip } from '../../shared/components/common/Tooltip';

/**
 * How long the stored session waits for edits to settle before it is written.
 *
 * The document carries the whole bounded conversation, so writing it on every keystroke in the
 * system prompt would send the transcript to the server once per character.
 */
const PERSIST_DEBOUNCE_MS = 600;

type PanelTab = 'setup' | 'inspect';

/** Module-level so the selection is not re-run on every render of the page. */
function selectNameableKeys(response: Awaited<ReturnType<typeof api.getClientAPIKeys>>) {
  return response.keys.filter(key => Boolean(key.usage_fingerprint));
}

function keyLabelOf(key: ClientAPIKeyItem | undefined): string {
  return key ? (key.alias ? `${key.alias} (${key.key})` : key.key) : '';
}

const LazyTurnRecordDrawer = React.lazy(() => import('./TurnRecordDrawer').then(module => ({ default: module.TurnRecordDrawer })));

const NO_TARGET: PlaygroundTarget = { fingerprint: '', model: '', endpoint: DEFAULT_PLAYGROUND_ENDPOINT };
const NO_KEYS: ClientAPIKeyItem[] = [];
const NO_MODELS: Awaited<ReturnType<typeof api.getGatewayModels>>['models'] = [];

/**
 * The Playground: one conversation with one model at a time, measured turn by turn.
 *
 * The page owns what changes when the operator acts - the target, the Setup panel, the selection -
 * and renders only then. The answer that is streaming lives in the run store and reaches the
 * transcript and the inspector through their own subscriptions (`PlaygroundRuntimeProvider`,
 * `InspectPanel`), so the page, its head and its composer stay still while tokens arrive.
 */
export const PlaygroundPage: React.FC = () => {
  const { isExporting, exportSnapshot } = useConversationExport('playground');
  const [isExportMenuOpen, setIsExportMenuOpen] = React.useState(false);
  const { t, lang } = useI18n();
  const navigate = useNavigate();
  useDemoArrivalToast(t('pg.demo'));
  const isDemo = isDemoMode();
  // The deployment's own build names the default User-Agent in the placeholder and the copied
  // cURL; the server resolves the value that actually leaves the process.
  const defaultUserAgent = playgroundUserAgent(getAppConfig().version);

  const isRouteActive = useIsRouteActive();
  const sessionPref = useKeyedPreference<PlaygroundSession>(PLAYGROUND_SESSION_PREFERENCE, DEFAULT_PLAYGROUND_SESSION, parsePlaygroundSession);
  const presetsPref = useKeyedPreference<PlaygroundPreset[]>(PLAYGROUND_PRESETS_PREFERENCE, DEFAULT_PLAYGROUND_PRESETS, parsePlaygroundPresets);
  const [target, setTarget] = React.useState<PlaygroundTarget>(() => (
    sessionPref.loaded && sessionPref.value.endpoint
      ? { ...NO_TARGET, endpoint: sessionPref.value.endpoint }
      : NO_TARGET
  ));
  const [parameters, setParameters] = React.useState<PlaygroundParameters>(() => (
    sessionPref.loaded ? parametersFromSession(sessionPref.value) : DEFAULT_PLAYGROUND_PARAMETERS
  ));
  const [loadedPreset, setLoadedPreset] = React.useState<string | undefined>(undefined);
  const [selectedID, setSelectedID] = React.useState('');
  const [panelTab, setPanelTab] = React.useState<PanelTab>('setup');
  const [isPanelOpen, setIsPanelOpen] = React.useState(() => !window.matchMedia(NARROW_VIEWPORT_QUERY).matches);
  const [rerunChoice, setRerunChoice] = React.useState<Turn | undefined>(undefined);
  const [recordTurn, setRecordTurn] = React.useState<Turn | undefined>(undefined);
  const [hasOpenedRecord, setHasOpenedRecord] = React.useState(false);
  if (recordTurn && !hasOpenedRecord) setHasOpenedRecord(true);
  const [recent, setRecent] = React.useState<string[]>(() => readRecentModels());
  const [isCatalogueWanted, setIsCatalogueWanted] = React.useState(false);
  const { turns, live, lastRunID, isRunning, send, retry, edit, stop, recover, replaceTurns } = usePlaygroundRun(lang);
  const toast = useToast();
  // A refused send, replay or attachment is the outcome of that gesture, so it is a toast. One key:
  // a repeated refusal replaces the last one. Read through a ref because the attachment adapter is
  // built once and must still speak the current language.
  const refuseRef = React.useRef<(code: string) => void>(() => undefined);
  refuseRef.current = (code) => toast.error(t(playgroundErrorKey(code)), { key: 'playground-refusal' });
  const refuse = React.useCallback((code: string) => refuseRef.current(code), []);

  const isPollingActive = useIsRoutePollingActive();
  // The console's own key list entry, so a key created or renamed on the key page is current here.
  // Only a key with a usage fingerprint can be named to the server, so the rest are not offered.
  const keys = useQuery({
    queryKey: ['management-client-keys'],
    queryFn: () => api.getClientAPIKeys(),
    select: selectNameableKeys,
    subscribed: isPollingActive,
  });
  const models = useQuery({
    queryKey: ['playground-models', target.fingerprint],
    queryFn: ({ signal }) => api.getGatewayModels(target.fingerprint, signal),
    enabled: !!target.fingerprint,
    staleTime: 60_000,
    subscribed: isPollingActive,
  });
  // What the picker says about each model is reference data, read the first time the list opens.
  const reference = useQuery({
    queryKey: QUERY_KEYS.modelSquare,
    queryFn: () => api.getModelSquare(),
    staleTime: 60_000,
    enabled: isCatalogueWanted,
    subscribed: isPollingActive,
  });
  const pricing = useQuery({
    queryKey: PRICING_QUERY_KEYS.book,
    queryFn: () => api.getPricing(),
    staleTime: 60_000,
    retry: false,
    enabled: isCatalogueWanted,
    subscribed: isPollingActive,
  });
  const catalogue = React.useMemo(() => {
    if (!reference.data && !pricing.data) return undefined;
    const prices = new Map((pricing.data?.models ?? []).filter(item => !item.channel).map(item => [item.model, item]));
    return (callPoint: string): ModelCatalogueFacts | undefined => {
      const price = prices.get(callPoint);
      const contextTokens = referenceContextWindow(reference.data, callPoint);
      if (!price && contextTokens === undefined) return undefined;
      return {
        contextTokens,
        ...(price ? { inputPer1M: price.prompt_price_per_1m, outputPer1M: price.completion_price_per_1m } : {}),
      };
    };
  }, [reference.data, pricing.data]);
  const onCatalogueWanted = React.useCallback(() => setIsCatalogueWanted(true), []);

  // ── restoring the stored session ───────────────────────────────────────────
  //
  // Three reads arrive in any order - the session, the key list and the key's model directory - and
  // each stored choice is used only once it is known to still exist: a deleted key or a model the
  // gateway no longer serves is never selected. Until all three have been reconciled
  // nothing is written back, so a slow read cannot persist an empty target over a stored one.
  const storedRef = React.useRef<PlaygroundSession | undefined>(undefined);
  const [hydration, setHydration] = React.useState({ session: false, key: false, model: false });

  React.useEffect(() => {
    if (!sessionPref.loaded || hydration.session) return;
    const stored = sessionPref.value;
    storedRef.current = stored;
    setParameters(parametersFromSession(stored));
    // The endpoint needs no directory to be checked against, so it is restored with the session.
    if (stored.endpoint) setTarget(current => ({ ...current, endpoint: stored.endpoint ?? current.endpoint }));
    replaceTurns(stored.turns ?? [], stored.last_run_id ?? stored.turns?.at(-1)?.id ?? "");
    if (stored.turns?.length) {
      setSelectedID(stored.turns[stored.turns.length - 1].id);
    }
    setHydration(state => ({ ...state, session: true }));
  }, [sessionPref.ready, sessionPref.value, hydration.session, replaceTurns]);

  React.useEffect(() => {
    if (!hydration.session || hydration.key || !keys.isSuccess) return;
    const available = keys.data.map(key => key.usage_fingerprint as string);
    const stored = storedRef.current?.client_key_fingerprint;
    // The demonstration always has a target: a visitor is there to see an answer, not to configure one.
    const fingerprint = stored && available.includes(stored) ? stored : available.length === 1 || isDemo ? available[0] ?? '' : '';
    if (fingerprint) setTarget(current => (current.fingerprint ? current : { ...current, fingerprint, model: '' }));
    setHydration(state => ({ ...state, key: true, model: !fingerprint }));
  }, [hydration.session, hydration.key, keys.isSuccess, keys.data]);

  React.useEffect(() => {
    if (!hydration.key || hydration.model || !models.isSuccess || models.isFetching) return;
    const stored = storedRef.current?.model;
    if (stored && models.data.models.some(item => gatewayCallPointOf(item) === stored)) {
      setTarget(current => (current.model ? current : { ...current, model: stored }));
    }
    setHydration(state => ({ ...state, model: true }));
  }, [hydration.key, hydration.model, models.isSuccess, models.isFetching, models.data]);

  // A key that serves exactly one model has nothing to choose between.
  const onlyModel = models.data && (models.data.models.length === 1 || isDemo && models.data.models.length > 0) ? gatewayCallPointOf(models.data.models[0]) : '';
  React.useEffect(() => {
    if (!target.model && onlyModel) setTarget(current => ({ ...current, model: onlyModel }));
  }, [target.model, onlyModel]);

  const isHydrated = hydration.session && hydration.key && hydration.model;
  const [isRecoveryChecked, setIsRecoveryChecked] = React.useState(isDemo);
  const restoreRunTarget = React.useCallback((turn: Turn) => {
    const request = turn.request;
    const recovered = { ...request, custom_body: request.custom_body ? JSON.stringify(request.custom_body) : undefined };
    storedRef.current = recovered;
    setParameters(parametersFromSession(recovered));
    const hasKey = keys.data?.some(key => key.usage_fingerprint === request.client_key_fingerprint);
    setTarget(hasKey
      ? { fingerprint: request.client_key_fingerprint, model: request.model, endpoint: endpointOf(request) }
      : { ...NO_TARGET, endpoint: endpointOf(request) });
  }, [keys.data]);
  React.useEffect(() => {
    // Allow run-journal discovery even if the keyed session preference read failed;
    // autosave stays disabled because `isHydrated` still requires `hydration.session`.
    if (isDemo || (!hydration.session && !sessionPref.error) || !keys.isSuccess) return;
    const controller = new AbortController();
    void recover(controller.signal, restoreRunTarget).finally(() => { if (!controller.signal.aborted) setIsRecoveryChecked(true); });
    return () => controller.abort();
  }, [isDemo, hydration.session, sessionPref.error, keys.isSuccess, recover, restoreRunTarget]);
  // Nothing is written while a turn runs. A turn that has just settled and a newly chosen key or
  // model are written at once - the reader may reload the moment either happens, and a reload
  // unmounts nothing, so a write still inside its pause would be dropped - and an edit to the
  // parameters waits for typing to pause. A write whose document matches the last one is skipped.
  const { set: persistSession } = sessionPref;
  const lastWrittenRef = React.useRef('');
  const pendingRef = React.useRef<PlaygroundSession | undefined>(undefined);
  const wasRunningRef = React.useRef(false);
  const flushSession = React.useCallback(() => {
    const document = pendingRef.current;
    pendingRef.current = undefined;
    if (!document) return;
    const serialized = JSON.stringify(document);
    if (serialized === lastWrittenRef.current) return;
    lastWrittenRef.current = serialized;
    void persistSession(document);
  }, [persistSession]);
  const persistedTargetRef = React.useRef<PlaygroundTarget | undefined>(undefined);
  React.useEffect(() => {
    if (isDemo || !isHydrated || !isRecoveryChecked || isRunning) return;
    pendingRef.current = sessionDocument(target, parameters, turns, lastRunID);
    // The first pass sees the restored target, which the server already holds.
    const previousTarget = persistedTargetRef.current ?? target;
    persistedTargetRef.current = target;
    if (previousTarget.fingerprint !== target.fingerprint || previousTarget.model !== target.model || previousTarget.endpoint !== target.endpoint) {
      flushSession();
      return;
    }
    const timer = setTimeout(flushSession, wasRunningRef.current ? 0 : PERSIST_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [isDemo, isHydrated, isRecoveryChecked, isRunning, flushSession, target, parameters, turns, lastRunID]);
  // Declared after the write above so that, in the commit where a run ends, the write still sees
  // that it was running.
  React.useEffect(() => {
    wasRunningRef.current = isRunning;
  }, [isRunning]);
  // Leaving the page while an edit is still inside its pause writes it rather than dropping it.
  // `pagehide` covers the departures that unmount nothing: a reload, a closed tab, a phone
  // switching apps.
  const flushRef = React.useRef(flushSession);
  flushRef.current = flushSession;
  React.useEffect(() => {
    if (!isRouteActive) flushRef.current();
  }, [isRouteActive]);
  React.useEffect(() => {
    const flush = () => flushRef.current();
    window.addEventListener('pagehide', flush);
    return () => {
      window.removeEventListener('pagehide', flush);
      flush();
    };
  }, []);

  // ── presets ────────────────────────────────────────────────────────────────

  const presets = presetsPref.value;
  // A restored panel that matches a saved preset names it, so its Edited mark means something.
  const presetName = loadedPreset ?? matchingPreset(presets, parameters)?.name ?? '';
  const { set: persistPresets } = presetsPref;
  const loadPreset = React.useCallback((name: string) => {
    const preset = presets.find(item => item.name === name);
    setLoadedPreset(preset ? preset.name : '');
    setParameters(current => parametersFromPreset(preset, current));
  }, [presets]);
  const savePreset = React.useCallback((name: string) => {
    if (!presetsPref.loaded) return;
    const preset = presetFromParameters(name, parameters);
    if (!preset.name) return;
    void persistPresets(withPreset(presets, preset));
    setLoadedPreset(preset.name);
  }, [parameters, persistPresets, presets, presetsPref.loaded]);
  const deletePreset = React.useCallback((name: string) => {
    if (!presetsPref.loaded) return;
    void persistPresets(withoutPreset(presets, name));
    setLoadedPreset('');
  }, [persistPresets, presets, presetsPref.loaded]);

  // ── actions ────────────────────────────────────────────────────────────────

  const customBody = readCustomBody(parameters.customBody);
  const isTargetReady = !!target.fingerprint && !!target.model;

  const fitsRequestLimit = (turn: Pick<Turn, 'request'>) => utf8ByteLength(JSON.stringify(turn.request)) <= MAX_REQUEST_BYTES;

  const submit = (text: string, images: string[]) => {
    if (!isTargetReady || isRunning || !customBody.ok) return;
    if (!text.trim() && images.length === 0) return;
    // The demonstration has one recorded answer, for one message.
    if (isDemo && (text.trim() !== t('pg.demo.example') || images.length > 0)) {
      refuse('demo_replay_only');
      return;
    }
    const content: Content[] = [
      ...(text.trim() ? [{ type: 'text' as const, text }] : []),
      ...images.map(url => ({ type: 'image_url' as const, image_url: { url } })),
    ];
    const user: Message = { role: 'user', content };
    const request = buildChatRequest(target, parameters, customBody.value, buildHistory(turns), user);
    if (!fitsRequestLimit({ request })) {
      refuse('request_too_large');
      return;
    }
    const key = keys.data?.find(item => item.usage_fingerprint === target.fingerprint);
    const turn: Turn = {
      id: createID('turn'),
      request,
      keyLabel: keyLabelOf(key),
      user,
      reply: '',
      status: 'running',
      startedAt: Date.now(),
      events: [],
      eventBytes: 0,
      isTruncated: false,
    };
    setSelectedID(turn.id);
    send(turn);
  };

  // A turn whose image was dropped from storage cannot be asked again; the toast says why rather
  // than the replay failing at the gateway.
  const isReplayable = React.useCallback((turn: Turn) => {
    if (hasOmittedImage(turn)) {
      refuse('image_omitted');
      return false;
    }
    return true;
  }, [refuse]);

  const onInspect = React.useCallback((turn: Turn) => {
    setSelectedID(turn.id);
    setPanelTab('inspect');
    setIsPanelOpen(true);
  }, []);

  const onOpenRequests = React.useCallback((turn: Turn) => {
    const link = usageLink(turn);
    if (link) navigate(link);
  }, [navigate]);

  const runtimeRef = React.useRef<AssistantRuntime | undefined>(undefined);
  const attachmentAdapter = React.useMemo(() => new PlaygroundImageAdapter(
    () => runtimeRef.current?.thread.composer.getState().attachments.length ?? 0,
    () => refuse('invalid_image'),
  ), [refuse]);

  const resetConversation = () => {
    if (isRunning) return;
    replaceTurns([]);
    runtimeRef.current?.thread.composer.reset();
    setSelectedID('');
  };

  const exportConversation = (format: 'html' | 'image' | 'json') => {
    const now = new Date();
    if (format === 'json') {
      saveBlob(new Blob([`${JSON.stringify(sessionDocument(target, parameters, turns, lastRunID), null, 2)}\n`], { type: 'application/json' }), exportFileName('omc-playground', 'json', now));
      return;
    }
    void import('../agent/conversation/conversationSnapshot')
      .then(({ playgroundSnapshot }) => exportSnapshot(playgroundSnapshot(turns), format))
      .catch(() => {
        toast.error(t('agent.export.failed'));
      });
  };

  const onParametersChange = React.useCallback((patch: Partial<PlaygroundParameters>) => {
    setParameters(current => ({ ...current, ...patch }));
  }, []);

  // ── the target ─────────────────────────────────────────────────────────────

  const onEndpointChange = React.useCallback((endpoint: PlaygroundEndpoint) => setTarget(current => ({ ...current, endpoint })), []);
  const onEffortChange = React.useCallback((reasoningEffort: string) => onParametersChange({ reasoningEffort }), [onParametersChange]);
  const onFingerprintChange = React.useCallback((fingerprint: string) => setTarget(current => ({ ...current, fingerprint, model: '' })), []);
  const onModelChange = React.useCallback((model: string) => {
    setTarget(current => ({ ...current, model }));
    setRecent(readRecentModels());
  }, []);
  const { refetch: refetchKeys } = keys;
  const { refetch: refetchModels } = models;
  const hasFingerprint = !!target.fingerprint;
  const onRefresh = React.useCallback(() => {
    void refetchKeys();
    if (hasFingerprint) void refetchModels();
  }, [hasFingerprint, refetchKeys, refetchModels]);

  // ── re-running and fixing a turn ──────────────────────────────────────────

  const callPoints = React.useMemo(() => [...new Set((models.data?.models ?? NO_MODELS).map(gatewayCallPointOf))], [models.data]);
  const rerunModels = React.useMemo(() => recent.filter(callPoint => callPoints.includes(callPoint)), [recent, callPoints]);

  // The turn actions read the newest page state through a ref, so the context they are published
  // in changes only with what the answers draw from it.
  const latestRef = React.useRef({ turns, target, keys: keys.data, isRunning, retry });
  latestRef.current = { turns, target, keys: keys.data, isRunning, retry };
  const onRerun = React.useCallback((turn: Turn, model: string) => {
    const { target: current, keys: keyList, isRunning: isBusy } = latestRef.current;
    if (isBusy) return;
    const fingerprint = current.fingerprint || turn.request.client_key_fingerprint;
    const key = keyList?.find(item => item.usage_fingerprint === fingerprint);
    if (!key) {
      refuse('client_key_missing');
      return;
    }
    const next = rerunTurn(turn, { fingerprint, model, keyLabel: keyLabelOf(key) }, createID('turn'), Date.now());
    if (!fitsRequestLimit(next)) {
      refuse('request_too_large');
      return;
    }
    setRecent(rememberRecentModel(model));
    setRerunChoice(undefined);
    setSelectedID(next.id);
    send(next);
  }, [refuse, send]);
  const onChooseRerun = React.useCallback((turn: Turn) => setRerunChoice(turn), []);
  const onErrorAction = React.useCallback((turn: Turn, action: PlaygroundErrorAction) => {
    const { turns: conversation, retry: replay } = latestRef.current;
    switch (action) {
      case 'choose_model':
        document.querySelector<HTMLButtonElement>('[data-testid="playground-page"] [data-testid="target-chip"]')?.click();
        return;
      case 'new_chat':
        resetRef.current();
        return;
      case 'open_setup':
        setPanelTab('setup');
        setIsPanelOpen(true);
        return;
      case 'retry':
        if (!isReplayable(turn)) return;
        if (conversation.at(-1)?.id === turn.id) replay(turn);
        else onRerun(turn, turn.request.model);
        return;
      default:
    }
  }, [isReplayable, onRerun]);
  const resetRef = React.useRef(resetConversation);
  resetRef.current = resetConversation;

  const canRetry = !isRunning && !isDemo;
  const turnActions = React.useMemo<PlaygroundTurnActions>(() => ({
    canEdit: canRetry,
    canRetry,
    canRerun: canRetry && (keys.data?.length ?? 0) > 0,
    rerunModels,
    isReplayable,
    onInspect,
    onOpenRecord: setRecordTurn,
    onOpenRequests,
    onRerun,
    onChooseRerun,
    onErrorAction,
  }), [canRetry, keys.data, rerunModels, isReplayable, onInspect, onOpenRequests, onRerun, onChooseRerun, onErrorAction]);

  // ── frame ──────────────────────────────────────────────────────────────────

  const selectedTurn = turns.find(turn => turn.id === selectedID) ?? turns.at(-1);

  const notices = (
    <>
      {sessionPref.error ? <LoadFailure title={t(playgroundErrorKey(failureCode(sessionPref.error)))} onRetry={sessionPref.retry} /> : null}
      {presetsPref.error ? <LoadFailure title={t(playgroundErrorKey(failureCode(presetsPref.error)))} onRetry={presetsPref.retry} /> : null}
      {keys.isError && <LoadFailure title={t(playgroundErrorKey(failureCode(keys.error)))} onRetry={() => void keys.refetch()} />}
      {keys.isSuccess && keys.data.length === 0 && (
        <Notice tone="info" title={t('pg.no_keys')} action={<Link to="/api-keys">{t('pg.manage_keys')}</Link>} />
      )}
      {models.isError && <LoadFailure title={t(playgroundErrorKey(failureCode(models.error)))} onRetry={() => void models.refetch()} />}
      {models.isSuccess && models.data.models.length === 0 && (
        <Notice tone="info" title={t('pg.no_models')} action={<Link to="/api-connections">{t('pg.manage_models')}</Link>} />
      )}
    </>
  );

  const canExport = turns.length > 0 && !isRunning && !isExporting;
  const actions = (
    <>
      <DropdownMenu
        open={isExportMenuOpen}
        onOpenChange={(next) => {
          if (!canExport) return;
          setIsExportMenuOpen(next);
        }}
      >
        <DropdownMenuTrigger
          disabled={!canExport}
          render={
            <ToolButton label={t('agent.export')} icon={<DownloadOutlined />} loading={isExporting} disabled={!canExport} />
          }
        />
        <DropdownMenuContent placement="bottomRight">
          <DropdownMenuGroup>
            {(['html', 'image', 'json'] as const).map((format) => (
              <DropdownMenuItem
                key={format}
                onClick={() => {
                  setIsExportMenuOpen(false);
                  exportConversation(format);
                }}
              >
                {t(`agent.export.${format}`)}
              </DropdownMenuItem>
            ))}
          </DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>
      <ToolButton label={t('pg.new_chat')} icon={<MessageOutlined />} disabled={isRunning || !isRecoveryChecked || turns.length === 0} onClick={resetConversation} />
      <Tooltip title={t('pg.panel')}>
        <Button
          aria-label={t('pg.panel')}
          aria-pressed={isPanelOpen}
          variant={isPanelOpen ? 'active' : 'ghost'}
          icon={<LayoutOutlined />}
          onClick={() => setIsPanelOpen(value => !value)}
        />
      </Tooltip>
    </>
  );

  const blockedReason = !isTargetReady ? t('pg.target_required') : !customBody.ok ? t('pg.invalid_json') : undefined;

  return (
    <PlaygroundRuntimeProvider
      runtimeRef={runtimeRef}
      turns={turns}
      live={live}
      isRunning={isRunning}
      // Only sending waits for a target. A disabled message box takes no focus, and on a phone that
      // is a tap that raises no keyboard and shows no reason why.
      isDisabled={false}
      isSendDisabled={!isTargetReady || !isRecoveryChecked || !customBody.ok}
      attachments={attachmentAdapter}
      onSend={submit}
      onReload={() => {
        const last = turns.at(-1);
        if (last && !isRunning && isReplayable(last)) retry(last);
      }}
      onEdit={text => {
        const last = turns.at(-1);
        if (last && !isRunning && isReplayable(last)) edit(last, text);
      }}
      onCancel={stop}
    >
      <PlaygroundTurnContext.Provider value={turnActions}>
        <WorkspaceLayout
          testId="playground-page"
          title={t('nav.playground')}
          actions={actions}
          notices={notices}
          aside={{
            title: t('pg.panel'),
            tabs: [
              {
                key: 'setup',
                label: t('pg.setup'),
                content: (
                  <SetupPanel
                    parameters={parameters}
                    target={target}
                    defaultUserAgent={defaultUserAgent}
                    presets={presets}
                    presetName={presetName}
                    arePresetsReadOnly={isDemo}
                    arePresetsDisabled={!presetsPref.loaded}
                    onChange={onParametersChange}
                    onLoadPreset={loadPreset}
                    onSavePreset={savePreset}
                    onDeletePreset={deletePreset}
                  />
                ),
              },
              {
                key: 'inspect',
                label: t('pg.inspect.tab'),
                content: <InspectPanel turn={selectedTurn} live={live} turns={turns} defaultUserAgent={defaultUserAgent} onOpenRecord={setRecordTurn} onOpenRequests={onOpenRequests} />,
              },
            ],
            activeTab: panelTab,
            onTabChange: key => setPanelTab(key as PanelTab),
            isOpen: isPanelOpen,
            onOpenChange: setIsPanelOpen,
            resizeLabel: t('pg.resize_sidebar'),
            defaultWidth: 380,
          }}
        >
          <AssistantThread
            latestLabel={t('conversation.latest')}
            testId="playground-transcript"
            empty={(
              <div className={cn(workspace['lane'], workspace['empty'])} data-testid="playground-empty">
                {target.model ? (
                  <p className={styles['empty-target']}>
                    <ModelMark callPoint={target.model} />
                    <code>{target.model}</code>
                  </p>
                ) : null}
                <p className={workspace['empty-text']}>{t('pg.empty')}</p>
                {isDemo && (
                  <ThreadPrimitive.Suggestion prompt={t('pg.demo.example')} send className={cn(workspace['example'], styles['example'])} data-testid="playground-demo-example">
                    <PlayCircleOutlined aria-hidden="true" />
                    <span>{t('pg.demo.example')}</span>
                  </ThreadPrimitive.Suggestion>
                )}
              </div>
            )}
          >
            {renderMessage}
          </AssistantThread>
          <PlaygroundComposerArea
              fingerprint={target.fingerprint}
              model={target.model}
              endpoint={target.endpoint}
              reasoningEffort={parameters.reasoningEffort}
              isRunning={isRunning}
              isPending={!isHydrated && !keys.isError && !models.isError && !sessionPref.error}
              blockedReason={blockedReason}
              keys={keys.data ?? NO_KEYS}
              models={models.data?.models ?? NO_MODELS}
              isKeysLoading={keys.isFetching}
              isModelsLoading={models.isFetching}
              hasNoKeys={keys.isSuccess && keys.data.length === 0}
              hasNoModels={!!target.fingerprint && models.isSuccess && models.data.models.length === 0}
              catalogue={catalogue}
              onCatalogueWanted={onCatalogueWanted}
              onEndpointChange={onEndpointChange}
              onEffortChange={onEffortChange}
              onFingerprintChange={onFingerprintChange}
              onModelChange={onModelChange}
            onRefresh={onRefresh}
          />
        </WorkspaceLayout>
        <RerunDialog turn={rerunChoice} models={callPoints} onChoose={onRerun} onClose={() => setRerunChoice(undefined)} />
        {hasOpenedRecord && (
          <React.Suspense fallback={null}>
            <LazyTurnRecordDrawer turn={recordTurn} onClose={() => setRecordTurn(undefined)} />
          </React.Suspense>
        )}
      </PlaygroundTurnContext.Provider>
    </PlaygroundRuntimeProvider>
  );
};

/** Module-level, so the thread's render callback keeps one identity and the memoised thread holds. */
function renderMessage() {
  return <PlaygroundMessage />;
}
