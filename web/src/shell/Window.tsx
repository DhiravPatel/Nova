import { ArrowLeftToLine, ArrowRightToLine, CircleHelp, Eye, Grid2x2, Layers, Link, Maximize2, MessageSquare, Minimize2, Minus, Move, PinOff, Pin as PinIcon, Scaling, Send, Trash2, X } from 'lucide-react';
import { Component, Suspense, use, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentType, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react';
import { loadTexts } from '@/i18n';
import { openApp, type AppDef } from '@/sdk/apps.ts';
import { announce } from '@/sdk/announce.ts';
import { notifyFault } from '@/sdk/action.ts';
import { format } from '@/sdk/format.ts';
import { help } from '@/sdk/help.ts';
import { calm, look, useLook } from '@/sdk/look.ts';
import { useMe } from '@/sdk/me.ts';
import { notify } from '@/sdk/notices.ts';
import { stable as text, useStore } from '@/sdk/store.ts';
import { WindowContext, type WindowHandle } from '@/sdk/window.ts';
import { cx, useCore } from '@/ui/base.ts';
import { Button, ContextMenu, Empty, IconButton, Menu, Skeleton, useLate, type MenuItem } from '@/ui';
import { cellOf, gridCells, modeOf, target, type Cell } from './arrange.ts';
import { area, BAR, closeWin, desk, focusWin, frontOf, minimise, minOf, openWindow, setCell, setMode, setParams, setRect, setTitle, snap, toggleMax, unsaved, winTitle, type Mode, type Win } from './desk.ts';
import { explain, ExplainLayer, ViewLine } from './Explain.tsx';
import { loadExplanation } from './explain.ts';
import { keysOf } from './keymap.ts';
import { copyWindowLink, forgetGone, goneThings, sendToMe, thingOf } from './links.ts';
import { assist } from './panels.ts';
import { allowedApp, allowedApps, appTitle, isViewOnly, knownApp } from './registry.ts';
import { everywhere, moveToSpace, spaceName } from './spaces.ts';
import { useShell } from './texts.ts';
import { ServerMark } from './ServerMark.tsx';

const loadedApps = new Map<string, Promise<ComponentType>>();
class LoadError extends Error {}
function loadApp(def: AppDef): Promise<ComponentType> {
  let p = loadedApps.get(def.id);
  if (!p) {
    p = Promise.all([def.component.load(), loadTexts(def.id), loadExplanation(def.id)]).then(([m]) => m.default, (e: unknown) => {
      throw new LoadError(String(e));
    });
    loadedApps.set(def.id, p);
  }
  return p;
}
/** Loads the code of an application before it is opened, for example while pointing at it. */
export const prepareApp = (def: AppDef): void =>
  void loadApp(def).catch(() => {
    // A visible window keeps the failure until somebody tries again.
    if (!desk.get().windows.some((w) => w.app === def.id)) loadedApps.delete(def.id);
  });

function Content({ def }: { def: AppDef }) {
  const App = use(loadApp(def));
  // eslint-disable-next-line react-hooks/static-components -- the promise is kept, so the component stays the same
  return <App />;
}
function Waiting() {
  const c = useCore();
  return <div role="status">{useLate() && <><span className="sr-only">{c('loading')}</span><Skeleton /></>}</div>;
}

/** An error stays in its window. */
class Boundary extends Component<{ children: ReactNode; fallback: (e: Error, again: () => void) => ReactNode }, { error: Error | null; round: number }> {
  override state: { error: Error | null; round: number } = { error: null, round: 0 };
  static getDerivedStateFromError = (error: Error) => ({ error });
  override componentDidCatch(e: Error) {
    console.error('A window ran into a problem', e);
  }
  override render() {
    const { error, round } = this.state;
    return error ? this.props.fallback(error, () => this.setState({ error: null, round: round + 1 })) : <Suspense key={round} fallback={<Waiting />}>{this.props.children}</Suspense>;
  }
}

function Fallback({ error, again }: { error: Error; again: () => void }) {
  const c = useCore();
  const load = error instanceof LoadError;
  return (
    <div role="alert" className="h-full overflow-auto">
      <Empty title={load ? c('win.loadFailed') : c('win.crashed')} body={load ? c('win.loadFailedNext') : c('win.crashedNext')} action={{ label: load ? c('retry') : c('win.reload'), run: again }} />
    </div>
  );
}

/** Puts a window into a part of the screen and offers the others for the rest. */
function arrangeTo(id: string, cell: Cell) {
  setCell(id, cell);
  assist.set(true);
}

function arrangements(w: Win, t: ReturnType<typeof useShell>): MenuItem[] {
  const { w: width } = area.get();
  const at = cellOf(w);
  const to = (mode: Mode): MenuItem => ({ label: t(`arrange.${mode}`), checked: w.mode === mode, run: () => arrangeTo(w.id, cellOf({ mode })!) });
  const own = gridCells(look.get().grid);
  const { cols } = look.get().grid;
  return [
    to('left'), to('right'),
    // A third of a small screen helps nobody.
    ...(width >= 1000 ? ['divider' as const, to('left3'), to('mid3'), to('right3'), to('left6'), to('right6')] : []),
    'divider', to('tl'), to('tr'), to('bl'), to('br'),
    ...(look.get().arrangement === 'own' ? ['divider' as const, { label: t('arrange.own'), items: own.map((c, i): MenuItem => ({ label: t('arrange.cell', { column: (i % cols) + 1, row: Math.floor(i / cols) + 1 }), checked: !!at && modeOf(at).mode === modeOf(c).mode && text(at) === text(c), run: () => arrangeTo(w.id, c) })) }] : []),
  ];
}

/** Things that can be talked about (COL-04); the server has the same list. */
const talkable = new Set(['project', 'app', 'container', 'database', 'service', 'schedule', 'file', 'alert', 'address', 'secret']);

export function windowItems(w: Win, c: ReturnType<typeof useCore>, t: ReturnType<typeof useShell>, o: { single: boolean; keyboard?: (how: 'move' | 'resize') => void }): MenuItem[] {
  const d = desk.get();
  const spaces = d.spaces;
  const thing = thingOf(knownApp(w.app), w.params);
  const withView = !!thing && text(thing.params) !== text(w.params);
  return [
    ...(o.single ? [] : [
      { label: w.mode === 'max' ? c('win.restore') : c('win.maximise'), icon: w.mode === 'max' ? Minimize2 : Maximize2, keys: keysOf('max'), run: () => toggleMax(w.id) },
      { label: c('win.minimise'), icon: Minus, keys: keysOf('min'), run: () => minimise(w.id) },
      { label: c('win.left'), icon: ArrowLeftToLine, keys: keysOf('left'), run: () => { snap(w.id, 'left'); assist.set(true); } },
      { label: c('win.right'), icon: ArrowRightToLine, keys: keysOf('right'), run: () => { snap(w.id, 'right'); assist.set(true); } },
      { label: t('arrange.title'), icon: Grid2x2, items: arrangements(w, t) },
    ]),
    ...(o.keyboard ? ['divider' as const, { label: c('win.move'), icon: Move, run: () => o.keyboard!('move') }, { label: c('win.resize'), icon: Scaling, run: () => o.keyboard!('resize') }] : []),
    ...(spaces.length > 1 ? ['divider' as const,
      { label: t('spaces.moveTo'), icon: Layers, items: spaces.map((s): MenuItem => ({ label: spaceName(d, s), checked: !w.all && (w.space ?? spaces[0]!.id) === s.id, run: () => moveToSpace(w.id, s.id) })) },
      { label: w.all ? t('spaces.onlyHere') : t('spaces.everywhere'), icon: w.all ? PinOff : PinIcon, run: () => everywhere(w.id) }] : []),
    ...(o.single || spaces.length > 1 || o.keyboard ? ['divider' as const] : []),
    { label: t('link.copy'), icon: Link, keys: keysOf('copyLink'), run: () => copyWindowLink(w.id) },
    ...(thing && talkable.has(thing.kind) && allowedApp('together') ? [{ label: t('here.comments'), icon: MessageSquare, run: () => void openWindow('together', { tab: 'comments', kind: thing.kind, id: thing.id, name: winTitle(w) }) }] : []),
    ...(withView ? [{ label: t('link.copyObject'), icon: Link, run: () => copyWindowLink(w.id, true) }] : []),
    ...(help.get() ? [{ label: t('explain.open'), icon: CircleHelp, keys: keysOf('help'), run: () => setTimeout(() => explain(w), 30) }] : []),
    'divider',
    { label: c('win.close'), icon: X, keys: keysOf('close'), run: () => closeWin(w.id) },
  ];
}

const edges = ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw'] as const;
const edgeClass: Record<(typeof edges)[number], string> = {
  n: 'inset-x-2 -top-1 h-2 cursor-ns-resize', s: 'inset-x-2 -bottom-1 h-2 cursor-ns-resize', e: 'inset-y-2 -right-1 w-2 cursor-ew-resize', w: 'inset-y-2 -left-1 w-2 cursor-ew-resize',
  ne: '-top-1 -right-1 size-3 cursor-nesw-resize', sw: '-bottom-1 -left-1 size-3 cursor-nesw-resize', nw: '-top-1 -left-1 size-3 cursor-nwse-resize', se: '-right-1 -bottom-1 size-3.5 cursor-nwse-resize',
};
type Box = { x: number; y: number; w: number; h: number };
let slowTold = false;

export function WindowFrame({ win, z, box, here, covered, single, mount, onPreview }: {
  win: Win; z: number;
  /** Where it is drawn. */
  box: Box;
  /** False in another workspace, or behind the start page of a phone. */
  here: boolean;
  covered: boolean; single: boolean;
  /** False while more important windows are loading. */
  mount: boolean;
  onPreview: (c: Cell | null) => void;
}) {
  const c = useCore();
  const t = useShell();
  const { textSize } = useLook();
  const def = allowedApp(win.app);
  const a = useStore(area);
  const front = useStore(desk, (d) => frontOf(d)?.id === win.id) && here;
  const [tab, setTab] = useState(!document.hidden);
  const [keyboard, setKeyboard] = useState<{ how: 'move' | 'resize'; from: Box; mode: Mode; cell?: Cell } | null>(null);
  const el = useRef<HTMLElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const helps = useStore(help, (h) => !!h);
  const lastFocus = useRef<HTMLElement | null>(null);
  const { id } = win;
  const title = winTitle(win);

  useEffect(() => {
    const f = () => setTab(!document.hidden);
    document.addEventListener('visibilitychange', f);
    return () => document.removeEventListener('visibilitychange', f);
  }, []);

  // The keyboard follows the front window and returns to the place it left.
  useEffect(() => {
    if (!front || el.current?.contains(document.activeElement)) return;
    if (document.activeElement?.closest('[role=dialog], [role=alertdialog]')) return;
    const l = lastFocus.current;
    (l?.isConnected && !l.closest('[hidden]') ? l : el.current)?.focus({ preventScroll: true });
  }, [front]);

  // Minimising shows where the window went. The state is already changed; nobody waits for it.
  const away = win.min || !here || (single && !front);
  const wasAway = useRef(away);
  useLayoutEffect(() => {
    const e = el.current;
    if (!e || wasAway.current === away) return;
    wasAway.current = away;
    const goal = document.querySelector(`[data-dock-app="${CSS.escape(win.app)}"]`)?.getBoundingClientRect();
    // Only minimising is shown: a whole workspace that flies away would be too much.
    if (calm() || single || !win.min === away || !goal?.width || !e.animate) return;
    e.hidden = false;
    const r = e.getBoundingClientRect();
    const small = { transform: `translate(${goal.x + goal.width / 2 - r.x - r.width / 2}px, ${goal.y + goal.height / 2 - r.y - r.height / 2}px) scale(0.08)`, opacity: 0 };
    const big = { transform: 'none', opacity: 1 };
    const anim = e.animate(away ? [big, small] : [small, big], { duration: 180, easing: 'cubic-bezier(0.2,0.7,0.3,1)' });
    const done = () => { e.hidden = wasAway.current; };
    anim.onfinish = done;
    anim.oncancel = done;
    return () => anim.cancel();
  }, [away, single, win.app, win.min]);

  const { params } = win;
  const handle = useMemo<WindowHandle>(() => ({
    id, app: win.app, params, active: front, visible: !away && !covered && tab, phone: single,
    setParams: (p, o) => setParams(id, p, o),
    setTitle: (t) => setTitle(id, t),
    setUnsaved: (u) => void (u ? unsaved.set(id, u) : unsaved.delete(id)),
    close: () => void closeWin(id),
  }), [id, win.app, params, front, away, covered, tab, single]);
  // These stay the same for effects that depend on them.
  const stable = useRef(handle);
  const value = useMemo(() => ({ ...handle, setParams: stable.current.setParams, setTitle: stable.current.setTitle, setUnsaved: stable.current.setUnsaved, close: stable.current.close }), [handle]);

  const least = useMemo(() => (textSize ? minOf(win.app) : { w: 0, h: 0 }), [win.app, textSize]);
  const minW = Math.min(least.w, a.w);
  const minH = Math.min(least.h, a.h);
  const sized = (b: Box, edge: string, dx: number, dy: number): Box => {
    const n = { ...b };
    if (edge.includes('e')) n.w = Math.max(minW, b.w + dx);
    if (edge.includes('s')) n.h = Math.max(minH, b.h + dy);
    if (edge.includes('w')) { n.w = Math.max(minW, b.w - dx); n.x = b.x + b.w - n.w; }
    if (edge.includes('n')) { const y = Math.max(0, b.y + dy); n.h = Math.max(minH, b.y + b.h - y); n.y = b.y + b.h - n.h; }
    return n;
  };
  const show = (b: Box) => {
    const s = el.current!.style;
    s.transform = `translate(${b.x}px, ${b.y}px)`;
    s.width = `${b.w}px`;
    s.height = `${b.h}px`;
  };

  /** Moves the element directly while the pointer is down; the state follows at the end. */
  const drag = (e: PointerEvent, edge: string | null) => {
    if (e.button !== 0 || single || (e.target as HTMLElement).closest('[data-no-drag]')) return;
    focusWin(id);
    const grip = e.currentTarget as HTMLElement;
    const start = { x: e.clientX, y: e.clientY };
    let from = box;
    let now = box;
    let goal: Cell | null = null;
    let moved = false;
    let frame = 0;
    let last = 0;
    let slow = 0;
    const origin = el.current!.offsetParent!.getBoundingClientRect();
    const move = (m: globalThis.PointerEvent) => {
      const dx = m.clientX - start.x;
      const dy = m.clientY - start.y;
      if (!moved && Math.hypot(dx, dy) < 4) return;
      if (!moved) {
        moved = true;
        document.body.style.userSelect = 'none';
        if (!edge && win.mode !== 'free') {
          // A window that filled a part becomes free again below the pointer.
          const w = Math.min(win.rect.w, a.w);
          from = { x: start.x - origin.x - w * ((start.x - origin.x - box.x) / box.w), y: box.y, w, h: Math.min(win.rect.h, a.h) };
        }
      }
      now = edge ? sized(from, edge, dx, dy) : { ...from, x: from.x + dx, y: Math.max(0, from.y + dy) };
      if (!edge) {
        const l = look.get();
        const next = target({ x: m.clientX - origin.x, y: m.clientY - origin.y }, a, l.arrangement, l.grid, m.shiftKey);
        if (text(next) !== text(goal)) onPreview(next);
        goal = next;
      }
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame((t) => {
        if (last && t - last > 60 && t - last < 1000) slow++;
        last = t;
        show(now);
      });
    };
    // At once, not with the first movement: a quick mouse has left the narrow edge by then.
    grip.setPointerCapture(e.pointerId);
    const stop = (keep: boolean) => {
      grip.removeEventListener('pointermove', move);
      grip.removeEventListener('pointerup', up);
      grip.removeEventListener('pointercancel', cancel);
      removeEventListener('keydown', esc, true);
      cancelAnimationFrame(frame);
      document.body.style.userSelect = '';
      onPreview(null);
      if (!moved) return;
      // The element returns to where the state has it; if that changes, React moves it on.
      show(keep && !goal ? now : box);
      if (keep && goal) arrangeTo(id, goal);
      else if (keep) setRect(id, now);
      const paused = desk.get().windows.filter((w) => w.min).length;
      if (slow > 8 && paused && !slowTold) {
        slowTold = true;
        notify({ tone: 'warning', text: c('win.slow', { count: paused }) });
      }
    };
    const up = () => stop(true);
    const cancel = () => stop(false);
    const esc = (k: globalThis.KeyboardEvent) => {
      if (k.key !== 'Escape') return;
      k.stopPropagation();
      stop(false);
    };
    grip.addEventListener('pointermove', move);
    grip.addEventListener('pointerup', up);
    grip.addEventListener('pointercancel', cancel);
    addEventListener('keydown', esc, true);
  };

  const onKeyboard = (e: KeyboardEvent) => {
    if (!keyboard) return;
    e.stopPropagation();
    const by = e.shiftKey ? 4 : 32;
    const d = { ArrowLeft: [-by, 0], ArrowRight: [by, 0], ArrowUp: [0, -by], ArrowDown: [0, by] }[e.key];
    if (d) setRect(id, keyboard.how === 'move' ? { ...box, x: Math.max(96 - box.w, Math.min(a.w - 96, box.x + d[0]!)), y: Math.max(0, Math.min(a.h - BAR, box.y + d[1]!)) } : { ...sized(box, 'es', d[0]!, d[1]!) });
    else if (e.key === 'Escape') {
      setRect(id, keyboard.from);
      setMode(id, keyboard.mode, keyboard.cell);
      setKeyboard(null);
    } else if (e.key === 'Enter' || e.key === 'Tab') setKeyboard(null);
    else return;
    e.preventDefault();
    if (!d) requestAnimationFrame(() => el.current?.focus());
  };

  const items = () => windowItems(win, c, t, { single, keyboard: single ? undefined : (how) => setTimeout(() => setKeyboard({ how, from: box, mode: win.mode, cell: win.cell }), 30) });
  const Icon = def?.icon;
  const round = !single && win.mode === 'free';
  return (
    <section
      ref={el} aria-label={title} tabIndex={-1} hidden={away} data-window={id}
      onPointerDownCapture={() => focusWin(id)}
      onFocusCapture={(e) => { if (e.target !== el.current) lastFocus.current = e.target as HTMLElement; focusWin(id); }}
      className={cx('absolute top-0 left-0 flex flex-col bg-panel outline-none', round && 'rounded-lg', !single && 'shadow-window')}
      style={{ transform: `translate(${box.x}px, ${box.y}px)`, width: single ? a.w : box.w, height: single ? a.h : box.h, zIndex: z, ...(single ? { transform: 'none' } : {}) }}
    >
      <ContextMenu items={items}>
        <header onPointerDown={(e) => drag(e, null)} onDoubleClick={(e) => !single && !(e.target as HTMLElement).closest('[data-no-drag]') && toggleMax(id)}
          className={cx('flex h-9 shrink-0 touch-none items-center gap-1 border-b border-line pr-1 pl-1 select-none touch:h-11', round && 'rounded-t-lg', front ? 'bg-raised' : 'bg-sunken')}>
          <span data-no-drag="" className="contents">
            <Menu items={items} trigger={<button type="button" aria-label={c('win.menu', { title })} className="flex size-7 shrink-0 items-center justify-center rounded-md hover:bg-hover touch:size-11">{Icon && <Icon size={17} aria-hidden className={front ? 'text-accent' : 'text-soft'} />}</button>} />
          </span>
          <h1 className={cx('min-w-0 flex-1 truncate', front ? 'font-semibold' : 'text-soft')} title={title}>{title}</h1>
          {!single && <ServerMark />}
          <span data-no-drag="" className="ml-1 flex shrink-0 items-center">
            {helps && <IconButton small icon={CircleHelp} label={t('explain.open')} keys={keysOf('help')} data-explains="" onClick={() => explain(win)} className={single ? 'size-9! touch:size-11!' : 'size-7!'} />}
            {!single && <IconButton small icon={Minus} label={c('win.minimise')} keys={keysOf('min')} onClick={() => minimise(id)} className="size-7!" />}
            {!single && <IconButton small icon={win.mode === 'max' ? Minimize2 : Maximize2} label={win.mode === 'max' ? c('win.restore') : c('win.maximise')} keys={keysOf('max')} onClick={() => toggleMax(id)} className="size-7!" />}
            <IconButton small icon={X} label={c('win.close')} keys={keysOf('close')} onClick={() => void closeWin(id)} className={single ? 'size-9! touch:size-11!' : 'size-7!'} />
          </span>
        </header>
      </ContextMenu>
      {def && isViewOnly(def.module) && <p role="status" className="flex shrink-0 items-center gap-2 border-b border-line bg-sunken px-3 py-1 text-small"><Eye size={14} aria-hidden className="text-info" />{t('modules.viewOnly')}</p>}
      <GoneStrip win={win} />
      <div ref={body} className={cx('relative min-h-0 flex-1 overflow-hidden', round && !helps && 'rounded-b-lg')}>
        <WindowContext value={value}>
          <Boundary fallback={(e, again) => <Fallback error={e} again={() => { if (e instanceof LoadError) loadedApps.delete(win.app); again(); }} />}>
            {def && mount && (single && a.w < 640 && def.phone === 'none' ? <LargeOnly win={win} def={def} /> : <Content def={def} />)}
          </Boundary>
        </WindowContext>
        {front && <ExplainLayer id={id} app={win.app} body={body} />}
      </div>
      <ViewLine app={win.app} round={round} />
      {round && edges.map((x) => <div key={x} aria-hidden onPointerDown={(e) => drag(e, x)} className={cx('absolute touch-none', edgeClass[x])} />)}
      {keyboard && (
        <div role="application" aria-label={c(`win.${keyboard.how}Hint`)} tabIndex={0} ref={(n) => n?.focus()} onKeyDown={onKeyboard} onBlur={() => setKeyboard(null)}
          className="absolute inset-0 z-20 flex items-center justify-center rounded-lg border-2 border-accent bg-panel/80 p-4 outline-none">
          <p className="max-w-xs rounded-md bg-raised p-3 text-center shadow-layer">{c(`win.${keyboard.how}Hint`)}</p>
        </div>
      )}
    </section>
  );
}

/** What a link pointed at is gone: who removed it, and the way to its history (DSK-16-E1). */
function GoneStrip({ win }: { win: Win }) {
  const c = useCore();
  const t = useShell();
  const g = useStore(goneThings, (m) => m[win.id]);
  if (!g || g.params !== text(win.params)) return null;
  return (
    <div role="alert" className="flex shrink-0 flex-wrap items-center gap-2 border-b border-line bg-sunken px-3 py-1.5">
      <Trash2 size={15} aria-hidden className="text-warning" />
      <p className="min-w-0 flex-1 [overflow-wrap:anywhere]">{t('link.deleted', { date: format.date(g.at ?? ''), name: g.by || t('link.somebody') })}</p>
      {g.history && allowedApp('audit') && <Button small onClick={() => openApp('audit', { history: `${g.kind}:${g.id}`, name: g.name })}>{t('link.history')}</Button>}
      <IconButton small plain icon={X} label={c('close')} onClick={() => forgetGone(win.id)} />
    </div>
  );
}

/** A phone cannot show this application, but it is no dead end (DSK-13-E1). */
function LargeOnly({ win, def }: { win: Win; def: AppDef }) {
  const t = useShell();
  const title = winTitle(win);
  const me = useMe();
  const [sent, setSent] = useState(false);
  const others = allowedApps().filter((a) => a.id !== def.id && a.group === def.group && a.phone !== 'none').slice(0, 5);
  const copy = useCallback(() => void copyWindowLink(win.id), [win.id]);
  const post = () => void sendToMe(win, title).then(() => { setSent(true); announce(t('large.sent')); }, notifyFault);
  return (
    <div className="h-full overflow-auto p-4">
      <h2 className="text-title font-semibold">{t('large.title')}</h2>
      <p className="my-2 text-soft">{t('large.body', { app: title, name: me.person.name })}</p>
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" icon={Send} onClick={post}>{t('large.send')}</Button>
        <Button icon={Link} onClick={copy}>{t('link.copy')}</Button>
      </div>
      {sent && <p role="status" className="mt-2">{t('large.sent')}</p>}
      {others.length > 0 && <>
        <h3 className="mt-5 mb-1 font-semibold">{t('large.here')}</h3>
        <ul>{others.map((a) => <li key={a.id}><button type="button" onClick={() => openApp(a.id)} className="flex min-h-11 w-full items-center gap-3 rounded-md px-2 text-start hover:bg-hover"><a.icon size={19} aria-hidden className="text-accent" />{appTitle(a)}</button></li>)}</ul>
      </>}
    </div>
  );
}
