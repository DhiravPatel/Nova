import { store, useStore } from './store.ts';

export type ServerLabel = 'production' | 'staging' | 'test' | 'personal' | (string & {});

export interface Me {
  person: { id: string; name: string; account: string; fullControl: boolean };
  roles: string[];
  permissions: string[];
  /** Seconds: without activity from now on, in any case, and until the screen is locked (0: never). `display`: this browser only shows things. */
  session: { id: string; confirmedUntil: string; idle?: number; limit?: number; lock?: number; display?: boolean };
  server: { name: string; label: ServerLabel; colour: string; production: boolean; lowMemory: boolean; version: string; mode: string; /** Of the server, for times beside one's own. */ zone?: string; /** Modules that are switched off, or only show things (SET-06). */ off?: string[]; viewOnly?: string[] };
  /** 'password': nothing else is possible until the password is changed. */
  must?: string;
  recovery?: { left: number; saved: boolean };
  /** Administrator rights for a short time, only in this browser (PRM-08). */
  raised?: { id: string; since: string; until: string; reason: string };
  /** Everybody was signed out, and no Owner has ended it yet (IAM-17). Only for those who can do something about it. */
  emergency?: boolean;
  /** When the last right of the person ends (PRM-06). */
  endsAt?: string;
}

export const me = store<Me | null>(null);

/** The signed-in person, their rights and the server. Only used behind the sign-in. */
export function useMe(): Me {
  const m = useStore(me);
  if (!m) throw new Error('useMe() needs a signed-in person');
  return m;
}

const has = (m: Me | null, p?: string | string[]) => !p || (Array.isArray(p) ? p.some((x) => has1(m, x)) : has1(m, p));
const has1 = (m: Me | null, p: string) => !!m && (p === 'signed-in' || m.permissions.includes(p));

/** True if the person has the permission; with a list, one of them is enough. The server decides again in any case. */
export const can = (permission?: string | string[]): boolean => has(me.get(), permission);
/** Like can(), and draws again when the rights change. */
export const useCan = (permission?: string | string[]): boolean => useStore(me, (m) => has(m, permission));
