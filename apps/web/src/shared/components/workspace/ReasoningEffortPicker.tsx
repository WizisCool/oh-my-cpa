import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { cn } from '@/shared/lib/utils';
import { prefixedKey } from '../../i18n/catalog';
import { useI18n } from '../../i18n';
import { EFFORT_LEVELS, isValidReasoningEffort, MAX_REASONING_EFFORT_LENGTH } from '../../theme/effortScale';
import { InfoHint } from '../common/InfoHint';
import { ArrowLeftOutlined, RightOutlined } from '../icons';
import { ComposerPicker, ComposerPickerList } from './ComposerPicker';
import styles from './Workspace.module.css';

/** Standard reasoning effort levels offered as presets; custom provider strings are entered in a second view. */
export const REASONING_EFFORTS: readonly string[] = EFFORT_LEVELS;
export { isValidReasoningEffort, MAX_REASONING_EFFORT_LENGTH };

export interface ReasoningEffortPickerProps {
  /** Empty for the model's own default. */
  value: string;
  onChange: (value: string) => void;
  isDisabled?: boolean;
}

/** Preset levels lead; entering a custom string uses a second view of the same surface, matching TargetChip. */
export function ReasoningEffortPicker({ value, onChange, isDisabled = false }: ReasoningEffortPickerProps) {
  const { t } = useI18n();
  const isCustomValue = Boolean(value) && !REASONING_EFFORTS.includes(value);
  const [isEditingCustom, setIsEditingCustom] = React.useState(false);
  const [draft, setDraft] = React.useState(isCustomValue ? value : '');
  const bodyRef = React.useRef<HTMLDivElement>(null);
  const inputRef = React.useRef<HTMLInputElement>(null);
  const errorID = React.useId();

  // A level a model reports but the console has no sentence for reads as the level itself.
  const labelOf = (level: string) => {
    const key = REASONING_EFFORTS.includes(level) ? prefixedKey('conversation.effort.label.', level) : undefined;
    return key ? t(key) : level;
  };
  const parameterLabelOf = (level: string) => {
    const key = REASONING_EFFORTS.includes(level) ? prefixedKey('conversation.effort.parameter.', level) : undefined;
    return key ? t(key) : level;
  };
  const accessibleLabelOf = (level: string) => {
    const key = REASONING_EFFORTS.includes(level) ? prefixedKey('conversation.reasoning_effort.', level) : undefined;
    return key ? t(key) : level;
  };

  const trimmed = draft.trim();
  const isValid = isValidReasoningEffort(trimmed);
  const isInvalid = trimmed.length > 0 && !isValid;

  React.useEffect(() => {
    if (isEditingCustom) {
      const input = inputRef.current;
      input?.focus({ preventScroll: true });
      input?.select();
      return;
    }
    const first = bodyRef.current?.querySelector<HTMLElement>('[data-picker-list] [tabindex="0"]');
    first?.focus({ preventScroll: true });
  }, [isEditingCustom]);

  return (
    <ComposerPicker
      label={t('conversation.reasoning_effort')}
      valueLabel={value ? parameterLabelOf(value) : t('pg.default')}
      testId="effort-chip"
      contentTestId="effort-popover"
      isDisabled={isDisabled}
      className={styles['effort-chip']}
      surfaceClassName={styles['effort-surface']}
      onOpenChange={isOpen => {
        setIsEditingCustom(false);
        if (isOpen) setDraft(isCustomValue ? value : '');
      }}
    >
      {close => {
        const openCustomView = () => {
          setDraft(isCustomValue ? value : '');
          setIsEditingCustom(true);
        };
        const submitCustom = (event: React.FormEvent) => {
          event.preventDefault();
          if (!isValid) return;
          onChange(trimmed);
          close();
        };
        return (
          <div ref={bodyRef} className={styles['picker-body']}>
            <div className={styles['picker-head']}>
              {isEditingCustom && (
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label={t('common.back')}
                  data-testid="effort-custom-back"
                  icon={<ArrowLeftOutlined className="rtl-mirror" />}
                  onClick={() => setIsEditingCustom(false)}
                />
              )}
              <span className="glyph-label">
                {t(isEditingCustom ? 'conversation.effort.custom_title' : 'conversation.reasoning_effort')}
              </span>
              {isEditingCustom && (
                <InfoHint
                  content={t('conversation.effort.custom_hint')}
                  target={t('conversation.effort.custom_title')}
                />
              )}
            </div>
            {isEditingCustom ? (
              <form
                className={styles['effort-custom-form']}
                data-testid="effort-custom-form"
                onSubmit={submitCustom}
              >
                <div className={styles['effort-custom-field']}>
                  <Input
                    ref={inputRef}
                    monospace
                    allowClear
                    clearLabel={t('cfg.ice_clear')}
                    maxLength={MAX_REASONING_EFFORT_LENGTH}
                    value={draft}
                    placeholder={t('conversation.effort.custom_placeholder')}
                    aria-label={t('conversation.effort.custom_title')}
                    aria-describedby={isInvalid ? errorID : undefined}
                    status={isInvalid ? 'error' : undefined}
                    data-testid="effort-custom-input"
                    onChange={event => setDraft(event.target.value)}
                  />
                  {isInvalid && (
                    <p id={errorID} className={styles['effort-custom-error']} role="alert">
                      {t('conversation.effort.custom_invalid')}
                    </p>
                  )}
                </div>
                <div className={styles['effort-custom-actions']}>
                  <Button variant="ghost" size="sm" onClick={() => setIsEditingCustom(false)}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    type="submit"
                    variant="primary"
                    size="sm"
                    data-testid="effort-custom-apply"
                    disabled={!isValid}
                  >
                    {t('conversation.effort.custom_apply')}
                  </Button>
                </div>
              </form>
            ) : (
              <>
                <ComposerPickerList
                  label={t('conversation.reasoning_effort')}
                  value={value}
                  shouldShowSelectionMark={false}
                  options={[
                    { value: '', label: t('conversation.model_default') },
                    ...REASONING_EFFORTS.map(level => ({
                      value: level,
                      label: parameterLabelOf(level),
                      accessibleLabel: accessibleLabelOf(level),
                      detail: labelOf(level) === parameterLabelOf(level) ? undefined : labelOf(level),
                    })),
                  ]}
                  onSelect={next => { onChange(next); close(); }}
                />
                <div className={styles['effort-custom-footer']}>
                  <button
                    type="button"
                    className={styles['effort-custom-trigger']}
                    data-active={isCustomValue || undefined}
                    data-testid="effort-custom-trigger"
                    onClick={openCustomView}
                  >
                    <span className={cn(styles['effort-custom-name'], 'glyph-label')}>
                      {t('conversation.effort.custom')}
                    </span>
                    {isCustomValue && (
                      <span
                        className={cn(styles['effort-custom-value'], 'glyph-label is-clipped')}
                        data-tip={value}
                        data-tip-overflow=""
                      >
                        {value}
                      </span>
                    )}
                    <RightOutlined className={cn(styles['effort-custom-chevron'], 'rtl-mirror')} aria-hidden="true" />
                  </button>
                </div>
              </>
            )}
          </div>
        );
      }}
    </ComposerPicker>
  );
}
