import { Select } from '@/shared/components/ui/select';
import { Combobox } from '@/shared/components/ui/combobox';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { Textarea } from '@/shared/components/ui/textarea';
import { ClientMark } from '../../../shared/components/common/ClientMark';
import { InfoHint } from '../../../shared/components/common/InfoHint';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { SearchSelect } from '../../../shared/components/common/SearchSelect';
import { Switch } from '../../../shared/components/common/Switch';
import {
  ApiOutlined,
  CodeOutlined,
  ExperimentOutlined,
  GlobalOutlined,
  KeyOutlined,
  NodeIndexOutlined,
  ProfileOutlined,
} from '../../../shared/components/icons';
import { type Document } from 'yaml';

import { PayloadRulesEditor } from './PayloadRulesEditor';
import { IceServersEditor } from './IceServersEditor';
import { PatternRulesEditor } from './PatternRulesEditor';
import { CONFIG_UNCHANGED_SENTINEL, SecretConfigField } from './SecretConfigField';
import { ServerIdField } from './ServerIdField';
import { StringMapEditor } from './StringMapEditor';
import { getFieldSemanticValue } from './configDirty';
import { formatConfigScalarIssue, parseStrictFiniteNumber, trimGoSpace } from './goDuration';
import {
  GOOGLE_ULTRA_FIELD_IDS,
  GOOGLE_ULTRA_PRESETS,
  GOOGLE_ULTRA_PRESET_BY_ID,
  getGoogleUltraPreset,
  matchGoogleUltraPreset,
  type GoogleUltraPresetId,
} from './googleUltraPresets';

import type { useT } from '../../../shared/i18n';
import type { MessageKey } from '../../../shared/i18n/catalog';
import {
  ALL_CONFIG_FIELDS,
  type ConfigFieldDefinition,
  type ConfigGroupDefinition,
  type ConfigSectionId,
} from '../../../shared/types/configSchema';
import type { useConfigDraft } from './useConfigDraft';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import './config.css';


/**
 * Everything a configuration field or group panel reads and rewrites: the draft
 * plus the view state the panel itself is drawn from.
 */
export type ConfigSectionContext = ReturnType<typeof useConfigDraft> & {
  doc: Document | null;
  configuredKeyCount: number;
  navigate: (path: string) => void;
  searchQuery: string;
  searchMatchedGroups: { group: ConfigGroupDefinition; matchedFieldIds: string[] }[];
  t: ReturnType<typeof useT>;
};

/**
 * How one configuration field and one group of them is drawn.
 *
 * They take the draft and the view state as a context rather than closing over
 * them, because the panels compose each other: a group draws its fields through
 * the same control chooser the search results use.
 */

export function sectionIcon(view: ConfigSectionContext, id: ConfigSectionId) {
  const {

  } = view;

    switch (id) {
      case 'connectivity':
        return <KeyOutlined />;
      case 'network':
        return <GlobalOutlined />;
      case 'logging':
        return <ProfileOutlined />;
      case 'streaming':
        return <NodeIndexOutlined />;
      case 'providers':
        return <ApiOutlined />;
      case 'advanced':
        return <ExperimentOutlined />;
      case 'payload':
        return <CodeOutlined />;
    }

}

function activeFieldWarnKey(field: ConfigFieldDefinition, value: unknown): MessageKey | undefined {
  if (field.id === 'kvStoreSyncMode' && value === 'periodic') return 'cfg.f_kv_store_sync_mode_periodic_warn';
  if (field.id === 'codexVideo' && value === true) return 'cfg.f_codex_video_warn';
  return undefined;
}

function resolveFieldGuidance(view: ConfigSectionContext, field: ConfigFieldDefinition) {
  const labelText = view.t(field.labelKey);
  const descText = field.descKey ? view.t(field.descKey) : '';
  const warnKey = activeFieldWarnKey(field, view.getFieldValue(field));
  const query = view.searchQuery.trim().toLowerCase();
  const isSearchDescMatch = Boolean(
    query
    && descText
    && !labelText.toLowerCase().includes(query)
    && descText.toLowerCase().includes(query),
  );

  if (warnKey) {
    const warnId = `desc-${field.id}`;
    const inlineId = isSearchDescMatch ? `match-${field.id}` : undefined;
    return {
      labelText,
      hintText: isSearchDescMatch ? '' : descText,
      inlineText: isSearchDescMatch ? descText : '',
      inlineId,
      warnText: view.t(warnKey),
      warnId,
      describedBy: [inlineId, warnId].filter(Boolean).join(' ') || undefined,
    };
  }

  if (isSearchDescMatch) {
    const inlineId = `desc-${field.id}`;
    return {
      labelText,
      hintText: '',
      inlineText: descText,
      inlineId,
      warnText: '',
      warnId: undefined,
      describedBy: inlineId,
    };
  }

  return {
    labelText,
    hintText: descText,
    inlineText: '',
    inlineId: undefined,
    warnText: '',
    warnId: undefined,
    describedBy: undefined,
  };
}

export function renderFieldControl(
  view: ConfigSectionContext,
  field: ConfigFieldDefinition,
  disabled = false,
  ariaDescribedBy?: string,
) {
  const control = renderFieldControlContent(view, field, disabled, ariaDescribedBy);
  return field.dir == null ? control : <div className="w-full" dir={field.dir}>{control}</div>;
}

function renderFieldControlContent(
  view: ConfigSectionContext,
  field: ConfigFieldDefinition,
  disabled = false,
  ariaDescribedBy?: string,
) {
  disabled = disabled || field.isReadOnly === true;
  const {
    updateFieldInDoc,
    getFieldValue,
    t,
  } = view;

  const val = getFieldValue(field);

  if (field.type === 'switch') {
    return (
      <Switch
        id={`cfg-${field.id}`}
        aria-describedby={ariaDescribedBy}
        checked={Boolean(val)}
        disabled={disabled}
        onChange={(checked) => updateFieldInDoc(field, checked)}
      />
    );
  }

  if (field.type === 'string') {
    const scalarIssue = view.scalarFieldIssues[field.id];
    const errorId = scalarIssue ? `err-${field.id}` : undefined;
    const describedBy = [ariaDescribedBy, errorId].filter(Boolean).join(' ') || undefined;
    return (
      <Input
        id={`cfg-${field.id}`}
        aria-describedby={describedBy}
        aria-invalid={scalarIssue !== undefined || undefined}
        status={scalarIssue ? 'error' : undefined}
        className="config-mono-input"
        allowClear
        disabled={disabled}
        spellCheck={field.stringValidation ? false : undefined}
        autoComplete={field.stringValidation ? 'off' : undefined}
        placeholder={field.placeholderKey ? t(field.placeholderKey) : field.placeholder ?? ''}
        value={String(val ?? '')}
        onChange={(e) => updateFieldInDoc(field, e.target.value)}
        onBlur={
          field.stringValidation === 'whole_second_duration'
          || field.stringValidation === 'trimmed_positive_duration'
          || field.stringValidation === 'min_100ms_duration'
            ? (e) => {
                const trimmed = trimGoSpace(e.target.value);
                const baseline = getFieldSemanticValue(view.serverDocRef.current, field);
                if (trimmed !== e.target.value && e.target.value !== baseline) {
                  updateFieldInDoc(field, trimmed);
                }
              }
            : undefined
        }
      />
    );
  }

  if (field.type === 'secret') {
    const hasStoredSecret =
      getFieldSemanticValue(view.serverDocRef.current, field) === CONFIG_UNCHANGED_SENTINEL;
    return (
      <SecretConfigField
        field={field}
        value={val}
        hasStoredSecret={hasStoredSecret}
        disabled={disabled}
        ariaDescribedBy={ariaDescribedBy}
        t={t}
        onChange={(target, next) => updateFieldInDoc(target, next)}
      />
    );
  }

  if (field.type === 'server_id') {
    return (
      <ServerIdField
        field={field}
        value={val}
        disabled={disabled}
        ariaDescribedBy={ariaDescribedBy}
        draftState={view.serverIdDrafts[field.id]}
        issue={view.serverIdIssues[field.id]}
        onDraftStateChange={view.setServerIdDraft}
        onValidationChange={view.setServerIdIssue}
        t={t}
        onChange={(target, next) => updateFieldInDoc(target, next)}
      />
    );
  }

  if (field.type === 'number') {
    const scalarIssue = view.scalarFieldIssues[field.id];
    const errorId = scalarIssue ? `err-${field.id}` : undefined;
    const describedBy = [ariaDescribedBy, errorId].filter(Boolean).join(' ') || undefined;
    const usesValidatedNumberDraft = Boolean(field.numberValidation);
    const numberDraft = usesValidatedNumberDraft ? view.numberDrafts[field.id] : undefined;
    const numberValue = numberDraft !== undefined
      ? numberDraft
      : field.allowEmpty
        ? (val === undefined || val === null || val === ''
            ? null
            : typeof val === 'number'
              ? (Number.isFinite(val) ? val : String(val))
              : typeof val === 'string'
                ? val
                : String(val))
        : (typeof val === 'number' ? val : Number(val) || 0);
    return (
      <div className="settings-number-control">
        <NumberInput<number | string>
          id={`cfg-${field.id}`}
          aria-describedby={describedBy}
          aria-invalid={scalarIssue !== undefined || undefined}
          status={scalarIssue ? 'error' : undefined}
          className="config-mono-input"
          min={field.allowEmpty ? field.min : (field.min ?? 0)}
          max={field.max}
          step={field.step}
          precision={field.precision}
          controls={field.numberValidation !== 'cooldown_status_code'}
          keyboard={field.numberValidation !== 'cooldown_status_code'}
          stringMode={usesValidatedNumberDraft}
          placeholder={field.placeholderKey ? t(field.placeholderKey) : field.placeholder}
          disabled={disabled}
          value={numberValue}
          // A cleared box arrives as null. With `allowEmpty` it removes an omitted/optional
          // setting instead of coercing to 0; ordinary integer fields keep defaulting via configDirty.
          // Unparsed decimal fragments stay in `numberDrafts` so blur and Ctrl+S validate them.
          onChange={(num) => {
            if (usesValidatedNumberDraft) {
              if (num === null || num === '') {
                view.setNumberDraft(field.id, null);
                updateFieldInDoc(field, null);
                return;
              }
              if (typeof num === 'string') {
                const parsed = parseStrictFiniteNumber(num);
                if (parsed !== null) {
                  view.setNumberDraft(field.id, null);
                  updateFieldInDoc(field, parsed);
                } else {
                  view.setNumberDraft(field.id, num);
                }
                return;
              }
              view.setNumberDraft(field.id, null);
            }
            updateFieldInDoc(field, num);
          }}
        />
        {field.unitKey && (
          <span className="text-caption whitespace-nowrap text-muted-foreground">
            {t(field.unitKey)}
          </span>
        )}
      </div>
    );
  }

  if (field.type === 'string_list') {
    // A list of plain words or addresses, one tag each. A comma separates tags; a space does
    // not, because a sensitive word may contain one. The dropdown is pinned shut because a
    // free-form list has nothing to pick from, so the control draws no arrow: an arrow over a
    // list that never opens promises an interaction the field does not have.
    const items = Array.isArray(val) ? val.map(String) : [];
    return (
      <Combobox<string[]>
        id={`cfg-${field.id}`}
        aria-describedby={ariaDescribedBy}
        mode="tags"
        tokenSeparators={[',']}
        open={false}
        suffixIcon={null}
        disabled={disabled}
        placeholder={field.placeholderKey ? t(field.placeholderKey) : field.placeholder ?? ''}
        value={items}
        onChange={(next: string[]) => updateFieldInDoc(field, next.map((item) => item.trim()).filter(Boolean))}
      />
    );
  }

  if (field.type === 'select') {
    const scalarIssue = view.scalarFieldIssues[field.id];
    const errorId = scalarIssue ? `err-${field.id}` : undefined;
    const describedBy = [ariaDescribedBy, errorId].filter(Boolean).join(' ') || undefined;
    const options = field.options ?? [];
    // An option's YAML value can be a boolean while the picker's keys are strings, so the
    // current value is matched by its string form and written back as the option's own value.
    const current = String(val ?? field.defaultValue ?? '');
    const selected = options.find((opt) => String(opt.yamlValue ?? opt.value) === current);
    const props = {
      id: `cfg-${field.id}`,
      'aria-describedby': describedBy,
      status: scalarIssue ? ('error' as const) : undefined,
      disabled,
      value: selected?.value ?? current,
      options: options.map((opt) => ({
        value: opt.value,
        label: opt.labelKey ? t(opt.labelKey) : opt.value,
      })),
      onChange: (key: string) => {
        const option = options.find((opt) => opt.value === key);
        updateFieldInDoc(field, option ? (option.yamlValue ?? option.value) : key);
      },
    };
    return field.isSearchable
      ? <SearchSelect<string> {...props} label={t(field.labelKey)} showSearch />
      : <Select {...props} aria-invalid={scalarIssue !== undefined || undefined} />;
  }

  if (field.type === 'string_map') {
    return (
      <StringMapEditor
        field={field}
        value={val}
        disabled={disabled}
        ariaDescribedBy={ariaDescribedBy}
        draftState={view.stringMapDrafts[field.id]}
        onDraftStateChange={view.setStringMapDraft}
        onValidationChange={view.setStringMapIssue}
        t={t}
        onChange={(target, next) => updateFieldInDoc(target, next)}
      />
    );
  }

  if (field.type === 'pattern_rules') {
    return (
      <PatternRulesEditor
        field={field}
        value={val}
        disabled={disabled}
        ariaDescribedBy={ariaDescribedBy}
        draftState={view.patternRulesDrafts[field.id]}
        onDraftStateChange={view.setPatternRulesDraft}
        onValidationChange={view.setPatternRulesIssue}
        t={t}
        onChange={(target, next) => updateFieldInDoc(target, next)}
      />
    );
  }

  if (field.type === 'ice_servers') {
    return (
      <IceServersEditor
        field={field}
        value={val}
        disabled={disabled}
        ariaDescribedBy={ariaDescribedBy}
        t={t}
        onChange={(target, next) => updateFieldInDoc(target, next)}
      />
    );
  }

  if (field.type === 'json_editor') {
    return (
      <Textarea
        id={`cfg-${field.id}`}
        aria-describedby={ariaDescribedBy}
        rows={2}
        className="config-mono-textarea"
        placeholder="{}"
        disabled={disabled}
        value={typeof val === 'object' && val !== null ? JSON.stringify(val, null, 2) : String(val ?? '')}
        onChange={(e) => {
          const str = e.target.value;
          try {
            const parsed = JSON.parse(str);
            updateFieldInDoc(field, parsed);
          } catch {
            updateFieldInDoc(field, str);
          }
        }}
      />
    );
  }

  if (field.type === 'textarea') {
    return (
      <Textarea
        id={`cfg-${field.id}`}
        aria-describedby={ariaDescribedBy}
        rows={3}
        className="config-mono-textarea"
        disabled={disabled}
        placeholder={field.placeholderKey ? t(field.placeholderKey) : field.placeholder ?? ''}
        value={String(val ?? '')}
        onChange={(e) => updateFieldInDoc(field, e.target.value)}
      />
    );
  }

  return null;
}

  // Variant 1: Grid Field (Label on top, input below)

export function renderGridField(view: ConfigSectionContext, field: ConfigFieldDefinition, disabled = false) {
  const {
    t,
  } = view;

  const { labelText, hintText, inlineText, inlineId, warnText, warnId, describedBy } = resolveFieldGuidance(view, field);
  const isFull =
    field.type === 'textarea' ||
    field.type === 'json_editor' ||
    field.type === 'string_map' ||
    field.type === 'pattern_rules' ||
    field.type === 'ice_servers' ||
    field.type === 'server_id' ||
    field.type === 'secret' ||
    field.id === 'proxyUrl' ||
    field.id === 'authDir' ||
    field.id === 'logDir' ||
    field.id === 'rmSecretKey' ||
    field.id === 'githubToken' ||
    field.id === 'corsOrigins' ||
    field.id === 'modelsCatalog' ||
    field.id === 'modelsCodexCatalog' ||
    field.id === 'modelsDevinCatalog';

  if (field.type === 'switch') {
    return renderToggleRow(view, field, disabled);
  }

  const scalarIssue = view.scalarFieldIssues[field.id];
  const scalarErrorText = scalarIssue ? formatConfigScalarIssue(scalarIssue, t) : '';

  return (
    <div key={field.id} className={`settings-field${isFull ? ' is-full' : ''}`}>
      <div className="settings-field-heading">
        <label htmlFor={`cfg-${field.id}`} className="settings-field-label glyph-label">
          {labelText}
        </label>
        {hintText ? <InfoHint content={hintText} target={labelText} /> : null}
      </div>
      <div className={`settings-field-control is-${field.type}`}>
        {renderFieldControl(view, field, disabled, describedBy)}
      </div>
      {scalarErrorText ? (
        <div id={`err-${field.id}`} className="settings-field-error" role="alert">
          {scalarErrorText}
        </div>
      ) : null}
      {inlineText ? (
        <div id={inlineId} className="settings-field-desc">
          {inlineText}
        </div>
      ) : null}
      {warnText ? (
        <div id={warnId} className="settings-field-desc is-warn" role="status">
          {warnText}
        </div>
      ) : null}
    </div>
  );
}

  // Variant 2: Toggle Row (Title/desc on left, control on right)

export function renderToggleRow(view: ConfigSectionContext, field: ConfigFieldDefinition, disabled = false) {
  const {
    t,
  } = view;

  const { labelText, hintText, inlineText, inlineId, warnText, warnId, describedBy } = resolveFieldGuidance(view, field);
  const isStacked = field.type === 'textarea' || field.type === 'json_editor';
  const scalarIssue = view.scalarFieldIssues[field.id];
  const scalarErrorText = scalarIssue ? formatConfigScalarIssue(scalarIssue, t) : '';

  return (
    <div key={field.id} className={`settings-toggle-row${isStacked ? ' is-stacked' : ''}`}>
      <div className="settings-toggle-info">
        <div className="settings-toggle-title">
          <label htmlFor={`cfg-${field.id}`} className="glyph-label">
            {labelText}
          </label>
          {hintText ? <InfoHint content={hintText} target={labelText} /> : null}
        </div>
        {inlineText ? (
          <div id={inlineId} className="settings-toggle-desc">
            {inlineText}
          </div>
        ) : null}
        {warnText ? (
          <div id={warnId} className="settings-toggle-desc is-warn" role="status">
            {warnText}
          </div>
        ) : null}
        {scalarErrorText ? (
          <div id={`err-${field.id}`} className="settings-field-error" role="alert">
            {scalarErrorText}
          </div>
        ) : null}
      </div>
      <div className={`settings-toggle-control is-${field.type}`}>
        {renderFieldControl(view, field, disabled, describedBy)}
      </div>
    </div>
  );
}

/** The element id of a group's card, which the section outline scrolls to. */
export function groupAnchorId(groupId: string): string {
  return `cfg-group-${groupId}`;
}

  // Render a cohesive Setting Group Panel
  //
  // `context` says which heading the caller is already showing above this group,
  // because the Payload panel is the one variant whose group head restates its
  // section header. Under the section header the group head is therefore dropped:
  // the reader was shown the section's own title and description and then the
  // same panel named a second time underneath it. Under search results the header
  // names the search rather than the section, so the group head is the only
  // heading the panel has and must stay.

export function renderGroupPanel(view: ConfigSectionContext, grp: ConfigGroupDefinition, visibleFieldIds?: string[], context: 'section' | 'search' = 'section') {
  const {
    docRef,
    getFieldValue,
    validateTrigger,
    updatePayloadIssues,
    updateHasPendingPayloadEdits,
    unresolvedReplacePending,
    updateUnresolvedReplacePending,
    setPayloadEditorMounted,
    flushPendingPayloadRef,
    clearPendingPayloadRef,
    savedReplaceInactiveTargetsRef,
    payloadResetVersion,
    syncDocChanges,
    configuredKeyCount,
    navigate,
    t,
  } = view;

    const rawFields = grp.fieldIds
      .map((fid) => ALL_CONFIG_FIELDS.find((f) => f.id === fid))
      .filter((f): f is ConfigFieldDefinition => Boolean(f));

    const groupFields = visibleFieldIds
      ? rawFields.filter((f) => visibleFieldIds.includes(f.id))
      : rawFields;

    if (groupFields.length === 0) return null;

    // Managed-elsewhere variant (the client API keys)
    //
    // This group points at the surface that owns the field rather than editing
    // it: one editor per field, and the operator who looks here is told where
    // that editor is. It renders in the search context too, so searching for the
    // field finds the panel that names it instead of nothing at all.
    if (grp.variant === 'managed-elsewhere') {
      return (
        <div key={grp.id} id={groupAnchorId(grp.id)} className="settings-group">
          <SectionHeading className="settings-group-head" title={t(grp.labelKey)} description={grp.descKey ? t(grp.descKey) : undefined} />
          <div className="settings-group-body">
            <div className="settings-managed-elsewhere">
              <span className="settings-managed-count">
                {t('cfg.api_keys_count', { n: configuredKeyCount })}
              </span>
              <Button size="sm" variant="primary" onClick={() => navigate('/api-keys')}>
                {t('cfg.api_keys_manage')}
              </Button>
            </div>
          </div>
        </div>
      );
    }

    // Payload Builder variant (structured JSON rules for models and parameters)
    if (grp.variant === 'payload-builder') {
      return (
        // The section header already frames the payload workspace; keeping it unboxed avoids
        // stacking a second .settings-group card around the rule cards and clipping their edge shadows.
        <div key={grp.id} id={groupAnchorId(grp.id)} className="payload-builder-group">
          {context === 'search' && (
            <SectionHeading className="settings-group-head" title={t(grp.labelKey)} description={grp.descKey ? t(grp.descKey) : undefined} />
          )}
          <PayloadRulesEditor
            doc={docRef.current}
            liveDocRef={docRef}
            onDocChange={syncDocChanges}
            onValidationChange={updatePayloadIssues}
            onPendingChange={updateHasPendingPayloadEdits}
            unresolvedPending={unresolvedReplacePending}
            onUnresolvedPendingChange={updateUnresolvedReplacePending}
            onMountChange={setPayloadEditorMounted}
            flushPendingRef={flushPendingPayloadRef}
            clearPendingRef={clearPendingPayloadRef}
            savedInactiveTargetsRef={savedReplaceInactiveTargetsRef}
            resetVersion={payloadResetVersion}
            validateTrigger={validateTrigger}
          />
        </div>
      );
    }

    // TLS Accordion variant
    if (grp.variant === 'tls-accordion') {
      const tlsEnableField = ALL_CONFIG_FIELDS.find((f) => f.id === 'tlsEnable');
      const tlsCertField = ALL_CONFIG_FIELDS.find((f) => f.id === 'tlsCert');
      const tlsKeyField = ALL_CONFIG_FIELDS.find((f) => f.id === 'tlsKey');
      const tlsEnabled = tlsEnableField ? Boolean(getFieldValue(tlsEnableField)) : false;

      // If user searched for cert or key directly, open the panel
      const isSearchActive = Boolean(visibleFieldIds);
      const isOpen = isSearchActive ? true : tlsEnabled;

      return (
        <div key={grp.id} id={groupAnchorId(grp.id)} className="settings-group">
          <SectionHeading
            className="settings-group-head"
            title={t(grp.labelKey)}
            description={grp.descKey ? t(grp.descKey) : undefined}
            descriptionId="desc-tlsEnable"
            extra={tlsEnableField && (!visibleFieldIds || visibleFieldIds.includes('tlsEnable')) && (
              <div className="settings-toggle-control is-switch">
                {renderFieldControl(view, tlsEnableField, false, grp.descKey ? 'desc-tlsEnable' : undefined)}
              </div>
            )}
          />
          <div className={`settings-tls-body${isOpen ? ' is-open' : ''}`} aria-hidden={!isOpen}>
            <div className="settings-tls-inner">
              <div className="settings-form-grid">
                {tlsCertField && (!visibleFieldIds || visibleFieldIds.includes('tlsCert')) && renderGridField(view, tlsCertField, !isOpen)}
                {tlsKeyField && (!visibleFieldIds || visibleFieldIds.includes('tlsKey')) && renderGridField(view, tlsKeyField, !isOpen)}
              </div>
            </div>
          </div>
        </div>
      );
    }

    // Settings List variant (toggle switches and flags)
    if (grp.variant === 'settings-list') {
      return (
        <div key={grp.id} id={groupAnchorId(grp.id)} className="settings-group">
          <SectionHeading className="settings-group-head" title={t(grp.labelKey)} description={grp.descKey ? t(grp.descKey) : undefined} />
          <div className="settings-list-rows">
            {groupFields.map((f) => renderToggleRow(view, f))}
          </div>
        </div>
      );
    }

    // Default: Form Grid variant.
    // Boolean switches render in a separate toggle-list band below the grid so single-line
    // switches never share a 2-column row with stacked label+input controls or sit sandwiched
    // between input rows.
    const gridFields = groupFields.filter((f) => f.type !== 'switch');
    const switchFields = groupFields.filter((f) => f.type === 'switch');
    const hasHost = gridFields.some((f) => f.id === 'host');
    const hasPort = gridFields.some((f) => f.id === 'port');
    const hostField = ALL_CONFIG_FIELDS.find((f) => f.id === 'host');
    const portField = ALL_CONFIG_FIELDS.find((f) => f.id === 'port');
    const combineHostPort = hasHost && hasPort && !visibleFieldIds;
    const googleUltraPresetExtra =
      grp.id === 'grp_google_ultra'
      && (!visibleFieldIds || GOOGLE_ULTRA_FIELD_IDS.every((id) => visibleFieldIds.includes(id)))
        ? renderGoogleUltraPresetExtra(view)
        : undefined;

    return (
      <div key={grp.id} id={groupAnchorId(grp.id)} className="settings-group">
        <SectionHeading
          className={`settings-group-head${googleUltraPresetExtra ? ' has-preset' : ''}`}
          title={t(grp.labelKey)}
          description={grp.descKey ? t(grp.descKey) : undefined}
          extra={googleUltraPresetExtra}
        />
        {gridFields.length > 0 && (
          <div className="settings-group-body">
            <div className="settings-form-grid">
              {combineHostPort && hostField && portField && (
                <div key="host-port-combo" className="settings-field-host-port">
                  {renderGridField(view, hostField)}
                  {renderGridField(view, portField)}
                </div>
              )}
              {gridFields
                .filter((f) => (combineHostPort ? f.id !== 'host' && f.id !== 'port' : true))
                .map((f) => renderGridField(view, f))}
            </div>
          </div>
        )}
        {switchFields.length > 0 && (
          <div className="settings-list-rows">
            {switchFields.map((f) => renderToggleRow(view, f))}
          </div>
        )}
      </div>
    );
}

function renderGoogleUltraPresetExtra(view: ConfigSectionContext) {
  const clientIdField = ALL_CONFIG_FIELDS.find((f) => f.id === 'googleUltraClientId');
  const clientVersionField = ALL_CONFIG_FIELDS.find((f) => f.id === 'googleUltraClientVersion');
  const clientSecretField = ALL_CONFIG_FIELDS.find((f) => f.id === 'googleUltraClientSecret');
  if (!clientIdField || !clientVersionField || !clientSecretField) return undefined;

  const matchedPreset = matchGoogleUltraPreset({
    clientId: view.getFieldValue(clientIdField),
    clientVersion: view.getFieldValue(clientVersionField),
    clientSecret: view.getFieldValue(clientSecretField),
  });

  const handlePresetChange = (nextId: GoogleUltraPresetId | undefined) => {
    const preset = getGoogleUltraPreset(nextId);
    if (!preset) return;
    view.updateFieldsInDoc([
      [clientIdField, preset.clientId],
      [clientVersionField, preset.clientVersion],
      [clientSecretField, preset.clientSecret],
    ]);
  };

  return (
    <Select<GoogleUltraPresetId>
      id="cfg-google-ultra-preset"
      className="google-ultra-preset-select"
      value={matchedPreset?.id ?? null}
      placeholder={view.t('cfg.google_ultra_preset_placeholder')}
      prefix={
        matchedPreset ? (
          <span className="google-ultra-preset-prefix">{view.t('cfg.google_ultra_preset_label')}</span>
        ) : undefined
      }
      aria-label={view.t('cfg.google_ultra_preset_label')}
      popupMatchSelectWidth={false}
      options={GOOGLE_ULTRA_PRESETS.map((preset) => ({
        value: preset.id,
        label: preset.label,
      }))}
      labelRender={({ value, label }) => (
        <>
          <span className="google-ultra-preset-mark" aria-hidden="true">
            <ClientMark id={value} />
          </span>
          {label}
        </>
      )}
      optionRender={({ value, label }) => {
        const preset = GOOGLE_ULTRA_PRESET_BY_ID.get(value);
        return (
          <span className="google-ultra-preset-option">
            <span className="google-ultra-preset-identity">
              <span className="google-ultra-preset-mark" aria-hidden="true">
                <ClientMark id={value} />
              </span>
              <span className="google-ultra-preset-name">{label}</span>
            </span>
            {preset && <span className="google-ultra-preset-version">{preset.clientVersion}</span>}
          </span>
        );
      }}
      onChange={(nextId: GoogleUltraPresetId | undefined) => handlePresetChange(nextId)}
      data-testid="cfg-google-ultra-preset"
    />
  );
}
