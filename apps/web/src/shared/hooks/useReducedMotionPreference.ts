import React from 'react';
import { usePreference, type Preference } from './usePreference';
import {
  DEFAULT_ICON_MOTION,
  DEFAULT_REDUCED_MOTION,
  ICON_MOTION_PREFERENCE_KEY,
  parseIconMotion,
  parseReducedMotion,
  REDUCED_MOTION_PREFERENCE_KEY,
  setIconMotionPreference,
  setReducedMotionPreference,
  useMotionPreference,
  type ReducedMotionPreference,
} from '../utils/motionPreference';

export function useReducedMotionPreference(): Preference<ReducedMotionPreference> {
  return usePreference(REDUCED_MOTION_PREFERENCE_KEY, DEFAULT_REDUCED_MOTION, parseReducedMotion);
}

export function useIconMotionPreference(): Preference<boolean> {
  return usePreference(ICON_MOTION_PREFERENCE_KEY, DEFAULT_ICON_MOTION, parseIconMotion);
}

/** Apply optimistic writes and rollbacks before paint, including to portals outside the app root. */
export const MotionPreferenceSync: React.FC = () => {
  const { value } = useReducedMotionPreference();
  const iconMotion = useIconMotionPreference();
  React.useLayoutEffect(() => { setReducedMotionPreference(value); }, [value]);
  React.useLayoutEffect(() => { setIconMotionPreference(iconMotion.value); }, [iconMotion.value]);
  React.useLayoutEffect(() => () => {
    setReducedMotionPreference(DEFAULT_REDUCED_MOTION);
    setIconMotionPreference(DEFAULT_ICON_MOTION);
  }, []);
  return null;
};

/** Keep the provider mounted so changing motion preserves page state and portalled control lifecycles. */
export const MotionProvider: React.FC<React.PropsWithChildren> = ({ children }) => {
  // Keep data-reduced-motion synchronized with the system media query before sign-in without hitting /api/v1/preferences.
  useMotionPreference();
  return React.createElement(React.Fragment, null, children);
};
