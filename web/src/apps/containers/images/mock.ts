import { fault, type MockApi } from '@/mock';
import type { Net, Tested } from '../networks/types.ts';
import type { Entry, Volume } from '../volumes/types.ts';
import type { Follow, Image, Newer, Registry, SignIn, Update } from './types.ts';

const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString();
const id = (n: number) => String(n).padStart(2, '0').repeat(32);
const user = (n: number, name: string, running = true) => ({ engine: 'docker', id: id(n), name, running });

/** Images, updates, registries, volumes, networks and cleanup of the invented server. */
export function things({ handle, emit, job }: MockApi) {
  let n = 0;
  const work = (kind: string, title: string, end: () => unknown, o: { result?: unknown } = {}) => {
    const j = { id: `img${++n}`, kind, title, canStop: true };
    const first = job({ ...j, state: 'running', step: title });
    setTimeout(() => {
      try {
        job({ ...j, state: 'succeeded', result: end() });
      } catch (e) {
        const { code, message, next, data } = e as ReturnType<typeof fault>;
        job({ ...j, state: 'failed', result: o.result, error: { code, message, next, data, status: 422 } });
      }
    }, 30);
    return first;
  };

  // ---- Images ----
  let images: Image[] = [
    { id: `sha256:${id(51)}`, names: ['ghcr.io/example/shop-web:2.4', 'shop-web:stable'], digests: ['ghcr.io/example/shop-web@sha256:aa'], size: 180e6, shared: 80e6, createdAt: ago(9000), users: [user(1, 'shop-web')] },
    { id: `sha256:${id(52)}`, names: ['postgres:17'], digests: ['postgres@sha256:bb'], size: 430e6, shared: 80e6, createdAt: ago(40000), users: [user(3, 'shop-db')] },
    { id: `sha256:${id(53)}`, names: ['redis:7'], digests: [], size: 120e6, shared: 0, createdAt: ago(90000), users: [] },
    { id: `sha256:${id(54)}`, names: [], digests: [], size: 300e6, shared: -1, createdAt: ago(5000), users: [], release: { app: 'a1', env: 'production', release: 'r1' } },
  ];
  handle('images.list', () => ({ images, total: 950e6, store: 1.2e9, storeFree: 1e9, free: 40e9, whole: true }));
  handle('images.look', (i) => {
    if (i.image.startsWith('gone')) throw fault('CTR-PULL-ABSENT', 'The registry has no image of this name and version.', { status: 404, next: 'Check the name and the version.' });
    const fits = !i.image.startsWith('intel');
    return { name: `docker.io/library/${i.image}`, digest: 'sha256:cc', platforms: fits ? ['linux/amd64', 'linux/arm64'] : ['linux/amd64'], server: 'linux/arm64', fits, official: !i.image.includes('/'), ...(i.image.startsWith('ngnix') && { alike: 'nginx', official: false }) };
  });
  handle('images.pull', (i) => {
    if (i.image.startsWith('ngnix') && !i.sure) throw fault('CTR-IMAGE-ALIKE', 'This name is one letter away from “nginx”.', { data: { alike: 'nginx' } });
    return work('images.pull', `Fetch ${i.image}`, () => {
      const x: Image = { id: `sha256:${id(60 + n)}`, names: [i.image], digests: [], size: 50e6, shared: 0, createdAt: ago(100), users: [] };
      images = [...images, x];
      emit('image.pulled', { kind: 'image', id: x.id, name: i.image });
      return { id: x.id, name: i.image, digest: `${i.image}@sha256:cc`, size: 50e6 };
    });
  });
  handle('images.layers', () => ({ layers: [{ command: 'CMD ["node","server.js"]', size: 0 }, { command: 'COPY . /app', size: 12e6 }, { command: 'FROM debian', size: 80e6 }], arch: 'arm64', user: 'node' }));
  handle('images.name', (i) => {
    images = images.map((x) => (x.id === i.id ? { ...x, names: i.add ? [...x.names, i.add] : x.names.filter((y) => y !== i.remove) } : x));
    return {};
  });
  handle('images.push', (i) => work('images.push', `Send ${i.to}`, () => ({ id: i.id, name: i.to, digest: `${i.to}@sha256:dd`, size: 0 })));
  handle('images.remove', (i, c) => {
    c.confirm('Disrupt', i.name);
    images = images.filter((x) => x.id !== i.id);
    emit('image.removed', { kind: 'image', id: i.id, name: i.name });
    return { freed: 120e6 };
  });
  handle('images.build.look', () => ({ repository: true, branch: 'main', commit: 'abcdef0123', unsent: true, files: [{ dir: '', file: 'Dockerfile' }], secrets: ['NPM_TOKEN'] }));
  handle('images.build', (i) => {
    const line = (step: string, text: string, bad?: boolean) => ({ step, at: ago(0), text, ...(bad && { bad }) });
    const good = { id: '1', title: 'FROM node:22', ms: 900, code: 0, lines: [] };
    const built = (bad: boolean) => ({ id: bad ? undefined : 'sha256:ee', name: i.name, commit: 'abcdef0123', size: 90e6, peakMB: 512, steps: [good, { id: '2', title: 'RUN npm test', ms: 4000, code: bad ? 1 : 0, lines: [line('2', bad ? '1 test failed' : 'all tests passed', bad)] }] });
    const bad = i.name.includes('broken');
    return work('images.build', `Build ${i.name}`, () => {
      if (i.name.includes('leak') && !i.anyway) throw fault('CTR-13-E3', 'The file “.env” would be copied into the image.', { next: 'Leave it out with a .dockerignore file.', data: { files: ['.env'] } });
      if (bad) throw fault('CTR-13-E1', 'Step 2 of 2 failed.', { next: 'Read its last lines.' });
      return built(false);
    }, { result: bad ? built(true) : undefined });
  });

  // ---- Newer images ----
  const follow: Follow = { follow: 'fixes', how: 'tell', from: 3, to: 5 };
  let newer: Newer[] = [
    { engine: 'docker', name: 'mailer', container: id(5), image: 'mailer:1.2.0', have: 'sha256:1', target: 'mailer:1.2.4', digest: 'sha256:2', kind: 'fixes', large: 'mailer:2.0.0', checked: true, follow, at: ago(600) },
    { engine: 'docker', name: 'shop-web', container: id(1), image: 'ghcr.io/example/shop-web:2.4', have: 'sha256:1', stack: 'shop', checked: true, follow, fault: 'CTR-PULL-DENIED', at: ago(600) },
    { engine: 'docker', name: 'worker', container: id(7), image: 'worker:1', have: 'sha256:1', checked: false, follow, at: ago(600) },
  ];
  let updates: Update[] = [{ id: 'u1', engine: 'docker', name: 'worker', container: id(7), before: `worker:0.9@sha256:${id(9)}`, after: 'worker:1', result: 'updated', copies: { worker_data: 'worker_data-nova-1' }, at: ago(3000), by: 'Robin Example', back: true }];
  handle('images.newer', () => ({ containers: newer, next: ago(-100) }));
  handle('images.newer.check', () => ({ containers: newer }));
  handle('images.updates', () => ({ updates }));
  handle('images.follow', (i) => {
    const f: Follow = { follow: i.follow, how: i.how, from: i.from, to: i.to };
    if (f.how === 'window' && !newer.find((x) => x.container === i.id)!.checked) throw fault('CTR-UPDATE-CHECK', 'Updates without anybody present need a health check.', { next: 'Give the container a health check first.' });
    newer = newer.map((x) => (x.container === i.id ? { ...x, follow: f } : x));
    return f;
  });
  handle('images.update', (i, c) => {
    if (/:2\./.test(i.to ?? '') && !i.large) throw fault('CTR-UPDATE-LARGE', 'This is a new main version of “mailer”.', { next: 'Read what its makers changed, and confirm that you want it.' });
    c.confirm('Disrupt', i.targets.length === 1 ? i.targets[0].name : `${i.targets.length} containers`);
    return work('images.update', 'Update', () => {
      const l = (i.targets as { id: string; name: string }[]).map((x) => ({ name: x.name, before: newer.find((y) => y.container === x.id)!.image, after: i.to ?? newer.find((y) => y.container === x.id)!.target ?? '', result: 'updated' as const, copies: {} }));
      updates = [...l.map((x, k) => ({ ...x, id: `u${n}${k}`, engine: 'docker', at: ago(0), by: 'Robin Example', back: true })), ...updates];
      newer = newer.map((x) => (l.some((y) => y.name === x.name) ? { ...x, target: undefined, large: undefined } : x));
      emit('container.updated', { kind: 'container', name: l[0]!.name });
      return l;
    });
  });
  handle('images.update.back', (i, c) => {
    c.confirm(i.data ? 'Destroy' : 'Disrupt', i.name);
    return work('images.update', 'Back', () => { updates = updates.map((u) => (u.id === i.update ? { ...u, back: false } : u)); emit('container.updated', { kind: 'container', name: i.name }); return []; });
  });

  // ---- Registries ----
  let registries: Registry[] = [{ id: 'g1', address: 'ghcr.io', user: 'example', at: ago(9000), by: 'Robin Example' }];
  handle('registries.list', () => ({ registries }));
  handle('registries.connect', (i) => {
    if (i.password === 'wrong') throw fault('CTR-17-E1', 'The registry did not accept this token.', { next: 'Make a new token.' });
    const r = { id: `g${++n}`, address: i.address, user: i.user, at: ago(0), by: 'Robin Example' };
    registries = [...registries.filter((x) => x.address !== i.address), r];
    return r;
  });
  let found: SignIn[] = [{ file: '.docker/config.json', entry: 'https://index.docker.io/v1/', address: 'docker.io', user: 'robin' }];
  handle('registries.found', () => ({ found }));
  handle('registries.take', (i, c) => {
    c.fresh();
    const s = found.find((x) => x.entry === i.entry)!;
    const r = { id: `g${++n}`, address: s.address, user: s.user, at: ago(0), by: 'Robin Example' };
    registries = [...registries, r];
    if (i.forget) found = [];
    return { ...r, forgotten: !!i.forget };
  });
  handle('registries.remove', (i, c) => {
    c.confirm('Disrupt', i.name);
    registries = registries.filter((r) => r.id !== i.id);
    return {};
  });

  // ---- Volumes ----
  const volume = (name: string, more: Partial<Volume> = {}): Volume => ({ name, driver: 'local', kind: 'local', size: 20e6, at: ago(9000), users: [], ...more });
  let volumes: Volume[] = [
    volume('shop_data', { size: 1.5e9, users: [user(3, 'shop-db')], seen: { kind: 'postgresql', major: '17', files: 900, sure: false, at: ago(1), names: ['PG_VERSION'] } }),
    volume('old_db', { size: 4e9, label: 'Database of 2024', seen: { kind: 'mysql', files: 300, sure: true, at: ago(90000), names: ['ibdata1', 'shop'] } }),
    volume(id(44), { nameless: true, size: 0, seen: { empty: true, files: 0, sure: true, at: '', names: [] } }), volume('uploads', { seen: { files: 2, sure: true, at: ago(50), names: ['a.txt'] } }),
  ];
  handle('volumes.list', () => ({ volumes, counting: false }));
  handle('volumes.create', (i) => { volumes = [...volumes, volume(i.name, { label: i.label, seen: { empty: true, files: 0, sure: true, at: '', names: [] } })]; return { engine: 'docker', name: i.name }; });
  handle('volumes.label', (i) => { volumes = volumes.map((v) => (v.name === i.name ? { ...v, label: i.label } : v)); return {}; });
  handle('volumes.copy', (i) => work('volumes.copy', `Copy ${i.name}`, () => { volumes = [...volumes, { ...volumes.find((v) => v.name === i.name)!, name: i.to, label: undefined, users: [] }]; return {}; }));
  handle('volumes.copies', (i) => ({ copies: i.name === 'old_db' ? [{ copy: 'c1', name: 'Yesterday', at: ago(90000), version: '1', bytes: 4e9 }] : [], ...(i.name === 'shop_data' && { why: 'database' }) }));
  handle('volumes.backup', (i) => work('backups.run', `Back up ${i.name}`, () => { volumes = volumes.map((v) => (v.name === i.name ? { ...v, backup: ago(0) } : v)); return {}; }));
  handle('volumes.restore', (i) => work('volumes.restore', `Bring back ${i.name}`, () => { volumes = [...volumes, volume(i.to)]; return {}; }));
  handle('volumes.remove', (i, c) => {
    const v = volumes.find((x) => x.name === i.name)!;
    if (!v.seen?.empty && !i.data) throw fault('CTR-18-E2', 'This volume is unused but holds 4 GB that look like a database.', { next: 'Copy it first if you are not sure.' });
    c.confirm('Destroy', i.name);
    c.fresh();
    volumes = volumes.filter((x) => x.name !== i.name);
    return {};
  });
  let files: Record<string, Entry[]> = { '': [{ name: 'photos', kind: 'folder', size: 0, mode: '0755', uid: 1000, gid: 1000, at: ago(50) }, { name: 'a.txt', kind: 'file', size: 12, mode: '0644', uid: 1000, gid: 1000, at: ago(50) }], photos: [] };
  let bin: Entry | undefined;
  handle('volumes.files', (i) => ({ entries: files[i.path] ?? [], total: (files[i.path] ?? []).length, owners: { 1000: 'node' }, groups: {}, ...(i.name === 'shop_data' && { database: 'shop-db' }) }));
  handle('volumes.files.change', (i) => {
    const cut = String(i.path).lastIndexOf('/');
    const dir = cut < 0 ? '' : i.path.slice(0, cut);
    const name = i.path.slice(cut + 1);
    const l = files[dir]!;
    const one = l.find((e) => e.name === name);
    if (i.do === 'remove') { bin = one; files = { ...files, [dir]: l.filter((e) => e !== one) }; return { undo: 'mark' }; }
    if (i.do === 'undo' && i.to === 'mark' && bin) files = { ...files, [dir]: [...l, bin] };
    if (i.do === 'rename') files = { ...files, [dir]: l.map((e) => (e === one ? { ...e, name: i.to.split('/').at(-1) } : e)) };
    if (i.do === 'folder') files = { ...files, [dir]: [{ name, kind: 'folder', size: 0, mode: '0755', uid: 0, gid: 0, at: ago(0) }, ...l] };
    return {};
  });
  const words = 'one\r\ntwo\r\n';
  handle('volumes.files.text', () => ({ text: words, version: `v${words.length}` }));
  handle('volumes.close', () => ({}));

  // ---- Networks ----
  const member = (k: number, name: string, address: string, ports: number[] = [], aliases: string[] = []) => ({ ...user(k, name), address, ports, aliases });
  let networks: Net[] = [
    { id: 'n1', name: 'bridge', driver: 'bridge', common: true, ranges: ['172.17.0.0/16'], members: [member(5, 'mailer', '172.17.0.2')] },
    { id: 'n2', name: 'shop_default', driver: 'bridge', ranges: ['172.20.0.0/16'], members: [member(1, 'shop-web', '172.20.0.3', [80], ['web']), member(3, 'shop-db', '172.20.0.4', [5432], ['db'])] },
    { id: 'n3', name: 'spare', driver: 'bridge', internal: true, ranges: ['172.21.0.0/16'], members: [] },
  ];
  handle('networks.list', () => ({ networks }));
  handle('networks.create', (i) => {
    if (i.range === '10.0.0.0/8') throw fault('CTR-20-E1', 'This range is used by your VPN.', { next: 'Choose another range.' });
    networks = [...networks, { id: `n${++n}x`, name: i.name, driver: 'bridge', ranges: [i.range ?? '172.30.0.0/16'], internal: i.internal, members: [] }];
    return { engine: 'docker', id: 'x', name: i.name };
  });
  handle('networks.remove', (i, c) => { c.confirm('Disrupt', i.name); networks = networks.filter((x) => x.id !== i.id); return {}; });
  handle('networks.join', (i) => { networks = networks.map((x) => (x.id === i.id ? { ...x, members: [...x.members, member(9, i.container.name, '172.21.0.9')].map((m) => (m.name === i.container.name ? { ...m, id: i.container.id } : m)) } : x)); return {}; });
  handle('networks.leave', (i, c) => { c.confirm('Disrupt', i.name); networks = networks.map((x) => (x.id === i.id ? { ...x, members: x.members.filter((m) => m.id !== i.container.id) } : x)); return {}; });
  handle('networks.test', (i): Tested => (i.port === 81
    ? { common: ['shop_default'], steps: [{ step: 'name', good: true, detail: '172.20.0.4', tookMs: 1 }, { step: 'door', good: false, why: 'refused', tookMs: 1 }] }
    : { common: ['shop_default'], steps: [{ step: 'name', good: true, detail: '172.20.0.4', tookMs: 1 }, { step: 'address', good: true, detail: '172.20.0.4', tookMs: 1 }, { step: 'door', good: true, tookMs: 1 }, { step: 'answer', good: true, tookMs: 1 }] }));

  // ---- Cleanup ----
  let spare = [
    { kind: 'containers', id: id(4), name: 'shop-import', size: 2e6, at: ago(50000), why: 'stopped', code: 0 }, { kind: 'images', id: `sha256:${id(53)}`, name: 'redis:7', size: 120e6, at: ago(90000), why: 'no-container' },
    { kind: 'images', id: `sha256:${id(54)}`, name: 'nova/a1', size: 300e6, why: 'no-container', keep: 'release' }, { kind: 'volumes', id: 'old_db', name: 'old_db', label: 'Database of 2024', size: 4e9, why: 'no-container', holds: 'mysql', data: true },
  ] as { kind: string; id: string; name: string; size: number; why: string; keep?: string; mine?: boolean }[];
  handle('clean.look', () => ({ items: spare, store: 1e9, nothing: false }));
  handle('clean.keep', (i) => { spare = spare.map((s) => (s.id === i.id ? { ...s, keep: i.keep ? 'marked' : undefined, mine: i.keep } : s)); return {}; });
  handle('clean.schedule', (_, c) => { c.confirm('Destroy', 'Docker'); c.fresh(); return { id: 'clean1' }; });
  handle('clean.run', (i, c) => {
    c.confirm('Destroy', 'Docker');
    c.fresh();
    return work('clean.run', 'Clean up Docker', () => {
      const gone = spare.filter((s) => i.items.some((x: { id: string }) => x.id === s.id));
      spare = spare.filter((s) => !gone.includes(s));
      emit('engine.cleaned', { kind: 'engine', id: 'docker', name: 'Docker' });
      return { removed: gone, stayed: [{ kind: 'images', id: 'x', name: 'busybox:1', why: 'used' }], freed: 120e6, store: 0 };
    });
  });
}
