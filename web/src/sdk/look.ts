import { store, useStore } from './store.ts';

export type Arrangement = 'halves' | 'thirds' | 'quarters' | 'main' | 'own';
export type QuickSwitch = 'theme' | 'quiet' | 'connection' | 'lock' | 'textSize' | 'density' | 'motion' | 'share' | 'raise';

/** How the desktop looks and behaves for this person. Stored with the layout on the server. */
export interface Look {
  theme: 'device' | 'light' | 'dark' | 'contrast';
  density: 'comfortable' | 'normal' | 'compact';
  /** Percent, 80 to 200. */
  textSize: number;
  motion: 'device' | 'full' | 'reduced' | 'none';
  /** '#rrggbb', or '' for the colour of the theme. */
  accent: string;
  /** `picture` is the mark of the stored one. */
  background: 'chart' | 'plain' | 'picture';
  picture: string;
  windowStyle: 'windows' | 'single';
  dockPosition: 'bottom' | 'left' | 'right';
  dockHides: boolean;
  /** What the edges of the screen offer while a window is dragged. */
  arrangement: Arrangement;
  /** Pixels between windows that lie side by side, 0 to 24. */
  gap: number;
  grid: { cols: number; rows: number };
  restore: 'everything' | 'workspace' | 'nothing';
  interrupting: 'errors' | 'normal' | 'everything';
  /** Hours without interruptions, "22:00" to "07:00". */
  quiet: { from: string; to: string } | null;
  connectionDetail: 'symbol' | 'delay';
  preset: 'nova' | 'editor' | 'minimal';
  /** Own combinations by the name of the action; '' takes the combination away. */
  keys: Record<string, string>;
  quick: QuickSwitch[];
}
export const defaultLook: Look = {
  theme: 'device', density: 'normal', textSize: 100, motion: 'device', accent: '', background: 'chart', picture: '', windowStyle: 'windows', dockPosition: 'bottom', dockHides: false,
  arrangement: 'halves', gap: 8, grid: { cols: 3, rows: 2 }, restore: 'everything', interrupting: 'normal', quiet: null, connectionDetail: 'delay', preset: 'nova', keys: {}, quick: ['theme', 'quiet', 'connection', 'lock'],
};
const quickSwitches: QuickSwitch[] = ['theme', 'quiet', 'connection', 'lock', 'textSize', 'density', 'motion', 'share', 'raise'];

const choices: { [K in keyof Look]?: readonly Look[K][] } = {
  theme: ['device', 'light', 'dark', 'contrast'], density: ['comfortable', 'normal', 'compact'], motion: ['device', 'full', 'reduced', 'none'], background: ['chart', 'plain', 'picture'],
  windowStyle: ['windows', 'single'], dockPosition: ['bottom', 'left', 'right'], arrangement: ['halves', 'thirds', 'quarters', 'main', 'own'], restore: ['everything', 'workspace', 'nothing'],
  interrupting: ['errors', 'normal', 'everything'], connectionDetail: ['symbol', 'delay'], preset: ['nova', 'editor', 'minimal'],
};
const whole = (v: unknown, min: number, max: number) => typeof v === 'number' && Number.isInteger(v) && v >= min && v <= max;
const hour = (v: unknown) => typeof v === 'string' && /^([01]\d|2[0-3]):[0-5]\d$/.test(v);
const obj = (v: unknown): v is Record<string, unknown> => !!v && typeof v === 'object' && !Array.isArray(v);
const checks: { [K in keyof Look]?: (v: unknown) => boolean } = {
  textSize: (v) => whole(v, 80, 200), accent: (v) => v === '' || (typeof v === 'string' && /^#[0-9a-f]{6}$/.test(v)), picture: (v) => typeof v === 'string' && v.length <= 64, dockHides: (v) => typeof v === 'boolean',
  gap: (v) => whole(v, 0, 24), grid: (v) => obj(v) && whole(v['cols'], 1, 6) && whole(v['rows'], 1, 4), quiet: (v) => v === null || (obj(v) && hour(v['from']) && hour(v['to'])),
  keys: (v) => obj(v) && Object.values(v).every((x) => typeof x === 'string' && x.length <= 40), quick: (v) => Array.isArray(v) && v.every((x) => quickSwitches.includes(x as QuickSwitch)) && new Set(v).size === v.length,
};
/** Takes only what fits from a stored look: it may come from another version or be damaged. */
export function readLook(raw: unknown): Partial<Look> {
  if (!obj(raw)) return {};
  return Object.fromEntries((Object.keys(defaultLook) as (keyof Look)[]).flatMap((k) => {
    const v = raw[k];
    return Object.hasOwn(raw, k) && (choices[k] ? (choices[k] as readonly unknown[]).includes(v) : checks[k]!(v)) ? [[k, v]] : [];
  }));
}

export const look = store<Look>(defaultLook);
export const useLook = (): Look => useStore(look);
/** Applies at once in all windows and is stored by the shell. */
export const setLook = (patch: Partial<Look>): void => look.set((l) => ({ ...l, ...patch }));

// ---- A difference for this device (DSK-10) -----------------------------------

const KEY = 'nova.look.device';
export const deviceKeys = ['theme', 'density', 'textSize', 'motion', 'accent'] as const satisfies (keyof Look)[];
const pick = (l: Partial<Look>): Partial<Look> => Object.fromEntries(deviceKeys.flatMap((k) => (k in l ? [[k, l[k]]] : [])));
const stored = (): Partial<Look> | null => {
  try {
    const s = localStorage.getItem(KEY);
    return s ? pick(readLook(JSON.parse(s))) : null;
  } catch {
    return null;
  }
};
/** Whether colours, sizes and movement on this device differ from the person's others. */
export const ownDevice = store(false);
/** What the other devices use, as long as this one differs. */
let others: Partial<Look> = {};

/** Puts the look of the server into this page, together with what differs here. */
export function takeLook(server: Partial<Look>): void {
  const all = { ...defaultLook, ...server };
  const own = stored();
  others = pick(all);
  ownDevice.set(!!own);
  look.set({ ...all, ...own });
}
/** The look as the other devices shall get it. */
export const sharedLook = (l: Look = look.get()): Look => (ownDevice.get() ? { ...l, ...others } : l);
export function setOwnDevice(on: boolean): void {
  if (on === ownDevice.get()) return;
  if (on) others = pick(look.get());
  ownDevice.set(on);
  if (!on) setLook(others);
  keepDevice();
}
export function keepDevice(): void {
  try {
    if (ownDevice.get()) localStorage.setItem(KEY, JSON.stringify(pick(look.get())));
    else localStorage.removeItem(KEY);
  } catch {
    // Without storage the difference lasts until the page is closed.
  }
}

/** Whether movement should be left out now. */
export function calm(): boolean {
  const m = look.get().motion;
  return m === 'none' || m === 'reduced' || (m === 'device' && !!globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches);
}
