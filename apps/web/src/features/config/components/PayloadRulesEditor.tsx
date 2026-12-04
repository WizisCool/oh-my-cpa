import type React from 'react';
import { useEffect, useState } from 'react';

import { Collapse } from '@/shared/components/common/Collapse';
import { Combobox } from '@/shared/components/ui/combobox';
import { Select } from '@/shared/components/ui/select';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { DeleteOutlined, PlusOutlined } from '../../../shared/components/icons';
import type { Document } from 'yaml';

import {
  generateDynamicId,
  type PayloadKVCondition,
  type PayloadModelItem,
  type PayloadValidationIssue,
  type SavedInactiveReplaceTargetEntry,
  type UnresolvedReplacePendingEntry,
} from './payloadRules';
import {
  renderFilterCategoryContent,
  renderRawCategoryContent,
  renderReplaceCategoryContent,
  renderTypedCategoryContent,
} from './payloadRuleSections';
import { usePayloadRulesDraft } from './usePayloadRulesDraft';
import { Tag } from '../../../shared/components/common/Tag';
import { Notice } from '../../../shared/components/feedback';
import './config.css';
import { AppModal } from '../../../shared/components/common/AppModal';

/** Re-exported for the page, which reports the issues back to the operator. */
export type { PayloadValidationIssue };

export interface PayloadRulesEditorProps {
  doc: Document | null;
  liveDocRef?: React.MutableRefObject<Document | null>;
  onDocChange: () => void;
  onValidationChange?: (issues: PayloadValidationIssue[]) => void;
  onPendingChange?: (hasPending: boolean) => void;
  unresolvedPending?: UnresolvedReplacePendingEntry[];
  onUnresolvedPendingChange?: React.Dispatch<React.SetStateAction<UnresolvedReplacePendingEntry[]>>;
  onMountChange?: (mounted: boolean) => void;
  flushPendingRef?: React.MutableRefObject<(() => boolean) | null>;
  clearPendingRef?: React.MutableRefObject<(() => void) | null>;
  savedInactiveTargetsRef?: React.MutableRefObject<SavedInactiveReplaceTargetEntry[]>;
  resetVersion?: number;
  validateTrigger?: number;
}

export const PayloadRulesEditor: React.FC<PayloadRulesEditorProps> = ({
  doc,
  liveDocRef,
  onDocChange,
  onValidationChange,
  onPendingChange,
  unresolvedPending,
  onUnresolvedPendingChange,
  onMountChange,
  flushPendingRef,
  clearPendingRef,
  savedInactiveTargetsRef,
  resetVersion,
  validateTrigger,
}) => {
  // The draft is where every panel's state and every mutation lives; the panels
  // themselves are rendered by `payloadRuleSections`, each given this draft.
  const draft = usePayloadRulesDraft({
    doc,
    liveDocRef,
    onDocChange,
    onValidationChange,
    onPendingChange,
    unresolvedPending,
    onUnresolvedPendingChange,
    onMountChange,
    flushPendingRef,
    clearPendingRef,
    savedInactiveTargetsRef,
    resetVersion,
    validateTrigger,
  });
  const {
    activePanels,
    setActivePanels,
    defaultRules,
    defaultRawRules,
    overrideRules,
    overrideRawRules,
    replaceRules,
    filterRules,
    advModalState,
    setAdvModalState,
    updateModelById,
    t,
  } = draft;

  const items = [
    {
      key: 'default',
      label: (
        <div className="payload-panel-header">
          <div className="payload-panel-title-wrap">
            <span className="payload-panel-title">{t('cfg.payload_cat_default')}</span>
            <span className="payload-panel-desc">{t('cfg.payload_cat_default_desc')}</span>
          </div>
          {defaultRules.length > 0 && (
            <Tag>{defaultRules.length}</Tag>
          )}
        </div>
      ),
      children: renderTypedCategoryContent(draft, 'default'),
    },
    {
      key: 'default-raw',
      label: (
        <div className="payload-panel-header">
          <div className="payload-panel-title-wrap">
            <span className="payload-panel-title">{t('cfg.payload_cat_default_raw')}</span>
            <span className="payload-panel-desc">{t('cfg.payload_cat_default_raw_desc')}</span>
          </div>
          {defaultRawRules.length > 0 && (
            <Tag>{defaultRawRules.length}</Tag>
          )}
        </div>
      ),
      children: renderRawCategoryContent(draft, 'default-raw'),
    },
    {
      key: 'override',
      label: (
        <div className="payload-panel-header">
          <div className="payload-panel-title-wrap">
            <span className="payload-panel-title">{t('cfg.payload_cat_override')}</span>
            <span className="payload-panel-desc">{t('cfg.payload_cat_override_desc')}</span>
          </div>
          {overrideRules.length > 0 && (
            <Tag>{overrideRules.length}</Tag>
          )}
        </div>
      ),
      children: renderTypedCategoryContent(draft, 'override'),
    },
    {
      key: 'override-raw',
      label: (
        <div className="payload-panel-header">
          <div className="payload-panel-title-wrap">
            <span className="payload-panel-title">{t('cfg.payload_cat_override_raw')}</span>
            <span className="payload-panel-desc">{t('cfg.payload_cat_override_raw_desc')}</span>
          </div>
          {overrideRawRules.length > 0 && (
            <Tag>{overrideRawRules.length}</Tag>
          )}
        </div>
      ),
      children: renderRawCategoryContent(draft, 'override-raw'),
    },
    {
      key: 'replace',
      label: (
        <div className="payload-panel-header">
          <div className="payload-panel-title-wrap">
            <span className="payload-panel-title">{t('cfg.payload_cat_replace')}</span>
            <span className="payload-panel-desc">{t('cfg.payload_cat_replace_desc')}</span>
          </div>
          {replaceRules.length > 0 && (
            <Tag>{replaceRules.length}</Tag>
          )}
        </div>
      ),
      children: renderReplaceCategoryContent(draft),
    },
    {
      key: 'filter',
      label: (
        <div className="payload-panel-header">
          <div className="payload-panel-title-wrap">
            <span className="payload-panel-title">{t('cfg.payload_cat_filter')}</span>
            <span className="payload-panel-desc">{t('cfg.payload_cat_filter_desc')}</span>
          </div>
          {filterRules.length > 0 && (
            <Tag>{filterRules.length}</Tag>
          )}
        </div>
      ),
      children: renderFilterCategoryContent(draft),
    },
  ];

  // ── Advanced Model Modal ───────────────────────────────────────────────────
  const [advDraft, setAdvDraft] = useState<PayloadModelItem | null>(null);

  useEffect(() => {
    if (advModalState?.model) {
      setAdvDraft(JSON.parse(JSON.stringify(advModalState.model)));
    } else {
      setAdvDraft(null);
    }
  }, [
    advModalState?.open,
    advModalState?.category,
    advModalState?.ruleId,
    advModalState?.modelId,
    advModalState?.model,
  ]);

  const handleSaveAdvanced = () => {
    if (!advModalState || !advDraft || advModalState.isTargetStale) return;
    updateModelById(
      advModalState.category,
      advModalState.ruleId,
      advModalState.modelId,
      advDraft
    );
    setAdvModalState(null);
  };

  const renderKvEditor = (
    label: string,
    items: PayloadKVCondition[] = [],
    onChange: (items: PayloadKVCondition[]) => void
  ) => {
    return (
      <div className="payload-adv-field">
        <div className="payload-adv-kv-header">
          <label className="payload-adv-label">{label}</label>
          <Button
            size="sm"
            variant="link"
            icon={<PlusOutlined />}
            onClick={() =>
              onChange([
                ...items,
                { id: generateDynamicId('kv'), key: '', value: '' },
              ])
            }
          >
            {t('cfg.payload_adv_add_condition')}
          </Button>
        </div>
        <div className="payload-adv-kv-list">
          {items.map((it, idx) => (
            <div key={it.id} className="payload-adv-kv-row">
              <Input
                size="sm"
                placeholder={t('cfg.payload_adv_kv_key')}
                value={it.key}
                onChange={(e) => {
                  const copy = [...items];
                  copy[idx] = { ...copy[idx], key: e.target.value };
                  onChange(copy);
                }}
              />
              <Input
                size="sm"
                placeholder={t('cfg.payload_adv_kv_val')}
                value={it.value !== undefined && it.value !== null ? String(it.value) : ''}
                onChange={(e) => {
                  const copy = [...items];
                  copy[idx] = { ...copy[idx], value: e.target.value };
                  onChange(copy);
                }}
              />
              <Button
                size="sm"
                variant="ghost"
                danger
                icon={<DeleteOutlined />}
                onClick={() => onChange(items.filter((_, i) => i !== idx))}
              />
            </div>
          ))}
        </div>
      </div>
    );
  };

  return (
    <div className="payload-rules-container">
      <Collapse
        variant="cards"
        activeKey={activePanels}
        onChange={(keys) => setActivePanels(Array.isArray(keys) ? keys : [keys])}
        items={items}
        className="payload-collapse"
      />

      {/* Advanced Model Conditions Modal */}
      <AppModal
        title={`${t('cfg.payload_adv_title')} - ${advDraft?.name || t('cfg.payload_models_title')}`}
        open={Boolean(advModalState?.open)}
        onOk={handleSaveAdvanced}
        onCancel={() => setAdvModalState(null)}
        okButtonProps={advModalState?.isTargetStale ? { disabled: true } : undefined}
        mask={advModalState?.isTargetStale ? { closable: false } : true}
        okText={t('common.confirm')}
        cancelText={advModalState?.isTargetStale ? t('cfg.payload_replace_pending_discard') : t('common.cancel')}
        destroyOnHidden
      >
        {advDraft && (
          <div className="payload-adv-modal-body">
            {advModalState?.isTargetStale && (
              <Notice
                tone="warning"
                title={t('cfg.payload_adv_target_stale')}
                data-testid="payload-adv-stale-notice"
              />
            )}
            {/* from-protocol */}
            <div className="payload-adv-field">
              <label className="payload-adv-label">{t('cfg.payload_adv_from_proto')}</label>
              <Select
                size="sm"
                style={{ width: '100%' }}
                allowClear
                placeholder="openai / responses / gemini / claude"
                value={advDraft.fromProtocol}
                options={[
                  { value: 'openai', label: 'openai' },
                  { value: 'responses', label: 'responses' },
                  { value: 'gemini', label: 'gemini' },
                  { value: 'claude', label: 'claude' },
                ]}
                onChange={(val) => setAdvDraft({ ...advDraft, fromProtocol: val })}
              />
            </div>

            {/* headers */}
            {renderKvEditor(
              t('cfg.payload_adv_headers'),
              advDraft.headers,
              (hdrs) => setAdvDraft({ ...advDraft, headers: hdrs })
            )}

            {/* match */}
            {renderKvEditor(
              t('cfg.payload_adv_match'),
              advDraft.match,
              (m) => setAdvDraft({ ...advDraft, match: m })
            )}

            {/* not-match */}
            {renderKvEditor(
              t('cfg.payload_adv_not_match'),
              advDraft.notMatch,
              (nm) => setAdvDraft({ ...advDraft, notMatch: nm })
            )}

            {/* exist paths */}
            <div className="payload-adv-field">
              <label className="payload-adv-label">{t('cfg.payload_adv_exist')}</label>
              <Combobox<string[]>
                mode="tags"
                size="sm"
                style={{ width: '100%' }}
                placeholder={t('cfg.payload_adv_add_path')}
                value={advDraft.exist ?? []}
                onChange={(tags) => setAdvDraft({ ...advDraft, exist: tags })}
              />
            </div>

            {/* not-exist paths */}
            <div className="payload-adv-field">
              <label className="payload-adv-label">{t('cfg.payload_adv_not_exist')}</label>
              <Combobox<string[]>
                mode="tags"
                size="sm"
                style={{ width: '100%' }}
                placeholder={t('cfg.payload_adv_add_path')}
                value={advDraft.notExist ?? []}
                onChange={(tags) => setAdvDraft({ ...advDraft, notExist: tags })}
              />
            </div>
          </div>
        )}
      </AppModal>
    </div>
  );
};

export default PayloadRulesEditor;
