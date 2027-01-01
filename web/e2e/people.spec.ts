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
/** Critical: the typed name, then the identity. */
async function confirm(page: Page, name: string, verb: string) {
  const d = page.getByRole('alertdialog');
  await d.getByLabel(`Type ${name} to confirm`).fill(name);
  await d.getByRole('button', { name: verb }).click();
  await page.getByLabel('Code from your authenticator app').fill('123456');
  await page.getByRole('button', { name: 'Confirm with code' }).click();
}
const tooWide = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth > innerWidth || [...document.querySelectorAll('button, input:not([type=file], [aria-hidden=true]), [role=combobox]')].filter((e) => {
  const r = e.getBoundingClientRect();
  // A breadcrumb and the tabs scroll inside their own line.
  return r.width > 0 && !e.closest('[role=tablist], nav ol, [aria-hidden=true]') && (r.right > innerWidth + 1 || r.left < -1);
}).map((e) => e.outerHTML.slice(0, 120)).join());

test('invite a person, who then opens the link and signs in for the first time', async ({ page }) => {
  await page.goto('/#/people?tab=people');
  await expect(page.getByText('Sam Example')).toBeVisible();
  await page.getByRole('button', { name: 'Invite person' }).click();
  await page.getByLabel('Name', { exact: true }).fill('Alex Example');
  await page.getByRole('combobox', { name: 'Project' }).fill('sho');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(page.getByText('With it come 2 applications, 1 database, 2 containers, and 3 secrets.')).toBeVisible();
  await page.getByRole('button', { name: 'Create invitation' }).click();
  await confirm(page, 'Alex Example', 'Create invitation');
  const link = (await page.getByRole('region', { name: 'Invitation link' }).textContent())!;
  expect(link).toMatch(/^http:\/\/127\.0\.0\.1:\d+\/#\/invite\/token-\d+$/);
  await page.getByRole('dialog').getByRole('button', { name: 'Close' }).last().click();

  // The same tab: somebody else is signed in, and the address is cleaned at once.
  await page.evaluate((l) => { location.hash = new URL(l).hash; }, link);
  await expect(page.getByText('You are signed in as Robin Example')).toBeVisible();
  expect(page.url()).not.toContain('invite');
  expect(await problems(page)).toEqual([]);
  await page.getByRole('button', { name: 'Sign out and continue' }).click();
  await page.getByRole('button', { name: 'Accept invitation' }).click();
  await page.getByLabel('Password', { exact: true }).fill('three quiet river stones');
  await page.getByLabel('Password again').fill('three quiet river stones');
  await page.getByRole('button', { name: 'Continue to the app' }).click();
  await page.getByLabel('First code').fill('123456');
  await page.getByRole('button', { name: 'Finish' }).click();
  await expect(page.getByRole('list', { name: 'Recovery codes' })).toBeVisible();
});

test('raised rights are visible the whole time and can be ended', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('button', { name: /look and session/ }).click();
  await page.getByRole('menuitem', { name: 'Raise my rights' }).click();
  await page.getByLabel('Reason').fill('Repair the mail');
  await page.getByRole('button', { name: 'Raise my rights' }).click();
  await confirm(page, 'administrator rights', 'Raise my rights');
  await expect(page.getByRole('timer')).toHaveText(/14 min \d+ s left/);
  expect((await page.locator('[data-raised]').boundingBox())!.y).toBe(0);
  await page.waitForTimeout(400);
  expect(await problems(page)).toEqual([]);
  await page.setViewportSize({ width: 320, height: 640 });
  await expect(page.getByRole('button', { name: 'End now' })).toBeInViewport({ ratio: 1 });
  await page.getByRole('button', { name: 'End now' }).click();
  await expect(page.getByRole('timer')).toHaveCount(0);
});

test('320 pixels: every page of People fits', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 640 });
  for (const [at, text] of [
    ['tab=people', 'Sam Example'], ['tab=people&view=invitations', 'Alex Example'], ['tab=access', 'Every right with its source'], ['tab=requests', 'Requests of Sam Example'], ['tab=roles', 'Keeps things running'],
    ['tab=ownership', 'Two Owners are recommended'], ['person=p3', 'When somebody leaves'], ['person=p3&leave=remove', 'A hidden way in'], ['tab=people&invite~=true', 'Nothing is created until'],
  ] as const) {
    await page.goto('about:blank');
    await page.goto(`/#/people?${at}`);
    await expect(page.getByText(text).first(), at).toBeVisible();
    await page.waitForTimeout(400);
    expect(await tooWide(page), at).toBeFalsy();
    expect(await problems(page), at).toEqual([]);
  }
});

for (const theme of ['light', 'dark', 'contrast'] as const) {
  test(`contrast of People in the theme ${theme}`, async ({ page }) => {
    await page.addInitScript((t) => localStorage.setItem('nova.look', JSON.stringify({ theme: t })), theme);
    await page.goto('/#/people?person=p3');
    await expect(page.getByText('When somebody leaves')).toBeVisible();
    await page.waitForTimeout(400);
    expect(await problems(page)).toEqual([]);
    await page.getByRole('button', { name: 'Give access' }).click();
    await expect(page.getByRole('dialog')).toBeVisible();
    await page.waitForTimeout(400);
    expect(await problems(page)).toEqual([]);
  });
}
