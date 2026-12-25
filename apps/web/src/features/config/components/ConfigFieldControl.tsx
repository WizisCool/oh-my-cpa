import { Combobox } from '@/shared/components/ui/combobox';
import { Input } from '@/shared/components/ui/input';
import { Select } from '@/shared/components/ui/select';
import { Textarea } from '@/shared/components/ui/textarea';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { SearchSelect } from '../../../shared/components/common/SearchSelect';
import { Switch } from '../../../shared/components/common/Switch';
import { useT } from '../../../shared/i18n';
import type { ConfigFieldDefinition } from '../../../shared/types/configSchema';
import { fieldControlId } from './configFields';
import { CONFIG_UNCHANGED_SENTINEL } from './configRedaction';
import { parseStrictFiniteNumber, trimGoSpace, type ConfigScalarIssue } from './goDuration';
import { IceServersEditor } from './IceServersEditor';
import { PatternRulesEditor, type PatternRulesDraftState, type PatternRulesValidationIssue } from './PatternRulesEditor';
import { SecretConfigField } from './SecretConfigField';
import { ServerIdField, type ServerIdDraftState, type ServerIdValidationIssue } from './ServerIdField';
import { StringMapEditor, type StringMapDraftState, type StringMapValidationIssue } from './StringMapEditor';

/** What a control writes back. The object keeps its identity while the panel is mounted. */
export interface ConfigFieldActions {
  update: (field: ConfigFieldDefinition, value: unknown) => void;
  revert: (field: ConfigFieldDefinition) => void;
  setNumberDraft: (fieldId: string, raw: string | null) => void;
  setStringMapDraft: (fieldId: string, state: StringMapDraftState | null) => void;
  setStringMapIssue: (fieldId: string, issue: StringMapValidationIssue | null) => void;
  setPatternRulesDraft: (fieldId: string, state: PatternRulesDraftState | null) => void;
  setPatternRulesIssue: (fieldId: string, issue: PatternRulesValidationIssue | null) => void;
  setServerIdDraft: (fieldId: string, state: ServerIdDraftState | null) => void;
  setServerIdIssue: (fieldId: string, issue: ServerIdValidationIssue | null) => void;
}

/** Text the operator has typed that is not a value yet, for the controls that hold one. */
export interface ConfigFieldDrafts {
  numberDraft?: string;
  stringMapDraft?: StringMapDraftState;
  patternRulesDraft?: PatternRulesDraftState;
  serverIdDraft?: ServerIdDraftState;
  serverIdIssue?: ServerIdValidationIssue;
}

export interface ConfigFieldControlProps extends ConfigFieldDrafts {
  field: ConfigFieldDefinition;
  value: unknown;
  /** What CPA stores, which a trimmed duration must not be mistaken for an edit of. */
  storedValue: unknown;
  scalarIssue?: ConfigScalarIssue;
  isDisabled: boolean;
  describedBy?: string;
  actions: ConfigFieldActions;
}

const TRIMMED_DURATIONS: ReadonlySet<string> = new Set([
  'whole_second_duration',
  'trimmed_positive_duration',
  'min_100ms_duration',
]);

function numberBoxValue(field: ConfigFieldDefinition, value: unknown): number | string | null {
  if (!field.allowEmpty) return typeof value === 'number' ? value : Number(value) || 0;
  if (value === undefined || value === null || value === '') return null;
  if (typeof value === 'number') return Number.isFinite(value) ? value : String(value);
  return String(value);
}

/** The one control a setting is edited with, chosen by its type. */
export function ConfigFieldControl(props: ConfigFieldControlProps) {
  const control = <ConfigFieldControlContent {...props} />;
  return props.field.dir == null ? control : <div className="w-full" dir={props.field.dir}>{control}</div>;
}

function ConfigFieldControlContent({
  field,
  value,
  storedValue,
  scalarIssue,
  isDisabled,
  describedBy,
  actions,
  numberDraft,
  stringMapDraft,
  patternRulesDraft,
  serverIdDraft,
  serverIdIssue,
}: ConfigFieldControlProps) {
  const t = useT();
  const id = fieldControlId(field.id);
  const placeholder = field.placeholderKey ? t(field.placeholderKey) : field.placeholder ?? '';
  const invalid = scalarIssue ? { 'aria-invalid': true, status: 'error' as const } : {};

  switch (field.type) {
    case 'switch':
      return (
        <Switch
          id={id}
          aria-describedby={describedBy}
          checked={Boolean(value)}
          disabled={isDisabled}
          onChange={(checked) => actions.update(field, checked)}
        />
      );

    case 'string':
      return (
        <Input
          {...invalid}
          id={id}
          aria-describedby={describedBy}
          dir={field.dir ?? undefined}
          className="config-mono-input"
          allowClear
          disabled={isDisabled}
          spellCheck={field.stringValidation ? false : undefined}
          autoComplete={field.stringValidation ? 'off' : undefined}
          placeholder={placeholder}
          value={String(value ?? '')}
          onChange={(event) => actions.update(field, event.target.value)}
          onBlur={field.stringValidation && TRIMMED_DURATIONS.has(field.stringValidation)
            ? (event) => {
              const trimmed = trimGoSpace(event.target.value);
              if (trimmed !== event.target.value && event.target.value !== storedValue) actions.update(field, trimmed);
            }
            : undefined}
        />
      );

    case 'number': {
      const isValidated = Boolean(field.numberValidation);
      const isStatusCode = field.numberValidation === 'cooldown_status_code';
      return (
        <NumberInput<number | string>
          {...invalid}
          id={id}
          aria-describedby={describedBy}
          min={field.allowEmpty ? field.min : (field.min ?? 0)}
          max={field.max}
          step={field.step}
          precision={field.precision}
          controls={!isStatusCode}
          keyboard={!isStatusCode}
          stringMode={isValidated}
          suffix={field.unitKey ? t(field.unitKey) : undefined}
          placeholder={placeholder}
          disabled={isDisabled}
          value={isValidated && numberDraft !== undefined ? numberDraft : numberBoxValue(field, value)}
          // A cleared box arrives as null. With `allowEmpty` it removes an omitted/optional
          // setting instead of coercing to 0; ordinary integer fields keep defaulting via configDirty.
          // Unparsed decimal fragments stay in the number drafts so blur and Ctrl+S validate them.
          onChange={(next) => {
            if (!isValidated || next === null || typeof next === 'number') {
              if (isValidated) actions.setNumberDraft(field.id, null);
              actions.update(field, next);
              return;
            }
            const parsed = next === '' ? null : parseStrictFiniteNumber(next);
            if (next !== '' && parsed === null) {
              actions.setNumberDraft(field.id, next);
              return;
            }
            actions.setNumberDraft(field.id, null);
            actions.update(field, parsed);
          }}
        />
      );
    }

    case 'select': {
      const options = field.options ?? [];
      // An option's YAML value can be a boolean while the picker's keys are strings, so the
      // current value is matched by its string form and written back as the option's own value.
      const current = String(value ?? field.defaultValue ?? '');
      const selected = options.find((option) => String(option.yamlValue ?? option.value) === current);
      const props = {
        id,
        'aria-describedby': describedBy,
        status: scalarIssue ? ('error' as const) : undefined,
        disabled: isDisabled,
        value: selected?.value ?? current,
        options: options.map((option) => ({ value: option.value, label: option.labelKey ? t(option.labelKey) : option.value })),
        onChange: (key: string) => {
          const option = options.find((entry) => entry.value === key);
          actions.update(field, option ? (option.yamlValue ?? option.value) : key);
        },
      };
      return field.isSearchable
        ? <SearchSelect<string> {...props} label={t(field.labelKey)} showSearch />
        : <Select {...props} aria-invalid={scalarIssue !== undefined || undefined} />;
    }

    case 'string_list':
      // A list of plain words or addresses, one tag each. A comma separates tags; a space does
      // not, because a sensitive word may contain one. The dropdown is pinned shut because a
      // free-form list has nothing to pick from, so the control draws no arrow: an arrow over a
      // list that never opens promises an interaction the field does not have.
      return (
        <Combobox<string[]>
          id={id}
          aria-describedby={describedBy}
          mode="tags"
          tokenSeparators={[',']}
          open={false}
          suffixIcon={null}
          disabled={isDisabled}
          placeholder={placeholder}
          value={Array.isArray(value) ? value.map(String) : []}
          onChange={(next: string[]) => actions.update(field, next.map((item) => item.trim()).filter(Boolean))}
        />
      );

    case 'secret':
      return (
        <SecretConfigField
          field={field}
          value={value}
          hasStoredSecret={storedValue === CONFIG_UNCHANGED_SENTINEL}
          disabled={isDisabled}
          ariaDescribedBy={describedBy}
          t={t}
          onChange={actions.update}
        />
      );

    case 'server_id':
      return (
        <ServerIdField
          field={field}
          value={value}
          disabled={isDisabled}
          ariaDescribedBy={describedBy}
          draftState={serverIdDraft}
          issue={serverIdIssue}
          onDraftStateChange={actions.setServerIdDraft}
          onValidationChange={actions.setServerIdIssue}
          t={t}
          onChange={actions.update}
        />
      );

    case 'string_map':
      return (
        <StringMapEditor
          field={field}
          value={value}
          disabled={isDisabled}
          ariaDescribedBy={describedBy}
          draftState={stringMapDraft}
          onDraftStateChange={actions.setStringMapDraft}
          onValidationChange={actions.setStringMapIssue}
          t={t}
          onChange={actions.update}
        />
      );

    case 'pattern_rules':
      return (
        <PatternRulesEditor
          field={field}
          value={value}
          disabled={isDisabled}
          ariaDescribedBy={describedBy}
          draftState={patternRulesDraft}
          onDraftStateChange={actions.setPatternRulesDraft}
          onValidationChange={actions.setPatternRulesIssue}
          t={t}
          onChange={actions.update}
        />
      );

    case 'ice_servers':
      return (
        <IceServersEditor field={field} value={value} disabled={isDisabled} ariaDescribedBy={describedBy} t={t} onChange={actions.update} />
      );

    case 'json_editor':
      return (
        <Textarea
          id={id}
          aria-describedby={describedBy}
          rows={2}
          className="config-mono-textarea"
          placeholder="{}"
          disabled={isDisabled}
          value={typeof value === 'object' && value !== null ? JSON.stringify(value, null, 2) : String(value ?? '')}
          onChange={(event) => {
            const text = event.target.value;
            try {
              actions.update(field, JSON.parse(text));
            } catch {
              actions.update(field, text);
            }
          }}
        />
      );

    case 'textarea':
      return (
        <Textarea
          id={id}
          aria-describedby={describedBy}
          rows={3}
          className="config-mono-textarea"
          disabled={isDisabled}
          placeholder={placeholder}
          value={String(value ?? '')}
          onChange={(event) => actions.update(field, event.target.value)}
        />
      );

    default:
      return null;
  }
}
