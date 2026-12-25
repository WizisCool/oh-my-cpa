import React from 'react';
import { useMorphedProps } from '../../../shared/charts/useChartMorph';
import {
  CartesianGrid,
  ComposedChart,
  Line,
  ReferenceArea,
  XAxis,
  YAxis,
} from 'recharts';
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from '@/shared/components/ui/chart';
import { useDirection } from '@/shared/components/ui/direction';
import { BucketBrush } from '../../../shared/charts/BucketBrush';
import { StackedColumns, type StackedReadout, type StackedSeries } from '../../../shared/charts/StackedColumns';
import { evenTickIndices } from '../../../shared/charts/stackedColumnsLayout';
import dayjs from '../../../shared/utils/time';
import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import { useT } from '../../../shared/i18n';
import { useTheme } from '../../../shared/theme/ThemeContext';
import { useTokenDisplayStyle } from '../../../shared/types/tokenDisplayContext';
import type { InsightsBucket } from '../../../shared/types/insights';
import { isAdditiveMetric, type CubeMetric, type InsightsDimension, type TrendGroup } from '../../../shared/types/insightsCube';
import { formatShare } from '../../../shared/types/insightsFormat';
import { useInsightsFormat } from '../useInsightsFormat';

export interface InsightsTrendChartProps {
  bucketStarts: readonly number[];
  bucket: InsightsBucket;
  /** What the series are, so a drawing of another grouping is never read as the same bars. */
  groupingDimension: InsightsDimension | null;
  groups: readonly TrendGroup[];
  tooltipGroups: readonly TrendGroup[];
  totals: ReadonlyArray<number | null>;
  totalSamples: readonly number[];
  colorOf: (id: string) => string;
  labelOf: (id: string) => string;
  metric: CubeMetric;
  showTotal: boolean;
  onSelectGroup: (id: string | null) => void;
  totalLabel: string;
  label: string;
  onBrush?: (fromIndex: number, toIndex: number) => void;
  height?: number;
}

const TOTAL_SERIES_KEY = '__total_series__';
const LOW_SAMPLE_REQUESTS = 5;

const LABEL_FORMATS: Record<InsightsBucket, string> = {
  hour: 'HH:mm',
  day: 'MM-DD',
  week: 'MM-DD',
  month: 'YYYY-MM',
};

const TOOLTIP_FORMATS: Record<InsightsBucket, string> = {
  hour: 'MM-DD HH:mm',
  day: 'YYYY-MM-DD',
  week: 'YYYY-MM-DD',
  month: 'YYYY-MM',
};

function seriesKey(id: string): string {
  return `s:${id}`;
}

/**
 * The one readout both drawings give a bucket: the series that moved in it, then the bucket's total.
 * It names every contributor, the ones folded into the remainder included; a reading of the drawn
 * remainder itself lists the drawn series instead, so that segment has a row of its own and nothing
 * is counted twice.
 */
function useBucketReadout({ bucketStarts, bucket, groups, tooltipGroups, totals, totalSamples, colorOf, labelOf, metric, showTotal, totalLabel }: InsightsTrendChartProps) {
  const t = useT();
  const { theme } = useTheme();
  const { style } = useTokenDisplayStyle();
  const { formatMetric } = useInsightsFormat();
  const isAdditive = isAdditiveMetric(metric);

  const sampleNote = React.useCallback(
    (sample: number) => {
      if (isAdditive || sample <= 0) return undefined;
      return t('insights.sample_note', { n: formatMetric('requests', sample, style) });
    },
    [formatMetric, isAdditive, style, t],
  );

  return (idx: number, seriesId: string | null = null): StackedReadout => {
    const isDrawnOnly = seriesId !== null
      && !tooltipGroups.some((group) => group.id === seriesId)
      && groups.some((group) => group.id === seriesId);
    const contributors = isDrawnOnly ? groups : tooltipGroups;
    const heading = dayjs(bucketStarts[idx]).format(TOOLTIP_FORMATS[bucket]);
    const total = totals[idx] ?? null;
    if (total === null) return { heading, rows: [{ value: t('insights.no_requests_bucket') }] };

    const contributorRows = contributors
      .filter((group) => {
        const val = group.values[idx];
        return val !== null && val !== undefined && val !== 0;
      })
      .map((group) => {
        const val = group.values[idx]!;
        return {
          key: group.id,
          name: labelOf(group.id),
          color: colorOf(group.id),
          value: formatMetric(metric, val, style),
          share: isAdditive && contributors.length > 1 ? formatShare(total > 0 ? val / total : null) : undefined,
          note: sampleNote(group.samples[idx] ?? 0),
        };
      });

    return {
      heading,
      rows: [
        ...contributorRows,
        {
          key: TOTAL_SERIES_KEY,
          name: totalLabel,
          color: showTotal ? theme.palette.muted : undefined,
          indicator: showTotal ? 'dashed' : 'dot',
          value: formatMetric(metric, total, style),
          note: sampleNote(totalSamples[idx] ?? 0),
          isTotal: contributorRows.length > 0,
        },
      ],
    };
  };
}

function useRenderedSeriesNames({ groups, labelOf, showTotal, totalLabel }: InsightsTrendChartProps): string {
  return React.useMemo(
    () => JSON.stringify([...groups.map((group) => labelOf(group.id)), ...(showTotal ? [totalLabel] : [])]),
    [groups, labelOf, showTotal, totalLabel],
  );
}

/**
 * An additive metric stacks its groups per bucket. The segments are keyed by group, so picking one
 * out of the stack slides it to the baseline while the others leave, and a poll eases every column to
 * its revision.
 */
const InsightsTrendColumns: React.FC<InsightsTrendChartProps> = (props) => {
  const { bucketStarts, bucket, groups, colorOf, metric, onSelectGroup, label, onBrush, height = 280 } = props;
  useTimeZone();
  const { style } = useTokenDisplayStyle();
  const { formatMetric } = useInsightsFormat();
  const readout = useBucketReadout(props);
  const seriesNames = useRenderedSeriesNames(props);

  const series = React.useMemo<StackedSeries[]>(
    () => groups.map((group) => ({ id: group.id, key: group.id, color: colorOf(group.id) })),
    [colorOf, groups],
  );
  const values = React.useMemo(
    () => bucketStarts.map((_, idx) => groups.map((group) => group.values[idx] ?? 0)),
    [bucketStarts, groups],
  );
  const tickIndices = React.useMemo(() => evenTickIndices(bucketStarts.length, height < 250 ? 4 : 8), [bucketStarts.length, height]);

  return (
    <StackedColumns
      data-testid="insights-trend-chart"
      data-series={seriesNames}
      series={series}
      values={values}
      label={label}
      tickIndices={tickIndices}
      tickLabel={(idx) => dayjs(bucketStarts[idx]).format(LABEL_FORMATS[bucket])}
      readout={readout}
      formatValue={(value) => formatMetric(metric, value, style)}
      onPickSeries={onSelectGroup}
      onClear={() => onSelectGroup(null)}
      onBrush={onBrush}
      height={height}
    />
  );
};

/** A measured average (latency) cannot be stacked, so each group is a line and the selection a dashed one. */
const InsightsTrendLinesView: React.FC<InsightsTrendChartProps> = (props) => {
  const {
    bucketStarts,
    bucket,
    groups,
    totals,
    totalSamples,
    colorOf,
    labelOf,
    metric,
    showTotal,
    onSelectGroup,
    totalLabel,
    label,
    onBrush,
    height = 280,
  } = props;
  useTimeZone();
  const direction = useDirection();
  const t = useT();
  const { theme } = useTheme();
  const { style } = useTokenDisplayStyle();
  const { formatMetric } = useInsightsFormat();
  const readout = useBucketReadout(props);
  const seriesNames = useRenderedSeriesNames(props);

  const didInteractSeriesRef = React.useRef(false);

  const categories = React.useMemo(
    () => bucketStarts.map((start) => dayjs(start).format(LABEL_FORMATS[bucket])),
    [bucket, bucketStarts],
  );

  const data = React.useMemo(
    () =>
      bucketStarts.map((start, index) => {
        const row: Record<string, string | number | null> = {
          bucketIndex: index,
          category: categories[index] ?? '',
          start,
          [TOTAL_SERIES_KEY]: totals[index] ?? null,
        };
        for (const group of groups) {
          row[seriesKey(group.id)] = group.values[index] ?? null;
        }
        return row;
      }),
    [bucketStarts, categories, groups, totals],
  );

  const config = React.useMemo<ChartConfig>(() => {
    const out: ChartConfig = {};
    for (const group of groups) {
      out[seriesKey(group.id)] = { label: labelOf(group.id), color: colorOf(group.id) };
    }
    if (showTotal) {
      out[TOTAL_SERIES_KEY] = { label: totalLabel, color: theme.palette.muted };
    }
    return out;
  }, [colorOf, groups, labelOf, showTotal, theme.palette.muted, totalLabel]);

  const noUsageRuns = React.useMemo(() => {
    const runs: number[][] = [];
    for (let idx = 0; idx < totalSamples.length; idx += 1) {
      if ((totalSamples[idx] ?? 0) > 0) continue;
      const last = runs.at(-1);
      if (last && last.at(-1) === idx - 1) last.push(idx);
      else runs.push([idx]);
    }
    return runs;
  }, [totalSamples]);

  const longestQuietRun = React.useMemo(
    () => noUsageRuns.reduce<number[]>((best, run) => (run.length > best.length ? run : best), []),
    [noUsageRuns],
  );

  return (
    <ChartContainer
      config={config}
      role="img"
      aria-label={label}
      data-testid="insights-trend-chart"
      data-series={seriesNames}
      style={{ height }}
      initialDimension={{ width: 760, height }}
      onClick={() => {
        if (didInteractSeriesRef.current) {
          didInteractSeriesRef.current = false;
          return;
        }
        onSelectGroup(null);
      }}
    >
      <ComposedChart
        data={data}
        margin={direction === 'rtl' ? { top: 14, right: 4, bottom: 4, left: 12 } : { top: 14, right: 12, bottom: 4, left: 4 }}
      >
        <CartesianGrid vertical={false} />
        <XAxis
          reversed={direction === 'rtl'}
          dataKey="bucketIndex"
          // Bands, so the brush reads the plot as equal bucket bands rather than a point scale.
          scale="band"
          tickLine={false}
          axisLine={false}
          tickMargin={6}
          minTickGap={24}
          tickFormatter={(idx: number) => categories[idx] ?? ''}
        />
        <YAxis
          orientation={direction === 'rtl' ? 'right' : 'left'}
          width={56}
          tickCount={4}
          tickLine={false}
          axisLine={false}
          tickFormatter={(v: number) => formatMetric(metric, v, style)}
        />
        {noUsageRuns.map((run) =>
          run.length > 0 ? (
            <ReferenceArea
              key={run[0]}
              x1={run[0]}
              x2={run.at(-1)}
              fill={theme.palette.hover}
              fillOpacity={0.55}
              label={
                run === longestQuietRun
                  ? { value: t('insights.no_requests_bucket'), position: 'insideTop', fill: theme.palette.fg2 }
                  : undefined
              }
            />
          ) : null,
        )}
        <ChartTooltip
          isPinnedTop
          content={
            <ChartTooltipContent
              buildRows={(payload) => {
                const entry = payload[0]?.payload as { bucketIndex: number } | undefined;
                return entry ? readout(entry.bucketIndex) : null;
              }}
            />
          }
        />
        {groups.map((group) => {
          const key = seriesKey(group.id);
          const color = colorOf(group.id);
          return (
            <Line
              key={group.id}
              type="monotone"
              dataKey={key}
              name={labelOf(group.id)}
              stroke={color}
              strokeWidth={showTotal ? 1.5 : 1.75}
              strokeOpacity={showTotal ? 0.72 : 1}
              connectNulls={false}
              dot={(dotProps) => {
                const { cx, cy, index, value } = dotProps as {
                  cx?: number;
                  cy?: number;
                  index?: number;
                  value?: number | null;
                };
                if (cx === undefined || cy === undefined || value === null || value === undefined) {
                  return <g key={`empty-${index}`} />;
                }
                const isThin = (group.samples[index ?? 0] ?? 0) < LOW_SAMPLE_REQUESTS;
                return (
                  <circle
                    key={`dot-${index}`}
                    cx={cx}
                    cy={cy}
                    r={isThin ? 2.5 : 2.25}
                    fill={isThin ? 'var(--bg)' : color}
                    stroke={color}
                    strokeWidth={isThin ? 1.25 : 0}
                  />
                );
              }}
              activeDot={{
                r: 3.5,
                fill: color,
                strokeWidth: 0,
                onClick: () => {
                  didInteractSeriesRef.current = true;
                  onSelectGroup(group.id);
                },
              }}
              onClick={() => {
                didInteractSeriesRef.current = true;
                onSelectGroup(group.id);
              }}
              isAnimationActive={false}
            />
          );
        })}
        {showTotal && (
          <Line
            type="monotone"
            dataKey={TOTAL_SERIES_KEY}
            name={totalLabel}
            stroke={theme.palette.muted}
            strokeDasharray="4 3"
            strokeWidth={1.35}
            dot={false}
            connectNulls={false}
            isAnimationActive={false}
          />
        )}
        {onBrush && <BucketBrush bucketCount={data.length} onBrush={onBrush} reversed={direction === 'rtl'} />}
      </ComposedChart>
    </ChartContainer>
  );
};

/**
 * The lines take their props through `useChartMorph`: a new dataset is one render of the marks inside
 * a compositor cross-fade, never a library tween that re-renders every SVG mark on every frame.
 */
const InsightsTrendLinesPlot = React.memo(InsightsTrendLinesView);
const InsightsTrendLines: React.FC<InsightsTrendChartProps> = (props) => {
  const { shown, scopeRef } = useMorphedProps(props);
  return (
    <div ref={scopeRef} className="omc-chart-morph">
      <InsightsTrendLinesPlot {...shown} />
    </div>
  );
};

export const InsightsTrendChart = React.memo<InsightsTrendChartProps>((props) =>
  isAdditiveMetric(props.metric) ? <InsightsTrendColumns {...props} /> : <InsightsTrendLines {...props} />,
);
InsightsTrendChart.displayName = 'InsightsTrendChart';
export default InsightsTrendChart;
