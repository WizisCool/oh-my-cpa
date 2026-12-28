/**
 * Re-basing the captured history onto the viewer's clock.
 *
 * The dataset is captured against one instant, and a demonstration that served those
 * timestamps unchanged would empty itself out: the console asks for "the last 24
 * hours", the captured answer describes a window that ended when the dataset was
 * generated, and within a day the newest chart is flat. So every response is moved
 * forward by a single delta as it is served.
 *
 * One delta for the whole response, rather than per field, is what keeps the panels
 * consistent with each other. A dashboard's window bounds, its bucket timestamps, its
 * tail's `as_of_ms` and the event rows a request list shows all describe the same span;
 * moving them independently would let a bucket start after the window it belongs to.
 */

/**
 * An instant, recognised by the naming convention this codebase already uses.
 *
 * Every timestamp field is spelled `*_at_ms`, so the rule covers a field that does not
 * exist yet - which matters more than it looks: the alternative is a list that a future
 * field can be added without, and a missed instant is not a missing value but a panel
 * drawing the capture date as though it were now.
 *
 * Durations are deliberately not matched: `latency_ms`, `ttft_ms` and `bucket_ms` are
 * also `_ms`, and shifting one would corrupt a measurement while leaving it plausible.
 */
const INSTANT_BY_NAME = /(?:^|_)at_ms$/;

/**
 * Instants whose names predate the convention, listed so the rule above can stay simple.
 */
const INSTANT_NAMED = new Set([
  't',
  // The token-activity grid's own anchors. A cell's `day` is a label the console matches on,
  // and these two say where the grid starts and ends, so all three have to move together or
  // the grid describes a year that is not the one its data is on.
  'as_of_ms',
  'first_stored_ms',
  'to_ms',
  'from_ms',
  'timestamp_ms',
  'start_ms',
  'end_ms',
  'cycle_start_ms',
  'cycle_reset_ms',
  'retention_start_ms',
  // A price version's start, moved with the history so the price book's timeline stays
  // in step with the usage it priced.
  'effective_from_ms',
  'latest_after',
  'from',
  'to',
  // The Insights cube's grid, a list of bucket starts.
  'bucket_starts',
  // Reported in seconds rather than milliseconds, detected by magnitude.
  'modified',
]);

/**
 * Instants written as text, in RFC 3339.
 */
const INSTANT_TEXT_NAMED = new Set([
  'exported_at',
  'time',
  'last_capture_at',
  'last_run_at',
  'access_token_expires_at',
  'next_refresh_after',
  'last_refresh',
]);

/**
 * Fields whose strings are prose that embeds instants, so they are rewritten in place.
 */
const PROSE_NAMED = new Set(['lines']);

/**
 * A complete RFC 3339 instant, and nothing else.
 *
 * This must be a full match. `Date.parse` is far too willing - it reads
 * `claude-haiku-4-5` as the 4th of May and `gpt-5` as a date in 2001 - so a rebase
 * driven by it silently rewrote a model name into a timestamp. The demonstration
 * rendered a catalogue of models named after dates until this was a pattern that
 * anchors at both ends.
 */
const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

/** An RFC 3339 instant inside a rendered log line. */
const RFC3339_IN_PROSE = /\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z/g;

const THOUSAND = 1000;
// Epoch milliseconds are around 1.7e12 today and epoch seconds around 1.7e9, so the
// two are three orders of magnitude apart and one threshold separates them safely.
const MILLIS_THRESHOLD = 1e11;

/**
 * One calendar cell, moved as a unit.
 *
 * The key is what the console matches a cell on, prints and links to, and the two instants
 * beside it are that day's bounds. Moved by different amounts - the key by a rounded whole
 * number of days and the bounds by the raw delta - they end up describing different days,
 * which is what a viewer behind UTC saw: a label on one date with a range on another. The
 * whole-day offset is computed from the delta and applied to all three.
 */
function rebaseCalendarCell(cell, deltaMs) {
  const wholeDays = Math.trunc(deltaMs / 86_400_000) * 86_400_000;
  const moved = { ...cell, day: shiftDayKey(cell.day, deltaMs) };
  for (const name of ['from_ms', 'to_ms']) {
    const value = cell[name];
    // A bound the capture left empty stays empty: it says the day is not part of the
    // recorded history rather than that it began at the epoch.
    if (typeof value === 'number' && Number.isFinite(value) && value !== 0) {
      moved[name] = value + wholeDays;
    }
  }
  return moved;
}

/** Moves a `YYYY-MM-DD` key by the delta's whole days, leaving anything else as it was. */
function shiftDayKey(key, deltaMs) {
  if (typeof key !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(key)) return key;
  const at = Date.parse(`${key}T00:00:00Z`);
  if (Number.isNaN(at)) return key;
  return new Date(at + Math.trunc(deltaMs / 86_400_000) * 86_400_000).toISOString().slice(0, 10);
}

/**
 * A leaderboard's half-open UTC window, named again for the viewer's day.
 *
 * Its bounds are calendar dates: a month or a year is not a fixed number of days, so a
 * shifted capture would name the wrong one. They are derived from the moved
 * `generated_at` exactly as the demo fixture derives them, and the all-time sentinel
 * keeps its open end.
 */
function rebaseRankingBoard(board, deltaMs) {
  const moved = { ...board, generated_at: shiftText(board.generated_at, deltaMs) };
  const generatedAt = parseInstant(moved.generated_at);
  if (generatedAt === undefined || board.period === 'all') return moved;
  const now = new Date(generatedAt);
  const day = (year, month, date) => new Date(Date.UTC(year, month, date)).toISOString().slice(0, 10);
  const [y, m, d] = [now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate()];
  const monday = d - ((now.getUTCDay() + 6) % 7);
  const bounds = {
    today: [day(y, m, d), day(y, m, d + 1)],
    yesterday: [day(y, m, d - 1), day(y, m, d)],
    week: [day(y, m, monday - 7), day(y, m, monday)],
    month: [day(y, m - 1, 1), day(y, m, 1)],
    year: [day(y, 0, 1), day(y + 1, 0, 1)],
  }[board.period];
  if (bounds) [moved.start, moved.end] = bounds;
  return moved;
}

/** Parses a string only when it is entirely an instant. */
function parseInstant(text) {
  if (!RFC3339.test(text)) return undefined;
  const parsed = Date.parse(text);
  return Number.isNaN(parsed) ? undefined : parsed;
}

/** Moves one instant held as a number, preserving the unit it was written in. */
function shiftNumber(value, deltaMs) {
  if (Array.isArray(value)) return value.map((item) => shiftNumber(item, deltaMs));
  // Zero is an instant that never happened (an unconfigured channel's update time), and
  // moving it would render a date in 1970 plus the delta as though it were real.
  if (typeof value !== 'number' || !Number.isFinite(value) || value === 0) return value;
  if (Math.abs(value) < MILLIS_THRESHOLD) return value + deltaMs / THOUSAND;
  return value + deltaMs;
}

/** Moves one instant written as text, leaving anything else exactly as it was. */
function shiftText(value, deltaMs) {
  const parsed = parseInstant(value);
  if (parsed === undefined) return value;
  return new Date(parsed + deltaMs).toISOString();
}

/** Rewrites the instants embedded in a log line. */
function shiftProse(value, deltaMs) {
  if (typeof value !== 'string') return value;
  return value.replace(RFC3339_IN_PROSE, (match) => {
    const parsed = parseInstant(match);
    return parsed === undefined ? match : new Date(parsed + deltaMs).toISOString();
  });
}

/**
 * Re-bases one decoded response onto the viewer's clock.
 *
 * Arrays are walked and scalars are returned unchanged, so a nested structure is
 * covered without the caller describing it. A string is only ever moved when it is
 * entirely an instant, or when it sits under a field that is known to hold prose
 * containing instants.
 */
export function rebase(value, deltaMs) {
  if (Array.isArray(value)) {
    return value.map((item) => rebase(item, deltaMs));
  }
  if (value !== null && typeof value === 'object') {
    if (typeof value.day === 'string') {
      return rebaseCalendarCell(value, deltaMs);
    }
    if (typeof value.board === 'string' && typeof value.period === 'string' && Array.isArray(value.entries)) {
      return rebaseRankingBoard(value, deltaMs);
    }
    const moved = {};
    for (const [name, item] of Object.entries(value)) {
      if (name === 'utc_day') {
        // A ranking day names a whole UTC day, so it moves by whole days like a calendar key.
        moved[name] = shiftDayKey(item, deltaMs);
      } else if (INSTANT_BY_NAME.test(name) || INSTANT_NAMED.has(name)) {
        moved[name] = shiftNumber(item, deltaMs);
      } else if (INSTANT_TEXT_NAMED.has(name) && typeof item === 'string') {
        moved[name] = shiftText(item, deltaMs);
      } else if (PROSE_NAMED.has(name)) {
        moved[name] = Array.isArray(item)
          ? item.map((line) => shiftProse(line, deltaMs))
          : shiftProse(item, deltaMs);
      } else {
        moved[name] = rebase(item, deltaMs);
      }
    }
    return moved;
  }
  return value;
}
