import { mkdirSync, readFileSync } from 'node:fs';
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
/** Pictures for people: NOVA_SHOTS=/some/folder npx playwright test releases */
const shots = process.env['NOVA_SHOTS'];
async function look(page: Page, name: string) {
  await page.waitForTimeout(150);
  if (shots) { mkdirSync(shots, { recursive: true }); await page.screenshot({ path: `${shots}/${name}.png` }); }
  expect.soft(await problems(page), name).toEqual([]);
  expect.soft(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), `${name} is not wider than the screen`).toBeLessThanOrEqual(0);
}
const phone = { width: 360, height: 740 };
const go = async (page: Page, params: string) => { await page.goto(`/#/releases${params}`); await page.reload(); await expect(page.locator('[data-window], main').first()).toBeVisible(); };

for (const [size, view] of [['1280', { width: 1280, height: 800 }], ['360', phone]] as const) {
  test(`every page at ${size} pixels`, async ({ page }) => {
    test.setTimeout(180_000);
    await page.setViewportSize(view);
    const pages: [string, string, string | RegExp][] = [
      ['home', '', 'Handbook'], ['app', '?app=shop', 'Ready for visitors?'], ['first', '?app=tools', 'The way to the first release'], ['frozen', '?app=ledger', 'Nothing is released automatically.'],
      ['history', '?app=shop&tab=history', 'Errors, load and speed'], ['compare', '?app=shop&tab=history&a=former&b=newest', 'zod'], ['run-failed', '?run=run-5', 'TypeScript found an error in the code.'], ['run-long', '?run=run-long', 'Build the pages'],
      ['build', '?app=shop&tab=settings', 'Limits of a build'], ['checks', '?app=shop&tab=settings&part=checks', 'Test of your own'], ['database', '?app=shop&tab=settings&part=database', 'Copy the database first'], ['triggers', '?app=shop&tab=settings&part=triggers&env=test', '2 messages were refused'],
      ['environments', '?app=shop&tab=settings&part=environments', 'DATABASE_URL'], ['switch', '?app=shop&tab=settings&part=switch&env=production', 'Watch for'], ['storage', '?app=shop&tab=settings&part=storage', 'Used by releases'], ['end', '?app=shop&tab=settings&part=end', 'Delete the application'],
      ['prepare', '?ask=prepare&project=website1', 'This is what will happen'], ['prepare-unsure', '?ask=prepare&project=theme111', 'There are two good ways to release this project.'], ['release', '?app=shop&env=production&ask=release', 'Read this before you release'], ['back', '?app=shop&env=production&ask=back', 'As they were then'],
    ];
    for (const [name, params, text] of pages) {
      await go(page, params);
      await expect(page.getByText(text).first(), name).toBeVisible();
      await look(page, `${name}-${size}`);
      if (name === 'history') {
        await page.getByRole('button', { name: 'Errors, load and speed' }).click();
        await page.waitForTimeout(600);
        await look(page, `timeline-${size}`);
      }
    }
  });
}

test('DEP-06: a release is followed live to its end', async ({ page }) => {
  await go(page, '?app=shop&env=test&ask=release');
  await page.getByRole('button', { name: 'Release to Test' }).click();
  const ask = page.getByRole('alertdialog');
  await ask.getByRole('textbox').fill('Shop');
  await ask.getByRole('button', { name: 'Release to Test' }).click();
  await expect(page.getByText('package-3@3.2.0')).toBeVisible();
  await look(page, 'running-1280');
  await expect(page.getByText('NOVA watches for another', { exact: false }).first()).toBeVisible({ timeout: 25_000 });
  await look(page, 'watching-1280');
});

test('DEP-10: on a phone two taps go back', async ({ page }) => {
  await page.setViewportSize(phone);
  await go(page, '');
  await page.getByRole('button', { name: 'Go back with Shop in Production' }).click();
  await page.getByRole('button', { name: /^Go back to/ }).click();
  await expect(page.getByRole('heading', { name: /^Go back to/ })).toBeVisible();
  await look(page, 'going-back-360');
});

test('DEP-06: a log of 100,000 lines stays fluid', async ({ page }) => {
  await go(page, '?run=run-long');
  await page.getByRole('radio', { name: 'Everything' }).or(page.getByRole('button', { name: 'Everything', exact: true })).first().click();
  await expect(page.getByText(/page 100000 of 100000/).or(page.getByText(/page \d+ of 100000/)).first()).toBeVisible();
  const slowest = await page.evaluate(async () => {
    const box = [...document.querySelectorAll<HTMLElement>('*')].filter((e) => e.scrollHeight > 100_000 && /auto|scroll/.test(getComputedStyle(e).overflowY))[0]!;
    const times: number[] = [];
    for (let i = 1; i <= 40; i++) {
      const from = performance.now();
      box.scrollTop = (box.scrollHeight * i) / 40;
      await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
      times.push(performance.now() - from);
    }
    return times.sort((a, b) => a - b)[Math.floor(times.length * 0.9)]!;
  });
  expect(slowest).toBeLessThan(100);
  expect(await page.evaluate(() => document.querySelectorAll('*').length)).toBeLessThan(3000);
});
