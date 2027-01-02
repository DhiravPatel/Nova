import { expect, test } from '@playwright/test';
import { claimed, on, ssh, url, wish } from './real.ts';

/**
 * TRM-04, 05, 08, 09, 13, 14 and 16 on an installed package. It expects a server nobody has claimed and the account "robin", which may use sudo
 * without a password (if not, TRM-09 only shows that sudo refuses). Another machine by SSH (TRM-10) is the server itself.
 */
test.skip(!url || ssh.length === 0, 'NOVA_URL and NOVA_SSH name the server');
test.setTimeout(600_000);

const robin = (cmd: string, input = '') => on(`sudo -u robin -H sh -c '${cmd.replaceAll("'", `'\\''`)}'`, input);
const code = (r: Promise<unknown>) => r.then(() => '', (e: Error) => e.message);
interface Info { id: string; program: string; state: string }

test('a shell is found again, searched, remembered, raised for a while and ended', async ({ browser }) => {
  const page = await claimed(browser);
  await page.goto(`${url}/#/terminal`);
  await page.getByRole('button', { name: 'Open shell' }).click();
  const box = page.getByRole('textbox', { name: /leave it/ }).first();
  const type = async (line: string) => { await box.focus(); await page.keyboard.type(`${line}\n`); };
  await type('echo nv-$((40+2)); false');
  const shells = async () => (await wish<{ shells: Info[] }>(page, 'terminal.list', {})).shells.filter((s) => s.state === 'running');
  await expect.poll(async () => (await shells()).length).toBe(1);
  const { id } = (await shells())[0]!;
  const text = async (i = id) => (await wish<{ lines: string[] }>(page, 'terminal.preview', { id: i })).lines.join('\n');

  // TRM-04: another browser window finds the same shell.
  await expect.poll(text).toContain('nv-42');
  await page.reload();
  await expect.poll(text).toContain('nv-42');

  // TRM-08: what was typed is found, a line with a secret is not.
  await type('export API_TOKEN=hunter2trial');
  await type('echo after');
  const past = async () => JSON.stringify(await wish(page, 'terminal.history', { scope: 'server' }));
  await expect.poll(past, { timeout: 20_000 }).toContain('echo after');
  expect(await past()).not.toContain('hunter2trial');
  expect(on('sudo sh -c "grep -rl hunter2trial /var/lib/nova 2>/dev/null || true"').trim()).toBe('');

  // TRM-05: saved as text, and a share covers secrets.
  await wish(page, 'terminal.save', { id, folder: '/home/robin', name: 'nv-out.txt' });
  expect(robin('cat ~/nv-out.txt; rm ~/nv-out.txt')).toContain('nv-42');
  const c = await wish<{ text: string; covered: number }>(page, 'terminal.cover', { text: 'ok\npassword=hunter2trial\n' });
  expect(c.covered).toBe(1);
  expect(c.text).not.toContain('hunter2trial');

  // TRM-13: a profile starts where it says and with what it says.
  const p = await wish<{ id: string }>(page, 'terminal.profile.save', { name: 'nv', folder: '/var/log', start: 'echo from-$((1+1))', env: [], look: {} });
  const o = await wish<Info>(page, 'terminal.open', { profile: p.id });
  await expect.poll(() => text(o.id)).toContain('from-2');
  await wish(page, 'terminal.end', { id: o.id, name: o.program }, o.program);

  // TRM-09: root in a unit of its own. "trap '' HUP" must not keep it alive.
  if (robin('sudo -n true 2>/dev/null && echo yes || true').trim() === 'yes') {
    expect(await code(wish(page, 'terminal.elevate', { minutes: 5, reason: 'trial' }, 'wrong'))).not.toBe('');
    const up = await wish<Info>(page, 'terminal.elevate', { minutes: 5, reason: 'trial', record: true }, 'root');
    const root = up.id;
    const unit = `nova-raised-${root}.service`;
    await expect.poll(() => on(`systemctl is-active ${unit} || true`).trim()).toBe('active');
    await page.goto(`${url}/#/terminal?shell=${root}`);
    const window = page.getByRole('region', { name: /^Terminal/ }).filter({ hasText: 'Elevated shell: root' }).last();
    await window.getByRole('textbox', { name: /leave it/ }).focus();
    await page.waitForTimeout(2000); // root's prompt
    await page.keyboard.type("trap '' HUP TERM; id -u > /root/nv-id; sleep 8765\n");
    await expect.poll(() => on('sudo sh -c "cat /root/nv-id 2>/dev/null || true"').trim()).toBe('0');
    await wish(page, 'terminal.end', { id: root, name: 'root', how: 'now' }, 'root').catch(async () => {
      const i = (await shells()).find((s) => s.id === root)!;
      await wish(page, 'terminal.end', { id: root, name: i.program, how: 'now' }, i.program);
    });
    await expect.poll(() => on(`systemctl is-active ${unit} || true; pgrep -fx "sleep 8765" || true`).trim(), { timeout: 30_000 }).toBe('inactive');
    on('sudo rm -f /root/nv-id');
    expect(JSON.stringify(await wish(page, 'terminal.recordings', {}))).toContain(root);
  } else {
    // NOVA adds no way to root that the account does not have.
    // Without a password sudo does not say whether the account has the right ("a password is required" in both cases), so NOVA
    // cannot refuse early: sudo asks in the shell and refuses there. What counts is that nothing of root starts.
    const up = await wish<Info>(page, 'terminal.elevate', { minutes: 5, reason: 'trial' }, 'root');
    await page.goto(`${url}/#/terminal?shell=${up.id}`);
    const window = page.getByRole('region', { name: /^Terminal/ }).filter({ hasText: 'Elevated shell: root' }).last();
    await expect.poll(() => text(up.id)).toContain('password for robin');
    await window.getByRole('textbox', { name: /leave it/ }).focus();
    for (let i = 1; i <= 3; i++) {
      await page.keyboard.type('wrong-nv\n');
      await expect.poll(async () => (await text(up.id)).match(/try again|incorrect password/g)?.length ?? 0, { timeout: 20_000 }).toBe(i);
    }
    expect(on(`systemctl is-active nova-raised-${up.id}.service || true`).trim()).toBe('inactive');
    await expect.poll(async () => (await shells()).some((s) => s.id === up.id), { timeout: 20_000 }).toBe(false);
    console.log('robin may not use sudo without a password: sudo refused, a shell of root was not tried');
  }

  // TRM-16: nothing is left.
  for (const s of await shells()) await wish(page, 'terminal.end', { id: s.id, name: s.program, how: 'now' }, s.program);
  expect(await shells()).toEqual([]);
});
