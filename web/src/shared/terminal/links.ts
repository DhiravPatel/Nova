import { places, safeUrl } from './safe.ts';

/** Something in a line of output that could lead somewhere (TRM-07). */
export type Link =
  | { kind: 'path'; from: number; to: number; path: string; line?: number; col?: number }
  | { kind: 'web'; from: number; to: number; url: string }
  /** An address of the server itself. "localhost" on the computer of the person would lead nowhere. */
  | { kind: 'port'; from: number; to: number; port: number; path: string }
  | { kind: 'commit'; from: number; to: number; id: string };

const LOCAL = /^(?:localhost|127(?:\.\d+){3}|0\.0\.0\.0|\[::1?\])$/;
const MOST = 40;

/** All candidates of one line. Paths and commits have to be checked before they are shown. */
export function links(line: string): Link[] {
  const out: Link[] = [];
  const text = line.slice(0, 4000);
  const add = (l: Link) => void (out.length < MOST && !out.some((o) => l.from < o.to && l.to > o.from) && out.push(l));
  for (const m of text.matchAll(/https?:\/\/[^\s"'<>`\u0000-\u001f]+/gi)) {
    // A full stop or bracket behind an address belongs to the sentence.
    let raw = m[0].replace(/[.,;:!?]+$/, '');
    if (raw.endsWith(')') && !raw.includes('(')) raw = raw.slice(0, -1);
    const url = safeUrl(raw);
    if (!url) continue;
    const u = new URL(url);
    const span = { from: m.index, to: m.index + raw.length };
    add(LOCAL.test(u.hostname) ? { kind: 'port', ...span, port: Number(u.port) || (u.protocol === 'https:' ? 443 : 80), path: u.pathname + u.search + u.hash } : { kind: 'web', ...span, url });
  }
  for (const m of text.matchAll(/(?<![\w.:/-])(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1?\]):(\d{2,5})(?!\d)/g)) {
    if (Number(m[1]) < 65536) add({ kind: 'port', from: m.index, to: m.index + m[0].length, port: Number(m[1]), path: '/' });
  }
  for (const p of places(text)) add({ kind: 'path', from: p.from, to: p.to, path: p.path, line: p.line, col: p.col });
  // Paths without a line: with a slash, or with an ending such as .json.
  for (const m of text.matchAll(/(?<![\w@.+~/:-])(?:(?:~|\.{1,2})?\/(?:[\w@.+-]+\/?)+|[\w@+-][\w@.+-]*(?:\/[\w@.+-]+)+\/?|[\w@+-][\w@.+-]*\.[a-z][a-z0-9]{0,9})(?![\w/])/gi)) {
    const path = m[0].replace(/[.]+$/, '');
    if (path.length > 1) add({ kind: 'path', from: m.index, to: m.index + path.length, path });
  }
  for (const m of text.matchAll(/(?<![\w./-])[0-9a-f]{7,40}(?![\w./-])/g)) {
    if (/\d/.test(m[0]) && /[a-f]/.test(m[0])) add({ kind: 'commit', from: m.index, to: m.index + m[0].length, id: m[0] });
  }
  return out.sort((a, b) => a.from - b.from);
}

export interface Known { path?: string; kind?: 'file' | 'folder'; commit?: boolean }
export interface PathsOut { found: { text: string; path: string; kind: 'file' | 'folder' }[]; commits: string[] }
type Ask = (input: { folder: string; paths: string[]; commits: string[] }) => Promise<PathsOut>;

const KEEP_MS = 15_000;
/** Asks the server which candidates exist, and remembers the answer for a moment. Output never waits for it. */
export function checker(ask: Ask) {
  const known = new Map<string, { at: number; v: Known }>();
  return async (folder: string, l: Link[]): Promise<Map<Link, Known>> => {
    const now = Date.now();
    const key = (x: Link) => `${folder}\0${x.kind === 'path' ? x.path : x.kind === 'commit' ? x.id : ''}`;
    const open = l.filter((x) => (x.kind === 'path' || x.kind === 'commit') && now - (known.get(key(x))?.at ?? 0) > KEEP_MS);
    if (open.length) {
      const o = await ask({
        folder,
        paths: [...new Set(open.flatMap((x) => (x.kind === 'path' ? [x.path] : [])))],
        commits: [...new Set(open.flatMap((x) => (x.kind === 'commit' ? [x.id] : [])))],
      }).catch(() => null);
      if (known.size > 2000) known.clear();
      for (const x of open) {
        const f = x.kind === 'path' ? o?.found.find((y) => y.text === x.path) : undefined;
        known.set(key(x), { at: now, v: x.kind === 'commit' ? { commit: o?.commits.includes(x.id) ?? false } : f ? { path: f.path, kind: f.kind } : {} });
      }
    }
    return new Map(l.map((x) => [x, known.get(key(x))?.v ?? {}]));
  };
}
