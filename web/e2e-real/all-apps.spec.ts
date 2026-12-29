import { expect, test, type Page } from '@playwright/test';
import { Nova } from './server.ts';

/**
 * Every application on a real NOVA, with its real policy for contents (CSP): it opens, each of its tabs shows
 * something, and nothing fails silently. Needs the program built with the tag novadev.
 */
const server = new Nova('nova-dev');
test.beforeAll(() => server.start());
test.afterAll(() => server.stop());

/** Refusals that are right on a computer without the thing in question. */
const fine = [
  /^disks\./, /^containers\./, // no Linux and no engine here
];

function watch(page: Page) {
  const bad: string[] = [];
  page.on('pageerror', (e) => bad.push(`error: ${e.message}`));
  page.on('console', (m) => {
    if (m.type() === 'error' && !/Failed to load resource/.test(m.text())) bad.push(`console: ${m.text().slice(0, 300)}`);
  });
  page.on('response', (r) => {
    const a = /\/api\/v1\/(?:wish\/)?([^?]*)/.exec(r.url())?.[1];
    if (a === undefined || r.status() < 400 || fine.some((f) => f.test(a))) return;
    void r.text().then((t) => bad.push(`${r.status()} ${a}: ${t.slice(0, 200)}`), () => bad.push(`${r.status()} ${a}`));
  });
  return bad;
}

test('every application opens with all of its tabs', async ({ page }) => {
  test.setTimeout(300_000);
  const bad = watch(page);
  await page.goto(server.url);
  await page.getByRole('button', { name: 'Sign in for development' }).click();
  const launcher = page.getByRole('button', { name: 'All applications' });
  await launcher.click();
  const names = (await page.getByRole('dialog').getByRole('button').evaluateAll((l) => l.filter((b) => b.querySelector('svg')).map((b) => (b.textContent ?? '').trim()))).filter(Boolean);
  await page.keyboard.press('Escape');
  console.log(names.join(' · '));
  expect(names.length).toBeGreaterThanOrEqual(15);
  const found: Record<string, string[]> = {};
  for (const name of names) {
    bad.length = 0;
    await launcher.click();
    await page.getByRole('dialog').getByRole('button', { name, exact: true }).first().click();
    const win = page.locator('[data-window]').last();
    await expect(win).toBeVisible();
    await page.waitForTimeout(1200);
    const tabs = win.getByRole('tab');
    for (let i = 0, n = await tabs.count(); i < n && i < 12; i++) {
      await tabs.nth(i).click({ timeout: 3000 }).catch((e: Error) => bad.push(`tab ${i}: ${e.message.slice(0, 80)}`));
      await page.waitForTimeout(500);
    }
    if (((await win.textContent()) ?? '').trim().length < 20) bad.push('almost empty');
    if (process.env['NOVA_SHOTS']) await page.screenshot({ path: `${process.env['NOVA_SHOTS']}/${name.replace(/\W+/g, '-')}.png` });
    if (bad.length) found[name] = [...new Set(bad)];
    await page.keyboard.press('Escape');
    await win.getByRole('button', { name: /^Close/ }).first().click({ timeout: 3000 }).catch(() => undefined);
    await page.waitForTimeout(150);
  }
  expect(found).toEqual({});
});
