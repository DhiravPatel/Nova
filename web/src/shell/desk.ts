import { ask } from '@/sdk/questions.ts';
import { tr } from '@/i18n';
import { notifyFault } from '@/sdk/action.ts';
import { drafts } from '@/sdk/drafts.ts';
import { look, readLook, sharedLook, type Look } from '@/sdk/look.ts';
import { notify } from '@/sdk/notices.ts';
import { stable, store, uuid } from '@/sdk/store.ts';
import type { ObjectRef } from '@/sdk/streams.ts';
import type { Params, Unsaved } from '@/sdk/window.ts';
import { arrange, cellOf, fitting, modeOf, modes, readCell, type Cell, type Mode, type Tile } from './arrange.ts';
import { home } from './panels.ts';
import './texts.ts';
import { allowedApp, allowedApps, appTitle, knownApp } from './registry.ts';

/** Position in the area for windows, and the size of the area it was chosen for. */
export interface Rect {
  x: number;
  y: number;
  w: number;
  h: number;
  aw: number;
  ah: number;
}
export type { Mode } from './arrange.ts';
export interface Win {
  id: string;
  app: string;
  params: Params;
  title: string;
  rect: Rect;
  mode: Mode;
  /** With the mode 'cell': the shares of the area. */
  cell?: Cell;
  min: boolean;
  /** The workspace; missing means the first one. */
  space?: string;
  /** Visible in every workspace. */
  all?: boolean;
}
/** A workspace (DSK-05). An empty name stands for "Workspace 1" and so on. */
export interface Space { id: string; name: string; project?: { id: string; name: string; path?: string } }
/** A deleted workspace, kept for seven days. */
export interface Binned { space: Space; windows: Win[]; at: number }
export type Pin = { app: string } | { object: ObjectRef; gone?: boolean };
export interface Desk {
  /** In the order of opening; the order on the screen never moves elements in the page. */
  windows: Win[];
  /** Ids in the order of use, the front one last. */
  stack: string[];
  pins: Pin[] | null;
  sizes: Record<string, { w: number; h: number }>;
  /** How often applications were opened. */
  used: Record<string, number>;
  recent: string[];
  /** Never empty. */
  spaces: Space[];
  /** The one that is shown. */
  space: string;
  bin: Binned[];
}
export const FIRST = 'first';
export const emptyDesk: Desk = { windows: [], stack: [], pins: null, sizes: {}, used: {}, recent: [], spaces: [{ id: FIRST, name: '' }], space: FIRST, bin: [] };
export const desk = store<Desk>(emptyDesk);
export const area = store<{ w: number; h: number }>({ w: 1200, h: 700 });
export const single = store(false);
export const unsaved = new Map<string, Unsaved>();
const closed: Win[] = [];

export const BAR = 36;
const patch = (id: string, p: Partial<Win>) => desk.set((d) => ({ ...d, windows: d.windows.map((w) => (w.id === id ? { ...w, ...p } : w)) }));
export const getWin = (id: string): Win | undefined => desk.get().windows.find((w) => w.id === id);

/** Whether a window belongs to the workspace that is shown. */
export const isHere = (d: Desk, w: Win): boolean => !!w.all || (w.space ?? d.spaces[0]!.id) === d.space;
/** The windows of the workspace that is shown, in the order of opening. */
export const hereOf = (d: Desk): Win[] => d.windows.filter((w) => isHere(d, w));
export const spaceOf = (d: Desk): Space => d.spaces.find((s) => s.id === d.space) ?? d.spaces[0]!;

/** The front window that is not minimised. */
export function frontOf(d: Desk): Win | undefined {
  for (let i = d.stack.length - 1; i >= 0; i--) {
    const w = d.windows.find((x) => x.id === d.stack[i]);
    if (w && !w.min && isHere(d, w)) return w;
  }
  return undefined;
}

/** The smallest useful size grows with the texts. */
export function minOf(app: string): { w: number; h: number } {
  const def = knownApp(app);
  const f = Math.max(1, look.get().textSize / 100);
  return { w: Math.round((def?.minWidth ?? 320) * f), h: Math.round((def?.minHeight ?? 200) * f) };
}

/** Where one window alone is drawn. The chosen position itself is not changed by a smaller screen. */
export function place(w: Win, a: { w: number; h: number }, gap = 0): { x: number; y: number; w: number; h: number } {
  const cell = cellOf(w);
  if (cell) return arrange([{ id: '', cell, min: { w: 0, h: 0 } }], a, gap).get('')!;
  const r = w.rect;
  const ww = Math.min(r.w, a.w);
  const hh = Math.min(r.h, a.h);
  const smaller = a.w < r.aw || a.h < r.ah;
  const grip = 96;
  return smaller
    ? { x: Math.max(0, Math.min(r.x, a.w - ww)), y: Math.max(0, Math.min(r.y, a.h - hh)), w: ww, h: hh }
    : { x: Math.max(grip - ww, Math.min(r.x, a.w - grip)), y: Math.max(0, Math.min(r.y, a.h - BAR)), w: ww, h: hh };
}
/** The windows that share the screen now. Of several on the same place only the upper one counts. */
export function tilesOf(d: Desk): Tile[] {
  const out = new Map<string, Tile>();
  for (const id of d.stack) {
    const w = d.windows.find((x) => x.id === id);
    const cell = w && !w.min && w.mode !== 'max' && isHere(d, w) ? cellOf(w) : null;
    if (w && cell) out.set([cell.x, cell.y, cell.w, cell.h].map((v) => v.toFixed(2)).join(), { id, cell, min: minOf(w.app) });
  }
  return [...out.values()];
}
/** Where every window of the shown workspace is drawn. */
export function placeAll(d: Desk, a: { w: number; h: number }, gap: number): Map<string, { x: number; y: number; w: number; h: number }> {
  const tiles = tilesOf(d);
  const boxes = arrange(tiles, a, gap);
  return new Map(d.windows.map((w) => {
    const cell = w.mode === 'max' ? null : cellOf(w);
    const top = cell && tiles.find((t) => (['x', 'y', 'w', 'h'] as const).every((k) => Math.abs(t.cell[k] - cell[k]) < 0.01));
    return [w.id, boxes.get(top ? top.id : w.id) ?? place(w, a, gap)];
  }));
}

export function focusWin(id: string): void {
  home.set(false);
  desk.set((d) => {
    const w = d.windows.find((x) => x.id === id);
    if (!w || (d.stack.at(-1) === id && !w.min && isHere(d, w))) return d;
    // A window of another workspace leads there.
    return { ...d, space: isHere(d, w) ? d.space : (w.space ?? d.spaces[0]!.id), stack: [...d.stack.filter((x) => x !== id), id], windows: w.min ? d.windows.map((x) => (x.id === id ? { ...x, min: false } : x)) : d.windows };
  });
}

/** In a workspace of a project, files and terminals begin there (DSK-05). */
const inProject: Record<string, (p: NonNullable<Space['project']>) => Params | undefined> = {
  files: (p) => (p.path ? { path: p.path } : undefined),
  terminal: (p) => ({ project: p.id }),
};

export function openWindow(app: string, params?: Params, o: { newWindow?: boolean } = {}): boolean {
  const def = allowedApp(app);
  if (!def) return false;
  const d = desk.get();
  const mine = d.stack.map((id) => d.windows.find((w) => w.id === id)!).filter((w) => w?.app === app && isHere(d, w));
  if (!o.newWindow && mine.length) {
    const same = params && mine.findLast((w) => stable(w.params) === stable(params));
    const target = same ?? (def.many && params ? undefined : mine.at(-1));
    if (target) {
      if (params && !same) setParams(target.id, params, { whole: true });
      focusWin(target.id);
      return true;
    }
  }
  // A phone must not leave tiny windows in a layout that was made on a wide screen (DSK-06).
  const a = single.get() ? { w: 1200, h: 700 } : area.get();
  const size = d.sizes[app] ?? { w: def.width ?? 880, h: def.height ?? 580 };
  const w = Math.min(size.w, a.w);
  const h = Math.min(size.h, a.h);
  let x = Math.round((a.w - w) / 2);
  let y = Math.round((a.h - h) / 3);
  // A window that would lie exactly on another one is shifted.
  while (d.windows.some((o) => isHere(d, o) && Math.abs(o.rect.x - x) < 8 && Math.abs(o.rect.y - y) < 8) && y + BAR * 2 < a.h) {
    x += 28;
    y += 28;
  }
  const project = spaceOf(d).project;
  home.set(false);
  const win: Win = { id: uuid().slice(0, 8), app, params: params ?? (project ? inProject[app]?.(project) : undefined) ?? {}, space: d.space, title: '', rect: { x, y, w, h, aw: a.w, ah: a.h }, mode: 'free', min: false };
  desk.set((s) => ({ ...s, windows: [...s.windows, win], stack: [...s.stack, win.id], used: { ...s.used, [app]: (s.used[app] ?? 0) + 1 } }));
  return true;
}

export function setRect(id: string, r: { x: number; y: number; w: number; h: number }): void {
  const a = area.get();
  const w = getWin(id);
  if (!w) return;
  patch(id, { rect: { ...r, aw: a.w, ah: a.h }, mode: 'free', cell: undefined });
  desk.set((d) => ({ ...d, sizes: { ...d.sizes, [w.app]: { w: Math.round(r.w), h: Math.round(r.h) } } }));
}
export const setMode = (id: string, mode: Mode, cell?: Cell): void => patch(id, { mode, cell, min: false });
/** Puts a window into a part of the screen. Where that is too small for it, it takes the smallest part that fits. */
export function setCell(id: string, cell: Cell): void {
  const w = getWin(id);
  if (!w) return;
  const fit = fitting(cell, minOf(w.app), area.get());
  if (fit !== cell) notify({ key: 'DSK-02-E1', text: tr('shell', 'arrange.tooSmall'), body: tr('shell', 'arrange.tooSmallNext') });
  const m = modeOf(fit);
  setMode(id, m.mode, m.cell);
}
/** Several parts at once, after a shared edge was moved. */
export const setCells = (l: Map<string, Cell>): void => desk.set((d) => ({ ...d, windows: d.windows.map((w) => {
  const c = l.get(w.id);
  return c ? { ...w, ...modeOf(c), ...(modeOf(c).cell ? {} : { cell: undefined }) } : w;
}) }));
export const setTitle = (id: string, title: string): void => {
  if (getWin(id)?.title !== title) patch(id, { title });
};
export const minimise = (id: string): void => patch(id, { min: true });
export const toggleMax = (id: string): void => setMode(id, getWin(id)?.mode === 'max' ? 'free' : 'max');
/** Half, then two thirds, then one third. */
export function snap(id: string, side: 'left' | 'right'): void {
  const m = getWin(id)?.mode;
  setCell(id, cellOf({ mode: m === side ? `${side}6` : m === `${side}6` ? `${side}3` : side })!);
}

type Navigate = (id: string, how: 'push' | 'replace') => void;
let navigate: Navigate = () => {};
export const onNavigate = (fn: Navigate): void => {
  navigate = fn;
};
export function setParams(id: string, params: Params, o: { replace?: boolean; whole?: boolean; silent?: boolean } = {}): void {
  const w = getWin(id);
  if (!w) return;
  const next = Object.fromEntries(Object.entries(o.whole ? params : { ...w.params, ...params }).filter(([, v]) => v !== undefined && v !== ''));
  if (stable(next) === stable(w.params)) return;
  patch(id, { params: next });
  if (!o.silent) navigate(id, o.replace ? 'replace' : 'push');
}

/** Asks once if there is unsaved text. False if the person wants to stay. */
export async function closeWin(id: string): Promise<boolean> {
  const w = getWin(id);
  if (!w) return true;
  const u = unsaved.get(id);
  if (u) {
    const c = (k: string) => tr('core', k, { name: u.name });
    const a = await ask(u.save
      ? { title: c('win.unsaved'), body: c('win.unsavedBody'), verb: c('win.save'), other: { verb: c('win.discard'), danger: true }, keep: c('win.stay') }
      : { title: c('win.unsaved'), body: c('win.unsavedBody'), verb: c('win.discard'), danger: true, keep: c('win.stay') });
    if (a === 'no') return false;
    if (a === 'yes' && u.save) {
      try {
        await u.save();
      } catch (e) {
        notifyFault(e);
        return false;
      }
    }
  }
  unsaved.delete(id);
  closed.push(w);
  if (closed.length > 10) closed.shift();
  desk.set((d) => ({ ...d, windows: d.windows.filter((x) => x.id !== id), stack: d.stack.filter((x) => x !== id) }));
  return true;
}
export const lastClosed = (): Win | undefined => closed.findLast((w) => allowedApp(w.app));
export function reopen(): boolean {
  const w = lastClosed();
  if (!w) return false;
  closed.splice(closed.indexOf(w), 1);
  desk.set((d) => ({ ...d, windows: [...d.windows, { ...w, min: false, space: d.space }], stack: [...d.stack, w.id] }));
  return true;
}
export async function closeAll(app?: string): Promise<void> {
  for (const w of hereOf(desk.get())) if ((!app || w.app === app) && !(await closeWin(w.id))) return;
}

/** Name of the application and what the window shows. */
export function winTitle(w: Win): string {
  const a = knownApp(w.app);
  const name = a ? appTitle(a) : w.app;
  return w.title ? `${name}: ${w.title}` : name;
}

// ---- Dock ------------------------------------------------------------------

const standard = ['FIL', 'TRM', 'EDT', 'PRJ', 'MON'];
/** Files, terminal, editor, projects, monitor, as far as they exist. */
export const defaultPins = (): Pin[] => {
  const apps = allowedApps();
  const five = standard.flatMap((m) => apps.filter((a) => a.module === m).slice(0, 1));
  return (five.length ? five : apps.slice(0, 5)).map((a) => ({ app: a.id }));
};
export const pinsOf = (d: Desk): Pin[] => d.pins ?? defaultPins();
export const pinKey = (p: Pin): string => ('app' in p ? `app:${p.app}` : `${p.object.kind}:${p.object.id}`);
export const setPins = (fn: (p: Pin[]) => Pin[]): void => desk.set((d) => ({ ...d, pins: fn(pinsOf(d)) }));
export const addPin = (p: Pin): void => setPins((l) => (l.some((x) => pinKey(x) === pinKey(p)) ? l : [...l, p]));
export const dropPin = (key: string): void => setPins((l) => l.filter((x) => pinKey(x) !== key));
/** Moves among the pins that are visible now; hidden ones keep their place. */
export function movePin(key: string, to: string): void {
  setPins((l) => {
    const from = l.findIndex((x) => pinKey(x) === key);
    const at = l.findIndex((x) => pinKey(x) === to);
    if (from < 0 || at < 0) return l;
    const n = [...l];
    n.splice(at, 0, ...n.splice(from, 1));
    return n;
  });
}

// ---- Stored form -----------------------------------------------------------

export interface Layout {
  v: 1;
  desk: Desk;
  look: Look;
}
export const pack = (): Layout => ({ v: 1, desk: desk.get(), look: sharedLook() });

const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v);
const num = (v: unknown, or: number) => (typeof v === 'number' && Number.isFinite(v) ? v : or);
const text = (v: unknown, max: number) => (typeof v === 'string' ? v.slice(0, max) : '');
export const SPACES = 12;
export const BIN_DAYS = 7;

/** Reads a stored layout. Whatever does not fit is left out instead of breaking the desktop. */
export function unpack(raw: unknown): { desk: Desk; look: Partial<Look> } | null {
  if (!obj(raw) || raw['v'] !== 1 || !obj(raw['desk'])) return null;
  const d = raw['desk'];
  // Nothing of it can be read: that is damage and not an empty desktop.
  const isWin = (w: unknown) => obj(w) && typeof w['id'] === 'string' && typeof w['app'] === 'string' && obj(w['rect']);
  if (!Array.isArray(d['windows']) || (d['windows'].length > 0 && !d['windows'].some(isWin))) return null;
  const readSpace = (v: unknown): Space[] => {
    if (!obj(v) || typeof v['id'] !== 'string' || !v['id'] || v['id'].length > 40) return [];
    const p = v['project'];
    return [{ id: v['id'], name: text(v['name'], 40), ...(obj(p) && typeof p['id'] === 'string' && { project: { id: p['id'], name: text(p['name'], 200), ...(typeof p['path'] === 'string' && { path: p['path'] }) } }) }];
  };
  const list = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);
  let spaces = list(d['spaces']).flatMap(readSpace);
  spaces = spaces.filter((x, i) => spaces.findIndex((y) => y.id === x.id) === i).slice(0, SPACES);
  if (!spaces.length) spaces = emptyDesk.spaces;
  const readWin = (w: unknown): Win[] => {
    if (!obj(w) || typeof w['id'] !== 'string' || typeof w['app'] !== 'string' || !allowedApp(w['app']) || !obj(w['rect'])) return [];
    const r = w['rect'];
    const cell = readCell(w['cell']);
    const mode = modes.includes(w['mode'] as Mode) && (w['mode'] !== 'cell' || cell) ? (w['mode'] as Mode) : 'free';
    return [{
      id: w['id'], app: w['app'], params: obj(w['params']) ? w['params'] : {}, title: typeof w['title'] === 'string' ? w['title'] : '', min: w['min'] === true, mode, ...(mode === 'cell' && { cell: cell! }),
      rect: { x: num(r['x'], 40), y: num(r['y'], 40), w: Math.max(240, num(r['w'], 800)), h: Math.max(160, num(r['h'], 500)), aw: num(r['aw'], 0), ah: num(r['ah'], 0) },
      // A window whose workspace is missing comes to the first one instead of getting lost.
      space: spaces.some((x) => x.id === w['space']) ? (w['space'] as string) : spaces[0]!.id, ...(w['all'] === true && { all: true }),
    }];
  };
  const some = list(d['windows']).flatMap(readWin);
  const windows = some.filter((w, i) => some.findIndex((x) => x.id === w.id) === i).slice(0, 60);
  const bin = list(d['bin']).flatMap((b): Binned[] => {
    if (!obj(b) || typeof b['at'] !== 'number' || Date.now() - b['at'] > BIN_DAYS * 86_400_000) return [];
    const space = readSpace(b['space'])[0];
    return space ? [{ space, at: b['at'], windows: list(b['windows']).flatMap(readWin) }] : [];
  }).slice(-SPACES);
  const ids = new Set(windows.map((w) => w.id));
  const stack = [...new Set((Array.isArray(d['stack']) ? d['stack'] : []).filter((x): x is string => ids.has(x as string)))];
  const pins = Array.isArray(d['pins']) ? d['pins'].filter((p): p is Pin => obj(p) && (typeof p['app'] === 'string' || (obj(p['object']) && typeof p['object']['id'] === 'string' && typeof p['object']['kind'] === 'string'))) : null;
  return {
    desk: {
      windows, stack: [...windows.map((w) => w.id).filter((x) => !stack.includes(x)), ...stack], pins,
      sizes: obj(d['sizes']) ? (d['sizes'] as Desk['sizes']) : {}, used: obj(d['used']) ? (d['used'] as Desk['used']) : {}, recent: Array.isArray(d['recent']) ? d['recent'].filter((x) => typeof x === 'string') : [],
      spaces, space: spaces.some((x) => x.id === d['space']) ? (d['space'] as string) : spaces[0]!.id, bin,
    },
    look: readLook(raw['look']),
  };
}
export const sweepDrafts = drafts.sweep;
