import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Segmented } from '@/shared/components/ui/segmented';
import { Select } from '@/shared/components/ui/select';
import { Panel } from '../../../shared/components/common/Panel';
import { PanelTitle } from '../../../shared/components/common/PanelTitle';
import { EmptyState } from '../../../shared/components/common/EmptyState';
import { ChartLegend } from '../../../shared/components/common/ChartLegend';
import { ResponsiveList } from '../../../shared/components/common/ResponsiveList';
import { SearchInput } from '../../../shared/components/common/SearchInput';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { isRecordBodyClick } from '../../../shared/components/common/recordClick';
import {
  ArrowDownOutlined, ArrowUpOutlined, BarChartOutlined, DashboardOutlined, TableOutlined,
} from '../../../shared/components/icons';
import { useTokenDisplayStyle } from '../../../shared/types/tokenDisplayContext';
import { formatTps } from '../../../shared/types/insightsFormat';
import { useInsightsFormat } from '../useInsightsFormat';
import { CacheRateText } from './RateText';
import { useColumnSort, type SortableColumn } from './useColumnSort';
import styles from '../insights.module.css';
import { useT } from '../../../shared/i18n';
import { useTheme } from '../../../shared/theme/ThemeContext';
import {
  anatomyAvgTps, anatomyCacheRate, buildMatrix, entityProfiles, filterRows, matrixCellKey, measuresAvgTtftMs, measuresPeakTps, metricValue, rankingMetric,
  type CubeRow, type EntityProfile, type InsightsCube, type InsightsDimension, type InsightsFilters, type CubeMetric,
} from '../../../shared/types/insightsCube';
import type { InsightsLabels } from '../../../shared/hooks/useInsightsLabels';
import type { CompositionSegment } from '../charts/InsightsCompositionChart';
import { LazyInsightsCompositionChart as InsightsCompositionChart } from '../../../shared/charts/lazyCharts';
import { MatrixTable } from './MatrixTable';
import { InsightsValue } from './InsightsValue';
import { PanelNarrowing } from './PanelNarrowing';

type CompositionView = 'chart' | 'table' | 'profile';

const ROW_LIMIT = 12;
const SEGMENT_LIMIT = 6;

interface KeyCompositionPanelProps {
  cube: InsightsCube;
  rows: readonly CubeRow[];
  columnDimension: InsightsDimension;
  metric: CubeMetric;
  labels: InsightsLabels;
  /** The page's filters; the load profile reads every one but the column dimension's. */
  filters: InsightsFilters;
  /** A phone has no width for a bar per key, so it offers the load profile and the table. */
  isPhone?: boolean;
  /** The keys and column values the page is narrowed to; the figure keeps the rest, stepped back. */
  selectedKeys: readonly string[];
  selectedColumns: readonly string[];
  /** A segment narrows to its key and column; a bar's remainder to the key alone. */
  onSelect: (keyId: string, columnId: string | null) => void;
  /** A legend entry narrows to its column value. */
  onSelectColumn: (columnId: string) => void;
  /** Opens a model's detail drawer from the load profile. */
  onOpenColumn?: (columnId: string) => void;
  /** Clears only the column dimension filter (for the load profile view). */
  onClearColumns?: () => void;
  onClear: () => void;
}

/**
 * Per-model load profile and key-by-model usage composition. Opens on the model load profile on
 * both desktop and mobile; the segmented control switches to the stacked composition chart
 * (desktop) or shaded key-by-model matrix.
 *
 * Each view reads every filter except its own dimensions, so narrowing to a model or key keeps the
 * rest stepped back on screen and the panel's head offers to clear them.
 */
export const KeyCompositionPanel: React.FC<KeyCompositionPanelProps> = React.memo(function KeyCompositionPanel({
  cube, rows, columnDimension, metric, labels, filters, isPhone = false, selectedKeys, selectedColumns, onSelect, onSelectColumn, onOpenColumn, onClearColumns, onClear,
}) {
  const t = useT();
  const { theme } = useTheme();
  const [chosenView, setView] = React.useState<CompositionView>('profile');
  const [modelSearch, setModelSearch] = React.useState('');
  const view: CompositionView = isPhone && chosenView === 'chart' ? 'profile' : chosenView;
  const partMetric = rankingMetric(metric);

  const chartMatrix = React.useMemo(
    () => (view === 'chart' ? buildMatrix(cube, rows, 'key', columnDimension, partMetric, ROW_LIMIT, SEGMENT_LIMIT) : null),
    [columnDimension, cube, partMetric, rows, view],
  );
  const profiles = React.useMemo(
    () => (view === 'profile' ? entityProfiles(cube, filterRows(cube, cube.rows, filters, columnDimension), columnDimension) : []),
    [columnDimension, cube, filters, view],
  );
  const modelNeedle = modelSearch.trim().toLowerCase();
  const filteredProfiles = React.useMemo(
    () => (modelNeedle
      ? profiles.filter((profile) =>
        `${labels.label(columnDimension, profile.id)} ${labels.detail(columnDimension, profile.id) ?? ''} ${profile.id}`.toLowerCase().includes(modelNeedle))
      : profiles),
    [columnDimension, labels, modelNeedle, profiles],
  );
  const tableMatrix = React.useMemo(
    () => (view === 'table' ? buildMatrix(cube, rows, 'key', columnDimension, metric, 20, 10) : null),
    [columnDimension, cube, metric, rows, view],
  );

  const composition = React.useMemo(() => {
    if (!chartMatrix) return null;
    const segments: CompositionSegment[] = chartMatrix.columnIds.map((id, index) => ({
      id, name: labels.label(columnDimension, id), color: theme.palette.series[index % theme.palette.series.length],
    }));
    const values = chartMatrix.columnIds.map((columnId) =>
      chartMatrix.rowIds.map((rowId) => chartMatrix.cells.get(matrixCellKey(rowId, columnId))?.value ?? 0));
    // What a key spent on models outside the top ones, so each bar's length is still the key's whole.
    const rest = chartMatrix.rowIds.map((rowId, row) => {
      const whole = metricValue(chartMatrix.rowTotals.get(rowId)!, partMetric) ?? 0;
      return Math.max(0, whole - values.reduce((sum, series) => sum + series[row], 0));
    });
    if (rest.some((value) => value > 0)) {
      segments.push({ id: null, name: t('insights.folded'), color: theme.palette.muted });
      values.push(rest);
    }
    return {
      rows: chartMatrix.rowIds.map((id) => ({ id, name: labels.label('key', id) })),
      segments,
      values,
    };
  }, [chartMatrix, columnDimension, labels, partMetric, t, theme.palette]);

  const columnName = t(`insights.dim.${columnDimension}`);
  const isNarrowed = selectedKeys.length > 0 || selectedColumns.length > 0;
  const isDimmed = React.useCallback((keyId: string, columnId: string | null) =>
    (selectedKeys.length > 0 && !selectedKeys.includes(keyId))
    || (selectedColumns.length > 0 && (columnId === null || !selectedColumns.includes(columnId))), [selectedColumns, selectedKeys]);

  // The model summary is per-model telemetry independent of the page's active volume metric, so its
  // title names the summary and its header omits the unrelated metric unit (e.g. "Token").
  const panelTitle = view === 'profile' ? t('insights.view_profile') : t('insights.composition_title');
  const profileCountLabel = modelNeedle && filteredProfiles.length !== profiles.length
    ? `${filteredProfiles.length} / ${profiles.length}`
    : t('insights.profile.count', { n: profiles.length });
  const titleMeta = view === 'profile' && selectedColumns.length === 0 && profiles.length > 0
    ? profileCountLabel
    : null;
  const headStatus = view === 'profile'
    ? (selectedColumns.length > 0 ? (
      <PanelNarrowing
        count={selectedColumns.length}
        unit={null}
        onClear={onClearColumns ?? onClear}
      />
    ) : null)
    : (
      <PanelNarrowing
        count={selectedKeys.length + selectedColumns.length}
        unit={t(`insights.metric.${view === 'chart' ? partMetric : metric}`)}
        onClear={onClear}
      />
    );
  const showDesktopProfileSearch = view === 'profile' && !isPhone && (profiles.length > 0 || modelSearch !== '');

  return (
    <Panel
      className={titleMeta === null ? undefined : styles['profile-panel']}
      data-testid="insights-matrix"
      title={(
        <PanelTitle
          meta={titleMeta}
          extra={(
            <>
              {headStatus}
              {showDesktopProfileSearch && (
                <SearchInput
                  size="sm"
                  value={modelSearch}
                  onChange={setModelSearch}
                  label={t('insights.profile.search')}
                  className={styles['profile-search']}
                />
              )}
              <Segmented
                size="sm"
                value={view}
                onChange={(next) => setView(next as CompositionView)}
                aria-label={t('insights.view_label')}
                options={isPhone ? [
                  // Touchscreens have no hover tooltips, so the phone toggle uses readable short labels
                  // with the default model summary on the leading side.
                  { value: 'profile', label: t('insights.view_profile_short'), title: t('insights.view_profile') },
                  { value: 'table', label: t('insights.view_matrix_short'), title: t('insights.view_table') },
                ] : [
                  { value: 'profile', icon: <DashboardOutlined />, title: t('insights.view_profile') },
                  { value: 'chart', icon: <BarChartOutlined />, title: t('insights.view_chart') },
                  { value: 'table', icon: <TableOutlined />, title: t('insights.view_table') },
                ]}
              />
            </>
          )}
        >
          {panelTitle}
        </PanelTitle>
      )}
    >
      {view === 'profile' ? (
        <ModelProfileTable
          profiles={filteredProfiles}
          totalCount={profiles.length}
          search={modelSearch}
          onSearch={setModelSearch}
          dimension={columnDimension}
          labels={labels}
          isPhone={isPhone}
          selectedIds={selectedColumns}
          onOpen={onOpenColumn}
        />
      ) : view === 'chart' ? (
        !chartMatrix || !composition || chartMatrix.rowIds.length === 0 ? (
          <EmptyState size="compact" title={t('insights.no_usage')} />
        ) : (
          <>
            <ChartLegend
              label={columnName}
              items={composition.segments.map((segment) => (segment.id === null
                ? { id: '\u0000rest', color: segment.color, content: <span>{segment.name}</span> }
                : {
                  id: segment.id,
                  color: segment.color,
                  content: <InsightsValue dimension={columnDimension} id={segment.id} labels={labels} />,
                  isPressed: selectedColumns.includes(segment.id),
                  isDimmed: selectedColumns.length > 0 && !selectedColumns.includes(segment.id),
                  onToggle: () => onSelectColumn(segment.id!),
                }))}
            />
            <React.Suspense fallback={<div className="chart-placeholder" style={{ height: 240 }} aria-hidden="true" />}>
              <InsightsCompositionChart
                rows={composition.rows}
                segments={composition.segments}
                values={composition.values}
                metric={partMetric}
                totalLabel={t('insights.total')}
                label={t('insights.composition_title')}
                isDimmed={isNarrowed ? isDimmed : undefined}
                onSelect={onSelect}
              />
            </React.Suspense>
          </>
        )
      ) : (
        <MatrixTable
          matrix={tableMatrix!}
          rowDimension="key"
          columnDimension={columnDimension}
          metric={metric}
          labels={labels}
          isDimmed={isNarrowed ? isDimmed : undefined}
          onSelectCell={(rowId, columnId) => onSelect(rowId, columnId)}
        />
      )}
    </Panel>
  );
});

const avgTps = (profile: EntityProfile) => anatomyAvgTps(profile.anatomy, profile.measures.latencySumMs);
const peakTps = (profile: EntityProfile) => measuresPeakTps(profile.measures);

const DEFAULT_PROFILE_SORT = { key: 'tokens', order: 'descending' } as const;

type PhoneFact = 'requests' | 'tokens' | 'cost' | 'ttft' | 'tps' | 'peak_tps';

/**
 * The two quiet facts beside the metric a phone row is read by: how much traffic it rests on, under
 * the name, and the figure that explains it, under the metric. The rest is in the model's detail.
 */
const PHONE_COMPANIONS: Record<string, readonly [PhoneFact, PhoneFact]> = {
  tokens: ['requests', 'cost'],
  requests: ['tokens', 'cost'],
  cache: ['requests', 'tokens'],
  cost: ['requests', 'tokens'],
  ttft: ['requests', 'tps'],
  tps: ['requests', 'peak_tps'],
  peak_tps: ['requests', 'ttft'],
};

/**
 * How each model performs across the selected slice: traffic volume (total tokens and requests),
 * cache efficiency, spend, responsiveness (average TTFT), and output throughput (average and peak TPS).
 */
function ModelProfileTable({ profiles, totalCount, search, onSearch, dimension, labels, isPhone, selectedIds, onOpen }: {
  profiles: readonly EntityProfile[];
  totalCount: number;
  search: string;
  onSearch: (value: string) => void;
  dimension: InsightsDimension;
  labels: InsightsLabels;
  isPhone: boolean;
  selectedIds: readonly string[];
  onOpen?: (id: string) => void;
}) {
  const t = useT();
  const { style } = useTokenDisplayStyle();
  const { formatMetric, formatMetricExact } = useInsightsFormat();
  const columns = React.useMemo<SortableColumn<EntityProfile>[]>(() => [
    {
      key: 'name',
      title: t(`insights.dim.${dimension}`),
      defaultOrder: 'ascending',
      sortValue: (profile) => labels.label(dimension, profile.id),
      render: (_, profile) => (onOpen ? (
        <button type="button" className={styles['key-name']} onClick={() => onOpen(profile.id)}>
          <InsightsValue dimension={dimension} id={profile.id} labels={labels} />
        </button>
      ) : (
        <InsightsValue dimension={dimension} id={profile.id} labels={labels} />
      )),
    },
    {
      key: 'tokens', title: t('insights.metric.tokens'), align: 'right', sortValue: (profile) => profile.measures.totalTokens,
      render: (_, profile) => (
        <span data-tip={formatMetricExact('tokens', profile.measures.totalTokens)}>
          {formatMetric('tokens', profile.measures.totalTokens, style)}
        </span>
      ),
    },
    { key: 'requests', title: t('insights.metric.requests'), align: 'right', sortValue: (profile) => profile.measures.requests, render: (_, profile) => formatMetric('requests', profile.measures.requests, style) },
    { key: 'cache', title: t('insights.profile.cache_hit_rate'), align: 'right', sortValue: (profile) => anatomyCacheRate(profile.anatomy), render: (_, profile) => <CacheRateText rate={anatomyCacheRate(profile.anatomy)} /> },
    {
      key: 'cost', title: t('insights.profile.cost'), align: 'right', sortValue: (profile) => metricValue(profile.measures, 'cost'),
      render: (_, profile) => {
        const value = metricValue(profile.measures, 'cost');
        return value === null ? <span className={styles['is-muted']}>—</span> : formatMetric('cost', value, style);
      },
    },
    {
      key: 'ttft', title: t('insights.profile.avg_ttft'), align: 'right', sortValue: (profile) => measuresAvgTtftMs(profile.measures),
      render: (_, profile) => {
        const value = measuresAvgTtftMs(profile.measures);
        return value === null ? <span className={styles['is-muted']}>—</span> : <span className={styles['profile-ttft']}>{formatMetric('latency', value, style)}</span>;
      },
    },
    {
      key: 'tps', title: t('insights.profile.avg_tps'), align: 'right', sortValue: avgTps,
      render: (_, profile) => {
        const tps = avgTps(profile);
        return tps === null ? <span className={styles['is-muted']}>—</span> : formatTps(tps);
      },
    },
    {
      key: 'peak_tps', title: t('insights.profile.peak_tps'), align: 'right', sortValue: peakTps,
      render: (_, profile) => {
        const tps = peakTps(profile);
        return tps === null ? <span className={styles['is-muted']}>—</span> : formatTps(tps);
      },
    },
  ], [dimension, formatMetric, formatMetricExact, labels, onOpen, style, t]);
  const sorted = useColumnSort(columns, profiles, { defaultSort: DEFAULT_PROFILE_SORT });
  const activeSortKey = sorted.sortKey === null ? DEFAULT_PROFILE_SORT.key : String(sorted.sortKey);
  const isAscending = sorted.sortOrder === 'ascending';
  const sortOptions = React.useMemo(
    () => columns.filter((column) => column.sortValue).map((column) => ({ value: String(column.key), label: column.title as string })),
    [columns],
  );

  // Sorted by name, a phone row still reads by its tokens.
  const phoneMetric = activeSortKey in PHONE_COMPANIONS ? activeSortKey : DEFAULT_PROFILE_SORT.key;
  const phoneMetricName = sortOptions.find((option) => option.value === phoneMetric)?.label;

  /** One quiet fact as a phrase that names itself, or null where the model has no reading. */
  const phoneFact = (profile: EntityProfile, key: PhoneFact): string | null => {
    switch (key) {
      case 'requests':
        return t('trends.tile.requests', { n: profile.measures.requests });
      case 'tokens':
        return t('keys.usage_tokens', { n: formatMetric('tokens', profile.measures.totalTokens, style) });
      case 'cost': {
        const cost = metricValue(profile.measures, 'cost');
        return cost === null ? null : formatMetric('cost', cost, style);
      }
      case 'ttft': {
        const ttft = measuresAvgTtftMs(profile.measures);
        return ttft === null ? null : t('insights.profile.ttft_value', { value: formatMetric('latency', ttft, style) });
      }
      case 'tps': {
        const tps = avgTps(profile);
        return tps === null ? null : formatTps(tps);
      }
      case 'peak_tps': {
        const tps = peakTps(profile);
        return tps === null ? null : t('insights.profile.peak_value', { value: formatTps(tps) });
      }
    }
  };

  const renderPhoneCard = (profile: EntityProfile, cell: (columnKey: string) => React.ReactNode) => {
    const isSelected = selectedIds.includes(profile.id);
    const isDimmed = selectedIds.length > 0 && !isSelected;
    const [underName, underFigure] = PHONE_COMPANIONS[phoneMetric]!;
    const name = labels.label(dimension, profile.id);
    return (
      <article
        className={cn(styles['profile-card'], onOpen && styles['profile-card-interactive'])}
        data-testid="phone-row"
        data-selected={isSelected || undefined}
        data-dimmed={isDimmed ? 'true' : undefined}
        onClick={onOpen ? (event) => {
          if (isRecordBodyClick(event)) onOpen(profile.id);
        } : undefined}
      >
        <span className={styles['profile-card-mark']} aria-hidden="true">{labels.mark(dimension, profile.id)}</span>
        <div className={styles['profile-card-side']}>
          {onOpen ? (
            <button type="button" className={styles['profile-card-name']} data-tip={profile.id} onClick={() => onOpen(profile.id)}>{name}</button>
          ) : (
            <span className={styles['profile-card-name']} data-tip={profile.id}>{name}</span>
          )}
          <span className={styles['profile-card-note']}>{phoneFact(profile, underName)}</span>
        </div>
        <div className={styles['profile-card-side']}>
          <span className={styles['profile-card-figure']}>
            <span className="sr-only">{phoneMetricName} </span>
            {cell(phoneMetric)}
          </span>
          <span className={styles['profile-card-note']}>{phoneFact(profile, underFigure)}</span>
        </div>
      </article>
    );
  };

  return (
    <>
      <div role="status" className="sr-only">{sorted.statusText}</div>
      {isPhone && (totalCount > 0 || search !== '') && (
        // A phone row has no column headers to click. The select chooses the metric the rows are read
        // and ordered by, and stands with its direction beside the search, on one line.
        <div className={styles['profile-toolbar']}>
          <SearchInput
            size="sm"
            value={search}
            onChange={onSearch}
            label={t('insights.profile.search')}
            className={styles['profile-toolbar-search']}
          />
          <Select
            size="sm"
            className={styles['profile-sort-select']}
            popupMatchSelectWidth={false}
            aria-label={t('insights.sort_label')}
            value={activeSortKey}
            options={sortOptions}
            onChange={(key: string) => sorted.sortBy(key)}
          />
          <ToolButton
            size="sm"
            icon={isAscending ? <ArrowUpOutlined /> : <ArrowDownOutlined />}
            label={t(isAscending ? 'insights.sort_desc' : 'insights.sort_asc')}
            onClick={() => sorted.sortBy(activeSortKey, isAscending ? 'descending' : 'ascending')}
          />
        </div>
      )}
      <ResponsiveList<EntityProfile>
        columns={isPhone ? columns : sorted.columns}
        dataSource={sorted.data}
        rowKey="id"
        isLoading={false}
        emptyText={totalCount > 0 ? t('insights.filter_no_values') : t('insights.no_usage')}
        pageSize={isPhone ? 8 : 20}
        pageResetKey={`${search.trim().toLowerCase()}|${String(sorted.sortKey)}|${sorted.sortOrder}`}
        isFilterAnimated
        phone={{ render: renderPhoneCard }}
        tableProps={{
          size: 'sm',
          className: styles['key-table'],
          onRow: (profile) => {
            const isSelected = selectedIds.includes(profile.id);
            const isDimmed = selectedIds.length > 0 && !isSelected;
            return {
              onClick: onOpen ? (event) => {
                if (isRecordBodyClick(event)) onOpen(profile.id);
              } : undefined,
              className: cn(
                onOpen && styles['key-row'],
                isSelected && styles['profile-row-selected'],
                isDimmed && styles['profile-row-dimmed'],
              ),
            };
          },
        }}
      />
    </>
  );
}
