import React from 'react';
import { useQuery } from '@tanstack/react-query';

import { api } from '../api/client';
import { applyFonts, readDeviceFonts, setDeviceFont, subscribeDeviceFonts } from '../theme/fontLibrary';
import { canListAllFonts, commonLocalFonts, isFontListAllowed, listAllFonts, type LocalFont } from '../theme/localFonts';
import {
  DEFAULT_FONT_ROLES,
  FONT_PREFERENCE_KEY,
  FONT_ROLES,
  FONTS_QUERY_KEY,
  libraryIdOf,
  parseFontRoles,
  serializeFontRoles,
  withDeviceFonts,
  type DeviceFonts,
  type FontRole,
  type FontRoles,
} from '../types/fonts';
import { usePreference } from './usePreference';

const parseStoredRoles = (raw: unknown) => parseFontRoles(raw);

/** The deployment's font library. */
export function useFontLibrary(isEnabled = true) {
  return useQuery({
    queryKey: FONTS_QUERY_KEY,
    queryFn: api.getFonts,
    enabled: isEnabled,
    staleTime: 60_000,
    meta: { silent: true },
  });
}

/** The shared choice of the two roles, stored as the `omc_fonts` preference. */
export function useFontRoles() {
  const preference = usePreference<FontRoles>(FONT_PREFERENCE_KEY, DEFAULT_FONT_ROLES, parseStoredRoles);
  const { value, set } = preference;
  const setRole = React.useCallback((role: FontRole, ref: string) => set(serializeFontRoles({ ...value, [role]: ref }) as FontRoles), [set, value]);
  return { ...preference, setRole };
}

const NO_DEVICE_FONTS: DeviceFonts = Object.freeze({});
const noDeviceFonts = () => NO_DEVICE_FONTS;

/** This device's own families, which only this browser keeps; see `types/fonts.ts`. */
export function useDeviceFonts() {
  const device = React.useSyncExternalStore(subscribeDeviceFonts, readDeviceFonts, noDeviceFonts);
  return { device, setDeviceFont };
}

/**
 * Keeps the document painted in the chosen faces. The library is read only when a painted
 * role uses one of its families: a console on the built-in typefaces makes no extra request.
 */
export function useConsoleFonts(): void {
  // `loaded`, not `ready`: before sign-in the preference read fails, and painting the
  // defaults then would undo the first frame's stored choice on the sign-in screen.
  const { value: roles, loaded: ready } = useFontRoles();
  const { device } = useDeviceFonts();
  const painted = withDeviceFonts(roles, device);
  const usesLibrary = FONT_ROLES.some((role) => libraryIdOf(painted[role]) !== undefined);
  const library = useFontLibrary(ready && usesLibrary);
  React.useEffect(() => {
    if (!ready) return;
    if (!usesLibrary) {
      applyFonts(roles, [], device);
      return;
    }
    if (library.data) applyFonts(roles, library.data, device);
  }, [ready, roles, device, usesLibrary, library.data]);
}

/**
 * The families on the reader's device the pickers offer: the common ones this browser can
 * draw, or every family once the reader has allowed the browser to list them.
 */
export function useLocalFonts() {
  const common = React.useMemo(() => commonLocalFonts(), []);
  const [all, setAll] = React.useState<LocalFont[]>();
  const [isListing, setIsListing] = React.useState(false);
  const isListable = React.useMemo(() => canListAllFonts(), []);

  React.useEffect(() => {
    if (!isListable) return;
    let isLive = true;
    void isFontListAllowed()
      .then((isAllowed) => (isAllowed ? listAllFonts() : undefined))
      .then((fonts) => { if (isLive && fonts) setAll(fonts); })
      .catch(() => undefined);
    return () => { isLive = false; };
  }, [isListable]);

  /** Resolves to whether the browser gave the list. */
  const listAll = React.useCallback(async () => {
    setIsListing(true);
    try {
      setAll(await listAllFonts());
      return true;
    } catch {
      return false;
    } finally {
      setIsListing(false);
    }
  }, []);

  return { fonts: all ?? common, isComplete: all !== undefined, isListable, isListing, listAll };
}
