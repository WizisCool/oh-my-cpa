/**
 * The hint a reader points at must stay readable while the pointer rests on it (WCAG 2.1
 * SC 1.4.13): the pointer leaves the trigger, crosses the gap and lands on the hint, and the
 * hint is still there — so it can be read by someone using a screen magnifier, and its text
 * selected and copied. Escape closes it without the pointer moving away.
 *
 * This is geometry, so it is asserted here rather than in jsdom: a synthetic `pointerenter`
 * says nothing about whether the surface is reachable under a real cursor. Both hint routes the
 * console draws are covered — the shared `Tooltip` around icon-only controls, and the request
 * list's delegated cell reading.
 */

/** How long the pointer rests on a hint before the reading is declared lost. */
const REST_MS = 450;

async function hoverCenter(page, target) {
  const box = await target.boundingBox();
  if (!box) return null;
  const point = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  await page.mouse.move(point.x, point.y);
  return point;
}

/**
 * Walks the pointer in paced steps across the gap/corridor from `trigger` into `hint` over >200ms
 * (exceeding the fixed 160ms exit grace), verifying at every step and after landing that the
 * original reading and its trigger association survive intact rather than switching to a neighbor.
 */
async function crossSlowlyInto(page, trigger, hint) {
  const tBox = await trigger.boundingBox();
  const hBox = await hint.boundingBox();
  if (!tBox || !hBox) return false;
  const originalText = (await hint.innerText()).trim();
  const originalId = await hint.getAttribute('id');
  const triggerDescribedBy = (await trigger.getAttribute('aria-describedby')) ?? '';
  if (!originalId || !triggerDescribedBy.split(/\s+/).includes(originalId)) return false;

  const isOriginalPreserved = async () => {
    if (!(await hint.isVisible())) return false;
    if ((await hint.innerText()).trim() !== originalText) return false;
    if ((await hint.getAttribute('id')) !== originalId) return false;
    const current = (await trigger.getAttribute('aria-describedby')) ?? '';
    return current.split(/\s+/).includes(originalId);
  };

  if (!(await isOriginalPreserved())) return false;

  const target = { x: hBox.x + hBox.width * 0.75, y: hBox.y + hBox.height / 2 };
  let start;
  let end;
  if (hBox.y + hBox.height <= tBox.y + 2) {
    start = { x: tBox.x + tBox.width / 2, y: tBox.y - 1 };
    end = { x: target.x, y: hBox.y + hBox.height + 1 };
  } else if (hBox.y >= tBox.y + tBox.height - 2) {
    start = { x: tBox.x + tBox.width / 2, y: tBox.y + tBox.height + 1 };
    end = { x: target.x, y: hBox.y - 1 };
  } else if (hBox.x + hBox.width <= tBox.x + 2) {
    start = { x: tBox.x - 1, y: tBox.y + tBox.height / 2 };
    end = { x: hBox.x + hBox.width + 1, y: target.y };
  } else {
    start = { x: tBox.x + tBox.width + 1, y: tBox.y + tBox.height / 2 };
    end = { x: hBox.x - 1, y: target.y };
  }
  const corridorSteps = 4;
  for (let i = 0; i < corridorSteps; i += 1) {
    const ratio = i / (corridorSteps - 1);
    await page.mouse.move(
      start.x + (end.x - start.x) * ratio,
      start.y + (end.y - start.y) * ratio,
    );
    await page.waitForTimeout(55);
    if (!(await isOriginalPreserved())) return false;
  }
  await page.mouse.move(target.x, target.y);
  await page.waitForTimeout(REST_MS);
  return isOriginalPreserved();
}

/**
 * The icon-only controls the page shows, in reading order. A mark names itself in `aria-label`
 * alone, which is why it carries a hint; `data-icon-only` is the control shape's own marker, so no
 * catalog string is involved and the reading is the same in any locale.
 */
async function iconControls(page, limit = 6) {
  const handle = await page.evaluateHandle((count) => {
    const visible = (element) => (element.checkVisibility?.() ?? element.offsetParent !== null);
    return [...document.querySelectorAll('button[data-icon-only][aria-label]')]
      .filter(visible)
      .slice(0, count);
  }, limit);
  const properties = await handle.getProperties();
  return [...properties.values()].map((value) => value.asElement()).filter(Boolean);
}

export async function runTooltipHoverAcceptance({ appURL, page, check }) {
  const alreadyOnEvents = page.url().startsWith(`${appURL}/usage/events`);
  if (!alreadyOnEvents) {
    await page.goto(`${appURL}/usage/events`, { waitUntil: 'domcontentloaded' });
  }
  await page.locator('.request-row').first().waitFor({ state: 'visible', timeout: 15_000 });
  await page.mouse.move(4, 4);

  // ---- the shared Tooltip around an icon-only control ----
  // Not every icon control carries a hint, so the first one that answers a hover is the subject:
  // the assertion is about what an open hint does, not about which control was chosen.
  const hint = page.locator('[data-slot="tooltip"]');
  let opened = false;
  for (const control of await iconControls(page)) {
    const controlName = (await control.getAttribute('aria-label')) ?? '';
    await hoverCenter(page, control);
    const appeared = await hint.waitFor({ state: 'visible', timeout: 800 }).then(() => true, () => false);
    if (!appeared) {
      await page.mouse.move(4, 4);
      continue;
    }
    opened = true;
    check('hovering an icon control opens its hint', (await hint.innerText()).trim() === controlName.trim(),
      `hint="${(await hint.innerText()).trim()}" name="${controlName}"`);

    // The hint takes pointer events, so a real cursor can rest on it; a `pointer-events: none`
    // surface is what made every hint in the console unreachable.
    const reach = await hint.evaluate((element) => {
      const style = getComputedStyle(element);
      const holder = element.parentElement ? getComputedStyle(element.parentElement) : null;
      return { own: style.pointerEvents, holder: holder?.pointerEvents ?? null };
    });
    check('an open hint can be reached by the pointer', reach.own !== 'none' && reach.holder !== 'none',
      `popup=${reach.own} positioner=${reach.holder}`);

    const rested = await crossSlowlyInto(page, control, hint);
    check('the hint stays readable while the pointer crosses into and rests on it', rested);

    await page.keyboard.press('Escape');
    await hint.waitFor({ state: 'detached', timeout: 5_000 }).catch(() => {});
    check('Escape dismisses the hint the pointer is resting on', (await hint.count()) === 0);
    break;
  }
  check('an icon-only control on the page answers a hover with its hint', opened, 'no hint opened on any icon control');

  // ---- the request list's delegated cell reading ----
  const cell = page.locator('.request-row [data-request-tooltip]').first();
  const reading = page.locator('.request-cell-tooltip');
  await hoverCenter(page, cell);
  await reading.waitFor({ state: 'visible', timeout: 5_000 });
  const rested = await crossSlowlyInto(page, cell, reading);
  check('the request reading stays open while the pointer crosses into and rests on it', rested);
  await page.keyboard.press('Escape');
  await reading.waitFor({ state: 'detached', timeout: 5_000 }).catch(() => {});
  check('Escape dismisses the request reading', (await reading.count()) === 0);

  await page.mouse.move(4, 4);
}
