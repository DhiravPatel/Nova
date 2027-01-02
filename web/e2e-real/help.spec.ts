import { readFileSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * Help on an installed package. It expects a server nobody has claimed and the account "robin".
 * The server needs no internet; the test looks that the page asks nobody else.
 */
interface Explained { code?: string; message: string; causes: string[]; effect: string; next: string }
interface Search { answer?: { article: string; parts: { text: string }[] }; results: { kind: string; id: string; text?: string }[]; says?: string; close: string[] }
interface Report { text: string; title: string; hole: boolean; hidden: number; open?: string }

const go = async (page: Page, to: string) => page.evaluate((h) => { location.hash = h; }, to);
const secret = 'ghp_9aK2mQ7xVb4TzR8sLw3NcE6yUf1HjD5pGo0i';

test('help: explains, finds, looks up, and reports without a secret or a word to anybody', async ({ browser }) => {
  test.skip(!url || !ssh.length, 'needs an installed server');
  test.setTimeout(300_000);
  const page = await claimed(browser);
  page.setDefaultTimeout(30_000);
  const bad: string[] = [];
  const elsewhere: string[] = [];
  page.on('pageerror', (e) => bad.push(e.message));
  page.on('request', (r) => { if (/^(http|ws)/.test(r.url()) && new URL(r.url()).host !== new URL(url!).host) elsewhere.push(r.url()); });

  await test.step('HLP-05: the manual answers fast, with the values of this server', async () => {
    const times: number[] = [];
    for (const text of ['how do I get back a deleted file', 'wildcard', 'restart a service', 'lost my phone', 'cron', 'port is taken', 'backup', 'passwort', 'docker logs', 'free space']) {
      const since = Date.now();
      await wish<Search>(page, 'hlp.search', { text });
      times.push(Date.now() - since);
    }
    times.sort((a, b) => a - b);
    console.log(`search: ${times.join(', ')} ms with the way through the network`);
    const a = await wish<Search>(page, 'hlp.search', { text: 'how do I get back a deleted file' });
    expect(a.answer?.article).toBe('files');
    expect(JSON.stringify(a)).not.toContain('{value');
    const none = await wish<Search>(page, 'hlp.search', { text: 'wildcartt' });
    expect(none.results.length > 0 || none.close.length > 0).toBe(true);
  });

  await test.step('every article of the manual opens', async () => {
    const all = await wish<{ id: string }[]>(page, 'hlp.contents', {});
    expect(all.length).toBeGreaterThan(40);
    for (const a of all) {
      const x = await wish<{ blocks: unknown[] }>(page, 'hlp.article', { id: a.id });
      expect(x.blocks.length, a.id).toBeGreaterThan(0);
    }
  });

  await test.step('HLP-02: the open window is explained and the next click takes it away', async () => {
    await go(page, '#/files');
    const files = page.getByRole('region', { name: /^Files/ }).first();
    await expect(files.getByRole('tab', { name: 'Trash' })).toBeVisible();
    await page.keyboard.press('Alt+h');
    const what = page.getByRole('dialog', { name: /What is what in Files/ });
    await expect(what.getByRole('listitem').first()).toBeVisible();
    await files.getByRole('tab', { name: 'Transfers' }).click();
    await expect(what).toBeHidden();
  });

  await test.step('HLP-01: a click has a command, a secret in it never comes back', async () => {
    const c = await wish<{ lines: { text: string }[] }>(page, 'hlp.command', { action: 'files.create', input: { folder: '/home/robin', name: "it's; rm -rf", kind: 'folder' } });
    expect(c.lines).toHaveLength(1);
    // The line does in a real shell what it says, and nothing else.
    on(`sudo -u robin -H sh`, `${c.lines[0]!.text}\n`);
    expect(on(`sudo ls -d "/home/robin/it's; rm -rf"`).trim()).toBe("/home/robin/it's; rm -rf");
    on(`sudo rmdir "/home/robin/it's; rm -rf"`);
    const s = await wish<object>(page, 'hlp.command', { action: 'files.create', input: { folder: '/home/robin', name: secret, kind: 'file' } });
    expect(JSON.stringify(s)).not.toContain(secret);
  });

  await test.step('HLP-06: numbers and messages have a page', async () => {
    const own = await wish<{ found: Explained[] }>(page, 'hlp.error', { text: 'FIL-08-E1' });
    expect(own.found[0]).toMatchObject({ code: 'FIL-08-E1' });
    await go(page, '#/help?error=No%20space%20left%20on%20device');
    for (const head of ['Cause', 'Effect', 'Solution']) await expect(page.getByRole('heading', { name: head, exact: true }).first()).toBeVisible();
  });

  await test.step('HLP-07: the view changes at once and comes back after a reload', async () => {
    const out = await wish<{ before: string }>(page, 'hlp.view.set', { window: 'help', view: 'calm' });
    expect(out.before).toBe('');
    await page.reload();
    await go(page, '#/help');
    await expect(page.getByRole('button', { name: 'View: Calm' }).first()).toBeVisible();
    await wish(page, 'hlp.view.set', { window: 'help', view: '' });
  });

  await test.step('HLP-08: a report names nobody and nothing of this server', async () => {
    const host = on('hostname').trim();
    const said = `Robin Example signed in on ${host} from 203.0.113.77 with ${secret} and opened /home/robin/private/plan.txt`;
    const r = await wish<Report>(page, 'hlp.report.prepare', { kind: 'problem', did: said, expected: '', happened: 'It stopped.' });
    for (const x of ['Robin', host, '203.0.113.77', secret, 'plan.txt', '/home/robin']) expect(r.text + r.title).not.toContain(x);
    expect(r.hidden).toBeGreaterThan(3);
    const h = await wish<Report>(page, 'hlp.report.prepare', { kind: 'problem', did: 'I can read the files of other people without a password', expected: '', happened: '' });
    expect(h.hole).toBe(true);
    expect(h.open).toBeUndefined();

    await go(page, '#/help?tab=report');
    await page.getByLabel('What happened?').fill(said);
    await page.getByRole('button', { name: 'Read the report' }).click();
    const file = page.waitForEvent('download');
    await page.getByRole('button', { name: 'Store as a file' }).click();
    const text = readFileSync(await (await file).path(), 'utf8');
    expect(text).toContain('### Facts');
    expect(text).not.toContain(secret);
  });

  await test.step('HLP-09: nothing is announced on a new server', async () => {
    const n = await wish<{ points: unknown[]; version: string }>(page, 'hlp.news', {});
    expect(n.points).toEqual([]);
  });

  // What was typed stands in no log of the server.
  expect(on(`sudo journalctl -u 'nova*' --since '-15min' --no-pager | grep -c ${secret} || true`).trim()).toBe('0');
  expect(elsewhere, 'the page asked somebody else').toEqual([]);
  expect(bad).toEqual([]);
});
