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
  return r.width > 0 && !e.closest('[role=tablist], nav ol, [aria-hidden=true], .overflow-x-auto') && (r.right > innerWidth + 1 || r.left < -1);
}).map((e) => e.outerHTML.slice(0, 120)).join());
const shots = process.env['NOVA_SHOTS'];

// Address, and what has to be there before the look.
const parts: [string, string, ((p: Page) => Promise<unknown>)?][] = [
  ['services', 'Services'],
  ['services?group=timers', 'Timers'],
  ['automation', 'Nightly report'],
  ['snippets', 'Free space'],
  ['snippets?tab=runs', 'Ended with code 5'],
  ['snippets?edit=logs', 'Value from the start'],
  ['snippets?snippet=logs', 'The finished line'],
  ['terminal', 'Open shell', async (p) => {
    await p.getByRole('button', { name: 'Open shell' }).click();
    await p.getByRole('textbox', { name: /leave it/ }).focus();
    await p.keyboard.type('npm test\n');
    await expect(p.getByText('Cannot find name')).toBeVisible();
  }],
  ...['history', 'profiles', 'remotes', 'elevate'].map((d): [string, string] => [`terminal?dialog=${d}`, '']),
];
for (const [w, h, scheme] of [[1280, 800, 'light'], [1280, 800, 'dark'], [320, 640, 'light']] as const) {
  test(`services, schedules, snippets and the terminal at ${w} pixels, ${scheme}: they fit and can be read`, async ({ page }) => {
    test.setTimeout(300_000);
    await page.setViewportSize({ width: w, height: h });
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
    for (const [address, text, then] of parts) {
      await page.goto('about:blank');
      await page.goto(`/#/${address}`);
      if (text) await expect(page.getByText(text).filter({ visible: true }).first(), address).toBeVisible({ timeout: 30_000 });
      else await expect(page.getByRole('dialog'), address).toBeVisible({ timeout: 30_000 });
      await then?.(page);
      await page.waitForTimeout(700);
      if (shots) await page.screenshot({ path: `${shots}/${address.replace(/\W+/g, '-')}-${w}-${scheme}.png` });
      expect.soft(await tooWide(page), address).toBeFalsy();
      expect.soft(await problems(page), address).toEqual([]);
    }
  });
}
