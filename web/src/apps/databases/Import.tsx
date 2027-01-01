import { FileDown, Undo2 } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { download, format, holdsFiles, invalidate, isCancelled, notify, toFault, upload, useAction, useFileDrop, useRun, useWish, wish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, Choice, Combobox, Dialog, Disclosure, Empty, FaultNotice, Field, FileButton, Form, JobProgress, Notice, Progress, Section, Segmented, Select, TextInput } from '@/ui';
import { charsets, separators } from './Export.tsx';
import { ValueGrid } from './Results.tsx';
import type { Column, Connection, FileColumn, Format, Imported, ImportLook, StatementsLook, Structure, Table, Unsure } from './types.ts';
import { full } from './work.tsx';

type Source = { file: string } | { path: string };
/** Brings a file into a table: choose, look at it, assign the columns, and only then write. */
export function ImportDialog({ c, table, path: given, onClose }: { c: Connection; table?: { schema: string; name: string }; path?: string; onClose: () => void }) {
  const t = useT('dbs');
  const [source, setSource] = useState<Source>();
  const [name, setName] = useState('');
  const [look, setLook] = useState<ImportLook>();
  const [fault, setFault] = useState<Fault>();
  const [sent, setSent] = useState<{ done: number; total: number }>();
  const [stop] = useState(() => new AbortController());
  const [path, setPath] = useState(given ?? '');
  const [busy, setBusy] = useState(false);
  useEffect(() => () => stop.abort(), [stop]);
  const see = async (from: Source, as?: Format) => {
    setBusy(true);
    setFault(undefined);
    try {
      setLook(await wish<ImportLook>('databases.import.look', { connection: c.id, ...from, ...(as && { format: as }) }, { reading: true }));
      setSource(from);
    } catch (e) {
      setFault(toFault(e));
    } finally { setBusy(false); }
  };
  const fromServer = (file: string) => { setPath(file); setName(file.split('/').at(-1) ?? ''); void see({ path: file }); };
  const begun = useRef(false);
  useEffect(() => {
    if (given && !begun.current) { begun.current = true; fromServer(given); }
  }); // once, for a file that was sent from Files
  const drop = useFileDrop({ app: 'databases', label: () => t('import.dropServer'), fits: (f) => f.length === 1 && !f[0]!.folder, onFiles: (f) => fromServer(f[0]!.path) });
  const take = async (f: File | undefined) => {
    if (!f) return;
    setFault(undefined);
    setName(f.name);
    setSent({ done: 0, total: f.size });
    try {
      const r = await upload<{ file: string }>('databases.import.upload', { connection: c.id, name: f.name, size: f.size }, f, { signal: stop.signal, onProgress: (done, total) => setSent({ done, total }) });
      setSent(undefined);
      await see({ file: r.file });
    } catch (e) {
      setSent(undefined);
      if (!isCancelled(e)) setFault(toFault(e));
    }
  };
  return (
    <Dialog open sticky size="large" onClose={onClose} title={table ? t('import.title', { table: full(table) }) : t('import.titleNew')} description={look ? undefined : t('import.body')}>
      {look && source ? <Assign c={c} table={table} source={source} look={look} fileName={name} busy={busy} lookFault={fault} onFormat={(f) => see(source, f)} onClose={onClose} />
        : sent ? <Progress label={t('import.sending', { name: display(name) })} done={sent.done} total={sent.total} step={t('import.sent', { done: format.bytes(sent.done), total: format.bytes(sent.total) })} />
          : busy ? <Progress label={t('import.looking')} /> : (
            <div className="flex flex-col gap-5" onDragLeave={drop.props.onDragLeave} onDragOver={(e) => { e.preventDefault(); drop.props.onDragOver(e); }} onDrop={(e) => { e.preventDefault(); if (holdsFiles(e.dataTransfer)) drop.props.onDrop(e); else void take(e.dataTransfer.files[0]); }}>
              {drop.over && <p role="status" className="bg-tint px-3 py-1">{drop.over}</p>}
              {fault && <FaultNotice fault={fault} />}
              <div className="flex flex-col items-start gap-2 rounded-md border border-dashed border-edge p-4"><FileButton variant="primary" accept=".csv,.tsv,.txt,.xlsx,.json,.jsonl,.sql,.dump,.gz" onFiles={(f) => void take(f[0])}>{t('import.choose')}</FileButton><p className="text-soft">{t('import.drop')}</p></div>
              <Form submit={t('import.look')} onSubmit={() => fromServer(path.trim())}>
                <Field label={t('import.path')} hint={t('import.pathHint')} required check={() => (!path.trim() || path.trim().startsWith('/') ? null : t('export.folderWrong'))}><TextInput mono value={path} onChange={setPath} /></Field>
              </Form>
            </div>
          )}
    </Dialog>
  );
}

const plain = (s: string) => s.toLowerCase().replace(/[^\p{L}\p{N}]/gu, '');
const tidy = (s: string) => s.trim().toLowerCase().replace(/[^a-z0-9_]+/g, '_').replace(/^_+|_+$/g, '').replace(/^(\d)/, '_$1').slice(0, 60) || 'column';

function Assign({ c, table, source, look, fileName, busy, lookFault, onFormat, onClose }: { c: Connection; table?: { schema: string; name: string }; source: Source; look: ImportLook; fileName: string; busy: boolean; lookFault?: Fault; onFormat: (f: Format) => void; onClose: () => void }) {
  const t = useT('dbs');
  const f = look.format;
  const whole = f.kind === 'sql' || f.kind === 'copy';
  const [into, setInto] = useState<'new' | 'old'>(table ? 'old' : 'new');
  const schema0 = c.kind === 'postgresql' ? 'public' : c.kind === 'sqlite' ? '' : c.database;
  const [target, setTarget] = useState(table ? full(table) : '');
  const [fresh, setFresh] = useState(tidy(fileName.replace(/\.[^.]+$/, '')));
  const [search, setSearch] = useState('');
  const tables = useWish<Structure>('databases.structure', { connection: c.id, kind: 'table', limit: 50, ...(search && { search }) }, { enabled: !table && into === 'old', keep: true });
  const at = table ?? (target.includes('.') ? { schema: target.slice(0, target.indexOf('.')), name: target.slice(target.indexOf('.') + 1) } : { schema: schema0, name: target });
  const known = !!table || !!tables.data?.objects.some((x) => full(x) === target);
  const there = useWish<Table>('databases.table', { connection: c.id, schema: at.schema, name: at.name }, { enabled: !whole && into === 'old' && known });
  const [map, setMap] = useState<Record<string, string>>({});
  const [exists, setExists] = useState<'stop' | 'skip' | 'replace'>('stop');
  const [bad, setBad] = useState<'refuse' | 'leave'>('refuse');
  const [said, setSaid] = useState<{ dates?: string; decimal?: string }>({ dates: f.dates });
  const [out, setOut] = useState<Imported>();
  const run = useRun<Record<string, unknown>, Imported>('databases.import', (r) => { invalidate(['databases.structure', 'databases.table', 'databases.rows']); setOut(r); },
    () => ({ title: t('import.ask', { name: display(fileName) }), body: whole ? t('import.askWhole', { name: c.name }) : t('import.askBody', { table: into === 'new' ? fresh : full(at) }), verb: t('import.verb'), keep: t('import.keep') }));
  const back = useAction<{ connection: string; copy: string }, { changed: number }>('databases.import.back', { invalidate: ['databases.structure', 'databases.rows'], onDone: () => { notify({ text: t('import.undone') }); onClose(); } });
  const usable = (there.data?.columns ?? []).filter((x) => !x.computed);
  const suggested = (x: FileColumn): string => (into === 'new' ? tidy(x.name) : (usable.find((y) => plain(y.name) === plain(x.name))?.name ?? ''));
  const goesTo = (x: FileColumn) => map[`${into} ${x.name}`] ?? suggested(x);
  const put = (x: FileColumn, to: string) => setMap({ ...map, [`${into} ${x.name}`]: to });
  const pairs = look.columns.map((x) => [x, goesTo(x).trim()] as const).filter(([, to]) => to);
  const twice = pairs.map(([, to]) => to).find((to, i, l) => l.indexOf(to) !== i);
  const missing = into === 'old' ? usable.filter((x) => !x.nullable && !x.hasDefault && !x.counting && !pairs.some(([, to]) => to === x.name)) : [];
  // NOVA does not guess: each kind of doubt is asked for once, also one that shows only while writing.
  const late = run.fault?.code === 'DBS-UNSURE' ? (run.fault.data?.['ambiguous'] as Unsure | undefined) : undefined;
  const unsure = (['dates', 'decimal'] as const).flatMap((what) => { const x = look.columns.find((y) => y.ambiguous?.what === what && goesTo(y)); return x ? [{ ...x.ambiguous!, column: x.name }] : late?.what === what ? [{ ...late, column: '' }] : []; });
  const format_ = (): Format => ({ ...f, ...(said.dates && { dates: said.dates as Format['dates'] }), ...(said.decimal && { decimal: said.decimal }) });
  const change = (p: Partial<Format>) => onFormat({ ...format_(), ...p });
  const send = (badLines = bad) => run.go({
    connection: c.id, ...source, format: format_(), exists, badLines, map: Object.fromEntries(pairs.map(([x, to]) => [x.name, to])),
    ...(whole ? { schema: '', name: c.name } : into === 'new' ? { schema: schema0, name: fresh.trim(), make: pairs.map(([x, to]): Partial<Column> => ({ name: to, type: x.type, class: x.class, nullable: true, hasDefault: false })) } : { schema: at.schema, name: at.name }),
  });
  if (run.job) return <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div>;
  const lines = (file: string) => <Button icon={FileDown} onClick={() => download('databases.import.rejected', { file })}>{t('import.rejectedFile')}</Button>;
  if (out) {
    return (
      <div className="flex flex-col gap-4">
        <Notice tone="success" title={out.statements ? t('import.ran', { count: out.statements }) : t('import.done', { count: out.rows })}>{out.skipped > 0 && t('import.skipped', { count: out.skipped })}</Notice>
        {out.rejected > 0 && <Notice tone="warning" title={out.statements ? t('import.rejectedStatements', { count: out.rejected }) : t('import.rejected', { count: out.rejected, total: out.rows + out.skipped + out.rejected })}>{out.file && lines(out.file)}</Notice>}
        {out.unread?.length > 0 && <Notice title={t('import.unread')}>{format.list(out.unread.map(display))}</Notice>}
        <div className="flex flex-wrap justify-end gap-2">{out.copy && <Button icon={Undo2} busy={back.busy} onClick={() => back.run({ connection: c.id, copy: out.copy! })}>{t('import.back')}</Button>}<Button variant="primary" onClick={onClose}>{t('import.close')}</Button></div>
      </div>
    );
  }
  const faulty = run.fault?.code === 'DBS-13-E1' ? run.fault : undefined;
  return (
    <Form submit={t('import.verb')} busy={run.busy || busy} disabledReason={look.statements?.refused.length ? t('import.refused') : undefined} fault={faulty ? null : run.fault} onCancel={onClose} onSubmit={() => send()}>
      <p role="status">{t('import.found', { kind: t(`format.${f.kind}`) })}{!look.statements && look.lines !== undefined && ` ${t(look.exact ? 'import.lines' : 'import.aboutLines', { count: look.lines })}`}</p>
      {lookFault && <FaultNotice fault={lookFault} />}
      {look.sheets.length > 1 && <Field label={t('format.sheet')} required><Select label={t('format.sheet')} value={f.sheet ?? look.sheets[0]!} onChange={(sheet) => change({ sheet })} options={look.sheets.map((value) => ({ value, label: display(value) }))} /></Field>}
      {(f.kind === 'csv' || f.kind === 'xlsx') && (
        <Disclosure title={t('import.wrong')}>
          <div className="grid gap-3 @md:grid-cols-2">
            {f.kind === 'csv' && <>
              <Field label={t('format.separator')}><Select label={t('format.separator')} value={f.separator ?? ','} onChange={(separator) => change({ separator })} options={separators(t)} /></Field>
              <Field label={t('format.charset')}><Select label={t('format.charset')} value={f.charset ?? 'utf-8'} onChange={(charset) => change({ charset })} options={charsets.some((x) => x.value === (f.charset ?? 'utf-8')) ? charsets : [...charsets, { value: f.charset!, label: f.charset!.toUpperCase() }]} /></Field>
              <Field label={t('format.decimal')}><Select label={t('format.decimal')} value={f.decimal ?? '.'} onChange={(decimal) => change({ decimal })} options={[{ value: '.', label: t('format.point') }, { value: ',', label: t('format.by.comma') }]} /></Field>
            </>}
            <Checkbox label={t('format.header')} checked={f.header !== false} onChange={(header) => change({ header })} />
          </div>
        </Disclosure>
      )}
      {whole ? <Whole look={look.statements} bad={bad} /> : (
        <>
          {look.bad.length > 0 && <Notice tone="warning" title={t('import.badSeen', { count: look.bad.length })}><ul>{look.bad.slice(0, 5).map((b) => <li key={b.line}>{t('import.badLine', { line: b.line, reason: b.reason })}</li>)}</ul></Notice>}
          {look.rows.length ? <Section title={t('import.preview')}><div className="h-56 rounded-md border border-line"><ValueGrid label={t('import.preview')} columns={look.columns} rows={look.rows} /></div></Section> : <Empty title={t('import.nothing')} />}
          {!table && <Segmented label={t('import.into')} value={into} onChange={setInto} options={[{ value: 'new', label: t('import.newTable') }, { value: 'old', label: t('import.oldTable') }]} />}
          {!table && into === 'new' && <Field label={t('edit.tableName')} required><TextInput mono value={fresh} onChange={setFresh} /></Field>}
          {!table && into === 'old' && <Field label={t('import.table')} required check={() => (!target || known ? null : t('import.tableWrong'))}><Combobox value={target} onChange={(v) => { setTarget(v); setSearch(v.split('.').at(-1)!); }} options={(tables.data?.objects ?? []).map((x) => ({ value: full(x), label: full(x) }))} /></Field>}
          {there.fault && <FaultNotice fault={there.fault} retry={there.retry} />}
          {(into === 'new' || there.data) && (
            <fieldset className="flex flex-col gap-3">
              <legend className="mb-2 text-section font-semibold">{t('import.assign')}</legend>
              {look.columns.map((x) => (
                <div key={x.name} className="grid items-center gap-x-4 gap-y-1 border-b border-line pb-3 @md:grid-cols-2">
                  <div className="min-w-0"><p className="font-semibold [overflow-wrap:anywhere]">{display(x.name)} <span className="text-small font-normal text-soft">{x.type}</span>{x.empty && <span className="text-small font-normal text-soft"> · {t('import.someEmpty')}</span>}</p><p className="truncate text-small text-soft">{x.examples.slice(0, 3).map(display).join(' · ')}</p></div>
                  {into === 'new' ? <TextInput mono label={t('import.goesTo', { column: x.name })} value={goesTo(x)} onChange={(v) => put(x, v)} /> : <Select label={t('import.goesTo', { column: x.name })} value={goesTo(x)} onChange={(v) => put(x, v)} options={[{ value: '', label: t('import.leaveOut') }, ...usable.map((y) => ({ value: y.name, label: display(y.name), hint: y.type }))]} />}
                </div>
              ))}
              {into === 'new' && <p className="text-small text-soft">{t('import.emptyOut')}</p>}
              <Field label={t('import.check')} check={() => (!pairs.length ? t('import.noColumn') : twice ? t('import.twice', { column: twice }) : missing.length ? t('import.missing', { columns: format.list(missing.map((x) => x.name)) }) : null)}><p className="text-soft">{t('import.count', { count: pairs.length, total: look.columns.length })}</p></Field>
            </fieldset>
          )}
          {unsure.map((u) => {
            const label = u.column ? t(`import.unsure.${u.what}`, { column: display(u.column) }) : t(`import.unsure.${u.what}Any`);
            return (
              <Field key={u.what} label={label} hint={t('import.unsureHint', { example: u.example })} required check={() => (said[u.what] ? null : t('import.unsureNeeded'))}>
                <Choice label={label} value={said[u.what] ?? ''} onChange={(v) => setSaid({ ...said, [u.what]: v })} options={u.readings.map((r) => ({ value: r.as, label: t('import.means', { value: r.value }), hint: t(u.what === 'dates' ? `dates.${r.as}` : r.as === ',' ? 'format.commaDecimal' : 'format.pointDecimal') }))} />
              </Field>
            );
          })}
          {into === 'old' && look.lines !== undefined && look.lines > look.backRows && <Notice tone="warning">{t('import.noBack', { count: look.backRows })}</Notice>}
          {into === 'old' && <Field label={t('import.exists')} required hint={there.data && !there.data.unique.length ? t('import.noKey') : undefined}><Choice label={t('import.exists')} value={exists} onChange={setExists} options={(there.data && !there.data.unique.length ? ['stop'] as const : ['stop', 'skip', 'replace'] as const).map((value) => ({ value, label: t(`exists.${value}`), hint: t(`exists.${value}Hint`) }))} /></Field>}
        </>
      )}
      <Field label={t(whole ? 'import.badStatement' : 'import.bad')} required check={() => (look.statements?.final && bad === 'refuse' ? t('import.finalNeeded') : null)}><Choice label={t(whole ? 'import.badStatement' : 'import.bad')} value={bad} onChange={setBad} options={(['refuse', 'leave'] as const).map((value) => ({ value, label: t(whole ? `badStatement.${value}` : `bad.${value}`), hint: t(whole ? `badStatement.${value}Hint` : `bad.${value}Hint`) }))} /></Field>
      {faulty && <Notice tone="danger" title={faulty.message}><p>{faulty.work ?? t('import.nothingWritten')}</p>{Array.isArray(faulty.data?.['reasons']) && <ul className="list-disc pl-5">{(faulty.data['reasons'] as unknown[]).slice(0, 5).map((r, i) => <li key={i}>{typeof r === 'string' ? r : String((r as { reason?: string }).reason ?? '')}</li>)}</ul>}<div className="mt-2 flex flex-wrap gap-2">{typeof faulty.data?.['file'] === 'string' && lines(faulty.data['file'])}{!faulty.data?.['exist'] && <Button onClick={() => { setBad('leave'); void send('leave'); }}>{t(whole ? 'import.restStatements' : 'import.rest')}</Button>}</div></Notice>}
    </Form>
  );
}

/** What a file of statements would do, before it runs. */
function Whole({ look, bad }: { look?: StatementsLook; bad: 'refuse' | 'leave' }) {
  const t = useT('dbs');
  return (
    <>
      <Notice tone="warning" title={t('import.whole')}>{t(look?.final || bad === 'leave' ? 'import.wholeSome' : 'import.wholeBody')}</Notice>
      {look && <p role="status">{t(look.exact ? 'import.statements' : 'import.moreStatements', { count: look.count })}{' '}<span className="text-soft">{Object.entries(look.verbs).sort(([, a], [, b]) => b - a).slice(0, 8).map(([verb, n]) => `${verb.toUpperCase()} ${format.number(n)}`).join(' · ')}</span></p>}
      {look?.final && <Notice tone="warning" title={t('import.final')}>{t('import.finalBody')}</Notice>}
      {!!look?.refused.length && <Notice tone="danger" title={t('import.refused')}><ul>{look.refused.map((b) => <li key={`${b.line} ${b.reason}`}>{t('import.badLine', { line: b.line, reason: b.reason })}</li>)}</ul></Notice>}
      {!!look?.first.length && <Disclosure title={t('import.firstStatements')}><pre tabIndex={0} aria-label={t('import.firstStatements')} className="max-h-56 overflow-auto font-mono text-small">{look.first.map(display).join('\n')}</pre></Disclosure>}
    </>
  );
}
