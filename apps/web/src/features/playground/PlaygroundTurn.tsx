import { formatErrorCode } from '../../shared/utils/format';
import React from 'react';
import { Link } from 'react-router-dom';
import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/shared/components/ui/dropdown-menu';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import { ActionBarPrimitive, ComposerPrimitive, MessagePrimitive, useAuiState } from '@assistant-ui/react';
import { cn } from '@/shared/lib/utils';
import { BugOutlined, EditOutlined, FileTextOutlined, MoreOutlined, ReloadOutlined, SwapOutlined } from '../../shared/components/icons';
import { CodeBody } from '../../shared/components/common/CodeBody';
import { CodeFrame } from '../../shared/components/common/CodeFrame';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { useToast } from '../../shared/components/feedback';
import { workspaceStatusTone } from '../../shared/components/workspace/conversationLabels';
import { ModelMark } from '../../shared/components/workspace/ModelMark';
import { ReasoningBlock } from '../../shared/components/workspace/ReasoningBlock';
import { StreamingMarkdown } from '../../shared/components/workspace/StreamingMarkdown';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n';
import { copyText } from '../../shared/utils/clipboard';
import { effectiveModel, extractThinking, hasOmittedImage, replyJSON, turnTone } from './state';
import type { Turn } from './state';
import { diagnoseError } from './errors';
import type { PlaygroundErrorAction } from './errors';
import type { PlaygroundMessageCustom } from './runtime';
import { telemetryText, thoughtDurationMS } from './telemetry';
import { factLine, TurnTelemetry, useTurnFacts } from './TurnTelemetry';
import styles from './PlaygroundPage.module.css';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { Tooltip } from '../../shared/components/common/Tooltip';

/**
 * What a turn can do beyond itself, shared by every answer in the transcript. The page provides it
 * once with stable callbacks, so an answer re-renders for its own turn and not for the page.
 */
export interface PlaygroundTurnActions {
  canEdit: boolean;
  canRetry: boolean;
  /** Re-running needs a key and no run in flight. */
  canRerun: boolean;
  /** The recent call points the current key serves, newest first. */
  rerunModels: readonly string[];
  /** Whether the turn can be replayed; says why not when it cannot. */
  isReplayable: (turn: Turn) => boolean;
  onInspect: (turn: Turn) => void;
  /** Opens the turn's request record over the conversation. */
  onOpenRecord: (turn: Turn) => void;
  /** Leaves for the request records, filtered to the turn's request. */
  onOpenRequests: (turn: Turn) => void;
  onRerun: (turn: Turn, model: string) => void;
  onChooseRerun: (turn: Turn) => void;
  onErrorAction: (turn: Turn, action: PlaygroundErrorAction) => void;
}

export const PlaygroundTurnContext = React.createContext<PlaygroundTurnActions | null>(null);

function useTurnActions(): PlaygroundTurnActions {
  const actions = React.useContext(PlaygroundTurnContext);
  if (!actions) throw new Error('PlaygroundTurnContext is missing');
  return actions;
}

/** The operator's message: its text and the images that went with it. */
const UserContent = React.memo(function UserContent({ turn }: { turn: Turn }) {
  const { t } = useI18n();
  const text = turn.user.content.flatMap(part => (part.type === 'text' ? [part.text] : [])).join('\n');
  const images = turn.user.content.flatMap(part => (part.type === 'image_url' ? [part.image_url.url] : []));
  return (
    <div>
      {text && <div className={workspace['user-text']}>{text}</div>}
      {images.length > 0 && (
        <div className={workspace['user-images']}>
          {/* A stored image that was too large to keep is a placeholder, not a URL. */}
          {images.map((url, position) => (url.startsWith('data:')
            ? <img key={position} src={url} alt={t('pg.attached_image')} />
            : <span key={position} className={styles['image-omitted']}>{t('pg.attached_image')}</span>))}
        </div>
      )}
    </div>
  );
});

/**
 * The operator's message as a thread message. The last one can be edited in place: the edit is
 * the same request asked again with different words (`editedTurn`), so it replaces the answer
 * below it rather than adding a turn. A re-run repeats the question, so its message is not drawn
 * a second time: the answers to one question sit together under it.
 */
export function UserMessage() {
  const { t } = useI18n();
  const { canEdit } = useTurnActions();
  const turn = useAuiState(state => (state.message.metadata.custom as Partial<PlaygroundMessageCustom>).turn);
  const isLast = useAuiState(state => state.message.isLast || state.thread.messages.at(-2)?.id === state.message.id);
  const isEditing = useAuiState(state => state.message.composer.isEditing);
  if (!turn) return null;
  if (isEditing) {
    return (
      <MessagePrimitive.Root className={workspace['message']} data-role="user">
        <ComposerPrimitive.Root className={cn(workspace['composer-frame'], styles['edit-frame'])}>
          <div className={workspace['composer-body']}>
            <ComposerPrimitive.Input className={workspace['composer-input']} aria-label={t('pg.edit_message')} submitMode="enter" minRows={1} maxRows={8} />
          </div>
          <div className={workspace['composer-foot']}>
            <span className={workspace['composer-foot-start']} />
            <ComposerPrimitive.Cancel asChild><Button size="sm">{t('common.cancel')}</Button></ComposerPrimitive.Cancel>
            <ComposerPrimitive.Send asChild><Button size="sm" variant="primary">{t('pg.edit_send')}</Button></ComposerPrimitive.Send>
          </div>
        </ComposerPrimitive.Root>
      </MessagePrimitive.Root>
    );
  }
  if (turn.rerunOf) {
    return (
      <MessagePrimitive.Root className={cn(workspace['message'], styles['rerun-note'])} data-role="user" data-rerun="">
        <span className={styles['rerun-label']}>
          <SwapOutlined aria-hidden="true" />
          <span className="glyph-label">{t('pg.rerun.note')}</span>
        </span>
      </MessagePrimitive.Root>
    );
  }
  return (
    <MessagePrimitive.Root className={workspace['message']} data-role="user">
      <div className={workspace['user-bubble']}>
        <UserContent turn={turn} />
      </div>
      {canEdit && isLast && (
        <ActionBarPrimitive.Root className={workspace['foot-actions']}>
          <Tooltip title={t('pg.edit_message')}>
            <ActionBarPrimitive.Edit asChild>
              <Button variant="ghost" size="sm" aria-label={t('pg.edit_message')} icon={<EditOutlined />} />
            </ActionBarPrimitive.Edit>
          </Tooltip>
        </ActionBarPrimitive.Root>
      )}
    </MessagePrimitive.Root>
  );
}

/**
 * One thread message, drawn by the role of the message it is bound to. The role is read here rather
 * than from the thread's render callback, because the runtime can put its own placeholder at an
 * index a Playground message held a render earlier.
 */
export function PlaygroundMessage() {
  const role = useAuiState(state => state.message.role);
  return role === 'user' ? <UserMessage /> : <AssistantMessage />;
}

/** One answer as a thread message; the turn it draws is the Playground's own. */
export function AssistantMessage() {
  const turn = useAuiState(state => (state.message.metadata.custom as Partial<PlaygroundMessageCustom>).turn);
  const isLast = useAuiState(state => state.message.isLast);
  // The runtime's own placeholder for an answer that has not started carries no turn; the
  // Playground's running turn already draws its waiting state.
  if (!turn) return null;
  return (
    <MessagePrimitive.Root className={workspace['message']} data-role="assistant">
      <AssistantContent turn={turn} isLast={isLast} />
    </MessagePrimitive.Root>
  );
}

type AnswerView = 'rendered' | 'raw' | 'json';

const ERROR_ACTION_LABELS: Record<PlaygroundErrorAction, MessageKey> = {
  choose_model: 'pg.error_action.choose_model',
  new_chat: 'pg.new_chat',
  manage_keys: 'pg.manage_keys',
  retry: 'pg.error_action.retry',
  open_setup: 'pg.error_action.open_setup',
};

/**
 * One answer: who answered and how it ended, the reasoning, the text, what it measured, and what
 * can be done with it.
 *
 * Memoised on the turn object. The streaming turn is the only one whose object changes while an
 * answer arrives, and its text is drawn block by block (`StreamingMarkdown`), so a new token parses
 * the answer's tail and nothing above it.
 */
const AssistantContent = React.memo(function AssistantContent({ turn, isLast }: { turn: Turn; isLast: boolean }) {
  const { t } = useI18n();
  const actions = useTurnActions();
  const [view, setView] = React.useState<AnswerView>('rendered');
  const isRunning = turn.status === 'running';
  // Reasoning arrives either as its own event stream or inline in `<think>` tags, depending on the
  // provider; both are presented the same way.
  const inline = React.useMemo(() => extractThinking(turn.reply), [turn.reply]);
  const thought = turn.thought ?? inline.thought;
  const reply = turn.thought !== undefined ? turn.reply : inline.reply;
  const isThinking = isRunning && (turn.thought !== undefined ? !reply.trim() : Boolean(inline.isThinking));
  const isWaiting = isRunning && !reply.trim() && !isThinking && !thought;
  // Structured output is recognised once it is whole; parsing a growing answer per frame would
  // only ever fail.
  const json = React.useMemo(() => (isRunning ? undefined : replyJSON(reply)), [isRunning, reply]);
  const shownView: AnswerView = view === 'json' && !json ? 'rendered' : view;
  const viewOptions = React.useMemo(() => [
    { value: 'rendered' as const, label: t('pg.view.rendered') },
    { value: 'raw' as const, label: t('pg.view.raw') },
    ...(json ? [{ value: 'json' as const, label: 'JSON' }] : []),
  ], [json, t]);
  // Read without `isReplayable`, which explains a refusal in a toast: drawing an answer is not a gesture.
  const diagnosis = turn.error && turn.status === 'error' ? diagnoseError(turn.error, actions.canRetry && !hasOmittedImage(turn)) : undefined;

  return (
    <div className={cn(workspace['answer'], styles['answer-frame'])} data-testid="playground-answer">
      <div className={workspace['message-head']}>
        <ModelMark callPoint={turn.request.model} />
        <span className={workspace['message-model']}>{effectiveModel(turn.request)}</span>
        <StatusLabel tone={workspaceStatusTone(turnTone(turn.status))}>
          {t(`pg.status.${turn.status}`)}
        </StatusLabel>
        <span className={workspace['foot-spacer']} />
        {reply && (
          <Segmented
            size="sm"
            className={styles['answer-view']}
            data-active={shownView !== 'rendered' || undefined}
            aria-label={t('pg.view.label')}
            options={viewOptions}
            value={shownView}
            onChange={setView}
          />
        )}
      </div>
      {/* Reasoning whose text was never sent has only its length to report. */}
      {thought !== undefined && <ReasoningBlock text={thought} isThinking={isThinking} durationMS={thought ? undefined : thoughtDurationMS(turn)} />}
      {reply ? (
        shownView === 'rendered' ? (
          <StreamingMarkdown content={reply} isStreaming={isRunning} externalImageLabel={t('conversation.external_image')} />
        ) : shownView === 'raw' ? (
          <CodeFrame code={reply} label={t('pg.view.raw')} className={styles['raw-view']}>
            <CodeBody code={reply} lang="text" isStreaming={isRunning} />
          </CodeFrame>
        ) : (
          <CodeFrame code={json ?? ''} label="JSON">
            <CodeBody code={json ?? ''} lang="json" />
          </CodeFrame>
        )
      ) : isWaiting ? (
        <div className={styles['waiting']} role="status">{t('pg.waiting')}</div>
      ) : !isRunning && !thought ? (
        <div className={styles['no-content']}>{t('pg.no_content')}</div>
      ) : null}
      {turn.error && turn.status === 'error' && diagnosis && (
        <div className={styles['turn-error']} role="alert">
          <div className={styles['turn-error-copy']}>
            <span>{t(diagnosis.sentence, { model: effectiveModel(turn.request) })}</span>
            <code>{formatErrorCode({ code: turn.error.code, status: turn.error.upstream_status, parameter: turn.error.parameter })}</code>
          </div>
          {diagnosis.action === 'manage_keys' ? (
            <Button size="sm" render={<Link to="/api-keys" />}>{t(ERROR_ACTION_LABELS.manage_keys)}</Button>
          ) : diagnosis.action ? (
            <Button size="sm" onClick={() => diagnosis.action && actions.onErrorAction(turn, diagnosis.action)}>{t(ERROR_ACTION_LABELS[diagnosis.action])}</Button>
          ) : null}
        </div>
      )}
      <TurnTelemetry turn={turn} />
      {!isRunning && <TurnFooter turn={turn} isLast={isLast} />}
    </div>
  );
});

function TurnFooter({ turn, isLast }: { turn: Turn; isLast: boolean }) {
  const { t } = useI18n();
  const toast = useToast();
  const actions = useTurnActions();
  const facts = useTurnFacts(turn);
  const model = turn.request.model;
  const recent = actions.rerunModels.filter(callPoint => callPoint !== model);
  const copyTelemetry = async () => {
    const text = telemetryText([
      { label: t('conversation.model'), value: effectiveModel(turn.request) },
      ...facts.map(factLine),
      ...(turn.requestID ? [{ label: t('pg.request_id'), value: turn.requestID }] : []),
    ]);
    if (await copyText(text)) toast.success(t('pg.telemetry.copied'));
    else toast.error(t('common.copy_failed'));
  };

  return (
    <div className={workspace['message-foot']}>
      <span className={workspace['foot-spacer']} />
      <span className={workspace['foot-actions']}>
        <CopyButton text={turn.reply} label={t('conversation.copy_answer')} disabled={!turn.reply} />
        <ToolButton
          variant="ghost"
          size="sm"
          label={t('pg.record_details')}
          tooltip={turn.requestID ? undefined : t('pg.request_id_missing')}
          disabled={!turn.requestID}
          icon={<FileTextOutlined />}
          onClick={() => actions.onOpenRecord(turn)}
        />
        {isLast && (
          <Tooltip title={t('pg.regenerate')}>
            {/* The framework's reload routes to the same replay the retry always was. A turn whose
                image was dropped from storage cannot be replayed, and says so instead. */}
            <ActionBarPrimitive.Reload asChild disabled={!actions.canRetry}>
              <Button variant="ghost" size="sm" aria-label={t('pg.regenerate')} icon={<ReloadOutlined />} onClick={event => { if (!actions.isReplayable(turn)) event.preventDefault(); }} />
            </ActionBarPrimitive.Reload>
          </Tooltip>
        )}
        <DropdownMenu>
          <DropdownMenuTrigger
            disabled={!actions.canRerun}
            render={(
              <Button variant="ghost" size="sm" className={styles['rerun-trigger']} disabled={!actions.canRerun} data-testid="playground-rerun">
                {t('pg.rerun.with')}
                <DropdownCaret />
              </Button>
            )}
          />
          <DropdownMenuContent placement="topRight">
            {recent.length > 0 && (
              <>
                <DropdownMenuGroup>
                  <DropdownMenuLabel>{t('conversation.target.recent')}</DropdownMenuLabel>
                  {recent.map(callPoint => (
                    <DropdownMenuItem key={callPoint} onClick={() => { if (actions.isReplayable(turn)) actions.onRerun(turn, callPoint); }}>
                      <ModelMark callPoint={callPoint} />
                      <span className={styles['menu-model']}>{callPoint}</span>
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuGroup>
                <DropdownMenuSeparator />
              </>
            )}
            <DropdownMenuItem onClick={() => { if (actions.isReplayable(turn)) actions.onChooseRerun(turn); }}>{t('pg.rerun.choose')}</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
        <Tooltip title={t('pg.inspect')}>
          <Button variant="ghost" size="sm" aria-label={t('pg.inspect')} icon={<BugOutlined />} onClick={() => actions.onInspect(turn)} />
        </Tooltip>
        <DropdownMenu>
          <DropdownMenuTrigger render={<Button variant="ghost" size="sm" aria-label={t('common.more')} icon={<MoreOutlined />} />} />
          <DropdownMenuContent placement="topRight">
            <DropdownMenuItem disabled={!turn.requestID} onClick={() => actions.onOpenRequests(turn)}>{t('pg.view_requests')}</DropdownMenuItem>
            <DropdownMenuItem onClick={() => void copyTelemetry()}>{t('pg.telemetry.copy')}</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </span>
    </div>
  );
}
