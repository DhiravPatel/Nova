import { expect, test } from '@playwright/test';
import { claimed, job, on, ssh, url, wish } from './real.ts';

/**
 * Storage on an installed package: STO-03, 05, 06 and 08.
 * It expects a server nobody has claimed, without swap space, and the account "robin".
 *
 * Adding a disk needs a second disk that is empty and may be lost. Only NOVA_SPARE_DISK, its name as in /dev (vdb), allows that part:
 * it writes a file system, an entry in /etc/fstab, and takes the entry away again. Everything else of the server is left alone.
 */
test.skip(!url || ssh.length === 0, 'needs NOVA_URL and NOVA_SSH');
test.setTimeout(900_000);

interface Block { name: string; kind: string; size: number; content: string; mounts: string[]; system?: boolean; mark: string; grow?: { more: number; steps: string[] } }
interface Devices { blocks: Block[]; kinds: string[]; swap: { own: number; total: number; most: number; rare: boolean }; places: Record<string, string>; advice: number }
interface Tidy { items: { id: string; kind: string; path: string; size: number; stays?: string }[]; possible: number; need: number; disk: { free: number } }
const spare = process.env['NOVA_SPARE_DISK'];
const M = 2 ** 20;

test('STO: cleans up, makes swap space, and adds a disk', async ({ browser }) => {
  const page = await claimed(browser);
  const devices = () => wish<Devices>(page, 'disks.devices', { again: true });

  // The disk of Linux is known as one and never offered.
  let d = await devices();
  const root = d.blocks.find((b) => b.mounts.includes('/'))!;
  expect(root.system).toBe(true);
  await expect(job(page, 'disks.add', { device: root.name, size: root.size, mark: root.mark, kind: 'ext4', place: '/srv/never' }, root.name)).rejects.toThrow('STO-SYSTEM-DISK');

  // STO-03: a cache goes, a project and an old file stay until somebody decides.
  on("sudo -u robin sh -c 'mkdir -p ~/.cache/nv ~/old && head -c 60M /dev/urandom > ~/.cache/nv/x && head -c 110M /dev/urandom > ~/old/tape && touch -a -m -d \"2 years ago\" ~/old/tape'");
  const begin = Date.now();
  const thorough = await wish<Tidy>(page, 'disks.cleanup.look', { mount: '/', level: 'thorough' });
  expect(Date.now() - begin).toBeLessThan(10_000);
  expect(thorough.items.find((i) => i.path.endsWith('/old/tape'))?.kind).toBe('forgotten');
  const look = await wish<Tidy>(page, 'disks.cleanup.look', { mount: '/', level: 'harmless' });
  const cache = look.items.find((i) => i.kind === 'cache' && i.path.endsWith('/.cache'))!;
  expect(look.items.some((i) => i.path.endsWith('/old/tape'))).toBe(false);
  const done = await job<{ freed: number; gained: number }>(page, 'disks.cleanup.run', { mount: '/', level: 'harmless', ids: [cache.id] }, '/');
  expect(done.freed).toBeGreaterThan(60 * 10 ** 6);
  expect(done.gained).toBeGreaterThan(50 * 10 ** 6);
  expect(on('sudo -u robin sh -c "ls ~/old; rm -r ~/old"').trim()).toBe('tape');

  // STO-08: within ten seconds, also after a restart, and back.
  const table = on('cat /etc/fstab');
  const time = Date.now();
  const made = await job<{ own: number; before: { size: number; rare: boolean } }>(page, 'disks.swap', { size: 256 * M, rare: true });
  expect(Date.now() - time).toBeLessThan(10_000);
  expect(made.own).toBe(256 * M);
  expect(on('cat /proc/swaps')).toContain('/var/lib/nova/swap-');
  expect(on('cat /proc/sys/vm/swappiness').trim()).toBe('10');
  expect(on('sudo findmnt --verify 2>&1 || true')).not.toMatch(/[1-9]\d* (parse )?errors/);
  on('sudo swapoff -a && sudo swapon -a'); // as the next start does it
  expect(on('cat /proc/swaps')).toContain('/var/lib/nova/swap-');
  await job(page, 'disks.swap', made.before);
  expect(on('cat /proc/swaps')).not.toContain('/var/lib/nova/swap-');
  expect(on('cat /etc/fstab')).toBe(table);

  if (spare) {
    d = await devices();
    const b = d.blocks.find((x) => x.name === spare)!;
    expect(b, 'the spare disk has to be empty').toMatchObject({ kind: 'disk', content: 'empty', mounts: [] });
    await expect(job(page, 'disks.add', { device: b.name, size: b.size, mark: 'another', kind: 'ext4', place: '/srv/spare' }, b.name)).rejects.toThrow('STO-CHANGED');
    const at = Date.now();
    await job(page, 'disks.add', { device: b.name, size: b.size, mark: b.mark, kind: d.kinds[0], place: '/srv/spare', use: 'projects' }, b.name);
    expect(Date.now() - at).toBeLessThan(60_000); // STO-05
    expect(on('grep /srv/spare /etc/fstab')).toMatch(/^UUID=\S+ \/srv\/spare \S+ \S*nofail/);
    expect(on('stat -c %U /srv/spare').trim()).toBe('robin'); // the page and the ordinary programs see it, not only the helper
    on('sudo -u robin sh -c "echo stays > /srv/spare/file"');
    on('sudo umount /srv/spare && sudo mount -a');
    expect(on('cat /srv/spare/file').trim()).toBe('stays');
    // The way back: the content stays, and a disk with files is never formatted.
    await wish(page, 'disks.unmount', { place: '/srv/spare' }, '/srv/spare');
    expect(on('cat /etc/fstab')).toBe(table);
    const full = (await devices()).blocks.find((x) => x.name === spare)!;
    await expect(job(page, 'disks.add', { device: full.name, size: full.size, mark: full.mark, kind: 'ext4', place: '/srv/spare' }, full.name)).rejects.toThrow('STO-05-E1');
    await job(page, 'disks.mount', { device: full.name, size: full.size, mark: full.mark, place: '/srv/spare' }, full.name);
    expect(on('cat /srv/spare/file').trim()).toBe('stays');
    await wish(page, 'disks.unmount', { place: '/srv/spare' }, '/srv/spare');
    on(`sudo wipefs -q -a /dev/${spare} && sudo rmdir /srv/spare`);
  } else {
    console.log('NOVA_SPARE_DISK is not set: adding a disk was not tried');
  }

  await page.goto(`${url}/#/disks`);
  for (const tab of ['Clean up', 'Swap space', 'Disks']) {
    await page.getByRole('tab', { name: tab, exact: true }).click();
    await expect(page.getByRole('tab', { name: tab, exact: true })).toHaveAttribute('aria-selected', 'true');
  }
});
