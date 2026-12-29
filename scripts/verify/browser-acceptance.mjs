#!/usr/bin/env node
import { guardBrowserContext } from '../acceptance/browser-guard.mjs';
import { launchBrowser, closeBrowser, stopProcess, closeServer, withinBudget } from '../acceptance/lifecycle.mjs';
// Deterministic browser acceptance against an isolated fake CPA by default.
// Set OMCPA_LIVE_CPA=1 to run the separately maintained live-system smoke.

import { isolatedAppEnvironment } from '../acceptance/environment.mjs';
import { execFile, execFileSync, spawn } from 'node:child_process';
import { promisify } from 'node:util';

const execFileAsync = promisify(execFile);
import fs from 'node:fs';
import http from 'node:http';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { setTimeout as delay } from 'node:timers/promises';
import { chromium } from 'playwright-core';
import {
  createFakeCpaServer,
  FAKE_ACCOUNT_SECRET,
  FAKE_CPA_MANAGEMENT_KEY,
  FAKE_PROVIDER_SECRET,
  FAKE_SECOND_PROVIDER_SECRET,
  FAKE_INSTALLED_PLUGIN_LOGO_URL,
  FAKE_UNINSTALLED_PLUGIN_LOGO_URL,
} from '../dev/fake-cpa.mjs';
import { createChecker, measureStable } from '../acceptance/harness.mjs';
import { runRequestListAcceptance } from '../acceptance/request-list.mjs';
import { runApiConnectionsAcceptance } from '../acceptance/api-connections.mjs';
import { runDirectionAcceptance } from '../acceptance/direction.mjs';
import { runMcpAcceptance } from '../acceptance/mcp.mjs';
import { runTooltipHoverAcceptance } from '../acceptance/tooltip-hover.mjs';
import { auditGlyphAlignment } from '../acceptance/glyph-alignment.mjs';
import { auditShadowClipping } from '../acceptance/shadow-clipping.mjs';
import { auditNativePluginHostResponse, isNativePluginHostResponse, settleNativeResponseAudits, runPluginHostedPageAcceptance } from '../acceptance/plugin-host.mjs';
import { createFakeRankingServer, runRankingAcceptance } from '../acceptance/ranking.mjs';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');

const providerSecrets = [FAKE_PROVIDER_SECRET, FAKE_SECOND_PROVIDER_SECRET];
const smokeOnly = process.argv.includes('--smoke');

const temporary = fs.mkdtempSync(path.join(os.tmpdir(), 'omc-e2e-'));
const outputDir = path.join(root, 'tmp/browser-acceptance-failure', path.basename(temporary));
const fixtureVersion = `v0.1.0-e2e-${path.basename(temporary)}`;
const cancellation = new AbortController();
console.log(`Browser acceptance artifacts: ${outputDir}`);
// One master key for the whole run: the app, the seeder and the fingerprint
// assertions must all derive caller-key identities with the same key.
const MASTER_KEY = ['fixture', 'master', 'key', 'for', 'browser', 'acceptance', 'only'].join('-');
const configuredExecutable = process.env.OMCPA_BROWSER_BINARY?.trim();
const executable = configuredExecutable
  ? path.resolve(root, configuredExecutable)
  : path.join(temporary, process.platform === 'win32' ? 'oh-my-cpa.exe' : 'oh-my-cpa');
const configuredSeeder = process.env.OMCPA_SEED_USAGE_BINARY?.trim();
const appLog = [];
const appStderr = [];
const { check, checkEventually, checks, failures } = createChecker();
let appProcess;
let browser;
let network;
let fakeCpa;
let fakeRanking;
let appURL;
let page;
const nativeResponseAudits = [];
const consoleErrors = [];
const pageErrors = [];
const requestFailures = [];
const diagnosticErrors = [];
let browserStop;
let appStop;
const stopBrowser = () => browser ? (browserStop ??= closeBrowser(browser)) : Promise.resolve();
const stopApp = () => appProcess ? (appStop ??= stopProcess(appProcess)) : Promise.resolve();
const onSignal = signal => {
  if (cancellation.signal.aborted) return;
  process.exitCode = signal === 'SIGINT' ? 130 : 143;
  const reason = new Error(`Browser acceptance interrupted by ${signal}`);
  failures.push(reason.message);
  cancellation.abort(reason);
  // Interrupt an active browser operation so the ordinary finally path owns the
  // same cleanup as a failed assertion; no signal-only success path is possible.
  void stopBrowser().catch(error => failures.push(`Browser shutdown: ${error.message}`));
  void stopApp().catch(error => failures.push(`App shutdown: ${error.message}`));
};
const onInterrupt = () => onSignal('SIGINT');
const onTerminate = () => onSignal('SIGTERM');
process.on('SIGINT', onInterrupt);
process.on('SIGTERM', onTerminate);

async function freePort() {
  return await new Promise((resolve, reject) => {
    const server = http.createServer();
    server.once('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const address = server.address();
      server.close((error) => error ? reject(error) : resolve(address.port));
    });
  });
}

async function waitFor(url, timeoutMs = 30000) {
  const deadline = Date.now() + timeoutMs;
  let lastError;
  while (Date.now() < deadline) {
    cancellation.signal.throwIfAborted();
    if (appProcess && (!appProcess.pid || appProcess.exitCode !== null || appProcess.signalCode !== null)) {
      throw new Error(`Acceptance app exited before readiness: ${appProcess.signalCode ?? appProcess.exitCode}`);
    }
    try {
      const response = await fetch(url, { redirect: 'manual', signal: AbortSignal.any([cancellation.signal, AbortSignal.timeout(1000)]) });
      if (response.status > 0) return response;
    } catch (error) {
      lastError = error;
    }
    await delay(150, undefined, { signal: cancellation.signal });
  }
  throw new Error(`timed out waiting for ${url}: ${lastError?.message ?? 'no response'}`);
}

/**
 * The secret sweep: every console route renders on the built binary, lays out within
 * the viewport, and neither its DOM, its browser storage nor any response it read
 * carries the management key or OAuth credential material. Routes whose contract does
 * not include plaintext provider keys also exclude those (`pageSecrets`).
 *
 * A plugin page is the one surface that receives the gateway credential, in the storage
 * entry a CPAMC-native page reads; that contract is asserted in acceptance/plugin-host.mjs,
 * and no console route swept here mirrors it.
 *
 * `routes` is a list of `[route, selector, options?]`.
 */
/**
 * Attaches console, pageerror, requestfailed, and response-body secret-sweep listeners to a page.
 * Each browser tab owns an isolated response audit buffer so parallel route audits never cross-talk.
 */
function attachPageListeners(targetPage, { auditedAssetURLs, isHeatmap503Allowed }) {
  const responseBodies = [];
  const pendingResponseReads = new Map();
  let responseAuditEpoch = 0;
  const responseAudit = {
    bodies: responseBodies,
    async flush(timeoutMs = 5000) {
      const targetEpoch = responseAuditEpoch;
      const deadline = Date.now() + timeoutMs;
      while (Date.now() < deadline) {
        const currentTasks = [];
        for (const [task, meta] of pendingResponseReads) {
          if (meta.epoch === targetEpoch) currentTasks.push(task);
        }
        if (currentTasks.length === 0) return;
        const remaining = Math.max(1, deadline - Date.now());
        await Promise.race([
          Promise.allSettled(currentTasks),
          delay(remaining),
        ]);
      }
      const stuck = [...pendingResponseReads.values()]
        .filter((meta) => meta.epoch === targetEpoch)
        .map((meta) => `${meta.status} ${meta.type} ${meta.url}`);
      if (stuck.length > 0) {
        console.warn(`[responseAudit] timed out waiting for ${stuck.length} response body read(s): ${stuck.join(', ')}`);
      }
    },
    reset() {
      responseAuditEpoch += 1;
      responseBodies.length = 0;
      pendingResponseReads.clear();
    },
  };
  targetPage.on('console', (message) => {
    if (message.type() !== 'error') return;
    if (/status of 401 \(Unauthorized\)/i.test(message.text())) return;
    if (isHeatmap503Allowed()
      && /status of 503/i.test(message.text())
      && /\/assets\/TokenHeatmap3D-[^/?#]+\.js(?:$|\?)/.test(message.location()?.url ?? '')) return;
    consoleErrors.push(message.text());
  });
  targetPage.on('pageerror', (error) => pageErrors.push(error.message));
  targetPage.on('requestfailed', (request) => {
    if (request.failure()?.errorText === 'net::ERR_ABORTED') return;
    requestFailures.push(`${request.method()} ${request.url()} ${request.failure()?.errorText ?? ''}`);
  });
  targetPage.on('response', (response) => {
    if (!response.url().startsWith(appURL)) return;
    if (isNativePluginHostResponse(response.url(), appURL)) {
      const audit = auditNativePluginHostResponse(response, [FAKE_CPA_MANAGEMENT_KEY, FAKE_ACCOUNT_SECRET], check);
      nativeResponseAudits.push(audit);
      return;
    }
    const status = response.status();
    if (status < 200 || status === 204 || status === 304 || (status >= 300 && status < 400)) return;
    const type = response.headers()['content-type'] ?? '';
    if (/event-stream/i.test(type)) return;
    if (!/(json|text|html|yaml|javascript)/i.test(type)) return;
    const url = response.url();
    const isImmutableAsset = url.includes('/assets/');
    if (isImmutableAsset && auditedAssetURLs.has(url)) return;
    const epoch = responseAuditEpoch;
    const readTask = (async () => {
      try {
        const text = await response.text();
        if (epoch === responseAuditEpoch) responseBodies.push(text);
        if (isImmutableAsset && response.ok()) auditedAssetURLs.add(url);
      } catch { /* navigation may dispose a response */ }
    })();
    pendingResponseReads.set(readTask, { epoch, status, type, url });
    readTask.finally(() => pendingResponseReads.delete(readTask));
  });
  return responseAudit;
}

async function auditOneRoute(targetPage, responseAudit, [route, selector, options]) {
  responseAudit.reset();
  await targetPage.goto(`${appURL}${route}`, { waitUntil: 'domcontentloaded' });
  // Wait past ShellLoading and match a settled page selector rather than outer layout
  // wrappers shared with route skeletons (.dashboard-page, .logs-page, .plugins-page,
  // .config-page, .omc-settings-page, .system-page).
  await targetPage.locator('.app-shell:not(.shell-loading)').waitFor({ state: 'visible', timeout: 15000 });
  await targetPage.locator(selector).first().waitFor({ state: 'visible', timeout: 15000 });
  const overflow = await measureStable(
    () => targetPage.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth),
    { page: targetPage, label: `the ${route} overflow measurement` },
  );
  const alignmentViolations = await auditGlyphAlignment(targetPage);
  const shadowClipViolations = await auditShadowClipping(targetPage);
  await responseAudit.flush();
  const { bodyText, stored } = await targetPage.evaluate(async () => {
    const local = Object.fromEntries(Object.entries(localStorage));
    const session = Object.fromEntries(Object.entries(sessionStorage));
    const cacheNames = 'caches' in window ? await caches.keys() : [];
    const indexedDBNames = 'databases' in indexedDB ? (await indexedDB.databases()).map((item) => item.name) : [];
    return {
      bodyText: document.body.innerText,
      stored: JSON.stringify({ local, session, cacheNames, indexedDBNames }),
    };
  });
  check(`${route} renders`, bodyText.length > 0, selector);
  check(`${route} has no document overflow`, overflow <= 1, `overflow=${overflow}`);
  check(`${route} keeps glyph labels cap-band aligned without clipping`,
    alignmentViolations.length === 0,
    alignmentViolations.slice(0, 5).join('; '));
  check(`${route} keeps outset edge shadows unclipped`,
    shadowClipViolations.length === 0,
    shadowClipViolations.slice(0, 5).join('; '));
  const strictSecrets = [FAKE_CPA_MANAGEMENT_KEY, FAKE_ACCOUNT_SECRET];
  for (const value of strictSecrets) {
    check(`${route} excludes management and OAuth credentials`, !bodyText.includes(value) && !stored.includes(value) && !responseAudit.bodies.some((body) => body.includes(value)));
  }
  for (const value of options?.pageSecrets ?? []) {
    check(`${route} excludes fixture credentials`, !bodyText.includes(value) && !stored.includes(value) && !responseAudit.bodies.some((body) => body.includes(value)));
  }
  responseAudit.reset();
}

async function auditRoutes(context, primaryPage, primaryResponseAudit, routes, listenerOptions, { allowedOrigins, registerLogoRoutes }) {
  const workerCount = Math.min(4, routes.length);
  const workers = [{ targetPage: primaryPage, responseAudit: primaryResponseAudit, ownedContext: null, workerNetwork: null }];
  try {
    if (workerCount > 1) {
      const storageState = await context.storageState();
      const extraWorkers = await Promise.all(
        Array.from({ length: workerCount - 1 }, async () => {
          const workerContext = await browser.newContext({
            viewport: { width: 1440, height: 900 },
            serviceWorkers: 'block',
            storageState,
          });
          const workerNetwork = await guardBrowserContext(workerContext, allowedOrigins);
          await registerLogoRoutes(workerContext);
          const tab = await workerContext.newPage();
          return {
            targetPage: tab,
            responseAudit: attachPageListeners(tab, listenerOptions),
            ownedContext: workerContext,
            workerNetwork,
          };
        }),
      );
      workers.push(...extraWorkers);
    }
    let nextIndex = 0;
    await Promise.all(
      workers.map(async ({ targetPage, responseAudit }) => {
        while (nextIndex < routes.length) {
          const entry = routes[nextIndex];
          nextIndex += 1;
          await auditOneRoute(targetPage, responseAudit, entry);
        }
      }),
    );
  } finally {
    await Promise.all(workers.filter((w) => w.ownedContext).map(async (w) => {
      if (w.workerNetwork?.problems?.length && network?.problems) {
        network.problems.push(...w.workerNetwork.problems);
      }
      await w.ownedContext.close().catch(() => {});
    }));
  }
}

async function captureFailureDiagnostics(failedPage) {
  if (!fs.existsSync(outputDir)) console.error(`Browser acceptance diagnostics: ${outputDir}`);
  fs.mkdirSync(outputDir, { recursive: true });
  if (failedPage && !failedPage.isClosed()) {
    for (const [name, capture] of [
      ['screenshot', () => failedPage.screenshot({ path: path.join(outputDir, 'failure.png'), fullPage: true, timeout: 2000 })],
      ['DOM', async () => fs.writeFileSync(path.join(outputDir, 'failure.html'), await withinBudget(failedPage.content(), 2000, 'failure DOM capture'))],
    ]) {
      try { await capture(); }
      catch (error) { diagnosticErrors.push(`${name}: ${error.message}`); }
    }
  }
  fs.writeFileSync(path.join(outputDir, 'app.log'), appLog.join(''));
  fs.writeFileSync(path.join(outputDir, 'failure.json'), JSON.stringify({
    appURL, failures, consoleErrors, pageErrors, requestFailures,
    faults: network?.problems ?? [], diagnosticErrors,
    interrupted: cancellation.signal.aborted,
    interruption: cancellation.signal.reason?.message,
  }, null, 2));
}

try {
  cancellation.signal.throwIfAborted();
  fakeCpa = createFakeCpaServer();
  await new Promise((resolve, reject) => {
    fakeCpa.server.once('error', reject);
    fakeCpa.server.listen(0, '127.0.0.1', resolve);
  });
  const cpaPort = fakeCpa.server.address().port;
  fakeRanking = createFakeRankingServer();
  await new Promise((resolve, reject) => {
    fakeRanking.server.once('error', reject);
    fakeRanking.server.listen(0, '127.0.0.1', resolve);
  });
  const rankingPort = fakeRanking.server.address().port;
  const fakeRankingURL = `http://127.0.0.1:${rankingPort}`;
  const appPort = await freePort();
  appURL = `http://127.0.0.1:${appPort}/omc`;

  // Acceptance runs with ingestion disabled, so the request list would be empty
  // and every list behaviour untestable. Seed a deterministic window through the
  // repository itself (see the fixture's own doc comment) before the app opens
  // the database.
  const seeder = configuredSeeder
    ? path.resolve(root, configuredSeeder)
    : path.join(temporary, process.platform === 'win32' ? 'seed-usage.exe' : 'seed-usage');
  if (configuredExecutable && !fs.existsSync(executable)) {
    throw new Error(`OMCPA_BROWSER_BINARY does not exist: ${executable}`);
  }
  if (configuredSeeder && !fs.existsSync(seeder)) {
    throw new Error(`OMCPA_SEED_USAGE_BINARY does not exist: ${seeder}`);
  }
  const goBuildEnv = { ...process.env, CGO_ENABLED: '0' };
  const [, , launchedBrowser] = await Promise.all([
    configuredExecutable
      ? Promise.resolve()
      : execFileAsync('go', ['build', '-trimpath', '-o', executable, './cmd/oh-my-cpa'], { cwd: root, env: goBuildEnv }),
    configuredSeeder
      ? Promise.resolve()
      : execFileAsync('go', ['build', '-trimpath', '-o', seeder, './scripts/fixture/seed-usage'], { cwd: root, env: goBuildEnv }),
    launchBrowser(chromium, { headless: true }),
  ]);
  browser = launchedBrowser;
  const seedUsage = () => {
    const output = execFileSync(
      seeder,
      [
        '-db',
        path.join(temporary, 'data', 'oh-my-cpa.db'),
        // The seeder must fingerprint with the same master key the app runs with,
        // or a caller-key identity it writes would not be one the app can derive.
        '-master-key',
        MASTER_KEY,
      ],
      { cwd: root, encoding: 'utf8' },
    );
    if (!output.includes('SEED_USAGE_OK')) throw new Error(`seed usage failed: ${output}`);
  };
  seedUsage();
  cancellation.signal.throwIfAborted();
  appProcess = spawn(executable, [], {
    cwd: root,
    env: isolatedAppEnvironment({
      OMCPA_LISTEN_ADDR: `127.0.0.1:${appPort}`,
      OMCPA_BASE_PATH: '/omc',
      OMCPA_DATA_DIR: path.join(temporary, 'data'),
      // The console would otherwise read in whatever language Chromium asks for, which is the
      // runner's locale rather than anything this suite asserts. Pinning it keeps a run
      // reproducible on a developer's machine and in CI alike.
      OMCPA_DEFAULT_LANGUAGE: 'zh',
      OMCPA_RANKING_SERVICE_URL: fakeRankingURL,
      OMCPA_MASTER_KEY: MASTER_KEY,
      OMCPA_CPA_BASE_URL: `http://127.0.0.1:${cpaPort}`,
      OMCPA_CPA_MANAGEMENT_KEY: FAKE_CPA_MANAGEMENT_KEY,
      OMCPA_CPA_USAGE_ADDR: '',
      OMCPA_USAGE_INGEST_ENABLED: 'false',
      // Release checking is off, for the reason every other outbound integration is off here:
      // this suite must be hermetic. The app would otherwise fetch published versions from
      // `api.github.com`, which spends an allowance shared per address, makes the run depend on a
      // third party being reachable, and leaves whoever runs the gate reading a rate-limit error
      // where a version should be.
      //
      // Both switches are set, and that is the correction of an earlier mistake: disabling the
      // sweep alone does not stop the traffic. The sweep's first run is a full interval away and
      // never fires inside a two-minute run, while this suite does visit `/system`
      // (`configuration-plugins.mjs`), whose page checks on open. The second switch turns that
      // check off, which is what actually makes the run hermetic.
      OMCPA_UPDATE_CHECK_ENABLED: 'false',
      OMCPA_UPDATE_CHECK_ON_PAGE_LOAD: 'false',
      OMCPA_PUBLIC_URL: '',
      OMCPA_VERSION: fixtureVersion,
    }),
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  appProcess.stdout.on('data', (chunk) => appLog.push(chunk.toString()));
  appProcess.stderr.on('data', (chunk) => {
    const text = chunk.toString();
    appLog.push(text);
    appStderr.push(text);
  });
  appProcess.once('exit', (code) => {
    if (code !== null && code !== 0) appLog.push(`app exited with ${code}`);
  });

  const appExited = new Promise((_, reject) => {
    appProcess.once('error', reject);
    appProcess.once('exit', (code, signal) => reject(new Error(`Acceptance app exited: ${signal ?? code}`)));
  });
  const health = await Promise.race([waitFor(`${appURL}/api/healthz`), appExited]);
  const identity = await health.json();
  if (identity.version !== fixtureVersion) throw new Error('Acceptance port is served by an unrelated process');
  check('console API sends report-only CSP permitting external HTTP(S) images and no enforced global CSP',
    health.headers.get('content-security-policy-report-only')?.includes("img-src 'self' data: blob: http: https:")
    && !health.headers.get('content-security-policy')
    && health.headers.get('referrer-policy') === 'no-referrer');
  const faviconResponse = await fetch(`${appURL}/favicon.svg`, { signal: cancellation.signal });
  check('console serves same-origin /favicon.svg',
    faviconResponse.status === 200 && (faviconResponse.headers.get('content-type') ?? '').includes('image/svg+xml'),
    `status=${faviconResponse.status}`);
  cancellation.signal.throwIfAborted();
  const redirect = await fetch(appURL, { redirect: 'manual', signal: cancellation.signal });
  check('startup prints build info banner on stderr', appStderr.join('').includes(`Oh My CPA Version: ${fixtureVersion}, Commit: `));
  check('fixture startup ignores operator dotenv files', !appLog.join('').includes('loaded environment file'));
  check('/omc redirects to /omc/', redirect.status === 308 && redirect.headers.get('location') === '/omc/', `status=${redirect.status}`);

  cancellation.signal.throwIfAborted();
  const allowedOrigins = [appURL, fakeRankingURL, FAKE_INSTALLED_PLUGIN_LOGO_URL, FAKE_UNINSTALLED_PLUGIN_LOGO_URL];
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: 'block' });
  network = await guardBrowserContext(context, allowedOrigins);
  page = await context.newPage();
  const externalImageReferers = new Map();
  // These two declared images are synthetic; no publisher is contacted by acceptance.
  const registerLogoRoutes = async (targetContext) => {
    for (const logoURL of [FAKE_INSTALLED_PLUGIN_LOGO_URL, FAKE_UNINSTALLED_PLUGIN_LOGO_URL]) {
      await targetContext.route(logoURL, (route) => {
        externalImageReferers.set(logoURL, route.request().headers().referer ?? '');
        return route.fulfill({
          contentType: 'image/svg+xml',
          body: '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect width="24" height="24" fill="#2a78d6"/></svg>',
        });
      });
    }
  };
  await registerLogoRoutes(context);
  const auditedAssetURLs = new Set();
  let allowInjectedHeatmap503 = false;
  const listenerOptions = { auditedAssetURLs, isHeatmap503Allowed: () => allowInjectedHeatmap503 };
  const responseAudit = attachPageListeners(page, listenerOptions);

  const legacyConnectionTarget = '?provider=codex-0&source=acceptance%20login#details';
  const initialDocument = await page.goto(`${appURL}/ai-providers${legacyConnectionTarget}`, { waitUntil: 'domcontentloaded' });
  const initialHeaders = initialDocument?.headers() ?? {};
  check('console document sends report-only CSP allowing external HTTP(S) images',
    (initialHeaders['content-security-policy-report-only'] ?? '').includes("img-src 'self' data: blob: http: https:")
    && !initialHeaders['content-security-policy']
    && initialHeaders['referrer-policy'] === 'no-referrer',
    `report-only=${initialHeaders['content-security-policy-report-only'] ?? ''} enforced=${initialHeaders['content-security-policy'] ?? ''} referrer=${initialHeaders['referrer-policy'] ?? ''}`);
  await page.locator('input[type="password"]').waitFor({ state: 'visible' });
  check('unauthenticated route shows sign-in', await page.locator('input[type="password"]').isVisible());

  const loginLanguage = page.getByRole('button', { name: '界面语言', exact: true });
  const loginLanguageMenu = page.getByRole('menu');
  await loginLanguage.press('ArrowDown');
  await loginLanguageMenu.waitFor({ state: 'visible' });
  await page.keyboard.press('Escape');
  await checkEventually('closing the sign-in language menu returns keyboard focus to its trigger',
    () => loginLanguage.and(page.locator(':focus')).isVisible());
  await loginLanguage.press('ArrowDown');
  await loginLanguageMenu.getByRole('menuitemradio', { name: /English/ }).click();
  await checkEventually('the sign-in language menu switches the document language',
    () => page.locator('html[lang="en"]').count());

  await page.locator('input[type="password"]').fill('wrong-fixture-key');
  await page.locator('button[type="submit"]').click();
  await page.locator('.auth-alert').waitFor({ state: 'visible' });
  check('invalid sign-in is rejected', await page.locator('.auth-alert').isVisible());
  await page.locator('input[type="password"]').fill(FAKE_CPA_MANAGEMENT_KEY);
  // The page spends `?provider=` as it opens the connection, so the address is caught as it passes.
  const canonicalTarget = page.waitForURL(({ href }) => href === `${appURL}/api-connections${legacyConnectionTarget}`, { waitUntil: 'commit', timeout: 15000 })
    .then(() => true, () => false);
  await page.locator('button[type="submit"]').click();
  await page.locator('.app-shell:not(.shell-loading)').waitFor({ state: 'visible', timeout: 15000 });
  check('valid sign-in creates an administrator session', await page.locator('.app-shell:not(.shell-loading)').isVisible());
  check('sign-in from an old connection bookmark preserves the canonical target, query, and hash', await canonicalTarget);
  await checkEventually('sign-in from an old bookmark opens the requested connection',
    async () => {
      const endpoint = page.getByRole('dialog').getByRole('textbox', { name: /接入端点 Base URL|Endpoint Base URL/ });
      return await endpoint.isVisible() && (await endpoint.inputValue()) === 'https://provider.example.test';
    });

  await page.goto(`${appURL}/omc-settings#language`, { waitUntil: 'domcontentloaded' });
  // The signed-in connection editor is allowed to read its own keys. Keep those
  // responses out of the subsequent per-route audit.
  responseAudit.reset();
  await page.getByRole('combobox', { name: 'Language', exact: true }).click();
  await page.getByRole('combobox', { name: 'Language search', exact: true }).fill('tieng');
  const languageOptions = page.getByRole('listbox', { name: 'Language' }).getByRole('option');
  await checkEventually('the settings language search filters to the matching option',
    async () => (await languageOptions.count()) === 1 && await languageOptions.filter({ hasText: 'Tiếng Việt' }).isVisible());
  await languageOptions.filter({ hasText: 'Tiếng Việt' }).click();
  await checkEventually('settings can switch to the on-demand Vietnamese catalog',
    () => page.locator('html[lang="vi-VN"]').count());

  const desktopViewport = page.viewportSize();
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('button', { name: 'Công cụ console' }).click();
  await page.getByRole('group', { name: 'Công cụ console' }).getByRole('combobox', { name: 'Ngôn ngữ' }).click();
  const languageSheet = page.getByRole('dialog', { name: /^(Ngôn ngữ|界面语言)$/ });
  await languageSheet.getByRole('option', { name: /简体中文/ }).click();
  await checkEventually('selecting a language in the phone tools sheet applies it and closes the sheet',
    async () => (await page.locator('html[lang="zh-CN"]').count()) === 1 && !(await languageSheet.isVisible()));
  await page.setViewportSize(desktopViewport);

  const withProviderSecrets = { pageSecrets: providerSecrets };
  // Run pure-HTTP MCP acceptance in parallel with the read-only route sweep.
  await Promise.all([
    auditRoutes(context, page, responseAudit, [
      ['/dashboard', '.dashboard-page:has(.heatmap-panel .heatmap-stage):has([data-testid="dashboard-credential-quota"]):has(.dashboard-providers-section .provider-list-panel) .tile-head', withProviderSecrets],
      ['/trends', '[data-testid="trends-page"]:has([data-testid="trends-quota"]:not([aria-busy])):has([data-testid="trends-mover"]) [data-testid="trends-lane-other_failures"]', withProviderSecrets],
      ['/agent', '[data-testid="agent-page"]', withProviderSecrets],
      ['/playground', '[data-testid="playground-empty"]', withProviderSecrets],
      ['/model-square', '.model-square-page [data-model-identity]', withProviderSecrets],
      // API Connections and client key management show plaintext keys by contract.
      ['/api-connections', '.api-connections-page'],
      ['/oauth-management', '.oauth-management-page', withProviderSecrets],
      ['/api-keys', '[data-testid="keys-count"]'],
      ['/routing', '[data-testid="routing-page"] [data-member]', withProviderSecrets],
      ['/usage/events', '.usage-events-page', withProviderSecrets],
      ['/pricing', '[data-testid="pricing-page"]', withProviderSecrets],
      ['/logs', '.logs-page .log-line', withProviderSecrets],
      ['/audit', '[data-testid="audit-page"]', withProviderSecrets],
      ['/plugins', '.plugins-page [data-plugin-panel="installed"]', withProviderSecrets],
      ['/plugins/store', '[data-plugin-panel="store"]', withProviderSecrets],
      ['/plugins/settings', '[data-plugin-panel="settings"]', withProviderSecrets],
      ['/config', '.config-page .config-workbench'],
      ['/omc-settings', '.omc-settings-page .terminal-title', withProviderSecrets],
      ['/system', '.system-page [data-testid="sys-card-versions"]', withProviderSecrets],
      // Retired paths still land on the page that replaced them.
      ['/ai-providers', '.api-connections-page'],
      ['/oauth', '.oauth-management-page', withProviderSecrets],
      ['/quota', '.oauth-management-page', withProviderSecrets],
      ['/auth-files', '.oauth-management-page', withProviderSecrets],
    ], listenerOptions, { allowedOrigins, registerLogoRoutes }),
    runMcpAcceptance({ appURL, page, check }),
  ]);

  await page.goto(`${appURL}/plugins/store`, { waitUntil: 'domcontentloaded' });
  // Both cards draw the artwork their registry publishes: a store is how an operator picks a
  // plugin, so its marks cannot be a privilege of the entries already installed.
  for (const [storeID, logoURL] of [['official/fixture-logger', FAKE_INSTALLED_PLUGIN_LOGO_URL], ['official/fixture-limiter', FAKE_UNINSTALLED_PLUGIN_LOGO_URL]]) {
    const cardArtwork = page.locator(`[data-store-id="${storeID}"] img`);
    await cardArtwork.waitFor({ state: 'visible' });
    await cardArtwork.evaluate((image) => image.decode());
    check(`the ${storeID} store card loads the artwork its registry publishes`,
      await cardArtwork.getAttribute('src') === logoURL);
    check(`external plugin artwork ${storeID} loads without a Referer header`,
      externalImageReferers.has(logoURL) && externalImageReferers.get(logoURL) === '',
      `referer=${externalImageReferers.get(logoURL)}`);
  }
  const frameCsp = await page.locator('meta[http-equiv="Content-Security-Policy"]').getAttribute('content');
  check('console document retains enforced frame-src CSP meta policy', frameCsp === "frame-src 'self' blob:", frameCsp ?? '');

  await runRequestListAcceptance({ appURL, page, check });
  await runTooltipHoverAcceptance({ appURL, page, check });
  await runDirectionAcceptance({
    browser, appURL, storageState: await context.storageState(), check,
    artifactDirectory: path.join(root, 'tmp/browser-direction'),
    allowedOrigins, registerLogoRoutes, smokeOnly,
  });

  // Controlled optional-chunk fault injection (Three.js / WebGL software render in headless Chromium)
  // runs in full acceptance on main/release/full-ci; smoke verifies the route sweep and core flows.
  if (!smokeOnly) {
    const heatmap3DRoute = /\/assets\/TokenHeatmap3D-[^/?#]+\.js(?:$|\?)/;
    let failHeatmap3D = true;
    let heatmap3DRequests = 0;
    let heatmap3D503Hits = 0;
    let dashboardDocRequests = 0;
    let mainFrameNavigations = 0;
    const onDocumentRequest = (request) => {
      if (request.resourceType() === 'document') dashboardDocRequests += 1;
    };
    const onMainFrameNavigated = (frame) => {
      if (frame === page.mainFrame()) mainFrameNavigations += 1;
    };
    allowInjectedHeatmap503 = true;
    await page.route(heatmap3DRoute, (route) => {
      heatmap3DRequests += 1;
      if (failHeatmap3D) {
        heatmap3D503Hits += 1;
        return route.fulfill({
          status: 503,
          contentType: 'text/plain; charset=utf-8',
          headers: { 'cache-control': 'no-store' },
          body: 'Service Unavailable',
        });
      }
      return route.continue();
    });
    try {
      await page.goto(`${appURL}/dashboard`, { waitUntil: 'domcontentloaded' });
      await page.locator('.app-shell:not(.shell-loading)').waitFor({ state: 'visible', timeout: 15_000 });
      const heatmapGrid = page.locator('.heatmap-panel .heatmap-grid');
      await heatmapGrid.waitFor({ state: 'visible', timeout: 15_000 });
      check('cold dashboard Grid render keeps the 3D heatmap module deferred', heatmap3DRequests === 0, `requests=${heatmap3DRequests}`);

      const originBefore = await page.evaluate(() => performance.timeOrigin);
      page.on('request', onDocumentRequest);
      page.on('framenavigated', onMainFrameNavigated);

      const radio3d = page.locator('.heatmap-view-toggle').getByRole('radio', { name: '3D', exact: true });
      const checkedBeforeFocus = await radio3d.getAttribute('aria-checked');
      const prefetch503 = page.waitForResponse(
        (response) => /\/assets\/TokenHeatmap3D-[^/]+\.js/.test(response.url()) && response.status() === 503,
        { timeout: 15_000 },
      );
      await radio3d.focus();
      await prefetch503;
      await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));

      const originAfterFocus = await page.evaluate(() => performance.timeOrigin);
      const checkedAfterFocus = await radio3d.getAttribute('aria-checked');
      const focusRetained = await radio3d.evaluate((element) => document.activeElement === element);
      const alertCountAfterFocus = await page.locator('.heatmap-panel .heatmap-stale-alert').count();
      check(
        'failed 3D heatmap focus prefetch keeps the dashboard document, Grid view, and focus intact',
        heatmap3D503Hits === 1
          && dashboardDocRequests === 0
          && mainFrameNavigations === 0
          && originAfterFocus === originBefore
          && checkedBeforeFocus === 'false'
          && checkedAfterFocus === 'false'
          && focusRetained
          && await heatmapGrid.isVisible()
          && alertCountAfterFocus === 0,
        `hits=${heatmap3D503Hits} docs=${dashboardDocRequests} navs=${mainFrameNavigations} sameOrigin=${originAfterFocus === originBefore} before=${checkedBeforeFocus} after=${checkedAfterFocus} focused=${focusRetained} alerts=${alertCountAfterFocus}`,
      );

      const explicit503 = page.waitForResponse(
        (response) => /\/assets\/TokenHeatmap3D-[^/]+\.js/.test(response.url()) && response.status() === 503,
        { timeout: 15_000 },
      );
      await radio3d.click();
      await explicit503;
      const heatmapAlert = page.locator('.heatmap-panel .heatmap-stale-alert');
      await heatmapAlert.waitFor({ state: 'visible', timeout: 15_000 });
      await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));

      const originAfterClick = await page.evaluate(() => performance.timeOrigin);
      const stage3dCount = await page.locator('[data-testid="heatmap-3d-stage"]').count();
      const retryButton = heatmapAlert.getByRole('button');
      check(
        'explicit 3D switch during a chunk fault shows panel fallback and Retry without reloading',
        heatmap3D503Hits >= 2
          && dashboardDocRequests === 0
          && mainFrameNavigations === 0
          && originAfterClick === originBefore
          && await heatmapGrid.isVisible()
          && stage3dCount === 0
          && await retryButton.isVisible(),
        `hits=${heatmap3D503Hits} docs=${dashboardDocRequests} navs=${mainFrameNavigations} sameOrigin=${originAfterClick === originBefore} stage3d=${stage3dCount}`,
      );

      allowInjectedHeatmap503 = false;
      failHeatmap3D = false;
      const recovered200 = page.waitForResponse(
        (response) => /\/assets\/TokenHeatmap3D-[^/?#]+\.js\?retry=1(?:$|&)/.test(response.url()) && response.status() === 200,
        { timeout: 15_000 },
      );
      await retryButton.click();
      await recovered200;
      const canvas3d = page.locator('[data-testid="heatmap-3d-stage"] canvas.heatmap-3d-canvas');
      await canvas3d.waitFor({ state: 'visible', timeout: 15_000 });
      const originAfterRetry = await page.evaluate(() => performance.timeOrigin);
      check(
        'retrying 3D heatmap after fault recovery mounts the canvas in the same document',
        dashboardDocRequests === 0
          && mainFrameNavigations === 0
          && originAfterRetry === originBefore
          && (await heatmapAlert.count()) === 0
          && await canvas3d.isVisible(),
        `docs=${dashboardDocRequests} navs=${mainFrameNavigations} sameOrigin=${originAfterRetry === originBefore}`,
      );

      await page.locator('.heatmap-view-toggle').getByRole('radio', { name: /^(网格|Grid)$/ }).click();
      await heatmapGrid.waitFor({ state: 'visible', timeout: 15_000 });
      await checkEventually(
        'switching back from recovered 3D heatmap persists locally and unmounts the 3D stage',
        async () => {
          const [stageCount, storedView] = await Promise.all([
            page.locator('[data-testid="heatmap-3d-stage"]').count(),
            page.evaluate(() => window.localStorage.getItem('omc:pref:omc_heatmap_view')),
          ]);
          return stageCount === 0 && storedView === '"grid"';
        },
      );
    } finally {
      allowInjectedHeatmap503 = false;
      page.off('request', onDocumentRequest);
      page.off('framenavigated', onMainFrameNavigated);
      await page.unroute(heatmap3DRoute);
    }
  }
  if (!smokeOnly) {
    await runRankingAcceptance({ appURL, page, check, checkEventually, fakeRanking, fakeRankingURL });
    await runApiConnectionsAcceptance({ appURL, page, checkEventually });
    await runPluginHostedPageAcceptance({ appURL, page, check });
  }

  // The installed page observes updates without a manual check. Replacing that
  // installed copy must withdraw both its row action and the shared navigation reminder.
  await page.goto(`${appURL}/plugins`, { waitUntil: 'domcontentloaded' });
  const loggerRow = page.locator('[data-plugin-id="fixture-logger"]');
  const updateAction = loggerRow.getByTestId('plugin-row-update');
  const pluginReminder = page.locator('[data-route-path="/plugins"] [data-testid="nav-update-dot"]');
  await checkEventually('installed plugins discover available updates automatically', () => updateAction.isVisible());
  await checkEventually('plugin navigation shows the observed update', () => pluginReminder.isVisible());
  const storeReadsBefore = fakeCpa.requests.filter(request => request.path === '/v8/management/plugins/store').length;
  await page.getByTestId('plugin-check-updates').click();
  await checkEventually('manual plugin checks reread the gateway store',
    () => fakeCpa.requests.filter(request => request.path === '/v8/management/plugins/store').length > storeReadsBefore);
  await updateAction.click();
  const updateDialog = page.getByRole('dialog');
  await updateDialog.getByRole('button', { name: /^(更新|Update)$/ }).click();
  await checkEventually('updating a plugin withdraws its navigation reminder', () => pluginReminder.count().then(count => count === 0));
  await checkEventually('updated installed rows show the new version', async () =>
    await updateAction.count() === 0 && (await loggerRow.textContent()).includes('v1.1.0'));

  await Promise.all(nativeResponseAudits);

  await context.clearCookies();
  await page.goto(`${appURL}/dashboard`, { waitUntil: 'domcontentloaded' });
  // Waited for rather than read once: without the sign-in form in the DOM, the
  // assertion below would report the same failure whether the session expired or
  // the page simply had not booted yet.
  await checkEventually(
    'expired session returns to sign-in',
    () => page.locator('input[type="password"]').isVisible(),
    { timeoutMs: 15000 },
  );
  check('fake CPA received authenticated management calls', fakeCpa.requests.some((request) => request.path === '/v8/management/credentials'));
} catch (error) {
  console.error(error.stack || error.message);
  failures.push(error.message);
} finally {
  try {
    if (failures.length > 0 || cancellation.signal.aborted) await captureFailureDiagnostics(page);
  } finally {
    try {
      await stopBrowser().catch(error => { failures.push(`Browser teardown: ${error.message}`); throw error; });
      await settleNativeResponseAudits(nativeResponseAudits, check);
      if (network) check('built console makes no undeclared outbound network requests', !network.problems.some(problem => problem.kind === 'outbound'));
      if (page) {
        check('browser console has no unexplained errors', consoleErrors.length === 0, consoleErrors.join(' | '));
        check('browser has no page errors', pageErrors.length === 0, pageErrors.join(' | '));
        check('same-origin requests did not fail', requestFailures.length === 0, requestFailures.join(' | '));
      }
    }
    finally {
      try { await stopApp().catch(error => { failures.push(`App teardown: ${error.message}`); throw error; }); }
      finally {
        try {
          if (fakeCpa) await closeServer(fakeCpa.server).catch(error => { failures.push(`Fixture teardown: ${error.message}`); throw error; });
          if (fakeRanking) await closeServer(fakeRanking.server).catch(error => { failures.push(`Ranking fixture teardown: ${error.message}`); throw error; });
        }
        finally {
          fs.rmSync(temporary, { recursive: true, force: true });
          process.removeListener('SIGINT', onInterrupt);
          process.removeListener('SIGTERM', onTerminate);
          // Teardown may expose a late network/native audit failure. Keep that
          // evidence too, even if all exercise steps had already passed.
          if (failures.length > 0 || cancellation.signal.aborted) await captureFailureDiagnostics();
        }
      }
    }
  }
}

if (failures.length > 0) {
  console.error(`\n${failures.length} acceptance check(s) failed.`);
  if (appLog.length > 0) console.error(appLog.join('').slice(-8000));
  process.exitCode ??= 1;
} else {
  const mode = smokeOnly ? ' (smoke)' : '';
  console.log(`\n${checks.length} deterministic browser checks passed${mode}.`);
}
