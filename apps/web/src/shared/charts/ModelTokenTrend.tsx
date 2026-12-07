import React from 'react';
import dayjs from '../utils/time';
import { useTimeZone } from '../utils/TimeZoneProvider';
import { useTheme } from '../theme/ThemeContext';
import { buildModelTrendColumns, buildModelTrendTooltipRows } from './modelTrendData';
import { seriesColorRange, seriesDomainKey } from './chartTheme';
import { useTokenDisplayStyle } from '../types/tokenDisplayContext';
import type { DashboardModelUsage } from '../types/dashboardModels';
import { StackedColumns, type StackedSeries } from './StackedColumns';
import { evenTickIndices } from './stackedColumnsLayout';

export interface ModelTokenTrendProps {
  groups: DashboardModelUsage[];
  focusedKey?: string | null;
  /** Names a group in the tooltip and the accessible label, the way the card's legend names it. */
  labelOf: (entry: { folded: boolean; model: string }) => string;
  /** The tooltip's last row: the whole bar, every model together. */
  totalLabel: string;
  tokenUnitLabel?: string;
  height?: number;
  onFocusGroup?: (key: string) => void;
  onClearFocus?: () => void;
}

const DAY_MS = 24 * 60 * 60 * 1000;

/**
 * The window's tokens per bucket, one stacked column each, split by the ranking the card's legend
 * shows. Segments are keyed by rank, so a regrouping or a poll re-divides each column in place - each
 * rank keeps its colour and only its share moves - rather than replacing the picture.
 */
export const ModelTokenTrend = React.memo<ModelTokenTrendProps>(function ModelTokenTrend({
  groups,
  focusedKey = null,
  labelOf: groupLabelOf,
  totalLabel,
  tokenUnitLabel = '',
  height,
  onFocusGroup,
  onClearFocus,
}) {
  useTimeZone();
  const { theme } = useTheme();
  const { style: tokenStyle } = useTokenDisplayStyle();

  const { buckets, values } = React.useMemo(() => buildModelTrendColumns(groups), [groups]);
  const domain = React.useMemo(() => groups.map(seriesDomainKey), [groups]);
  const range = React.useMemo(() => seriesColorRange(theme.palette, groups), [theme.palette, groups]);
  const series = React.useMemo<StackedSeries[]>(
    () => domain.map((id, rank) => ({ id, key: `rank:${rank}`, color: range[rank] ?? theme.palette.accent })),
    [domain, range, theme.palette.accent],
  );

  const labelOf = React.useCallback(
    (key: string) => groupLabelOf({ folded: key === 'folded', model: key.replace(/^model:/, '') }),
    [groupLabelOf],
  );
  const labelFormat = buckets.length > 1 && buckets.at(-1)! - buckets[0]! > DAY_MS ? 'MM-DD' : 'HH:mm';
  const tickIndices = React.useMemo(() => evenTickIndices(buckets.length, 4), [buckets.length]);

  const readout = (index: number) => {
    const column = values[index];
    if (!column) return null;
    const row: { total: number; [series: string]: number } = { total: 0 };
    domain.forEach((key, rank) => {
      row[key] = column[rank] ?? 0;
      row.total += column[rank] ?? 0;
    });
    return {
      heading: dayjs(buckets[index]).format('MM-DD HH:mm'),
      rows: buildModelTrendTooltipRows({ row, domain, range, labelOf, totalLabel, tokenUnitLabel, tokenStyle }),
    };
  };

  return (
    <div className="model-trend">
      <StackedColumns
        series={series}
        values={values}
        label={groups.map(groupLabelOf).join(', ')}
        tickIndices={tickIndices}
        tickLabel={(index) => dayjs(buckets[index]).format(labelFormat)}
        readout={readout}
        focusedId={focusedKey}
        onPickSeries={onFocusGroup}
        onClear={onClearFocus}
        height={height}
      />
    </div>
  );
});
