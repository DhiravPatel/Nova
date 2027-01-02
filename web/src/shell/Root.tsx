import { lazy, StrictMode, Suspense, useEffect, useLayoutEffect, useState } from 'react';
import { accentFor, type Theme } from '@/sdk/colour.ts';
import { useLook } from '@/sdk/look.ts';
import { me } from '@/sdk/me.ts';
import { completeSignIn, session, startSession } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { useCore } from '@/ui/base.ts';
import { Button, useLate } from '@/ui';
import { invitation, moving } from '@/gate/link.ts';
import { gateWish } from '@/gate/wish.ts';
import { Notices, Questions } from './Hosts.tsx';
import { colourOf } from './ServerMark.tsx';
import { Shell } from './Shell.tsx';

const Gate = lazy(() => import('@/gate/index.tsx'));
const Invitation = lazy(() => import('@/gate/invitation.tsx'));
const Move = lazy(() => import('@/gate/move.tsx'));
const Lock = lazy(() => import('@/gate/lock.tsx'));
const MustChange = lazy(() => import('@/gate/must.tsx'));
const Pass = lazy(() => import('@/gate/pass.tsx'));
const Reminder = lazy(() => import('@/gate/reminder.tsx'));

/** Theme, density and text size stand on the root element, so that dialogs follow them as well. */
function useAppearance() {
  const l = useLook();
  const server = useStore(me, (m) => m?.server);
  useLayoutEffect(() => {
    const root = document.documentElement;
    const dark = matchMedia('(prefers-color-scheme: dark)');
    const more = matchMedia('(prefers-contrast: more)');
    const less = matchMedia('(prefers-reduced-motion: reduce)');
    const apply = () => {
      root.dataset['theme'] = l.theme !== 'device' ? l.theme : more.matches ? 'contrast' : dark.matches ? 'dark' : 'light';
      root.dataset['calm'] = l.motion === 'none' ? 'none' : String(l.motion === 'reduced' || (l.motion === 'device' && less.matches));
      root.dataset['density'] = l.density;
      root.style.setProperty('--text-size', String(l.textSize));
      const a = l.accent ? accentFor(l.accent, root.dataset['theme'] as Theme) : null;
      for (const [k, v] of [['--accent', a?.text], ['--accent-fill', a?.fill], ['--on-accent', a?.onFill], ['--tint', a?.tint]] as const) if (v) root.style.setProperty(k, v); else root.style.removeProperty(k);
    };
    apply();
    const all = [dark, more, less];
    all.forEach((m) => m.addEventListener('change', apply));
    return () => all.forEach((m) => m.removeEventListener('change', apply));
  }, [l.theme, l.motion, l.density, l.textSize, l.accent]);
  useLayoutEffect(() => {
    if (server) document.documentElement.style.setProperty('--server', colourOf(server));
  }, [server]);
}

export function Root() {
  const s = useStore(session);
  useAppearance();
  useEffect(() => void startSession(), []);
  const must = useStore(me, (m) => m?.must);
  // Somebody who comes from a protected address sees no desktop.
  const [guest] = useState(() => gateWish());
  const invited = useStore(invitation);
  const move = useStore(moving);
  const invite = invited || move;
  const inside = s.state === 'in' || s.state === 'expired';
  return (
    <>
      {/* After the end of a session the desktop stays loaded but unreachable, so that typed text is kept. */}
      {inside && <div hidden={s.state === 'expired' || !!invite} inert={s.state === 'expired' || !!invite} className="h-full">{must && s.hello ? <Suspense fallback={<Starting />}><MustChange hello={s.hello} /></Suspense> : guest && s.hello ? <Suspense fallback={<Starting />}><Pass hello={s.hello} {...guest} /></Suspense> : <Shell />}</div>}
      {/* The page behind a personal link goes before everything else, whoever is signed in here. */}
      {invite && s.hello && s.state !== 'starting' && s.state !== 'unreachable' && <Suspense fallback={<Starting />}>{invited ? <Invitation key={invited} hello={s.hello} token={invited} /> : <Move key={move} hello={s.hello} token={move} />}</Suspense>}
      {!invite && (s.state === 'out' || s.state === 'expired') && s.hello && (
        <Suspense fallback={<Starting />}><Gate hello={s.hello} why={s.why} reason={s.state === 'expired' ? 'expired' : s.hello.claimed ? 'signIn' : 'claim'} onSignedIn={completeSignIn} /></Suspense>
      )}
      {s.state === 'locked' && !invite && s.hello && <Suspense fallback={<Starting />}><Lock hello={s.hello} /></Suspense>}
      {s.state === 'starting' && <Starting />}
      {s.state === 'unreachable' && <Unreachable />}
      {s.state === 'in' && <Questions />}
      {s.state === 'in' && !must && !guest && !invite && <Suspense><Reminder /></Suspense>}
      <Notices />
    </>
  );
}

function Starting() {
  const c = useCore();
  return <div role="status" className="flex h-full items-center justify-center text-soft">{useLate(300) && c('start.loading')}</div>;
}
function Unreachable() {
  const c = useCore();
  useEffect(() => {
    const t = setInterval(() => void startSession(), 5000);
    return () => clearInterval(t);
  }, []);
  return (
    <main role="alert" className="flex h-full items-center justify-center p-6">
      <div className="max-w-sm"><h1 className="text-title font-semibold">{c('start.unreachable')}</h1><p className="mt-1 mb-4 text-soft">{c('start.unreachableBody')}</p><Button variant="primary" onClick={() => void startSession()}>{c('start.retry')}</Button></div>
    </main>
  );
}
export const App = () => <StrictMode><Root /></StrictMode>;
