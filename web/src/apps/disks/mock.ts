import { defineMock, fault } from '@/mock';
import type { Area, Block, Disk, Gain, SizeMap, Spare, SwapState, Writer } from './types.ts';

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

  /* ---- disks, swap space and the guided clean-up ---- */
  const block = (b: Partial<Block> & { name: string }): Block => ({ kind: 'disk', size: 500 * G, media: 'ssd', content: 'empty', mounts: [], mark: `m-${b.name}`, ...b });
  let blocks: Block[] = [
    block({ name: 'vda', size: 120 * G, media: 'virtual', content: 'partitions', system: true }),
    block({ name: 'vda1', kind: 'part', parent: 'vda', size: 64 * G, media: 'virtual', content: 'ext4', mounts: ['/'], system: true, grow: { more: 56 * G, steps: ['partition', 'filesystem'] } }),
    block({ name: 'sdb', size: 4100 * G, media: 'hdd', content: 'partitions' }),
    block({ name: 'sdb1', kind: 'part', parent: 'sdb', size: 4000 * G, media: 'hdd', content: 'ext4', mounts: ['/srv/backup'], ours: true, grow: { more: 100 * G, steps: [], way: 'sdb2', wayKind: 'swap' } }),
    block({ name: 'sdc', model: 'Samsung 870', serial: 'S5Y1NX0R' }),
    block({ name: 'sdd', size: 1000 * G, content: 'xfs', label: 'photos' }),
    block({ name: 'sde', size: 200 * G, media: 'network', content: 'cluster', remote: true }),
  ];
  let swap: SwapState = { possible: true, own: 0, total: 0, used: 0, others: 0, memory: 2.07 * G, available: 0.9 * G, eager: 60, rare: false, free: 6.2 * G, media: 'virtual', most: 4 * 2 ** 30 };
  handle('disks.devices', () => ({
    blocks, kinds: ['ext4', 'xfs', 'btrfs'], swap, advice: 2 * 2 ** 30, week: swap.total ? { hours: 160, busy: 3, most: 0.4 * G } : { hours: 0, busy: 0, most: 0 },
    places: { '': '/srv/disk1', projects: '/srv/projects', databases: '/srv/databases', containers: '/srv/containers', copies: '/srv/copies' },
  }));
  /** A job that is over after a moment. */
  const soon = (kind: string, title: string, name: string, end: () => unknown, event?: string) => {
    const id = `${kind}-${Date.now()}`;
    const j = { id, kind, title, feature: 'STO-05', object: { kind: 'disk', id: name, name } };
    setTimeout(() => {
      job({ ...j, state: 'succeeded', result: end() });
      if (event) emit(event, j.object);
    }, 300);
    return job({ ...j, state: 'running' });
  };
  const judged = (device: string, mark: string) => {
    const b = blocks.find((x) => x.name === device);
    if (b?.mark !== mark) throw fault('STO-CHANGED', 'This disk is not in the state that was shown.', { next: 'Look at it again before you decide.' });
    return b;
  };
  for (const action of ['disks.add', 'disks.mount']) {
    handle(action, ({ device, mark, place, kind }, c) => {
      const b = judged(device, mark);
      c.confirm('Critical', device);
      c.fresh();
      if (place === '/srv/full') throw fault('STO-PLACE-FULL', 'This folder has content, which would be hidden by the disk.', { next: 'Choose a new folder, and move the content to the disk afterwards.' });
      return soon(action, `Prepare the disk ${device}`, device, () => {
        blocks = blocks.map((x) => (x === b ? { ...b, content: kind ?? b.content, mounts: [place], ours: true, mark: `${mark}+` } : x));
        list = [...list, disk({ id: device, device, mount: place, type: kind ?? b.content, kind: 'ssd', system: false, total: b.size, used: 0.1 * G, free: b.size - 0.1 * G, reserved: 0, percent: 0, warn: false, held: [], forecast: { days: 0, perDay: 0 } })];
        return { device, size: b.size, kind: kind ?? b.content, place };
      }, 'disk.added');
    });
  }
  handle('disks.unmount', ({ place }, c) => {
    c.confirm('Critical', place);
    c.fresh();
    blocks = blocks.map((x) => (x.mounts.includes(place) ? { ...x, mounts: [], ours: false, grow: undefined } : x));
    list = list.filter((d) => d.mount !== place);
    return { place };
  });
  handle('disks.grow', ({ device, mark, place, more }, c) => {
    const b = judged(device, mark);
    c.confirm('Critical', place);
    c.fresh();
    return soon('disks.grow', `Enlarge ${place}`, place, () => {
      const by = more ?? b.grow!.more;
      blocks = blocks.map((x) => (x === b ? { ...b, size: b.size + by, grow: undefined } : x));
      list = list.map((d) => (d.mount === place ? { ...d, total: d.total + by, free: d.free + by } : d));
      return { device, place, before: b.size, after: b.size + by };
    }, 'disk.grown');
  });
  handle('disks.swap', ({ size, rare }) => {
    if (size && (size < 2 ** 28 || size > 2 ** 33)) throw fault('INVALID', 'Choose 256 MB to 8 GB.', { status: 422 });
    return soon('disks.swap', 'Change the swap space', 'swap space', () => {
      const before = { size: swap.own, rare: swap.rare };
      swap = { ...swap, own: size, total: size, rare };
      return { ...swap, before };
    });
  });
  let spares: Spare[] = [
    { id: 'c1', kind: 'cache', path: '/home/robin/.cache', size: 0.8 * G, files: 20_400, level: 'harmless' },
    { id: 'c2', kind: 'packages', path: '/var/cache/apt/archives', size: 0.6 * G, files: 210, level: 'harmless', stays: 'packages' },
    { id: 'c3', kind: 'trash', path: '/home/robin/.local/share/nova/trash', size: 2.4 * G, files: 1210, level: 'sensible' },
    { id: 'c4', kind: 'projectLogs', path: '/home/robin/shop', size: 11.2 * G, files: 3, level: 'sensible', stays: 'project' },
    { id: 'c5', kind: 'forgotten', path: '/home/robin/old/holiday.mov', size: 3.1 * G, files: 1, level: 'thorough', owner: 'robin', changedAt: '2024-03-01T10:00:00Z', readAt: '2024-05-01T10:00:00Z' },
    { id: 'c6', kind: 'newLarge', path: '/home/robin/import.sql', size: 1.9 * G, files: 1, level: 'thorough', owner: 'robin', changedAt: new Date(Date.now() - 86_400_000).toISOString(), stays: 'new' },
  ];
  handle('disks.cleanup.look', ({ mount, level = 'harmless' }) => {
    const order = ['harmless', 'sensible', 'thorough'];
    if (!order.includes(level)) throw fault('INVALID', 'Choose harmless, sensible or thorough.', { status: 422 });
    const d = list.find((x) => x.mount === (mount ?? '/'))!;
    const items = d.mount === '/' ? spares.filter((x) => order.indexOf(x.level) <= order.indexOf(level)) : [];
    return { disk: d, items, possible: items.reduce((n, x) => n + (x.stays ? 0 : x.size), 0), need: Math.max(0, d.used - 0.8 * (d.used + d.free)), weekly: false };
  });
  handle('disks.cleanup.run', ({ mount, ids }, c) => {
    c.confirm('Destroy', mount);
    c.fresh();
    return soon('disks.cleanup', `Clean up ${mount}`, mount, () => {
      const gone = spares.filter((x) => ids.includes(x.id) && !x.stays);
      spares = spares.filter((x) => !gone.includes(x));
      const freed = gone.reduce((n, x) => n + x.size, 0);
      free(freed);
      return { freed, gained: freed, free: list[0]!.free, files: gone.length, left: 0 };
    }, 'disk.cleaned');
  });
});
