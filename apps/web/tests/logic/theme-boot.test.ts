/**
 * The entry document's pre-hydration paint.
 *
 * A phone discards a backgrounded tab's page, and the tab returns as a fresh navigation: while the
 * bundle downloads, the document stands on screen alone. It has to be painted in the mode this
 * browser last chose, or a resumed dark console flashes white. `apps/web/index.html` therefore carries
 * the two shipped page grounds and a script that reads the stored theme before anything else loads.
 * This holds both to the theme module, so the document cannot drift into a copy of it. The same
 * holds for the stylesheet's corner scale and its edges, at the end of this file.
 */
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';
import { test } from 'vitest';
import {
  DEFAULT_FONT_ROLES,
  fontPlatformOf,
  fontStackFor,
  isLocalFamilyName,
  parseDeviceFonts,
  parseFontRoles,
  serializeFontRoles,
  withDeviceFonts,
} from '../../src/shared/types/fonts';
import {
  ACCENT_LABEL_CONTRAST_FLOOR,
  BUILT_IN_PALETTES,
  BUILT_IN_PALETTE_IDS,
  CONTRAST_FLOORS,
  CORE_TOKEN_CONTRAST_ROLES,
  CORE_TOKEN_KEYS,
  STATUS_INK_SHARE,
  STATUS_TINT_SHARE,
  contrastRatio,
  derivePalette,
  exportThemeManifest,
  getBuiltInPalette,
  listRegisteredThemes,
  registerTheme,
  resolvePalette,
  resolvedBuiltInPalette,
  unregisterTheme,
} from '../../src/shared/theme/palette.ts';
import { validateThemeManifest } from '../../src/shared/theme/themeContract.ts';
import {
  DEFAULT_THEME_PREFERENCES,
  migrateLegacyThemeValue,
  parseThemePreferences,
  readStoredThemePreferences,
  sameThemePreferences,
  THEME_STORAGE_KEY,
  writeStoredThemePreferences,
  type ThemePreferences,
} from '../../src/shared/theme/themePreference.ts';
import { mixOklab, mixSrgb, oklchHue, oklchLightness } from '../../src/shared/theme/colorMath.ts';
import { RADIUS } from '../../src/shared/theme/radius.ts';
import { LARGE_TIER_QUERY, TEXT, TEXT_LARGE, type TextStep } from '../../src/shared/theme/typography.ts';
import { OVERLAY_Z } from '../../src/shared/components/ui/overlay-z.ts';
import { cn } from '../../src/shared/lib/utils.ts';

const indexHTML = readFileSync(new URL('../../index.html', import.meta.url), 'utf8');

function bootScript(): string {
  const match = /<script id="omc-theme-boot">([\s\S]*?)<\/script>/.exec(indexHTML);
  assert.ok(match, 'index.html carries no omc-theme-boot script');
  const code = match[1];
  assert.ok(code);
  return code;
}

function bootStyle(): string {
  const match = /<style>([\s\S]*?)<\/style>/.exec(indexHTML);
  assert.ok(match, 'index.html carries no boot style');
  const css = match[1];
  assert.ok(css);
  return css;
}

/**
 * Runs the document's own boot script against the two globals it reads, the way the parser runs it
 * before the stylesheet and the bundle. It returns the mode the document was grounded in.
 */
function groundedMode(
  stored: string | null,
  options: { prefersLight?: boolean; hasMatchMedia?: boolean; storageThrows?: boolean } = {},
): string | undefined {
  const documentElement = { dataset: {} as Record<string, string> };
  const window = {
    localStorage: {
      getItem(key: string): string | null {
        assert.equal(key, THEME_STORAGE_KEY, 'the boot script reads the key the theme module stores');
        if (options.storageThrows) throw new Error('storage is blocked by policy');
        return stored;
      },
    },
    matchMedia: options.hasMatchMedia === false
      ? undefined
      : (query: string) => ({ matches: Boolean(options.prefersLight) && query === '(prefers-color-scheme: light)' }),
  };
  new Function('window', 'document', bootScript())(window, { documentElement });
  return documentElement.dataset.themeMode;
}

test('the document grounds each shipped mode in its own page colour, before the bundle', () => {
  const style = bootStyle();
  const dark = getBuiltInPalette('omc-dark').core.bg;
  const light = getBuiltInPalette('omc-light').core.bg;
  assert.match(style, new RegExp(`html \\{[^}]*background-color: ${dark};[^}]*color-scheme: dark;`));
  assert.match(style, new RegExp(`html\\[data-theme-mode='light'\\] \\{[^}]*background-color: ${light};[^}]*color-scheme: light;`));
  assert.ok(indexHTML.indexOf('<style>') < indexHTML.indexOf('<script type="module"'));
});

test('the mode this browser chose is restored before the first paint', () => {
  assert.equal(groundedMode(JSON.stringify({ mode: 'dark', palettes: {}, custom: {} })), 'dark');
  assert.equal(groundedMode(JSON.stringify({ mode: 'light', dirty: true })), 'light');
});

/**
 * A preset-only document predates the JSON shape, and `themePreference.ts` still migrates it: a bare
 * mode, or a bare palette id whose own mode is the answer. The document has to reach the same mode,
 * or the console it paints first is the wrong one. The theme module supplies the expected answer for
 * every id the registry carries, so a new palette that the boot script misses fails here.
 */
test('every legacy form the theme module migrates grounds the page in the same mode', () => {
  const legacy = [
    ...BUILT_IN_PALETTES.map((palette) => palette.id),
    // The withdrawn ids, whose successor palettes decide the mode.
    'midnight',
    'porcelain',
    // The reader trims and lowercases a preset-only value, and so does the document.
    ' Fog ',
    'OMC-DARK',
    'light',
    'dark',
  ];
  for (const stored of legacy) {
    const expected = migrateLegacyThemeValue(stored)?.mode;
    assert.ok(expected, `themePreference.ts no longer migrates ${JSON.stringify(stored)}`);
    assert.equal(groundedMode(stored), expected, `legacy ${JSON.stringify(stored)}`);
  }
});

test('following the system resolves against what the system reports', () => {
  const stored = JSON.stringify({ mode: 'system' });
  assert.equal(groundedMode(stored, { prefersLight: true }), 'light');
  assert.equal(groundedMode(stored, { prefersLight: false }), 'dark');
  // Without the query there is nothing to follow, and dark is the console's shipped look.
  assert.equal(groundedMode(stored, { hasMatchMedia: false }), 'dark');
});

test('an unreadable preference leaves the shipped ground rather than taking the page down', () => {
  assert.equal(groundedMode(null), undefined);
  assert.equal(groundedMode('{'), undefined);
  assert.equal(groundedMode(JSON.stringify({ mode: 'purple' })), undefined);
  assert.equal(groundedMode(JSON.stringify({ mode: 'light' }), { storageThrows: true }), undefined);
});

/**
 * The delta convention is one field of the theme document, so a stored document that predates it
 * reads as the console's default, and a choice made here survives the write/read the console
 * performs on every change. `sameThemePreferences` has to see the field as well: it is what decides
 * whether the deployment is owed the new value.
 */
test('the delta convention defaults to a rise in the danger hue and survives a stored round trip', () => {
  assert.equal(DEFAULT_THEME_PREFERENCES.riseHue, 'danger');
  assert.equal(parseThemePreferences({ mode: 'dark' })?.riseHue, 'danger');
  assert.equal(parseThemePreferences({ mode: 'dark', riseHue: 'success' })?.riseHue, 'success');
  assert.equal(parseThemePreferences({ mode: 'dark', riseHue: 'purple' })?.riseHue, 'danger');
  assert.equal(migrateLegacyThemeValue('omc-dark')?.riseHue, 'danger');

  const written = new Map<string, string>();
  const storage = {
    getItem: (key: string) => written.get(key) ?? null,
    setItem: (key: string, value: string) => { written.set(key, value); },
  } as unknown as Storage;
  const inverted: ThemePreferences = { ...DEFAULT_THEME_PREFERENCES, riseHue: 'success' };
  writeStoredThemePreferences(inverted, false, storage);
  assert.equal(readStoredThemePreferences(storage)?.preferences.riseHue, 'success');
  assert.equal(sameThemePreferences(inverted, DEFAULT_THEME_PREFERENCES), false);
});

/**
 * One choice, applied once: the stylesheet derives the muted danger/success trend pair once in
 * rectangular OKLab (with a light-mode ink mix) and swaps `--trend-up` / `--trend-down` at the
 * root, so Dashboard, Insights, Trends baseline tiles and tooltips follow without duplicating mix
 * formulas or knowing which convention is in force.
 */
test('the other convention swaps the two state hues in the token pair', () => {
  const css = readSource('index.css');
  const rootBlock = /:root \{([\s\S]*?)\n\}/.exec(css)?.[1] ?? '';
  const lightBlock = /:root\[data-theme-mode='light'\] \{([\s\S]*?)\n\}/.exec(css)?.[1] ?? '';
  const swapped = /:root\[data-trend-rise='success'\] \{([^}]*)\}/.exec(css)?.[1] ?? '';

  assert.match(rootBlock, /--trend-danger:\s*color-mix\(in oklab, var\(--danger\) \d+%, var\(--fg-2\)\);/);
  assert.match(rootBlock, /--trend-success:\s*color-mix\(in oklab, var\(--success\) \d+%, var\(--fg-2\)\);/);
  assert.match(rootBlock, /--trend-up:\s*var\(--trend-danger\);/);
  assert.match(rootBlock, /--trend-down:\s*var\(--trend-success\);/);
  assert.match(lightBlock, /--trend-danger:\s*color-mix\(in oklab, var\(--danger\) \d+%, var\(--fg\)\);/);
  assert.match(lightBlock, /--trend-success:\s*color-mix\(in oklab, var\(--success\) \d+%, var\(--fg\)\);/);
  assert.match(swapped, /--trend-up:\s*var\(--trend-success\);/);
  assert.match(swapped, /--trend-down:\s*var\(--trend-danger\);/);

  const trendsCss = readSource('features/trends/trends.module.css');
  assert.match(trendsCss, /\.tile-foot \[data-trend='up'\]\s*\{\s*color:\s*var\(--trend-up\);/);
  assert.match(trendsCss, /\.tile-foot \[data-trend='down'\]\s*\{\s*color:\s*var\(--trend-down\);/);
});

/**
 * Rectangular OKLab mixing desaturates `--danger` and `--success` toward the palette ink without
 * swinging hue angles on tinted palettes (e.g. Forest's green `fg-2` turning polar OKLCH red into
 * amber, or Fog's cool `fg-2` turning red into magenta), while clearing WCAG AA across every
 * built-in palette's page, card and tooltip surfaces.
 */
test('trend colours hold their hue and clear WCAG AA contrast in every built-in palette', () => {
  const css = readSource('index.css');
  const rootBlock = /:root \{([\s\S]*?)\n\}/.exec(css)?.[1] ?? '';
  const lightBlock = /:root\[data-theme-mode='light'\] \{([\s\S]*?)\n\}/.exec(css)?.[1] ?? '';
  const parseShare = (block: string, token: string, ink: string): number => {
    const match = new RegExp(`${token}:\\s*color-mix\\(in oklab, var\\(--(?:danger|success)\\) (\\d+)%, var\\(${ink}\\)\\);`).exec(block);
    assert.ok(match, `missing ${token} oklab mix against ${ink}`);
    return Number(match[1]) / 100;
  };
  const shares = {
    dark: {
      danger: parseShare(rootBlock, '--trend-danger', '--fg-2'),
      success: parseShare(rootBlock, '--trend-success', '--fg-2'),
    },
    light: {
      danger: parseShare(lightBlock, '--trend-danger', '--fg'),
      success: parseShare(lightBlock, '--trend-success', '--fg'),
    },
  };
  const floor = CONTRAST_FLOORS.text ?? 4.5;
  for (const definition of BUILT_IN_PALETTES) {
    const { palette } = resolvedBuiltInPalette(definition.id);
    const ink = definition.mode === 'light' ? palette.fg : palette.fg2;
    const dangerTrend = mixOklab(palette.danger, ink, 1 - shares[definition.mode].danger);
    const successTrend = mixOklab(palette.success, ink, 1 - shares[definition.mode].success);
    const dangerHue = oklchHue(dangerTrend);
    const successHue = oklchHue(successTrend);
    assert.ok(
      dangerHue >= 15 && dangerHue <= 38,
      `${definition.id} --trend-danger (${dangerTrend}, hue ${dangerHue.toFixed(1)}°) drifted away from red`,
    );
    assert.ok(
      successHue >= 145 && successHue <= 178,
      `${definition.id} --trend-success (${successTrend}, hue ${successHue.toFixed(1)}°) drifted away from green`,
    );
    for (const [groundName, ground] of [['bg', palette.bg], ['surface', palette.surface], ['elevated', palette.elevated]] as const) {
      for (const [toneName, color] of [['danger', dangerTrend], ['success', successTrend]] as const) {
        const ratio = contrastRatio(color, ground);
        assert.ok(
          ratio >= floor,
          `${definition.id} --trend-${toneName} (${color}) on ${groundName} (${ratio.toFixed(2)}) < ${floor}`,
        );
      }
    }
  }
});

/*
 * The corner scale. The stylesheet declares it for CSS and `RADIUS` carries it to the component
 * theme, the canvas painters and exported conversations; the two copies must be one scale. A
 * stylesheet names a step, never a length, so the family cannot grow a sixth radius by accident.
 */
const sourceRoot = fileURLToPath(new URL('../../src', import.meta.url));
const STEP = '(?:xs|sm|md|lg|xl)';
const ON_SCALE = new RegExp(
  `^(?:0|50%|9999px|inherit|var\\(--radius-${STEP}\\)|calc\\(var\\(--radius-${STEP}\\) [+-] \\d+px\\)|min\\(var\\(--radius-${STEP}\\), \\d+%\\))$`,
);
const TAILWIND_ROUNDED_ON_SCALE = new RegExp(
  `^rounded(?:-(?:[tblr]|tl|tr|bl|br|s|e|ss|se|es|ee))?-(?:none|${STEP}|full|\\[(?:inherit|calc\\(var\\(--radius-${STEP}\\)_[+-]_\\d+px\\))\\])$`,
);

function stripCodeComments(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\/|\/\/.*$/gm, '');
}

interface SourceEntry {
  file: string;
  relative: string;
  raw: string;
  isCss: boolean;
  isTs: boolean;
  isTsx: boolean;
  isUiFile: boolean;
  stripped?: string;
}

const uiSegment = `${path.sep}components${path.sep}ui${path.sep}`;
let cachedSourceEntries: readonly SourceEntry[] | undefined;
let cachedSourcesByRelative: Map<string, SourceEntry> | undefined;

function walkSourceFiles(directory: string, out: string[] = []): string[] {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    const full = path.join(directory, entry.name);
    if (entry.isDirectory()) walkSourceFiles(full, out);
    else if (/\.(css|tsx?)$/.test(entry.name)) out.push(full);
  }
  return out;
}

/** Walks and reads `apps/web/src` once per test-file run so every source check shares one snapshot. */
function getSourceEntries(): readonly SourceEntry[] {
  if (cachedSourceEntries) return cachedSourceEntries;
  const entries: SourceEntry[] = [];
  const byRelative = new Map<string, SourceEntry>();
  for (const file of walkSourceFiles(sourceRoot)) {
    const relative = path.relative(sourceRoot, file);
    const entry: SourceEntry = {
      file,
      relative,
      raw: readFileSync(file, 'utf8'),
      isCss: file.endsWith('.css'),
      isTs: /\.(tsx?)$/.test(file),
      isTsx: file.endsWith('.tsx'),
      isUiFile: file.includes(uiSegment),
    };
    entries.push(entry);
    byRelative.set(relative.split(path.sep).join('/'), entry);
  }
  cachedSourceEntries = entries;
  cachedSourcesByRelative = byRelative;
  return entries;
}

function strippedSource(entry: SourceEntry): string {
  entry.stripped ??= stripCodeComments(entry.raw);
  return entry.stripped;
}

function readSource(relativePosixPath: string): string {
  getSourceEntries();
  const entry = cachedSourcesByRelative?.get(relativePosixPath);
  if (entry) return entry.raw;
  return readFileSync(path.join(sourceRoot, relativePosixPath), 'utf8');
}

function readStrippedSource(relativePosixPath: string): string {
  getSourceEntries();
  const entry = cachedSourcesByRelative?.get(relativePosixPath);
  if (entry) return strippedSource(entry);
  return stripCodeComments(readFileSync(path.join(sourceRoot, relativePosixPath), 'utf8'));
}

test('the stylesheet declares the corner scale the theme module exports', () => {
  const css = readSource('index.css');
  const declared = Object.fromEntries(
    [...css.matchAll(/--radius-([a-z0-9]+):\s*(\d+)px;/g)].map(([, step, value]) => [step, Number(value)]),
  );
  assert.deepEqual(declared, RADIUS);
});

test('the first frame draws edges with the shares and shade the default palettes solve to', () => {
  const css = readSource('index.css');
  const block = (selector: string) => {
    const start = css.indexOf(`${selector} {`);
    return css.slice(start, css.indexOf('\n}', start));
  };
  const edges = (body: string) => ({
    edgeShare: Number(/--edge-share:\s*([\d.]+)%;/.exec(body)?.[1]),
    liftShare: Number(/--lift-share:\s*([\d.]+)%;/.exec(body)?.[1]),
    fineShare: Number(/--fine-share:\s*([\d.]+)%;/.exec(body)?.[1]),
    shade: /--shade:\s*(#[0-9a-f]{6});/.exec(body)?.[1],
  });
  for (const [selector, id] of [[':root', 'omc-dark'], [":root[data-theme-mode='light']", 'omc-light']] as const) {
    const def = getBuiltInPalette(id);
    const palette = derivePalette(def.mode, def.core, def.overrides);
    const { edgeShare, liftShare, fineShare, shade } = palette;
    const body = block(selector);
    assert.deepEqual(edges(body), { edgeShare, liftShare, fineShare, shade }, id);
    assert.equal(/--primary:\s*(#[0-9a-f]{6});/.exec(body)?.[1], palette.primary, `${id} --primary`);
    assert.equal(/--primary-hover:\s*(#[0-9a-f]{6});/.exec(body)?.[1], palette.primaryHover, `${id} --primary-hover`);
    assert.equal(/--primary-active:\s*(#[0-9a-f]{6});/.exec(body)?.[1], palette.primaryActive, `${id} --primary-active`);
    assert.equal(/--primary-on:\s*(#[0-9a-f]{6});/.exec(body)?.[1], palette.primaryOn, `${id} --primary-on`);
    assert.equal(/--accent:\s*(#[0-9a-f]{6});/.exec(body)?.[1], palette.accent, `${id} --accent`);
    assert.equal(/--thumb-bg:\s*(#[0-9a-f]{6});/.exec(body)?.[1], palette.thumbBg, `${id} --thumb-bg`);
    assert.equal(/--selected-inset:\s*(#[0-9a-f]{6});/.exec(body)?.[1], palette.selected, `${id} --selected-inset`);
  }
});

test('every built-in and custom palette keeps segmented thumbs and selected rows visible on every surface', () => {
  const cases = [
    ...BUILT_IN_PALETTES.map((definition) => ({
      name: definition.id,
      mode: definition.mode,
      palette: resolvedBuiltInPalette(definition.id).palette,
    })),
    {
      name: 'custom-dark-high-elevated',
      mode: 'dark' as const,
      palette: derivePalette('dark', {
        bg: '#101216',
        surface: '#191d24',
        elevated: '#262c36',
        fg: '#f0f4f8',
        fg2: '#b0bac5',
        muted: '#7a8490',
        meta: '#57606a',
        border: '#2d333b',
        accent: '#58a6ff',
      }),
    },
    {
      name: 'custom-dark-bright-elevated',
      mode: 'dark' as const,
      palette: derivePalette('dark', {
        bg: '#121214',
        surface: '#1c1c1f',
        elevated: '#707070',
        fg: '#ffffff',
        fg2: '#e2e2e6',
        muted: '#a1a1aa',
        meta: '#82828c',
        border: '#2c2c30',
        accent: '#58a6ff',
      }),
    },
    {
      name: 'custom-light-flat-elevated',
      mode: 'light' as const,
      palette: derivePalette('light', {
        bg: '#f5f6f8',
        surface: '#eceef2',
        elevated: '#f0f2f5',
        fg: '#1a1d21',
        fg2: '#4c525c',
        muted: '#727882',
        meta: '#959ba5',
        border: '#d6dae0',
        accent: '#1f5bbf',
      }),
    },
  ];
  for (const { name, mode, palette } of cases) {
    const wells = [palette.bg, palette.surface, palette.elevated].map((ground) => mixSrgb(ground, palette.fg, 0.05));
    const maxWellL = Math.max(...wells.map(oklchLightness));
    const thumbL = oklchLightness(palette.thumbBg);
    const minStep = mode === 'dark' ? 0.07 : 0.025;
    assert.ok(Math.abs(thumbL - maxWellL) >= minStep, `${name} thumbBg (${palette.thumbBg}) too close to field well`);
    assert.ok(contrastRatio(palette.fg, palette.thumbBg) >= 4.5, `${name} fg contrast on thumbBg < 4.5`);
    const selectedDelta = Math.abs(oklchLightness(palette.selected) - oklchLightness(palette.elevated));
    assert.ok(selectedDelta >= 0.045, `${name} selected (${palette.selected}) too close to elevated (${palette.elevated})`);
    assert.ok(contrastRatio(palette.fg, palette.selected) >= 4.5, `${name} fg contrast on selected < 4.5`);
  }
});

test('every built-in palette clears all text, hint, quiet, primary and accent contrast floors', () => {
  for (const definition of BUILT_IN_PALETTES) {
    const { palette } = resolvedBuiltInPalette(definition.id);
    for (const key of CORE_TOKEN_KEYS) {
      const floor = CONTRAST_FLOORS[CORE_TOKEN_CONTRAST_ROLES[key]];
      if (floor !== undefined) {
        const ratio = contrastRatio(palette[key], palette.bg);
        assert.ok(ratio >= floor, `${definition.id}.${key} (${ratio.toFixed(2)}) < ${floor}`);
      }
    }
    for (const fill of [palette.primary, palette.primaryHover, palette.primaryActive]) {
      const ratio = contrastRatio(palette.primaryOn, fill);
      assert.ok(ratio >= ACCENT_LABEL_CONTRAST_FLOOR, `${definition.id} primary contrast (${ratio.toFixed(2)}) < ${ACCENT_LABEL_CONTRAST_FLOOR}`);
    }
    for (const fill of [palette.accentHover, palette.accentActive]) {
      const ratio = contrastRatio(palette.accentOn, fill);
      assert.ok(ratio >= ACCENT_LABEL_CONTRAST_FLOOR, `${definition.id} accent contrast (${ratio.toFixed(2)}) < ${ACCENT_LABEL_CONTRAST_FLOOR}`);
    }
  }
});

test('status label chips clear WCAG AA contrast on bg and surface in every built-in palette and match CSS shares', () => {
  const css = readSource('index.css');
  const block = (selector: string) => {
    const start = css.indexOf(`${selector} {`);
    return css.slice(start, css.indexOf('\n}', start));
  };
  assert.equal(Number(/--status-ink-share:\s*(\d+)%;/.exec(block(':root'))?.[1]), STATUS_INK_SHARE.dark);
  assert.equal(Number(/--status-ink-share:\s*(\d+)%;/.exec(block(":root[data-theme-mode='light']"))?.[1]), STATUS_INK_SHARE.light);

  const floor = CONTRAST_FLOORS.text ?? 4.5;
  for (const definition of BUILT_IN_PALETTES) {
    const { palette } = resolvedBuiltInPalette(definition.id);
    const inkMix = (100 - STATUS_INK_SHARE[definition.mode]) / 100;
    const tintMix = STATUS_TINT_SHARE / 100;
    for (const [groundName, ground] of [['bg', palette.bg], ['surface', palette.surface]] as const) {
      for (const [toneName, hue] of [
        ['success', palette.success],
        ['warn', palette.warn],
        ['danger', palette.danger],
        ['accent', palette.accent],
      ] as const) {
        const ink = mixSrgb(hue, palette.fg, inkMix);
        const wash = mixSrgb(ground, hue, tintMix);
        const ratio = contrastRatio(ink, wash);
        assert.ok(ratio >= floor, `${definition.id} ${toneName} on ${groundName} (${ratio.toFixed(2)}) < ${floor}`);
      }
      const neutralWash = mixSrgb(ground, palette.fg, 0.06);
      const neutralRatio = contrastRatio(palette.fg2, neutralWash);
      assert.ok(neutralRatio >= floor, `${definition.id} neutral on ${groundName} (${neutralRatio.toFixed(2)}) < ${floor}`);
    }
  }
});

test('open theme SDK validates manifests, registers external themes, and falls back cleanly on removal', () => {
  const builtInSet = new Set(BUILT_IN_PALETTE_IDS);
  assert.equal(validateThemeManifest({ schemaVersion: 1, id: 'omc-dark', mode: 'dark', label: 'Clash', core: {} }, builtInSet).ok, false);

  const nordManifest = exportThemeManifest(
    {
      mode: 'dark',
      core: {
        bg: '#1c2028',
        surface: '#242933',
        elevated: '#2e3440',
        fg: '#eceff4',
        fg2: '#d8dee9',
        muted: '#9aa5b8',
        meta: '#6d788d',
        border: '#3b4252',
        accent: '#88c0d0',
      },
      overrides: {
        primary: '#81a1c1',
      },
    },
    {
      id: 'plugin:community.nord',
      label: { en: 'Nord Frost', zh: '极地冰蓝' },
      description: { en: 'Arctic slate with frost primary', zh: '极地蓝灰与冰霜主色' },
      author: 'OMC Studio',
      version: '1.0.0',
    },
  );

  const check = validateThemeManifest(nordManifest, builtInSet);
  assert.equal(check.ok, true);

  const preBootPrefs = parseThemePreferences({
    mode: 'dark',
    palettes: { dark: 'plugin:community.nord', light: 'omc-dark' },
    custom: {},
  });
  assert.equal(preBootPrefs?.palettes.dark, 'plugin:community.nord');
  assert.equal(preBootPrefs?.palettes.light, 'omc-light');
  assert.equal(resolvePalette('dark', 'plugin:community.nord', undefined).id, 'omc-dark');

  const dispose = registerTheme(nordManifest);
  try {
    assert.ok(listRegisteredThemes('dark').some((entry) => entry.id === 'plugin:community.nord'));
    const resolved = resolvePalette('dark', 'plugin:community.nord', undefined);
    assert.equal(resolved.id, 'plugin:community.nord');
    assert.ok(contrastRatio(resolved.palette.primaryOn, resolved.palette.primary) >= ACCENT_LABEL_CONTRAST_FLOOR);
  } finally {
    dispose();
  }
  assert.equal(unregisterTheme('omc-dark'), false);
  assert.equal(resolvePalette('dark', 'plugin:community.nord', undefined).id, 'omc-dark');

  // Explicit primary ink is rejected if it fails contrast against hover or active fills.
  const mismatchedPrimary = derivePalette('dark', getBuiltInPalette('omc-dark').core, {
    primary: { fill: '#000000', hover: '#ffffff', active: '#ffffff', ink: '#ffffff' },
  });
  assert.ok(contrastRatio(mismatchedPrimary.primaryOn, mismatchedPrimary.primary) >= ACCENT_LABEL_CONTRAST_FLOOR);
  assert.ok(contrastRatio(mismatchedPrimary.primaryOn, mismatchedPrimary.primaryHover) >= ACCENT_LABEL_CONTRAST_FLOOR);
  assert.ok(contrastRatio(mismatchedPrimary.primaryOn, mismatchedPrimary.primaryActive) >= ACCENT_LABEL_CONTRAST_FLOOR);

  // The default ink fill keeps its label legible on hover and press even when the theme's ink only
  // just clears the floor against its page.
  const faintInk = derivePalette('light', { ...getBuiltInPalette('omc-light').core, bg: '#ffffff', fg: '#767676' });
  for (const fill of [faintInk.primary, faintInk.primaryHover, faintInk.primaryActive]) {
    assert.ok(contrastRatio(faintInk.primaryOn, fill) >= ACCENT_LABEL_CONTRAST_FLOOR, `faint ink ${fill}`);
  }
});

test('every corner in the console sits on the scale', () => {
  const offScale: string[] = [];
  for (const entry of getSourceEntries()) {
    if (entry.raw.includes('radius')) {
      for (const [, raw] of entry.raw.matchAll(/border(?:-[a-z]+)*-radius\s*:\s*([^;}"`]+)/g)) {
        const value = (raw ?? '').replace('!important', '').trim();
        const corners = value.match(/(?:[a-z]+\((?:[^()]|\([^()]*\))*\)|\S)+/g) ?? [];
        if (corners.some((corner) => !ON_SCALE.test(corner))) {
          offScale.push(`${entry.relative}: ${value}`);
        }
      }
    }
    if (entry.isTs) {
      const code = strippedSource(entry);
      if (!code.includes('rounded')) continue;
      for (const [, literal] of code.matchAll(/(['"`])((?:\\.|(?!\1)[^\\])*)\1/g)) {
        for (const rawToken of (literal ?? '').split(/\s+/)) {
          const token = rawToken.split(':').at(-1) ?? '';
          if (token.startsWith('rounded-') || (entry.isUiFile && token === 'rounded')) {
            if (!TAILWIND_ROUNDED_ON_SCALE.test(token)) {
              offScale.push(`${entry.relative}: ${rawToken}`);
            }
          }
        }
      }
    }
  }
  assert.deepEqual(offScale, []);
});

/*
 * The type scale. Six sizes by role, three weights, and the leading and tracking tokens beside
 * them (`index.css`); `TEXT` carries the sizes to charts and editors. A stylesheet names a step,
 * never a length: the only literal sizes are icon glyphs drawn from a font, each marked
 * `/* glyph *\/`, and an `em` that scales inline text with its context. Each role is one of
 * the two typefaces.
 */
const TEXT_STEP = '(?:caption|body|title|heading|figure|display)';
const TYPE_RULES: Record<string, RegExp> = {
  'font-size': new RegExp(`^(?:var\\(--text-${TEXT_STEP}\\)|inherit|\\d*\\.?\\d+em)$`),
  'font-weight': /^(?:400|500|600|inherit)$/,
  'line-height': /^(?:var\(--leading-(?:tight|normal|relaxed)\)|1|0|inherit|\d+px|\d*\.?\d+em)$/,
  'letter-spacing': /^(?:var\(--tracking-(?:caps|wide|tight)\)|0|normal)$/,
  'font-family': /^(?:var\(--font-(?:ui|mono)\)|inherit)$/,
};
const TAILWIND_OFF_SCALE = /^(?:text-(?:2xs|xs|sm|md|base|lg|xl|\d+xl|\[[\d.]+(?:px|rem)\])|font-(?:thin|extralight|light|bold|extrabold|black|\[.*\])|leading-(?:snug|loose|\d+|\[.*\])|tracking-(?:tighter|wider|widest|\[.*\]))$/;

/**
 * The stylesheet split at its large optical tier: the one block under `LARGE_TIER_QUERY`, and
 * everything else, which is the standard tier.
 */
function opticalTierCss(): { standard: string; large: string } {
  const css = readStrippedSource('index.css');
  const query = LARGE_TIER_QUERY.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/\s+/g, '\\s*');
  const blocks = extractBalancedCssBlocks(css, new RegExp(`@media\\s*${query}\\s*\\{`));
  assert.equal(blocks.length, 1, `index.css declares the large tier in one ${LARGE_TIER_QUERY} block`);
  const [block] = blocks;
  return { standard: css.slice(0, block!.start) + css.slice(block!.end), large: block!.body };
}

function declaredPx(css: string, property: string): number[] {
  return [...css.matchAll(new RegExp(`--${property}:\\s*(\\d+)px;`, 'g'))].map(([, value]) => Number(value));
}

test('the stylesheet declares the type scale the theme module exports, on both optical tiers', () => {
  const { standard, large } = opticalTierCss();
  const steps = (css: string) => Object.fromEntries(
    [...css.matchAll(/--text-([a-z]+):\s*(\d+)px;/g)].map(([, step, value]) => [step, Number(value)]),
  );
  assert.deepEqual(steps(standard), TEXT);
  assert.deepEqual(steps(large), TEXT_LARGE);
  // The large tier raises every step a little and keeps the scale's order, so a role keeps its
  // rank against its neighbours rather than one step catching up with the next.
  const order = Object.keys(TEXT) as TextStep[];
  for (const [index, step] of order.entries()) {
    assert.ok(TEXT_LARGE[step] > TEXT[step] && TEXT_LARGE[step] / TEXT[step] <= 1.1, step);
    if (index > 0) assert.ok(TEXT_LARGE[step] > TEXT_LARGE[order[index - 1]!], step);
  }
});

test('class merging reads every step of the type scale as a size, never as a colour', () => {
  for (const step of Object.keys(TEXT)) {
    // A size and an ink on one element are two groups: merging keeps both.
    assert.equal(cn('text-primary-foreground', `text-${step}`), `text-primary-foreground text-${step}`, step);
    assert.equal(cn('text-caption', `text-${step}`), `text-${step}`, step);
  }
  assert.equal(cn('tracking-caps text-fg-2', 'tracking-tight'), 'text-fg-2 tracking-tight');
});

function extractBalancedCssBlocks(source: string, header: RegExp): Array<{ start: number; end: number; body: string }> {
  const flags = header.flags.includes('g') ? header.flags : `${header.flags}g`;
  const re = new RegExp(header.source, flags);
  const blocks: Array<{ start: number; end: number; body: string }> = [];
  for (const match of source.matchAll(re)) {
    const start = match.index!;
    const open = start + match[0].length - 1;
    assert.equal(source[open], '{', `header pattern must end with '{': ${header}`);
    let depth = 1;
    let i = open + 1;
    while (i < source.length && depth > 0) {
      const ch = source.charCodeAt(i);
      if (ch === 123) depth += 1;
      else if (ch === 125) depth -= 1;
      i += 1;
    }
    assert.equal(depth, 0, `unbalanced braces for ${match[0]}`);
    blocks.push({ start, end: i, body: source.slice(open + 1, i - 1) });
  }
  return blocks;
}

test('class merging reads every custom shadow token declared in @theme inline as a box-shadow', () => {
  const indexCss = readStrippedSource('index.css');
  const [themeBlock] = extractBalancedCssBlocks(indexCss, /@theme\s+inline\s*\{/g);
  assert.ok(themeBlock, 'index.css must declare @theme inline');
  const shadowNames = [...themeBlock.body.matchAll(/--shadow-([a-z0-9-]+)\s*:/g)].map(([, name]) => name!);
  assert.ok(shadowNames.length > 0, '@theme inline must declare custom --shadow-* tokens');
  for (const name of shadowNames) {
    assert.equal(cn(`shadow-${name}`, 'shadow-none'), 'shadow-none', `${name} -> shadow-none`);
    assert.equal(cn('shadow-none', `shadow-${name}`), `shadow-${name}`, `shadow-none -> ${name}`);
    assert.equal(cn('shadow-brand', `shadow-${name}`), `shadow-brand shadow-${name}`, `shadow-brand + ${name}`);
  }
  assert.equal(cn('shadow-control', 'shadow-none'), 'shadow-none');
  assert.equal(cn('shadow-well', 'shadow-field-warning'), 'shadow-field-warning');
  assert.equal(cn('data-pressed:shadow-control', 'data-pressed:shadow-none'), 'data-pressed:shadow-none');
});

test('global :focus-visible fallback lives in @layer base without !important or forced border-radius', () => {
  const indexCss = readStrippedSource('index.css');
  const baseBlocks = extractBalancedCssBlocks(indexCss, /@layer\s+base\s*\{/g);
  assert.ok(baseBlocks.length > 0, 'index.css must declare @layer base');
  const combinedBase = baseBlocks.map((block) => block.body).join('\n');

  const fallbackMatch = /:focus-visible:not\(input\)[^{]*\{([^}]*)\}/.exec(combinedBase);
  assert.ok(fallbackMatch, 'global :focus-visible fallback must live inside @layer base');
  const declarations = fallbackMatch[1]!;
  assert.match(declarations, /\boutline:\s*2px solid var\(--accent\)\s*;/);
  assert.match(declarations, /\boutline-offset:\s*2px\s*;/);
  assert.doesNotMatch(declarations, /!important/);
  assert.doesNotMatch(declarations, /\bborder-radius\b/);
  assert.doesNotMatch(declarations, /\bbox-shadow\b/);
  assert.match(combinedBase, /input:focus-visible,\s*textarea:focus-visible\s*\{\s*outline:\s*none;\s*\}/);

  let outsideBase = '';
  let cursor = 0;
  for (const block of baseBlocks) {
    outsideBase += indexCss.slice(cursor, block.start);
    cursor = block.end;
  }
  outsideBase += indexCss.slice(cursor);
  assert.doesNotMatch(outsideBase, /:focus-visible:not\(input\)/);
  assert.match(outsideBase, /@media\s*\(forced-colors:\s*active\)\s*\{\s*textarea:focus-visible\s*\{[^}]*outline:\s*2px solid Highlight;/);
});

test('slider thumb uses the semantic knob background token instead of a theme-mode selector override', () => {
  const indexCss = readStrippedSource('index.css');
  const [themeBlock] = extractBalancedCssBlocks(indexCss, /@theme\s+inline\s*\{/g);
  assert.ok(themeBlock);
  assert.match(themeBlock.body, /--color-knob:\s*var\(--knob-bg\)\s*;/);

  const rootBlock = /:root\s*\{([\s\S]*?)\n\}/.exec(indexCss)?.[1] ?? '';
  const lightBlock = /:root\[data-theme-mode='light'\]\s*\{([\s\S]*?)\n\}/.exec(indexCss)?.[1] ?? '';
  assert.match(rootBlock, /--knob-bg:\s*var\(--fg\)\s*;/);
  assert.match(lightBlock, /--knob-bg:\s*var\(--bg\)\s*;/);

  const sliderTsx = readStrippedSource('shared/components/ui/slider.tsx');
  assert.match(sliderTsx, /\bbg-knob\b/);
  assert.doesNotMatch(sliderTsx, /data-theme-mode/);
});

test('OVERLAY_Z defines a strictly monotonic overlay ladder with no raw overlay z-index classes left in apps/web/src', () => {
  const orderedLayers = [
    'sheet',
    'modal',
    'popover',
    'dropdownMenu',
    'confirm',
    'lightbox',
    'toast',
    'select',
    'tooltip',
  ] as const;
  assert.deepEqual(Object.keys(OVERLAY_Z), orderedLayers);

  for (let i = 0; i < orderedLayers.length; i += 1) {
    const layer = orderedLayers[i]!;
    const value = OVERLAY_Z[layer];
    assert.ok(Number.isInteger(value) && value >= 1000, `OVERLAY_Z.${layer} must be an integer >= 1000`);
    if (i > 0) {
      const prevLayer = orderedLayers[i - 1]!;
      const prevValue = OVERLAY_Z[prevLayer];
      assert.ok(
        value > prevValue,
        `OVERLAY_Z.${layer} (${value}) must be greater than OVERLAY_Z.${prevLayer} (${prevValue})`,
      );
      assert.ok(
        value - prevValue >= 2,
        `OVERLAY_Z.${layer} (${value}) must leave a gap >= 2 above OVERLAY_Z.${prevLayer} (${prevValue}) so z + 1 surfaces never collide`,
      );
    }
  }

  const rawTailwindOverlayZ: string[] = [];
  const hardcodedOverlayZ: string[] = [];
  for (const entry of getSourceEntries()) {
    const relativePosix = entry.relative.split(path.sep).join('/');
    const text = strippedSource(entry);
    if (/\bz-\[1[01]\d{2}\]/.test(text)) {
      rawTailwindOverlayZ.push(relativePosix);
    }
    if (entry.isTs && relativePosix !== 'shared/components/ui/overlay-z.ts') {
      if (/\bzIndex\s*[:=]\s*\{?\s*1[01]\d{2}\b/.test(text) || /\bhasHigherOpenOverlay\(\s*1[01]\d{2}\b/.test(text)) {
        hardcodedOverlayZ.push(relativePosix);
      }
    }
  }
  assert.deepEqual(rawTailwindOverlayZ, []);
  assert.deepEqual(hardcodedOverlayZ, []);
});

const STRING_LITERAL_RE = /(['"`])((?:\\.|(?!\1)[^\\])*)\1/g;

function findOffScaleTailwindTokens(source: string): string[] {
  const hits: string[] = [];
  for (const [, , literal] of source.matchAll(STRING_LITERAL_RE)) {
    for (const rawToken of (literal ?? '').split(/\s+/)) {
      const token = rawToken.split(':').at(-1) ?? '';
      if (TAILWIND_OFF_SCALE.test(token)) hits.push(rawToken);
    }
  }
  return hits;
}

function findHeavyTailwindMonoLiterals(source: string): string[] {
  const hits: string[] = [];
  for (const [, , literal] of source.matchAll(STRING_LITERAL_RE)) {
    const tokens = (literal ?? '').split(/\s+/);
    const hasMono = tokens.includes('font-mono');
    const hasHeavy = tokens.some((token) => /^font-(?:medium|semibold|bold)$/.test(token));
    if (hasMono && hasHeavy) hits.push(literal ?? '');
  }
  return hits;
}

test('tailwind typography scanners detect prohibited class lists and allow scale classes', () => {
  assert.deepEqual(findOffScaleTailwindTokens('className="text-sm font-bold leading-6 tracking-wider"'), ['text-sm', 'font-bold', 'leading-6', 'tracking-wider']);
  assert.deepEqual(findOffScaleTailwindTokens('className="text-caption text-body font-medium leading-normal tracking-tight"'), []);
  assert.deepEqual(findHeavyTailwindMonoLiterals('className="font-mono font-semibold text-body"'), ['font-mono font-semibold text-body']);
  assert.deepEqual(findHeavyTailwindMonoLiterals('className="font-mono font-normal text-body"'), []);
});

test('all text sits on the type scale in one of the two typefaces', () => {
  const offScale: string[] = [];
  for (const entry of getSourceEntries()) {
    if (entry.isCss) {
      for (const match of entry.raw.matchAll(/(?<![\w-])(font-size|font-weight|line-height|letter-spacing|font-family)\s*:\s*([^;}]+?)\s*(?:!important\s*)?[;}]/g)) {
        const [, property, value] = match;
        const isGlyph = property === 'font-size' && /^\d+px$/.test(value!) && /^\s*\/\* glyph \*\//.test(entry.raw.slice(match.index! + match[0].length));
        if (!isGlyph && !TYPE_RULES[property!]!.test(value!)) offScale.push(`${entry.relative}: ${property}: ${value}`);
      }
    }
    if (entry.isTs) {
      for (const rawToken of findOffScaleTailwindTokens(strippedSource(entry))) {
        offScale.push(`${entry.relative}: ${rawToken}`);
      }
    }
  }
  assert.deepEqual(offScale, []);
});

/*
 * The mono role is the platform's monospaced face, which is wider and inkier than the interface
 * face at the same size, and most platforms ship it in 400 and 700 alone, so a 600 lands on full
 * bold. A data value at a reading size is regular and takes its hierarchy from ink and size; a
 * title-sized or larger figure may be medium. Nothing in the mono role is heavier.
 */
test('data values in the mono role stay regular at reading sizes and medium above them', () => {
  const heavy: string[] = [];
  for (const entry of getSourceEntries()) {
    if (entry.isCss) {
      for (const [, selector, body] of entry.raw.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
        if (!body!.includes('var(--font-mono)')) continue;
        const size = /font-size:\s*(?:var\(--text-(\w+)\)|(\d+)px)/.exec(body!);
        const isLarge = Boolean(size?.[2]) || ['title', 'heading', 'figure', 'display'].includes(size?.[1] ?? '');
        const weight = Number(/font-weight:\s*(\d+)/.exec(body!)?.[1] ?? 0);
        if (weight > (isLarge ? 500 : 400)) heavy.push(`${entry.relative}: ${selector!.trim().split('\n').at(-1)} ${weight}`);
      }
    }
    if (entry.isTs) {
      for (const literal of findHeavyTailwindMonoLiterals(strippedSource(entry))) {
        heavy.push(`${entry.relative}: ${literal}`);
      }
    }
  }
  assert.deepEqual(heavy, []);
});

/*
 * Edges are shadows. A neutral 1px stroke that encloses content is the edge shadow's job, so the
 * only ones left are glyphs: a ring drawn as a circle, a colour sample's outline, a table's grid.
 */
const STROKED_GLYPHS = new Set(['.country-flag', '.markdown-body th, .markdown-body td']);

test('nothing encloses content with a neutral border', () => {
  const enclosed: string[] = [];
  for (const entry of getSourceEntries()) {
    if (entry.isCss && entry.raw.includes('border:')) {
      for (const [, prelude, body] of entry.raw.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
        if (!/(?:^|[\s;])border:\s*1px solid var\(--(?:border|border-soft|thread-hairline)\)/.test(body ?? '')) continue;
        const selector = (prelude ?? '').split('*/').at(-1)!.trim().replace(/\s+/g, ' ');
        if (/border-radius:\s*50%/.test(body ?? '') || STROKED_GLYPHS.has(selector)) continue;
        enclosed.push(`${entry.relative}: ${selector}`);
      }
    }
    if (entry.isUiFile) {
      const code = strippedSource(entry);
      if (!code.includes('border')) continue;
      for (const [, , literal] of code.matchAll(/(['"`])((?:\\.|(?!\1)[^\\])*)\1/g)) {
        const tokens = (literal ?? '').trim().split(/\s+/).map((item) => item.split(':').at(-1) ?? '');
        if (!tokens.includes('border')) continue;
        if (tokens.includes('border-dashed') || tokens.includes('rounded-full') || tokens.includes('border-transparent')) continue;
        if (tokens.some((token) => /^border-(?:border|border-soft|hairline)$/.test(token)) || !tokens.some((token) => /^border-(?!0$)/.test(token))) {
          enclosed.push(`${entry.relative}: ${literal}`);
        }
      }
    }
  }
  assert.deepEqual(enclosed, []);
});

/*
 * The surface corner with a plain ground is a card, and a card stands on a rung of the elevation
 * ladder. One without a shadow is a wash that melts into the page or drawer behind it, which is how
 * the drawers' sections lost their edges: they had no border left to convert when borders became
 * shadows. A dashed outline marks an empty slot instead, and the request list, clipped by the slot it
 * slides in, draws its ring on an overlay inside the clip.
 */
const EDGE_INSIDE_CLIP = new Set(['.request-stream']);

test('a card always carries its edge', () => {
  const edgeless: string[] = [];
  for (const entry of getSourceEntries()) {
    if (!entry.isCss) continue;
    for (const [, prelude, body] of strippedSource(entry).matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
      if (!/border-radius:\s*var\(--radius-xl\)\s*;/.test(body!) || !/background:\s*var\(--(?:surface|bg|elevated)\)/.test(body!)) continue;
      if (/box-shadow:(?!\s*none\b)|border:\s*1px dashed/.test(body!)) continue;
      const selector = prelude!.trim();
      if (!EDGE_INSIDE_CLIP.has(selector)) edgeless.push(`${entry.relative}: ${selector}`);
    }
  }
  assert.deepEqual(edgeless, []);
});

/*
 * A custom property nobody declares resolves to nothing, silently: a focus ring that never draws, a
 * hover with no fill. Every `var(--name)` must name a property the console declares - in a
 * stylesheet, or as a `'--name'` the theme projection or a component writes - or one Base UI sets on
 * its own parts. A reference that carries a fallback still counts: the fallback hides a misspelt
 * token in one palette and paints the wrong colour in every other.
 */
const LIBRARY_PROPERTIES = new Set([
  '--anchor-width',
  '--available-height',
  '--transform-origin',
  '--accordion-panel-height',
  '--collapsible-panel-height',
  '--toast-swipe-movement-y',
]);

test('every custom property the console reads is one it declares', () => {
  const declared = new Set(LIBRARY_PROPERTIES);
  const entries = getSourceEntries();
  for (const entry of entries) {
    if (!entry.raw.includes('--')) continue;
    for (const [, name] of entry.raw.matchAll(/(--[a-zA-Z][\w-]*)\s*:/g)) declared.add(name!);
    for (const [, name] of entry.raw.matchAll(/['"`](--[a-zA-Z][\w-]*)['"`]/g)) declared.add(name!);
  }
  const unresolved: string[] = [];
  for (const entry of entries) {
    const text = strippedSource(entry);
    if (!text.includes('var(--')) continue;
    for (const [, name] of text.matchAll(/var\((--[a-zA-Z][\w-]*)/g)) {
      // A name built at run time (`var(--effort-${step})`) is checked by the palette tests instead.
      if (name!.endsWith('-') || declared.has(name!)) continue;
      unresolved.push(`${entry.relative}: ${name}`);
    }
  }
  assert.deepEqual([...new Set(unresolved)], []);
});

/*
 * Reduced motion is one console policy (OMC Settings → Appearance, defaulting to the system), which
 * `motionPreference.ts` publishes as `data-reduced-motion` on the root. A stylesheet that asks the
 * operating system directly keeps animating after the operator turned motion off in the console.
 */
test('stylesheets follow the console reduced-motion policy, not the system query', () => {
  const direct = getSourceEntries()
    .filter((entry) => entry.isCss && /@media[^{]*prefers-reduced-motion/.test(entry.raw))
    .map((entry) => entry.relative);
  assert.deepEqual(direct, []);
});

const DOM_FORWARDING_PRIMITIVES = new Set([
  'Button', 'Input', 'Textarea', 'Checkbox', 'Switch', 'Tag',
  'Select', 'SelectTrigger', 'Combobox', 'AutoComplete', 'NumberInput',
  'TimePicker', 'ColorPicker', 'Slider', 'Segmented', 'ToggleGroup', 'ToggleGroupItem',
  'DropdownMenuTrigger', 'PopoverTrigger', 'DialogTrigger', 'SheetTrigger', 'TabsTrigger',
  'ToolButton', 'HeaderAction', 'RefreshButton', 'CopyButton', 'SecretInput', 'SearchInput',
]);

function isJsxAttrIdentChar(code: number): boolean {
  return (
    (code >= 48 && code <= 57) || // 0-9
    (code >= 65 && code <= 90) || // A-Z
    (code >= 97 && code <= 122) || // a-z
    code === 95 || // _
    code === 36 || // $
    code === 45 // -
  );
}

function isJsxDataTipBoundaryChar(code: number): boolean {
  return isJsxAttrIdentChar(code) || code === 58 || code === 46; // : or .
}

function hasAnotherSlashOnLine(src: string, index: number): boolean {
  for (let i = index + 1; i < src.length; i += 1) {
    const ch = src.charCodeAt(i);
    if (ch === 10 || ch === 13 || ch === 0x2028 || ch === 0x2029) return false;
    if (ch === 47) return true;
  }
  return false;
}

/**
 * Conservative JSX opening-tag pre-filter. Returns `false` only when a file is proven to have
 * neither a `title` attribute on a checked tag nor an orphan `data-tip-overflow`; any candidate
 * match or lexically ambiguous construct (regex literal inside an expression, comment after `<`,
 * unclosed delimiter) returns `true` so TypeScript's TSX parser decides with full AST fidelity.
 */
function needsJsxAstCheck(src: string): boolean {
  const hasTipOverflow = src.includes('data-tip-overflow');
  const hasTitle = /\btitle\b/.test(src);
  if (!hasTipOverflow && !hasTitle) return false;
  if (/<\s*\/[/*]/.test(src)) return true;

  const tagRe = /<\s*([\p{ID_Start}_$][\p{ID_Continue}$.:-]*)(?=[\s</{])/gu;
  let match: RegExpExecArray | null;
  while ((match = tagRe.exec(src)) !== null) {
    const tag = match[1]!;
    const afterTag = match.index + match[0].length;
    if (src.charCodeAt(afterTag) === 47 && src.charCodeAt(afterTag + 1) === 62) continue;

    const isTargetForTitle =
      hasTitle && ((/^[a-z]/.test(tag) && tag !== 'iframe') || DOM_FORWARDING_PRIMITIVES.has(tag));
    if (!isTargetForTitle && !hasTipOverflow) continue;

    let i = afterTag;
    const len = src.length;

    // Optional TypeScript generic type arguments immediately after the tag name (`<Select<T> ...>`).
    if (src.charCodeAt(i) === 60) {
      let angleDepth = 1;
      i += 1;
      while (i < len && angleDepth > 0) {
        const ch = src.charCodeAt(i);
        if (ch === 34 || ch === 39) {
          const quote = ch;
          i += 1;
          let closed = false;
          while (i < len) {
            const c = src.charCodeAt(i);
            if (c === 92) { i += 2; continue; }
            if (c === quote) { i += 1; closed = true; break; }
            i += 1;
          }
          if (!closed) return true;
          continue;
        }
        if (ch === 47 && src.charCodeAt(i + 1) === 47) {
          const nl = src.indexOf('\n', i + 2);
          i = nl === -1 ? len : nl + 1;
          continue;
        }
        if (ch === 47 && src.charCodeAt(i + 1) === 42) {
          const end = src.indexOf('*/', i + 2);
          if (end === -1) return true;
          i = end + 2;
          continue;
        }
        if (ch === 96) return true;
        if (ch === 60) { angleDepth += 1; i += 1; continue; }
        if (ch === 62) {
          if (src.charCodeAt(i - 1) === 61) { i += 1; continue; } // arrow type `=>`
          angleDepth -= 1;
          i += 1;
          continue;
        }
        i += 1;
      }
      if (angleDepth !== 0) return true;
    }

    const braceStack: Array<'expr' | 'tpl'> = [];
    let sawTitleAttr = false;
    let sawTipOverflow = false;
    let sawTip = false;

    while (i < len) {
      const ch = src.charCodeAt(i);
      if (ch === 47 && src.charCodeAt(i + 1) === 47) {
        const nl = src.indexOf('\n', i + 2);
        i = nl === -1 ? len : nl + 1;
        continue;
      }
      if (ch === 47 && src.charCodeAt(i + 1) === 42) {
        const end = src.indexOf('*/', i + 2);
        if (end === -1) return true;
        i = end + 2;
        continue;
      }
      // Inside `{...}`, any regex literal must close on the same line (ECMAScript grammar).
      // Bail to the TS AST if another `/` exists on this line so regexes containing quotes or
      // braces can never desynchronize scanning; plain single-slash divisions stay fast.
      if (
        ch === 47 &&
        braceStack.length > 0 &&
        src.charCodeAt(i + 1) !== 62 &&
        src.charCodeAt(i - 1) !== 60 &&
        hasAnotherSlashOnLine(src, i)
      ) {
        return true;
      }
      if (ch === 34 || ch === 39) {
        const quote = ch;
        i += 1;
        let closed = false;
        while (i < len) {
          const c = src.charCodeAt(i);
          if (c === 92) { i += 2; continue; }
          if (c === quote) { i += 1; closed = true; break; }
          i += 1;
        }
        if (!closed) return true;
        continue;
      }
      if (ch === 96) {
        i += 1;
        let ended = false;
        while (i < len) {
          const c = src.charCodeAt(i);
          if (c === 92) { i += 2; continue; }
          if (c === 36 && src.charCodeAt(i + 1) === 123) {
            braceStack.push('tpl');
            i += 2;
            ended = true;
            break;
          }
          if (c === 96) { i += 1; ended = true; break; }
          i += 1;
        }
        if (!ended) return true;
        continue;
      }
      if (ch === 123) {
        braceStack.push('expr');
        i += 1;
        continue;
      }
      if (ch === 125) {
        if (braceStack.length === 0) break;
        const top = braceStack.pop();
        i += 1;
        if (top === 'tpl') {
          let ended = false;
          while (i < len) {
            const c = src.charCodeAt(i);
            if (c === 92) { i += 2; continue; }
            if (c === 36 && src.charCodeAt(i + 1) === 123) {
              braceStack.push('tpl');
              i += 2;
              ended = true;
              break;
            }
            if (c === 96) { i += 1; ended = true; break; }
            i += 1;
          }
          if (!ended) return true;
        }
        continue;
      }
      if (braceStack.length === 0) {
        // `;`, `,`, `)`, `]` cannot appear at top-level JSX attribute position;
        // seeing one means `<name` was a JS comparison (`a < b`) rather than a JSX tag.
        if (ch === 59 || ch === 44 || ch === 41 || ch === 93) break;
        if (ch === 60) return true;
        if (ch === 62) break;
        if (isTargetForTitle && ch === 116 && src.startsWith('title', i)) {
          const prev = i > 0 ? src.charCodeAt(i - 1) : 0;
          const next = i + 5 < len ? src.charCodeAt(i + 5) : 0;
          if (prev >= 128 || next >= 128) return true;
          if (!isJsxAttrIdentChar(prev) && !isJsxAttrIdentChar(next)) sawTitleAttr = true;
        } else if (hasTipOverflow && ch === 100 && src.startsWith('data-tip', i)) {
          const prev = i > 0 ? src.charCodeAt(i - 1) : 0;
          if (prev >= 128) return true;
          if (!isJsxDataTipBoundaryChar(prev)) {
            if (src.startsWith('data-tip-overflow', i)) {
              const next = i + 17 < len ? src.charCodeAt(i + 17) : 0;
              if (next >= 128) return true;
              if (!isJsxDataTipBoundaryChar(next)) sawTipOverflow = true;
            } else {
              const next = i + 8 < len ? src.charCodeAt(i + 8) : 0;
              if (next >= 128) return true;
              if (!isJsxDataTipBoundaryChar(next)) sawTip = true;
            }
          }
        }
      }
      i += 1;
    }
    if (sawTitleAttr || (sawTipOverflow && !sawTip)) return true;
  }
  return false;
}

function inspectJsxTitleAndTipViolations(file: string, relative: string, src: string): {
  rawTitles: string[];
  orphanOverflowTips: string[];
} {
  if (!needsJsxAstCheck(src)) return { rawTitles: [], orphanOverflowTips: [] };

  const rawTitles: string[] = [];
  const orphanOverflowTips: string[] = [];
  const sf = ts.createSourceFile(file, src, ts.ScriptTarget.Latest, false, ts.ScriptKind.TSX);
  const visit = (node: ts.Node) => {
    if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
      const tag = ts.isIdentifier(node.tagName) ? node.tagName.text : node.tagName.getText(sf);
      const isIntrinsic = /^[a-z]/.test(tag) && tag !== 'iframe';
      const attrNames = new Set<string>();
      for (const prop of node.attributes.properties) {
        if (!ts.isJsxAttribute(prop)) continue;
        const attrName = ts.isIdentifier(prop.name) ? prop.name.text : prop.name.getText(sf);
        attrNames.add(attrName);
        if (attrName === 'title' && (isIntrinsic || DOM_FORWARDING_PRIMITIVES.has(tag))) {
          const { line } = sf.getLineAndCharacterOfPosition(prop.getStart(sf));
          rawTitles.push(`${relative}:${line + 1} <${tag} title=...>`);
        }
      }
      if (attrNames.has('data-tip-overflow') && !attrNames.has('data-tip')) {
        const { line } = sf.getLineAndCharacterOfPosition(node.getStart(sf));
        orphanOverflowTips.push(`${relative}:${line + 1} <${tag} data-tip-overflow>`);
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(sf);
  return { rawTitles, orphanOverflowTips };
}

test('no JSX intrinsic or DOM-forwarding primitive uses a raw browser title attribute or orphan data-tip-overflow', () => {
  const rawTitles: string[] = [];
  const orphanOverflowTips: string[] = [];
  for (const entry of getSourceEntries()) {
    if (!entry.isTsx) continue;
    const found = inspectJsxTitleAndTipViolations(entry.file, entry.relative, entry.raw);
    rawTitles.push(...found.rawTitles);
    orphanOverflowTips.push(...found.orphanOverflowTips);
  }
  assert.deepEqual(rawTitles, []);
  assert.deepEqual(orphanOverflowTips, []);
});

test('JSX title and overflow-tip pre-filter preserves exact AST detection on edge cases', () => {
  const badSamples: Array<{ name: string; src: string; expectedTitles: number; expectedOrphans: number }> = [
    { name: 'intrinsic string title', src: 'export const A = () => <div title="raw" />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'boolean title attribute', src: 'export const A = () => <span title />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'whitespace after lt', src: 'export const A = () => < div title="raw" />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'whitespace and comment after lt', src: 'export const A = () => < /*c*/div title="raw" />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'comment after tag', src: 'export const A = () => <div/*c*/title="raw" />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'adjacent spread before title', src: 'export const A = (p: Record<string, unknown>) => <div{...p} title="raw" />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'primitive generic arrow', src: 'export const A = () => <Select<(v: string) => void> title="raw" />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'template expr before title', src: 'export const A = ({ b }: { b: number }) => <div className={`a ${b > 1 ? "c" : "d"}`} title="raw" />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'regex with quote before title', src: 'export const A = () => <Button onClick={() => /"/.test("x")} title="raw" />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'nested intrinsic inside prop', src: 'export const A = () => <AppModal title="ok" header={<div title="raw" />} />;', expectedTitles: 1, expectedOrphans: 0 },
    { name: 'orphan data-tip-overflow', src: 'export const A = () => <span data-tip-overflow />;', expectedTitles: 0, expectedOrphans: 1 },
    { name: 'adjacent spread before orphan tip', src: 'export const A = (p: Record<string, unknown>) => <span{...p} data-tip-overflow />;', expectedTitles: 0, expectedOrphans: 1 },
    { name: 'underscore-prefixed component orphan tip', src: 'export const A = () => <_Button data-tip-overflow />;', expectedTitles: 0, expectedOrphans: 1 },
    { name: 'dollar-prefixed component orphan tip', src: 'export const A = () => <$Slot data-tip-overflow />;', expectedTitles: 0, expectedOrphans: 1 },
    { name: 'similar data-tip prefix does not satisfy data-tip', src: 'export const A = () => <span data-tip-overflow data-tip-extra="x" />;', expectedTitles: 0, expectedOrphans: 1 },
    { name: 'unicode continuation does not satisfy data-tip', src: 'export const A = () => <span data-tip-overflow data-tipé="label" />;', expectedTitles: 0, expectedOrphans: 1 },
  ];
  for (const sample of badSamples) {
    const found = inspectJsxTitleAndTipViolations('sample.tsx', 'sample.tsx', sample.src);
    assert.equal(found.rawTitles.length, sample.expectedTitles, `${sample.name} titles`);
    assert.equal(found.orphanOverflowTips.length, sample.expectedOrphans, `${sample.name} orphans`);
  }

  const okSamples = [
    'export const A = () => <iframe title="allowed" />;',
    'export const A = () => <AppModal title="allowed" />;',
    'export const A = () => <span data-tip="label" data-tip-overflow />;',
  ];
  for (const src of okSamples) {
    const found = inspectJsxTitleAndTipViolations('ok.tsx', 'ok.tsx', src);
    assert.deepEqual(found, { rawTitles: [], orphanOverflowTips: [] }, src);
  }
});

test('no retired Ant Design, rc-component, dayjs or ECharts packages or selectors remain', () => {
  const repoRoot = path.resolve(sourceRoot, '../../..');
  const retiredPkg = /^(?:antd|@ant-design\/.+|@rc-component\/.+|rc-.+|dayjs|echarts)$/;
  const foundPackages: string[] = [];
  for (const manifestPath of ['package.json', 'apps/web/package.json']) {
    const manifest = JSON.parse(readFileSync(path.join(repoRoot, manifestPath), 'utf8')) as {
      dependencies?: Record<string, string>;
      devDependencies?: Record<string, string>;
    };
    for (const name of [...Object.keys(manifest.dependencies ?? {}), ...Object.keys(manifest.devDependencies ?? {})]) {
      if (retiredPkg.test(name)) foundPackages.push(`${manifestPath}: ${name}`);
    }
  }
  assert.deepEqual(foundPackages, []);

  const legacySelectors: string[] = [];
  for (const entry of getSourceEntries()) {
    const text = strippedSource(entry);
    if (/(?:\.ant-[a-z]|\banticon\b|--rc-virtual-list|\.rc-virtual-list)/.test(text)) {
      legacySelectors.push(entry.relative);
    }
  }
  assert.deepEqual(legacySelectors, []);
});

test('foldable panels, Collapse variants, and payload builder do not clip edge shadows or focus rings', () => {
  const indexCss = readStrippedSource('index.css');
  const foldCss = readStrippedSource('shared/components/common/Fold.module.css');
  const configCss = readStrippedSource('features/config/components/config.css');
  const agentCss = readStrippedSource('features/agent/AgentPage.module.css');
  const accordionTsx = readStrippedSource('shared/components/ui/accordion.tsx');
  const collapseTsx = readStrippedSource('shared/components/common/Collapse.tsx');
  const payloadEditorTsx = readStrippedSource('features/config/components/PayloadRulesEditor.tsx');
  const configPanelTsx = readStrippedSource('features/config/components/ConfigGroupPanel.tsx');

  assert.match(indexCss, /\.omc-fold-panel\[data-open\]:not\(\[data-starting-style\]\):not\(\[data-ending-style\]\)\s*\{[^}]*overflow:\s*visible\s*;/);
  assert.match(foldCss, /\.fold\[data-open\]\s*>\s*\.fold-inner\s*\{[^}]*overflow:\s*visible\s*;/);
  assert.match(foldCss, /--fold-bleed:/);
  assert.match(agentCss, /\.fold\[data-open\]\s*>\s*\.fold-inner\s*\{[^}]*overflow:\s*visible\s*;/);
  assert.match(agentCss, /--fold-bleed:/);
  assert.match(configCss, /\.payload-collapse\s*\{[^}]*overflow:\s*visible\s*;/);
  assert.match(configCss, /\.payload-collapse\s*>\s*\[data-slot="accordion-item"\]\s*\{[^}]*overflow:\s*visible\s*;/);

  // Accordion primitives and Collapse never apply overflow-hidden to outer shadow-bearing accordion roots or card items.
  const accordionRootClassExpr =
    collapseTsx.match(/<Accordion\b[\s\S]*?\bclassName=\{([\s\S]*?)\}\s*>/)?.[1] ?? '';
  const accordionItemClassExpr =
    collapseTsx.match(/<AccordionItem\b[\s\S]*?\bclassName=\{([\s\S]*?)\}\s*>/)?.[1] ?? '';
  assert.equal(/\boverflow-hidden\b/.test(accordionTsx), false);
  assert.ok(accordionRootClassExpr.length > 0);
  assert.ok(accordionItemClassExpr.length > 0);
  assert.equal(/\boverflow-hidden\b/.test(accordionRootClassExpr), false);
  assert.equal(/\boverflow-hidden\b/.test(accordionItemClassExpr), false);
  assert.match(payloadEditorTsx, /<Collapse[\s\S]*?\bclassName="payload-collapse"/);

  // The payload-builder wrapper does not nest inside a clipping .settings-group shell.
  const payloadBranch = configPanelTsx.match(/group\.variant === 'payload-builder'[\s\S]*?return\s*\([\s\S]*?\);\s*\}/)?.[0] ?? '';
  assert.ok(payloadBranch.length > 0);
  assert.match(payloadBranch, /className="payload-builder-group"/);
  assert.equal(/settings-group(?!-head)/.test(payloadBranch), false);

  // Toast item lists sit inside the toast's scrollable body on an elevated surface, so they use an
  // inset well on a recessed surface fill rather than an outset edge shadow that scroll clipping cuts off.
  const toastReportRule = indexCss.match(/\.omc-toast-report\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.ok(toastReportRule.length > 0);
  assert.doesNotMatch(toastReportRule, /\boverflow(?:-y)?:\s*(?:auto|scroll|hidden)\b/);

  const toastItemsRule = indexCss.match(/\.omc-toast-items\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.ok(toastItemsRule.length > 0);
  assert.match(toastItemsRule, /\bbackground:\s*var\(--surface\)\s*;/);
  assert.match(toastItemsRule, /\bbox-shadow:\s*var\(--shadow-well\)\s*;/);
  assert.doesNotMatch(toastItemsRule, /\b--shadow-edge\b/);
});

/*
 * Paint containment (`content-visibility: auto`, `contain: paint|strict|content`) clips all
 * descendant painting strictly to the element's padding-box, silently slicing off the outset 1px
 * `--shadow-edge` / `--shadow-selected` / `--shadow-focus` rings of any child card flush with its
 * edges (the exact failure mode that repeatedly clipped `.settings-group` and
 * `.provider-list-panel`). Every stylesheet rule activating paint containment is therefore gated
 * behind an explicit leaf-surface allowlist and paired with the runtime `auditShadowClipping`
 * browser check.
 */
const ALLOWED_PAINT_CONTAINMENT = new Set([
  // Sidebar rail; `.app-body` carries `isolation: isolate` so the panel's leading ring paints above it.
  'index.css :: .app-sider',
  // Virtualized request stream viewport inside `.request-stream`; rows paint flat zebra bands.
  'features/usage/components/RequestVirtualList.css :: .request-list',
  // Leaf `<EntityCard>` surfaces below the initial fold; each owns its own box-shadow with 12–14px inner padding.
  'features/oauth/CredentialCards.module.css :: .card:is(.cards *):nth-child(n + 7)',
]);

function findPaintContainmentSelectors(css: string): string[] {
  const hits: string[] = [];
  for (const [, selectors, body] of css.matchAll(/(?<=^|[{}])\s*([^{}@]+?)\s*\{([^{}]*)\}/g)) {
    const hasAutoVisibility = /\bcontent-visibility\s*:\s*auto\b/.test(body ?? '');
    const hasPaintContain = /\bcontain\s*:\s*[^;]*\b(?:paint|strict|content)\b/.test(body ?? '');
    if (!hasAutoVisibility && !hasPaintContain) continue;
    hits.push((selectors ?? '').trim().replace(/\s+/g, ' '));
  }
  return hits;
}

test('paint containment and scrollable card containers never clip descendant outset shadows', () => {
  // Verify the CSS scanner detects every paint-containment spelling and ignores layout/style-only containment.
  assert.deepEqual(
    findPaintContainmentSelectors(`
      .wrapper { content-visibility: auto; contain-intrinsic-size: auto 260px; }
      .painted { contain: layout style paint; }
      .strict { contain: strict; }
      .content { contain: content; }
      .safe-layout { contain: layout style; }
      .safe-size { contain: layout style size; }
      .hidden-route { content-visibility: hidden; }
    `),
    ['.wrapper', '.painted', '.strict', '.content'],
  );

  const unexpected: string[] = [];
  for (const entry of getSourceEntries().filter((candidate) => candidate.isCss)) {
    const normalizedPath = entry.relative.split(path.sep).join('/');
    for (const selector of findPaintContainmentSelectors(strippedSource(entry))) {
      const key = `${normalizedPath} :: ${selector}`;
      if (!ALLOWED_PAINT_CONTAINMENT.has(key)) unexpected.push(key);
    }
  }
  assert.deepEqual(
    unexpected,
    [],
    `Unexpected paint containment (clips descendant outset --shadow-* rings): ${unexpected.join(', ')}`,
  );

  // Regression guards for fixed wrapper and scrollable-card shadow clipping sites.
  const indexCss = readStrippedSource('index.css');
  const dashboardCss = readStrippedSource('features/dashboard/components/dashboard.css');
  const agentCss = readStrippedSource('features/agent/AgentPage.module.css');
  const insightsCss = readStrippedSource('features/insights/insights.module.css');
  const iconLibraryCss = readStrippedSource('shared/components/CustomIconLibrary.module.css');
  const requestListCss = readStrippedSource('features/usage/components/RequestList.css');

  assert.doesNotMatch(indexCss, /\.settings-section[^{]*\{[^}]*(?:content-visibility:\s*auto|contain:\s*[^;]*\b(?:paint|strict|content)\b)/);
  assert.doesNotMatch(dashboardCss, /\.(?:dashboard-providers-section|heatmap-panel|credential-quota-panel)[^{]*\{[^}]*(?:content-visibility:\s*auto|contain:\s*[^;]*\b(?:paint|strict|content)\b)/);

  const questionBodyRule = agentCss.match(/\.question-body\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(questionBodyRule, /(?:^|[;\s])--question-bleed:\s*[1-9]\d*px\s*;/);
  assert.match(questionBodyRule, /\boverflow-y:\s*auto\s*;/);
  assert.match(questionBodyRule, /\bpadding:\s*[^;]*var\(--question-bleed\)/);

  const rankingExpandedRule = insightsCss.match(/\.ranking-list-expanded\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(rankingExpandedRule, /\boverflow-y:\s*auto\s*;/);
  assert.match(rankingExpandedRule, /\bpadding:\s*[1-9]\d*px\s+[1-9]\d*px\s+[1-9]\d*px\s*;/);

  const iconEditorBodyRule = iconLibraryCss.match(/\.editor-body\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(iconEditorBodyRule, /\boverflow-y:\s*auto\s*;/);
  assert.match(iconEditorBodyRule, /\bpadding:\s*[1-9]\d*px\s+[1-9]\d*px\s+[1-9]\d*px\s*;/);

  const requestHeaderRule = requestListCss.match(/\.request-table-header\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(requestHeaderRule, /\bbox-shadow:\s*inset 0 -1px 0 var\(--edge-ring\),\s*var\(--edge-drop\)\s*;/);
});

test('no retired input-wrapper slot selectors remain and alignment invariants hold', () => {
  const retiredInputWrapper: string[] = [];
  for (const entry of getSourceEntries()) {
    const text = strippedSource(entry);
    if (/\[\s*data-slot\s*[~|^$*]?=\s*(?:['"`]input-wrapper['"`]|input-wrapper)(?:\s+[is])?\s*\]/i.test(text)) {
      retiredInputWrapper.push(entry.relative);
    }
  }
  assert.deepEqual(retiredInputWrapper, []);

  const indexCss = readStrippedSource('index.css');
  const dashboardCss = readStrippedSource('features/dashboard/components/dashboard.css');

  assert.match(
    indexCss,
    /\.setting-control\s+:is\(\[data-slot="combobox-trigger"\],\s*\[data-slot="combobox-inline-tags"\]\)\s*\{[^}]*height:\s*auto;/,
  );
  assert.match(
    indexCss,
    /\.setting-row:has\(:is\(\.string-map-editor,\s*\.pattern-rules-editor,\s*\.ice-servers-editor\)\.has-rows\)\s*\{[^}]*grid-template-columns:\s*minmax\(0,\s*1fr\);/,
  );
  assert.match(
    indexCss,
    /\[data-slot="panel"\]:has\(>\s*\[data-slot="panel-body"\]\s*>\s*\.empty-state:only-child\)\s*>\s*\[data-slot="panel-body"\]/,
  );
  assert.match(dashboardCss, /\.model-trend-legend\s*\{\s*margin:\s*0 0 8px;/);
  assert.match(dashboardCss, /\.heatmap-head,\s*\.quota-head\s*\{\s*min-height:\s*28px;/);
  assert.match(
    dashboardCss,
    /\.model-trend-card:has\(\.model-view-toggle\)\s*\[data-slot="panel-head"\]\s*\{[^}]*padding-block:\s*8px;/,
  );
});

test('chip primitives keep unified breathing room, centered icons, and unclipped status labels', () => {
  const indexCss = readStrippedSource('index.css');
  const glyphCss = readStrippedSource('shared/components/common/GlyphBadge.module.css');
  const prefixCss = readStrippedSource('features/apiConnections/components/ApiConnectionTable.module.css');
  const requestListCss = readStrippedSource('features/usage/components/RequestList.css');

  // Small chips share a 20px box with 7px inline padding so 12px UI/CJK text and icons have room.
  assert.match(indexCss, /\.tag\.is-small\s*\{[^}]*height:\s*20px;[^}]*padding:\s*0 7px;/);
  assert.match(indexCss, /\.status-label\.is-small\s*\{[^}]*height:\s*20px;/);
  assert.match(indexCss, /\.status-label\.is-chip\.is-small\s*\{[^}]*padding-inline:\s*7px;/);
  assert.match(indexCss, /\.omc-notice-label\s*\{[^}]*height:\s*20px;[^}]*padding:\s*0 7px;/);
  assert.match(indexCss, /\.demo-chip\s*\{[^}]*height:\s*20px;[^}]*padding:\s*0 7px;/);
  assert.match(glyphCss, /\.badge\s*\{[^}]*height:\s*20px;[^}]*padding:\s*0 7px;/);
  assert.match(prefixCss, /\.prefix-chip\s*\{[^}]*display:\s*inline-flex;[^}]*align-items:\s*center;[^}]*height:\s*20px;/);
  assert.match(requestListCss, /\.req-result-pill\s*\{[^}]*height:\s*20px;[^}]*padding:\s*calc\(\(20px - 1\.25em\) \/ 2\) 7px;/);

  // Chip icons center inside the flex container and stay capped inside the chip's inner height.
  assert.match(indexCss, /\.tag-icon\s*\{[^}]*align-items:\s*center;[^}]*justify-content:\s*center;/);
  assert.match(indexCss, /\.tag-icon\s*>\s*:is\(img,\s*svg,\s*\[data-remote-image\]\)\s*\{[^}]*max-height:\s*14px;/);
  assert.match(indexCss, /\.tag\.is-small\s+\.tag-icon\s*>\s*:is\(img,\s*svg,\s*\[data-remote-image\]\)\s*\{[^}]*max-height:\s*12px;/);

  // StatusLabel's ellipsizing text span and Combobox's chip LineSlot keep descender headroom inside overflow: hidden.
  assert.match(indexCss, /\.status-label-text\s*\{[^}]*overflow:\s*hidden;[^}]*line-height:\s*var\(--leading-tight\);/);
  const comboboxTsx = readStrippedSource('shared/components/ui/combobox.tsx');
  assert.equal((comboboxTsx.match(/<LineSlot className="leading-tight">\{renderChipLabel\(val\)\}<\/LineSlot>/g) ?? []).length, 2);

  // Secondary destructive buttons share the calm `--shadow-control` secondary material at rest and
  // reveal the WCAG-AA danger wash/ink when approached or open, never a bespoke red outline ring.
  const buttonTsx = readStrippedSource('shared/components/ui/button.tsx');
  const destructiveSecondary = buttonTsx.match(/'destructive-secondary':\s*\n?\s*'([^']+)'/)?.[1] ?? '';
  assert.ok(destructiveSecondary.length > 0);
  assert.match(destructiveSecondary, /\bbg-secondary\b/);
  assert.match(destructiveSecondary, /\bshadow-control\b/);
  assert.match(destructiveSecondary, /\bhover:enabled:bg-danger-wash\b/);
  assert.match(destructiveSecondary, /\bhover:enabled:text-danger-ink\b/);
  assert.match(destructiveSecondary, /\bdata-\[popup-open\]:bg-danger-wash\b/);
  assert.doesNotMatch(destructiveSecondary, /shadow-\[/);

  // `--color-danger-ink` over `--color-danger-wash` and `--color-danger-wash-active` clears WCAG AA
  // (>= 4.5:1) on bg, surface, and elevated grounds across every built-in palette.
  const dangerInkShare = Number(/--color-danger-ink:\s*color-mix\(in srgb,\s*var\(--danger\)\s*(\d+)%,\s*var\(--fg\)\);/.exec(indexCss)?.[1]);
  const dangerWashPct = Number(/--color-danger-wash:\s*color-mix\(in srgb,\s*var\(--danger\)\s*(\d+)%,\s*transparent\);/.exec(indexCss)?.[1]);
  const dangerActivePct = Number(/--color-danger-wash-active:\s*color-mix\(in srgb,\s*var\(--danger\)\s*(\d+)%,\s*transparent\);/.exec(indexCss)?.[1]);
  assert.ok(dangerInkShare > 0 && dangerWashPct > 0 && dangerActivePct > 0);
  const contrastFloor = CONTRAST_FLOORS.text ?? 4.5;
  for (const definition of BUILT_IN_PALETTES) {
    const { palette } = resolvedBuiltInPalette(definition.id);
    const ink = mixSrgb(palette.danger, palette.fg, (100 - dangerInkShare) / 100);
    for (const [groundName, ground] of [['bg', palette.bg], ['surface', palette.surface], ['elevated', palette.elevated]] as const) {
      for (const pct of [dangerWashPct, dangerActivePct]) {
        const wash = mixSrgb(ground, palette.danger, pct / 100);
        const ratio = contrastRatio(ink, wash);
        assert.ok(ratio >= contrastFloor, `${definition.id} danger button on ${groundName} @${pct}% (${ratio.toFixed(2)}) < ${contrastFloor}`);
      }
    }
  }

  // Code elements follow the operator-configured `--font-mono` role rather than the browser UA fallback.
  assert.match(indexCss, /code,\s*kbd,\s*samp,\s*pre\s*\{\s*font-family:\s*var\(--font-mono\);\s*\}/);

  // Human-facing dates, chart ticks, UI counts and generic definition values stay in the interface
  // face with `tabular-nums`; `--font-mono` is reserved for code and machine-parsed identifiers.
  assert.match(indexCss, /time\s*\{\s*font-variant-numeric:\s*tabular-nums;\s*\}/);
  assert.match(indexCss, /\.recharts-cartesian-axis-tick-value\s*\{\s*font-variant-numeric:\s*tabular-nums;\s*\}/);
  for (const selector of ['.count', '.section-head-count', '.selection-bar-count', '.header-star-count', '.fact-list dd']) {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const rule = new RegExp(`${escaped}\\s*\\{([^}]*)\\}`).exec(indexCss);
    assert.ok(rule, `expected ${selector} rule in index.css`);
    assert.match(rule[1]!, /font-variant-numeric:\s*tabular-nums;/, `${selector} should align digits with tabular-nums`);
    assert.doesNotMatch(rule[1]!, /var\(--font-mono\)/, `${selector} should use the interface face rather than --font-mono`);
  }
  for (const [file, selector] of [
    ['shared/components/common/StatTiles.module.css', '.stat-tile-value'],
    ['features/dashboard/components/dashboard.css', '.tile-value'],
  ] as const) {
    const css = readStrippedSource(file);
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    const rule = new RegExp(`${escaped}\\s*\\{([^}]*)\\}`).exec(css);
    assert.ok(rule, `expected ${selector} rule in ${file}`);
    assert.match(rule[1]!, /font-variant-numeric:\s*tabular-nums;/, `${selector} in ${file} should use tabular-nums`);
    assert.doesNotMatch(rule[1]!, /var\(--font-mono\)/, `${selector} in ${file} should use the interface face rather than --font-mono`);
  }
});

/*
 * A word beside a glyph (or centred inside a compact chip, button or tab) centres by its cap band,
 * not by its font's ascent and descent. On Windows, Segoe UI / Segoe UI Variable allocates 776/2048
 * units above the cap line vs 514/2048 below the baseline, whereas macOS SF Pro is nearly symmetric
 * (507 vs 494), so untrimmed labels look centred on macOS while sitting visibly low on Windows.
 * `text-box` trims that half-leading; every shared primitive normalises and trims its label slots
 * regardless of child shape, and clipped labels recover symmetric descender room under `@supports`.
 */
test('a label beside a glyph trims its half-leading so the word centres on the control', () => {
  const indexCss = readStrippedSource('index.css');
  assert.match(indexCss, /@layer\s+components\s*\{\s*\.glyph-label\s*\{\s*display:\s*inline-block;\s*\}\s*\}/);
  assert.match(indexCss, /@layer\s+components\s*\{\s*\.glyph-lead\s*\{[^}]*height:\s*1lh;/);
  assert.match(indexCss, /\.glyph-label\s*\{\s*text-box:\s*trim-both\s+cap\s+alphabetic;/);
  assert.match(indexCss, /\.panel-title\.is-wrapping\s+\.panel-title-main\s*\{[^}]*align-items:\s*flex-start;/);
  assert.match(indexCss, /\.panel-title\.is-wrapping\s+\.panel-title-text\s*\{[^}]*overflow:\s*visible;/);
  // Shared single-line primitives trim direct non-glyph children automatically even when callers
  // pass child spans beside inline marks (e.g. `<Tag><LobeIcon /><span>…</span></Tag>`).
  assert.match(indexCss, /\.tag\s*>\s*:not\([^)]*\.tag-icon[^)]*\)[\s\S]*?text-box:\s*trim-both\s+cap\s+alphabetic;/);
  assert.match(indexCss, /\[data-slot="button"\]:not\(\[data-icon-only\]\)\s*>\s*:not\([^)]*\[data-slot="button-icon"\][^)]*\)[\s\S]*?text-box:\s*trim-both\s+cap\s+alphabetic;/);
  assert.match(indexCss, /\[data-slot="tabs-trigger"\]\s*>\s*:not\([^)]*\)[\s\S]*?text-box:\s*trim-both\s+cap\s+alphabetic;/);
  assert.match(indexCss, /\[data-slot="toggle-group-item"\]\s*>\s*:not\([^)]*\)[\s\S]*?text-box:\s*trim-both\s+cap\s+alphabetic;/);
  // StatusLabel centres its pip and trimmed text on the same centre line instead of relying on
  // baseline + calc() padding, which drops text low on Windows Segoe UI.
  assert.match(indexCss, /\.status-label\s*\{[^}]*align-items:\s*center;/);
  assert.match(indexCss, /\.status-label-text\s*\{[^}]*text-box:\s*trim-both\s+cap\s+alphabetic;/);
  assert.match(indexCss, /\.count\s*\{[^}]*text-box:\s*trim-both\s+cap\s+alphabetic;/);

  // Trimming ends the box at the baseline, so clipped labels recover symmetric descender room;
  // guarded by `@supports` so browsers without `text-box` never bloat untrimmed line boxes.
  const supportsClipped = /@supports\s*\(\s*text-box:\s*trim-both\s+cap\s+alphabetic\s*\)\s*\{([\s\S]*?)\n\}/.exec(indexCss)?.[1] ?? '';
  assert.match(supportsClipped, /\.glyph-lead\s*\{\s*height:\s*1cap;\s*\}/);
  assert.match(supportsClipped, /\.glyph-label\.is-clipped/);
  assert.match(supportsClipped, /\.glyph-label\.truncate/);
  assert.match(supportsClipped, /\.status-label-text/);
  assert.match(supportsClipped, /\.selection-bar-note/);
  assert.match(supportsClipped, /padding-block:\s*[\d.]+em;/);
  // Symmetric, so the room for a descender or an accent never moves the word off the middle.
  assert.doesNotMatch(supportsClipped, /padding-(?:top|bottom|block-start|block-end)/);

  // System Information uses `PanelTitle wrap` instead of overriding `.panel-title` or
  // `[data-slot="panel-head"]` to `align-items: flex-start`, which shifted icons above titles.
  const panelTitleTsx = readStrippedSource('shared/components/common/PanelTitle.tsx');
  assert.match(panelTitleTsx, /cn\('panel-title',\s*wrap && 'is-wrapping'\)/);
  assert.match(panelTitleTsx, /cn\('panel-title-icon',\s*wrap && 'glyph-lead'\)/);
  assert.match(panelTitleTsx, /cn\('panel-title-text glyph-label',\s*!wrap && 'is-clipped'\)/);
  const systemCss = readStrippedSource('features/system/SystemPage.module.css');
  assert.doesNotMatch(systemCss, /:global\(\.panel-title-main\)/);
  assert.doesNotMatch(systemCss, /:global\(\[data-slot="panel-head"\]\)/);
  assert.doesNotMatch(readStrippedSource('features/system/SystemPage/DatabaseBackups.module.css'), /\.keep-safe\s*\{[^}]*align-items:\s*baseline;/);

  const appliesTheLabel = {
    'shared/components/ui/button.tsx': /lineSlotChildren\(effectiveChildren,\s*'glyph-label'\)/,
    'shared/components/ui/line-slot.tsx': /className=\{wrapClassName\}>\{content\}<\/span>/,
    'shared/components/ui/segmented.tsx': /glyph-label/,
    'shared/components/ui/dropdown-menu.tsx': /glyph-label/,
    'shared/components/ui/tabs.tsx': /lineSlotChildren\(children,\s*'glyph-label'\)/,
    'shared/components/ui/toggle-group.tsx': /lineSlotChildren\(children,\s*'glyph-label'\)/,
    'shared/components/ui/accordion.tsx': /glyph-label is-clipped/,
    'shared/components/ui/combobox.tsx': /glyph-label is-clipped/,
    'shared/components/common/HeaderAction.tsx': /lineSlotChildren\(children,/,
    'shared/components/common/Tag.tsx': /lineSlotChildren\(children,\s*'glyph-label'\)/,
    'shared/components/common/GlyphBadge.tsx': /lineSlotChildren\(children,\s*'glyph-label'\)/,
    'shared/components/common/SummaryStrip.tsx': /lineSlotChildren\(/,
    'shared/components/common/StatTiles.tsx': /glyph-label is-clipped/,
    'shared/components/common/ChartLegend.tsx': /lineSlotChildren\(item\.content,\s*'glyph-label'\)/,
    'shared/components/common/ProviderFilterTabs.tsx': /glyph-label/,
    'shared/components/common/PanelTitle.tsx': /glyph-label/,
    'shared/components/feedback/Notice.tsx': /className="glyph-label">\{TONE_CODES\[tone\]\}<\/span>/,
    'shared/components/workspace/ComposerPicker.tsx': /glyph-label is-clipped/,
  };
  const missing = Object.entries(appliesTheLabel)
    .filter(([relative, pattern]) => !pattern.test(readStrippedSource(relative)))
    .map(([relative]) => relative);
  assert.deepEqual(missing, []);

  // A badge pairs its glyph with a figure rather than a word, and its figures are laid out as a
  // row of parts, so the trim belongs to the parts and the badge itself: either rule alone leaves
  // the money reading or the multi-figure reading low of the mark.
  const glyphBadgeCss = readStrippedSource('shared/components/common/GlyphBadge.module.css');
  assert.match(glyphBadgeCss, /\.badge\s*>\s*\*\s*\{\s*(?:display:\s*block;\s*)?text-box:\s*trim-both\s+cap\s+alphabetic;/);
  assert.match(
    readStrippedSource('features/apiConnections/components/BalanceFigure.module.css'),
    /\.segment\s*\{\s*display:\s*inline-block;\s*text-box:\s*trim-both\s+cap\s+alphabetic;/,
  );

  // A sidebar row and its group heading both clip to an ellipsis, so both carry the descender room.
  const layoutTsx = readStrippedSource('shared/components/common/AppLayout.tsx');
  assert.equal((layoutTsx.match(/app-menu-item-label glyph-label is-clipped/g) ?? []).length, 2);
  assert.match(layoutTsx, /app-menu-group-name glyph-label is-clipped/);
  assert.match(readStrippedSource('shared/components/common/LanguageSelect.tsx'), /glyph-label is-clipped/);
  // A slot and a folded header label both clip, and a header label's text may arrive inside a
  // fragment (a mark and a count spread through `<>`), so the wrapper has to unwrap it.
  assert.match(readStrippedSource('shared/components/ui/line-slot.tsx'), /lineSlotChildren\(children, 'glyph-label is-clipped'\)/);
  assert.match(readStrippedSource('shared/components/common/HeaderAction.tsx'), /isLabelFolded \? 'glyph-label is-clipped' : 'glyph-label'/);
  assert.match(readStrippedSource('shared/components/common/timeRange/TimeRangePicker.tsx'), /time-range-trigger-text glyph-label is-clipped/);
  // The select slot truncates its wrapped text too (LINE_SLOT_CLASS), so both the trigger value
  // and the popup items carry the descender room; the helper's default wrap is clipped-safe, so
  // a caller that forgets to say so still cannot slice a CJK glyph at the baseline.
  const selectTsx = readStrippedSource('shared/components/ui/select.tsx');
  assert.match(selectTsx, /lineSlotChildren\(renderValue\(current\), 'glyph-label is-clipped'\)/);
  assert.match(selectTsx, /lineSlotChildren\(children, 'glyph-label is-clipped'\)/);
  assert.match(
    readStrippedSource('shared/components/ui/line-slot.tsx'),
    /wrapClassName = 'glyph-label is-clipped'/,
  );
});

test('components/ui exports pure shadcn primitives separated from AntD config-driven common wrappers', () => {
  const accordionTsx = readStrippedSource('shared/components/ui/accordion.tsx');
  const collapseTsx = readStrippedSource('shared/components/common/Collapse.tsx');
  const tabsTsx = readStrippedSource('shared/components/ui/tabs.tsx');
  const declarativeTabsTsx = readStrippedSource('shared/components/common/DeclarativeTabs.tsx');
  const tableTsx = readStrippedSource('shared/components/ui/table.tsx');
  const dataTableTsx = readStrippedSource('shared/components/common/DataTable.tsx');
  const spinnerTsx = readStrippedSource('shared/components/ui/spinner.tsx');
  const buttonTsx = readStrippedSource('shared/components/ui/button.tsx');

  const exportedNames = (source: string) =>
    Array.from(source.matchAll(/export\s*\{([^}]*)\}/g))
      .flatMap((match) => match[1].split(','))
      .map((name) => name.trim())
      .filter(Boolean)
      .sort();

  // Accordion vs Collapse
  assert.deepEqual(exportedNames(accordionTsx), [
    'Accordion',
    'AccordionContent',
    'AccordionItem',
    'AccordionTrigger',
  ].sort());
  assert.doesNotMatch(accordionTsx, /\bCollapse\b|\bactiveKey\b|\bdefaultActiveKey\b/);
  assert.doesNotMatch(collapseTsx, /@base-ui\/react/);
  assert.match(collapseTsx, /from '@\/shared\/components\/ui\/accordion'/);

  // Tabs vs DeclarativeTabs
  assert.deepEqual(exportedNames(tabsTsx), [
    'Tabs',
    'TabsContent',
    'TabsList',
    'TabsTrigger',
  ].sort());
  assert.doesNotMatch(tabsTsx, /\bTabsRoot\b|\bDeclarativeTabs\b|\bactiveKey\b|\bdestroyOnHidden\b/);
  assert.doesNotMatch(declarativeTabsTsx, /@base-ui\/react/);
  assert.match(declarativeTabsTsx, /from '@\/shared\/components\/ui\/tabs'/);

  // Table vs DataTable
  assert.deepEqual(exportedNames(tableTsx), [
    'Table',
    'TableBody',
    'TableCaption',
    'TableCell',
    'TableFooter',
    'TableHead',
    'TableHeader',
    'TableRow',
  ].sort());
  assert.doesNotMatch(tableTsx, /\bDataTable\b|\bdataSource\b|\bColumnsType\b|\bLoader2\b|\bPager\b/);
  assert.match(dataTableTsx, /from '@\/shared\/components\/ui\/table'/);
  assert.match(dataTableTsx, /\bLoaderCircle\b/);
  assert.doesNotMatch(dataTableTsx, /\bLoader2\b/);

  // Spinner standardized on LoaderCircle without AntD overlay branch
  assert.match(spinnerTsx, /\bLoaderCircle\b/);
  assert.match(spinnerTsx, /role="status"/);
  assert.match(spinnerTsx, /aria-live="polite"/);
  assert.match(spinnerTsx, /data-slot="spinner"/);
  assert.doesNotMatch(spinnerTsx, /\bLoader2\b|\bspinning\b|\bchildren\b/);

  // Button adopts @base-ui/react/button and shadcn data-icon inline-start/end slots
  assert.match(buttonTsx, /from '@base-ui\/react\/button'/);
  assert.match(buttonTsx, /has-data-\[icon=inline-start\]/);
  assert.match(buttonTsx, /has-data-\[icon=inline-end\]/);
  assert.match(buttonTsx, /iconPlacement === 'end' \? 'inline-end' : 'inline-start'/);
});


test('the platform stacks are chosen by platform family, Windows apart from macOS and Linux', () => {
  assert.equal(fontPlatformOf({ userAgent: '', userAgentData: { platform: 'Windows' } }), 'windows');
  assert.equal(fontPlatformOf({ userAgent: '', platform: 'Win32' }), 'windows');
  assert.equal(fontPlatformOf({ userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64)' }), 'windows');
  // "Darwin" and "macOS" must not read as Windows.
  assert.equal(fontPlatformOf({ userAgent: 'Darwin', platform: 'MacIntel' }), 'other');
  assert.equal(fontPlatformOf({ userAgent: '', userAgentData: { platform: 'macOS' } }), 'other');
  assert.equal(fontPlatformOf({ userAgent: '', platform: 'Linux x86_64' }), 'other');

  const indexCss = readStrippedSource('index.css');
  const declared = (selector: string, name: string) => {
    const block = indexCss.split(selector)[1]?.split('}')[0] ?? '';
    return block.match(new RegExp(`${name}:\\s*([^;]+);`))?.[1].trim();
  };
  assert.equal(declared(':root {', '--font-system-ui'), '-apple-system, BlinkMacSystemFont, "SF Pro Text", "Segoe UI", system-ui, sans-serif');
  assert.equal(declared(':root {', '--font-system-mono'), 'ui-monospace, "SF Mono", Menlo, Consolas, monospace');
  assert.equal(declared(":root[data-font-platform='windows'] {", '--font-system-ui'), '"Segoe UI Variable Text", "Segoe UI", "Microsoft YaHei UI", "Microsoft YaHei", system-ui, sans-serif');
  assert.equal(declared(":root[data-font-platform='windows'] {", '--font-system-mono'), '"Cascadia Mono", Consolas, "Microsoft YaHei UI", "Microsoft YaHei", monospace');
  assert.doesNotMatch(indexCss, /Sarasa/);
});

test('every font role ends in its own platform stack, and an earlier release\'s choice still reads', () => {
  assert.equal(fontStackFor(DEFAULT_FONT_ROLES.ui, 'ui', []), 'var(--font-system-ui)');
  assert.equal(fontStackFor(DEFAULT_FONT_ROLES.mono, 'mono', []), 'var(--font-system-mono)');
  assert.equal(fontStackFor('local:JetBrains Mono', 'mono', []), '"JetBrains Mono", var(--font-system-mono)');
  const id = '0123456789abcdef0123456789abcdef';
  assert.equal(fontStackFor(`font:${id}`, 'ui', undefined), `"omc-font-${id}", var(--font-system-ui)`);
  assert.equal(fontStackFor(`font:${id}`, 'ui', []), 'var(--font-system-ui)');

  // The retired bundled face returns to the default, as migration 074 also writes it.
  assert.deepEqual(parseFontRoles({ ui: 'builtin:sarasa-mono', mono: 'builtin:sarasa-mono' }), DEFAULT_FONT_ROLES);
  // A sans interface chosen before is now simply the default, and is no longer stored.
  const legacySans = parseFontRoles({ ui: 'builtin:system-sans' });
  assert.deepEqual(legacySans, DEFAULT_FONT_ROLES);
  assert.deepEqual(serializeFontRoles(legacySans!), {});
  assert.deepEqual(parseFontRoles({ ui: 'builtin:gone', mono: 'font:not-an-id' }), DEFAULT_FONT_ROLES);
  for (const family of ['Inter', 'JetBrains Mono', '霞鹜文楷 GB (Screen)', 'Source Han Sans SC', 'Noto Sans CJK SC']) assert.ok(isLocalFamilyName(family), family);
  for (const family of ['', ' Inter', 'a"b', 'a;b', 'a{b}', 'a\\b', 'a<b', 'x'.repeat(65)]) assert.ok(!isLocalFamilyName(family), family);
});

test('a family on one device is that device\'s own choice and never part of the shared one', () => {
  // The shared preference reaches every device, so it cannot name a family only one of them has.
  assert.deepEqual(parseFontRoles({ ui: 'local:Inter', mono: 'local:JetBrains Mono' }), DEFAULT_FONT_ROLES);

  const shared = { ui: 'font:0123456789abcdef0123456789abcdef', mono: 'builtin:system-mono' };
  const device = parseDeviceFonts({ mono: 'JetBrains Mono', ui: 'a"; color: red', extra: 'Inter' });
  assert.deepEqual(device, { mono: 'JetBrains Mono' });
  assert.deepEqual(withDeviceFonts(shared, device), { ui: shared.ui, mono: 'local:JetBrains Mono' });
  assert.deepEqual(withDeviceFonts(shared, {}), shared);
  // What is written back to the server is the shared choice alone.
  assert.deepEqual(serializeFontRoles(shared), { ui: shared.ui });
  assert.deepEqual(parseDeviceFonts('Inter'), {});
});

test('form controls apply semantic warning shadow tokens and preserve borderless keyboard focus', () => {
  for (const rel of [
    'shared/components/ui/input.tsx',
    'shared/components/ui/input-group.tsx',
    'shared/components/ui/textarea.tsx',
    'shared/components/ui/number-input.tsx',
    'shared/components/ui/select.tsx',
    'shared/components/ui/combobox.tsx',
    'shared/components/ui/autocomplete.tsx',
  ]) {
    const src = readStrippedSource(rel);
    assert.match(src, /(?<![\w-])shadow-field-warning(?![\w-])/, `${rel} must use shadow-field-warning`);
    assert.match(src, /(?<![\w-])shadow-field-warning-focus(?![\w-])/, `${rel} must use shadow-field-warning-focus`);
    assert.doesNotMatch(src, /shadow-\[inset_0_0_0_1px_var\(--warn\)\]/, `${rel} must not hardcode warning shadow`);
  }
  const numberInputSrc = readStrippedSource('shared/components/ui/number-input.tsx');
  assert.match(numberInputSrc, /variant === 'borderless'[\s\S]*?bg-transparent shadow-none focus-within:shadow-field-focus/);

  const fieldSrc = readStrippedSource('shared/components/ui/field.tsx');
  assert.match(fieldSrc, /from '@base-ui\/react\/field'/);
  assert.match(fieldSrc, /from '@base-ui\/react\/fieldset'/);
  assert.match(fieldSrc, /<FieldPrimitive\.Root[\s\S]*?invalid=\{isInvalid\}[\s\S]*?disabled=\{Boolean\(isDisabled\)\}/);
  const exportBlockMatch = fieldSrc.match(/export\s*\{([\s\S]*?)\};/);
  assert.ok(exportBlockMatch, 'field.tsx must have a named export block');
  const exportedSymbols = new Set(
    exportBlockMatch[1]
      .split(',')
      .map((entry) => entry.trim())
      .filter(Boolean)
      .map((entry) => {
        const aliasMatch = entry.match(/^(?:type\s+)?\S+\s+as\s+(\S+)$/);
        return aliasMatch ? aliasMatch[1] : entry.replace(/^type\s+/, '').trim();
      }),
  );
  for (const symbol of [
    'Field',
    'FieldRoot',
    'FieldLabel',
    'FieldDescription',
    'FieldError',
    'FieldGroup',
    'FieldControl',
    'FieldSet',
    'FieldLegend',
  ]) {
    assert.ok(exportedSymbols.has(symbol), `field.tsx must export ${symbol}`);
  }
});

test('App and renderWithOmc mount a single root TooltipProvider wrapping routed UI without inner Tooltip shadowing', () => {
  const appSrc = readStrippedSource('App.tsx');
  assert.match(appSrc, /import\s*\{[^}]*\bTooltipProvider\b[^}]*\}\s*from\s*['"]\.\/shared\/components\/ui\/tooltip['"]/);
  assert.match(
    appSrc,
    /<TooltipProvider\s+delay=\{350\}>[\s\S]*?<AppRoutes\s*\/>[\s\S]*?<\/TooltipProvider>/,
  );
  assert.equal((appSrc.match(/<TooltipProvider\b/g) ?? []).length, 1, 'App.tsx must mount exactly one TooltipProvider');

  const renderHelperSrc = stripCodeComments(
    readFileSync(new URL('../support/render.tsx', import.meta.url), 'utf8'),
  );
  assert.match(renderHelperSrc, /import\s*\{[^}]*\bTooltipProvider\b[^}]*\}\s*from\s*['"]\.\.\/\.\.\/src\/shared\/components\/ui\/tooltip['"]/);
  assert.match(
    renderHelperSrc,
    /<TooltipProvider\s+delay=\{350\}>[\s\S]*?\{routed\}[\s\S]*?<\/TooltipProvider>/,
  );
  assert.equal((renderHelperSrc.match(/<TooltipProvider\b/g) ?? []).length, 1, 'render.tsx must mount exactly one TooltipProvider');

  const commonTooltipSrc = readStrippedSource('shared/components/common/Tooltip.tsx');
  assert.doesNotMatch(commonTooltipSrc, /TooltipPrimitive\.Provider/);
  assert.doesNotMatch(commonTooltipSrc, /<TooltipProvider\b/);
});

test('Combobox and AutoComplete build on native Base UI primitives with OVERLAY_Z.select and LoaderCircle', () => {
  const comboboxSrc = readStrippedSource('shared/components/ui/combobox.tsx');
  assert.match(comboboxSrc, /from ['"]@base-ui\/react\/combobox['"]/);
  assert.doesNotMatch(comboboxSrc, /@base-ui\/react\/popover/);
  assert.match(comboboxSrc, /\bLoaderCircle\b/);
  assert.doesNotMatch(comboboxSrc, /\bLoader2\b/);
  assert.match(comboboxSrc, /\bOVERLAY_Z\.select\b/);
  assert.doesNotMatch(comboboxSrc, /z-\[1150\]/);
  assert.match(comboboxSrc, /(?<![\w-])shadow-field-warning(?![\w-])/);
  assert.match(comboboxSrc, /(?<![\w-])shadow-field-warning-focus(?![\w-])/);

  const autocompleteSrc = readStrippedSource('shared/components/ui/autocomplete.tsx');
  assert.match(autocompleteSrc, /from ['"]@base-ui\/react\/autocomplete['"]/);
  assert.doesNotMatch(autocompleteSrc, /@base-ui\/react\/popover/);
  assert.match(autocompleteSrc, /\bOVERLAY_Z\.select\b/);
  assert.doesNotMatch(autocompleteSrc, /z-\[1150\]/);
  assert.match(autocompleteSrc, /(?<![\w-])shadow-field-warning(?![\w-])/);
  assert.match(autocompleteSrc, /(?<![\w-])shadow-field-warning-focus(?![\w-])/);
});

test('dialog and alert-dialog export styled OVERLAY_Z wrappers adopted by lightbox and confirm host, and input-group uses OMC field tokens', () => {
  const dialogSrc = readStrippedSource('shared/components/ui/dialog.tsx');
  const alertDialogSrc = readStrippedSource('shared/components/ui/alert-dialog.tsx');
  const agentMessageSrc = readStrippedSource('features/agent/AgentMessage.tsx');
  const confirmModalSrc = readStrippedSource('shared/components/feedback/confirmModal.tsx');
  const inputGroupSrc = readStrippedSource('shared/components/ui/input-group.tsx');

  for (const name of [
    'DialogContent',
    'DialogHeader',
    'DialogBody',
    'DialogFooter',
    'DialogPortal',
    'DialogBackdrop',
    'DialogViewport',
    'DialogPopup',
    'AlertDialogContent',
    'AlertDialogHeader',
    'AlertDialogFooter',
    'AlertDialogMedia',
  ]) {
    assert.match(dialogSrc, new RegExp(`\\b${name}\\b`), `dialog.tsx must export ${name}`);
  }
  assert.match(dialogSrc, /\bOVERLAY_Z\.modal\b/);
  assert.match(dialogSrc, /\bbg-elevated\b/);
  assert.match(dialogSrc, /\bshadow-overlay\b/);
  assert.match(dialogSrc, /\bomc-overlay-backdrop\b/);
  assert.match(dialogSrc, /\bomc-dialog-surface\b/);
  assert.doesNotMatch(dialogSrc, /\bz-\[1[01]\d{2}\]/);
  assert.doesNotMatch(dialogSrc, /\bbg-surface-elevated\b/);

  for (const name of ['AlertDialogContent', 'AlertDialogHeader', 'AlertDialogFooter', 'AlertDialogMedia', 'AlertDialogPortal', 'AlertDialogPopup']) {
    assert.match(alertDialogSrc, new RegExp(`\\b${name}\\b`), `alert-dialog.tsx must export ${name}`);
  }
  assert.match(alertDialogSrc, /\bOVERLAY_Z\.confirm\b/);
  assert.match(alertDialogSrc, /data-slot="alert-dialog-content"/);
  assert.match(alertDialogSrc, /\bbg-elevated\b/);
  assert.match(alertDialogSrc, /\bshadow-overlay\b/);
  assert.match(alertDialogSrc, /\bomc-overlay-backdrop\b/);
  assert.doesNotMatch(alertDialogSrc, /\bz-\[1[01]\d{2}\]/);
  assert.doesNotMatch(alertDialogSrc, /\bbg-surface-elevated\b/);

  assert.match(agentMessageSrc, /<DialogContent\b[\s\S]*?zIndex=\{OVERLAY_Z\.lightbox\}/);
  const lightboxShadowButtons = [...agentMessageSrc.matchAll(/className="[^"]*\bshadow-float\b[^"]*"/g)];
  assert.equal(lightboxShadowButtons.length, 3, 'AgentMessage lightbox should have prev, next, and close shadow-float controls');
  for (const [classAttr] of lightboxShadowButtons) {
    assert.match(classAttr, /\bfocus-visible:shadow-focus\b/, `lightbox shadow-float control missing focus-visible:shadow-focus: ${classAttr}`);
  }

  assert.match(confirmModalSrc, /<AlertDialogContent\b/);
  assert.match(confirmModalSrc, /<AlertDialogHeader\b/);
  assert.match(confirmModalSrc, /<AlertDialogFooter\b/);

  for (const name of [
    'InputGroup',
    'InputGroupAddon',
    'InputGroupInput',
    'InputGroupTextarea',
    'InputGroupText',
    'InputGroupButton',
  ]) {
    assert.match(inputGroupSrc, new RegExp(`\\bexport function ${name}\\b`), `input-group.tsx must export ${name}`);
  }
  for (const token of [
    'bg-field',
    'shadow-well',
    'shadow-field-hover',
    'shadow-field-focus',
    'shadow-field-invalid',
    'shadow-field-invalid-focus',
    'shadow-field-warning',
    'shadow-field-warning-focus',
  ]) {
    assert.match(inputGroupSrc, new RegExp(`(?<![\\w-])${token}(?![\\w-])`), `input-group.tsx must use ${token}`);
  }
});

test('refactored ui/ and common/ controls standardize size props onto sm, default, and lg without legacy aliases', () => {
  const controlFiles = [
    'shared/components/ui/button.tsx',
    'shared/components/ui/input.tsx',
    'shared/components/ui/select.tsx',
    'shared/components/ui/combobox.tsx',
    'shared/components/ui/autocomplete.tsx',
    'shared/components/ui/number-input.tsx',
    'shared/components/ui/segmented.tsx',
    'shared/components/ui/spinner.tsx',
    'shared/components/common/ToolButton.tsx',
    'shared/components/common/RefreshButton.tsx',
    'shared/components/common/CopyButton.tsx',
    'shared/components/common/SearchInput.tsx',
    'shared/components/common/SecretInput.tsx',
    'shared/components/common/Collapse.tsx',
    'shared/components/common/DeclarativeTabs.tsx',
    'shared/components/common/DataTable.tsx',
    'shared/components/common/ResponsiveSegmented.tsx',
    'shared/components/common/NumberInput.tsx',
    'shared/components/common/SearchSelect.tsx',
  ] as const;

  for (const rel of controlFiles) {
    const src = readStrippedSource(rel);
    assert.doesNotMatch(
      src,
      /['"](?:small|middle|large)['"]/,
      `${rel} must not declare or map legacy Ant Design size strings (small, middle, large)`,
    );
    assert.doesNotMatch(
      src,
      /\bnormalize\w*Size\b/,
      `${rel} must not retain a legacy size normalizer`,
    );
  }

  const numberInputSrc = readStrippedSource('shared/components/ui/number-input.tsx');
  assert.match(numberInputSrc, /size\?:\s*'sm'\s*\|\s*'default'\s*\|\s*'lg'/);
  assert.match(numberInputSrc, /isLarge\s*=\s*size === 'lg'/);
  assert.match(numberInputSrc, /h-9 ps-3 pe-2/);

  const segmentedSrc = readStrippedSource('shared/components/ui/segmented.tsx');
  assert.match(segmentedSrc, /size\?:\s*'sm'\s*\|\s*'default'\s*\|\s*'lg'/);
  assert.match(segmentedSrc, /min-h-6 px-2\.5 py-0\.5/);
  assert.match(segmentedSrc, /min-h-7 px-3 py-1/);
  assert.match(segmentedSrc, /min-h-8 px-3\.5 py-1\.5/);

  const spinnerSrc = readStrippedSource('shared/components/ui/spinner.tsx');
  assert.match(spinnerSrc, /size\?:\s*'sm'\s*\|\s*'default'\s*\|\s*'lg'/);
  assert.match(spinnerSrc, /size === 'sm'\s*\?\s*'size-3\.5'\s*:\s*size === 'lg'\s*\?\s*'size-6'\s*:\s*'size-4'/);

  const copyButtonSrc = readStrippedSource('shared/components/common/CopyButton.tsx');
  assert.match(copyButtonSrc, /size\?:\s*'sm'\s*\|\s*'default'/);

  for (const rel of [
    'shared/components/common/Collapse.tsx',
    'shared/components/common/DeclarativeTabs.tsx',
    'shared/components/common/DataTable.tsx',
  ] as const) {
    const src = readStrippedSource(rel);
    assert.match(src, /size\?:\s*'sm'\s*\|\s*'default'\s*\|\s*'lg'/, `${rel} must type size as sm | default | lg`);
    assert.match(src, /size\s*=\s*'default'/, `${rel} must default size to default`);
  }
});

test('cn() is standardized across apps/web/src, LoaderCircle replaces Loader2, Pager keeps focus rings and single-height touch targets, and stale AntD comments are gone', () => {
  // a) Only lib/utils.ts imports or calls clsx directly; cn() keeps global .placeholder-* skeleton classes intact.
  const directClsxFiles: string[] = [];
  for (const entry of getSourceEntries()) {
    if (!entry.isTs) continue;
    const relativePosix = entry.relative.split(path.sep).join('/');
    if (relativePosix === 'shared/lib/utils.ts') continue;
    if (/\bclsx\b/.test(strippedSource(entry))) {
      directClsxFiles.push(relativePosix);
    }
  }
  assert.deepEqual(directClsxFiles, [], 'only apps/web/src/shared/lib/utils.ts may import or call clsx');
  assert.equal(cn('placeholder-list', 'placeholder-frame'), 'placeholder-list placeholder-frame');
  assert.equal(
    cn('route-transition', 'route-cached-view', 'is-inactive'),
    'route-transition route-cached-view is-inactive',
  );
  assert.equal(
    cn('placeholder:text-muted-foreground', 'placeholder:text-foreground'),
    'placeholder:text-foreground',
  );

  // b) Zero Loader2 occurrences remain in apps/web/src, and Select uses LoaderCircle.
  const loader2Files: string[] = [];
  for (const entry of getSourceEntries()) {
    if (/\bLoader2\b/.test(entry.raw)) {
      loader2Files.push(entry.relative.split(path.sep).join('/'));
    }
  }
  assert.deepEqual(loader2Files, [], 'Loader2 must not appear anywhere in apps/web/src');
  const selectSrc = readStrippedSource('shared/components/ui/select.tsx');
  assert.match(selectSrc, /\bLoaderCircle\b/);

  // c) Pager applies focus-visible:shadow-focus to all shadow-control buttons and expands touch hit-area via ::before without growing control boxes.
  const pagerSrc = readStrippedSource('shared/components/common/Pager.tsx');
  const navBtnMatch = pagerSrc.match(/const navBtnClass\s*=\s*(['"`])([\s\S]*?)\1;/);
  assert.ok(navBtnMatch, 'Pager.tsx must define navBtnClass');
  const navBtnClass = navBtnMatch[2];
  assert.match(navBtnClass, /\bshadow-control\b/);
  assert.match(navBtnClass, /\bfocus-visible:outline-hidden\b/);
  assert.match(navBtnClass, /\bfocus-visible:shadow-focus\b/);
  assert.match(navBtnClass, /\[@media\(pointer:coarse\)\]:before:-inset-1(?:\s|$)/);

  const numberedNavMatch = pagerSrc.match(/data-variant="numbered"[\s\S]*?className=\{cn\(([\s\S]*?)\)\}/);
  assert.ok(numberedNavMatch, 'Pager.tsx must style numbered nav via cn(...)');
  assert.match(numberedNavMatch[1], /\bgap-1\b/);
  assert.match(numberedNavMatch[1], /\[@media\(pointer:coarse\)\]:gap-2\b/);

  const numberedBtnMatch = pagerSrc.match(/data-page=\{entry\}[\s\S]*?className=\{cn\(([\s\S]*?)\)\}/);
  assert.ok(numberedBtnMatch, 'Pager.tsx must style numbered page buttons via cn(...)');
  const numberedBtnExpr = numberedBtnMatch[1];
  assert.match(numberedBtnExpr, /\bshadow-control\b/);
  assert.match(numberedBtnExpr, /\bfocus-visible:outline-hidden\b/);
  assert.match(numberedBtnExpr, /\bfocus-visible:shadow-focus\b/);
  assert.match(numberedBtnExpr, /\[@media\(pointer:coarse\)\]:before:-inset-1(?:\s|$)/);
  assert.doesNotMatch(
    pagerSrc,
    /\[@media\(pointer:coarse\)\]:(?:size-9|min-h-9|min-w-9)/,
    'Pager.tsx must keep single-height controls on coarse pointers',
  );

  // d) Zero stale antd / Ant Design / @rc-component references remain in apps/web/src or apps/web/tests/setup.ts.
  const staleAntdPattern = /(?:\bantd\b|\bant[- ]design\b|@rc-component)/i;
  const staleFiles: string[] = [];
  for (const entry of getSourceEntries()) {
    if (staleAntdPattern.test(entry.raw)) {
      staleFiles.push(entry.relative.split(path.sep).join('/'));
    }
  }
  const setupSrc = readFileSync(new URL('../setup.ts', import.meta.url), 'utf8');
  if (staleAntdPattern.test(setupSrc)) {
    staleFiles.push('tests/setup.ts');
  }
  assert.deepEqual(staleFiles, [], 'stale Ant Design / @rc-component comments must be removed');
});

test('Combobox keeps caller layout classes on its outer control box and Switch lone-row CSS tolerates Base UI hidden inputs', () => {
  // a) Combobox forwards className and style to its outer [data-slot="combobox-control"] wrapper
  // without a `w-` regex heuristic, and direct-child CSS rules target combobox-control.
  const comboboxSrc = readStrippedSource('shared/components/ui/combobox.tsx');
  assert.doesNotMatch(comboboxSrc, /hasExplicitWidthClass/);
  assert.match(
    comboboxSrc,
    /data-slot="combobox-control"[\s\S]{0,160}className=\{cn\([^)]*w-full[^)]*,\s*className\)\}[\s\S]{0,80}style=\{style\}/,
  );
  for (const rel of [
    'features/usage/components/RequestToolbar.css',
    'features/usage/components/RequestFilterDrawer.module.css',
    'shared/components/workspace/Workspace.module.css',
    'index.css',
  ]) {
    const css = readFileSync(path.join(sourceRoot, rel), 'utf8');
    assert.match(css, /\[data-slot=['"]combobox-control['"]\]/, `${rel} must target [data-slot="combobox-control"]`);
  }

  // b) Base UI Switch renders a visually hidden sibling <input>, so lone-switch row selectors
  // must not rely on `:only-child`.
  for (const rel of ['index.css', 'features/config/components/config.css']) {
    const css = readFileSync(path.join(sourceRoot, rel), 'utf8');
    assert.doesNotMatch(
      css,
      /\[role=['"]switch['"]\]:only-child/,
      `${rel} must not use [role='switch']:only-child after Base UI Switch migration`,
    );
  }
  assert.match(
    readFileSync(path.join(sourceRoot, 'index.css'), 'utf8'),
    /input\[aria-hidden=['"]true['"]\],\s*input\[type=['"]hidden['"]\]/,
    'the lone-switch row must ignore Base UI Switch hidden inputs',
  );
  // The phone rule that drops a control under its name stays as weak as the row's own class, or it
  // would overrule the dialogs and panels that keep short controls beside theirs.
  assert.doesNotMatch(readStrippedSource('index.css'), /\.setting-(?:row|control):not\(/);
});

test('ButtonGroup tolerates Base UI focus-guard and portal-owner siblings when a split trigger opens', () => {
  const buttonGroupSrc = readStrippedSource('shared/components/ui/button-group.tsx');
  assert.doesNotMatch(buttonGroupSrc, /:first-child/);
  assert.doesNotMatch(buttonGroupSrc, /:last-child/);
  assert.doesNotMatch(buttonGroupSrc, /\[data-slot=button\]\+\[data-slot=button\]/);

  const requiredClasses = [
    '[&>[data-slot=button]~[data-slot=button]]:rounded-s-none',
    '[&>[data-slot=button]:has(~[data-slot=button])]:rounded-e-none',
    '[&>[data-slot=button]~[data-slot=button]]:border-s-[length:var(--hairline)]',
    '[&>[data-slot=button]~[data-slot=button]]:border-s-border',
    '[&>[data-slot=button][data-variant=primary]~[data-slot=button][data-variant=primary]]:border-s-[color-mix(in_srgb,var(--primary-on)_22%,transparent)]',
    '[&>[data-slot=button][data-split-caret]]:w-[26px]',
    '[&>[data-slot=button][data-split-caret]]:min-w-[26px]',
    '[&>[data-slot=button][data-split-caret]]:px-0',
  ] as const;
  for (const token of requiredClasses) {
    assert.ok(buttonGroupSrc.includes(token), `button-group.tsx must declare ${token}`);
  }
  assert.equal(cn(...requiredClasses), requiredClasses.join(' '));
});

test('shared settings groups keep surface shadows outside paint containment', () => {
  const css = readStrippedSource('index.css');
  const groupSource = readSource('shared/components/common/SettingsGroup.tsx');
  assert.match(groupSource, /className="settings-group"/);
  assert.match(css, /\.settings-group\s*\{[^}]*box-shadow:\s*var\(--shadow-edge\)/);
  const deferred = [...css.matchAll(/([^{}]+)\{([^{}]*content-visibility:\s*auto;[^{}]*)\}/g)]
    .filter(([, selector]) => /\.(?:settings-section|settings-group|omc-settings-group)/.test(selector!));
  assert.equal(deferred.length, 0, 'the shared settings layout does not contain descendant edge shadows');
});

test('skeleton breathing, sidebar selection highlight, and request stream avoid animation and invalidation storms', () => {
  const indexCss = readStrippedSource('index.css');
  const routingCss = readStrippedSource('features/dashboard/components/routing/RoutingPanel.module.css');
  const usageEventsCss = readStrippedSource('features/usage/UsageEventsPage.css');
  const requestListCss = readStrippedSource('features/usage/components/RequestList.css');
  const foldControlsCss = readStrippedSource('features/usage/components/RequestFoldControls.css');

  // Grouped skeleton waves promote one compositor opacity animation and silence child placeholders.
  const contentPlaceholderTsx = readStrippedSource('shared/components/common/ContentPlaceholder.tsx');
  assert.match(indexCss, /\.placeholder-wave\s*\{[^}]*animation:\s*placeholder-breathe[^}]*will-change:\s*opacity;/);
  assert.match(indexCss, /\.placeholder-wave\s*:is\([\s\S]*?\.placeholder[\s\S]*?\.dash-skeleton-heatmap-cell[\s\S]*?\)\s*\{[^}]*animation:\s*none;/);
  assert.doesNotMatch(contentPlaceholderTsx, /<LoadingRegion[^>]*placeholder-wave/);
  assert.doesNotMatch(routingCss, /@keyframes\s+lane-breathe/);
  assert.doesNotMatch(routingCss, /animation:\s*lane-breathe/);

  // Password eye swap uses its own class so `SwapOutlined` (.omc-icon-swap) never spins on mount.
  assert.doesNotMatch(indexCss, /\.omc-icon-swap\s*\{/);
  assert.match(indexCss, /\.omc-icon-state-swap\s*\{/);

  // Sidebar selection highlight stays compositor-only (transform + opacity, no height transition).
  const highlightRule = indexCss.match(/\.app-menu-highlight\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(highlightRule, /will-change:\s*transform,\s*opacity;/);
  assert.doesNotMatch(highlightRule, /transition:[^;]*\bheight\b/);

  // Root shell containers and the virtualized request stream avoid :has() and container-query invalidation storms.
  assert.doesNotMatch(indexCss, /\.app-shell\):has\(/);
  assert.doesNotMatch(indexCss, /\.app-content:has\(/);
  assert.doesNotMatch(usageEventsCss, /container-type:\s*inline-size;/);
  assert.doesNotMatch(usageEventsCss, /:has\(/);
  assert.doesNotMatch(requestListCss, /:has\(/);
  assert.doesNotMatch(requestListCss, /\.request-row\.is-(?:selected|checked)::before/);
  const selectedIdx = requestListCss.indexOf('.request-row.is-selected {');
  const checkedIdx = requestListCss.indexOf('.request-row.is-checked {');
  assert.ok(selectedIdx > -1 && checkedIdx > selectedIdx, '.request-row.is-checked keeps its tint and precedence after .is-selected');
  assert.doesNotMatch(foldControlsCss, /:has\(/);

  // Request Records page height subtracts both the app header and the desktop shell body inset
  // so `.app-content` has zero spurious overflow behind the virtualized list.
  assert.match(indexCss, /--app-body-inset:\s*8px;/);
  assert.match(indexCss, /\.app-shell > \.app-body\s*\{[^}]*height:\s*calc\(100% - var\(--app-body-inset\) \* 2\);/);
  assert.match(indexCss, /@media\s*\(max-width:\s*900px\)\s*\{[^}]*:root\s*\{\s*--app-body-inset:\s*0px;\s*\}/);
  assert.match(usageEventsCss, /\.request-events-page\s*\{[^}]*height:\s*calc\(100dvh - var\(--app-header-height\) - var\(--app-body-inset\) \* 2\);/);

  // Page scroller compositing & Model Square scroll-path isolation.
  const appContentRule = indexCss.match(/\.app-content\s*\{([^}]*)\}/)?.[1] ?? '';
  const workspaceContentRule = indexCss.match(/\.app-content\.is-workspace\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(appContentRule, /will-change:\s*scroll-position;/);
  assert.match(workspaceContentRule, /will-change:\s*auto;/);

  // Model Square's rows come and go under a scrolling hand: each is a layout of its own, and none
  // answers the pointer until the scroll has settled.
  const modelListCss = readStrippedSource('features/modelSquare/ModelList.module.css');
  assert.doesNotMatch(modelListCss, /:has\(/);
  assert.match(modelListCss, /\.row\s*\{[^}]*contain:\s*size layout style;/);
  assert.doesNotMatch(modelListCss, /(?<!\.list:not\(\[data-scrolling\]\) )\.row:hover/);
  assert.match(modelListCss, /\.list:not\(\[data-scrolling\]\) \.row:hover\s*\{/);
});

/*
 * The page frame and its measures (docs/dev/design.md, Page frame). Every page and the top bar stand
 * on one frame whose content runs to a measure and then centres, so a wider screen adds air around
 * the page rather than length to its rows: a frame as wide as a 2K screen put a credential's name
 * and its quota a screen apart. A page of another kind reads another declared measure through a
 * modifier on `.terminal-page`; a width of its own would float it off the bar's axis.
 */
test('the page measures and config rails scale proportionally across both optical tiers', () => {
  const { standard, large } = opticalTierCss();
  for (const measure of ['page-max', 'page-form-max', 'page-wide-max', 'config-rail']) {
    const [standardPx, ...rest] = declaredPx(standard, measure);
    const [largePx] = declaredPx(large, measure);
    if (measure === 'config-rail') {
      // Narrow desktop (`<= 1100px`) shrinks `--config-rail` to 200px on the two workbench pages.
      assert.deepEqual(rest, [200], `--${measure} is declared once on :root and once for <=1100px`);
    } else {
      assert.deepEqual(rest, [], `--${measure} is declared once on the standard tier`);
    }
    assert.ok(standardPx && largePx, `--${measure} is declared on both tiers`);
    // The large tier grows the measure in the body step's own proportion, to the nearest 8px.
    assert.ok(Math.abs(largePx - (standardPx * TEXT_LARGE.body) / TEXT.body) <= 8, measure);
  }
  // Measured in the body step, the frame is about 110 wide, room for a row of tiles or a table, the
  // form about 70, a label and its control within one glance, and the wide measure about 135, the
  // request list's dozen whole columns. None is the screen.
  const ems = (measure: string) => declaredPx(standard, measure)[0]! / TEXT.body;
  assert.ok(ems('page-max') >= 100 && ems('page-max') <= 120, `--page-max is ${ems('page-max')} body steps`);
  assert.ok(ems('page-form-max') >= 60 && ems('page-form-max') <= 80, `--page-form-max is ${ems('page-form-max')} body steps`);
  assert.ok(ems('page-wide-max') > ems('page-max') && ems('page-wide-max') <= 140, `--page-wide-max is ${ems('page-wide-max')} body steps`);

  // Both config rails fit beside the form-measure settings column on both optical tiers.
  const configGap = 32;
  const standardRail = declaredPx(standard, 'config-rail')[0]!;
  const largeRail = declaredPx(large, 'config-rail')[0]!;
  assert.ok(standardRail * 2 + configGap * 2 + declaredPx(standard, 'page-form-max')[0]! <= declaredPx(standard, 'page-max')[0]!);
  assert.ok(largeRail * 2 + configGap * 2 + declaredPx(large, 'page-form-max')[0]! <= declaredPx(large, 'page-max')[0]!);

  const indexCss = readStrippedSource('index.css');
  assert.match(indexCss, /\.terminal-page\.is-wide\s*\{\s*--page-max:\s*var\(--page-wide-max\);\s*\}/);
  // Both settings pages stand on one workbench, whose settings column is the form measure: a label and
  // its control within one glance, and the column in one place on both.
  assert.match(indexCss, /--config-column:\s*var\(--page-form-max\);/);
  assert.match(indexCss, /\.workbench-main\s*\{[^}]*max-width:\s*var\(--config-column\);/);
  assert.match(readSource('features/settings/OmcSettingsPage.tsx'), /<Workbench\b/);
  assert.match(readSource('features/config/ConfigPage.tsx'), /<Workbench\b/);

  // The workbench rails share one row height, resting ink parity and non-shrinking 16px icons.
  const railCss = readStrippedSource('shared/components/common/Workbench.module.css');
  const entryRule = railCss.match(/\.entry\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(entryRule, /height:\s*var\(--config-nav-row\);/);
  assert.match(entryRule, /color:\s*var\(--fg-2\);/);
  assert.match(entryRule, /font-size:\s*var\(--text-body\);/);
  const glyphRule = railCss.match(/\.glyph\s*>\s*:global\(\.omc-icon\)\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(glyphRule, /flex:\s*none;/);
  assert.match(glyphRule, /width:\s*16px;/);
  assert.match(glyphRule, /font-size:\s*var\(--text-title\);/);
  const configCss = readStrippedSource('features/config/components/config.css');
  const outlineTrackRule = configCss.match(/\.config-outline-track\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(outlineTrackRule, /--outline-row:\s*var\(--config-nav-row\);/);
});

test('every page stands on the page frame while shell top-bar chrome stays anchored full-width', () => {
  const indexCss = readStrippedSource('index.css');
  const frameWidth = /max-width:\s*calc\(var\(--page-max\)\s*\+\s*var\(--page-gutter\)\s*\*\s*2\)/;
  assert.match(indexCss.match(/\.terminal-page\s*\{([^}]*)\}/)?.[1] ?? '', frameWidth);
  assert.match(indexCss.match(/\.terminal-page\s*\{([^}]*)\}/)?.[1] ?? '', /padding:[^;]*var\(--page-gutter\)/);
  const headerFrame = indexCss.match(/\.app-header-frame\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(headerFrame, /width:\s*100%;/);
  assert.doesNotMatch(headerFrame, /max-width:/);
  assert.match(headerFrame, /padding-inline:[^;]*var\(--page-gutter\)/);
  assert.match(indexCss.match(/(?:^|\n)\.app-header-title\s*\{([^}]*)\}/)?.[1] ?? '', /font-size:\s*var\(--text-body\);/);
  for (const shell of ['shared/components/common/AppLayout.tsx', 'shared/components/common/ShellLoading.tsx']) {
    assert.match(readSource(shell), /className="app-header[^"]*">\s*<div className="app-header-frame">/, shell);
  }

  // The classes a route puts beside `terminal-page` - global ones and its own module's - never
  // declare a width of their own (a rule on the page's children, such as a reading column, may).
  // The boundary before a selector is looked behind rather than matched, so one rule's closing
  // brace still opens the next: a consumed brace would skip every second rule in a row.
  const rules = (css: string) => [...css.matchAll(/(?<=^|[{}])\s*([^{}@]+?)\s*\{([^{}]*)\}/g)]
    .map(([, selectors, body]) => ({ selectors: selectors!.split(',').map((s) => s.trim()), body: body! }));
  // A measure is a modifier on `.terminal-page` itself, so a page's own class never redeclares
  // `--page-max` either.
  const widthOf = (css: string, className: string) => rules(css)
    .filter((rule) => rule.selectors.includes(`.${className}`) && /(?:^|;)\s*(?:max-width|--page-max)\s*:/.test(rule.body))
    .map((rule) => rule.body.trim());
  assert.deepEqual(widthOf('.page { max-width: 1440px; }', 'page'), ['max-width: 1440px;']);
  assert.deepEqual(widthOf('.helper { display: grid; }\n.page { max-width: 1440px; }', 'page'), ['max-width: 1440px;']);
  assert.deepEqual(widthOf('@media (max-width: 900px) { .a { gap: 0; } .page { max-width: 1440px; } }', 'page'), ['max-width: 1440px;']);
  assert.deepEqual(widthOf('.page { --page-max: 2240px; }', 'page'), ['--page-max: 2240px;']);
  const allCss = getSourceEntries().filter((entry) => entry.isCss).map((entry) => strippedSource(entry)).join('\n');
  const offenders: string[] = [];
  let pages = 0;
  for (const entry of getSourceEntries().filter((candidate) => candidate.isTsx)) {
    const source = strippedSource(entry);
    const moduleImport = /import\s+styles\s+from\s+['"]([^'"]+\.module\.css)['"]/.exec(source)?.[1];
    for (const [attribute] of source.matchAll(/className=\{?[^\n]*?\bterminal-page(?![-\w])[^\n]*/g)) {
      pages += 1;
      for (const [, global] of attribute.matchAll(/(?<![\w-])([a-z][\w-]*-page)(?![-\w])/g)) {
        if (global === 'terminal-page') continue;
        for (const body of widthOf(allCss, global!)) offenders.push(`${entry.relative}: .${global} { ${body} }`);
      }
      if (!moduleImport) continue;
      const moduleCss = stripCodeComments(readFileSync(path.resolve(path.dirname(entry.file), moduleImport), 'utf8'));
      for (const [, dotted, bracketed] of attribute.matchAll(/styles(?:\.([\w]+)|\[\s*['"]([\w-]+)['"]\s*\])/g)) {
        const className = dotted ?? bracketed!;
        for (const body of widthOf(moduleCss, className)) offenders.push(`${entry.relative}: ${moduleImport} .${className} { ${body} }`);
      }
    }
  }
  assert.ok(pages >= 20, `expected every console route's page root, found ${pages}`);
  assert.deepEqual([...new Set(offenders)], []);
});

/*
 * A conversation is one column. Its parts are drawn by several files, and each once carried a width
 * of its own: a drawn page then broke 180px out of the lane on both sides and left the run ledger,
 * the operator's message and the session bar hanging inside it.
 */
test('every part of a conversation stands on the workspace lane and none sets a width of its own', () => {
  const workspaceCss = readStrippedSource('shared/components/workspace/Workspace.module.css');
  const agentCss = readStrippedSource('features/agent/AgentPage.module.css');
  const ruleOf = (css: string, selector: string) =>
    css.match(new RegExp(`(?:^|\\n)${selector.replace(/[.[\]]/g, '\\$&')}\\s*\\{([^}]*)\\}`))?.[1];

  const lane = ruleOf(workspaceCss, '.lane') ?? '';
  assert.match(lane, /width:\s*min\(var\(--page-form-max\),\s*100cqi - var\(--page-gutter\) \* 2\);/);
  // `cqi` needs the pane as its container, and a scroller that reserved one gutter would centre the
  // transcript half a scrollbar away from the composer under it.
  assert.match(ruleOf(workspaceCss, '.workspace') ?? '', /container-type:\s*inline-size;/);
  assert.match(ruleOf(workspaceCss, '.main') ?? '', /container-type:\s*inline-size;/);
  assert.match(ruleOf(workspaceCss, '.transcript') ?? '', /scrollbar-gutter:\s*stable both-edges;/);

  const views = [
    'features/agent/AgentPage.tsx',
    'features/playground/PlaygroundPage.tsx',
    'shared/components/workspace/WorkspaceLayout.tsx',
    'shared/components/workspace/AssistantThread.tsx',
    'shared/components/workspace/AssistantComposer.tsx',
  ].map(readStrippedSource).join('\n');
  for (const part of ['notices', 'transcript-column', 'empty', 'composer', 'session-lane', 'hero', 'examples']) {
    const drawn = views.match(new RegExp(`(?:styles|workspace)\\['${part}'\\]`, 'g')) ?? [];
    const onLane = views.match(new RegExp(`\\['lane'\\],\\s*(?:styles|workspace)\\['${part}'\\]`, 'g')) ?? [];
    assert.ok(drawn.length > 0, `.${part} is drawn`);
    assert.equal(onLane.length, drawn.length, `.${part} is always drawn on .lane`);
  }
  for (const part of ['notices', 'transcript-column', 'empty', 'composer', 'message', 'answer', 'session-lane', 'hero', 'examples', 'ledger', 'approval', 'openui', 'html-surface']) {
    const rule = ruleOf(workspaceCss, `.${part}`) ?? ruleOf(agentCss, `.${part}`);
    assert.ok(rule !== undefined, `.${part} is styled`);
    assert.doesNotMatch(rule, /(?:^|[;\s])(?:max-)?width:(?!\s*100%)|margin(?:-inline)?:[^;]*-|transform:/, `.${part} takes the lane's width`);
  }
});

test('ranking scroll pipeline and shared stylesheets avoid global Blink style-invalidation bombs', () => {
  const rankingCss = readStrippedSource('features/ranking/RankingPage.module.css');
  const rowsVirtualRule = rankingCss.match(/\.rows-virtual\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.match(rowsVirtualRule, /contain:\s*layout style size;/);
  const virtualRowRule = rankingCss.match(/\.rows-virtual\s*>\s*\.row\s*\{([^}]*)\}/)?.[1] ?? '';
  assert.doesNotMatch(virtualRowRule, /will-change:\s*transform/);
  assert.match(rankingCss, /\.is-scrolling\s+\.rank\s*\{[^}]*transition:\s*none;/);

  const modalCss = readStrippedSource('shared/components/common/AppModal.module.css');
  assert.match(modalCss.match(/\.scroll\s*\{([^}]*)\}/)?.[1] ?? '', /will-change:\s*scroll-position;/);
  assert.match(modalCss.match(/\.is-fixed\.scroll\s*\{([^}]*)\}/)?.[1] ?? '', /will-change:\s*auto;/);

  // Unkeyed rightmost pseudo-classes/universal sibling selectors (`:has(...) > :first-child` or
  // `* + *`) injected via idle route prewarming force Blink to re-evaluate rules on every DOM or
  // text mutation across unrelated scrolling routes such as `/ranking`.
  const badSelectors: string[] = [];
  for (const entry of getSourceEntries().filter((candidate) => candidate.isCss)) {
    const css = strippedSource(entry);
    if (/:has\([^)]*\)\s*>\s*:first-child\b/.test(css)) {
      badSelectors.push(`${entry.relative}: :has(...) > :first-child`);
    }
    if (/\*\s*\+\s*\*/.test(css)) {
      badSelectors.push(`${entry.relative}: * + *`);
    }
  }
  assert.deepEqual(badSelectors, []);
});
