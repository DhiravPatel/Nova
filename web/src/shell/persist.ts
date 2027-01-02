import { live } from '@/sdk/live.ts';
import { keepDevice, look, readLook, sharedLook, takeLook } from '@/sdk/look.ts';
import { toFault } from '@/sdk/fault.ts';
import { beforeLock, onLock } from '@/sdk/lock.ts';
import { me } from '@/sdk/me.ts';
import { transport } from '@/sdk/transport.ts';
import { wish } from '@/sdk/wish.ts';
import { stable, store } from '@/sdk/store.ts';
import { elsewhere, mayStore, page, place } from './continue.ts';
import { desk, emptyDesk, isHere, pack, unpack, unsaved, type Layout } from './desk.ts';
import { serverMark } from './links.ts';

const LOOK = 'nova.look';
/** The look of the last visit, so that the first picture has the right theme. */
export function recallLook(): void {
  try {
    takeLook(readLook(JSON.parse(localStorage.getItem(LOOK) ?? '{}')));
  } catch {
    // The standard look is fine.
  }
}

let loaded = false;
let saved = '';
let timer: ReturnType<typeof setTimeout> | undefined;
/** The next stored layout replaces something worth keeping. */
let keep = false;
/** The stored layout could not be read: the person is asked what to go on with (DSK-06-E2). */
export const damaged = store(false);
export const earlierOpen = store(false);

const OWN = 'nova.desk';
/** The layout of a tab that keeps its own one. It is gone when the tab is closed. */
const ownLayout = (): unknown => {
  try {
    return place.get().state === 'both' ? JSON.parse(sessionStorage.getItem(OWN) ?? 'null') : null;
  } catch {
    return null;
  }
};

/** Reads the stored desktop. False: the server did not answer, and nothing may be written over the old one. */
export async function loadLayout(o: { anew?: boolean } = {}): Promise<boolean> {
  const before = stable(pack());
  let raw: { layout: unknown; damaged?: boolean; server?: string };
  try {
    raw = await wish<typeof raw>('desktop.layout.get', {}, { interactive: false, reading: true });
  } catch {
    return false;
  }
  loaded = true;
  if (raw.server) serverMark.set(raw.server);
  const own = ownLayout();
  const l = unpack(own ?? raw.layout);
  if (raw.damaged || (raw.layout && !l && !own)) {
    damaged.set(true);
    keep = true;
  }
  // Whoever has already opened something while waiting keeps that.
  if (l && (o.anew || stable(pack()) === before)) {
    takeLook(l.look);
    const { restore } = look.get();
    desk.set(restore === 'nothing' && !o.anew ? { ...l.desk, windows: [], stack: [] }
      : restore === 'workspace' && !o.anew ? { ...l.desk, windows: l.desk.windows.filter((w) => isHere(l.desk, w)) } : l.desk);
  }
  saved = l ? stable(pack()) : '';
  return true;
}
/** Goes on with one of the earlier layouts. The present one is kept among them. */
export async function restoreEarlier(id: number): Promise<boolean> {
  const raw = await wish<{ layout: unknown }>('desktop.layouts.get', { id }, { interactive: false, reading: true });
  const l = unpack(raw.layout);
  if (!l) return false;
  keep = true;
  desk.set(l.desk);
  return true;
}
const body = (layout: Layout) => ({ layout, page, ...(keep && { keep }) });

async function save() {
  if (!loaded) return void loadLayout();
  const layout = pack();
  const now = stable(layout);
  if (place.get().state === 'both') {
    try {
      sessionStorage.setItem(OWN, now);
    } catch {
      // Without storage this desktop ends with its tab.
    }
  }
  if (now === saved || me.get()?.session.display || !mayStore() || live.state.get().phase === 'lost') return;
  try {
    await wish('desktop.layout.set', body(layout), { interactive: false });
    saved = now;
    keep = false;
  } catch (e) {
    if (toFault(e).code === 'DSK-ELSEWHERE') elsewhere();
    // Otherwise harmless changes wait: the next change or the returning connection tries again.
  }
}
/** Sends the windows at once, for the lock screen. It reads them before it waits for anything. */
async function keepLayout(): Promise<void> {
  clearTimeout(timer);
  const now = pack();
  if (!loaded || !mayStore() || me.get()?.session.display || stable(now) === saved) return;
  await transport().fetch('/api/v1/wish/desktop.layout.set', { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json', 'X-Nova': '1' }, body: JSON.stringify({ input: body(now) }) });
}
/** Names of windows are contents as well. They come back from the server. */
function forgetLayout(): void {
  clearTimeout(timer);
  loaded = false;
  saved = '';
  desk.set(emptyDesk);
  unsaved.clear();
}
beforeLock(keepLayout);
onLock(forgetLayout);

const soon = () => {
  clearTimeout(timer);
  timer = setTimeout(() => void save(), 800);
};

export function startSaving(): () => void {
  const off = [
    desk.on(soon),
    look.on(() => {
      soon();
      keepDevice();
      try {
        localStorage.setItem(LOOK, JSON.stringify(sharedLook()));
      } catch {
        // Only the first picture of the next visit differs.
      }
    }),
    live.state.on(() => (live.state.get().phase === 'live' && loaded && stable(pack()) !== saved ? soon() : undefined)),
  ];
  const leave = () => {
    if (!loaded || !mayStore() || me.get()?.session.display || stable(pack()) === saved) return;
    void transport().fetch('/api/v1/wish/desktop.layout.set', { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json', 'X-Nova': '1' }, body: JSON.stringify({ input: body(pack()) }) }).catch(() => {});
  };
  addEventListener('pagehide', leave);
  return () => {
    off.forEach((f) => f());
    clearTimeout(timer);
    removeEventListener('pagehide', leave);
  };
}
