import { chromium } from 'playwright-core';
const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
await page.goto('http://localhost:8799/', { waitUntil: 'networkidle' });
await page.waitForTimeout(1400);
await page.getByRole('button', { name: /Enter demo/i }).click();
await page.waitForTimeout(6000);
console.log(await page.evaluate(() => {
  const h = document.querySelector('.app-header-actions');
  return h ? h.innerHTML.replace(/></g, '>\n<').slice(0, 2200) : 'no header actions';
}));
await browser.close();
