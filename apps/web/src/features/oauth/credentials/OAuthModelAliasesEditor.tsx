import React from 'react';
import { AutoComplete, type AutoCompleteOption } from '@/shared/components/ui/autocomplete';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import { Fold } from '@/shared/components/common/Fold';
import { InfoHint } from '@/shared/components/common/InfoHint';
import { ReorderHandle, RowReorder, useReorderRow } from '@/shared/components/common/RowReorder';
import { Switch } from '@/shared/components/common/Switch';
import { ToolButton } from '@/shared/components/common/ToolButton';
import { ArrowRightOutlined, DeleteOutlined, PlusOutlined } from '@/shared/components/icons';
import { useT } from '@/shared/i18n';
import { applyKeyOrder, moveKey, type DropSide } from '@/shared/types/displayOrder';
import type { ManagementOAuthProviderModel } from '@/shared/types/managementOAuthModelAlias';
import { VertexModelOpenAPI } from './VertexModelOpenAPI';
import {
  emptyOAuthModelAliasDraft,
  type ManagementOAuthModelAliasDraft,
} from './oauthModelAliasLogic';
import { matchesExcludedModelRule } from './oauthExcludedModelLogic';
import styles from './OAuthModelRulesDrawer.module.css';

interface OAuthModelAliasesEditorProps {
  isVertex?: boolean;
  limit: number;
  catalog: ManagementOAuthProviderModel[];
  excludedRules?: string[];
  aliases: ManagementOAuthModelAliasDraft[];
  isDisabled?: boolean;
  onChange: (aliases: ManagementOAuthModelAliasDraft[]) => void;
}

const AliasRow: React.FC<{
  entry: ManagementOAuthModelAliasDraft;
  position: number;
  modelOptions: AutoCompleteOption[];
  excludingRule?: string;
  isVertex?: boolean;
  isDisabled?: boolean;
  onPatch: (rowKey: string, change: Partial<ManagementOAuthModelAliasDraft>) => void;
  onRemove: (rowKey: string) => void;
}> = ({ entry, position, modelOptions, excludingRule, isVertex, isDisabled = false, onPatch, onRemove }) => {
  const t = useT();
  const { row, handle } = useReorderRow(entry.rowKey);
  const id = React.useId();
  const [isExpanded, setIsExpanded] = React.useState(Boolean(entry.display_name || entry.force_mapping || entry.openapi != null));
  return (
    <li {...row} className={styles.alias} data-alias-row={entry.rowKey}>
      <ReorderHandle {...handle} name={entry.alias || entry.name || `${position + 1}`} variant="inline" />
      <div className={styles['alias-body']}>
        <div className={styles['alias-names']}>
          <AutoComplete
            data-alias-field="name"
            options={modelOptions}
            value={entry.name}
            disabled={isDisabled}
            placeholder={t('af.alias_col_name')}
            aria-label={`${t('af.alias_col_name')} ${position + 1}`}
            onChange={(name) => onPatch(entry.rowKey, { name })}
          />
          <ArrowRightOutlined className={`rtl-mirror ${styles['alias-arrow']}`} aria-hidden />
          <Input
            data-alias-field="alias"
            autoCapitalize="off"
            autoComplete="off"
            spellCheck={false}
            value={entry.alias}
            disabled={isDisabled}
            placeholder={t('af.alias_col_alias')}
            aria-label={`${t('af.alias_col_alias')} ${position + 1}`}
            onChange={(event) => onPatch(entry.rowKey, { alias: event.target.value })}
          />
          <div className={styles['alias-tools']}>
            <div className={styles['alias-flag']}>
              <label htmlFor={`${id}-fork`}>{t('af.alias_col_fork')}</label>
              <InfoHint target={t('af.alias_col_fork')} content={t('af.alias_fork_hint')} />
              <Switch
                id={`${id}-fork`}
                size="small"
                checked={Boolean(entry.fork)}
                disabled={isDisabled}
                onChange={(fork) => onPatch(entry.rowKey, { fork })}
              />
            </div>
            <ToolButton
              variant="ghost"
              size="sm"
              icon={<DropdownCaret />}
              label={t('af.alias_options', { n: position + 1 })}
              aria-expanded={isExpanded}
              aria-controls={isExpanded ? id : undefined}
              onClick={() => setIsExpanded(!isExpanded)}
            />
            <ToolButton
              variant="ghost"
              size="sm"
              danger
              disabled={isDisabled}
              icon={<DeleteOutlined />}
              label={t('af.alias_remove', { n: position + 1 })}
              onClick={() => onRemove(entry.rowKey)}
            />
          </div>
        </div>
        {excludingRule && (
          <p className={styles['field-warning']} data-testid="oauth-model-alias-excluded-source">
            {t('af.alias_source_excluded', { rule: excludingRule })}
          </p>
        )}
        <Fold isOpen={isExpanded} id={id} className={styles['alias-details']}>
          <Input
            data-alias-field="display_name"
            value={entry.display_name ?? ''}
            disabled={isDisabled}
            placeholder={t('af.alias_col_display')}
            aria-label={`${t('af.alias_col_display')} ${position + 1}`}
            onChange={(event) => onPatch(entry.rowKey, { display_name: event.target.value })}
          />
          <div className={styles['alias-flag']}>
            <label htmlFor={`${id}-force`}>{t('af.alias_col_force')}</label>
            <InfoHint target={t('af.alias_col_force')} content={t('pro.model_force_mapping_desc')} />
            <Switch
              id={`${id}-force`}
              size="small"
              checked={Boolean(entry.force_mapping)}
              disabled={isDisabled}
              onChange={(force_mapping) => onPatch(entry.rowKey, { force_mapping })}
            />
          </div>
          {isVertex && (
            <div className={styles['alias-openapi']}>
              <span>{t('vertex.openapi_model')}</span>
              <InfoHint content={t('vertex.openapi_precedence')} target={t('vertex.openapi_model')} />
              <VertexModelOpenAPI value={entry.openapi} disabled={isDisabled} label={`${t('vertex.openapi_model')} ${position + 1}`}
                onChange={(openapi) => onPatch(entry.rowKey, { openapi })} />
            </div>
          )}
        </Fold>
      </div>
    </li>
  );
};

export function OAuthModelAliasesEditor({
  aliases, onChange, isVertex, isDisabled = false, catalog, excludedRules, limit,
}: OAuthModelAliasesEditorProps) {
  const t = useT();
  const editorId = React.useId();
  const nextRowRef = React.useRef(0);
  const modelOptions = React.useMemo(() => catalog.map((model) => ({
    value: model.id,
    label: model.display_name && model.display_name !== model.id
      ? `${model.id} (${model.display_name})`
      : model.id,
  })), [catalog]);

  const patchAlias = (rowKey: string, change: Partial<ManagementOAuthModelAliasDraft>) => {
    if (isDisabled) return;
    onChange(aliases.map((entry) => (entry.rowKey === rowKey ? { ...entry, ...change } : entry)));
  };

  const removeAlias = (rowKey: string) => {
    if (!isDisabled) onChange(aliases.filter((entry) => entry.rowKey !== rowKey));
  };

  const aliasKeys = React.useMemo(() => aliases.map((entry) => entry.rowKey), [aliases]);
  const moveAlias = (key: string, target: string, side: DropSide) => {
    if (isDisabled) return;
    const nextKeys = moveKey(aliasKeys, key, target, side);
    if (nextKeys !== aliasKeys) {
      onChange(applyKeyOrder(aliases, (entry) => entry.rowKey, nextKeys));
    }
  };
  const stepAlias = (key: string, direction: -1 | 1) => {
    const index = aliasKeys.indexOf(key);
    const neighbour = aliasKeys[index + direction];
    if (index >= 0 && neighbour !== undefined) {
      moveAlias(key, neighbour, direction < 0 ? 'before' : 'after');
    }
  };

  return (
    <>
      {aliases.length > 0 && (
        <RowReorder items={aliasKeys} isEnabled={!isDisabled && aliases.length > 1} onMove={moveAlias} onStep={stepAlias}>
          <ul className={styles['alias-list']} data-testid="credential-model-aliases-list">
            {aliases.map((entry, position) => (
              <AliasRow
                key={entry.rowKey}
                entry={entry}
                position={position}
                modelOptions={modelOptions}
                excludingRule={excludedRules?.find((rule) => matchesExcludedModelRule(rule, entry.name))}
                isVertex={isVertex}
                isDisabled={isDisabled}
                onPatch={patchAlias}
                onRemove={removeAlias}
              />
            ))}
          </ul>
        </RowReorder>
      )}
      <Button
        block
        variant="dashed"
        icon={<PlusOutlined />}
        disabled={isDisabled || aliases.length >= limit}
        onClick={() => {
          if (isDisabled) return;
          nextRowRef.current += 1;
          onChange([...aliases, emptyOAuthModelAliasDraft(`${editorId}-${nextRowRef.current}`)]);
        }}
      >
        {t('af.alias_add_mapping')}
      </Button>
    </>
  );
}
