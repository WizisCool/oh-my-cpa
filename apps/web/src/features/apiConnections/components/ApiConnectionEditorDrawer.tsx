import React, { useId } from 'react';
import { ConnectionPoolEditor } from './ConnectionPoolEditor';
import { EMPTY_CONNECTION_POOL_DRAFT, buildConnectionPool } from './connectionPool';
import { AutoComplete } from '@/shared/components/ui/autocomplete';
import { Field } from '@/shared/components/ui/field';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectRoot,
  SelectSeparator,
  SelectTrigger,
  SelectValue,
} from '@/shared/components/ui/select';
import { lineSlotChildren } from '@/shared/components/ui/line-slot';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { CheckSquareOutlined, CloseOutlined, DownOutlined, PlusOutlined, SyncOutlined } from '../../../shared/components/icons';

import { useT } from '../../../shared/i18n';
import type { MessageKey } from '../../../shared/i18n/catalog';
import { useCustomIcons } from '../../../shared/hooks/useCustomIcons';
import { usePluginOAuthLogos } from '../../../shared/hooks/usePluginOAuthLogos';
import { customIconID } from '../../../shared/types/customIcons';
import { LobeIcon, ProviderMark } from '../../../shared/components/LobeIcon';
import { getProviderDefaultIcon } from '../../../shared/types/providerIconIds';
import { maskKeyText } from '../../../shared/utils/maskKey';
import { modelOptionsFor } from '../../../shared/utils/modelOptions';
import { PROVIDER_FAMILIES, lookupProviderFamily, type ProviderFamilyMeta } from '../../../shared/types/providerFamilies';
import type { useApiConnectionManagement } from './useApiConnectionManagement';
import { EditorSection } from './EditorSection';
import { Fold } from '../../../shared/components/common/Fold';
import { RuntimePolicySection } from './RuntimePolicySection';
import { InfoHint } from '../../../shared/components/common/InfoHint';
import { countPolicyOverrides, imageGenerationOverrideOptions } from './runtimePolicy';
import { ModelOptionsFields } from './ModelOptionsFields';
import { modelOptionsProblem } from './modelOptions';
import { ModelPickerModal } from './ModelPickerModal';
import {
  OPENCODE_SESSION_HEADER,
  OPENCODE_SESSION_HEADER_VALUE,
  openCodeSessionState,
  withOpenCodeSessionHeader,
} from './opencodeSession';
import { recognizeOfficialProvider } from '../../../shared/types/knownProviders';
import type { DisableImageGenerationOverride, ProviderBalanceItem } from '../../../shared/types/providers';
import { ApiConnectionBalanceSection } from './ApiConnectionBalanceSection';
import { editKeyAccountId, transitionKeysAccountIDForFamily } from './apiConnectionOverview';
import { Notice } from '../../../shared/components/feedback';
import { SecretInput } from '../../../shared/components/common/SecretInput';
import { IconTileButton } from '../../../shared/components/common/IconTileButton';
import styles from './ApiConnectionEditorDrawer.module.css';
import { AppDrawer } from '../../../shared/components/common/AppDrawer';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';
import { Tag } from '../../../shared/components/common/Tag';

type ApiConnectionManagement = ReturnType<typeof useApiConnectionManagement>;

interface ApiConnectionEditorDrawerProps extends Pick<
  ApiConnectionManagement,
  | 'createApiConnectionMutation'
  | 'updateApiConnectionMutation'
  | 'isApiConnectionDrawerOpen'
  | 'editingApiConnection'
  | 'formFamily'
  | 'setFormFamily'
  | 'formName'
  | 'setFormName'
  | 'formAccountID'
  | 'setFormAccountID'
  | 'formBaseURL'
  | 'setFormBaseURL'
  | 'formWebsite'
  | 'setFormWebsite'
  | 'formBalanceKey'
  | 'setFormBalanceKey'
  | 'isBalanceKeyRemoved'
  | 'setIsBalanceKeyRemoved'
  | 'formPrefix'
  | 'setFormPrefix'
  | 'formPriority'
  | 'setFormPriority'
  | 'formDisabled'
  | 'setFormDisabled'
  | 'formConnectionPool'
  | 'setFormConnectionPool'
  | 'formPolicy'
  | 'setFormPolicy'
  | 'formBehavior'
  | 'setFormBehavior'
  | 'policySectionOpen'
  | 'setPolicySectionOpen'
  | 'isPolicyChecked'
  | 'formKeys'
  | 'setFormKeys'
  | 'formHeaders'
  | 'setFormHeaders'
  | 'formModels'
  | 'setFormModels'
  | 'formTestModel'
  | 'setFormTestModel'
  | 'formIcon'
  | 'setFormIcon'
  | 'iconManuallySelected'
  | 'setIconManuallySelected'
  | 'setIconPickerOpen'
  | 'setTargetApiConnectionForIcon'
  | 'setIsPullingModels'
  | 'keysSectionOpen'
  | 'setKeysSectionOpen'
  | 'headersSectionOpen'
  | 'setHeadersSectionOpen'
  | 'modelsSectionOpen'
  | 'setModelsSectionOpen'
  | 'balanceSectionOpen'
  | 'setBalanceSectionOpen'
  | 'expandedKeyIds'
  | 'setExpandedKeyIds'
  | 'expandedModelIds'
  | 'setExpandedModelIds'
  | 'endpointModels'
  | 'setEndpointModels'
  | 'isPullingModels'
  | 'modelFetchSeqRef'
  | 'websiteInputState'
  | 'handlePullModels'
  | 'isModelPickerOpen'
  | 'setIsModelPickerOpen'
  | 'handleAddPickedModels'
  | 'toggleModelExpanded'
  | 'handleAddModel'
  | 'updateModelImage'
  | 'toggleThinkingLevel'
  | 'setThinkingLevels'
  | 'toggleKeyExpanded'
  | 'handleKeyAdd'
  | 'testingKeyIds'
  | 'keyProbeResults'
  | 'isTestingAllKeys'
  | 'handleTestKey'
  | 'handleTestAllKeys'
  | 'handleCloseApiConnectionDrawer'
  | 'handleSaveApiConnection'
> {}

const PRIMARY_PROVIDER_FAMILIES = PROVIDER_FAMILIES.filter((family) => !family.isSecondary);
const SECONDARY_PROVIDER_FAMILIES = PROVIDER_FAMILIES.filter((family) => family.isSecondary);

const THINKING_LEVEL_OPTIONS: readonly { value: string; labelKey: MessageKey }[] = [
  { value: 'none', labelKey: 'pro.level_none' },
  { value: 'minimal', labelKey: 'pro.level_minimal' },
  { value: 'low', labelKey: 'pro.level_low' },
  { value: 'medium', labelKey: 'pro.level_medium' },
  { value: 'high', labelKey: 'pro.level_high' },
  { value: 'xhigh', labelKey: 'pro.level_xhigh' },
  { value: 'max', labelKey: 'pro.level_max' },
  { value: 'auto', labelKey: 'pro.level_auto' },
];

/**
 * The API connection editor: one drawer that edits whatever CPA stores for a line.
 *
 * Every section it shows is one list CPA keeps whole - credentials, request
 * headers, model entries - so a save is one write of the complete record and the
 * drawer is the only place that shape exists. An official endpoint adds one
 * read-only group, its account balance. Every group is collapsed by default
 * except the credentials, which are the field an operator most often opens the
 * drawer to change.
 */
export function ApiConnectionEditorDrawer({
  familyDisplayNames,
  storedBalance,
  balanceKeyPin,
  onPinBalanceKey,
  onUnpinBalanceKey,
  isStoredConnectionDisabled: storedConnectionDisabled,
  onStoredBalanceUpdated,
  ...editor
}: ApiConnectionEditorDrawerProps & {
  familyDisplayNames: Record<string, string>;
  storedBalance?: ProviderBalanceItem;
  /** The credential the row's balance tag is pinned to, as the tag reports it here too. */
  balanceKeyPin?: number;
  onPinBalanceKey?: (keyIndex: number) => void;
  onUnpinBalanceKey?: () => void;
  isStoredConnectionDisabled?: boolean;
  onStoredBalanceUpdated?: (item: ProviderBalanceItem) => void | Promise<void>;
}) {
  const t = useT();
  const fieldIdPrefix = useId();
  const {
    createApiConnectionMutation,
    updateApiConnectionMutation,
    isApiConnectionDrawerOpen,
    editingApiConnection,
    formFamily,
    setFormFamily,
    formName,
    setFormName,
    formAccountID,
    setFormAccountID,
    formBaseURL,
    setFormBaseURL,
    formWebsite,
    setFormWebsite,
    formBalanceKey,
    setFormBalanceKey,
    isBalanceKeyRemoved,
    setIsBalanceKeyRemoved,
    formPrefix,
    setFormPrefix,
    formPriority,
    setFormPriority,
    formDisabled,
    setFormDisabled,
    formConnectionPool,
    setFormConnectionPool,
    formPolicy,
    setFormPolicy,
    formBehavior,
    setFormBehavior,
    policySectionOpen,
    setPolicySectionOpen,
    isPolicyChecked,
    formKeys,
    setFormKeys,
    formHeaders,
    setFormHeaders,
    formModels,
    setFormModels,
    formTestModel,
    setFormTestModel,
    formIcon,
    setFormIcon,
    iconManuallySelected,
    setIconManuallySelected,
    setIconPickerOpen,
    setTargetApiConnectionForIcon,
    setIsPullingModels,
    keysSectionOpen,
    setKeysSectionOpen,
    headersSectionOpen,
    setHeadersSectionOpen,
    modelsSectionOpen,
    setModelsSectionOpen,
    balanceSectionOpen,
    setBalanceSectionOpen,
    expandedKeyIds,
    setExpandedKeyIds,
    expandedModelIds,
    setExpandedModelIds,
    endpointModels,
    setEndpointModels,
    isPullingModels,
    modelFetchSeqRef,
    websiteInputState,
    handlePullModels,
    isModelPickerOpen,
    setIsModelPickerOpen,
    handleAddPickedModels,
    toggleModelExpanded,
    handleAddModel,
    updateModelImage,
    toggleThinkingLevel,
    setThinkingLevels,
    toggleKeyExpanded,
    handleKeyAdd,
    testingKeyIds,
    keyProbeResults,
    isTestingAllKeys,
    handleTestKey,
    handleTestAllKeys,
    handleCloseApiConnectionDrawer,
    handleSaveApiConnection,
  } = editor;
  const selectedCustomID = customIconID(formIcon);
  const customIcons = useCustomIcons(isApiConnectionDrawerOpen && Boolean(selectedCustomID));
  const pluginLogos = usePluginOAuthLogos();
  const iconName = selectedCustomID
    ? customIcons.data?.find((icon) => icon.id === selectedCustomID)?.name ?? t('pro.field_icon')
    : formIcon;

  const [isMoreFamiliesOpen, setIsMoreFamiliesOpen] = React.useState(false);
  const familyMeta = lookupProviderFamily(formFamily);
  const renderFamilyLabel = (family: ProviderFamilyMeta) => (
    <>
      <LobeIcon iconId={family.iconId} size={15} />
      {t(family.labelKey)}
    </>
  );
  const supportsModelImage = familyMeta?.supportsModelImage ?? false;
  const supportsDisableImageGeneration = familyMeta?.behaviorSwitches?.includes('disable_image_generation') ?? false;
  const imageGenerationKeyOptions = imageGenerationOverrideOptions(t, 'key');
  const modelOptionFields = familyMeta?.modelOptionFields ?? [];
  const policyOverrideCount = countPolicyOverrides(formPolicy, formBehavior, familyMeta?.behaviorSwitches) + (formConnectionPool.isConfigured ? 1 : 0);
  const configuredModelNames = new Set(
    formModels.map((m) => m.name.trim()).filter((name) => name !== ''),
  );
  const firstConfiguredModel = formModels.map((m) => m.name.trim()).find((name) => name !== '') ?? '';
  const testModelOptions = React.useMemo(() => {
    const seen = new Set<string>();
    const options: Array<{ value: string; label: string }> = [];
    for (const model of formModels) {
      const name = model.name.trim();
      if (!name || seen.has(name)) continue;
      seen.add(name);
      const alias = model.alias.trim();
      options.push({
        value: name,
        label: alias && alias !== name ? `${name} (${alias})` : name,
      });
    }
    for (const name of endpointModels) {
      const trimmed = name.trim();
      if (!trimmed || seen.has(trimmed)) continue;
      seen.add(trimmed);
      options.push({ value: trimmed, label: trimmed });
    }
    return options;
  }, [endpointModels, formModels]);
  const testModelValueSet = React.useMemo(
    () => new Set(testModelOptions.map((item) => item.value.toLowerCase())),
    [testModelOptions],
  );
  const officialProvider = recognizeOfficialProvider(formBaseURL);
  const openCodeSession = officialProvider?.requiresSessionHeader ? openCodeSessionState(formHeaders) : null;
  const balanceProvider = officialProvider?.supportsBalance ? officialProvider : undefined;
  // The last recognised endpoint stays rendered while its group folds away, so it leaves with
  // its own title rather than emptying first.
  const [retainedBalanceProvider, setRetainedBalanceProvider] = React.useState(balanceProvider);
  if (balanceProvider && balanceProvider !== retainedBalanceProvider) {
    setRetainedBalanceProvider(balanceProvider);
  }
  const shownBalanceProvider = balanceProvider ?? retainedBalanceProvider;
  const isStoredBalanceDirty = React.useMemo(() => {
    if (!editingApiConnection) return true;
    if (formBaseURL.trim() !== (editingApiConnection.base_url ?? '').trim()) return true;
    const storedKeys = editingApiConnection.key_entries && editingApiConnection.key_entries.length > 0
      ? editingApiConnection.key_entries.map((k) => ({
          apiKey: (k.api_key ?? '').trim(),
          proxyUrl: (k.proxy_url ?? '').trim(),
        })).filter((k) => k.apiKey !== '')
      : editingApiConnection.api_key?.trim()
        ? [{ apiKey: editingApiConnection.api_key.trim(), proxyUrl: '' }]
        : [];
    const currentKeys = formKeys
      .map((k) => ({
        apiKey: (k.apiKey ?? '').trim(),
        proxyUrl: (k.proxyUrl ?? '').trim(),
      }))
      .filter((k) => k.apiKey !== '');
    if (storedKeys.length !== currentKeys.length) return true;
    return storedKeys.some(
      (sk, idx) => sk.apiKey !== currentKeys[idx]?.apiKey || sk.proxyUrl !== currentKeys[idx]?.proxyUrl,
    );
  }, [editingApiConnection, formBaseURL, formKeys]);

  // The one click only edits the draft: the header travels with the Save the
  // operator already has to make, so nothing is written behind their back.
  const handleAddOpenCodeSessionHeader = () => {
    setFormHeaders((prev) => withOpenCodeSessionHeader(prev, `hdr-opencode-${Date.now()}`));
    setHeadersSectionOpen(true);
  };

  return (

      <AppDrawer
        widthKey="provider_editor"
        title={t(editingApiConnection ? 'pro.editor_edit_title' : 'pro.editor_add_title', {
          family: familyDisplayNames[formFamily] || (familyMeta ? t(familyMeta.labelKey) : formFamily),
        })}
        open={isApiConnectionDrawerOpen}
        onClose={handleCloseApiConnectionDrawer}
        width="wide"
        footer={
          <>
            <Button onClick={handleCloseApiConnectionDrawer}>
              {t('common.cancel')}
            </Button>
            <Button
              variant="primary"
              loading={createApiConnectionMutation.isPending || updateApiConnectionMutation.isPending}
              onClick={handleSaveApiConnection}
            >
              {t('common.save')}
            </Button>
          </>
        }
      >
        <div>
          <div className={styles['icon-card']}>
            <IconTileButton
              size="lg"
              label={t('pro.change_icon')}
              onClick={() => {
                setTargetApiConnectionForIcon(null);
                setIconPickerOpen(true);
              }}
            >
              <ProviderMark provider={{ id: editingApiConnection?.id, family: formFamily, name: formName, upstream_name: editingApiConnection?.upstream_name, base_url: formBaseURL, icon_id: formIcon }} sources={{ pluginLogos }} size={30} />
            </IconTileButton>
            <div className={styles['icon-meta']}>
              <div className={styles['icon-label']}>{t('pro.field_icon')}</div>
              <div className={styles['icon-name']}>{iconName}</div>
            </div>
            <div className={styles['icon-actions']}>
              <Button
                size="sm"
                onClick={() => {
                  setTargetApiConnectionForIcon(null);
                  setIconPickerOpen(true);
                }}
              >
                {t('pro.change_icon')}
              </Button>
              {formIcon !== getProviderDefaultIcon(formFamily, formName, formBaseURL) && (
                <Button
                  size="sm"
                  variant="link"
                  onClick={() => {
                    setFormIcon(getProviderDefaultIcon(formFamily, formName, formBaseURL));
                    setIconManuallySelected(false);
                  }}
                >
                  {t('pro.reset_icon')}
                </Button>
              )}
            </div>
          </div>

          {/* Driver & Name */}
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div>
              <Field
                label={t('pro.field_family')}
                htmlFor={`${fieldIdPrefix}-family`}
                required
                disabled={createApiConnectionMutation.isPending || updateApiConnectionMutation.isPending}
                extra={editingApiConnection && formFamily !== editingApiConnection.family
                  ? t('pro.family_change_hint')
                  : undefined}
              >
                <SelectRoot
                  id={`${fieldIdPrefix}-family`}
                  value={formFamily}
                  disabled={createApiConnectionMutation.isPending || updateApiConnectionMutation.isPending}
                  onOpenChange={(open) => {
                    // Sync expansion on open rather than collapsing mid-close, so
                    // switching off a secondary protocol never unmounts the item
                    // while Base UI's popup is still closing.
                    if (open) {
                      setIsMoreFamiliesOpen(Boolean(lookupProviderFamily(formFamily)?.isSecondary));
                    }
                  }}
                  onValueChange={(val) => {
                    if (!val) return;
                    setFormKeys((prev) => transitionKeysAccountIDForFamily(prev, formFamily, val, formAccountID));
                    setFormFamily(val);
                    modelFetchSeqRef.current += 1;
                    setEndpointModels([]);
                    setIsPullingModels(false);
                    setIsModelPickerOpen(false);
                    if (!iconManuallySelected) {
                      setFormIcon(getProviderDefaultIcon(val, formName, formBaseURL));
                    }
                  }}
                >
                  <SelectTrigger
                    id={`${fieldIdPrefix}-family`}
                    className={styles['protocol-select']}
                    disabled={createApiConnectionMutation.isPending || updateApiConnectionMutation.isPending}
                  >
                    <SelectValue>
                      {(current: string | null) => {
                        const selected = lookupProviderFamily(current ?? undefined);
                        return lineSlotChildren(
                          selected ? renderFamilyLabel(selected) : (current ?? ''),
                          'glyph-label is-clipped',
                        );
                      }}
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent
                    footer={
                      !isMoreFamiliesOpen && SECONDARY_PROVIDER_FAMILIES.length > 0 ? (
                        <div className={styles['protocol-more-footer']}>
                          <button
                            type="button"
                            className={styles['protocol-more-btn']}
                            onMouseDown={(e) => e.preventDefault()}
                            onClick={() => setIsMoreFamiliesOpen(true)}
                          >
                            <span className="glyph-label">{t('pro.family_show_more')}</span>
                            <DownOutlined className={styles['protocol-more-caret']} />
                          </button>
                        </div>
                      ) : undefined
                    }
                  >
                    {PRIMARY_PROVIDER_FAMILIES.map((family) => (
                      <SelectItem key={family.id} value={family.id}>
                        {renderFamilyLabel(family)}
                      </SelectItem>
                    ))}
                    {isMoreFamiliesOpen && (
                      <>
                        <SelectSeparator />
                        {SECONDARY_PROVIDER_FAMILIES.map((family) => (
                          <SelectItem key={family.id} value={family.id}>
                            {renderFamilyLabel(family)}
                          </SelectItem>
                        ))}
                      </>
                    )}
                    {formFamily && !familyMeta && (
                      <SelectItem value={formFamily}>{formFamily}</SelectItem>
                    )}
                  </SelectContent>
                </SelectRoot>
              </Field>
            </div>
            <div>
              <Field label={t('pro.field_name')} htmlFor={`${fieldIdPrefix}-name`} required>
                <Input
                  id={`${fieldIdPrefix}-name`}
                  value={formName}
                  onChange={(e) => {
                  const val = e.target.value;
                  setFormName(val);
                  if (!iconManuallySelected) {
                    setFormIcon(getProviderDefaultIcon(formFamily, val, formBaseURL));
                  }
                }}
                  placeholder={t(familyMeta?.namePlaceholderKey ?? 'pro.field_name_ph')}
                />
              </Field>
            </div>
          </div>

          {/* Base URL */}
          <Field
            required={familyMeta?.requiresBaseURL ?? false}
            label={t('pro.field_base_url')}
            htmlFor={`${fieldIdPrefix}-base-url`}
            hint={t(
              familyMeta
                ? familyMeta.baseURLIncludesV1
                  ? 'pro.field_base_url_desc_with_v1'
                  : 'pro.field_base_url_desc_no_v1'
                : 'pro.field_base_url_desc',
            )}
          >
            <Input
              id={`${fieldIdPrefix}-base-url`}
              value={formBaseURL}
              onChange={(e) => {
                const val = e.target.value;
                setFormBaseURL(val);
                modelFetchSeqRef.current += 1;
                setEndpointModels([]);
                setIsPullingModels(false);
                if (!iconManuallySelected) {
                  setFormIcon(getProviderDefaultIcon(formFamily, formName, val));
                }
              }}
              placeholder={familyMeta?.baseURLPlaceholder ?? 'https://example.com/v1'}
              dir="ltr"
            />
          </Field>

          {/* Guidance sits with the URL that makes the header necessary: the
              Custom Headers group is collapsed by default, and a requirement
              discovered only after a failed request is the bug this prevents. */}
          {openCodeSession === 'missing' && (
            <Notice
              tone="warning"
              className={styles['endpoint-notice']}
              title={t('pro.opencode_session_title')}
              description={t('pro.opencode_session_desc', {
                header: OPENCODE_SESSION_HEADER,
                value: OPENCODE_SESSION_HEADER_VALUE,
              })}
              action={
                <Button size="sm" onClick={handleAddOpenCodeSessionHeader}>
                  {t('pro.opencode_session_add', { header: OPENCODE_SESSION_HEADER })}
                </Button>
              }
            />
          )}
          {/* Two configured ids are reported, never resolved: whichever one this
              console picked would silently replace the other on the wire. */}
          {openCodeSession === 'conflict' && (
            <Notice
              tone="warning"
              className={styles['endpoint-notice']}
              title={t('pro.opencode_session_conflict_title')}
              description={t('pro.opencode_session_conflict_desc', { header: OPENCODE_SESSION_HEADER })}
              action={
                <Button size="sm" onClick={() => setHeadersSectionOpen(true)}>
                  {t('pro.opencode_session_review')}
                </Button>
              }
            />
          )}

          {/* Section: official balance, under the endpoint that makes it readable. It unfolds
              when the typed URL is recognised and folds away when it no longer is, so the fields
              below glide instead of jumping. A drawer opened on such an endpoint shows it at once,
              and each record gets its own fold, so one record's group never folds into another's. */}
          <div key={editingApiConnection?.id ?? 'create'} className={styles['balance-slot']}>
            <Fold isOpen={Boolean(balanceProvider)} className={styles['balance-fold']}>
              {shownBalanceProvider && (
                <ApiConnectionBalanceSection
                  official={shownBalanceProvider}
                  baseURL={formBaseURL}
                  apiConnectionId={editingApiConnection?.id}
                  isConnectionDisabled={storedConnectionDisabled ?? Boolean(editingApiConnection?.disabled)}
                  keys={formKeys}
                  balanceKey={{
                    draft: formBalanceKey,
                    onDraftChange: setFormBalanceKey,
                    isStored: Boolean(editingApiConnection?.balance_key_configured),
                    storedMask: editingApiConnection?.balance_key_mask,
                    isRemoved: isBalanceKeyRemoved,
                    onRemovedChange: setIsBalanceKeyRemoved,
                  }}
                  storedBalance={storedBalance}
                  pinnedKeyIndex={balanceKeyPin}
                  onPinKey={onPinBalanceKey}
                  onUnpinKey={onUnpinBalanceKey}
                  isStoredDirty={isStoredBalanceDirty}
                  onStoredBalanceUpdated={onStoredBalanceUpdated}
                  isOpen={balanceSectionOpen}
                  onToggle={() => setBalanceSectionOpen((prev) => !prev)}
                />
              )}
            </Fold>
          </div>

          {/* Website: console metadata, deliberately not a CPA field. */}
          <Field
            label={t('pro.field_website')}
            htmlFor={`${fieldIdPrefix}-website`}
            hint={t('pro.field_website_desc')}
            error={websiteInputState.status === 'error' ? websiteInputState.help : undefined}
          >
            <Input
              id={`${fieldIdPrefix}-website`}
              value={formWebsite}
              onChange={(e) => setFormWebsite(e.target.value)}
              placeholder="https://example.com"
              className="config-mono-input"
              status={websiteInputState.status === 'error' ? 'error' : undefined}
              allowClear
            />
          </Field>

          {/* Prefix & Priority */}
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div>
              <Field label={t('pro.field_prefix')} htmlFor={`${fieldIdPrefix}-prefix`}>
                <Input
                  id={`${fieldIdPrefix}-prefix`}
                  value={formPrefix}
                  onChange={(e) => setFormPrefix(e.target.value)}
                  placeholder="e.g. prefix"
                  dir='ltr'
                  className='rtl-placeholder'
                />
              </Field>
            </div>
            <div>
              <Field label={t('pro.field_priority')} htmlFor={`${fieldIdPrefix}-priority`}>
                <NumberInput
                  id={`${fieldIdPrefix}-priority`}
                  value={formPriority}
                  onChange={(val) => setFormPriority(val)}
                  placeholder="e.g. 1"
                  className={styles['full-width']}
                />
              </Field>
            </div>
          </div>

          {formFamily === 'openai-compatibility' && (
            <Field
              label={t('pro.field_account_id')}
              htmlFor={`${fieldIdPrefix}-account-id`}
              hint={t('pro.field_account_id_default_hint')}
            >
              <Input
                id={`${fieldIdPrefix}-account-id`}
                value={formAccountID}
                onChange={(e) => setFormAccountID(e.target.value)}
                placeholder={t('pro.field_account_id_ph')}
                className="config-mono-input"
                autoComplete="off"
                spellCheck={false}
                allowClear
              />
            </Field>
          )}

          {/* Test Model */}
          <Field
            label={t('pro.field_test_model')}
            htmlFor={`${fieldIdPrefix}-test-model`}
            hint={t('pro.field_test_model_hint')}
          >
            <AutoComplete
              id={`${fieldIdPrefix}-test-model`}
              value={formTestModel}
              options={testModelOptions}
              filterOption={(input, option) => {
                const query = input.trim().toLowerCase();
                if (!query || testModelValueSet.has(query)) {
                  return true;
                }
                const labelText = typeof option?.label === 'string' ? option.label : option?.value ?? '';
                return labelText.toLowerCase().includes(query) || (option?.value ?? '').toLowerCase().includes(query);
              }}
              onChange={setFormTestModel}
              onSelect={(val) => setFormTestModel(val)}
              placeholder={
                firstConfiguredModel
                  ? t('pro.test_auto', { model: firstConfiguredModel })
                  : t('pro.test_model_placeholder')
              }
              allowClear
              clearLabel={t('pro.clear_test_model')}
              showCaret={testModelOptions.length > 0}
              dir="ltr"
              inputClassName="config-mono-input rtl-placeholder"
            />
          </Field>

          {/* Flag: Disabled */}
          <div className={styles['flag-list']}>
            <div className={styles['flag']}>
              <Checkbox
                checked={formDisabled}
                onCheckedChange={(checked) => setFormDisabled(checked)}
              >
                <span className={styles['flag-label']}>{t('pro.field_disabled')}</span>
              </Checkbox>
            </div>
          </div>

          {/* Section: API Key Entries */}
          <EditorSection
            title={t('pro.section_keys')}
            count={formKeys.length}
            isOpen={keysSectionOpen}
            onToggle={() => setKeysSectionOpen((prev) => !prev)}
          >
                {/* Top Action Row */}
                <div className={styles['section-actions']}>
                  <Button
                    variant="dashed"
                    icon={<PlusOutlined />}
                    onClick={handleKeyAdd}
                  >
                    {t('pro.add_key_entry')}
                  </Button>
                  <Button
                    loading={isTestingAllKeys}
                    disabled={isTestingAllKeys}
                    onClick={handleTestAllKeys}
                  >
                    {t('pro.test_all')}
                  </Button>
                </div>

                {/* Key Cards List */}
                <div className={styles['item-list']}>
                  {formKeys.map((k, idx) => {
                    const isExpanded = expandedKeyIds.has(k.id);
                    const displayKey = (k.apiKey || '').trim();
                    const ownAccountID = (k.accountId || '').trim();
                    const providerDefaultAccountID = formFamily === 'openai-compatibility' ? formAccountID.trim() : '';
                    const effectiveAccountID = ownAccountID || providerDefaultAccountID;
                    const isInheritedAccountID = !ownAccountID && Boolean(providerDefaultAccountID);
                    const probeResult = keyProbeResults[k.id];

                    return (
                      <div key={k.id} className={styles['item-card']}>
                        {/* Key Item Header: the title and the masked key are one toggle, so a
                            keyboard reaches it and a screen reader hears its state. */}
                        <div className={styles['item-head']}>
                          <button
                            type="button"
                            className={styles['item-toggle']}
                            aria-expanded={isExpanded}
                            onClick={() => toggleKeyExpanded(k.id)}
                          >
                            <span className={styles['item-title']}>{t('pro.key_label', { n: idx + 1 })}</span>
                            {displayKey && (
                              <span className={styles['item-key']} data-tip={maskKeyText(displayKey)} data-tip-overflow="">
                                {maskKeyText(displayKey)}
                              </span>
                            )}
                            {effectiveAccountID && (
                              <Tag
                                size="small"
                                className={`${styles['item-account-id']}${isInheritedAccountID ? ` ${styles['item-account-id-inherited']}` : ''}`}
                                data-testid={`key-account-id-badge-${idx}`}
                                data-tip={t('pro.account_id_tip', { ids: effectiveAccountID })}
                              >
                                <span className={`${styles['item-account-id-text']} glyph-label is-clipped`}>{effectiveAccountID}</span>
                              </Tag>
                            )}
                          </button>

                          <div className={styles['item-actions']}>
                            <Button
                              variant="link"
                              size="sm"
                              loading={testingKeyIds.has(k.id)}
                              disabled={testingKeyIds.has(k.id)}
                              onClick={() => handleTestKey(k, idx)}
                            >
                              {t('pro.test_single')}
                            </Button>
                            {/* A pointer affordance only: the header button is the toggle a
                                keyboard and a screen reader use, and a second one would be
                                announced twice. */}
                            <Button
                              variant="ghost"
                              size="sm"
                              icon={<DownOutlined className={styles['chevron']} />}
                              data-expanded={isExpanded || undefined}
                              aria-hidden="true"
                              tabIndex={-1}
                              onClick={() => toggleKeyExpanded(k.id)}
                            />
                            {formKeys.length > 1 && (
                              <ConfirmAction
                                title={t('pro.delete_key_confirm')}
                                onConfirm={() => {
                                  setFormKeys((prev) => prev.filter((item) => item.id !== k.id));
                                  setExpandedKeyIds((prev) => {
                                    const next = new Set(prev);
                                    next.delete(k.id);
                                    return next;
                                  });
                                }}
                                isDanger
                              >
                                <Button
                                  variant="ghost"
                                  size="sm"
                                  danger
                                  icon={<CloseOutlined />}
                                  aria-label={`${t('common.delete')}: ${t('pro.key_label', { n: idx + 1 })}`}
                                />
                              </ConfirmAction>
                            )}
                          </div>
                        </div>

                        {/* Inline model-inference probe verdict for this key */}
                        {probeResult && (
                          <div
                            className={styles['key-probe-result']}
                            data-status={probeResult.status}
                            data-testid={`key-probe-result-${idx}`}
                          >
                            <div className={styles['key-probe-head']}>
                              <StatusLabel
                                size="small"
                                tone={probeResult.status === 'ok' ? 'success' : 'danger'}
                              >
                                {t(probeResult.status === 'ok' ? 'pro.probe_status_ok' : 'pro.probe_status_failed')}
                              </StatusLabel>
                              <MetaLine tone="quiet" className={styles['key-probe-meta']}>
                                {probeResult.model && (
                                  <code className={styles['key-probe-code']}>{probeResult.model}</code>
                                )}
                                {probeResult.status === 'error' && probeResult.statusCode ? (
                                  <code className={styles['key-probe-code']}>{`HTTP ${probeResult.statusCode}`}</code>
                                ) : null}
                                {probeResult.latencyMs !== undefined && (
                                  <span className={styles['key-probe-latency']}>{`${probeResult.latencyMs} ms`}</span>
                                )}
                              </MetaLine>
                            </div>
                            {probeResult.status === 'error' && probeResult.error && (
                              <div className={styles['key-probe-error']}>
                                {probeResult.error}
                              </div>
                            )}
                          </div>
                        )}

                        {/* Key Item Body (when expanded) */}
                        <Fold isOpen={isExpanded} className={styles['item-body']}>
                          {/* API Key */}
                          <div>
                            <div className={styles['item-field-label']}>
                              {t('pro.api_key_label')}
                            </div>
                            <SecretInput
                              value={k.apiKey || ''}
                              onChange={(e) =>
                                setFormKeys((prev) =>
                                  prev.map((item) =>
                                    item.id === k.id ? { ...item, apiKey: e.target.value } : item
                                  )
                                )
                              }
                              placeholder={t('pro.field_key_ph_create')}
                              className={styles['full-width']}
                            />
                          </div>

                          {/* Account ID */}
                          <div>
                            <div className={styles['item-field-heading']}>
                              <label
                                className={`${styles['item-field-label-inline']} glyph-label`}
                                htmlFor={`${fieldIdPrefix}-key-${k.id}-account-id`}
                              >
                                {t('pro.field_account_id')}
                              </label>
                              <InfoHint
                                content={t(
                                  formFamily === 'openai-compatibility'
                                    ? 'pro.key_account_id_override_hint'
                                    : 'pro.field_account_id_hint',
                                )}
                                target={t('pro.field_account_id')}
                              />
                            </div>
                            <Input
                              id={`${fieldIdPrefix}-key-${k.id}-account-id`}
                              value={k.accountId || ''}
                              onChange={(e) =>
                                setFormKeys((prev) =>
                                  prev.map((item) =>
                                    item.id === k.id ? editKeyAccountId(item, e.target.value, formFamily) : item
                                  )
                                )
                              }
                              placeholder={
                                providerDefaultAccountID
                                  ? t('pro.key_account_id_inherit_ph', { id: providerDefaultAccountID })
                                  : t('pro.field_account_id_ph')
                              }
                              className={`${styles['full-width']} config-mono-input`}
                              autoComplete="off"
                              spellCheck={false}
                              allowClear
                            />
                          </div>

                          {/* Proxy URL */}
                          <div>
                            <div className={styles['item-field-label']}>
                              {t('pro.proxy_url_label')}
                            </div>
                            <Input
                              value={k.proxyUrl || ''}
                              onChange={(e) =>
                                setFormKeys((prev) =>
                                  prev.map((item) =>
                                    item.id === k.id ? { ...item, proxyUrl: e.target.value } : item
                                  )
                                )
                              }
                              placeholder="http://127.0.0.1:7890"
                              className={styles['full-width']}
                              dir="ltr"
                            />
                          </div>

                          {/* Schedule Weight */}
                          <div>
                            <div className={styles['item-field-heading']}>
                              <span className={`${styles['item-field-label-inline']} glyph-label`}>
                                {t('pro.weight_label')}
                              </span>
                              <InfoHint content={t('pro.weight_desc')} target={t('pro.weight_label')} />
                            </div>
                            <NumberInput
                              value={k.weight ?? 1}
                              onChange={(val) =>
                                setFormKeys((prev) =>
                                  prev.map((item) =>
                                    item.id === k.id ? { ...item, weight: val ?? 1 } : item
                                  )
                                )
                              }
                              min={0}
                              max={1000000}
                              className={styles['full-width']}
                              placeholder="1"
                            />
                          </div>
                          {supportsDisableImageGeneration && (
                            <div>
                              <label
                                className={styles['item-field-label']}
                                htmlFor={`${fieldIdPrefix}-key-${k.id}-image-generation`}
                              >
                                {t('policy.image_generation')}
                              </label>
                              <Select
                                id={`${fieldIdPrefix}-key-${k.id}-image-generation`}
                                className={styles['full-width']}
                                value={k.disableImageGeneration ?? 'inherit'}
                                options={imageGenerationKeyOptions}
                                onChange={(disableImageGeneration: DisableImageGenerationOverride) =>
                                  setFormKeys((prev) =>
                                    prev.map((item) =>
                                      item.id === k.id ? { ...item, disableImageGeneration } : item
                                    )
                                  )
                                }
                              />
                            </div>
                          )}
                          <ConnectionPoolEditor
                            draft={k.connectionPool ?? EMPTY_CONNECTION_POOL_DRAFT}
                            defaults={buildConnectionPool(formConnectionPool)}
                            onChange={connectionPool => setFormKeys(previous => previous.map(item => item.id === k.id ? { ...item, connectionPool } : item))}
                          />
                        </Fold>
                      </div>
                    );
                  })}
                </div>
          </EditorSection>

          {/* Section: Custom Headers */}
          <EditorSection
            title={t('pro.section_headers')}
            count={formHeaders.length > 0 ? formHeaders.length : undefined}
            isOpen={headersSectionOpen}
            onToggle={() => setHeadersSectionOpen((prev) => !prev)}
          >
                {formHeaders.length > 0 && (
                  <div className={styles['header-list']}>
                    {formHeaders.map((h) => (
                      <div key={h.id} className={styles['header-row']}>
                        <Input
                          value={h.key}
                          onChange={(e) =>
                            setFormHeaders((prev) =>
                              prev.map((item) =>
                                item.id === h.id ? { ...item, key: e.target.value } : item
                              )
                            )
                          }
                          placeholder="X-Custom-Header"
                          dir='ltr'
                          className={styles['header-input']}
                        />
                        <Input
                          value={h.value}
                          onChange={(e) =>
                            setFormHeaders((prev) =>
                              prev.map((item) =>
                                item.id === h.id ? { ...item, value: e.target.value } : item
                              )
                            )
                          }
                          placeholder="value"
                          dir="ltr"
                          className={`rtl-placeholder ${styles['header-input']}`}
                        />
                        <Button
                          size="sm"
                          variant="ghost"
                          danger
                          icon={<CloseOutlined />}
                          aria-label={`${t('common.delete')}: ${h.key || t('pro.section_headers')}`}
                          onClick={() =>
                            setFormHeaders((prev) => prev.filter((item) => item.id !== h.id))
                          }
                        />
                      </div>
                    ))}
                  </div>
                )}
                <Button
                  variant="dashed"
                  icon={<PlusOutlined />}
                  onClick={() =>
                    setFormHeaders((prev) => [
                      ...prev,
                      { id: `hdr-${Date.now()}-${formKeys.length}`, key: '', value: '' },
                    ])
                  }
                >
                  {t('pro.add_header_entry')}
                </Button>
          </EditorSection>

          {/* Section: Custom Models */}
          <EditorSection
            title={t('pro.section_models')}
            count={formModels.length > 0 ? formModels.length : undefined}
            isOpen={modelsSectionOpen}
            onToggle={() => setModelsSectionOpen((prev) => !prev)}
          >
                {/* Action Row: Fetch model list on right */}
                <div className={styles['section-actions']}>
                  <div className={styles['section-note']}>
                    {endpointModels.length > 0 && (
                      <span className={styles['section-note-accent']}>
                        {t('pro.model_list_fetched', { n: endpointModels.length })}
                      </span>
                    )}
                  </div>
                  <div className={styles['section-buttons']}>
                    {endpointModels.length > 0 && (
                      <Button icon={<CheckSquareOutlined />} onClick={() => setIsModelPickerOpen(true)}>
                        {t('pro.pick_models')}
                      </Button>
                    )}
                    <Button
                      icon={<SyncOutlined spin={isPullingModels} />}
                      loading={isPullingModels}
                      onClick={handlePullModels}
                    >
                      {endpointModels.length > 0
                        ? t('pro.refresh_model_list')
                        : t('pro.fetch_model_list')}
                    </Button>
                  </div>
                </div>

                {/* Column Titles */}
                {formModels.length > 0 && (
                  <div className={styles['model-columns']}>
                    <div>{t('pro.actual_request_model')}</div>
                    <div>{t('pro.alias_optional')}</div>
                    <div className={styles['model-columns-spacer']} />
                  </div>
                )}

                {/* Configured Models List */}
                {formModels.length > 0 && (
                  <div className={`${styles['item-list']} ${styles['item-list-spaced']}`}>
                    {formModels.map((m) => {
                      const isExpanded = expandedModelIds.has(m.id);
                      const otherSelected = new Set(
                        formModels
                          .filter((item) => item.id !== m.id && item.name.trim() !== '')
                          .map((item) => item.name)
                      );
                      // Filtered as the operator types, with models already
                      // configured on this connection suppressed. The list is
                      // pre-filtered rather than left to AutoComplete's own
                      // `filterOption`, whose combobox default is "do not
                      // filter" - the dropdown used to show the whole catalog
                      // no matter what was typed.
                      const modelOptions = modelOptionsFor(
                        endpointModels,
                        m.name,
                        otherSelected,
                      ).map((name) => ({ label: name, value: name }));

                      return (
                        <div key={m.id} id={`model-card-${m.id}`} className={`${styles['item-card']} ${styles['model-card']}`}>
                          {/* Model Card Header */}
                          <div className={styles['model-head']}>
                            <AutoComplete
                              value={m.name}
                              options={modelOptions}
                              filterOption={false}
                              placeholder={t('pro.actual_request_model')}
                              showCaret={endpointModels.length > 0}
                              onSelect={(val) => {
                                setFormModels((prev) =>
                                  prev.map((item) =>
                                    item.id === m.id
                                      ? {
                                          ...item,
                                          name: val,
                                          alias: item.alias.trim() ? item.alias : val,
                                        }
                                      : item
                                  )
                                );
                              }}
                              onChange={(val) => {
                                setFormModels((prev) =>
                                  prev.map((item) =>
                                    item.id === m.id ? { ...item, name: val } : item
                                  )
                                );
                              }}
                              className={styles['model-input']}
                              inputClassName='rtl-placeholder'
                              dir="ltr"
                            />
                            <Input
                              value={m.alias}
                              onChange={(e) =>
                                setFormModels((prev) =>
                                  prev.map((item) =>
                                    item.id === m.id ? { ...item, alias: e.target.value } : item
                                  )
                                )
                              }
                              placeholder={t('pro.alias_optional')}
                              dir="ltr"
                              className={`rtl-placeholder ${styles['model-input']}`}
                            />
                            <Button
                              variant="ghost"
                              size="sm"
                              icon={<DownOutlined className={styles['chevron']} />}
                              aria-label={m.name || t('pro.actual_request_model')}
                              aria-expanded={isExpanded}
                              onClick={() => toggleModelExpanded(m.id)}
                            />
                            <Button
                              size="sm"
                              variant="ghost"
                              danger
                              icon={<CloseOutlined />}
                              aria-label={`${t('common.delete')}: ${m.name || t('pro.actual_request_model')}`}
                              onClick={() => {
                                setFormModels((prev) => prev.filter((item) => item.id !== m.id));
                                setExpandedModelIds((prev) => {
                                  const next = new Set(prev);
                                  next.delete(m.id);
                                  return next;
                                });
                              }}
                            />
                          </div>

                          {/* Model Card Body (expanded) */}
                          <Fold isOpen={isExpanded} className={styles['item-body']}>
                            {/* Only the OpenAI-compatible model entry has the image flag;
                                CPA refuses it on every other family's list. */}
                            {supportsModelImage && (
                              <div className={styles['flag-row']}>
                                <Checkbox
                                  checked={m.image || false}
                                  onCheckedChange={(checked) => updateModelImage(m.id, checked)}
                                >
                                  <span className={styles['flag-label']}>
                                    {t('pro.allow_image_endpoint')}
                                  </span>
                                </Checkbox>
                                <InfoHint
                                  content={t('pro.allow_image_endpoint_desc')}
                                  target={t('pro.allow_image_endpoint')}
                                />
                              </div>
                            )}

                            {/* Option: Allowed Thinking Levels */}
                            <div>
                              <div className={styles['level-head']}>
                                <span className={styles['item-field-label']}>
                                  {t('pro.allowed_thinking_levels')}
                                </span>
                                <Checkbox
                                  className={styles['level-select-all']}
                                  checked={THINKING_LEVEL_OPTIONS.every((opt) => m.thinking?.levels?.includes(opt.value))}
                                  indeterminate={THINKING_LEVEL_OPTIONS.some((opt) => m.thinking?.levels?.includes(opt.value))
                                    && !THINKING_LEVEL_OPTIONS.every((opt) => m.thinking?.levels?.includes(opt.value))}
                                  onCheckedChange={(checked) => {
                                    const current = m.thinking?.levels ?? [];
                                    const known = new Set(THINKING_LEVEL_OPTIONS.map((opt) => opt.value));
                                    const next = checked
                                      ? [...THINKING_LEVEL_OPTIONS.map((opt) => opt.value), ...current.filter((level) => !known.has(level))]
                                      : current.filter((level) => !known.has(level));
                                    setThinkingLevels(m.id, next);
                                  }}
                                >
                                  {t('pro.select_all')}
                                </Checkbox>
                              </div>
                              <div className="grid grid-cols-1 gap-2.5 sm:grid-cols-2">
                                {THINKING_LEVEL_OPTIONS.map((opt) => {
                                  const isChecked =
                                    m.thinking?.levels?.includes(opt.value) || false;
                                  return (
                                    <div key={opt.value}>
                                      {/* The tile is the checkbox's label: one control, so the whole
                                          tile takes the click and a keyboard reaches the box once. */}
                                      <label className={`${styles['level-option']} ${isChecked ? styles['level-option-checked'] : ''}`}>
                                        <span className={styles['level-start']}>
                                          <Checkbox checked={isChecked} onCheckedChange={() => toggleThinkingLevel(m.id, opt.value)} />
                                          <span className={styles['level-label']}>{t(opt.labelKey)}</span>
                                        </span>
                                        <span className={styles['level-value']}>{opt.value}</span>
                                      </label>
                                    </div>
                                  );
                                })}
                              </div>
                            </div>

                            <ModelOptionsFields
                              idPrefix={`model-${m.id}`}
                              options={m.options}
                              fields={modelOptionFields}
                              problem={modelOptionsProblem(m.options, modelOptionFields)}
                              onChange={(patch) =>
                                setFormModels((prev) =>
                                  prev.map((item) =>
                                    item.id === m.id ? { ...item, options: { ...item.options, ...patch } } : item
                                  )
                                )
                              }
                            />
                          </Fold>
                        </div>
                      );
                    })}
                  </div>
                )}

                <Button variant="dashed" icon={<PlusOutlined />} onClick={handleAddModel}>
                  {t('pro.add_model_entry')}
                </Button>
          </EditorSection>

          {/* Section: Runtime policy */}
          <EditorSection
            title={t('policy.section')}
            count={policyOverrideCount > 0 ? policyOverrideCount : undefined}
            isOpen={policySectionOpen}
            onToggle={() => setPolicySectionOpen((prev) => !prev)}
          >
            <RuntimePolicySection
              connectionPool={formConnectionPool}
              onConnectionPoolChange={setFormConnectionPool}
              poolGroupName={editingApiConnection?.family === formFamily ? editingApiConnection.connection_pool?.group_name : undefined}
              poolGroupSize={editingApiConnection?.family === formFamily ? editingApiConnection.connection_pool?.group_size ?? formKeys.length : formKeys.length}
              policy={formPolicy}
              onPolicyChange={setFormPolicy}
              behavior={formBehavior}
              onBehaviorChange={setFormBehavior}
              supportsErrorRules={familyMeta?.supportsErrorRules ?? false}
              behaviorSwitches={familyMeta?.behaviorSwitches ?? []}
              showProblems={isPolicyChecked}
            />
          </EditorSection>
        </div>
        <ModelPickerModal
          isOpen={isModelPickerOpen && isApiConnectionDrawerOpen && endpointModels.length > 0}
          models={endpointModels}
          configured={configuredModelNames}
          onApply={handleAddPickedModels}
          onClose={() => setIsModelPickerOpen(false)}
        />
      </AppDrawer>
  );
}
