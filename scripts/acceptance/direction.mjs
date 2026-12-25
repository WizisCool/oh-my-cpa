import fs from 'node:fs';
import path from 'node:path';
import { guardBrowserContext } from './browser-guard.mjs';

/** Exercise browser-owned direction through the shipped settings UI and embedded console. */
export async function runDirectionAcceptance({ browser, appURL, storageState, check, artifactDirectory, allowedOrigins, registerLogoRoutes, smokeOnly = false }) {
  const routes = [
    ['/dashboard', '.dashboard-page .tile-head'],
    ['/api-connections', '.api-connections-page'],
    ['/api-keys', '.keys-page'],
    ['/oauth-management', '.oauth-management-page'],
    ['/usage/events', '.usage-events-page'],
    ['/pricing', '[data-testid="pricing-page"]'],
    ['/model-square', '.model-square-page [role="table"]'],
    ['/config', '.config-page .config-workbench'],
    ['/omc-settings', '.omc-settings-page .terminal-title'],
    ['/agent', '[data-testid="agent-page"]'],
    ['/playground', '[data-testid="playground-empty"]'],
  ];
  const matrix = smokeOnly
    ? [
        ['light', { width: 1440, height: 900 }],
        ['dark', { width: 390, height: 844 }],
      ]
    : [
        ['light', { width: 1440, height: 900 }],
        ['dark', { width: 1440, height: 900 }],
        ['light', { width: 390, height: 844 }],
        ['dark', { width: 390, height: 844 }],
      ];
  for (const [mode, viewport] of matrix) {
    const context = await browser.newContext({ viewport, storageState, serviceWorkers: 'block', colorScheme: mode });
    try {
      const network = await guardBrowserContext(context, allowedOrigins);
      await registerLogoRoutes(context);
      await context.addInitScript(({ mode, origin }) => {
        if (window !== window.top || location.origin !== origin) return;
        if (!sessionStorage.getItem('direction-acceptance-started')) {
          localStorage.setItem('omc-lang', 'en');
          sessionStorage.setItem('direction-acceptance-started', 'true');
        }
        localStorage.setItem('omc-theme', JSON.stringify({
          mode, palettes: { dark: 'omc-dark', light: 'omc-light' }, custom: {}, riseHue: 'danger', dirty: true,
        }));
      }, { mode, origin: new URL(appURL).origin });
      const page = await context.newPage();
      await page.goto(`${appURL}/omc-settings`, { waitUntil: 'domcontentloaded' });
      const settings = page.locator('.omc-settings-page');
      const direction = settings.getByRole('radiogroup', { name: 'Direction', exact: true });
      const rtl = direction.getByRole('radio', { name: 'Right to left', exact: true });
      const ltr = direction.getByRole('radio', { name: 'Left to right', exact: true });
      await ltr.waitFor({ state: 'visible' });
      check(`direction defaults to LTR for English (${mode}, ${viewport.width})`, await ltr.getAttribute('aria-checked') === 'true');
      const rows = await settings.locator('.setting-row').evaluateAll(rows => rows.map(row => row.querySelector('.setting-title > .glyph-label')?.textContent));
      const languageIndex = rows.indexOf('Language');
      check('Direction sits between Language and Reduce motion', rows[languageIndex + 1]?.startsWith('Direction') && rows[languageIndex + 2]?.startsWith('Reduce motion'));
      for (const [control, expected] of [[rtl, 'rtl'], [ltr, 'ltr'], [rtl, 'rtl']]) {
        await control.click();
        await page.locator(`html[dir="${expected}"]`).waitFor();
        check(`direction switches without leaving Settings (${expected}, ${mode}, ${viewport.width})`, page.url().endsWith('/omc-settings') && await control.getAttribute('aria-checked') === 'true');
      }
      await page.reload({ waitUntil: 'domcontentloaded' });
      await rtl.waitFor({ state: 'visible' });
      check(`RTL survives reload (${mode}, ${viewport.width})`, await rtl.getAttribute('aria-checked') === 'true' && await page.locator('html[dir="rtl"]').count() === 1);
      await ltr.click();
      await page.reload({ waitUntil: 'domcontentloaded' });
      await ltr.waitFor({ state: 'visible' });
      check(`LTR survives reload (${mode}, ${viewport.width})`, await ltr.getAttribute('aria-checked') === 'true' && await page.locator('html[dir="ltr"]').count() === 1);
      fs.mkdirSync(artifactDirectory, { recursive: true });
      await direction.scrollIntoViewIfNeeded();
      await page.screenshot({ path: path.join(artifactDirectory, `direction-settings-ltr-${mode}-${viewport.width}.png`) });
      await rtl.click();
      await page.locator('html[dir="rtl"]').waitFor();
      await page.screenshot({ path: path.join(artifactDirectory, `direction-settings-rtl-${mode}-${viewport.width}.png`) });
      // A language with no override starts from its own default (LTR for Chinese, RTL for Persian); returning to English restores RTL.
      await settings.getByRole('combobox', { name: 'Language', exact: true }).click();
      await page.getByRole('option', { name: /简体中文/ }).click();
      await page.locator('html[lang="zh-CN"][dir="ltr"]').waitFor();
      check(`switching language restores its own direction (${mode}, ${viewport.width})`, await settings.getByRole('radio', { name: '从左到右', exact: true }).getAttribute('aria-checked') === 'true');
      await settings.getByRole('combobox', { name: '界面语言', exact: true }).click();
      await page.getByRole('option', { name: /فارسی/ }).click();
      await page.locator('html[lang="fa-IR"][dir="rtl"]').waitFor();
      check(`switching to Persian defaults to RTL (${mode}, ${viewport.width})`, await settings.getByRole('radio', { name: 'راست به چپ', exact: true }).getAttribute('aria-checked') === 'true');
      await settings.getByRole('combobox', { name: 'زبان', exact: true }).click();
      await page.getByRole('option', { name: /English/ }).click();
      await page.locator('html[lang="en"][dir="rtl"]').waitFor();
      check(`returning to English restores its saved RTL choice (${mode}, ${viewport.width})`, await rtl.getAttribute('aria-checked') === 'true');
      for (const [route, ready] of routes) {
        await page.goto(`${appURL}${route}`, { waitUntil: 'domcontentloaded' });
        await page.locator(ready).first().waitFor({ state: 'visible' });
        check(`RTL preference reaches the document on ${route} (${mode})`, await page.locator('html[lang="en"][dir="rtl"]').count() === 1);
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
      network.expect({ kind: 'console', url: new RegExp(`^${appURL.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}/api/v1/preferences(?:\\?exclude=[^#]+)?$`), message: /^Failed to load resource: the server responded with a status of 401 \(Unauthorized\)$/, count: 1 });
      await page.goto(`${appURL}/dashboard`, { waitUntil: 'domcontentloaded' });
      await page.locator('input[type="password"]').waitFor({ state: 'visible' });
      check(`sign-in resolves RTL before authentication (${mode}, ${viewport.width})`, await page.locator('html[lang="en"][dir="rtl"]').count() === 1);
      check(`sign-in keeps its credential field LTR (${mode}, ${viewport.width})`, await page.locator('input[type="password"]').getAttribute('dir') === 'ltr');
      check(`RTL sign-in fits its viewport (${mode}, ${viewport.width})`, await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1));
      check(`RTL route checks have no unexpected browser or network failures (${mode})`, network.unexpected().length === 0, JSON.stringify(network.unexpected()));
    } finally {
      await context.close();
    }
  }
}
