import React from 'react';
import { useT } from '../../../shared/i18n';
import {
  AUTO_PAUSE_DEFAULT_REMAINING_PERCENT,
  AUTO_PAUSE_MAX_REMAINING_PERCENT,
  AUTO_PAUSE_MIN_REMAINING_PERCENT,
} from '../../../shared/types/quotaAutoPause';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { Switch } from '../../../shared/components/common/Switch';
import styles from './AutoPauseRules.module.css';

export interface AutoPauseRuleValues {
  /** Remaining percent that stops scheduling; `null` leaves the window unpaused. */
  fiveHour: number | null;
  weekly: number | null;
  monthly: number | null;
}

export const EMPTY_AUTO_PAUSE_RULES: AutoPauseRuleValues = { fiveHour: null, weekly: null, monthly: null };

interface AutoPauseRulesProps {
  value: AutoPauseRuleValues;
  onChange: (next: AutoPauseRuleValues) => void;
  /**
   * The threshold each window had when it was switched off, restored when it is switched back on.
   * The owner keeps it beside its draft so it outlives the drawer body, which unmounts on close.
   */
  remembered: AutoPauseRuleValues;
  onRememberedChange: (next: AutoPauseRuleValues) => void;
  /** Where a window with nothing remembered starts, such as the global rule a credential inherits. */
  fallback?: AutoPauseRuleValues;
  disabled?: boolean;
  idPrefix: string;
  testIdPrefix?: string;
}

interface RuleRowProps {
  id: string;
  label: string;
  value: number | null;
  onChange: (next: number | null) => void;
  /** The value switching the window on restores. */
  restoreValue: number;
  onRemember: (value: number) => void;
  disabled?: boolean;
  testId?: string;
}

const RuleRow: React.FC<RuleRowProps> = ({ id, label, value, onChange, restoreValue, onRemember, disabled, testId }) => {
  const t = useT();
  const isEnabled = value !== null;

  const [before, after = ''] = t('auto_pause.rule').split('{value}');

  return (
    <div className={styles['row']} data-enabled={isEnabled || undefined}>
      <div className={styles['head']}>
        <label id={`${id}-label`} className={styles['label']} htmlFor={`${id}-switch`}>{label}</label>
        <Switch
          id={`${id}-switch`}
          size="small"
          checked={isEnabled}
          disabled={disabled}
          onChange={(checked) => {
            if (!checked && value !== null) onRemember(value);
            onChange(checked ? restoreValue : null);
          }}
          data-testid={testId ? `${testId}-switch` : undefined}
        />
      </div>
      {isEnabled && (
        <div className={styles['rule']}>
          {before.trim() && <span id={`${id}-rule`}>{before.trim()}</span>}
          <NumberInput
            id={id}
            aria-labelledby={before.trim() ? `${id}-label ${id}-rule` : `${id}-label`}
            size="sm"
            className={styles['input']}
            min={AUTO_PAUSE_MIN_REMAINING_PERCENT}
            max={AUTO_PAUSE_MAX_REMAINING_PERCENT}
            precision={0}
            suffix="%"
            value={value}
            disabled={disabled}
            // Clearing the field keeps the last threshold; the switch is what turns a window off.
            onChange={(next) => {
              if (next !== null && Number.isFinite(next)) onChange(Math.round(next));
            }}
            data-testid={testId ? `${testId}-input` : undefined}
          />
          {after.trim() && <span>{after.trim()}</span>}
        </div>
      )}
    </div>
  );
};

/** The 5-hour, weekly, and monthly auto-pause rules, each a switch and a remaining-quota threshold. */
export const AutoPauseRules: React.FC<AutoPauseRulesProps> = ({
  value,
  onChange,
  remembered,
  onRememberedChange,
  fallback,
  disabled,
  idPrefix,
  testIdPrefix,
}) => {
  const t = useT();
  const restoreValue = (window: keyof AutoPauseRuleValues) => (
    remembered[window] ?? fallback?.[window] ?? AUTO_PAUSE_DEFAULT_REMAINING_PERCENT
  );
  return (
    <div className={styles['rules']}>
      <RuleRow
        id={`${idPrefix}-five-hour`}
        label={t('auto_pause.five_hour_label')}
        value={value.fiveHour}
        disabled={disabled}
        onChange={(fiveHour) => onChange({ ...value, fiveHour })}
        restoreValue={restoreValue('fiveHour')}
        onRemember={(fiveHour) => onRememberedChange({ ...remembered, fiveHour })}
        testId={testIdPrefix ? `${testIdPrefix}-five-hour` : undefined}
      />
      <RuleRow
        id={`${idPrefix}-weekly`}
        label={t('auto_pause.weekly_label')}
        value={value.weekly}
        disabled={disabled}
        onChange={(weekly) => onChange({ ...value, weekly })}
        restoreValue={restoreValue('weekly')}
        onRemember={(weekly) => onRememberedChange({ ...remembered, weekly })}
        testId={testIdPrefix ? `${testIdPrefix}-weekly` : undefined}
      />
      <RuleRow
        id={`${idPrefix}-monthly`}
        label={t('auto_pause.monthly_label')}
        value={value.monthly}
        disabled={disabled}
        onChange={(monthly) => onChange({ ...value, monthly })}
        restoreValue={restoreValue('monthly')}
        onRemember={(monthly) => onRememberedChange({ ...remembered, monthly })}
        testId={testIdPrefix ? `${testIdPrefix}-monthly` : undefined}
      />
    </div>
  );
};
