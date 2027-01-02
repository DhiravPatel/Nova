import { X } from 'lucide-react';
import { useEffect, useMemo, useRef, type KeyboardEvent, type PointerEvent } from 'react';
import { announce } from '@/sdk/announce.ts';
import { useLook } from '@/sdk/look.ts';
import { useStore } from '@/sdk/store.ts';
import { cx, useCore } from '@/ui/base.ts';
import { IconButton } from '@/ui';
import { arrange, edgesOf, freeCell, moveEdge, type Edge } from './arrange.ts';
import { area, desk, hereOf, place, setCell, setCells, tilesOf, winTitle, type Win } from './desk.ts';
import { assist } from './panels.ts';
import { allowedApp } from './registry.ts';
import { useShell } from './texts.ts';

/** Handles on the edges that windows share. Moving one changes the windows on both sides. */
export function SharedEdges() {
  const d = useStore(desk);
  const tiles = useMemo(() => tilesOf(d), [d]);
  return <>{edgesOf(tiles).map((e) => <Handle key={e.key} edge={e} z={d.stack.length + 1} />)}</>;
}

function Handle({ edge: e, z }: { edge: Edge; z: number }) {
  const t = useShell();
  const a = useStore(area);
  const { gap } = useLook();
  const me = useRef<HTMLDivElement>(null);
  const wide = e.axis === 'x';
  const room = wide ? a.w : a.h;
  const names = (ids: string[]) => ids.map((id) => desk.get().windows.find((w) => w.id === id)).filter((w): w is Win => !!w).map(winTitle).join(', ');

  const down = (p: PointerEvent) => {
    if (p.button !== 0) return;
    p.preventDefault();
    const grip = p.currentTarget as HTMLElement;
    const box = grip.parentElement!.getBoundingClientRect();
    const tiles = tilesOf(desk.get());
    let cells = new Map<string, Win['cell'] & object>();
    let frame = 0;
    const move = (m: globalThis.PointerEvent) => {
      cells = moveEdge(tiles, e, wide ? (m.clientX - box.x) / a.w : (m.clientY - box.y) / a.h, a);
      cancelAnimationFrame(frame);
      // The elements follow at once; the state follows at the end, so that no application draws in between.
      frame = requestAnimationFrame(() => {
        const boxes = arrange(tiles.map((x) => ({ ...x, cell: cells.get(x.id) ?? x.cell })), a, gap);
        for (const [id, b] of boxes) {
          const s = document.querySelector<HTMLElement>(`[data-window="${CSS.escape(id)}"]`)?.style;
          if (s) Object.assign(s, { transform: `translate(${b.x}px, ${b.y}px)`, width: `${b.w}px`, height: `${b.h}px` });
        }
      });
    };
    grip.setPointerCapture(p.pointerId);
    const end = () => {
      cancelAnimationFrame(frame);
      grip.removeEventListener('pointermove', move);
      grip.removeEventListener('pointerup', end);
      grip.removeEventListener('pointercancel', end);
      if (cells.size) setCells(cells);
    };
    grip.addEventListener('pointermove', move);
    grip.addEventListener('pointerup', end);
    grip.addEventListener('pointercancel', end);
  };
  const key = (k: KeyboardEvent) => {
    const by = { ArrowLeft: -1, ArrowUp: -1, ArrowRight: 1, ArrowDown: 1 }[k.key];
    if (!by || (wide ? k.key === 'ArrowUp' || k.key === 'ArrowDown' : k.key === 'ArrowLeft' || k.key === 'ArrowRight')) return;
    k.preventDefault();
    k.stopPropagation();
    setCells(moveEdge(tilesOf(desk.get()), e, e.at + (by * (k.shiftKey ? 8 : 32)) / room, a));
    // The handle is drawn anew at its new place and keeps the keyboard.
    requestAnimationFrame(() => [...document.querySelectorAll<HTMLElement>('[data-shared-edge]')].filter((x) => x.dataset['sharedEdge'] === e.axis)
      .sort((x, y) => near(x, e.at) - near(y, e.at))[0]?.focus());
  };
  const near = (x: HTMLElement, at: number) => Math.abs(Number(x.dataset['at']) - at);
  // The windows decide where the edge really lies: a smallest size may have moved it.
  const real = (() => {
    const l = arrange(tilesOf(desk.get()), a, 0);
    const b = l.get(e.after[0]!);
    return b ? (wide ? b.x : b.y) : e.at * room;
  })();
  return (
    <div ref={me} role="separator" tabIndex={0} data-shared-edge={e.axis} data-at={e.at} aria-orientation={wide ? 'vertical' : 'horizontal'}
      aria-label={t('arrange.edge', { before: names(e.before), after: names(e.after) })} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round((real / room) * 100)}
      onPointerDown={down} onKeyDown={key}
      className={cx('group absolute flex touch-none items-center justify-center outline-none', wide ? 'w-3 cursor-ew-resize touch:w-6 -translate-x-1/2' : 'h-3 cursor-ns-resize touch:h-6 -translate-y-1/2')}
      style={{ zIndex: z, ...(wide ? { left: real, top: `${e.from * 100}%`, height: `${(e.to - e.from) * 100}%` } : { top: real, left: `${e.from * 100}%`, width: `${(e.to - e.from) * 100}%` }) }}>
      <span aria-hidden className={cx('rounded-full group-hover:bg-accent group-focus-visible:bg-accent group-active:bg-accent', wide ? 'h-full w-1' : 'h-1 w-full')} />
    </div>
  );
}

/** Offers the other windows for the space that is left. It never takes the keyboard away from the window that was just placed. */
export function Assist() {
  const c = useCore();
  const t = useShell();
  const open = useStore(assist);
  const d = useStore(desk);
  const a = useStore(area);
  const { gap } = useLook();
  const box = useRef<HTMLDivElement>(null);
  const tiles = useMemo(() => tilesOf(d), [d]);
  const cell = open && tiles.length ? freeCell(tiles.map((x) => x.cell)) : null;
  const others = d.stack.toReversed().flatMap((id) => hereOf(d).filter((w) => w.id === id && w.mode === 'free' && allowedApp(w.app)));
  const show = !!cell && others.length > 0;
  useEffect(() => {
    if (open && !show) assist.set(false);
  }, [open, show]);
  useEffect(() => {
    if (!show) return;
    announce(t('arrange.assistSays', { count: others.length }));
    const away = (e: Event) => {
      if (e instanceof globalThis.KeyboardEvent ? e.key === 'Escape' : !box.current?.contains(e.target as Node)) assist.set(false);
    };
    addEventListener('pointerdown', away, true);
    addEventListener('keydown', away, true);
    return () => {
      removeEventListener('pointerdown', away, true);
      removeEventListener('keydown', away, true);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- said once when it opens
  }, [show]);
  if (!show) return null;
  const at = place({ mode: 'cell', cell } as Win, a, gap);
  return (
    <div ref={box} role="group" aria-label={t('arrange.assist')} className="appear absolute flex flex-col overflow-auto rounded-md border border-line bg-panel p-3" style={{ left: at.x, top: at.y, width: at.w, height: at.h, zIndex: d.stack.length + 2 }}>
      <div className="mb-2 flex items-center justify-between"><p className="font-semibold">{t('arrange.assist')}</p><IconButton small plain icon={X} label={c('close')} onClick={() => assist.set(false)} /></div>
      <ul className="grid grid-cols-[repeat(auto-fill,minmax(10rem,1fr))] gap-2">
        {others.map((w) => {
          const Icon = allowedApp(w.app)!.icon;
          return (
            <li key={w.id}>
              <button type="button" onClick={() => { setCell(w.id, cell); desk.set((x) => ({ ...x, stack: [...x.stack.filter((s) => s !== w.id), w.id] })); }} className="flex min-h-14 w-full items-center gap-2 rounded-md border border-line bg-raised p-2 text-start hover:bg-hover">
                <Icon size={20} aria-hidden className="text-accent" /><span className="line-clamp-2 min-w-0 [overflow-wrap:anywhere]">{winTitle(w)}</span>
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
