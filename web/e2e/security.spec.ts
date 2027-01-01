import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { expect, test, type Page } from '@playwright/test';

const axe = readFileSync(createRequire(import.meta.url).resolve('axe-core/axe.min.js'), 'utf8');
/** Problems including contrast, which only a real browser can measure. */
async function problems(page: Page) {
  await page.evaluate(axe);
  return page.evaluate(async () => {
    const r = await (globalThis as unknown as { axe: { run(d: Document, o: object): Promise<{ violations: { id: string; nodes: { html: string; failureSummary?: string }[] }[] }> } }).axe.run(document, { rules: { region: { enabled: false } } });
    return r.violations.map((v) => `${v.id}: ${v.nodes.slice(0, 3).map((n) => `${n.html.slice(0, 140)} ${n.failureSummary ?? ''}`).join(' | ')}`);
  });
}
const tooWide = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth > innerWidth || [...document.querySelectorAll('button, input:not([type=file], [aria-hidden=true]), [role=combobox]')].filter((e) => {
  const r = e.getBoundingClientRect();
  return r.width > 0 && !e.closest('[role=tablist], nav ol, [aria-hidden=true]') && (r.right > innerWidth + 1 || r.left < -1);
}).map((e) => e.outerHTML.slice(0, 120)).join());
const shots = process.env['NOVA_SHOTS'];

const parts = [['firewall', 'Open to everyone'], ['outside', 'Nobody has looked from outside yet'], ['ssh', 'Who can sign in'], ['keys', 'Without an owner'], ['blocks', 'Who fails to sign in too often']] as const;
for (const [w, h, scheme] of [[1280, 800, 'light'], [1280, 800, 'dark'], [320, 640, 'light']] as const) {
  test(`every part of Security at ${w} pixels, ${scheme}: it fits and can be read`, async ({ page }) => {
    await page.setViewportSize({ width: w, height: h });
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
    for (const [s, text] of parts) {
      await page.goto('about:blank');
      await page.goto(`/#/security?section=${s}`);
      await expect(page.getByRole('tabpanel').getByText(text).first(), s).toBeVisible();
      await page.waitForTimeout(600);
      if (shots) await page.screenshot({ path: `${shots}/${s}-${w}-${scheme}.png` });
      expect(await tooWide(page), s).toBeFalsy();
      expect(await problems(page), s).toEqual([]);
    }
  });
}
