import { me } from './me.ts';
import { store, useStore } from './store.ts';

/**
 * What the person has just done on this page, as a program would say it. It
 * answers "how do I do this by interface" (API-01). It stays in the memory of
 * this page, forgets secrets before it remembers anything, and is empty after
 * a lock or a sign-out.
 */
export interface Recent {
  id: number;
  action: string;
  input: Record<string, unknown>;
  at: number;
  /** Something was left out: a secret, or a long text. */
  less: boolean;
}

const most = 20;
const secret = /pass|secret|token|code|key|private|proof|content|value|credential|cookie|auth/i;
const longest = 300;
const list = store<Recent[]>([]);
let id = 0;

/** Copies a value without everything that could be a secret. */
function clean(v: unknown, left: { less: boolean }, deep = 0): unknown {
  if (typeof v === 'string' && v.length <= longest) return v;
  if (v === null || typeof v === 'number' || typeof v === 'boolean') return v;
  if (typeof v !== 'object' || deep > 6) {
    left.less = true;
    return undefined;
  }
  if (Array.isArray(v)) {
    if (v.length > 50) left.less = true;
    return v.slice(0, 50).map((x) => clean(x, left, deep + 1)).filter((x) => x !== undefined);
  }
  const out: Record<string, unknown> = {};
  for (const [k, x] of Object.entries(v)) {
    if (x === undefined) continue;
    const y = secret.test(k) && typeof x !== 'boolean' ? undefined : clean(x, left, deep + 1);
    if (y === undefined) left.less = true;
    else out[k] = y;
  }
  return out;
}

/** Called for every wish that is not a mere reading, once it has worked. */
export function remember(action: string, input: unknown): void {
  // Signing in and out is nobody's example.
  if (/^(iam|desktop|settings\.personal|api|hlp)\./.test(action)) return;
  const left = { less: false };
  const copy = clean(input ?? {}, left);
  const entry: Recent = { id: ++id, action, input: (copy ?? {}) as Record<string, unknown>, at: Date.now(), less: left.less };
  list.set((l) => [entry, ...l.filter((x) => x.action !== action || JSON.stringify(x.input) !== JSON.stringify(entry.input))].slice(0, most));
}

// Locking and signing out take the person away, a sign-in brings another one.
let whose = '';
me.on(() => {
  const now = me.get()?.person.id ?? '';
  if (now !== whose) list.set([]);
  whose = now;
});

export const useRecent = (): Recent[] => useStore(list);
