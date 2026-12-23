/**
 * The call points most recently chosen in this browser, newest first.
 *
 * Only call points are kept - never a key, a fingerprint or anything else about the target - so
 * the list is safe in `localStorage`, and it is shared by every workspace's model picker and the
 * Playground's re-run menu.
 */
export const RECENT_MODELS_STORAGE_KEY = 'omc.workspace.recent_models';
export const RECENT_MODELS_LIMIT = 3;

function storage(): Storage | undefined {
  try {
    return typeof window === 'undefined' ? undefined : window.localStorage;
  } catch {
    return undefined;
  }
}

/** Reads a stored list defensively: anything that is not a short list of names reads as empty. */
export function parseRecentModels(raw: string | null | undefined): string[] {
  if (!raw) return [];
  try {
    const value: unknown = JSON.parse(raw);
    if (!Array.isArray(value)) return [];
    const names = value.filter((item): item is string => typeof item === 'string' && item.trim() !== '' && item.length <= 256);
    return [...new Set(names)].slice(0, RECENT_MODELS_LIMIT);
  } catch {
    return [];
  }
}

/** The list after choosing `callPoint`: it moves to the front, and the oldest falls off. */
export function withRecentModel(recent: readonly string[], callPoint: string): string[] {
  const name = callPoint.trim();
  if (!name) return [...recent];
  return [name, ...recent.filter(item => item !== name)].slice(0, RECENT_MODELS_LIMIT);
}

export function readRecentModels(): string[] {
  return parseRecentModels(storage()?.getItem(RECENT_MODELS_STORAGE_KEY));
}

export function rememberRecentModel(callPoint: string): string[] {
  const next = withRecentModel(readRecentModels(), callPoint);
  try {
    storage()?.setItem(RECENT_MODELS_STORAGE_KEY, JSON.stringify(next));
  } catch {
    // A full or blocked storage only costs the shortcut.
  }
  return next;
}
