import type { Params } from '@/sdk/window.ts';
import { desk, focusWin, frontOf, getWin, onNavigate, openWindow, setParams, type Win } from './desk.ts';

/** #/files?path=/etc&hidden~=true : text as it is, everything else as JSON behind "~". */
export function toHash(app: string, params: Params): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined) typeof v === 'string' ? q.set(k, v) : q.set(`${k}~`, JSON.stringify(v));
  const s = q.toString();
  return `#/${encodeURIComponent(app)}${s ? `?${s}` : ''}`;
}
export function fromHash(hash: string): { app: string; params: Params } | null {
  // An application has no "/" in its name; #/invite/… belongs to the pages before the desktop.
  const m = /^#\/([^?/]+)(?:\?(.*))?$/.exec(hash);
  if (!m) return null;
  const params: Params = {};
  for (const [k, v] of new URLSearchParams(m[2] ?? '')) {
    if (!k.endsWith('~')) params[k] = v;
    else {
      try {
        params[k.slice(0, -1)] = JSON.parse(v);
      } catch {
        // A damaged part of an address is left out.
      }
    }
  }
  try {
    return { app: decodeURIComponent(m[1]!), params };
  } catch {
    return null;
  }
}

const write = (w: Win | undefined, how: 'push' | 'replace') => {
  const url = w ? toHash(w.app, w.params) : location.pathname;
  if (w ? location.hash === url : !location.hash) return;
  history[how === 'push' ? 'pushState' : 'replaceState']({ win: w?.id }, '', url);
};

/** Keeps the address on the front window, so that going back and sharing work. */
export function startAddress(): () => void {
  onNavigate((id, how) => frontOf(desk.get())?.id === id && write(getWin(id), how));
  let front = frontOf(desk.get())?.id;
  const off = desk.on(() => {
    const w = frontOf(desk.get());
    if (w?.id === front) return;
    const first = front === undefined;
    front = w?.id;
    // Opening from the empty desktop is a step; on a phone "back" then leads home.
    write(w, first && w ? 'push' : 'replace');
  });
  const back = (e: PopStateEvent) => {
    const at = fromHash(location.hash);
    const id = (e.state as { win?: string } | null)?.win;
    if (!at) return;
    const w = id ? getWin(id) : undefined;
    if (w && w.app === at.app) {
      setParams(w.id, at.params, { whole: true, silent: true });
      front = w.id;
      focusWin(w.id);
    } else openWindow(at.app, at.params);
  };
  addEventListener('popstate', back);
  const start = fromHash(location.hash);
  if (start) openWindow(start.app, start.params);
  else write(frontOf(desk.get()), 'replace');
  return () => {
    off();
    removeEventListener('popstate', back);
    onNavigate(() => {});
  };
}
