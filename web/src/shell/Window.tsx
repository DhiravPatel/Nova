import { ArrowLeftToLine, ArrowRightToLine, Maximize2, Minimize2, Minus, Move, Scaling, X } from 'lucide-react';
import { Component, Suspense, use, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentType, type KeyboardEvent, type PointerEvent, type ReactNode } from 'react';
import { loadTexts } from '@/i18n';
import type { AppDef } from '@/sdk/apps.ts';
import { copyText } from '@/sdk/files.ts';
import { calm } from '@/sdk/look.ts';
import { notify } from '@/sdk/notices.ts';
import { useStore } from '@/sdk/store.ts';
import { WindowContext, type WindowHandle } from '@/sdk/window.ts';
import { cx, useCore } from '@/ui/base.ts';
import { Button, ContextMenu, Empty, IconButton, Menu, Skeleton, useLate, type MenuItem } from '@/ui';
import { area, BAR, closeWin, desk, focusWin, frontOf, minimise, place, setMode, setParams, setRect, setTitle, snap, toggleMax, unsaved, winTitle, type Mode, type Win } from './desk.ts';
import { allowedApp } from './registry.ts';
import { ServerMark } from './ServerMark.tsx';

const loadedApps = new Map<string, Promise<ComponentType>>();
class LoadError extends Error {}
function loadApp(def: AppDef): Promise<ComponentType> {
  let p = loadedApps.get(def.id);
  if (!p) {
    p = Promise.all([def.component.load(), loadTexts(def.id)]).then(([m]) => m.default, (e: unknown) => {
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

export function windowItems(w: Win, c: ReturnType<typeof useCore>, keyboard?: (how: 'move' | 'resize') => void): MenuItem[] {
  return [
    { label: w.mode === 'max' ? c('win.restore') : c('win.maximise'), icon: w.mode === 'max' ? Minimize2 : Maximize2, keys: 'alt+ArrowUp', run: () => toggleMax(w.id) },
    { label: c('win.minimise'), icon: Minus, keys: 'alt+ArrowDown', run: () => minimise(w.id) },
    { label: c('win.left'), icon: ArrowLeftToLine, keys: 'alt+ArrowLeft', run: () => snap(w.id, 'left') },
    { label: c('win.right'), icon: ArrowRightToLine, keys: 'alt+ArrowRight', run: () => snap(w.id, 'right') },
    ...(keyboard ? ['divider' as const, { label: c('win.move'), icon: Move, run: () => keyboard('move') }, { label: c('win.resize'), icon: Scaling, run: () => keyboard('resize') }] : []),
    'divider',
    { label: c('win.close'), icon: X, keys: 'alt+w', run: () => closeWin(w.id) },
  ];
}

const edges = ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw'] as const;
const edgeClass: Record<(typeof edges)[number], string> = {
  n: 'inset-x-2 -top-1 h-2 cursor-ns-resize', s: 'inset-x-2 -bottom-1 h-2 cursor-ns-resize', e: 'inset-y-2 -right-1 w-2 cursor-ew-resize', w: 'inset-y-2 -left-1 w-2 cursor-ew-resize',
  ne: '-top-1 -right-1 size-3 cursor-nesw-resize', sw: '-bottom-1 -left-1 size-3 cursor-nesw-resize', nw: '-top-1 -left-1 size-3 cursor-nwse-resize', se: '-right-1 -bottom-1 size-3.5 cursor-nwse-resize',
};
type Box = { x: number; y: number; w: number; h: number };
let slowTold = false;

export function WindowFrame({ win, z, covered, single, onPreview }: { win: Win; z: number; covered: boolean; single: boolean; onPreview: (m: Mode | null) => void }) {
  const c = useCore();
  const def = allowedApp(win.app);
  const a = useStore(area);
  const front = useStore(desk, (d) => frontOf(d)?.id === win.id);
  const [tab, setTab] = useState(!document.hidden);
  const [keyboard, setKeyboard] = useState<{ how: 'move' | 'resize'; from: Box; mode: Mode } | null>(null);
  const el = useRef<HTMLElement>(null);
  const lastFocus = useRef<HTMLElement | null>(null);
  const { id } = win;
  const box = place(win, a);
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
  const away = win.min || (single && !front);
  const wasAway = useRef(away);
  useLayoutEffect(() => {
    const e = el.current;
    if (!e || wasAway.current === away) return;
    wasAway.current = away;
    const goal = document.querySelector(`[data-dock-app="${CSS.escape(win.app)}"]`)?.getBoundingClientRect();
    if (calm() || single || !goal?.width || !e.animate) return;
    e.hidden = false;
    const r = e.getBoundingClientRect();
    const small = { transform: `translate(${goal.x + goal.width / 2 - r.x - r.width / 2}px, ${goal.y + goal.height / 2 - r.y - r.height / 2}px) scale(0.08)`, opacity: 0 };
    const big = { transform: 'none', opacity: 1 };
    const anim = e.animate(away ? [big, small] : [small, big], { duration: 180, easing: 'cubic-bezier(0.2,0.7,0.3,1)' });
    const done = () => { e.hidden = wasAway.current; };
    anim.onfinish = done;
    anim.oncancel = done;
    return () => anim.cancel();
  }, [away, single, win.app]);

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

  const minW = Math.min(def?.minWidth ?? 320, a.w);
  const minH = Math.min(def?.minHeight ?? 200, a.h);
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
    let goal: Mode | null = null;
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
        const px = m.clientX - origin.x;
        const next: Mode | null = m.clientY - origin.y < 6 ? 'max' : px < 8 ? 'left' : px > a.w - 8 ? 'right' : null;
        if (next !== goal) onPreview((goal = next));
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
      if (keep && goal) setMode(id, goal);
      else if (keep) setRect(id, now);
      show(keep && !goal ? now : box);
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
      setMode(id, keyboard.mode);
      setKeyboard(null);
    } else if (e.key === 'Enter' || e.key === 'Tab') setKeyboard(null);
    else return;
    e.preventDefault();
    if (!d) requestAnimationFrame(() => el.current?.focus());
  };

  const items = () => windowItems(win, c, single ? undefined : (how) => setTimeout(() => setKeyboard({ how, from: box, mode: win.mode }), 30));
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
            {!single && <IconButton small icon={Minus} label={c('win.minimise')} keys="alt+ArrowDown" onClick={() => minimise(id)} className="size-7!" />}
            {!single && <IconButton small icon={win.mode === 'max' ? Minimize2 : Maximize2} label={win.mode === 'max' ? c('win.restore') : c('win.maximise')} keys="alt+ArrowUp" onClick={() => toggleMax(id)} className="size-7!" />}
            <IconButton small icon={X} label={c('win.close')} keys="alt+w" onClick={() => void closeWin(id)} className={single ? 'size-9! touch:size-11!' : 'size-7!'} />
          </span>
        </header>
      </ContextMenu>
      <div className={cx('relative min-h-0 flex-1 overflow-hidden', round && 'rounded-b-lg')}>
        <WindowContext value={value}>
          <Boundary fallback={(e, again) => <Fallback error={e} again={() => { if (e instanceof LoadError) loadedApps.delete(win.app); again(); }} />}>
            {def && (single && a.w < 640 && def.phone === 'none' ? <LargeOnly title={title} /> : <Content def={def} />)}
          </Boundary>
        </WindowContext>
      </div>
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

function LargeOnly({ title }: { title: string }) {
  const c = useCore();
  const copy = useCallback(async () => {
    if (await copyText(location.href)) notify({ text: c('copy.done'), key: 'copy' });
  }, [c]);
  return (
    <div className="p-6">
      <h2 className="text-title font-semibold">{c('win.largeOnly', { app: title })}</h2>
      <p className="my-2 text-soft">{c('win.largeOnlyBody')} <span className="[overflow-wrap:anywhere]">{location.href}</span></p>
      <Button onClick={() => void copy()}>{c('win.copyLink')}</Button>
    </div>
  );
}
