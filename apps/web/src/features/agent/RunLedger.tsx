import React from 'react';
import { useAuiState } from '@assistant-ui/react';
import type { MessagePartState } from '@assistant-ui/react';
import { cn } from '@/shared/lib/utils';
import { LoadingOutlined, RightOutlined, StepsOutlined, WarningOutlined } from '../../shared/components/icons';
import { LiveElapsed } from '../../shared/components/workspace/LiveElapsed';
import { ReasoningBlock } from '../../shared/components/workspace/ReasoningBlock';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { useI18n } from '../../shared/i18n';
import type { TFunc } from '../../shared/i18n';
import { capabilityTitle } from '../../shared/i18n/capabilities';
import { axisOf, batchKey, isDrawnCall, isLedgerOpen, ledgerSummary } from './conversation/ledger';
import type { RunPhase } from './conversation/ledger';
import { argumentSummary, formatDuration } from './state';
import type { CallArtifact } from './thread';
import { useAgentRunView, useRunPhase, useTraces } from './tools/AgentViewContext';
import { LedgerAxisContext } from './tools/CapabilityCall';
import styles from './AgentPage.module.css';

/**
 * Where each part of an answer belongs. Reasoning and calls form a ledger, and the calls of one
 * model round a batch inside it; answer text and a drawn interface stand outside, because they are
 * the answer. A call alone in its round is still a batch of one, so a second call joining it never
 * remounts the first and closes what the reader had opened.
 *
 * `conversation/answerLayout.ts` states the same split for a saved copy of the conversation; the
 * two change together.
 */
export function ledgerPath(part: MessagePartState): readonly `group-${string}`[] {
  if (part.type === 'reasoning') return LEDGER_PATH;
  if (part.type !== 'tool-call' || isDrawnCall(part.toolName)) return NO_PATH;
  return ['group-ledger', `group-batch-${batchKey((part.artifact as CallArtifact | undefined)?.round)}`];
}

const LEDGER_PATH = ['group-ledger'] as const;
const NO_PATH = [] as const;

interface LedgerGroupPart {
  readonly indices: readonly number[];
}

function phaseLabel(phase: RunPhase, model: string, t: TFunc): string {
  switch (phase.kind) {
    case 'retrying':
      return t('agent.activity.retry', { retry: phase.retry });
    case 'thinking':
      return t('conversation.thinking');
    case 'calling': {
      const title = capabilityTitle(phase.name, t);
      const summary = argumentSummary(phase.argumentsText);
      return summary ? t('agent.ledger.calling', { name: title, arguments: summary }) : title;
    }
    case 'batch':
      return t('agent.ledger.batch', { count: phase.count });
    default:
      return model ? t('agent.ledger.connecting_model', { model }) : t('agent.ledger.connecting');
  }
}

/** The run's one sign of life: what it is doing, in words, and for how long. */
function PhaseLabel() {
  const { t } = useI18n();
  const { model, startedAtMS } = useAgentRunView();
  const phase = useRunPhase();
  return (
    <>
      <span
        key={phase.kind}
        className={cn(styles['ledger-label'], styles['is-phase'], workspace['live-text'], 'glyph-label is-clipped')}
        data-tone={phase.kind === 'retrying' ? 'warning' : undefined}
        role="status"
      >
        {phaseLabel(phase, model, t)}
      </span>
      <span className={cn(styles['ledger-elapsed'], 'glyph-label')} aria-hidden="true"><LiveElapsed startedAtMS={startedAtMS} isRunning /></span>
    </>
  );
}

/**
 * The run's line while nothing in the answer carries it: before the first output, and between a
 * drawn interface and what follows it. A ledger that is being written shows the same line as its
 * own head, so the two never stand together.
 */
export function RunLine() {
  const phase = useRunPhase();
  const isCarried = useAuiState(state => {
    const last = state.message.parts.at(-1);
    return !!last && ledgerPath(last).length > 0;
  });
  if (isCarried || phase.kind === 'answering') return null;
  return (
    <div className={styles['ledger-line']} data-testid="agent-run-line">
      <span className={styles['ledger-icon']} aria-hidden="true"><LoadingOutlined /></span>
      <PhaseLabel />
    </div>
  );
}

/**
 * A stretch of reasoning and calls as one timeline: a line that says how much work there was, and
 * under it the steps in the order they happened, on a rail and a shared time axis.
 *
 * The ledger the run is working in is open and its line names the current phase; one that holds a
 * call waiting on the operator stays open; one the answer has moved past folds to its summary, so
 * the answer is not pushed down by its own working. The reader's toggle wins in every case. A
 * stretch of reasoning alone is one step and needs no line above it.
 */
export function RunLedger({ group, children }: { group: LedgerGroupPart; children: React.ReactNode }) {
  const { t } = useI18n();
  const bodyID = React.useId();
  const [chosen, setChosen] = React.useState<boolean>();
  // Primitive selections: the row texts stream through the message, and none of them is read here.
  const callIDs = useAuiState(state => group.indices
    .flatMap(index => { const part = state.message.parts[index]; return part?.type === 'tool-call' ? [part.toolCallId] : []; })
    .join('\n'));
  const needsOperator = useAuiState(state => group.indices.some(index => {
    const part = state.message.parts[index];
    return part?.type === 'tool-call' && ((!!part.approval && part.approval.approved === undefined) || !!part.interrupt);
  }));
  // Still the end of a running answer: the next step, if there is one, lands here.
  const isActive = useAuiState(state => state.message.status?.type === 'running' && group.indices.at(-1) === state.message.parts.length - 1);
  const ids = React.useMemo(() => (callIDs ? callIDs.split('\n') : []), [callIDs]);
  const traces = useTraces(ids);
  const axis = React.useMemo(() => axisOf(traces), [traces]);
  const summary = React.useMemo(() => ledgerSummary(traces), [traces]);
  const hasCalls = ids.length > 0;
  const isOpen = !hasCalls || isLedgerOpen(chosen, isActive, needsOperator);
  // The steps are drawn from the first time the ledger is open and kept, so they are there to fold
  // away; a settled answer nobody opens draws none of them.
  const [hasOpened, setHasOpened] = React.useState(isOpen);
  React.useEffect(() => {
    if (isOpen) setHasOpened(true);
  }, [isOpen]);
  const steps = group.indices.length;
  return (
    <div
      className={styles['ledger']}
      data-testid="agent-ledger"
      data-active={isActive || undefined}
      data-sole={!hasCalls || undefined}
      data-aui-quote-selectable="false"
    >
      {hasCalls && (
        <button type="button" className={styles['ledger-line']} aria-expanded={isOpen} aria-controls={bodyID} onClick={() => setChosen(!isOpen)}>
          <span className={styles['ledger-icon']} data-tone={!isActive && needsOperator ? 'warning' : undefined} aria-hidden="true">
            {isActive ? <LoadingOutlined /> : needsOperator ? <WarningOutlined /> : <StepsOutlined />}
          </span>
          {isActive ? <PhaseLabel /> : (
            <span className={cn(styles['ledger-label'], 'glyph-label is-clipped')} data-tone={needsOperator ? 'warning' : undefined}>
              {needsOperator
                ? t('agent.ledger.awaiting')
                : summary.busyMS === undefined
                  ? t('agent.ledger.steps', { count: steps })
                  : t('agent.ledger.steps_in', { count: steps, duration: formatDuration(summary.busyMS) })}
            </span>
          )}
          {summary.failed > 0 && <span className={cn(styles['ledger-failed'], 'glyph-label')}>{t('agent.chain.failed', { count: String(summary.failed) })}</span>}
          <RightOutlined className={`rtl-mirror ${styles['ledger-caret']}`} aria-hidden="true" />
        </button>
      )}
      <div id={bodyID} className={styles['fold']} data-open={isOpen || undefined}>
        <div className={styles['fold-inner']}>
          <div className={styles['fold-bleed']}>
            {(isOpen || hasOpened) && (
              <LedgerAxisContext.Provider value={axis}>
                <div className={styles['ledger-body']}>{children}</div>
              </LedgerAxisContext.Provider>
            )}
          </div>
        </div>
      </div>
      {!hasCalls && isActive && <SoleReasoningPhase />}
    </div>
  );
}

/** Reasoning with no call beside it says "Thinking" itself; only the time, or a retry, is left to say. */
function SoleReasoningPhase() {
  const { startedAtMS } = useAgentRunView();
  const phase = useRunPhase();
  if (phase.kind === 'retrying') {
    return (
      <div className={styles['ledger-line']}>
        <span className={styles['ledger-icon']} aria-hidden="true"><LoadingOutlined /></span>
        <PhaseLabel />
      </div>
    );
  }
  return <span className={styles['ledger-sole-elapsed']} aria-hidden="true"><LiveElapsed startedAtMS={startedAtMS} isRunning /></span>;
}

/** The calls of one model round. Two or more are bracketed: the model asked for them together. */
export function LedgerBatchRows({ group, children }: { group: LedgerGroupPart; children: React.ReactNode }) {
  const { t } = useI18n();
  const isTogether = group.indices.length > 1;
  return (
    <div className={styles['ledger-batch']} data-together={isTogether || undefined} role={isTogether ? 'group' : undefined} aria-label={isTogether ? t('agent.ledger.together') : undefined}>
      {isTogether && <span key="label" className={styles['ledger-batch-label']} aria-hidden="true">{t('agent.ledger.together')}</span>}
      <React.Fragment key="rows">{children}</React.Fragment>
    </div>
  );
}

/** Text already this long when it is first drawn began before this page was watching, so its start is unknown. */
const FRESH_REASONING_CHARS = 200;

/**
 * Reasoning as a ledger step. The stored turn carries no times for it, so the duration is measured
 * here while it streams and shown only for reasoning this page saw begin. It counts from when the
 * model began to reason, not from its first text: some models send a summary only once they are done.
 */
export function LedgerReasoning({ text, isThinking }: { text: string; isThinking: boolean }) {
  const { live } = useAgentRunView();
  const startedAt = React.useRef(isThinking && text.length < FRESH_REASONING_CHARS ? live.getState().thoughtAtMS ?? Date.now() : 0);
  const [durationMS, setDurationMS] = React.useState<number>();
  React.useEffect(() => {
    if (isThinking || !startedAt.current) return;
    setDurationMS(Date.now() - startedAt.current);
    startedAt.current = 0;
  }, [isThinking]);
  return <ReasoningBlock variant="row" text={text} isThinking={isThinking} durationMS={durationMS} />;
}
