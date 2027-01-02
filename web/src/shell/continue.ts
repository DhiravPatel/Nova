import { tr } from '@/i18n';
import { isMac } from '@/sdk/window.ts';
import { onLock } from '@/sdk/lock.ts';
import { me } from '@/sdk/me.ts';
import { store, uuid } from '@/sdk/store.ts';
import { openChannel, type Channel } from '@/sdk/streams.ts';
import { wish } from '@/sdk/wish.ts';
import './texts.ts';

/**
 * One desktop, several devices (DSK-06). Only one page stores the layout.
 * mine: this one. ask: another one is active, and this page has just started.
 * left: another one has taken over. both: this page keeps its own, for itself.
 */
export interface Place { state: 'mine' | 'ask' | 'left' | 'both'; device: string; since: string }
export const place = store<Place>({ state: 'mine', device: '', since: '' });
export const mayStore = (): boolean => place.get().state === 'mine';

const PAGE = 'nova.page';
const BOTH = 'nova.both';
const session = (fn: (s: Storage) => string | null | void): string | null => {
  try {
    return fn(sessionStorage) ?? null;
  } catch {
    return null;
  }
};
/** The mark of this tab survives a reload, but a copied tab gets its own one: the mark is stored only while the page is left. */
export const page: string = session((s) => { const p = s.getItem(PAGE); s.removeItem(PAGE); return p; }) ?? uuid();
globalThis.addEventListener?.('pagehide', () => void session((s) => s.setItem(PAGE, page)));

/** "Firefox on Linux": enough to recognise the other device, and nothing more. */
export function deviceName(agent = navigator.userAgent): string {
  const browser = /Edg\//.test(agent) ? 'Edge' : /OPR\//.test(agent) ? 'Opera' : /Firefox\/|FxiOS/.test(agent) ? 'Firefox' : /Chrome\/|CriOS/.test(agent) ? 'Chrome' : /Safari\//.test(agent) ? 'Safari' : '';
  const system = /iPhone/.test(agent) ? 'iPhone' : /iPad/.test(agent) ? 'iPad' : /Android/.test(agent) ? 'Android' : isMac || /Mac OS/.test(agent) ? 'Mac' : /Windows/.test(agent) ? 'Windows' : /Linux/.test(agent) ? 'Linux' : '';
  return browser && system ? tr('shell', 'continue.device', { browser, system }) : browser || system || tr('shell', 'continue.otherDevice');
}

let again: () => Promise<unknown> = () => Promise.resolve();
/** Follows who stores the layout. `reload` reads it anew when this page takes over. */
export function followPlace(reload: () => Promise<unknown>): () => void {
  again = reload;
  // A screen on a wall stores nothing, so it disturbs nobody.
  if (me.get()?.session.display) return () => {};
  let first = true;
  if (session((s) => s.getItem(BOTH))) place.set((p) => ({ ...p, state: 'both' }));
  let timer: ReturnType<typeof setTimeout> | undefined;
  let ch: Channel;
  // Core ends the stream when it starts again. Without a new one, it would not know this page any more.
  const follow = () => { ch = openChannel('desktop.continue', { page, device: deviceName() }, {
    onEnd() { timer = setTimeout(follow, 3000); },
    onBytes() {},
    onMessage: (d) => {
      const o = d as { mine: boolean; device?: string; since?: string };
      const start = first;
      first = false;
      const now = place.get().state;
      if (o.mine) {
        // The other device went away before anybody answered.
        if (now === 'ask') void again().then(() => place.set((p) => ({ ...p, state: 'mine' })));
        return;
      }
      const other = { device: o.device || tr('shell', 'continue.otherDevice'), since: o.since ?? '' };
      if (now !== 'both') place.set({ state: now === 'ask' || start ? 'ask' : 'left', ...other });
    },
  }); };
  follow();
  return () => { clearTimeout(timer); ch.close(); };
}
/** This page goes on with the newest layout; the other one learns of it. */
export async function takeOver(): Promise<void> {
  await wish('desktop.take', { page, device: deviceName() }, { interactive: false });
  session((s) => s.removeItem(BOTH));
  await again();
  place.set((p) => ({ ...p, state: 'mine' }));
}
/** Two desktops: this one lives in this tab only and never writes over the other. */
export function keepBoth(): void {
  session((s) => s.setItem(BOTH, '1'));
  place.set((p) => ({ ...p, state: 'both' }));
}
/** The server says that another page owns the layout now. */
export const elsewhere = (): void => place.set((p) => (p.state === 'mine' ? { ...p, state: 'left' } : p));
onLock(() => place.set((p) => (p.state === 'both' ? p : { ...p, state: 'mine' })));
