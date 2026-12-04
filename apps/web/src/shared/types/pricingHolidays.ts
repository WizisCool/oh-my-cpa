/**
 * Built-in offline public holiday calendars and civil-date exclusion helpers for
 * time-of-day pricing tiers.
 *
 * Kept in lockstep with `internal/pricing/holidays.go` (verified by the logic test
 * suite) because the frontend Docker build stage copies only `apps/web/`, `packages/config/`, and `scripts/`.
 */

export const HOLIDAY_CALENDAR_CN = 'cn' as const;
export const MAX_EXCLUDE_DATES_PER_TIER = 64;
export const ALL_ISO_WEEKDAYS: readonly number[] = [1, 2, 3, 4, 5, 6, 7];

/**
 * Official Chinese statutory holiday off-days announced by the General Office of
 * the State Council (notices 2024/12, 2025/7, and 2026/10).
 * Weekend makeup workdays are intentionally excluded because Saturday and Sunday
 * remain ISO weekdays 6 and 7.
 */
export const CHINA_HOLIDAY_RANGES: readonly string[] = [
  // 2025 (State Council General Office notice 2024/12)
  '2025-01-01',
  '2025-01-28..2025-02-04',
  '2025-04-04..2025-04-06',
  '2025-05-01..2025-05-05',
  '2025-05-31..2025-06-02',
  '2025-10-01..2025-10-08',
  // 2026 (State Council General Office notice 2025/7)
  '2026-01-01..2026-01-03',
  '2026-02-15..2026-02-23',
  '2026-04-04..2026-04-06',
  '2026-05-01..2026-05-05',
  '2026-06-19..2026-06-21',
  '2026-09-25..2026-09-27',
  '2026-10-01..2026-10-07',
  // 2027 (State Council General Office notice 2026/10)
  '2027-01-01..2027-01-03',
  '2027-02-05..2027-02-13',
  '2027-04-03..2027-04-05',
  '2027-05-01..2027-05-05',
  '2027-06-09',
  '2027-09-15',
  '2027-10-01..2027-10-07',
];

export interface CivilDateRange {
  start: number; // YYYYMMDD
  end: number; // YYYYMMDD, inclusive
}

const CIVIL_DATE_RE = /^(\d{4})-(\d{2})-(\d{2})$/;

export function civilYMD(year: number, month: number, day: number): number {
  return year * 10000 + month * 100 + day;
}

export function formatCivilYMD(ymd: number): string {
  const year = Math.floor(ymd / 10000);
  const month = Math.floor(ymd / 100) % 100;
  const day = ymd % 100;
  return `${String(year).padStart(4, '0')}-${String(month).padStart(2, '0')}-${String(day).padStart(2, '0')}`;
}

export function nextCivilYMD(ymd: number): number {
  const year = Math.floor(ymd / 10000);
  const month = Math.floor(ymd / 100) % 100;
  const day = ymd % 100;
  const next = new Date(Date.UTC(year, month - 1, day + 1));
  return civilYMD(next.getUTCFullYear(), next.getUTCMonth() + 1, next.getUTCDate());
}

export function parseCivilDate(value: string): number | null {
  const match = CIVIL_DATE_RE.exec(value);
  if (!match) return null;
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  if (year < 1000 || year > 9999 || month < 1 || month > 12 || day < 1 || day > 31) return null;
  const utc = new Date(Date.UTC(year, month - 1, day));
  if (utc.getUTCFullYear() !== year || utc.getUTCMonth() !== month - 1 || utc.getUTCDate() !== day) return null;
  return civilYMD(year, month, day);
}

export function parseExcludeDateSpec(raw: string): CivilDateRange | null {
  const spec = raw.trim();
  if (!spec) return null;
  const sep = spec.indexOf('..');
  if (sep >= 0) {
    const startText = spec.slice(0, sep);
    const endText = spec.slice(sep + 2);
    if (endText.includes('..')) return null;
    const start = parseCivilDate(startText);
    const end = parseCivilDate(endText);
    if (start === null || end === null || start > end) return null;
    return { start, end };
  }
  const day = parseCivilDate(spec);
  return day === null ? null : { start: day, end: day };
}

export function mergeCivilDateRanges(ranges: readonly CivilDateRange[]): CivilDateRange[] {
  if (ranges.length <= 1) return ranges.map((range) => ({ ...range }));
  const sorted = ranges
    .map((range) => ({ ...range }))
    .sort((left, right) => left.start - right.start || left.end - right.end);
  const merged: CivilDateRange[] = [sorted[0]];
  for (let i = 1; i < sorted.length; i += 1) {
    const cur = sorted[i];
    const last = merged[merged.length - 1];
    if (cur.start <= nextCivilYMD(last.end)) {
      if (cur.end > last.end) last.end = cur.end;
    } else {
      merged.push(cur);
    }
  }
  return merged;
}

function compileRanges(specs: readonly string[]): readonly CivilDateRange[] {
  const parsed: CivilDateRange[] = [];
  for (const spec of specs) {
    const range = parseExcludeDateSpec(spec);
    if (!range) throw new Error(`Invalid built-in holiday range: ${spec}`);
    parsed.push(range);
  }
  return mergeCivilDateRanges(parsed);
}

const COMPILED_HOLIDAY_CALENDARS: Readonly<Record<string, readonly CivilDateRange[]>> = {
  [HOLIDAY_CALENDAR_CN]: compileRanges(CHINA_HOLIDAY_RANGES),
};

export function normalizeHolidayCalendar(value: string | null | undefined): string {
  return (value ?? '').trim().toLowerCase();
}

export function isValidHolidayCalendar(value: string): boolean {
  return Object.prototype.hasOwnProperty.call(COMPILED_HOLIDAY_CALENDARS, normalizeHolidayCalendar(value));
}

function inCivilDateRanges(ymd: number, ranges: readonly CivilDateRange[]): boolean {
  for (const range of ranges) {
    if (ymd < range.start) return false;
    if (ymd <= range.end) return true;
  }
  return false;
}

/**
 * Validates, sorts, and merges overlapping or adjacent civil-date exclusions.
 * Returns null if any entry is invalid or the list exceeds the server bound.
 */
export function canonicalExcludeDates(raw: readonly string[] | null | undefined): string[] | null {
  if (!raw || raw.length === 0) return [];
  if (raw.length > MAX_EXCLUDE_DATES_PER_TIER) return null;
  const parsed: CivilDateRange[] = [];
  for (const entry of raw) {
    const range = parseExcludeDateSpec(entry);
    if (!range) return null;
    parsed.push(range);
  }
  return mergeCivilDateRanges(parsed).map((range) =>
    range.start === range.end
      ? formatCivilYMD(range.start)
      : `${formatCivilYMD(range.start)}..${formatCivilYMD(range.end)}`,
  );
}

/**
 * Validates and canonicalizes an ISO weekday list (1=Mon..7=Sun).
 * Returns `{ valid: true, weekdays: undefined }` when all 7 days are selected
 * (matching omitted wire encoding), or `{ valid: false }` on empty/out-of-range input.
 */
export function normalizeWeekdays(
  weekdays: readonly number[] | null | undefined,
): { valid: true; weekdays: number[] | undefined } | { valid: false } {
  if (weekdays === null || weekdays === undefined) return { valid: true, weekdays: undefined };
  if (weekdays.length === 0 || weekdays.length > 7) return { valid: false };
  for (const day of weekdays) {
    if (!Number.isInteger(day) || day < 1 || day > 7) return { valid: false };
  }
  const unique = [...new Set(weekdays)].sort((a, b) => a - b);
  return { valid: true, weekdays: unique.length === 7 ? undefined : unique };
}

/**
 * Splits a sorted ISO weekday list into contiguous inclusive runs, e.g.
 * `[1,2,3,4,5]` -> `[[1,5]]`, `[1,2,3,6,7]` -> `[[1,3],[6,7]]`.
 */
export function groupContiguousWeekdays(weekdays: readonly number[]): Array<[number, number]> {
  const unique = [...new Set(weekdays.filter((day) => Number.isInteger(day) && day >= 1 && day <= 7))].sort((a, b) => a - b);
  const runs: Array<[number, number]> = [];
  for (const day of unique) {
    const last = runs[runs.length - 1];
    if (last && day === last[1] + 1) last[1] = day;
    else runs.push([day, day]);
  }
  return runs;
}

/**
 * Reports whether `ymd` is permitted by the tier's holiday calendar and custom
 * exclusions. Fails closed on unknown calendars or malformed stored specs.
 */
export function excludeDatesAllowYMD(
  ymd: number,
  holidayCalendar: string | undefined,
  excludeDates: readonly string[] | undefined,
): boolean {
  const calendar = normalizeHolidayCalendar(holidayCalendar);
  if (calendar === '' && (!excludeDates || excludeDates.length === 0)) return true;
  if (calendar !== '') {
    if (!isValidHolidayCalendar(calendar)) return false;
    const ranges = COMPILED_HOLIDAY_CALENDARS[calendar];
    if (!ranges || inCivilDateRanges(ymd, ranges)) return false;
  }
  if (excludeDates) {
    for (const raw of excludeDates) {
      const range = parseExcludeDateSpec(raw);
      if (!range) return false;
      if (ymd >= range.start && ymd <= range.end) return false;
    }
  }
  return true;
}
