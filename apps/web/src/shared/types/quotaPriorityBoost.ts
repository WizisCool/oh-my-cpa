export const QUOTA_PRIORITY_BOOST_PREFERENCE = 'omc_quota_priority_boost';

export const PRIORITY_BOOST_DEFAULT_WINDOW_HOURS = 24;
export const PRIORITY_BOOST_MIN_WINDOW_HOURS = 1;
export const PRIORITY_BOOST_MAX_WINDOW_HOURS = 72;

export const PRIORITY_BOOST_DEFAULT_DELTA = 10;
export const PRIORITY_BOOST_MIN_DELTA = 1;
export const PRIORITY_BOOST_MAX_DELTA = 1000;

export interface QuotaPriorityBoostSettings {
  enabled: boolean;
  window_hours: number;
  priority_delta: number;
}

export const DEFAULT_QUOTA_PRIORITY_BOOST: QuotaPriorityBoostSettings = {
  enabled: false,
  window_hours: PRIORITY_BOOST_DEFAULT_WINDOW_HOURS,
  priority_delta: PRIORITY_BOOST_DEFAULT_DELTA,
};

export function isValidPriorityBoostWindowHours(value: unknown): value is number {
  return typeof value === 'number'
    && Number.isInteger(value)
    && value >= PRIORITY_BOOST_MIN_WINDOW_HOURS
    && value <= PRIORITY_BOOST_MAX_WINDOW_HOURS;
}

export function isValidPriorityBoostDelta(value: unknown): value is number {
  return typeof value === 'number'
    && Number.isInteger(value)
    && value >= PRIORITY_BOOST_MIN_DELTA
    && value <= PRIORITY_BOOST_MAX_DELTA;
}

export function parseQuotaPriorityBoost(raw: unknown): QuotaPriorityBoostSettings | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const obj = raw as Record<string, unknown>;
  const enabled = obj.enabled === undefined ? false : obj.enabled;
  if (typeof enabled !== 'boolean') return undefined;
  const windowHours = obj.window_hours === undefined ? PRIORITY_BOOST_DEFAULT_WINDOW_HOURS : obj.window_hours;
  if (!isValidPriorityBoostWindowHours(windowHours)) return undefined;
  const priorityDelta = obj.priority_delta === undefined ? PRIORITY_BOOST_DEFAULT_DELTA : obj.priority_delta;
  if (!isValidPriorityBoostDelta(priorityDelta)) return undefined;
  return {
    enabled,
    window_hours: windowHours,
    priority_delta: priorityDelta,
  };
}

export function priorityBoostSettingsEqual(
  left: QuotaPriorityBoostSettings,
  right: QuotaPriorityBoostSettings,
): boolean {
  return left.enabled === right.enabled
    && left.window_hours === right.window_hours
    && left.priority_delta === right.priority_delta;
}
