import { ArrowLeftRight, DatabaseBackup, Download, Trash2, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, download, format, invalidate, isCancelled, notify, notifyFault, openApp, useAction, useRun, useWish, wish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Choice, Dialog, Field, FaultNotice, Form, JobProgress, List, Notice, SearchInput, Section, State, Table, View } from '@/ui';
import { idOf } from './edits.ts';
import type { BackupCopy, BringDone, Compared, Connection, Name, RestoreCopies, Restored, RowsCompared, Structure, TableCompared, Values } from './types.ts';
import { CellView, full, has, kindName, sameCell, textOf, useParams } from './work.tsx';

const on = ['backup.*', 'database.restored'];

/** The whole database out of a backup. A second one always stands beside it first, so nothing is lost by looking. */
export function Backups({ c, id, copy }: { c?: Connection; /** As backup plans name it, for one without a connection. */ id?: string; copy?: string }) {
  const t = useT('dbs');
  const state = useWish<RestoreCopies>('backups.database.copies', c ? { connection: c.id } : { database: id }, { on, keep: true });
  const [asked, setOpen] = useState<BackupCopy | null>();
  const [compare, setCompare] = useState<string>();
  const may = can('backups.restore');
  // The confirmed action answers with a pass that opens the download once.
  const file = useAction<{ name: string; copy: string; connection?: string; database?: string }, { pass: string }>('backups.database.file', {
    faults: 'inline', onDone: (r) => download('backups.database.fetch', { pass: r.pass }),
    ask: (i) => ({ title: t('restore.askFile', { name: i.name }), body: t('restore.askFileBody'), verb: t('restore.file'), keep: t('edit.keep') }),
  });
  return (
    <Section title={t('restore.title')} description={t('restore.body')}>
      <View state={state} isEmpty={(d) => !d.copies.length && !d.restored.length} empty={{ title: t('restore.empty'), body: t('restore.emptyBody'), ...(has('backups') && { action: { label: t('restore.open'), icon: DatabaseBackup, run: () => openApp('backups') } }) }}>
        {(d) => {
          const of: Of = { name: d.name, ...(c && { connection: c.id, level: c.level }), input: c ? { connection: c.id } : { database: id! } };
          const loads = d.ways.includes('beside');
          // A link can name the copy; it is asked for only once.
          const open = asked === undefined ? (loads && may ? d.copies.find((x) => x.copy === copy) : undefined) : (asked ?? undefined);
          return (
          <div className="flex flex-col gap-4">
            {!loads && <Notice title={t('restore.byProgram', { kind: kindName(t, d.kind) })}>{t('restore.byProgramBody')}</Notice>}
            {file.fault && <FaultNotice fault={file.fault} />}
            {d.restored.map((r) => <Second key={r.id} of={of} r={r} may={may} swaps={d.ways.includes('exchange') && !r.structure} compare={compare === r.id} onCompare={() => setCompare(r.id)} />)}
            {d.copies.length > 0 && <List label={t('restore.title')} items={d.copies} itemKey={(x) => x.copy} render={(x) => (
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <strong className="tabular-nums">{format.dateTime(x.at)}</strong><span className="text-soft">{[display(x.name), x.version, format.bytes(x.bytes)].filter(Boolean).join(' · ')}</span>{x.tested && <Badge tone="success">{t('restore.tested')}</Badge>}
                {may && <span className="ml-auto flex flex-wrap gap-2">{d.ways.includes('file') && <Button small icon={Download} busy={file.busy} onClick={() => void file.run({ ...of.input, name: d.name, copy: x.copy })}>{t('restore.file')}</Button>}{loads && <Button small icon={Undo2} onClick={() => setOpen(x)}>{t('restore.verb')}</Button>}</span>}
              </div>
            )} />}
            {open && <Restore of={of} copy={open} d={d} onClose={() => setOpen(null)} onDone={(r) => { setOpen(null); setCompare(r.restored?.state === 'beside' ? r.restored.id : undefined); }} />}
          </div>
          );
        }}
      </View>
    </Section>
  );
}

/** The original database, with its connection if there is one. */
interface Of { name: string; connection?: string; level?: Connection['level']; input: { connection: string } | { database: string } }
type How = 'beside' | 'tables' | 'exchange';
interface Done { restored: Restored | null; tables: BringDone[] }
function Restore({ of, copy, d, onClose, onDone }: { of: Of; copy: BackupCopy; d: RestoreCopies; onClose: () => void; onDone: (r: Done) => void }) {
  const t = useT('dbs');
  const [how, setHow] = useState<How>('beside');
  const [tables, setTables] = useState<Name[]>([]);
  const [search, setSearch] = useState('');
  const [bare, setBare] = useState(false);
  const list = useWish<Structure>('databases.structure', { connection: of.connection, kind: 'table', limit: 100, ...(search && { search }) }, { enabled: how === 'tables', keep: true });
  const say = useBrought(of);
  const run = useRun<Record<string, unknown>, Done>('backups.database.restore', (r) => {
    invalidate(['databases.overview', 'databases.structure', 'databases.table', 'databases.rows', 'backups.database.copies']);
    if (how === 'exchange') notify({ tone: 'success', text: t('restore.exchanged') });
    r.tables.forEach(say);
    onDone(r);
  }, () => ({ title: t('restore.ask', { name: of.name }), body: t(`restore.${how}Hint`), verb: t('restore.verb'), keep: t('restore.keep'), danger: how === 'exchange' }));
  const names = new Map([...tables, ...(list.data?.objects ?? [])].map((x) => [full(x), { schema: x.schema, name: x.name }]));
  return (
    <Dialog open sticky onClose={onClose} title={t('restore.titleOf', { date: format.dateTime(copy.at) })}>
      {run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div> : (
        <Form submit={t('restore.verb')} danger={how === 'exchange'} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={() => run.go({ ...of.input, name: of.name, copy: copy.copy, how, ...(how === 'tables' && { tables }), ...(how === 'beside' && bare && { structure: true }) })}>
          {d.free >= 0 && copy.bytes > d.free && <Notice tone="warning">{t('restore.tight', { size: format.bytes(copy.bytes), free: format.bytes(d.free) })}</Notice>}
          <Field label={t('restore.how')} required><Choice label={t('restore.how')} value={how} onChange={setHow} options={(['beside', 'tables', 'exchange'] as const).filter((x) => d.ways.includes(x)).map((value) => ({ value, label: t(`restore.${value}`), hint: t(`restore.${value}Hint`) }))} /></Field>
          {how === 'tables' && (
            <Field label={t('restore.which')} required check={() => (tables.length ? null : t('restore.whichNeeded'))}>
              <div role="group" aria-label={t('restore.which')}><SearchInput landmark={false} label={t('tree.search')} value={search} onChange={setSearch} />
                <div className="mt-2 max-h-52 overflow-y-auto">{[...names].map(([k, x]) => <Checkbox key={k} label={display(k)} checked={tables.some((y) => full(y) === k)} onChange={(yes) => setTables(yes ? [...tables, x] : tables.filter((y) => full(y) !== k))} />)}</div></div>
            </Field>
          )}
          {how === 'exchange' && <Notice tone="warning">{t('restore.lost', { date: format.dateTime(copy.at) })}</Notice>}
          {how === 'beside' && d.ways.includes('structure') && <Checkbox label={t('restore.bare')} checked={bare} onChange={setBare} />}
        </Form>
      )}
    </Dialog>
  );
}

/** The second database: compared, exchanged or deleted. */
function Second({ of, r, may, swaps, compare, onCompare }: { of: Of; r: Restored; may: boolean; swaps: boolean; compare: boolean; onCompare: () => void }) {
  const t = useT('dbs');
  const { go } = useParams();
  const back = r.state === 'exchanged';
  const again = ['databases.overview', 'databases.structure', 'databases.table', 'databases.rows', 'backups.database.copies', 'backups.database.compare'];
  const swap = useAction<{ restored: string; name: string; to: 'restored' | 'original' }>('backups.database.exchange', {
    faults: 'inline', invalidate: again, done: () => t(back ? 'restore.isBack' : 'restore.exchanged'),
    ask: () => ({ title: t(back ? 'restore.askBack' : 'restore.askExchange', { name: of.name }), body: t(back ? 'restore.askBackBody' : 'restore.exchangeHint'), verb: t(back ? 'restore.back' : 'restore.exchangeVerb'), keep: t('edit.keep'), danger: true }),
  });
  const drop = useAction<{ restored: string; name: string }>('backups.database.discard', {
    faults: 'inline', invalidate: again, done: () => t('restore.discarded', { name: r.other }),
    ask: () => ({ title: t('restore.askDiscard', { name: of.name }), body: t('restore.askDiscardBody', { other: r.other }), verb: t('restore.discard'), keep: t('restore.keepIt'), danger: true }),
  });
  return (
    <section aria-label={display(r.other)} className="flex flex-col gap-3 rounded-md border border-line p-3">
      <h3 className="font-semibold">{back ? t('restore.exchanged') : t('restore.ready', { name: display(r.other) })}</h3>
      <p className="text-soft">{back ? t('restore.week', { name: display(r.other), date: r.until ? format.date(r.until) : '–' }) : t('restore.stateOf', { date: format.dateTime(r.moment) })} {r.structure && t('restore.bareNote')}</p>
      {r.notes.includes('no-connection') && <Notice tone="warning">{t('restore.noConnection')}</Notice>}
      {r.notes.includes('views-stay') && <Notice tone="warning">{t('restore.views')}</Notice>}
      {(swap.fault ?? drop.fault) && <FaultNotice fault={(swap.fault ?? drop.fault)!} />}
      {compare && <Comparison of={of} r={r} />}
      <div className="flex flex-wrap gap-2">
        {may && !compare && r.connection && !r.structure && <Button onClick={onCompare}>{t('restore.compare')}</Button>}
        {r.connection && <Button onClick={() => go({ db: r.connection })}>{t('restore.look')}</Button>}
        {may && swaps && <Button icon={back ? Undo2 : ArrowLeftRight} busy={swap.busy} onClick={() => swap.run({ restored: r.id, name: of.name, to: back ? 'original' : 'restored' })}>{t(back ? 'restore.back' : 'restore.exchangeVerb')}</Button>}
        {may && <Button icon={Trash2} variant="quiet" busy={drop.busy} onClick={() => drop.run({ restored: r.id, name: of.name })}>{t('restore.discard')}</Button>}
      </div>
    </section>
  );
}

const stateOf = (x: TableCompared) => (x.state !== 'both' ? x.state : x.then === x.now ? 'same' : 'differs');
function Comparison({ of, r }: { of: Of; r: Restored }) {
  const t = useT('dbs');
  const [open, setOpen] = useState<TableCompared>();
  const state = useWish<Compared>('backups.database.compare', { restored: r.id }, { on: ['database.rows-changed'], keep: true });
  const say = r.state === 'exchanged' ? 'turned' : 'state';
  const n = (v: number, x: TableCompared) => (v < 0 ? '–' : x.exact ? format.number(v) : t('restore.about', { count: format.number(v) }));
  const show = (x: TableCompared) => x.state !== 'only-now' && setOpen(x);
  return (
    <>
      <View state={state} isEmpty={(d) => !d.tables.length} empty={{ title: t('restore.same') }}>
        {(d) => (
          <div className="flex flex-col gap-2">
            <div style={{ height: Math.min(380, 74 + d.tables.length * 37) }}><Table<TableCompared> label={t('restore.comparison', { name: display(r.other) })} rows={d.tables} rowKey={full} onOpen={show} fileName="comparison"
              menu={([x]) => (x && x.state !== 'only-now' ? [{ label: t('restore.table'), run: () => setOpen(x) }] : [])} columns={[
                { id: 'name', header: t('import.table'), value: full, cell: (x) => display(full(x)) },
                { id: 'state', header: t('col.state'), value: (x) => t(`restore.${say}.${stateOf(x)}`), width: 190, cell: (x) => <State tone={stateOf(x) === 'same' ? 'neutral' : 'warning'}>{t(`restore.${say}.${stateOf(x)}`)}</State> },
                { id: 'here', header: t('restore.here'), value: (x) => x.now, align: 'end', width: 130, cell: (x) => n(x.now, x) },
                { id: 'there', header: t(say === 'turned' ? 'restore.thereReplaced' : 'restore.there'), value: (x) => x.then, align: 'end', width: 130, cell: (x) => n(x.then, x) },
              ]} /></div>
            {d.onlyThen.length > 0 && <p className="text-small text-soft">{t('restore.onlyThen', { list: format.list(d.onlyThen.map(display)) })}</p>}
            {d.onlyNow.length > 0 && <p className="text-small text-soft">{t('restore.onlyNow', { list: format.list(d.onlyNow.map(display)) })}</p>}
          </div>
        )}
      </View>
      {open && <Differences of={of} r={r} table={open} onClose={() => setOpen(undefined)} />}
    </>
  );
}

/** Says what came back, with the way to undo it. */
function useBrought(of: Of) {
  const t = useT('dbs');
  const undo = async (copies: string[]) => {
    // Each copy holds the rows of one step, so the last step goes first.
    for (const copy of [...copies].reverse()) await wish('databases.copies.back', { connection: of.connection, copy });
    invalidate(['databases.rows', 'databases.copies', 'backups.database.compare', 'backups.database.rows']);
    notify({ text: t('bring.undone') });
  };
  return (d: BringDone) => notify({ tone: 'success', text: [d.made && t('bring.made', { table: full({ schema: d.schema, name: d.table }) }), t('bring.done', { rows: d.rows, changed: d.changed })].filter(Boolean).join(' ').trim(), ...(d.copies.length && { undo: () => undo(d.copies) }) });
}

/** Row by row: what is missing now, and what has other values. */
function Differences({ of, r, table, onClose }: { of: Of; r: Restored; table: TableCompared; onClose: () => void }) {
  const t = useT('dbs');
  const at = { restored: r.id, schema: table.schema, table: table.name };
  const first = useWish<RowsCompared>('backups.database.rows', at);
  const [more, setMore] = useState<RowsCompared[]>([]);
  const [busy, setBusy] = useState(false);
  const [picked, setPicked] = useState<ReadonlyMap<string, Values>>(new Map());
  const say = useBrought(of);
  const run = useRun<Record<string, unknown> & { what: string; keys?: Values[] }, BringDone>('backups.database.bring', (d) => {
    invalidate(['databases.rows', 'databases.structure', 'databases.copies', 'backups.database.compare', 'backups.database.rows']);
    say(d);
    onClose();
  }, (i) => ({ title: t('bring.ask', { table: full(table) }), body: i.keys ? t(`bring.askSome${r.state === 'exchanged' ? 'Replaced' : ''}`, { count: i.keys.length }) : t(`${i.what === 'all' ? 'bring.askAll' : 'bring.askMissing'}${r.state === 'exchanged' ? 'Replaced' : ''}`), verb: t('bring.verb'), keep: t('bring.keep') }));
  const all = first.data ? [first.data, ...more] : [];
  const last = all.at(-1);
  const next = async () => {
    setBusy(true);
    try {
      const x = await wish<RowsCompared>('backups.database.rows', { ...at, after: last!.next }, { reading: true });
      setMore((m) => [...m, x]);
    } catch (e) { if (!isCancelled(e)) notifyFault(e); } finally { setBusy(false); }
  };
  const keyOf = (d: RowsCompared, row: Values): Values => Object.fromEntries(d.key.map((k) => [k, row[k] ?? null]));
  const rows = all.flatMap((d) => [...d.rows.map((x) => ({ d, key: keyOf(d, x), row: x, now: undefined as Values | undefined })), ...d.changed.map((x) => ({ d, key: x.key, row: x.old, now: x.now as Values | undefined }))]);
  const pick = (key: Values) => setPicked((old) => { const m = new Map(old); const id = idOf(key); if (!m.delete(id)) m.set(id, key); return m; });
  const turned = r.state === 'exchanged' ? 'Replaced' : '';
  const go = (what: 'missing' | 'all', keys?: Values[]) => run.go({ ...at, name: of.name, what, ...(keys && { keys }) });
  return (
    <Dialog open size="large" onClose={onClose} title={t('bring.title', { table: display(full(table)) })} description={t(`bring.body${turned}`)} footer={run.job || !rows.length ? undefined : <>
      <Button variant="quiet" onClick={onClose}>{t('bring.close')}</Button>
      <Button busy={run.busy} onClick={() => go('all')}>{t('bring.all')}</Button><Button busy={run.busy} onClick={() => go('missing')}>{t(`bring.allMissing${turned}`)}</Button>
      <Button variant="primary" busy={run.busy} disabledReason={picked.size ? undefined : t('bring.choose')} onClick={() => go('all', [...picked.values()])}>{t('bring.some', { count: picked.size })}</Button></>}>
      {run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div> : (
        <View state={first} skeleton="rows">
          {(d) => (
            <div className="flex flex-col gap-3">
              {run.fault && <FaultNotice fault={run.fault} />}
              {d.differs && <Notice tone="warning">{t('bring.columns')}</Notice>}
              {!rows.length && <p>{t('bring.none')}</p>}
              {rows.length > 0 && <List label={t('bring.title', { table: display(full(table)) })} items={rows} itemKey={(x) => idOf(x.key)} render={(x) => (
                <div className="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-1">
                  <Checkbox label={Object.entries(x.key).map(([k, v]) => `${display(k)} ${display(textOf(v))}`).join(', ')} checked={picked.has(idOf(x.key))} onChange={() => pick(x.key)} />
                  <State tone={x.now ? 'warning' : 'danger'}>{t(x.now ? `bring.changed${turned}` : `bring.missing${turned}`)}</State>
                  <span className="min-w-0 basis-full pl-6 text-small text-soft [overflow-wrap:anywhere]">
                    {x.now ? Object.keys(x.row).filter((k) => !sameCell(x.row[k], x.now![k])).map((k) => <span key={k} className="block">{t(`bring.was${turned}`, { column: display(k), value: words(t, x.row[k]), now: words(t, x.now![k]) })}</span>)
                      : x.d.columns.filter((k) => !x.d.key.includes(k.name)).slice(0, 6).map((k) => <span key={k.name} className="mr-3 inline-block max-w-full truncate align-bottom">{display(k.name)}: <CellView value={x.row[k.name]} cls={k.class} covered={x.d.covered.includes(k.name)} /></span>)}
                  </span>
                </div>
              )} />}
              <p role="status" className="flex flex-wrap items-center gap-2 text-small text-soft">{t('bring.looked', { count: all.reduce((n, x) => n + x.looked, 0) })}{!!last?.next.length && <Button small busy={busy} onClick={next}>{t('bring.more')}</Button>}</p>
            </div>
          )}
        </View>
      )}
    </Dialog>
  );
}
const words = (t: ReturnType<typeof useT>, v: Values[string] | undefined) => (v === null || v === undefined ? t('value.none') : v === '' ? t('value.empty') : display(textOf(v)).slice(0, 80));
