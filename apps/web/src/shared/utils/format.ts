import type { TFunc } from '../i18n';

const BYTE_UNITS = ['B', 'KB', 'MB', 'GB', 'TB'] as const;

/**
 * A byte count in the largest binary unit that keeps it at or above one.
 *
 * Two decimals below ten and one above keep the reading's width steady as a file grows. A missing
 * or unreadable count is an em dash rather than `0 B`: "nothing measured" is not "empty".
 */
export function formatBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || Number.isNaN(bytes)) return '—';
  if (bytes === 0) return '0 B';
  if (bytes < 0) return `-${formatBytes(-bytes)}`;
  const exponent = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), BYTE_UNITS.length - 1);
  const value = bytes / 1024 ** exponent;
  return `${value.toFixed(value >= 10 || exponent === 0 ? 1 : 2)} ${BYTE_UNITS[exponent]}`;
}

/**
 * A repository's star count as the header shows it: exact below a thousand, then
 * thousands with two decimals ("1.23k").
 *
 * Truncated rather than rounded, so the badge never claims a star the repository does
 * not have: 1,999 reads "1.99k", not "2.00k".
 */
export function formatStarCount(count: number): string {
  if (count < 1000) return String(count);
  return `${(Math.floor(count / 10) / 100).toFixed(2)}k`;
}

/**
 * How long ago an instant was: "just now", minutes, hours, then days.
 *
 * Coarse on purpose - a list reads "3 hours ago" at a glance, and the exact instant belongs in
 * the tooltip beside it.
 */
export function formatTimeAgo(ms: number, nowMS: number, t: TFunc): string {
  const diffSec = Math.floor((nowMS - ms) / 1000);
  if (diffSec < 60) return t('quota.just_now');
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin} ${t('quota.mins_ago')}`;
  const diffHours = Math.floor(diffMin / 60);
  if (diffHours < 24) return `${diffHours} ${t('quota.hours_ago')}`;
  return t('quota.days_ago', { n: Math.floor(diffHours / 24) });
}

/**
 * A machine error as one reading: the code first, the HTTP status in parentheses and the offending
 * parameter after a colon - `invalid_request (HTTP 400): max_tokens`. Any part may be missing.
 */
export function formatErrorCode(parts: { code?: string | null; status?: number | string | null; parameter?: string | null }): string {
  const status = parts.status ? `HTTP ${parts.status}` : '';
  const head = parts.code ? (status ? `${parts.code} (${status})` : parts.code) : status;
  if (!parts.parameter) return head;
  return head ? `${head}: ${parts.parameter}` : parts.parameter;
}

/**
 * Clauses of one description as a sentence list in the reader's language - "长上下文 ≥ 200K，
 * 09:00–18:00 UTC" or "long context ≥ 200K, 09:00–18:00 UTC". Empty clauses are dropped.
 */
export function joinPhrases(t: TFunc, phrases: readonly (string | false | null | undefined)[]): string {
  const shown = phrases.filter((phrase): phrase is string => typeof phrase === 'string' && phrase !== '');
  return shown.reduceRight<string>((rest, first) => (rest ? t('common.list_pair', { first, rest }) : first), '');
}

const STRICT_DECIMAL_NUMBER_RE = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?$/;

/**
 * Parses a strict finite decimal/scientific literal from an unparsed numeric draft.
 * Rejects incomplete fragments (".", "-", "-.", "1e", "529e") and non-decimal prefixes ("0x", "NaN").
 */
export function parseStrictFiniteNumber(raw: string): number | null {
  const trimmed = raw.trim();
  if (!STRICT_DECIMAL_NUMBER_RE.test(trimmed)) return null;
  const parsed = Number(trimmed);
  if (!Number.isFinite(parsed)) return null;
  return Object.is(parsed, -0) ? 0 : parsed;
}
