import { defineMock, fault, type MockCall } from '@/mock';

/** The body itself; a copy of it is not possible in every browser. */
const textOf = (c: MockCall) => (c.server.log.findLast((l) => l.action === c.action)!.input as { body: Blob }).body.text();

interface F { text: string; owner?: string; readOnly?: boolean; at: string; binary?: boolean; size?: number }
/** A project in memory. The versions are numbers instead of fingerprints. */
export default defineMock(({ handle, stream, emit }) => {
  const at = () => new Date().toISOString();
  const root = '/srv/shop';
  const files = new Map<string, F>(Object.entries<F>({
    [`${root}/package.json`]: { text: '{\n  "name": "shop",\n  "version": "1.4.0",\n  "scripts": { "test": "tsc" }\n}\n', at: at() },
    [`${root}/README.md`]: { text: '# Shop\n\nSells things.\n', at: at() },
    [`${root}/.env`]: { text: 'PORT=8080\nDATABASE_URL=postgres://localhost/shop\n', at: at() },
    [`${root}/src/app.ts`]: { text: Array.from({ length: 60 }, (_, i) => (i === 11 ? 'const port = process.env.PORT;' : `// line ${i + 1}`)).join('\n') + '\n', at: at() },
    [`${root}/src/server.ts`]: { text: 'import { app } from "./app";\n\napp.listen(8080, () => {\n  console.log("ready");\n});\n', at: at() },
    [`${root}/logo.png`]: { text: '', at: at(), binary: true },
    [`${root}/data.bin`]: { text: '', at: at(), binary: true },
    [`${root}/node_modules/left/index.js`]: { text: 'module.exports = pad;\n', at: at() },
    [`${root}/access.log`]: { text: Array.from({ length: 3000 }, (_, i) => `10.0.0.${i % 255} GET /item/${i} 200`).join('\n') + '\n', at: at(), size: 943_718_400 },
    '/etc/nginx/nginx.conf': { text: 'user www-data;\nworker_processes auto;\n\nhttp {\n  server_tokens off;\n}\n', at: at(), owner: 'root', readOnly: true },
    '/home/robin/notes.txt': { text: 'Remember the milk\n', at: at() },
  }));
  const watching = new Set<{ files: { path: string; version: string }[]; send(d: unknown): void }>();
  const drafts = new Map<string, Record<string, unknown> & { text: string; id: string }>();
  let prefs = { automaticSaving: 'off', tidy: 'project', largest: 20 << 20 };
  const version = (f: F) => { let h = 7; for (const c of f.text) h = (h * 31 + c.charCodeAt(0)) | 0; return `v${h >>> 0}`; };
  const need = (p: string): F => {
    const f = files.get(p);
    if (!f) throw fault('NOT-FOUND', 'This file does not exist, or you do not have access to it.', { status: 404 });
    return f;
  };
  const about = (p: string, f: F) => ({ path: p, size: f.size ?? f.text.length, version: version(f), modifiedAt: f.at, mode: '0644', owner: f.owner ?? 'robin', writable: !f.readOnly, encoding: 'utf-8', lineEnds: 'lf', sure: true, exact: true });

  handle('editor.prefs', () => prefs);
  handle('editor.setPrefs', (p) => (prefs = { ...prefs, ...p }));
  handle('editor.open', ({ path, raw }) => {
    const f = need(path);
    if (f.binary && !raw) throw fault('EDT-01-E1', 'This file is not text.', { status: 415, data: { size: 5120 } });
    return f.size ? { ...about(path, f), viewer: true } : { ...about(path, f), text: f.binary ? '\u0089PNG\n\u001a\n' : f.text };
  });
  handle('editor.tree', ({ path }) => {
    const dir = path || '/home/robin';
    const start = dir === '/' ? '/' : `${dir}/`;
    const names = new Map<string, boolean>();
    for (const p of files.keys()) if (p.startsWith(start)) { const [n, ...more] = p.slice(start.length).split('/'); names.set(n!, more.length > 0); }
    if (!names.size) throw fault('NOT-FOUND', 'This folder does not exist, or you do not have access to it.', { status: 404 });
    const entries = [...names].map(([name, folder]) => ({ name, folder, heavy: name === 'node_modules' })).sort((a, b) => Number(b.folder) - Number(a.folder) || a.name.localeCompare(b.name));
    return { path: dir, entries, total: entries.length, writable: true };
  });
  handle('editor.files', ({ path }) => ({ files: [...files.keys()].filter((p) => p.startsWith(`${path}/`) && !p.includes('/node_modules/')).map((p) => p.slice(path.length + 1)), left: 1 }));
  handle('editor.save', async ({ path, base, draft }, c) => {
    const text = await textOf(c);
    const f = files.get(path);
    if (f && base === '') throw fault('EDT-EXISTS', 'There is already a file with this name.', { data: { version: version(f) } });
    if (!f && base !== '') throw fault('EDT-02-E1', 'This file was deleted.', { data: { gone: true } });
    if (f && version(f) !== base) throw fault('EDT-02-E1', 'This file was changed.', { data: { version: version(f) } });
    if (f?.readOnly) throw fault('EDT-02-E2', 'This file belongs to root.', { status: 403 });
    const n: F = { ...f, text, at: at() };
    files.set(path, n);
    drafts.delete(draft);
    emit('file.saved', { kind: 'file', id: path, name: path }, { path });
    return { path, version: version(n), size: text.length, modifiedAt: n.at, created: !f };
  });
  handle('editor.slice', ({ path, at: from, bytes }) => {
    const f = need(path);
    const start = f.text.lastIndexOf('\n', Math.max(0, from - 1)) + 1;
    const text = f.text.slice(from === 0 ? 0 : start, start + bytes);
    return { text, from: from === 0 ? 0 : start, to: start + text.length, size: f.text.length, version: version(f), sum: 'x', writable: true, exact: true };
  });
  handle('editor.find', ({ path, text, at: from = 0, line }) => {
    const f = need(path);
    if (line) { const l = f.text.split('\n'); return line > l.length ? { found: false, at: 0, lines: l.length } : { found: true, at: l.slice(0, line - 1).join('\n').length + (line > 1 ? 1 : 0) }; }
    const i = f.text.toLowerCase().indexOf(text.toLowerCase(), from);
    return { found: i >= 0, at: Math.max(0, i) };
  });
  handle('editor.splice', async ({ path, from, to }, c) => {
    const f = need(path);
    f.text = f.text.slice(0, from) + (await textOf(c)) + f.text.slice(to);
    return { path, version: version(f), size: f.text.length, modifiedAt: at() };
  });
  handle('editor.drafts', () => [...drafts.values()].map(({ text, ...d }) => ({ ...d, size: text.length })));
  handle('editor.draft.store', async ({ body: _, ...d }, c) => {
    drafts.set(d.id, { ...d, updatedAt: at(), text: await textOf(c) });
    return { rev: d.rev };
  });
  handle('editor.draft.discard', ({ id }) => {
    const d = drafts.get(id);
    if (!d) throw fault('NOT-FOUND', 'This draft does not exist.', { status: 404 });
    d['discardedAt'] = at();
  });
  handle('editor.draft.restore', ({ id }) => void delete drafts.get(id)?.['discardedAt']);
  stream('editor.watch', (input: { files: { path: string; version: string }[] }, s) => {
    const w = { files: input.files, send: s.send };
    watching.add(w);
    return () => watching.delete(w);
  });
  // ---- FIL-13 ----
  const kept = new Map<string, { id: string; at: string; by: string; reason: string; size: number; version: string; text: string }[]>();
  const b64 = (t: string) => btoa(String.fromCharCode(...new TextEncoder().encode(t)));
  const known = (p: string) => (p.startsWith('/etc/nginx/') ? { checker: 'nginx', service: 'nginx.service', ...(p.endsWith('/nginx.conf') ? { package: 'nginx-common', beside: '/etc/nginx/conf.d/local.conf' } : {}) } : {});
  const write = (path: string, text: string, old: F | undefined, reason = '') => {
    if (old) kept.set(path, [{ id: `k${(kept.get(path)?.length ?? 0) + 1}`, at: at(), by: 'Robin', reason, size: old.text.length, version: version(old), text: old.text }, ...(kept.get(path) ?? [])]);
    const n: F = { text, at: at(), owner: 'root', readOnly: true };
    files.set(path, n);
    return { path, version: version(n), size: text.length, kept: '', ...known(path) };
  };
  handle('files.elevated.read', ({ path }) => {
    const f = files.get(path);
    if (!f) throw fault('FIL-GONE', 'This file was moved or deleted.', { status: 404 });
    return { path, content: b64(f.text), version: version(f), size: f.text.length, modifiedAt: f.at, mode: '0644', owner: f.owner ?? 'root', group: 'root', reasonNeeded: false, ...known(path) };
  });
  handle('files.elevated.save', ({ path, version: base, content, unchecked, reason }) => {
    const f = files.get(path);
    if (f && version(f) !== base) throw fault('FIL-13-E2', 'Somebody else changed this file a moment ago.', { status: 409, data: { version: version(f) } });
    const text = new TextDecoder().decode(Uint8Array.from(atob(content), (c) => c.charCodeAt(0)));
    const line = text.split('\n').findIndex((l) => l.includes('broken')) + 1;
    if (line && !unchecked) throw fault('FIL-13-E1', `The web server would not start with this file. Line ${line} is not closed.`, { status: 422, data: { line } });
    return { ...write(path, text, f, reason), checked: unchecked ? '' : 'nginx' };
  });
  handle('files.elevated.versions', ({ path }) => (kept.get(path) ?? []).map(({ text: _, ...v }) => v));
  handle('files.elevated.restore', ({ path, id, reason }) => write(path, kept.get(path)!.find((v) => v.id === id)!.text, files.get(path), reason));
  // ---- the project and its helpers ----
  const place = { path: root, project: 'p1', name: 'shop', root, trusted: false };
  const helper = { id: 'typescript', title: 'TypeScript', exts: ['ts', 'tsx', 'js'], installed: true, needMB: 400 };
  handle('editor.place', ({ path }) => (path === root ? place : { path, trusted: false }));
  handle('editor.trust', ({ trusted }) => Object.assign(place, { trusted }));
  handle('projects.trust', ({ trusted }) => void Object.assign(place, { trusted }));
  handle('editor.helpers', ({ path }) => ({ ...(path === root ? place : { path, trusted: false }), helpers: [helper], freeMB: 1500, totalMB: 4096, budgetMB: 375, ask: 'ask' }));
  handle('editor.helper.choose', () => place);
  handle('editor.helper.install', () => ({ id: 'j', state: 'succeeded' }));
  const symbols = () => [...files].flatMap(([p, f]) => f.text.split('\n').flatMap((text, i) => { const m = /(?:const|function|class) (\w+)/.exec(text); return m ? [{ name: m[1]!, kind: 'value', path: p.slice(root.length + 1), line: i + 1, col: text.indexOf(m[1]!), text }] : []; })).filter((s) => !s.path.startsWith('..'));
  handle('editor.symbols', ({ query }) => ({ symbols: symbols().filter((s) => s.name.includes(query)) }));
  handle('editor.define', ({ name }) => ({ symbols: symbols().filter((s) => s.name === name) }));
  handle('editor.outline', ({ path, text }) => ({ symbols: String(text).split('\n').flatMap((l, i) => (l.startsWith('#') ? [{ name: l.replace(/^#+ /, ''), kind: 'heading', path, line: i + 1, col: 0 }] : [])) }));
  stream('editor.search', ({ text, path }: { text: string; path: string }, s) => {
    const l = [...files].filter(([p, f]) => p.startsWith(`${path}/`) && !p.includes('/node_modules/') && !f.size).map(([p, f]) => ({ path: p.slice(path.length + 1), version: version(f), hits: f.text.split('\n').flatMap((x, i) => { const at = x.indexOf(text); return at < 0 ? [] : [{ line: i + 1, col: at, len: text.length, text: x, at }]; }) })).filter((f) => f.hits.length);
    s.send({ files: l, done: { searched: files.size, files: l.length, hits: l.reduce((n, f) => n + f.hits.length, 0), left: 1, large: 0, slow: [] } });
  });
  let undo = new Map<string, string>();
  handle('editor.replace', ({ path, text, with: put, files: chosen }) => {
    const [done, left]: [{ path: string; version: string }[], { path: string; why: string }[]] = [[], []];
    undo = new Map();
    for (const c of chosen as { path: string; version: string; skip: number[] }[]) {
      const p = `${path}/${c.path}`;
      const f = need(p);
      if (version(f) !== c.version) { left.push({ path: c.path, why: 'changed' }); continue; }
      undo.set(p, f.text);
      let n = -1;
      f.text = f.text.split('\n').map((l) => (l.includes(text) && !c.skip.includes(++n) ? l.replace(text, put) : l)).join('\n');
      done.push({ path: c.path, version: version(f) });
    }
    return { point: done.length ? 'pt1' : undefined, files: done, hits: done.length, kept: left };
  });
  handle('editor.replace.undo', () => { const l = [...undo]; for (const [p, x] of l) need(p).text = x; undo = new Map(); return { files: l.map(([p]) => ({ path: p.slice(root.length + 1), version: 'v' })), hits: l.length, kept: [] }; });
  handle('editor.replacements', () => ({ points: undo.size ? [{ id: 'pt1', at: at(), find: 'old', with: 'new', files: [...undo] }] : [] }));
  handle('editor.apply', ({ files: l }) => ({ point: 'pt2', files: l.map((f: { path: string }) => ({ path: f.path, version: 'v' })), hits: 1, kept: [] }));
  handle('editor.check', ({ file }) => ({ problems: [{ path: file || 'src/server.ts', line: 3, col: 1, severity: 'warning', message: 'Unexpected console statement.', code: 'no-console', source: 'ESLint' }], ran: ['ESLint'], missing: ['Ruff'], failed: [] }));
  handle('editor.output.read', () => ({ problems: [{ path: 'src/app.ts', line: 12, col: 7, severity: 'error', message: 'Type is not a number.', source: 'TypeScript' }], ran: [], missing: [], failed: [] }));
  handle('editor.format', ({ file, text, tool }) => {
    if (!place.trusted) throw fault('EDT-NOT-TRUSTED', 'This folder is not trusted, so nothing of it is run.', { status: 403 });
    if (!/\.[jt]s$/.test(file)) return { tool: '', text, range: 'all', choices: [] };
    if (!tool) return { tool: '', text, range: 'all', choices: ['Prettier', 'Biome'] };
    if (text.includes('broken')) throw fault('EDT-08-E1', 'The file cannot be formatted, because line 1 is incomplete.', { status: 422, data: { line: 1 } });
    return { tool, text: text.replace(/ +$/gm, '').replaceAll("'", '"').trimEnd() + '\n', range: 'all', choices: [] };
  });
  handle('editor.desktop', ({ path }) => ({ account: 'robin', host: 'shop.example.com', port: 22, path, name: 'Shop', ssh: 'open' }));
  handle('editor.picture', () => ({ type: 'image/png', data: 'iVBORw0KGgo=' }));
  // ---- how it looks ----
  const style: { mine: Record<string, unknown>; here: Record<string, unknown> } = { mine: {}, here: {} };
  handle('editor.style', ({ path }) => ({ mine: { ...style.mine }, here: path ? { ...style.here } : {}, ...(path ? { root: path } : {}) }));
  handle('editor.style.save', ({ path, here, values }) => {
    const o = here ? style.here : style.mine;
    for (const [k, v] of Object.entries(values as object)) if (v === null) delete o[k]; else o[k] = v;
    return { mine: { ...style.mine }, here: path ? { ...style.here } : {}, ...(path ? { root: path } : {}) };
  });
  // ---- tasks ----
  const states = new Map<string, Record<string, unknown>>();
  const tasks = [{ id: 't1', name: 'test', command: 'npm run test', does: 'tsc', from: 'package.json', group: 'test' }, { id: 't2', name: 'start', command: 'node src/server.ts', from: 'own', group: 'start', server: true }];
  const written = { lines: [{ n: 1, at: 0, s: 'err', t: 'src/app.ts(12,7): error TS2322' }], problems: [{ path: 'src/app.ts', line: 12, col: 7, severity: 'error', message: 'Type is not a number.', code: 'TS2322', source: 'TypeScript' }] };
  const followers = new Set<{ task: string; send(d: unknown): void }>();
  handle('editor.tasks', () => ({ tasks, states: [...states.values()], trusted: place.trusted, missing: [] }));
  handle('editor.task.start', ({ project, task }) => {
    const s = { project, task, name: tasks.find((x) => x.id === task)!.name, phase: 'ended', reason: 'failed', code: 2, ports: [], startedAt: at(), endedAt: at() };
    states.set(task, s);
    for (const f of followers) if (f.task === task) f.send({ ...written, state: s });
    return { id: 'job', state: 'succeeded' };
  });
  handle('editor.task.stop', ({ task }) => states.get(task));
  handle('editor.task.save', () => ({ tasks, states: [], trusted: place.trusted, missing: [] }));
  handle('editor.task.remove', () => ({ tasks, states: [], trusted: place.trusted, missing: [] }));
  stream('editor.task.follow', ({ task }: { task: string }, s) => {
    const f = { task, send: s.send };
    followers.add(f);
    s.send({ ...(states.has(task) ? written : { lines: [], problems: [] }), state: states.get(task) });
    return () => followers.delete(f);
  });
  stream('editor.task.changes', () => {});
  /** Somebody else changes or deletes a file; for tests and for trying it out. */
  const outside = (path: string, text: string | null) => {
    if (text === null) files.delete(path);
    else files.set(path, { ...files.get(path), text, at: at() });
    for (const w of watching) if (w.files.some((x) => x.path === path)) w.send(text === null ? { path, gone: true } : { path, version: version(files.get(path)!), writable: true });
  };
  Object.assign(globalThis, { mockFiles: { outside, text: (p: string) => files.get(p)?.text, drafts } });
});
