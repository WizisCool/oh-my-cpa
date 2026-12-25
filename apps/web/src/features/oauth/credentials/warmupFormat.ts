import type { MessageKey } from '../../../shared/i18n/catalog';
import type { TFunc } from '../../../shared/i18n';
import type { StatusTone } from '../../../shared/components/common/StatusLabel';
import type { QuotaWindow } from '../../../shared/types/quota';
import type { WarmupCatalog, WarmupCatalogAccount, WarmupRun, WarmupTask, WarmupTrigger } from '../../../shared/types/warmup';
import { QUOTA_GROUP_LABEL_SEPARATOR } from '../../quota/quotaWindowSelection';
import { inferQuotaWindowKind, quotaDetailWindowFullName, quotaDetailWindowName } from '../credentialSections';

/** How the warmup drawer and a credential's warmup popover word and colour a run and its task. */
export const OUTCOME_KEYS: Record<WarmupRun['outcome'], MessageKey> = {
  ok: 'warmup.outcome_ok',
  failed: 'warmup.outcome_failed',
  unknown: 'warmup.outcome_unknown',
  running: 'warmup.outcome_running',
};

export const OUTCOME_TONES: Record<WarmupRun['outcome'], StatusTone> = {
  ok: 'success',
  failed: 'danger',
  unknown: 'warn',
  running: 'accent',
};

const WINDOW_KEYS: Record<string, MessageKey> = {
  five_hour: 'warmup.window_five_hour',
  weekly: 'warmup.window_weekly',
  seven_day: 'warmup.window_weekly',
};

export function formatInstant(iso: string | null | undefined, timeZone: string, locale: string): string {
  if (!iso) return '';
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return iso;
  // Keep this small formatter independent of the shared calendar cache: warmup status is read
  // across routes, and joining those module graphs promotes deferred route CSS into startup.
  const options: Intl.DateTimeFormatOptions = {
    month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
    ...(/^fa(?:-|$)/i.test(locale) ? { calendar: 'gregory', numberingSystem: 'latn' } : {}),
  };
  try {
    return new Intl.DateTimeFormat(locale, { ...options, timeZone: timeZone || 'UTC' }).format(ms);
  } catch {
    return new Intl.DateTimeFormat(locale, { ...options, timeZone: 'UTC' }).format(ms);
  }
}

export function catalogAccounts(catalog: WarmupCatalog | undefined): WarmupCatalogAccount[] {
  return catalog?.providers.flatMap((group) => group.accounts) ?? [];
}

export function findAccount(catalog: WarmupCatalog | undefined, task: Pick<WarmupTask, 'auth_index' | 'account'>): WarmupCatalogAccount | undefined {
  const accounts = catalogAccounts(catalog);
  return (task.auth_index ? accounts.find((acc) => acc.auth_index === task.auth_index) : undefined)
    ?? (task.account ? accounts.find((acc) => acc.name === task.account) : undefined);
}

export function accountLabel(account: WarmupCatalogAccount | undefined, task: Pick<WarmupTask, 'account' | 'auth_index'>): string {
  return account?.email || account?.name || task.account || task.auth_index;
}

export function toWarmupQuotaWindow(id: string, label: string): QuotaWindow {
  const scope: QuotaWindow['scope'] = id.startsWith('ag_') || label.includes(QUOTA_GROUP_LABEL_SEPARATOR)
    ? 'group'
    : id.startsWith('code_review_')
      ? 'code_review'
      : id.startsWith('addl_') || id === 'seven_day_sonnet' || id === 'seven_day_opus' || id === 'seven_day_fable'
        ? 'model'
        : 'standard';
  return { id, label, kind: inferQuotaWindowKind(id, label), scope };
}

/** A window's name; `isGrouped` keeps the model group in front where nothing else names it. */
export function windowLabel(id: string | undefined, account: WarmupCatalogAccount | undefined, t: TFunc, isGrouped = false): string {
  const key = id ? WINDOW_KEYS[id] : undefined;
  if (key) return t(key);
  const label = account?.windows.find((w) => w.id === id)?.label;
  if (!label) return id || '';
  const window = toWarmupQuotaWindow(id ?? '', label);
  return isGrouped ? quotaDetailWindowFullName(window, t) : quotaDetailWindowName(window, t);
}

export function describeTrigger(trigger: WarmupTrigger, account: WarmupCatalogAccount | undefined, fallbackZone: string, t: TFunc): string {
  switch (trigger.kind) {
    case 'window':
      return t('warmup.summary_window', { window: windowLabel(trigger.window, account, t, true) });
    case 'daily':
      return t('warmup.summary_daily', { time: trigger.time ?? '08:55', zone: trigger.time_zone || fallbackZone || 'UTC' });
    case 'every':
      return t('warmup.summary_every', { hours: trigger.hours ?? 5 });
  }
}

/** When an enabled task next fires, the snapshot a window trigger is waiting for, or that it is paused. */
export function nextRunLabel(task: WarmupTask, next: string | null | undefined, timeZone: string, locale: string, t: TFunc): string {
  if (!task.enabled) return t('warmup.paused');
  if (next) return t('warmup.row_next', { time: formatInstant(next, timeZone, locale) });
  return task.trigger.kind === 'window' ? t('warmup.next_waiting') : '';
}
