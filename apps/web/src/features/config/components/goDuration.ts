import type { Document } from 'yaml';

import type { TFunc } from '../../../shared/i18n/catalog';
import { ALL_CONFIG_FIELDS } from '../../../shared/types/configSchema';
import { getFieldSemanticValue } from './configDirty';

export type WholeSecondDurationIssue =
  | { kind: 'invalid' }
  | { kind: 'too_short' }
  | { kind: 'sub_second' };

const MAX_INT64 = (1n << 63n) - 1n;
const MAX_MAGNITUDE = 1n << 63n;
const MAX_LEADING_DIV10 = MAX_INT64 / 10n;
const NS_PER_SECOND = 1_000_000_000n;

// Exact Unicode code-point set matched by Go's strings.TrimSpace / unicode.IsSpace
// (includes U+0085 NEL and excludes U+FEFF BOM, unlike JS String.prototype.trim).
const GO_SPACE_EDGES_RE = /^[\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+|[\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+$/g;

export function trimGoSpace(raw: string): string {
  return raw.replace(GO_SPACE_EDGES_RE, '');
}

const UNIT_NANOSECONDS = new Map<string, bigint>([
  ['ns', 1n],
  ['us', 1_000n],
  ['\u00b5s', 1_000n], // U+00B5 micro sign
  ['\u03bcs', 1_000n], // U+03BC Greek small letter mu
  ['ms', 1_000_000n],
  ['s', 1_000_000_000n],
  ['m', 60_000_000_000n],
  ['h', 3_600_000_000_000n],
]);

function isAsciiDigit(ch: string | undefined): boolean {
  return ch !== undefined && ch >= '0' && ch <= '9';
}

/**
 * Parses a Go duration string matching Go's `time.ParseDuration` grammar, unit
 * table, fractional truncation, and int64 nanosecond bounds. Returns `null` on
 * syntax errors, unknown units, or overflow.
 */
export function parseGoDurationNs(raw: string): bigint | null {
  if (raw === '') return null;

  let index = 0;
  let isNegative = false;
  if (raw[index] === '-' || raw[index] === '+') {
    isNegative = raw[index] === '-';
    index += 1;
  }

  const body = raw.slice(index);
  if (body === '0') return 0n;
  if (body === '') return null;

  let total = 0n;
  while (index < raw.length) {
    const ch = raw[index];
    if (ch !== '.' && !isAsciiDigit(ch)) {
      return null;
    }

    const intStart = index;
    let value = 0n;
    while (index < raw.length && isAsciiDigit(raw[index])) {
      if (value > MAX_LEADING_DIV10) return null;
      value = value * 10n + BigInt(raw.charCodeAt(index) - 48);
      if (value > MAX_MAGNITUDE) return null;
      index += 1;
    }
    const hasPreDigits = index > intStart;

    let frac = 0n;
    let scale = 1;
    let hasPostDigits = false;
    if (raw[index] === '.') {
      index += 1;
      const fracStart = index;
      let overflowed = false;
      while (index < raw.length && isAsciiDigit(raw[index])) {
        if (!overflowed) {
          if (frac > MAX_LEADING_DIV10) {
            overflowed = true;
          } else {
            const next = frac * 10n + BigInt(raw.charCodeAt(index) - 48);
            if (next > MAX_MAGNITUDE) {
              overflowed = true;
            } else {
              frac = next;
              scale *= 10;
            }
          }
        }
        index += 1;
      }
      hasPostDigits = index > fracStart;
    }

    if (!hasPreDigits && !hasPostDigits) {
      return null;
    }

    const unitStart = index;
    while (index < raw.length && raw[index] !== '.' && !isAsciiDigit(raw[index])) {
      index += 1;
    }
    if (index === unitStart) {
      return null;
    }
    const unit = UNIT_NANOSECONDS.get(raw.slice(unitStart, index));
    if (unit === undefined) {
      return null;
    }

    if (value > MAX_MAGNITUDE / unit) {
      return null;
    }
    value *= unit;

    if (frac > 0n) {
      // Matches Go's time.ParseDuration: float64(f) * (float64(unit) / scale).
      const fracNs = BigInt(Math.trunc(Number(frac) * (Number(unit) / scale)));
      value += fracNs;
      if (value > MAX_MAGNITUDE) {
        return null;
      }
    }

    total += value;
    if (total > MAX_MAGNITUDE) {
      return null;
    }
  }

  if (isNegative) {
    return -total;
  }
  if (total > MAX_INT64) {
    return null;
  }
  return total;
}

/**
 * Matches CPA's `parseThoughtSignatureTTL`: blank/absent uses the default, and
 * any explicit value must be a valid Go duration >= 1s with whole-second precision.
 */
export function validateWholeSecondDuration(raw: unknown): WholeSecondDurationIssue | null {
  if (raw === undefined || raw === null) return null;
  if (typeof raw !== 'string' && typeof raw !== 'number' && typeof raw !== 'boolean') {
    return { kind: 'invalid' };
  }
  const trimmed = trimGoSpace(String(raw));
  if (trimmed === '') return null;
  const parsed = parseGoDurationNs(trimmed);
  if (parsed === null) return { kind: 'invalid' };
  if (parsed < NS_PER_SECOND) return { kind: 'too_short' };
  if (parsed % NS_PER_SECOND !== 0n) return { kind: 'sub_second' };
  return null;
}

type ConfigStringIssue = WholeSecondDurationIssue | { kind: 'positive_duration' };

const VALIDATED_STRING_FIELDS = ALL_CONFIG_FIELDS.filter((field) => field.stringValidation);

function validatePositiveDuration(raw: unknown): ConfigStringIssue | null {
  // Unlike thought-signature-ttl, CPA passes refresh-lead to ParseDuration without trimming it.
  if (raw == null || raw === '') return null;
  const parsed = typeof raw === 'string' ? parseGoDurationNs(raw) : null;
  return parsed !== null && parsed > 0n ? null : { kind: 'positive_duration' };
}

export function validateConfigStringFields(doc: Document | null): Record<string, ConfigStringIssue> {
  if (!doc) return {};
  const issues: Record<string, ConfigStringIssue> = {};
  for (const field of VALIDATED_STRING_FIELDS) {
    const value = getFieldSemanticValue(doc, field);
    const issue = field.stringValidation === 'positive_duration'
      ? validatePositiveDuration(value)
      : validateWholeSecondDuration(value);
    if (issue) {
      issues[field.id] = issue;
    }
  }
  return issues;
}

export function formatConfigStringIssue(issue: ConfigStringIssue, t: TFunc): string {
  switch (issue.kind) {
    case 'positive_duration':
      return t('cfg.f_ag_refresh_lead_err');
    case 'too_short':
      return t('cfg.f_thought_signature_ttl_err_too_short');
    case 'sub_second':
      return t('cfg.f_thought_signature_ttl_err_sub_second');
    default:
      return t('cfg.f_thought_signature_ttl_err_invalid');
  }
}
