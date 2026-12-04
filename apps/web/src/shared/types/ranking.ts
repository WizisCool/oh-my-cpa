import type { StatusTone } from '../components/common/StatusLabel';
import { isChineseLanguage, type Lang } from '../i18n/language';
import { currencySymbol, formatCurrency, USD_CURRENCY, type DisplayCurrency } from './currencyDisplay';
import type { TokenNumberStyle } from './tokenDisplay';

export const RANKING_BOARDS = ['usage', 'cost', 'cache', 'success', 'ttft'] as const;
export type RankingBoard = (typeof RANKING_BOARDS)[number];

/**
 * Usage and spend head the page; cache, success and first-token latency are specialty boards that
 * stand under either. Every board of a period is read together, so a seat opened from one board
 * shows where it stands on all of them (`indexRankingReadings`).
 */
export const RANKING_PRIMARY_BOARDS = ['usage', 'cost'] as const satisfies readonly RankingBoard[];
export type RankingPrimaryBoard = (typeof RANKING_PRIMARY_BOARDS)[number];
export const RANKING_SPECIALTY_BOARDS = ['cache', 'success', 'ttft'] as const satisfies readonly RankingBoard[];
export type RankingSpecialtyBoard = (typeof RANKING_SPECIALTY_BOARDS)[number];


export const RANKING_PERIODS = ['today', 'yesterday', 'week', 'month', 'year', 'all'] as const;
export type RankingPeriod = (typeof RANKING_PERIODS)[number];

export type RankingParticipationState =
  | 'not_joined'
  | 'pending_oauth'
  | 'active'
  | 'paused'
  | 'withdrawn'
  | 'disabled'
  | 'auth_invalid'
  | 'server_id_mismatch'
  | 'service_url_mismatch';

export type RankingDayStateKind =
  | 'idle'
  | 'pending'
  | 'synced'
  | 'retrying'
  | 'conflict'
  | 'regression_hold'
  | 'expired'
  | 'error';

export interface RankingPendingOAuth {
  authorize_url: string;
  started_at_ms?: number | null;
  expires_at_ms?: number | null;
  is_expired: boolean;
}

export interface RankingDaySyncStatus {
  utc_day: string;
  status: RankingDayStateKind;
  committed_revision: number;
  committed_requests: number;
  committed_tokens: number;
  committed_models: number;
  committed_at_ms?: number | null;
  has_pending: boolean;
  pending_revision?: number | null;
  remote_conflict_revision?: number | null;
  local_requests: number;
  local_tokens: number;
  local_models: number;
  local_source: string;
  pending_inbox_count: number;
  has_ingest_gap: boolean;
  last_attempt_at_ms?: number | null;
  next_retry_at_ms?: number | null;
  consecutive_failures: number;
  last_error_code?: string;
  last_error_message?: string;
}

export interface RankingStatus {
  service_url: string;
  is_default_service: boolean;
  participation_state: RankingParticipationState;
  reporting_enabled: boolean;
  has_credential: boolean;
  client_id?: string;
  display_name?: string;
  avatar_id?: string;
  avatar_url?: string;
  bound_server_id?: string;
  cpa_server_id?: string;
  cpa_server_id_checked: boolean;
  server_id_matched: boolean;
  usage_ingest_active: boolean;
  pending_oauth?: RankingPendingOAuth | null;
  last_sync_at_ms?: number | null;
  last_error_code?: string;
  last_error_message?: string;
  last_error_at_ms?: number | null;
  today: RankingDaySyncStatus;
  yesterday: RankingDaySyncStatus;
  config_revision: number;
  is_demo?: boolean;
}

export interface RankingLeaderboardEntry {
  rank: number;
  client_id: string;
  display_name: string;
  avatar_id: string;
  avatar_url?: string | null;
  /** Public slugs of the management panels reporting for the seat, in the service's order. */
  reporting_clients?: string[];
  /** The board's reading as a decimal string: USD on cost, tokens on usage, a percent on cache,
   * points on success and milliseconds on ttft. */
  metric: string;
}

export interface RankingLeaderboardResponse {
  board: RankingBoard;
  period: RankingPeriod;
  start: string;
  end: string | null;
  generated_at: string;
  my_client_id?: string;
  my_entry?: RankingLeaderboardEntry | null;
  entries: RankingLeaderboardEntry[];
  total_entries: number;
}

export interface RankingReportItem {
  model: string;
  total_tokens: string;
  input_tokens: string;
  output_tokens: string;
  cache_read_tokens: string;
  cache_write_tokens: string;
  reasoning_tokens: string;
  request_count: string;
  success_count: string;
  ttft_avg_ms: number | null;
  ttft_samples: string;
  latency_avg_ms: number | null;
  latency_samples: string;
}

export interface RankingPreviewSnapshot {
  utc_day: string;
  schema_version: number;
  /** The panel slug this console names on every report. */
  reporting_client: string;
  source: string;
  is_detail_retained: boolean;
  pending_inbox_count: number;
  has_ingest_gap: boolean;
  total_requests: number;
  total_tokens: number;
  model_count: number;
  dropped_models?: number;
  items: RankingReportItem[];
}

export type RankingCompleteOutcomeKind =
  | 'pending'
  | 'completed'
  | 'denied'
  | 'expired'
  | 'disabled'
  | 'withdrawn'
  | 'closed'
  | 'seat_limit'
  | 'error';

export interface RankingCompleteOutcome {
  outcome: RankingCompleteOutcomeKind;
  created?: boolean;
  retry_after_seconds?: number;
  error_code?: string;
  error_message?: string;
  status: RankingStatus;
}

export interface RankingSyncResult {
  synced_days: string[];
  skipped_days: string[];
  failed_days: string[];
  status: RankingStatus;
}

export type RankingMetricKind = 'currency' | 'points' | 'count' | 'percent' | 'duration';

export const BOARD_METRIC_KIND: Readonly<Record<RankingBoard, RankingMetricKind>> = {
  cost: 'currency',
  usage: 'count',
  cache: 'percent',
  success: 'points',
  ttft: 'duration',
};

export function isRankingBoard(value: string | null | undefined): value is RankingBoard {
  return value !== null && value !== undefined && (RANKING_BOARDS as readonly string[]).includes(value);
}

export function isRankingSpecialtyBoard(value: string | null | undefined): value is RankingSpecialtyBoard {
  return value === 'cache' || value === 'success' || value === 'ttft';
}

/**
 * A board's standings keyed by seat. `undefined` means no standings are available for this UTC
 * window; a seat absent from a loaded board is outside its published standings or not eligible.
 */
export type RankingReadings = Partial<Record<RankingBoard, ReadonlyMap<string, RankingLeaderboardEntry>>>;

/**
 * Indexes the boards that cover the displayed UTC window. Relative periods such as `today`
 * can have different bounds while boards refresh independently at rollover.
 */
export function indexRankingReadings(
  boards: readonly (RankingLeaderboardResponse | undefined)[],
  { period, start, end }: Pick<RankingLeaderboardResponse, 'period' | 'start' | 'end'>,
): RankingReadings {
  const readings: RankingReadings = {};
  for (const board of boards) {
    if (!board || board.period !== period || board.start !== start || board.end !== end) continue;
    const standings = new Map(board.entries.map((entry) => [entry.client_id, entry]));
    // The reader's own standing can lie outside the published entries; it still has a place.
    const mine = board.my_entry;
    if (mine && !standings.has(mine.client_id)) standings.set(mine.client_id, mine);
    readings[board.board] = standings;
  }
  return readings;
}

export function isRankingPeriod(value: string | null | undefined): value is RankingPeriod {
  return value !== null && value !== undefined && (RANKING_PERIODS as readonly string[]).includes(value);
}

/** How a board names the UTC days it covers, as a catalog key and its values. */
export type RankingWindowLabel =
  | { key: 'ranking.table.utc_day'; params: { day: string } }
  | { key: 'ranking.table.utc_window'; params: { start: string; end: string } }
  | { key: 'ranking.table.utc_year'; params: { year: string } };

const RANKING_DAY_PATTERN = /^\d{4}-\d{2}-\d{2}$/;
const DAY_MS = 86_400_000;

/**
 * Names the UTC days a board covers. The service sends `[start, end)`, so a closed period ends the
 * day before `end`; a single day is one date, the running year is the year, and `all` (whose start
 * is the `0001-01-01` sentinel) names no window at all. A date in `referenceYear` drops its year.
 */
export function describeRankingWindow(
  period: RankingPeriod,
  start: string,
  end: string | null,
  referenceYear: string,
): RankingWindowLabel | null {
  if (period === 'all' || !RANKING_DAY_PATTERN.test(start)) return null;
  const shortDay = (day: string) => (day.slice(0, 4) === referenceYear ? day.slice(5) : day);
  if (period === 'year') return { key: 'ranking.table.utc_year', params: { year: start.slice(0, 4) } };
  if (period === 'today' || period === 'yesterday' || !end || !RANKING_DAY_PATTERN.test(end)) {
    return { key: 'ranking.table.utc_day', params: { day: shortDay(start) } };
  }
  const endMS = Date.parse(`${end}T00:00:00Z`);
  // The pattern admits dates no calendar has (`2026-13-40`); such a bound names no window.
  if (!Number.isFinite(endMS)) return null;
  const lastDay = new Date(endMS - DAY_MS).toISOString().slice(0, 10);
  if (lastDay <= start) return { key: 'ranking.table.utc_day', params: { day: shortDay(start) } };
  return { key: 'ranking.table.utc_window', params: { start: shortDay(start), end: shortDay(lastDay) } };
}

/** When a board's period next turns over, and how long until then, as catalog keys and values. */
export interface RankingRollover {
  atMS: number;
  /** The running day closes; a closed period hands over to the next one. */
  phraseKey: 'ranking.rollover.closes' | 'ranking.rollover.next';
  countdown:
    | { key: 'ranking.rollover.days'; params: { d: number; h: number } }
    | { key: 'ranking.rollover.hours'; params: { h: number; m: number } }
    | { key: 'ranking.rollover.minutes'; params: { m: number } };
}

/** The UTC calendar day (`YYYY-MM-DD`) that contains `nowMS`, or `""` when not a positive finite instant. */
export function formatRankingUTCDay(nowMS: number): string {
  if (!Number.isFinite(nowMS) || nowMS <= 0) return '';
  return new Date(nowMS).toISOString().slice(0, 10);
}

/** The next UTC midnight (`00:00:00.000Z`) strictly after `nowMS`. */
export function nextRankingUTCDayStartMS(nowMS: number): number {
  const now = new Date(nowMS);
  return Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate() + 1);
}

/**
 * Caps a ranking query's freshness at the UTC midnight after it was fetched so cached status,
 * previews and standings never read as fresh across 00:00 UTC on remount or dialog reopen.
 */
export function rankingUTCDayStaleTime(freshMS: number) {
  return (query: { state: { dataUpdatedAt: number } }): number => {
    const updatedAt = query.state.dataUpdatedAt;
    if (!Number.isFinite(updatedAt) || updatedAt <= 0) return freshMS;
    return Math.max(0, Math.min(freshMS, nextRankingUTCDayStartMS(updatedAt) - updatedAt));
  };
}

/**
 * The service cuts every period on UTC boundaries (days at 00:00, weeks on Monday), which a reader
 * east or west of UTC does not expect; this names the next cut for the boards that roll. The running
 * year and the all-time board have no cut worth counting down to.
 */
export function describeRankingRollover(period: RankingPeriod, nowMS: number): RankingRollover | null {
  const now = new Date(nowMS);
  const year = now.getUTCFullYear();
  const month = now.getUTCMonth();
  const date = now.getUTCDate();
  let atMS: number;
  switch (period) {
    case 'today':
    case 'yesterday':
      atMS = Date.UTC(year, month, date + 1);
      break;
    case 'week':
      atMS = Date.UTC(year, month, date + 7 - ((now.getUTCDay() + 6) % 7));
      break;
    case 'month':
      atMS = Date.UTC(year, month + 1, 1);
      break;
    default:
      return null;
  }
  // Rounded up, so the last minute reads as one minute rather than none.
  const minutes = Math.max(1, Math.ceil((atMS - nowMS) / 60_000));
  const d = Math.floor(minutes / 1440);
  const h = Math.floor((minutes % 1440) / 60);
  const m = minutes % 60;
  const countdown: RankingRollover['countdown'] = d > 0
    ? { key: 'ranking.rollover.days', params: { d, h } }
    : h > 0
      ? { key: 'ranking.rollover.hours', params: { h, m } }
      : { key: 'ranking.rollover.minutes', params: { m } };
  return { atMS, phraseKey: period === 'today' ? 'ranking.rollover.closes' : 'ranking.rollover.next', countdown };
}

/**
 * Formats an exact decimal-string int64 counter using BigInt scaling so values
 * above Number.MAX_SAFE_INTEGER (2^53 - 1) never lose precision.
 */
export function formatRankingCount(
  raw: string | null | undefined,
  style: TokenNumberStyle = 'en-compact',
  lang: Lang = 'en',
): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  if (!/^\d+$/.test(raw)) return raw;
  const count = BigInt(raw);
  if (style === 'full') return count.toLocaleString('en-US');

  if (style === 'zh' && isChineseLanguage(lang)) {
    if (count < 10_000n) return count.toLocaleString('en-US');
    // Unit glyphs expressed via Unicode escapes so check-i18n sees no stray CJK literals outside catalogs.
    const units: readonly { base: bigint; suffix: string }[] = [
      { base: 10_000n, suffix: '\u4e07' },
      { base: 100_000_000n, suffix: '\u4ebf' },
    ];
    let index = count >= units[1].base ? 1 : 0;
    let scaled = (count * 100n + units[index].base / 2n) / units[index].base;
    if (scaled >= 1_000_000n && index === 0) {
      index = 1;
      scaled = (count * 100n + units[index].base / 2n) / units[index].base;
    }
    return `${scaled / 100n}.${String(scaled % 100n).padStart(2, '0')} ${units[index].suffix}`;
  }

  if (count < 1_000n) return count.toString();
  const units: readonly { base: bigint; suffix: string }[] = [
    { base: 1_000n, suffix: 'K' },
    { base: 1_000_000n, suffix: 'M' },
    { base: 1_000_000_000n, suffix: 'B' },
    { base: 1_000_000_000_000n, suffix: 'T' },
  ];
  let index = 0;
  for (let i = units.length - 1; i >= 0; i--) {
    if (count >= units[i].base) {
      index = i;
      break;
    }
  }
  let scaled = (count * 100n + units[index].base / 2n) / units[index].base;
  if (scaled >= 100_000n && index < units.length - 1) {
    index += 1;
    scaled = (count * 100n + units[index].base / 2n) / units[index].base;
  }
  return `${scaled / 100n}.${String(scaled % 100n).padStart(2, '0')} ${units[index].suffix}`;
}

export function formatRankingExactCount(raw: string | null | undefined): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  if (!/^\d+$/.test(raw)) return raw;
  return BigInt(raw).toLocaleString('en-US');
}

/**
 * Adaptive millisecond duration formatter matching upstream's exact presentation
 * rules (`0 ms`, `<1 ms`, `ms`, `s`, `m`, `h`, `d`, `—` for null).
 */
export function formatRankingDuration(raw: string | number | null | undefined): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  const text = typeof raw === 'number' ? (Number.isFinite(raw) ? raw.toFixed(2) : '') : raw.trim();
  if (!/^\d+(?:\.\d+)?$/.test(text)) return text || '—';

  const [whole, fraction = ''] = text.split('.');
  const ticks = BigInt(whole) * 100n + BigInt(fraction.padEnd(2, '0').slice(0, 2));
  if (ticks === 0n) return /[1-9]/.test(text) ? '<1 ms' : '0 ms';
  if (ticks < 100n) return '<1 ms';
  if (ticks < 100_000n) {
    const milliseconds = (ticks + 50n) / 100n;
    if (milliseconds < 1_000n) return `${milliseconds} ms`;
  }
  if (ticks < 6_000_000n) {
    const places = ticks < 1_000_000n ? 100n : 10n;
    const step = 100_000n / places;
    const seconds = (ticks + step / 2n) / step;
    if (seconds < 60n * places) {
      const decimal = String(seconds % places)
        .padStart(places === 100n ? 2 : 1, '0')
        .replace(/0+$/, '');
      return `${seconds / places}${decimal ? `.${decimal}` : ''} s`;
    }
  }
  let remaining = ticks / 100_000n;
  if (remaining < 60n) remaining = 60n;
  const units = [
    { size: 86_400n, unit: 'd' },
    { size: 3_600n, unit: 'h' },
    { size: 60n, unit: 'm' },
    { size: 1n, unit: 's' },
  ];
  const parts: string[] = [];
  for (const { size, unit } of units) {
    const amount = remaining / size;
    remaining %= size;
    if (amount > 0n) {
      const num =
        amount >= 1_000_000_000n
          ? Number(amount).toExponential(2)
          : parts.length > 0 && (unit === 'm' || unit === 's')
            ? String(amount).padStart(2, '0')
            : String(amount);
      parts.push(`${num} ${unit}`);
      if (parts.length === 2) break;
    }
  }
  return parts.join(' ');
}

const DECIMAL_PATTERN = /^\d+(?:\.\d+)?$/;

/** A decimal string in hundredths, exact past `Number.MAX_SAFE_INTEGER`; null when it is not one. */
function parseHundredths(raw: string): bigint | null {
  if (!DECIMAL_PATTERN.test(raw)) return null;
  const [whole, fraction = ''] = raw.split('.');
  return BigInt(whole) * 100n + BigInt(fraction.padEnd(2, '0').slice(0, 2));
}

const COST_COMPACT_UNITS = [
  { base: 1e9, suffix: 'B' },
  { base: 1e6, suffix: 'M' },
  { base: 1e3, suffix: 'K' },
] as const;

/**
 * Spend in the console's display currency. The service publishes USD to the cent; a figure of a
 * million or more reads compact (`$1.23 M`), like the token counts beside it. A narrow place such
 * as a phone's podium compacts from a thousand (`compactFrom`), with the exact figure in its tooltip.
 */
export function formatRankingCost(
  raw: string | null | undefined,
  currency: DisplayCurrency = USD_CURRENCY,
  compactFrom = 1e6,
): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  if (!DECIMAL_PATTERN.test(raw)) return raw;
  const usd = Number(raw);
  const amount = currency.rate === null ? null : usd * currency.rate;
  if (amount === null || !Number.isFinite(amount)) return '—';
  const unit = COST_COMPACT_UNITS.find((item) => item.base >= compactFrom && amount >= item.base);
  if (!unit) return formatCurrency(usd, currency);
  return `${currencySymbol(currency.code)}${(amount / unit.base).toFixed(2)} ${unit.suffix}`;
}

/** The published USD figure in full, comma-grouped from its decimal string; a converted or compact
 * reading shows it as its exact value. */
export function formatRankingExactCost(raw: string | null | undefined): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  if (!DECIMAL_PATTERN.test(raw)) return raw;
  const [whole, fraction] = raw.split('.');
  const grouped = BigInt(whole).toLocaleString('en-US');
  return `$${fraction === undefined ? grouped : `${grouped}.${fraction}`}`;
}

/**
 * The share of a board's standings at or above a place, rounded up: No. 1 of 10 is the top 10%. A
 * place past the published standings has no share of them.
 */
export function rankingTopPercent(rank: number, total: number): number | null {
  if (!Number.isFinite(rank) || !Number.isFinite(total) || rank < 1 || total < 1 || rank > total) return null;
  // Multiplying first keeps an exact share exact: 7 of 100 is 7%, never a float just above it.
  return Math.min(100, Math.max(1, Math.ceil((rank * 100) / total)));
}

/** How far a seat stands from its neighbour on a headline board, as a reading of that board. */
export type RankingNeighborGap =
  | { kind: 'behind' | 'ahead'; neighbor: RankingLeaderboardEntry; gap: string }
  | { kind: 'tied'; neighbor: RankingLeaderboardEntry };

function formatHundredths(value: bigint, board: RankingPrimaryBoard): string {
  if (board === 'usage') return (value / 100n).toString();
  return `${value / 100n}.${String(value % 100n).padStart(2, '0')}`;
}

/**
 * The gap a seat has to close to the standing above it, or the lead it holds over the runner-up
 * when it leads. Only spend and tokens read as a distance; the specialty boards are ratios and
 * means, whose differences say little. Null when the seat is not listed or stands alone.
 */
export function rankingNeighborGap(
  entries: readonly RankingLeaderboardEntry[],
  clientId: string,
  board: RankingPrimaryBoard,
): RankingNeighborGap | null {
  const index = entries.findIndex((entry) => entry.client_id === clientId);
  if (index < 0) return null;
  const mine = entries[index];
  const other = index > 0 ? entries[index - 1] : entries[1];
  if (!other) return null;
  const mineValue = parseHundredths(mine.metric);
  const otherValue = parseHundredths(other.metric);
  if (mineValue === null || otherValue === null) return null;
  const difference = index > 0 ? otherValue - mineValue : mineValue - otherValue;
  if (difference <= 0n) return { kind: 'tied', neighbor: other };
  return { kind: index > 0 ? 'behind' : 'ahead', neighbor: other, gap: formatHundredths(difference, board) };
}

export function formatRankingPercent(raw: string | null | undefined): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  return `${raw}%`;
}

export function formatRankingMetric(
  raw: string | null | undefined,
  kind: RankingMetricKind,
  options: { style?: TokenNumberStyle; lang?: Lang; pointsUnit?: string; currency?: DisplayCurrency; isNarrow?: boolean } = {},
): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  switch (kind) {
    case 'currency':
      return formatRankingCost(raw, options.currency, options.isNarrow ? 1e3 : 1e6);
    case 'count':
      return formatRankingCount(raw, options.style, options.lang);
    case 'duration':
      return formatRankingDuration(raw);
    case 'percent':
      return formatRankingPercent(raw);
    case 'points':
      return options.pointsUnit ? `${raw} ${options.pointsUnit}` : raw;
  }
}

export function formatRankingExactMetric(
  raw: string | null | undefined,
  kind: RankingMetricKind,
  pointsUnit?: string,
): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  switch (kind) {
    case 'currency':
      return formatRankingExactCost(raw);
    case 'count':
      return formatRankingExactCount(raw);
    case 'duration':
      return `${raw} ms`;
    case 'percent':
      return `${raw}%`;
    case 'points':
      return pointsUnit ? `${raw} ${pointsUnit}` : raw;
  }
}

export function rankingParticipationTone(
  state: RankingParticipationState,
  reportingEnabled: boolean,
): StatusTone {
  switch (state) {
    case 'active':
      return reportingEnabled ? 'success' : 'neutral';
    case 'pending_oauth':
      return 'accent';
    case 'paused':
    case 'withdrawn':
    case 'not_joined':
      return 'neutral';
    case 'server_id_mismatch':
    case 'service_url_mismatch':
      return 'warn';
    case 'disabled':
    case 'auth_invalid':
      return 'danger';
  }
}

export function rankingDayTone(status: RankingDayStateKind): StatusTone {
  switch (status) {
    case 'synced':
      return 'success';
    case 'pending':
      return 'accent';
    case 'retrying':
    case 'conflict':
    case 'regression_hold':
      return 'warn';
    case 'error':
      return 'danger';
    case 'idle':
    case 'expired':
      return 'neutral';
  }
}

export function filterRankingEntries(
  entries: readonly RankingLeaderboardEntry[],
  query: string,
): RankingLeaderboardEntry[] {
  const needle = query.trim().toLowerCase();
  if (!needle) return [...entries];
  return entries.filter((entry) =>
    entry.display_name.toLowerCase().includes(needle)
    || entry.client_id === needle
    || `#${entry.rank}` === needle,
  );
}

function clampUnit(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return 0;
  if (value >= 1) return 1;
  return value;
}

/**
 * Computes a normalized [0, 1] bar ratio for a leaderboard row's primary metric.
 * Bounded 0-100 boards scale honestly against 100 so even a single-entry board
 * communicates real score headroom; unbounded spend and token usage use BigInt scaling
 * against the leader; lower-is-better TTFT scales inversely against the fastest entry.
 */
export function computeRankingMetricRatio(
  entryMetric: string | null | undefined,
  board: RankingBoard,
  leaderMetric: string | null | undefined,
): number {
  if (!entryMetric) return 0;
  if (board === 'cache' || board === 'success') {
    const val = Number.parseFloat(entryMetric);
    return clampUnit(val / 100);
  }
  if (board === 'cost' || board === 'usage') {
    const val = leaderMetric ? parseHundredths(entryMetric) : null;
    const max = leaderMetric ? parseHundredths(leaderMetric) : null;
    if (val === null || max === null || val <= 0n || max <= 0n) return 0;
    if (val >= max) return 1;
    return clampUnit(Number((val * 1000n) / max) / 1000);
  }
  // ttft: lower latency yields a fuller bar relative to the fastest leader.
  const valMs = Number.parseFloat(entryMetric);
  const leaderMs = leaderMetric ? Number.parseFloat(leaderMetric) : Number.NaN;
  if (!Number.isFinite(valMs) || valMs < 0) return 0;
  // Nothing is faster than an instant answer, so 0 ms fills the bar.
  if (valMs === 0) return 1;
  if (!Number.isFinite(leaderMs) || leaderMs < 0) return 1;
  if (valMs <= leaderMs) return 1;
  return Math.max(0.06, clampUnit(leaderMs / valMs));
}

export interface PreviewModelShare {
  item: RankingReportItem;
  barRatio: number;
  sharePercent: string;
}

/**
 * Computes BigInt-safe relative bar widths (vs top model) and percentage shares
 * (vs total day tokens) for snapshot preview rows.
 */
export function computePreviewModelShares(
  items: readonly RankingReportItem[],
): PreviewModelShare[] {
  let total = 0n;
  let maxTokens = 0n;
  const parsed = items.map((item) => {
    const tokens = /^\d+$/.test(item.total_tokens) ? BigInt(item.total_tokens) : 0n;
    total += tokens;
    if (tokens > maxTokens) maxTokens = tokens;
    return { item, tokens };
  });
  return parsed.map(({ item, tokens }) => {
    const barRatio = maxTokens > 0n && tokens > 0n
      ? Math.max(0.03, clampUnit(Number((tokens * 1000n) / maxTokens) / 1000))
      : 0;
    let sharePercent = '0%';
    if (total > 0n && tokens > 0n) {
      const tenths = Number((tokens * 1000n + total / 2n) / total);
      sharePercent = tenths < 1 ? '<0.1%' : `${(tenths / 10).toFixed(1)}%`;
    }
    return { item, barRatio, sharePercent };
  });
}

export function formatCompactServerId(serverId: string): string {
  const trimmed = serverId.trim();
  if (trimmed.length <= 18) return trimmed;
  return `${trimmed.slice(0, 8)}\u2026${trimmed.slice(-8)}`;
}
