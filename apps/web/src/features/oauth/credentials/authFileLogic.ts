import { credentialProviderFamily } from '../../../shared/types/credentialIdentity';
import type { ManagementAuthFile } from '../../../shared/types/managementAuthFile';
import { safeExternalURL } from '../../../shared/utils/externalUrl';

export const HEALTHY_STATUS_MESSAGES = new Set([
  'ok',
  'healthy',
  'ready',
  'success',
  'available',
  'active',
]);

export function getAuthFileStatusMessage(file: ManagementAuthFile): string {
  return (file.status_message ?? '').trim();
}

export interface AuthFileTOSAppeal {
  url: string;
  label: string;
}

/**
 * Resolves a safe external TOS appeal link and display label for a credential.
 * Drops non-HTTP(S) schemes and falls back to the caller's localized label when
 * upstream metadata omits a link label.
 */
export function deriveAuthFileTOSAppeal(
  file: Pick<ManagementAuthFile, 'tos_appeal_url' | 'tos_appeal_url_text'> | null | undefined,
  fallbackLabel: string,
): AuthFileTOSAppeal | undefined {
  if (!file) return undefined;
  const url = safeExternalURL(file.tos_appeal_url);
  if (!url) return undefined;
  const label = (file.tos_appeal_url_text ?? '').trim() || fallbackLabel;
  return { url, label };
}

function normalizeSingleLine(value: string): string {
  return value.replace(/\s+/g, ' ').trim();
}

function unescapeJsonFragment(raw: string): string {
  return raw
    .replace(/\\u([0-9a-fA-F]{4})/g, (_, hex: string) => String.fromCharCode(parseInt(hex, 16)))
    .replace(/\\(["\\/bfnrt])/g, (_, ch: string) => {
      switch (ch) {
        case 'n': return '\n';
        case 'r': return '\r';
        case 't': return '\t';
        case 'b': return '\b';
        case 'f': return '\f';
        default: return ch;
      }
    })
    .replace(/\\$/, '');
}

function extractBalancedJson(text: string): string | null {
  const open = text[0];
  const close = open === '{' ? '}' : open === '[' ? ']' : '';
  if (!close) return null;
  let depth = 0;
  let inString = false;
  let escaped = false;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i];
    if (inString) {
      if (escaped) escaped = false;
      else if (ch === '\\') escaped = true;
      else if (ch === '"') inString = false;
      continue;
    }
    if (ch === '"') inString = true;
    else if (ch === open) depth++;
    else if (ch === close) {
      depth--;
      if (depth === 0) return text.slice(0, i + 1);
    }
  }
  return null;
}

function parseJsonErrorFields(raw: string): { sentence: string; code: string } | null {
  const tryParse = (candidate: string): unknown => {
    try {
      return JSON.parse(candidate);
    } catch {
      return undefined;
    }
  };
  let body = tryParse(raw);
  if (body === undefined) {
    const balanced = extractBalancedJson(raw);
    if (balanced) body = tryParse(balanced);
  }
  if (Array.isArray(body)) body = body[0];
  const readText = (value: unknown): string => (typeof value === 'string' ? normalizeSingleLine(value) : '');
  const readCode = (value: unknown): string =>
    typeof value === 'string'
      ? normalizeSingleLine(value)
      : typeof value === 'number' && Number.isFinite(value)
        ? `HTTP ${value}`
        : '';
  const asRecord = (value: unknown): Record<string, unknown> | undefined =>
    value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : undefined;

  const root = asRecord(body);
  if (root) {
    const errorValue = root.error;
    const error = asRecord(errorValue);
    const sentence =
      readText(error?.message)
      || readText(typeof errorValue === 'string' ? errorValue : undefined)
      || readText(root.message)
      || readText(root.error_description)
      || readText(root.detail);
    const code =
      readText(error?.type)
      || readText(error?.status)
      || readCode(error?.code)
      || readText(root.type)
      || readText(root.status)
      || readCode(root.code);
    return sentence || code ? { sentence, code } : null;
  }

  // Fallback for truncated upstream JSON error bodies (e.g. `{ "error": { "code": 429, "messag...`).
  if (!/"(?:error|message|error_description|detail|status|type|code)"\s*:/i.test(raw)) return null;
  const readStringField = (names: readonly string[]): string => {
    for (const name of names) {
      const match = new RegExp(`"${name}"\\s*:\\s*"((?:[^"\\\\]|\\\\.)*)(?:"|\\\\?$)`).exec(raw);
      if (match) {
        const text = normalizeSingleLine(unescapeJsonFragment(match[1]));
        if (text) return text;
      }
    }
    return '';
  };
  const sentence = readStringField(['message', 'error_description', 'detail', 'error']);
  let code = readStringField(['type', 'status', 'code']);
  if (!code) {
    const numCode = /"code"\s*:\s*(\d{3})\b/.exec(raw);
    if (numCode) code = `HTTP ${numCode[1]}`;
  }
  return sentence || code ? { sentence, code } : null;
}

/**
 * CPA stores an upstream rejection verbatim, so a status message is often a whole (or truncated)
 * JSON error body (`{"error":{"code":429,"message":"…",…}}`). A list row has room for one line:
 * this lifts the human sentence (or machine code) out of complete, array-wrapped, nested or
 * truncated JSON bodies and leaves the raw text for the popover and the drawer.
 * Anything that is not a recognisable error body is returned as-is.
 */
export function summarizeAuthFileStatusMessage(message: string, depth = 0): string {
  const trimmed = message.trim();
  const match = /(?:^|[:\-–=\s])(\[\s*\{|\{)/.exec(trimmed);
  const start = match
    ? match.index + match[0].length - match[1].length
    : trimmed.indexOf('{');
  if (start < 0) return trimmed;
  const fields = parseJsonErrorFields(trimmed.slice(start));
  if (!fields) return trimmed;
  let summary = fields.sentence || fields.code;
  if (depth < 2 && fields.sentence && (fields.sentence.startsWith('{') || fields.sentence.startsWith('['))) {
    const unwrapped = summarizeAuthFileStatusMessage(fields.sentence, depth + 1);
    if (unwrapped) summary = unwrapped;
  }
  if (!summary) return trimmed;
  const prefix = normalizeSingleLine(trimmed.slice(0, start)).replace(/[:\-–=]\s*$/, '').trim();
  return prefix ? `${prefix}: ${summary}` : summary;
}

export function hasAuthFileStatusWarning(file: ManagementAuthFile): boolean {
  const msg = getAuthFileStatusMessage(file);
  return Boolean(msg) && !HEALTHY_STATUS_MESSAGES.has(msg.toLowerCase());
}

export function isAuthFileDisabled(file: ManagementAuthFile): boolean {
  return (
    file.disabled === true ||
    (typeof file.status === 'string' && file.status.trim().toLowerCase() === 'disabled')
  );
}

export function isAccountRestricted(file: ManagementAuthFile): boolean {
  const code = file.refresh_error?.code;
  return code === 'account_on_hold' || code === 'tos_violation';
}

export function isAuthFileProblem(file: ManagementAuthFile): boolean {
  if (isAuthFileDisabled(file)) return false;
  const status = typeof file.status === 'string' ? file.status.trim().toLowerCase() : '';
  return isAccountRestricted(file) || file.unavailable === true || status === 'error' || hasAuthFileStatusWarning(file);
}

export function isAuthFileHealthy(file: ManagementAuthFile): boolean {
  return !isAuthFileDisabled(file) && !isAuthFileProblem(file);
}

/** The credential family, before the issuing portal is considered; one rule, shared. */
export const providerOf = credentialProviderFamily;

/** The longest credential name the server stores, in Unicode code points. */
export const MAX_CREDENTIAL_NAME_LENGTH = 64;

/**
 * Why a credential name cannot be saved, or null when it can.
 *
 * The server counts code points (`utf8.RuneCountInString`), so the browser has to count the same
 * way: an input's native `maxLength` counts UTF-16 units and would refuse a legal name written in
 * astral characters. The rule lives with the other credential logic so both editors share it.
 */
export function credentialNameProblem(displayName: string): 'too_long' | 'control' | null {
  const trimmed = displayName.trim();
  if ([...trimmed].length > MAX_CREDENTIAL_NAME_LENGTH) return 'too_long';
  // Newlines and bidi overrides are what the server refuses; `\p{Cc}` alone misses the latter.
  return /[\p{Cc}\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/u.test(trimmed) ? 'control' : null;
}

export interface AuthFileIdentity {
  primary: string;
  isAccountPrimary: boolean;
}

export function deriveAuthFileIdentity(file: ManagementAuthFile): AuthFileIdentity {
  // Trimmed before the fallback, like `credentialAccount`: a blank address must not hide the
  // project id the same credential also reports.
  const account = file.email?.trim() || file.project_id?.trim() || '';
  if (account) return { primary: account, isAccountPrimary: true };
  return { primary: (file.name || '').trim() || '—', isAccountPrimary: false };
}

export type AuthFileStatusFilter = 'all' | 'enabled' | 'disabled' | 'problem';

export function matchesStatusFilter(
  file: ManagementAuthFile,
  filter: AuthFileStatusFilter
): boolean {
  if (filter === 'all') return true;
  if (filter === 'disabled') return isAuthFileDisabled(file);
  if (filter === 'problem') return isAuthFileProblem(file);
  if (filter === 'enabled') return isAuthFileHealthy(file);
  return true;
}

export type AuthFileSortKey =
  | 'name-asc'
  | 'name-desc'
  | 'priority-desc'
  | 'weight-desc';

export function sortAuthFiles(
  files: ManagementAuthFile[],
  sortKey: AuthFileSortKey
): ManagementAuthFile[] {
  const copy = [...files];
  switch (sortKey) {
    case 'name-asc':
      return copy.sort((a, b) =>
        a.name.localeCompare(b.name, undefined, { numeric: true, sensitivity: 'base' })
      );
    case 'name-desc':
      return copy.sort((a, b) =>
        b.name.localeCompare(a.name, undefined, { numeric: true, sensitivity: 'base' })
      );
    case 'priority-desc':
      return copy.sort((a, b) => {
        const prioA = a.priority ?? 0;
        const prioB = b.priority ?? 0;
        if (prioB !== prioA) return prioB - prioA;
        return a.name.localeCompare(b.name);
      });
    case 'weight-desc':
      return copy.sort((a, b) => {
        const wA = a.weight ?? 1;
        const wB = b.weight ?? 1;
        if (wB !== wA) return wB - wA;
        return a.name.localeCompare(b.name);
      });
    default:
      return copy.sort((a, b) => a.name.localeCompare(b.name));
  }
}

export function filterAuthFiles(
  files: ManagementAuthFile[],
  query: string,
  provider: string,
  statusFilter: AuthFileStatusFilter
): ManagementAuthFile[] {
  const q = query.trim().toLowerCase();
  return files.filter((file) => {
    if (provider !== 'all' && providerOf(file) !== provider) {
      return false;
    }
    if (!matchesStatusFilter(file, statusFilter)) {
      return false;
    }
    if (q) {
      const match = [
        file.name,
        file.email,
        file.project_id,
        file.type,
        file.provider,
        file.auth_index,
        file.note,
        file.display_name,
        file.status_message,
      ].some((val) => val && val.toLowerCase().includes(q));
      if (!match) return false;
    }
    return true;
  });
}

export function chunkItems<T>(items: T[], chunkSize = 100): T[][] {
  if (chunkSize <= 0) return [items];
  const chunks: T[][] = [];
  for (let i = 0; i < items.length; i += chunkSize) {
    chunks.push(items.slice(i, i + chunkSize));
  }
  return chunks;
}

export async function executeBatchStatus(
  files: ManagementAuthFile[],
  disabled: boolean,
  setStatusFn: (name: string, disabled: boolean, authIndex?: string) => Promise<unknown>,
  concurrency = 5
): Promise<{ succeeded: string[]; failed: Array<{ name: string; error: string }> }> {
  const eligible = files.filter((f) => !f.runtime_only);
  const succeeded: string[] = [];
  const failed: Array<{ name: string; error: string }> = [];
  const workerCount = Number.isFinite(concurrency) ? Math.max(1, Math.floor(concurrency)) : 5;

  for (let i = 0; i < eligible.length; i += workerCount) {
    const chunk = eligible.slice(i, i + workerCount);
    const results = await Promise.allSettled(
      chunk.map(async (file) => {
        await setStatusFn(file.name, disabled, file.auth_index);
        return file.name;
      })
    );
    results.forEach((res, index) => {
      const fileName = chunk[index].name;
      if (res.status === 'fulfilled') {
        succeeded.push(fileName);
      } else {
        const errMsg = res.reason instanceof Error ? res.reason.message : String(res.reason);
        failed.push({ name: fileName, error: errMsg });
      }
    });
  }

  return { succeeded, failed };
}
