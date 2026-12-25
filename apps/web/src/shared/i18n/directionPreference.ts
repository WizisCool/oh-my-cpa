import { isLang, type Lang, type LanguageOption } from './language';

export type InterfaceDirection = LanguageOption['dir'];
export type DirectionPreferences = Partial<Record<Lang, InterfaceDirection>>;
export const DIRECTION_STORAGE_KEY = 'omc-directions';

/** Ignore stale language ids and malformed entries without losing other languages' choices. */
export function parseDirectionPreferences(raw: unknown): DirectionPreferences {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {};
  const preferences: DirectionPreferences = {};
  for (const [lang, direction] of Object.entries(raw)) {
    if (isLang(lang) && (direction === 'ltr' || direction === 'rtl')) preferences[lang] = direction;
  }
  return preferences;
}

/** Like the language choice, direction is browser-owned and available before authentication. */
export function readDirectionPreferences(): DirectionPreferences {
  try {
    return parseDirectionPreferences(JSON.parse(window.localStorage.getItem(DIRECTION_STORAGE_KEY) ?? 'null'));
  } catch {
    return {};
  }
}

export function storeDirectionPreferences(preferences: DirectionPreferences): void {
  try {
    if (Object.keys(preferences).length === 0) window.localStorage.removeItem(DIRECTION_STORAGE_KEY);
    else window.localStorage.setItem(DIRECTION_STORAGE_KEY, JSON.stringify(preferences));
  } catch {
    // The current session still follows the reader's choice when storage is unavailable.
  }
}
