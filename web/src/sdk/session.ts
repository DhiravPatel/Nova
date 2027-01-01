import { can as allowed } from './me.ts';
import { invalidateAll } from './cache.ts';
import { localFault } from './fault.ts';
import { live, type Hello } from './live.ts';
import { me, type Me } from './me.ts';
import { store } from './store.ts';
import { wish } from './wish.ts';

export { allowed };

/** Set by lock.ts: this tab was locked without a connection, and a reload does not open it. */
let locked = () => false;
export const setLocked = (fn: () => boolean): void => void (locked = fn);

/** starting → out (sign-in page) or in (desktop). expired: the desktop stays loaded behind the sign-in page. locked: nothing of the desktop is left in the page. */
export interface Session {
  state: 'starting' | 'unreachable' | 'out' | 'in' | 'expired' | 'locked';
  hello: Hello | null;
  /** Why somebody has to sign in again after the lock screen (IAM-07). */
  why?: 'ended' | 'failures' | 'emergency';
}
export const session = store<Session>({ state: 'starting', hello: null });

/** Asks the server who we are and opens the desktop or the sign-in page. */
export async function startSession(): Promise<void> {
  let hello: Hello;
  try {
    hello = await live.greet();
  } catch {
    session.set((s) => ({ ...s, state: 'unreachable' }));
    return;
  }
  session.set((s) => ({ ...s, hello }));
  if (!hello.signedIn) {
    session.set({ state: 'out', hello });
    return;
  }
  if (locked()) return session.set({ state: 'locked', hello });
  try {
    await enter();
  } catch (e) {
    const code = (e as { code?: string }).code;
    session.set({ hello, state: code === 'SIGNED-OUT' ? 'out' : code === 'LOCKED' ? 'locked' : 'unreachable' });
  }
}

async function enter() {
  const before = me.get();
  const now = await wish<Me>('me.get', {}, { interactive: false, reading: true });
  if (before && before.person.id !== now.person.id) {
    // Somebody else signed in: nothing of the former person may stay on the screen.
    location.reload();
    return;
  }
  me.set(now);
  live.start();
  session.set((s) => ({ hello: s.hello, state: 'in' }));
  if (before) invalidateAll();
}

/**
 * The sign-in page calls this after the server has set the session cookie.
 * The desktop opens, or continues where it was if the session had expired.
 */
export async function completeSignIn(): Promise<void> {
  const hello = await live.greet();
  session.set((s) => ({ ...s, hello }));
  if (!hello.signedIn) throw localFault('signedOut');
  await enter();
}

/** Called when the server says that the session is over. Typed text stays in the hidden desktop. */
export function sessionEnded(): void {
  live.stop();
  session.set((s) => (s.state === 'in' ? { ...s, state: 'expired' } : s.state === 'expired' || s.state === 'locked' ? s : { ...s, state: 'out' }));
}

/** Ends the session on purpose. */
export async function signOut(): Promise<void> {
  await wish('iam.signOut', {});
  live.stop();
  location.reload();
}

export async function refreshMe(): Promise<void> {
  try {
    const now = await wish<Me>('me.get', {}, { interactive: false, reading: true });
    const before = me.get();
    me.set(now);
    // Other rights give other answers: every open view asks again.
    if (before && before.permissions.toSorted().join() !== now.permissions.toSorted().join()) invalidateAll();
  } catch {
    // The old picture stays; the next event or connection asks again.
  }
}

live.onSignedOut = sessionEnded;
// Several streams end at the same moment, so one question is enough.
let soon: ReturnType<typeof setTimeout> | undefined;
live.onWithdrawn = () => {
  clearTimeout(soon);
  soon = setTimeout(() => session.get().state === 'in' && void refreshMe(), 100);
};
