import { Select } from '@/shared/components/ui/select';
import { useT } from '../../../shared/i18n';

export interface IntervalSelectProps {
  label: string;
  unit: 'minute' | 'hour';
  /** The schedule in force; absent until it has been read. */
  value: number | undefined;
  presets: readonly number[];
  isDisabled?: boolean;
  onChange: (value: number) => void;
}

const MINUTES_PER_HOUR = 60;
const HOURS_PER_DAY = 24;

/**
 * How often something runs on its own, `0` meaning never. A value stored by other means - the
 * environment, the API - joins the presets, so the field never misstates the schedule in force.
 */
export function IntervalSelect({ label, unit, value, presets, isDisabled, onChange }: IntervalSelectProps) {
  const t = useT();
  const intervals = value === undefined || presets.includes(value)
    ? presets
    : [...presets, value].sort((left, right) => left - right);
  const describe = (amount: number) => {
    if (amount === 0) return t('omc.auto_refresh_off');
    if (unit === 'minute' && amount % MINUTES_PER_HOUR !== 0) return t('omc.auto_refresh_minutes', { n: amount });
    const hours = unit === 'minute' ? amount / MINUTES_PER_HOUR : amount;
    if (hours >= 2 * HOURS_PER_DAY && hours % HOURS_PER_DAY === 0) return t('omc.auto_refresh_days', { n: hours / HOURS_PER_DAY });
    return t('omc.auto_refresh_hours', { n: hours });
  };
  return (
    <Select<number>
      value={value}
      disabled={isDisabled || value === undefined}
      options={intervals.map((amount) => ({ value: amount, label: describe(amount) }))}
      onChange={onChange}
      aria-label={label}
      popupMatchSelectWidth={false}
    />
  );
}
