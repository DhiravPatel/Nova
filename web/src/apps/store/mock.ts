import { defineMock, fault } from '@/mock';
import type { Fault } from '@/sdk';
import type { AppDetail, Entry, EntryDetail, ListHead, RemoveLook, UpdateLook } from './types.ts';

const MB = 1 << 20;
const day = (n: number) => new Date(Date.now() + n * 86_400_000).toISOString();
const file = (image: string, more = '') => `services:\n  web:\n    image: ${image}\n    mem_limit: 256m\n    restart: unless-stopped\n${more}    volumes:\n      - data:/data\nvolumes:\n  data:\n`;

const entry = (e: Partial<Entry> & { id: string; name: string }): Entry => ({
  purpose: 'for notes', words: [], icon: 'note', licence: 'MIT', home: 'https://example.org', source: 'https://example.org/source', people: 120, arch: ['amd64', 'arm64'], account: { kind: 'setup', text: 'The first visitor makes the account.' },
  checked: { at: '2026-12-30', version: '1.0', arch: 'arm64', rest: 40, most: 62, seconds: 6, space: 180 }, version: '1.0', date: '2026-12-01', days: 30, limit: 256 * MB, parts: ['web'], data: true, fits: true, why: [], here: [], score: 1, ...e,
});

export default defineMock(({ handle, stream, emit, job }) => {
  const entries: Entry[] = [
    entry({ id: 'vaultwarden', name: 'Vaultwarden', purpose: 'for keeping passwords for a family or a team', words: ['passwords', 'vault'], icon: 'key', licence: 'AGPL-3.0', https: true, version: '1.36.0', people: 210, export: 'In its web page under “Tools”, “Export vault”.' }),
    entry({ id: 'miniflux', name: 'Miniflux', purpose: 'for reading feeds without distraction', words: ['news', 'rss'], icon: 'news', licence: 'Apache-2.0', version: '2.3.7', people: 336, parts: ['web', 'db'], account: { kind: 'generated', user: 'admin', secret: 'ADMIN_PASSWORD', text: 'Sign in with this name and the password that NOVA has made.' } }),
    entry({ id: 'cyberchef', name: 'CyberChef', purpose: 'for changing and decoding data in the browser', words: ['tool'], icon: 'tool', licence: 'Apache-2.0', version: '11.0', data: false, account: { kind: 'open', text: 'Everybody who reaches the page can use it.' } }),
    entry({ id: 'grafana', name: 'Grafana', purpose: 'for charts of measured values', words: ['charts'], icon: 'chart', licence: 'AGPL-3.0', version: '13.1', fits: false, why: [{ what: 'memory', need: 900 * MB, have: 410 * MB }] }),
    entry({ id: 'oldwiki', name: 'Old Wiki', purpose: 'for a wiki of a team', words: ['wiki'], icon: 'book', ended: true, version: '0.9', date: '2021-02-03', days: 2100, checked: undefined }),
    entry({ id: 'panel', name: 'Panel', purpose: 'for looking at containers', words: ['containers'], icon: 'gauge', wants: ['engine'], fits: false, why: [{ what: 'rights' }] }),
  ];
  let head: ListHead = { day: '2026-12-10', origin: 'nova', count: entries.length, warning: { code: 'APP-01-E1', message: 'The list is 22 days old.', next: 'Refresh it, so that new versions are known.', status: 409 } };
  const app = (a: Partial<AppDetail> & { id: string; name: string }): AppDetail => ({
    entry: 'miniflux', title: 'Miniflux', icon: 'news', purpose: 'for reading feeds without distraction', engine: 'docker', stack: a.name, project: 'pr1', projectName: a.name, version: '2.3.6', state: 'ready',
    parts: [{ service: 'db', container: `${a.name}-db-1`, state: 'running', health: 'healthy', image: 'postgres:18' }, { service: 'web', container: `${a.name}-web-1`, state: 'running', health: 'healthy', image: 'miniflux/miniflux:2.3.6' }], port: 18100, opened: true,
    account: entries[1]!.account, secret: 's1', follow: 'tell', hasData: true, at: day(-20), by: 'Robin Example', before: [], skipped: [], backup: 'none', home: 'https://miniflux.app', edited: false, export: 'In its settings under “Feeds”, “Export”: all feeds as OPML.', ...a,
  });
  let apps: AppDetail[] = [
    app({ id: 'a1', name: 'feeds', newer: '2.3.7', small: true, edited: true, before: [{ id: 'c1', at: day(-2), until: day(5), version: '2.3.5', why: 'update' }] }),
    app({ id: 'a2', name: 'passwords', entry: 'vaultwarden', title: 'Vaultwarden', icon: 'key', version: '1.36.0', opened: false, account: { kind: 'setup', path: '/#/signup', text: 'The first visitor makes the account.' }, secret: undefined, parts: [{ service: 'web', container: 'passwords-web-1', state: 'running', health: 'healthy', image: 'vaultwarden/server:1.36.0' }], backup: 'covered', port: 18101, https: true }),
    app({ id: 'a3', name: 'broken', version: '2.3.7', state: 'unready', problem: { code: 'APP-02-E1', message: 'The application did not become ready.', next: 'Look at its log, or remove everything.', status: 422, data: { parts: [{ service: 'web', state: 'failed', detail: 'cannot reach the database' }] } } }),
  ];
  let kept: AppDetail[] = [app({ id: 'k1', name: 'old-notes', title: 'Memos', icon: 'note', state: 'kept', until: day(12), parts: [] })];
  const need = (id: string) => { const a = apps.find((x) => x.id === id) ?? kept.find((x) => x.id === id); if (!a) throw fault('NOT-FOUND', 'This does not exist.', { status: 404 }); return a; };
  /** A job that works a little and then does something. */
  const work = (title: string, steps: string[], end: () => unknown) => {
    const id = `store-${Math.random().toString(36).slice(2)}`;
    const j = job({ id, kind: 'store', title, state: 'running', step: steps[0] });
    steps.slice(1).forEach((step, i) => setTimeout(() => job({ id, step }), 60 * (i + 1)));
    setTimeout(() => {
      try { job({ id, state: 'succeeded', result: end() }); } catch (e) { const f = e as Fault; job({ id, state: 'failed', error: { ...f, message: f.message } }); } // the message of an Error is not copied with it
    }, 60 * steps.length + 60);
    return j;
  };
  const done = (a: AppDetail) => ({ app: a.id, name: a.name, notes: [], backup: a.hasData ? a.backup || 'none' : undefined });

  handle('store.list', ({ text = '', all }) => {
    const words = String(text).toLowerCase().split(' ').filter((w) => w && !['something', 'for', 'a'].includes(w));
    const l = entries.filter((e) => words.every((w) => `${e.name} ${e.purpose} ${e.words.join(' ')}`.toLowerCase().includes(w)));
    return { ...head, cards: l.filter((e) => e.fits || all), hidden: all ? 0 : l.filter((e) => !e.fits).length };
  });
  handle('store.entry', ({ entry: id }): EntryDetail => {
    const e = entries.find((x) => x.id === id);
    if (!e) throw fault('NOT-FOUND', 'This does not exist.', { status: 404 });
    return { ...e, here: apps.filter((a) => a.entry === id), list: head, file: file(`example/${id}:${e.version}@sha256:${'a'.repeat(64)}`), images: [`example/${id}:${e.version}@sha256:${'a'.repeat(64)}`], volumes: e.data ? ['data'] : [], free: apps.some((a) => a.name === id) ? `${id}-2` : id,
      history: [{ version: e.version, date: e.date, changes: [{ text: 'Faster with many entries.' }] }] };
  });
  handle('store.list.update', () => (head = { ...head, day: new Date().toISOString().slice(0, 10), origin: 'fetched', warning: undefined }));
  handle('store.list.import', ({ text }) => {
    if (!String(text).includes('signatures')) throw fault('APP-LIST-SIGNATURE', 'The signature of this list is not right.', { next: 'Nothing was taken over. Fetch the file again from the page of NOVA.' });
    return (head = { ...head, day: new Date().toISOString().slice(0, 10), origin: 'file', warning: undefined });
  });
  handle('store.installed', () => ({ apps, kept }));
  handle('store.get', ({ app: id }) => need(id));
  handle('store.install', ({ entry: id, name, address }, c) => {
    c.confirm('Critical', name);
    c.fresh();
    if (apps.some((a) => a.name === name)) throw fault('APP-NAME', `Something on this server already has the name “${name}”.`, { next: 'Choose another name.' });
    const e = entries.find((x) => x.id === id)!;
    const a = app({ id: `n${apps.length}`, name, entry: id, title: e.name, icon: e.icon, version: e.version, account: e.account, secret: e.account.kind === 'generated' ? 's2' : undefined, opened: e.account.kind === 'generated', hasData: e.data, wish: address, at: day(0), before: [], port: 18110 });
    return { app: a.id, job: work(`Install “${name}”`, ['Making the project', 'web: fetch', 'web: start'], () => { apps = [...apps, a]; emit('app.installed', { kind: 'store-app', id: a.id, name }); return done(a); }) };
  });
  const change = (action: string, risk: 'Disrupt' | 'Destroy' | 'Critical' | '', title: string, fn: (a: AppDetail, input: Record<string, string>) => unknown) => handle(action, (input: Record<string, string>, c) => {
    const a = need(input.app!);
    if (risk) c.confirm(risk, a.name);
    if (risk === 'Destroy' || risk === 'Critical') c.fresh();
    return work(title, ['Working'], () => { const out = fn(a, input); emit('app.updated', { kind: 'store-app', id: a.id, name: a.name }); return out; });
  });
  const put = (a: AppDetail, patch: Partial<AppDetail>) => { apps = apps.map((x) => (x.id === a.id ? { ...x, ...patch } : x)); };
  change('store.retry', '', 'Start again', (a) => { put(a, { state: 'ready', problem: undefined }); return done(a); });
  change('store.discard', 'Destroy', 'Remove everything', (a) => { apps = apps.filter((x) => x.id !== a.id); return {}; });
  change('store.publish', 'Disrupt', 'Connect an address', (a, i) => { put(a, { host: i.address, address: 'ad1', wish: undefined }); return done(a); });
  change('store.private', 'Disrupt', 'Make private', (a) => { put(a, { host: undefined, address: undefined }); return done(a); });
  handle('store.setup.done', ({ app: id }) => put(need(id), { opened: true }));
  handle('store.follow', ({ app: id, follow }) => put(need(id), { follow }));

  const texts = new Map<string, string>();
  const base = file('miniflux/miniflux:2.3.6', '    environment:\n      LOG_LEVEL: info\n');
  const textOf = (id: string) => texts.get(id) ?? base.replace('info', 'debug');
  handle('store.file', ({ app: id }) => ({ file: textOf(need(id).id), base, own: 'services:\n  web:\n    ports:\n      - "127.0.0.1:18100:8080"\n', mark: String(textOf(id).length) }));
  change('store.file.set', 'Disrupt', 'Change the file', (a, i) => {
    if (String(i.file).includes('privileged')) throw fault('APP-02-E2', '“web”: It wants rights over the server.', { status: 403 });
    texts.set(a.id, i.file ?? ''); put(a, { edited: true }); return done(a);
  });
  handle('store.update.look', ({ app: id }): UpdateLook => {
    const a = need(id);
    const next = file('miniflux/miniflux:2.3.7', '    environment:\n      LOG_LEVEL: warning\n');
    return { from: a.version, to: '2.3.7', through: [], changes: [{ version: '2.3.7', date: '2026-12-24', changes: [{ text: 'If you use Gotify, turn it on for each new feed.', attention: true }, { text: 'Broken feeds no longer stop an import.' }] }], edited: a.edited, file: next,
      conflicts: a.edited ? [{ line: 7, base: ['      LOG_LEVEL: info'], mine: ['      LOG_LEVEL: debug'], theirs: ['      LOG_LEVEL: warning'] }] : [], data: 64 * MB, keep: 7 };
  });
  change('store.update', 'Disrupt', 'Update', (a, i) => {
    if (i.file) texts.set(a.id, i.file);
    put(a, { version: '2.3.7', newer: undefined, before: [{ id: 'c9', at: day(0), until: day(7), version: a.version, why: 'update' }, ...a.before] });
    return { app: a.id, from: a.version, to: '2.3.7', copy: day(7) };
  });
  change('store.update.back', 'Disrupt', 'Bring back', (a, i) => {
    const b = a.before.find((x) => x.id === i.copy)!;
    put(a, { version: b.version, newer: undefined, skipped: [a.version], before: [{ id: 'c8', at: day(0), until: day(7), version: a.version, why: 'back' }] });
    return { app: a.id, from: a.version, to: b.version };
  });
  handle('store.copies', ({ app: id }) => ({ copies: need(id).backup === 'covered' ? [{ copy: 'b1', at: day(-1), version: '1.35.8', bytes: 3 * MB, tested: day(-1), name: need(id).name }] : [] }));
  change('store.restore', 'Destroy', 'Bring the data back', (a) => ({ app: a.id, from: a.version, to: a.version }));

  const saved = new Set<string>();
  handle('store.remove.look', ({ app: id }): RemoveLook => {
    const a = need(id);
    const shared = a.id === 'a1';
    return { parts: a.parts, volumes: a.hasData ? [{ key: 'data', name: `${a.name}_data`, size: 64 * MB }] : [], size: 64 * MB, copies: a.before.length, addresses: a.host ? [{ id: 'ad1', name: a.host }] : [], last: day(-1), secret: !!a.secret, project: a.projectName, projectToo: true,
      neighbours: shared ? [{ name: 'stats', part: 'db', why: 'variable' }] : [], ...(shared && { notice: { code: 'APP-04-E1', message: '“stats” uses the database of this application.', next: 'Give it a database of its own first, or remove this application all the same.', status: 409 } }), export: a.export, exported: saved.has(a.id), days: 30 };
  });
  handle('store.data', ({ app: id }, c) => { c.confirm('Critical', need(id).name); c.fresh(); saved.add(id); return { pass: 'p' }; });
  stream('store.data.fetch', (_, s) => { s.send({ name: 'data.tar', size: -1 }); s.bytes('data'); s.end(); });
  change('store.remove', 'Destroy', 'Remove', (a, i) => {
    apps = apps.filter((x) => x.id !== a.id);
    if (i.data === 'keep') kept = [...kept, { ...a, state: 'kept', until: day(30), parts: [] }];
    return { name: a.name, gone: ['program', ...(i.data === 'keep' ? [] : ['data']), ...(a.secret ? ['secret'] : []), 'project'], stayed: i.data === 'keep' ? [{ what: 'data', name: `${a.name}_data`, why: 'wish', until: day(30) }] : [] };
  });
  change('store.kept.back', '', 'Bring back', (a) => { kept = kept.filter((x) => x.id !== a.id); apps = [...apps, { ...a, state: 'ready', until: undefined }]; return done(a); });
  handle('store.kept.remove', ({ app: id }, c) => { const a = need(id); c.confirm('Destroy', a.name); c.fresh(); kept = kept.filter((x) => x.id !== id); });
});
