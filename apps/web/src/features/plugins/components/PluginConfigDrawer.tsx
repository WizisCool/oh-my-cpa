import type { MessageKey } from '../../../shared/i18n/catalog';
import React from 'react';
import { Select } from '@/shared/components/ui/select';
import { Combobox } from '@/shared/components/ui/combobox';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { Textarea } from '@/shared/components/ui/textarea';
import { Segmented } from '@/shared/components/ui/segmented';
import { Switch } from '../../../shared/components/common/Switch';
import { ParagraphPlaceholder } from '../../../shared/components/common/ContentPlaceholder';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useNavigate } from 'react-router-dom';
import { AppstoreOutlined, ClearOutlined, UndoOutlined } from '../../../shared/components/icons';
import { SecretInput } from '../../../shared/components/common/SecretInput';
import { api, describeError } from '../../../shared/api/client';
import { useI18n, useT } from '../../../shared/i18n';
import type { PluginConfigField, PluginItem, StorePluginItem } from '../../../shared/types/plugin';
import { selectInstalledPluginMetadata } from '../../../shared/types/pluginStoreMetadata';
import { installedPluginOrigin } from './pluginStoreLogic';
import { PluginConfigEditor } from './PluginConfigEditor';
import { parsePluginConfig, pluginConfigsEqual, pluginConfigSummary } from './pluginConfig';
import {
  buildPluginConfigDraft,
  composePluginConfig,
  isPluginFieldChanged,
  isSecretPluginField,
  pluginFieldDefaultText,
  pluginFieldDraftFromValue,
  pluginFieldKind,
  readPluginInstallRecord,
  undeclaredPluginKeys,
  type PluginConfigDraft,
  type PluginFieldDraft,
  type PluginFieldError,
} from './pluginConfigForm';
import { formatPluginVersion, PluginLinks, PluginLogo, PluginOriginBadge, PluginStateLabel } from './PluginParts';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { collectPluginPages } from './pluginPages';
import { PluginRuntimeDetails } from './PluginRuntimeDetails';
import styles from './Plugins.module.css';
import { useConfirmModal, useToast } from '../../../shared/components/feedback';
import { LoadFailure, Notice } from '../../../shared/components/feedback';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { InfoHint } from '../../../shared/components/common/InfoHint';
import { AppDrawer } from '../../../shared/components/common/AppDrawer';
import { Tooltip } from '../../../shared/components/common/Tooltip';

type EditorMode = 'form' | 'json';

interface PluginConfigDrawerProps {
  plugin: PluginItem | null;
  /** The plugin's store listing, once the store has been read; it supplies the description and provenance. */
  listing?: StorePluginItem;
  isPluginSystemEnabled: boolean;
  isDemo: boolean;
  onClose: () => void;
}

/**
 * One plugin's settings, edited as the typed fields the plugin declares, or as the JSON
 * document CPA stores.
 *
 * The form is the default: each declared field is a control of its own type that can be
 * edited at once. A field left empty is not written, so the plugin's own default applies,
 * and the row says so; what the draft changed is marked. A plugin that declares nothing
 * still opens on the form: the host's own settings, where the plugin was installed from,
 * and the way to the plugin's own page, which is where such a plugin is usually
 * configured. The JSON view is the same document, for keys the plugin does not declare.
 * Switching views carries the draft across, and a view that does not parse cannot be
 * left, so an edit is never silently dropped.
 */
export function PluginConfigDrawer({ plugin, listing, isPluginSystemEnabled, isDemo, onClose }: PluginConfigDrawerProps) {
  const t = useT();
  const { lang } = useI18n();
  const modal = useConfirmModal();
  const toast = useToast();
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const pluginId = plugin?.id ?? '';
  const fields = React.useMemo(() => plugin?.config_fields ?? [], [plugin]);

  const configQuery = useQuery({
    queryKey: ['management-plugin-config', pluginId],
    queryFn: () => api.getPluginConfig(pluginId),
    enabled: plugin !== null,
    staleTime: 0,
  });
  const saved = configQuery.data?.config;

  const [mode, setMode] = React.useState<EditorMode>('form');
  const [draft, setDraft] = React.useState<PluginConfigDraft | null>(null);
  const [base, setBase] = React.useState<Record<string, unknown>>({});
  const [jsonText, setJsonText] = React.useState('');

  // The editor is seeded once per opened plugin, from a document read for this opening:
  // a cached copy from an earlier opening may predate a save, so seeding waits for the
  // refetch, and a later background refetch must not overwrite an edit in progress.
  const seededFor = React.useRef<string | null>(null);
  const isReading = configQuery.isFetching;
  React.useEffect(() => {
    if (!plugin) {
      // Closed: the next opening, of this plugin or another, starts from its own read.
      seededFor.current = null;
      setDraft(null);
      return;
    }
    if (!saved || isReading || seededFor.current === plugin.id) return;
    seededFor.current = plugin.id;
    setDraft(buildPluginConfigDraft(fields, saved, plugin.enabled));
    setBase(saved);
    setJsonText(JSON.stringify(saved, null, 2));
    setMode('form');
  }, [plugin, saved, fields, isReading]);

  const composed = React.useMemo(() => {
    if (mode === 'json') {
      const parsed = parsePluginConfig(jsonText);
      return { value: parsed.value, errors: {} as Record<string, PluginFieldError>, jsonError: parsed.error };
    }
    if (!draft) return { value: undefined, errors: {} as Record<string, PluginFieldError>, jsonError: undefined };
    return { ...composePluginConfig(draft, fields, base), jsonError: undefined };
  }, [mode, jsonText, draft, fields, base]);

  const isDirty = saved !== undefined && (composed.value === undefined || !pluginConfigsEqual(composed.value, saved));
  const errorCount = Object.keys(composed.errors).length + (composed.jsonError ? 1 : 0);

  const saveMutation = useMutation({
    mutationFn: (config: Record<string, unknown>) => api.setPluginConfig(pluginId, config),
    onSuccess: () => {
      toast.success(t('plugin.config_saved'));
      void queryClient.invalidateQueries({ queryKey: ['management-plugins'] });
      void queryClient.invalidateQueries({ queryKey: ['management-plugin-config', pluginId] });
      seededFor.current = null;
      onClose();
    },
    onError: (err: unknown) => toast.error(t('common.save_failed', { msg: describeError(err) })),
  });

  const requestClose = () => {
    if (saveMutation.isPending) return;
    if (!isDirty) {
      onClose();
      return;
    }
    modal.confirm({
      title: t('plugin.config_unsaved_title'),
      content: t('plugin.config_unsaved_desc'),
      okText: t('plugin.discard'),
      cancelText: t('common.cancel'),
      okButtonProps: { danger: true },
      onOk: onClose,
    });
  };

  const switchMode = (next: EditorMode) => {
    if (next === mode) return;
    if (next === 'json') {
      if (!composed.value) {
        toast.warning(t('plugin.config_fix_errors'));
        return;
      }
      setJsonText(JSON.stringify(composed.value, null, 2));
      setMode('json');
      return;
    }
    const parsed = parsePluginConfig(jsonText);
    if (!parsed.value) {
      toast.warning(t('plugin.config_fix_json'));
      return;
    }
    setBase(parsed.value);
    setDraft(buildPluginConfigDraft(fields, parsed.value, plugin?.enabled ?? false));
    setMode('form');
  };

  const handleSave = () => {
    if (!composed.value) {
      toast.warning(mode === 'json' ? t('plugin.config_fix_json') : t('plugin.config_fix_errors'));
      return;
    }
    saveMutation.mutate(composed.value);
  };

  const updateField = (name: string, patch: Partial<PluginFieldDraft>) => {
    setDraft((current) => (current ? { ...current, fields: { ...current.fields, [name]: { ...current.fields[name], ...patch } } } : current));
  };

  const resetField = (field: PluginConfigField) => {
    const source = saved ?? {};
    const isSet = Object.prototype.hasOwnProperty.call(source, field.name) && source[field.name] !== null;
    updateField(field.name, pluginFieldDraftFromValue(field, source[field.name], isSet));
  };

  const metadata = plugin ? selectInstalledPluginMetadata(plugin, listing, lang) : undefined;
  // What CPA recorded when it installed the plugin fills in what the plugin and its listing leave out;
  // the head states it once rather than a section of its own repeating the head.
  const installRecord = React.useMemo(() => (saved ? readPluginInstallRecord(saved) : undefined), [saved]);
  // The selector falls back to the plugin id; a recorded name takes precedence over that fallback.
  const name = metadata?.name && metadata.name !== plugin?.id
    ? metadata.name
    : installRecord?.name || metadata?.name || '';
  const version = formatPluginVersion(plugin?.metadata?.version || listing?.installed_version || installRecord?.version);
  const author = metadata?.author || installRecord?.author;
  const description = metadata?.description || installRecord?.description;
  // Only the registry that supplied the installed copy can say whose code it is.
  const origin = installedPluginOrigin(listing);
  const pages = React.useMemo(() => (plugin ? collectPluginPages([plugin]) : []), [plugin]);
  const openPage = (route: string) => {
    if (isDirty) {
      toast.warning(t('plugin.config_save_before_leaving'));
      return;
    }
    onClose();
    navigate(route);
  };
  const extraKeys = mode === 'form' ? undeclaredPluginKeys(base, fields) : [];
  const extraSummary = new Map(pluginConfigSummary(base).map((entry) => [entry.key, entry.type]));

  return (
    <AppDrawer
      widthKey="plugin_config"
      open={plugin !== null}
      onClose={requestClose}
      width="wide"
      title={t('plugin.config_title', { name })}
      destroyOnHidden
      footerStart={errorCount > 0
        ? t('plugin.config_error_count', { n: errorCount })
        : isDirty ? t('plugin.unsaved_changes') : t('plugin.config_no_changes')}
      footer={(
        <>
            <Button onClick={requestClose} disabled={saveMutation.isPending}>{t('common.cancel')}</Button>
            <Tooltip title={isDemo ? t('demo.blocked') : undefined}>
              <Button
                variant="primary"
                disabled={isDemo || !isDirty}
                loading={saveMutation.isPending}
                onClick={handleSave}
                data-plugin-config-save
              >
                {t('common.save')}
              </Button>
            </Tooltip>
        </>
      )}
    >
      {plugin && (
        <div data-plugin-config={plugin.id}>
          <header className={styles['config-hero']} data-plugin-config-identity>
            <PluginLogo logo={plugin.logo || plugin.metadata?.logo || listing?.logo} />
            <div className={styles['config-hero-main']}>
              <div className={styles['installed-title']}>
                <span className={styles['config-hero-name']}>{name}</span>
                <span className={styles.badges}>
                  <PluginStateLabel plugin={plugin} isPluginSystemEnabled={isPluginSystemEnabled} />
                  {origin && <PluginOriginBadge origin={origin} />}
                </span>
              </div>
              <MetaLine tone="quiet" className={styles['card-facts']}>
                <span className={styles['plugin-id']}>{plugin.id}</span>
                {version && <span className={styles['meta-strong']}>{version}</span>}
                {author ?? ''}
                {installRecord?.license ?? ''}
              </MetaLine>
              {description && <p className={styles.description}>{description}</p>}
              {pages.length > 0 && (
                <span className={styles['page-links']} data-plugin-config-pages>
                  {pages.map((page) => (
                    <Button key={page.route} size="sm" variant="link" icon={<AppstoreOutlined />} onClick={() => openPage(page.route)}>
                      {pages.length > 1 ? page.label : t('plugin.open_page', { name: page.label })}
                    </Button>
                  ))}
                </span>
              )}
            </div>
            <span className={styles['config-hero-links']}>
              <PluginLinks
                repositoryURL={plugin.repository_url || listing?.repository_url || installRecord?.repository}
                homepage={metadata?.homepage || installRecord?.homepage}
              />
            </span>
          </header>

          <PluginRuntimeDetails plugin={plugin} name={name} />

          <SectionHeading
            className={styles['config-mode-head']}
            title={t('plugin.config_heading')}
            extra={(
              <Segmented
                size="sm"
                value={mode}
                onChange={(value) => switchMode(value as EditorMode)}
                options={[
                  { value: 'form', label: t('plugin.config_mode_form') },
                  { value: 'json', label: t('plugin.config_mode_json') },
                ]}
              />
            )}
          />

          {!configQuery.isError && (configQuery.isLoading || !draft || seededFor.current !== plugin.id) ? (
            <ParagraphPlaceholder rows={6} />
          ) : configQuery.isError ? (
            <LoadFailure title={t('plugin.config_load_failed')} error={configQuery.error} onRetry={() => void configQuery.refetch()} />
          ) : mode === 'json' ? (
            <PluginConfigEditor value={jsonText} onChange={setJsonText} pluginName={name} isReadOnly={isDemo} />
          ) : draft && (
            <>
              <section className={styles['config-section']}>
                <SectionHeading level="label" className={styles['config-section-title']} title={t('plugin.config_base')} />
                <div className={styles['config-field']}>
                  <div className={styles['config-field-label']}>enabled</div>
                  <div className={styles['config-control']}>
                    <Switch
                      checked={draft.enabled}
                      disabled={isDemo}
                      onChange={(checked) => setDraft({ ...draft, enabled: checked })}
                      aria-label="enabled"
                    />
                  </div>
                </div>
                <div className={styles['config-field']}>
                  <div className={styles['config-field-label']}>
                    <span className="glyph-label">priority</span>
                    <span className={styles['config-field-type']}>integer</span>
                    <InfoHint content={t('plugin.config_priority_hint')} target="priority" />
                  </div>
                  <div className={styles['config-control']}>
                    <Input
                      value={draft.priority}
                      disabled={isDemo}
                      inputMode="numeric"
                      placeholder="0"
                      status={composed.errors.priority ? 'error' : undefined}
                      onChange={(event) => setDraft({ ...draft, priority: event.target.value })}
                      aria-label="priority"
                    />
                    {composed.errors.priority && <span className={styles['field-error']}>{t('plugin.field_error_integer')}</span>}
                  </div>
                </div>
              </section>

              <section className={styles['config-section']}>
                <SectionHeading level="label" className={styles['config-section-title']} title={t('plugin.config_fields_title')} count={fields.length} />
                {fields.length === 0 ? (
                  <Notice tone="info" title={t('plugin.config_no_fields')} />
                ) : fields.map((field) => (
                  <ConfigFieldRow
                    key={field.name}
                    field={field}
                    draft={draft.fields[field.name]}
                    error={composed.errors[field.name]}
                    isChanged={isPluginFieldChanged(field, draft.fields[field.name], saved ?? {})}
                    isReadOnly={isDemo}
                    onChange={(patch) => updateField(field.name, patch)}
                    onReset={() => resetField(field)}
                  />
                ))}
              </section>

              {extraKeys.length > 0 && (
                <section className={styles['config-section']}>
                  <SectionHeading
                    level="label"
                    className={styles['config-section-title']}
                    title={t('plugin.config_extra_title')}
                    hint={t('plugin.config_extra_desc')}
                  />
                  <div className={styles['extra-keys']}>
                    {extraKeys.map((key) => (
                      <span key={key} className={styles['extra-key']}>
                        {key}
                        <span className={styles['config-field-type']}>{extraSummary.get(key)}</span>
                      </span>
                    ))}
                  </div>
                </section>
              )}
            </>
          )}
        </div>
      )}
    </AppDrawer>
  );
}

const FIELD_ERROR_KEYS: Record<PluginFieldError, MessageKey> = {
  'invalid-integer': 'plugin.field_error_integer',
  'invalid-number': 'plugin.field_error_number',
  'invalid-enum': 'plugin.field_error_enum',
  'invalid-json': 'plugin.field_error_json',
  'expected-array': 'plugin.field_error_array',
  'expected-object': 'plugin.field_error_object',
  'required-value': 'plugin.field_error_required',
};

interface ConfigFieldRowProps {
  field: PluginConfigField;
  draft: PluginFieldDraft;
  error?: PluginFieldError;
  isChanged: boolean;
  isReadOnly: boolean;
  onChange: (patch: Partial<PluginFieldDraft>) => void;
  onReset: () => void;
}

function ConfigFieldRow({ field, draft, error, isChanged, isReadOnly, onChange, onReset }: ConfigFieldRowProps) {
  const t = useT();
  const kind = pluginFieldKind(field);

  // An emptied text control means "not set": the key is left out and the plugin's default
  // applies. There is no separate step to start editing a field.
  const changeText = (text: string) => onChange({ text, isSet: text.trim() !== '' });
  // An unset key falls back to the declared default, so the empty control names it.
  const defaultText = pluginFieldDefaultText(field);
  const defaultPlaceholder = defaultText === undefined
    ? t('plugin.field_default_placeholder')
    : t('plugin.field_default_value', { value: defaultText });

  const control = (() => {
    if (kind === 'boolean') {
      return (
        <Switch
          checked={draft.isSet ? draft.checked : field.default === true}
          disabled={isReadOnly}
          onChange={(checked) => onChange({ checked, isSet: true })}
          aria-label={field.name}
        />
      );
    }
    if (kind === 'enum') {
      return (
        <Select
          allowClear
          value={draft.isSet ? draft.text || undefined : undefined}
          disabled={isReadOnly}
          status={error ? 'error' : undefined}
          placeholder={defaultPlaceholder}
          options={(field.enum_values ?? []).map((value) => ({ value, label: value }))}
          onChange={(value: string | undefined) => changeText(value ?? '')}
          aria-label={field.name}
        />
      );
    }
    if (kind === 'array' && draft.isList) {
      return (
        <Combobox<string[]>
          mode="tags"
          value={draft.isSet ? draft.list : []}
          disabled={isReadOnly}
          open={false}
          suffixIcon={null}
          tokenSeparators={[',', '\n']}
          placeholder={defaultText === undefined ? t('plugin.field_list_placeholder') : defaultPlaceholder}
          onChange={(values: string[]) => onChange({ list: values, isSet: values.length > 0 })}
          aria-label={field.name}
        />
      );
    }
    if (kind === 'array' || kind === 'object') {
      return (
        <Textarea
          value={draft.isSet ? draft.text : ''}
          disabled={isReadOnly}
          autoSize={{ minRows: 2, maxRows: 12 }}
          spellCheck={false}
          className={styles['config-json']}
          status={error ? 'error' : undefined}
          placeholder={defaultText === undefined ? (kind === 'array' ? '[ ]' : '{ }') : defaultPlaceholder}
          onChange={(event) => changeText(event.target.value)}
          aria-label={field.name}
        />
      );
    }
    if (kind === 'string' && isSecretPluginField(field)) {
      return (
        <SecretInput
          value={draft.isSet ? draft.text : ''}
          disabled={isReadOnly}
          autoComplete="off"
          placeholder={t('plugin.field_default_placeholder')}
          onChange={(event) => changeText(event.target.value)}
          aria-label={field.name}
        />
      );
    }
    return (
      <Input
        value={draft.isSet ? draft.text : ''}
        disabled={isReadOnly}
        inputMode={kind === 'integer' || kind === 'number' ? 'decimal' : undefined}
        status={error ? 'error' : undefined}
        placeholder={defaultPlaceholder}
        onChange={(event) => changeText(event.target.value)}
        aria-label={field.name}
      />
    );
  })();

  return (
    <div className={`${styles['config-field']} ${isChanged ? styles['config-field-changed'] : ''}`} data-plugin-config-field={field.name}>
      <div className={styles['config-field-label']}>
        <span className="glyph-label">{field.name}</span>
        <span className={styles['config-field-type']}>{kind}</span>
        {field.description && <InfoHint content={field.description} target={field.name} />}
      </div>
      <div className={styles['config-control']}>
        <div className={styles['config-control-row']}>
          {control}
          {draft.isSet && (
            <Tooltip title={t('plugin.field_unset_action')}>
              <Button size="sm" variant="ghost" icon={<ClearOutlined />} disabled={isReadOnly} onClick={() => onChange({ isSet: false })} aria-label={t('plugin.field_unset_action')} />
            </Tooltip>
          )}
          {isChanged && (
            <Tooltip title={t('plugin.field_reset')}>
              <Button size="sm" variant="ghost" icon={<UndoOutlined />} disabled={isReadOnly} onClick={onReset} aria-label={t('plugin.field_reset')} />
            </Tooltip>
          )}
        </div>
        {error && <span className={styles['field-error']}>{t(FIELD_ERROR_KEYS[error])}</span>}
      </div>
    </div>
  );
}
