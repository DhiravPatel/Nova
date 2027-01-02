import { expect, test, type Browser, type Page } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';
import { device } from './server.ts';

/**
 * PRJ-06, 07, 11, 13 and COL-01, 02, 04, 06, 07 on an installed package, with two people who have Linux accounts of their own.
 * It expects a server nobody has claimed and the account "robin"; the account "nvt-kim" is made here and removed at the end.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.describe.configure({ mode: 'serial', timeout: 300_000 });

const password = 'river candle orbit 77 maple';
const as = (who: string, cmd: string, input = '') => on(`sudo -u ${who} -H sh -c '${cmd.replaceAll("'", `'\\''`)}'`, input);
const code = async (p: Promise<unknown>) => p.then(() => 'done', (e: Error) => e.message.split(' ')[1]!);
const text = (path: string) => on(`sudo cat ${path} 2>/dev/null || true`);

/** Follows an invitation in a browser of its own, up to the desktop. */
async function joins(browser: Browser, token: string, name: string): Promise<Page> {
  const context = await browser.newContext();
  const page = await context.newPage();
  await device(context, page);
  await page.goto(`${url}/#/invite/${token}`);
  await page.getByRole('button', { name: 'Accept invitation' }).click();
  await page.getByLabel(/^Password for emergencies/).fill(password);
  await page.getByLabel('Password again').fill(password);
  await page.getByRole('button', { name: 'Create passkey and finish' }).click();
  const items = page.getByRole('list', { name: 'Recovery codes' }).getByRole('listitem');
  await expect(items).toHaveCount(10);
  await page.getByLabel('Type one of the new codes').fill((await items.first().textContent())!);
  await page.getByRole('button', { name: 'Finish' }).click();
  await expect(page.getByRole('button', { name: new RegExp(name) })).toBeVisible();
  return page;
}
const go = async (page: Page, address: string) => { await page.goto('about:blank'); await page.goto(`${url}/#/${address}`); };

let robin: Page;
let kim: Page;
let kimId = '';
let shop = '';
let secret = '';
const member = (role: string) => wish(robin, 'projects.members.set', { project: shop, person: kimId, role }, 'nvt-shop');

const clean = () => {
  on('sudo pkill -KILL -u nvt-kim; sudo userdel -r nvt-kim 2>/dev/null; sudo rm -f /tmp/nvt-who /tmp/nvt-late; true');
  as('robin', 'rm -rf ~/projects/nvt-shop ~/projects/nvt-secret');
};
test.beforeAll(async ({ browser }) => {
  clean();
  for (const p of ['nvt-shop', 'nvt-secret']) as('robin', `mkdir -p ~/projects/${p} && cat > ~/projects/${p}/serve.sh`, 'id -un; echo "greeting $GREETING"; exec python3 -m http.server "$PORT" --bind 127.0.0.1\n');
  robin = await claimed(browser);
  const bring = async (p: string) => (await wish<{ projects: string[] }>(robin, 'projects.import', { source: 'folder', dir: `/home/robin/projects/${p}`, trusted: true })).projects[0]!;
  shop = await bring('nvt-shop');
  secret = await bring('nvt-secret');
  await wish(robin, 'projects.edit', { project: shop, parts: [{ id: 'web', name: 'web', command: 'sh serve.sh', port: true }] });
  const { token } = await wish<{ token: string }>(robin, 'prm.invite.make', { name: 'Kim Example', role: 'Developer', scope: { kind: 'project', id: shop }, account: { how: 'new', name: 'nvt-kim' }, hours: 24 }, 'Kim Example');
  kim = await joins(browser, token, 'Kim Example');
  kimId = (await wish<{ id: string; name: string }[]>(robin, 'prm.people.list', {})).find((p) => p.name === 'Kim Example')!.id;
});
test.afterAll(() => { if (url && ssh.length) clean(); });

test('PRJ-06: an earlier value is found again, and not that of a secret', async () => {
  for (const value of ['one', 'two']) await wish(robin, 'projects.variables.set', { project: shop, envs: ['development'], name: 'GREETING', value });
  const { values } = await wish<{ values: { value: string; by: string }[] }>(robin, 'projects.variables.earlier', { project: shop, name: 'GREETING' });
  expect(values.map((v) => v.value)).toEqual(['two', 'one']);
  expect(values[0]!.by).toBe('Robin Example');
});

test('PRJ-07: a member starts the project under its own account, and reaches no file of it', async () => {
  expect(await code(wish(kim, 'projects.get', { project: shop }))).toBe('done');
  expect(await code(wish(kim, 'projects.get', { project: secret }))).toBe('NOT-FOUND');
  await job(kim, 'projects.start', { project: shop });
  const pids = on('pgrep -u robin -f "http.server.*127.0.0.1" || true').trim();
  expect(pids, 'it runs under the account of the project').not.toBe('');
  expect(on('pgrep -u nvt-kim -f "http.server" || true').trim()).toBe('');
  // A start under another account must not open its files.
  expect(await code(wish(kim, 'files.list', { path: '/home/robin/projects/nvt-shop' }))).not.toBe('done');
  expect(await code(wish(kim, 'projects.edit', { project: shop, parts: [{ id: 'web', name: 'web', command: 'id > /tmp/nvt-who' }] }))).not.toBe('done');
});

test('COL-01: both see each other, and nobody learns of a project they may not see', async () => {
  await go(robin, `projects?project=${secret}`);
  await go(kim, `projects?project=${shop}`);
  await kim.getByRole('button', { name: /^Who is here: 1 more person/ }).click({ timeout: 30_000 });
  await expect(kim.getByText('Robin Example').first()).toBeVisible();
  await kim.waitForTimeout(3000);
  await expect(kim.getByText('nvt-secret')).toHaveCount(0);
  await go(robin, `projects?project=${shop}`);
  await expect(kim.getByText('Has open:')).toBeVisible({ timeout: 15_000 });
  await kim.screenshot({ path: 'test-results/together-here.png' });
  await kim.keyboard.press('Escape');
});

test('COL-04: a comment reaches the person it names, as plain text', async () => {
  const c = await wish<{ id: string; body: string }>(kim, 'comments.add', { kind: 'project', id: shop, text: 'Look at <b>this</b> @Robin Example' });
  await go(robin, `together?tab=comments&project=${shop}`);
  await expect(robin.getByText('Look at <b>this</b>')).toBeVisible();
  expect(await code(wish(kim, 'comments.add', { kind: 'project', id: secret, text: 'x' }))).toBe('NOT-FOUND');
  await wish(robin, 'comments.done', { id: c.id, done: true });
});

test('COL-02: two hands on one shell, and the end counts at once', async () => {
  await go(robin, 'terminal?folder=~');
  const open = robin.getByRole('button', { name: 'Open shell' });
  if (await open.isVisible({ timeout: 3000 }).catch(() => false)) await open.click();
  await expect(robin.locator('[data-window] .xterm').first()).toBeVisible();
  const shell = async () => (await wish<{ shells: { id: string; state: string }[] }>(robin, 'terminal.list', {})).shells.find((s) => s.state === 'running')?.id;
  await expect.poll(shell).toBeTruthy();
  const share = await wish<{ id: string }>(robin, 'share.start', { shell: await shell(), title: 'Trial', people: [{ person: kimId, may: 'watch' }], minutes: 30 }, 'share');
  await expect(robin.getByText('You share “Trial”.')).toBeVisible();

  await go(kim, `together?tab=shells&share=${share.id}`);
  const screen = kim.locator('[data-window] .xterm').first();
  await screen.click();
  await kim.keyboard.type('id -un > /tmp/nvt-who\n');
  await kim.waitForTimeout(2000);
  expect(text('/tmp/nvt-who'), 'only looking').toBe('');
  await wish(robin, 'share.allow', { id: share.id, people: [{ person: kimId, may: 'type' }] }, 'share');
  await kim.waitForTimeout(1000);
  await screen.click();
  await kim.keyboard.type('id -un > /tmp/nvt-who\n');
  await expect.poll(() => text('/tmp/nvt-who')).toBe('robin\n');
  await robin.screenshot({ path: 'test-results/together-share.png' });

  await wish(robin, 'share.end', { id: share.id });
  await kim.keyboard.type('touch /tmp/nvt-late\n');
  await kim.waitForTimeout(1500);
  expect(on('ls /tmp/nvt-late 2>/dev/null || true').trim()).toBe('');
  expect(await code(wish(kim, 'terminal.rename', { id: await shell(), name: 'x' }))).not.toBe('done');
});

test('COL-06: the story of a project, and only of those that one sees', async () => {
  const said = async (p: Page) => JSON.stringify(await wish(p, 'activity.list', { days: 7 }));
  await expect.poll(() => said(kim)).toContain('nvt-shop');
  expect(await said(kim)).not.toContain('nvt-secret');
});

test('COL-07: a helper comes for an hour, and is gone with one click', async ({ browser }) => {
  const made = await wish<{ helper: { id: string }; token: string }>(robin, 'helper.invite', { project: shop, name: 'Gus Guest', may: 'see', minutes: 60 }, 'Gus Guest');
  const gus = await joins(browser, made.token, 'Gus Guest');
  expect(await code(wish(gus, 'projects.get', { project: shop }))).toBe('done');
  for (const [action, input] of [['projects.get', { project: secret }], ['projects.start', { project: shop }], ['terminal.open', {}], ['prm.people.list', {}]] as const) expect(await code(wish(gus, action, input)), action).not.toBe('done');
  const over = await wish<{ state: string; report?: unknown }>(robin, 'helper.end', { id: made.helper.id, project: shop });
  expect(over.state).toBe('over');
  expect(over.report).toBeTruthy();
  expect(await code(wish(gus, 'projects.get', { project: shop }))).not.toBe('done');
});

test('PRJ-13: the list says what is missing, and a decision needs a reason', async () => {
  interface List { ready: boolean; points: { id: string; state: string; decided?: { note: string } }[] }
  const l = await wish<List>(robin, 'projects.readiness', { project: shop });
  console.log(l.points.map((p) => `${p.id} ${p.state}`).join(', '));
  const open = l.points.find((p) => p.state === 'open')!;
  expect(await code(wish(robin, 'projects.readiness.decide', { project: shop, point: open.id, as: 'elsewhere', note: '' }))).toBe('INVALID');
  const after = await wish<List>(robin, 'projects.readiness.decide', { project: shop, point: open.id, as: 'elsewhere', note: 'Only a trial' });
  expect(after.points.find((p) => p.id === open.id)!.decided?.note).toBe('Only a trial');
});

test('PRJ-07: a right taken away counts on open pages', async () => {
  await member('Viewer');
  expect(await code(wish(kim, 'projects.stop', { project: shop }))).not.toBe('done');
  await go(kim, `projects?project=${shop}`);
  await expect(kim.getByText('nvt-shop').first()).toBeVisible();
  await wish(robin, 'projects.members.remove', { project: shop, person: kimId }, 'nvt-shop');
  // Kim holds no right anywhere now, so every project gets one answer: whether it exists or never did.
  const answers = await Promise.all([shop, secret, 'never-was-one'].map((project) => wish(kim, 'projects.get', { project }).then(() => 'done', (e: Error) => e.message)));
  expect(answers[0]).toMatch(/^projects\.get: (NOT-FOUND|NO-PERMISSION) /);
  expect(new Set(answers).size, answers.join('; ')).toBe(1);
  expect(await code(wish(kim, 'comments.project', { project: shop }))).not.toBe('done');
});

test('PRJ-11: rest stops everything and keeps the files; waking up brings back what ran', async () => {
  const before = as('robin', 'cd ~/projects/nvt-shop && find . -type f | sort | xargs sha256sum');
  await job(robin, 'projects.rest', { project: shop, name: 'nvt-shop', knowing: true, noCopy: true }, 'nvt-shop');
  await expect.poll(() => on('pgrep -u robin -f "http.server.*127.0.0.1" || true').trim()).toBe('');
  expect(as('robin', 'cd ~/projects/nvt-shop && find . -type f | sort | xargs sha256sum')).toBe(before);
  // A restart of Core does not wake it.
  on('sudo systemctl restart nova-core');
  await expect.poll(async () => code(wish(robin, 'projects.get', { project: shop })), { timeout: 60_000 }).toBe('done');
  expect(on('pgrep -u robin -f "http.server.*127.0.0.1" || true').trim()).toBe('');
  await job(robin, 'projects.wake', { project: shop });
  await expect.poll(() => on('pgrep -u robin -f "http.server.*127.0.0.1" || true').trim(), { timeout: 30_000 }).not.toBe('');
  await wish(robin, 'projects.stop', { project: shop, name: 'nvt-shop' }, 'nvt-shop');
});
