#!/usr/bin/env node
/**
 * Writes the screenshots the READMEs embed, under docs/images/readme/.
 *
 * The pictures are taken from the Go binary's demonstration mode, so they show the
 * sample dataset the public demo serves and can never contain an operator's data.
 * Deliberately outside every verification gate: a screenshot changes with the clock
 * the fixture is re-based to, so a freshness check on it could only ever be noise.
 * Run it by hand when a pictured page changes how it looks.
 *
 * The Chinese set embeds Han glyphs from the host's font stack, so the host needs a
 * Simplified Chinese font (CI installs `fonts-noto-cjk`). The capture refuses to write
 * a Chinese picture when the browser can only draw replacement boxes.
 *
 * Feature pictures are cropped to the console's content pane: single-column READMEs
 * shrink them to a phone's width, and the navigation rail is what can be spared. Each
 * feature also gets a `.narrow` variant — the same page in the console's own phone
 * layout — which the READMEs offer to phone-width readers, where a 1200px capture would
 * draw its labels at about 4px.
 *
 * Usage:
 *   pnpm build && pnpm readme:screenshots
 *   pnpm readme:screenshots api-connections  # refresh only this image in both languages
 * Env overrides:
 *   OMCPA_BROWSER (explicit Chromium/Chrome/Edge executable), OMCPA_README_PORT
 */
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';
import { hasHanGlyphs, hasReadmeScreenshotContent } from './readme-screenshot-readiness.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const outDir = path.join(root, 'docs', 'images', 'readme');
const port = Number(process.env.OMCPA_README_PORT ?? 8791);
const base = `http://127.0.0.1:${port}`;

/** One set per README: the English page and the Simplified Chinese one. */
const LANGUAGES = ['en', 'zh'];
const MODES = ['light', 'dark'];

const DESKTOP = { width: 1440, height: 900, scale: 2 };
const PHONE = { width: 390, height: 844, scale: 3 };

const FEATURE_SHOTS = [
  { path: '/usage/events', mode: 'light' },
  { path: '/pricing', mode: 'light' },
  { path: '/insights', mode: 'light' },
  { path: '/agent', mode: 'dark' },
  { path: '/oauth-management', mode: 'dark' },
  { path: '/api-connections', mode: 'dark' },
];
/** The three phones, left to right; alternating themes shows both in one picture. */
const PHONE_SHOTS = [
  { path: '/dashboard', mode: 'dark' },
  { path: '/usage/events', mode: 'light' },
  { path: '/oauth-management', mode: 'dark' },
];

const WEBP_QUALITY = 0.86;

const ROUTE_CONTENT_SELECTORS = {
  '/dashboard': '.heatmap-panel .heatmap-grid',
  '/usage/events': '.request-list',
  '/pricing': '[data-testid="pricing-model-list"]',
  '/insights': '[data-testid="insights-rhythm"] [data-testid="insights-hour-chart"]',
  '/agent': '[data-testid="agent-empty"]',
  '/oauth-management': '[data-testid="oauth-credential-record"]',
  '/api-connections': '.api-connections-page [data-slot="table-row"]',
};

/** Routes whose list is a different element once the console switches to its phone layout. */
const PHONE_CONTENT_SELECTORS = {
  '/api-connections': '[data-testid="phone-row"]',
};

function contentSelectorFor(routePath, viewport) {
  const selector = (viewport === PHONE && PHONE_CONTENT_SELECTORS[routePath]) || ROUTE_CONTENT_SELECTORS[routePath];
  if (!selector) throw new Error(`no demo route for ${routePath}`);
  return selector;
}

function fileNameFor(routePath) {
  return routePath.replace(/^\//, '').replaceAll('/', '-');
}

/** The workspace right of the navigation rail, with the page's own top bar. */
async function contentPaneClip(page, viewport) {
  const pane = await page.evaluate(() => {
    const rect = document.querySelector('main')?.getBoundingClientRect();
    return rect ? { x: rect.x, width: rect.width } : null;
  });
  const x = Math.round(pane?.x ?? 0);
  return { x, y: 0, width: Math.round(pane?.width ?? viewport.width), height: viewport.height };
}

async function startDemoServer() {
  if (!fs.existsSync(path.join(root, 'internal', 'web', 'dist', 'index.html'))) {
    throw new Error('internal/web/dist is missing: run `pnpm build` first');
  }
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'omc-readme-shots-'));
  const binary = (process.env.OMCPA_README_BINARY || '').trim();
  const command = binary || 'go';
  const args = binary ? [] : ['run', './cmd/oh-my-cpa'];
  const server = spawn(command, args, {
    cwd: root,
    stdio: ['ignore', 'ignore', 'inherit'],
    // Its own process group, so stopping it also stops the binary `go run` started.
    detached: true,
    env: {
      ...process.env,
      OMCPA_DEMO_MODE: 'true',
      OMCPA_ENV_FILE: '/dev/null',
      OMCPA_DATA_DIR: dataDir,
      OMCPA_LISTEN_ADDR: `127.0.0.1:${port}`,
      OMCPA_BASE_PATH: '/',
      // A picture must not depend on what GitHub's release feed answers that day.
      OMCPA_UPDATE_CHECK_ENABLED: 'false',
      OMCPA_UPDATE_CHECK_ON_PAGE_LOAD: 'false',
    },
  });
  const exited = new Promise((_, reject) => {
    server.once('exit', (code) => reject(new Error(`demo server exited early with ${code}`)));
  });
  const healthy = (async () => {
    for (;;) {
      try {
        const response = await fetch(`${base}/api/healthz`);
        if (response.ok) return;
      } catch {
        // Not listening yet.
      }
      await new Promise((resolve) => setTimeout(resolve, 250));
    }
  })();
  try {
    await Promise.race([healthy, exited]);
  } catch (error) {
    fs.rmSync(dataDir, { recursive: true, force: true });
    throw error;
  }
  return () => {
    try {
      process.kill(-server.pid, 'SIGTERM');
    } catch {
      // Already gone.
    }
    fs.rmSync(dataDir, { recursive: true, force: true });
  };
}

/** The dashboard window pictured: a month shows the fixture's traffic, a day is mostly empty. */
const DASHBOARD_RANGE = { preset: '30d' };

/**
 * Captures one route and returns the PNG with the page's own background colour.
 *
 * The theme and language are browser state, seeded before the console boots. The
 * dashboard window is a stored preference, so it is supplied the way the console reads
 * it: in the preference document it fetches. Choosing it through the console instead
 * would be a write, and a write in the demonstration raises its "changes are not
 * persisted" notice over the page being pictured.
 *
 * `contentOnly` drops the navigation rail and keeps the page's own top bar, so the
 * picture spends its width on the workspace the feature is about.
 */
export async function capture(browser, { routePath, mode, lang, viewport, contentOnly = false }) {
  const context = await browser.newContext({
    viewport: { width: viewport.width, height: viewport.height },
    deviceScaleFactor: viewport.scale,
    reducedMotion: 'reduce',
    isMobile: viewport === PHONE,
    hasTouch: viewport === PHONE,
  });
  await context.addInitScript(([themeMode, language]) => {
    window.localStorage.setItem('omc-theme', JSON.stringify({ mode: themeMode }));
    window.localStorage.setItem('omc-lang', language);
  }, [mode, lang]);
  await context.route('**/api/v1/preferences', async (route) => {
    if (route.request().method() !== 'GET') return route.continue();
    const response = await route.fetch();
    const body = await response.json();
    body.preferences = { ...body.preferences, dashboard_range: DASHBOARD_RANGE };
    return route.fulfill({ response, json: body });
  });
  const page = await context.newPage();
  try {
    await page.goto(`${base}${routePath}`, { waitUntil: 'networkidle' });
    const password = page.locator('#auth-password');
    await password.fill('demo');
    await password.press('Enter');
    await page.waitForFunction(hasReadmeScreenshotContent, contentSelectorFor(routePath, viewport), { timeout: 30_000 });
    await page.evaluate(() => document.fonts.ready);
    // Charts draw on animation frames after their data arrives; two frames settle them.
    await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    if (lang === 'zh' && !(await page.evaluate(hasHanGlyphs))) {
      throw new Error(
        'this browser cannot draw Han glyphs, so the Chinese screenshots would contain replacement boxes; ' +
          'install a Simplified Chinese font (for example `fonts-noto-cjk`) before running `pnpm readme:screenshots`',
      );
    }
    const background = await page.evaluate(() => getComputedStyle(document.body).backgroundColor);
    await page.waitForFunction(hasReadmeScreenshotContent, contentSelectorFor(routePath, viewport), { timeout: 30_000 });
    const clip = contentOnly ? await contentPaneClip(page, viewport) : undefined;
    const png = await page.screenshot({ type: 'png', ...(clip ? { clip } : {}) });
    return { dataUrl: `data:image/png;base64,${png.toString('base64')}`, background };
  } finally {
    await context.close();
  }
}

const WINDOW_CSS = `
  * { box-sizing: border-box; margin: 0; }
  html, body { background: transparent; }
  body { font-family: -apple-system, 'Segoe UI', sans-serif; }
  #stage { display: inline-block; padding: 36px 44px 60px; }
  .window { position: relative; width: 1200px; border-radius: 14px; overflow: hidden;
    box-shadow: 0 0 0 1px rgba(128, 128, 128, 0.32), 0 28px 60px -18px rgba(0, 0, 0, 0.45); }
  .layer { display: block; }
  .layer + .layer { position: absolute; inset: 0; }
  .bar { height: 34px; display: flex; align-items: center; gap: 7px; padding: 0 14px; }
  .bar i { width: 11px; height: 11px; border-radius: 50%; background: rgba(128, 128, 128, 0.45); }
  .layer img { display: block; width: 100%; }
  .split { clip-path: polygon(58% 0, 100% 0, 100% 100%, 42% 100%); }
  .divider { position: absolute; inset: 0; width: 100%; height: 100%;
    filter: drop-shadow(-2px 0 3px rgba(0, 0, 0, 0.22)); }
`;

function windowLayer(shot, className = '') {
  return `<div class="layer ${className}" style="background:${shot.background}">
    <div class="bar"><i></i><i></i><i></i></div><img src="${shot.dataUrl}"></div>`;
}

export function windowDocument(first, second) {
  // The bevel covers clipped glyphs where the hero's two theme captures meet.
  const split = second ? `${windowLayer(second, 'split')}
    <svg class="divider" viewBox="0 0 100 100" preserveAspectRatio="none">
      <line x1="58" y1="0" x2="42" y2="100" stroke="#c5c7ca"
        stroke-width="6" vector-effect="non-scaling-stroke" />
      <line x1="58" y1="0" x2="42" y2="100" stroke="#fafafa"
        stroke-width="3" vector-effect="non-scaling-stroke" />
    </svg>` : '';
  return `<style>${WINDOW_CSS}</style><div id="stage"><div class="window">
    ${windowLayer(first)}${split}</div></div>`;
}

const PHONE_CSS = `
  * { box-sizing: border-box; margin: 0; }
  html, body { background: transparent; }
  body { font-family: -apple-system, 'Segoe UI', sans-serif; }
  #stage { display: inline-flex; gap: 56px; padding: 36px 44px 64px; align-items: flex-start; }
  .phone { position: relative; width: 318px; padding: 9px; border-radius: 50px; background: #0c0c0e;
    box-shadow: 0 0 0 1.5px #3a3a40, 0 30px 60px -20px rgba(0, 0, 0, 0.55); }
  .phone:nth-child(2) { margin-top: 44px; }
  .screen { border-radius: 41px; overflow: hidden; }
  .status { height: 38px; display: flex; align-items: flex-end; justify-content: space-between;
    padding: 0 26px 6px; font-size: 12.5px; font-weight: 600; letter-spacing: 0.01em; }
  .island { position: absolute; top: 19px; left: 50%; width: 86px; height: 24px; margin-left: -43px;
    border-radius: 12px; background: #0c0c0e; }
  .battery { width: 22px; height: 11px; margin-bottom: 2px; padding: 1.5px; border: 1px solid currentColor;
    border-radius: 3.5px; opacity: 0.85; }
  .battery::after { content: ''; display: block; width: 78%; height: 100%; border-radius: 1.5px; background: currentColor; }
  .screen img { display: block; width: 100%; }
`;

function phoneDocument(shots) {
  const phones = shots.map((shot) => {
    const ink = shot.mode === 'dark' ? '#f2f2f2' : '#18181b';
    return `<div class="phone"><div class="screen" style="background:${shot.background}">
      <div class="status" style="color:${ink}"><span>9:41</span><span class="battery"></span></div>
      <img src="${shot.dataUrl}"></div><div class="island"></div></div>`;
  });
  return `<style>${PHONE_CSS}</style><div id="stage">${phones.join('')}</div>`;
}

/**
 * The variant a phone-width reader gets: the page's own phone layout at close to its
 * native size.
 *
 * A desktop capture is about 1200 CSS px wide, and a README column on a phone is about
 * 350, so its 13px labels would land near 4px. This one is 390 CSS px of content drawn
 * at ~0.85, which is what keeps the filters and headers legible without opening the
 * original. The frame stays minimal: every pixel of bezel is a pixel of legibility.
 */
const NARROW_CSS = `
  * { box-sizing: border-box; margin: 0; }
  html, body { background: transparent; }
  #stage { display: inline-block; padding: 16px; }
  .screen { width: 390px; border-radius: 16px; overflow: hidden;
    box-shadow: 0 0 0 1px rgba(128, 128, 128, 0.32), 0 18px 40px -14px rgba(0, 0, 0, 0.45); }
  .screen img { display: block; width: 100%; }
`;

function narrowDocument(shot) {
  return `<style>${NARROW_CSS}</style><div id="stage"><div class="screen"
    style="background:${shot.background}"><img src="${shot.dataUrl}"></div></div>`;
}

/**
 * Renders a composition and writes it as WebP with its transparent margin intact.
 *
 * Chromium screenshots are PNG or JPEG only, and a 2x PNG of a dashboard is several
 * megabytes; re-encoding through a canvas reaches WebP without adding an image
 * library to the toolchain.
 */
async function writeComposition(page, html, file) {
  await page.setContent(html, { waitUntil: 'load' });
  await page.evaluate(() => Promise.all([...document.images].map((image) => image.decode())));
  const png = await page.locator('#stage').screenshot({ type: 'png', omitBackground: true });
  const webp = await page.evaluate(async ([source, quality]) => {
    const image = new Image();
    image.src = source;
    await image.decode();
    const canvas = document.createElement('canvas');
    canvas.width = image.naturalWidth;
    canvas.height = image.naturalHeight;
    canvas.getContext('2d').drawImage(image, 0, 0);
    return canvas.toDataURL('image/webp', quality);
  }, [`data:image/png;base64,${png.toString('base64')}`, WEBP_QUALITY]);
  const target = path.join(outDir, file);
  fs.writeFileSync(target, Buffer.from(webp.slice(webp.indexOf(',') + 1), 'base64'));
  console.log(`${path.relative(root, target)}  ${(fs.statSync(target).size / 1024).toFixed(0)} KiB`);
}

async function main(shotNames) {
  const names = ['hero-split', ...FEATURE_SHOTS.map((shot) => fileNameFor(shot.path)), 'mobile'];
  const unknown = shotNames.filter((name) => !names.includes(name));
  if (unknown.length) throw new Error(`Unknown README screenshots: ${unknown.join(', ')}. Choose from: ${names.join(', ')}`);
  const shouldCapture = (name) => shotNames.length === 0 || shotNames.includes(name);
  fs.mkdirSync(outDir, { recursive: true });
  const stopServer = await startDemoServer();
  const executablePath = (process.env.OMCPA_BROWSER || '').trim();
  const browser = await chromium.launch(executablePath ? { executablePath, headless: true } : { headless: true });
  try {
    const composer = await (await browser.newContext({ deviceScaleFactor: 2 })).newPage();
    for (const lang of LANGUAGES) {
      if (shouldCapture('hero-split')) {
        const [light, dark] = await Promise.all(MODES.map((mode) =>
          capture(browser, { routePath: '/dashboard', mode, lang, viewport: DESKTOP })));
        await writeComposition(composer, windowDocument(light, dark), `hero-split.${lang}.webp`);
      }

      for (const { path: routePath, mode } of FEATURE_SHOTS) {
        const name = fileNameFor(routePath);
        if (!shouldCapture(name)) continue;
        const shot = await capture(browser, { routePath, mode, lang, viewport: DESKTOP, contentOnly: true });
        await writeComposition(composer, windowDocument(shot), `${name}.${lang}.webp`);
        const narrow = await capture(browser, { routePath, mode, lang, viewport: PHONE });
        await writeComposition(composer, narrowDocument(narrow), `${name}.narrow.${lang}.webp`);
      }

      if (shouldCapture('mobile')) {
        const phones = [];
        for (const { path: routePath, mode } of PHONE_SHOTS) {
          phones.push({ ...(await capture(browser, { routePath, mode, lang, viewport: PHONE })), mode });
        }
        await writeComposition(composer, phoneDocument(phones), `mobile.${lang}.webp`);
        await writeComposition(composer, narrowDocument(phones[0]), `mobile.narrow.${lang}.webp`);
      }
    }
  } finally {
    await browser.close();
    stopServer();
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main(process.argv.slice(2)).catch((error) => {
    console.error(error);
    process.exitCode = 1;
  });
}
