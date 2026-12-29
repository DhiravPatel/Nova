import { ask } from '@/sdk/questions.ts';
import { tr } from '@/i18n';
import { notifyFault } from '@/sdk/action.ts';
import { drafts } from '@/sdk/drafts.ts';
import { look, type Look } from '@/sdk/look.ts';
import { stable, store, uuid } from '@/sdk/store.ts';
import type { ObjectRef } from '@/sdk/streams.ts';
import type { Params, Unsaved } from '@/sdk/window.ts';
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
export type Mode = 'free' | 'max' | 'left' | 'left3' | 'left6' | 'right' | 'right3' | 'right6';
export interface Win {
  id: string;
  app: string;
  params: Params;
  title: string;
  rect: Rect;
  mode: Mode;
  min: boolean;
}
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
}
export const emptyDesk: Desk = { windows: [], stack: [], pins: null, sizes: {}, used: {}, recent: [] };
export const desk = store<Desk>(emptyDesk);
export const area = store<{ w: number; h: number }>({ w: 1200, h: 700 });
export const single = store(false);
export const unsaved = new Map<string, Unsaved>();
const closed: Win[] = [];

export const BAR = 36;
const patch = (id: string, p: Partial<Win>) => desk.set((d) => ({ ...d, windows: d.windows.map((w) => (w.id === id ? { ...w, ...p } : w)) }));
export const getWin = (id: string): Win | undefined => desk.get().windows.find((w) => w.id === id);

/** The front window that is not minimised. */
export function frontOf(d: Desk): Win | undefined {
  for (let i = d.stack.length - 1; i >= 0; i--) {
    const w = d.windows.find((x) => x.id === d.stack[i]);
    if (w && !w.min) return w;
  }
  return undefined;
}

/** Where a window is drawn now. The chosen position itself is not changed by a smaller screen. */
export function place(w: Win, a: { w: number; h: number }): { x: number; y: number; w: number; h: number } {
  const third = Math.round(a.w / 3);
  const half = Math.round(a.w / 2);
  switch (w.mode) {
    case 'max': return { x: 0, y: 0, w: a.w, h: a.h };
    case 'left': return { x: 0, y: 0, w: half, h: a.h };
    case 'left6': return { x: 0, y: 0, w: a.w - third, h: a.h };
    case 'left3': return { x: 0, y: 0, w: third, h: a.h };
    case 'right': return { x: half, y: 0, w: a.w - half, h: a.h };
    case 'right6': return { x: third, y: 0, w: a.w - third, h: a.h };
    case 'right3': return { x: a.w - third, y: 0, w: third, h: a.h };
    case 'free': {
      const r = w.rect;
      const ww = Math.min(r.w, a.w);
      const hh = Math.min(r.h, a.h);
      const smaller = a.w < r.aw || a.h < r.ah;
      const grip = 96;
      return smaller
        ? { x: Math.max(0, Math.min(r.x, a.w - ww)), y: Math.max(0, Math.min(r.y, a.h - hh)), w: ww, h: hh }
        : { x: Math.max(grip - ww, Math.min(r.x, a.w - grip)), y: Math.max(0, Math.min(r.y, a.h - BAR)), w: ww, h: hh };
    }
  }
}

export function focusWin(id: string): void {
  desk.set((d) => {
    const w = d.windows.find((x) => x.id === id);
    if (!w || (d.stack.at(-1) === id && !w.min)) return d;
    return { ...d, stack: [...d.stack.filter((x) => x !== id), id], windows: w.min ? d.windows.map((x) => (x.id === id ? { ...x, min: false } : x)) : d.windows };
  });
}

export function openWindow(app: string, params?: Params, o: { newWindow?: boolean } = {}): boolean {
  const def = allowedApp(app);
  if (!def) return false;
  const d = desk.get();
  const mine = d.stack.map((id) => d.windows.find((w) => w.id === id)!).filter((w) => w?.app === app);
  if (!o.newWindow && mine.length) {
    const same = params && mine.findLast((w) => stable(w.params) === stable(params));
    const target = same ?? (def.many && params ? undefined : mine.at(-1));
    if (target) {
      if (params && !same) setParams(target.id, params, { whole: true });
      focusWin(target.id);
      return true;
    }
  }
  const a = area.get();
  const size = d.sizes[app] ?? { w: def.width ?? 880, h: def.height ?? 580 };
  const w = Math.min(size.w, a.w);
  const h = Math.min(size.h, a.h);
  let x = Math.round((a.w - w) / 2);
  let y = Math.round((a.h - h) / 3);
  // A window that would lie exactly on another one is shifted.
  while (d.windows.some((o) => Math.abs(o.rect.x - x) < 8 && Math.abs(o.rect.y - y) < 8) && y + BAR * 2 < a.h) {
    x += 28;
    y += 28;
  }
  const win: Win = { id: uuid().slice(0, 8), app, params: params ?? {}, title: '', rect: { x, y, w, h, aw: a.w, ah: a.h }, mode: 'free', min: false };
  desk.set((s) => ({ ...s, windows: [...s.windows, win], stack: [...s.stack, win.id], used: { ...s.used, [app]: (s.used[app] ?? 0) + 1 } }));
  return true;
}

export function setRect(id: string, r: { x: number; y: number; w: number; h: number }): void {
  const a = area.get();
  const w = getWin(id);
  if (!w) return;
  patch(id, { rect: { ...r, aw: a.w, ah: a.h }, mode: 'free' });
  desk.set((d) => ({ ...d, sizes: { ...d.sizes, [w.app]: { w: Math.round(r.w), h: Math.round(r.h) } } }));
}
export const setMode = (id: string, mode: Mode): void => patch(id, { mode, min: false });
export const setTitle = (id: string, title: string): void => {
  if (getWin(id)?.title !== title) patch(id, { title });
};
export const minimise = (id: string): void => patch(id, { min: true });
export const toggleMax = (id: string): void => setMode(id, getWin(id)?.mode === 'max' ? 'free' : 'max');
/** Half, then two thirds, then one third. */
export function snap(id: string, side: 'left' | 'right'): void {
  const m = getWin(id)?.mode;
  setMode(id, m === side ? `${side}6` : m === `${side}6` ? `${side}3` : side);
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
  desk.set((d) => ({ ...d, windows: [...d.windows, { ...w, min: false }], stack: [...d.stack, w.id] }));
  return true;
}
export async function closeAll(app?: string): Promise<void> {
  for (const w of desk.get().windows) if ((!app || w.app === app) && !(await closeWin(w.id))) return;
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
export const pack = (): Layout => ({ v: 1, desk: desk.get(), look: look.get() });

const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v);
const num = (v: unknown, or: number) => (typeof v === 'number' && Number.isFinite(v) ? v : or);
const modes: Mode[] = ['free', 'max', 'left', 'left3', 'left6', 'right', 'right3', 'right6'];

/** Reads a stored layout. Whatever does not fit is left out instead of breaking the desktop. */
export function unpack(raw: unknown): { desk: Desk; look: Partial<Look> } | null {
  if (!obj(raw) || raw['v'] !== 1 || !obj(raw['desk'])) return null;
  const d = raw['desk'];
  const windows: Win[] = (Array.isArray(d['windows']) ? d['windows'] : []).flatMap((w: unknown): Win[] => {
    if (!obj(w) || typeof w['id'] !== 'string' || typeof w['app'] !== 'string' || !allowedApp(w['app']) || !obj(w['rect'])) return [];
    const r = w['rect'];
    return [{
      id: w['id'], app: w['app'], params: obj(w['params']) ? w['params'] : {}, title: typeof w['title'] === 'string' ? w['title'] : '', min: w['min'] === true,
      mode: modes.includes(w['mode'] as Mode) ? (w['mode'] as Mode) : 'free',
      rect: { x: num(r['x'], 40), y: num(r['y'], 40), w: Math.max(240, num(r['w'], 800)), h: Math.max(160, num(r['h'], 500)), aw: num(r['aw'], 0), ah: num(r['ah'], 0) },
    }];
  }).slice(0, 60);
  const ids = new Set(windows.map((w) => w.id));
  const stack = [...new Set((Array.isArray(d['stack']) ? d['stack'] : []).filter((x): x is string => ids.has(x as string)))];
  const pins = Array.isArray(d['pins']) ? d['pins'].filter((p): p is Pin => obj(p) && (typeof p['app'] === 'string' || (obj(p['object']) && typeof p['object']['id'] === 'string' && typeof p['object']['kind'] === 'string'))) : null;
  return {
    desk: {
      windows, stack: [...windows.map((w) => w.id).filter((x) => !stack.includes(x)), ...stack], pins,
      sizes: obj(d['sizes']) ? (d['sizes'] as Desk['sizes']) : {}, used: obj(d['used']) ? (d['used'] as Desk['used']) : {}, recent: Array.isArray(d['recent']) ? d['recent'].filter((x) => typeof x === 'string') : [],
    },
    look: obj(raw['look']) ? (raw['look'] as Partial<Look>) : {},
  };
}
export const sweepDrafts = drafts.sweep;
