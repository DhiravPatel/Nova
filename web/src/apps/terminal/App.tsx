import { Bell, BellRing, Bookmark, Box, Columns2, Ellipsis, ExternalLink, FileDown, History as Past, LayoutGrid, ListTree, Maximize2, Minimize2, Pencil, Plus, Network, RotateCcw, Rows2, Save, Search, Settings2, Share2, ShieldAlert, SquareArrowRight, SquareTerminal, SquareUser, UsersRound, X } from 'lucide-react';
import { Suspense, useEffect, useMemo, useRef, useState, type PointerEvent } from 'react';
import { useT } from '@/i18n';
import { can, notify, notifyFault, openApp, shellQuote, toFault, useMe, useShortcut, useStore, useWindow, useWish, waitingCommand, wish, type Fault } from '@/sdk';
import { shellName, standardPrefs, TerminalScreen, useChoices, type Fit, type ScreenHandle, type ShellInfo } from '@/shared/terminal';
import { Badge, Button, Empty, IconButton, Menu, Tabs, Tooltip, useSize, View, type MenuItem } from '@/ui';
import { BellDialog } from './Bell.tsx';
import { Arrangements, OpenDialog, Rename, SaveArrangement, Settings, Shells, type Arrangement } from './dialogs.tsx';
import { Elevate, Recordings, RootBar } from './Elevate.tsx';
import { History } from './History.tsx';
import { fits, fromSaved, grid, MAX_PARTS, measure, neighbour, parts, readTabs, replace, setRatio, split, toSaved, without, type Edge, type Pane, type TabState } from './layout.ts';
import { LookFirst, Profiles, useProfiles } from './Profiles.tsx';
import { Remotes } from './Remotes.tsx';
import { SaveOutput, Shared, Shares } from './Save.tsx';

const dialogs = ['list', 'open', 'rename', 'settings', 'save', 'arrangements', 'history', 'output', 'shares', 'elevate', 'tapes', 'remotes', 'profiles', 'profile', 'bell'] as const;
type Open = (typeof dialogs)[number] | null;
interface Where { folder?: string; project?: string; plain?: boolean; shell?: string; profile?: string; seen?: string }
const FIT = 'nova.terminal.fit';
/** The last choice of this device. */
const savedFit = (): Fit | null => { try { const v = localStorage.getItem(FIT); return v === 'mine' || v === 'keep' || v === '' ? v : null; } catch { return null; } };
const none: string[] = [];
const NOTHING = '[null,null,null,null,null]';
const REOPEN_MS = 10 * 60_000;

export default function App() {
  const t = useT('trm');
  const win = useWindow();
  const me = useMe();
  const { params, setParams, setTitle, phone } = win;
  const tabs = useMemo(() => readTabs(params.tabs), [params.tabs]);
  const current = tabs.find((x) => x.id === params.tab) ?? tabs[0];
  const latest = useRef({ tabs, current });
  latest.current = { tabs, current };
  const choices = useChoices();
  const prefs = choices.data?.prefs ?? standardPrefs;
  const home = choices.data?.home;
  const [infos, setInfos] = useState<Record<string, ShellInfo>>({});
  const [lost, setLost] = useState<ReadonlySet<string>>(new Set());
  const known = useRef(infos);
  known.current = infos;
  const [rang, setRang] = useState<ReadonlySet<string>>(new Set());
  const [zoom, setZoom] = useState(false);
  const [dialog, setDialog] = useState<Open>(params.list ? 'list' : null);
  const [closed, setClosed] = useState<{ at: number; before: TabState[]; after: TabState[]; ids: string[] }[]>([]);
  const profiles = useProfiles();
  const [first, setFirst] = useState<{ fault: Fault; w: Where; then: (p: Pane & { s: string }) => void } | null>(null);
  const [busy, setBusy] = useState(false);
  /** How a shell that runs elsewhere is shown here. */
  const how = useRef(new Map<string, 'take' | 'watch'>());
  const [fitOf, setFitOf] = useState<Record<string, Fit>>({});
  const fit = (id: string): Fit => fitOf[id] ?? (how.current.get(id) === 'watch' && phone ? 'keep' : savedFit() ?? 'mine');
  const room = useRef<HTMLDivElement>(null);
  const size = useSize(room);
  const screens = useRef(new Map<string, ScreenHandle>());

  const put = (next: TabState[], tab?: string) => {
    latest.current = { tabs: next, current: next.find((x) => x.id === tab) ?? next[0] };
    setParams({ tabs: next.length ? next : undefined, tab: latest.current.current?.id, folder: undefined, project: undefined, shell: undefined, list: undefined, arrangement: undefined, profile: undefined }, { replace: true });
  };
  const change = (id: string, fn: (x: TabState) => TabState) => put(latest.current.tabs.map((x) => (x.id === id ? fn(x) : x)), latest.current.current?.id);
  const learn = (i: ShellInfo) => setInfos((o) => ({ ...o, [i.id]: i }));

  /** Opens a shell on the server. Nothing in the window changes if that fails. */
  const make = async (w: Where, then: (p: { s: string; f?: string }) => void = addTab): Promise<{ s: string; f?: string } | null> => {
    try {
      const i = await wish<ShellInfo & { folderGone?: boolean }>('terminal.open', { ...w, folder: w.folder === '~' ? undefined : w.folder });
      learn(i);
      // TRM-13-E1
      if (i.folderGone) notify({ tone: 'warning', text: t('profile.gone'), body: t('profile.goneNext') });
      return { s: i.id, f: i.folder };
    } catch (e) {
      if (toFault(e).code === 'TRM-13-LOOK') {
        setDialog(null);
        setFirst({ fault: toFault(e), w, then });
        return null;
      }
      notifyFault(e);
      if (toFault(e).code === 'TRM-01-E2') setDialog('list');
      return null;
    }
  };
  const addTab = (p: Pane) => {
    const tab: TabState = { id: parts(p)[0]!.s, root: p, on: parts(p)[0]!.s };
    put([...latest.current.tabs, tab], tab.id);
    setZoom(false);
  };
  const folderNow = () => {
    const c = latest.current.current;
    return c && (known.current[c.on]?.folder ?? parts(c.root).find((x) => x.s === c.on)?.f);
  };
  const newTab = async (w: Where = { folder: folderNow() }) => {
    if (count(latest.current.tabs) >= MAX_PARTS) return void notify({ text: t('split.most', { max: MAX_PARTS }) });
    const p = await make(w);
    if (p) addTab(p);
  };
  const splitTo = async (d: 'right' | 'below') => {
    const c = latest.current.current;
    if (!c) return newTab();
    if (count(latest.current.tabs) >= MAX_PARTS) return void notify({ text: t('split.most', { max: MAX_PARTS }) });
    const roomy = fits(measure(c.root).leaves.find((l) => l.id === c.on), size, d) && !phone;
    const p = await make({ folder: folderNow() });
    if (!p) return;
    if (!roomy) {
      // TRM-02-E1
      notify({ text: t('split.noRoom'), body: t('split.noRoomNext') });
      return addTab(p);
    }
    change(c.id, (x) => ({ ...x, root: split(x.root, c.on, d, p), on: p.s }));
    setZoom(false);
  };
  const show = (id: string, as?: 'take' | 'watch') => {
    if (as) how.current.set(id, as);
    const has = latest.current.tabs.find((x) => parts(x.root).some((q) => q.s === id));
    if (has) put(latest.current.tabs.map((x) => (x.id === has.id ? { ...x, on: id } : x)), has.id);
    else addTab({ s: id });
    setDialog(null);
  };

  /** Takes parts out of the window and tells the server that they are no longer needed. */
  const close = async (ids: string[]) => {
    const before = latest.current.tabs;
    const at = before.findIndex((x) => x.id === latest.current.current?.id);
    const after = drop(before, ids);
    put(after, after.find((x) => x.id === latest.current.current?.id)?.id ?? after[Math.max(0, at - 1)]?.id);
    const alive = ids.filter((i) => known.current[i]?.state !== 'ended');
    setRang((r) => new Set([...r].filter((x) => !ids.includes(x))));
    if (!alive.length) return;
    const entry = { at: Date.now(), before, after, ids: alive };
    setClosed((c) => [...c.slice(-9), entry]);
    try {
      const now = await Promise.all(alive.map((id) => wish<ShellInfo>('terminal.close', { id })));
      const busy = now.filter((i) => i.busy);
      notify({ text: busy.length ? t('closed.busy', { name: shellName(busy[0]!, home) }) : t('closed.done'), undo: () => reopen(entry), key: 'trm-closed' });
    } catch (e) {
      if (toFault(e).code !== 'NOT-FOUND') notifyFault(e);
    }
  };
  const reopen = (e = closed.findLast((x) => Date.now() - x.at < REOPEN_MS)) => {
    if (!e) return;
    setClosed((c) => c.filter((x) => x !== e));
    if (JSON.stringify(latest.current.tabs) === JSON.stringify(e.after)) return put(e.before, e.before.find((x) => parts(x.root).some((q) => e.ids.includes(q.s)))?.id);
    for (const id of e.ids) addTab({ s: id });
  };
  const canReopen = closed.some((x) => Date.now() - x.at < REOPEN_MS);

  const detach = (tab: TabState) => {
    // Only the view moves; the shells do not notice.
    if (!openApp('terminal', { tabs: [tab], tab: tab.id }, { newWindow: true })) return;
    const left = latest.current.tabs.filter((x) => x.id !== tab.id);
    if (left.length) put(left);
    else win.close();
  };
  const go = (to: 'left' | 'right' | 'up' | 'down') => {
    const c = latest.current.current;
    const n = c && neighbour(c.root, c.on, to);
    if (c && n) change(c.id, (x) => ({ ...x, on: n }));
  };
  const turn = (by: number) => {
    const { tabs: l, current: c } = latest.current;
    if (c && l.length > 1) put(l, l[(l.indexOf(c) + by + l.length) % l.length]!.id);
  };
  const nextPart = () => {
    const c = latest.current.current;
    if (!c) return;
    const all = parts(c.root).map((x) => x.s);
    change(c.id, (x) => ({ ...x, on: all[(all.indexOf(x.on) + 1) % all.length]! }));
  };

  // What the window was opened for. It happens once, also if React repeats the effect.
  const asked = useRef('');
  useEffect(() => {
    const { folder, project, shell, arrangement, profile } = params as Record<string, unknown>;
    const key = JSON.stringify([folder, project, shell, arrangement, profile]);
    if (key === NOTHING || asked.current === key) {
      if (key === NOTHING) asked.current = '';
      return;
    }
    asked.current = key;
    if (typeof shell === 'string') show(shell);
    else if (arrangement) void openArrangement(arrangement as Arrangement, true);
    else void newTab({ folder: typeof folder === 'string' ? folder : undefined, project: typeof project === 'string' ? project : undefined, profile: typeof profile === 'string' ? profile : undefined }).then(() => setParams({ folder: undefined, project: undefined, profile: undefined }, { replace: true }));
  });
  // FIL-23: the paths go into the shown shell as soon as it is connected, or into a new one.
  const insert = Array.isArray(params.insert) ? params.insert.filter((x): x is string => typeof x === 'string' && x.startsWith('/')) : none;
  // HLP-01: a command from help waits at the prompt of the window in front until the person presses Enter.
  const waits = useStore(waitingCommand);
  const typed = win.active ? waits : '';
  const target = current && infos[current.on] && infos[current.on]!.state !== 'ended' ? current.on : undefined;
  const wantsShell = (insert.length > 0 || !!typed) && (!current || infos[current.on]?.state === 'ended');
  const opening = useRef(false);
  useEffect(() => {
    if (!insert.length && !typed) return;
    const screen = target && screens.current.get(target);
    if (screen) {
      if (typed) waitingCommand.set('');
      if (insert.length) setParams({ insert: undefined }, { replace: true });
      if (insert.length) screen.paste(`${insert.map(shellQuote).join(' ')} `);
      // Several lines are shown first, because a line break would run them.
      if (typed) screen.paste(typed, { always: typed.includes('\n') });
      screen.focus();
    } else if (wantsShell && !opening.current) {
      opening.current = true;
      void newTab({}).finally(() => { opening.current = false; if (!latest.current.current) setParams({ insert: undefined }, { replace: true }); });
    }
  }); // it looks again after each drawing, because the shell may not be there yet
  useEffect(() => {
    if (params.list) setDialog('list');
    const wanted = dialogs.find((x) => x === params.dialog);
    if (!wanted) return;
    setDialog(wanted);
    setParams({ dialog: undefined }, { replace: true });
  }, [params.list, params.dialog, setParams]);

  const openArrangement = async (a: Arrangement, here?: boolean) => {
    setDialog(null);
    if (!here && latest.current.tabs.length) return void openApp('terminal', { arrangement: a }, { newWindow: true });
    for (const s of a.tabs) {
      try {
        addTab(await fromSaved(s, async (folder) => {
          const p = await make({ folder });
          if (!p) throw new Error('stopped');
          return p;
        }));
      } catch {
        return; // make() has said why
      }
    }
  };

  const nameOf = (x: TabState) => {
    const i = infos[x.on];
    return i ? shellName(i, home) : lost.has(x.on) ? t('part.lost') : t('part.opening');
  };
  const title = current ? nameOf(current) : '';
  useEffect(() => setTitle(title), [title, setTitle]);
  useEffect(() => {
    if (current && rang.has(current.on) && win.visible) setRang((r) => new Set([...r].filter((x) => x !== current.on)));
  }, [current, rang, win.visible]);

  useShortcut('ctrl+shift+Enter', t('menu.newTab'), () => void newTab());
  useShortcut('ctrl+shift+e', t('menu.right'), () => void splitTo('right'), !!current);
  useShortcut('ctrl+shift+d', t('menu.below'), () => void splitTo('below'), !!current);
  useShortcut('ctrl+shift+x', t('menu.closePart'), () => current && void close([current.on]), !!current);
  useShortcut('ctrl+shift+m', t('menu.zoom'), () => setZoom((z) => !z), !!current);
  useShortcut('ctrl+shift+s', t('menu.list'), () => setDialog('list'));
  useShortcut('ctrl+shift+f', t('menu.find'), () => current && screens.current.get(current.on)?.find(), !!current);
  useShortcut('ctrl+shift+h', t('past.title'), () => setDialog('history'), !!choices.data?.shell);
  useShortcut('ctrl+shift+ArrowLeft', t('go.left'), () => go('left'), !!current);
  useShortcut('ctrl+shift+ArrowRight', t('go.right'), () => go('right'), !!current);
  useShortcut('ctrl+shift+ArrowUp', t('go.up'), () => go('up'), !!current);
  useShortcut('ctrl+shift+ArrowDown', t('go.down'), () => go('down'), !!current);
  useShortcut('ctrl+shift+PageDown', t('go.next'), () => turn(1), tabs.length > 1);
  useShortcut('ctrl+shift+PageUp', t('go.previous'), () => turn(-1), tabs.length > 1);

  const items = (): MenuItem[] => {
    const many = !!current && parts(current.root).length > 1;
    const i = current && infos[current.on];
    return [
      { label: t('menu.newIn'), icon: SquareArrowRight, run: () => setDialog('open') },
      ...(current && !phone ? [
        { label: t('menu.right'), icon: Columns2, keys: 'ctrl+shift+e', run: () => void splitTo('right') },
        { label: t('menu.below'), icon: Rows2, keys: 'ctrl+shift+d', run: () => void splitTo('below') },
      ] : []),
      ...(many && !phone ? [
        { label: t('menu.grid'), icon: LayoutGrid, run: () => change(current.id, (x) => ({ ...x, root: grid(x.root) })) },
        { label: zoom ? t('menu.unzoom') : t('menu.zoom'), icon: zoom ? Minimize2 : Maximize2, keys: 'ctrl+shift+m', run: () => setZoom(!zoom) },
      ] : []),
      ...(many && phone ? [{ label: t('menu.nextPart'), icon: SquareArrowRight, run: nextPart }] : []),
      ...(current ? [
        { label: t('menu.rename'), icon: Pencil, run: () => setDialog('rename') },
        ...(phone ? [] : [{ label: t('menu.detach'), icon: ExternalLink, run: () => detach(current) }]),
        { label: t('menu.closePart'), icon: X, keys: 'ctrl+shift+x', run: () => void close([current.on]) },
      ] : []),
      ...(i && i.state === 'running' && i.viewers > 1 ? [{ label: t('fit.label'), icon: Maximize2, items: (['mine', '', 'keep'] as Fit[]).map((f) => ({ label: t(`fit.${f || 'smallest'}`), checked: fit(current.on) === f, run: () => { try { localStorage.setItem(FIT, f); } catch { /* It then holds for this window. */ } setFitOf((o) => ({ ...o, [current.on]: f })); } })) }] : []),
      ...(canReopen ? [{ label: t('menu.reopen'), icon: RotateCcw, run: () => reopen() }] : []),
      'divider',
      ...(current ? [
        { label: t('menu.find'), icon: Search, keys: 'ctrl+shift+f', run: () => screens.current.get(current.on)?.find() },
        { label: t('save.title'), icon: FileDown, run: () => setDialog('output') },
      ] : []),
      { label: t('past.title'), icon: Past, keys: 'ctrl+shift+h', run: () => setDialog('history') },
      ...(i?.state === 'running' ? [{ label: t('bell.title'), icon: i.bell ? BellRing : Bell, run: () => setDialog('bell') }] : []),
      ...(can('runbooks.run') ? [{ label: t('menu.snippets'), icon: Bookmark, run: () => void openApp('snippets', i?.state === 'running' ? { shell: i.id } : {}) }] : []),
      'divider',
      { label: t('profile.title'), icon: SquareUser, run: () => setDialog('profiles') },
      ...(can('terminal.ssh') ? [{ label: t('far.title'), icon: Network, run: () => setDialog('remotes') }] : []),
      ...(can('terminal.elevated') && !phone ? [{ label: t('root.title'), icon: ShieldAlert, run: () => setDialog('elevate') }] : []),
      ...(can('containers.exec') ? [{ label: t('menu.container'), icon: Box, run: () => void openApp('containers', { tab: 'shell' }) }] : []),
      { label: t('menu.list'), icon: ListTree, keys: 'ctrl+shift+s', run: () => setDialog('list') },
      { label: t('menu.arrangements'), icon: LayoutGrid, run: () => setDialog('arrangements') },
      ...(current ? [{ label: t('menu.save'), icon: Save, run: () => setDialog('save') }] : []),
      ...(can('collab.terminal') && i?.state === 'running' ? [{ label: t('share.live'), icon: UsersRound, run: () => void openApp('together', { tab: 'shells', shell: i.id }) }] : []),
      { label: t('share.list'), icon: Share2, run: () => setDialog('shares') },
      ...(can('terminal.elevated') ? [{ label: t('tape.title'), icon: ShieldAlert, run: () => setDialog('tapes') }] : []),
      { label: t('menu.settings'), icon: Settings2, run: () => setDialog('settings') },
    ];
  };

  const here = current ? infos[current.on] : undefined;
  const screen = current ? screens.current.get(current.on) : undefined;
  const closeDialog = () => { setDialog(null); setTimeout(() => screens.current.get(latest.current.current?.on ?? '')?.focus()); };
  const opened = (i: ShellInfo) => { learn(i); setDialog(null); addTab({ s: i.id, f: i.folder }); };
  /** Puts a command at the prompt. Several lines are always shown first, because a line break would run them. */
  const insertText = (c: string) => setTimeout(() => { const x = screens.current.get(latest.current.current?.on ?? ''); x?.paste(c, { always: c.includes('\n') }); x?.focus(); });

  /** A tab that is pulled away from the row becomes its own window. The menu does the same. */
  const pull = (e: PointerEvent<HTMLDivElement>) => {
    const el = (e.target as HTMLElement).closest('[role=tab]');
    if (!el || phone || e.button !== 0 || e.pointerType === 'touch') return;
    const at = [...e.currentTarget.querySelectorAll('[role=tab]')].indexOf(el);
    const y = e.clientY;
    const up = (u: globalThis.PointerEvent) => {
      const x = latest.current.tabs[at];
      if (x && Math.abs(u.clientY - y) > 60) detach(x);
    };
    addEventListener('pointerup', up, { once: true });
  };

  const more = <Menu align="end" items={items} label={t('menu.more')} trigger={<IconButton plain icon={Ellipsis} label={t('menu.more')} />} />;
  const inside = (
    <div className="relative h-full overflow-hidden bg-line">
      {tabs.flatMap((tab) => {
        const { leaves } = measure(tab.root);
        const alone = zoom || phone;
        return leaves.map((l) => ({ tab, l, several: leaves.length > 1, shown: tab === current && (!alone || l.id === tab.on), alone }));
      }).sort((a, b) => (a.l.id < b.l.id ? -1 : 1)).map(({ tab, l, shown, alone, several }) => (
        <div key={l.id} hidden={!shown} className="absolute"
          style={alone ? { inset: 0 } : { left: `calc(${l.x * 100}% + ${l.x ? 0.5 : 0}px)`, top: `calc(${l.y * 100}% + ${l.y ? 0.5 : 0}px)`, width: `calc(${l.w * 100}% - ${l.w < 1 ? 0.5 : 0}px)`, height: `calc(${l.h * 100}% - ${l.h < 1 ? 0.5 : 0}px)` }}>
          <Part info={infos[l.id]} lost={lost.has(l.id)} home={home} root={choices.data?.root ?? false} on={shown && tab.on === l.id} several={several}
            onInfo={learn} onBell={() => { change(tab.id, (x) => ({ ...x, on: l.id })); setDialog('bell'); }} onClose={() => void close([l.id])}>
            <Suspense fallback={null}>
              <TerminalScreen id={l.id} label={infos[l.id] ? shellName(infos[l.id]!, home) : t('app.title')} active={win.active && shown && tab.on === l.id && !dialog} visible={win.visible && shown} prefs={prefs} keyBar={phone} home={home}
                ref={(h) => { if (h) screens.current.set(l.id, h); else screens.current.delete(l.id); }}
                onInfo={learn} take={how.current.get(l.id) === 'take'} fit={fit(l.id)} look={infos[l.id]?.profile ? profiles.data?.find((x) => x.id === infos[l.id]!.profile)?.look : undefined}
                onBell={() => (tab.id !== latest.current.current?.id || !win.visible) && setRang((r) => new Set([...r, l.id]))}
                onFocus={() => tab.on !== l.id && change(tab.id, (x) => ({ ...x, on: l.id }))}
                onClose={() => void close([l.id])}
                onGone={() => setLost((x) => new Set([...x, l.id]))}
                onNew={(w) => void make({ folder: parts(tab.root).find((q) => q.s === l.id)?.f, ...w }).then((p) => p && change(tab.id, (x) => ({ ...x, root: replace(x.root, l.id, p), on: p.s })))}
                menu={() => items()} />
            </Suspense>
          </Part>
        </div>
      ))}
      {current && !zoom && !phone && measure(current.root).edges.map((e) => (
        <Border key={e.path} edge={e} label={t('split.border')} onMove={(r) => change(current.id, (x) => ({ ...x, root: setRatio(x.root, e.path, r) }))} />
      ))}
    </div>
  );

  return (
    <div ref={room} className="h-full" onPointerDown={pull}>
      {current ? (
        <Tabs label={t('tabs')} value={current.id} onChange={(id) => put(latest.current.tabs, id)} onClose={(id) => void close(parts(tabs.find((x) => x.id === id)!.root).map((q) => q.s))}
          tabs={tabs.map((x) => {
            const far = infos[x.on]?.remote;
            const root = infos[x.on]?.raised && infos[x.on]?.state !== 'ended';
            const bell = parts(x.root).some((q) => rang.has(q.s));
            return { id: x.id, label: nameOf(x), icon: bell ? Bell : root ? ShieldAlert : far ? Network : SquareTerminal, mark: root ? <Badge tone="danger">{t('root.badge')}</Badge> : bell ? <Badge tone="info">{t('part.rang')}</Badge> : far ? <Badge tone="info">{far}</Badge> : undefined, closable: true };
          })}
          extra={<><IconButton icon={Plus} label={t('menu.newTab')} keys="ctrl+shift+Enter" onClick={() => void newTab()} />{more}</>}>
          {inside}
        </Tabs>
      ) : <Start choices={choices} onOpen={() => void newTab({})} onChoose={() => setDialog('open')} onShow={show} onFar={can('terminal.ssh') ? () => setDialog('remotes') : undefined} profiles={profiles.data ?? []} onProfile={(id) => void newTab({ profile: id })} />}
      {dialog === 'list' && <Shells home={home} here={tabs.flatMap((x) => parts(x.root).map((q) => q.s))} onShow={show} onClose={() => setDialog(null)} />}
      {dialog === 'open' && <OpenDialog choices={choices.data} folder={folderNow()} onClose={() => setDialog(null)} onOpen={async (w) => { const p = await make(w); if (p) { addTab(p); setDialog(null); } }} />}
      {dialog === 'rename' && current && infos[current.on] && <Rename info={infos[current.on]!} onClose={() => setDialog(null)} onDone={learn} />}
      {dialog === 'settings' && <Settings prefs={prefs} history={choices.data?.history ?? false} onClose={() => setDialog(null)} onPrefs={(x) => choices.set((o) => ({ ...o, prefs: x }))} />}
      {dialog === 'save' && <SaveArrangement tabs={tabs.map((x) => toSaved(x.root, (id) => infos[id]?.folder))} onClose={() => setDialog(null)} />}
      {dialog === 'history' && <History info={here} home={home} onClose={closeDialog} onInsert={here?.state === 'running' ? (c) => { setDialog(null); insertText(c); } : undefined} />}
      {dialog === 'output' && here && screen && <SaveOutput info={here} home={home} text={screen.text} onClose={closeDialog} />}
      {dialog === 'shares' && <Shares onClose={closeDialog} />}
      {dialog === 'elevate' && <Elevate onClose={closeDialog} onShow={show} onOpen={opened} />}
      {dialog === 'tapes' && <Recordings onClose={closeDialog} />}
      {dialog === 'remotes' && <Remotes account={here?.account ?? me.person.account ?? ''} size={() => screen?.size() ?? { cols: 80, rows: 24 }} onClose={closeDialog} onOpen={opened} />}
      {(dialog === 'profiles' || dialog === 'profile') && <Profiles choices={choices.data} info={here} create={dialog === 'profile'} onClose={closeDialog} onOpen={(id) => { setDialog(null); void newTab({ profile: id }); }} />}
      {dialog === 'bell' && here && <BellDialog info={here} home={home} onInfo={learn} onClose={closeDialog} />}
      {typeof params.share === 'string' && <Shared id={params.share} onClose={() => setParams({ share: undefined }, { replace: true })} />}
      {first && <LookFirst fault={first.fault} busy={busy} onClose={() => setFirst(null)} onRun={async (seen) => {
        setBusy(true);
        const p = await make({ ...first.w, seen }, first.then);
        setBusy(false);
        if (p) { setFirst(null); first.then(p); }
      }} />}
      {dialog === 'arrangements' && <Arrangements onOpen={(a) => void openArrangement(a)} onClose={() => setDialog(null)} />}
    </div>
  );
}

const count = (l: TabState[]) => l.reduce((n, x) => n + parts(x.root).length, 0);
function drop(l: TabState[], ids: string[]): TabState[] {
  return l.flatMap((x) => {
    let root: Pane | null = x.root;
    for (const id of ids) root = root && without(root, id);
    if (!root) return [];
    const left = parts(root).map((q) => q.s);
    return [{ ...x, root, on: left.includes(x.on) ? x.on : left[0]! }];
  });
}

/** Frame of one shell: what runs, as whom, and where. */
function Part({ info, lost, home, root, on, several, onInfo, onBell, onClose, children }: { info?: ShellInfo; lost: boolean; home?: string; root: boolean; on: boolean; several: boolean; onInfo: (i: ShellInfo) => void; onBell: () => void; onClose: () => void; children: React.ReactNode }) {
  const t = useT('trm');
  const folder = info && (home && (info.folder === home || info.folder.startsWith(`${home}/`)) ? `~${info.folder.slice(home.length)}` : info.folder);
  const raised = info?.raised && info.state === 'running';
  const long = useLong(info);
  return (
    <div className={`flex h-full flex-col ${raised ? 'border-4 border-danger' : info?.remote ? 'border-t-4 border-t-info' : ''}`}>
      {raised && <RootBar info={info} onInfo={onInfo} />}
      <div className={`flex h-7 shrink-0 items-center gap-2 border-b px-2 text-small ${on && several ? 'border-accent bg-tint' : 'border-line bg-sunken'}`}>
        {info ? (
          <>
            <span className="shrink-0 font-semibold">{info.account}</span>
            {info.remote && <Badge tone="info">{t('far.frame', { name: info.remote })}</Badge>}
            {root && !info.raised && !info.remote && <Tooltip text={t('part.rootMeaning')}><span tabIndex={0} className="flex shrink-0 items-center gap-1 rounded-sm text-warning"><ShieldAlert size={14} aria-hidden />{t('part.root')}</span></Tooltip>}
            <span className="min-w-0 flex-1 truncate font-mono text-soft" title={info.folder}>{folder}</span>
            {info.state === 'ended' && <Badge>{t('part.ended')}</Badge>}
            {info.viewers > 1 && <Tooltip text={t('part.viewsMeaning')}><span tabIndex={0} className="shrink-0 rounded-sm text-soft">{t('part.views', { count: info.viewers })}</span></Tooltip>}
            {info.state === 'running' && (long && !info.bell ? <Button small variant="quiet" icon={Bell} onClick={onBell}>{t('bell.offer')}</Button>
              : (info.busy || info.bell) && <IconButton small icon={info.bell ? BellRing : Bell} pressed={info.bell ? true : undefined} label={t(info.bell ? 'bell.change' : 'bell.offer')} onClick={onBell} />)}
          </>
        ) : <span className="flex-1 text-soft">{lost ? t('part.lost') : t('part.opening')}</span>}
        {several && <IconButton small icon={X} label={t('menu.closePart')} keys="ctrl+shift+x" onClick={onClose} />}
      </div>
      <div className="min-h-0 flex-1">{children}</div>
    </div>
  );
}

/** A command that has been running for 30 seconds. */
function useLong(i?: ShellInfo): boolean {
  const since = i?.busy && i.commandAt ? Date.parse(i.commandAt) : 0;
  const [, again] = useState(0);
  const left = since ? since + 30_000 - Date.now() : 0;
  useEffect(() => {
    if (left <= 0) return;
    const x = setTimeout(() => again((n) => n + 1), left + 50);
    return () => clearTimeout(x);
  }, [left]);
  return since > 0 && left <= 0;
}

/** The line between two parts, for the mouse and the arrow keys. */
function Border({ edge: e, label, onMove }: { edge: Edge; label: string; onMove: (r: number) => void }) {
  const right = e.d === 'right';
  const [r, setR] = useState<number | null>(null);
  const at = (r ?? e.r) * (right ? e.of.w : e.of.h) + (right ? e.of.x : e.of.y);
  const drag = (p: PointerEvent<HTMLDivElement>) => {
    p.preventDefault();
    const el = p.currentTarget;
    el.setPointerCapture(p.pointerId);
    const box = el.parentElement!.getBoundingClientRect();
    const read = (m: globalThis.PointerEvent) => {
      const v = right ? ((m.clientX - box.x) / box.width - e.of.x) / e.of.w : ((m.clientY - box.y) / box.height - e.of.y) / e.of.h;
      return Math.min(0.95, Math.max(0.05, v));
    };
    const move = (m: globalThis.PointerEvent) => setR(read(m));
    const end = (m: globalThis.PointerEvent) => {
      el.removeEventListener('pointermove', move);
      setR(null);
      if (m.type === 'pointerup') onMove(read(m));
    };
    el.addEventListener('pointermove', move);
    el.addEventListener('pointerup', end, { once: true });
    el.addEventListener('pointercancel', end, { once: true });
  };
  return (
    <div role="separator" tabIndex={0} aria-label={label} aria-orientation={right ? 'vertical' : 'horizontal'} aria-valuenow={Math.round((r ?? e.r) * 100)} aria-valuemin={5} aria-valuemax={95}
      onPointerDown={drag}
      onKeyDown={(k) => {
        const by = { ArrowLeft: -0.05, ArrowUp: -0.05, ArrowRight: 0.05, ArrowDown: 0.05 }[k.key];
        if (!by || k.ctrlKey || k.altKey) return;
        k.preventDefault();
        onMove(e.r + by);
      }}
      className={`absolute z-10 touch-none hover:bg-accent focus-visible:bg-accent ${right ? '-ml-1 w-2 cursor-col-resize' : '-mt-1 h-2 cursor-row-resize'}`}
      style={right ? { left: `${at * 100}%`, top: `${e.y * 100}%`, height: `${e.h * 100}%` } : { top: `${at * 100}%`, left: `${e.x * 100}%`, width: `${e.w * 100}%` }} />
  );
}

/** Nothing is open yet: begin here, or go on with a shell that is still running. */
function Start({ choices, profiles, onOpen, onChoose, onShow, onFar, onProfile }: { choices: ReturnType<typeof useChoices>; profiles: { id: string; name: string }[]; onOpen: () => void; onChoose: () => void; onShow: (id: string, how?: 'take' | 'watch') => void; onFar?: () => void; onProfile: (id: string) => void }) {
  const t = useT('trm');
  const list = useWish<{ shells: ShellInfo[] }>('terminal.list', {}, { on: 'terminal.*' });
  const running = (list.data?.shells ?? []).filter((i) => i.state === 'running');
  return (
    <View state={choices}>
      {(c) => c.shell === ''
        ? <Empty icon={ShieldAlert} title={t('none.title')} body={t('none.body')} />
        : (
          <div className="flex h-full flex-col items-center justify-center gap-4 overflow-auto p-6 text-center">
            <SquareTerminal size={28} strokeWidth={1.25} aria-hidden className="text-soft" />
            <h2 className="max-w-md text-title font-semibold text-balance">{t('start.title')}</h2>
            <div className="flex flex-wrap justify-center gap-2">
              <Button variant="primary" autoFocus onClick={onOpen}>{t('start.open')}</Button>
              <Button onClick={onChoose}>{t('start.choose')}</Button>
              {onFar && <Button icon={Network} onClick={onFar}>{t('far.title')}</Button>}
            </div>
            {profiles.length > 0 && <div role="group" aria-label={t('profile.title')} className="flex flex-wrap justify-center gap-2">{profiles.slice(0, 6).map((p) => <Button key={p.id} small icon={SquareUser} onClick={() => onProfile(p.id)}>{p.name}</Button>)}</div>}
            {running.length > 0 && (
              <div className="w-full max-w-md text-start">
                <h3 className="mb-1 font-semibold">{t('start.running', { count: running.length })}</h3>
                <ul className="flex flex-col gap-1">
                  {running.slice(0, 8).map((i) => (
                    <li key={i.id} className="flex items-center gap-2 rounded-md border border-line px-3 py-1.5">
                      <span className="min-w-0 flex-1 truncate">{shellName(i, c.home)}</span>
                      <Button small aria-label={t('start.showNamed', { name: shellName(i, c.home) })} onClick={() => onShow(i.id, i.viewers ? 'take' : undefined)}>{t(i.viewers ? 'list.take' : 'list.show')}</Button>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </div>
        )}
    </View>
  );
}
