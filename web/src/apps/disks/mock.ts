import { defineMock, fault } from '@/mock';
import type { Area, Disk, Gain, SizeMap, Writer } from './types.ts';

const G = 1e9;
export default defineMock(({ handle, emit, job }) => {
  const disk = (d: Partial<Disk>): Disk => ({
    id: '253:1', device: 'vda1', mount: '/', type: 'ext4', kind: 'virtual', system: true, readOnly: false, total: 64 * G, used: 54.6 * G, free: 6.2 * G, reserved: 3.2 * G, files: 4_000_000, filesFree: 3_100_000,
    health: { state: 'good', errors: 0 }, percent: 89.8, forecast: { days: 29, perDay: 410e6, fullAt: new Date(Date.now() + 15 * 86_400_000).toISOString().slice(0, 10), inDays: 15 }, warn: true, held: [{ program: 'java', pid: 812, size: 3.1 * G }], ...d,
  });
  let list = [
    disk({}),
    disk({ id: '8:16', device: 'sdb1', label: 'backup', mount: '/srv/backup', kind: 'hdd', model: 'WDC WD40EFRX', system: false, total: 4000 * G, used: 900 * G, free: 2900 * G, reserved: 200 * G, percent: 23.7, warn: false, held: [], health: { state: 'errors', errors: 2 }, forecast: { days: 29, perDay: 40e6 } }),
    disk({ id: '0:44', device: 'nas:/media', mount: '/mnt/media', type: 'nfs4', kind: 'network', system: false, percent: 0, silent: true, warn: false, held: [] }),
  ];
  let reserve = { possible: true, size: 200e6, want: 200e6 };
  let gains: Gain[] = [
    { id: 'g1', kind: 'bigLog', path: '/home/robin/shop/app.log', size: 11.2 * G, files: 1, keeps: 1e6 },
    { id: 'g2', kind: 'trash', path: '/home/robin/.local/share/nova/trash', size: 2.4 * G, files: 1210 },
    { id: 'g3', kind: 'cache', path: '/home/robin/.cache', size: 0.8 * G, files: 20_400 },
  ];
  let writers: Writer[] = [{ pid: 4711, start: 99, name: 'import', perSecond: 80e6, held: false }];
  /** For looking at the rescue: a file system that is full. */
  handle('mock.disks.fill', () => {
    list = list.map((d, i) => (i ? d : { ...d, used: 60.6 * G, free: 0.2 * G, percent: 99.7, emergency: true }));
    emit('disk.emergency', { kind: 'disk', id: '253:1', name: '/' });
  });
  handle('disks.list', ({ days = 30 }) => {
    if (days < 7 || days > 90) throw fault('INVALID', 'Choose 7 to 90 days.', { status: 422 });
    return { disks: list, unmounted: [{ device: 'sdc', size: 500 * G, kind: 'ssd', model: 'Samsung 870' }], reserve, warnAt: 80, warnDays: 14 };
  });

  const a = (name: string, size: number, more: Partial<Area> = {}): Area => ({ name, kind: more.inside ? 'folder' : 'file', size: size * G, files: Math.ceil(size * 900), newestAt: new Date(Date.now() - size * 9e6).toISOString(), growth: size * 3e7, ...more });
  const tree = a('/', 51.5, { inside: [
    a('var', 28.4, { inside: [
      a('lib', 17.1, { inside: [a('docker', 14.2, { label: 'containers', inside: [a('overlay2', 12.1, { inside: [] }), a('volumes', 2.1, { inside: [] })] }), a('postgresql', 2.9, { label: 'databases', inside: [] })] }),
      a('log', 9.8, { label: 'logs', growth: 6.2 * G, inside: [a('shop.log', 9.1), a('syslog.1', 0.6)] }), a('cache', 1.5, { label: 'caches', inside: [] })] }),
    a('home', 15.3, { inside: [a('robin', 15.3, { inside: [a('shop', 13, { inside: [a('app.log', 11.2, { label: 'logs' }), a('node_modules', 1.6, { label: 'dependencies', inside: [] })] }), a('dump-2026-12.sql.gz', 2.3)] })] }),
    a('usr', 6.1, { label: 'packages', inside: [] }),
    a('opt', 1.2, { inside: [] }),
    a('', 0.5, { kind: 'rest', files: 18_230 }),
  ] });
  let map: SizeMap | null = null;
  handle('disks.map', ({ path }) => (map?.path === path ? map : { state: 'none' }));
  handle('disks.map.start', ({ path }) => {
    const id = `map-${Date.now()}`;
    const part = { path, tree, files: 812_000, folders: 61_000, unread: 0, unreadPaths: [], otherDisks: ['/srv/backup'], used: 54.6 * G, crowded: [] };
    map = { ...part, state: 'running', job: id, done: false };
    setTimeout(() => {
      map = { ...part, state: 'done', at: new Date().toISOString(), since: new Date(Date.now() - 7 * 86_400_000).toISOString(), done: true, unread: 2, unreadPaths: ['/root', '/var/lib/private'], crowded: [{ path: '/var/lib/php/sessions', files: 312_000 }] };
      job({ id, state: 'succeeded' });
    }, 400);
    return job({ id, kind: 'disks.map', title: 'Count “/”', feature: 'STO-02', object: { kind: 'folder', id: path, name: path }, total: 54.6 * G, done: 20 * G, unit: 'bytes', step: '/var/lib' });
  });

  handle('disks.rescue', () => ({ disk: list[0], open: !!list[0]!.emergency, reserve, reserveHere: true, gains, writers }));
  const free = (n: number) => { list = list.map((d, i) => (i ? d : { ...d, used: d.used - n, free: d.free + n, percent: Math.round((1000 * (d.used - n)) / (d.used + d.free)) / 10 })); };
  handle('disks.reserve.release', () => {
    free(reserve.size);
    reserve = { ...reserve, size: 0 };
    return reserve;
  });
  handle('disks.clean', ({ mount, ids }, c) => {
    c.confirm('Critical', mount);
    c.fresh();
    const done = gains.filter((g) => ids.includes(g.id));
    gains = gains.filter((g) => !done.includes(g));
    const freed = done.reduce((n, g) => n + g.size, 0);
    free(freed);
    return { freed, files: done.length, left: 0, done };
  });
  handle('disks.hold', ({ pid, name, hold }, c) => {
    c.confirm('Disrupt', name);
    writers = writers.map((w) => (w.pid === pid ? { ...w, held: hold, perSecond: hold ? 0 : 80e6 } : w));
  });
});
