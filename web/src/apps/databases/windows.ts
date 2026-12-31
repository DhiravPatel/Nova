/*
 * The query windows of this page. They live outside of the components: a query
 * goes on while another tab is looked at, and an open change is never forgotten,
 * not even when the window of the application is closed.
 */
import { useSyncExternalStore } from 'react';
import { drafts, notify, dismissNotice, openApp, openOnce, toFault, wish, type Fault } from '@/sdk';
import type { Cell, Class, Open, Values } from './types.ts';

export interface Result {
  index: number; line: number; start: number; end: number; verb: string; reads: boolean; limited: boolean;
  columns: { name: string; type: string; class: Class }[]; rows: Cell[][];
  expect?: number;
  done?: { rows: number; affected: number; cut: boolean; tookMs: number; copy?: string };
}
export interface Failure { fault: Fault; /** Place in the whole text of the window. */ from?: number; to?: number }
export interface OpenStep extends Open { decided?: 'keep' | 'back' }
export interface QueryWindow {
  id: string; connection: string; name: string; text: string; saved?: string; values: Values; rows: number; timeoutMs: number;
  running: boolean; startedAt: number; results: Result[]; failure?: Failure; open?: OpenStep;
  /** What was run last: the text and where it began in the window. */
  ran?: { text: string; from: number };
  /** How the last open change ended, and the copy by which it can still be taken back. */
  ended?: 'keep' | 'back' | 'expired'; copy?: string;
  stopped?: boolean;
}

let all: readonly QueryWindow[] = [];
const listeners = new Set<() => void>();
const streams = new Map<string, { close(): void }>();
const restored = new Set<string>();
const tell = () => [...listeners].forEach((f) => f());
const put = (next: readonly QueryWindow[]) => { all = next; tell(); };
export const find = (id: string) => all.find((w) => w.id === id);
export const change = (id: string, p: Partial<QueryWindow>) => put(all.map((w) => (w.id === id ? { ...w, ...p } : w)));
const subscribe = (f: () => void) => { listeners.add(f); return () => listeners.delete(f); };
export const useWindows = () => useSyncExternalStore(subscribe, () => all);

const place = (connection: string) => `databases.queries.${connection}`;
let saving: ReturnType<typeof setTimeout> | undefined;
function save(connection: string) {
  clearTimeout(saving);
  saving = setTimeout(() => {
    const mine = all.filter((w) => w.connection === connection);
    if (mine.some((w) => w.text.trim())) drafts.set(place(connection), mine.map(({ id, name, text, saved, rows, timeoutMs }) => ({ id, name, text, saved, rows, timeoutMs })));
    else drafts.clear(place(connection));
  }, 300);
}

const uid = () => Array.from(crypto.getRandomValues(new Uint8Array(12)), (x) => x.toString(16).padStart(2, '0')).join('');
export interface Defaults { rows: number; timeoutMs: number }

export function add(connection: string, d: Defaults, p: Partial<QueryWindow> = {}): string {
  const id = p.id ?? uid();
  const n = all.filter((w) => w.connection === connection).length + 1;
  put([...all, { connection, name: String(n), text: '', values: {}, rows: d.rows, timeoutMs: d.timeoutMs, running: false, startedAt: 0, results: [], ...p, id }]);
  return id;
}
/** The windows of the last visit, with the change that may still be open in one of them. */
export async function restore(connection: string, d: Defaults) {
  if (restored.has(connection)) return;
  restored.add(connection);
  const old = drafts.get<Partial<QueryWindow>[]>(place(connection))?.value ?? [];
  for (const w of old) if (w.id && !find(w.id)) add(connection, d, w);
  await Promise.all(old.map(async (w) => {
    const s = await wish<{ open?: Open | null }>('databases.window', { connection, window: w.id }, { reading: true }).catch(() => null);
    if (s?.open && w.id && find(w.id)) hold(w.id, s.open);
  }));
}
export function setText(id: string, text: string) {
  const w = find(id);
  if (!w || w.text === text) return;
  change(id, { text, failure: undefined });
  save(w.connection);
}
export function rename(id: string, p: Pick<Partial<QueryWindow>, 'name' | 'saved'>) {
  change(id, p);
  save(find(id)!.connection);
}
export function close(id: string) {
  const w = find(id);
  if (!w || w.open) return;
  stop(id);
  put(all.filter((x) => x.id !== id));
  save(w.connection);
  void wish('databases.window.close', { window: id }).catch(() => {});
}

// ---- Running ---------------------------------------------------------------

type Message = {
  statement?: Omit<Result, 'columns' | 'rows'> & { count: number }; expect?: { rows: number }; columns?: Result['columns']; rows?: Cell[][]; done?: Result['done']; open?: Open; failed?: { fault: Fault; /** From 1. */ line?: number; /** In the sent text, from 0; -1 is unknown. */ position?: number };
};

/** The place of an error: the word at the position, otherwise the whole line. */
export function wrongPlace(text: string, line?: number, position?: number): { from: number; to: number } | null {
  if (position !== undefined && position >= 0 && position < text.length) {
    const from = position;
    const word = /^(?:[\p{L}\p{N}_$]+|\S)/u.exec(text.slice(from))?.[0].length ?? 1;
    return { from, to: from + word };
  }
  if (!line) return null;
  const lines = text.split('\n');
  const from = lines.slice(0, line - 1).reduce((n, l) => n + l.length + 1, 0);
  const l = lines[line - 1];
  return l ? { from: from + l.length - l.trimStart().length, to: from + l.length } : null;
}

export interface RunOptions { pass?: string; values?: Values; saved?: string }
export function run(id: string, text: string, from: number, o: RunOptions = {}) {
  const w = find(id);
  if (!w || w.running || w.open) return;
  let results: Result[] = [];
  let timer: ReturnType<typeof setTimeout> | undefined;
  let drawn = false;
  // The first rows are drawn at once; what follows is drawn a few times a second.
  const draw = (now = false) => {
    if (now || !drawn) {
      clearTimeout(timer);
      timer = undefined;
      drawn = true;
      change(id, { results: results.map((r) => ({ ...r })) });
    } else timer ??= setTimeout(() => { timer = undefined; if (find(id)) change(id, { results: results.map((r) => ({ ...r })) }); }, 150);
  };
  change(id, { running: true, startedAt: Date.now(), results: [], failure: undefined, ended: undefined, copy: undefined, stopped: false, ran: { text, from }, values: o.values ?? w.values });
  const last = () => results.at(-1);
  const finish = (p: Partial<QueryWindow>) => { draw(true); streams.delete(id); change(id, { running: false, ...p }); };
  const values = o.values ?? {};
  const input = o.saved ? { query: o.saved, values, window: id } : { connection: w.connection, window: id, text, values, rows: w.rows, timeoutMs: w.timeoutMs, ...(o.pass && { pass: o.pass }) };
  let expected: number | undefined;
  streams.set(id, openOnce(o.saved ? 'databases.saved.run' : 'databases.query', input, {
    onMessage(d) {
      const m = d as Message;
      if (m.statement) results = [...results, { ...m.statement, columns: [], rows: [] }];
      const r = last();
      if (m.expect) { expected = m.expect.rows; if (r) r.expect = expected; }
      if (r && m.columns) r.columns = m.columns;
      if (r && m.rows) { r.rows = r.rows.concat(m.rows); draw(); }
      if (r && m.done) { r.done = m.done; draw(true); }
      if (m.open) { hold(id, m.open); finish({}); }
      if (m.failed) {
        const at = wrongPlace(text, m.failed.line, m.failed.position);
        finish({ failure: { fault: m.failed.fault, ...(at && { from: from + at.from, to: from + at.to }) } });
      }
    },
    onEnd(f) {
      if (!find(id)?.running) return void streams.delete(id);
      finish(f ? { failure: { fault: f } } : {});
    },
  }));
}
/** Ends the stream; the server then stops the statement in the database. */
export function stop(id: string) {
  const s = streams.get(id);
  if (!s) return;
  s.close();
  streams.delete(id);
  change(id, { running: false, stopped: true });
}

// ---- The open change -------------------------------------------------------

const clocks = new Map<string, ReturnType<typeof setTimeout>>();
const watches = new Map<string, ReturnType<typeof setInterval>>();
function hold(id: string, open: Open) {
  change(id, { open, ended: undefined });
  clearTimeout(clocks.get(id));
  clocks.set(id, setTimeout(() => release(id, 'expired'), Math.max(0, new Date(open.until).getTime() - Date.now())));
  clearInterval(watches.get(id));
  watches.set(id, setInterval(() => void look(id), 5000));
  remind();
}
async function look(id: string) {
  const w = find(id);
  if (!w?.open) return;
  const s = await wish<{ open?: Open | null }>('databases.window', { connection: w.connection, window: id }, { reading: true }).catch(() => null);
  const now = find(id);
  if (!s || !now?.open || now.open.decided) return;
  if (!s.open) return release(id, 'expired');
  if (s.open.blocks !== now.open.blocks) change(id, { open: { ...now.open, blocks: s.open.blocks } });
}
function release(id: string, ended: QueryWindow['ended']) {
  clearTimeout(clocks.get(id));
  clearInterval(watches.get(id));
  clocks.delete(id);
  watches.delete(id);
  if (find(id)?.open) change(id, { open: undefined, ended });
  remind();
}
export async function decide(id: string, keep: boolean): Promise<Fault | null> {
  const w = find(id);
  if (!w?.open || w.open.decided) return null;
  change(id, { open: { ...w.open, decided: keep ? 'keep' : 'back' } });
  try {
    const r = await wish<{ kept: boolean; copy?: string }>('databases.step', { connection: w.connection, window: id, keep });
    change(id, { copy: r.copy });
    release(id, keep ? 'keep' : 'back');
    return null;
  } catch (e) {
    const f = toFault(e);
    if (f.code === 'DBS-EXPIRED') release(id, 'expired');
    else if (find(id)?.open) change(id, { open: { ...find(id)!.open!, decided: undefined } });
    return f;
  }
}

/** Visible windows of the application, which show the bar themselves. */
let seen = 0;
let notice: { key: string; id: string } | undefined;
let words: ((w: QueryWindow) => { text: string; body: string; action: string }) | undefined;
export function watched(say: NonNullable<typeof words>): () => void {
  words = say;
  seen++;
  remind();
  return () => {
    seen--;
    // Another view of the application may take over in the same moment.
    setTimeout(remind, 0);
  };
}
function remind() {
  const w = seen ? undefined : all.find((x) => x.open);
  const key = w ? `${w.id} ${w.open!.until}` : '';
  if (notice?.key === key) return;
  if (notice) dismissNotice(notice.id);
  notice = undefined;
  if (!w || !words) return;
  const say = words(w);
  notice = { key, id: notify({ tone: 'warning', text: say.text, body: say.body, key: 'databases-open', forMs: 0, action: { label: say.action, run: () => { notice = undefined; openApp('databases', { file: undefined, connect: undefined, install: undefined, admit: undefined, query: undefined, restore: undefined, db: w.connection, tab: 'queries', window: w.id }); } } }) };
}
/** Forgets everything; for tests. */
export function reset() {
  streams.forEach((s) => s.close());
  streams.clear();
  clocks.forEach(clearTimeout);
  watches.forEach(clearInterval);
  clocks.clear();
  watches.clear();
  restored.clear();
  notice = undefined;
  seen = 0;
  put([]);
}
