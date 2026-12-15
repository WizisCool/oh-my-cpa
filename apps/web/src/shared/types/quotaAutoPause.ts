import type { TFunc } from '../i18n';
import type { QuotaAutoPause } from './quota';
import { formatTimeWithCountdown } from '../../features/quota/quotaFormat';

export const QUOTA_AUTO_PAUSE_PREFERENCE = 'omc_quota_auto_pause';
export const AUTO_PAUSE_MIN_PERCENT = 1;
export const AUTO_PAUSE_MAX_PERCENT = 100;

/**
 * The console states a threshold as the remaining quota that stops scheduling, matching the
 * remaining-first quota readings beside it. The stored policy keeps the server's used-percent
 * contract, so `remaining = 100 - used` and an inactive threshold (unset or 100) reads as off.
 */
export const AUTO_PAUSE_MIN_REMAINING_PERCENT = 1;
export const AUTO_PAUSE_MAX_REMAINING_PERCENT = 99;
export const AUTO_PAUSE_DEFAULT_REMAINING_PERCENT = 10;

export function autoPauseRemainingThreshold(usedPercent: number | null | undefined): number | null {
  return isActiveAutoPausePercent(usedPercent) ? AUTO_PAUSE_MAX_PERCENT - usedPercent : null;
}

export function autoPauseUsedThreshold(remainingPercent: number | null): number | null {
  return remainingPercent === null ? null : AUTO_PAUSE_MAX_PERCENT - remainingPercent;
}

export type QuotaAutoPauseOverrideMode = 'inherit' | 'custom' | 'off';

export interface QuotaAutoPauseOverride {
  mode: QuotaAutoPauseOverrideMode;
  five_hour_max_used_percent?: number | null;
  weekly_max_used_percent?: number | null;
  monthly_max_used_percent?: number | null;
}

export interface QuotaAutoPauseSettings {
  five_hour_max_used_percent: number | null;
  weekly_max_used_percent: number | null;
  monthly_max_used_percent: number | null;
  overrides?: Record<string, QuotaAutoPauseOverride>;
}

export const DEFAULT_QUOTA_AUTO_PAUSE: QuotaAutoPauseSettings = {
  five_hour_max_used_percent: null,
  weekly_max_used_percent: null,
  monthly_max_used_percent: null,
};

export function isValidAutoPausePercent(value: unknown): value is number | null {
  if (value === null) return true;
  return typeof value === 'number'
    && Number.isInteger(value)
    && value >= AUTO_PAUSE_MIN_PERCENT
    && value <= AUTO_PAUSE_MAX_PERCENT;
}

export function isActiveAutoPausePercent(value: number | null | undefined): value is number {
  return typeof value === 'number'
    && Number.isInteger(value)
    && value >= AUTO_PAUSE_MIN_PERCENT
    && value < AUTO_PAUSE_MAX_PERCENT;
}

function normalizeThreshold(value: unknown): number | null | undefined {
  if (value === undefined || value === null) return null;
  return isValidAutoPausePercent(value) ? value : undefined;
}

export function parseQuotaAutoPause(raw: unknown): QuotaAutoPauseSettings | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const obj = raw as Record<string, unknown>;
  const fiveHour = normalizeThreshold(obj.five_hour_max_used_percent);
  const weekly = normalizeThreshold(obj.weekly_max_used_percent);
  const monthly = normalizeThreshold(obj.monthly_max_used_percent);
  if (fiveHour === undefined || weekly === undefined || monthly === undefined) return undefined;

  let overrides: Record<string, QuotaAutoPauseOverride> | undefined;
  if (obj.overrides !== undefined && obj.overrides !== null) {
    if (typeof obj.overrides !== 'object' || Array.isArray(obj.overrides)) return undefined;
    const nextOverrides: Record<string, QuotaAutoPauseOverride> = {};
    for (const [rawKey, rawVal] of Object.entries(obj.overrides)) {
      const key = rawKey.trim();
      if (!key || !rawVal || typeof rawVal !== 'object' || Array.isArray(rawVal)) return undefined;
      const ov = rawVal as Record<string, unknown>;
      if (ov.mode === 'inherit') continue;
      if (ov.mode === 'off') {
        nextOverrides[key] = { mode: 'off' };
        continue;
      }
      if (ov.mode !== 'custom') return undefined;
      const ovFive = normalizeThreshold(ov.five_hour_max_used_percent);
      const ovWeekly = normalizeThreshold(ov.weekly_max_used_percent);
      const ovMonthly = normalizeThreshold(ov.monthly_max_used_percent);
      if (ovFive === undefined || ovWeekly === undefined || ovMonthly === undefined) return undefined;
      nextOverrides[key] = {
        mode: 'custom',
        five_hour_max_used_percent: ovFive,
        weekly_max_used_percent: ovWeekly,
        monthly_max_used_percent: ovMonthly,
      };
    }
    if (Object.keys(nextOverrides).length > 0) {
      overrides = nextOverrides;
    }
  }

  return {
    five_hour_max_used_percent: fiveHour,
    weekly_max_used_percent: weekly,
    monthly_max_used_percent: monthly,
    ...(overrides ? { overrides } : {}),
  };
}

export function getAutoPauseOverride(
  settings: QuotaAutoPauseSettings,
  authIndex: string | undefined,
): QuotaAutoPauseOverride {
  const key = authIndex?.trim();
  if (!key || !settings.overrides?.[key]) {
    return { mode: 'inherit', five_hour_max_used_percent: null, weekly_max_used_percent: null, monthly_max_used_percent: null };
  }
  const ov = settings.overrides[key];
  if (ov.mode === 'off') {
    return { mode: 'off', five_hour_max_used_percent: null, weekly_max_used_percent: null, monthly_max_used_percent: null };
  }
  if (ov.mode === 'custom') {
    return {
      mode: 'custom',
      five_hour_max_used_percent: ov.five_hour_max_used_percent ?? null,
      weekly_max_used_percent: ov.weekly_max_used_percent ?? null,
      monthly_max_used_percent: ov.monthly_max_used_percent ?? null,
    };
  }
  return { mode: 'inherit', five_hour_max_used_percent: null, weekly_max_used_percent: null, monthly_max_used_percent: null };
}

export function withAutoPauseOverride(
  settings: QuotaAutoPauseSettings,
  authIndex: string,
  override: QuotaAutoPauseOverride,
): QuotaAutoPauseSettings {
  const key = authIndex.trim();
  const nextOverrides: Record<string, QuotaAutoPauseOverride> = { ...(settings.overrides ?? {}) };
  if (!key || override.mode === 'inherit') {
    delete nextOverrides[key];
  } else if (override.mode === 'off') {
    nextOverrides[key] = { mode: 'off' };
  } else {
    nextOverrides[key] = {
      mode: 'custom',
      five_hour_max_used_percent: override.five_hour_max_used_percent ?? null,
      weekly_max_used_percent: override.weekly_max_used_percent ?? null,
      monthly_max_used_percent: override.monthly_max_used_percent ?? null,
    };
  }
  return {
    five_hour_max_used_percent: settings.five_hour_max_used_percent,
    weekly_max_used_percent: settings.weekly_max_used_percent,
    monthly_max_used_percent: settings.monthly_max_used_percent,
    ...(Object.keys(nextOverrides).length > 0 ? { overrides: nextOverrides } : {}),
  };
}

export function autoPauseOverridesEqual(left: QuotaAutoPauseOverride, right: QuotaAutoPauseOverride): boolean {
  if (left.mode !== right.mode) return false;
  if (left.mode !== 'custom') return true;
  return (left.five_hour_max_used_percent ?? null) === (right.five_hour_max_used_percent ?? null)
    && (left.weekly_max_used_percent ?? null) === (right.weekly_max_used_percent ?? null)
    && (left.monthly_max_used_percent ?? null) === (right.monthly_max_used_percent ?? null);
}

/** One line naming all window rules, e.g. "5-hour pauses at 10% remaining, weekly off, monthly off". */
export function describeAutoPauseRules(
  fiveHourUsedPercent: number | null | undefined,
  weeklyUsedPercent: number | null | undefined,
  monthlyUsedPercent: number | null | undefined,
  t: TFunc,
): string {
  const rule = (usedPercent: number | null | undefined) => {
    const remaining = autoPauseRemainingThreshold(usedPercent);
    return remaining === null ? t('auto_pause.rule_off') : t('auto_pause.rule_below', { value: remaining });
  };
  return t('auto_pause.rules_summary', {
    fiveHour: rule(fiveHourUsedPercent),
    weekly: rule(weeklyUsedPercent),
    monthly: rule(monthlyUsedPercent),
  });
}

export function describeAutoPause(pause: QuotaAutoPause, nowMS: number, t: TFunc): string {
  const windowLabel = pause.reason_window === 'monthly'
    ? t('quota.window_monthly')
    : pause.reason_window === 'weekly'
      ? t('quota.window_weekly')
      : t('quota.window_five_hour');
  const remaining = Math.max(0, Math.round((AUTO_PAUSE_MAX_PERCENT - pause.used_percent) * 10) / 10);
  return t('auto_pause.reason_detail', {
    window: windowLabel,
    remaining,
    threshold: AUTO_PAUSE_MAX_PERCENT - pause.threshold_percent,
    when: formatTimeWithCountdown(pause.recover_at_ms, nowMS, t),
  });
}
