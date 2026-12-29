import type { Document } from 'yaml';

import type { useT } from '../../../shared/i18n';
import {
  ALL_CONFIG_FIELDS,
  CONFIG_GROUPS,
  type ConfigFieldDefinition,
  type ConfigGroupDefinition,
  type ConfigSectionId,
} from '../../../shared/types/configSchema';
import { areValuesSemanticallyEqual, getFieldSemanticValue } from './configDirty';
import { REDACTED_MASK, isProxyUrlPath, isSensitivePath, redactProxyUrl } from './configRedaction';

const FIELDS_BY_ID: ReadonlyMap<string, ConfigFieldDefinition> = new Map(
  ALL_CONFIG_FIELDS.map((field) => [field.id, field]),
);
const GROUP_BY_FIELD: ReadonlyMap<string, ConfigGroupDefinition> = new Map(
  CONFIG_GROUPS.flatMap((group) => group.fieldIds.map((id) => [id, group] as const)),
);

export function configField(id: string): ConfigFieldDefinition | undefined {
  return FIELDS_BY_ID.get(id);
}

export function configGroupOf(fieldId: string): ConfigGroupDefinition | undefined {
  return GROUP_BY_FIELD.get(fieldId);
}

/** The element a setting's label names and a jump to that setting focuses. */
export function fieldControlId(fieldId: string): string {
  return `cfg-${fieldId}`;
}

/** The row a jump to a setting scrolls to. */
export function fieldRowId(fieldId: string): string {
  return `cfg-row-${fieldId}`;
}

/** The element id of a group, which the section outline scrolls to. */
export function groupAnchorId(groupId: string): string {
  return `cfg-group-${groupId}`;
}

/**
 * How much room a setting's control takes at the row's trailing edge. It follows from what the
 * value is, so a duration never sits in a box made for a URL and every control of one kind ends and
 * begins at the same place down the page.
 */
export type ConfigControlWidth = 'fit' | 'short' | 'medium' | 'long';

/** A setting whose example is a Go duration, `0` being one, holds a duration, whether or not the console validates it. */
const GO_DURATION_EXAMPLE = /^(?:0|(?:\d+(?:\.\d+)?(?:ms|s|m|h))+)$/;

export function configControlWidth(field: ConfigFieldDefinition): ConfigControlWidth {
  switch (field.type) {
    case 'switch':
    case 'string_map':
    case 'pattern_rules':
    case 'ice_servers':
      return 'fit';
    case 'number':
      return 'short';
    case 'select':
      return 'medium';
    case 'string':
      return field.stringValidation?.endsWith('_duration') || GO_DURATION_EXAMPLE.test(field.placeholder ?? '') ? 'short' : 'long';
    default:
      return 'long';
  }
}

/** Free text is written at the row's full width: a line of it does not fit beside a label. */
export function isStackedField(field: ConfigFieldDefinition): boolean {
  return field.type === 'textarea' || field.type === 'json_editor';
}

export interface ConfigSearchGroup {
  group: ConfigGroupDefinition;
  matchedFieldIds: string[];
}

/**
 * The settings a search names, by group. A setting answers to its name, its explanation, its YAML
 * path and its keywords, in whatever order the words are typed.
 */
export function searchConfigFields(query: string, t: ReturnType<typeof useT>): ConfigSearchGroup[] {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  if (words.length === 0) return [];
  const results: ConfigSearchGroup[] = [];
  for (const group of CONFIG_GROUPS) {
    const matchedFieldIds = group.fieldIds.filter((id) => {
      const field = FIELDS_BY_ID.get(id);
      if (!field) return false;
      const text = [
        t(field.labelKey),
        field.descKey ? t(field.descKey) : '',
        field.yamlPath.join('.'),
        ...(field.keywords ?? []),
      ].join('\n').toLowerCase();
      return words.every((word) => text.includes(word));
    });
    if (matchedFieldIds.length > 0) results.push({ group, matchedFieldIds });
  }
  return results;
}

/** One setting whose draft differs from what CPA stores. */
export interface ConfigFieldChange {
  field: ConfigFieldDefinition;
  sectionId: ConfigSectionId;
  /** False while the edit is still incomplete or invalid, so the draft holds no value for it yet. */
  isSettled: boolean;
  before: unknown;
  after: unknown;
}

/**
 * The edits a save would send, in the order the panel shows the settings. `unsettledIds` are
 * settings whose typed text has not become a value; they are changes too, since saving stops on them.
 */
export function configFieldChanges(
  draft: Document | null,
  stored: Document | null,
  unsettledIds: ReadonlySet<string>,
): ConfigFieldChange[] {
  const changes: ConfigFieldChange[] = [];
  for (const field of ALL_CONFIG_FIELDS) {
    const before = getFieldSemanticValue(stored, field);
    const after = getFieldSemanticValue(draft, field);
    const isUnsettled = unsettledIds.has(field.id);
    if (!isUnsettled && areValuesSemanticallyEqual(after, before)) continue;
    changes.push({ field, sectionId: field.sectionId, isSettled: !isUnsettled, before, after });
  }
  return changes;
}

/**
 * A setting's value in a few words, for the list of changes and the note on what an undo restores.
 * What the save dialog masks is masked here by the same rules, decided by the setting's path: a
 * token or a proxy's password is as secret in a list as in a diff, whatever control edits it.
 */
export function describeConfigValue(field: ConfigFieldDefinition, value: unknown, t: ReturnType<typeof useT>): string {
  if (field.type === 'switch') return value === true || value === 'true' ? t('cfg.value_on') : t('cfg.value_off');
  if (value === undefined || value === null || value === '') return t('cfg.value_unset');
  if (field.type === 'secret' || isSensitivePath(field.yamlPath)) return REDACTED_MASK;
  if (typeof value === 'string' && isProxyUrlPath(field.yamlPath)) return redactProxyUrl(value, REDACTED_MASK);
  if (field.type === 'select') {
    const option = field.options?.find((entry) => String(entry.yamlValue ?? entry.value) === String(value));
    return option?.labelKey ? t(option.labelKey) : String(value);
  }
  if (Array.isArray(value)) {
    if (value.length === 0) return t('cfg.value_unset');
    return field.type === 'string_list' ? value.map(String).join(', ') : t('cfg.value_entries', { n: value.length });
  }
  if (typeof value === 'object') {
    const count = Object.keys(value).length;
    return count === 0 ? t('cfg.value_unset') : t('cfg.value_entries', { n: count });
  }
  return field.unitKey ? `${String(value)} ${t(field.unitKey)}` : String(value);
}

/** Whether two reads of a setting are the same value, so a row that did not change is not redrawn. */
export function isSameConfigValue(left: unknown, right: unknown): boolean {
  if (Object.is(left, right)) return true;
  if (typeof left !== 'object' || typeof right !== 'object' || left === null || right === null) return false;
  return JSON.stringify(left) === JSON.stringify(right);
}
