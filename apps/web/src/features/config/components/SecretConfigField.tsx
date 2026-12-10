import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { Input } from '@/shared/components/ui/input';
import { SecretInput } from '../../../shared/components/common/SecretInput';
import type { useT } from '../../../shared/i18n';
import type { ConfigFieldDefinition } from '../../../shared/types/configSchema';

// Placeholder the redacted safe YAML carries for a stored secret, mirrored from
// UnchangedSentinel in internal/cpa/configyaml/configyaml.go. Leaving it untouched
// instructs the server to restore the stored secret on save.
export const CONFIG_UNCHANGED_SENTINEL = '__OMCPA_UNCHANGED__';

export interface SecretConfigFieldProps {
  field: ConfigFieldDefinition;
  value: unknown;
  hasStoredSecret: boolean;
  disabled?: boolean;
  ariaDescribedBy?: string;
  t: ReturnType<typeof useT>;
  onChange: (field: ConfigFieldDefinition, next: unknown) => void;
}

/**
 * Scalar configuration secret backed by the server's unchanged-sentinel contract.
 *
 * When CPA holds a stored value (`hasStoredSecret`), the browser never receives it
 * and sees only the masked sentinel. The operator chooses explicitly to keep the
 * stored secret, replace it with a new value, or clear it on save; an empty
 * replacement input retains the sentinel so clearing always requires the explicit
 * Clear action.
 */
export const SecretConfigField: React.FC<SecretConfigFieldProps> = ({
  field,
  value,
  hasStoredSecret,
  disabled = false,
  ariaDescribedBy,
  t,
  onChange,
}) => {
  const inputRef = React.useRef<HTMLInputElement>(null);
  const replaceButtonRef = React.useRef<HTMLButtonElement>(null);
  const rawValue = typeof value === 'string' ? value : '';
  const [isReplacing, setIsReplacing] = React.useState(false);
  const lastEmittedRef = React.useRef<string>(rawValue);
  const wasReplacingRef = React.useRef(false);
  const shouldFocusOnReplaceRef = React.useRef(false);
  const shouldFocusOnCancelRef = React.useRef(false);

  // External changes (Save response returning the sentinel, Discard, or Source edit)
  // reset local replacement mode, while our own echoed writes preserve it.
  if (rawValue !== lastEmittedRef.current) {
    lastEmittedRef.current = rawValue;
    const isNowCustomReplacement =
      hasStoredSecret && rawValue !== '' && rawValue !== CONFIG_UNCHANGED_SENTINEL;
    if (isReplacing !== isNowCustomReplacement) {
      setIsReplacing(isNowCustomReplacement);
    }
  } else if (!hasStoredSecret && isReplacing) {
    setIsReplacing(false);
  }

  const showReplacementInput =
    hasStoredSecret && (isReplacing || (rawValue !== '' && rawValue !== CONFIG_UNCHANGED_SENTINEL));

  React.useEffect(() => {
    if (showReplacementInput && !wasReplacingRef.current && shouldFocusOnReplaceRef.current) {
      inputRef.current?.focus();
    } else if (!showReplacementInput && wasReplacingRef.current && shouldFocusOnCancelRef.current) {
      replaceButtonRef.current?.focus();
    }
    if (showReplacementInput) {
      shouldFocusOnReplaceRef.current = false;
    } else {
      shouldFocusOnCancelRef.current = false;
    }
    wasReplacingRef.current = showReplacementInput;
  }, [showReplacementInput]);

  const emit = (next: string) => {
    lastEmittedRef.current = next;
    onChange(field, next);
  };

  const handleStartReplace = () => {
    shouldFocusOnReplaceRef.current = true;
    setIsReplacing(true);
    if (rawValue !== CONFIG_UNCHANGED_SENTINEL) {
      emit(CONFIG_UNCHANGED_SENTINEL);
    }
  };

  const handleKeepStored = () => {
    setIsReplacing(false);
    emit(CONFIG_UNCHANGED_SENTINEL);
  };

  const handleClearStored = () => {
    setIsReplacing(false);
    emit('');
  };

  const handleReplacementChange = (nextText: string) => {
    // An empty replacement retains the stored secret via the sentinel until the
    // operator enters a value or explicitly clicks Clear.
    emit(nextText !== '' ? nextText : CONFIG_UNCHANGED_SENTINEL);
  };

  const placeholder = field.placeholderKey ? t(field.placeholderKey) : field.placeholder ?? '';

  if (!hasStoredSecret) {
    return (
      <SecretInput
        id={`cfg-${field.id}`}
        className="config-mono-input"
        allowClear
        clearLabel={t('cfg.ice_clear')}
        disabled={disabled}
        aria-describedby={ariaDescribedBy}
        placeholder={placeholder}
        value={rawValue === CONFIG_UNCHANGED_SENTINEL ? '' : rawValue}
        onChange={(event) => emit(event.target.value)}
        data-testid={`cfg-secret-input-${field.id}`}
      />
    );
  }

  if (showReplacementInput) {
    const replacementValue = rawValue === CONFIG_UNCHANGED_SENTINEL ? '' : rawValue;
    return (
      <div className="secret-field-row" data-testid={`cfg-secret-field-${field.id}`}>
        <SecretInput
          id={`cfg-${field.id}`}
          ref={inputRef}
          className="config-mono-input secret-field-input"
          allowClear
          clearLabel={t('cfg.ice_clear')}
          disabled={disabled}
          aria-describedby={ariaDescribedBy}
          placeholder={t('cfg.ice_reenter_placeholder')}
          value={replacementValue}
          onChange={(event) => handleReplacementChange(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Escape') {
              event.preventDefault();
              shouldFocusOnCancelRef.current = true;
              handleKeepStored();
            }
          }}
          data-testid={`cfg-secret-input-${field.id}`}
        />
        <div className="secret-field-actions">
          <Button
            variant="ghost"
            disabled={disabled}
            onClick={handleKeepStored}
            data-testid={`cfg-secret-cancel-${field.id}`}
          >
            {t('common.cancel')}
          </Button>
          <Button
            disabled={disabled}
            onClick={handleClearStored}
            data-testid={`cfg-secret-clear-${field.id}`}
          >
            {t('cfg.ice_clear')}
          </Button>
        </div>
      </div>
    );
  }

  if (rawValue === '') {
    return (
      <div className="secret-field-row" data-testid={`cfg-secret-field-${field.id}`}>
        <span className="secret-field-cleared" data-testid={`cfg-secret-cleared-${field.id}`}>
          {t('cfg.ice_will_clear')}
        </span>
        <div className="secret-field-actions">
          <Button
            id={`cfg-${field.id}`}
            aria-describedby={ariaDescribedBy}
            disabled={disabled}
            onClick={handleStartReplace}
            data-testid={`cfg-secret-replace-${field.id}`}
          >
            {t('cfg.ice_replace')}
          </Button>
          <Button
            variant="ghost"
            disabled={disabled}
            onClick={handleKeepStored}
            data-testid={`cfg-secret-keep-${field.id}`}
          >
            {t('common.cancel')}
          </Button>
        </div>
      </div>
    );
  }

  return (
    <div className="secret-field-row" data-testid={`cfg-secret-field-${field.id}`}>
      <Input
        id={`cfg-${field.id}`}
        className="config-mono-input secret-field-input"
        value="••••••••"
        disabled
        aria-describedby={ariaDescribedBy}
        data-testid={`cfg-secret-masked-${field.id}`}
      />
      <div className="secret-field-actions">
        <Button
          ref={replaceButtonRef}
          disabled={disabled}
          onClick={handleStartReplace}
          data-testid={`cfg-secret-replace-${field.id}`}
        >
          {t('cfg.ice_replace')}
        </Button>
        <Button
          disabled={disabled}
          onClick={handleClearStored}
          data-testid={`cfg-secret-clear-${field.id}`}
        >
          {t('cfg.ice_clear')}
        </Button>
      </div>
    </div>
  );
};
