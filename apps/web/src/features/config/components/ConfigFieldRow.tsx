import React from 'react';
import { flushSync } from 'react-dom';
import { MatchText } from '../../../shared/components/common/MatchText';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { UndoOutlined } from '../../../shared/components/icons';
import { useT } from '../../../shared/i18n';
import type { MessageKey } from '../../../shared/i18n/catalog';
import type { ConfigFieldDefinition } from '../../../shared/types/configSchema';
import { ConfigFieldControl, type ConfigFieldActions, type ConfigFieldDrafts } from './ConfigFieldControl';
import {
  configControlWidth,
  describeConfigValue,
  fieldControlId,
  fieldRowId,
  isSameConfigValue,
  isStackedField,
} from './configFields';
import { focusFieldControl, focusGroup } from './fieldFocus';
import { formatConfigScalarIssue, type ConfigScalarIssue } from './goDuration';

export interface ConfigFieldRowProps extends ConfigFieldDrafts {
  field: ConfigFieldDefinition;
  value: unknown;
  storedValue: unknown;
  isChanged: boolean;
  scalarIssue?: ConfigScalarIssue;
  isDisabled?: boolean;
  /** A save is on its way: what it carries can no longer be taken back by an undo. */
  isSaving?: boolean;
  /** The search in force, whose words are marked in the name. */
  query: string;
  actions: ConfigFieldActions;
}

/** What a value in force puts at risk, said in the row for as long as it is chosen. */
function warningKey(field: ConfigFieldDefinition, value: unknown): MessageKey | undefined {
  if (field.id === 'kvStoreSyncMode' && value === 'periodic') return 'cfg.f_kv_store_sync_mode_periodic_warn';
  if (field.id === 'codexVideo' && value === true) return 'cfg.f_codex_video_warn';
  if (field.id === 'pprofEnable' && value === true) return 'cfg.f_pprof_enable_warn';
  return undefined;
}

/**
 * One CPA setting. An unsaved edit is marked on the setting itself, with the undo that puts back
 * what CPA stores, so a wrong turn costs one press rather than the whole draft.
 *
 * The panel redraws on every keystroke, and a section holds dozens of these; the memo keeps the
 * cost of typing to the row being typed in.
 */
export const ConfigFieldRow = React.memo(function ConfigFieldRow({
  field,
  value,
  storedValue,
  isChanged,
  scalarIssue,
  isDisabled = false,
  isSaving = false,
  query,
  actions,
  ...drafts
}: ConfigFieldRowProps) {
  const t = useT();
  const label = t(field.labelKey);
  const explanation = field.descKey ? t(field.descKey) : '';
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  // A search that found the setting by its explanation shows that explanation, so the match
  // explains itself.
  const isExplained = words.length > 0 && explanation !== ''
    && words.some((word) => explanation.toLowerCase().includes(word) && !label.toLowerCase().includes(word));
  const warnKey = warningKey(field, value);
  const issueText = scalarIssue ? formatConfigScalarIssue(scalarIssue, t) : '';

  const noteIds = {
    explanation: isExplained ? `match-${field.id}` : undefined,
    warning: warnKey ? `desc-${field.id}` : undefined,
    issue: issueText ? `err-${field.id}` : undefined,
  };
  const describedBy = Object.values(noteIds).filter(Boolean).join(' ') || undefined;
  const hasNotes = describedBy !== undefined;

  return (
    <SettingRow
      id={fieldRowId(field.id)}
      controlId={fieldControlId(field.id)}
      label={query ? <MatchText text={label} query={query} /> : label}
      hint={explanation && !isExplained ? explanation : undefined}
      hintLabel={t('common.action_on', { action: t('common.info_hint'), target: label })}
      adornment={isChanged && (
        <span className="setting-change">
          <span className="config-change-dot" role="img" aria-label={t('cfg.source_dirty')} />
          <ToolButton
            size="sm"
            variant="ghost"
            icon={<UndoOutlined />}
            label={t('common.action_on', { action: t('cfg.revert'), target: label })}
            tooltip={t('cfg.revert_to', { value: describeConfigValue(field, storedValue, t) })}
            disabled={isSaving}
            onClick={(event) => {
              const group = event.currentTarget.closest<HTMLElement>('.settings-section');
              // The restored value is drawn before the caret arrives: a number box takes up the text
              // it shows on focus and writes it back on leaving, which would redo the edit.
              flushSync(() => actions.revert(field));
              // The button leaves with the edit it undoes; the caret goes to the setting it undid, or
              // to its group where that setting rests or folded away.
              if (!focusFieldControl(field.id) && group) focusGroup(group);
            }}
            data-testid={`cfg-revert-${field.id}`}
          />
        </span>
      )}
      description={hasNotes && (
        <>
          {isExplained && <span id={noteIds.explanation} className="setting-note">{explanation}</span>}
          {warnKey && <span id={noteIds.warning} className="setting-note is-warn" role="status">{t(warnKey)}</span>}
          {issueText && <span id={noteIds.issue} className="setting-note is-error" role="alert">{issueText}</span>}
        </>
      )}
      controlWidth={configControlWidth(field)}
      isStacked={isStackedField(field)}
      control={(
        <ConfigFieldControl
          {...drafts}
          field={field}
          value={value}
          storedValue={storedValue}
          scalarIssue={scalarIssue}
          isDisabled={isDisabled || field.isReadOnly === true}
          describedBy={describedBy}
          actions={actions}
        />
      )}
    />
  );
}, (previous, next) => {
  const keys = new Set([...Object.keys(previous), ...Object.keys(next)]) as Set<keyof ConfigFieldRowProps>;
  for (const key of keys) {
    // Lists and maps are read afresh out of the document each time, so they are compared by content.
    const isSame = key === 'value' || key === 'storedValue'
      ? isSameConfigValue(previous[key], next[key])
      : Object.is(previous[key], next[key]);
    if (!isSame) return false;
  }
  return true;
});
