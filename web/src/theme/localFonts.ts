/**
 * Fonts installed on the reader's device.
 *
 * Two ways in. Any browser can be asked whether a named family draws: a canvas measures a
 * sample in the family against each generic family, and a family that changes a width is
 * present. That is how `COMMON_LOCAL_FONTS` is checked, and how a family the reader types
 * is. A Chromium browser also has the Local Font Access API, which lists every family once
 * the reader allows it. Asking needs a click, so it is offered rather than run; a browser
 * that allowed it before is read without asking again.
 *
 * Either way finds only what this browser may draw. Safari, for one, keeps user-installed
 * fonts from web pages, and a family it hides is simply not found.
 */
import { COMMON_LOCAL_FONTS, isLocalFamilyName } from '../types/fonts';

export interface LocalFont {
  family: string;
  isMonospace: boolean;
}

/** Latin of both widths, figures and four ideographs, so a CJK-only family registers too. */
const SAMPLE = 'mmmmmmmmmmlli10OWQ@#\u6c38\u548c\u4e5d\u5e74';
const GENERICS = ['monospace', 'sans-serif', 'serif'] as const;

let canvas: CanvasRenderingContext2D | null | undefined;

function measuring(): CanvasRenderingContext2D | null {
  if (canvas === undefined) {
    canvas = typeof document === 'undefined' ? null : document.createElement('canvas').getContext('2d');
  }
  return canvas;
}

function widthOf(context: CanvasRenderingContext2D, font: string, text: string): number {
  context.font = font;
  return context.measureText(text).width;
}

export function isFontAvailable(family: string): boolean {
  const context = measuring();
  if (!context || !isLocalFamilyName(family)) return false;
  return GENERICS.some((generic) => widthOf(context, `72px ${generic}`, SAMPLE) !== widthOf(context, `72px "${family}", ${generic}`, SAMPLE));
}

/** A family whose narrowest and widest Latin letters take one advance. */
function isMonospaceFont(context: CanvasRenderingContext2D, family: string): boolean {
  // Serif behind it, so a family without Latin falls to a proportional face and reads as such.
  const font = `72px "${family}", serif`;
  return Math.abs(widthOf(context, font, 'iiiiiiiiii') - widthOf(context, font, 'MMMMMMMMMM')) < 0.5;
}

function describe(families: Iterable<string>): LocalFont[] {
  const context = measuring();
  if (!context) return [];
  return [...families].map((family) => ({ family, isMonospace: isMonospaceFont(context, family) }));
}

let common: LocalFont[] | undefined;

/** The common families this browser can draw, measured once per page. */
export function commonLocalFonts(): LocalFont[] {
  common ??= describe(COMMON_LOCAL_FONTS.map((font) => font.family).filter(isFontAvailable));
  return common;
}

interface LocalFontData {
  family: string;
}

type WindowWithLocalFonts = Window & { queryLocalFonts?: () => Promise<LocalFontData[]> };

export function canListAllFonts(): boolean {
  return typeof window !== 'undefined' && window.isSecureContext && typeof (window as WindowWithLocalFonts).queryLocalFonts === 'function';
}

/** Whether listing every family would be answered without a prompt. */
export async function isFontListAllowed(): Promise<boolean> {
  try {
    const status = await navigator.permissions.query({ name: 'local-fonts' as PermissionName });
    return status.state === 'granted';
  } catch {
    return false;
  }
}

let all: Promise<LocalFont[]> | undefined;

/**
 * Every family on the device, by name. A family whose name a stack cannot quote - the
 * platform's hidden `.SF NS` faces among them - is left out.
 */
export function listAllFonts(): Promise<LocalFont[]> {
  all ??= (async () => {
    const data = await (window as WindowWithLocalFonts).queryLocalFonts!();
    const families = [...new Set(data.map((font) => font.family))].filter(isLocalFamilyName);
    families.sort((a, b) => a.localeCompare(b));
    return describe(families);
  })();
  all.catch(() => {
    all = undefined;
  });
  return all;
}
