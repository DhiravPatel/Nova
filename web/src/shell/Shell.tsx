import { Bell, House, Layers, LayoutGrid, Search as SearchIcon, SquareStack, X } from 'lucide-react';
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { tr } from '@/i18n';
import { announced } from '@/sdk/announce.ts';
import { setDesktop } from '@/sdk/apps.ts';
import { downloadUrl } from '@/sdk/files.ts';
import { loadHelp } from '@/sdk/help.ts';
import { jobs, isOver } from '@/sdk/jobs.ts';
import { live } from '@/sdk/live.ts';
import { watchActivity } from '@/sdk/lock.ts';
import { look, setLook, useLook } from '@/sdk/look.ts';
import { phone } from '@/sdk/phone.ts';
import { notify } from '@/sdk/notices.ts';
import { refreshMe } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { onEvent } from '@/sdk/streams.ts';
import { cx, useCore } from '@/ui/base.ts';
import { Button, Count, Dialog, Empty, IconButton, Select, useSize } from '@/ui';
import { arrange, type Cell } from './arrange.ts';
import { Assist, SharedEdges } from './Arrange.tsx';
import { startAddress } from './address.ts';
import { followPlace } from './continue.ts';
import { ContinueDialog, EarlierDialog, LeftBanner, LinkDialog } from './Continue.tsx';
import { Bar, EmergencyBanner, FullBanner, LostBanner, SafeBanner } from './Bar.tsx';
import { addPin, area, closeWin, desk, focusWin, frontOf, hereOf, isHere, openWindow, placeAll, setPins, single as singleStore, spaceOf, sweepDrafts, winTitle } from './desk.ts';
import { Dock } from './Dock.tsx';
import { notes, startFeeds } from './feeds.ts';
import { startHere } from './here.ts';
import { SharingBanner } from './Here.tsx';
import { commands, keysOf, type CommandId } from './keymap.ts';
import { Launcher } from './Launcher.tsx';
import { NewsCard } from './News.tsx';
import { home, launcherOpen, panel, searchOpen, spacesOpen, togglePanel } from './panels.ts';
import { QuickPanel } from './Quick.tsx';
import { RaiseDialog, RaisedEdge } from './Raise.tsx';
import { loadLayout, startSaving } from './persist.ts';
import { allowedApp, allowedApps, knownApp } from './registry.ts';
import { Search } from './Search.tsx';
import { ServerDialog, useServer } from './ServerMark.tsx';
import { KeysDialog } from './KeysDialog.tsx';
import { LookDialog } from './Settings.tsx';
import { JobPanel, NotificationPanel } from './Side.tsx';
import { SpacesDialog } from './Spaces.tsx';
import { checkTies, goSpace, openProjectSpace, spaceName, untie } from './spaces.ts';
import { StartPage } from './Start.tsx';
import { useShell } from './texts.ts';
import { startRegion, ZoneBanner } from './Zone.tsx';
import { useKeys } from './useKeys.ts';
import { WindowFrame } from './Window.tsx';

setDesktop({ open: openWindow, app: knownApp, apps: allowedApps, pin: (p) => addPin(p), workspace: openProjectSpace, keys: (c) => (c in commands ? keysOf(c as CommandId) : '') });

/** The desktop of a signed-in person. */
export function Shell() {
  const { windowStyle, dockPosition, textSize } = useLook();
  const [ready, setReady] = useState(false);
  const [narrow, setNarrow] = useState(() => innerWidth < 900);
  const single = narrow || windowStyle === 'single';
  const server = useServer();
  const front = useStore(desk, (d) => { const w = frontOf(d); return w ? winTitle(w) : ''; });
  useKeys();

  useEffect(() => {
    // Large texts need the room of a large screen, so the border moves with them.
    const m = matchMedia(`(width < ${Math.round(900 * Math.max(1, Math.min(1.6, textSize / 100)))}px)`);
    const f = () => setNarrow(m.matches);
    m.addEventListener('change', f);
    f();
    return () => m.removeEventListener('change', f);
  }, [textSize]);
  useLayoutEffect(() => singleStore.set(single), [single]);

  useEffect(() => {
    let off = () => {};
    let gone = false;
    void loadLayout().finally(() => {
      if (gone) return;
      // A link leads to its place; without one, a phone begins with the page that its owner has chosen.
      const linked = /^#\/./.test(location.hash);
      if (singleStore.get() && !linked) {
        const { start } = phone.get();
        if (start === 'overview') home.set(true);
        if (start === 'alerts' && !openWindow('alerts', { tab: 'alerts' })) home.set(true);
      }
      const a = startAddress();
      const b = startSaving();
      const d = followPlace(() => loadLayout({ anew: true }));
      off = () => { a(); b(); d(); };
      setReady(true);
      void checkTies();
    });
    const feeds = startFeeds();
    void loadHelp();
    const helps = onEvent(['setting.changed', 'module.switched'], () => void loadHelp());
    const here = startHere();
    const activity = watchActivity();
    const forms = startRegion();
    sweepDrafts();
    const rights = onEvent(['person.role-changed', 'role.changed', 'grant.expired', 'access.elevated', 'access.answered', 'server.ownership-changed', 'session.*', 'server.labelled', 'module.switched', 'setting.changed', 'access.policy-changed'], () => void refreshMe(), () => void refreshMe());
    const projects = onEvent('project.deleted', (e) => { untie(e.object.id); setPins((l) => (l.some((p) => 'object' in p && p.object.id === e.object.id) ? l.map((p) => ('object' in p && p.object.id === e.object.id ? { ...p, gone: true } : p)) : l)); });
    // Everybody who is signed in learns of it while there is still time to save (SVC-13).
    const down = onEvent('server.restarting', (e) => {
      const d = e.data as { action?: string; person?: string; reason?: string; seconds?: number };
      notify({ key: 'server-down', tone: 'warning', text: tr('core', d.action === 'off' ? 'conn.goesOff' : 'conn.goesDown', { seconds: Number(d.seconds ?? 0) }), body: [d.person, d.reason].filter(Boolean).join(': ') || undefined });
    });
    live.onRestart = () => notify({ text: tr('core', 'conn.restarted'), tone: 'info', key: 'restart' });
    return () => { gone = true; off(); forms(); feeds(); helps(); here(); rights(); projects(); down(); activity(); };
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
      <div ref={bar} className="shrink-0"><RaisedEdge /><Bar single={single} /><LostBanner /><LeftBanner /><ZoneBanner /><SafeBanner /><FullBanner /><EmergencyBanner /><SharingBanner /></div>
      <div className={cx('flex min-h-0 flex-1', side ? (dockPosition === 'left' ? 'flex-row-reverse' : 'flex-row') : 'flex-col')}>
        <Area single={single} ready={ready} />
        {single ? <BottomBar /> : <Dock />}
      </div>
      <Launcher /><Search /><NotificationPanel /><JobPanel /><LookDialog /><KeysDialog /><ServerDialog /><RaiseDialog /><QuickPanel /><SpacesDialog /><ContinueDialog /><EarlierDialog /><LinkDialog /><NewsCard /><Speaker />
    </div>
  );
}

/** What has changed on the screen, for people who hear it (DSK-14). */
function Speaker() {
  const a = useStore(announced);
  return <div role="status" aria-live="polite" data-says="" className="sr-only">{a.n % 2 ? a.text : <span>{a.text}</span>}</div>;
}

/** The front window comes first; the others follow when it has had time to draw, and hidden workspaces only when somebody goes there. */
function useMounted(front: string | undefined, here: string[]): ReadonlySet<string> {
  const [all, setAll] = useState<ReadonlySet<string>>(new Set());
  const [late, setLate] = useState(false);
  const ids = here.join();
  useEffect(() => {
    if (late || !ids) return;
    const t = setTimeout(() => setLate(true), front ? 150 : 0);
    return () => clearTimeout(t);
  }, [late, front, ids]);
  const wanted = late ? ids : here.includes(front ?? '') ? front! : '';
  const next = useMemo(() => {
    const now = wanted ? wanted.split(',') : [];
    return now.some((id) => !all.has(id)) ? new Set([...all, ...now]) : all;
  }, [all, wanted]);
  useEffect(() => setAll((old) => (next === old ? old : next)), [next]);
  return next;
}

function Area({ single, ready }: { single: boolean; ready: boolean }) {
  const c = useCore();
  const box = useRef<HTMLElement>(null);
  const size = useSize(box);
  const d = useStore(desk);
  const { gap, background } = useLook();
  const atHome = useStore(home) && single;
  const [preview, setPreview] = useState<Cell | null>(null);
  useLayoutEffect(() => {
    if (size.width && size.height) area.set({ w: size.width, h: size.height });
  }, [size]);
  const room = { w: size.width, h: size.height };
  const front = frontOf(d);
  const lastFull = d.stack.findLastIndex((id) => d.windows.some((w) => w.id === id && !w.min && w.mode === 'max' && isHere(d, w)));
  const p = preview && arrange([{ id: '', cell: preview, min: { w: 0, h: 0 } }], room, gap).get('');
  const boxes = placeAll(d, room, gap);
  const mounted = useMounted(front?.id, hereOf(d).map((w) => w.id));
  return (
    <main ref={box} aria-label={c('desktop.label')} className="relative min-h-0 min-w-0 flex-1 overflow-hidden isolate">
      {background === 'chart' && <Chart />}
      {background === 'picture' && <Picture />}
      {ready && !front && !atHome && (
        <div className="absolute inset-0 flex items-center justify-center p-4">
          <div className={cx('max-w-sm text-center', background === 'picture' && 'rounded-lg bg-panel p-5 shadow-layer')}>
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
        return allowedApp(w.app) && <WindowFrame key={w.id} win={w} z={z + 1} box={boxes.get(w.id)!} here={isHere(d, w) && !atHome} mount={mounted.has(w.id)} covered={!single && z < lastFull} single={single} onPreview={setPreview} />;
      })}
      {!single && <><SharedEdges /><Assist /></>}
      {atHome && ready && <StartPage />}
      {p && <div aria-hidden className="appear absolute rounded-md border-2 border-accent bg-accent/15" style={{ left: p.x + 4, top: p.y + 4, width: p.w - 8, height: p.h - 8, zIndex: d.stack.length }} />}
    </main>
  );
}

/** The person's own picture. If it is missing on this server, the desktop is plain. */
function Picture() {
  const { picture } = useLook();
  return <img key={picture} alt="" src={downloadUrl('desktop.picture', { id: picture })} onError={() => look.get().background === 'picture' && setLook({ background: 'chart' })} className="absolute inset-0 size-full object-cover" draggable={false} />;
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
  const open = useStore(desk, (d) => hereOf(d).length);
  const unread = useStore(notes, (n) => n.items.filter((x) => !x.read).length);
  const t = useShell();
  const atHome = useStore(home);
  const running = useStore(jobs, (m) => [...m.values()].filter((j) => !isOver(j)).length);
  const shown = useStore(panel);
  const [list, setList] = useState(false);
  const items = [
    // Running jobs stand on the start page, so their number does as well.
    { key: 'home', icon: House, run: () => { panel.set(null); home.set(true); }, count: running, label: c('single.running', { count: running }) },
    { key: 'apps', icon: LayoutGrid, run: () => launcherOpen.set(true), count: 0, label: '' },
    { key: 'search', icon: SearchIcon, run: () => searchOpen.set('all'), count: 0, label: '' },
    { key: 'open', icon: SquareStack, run: () => setList(true), count: open, label: '' },
    { key: 'messages', icon: Bell, run: () => togglePanel('notifications'), count: unread, label: c('single.unread', { count: unread }) },
  ];
  return (
    <nav aria-label={c('single.bar')} className="relative z-(--z-bar) shrink-0 border-t border-line bg-panel pb-[env(safe-area-inset-bottom)]">
      <ul className="mx-auto flex max-w-lg">
        {items.map((i) => (
          <li key={i.key} className="min-w-0 flex-1">
            <button type="button" data-inset-focus="" data-panel-button={i.key === 'messages' ? '' : undefined} onClick={i.run} aria-pressed={(i.key === 'home' && atHome && !shown) || (i.key === 'messages' && shown === 'notifications') || undefined}
              className="relative flex h-15 w-full flex-col items-center justify-center gap-0.5 text-soft aria-pressed:text-accent">
              <i.icon size={21} aria-hidden />
              <span className="max-w-full truncate px-0.5 text-small text-ink">{i.key === 'home' ? t('start.home') : c(`single.${i.key}`)}</span>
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
  const t = useShell();
  const d = useStore(desk);
  const here = hereOf(d);
  return (
    <Dialog open={open} onClose={onClose} title={c('single.openTitle')}>
      <div className="mb-3 flex flex-wrap items-center gap-2">
        {d.spaces.length > 1 && <Select label={t('spaces.title')} value={d.space} onChange={goSpace} options={d.spaces.map((s) => ({ value: s.id, label: spaceName(d, s) }))} />}
        <Button small variant="quiet" icon={Layers} onClick={() => { onClose(); spacesOpen.set(true); }}>{d.spaces.length > 1 ? t('spaces.title') : spaceName(d, spaceOf(d))}</Button>
      </div>
      {here.length ? (
        <ul className="-mx-2">
          {d.stack.toReversed().map((id) => {
            const w = here.find((x) => x.id === id);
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
