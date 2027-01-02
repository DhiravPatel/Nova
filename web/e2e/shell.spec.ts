import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { expect, test, type Page } from '@playwright/test';

/** The desktop and its settings in stage 1.0 (DSK-02 05 06 10 13 14 16 17, SET-05 06 07 10). */
const axe = readFileSync(createRequire(import.meta.url).resolve('axe-core/axe.min.js'), 'utf8');
async function problems(page: Page) {
  // Colours count only after a layer has faded in.
  await page.evaluate(() => Promise.all(document.getAnimations().filter((a) => a.effect?.getTiming().iterations !== Infinity).map((a) => a.finished.catch(() => null))));
  await page.evaluate(axe);
  return page.evaluate(async () => {
    const r = await (globalThis as unknown as { axe: { run(d: Document, o: object): Promise<{ violations: { id: string; nodes: { html: string; failureSummary?: string }[] }[] }> } }).axe.run(document, { rules: { region: { enabled: false } } });
    return r.violations.map((v) => `${v.id}: ${v.nodes.slice(0, 3).map((n) => `${n.html.slice(0, 140)} ${n.failureSummary ?? ''}`).join(' | ')}`);
  });
}
const windows = (page: Page) => page.locator('[data-window]:visible');
/** The first page of all waits until the development server has translated the whole desktop. */
const ready = (page: Page) => expect(page.getByRole('button', { name: 'All applications' }).first()).toBeVisible({ timeout: 20_000 });
/** Opens an application with the keyboard alone. */
async function byKeys(page: Page, text: string) {
  await page.keyboard.press('ControlOrMeta+k');
  await page.getByRole('combobox').fill(text);
  await expect(page.getByRole('option').first()).toBeVisible();
  await page.keyboard.press('Enter');
}
const wide = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth > innerWidth || [...document.querySelectorAll('button, input:not([type=file], [aria-hidden=true]), [role=combobox]')].some((e) => {
  const r = e.getBoundingClientRect();
  return r.width > 0 && !e.closest('[role=tablist], [role=radiogroup]') && (r.right > innerWidth + 1 || r.left < -1);
}));

test('DSK-02 two windows beside each other share one edge, by mouse and by keyboard', async ({ page }) => {
  await page.goto('/');
  await ready(page);
  await byKeys(page, 'demo');
  await expect(windows(page)).toHaveCount(1);
  await page.keyboard.press('Alt+ArrowLeft');
  await byKeys(page, 'settings');
  await expect(windows(page)).toHaveCount(2);
  await page.keyboard.press('Alt+ArrowRight');
  const edge = page.getByRole('separator', { name: /^Edge between/ });
  await expect(edge).toBeVisible();
  const at = async () => (await Promise.all((await windows(page).all()).map((w) => w.boundingBox()))).map((b) => ({ x: Math.round(b!.x), w: Math.round(b!.width) })).sort((a, b) => a.x - b.x);
  expect(await at()).toEqual([{ x: 0, w: 636 }, { x: 644, w: 636 }]);
  const e = (await edge.boundingBox())!;
  await page.mouse.move(e.x + e.width / 2, e.y + 200);
  await page.mouse.down();
  await page.mouse.move(e.x + e.width / 2 + 120, e.y + 200, { steps: 6 });
  await page.mouse.up();
  const [l, r] = await at();
  expect(l!.w).toBeGreaterThan(730);
  expect(r!.x - l!.w).toBe(8);
  await edge.focus();
  await page.keyboard.press('ArrowLeft');
  expect((await at())[0]!.w).toBeLessThan(l!.w);
  // Turning the screen keeps the order.
  await page.setViewportSize({ width: 1000, height: 1200 });
  await expect.poll(async () => { const [a, b] = await at(); return { gap: b!.x - a!.w, end: b!.x + b!.w }; }).toEqual({ gap: 8, end: 1000 });
});

test('DSK-05 workspaces by keyboard: create, switch, move, remove and restore', async ({ page }) => {
  await page.goto('/');
  await ready(page);
  await byKeys(page, 'demo');
  await expect(windows(page)).toHaveCount(1);
  await page.getByRole('button', { name: 'Workspaces' }).focus();
  await page.keyboard.press('Enter');
  const d = page.getByRole('dialog', { name: 'Workspaces' });
  await d.getByRole('button', { name: 'New workspace' }).press('Enter');
  await d.getByLabel('Name').fill('Shop');
  await page.keyboard.press('Enter');
  await expect(d).toBeHidden();
  await expect(windows(page)).toHaveCount(0);
  await byKeys(page, 'settings');
  await expect(windows(page)).toHaveCount(1);
  await page.keyboard.press('Alt+1');
  await expect(page.getByText('12,000 services')).toBeVisible();
  await page.keyboard.press('Alt+2');
  await expect(page.getByText('12,000 services')).toBeHidden();
  await page.waitForTimeout(1500); // The invented server cannot receive what is sent while the page closes.
  await page.reload();
  await expect(page.getByRole('button', { name: 'Workspaces, now Shop' })).toBeVisible();
  await page.getByRole('button', { name: 'Workspaces, now Shop' }).click();
  expect(await problems(page)).toEqual([]);
  await d.getByRole('button', { name: 'Actions for Shop' }).click();
  await page.getByRole('menuitem', { name: 'Remove workspace' }).click();
  await expect(d.getByText('Removed workspaces')).toBeVisible();
  await d.getByRole('button', { name: 'Restore Shop' }).click();
  await expect(page.getByRole('button', { name: 'Workspaces, now Shop' })).toBeVisible();
  await expect(windows(page)).toHaveCount(1);
});

test('DSK-06 another device takes the desktop, and this one takes it back', async ({ page }) => {
  await page.goto('/');
  await ready(page);
  await byKeys(page, 'demo');
  await page.evaluate(() => (globalThis as unknown as { mock: { elsewhere(d: string): void } }).mock.elsewhere('Firefox on Linux'));
  await expect(page.getByText(/Your desktop continues on/)).toBeVisible();
  await page.getByRole('button', { name: 'Continue here' }).click();
  await expect(page.getByText(/Your desktop continues on/)).toBeHidden();
});

test('DSK-06-T03 a damaged arrangement opens a clean desktop and lists the earlier ones', async ({ page }) => {
  await page.addInitScript(() => sessionStorage.setItem('nova.mock.layout', JSON.stringify({ v: 1, desk: { windows: 'broken', stack: 7 }, look: { theme: 'neon', textSize: 9000 } })));
  await page.goto('/');
  const d = page.getByRole('dialog', { name: 'Your last layout could not be restored.' });
  await expect(d).toBeVisible();
  expect(await problems(page)).toEqual([]);
  await d.getByRole('button', { name: /^Use this one/ }).first().click();
  await expect(windows(page)).toHaveCount(1);
});

test('DSK-06 a layout of an older version keeps its windows and choices', async ({ page }) => {
  await page.addInitScript(() => sessionStorage.setItem('nova.mock.layout', JSON.stringify({
    v: 1, desk: { windows: [{ id: 'a', app: 'demo', params: {}, title: '', rect: { x: 40, y: 40, w: 700, h: 460, aw: 1280, ah: 700 }, mode: 'free', min: false }], stack: ['a'], pins: null }, look: { theme: 'dark', restore: 'everything' },
  })));
  await page.goto('/');
  await expect(page.getByText('12,000 services')).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
});

for (const theme of ['light', 'dark', 'contrast'] as const) {
  test(`DSK-10 every accent stays readable in the theme ${theme}`, async ({ page }) => {
    await page.addInitScript((t) => localStorage.setItem('nova.look', JSON.stringify({ theme: t })), theme);
    await page.goto('/#/settings?group=look');
    await expect(page.getByRole('group', { name: 'Accent colour' })).toBeVisible();
    for (const accent of ['#2f6feb', '#b45309', '#7c3aed', '#ffff00', '#000000', '#ffffff', '#ff0000']) {
      await page.evaluate(async (a) => {
        const at = '/src/sdk/look.ts';
        ((await import(/* @vite-ignore */ at)) as { setLook(l: object): void }).setLook({ accent: a });
      }, accent);
      await page.waitForTimeout(200);
      expect(await problems(page), accent).toEqual([]);
    }
  });
}

test('DSK-14 a walk without a mouse: change a shortcut, use it, and come back', async ({ page }) => {
  await page.goto('/');
  await ready(page);
  await page.keyboard.press('ControlOrMeta+k');
  await page.getByRole('combobox').fill('shortcuts');
  await page.keyboard.press('Enter');
  const d = page.getByRole('dialog', { name: 'Shortcuts' }).or(page.getByRole('dialog', { name: 'Keyboard shortcuts' }));
  await expect(d).toBeVisible();
  await page.waitForTimeout(400); // Colours count only after the dialog has faded in.
  expect(await problems(page)).toEqual([]);
  await d.getByRole('button', { name: 'Change the shortcut for Open quick settings' }).press('Enter');
  // The browser keeps this one, and a letter alone would fire while typing.
  await page.keyboard.press('ControlOrMeta+t');
  await expect(d.getByText('Your browser keeps this combination for itself.')).toBeVisible();
  await d.getByRole('button', { name: 'Press another one' }).press('Enter');
  await page.keyboard.press('Alt+w');
  await expect(d.getByText(/This combination already belongs to/)).toBeVisible();
  await d.getByRole('button', { name: 'Press another one' }).press('Enter');
  await page.keyboard.press('Alt+y');
  await page.keyboard.press('Enter');
  await expect(d.getByRole('button', { name: 'Put back the shortcut for Open quick settings' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(d).toBeHidden();
  await page.keyboard.press('Alt+y');
  await expect(page.getByRole('dialog', { name: 'Quick settings' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog', { name: 'Quick settings' })).toBeHidden();
});

test('DSK-16 a link to another server and to nowhere explains itself', async ({ page }) => {
  await page.goto('/#/nonsense');
  await expect(page.getByRole('dialog', { name: 'This link leads nowhere.' })).toBeVisible();
  expect(await problems(page)).toEqual([]);
});

test('DSK-17 quick settings change at once and can be chosen', async ({ page }) => {
  await page.goto('/');
  await ready(page);
  await byKeys(page, 'quick settings');
  const d = page.getByRole('dialog', { name: 'Quick settings' });
  await d.getByRole('radio', { name: 'Dark' }).click();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await page.waitForTimeout(300);
  expect(await problems(page)).toEqual([]);
  await d.getByRole('button', { name: 'Choose' }).click();
  await d.getByRole('checkbox', { name: 'Text size' }).click();
  await d.getByRole('button', { name: 'Done' }).click();
  await d.getByRole('button', { name: 'Larger text' }).click();
  await expect.poll(() => page.evaluate(() => document.documentElement.style.getPropertyValue('--text-size'))).toBe('110');
});

test('DSK-13 a phone begins with its own page, and every page of the settings fits 320 pixels', async ({ browser }) => {
  const context = await browser.newContext({ viewport: { width: 320, height: 640 }, hasTouch: true, isMobile: true, baseURL: test.info().project.use.baseURL });
  const page = await context.newPage();
  await page.goto('/');
  await expect(page.getByRole('heading', { name: / now$/ })).toBeVisible();
  await page.waitForTimeout(500);
  expect(await wide(page)).toBe(false);
  expect(await problems(page)).toEqual([]);
  const small = await page.evaluate(() => [...document.querySelectorAll('button:not([aria-hidden=true])')].filter((b) => { const r = b.getBoundingClientRect(); return r.width > 0 && r.height < 43; }).map((b) => b.outerHTML.slice(0, 120)));
  expect(small).toEqual([]);
  for (const group of ['look', 'region', 'modules', 'history', 'back']) {
    await page.goto(`/#/settings?group=${group}`);
    await expect(page.getByRole('button', { name: 'All groups' })).toBeVisible();
    await page.waitForTimeout(500);
    expect(await wide(page), group).toBe(false);
    expect(await problems(page), group).toEqual([]);
  }
  await context.close();
});

test('SET-07 a new zone of the device is asked about', async ({ browser }) => {
  const context = await browser.newContext({ timezoneId: 'Asia/Tokyo', baseURL: test.info().project.use.baseURL });
  const page = await context.newPage();
  await page.addInitScript(() => localStorage.getItem('nova.zone') ?? localStorage.setItem('nova.zone', 'Europe/Berlin'));
  await page.goto('/');
  await expect(page.getByText(/Your device is now in the time zone Asia\/Tokyo/)).toBeVisible();
  expect(await problems(page)).toEqual([]);
  await page.getByRole('button', { name: 'Use Asia/Tokyo' }).click();
  await expect(page.getByText(/Your device is now/)).toBeHidden();
  await page.reload();
  await ready(page);
  await expect(page.getByText(/Your device is now/)).toBeHidden();
  await context.close();
});

test('the home screen of a phone gets a name and a picture', async ({ page, request }) => {
  await page.goto('/');
  const at = await page.locator('link[rel=manifest]').getAttribute('href');
  const m = (await (await request.get(at!)).json()) as { icons: { src: string }[]; display: string };
  expect(m.display).toBe('standalone');
  for (const i of m.icons) expect((await request.get(i.src)).ok(), i.src).toBe(true);
});
