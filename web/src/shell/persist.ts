import { live } from '@/sdk/live.ts';
import { defaultLook, look } from '@/sdk/look.ts';
import { beforeLock, onLock } from '@/sdk/lock.ts';
import { me } from '@/sdk/me.ts';
import { transport } from '@/sdk/transport.ts';
import { wish } from '@/sdk/wish.ts';
import { stable } from '@/sdk/store.ts';
import { desk, emptyDesk, pack, unpack, unsaved } from './desk.ts';

const LOOK = 'nova.look';
/** The look of the last visit, so that the first picture has the right theme. */
export function recallLook(): void {
  try {
    look.set({ ...defaultLook, ...(JSON.parse(localStorage.getItem(LOOK) ?? '{}') as object) });
  } catch {
    // The standard look is fine.
  }
}

let loaded = false;
let saved = '';
let timer: ReturnType<typeof setTimeout> | undefined;

/** Reads the stored desktop. False: the server did not answer, and nothing may be written over the old one. */
export async function loadLayout(): Promise<boolean> {
  const before = stable(pack());
  let raw: { layout: unknown };
  try {
    raw = await wish<{ layout: unknown }>('desktop.layout.get', {}, { interactive: false, reading: true });
  } catch {
    return false;
  }
  loaded = true;
  const l = unpack(raw.layout);
  // Whoever has already opened something while waiting keeps that.
  if (l && stable(pack()) === before) {
    look.set({ ...defaultLook, ...l.look });
    desk.set(look.get().restore === 'nothing' ? { ...l.desk, windows: [], stack: [] } : l.desk);
  }
  saved = l ? stable(pack()) : '';
  return true;
}

async function save() {
  if (!loaded) return void loadLayout();
  const now = stable(pack());
  if (now === saved || me.get()?.session.display || live.state.get().phase === 'lost') return;
  try {
    await wish('desktop.layout.set', { layout: pack() }, { interactive: false });
    saved = now;
  } catch {
    // Harmless changes wait: the next change or the returning connection tries again.
  }
}
/** Sends the windows at once, for the lock screen. It reads them before it waits for anything. */
async function keepLayout(): Promise<void> {
  clearTimeout(timer);
  const now = pack();
  if (!loaded || me.get()?.session.display || stable(now) === saved) return;
  await transport().fetch('/api/v1/wish/desktop.layout.set', { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json', 'X-Nova': '1' }, body: JSON.stringify({ input: { layout: now } }) });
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
      try {
        localStorage.setItem(LOOK, JSON.stringify(look.get()));
      } catch {
        // Only the first picture of the next visit differs.
      }
    }),
    live.state.on(() => (live.state.get().phase === 'live' && loaded && stable(pack()) !== saved ? soon() : undefined)),
  ];
  const leave = () => {
    if (!loaded || me.get()?.session.display || stable(pack()) === saved) return;
    void transport().fetch('/api/v1/wish/desktop.layout.set', { method: 'POST', keepalive: true, headers: { 'Content-Type': 'application/json', 'X-Nova': '1' }, body: JSON.stringify({ input: { layout: pack() } }) }).catch(() => {});
  };
  addEventListener('pagehide', leave);
  return () => {
    off.forEach((f) => f());
    clearTimeout(timer);
    removeEventListener('pagehide', leave);
  };
}
