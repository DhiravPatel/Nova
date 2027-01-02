import { useLayoutEffect, useRef, useState, type DragEvent, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { Split } from '@/ui';
import type { Engine } from './engine.ts';
import * as L from './layout.ts';

/** The place where the engine draws. It keeps its own element, so moving it loses nothing. */
export function Host({ engine, n = 0, hidden }: { engine: Engine | null; n?: number; hidden: boolean }) {
  const el = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (engine && el.current) engine.mount(el.current, n);
  }, [engine, n]);
  return <div ref={el} hidden={hidden} className="absolute inset-0" />;
}

/** Two parts whose first size is a share of the room. */
export function Panels({ vertical, share, size, onSize, label, narrowBelow = 0, detail, start, end }: { vertical: boolean; share?: number; size?: number; onSize?: (n: number) => void; label: string; narrowBelow?: number; detail?: boolean; start: ReactNode; end: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const [first, setFirst] = useState<number | null>(size ?? null);
  useLayoutEffect(() => {
    if (first === null && box.current) setFirst(Math.round(vertical ? box.current.clientHeight * (share ?? 0.65) : box.current.clientWidth * (share ?? 0.6)));
  }, [first, vertical, share]);
  return <div ref={box} className="h-full">{first !== null && <Split key={String(vertical)} vertical={vertical} label={label} size={first} min={90} narrowBelow={narrowBelow} detail={detail} onSize={onSize} start={start} end={end} />}</div>;
}

/** One to four parts beside or below each other (EDT-09). */
export function Row({ items, vertical }: { items: ReactNode[]; vertical: boolean }) {
  const t = useT('edt');
  if (items.length < 2) return items[0];
  return <Panels key={items.length} vertical={vertical} share={1 / items.length} label={t('panes.border')} start={items[0]} end={<Row items={items.slice(1)} vertical={vertical} />} />;
}

const KIND = 'application/x-nova-editor-tab';
interface Carried { win: string; pane: number; path: string }
const parse = (s: string): Carried | null => {
  try {
    const x = JSON.parse(s) as Partial<Carried> | null;
    return typeof x?.win === 'string' && typeof x.pane === 'number' && typeof x.path === 'string' ? { win: x.win, pane: x.pane, path: x.path } : null;
  } catch {
    return null;
  }
};
/** Tabs can be carried to another part, or to an edge of the text for a new one. The menu of a tab does the same. */
export function useCarry(win: string, change: (fn: (l: L.Layout) => L.Layout) => void, open: (path: string) => void) {
  const [edge, setEdge] = useState<{ pane: number; where: 'here' | 'right' | 'below' } | null>(null);
  const put = (data: string, to: number, where: 'here' | 'right' | 'below', before?: string) => {
    const c = parse(data);
    if (!c) return;
    if (c.win !== win) return open(c.path);
    change((l) => {
      if (where === 'here') return L.move(l, c.path, c.pane, to, before);
      const next = L.split(l, c.path, where === 'below', to);
      if (next === l || (l.panes[c.pane]?.tabs.length ?? 0) < 2) return next;
      return L.close(next, c.path, c.pane > to ? c.pane + 1 : c.pane);
    });
  };
  const side = (e: DragEvent): 'here' | 'right' | 'below' => {
    const b = e.currentTarget.getBoundingClientRect();
    return e.clientX > b.left + b.width * 0.75 ? 'right' : e.clientY > b.top + b.height * 0.75 ? 'below' : 'here';
  };
  return {
    edge,
    tabs: (pane: number) => ({ kind: KIND, data: (path: string) => JSON.stringify({ win, pane, path } satisfies Carried), onDrop: (data: string, before?: string) => put(data, pane, 'here', before) }),
    text: (pane: number) => ({
      onDragOver: (e: DragEvent) => {
        if (!e.dataTransfer.types.includes(KIND)) return;
        e.preventDefault();
        e.stopPropagation();
        const where = side(e);
        if (edge?.pane !== pane || edge.where !== where) setEdge({ pane, where });
      },
      onDragLeave: (e: DragEvent) => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setEdge(null); },
      onDrop: (e: DragEvent) => {
        const d = e.dataTransfer.getData(KIND);
        if (!d) return;
        e.preventDefault();
        e.stopPropagation();
        setEdge(null);
        put(d, pane, side(e));
      },
    }),
  };
}
