import type { MessageKey } from '../i18n/catalog';
/**
 * The console's typefaces: two roles, each a built-in typeface, a family from the
 * deployment's font library, or a family installed on the reader's own device.
 *
 * The first two are the shared choice, the `omc_fonts` preference every signed-in device
 * reads. A device family is not: another device may not have it, so it is kept by the
 * browser that chose it (`DeviceFonts`) and laid over the shared choice there alone.
 *
 * `ui` is the interface - labels, headings, prose and controls. `mono` is every data
 * value: numbers, measurements, timestamps, model ids, keys, identifiers and code. They
 * are separate because the reason to change one is rarely a reason to change the other.
 *
 * The built-ins are the platform's own fonts, so the console ships no typeface. Their
 * stacks live in the stylesheet as `--font-system-ui` and `--font-system-mono`, one pair
 * per platform family (`FontPlatform`): a stack that served both would let a Windows face
 * installed on a Mac by an office suite draw that Mac's Chinese. A chosen family is
 * followed by the role's platform stack, so a character the family lacks - or the whole
 * family, on a device that does not have it - is drawn by the platform's face.
 *
 * This module is pure, so the settings page, the first-frame bootstrap and the tests all
 * read the same rules.
 */

export type FontRole = 'ui' | 'mono';
export const FONT_ROLES: readonly FontRole[] = ['ui', 'mono'];

/**
 * `builtin:<id>` or `font:<library id>` in the shared choice; `local:<family>` only once a
 * device's own choice is laid over it (`withDeviceFonts`).
 */
export type FontRef = string;
export type FontRoles = Record<FontRole, FontRef>;

export const FONT_PREFERENCE_KEY = 'omc_fonts';
export const FONTS_QUERY_KEY = ['fonts'] as const;

export interface FontFaceInfo {
  id: string;
  weight_min: number;
  weight_max: number;
  style: 'normal' | 'italic';
  unicode_range?: string;
  format: 'woff2' | 'woff' | 'truetype' | 'opentype';
}

export interface InstalledFont {
  id: string;
  family: string;
  source: 'google' | 'upload';
  created_at_ms: number;
  byte_size: number;
  faces: FontFaceInfo[];
}

/**
 * The platform families whose default stacks differ. macOS and Linux share one: Apple's
 * system faces first, then whatever the distribution maps `system-ui` to.
 */
export type FontPlatform = 'windows' | 'other';
export const FONT_PLATFORM_ATTRIBUTE = 'data-font-platform';

interface NavigatorWithPlatform {
  userAgent: string;
  platform?: string;
  userAgentData?: { platform?: string };
}

export function fontPlatformOf(navigator: NavigatorWithPlatform): FontPlatform {
  const platform = navigator.userAgentData?.platform || navigator.platform || '';
  if (platform) return /^win/i.test(platform) ? 'windows' : 'other';
  return /\bWindows\b/.test(navigator.userAgent) ? 'windows' : 'other';
}

const SYSTEM_STACK_VARIABLES: Record<FontRole, string> = {
  ui: 'var(--font-system-ui)',
  mono: 'var(--font-system-mono)',
};

export type BuiltInFontId = 'system-sans' | 'system-mono' | 'system-serif';

export interface BuiltInFont {
  id: BuiltInFontId;
  nameKey: MessageKey;
  stack: string;
}

const SYSTEM_SERIF_STACK = 'ui-serif, "New York", "Iowan Old Style", Georgia, "Songti SC", "Noto Serif CJK SC", "Source Han Serif SC", SimSun, "Times New Roman", serif';

export const BUILT_IN_FONTS: readonly BuiltInFont[] = [
  { id: 'system-sans', nameKey: 'omc.font_system_sans', stack: SYSTEM_STACK_VARIABLES.ui },
  { id: 'system-mono', nameKey: 'omc.font_system_mono', stack: SYSTEM_STACK_VARIABLES.mono },
  { id: 'system-serif', nameKey: 'omc.font_system_serif', stack: SYSTEM_SERIF_STACK },
];

export const DEFAULT_FONT_ROLES: FontRoles = { ui: 'builtin:system-sans', mono: 'builtin:system-mono' };

/**
 * A family name as CSS can quote it. Font names in the wild are letters, digits, spaces
 * and a little punctuation; quotes, backslashes and anything structural are refused so a
 * name can be written into a stack verbatim.
 */
const LOCAL_FAMILY_FORM = /^[\p{L}\p{N}][\p{L}\p{N} ._&()+-]{0,63}$/u;
const SHARED_REF_FORM = /^(builtin:[a-z0-9-]{1,32}|font:[0-9a-f]{32})$/;

export function isLocalFamilyName(family: string): boolean {
  return LOCAL_FAMILY_FORM.test(family);
}

function isSharedRef(ref: string): boolean {
  if (!SHARED_REF_FORM.test(ref)) return false;
  const builtIn = ref.startsWith('builtin:') ? ref.slice(8) : undefined;
  return builtIn === undefined || BUILT_IN_FONTS.some((font) => font.id === builtIn);
}

/**
 * The shared choice with any unusable role left at its default, so one bad role never
 * costs the other. A built-in this console no longer has - the bundled Sarasa Mono SC that
 * migration 074 also clears on the server - reads as the default.
 */
export function parseFontRoles(raw: unknown): FontRoles | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const record = raw as Record<string, unknown>;
  const roles = { ...DEFAULT_FONT_ROLES };
  for (const role of FONT_ROLES) {
    const value = record[role];
    if (typeof value === 'string' && isSharedRef(value)) roles[role] = value;
  }
  return roles;
}

/** A device's own choice: a family installed on it, per role. */
export type DeviceFonts = Partial<Record<FontRole, string>>;

export function parseDeviceFonts(raw: unknown): DeviceFonts {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return {};
  const record = raw as Record<string, unknown>;
  const device: DeviceFonts = {};
  for (const role of FONT_ROLES) {
    const family = record[role];
    if (typeof family === 'string' && isLocalFamilyName(family)) device[role] = family;
  }
  return device;
}

/** The roles this device paints: its own family where it chose one, the shared choice elsewhere. */
export function withDeviceFonts(roles: FontRoles, device: DeviceFonts): FontRoles {
  const painted = { ...roles };
  for (const role of FONT_ROLES) {
    const family = device[role];
    if (family !== undefined) painted[role] = localRef(family);
  }
  return painted;
}

/** The stored form: a role at its default is left out, which is what the server's delete cascade also produces. */
export function serializeFontRoles(roles: FontRoles): Partial<FontRoles> {
  const stored: Partial<FontRoles> = {};
  for (const role of FONT_ROLES) {
    if (roles[role] !== DEFAULT_FONT_ROLES[role]) stored[role] = roles[role];
  }
  return stored;
}

export function builtInRef(id: BuiltInFontId): FontRef {
  return `builtin:${id}`;
}

export function libraryRef(id: string): FontRef {
  return `font:${id}`;
}

export function localRef(family: string): FontRef {
  return `local:${family}`;
}

export function libraryIdOf(ref: FontRef): string | undefined {
  return ref.startsWith('font:') ? ref.slice(5) : undefined;
}

export function localFamilyOf(ref: FontRef): string | undefined {
  return ref.startsWith('local:') ? ref.slice(6) : undefined;
}

/**
 * The name a library family is declared under. It is the library id rather than the
 * family's own name, so a copy of the same family installed on the reader's machine -
 * possibly another version, with other metrics - can never stand in for the stored one.
 */
export function libraryFamilyName(id: string): string {
  return `omc-font-${id}`;
}

/**
 * The CSS `font-family` value a role resolves to. A chosen family is followed by the
 * role's platform stack. A library reference that no longer resolves - a family deleted
 * on another device - falls back to the role's default outright.
 */
export function fontStackFor(ref: FontRef, role: FontRole, fonts: readonly InstalledFont[] | undefined): string {
  const fallback = SYSTEM_STACK_VARIABLES[role];
  const libraryId = libraryIdOf(ref);
  if (libraryId) {
    if (fonts && !fonts.some((font) => font.id === libraryId)) return fallback;
    return `"${libraryFamilyName(libraryId)}", ${fallback}`;
  }
  const local = localFamilyOf(ref);
  if (local !== undefined) return isLocalFamilyName(local) ? `"${local}", ${fallback}` : fallback;
  return BUILT_IN_FONTS.find((font) => builtInRef(font.id) === ref)?.stack ?? fallback;
}

/** Weight range as CSS writes it: `400`, or `100 900` for a variable face. */
export function cssWeight(face: Pick<FontFaceInfo, 'weight_min' | 'weight_max'>): string {
  return face.weight_min === face.weight_max ? String(face.weight_min) : `${face.weight_min} ${face.weight_max}`;
}

/** Accepted upload containers; the server decides by signature, this only filters the picker. */
export const FONT_UPLOAD_ACCEPT = '.woff2,.woff,.ttf,.otf,font/woff2,font/woff,font/ttf,font/otf';

export type FontCategory = 'sans' | 'serif' | 'mono' | 'handwriting';

/**
 * Families commonly installed on macOS, Windows and Linux desktops, and the developer and
 * CJK families operators most often add. A browser without the Local Font Access API can
 * only be asked whether a named family exists, so this is the list it is asked about; on
 * one that has the API, the reader can list every family instead.
 */
export const COMMON_LOCAL_FONTS: readonly { family: string; category: FontCategory; isCjk?: boolean }[] = [
  // Interface faces
  { family: 'SF Pro Text', category: 'sans' },
  { family: 'SF Pro Display', category: 'sans' },
  { family: 'Helvetica Neue', category: 'sans' },
  { family: 'Avenir Next', category: 'sans' },
  { family: 'Segoe UI Variable Text', category: 'sans' },
  { family: 'Segoe UI', category: 'sans' },
  { family: 'Inter', category: 'sans' },
  { family: 'Roboto', category: 'sans' },
  { family: 'Noto Sans', category: 'sans' },
  { family: 'Open Sans', category: 'sans' },
  { family: 'IBM Plex Sans', category: 'sans' },
  { family: 'Source Sans 3', category: 'sans' },
  { family: 'Geist', category: 'sans' },
  { family: 'Ubuntu', category: 'sans' },
  { family: 'Cantarell', category: 'sans' },
  { family: 'DejaVu Sans', category: 'sans' },
  { family: 'Liberation Sans', category: 'sans' },
  { family: 'Arial', category: 'sans' },
  { family: 'Verdana', category: 'sans' },
  { family: 'Tahoma', category: 'sans' },
  // Persian and Arabic-script faces, discovered locally without downloading fonts.
  { family: 'Vazirmatn', category: 'sans' },
  { family: 'Noto Sans Arabic', category: 'sans' },
  { family: 'Noto Naskh Arabic', category: 'serif' },
  // Chinese, Japanese and Korean faces
  { family: 'PingFang SC', category: 'sans', isCjk: true },
  { family: 'PingFang TC', category: 'sans', isCjk: true },
  { family: 'Hiragino Sans GB', category: 'sans', isCjk: true },
  { family: 'Hiragino Sans', category: 'sans', isCjk: true },
  { family: 'Microsoft YaHei UI', category: 'sans', isCjk: true },
  { family: 'Microsoft YaHei', category: 'sans', isCjk: true },
  { family: 'Microsoft JhengHei UI', category: 'sans', isCjk: true },
  { family: 'DengXian', category: 'sans', isCjk: true },
  { family: 'Noto Sans CJK SC', category: 'sans', isCjk: true },
  { family: 'Noto Sans SC', category: 'sans', isCjk: true },
  { family: 'Source Han Sans SC', category: 'sans', isCjk: true },
  { family: 'HarmonyOS Sans SC', category: 'sans', isCjk: true },
  { family: 'MiSans', category: 'sans', isCjk: true },
  { family: 'Sarasa Gothic SC', category: 'sans', isCjk: true },
  { family: 'Sarasa UI SC', category: 'sans', isCjk: true },
  { family: 'WenQuanYi Micro Hei', category: 'sans', isCjk: true },
  { family: 'Malgun Gothic', category: 'sans', isCjk: true },
  { family: 'Yu Gothic UI', category: 'sans', isCjk: true },
  { family: 'LXGW WenKai', category: 'handwriting', isCjk: true },
  { family: 'Kaiti SC', category: 'handwriting', isCjk: true },
  { family: 'KaiTi', category: 'handwriting', isCjk: true },
  { family: 'Songti SC', category: 'serif', isCjk: true },
  { family: 'SimSun', category: 'serif', isCjk: true },
  { family: 'Noto Serif CJK SC', category: 'serif', isCjk: true },
  { family: 'Source Han Serif SC', category: 'serif', isCjk: true },
  // Serif faces
  { family: 'New York', category: 'serif' },
  { family: 'Iowan Old Style', category: 'serif' },
  { family: 'Charter', category: 'serif' },
  { family: 'Georgia', category: 'serif' },
  { family: 'Cambria', category: 'serif' },
  { family: 'Noto Serif', category: 'serif' },
  { family: 'Times New Roman', category: 'serif' },
  // Monospaced faces
  { family: 'SF Mono', category: 'mono' },
  { family: 'Menlo', category: 'mono' },
  { family: 'Monaco', category: 'mono' },
  { family: 'Cascadia Mono', category: 'mono' },
  { family: 'Cascadia Code', category: 'mono' },
  { family: 'Consolas', category: 'mono' },
  { family: 'JetBrains Mono', category: 'mono' },
  { family: 'Fira Code', category: 'mono' },
  { family: 'Fira Mono', category: 'mono' },
  { family: 'Source Code Pro', category: 'mono' },
  { family: 'IBM Plex Mono', category: 'mono' },
  { family: 'Geist Mono', category: 'mono' },
  { family: 'Roboto Mono', category: 'mono' },
  { family: 'Ubuntu Mono', category: 'mono' },
  { family: 'DejaVu Sans Mono', category: 'mono' },
  { family: 'Liberation Mono', category: 'mono' },
  { family: 'Noto Sans Mono', category: 'mono' },
  { family: 'Hack', category: 'mono' },
  { family: 'Iosevka', category: 'mono' },
  { family: 'Maple Mono', category: 'mono' },
  { family: 'Monaspace Neon', category: 'mono' },
  { family: 'Berkeley Mono', category: 'mono' },
  { family: 'Sarasa Mono SC', category: 'mono', isCjk: true },
  { family: 'Sarasa Term SC', category: 'mono', isCjk: true },
  { family: 'Maple Mono NF CN', category: 'mono', isCjk: true },
  { family: 'Noto Sans Mono CJK SC', category: 'mono', isCjk: true },
  { family: 'Courier New', category: 'mono' },
];

/**
 * Families offered as suggestions when installing from Google Fonts. The installer takes
 * any family Google publishes; this list exists so an operator need not know the exact
 * spelling of the common ones, and it leads with families that cover Chinese, because a
 * Latin-only family leaves every Chinese label to the fallback face.
 */
export const GOOGLE_FONT_SUGGESTIONS: readonly { family: string; category: FontCategory; isCjk?: boolean }[] = [
  { family: 'Vazirmatn', category: 'sans' },
  { family: 'Noto Sans Arabic', category: 'sans' },
  { family: 'Noto Naskh Arabic', category: 'serif' },
  { family: 'Noto Sans SC', category: 'sans', isCjk: true },
  { family: 'Noto Serif SC', category: 'serif', isCjk: true },
  { family: 'Noto Sans TC', category: 'sans', isCjk: true },
  { family: 'LXGW WenKai TC', category: 'handwriting', isCjk: true },
  { family: 'ZCOOL XiaoWei', category: 'serif', isCjk: true },
  { family: 'Inter', category: 'sans' },
  { family: 'Roboto', category: 'sans' },
  { family: 'IBM Plex Sans', category: 'sans' },
  { family: 'Source Sans 3', category: 'sans' },
  { family: 'Geist', category: 'sans' },
  { family: 'Manrope', category: 'sans' },
  { family: 'Lora', category: 'serif' },
  { family: 'JetBrains Mono', category: 'mono' },
  { family: 'Fira Code', category: 'mono' },
  { family: 'IBM Plex Mono', category: 'mono' },
  { family: 'Source Code Pro', category: 'mono' },
  { family: 'Geist Mono', category: 'mono' },
  { family: 'Roboto Mono', category: 'mono' },
  { family: 'Noto Sans Mono', category: 'mono' },
];
