import React from 'react';
import { ComposerPrimitive } from '@assistant-ui/react';
import { Link } from 'react-router-dom';
import { Button } from '@/shared/components/ui/button';
import { Tooltip } from '../../shared/components/common/Tooltip';
import { CloseOutlined, EditOutlined, FileTextOutlined, PlusOutlined, QuestionCircleOutlined, QuoteOutlined, WarningOutlined } from '../../shared/components/icons';
import { AssistantComposer } from '../../shared/components/workspace/AssistantComposer';
import type { ComposerTriggers } from '../../shared/components/workspace/AssistantComposer';
import { ContextReadout } from '../../shared/components/workspace/ContextReadout';
import { EndpointPicker } from '../../shared/components/workspace/EndpointPicker';
import { ReasoningEffortPicker } from '../../shared/components/workspace/ReasoningEffortPicker';
import { TargetChip } from '../../shared/components/workspace/TargetChip';
import type { ModelCatalogueFacts } from '../../shared/components/workspace/TargetChip';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import type { GatewayModelItem } from '../../shared/types/gatewayModels';
import type { InferenceEndpoint } from '../../shared/types/inferenceEndpoints';
import type { ClientAPIKeyItem } from '../../shared/types/providers';
import type { AttachedFile } from './attachments';
import type { Presentation } from './conversation/types';
import styles from './AgentPage.module.css';

/** How each presentation a command can ask for is drawn on its chip and in the `/` list. */
export const PRESENTATIONS: Record<Presentation, { label: MessageKey; icon: React.ReactNode }> = {
  text: { label: 'agent.present.text', icon: <FileTextOutlined aria-hidden="true" /> },
};

/** What the next message is sent to and how. */
export interface AgentTargetChange {
  fingerprint: string;
  model: string;
  reasoningEffort: string;
  endpoint: InferenceEndpoint;
}

export interface AgentComposerAreaProps extends AgentTargetChange {
  isRunning: boolean;
  /** The conversation waits on a decision: the target it resumes with is pinned. */
  isAwaiting: boolean;
  /** The remembered target has not been read yet. */
  isTargetPending: boolean;
  /** Sending needs a target; the demonstration replays a recording and needs none. */
  isTargetRequired: boolean;
  keys: ClientAPIKeyItem[];
  models: GatewayModelItem[];
  isKeysLoading: boolean;
  isModelsLoading: boolean;
  hasNoKeys: boolean;
  hasNoModels: boolean;
  catalogue?: (callPoint: string) => ModelCatalogueFacts | undefined;
  onCatalogueWanted: () => void;
  onTargetChange: (change: Partial<AgentTargetChange>) => void;
  onRefresh: () => void;
  /** The approval waiting in the transcript, for the line that leads to its card; empty for none. */
  approvalID: string;
  onShowApproval: () => void;
  /** A form the agent drew waits in the transcript. */
  isFormWaiting: boolean;
  isSkipping: boolean;
  onSkipForm: () => void;
  /** The files of the message being edited; absent when none is. */
  editedFiles?: AttachedFile[];
  editedImageCount: number;
  onEditCancel: () => void;
  present?: Presentation;
  onPresentClear: () => void;
  usedTokens?: number;
  windowTokens?: number;
  triggers: ComposerTriggers;
}

/**
 * The Agent's message box, and what the next message is sent with.
 *
 * Memoised on plain values and stable callbacks: it renders when the target, the draft's own
 * settings or the run's state changes, and never because an answer streamed a token, so the next
 * message can be written at full speed while the current one arrives.
 */
export const AgentComposerArea = React.memo(function AgentComposerArea({
  fingerprint, model, reasoningEffort, endpoint, isRunning, isAwaiting, isTargetPending, isTargetRequired, keys, models,
  isKeysLoading, isModelsLoading, hasNoKeys, hasNoModels, catalogue, onCatalogueWanted, onTargetChange, onRefresh,
  approvalID, onShowApproval, isFormWaiting, isSkipping, onSkipForm, editedFiles, editedImageCount, onEditCancel,
  present, onPresentClear, usedTokens, windowTokens, triggers,
}: AgentComposerAreaProps) {
  const { t } = useI18n();
  const isPhone = useIsPhoneViewport();
  const attachments = React.useMemo(() => ({
    addLabel: t('agent.attach.add'),
    removeLabel: t('agent.attach.remove'),
    dropLabel: t('agent.attach.drop'),
    icon: <PlusOutlined />,
  }), [t]);
  const queue = React.useMemo(() => ({
    summary: (count: number) => t('agent.queue.summary', { count: String(count) }),
    removeLabel: t('agent.queue.remove'),
  }), [t]);

  // An answer is given in place, in the question panel or in the drawn form, so it needs no jump. A
  // secret or an OAuth flow is still an approval, and its card is what the line leads to.
  const header = (
    <>
      {approvalID && !isRunning && (
        <div className={styles['awaiting']} role="status" data-testid="agent-awaiting">
          <WarningOutlined aria-hidden="true" />
          <span className="glyph-label">{t('agent.operation.hint')}</span>
          <Button variant="link" size="sm" onClick={onShowApproval}>{t('agent.operation.jump')}</Button>
        </div>
      )}
      {isFormWaiting && !isRunning && (
        <div className={styles['awaiting']} role="status" data-testid="agent-question">
          <QuestionCircleOutlined aria-hidden="true" />
          <span className="glyph-label">{t('agent.openui.form_hint')}</span>
          <Button variant="link" size="sm" loading={isSkipping} onClick={onSkipForm}>{t('agent.openui.form_skip')}</Button>
        </div>
      )}
      <ComposerPrimitive.Quote className={styles['quote']}>
        <QuoteOutlined aria-hidden="true" />
        <ComposerPrimitive.QuoteText className={`${styles['quote-text']} glyph-label is-clipped`} />
        <ComposerPrimitive.QuoteDismiss asChild>
          <Button variant="ghost" size="sm" aria-label={t('agent.quote.dismiss')} icon={<CloseOutlined />} />
        </ComposerPrimitive.QuoteDismiss>
      </ComposerPrimitive.Quote>
    </>
  );

  const chips = editedFiles || present ? (
    <>
      {editedFiles && (
        <span className={workspace['composer-chip']} data-testid="agent-editing">
          <EditOutlined aria-hidden="true" />
          <span className={workspace['composer-chip-text']}>
            <span className={`${workspace['composer-chip-title']} glyph-label is-clipped`}>{t('agent.turn.editing')}</span>
            {editedFiles.map(file => <code key={file.name} className={`${workspace['composer-chip-attachment']} glyph-label is-clipped`}>{file.name}</code>)}
            {editedImageCount > 0 && <span className={`${workspace['composer-chip-attachment']} glyph-label is-clipped`}>{t('agent.turn.images', { n: editedImageCount })}</span>}
          </span>
          <Tooltip title={t('agent.turn.edit_cancel')}>
            <Button variant="ghost" size="sm" aria-label={t('agent.turn.edit_cancel')} icon={<CloseOutlined />} onClick={onEditCancel} />
          </Tooltip>
        </span>
      )}
      {present && (
        <span className={workspace['composer-chip']} data-tone="accent" data-testid="agent-present" data-present={present}>
          {PRESENTATIONS[present].icon}
          <span className={workspace['composer-chip-text']}>{t(PRESENTATIONS[present].label)}</span>
          <Tooltip title={t('agent.present.remove')}>
            <Button variant="ghost" size="sm" aria-label={t('agent.present.remove')} icon={<CloseOutlined />} onClick={onPresentClear} />
          </Tooltip>
        </span>
      )}
    </>
  ) : null;

  const isUnconfigured = isTargetRequired && !(fingerprint && model);
  return (
    <AssistantComposer
      placeholder={t(isPhone ? 'agent.message' : 'agent.message.placeholder')}
      inputLabel={t('agent.message')}
      sendLabel={t(isRunning ? 'agent.queue.send' : 'agent.send')}
      stopLabel={t('agent.stop')}
      blockedReason={isAwaiting ? t('agent.operation.hint') : isUnconfigured ? t('conversation.target.choose') : undefined}
      header={header}
      chips={chips}
      // The endpoint leads the foot, as in the Playground. A turn waiting on a decision pins it with
      // the rest: its calls are replayed in the schema they were made in.
      footerStart={<EndpointPicker value={endpoint} isDisabled={isAwaiting} onChange={value => onTargetChange({ endpoint: value })} />}
      footerEnd={(
        <>
          {/* Both settings belong to the next message, and a message can be written and queued while
              a run works, so both stay open during one. Only a turn waiting on a decision pins
              them: it resumes with what it started with. */}
          <ReasoningEffortPicker value={reasoningEffort} isDisabled={isAwaiting} onChange={value => onTargetChange({ reasoningEffort: value })} />
          <TargetChip
            keys={keys}
            models={models}
            fingerprint={fingerprint}
            model={model}
            isKeysLoading={isKeysLoading}
            isModelsLoading={isModelsLoading}
            isDisabled={isAwaiting}
            isPending={isTargetPending}
            onFingerprintChange={value => onTargetChange({ fingerprint: value, model: '' })}
            onModelChange={value => onTargetChange({ model: value })}
            onRefresh={onRefresh}
            catalogue={catalogue}
            onOpen={onCatalogueWanted}
            emptyHint={hasNoKeys
              ? <>{t('pg.no_keys')} <Link to="/api-keys">{t('pg.manage_keys')}</Link></>
              : hasNoModels
                ? <>{t('pg.no_models')} <Link to="/api-connections">{t('pg.manage_models')}</Link></>
                : undefined}
          />
        </>
      )}
      note={t('agent.data_notice')}
      status={<ContextReadout usedTokens={usedTokens} windowTokens={windowTokens} />}
      attachments={attachments}
      queue={queue}
      triggers={triggers}
    />
  );
});
