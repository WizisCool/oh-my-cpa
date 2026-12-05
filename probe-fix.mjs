import { chromium } from 'playwright-core';
const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 16 });
page.on('pageerror', (e) => console.log('pageerror', e.message.slice(0, 140)));
await page.goto('http://localhost:8799/', { waitUntil: 'networkidle' });
await page.waitForTimeout(1400);
await page.getByRole('button', { name: /Enter demo/i }).click();
await page.waitForTimeout(6000);

const ink = async (clip) => {
  const shot = await page.screenshot({ clip });
  return page.evaluate(async ([url, oy]) => {
    const img = new Image(); img.src = url; await img.decode();
    const c = document.createElement('canvas'); c.width = img.width; c.height = img.height;
    const ctx = c.getContext('2d'); ctx.drawImage(img, 0, 0);
    const { data, width, height } = ctx.getImageData(0, 0, c.width, c.height);
    const S = window.devicePixelRatio;
    let sum = 0, weighted = 0, top = Infinity, bottom = -Infinity;
    for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) {
      const i = (y*width+x)*4;
      const l = (0.2126*data[i]+0.7152*data[i+1]+0.0722*data[i+2])/255;
      if (l <= 0.08) continue;
      sum += l; weighted += l*y; if (y<top) top=y; if (y>bottom) bottom=y;
    }
    return sum ? { cy: +(weighted/sum/S+oy).toFixed(2), top: +(top/S+oy).toFixed(2), bottom: +(bottom/S+oy).toFixed(2) } : null;
  }, ['data:image/png;base64,' + shot.toString('base64'), clip.y]);
};

// 1. The star count arrives as a Fragment: Star + number.
const star = await page.evaluate(() => {
  const btn = [...document.querySelectorAll('button,a[data-slot="button"]')].find((b) => /repository/i.test(b.getAttribute('aria-label') ?? ''));
  if (!btn) return null;
  const r = (n) => { const b = n.getBoundingClientRect(); return { top: b.top, bottom: b.bottom, left: b.left, right: b.right, mid: (b.top+b.bottom)/2 }; };
  const glyph = btn.querySelector('svg');
  // The number is the glyph-label the fragment normalization produced.
  const label = btn.querySelector('.label .glyph-label');
  return { ctl: r(btn), glyph: r(glyph), label: label ? r(label) : null, cls: label ? label.className : null, text: label ? label.textContent : null };
});
console.log('star:', JSON.stringify(star));
if (star?.label) {
  const g = await ink({ x: Math.floor(star.glyph.left)-2, y: Math.floor(star.ctl.top), width: Math.ceil(star.glyph.right-star.glyph.left)+4, height: Math.ceil(star.ctl.bottom-star.ctl.top) });
  const t = await ink({ x: Math.floor(star.label.left)-1, y: Math.floor(star.ctl.top), width: Math.ceil(star.label.right-star.label.left)+2, height: Math.ceil(star.ctl.bottom-star.ctl.top) });
  console.log('star count: ctlMid', star.ctl.mid.toFixed(2), 'icon', g.cy, 'text', t.cy, 'd', (t.cy-g.cy).toFixed(2));
}

// 2. The folded label keeps its descender room (hover the folded action).
await page.evaluate(() => {
  const btn = [...document.querySelectorAll('button,a[data-slot="button"]')].find((b) => /repository/i.test(b.getAttribute('aria-label') ?? ''));
  btn?.dispatchEvent(new PointerEvent('pointerover', { bubbles: true }));
});
await page.hover('a[aria-label*="repository" i], button[aria-label*="repository" i]').catch(() => {});
await page.waitForTimeout(700);
const folded = await page.evaluate(() => {
  const btn = [...document.querySelectorAll('button,a[data-slot="button"]')].find((b) => /repository/i.test(b.getAttribute('aria-label') ?? ''));
  const label = btn.querySelector('.label .glyph-label');
  const cs = label ? getComputedStyle(label) : null;
  return label ? { cls: label.className, pad: cs.paddingBlock, h: +label.getBoundingClientRect().height.toFixed(2) } : null;
});
console.log('folded label:', JSON.stringify(folded));

// 3. A LineSlot value in the console (a select's current value) keeps descenders.
const slot = await page.evaluate(() => {
  const el = document.querySelector('.glyph-label.is-clipped[class*="line"]')
    ?? [...document.querySelectorAll('.glyph-label.is-clipped')].find((n) => n.closest('[data-slot="select-value"], [data-slot="combobox-inline-tags"], .line-slot'));
  if (!el) return null;
  const cs = getComputedStyle(el);
  return { cls: el.className, pad: cs.paddingBlock, text: el.textContent.slice(0, 20) };
});
console.log('slot label:', JSON.stringify(slot));
await browser.close();
