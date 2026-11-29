import { currencyReadout, formatCurrency, USD_CURRENCY, type DisplayCurrency } from './currencyDisplay';
/**
 * How the Insights page writes a metric. One place, so a tile, a ranking row, a matrix cell and a
 * tooltip print the same value the same way.
 */

import { formatTokens, formatTokensFull, resolveCountFlowReadout, resolveTokenFlowReadout, type TokenNumberStyle } from './tokenDisplay';
import type { CubeMetric, MetricComparison } from './insightsCube';
import type { RollingReadout } from './rollingNumber';

const COUNT = new Intl.NumberFormat('en');
const BASELINE_COUNT_1 = new Intl.NumberFormat('en', { maximumFractionDigits: 1 });
const BASELINE_COUNT_2 = new Intl.NumberFormat('en', { maximumFractionDigits: 2 });

/** Formats a request count, keeping readable decimals when a pro-rata baseline is fractional. */
export function formatCountBaseline(value: number): string {
  if (Number.isInteger(value) || Math.abs(value) >= 100) return COUNT.format(Math.round(value));
  if (Math.abs(value) >= 10) return BASELINE_COUNT_1.format(value);
  if (value > 0 && value < 0.01) return '<0.01';
  return BASELINE_COUNT_2.format(value);
}

export function formatLatency(ms: number): string {
  return ms >= 1000 ? `${(ms / 1000).toFixed(2)}s` : `${Math.round(ms)}ms`;
}

/** Formats aggregate output throughput in tokens/sec; null prints as an em dash. */
export function formatTps(tps: number | null): string {
  if (tps === null || !Number.isFinite(tps) || tps <= 0) return '—';
  return `${tps >= 100 ? COUNT.format(Math.round(tps)) : tps.toFixed(1)} t/s`;
}

/** A metric's readout; null is written as a dash, never as zero. */
export function formatMetric(metric: CubeMetric, value: number | null, style: TokenNumberStyle, currency: DisplayCurrency = USD_CURRENCY): string {
  if (value === null || !Number.isFinite(value)) return '—';
  switch (metric) {
    case 'cost':
      return formatCurrency(value, currency);
    case 'tokens':
    case 'net_tokens':
      return formatTokens(value, style);
    case 'requests':
      return Number.isInteger(value) ? COUNT.format(value) : formatCountBaseline(value);
    case 'latency':
      return formatLatency(value);
  }
}

/**
 * `formatMetric` as a rolling readout: the same reading, split into the number that moves and the
 * marks that do not. A request count that is not whole is a baseline, which never rolls, and a
 * latency changes its unit word at a second, which `RollingNumber` prints in place.
 */
export function metricReadout(metric: CubeMetric, value: number | null, style: TokenNumberStyle, currency: DisplayCurrency = USD_CURRENCY): RollingReadout | undefined {
  if (value === null || !Number.isFinite(value)) return undefined;
  switch (metric) {
    case 'cost':
      return currencyReadout(value, currency);
    case 'tokens':
    case 'net_tokens':
      return resolveTokenFlowReadout(value, style);
    case 'requests':
      return Number.isInteger(value) ? resolveCountFlowReadout(value) : undefined;
    case 'latency':
      // The seconds are read back from the printed form: its rounding, not Intl's, owns the digits.
      return value >= 1000
        ? { number: Number((value / 1000).toFixed(2)), suffix: 's', format: { useGrouping: false, minimumFractionDigits: 2, maximumFractionDigits: 2 } }
        : { number: Math.round(value), suffix: 'ms', format: { useGrouping: false, maximumFractionDigits: 0 } };
  }
}

/**
 * The exact form behind a rounded readout, for its title. Money has none: its reading already
 * states the precision.
 */
export function formatMetricExact(metric: CubeMetric, value: number | null): string | undefined {
  if (value === null || !Number.isFinite(value)) return undefined;
  if (metric === 'tokens' || metric === 'net_tokens') return formatTokensFull(value);
  if (metric === 'requests') return COUNT.format(value);
  return undefined;
}

/** A relative change as a signed percentage, or null when there is none to state. */
export function formatChange(change: number | null): string | null {
  if (change === null || !Number.isFinite(change)) return null;
  const percent = change * 100;
  if (Math.abs(percent) < 0.05) return '0%';
  const digits = Math.abs(percent) >= 100 ? 0 : 1;
  return `${percent > 0 ? '+' : '−'}${Math.abs(percent).toFixed(digits)}%`;
}

/**
 * Which way a change went, for its directional colour (`--trend-up` / `--trend-down`, mapped to the
 * operator's chosen red-up or green-up convention). The tones are mixed toward the ink so a change
 * reads as a direction, not as an alarm; a change too small to print, or within chance, has none.
 */
export function changeTrend(comparison: MetricComparison): 'up' | 'down' | undefined {
  if (comparison.kind !== 'change' || comparison.isNoise || Math.abs(comparison.change) < 0.0005) return undefined;
  return comparison.change > 0 ? 'up' : 'down';
}

export interface CompareWindowBounds {
  from: number;
  to: number;
}

/**
 * Formats the endpoints of a comparison window, omitting the year only when both endpoints fall
 * inside the active calendar year.
 */
export function formatCompareWindowBounds(
  compare: CompareWindowBounds,
  currentYear: number,
  formatInstant: (ms: number, layout: string) => string,
  yearOf: (ms: number) => number,
): { from: string; to: string } {
  const fromYear = yearOf(compare.from);
  const toYear = yearOf(compare.to);
  const layout = fromYear === toYear && fromYear === currentYear ? 'MM-DD HH:mm' : 'YYYY-MM-DD HH:mm';
  return {
    from: formatInstant(compare.from, layout),
    to: formatInstant(compare.to, layout),
  };
}

export function formatShare(share: number | null): string {
  if (share === null || !Number.isFinite(share)) return '—';
  const percent = share * 100;
  return percent > 0 && percent < 0.1 ? '<0.1%' : `${percent.toFixed(1)}%`;
}
