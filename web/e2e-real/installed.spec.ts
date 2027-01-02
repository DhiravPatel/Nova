import { execFileSync } from 'node:child_process';
import { expect, test, type Page } from '@playwright/test';
import { device } from './server.ts';

/**
 * Journey 1 of chapter 6.4 on an installed package, through a real SSH tunnel: from a fresh server to a page of one's
 * own, and what an Owner does next. It changes the server, so it runs only on one that can be thrown away:
 * The server needs an ordinary account "robin", and the account of the SSH connection sudo without a password.
 * NOVA_RESUME=1 goes on after the claim and the project of an earlier run, to work on a later step.
 *   NOVA_URL=http://localhost:8443 NOVA_SSH='ssh -F config host' npx playwright test -c playwright.real.config.ts installed
 */
const url = process.env['NOVA_URL'];
const ssh = (process.env['NOVA_SSH'] ?? '').split(' ').filter(Boolean);
const on = (cmd: string) => execFileSync(ssh[0]!, [...ssh.slice(1), cmd], { encoding: 'utf8', timeout: 60_000 });
/** As the person whose account NOVA uses. */
const me = (cmd: string) => on(`sudo -iu robin sh -c '${cmd}'`);
const shot = (page: Page, name: string) => page.screenshot({ path: `test-results/installed-${name}.png` });
const win = (page: Page) => page.locator('[data-window]').last();

const resume = process.env['NOVA_RESUME'] === '1';
const kept = 'node_modules/.cache/installed-session.json';

test.use({ actionTimeout: 20_000 });
test('from a fresh server to a page of one\'s own', async ({ browser }) => {
  test.skip(!url || !ssh.length, 'needs an installed server');
  test.setTimeout(420_000);
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, ...(resume && { storageState: kept }) });
  const page = await context.newPage();
  page.setDefaultTimeout(20_000);
  const bad: string[] = [];
  page.on('pageerror', (e) => bad.push(`error: ${e.message}`));
  page.on('console', (m) => m.type() === 'error' && !/Failed to load resource/.test(m.text()) && bad.push(`console: ${m.text().slice(0, 300)}`));
  page.on('response', (r) => {
    if (r.status() >= 500) void r.text().then((t) => bad.push(`${r.status()} ${r.url()}: ${t.slice(0, 300)}`), () => undefined);
  });
  const open = async (at: string) => {
    await page.goto('about:blank');
    await page.goto(`${url}/#/${at}`);
  };

  if (!resume) await test.step('INS and IAM: claim', async () => {
    await device(context, page);
    const code = /#claim=([\w-]+)|^\s*((?:[A-Z0-9]{4,5}-)+[A-Z0-9]{4,5})\s*$/m.exec(on('sudo nova claim-code'))!;
    await page.goto(`${url}/#claim=${code[1] ?? code[2]}`);
    await page.getByRole('button', { name: 'Check code' }).click();
    await page.getByLabel('Your name').fill('Robin Example');
    await page.getByLabel('User name').fill('robin');
    await page.getByRole('combobox').click();
    await page.getByRole('option', { name: /^robin/ }).click();
    await page.getByLabel(/^Password for emergencies/).fill('river candle orbit 77 maple');
    await page.getByLabel('Password again').fill('river candle orbit 77 maple');
    await page.getByRole('button', { name: 'Create passkey and finish' }).click();
    const first = await page.getByRole('list', { name: 'Recovery codes' }).getByRole('listitem').first().textContent();
    await page.getByLabel('Type one of the new codes').fill(first!);
    await page.getByRole('button', { name: 'Finish' }).click();
    await expect(page.getByRole('button', { name: /Robin Example/ })).toBeVisible();
  });

  if (!resume) await test.step('PRJ: the sample project', async () => {
    await page.getByRole('radio', { name: /With a small sample/ }).click();
    await page.getByRole('button', { name: 'Create sample project' }).click();
    const dialog = page.getByRole('dialog', { name: 'Create a project' });
    await dialog.getByLabel('Name').fill('my-page');
    await dialog.getByRole('button', { name: 'Create project' }).click();
    // Creating it starts it as well. The page says so as soon as it answers.
    const made = page.getByRole('dialog', { name: 'Create “my-page”' });
    await expect(made.getByText(/^It runs on port 3\d{3}\.$/)).toBeVisible({ timeout: 90_000 });
    expect(on('ss -Hltn')).toMatch(/127\.0\.0\.1:3\d{3}\s/);
    await made.getByRole('button', { name: 'Open project' }).click();
    await expect(page.getByText('Running', { exact: true }).first()).toBeVisible();
    expect(me('ls ~/projects/my-page')).toContain('index.html');
    await shot(page, 'project');
  });

  if (!resume) await context.storageState({ path: kept });

  await test.step('EDT: change a word', async () => {
    const home = me('echo -n $HOME');
    await open(`files?path=${encodeURIComponent(`${home}/projects/my-page`)}`);
    const files = win(page);
    await files.getByText('index.html').first().dblclick();
    await files.getByRole('button', { name: 'Edit', exact: true }).click();
    const text = win(page).locator('.monaco-editor').first();
    await expect(text).toBeVisible();
    await text.click();
    await page.keyboard.press('ControlOrMeta+Home');
    await page.keyboard.press('ControlOrMeta+a');
    await page.keyboard.press('Delete'); // "<" over a selection would be put around it
    await page.keyboard.type('<!doctype html><title>Mine</title><h1>Changed by Robin</h1>');
    await page.keyboard.press('ControlOrMeta+s');
    await expect.poll(() => me('cat ~/projects/my-page/index.html')).toContain('Changed by Robin');
    await shot(page, 'editor');
  });

  await test.step('PRV: see it', async () => {
    // Other programs may have a port near it: the one that serves the changed page is ours.
    const port = on('for p in $(seq 3000 3020); do curl -s -m 2 localhost:$p | grep -q "Changed by Robin" && echo $p; done; true').trim();
    expect(port).toMatch(/^3\d{3}$/);
    await open('previews');
    await win(page).getByRole('row', { name: new RegExp(port) }).first().click();
    const button = win(page).getByRole('button', { name: /^Open/ }).first();
    if (await button.isVisible()) await button.click();
    const frame = page.frameLocator(`iframe[title="Preview of port ${port}"]`);
    await expect(frame.getByText('Changed by Robin')).toBeVisible();
    await shot(page, 'preview');
  });

  await test.step('TRM: a shell of the person', async () => {
    await open('terminal?folder=~');
    const go = page.getByRole('button', { name: 'Open shell' });
    if (await go.isVisible({ timeout: 2000 }).catch(() => false)) await go.click();
    await page.waitForTimeout(1500);
    await win(page).locator('.xterm').first().click();
    await page.keyboard.type('id -un > /tmp/nvtest-who; echo done-$((40+2))\n');
    await expect.poll(() => on('cat /tmp/nvtest-who 2>/dev/null || true')).toBe('robin\n');
    await shot(page, 'terminal');
  });

  await test.step('SVC: restart a service through the helper', async () => {
    const pid = () => on('systemctl show -p MainPID --value cron').trim();
    const before = pid();
    await open('services?service=cron.service');
    await win(page).getByRole('button', { name: 'Restart', exact: true }).first().click();
    const ask = page.getByRole('alertdialog').or(page.getByRole('dialog')).getByRole('button', { name: /^Restart/ });
    if (await ask.isVisible({ timeout: 2000 }).catch(() => false)) await ask.click();
    await expect.poll(pid).not.toBe(before);
    await shot(page, 'service');
  });

  await test.step('INS-12: the connection doctor', async () => {
    await open('welcome?tab=doctor');
    await page.getByRole('button', { name: 'Check connection' }).click();
    await expect(page.getByText('Every link is in order.')).toBeVisible();
    await shot(page, 'doctor');
  });

  for (const app of ['monitor', 'disks', 'logs', 'alerts', 'audit', 'git', 'settings', 'updates', 'containers']) {
    await test.step(app, async () => {
      await open(app);
      await expect(win(page)).toBeVisible();
      await page.waitForTimeout(2500);
      await shot(page, app);
    });
  }
  // Before the first preview NOVA attacks itself from the preview address (PRV-02). These refusals are the proof.
  const refused = [/nova-gate\/border/, /fetching the script/, /from origin 'http:\/\/127\.0\.0\.1:8444' has been blocked by CORS/, /api\/v1\/live' failed: .* 403/];
  expect([...new Set(bad)].filter((b) => !refused.some((r) => r.test(b)))).toEqual([]);
});
