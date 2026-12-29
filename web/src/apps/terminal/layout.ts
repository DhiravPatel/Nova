/** How the parts of a tab share the room. Stored in the layout of the desktop, so it is small and plain. */
export type Pane = { s: string; f?: string } | { d: 'right' | 'below'; r: number; a: Pane; b: Pane };
export interface TabState {
  id: string;
  root: Pane;
  /** Shell with the keyboard. */
  on: string;
}
export interface Box {
  x: number;
  y: number;
  w: number;
  h: number;
}
export interface Leaf extends Box {
  id: string;
}
export interface Edge extends Box {
  /** Way from the root: 'a' and 'b'. */
  path: string;
  d: 'right' | 'below';
  r: number;
  /** The part that is divided here. */
  of: Box;
}
export const MAX_PARTS = 16;

const full: Box = { x: 0, y: 0, w: 1, h: 1 };
/** Places of all parts and the borders between them, as shares of the window. */
export function measure(p: Pane, box: Box = full, path = ''): { leaves: Leaf[]; edges: Edge[] } {
  if ('s' in p) return { leaves: [{ id: p.s, ...box }], edges: [] };
  const right = p.d === 'right';
  const a = right ? { ...box, w: box.w * p.r } : { ...box, h: box.h * p.r };
  const b = right ? { ...box, x: box.x + a.w, w: box.w - a.w } : { ...box, y: box.y + a.h, h: box.h - a.h };
  const l = measure(p.a, a, `${path}a`);
  const m = measure(p.b, b, `${path}b`);
  const edge: Edge = { path, d: p.d, r: p.r, of: box, ...(right ? { x: b.x, y: box.y, w: 0, h: box.h } : { x: box.x, y: b.y, w: box.w, h: 0 }) };
  return { leaves: [...l.leaves, ...m.leaves], edges: [edge, ...l.edges, ...m.edges] };
}

export const parts = (p: Pane): { s: string; f?: string }[] => ('s' in p ? [p] : [...parts(p.a), ...parts(p.b)]);

export function split(p: Pane, id: string, d: 'right' | 'below', fresh: { s: string; f?: string }): Pane {
  if ('s' in p) return p.s === id ? { d, r: 0.5, a: p, b: fresh } : p;
  return { ...p, a: split(p.a, id, d, fresh), b: split(p.b, id, d, fresh) };
}
/** Without this part; its neighbour takes the room. Null if nothing is left. */
export function without(p: Pane, id: string): Pane | null {
  if ('s' in p) return p.s === id ? null : p;
  const a = without(p.a, id);
  const b = without(p.b, id);
  return a && b ? { ...p, a, b } : (a ?? b);
}
export function replace(p: Pane, id: string, by: { s: string; f?: string }): Pane {
  if ('s' in p) return p.s === id ? by : p;
  return { ...p, a: replace(p.a, id, by), b: replace(p.b, id, by) };
}
export const clampRatio = (r: number): number => Math.min(0.95, Math.max(0.05, Math.round(r * 1000) / 1000));
export function setRatio(p: Pane, path: string, r: number): Pane {
  if ('s' in p) return p;
  if (!path) return { ...p, r: clampRatio(r) };
  return path[0] === 'a' ? { ...p, a: setRatio(p.a, path.slice(1), r) } : { ...p, b: setRatio(p.b, path.slice(1), r) };
}

/** All parts in rows of about equal size. */
export function grid(p: Pane): Pane {
  const all = parts(p);
  const cols = Math.ceil(Math.sqrt(all.length));
  const rows: Pane[] = [];
  for (let i = 0; i < all.length; i += cols) rows.push(line(all.slice(i, i + cols), 'right'));
  return line(rows, 'below');
}
const line = (l: Pane[], d: 'right' | 'below'): Pane => (l.length === 1 ? l[0]! : { d, r: clampRatio(1 / l.length), a: l[0]!, b: line(l.slice(1), d) });

/** The part that lies in this direction and is nearest. */
export function neighbour(p: Pane, id: string, to: 'left' | 'right' | 'up' | 'down'): string | null {
  const { leaves } = measure(p);
  const me = leaves.find((l) => l.id === id);
  if (!me) return null;
  const across = to === 'left' || to === 'right';
  const near = 1e-6;
  const lap = (a: Leaf) => (across ? Math.min(a.y + a.h, me.y + me.h) - Math.max(a.y, me.y) : Math.min(a.x + a.w, me.x + me.w) - Math.max(a.x, me.x));
  const touch = (a: Leaf) => Math.abs({ left: a.x + a.w - me.x, right: a.x - me.x - me.w, up: a.y + a.h - me.y, down: a.y - me.y - me.h }[to]) < near;
  return leaves.filter((a) => a.id !== id && touch(a) && lap(a) > near).sort((a, b) => lap(b) - lap(a))[0]?.id ?? null;
}

/** Whether both halves would still be useful. */
export const fits = (l: Box | undefined, room: { width: number; height: number }, d: 'right' | 'below'): boolean =>
  !!l && (d === 'right' ? (l.w * room.width) / 2 >= 180 : (l.h * room.height) / 2 >= 100);

/** What comes out of an address or an old layout is checked before it is used. */
export function readTabs(v: unknown): TabState[] {
  const seen = new Set<string>();
  const pane = (p: unknown, depth: number): Pane | null => {
    if (!p || typeof p !== 'object' || depth > 16) return null;
    const o = p as Record<string, unknown>;
    if (typeof o['s'] === 'string') {
      if (!/^[\w-]{1,64}$/.test(o['s']) || seen.has(o['s'])) return null;
      seen.add(o['s']);
      return typeof o['f'] === 'string' ? { s: o['s'], f: o['f'] } : { s: o['s'] };
    }
    const a = pane(o['a'], depth + 1);
    const b = pane(o['b'], depth + 1);
    if (!a || !b) return a ?? b;
    return { d: o['d'] === 'below' ? 'below' : 'right', r: clampRatio(typeof o['r'] === 'number' ? o['r'] : 0.5), a, b };
  };
  return (Array.isArray(v) ? v : []).flatMap((x: unknown) => {
    const t = (x ?? {}) as Record<string, unknown>;
    const root = pane(t['root'], 0);
    if (!root) return [];
    const ids = parts(root).map((q) => q.s);
    return [{ id: typeof t['id'] === 'string' ? t['id'] : ids[0]!, root, on: ids.includes(t['on'] as string) ? (t['on'] as string) : ids[0]! }];
  });
}

/** The form of the server for a saved arrangement: folders, but no shells. */
export type Saved = { folder?: string; split?: '' | 'right' | 'below'; ratio?: number; a?: Saved; b?: Saved };
export const toSaved = (p: Pane, folder: (id: string) => string | undefined): Saved =>
  's' in p ? { folder: folder(p.s) ?? p.f } : { split: p.d, ratio: p.r, a: toSaved(p.a, folder), b: toSaved(p.b, folder) };
/** Opens a shell for every place, one after the other. */
export async function fromSaved(s: Saved, open: (folder?: string) => Promise<{ s: string; f?: string }>): Promise<Pane> {
  if (!s.split || !s.a || !s.b) return open(s.folder);
  const a = await fromSaved(s.a, open);
  return { d: s.split, r: clampRatio(s.ratio ?? 0.5), a, b: await fromSaved(s.b, open) };
}
