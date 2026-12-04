/**
 * Applies the chosen typefaces to the document.
 *
 * The two roles are custom properties on the root element - `--font-ui` and
 * `--font-mono` - which the stylesheet reads, so a change repaints the whole console
 * without any component knowing fonts can change. The platform stacks they fall back to
 * are chosen by `data-font-platform` on the same element. A library family is declared
 * with `FontFace` objects whose files are this origin's face endpoint, each with the
 * `unicode-range` it was stored with: a browser downloads only the slices a page
 * actually draws.
 *
 * The shared choice is also kept in localStorage, the way the theme is, so the first
 * frame of the next visit - and the sign-in screen, which has no session to read the
 * preference with - is painted in the chosen face rather than switching after a request.
 * A family installed on this device is this browser's own choice and is kept under its own
 * key, never sent to the server; it is laid over the shared choice whenever the roles are
 * painted.
 */
import { getAppConfig } from '../types/config';
import {
  DEFAULT_FONT_ROLES,
  FONT_PLATFORM_ATTRIBUTE,
  FONT_ROLES,
  cssWeight,
  fontPlatformOf,
  fontStackFor,
  libraryFamilyName,
  libraryIdOf,
  parseDeviceFonts,
  parseFontRoles,
  withDeviceFonts,
  type DeviceFonts,
  type FontRole,
  type FontRoles,
  type InstalledFont,
} from '../types/fonts';

const STORAGE_KEY = 'omc-fonts';
const DEVICE_STORAGE_KEY = 'omc-device-fonts';

const ROLE_PROPERTIES = { ui: '--font-ui', mono: '--font-mono' } as const;

interface StoredFonts {
  roles: FontRoles;
  /** Only the library families the roles use, with their face declarations. */
  fonts: InstalledFont[];
}

function storage(): Storage | undefined {
  try {
    return typeof window === 'undefined' ? undefined : window.localStorage;
  } catch {
    return undefined;
  }
}

export function fontFaceURL(fontId: string, faceId: string): string {
  return `${getAppConfig().apiBaseUrl}/fonts/${encodeURIComponent(fontId)}/faces/${encodeURIComponent(faceId)}`;
}

const registered = new Map<string, FontFace[]>();

/**
 * Declares a library family's faces. Nothing is downloaded here: a face is fetched when
 * text that falls in its range is drawn in its family.
 */
export function registerLibraryFont(font: InstalledFont, fonts: FontFaceSet = document.fonts): void {
  if (registered.has(font.id) || typeof FontFace === 'undefined') return;
  const faces = font.faces.map((face) => new FontFace(
    libraryFamilyName(font.id),
    `url("${fontFaceURL(font.id, face.id)}") format("${face.format}")`,
    {
      weight: cssWeight(face),
      style: face.style,
      display: 'swap',
      ...(face.unicode_range ? { unicodeRange: face.unicode_range } : {}),
    },
  ));
  faces.forEach((face) => fonts.add(face));
  registered.set(font.id, faces);
}

/** Withdraws a deleted family, so no later text asks for files that no longer exist. */
export function forgetLibraryFont(id: string, fonts: FontFaceSet = document.fonts): void {
  registered.get(id)?.forEach((face) => fonts.delete(face));
  registered.delete(id);
}

/**
 * Points both roles at their resolved stacks: the shared `roles` with this device's own
 * families laid over them. `fonts` is the library as last read; when it is unknown (the
 * first frame), a library reference is trusted, and corrected once the library arrives.
 */
export function applyFonts(roles: FontRoles, fonts: readonly InstalledFont[] | undefined, device: DeviceFonts = readDeviceFonts(), root: HTMLElement = document.documentElement): void {
  const used: InstalledFont[] = [];
  const painted = withDeviceFonts(roles, device);
  for (const role of FONT_ROLES) {
    const libraryId = libraryIdOf(painted[role]);
    const font = libraryId ? fonts?.find((candidate) => candidate.id === libraryId) : undefined;
    if (font) {
      registerLibraryFont(font);
      if (!used.includes(font)) used.push(font);
    }
    root.style.setProperty(ROLE_PROPERTIES[role], fontStackFor(painted[role], role, fonts));
  }
  if (fonts) writeStoredFonts({ roles, fonts: used });
}

function writeStoredFonts(value: StoredFonts): void {
  try {
    const isDefault = FONT_ROLES.every((role) => value.roles[role] === DEFAULT_FONT_ROLES[role]);
    if (isDefault) storage()?.removeItem(STORAGE_KEY);
    else storage()?.setItem(STORAGE_KEY, JSON.stringify(value));
  } catch {
    // A browser that cannot store this still paints the right face once the preference loads.
  }
}

function isStoredFont(value: unknown): value is InstalledFont {
  if (!value || typeof value !== 'object') return false;
  const font = value as Partial<InstalledFont>;
  return typeof font.id === 'string' && /^[0-9a-f]{32}$/.test(font.id) && Array.isArray(font.faces)
    && font.faces.every((face) => face && typeof face.id === 'string' && /^[0-9a-f]{32}$/.test(face.id)
      && Number.isInteger(face.weight_min) && Number.isInteger(face.weight_max)
      && (face.style === 'normal' || face.style === 'italic')
      && ['woff2', 'woff', 'truetype', 'opentype'].includes(face.format)
      && (face.unicode_range === undefined || /^[Uu+0-9A-Fa-f?,\- ]*$/.test(face.unicode_range)));
}

/** Paints the platform's stacks and the stored choice before the console renders; see the module comment. */
export function applyStoredFonts(): void {
  document.documentElement.setAttribute(FONT_PLATFORM_ATTRIBUTE, fontPlatformOf(navigator));
  const device = readDeviceFonts();
  let raw: string | null | undefined;
  try {
    raw = storage()?.getItem(STORAGE_KEY);
  } catch {
    raw = undefined;
  }
  if (!raw) {
    paintRoles(withDeviceFonts(DEFAULT_FONT_ROLES, device));
    return;
  }
  try {
    const parsed = JSON.parse(raw) as Partial<StoredFonts>;
    const roles = parseFontRoles(parsed.roles) ?? DEFAULT_FONT_ROLES;
    const fonts = Array.isArray(parsed.fonts) ? parsed.fonts.filter(isStoredFont) : [];
    for (const font of fonts) registerLibraryFont(font);
    // The stored library is partial by construction, so the stacks are resolved without
    // it: a role is trusted here and corrected once the deployment's library is read.
    paintRoles(withDeviceFonts(roles, device));
  } catch {
    storage()?.removeItem(STORAGE_KEY);
    paintRoles(withDeviceFonts(DEFAULT_FONT_ROLES, device));
  }
}

function paintRoles(roles: FontRoles): void {
  for (const role of FONT_ROLES) {
    document.documentElement.style.setProperty(ROLE_PROPERTIES[role], fontStackFor(roles[role], role, undefined));
  }
}

const deviceListeners = new Set<() => void>();
let deviceSnapshot: { raw: string | null; value: DeviceFonts } | undefined;

/** This device's own families, as the browser keeps them. */
export function readDeviceFonts(): DeviceFonts {
  let raw: string | null = null;
  try {
    raw = storage()?.getItem(DEVICE_STORAGE_KEY) ?? null;
  } catch {
    raw = null;
  }
  // The same object while the stored text is unchanged, so a subscriber renders only on a change.
  if (deviceSnapshot?.raw === raw) return deviceSnapshot.value;
  let value: DeviceFonts = {};
  try {
    value = raw ? parseDeviceFonts(JSON.parse(raw)) : {};
  } catch {
    value = {};
  }
  deviceSnapshot = { raw, value };
  return value;
}

/** Sets or clears (`undefined`) this device's own family for a role. */
export function setDeviceFont(role: FontRole, family: string | undefined): void {
  const next: DeviceFonts = { ...readDeviceFonts() };
  if (family === undefined) delete next[role];
  else next[role] = family;
  try {
    if (Object.keys(next).length) storage()?.setItem(DEVICE_STORAGE_KEY, JSON.stringify(next));
    else storage()?.removeItem(DEVICE_STORAGE_KEY);
  } catch {
    // A browser that cannot store this keeps the shared choice.
  }
  deviceListeners.forEach((listener) => listener());
}

/** For `useSyncExternalStore`: changes made here, and in this browser's other tabs. */
export function subscribeDeviceFonts(listener: () => void): () => void {
  const onStorage = (event: StorageEvent) => {
    if (event.key === DEVICE_STORAGE_KEY || event.key === null) listener();
  };
  deviceListeners.add(listener);
  window.addEventListener('storage', onStorage);
  return () => {
    deviceListeners.delete(listener);
    window.removeEventListener('storage', onStorage);
  };
}

/**
 * The stack a role currently paints, with the platform stack it ends in spelled out, for
 * surfaces that cannot use the cascade: canvas, Monaco, and documents drawn outside the
 * page (an exported conversation, a receipt picture).
 */
export function currentFontStack(role: FontRole): string {
  const fallback = role === 'mono' ? 'monospace' : 'sans-serif';
  if (typeof document === 'undefined') return fallback;
  return getComputedStyle(document.documentElement).getPropertyValue(ROLE_PROPERTIES[role]).trim() || fallback;
}
