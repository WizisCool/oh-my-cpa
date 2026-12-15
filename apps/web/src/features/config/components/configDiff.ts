import { structuredPatch } from 'diff';
import { Document } from 'yaml';
import type { ConfigChange } from '../../../shared/types/configManagement';
import { CONFIG_UNCHANGED_SENTINEL } from './SecretConfigField';

const REDACTED_MASK = '••••••••';

interface DiffLine {
  kind: 'added' | 'removed' | 'context';
  oldLine?: number;
  newLine?: number;
  text: string;
}

export interface ConfigSaveReview {
  diff: ConfigDiff;
  description: string;
  confirm: () => Promise<void>;
}

interface ConfigDiff {
  hunks: DiffLine[][];
  added: number;
  removed: number;
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/**
 * Mirrors `isSensitivePath` in `internal/cpa/configyaml/configyaml.go`, plus
 * preview-only masking for caller API keys (`access.api-keys`, legacy `api-keys`)
 * so unchanged credentials in diff context lines are never shown in plaintext.
 */
function isSensitivePath(path: readonly string[]): boolean {
  const joined = path.join('.').toLowerCase().replace(/_/g, '-');
  if (
    joined === 'remote-management.secret-key'
    || joined === 'server.github-token'
    || joined === 'github-token'
    || joined === 'tls.key'
    || joined === 'access.api-keys'
  ) {
    return true;
  }
  return (
    joined.endsWith('.secret-key')
    || joined.endsWith('.github-token')
    || joined.endsWith('.key')
    || joined.endsWith('.api-key')
    || joined.endsWith('.client-secret')
    || joined.endsWith('.ice-servers.username')
    || joined.endsWith('.ice-servers.credential')
  );
}

function isLegacyCallerApiKeys(path: readonly string[], before: unknown, after: unknown): boolean {
  return path.length === 1
    && path[0].toLowerCase().replace(/_/g, '-') === 'api-keys'
    && (Array.isArray(before) || Array.isArray(after));
}

function isProxyUrlPath(path: readonly string[]): boolean {
  const joined = path.join('.').toLowerCase().replace(/_/g, '-');
  return joined === 'proxy-url' || joined.endsWith('.proxy-url');
}

function isNonEmptySensitiveValue(value: unknown): boolean {
  if (typeof value === 'string') return value.trim() !== '';
  if (Array.isArray(value)) return value.length > 0;
  if (isPlainRecord(value)) return Object.keys(value).length > 0;
  return value !== null && value !== undefined;
}

function redactProxyUrl(raw: string, mask: string): string {
  const trimmed = raw.trim();
  if (!trimmed) return raw;
  try {
    const parsed = new URL(trimmed);
    if (parsed.host) {
      const hasUserInfo = parsed.username !== '' || parsed.password !== '';
      const hasExtra = parsed.search !== '' || parsed.hash !== '';
      if (!hasUserInfo && !hasExtra) return raw;
      const auth = hasUserInfo ? `${mask}@` : '';
      const pathname = parsed.pathname === '/' && !trimmed.includes(`${parsed.host}/`) ? '' : parsed.pathname;
      const suffix = parsed.search ? `?${mask}` : parsed.hash ? `#${mask}` : '';
      return `${parsed.protocol}//${auth}${parsed.host}${pathname}${suffix}`;
    }
  } catch {
    // Fall through to manual authority/query masking for schemeless or malformed URLs.
  }
  const separator = trimmed.search(/[?#]/);
  const beforeSuffix = separator >= 0 ? trimmed.slice(0, separator) : trimmed;
  const suffixDelim = separator >= 0 ? trimmed[separator] : '';
  const schemeMatch = /^((?:[a-zA-Z][a-zA-Z\d+.-]*:)?\/\/)/.exec(beforeSuffix);
  const schemePrefix = schemeMatch ? schemeMatch[1] : '';
  const withoutScheme = schemePrefix ? beforeSuffix.slice(schemePrefix.length) : beforeSuffix;
  const pathStart = withoutScheme.indexOf('/');
  const authority = pathStart >= 0 ? withoutScheme.slice(0, pathStart) : withoutScheme;
  const pathPart = pathStart >= 0 ? withoutScheme.slice(pathStart) : '';
  const at = authority.lastIndexOf('@');
  if (at < 0 && separator < 0) return raw;
  const host = at >= 0 ? authority.slice(at + 1) : authority;
  const auth = at >= 0 ? `${mask}@` : '';
  const suffix = suffixDelim ? `${suffixDelim}${mask}` : '';
  return `${schemePrefix}${auth}${host}${pathPart}${suffix}`;
}

function isDeepEqual(left: unknown, right: unknown): boolean {
  if (left === right) return true;
  if (Array.isArray(left) && Array.isArray(right)) {
    return left.length === right.length && left.every((item, index) => isDeepEqual(item, right[index]));
  }
  if (isPlainRecord(left) && isPlainRecord(right)) {
    const leftKeys = Object.keys(left);
    return leftKeys.length === Object.keys(right).length
      && leftKeys.every((key) => Object.prototype.hasOwnProperty.call(right, key) && isDeepEqual(left[key], right[key]));
  }
  return false;
}

function redactSensitiveValue(
  before: unknown,
  after: unknown,
  changedMarker: string,
): [unknown, unknown] {
  if (Array.isArray(before) || Array.isArray(after)) {
    const beforeArr = Array.isArray(before) ? before : undefined;
    const afterArr = Array.isArray(after) ? after : undefined;
    const length = Math.max(beforeArr?.length ?? 0, afterArr?.length ?? 0);
    const beforeOut = beforeArr ? new Array<unknown>(beforeArr.length) : undefined;
    const afterOut = afterArr ? new Array<unknown>(afterArr.length) : undefined;
    for (let index = 0; index < length; index++) {
      const inBefore = Boolean(beforeArr && index < beforeArr.length);
      const inAfter = Boolean(afterArr && index < afterArr.length);
      const [nextBefore, nextAfter] = redactSensitiveValue(
        inBefore ? beforeArr![index] : undefined,
        inAfter ? afterArr![index] : undefined,
        changedMarker,
      );
      if (inBefore && beforeOut) beforeOut[index] = nextBefore;
      if (inAfter && afterOut) afterOut[index] = nextAfter;
    }
    return [
      beforeOut ?? (isNonEmptySensitiveValue(before) ? REDACTED_MASK : before),
      afterOut ?? (isNonEmptySensitiveValue(after) ? (after === CONFIG_UNCHANGED_SENTINEL ? REDACTED_MASK : changedMarker) : after),
    ];
  }
  const hasBefore = isNonEmptySensitiveValue(before);
  const hasAfter = isNonEmptySensitiveValue(after);
  if (hasBefore && hasAfter) {
    const same = isDeepEqual(before, after);
    return [REDACTED_MASK, same ? REDACTED_MASK : changedMarker];
  }
  return [
    hasBefore ? REDACTED_MASK : before,
    hasAfter ? (after === CONFIG_UNCHANGED_SENTINEL ? REDACTED_MASK : changedMarker) : after,
  ];
}

function redactPreviewPair(
  before: unknown,
  after: unknown,
  path: readonly string[],
  changedMarker: string,
): [unknown, unknown] {
  if (path.length > 0 && (isSensitivePath(path) || isLegacyCallerApiKeys(path, before, after))) {
    return redactSensitiveValue(before, after, changedMarker);
  }

  if (path.length > 0 && isProxyUrlPath(path)) {
    const maskedBefore = typeof before === 'string' ? redactProxyUrl(before, REDACTED_MASK) : before;
    let maskedAfter = typeof after === 'string' ? redactProxyUrl(after, REDACTED_MASK) : after;
    if (typeof before === 'string' && typeof after === 'string' && before !== after && maskedBefore === maskedAfter) {
      maskedAfter = redactProxyUrl(after, changedMarker);
    }
    return [maskedBefore, maskedAfter];
  }

  if (isPlainRecord(before) || isPlainRecord(after)) {
    const beforeMap = isPlainRecord(before) ? before : undefined;
    const afterMap = isPlainRecord(after) ? after : undefined;
    const beforeOut: Record<string, unknown> | undefined = beforeMap ? Object.create(null) : undefined;
    const afterOut: Record<string, unknown> | undefined = afterMap ? Object.create(null) : undefined;
    const keys = new Set([
      ...(beforeMap ? Object.keys(beforeMap) : []),
      ...(afterMap ? Object.keys(afterMap) : []),
    ]);
    for (const key of keys) {
      const inBefore = Boolean(beforeMap && Object.prototype.hasOwnProperty.call(beforeMap, key));
      const inAfter = Boolean(afterMap && Object.prototype.hasOwnProperty.call(afterMap, key));
      const [nextBefore, nextAfter] = redactPreviewPair(
        inBefore ? beforeMap![key] : undefined,
        inAfter ? afterMap![key] : undefined,
        [...path, key],
        changedMarker,
      );
      if (inBefore && beforeOut) beforeOut[key] = nextBefore;
      if (inAfter && afterOut) afterOut[key] = nextAfter;
    }
    return [beforeOut ?? before, afterOut ?? after];
  }

  if (Array.isArray(before) || Array.isArray(after)) {
    const beforeArr = Array.isArray(before) ? before : undefined;
    const afterArr = Array.isArray(after) ? after : undefined;
    const length = Math.max(beforeArr?.length ?? 0, afterArr?.length ?? 0);
    const beforeOut = beforeArr ? new Array<unknown>(beforeArr.length) : undefined;
    const afterOut = afterArr ? new Array<unknown>(afterArr.length) : undefined;
    for (let index = 0; index < length; index++) {
      const inBefore = Boolean(beforeArr && index < beforeArr.length);
      const inAfter = Boolean(afterArr && index < afterArr.length);
      const [nextBefore, nextAfter] = redactPreviewPair(
        inBefore ? beforeArr![index] : undefined,
        inAfter ? afterArr![index] : undefined,
        path,
        changedMarker,
      );
      if (inBefore && beforeOut) beforeOut[index] = nextBefore;
      if (inAfter && afterOut) afterOut[index] = nextAfter;
    }
    return [beforeOut ?? before, afterOut ?? after];
  }

  if (before === CONFIG_UNCHANGED_SENTINEL || after === CONFIG_UNCHANGED_SENTINEL) {
    const same = before === after;
    return [
      before === CONFIG_UNCHANGED_SENTINEL ? REDACTED_MASK : before,
      after === CONFIG_UNCHANGED_SENTINEL ? REDACTED_MASK : (same || !isNonEmptySensitiveValue(after) ? after : changedMarker),
    ];
  }

  return [before, after];
}

export function sourceDiff(before: string, after: string): ConfigDiff {
  const diff: ConfigDiff = { added: 0, removed: 0, hunks: [] };
  const patch = structuredPatch('', '', before, after, '', '', { context: 2 });
  for (const hunk of patch.hunks) {
    let oldLine = hunk.oldStart;
    let newLine = hunk.newStart;
    const lines: DiffLine[] = [];
    for (const row of hunk.lines) {
      const text = row.slice(1).replace(/\r$/, '');
      switch (row[0]) {
        case '-':
          lines.push({ kind: 'removed', text, oldLine });
          oldLine++;
          diff.removed++;
          break;
        case '+':
          lines.push({ kind: 'added', text, newLine });
          newLine++;
          diff.added++;
          break;
        case ' ':
          lines.push({ kind: 'context', text, oldLine, newLine });
          oldLine++;
          newLine++;
      }
    }
    diff.hunks.push(lines);
  }
  return diff;
}

// Apply only the outgoing patch to a normalized copy. Expand YAML aliases
// so each path in the patch can be edited independently, and redact secret
// values so the visual preview never exposes plaintext credentials.
export function visualDiff(baseline: Document | null, changes: ConfigChange[]): ConfigDiff {
  const original: unknown = baseline?.toJS();
  const baseMap = isPlainRecord(original) ? original : {};
  const preview = new Document(baseMap, { aliasDuplicateObjects: false });
  const rawBefore = original == null ? '' : preview.toString();
  for (const { path, value, remove } of changes) {
    if (remove) preview.deleteIn(path);
    else preview.setIn(path, preview.createNode(value, { aliasDuplicateObjects: false }));
  }
  const updated: unknown = preview.toJS();
  const rawAfter = new Document(updated, { aliasDuplicateObjects: false }).toString();
  let changedMarker = '__OMCPA_REDACTED_NEW__';
  while (rawBefore.includes(changedMarker) || rawAfter.includes(changedMarker)) {
    changedMarker += '_';
  }
  const [redactedBefore, redactedAfter] = redactPreviewPair(
    original == null ? null : baseMap,
    updated,
    [],
    changedMarker,
  );
  const beforeYaml = original == null ? '' : new Document(redactedBefore, { aliasDuplicateObjects: false }).toString();
  const afterYaml = new Document(redactedAfter, { aliasDuplicateObjects: false }).toString();
  const diff = sourceDiff(beforeYaml, afterYaml);
  for (const hunk of diff.hunks) {
    for (const line of hunk) {
      if (line.text.includes(changedMarker)) {
        line.text = line.text.split(changedMarker).join(REDACTED_MASK);
      }
    }
  }
  return diff;
}
