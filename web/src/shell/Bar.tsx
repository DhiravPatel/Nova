import { Bell, Hammer, HardDrive, LifeBuoy, Search as SearchIcon, Siren, SlidersHorizontal, UserRound, Wifi, WifiOff, WifiLow } from 'lucide-react';
import { useEffect, useState } from 'react';
import { format } from '@/sdk/format.ts';
import { isOver, jobs } from '@/sdk/jobs.ts';
import { live, type Phase } from '@/sdk/live.ts';
import { lockScreen } from '@/sdk/lock.ts';
import { setLook, useLook } from '@/sdk/look.ts';
import { can, me, useMe } from '@/sdk/me.ts';
import { notifyFault } from '@/sdk/action.ts';
import { refreshMe, session, signOut } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { onEvent } from '@/sdk/streams.ts';
import { wish } from '@/sdk/wish.ts';
import { useConnection } from '@/sdk/window.ts';
import { cx, useCore } from '@/ui/base.ts';
import { Button, Count, Keys, Menu, Popover, Tooltip } from '@/ui';
import { openWindow } from './desk.ts';
import { notes, sharing } from './feeds.ts';
import { PeopleButton } from './Here.tsx';
import { keysOf } from './keymap.ts';
import { keysOpen, lookOpen, panel, raiseOpen, searchOpen, togglePanel } from './panels.ts';
import { earlierOpen } from './persist.ts';
import { SpaceButton } from './Spaces.tsx';
import { useShell } from './texts.ts';
import { ServerMark, serverDialog, useServer } from './ServerMark.tsx';

const button = 'flex h-8 min-w-8 items-center justify-center gap-1.5 rounded-md px-1.5 text-ink hover:bg-hover touch:h-11 touch:min-w-11';

/** Search, state and the mark of the server. Always visible. */
export function Bar({ single }: { single: boolean }) {
  const c = useCore();
  const t = useShell();
  const me = useMe();
  const s = useServer();
  const look = useLook();
  const share = useStore(sharing);
  const running = useStore(jobs, (m) => [...m.values()].filter((j) => !isOver(j) && (!j.person || j.person === me.person.id)).length);
  const unread = useStore(notes, (n) => n.items.filter((x) => !x.read).length);
  const open = useStore(panel);
  return (
    <header aria-label={c('bar.label')} className="relative z-(--z-bar) shrink-0 border-b border-line bg-panel">
      {s.production && <div aria-hidden className="server-pattern h-1" data-pattern={s.pattern} />}
      <div className="flex h-10 items-center gap-1 px-2 touch:h-12">
        <button type="button" onClick={() => serverDialog.set(true)} className={cx(button, 'min-w-0 shrink px-2')}><ServerMark withName /></button>
        {!single && <SpaceButton className={button} />}
        <div className="flex-1" />
        {!single && (
          <button type="button" onClick={() => searchOpen.set('all')} className="flex h-7.5 w-64 min-w-0 shrink items-center gap-2 rounded-md border border-edge bg-raised px-2 text-soft hover:bg-hover touch:h-11">
            <SearchIcon size={15} aria-hidden /><span className="flex-1 truncate text-start">{c('bar.search')}</span>{keysOf('search') && <Keys keys={keysOf('search')} />}
          </button>
        )}
        <div className="flex-1" />
        <PeopleButton className={button} />
        <Connection />
        {!single && (
          <>
            <Tooltip text={c('bar.jobs', { count: running })} keys={keysOf('jobs')}>
              <button type="button" data-panel-button="" aria-label={c('bar.jobs', { count: running })} aria-expanded={open === 'jobs'} onClick={() => togglePanel('jobs')} className={button}><Hammer size={17} aria-hidden /><Count value={running} label="" /></button>
            </Tooltip>
            <Tooltip text={c('bar.notifications', { count: unread })} keys={keysOf('notifications')}>
              <button type="button" data-panel-button="" aria-label={c('bar.notifications', { count: unread })} aria-expanded={open === 'notifications'} onClick={() => togglePanel('notifications')} className={button}><Bell size={17} aria-hidden /><Count value={unread} label="" /></button>
            </Tooltip>
          </>
        )}
        <Tooltip text={t('quick.title')} keys={keysOf('quick')}>
          <button type="button" data-panel-button="" aria-label={t('quick.title')} aria-expanded={open === 'quick'} onClick={() => togglePanel('quick')} className={button}><SlidersHorizontal size={17} aria-hidden /></button>
        </Tooltip>
        <Menu align="end" header={<><p className="font-semibold">{me.person.name}</p><p className="text-small text-soft">{c('me.signedInAs', { account: me.person.account, server: me.server.name })}</p></>}
          trigger={<button type="button" aria-label={c('bar.person', { name: me.person.name })} className={button}><UserRound size={17} aria-hidden />{!single && <span className="max-w-28 truncate max-lg:hidden">{me.person.name}</span>}</button>}
          items={() => [
            { label: c('me.theme'), items: (['device', 'light', 'dark', 'contrast'] as const).map((t) => ({ label: c(`look.themes.${t}`), checked: look.theme === t, run: () => setLook({ theme: t }) })) },
            { label: c('me.density'), items: (['comfortable', 'normal', 'compact'] as const).map((d) => ({ label: c(`look.densities.${d}`), checked: look.density === d, run: () => setLook({ density: d }) })) },
            { label: c('me.settings'), run: () => lookOpen.set(true) },
            { label: c('me.shortcuts'), keys: keysOf('keys'), run: () => keysOpen.set(true) },
            { label: t('earlier.menu'), run: () => earlierOpen.set(true) },
            'divider',
            { label: c('me.share'), checked: share, run: () => sharing.set(!share) },
            'divider',
            ...(me.raised ? [{ label: c('raise.menuEnd'), run: () => wish('prm.raise.end', {}).then(refreshMe, notifyFault) }, 'divider' as const]
              : me.permissions.includes('access.elevate') ? [{ label: c('raise.menu'), run: () => raiseOpen.set(true) }, 'divider' as const] : []),
            ...(me.session.display ? [] : [{ label: c('me.lock'), keys: 'mod+shift+l', run: () => void lockScreen() }]),
            { label: c('me.signOut'), run: () => signOut().catch(notifyFault) },
          ]} />
      </div>
    </header>
  );
}

const icons: Record<Phase, typeof Wifi> = { live: Wifi, slow: WifiLow, limited: WifiLow, connecting: WifiLow, lost: WifiOff, idle: WifiOff };
const colours: Record<Phase, string> = { live: 'text-success', slow: 'text-warning', limited: 'text-warning', connecting: 'text-soft', lost: 'text-danger', idle: 'text-danger' };

function Connection() {
  const c = useCore();
  const s = useConnection();
  const { connectionDetail } = useLook();
  const name = useServer().name;
  const Icon = icons[s.phase];
  const ms = s.delayMs ?? 0;
  const word = c(`conn.${s.phase}`);
  const delay = connectionDetail === 'delay' && s.phase === 'live' && s.delayMs !== null ? c('conn.delay', { ms }) : '';
  return (
    <Popover align="end" label={c('conn.title', { server: name })} trigger={
      <button type="button" aria-label={c('conn.label', { state: delay ? `${word}, ${delay}` : word })} className={button}>
        <Icon size={17} aria-hidden className={colours[s.phase]} />
        {(s.phase !== 'live' || connectionDetail === 'delay') && <span className="text-small tabular-nums max-sm:hidden">{delay || word}</span>}
      </button>
    }>
      <p className="font-semibold">{c('conn.title', { server: name })}</p>
      <p className={cx('mt-1 font-semibold', colours[s.phase])}>{c(`conn.${s.phase}`)}</p>
      <p className="mt-1 text-soft">{c(`conn.${s.phase === 'idle' ? 'lost' : s.phase}Body`, { ms })}</p>
      {s.lastAt > 0 && <p className="mt-2 text-small text-soft">{c('conn.last', { time: format.time(s.lastAt, true) })}</p>}
    </Popover>
  );
}

/** Says at once that the screen no longer shows the present. */
export function LostBanner() {
  const c = useCore();
  const s = useConnection();
  const version = useStore(live.newVersion);
  const lost = s.phase === 'lost';
  const [now, setNow] = useState(Date.now());
  useEffect(() => {
    if (!lost) return;
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 500);
    return () => clearInterval(t);
  }, [lost, s.retryAt]);
  // A short interruption that heals at once is not worth a banner.
  const show = lost && now - (s.lostAt ?? now) > 700;
  const seconds = Math.max(0, Math.ceil(((s.retryAt ?? now) - now) / 1000));
  if (!show && !version) return null;
  return (
    <div className="drop relative z-(--z-bar) flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-raised px-3 py-1.5">
      {show ? (
        <>
          <WifiOff size={17} aria-hidden className="text-danger" />
          <p className="min-w-0 flex-1"><span aria-hidden>{c('conn.banner', { seconds })}</span><span role="alert" className="sr-only">{c('conn.lostBody')}</span></p>
          <Button small onClick={live.now}>{c('conn.now')}</Button>
        </>
      ) : (
        <><p role="status" className="min-w-0 flex-1">{c('conn.newVersion')}</p><Button small variant="primary" onClick={() => location.reload()}>{c('conn.reload')}</Button></>
      )}
    </div>
  );
}

/** Stands on every page in safe mode (UPD-06), so that nobody looks for parts that are left out. */
export function SafeBanner() {
  const c = useCore();
  const safe = useStore(session, (s) => s.hello?.safeMode === true);
  if (!safe) return null;
  return (
    <div role="status" className="relative z-(--z-bar) flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-raised px-3 py-1.5">
      <LifeBuoy size={17} aria-hidden className="text-warning" />
      <p className="min-w-0 flex-1"><strong className="font-semibold">{c('safe.title')}</strong> {c('safe.body')}</p>
      {can('server.settings') && <Button small onClick={() => openWindow('updates', { tab: 'health' })}>{c('safe.go')}</Button>}
    </div>
  );
}

/** Stands on every page after everybody was signed out, until an Owner ends it (IAM-17). */
export function EmergencyBanner() {
  const c = useCore();
  const on = useStore(me, (m) => m?.emergency === true);
  useEffect(() => {
    const off = onEvent('access.emergency-started', () => void refreshMe());
    // Its end has no event, so it is asked for.
    const timer = on ? setInterval(() => void refreshMe(), 60_000) : undefined;
    return () => { off(); clearInterval(timer); };
  }, [on]);
  if (!on) return null;
  return (
    <div role="alert" className="drop relative z-(--z-bar) flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-raised px-3 py-1.5">
      <Siren size={17} aria-hidden className="text-danger" />
      <p className="min-w-0 flex-1"><strong className="font-semibold">{c('emergency.title')}</strong> {c('emergency.body')}</p>
      <Button small onClick={() => openWindow('account', { tab: 'emergency' })}>{c('emergency.go')}</Button>
    </div>
  );
}

/** Stands on every page while a disk is full (STO-04). The state is asked, because on a full disk an event may be missing. */
export function FullBanner() {
  const c = useCore();
  const [full, setFull] = useState(() => session.get().hello?.diskFull === true);
  useEffect(() => {
    const ask = () => void live.greet().then((h) => setFull(h.diskFull === true), () => undefined);
    const off = onEvent(['disk.emergency', 'disk.cleaned'], ask);
    const timer = setInterval(ask, 20_000);
    return () => { off(); clearInterval(timer); };
  }, []);
  if (!full) return null;
  return (
    <div role="alert" className="drop relative z-(--z-bar) flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-raised px-3 py-1.5">
      <HardDrive size={17} aria-hidden className="text-danger" />
      <p className="min-w-0 flex-1"><strong className="font-semibold">{c('full.title')}</strong> {c('full.body')}</p>
      {can('storage.clean') && <Button small variant="primary" onClick={() => openWindow('disks', { tab: 'rescue' })}>{c('full.go')}</Button>}
    </div>
  );
}
