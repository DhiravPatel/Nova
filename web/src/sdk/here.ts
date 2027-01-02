import { store, useStore } from './store.ts';
import type { ObjectRef } from './streams.ts';

/** Somebody who is signed in, as the viewer may see them (COL-01). */
export interface HerePerson {
  person: string;
  name: string;
  state: 'present' | 'busy' | 'invisible';
  guest?: boolean;
  self?: boolean;
  /** What they have open, as far as the viewer may see it too. */
  open: ObjectRef[];
  /** What they change on production at this moment. */
  changing: ObjectRef[];
}
export interface Around { off: boolean; mine: HerePerson['state']; people: HerePerson[] }

/** Kept by the desktop. Empty while nothing is known. */
export const around = store<Around | null>(null);

export const atObject = (a: Around | null, fits: (o: ObjectRef) => boolean): HerePerson[] => a?.people.filter((p) => !p.self && [...p.open, ...p.changing].some(fits)) ?? [];

/** The others who have this thing open now. It says "has it open", never how long or how busy somebody is. */
export const useHere = (kind: string, id: string): HerePerson[] => {
  const a = useStore(around);
  return atObject(a, (o) => o.kind === kind && o.id === id);
};
