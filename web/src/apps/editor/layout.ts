/** How the open files are arranged (EDT-09). Only names are kept; the texts belong to the documents. */
export interface Pane { tabs: string[]; on: string | null }
export interface Layout {
  panes: Pane[];
  /** Side by side or below each other. */
  rows: boolean;
  /** The part that had the keyboard last. */
  at: number;
  pins: string[];
  /** Used last first, to know what can be closed. */
  recent: string[];
}
export const MAX_PANES = 4;
export const MAX_TABS = 100;
export const empty: Layout = { panes: [{ tabs: [], on: null }], rows: false, at: 0, pins: [], recent: [] };

const strings = (v: unknown, n = MAX_TABS): string[] => (Array.isArray(v) ? [...new Set(v.filter((x): x is string => typeof x === 'string'))].slice(0, n) : []);
/** From the stored window, which may be old or broken. */
export function read(v: unknown, files?: unknown, on?: unknown): Layout {
  const o = (v && typeof v === 'object' ? v : {}) as Record<string, unknown>;
  const panes = (Array.isArray(o['panes']) ? o['panes'] : []).slice(0, MAX_PANES).map((p: unknown): Pane => {
    const x = (p && typeof p === 'object' ? p : {}) as Record<string, unknown>;
    const tabs = strings(x['tabs']);
    return { tabs, on: typeof x['on'] === 'string' && tabs.includes(x['on']) ? x['on'] : (tabs[0] ?? null) };
  }).filter((p) => p.tabs.length);
  if (!panes.length) {
    const tabs = strings(files);
    panes.push({ tabs, on: typeof on === 'string' && tabs.includes(on) ? on : (tabs[0] ?? null) });
  }
  const at = Number(o['at']);
  return { panes, rows: o['rows'] === true, at: Number.isInteger(at) && at >= 0 && at < panes.length ? at : 0, pins: strings(o['pins']), recent: strings(o['recent']) };
}

export const files = (l: Layout): string[] => [...new Set(l.panes.flatMap((p) => p.tabs))];
export const active = (l: Layout): string | null => l.panes[l.at]?.on ?? null;
const first = (l: Layout, path: string | null): string[] => (path ? [path, ...l.recent.filter((p) => p !== path)].slice(0, MAX_TABS) : l.recent);
const put = (l: Layout, n: number, p: Partial<Pane>): Pane[] => l.panes.map((x, i) => (i === n ? { ...x, ...p } : x));
/** Pinned files stand in front. */
const sort = (tabs: string[], pins: string[]) => [...tabs.filter((t) => pins.includes(t)), ...tabs.filter((t) => !pins.includes(t))];
/** A part without files goes away, except the last one. */
function tidy(l: Layout): Layout {
  const keep = l.panes.filter((p) => p.tabs.length);
  if (keep.length === l.panes.length) return l;
  const now = l.panes[l.at];
  return { ...l, panes: keep.length ? keep : [{ tabs: [], on: null }], at: Math.max(0, now && keep.includes(now) ? keep.indexOf(now) : Math.min(l.at, keep.length - 1)) };
}

/** Shows a file where it is open already, otherwise in the active part. */
export function open(l: Layout, path: string, n = l.panes[l.at]?.tabs.includes(path) ? l.at : l.panes.findIndex((p) => p.tabs.includes(path))): Layout {
  const to = n < 0 ? l.at : n;
  const tabs = l.panes[to]!.tabs;
  const near = tabs.indexOf(l.panes[to]!.on ?? '') + 1;
  return { ...l, at: to, panes: put(l, to, { on: path, tabs: tabs.includes(path) ? tabs : sort(near ? [...tabs.slice(0, near), path, ...tabs.slice(near)] : [...tabs, path], l.pins) }), recent: first(l, path) };
}
export const focus = (l: Layout, n: number): Layout => (n === l.at || !l.panes[n] ? l : { ...l, at: n, recent: first(l, l.panes[n].on) });
/** Takes a file out of one part, or of all. */
export function close(l: Layout, path: string, n?: number): Layout {
  const panes = l.panes.map((p, i) => {
    const at = p.tabs.indexOf(path);
    if (at < 0 || (n !== undefined && i !== n)) return p;
    const tabs = p.tabs.filter((t) => t !== path);
    return { tabs, on: p.on === path ? (tabs[Math.max(0, at - 1)] ?? null) : p.on };
  });
  const next = tidy({ ...l, panes });
  return files(next).includes(path) ? next : { ...next, pins: l.pins.filter((p) => p !== path), recent: l.recent.filter((p) => p !== path) };
}
/** Another name for the same text. */
export const rename = (l: Layout, from: string, to: string): Layout => {
  const f = (s: string[]) => [...new Set(s.map((p) => (p === from ? to : p)))];
  return { ...l, panes: l.panes.map((p) => ({ tabs: f(p.tabs), on: p.on === from ? to : p.on })), pins: f(l.pins), recent: f(l.recent) };
};
export const pin = (l: Layout, path: string): Layout => {
  const pins = l.pins.includes(path) ? l.pins.filter((p) => p !== path) : [...l.pins, path];
  return { ...l, pins, panes: l.panes.map((p) => ({ ...p, tabs: sort(p.tabs, pins) })) };
};
/** The same file once more, in a new part beside or below this one. */
export function split(l: Layout, path: string, rows: boolean, from = l.at): Layout {
  if (l.panes.length >= MAX_PANES) return l;
  const panes = [...l.panes];
  panes.splice(from + 1, 0, { tabs: [path], on: path });
  return { ...l, panes, rows, at: from + 1, recent: first(l, path) };
}
/** Carries a file to another part, or to another place among its tabs. `before` is the file that it then stands in front of. */
export function move(l: Layout, path: string, from: number, to: number, before?: string): Layout {
  if (!l.panes[from]?.tabs.includes(path) || !l.panes[to]) return l;
  const target = l.panes[to].tabs.filter((t) => t !== path);
  const i = before ? target.indexOf(before) : -1;
  const tabs = sort(i < 0 ? [...target, path] : [...target.slice(0, i), path, ...target.slice(i)], l.pins);
  const panes = l.panes.map((p, n) => (n === to ? { tabs, on: path } : p));
  if (from === to) return { ...l, panes, at: to };
  const old = l.panes[from];
  const left = old.tabs.filter((t) => t !== path);
  panes[from] = { tabs: left, on: old.on === path ? (left[Math.max(0, old.tabs.indexOf(path) - 1)] ?? null) : old.on };
  return tidy({ ...l, panes, at: to, recent: first(l, path) });
}
/** All files in one part, for narrow windows and for the way back. */
export const join = (l: Layout): Layout => ({ ...l, panes: [{ tabs: sort(files(l), l.pins), on: active(l) }], at: 0 });
/** Files that can go because there are too many: not pinned, not visible, and the ones used longest ago first. */
export function spare(l: Layout, most: number, busy: (path: string) => boolean): string[] {
  const all = files(l);
  if (most <= 0 || all.length <= most) return [];
  const age = (p: string) => { const i = l.recent.indexOf(p); return i < 0 ? Infinity : i; };
  return all.filter((p) => !l.pins.includes(p) && !l.panes.some((x) => x.on === p) && !busy(p)).sort((a, b) => age(b) - age(a)).slice(0, all.length - most);
}
