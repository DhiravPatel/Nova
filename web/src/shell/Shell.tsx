import { Bell, Hammer, LayoutGrid, Search as SearchIcon, SquareStack, X } from 'lucide-react';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { tr } from '@/i18n';
import { setDesktop } from '@/sdk/apps.ts';
import { jobs, isOver } from '@/sdk/jobs.ts';
import { live } from '@/sdk/live.ts';
import { watchActivity } from '@/sdk/lock.ts';
import { useLook } from '@/sdk/look.ts';
import { notify } from '@/sdk/notices.ts';
import { refreshMe } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { onEvent } from '@/sdk/streams.ts';
import { cx, useCore } from '@/ui/base.ts';
import { Button, Count, Dialog, Empty, IconButton, useSize } from '@/ui';
import { startAddress } from './address.ts';
import { Bar, EmergencyBanner, FullBanner, LostBanner, SafeBanner } from './Bar.tsx';
import { addPin, area, closeWin, desk, focusWin, frontOf, openWindow, place, setPins, single as singleStore, sweepDrafts, winTitle, type Mode, type Win } from './desk.ts';
import { Dock } from './Dock.tsx';
import { notes, startFeeds } from './feeds.ts';
import { Launcher } from './Launcher.tsx';
import { launcherOpen, panel, searchOpen, togglePanel } from './panels.ts';
import { RaiseDialog, RaisedEdge } from './Raise.tsx';
import { loadLayout, startSaving } from './persist.ts';
import { allowedApp, allowedApps, knownApp } from './registry.ts';
import { Search } from './Search.tsx';
import { ServerDialog, useServer } from './ServerMark.tsx';
import { KeysDialog, LookDialog } from './Settings.tsx';
import { JobPanel, NotificationPanel } from './Side.tsx';
import { useKeys } from './useKeys.ts';
import { WindowFrame } from './Window.tsx';

setDesktop({ open: openWindow, app: knownApp, apps: allowedApps, pin: (p) => addPin(p) });

/** The desktop of a signed-in person. */
export function Shell() {
  const { windowStyle, dockPosition } = useLook();
  const [ready, setReady] = useState(false);
  const [narrow, setNarrow] = useState(() => innerWidth < 900);
  const single = narrow || windowStyle === 'single';
  const server = useServer();
  const front = useStore(desk, (d) => { const w = frontOf(d); return w ? winTitle(w) : ''; });
  useKeys();

  useEffect(() => {
    const m = matchMedia('(width < 900px)');
    const f = () => setNarrow(m.matches);
    m.addEventListener('change', f);
    f();
    return () => m.removeEventListener('change', f);
  }, []);
  useLayoutEffect(() => singleStore.set(single), [single]);

  useEffect(() => {
    let off = () => {};
    let gone = false;
    void loadLayout().finally(() => {
      if (gone) return;
      const a = startAddress();
      const b = startSaving();
      off = () => { a(); b(); };
      setReady(true);
    });
    const feeds = startFeeds();
    const activity = watchActivity();
    sweepDrafts();
    const rights = onEvent(['person.role-changed', 'role.changed', 'grant.expired', 'access.elevated', 'access.answered', 'server.ownership-changed', 'session.*', 'server.labelled', 'module.switched', 'setting.changed', 'access.policy-changed'], () => void refreshMe(), () => void refreshMe());
    const projects = onEvent('project.deleted', (e) => setPins((l) => (l.some((p) => 'object' in p && p.object.id === e.object.id) ? l.map((p) => ('object' in p && p.object.id === e.object.id ? { ...p, gone: true } : p)) : l)));
    live.onRestart = () => notify({ text: tr('core', 'conn.restarted'), tone: 'info', key: 'restart' });
    return () => { gone = true; off(); feeds(); rights(); projects(); activity(); };
  }, []);

  useEffect(() => {
    // The mark also stands in the tab of the browser.
    document.title = [front, `${server.name} (${server.label})`].filter(Boolean).join(' – ');
  }, [front, server.name, server.label]);

  // Lists at the edge begin below the bar, whose height depends on touch and on the strip for Production.
  const bar = useRef<HTMLDivElement>(null);
  const { height } = useSize(bar);
  useLayoutEffect(() => {
    if (height) document.documentElement.style.setProperty('--bar', `${height}px`);
  }, [height]);

  const side = !single && dockPosition !== 'bottom';
  // Notices and lists are drawn beside the shell, so the height of the bar at the bottom belongs to the page.
  const foot = single ? '4rem' : side ? '0rem' : '3.5rem';
  useLayoutEffect(() => {
    document.documentElement.style.setProperty('--foot', foot);
    return () => void document.documentElement.style.removeProperty('--foot');
  }, [foot]);
  return (
    <div className="flex h-full flex-col">
      <div ref={bar} className="shrink-0"><RaisedEdge /><Bar single={single} /><LostBanner /><SafeBanner /><FullBanner /><EmergencyBanner /></div>
      <div className={cx('flex min-h-0 flex-1', side ? (dockPosition === 'left' ? 'flex-row-reverse' : 'flex-row') : 'flex-col')}>
        <Area single={single} ready={ready} />
        {single ? <BottomBar /> : <Dock />}
      </div>
      <Launcher /><Search /><NotificationPanel /><JobPanel /><LookDialog /><KeysDialog /><ServerDialog /><RaiseDialog />
    </div>
  );
}

function Area({ single, ready }: { single: boolean; ready: boolean }) {
  const c = useCore();
  const box = useRef<HTMLElement>(null);
  const size = useSize(box);
  const d = useStore(desk);
  const [preview, setPreview] = useState<Mode | null>(null);
  useLayoutEffect(() => {
    if (size.width && size.height) area.set({ w: size.width, h: size.height });
  }, [size]);
  const front = frontOf(d);
  const lastFull = d.stack.findLastIndex((id) => d.windows.some((w) => w.id === id && !w.min && w.mode === 'max'));
  const p = preview && place({ mode: preview, rect: { x: 0, y: 0, w: 0, h: 0, aw: 0, ah: 0 } } as Win, { w: size.width, h: size.height });
  return (
    <main ref={box} aria-label={c('desktop.label')} className="relative min-h-0 min-w-0 flex-1 overflow-hidden isolate">
      <Chart />
      {ready && !front && (
        <div className="absolute inset-0 flex items-center justify-center p-4">
          <div className="max-w-sm text-center">
            <h1 className="text-title font-semibold">{c('desktop.empty')}</h1>
            <p className="mt-1 text-soft">{c('desktop.emptyBody')}</p>
            <div className="mt-4 flex flex-wrap justify-center gap-2">
              <Button variant="primary" icon={LayoutGrid} onClick={() => launcherOpen.set(true)}>{c('desktop.launcher')}</Button>
              <Button icon={SearchIcon} onClick={() => searchOpen.set('all')}>{c('desktop.search')}</Button>
            </div>
          </div>
        </div>
      )}
      {d.windows.map((w) => {
        const z = d.stack.indexOf(w.id);
        return allowedApp(w.app) && <WindowFrame key={w.id} win={w} z={z + 1} covered={!single && z < lastFull} single={single} onPreview={setPreview} />;
      })}
      {p && <div aria-hidden className="appear absolute rounded-md border-2 border-accent bg-accent/15" style={{ left: p.x + 4, top: p.y + 4, width: p.w - 8, height: p.h - 8, zIndex: d.stack.length }} />}
    </main>
  );
}

/** The ground of the desktop: the lines of a star chart, drawn once and very quietly. */
function Chart() {
  const lines = Array.from({ length: 24 }, (_, i) => (i * Math.PI) / 12);
  return (
    <svg aria-hidden className="absolute inset-0 size-full text-[var(--chart)]" viewBox="0 0 1600 900" preserveAspectRatio="xMidYMid slice" fill="none" stroke="currentColor" strokeWidth="1">
      <g transform="translate(1180 690)">
        {[90, 190, 310, 450, 610, 790, 990, 1210].map((r, i) => <circle key={r} r={r} strokeDasharray={i % 2 ? '1 7' : undefined} />)}
        {lines.map((a) => <path key={a} d={`M${Math.cos(a) * 90} ${Math.sin(a) * 90}L${Math.cos(a) * 1500} ${Math.sin(a) * 1500}`} strokeDasharray="1 7" />)}
        <path d="M0-34c2 22 12 32 34 34-22 2-32 12-34 34-2-22-12-32-34-34 22-2 32-12 34-34z" />
      </g>
    </svg>
  );
}

/** Within reach of the thumb: applications, search, what is open, and what needs attention. */
function BottomBar() {
  const c = useCore();
  const open = useStore(desk, (d) => d.windows.length);
  const unread = useStore(notes, (n) => n.items.filter((x) => !x.read).length);
  const running = useStore(jobs, (m) => [...m.values()].filter((j) => !isOver(j)).length);
  const shown = useStore(panel);
  const [list, setList] = useState(false);
  const items = [
    { key: 'apps', icon: LayoutGrid, run: () => launcherOpen.set(true), count: 0, label: '' },
    { key: 'search', icon: SearchIcon, run: () => searchOpen.set('all'), count: 0, label: '' },
    { key: 'open', icon: SquareStack, run: () => setList(true), count: open, label: '' },
    { key: 'jobs', icon: Hammer, run: () => togglePanel('jobs'), count: running, label: c('single.running', { count: running }) },
    { key: 'messages', icon: Bell, run: () => togglePanel('notifications'), count: unread, label: c('single.unread', { count: unread }) },
  ];
  return (
    <nav aria-label={c('single.bar')} className="relative z-(--z-bar) shrink-0 border-t border-line bg-panel pb-[env(safe-area-inset-bottom)]">
      <ul className="mx-auto flex max-w-lg">
        {items.map((i) => (
          <li key={i.key} className="min-w-0 flex-1">
            <button type="button" data-inset-focus="" data-panel-button={i.key === 'jobs' || i.key === 'messages' ? '' : undefined} onClick={i.run} aria-pressed={(i.key === 'jobs' && shown === 'jobs') || (i.key === 'messages' && shown === 'notifications') || undefined}
              className="relative flex h-15 w-full flex-col items-center justify-center gap-0.5 text-soft aria-pressed:text-accent">
              <i.icon size={21} aria-hidden />
              <span className="max-w-full truncate px-0.5 text-small text-ink">{c(`single.${i.key}`)}</span>
              {/* After the word, so that the button is read as "Messages, 2 unread". */}
              {i.count > 0 && <span className="absolute top-1 left-1/2 ml-0.5"><Count value={i.count} label={i.label} /></span>}
            </button>
          </li>
        ))}
      </ul>
      <Switcher open={list} onClose={() => setList(false)} />
    </nav>
  );
}

function Switcher({ open, onClose }: { open: boolean; onClose: () => void }) {
  const c = useCore();
  const d = useStore(desk);
  return (
    <Dialog open={open} onClose={onClose} title={c('single.openTitle')}>
      {d.windows.length ? (
        <ul className="-mx-2">
          {d.stack.toReversed().map((id) => {
            const w = d.windows.find((x) => x.id === id);
            const a = w && allowedApp(w.app);
            return a && (
              <li key={id} className="flex items-center">
                <button type="button" onClick={() => { onClose(); focusWin(id); }} className="flex min-h-12 min-w-0 flex-1 items-center gap-3 rounded-md px-2 text-start hover:bg-hover"><a.icon size={20} aria-hidden className="text-accent" /><span className="truncate">{winTitle(w)}</span></button>
                <IconButton icon={X} plain label={`${c('win.close')}: ${winTitle(w)}`} onClick={() => void closeWin(id)} />
              </li>
            );
          })}
        </ul>
      ) : <Empty title={c('single.openNone')} body={c('single.openNoneBody')} />}
    </Dialog>
  );
}
