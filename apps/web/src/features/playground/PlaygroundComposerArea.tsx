import React from 'react';
import { Link } from 'react-router-dom';
import { AssistantComposer } from '../../shared/components/workspace/AssistantComposer';
import { EndpointPicker } from '../../shared/components/workspace/EndpointPicker';
import { ReasoningEffortPicker } from '../../shared/components/workspace/ReasoningEffortPicker';
import { TargetChip } from '../../shared/components/workspace/TargetChip';
import type { ModelCatalogueFacts } from '../../shared/components/workspace/TargetChip';
import { useI18n } from '../../shared/i18n';
import type { GatewayModelItem } from '../../shared/types/gatewayModels';
import type { ClientAPIKeyItem } from '../../shared/types/providers';
import type { PlaygroundEndpoint } from './state';

export interface PlaygroundComposerAreaProps {
  fingerprint: string;
  model: string;
  endpoint: PlaygroundEndpoint;
  reasoningEffort: string;
  isRunning: boolean;
  /** The remembered target has not been reconciled yet. */
  isPending: boolean;
  blockedReason?: string;
  keys: ClientAPIKeyItem[];
  models: GatewayModelItem[];
  isKeysLoading: boolean;
  isModelsLoading: boolean;
  /** The key list loaded and holds no key the gateway can be called with. */
  hasNoKeys: boolean;
  /** The chosen key's model directory loaded empty. */
  hasNoModels: boolean;
  catalogue?: (callPoint: string) => ModelCatalogueFacts | undefined;
  onCatalogueWanted: () => void;
  onEndpointChange: (endpoint: PlaygroundEndpoint) => void;
  onEffortChange: (effort: string) => void;
  onFingerprintChange: (fingerprint: string) => void;
  onModelChange: (model: string) => void;
  onRefresh: () => void;
}

/**
 * The Playground's message box and what the next message is sent with.
 *
 * Memoised on plain values and stable callbacks, so it renders when the target, the effort or
 * the run state changes - never because an answer streamed a token - and the operator can write
 * the next message while the current one arrives.
 */
export const PlaygroundComposerArea = React.memo(function PlaygroundComposerArea({
  fingerprint, model, endpoint, reasoningEffort, isRunning, isPending, blockedReason, keys, models,
  isKeysLoading, isModelsLoading, hasNoKeys, hasNoModels, catalogue, onCatalogueWanted,
  onEndpointChange, onEffortChange, onFingerprintChange, onModelChange, onRefresh,
}: PlaygroundComposerAreaProps) {
  const { t } = useI18n();
  const attachments = React.useMemo(() => ({
    addLabel: t('pg.add_image'),
    removeLabel: t('pg.remove_image'),
    dropLabel: t('pg.drop_images'),
  }), [t]);
  return (
    <AssistantComposer
      placeholder={t('pg.input')}
      inputLabel={t('pg.input')}
      sendLabel={t('pg.send')}
      stopLabel={t('pg.stop')}
      blockedReason={blockedReason}
      attachments={attachments}
      // What the next message is sent with sits where it is written, as on the Agent page:
      // the endpoint leads the foot, effort and the model close it beside send.
      footerStart={<EndpointPicker value={endpoint} isDisabled={isRunning} onChange={onEndpointChange} />}
      footerEnd={(
        <>
          <ReasoningEffortPicker value={reasoningEffort} isDisabled={isRunning} onChange={onEffortChange} />
          <TargetChip
            keys={keys}
            models={models}
            fingerprint={fingerprint}
            model={model}
            isKeysLoading={isKeysLoading}
            isModelsLoading={isModelsLoading}
            isDisabled={isRunning}
            isPending={isPending}
            onFingerprintChange={onFingerprintChange}
            onModelChange={onModelChange}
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
    />
  );
});
