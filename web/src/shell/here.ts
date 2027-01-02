import { around, type Around } from '@/sdk/here.ts';
import { store, uuid } from '@/sdk/store.ts';
import { onEvent, share, type ObjectRef } from '@/sdk/streams.ts';
import { wish } from '@/sdk/wish.ts';
import { desk } from './desk.ts';
import { thingOf } from './links.ts';
import { allowedApp } from './registry.ts';

/** One person in a shared shell (COL-02). */
export interface SharePerson { person: string; name: string; may: 'own' | 'type' | 'watch'; here: boolean; colour: number; typing: boolean }
export interface SharedShell { id: string; title: string; shell?: string; mine: boolean; may: 'own' | 'type' | 'watch'; raised: boolean; until: string; owner: string; held: boolean; people: SharePerson[]; ended?: string }

/** Shells that are shared with this person, or by them. */
export const shares = store<SharedShell[]>([]);

/** What the windows show now. Minimised ones are put away, so nobody is told of them. */
export function openThings(): ObjectRef[] {
  const out = new Map<string, ObjectRef>();
  for (const w of desk.get().windows) {
    const t = w.min ? null : thingOf(allowedApp(w.app), w.params);
    if (t) out.set(`${t.kind} ${t.id}`, { kind: t.kind, id: t.id, name: '' });
  }
  return [...out.values()].slice(0, 20);
}

/** Tells the server what is open here and keeps what the others have open. Nothing of this is stored. */
export function startHere(): () => void {
  const window = uuid();
  let told = '';
  let timer: ReturnType<typeof setTimeout> | undefined;
  const tell = (again = false) => {
    const open = openThings();
    const text = JSON.stringify(open);
    if (!again && text === told) return;
    told = text;
    void wish('presence.open', { window, open }, { interactive: false }).catch(() => { told = ''; });
  };
  const soon = () => { clearTimeout(timer); timer = setTimeout(tell, 500); };
  const load = () => void wish<SharedShell[]>('share.list', {}, { interactive: false, reading: true }).then((l) => shares.set(l), () => undefined);
  const ends = [
    share('presence.watch', { window }, { onMessage: (d) => { if (!around.get()) soon(); around.set(d as Around); }, onOpen: () => { told = ''; soon(); }, onEnd: () => around.set(null) }),
    desk.on(soon),
    onEvent('share.*', load, load),
  ];
  load();
  // The server forgets after five minutes what was not said again.
  const beat = setInterval(() => tell(true), 120_000);
  return () => { ends.forEach((e) => e()); clearInterval(beat); clearTimeout(timer); around.set(null); shares.set([]); };
}
