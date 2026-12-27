import { deriveAuthFileIdentity, matchesStatusFilter, type AuthFileSortKey, type AuthFileStatusFilter } from './credentials/authFileLogic';
import { ACCOUNT_MASK, maskAccountIn } from '../../shared/utils/maskAccount';
import { canonicalDisplayProviderKey, credentialProviderFamily, formatCredentialAccount } from '../../shared/types/credentialIdentity';
import { PRIMARY_CREDENTIAL_PROVIDERS } from '../../shared/types/credentialProviders';
import { getCredentialProviderMetadata } from '../../shared/types/providerMetadata';
import type { ManagementAuthFile } from '../../shared/types/managementAuthFile';
import { OAUTH_PROVIDER_PATTERN } from '../../shared/types/pluginOAuthProviders';
import {
  classifyOAuthStatusOutcome,
  describeOAuthStatusOutcome,
  type OAuthCompletionFeedback,
  type OAuthOutcomeClassification,
  type OAuthProviderChoice,
} from './oauthProviderLogic';
import type { TFunc } from '../../shared/i18n';
import type { QuotaItem } from '../../shared/types/quota';
import { evaluateQuotaWindows, quotaExhaustedPoolsOf } from '../../shared/types/quotaPolicy';
import type {
  SessionAffinityReleaseResponse,
  SessionAffinityReleaseSelector,
} from '../../shared/types/routing';
import {
  DEFAULT_OAUTH_WORKSPACE_LAYOUT,
  OAUTH_MANAGEMENT_VIEW_PREFERENCE,
  type OAuthStatusCredentialRef,
  type OAuthStatusOutcome,
  type OAuthWorkspaceLayout,
} from '../../shared/types/oauth';
import { parseNoticeId, type CredentialNoticeId } from './credentialFacts';
import { parseHealthLens, type HealthLens } from './fleetPresentation';

export { DEFAULT_OAUTH_WORKSPACE_LAYOUT, OAUTH_MANAGEMENT_VIEW_PREFERENCE, type OAuthWorkspaceLayout };

export type OAuthWorkspaceDensity = 'compact' | 'expanded';
export type OAuthWorkspaceQuotaFilter =
  | 'all'
  | 'attention'
  | 'healthy'
  | 'warning'
  | 'exhausted'
  | 'cooldown'
  | 'stale'
  | 'error'
  | 'unobserved'
  | 'unsupported';

export type OAuthWorkspaceQuotaMatch =
  | 'matched'
  | 'missing-index'
  | 'ambiguous-file-index'
  | 'ambiguous-quota-index'
  | 'missing-quota';

export type OAuthWorkspaceQuotaCondition =
  | 'healthy'
  | 'warning'
  | 'exhausted'
  | 'cooldown'
  | 'stale'
  | 'error'
  | 'reauth'
  | 'unobserved'
  | 'loading';

export interface OAuthWorkspaceRecord {
  key: string;
  file: ManagementAuthFile;
  quota?: QuotaItem;
  quotaMatch: OAuthWorkspaceQuotaMatch;
  quotaCondition: OAuthWorkspaceQuotaCondition;
  isQuotaAttention: boolean;
  isQuotaUnsupported: boolean;
  isQuotaObserved: boolean;
  displayProvider: string;
  authorizationProviderId?: string;
  fileName: string;
  authIndex?: string;
  hasUniqueFileName: boolean;
  hasUniqueAuthIndex: boolean;
  canSelectForFileBatch: boolean;
  canEditFile: boolean;
  canToggleFile: boolean;
  canDownloadFile: boolean;
  canDeleteFile: boolean;
  canRefreshQuota: boolean;
  canClearCooldown: boolean;
  canReleaseSessionAffinity: boolean;
  canRedeemCredit: boolean;
}

export interface OAuthWorkspaceProjection {
  records: OAuthWorkspaceRecord[];
  quotaOnly: QuotaItem[];
  duplicateAuthIndexes: string[];
  duplicateFileNames: string[];
  missingAuthIndexCount: number;
}

export interface OAuthWorkspaceDiagnostics {
  duplicateIndexes: number;
  duplicateFiles: number;
  missingIndexes: number;
  quotaOnly: number;
  hasIssues: boolean;
}

export interface OAuthWorkspaceDiagnosticReadiness {
  isFilesSettled: boolean;
  isQuotaSettled: boolean;
  hasError?: boolean;
  previousQuotaOnly?: number;
}

export interface OAuthWorkspaceQueryState {
  provider: string;
  query: string;
  status: AuthFileStatusFilter;
  quota: OAuthWorkspaceQuotaFilter;
  sort: OAuthWorkspaceSortKey;
  page: number;
  pageSize: 12 | 24 | 48;
  layout: OAuthWorkspaceLayout;
  health: HealthLens;
  /** The notice the credentials are found by, or every credential. */
  notice: CredentialNoticeId | 'all';
  density?: OAuthWorkspaceDensity;
  action?: 'connect';
  connectProvider?: string;
  focus?: 'quota';
}

const AUTH_FILE_STATUS_FILTERS = new Set<AuthFileStatusFilter>(['all', 'enabled', 'disabled', 'problem']);
const QUOTA_FILTERS = new Set<OAuthWorkspaceQuotaFilter>([
  'all',
  'attention',
  'healthy',
  'warning',
  'exhausted',
  'cooldown',
  'stale',
  'error',
  'unobserved',
  'unsupported',
]);
/**
 * The list's orders: the auth-file sorts, the share of quota left in each credential's tightest
 * limit, and the operator's own arrangement. The arrangement is the default because, until a row
 * has been dragged, it is the name order the list has always had.
 */
export type OAuthWorkspaceSortKey = AuthFileSortKey | 'custom' | 'quota-asc' | 'quota-desc';
export const DEFAULT_OAUTH_SORT: OAuthWorkspaceSortKey = 'custom';

const AUTH_FILE_SORTS = new Set<OAuthWorkspaceSortKey>([
  'custom',
  'name-asc',
  'name-desc',
  'priority-desc',
  'weight-desc',
  'quota-asc',
  'quota-desc',
]);
const PAGE_SIZES = new Set<number>([12, 24, 48]);

export interface OAuthManagementViewPreference {
  provider: string;
  pageSize: 12 | 24 | 48;
  layout: OAuthWorkspaceLayout;
  status: AuthFileStatusFilter;
  quota: OAuthWorkspaceQuotaFilter;
  sort: OAuthWorkspaceSortKey;
}

export const DEFAULT_OAUTH_MANAGEMENT_VIEW: OAuthManagementViewPreference = {
  provider: 'all',
  pageSize: 12,
  layout: DEFAULT_OAUTH_WORKSPACE_LAYOUT,
  status: 'all',
  quota: 'all',
  sort: DEFAULT_OAUTH_SORT,
};

export const OAUTH_VIEW_PREFERENCE_QUERY_KEYS = ['provider', 'status', 'quota', 'sort', 'page_size', 'layout'] as const;

export function hasOAuthManagementViewChange(
  changes: Record<string, string | number | null | undefined>,
): boolean {
  return OAUTH_VIEW_PREFERENCE_QUERY_KEYS.some((key) => key in changes);
}

/**
 * Applies explicit query-parameter edits onto the saved view preference without
 * persisting unrelated URL overrides (such as a deep link's `?provider=`).
 */
export function applyOAuthManagementViewChanges(
  current: OAuthManagementViewPreference,
  changes: Record<string, string | number | null | undefined>,
): OAuthManagementViewPreference {
  const base = new URLSearchParams({
    provider: current.provider,
    status: current.status,
    quota: current.quota,
    sort: current.sort,
    layout: current.layout,
    page_size: String(current.pageSize),
  });
  const next = parseOAuthWorkspaceQuery(updateWorkspaceSearch(base, changes));
  return {
    provider: next.provider,
    pageSize: next.pageSize,
    layout: next.layout,
    status: next.status,
    quota: next.quota,
    sort: next.sort,
  };
}

/**
 * Resolves the active provider scope for the OAuth workspace:
 * 1. An explicit URL `?provider=` override always wins (preserving deep links and history).
 * 2. Without a URL override, keep the restored provider when it is `'all'`, present in the loaded
 *    fleet, or waiting on credential/plugin/quota metadata that could still resolve to it.
 * 3. Once the loaded fleet rules the saved provider out, fall back to `'all'`.
 */
export function resolveOAuthWorkspaceProvider(
  provider: string,
  options: {
    hasUrlProvider: boolean;
    availableProviders: readonly string[];
    files?: readonly ManagementAuthFile[];
    isPluginsPending?: boolean;
    isQuotaPending?: boolean;
  },
): string {
  if (provider === 'all' || options.hasUrlProvider) return provider;
  if (!options.files) return provider;
  if (options.availableProviders.includes(provider)) return provider;
  if (options.isPluginsPending && options.files.some((file) => normalizedKey(file.oauth_provider) === provider)) {
    return provider;
  }
  if (options.isQuotaPending && options.files.some((file) => credentialProviderFamily(file) === 'unknown')) {
    return provider;
  }
  return 'all';
}

export function parseOAuthManagementView(raw: unknown): OAuthManagementViewPreference | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const record = raw as Record<string, unknown>;
  const params = new URLSearchParams();
  for (const key of ['provider', 'status', 'quota', 'sort', 'layout'] as const) {
    if (typeof record[key] === 'string') params.set(key, record[key]);
  }
  const query = parseOAuthWorkspaceQuery(params);
  return {
    provider: query.provider,
    pageSize: typeof record.pageSize === 'number' && PAGE_SIZES.has(record.pageSize)
      ? record.pageSize as 12 | 24 | 48
      : DEFAULT_OAUTH_MANAGEMENT_VIEW.pageSize,
    layout: query.layout,
    status: query.status,
    quota: query.quota,
    sort: query.sort,
  };
}
const BUILTIN_SIGN_IN_IDS: Record<string, string> = {
  claude: 'anthropic',
  antigravity: 'antigravity',
  codex: 'codex',
  xai: 'xai',
  kimi: 'kimi',
  devin: 'devin',
  meta: 'meta',
  copilot: 'copilot',
  'google-ultra': 'google-ultra',
};

const NO_PORTAL_KEYS: ReadonlySet<string> = new Set();

function normalizedKey(value: string | undefined): string {
  return (value ?? '').trim().toLowerCase();
}

function countValues(values: string[]): Map<string, number> {
  const counts = new Map<string, number>();
  for (const value of values) {
    if (!value) continue;
    counts.set(value, (counts.get(value) ?? 0) + 1);
  }
  return counts;
}

export function resolveAuthorizationProviderId(
  displayProvider: string,
  choices: OAuthProviderChoice[],
): string | undefined {
  const normalized = normalizedKey(displayProvider);
  if (!normalized) return undefined;
  const directBuiltin = BUILTIN_SIGN_IN_IDS[normalized];
  if (directBuiltin) return directBuiltin;
  const choice = choices.find((candidate) => normalizedKey(candidate.id) === normalized);
  return choice?.id;
}

function hasMeaningfulObservation(item: QuotaItem): boolean {
  return Boolean(
    (item.windows?.length ?? 0) > 0
      || item.plan
      || item.reset_credits
      || item.reset_grants_observed === true
      || (item.reset_grants?.length ?? 0) > 0
      || item.reset_grants_error
      || item.active_cooldown?.is_active
      || (item.model_cooldowns?.length ?? 0) > 0
      || Object.keys(item.raw_signals ?? {}).length > 0
      || Object.keys(item.quota?.signals ?? {}).length > 0
      || Object.keys(item.model_quotas ?? {}).length > 0,
  );
}

function conditionFromWindows(item: QuotaItem): OAuthWorkspaceQuotaCondition {
  const evaluation = evaluateQuotaWindows(item);
  if (!evaluation.hasReadable) return 'unobserved';
  if (evaluation.isAllExhausted) return 'exhausted';
  if (evaluation.isPartiallyExhausted) return 'warning';
  const minimum = Math.max(0, Math.min(100, evaluation.availableMinRemaining));
  if (minimum >= 70) return 'healthy';
  if (minimum >= 25) return 'warning';
  return 'exhausted';
}

export function quotaConditionOf(item: QuotaItem | undefined): OAuthWorkspaceQuotaCondition {
  if (!item) return 'unobserved';
  if (item.status === 'loading') return 'loading';
  if (item.active_cooldown?.is_active || item.status === 'cooldown') return 'cooldown';
  if (item.status === 'exhausted') {
    if (quotaExhaustedPoolsOf(item).length > 0) return 'warning';
    return 'exhausted';
  }
  if (item.status === 'warning') return 'warning';
  if (item.recommendation?.status === 'needs_reauth' || item.recommendation?.action === 'reauth') return 'reauth';
  if (item.status === 'error') return 'error';
  if (item.status === 'stale') return 'stale';
  if ((item.model_cooldowns?.length ?? 0) > 0) return 'warning';
  if (item.status === 'healthy') return 'healthy';
  return conditionFromWindows(item);
}

/**
 * Whether the quota keeps the credential from serving. A low but usable reading (`warning`) is not:
 * its bars already say how much is left, and flagging it buried the credentials that cannot serve.
 */
export function isQuotaAttention(condition: OAuthWorkspaceQuotaCondition): boolean {
  return condition === 'exhausted'
    || condition === 'cooldown'
    || condition === 'error'
    || condition === 'reauth';
}

/**
 * Projects the two management reads into one credential-centred collection.
 *
 * The quota response participates only when both sides carry one unique nonempty
 * auth index. Ambiguity is preserved in the projection rather than resolved to a
 * guess, and quota-only observations remain diagnostics rather than new rows.
 */
export function buildOAuthWorkspaceProjection(
  files: ManagementAuthFile[],
  quotas: QuotaItem[],
  choices: OAuthProviderChoice[],
  multiPortalKeys: ReadonlySet<string> = NO_PORTAL_KEYS,
): OAuthWorkspaceProjection {
  const fileNames = countValues(files.map((file) => file.name.trim()).filter(Boolean));
  const fileIndexes = countValues(files.map((file) => file.auth_index ?? '').filter(Boolean));
  const quotaIndexes = countValues(quotas.map((quota) => quota.auth_index ?? '').filter(Boolean));
  const quotasByIndex = new Map<string, QuotaItem[]>();
  for (const quota of quotas) {
    const index = quota.auth_index ?? '';
    if (!index) continue;
    const list = quotasByIndex.get(index) ?? [];
    list.push(quota);
    quotasByIndex.set(index, list);
  }

  const occurrences = new Map<string, number>();
  const records = files.map((file): OAuthWorkspaceRecord => {
    const name = file.name.trim();
    const authIndex = (file.auth_index ?? '') || undefined;
    const tuple = JSON.stringify([name, authIndex ?? '']);
    const occurrence = (occurrences.get(tuple) ?? 0) + 1;
    occurrences.set(tuple, occurrence);

    const nameCount = fileNames.get(name) ?? 0;
    const indexCount = authIndex ? fileIndexes.get(authIndex) ?? 0 : 0;
    const quotaMatches = authIndex ? quotasByIndex.get(authIndex) ?? [] : [];
    let quotaMatch: OAuthWorkspaceQuotaMatch = 'matched';
    let quota: QuotaItem | undefined;
    if (!authIndex) {
      quotaMatch = 'missing-index';
    } else if (indexCount !== 1) {
      quotaMatch = 'ambiguous-file-index';
    } else if (quotaMatches.length > 1) {
      quotaMatch = 'ambiguous-quota-index';
    } else if (quotaMatches.length === 0) {
      quotaMatch = 'missing-quota';
    } else {
      quota = quotaMatches[0];
    }

    const uniqueFileTarget = nameCount === 1;
    const uniqueIndex = Boolean(authIndex) && indexCount === 1 && (quotaIndexes.get(authIndex ?? '') ?? 0) <= 1;
    const condition = quota ? quotaConditionOf(quota) : 'unobserved';
    const unsupported = quota ? !quota.capabilities?.refresh_supported : false;
    const displayProvider = canonicalDisplayProviderKey(file, quota, multiPortalKeys);
    const fileBacked = !file.runtime_only;

    return {
      key: `${tuple}#${occurrence}`,
      file,
      quota,
      quotaMatch,
      quotaCondition: condition,
      isQuotaAttention: file.requires_sign_in === true || isQuotaAttention(condition)
        || quota?.recommendation?.action === 'reauth',
      isQuotaUnsupported: unsupported,
      isQuotaObserved: quota ? hasMeaningfulObservation(quota) : false,
      displayProvider,
      authorizationProviderId: resolveAuthorizationProviderId(displayProvider, choices),
      fileName: name,
      authIndex,
      hasUniqueFileName: uniqueFileTarget,
      hasUniqueAuthIndex: uniqueIndex,
      canSelectForFileBatch: fileBacked && uniqueFileTarget,
      canEditFile: fileBacked && uniqueFileTarget,
      canToggleFile: fileBacked && uniqueFileTarget,
      canDownloadFile: fileBacked && uniqueFileTarget,
      canDeleteFile: fileBacked && uniqueFileTarget,
      canRefreshQuota: Boolean(
        quota
          && uniqueIndex
          && !file.disabled
          && quota.capabilities?.refresh_supported,
      ),
      canClearCooldown: Boolean(
        quota
          && uniqueIndex
          && quota.capabilities?.clear_cooldown_supported
          && (quota.active_cooldown?.is_active || (quota.model_cooldowns?.length ?? 0) > 0),
      ),
      canReleaseSessionAffinity: Boolean((authIndex && uniqueIndex) || (name && uniqueFileTarget)),
      // The bank of credits decides whether redeeming is offered. Upstream's
      // `applicable_available_count` is not the gate: it refines which credits would apply
      // right now, while the consume response is what states the outcome.
      canRedeemCredit: Boolean(
        quota
          && uniqueIndex
          && !file.disabled
          && quota.capabilities?.reset_credit_supported
          && (quota.reset_credits?.available_count ?? 0) > 0,
      ),
    };
  });

  const knownIndexes = new Set(
    files
      .map((file) => file.auth_index ?? '')
      .filter((index) => index && fileIndexes.get(index) === 1),
  );
  const quotaOnly = quotas.filter((quota) => {
    const index = quota.auth_index ?? '';
    return !index || !knownIndexes.has(index);
  });

  return {
    records,
    quotaOnly,
    duplicateAuthIndexes: Array.from(fileIndexes.entries())
      .filter(([, count]) => count > 1)
      .map(([index]) => index)
      .sort(),
    duplicateFileNames: Array.from(fileNames.entries())
      .filter(([, count]) => count > 1)
      .map(([name]) => name)
      .sort(),
    missingAuthIndexCount: files.filter((file) => !(file.auth_index ?? '')).length,
  };
}

/**
 * Resolves the workspace sync-diagnostic banner counts.
 *
 * Auth-file diagnostics (`duplicateIndexes`, `duplicateFiles`, `missingIndexes`) come from a
 * single response and remain visible immediately. `quotaOnly` compares two independent queries
 * (`management-auth-files` and `management-quota`), so it updates only once both reads have
 * settled without error: while either query is refreshing it holds the last settled count
 * (starting at 0), preventing transient post-delete warnings while keeping an established
 * warning mounted during routine background polls. When either query errors, `quotaOnly` clears
 * to 0 so the dedicated load-failure banner owns the error.
 */
export function resolveOAuthWorkspaceDiagnostics(
  projection: OAuthWorkspaceProjection,
  readiness: OAuthWorkspaceDiagnosticReadiness,
): OAuthWorkspaceDiagnostics {
  const duplicateIndexes = projection.duplicateAuthIndexes.length;
  const duplicateFiles = projection.duplicateFileNames.length;
  const missingIndexes = projection.missingAuthIndexCount;
  const quotaOnly = readiness.hasError
    ? 0
    : readiness.isFilesSettled && readiness.isQuotaSettled
      ? projection.quotaOnly.length
      : (readiness.previousQuotaOnly ?? 0);
  return {
    duplicateIndexes,
    duplicateFiles,
    missingIndexes,
    quotaOnly,
    hasIssues: duplicateIndexes > 0 || duplicateFiles > 0 || missingIndexes > 0 || quotaOnly > 0,
  };
}

export function matchesQuotaFilter(
  record: OAuthWorkspaceRecord,
  filter: OAuthWorkspaceQuotaFilter,
): boolean {
  if (filter === 'all') return true;
  if (filter === 'attention') return record.isQuotaAttention;
  if (filter === 'unsupported') return record.isQuotaUnsupported;
  if (filter === 'unobserved') return record.quotaCondition === 'unobserved';
  return record.quotaCondition === filter;
}

// Reuses `authFileLogic`'s predicates rather than restating them: the summary strip counts
// with the same functions, and a second copy of "healthy" would let the Active count
// disagree with the rows the enabled filter returns.
export function filterOAuthWorkspaceRecords(
  records: OAuthWorkspaceRecord[],
  query: string,
  provider: string,
  status: AuthFileStatusFilter,
  quotaFilter: OAuthWorkspaceQuotaFilter,
): OAuthWorkspaceRecord[] {
  const needle = query.trim().toLowerCase();
  return records.filter((record) => {
    if (provider !== 'all' && record.displayProvider !== provider) return false;
    if (!matchesStatusFilter(record.file, status)) return false;
    if (!matchesQuotaFilter(record, quotaFilter)) return false;
    if (!needle) return true;
    const values = [
      fileText(record.file.name),
      fileText(record.file.email),
      fileText(record.file.project_id),
      fileText(record.file.type),
      fileText(record.file.provider),
      fileText(record.file.auth_index),
      fileText(record.file.note),
      fileText(record.file.display_name),
      fileText(record.file.status_message),
      fileText(record.quota?.plan?.plan_label),
      fileText(record.quota?.error),
      fileText(record.quota?.recommendation?.reason),
    ];
    return values.some((value) => value.includes(needle));
  });
}

function fileText(value: unknown): string {
  return String(value ?? '').trim().toLowerCase();
}

export function sortOAuthWorkspaceRecords(
  records: OAuthWorkspaceRecord[],
  sort: OAuthWorkspaceSortKey,
): OAuthWorkspaceRecord[] {
  const copy = [...records];
  // Reuse comparison setup within this sort only; each invocation still resolves the default locale.
  let nameCollator: Intl.Collator | undefined;
  const byName = (left: OAuthWorkspaceRecord, right: OAuthWorkspaceRecord) => {
    // The operator's name leads when it exists; an unnamed credential keeps its file-name order.
    // A masked account is not a name and must not decide the order: two accounts can mask alike.
    nameCollator ??= new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
    return nameCollator.compare(left.file.display_name || left.file.name, right.file.display_name || right.file.name);
  };
  switch (sort) {
    case 'name-desc':
      return copy.sort((left, right) => byName(right, left));
    case 'priority-desc':
      return copy.sort((left, right) => {
        const priorityDelta = (right.file.priority ?? 0) - (left.file.priority ?? 0);
        return priorityDelta || byName(left, right);
      });
    case 'weight-desc':
      return copy.sort((left, right) => {
        const weightDelta = (right.file.weight ?? 1) - (left.file.weight ?? 1);
        return weightDelta || byName(left, right);
      });
    // The custom order is applied per section over the name order; a credential it does not name
    // keeps its place by name.
    case 'custom':
    case 'name-asc':
    default:
      return copy.sort(byName);
  }
}

export function workspaceProviderOptions(
  records: OAuthWorkspaceRecord[],
  choices: OAuthProviderChoice[],
): string[] {
  const observed = records.map((record) => record.displayProvider).filter((provider) => provider && provider !== 'unknown');
  const connectable = choices.map((choice) => {
    const id = normalizedKey(choice.id);
    if (id === 'anthropic') return 'claude';
    return getCredentialProviderMetadata(id).id || id;
  }).filter(Boolean);
  const extras = Array.from(new Set([...observed, ...connectable]))
    .filter((provider) => !PRIMARY_CREDENTIAL_PROVIDERS.includes(provider))
    .sort();
  return [...PRIMARY_CREDENTIAL_PROVIDERS, ...extras];
}

export function workspaceProviderCounts(records: OAuthWorkspaceRecord[]): Record<string, number> {
  const counts: Record<string, number> = { all: records.length };
  for (const record of records) {
    counts[record.displayProvider] = (counts[record.displayProvider] ?? 0) + 1;
  }
  return counts;
}

export interface QuotaRefreshTargetPlan {
  eligibleIndexes: string[];
  skipped: Array<{ authIndex?: string; name: string; reason: string }>;
}

export function buildQuotaRefreshTargets(
  records: OAuthWorkspaceRecord[],
): QuotaRefreshTargetPlan {
  const source = records;
  const seen = new Set<string>();
  const eligibleIndexes: string[] = [];
  const skipped: QuotaRefreshTargetPlan['skipped'] = [];
  for (const record of source) {
    const index = record.authIndex;
    if (!index) {
      skipped.push({ name: record.fileName, reason: 'missing-auth-index' });
      continue;
    }
    if (!record.hasUniqueAuthIndex) {
      skipped.push({ authIndex: index, name: record.fileName, reason: 'ambiguous-auth-index' });
      continue;
    }
    if (!record.quota) {
      skipped.push({ authIndex: index, name: record.fileName, reason: 'missing-quota-observation' });
      continue;
    }
    if (record.file.disabled) {
      skipped.push({ authIndex: index, name: record.fileName, reason: 'credential-disabled' });
      continue;
    }
    if (!record.quota.capabilities?.refresh_supported) {
      skipped.push({ authIndex: index, name: record.fileName, reason: 'refresh-unsupported' });
      continue;
    }
    if (!seen.has(index)) {
      seen.add(index);
      eligibleIndexes.push(index);
    }
  }
  return { eligibleIndexes, skipped };
}

export function parseOAuthWorkspaceQuery(params: URLSearchParams): OAuthWorkspaceQueryState {
  const provider = normalizedKey(params.get('provider') || '') || 'all';
  const query = params.get('q') ?? '';
  const statusRaw = params.get('status') as AuthFileStatusFilter | null;
  const quotaRaw = params.get('quota') as OAuthWorkspaceQuotaFilter | null;
  const sortRaw = params.get('sort') as OAuthWorkspaceSortKey | null;
  const pageRaw = Number(params.get('page') ?? '1');
  const pageSizeRaw = Number(params.get('page_size') ?? '12');
  const densityRaw = params.get('density');
  const layoutRaw = params.get('layout');
  const action = params.get('action') === 'connect' ? 'connect' : undefined;
  const connectProviderRaw = normalizedKey(params.get('connect_provider') || '');
  const connectProvider = connectProviderRaw && OAUTH_PROVIDER_PATTERN.test(connectProviderRaw)
    ? connectProviderRaw
    : undefined;
  const focus = params.get('focus') === 'quota' ? 'quota' : undefined;

  return {
    provider,
    query,
    status: statusRaw && AUTH_FILE_STATUS_FILTERS.has(statusRaw) ? statusRaw : 'all',
    quota: quotaRaw && QUOTA_FILTERS.has(quotaRaw) ? quotaRaw : 'all',
    sort: sortRaw && AUTH_FILE_SORTS.has(sortRaw) ? sortRaw : DEFAULT_OAUTH_SORT,
    page: Number.isFinite(pageRaw) && pageRaw >= 1 ? Math.floor(pageRaw) : 1,
    pageSize: PAGE_SIZES.has(pageSizeRaw) ? pageSizeRaw as 12 | 24 | 48 : 12,
    layout: layoutRaw === 'cards' ? 'cards' : 'list',
    health: parseHealthLens(params.get('health')),
    notice: parseNoticeId(params.get('notice')) ?? 'all',
    density: densityRaw === 'compact' || densityRaw === 'expanded' ? densityRaw : undefined,
    action,
    connectProvider,
    focus,
  };
}

export function updateWorkspaceSearch(
  current: URLSearchParams,
  changes: Record<string, string | number | null | undefined>,
): URLSearchParams {
  const next = new URLSearchParams(current);
  for (const [key, value] of Object.entries(changes)) {
    if (value == null || value === '') {
      next.delete(key);
    } else {
      next.set(key, String(value));
    }
  }
  return next;
}

/** The same address with every credential listed. `all` is written out, or the saved view would fill it in. */
export function withoutListFilters(current: URLSearchParams): URLSearchParams {
  return updateWorkspaceSearch(current, { provider: 'all', status: 'all', quota: 'all', q: null, health: null, notice: null });
}

/** Consume a one-shot action so a later render cannot reopen the panel it requested. */
export function consumeOneShotIntent(params: URLSearchParams): URLSearchParams {
  const next = new URLSearchParams(params);
  next.delete('action');
  next.delete('connect_provider');
  next.delete('focus');
  next.delete('credential');
  return next;
}

/** The page of a list its record is on, or the first where the list does not hold it. */
export function pageOfRecord(records: readonly { key: string }[], key: string, pageSize: number): number {
  return Math.floor(Math.max(0, records.findIndex((record) => record.key === key)) / pageSize) + 1;
}

export function legacyOAuthManagementRedirect(
  from: '/oauth' | '/auth-files' | '/quota',
  search: URLSearchParams,
): string {
  const next = new URLSearchParams();
  const rawProvider = normalizedKey(search.get('provider') || '');
  const provider = rawProvider === 'anthropic'
    ? 'claude'
    : rawProvider
      ? getCredentialProviderMetadata(rawProvider).id || rawProvider
      : '';
  const query = search.get('q');
  if (provider) next.set('provider', provider);
  if (query) next.set('q', query);

  if (from === '/oauth') {
    next.set('action', 'connect');
    const connectProvider = BUILTIN_SIGN_IN_IDS[provider] ?? rawProvider;
    if (connectProvider) next.set('connect_provider', connectProvider);
  } else if (from === '/quota') {
    next.set('density', 'expanded');
    next.set('focus', 'quota');
  }
  const suffix = next.toString();
  return `/oauth-management${suffix ? `?${suffix}` : ''}`;
}

export { quotaRefreshOutcomeKind } from '../../shared/utils/quotaRefreshOutcome';

/**
 * What the row's headline says before the operator reveals the account: the operator's own name, or
 * the masked account, or the file's identity. The drag chip, the handle's label and the capacity
 * details repeat it, so none of them publishes an address the row keeps masked.
 */
export function maskedCredentialLabel(record: OAuthWorkspaceRecord): string {
  const displayName = record.file.display_name?.trim();
  if (displayName) return displayName;
  const identity = deriveAuthFileIdentity(record.file);
  if (!identity.isAccountPrimary) return identity.primary;
  const formatted = formatCredentialAccount(identity.primary, record.file, record.displayProvider);
  return formatted !== ACCOUNT_MASK ? formatted : maskAccountIn(record.file.name, identity.primary);
}

/**
 * Resolves the CPA session-affinity release selector for one workspace credential,
 * preferring a unique `auth_index` (paired with a unique filename when present) and
 * falling back to a unique filename when `auth_index` is missing or ambiguous.
 */
export function sessionAffinitySelectorOf(
  record: OAuthWorkspaceRecord,
): SessionAffinityReleaseSelector | undefined {
  if (!record.canReleaseSessionAffinity) return undefined;
  if (record.authIndex && record.hasUniqueAuthIndex) {
    return {
      auth_index: record.authIndex,
      ...(record.hasUniqueFileName && record.fileName ? { name: record.fileName } : {}),
    };
  }
  return record.fileName ? { name: record.fileName } : undefined;
}

export function sessionAffinityReservationKeyOf(record: OAuthWorkspaceRecord): string {
  return record.authIndex && record.hasUniqueAuthIndex
    ? `affinity:${record.authIndex}`
    : `affinity:file:${record.fileName}`;
}

export interface BatchSessionAffinityFailure {
  key: string;
  name: string;
  error: unknown;
}

export interface BatchSessionAffinityOutcome {
  removed: number;
  active: boolean;
  succeededKeys: string[];
  failures: BatchSessionAffinityFailure[];
  unsupported: boolean;
}

/**
 * Releases CPA sticky session-affinity bindings sequentially across selected credentials.
 *
 * Kept sequential because `DELETE /api/v1/management/routing/session-affinity` acquires
 * the server's single global write permit (5s admission timeout); concurrent browser calls
 * risk `write_busy` failures without improving upstream throughput.
 */
export async function executeBatchReleaseSessionAffinity(
  records: readonly OAuthWorkspaceRecord[],
  releaseFn: (selector: SessionAffinityReleaseSelector) => Promise<SessionAffinityReleaseResponse>,
  isUnsupportedError: (error: unknown) => boolean,
): Promise<BatchSessionAffinityOutcome> {
  let removed = 0;
  let active = false;
  const succeededKeys: string[] = [];
  const failures: BatchSessionAffinityFailure[] = [];
  let unsupported = false;

  for (let index = 0; index < records.length; index += 1) {
    const record = records[index]!;
    const selector = sessionAffinitySelectorOf(record);
    if (!selector) continue;
    try {
      const result = await releaseFn(selector);
      removed += result.removed;
      if (result.active) active = true;
      succeededKeys.push(record.key);
    } catch (error) {
      if (isUnsupportedError(error)) {
        if (succeededKeys.length === 0 && failures.length === 0) {
          unsupported = true;
        } else {
          for (let remaining = index; remaining < records.length; remaining += 1) {
            const target = records[remaining]!;
            if (!sessionAffinitySelectorOf(target)) continue;
            failures.push({
              key: target.key,
              name: maskedCredentialLabel(target),
              error,
            });
          }
        }
        break;
      }
      failures.push({
        key: record.key,
        name: maskedCredentialLabel(record),
        error,
      });
    }
  }

  return { removed, active, succeededKeys, failures, unsupported };
}

export type OAuthCompletionKind =
  | 'new'
  | OAuthOutcomeClassification
  | 'ambiguous'
  | 'refresh-failed';

export interface OAuthCompletionResult {
  providerId: string;
  kind: OAuthCompletionKind;
  recordKey?: string;
  outcome?: OAuthStatusOutcome;
}

/**
 * Resolves a completed OAuth credential reference projected by OMC's facade
 * (`name` / `auth_index`) to a single workspace record without guessing when
 * identifiers collide or diverge.
 */
export function findCompletedCredentialRecord(
  records: readonly OAuthWorkspaceRecord[],
  ref: OAuthStatusCredentialRef | undefined,
): OAuthWorkspaceRecord | undefined {
  if (!ref) return undefined;
  const name = ref.name?.trim() ?? '';
  const authIndex = ref.auth_index?.trim() ?? '';
  if (!name && !authIndex) return undefined;
  if (name && authIndex) {
    const exact = records.filter((record) => record.fileName === name && record.authIndex === authIndex);
    return exact.length === 1 ? exact[0] : undefined;
  }
  if (authIndex) {
    const byIndex = records.filter((record) => record.authIndex === authIndex);
    return byIndex.length === 1 ? byIndex[0] : undefined;
  }
  const byName = records.filter((record) => record.fileName === name);
  return byName.length === 1 ? byName[0] : undefined;
}

/**
 * Resolves an untargeted OAuth completion once the credential list settles:
 * prefers CPA's explicit completion outcome and resolved credential reference,
 * falling back to the pre-start snapshot diff only for legacy CPA builds that
 * omit completion outcome data.
 */
export function resolveOAuthCompletion(
  pending: {
    providerId: string;
    snapshot: ReadonlySet<string>;
    outcome?: OAuthStatusOutcome;
  },
  records: readonly OAuthWorkspaceRecord[],
  isRefreshError: boolean,
): OAuthCompletionResult {
  const outcomeKind = classifyOAuthStatusOutcome(pending.outcome);
  if (isRefreshError) {
    if (outcomeKind && outcomeKind !== 'adopted') {
      return { providerId: pending.providerId, kind: outcomeKind, outcome: pending.outcome };
    }
    return { providerId: pending.providerId, kind: 'refresh-failed', outcome: pending.outcome };
  }
  if (pending.outcome) {
    const matched = findCompletedCredentialRecord(records, pending.outcome.credential);
    if (outcomeKind) {
      return { providerId: pending.providerId, kind: outcomeKind, recordKey: matched?.key, outcome: pending.outcome };
    }
    if (matched) {
      return { providerId: pending.providerId, kind: 'new', recordKey: matched.key, outcome: pending.outcome };
    }
    return { providerId: pending.providerId, kind: 'ambiguous', outcome: pending.outcome };
  }
  const candidates = records.filter((record) => {
    if (pending.snapshot.has(record.key)) return false;
    return record.authorizationProviderId === pending.providerId || record.displayProvider === pending.providerId;
  });
  if (candidates.length === 1) {
    return { providerId: pending.providerId, kind: 'new', recordKey: candidates[0].key };
  }
  return { providerId: pending.providerId, kind: 'ambiguous' };
}

export function describeOAuthCompletion(
  result: OAuthCompletionResult | undefined,
  t: TFunc,
): OAuthCompletionFeedback | undefined {
  if (!result) return undefined;
  switch (result.kind) {
    case 'ambiguous':
      return { tone: 'warning', title: t('omc.oauth_success_ambiguous') };
    case 'refresh-failed':
      return { tone: 'warning', title: t('omc.oauth_success_refresh_failed') };
    case 'new':
      return { tone: 'success', title: t('omc.oauth_success_new_credential') };
    case 'adopted':
    case 'saved-not-adopted':
    case 'adoption-failed':
    case 'verification-failed':
      return describeOAuthStatusOutcome(result.outcome, t);
  }
}
