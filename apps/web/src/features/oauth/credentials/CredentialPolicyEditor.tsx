import { useRef } from 'react';
import { NumberInput } from '@/shared/components/common/NumberInput';
import { SettingRow } from '@/shared/components/common/SettingRow';
import { ErrorRulesEditor } from '@/shared/components/policy/ErrorRulesEditor';
import { createErrorRuleDraft } from '@/shared/components/policy/errorRules';
import { Segmented } from '@/shared/components/ui/segmented';
import { useT } from '@/shared/i18n';
import type { ManagementOAuthProviderModel } from '@/shared/types/managementOAuthModelAlias';
import { OAuthModelAliasesEditor } from './OAuthModelAliasesEditor';
import { MAX_CREDENTIAL_MODEL_ALIASES, MAX_CREDENTIAL_REQUEST_RETRY, type CredentialPolicyDraft } from './credentialPolicy';
import { emptyOAuthModelAliasDraft } from './oauthModelAliasLogic';

interface Props {
  draft: CredentialPolicyDraft;
  catalog: ManagementOAuthProviderModel[];
  isDisabled: boolean;
  isVertex: boolean;
  showProblems: boolean;
  onChange: (draft: CredentialPolicyDraft) => void;
}

export function CredentialPolicyEditor({ draft, catalog, isDisabled, isVertex, showProblems, onChange }: Props) {
  const t = useT();
  // Only keep a draft while inheriting. Deleting the last row must not bring back an older draft.
  const remembered = useRef<Partial<CredentialPolicyDraft>>({});
  const renderMode = (label: string, isCustom: boolean, change: (nextIsCustom: boolean) => void) => (
    <Segmented
      aria-label={label}
      disabled={isDisabled}
      value={isCustom ? 'custom' : 'inherit'}
      onChange={(value) => change(value === 'custom')}
      options={[
        { value: 'inherit', label: t('af.policy_inherit') },
        { value: 'custom', label: t('auto_pause.mode_custom') },
      ]}
    />
  );

  return (
    <>
      <SettingRow
        label={t('policy.retry')}
        hint={t('af.policy_retry_hint')}
        control={renderMode(t('policy.retry'), draft.requestRetry !== null, (isCustom) => {
          const requestRetry = isCustom ? remembered.current.requestRetry : null;
          remembered.current.requestRetry = isCustom ? undefined : draft.requestRetry;
          onChange({ ...draft, requestRetry });
        })}
      />
      {draft.requestRetry !== null && (
        <NumberInput
          aria-label={t('policy.retry')}
          className="w-full"
          value={draft.requestRetry ?? null}
          min={0}
          max={MAX_CREDENTIAL_REQUEST_RETRY}
          precision={0}
          disabled={isDisabled}
          status={showProblems && draft.requestRetry === undefined ? 'error' : undefined}
          placeholder={`0–${MAX_CREDENTIAL_REQUEST_RETRY}`}
          onChange={(value) => onChange({ ...draft, requestRetry: value ?? undefined })}
        />
      )}
      <SettingRow
        label={t('policy.rules')}
        hint={t('af.policy_rules_desc')}
        control={renderMode(t('policy.rules'), draft.errorRules.length > 0, (isCustom) => {
          const errorRules = isCustom ? remembered.current.errorRules ?? [createErrorRuleDraft('first')] : [];
          remembered.current.errorRules = isCustom ? undefined : draft.errorRules;
          onChange({ ...draft, errorRules });
        })}
      />
      {draft.errorRules.length > 0 && (
        <ErrorRulesEditor
          rules={draft.errorRules}
          showProblems={showProblems}
          isDisabled={isDisabled}
          onChange={(errorRules) => onChange({ ...draft, errorRules })}
        />
      )}
      <SettingRow
        label={t('af.policy_aliases')}
        hint={t('af.policy_aliases_desc')}
        control={renderMode(t('af.policy_aliases'), draft.modelAliases.length > 0, (isCustom) => {
          const modelAliases = isCustom ? remembered.current.modelAliases ?? [emptyOAuthModelAliasDraft('first')] : [];
          remembered.current.modelAliases = isCustom ? undefined : draft.modelAliases;
          onChange({ ...draft, modelAliases });
        })}
      />
      {draft.modelAliases.length > 0 && (
        <div>
          <OAuthModelAliasesEditor
            limit={MAX_CREDENTIAL_MODEL_ALIASES}
            catalog={catalog}
            isVertex={isVertex}
            aliases={draft.modelAliases}
            isDisabled={isDisabled}
            onChange={(modelAliases) => onChange({ ...draft, modelAliases })}
          />
        </div>
      )}
    </>
  );
}
