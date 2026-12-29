/**
 * Deployment-wide scheduled update check intervals and opt-in automatic update toggles
 * for OMC/CPA releases and the plugin store, stored as the `omc_update_check` preference
 * (`internal/release/policy.go` owns the bounds; the server refuses any document outside them).
 */
export interface UpdateCheckSettings {
  /** Check OMC and CPA releases at this interval in minutes; 0 turns scheduled checks off. */
  interval_minutes: number;
  /** Check installed plugins against the plugin store at this interval in minutes; 0 turns scheduled checks off. */
  plugin_interval_minutes: number;
  /** Automatically apply verified OMC updates discovered by scheduled sweeps. */
  auto_update_omc: boolean;
  /** Automatically apply CPA updates discovered by scheduled sweeps. */
  auto_update_cpa: boolean;
}

export const UPDATE_CHECK_PREFERENCE = 'omc_update_check';

/** Mirrors `DefaultUpdateCheckSettings`: hourly checks for both products and plugins, auto-updates off. */
export const DEFAULT_UPDATE_CHECK: UpdateCheckSettings = {
  interval_minutes: 60,
  plugin_interval_minutes: 60,
  auto_update_omc: false,
  auto_update_cpa: false,
};

export const UPDATE_CHECK_MIN_MINUTES = 15;
export const UPDATE_CHECK_MAX_MINUTES = 24 * 60;

/**
 * The intervals the settings page offers, ascending; 0 disables scheduled sweeps while
 * keeping manual checks available. Any valid stored value outside these presets stays selectable.
 */
export const UPDATE_CHECK_INTERVALS = [0, 15, 30, 60, 120, 180, 360, 720, 1440] as const;

export function isUpdateCheckInterval(minutes: unknown): minutes is number {
  return typeof minutes === 'number'
    && Number.isInteger(minutes)
    && (minutes === 0 || (minutes >= UPDATE_CHECK_MIN_MINUTES && minutes <= UPDATE_CHECK_MAX_MINUTES));
}

/** Read the stored update-check schedule, mirroring legacy single-field documents onto plugins. */
export function parseUpdateCheck(raw: unknown): UpdateCheckSettings | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const record = raw as Record<string, unknown>;
  const intervalMinutes = record.interval_minutes;
  if (!isUpdateCheckInterval(intervalMinutes)) return undefined;

  let pluginMinutes: number;
  if (!('plugin_interval_minutes' in record) || record.plugin_interval_minutes === undefined) {
    pluginMinutes = intervalMinutes;
  } else if (record.plugin_interval_minutes === null) {
    pluginMinutes = DEFAULT_UPDATE_CHECK.plugin_interval_minutes;
  } else if (isUpdateCheckInterval(record.plugin_interval_minutes)) {
    pluginMinutes = record.plugin_interval_minutes;
  } else {
    return undefined;
  }

  const autoUpdateOmc = typeof record.auto_update_omc === 'boolean' ? record.auto_update_omc : false;
  const autoUpdateCpa = typeof record.auto_update_cpa === 'boolean' ? record.auto_update_cpa : false;

  return {
    interval_minutes: intervalMinutes,
    plugin_interval_minutes: pluginMinutes,
    auto_update_omc: autoUpdateOmc,
    auto_update_cpa: autoUpdateCpa,
  };
}
