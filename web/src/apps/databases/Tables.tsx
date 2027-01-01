import { Braces, Eye, FileDown, FileInput, Hash, Plus, Table2, type LucideIcon } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, toFault, useWish, wish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Empty, FaultNotice, Menu, Notice, SearchInput, Segmented, Select, Split, Tiles, View } from '@/ui';
import { EditStructure } from './Edit.tsx';
import { ExportDialog } from './Export.tsx';
import { ImportDialog } from './Import.tsx';
import { RowsView } from './Rows.tsx';
import { StructureView } from './Structure.tsx';
import type { Connection, Filter, ObjectKind, Overview, Sort, Structure, Table, Thing } from './types.ts';
import { full, useParams, type Params } from './work.tsx';

const icons: Partial<Record<ObjectKind, LucideIcon>> = { view: Eye, materialized: Eye, function: Braces, trigger: Braces, sequence: Hash, type: Braces };
const looks = ['table', 'partitioned', 'view', 'materialized', 'foreign'];
type Order = 'name' | 'size' | 'changed';

export function Tables({ c, o, phone, onPlace }: { c: Connection; o: Overview; phone: boolean; onPlace: (p: Params, o?: { replace?: boolean }) => void }) {
  const t = useT('dbs');
  const { p, set } = useParams();
  const mayImport = can('databases.write') && !c.stage && c.level !== 'read';
  const sent = typeof p.bring === 'string' ? p.bring : undefined;
  const noMore = () => set({ bring: undefined }, { replace: true });
  const [bring, setBring] = useState<{ schema: string; name: string } | true>();
  const [make, setMake] = useState(false);
  const name = p.table;
  return (
    <>
      {sent && !mayImport && <div className="px-(--pad) pb-2"><Notice tone="warning" title={t('import.notHere')} onClose={noMore}>{t('import.notHereBody')}</Notice></div>}
      <Split label={t('tree.split')} size={270} detail={!!name} narrowBelow={phone ? 100_000 : 640}
        start={<ObjectList c={c} at={name ? { schema: p.schema ?? '', name } : undefined} onOpen={(x) => onPlace({ schema: x.schema || undefined, table: x.name })} onMake={can('databases.structure') && !c.stage && c.level !== 'read' ? () => setMake(true) : undefined} onImport={mayImport ? () => setBring(true) : undefined} />}
        end={name ? <OneTable key={`${p.schema} ${name}`} c={c} o={o} schema={p.schema ?? ''} name={name} phone={phone} onPlace={onPlace} onImport={() => setBring({ schema: p.schema ?? '', name })} /> : <Empty icon={Table2} title={t('tree.choose')} body={t('tree.chooseBody')} />} />
      {bring && <ImportDialog c={c} table={bring === true ? undefined : bring} onClose={() => setBring(undefined)} />}
      {sent && mayImport && !bring && <ImportDialog key={sent} c={c} table={name ? { schema: p.schema ?? '', name } : undefined} path={sent} onClose={noMore} />}
      {make && <EditStructure c={c} schema={p.schema ?? (c.kind === 'postgresql' ? 'public' : c.kind === 'sqlite' ? '' : c.database)} first="create-table" onClose={() => setMake(false)} />}
    </>
  );
}

function ObjectList({ c, at, onOpen, onMake, onImport }: { c: Connection; at?: { schema: string; name: string }; onOpen: (x: Thing) => void; onMake?: () => void; onImport?: () => void }) {
  const t = useT('dbs');
  const [search, setSearch] = useState('');
  const [sort, setSort] = useState<Order>('name');
  const [system, setSystem] = useState(false);
  const [kind, setKind] = useState('');
  const [fresh, setFresh] = useState(0);
  const input = { connection: c.id, sort, ...(search && { search }), ...(system && { system }), ...(kind && { kind }), limit: 200 };
  const first = useWish<Structure>('databases.structure', fresh ? { ...input, fresh: true } : input, { on: ['database.structure-changed', 'database.imported'], keep: true });
  const key = `${JSON.stringify(input)} ${first.data?.readAt}`;
  const [more, setMore] = useState<{ key: string; list: Thing[]; done: boolean; busy: boolean; fault?: Fault }>({ key: '', list: [], done: false, busy: false });
  const rest = more.key === key ? more : undefined;
  const all = useMemo(() => [...(first.data?.objects ?? []), ...(rest?.list ?? [])], [first.data, rest?.list]);
  const next = async () => {
    if (!first.data?.more || rest?.done || rest?.busy || !all.length) return;
    setMore({ key, list: rest?.list ?? [], done: false, busy: true });
    try {
      const r = await wish<Structure>('databases.structure', { ...input, after: all.length }, { reading: true });
      setMore((m) => (m.key === key ? { key, list: [...m.list, ...r.objects], done: !r.more, busy: false } : m));
    } catch (e) {
      setMore((m) => (m.key === key ? { ...m, busy: false, fault: toFault(e) } : m));
    }
  };
  const many = (first.data?.schemas.length ?? 0) > 1;
  const open = at && all.find((x) => x.name === at.name && x.schema === at.schema);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex flex-col gap-2 border-b border-line p-2">
        <SearchInput label={t('tree.search')} value={search} onChange={setSearch} delayMs={250} />
        <div className="flex flex-wrap items-center gap-2">
          <Select<Order> small label={t('tree.sort')} value={sort} onChange={setSort} options={(['name', 'size', 'changed'] as const).map((value) => ({ value, label: t(`tree.by.${value}`) }))} />
          <Select small label={t('tree.kind')} value={kind} onChange={setKind} options={[{ value: '', label: t('tree.allKinds') }, ...(['table', 'view', 'function', 'sequence'] as const).map((value) => ({ value, label: t(`object.${value}s`) }))]} />
        </div>
        <Checkbox label={t('tree.system')} checked={system} onChange={setSystem} />
        {(onMake || onImport) && <div className="flex flex-wrap gap-2">{onMake && <Button small icon={Plus} onClick={onMake}>{t('edit.newTable')}</Button>}{onImport && <Button small icon={FileInput} onClick={onImport}>{t('import.open')}</Button>}</div>}
      </div>
      {first.data?.changed && <div className="p-2"><Notice title={t('tree.changed')} action={{ label: t('tree.refresh'), run: () => setFresh((n) => n + 1) }} /></div>}
      {!!first.data?.hidden && <div className="p-2"><Notice>{t('tree.hidden', { count: first.data.hidden })}</Notice></div>}
      <div className="min-h-0 flex-1">
        <View state={first} isEmpty={() => all.length === 0} search={search ? { text: search, clear: () => setSearch('') } : undefined} empty={{ title: t('tree.empty'), body: t('tree.emptyBody'), ...(onImport && { action: { label: t('import.open'), run: onImport } }) }}>
          {() => (
            <Tiles<Thing> label={t('tree.label')} items={all} itemKey={(x) => `${x.kind} ${full(x)} ${x.signature ?? ''}`} name={(x) => x.name} width={0} height={48} onEnd={next}
              selection={open ? [`${open.kind} ${full(open)} ${open.signature ?? ''}`] : []} onSelection={(k) => { const x = k.length === 1 && all.find((y) => `${y.kind} ${full(y)} ${y.signature ?? ''}` === k[0]); if (x) onOpen(x); }} onOpen={onOpen}
              render={(x) => {
                const Icon = icons[x.kind] ?? Table2;
                return (
                  <span className="flex h-full min-w-0 items-center gap-2 px-3">
                    <Icon size={16} role="img" aria-label={t(`object.${x.kind}`)} className="shrink-0 text-soft" />
                    <span className="min-w-0 flex-1"><span className="block truncate" title={x.comment}>{display(x.name)}</span><span className="block truncate text-small text-soft">{[many && x.schema, x.rows >= 0 && t('tree.rows', { count: x.rows }), sort === 'changed' && x.changedAt && format.ago(x.changedAt)].filter(Boolean).join(' · ')}</span></span>
                    {x.bytes >= 0 && <span className="shrink-0 text-small text-soft tabular-nums" title={x.indexBytes >= 0 ? t('tree.sizeOf', { size: format.bytes(x.bytes), index: format.bytes(x.indexBytes) }) : undefined}>{format.bytes(x.bytes)}</span>}
                  </span>
                );
              }} />
          )}
        </View>
      </div>
      <p role="status" className="shrink-0 border-t border-line px-3 py-1.5 text-small text-soft">{first.data ? t(all.length < first.data.total ? 'tree.some' : 'tree.count', { shown: all.length, count: first.data.total }) : ''}</p>
      {rest?.fault && <div className="p-2"><FaultNotice fault={rest.fault} retry={next} /></div>}
    </div>
  );
}

function OneTable({ c, o, schema, name, phone, onPlace, onImport }: { c: Connection; o: Overview; schema: string; name: string; phone: boolean; onPlace: (p: Params, o?: { replace?: boolean }) => void; onImport: () => void }) {
  const t = useT('dbs');
  const { p, set } = useParams();
  const state = useWish<Table>('databases.table', { connection: c.id, schema, name }, { on: ['database.structure-changed'], keep: true });
  const [out, setOut] = useState<{ filters: Filter[]; sort: Sort[] }>();
  // Leaving the table also leaves its question.
  useEffect(() => () => setOut(undefined), []);
  return (
    <View state={state}>
      {(d) => {
        const rows = looks.includes(d.kind);
        const view = rows ? (p.view ?? 'rows') : 'structure';
        return (
          <div className="flex h-full min-h-0 flex-col">
            <div className="flex shrink-0 flex-wrap items-center gap-2 px-3 py-2">
              <Button small variant="quiet" onClick={() => onPlace({})} className="@2xl:hidden">{t('tree.back')}</Button>
              <h2 className="min-w-0 truncate font-semibold" title={full(d)}>{display(full(d))}</h2>
              {d.kind !== 'table' && <Badge>{t(`object.${d.kind}`)}</Badge>}
              {rows && <Segmented label={t('table.view')} value={view} onChange={(v) => set({ view: v === 'rows' ? undefined : v })} options={[{ value: 'rows', label: t('table.rows') }, { value: 'structure', label: t('table.structure') }]} />}
              <span className="ml-auto flex gap-2">
                {rows && !phone && <Menu align="end" trigger={<Button small>{t('table.data')}</Button>} items={[
                  { label: t('import.open'), icon: FileInput, disabledReason: !can('databases.write') ? t('may.write') : c.level === 'read' || c.stage ? t('edit.readOnly') : undefined, run: onImport },
                  { label: t('export.open'), icon: FileDown, disabledReason: can('databases.export') ? undefined : t('may.export'), run: () => setOut({ filters: p.filters ?? [], sort: p.sort ? [p.sort] : [] }) },
                ]} />}
              </span>
            </div>
            <div className="min-h-0 flex-1">
              {view === 'rows' ? <RowsView c={c} d={d} phone={phone} onPlace={onPlace} onImport={onImport} onStructure={state.retry} /> : <StructureView c={c} d={d} onPlace={onPlace} onChanged={state.retry} />}
            </div>
            {out && <ExportDialog c={c} o={o} source={{ schema: d.schema, name: d.name, ...out }} columns={d.columns.map((x) => x.name)} onClose={() => setOut(undefined)} />}
          </div>
        );
      }}
    </View>
  );
}
