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

/** Default number of leaderboard standings rendered initially and per "Show more" step. */
export const RANKING_PAGE_SIZE = 50;

/** Beyond this many visible rows, switch to windowed virtualization to keep DOM size bounded. */
export const RANKING_VIRTUALIZE_THRESHOLD = 80;

/** Rows pre-rendered above and below the viewport so rapid scrolls never reveal blank seams. */
export const RANKING_VIRTUAL_OVERSCAN_ROWS = 8;

/** Quantization stride (in rows) so scrolling within a 352px band performs zero React work. */
export const RANKING_VIRTUAL_STRIDE_ROWS = 8;

export interface RankingVirtualBand {
  /** Exclusive lower bound on `scrollTop` inside which `(startIndex, endIndex)` stays identical. */
  readonly minScrollTop: number;
  /** Exclusive upper bound on `scrollTop` inside which `(startIndex, endIndex)` stays identical. */
  readonly maxScrollTop: number;
  readonly count: number;
  readonly rowHeight: number;
  readonly scrollMargin: number;
  readonly viewportHeight: number;
  readonly overscanRows: number;
  readonly strideRows: number;
}

export interface RankingVirtualWindow {
  readonly startIndex: number;
  readonly endIndex: number;
  readonly totalHeight: number;
  readonly band: RankingVirtualBand;
}

/**
 * Computes the fixed-height, stride-quantized virtualized slice for leaderboard rows in O(1),
 * returning the open `scrollTop` band inside which both `startIndex` and `endIndex` remain
 * invariant so scroll frames inside the band trigger zero React renders or DOM writes.
 */
export function computeRankingVirtualWindow({
  count,
  rowHeight,
  scrollTop,
  scrollMargin,
  viewportHeight,
  overscanRows = RANKING_VIRTUAL_OVERSCAN_ROWS,
  strideRows = RANKING_VIRTUAL_STRIDE_ROWS,
}: {
  count: number;
  rowHeight: number;
  scrollTop: number;
  scrollMargin: number;
  viewportHeight: number;
  overscanRows?: number;
  strideRows?: number;
}): RankingVirtualWindow {
  const safeRowHeight = Math.max(1, rowHeight);
  const safeViewport = Math.max(1, viewportHeight);
  const overscan = Math.max(0, Math.floor(overscanRows));
  const stride = Math.max(1, Math.floor(strideRows));

  if (count <= 0) {
    return {
      startIndex: 0,
      endIndex: -1,
      totalHeight: 0,
      band: {
        minScrollTop: Number.NEGATIVE_INFINITY,
        maxScrollTop: Number.POSITIVE_INFINITY,
        count: 0,
        rowHeight: safeRowHeight,
        scrollMargin,
        viewportHeight: safeViewport,
        overscanRows: overscan,
        strideRows: stride,
      },
    };
  }

  const totalHeight = count * safeRowHeight;
  const relTop = scrollTop - scrollMargin;
  const rawStart = Math.max(0, Math.floor(relTop / safeRowHeight) - overscan);
  const maxStart = Math.max(0, Math.floor((count - 1) / stride) * stride);
  const startIndex = Math.min(maxStart, Math.floor(rawStart / stride) * stride);
  // Span covers the full viewport plus top/bottom overscan and one stride so both edges
  // advance in lockstep once every `stride * rowHeight` pixels instead of twice per stride.
  const windowCount = Math.ceil(safeViewport / safeRowHeight) + 2 * overscan + stride;
  const endIndex = Math.min(count - 1, startIndex + windowCount - 1);

  const minScrollTop = startIndex === 0
    ? Number.NEGATIVE_INFINITY
    : scrollMargin + (startIndex + overscan) * safeRowHeight;
  const maxScrollTop = startIndex >= maxStart
    ? Number.POSITIVE_INFINITY
    : scrollMargin + (startIndex + stride + overscan) * safeRowHeight;

  return {
    startIndex,
    endIndex,
    totalHeight,
    band: {
      minScrollTop,
      maxScrollTop,
      count,
      rowHeight: safeRowHeight,
      scrollMargin,
      viewportHeight: safeViewport,
      overscanRows: overscan,
      strideRows: stride,
    },
  };
}

/** Reports whether `scrollTop` remains strictly inside the active stride band (O(1)). */
export function isRankingScrollInsideBand(
  band: RankingVirtualBand | null,
  {
    count,
    rowHeight,
    scrollTop,
    scrollMargin,
    viewportHeight,
    overscanRows = RANKING_VIRTUAL_OVERSCAN_ROWS,
    strideRows = RANKING_VIRTUAL_STRIDE_ROWS,
  }: {
    count: number;
    rowHeight: number;
    scrollTop: number;
    scrollMargin: number;
    viewportHeight: number;
    overscanRows?: number;
    strideRows?: number;
  },
): boolean {
  if (!band) return false;
  const safeRowHeight = Math.max(1, rowHeight);
  const safeViewport = Math.max(1, viewportHeight);
  const overscan = Math.max(0, Math.floor(overscanRows));
  const stride = Math.max(1, Math.floor(strideRows));
  if (
    band.count !== count
    || band.rowHeight !== safeRowHeight
    || band.scrollMargin !== scrollMargin
    || band.viewportHeight !== safeViewport
    || band.overscanRows !== overscan
    || band.strideRows !== stride
  ) {
    return false;
  }
  return scrollTop > band.minScrollTop && scrollTop < band.maxScrollTop;
}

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
  /** Content-derived digest of the ordered standings snapshot used to keep paginated fetches consistent. */
  snapshot_version?: string;
  my_client_id?: string;
  my_entry?: RankingLeaderboardEntry | null;
  /** Immediate neighbor (place above, or runner-up when No. 1) so gap badges remain exact on sliced responses. */
  my_neighbor?: RankingLeaderboardEntry | null;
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

const BOARD_READINGS_CACHE = new WeakMap<RankingLeaderboardResponse, ReadonlyMap<string, RankingLeaderboardEntry>>();

function indexSingleBoard(board: RankingLeaderboardResponse): ReadonlyMap<string, RankingLeaderboardEntry> {
  const cached = BOARD_READINGS_CACHE.get(board);
  if (cached) return cached;
  const standings = new Map<string, RankingLeaderboardEntry>();
  const { entries } = board;
  for (let i = 0; i < entries.length; i += 1) {
    const entry = entries[i]!;
    standings.set(entry.client_id, entry);
  }
  // The reader's own standing can lie outside the published entries; it still has a place.
  const mine = board.my_entry;
  if (mine && !standings.has(mine.client_id)) standings.set(mine.client_id, mine);
  BOARD_READINGS_CACHE.set(board, standings);
  return standings;
}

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
    readings[board.board] = indexSingleBoard(board);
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

const DIGITS_ONLY_PATTERN = /^\d+$/;

const ZH_COUNT_UNITS = [
  { base: 10_000, bigBase: 10_000n, suffix: '\u4e07' },
  { base: 100_000_000, bigBase: 100_000_000n, suffix: '\u4ebf' },
] as const;

const EN_COUNT_UNITS = [
  { base: 1_000, bigBase: 1_000n, suffix: 'K' },
  { base: 1_000_000, bigBase: 1_000_000n, suffix: 'M' },
  { base: 1_000_000_000, bigBase: 1_000_000_000n, suffix: 'B' },
  { base: 1_000_000_000_000, bigBase: 1_000_000_000_000n, suffix: 'T' },
] as const;

const DURATION_UNITS = [
  { size: 86_400n, unit: 'd' },
  { size: 3_600n, unit: 'h' },
  { size: 60n, unit: 'm' },
  { size: 1n, unit: 's' },
] as const;

/** Inserts ASCII thousands commas into an arbitrary-length unsigned digit string without ICU/BigInt overhead. */
function groupIntegerDigits(digits: string): string {
  let start = 0;
  const len = digits.length;
  while (start < len - 1 && digits.charCodeAt(start) === 48) start += 1;
  const clean = start === 0 ? digits : digits.slice(start);
  const n = clean.length;
  if (n <= 3) return clean;
  const head = n % 3 || 3;
  let out = clean.slice(0, head);
  for (let i = head; i < n; i += 3) {
    out += `,${clean.slice(i, i + 3)}`;
  }
  return out;
}

function formatScaledHundredths(scaled: number, suffix: string): string {
  const whole = Math.floor(scaled / 100);
  const frac = scaled - whole * 100;
  return `${whole}.${frac < 10 ? `0${frac}` : frac} ${suffix}`;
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
  if (!DIGITS_ONLY_PATTERN.test(raw)) return raw;
  if (style === 'full') return groupIntegerDigits(raw);

  // Up to 13 digits (9.99T), count * 100 + base/2 stays strictly below Number.MAX_SAFE_INTEGER
  // so IEEE-754 integer arithmetic matches BigInt half-up scaling bit-for-bit without heap allocs.
  if (raw.length <= 13) {
    const count = Number(raw);
    if (style === 'zh' && isChineseLanguage(lang)) {
      if (count < 10_000) return groupIntegerDigits(raw);
      let index = count >= ZH_COUNT_UNITS[1].base ? 1 : 0;
      let scaled = Math.floor((count * 100 + ZH_COUNT_UNITS[index].base / 2) / ZH_COUNT_UNITS[index].base);
      if (scaled >= 1_000_000 && index === 0) {
        index = 1;
        scaled = Math.floor((count * 100 + ZH_COUNT_UNITS[index].base / 2) / ZH_COUNT_UNITS[index].base);
      }
      return formatScaledHundredths(scaled, ZH_COUNT_UNITS[index].suffix);
    }
    if (count < 1_000) return String(count);
    let index = 0;
    for (let i = EN_COUNT_UNITS.length - 1; i >= 0; i -= 1) {
      if (count >= EN_COUNT_UNITS[i]!.base) {
        index = i;
        break;
      }
    }
    let scaled = Math.floor((count * 100 + EN_COUNT_UNITS[index]!.base / 2) / EN_COUNT_UNITS[index]!.base);
    if (scaled >= 100_000 && index < EN_COUNT_UNITS.length - 1) {
      index += 1;
      scaled = Math.floor((count * 100 + EN_COUNT_UNITS[index]!.base / 2) / EN_COUNT_UNITS[index]!.base);
    }
    return formatScaledHundredths(scaled, EN_COUNT_UNITS[index]!.suffix);
  }

  const count = BigInt(raw);
  if (style === 'zh' && isChineseLanguage(lang)) {
    let index = count >= ZH_COUNT_UNITS[1].bigBase ? 1 : 0;
    let scaled = (count * 100n + ZH_COUNT_UNITS[index].bigBase / 2n) / ZH_COUNT_UNITS[index].bigBase;
    if (scaled >= 1_000_000n && index === 0) {
      index = 1;
      scaled = (count * 100n + ZH_COUNT_UNITS[index].bigBase / 2n) / ZH_COUNT_UNITS[index].bigBase;
    }
    return `${scaled / 100n}.${String(scaled % 100n).padStart(2, '0')} ${ZH_COUNT_UNITS[index].suffix}`;
  }

  let index = 0;
  for (let i = EN_COUNT_UNITS.length - 1; i >= 0; i -= 1) {
    if (count >= EN_COUNT_UNITS[i]!.bigBase) {
      index = i;
      break;
    }
  }
  let scaled = (count * 100n + EN_COUNT_UNITS[index]!.bigBase / 2n) / EN_COUNT_UNITS[index]!.bigBase;
  if (scaled >= 100_000n && index < EN_COUNT_UNITS.length - 1) {
    index += 1;
    scaled = (count * 100n + EN_COUNT_UNITS[index]!.bigBase / 2n) / EN_COUNT_UNITS[index]!.bigBase;
  }
  return `${scaled / 100n}.${String(scaled % 100n).padStart(2, '0')} ${EN_COUNT_UNITS[index]!.suffix}`;
}

export function formatRankingExactCount(raw: string | null | undefined): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  if (!DIGITS_ONLY_PATTERN.test(raw)) return raw;
  return groupIntegerDigits(raw);
}

/**
 * Adaptive millisecond duration formatter matching upstream's exact presentation
 * rules (`0 ms`, `<1 ms`, `ms`, `s`, `m`, `h`, `d`, `—` for null).
 */
export function formatRankingDuration(raw: string | number | null | undefined): string {
  if (raw === null || raw === undefined || raw === '') return '—';
  const text = typeof raw === 'number' ? (Number.isFinite(raw) ? raw.toFixed(2) : '') : raw.trim();
  if (!DECIMAL_PATTERN.test(text)) return text || '—';

  const dot = text.indexOf('.');
  const whole = dot < 0 ? text : text.slice(0, dot);
  const fraction = dot < 0 ? '' : text.slice(dot + 1);
  const fracTwo = (fraction.length === 0 ? 0
    : fraction.length === 1 ? Number(fraction) * 10
      : Number(fraction.slice(0, 2)));

  // Fast integer-number path for typical durations up to 12 whole digits (~31 years in ms).
  if (whole.length <= 12) {
    const ticks = Number(whole) * 100 + fracTwo;
    if (ticks === 0) return /[1-9]/.test(text) ? '<1 ms' : '0 ms';
    if (ticks < 100) return '<1 ms';
    if (ticks < 100_000) {
      const milliseconds = Math.floor((ticks + 50) / 100);
      if (milliseconds < 1_000) return `${milliseconds} ms`;
    }
    if (ticks < 6_000_000) {
      const places = ticks < 1_000_000 ? 100 : 10;
      const step = 100_000 / places;
      const seconds = Math.floor((ticks + step / 2) / step);
      if (seconds < 60 * places) {
        const wholeSec = Math.floor(seconds / places);
        const rem = seconds - wholeSec * places;
        if (rem === 0) return `${wholeSec} s`;
        const decimal = String(rem).padStart(places === 100 ? 2 : 1, '0').replace(/0+$/, '');
        return `${wholeSec}.${decimal} s`;
      }
    }
  }

  const ticks = BigInt(whole) * 100n + BigInt(fracTwo);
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
  const parts: string[] = [];
  for (const { size, unit } of DURATION_UNITS) {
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
  const dot = raw.indexOf('.');
  const whole = dot < 0 ? raw : raw.slice(0, dot);
  const grouped = groupIntegerDigits(whole);
  return dot < 0 ? `$${grouped}` : `$${grouped}.${raw.slice(dot + 1)}`;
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
  fallbackMine?: RankingLeaderboardEntry | null,
  fallbackNeighbor?: RankingLeaderboardEntry | null,
): RankingNeighborGap | null {
  const index = entries.findIndex((entry) => entry.client_id === clientId);
  let mine: RankingLeaderboardEntry | undefined;
  let other: RankingLeaderboardEntry | undefined;
  let isLeader: boolean;
  if (index >= 0) {
    mine = entries[index];
    other = index > 0 ? entries[index - 1] : entries[1];
    isLeader = index === 0;
  } else if (fallbackMine && fallbackMine.client_id === clientId && fallbackNeighbor) {
    mine = fallbackMine;
    other = fallbackNeighbor;
    isLeader = fallbackMine.rank === 1;
  } else {
    return null;
  }
  if (!mine || !other) return null;
  const mineValue = parseHundredths(mine.metric);
  const otherValue = parseHundredths(other.metric);
  if (mineValue === null || otherValue === null) return null;
  const difference = isLeader ? mineValue - otherValue : otherValue - mineValue;
  if (difference <= 0n) return { kind: 'tied', neighbor: other };
  return { kind: isLeader ? 'ahead' : 'behind', neighbor: other, gap: formatHundredths(difference, board) };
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

interface SearchIndexEntry {
  lowerName: string;
  clientId: string;
  rankTag: string;
}

const SEARCH_INDEX_CACHE = new WeakMap<readonly RankingLeaderboardEntry[], SearchIndexEntry[]>();

function getSearchIndex(entries: readonly RankingLeaderboardEntry[]): SearchIndexEntry[] {
  let index = SEARCH_INDEX_CACHE.get(entries);
  if (!index) {
    index = new Array<SearchIndexEntry>(entries.length);
    for (let i = 0; i < entries.length; i += 1) {
      const entry = entries[i]!;
      index[i] = {
        lowerName: entry.display_name.toLowerCase(),
        clientId: entry.client_id,
        rankTag: `#${entry.rank}`,
      };
    }
    SEARCH_INDEX_CACHE.set(entries, index);
  }
  return index;
}

export function filterRankingEntries(
  entries: readonly RankingLeaderboardEntry[],
  query: string,
): RankingLeaderboardEntry[] {
  const needle = query.trim().toLowerCase();
  if (!needle) return [...entries];
  const index = getSearchIndex(entries);
  const result: RankingLeaderboardEntry[] = [];
  for (let i = 0; i < entries.length; i += 1) {
    const item = index[i]!;
    if (
      item.lowerName.includes(needle)
      || item.clientId === needle
      || item.rankTag === needle
    ) {
      result.push(entries[i]!);
    }
  }
  return result;
}

function clampUnit(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return 0;
  if (value >= 1) return 1;
  return value;
}

function parseSafeHundredthsNumber(raw: string): number | null {
  if (!DECIMAL_PATTERN.test(raw)) return null;
  const dot = raw.indexOf('.');
  const whole = dot < 0 ? raw : raw.slice(0, dot);
  if (whole.length > 10) return null; // val * 1000 must stay within MAX_SAFE_INTEGER
  const frac = dot < 0 ? 0
    : dot + 2 === raw.length ? Number(raw.slice(dot + 1)) * 10
      : Number(raw.slice(dot + 1, dot + 3));
  return Number(whole) * 100 + frac;
}

/**
 * Builds a pre-parsed ratio calculator for one board's leader metric so rendering a list of rows
 * does not re-parse the leader's decimal string on every row.
 */
export function createRankingMetricRatioFn(
  board: RankingBoard,
  leaderMetric: string | null | undefined,
): (entryMetric: string | null | undefined) => number {
  if (board === 'cache' || board === 'success') {
    return (entryMetric) => {
      if (!entryMetric) return 0;
      return clampUnit(Number.parseFloat(entryMetric) / 100);
    };
  }
  if (board === 'cost' || board === 'usage') {
    if (!leaderMetric) return () => 0;
    const maxSafe = parseSafeHundredthsNumber(leaderMetric);
    const maxBig = maxSafe !== null ? null : parseHundredths(leaderMetric);
    if (maxSafe !== null) {
      if (maxSafe <= 0) return () => 0;
      return (entryMetric) => {
        if (!entryMetric) return 0;
        const valSafe = parseSafeHundredthsNumber(entryMetric);
        if (valSafe !== null) {
          if (valSafe <= 0) return 0;
          if (valSafe >= maxSafe) return 1;
          return clampUnit(Math.floor((valSafe * 1000) / maxSafe) / 1000);
        }
        const valBig = parseHundredths(entryMetric);
        const bigLeader = BigInt(maxSafe);
        if (valBig === null || valBig <= 0n) return 0;
        if (valBig >= bigLeader) return 1;
        return clampUnit(Number((valBig * 1000n) / bigLeader) / 1000);
      };
    }
    if (maxBig === null || maxBig <= 0n) return () => 0;
    return (entryMetric) => {
      if (!entryMetric) return 0;
      const valBig = parseHundredths(entryMetric);
      if (valBig === null || valBig <= 0n) return 0;
      if (valBig >= maxBig) return 1;
      return clampUnit(Number((valBig * 1000n) / maxBig) / 1000);
    };
  }
  // ttft: lower latency yields a fuller bar relative to the fastest leader.
  const leaderMs = leaderMetric ? Number.parseFloat(leaderMetric) : Number.NaN;
  const hasValidLeader = Number.isFinite(leaderMs) && leaderMs >= 0;
  return (entryMetric) => {
    if (!entryMetric) return 0;
    const valMs = Number.parseFloat(entryMetric);
    if (!Number.isFinite(valMs) || valMs < 0) return 0;
    if (valMs === 0) return 1;
    if (!hasValidLeader || valMs <= leaderMs) return 1;
    return Math.max(0.06, clampUnit(leaderMs / valMs));
  };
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
  return createRankingMetricRatioFn(board, leaderMetric)(entryMetric);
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

export function rankingSnapshotKey(page: RankingLeaderboardResponse): string {
  const version = page.snapshot_version
    ? `v:${page.snapshot_version}`
    : `g:${page.generated_at}|n:${page.total_entries}`;
  return `${page.board}|${page.period}|${page.start}|${page.end ?? ''}|${version}`;
}

export interface RankingPagesCacheData {
  pages: RankingLeaderboardResponse[];
  pageParams: number[];
}

/**
 * Merges a freshly fetched page-0 (or full) leaderboard response into an existing infinite-query
 * cache entry: when the snapshot matches, preserves already-loaded tail pages and offsets so
 * refreshing keeps list geometry intact; when the snapshot changed, restarts from page 0.
 */
export function mergeRefreshedRankingPages(
  existing: RankingPagesCacheData | undefined,
  freshPage: RankingLeaderboardResponse,
  isFull: boolean,
): RankingPagesCacheData {
  if (isFull || !existing || existing.pages.length === 0) {
    return { pages: [freshPage], pageParams: [0] };
  }
  const freshKey = rankingSnapshotKey(freshPage);
  const firstExisting = existing.pages[0]!;
  if (rankingSnapshotKey(firstExisting) !== freshKey) {
    return { pages: [freshPage], pageParams: [0] };
  }
  if (existing.pages.length === 1 && firstExisting.entries.length > freshPage.entries.length) {
    return {
      pages: [{
        ...firstExisting,
        my_client_id: freshPage.my_client_id,
        my_entry: freshPage.my_entry,
        my_neighbor: freshPage.my_neighbor,
      }],
      pageParams: [existing.pageParams[0] ?? 0],
    };
  }
  if (firstExisting.entries.length !== freshPage.entries.length) {
    return { pages: [freshPage], pageParams: [0] };
  }
  const pages: RankingLeaderboardResponse[] = [freshPage];
  const pageParams: number[] = [existing.pageParams[0] ?? 0];
  for (let i = 1; i < existing.pages.length; i += 1) {
    const tail = existing.pages[i]!;
    if (rankingSnapshotKey(tail) !== freshKey) break;
    pages.push({
      ...tail,
      my_client_id: freshPage.my_client_id,
      my_entry: freshPage.my_entry,
      my_neighbor: freshPage.my_neighbor,
    });
    pageParams.push(existing.pageParams[i] ?? pageParams[i - 1]! + pages[i - 1]!.entries.length);
  }
  return { pages, pageParams };
}

/**
 * Reports whether an appended page belongs to a different upstream standings snapshot than page 0,
 * meaning the paginated series must restart from offset 0 instead of stitching mixed snapshots.
 */
export function hasRankingSnapshotMismatch(
  pages: readonly RankingLeaderboardResponse[] | undefined,
): boolean {
  if (!pages || pages.length <= 1) return false;
  const baseKey = rankingSnapshotKey(pages[0]!);
  for (let i = 1; i < pages.length; i += 1) {
    if (rankingSnapshotKey(pages[i]!) !== baseKey) return true;
  }
  return false;
}

/**
 * Computes the next zero-based offset for infinite-scroll leaderboard pagination,
 * returning `undefined` when all standings are loaded, a snapshot mismatch requires restart,
 * or the server returns a non-paginated full response (such as static demo exports) or a short/empty final page.
 */
export function nextRankingPageOffset(
  lastPage: RankingLeaderboardResponse,
  allPages: readonly RankingLeaderboardResponse[],
  lastPageOffset: number,
  pageSize = RANKING_PAGE_SIZE,
): number | undefined {
  if (hasRankingSnapshotMismatch(allPages)) return undefined;
  const count = lastPage.entries.length;
  if (count === 0 || count < pageSize) return undefined;
  const nextOffset = lastPageOffset + count;
  if (nextOffset >= lastPage.total_entries) return undefined;
  // Guard against static/non-paginated backends that ignore offset and repeat page 0.
  if (allPages.length > 1) {
    const firstId = allPages[0]?.entries[0]?.client_id;
    if (firstId && lastPage.entries[0]?.client_id === firstId) return undefined;
  }
  return nextOffset;
}

/**
 * Merges lazily fetched leaderboard pages into a single deduplicated response while
 * refusing to stitch pages from different upstream snapshots and zero-copy fast-pathing
 * the single-page initial top-50 load.
 */
export function mergeRankingLeaderboardPages(
  pages: readonly RankingLeaderboardResponse[] | undefined,
): RankingLeaderboardResponse | undefined {
  if (!pages || pages.length === 0) return undefined;
  if (pages.length === 1) return pages[0];
  const first = pages[0]!;
  const baseKey = rankingSnapshotKey(first);
  let lastCompatible = first;
  const seen = new Set<string>();
  const entries: RankingLeaderboardEntry[] = [];
  for (let p = 0; p < pages.length; p += 1) {
    const page = pages[p]!;
    if (p > 0 && rankingSnapshotKey(page) !== baseKey) break;
    lastCompatible = page;
    const list = page.entries;
    for (let i = 0; i < list.length; i += 1) {
      const entry = list[i]!;
      if (seen.has(entry.client_id)) continue;
      seen.add(entry.client_id);
      entries.push(entry);
    }
  }
  if (lastCompatible === first) return first;
  return {
    ...lastCompatible,
    my_client_id: lastCompatible.my_client_id ?? first.my_client_id,
    my_entry: lastCompatible.my_entry ?? first.my_entry,
    my_neighbor: lastCompatible.my_neighbor ?? first.my_neighbor,
    total_entries: Math.max(lastCompatible.total_entries, entries.length),
    entries,
  };
}
