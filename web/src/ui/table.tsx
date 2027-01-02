import { useVirtualizer } from '@tanstack/react-virtual';
import { ArrowDown, ArrowUp, Copy, Download, Ellipsis } from 'lucide-react';
import { useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type DragEvent, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react';
import { copyText, saveText } from '@/sdk/files.ts';
import { openedMore, useHowMuch } from '@/sdk/help.ts';
import { notify } from '@/sdk/notices.ts';
import { useWindow } from '@/sdk/window.ts';
import { cx, useCore } from './base.ts';
import { Button, IconButton } from './button.tsx';
import { Checkbox } from './forms.tsx';
import { useSize } from './frame.tsx';
import { ContextMenu, Menu, type MenuItem } from './layers.tsx';

export interface Column<R> {
  id: string;
  header: string;
  /** For sorting, copying and saving, and the text if there is no `cell`. */
  value: (row: R) => string | number | null | undefined;
  cell?: (row: R) => ReactNode;
  /** Pixels at normal text size. Columns without a width share the rest; the first one gets the most. */
  width?: number;
  align?: 'start' | 'end';
  sortable?: boolean;
  /** Paths, addresses and identities. */
  mono?: boolean;
  /** Left out when the table is narrower than this. */
  hideBelow?: number;
  /** Shown in the calm view too, because it can hold a warning or a cost (HLP-07). */
  always?: boolean;
}
export interface Sort {
  by: string;
  desc: boolean;
}

export interface TableProps<R> {
  label: string;
  rows: R[];
  rowKey: (row: R) => string;
  /** First: what identifies. Second: the state. */
  columns: Column<R>[];
  /** Enter, double click, or a click if rows cannot be selected. */
  onOpen?: (row: R) => void;
  /** Actions for one row or for the selection; also behind a right click. */
  menu?: (rows: R[]) => MenuItem[];
  selectable?: boolean;
  /** Leave both out if nobody else needs the selection. */
  selection?: string[];
  onSelection?: (keys: string[]) => void;
  /** Leave both out if the table may keep it. Put it into the window's parameters to make it part of the address. */
  sort?: Sort | null;
  onSort?: (s: Sort | null) => void;
  /** The rows arrive in the right order; the table only shows the arrow. */
  sortedByServer?: boolean;
  /** "1,204 services" */
  summary?: ReactNode;
  /** Called near the end, for lists that load while scrolling. */
  onEnd?: () => void;
  /** Name of the saved file; false hides copying and saving. */
  fileName?: string | false;
  /** Further keys for the active row. Return true if the key was used. */
  onKey?: (e: KeyboardEvent, row: R | undefined, selected: R[]) => boolean | void;
  /** What the list is about. New rows are not marked when it changes, for example the folder. */
  scope?: string;
  /** Makes rows draggable. Put the data into the event; `rows` is the selection if the row belongs to it. */
  onDrag?: (e: DragEvent, rows: R[]) => void;
}

const compare = (a: unknown, b: unknown) =>
  a === b ? 0 : a === null || a === undefined ? 1 : b === null || b === undefined ? -1 : typeof a === 'number' && typeof b === 'number' ? a - b : words.compare(String(a), String(b));
const words = new Intl.Collator('en', { numeric: true, sensitivity: 'base' });
const NARROW = 480;
/** From here on, a column is one of those that the calm view leaves out. */
const RARE = 640;
/** Columns that tell of something wrong, of an end or of a price are never left out, whoever forgets to mark them. */
const warns = /state|status|sever|problem|risk|fail|warn|cost|price|certificate|backup|protect|support|until|ends|expir|why|reason|limit|door|alone|interrupt/i;
const rare = <R,>(x: Column<R>, i: number): boolean => i > 1 && (x.hideBelow ?? 0) >= RARE && !x.always && !warns.test(x.id);

/** A list with columns for any number of rows. Narrow windows show it as a list. */
export function Table<R>(props: TableProps<R>) {
  const { label, rows, rowKey, columns, onOpen, menu, selectable, summary, onEnd, fileName, onKey, scope = '' } = props;
  const c = useCore();
  const id = useId();
  const box = useRef<HTMLDivElement>(null);
  const { width } = useSize(box);
  const narrow = width > 0 && width < NARROW;
  const [ownSort, setOwnSort] = useState<Sort | null>(null);
  const asked = props.sort === undefined ? ownSort : props.sort;
  // Often a new object on every drawing, for example from the window's parameters.
  const sort = useMemo(() => asked, [asked?.by, asked?.desc]); // eslint-disable-line react-hooks/exhaustive-deps
  const [ownSel, setOwnSel] = useState<string[]>([]);
  const sel = props.selection ?? ownSel;
  const [activeKey, setActiveKey] = useState<string | null>(null);
  const [pointed, setPointed] = useState(false);
  const anchor = useRef<string | null>(null);
  const [focused, setFocused] = useState(false);
  /** Rows of the menu that was opened last. */
  const ctx = useRef<R[]>([]);

  // While somebody points at the rows, changed values do not move them.
  const former = useRef<{ keys: string[]; sort: Sort | null; scope: string }>({ keys: [], sort: null, scope });
  const list = useMemo(() => {
    let out = rows;
    const col = sort && !props.sortedByServer ? columns.find((x) => x.id === sort.by) : undefined;
    if (col) {
      const s = sort!.desc ? -1 : 1;
      out = rows.map((r) => [col.value(r), r] as const).sort((a, b) => s * compare(a[0], b[0])).map((x) => x[1]);
    }
    const f = former.current;
    if (pointed && f.sort === sort && f.scope === scope && f.keys.length) {
      const at = new Map(f.keys.map((k, i) => [k, i]));
      out = out.map((r, i) => [at.get(rowKey(r)) ?? f.keys.length + i, r] as const).sort((a, b) => a[0] - b[0]).map((x) => x[1]);
    }
    return out;
    // eslint-disable-next-line react-hooks/exhaustive-deps -- functions are new on every drawing
  }, [rows, sort, pointed, scope, props.sortedByServer]);
  const keys = useMemo(() => list.map(rowKey), [list]); // eslint-disable-line react-hooks/exhaustive-deps
  const index = useMemo(() => new Map(keys.map((k, i) => [k, i])), [keys]);

  // New rows are marked for two seconds, unless the whole list is new.
  const [fresh, setFresh] = useState<ReadonlySet<string>>(new Set());
  useEffect(() => {
    const f = former.current;
    const old = new Set(f.keys);
    const added = f.scope === scope && old.size ? keys.filter((k) => !old.has(k)) : [];
    former.current = { keys, sort, scope };
    if (!added.length || added.length > Math.max(3, keys.length * 0.2)) return;
    setFresh(new Set(added));
    const t = setTimeout(() => setFresh(new Set()), 2000);
    return () => clearTimeout(t);
  }, [keys, sort, scope]);

  const { app } = useWindow();
  const isCalm = useHowMuch() === 'calm';
  const [all, setAll] = useState(false);
  const offered = isCalm && !all ? columns.filter((x, i) => !rare(x, i)) : columns;
  const fits = (x: Column<R>, i: number) => i === 0 || !x.hideBelow || width === 0 || width >= x.hideBelow;
  const shown = offered.filter(fits);
  // Only what would really appear is promised. A narrow list has room for everything.
  const left = isCalm ? columns.filter((x, i) => rare(x, i) && (narrow || fits(x, i))).length : 0;
  const template = [
    selectable && '2.25rem',
    ...shown.map((x, i) => (x.width ? `minmax(0, ${x.width / 16}rem)` : `minmax(${i ? 6 : 9}rem, ${i ? 1 : 2}fr)`)),
    menu && '2.5rem',
  ].filter(Boolean).join(' ');

  const guess = useRowHeight();
  const v = useVirtualizer({
    count: list.length,
    getScrollElement: () => box.current,
    estimateSize: () => (narrow ? 64 : guess),
    overscan: 12,
    getItemKey: (i) => keys[i]!,
  });
  useLayoutEffect(() => v.measure(), [v, narrow, guess]);
  const items = v.getVirtualItems();
  const last = items.at(-1)?.index ?? 0;
  const near = useRef(-1);
  useEffect(() => {
    if (onEnd && list.length && last >= list.length - 10 && near.current !== list.length) {
      near.current = list.length;
      onEnd();
    }
  }, [last, list.length, onEnd]);

  const selected = useMemo(() => new Set(sel), [sel]);
  const chosen = () => list.filter((r) => selected.has(rowKey(r)));
  const select = (next: string[]) => (props.onSelection ? props.onSelection(next) : setOwnSel(next));
  const active = activeKey === null ? -1 : (index.get(activeKey) ?? -1);
  const range = (to: string) => {
    const a = index.get(anchor.current ?? to) ?? 0;
    const b = index.get(to) ?? 0;
    select(keys.slice(Math.min(a, b), Math.max(a, b) + 1));
  };
  const toggle = (k: string) => {
    anchor.current = k;
    select(selected.has(k) ? sel.filter((x) => x !== k) : [...sel, k]);
  };
  const go = (i: number, e: { shiftKey: boolean; ctrlKey: boolean; metaKey: boolean }) => {
    if (!list.length) return;
    const to = Math.min(list.length - 1, Math.max(0, i));
    const k = keys[to]!;
    setActiveKey(k);
    v.scrollToIndex(to);
    if (!selectable) return;
    if (e.shiftKey) range(k);
    else if (!e.ctrlKey && !e.metaKey) {
      anchor.current = k;
      select([k]);
    }
  };
  const setSort = (s: Sort | null) => (props.onSort ? props.onSort(s) : setOwnSort(s));
  const sortBy = (col: Column<R>) => setSort(sort?.by !== col.id ? { by: col.id, desc: false } : sort.desc ? null : { by: col.id, desc: true });

  const text = (r: R, sep: string) => columns.map((x) => {
    const s = String(x.value(r) ?? '');
    // A formula in a saved table must not run in a spreadsheet.
    const safe = sep === ',' && /^[=+\-@\t\r]/.test(s) && Number.isNaN(Number(s)) ? `'${s}` : s;
    return sep === ',' ? (/[",\n\r]/.test(safe) ? `"${safe.replaceAll('"', '""')}"` : safe) : safe.replace(/[\t\n\r]+/g, ' ');
  }).join(sep);
  const table = (sep: string, r: R[]) => [columns.map((x) => x.header).join(sep), ...r.map((x) => text(x, sep))].join('\n');
  const copy = async (r: R[]) => {
    const ok = await copyText(table('\t', r));
    notify(ok ? { text: c('table.copied', { count: r.length }), key: 'copy' } : { tone: 'danger', text: c('copy.failed'), key: 'copy' });
  };

  const openMenuAt = () => {
    const el = document.getElementById(`${id}-${active}`);
    if (!el) return;
    const b = el.getBoundingClientRect();
    el.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: b.left + 48, clientY: b.bottom - 4 }));
  };
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.target !== box.current) return;
    const row = list[active];
    if (onKey?.(e, row, chosen())) return e.preventDefault();
    const mod = e.ctrlKey || e.metaKey;
    if (e.altKey && e.key !== 'Enter') return;
    const page = Math.max(1, Math.floor((box.current?.clientHeight ?? 300) / guess) - 2);
    const step = { ArrowDown: active + 1, ArrowUp: active < 0 ? list.length - 1 : active - 1, PageDown: active + page, PageUp: active - page, Home: 0, End: list.length - 1 }[e.key];
    if (step !== undefined) go(step, e);
    else if (e.key === 'Enter' && e.altKey) openMenuAt();
    else if (e.key === 'F10' && e.shiftKey) openMenuAt();
    else if (e.key === 'Enter' && row && onOpen) onOpen(row);
    else if (e.key === ' ' && row && selectable) toggle(keys[active]!);
    else if (mod && e.key.toLowerCase() === 'a' && selectable) select(keys);
    else if (mod && e.key.toLowerCase() === 'c' && fileName !== false && !getSelection()?.toString() && (sel.length || row)) void copy(sel.length ? chosen() : [row!]);
    else if (e.key === 'Escape' && sel.length) {
      select([]);
      e.stopPropagation();
    } else return;
    e.preventDefault();
  };
  const onRowClick = (e: MouseEvent, r: R, k: string) => {
    if ((e.target as HTMLElement).closest('button, a, input, label')) return;
    setActiveKey(k);
    const touch = (e.nativeEvent as PointerEvent).pointerType === 'touch';
    if (!selectable || (touch && !sel.length)) return onOpen?.(r);
    if (touch || e.ctrlKey || e.metaKey) return toggle(k);
    if (e.shiftKey) return range(k);
    anchor.current = k;
    select([k]);
  };

  const row = (i: number, start: number) => {
    const r = list[i]!;
    const k = keys[i]!;
    const on = selected.has(k);
    const cell = (x: Column<R>) => (x.cell ? x.cell(r) : <span title={typeof x.value(r) === 'string' ? String(x.value(r)) : undefined}>{x.value(r) ?? '–'}</span>);
    const base = {
      id: `${id}-${i}`, 'data-key': k, 'data-index': i, role: 'row', 'aria-rowindex': i + 2, 'aria-selected': selectable ? on : undefined,
      onClick: (e: MouseEvent) => onRowClick(e, r, k),
      draggable: props.onDrag ? true : undefined, onDragStart: props.onDrag && ((e: DragEvent) => props.onDrag!(e, on ? chosen() : [r])),
      onDoubleClick: (e: MouseEvent) => selectable && !(e.target as HTMLElement).closest('button, a, input') && onOpen?.(r),
    };
    const look = cx('absolute inset-x-0 top-0 border-b border-line/60 select-none', on ? 'bg-tint' : 'hover:bg-hover', fresh.has(k) && 'fresh-row', focused && i === active && 'outline-2 -outline-offset-2 outline-accent');
    const check = selectable && <span role="gridcell" className="flex items-center justify-center"><Checkbox bare checked={on} onChange={() => { setActiveKey(k); toggle(k); }} label={c('table.select', { name: String(columns[0]!.value(r) ?? '') })} /></span>;
    const more = menu && (
      <span role="gridcell" className="flex items-center justify-center">
        <Menu align="end" trigger={<IconButton small plain icon={Ellipsis} label={c('table.actions', { name: String(columns[0]!.value(r) ?? '') })} />} items={() => menu(on && sel.length > 1 ? chosen() : [r])} />
      </span>
    );
    if (narrow) {
      const [first, state, ...others] = offered;
      return (
        <div key={k} {...base} ref={v.measureElement} className={cx(look, 'grid items-center gap-x-1 px-2 py-2')} style={{ transform: `translateY(${start}px)`, gridTemplateColumns: [selectable && '2.25rem', 'minmax(0,1fr)', menu && '2.5rem'].filter(Boolean).join(' ') }}>
          {check}
          <div role="presentation" className="min-w-0 px-1">
            <div role="gridcell" className={cx('truncate font-semibold', first!.mono && 'font-mono')}>{cell(first!)}</div>
            <div role="presentation" className="flex min-w-0 flex-wrap gap-x-3 text-small text-soft">
              {state && <span role="gridcell" className="min-w-0 truncate">{cell(state)}</span>}
              {others.map((x) => <span key={x.id} role="gridcell" aria-label={undefined} className={cx('min-w-0 truncate', x.mono && 'font-mono')}><span className="sr-only">{x.header}: </span>{cell(x)}</span>)}
            </div>
          </div>
          {more}
        </div>
      );
    }
    return (
      <div key={k} {...base} className={cx(look, 'grid h-(--row) items-stretch')} style={{ transform: `translateY(${start}px)`, gridTemplateColumns: template }}>
        {check}
        {shown.map((x, n) => (
          <span key={x.id} role="gridcell" className={cx('flex min-w-0 items-center px-2', x.align === 'end' && 'justify-end tabular-nums', x.mono && 'font-mono', n > 0 && !x.cell && 'text-soft')}>
            <span className="min-w-0 truncate">{cell(x)}</span>
          </span>
        ))}
        {more}
      </div>
    );
  };

  const selItems = sel.length && menu ? menu(chosen()).filter((x): x is Exclude<MenuItem, 'divider'> => x !== 'divider') : [];
  const grid = (
    <div
      ref={box} role="grid" aria-label={label} aria-rowcount={list.length + 1} aria-colcount={shown.length + (selectable ? 1 : 0) + (menu ? 1 : 0)} aria-multiselectable={selectable || undefined}
      aria-activedescendant={focused && active >= 0 && items.some((x) => x.index === active) ? `${id}-${active}` : undefined}
      tabIndex={0} data-inset-focus="" onKeyDown={onKeyDown}
      onFocus={(e) => { if (e.target !== e.currentTarget) return; setFocused(true); if (active < 0 && keys[0]) setActiveKey(keys[0]); }}
      onBlur={(e) => e.target === e.currentTarget && setFocused(false)}
      onPointerEnter={() => setPointed(true)} onPointerLeave={() => setPointed(false)}
      onContextMenuCapture={(e) => {
        const k = (e.target as HTMLElement).closest<HTMLElement>('[data-key]')?.dataset['key'] ?? (e.target === box.current ? activeKey : null);
        if (!k || !menu) return e.stopPropagation();
        setActiveKey(k);
        ctx.current = selected.has(k) ? chosen() : list.filter((r) => rowKey(r) === k);
        if (selectable && !selected.has(k)) select([k]);
      }}
      className="relative min-h-0 flex-1 overflow-auto"
    >
      <div role="rowgroup" className={cx('sticky top-0 z-2 border-b border-line bg-panel', narrow && 'sr-only')}>
        <div role="row" aria-rowindex={1} className="grid h-8" style={{ gridTemplateColumns: narrow ? undefined : template }}>
          {selectable && <span role="columnheader" aria-label={c('table.all')} className="flex items-center justify-center"><Checkbox bare label={c('table.all')} checked={sel.length === 0 ? false : sel.length >= list.length ? true : 'mixed'} onChange={() => select(sel.length ? [] : keys)} /></span>}
          {shown.map((x) => {
            const dir = sort?.by === x.id ? (sort.desc ? 'descending' : 'ascending') : undefined;
            return (
              <span key={x.id} role="columnheader" aria-sort={x.sortable === false ? undefined : (dir ?? 'none')} className={cx('flex min-w-0 items-center', x.align === 'end' && 'justify-end')}>
                {x.sortable === false ? <span className="truncate px-2 text-small text-soft">{x.header}</span> : (
                  <button type="button" data-inset-focus="" onClick={() => sortBy(x)} className={cx('flex h-full min-w-0 items-center gap-1 rounded-sm px-2 text-small hover:text-ink', dir ? 'font-semibold text-ink' : 'text-soft')}>
                    <span className="truncate">{x.header}</span>{dir && (dir === 'ascending' ? <ArrowUp size={13} aria-hidden /> : <ArrowDown size={13} aria-hidden />)}
                  </button>
                )}
              </span>
            );
          })}
          {menu && <span role="columnheader"><span className="sr-only">{c('table.actionsColumn')}</span></span>}
        </div>
      </div>
      <div role="rowgroup" className="relative" style={{ height: v.getTotalSize() }}>{items.map((x) => row(x.index, x.start))}</div>
    </div>
  );
  return (
    <div className="flex h-full min-h-0 flex-col">
      {menu ? <ContextMenu items={() => menu(ctx.current)}>{grid}</ContextMenu> : grid}
      <div className="flex min-h-9 shrink-0 items-center gap-2 border-t border-line px-3 text-small text-soft">
        {selectable && sel.length > 0 ? (
          <>
            <span role="status" className="text-ink">{c('table.selected', { count: sel.length })}</span>
            {!narrow && selItems.slice(0, 3).map((x) => <Button key={x.label} small variant="quiet" icon={x.icon} disabledReason={x.disabledReason} onClick={() => void x.run?.()} className={x.danger ? 'text-danger' : ''}>{x.label}</Button>)}
            {menu && selItems.length > (narrow ? 0 : 3) && <Menu trigger={<Button small variant="quiet" icon={Ellipsis}>{c('more')}</Button>} items={() => menu(chosen())} />}
            <Button small variant="quiet" className="ml-auto" onClick={() => select([])}>{c('table.clear')}</Button>
          </>
        ) : (
          <><span className="min-w-0 flex-1 truncate">{summary ?? c('table.count', { count: list.length })}</span>
            {left > 0 && <Button small variant="quiet" onClick={() => { if (!all) openedMore(app, label); setAll(!all); }}>{all ? c('help.view.lessColumns') : c('help.view.moreColumns', { count: left })}</Button>}
            {fileName !== false && list.length > 0 && (
              <Menu align="end" trigger={<IconButton small plain icon={Ellipsis} label={c('table.menu')} />} items={[
                { label: c('table.copy'), icon: Copy, run: () => copy(list) },
                { label: c('table.save'), icon: Download, run: () => saveText(`${fileName ?? label}.csv`, table(',', list), 'text/csv') },
              ]} />
            )}</>
        )}
      </div>
    </div>
  );
}

/** The height of a row in pixels at the present density and text size. */
function useRowHeight(): number {
  const [h, setH] = useState(36);
  useLayoutEffect(() => {
    const read = () => {
      const s = getComputedStyle(document.documentElement);
      const n = parseFloat(s.getPropertyValue('--row')) * parseFloat(s.fontSize || '16');
      setH(n > 0 ? n : 36);
    };
    read();
    const o = new MutationObserver(read);
    o.observe(document.documentElement, { attributes: true, attributeFilter: ['data-density', 'style'] });
    return () => o.disconnect();
  }, []);
  return h;
}

/** A short list without columns, for up to a few hundred entries. */
export function List<R>({ items, label, itemKey, render, onOpen }: { items: R[]; label: string; itemKey: (r: R) => string; render: (r: R) => ReactNode; onOpen?: (r: R) => void }) {
  return (
    <ul aria-label={label} className="divide-y divide-line">
      {items.map((r) => (
        <li key={itemKey(r)}>{onOpen ? <button type="button" data-inset-focus="" onClick={() => onOpen(r)} className="block min-h-(--row) w-full px-(--pad) py-2 text-start hover:bg-hover">{render(r)}</button> : <div className="min-h-(--row) px-(--pad) py-2">{render(r)}</div>}</li>
      ))}
    </ul>
  );
}

/** A few values side by side, for comparing them. The first cell names its row. Everything that is long or can be sorted belongs into Table. */
export function PlainTable({ label, head, rows }: { label: string; head: string[]; rows: { key: string; cells: ReactNode[] }[] }) {
  return (
    <div role="region" aria-label={label} tabIndex={0} className="overflow-x-auto">
      <table aria-label={label} className="w-full text-start">
        <thead><tr className="text-small text-soft">{head.map((h) => <th key={h} scope="col" className="pr-4 text-start font-normal">{h}</th>)}</tr></thead>
        <tbody>{rows.map((r) => <tr key={r.key} className="border-t border-line/60">{r.cells.map((x, i) => (i ? <td key={i} className="pr-4">{x}</td> : <th key={i} scope="row" className="pr-4 text-start font-normal">{x}</th>))}</tr>)}</tbody>
      </table>
    </div>
  );
}
