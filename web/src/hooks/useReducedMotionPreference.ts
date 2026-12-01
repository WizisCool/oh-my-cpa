import React from 'react';
import { usePreference, type Preference } from './usePreference';
import {
  DEFAULT_REDUCED_MOTION,
  parseReducedMotion,
  REDUCED_MOTION_PREFERENCE_KEY,
  setReducedMotionPreference,
  useMotionPreference,
  type ReducedMotionPreference,
} from '../utils/motionPreference';

export function useReducedMotionPreference(): Preference<ReducedMotionPreference> {
  return usePreference(REDUCED_MOTION_PREFERENCE_KEY, DEFAULT_REDUCED_MOTION, parseReducedMotion);
}

/** Apply optimistic writes and rollbacks before paint, including to portals outside the app root. */
export const MotionPreferenceSync: React.FC = () => {
  const { value } = useReducedMotionPreference();
  React.useLayoutEffect(() => { setReducedMotionPreference(value); }, [value]);
  React.useLayoutEffect(() => () => { setReducedMotionPreference(DEFAULT_REDUCED_MOTION); }, []);
  return null;
};

/** Keep the provider mounted so changing motion preserves page state and portalled control lifecycles. */
export const MotionProvider: React.FC<React.PropsWithChildren> = ({ children }) => {
  // Keep data-reduced-motion synchronized with the system media query before sign-in without hitting /api/v1/preferences.
  useMotionPreference();
  return React.createElement(React.Fragment, null, children);
};
