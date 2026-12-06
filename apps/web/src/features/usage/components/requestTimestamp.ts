import { getTimeZone } from '../../../shared/utils/time';
import { registerTestResetter } from '../../../shared/utils/testReset';

const PARTS: Intl.DateTimeFormatOptions = {
  year: 'numeric',
  month: '2-digit',
  day: '2-digit',
  hour: '2-digit',
  minute: '2-digit',
  second: '2-digit',
  hourCycle: 'h23',
};

const QUARTER_HOUR_MS = 15 * 60 * 1000;
const MAX_OFFSET_BUCKETS = 512;

const PAD2: readonly string[] = Array.from({ length: 100 }, (_, i) => (i < 10 ? `0${i}` : `${i}`));
const PAD3: readonly string[] = Array.from({ length: 1000 }, (_, i) =>
  i < 10 ? `00${i}` : i < 100 ? `0${i}` : `${i}`,
);

let formatterZone = '';
let formatter: Intl.DateTimeFormat | undefined;
// Maps floor(timestamp / 900_000) to the verified UTC offset in ms for that quarter-hour,
// or NaN if the offset changes within the quarter-hour (e.g. historical LMT or a DST boundary).
const bucketOffsets = new Map<number, number>();

registerTestResetter(() => {
  formatterZone = '';
  formatter = undefined;
  bucketOffsets.clear();
});

// One formatter per display zone, reused for every row. Constructing a zoned date
// per row resolves the zone again each time, and a scrolling request list formats
// a timestamp for every row it mounts.
function zoneFormatter(): Intl.DateTimeFormat {
  const zone = getTimeZone();
  if (!formatter || formatterZone !== zone) {
    formatter = new Intl.DateTimeFormat('en-US', { ...PARTS, timeZone: zone });
    formatterZone = zone;
    bucketOffsets.clear();
  }
  return formatter;
}

function readPartsViaIntl(fmt: Intl.DateTimeFormat, timestamp: number) {
  let year = 0;
  let month = 0;
  let day = 0;
  let hour = 0;
  let minute = 0;
  let second = 0;
  let yearStr = '';
  let monthStr = '';
  let dayStr = '';
  let hourStr = '';
  let minuteStr = '';
  let secondStr = '';
  for (const part of fmt.formatToParts(timestamp)) {
    switch (part.type) {
      case 'year':
        yearStr = part.value;
        year = Number(part.value);
        break;
      case 'month':
        monthStr = part.value;
        month = Number(part.value);
        break;
      case 'day':
        dayStr = part.value;
        day = Number(part.value);
        break;
      case 'hour':
        hour = Number(part.value);
        if (hour === 24) {
          hour = 0;
          hourStr = '00';
        } else {
          hourStr = part.value;
        }
        break;
      case 'minute':
        minuteStr = part.value;
        minute = Number(part.value);
        break;
      case 'second':
        secondStr = part.value;
        second = Number(part.value);
        break;
    }
  }
  return { year, month, day, hour, minute, second, yearStr, monthStr, dayStr, hourStr, minuteStr, secondStr };
}

function probeOffsetMs(fmt: Intl.DateTimeFormat, ms: number): number {
  const wholeSecMs = Math.floor(ms / 1000) * 1000;
  const p = readPartsViaIntl(fmt, wholeSecMs);
  const localAsUtc = Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second);
  return localAsUtc - wholeSecMs;
}

function cachedOffsetMs(fmt: Intl.DateTimeFormat, timestamp: number): number {
  const bucket = Math.floor(timestamp / QUARTER_HOUR_MS);
  const existing = bucketOffsets.get(bucket);
  if (existing !== undefined) return existing;
  const startMs = bucket * QUARTER_HOUR_MS;
  const startOffset = probeOffsetMs(fmt, startMs);
  const endOffset = probeOffsetMs(fmt, startMs + QUARTER_HOUR_MS - 1);
  const resolved = startOffset === endOffset ? startOffset : Number.NaN;
  if (bucketOffsets.size >= MAX_OFFSET_BUCKETS) {
    const oldest = bucketOffsets.keys().next().value;
    if (oldest !== undefined) bucketOffsets.delete(oldest);
  }
  bucketOffsets.set(bucket, resolved);
  return resolved;
}

// Howard Hinnant's civil-from-days integer calendar conversion: turns epoch days (1970-01-01 = 0)
// into Gregorian (year, month, day) with zero Date or Intl allocations.
function formatCivilParts(totalSec: number): { year: number; month: number; day: number; hour: number; minute: number; second: number } {
  const z = Math.floor(totalSec / 86400);
  const remDay = totalSec - z * 86400;
  const hour = (remDay / 3600) | 0;
  const remHour = remDay - hour * 3600;
  const minute = (remHour / 60) | 0;
  const second = remHour - minute * 60;

  const zz = z + 719468;
  const era = Math.floor(zz / 146097);
  const doe = zz - era * 146097;
  const yoe = Math.floor((doe - Math.floor(doe / 1460) + Math.floor(doe / 36524) - Math.floor(doe / 146096)) / 365);
  const y = yoe + era * 400;
  const doy = doe - (365 * yoe + Math.floor(yoe / 4) - Math.floor(yoe / 100));
  const mp = Math.floor((5 * doy + 2) / 153);
  const day = doy - Math.floor((153 * mp + 2) / 5) + 1;
  const month = mp < 10 ? mp + 3 : mp - 9;
  const year = y + (month <= 2 ? 1 : 0);
  return { year, month, day, hour, minute, second };
}

function formatYear4(year: number): string {
  if (year >= 1000 && year <= 9999) return String(year);
  return String(year).padStart(4, '0');
}

export function formatRequestTimestamp(timestamp: number): { shortTime: string; fullTime: string } {
  const fmt = zoneFormatter();
  // Fast integer path for standard post-epoch timestamps inside a verified constant-offset bucket.
  if (Number.isFinite(timestamp) && timestamp >= 0 && timestamp <= 253_402_300_799_999) {
    const offsetMs = cachedOffsetMs(fmt, timestamp);
    if (Number.isFinite(offsetMs)) {
      const wholeMs = Math.trunc(timestamp);
      const ms = wholeMs % 1000;
      const localSec = Math.floor((wholeMs + offsetMs) / 1000);
      const c = formatCivilParts(localSec);
      const shortTime = `${PAD2[c.month]}-${PAD2[c.day]} ${PAD2[c.hour]}:${PAD2[c.minute]}:${PAD2[c.second]}`;
      return {
        shortTime,
        fullTime: `${formatYear4(c.year)}-${shortTime}.${PAD3[ms]}`,
      };
    }
  }
  const p = readPartsViaIntl(fmt, timestamp);
  const shortTime = `${p.monthStr}-${p.dayStr} ${p.hourStr}:${p.minuteStr}:${p.secondStr}`;
  // No zone offset has a sub-second part, so the fraction is the instant's own;
  // the double modulo keeps it positive before the epoch.
  const milliseconds = ((Math.trunc(timestamp) % 1000) + 1000) % 1000;
  return {
    shortTime,
    fullTime: `${p.yearStr}-${shortTime}.${PAD3[milliseconds]}`,
  };
}

/** Formats local short/full labels plus UTC ISO-8601 datetime without constructing a Date object. */
export function formatRequestTimestampWithIso(timestamp: number): { shortTime: string; fullTime: string; isoTime: string } {
  const fmt = zoneFormatter();
  if (Number.isFinite(timestamp) && timestamp >= 0 && timestamp <= 253_402_300_799_999) {
    const wholeMs = Math.trunc(timestamp);
    const ms = wholeMs % 1000;
    const msStr = PAD3[ms];
    const utcSec = Math.floor(wholeMs / 1000);
    const offsetMs = cachedOffsetMs(fmt, timestamp);
    if (Number.isFinite(offsetMs)) {
      const localSec = Math.floor((wholeMs + offsetMs) / 1000);
      const local = formatCivilParts(localSec);
      const localYear = formatYear4(local.year);
      const shortTime = `${PAD2[local.month]}-${PAD2[local.day]} ${PAD2[local.hour]}:${PAD2[local.minute]}:${PAD2[local.second]}`;
      const fullTime = `${localYear}-${shortTime}.${msStr}`;
      const utc = localSec === utcSec ? local : formatCivilParts(utcSec);
      const utcYear = localSec === utcSec ? localYear : formatYear4(utc.year);
      const isoTime = `${utcYear}-${PAD2[utc.month]}-${PAD2[utc.day]}T${PAD2[utc.hour]}:${PAD2[utc.minute]}:${PAD2[utc.second]}.${msStr}Z`;
      return { shortTime, fullTime, isoTime };
    }
    const base = formatRequestTimestamp(timestamp);
    const utc = formatCivilParts(utcSec);
    return {
      shortTime: base.shortTime,
      fullTime: base.fullTime,
      isoTime: `${formatYear4(utc.year)}-${PAD2[utc.month]}-${PAD2[utc.day]}T${PAD2[utc.hour]}:${PAD2[utc.minute]}:${PAD2[utc.second]}.${msStr}Z`,
    };
  }
  const base = formatRequestTimestamp(timestamp);
  return {
    ...base,
    isoTime: new Date(timestamp).toISOString(),
  };
}
