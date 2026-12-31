import { useVirtualizer } from '@tanstack/react-virtual';
import { ArrowDown, ArrowUp, type LucideIcon } from 'lucide-react';
import { useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { copyText } from '@/sdk/files.ts';
import { notify } from '@/sdk/notices.ts';
import { cx, toneText, useCore, type Tone } from './base.ts';
import { Checkbox } from './forms.tsx';
import { ContextMenu, type MenuItem } from './layers.tsx';

export interface GridColumn {
  id: string;
  header: string;
  /** A second, quieter word below the name, for example the kind of the values. */
  sub?: string;
  /** Pixels. */
  width: number;
  align?: 'start' | 'end';
  sortable?: boolean;
  /** A symbol behind the name. */
  mark?: ReactNode;
}
export interface GridPlace { row: number; col: number }
export interface GridProps {
  label: string;
  columns: GridColumn[];
  rows: number;
  rowKey: (row: number) => string;
  cell: (row: number, col: number) => ReactNode;
  /** The value as text, for copying and for the reading of a cell. */
  text: (row: number, col: number) => string;
  sort?: { by: string; desc: boolean } | null;
  onSort?: (s: { by: string; desc: boolean } | null) => void;
  /** Something about a whole row: a symbol with a name in front, and a pale colour behind it. */
  mark?: (row: number) => { tone: Tone; icon: LucideIcon; label: string } | undefined;
  /** A single field that is different, or wrong. */
  cellTone?: (row: number, col: number) => Tone | undefined;
  /** Enter or a double click. */
  onOpen?: (p: GridPlace) => void;
  /** The field that is being typed in; `editor` draws it. */
  editing?: GridPlace | null;
  editor?: (p: GridPlace) => ReactNode;
  menu?: (p: GridPlace) => MenuItem[];
  /** Further keys. Return true if the key was used. */
  onKey?: (e: KeyboardEvent, p: GridPlace) => boolean | void;
  selection?: ReadonlySet<string>;
  onSelection?: (keys: Set<string>) => void;
  onActive?: (p: GridPlace) => void;
}

const GUTTER = 64;
const HEAD = 44;

/** A sheet of values with any number of rows and columns. The keyboard moves from field to field; both directions are virtual. */
export function DataGrid(p: GridProps) {
  const { label, columns, rows, rowKey } = p;
  const c = useCore();
  const id = useId();
  const box = useRef<HTMLDivElement>(null);
  const [active, setActive] = useState<GridPlace>({ row: 0, col: 0 });
  const [focused, setFocused] = useState(false);
  const picked = p.selection;
  const place = { row: Math.min(active.row, Math.max(0, rows - 1)), col: Math.min(active.col, Math.max(0, columns.length - 1)) };
  const [height, setHeight] = useState(36);
  useLayoutEffect(() => {
    const css = getComputedStyle(document.documentElement);
    const n = parseFloat(css.getPropertyValue('--row')) * parseFloat(css.fontSize || '16');
    if (n > 0) setHeight(n);
  }, []);
  const v = useVirtualizer({ count: rows, getScrollElement: () => box.current, estimateSize: () => height, overscan: 8, paddingStart: HEAD, scrollPaddingStart: HEAD });
  const h = useVirtualizer({ count: columns.length, horizontal: true, getScrollElement: () => box.current, estimateSize: (i) => columns[i]!.width, overscan: 3, paddingStart: GUTTER, scrollPaddingStart: GUTTER });
  const widths = columns.map((x) => x.width).join(' ');
  useLayoutEffect(() => { v.measure(); h.measure(); }, [v, h, height, widths]);
  // Back at the keyboard after a field was closed.
  const was = useRef(false);
  const now = !!p.editing;
  useEffect(() => {
    if (was.current && !now && (document.activeElement === document.body || box.current?.contains(document.activeElement))) box.current?.focus();
    was.current = now;
  }, [now]);
  const go = (row: number, col: number) => {
    if (!rows || !columns.length) return;
    const to = { row: Math.min(rows - 1, Math.max(0, row)), col: Math.min(columns.length - 1, Math.max(0, col)) };
    setActive(to);
    v.scrollToIndex(to.row);
    h.scrollToIndex(to.col);
    p.onActive?.(to);
  };
  const toggle = (row: number) => {
    const next = new Set(picked);
    const k = rowKey(row);
    if (!next.delete(k)) next.add(k);
    p.onSelection?.(next);
  };
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.target !== box.current || !rows) return;
    const mod = e.ctrlKey || e.metaKey;
    if (p.onKey?.(e, place)) return e.preventDefault();
    if (e.altKey) return;
    const page = Math.max(1, Math.floor((box.current?.clientHeight ?? 300) / height) - 2);
    const { row, col } = place;
    const to = {
      ArrowDown: [mod ? rows - 1 : row + 1, col], ArrowUp: [mod ? 0 : row - 1, col], ArrowRight: [row, col + 1], ArrowLeft: [row, col - 1],
      PageDown: [row + page, col], PageUp: [row - page, col], Home: [mod ? 0 : row, 0], End: [mod ? rows - 1 : row, columns.length - 1],
    }[e.key];
    if (to) go(to[0]!, to[1]!);
    else if (e.key === 'Enter') p.onOpen?.(place);
    else if (e.key === ' ' && p.onSelection) toggle(row);
    else if (mod && e.key.toLowerCase() === 'c' && !getSelection()?.toString()) void copyText(p.text(row, col)).then((ok) => notify(ok ? { text: c('copy.done'), key: 'copy' } : { tone: 'danger', text: c('copy.failed'), key: 'copy' }));
    else if (e.key === 'F10' && e.shiftKey && p.menu) {
      const b = document.getElementById(`${id}-${row}-${col}`)?.getBoundingClientRect();
      if (b) document.getElementById(`${id}-${row}-${col}`)!.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: b.left + 16, clientY: b.bottom - 4 }));
    } else return;
    e.preventDefault();
  };
  const at = (el: EventTarget): GridPlace | null => {
    const f = (el as HTMLElement).closest<HTMLElement>('[data-cell]')?.dataset['cell']?.split(' ').map(Number);
    return f ? { row: f[0]!, col: f[1]! } : null;
  };
  const ctx = useRef<GridPlace>(place);
  const cols = h.getVirtualItems();
  const lines = v.getVirtualItems();
  const width = h.getTotalSize();
  const grid = (
    <div ref={box} role="grid" aria-label={label} aria-rowcount={rows + 1} aria-colcount={columns.length + 1} aria-multiselectable={p.onSelection ? true : undefined} tabIndex={0} data-inset-focus=""
      aria-activedescendant={focused && rows > 0 && !p.editing && lines.some((l) => l.index === place.row) && cols.some((x) => x.index === place.col) ? `${id}-${place.row}-${place.col}` : undefined}
      onKeyDown={onKeyDown} onFocus={(e) => e.target === e.currentTarget && setFocused(true)} onBlur={(e) => e.target === e.currentTarget && setFocused(false)}
      onClick={(e) => { const f = at(e.target); if (f && !(e.target as HTMLElement).closest('button, a, input, textarea')) { setActive(f); p.onActive?.(f); } }}
      onDoubleClick={(e) => { const f = at(e.target); if (f && !(e.target as HTMLElement).closest('button, a, input, textarea')) p.onOpen?.(f); }}
      onContextMenuCapture={(e) => { const f = at(e.target); if (!f || !p.menu) return e.stopPropagation(); setActive(f); ctx.current = f; }}
      className="relative h-full min-h-0 overflow-auto">
      <div role="presentation" style={{ height: v.getTotalSize(), width }} className="relative min-w-full">
        <div role="row" aria-rowindex={1} className="sticky top-0 z-3 border-b border-line bg-panel" style={{ height: HEAD, width }}>
          <span role="columnheader" aria-colindex={1} className="sticky left-0 z-1 flex h-full items-center justify-center border-r border-line bg-panel" style={{ width: GUTTER }}>
            <span className="sr-only">{c('grid.mark')}</span>
            {p.onSelection && rows > 0 && <Checkbox bare label={c('table.all')} checked={!picked?.size ? false : picked.size >= rows ? true : 'mixed'} onChange={() => p.onSelection!(picked?.size ? new Set() : new Set(Array.from({ length: rows }, (_, i) => rowKey(i))))} />}
          </span>
          {cols.map((x) => {
            const col = columns[x.index]!;
            const dir = p.sort?.by === col.id ? (p.sort.desc ? 'descending' : 'ascending') : undefined;
            const name = <span className="min-w-0"><span className="flex min-w-0 items-center gap-1"><span className="truncate">{col.header}</span>{dir && (dir === 'ascending' ? <ArrowUp size={13} aria-hidden className="shrink-0" /> : <ArrowDown size={13} aria-hidden className="shrink-0" />)}{col.mark}</span>{col.sub && <span className="block truncate text-start font-normal text-soft">{col.sub}</span>}</span>;
            return (
              <span key={col.id} role="columnheader" aria-colindex={x.index + 2} aria-sort={p.onSort && col.sortable !== false ? (dir ?? 'none') : undefined} className="absolute top-0 flex h-full items-center border-r border-line/60 text-small" style={{ left: x.start, width: x.size }}>
                {p.onSort && col.sortable !== false
                  ? <button type="button" data-inset-focus="" onClick={() => p.onSort!(!dir ? { by: col.id, desc: false } : dir === 'ascending' ? { by: col.id, desc: true } : null)} className={cx('flex h-full w-full min-w-0 items-center rounded-sm px-2 font-semibold hover:bg-hover', col.align === 'end' && 'justify-end')}>{name}</button>
                  : <span className="min-w-0 px-2 font-semibold">{name}</span>}
              </span>
            );
          })}
        </div>
        {lines.map((l) => {
          const key = rowKey(l.index);
          const m = p.mark?.(l.index);
          const Icon = m?.icon;
          const on = picked?.has(key);
          return (
            <div key={key} role="row" aria-rowindex={l.index + 2} aria-selected={p.onSelection ? !!on : undefined} className="group absolute left-0 border-b border-line/60" style={{ top: l.start, height: l.size, width }}>
              {(on || m) && <span aria-hidden className={cx('absolute inset-0', on ? 'bg-tint' : 'bg-current/10', m && !on && toneText[m.tone])} />}
              <span role="rowheader" aria-colindex={1} className="sticky left-0 z-2 flex h-full items-center justify-center gap-1.5 border-r border-line bg-panel text-small text-soft" style={{ width: GUTTER }}>
                {p.onSelection && <Checkbox bare checked={!!on} onChange={() => toggle(l.index)} label={c('grid.select', { row: l.index + 1 })} />}
                {m && Icon ? <span className={cx('inline-flex', toneText[m.tone])}><Icon size={15} role="img" aria-label={m.label} /></span> : <span className={cx('tabular-nums', p.onSelection && l.index > 998 && 'sr-only')}>{l.index + 1}</span>}
              </span>
              {cols.map((x) => {
                const here = place.row === l.index && place.col === x.index;
                const typing = p.editing?.row === l.index && p.editing.col === x.index;
                const tone = p.cellTone?.(l.index, x.index);
                return (
                  <div key={x.index} id={`${id}-${l.index}-${x.index}`} role="gridcell" aria-colindex={x.index + 2} aria-invalid={tone === 'danger' || undefined} data-cell={`${l.index} ${x.index}`} style={{ left: x.start, width: x.size }}
                    className={cx('absolute top-0 flex h-full items-center border-r border-line/40', typing ? 'z-1 overflow-visible' : 'overflow-hidden px-2', columns[x.index]!.align === 'end' && !typing && 'justify-end tabular-nums', tone && !typing && cx('border-b-2 border-b-current', toneText[tone]), here && focused && !typing && 'outline-2 -outline-offset-2 outline-accent')}>
                    {typing ? p.editor?.(p.editing!) : <span className="min-w-0 truncate text-ink">{p.cell(l.index, x.index)}</span>}
                  </div>
                );
              })}
            </div>
          );
        })}
      </div>
    </div>
  );
  return p.menu ? <ContextMenu items={() => p.menu!(ctx.current)}>{grid}</ContextMenu> : grid;
}
