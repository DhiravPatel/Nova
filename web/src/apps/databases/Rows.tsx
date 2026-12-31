import { ArrowRight, ChevronLeft, ChevronRight, CirclePlus, Eye, ListChecks, Minus, PanelRight, Pencil, Plus, Trash2, Undo2, X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { can, format, invalidate, isCancelled, notify, notifyFault, useAction, useConnection, useWish, wish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, DataGrid, Empty, IconButton, Notice, Page, Popover, Select, State, Switch, TextInput, Toolbar, useLate, View, type GridColumn, type GridPlace, type MenuItem } from '@/ui';
import { canEdit, idOf, inverse, keyOf, setCell, setNew, toggleDelete, wrongValue } from './edits.ts';
import { EditStructure } from './Edit.tsx';
import { Filters } from './Filters.tsx';
import { Review } from './Review.tsx';
import { RowPanel } from './RowPanel.tsx';
import type { Cell, Change, Column, Connection, Filter, Problem, Relation, Rows, Table, Values } from './types.ts';
import { CellView, full, isBinary, isCut, myZone, textOf, useParams, useSoon, type Params, type Zone } from './work.tsx';

type Place = { after?: Cell[]; back?: boolean; offset?: number };
const sizes = ['50', '100', '200', '500', '1000'];

export function RowsView({ c, d, phone, onPlace, onImport, onStructure }: { c: Connection; d: Table; phone: boolean; onPlace: (p: Params, o?: { replace?: boolean }) => void; onImport: () => void; onStructure: () => void }) {
  const t = useT('dbs');
  const { p, set } = useParams();
  const conn = useConnection();
  const filters = useMemo(() => p.filters ?? [], [p.filters]);
  const sort = p.sort;
  const zone: Zone = p.zone ?? 'mine';
  const [perPage, setPerPage] = useState('100');
  const [place, setPlace] = useState<Place>({});
  const [shown, setShown] = useState(false);
  const [count, setCount] = useState<{ for: string; n: number }>();
  const [stopped, setStopped] = useState(false);
  const [indexFor, setIndexFor] = useState<string>();
  const [rebuilt, setRebuilt] = useState(false);
  const base = { connection: c.id, schema: d.schema, name: d.name };
  const asked = JSON.stringify([filters, sort, perPage]);
  const before = useRef(asked);
  if (before.current !== asked) { before.current = asked; if (Object.keys(place).length) setPlace({}); }
  const input = { ...base, mark: d.mark, filters, sort: sort ? [sort] : [], rows: Number(perPage), ...place, ...(shown && { uncover: true }) };
  const state = useWish<Rows>('databases.rows', input, { on: ['database.rows-changed', 'database.imported'], keep: true });
  const slow = useLate(1200, !!sort && (state.loading || state.refreshing) && !stopped);

  // The table has another structure than the one that is drawn: the view is built anew.
  const broken = state.fault?.code === 'DBS-05-E2' || (!!state.data && state.data.mark !== d.mark);
  useEffect(() => {
    if (!broken) return;
    setRebuilt(true);
    onStructure();
  }, [broken, onStructure]);
  // Ten minutes after "Show" the values are covered again.
  useEffect(() => {
    if (shown && state.fault?.code === 'DBS-COVERED') setShown(false);
  }, [state.fault, shown]);

  // ---- Changes that are not written yet ----
  const writable = c.level !== 'read' && !c.stage && can('databases.write');
  const mayEdit = writable && canEdit(d) && (d.canUpdate || d.canInsert || d.canDelete);
  const [changes, setChanges] = useState<Change[]>([]);
  const [restoredAt, setRestored] = useState<string>();
  const [loaded, setLoaded] = useState<'no' | 'yes' | 'failed'>('no');
  const [round, setRound] = useState(0);
  // Typing begins after the draft has arrived, otherwise it would replace it.
  const editable = mayEdit && loaded === 'yes';
  const [problems, setProblems] = useState<Problem[]>([]);
  const [review, setReview] = useState(false);
  const [atOnce, setAtOnce] = useState(false);
  const [unsaved, setUnsaved] = useState(false);
  const touched = useRef(false);
  const where = `${c.id} ${full(d)}`;
  useEffect(() => {
    if (!mayEdit) return;
    let gone = false;
    void wish<{ changes: Change[]; at?: string }>('databases.draft', { connection: c.id, schema: d.schema, name: d.name }, { reading: true }).then((r) => {
      if (gone || touched.current) return;
      setChanges(r.changes);
      if (r.changes.length) setRestored(r.at);
      setLoaded('yes');
    }).catch(() => !gone && setLoaded('failed'));
    return () => { gone = true; };
  }, [mayEdit, where, round]); // eslint-disable-line react-hooks/exhaustive-deps -- `where` stands for the table
  const store = useSoon((l: Change[]) => void wish('databases.draft.set', { ...base, changes: l }).then(() => setUnsaved(false), () => setUnsaved(true)), 700);
  // What could not be kept because the connection was lost is kept as soon as it is back.
  const latest = useRef(changes);
  latest.current = changes;
  useEffect(() => {
    if (unsaved && conn.phase === 'live') store(latest.current);
  }, [unsaved, conn.phase, store]);
  const edit = useCallback((next: (l: Change[]) => Change[]) => {
    touched.current = true;
    const l = next(latest.current);
    latest.current = l;
    setChanges(l);
    setProblems([]);
    store(l);
  }, [store]);
  const single = useAction<{ changes: Change[] } & Record<string, unknown>, { changed: number; copy?: string }>('databases.changes.write', {
    invalidate: 'databases.rows', done: () => t('write.oneDone'),
    undo: (_, i) => { const back = inverse(i.changes, d.columns); return back && { action: 'databases.changes.write', input: { ...base, mark: d.mark, changes: back, copy: false } }; },
  });

  // ---- What is drawn ----
  const data = state.data;
  const news = changes.map((x, i) => ({ x, i })).filter((n) => n.x.kind === 'insert');
  const columns = data?.columns ?? [];
  const byName = useMemo(() => new Map(d.columns.map((x) => [x.name, x])), [d.columns]);
  const rowOf = (i: number): Values => Object.fromEntries(columns.map((x, n) => [x.name, data!.rows[i]![n] ?? null]));
  const byKey = useMemo(() => new Map(changes.filter((x) => x.kind !== 'insert').map((x) => [`${idOf(x.key)}`, x])), [changes]);
  const total = news.length + (data?.rows.length ?? 0);
  /** New rows stand first. */
  const at = (r: number) => {
    if (r < news.length) return { isNew: true as const, index: news[r]!.i, change: news[r]!.x, row: news[r]!.x.new ?? {}, key: undefined };
    const row = rowOf(r - news.length);
    const key = canEdit(d) ? keyOf(d, row) : undefined;
    const change = key && byKey.get(idOf(key));
    return { isNew: false as const, index: change ? changes.indexOf(change) : -1, change, row, key };
  };
  const valueAt = (r: number, col: string): Cell | undefined => { const x = at(r); return x.isNew ? x.row[col] : x.change?.kind === 'update' && x.change.new?.[col] !== undefined ? x.change.new[col] : x.row[col]; };
  const covered = new Set(data?.covered ?? []);
  const fixed = (col: Column | undefined, r: number) => !col || !!col.computed || covered.has(col.name) || (r < news.length ? !d.canInsert : !d.canUpdate || at(r).change?.kind === 'delete');
  const put = (r: number, col: string, value: Cell | undefined) => {
    const x = at(r);
    if (x.isNew) return edit((l) => setNew(l, x.index, col, value));
    if (value === undefined || !x.key) return;
    if (atOnce && c.label !== 'production') {
      const one = setCell([], x.key, col, x.row[col] ?? null, value);
      if (one.length) void single.run({ ...base, mark: d.mark, changes: one, copy: false });
      return;
    }
    edit((l) => setCell(l, x.key!, col, x.row[col] ?? null, value));
  };

  const [editing, setEditing] = useState<GridPlace | null>(null);
  const [panel, setPanel] = useState<GridPlace | null>(null);
  const [picked, setPicked] = useState<ReadonlySet<string>>(new Set());
  useEffect(() => { setPicked(new Set()); setEditing(null); }, [asked, place]);
  const keyAt = (r: number) => { const x = at(r); return x.isNew ? `new ${x.index}` : x.key ? idOf(x.key) : `row ${r}`; };
  const open = (g: GridPlace) => {
    const col = byName.get(columns[g.col]?.name ?? '');
    const v = valueAt(g.row, col?.name ?? '');
    if (!editable || fixed(col, g.row) || !col || col.class === 'json' || isBinary(v) || isCut(v) || textOf(v).includes('\n') || textOf(v).length > 200) setPanel(g);
    else setEditing(g);
  };
  const remove = (rows: number[]) => {
    const l = rows.map(at);
    edit((old) => {
      const drop = new Set(l.filter((x) => x.isNew).map((x) => x.index));
      let next = old.filter((_, i) => !drop.has(i));
      for (const x of l) if (!x.isNew && x.key) next = toggleDelete(next, x.key, x.row);
      return next;
    });
    setPicked(new Set());
  };
  const revert = (r: number) => { const x = at(r); if (x.index >= 0) edit((l) => l.filter((_, i) => i !== x.index)); };
  const follow = (rel: Relation, back: boolean, row: Values) => {
    const to = back ? rel.table : rel.target;
    const theirs = back ? rel.columns : rel.targetColumns;
    const mine = back ? rel.targetColumns : rel.columns;
    onPlace({ schema: to.schema || undefined, table: to.name, filters: theirs.map((column, i): Filter => ({ column, op: 'is', value: row[mine[i]!] ?? null })) });
  };
  const chosen = () => Array.from({ length: total }, (_, i) => i).filter((i) => picked.has(keyAt(i)));

  const grid: GridColumn[] = columns.map((x) => {
    const col = byName.get(x.name);
    return { id: x.name, header: display(x.name), sub: x.type, width: x.class === 'number' ? 120 : x.class === 'bool' ? 90 : x.class === 'time' ? (zone === 'stored' ? 210 : 330) : Math.min(320, Math.max(140, x.name.length * 9 + 40)), align: x.class === 'number' ? 'end' : 'start', sortable: x.class !== 'json' && x.class !== 'binary', mark: col?.key ? <span title={t('column.key')} className="text-small text-accent">{t('column.keyShort')}</span> : undefined };
  });
  const cell = (r: number, n: number) => {
    const x = columns[n]!;
    const row = at(r);
    const v = valueAt(r, x.name);
    if (row.isNew && v === undefined) { const col = byName.get(x.name); return <span className="text-soft">{col?.counting || col?.hasDefault || col?.computed ? t('value.byDatabase') : t('value.none')}</span>; }
    const rel = v !== null && !covered.has(x.name) ? d.from.find((f) => f.columns[0] === x.name && f.columns.length === 1) : undefined;
    return (
      <span className="flex min-w-0 items-center gap-1">
        <span className={row.change?.kind === 'delete' ? 'min-w-0 truncate line-through' : 'min-w-0 truncate'}><CellView value={v} cls={x.class} zone={zone} covered={covered.has(x.name)} /></span>
        {rel && !row.isNew && <IconButton small plain icon={ArrowRight} tabIndex={-1} label={t('row.goTo', { table: full(rel.target) })} onClick={() => follow(rel, false, row.row)} />}
      </span>
    );
  };
  const menu = (g: GridPlace): MenuItem[] => {
    const x = at(g.row);
    const col = columns[g.col];
    if (!col) return [];
    const v = valueAt(g.row, col.name);
    return [
      { label: t('row.look'), icon: PanelRight, run: () => setPanel(g) },
      ...(editable && !fixed(byName.get(col.name), g.row) ? [{ label: t('row.edit'), icon: Pencil, keys: 'Enter', run: () => open(g) }, ...(byName.get(col.name)?.nullable ? [{ label: t('value.setNone'), run: () => put(g.row, col.name, null) }] : []), ...(col.class === 'text' ? [{ label: t('value.setEmpty'), run: () => put(g.row, col.name, '') }] : [])] : []),
      ...(!x.isNew && !covered.has(col.name) ? [{ label: t('filter.same'), run: () => set({ filters: [...filters, v === null || v === undefined ? { column: col.name, op: 'empty', value: null } : { column: col.name, op: 'is', value: v }] }) }] : []),
      ...(!x.isNew ? d.from.filter((f) => f.columns.includes(col.name)).map((f) => ({ label: t('row.goTo', { table: full(f.target) }), icon: ArrowRight, run: () => follow(f, false, x.row) })) : []),
      ...(!x.isNew ? d.to.map((f) => ({ label: t('row.referring', { table: full(f.table), column: f.columns.join(', ') }), icon: ArrowRight, run: () => follow(f, true, x.row) })) : []),
      ...(editable && (d.canDelete || x.isNew) ? ['divider' as const, { label: t(x.change?.kind === 'delete' ? 'row.undelete' : 'row.delete'), icon: Trash2, danger: true, keys: 'Delete', run: () => remove([g.row]) }] : []),
      ...(x.change && x.change.kind !== 'delete' ? [{ label: t('row.revert'), icon: Undo2, run: () => revert(g.row) }] : []),
    ];
  };
  const mark = (r: number) => {
    const k = at(r).change?.kind;
    return k === 'insert' ? { tone: 'success' as const, icon: CirclePlus, label: t('row.new') } : k === 'delete' ? { tone: 'danger' as const, icon: Minus, label: t('row.deleted') } : k === 'update' ? { tone: 'warning' as const, icon: Pencil, label: t('row.changed') } : undefined;
  };
  const problemAt = (r: number, col: string) => problems.find((x) => x.row === at(r).index && x.column === col);
  const addRow = () => { edit((l) => [{ kind: 'insert', new: {} }, ...l]); if (phone) setPanel({ row: 0, col: 0 }); };

  const countAll = async () => {
    try {
      const r = await wish<{ count: number }>('databases.count', { ...base, filters }, { reading: true, timeoutMs: 120_000 });
      setCount({ for: JSON.stringify(filters), n: r.count });
    } catch (e) { if (!isCancelled(e)) notifyFault(e); }
  };
  const uncover = useAction<Record<string, unknown>>('databases.uncover', { onDone: () => setShown(true), done: () => t('cover.done') });
  const exact = count?.for === JSON.stringify(filters) ? count.n : undefined;
  const next = data?.next ?? (data && !d.unique.length && data.rows.length >= Number(perPage) ? [] : undefined);
  const offset = place.offset ?? 0;
  const hasNext = !!next;
  const hasPrev = d.unique.length ? !!data?.prev : offset > 0;
  const turn = (forward: boolean) => setPlace(d.unique.length ? (forward ? { after: data!.next } : { after: data!.prev, back: true }) : { offset: Math.max(0, offset + (forward ? 1 : -1) * Number(perPage)) });
  const why = !writable ? undefined : !d.unique.length ? t('row.noKey') : !canEdit(d) ? t('row.noTable') : !mayEdit ? t('row.noRight') : undefined;
  const stop = () => { setStopped(true); set({ sort: undefined }); };
  useEffect(() => setStopped(false), [asked]);

  const footer = (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
      <span className="min-w-0">
        {!data ? '' : exact !== undefined ? t('count.exact', { count: exact }) : data.estimate < 0 ? t('count.shown', { count: data.rows.length }) : <>{t('count.estimate', { count: data.estimate })} <Button small variant="quiet" onClick={countAll}>{t('count.verb')}</Button></>}
      </span>
      <span className="ml-auto flex items-center gap-2">
        <Select small label={t('page.size')} value={perPage} onChange={setPerPage} options={sizes.map((value) => ({ value, label: t('page.rows', { count: Number(value) }) }))} />
        <Button small icon={ChevronLeft} disabledReason={hasPrev ? undefined : t('page.first')} onClick={() => turn(false)}>{t('page.back')}</Button>
        <Button small icon={ChevronRight} disabledReason={hasNext ? undefined : t('page.last')} onClick={() => turn(true)}>{t('page.next')}</Button>
      </span>
    </div>
  );
  const strips = (
    <div className="flex flex-col gap-2 px-3 pb-2 empty:hidden">
      {rebuilt && <Notice title={t('table.newStructure')} onClose={() => setRebuilt(false)}>{t('table.newStructureBody')}</Notice>}
      {slow && <Notice tone="warning" title={t('sort.slow')} action={{ label: t('sort.stop'), icon: X, run: stop }} />}
      {data?.noIndex && sort && !slow && <Notice tone="warning" title={t('sort.slow')} action={can('databases.structure') && c.level !== 'read' && !c.stage ? { label: t('sort.index', { column: sort.column }), run: () => setIndexFor(sort.column) } : undefined} onClose={() => set({ sort: undefined })} />}
      {why && <Notice title={t('row.locked')}>{why}</Notice>}
      {mayEdit && loaded === 'failed' && <Notice tone="warning" title={t('draft.failed')} action={{ label: t('draft.retry'), run: () => { setLoaded('no'); setRound(round + 1); } }} />}
      {restoredAt && changes.length > 0 && <Notice title={t('draft.restored', { count: changes.length, when: format.ago(restoredAt) })} onClose={() => setRestored(undefined)} />}
      {unsaved && <Notice tone="warning">{t('draft.notKept')}</Notice>}
      {covered.size > 0 && (
        <div className="flex flex-wrap items-center gap-2 text-small text-soft"><span>{t('cover.hidden', { columns: format.list([...covered].map(display)) })}</span>
          <Button small icon={Eye} busy={uncover.busy} disabledReason={can('databases.export') ? undefined : t('may.export')} onClick={() => uncover.run({ ...base, columns: [...covered] })}>{t('cover.show')}</Button></div>
      )}
      {shown && <div className="flex flex-wrap items-center gap-2 text-small text-soft"><span>{t('cover.shown')}</span><Button small onClick={() => setShown(false)}>{t('cover.hide')}</Button></div>}
    </div>
  );
  const bar = (
    <Toolbar label={t('table.rows')}>
      <Filters columns={d.columns} value={filters} onChange={(f) => set({ filters: f.length ? f : undefined })} />
      {columns.some((x) => x.class === 'time') && (
        <Popover label={t('zone.title')} trigger={<Button small>{t('zone.button', { zone: t(`zone.${zone}`, { name: myZone() }) })}</Button>}>
          <Select<Zone> label={t('zone.title')} value={zone} onChange={(z) => set({ zone: z === 'mine' ? undefined : z }, { replace: true })} options={(['mine', 'utc', 'stored'] as const).map((value) => ({ value, label: t(`zone.${value}`, { name: myZone() }) }))} />
          <p className="mt-2 text-small text-soft">{t('zone.hint')}</p>
        </Popover>
      )}
      <Toolbar.Space />
      {editable && c.label !== 'production' && !phone && <Switch label={t('write.atOnce')} checked={atOnce} onChange={setAtOnce} />}
      {editable && d.canInsert && <Button small icon={Plus} onClick={addRow}>{t('row.add')}</Button>}
      {picked.size > 0 && editable && d.canDelete && <Button small icon={Trash2} onClick={() => remove(chosen())}>{t('row.deleteMany', { count: picked.size })}</Button>}
      {changes.length > 0 && <Button small variant="primary" icon={ListChecks} onClick={() => setReview(true)}>{t('review.open', { count: changes.length })}</Button>}
    </Toolbar>
  );
  const values = panel && total > 0 ? { ...panel, row: Math.min(panel.row, total - 1) } : null;
  const detail = values && (
    <RowPanel c={c} d={d} row={at(values.row).row} change={at(values.row).change} rowKey={at(values.row).key} column={columns[values.col]?.name} columns={columns.map((x) => x.name)} zone={zone} covered={covered} uncovered={shown} phone={phone}
      fixed={(name) => !editable || fixed(byName.get(name), values.row)} problem={(name) => problemAt(values.row, name)?.message}
      onPut={(name, v) => put(values.row, name, v)} onFollow={(r, back) => follow(r, back, at(values.row).row)} onClose={() => setPanel(null)}
      onDelete={editable && (d.canDelete || at(values.row).isNew) ? () => remove([values.row]) : undefined}
      at={values.row} total={total} onMove={(by) => setPanel({ ...values, row: Math.min(total - 1, Math.max(0, values.row + by)) })} />
  );
  return (
    <>
      <Page toolbar={bar} footer={footer}>
        <div className="flex h-full min-h-0 flex-col">
          <div className="pt-2 empty:hidden">{strips}</div>
          <div className="min-h-0 flex-1">
            <View state={broken ? { ...state, data: undefined, fault: null, loading: true } : state} isEmpty={() => total === 0}
              empty={filters.length ? undefined : { title: t('table.empty'), body: d.canInsert && editable ? t('table.emptyBody') : undefined, ...(editable && d.canInsert && { action: { label: t('row.add'), icon: Plus, run: addRow }, more: { label: t('import.open'), run: onImport } }) }}>
              {() => (total === 0 ? <Empty title={t('table.noMatch')} action={{ label: t('filter.clear'), run: () => set({ filters: undefined }) }} />
                : phone ? (detail || <RowList count={total} text={(r) => columns.slice(0, 4).map((x, n) => <span key={x.name} className="block truncate"><span className="text-small text-soft">{display(x.name)}: </span>{cell(r, n)}</span>)} mark={mark} onOpen={(row) => setPanel({ row, col: 0 })} />)
                  : (
                    <div className="flex h-full min-h-0">
                      <div className="min-w-0 flex-1">
                        <DataGrid label={t('table.rowsOf', { table: full(d) })} columns={grid} rows={total} rowKey={keyAt} cell={cell} text={(r, n) => textOf(valueAt(r, columns[n]!.name))}
                          sort={sort ? { by: sort.column, desc: sort.down } : null} onSort={(s) => set({ sort: s ? { column: s.by, down: s.desc } : undefined })}
                          mark={mark} cellTone={(r, n) => { const name = columns[n]!.name; const x = at(r); return problemAt(r, name) ? 'danger' : x.change?.kind === 'update' && x.change.new?.[name] !== undefined ? 'warning' : undefined; }}
                          onOpen={open} editing={editing} menu={menu} onActive={(g) => panel && setPanel(g)}
                          editor={(g) => <CellEditor key={`${g.row} ${g.col}`} col={byName.get(columns[g.col]!.name)!} value={valueAt(g.row, columns[g.col]!.name)} onDone={(v, move) => {
                            if (v !== undefined) put(g.row, columns[g.col]!.name, v);
                            setEditing(null);
                            if (move && columns[g.col + move] && !fixed(byName.get(columns[g.col + move]!.name), g.row)) setEditing({ row: g.row, col: g.col + move });
                          }} />}
                          onKey={(e, g) => {
                            if (!editable) return false;
                            if (e.key === 'Delete' || e.key === 'Backspace') { remove(picked.size ? chosen() : [g.row]); return true; }
                            if (e.key === 'F2') { open(g); return true; }
                            return false;
                          }}
                          selection={editable && d.canDelete ? picked : undefined} onSelection={editable && d.canDelete ? setPicked : undefined} />
                      </div>
                      {detail && <div className="w-88 max-w-[60%] shrink-0 overflow-y-auto border-l border-line">{detail}</div>}
                    </div>
                  ))}
            </View>
          </div>
        </div>
      </Page>
      {review && <Review c={c} d={d} changes={changes} onChanges={(l) => edit(() => l)} onProblems={setProblems} onClose={() => setReview(false)}
        onWritten={(n, copy) => {
          const back = copy ? null : inverse(changes, d.columns);
          edit(() => []);
          setReview(false);
          setRestored(undefined);
          invalidate('databases.rows');
          const undo = copy ? () => wish('databases.copies.back', { connection: c.id, copy }) : back ? () => wish('databases.changes.write', { ...base, mark: d.mark, changes: back, copy: false }) : undefined;
          notify({ tone: 'success', text: t('write.done', { count: n, table: full(d) }), ...(copy && { body: t('write.copy') }), undo: undo && (async () => { await undo(); invalidate('databases.rows'); notify({ text: t('write.undone') }); }) });
        }} />}
      {indexFor && <EditStructure c={c} schema={d.schema} d={d} first="add-index" column={indexFor} onClose={() => setIndexFor(undefined)} />}
    </>
  );
}

function RowList({ count, text, mark, onOpen }: { count: number; text: (r: number) => ReactNode; mark: (r: number) => { tone: 'success' | 'danger' | 'warning'; label: string } | undefined; onOpen: (r: number) => void }) {
  const t = useT('dbs');
  const [most, setMost] = useState(30);
  return (
    <ul aria-label={t('table.rows')} className="divide-y divide-line">
      {Array.from({ length: Math.min(count, most) }, (_, r) => {
        const m = mark(r);
        return <li key={r} className="flex items-center gap-2 px-(--pad) py-2"><div className="min-w-0 flex-1">{m && <State tone={m.tone}>{m.label}</State>}{text(r)}</div><Button small onClick={() => onOpen(r)}>{t('row.open', { row: r + 1 })}</Button></li>;
      })}
      {count > most && <li className="p-3"><Button onClick={() => setMost(most + 50)}>{t('row.more')}</Button></li>}
    </ul>
  );
}

/** Typing into a field. Enter takes the value, Escape leaves the old one, Tab goes to the next field. */
function CellEditor({ col, value, onDone }: { col: Column; value: Cell | undefined; onDone: (v: Cell | undefined, move?: 1 | -1) => void }) {
  const t = useT('dbs');
  const [text, setText] = useState(textOf(value));
  const [touched, setTouched] = useState(false);
  const over = useRef(false);
  const wrong = wrongValue(col, text);
  const done = (v: Cell | undefined, move?: 1 | -1) => { if (over.current) return; over.current = true; onDone(v, move); };
  const take = (move?: 1 | -1) => (!touched ? done(undefined, move) : wrong ? undefined : done(text, move));
  const options = col.options ?? (col.class === 'bool' ? ['true', 'false'] : null);
  return (
    <div className="flex w-full min-w-64 items-center gap-1 rounded-md bg-raised p-0.5 shadow-layer" onKeyDown={(e) => {
      e.stopPropagation();
      if (e.key === 'Escape') { e.preventDefault(); done(undefined); }
      if (e.key === 'Tab' && (e.target as HTMLElement).matches('input') && !e.shiftKey && !col.nullable) { e.preventDefault(); take(1); }
    }} onBlur={(e) => { const box = e.currentTarget; const to = e.relatedTarget as Node | null; if (!to || box.contains(to) || (to as HTMLElement).closest?.('[role=listbox]')) return; if (touched && !wrong) done(text); else done(undefined); }}>
      <div className="min-w-0 flex-1">
        {options ? <Select label={t('value.of', { column: col.name })} value={touched || value !== null ? text : ''} onChange={(v) => done(v)} options={options.map((v) => ({ value: v, label: v }))} />
          : <TextInput autoFocus mono={col.class !== 'text'} label={t('value.of', { column: col.name })} value={text} onChange={(v) => { setText(v); setTouched(true); }} onEnter={() => take()} />}
      </div>
      {col.nullable && <Button small variant="quiet" onClick={() => done(null)}>{t('value.none')}</Button>}
      {touched && wrong && <span role="alert" className="absolute top-full left-0 z-4 rounded-md bg-raised px-2 py-1 text-small text-danger shadow-layer">{t(wrong, { max: col.length ?? 0 })}</span>}
    </div>
  );
}
