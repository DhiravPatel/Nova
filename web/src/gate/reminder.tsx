import { useEffect } from 'react';
import { openApp } from '@/sdk';
import { format } from '@/sdk/format.ts';
import { me } from '@/sdk/me.ts';
import { dismissNotice, notices, notify, type Tone } from '@/sdk/notices.ts';
import { useStore } from '@/sdk/store.ts';
import { useCore } from '@/ui/base.ts';

const DAY = 24 * 3600_000;
const WEEK = 7 * DAY;
const FEW = 2;

/** A notice that stays until it is closed, and is then quiet for a while in this browser. An empty text shows nothing. */
function useLasting(key: string, store: string, quiet: number, n: { tone: Tone; text: string; body: string; label: string; run: () => unknown }) {
  const { tone, text, body, label, run } = n;
  useEffect(() => {
    let until = 0;
    try { until = Number(localStorage.getItem(store)); } catch { /* a browser without storage reminds each time */ }
    if (!text || (until > Date.now() && until <= Date.now() + quiet)) return;
    const id = notify({ key, tone, text, body, forMs: 0, action: { label, run } });
    let mine = false;
    const leave = notices.on(() => {
      const all = notices.get();
      // Four notices are visible at most; one that was pushed out was not closed by the person.
      if (mine || all.length > 3 || all.some((x) => x.id === id)) return;
      try { localStorage.setItem(store, String(Date.now() + quiet)); } catch { /* as above */ }
    });
    return () => { mine = true; leave(); dismissNotice(id); };
  }, [key, store, quiet, tone, text, body, label, run]);
}
const toCodes = () => openApp('account', { tab: 'methods', open: 'recovery' });
const toAccess = () => openApp('people', { tab: 'access' });

/** Reminds of recovery codes until they are saved, and of the end of one's own access in its last week. */
export default function Reminder() {
  const c = useCore();
  const person = useStore(me, (m) => m?.person.id);
  const left = useStore(me, (m) => m?.recovery?.left);
  const saved = useStore(me, (m) => m?.recovery?.saved);
  const endsAt = useStore(me, (m) => m?.endsAt);
  const text = left === undefined ? '' : left === 0 ? c('gate.recovery') : !saved ? c('gate.recoveryUnsaved') : left <= FEW ? c('gate.recoveryFew', { left }) : '';
  useLasting('recovery', `nova.recovery.${person}`, WEEK, { tone: 'warning', text, body: c('gate.recoveryBody'), label: c('gate.recoveryOpen'), run: toCodes });
  const near = !!endsAt && new Date(endsAt).getTime() - Date.now() < WEEK;
  // Another end is another reminder.
  useLasting('ends', `nova.ends.${person}.${endsAt}`, DAY, { tone: 'info', text: near ? c('ends.text', { time: format.dateTime(endsAt) }) : '', body: c('ends.body'), label: c('ends.show'), run: toAccess });
  return null;
}
