import { FileCode2, Plus, X } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { format, invalidate, notify, toFault, useAction, useRun, useWish, wish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Choice, CodeBlock, Combobox, Dialog, FaultNotice, Field, Form, IconButton, JobProgress, List, Notice, PlainTable, Section, Select, TextInput } from '@/ui';
import { after } from './edits.ts';
import type { Column, Connection, Edit, EditLook, Structure, Table } from './types.ts';
import { full } from './work.tsx';

export type FirstEdit = 'create-table' | 'drop-table' | 'rename-table' | 'add-column' | 'drop-column' | 'rename-column' | 'change-type' | 'set-default' | 'require' | 'allow-empty' | 'add-index' | 'drop-index' | 'add-relation' | 'drop-relation';
const kinds: Record<string, string[]> = {
  postgresql: ['bigint', 'integer', 'numeric(10,2)', 'text', 'varchar(255)', 'boolean', 'timestamptz', 'date', 'uuid', 'jsonb', 'bytea', 'double precision'],
  mysql: ['bigint', 'int', 'decimal(10,2)', 'varchar(255)', 'text', 'tinyint(1)', 'datetime', 'timestamp', 'date', 'json', 'blob', 'double'],
  sqlite: ['INTEGER', 'REAL', 'TEXT', 'BLOB', 'NUMERIC'],
};
interface NewColumn { name: string; type: string; nullable: boolean; key?: boolean }

/** Changes of a structure: a form, then what will happen, then the change itself. Several can be combined. */
export function EditStructure({ c, schema, d, first, column, name, onClose }: { c: Connection; schema: string; d?: Table; first: FirstEdit; column?: string; name?: string; onClose: (gone?: boolean) => void }) {
  const t = useT('dbs');
  const removal = first === 'drop-column' || first === 'drop-index' || first === 'drop-relation' || first === 'drop-table' || first === 'allow-empty';
  const start = (): Edit[] => (removal ? [{ do: first, name: first === 'drop-column' || first === 'allow-empty' ? column : (name ?? d?.name) }] : []);
  const [edits, setEdits] = useState<Edit[]>(start);
  const [table, setTable] = useState(d?.name ?? '');
  const [adding, setAdding] = useState<FirstEdit | undefined>(removal ? undefined : first);
  const [look, setLook] = useState<EditLook>();
  const [fault, setFault] = useState<Fault>();
  const [busy, setBusy] = useState(false);
  const [long, setLong] = useState(false);
  const [lose, setLose] = useState(false);
  const [how, setHow] = useState<'file' | 'now'>('file');
  const input = (l: Edit[], tableName = table) => ({ connection: c.id, schema, name: tableName, edits: l });
  const see = async (l: Edit[], tableName = table) => {
    setBusy(true);
    setFault(undefined);
    try {
      setLook(await wish<EditLook>('databases.edit.look', input(l, tableName), { reading: true }));
    } catch (e) {
      setFault(toFault(e));
      setLook(undefined);
    } finally { setBusy(false); }
  };
  const run = useRun<Record<string, unknown>>('databases.edit', () => {
    invalidate(['databases.structure', 'databases.table', 'databases.rows']);
    notify({ tone: 'success', text: t('edit.done', { table: full({ schema, name: table }) }) });
    onClose(edits.some((e) => e.do === 'drop-table' || e.do === 'rename-table'));
  }, () => ({ title: t('edit.ask', { table: full({ schema, name: table }) }), body: look?.removes ? t('edit.askRemoves') : t('edit.askBody'), verb: t('edit.verb'), keep: t('edit.keep') }));
  const file = useAction<Record<string, unknown>, { path: string }>('databases.edit.file', { done: (r) => t('edit.fileDone', { path: r.path }), onDone: () => onClose() });
  const put = (e: Edit, tableName?: string) => { const l = [...edits, e]; setEdits(l); setAdding(undefined); if (tableName) setTable(tableName); void see(l, tableName); };
  const drop = (i: number) => { const l = edits.filter((_, n) => n !== i); setEdits(l); setLook(undefined); if (l.length) void see(l); else setAdding(first === 'create-table' ? first : 'add-column'); };
  const fill = (i: number, value: string) => { const l = edits.map((e, n) => (n === i ? { ...e, fill: value } : e)); setEdits(l); void see(l); };
  const more: FirstEdit[] = ['add-column', 'rename-column', 'change-type', 'set-default', 'require', 'allow-empty', 'add-index', 'add-relation', 'drop-column'];
  const say = (e: Edit) => t(`edit.say.${e.do}`, { name: display(e.name ?? e.column?.name ?? table), to: e.to ?? e.column?.type ?? e.text ?? '', columns: (e.on ?? []).join(', '), target: e.target?.target ? full(e.target.target) : '' });
  // Only for tools whose files NOVA can write; for the others it says where a person has to do it.
  const step = !!look?.files?.writes && how === 'file';
  const slow = !!look && look.blocks !== 'nothing' && look.blockedSec >= 10;
  const misfits = (look?.misfits ?? []).filter((m) => m.rows !== 0 && (m.rows < 0 || edits[m.edit]?.fill === undefined));
  const stuck = misfits.some((m) => m.rows > 0);
  const noCopy = run.fault?.data?.['lose'] === true;
  const go = () => (step ? file.run(input(edits)) : run.go({ ...input(edits), mark: d?.mark ?? '', ...(long && { long }), ...(lose && { lose }) }));
  return (
    <Dialog open sticky size="large" onClose={() => onClose()} title={first === 'create-table' && !table ? t('edit.newTable') : t('edit.title', { table: full({ schema, name: table }) })}
      footer={run.job ? undefined : adding ? undefined : <><Button variant="quiet" onClick={() => onClose()}>{t('edit.keep')}</Button>
        <Button variant={look?.removes && !step ? 'danger' : 'primary'} busy={busy || run.busy || file.busy} onClick={look ? go : () => see(edits)} disabledReason={!edits.length ? t('edit.nothing') : stuck ? t('edit.misfitFirst') : slow && !long && !step ? t('edit.longFirst') : noCopy && !lose ? t('edit.loseFirst') : undefined}>{look ? t(step ? 'edit.write' : 'edit.verb') : t('edit.look')}</Button></>}>
      {run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div> : (
        <div className="flex flex-col gap-4">
          {edits.length > 0 && <List label={t('edit.list')} items={edits.map((e, i) => ({ e, i }))} itemKey={(x) => String(x.i)} render={({ e, i }) => <span className="flex items-center gap-2"><span className="min-w-0 flex-1">{say(e)}</span><IconButton small icon={X} label={t('edit.remove', { what: say(e) })} onClick={() => drop(i)} /></span>} />}
          {adding ? <OneEdit key={adding} c={c} d={d} what={adding} column={column} onDone={put} onCancel={() => (edits.length ? setAdding(undefined) : onClose())} />
            : d && first !== 'drop-table' && <div className="w-64"><Select label={t('edit.more')} value="more" onChange={(v) => v !== 'more' && setAdding(v as FirstEdit)} options={[{ value: 'more', label: t('edit.more') }, ...more.map((value) => ({ value, label: t(`edit.do.${value}`) }))]} /></div>}
          {(fault ?? run.fault) && <FaultNotice fault={(fault ?? run.fault)!} />}
          {noCopy && <Checkbox label={t('edit.lose')} checked={lose} onChange={setLose} />}
          {look && !adding && (
            <>
              {misfits.map((m) => <Misfit key={m.edit} m={m} edit={edits[m.edit]} onFill={(v) => fill(m.edit, v)} />)}
              <Notice tone={slow ? 'warning' : 'info'} title={slow ? t('edit.blocks', { time: format.duration(look.blockedSec * 1000) }) : t(`edit.block.${look.blocks}`)}>
                {t('edit.takes', { time: format.duration(Math.max(1, look.seconds) * 1000) })} {slow && t('edit.blocksBody')}
              </Notice>
              {slow && !step && <Checkbox label={t('edit.long')} checked={long} onChange={setLong} />}
              {look.users.length > 0 && <Notice tone="warning" title={t('structure.users')}>{t('edit.users', { list: format.list(look.users.map(full)) })}</Notice>}
              {look.removes && <Notice tone="warning">{t('edit.copy')}</Notice>}
              {look.final && <Notice tone="warning">{t('edit.final')}</Notice>}
              <Section title={t('edit.steps')}>
                <ol className="flex flex-col gap-3">{look.steps.map((s, i) => (
                  <li key={i}><CodeBlock label={t('edit.step', { count: i + 1 })} text={s.shown} wrap />
                    <p className="mt-1 flex flex-wrap gap-2 text-small"><Badge tone={s.blocks === 'everything' ? 'warning' : 'neutral'}>{t(`edit.short.${s.blocks}`)}</Badge>{s.rewrites && <Badge tone="warning">{t('edit.rewrites', { size: format.bytes(s.bytes) })}</Badge>}{s.removes && <Badge tone="danger">{t('edit.removes')}</Badge>}{(s.outside || !s.undo) && <Badge>{t('edit.noUndo')}</Badge>}</p></li>
                ))}</ol>
              </Section>
              {first !== 'drop-table' && <Compare now={d?.columns ?? []} then={after(d?.columns ?? [], edits)} />}
              {look.files && !look.files.writes && <Notice>{t('edit.fileByHand', { tool: look.files.tool || t('edit.unknownTool'), folder: look.files.folder })}</Notice>}
              {look.files?.writes && <Field label={t('edit.how')} required><Choice label={t('edit.how')} value={how} onChange={setHow} options={[{ value: 'file', icon: FileCode2, label: t('edit.asFile'), hint: t('edit.asFileHint', { tool: look.files.tool, folder: look.files.folder }) }, { value: 'now', label: t('edit.now'), hint: t('edit.nowHint') }]} /></Field>}
            </>
          )}
        </div>
      )}
    </Dialog>
  );
}

function Misfit({ m, edit, onFill }: { m: EditLook['misfits'][number]; edit?: Edit; onFill: (v: string) => void }) {
  const t = useT('dbs');
  const [v, setV] = useState('');
  const may = edit?.do === 'require' || edit?.do === 'add-column';
  return (
    <Notice tone={m.rows < 0 ? 'warning' : 'danger'} title={m.message || t('edit.misfit', { count: m.rows })}>
      {may ? <div className="mt-2 flex max-w-sm flex-col gap-2"><Field label={t('edit.fill')} hint={t('edit.fillHint')}><TextInput value={v} onChange={setV} /></Field><div><Button small onClick={() => onFill(v)}>{t('edit.fillVerb')}</Button></div></div> : m.rows < 0 ? null : t('edit.clean')}
    </Notice>
  );
}

function Compare({ now, then }: { now: Partial<Column>[]; then: Partial<Column>[] }) {
  const t = useT('dbs');
  const names = [...new Set([...now, ...then].map((x) => x.name!))];
  const words = (x?: Partial<Column>) => (x ? `${x.type}, ${t(x.nullable ? 'structure.mayBeEmpty' : 'structure.required')}${x.default ? `, ${t('structure.default')}: ${x.default}` : ''}` : '–');
  return (
    <Section title={t('edit.compare')}>
      <PlainTable label={t('edit.compare')} head={(['name', 'now', 'then'] as const).map((h) => t(`edit.col.${h}`))}
        rows={names.map((n) => { const a = words(now.find((x) => x.name === n)); const b = words(then.find((x) => x.name === n)); return { key: n, cells: [<span key="n" className="font-mono">{display(n)}</span>, a, a === b ? b : <strong key="t">{b}</strong>] }; })} />
    </Section>
  );
}

function OneEdit({ c, d, what, column, onDone, onCancel }: { c: Connection; d?: Table; what: FirstEdit; column?: string; onDone: (e: Edit, table?: string) => void; onCancel: () => void }) {
  const t = useT('dbs');
  const [col, setCol] = useState(column?.split(',')[0] ?? d?.columns[0]?.name ?? '');
  const now = d?.columns.find((x) => x.name === col);
  const [name, setName] = useState('');
  const [type, setType] = useState(what === 'change-type' ? (now?.type ?? '') : 'text');
  const [nullable, setNullable] = useState(true);
  const [text, setText] = useState(what === 'set-default' ? (now?.default ?? '') : '');
  const [on, setOn] = useState<string[]>(column ? column.split(',') : []);
  const [unique, setUnique] = useState(false);
  const [target, setTarget] = useState('');
  const [theirs, setTheirs] = useState('id');
  const [onDelete, setOnDelete] = useState('refuse');
  const [columns, setColumns] = useState<NewColumn[]>([{ name: 'id', type: c.kind === 'sqlite' ? 'INTEGER' : 'bigint', nullable: false, key: true }]);
  const [search, setSearch] = useState('');
  const tables = useWish<Structure>('databases.structure', { connection: c.id, kind: 'table', limit: 50, ...(search && { search }) }, { enabled: what === 'add-relation', keep: true });
  const types = useMemo(() => (kinds[c.kind === 'mariadb' ? 'mysql' : c.kind] ?? []).map((value) => ({ value, label: value })), [c.kind]);
  const pickColumn = <Field label={t('edit.column')} required><Select label={t('edit.column')} value={col} onChange={(v) => { setCol(v); const x = d?.columns.find((y) => y.name === v); if (what === 'change-type') setType(x?.type ?? ''); if (what === 'set-default') setText(x?.default ?? ''); }} options={(d?.columns ?? []).map((x) => ({ value: x.name, label: x.name, hint: x.type }))} /></Field>;
  const typeField = <Field label={t('structure.type')} required><Combobox mono value={type} onChange={setType} options={types} /></Field>;
  const send = () => {
    const [schema, table] = target.includes('.') ? [target.slice(0, target.indexOf('.')), target.slice(target.indexOf('.') + 1)] : ['', target];
    switch (what) {
      case 'create-table': return onDone({ do: what, name: name.trim(), columns: columns.filter((x) => x.name.trim() && x.type.trim()).map((x, i) => ({ name: x.name.trim(), type: x.type.trim(), nullable: x.nullable && !x.key, ...(x.key && { key: i + 1 }), ...(x.key && /int/i.test(x.type) && { counting: true }) })) }, name.trim());
      case 'rename-table': return onDone({ do: what, name: d!.name, to: name.trim() });
      case 'add-column': return onDone({ do: what, name: name.trim(), column: { name: name.trim(), type: type.trim(), nullable, ...(text.trim() && { default: text.trim(), hasDefault: true }) } });
      case 'rename-column': return onDone({ do: what, name: col, to: name.trim() });
      case 'change-type': return onDone({ do: what, name: col, column: { name: col, type: type.trim() } });
      case 'set-default': return onDone(text.trim() ? { do: what, name: col, text: text.trim() } : { do: 'drop-default', name: col });
      case 'add-index': return onDone({ do: what, name: name.trim(), on, unique });
      case 'add-relation': return onDone({ do: what, name: name.trim(), on: [col], target: { target: { schema: schema!, name: table! }, targetColumns: [theirs.trim()], onDelete } });
      default: return onDone({ do: what, name: col });
    }
  };
  const set = (i: number, p: Partial<NewColumn>) => setColumns(columns.map((x, n) => (n === i ? { ...x, ...p } : x)));
  return (
    <Form submit={t('edit.look')} onSubmit={send} onCancel={onCancel}>
      <h3 className="font-semibold">{t(`edit.do.${what}`)}</h3>
      {(what === 'create-table' || what === 'rename-table' || what === 'add-column') && <Field label={t(what === 'add-column' ? 'edit.columnName' : 'edit.tableName')} required><TextInput mono autoFocus value={name} onChange={setName} /></Field>}
      {['rename-column', 'change-type', 'set-default', 'require', 'allow-empty', 'drop-column', 'add-relation'].includes(what) && pickColumn}
      {what === 'rename-column' && <Field label={t('edit.newName')} required><TextInput mono autoFocus value={name} onChange={setName} /></Field>}
      {(what === 'add-column' || what === 'change-type') && typeField}
      {what === 'add-column' && <Checkbox label={t('edit.nullable')} checked={nullable} onChange={setNullable} />}
      {(what === 'add-column' || what === 'set-default') && <Field label={t('structure.default')} hint={t('edit.defaultHint')}><TextInput mono value={text} onChange={setText} /></Field>}
      {what === 'add-index' && (
        <>
          <Field label={t('edit.on')} required check={() => (on.length ? null : t('edit.onNeeded'))}><div role="group" aria-label={t('edit.on')} className="max-h-56 overflow-y-auto">{(d?.columns ?? []).map((x) => <Checkbox key={x.name} label={on.includes(x.name) && on.length > 1 ? t('edit.onPlace', { column: x.name, place: on.indexOf(x.name) + 1 }) : x.name} checked={on.includes(x.name)} onChange={(v) => setOn(v ? [...on, x.name] : on.filter((y) => y !== x.name))} />)}</div></Field>
          <Checkbox label={t('edit.unique')} hint={t('edit.uniqueHint')} checked={unique} onChange={setUnique} />
          <Notice>{t('edit.indexCost')}</Notice>
        </>
      )}
      {what === 'add-relation' && (
        <>
          <Field label={t('edit.target')} required><Combobox value={target} onChange={(v) => { setTarget(v); setSearch(v.split('.').at(-1)!); }} options={(tables.data?.objects ?? []).map((x) => ({ value: full(x), label: full(x) }))} /></Field>
          <Field label={t('edit.targetColumn')} required><TextInput mono value={theirs} onChange={setTheirs} /></Field>
          <Field label={t('edit.onDelete')} required><Select label={t('edit.onDelete')} value={onDelete} onChange={setOnDelete} options={(['refuse', 'cascade', 'null'] as const).map((value) => ({ value, label: t(`relation.delete.${value}`) }))} /></Field>
        </>
      )}
      {what === 'create-table' && (
        <fieldset className="flex flex-col gap-3"><legend className="mb-1 font-semibold">{t('structure.columns')}</legend>
          {columns.map((x, i) => (
            <div key={i} className="flex flex-wrap items-center gap-2 rounded-md border border-line p-2">
              <span className="min-w-32 flex-1"><TextInput mono label={t('edit.columnNo', { count: i + 1 })} value={x.name} onChange={(v) => set(i, { name: v })} /></span>
              <span className="min-w-32 flex-1"><Combobox mono label={t('edit.typeNo', { count: i + 1 })} value={x.type} onChange={(v) => set(i, { type: v })} options={types} /></span>
              <Checkbox label={t('column.key')} checked={!!x.key} onChange={(v) => set(i, { key: v })} /><Checkbox label={t('structure.mayBeEmpty')} checked={x.nullable && !x.key} onChange={(v) => set(i, { nullable: v })} />
              <IconButton small icon={X} label={t('edit.removeColumn', { name: x.name || String(i + 1) })} disabledReason={columns.length > 1 ? undefined : t('edit.oneColumn')} onClick={() => setColumns(columns.filter((_, n) => n !== i))} />
            </div>
          ))}
          <div><Button small icon={Plus} onClick={() => setColumns([...columns, { name: '', type: types[3]?.value ?? 'text', nullable: true }])}>{t('edit.do.add-column')}</Button></div>
        </fieldset>
      )}
    </Form>
  );
}
