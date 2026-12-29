import { useVirtualizer } from '@tanstack/react-virtual';
import { useEffect, useId, useMemo, useRef, useState, type DragEvent, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react';
import { cx } from './base.ts';
import { useSize } from './frame.tsx';
import { ContextMenu, type MenuItem } from './layers.tsx';

/** Things side by side for any number of items: pictures, icons, or one narrow list with `width` 0. Arrow keys move, Space selects. */
export function Tiles<R>({ label, items, itemKey, name, render, width, height, selection, onSelection, onOpen, menu, onEnd, onKey, onDrag }: {
  label: string; items: R[]; itemKey: (r: R) => string;
  /** For jumping by letters. */
  name: (r: R) => string;
  render: (r: R, selected: boolean) => ReactNode;
  /** Smallest width of a tile in pixels; 0 makes one column. */
  width: number; height: number;
  selection: string[]; onSelection: (keys: string[]) => void;
  onOpen: (r: R) => void; menu?: (rows: R[]) => MenuItem[]; onEnd?: () => void;
  onKey?: (e: KeyboardEvent, item: R | undefined, selected: R[]) => boolean | void;
  onDrag?: (e: DragEvent, rows: R[]) => void;
}) {
  const id = useId();
  const box = useRef<HTMLDivElement>(null);
  const size = useSize(box);
  const cols = width ? Math.max(1, Math.floor((size.width || width) / width)) : 1;
  const lines = Math.ceil(items.length / cols);
  const v = useVirtualizer({ count: lines, getScrollElement: () => box.current, estimateSize: () => height, overscan: 4 });
  const keys = useMemo(() => items.map(itemKey), [items]); // eslint-disable-line react-hooks/exhaustive-deps -- functions are new on every drawing
  const sel = useMemo(() => new Set(selection), [selection]);
  const [activeKey, setActive] = useState<string | null>(null);
  const [focused, setFocused] = useState(false);
  const anchor = useRef<string | null>(null);
  const ctx = useRef<R[]>([]);
  const active = activeKey === null ? -1 : keys.indexOf(activeKey);
  const chosen = () => items.filter((r) => sel.has(itemKey(r)));
  const seen = v.getVirtualItems().at(-1)?.index ?? 0;
  const near = useRef(-1);
  useEffect(() => {
    if (onEnd && items.length && seen >= lines - 3 && near.current !== items.length) {
      near.current = items.length;
      onEnd();
    }
  }, [seen, lines, items.length, onEnd]);

  const pick = (k: string, e: { shiftKey: boolean; ctrlKey: boolean; metaKey: boolean }) => {
    setActive(k);
    if (e.shiftKey) {
      const a = keys.indexOf(anchor.current ?? k), b = keys.indexOf(k);
      return onSelection(keys.slice(Math.min(a, b), Math.max(a, b) + 1));
    }
    anchor.current = k;
    onSelection(e.ctrlKey || e.metaKey ? (sel.has(k) ? selection.filter((x) => x !== k) : [...selection, k]) : [k]);
  };
  const go = (i: number, e: KeyboardEvent) => {
    const to = Math.min(items.length - 1, Math.max(0, i));
    if (!keys[to]) return;
    v.scrollToIndex(Math.floor(to / cols));
    pick(keys[to], { shiftKey: e.shiftKey, ctrlKey: false, metaKey: false });
  };
  const openMenu = () => {
    const el = document.getElementById(`${id}-${active}`);
    const b = el?.getBoundingClientRect();
    if (b) el!.dispatchEvent(new globalThis.MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: b.left + 24, clientY: b.top + 24 }));
  };
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.target !== box.current) return;
    if (onKey?.(e, items[active], chosen())) return e.preventDefault();
    const mod = e.ctrlKey || e.metaKey;
    if (e.altKey && e.key !== 'Enter') return;
    const side = cols > 1 ? { ArrowRight: active + 1, ArrowLeft: active - 1 } : {};
    const to = ({ ArrowDown: active < 0 ? 0 : active + cols, ArrowUp: active - cols, Home: 0, End: items.length - 1, ...side } as Record<string, number>)[e.key];
    if (to !== undefined) go(to, e);
    else if ((e.key === 'Enter' && e.altKey) || (e.key === 'F10' && e.shiftKey)) openMenu();
    else if (e.key === 'Enter' && items[active]) onOpen(items[active]);
    else if (e.key === ' ' && activeKey) pick(activeKey, { shiftKey: false, ctrlKey: true, metaKey: false });
    else if (mod && e.key.toLowerCase() === 'a') onSelection(keys);
    else if (e.key === 'Escape' && selection.length) {
      onSelection([]);
      e.stopPropagation();
    } else if (!mod && e.key.length === 1 && /\S/.test(e.key)) {
      const n = items.findIndex((_, i) => name(items[(active + 1 + i) % items.length]!).toLowerCase().startsWith(e.key.toLowerCase()));
      if (n < 0) return;
      go((active + 1 + n) % items.length, e);
    } else return;
    e.preventDefault();
  };
  const click = (e: MouseEvent, r: R, k: string) => {
    if ((e.nativeEvent as PointerEvent).pointerType === 'touch' && !selection.length) return onOpen(r);
    pick(k, e);
  };
  const list = (
    <div ref={box} role="listbox" aria-label={label} aria-multiselectable tabIndex={0} data-inset-focus="" onKeyDown={onKeyDown}
      aria-activedescendant={focused && active >= 0 ? `${id}-${active}` : undefined}
      onFocus={(e) => { if (e.target !== e.currentTarget) return; setFocused(true); if (active < 0 && keys[0]) setActive(keys[0]); }} onBlur={() => setFocused(false)}
      onContextMenuCapture={(e) => {
        const k = (e.target as HTMLElement).closest<HTMLElement>('[data-key]')?.dataset['key'] ?? (e.target === box.current ? activeKey : null);
        if (!k || !menu) return e.stopPropagation();
        ctx.current = sel.has(k) ? chosen() : items.filter((r) => itemKey(r) === k);
        if (!sel.has(k)) pick(k, { shiftKey: false, ctrlKey: false, metaKey: false });
      }}
      className="h-full overflow-auto">
      <div role="presentation" className="relative" style={{ height: v.getTotalSize() }}>
        {v.getVirtualItems().map((l) => (
          <div key={l.key} role="presentation" className="absolute inset-x-0 top-0 grid" style={{ height, transform: `translateY(${l.start}px)`, gridTemplateColumns: `repeat(${cols}, minmax(0, 1fr))` }}>
            {items.slice(l.index * cols, (l.index + 1) * cols).map((r, n) => {
              const i = l.index * cols + n;
              const k = keys[i]!;
              return (
                <div key={k} id={`${id}-${i}`} data-key={k} role="option" aria-selected={sel.has(k)} aria-posinset={i + 1} aria-setsize={items.length} draggable={onDrag ? true : undefined}
                  onDragStart={onDrag && ((e) => onDrag(e, sel.has(k) ? chosen() : [r]))} onClick={(e) => click(e, r, k)} onDoubleClick={() => onOpen(r)}
                  className={cx('min-w-0 rounded-sm select-none', sel.has(k) ? 'bg-tint' : 'hover:bg-hover', focused && i === active && 'outline-2 -outline-offset-2 outline-accent')}>
                  {render(r, sel.has(k))}
                </div>
              );
            })}
          </div>
        ))}
      </div>
    </div>
  );
  return menu ? <ContextMenu items={() => menu(ctx.current)}>{list}</ContextMenu> : list;
}
