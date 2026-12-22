import React from 'react';
import { useDirection } from '@/shared/components/ui/direction';
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogTitle,
} from '@/shared/components/ui/dialog';
import { OVERLAY_Z } from '@/shared/components/ui/overlay-z';
import { ChevronLeft, ChevronRight, X } from 'lucide-react';
import { Button } from '@/shared/components/ui/button';
import { ActionBarPrimitive, MessagePartPrimitive, MessagePrimitive, groupPartByType, useAuiState } from '@assistant-ui/react';
import type { MessagePartState } from '@assistant-ui/react';
import { cn } from '@/shared/lib/utils';
import { useTimeZone } from '../../shared/utils/TimeZoneProvider';
import { CheckOutlined, ClockCircleOutlined, CopyOutlined, DatabaseOutlined, EditOutlined, FileTextOutlined, PaperClipOutlined, ReloadOutlined, RightOutlined, StepsOutlined } from '../../shared/components/icons';
import { ModelMarkdown } from '../../shared/components/workspace/ModelMarkdown';
import { ReasoningBlock } from '../../shared/components/workspace/ReasoningBlock';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { workspaceStatusTone } from '../../shared/components/workspace/conversationLabels';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { agentSnapshot } from './conversation/conversationSnapshot';
import { useConversationExport } from '../../shared/components/workspace/useConversationExport';
import { isOpenUITool, PRESENT_HTML, PRESENT_OPENUI, PROMPT_OPENUI } from './conversation/types';
import { isProgramText } from './conversation/openui/program';
import type { Turn } from './conversation/types';
import { useI18n } from '../../shared/i18n';
import { formatTokens } from '../../shared/types/tokenDisplay';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import { failureKey, formatClock, formatDuration, isAwaitingAnswer, statusTone, turnDuration, turnLabelKey } from './state';
import { readTurnImages } from './api';
import type { AgentMessageCustom } from './thread';
import { formatBytes } from '../../shared/utils/format';
import { useAgentView } from './tools/AgentViewContext';
import { ToolFallback } from './tools/registry';
import { OpenUIText, OpenUISurface } from './tools/openui';
import { HTMLSurface } from './tools/html';
import { LiveElapsed } from '../../shared/components/workspace/LiveElapsed';
import styles from './AgentPage.module.css';
import { Tooltip } from '../../shared/components/common/Tooltip';

// User text is plain content, not a paragraph with browser-default vertical margins.
const USER_PART_COMPONENTS = { Text: () => <MessagePartPrimitive.Text smooth={false} /> };

/**
 * The answer a form was submitted with, as the operator's own message.
 *
 * A `prompt_openui` submission continues the same turn, so without this the operator's choice and
 * the answer that follows it would be one block of assistant text. The submission is drawn where
 * it was made - under the form, in the message bubble they would have sent - while the turn it
 * belongs to is the one still running.
 */
function formAnswer(part: MessagePartState): string {
  if (part.type !== 'tool-call' || part.toolName !== PROMPT_OPENUI) return '';
  const result = part.result as { message?: unknown } | undefined;
  return typeof result?.message === 'string' ? result.message : '';
}

/** The operator's message. */
export function AgentUserMessage() {
  const { t } = useI18n();
  const files = useAuiState(state => (state.message.metadata?.custom as AgentMessageCustom | undefined)?.files);
  const present = useAuiState(state => (state.message.metadata?.custom as AgentMessageCustom | undefined)?.present);
  const images = useAuiState(state => (state.message.metadata?.custom as AgentMessageCustom | undefined)?.images);
  const hasText = useAuiState(state => state.message.parts.some(part => part.type === 'text' && part.text.length > 0));
  return (
    <MessagePrimitive.Root className={workspace['message']} data-role="user">
      {(!!files?.length || present) && (
        <div className={styles['sent-files']} data-testid="agent-sent-files">
          {present === 'text' && <span className={styles['sent-file']} data-tone="accent" data-testid="agent-sent-present">{t('agent.present.text')}</span>}
          {files?.map((file, index) => (
            <span key={`${file.name}:${index}`} className={styles['sent-file']}>
              <PaperClipOutlined aria-hidden="true" />
              <span className={styles['sent-file-name']}>{file.name}</span>
              <span className={styles['sent-file-size']}>{formatBytes(file.bytes)}</span>
            </span>
          ))}
        </div>
      )}
      {!!images?.length && <SentImageGallery images={images} />}
      {hasText && (
        <div dir="auto" className={cn(workspace['user-bubble'], workspace['user-text'])} data-aui-quote-selectable>
          <MessagePrimitive.Parts components={USER_PART_COMPONENTS} />
        </div>
      )}
    </MessagePrimitive.Root>
  );
}

function SentImageGallery({ images }: { images: readonly string[] }) {
  const direction = useDirection();
  const { t } = useI18n();
  const [activeIndex, setActiveIndex] = React.useState<number | null>(null);
  const count = images.length;
  const isOpen = activeIndex !== null && activeIndex < count;

  return (
    <>
      <div className={styles['sent-images']} data-testid="agent-sent-images">
        {images.map((src, index) => (
          <button
            key={`${index}:${src.slice(-24)}`}
            type="button"
            className={styles['sent-image-btn']}
            onClick={() => setActiveIndex(index)}
            aria-label={t('agent.image.alt', { n: index + 1 })}
          >
            <img
              className={styles['sent-image']}
              src={src}
              alt={t('agent.image.alt', { n: index + 1 })}
            />
          </button>
        ))}
      </div>
      <Dialog
        open={isOpen}
        onOpenChange={(next) => {
          if (!next) setActiveIndex(null);
        }}
      >
        <DialogContent
          zIndex={OVERLAY_Z.lightbox}
          viewportClassName="p-6"
          onViewportClick={() => setActiveIndex(null)}
          className="max-h-[90dvh] w-auto max-w-[92vw] flex-row items-center justify-center rounded-none bg-transparent p-0 shadow-none"
          onClick={(event) => event.stopPropagation()}
          onKeyDown={(event) => {
            if (!isOpen || count < 2) return;
            if (event.key === (direction === 'rtl' ? 'ArrowRight' : 'ArrowLeft')) setActiveIndex((activeIndex - 1 + count) % count);
            else if (event.key === (direction === 'rtl' ? 'ArrowLeft' : 'ArrowRight')) setActiveIndex((activeIndex + 1) % count);
          }}
        >
          <DialogTitle className="sr-only">
            {t('agent.image.alt', { n: (isOpen ? activeIndex : 0) + 1 })}
          </DialogTitle>
          {isOpen && (
            <img
              src={images[activeIndex]}
              alt={t('agent.image.alt', { n: activeIndex + 1 })}
              className="max-h-[86dvh] max-w-[88vw] rounded-lg bg-card object-contain shadow-overlay"
            />
          )}
          {count > 1 && isOpen && (
            <>
              <button
                type="button"
                aria-label={t('common.record_previous')}
                onClick={() => setActiveIndex((activeIndex - 1 + count) % count)}
                className="absolute start-3 inline-flex size-9 items-center justify-center rounded-md border-0 bg-elevated/90 text-foreground shadow-float hover:bg-elevated focus-visible:outline-none focus-visible:shadow-focus cursor-pointer"
              >
                <ChevronLeft className="rtl-mirror size-4" aria-hidden="true" />
              </button>
              <button
                type="button"
                aria-label={t('common.record_next')}
                onClick={() => setActiveIndex((activeIndex + 1) % count)}
                className="absolute end-3 inline-flex size-9 items-center justify-center rounded-md border-0 bg-elevated/90 text-foreground shadow-float hover:bg-elevated focus-visible:outline-none focus-visible:shadow-focus cursor-pointer"
              >
                <ChevronRight className="rtl-mirror size-4" aria-hidden="true" />
              </button>
            </>
          )}
          <DialogClose
            aria-label={t('common.close')}
            className="absolute -top-3 -end-3 inline-flex size-8 items-center justify-center rounded-md border-0 bg-elevated text-foreground shadow-float hover:bg-secondary focus-visible:outline-none focus-visible:shadow-focus cursor-pointer"
          >
            <X className="size-4" aria-hidden="true" />
          </DialogClose>
        </DialogContent>
      </Dialog>
    </>
  );
}

/**
 * Reasoning and capability calls form the answer's chain of thought; the answer stays outside it.
 * An OpenUI call is the answer, so it is drawn where the model made it, as the interface itself
 * and never folded into the working above it.
 *
 * `features/agent/conversation/answerLayout.ts` states the same rule as a plain function for a saved copy of the
 * conversation; the two change together.
 */
const GROUP_BY = groupPartByType({
  reasoning: ['group-chain'],
  'tool-call': ['group-chain'],
  [`tool-call:${PRESENT_OPENUI}`]: [],
  [`tool-call:${PRESENT_HTML}`]: [],
  [`tool-call:${PROMPT_OPENUI}`]: [],
});

type GroupPart = { readonly type: `group-${string}`; readonly indices: readonly number[] };

/**
 * A stretch of reasoning and calls, as a timeline: one line that says how much work
 * there was, and under it the steps in the order they happened, joined by a rail.
 *
 * The stretch the run is working in right now is open, as is one where a call needs the operator;
 * a stretch the answer has moved past folds to its summary, so the answer is not pushed down by
 * its own working. The reader's toggle wins either way. A stretch of reasoning alone needs no
 * frame around it.
 */
function ChainGroup({ group, children }: { group: GroupPart; children: React.ReactNode }) {
  const { t } = useI18n();
  const parts = useAuiState(state => state.message.parts) as readonly MessagePartState[];
  const isRunning = useAuiState(state => state.message.status?.type === 'running');
  const [chosen, setChosen] = React.useState<boolean>();
  const bodyID = React.useId();
  const members = group.indices.map(index => parts[index]).filter(Boolean);
  const calls = members.filter(part => part.type === 'tool-call');
  const needsOperator = calls.some(part => part.type === 'tool-call' && ((part.approval && part.approval.approved === undefined) || part.interrupt));
  // Still the end of a running answer: the next step, if there is one, lands here.
  const isActive = isRunning && group.indices.at(-1) === parts.length - 1;
  const isOpen = chosen ?? (isActive || needsOperator);
  // The steps are drawn from the first time the timeline is open and kept, so they are there to
  // fold away; a settled answer nobody opens draws none of them.
  const [hasOpened, setHasOpened] = React.useState(isOpen);
  React.useEffect(() => {
    if (isOpen) setHasOpened(true);
  }, [isOpen]);
  if (calls.length === 0) return <>{children}</>;
  const failed = calls.filter(part => part.type === 'tool-call' && part.isError).length;
  return (
    <div className={styles['chain']} data-testid="agent-chain" data-active={isActive || undefined} data-aui-quote-selectable="false">
      <button type="button" className={styles['chain-toggle']} aria-expanded={isOpen} aria-controls={bodyID} onClick={() => setChosen(!isOpen)}>
        <span className={styles['chain-icon']} aria-hidden="true"><StepsOutlined /></span>
        {/* The open timeline shows which step is running; folded, the summary has to. */}
        <span className={isActive && !isOpen ? workspace['live-text'] : undefined}>
          {t(isActive ? 'agent.chain.working' : 'agent.chain.used', { count: String(calls.length) })}
        </span>
        {failed > 0 && <span className={styles['chain-failed']}>{t('agent.chain.failed', { count: String(failed) })}</span>}
        <RightOutlined className={styles['chain-caret']} aria-hidden="true" />
      </button>
      <div id={bodyID} className={styles['fold']} data-open={isOpen || undefined}>
        <div className={styles['fold-inner']}>
          <div className={styles['fold-bleed']}>
            {(isOpen || hasOpened) && <div className={styles['chain-body']}>{children}</div>}
          </div>
        </div>
      </div>
    </div>
  );
}

/**
 * That the run is alive and for how long: a spinner alone cannot tell working from stuck.
 *
 * Reasoning and a running call say what they are where they are drawn - the disclosure reads
 * "Thinking", the call's row carries its title - so the strip names a phase only when nothing in
 * the answer does: waiting on the model, or retrying it. One mark and one timer for the whole
 * transcript is what keeps the phases from reading as separate widgets.
 */
function ActivityStrip() {
  const { t } = useI18n();
  const { activity } = useAgentView();
  if (!activity) return null;
  const label = activity.retry ? t('agent.activity.retry', { retry: activity.retry })
    : activity.runningCall || activity.isThinking ? '' : t('agent.activity.waiting');
  return (
    <div className={styles['activity']} role="status" aria-live="polite" data-testid="agent-activity">
      {label && <span className={styles['activity-label']}><span className={workspace['live-text']}>{label}</span></span>}
      <span className={workspace['metric']}><LiveElapsed startedAtMS={activity.startedAtMS} isRunning /></span>
    </div>
  );
}

/** A settled turn's facts and actions share the conversation's portable export. */
function TurnFooter({ turn }: { turn: Turn }) {
  useTimeZone();
  const { t, lang } = useI18n();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const { isExporting, exportSnapshot } = useConversationExport('agent');
  const duration = turnDuration(turn);
  const clock = formatClock(turn.started_at_ms, lang);
  const calls = turn.traces.length;
  const { replaceableTurnID, retryTurn, editTurn } = useAgentView();
  // The footer answers two questions a reader asks of a finished answer: did it succeed, and how
  // much did it cost. The clock, the round count and the call count stay reachable on the status
  // line instead of standing beside it as a row of unrelated readouts.
  const hasRounds = (turn.rounds ?? 0) > 0;
  const detail = clock || hasRounds ? {
    rows: [
      clock ? { label: t('agent.foot.started'), value: clock } : null,
      hasRounds ? { label: t('agent.foot.rounds_label'), value: String(turn.rounds) } : null,
      hasRounds ? { label: t('agent.foot.calls_label'), value: String(calls) } : null,
    ].filter((row) => row !== null),
  } : null;
  return (
    <div className={workspace['message-foot']}>
      <Tooltip card={detail}>
        {/* Focusable so the clock and the round and call counts are reachable from the keyboard and
            by touch: a tooltip that only answers a pointer hides them from everyone else. */}
        <StatusLabel
          tone={workspaceStatusTone(statusTone(turn.status, turn.code))}
          data-testid="agent-status"
          tabIndex={detail ? 0 : undefined}
        >
          {t(isAwaitingAnswer(turn) ? 'agent.status.question' : turnLabelKey(turn))}
        </StatusLabel>
      </Tooltip>
      {duration !== undefined && (
        <span className={workspace['metric']}><ClockCircleOutlined aria-hidden="true" />{formatDuration(duration)}</span>
      )}
      {turn.usage?.total_tokens !== undefined && (
        <Tooltip title={t('agent.foot.tokens')}>
          <span className={workspace['metric']}><DatabaseOutlined aria-hidden="true" />{formatTokens(turn.usage.total_tokens, tokenStyle)}</span>
        </Tooltip>
      )}
      <span className={workspace['foot-spacer']} />
      <ActionBarPrimitive.Root className={workspace['foot-actions']}>
        {replaceableTurnID === turn.id && (
          <>
            <Tooltip title={t('agent.turn.retry')}>
              <Button variant="ghost" size="sm" aria-label={t('agent.turn.retry')} icon={<ReloadOutlined />} onClick={retryTurn} />
            </Tooltip>
            <Tooltip title={t('agent.turn.edit')}>
              <Button variant="ghost" size="sm" aria-label={t('agent.turn.edit')} icon={<EditOutlined />} onClick={editTurn} />
            </Tooltip>
          </>
        )}
        <Tooltip title={t('conversation.copy_answer')}>
          <ActionBarPrimitive.Copy asChild>
            <Button variant="ghost" size="sm" aria-label={t('conversation.copy_answer')} className={styles['copy-action']}>
              <span className={styles['copy-idle']}><CopyOutlined /></span>
              <span className={styles['copy-done']}><CheckOutlined /></span>
            </Button>
          </ActionBarPrimitive.Copy>
        </Tooltip>
        <Tooltip title={t('agent.export.answer')}>
          <Button variant="ghost" size="sm" aria-label={t('agent.export.answer')} icon={<FileTextOutlined />} loading={isExporting}
            disabled={isExporting || turn.status === 'running'}
            onClick={() => void readTurnImages([turn]).then(images => exportSnapshot(agentSnapshot({ id: '', revision: 0, model: '', client_key_fingerprint: '', omitted: 0, turns: [turn] }, images), 'html'))}
          />
        </Tooltip>
      </ActionBarPrimitive.Root>
    </div>
  );
}

/**
 * One thread message, drawn by the role of the message it is bound to rather than the role the
 * thread's render callback saw: the runtime can place its own placeholder where a message was.
 */
export function AgentMessage() {
  const role = useAuiState(state => state.message.role);
  return role === 'user' ? <AgentUserMessage /> : <AgentAssistantMessage />;
}

/**
 * One answer, drawn in the order it happened: a model may reason, say something, call
 * capabilities, reason again and answer, so the turn is a sequence of parts rather than fixed slots.
 * A turn that failed says so on the message itself, in a sentence with the code beneath it.
 */
export function AgentAssistantMessage() {
  const { t } = useI18n();
  const custom = useAuiState(state => state.message.metadata.custom) as AgentMessageCustom;
  const turn = custom.turn;
  const isLive = !!custom.isLive;
  const failure = turn?.code && turn.code !== 'cancelled' ? turn.code : '';
  // A message that draws an interface or a page takes the page's wide lane; one that only speaks
  // stays in the reading lane, which is what keeps a paragraph from stretching across a monitor.
  const hasInterface = useAuiState(state => state.message.parts.some(part => (
    part.type === 'text'
      ? isProgramText(part.text)
      : part.type === 'tool-call' && !part.isError && (isOpenUITool(part.toolName) || part.toolName === PRESENT_HTML)
  )));
  return (
    <MessagePrimitive.Root className={workspace['message']} data-role="assistant" data-wide={hasInterface || undefined}>
      <div className={workspace['answer']} data-testid={isLive ? 'agent-running' : 'agent-turn'}>
        <MessagePrimitive.GroupedParts groupBy={GROUP_BY} indicator="never">
          {({ part, children }) => {
            switch (part.type) {
              case 'group-chain':
                return <ChainGroup group={part as GroupPart}>{children}</ChainGroup>;
              case 'text':
                return isProgramText(part.text) ? (
                  <OpenUISurface tool="text">
                    <OpenUIText program={part.text} isStreaming={part.status.type === 'running'} />
                  </OpenUISurface>
                ) : (
                  <div className={styles['prose']} data-aui-quote-selectable>
                    <ModelMarkdown content={part.text} isStreaming={part.status.type === 'running'} externalImageLabel={t('conversation.external_image')} />
                  </div>
                );
              case 'reasoning':
                return <div className={styles['prose']}><ReasoningBlock text={part.text} isThinking={part.status.type === 'running'} /></div>;
              case 'tool-call': {
                // A page is the answer itself: drawn where the model wrote it, and a call the
                // console refused stays a call row, which is where its code and detail are read.
                if (part.toolName === PRESENT_HTML && !part.isError) {
                  return <HTMLSurface argumentsText={part.argsText} isStreaming={part.status.type === 'running'} />;
                }
                // A refused program is a call row, which is where its code and detail are read.
                if (isOpenUITool(part.toolName) && !part.isError && part.toolUI) {
                  const answer = formAnswer(part);
                  return (
                    <>
                      <OpenUISurface tool={part.toolName}>{part.toolUI}</OpenUISurface>
                      {!!answer && (
                        <div className={cn(workspace['message'], workspace['is-answer'])} data-testid="agent-form-answer">
                          <div className={cn(workspace['user-bubble'], workspace['user-text'])} data-aui-quote-selectable>{answer}</div>
                        </div>
                      )}
                    </>
                  );
                }
                return <ToolFallback {...part} />;
              }
              default:
                return null;
            }
          }}
        </MessagePrimitive.GroupedParts>
        {failure && !isLive && (
          <MessagePrimitive.Error>
            <div className={styles['failure']} role="alert" data-tone={statusTone(turn?.status ?? 'error', turn?.code)}>
              <span>{t(failureKey(failure))}</span>
              {turn?.failure?.retry_exhausted && <span>{t('agent.error.retries_exhausted')}</span>}
              {!!turn?.failure?.upstream_status && <span>{t('agent.error.upstream_status', { status: turn.failure.upstream_status })}</span>}
              {turn?.failure?.parameter && <span>{t('agent.error.parameter', { parameter: turn.failure.parameter })}</span>}
              <code>{failure}</code>
            </div>
          </MessagePrimitive.Error>
        )}
        {isLive ? <ActivityStrip /> : turn && <TurnFooter turn={turn} />}
      </div>
    </MessagePrimitive.Root>
  );
}
