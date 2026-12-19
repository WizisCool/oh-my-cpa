/**
 * The request list over the seeded database: the rows render, the server owns the window
 * end even when the browser's clock is behind, and a provider key appears only as its
 * mask, on the row it answered and nowhere else.
 */
import { maskKeyText } from '../../apps/web/src/shared/utils/maskKey.ts';
import { FAKE_PROVIDER_SECRET } from '../dev/fake-cpa.mjs';

export async function runRequestListAcceptance({ appURL, page, check }) {
  await page.goto(`${appURL}/usage/events`, { waitUntil: 'domcontentloaded' });
  await page.locator('.request-row').first().waitFor({ state: 'visible', timeout: 15_000 });

  // The list is virtualized, so only the visible window of rows is in the DOM;
  // the footer reports the real page size.
  const visibleRows = await page.locator('.request-row').count();
  const footerText = await page.locator('.request-pagination span').first().innerText();
  check('request list renders seeded records', visibleRows >= 2, `visibleRows=${visibleRows}`);
  check('the whole seeded page is loaded', /50/.test(footerText), `footer="${footerText}"`);

  // A browser whose clock runs behind the server's must still see the newest
  // records. The list used to resolve its window's end on the browser's clock, so
  // every record newer than that clock was filtered out and stayed out through any
  // number of refreshes. The seeder stamps records on the server's clock, the
  // newest a few minutes ago, so a half-hour lag hid most of them.
  const skewMs = 30 * 60_000;
  const skewedPage = await page.context().newPage();
  try {
    await skewedPage.addInitScript((offset) => {
      const readClock = Date.now.bind(Date);
      Date.now = () => readClock() - offset;
    }, skewMs);
    const listRead = skewedPage.waitForResponse(
      (response) => new URL(response.url()).pathname.endsWith('/api/v1/usage/events') && response.ok(),
      { timeout: 15_000 },
    );
    await skewedPage.goto(`${appURL}/usage/events?preset=1h`, { waitUntil: 'domcontentloaded' });
    const response = await listRead;
    const sent = new URL(response.url()).searchParams;
    check(
      'a preset read leaves the window end to the server',
      sent.get('preset') === '1h' && !sent.has('from') && !sent.has('to'),
      `query=${sent.toString()}`,
    );
    const body = await response.json();
    const newestMs = Math.max(0, ...(body.items ?? []).map((item) => item.timestamp_ms));
    check(
      'a browser clock running behind the server still lists the newest records',
      newestMs > Date.now() - skewMs,
      `newest=${new Date(newestMs).toISOString()} items=${body.items?.length ?? 0}`,
    );
  } finally {
    await skewedPage.close();
  }

  // Returning through SPA navigation reuses the cached view and identity catalog
  // immediately; an explicit catalog refresh while held must also keep request
  // identities resolved throughout that read.
  await page.waitForFunction(() => document.querySelectorAll('.request-row .req-badge-unresolved').length === 0);
  await page.locator('[data-route-path="/logs"]').first().click();
  await page.locator('.logs-page .logs-toolbar').waitFor({ state: 'visible', timeout: 15_000 });
  let releaseCatalog;
  const catalogGate = new Promise((resolve) => { releaseCatalog = resolve; });
  const catalogRead = page.waitForRequest('**/api/v1/management/identity-directory', { timeout: 15_000 });
  const holdCatalog = async (route) => {
    await catalogGate;
    await route.fallback();
  };
  await page.route('**/api/v1/management/identity-directory', holdCatalog);
  try {
    await page.locator('[data-route-path="/usage/events"]').first().click();
    await page.locator('.request-row').first().waitFor({ state: 'visible', timeout: 15_000 });
    const returnUnresolved = await page.locator('.request-row .req-badge-unresolved').count();
    check('returning to request records keeps cached provider identities immediately', returnUnresolved === 0, `unconfirmed rows=${returnUnresolved}`);
    const catalogResponse = page.waitForResponse('**/api/v1/management/identity-directory', { timeout: 15_000 });
    await page.locator('header.app-header button[aria-label="刷新全部"], header.app-header button[aria-label="Refresh all"]').first().click();
    await catalogRead;
    const unresolvedCount = await page.locator('.request-row .req-badge-unresolved').count();
    check('returning to request records keeps cached provider identities during a catalog refresh', unresolvedCount === 0, `unconfirmed rows=${unresolvedCount}`);
    releaseCatalog();
    await catalogResponse;
    await page.mouse.move(4, 4);
  } finally {
    releaseCatalog();
    await page.unroute('**/api/v1/management/identity-directory', holdCatalog);
  }

  // ---- which of the provider's keys answered ----
  // The fixture carries one record answered by a credential the fake CPA
  // configures, and one whose auth index nothing claims. The first must print the
  // mask of that credential's key, the second must print no key line at all: a
  // request the console cannot attribute must stay silent rather than guess.
  const keyRow = page.locator('.request-row').filter({ hasText: 'fixture-provider-key' }).first();
  await keyRow.waitFor({ state: 'visible', timeout: 15_000 });
  const providerKeyText = await keyRow.locator('.req-provider-key').innerText();
  const expectedMask = maskKeyText(FAKE_PROVIDER_SECRET);
  check(
    "a request row names the provider key that answered it",
    providerKeyText === expectedMask,
    `provider key cell="${providerKeyText}" expected="${expectedMask}"`,
  );
  check(
    'the provider key cell carries the mask and nothing else',
    !providerKeyText.includes(FAKE_PROVIDER_SECRET),
    `provider key cell="${providerKeyText}"`,
  );
  const attributedRowText = await keyRow.innerText();
  check(
    'the attributed row itself carries no provider key',
    !attributedRowText.includes(FAKE_PROVIDER_SECRET),
    `row text="${attributedRowText.slice(0, 200)}"`,
  );
  const unattributedRow = page.locator('.request-row').filter({ hasText: 'fixture-provider-key-absent' }).first();
  await unattributedRow.waitFor({ state: 'visible', timeout: 15_000 });
  check(
    'an unattributable request prints no provider key',
    (await unattributedRow.locator('.req-provider-key').count()) === 0,
    `key cells on that row=${await unattributedRow.locator('.req-provider-key').count()}`,
  );
  // An OAuth record has no provider key: its credential is the account the row
  // already names, so the key line must not appear on it either.
  const oauthRow = page.locator('.request-row').filter({ hasText: 'fixture-plugin-provider' }).first();
  check(
    'an OAuth request prints no provider key',
    (await oauthRow.locator('.req-provider-key').count()) === 0,
    `key cells on that row=${await oauthRow.locator('.req-provider-key').count()}`,
  );

  // A real price and a real plugin reading coexist on the same persisted request.
  const meteredRow = page.locator('.request-row').filter({ hasText: 'fixture-workbuddy-credits' });
  const meterCell = meteredRow.locator('.req-cost-meter');
  await meterCell.waitFor({ state: 'visible', timeout: 10_000 });
  check('a metered request row displays actual WorkBuddy credits', await meterCell.textContent() === '0.01 积分');
  const estimate = page.getByRole('tooltip').filter({ hasText: '模型定价估算' });
  await meterCell.scrollIntoViewIfNeeded({ timeout: 5_000 });
  await meteredRow.evaluate((row) => row.focus({ preventScroll: true }));
  for (let tab = 0; tab < 5; tab++) {
    await page.keyboard.press('Tab');
    if (await meterCell.evaluate((cell) => document.activeElement === cell)) break;
  }
  await estimate.waitFor({ state: 'visible', timeout: 5_000 });
  check('the request row exposes the model estimate on keyboard focus', (await estimate.innerText()).includes('$2.00'));
  await page.keyboard.press('Escape');

  await meteredRow.click();
  const drawer = page.getByRole('dialog').filter({ has: page.locator('.request-detail-id-text').filter({ hasText: /^fixture-workbuddy-credits$/ }) });
  const detailMeter = drawer.locator('.request-detail-metrics dd').filter({ hasText: /^0\.01 积分$/ });
  await detailMeter.waitFor({ state: 'visible', timeout: 10_000 });
  await detailMeter.hover({ timeout: 5_000 });
  await estimate.waitFor({ state: 'visible', timeout: 5_000 });
  check('request detail keeps the same actual credits and model estimate', (await estimate.innerText()).includes('$2.00'));
  await page.keyboard.press('Escape');
  await page.keyboard.press('Escape');
  await drawer.waitFor({ state: 'hidden', timeout: 5_000 });

  // ---- column visibility & SQLite reload persistence ----
  // Exercise real Chromium container queries (`@container reqstream`) and SQLite
  // preference persistence across full page reload.
  const columnsTrigger = page.getByTestId('request-columns-trigger');
  await columnsTrigger.waitFor({ state: 'visible', timeout: 10_000 });
  await columnsTrigger.click();
  const columnsPopover = page.getByTestId('request-columns-popover');
  await columnsPopover.waitFor({ state: 'visible', timeout: 5_000 });

  for (const colId of ['time', 'provider', 'model']) {
    const save = page.waitForResponse(
      (res) => res.request().method() === 'PUT' && res.url().includes('/api/v1/preferences/usage_events_columns') && res.ok(),
      { timeout: 10_000 },
    );
    await columnsPopover.locator(`[data-column-row="${colId}"] [data-slot="checkbox"]`).click();
    await save;
  }
  const visibility = await page.evaluate(() => {
    const row = document.querySelector('.request-row');
    const timeTh = document.querySelector('.req-th-time');
    const timeCell = row?.querySelector('.req-col-time');
    const resultTh = document.querySelector('.req-th-result');
    const resultCell = row?.querySelector('.req-col-result');
    if (!row || !timeTh || !timeCell || !resultTh || !resultCell) return null;
    return {
      timeThHidden: getComputedStyle(timeTh).display === 'none',
      timeCellHidden: getComputedStyle(timeCell).display === 'none',
      resultThVisible: getComputedStyle(resultTh).display !== 'none',
      resultCellVisible: getComputedStyle(resultCell).display !== 'none',
    };
  });
  check(
    'hidden columns leave both header and row via container query while remaining columns stay visible',
    visibility !== null
      && visibility.timeThHidden
      && visibility.timeCellHidden
      && visibility.resultThVisible
      && visibility.resultCellVisible,
    JSON.stringify(visibility),
  );

  // Reload and verify the column choices persisted in SQLite, then restore defaults for later checks.
  await page.reload({ waitUntil: 'domcontentloaded' });
  await page.locator('.request-row').first().waitFor({ state: 'visible', timeout: 15_000 });
  const reloadedAttr = await page.locator('.request-stream').getAttribute('data-hidden-columns');
  check(
    'column visibility persists across page reload',
    Boolean(reloadedAttr && reloadedAttr.includes('time') && reloadedAttr.includes('provider') && reloadedAttr.includes('model')),
    `data-hidden-columns="${reloadedAttr}"`,
  );

  // Restore all columns so the database returns to clean defaults.
  await page.getByTestId('request-columns-trigger').click();
  const restoreSave = page.waitForResponse(
    (res) => res.request().method() === 'PUT' && res.url().includes('/api/v1/preferences/usage_events_columns') && res.ok(),
    { timeout: 10_000 },
  );
  await page.getByTestId('request-columns-show-all').click();
  await restoreSave;
  await page.keyboard.press('Escape');
}
