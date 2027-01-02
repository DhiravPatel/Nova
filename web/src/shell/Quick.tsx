import { ArrowDown, ArrowUp, Lock, LogOut, ShieldAlert, SlidersHorizontal, Wifi, WifiOff } from 'lucide-react';
import { useEffect, useState, type ReactNode } from 'react';
import { notifyFault, useAction } from '@/sdk/action.ts';
import { useWish } from '@/sdk/cache.ts';
import { format } from '@/sdk/format.ts';
import { lockScreen } from '@/sdk/lock.ts';
import { setLook, useLook, type Look, type QuickSwitch } from '@/sdk/look.ts';
import { useMe } from '@/sdk/me.ts';
import { refreshMe, signOut } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { useConnection } from '@/sdk/window.ts';
import { cx, useCore } from '@/ui/base.ts';
import { Button, Checkbox, IconButton, Segmented, Switch } from '@/ui';
import { openWindow } from './desk.ts';
import { sharing } from './feeds.ts';
import { lookOpen, panel, raiseOpen } from './panels.ts';
import { Side } from './Side.tsx';
import { useShell } from './texts.ts';

const all: QuickSwitch[] = ['theme', 'quiet', 'connection', 'lock', 'textSize', 'density', 'motion', 'share', 'raise'];

/** What changes during a day, in one place (DSK-17). What is set once a year stays in the settings. */
export function QuickPanel() {
  const t = useShell();
  const [edit, setEdit] = useState(false);
  const open = useStore(panel) === 'quick';
  useEffect(() => { if (!open) setEdit(false); }, [open]);
  return (
    <Side name="quick" title={t('quick.title')} actions={<Button small variant="quiet" icon={edit ? undefined : SlidersHorizontal} onClick={() => setEdit(!edit)}>{edit ? t('quick.ready') : t('quick.choose')}</Button>}>
      {open && <div className="min-h-0 flex-1 overflow-y-auto p-4">{edit ? <Choose /> : <Now />}</div>}
    </Side>
  );
}

const Part = ({ title, full, to, children }: { title: string; full: string; to: () => void; children: ReactNode }) => (
  <section className="border-b border-line py-3">
    <div className="mb-1.5 flex items-center justify-between gap-2"><h3 className="font-semibold">{title}</h3><button type="button" onClick={to} className="min-h-6 rounded-sm text-small text-accent underline touch:min-h-11" aria-label={`${full}: ${title}`}>{full}</button></div>
    {children}
  </section>
);

function Now() {
  const c = useCore();
  const t = useShell();
  const l = useLook();
  const me = useMe();
  const go = (fn: () => void) => () => { panel.set(null); fn(); };
  const settings = (group: string) => go(() => { if (!openWindow('settings', { group })) lookOpen.set(true); });
  const look = settings('look');
  const full = t('quick.full');
  const one = <K extends 'theme' | 'density' | 'motion'>(key: K, texts: string, values: Look[K][]) => (
    <Part key={key} title={c(`look.${key}`)} full={full} to={look}><Segmented label={c(`look.${key}`)} value={l[key]} onChange={(v) => setLook({ [key]: v })} options={values.map((v) => ({ value: v, label: c(`look.${texts}.${v}`) }))} /></Part>
  );
  const parts: Record<QuickSwitch, () => ReactNode> = {
    theme: () => one('theme', 'themes', ['device', 'light', 'dark', 'contrast']),
    density: () => one('density', 'densities', ['comfortable', 'normal', 'compact']),
    motion: () => one('motion', 'motions', ['device', 'full', 'reduced', 'none']),
    quiet: () => <Part key="quiet" title={c('look.quiet')} full={full} to={look}><Switch label={t('quick.quiet', { from: l.quiet?.from ?? '22:00', to: l.quiet?.to ?? '07:00' })} checked={!!l.quiet} onChange={(v) => setLook({ quiet: v ? { from: '22:00', to: '07:00' } : null })} /></Part>,
    textSize: () => (
      <Part key="textSize" title={c('look.textSize')} full={full} to={look}>
        <div className="flex items-center gap-2">
          <Button small onClick={() => setLook({ textSize: Math.max(80, l.textSize - 10) })} disabledReason={l.textSize <= 80 ? t('quick.smallest') : undefined} aria-label={t('quick.smaller')}>A−</Button>
          <output className="w-16 text-center tabular-nums">{format.percent(l.textSize / 100)}</output>
          <Button small onClick={() => setLook({ textSize: Math.min(200, l.textSize + 10) })} disabledReason={l.textSize >= 200 ? t('quick.largest') : undefined} aria-label={t('quick.larger')}>A+</Button>
        </div>
      </Part>
    ),
    connection: () => <Part key="connection" title={t('quick.connection')} full={full} to={look}><Switch label={c('look.delay')} checked={l.connectionDetail === 'delay'} onChange={(v) => setLook({ connectionDetail: v ? 'delay' : 'symbol' })} /></Part>,
    share: () => <Share key="share" />,
    lock: () => !me.session.display && <div key="lock" className="flex flex-wrap gap-2 border-b border-line py-3"><Button icon={Lock} onClick={() => void lockScreen()}>{c('me.lock')}</Button><Button icon={LogOut} onClick={() => signOut().catch(notifyFault)}>{c('me.signOut')}</Button></div>,
    raise: () => !me.raised && me.permissions.includes('access.elevate') && <div key="raise" className="border-b border-line py-3"><Button icon={ShieldAlert} onClick={go(() => raiseOpen.set(true))}>{c('raise.menu')}</Button></div>,
  };
  return (
    <>
      <Raised />
      <State />
      <SessionEnd />
      {l.quick.map((q) => parts[q]())}
      {!l.quick.length && <p className="py-3 text-soft">{t('quick.none')}</p>}
      <div className="pt-4"><Button icon={SlidersHorizontal} onClick={look}>{t('quick.all')}</Button></div>
    </>
  );
}
function Share() {
  const c = useCore();
  const on = useStore(sharing);
  return <div className="border-b border-line py-3"><Switch label={c('me.share')} checked={on} onChange={(v) => sharing.set(v)} /></div>;
}

/** The two facts that nobody should have to look for stand at the top: raised rights, and the connection. */
function Raised() {
  const c = useCore();
  const { raised } = useMe();
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    if (!raised) return;
    const i = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(i);
  }, [raised]);
  const end = useAction('prm.raise.end', { onDone: () => void refreshMe() });
  if (!raised) return null;
  const until = new Date(raised.until).getTime();
  return (
    <div className="mb-3 rounded-md border border-warning p-3">
      <p className="flex items-center gap-2 font-semibold"><ShieldAlert size={17} aria-hidden className="text-warning" />{c('raise.strip', { time: format.time(until) })}</p>
      <div className="mt-2 flex items-center justify-between gap-2"><span role="timer" className="text-soft tabular-nums">{c('raise.left', { time: format.duration(Math.max(0, Math.ceil((until - now) / 1000)) * 1000) })}</span><Button small busy={end.busy} onClick={() => void end.run({})}>{c('raise.end')}</Button></div>
    </div>
  );
}
function State() {
  const c = useCore();
  const s = useConnection();
  const bad = s.phase === 'lost' || s.phase === 'idle';
  const Icon = bad ? WifiOff : Wifi;
  return (
    <p className="flex items-center gap-2 border-b border-line pb-3">
      <Icon size={17} aria-hidden className={cx(bad ? 'text-danger' : s.phase === 'live' ? 'text-success' : 'text-warning')} />
      <span className="flex-1">{c(`conn.${s.phase}`)}</span>{s.phase === 'live' && s.delayMs !== null && <span className="text-soft tabular-nums">{c('conn.delay', { ms: s.delayMs })}</span>}
    </p>
  );
}
/** Shown only when the end is near enough to matter. */
function SessionEnd() {
  const t = useShell();
  const c = useCore();
  const s = useWish<{ idle: number; limit: number; lock: number }>('iam.active', {});
  const left = s.data;
  if (!left || (left.limit > 3600 && left.idle > 1800)) return null;
  const limited = left.limit <= left.idle;
  return (
    <div role="status" className="border-b border-line py-3">
      <p>{limited ? t('quick.endsAt', { time: format.time(Date.now() + left.limit * 1000) }) : t('quick.endsIdle', { minutes: Math.round(left.idle / 60) })}</p>
      {limited ? <p className="text-small text-soft">{t('quick.endsFixed')}</p> : <Button small className="mt-2" onClick={() => void s.retry()}>{c('session.stay')}</Button>}
    </div>
  );
}

/** Which switches the panel holds, and in which order. */
function Choose() {
  const t = useShell();
  const { quick } = useLook();
  const name = (q: QuickSwitch) => t(`quick.name.${q}`);
  const move = (i: number, by: number) => {
    const n = [...quick];
    n.splice(i + by, 0, ...n.splice(i, 1));
    setLook({ quick: n });
  };
  const rest = all.filter((q) => !quick.includes(q));
  return (
    <>
      <p className="mb-2 text-soft">{t('quick.chooseBody')}</p>
      <ul className="divide-y divide-line">
        {quick.map((q, i) => (
          <li key={q} className="flex items-center gap-1 py-1">
            <div className="min-w-0 flex-1"><Checkbox label={name(q)} checked onChange={() => setLook({ quick: quick.filter((x) => x !== q) })} /></div>
            <IconButton small plain icon={ArrowUp} label={t('quick.up', { name: name(q) })} onClick={() => move(i, -1)} disabledReason={i === 0 ? t('quick.first') : undefined} />
            <IconButton small plain icon={ArrowDown} label={t('quick.down', { name: name(q) })} onClick={() => move(i, 1)} disabledReason={i === quick.length - 1 ? t('quick.last') : undefined} />
          </li>
        ))}
        {rest.map((q) => <li key={q} className="py-1"><Checkbox label={name(q)} checked={false} onChange={() => setLook({ quick: [...quick, q] })} /></li>)}
      </ul>
    </>
  );
}
