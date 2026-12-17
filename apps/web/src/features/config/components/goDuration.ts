import type { Document } from 'yaml';

import type { TFunc } from '../../../shared/i18n/catalog';
import type { ConfigFieldDefinition } from '../../../shared/types/configSchema';
import { ALL_CONFIG_FIELDS } from '../../../shared/types/configSchema';
import { isValidCooldownStatusCode } from '../../../shared/types/routing';
import { parseStrictFiniteNumber } from '../../../shared/utils/format';
import { getFieldSemanticValue } from './configDirty';

export { parseStrictFiniteNumber };

export type WholeSecondDurationIssue =
  | { kind: 'invalid' }
  | { kind: 'too_short' }
  | { kind: 'sub_second' };

export type Min100msDurationIssue =
  | { kind: 'invalid_100ms_duration' }
  | { kind: 'too_short_100ms' };

export type ConfigStringIssue =
  | WholeSecondDurationIssue
  | Min100msDurationIssue
  | { kind: 'positive_duration' }
  | { kind: 'http_control_chars' };

export type ConfigScalarIssue =
  | ConfigStringIssue
  | { kind: 'unit_interval' }
  | { kind: 'cooldown_status_code' }
  | { kind: 'invalid_select_option' };

const MAX_INT64 = (1n << 63n) - 1n;
const MAX_MAGNITUDE = 1n << 63n;
const MAX_LEADING_DIV10 = MAX_INT64 / 10n;
const NS_PER_SECOND = 1_000_000_000n;
const MIN_KV_SYNC_INTERVAL_NS = 100_000_000n;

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

/**
 * Matches CPA's `parseKVStoreSyncInterval`: blank/absent uses the default (5s), and
 * any explicit value must be a valid Go duration >= 100ms (fractional/sub-second permitted).
 */
export function validateMin100msDuration(raw: unknown): Min100msDurationIssue | null {
  if (raw === undefined || raw === null) return null;
  if (typeof raw !== 'string' && typeof raw !== 'number' && typeof raw !== 'boolean') {
    return { kind: 'invalid_100ms_duration' };
  }
  const trimmed = trimGoSpace(String(raw));
  if (trimmed === '') return null;
  const parsed = parseGoDurationNs(trimmed);
  if (parsed === null) return { kind: 'invalid_100ms_duration' };
  if (parsed < MIN_KV_SYNC_INTERVAL_NS) return { kind: 'too_short_100ms' };
  return null;
}

/**
 * Matches CPA's `validateKVStoreTTLRefreshThreshold`: absent or YAML null means disabled (0);
 * any explicit value must parse as a finite YAML float in [0, 1).
 */
export function validateUnitInterval(raw: unknown): { kind: 'unit_interval' } | null {
  if (raw === undefined || raw === null) return null;
  if (typeof raw !== 'number' || !Number.isFinite(raw) || raw < 0 || raw >= 1) {
    return { kind: 'unit_interval' };
  }
  return null;
}

/**
 * Matches CPA's `SDKConfig.EffectiveCooldownStatusCode`: absent, YAML null, or 0 uses HTTP 429;
 * any other explicit value must be an integer HTTP status code in [400, 599].
 */
export function validateCooldownStatusCode(raw: unknown): { kind: 'cooldown_status_code' } | null {
  if (raw === undefined || raw === null) return null;
  return isValidCooldownStatusCode(raw) ? null : { kind: 'cooldown_status_code' };
}

function validateSelectOption(
  raw: unknown,
  field: ConfigFieldDefinition,
): { kind: 'invalid_select_option' } | null {
  const options = field.options ?? [];
  const allowed = new Set<unknown>(options.map((opt) => opt.yamlValue ?? opt.value));
  if (raw === undefined || raw === null) {
    return field.defaultValue === undefined || allowed.has(field.defaultValue)
      ? null
      : { kind: 'invalid_select_option' };
  }
  return allowed.has(raw) ? null : { kind: 'invalid_select_option' };
}

const VALIDATED_STRING_FIELDS = ALL_CONFIG_FIELDS.filter((field) => field.stringValidation);
const VALIDATED_NUMBER_FIELDS = ALL_CONFIG_FIELDS.filter((field) => field.numberValidation);
const VALIDATED_SELECT_FIELDS = ALL_CONFIG_FIELDS.filter((field) => field.validateOption);

function validatePositiveDuration(raw: unknown): ConfigStringIssue | null {
  // Unlike thought-signature-ttl, CPA passes refresh-lead to ParseDuration without trimming it.
  if (raw == null || raw === '') return null;
  const parsed = typeof raw === 'string' ? parseGoDurationNs(raw) : null;
  return parsed !== null && parsed > 0n ? null : { kind: 'positive_duration' };
}

/**
 * Matches CPA's `MetaConfig.Validate()` check for `idle-conn-timeout`:
 * blank/absent uses the runtime default (60s), while any explicit value trims
 * Go whitespace and must parse as a positive Go duration.
 */
export function validateTrimmedPositiveDuration(raw: unknown): ConfigStringIssue | null {
  if (raw === undefined || raw === null) return null;
  if (typeof raw !== 'string' && typeof raw !== 'number' && typeof raw !== 'boolean') {
    return { kind: 'positive_duration' };
  }
  const trimmed = trimGoSpace(String(raw));
  if (trimmed === '') return null;
  const parsed = parseGoDurationNs(trimmed);
  return parsed !== null && parsed > 0n ? null : { kind: 'positive_duration' };
}

/**
 * Matches CPA's `GoogleUltraConfig.Validate()` check for `client-version`:
 * blank/absent is allowed (leaving the provider disabled), while any explicit
 * value must not contain HTTP control characters (< 0x20 or 0x7f).
 */
export function validateHttpHeaderValue(raw: unknown): ConfigStringIssue | null {
  if (raw === undefined || raw === null) return null;
  if (typeof raw !== 'string' && typeof raw !== 'number' && typeof raw !== 'boolean') {
    return { kind: 'http_control_chars' };
  }
  const text = trimGoSpace(String(raw));
  for (let index = 0; index < text.length; index += 1) {
    const code = text.charCodeAt(index);
    if (code < 0x20 || code === 0x7f) {
      return { kind: 'http_control_chars' };
    }
  }
  return null;
}

function validateStringField(field: ConfigFieldDefinition, value: unknown): ConfigStringIssue | null {
  switch (field.stringValidation) {
    case 'positive_duration':
      return validatePositiveDuration(value);
    case 'trimmed_positive_duration':
      return validateTrimmedPositiveDuration(value);
    case 'min_100ms_duration':
      return validateMin100msDuration(value);
    case 'http_header_value':
      return validateHttpHeaderValue(value);
    default:
      return validateWholeSecondDuration(value);
  }
}

export function validateConfigStringFields(doc: Document | null): Record<string, ConfigStringIssue> {
  if (!doc) return {};
  const issues: Record<string, ConfigStringIssue> = {};
  for (const field of VALIDATED_STRING_FIELDS) {
    const issue = validateStringField(field, getFieldSemanticValue(doc, field));
    if (issue) {
      issues[field.id] = issue;
    }
  }
  return issues;
}

export function validateConfigScalarFields(
  doc: Document | null,
  numberDrafts: Record<string, string> = {},
): Record<string, ConfigScalarIssue> {
  if (!doc) return {};
  const issues: Record<string, ConfigScalarIssue> = validateConfigStringFields(doc);
  for (const field of VALIDATED_NUMBER_FIELDS) {
    const hasDraft = Object.prototype.hasOwnProperty.call(numberDrafts, field.id);
    const rawValue = hasDraft
      ? (parseStrictFiniteNumber(numberDrafts[field.id]) ?? Number.NaN)
      : getFieldSemanticValue(doc, field);
    if (field.numberValidation === 'unit_interval') {
      const issue = validateUnitInterval(rawValue);
      if (issue) {
        issues[field.id] = issue;
      }
    } else if (field.numberValidation === 'cooldown_status_code') {
      const issue = validateCooldownStatusCode(rawValue);
      if (issue) {
        issues[field.id] = issue;
      }
    }
  }
  for (const field of VALIDATED_SELECT_FIELDS) {
    const issue = validateSelectOption(getFieldSemanticValue(doc, field), field);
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
    case 'http_control_chars':
      return t('cfg.f_google_ultra_client_version_err_ctrl');
    case 'invalid_100ms_duration':
      return t('cfg.f_kv_store_sync_interval_err_invalid');
    case 'too_short_100ms':
      return t('cfg.f_kv_store_sync_interval_err_too_short');
    case 'too_short':
      return t('cfg.f_thought_signature_ttl_err_too_short');
    case 'sub_second':
      return t('cfg.f_thought_signature_ttl_err_sub_second');
    default:
      return t('cfg.f_thought_signature_ttl_err_invalid');
  }
}

export function formatConfigScalarIssue(issue: ConfigScalarIssue, t: TFunc): string {
  switch (issue.kind) {
    case 'unit_interval':
      return t('cfg.f_kv_store_ttl_refresh_threshold_err_range');
    case 'cooldown_status_code':
      return t('cfg.f_cooldown_status_code_err_range');
    case 'invalid_select_option':
      return t('cfg.f_kv_store_sync_mode_err_invalid');
    default:
      return formatConfigStringIssue(issue, t);
  }
}
