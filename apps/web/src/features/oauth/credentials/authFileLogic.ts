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

/**
 * CPA stores an upstream rejection verbatim, so a status message is often a whole JSON error body
 * (`{"error":{"type":"usage_limit_reached","message":"…",…}}`). A list row has room for one line: this
 * lifts the human sentence out of that body and leaves the raw text for the tooltip and the drawer.
 * Anything that is not a recognisable error body is returned as-is.
 */
export function summarizeAuthFileStatusMessage(message: string): string {
  const trimmed = message.trim();
  const start = trimmed.indexOf('{');
  if (start < 0) return trimmed;
  let body: unknown;
  try {
    body = JSON.parse(trimmed.slice(start));
  } catch {
    return trimmed;
  }
  const readText = (value: unknown): string => (typeof value === 'string' ? value.trim() : '');
  const record = (value: unknown): Record<string, unknown> | undefined =>
    value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : undefined;
  const root = record(body);
  if (!root) return trimmed;
  const errorValue = root.error;
  const error = record(errorValue);
  const sentence = readText(error?.message) || readText(typeof errorValue === 'string' ? errorValue : undefined) || readText(root.message);
  const code = readText(error?.type) || readText(error?.code) || readText(root.type) || readText(root.code);
  const prefix = trimmed.slice(0, start).trim().replace(/[:\-–]\s*$/, '').trim();
  const summary = sentence || code;
  if (!summary) return trimmed;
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
