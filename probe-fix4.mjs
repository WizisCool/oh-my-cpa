import { chromium } from 'playwright-core';
const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 16 });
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

const sel = 'a[aria-label="Open project on GitHub"]';
const info = await page.evaluate((sel) => {
  const btn = document.querySelector(sel);
  if (!btn) return null;
  const r = (n) => { const b = n.getBoundingClientRect(); return { top: b.top, bottom: b.bottom, left: b.left, right: b.right, mid: (b.top+b.bottom)/2, w: b.width }; };
  const labels = [...btn.querySelectorAll('.glyph-label')].map((n) => ({ cls: n.className, text: n.textContent, ...r(n) }));
  return { ctl: r(btn), star: r(btn.querySelector('svg')), labels, foldCls: btn.querySelector('.label')?.className };
}, sel);
console.log('before hover:', JSON.stringify(info));

// Hover to unfold, then measure the visible text.
await page.hover(sel);
await page.waitForTimeout(800);
const hovered = await page.evaluate((sel) => {
  const btn = document.querySelector(sel);
  const labels = [...btn.querySelectorAll('.glyph-label')].map((n) => ({ cls: n.className, text: n.textContent, h: +n.getBoundingClientRect().height.toFixed(2), pad: getComputedStyle(n).paddingBlock, ...(() => { const b = n.getBoundingClientRect(); return { top: +b.top.toFixed(2), bottom: +b.bottom.toFixed(2) }; })() }));
  const b = btn.getBoundingClientRect();
  const icon = btn.querySelector('svg').getBoundingClientRect();
  return { ctl: { mid: +((b.top+b.bottom)/2).toFixed(2), top: b.top, bottom: b.bottom }, icon: +((icon.top+icon.bottom)/2).toFixed(2), labels };
}, sel);
console.log('on hover:', JSON.stringify(hovered));
const label = hovered.labels[0];
if (label && label.text.trim()) {
  const t = await ink({ x: Math.floor(info.ctl.left), y: Math.floor(hovered.ctl.top) - 4, width: Math.ceil(60), height: Math.ceil(hovered.ctl.bottom - hovered.ctl.top) + 8 });
  console.log('text ink', t, 'vs icon', hovered.icon, 'd', t ? (t.cy - hovered.icon).toFixed(2) : 'n/a');
}
await page.screenshot({ path: '/tmp/star-fold.png', clip: { x: Math.floor(info.ctl.left) - 4, y: Math.floor(hovered.ctl.top) - 4, width: 90, height: Math.ceil(hovered.ctl.bottom - hovered.ctl.top) + 8 } });
await browser.close();
