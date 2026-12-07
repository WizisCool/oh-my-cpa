import { useSyncExternalStore } from 'react';
import { registerTestResetter } from './testReset';

/** One console-wide policy for CSS, library animations and imperative gestures. */
export type ReducedMotionPreference = 'on' | 'system' | 'off';

export const REDUCED_MOTION_PREFERENCES: readonly ReducedMotionPreference[] = ['on', 'system', 'off'];
export const REDUCED_MOTION_PREFERENCE_KEY = 'omc_reduced_motion';
export const DEFAULT_REDUCED_MOTION: ReducedMotionPreference = 'system';
export const REDUCED_MOTION_QUERY = '(prefers-reduced-motion: reduce)';

export const ICON_MOTION_PREFERENCE_KEY = 'omc_icon_motion';
export const DEFAULT_ICON_MOTION = true;

export function parseReducedMotion(raw: unknown): ReducedMotionPreference | undefined {
  return REDUCED_MOTION_PREFERENCES.includes(raw as ReducedMotionPreference) ? raw as ReducedMotionPreference : undefined;
}

export function parseIconMotion(raw: unknown): boolean | undefined {
  return typeof raw === 'boolean' ? raw : undefined;
}

let preference: ReducedMotionPreference = DEFAULT_REDUCED_MOTION;
let iconMotionPreference: boolean = DEFAULT_ICON_MOTION;
const LISTENERS = new Set<() => void>();
let systemQuery: MediaQueryList | undefined;

registerTestResetter(() => {
  preference = DEFAULT_REDUCED_MOTION;
  iconMotionPreference = DEFAULT_ICON_MOTION;
  systemQuery?.removeEventListener('change', publishMotionPreference);
  systemQuery = undefined;
  LISTENERS.clear();
});

/** Imperative consumers read the same live decision as usePrefersReducedMotion. */
export function isMotionReduced(): boolean {
  if (preference !== 'system') return preference === 'on';
  return typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    && (systemQuery ?? window.matchMedia(REDUCED_MOTION_QUERY)).matches;
}

/** Icon hover motion follows the operator's toggle and always yields to reduced motion. */
export function isIconMotionEnabled(): boolean {
  return iconMotionPreference && !isMotionReduced();
}

function publishMotionPreference(): void {
  if (typeof document !== 'undefined') document.documentElement.dataset.reducedMotion = String(isMotionReduced());
  for (const listener of LISTENERS) listener();
}

export function setReducedMotionPreference(next: ReducedMotionPreference): void {
  preference = next;
  publishMotionPreference();
}

export function setIconMotionPreference(next: boolean): void {
  iconMotionPreference = next;
  publishMotionPreference();
}

/** The system listener is shared, including by charts mounted after the policy was chosen. */
export function subscribeMotionPreference(listener: () => void): () => void {
  const isFirstSubscriber = LISTENERS.size === 0;
  if (isFirstSubscriber) {
    systemQuery = typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia(REDUCED_MOTION_QUERY) : undefined;
    systemQuery?.addEventListener('change', publishMotionPreference);
  }
  LISTENERS.add(listener);
  if (isFirstSubscriber) publishMotionPreference();
  return () => {
    LISTENERS.delete(listener);
    if (LISTENERS.size === 0) {
      systemQuery?.removeEventListener('change', publishMotionPreference);
      systemQuery = undefined;
    }
  };
}

export function useMotionPreference(): { isReducedMotion: boolean } {
  const isReducedMotion = useSyncExternalStore(subscribeMotionPreference, isMotionReduced, () => false);
  return { isReducedMotion };
}

export function useIconMotionEnabled(): boolean {
  return useSyncExternalStore(subscribeMotionPreference, isIconMotionEnabled, () => DEFAULT_ICON_MOTION);
}
