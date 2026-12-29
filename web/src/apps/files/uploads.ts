import { tr } from '@/i18n';
import { isCancelled, notify, notifyFault, NovaFault, toFault, upload, wish, type Fault, type Job } from '@/sdk';
import { hex, sha256 } from './sha256.ts';
import { shared } from './state.ts';

/** One file on its way, with its place below the target folder. */
export interface Item { path: string; file: File | null } // null: an empty folder
export interface Upload {
  key: string;
  /** The job on the server, for all other devices. */
  job?: string;
  folder: string;
  state: 'checking' | 'asking' | 'sending' | 'paused' | 'full' | 'done' | 'failed' | 'stopped';
  files: number;
  bytes: number;
  doneFiles: number;
  sent: number;
  now: string;
  conflicts: string[];
  failed: { path: string; reason: string }[];
  fault: Fault | null;
}
export type Choice = 'skip' | 'keepBoth' | 'replace';

const SMALL = 1_000_000;
const PACK_BYTES = 16_000_000;
const PACK_FILES = 1000;
const SIDE_BY_SIDE = 3;
const TRIES = 3; // sent once and repeated twice

export const uploads = shared<Upload[]>([]);

interface Run {
  id: string;
  items: Item[];
  abort: AbortController;
  answer?: (c: Choice | null) => void;
  go?: () => void;
  keepTimes: boolean;
}
const runs = new Map<string, Run>();
let count = 0;

const change = (key: string, fn: (u: Upload) => Partial<Upload>) => uploads.set((l) => l.map((u) => (u.key === key ? { ...u, ...fn(u) } : u)));
const now = (key: string) => uploads.get().find((u) => u.key === key)!;

// ---- What a reload of the page must not lose: names of unfinished uploads ----

interface Known { id: string; folder: string; mark: string; at: number }
const STORE = 'nova.files.uploads';
const DAY = 86_400_000;
function known(): Known[] {
  try {
    return (JSON.parse(localStorage.getItem(STORE) ?? '[]') as Known[]).filter((k) => Date.now() - k.at < DAY);
  } catch {
    return [];
  }
}
const keep = (l: Known[]) => {
  try {
    localStorage.setItem(STORE, JSON.stringify(l.slice(-20)));
  } catch {
    // Without a store the upload works, it only begins again after a reload.
  }
};
async function markOf(items: Item[]): Promise<string> {
  const all = items.map((i) => `${i.path}\0${i.file?.size ?? -1}\0${i.file?.lastModified ?? 0}`).sort().join('\n');
  return hex(await sha256(new TextEncoder().encode(all)));
}

// ---- Reading what was dropped ----------------------------------------------

export const fromInput = (files: File[]): Item[] => files.map((f) => ({ path: f.webkitRelativePath || f.name, file: f }));

/** Reads files and whole folders of a drop. Has to be called while the event is handled. */
export async function fromDrop(d: DataTransfer): Promise<Item[]> {
  const roots = [...d.items].filter((i) => i.kind === 'file').map((i) => ({ entry: i.webkitGetAsEntry?.() ?? null, file: i.getAsFile() }));
  const out: Item[] = [];
  const walk = async (e: FileSystemEntry, at: string): Promise<void> => {
    if (e.isFile) {
      out.push({ path: at + e.name, file: await new Promise<File>((ok, no) => (e as FileSystemFileEntry).file(ok, no)) });
      return;
    }
    const reader = (e as FileSystemDirectoryEntry).createReader();
    const before = out.length;
    for (;;) { // browsers return at most a hundred at once
      const part = await new Promise<FileSystemEntry[]>((ok, no) => reader.readEntries(ok, no));
      if (!part.length) break;
      for (const c of part) await walk(c, `${at}${e.name}/`);
    }
    if (out.length === before) out.push({ path: at + e.name, file: null });
  };
  for (const r of roots) {
    if (r.entry) await walk(r.entry, '');
    else if (r.file) out.push({ path: r.file.name, file: r.file });
  }
  return out;
}

// ---- Sending -----------------------------------------------------------------

/** Begins an upload and returns at once. */
export function start(folder: string, items: Item[], keepTimes = false): string {
  const key = `u${++count}`;
  if (!items.length) return key;
  const bytes = items.reduce((n, i) => n + (i.file?.size ?? 0), 0);
  const u: Upload = { key, folder, state: 'checking', files: items.length, bytes, doneFiles: 0, sent: 0, now: '', conflicts: [], failed: [], fault: null };
  runs.set(key, { id: '', items, abort: new AbortController(), keepTimes });
  uploads.set((l) => [...l, u]);
  void whole(key).catch((e: unknown) => {
    const u = uploads.get().find((x) => x.key === key);
    if (!u || u.state === 'stopped') return;
    change(key, () => ({ state: 'failed', fault: toFault(e) }));
    notifyFault(e);
  });
  return key;
}

/** The answer to "some names are already in use". */
export const decide = (key: string, c: Choice | null): void => runs.get(key)?.answer?.(c);
/** Goes on after a pause or after space was made. */
export const goOn = (key: string): void => runs.get(key)?.go?.();
export const clearDone = (): void => uploads.set((l) => l.filter((u) => !['done', 'failed', 'stopped'].includes(u.state)));

export async function stop(key: string): Promise<void> {
  const r = runs.get(key);
  if (!r) return;
  change(key, () => ({ state: 'stopped' }));
  r.answer?.(null);
  r.abort.abort();
  r.go?.();
  if (r.id) {
    keep(known().filter((k) => k.id !== r.id));
    await wish('files.upload.cancel', { upload: r.id }).catch(notifyFault);
  }
}

async function whole(key: string): Promise<void> {
  const r = runs.get(key)!;
  const { folder } = now(key);
  const mark = await markOf(r.items);
  const old = known().find((k) => k.folder === folder && k.mark === mark);
  const states = new Map<string, { state: string; have?: number[] }>();
  if (old) {
    r.id = old.id;
    try {
      await ask(r, states);
    } catch (e) {
      if (toFault(e).code !== 'FIL-NO-UPLOAD') throw e;
      r.id = '';
      states.clear();
      keep(known().filter((k) => k.id !== old.id));
    }
  }
  if (!r.id) {
    let conflict: Choice | 'ask' = 'ask';
    const conflicts: string[] = [];
    for (let i = 0; i < r.items.length; i += 5000) {
      const c = await wish<{ conflicts: string[] }>('files.upload.check', { folder, paths: r.items.slice(i, i + 5000).filter((x) => x.file).map((x) => x.path), bytes: now(key).bytes });
      conflicts.push(...c.conflicts);
    }
    if (conflicts.length) {
      const c = await new Promise<Choice | null>((ok) => {
        r.answer = ok;
        change(key, () => ({ state: 'asking', conflicts }));
      });
      r.answer = undefined;
      if (!c) return void change(key, () => ({ state: 'stopped' }));
      conflict = c;
    }
    const b = await wish<{ id: string; job: Job }>('files.upload.begin', {
      folder, files: r.items.length, bytes: now(key).bytes, largest: Math.max(...chunks(r.items, 50_000).map((l) => Math.max(...l.map((i) => i.file?.size ?? 0)))), conflict, ...(r.keepTimes ? { keepTimes: true } : {}),
    });
    r.id = b.id;
    change(key, () => ({ job: b.job.id }));
    keep([...known(), { id: b.id, folder, mark, at: Date.now() }]);
  }
  if (now(key).state === 'stopped') return void (await wish('files.upload.cancel', { upload: r.id }).catch(() => undefined));
  change(key, () => ({ state: 'sending' }));

  const left = r.items.filter((i) => {
    const s = states.get(i.path)?.state;
    if (s !== 'done' && s !== 'skipped') return true;
    change(key, (u) => ({ doneFiles: u.doneFiles + 1, sent: u.sent + (i.file?.size ?? 0) }));
    return false;
  });
  const work: (() => Promise<void>)[] = [];
  let pack: Item[] = [], size = 0;
  const close = () => {
    const p = pack;
    if (p.length) work.push(() => sendPack(key, r, p));
    pack = [];
    size = 0;
  };
  for (const i of left) {
    const n = i.file?.size ?? 0;
    if (n > SMALL) {
      work.push(() => sendLarge(key, r, i as Item & { file: File }, new Set(states.get(i.path)?.have)));
      continue;
    }
    if (pack.length >= PACK_FILES || size + n > PACK_BYTES) close();
    pack.push(i);
    size += n;
  }
  close();
  // Large files send their own pieces side by side, so two workers are enough.
  let next = 0;
  await Promise.all([0, 1].map(async () => {
    while (next < work.length && !r.abort.signal.aborted) await work[next++]!();
  }));
  if (r.abort.signal.aborted) return;
  const end = await patient(key, r, () => wish<{ files: number; skipped: number; undo?: string }>('files.upload.end', { upload: r.id }));
  keep(known().filter((k) => k.id !== r.id));
  change(key, (u) => ({ state: 'done', sent: u.bytes, now: '' }));
  const failed = now(key).failed;
  notify({
    tone: failed.length ? 'warning' : 'success',
    text: tr('fil', failed.length ? 'upload.doneExcept' : 'upload.done', { count: end.files, failed: failed.length }),
    undo: end.undo ? () => wish('files.undo', { id: end.undo }).catch(notifyFault) : undefined,
  });
  r.items = [];
}

const chunks = <T,>(l: T[], n: number): T[][] => Array.from({ length: Math.ceil(l.length / n) }, (_, i) => l.slice(i * n, (i + 1) * n));

async function ask(r: Run, into: Map<string, { state: string; have?: number[] }>) {
  for (const part of chunks(r.items, 5000)) {
    for (const s of await wish<{ path: string; state: string; have?: number[] }[]>('files.upload.state', { upload: r.id, paths: part.map((i) => i.path) })) into.set(s.path, s);
  }
}

/** Repeats after a broken connection and after "disk full", when the person says so. */
async function patient<T>(key: string, r: Run, fn: () => Promise<T>): Promise<T> {
  for (let wait = 1000; ; wait = Math.min(30_000, wait * 2)) {
    try {
      const out = await fn();
      if (now(key).state === 'paused' || now(key).state === 'full') change(key, () => ({ state: 'sending', fault: null }));
      return out;
    } catch (e) {
      const f = toFault(e);
      if (r.abort.signal.aborted || isCancelled(f)) throw new NovaFault({ code: 'CANCELLED', message: '' });
      const full = f.code === 'FIL-04-E2';
      const broken = f.code === 'OFFLINE' || f.code === 'OUTCOME-UNKNOWN' || f.code === 'TOO-SLOW' || f.status === 502 || f.status === 503;
      if (!full && !broken) throw f;
      change(key, () => ({ state: full ? 'full' : 'paused', fault: f }));
      await new Promise<void>((ok) => {
        const go = () => {
          clearTimeout(t);
          globalThis.removeEventListener('online', go);
          r.go = undefined;
          ok();
        };
        const t = full ? undefined : setTimeout(go, wait);
        if (!full) globalThis.addEventListener('online', go);
        r.go = go;
      });
      if (r.abort.signal.aborted) throw new NovaFault({ code: 'CANCELLED', message: '' });
    }
  }
}

const fail = (key: string, path: string, reason: string) => change(key, (u) => ({ failed: [...u.failed, { path, reason }] }));

/** Runs one piece of work so that a single bad file does not stop the others. */
async function single(key: string, r: Run, path: string, fn: () => Promise<void>) {
  try {
    await fn();
  } catch (e) {
    if (r.abort.signal.aborted) return;
    const f = toFault(e);
    if (f.code === 'FIL-NO-UPLOAD' || f.code === 'SIGNED-OUT') throw f;
    fail(key, path, f.message);
  }
}

const damaged = (path: string) => new NovaFault({ code: 'FIL-04-E3', message: tr('fil', 'upload.damaged', { name: path }) });

async function sendLarge(key: string, r: Run, i: Item & { file: File }, have: Set<number>) {
  const PIECE = 8 << 20;
  const { file, path } = i;
  const n = Math.ceil(file.size / PIECE);
  const sums = new Map<number, Uint8Array<ArrayBuffer>>();
  await single(key, r, path, async () => {
    const piece = async (at: number, again: boolean) => {
      const blob = file.slice(at * PIECE, (at + 1) * PIECE);
      const sum = await sha256(new Uint8Array(await blob.arrayBuffer()));
      sums.set(at, sum);
      if (have.has(at) && !again) return void change(key, (u) => ({ sent: u.sent + blob.size }));
      for (let tries = 1; ; tries++) {
        let mine = 0;
        const back = () => {
          const gone = mine;
          mine = 0;
          change(key, (u) => ({ sent: u.sent - gone }));
        };
        try {
          return await patient(key, r, async () => {
            back();
            await upload('files.upload.piece', { upload: r.id, path, size: file.size, index: at, sha256: hex(sum) }, blob, {
              signal: r.abort.signal,
              onProgress: (s) => {
                const more = Math.min(s, blob.size) - mine;
                mine += more;
                change(key, (u) => ({ sent: u.sent + more, now: path }));
              },
            });
            const rest = blob.size - mine;
            mine = blob.size;
            change(key, (u) => ({ sent: u.sent + rest }));
          });
        } catch (e) {
          back();
          if (toFault(e).code !== 'FIL-04-E3' || tries >= TRIES) throw e;
        }
      }
    };
    let todo = Array.from({ length: n }, (_, k) => k);
    for (let tries = 1; ; tries++) {
      let next = 0;
      const again = tries > 1;
      const list = todo;
      await Promise.all(Array.from({ length: SIDE_BY_SIDE }, async () => {
        while (next < list.length) await piece(list[next++]!, again);
      }));
      const all = new Uint8Array(n * 32);
      sums.forEach((s, k) => all.set(s, k * 32));
      try {
        const out = await patient(key, r, async () => wish<{ state: string; reason?: string }>('files.upload.finish', {
          upload: r.id, path, size: file.size, sha256: hex(await sha256(all)), ...(r.keepTimes ? { modifiedAt: new Date(file.lastModified).toISOString() } : {}),
        }));
        if (out.state === 'failed' || out.state === 'conflict') fail(key, path, out.reason ?? tr('fil', 'upload.nameTaken'));
        else change(key, (u) => ({ doneFiles: u.doneFiles + 1 }));
        return;
      } catch (e) {
        const f = toFault(e);
        if (f.code !== 'FIL-04-E3' || tries >= TRIES) throw f;
        const missing = f.data?.['pieces'];
        todo = Array.isArray(missing) ? (missing as number[]) : Array.from({ length: n }, (_, k) => k);
        const bytes = todo.reduce((s, k) => s + Math.min(PIECE, file.size - k * PIECE), 0);
        change(key, (u) => ({ sent: u.sent - bytes }));
      }
    }
  });
}

/** Many small files in one stream: for each the length of its head, the head as JSON, and the content. */
export async function packOf(items: Item[], keepTimes: boolean): Promise<{ blob: Blob; bad: { path: string; reason: string }[] }> {
  const parts: BlobPart[] = [];
  const bad: { path: string; reason: string }[] = [];
  const text = new TextEncoder();
  for (const { path, file } of items) {
    let body: Uint8Array<ArrayBuffer>;
    try {
      body = file ? new Uint8Array(await file.arrayBuffer()) : new Uint8Array();
    } catch {
      bad.push({ path, reason: tr('fil', 'upload.unreadable') });
      continue;
    }
    const head = text.encode(JSON.stringify({
      path, size: body.length, sha256: hex(await sha256(body)), ...(file ? {} : { folder: true }), ...(keepTimes && file ? { modifiedAt: new Date(file.lastModified).toISOString() } : {}),
    }));
    const len = new Uint8Array(4);
    new DataView(len.buffer).setUint32(0, head.length);
    parts.push(len, head, body);
  }
  return { blob: new Blob(parts), bad };
}

async function sendPack(key: string, r: Run, items: Item[]) {
  let todo = items;
  for (let tries = 1; todo.length; tries++) {
    const { blob, bad } = await packOf(todo, r.keepTimes);
    bad.forEach((b) => fail(key, b.path, b.reason));
    todo = todo.filter((i) => !bad.some((b) => b.path === i.path));
    if (!todo.length) return;
    const bytes = todo.reduce((n, i) => n + (i.file?.size ?? 0), 0);
    let mine = 0;
    let out: { files: { path: string; state: string; reason?: string }[] };
    try {
      out = await patient(key, r, async () => {
        const gone = mine;
        mine = 0;
        change(key, (u) => ({ sent: u.sent - gone }));
        if (now(key).state !== 'sending') { // some may have arrived before the break
          const got = new Map<string, { state: string }>();
          await ask({ ...r, items: todo }, got);
          const rest = todo.filter((i) => !['done', 'skipped'].includes(got.get(i.path)?.state ?? ''));
          if (rest.length < todo.length) return { files: todo.map((i) => ({ path: i.path, state: rest.includes(i) ? 'again' : 'done' })) };
        }
        return upload('files.upload.pack', { upload: r.id }, blob, {
          signal: r.abort.signal,
          onProgress: (s, t) => {
            const more = Math.round((bytes * s) / Math.max(1, t)) - mine;
            mine += more;
            change(key, (u) => ({ sent: u.sent + more, now: todo[Math.min(todo.length - 1, Math.floor((todo.length * s) / Math.max(1, t)))]!.path }));
          },
        });
      });
    } catch (e) {
      change(key, (u) => ({ sent: u.sent - mine }));
      if (r.abort.signal.aborted) return;
      throw e;
    }
    const by = new Map(out.files.map((f) => [f.path, f]));
    const again = todo.filter((i) => ['damaged', 'again'].includes(by.get(i.path)?.state ?? 'again'));
    const fine = todo.filter((i) => ['done', 'skipped'].includes(by.get(i.path)?.state ?? ''));
    todo.forEach((i) => {
      const f = by.get(i.path);
      if (f?.state === 'failed' || f?.state === 'conflict') fail(key, i.path, f.reason ?? tr('fil', 'upload.nameTaken'));
    });
    const wrong = again.reduce((n, i) => n + (i.file?.size ?? 0), 0);
    change(key, (u) => ({ doneFiles: u.doneFiles + fine.length, sent: u.sent - mine + bytes - wrong }));
    if (tries >= TRIES) return void again.forEach((i) => fail(key, i.path, damaged(i.path).message));
    todo = again;
  }
}
