import React from 'react';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/shared/components/ui/dropdown-menu';
import { Button } from '@/shared/components/ui/button';
import { SelectionToolbarPrimitive, ThreadPrimitive } from '@assistant-ui/react';
import type { AssistantRuntime } from '@assistant-ui/react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Link, useSearchParams } from 'react-router-dom';
import { cn } from '@/shared/lib/utils';
import { api } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { AppDrawer } from '../../shared/components/common/AppDrawer';
import { BrandArtwork } from '../../shared/components/common/BrandArtwork';
import { useDemoArrivalToast } from '../../shared/components/common/DemoNotice';
import { ListLoading } from '../../shared/components/common/PageLoading';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { Tooltip } from '../../shared/components/common/Tooltip';
import { LoadFailure, Notice, useToast } from '../../shared/components/feedback';
import {
  DownloadOutlined, EditOutlined, LinkOutlined, MessageOutlined, PictureOutlined, QuoteOutlined, ReloadOutlined, StopOutlined, ToolOutlined,
} from '../../shared/components/icons';
import type { ComposerCommand, ComposerTriggers } from '../../shared/components/workspace/AssistantComposer';
import { AssistantThread } from '../../shared/components/workspace/AssistantThread';
import type { ModelCatalogueFacts } from '../../shared/components/workspace/TargetChip';
import { ThreadPlaceholder } from '../../shared/components/workspace/ThreadPlaceholder';
import { useConversationExport } from '../../shared/components/workspace/useConversationExport';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useLocalPreference } from '../../shared/hooks/useLocalPreference';
import { useVisibleViewport } from '../../shared/hooks/useVisibleViewport';
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import { useIsRoutePollingActive } from '../../shared/performance/routeContract';
import { isDemoMode } from '../../shared/types/demoMode';
import { gatewayCallPointOf } from '../../shared/types/gatewayModels';
import type { GatewayModelItem } from '../../shared/types/gatewayModels';
import { DEFAULT_INFERENCE_ENDPOINT, parseInferenceEndpoint } from '../../shared/types/inferenceEndpoints';
import type { InferenceEndpoint } from '../../shared/types/inferenceEndpoints';
import { referenceContextWindow } from '../../shared/types/modelSquare';
import type { ClientAPIKeyItem } from '../../shared/types/providers';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import { saveBlob } from '../../shared/utils/download';
import { createNamedLoader, lazyRoute } from '../../shared/utils/routeLoader';
import { writeDemoQuestion } from '../demo/session';
import { PRICING_QUERY_KEYS } from '../pricing/components/pricingQueries';
import { AgentComposerArea, PRESENTATIONS } from './AgentComposerArea';
import type { AgentTargetChange } from './AgentComposerArea';
import { AgentMessage } from './AgentMessage';
import { decideOperation, failureCode, getCapabilities, getOperation, getSession, readTurnImages, resetSession } from './api';
import { AgentAttachmentAdapter, splitAttachedFiles } from './attachments';
import { agentSnapshot } from './conversation/conversationSnapshot';
import { exportFileName } from './conversation/export';
import { ASK_QUESTION } from './conversation/types';
import type { Presentation, Trace } from './conversation/types';
import { QuestionPanel } from './interrupts/QuestionPanel';
import { AgentRuntimeProvider } from './runtime';
import {
  AGENT_TARGET_PREFERENCE, DEFAULT_AGENT_TARGET, failureKey, isAgentSendDisabled, isAwaitingApproval, parseAgentTarget, pendingOperationID, replaceableTurnID,
} from './state';
import type { AgentTarget, Capability, Conversation, Operation, Turn } from './state';
import { AgentActionsContext, AgentCatalogContext, AgentRunContext } from './tools/AgentViewContext';
import type { AgentActions, AgentCatalog, AgentRunView } from './tools/AgentViewContext';
import { RunRejectedError, useAgentRun } from './useAgentRun';
import { useOpenUIToolHost } from './useOpenUIToolHost';
import styles from './AgentPage.module.css';

/**
 * Starting questions, not templates.
 *
 * The composer's placeholder says what to do; an example says what is possible, which is the gap a
 * new operator falls into. Each is a question this deployment answers from read capabilities alone,
 * one per thing an operator comes here to find out, and it fills the composer rather than sending,
 * so the window or the provider can be changed first.
 */
const STARTERS: readonly { label: MessageKey; prompt: MessageKey }[] = [
  { label: 'agent.starter.usage', prompt: 'agent.example.usage' },
  { label: 'agent.starter.cost', prompt: 'agent.example.cost' },
  { label: 'agent.starter.failures', prompt: 'agent.example.failures' },
  { label: 'agent.starter.capacity', prompt: 'agent.example.capacity' },
  { label: 'agent.starter.routing', prompt: 'agent.example.routing' },
  { label: 'agent.starter.anomalies', prompt: 'agent.example.anomalies' },
];

/** The one question the demonstration has a recorded run for; choosing it there sends it. */
const DEMO_REPLAY_EXAMPLE = 'agent.example.daily';
const DEMO_STARTERS: typeof STARTERS = [{ label: 'agent.starter.usage', prompt: DEMO_REPLAY_EXAMPLE }];

// Neither drawer is on screen until it is asked for; reaching for its button fetches it.
const loadCapabilityDirectory = createNamedLoader(() => import('./CapabilityDirectory'), 'CapabilityDirectory');
const loadExternalAgentGuide = createNamedLoader(() => import('./ExternalAgentGuide'), 'ExternalAgentGuide');
const CapabilityDirectory = lazyRoute(loadCapabilityDirectory);
const ExternalAgentGuide = lazyRoute(loadExternalAgentGuide);

const NO_KEYS: ClientAPIKeyItem[] = [];
const NO_MODELS: GatewayModelItem[] = [];
const NO_CAPABILITIES: Capability[] = [];
const NO_TURNS: Turn[] = [];

/**
 * What the drawer beside the conversation shows. It is closed until something is asked of it - the
 * capability directory, the connection guide - so the page at rest is the conversation and nothing
 * else. A call's own details open in the conversation, under the call.
 */
type DrawerView = 'directory' | 'connect';

const DRAWER_TITLES: Record<DrawerView, MessageKey> = {
  directory: 'agent.directory',
  connect: 'agent.connect',
};

/** A failed preload is retried by opening the drawer, which is where it is worth reporting. */
const warmDirectory = () => { loadCapabilityDirectory().catch(() => undefined); };
const warmConnect = () => { loadExternalAgentGuide().catch(() => undefined); };

/** The least a visible viewport falls short of the layout by when a software keyboard is up, in
 *  pixels: more than a browser's collapsing toolbars, less than the shortest keyboard. */
const KEYBOARD_MIN_HEIGHT = 160;

/**
 * The Agent: one conversation with the model that operates this deployment.
 *
 * The page owns what changes when the operator acts or a run starts and ends, and renders only
 * then. What a run streams lives in its store and reaches the transcript through the runtime
 * provider and each view's own selector, so the page, its bar and its composer stay still while
 * tokens arrive.
 */
export function AgentPage() {
  const { t, lang } = useI18n();
  const queryClient = useQueryClient();
  const openUIApproval = useOpenUIToolHost();
  const isDemo = isDemoMode();
  const isPhone = useIsPhoneViewport();
  const pageRef = React.useRef<HTMLDivElement>(null);

  const [drawerView, setDrawerView] = React.useState<DrawerView>();
  const closeDrawer = React.useCallback(() => setDrawerView(undefined), []);
  // The drawer keeps drawing what it showed while it slides shut.
  const shownViewRef = React.useRef<DrawerView>('directory');
  if (drawerView) shownViewRef.current = drawerView;
  // `?panel=connect` opens a drawer once and leaves the address, so a reload does not open it again.
  const [searchParams, setSearchParams] = useSearchParams();
  const requestedPanel = searchParams.get('panel');
  React.useEffect(() => {
    if (requestedPanel === null) return;
    if (requestedPanel in DRAWER_TITLES) setDrawerView(requestedPanel as DrawerView);
    setSearchParams(current => {
      const next = new URLSearchParams(current);
      next.delete('panel');
      return next;
    }, { replace: true });
  }, [requestedPanel, setSearchParams]);

  // On a phone the shell ends where the visible viewport does, so the composer stays above a
  // software keyboard and the transcript keeps its own scroll.
  const visibleViewport = useVisibleViewport(isPhone);
  React.useLayoutEffect(() => {
    const shell = pageRef.current;
    if (!shell) return;
    shell.style.maxHeight = isPhone
      ? `${Math.max(0, visibleViewport.top + visibleViewport.height - shell.getBoundingClientRect().top)}px`
      : '';
  }, [isPhone, visibleViewport]);
  // A software keyboard leaves the conversation a few lines. The page's actions give their row
  // back while it is up: each is also a `/` command, and all return when the keyboard goes.
  const isKeyboardOpen = isPhone && visibleViewport.bottom >= KEYBOARD_MIN_HEIGHT;
  const [fingerprint, setFingerprint] = React.useState('');
  const [model, setModel] = React.useState('');
  const [reasoningEffort, setReasoningEffort] = React.useState('');
  const [endpoint, setEndpoint] = React.useState<InferenceEndpoint>(DEFAULT_INFERENCE_ENDPOINT);
  const [localError, setLocalError] = React.useState('');
  const [rejection, setRejection] = React.useState<{ code: string; text: string }>();
  const targetPref = useLocalPreference<AgentTarget>(AGENT_TARGET_PREFERENCE, DEFAULT_AGENT_TARGET, parseAgentTarget);
  const { isExporting, exportSnapshot } = useConversationExport('agent');
  const [isExportMenuOpen, setIsExportMenuOpen] = React.useState(false);

  const isPollingActive = useIsRoutePollingActive();
  const session = useQuery({ queryKey: ['agent-session'], queryFn: ({ signal }) => getSession(signal), subscribed: isPollingActive });
  const capabilities = useQuery({ queryKey: ['capabilities'], queryFn: ({ signal }) => getCapabilities(signal), subscribed: isPollingActive });
  // The console's own key list entry, so creating a key on the key page refreshes this selector.
  const keys = useQuery({ queryKey: ['management-client-keys'], queryFn: () => api.getClientAPIKeys(), subscribed: isPollingActive });
  // Shared with the model directory page's cache, for the context window and the picker's facts.
  const reference = useQuery({ queryKey: QUERY_KEYS.modelSquare, queryFn: () => api.getModelSquare(), staleTime: 30_000, subscribed: isPollingActive });
  const directory = useQuery({
    queryKey: ['playground-models', fingerprint],
    queryFn: ({ signal }) => api.getGatewayModels(fingerprint, signal),
    enabled: !!fingerprint,
    subscribed: isPollingActive,
  });

  // Prices are read the first time the model list opens: nothing else on the page shows them.
  const [isCatalogueWanted, setIsCatalogueWanted] = React.useState(false);
  const onCatalogueWanted = React.useCallback(() => setIsCatalogueWanted(true), []);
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

  const acceptConversation = React.useCallback((conversation: Conversation) => {
    queryClient.setQueryData(['agent-session'], conversation);
  }, [queryClient]);

  const { style: tokenStyle } = useTokenDisplayStyle();
  const run = useAgentRun({ conversation: session.data, model, fingerprint, reasoningEffort, endpoint, language: lang, tokenStyle, onConversation: acceptConversation });
  const { isRunning, live, errorCode, startedAtMS, clearError, send } = run;

  // ── the selector ───────────────────────────────────────────────────────────
  //
  // Restored once, from the operator's own last choice, or from what the stored conversation ran
  // with when there is no choice yet. A conversation waiting on an approval is the exception: it
  // can only be resumed with the key and model it started with, so those win. After this the
  // selector belongs to the operator - a session refetch after a tool result never moves it.
  const [isTargetRestored, setIsTargetRestored] = React.useState(false);
  React.useEffect(() => {
    if (isTargetRestored || !session.data || !targetPref.ready) return;
    setIsTargetRestored(true);
    const stored = targetPref.value;
    const source: AgentTarget = isAwaitingApproval(session.data) || !stored.client_key_fingerprint
      ? { client_key_fingerprint: session.data.client_key_fingerprint, model: session.data.model, reasoning_effort: session.data.reasoning_effort, endpoint: parseInferenceEndpoint(session.data.endpoint) }
      : stored;
    setFingerprint(source.client_key_fingerprint ?? '');
    setModel(source.model ?? '');
    setReasoningEffort(source.reasoning_effort ?? '');
    setEndpoint(source.endpoint ?? DEFAULT_INFERENCE_ENDPOINT);
  }, [isTargetRestored, session.data, targetPref.ready, targetPref.value]);

  // A remembered key or model that no longer exists is dropped rather than sent to.
  React.useEffect(() => {
    if (!keys.isSuccess || !fingerprint || keys.data.keys.some(key => key.usage_fingerprint === fingerprint)) return;
    setFingerprint('');
    setModel('');
  }, [keys.isSuccess, keys.data, fingerprint]);
  const models = directory.data?.models;
  React.useEffect(() => {
    if (!models || directory.isFetching) return;
    if (model && !models.some(item => gatewayCallPointOf(item) === model)) setModel('');
    // A key that serves exactly one model has nothing to choose between.
    // The demonstration always has one: a visitor is there to see a run, not to configure one.
    if (!model && (models.length === 1 || isDemo && models.length > 0)) setModel(gatewayCallPointOf(models[0]));
  }, [models, directory.isFetching, model, isDemo]);
  React.useEffect(() => {
    if (!isDemo || fingerprint || !isTargetRestored || !keys.isSuccess) return;
    const first = keys.data.keys.find(key => key.usage_fingerprint)?.usage_fingerprint;
    if (first) setFingerprint(first);
  }, [isDemo, fingerprint, isTargetRestored, keys.isSuccess, keys.data]);

  const { set: persistTarget } = targetPref;
  const targetRef = React.useRef<AgentTargetChange>({ fingerprint, model, reasoningEffort, endpoint });
  targetRef.current = { fingerprint, model, reasoningEffort, endpoint };
  const chooseTarget = React.useCallback((change: Partial<AgentTargetChange>) => {
    const next = { ...targetRef.current, ...change };
    targetRef.current = next;
    setFingerprint(next.fingerprint);
    setModel(next.model);
    setReasoningEffort(next.reasoningEffort);
    setEndpoint(next.endpoint);
    if (isDemo) return;
    void persistTarget({
      ...(next.fingerprint ? { client_key_fingerprint: next.fingerprint } : {}),
      ...(next.model ? { model: next.model } : {}),
      ...(next.reasoningEffort ? { reasoning_effort: next.reasoningEffort } : {}),
      ...(next.endpoint !== DEFAULT_INFERENCE_ENDPOINT ? { endpoint: next.endpoint } : {}),
    });
  }, [isDemo, persistTarget]);

  useDemoArrivalToast(t('agent.demo'));
  const replayQuestion = t(DEMO_REPLAY_EXAMPLE);
  React.useEffect(() => {
    if (isDemo) writeDemoQuestion(replayQuestion);
  }, [isDemo, replayQuestion]);

  const turns = session.data?.turns ?? NO_TURNS;
  const isAwaiting = isAwaitingApproval(session.data);
  const isFullyConfigured = !!fingerprint && !!model;

  // ── the operator's decision ────────────────────────────────────────────────
  //
  // A run that stops for the operator stops on one prepared operation: an approval, decided on the
  // card under the call that raised it, or a question, which takes the composer's place. Deciding
  // it continues the run straight away, so the operator's one click is the whole interaction. The
  // operation is polled while open in case another tab decides it first; that decision continues
  // the run here too.
  const pendingID = isAwaiting ? pendingOperationID(session.data) : '';
  const pending = useQuery({
    queryKey: ['agent-operation', pendingID],
    queryFn: ({ signal }) => getOperation(pendingID, signal),
    enabled: !!pendingID,
    refetchInterval: query => (query.state.data?.status === 'pending' ? 5000 : false),
  });
  const openOperation = pending.data?.status === 'pending' ? pending.data : undefined;
  // `ask_question` is answered in the console's own panel; a `prompt_openui` form is drawn in the
  // transcript and only needs the hint that it is waiting there.
  const isQuestion = openOperation?.human_input === 'answer' && openOperation.capability === ASK_QUESTION;
  const isDrawnQuestion = openOperation?.human_input === 'answer' && !isQuestion;

  const focusComposer = React.useCallback(() => {
    requestAnimationFrame(() => pageRef.current?.querySelector<HTMLTextAreaElement>('textarea[name="input"]')?.focus({ preventScroll: true }));
  }, []);

  const resumedRef = React.useRef(new Set<string>());
  const { resume } = run;
  const continueAfter = React.useCallback((operation: Operation) => {
    queryClient.setQueryData(['agent-operation', operation.id], operation);
    for (const key of operation.result.invalidates ?? []) void queryClient.invalidateQueries({ queryKey: [key] });
    if (operation.status === 'pending' || resumedRef.current.has(operation.id)) return;
    resumedRef.current.add(operation.id);
    focusComposer();
    resume([operation.id]).catch((cause: unknown) => {
      resumedRef.current.delete(operation.id);
      setLocalError(cause instanceof RunRejectedError ? cause.code : failureCode(cause));
    });
  }, [queryClient, resume, focusComposer]);

  const decidedElsewhere = pending.data && pending.data.status !== 'pending' ? pending.data : undefined;
  React.useEffect(() => {
    if (decidedElsewhere && !isRunning && isAwaiting) continueAfter(decidedElsewhere);
  }, [decidedElsewhere, isRunning, isAwaiting, continueAfter]);

  // Editing the newest message: its text is back in the composer, and the next send replaces its
  // turn. Held by turn id, so a conversation that has moved on forgets it without being told.
  const replaceableID = replaceableTurnID(session.data, capabilities.data ?? []);
  const canReplace = !!replaceableID && !isRunning && !isDemo && isFullyConfigured;
  const [editTarget, setEditTarget] = React.useState('');
  const editingTurnID = editTarget && editTarget === replaceableID ? editTarget : '';
  // The composer shows the message's words; the files it carried stay attached to the edit.
  const editedMessage = React.useMemo(() => splitAttachedFiles(editingTurnID ? session.data?.turns.at(-1)?.user ?? '' : ''), [editingTurnID, session.data]);
  // What `/ui` or `/text` asked of the next answer: held until that message is sent.
  const [present, setPresent] = React.useState<Presentation>();
  const presentRef = React.useRef(present);
  presentRef.current = present;
  const editingRef = React.useRef({ turnID: editingTurnID, files: editedMessage.blocks });
  editingRef.current = { turnID: editingTurnID, files: editedMessage.blocks };

  // The adapter lives as long as the workspace, so it reaches the current toast and language
  // through a ref rather than being rebuilt - and losing its attached files - when either changes.
  const toast = useToast();
  const refuseFileRef = React.useRef<(kind: 'image' | 'file') => void>(() => {});
  refuseFileRef.current = kind => toast.warning(t(kind === 'image' ? 'agent.attach.invalid_image' : 'agent.attach.invalid'));
  const fileAdapter = React.useMemo(() => new AgentAttachmentAdapter(kind => refuseFileRef.current(kind)), []);

  const runtimeRef = React.useRef<AssistantRuntime | undefined>(undefined);
  const composerOf = () => runtimeRef.current?.thread.composer;
  const takeSendOptions = React.useCallback(() => {
    const options = { ...editingRef.current, present: presentRef.current };
    setEditTarget('');
    setPresent(undefined);
    return options;
  }, []);
  const onRejected = React.useCallback((text: string, code: string) => setRejection({ code, text }), []);

  // A message the server refused before accepting goes back into an empty composer: if the operator
  // has started the next one, it wins.
  React.useEffect(() => {
    if (!rejection) return;
    const composer = composerOf();
    if (composer && !composer.getState().text) composer.setText(rejection.text);
  }, [rejection]);

  const newestTurn = session.data?.turns.at(-1);
  const retryTurn = React.useCallback(() => {
    if (!newestTurn) return;
    setEditTarget('');
    void send(newestTurn.user, { replaceTurn: newestTurn.id, present: newestTurn.present === 'text' ? 'text' : undefined }).catch((cause: unknown) => {
      if (cause instanceof RunRejectedError) setRejection({ code: cause.code, text: '' });
    });
  }, [newestTurn, send]);
  const editTurn = React.useCallback(() => {
    if (!newestTurn) return;
    setEditTarget(newestTurn.id);
    composerOf()?.setText(splitAttachedFiles(newestTurn.user).text);
    focusComposer();
  }, [newestTurn, focusComposer]);

  const reset = async () => {
    if (!session.data || isRunning) return;
    try {
      acceptConversation(await resetSession(session.data.revision, session.data));
      composerOf()?.setText('');
      setLocalError('');
      setRejection(undefined);
      clearError();
    } catch (cause) {
      setLocalError(failureCode(cause));
    }
  };

  // The agent's form is answered in the transcript, where prompt_openui renders it; declining it
  // from the composer ends the wait the same way a refused approval does.
  const [isSkipping, setIsSkipping] = React.useState(false);
  const openOperationID = openOperation?.id ?? '';
  const skipQuestion = React.useCallback(() => {
    if (!openOperationID) return;
    setIsSkipping(true);
    decideOperation(openOperationID, false)
      .then(continueAfter, (cause: unknown) => setLocalError(failureCode(cause)))
      .finally(() => setIsSkipping(false));
  }, [openOperationID, continueAfter]);
  const showApproval = React.useCallback(() => {
    const card = pageRef.current?.querySelector<HTMLElement>(`[data-approval-id="${CSS.escape(openOperationID)}"]`);
    card?.scrollIntoView({ block: 'center' });
    card?.focus({ preventScroll: true });
  }, [openOperationID]);
  const cancelEdit = React.useCallback(() => {
    setEditTarget('');
    composerOf()?.setText('');
  }, []);
  const clearPresent = React.useCallback(() => setPresent(undefined), []);

  // ── the view contexts ──────────────────────────────────────────────────────

  // The callbacks close over this render's turn; their object never changes, so nothing that offers
  // one re-renders for it.
  const actionsRef = React.useRef({ retryTurn, editTurn });
  actionsRef.current = { retryTurn, editTurn };
  const actions = React.useMemo<AgentActions>(() => ({
    retryTurn: () => actionsRef.current.retryTurn(),
    editTurn: () => actionsRef.current.editTurn(),
    composeMessage: message => {
      const composer = composerOf();
      if (!composer) return;
      const current = composer.getState().text;
      setEditTarget('');
      composer.setText(current.trim() ? `${current}\n\n${message}` : message);
      focusComposer();
    },
  }), [focusComposer]);
  const catalog = React.useMemo<AgentCatalog>(() => ({
    capabilities: capabilities.data ?? NO_CAPABILITIES,
    pendingOperation: openOperation,
    replaceableTurnID: canReplace ? replaceableID : '',
  }), [capabilities.data, openOperation, canReplace, replaceableID]);
  // The run was sent to the model chosen when it started; choosing another for the next message must
  // not rename it.
  const runModelRef = React.useRef('');
  if (!isRunning) runModelRef.current = '';
  else if (!runModelRef.current) runModelRef.current = model;
  const runModel = runModelRef.current;
  const runView = React.useMemo<AgentRunView>(() => {
    const stored = new Map<string, Trace>();
    for (const turn of turns) for (const trace of turn.traces) stored.set(trace.id, trace);
    return { live, isRunning, startedAtMS, model: runModel, stored, turns: new Map(turns.map(turn => [turn.id, turn.traces])) };
  }, [live, isRunning, startedAtMS, runModel, turns]);

  // ── exports ────────────────────────────────────────────────────────────────

  const exportConversation = (format: 'html' | 'image' | 'json') => {
    if (!session.data) return;
    const now = new Date();
    if (format === 'json') {
      saveBlob(new Blob([`${JSON.stringify(session.data, null, 2)}\n`], { type: 'application/json' }), exportFileName('omc-agent', 'json', now));
      return;
    }
    const conversation = session.data;
    void readTurnImages(conversation.turns)
      .then(images => exportSnapshot(agentSnapshot(conversation, images), format))
      .catch(() => toast.error(t('agent.export.failed')));
  };

  // ── composer triggers ──────────────────────────────────────────────────────

  // Every command does something the page can do right now: it sets how the next answer is
  // presented, or runs a page action. One that cannot run is left out rather than listed inert.
  // The handlers close over this render's session; the list itself must keep its identity while
  // the operator types, or the open list would rebuild under the highlighted row.
  const commandHandlers = React.useRef({ reset, exportConversation, retryTurn, editTurn, stop: run.stop, openPanel: setDrawerView });
  commandHandlers.current = { reset, exportConversation, retryTurn, editTurn, stop: run.stop, openPanel: setDrawerView };
  const canAsk = !isDemo && !isAwaiting;
  const hasTurns = turns.length > 0;
  const triggers = React.useMemo<ComposerTriggers>(() => {
    const handlers = () => commandHandlers.current;
    const offered: (ComposerCommand | false)[] = [
      canAsk && { id: 'text', description: t('agent.command.text'), icon: PRESENTATIONS.text.icon, run: () => setPresent('text') },
      isRunning && { id: 'stop', description: t('agent.command.stop'), icon: <StopOutlined />, run: () => handlers().stop() },
      canReplace && { id: 'retry', description: t('agent.command.retry'), icon: <ReloadOutlined />, run: () => handlers().retryTurn() },
      canReplace && { id: 'edit', description: t('agent.command.edit'), icon: <EditOutlined />, run: () => handlers().editTurn() },
      hasTurns && !isRunning && { id: 'new', description: t('agent.new'), icon: <MessageOutlined />, run: () => void handlers().reset() },
      hasTurns && !isRunning && { id: 'export', description: t('agent.command.export'), icon: <DownloadOutlined />, run: () => handlers().exportConversation('html') },
      hasTurns && !isRunning && { id: 'image', description: t('agent.command.image'), icon: <PictureOutlined />, run: () => handlers().exportConversation('image') },
      { id: 'capabilities', description: t('agent.command.capabilities'), icon: <ToolOutlined />, run: () => handlers().openPanel('directory') },
      { id: 'connect', description: t('agent.command.connect'), icon: <LinkOutlined />, run: () => handlers().openPanel('connect') },
    ];
    return {
      commands: offered.filter((command): command is ComposerCommand => !!command),
      mentions: [
        ...(directory.data?.models ?? []).map(item => ({ id: `model:${gatewayCallPointOf(item)}`, label: gatewayCallPointOf(item), group: t('conversation.model') })),
        ...(keys.data?.keys ?? []).filter(key => Boolean(key.alias)).map(key => ({ id: `key:${key.alias}`, label: key.alias as string, group: t('conversation.client_key') })),
        ...(capabilities.data ?? []).map(capability => ({ id: `capability:${capability.name}`, label: capability.name, group: t('agent.mention.capability') })),
      ],
      emptyLabel: t('conversation.trigger.empty'),
    };
  }, [t, canAsk, canReplace, isRunning, hasTurns, isDemo, directory.data, keys.data, capabilities.data]);

  // ── frame ──────────────────────────────────────────────────────────────────

  const hasNoKeys = !isDemo && keys.isSuccess && keys.data.keys.length === 0;
  const runError = localError || errorCode;
  const notices = (
    <>
      {session.isError && (
        <LoadFailure title={t('agent.session.failed')} onRetry={() => void session.refetch()} />
      )}
      {hasNoKeys && (
        <Notice tone="info" title={t('pg.no_keys')} action={<Link to="/api-keys">{t('pg.manage_keys')}</Link>} />
      )}
      {!!session.data?.omitted && <Notice tone="info" title={t('agent.omitted')} />}
      {!!rejection && (
        <Notice
          tone="warning"
          data-testid="agent-rejected"
          onClose={() => setRejection(undefined)}
          title={t('agent.rejected', { reason: t(failureKey(rejection.code)) })}
          description={<code>{rejection.code}</code>}
          action={(
            <Button
              size="sm"
              disabled={isRunning || isAwaiting}
              onClick={() => {
                const text = rejection.text;
                setRejection(undefined);
                if (composerOf()?.getState().text === text) composerOf()?.setText('');
                void runtimeRef.current?.thread.append({ role: 'user', content: [{ type: 'text', text }] });
              }}
            >
              {t('common.retry')}
            </Button>
          )}
        />
      )}
      {!!runError && (
        <Notice
          tone="error"
          onClose={() => { setLocalError(''); clearError(); }}
          title={t(failureKey(runError))}
          description={<code>{runError}</code>}
        />
      )}
    </>
  );

  // An empty conversation is a place to start, not a frame waiting to be filled: the greeting, the
  // box and a few questions sit together in the middle of the page, and the box takes its place at
  // the bottom once there is a conversation above it.
  const isHero = !session.isPending && !hasTurns && !isRunning;

  // The page's own actions, on the conversation's lane. Starting over and connecting are the two a
  // reader goes looking for, so they are named where there is room. An empty conversation has
  // nothing to export or start over; the first question brings both, held until its run ends, so the
  // bar reaches the lane's two edges from the first word and nothing arrives in it later.
  const hasConversation = hasTurns || isRunning;
  const canExport = hasTurns && !isRunning && !isExporting;
  const bar = (
    <div className={styles['session-bar']}>
      <div className={cn(workspace['lane'], styles['session-lane'])}>
        {hasConversation && (
          <Button variant="ghost" className={styles['session-action']} data-testid="agent-new" aria-label={t('agent.new')} data-tip={isPhone ? t('agent.new') : undefined} icon={<MessageOutlined />} disabled={isRunning} onClick={() => void reset()}>
            <span className={styles['session-label']}>{t('agent.new')}</span>
          </Button>
        )}
        <span className={styles['session-spacer']} />
        {hasConversation && (
          <DropdownMenu open={isExportMenuOpen} onOpenChange={next => { if (canExport) setIsExportMenuOpen(next); }}>
            <DropdownMenuTrigger
              disabled={!canExport}
              render={(
                <Tooltip title={t('agent.export')} open={isExportMenuOpen ? false : undefined}>
                  <Button variant="ghost" aria-label={t('agent.export')} icon={<DownloadOutlined />} loading={isExporting} disabled={!canExport} />
                </Tooltip>
              )}
            />
            <DropdownMenuContent placement="bottomRight">
              <DropdownMenuGroup>
                {(['html', 'image', 'json'] as const).map(format => (
                  <DropdownMenuItem key={format} onClick={() => { setIsExportMenuOpen(false); exportConversation(format); }}>
                    {t(`agent.export.${format}`)}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuGroup>
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        <ToolButton variant="ghost" data-testid="agent-directory-open" label={t('agent.directory')} icon={<ToolOutlined />} onPointerEnter={warmDirectory} onFocus={warmDirectory} onClick={() => setDrawerView('directory')} />
        <Button variant="ghost" className={styles['session-action']} data-testid="agent-connect-open" aria-label={t('agent.connect')} icon={<LinkOutlined />} onPointerEnter={warmConnect} onFocus={warmConnect} onClick={() => setDrawerView('connect')}>
          <span className={styles['session-label']}>{t('agent.connect')}</span>
        </Button>
      </div>
    </div>
  );
  const hero = (
    <div className={cn(workspace['lane'], styles['hero'])} data-testid="agent-empty">
      <BrandArtwork shape="wordmark" height={24} className={styles['hero-mark']} label="Oh My CPA" />
      <p className={styles['hero-text']}>{t('agent.empty.description')}</p>
    </div>
  );
  const examples = (
    <div className={cn(workspace['lane'], styles['examples'])} role="group" aria-label={t('agent.examples')}>
      {(isDemo ? DEMO_STARTERS : STARTERS).map(({ label, prompt }) => (
        <ThreadPrimitive.Suggestion key={prompt} prompt={t(prompt)} send={isDemo} className={cn(workspace['example'], styles['starter'])} data-testid={isDemo ? 'agent-demo-example' : 'agent-starter'}>
          <span className={styles['starter-label']}>{t(label)}</span>
          <span className={styles['starter-prompt']}>{t(prompt)}</span>
        </ThreadPrimitive.Suggestion>
      ))}
    </div>
  );
  const transcript = React.useMemo(() => () => <AgentMessage />, []);
  const { refetch: refetchKeys } = keys;
  const { refetch: refetchCapabilities } = capabilities;
  const { refetch: refetchModels } = directory;
  const refreshTarget = React.useCallback(() => {
    void refetchKeys();
    void refetchCapabilities();
    if (fingerprint) void refetchModels();
  }, [refetchKeys, refetchCapabilities, refetchModels, fingerprint]);

  return (
    <AgentActionsContext.Provider value={actions}>
      <AgentCatalogContext.Provider value={catalog}>
        <AgentRunContext.Provider value={runView}>
          <AgentRuntimeProvider
            runtimeRef={runtimeRef}
            conversation={session.data}
            run={run}
            attachments={fileAdapter}
            takeSendOptions={takeSendOptions}
            isDisabled={!session.data}
            isSendDisabled={isAgentSendDisabled(isDemo, isFullyConfigured, isAwaiting)}
            onRejected={onRejected}
            onDecided={continueAfter}
          >
            <div ref={pageRef} className={cn(workspace['workspace'], styles['shell'])} data-testid="agent-page" data-hero={isHero || undefined} data-keyboard={isKeyboardOpen || undefined}>
              {/* The conversation is the page, so its name is not drawn; the outline still has it. */}
              <h1 className="sr-only">{t('nav.agent')}</h1>
              {bar}
              <main className={styles['shell-main']}>
                <div className={cn(workspace['lane'], workspace['notices'], styles['shell-notices'])}>{notices}</div>
                {session.isPending ? (
                  <ThreadPlaceholder testId="agent-loading" hasComposer={false} />
                ) : (
                  <AssistantThread
                    // The thread is one render behind the stored conversation, and for that render it
                    // is empty: the greeting is offered only when the conversation itself has no turns.
                    empty={isHero ? hero : undefined}
                    isCompact={isHero}
                    latestLabel={t('conversation.latest')}
                    testId="agent-transcript"
                    toolbar={(
                      <SelectionToolbarPrimitive.Root className={styles['selection-toolbar']}>
                        <SelectionToolbarPrimitive.Quote asChild>
                          <Button variant="ghost" size="sm" className={styles['selection-action']} icon={<QuoteOutlined />}>{t('agent.quote')}</Button>
                        </SelectionToolbarPrimitive.Quote>
                      </SelectionToolbarPrimitive.Root>
                    )}
                  >
                    {transcript}
                  </AssistantThread>
                )}
                {openOperation && isQuestion ? (
                  <div className={cn(workspace['lane'], workspace['composer'])} data-testid="agent-question-slot">
                    <QuestionPanel key={openOperation.id} operation={openOperation} onDecided={continueAfter} />
                  </div>
                ) : (
                  <AgentComposerArea
                    fingerprint={fingerprint}
                    model={model}
                    reasoningEffort={reasoningEffort}
                    endpoint={endpoint}
                    isRunning={isRunning}
                    isAwaiting={isAwaiting}
                    isTargetPending={!isTargetRestored && !session.isError}
                    isTargetRequired={!isDemo}
                    keys={keys.data?.keys ?? NO_KEYS}
                    models={models ?? NO_MODELS}
                    isKeysLoading={keys.isFetching}
                    isModelsLoading={directory.isFetching}
                    hasNoKeys={hasNoKeys}
                    hasNoModels={!isDemo && !!fingerprint && directory.isSuccess}
                    catalogue={catalogue}
                    onCatalogueWanted={onCatalogueWanted}
                    onTargetChange={chooseTarget}
                    onRefresh={refreshTarget}
                    approvalID={openOperation && openOperation.human_input !== 'answer' ? openOperation.id : ''}
                    onShowApproval={showApproval}
                    isFormWaiting={!!isDrawnQuestion}
                    isSkipping={isSkipping}
                    onSkipForm={skipQuestion}
                    editedFiles={editingTurnID ? editedMessage.files : undefined}
                    editedImageCount={newestTurn?.images?.length ?? 0}
                    onEditCancel={cancelEdit}
                    present={present}
                    onPresentClear={clearPresent}
                    usedTokens={newestTurn?.usage?.context_tokens}
                    windowTokens={referenceContextWindow(reference.data, model)}
                    triggers={triggers}
                  />
                )}
                {isHero && examples}
              </main>
              <AppDrawer
                widthKey={`agent_${shownViewRef.current}`}
                title={t(DRAWER_TITLES[shownViewRef.current])}
                open={!!drawerView}
                onClose={closeDrawer}
                width={shownViewRef.current === 'connect' ? 'wide' : 'narrow'}
                className={workspace['drawer']}
                data-testid="agent-drawer"
              >
                <React.Suspense fallback={<ListLoading rows={5} />}>
                  {shownViewRef.current === 'directory' && (
                    <CapabilityDirectory capabilities={capabilities.data ?? NO_CAPABILITIES} isPending={capabilities.isPending} isError={capabilities.isError} onRetry={() => void capabilities.refetch()} />
                  )}
                  {shownViewRef.current === 'connect' && <ExternalAgentGuide isDemo={isDemo} />}
                </React.Suspense>
              </AppDrawer>
            </div>
            {openUIApproval}
          </AgentRuntimeProvider>
        </AgentRunContext.Provider>
      </AgentCatalogContext.Provider>
    </AgentActionsContext.Provider>
  );
}
