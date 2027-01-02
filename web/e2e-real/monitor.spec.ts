import { expect, test } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Checks, project use and explanations on an installed package (MON-04 to 09, 13, 14).
 * It expects a server nobody has claimed and the account "robin". No address outside is asked.
 */
interface Result { ok: boolean; reason?: string; status?: number }
const check = { id: '', name: 'Trial', kind: 'web', port: 0, expect: '', everySeconds: 30, project: '', inner: false, paused: false, from: 'here' };
const coreKb = () => Number(on("ps -o rss= -p $(systemctl show -p MainPID --value nova-core) | tr -d ' '"));

test.skip(!url || ssh.length === 0, 'needs NOVA_URL and NOVA_SSH');
test.setTimeout(600_000);

test('MON: the real server explains itself and checks addresses', async ({ browser }) => {
  const page = await claimed(browser);
  on("sudo systemd-run --unit nv-trial-web --uid robin --working-directory /tmp python3 -m http.server 18999 --bind 127.0.0.1");
  try {
    // Without "inner" nothing inside is told, whether a door answers or not.
    for (const target of ['http://127.0.0.1:18999/', 'http://127.0.0.1:18998/']) {
      expect(await wish<Result>(page, 'mon.check.try', { ...check, target })).toMatchObject({ ok: false, reason: 'inside' });
    }
    await expect(wish<Result>(page, 'mon.check.try', { ...check, target: 'http://169.254.169.254/', inner: true }).then((r) => r.ok)).resolves.toBe(false);
    expect(await wish<Result>(page, 'mon.check.try', { ...check, target: 'http://127.0.0.1:18999/', inner: true })).toMatchObject({ ok: true, status: 200 });

    const saved = await wish<{ id: string }>(page, 'mon.check.save', { ...check, target: 'http://127.0.0.1:18999/', inner: true });
    const state = async () => (await wish<{ state: string }>(page, 'mon.check.get', { id: saved.id, days: 1 })).state;
    await expect.poll(state, { timeout: 60_000 }).toBe('up');
    on('sudo systemctl stop nv-trial-web');
    await expect.poll(state, { timeout: 90_000 }).toBe('down');
    await wish(page, 'mon.check.remove', { id: saved.id });

    const memory = await wish<Record<string, unknown>>(page, 'mon.memory', {});
    expect(Object.keys(memory).length).toBeGreaterThan(2);
    await wish(page, 'mon.use', { period: 'day', shared: '' });
    // MON-08: the folder of a project is counted with its account.
    const dir = on('sudo -iu robin sh -c \'mkdir -p "$HOME/projects/nv-space" && head -c 5000000 /dev/urandom > "$HOME/projects/nv-space/data" && printf %s "$HOME/projects/nv-space"\'').trim();
    const id = (await wish<{ projects: string[] }>(page, 'projects.import', { source: 'folder', dir, trusted: true })).projects[0]!;
    await job(page, 'mon.space.count', {});
    const { list } = await wish<{ list: { id?: string; disk?: number }[] }>(page, 'mon.use', { period: 'day', shared: '' });
    expect(Math.abs((list.find((u) => u.id === id)?.disk ?? 0) - 5_000_000)).toBeLessThan(300_000);
    on('sudo -iu robin sh -c \'rm -rf "$HOME/projects/nv-space"\'');
    await wish(page, 'mon.cloud', {});
    await wish(page, 'mon.changes', { around: '', hours: 1, show: [], all: true, project: '' });
    console.log(`core uses ${(coreKb() / 1024).toFixed(1)} MB with the monitor`);

    await page.goto(`${url}/#/monitor`);
    for (const tab of ['Memory', 'Disk speed', 'Network', 'By project', 'Address checks', 'What changed']) {
      await page.getByRole('tab', { name: tab }).click();
      await expect(page.getByRole('tab', { name: tab })).toHaveAttribute('aria-selected', 'true');
    }
    // How many connections end with a program is known for the own account (MON-04).
    await page.goto(`${url}/#/monitor`);
    await page.getByRole('tab', { name: 'Programs' }).click();
    await expect(page.getByRole('radio', { name: 'List' })).toBeVisible();
  } finally {
    on('sudo systemctl stop nv-trial-web 2>/dev/null; sudo systemctl reset-failed nv-trial-web 2>/dev/null; true');
  }
});
