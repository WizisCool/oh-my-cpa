import React from 'react';
import { StackedColumns, type StackedBand, type StackedSeries } from '../../../shared/charts/StackedColumns';
import { useTheme } from '../../../shared/theme/ThemeContext';
import { useTokenDisplayStyle } from '../../../shared/types/tokenDisplayContext';
import type { CubeMetric } from '../../../shared/types/insightsCube';
import { formatShare } from '../../../shared/types/insightsFormat';
import { useInsightsFormat } from '../useInsightsFormat';

export interface InsightsHourChartProps {
  values: readonly number[];
  peakHours: ReadonlySet<number>;
  peakLabel: string;
  metric: CubeMetric;
  label: string;
}

const HOURS = Array.from({ length: 24 }, (_, hour) => hour);
const HOUR_LABELS = HOURS.map((hour) => `${String(hour).padStart(2, '0')}:00`);
const VISIBLE_TICKS = HOURS.filter((hour) => hour % 3 === 0);

function contiguousRuns(hours: ReadonlySet<number>): number[][] {
  const runs: number[][] = [];
  for (const hour of HOURS) {
    if (!hours.has(hour)) continue;
    const last = runs[runs.length - 1];
    if (last && last[last.length - 1] === hour - 1) last.push(hour);
    else runs.push([hour]);
  }
  return runs;
}

/**
 * The day's shape, one column per hour. The peak hours stand in full colour inside a marked band and
 * the rest step back until one is read.
 */
const InsightsHourChartView: React.FC<InsightsHourChartProps> = ({
  values,
  peakHours,
  peakLabel,
  metric,
  label,
}) => {
  const { theme } = useTheme();
  const { style } = useTokenDisplayStyle();
  const { formatMetric, formatMetricExact } = useInsightsFormat();
  const ink = theme.palette.series[0] ?? theme.palette.accent;

  const total = React.useMemo(() => values.reduce((sum, v) => sum + v, 0), [values]);
  const columns = React.useMemo(() => HOURS.map((hour) => [values[hour] ?? 0]), [values]);
  const series = React.useMemo<StackedSeries[]>(() => [{ id: 'value', key: 'value', color: ink }], [ink]);
  const restHours = React.useMemo(() => new Set(HOURS.filter((hour) => !peakHours.has(hour))), [peakHours]);
  const bands = React.useMemo<StackedBand[]>(() => {
    const runs = contiguousRuns(peakHours);
    const longest = runs.reduce<number[]>((best, run) => (run.length > best.length ? run : best), []);
    return runs.map((run) => ({ from: run[0]!, to: run[run.length - 1]!, label: run === longest ? peakLabel : undefined }));
  }, [peakHours, peakLabel]);

  return (
    <StackedColumns
      data-testid="insights-hour-chart"
      series={series}
      values={columns}
      label={label}
      tickIndices={VISIBLE_TICKS}
      tickLabel={(hour) => HOUR_LABELS[hour] ?? ''}
      formatValue={(value) => formatMetric(metric, value, style)}
      restColumns={restHours}
      bands={bands}
      height={200}
      readout={(hour) => {
        const value = values[hour] ?? 0;
        const display = formatMetric(metric, value, style);
        const exact = formatMetricExact(metric, value);
        return {
          heading: `${HOUR_LABELS[hour]} – ${HOUR_LABELS[(hour + 1) % 24]}`,
          rows: [
            {
              color: ink,
              value: display,
              share: formatShare(total > 0 ? value / total : null),
              note: exact && exact !== display ? exact : undefined,
            },
          ],
        };
      }}
    />
  );
};

export const InsightsHourChart = React.memo(InsightsHourChartView);
InsightsHourChart.displayName = 'InsightsHourChart';
export default InsightsHourChart;
