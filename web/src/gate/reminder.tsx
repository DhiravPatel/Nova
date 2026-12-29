import { useEffect } from 'react';
import { openApp } from '@/sdk';
import { me } from '@/sdk/me.ts';
import { dismissNotice, notices, notify } from '@/sdk/notices.ts';
import { useStore } from '@/sdk/store.ts';
import { useCore } from '@/ui/base.ts';

const WEEK = 7 * 24 * 3600_000;
const FEW = 2;

/** Reminds of recovery codes until they are saved. Closing it hides it for a week, not longer. */
export default function Reminder() {
  const c = useCore();
  const person = useStore(me, (m) => m?.person.id);
  const left = useStore(me, (m) => m?.recovery?.left);
  const saved = useStore(me, (m) => m?.recovery?.saved);
  const text = left === undefined ? '' : left === 0 ? c('gate.recovery') : !saved ? c('gate.recoveryUnsaved') : left <= FEW ? c('gate.recoveryFew', { left }) : '';
  const body = c('gate.recoveryBody');
  const label = c('gate.recoveryOpen');
  useEffect(() => {
    const key = `nova.recovery.${person}`;
    let until = 0;
    try { until = Number(localStorage.getItem(key)); } catch { /* a browser without storage reminds each time */ }
    if (!text || (until > Date.now() && until <= Date.now() + WEEK)) return;
    const id = notify({ key: 'recovery', tone: 'warning', text, body, forMs: 0, action: { label, run: () => openApp('account', { tab: 'methods', open: 'recovery' }) } });
    let mine = false;
    const leave = notices.on(() => {
      const all = notices.get();
      // Four notices are visible at most; one that was pushed out was not closed by the person.
      if (mine || all.length > 3 || all.some((n) => n.id === id)) return;
      try { localStorage.setItem(key, String(Date.now() + WEEK)); } catch { /* as above */ }
    });
    return () => { mine = true; leave(); dismissNotice(id); };
  }, [person, text, body, label]);
  return null;
}
