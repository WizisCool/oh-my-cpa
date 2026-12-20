import fs from 'node:fs';
import path from 'node:path';
import { guardBrowserContext } from './browser-guard.mjs';

/** Test-only registry fixture over the shipped bundle: no fake locale or production direction knob. */
export async function runDirectionAcceptance({ browser, appURL, storageState, check, artifactDirectory, allowedOrigins, registerLogoRoutes }) {
  const routes = [
    ['/dashboard', '.dashboard-page .tile-head'],
    ['/api-connections', '.api-connections-page'],
    ['/api-keys', '.keys-page'],
    ['/oauth-management', '.oauth-management-page'],
    ['/usage/events', '.usage-events-page'],
    ['/pricing', '[data-testid="pricing-page"]'],
    ['/config', '.config-page .config-workbench'],
    ['/omc-settings', '.omc-settings-page .terminal-title'],
    ['/agent', '[data-testid="agent-page"]'],
    ['/playground', '[data-testid="playground-empty"]'],
  ];
  for (const [mode, viewport] of [
    ['light', { width: 1440, height: 900 }],
    ['dark', { width: 1440, height: 900 }],
    ['light', { width: 390, height: 844 }],
    ['dark', { width: 390, height: 844 }],
  ]) {
    const context = await browser.newContext({ viewport, storageState, serviceWorkers: 'block', colorScheme: mode });
    let patched = 0;
    try {
      const network = await guardBrowserContext(context, allowedOrigins);
      await registerLogoRoutes(context);
      // The fixture changes an existing registry row only in this browser's response. It still
      // runs I18nProvider, ConsoleDirectionProvider and every production layout unchanged.
      await context.route(`${new URL(appURL).origin}/**/assets/*.js`, async route => {
        const response = await route.fetch();
        const original = await response.text();
        const body = original.replace(/(\{id:"en",name:"English",code:"EN",locale:"en",dir:)"ltr"(\})/g, (_match, before, after) => {
          patched += 1;
          return `${before}"rtl"${after}`;
        });
        await route.fulfill({ response, body });
      });
      await context.addInitScript(({ mode, origin }) => {
        if (window !== window.top || location.origin !== origin) return;
        localStorage.setItem('omc-lang', 'en');
        localStorage.setItem('omc-theme', JSON.stringify({
          mode, palettes: { dark: 'omc-dark', light: 'omc-light' }, custom: {}, riseHue: 'danger', dirty: true,
        }));
      }, { mode, origin: new URL(appURL).origin });
      const page = await context.newPage();
      for (const [route, ready] of routes) {
        await page.goto(`${appURL}${route}`, { waitUntil: 'domcontentloaded' });
        await page.locator(ready).first().waitFor({ state: 'visible' });
        check(`RTL registry reaches the document on ${route} (${mode})`, await page.locator('html[lang="en"][dir="rtl"]').count() === 1);
        check(`RTL ${route} uses the requested theme (${mode})`, await page.locator(`html[data-theme-mode="${mode}"]`).count() === 1);
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth > innerWidth + 1);
        check(`RTL ${route} fits its viewport (${mode})`, !overflow);
        if (viewport.width > 900) {
          const rail = await page.locator('.app-sider').boundingBox();
          const body = await page.locator('.app-body').boundingBox();
          check(`RTL navigation leads from the right on ${route}`, rail !== null && body !== null && rail.x >= body.x + body.width - 1);
        }
        if (route === '/dashboard') {
          const navigationGlyph = page.locator('.app-header .rtl-mirror').first();
          check(`RTL navigation glyphs mirror without transforming their controls (${mode}, ${viewport.width})`, await navigationGlyph.evaluate(node => getComputedStyle(node).scale) === '-1 1');
          if (viewport.width <= 900) {
            await page.getByRole('button', { name: 'Open navigation' }).click();
            const navigation = page.getByRole('dialog', { name: 'Navigation' });
            await navigation.waitFor({ state: 'visible' });
            check(`RTL phone navigation opens on the right (${mode})`, await navigation.getAttribute('data-side') === 'right');
            await page.keyboard.press('Escape');
            await navigation.waitFor({ state: 'hidden' });
          }
          fs.mkdirSync(artifactDirectory, { recursive: true });
          await page.screenshot({ path: path.join(artifactDirectory, `rtl-dashboard-${mode}-${viewport.width}.png`) });
        }
      }
      // Dispose the authenticated tree before withdrawing its cookie: its pending preference
      // synchronization must not race the fixture's deliberate sign-out.
      await page.goto('about:blank');
      await context.clearCookies();
      // AuthGate probes the preference bootstrap while checking the deliberately expired session.
      // Admit only that exact, bounded authentication refusal, not failures on signed-in routes.
      network.expect({ kind: 'console', url: new RegExp(`^${appURL.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}/api/v1/preferences$`), message: /^Failed to load resource: the server responded with a status of 401 \(Unauthorized\)$/, count: 1 });
      await page.goto(`${appURL}/dashboard`, { waitUntil: 'domcontentloaded' });
      await page.locator('input[type="password"]').waitFor({ state: 'visible' });
      check(`sign-in resolves RTL before authentication (${mode}, ${viewport.width})`, await page.locator('html[lang="en"][dir="rtl"]').count() === 1);
      check(`sign-in keeps its credential field LTR (${mode}, ${viewport.width})`, await page.locator('input[type="password"]').getAttribute('dir') === 'ltr');
      check(`RTL sign-in fits its viewport (${mode}, ${viewport.width})`, await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1));
      check(`the RTL fixture replaced the real registry (${mode})`, patched > 0);
      check(`RTL route checks have no unexpected browser or network failures (${mode})`, network.unexpected().length === 0, JSON.stringify(network.unexpected()));
    } finally {
      await context.close();
    }
  }
}
