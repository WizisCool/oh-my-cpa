import React from 'react';
import { Slider } from '@/shared/components/ui/slider';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { Select } from '@/shared/components/ui/select';
import { Textarea } from '@/shared/components/ui/textarea';
import { NumberInput } from '../../shared/components/common/NumberInput';
import { AppModal } from '../../shared/components/common/AppModal';
import { CodeBody } from '../../shared/components/common/CodeBody';
import { CodeFrame } from '../../shared/components/common/CodeFrame';
import { ConfirmAction } from '../../shared/components/common/ConfirmAction';
import { Fold } from '../../shared/components/common/Fold';
import { InfoHint } from '../../shared/components/common/InfoHint';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { cn } from '@/shared/lib/utils';
import { DeleteOutlined, RightOutlined, SaveOutlined, UndoOutlined } from '../../shared/components/icons';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { useI18n } from '../../shared/i18n';
import { buildChatRequest, inspectRequest, readCustomBody } from './state';
import type { PlaygroundParameters, PlaygroundTarget } from './state';
import { canSavePreset, isPresetEdited, MAX_PRESET_NAME_LENGTH, presetName } from './presets';
import type { PlaygroundPreset } from './presets';
import styles from './PlaygroundPage.module.css';
import { Tooltip } from '../../shared/components/common/Tooltip';

interface NumberParameterProps {
  id: string;
  label: string;
  hint: string;
  value: number | null;
  min: number;
  max: number;
  step: number;
  /** Where the slider rests while the value is unset; it is drawn muted there, never read as a value. */
  restingValue: number;
  onChange: (value: number | null) => void;
}

/**
 * A bounded number as a slider and an exact field.
 *
 * Unset is a real state - the parameter is left out and the model decides - so the field shows
 * "Default" rather than a number, and the slider is drawn muted at a resting point until it is
 * moved. The reset control returns it to unset; it is only drawn once there is something to undo.
 */
function NumberParameter({ id, label, hint, value, min, max, step, restingValue, onChange }: NumberParameterProps) {
  const { t } = useI18n();
  const isUnset = value === null;
  return (
    <div className={workspace['field']}>
      <div className={workspace['field-label']}>
        <span className={styles['label-with-hint']}>
          <label htmlFor={id} className="glyph-label">{label}</label>
          <InfoHint content={hint} target={label} />
        </span>
        {!isUnset && (
          <Tooltip title={t('conversation.model_default')}>
            <Button variant="ghost" size="sm" aria-label={`${t('conversation.model_default')}: ${label}`} icon={<UndoOutlined />} onClick={() => onChange(null)} />
          </Tooltip>
        )}
      </div>
      <div className={styles['number-row']}>
        <Slider
          className={cn(styles['slider'], isUnset && styles['is-unset'])}
          aria-label={label}
          min={min}
          max={max}
          step={step}
          value={value ?? restingValue}
          onChange={next => onChange(next)}
        />
        <NumberInput
          id={id}
          className={styles['number-input']}
          min={min}
          max={max}
          step={step}
          value={value}
          placeholder={t('pg.default')}
          onChange={next => onChange(typeof next === 'number' ? next : null)}
        />
      </div>
    </div>
  );
}

export interface SetupPanelProps {
  parameters: PlaygroundParameters;
  /** What the merged request preview is written against: the endpoint and model of the next send. */
  target: PlaygroundTarget;
  defaultUserAgent: string;
  presets: readonly PlaygroundPreset[];
  /** The loaded preset's name, or `''` for Model defaults. */
  presetName: string;
  /** Presets cannot be stored (the demonstration). */
  arePresetsReadOnly?: boolean;
  /** Disable preset save/delete controls until the presets document finishes loading. */
  arePresetsDisabled?: boolean;
  onChange: (patch: Partial<PlaygroundParameters>) => void;
  /** Loads a preset by name; `''` is Model defaults, which resets every field of the panel. */
  onLoadPreset: (name: string) => void;
  onSavePreset: (name: string) => void;
  onDeletePreset: (name: string) => void;
}

const SAMPLE_MESSAGE = { role: 'user' as const, content: [{ type: 'text' as const, text: '…' }] };
const ADVANCED_FIELDS: (keyof PlaygroundParameters)[] = ['userAgent', 'customBody'];

/**
 * What the next request is built from: a preset, the system prompt, sampling, and - folded away
 * until it is wanted - the request's transport and body overrides. Edits apply to the next
 * message; a retry replays its own snapshot.
 */
export const SetupPanel = React.memo(function SetupPanel({
  parameters, target, defaultUserAgent, presets, presetName: loadedName, arePresetsReadOnly = false, arePresetsDisabled = false,
  onChange, onLoadPreset, onSavePreset, onDeletePreset,
}: SetupPanelProps) {
  const { t } = useI18n();
  const customBody = readCustomBody(parameters.customBody);
  const loaded = presets.find(preset => preset.name === loadedName);
  const isEdited = isPresetEdited(loaded, parameters);
  const hasAdvanced = ADVANCED_FIELDS.some(key => parameters[key] !== '');
  const [isAdvancedOpen, setIsAdvancedOpen] = React.useState(hasAdvanced);
  // An advanced value set from elsewhere - a preset, a restored session - opens the fold, so a
  // field that shapes the request is never hidden behind a closed disclosure.
  React.useEffect(() => {
    if (hasAdvanced) setIsAdvancedOpen(true);
  }, [hasAdvanced]);
  const [draftName, setDraftName] = React.useState<string | undefined>(undefined);
  const normalizedDraft = presetName(draftName ?? '');
  const isReplacing = presets.some(preset => preset.name === normalizedDraft);

  const merged = React.useMemo(() => {
    const reading = readCustomBody(parameters.customBody);
    if (!isAdvancedOpen || !reading.ok) return '';
    const request = buildChatRequest(target, parameters, reading.value, [], SAMPLE_MESSAGE);
    return JSON.stringify(inspectRequest(request), null, 2);
  }, [isAdvancedOpen, parameters, target]);

  const presetOptions = React.useMemo(() => [
    { value: '', label: t('pg.preset.defaults') },
    ...presets.map(preset => ({ value: preset.name, label: preset.name })),
  ], [presets, t]);

  return (
    <div className={workspace['panel']}>
      <section className={workspace['panel-section']}>
        <SectionHeading level="label" title={t('pg.setup')} hint={t('pg.next_request')} />
        <div className={workspace['field']}>
          <div className={workspace['field-label']}>
            <label htmlFor="playground-preset">{t('pg.preset')}</label>
            {isEdited && (
              <span className={styles['edited']}>
                <span>{t('pg.preset.edited')}</span>
                <Tooltip title={t('pg.preset.undo')}>
                  <Button variant="ghost" size="sm" aria-label={t('pg.preset.undo')} icon={<UndoOutlined />} onClick={() => onLoadPreset(loadedName)} />
                </Tooltip>
              </span>
            )}
          </div>
          <div className={styles['preset-row']}>
            <Select
              id="playground-preset"
              className={styles['preset-select']}
              value={loaded ? loaded.name : ''}
              options={presetOptions}
              onChange={(name: string) => onLoadPreset(name)}
            />
            {!arePresetsReadOnly && (
              <ToolButton
                label={loaded && isEdited ? t('pg.preset.update', { name: loaded.name }) : t('pg.preset.save_as')}
                icon={<SaveOutlined />}
                disabled={!isEdited || arePresetsDisabled}
                onClick={() => (loaded ? onSavePreset(loaded.name) : setDraftName(''))}
              />
            )}
            {!arePresetsReadOnly && loaded && (
              <ConfirmAction
                title={t('pg.preset.delete_confirm', { name: loaded.name })}
                confirmLabel={t('common.delete')}
                isDanger
                disabled={arePresetsDisabled}
                tooltip={t('pg.preset.delete', { name: loaded.name })}
                onConfirm={() => onDeletePreset(loaded.name)}
              >
                <Button variant="ghost" danger disabled={arePresetsDisabled} aria-label={t('pg.preset.delete', { name: loaded.name })} icon={<DeleteOutlined />} />
              </ConfirmAction>
            )}
          </div>
          {!arePresetsReadOnly && loaded && isEdited && (
            <Button variant="link" size="sm" disabled={arePresetsDisabled} className={styles['preset-save-as']} onClick={() => setDraftName('')}>{t('pg.preset.save_as')}</Button>
          )}
        </div>
        <div className={workspace['field']}>
          <div className={workspace['field-label']}>
            <span className={styles['label-with-hint']}>
              <label htmlFor="playground-system" className="glyph-label">{t('pg.system')}</label>
              <InfoHint content={t('pg.hint.system')} target={t('pg.system')} />
            </span>
          </div>
          <Textarea
            id="playground-system"
            value={parameters.systemPrompt}
            autoSize={{ minRows: 3, maxRows: 14 }}
            onChange={event => onChange({ systemPrompt: event.target.value })}
          />
        </div>
      </section>
      <section className={workspace['panel-section']}>
        <NumberParameter
          id="playground-temperature"
          label={t('pg.temperature')}
          hint={t('pg.hint.temperature')}
          value={parameters.temperature}
          min={0}
          max={2}
          step={0.01}
          restingValue={1}
          onChange={temperature => onChange({ temperature })}
        />
        <NumberParameter
          id="playground-top-p"
          label={t('pg.top_p')}
          hint={t('pg.hint.top_p')}
          value={parameters.topP}
          min={0}
          max={1}
          step={0.01}
          restingValue={1}
          onChange={topP => onChange({ topP })}
        />
        <div className={workspace['field']}>
          <div className={workspace['field-label']}>
            <span className={styles['label-with-hint']}>
              <label htmlFor="playground-max-tokens" className="glyph-label">{t('pg.max_tokens')}</label>
              <InfoHint content={t('pg.hint.max_tokens')} target={t('pg.max_tokens')} />
            </span>
          </div>
          <NumberInput
            id="playground-max-tokens"
            min={1}
            max={2147483647}
            precision={0}
            value={parameters.maxTokens}
            placeholder={t('conversation.model_default')}
            onChange={next => onChange({ maxTokens: typeof next === 'number' ? next : null })}
          />
        </div>
      </section>
      <section className={workspace['panel-section']}>
        <button
          type="button"
          className={styles['advanced-toggle']}
          aria-expanded={isAdvancedOpen}
          aria-controls="playground-advanced"
          onClick={() => setIsAdvancedOpen(value => !value)}
        >
          <RightOutlined className={`rtl-mirror ${styles['advanced-caret']}`} aria-hidden="true" />
          <span className="glyph-label">{t('pg.advanced')}</span>
        </button>
        <Fold isOpen={isAdvancedOpen} id="playground-advanced" className={styles['advanced-body']}>
          <div className={workspace['field']}>
            <div className={workspace['field-label']}>
              <span className={styles['label-with-hint']}>
                <label htmlFor="playground-user-agent" className="glyph-label">{t('pg.user_agent')}</label>
                <InfoHint content={t('pg.hint.user_agent')} target={t('pg.user_agent')} />
              </span>
            </div>
            <Input
              id="playground-user-agent"
              value={parameters.userAgent}
              placeholder={defaultUserAgent}
              onChange={event => onChange({ userAgent: event.target.value })}
              dir="ltr"
            />
          </div>
          <div className={workspace['field']}>
            <div className={workspace['field-label']}>
              <span className={styles['label-with-hint']}>
                <label htmlFor="playground-custom-body" className="glyph-label">{t('pg.custom_body')}</label>
                <InfoHint content={t('pg.hint.custom_body')} target={t('pg.custom_body')} />
              </span>
            </div>
            <Textarea
              id="playground-custom-body"
              className={styles['json-input']}
              value={parameters.customBody}
              status={customBody.ok ? undefined : 'error'}
              aria-invalid={!customBody.ok}
              aria-describedby={customBody.ok ? undefined : 'playground-custom-body-error'}
              placeholder={'{\n  "seed": 42\n}'}
              autoSize={{ minRows: 3, maxRows: 10 }}
              spellCheck={false}
              onChange={event => onChange({ customBody: event.target.value })}
              dir="ltr"
            />
            {!customBody.ok && <p id="playground-custom-body-error" className={workspace['field-error']}>{t('pg.invalid_json')}</p>}
          </div>
          {merged && (
            <div className={workspace['field']}>
              <div className={workspace['field-label']}>
                <span className={styles['label-with-hint']}>
                  <span className="glyph-label">{t('pg.merged_request')}</span>
                  <InfoHint content={t('pg.hint.merged_request')} target={t('pg.merged_request')} />
                </span>
              </div>
              <CodeFrame code={merged} label="JSON" className={styles['merged']}>
                <CodeBody code={merged} lang="json" />
              </CodeFrame>
            </div>
          )}
        </Fold>
      </section>
      <AppModal
        open={draftName !== undefined}
        size="small"
        title={t('pg.preset.save_as')}
        okText={t('common.save')}
        okButtonProps={{ disabled: !canSavePreset(presets, normalizedDraft) }}
        onCancel={() => setDraftName(undefined)}
        onOk={() => {
          if (!canSavePreset(presets, normalizedDraft)) return;
          onSavePreset(normalizedDraft);
          setDraftName(undefined);
        }}
        destroyOnHidden
      >
        <div className={workspace['field']}>
          <label className={workspace['field-label']} htmlFor="playground-preset-name">{t('pg.preset.name')}</label>
          <Input
            id="playground-preset-name"
            autoFocus
            maxLength={MAX_PRESET_NAME_LENGTH}
            value={draftName ?? ''}
            onChange={event => setDraftName(event.target.value)}
            onKeyDown={event => {
              if (event.key !== 'Enter' || !canSavePreset(presets, normalizedDraft)) return;
              event.preventDefault();
              onSavePreset(normalizedDraft);
              setDraftName(undefined);
            }}
          />
          {isReplacing && <p className={workspace['field-hint']}>{t('pg.preset.replaces')}</p>}
          {!canSavePreset(presets, normalizedDraft) && normalizedDraft && <p className={workspace['field-error']}>{t('pg.preset.full')}</p>}
        </div>
      </AppModal>
    </div>
  );
});
