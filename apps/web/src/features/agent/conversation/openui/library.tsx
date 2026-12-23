import React from 'react';
import {
  action,
  BuiltinActionType,
  createLibrary,
  defineComponent,
  FormNameContext,
  useFormName,
  useGetFieldValue,
  useIsStreaming,
  useSetDefaultValue,
  useSetFieldValue,
  useStateField,
  useTriggerAction,
} from '@openuidev/react-lang';
import type { ActionPlan, ComponentRenderer, ElementNode, StateField } from '@openuidev/react-lang';
import {
  Bar,
  BarChart as RechartsBarChart,
  CartesianGrid,
  Cell,
  Line,
  LineChart as RechartsLineChart,
  Pie,
  PieChart as RechartsPieChart,
  ResponsiveContainer,
  Tooltip as RechartsTooltip,
  XAxis,
  YAxis,
} from 'recharts';
import { z } from 'zod/v4';
import {
  AccordionItemSchema,
  AccordionSchema,
  BadgeSchema,
  BarChartSchema,
  ButtonSchema,
  ButtonsSchema,
  CardHeaderSchema,
  CardSchema,
  CodeBlockSchema,
  ColSchema,
  DividerSchema,
  FollowUpSchema,
  FollowUpsSchema,
  FormControlSchema,
  FormSchema,
  InputSchema,
  KeyValueListSchema,
  KeyValueSchema,
  KpiGridSchema,
  LineChartSchema,
  MetricSchema,
  PieChartSchema,
  SelectItemSchema,
  SelectSchema,
  SeriesSchema,
  SliceSchema,
  SwitchSchema,
  TabItemSchema,
  TableSchema,
  TabsSchema,
} from './spec';
import './library.css';

const CHART_COLORS = [
  'var(--series-1)',
  'var(--series-2)',
  'var(--series-3)',
  'var(--series-4)',
  'var(--series-5)',
  'var(--series-6)',
] as const;

const CHART_TOOLTIP_STYLE: React.CSSProperties = {
  background: 'var(--surface)',
  border: 'none',
  borderRadius: 'var(--radius-sm)',
  boxShadow: 'var(--shadow-float)',
  color: 'var(--fg)',
  fontFamily: 'var(--font-ui)',
  fontSize: 'var(--text-caption)',
  fontVariantNumeric: 'tabular-nums',
};

function isElementNode(value: unknown): value is ElementNode {
  return typeof value === 'object' && value !== null && (value as { type?: unknown }).type === 'element';
}

function propsOf<T extends Record<string, unknown>>(value: unknown): T | undefined {
  if (isElementNode(value)) return value.props as T;
  if (typeof value === 'object' && value !== null) return value as T;
  return undefined;
}

function chartColor(index: number): string {
  return CHART_COLORS[index % CHART_COLORS.length];
}

function renderInlineText(text: string): React.ReactNode {
  if (!text) return null;
  // Lightweight inline formatting: `code` and **bold** without pulling full markdown parser per tile.
  const parts = text.split(/(`[^`]+`|\*\*[^*]+\*\*)/g);
  return parts.map((segment, index) => {
    if (segment.startsWith('`') && segment.endsWith('`') && segment.length > 2) {
      return <code key={index}>{segment.slice(1, -1)}</code>;
    }
    if (segment.startsWith('**') && segment.endsWith('**') && segment.length > 4) {
      return <strong key={index}>{segment.slice(2, -2)}</strong>;
    }
    return <React.Fragment key={index}>{segment}</React.Fragment>;
  });
}

const DANGER_STATUS_WORDS = new Set([
  'fail', 'failed', 'failure', 'error', 'err', 'critical', 'crit', 'danger',
  'unhealthy', 'revoked', 'exhausted', 'expired', 'rejected', 'offline',
  'broken', 'invalid', 'denied', 'blocked', '429',
]);
const WARNING_STATUS_WORDS = new Set([
  'warn', 'warning', 'cooldown', 'pending', 'degraded', 'projected',
  'inactive', 'disabled', 'paused', 'stale', 'throttled', 'slow', 'limited', 'low',
]);
const SUCCESS_STATUS_WORDS = new Set([
  'ok', 'healthy', 'active', 'success', 'succeeded', 'normal', 'enabled',
  'ready', 'online', 'connected', 'passed', 'pass', 'valid', 'available',
]);

function inferStatusTone(text: string): 'danger' | 'warning' | 'success' | 'neutral' {
  const words = text.toLowerCase().split(/[^a-z0-9]+/).filter(Boolean);
  if (words.length === 0) return 'neutral';
  if (words.some(w => DANGER_STATUS_WORDS.has(w) || /^5\d\d$/.test(w))) return 'danger';
  if (words.some(w => WARNING_STATUS_WORDS.has(w))) return 'warning';
  if (words.every(w => SUCCESS_STATUS_WORDS.has(w))) return 'success';
  return 'neutral';
}

function formatCellValue(value: unknown, type?: string): React.ReactNode {
  if (value === null || value === undefined || value === '') return '—';
  if (typeof value === 'number' && Number.isFinite(value)) {
    if (type === 'currency') {
      const decimals = Math.abs(value) > 0 && Math.abs(value) < 0.01 ? 4 : 2;
      return `$${value.toLocaleString(undefined, { minimumFractionDigits: decimals, maximumFractionDigits: decimals })}`;
    }
    if (type === 'percent') {
      return `${value.toLocaleString(undefined, { maximumFractionDigits: 2 })}%`;
    }
    return value.toLocaleString(undefined, { maximumFractionDigits: 2 });
  }
  const text = String(value);
  if (type === 'code') return <code className="omc-genui-cell-code">{text}</code>;
  if (type === 'status') {
    const tone = inferStatusTone(text);
    return (
      <span className="omc-genui-badge" data-tone={tone}>
        <span className="omc-genui-badge-pip" aria-hidden="true" />
        <span>{text}</span>
      </span>
    );
  }
  return text;
}

// ── Layout & Structure ────────────────────────────────────────────────────────

const CardView: ComponentRenderer<z.infer<typeof CardSchema>> = ({ props, renderNode }) => (
  <section className="omc-genui omc-genui-card" data-variant={props.variant ?? 'default'}>
    {Array.isArray(props.children) ? props.children.map((child, idx) => (
      <React.Fragment key={idx}>{renderNode(child)}</React.Fragment>
    )) : null}
  </section>
);

const CardHeaderView: ComponentRenderer<z.infer<typeof CardHeaderSchema>> = ({ props }) => (
  <header className="omc-genui-header">
    <h3 className="omc-genui-title">{props.title}</h3>
    {props.subtitle ? <p className="omc-genui-subtitle">{props.subtitle}</p> : null}
  </header>
);

const LEGACY_STACK_GAPS: Record<string, string> = {
  none: 'none',
  xs: 'xs',
  s: 'sm',
  sm: 'sm',
  m: 'md',
  md: 'md',
  l: 'lg',
  lg: 'lg',
  xl: 'lg',
  '2xl': 'lg',
};

const StackView: ComponentRenderer<z.infer<typeof RuntimeStackSchema>> = ({ props, renderNode }) => {
  const alignMap = { start: 'flex-start', center: 'center', end: 'flex-end', stretch: 'stretch' } as const;
  const gap = (props.gap && LEGACY_STACK_GAPS[props.gap]) || 'sm';
  return (
    <div
      className="omc-genui-stack"
      data-dir={props.direction ?? 'column'}
      data-gap={gap}
      data-wrap={props.wrap ? 'true' : undefined}
      style={props.align ? { alignItems: alignMap[props.align] } : undefined}
    >
      {Array.isArray(props.children) ? props.children.map((child, idx) => (
        <React.Fragment key={idx}>{renderNode(child)}</React.Fragment>
      )) : null}
    </div>
  );
};

const DividerView: ComponentRenderer<z.infer<typeof DividerSchema>> = () => (
  <hr className="omc-genui-divider" />
);

const TabsView: ComponentRenderer<z.infer<typeof TabsSchema>> = ({ props, renderNode }) => {
  const items = Array.isArray(props.items)
    ? props.items.map(item => propsOf<z.infer<typeof TabItemSchema>>(item)).filter((x): x is z.infer<typeof TabItemSchema> => !!x && typeof x.value === 'string')
    : [];
  const [selected, setSelected] = React.useState<string>('');
  const activeValue = items.some(i => i.value === selected) ? selected : (items[0]?.value ?? '');
  const active = items.find(i => i.value === activeValue);
  if (items.length === 0) return null;
  return (
    <div className="omc-genui-tabs">
      <div className="omc-genui-tablist" role="tablist">
        {items.map(item => (
          <button
            key={item.value}
            type="button"
            role="tab"
            className="omc-genui-tab"
            aria-selected={item.value === activeValue}
            onClick={() => setSelected(item.value)}
          >
            {item.label}
          </button>
        ))}
      </div>
      {active ? (
        <div role="tabpanel" className="omc-genui-stack" data-dir="column" data-gap="sm">
          {Array.isArray(active.children) ? active.children.map((child, idx) => (
            <React.Fragment key={idx}>{renderNode(child)}</React.Fragment>
          )) : null}
        </div>
      ) : null}
    </div>
  );
};

const TabItemView: ComponentRenderer<z.infer<typeof TabItemSchema>> = ({ props, renderNode }) => (
  <div className="omc-genui-stack" data-dir="column" data-gap="sm">
    {Array.isArray(props.children) ? props.children.map((child, idx) => (
      <React.Fragment key={idx}>{renderNode(child)}</React.Fragment>
    )) : null}
  </div>
);

const AccordionView: ComponentRenderer<z.infer<typeof AccordionSchema>> = ({ props, renderNode }) => {
  const items = Array.isArray(props.items)
    ? props.items.map(item => propsOf<z.infer<typeof AccordionItemSchema>>(item)).filter((x): x is z.infer<typeof AccordionItemSchema> => !!x && typeof x.value === 'string')
    : [];
  const [openMap, setOpenMap] = React.useState<Record<string, boolean>>({});
  if (items.length === 0) return null;
  return (
    <div className="omc-genui-accordion">
      {items.map((item, idx) => {
        const isOpen = openMap[item.value] ?? idx === 0;
        return (
          <div key={item.value} className="omc-genui-acc-item">
            <button
              type="button"
              className="omc-genui-acc-trigger"
              aria-expanded={isOpen}
              onClick={() => setOpenMap(prev => ({ ...prev, [item.value]: !isOpen }))}
            >
              <span>{item.title}</span>
              <span aria-hidden="true">{isOpen ? '−' : '+'}</span>
            </button>
            {isOpen ? (
              <div className="omc-genui-acc-body">
                {Array.isArray(item.children) ? item.children.map((child, ci) => (
                  <React.Fragment key={ci}>{renderNode(child)}</React.Fragment>
                )) : null}
              </div>
            ) : null}
          </div>
        );
      })}
    </div>
  );
};

const AccordionItemView: ComponentRenderer<z.infer<typeof AccordionItemSchema>> = ({ props, renderNode }) => (
  <div className="omc-genui-acc-body">
    {Array.isArray(props.children) ? props.children.map((child, idx) => (
      <React.Fragment key={idx}>{renderNode(child)}</React.Fragment>
    )) : null}
  </div>
);

// ── Metrics, Content & Status ─────────────────────────────────────────────────

const KpiGridView: ComponentRenderer<z.infer<typeof KpiGridSchema>> = ({ props, renderNode }) => (
  <div className="omc-genui-kpis">
    {Array.isArray(props.items) ? props.items.map((item, idx) => (
      <React.Fragment key={idx}>{renderNode(item)}</React.Fragment>
    )) : null}
  </div>
);

const MetricView: ComponentRenderer<z.infer<typeof MetricSchema>> = ({ props }) => (
  <div className="omc-genui-metric">
    <span className="omc-genui-metric-label" data-tip={props.label} data-tip-overflow>{props.label}</span>
    <div className="omc-genui-metric-row">
      <span className="omc-genui-metric-value">
        {typeof props.value === 'number' ? props.value.toLocaleString(undefined, { maximumFractionDigits: 2 }) : props.value}
      </span>
      {props.delta ? (
        <span className="omc-genui-metric-delta" data-tone={props.tone ?? 'neutral'}>{props.delta}</span>
      ) : null}
    </div>
    {props.sublabel ? <span className="omc-genui-metric-sub">{props.sublabel}</span> : null}
  </div>
);

const TextView: ComponentRenderer<z.infer<typeof RuntimeTextSchema>> = ({ props }) => {
  // Gracefully support legacy 2-arg `Text("text", "Actual label")` calls from historical recordings.
  const raw = props as { content?: string; size?: string; tone?: string };
  const isLegacyVariant = (raw.content === 'text' || raw.content === 'heading' || raw.content === 'muted')
    && typeof raw.size === 'string'
    && raw.size !== 'caption' && raw.size !== 'body' && raw.size !== 'title';
  const content = isLegacyVariant ? raw.size! : (raw.content ?? '');
  const size = isLegacyVariant ? (raw.content === 'heading' ? 'title' : 'body') : (raw.size ?? 'body');
  const tone = isLegacyVariant && raw.content === 'muted' ? 'muted' : (raw.tone ?? 'default');
  return (
    <p className="omc-genui-text" data-size={size} data-tone={tone}>
      {renderInlineText(content)}
    </p>
  );
};

const CALLOUT_TONES = new Set(['info', 'success', 'warning', 'danger', 'error', 'neutral']);

const CalloutView: ComponentRenderer<z.infer<typeof RuntimeCalloutSchema>> = ({ props }) => {
  // Support stored stock `Callout(variant, title, description)` calls alongside OMC's `Callout(title, description?, tone?)`.
  const isLegacyOrder = typeof props.title === 'string'
    && CALLOUT_TONES.has(props.title.toLowerCase())
    && typeof props.description === 'string'
    && props.description.length > 0
    && (!props.tone || !CALLOUT_TONES.has(props.tone.toLowerCase()));
  const rawTone = isLegacyOrder ? props.title.toLowerCase() : (props.tone ?? 'info').toLowerCase();
  const tone = mapLegacyTone(rawTone === 'neutral' ? 'info' : rawTone);
  const title = isLegacyOrder ? props.description! : props.title;
  const description = isLegacyOrder ? props.tone : props.description;
  return (
    <div className="omc-genui-callout" data-tone={tone}>
      <div className="omc-genui-callout-title">{title}</div>
      {description ? <div className="omc-genui-callout-desc">{renderInlineText(description)}</div> : null}
    </div>
  );
};

const BadgeView: ComponentRenderer<z.infer<typeof BadgeSchema>> = ({ props }) => (
  <span className="omc-genui-badge" data-tone={props.tone ?? 'neutral'}>
    <span className="omc-genui-badge-pip" aria-hidden="true" />
    <span>{props.label}</span>
  </span>
);

const KeyValueListView: ComponentRenderer<z.infer<typeof KeyValueListSchema>> = ({ props }) => {
  const items = Array.isArray(props.items)
    ? props.items.map(item => propsOf<z.infer<typeof KeyValueSchema>>(item)).filter((x): x is z.infer<typeof KeyValueSchema> => !!x && typeof x.label === 'string')
    : [];
  if (items.length === 0) return null;
  return (
    <dl className="omc-genui-kv">
      {items.map((item, idx) => (
        <React.Fragment key={idx}>
          <dt>{item.label}</dt>
          <dd data-mono={item.mono ? 'true' : undefined}>{String(item.value ?? '—')}</dd>
        </React.Fragment>
      ))}
    </dl>
  );
};

const KeyValueView: ComponentRenderer<z.infer<typeof KeyValueSchema>> = ({ props }) => (
  <dl className="omc-genui-kv">
    <dt>{props.label}</dt>
    <dd data-mono={props.mono ? 'true' : undefined}>{String(props.value ?? '—')}</dd>
  </dl>
);

const CodeBlockView: ComponentRenderer<z.infer<typeof CodeBlockSchema>> = ({ props }) => {
  const [copied, setCopied] = React.useState(false);
  const copy = () => {
    void navigator.clipboard?.writeText(props.code).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    }).catch(() => {});
  };
  return (
    <div className="omc-genui-code">
      <div className="omc-genui-code-head">
        <span>{props.title ?? props.language ?? 'code'}</span>
        <button type="button" className="omc-genui-btn" data-variant="ghost" data-size="sm" onClick={copy}>
          {copied ? 'Copied' : 'Copy'}
        </button>
      </div>
      <pre><code>{props.code}</code></pre>
    </div>
  );
};

// ── Tables & Charts ───────────────────────────────────────────────────────────

const TableView: ComponentRenderer<z.infer<typeof TableSchema>> = ({ props }) => {
  const columns = Array.isArray(props.columns)
    ? props.columns.map(col => propsOf<z.infer<typeof ColSchema>>(col)).filter((x): x is z.infer<typeof ColSchema> => !!x && typeof x.label === 'string')
    : [];
  const [sortCol, setSortCol] = React.useState<number>(-1);
  const [sortAsc, setSortAsc] = React.useState<boolean>(false);
  const [query, setQuery] = React.useState('');
  const rowCount = columns.reduce((maxLen, col) => Math.max(maxLen, Array.isArray(col.data) ? col.data.length : 0), 0);
  const sortable = props.sortable !== false;
  const searchable = props.searchable === true || rowCount >= 12;

  const rowIndices = React.useMemo(() => {
    let indices = Array.from({ length: rowCount }, (_, i) => i);
    const trimmed = query.trim().toLowerCase();
    if (trimmed) {
      indices = indices.filter(rowIdx =>
        columns.some(col => String(col.data?.[rowIdx] ?? '').toLowerCase().includes(trimmed)),
      );
    }
    if (sortCol >= 0 && sortCol < columns.length) {
      const colData = columns[sortCol].data ?? [];
      indices.sort((a, b) => {
        const va = colData[a];
        const vb = colData[b];
        if (typeof va === 'number' && typeof vb === 'number') return sortAsc ? va - vb : vb - va;
        const sa = String(va ?? '');
        const sb = String(vb ?? '');
        return sortAsc ? sa.localeCompare(sb) : sb.localeCompare(sa);
      });
    }
    return indices;
  }, [columns, query, rowCount, sortAsc, sortCol]);

  if (columns.length === 0) return null;

  const toggleSort = (idx: number) => {
    if (!sortable) return;
    if (sortCol === idx) setSortAsc(prev => !prev);
    else {
      setSortCol(idx);
      setSortAsc(false);
    }
  };

  return (
    <div className="omc-genui-table-wrap">
      {searchable ? (
        <input
          type="search"
          className="omc-genui-table-search"
          value={query}
          onChange={e => setQuery(e.target.value)}
          placeholder="Filter rows..."
          aria-label="Filter table rows"
        />
      ) : null}
      <div className="omc-genui-table-scroll">
        <table className="omc-genui-table">
          <thead>
            <tr>
              {columns.map((col, idx) => {
                const isNumeric = col.type === 'number' || col.type === 'currency' || col.type === 'percent';
                const marker = sortCol === idx ? (sortAsc ? ' ↑' : ' ↓') : '';
                return (
                  <th
                    key={idx}
                    data-numeric={isNumeric ? 'true' : undefined}
                    data-sortable={sortable ? 'true' : undefined}
                    onClick={() => toggleSort(idx)}
                  >
                    {col.label}{marker}
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {rowIndices.map(rowIdx => (
              <tr key={rowIdx}>
                {columns.map((col, colIdx) => {
                  const isNumeric = col.type === 'number' || col.type === 'currency' || col.type === 'percent';
                  return (
                    <td key={colIdx} data-numeric={isNumeric ? 'true' : undefined}>
                      {formatCellValue(col.data?.[rowIdx], col.type)}
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
};

const ColView: ComponentRenderer<z.infer<typeof ColSchema>> = () => null;
const SeriesView: ComponentRenderer<z.infer<typeof SeriesSchema>> = () => null;
const SliceView: ComponentRenderer<z.infer<typeof SliceSchema>> = () => null;

function buildSeriesChartData(labels: readonly string[], rawSeries: unknown[]) {
  const series = rawSeries
    .map(item => propsOf<z.infer<typeof SeriesSchema>>(item))
    .filter((s): s is z.infer<typeof SeriesSchema> => !!s && typeof s.category === 'string' && Array.isArray(s.values));
  const data = labels.map((label, idx) => {
    const row: Record<string, string | number | null> = { label };
    for (const s of series) {
      row[s.category] = typeof s.values[idx] === 'number' ? s.values[idx] : null;
    }
    return row;
  });
  return { series, data };
}

const LineChartView: ComponentRenderer<z.infer<typeof LineChartSchema>> = ({ props }) => {
  const labels = Array.isArray(props.labels) ? props.labels : [];
  const { series, data } = buildSeriesChartData(labels, Array.isArray(props.series) ? props.series : []);
  const height = Math.max(180, Math.min(props.height ?? 250, 420));
  if (labels.length === 0 || series.length === 0) {
    return <div className="omc-genui-chart-empty">No chart data yet</div>;
  }
  const curve = props.variant === 'step' ? 'stepAfter' : props.variant === 'natural' ? 'monotone' : 'linear';
  return (
    <div className="omc-genui-chart">
      <ResponsiveContainer width="100%" height={height} initialDimension={{ width: 680, height }}>
        <RechartsLineChart data={data} margin={{ top: 8, right: 16, left: 4, bottom: 4 }}>
          <CartesianGrid strokeDasharray="3 3" stroke="var(--border-soft)" vertical={false} />
          <XAxis dataKey="label" tick={{ fill: 'var(--muted)', fontSize: 11 }} axisLine={false} tickLine={false} />
          <YAxis tick={{ fill: 'var(--muted)', fontSize: 11 }} axisLine={false} tickLine={false} width={48} />
          <RechartsTooltip contentStyle={CHART_TOOLTIP_STYLE} />
          {series.map((s, idx) => (
            <Line
              key={s.category}
              type={curve}
              dataKey={s.category}
              stroke={chartColor(idx)}
              strokeWidth={2}
              dot={labels.length <= 24 ? { r: 2.5 } : false}
              activeDot={{ r: 4 }}
              isAnimationActive={false}
              connectNulls
            />
          ))}
        </RechartsLineChart>
      </ResponsiveContainer>
      {series.length > 1 ? (
        <div className="omc-genui-chart-legend">
          {series.map((s, idx) => (
            <span key={s.category} className="omc-genui-chart-legend-item">
              <span className="omc-genui-chart-swatch" style={{ background: chartColor(idx) }} />
              <span>{s.category}</span>
            </span>
          ))}
        </div>
      ) : null}
    </div>
  );
};

const BarChartView: ComponentRenderer<z.infer<typeof BarChartSchema>> = ({ props }) => {
  const labels = Array.isArray(props.labels) ? props.labels : [];
  const { series, data } = buildSeriesChartData(labels, Array.isArray(props.series) ? props.series : []);
  const height = Math.max(180, Math.min(props.height ?? 250, 420));
  if (labels.length === 0 || series.length === 0) {
    return <div className="omc-genui-chart-empty">No chart data yet</div>;
  }
  const stacked = props.variant === 'stacked';
  return (
    <div className="omc-genui-chart">
      <ResponsiveContainer width="100%" height={height} initialDimension={{ width: 680, height }}>
        <RechartsBarChart data={data} margin={{ top: 8, right: 16, left: 4, bottom: 4 }}>
          <CartesianGrid strokeDasharray="3 3" stroke="var(--border-soft)" vertical={false} />
          <XAxis dataKey="label" tick={{ fill: 'var(--muted)', fontSize: 11 }} axisLine={false} tickLine={false} />
          <YAxis tick={{ fill: 'var(--muted)', fontSize: 11 }} axisLine={false} tickLine={false} width={48} />
          <RechartsTooltip contentStyle={CHART_TOOLTIP_STYLE} />
          {series.map((s, idx) => (
            <Bar
              key={s.category}
              dataKey={s.category}
              fill={chartColor(idx)}
              stackId={stacked ? 'stack' : undefined}
              radius={stacked ? undefined : [3, 3, 0, 0]}
              isAnimationActive={false}
            />
          ))}
        </RechartsBarChart>
      </ResponsiveContainer>
      {series.length > 1 ? (
        <div className="omc-genui-chart-legend">
          {series.map((s, idx) => (
            <span key={s.category} className="omc-genui-chart-legend-item">
              <span className="omc-genui-chart-swatch" style={{ background: chartColor(idx) }} />
              <span>{s.category}</span>
            </span>
          ))}
        </div>
      ) : null}
    </div>
  );
};

const PieChartView: ComponentRenderer<z.infer<typeof PieChartSchema>> = ({ props }) => {
  const slices = Array.isArray(props.slices)
    ? props.slices.map(s => propsOf<z.infer<typeof SliceSchema>>(s)).filter((x): x is z.infer<typeof SliceSchema> => !!x && typeof x.category === 'string' && typeof x.value === 'number')
    : [];
  if (slices.length === 0) {
    return <div className="omc-genui-chart-empty">No chart data yet</div>;
  }
  const isDonut = props.variant !== 'pie';
  return (
    <div className="omc-genui-chart">
      <ResponsiveContainer width="100%" height={240} initialDimension={{ width: 680, height: 240 }}>
        <RechartsPieChart>
          <Pie
            data={slices}
            dataKey="value"
            nameKey="category"
            cx="50%"
            cy="50%"
            innerRadius={isDonut ? 54 : 0}
            outerRadius={88}
            paddingAngle={isDonut ? 2 : 0}
            isAnimationActive={false}
          >
            {slices.map((s, idx) => (
              <Cell key={s.category} fill={chartColor(idx)} />
            ))}
          </Pie>
          <RechartsTooltip contentStyle={CHART_TOOLTIP_STYLE} />
        </RechartsPieChart>
      </ResponsiveContainer>
      <div className="omc-genui-chart-legend">
        {slices.map((s, idx) => (
          <span key={s.category} className="omc-genui-chart-legend-item">
            <span className="omc-genui-chart-swatch" style={{ background: chartColor(idx) }} />
            <span>{s.category}</span>
          </span>
        ))}
      </div>
    </div>
  );
};

// ── Interactive Actions & Forms ───────────────────────────────────────────────

const ButtonView: ComponentRenderer<z.infer<typeof ButtonSchema>> = ({ props }) => {
  const triggerAction = useTriggerAction();
  const formName = useFormName();
  const isStreaming = useIsStreaming();
  const handleClick = () => {
    void triggerAction(props.label, formName, props.action as ActionPlan | undefined);
  };
  return (
    <button
      type="button"
      className="omc-genui-btn"
      data-variant={props.variant ?? 'secondary'}
      data-size={props.size ?? 'md'}
      disabled={isStreaming}
      onClick={handleClick}
    >
      {props.label}
    </button>
  );
};

const ButtonsView: ComponentRenderer<z.infer<typeof ButtonsSchema>> = ({ props, renderNode }) => (
  <div className="omc-genui-buttons">
    {Array.isArray(props.buttons) ? props.buttons.map((btn, idx) => (
      <React.Fragment key={idx}>{renderNode(btn)}</React.Fragment>
    )) : null}
  </div>
);

const FollowUpsView: ComponentRenderer<z.infer<typeof FollowUpsSchema>> = ({ props, renderNode }) => {
  const triggerAction = useTriggerAction();
  const isStreaming = useIsStreaming();
  return (
    <div className="omc-genui-followups">
      {Array.isArray(props.items) ? props.items.map((item, idx) => (
        typeof item === 'string' && item.trim() ? (
          <button
            key={idx}
            type="button"
            className="omc-genui-followup"
            disabled={isStreaming}
            onClick={() => void triggerAction(item, undefined, { type: BuiltinActionType.ContinueConversation })}
          >
            {item}
          </button>
        ) : (
          <React.Fragment key={idx}>{renderNode(item)}</React.Fragment>
        )
      )) : null}
    </div>
  );
};

const FollowUpView: ComponentRenderer<z.infer<typeof FollowUpSchema>> = ({ props }) => {
  const triggerAction = useTriggerAction();
  const isStreaming = useIsStreaming();
  const text = props.prompt ?? props.label;
  return (
    <button
      type="button"
      className="omc-genui-followup"
      disabled={isStreaming}
      onClick={() => void triggerAction(text, undefined, { type: BuiltinActionType.ContinueConversation })}
    >
      {props.label}
    </button>
  );
};

const FormView: ComponentRenderer<z.infer<typeof FormSchema>> = ({ props, renderNode }) => (
  <FormNameContext.Provider value={props.name}>
    <form className="omc-genui-form" onSubmit={e => e.preventDefault()}>
      {Array.isArray(props.fields) ? props.fields.map((field, idx) => (
        <React.Fragment key={idx}>{renderNode(field)}</React.Fragment>
      )) : null}
      {props.buttons ? renderNode(props.buttons) : null}
    </form>
  </FormNameContext.Provider>
);

const FormControlView: ComponentRenderer<z.infer<typeof FormControlSchema>> = ({ props, renderNode }) => (
  <div className="omc-genui-field">
    <span className="omc-genui-field-label">{props.label}</span>
    {renderNode(props.input)}
    {props.hint ? <span className="omc-genui-field-hint">{props.hint}</span> : null}
  </div>
);

const InputView: ComponentRenderer<z.infer<typeof InputSchema>> = ({ props }) => {
  const formName = useFormName();
  const isStreaming = useIsStreaming();
  const stateField = useStateField(props.name, props.value as StateField<string> | undefined);
  const getFieldValue = useGetFieldValue();
  const setFieldValue = useSetFieldValue();
  const isBound = stateField.isReactive;
  const storedValue = isBound ? undefined : getFieldValue(formName, props.name);
  const initialValue = isBound ? '' : String(stateField.value ?? '');
  const current = isBound ? String(stateField.value ?? '') : String(storedValue ?? initialValue);
  useSetDefaultValue({ formName, componentType: 'Input', name: props.name, existingValue: storedValue, defaultValue: initialValue });
  return (
    <input
      type={props.type ?? 'text'}
      className="omc-genui-input"
      placeholder={props.placeholder}
      disabled={isStreaming}
      value={current}
      onChange={e => {
        if (isBound) stateField.setValue(e.target.value);
        else setFieldValue(formName, 'Input', props.name, e.target.value, false);
      }}
    />
  );
};

const SelectItemView: ComponentRenderer<z.infer<typeof SelectItemSchema>> = () => null;

const SelectView: ComponentRenderer<z.infer<typeof SelectSchema>> = ({ props }) => {
  const formName = useFormName();
  const isStreaming = useIsStreaming();
  const stateField = useStateField(props.name, props.value as StateField<string> | undefined);
  const getFieldValue = useGetFieldValue();
  const setFieldValue = useSetFieldValue();
  const items = Array.isArray(props.items)
    ? props.items.map(i => propsOf<z.infer<typeof SelectItemSchema>>(i)).filter((x): x is z.infer<typeof SelectItemSchema> => !!x && typeof x.value === 'string')
    : [];
  const isBound = stateField.isReactive;
  const storedValue = isBound ? undefined : getFieldValue(formName, props.name);
  const initialValue = isBound ? '' : String(stateField.value ?? '');
  const current = isBound ? String(stateField.value ?? '') : String(storedValue ?? initialValue);
  useSetDefaultValue({ formName, componentType: 'Select', name: props.name, existingValue: storedValue, defaultValue: initialValue });
  return (
    <select
      className="omc-genui-select"
      disabled={isStreaming}
      value={current}
      onChange={e => {
        if (isBound) stateField.setValue(e.target.value);
        else setFieldValue(formName, 'Select', props.name, e.target.value, false);
      }}
    >
      {props.placeholder ? <option value="">{props.placeholder}</option> : null}
      {items.map(item => (
        <option key={item.value} value={item.value}>{item.label}</option>
      ))}
    </select>
  );
};

const SwitchView: ComponentRenderer<z.infer<typeof SwitchSchema>> = ({ props }) => {
  const formName = useFormName();
  const isStreaming = useIsStreaming();
  const stateField = useStateField(props.name, props.checked as StateField<boolean> | undefined);
  const getFieldValue = useGetFieldValue();
  const setFieldValue = useSetFieldValue();
  const isBound = stateField.isReactive;
  const storedValue = isBound ? undefined : getFieldValue(formName, props.name);
  const initialValue = isBound ? false : Boolean(stateField.value);
  const checked = isBound ? Boolean(stateField.value) : (storedValue !== undefined ? Boolean(storedValue) : initialValue);
  useSetDefaultValue({ formName, componentType: 'Switch', name: props.name, existingValue: storedValue, defaultValue: initialValue });
  return (
    <label className="omc-genui-switch">
      <input
        type="checkbox"
        disabled={isStreaming}
        checked={checked}
        onChange={e => {
          if (isBound) stateField.setValue(e.target.checked);
          else setFieldValue(formName, 'Switch', props.name, e.target.checked, false);
        }}
      />
      {props.label ? <span>{props.label}</span> : null}
    </label>
  );
};

// ── Render-only compatibility aliases for previously stored conversations ─────

const RuntimeTextSchema = z.object({
  content: z.string(),
  size: z.string().optional(),
  tone: z.string().optional(),
});
const RuntimeCalloutSchema = z.object({
  title: z.string(),
  description: z.string().optional(),
  tone: z.string().optional(),
});
const RuntimeStackSchema = z.object({
  children: z.array(z.any()),
  direction: z.enum(['row', 'column']).optional(),
  gap: z.string().optional(),
  align: z.enum(['start', 'center', 'end', 'stretch']).optional(),
  wrap: z.boolean().optional(),
});
const LegacyTextContentSchema = z.object({ text: z.string(), size: z.string().optional() });
const LegacyMarkdownSchema = z.object({ text: z.string(), size: z.string().optional() });
const LegacyAreaChartSchema = z.object({
  labels: z.array(z.string()),
  series: z.array(z.any()),
  variant: z.enum(['linear', 'natural', 'step']).optional(),
  xLabel: z.string().optional(),
  yLabel: z.string().optional(),
  height: z.number().optional(),
});
const LegacySeparatorSchema = z.object({});
const LegacyTextCalloutSchema = z.object({ variant: z.string().optional(), title: z.string(), description: z.string().optional() });
const LegacyOverviewCardBlockSchema = z.object({ items: z.array(z.any()) });
const LegacyOverviewCardItemSchema = z.object({ id: z.string(), title: z.any(), metric: z.any() });
const LegacyMetricInlineSchema = z.object({ value: z.union([z.string(), z.number()]), delta: z.string().optional(), variant: z.string().optional() });
const LegacyListBlockSchema = z.object({ items: z.array(z.any()) });
const LegacyListItemSchema = z.object({ title: z.string(), subtitle: z.string().optional(), action: action().optional() });
const LegacyFollowUpBlockSchema = z.object({ items: z.array(z.any()) });
const LegacyFollowUpItemSchema = z.object({ text: z.string() });
const LegacyTagBlockSchema = z.object({ tags: z.array(z.any()) });
const LegacyTagSchema = z.object({ text: z.string(), variant: z.string().optional() });

function mapLegacyTone(variant?: string): 'neutral' | 'info' | 'success' | 'warning' | 'danger' {
  switch (variant) {
    case 'success': return 'success';
    case 'warning': return 'warning';
    case 'danger': case 'error': return 'danger';
    case 'info': return 'info';
    default: return 'neutral';
  }
}

/**
 * Full OMC-native Generative UI library passed to `@openuidev/react-lang`'s `<Renderer>`.
 * Includes all 18 primary OMC components plus lightweight render-only aliases so stored
 * historical conversations continue rendering cleanly without `@openuidev/react-ui`.
 */
export const omcGenUILibrary = createLibrary({
  root: 'Card',
  components: [
    defineComponent({ name: 'Card', props: CardSchema, description: 'Card', component: CardView }),
    defineComponent({ name: 'CardHeader', props: CardHeaderSchema, description: 'CardHeader', component: CardHeaderView }),
    defineComponent({ name: 'Stack', props: RuntimeStackSchema, description: 'Stack', component: StackView as ComponentRenderer<any> }),
    defineComponent({ name: 'Tabs', props: TabsSchema, description: 'Tabs', component: TabsView }),
    defineComponent({ name: 'TabItem', props: TabItemSchema, description: 'TabItem', component: TabItemView }),
    defineComponent({ name: 'Accordion', props: AccordionSchema, description: 'Accordion', component: AccordionView }),
    defineComponent({ name: 'AccordionItem', props: AccordionItemSchema, description: 'AccordionItem', component: AccordionItemView }),
    defineComponent({ name: 'Divider', props: DividerSchema, description: 'Divider', component: DividerView }),
    defineComponent({ name: 'KpiGrid', props: KpiGridSchema, description: 'KpiGrid', component: KpiGridView }),
    defineComponent({ name: 'Metric', props: MetricSchema, description: 'Metric', component: MetricView }),
    defineComponent({ name: 'Text', props: RuntimeTextSchema, description: 'Text', component: TextView as ComponentRenderer<any> }),
    defineComponent({ name: 'Callout', props: RuntimeCalloutSchema, description: 'Callout', component: CalloutView as ComponentRenderer<any> }),
    defineComponent({ name: 'Badge', props: BadgeSchema, description: 'Badge', component: BadgeView }),
    defineComponent({ name: 'KeyValueList', props: KeyValueListSchema, description: 'KeyValueList', component: KeyValueListView }),
    defineComponent({ name: 'KeyValue', props: KeyValueSchema, description: 'KeyValue', component: KeyValueView }),
    defineComponent({ name: 'CodeBlock', props: CodeBlockSchema, description: 'CodeBlock', component: CodeBlockView }),
    defineComponent({ name: 'Table', props: TableSchema, description: 'Table', component: TableView }),
    defineComponent({ name: 'Col', props: ColSchema, description: 'Col', component: ColView }),
    defineComponent({ name: 'LineChart', props: LineChartSchema, description: 'LineChart', component: LineChartView }),
    defineComponent({ name: 'BarChart', props: BarChartSchema, description: 'BarChart', component: BarChartView }),
    defineComponent({ name: 'Series', props: SeriesSchema, description: 'Series', component: SeriesView }),
    defineComponent({ name: 'PieChart', props: PieChartSchema, description: 'PieChart', component: PieChartView }),
    defineComponent({ name: 'Slice', props: SliceSchema, description: 'Slice', component: SliceView }),
    defineComponent({ name: 'Buttons', props: ButtonsSchema, description: 'Buttons', component: ButtonsView }),
    defineComponent({ name: 'Button', props: ButtonSchema, description: 'Button', component: ButtonView }),
    defineComponent({ name: 'FollowUps', props: FollowUpsSchema, description: 'FollowUps', component: FollowUpsView }),
    defineComponent({ name: 'FollowUp', props: FollowUpSchema, description: 'FollowUp', component: FollowUpView }),
    defineComponent({ name: 'Form', props: FormSchema, description: 'Form', component: FormView }),
    defineComponent({ name: 'FormControl', props: FormControlSchema, description: 'FormControl', component: FormControlView }),
    defineComponent({ name: 'Input', props: InputSchema, description: 'Input', component: InputView }),
    defineComponent({ name: 'Select', props: SelectSchema, description: 'Select', component: SelectView }),
    defineComponent({ name: 'SelectItem', props: SelectItemSchema, description: 'SelectItem', component: SelectItemView }),
    defineComponent({ name: 'Switch', props: SwitchSchema, description: 'Switch', component: SwitchView }),

    // Legacy render-only compatibility aliases (omitted from spec.ts / openui.json)
    defineComponent({
      name: 'TextContent',
      props: LegacyTextContentSchema,
      description: 'Legacy text content',
      component: ({ props }) => <p className="omc-genui-text">{renderInlineText(props.text)}</p>,
    }),
    defineComponent({
      name: 'MarkDownRenderer',
      props: LegacyMarkdownSchema,
      description: 'Legacy markdown block',
      component: ({ props }) => <p className="omc-genui-text">{renderInlineText(props.text)}</p>,
    }),
    defineComponent({
      name: 'TextCallout',
      props: LegacyTextCalloutSchema,
      description: 'Legacy callout',
      component: ({ props }) => (
        <div className="omc-genui-callout" data-tone={mapLegacyTone(props.variant)}>
          <div className="omc-genui-callout-title">{props.title}</div>
          {props.description ? <div className="omc-genui-callout-desc">{renderInlineText(props.description)}</div> : null}
        </div>
      ),
    }),
    defineComponent({
      name: 'OverviewCardBlock',
      props: LegacyOverviewCardBlockSchema,
      description: 'Legacy KPI row',
      component: ({ props, renderNode }) => (
        <div className="omc-genui-kpis">
          {Array.isArray(props.items) ? props.items.map((item, idx) => (
            <React.Fragment key={idx}>{renderNode(item)}</React.Fragment>
          )) : null}
        </div>
      ),
    }),
    defineComponent({
      name: 'OverviewCardItem',
      props: LegacyOverviewCardItemSchema,
      description: 'Legacy KPI item',
      component: ({ props, renderNode }) => (
        <div className="omc-genui-metric">
          <div className="omc-genui-metric-label">{renderNode(props.title)}</div>
          <div className="omc-genui-metric-row">{renderNode(props.metric)}</div>
        </div>
      ),
    }),
    defineComponent({
      name: 'MetricIndicatorInline',
      props: LegacyMetricInlineSchema,
      description: 'Legacy metric figure',
      component: ({ props }) => (
        <>
          <span className="omc-genui-metric-value">{String(props.value)}</span>
          {props.delta ? <span className="omc-genui-metric-delta" data-tone={mapLegacyTone(props.variant)}>{props.delta}</span> : null}
        </>
      ),
    }),
    defineComponent({
      name: 'ListBlock',
      props: LegacyListBlockSchema,
      description: 'Legacy list',
      component: ({ props, renderNode }) => (
        <div className="omc-genui-list">
          {Array.isArray(props.items) ? props.items.map((item, idx) => (
            <React.Fragment key={idx}>{renderNode(item)}</React.Fragment>
          )) : null}
        </div>
      ),
    }),
    defineComponent({
      name: 'ListItem',
      props: LegacyListItemSchema,
      description: 'Legacy list item',
      component: ({ props }) => {
        const triggerAction = useTriggerAction();
        const clickable = !!props.action;
        return (
          <button
            type="button"
            className="omc-genui-list-item"
            data-clickable={clickable ? 'true' : undefined}
            disabled={!clickable}
            onClick={() => clickable && void triggerAction(props.title, undefined, props.action as ActionPlan | undefined)}
          >
            <span>{props.title}</span>
            {props.subtitle ? <span className="omc-genui-subtitle">{props.subtitle}</span> : null}
          </button>
        );
      },
    }),
    defineComponent({
      name: 'FollowUpBlock',
      props: LegacyFollowUpBlockSchema,
      description: 'Legacy follow-up row',
      component: ({ props, renderNode }) => (
        <div className="omc-genui-followups">
          {Array.isArray(props.items) ? props.items.map((item, idx) => (
            <React.Fragment key={idx}>{renderNode(item)}</React.Fragment>
          )) : null}
        </div>
      ),
    }),
    defineComponent({
      name: 'FollowUpItem',
      props: LegacyFollowUpItemSchema,
      description: 'Legacy follow-up item',
      component: ({ props }) => {
        const triggerAction = useTriggerAction();
        return (
          <button
            type="button"
            className="omc-genui-followup"
            onClick={() => void triggerAction(props.text, undefined, { type: BuiltinActionType.ContinueConversation })}
          >
            {props.text}
          </button>
        );
      },
    }),
    defineComponent({
      name: 'TagBlock',
      props: LegacyTagBlockSchema,
      description: 'Legacy tag row',
      component: ({ props, renderNode }) => (
        <div className="omc-genui-buttons">
          {Array.isArray(props.tags) ? props.tags.map((tag, idx) => (
            <React.Fragment key={idx}>{renderNode(tag)}</React.Fragment>
          )) : null}
        </div>
      ),
    }),
    defineComponent({
      name: 'Tag',
      props: LegacyTagSchema,
      description: 'Legacy tag',
      component: ({ props }) => (
        <span className="omc-genui-badge" data-tone={mapLegacyTone(props.variant)}>
          <span className="omc-genui-badge-pip" aria-hidden="true" />
          <span>{props.text}</span>
        </span>
      ),
    }),
    defineComponent({ name: 'AreaChart', props: LegacyAreaChartSchema, description: 'Legacy area chart', component: LineChartView }),
    defineComponent({ name: 'Separator', props: LegacySeparatorSchema, description: 'Legacy separator', component: DividerView }),
  ],
});
