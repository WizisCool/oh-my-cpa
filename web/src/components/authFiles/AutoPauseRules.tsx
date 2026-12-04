import React from 'react';
import { useT } from '../../i18n';
import {
  AUTO_PAUSE_DEFAULT_REMAINING_PERCENT,
  AUTO_PAUSE_MAX_REMAINING_PERCENT,
  AUTO_PAUSE_MIN_REMAINING_PERCENT,
} from '../../types/quotaAutoPause';
import { NumberInput } from '../common/NumberInput';
import { Switch } from '../common/Switch';
import styles from './AutoPauseRules.module.css';

export interface AutoPauseRuleValues {
  /** Remaining percent that stops scheduling; `null` leaves the window unpaused. */
  fiveHour: number | null;
  weekly: number | null;
}

interface AutoPauseRulesProps {
  value: AutoPauseRuleValues;
  onChange: (next: AutoPauseRuleValues) => void;
  disabled?: boolean;
  idPrefix: string;
  testIdPrefix?: string;
}

interface RuleRowProps {
  id: string;
  label: string;
  value: number | null;
  onChange: (next: number | null) => void;
  disabled?: boolean;
  testId?: string;
}

const RuleRow: React.FC<RuleRowProps> = ({ id, label, value, onChange, disabled, testId }) => {
  const t = useT();
  const isEnabled = value !== null;
  // Re-enabling a window restores the value it had before it was switched off.
  const [lastValue, setLastValue] = React.useState(value ?? AUTO_PAUSE_DEFAULT_REMAINING_PERCENT);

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
            if (!checked && value !== null) setLastValue(value);
            onChange(checked ? lastValue : null);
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

/** The 5-hour and weekly auto-pause rules, each a switch and a remaining-quota threshold. */
export const AutoPauseRules: React.FC<AutoPauseRulesProps> = ({ value, onChange, disabled, idPrefix, testIdPrefix }) => {
  const t = useT();
  return (
    <div className={styles['card']}>
      <RuleRow
        id={`${idPrefix}-five-hour`}
        label={t('auto_pause.five_hour_label')}
        value={value.fiveHour}
        disabled={disabled}
        onChange={(fiveHour) => onChange({ ...value, fiveHour })}
        testId={testIdPrefix ? `${testIdPrefix}-five-hour` : undefined}
      />
      <RuleRow
        id={`${idPrefix}-weekly`}
        label={t('auto_pause.weekly_label')}
        value={value.weekly}
        disabled={disabled}
        onChange={(weekly) => onChange({ ...value, weekly })}
        testId={testIdPrefix ? `${testIdPrefix}-weekly` : undefined}
      />
    </div>
  );
};
