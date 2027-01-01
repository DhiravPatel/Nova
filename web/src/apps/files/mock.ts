import { defineMock, fault, type MockStream } from '@/mock';
import type { NovaFault } from '@/sdk';
import { baseOf, compareEntries, inside, join, parentOf } from './names.ts';
import type { ArchiveLook, Compressed, Conflict, Entry, Extracted, Favourite, FolderMessage, Label, Marks, PageOf, Properties, Recent, RightsDone, RightsIn, RightsPlan, SearchHit, TrashEntry } from './types.ts';

/** A small file system in memory. It knows the shapes of docs/api-files.md, not the rules of Linux. */
interface Node { entry: Entry; text?: string }

export default defineMock(({ handle, stream, emit, job }) => {
  const all = new Map<string, Node>();
  let clock = Date.parse('2026-12-20T10:00:00Z');
  let ids = 0;
  const put = (path: string, more: Partial<Entry> = {}, text = '') => {
    clock += 3_600_000 / 4;
    const kind = more.kind ?? 'file';
    all.set(path, { text, entry: { name: baseOf(path), kind, size: kind === 'folder' ? 4096 : text.length, modifiedAt: new Date(clock).toISOString(), mode: kind === 'folder' ? '0755' : '0644', owner: 'robin', group: 'robin', version: `v${++ids}`, ...more } });
  };
  const dir = (path: string, more: Partial<Entry> = {}) => put(path, { kind: 'folder', ...more });
  for (const p of ['/etc', '/srv', '/var', '/usr', '/home']) dir(p, { owner: 'root', group: 'root', protected: true });
  dir('/', { owner: 'root', group: 'root', protected: true });
  dir('/root', { owner: 'root', group: 'root', mode: '0700', locked: true, protected: true });
  dir('/home/robin');
  dir('/home/robin/shop');
  dir('/home/robin/shop/node_modules');
  dir('/home/robin/shop/src');
  dir('/home/robin/photos');
  dir('/home/robin/empty');
  put('/home/robin/shop/src/main.ts', {}, "import { start } from './server';\n\nstart(3000);\n");
  put('/home/robin/shop/package.json', {}, '{\n  "name": "shop",\n  "version": "1.4.0"\n}\n');
  put('/home/robin/shop/README.md', {}, '# Shop\n\nSells things.\n');
  put('/home/robin/shop/.env', { mode: '0600' }, 'DATABASE_URL=postgres://shop\nSTRIPE_KEY=sk_live_1\n');
  put('/home/robin/shop/app.log', { size: 48_000_000 }, '12:00:01 GET / 200\n12:00:02 GET /cart 200\n');
  put('/home/robin/shop/current', { kind: 'link', target: 'releases/14', targetKind: undefined });
  put('/home/robin/dump-2026-12.sql.gz', { size: 2_340_000_000 });
  put('/home/robin/notes.txt', {}, 'Remember the certificate.\n');
  put('/home/robin/old\0ff name.txt', {}, 'A name with a byte that has no meaning.\n');
  put('/home/robin/nothing.txt', {}, '');
  for (let i = 1; i <= 12; i++) put(`/home/robin/photos/photo-${i}.jpg`, { size: 400_000 + i * 1000 });
  dir('/srv/website', { owner: 'deploy' });
  put('/srv/website/data.db', { size: 480_000 });
  dir('/home/robin/many');
  for (let i = 1; i <= 3000; i++) put(`/home/robin/many/record-${i}.json`, { size: i * 10 }, '{}');

  let trash: { e: TrashEntry; nodes: [string, Node][] }[] = [];
  const undos = new Map<string, { kind: string; title: string; count: number; at: string; back: () => void }>();
  const disk = { free: 9_400_000_000, total: 64_000_000_000, type: 'ext4', percent: 85.3 };
  const watchers = new Set<{ path: string; hidden: boolean; s: MockStream }>();
  const under = (path: string) => [...all].filter(([p]) => inside(p, path));
  const kids = (path: string) => [...all].filter(([p]) => p !== '/' && parentOf(p) === path).map(([, n]) => n.entry);
  const tell = (path: string, put: Entry[], gone: string[]) => watchers.forEach((w) => {
    if (w.path === path) w.s.send({ changes: { put: put.filter((e) => w.hidden || !e.name.startsWith('.')), gone } } satisfies FolderMessage);
  });
  const need = (path: string): Node => {
    const n = all.get(path);
    if (n) return n;
    let parent = parentOf(path);
    while (!all.has(parent)) parent = parentOf(parent);
    throw fault('FIL-01-E2', 'This folder was moved or deleted.', { status: 404, data: { parent } });
  };
  const back = (kind: string, title: string, count: number, fn: () => void) => {
    const id = `undo-${++ids}`;
    undos.set(id, { kind, title, count, at: new Date().toISOString(), back: fn });
    return id;
  };
  const take = (path: string) => {
    const nodes = under(path);
    nodes.forEach(([p]) => all.delete(p));
    tell(parentOf(path), [], [baseOf(path)]);
    return nodes;
  };
  const give = (nodes: [string, Node][], from: string, to: string) => {
    for (const [p, n] of nodes) {
      const q = to + p.slice(from.length);
      all.set(q, { ...n, entry: { ...n.entry, name: baseOf(q) } });
    }
    tell(parentOf(to), [all.get(to)!.entry], []);
  };
  const guard = (paths: string[]) => paths.forEach((p) => {
    if (need(p).entry.protected) throw fault('FIL-PROTECTED', `“${baseOf(p)}” is needed by Linux and stays.`, { status: 403 });
  });

  const page = (i: { path: string; hidden?: boolean; filter?: string; foldersOnly?: boolean; limit?: number; after?: { name: string }; sort?: 'name'; descending?: boolean; mixed?: boolean }): PageOf => {
    const at = need(i.path);
    if (at.entry.locked) throw fault('FIL-01-E1', 'This folder belongs to root. Your Linux account may not open it.', { status: 403, next: 'Ask an administrator to add your account to its group.', data: { owner: 'root', group: 'root', mode: '0700' } });
    const every = kids(i.path);
    const fit = every.filter((e) => (i.hidden || !e.name.startsWith('.')) && (!i.foldersOnly || e.kind === 'folder') && e.name.toLowerCase().includes((i.filter ?? '').toLowerCase()))
      .sort(compareEntries({ sort: i.sort ?? 'name', descending: !!i.descending, mixed: !!i.mixed }));
    const from = i.after ? fit.findIndex((e) => e.name === i.after!.name) + 1 : 0;
    const entries = fit.slice(from, from + (i.limit ?? 1000));
    const more = from + entries.length < fit.length;
    return { path: i.path, entries, next: more ? { name: entries.at(-1)!.name } : undefined, total: fit.length, hiddenCount: i.hidden ? 0 : every.filter((e) => e.name.startsWith('.')).length, owner: at.entry.owner, group: at.entry.group, mode: at.entry.mode, writable: at.entry.owner === 'robin', disk };
  };
  handle('files.list', page);
  stream('files.folder', (i, s) => {
    try {
      s.send({ page: page(i) });
    } catch (e) {
      const { code, message, status, next, data } = e as NovaFault;
      return s.end({ code, message, status, next, data });
    }
    const w = { path: i.path, hidden: !!i.hidden, s };
    watchers.add(w);
    return () => void watchers.delete(w);
  });
  handle('files.places', () => [{ path: '/home/robin', kind: 'home', disk }, { path: '/', kind: 'root', disk }]);
  const prefs: Record<string, unknown> = { hidden: false };
  handle('files.prefs', () => prefs);
  handle('files.prefs.set', ({ kind, hidden, two, ...p }) => {
    if (hidden !== undefined) prefs.hidden = hidden;
    else if (two !== undefined) prefs.two = two;
    else prefs[kind] = p;
  });

  const measure = (paths: string[]) => {
    const l = paths.flatMap(under);
    const files = l.filter(([, n]) => n.entry.kind !== 'folder');
    const bytes = files.reduce((n, [, f]) => n + f.entry.size, 0);
    return {
      files: files.length, folders: l.length - files.length, bytes, used: bytes,
      largest: files.map(([path, n]) => ({ path, size: n.entry.size })).sort((a, b) => b.size - a.size).slice(0, 3),
      mounts: [], secrets: files.filter(([p]) => baseOf(p) === '.env').map(([p]) => p), heavy: l.filter(([p]) => baseOf(p) === 'node_modules').map(([path]) => ({ path, size: 210_000_000 })),
      unreadable: [], openBy: paths.some((p) => baseOf(p) === 'app.log') ? [{ pid: 4711, name: 'node', path: '/home/robin/shop/app.log' }] : [], protected: [],
    };
  };
  handle('files.measure', ({ paths }) => measure(paths));
  const preview = ({ path }: { path: string }, open: boolean) => {
    const { entry: e, text = '' } = need(path);
    const base = { ...e, type: 'text/plain' };
    if (e.kind === 'folder') return { ...base, is: 'folder' };
    if (e.kind !== 'file') return { ...base, is: 'special' };
    if (/\.jpg$/.test(path)) return { ...base, is: 'image', type: 'image/jpeg' };
    if (/\.gz$/.test(path)) return { ...base, is: 'archive', type: 'tar.gz', items: [{ name: 'dump.sql', size: 9e9 }, { name: '../evil', size: 3, unsafe: true }] };
    if (!e.size) return { ...base, is: 'empty' };
    if (baseOf(path) === '.env' && !open) return { ...base, is: 'secret', encoding: 'utf-8', certain: true, text: text.replace(/=.*/g, '=••••••••') };
    return { ...base, is: 'text', encoding: 'utf-8', certain: true, text, end: text.length, more: text.length < e.size };
  };
  handle('files.preview', (i) => preview(i, false));
  handle('files.reveal', (i) => preview(i, true));
  stream('files.follow', (_, s) => {
    let n = 0;
    const t = setInterval(() => s.send({ text: `12:00:${String(3 + ++n % 57).padStart(2, '0')} GET / 200\n`, size: 48_000_000 + n * 19 }), 900);
    return () => clearInterval(t);
  });

  handle('files.create', ({ folder, name, kind }) => {
    const path = join(folder, name);
    const there = all.get(path);
    if (there) throw fault('FIL-03-E1', `There is already a ${there.entry.kind} called "${name}".`, { data: { field: 'name', name } });
    if (kind === 'folder') dir(path);
    else put(path, {}, kind === 'template' ? '# Project name\n' : '');
    const { entry } = all.get(path)!;
    tell(folder, [entry], []);
    return { path, kind, hidden: name.startsWith('.'), entry, undo: back('create', name, 1, () => void take(path)) };
  });
  handle('files.rename.plan', ({ folder, names, pattern: p }) => {
    let n = p.start ?? 1;
    const seen = new Set<string>();
    return (names as string[]).map((from) => {
      const dot = p.keepEnding ? from.lastIndexOf('.') : -1;
      const [stem, end] = dot > 0 ? [from.slice(0, dot), from.slice(dot)] : [from, ''];
      const changed = p.mode === 'replace' ? (p.find ? stem.replaceAll(p.find, p.with) : stem) : p.mode === 'text' ? (p.behind ? stem + p.text : p.text + stem) : p.mode === 'counter' ? p.text + String(n++).padStart(p.digits, '0') : `2026-12-20 ${stem}`;
      const to = changed + end;
      const problem = to === from ? 'same' : !to ? 'invalid' : seen.has(to) ? 'duplicate' : !names.includes(to) && all.has(join(folder, to)) ? 'taken' : undefined;
      seen.add(to);
      return { from, to, problem, suggestion: problem === 'duplicate' || problem === 'taken' ? `${changed} (${seen.size})${end}` : undefined, inUse: from === 'app.log' ? 'node' : undefined };
    });
  });
  const move = (folder: string, items: { from: string; to: string }[]) => {
    const l = items.map((i) => ({ i, nodes: take(join(folder, i.from)) }));
    l.forEach(({ i, nodes }) => give(nodes, join(folder, i.from), join(folder, i.to)));
  };
  handle('files.rename', ({ folder, items }: { folder: string; items: { from: string; to: string }[] }) => {
    guard(items.map((i) => join(folder, i.from)));
    move(folder, items);
    emit('file.renamed', { kind: 'file', id: join(folder, items[0]!.to) });
    return { count: items.length, undo: back('rename', items[0]!.from, items.length, () => move(folder, items.map((i) => ({ from: i.to, to: i.from })))) };
  });

  const plan = ({ paths, to, move: m }: { paths: string[]; to: string; move: boolean }) => {
    need(to);
    for (const p of paths) if (all.get(p)?.entry.kind === 'folder' && inside(to, p)) throw fault('FIL-INTO-ITSELF', `“${baseOf(p)}” cannot be put into itself.`, { next: 'Choose a folder outside of it.' });
    const conflicts = paths.flatMap((p): Conflict[] => {
      const was = all.get(join(to, baseOf(p)))?.entry;
      const e = need(p).entry;
      return was ? [{ name: e.name, kind: e.kind, exists: was.kind, size: e.size, existsSize: was.size, existsModifiedAt: was.modifiedAt }] : [];
    });
    const x = measure(paths);
    return { conflicts, instant: m, files: x.files, bytes: x.bytes, free: disk.free };
  };
  handle('files.transfer.plan', plan);
  const run = (kind: string, title: string, object: { kind: string; id: string; name: string }, result: () => unknown) => {
    const id = `job-${++ids}`;
    setTimeout(() => job({ id, state: 'succeeded', done: 100, result: result(), endedAt: new Date().toISOString() }), 30);
    return job({ id, kind, title, feature: 'FIL-07', object, total: 100, unit: 'files' });
  };
  handle('files.transfer', (i: { paths: string[]; to: string; move: boolean; conflict?: string }) => {
    const p = plan(i);
    if (p.conflicts.length && !i.conflict) throw fault('FIL-NAMES-TAKEN', 'Some of these names are already in use here.', { data: { count: p.conflicts.length, conflicts: p.conflicts } });
    return run('files.transfer', `${i.move ? 'Move' : 'Copy'} ${i.paths.length} items`, { kind: 'folder', id: i.to, name: baseOf(i.to) }, () => {
      const made: [string, string][] = [];
      const skipped: string[] = [];
      for (const from of i.paths) {
        let name = baseOf(from);
        if (all.has(join(i.to, name))) {
          if (i.conflict === 'skip') { skipped.push(name); continue; }
          if (i.conflict === 'keepBoth') name = name.replace(/(\.[^.]*)?$/, ' (2)$1');
        }
        const nodes = i.move ? take(from) : under(from);
        give(nodes, from, join(i.to, name));
        made.push([from, join(i.to, name)]);
      }
      const undo = made.length ? back(i.move ? 'move' : 'copy', baseOf(made[0]![1]), made.length, () => made.forEach(([from, to]) => { const n = take(to); if (i.move) give(n, to, from); })) : undefined;
      emit('file.moved', { kind: 'file', id: i.to });
      return { items: made.length, files: made.length, bytes: 0, skipped, left: [], leftCount: 0, new: made.map((m) => m[1]), undo };
    });
  });
  handle('files.transfer.unfinished', () => []);
  handle('files.transfer.continue', () => { throw fault('FIL-NO-TRANSFER', 'This copy is already finished or removed.', { status: 404 }); });
  handle('files.transfer.discard', () => ({}));

  const bin = (path: string) => {
    const e = need(path).entry;
    const id = `t${++ids}`;
    const size = measure([path]).bytes;
    trash.push({ e: { id, root: '/home/robin/.local/share/Trash', path, kind: e.kind, size, owner: e.owner, group: e.group, mode: e.mode, deletedAt: new Date().toISOString() }, nodes: take(path) });
    return trash.at(-1)!;
  };
  const putBack = (list: typeof trash, to?: string) => list.map((x) => {
    const target = to ? join(to, baseOf(x.e.path)) : x.e.path;
    trash = trash.filter((y) => y !== x);
    give(x.nodes, x.e.path, target);
    return target;
  });
  handle('files.trash', ({ paths }) => {
    guard(paths);
    const l = (paths as string[]).map(bin);
    emit('file.trashed', { kind: 'file', id: paths[0] });
    return { entries: l.map((x) => x.e), left: [], openBy: measure([]).openBy, undo: back('trash', baseOf(paths[0]), l.length, () => void putBack(l)) };
  });
  handle('files.trash.list', () => ({ entries: trash.map((x) => x.e), roots: [{ root: '/home/robin/.local/share/Trash', bytes: 0, disk }], keepDays: 30, percent: 10 }));
  handle('files.trash.restore', ({ entries, to, createFolder, conflict }) => {
    const l = trash.filter((x) => entries.some((r: { id: string }) => r.id === x.e.id));
    if (!to && l.some((x) => !all.has(parentOf(x.e.path)))) {
      if (!createFolder) throw fault('FIL-08-E2', 'The folder this came from is gone.', { data: { folders: l.map((x) => parentOf(x.e.path)) } });
      l.forEach((x) => { if (!all.has(parentOf(x.e.path))) dir(parentOf(x.e.path)); });
    }
    if (!conflict && l.some((x) => all.has(to ? join(to, baseOf(x.e.path)) : x.e.path))) throw fault('FIL-NAMES-TAKEN', 'Some of these names are already in use here.');
    const paths = putBack(l, to);
    emit('file.created', { kind: 'file', id: paths[0]! });
    return { paths, items: [], left: [], undo: back('restore', baseOf(paths[0]!), paths.length, () => paths.forEach(bin)) };
  });
  handle('files.trash.empty', ({ entries }, c) => {
    c.confirm('Destroy', 'trash');
    c.fresh();
    const gone = trash.filter((x) => !entries || entries.some((r: { id: string }) => r.id === x.e.id));
    return run('files.delete', 'Empty the trash', { kind: 'trash', id: 'trash', name: 'trash' }, () => {
      trash = trash.filter((x) => !gone.includes(x));
      emit('file.deleted', { kind: 'trash', id: 'trash' });
      return { files: gone.length, freed: gone.reduce((n, x) => n + x.e.size, 0), gone: [], left: [], leftCount: 0, mounts: [] };
    });
  });
  handle('files.delete', ({ paths }, c) => {
    guard(paths);
    c.confirm('Destroy', paths.length === 1 ? baseOf(paths[0]) : baseOf(parentOf(paths[0])));
    c.fresh();
    return run('files.delete', 'Delete permanently', { kind: 'file', id: paths[0], name: baseOf(paths[0]) }, () => {
      const m = measure(paths);
      (paths as string[]).forEach(take);
      emit('file.deleted', { kind: 'file', id: paths[0] });
      return { files: m.files, freed: m.used, gone: paths, left: [], leftCount: 0, mounts: [] };
    });
  });
  handle('files.undo.list', () => [...undos].map(([id, { back: _, ...u }]) => ({ id, ...u })).reverse());
  handle('files.undo', ({ id }) => {
    const u = undos.get(id);
    if (!u) throw fault('FIL-UNDONE', 'This was already taken back, or its time is over.', { status: 404 });
    undos.delete(id);
    u.back();
    emit('file.moved', { kind: 'file', id: '' });
    return { kind: u.kind, done: u.count, left: [] };
  });

  handle('files.upload.check', ({ folder, paths }) => ({ conflicts: paths.filter((p: string) => all.has(join(folder, p))), free: disk.free }));
  const ups = new Map<string, { folder: string; done: Map<string, string>; files: number; bytes: number; conflict: string }>();
  handle('files.upload.begin', ({ folder, files, bytes, conflict }) => {
    const id = `up-${++ids}`;
    ups.set(id, { folder, done: new Map(), files, bytes, conflict });
    return { id, pieceSize: 8 << 20, job: job({ id: `job-${id}`, kind: 'files.upload', title: `Upload ${files} files`, feature: 'FIL-04', object: { kind: 'folder', id: folder, name: baseOf(folder) }, total: bytes, unit: 'bytes' }) };
  });
  const upOf = (id: string) => {
    const u = ups.get(id);
    if (!u) throw fault('FIL-NO-UPLOAD', 'This upload is finished, was stopped, or is older than 24 hours.', { status: 404 });
    return u;
  };
  handle('files.upload.state', ({ upload, paths }) => paths.map((path: string) => ({ path, state: upOf(upload).done.has(path) ? 'done' : 'none' })));
  const arrive = (upload: string, path: string, size: number, folder = false) => {
    const u = upOf(upload);
    const parts = path.split('/');
    for (let n = 1; n < parts.length; n++) {
      const d = join(u.folder, parts.slice(0, n).join('/'));
      if (!all.has(d)) { dir(d); tell(parentOf(d), [all.get(d)!.entry], []); }
    }
    let target = join(u.folder, path);
    if (all.has(target)) {
      if (u.conflict === 'skip') return u.done.set(path, ''), 'skipped';
      if (u.conflict === 'keepBoth') target = target.replace(/(\.[^.]*)?$/, ' (2)$1');
    }
    if (folder) dir(target); else put(target, { size });
    tell(parentOf(target), [all.get(target)!.entry], []);
    u.done.set(path, target);
    return 'done';
  };
  handle('files.upload.pack', async ({ upload }, c) => {
    // The body itself; a copy of it is not possible in every browser.
    const { body } = c.server.log.findLast((l) => l.action === c.action)!.input as { body: Blob };
    const b = await body.arrayBuffer();
    const files: { path: string; size: number; state: string }[] = [];
    for (let at = 0; at < b.byteLength;) {
      const n = new DataView(b).getUint32(at);
      const h = JSON.parse(new TextDecoder().decode(new Uint8Array(b, at + 4, n))) as { path: string; size: number; folder?: boolean };
      files.push({ path: h.path, size: h.size, state: arrive(upload, h.path, h.size, h.folder) });
      at += 4 + n + h.size;
    }
    return { files };
  });
  handle('files.upload.piece', ({ index }) => ({ index }));
  handle('files.upload.finish', ({ upload, path, size }) => ({ path, size, state: arrive(upload, path, size) }));
  handle('files.upload.end', ({ upload }) => {
    const u = upOf(upload);
    ups.delete(upload);
    const paths = [...u.done.values()].filter(Boolean);
    job({ id: `job-${upload}`, state: 'succeeded', done: u.bytes, endedAt: new Date().toISOString() });
    return { folder: u.folder, files: paths.length, bytes: u.bytes, skipped: u.files - paths.length, paths, undo: paths.length ? back('upload', baseOf(paths[0]!), paths.length, () => paths.forEach(take)) : undefined };
  });
  handle('files.upload.cancel', ({ upload }) => {
    ups.delete(upload);
    job({ id: `job-${upload}`, state: 'stopped' });
  });

  // FIL-10
  stream('files.search', (i, s) => {
    const text = String(i.text ?? '').toLowerCase();
    const inc = (i.include ?? []) as string[];
    const counts: Record<string, number> = {};
    const skipped: { path: string; why: string }[] = [];
    const skip = (path: string, why: string) => { counts[why] = (counts[why] ?? 0) + 1; skipped.push({ path, why }); };
    let files = 0;
    const hits = under(i.path).flatMap(([p, n]): SearchHit[] => {
      if (p === i.path) return [];
      if (n.entry.locked) return skip(p, 'access'), [];
      if (baseOf(p) === 'node_modules' && !inc.includes('dependencies')) return skip(p, 'dependencies'), [];
      files++;
      if (i.minSize && n.entry.size < i.minSize) return [];
      if (i.kinds?.length && !(i.kinds as string[]).includes(n.entry.kind === 'folder' ? 'folder' : 'code')) return [];
      const inName = baseOf(p).toLowerCase().includes(text);
      const all = (n.text ?? '').split('\n');
      const lines = !i.inside || !text ? [] : all.flatMap((l, k) => {
        const at = l.toLowerCase().indexOf(text);
        return at < 0 ? [] : [{ line: k + 1, col: at + 1, text: l, from: at, to: at + text.length, before: all[k - 1], after: all[k + 1] }];
      });
      if (baseOf(p) === '.env' && lines.length) return [{ path: p, kind: 'file', size: n.entry.size, modifiedAt: n.entry.modifiedAt, secret: true }];
      return inName || lines.length ? [{ path: p, kind: n.entry.kind, size: n.entry.size, modifiedAt: n.entry.modifiedAt, inName, lines, count: lines.length }] : [];
    });
    s.send({ hits: hits.slice(0, 200) });
    s.send({ state: { files, found: hits.length } });
    const x = setTimeout(() => { s.send({ end: { files, found: hits.length, skipped, counts } }); s.end(); }, text === 'slow' ? 60_000 : 5);
    return () => clearTimeout(x);
  });

  // FIL-14
  handle('files.stat', ({ path }) => {
    const e = need(path).entry;
    return { ...e, path, real: path, used: path === '/home/robin/shop/app.log' ? 4096 : e.size, links: 1, disk, openBy: measure([path]).openBy, lists: [] } satisfies Properties;
  });
  stream('files.size', ({ path }, s) => {
    const m = measure([path]);
    s.send({ files: m.files, folders: m.folders, bytes: m.bytes, used: m.used, unread: 0, mounts: 0, done: true, at: new Date().toISOString() });
    s.end();
  });
  stream('files.checksum', ({ path, kinds }, s) => {
    const e = need(path).entry;
    const length = { sha256: 64, sha384: 96, sha512: 128, sha1: 40, md5: 32 } as Record<string, number>;
    s.send({ done: e.size, total: e.size, sums: Object.fromEntries((kinds as string[]).map((k) => [k, 'ab'.repeat(length[k]! / 2)])) });
    s.end();
  });

  // FIL-11
  const accounts = { accounts: ['robin', 'deploy', 'www-data', 'root'], groups: ['robin', 'www-data', 'docker', 'root'], myGroups: ['robin', 'www-data'] };
  const earlier = new Map<string, { at: string; paths: string[]; old: [string, string, string, string][]; raised: boolean }>();
  handle('files.owners', () => accounts);
  const rightsOf = (i: RightsIn) => {
    const l = i.inside ? i.paths.flatMap(under) : i.paths.map((p): [string, Node] => [p, need(p)]);
    const set = (n: Node) => {
      const b = n.entry.kind === 'folder' ? i.folder : i.file;
      const now = parseInt(n.entry.mode, 8);
      return b ? (now & ~parseInt(b.mask, 8)) | parseInt(b.mode, 8) : now;
    };
    return { l, set };
  };
  handle('files.rights.plan', (i: RightsIn & { account?: string }): RightsPlan => {
    const { l, set } = rightsOf(i);
    const first = need(i.paths[0]!).entry;
    const m = parseInt(first.mode, 8);
    const at = (account: string) => (account === first.owner ? 6 : accounts.myGroups.includes(first.group) && account === first.group ? 3 : 0);
    const all = ['www-data', ...(i.account && i.account !== 'www-data' ? [i.account] : [])];
    return {
      files: l.filter(([, n]) => n.entry.kind !== 'folder').length, folders: l.filter(([, n]) => n.entry.kind === 'folder').length, foreign: l.filter(([, n]) => n.entry.owner !== 'robin').length,
      everybody: l.some(([, n]) => (set(n) & 2) !== 0) && (i.file || i.folder) ? true : undefined, keys: [], myGroups: accounts.myGroups,
      access: all.map((a) => ({ account: a, why: 'others', read: !!(m >> at(a) & 4), change: !!(m >> at(a) & 2), run: !!(m >> at(a) & 1), webServer: a === 'www-data' || undefined })),
      advice: all.flatMap((a) => (['read', 'write'] as const).map((purpose) => ({
        purpose, account: a, already: !!(m >> at(a) & (purpose === 'read' ? 4 : 2)) || undefined, group: a,
        file: purpose === 'read' ? { mode: '0040', mask: '0040' } : { mode: '0060', mask: '0060' }, folder: purpose === 'read' ? { mode: '0050', mask: '0050' } : { mode: '2070', mask: '2070' },
      }))),
    };
  });
  const setRights = (raised: boolean) => (i: RightsIn) => run('files.rights', `Change permissions of “${baseOf(i.paths[0]!)}”`, { kind: 'file', id: i.paths[0]!, name: baseOf(i.paths[0]!) }, () => {
    const { l, set } = rightsOf(i);
    const old = l.map(([p, n]): [string, string, string, string] => [p, n.entry.mode, n.entry.owner, n.entry.group]);
    for (const [p, n] of l) {
      n.entry = { ...n.entry, mode: (set(n) & 0o7777).toString(8).padStart(4, '0'), owner: i.owner || n.entry.owner, group: i.group || n.entry.group };
      tell(parentOf(p), [n.entry], []);
    }
    const id = `rights-${++ids}`;
    earlier.set(id, { at: new Date().toISOString(), paths: i.paths, old, raised });
    emit('file.permissions-changed', { kind: 'file', id: i.paths[0]! });
    return { changed: l.length, same: 0, left: [], leftCount: 0, keys: [], back: id, raised } satisfies RightsDone;
  });
  handle('files.rights', (i: RightsIn) => {
    if (rightsOf(i).l.some(([, n]) => n.entry.owner !== 'robin')) throw fault('FIL-NOT-YOURS', 'This item belongs to another account.', { status: 403 });
    return setRights(false)(i);
  });
  handle('files.rights.raised', (i: RightsIn, c) => {
    c.confirm('Disrupt', i.paths.length === 1 ? baseOf(i.paths[0]!) : baseOf(parentOf(i.paths[0]!)));
    c.fresh();
    return setRights(true)(i);
  });
  handle('files.rights.history', () => [...earlier].map(([id, e]) => ({ id, at: e.at, paths: e.paths, count: e.old.length, raised: e.raised || undefined })).reverse());
  const restoreRights = ({ id }: { id: string }) => {
    const e = earlier.get(id);
    if (!e) throw fault('FIL-UNDONE', 'This was already taken back, or its time is over.', { status: 404 });
    earlier.delete(id);
    return run('files.rights', 'Restore permissions', { kind: 'file', id: e.paths[0]!, name: baseOf(e.paths[0]!) }, () => {
      for (const [p, mode, owner, group] of e.old) { const n = all.get(p); if (n) { n.entry = { ...n.entry, mode, owner, group }; tell(parentOf(p), [n.entry], []); } }
      return { changed: e.old.length, same: 0, left: [], leftCount: 0, keys: [] };
    });
  };
  handle('files.rights.back', restoreRights);
  handle('files.rights.raised.back', (i, c) => { c.fresh(); return restoreRights(i); });

  // FIL-12
  const look = (path: string): ArchiveLook => {
    need(path);
    const big = /bomb/.test(path);
    return {
      type: 'tar.gz', items: [{ name: 'site/index.html', size: 1200 }, { name: 'site/logo.svg', size: 800 }, { name: '../evil', size: 3, unsafe: true }], files: 2, folders: 1, bytes: big ? 900e9 : 2000, packed: 900, free: disk.free,
      suspicious: big || undefined, password: /locked/.test(path) || undefined, encoding: 'utf-8', unsafe: ['../evil'], unsafeCount: 1, folder: baseOf(path).replace(/\.(tar\.)?\w+$/, ''),
    };
  };
  dir('/srv/downloads');
  put('/srv/downloads/theme.tar.gz', { size: 900 });
  handle('files.archive.look', ({ path }) => look(path));
  handle('files.extract', (i) => {
    const a = look(i.path);
    return run('files.extract', `Extract “${baseOf(i.path)}”`, { kind: 'file', id: i.path, name: baseOf(i.path) }, () => {
      if (a.password && i.password !== 'right') throw fault('FIL-12-E2', 'This archive needs a password.');
      const target = i.here ? i.to : join(i.to, a.folder);
      if (!i.here) dir(target);
      const wanted = a.items.filter((x) => !x.unsafe && (!i.only || i.only.includes(x.name)));
      wanted.forEach((x) => put(join(target, baseOf(x.name)), { size: x.size }));
      tell(i.to, [all.get(i.here ? join(target, baseOf(wanted[0]!.name)) : target)!.entry], []);
      emit('archive.extracted', { kind: 'file', id: i.path });
      return { target, new: [target], files: wanted.length, bytes: 2000, outside: i.only ? [] : ['../evil'], outsideCount: i.only ? 0 : 1, left: [], leftCount: 0, undo: back('extract', baseOf(i.path), 1, () => void take(target)) } satisfies Extracted;
    });
  });
  handle('files.compress', (i) => run('files.compress', `Compress ${i.paths.length} items`, { kind: 'folder', id: i.to, name: baseOf(i.to) }, () => {
    const path = join(i.to, i.name);
    const m = measure(i.paths);
    put(path, { size: Math.round(m.bytes / 3) });
    tell(i.to, [all.get(path)!.entry], []);
    return { path, files: m.files, bytes: m.bytes, size: Math.round(m.bytes / 3), left: 0, changed: 0, secrets: m.secrets, undo: back('compress', i.name, 1, () => void take(path)) } satisfies Compressed;
  }));

  // FIL-16
  let favourites: Favourite[] = [{ id: 'fav-1', path: '/srv/website', name: 'website', folder: true, position: 0 }, { id: 'fav-2', path: '/srv/old', name: 'old', folder: true, gone: true, position: 1 }];
  let recent: Recent[] = [];
  let labels: Label[] = [{ id: 'label-1', name: 'Later', colour: 'amber', count: 1, mine: true }];
  const on = new Map<string, Set<string>>([['label-1', new Set(['/home/robin/shop/README.md'])]]);
  let paused = false;
  const order = () => favourites.forEach((f, i) => { f.position = i; });
  handle('files.marks', (): Marks => ({ favourites: favourites.map((f) => ({ ...f, gone: !all.has(f.path) || undefined })), projects: [{ id: 'p1', name: 'Shop', path: '/home/robin/shop' }], recent, paused, labels: labels.map((l) => ({ ...l, count: on.get(l.id)?.size ?? 0 })) }));
  handle('files.favourite.add', ({ path, name, position }) => {
    if (favourites.some((f) => f.path === path)) throw fault('FIL-FAVOURITE-TWICE', 'This is already one of your favourites.');
    const f: Favourite = { id: `fav-${++ids}`, path, name: name ?? baseOf(path), folder: need(path).entry.kind === 'folder', position: 0 };
    favourites.splice(position ?? favourites.length, 0, f);
    order();
    return f;
  });
  handle('files.favourite.update', ({ id, name, path, position }) => {
    const f = favourites.find((x) => x.id === id)!;
    Object.assign(f, name && { name }, path && { path });
    if (position !== undefined) { favourites = favourites.filter((x) => x !== f); favourites.splice(position, 0, f); order(); }
    return f;
  });
  handle('files.favourite.remove', ({ id }) => { favourites = favourites.filter((f) => f.id !== id); });
  handle('files.recent.add', ({ path }) => { if (!paused) recent = [{ path, at: new Date().toISOString(), folder: all.get(path)?.entry.kind === 'folder' }, ...recent.filter((r) => r.path !== path)].slice(0, 100); });
  handle('files.recent.clear', () => { recent = []; });
  handle('files.recent.pause', (i) => { paused = i.paused; });
  handle('files.label.save', (i) => {
    if (labels.some((l) => l.id !== i.id && l.name.toLowerCase() === i.name.toLowerCase())) throw fault('FIL-LABEL-TAKEN', 'There is already a label with this name.');
    const l: Label = { count: 0, ...i, id: i.id ?? `label-${++ids}`, mine: true };
    labels = [...labels.filter((x) => x.id !== l.id), l];
    if (!on.has(l.id)) on.set(l.id, new Set());
    return l;
  });
  handle('files.label.remove', ({ id }) => { labels = labels.filter((l) => l.id !== id); on.delete(id); });
  handle('files.label.set', (i) => { for (const p of i.paths) { if (i.on) on.get(i.label)!.add(p); else on.get(i.label)!.delete(p); } });
  handle('files.label.items', ({ id }) => [...(on.get(id) ?? [])].map((path) => ({ path, folder: all.get(path)?.entry.kind === 'folder', gone: !all.has(path) || undefined })));
  handle('files.labelled', ({ path }) => {
    const out: Record<string, string[]> = {};
    for (const [id, l] of on) for (const p of l) if (parentOf(p) === path) (out[baseOf(p)] ??= []).push(id);
    return out;
  });
});
