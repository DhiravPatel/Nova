import { tr } from '@/i18n';
import { onActivity, onScreen, quietMs, tellTabs, wasActive } from './activity.ts';
import { clearCache } from './cache.ts';
import { toFault } from './fault.ts';
import { jobs } from './jobs.ts';
import { live } from './live.ts';
import { me } from './me.ts';
import { notices, notify } from './notices.ts';
import { questions } from './questions.ts';
import { session, setLocked, startSession } from './session.ts';
import { wish } from './wish.ts';

/**
 * The lock screen (IAM-07). Locking takes the content out of the page and out
 * of its memory; a cover could be removed with the tools of the browser. What
 * comes back after unlocking is asked from the server again.
 */
const FLAG = 'nova.locked';
const forget = new Set<() => void>();
let before: () => Promise<unknown> = () => Promise.resolve();

/** For modules that keep contents outside of components: fn has to throw them away. */
export const onLock = (fn: () => void): (() => void) => {
  forget.add(fn);
  return () => forget.delete(fn);
};
/** The desktop stores its windows before they go. */
export const beforeLock = (fn: () => Promise<unknown>): void => void (before = fn);

const flag = (on: boolean) => {
  try {
    if (on) sessionStorage.setItem(FLAG, '1');
    else sessionStorage.removeItem(FLAG);
  } catch {
    // Without storage a reload asks the server, which knows it as well.
  }
};
/** True if this tab was locked when it was last loaded, even if the server never heard of it. */
export const wasLocked = (): boolean => {
  try {
    return sessionStorage.getItem(FLAG) === '1';
  } catch {
    return false;
  }
};

/** Takes everything away at once. */
function empty(): void {
  flag(true);
  session.set((s) => ({ ...s, state: 'locked' }));
  live.stop();
  questions.set([]);
  notices.set([]);
  clearCache();
  jobs.set(new Map());
  me.set(null);
  for (const fn of [...forget]) fn();
  if (location.hash) history.replaceState(null, '', location.pathname + location.search);
}

/** Locks this browser. The screen is empty before the server has answered. */
export async function lockScreen(): Promise<void> {
  const m = me.get();
  if (session.get().state !== 'in' || !m || m.session.display) return;
  const saved = before(); // reads the windows now, before they are gone
  tellTabs('lock');
  empty();
  await Promise.race([saved.catch(() => undefined), new Promise((r) => setTimeout(r, 2000))]);
  await tellServer();
}

/** Without a connection the screen is locked here only, and the lock page repeats this. */
export async function tellServer(): Promise<boolean> {
  try {
    await wish('iam.lock', {}, { interactive: false, reading: true });
    return true;
  } catch (e) {
    return toFault(e).code !== 'OFFLINE' && toFault(e).code !== 'TOO-SLOW';
  }
}

/** The server, or another tab, has locked this browser. */
export function lockedElsewhere(): void {
  if (session.get().state !== 'in') return;
  void before().catch(() => undefined);
  empty();
}

/** After the server has unlocked the session. */
export async function unlocked(): Promise<void> {
  flag(false);
  wasActive();
  tellTabs('unlock');
  await startSession();
}

/** The session ended while the screen was locked. */
export function lockEnded(why: 'ended' | 'failures' | 'emergency'): void {
  flag(false);
  session.set((s) => ({ ...s, state: 'out', why, hello: s.hello && { ...s.hello, signedIn: false } }));
}

/** This browser was signed out together with everybody else (IAM-17-E2). */
export function signedOutToo(): void {
  live.stop();
  notices.set([]);
  lockEnded('emergency');
}

live.onLocked = lockedElsewhere;
setLocked(wasLocked);
onScreen((m) => {
  if (m === 'lock') lockedElsewhere();
  if (m === 'unlock' && session.get().state === 'locked') {
    flag(false);
    void startSession();
  }
});

// ---- Time without activity ---------------------------------------------------

interface Left { idle: number; limit: number; lock: number }
const WARN = 120;

/** Locks after the chosen time, and warns two minutes before the session ends (IAM-08). */
export function watchActivity(): () => void {
  let reported = Date.now();
  let ends = Infinity;
  const take = (l?: Partial<Left>) => {
    ends = l?.limit === undefined ? Infinity : Date.now() + l.limit * 1000;
  };
  take(me.get()?.session);
  const offMe = me.on(() => take(me.get()?.session));
  const report = () => {
    reported = Date.now();
    wish<Left>('iam.active', {}, { interactive: false, reading: true }).then(take, () => undefined);
  };
  const look = () => {
    const s = me.get()?.session;
    if (!s || session.get().state !== 'in' || s.display) return;
    const quiet = quietMs() / 1000;
    if (s.lock && quiet >= s.lock) return void lockScreen();
    const idle = s.idle ? s.idle - quiet : Infinity;
    const end = (ends - Date.now()) / 1000;
    const left = Math.min(idle, end);
    if (left <= WARN && left > 0) {
      const text = tr('core', 'session.ends', { minutes: Math.max(1, Math.ceil(left / 60)) });
      if (notices.get().some((n) => n.key === 'session-ends' && n.text === text)) return;
      notify({
        key: 'session-ends', tone: 'warning', forMs: 0, text, body: tr('core', end < idle ? 'session.endsLimit' : 'session.endsIdle'),
        action: end < idle ? undefined : { label: tr('core', 'session.stay'), run: () => { wasActive(); report(); } },
      });
    } else if (notices.get().some((n) => n.key === 'session-ends')) notices.set((l) => l.filter((n) => n.key !== 'session-ends'));
  };
  const off = onActivity(() => {
    // The first key after a pause counts at once, then one message each minute is enough.
    if (Date.now() - reported >= 60_000) report();
  });
  const timer = setInterval(look, 5000);
  const back = () => !document.hidden && look();
  document.addEventListener('visibilitychange', back);
  return () => {
    off();
    offMe();
    clearInterval(timer);
    document.removeEventListener('visibilitychange', back);
  };
}
