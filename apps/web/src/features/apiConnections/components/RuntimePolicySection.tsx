import { ConnectionPoolEditor } from './ConnectionPoolEditor';
import type { ConnectionPoolDraft } from './connectionPool';
import type { MessageKey } from '../../../shared/i18n/catalog';
import React from 'react';
import { Input } from '@/shared/components/ui/input';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { Segmented } from '@/shared/components/ui/segmented';
import { Select } from '@/shared/components/ui/select';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { InfoHint } from '../../../shared/components/common/InfoHint';

import { useT } from '../../../shared/i18n';
import type { DisableImageGenerationOverride, ProviderBehaviorSwitch, ProviderOverride } from '../../../shared/types/providers';
import { ErrorRulesEditor } from '../../../shared/components/policy/ErrorRulesEditor';
import { imageGenerationOverrideOptions, type BehaviorDraft, type RuntimePolicyDraft } from './runtimePolicy';
import styles from './ApiConnectionEditorDrawer.module.css';

interface RuntimePolicySectionProps {
  connectionPool?: ConnectionPoolDraft;
  onConnectionPoolChange?: (draft: ConnectionPoolDraft) => void;
  poolGroupName?: string;
  poolGroupSize?: number;
  policy: RuntimePolicyDraft;
  onPolicyChange: React.Dispatch<React.SetStateAction<RuntimePolicyDraft>>;
  behavior: BehaviorDraft;
  onBehaviorChange: React.Dispatch<React.SetStateAction<BehaviorDraft>>;
  supportsErrorRules: boolean;
  behaviorSwitches: ProviderBehaviorSwitch[];
  showProblems: boolean;
}

const BOOLEAN_SWITCHES: { name: Exclude<ProviderBehaviorSwitch, 'codex_cloaking' | 'disable_image_generation' | 'openapi' | 'openapi_location'>; labelKey: MessageKey; descKey: MessageKey }[] = [
  { name: 'alpha_search', labelKey: 'policy.alpha_search', descKey: 'policy.alpha_search_desc' },
  { name: 'websockets', labelKey: 'af.field_websockets', descKey: 'policy.websockets_desc' },
  { name: 'http_to_websockets', labelKey: 'af.field_http_to_websockets', descKey: 'policy.http_to_websockets_desc' },
  { name: 'rebuild_mid_system_message', labelKey: 'policy.rebuild_mid_system', descKey: 'policy.rebuild_mid_system_desc' },
  { name: 'native_tool_search', labelKey: 'policy.native_tool_search', descKey: 'policy.native_tool_search_desc' },
  { name: 'support_prompt_cache_key', labelKey: 'policy.prompt_cache_key', descKey: 'policy.prompt_cache_key_desc' },
  { name: 'allow_vertex_signatures', labelKey: 'policy.allow_vertex_signatures', descKey: 'policy.allow_vertex_signatures_desc' },
  { name: 'interactions', labelKey: 'policy.interactions', descKey: 'policy.interactions_desc' },
  { name: 'stream_function_call_arguments', labelKey: 'policy.stream_function_call_arguments', descKey: 'policy.stream_function_call_arguments_desc' },
];

/**
 * The body of the connection editor's runtime policy group: how this connection departs from the
 * gateway's own retry, cooldown and request behaviour.
 *
 * A setting the gateway also has globally is a three-way choice with "inherit" first, because
 * that is what an untouched connection does; a setting only the connection has is a plain checkbox.
 */
export function RuntimePolicySection({
  connectionPool, onConnectionPoolChange, poolGroupName, poolGroupSize,
  policy,
  onPolicyChange,
  behavior,
  onBehaviorChange,
  supportsErrorRules,
  behaviorSwitches,
  showProblems,
}: RuntimePolicySectionProps) {
  const t = useT();

  const overrideOptions: { value: ProviderOverride; label: string }[] = [
    { value: 'inherit', label: t('policy.override_inherit') },
    { value: 'enabled', label: t('policy.override_enabled') },
    { value: 'disabled', label: t('policy.override_disabled') },
  ];
  const imageGenerationOptions = imageGenerationOverrideOptions(t, 'group');
  const isRetryInvalid = showProblems && policy.requestRetry !== null && policy.requestRetry < 0;

  return (
    <div className={styles['policy']}>
      {connectionPool && onConnectionPoolChange && <ConnectionPoolEditor isGroup draft={connectionPool} onChange={onConnectionPoolChange} groupName={poolGroupName} groupSize={poolGroupSize} />}
      <div className={styles['policy-field']}>
        <div className={styles['item-field-heading']}>
          <span className={`${styles['item-field-label-inline']} glyph-label`} id="api-connection-policy-cooling">{t('policy.cooling')}</span>
          <InfoHint content={t('policy.cooling_desc')} target={t('policy.cooling')} />
        </div>
        <Segmented
          aria-labelledby="api-connection-policy-cooling"
          value={policy.cooling}
          options={overrideOptions}
          onChange={(cooling) => onPolicyChange((prev) => ({ ...prev, cooling }))}
        />
      </div>

      <div className={styles['policy-field']}>
        <div className={styles['item-field-heading']}>
          <label className={`${styles['item-field-label-inline']} glyph-label`} htmlFor="api-connection-policy-retry">{t('policy.retry')}</label>
          <InfoHint content={t('policy.retry_desc')} target={t('policy.retry')} />
        </div>
        <NumberInput
          id="api-connection-policy-retry"
          className={styles['policy-number']}
          value={policy.requestRetry}
          min={0}
          precision={0}
          status={isRetryInvalid ? 'error' : undefined}
          placeholder={t('policy.retry_placeholder')}
          onChange={(requestRetry) => onPolicyChange((prev) => ({ ...prev, requestRetry }))}
        />
      </div>

      {behaviorSwitches.includes('codex_cloaking') && (
        <div className={styles['policy-field']}>
          <div className={styles['item-field-heading']}>
            <span className={`${styles['item-field-label-inline']} glyph-label`} id="api-connection-policy-cloaking">{t('policy.codex_cloaking')}</span>
            <InfoHint content={t('policy.codex_cloaking_desc')} target={t('policy.codex_cloaking')} />
          </div>
          <Segmented
            aria-labelledby="api-connection-policy-cloaking"
            value={behavior.codex_cloaking}
            options={overrideOptions}
            onChange={(value) => onBehaviorChange((prev) => ({ ...prev, codex_cloaking: value }))}
          />
        </div>
      )}

      {behaviorSwitches.includes('disable_image_generation') && (
        <div className={styles['policy-field']}>
          <div className={styles['item-field-heading']}>
            <label className={`${styles['item-field-label-inline']} glyph-label`} htmlFor="api-connection-policy-image-generation">
              {t('policy.image_generation')}
            </label>
            <InfoHint content={t('policy.image_generation_desc')} target={t('policy.image_generation')} />
          </div>
          <Select
            id="api-connection-policy-image-generation"
            className={styles['full-width']}
            value={behavior.disable_image_generation}
            options={imageGenerationOptions}
            onChange={(value: DisableImageGenerationOverride) =>
              onBehaviorChange((prev) => ({ ...prev, disable_image_generation: value }))
            }
          />
        </div>
      )}

      {behaviorSwitches.includes('openapi') && <>
        <div className={styles['policy-field']}>
          <div className={styles['item-field-heading']}>
            <span className={`${styles['item-field-label-inline']} glyph-label`} id="api-connection-openapi">{t('vertex.openapi_default')}</span>
            <InfoHint content={t('vertex.openapi_precedence')} target={t('vertex.openapi_default')} />
          </div>
          <Segmented aria-labelledby="api-connection-openapi" value={behavior.openapi} options={overrideOptions}
            onChange={(openapi) => onBehaviorChange((previous) => ({ ...previous, openapi }))} />
        </div>
        <div className={styles['policy-field']}>
          <div className={styles['item-field-heading']}>
            <label className={`${styles['item-field-label-inline']} glyph-label`} htmlFor="api-connection-openapi-location">{t('af.vertex_openapi_location')}</label>
            <InfoHint content={t('af.vertex_openapi_location_hint')} target={t('af.vertex_openapi_location')} />
          </div>
          <Input id="api-connection-openapi-location" value={behavior.openapi_location} maxLength={64} placeholder="global"
            onChange={(event) => onBehaviorChange((previous) => ({ ...previous, openapi_location: event.target.value }))} />
        </div>
      </>}
      {BOOLEAN_SWITCHES.filter((item) => behaviorSwitches.includes(item.name)).map((item) => (
        <div key={item.name} className={styles['flag-row']}>
          <Checkbox
            checked={behavior[item.name]}
            onCheckedChange={(checked) => onBehaviorChange((prev) => ({ ...prev, [item.name]: checked }))}
          >
            <span className={styles['flag-label']}>{t(item.labelKey)}</span>
          </Checkbox>
          <InfoHint content={t(item.descKey)} target={t(item.labelKey)} />
        </div>
      ))}

      {supportsErrorRules && (
        <div className={styles['policy-field']}>
          <div className={styles['item-field-heading']}>
            <span className={`${styles['item-field-label-inline']} glyph-label`}>{t('policy.rules')}</span>
            <InfoHint content={t('policy.rules_note')} target={t('policy.rules')} />
          </div>
          <ErrorRulesEditor
            rules={policy.errorRules}
            showProblems={showProblems}
            onChange={(errorRules) => onPolicyChange((prev) => ({ ...prev, errorRules }))}
          />
        </div>
      )}
    </div>
  );
}
