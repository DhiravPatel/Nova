import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';
import { device } from './server.ts';

/**
 * People with real Linux accounts, on an installed package: what only the Privileged Helper can do.
 * It expects a server nobody has claimed and the accounts "robin" and "store"; the account "sam" is made and stays locked.
 */
const password = 'river candle orbit 77 maple';
const passwd = (name: string) => on(`getent passwd ${name} || true`).trim();
const code = async (p: Promise<unknown>) => p.then(() => 'done', (e: Error) => e.message.split(' ')[1]!);

test('people: an invitation makes a Linux account that sees one project, and leaving locks it', async ({ browser }) => {
  test.skip(!url || !ssh.length, 'needs an installed server');
  test.setTimeout(300_000);
  on('sudo pkill -KILL -u sam; sudo userdel -r sam 2>/dev/null; sudo rm -f /tmp/nvtest-sam; true');
  for (const p of ['ours', 'secret']) on(`sudo -u robin -H sh -c 'rm -rf ~/projects/${p} && mkdir -p ~/projects/${p} && cd ~/projects/${p} && echo "<h1>${p}</h1>" > index.html'`);
  const robin = await claimed(browser);
  const [ours, secret] = await Promise.all(['ours', 'secret'].map(async (p) => (await wish<{ projects: string[] }>(robin, 'projects.import', { source: 'folder', dir: `/home/robin/projects/${p}`, trusted: true })).projects[0]!));

  const { token } = await wish<{ token: string }>(robin, 'prm.invite.make', { name: 'Sam Example', role: 'Developer', scope: { kind: 'project', id: ours }, account: { how: 'new', name: 'sam' }, hours: 24 }, 'Sam Example');
  expect(passwd('sam')).toBe('');

  const theirs = await browser.newContext();
  const sam = await theirs.newPage();
  await device(theirs, sam);
  await sam.goto(`${url}/#/invite/${token}`);
  await sam.getByRole('button', { name: 'Accept invitation' }).click();
  await sam.getByLabel(/^Password for emergencies/).fill(password);
  await sam.getByLabel('Password again').fill(password);
  await sam.getByRole('button', { name: 'Create passkey and finish' }).click();
  const items = sam.getByRole('list', { name: 'Recovery codes' }).getByRole('listitem');
  await expect(items).toHaveCount(10);
  await sam.getByLabel('Type one of the new codes').fill((await items.first().textContent())!);
  await sam.getByRole('button', { name: 'Finish' }).click();
  await expect(sam.getByRole('button', { name: /Sam Example/ })).toBeVisible();

  await test.step('an ordinary account', () => {
    expect(passwd('sam')).toMatch(/^sam:x:\d{4,5}:\d+:Sam Example.*:\/home\/sam:\/bin\/bash$/);
    expect(on('id -nG sam').trim().split(' ')).not.toContain('sudo');
    expect(on('sudo passwd -S sam')).toMatch(/^sam L/);
  });

  await test.step('one project and the own home, nothing else', async () => {
    const { projects } = await wish<{ projects: { id: string }[] }>(sam, 'projects.list', {});
    expect(projects.map((p) => p.id)).toEqual([ours]);
    expect(await code(wish(sam, 'projects.get', { project: ours }))).toBe('done');
    expect(await code(wish(robin, 'projects.get', { project: secret }))).toBe('done');
    expect(await code(wish(sam, 'projects.get', { project: secret }))).toBe('NOT-FOUND');
    expect(await code(wish(sam, 'files.list', { path: '/home/sam' }))).toBe('done');
    expect(await code(wish(sam, 'files.list', { path: '/home/robin/projects/secret' }))).not.toBe('done');
    expect(await code(wish(sam, 'prm.people.list', {}))).toBe('NO-PERMISSION');
    await sam.goto('about:blank');
    await sam.goto(`${url}/#/terminal?folder=~`);
    const go = sam.getByRole('button', { name: 'Open shell' });
    if (await go.isVisible({ timeout: 3000 }).catch(() => false)) await go.click();
    await sam.waitForTimeout(1500);
    await sam.locator('[data-window] .xterm').first().click();
    await sam.keyboard.type('id -un > /tmp/nvtest-sam; sleep 3000\n');
    await expect.poll(() => on('cat /tmp/nvtest-sam 2>/dev/null || true')).toBe('sam\n');
  });

  const people = async () => wish<{ id: string; login: string }[]>(robin, 'prm.people.list', {});
  const id = (await people()).find((p) => p.login === 'sam')!.id;
  await test.step('a pause closes every way in, a return opens them', async () => {
    const out = await wish<{ ended: number; locked: boolean }>(robin, 'prm.person.suspend', { person: id, name: 'Sam Example', reason: 'holiday' }, 'Sam Example');
    expect(out).toMatchObject({ locked: true, ended: 1 });
    expect(on('sudo chage -l sam')).toMatch(/Account expires\s*: Jan 02, 1970/);
    expect(await code(wish(sam, 'projects.list', {}))).not.toBe('done');
    await wish(robin, 'prm.person.back', { person: id, name: 'Sam Example' }, 'Sam Example');
    expect(on('sudo chage -l sam')).toMatch(/Account expires\s*: never/);
  });

  await test.step('leaving locks the account and deletes nothing', async () => {
    on('sudo -u sam sh -c "echo mine > /home/sam/kept.txt"');
    const look = await wish<{ programs: { name: string }[] }>(robin, 'prm.leave.look', { person: id });
    expect(look.programs.map((p) => p.name)).toContain('sleep');
    const gone = await wish<{ stopped: number; left: unknown[] }>(robin, 'prm.person.remove', { person: id, name: 'Sam Example', programs: 'stop' }, 'Sam Example');
    expect(gone).toMatchObject({ stopped: 2, left: [] });
    expect(on('sudo chage -l sam')).toMatch(/Account expires\s*: Jan 02, 1970/);
    expect(on('sudo cat /home/sam/kept.txt')).toBe('mine\n');
    await expect.poll(() => on('ps -o args= -u sam || true'), { timeout: 20_000 }).not.toContain('sleep 3000');
    expect((await people()).map((p) => p.login)).not.toContain('sam');
  });

  await test.step('the only administrator account is never locked', () => {
    expect(on('sudo chage -l robin')).toMatch(/Account expires\s*: never/);
  });
});
