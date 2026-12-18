import type { TFunc } from '../../../shared/i18n';
import type { WarmupCatalogAccount, WarmupRun, WarmupStateView, WarmupTask } from '../../../shared/types/warmup';
import type { OAuthWorkspaceRecord } from '../oauthWorkspaceLogic';
import { findAccount } from './warmupFormat';

/**
 * What a credential's warmup tasks amount to, most urgent first: a run in flight, an enabled task
 * whose last run failed, one whose last outcome is unknown, tasks waiting for their next trigger,
 * or only paused tasks. A paused task's old failure is history, not a problem.
 */
export type CredentialWarmupState = 'running' | 'failed' | 'unknown' | 'enabled' | 'paused';

export interface CredentialWarmupTask {
  task: WarmupTask;
  /** The task's newest run, if it has one on record. */
  latest?: WarmupRun;
  /** When an enabled task next fires; null while paused or waiting for a quota snapshot. */
  next: string | null;
  account?: WarmupCatalogAccount;
}

export interface CredentialWarmup {
  state: CredentialWarmupState;
  tasks: CredentialWarmupTask[];
  enabledCount: number;
  /**
   * An enabled task's newest run failed or ended unknown. It is counted apart from the credential's
   * own health, so a warmup that failed never marks a working credential unavailable.
   */
  hasIssue: boolean;
  timeZone: string;
}

/** The warmup in a few words: what it is doing, or that it failed. */
export function warmupStateLabel(warmup: Pick<CredentialWarmup, 'state' | 'enabledCount'>, t: TFunc): string {
  switch (warmup.state) {
    case 'running': return t('warmup.badge_running');
    case 'failed': return t('warmup.badge_failed');
    case 'unknown': return t('warmup.badge_unknown');
    case 'paused': return t('warmup.badge_paused');
    case 'enabled':
      return warmup.enabledCount > 1 ? t('warmup.badge_enabled_n', { n: warmup.enabledCount }) : t('warmup.badge_enabled');
  }
}

/** Target selectors captured when a task is pinned to a credential's scoped drawer. */
export interface WarmupPinnedTask {
  id: string;
  provider: string;
  authIndex: string;
  account: string;
}

/** The credential a warmup task names, as the warmup drawer narrows its list to it. */
export interface WarmupCredentialTarget {
  authIndex?: string;
  fileName: string;
  /** Every spelling of the credential's provider a task may carry. */
  providers: readonly string[];
  label: string;
  /** The tasks the page drew on the credential, pinned only while their target selectors stay unchanged. */
  pinnedTasks?: readonly WarmupPinnedTask[];
}

export function pinnedWarmupTasks(tasks: readonly WarmupTask[]): WarmupPinnedTask[] {
  return tasks.map((task) => ({
    id: task.id,
    provider: task.provider.trim().toLowerCase(),
    authIndex: task.auth_index.trim(),
    account: task.account.trim(),
  }));
}

export function warmupTargetOf(record: OAuthWorkspaceRecord, label: string): WarmupCredentialTarget {
  const providers = [record.displayProvider, record.quota?.provider, record.file.type, record.file.provider]
    .map((value) => value?.trim().toLowerCase() ?? '')
    .filter((value) => value !== '');
  return { authIndex: record.authIndex, fileName: record.fileName, providers: [...new Set(providers)], label };
}

function isProviderMatch(task: WarmupTask, target: WarmupCredentialTarget): boolean {
  const provider = task.provider.trim().toLowerCase();
  return provider === '' || target.providers.includes(provider);
}

/**
 * Whether a task warms this credential, the way the server resolves it when the task runs: its
 * auth index first, and the file name under the same provider when no credential carries that index.
 */
export function taskTargetsCredential(task: WarmupTask, target: WarmupCredentialTarget, isIndexKnown = Boolean(target.authIndex)): boolean {
  const index = task.auth_index.trim();
  if (index && isIndexKnown) return index === target.authIndex;
  return task.account.trim() !== '' && task.account.trim() === target.fileName && isProviderMatch(task, target);
}

function isPinnedTask(task: WarmupTask, target: WarmupCredentialTarget): boolean {
  const pinned = target.pinnedTasks?.find((entry) => entry.id === task.id);
  if (!pinned) return false;
  return pinned.provider === task.provider.trim().toLowerCase()
    && pinned.authIndex === task.auth_index.trim()
    && pinned.account === task.account.trim();
}

/** Whether the warmup drawer, narrowed to one credential, lists this task. */
export function isTaskInScope(task: WarmupTask, target: WarmupCredentialTarget): boolean {
  return isPinnedTask(task, target) || taskTargetsCredential(task, target);
}

/**
 * Each task's newest run. `latestRuns` carries every task's stored latest run independently of
 * the globally capped `runs` history; `runs` is merged on top when newer or when `latestRuns` is absent.
 */
export function latestRunsByTask(
  runs: readonly WarmupRun[],
  latestRuns?: Readonly<Record<string, WarmupRun>>,
): Map<string, WarmupRun> {
  const latest = new Map<string, WarmupRun>();
  if (latestRuns) {
    for (const [taskId, run] of Object.entries(latestRuns)) {
      if (run) latest.set(taskId, run);
    }
  }
  for (const run of runs) {
    const current = latest.get(run.task_id);
    if (!current || Date.parse(run.at) > Date.parse(current.at)) latest.set(run.task_id, run);
  }
  return latest;
}

/**
 * The tasks each credential carries, by record key. A task is drawn on a credential only when it
 * names exactly one: two credentials that share an auth index or a file name would otherwise both
 * claim a task the server sends from only one of them.
 */
export function matchWarmupTasks(records: readonly OAuthWorkspaceRecord[], tasks: readonly WarmupTask[]): Map<string, WarmupTask[]> {
  const byIndex = new Map<string, OAuthWorkspaceRecord[]>();
  const byName = new Map<string, OAuthWorkspaceRecord[]>();
  for (const record of records) {
    if (record.authIndex) byIndex.set(record.authIndex, [...(byIndex.get(record.authIndex) ?? []), record]);
    byName.set(record.fileName, [...(byName.get(record.fileName) ?? []), record]);
  }
  const matched = new Map<string, WarmupTask[]>();
  for (const task of tasks) {
    const index = task.auth_index.trim();
    const indexed = index ? byIndex.get(index) ?? [] : [];
    const candidates = indexed.length > 0
      ? indexed
      : (byName.get(task.account.trim()) ?? []).filter((record) => taskTargetsCredential(task, warmupTargetOf(record, ''), false));
    if (candidates.length !== 1) continue;
    const key = candidates[0].key;
    matched.set(key, [...(matched.get(key) ?? []), task]);
  }
  return matched;
}

export function summarizeCredentialWarmup(tasks: readonly CredentialWarmupTask[], timeZone = 'UTC'): CredentialWarmup | undefined {
  if (tasks.length === 0) return undefined;
  const enabled = tasks.filter((item) => item.task.enabled);
  const isRunning = tasks.some((item) => item.latest?.outcome === 'running');
  const hasFailed = enabled.some((item) => item.latest?.outcome === 'failed');
  const hasUnknown = enabled.some((item) => item.latest?.outcome === 'unknown');
  const state: CredentialWarmupState = isRunning
    ? 'running'
    : hasFailed ? 'failed'
      : hasUnknown ? 'unknown'
        : enabled.length > 0 ? 'enabled' : 'paused';
  return { state, tasks: [...tasks], enabledCount: enabled.length, hasIssue: hasFailed || hasUnknown, timeZone };
}

/** Every credential's warmup, by record key; a credential without a task has no entry. */
export function credentialWarmupByRecord(
  records: readonly OAuthWorkspaceRecord[],
  state: Pick<WarmupStateView, 'tasks' | 'runs' | 'latest_runs' | 'next' | 'catalog'> | undefined,
): Map<string, CredentialWarmup> {
  const result = new Map<string, CredentialWarmup>();
  if (!state || state.tasks.length === 0) return result;
  const latest = latestRunsByTask(state.runs, state.latest_runs);
  const timeZone = state.catalog?.timezone || 'UTC';
  for (const [key, tasks] of matchWarmupTasks(records, state.tasks)) {
    const summary = summarizeCredentialWarmup(tasks.map((task) => ({
      task,
      latest: latest.get(task.id),
      next: task.enabled ? state.next[task.id] ?? null : null,
      account: findAccount(state.catalog, task),
    })), timeZone);
    if (summary) result.set(key, summary);
  }
  return result;
}

/** The credentials whose warmup needs a look, for the provider tabs' attention dots. */
export function warmupIssueKeys(byRecord: ReadonlyMap<string, CredentialWarmup>): Set<string> {
  return new Set([...byRecord].filter(([, warmup]) => warmup.hasIssue).map(([key]) => key));
}
