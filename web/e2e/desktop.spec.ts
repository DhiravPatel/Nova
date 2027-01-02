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
type Mock = { cut(): void; restore(): void };
const net = (page: Page, how: 'cut' | 'restore') => page.evaluate((h) => (globalThis as unknown as { mock: Mock }).mock[h](), how);

const win = (page: Page) => page.locator('[data-window]').last();
const box = async (page: Page) => (await win(page).boundingBox())!;
async function open(page: Page) {
  await page.goto('/');
  // The dock holds the real applications; the example is in the launcher.
  await page.getByRole('button', { name: 'All applications' }).click();
  await page.getByRole('dialog').getByRole('button', { name: /^Demo/ }).click();
  await expect(page.getByText('12,000 services')).toBeVisible();
}

test('windows by mouse: move, resize, snap, and the same place after a reload', async ({ page }) => {
  await open(page);
  const a = await box(page);
  await page.mouse.move(a.x + 300, a.y + 15);
  await page.mouse.down();
  await page.mouse.move(a.x + 380, a.y + 65, { steps: 5 });
  await page.mouse.up();
  const b = await box(page);
  expect([Math.round(b.x - a.x), Math.round(b.y - a.y)]).toEqual([80, 50]);

  await page.mouse.move(b.x + b.width, b.y + b.height);
  await page.mouse.down();
  await page.mouse.move(b.x + b.width - 100, b.y + b.height - 60, { steps: 5 });
  await page.mouse.up();
  const c = await box(page);
  expect([Math.round(b.width - c.width), Math.round(b.height - c.height)]).toEqual([100, 60]);

  // The invented server keeps the stored desktop here.
  await expect.poll(() => page.evaluate(() => (JSON.parse(sessionStorage.getItem('nova.mock.layout') ?? 'null') as { desk: { windows: { rect: { w: number } }[] } } | null)?.desk.windows[0]?.rect.w)).toBe(Math.round(c.width));
  await page.reload();
  await expect(page.getByText('12,000 services')).toBeVisible();
  expect(await box(page)).toEqual(c);

  await page.mouse.move(c.x + 300, c.y + 15);
  await page.mouse.down();
  await page.mouse.move(2, 300, { steps: 8 });
  await page.mouse.up();
  const d = await box(page);
  expect([d.x, d.width]).toEqual([0, 636]); // a gap of 8 lies between two halves
  await page.getByRole('button', { name: 'Enlarge' }).click();
  expect((await box(page)).width).toBe(1280);
});

test('windows by keyboard: halves, whole area, move, next window, close', async ({ page }) => {
  await open(page);
  const a = await box(page);
  await page.keyboard.press('Alt+ArrowUp');
  expect((await box(page)).width).toBe(1280);
  await page.keyboard.press('Alt+ArrowUp');
  expect(await box(page)).toEqual(a);
  await page.keyboard.press('Alt+ArrowRight');
  await page.keyboard.press('Alt+ArrowRight');
  expect(Math.round((await box(page)).x)).toBe(431); // two thirds, with half the gap

  await page.getByRole('button', { name: /^Window menu/ }).press('Enter');
  await page.getByRole('menuitem', { name: 'Move with the keyboard' }).press('Enter');
  await expect(page.getByText(/Arrow keys move the window/)).toBeVisible();
  const b = await box(page);
  await page.keyboard.press('ArrowLeft');
  await page.keyboard.press('Enter');
  expect(Math.round(b.x - (await box(page)).x)).toBe(32);

  await page.getByRole('button', { name: /^Demo/ }).click({ modifiers: ['ControlOrMeta'] });
  await expect(page.locator('[data-window]')).toHaveCount(2);
  const front = () => page.evaluate(() => document.activeElement?.closest('[data-window]')?.getAttribute('data-window'));
  const second = await front();
  await page.keyboard.press('Alt+Backquote');
  await expect.poll(front).not.toBe(second);
  await page.keyboard.press('Alt+w');
  await expect(page.locator('[data-window]')).toHaveCount(1);
  await expect.poll(front).toBe(second);
});

test('search finds, runs and goes back', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByText('Your desktop is empty.')).toBeVisible();
  await page.keyboard.press('ControlOrMeta+k');
  await page.getByRole('combobox').fill('form elements');
  await page.keyboard.press('Enter');
  await expect(page.getByLabel('Name of the project')).toBeVisible();
  await expect(page).toHaveURL(/#\/demo\?tab=forms/);
  await page.getByRole('tab', { name: 'States' }).click();
  await expect(page).toHaveURL(/tab=states/);
  await page.goBack();
  await expect(page.getByLabel('Name of the project')).toBeVisible();
});

test('a lost connection is shown, changes are refused, and everything returns by itself', async ({ page }) => {
  await open(page);
  await net(page, 'cut');
  await expect(page.getByText(/Connection lost\. Trying again/)).toBeVisible({ timeout: 9000 });
  await expect(page.getByText(/These values are from/)).toBeVisible();
  await expect(page.locator('[data-old=true]')).toBeVisible();
  await page.getByRole('button', { name: 'Actions for nginx-0', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Stop' }).click();
  await expect(page.getByText('The server cannot be reached.')).toBeVisible();
  await net(page, 'restore');
  await page.getByRole('button', { name: 'Try now' }).click();
  await expect(page.getByText(/Connection lost/)).toBeHidden({ timeout: 15_000 });
  await expect(page.locator('[data-old=true]')).toHaveCount(0);
});

test('320 pixels: one application at a time, nothing is cut off', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  await page.goto('/');
  await page.getByRole('button', { name: 'Apps', exact: true }).click();
  await page.getByRole('button', { name: 'Demo', exact: true }).click();
  await expect(page.getByText('12,000 services')).toBeVisible();
  for (const tab of ['Services', 'Live values', 'Forms', 'States']) {
    await page.getByRole('tab', { name: tab }).click();
    await page.waitForTimeout(300);
    const wide = await page.evaluate(() => document.documentElement.scrollWidth > 320 || [...document.querySelectorAll('[data-window] button, [data-window] input:not([type=file], [aria-hidden=true])')].some((e) => {
      const r = e.getBoundingClientRect();
      return r.width > 0 && !e.closest('[role=tablist]') && (r.right > 321 || r.left < -1);
    }));
    expect(wide, tab).toBe(false);
  }
  expect(await problems(page)).toEqual([]);
  await page.getByRole('button', { name: /^Messages/ }).click();
  await expect(page.getByRole('dialog', { name: 'Notifications' })).toBeVisible();
});

for (const theme of ['light', 'dark', 'contrast'] as const) {
  test(`contrast and names in the theme ${theme}`, async ({ page }) => {
    await page.addInitScript((t) => localStorage.setItem('nova.look', JSON.stringify({ theme: t })), theme);
    await open(page);
    for (const tab of ['Services', 'Live values', 'Forms']) {
      await page.getByRole('tab', { name: tab }).click();
      await page.waitForTimeout(400);
      expect(await problems(page), tab).toEqual([]);
    }
    await page.keyboard.press('Alt+n');
    await expect(page.getByRole('dialog', { name: 'Notifications' })).toBeVisible();
    await page.waitForTimeout(400); // Colours count only after the list has faded in.
    expect(await problems(page)).toEqual([]);
  });
}

for (const size of [{ width: 1280, height: 800 }, { width: 320, height: 640 }]) {
  test(`notices are visible and never cover the buttons of a dialog at ${size.width} pixels`, async ({ page }) => {
    await page.setViewportSize(size);
    await page.goto('/');
    await expect(page.locator('[data-notices]')).toBeAttached();
    await page.evaluate(async () => {
      const at = '/src/sdk/notices.ts';
      const m = (await import(/* @vite-ignore */ at)) as { notify(n: object): void };
      for (const key of ['a', 'b']) m.notify({ key, text: `A notice ${key} with a longer text that needs two lines`, tone: 'danger' });
    });
    const notices = page.locator('[data-notices] > *');
    await expect(notices).toHaveCount(2);
    for (const n of await notices.all()) await expect(n).toBeInViewport({ ratio: 1 });
    await page.evaluate(async () => {
      const at = '/src/sdk/questions.ts';
      const m = (await import(/* @vite-ignore */ at)) as { ask(a: object): Promise<string> };
      void m.ask({ title: 'Restart shop?', body: 'It stops for a moment.', verb: 'Restart shop', keep: 'Leave it running' });
    });
    const dialog = page.getByRole('alertdialog').or(page.getByRole('dialog'));
    await expect(dialog).toBeVisible();
    for (const n of await notices.all()) await expect(n).toBeInViewport({ ratio: 1 });
    // A trial click fails if anything lies on top of the button.
    for (const b of await dialog.locator('button').filter({ hasText: /Restart|Leave/ }).all()) await b.click({ trial: true, timeout: 5000 });
    expect(await dialog.locator('button').filter({ hasText: /Restart|Leave/ }).count()).toBe(2);
  });
}

test('a click counts although the field that it leaves shows its problem', async ({ page }) => {
  // The server of this page has no owner and allows the sign-in for development.
  await page.route('**/src/mock/server.ts*', async (r) => {
    const res = await r.fetch();
    const text = await res.text();
    const body = text.replace(/claimed: true,\s*signedIn: true/, 'claimed: false, signedIn: false, dev: true');
    expect(body).not.toBe(text);
    await r.fulfill({ response: res, body });
  });
  await page.goto('/');
  await expect(page.getByRole('textbox')).toBeFocused();
  const button = page.getByRole('button', { name: 'Sign in for development' });
  await button.evaluate((b) => b.addEventListener('click', () => { document.title = 'clicked'; }));
  const at = (await button.boundingBox())!;
  await page.mouse.move(at.x + at.width / 2, at.y + 3);
  await page.mouse.down();
  await page.waitForTimeout(100);
  expect(await button.boundingBox()).toEqual(at);
  await page.mouse.up();
  await expect(page).toHaveTitle('clicked');
  await expect(page.getByRole('textbox')).toHaveAttribute('aria-invalid', 'true');
});
