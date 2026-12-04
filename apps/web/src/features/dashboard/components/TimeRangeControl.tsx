import React from 'react';
import dayjs from '../../../shared/utils/time';
import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import { useT } from '../../../shared/i18n';
import { TimeRangePicker } from '../../../shared/components/common/timeRange/TimeRangePicker';
import { calendarPresetGroup, calendarPresetLabel } from '../../../shared/components/common/timeRange/presetGroups';
import { isCalendarPreset } from '../../../shared/types/calendarPresets';
import { DASHBOARD_SPAN_PRESETS, DEFAULT_DASHBOARD_RANGE, type DashboardPreset, type DashboardRange } from '../../../shared/types/dashboard';
import './dashboard.css';

/**
 * A day-granular window, written the way people read it: one date when the
 * range sits inside a single day, the repeated date dropped otherwise.
 */
function formatSpan(from: number, to: number): string {
  const start = dayjs(from);
  const end = dayjs(to);
  const stamp = start.format('MM-DD');
  return start.format('YYYY-MM-DD') === end.format('YYYY-MM-DD')
    ? stamp
    : `${stamp} – ${end.format('MM-DD')}`;
}

/** How the dashboard names a preset: a calendar unit by its own name, a span as "last …". */
export function dashboardPresetLabel(t: ReturnType<typeof useT>, preset: DashboardPreset): string {
  return isCalendarPreset(preset) ? calendarPresetLabel(t, preset) : t(`dash.range.${preset}`);
}

interface TimeRangeControlProps {
  range: DashboardRange;
  onChange: (range: DashboardRange) => void;
  /** False until the stored window has been read; the trigger then shows it inertly. */
  isDisabled?: boolean;
}

/**
 * TimeRangeControl is the dashboard's window picker.
 *
 * The dashboard reads trends, so its custom range is whole days: a picked end means
 * *through* that day, and an end left to track the present keeps the newest bucket arriving
 * the way a preset does.
 */
const TimeRangeControlView: React.FC<TimeRangeControlProps> = ({ range, onChange, isDisabled }) => {
  useTimeZone();
  const t = useT();
  const label = range.from !== undefined
    ? (typeof range.to === 'number'
      ? formatSpan(range.from, range.to)
      : `${dayjs(range.from).format('MM-DD')} – ${t('dash.range.until_now')}`)
    : dashboardPresetLabel(t, range.preset ?? DEFAULT_DASHBOARD_RANGE.preset!);
  const groups = React.useMemo(
    () => [
      calendarPresetGroup(t),
      {
        key: 'recent',
        label: t('time_range.quick'),
        presets: DASHBOARD_SPAN_PRESETS.map((preset) => ({ key: preset, label: t(`dash.range.${preset}`) })),
      },
    ],
    [t],
  );

  return (
    <TimeRangePicker
      className="range-trigger"
      placement="bottomRight"
      granularity="day"
      preset={range.preset}
      from={range.from}
      to={range.to}
      groups={groups}
      label={label}
      isDisabled={isDisabled}
      onPresetChange={(preset) => onChange({ preset: preset as DashboardPreset })}
      onRangeChange={(from, to) => onChange({ from, to })}
    />
  );
};

/**
 * Memoised because its page re-renders far more often than the window changes - the
 * dashboard on every frame of a rolling readout - and the picker's panel is a calendar's
 * worth of elements that none of those renders can alter.
 */
export const TimeRangeControl = React.memo(TimeRangeControlView);
