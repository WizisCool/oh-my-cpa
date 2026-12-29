import React from 'react';
import type { Document } from 'yaml';
import { Button } from '@/shared/components/ui/button';
import { Fold } from '../../../shared/components/common/Fold';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { SettingsGroup } from '../../../shared/components/common/SettingsGroup';
import { RightOutlined } from '../../../shared/components/icons';
import { useT } from '../../../shared/i18n';
import {
  CONFIG_SECTIONS,
  type ConfigFieldDefinition,
  type ConfigGroupDefinition,
} from '../../../shared/types/configSchema';
import { ConfigFieldRow } from './ConfigFieldRow';
import { configField, groupAnchorId } from './configFields';
import { getFieldSemanticValue } from './configDirty';
import { GoogleUltraPresetSelect } from './GoogleUltraPresetSelect';
import { GOOGLE_ULTRA_FIELD_IDS } from './googleUltraPresets';
import { PayloadRulesEditor } from './PayloadRulesEditor';
import type { useConfigDraft } from './useConfigDraft';

export interface ConfigGroupPanelProps {
  group: ConfigGroupDefinition;
  draft: ReturnType<typeof useConfigDraft>;
  /** The settings a search left of the group; absent, the group is shown whole. */
  visibleFieldIds?: string[];
  /** The only group of its section, whose heading then names it already. */
  isOnlyGroup?: boolean;
  /** The search in force. Its results cross sections, so each group then says where it lives. */
  query?: string;
  /** Opens the group in its own section, out of the search. */
  onOpenGroup?: (group: ConfigGroupDefinition) => void;
  onManageApiKeys: () => void;
}

/**
 * One group of CPA settings. Every kind of value is a row of the same grammar, in the order the
 * schema lists them; what differs between groups is only what surrounds the rows.
 */
export function ConfigGroupPanel({ group, draft, visibleFieldIds, isOnlyGroup = false, query = '', onOpenGroup, onManageApiKeys }: ConfigGroupPanelProps) {
  const t = useT();
  const fields = group.fieldIds
    .filter((id) => !visibleFieldIds || visibleFieldIds.includes(id))
    .map(configField)
    .filter((field): field is ConfigFieldDefinition => field !== undefined);
  if (fields.length === 0) return null;

  const section = CONFIG_SECTIONS.find((entry) => entry.id === group.sectionId);
  const origin = query && onOpenGroup && section ? (
    <Button size="sm" variant="link" onClick={() => onOpenGroup(group)} icon={<RightOutlined className="rtl-mirror" />} iconPlacement="end">
      {t(section.labelKey)}
    </Button>
  ) : undefined;
  const caption = {
    title: isOnlyGroup ? undefined : t(group.labelKey),
    hint: group.descKey ? t(group.descKey) : undefined,
  };

  if (group.variant === 'payload-builder') {
    // Its rule categories draw the group's enclosure themselves, without its clip, which would cut
    // the focus rings of what opens inside.
    return (
      <div id={groupAnchorId(group.id)} className="payload-builder-group">
        {caption.title && <SectionHeading className="settings-section-head" title={caption.title} extra={origin} />}
        <PayloadRulesEditor
          doc={draft.docRef.current}
          liveDocRef={draft.docRef}
          onDocChange={draft.syncDocChanges}
          onValidationChange={draft.updatePayloadIssues}
          onPendingChange={draft.updateHasPendingPayloadEdits}
          unresolvedPending={draft.unresolvedReplacePending}
          onUnresolvedPendingChange={draft.updateUnresolvedReplacePending}
          onMountChange={draft.setPayloadEditorMounted}
          flushPendingRef={draft.flushPendingPayloadRef}
          clearPendingRef={draft.clearPendingPayloadRef}
          savedInactiveTargetsRef={draft.savedReplaceInactiveTargetsRef}
          resetVersion={draft.payloadResetVersion}
          validateTrigger={draft.validateTrigger}
        />
      </div>
    );
  }

  const row = (field: ConfigFieldDefinition, isDisabled = false) => (
    <ConfigFieldRow
      key={field.id}
      field={field}
      value={draft.getFieldValue(field)}
      storedValue={getFieldSemanticValue(draft.serverDocRef.current, field)}
      isChanged={draft.changedFieldIds.has(field.id)}
      scalarIssue={draft.scalarFieldIssues[field.id]}
      isDisabled={isDisabled}
      isSaving={draft.saveMutation.isPending}
      query={query}
      actions={draft.fieldActions}
      numberDraft={draft.numberDrafts[field.id]}
      stringMapDraft={draft.stringMapDrafts[field.id]}
      patternRulesDraft={draft.patternRulesDrafts[field.id]}
      serverIdDraft={draft.serverIdDrafts[field.id]}
      serverIdIssue={draft.serverIdIssues[field.id]}
    />
  );

  let rows: React.ReactNode;
  if (group.variant === 'managed-elsewhere') {
    // One editor per field: this group states what is configured and leads to the page that owns it.
    // It answers a search too, so looking for the field finds where it went instead of nothing.
    rows = (
      <SettingRow
        label={t('cfg.api_keys_count', { n: configuredKeyCount(draft.docRef.current, fields[0]) })}
        controlWidth="fit"
        control={<Button onClick={onManageApiKeys}>{t('cfg.api_keys_manage')}</Button>}
      />
    );
  } else if (group.variant === 'switched' && !visibleFieldIds) {
    const [master, ...dependents] = fields;
    const isOn = Boolean(draft.getFieldValue(master));
    // What still waits on the operator is never folded away with the switch.
    const isPending = dependents.some((field) => draft.changedFieldIds.has(field.id) || draft.scalarFieldIssues[field.id]);
    rows = (
      <>
        {row(master)}
        <Fold isOpen={isOn || isPending} className="settings-fold">{dependents.map((field) => row(field, !isOn))}</Fold>
      </>
    );
  } else {
    rows = fields.map((field) => row(field));
  }

  const hasPreset = group.id === 'grp_google_ultra' && GOOGLE_ULTRA_FIELD_IDS.every((id) => fields.some((field) => field.id === id));
  return (
    <SettingsGroup
      id={groupAnchorId(group.id)}
      {...caption}
      extra={hasPreset || origin ? (
        <>
          {hasPreset && <GoogleUltraPresetSelect draft={draft} />}
          {origin}
        </>
      ) : undefined}
    >
      {rows}
    </SettingsGroup>
  );
}

function configuredKeyCount(doc: Document | null, field: ConfigFieldDefinition): number {
  const value = getFieldSemanticValue(doc, field);
  if (Array.isArray(value)) return value.length;
  return typeof value === 'string' && value ? 1 : 0;
}
