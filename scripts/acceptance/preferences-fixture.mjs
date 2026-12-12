import contract from './contracts/preferences.json' with { type: 'json' };

export const PREFERENCE_CONTRACT = contract;

/** One store per context; the shared wire corpus is independently checked by Go. */
export function createPreferenceFixture({ serverTimezone = PREFERENCE_CONTRACT.server_timezone, authenticated = true } = {}) {
  const preferences = Object.create(null);
  const knownKeys = new Set(PREFERENCE_CONTRACT.known_keys);
  return (url, method, body) => {
    if (!authenticated) return { status: 401, headers: { 'Content-Type': 'application/json; charset=utf-8' }, json: { error: 'authentication required' } };
    const headers = { 'Cache-Control': 'no-store', 'Content-Type': 'application/json; charset=utf-8' };
    const respond = (status, json) => ({ status, headers, json });
    if (method === 'GET' && url.pathname.endsWith('/preferences')) {
      const timezone = preferences.omc_timezone ?? '';
      return respond(200, { preferences: structuredClone({ ...preferences }), time_zone: {
        timezone, server_timezone: serverTimezone, effective_timezone: timezone || serverTimezone,
      } });
    }
    if (method !== 'PUT' || !url.pathname.includes('/preferences/')) throw new Error(`Unsupported preference fixture route: ${method} ${url.pathname}`);
    const key = decodeURIComponent(url.pathname.split('/').pop());
    if (!knownKeys.has(key)) return respond(400, { error: 'unsupported preference key' });
    let value;
    try { value = JSON.parse(body); }
    catch { return respond(400, { error: 'preference value must be a JSON document' }); }
    if (key === 'omc_timezone') {
      if (typeof value !== 'string') return respond(400, { error: 'invalid_timezone' });
      if (value !== '') {
        try { new Intl.DateTimeFormat('en', { timeZone: value }); }
        catch { return respond(400, { error: 'invalid_timezone' }); }
      }
    }
    if (key === 'omc_quota_auto_refresh' && !isQuotaAutoRefreshDocument(value)) return respond(400, { error: 'invalid_quota_auto_refresh' });
    if (key === 'omc_quota_auto_pause' && !isQuotaAutoPauseDocument(value)) return respond(400, { error: 'invalid_quota_auto_pause' });
    if (key === 'omc_quota_priority_boost' && !isQuotaPriorityBoostDocument(value)) return respond(400, { error: 'invalid_quota_priority_boost' });
    if (key === 'omc_update_check' && !isUpdateCheckDocument(value)) return respond(400, { error: 'invalid_update_check' });
    if (key === 'omc_exchange_rate_refresh' && !isExchangeRateRefreshDocument(value)) return respond(400, { error: 'invalid_exchange_rate_refresh' });
    if (key === 'omc_plugin_source_enabled' && typeof value !== 'boolean') return respond(400, { error: 'the plugin source preference must be true or false' });
    if (key === 'omc_sidebar_collapsed' && typeof value !== 'boolean') return respond(400, { error: 'the sidebar collapsed preference must be true or false' });
    if (key === 'omc_sidebar_width' && typeof value !== 'number') return respond(400, { error: 'the sidebar width preference must be a number' });
    // Credential/custom-icon reference validation remains in Go and each relevant
    // scenario. This fixture models the JSON/timezone preference wire boundary,
    // not a second repository or an assertion that every valid JSON is admissible.
    preferences[key] = value;
    return respond(200, { key, value: structuredClone(value) });
  };
}

/** The server's strict shape for the automatic quota refresh policy (`quota.ParseAutoRefreshSettings`). */
function isQuotaAutoRefreshDocument(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const keys = Object.keys(value).sort();
  if (keys.length !== 2 || keys[0] !== 'interval_minutes' || keys[1] !== 'refresh_on_reset') return false;
  const minutes = value.interval_minutes;
  return Number.isInteger(minutes) && (minutes === 0 || (minutes >= 5 && minutes <= 1440)) && typeof value.refresh_on_reset === 'boolean';
}

/** The server's strict shape for the proactive quota auto-pause policy (`quota.ParseAutoPauseSettings`). */
function isQuotaAutoPauseDocument(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const allowedKeys = new Set(['five_hour_max_used_percent', 'weekly_max_used_percent', 'overrides']);
  for (const key of Object.keys(value)) {
    if (!allowedKeys.has(key)) return false;
  }
  const validPct = (pct) => pct === undefined || pct === null || (Number.isInteger(pct) && pct >= 1 && pct <= 100);
  if (!validPct(value.five_hour_max_used_percent) || !validPct(value.weekly_max_used_percent)) return false;
  if (value.overrides !== undefined && value.overrides !== null) {
    if (typeof value.overrides !== 'object' || Array.isArray(value.overrides)) return false;
    for (const [k, ov] of Object.entries(value.overrides)) {
      if (!k.trim() || !ov || typeof ov !== 'object' || Array.isArray(ov)) return false;
      for (const ovKey of Object.keys(ov)) {
        if (ovKey !== 'mode' && ovKey !== 'five_hour_max_used_percent' && ovKey !== 'weekly_max_used_percent') return false;
      }
      if (ov.mode !== 'inherit' && ov.mode !== 'custom' && ov.mode !== 'off') return false;
      if (!validPct(ov.five_hour_max_used_percent) || !validPct(ov.weekly_max_used_percent)) return false;
    }
  }
  return true;
}

/** The server's strict shape for the weekly-expiry priority boost policy (`quota.ParsePriorityBoostSettings`). */
function isQuotaPriorityBoostDocument(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const allowedKeys = new Set(['enabled', 'window_hours', 'priority_delta']);
  for (const key of Object.keys(value)) {
    if (!allowedKeys.has(key)) return false;
  }
  if (value.enabled !== undefined && value.enabled !== null && typeof value.enabled !== 'boolean') return false;
  if (value.window_hours !== undefined && value.window_hours !== null) {
    if (!Number.isInteger(value.window_hours) || value.window_hours < 1 || value.window_hours > 72) return false;
  }
  if (value.priority_delta !== undefined && value.priority_delta !== null) {
    if (!Number.isInteger(value.priority_delta) || value.priority_delta < 1 || value.priority_delta > 1000) return false;
  }
  return true;
}

/** The server's strict shape for the scheduled update check (`release.ParseUpdateCheckSettings`). */
function isUpdateCheckDocument(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const keys = Object.keys(value).sort();
  const isValidMinutes = (minutes) => Number.isInteger(minutes) && (minutes === 0 || (minutes >= 15 && minutes <= 1440));
  if (keys.length === 1 && keys[0] === 'interval_minutes') {
    return isValidMinutes(value.interval_minutes);
  }
  if (keys.length === 2 && keys[0] === 'interval_minutes' && keys[1] === 'plugin_interval_minutes') {
    return isValidMinutes(value.interval_minutes) && isValidMinutes(value.plugin_interval_minutes);
  }
  return false;
}

/** The server's strict shape for the scheduled exchange-rate refresh (`exchangerate.ParseRefreshSettings`). */
function isExchangeRateRefreshDocument(value) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const keys = Object.keys(value);
  if (keys.length !== 1 || keys[0] !== 'interval_hours') return false;
  const hours = value.interval_hours;
  return Number.isInteger(hours) && (hours === 0 || (hours >= 1 && hours <= 168));
}
