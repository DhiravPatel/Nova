import { defineMock, fault } from '@/mock';
import type { Copy, Cover, Fate, Keep, Key, Overview, Part, Place, Plan, PlanIn, Size, Target, Test } from './types.ts';

const day = 86_400_000;
const at = (days: number) => new Date(Date.now() + days * day).toISOString();
/** As the server writes it: its own time, here without a zone. */
const moment = (iso: string) => iso.slice(0, 16).replace('T', ' ');

const website: Cover = { kind: 'project', id: 'website1', name: 'website', dir: '/home/robin/projects/website', account: 'robin' };
const shop: Cover = { kind: 'project', id: 'shopapi1', name: 'shop-api', dir: '/home/robin/projects/shop-api', account: 'robin' };
const words = ['apple', 'river', 'stone', 'cloud', 'tiger', 'lemon', 'piano', 'winter', 'garden', 'silver', 'rocket', 'ocean'];
const fingerprint = 'SHA256:u1Yk0exampleexampleexampleexampleexample0';
const part = (c: Cover): Part => ({ ...c, files: 214, bytes: 48_000_000, new: 900_000, changed: 0, failed: 0, databases: 1 });

/** `fresh`: a server on which nothing is set up. */
export const backups = (fresh = false) => defineMock(({ handle, emit, job }) => {
  const copy = (days: number, more: Partial<Copy> = {}): Copy => {
    const x = at(days);
    return { id: `c${-days}`, name: moment(x), plan: 'p1', state: 'complete', at: x, ended: at(days + 0.002), why: 'schedule', parts: [part(website), { ...part({ kind: 'records', id: 'records', name: 'NOVA' }), databases: 0 }], files: 214, raw: 48_000_000, new: 900_000, known: 210, changed: 4, held: [{ target: 't1', state: 'there', checkedAt: x }], ...more };
  };
  let copies: Copy[] = fresh ? [] : [copy(-1), copy(-2, { state: 'tested', tested: at(-1.5) }), copy(-3, { unusual: 'changed:95', note: 'before the big change' }), copy(-9), copy(-40, { protect: 'person' })];
  const s3: Place = { kind: 's3', endpoint: 'https://s3.example.org', bucket: 'copies', accessKey: 'EXAMPLE' };
  let targets: Target[] = fresh ? [] : [{ id: 't1', name: 'Object storage', place: s3, expires: 0, rating: { machine: 'yes', provider: 'unknown', mistake: 'no', attack: 'no' }, addedAt: at(-60), bytes: 90_000_000, copies: 5, look: { deletes: true, up: 20e6, down: 40e6, free: -1, total: -1 } }];
  let key: Key | undefined = fresh ? undefined : { id: 'k1', password: false, createdAt: at(-60), confirmedAt: at(-60), copies: 5, try: false };
  const keep: Keep = { daily: 7, weekly: 4, monthly: 6, atLeast: 3 };
  const base: Plan = { id: 'p1', name: 'Everything important', everything: false, projects: ['website1'], folders: [], records: true, targets: ['t1'], every: 'day', at: 150, weekday: 0, keep, test: 'month', missing: 26, unusual: 50, paused: false, createdAt: at(-60), nextAt: at(0.6), nextTest: at(20) };
  let plans: Plan[] = fresh ? [] : [base];
  const test: Test = { id: 'e1', plan: 'p1', copy: 'c2', target: 't1', at: at(-1.5), ended: at(-1.49), ok: true, files: 214, bytes: 48_000_000, copyAt: at(-2), checks: [{ part: 'website', what: 'files', ok: true, n: 214 }, { part: 'website', what: 'database', name: 'data.db', ok: true, n: 1200 }] };
  const none = () => fault('NOT-FOUND', 'This does not exist, or you do not have access to it.', { status: 404 });
  const find = (id: string): Copy => { const c = copies.find((x) => x.id === id); if (!c) throw none(); return c; };
  const planOf = (id: string): Plan => { const p = plans.find((x) => x.id === id); if (!p) throw none(); return p; };
  const fates = (k: Keep): Fate[] => copies.map((c, i) => ({ id: c.id, at: c.at, stays: !!c.protect || i < Math.max(k.atLeast, k.daily ?? 0), why: c.protect ? 'protected' : i < Math.max(k.atLeast, k.daily ?? 0) ? 'daily' : 'rule' }));
  const less = (id: string, k: Keep) => { const now = new Map(fates(planOf(id).keep).map((f) => [f.id, f.stays])); return fates(k).filter((f) => now.get(f.id) && !f.stays).map((f) => f.id); };
  const done = (kind: string, title: string, object: { kind: string; id: string; name: string }, result: unknown) => job({ id: `${kind}${Date.now()}${Math.random()}`, kind, title, feature: 'BKP-05', object, state: 'succeeded', endedAt: at(0), result });

  handle('backups.overview', (): Overview => ({
    plans: plans.map((p) => ({ ...p, health: p.paused ? 'paused' : p.id === 'p1' && !fresh ? 'warning' : 'untested', reasons: p.id === 'p1' && !fresh ? ['one-place', 'unusual'] : ['no-copy'], copies: copies.length, last: copies[0], lastGood: copies[0], lastTest: fresh ? undefined : test, covers: [website, ...(p.everything ? [shop] : [])].map((c) => ({ ...c, last: copies[0]?.at })) })),
    targets, key, old: [], open: plans.length === 0 ? [website, shop] : plans.some((p) => p.everything) ? [] : [shop], waiting: 0, usual: keep,
  }));
  handle('backups.copies', (i: { plan?: string; project?: string; copy?: string; limit?: number; before?: string }) => {
    const l = copies.filter((c) => (!i.copy || c.id === i.copy) && (!i.plan || c.plan === i.plan) && (!i.project || c.parts.some((p) => p.id === i.project)) && (!i.before || c.at < i.before));
    const n = i.limit ?? 100;
    return { copies: l.slice(0, n), more: l.length > n, fates: i.plan ? Object.fromEntries(fates(planOf(i.plan).keep).map((f) => [f.id, f])) : {} };
  });
  handle('backups.tests', () => (fresh ? [] : [test]));
  handle('backups.size', (i: { project?: string; folder?: { dir: string; account: string } }): Size => {
    const c: Cover = i.folder ? { kind: 'folder', id: i.folder.dir, name: i.folder.dir, ...i.folder } : i.project === 'website1' ? website : shop;
    return { ...c, bytes: 48_000_000, files: 214, left: [{ path: 'node_modules', why: 'dependencies', bytes: 390_000_000, files: 21_000 }], databases: ['data.db'], partial: false };
  });
  handle('backups.estimate', (i: { bytes: number; targets: string[] }) => ({ first: (i.bytes * 2) / 3, all: i.bytes, seconds: 40, ...(targets.some((x) => x.place.kind === 'folder' && i.targets.includes(x.id)) && { short: { target: i.targets[0], days: 12 } }) }));
  handle('backups.plan.set', (i: PlanIn) => {
    const before = i.plan ? planOf(i.plan) : undefined;
    if (before && i.keep && less(before.id, i.keep).length) throw fault('BKP-KEEP-LESS', 'With these keeping times, copies would be removed that stay now.', { next: 'Look at which ones, then confirm it.', data: { copies: less(before.id, i.keep) } });
    const { plan: id, ...more } = i;
    const plan: Plan = { ...(before ?? { ...base, id: `p${plans.length + 1}`, createdAt: at(0) }), ...more, id: id ?? `p${plans.length + 1}` };
    plans = before ? plans.map((p) => (p.id === plan.id ? plan : p)) : [...plans, plan];
    emit('backup.plan-changed', { kind: 'backup-plan', id: plan.id, name: plan.name });
    return { plan, before, ...(!before && { job: done('backups.run', 'Back up', { kind: 'backup-plan', id: plan.id, name: plan.name }, {}) }) };
  });
  handle('backups.plan.remove', (i: { plan: string }) => { const p = planOf(i.plan); plans = plans.filter((x) => x !== p); return p; });
  handle('backups.plan.back', (i: { plan: Plan }) => { plans = [...plans.filter((p) => p.id !== i.plan.id), i.plan]; return i.plan; });
  handle('backups.keep.look', (i: { plan: string; keep: Keep }) => ({ fates: fates(i.keep), less: less(i.plan, i.keep) }));
  handle('backups.keep', (i: { plan: string; keep: Keep }, c) => { const p = planOf(i.plan); c.confirm('Destroy', p.name); c.fresh(); const n = { ...p, keep: i.keep }; plans = plans.map((x) => (x === p ? n : x)); return n; });
  handle('backups.copy.protect', (i: { copy?: string; plan?: string; on: boolean }) => {
    copies = copies.map((c) => (i.plan ? { ...c, seen: true } : c.id === i.copy ? { ...c, protect: i.on ? 'person' : undefined } : c));
    return {};
  });
  handle('backups.copy.remove', (i: { copy: string }, c) => { const x = find(i.copy); c.confirm('Destroy', x.name); c.fresh(); copies = copies.filter((y) => y !== x); return { ...x, state: 'removed' }; });
  handle('backups.test', (i: { plan: string }) => done('backups.test', 'Restore for a trial', { kind: 'backup-plan', id: i.plan, name: planOf(i.plan).name }, test));
  handle('backups.run', (i: { plan?: string; project?: string; note?: string }) => {
    const c = copy(0, { id: `now${copies.length}`, why: 'person', note: i.note, plan: i.plan });
    copies = [c, ...copies];
    emit('backup.finished', { kind: 'backup-copy', id: c.id, name: c.name });
    return done('backups.run', 'Back up', { kind: 'backup-copy', id: c.id, name: c.name }, c);
  });

  const rate = (p: Place) => (p.kind === 'folder' ? { machine: 'no', provider: 'no', mistake: 'no', attack: 'no' } : { machine: 'yes', provider: 'yes', mistake: 'no', attack: 'no' }) as Target['rating'];
  handle('backups.target.look', (i: { place: Place }) => {
    if (i.place.kind === 'sftp' && !i.place.hostKey) return { hostKey: 'ssh-ed25519 AAAAexample', fingerprint, deletes: false, up: 0, down: 0, free: -1, total: -1, rating: rate(i.place), foreign: 0 };
    if (i.place.password === 'wrong' || i.place.secretKey === 'wrong') throw fault('BKP-LOGIN', 'The target does not accept these access data.', { status: 422, next: 'Check the name and the password.' });
    return { deletes: true, up: 20e6, down: 40e6, free: i.place.kind === 'folder' ? 8e9 : -1, total: i.place.kind === 'folder' ? 5e10 : -1, sameDisk: i.place.kind === 'folder', rating: rate(i.place), foreign: 0 };
  });
  handle('backups.target.set', (i: { target?: string; name: string; place: Place; expires?: number; anyway?: boolean }, c) => {
    if (i.place.kind === 'folder' && !i.anyway) throw fault('BKP-02-E2', 'This folder is on the disk of the system.', { next: 'Choose another place, or use it in addition.' });
    c.confirm('Critical', i.name); c.fresh();
    const { password: _, secretKey: __, privateKey: ___, ...place } = i.place;
    const x: Target = { id: i.target ?? `t${targets.length + 1}`, name: i.name, place, expires: i.expires ?? 0, rating: rate(place), addedAt: at(0), bytes: 0, copies: 0 };
    targets = [...targets.filter((y) => y.id !== x.id), x];
    return x;
  });
  handle('backups.target.remove', (i: { target: string; name: string }, c) => { c.confirm('Critical', i.name); c.fresh(); if (targets.length === 1 && plans.length) throw fault('BKP-ONLY-TARGET', 'A plan has no other target.', { next: 'Add another one first.' }); targets = targets.filter((x) => x.id !== i.target); return {}; });
  handle('backups.key.make', (_: unknown, c) => { c.confirm('Critical', 'Backup key'); c.fresh(); key = { id: 'k2', password: false, createdAt: at(0), copies: 0, try: false, ask: [2, 5, 11] }; emit('backup.key-changed'); return { words, ask: [2, 5, 11] }; });
  handle('backups.key.confirm', (i: { words?: Record<string, string>; text?: string }) => {
    if (i.text !== undefined ? i.text !== words.join(' ') : Object.entries(i.words ?? {}).some(([n, w]) => words[Number(n) - 1] !== w)) throw fault('BKP-WORDS', 'These words are not the right ones.', { status: 422, next: 'Look at your note again. If the words are lost, make a new key.' });
    key = { ...key!, confirmedAt: key!.confirmedAt ?? at(0), triedAt: at(0), try: false, ask: undefined };
    return {};
  });
  handle('backups.key.enter', (_: unknown, c) => { c.confirm('Critical', 'Backup key'); c.fresh(); return { copies: 3 }; });

  const seen = (name: string, kind: 'file' | 'folder' = 'file') => ({ name, kind, size: kind === 'file' ? 1200 : 0, mtime: at(-5), mode: 0o644 });
  handle('backups.browse', (i: { copy: string; kind: string; id: string; path?: string }) => {
    const c = find(i.copy);
    if (i.kind === 'records') throw fault('BKP-RECORDS', 'NOVA’s own records cannot be looked at here.');
    return { copy: c, part: c.parts.find((p) => p.id === i.id) ?? part(website), entries: i.path ? [seen('index.html')] : [seen('public', 'folder'), seen('package.json'), seen('data.db')], partial: false, failed: [] };
  });
  handle('backups.view', (i: { path: string }) => ({ ...seen(i.path.split('/').at(-1)!), text: i.path.endsWith('.db') ? '' : '{ "name": "website" }', binary: i.path.endsWith('.db'), cut: false }));
  handle('backups.history', (i: { path: string }) => ({ partial: false, moments: copies.filter((c) => c.id !== 'c2').slice(0, 2).map((c) => ({ ...seen(i.path.split('/').at(-1)!), copy: c.id, at: c.at, kind: 'project', id: 'website1', path: 'package.json', what: 'file' })) }));
  handle('backups.restore.files', (i: { copy: string; how: string; paths: string[] }, c) => {
    const x = find(i.copy);
    c.confirm('Critical', x.name); c.fresh();
    return done('backups.restore', 'Restore files', { kind: 'backup-copy', id: x.id, name: x.name }, { files: 2, bytes: 2400, names: [`${website.dir}/package.json`], aside: i.how === 'replace' ? 'a1' : undefined, failed: [{ path: 'data.db', error: 'denied' }], failedN: 1, missing: ['old.log'], missingN: 1, undo: 'u1' });
  });
  handle('backups.restore.project', (i: { copy: string; as: string; newName?: string }, c) => {
    const x = find(i.copy);
    c.confirm('Critical', x.name); c.fresh();
    return done('backups.restore', 'Restore “website”', { kind: 'backup-copy', id: x.id, name: x.name }, { project: i.as === 'copy' ? 'new1' : 'website1', name: i.newName ?? 'website', notes: ['secrets-today', 'open:dependencies'], port: 3001 });
  });
  handle('files.undo', () => ({}));
});

export default backups();
