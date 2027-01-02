import { expect, test } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Backups on an installed package, through the real sender and the real helper: to object storage, to an SSH server and
 * to a disk, and back. It changes the server, so it runs only on one that can be thrown away. It expects a server
 * nobody has claimed, the account "robin", and the targets that NOVA_TARGETS names as JSON: [{"name","place"}].
 *   NOVA_URL=http://localhost:8443 NOVA_SSH='ssh -F config host' NOVA_TARGETS='[…]' npx playwright test -c playwright.real.config.ts backups
 */
const phase = process.env['NOVA_LOST'] === '1' ? 'lost' : process.env['NOVA_START'] === '1' ? 'start' : 'first'; // each claims a fresh server
const places = JSON.parse(process.env['NOVA_TARGETS'] ?? '[]') as { name: string; place: Record<string, unknown> }[];
/** A script as the person whose account NOVA uses, in their home; encoded, so that no shell on the way changes it. */
const me = (script: string) => on(`echo ${Buffer.from(`cd\n${script}`).toString('base64')} | base64 -d | sudo -u robin -H sh -e`);
/** What a project says: the content of files and the rows of databases. SQLite's own backup counts in the header, so bytes of a database differ. */
const says = (dir: string) => me(`cd ${dir}; find . -type f ! -name '*.db' | sort | xargs -d '\\n' sha256sum; python3 -c 'import sqlite3
for l in sqlite3.connect("app.db").iterdump(): print(l)' | sha256sum`);

interface Copy { id: string; name: string; state: string; raw: number; new: number; at: string; ended: string; held: { target: string; state: string; error?: string }[]; parts: { kind: string; id: string; files: number; error?: unknown }[] }
interface Overview { targets: { id: string; name: string; look: { deletes: boolean; up: number; down: number; free: number }; rating: Record<string, string> }[]; plans: { id: string; health: string; reasons: string[] }[] }

test.use({ actionTimeout: 20_000 });
test('copies leave the server and come back', async ({ browser }) => {
  test.skip(!url || !ssh.length || !places.length || phase !== 'first', 'needs an installed server and targets');
  test.setTimeout(400_000);
  const page = await claimed(browser);

  const home = me('printf %s "$HOME"');
  me(`mkdir -p projects/shop/many; cd projects/shop; echo first > data.txt
for i in $(seq 400); do head -c 200000 /dev/urandom > many/$i.bin; done
python3 -c 'import sqlite3
c = sqlite3.connect("app.db"); c.execute("create table orders(id integer primary key, x)")
c.executemany("insert into orders(x) values(?)", [("y" * 100,)] * 20000); c.commit()'`);
  const shop = (await wish<{ projects: string[] }>(page, 'projects.import', { source: 'folder', dir: `${home}/projects/shop`, trusted: true })).projects[0]!;

  await test.step('targets', async () => {
    for (const t of places) {
      const place = { ...t.place };
      const look = await wish<{ hostKey?: string; fingerprint?: string; foreign: number }>(page, 'backups.target.look', { name: t.name, place });
      if (place['kind'] === 'sftp') {
        expect(look.fingerprint).toMatch(/^SHA256:/);
        place['hostKey'] = look.hostKey;
      }
      await wish(page, 'backups.target.set', { name: t.name, place }, t.name);
    }
  });
  const targets = (await wish<Overview>(page, 'backups.overview', {})).targets;
  console.log(targets.map((t) => `${t.name}: ${JSON.stringify(t.look)} ${JSON.stringify(t.rating)}`).join('\n'));

  const made = await wish<{ words: string[]; ask: number[] }>(page, 'backups.key.make', {}, 'Backup key');
  await wish(page, 'backups.key.confirm', { words: Object.fromEntries(made.ask.map((n) => [n, made.words[n - 1]])) });
  const plan = (await wish<{ plan: { id: string } }>(page, 'backups.plan.set', { name: 'All', everything: true, records: true, targets: targets.map((t) => t.id), later: true })).plan.id;

  const took = (c: Copy) => (Date.parse(c.ended) - Date.parse(c.at)) / 1000;
  const one = await job<Copy>(page, 'backups.run', { plan });
  expect(one.state, JSON.stringify(one)).toBe('complete');
  expect(one.held.map((h) => h.state), JSON.stringify(one.held)).toEqual(places.map(() => 'there'));
  const two = await job<Copy>(page, 'backups.run', { plan });
  console.log(`first ${one.raw} bytes in ${took(one)} s, second sent ${two.new} in ${took(two)} s`);
  for (const t of targets) {
    const r = await job<{ ok: boolean; target: string; bytes: number }>(page, 'backups.test', { plan });
    console.log(`test ${t.name}: ${JSON.stringify(r).slice(0, 300)}`);
    expect(r.ok).toBe(true);
  }
  expect((await wish<Overview>(page, 'backups.overview', {})).plans[0]).toMatchObject({ health: 'healthy' });

  await test.step('files and the project come back', async () => {
    const before = says('projects/shop');
    expect(before.split('\n').length).toBeGreaterThan(400);
    me('cd projects/shop; rm -r many app.db; echo changed > data.txt; echo new > later.txt');
    await job(page, 'backups.restore.files', { copy: one.id, name: one.name, kind: 'project', id: shop, paths: ['data.txt'], how: 'beside' }, one.name);
    expect(me('ls projects/shop')).toMatch(/data \(from .*\)\.txt/);
    const o = await job<{ name: string }>(page, 'backups.restore.project', { copy: two.id, name: two.name, project: shop, as: 'copy' }, two.name);
    expect(says(`projects/${o.name}`)).toBe(before);
    await job(page, 'backups.restore.project', { copy: two.id, name: two.name, project: shop, as: 'place', files: true, settings: true }, two.name);
    expect(says('projects/shop')).toBe(before);
  });
  await test.step('a damaged index on the server is made again', async () => {
    on('sudo systemctl stop nova-core.socket nova-core && echo "no database" | sudo -u nova-core tee /var/lib/nova/core/copies-index.db >/dev/null && sudo systemctl start nova-core.socket nova-core nova-web nova-preview');
    await expect.poll(() => page.evaluate(() => fetch('/api/v1/hello').then((r) => r.ok, () => false)), { timeout: 20_000 }).toBe(true);
    const v = await wish<{ text: string }>(page, 'backups.view', { copy: one.id, kind: 'project', id: shop, path: 'data.txt' });
    expect(v.text).toBe('first\n');
    const three = await job<Copy>(page, 'backups.run', { plan });
    expect(three.new).toBeLessThan(5_000_000);
  });
  on(`umask 077; printf '%s' '${made.words.join(' ')}' > ~/nvtest-words`);
  console.log(on('systemctl show nova-core nova-sender nova-helper -p Id -p MemoryPeak -p MemoryCurrent; sudo journalctl -u "nova-*" -p warning --since -10min --no-pager | tail -20'));
});

/**
 * The server is lost: a fresh installation gets nothing but a target and the words, which the test above left in
 * ~/nvtest-words. Run it after installing anew: NOVA_LOST=1 … playwright test … backups
 */
test('a lost server comes back from a target and twelve words', async ({ browser }) => {
  test.skip(!url || phase !== 'lost', 'needs a server installed anew');
  test.setTimeout(240_000);
  const text = on('cat ~/nvtest-words');
  const page = await claimed(browser);
  for (const t of places) {
    const place = { ...t.place };
    const visit = () => wish<{ hostKey?: string; foreign: number }>(page, 'backups.target.look', { name: t.name, place });
    let look = await visit();
    if (place['kind'] === 'sftp') { // shows itself first, and what it holds once its key is accepted
      place['hostKey'] = look.hostKey;
      look = await visit();
    }
    expect(look.foreign, t.name).toBeGreaterThan(0);
    await wish(page, 'backups.target.set', { name: t.name, place }, t.name);
  }
  const { targets } = await wish<Overview>(page, 'backups.overview', {});
  let n = 0;
  for (const t of targets) n = Math.max(n, (await wish<{ copies: number }>(page, 'backups.key.enter', { text, target: t.id }, 'Backup key')).copies);
  expect(n).toBeGreaterThanOrEqual(2);
  const { copies } = await wish<{ copies: Copy[] }>(page, 'backups.copies', {});
  const c = copies.find((x) => x.parts.some((p) => p.kind === 'project'))!;
  const old = c.parts.find((p) => p.kind === 'project')!;
  const o = await job<{ name: string; notes: string[] }>(page, 'backups.restore.project', { copy: c.id, name: c.name, project: old.id, as: 'copy' }, c.name);
  console.log(`${n} copies, project ${o.name}, notes ${JSON.stringify(o.notes)}`);
  expect(me(`ls projects/${o.name}/many | wc -l`).trim()).toBe('400');
});

/** The three steps of the interface, as a person takes them. Run it after installing anew: NOVA_START=1 … */
test('from nothing to a tested plan in the window', async ({ browser }) => {
  test.skip(!url || phase !== 'start', 'needs a server installed anew');
  test.setTimeout(180_000);
  const page = await claimed(browser);
  const home = me('printf %s "$HOME"');
  me('mkdir -p projects/shop; echo first > projects/shop/data.txt');
  await wish(page, 'projects.import', { source: 'folder', dir: `${home}/projects/shop`, trusted: true });
  const bad: string[] = [];
  page.on('pageerror', (e) => bad.push(e.message));
  page.on('console', (m) => m.type() === 'error' && !/Failed to load resource/.test(m.text()) && bad.push(m.text().slice(0, 500)));
  await page.goto('about:blank');
  await page.goto(`${url}/#/backups`);
  const win = page.locator('[data-window]').last();
  const shot = (n: string) => page.screenshot({ path: `test-results/backups-${n}.png` });
  await win.getByRole('radio', { name: /Another server \(SFTP\)/ }).click();
  await win.getByLabel('Address', { exact: true }).fill('sftp.far.test');
  await win.getByLabel('Port').fill('2222');
  await win.getByLabel('Name for the sign-in').fill('store');
  await shot('target');
  await win.getByLabel('Password', { exact: true }).fill('ein-langes-wort-77');
  await win.getByRole('button', { name: 'More settings' }).click();
  await win.getByLabel('Folder at the target').fill(`start-${Date.now()}`);
  const own = win.getByRole('checkbox', { name: /network/i });
  if (await own.count()) await own.first().check();
  await shot('target-filled');
  await win.locator('form button[type=submit]').click();
  await expect(win.getByText('Is this really your server?')).toBeVisible();
  await shot('fingerprint');
  await win.getByRole('button', { name: 'It is the same, continue' }).click();
  // Questions and the identity check appear one after the other; the device says yes by itself.
  const yes = async (name: string, typed: string) => {
    await page.getByRole('alertdialog').getByLabel(`Type ${typed} to confirm`).fill(typed);
    await page.getByRole('alertdialog').getByRole('button', { name, exact: true }).click();
    const key = page.getByRole('dialog').getByRole('button', { name: /passkey/i });
    if (await key.waitFor({ timeout: 2_000 }).then(() => true, () => false)) await key.click();
  };
  await expect(win.getByRole('button', { name: 'Save target' })).toBeVisible();
  await shot('rating');
  await win.getByRole('button', { name: 'Save target' }).click();
  await yes('Save target', 'Other server');
  await win.getByRole('button', { name: 'Create key' }).click();
  await yes('Create key', 'Backup key');
  const list = win.getByRole('list', { name: 'Words of the backup key' }).getByRole('listitem');
  await expect(list).toHaveCount(12);
  const words = await list.allTextContents();
  await win.getByRole('button', { name: 'I have written them down' }).click();
  await expect(win.getByRole('button', { name: 'Check words' })).toBeVisible();
  for (const label of await win.locator('form label').allTextContents()) {
    const n = Number(/Word (\d+)/.exec(label)?.[1]);
    if (n) await win.getByLabel(`Word ${n}`, { exact: true }).fill(words[n - 1]!.replace(/^\d+/, '').trim());
  }
  await win.getByRole('button', { name: 'Check words' }).click();
  await expect(win.getByLabel('Name of the plan')).toBeVisible();
  await shot('plan');
  await win.getByRole('button', { name: 'Create plan and begin' }).click();
  await expect.poll(async () => (await wish<{ copies: Copy[] }>(page, 'backups.copies', {})).copies[0]?.state, { timeout: 60_000 }).toBe('complete');
  await expect(win.getByText('There is no copy yet.').or(win.getByText('ran into a problem'))).toBeHidden({ timeout: 5_000 }).catch(async (e: unknown) => {
    throw new Error(`${bad.join('\n')}\n${JSON.stringify(await wish(page, 'backups.overview', {}))}`, { cause: e });
  });
  await shot('overview');
  await win.getByRole('tab', { name: 'Copies' }).click();
  await page.waitForTimeout(500);
  await shot('copies');
  // Every page of the window has to stand on answers of the real server.
  const pages = async (names: [string, string][]) => {
    for (const [at, text] of names) {
      await page.goto('about:blank');
      await page.goto(`${url}/#/backups?${at}`);
      await expect(page.locator('[data-window]').last().getByText(text).first(), at).toBeVisible();
      await page.waitForTimeout(400);
      await shot(at.replace(/\W.*/, '') + (at.length % 7));
    }
  };
  const { plans } = await wish<Overview>(page, 'backups.overview', {});
  await job(page, 'backups.test', { plan: plans[0]!.id });
  const c = (await wish<{ copies: Copy[] }>(page, 'backups.copies', {})).copies[0]!;
  await pages([['', 'Everything important'], [`plan=${plans[0]!.id}`, 'Restore tests'], [`copy=${c.id}`, 'What it contains'], ['tab=places', 'Other server'], [`file=${encodeURIComponent(`${home}/projects/shop/data.txt`)}`, 'data.txt']]);
  expect(bad).toEqual([]);
});
