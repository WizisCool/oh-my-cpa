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
import { ActionBarPrimitive, MessagePartPrimitive, MessagePrimitive, useAuiState } from '@assistant-ui/react';
import type { MessagePartState } from '@assistant-ui/react';
import { cn } from '@/shared/lib/utils';
import { useTimeZone } from '../../shared/utils/TimeZoneProvider';
import { CheckOutlined, ClockCircleOutlined, CopyOutlined, DatabaseOutlined, EditOutlined, FileTextOutlined, PaperClipOutlined, ReloadOutlined } from '../../shared/components/icons';
import { StreamingMarkdown } from '../../shared/components/workspace/StreamingMarkdown';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { workspaceStatusTone } from '../../shared/components/workspace/conversationLabels';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { agentSnapshot } from './conversation/conversationSnapshot';
import { useConversationExport } from '../../shared/components/workspace/useConversationExport';
import { isOpenUITool, PRESENT_HTML, PROMPT_OPENUI } from './conversation/types';
import { isProgramText } from './conversation/openui/program';
import type { Turn } from './conversation/types';
import { useI18n } from '../../shared/i18n';
import { formatTokens } from '../../shared/types/tokenDisplay';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import { failureKey, formatClock, formatDuration, isAwaitingAnswer, statusTone, turnDuration, turnLabelKey } from './state';
import { readTurnImages } from './api';
import type { AgentMessageCustom } from './thread';
import { formatBytes } from '../../shared/utils/format';
import { LedgerBatchRows, LedgerReasoning, ledgerPath, RunLedger, RunLine } from './RunLedger';
import { useAgentActions, useAgentCatalog, useLedgerSummary } from './tools/AgentViewContext';
import { ToolFallback } from './tools/registry';
import { OpenUIText, OpenUISurface } from './tools/openui';
import { HTMLSurface } from './tools/html';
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
              <span className={`${styles['sent-file-name']} glyph-label is-clipped`}>{file.name}</span>
              <span className={`${styles['sent-file-size']} glyph-label`}>{formatBytes(file.bytes)}</span>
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
 * A settled turn's facts and actions share the conversation's portable export. Memoised on the
 * stored turn and fed by contexts that do not carry the run, so it stays still while one streams.
 */
const TurnFooter = React.memo(function TurnFooter({ turn }: { turn: Turn }) {
  useTimeZone();
  const { t, lang } = useI18n();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const { isExporting, exportSnapshot } = useConversationExport('agent');
  const duration = turnDuration(turn);
  const clock = formatClock(turn.started_at_ms, lang);
  const { calls, failed } = useLedgerSummary(turn.id);
  const { replaceableTurnID } = useAgentCatalog();
  const { retryTurn, editTurn } = useAgentActions();
  // The footer answers two questions a reader asks of a finished answer: did it succeed, and how
  // much did it cost. The clock, the round count and the call count stay reachable on the status
  // line instead of standing beside it as a row of unrelated readouts.
  const hasRounds = (turn.rounds ?? 0) > 0;
  const detail = clock || hasRounds ? {
    rows: [
      clock ? { label: t('agent.foot.started'), value: clock } : null,
      hasRounds ? { label: t('agent.foot.rounds_label'), value: String(turn.rounds) } : null,
      hasRounds ? { label: t('agent.foot.calls_label'), value: String(calls) } : null,
      failed > 0 ? { label: t('agent.status.error'), value: String(failed) } : null,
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
        <span className={workspace['metric']}><ClockCircleOutlined aria-hidden="true" /><span className="glyph-label">{formatDuration(duration)}</span></span>
      )}
      {turn.usage?.total_tokens !== undefined && (
        <Tooltip title={t('agent.foot.tokens')}>
          <span className={workspace['metric']}><DatabaseOutlined aria-hidden="true" /><span className="glyph-label">{formatTokens(turn.usage.total_tokens, tokenStyle)}</span></span>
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
});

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
  return (
    <MessagePrimitive.Root className={workspace['message']} data-role="assistant">
      <div className={workspace['answer']} data-testid={isLive ? 'agent-running' : 'agent-turn'}>
        <MessagePrimitive.GroupedParts groupBy={ledgerPath} indicator="never">
          {({ part, children }) => {
            if ('indices' in part) {
              return part.type === 'group-ledger'
                ? <RunLedger group={part}>{children}</RunLedger>
                : <LedgerBatchRows group={part}>{children}</LedgerBatchRows>;
            }
            switch (part.type) {
              case 'text':
                return isProgramText(part.text) ? (
                  <OpenUISurface tool="text" isStreaming={part.status.type === 'running'}>
                    <OpenUIText program={part.text} isStreaming={part.status.type === 'running'} />
                  </OpenUISurface>
                ) : (
                  <div className={styles['prose']} data-aui-quote-selectable>
                    <StreamingMarkdown content={part.text} isStreaming={part.status.type === 'running'} externalImageLabel={t('conversation.external_image')} />
                  </div>
                );
              case 'reasoning':
                return <LedgerReasoning text={part.text} isThinking={part.status.type === 'running'} />;
              case 'tool-call': {
                // A page is the answer itself: drawn where the model wrote it, and a call the
                // console refused stays a call row, which is where its code and detail are read.
                if (part.toolName === PRESENT_HTML && !part.isError) {
                  return <HTMLSurface key={part.toolCallId} argumentsText={part.argsText} isStreaming={part.status.type === 'running'} />;
                }
                // A refused program is a call row, which is where its code and detail are read.
                if (isOpenUITool(part.toolName) && !part.isError && part.toolUI) {
                  const answer = formAnswer(part);
                  return (
                    <>
                      <OpenUISurface key={part.toolCallId} tool={part.toolName} isStreaming={part.status.type === 'running'}>{part.toolUI}</OpenUISurface>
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
        {isLive ? <RunLine /> : turn && <TurnFooter turn={turn} />}
      </div>
    </MessagePrimitive.Root>
  );
}
