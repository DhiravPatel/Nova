import { FileDown } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { download, format, notify, useRun, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Checkbox, Choice, Dialog, Disclosure, Field, Form, JobProgress, Notice, Select, TextInput, View } from '@/ui';
import type { Connection, Exported, ExportLook, Filter, Format, Overview, Sort, Values } from './types.ts';
import { full } from './work.tsx';

type Source = { schema: string; name: string; filters: Filter[]; sort: Sort[] } | { text: string; values: Values };
const kinds = ['csv', 'xlsx', 'json', 'sql'] as const;

/** Takes rows out: which columns, as what, and where to. First it says how many they are. */
export function ExportDialog({ c, o, source, columns, onClose }: { c: Connection; o?: Overview; source: Source; columns: string[]; onClose: () => void }) {
  const t = useT('dbs');
  const table = 'name' in source ? source : undefined;
  const base = { connection: c.id, ...source };
  // A query chooses its columns and their order itself.
  const look = useWish<ExportLook>('databases.export.look', 'name' in source ? { connection: c.id, schema: source.schema, name: source.name, filters: source.filters } : base);
  const [off, setOff] = useState<ReadonlySet<string>>(new Set());
  const [kind, setKind] = useState<(typeof kinds)[number]>('csv');
  const [separator, setSeparator] = useState(',');
  const [charset, setCharset] = useState('utf-8');
  const [cover, setCover] = useState<boolean>();
  const [to, setTo] = useState<'here' | 'server'>('here');
  const [folder, setFolder] = useState('');
  const [name, setName] = useState(table ? table.name : 'result');
  const run = useRun<Record<string, unknown>, Exported>('databases.export.file', (r) => { notify({ tone: r?.lost ? 'warning' : 'success', text: t('export.written', { file: display(r?.path ?? `${folder.replace(/\/$/, '')}/${name}.${kind}`) }), body: r ? [`${t('export.rows', { count: r.rows })} · ${format.bytes(r.bytes)}`, r.lost > 0 && t('export.lost', { count: r.lost })].filter(Boolean).join('. ') : undefined, ...(r?.lost && { forMs: 0 }) }); onClose(); });
  const personal = (look.data?.personal ?? []).filter((x) => !off.has(x));
  const covers = cover ?? c.label === 'production';
  const used = columns.filter((x) => !off.has(x));
  const refused = !!look.data?.tooMany;
  const input = () => ({ ...base, ...(table && off.size && { columns: used }), cover: covers && personal.length > 0, format: (kind === 'csv' ? { kind, separator, charset, header: true } : { kind }) satisfies Format });
  const send = () => {
    if (to === 'server') return void run.go({ ...input(), folder: folder.trim(), file: `${name.trim()}.${kind}` });
    download('databases.export', input());
    notify({ text: t('export.begun') });
    onClose();
  };
  return (
    <Dialog open sticky onClose={onClose} title={table ? t('export.title', { table: full(table) }) : t('export.titleResult')}>
      {run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div> : (
        <Form submit={t(to === 'server' ? 'export.verbServer' : 'export.verb')} busy={run.busy} fault={run.fault} disabledReason={refused ? t('export.tooManyBody') : undefined} onCancel={onClose} onSubmit={send}>
          <View state={look} skeleton="text">
            {(l) => (
              <div className="flex flex-col gap-2">
                <p role="status" className="font-semibold">{l.rows < 0 ? t('export.unknown') : t(l.exact ? 'export.rows' : 'export.about', { count: l.rows })}{l.bytes > 0 && ` · ${format.bytes(l.bytes)}`}</p>
                {table && table.filters.length > 0 && <p className="text-soft">{t('export.filtered')}</p>}
                {l.tooMany && <Notice tone="warning" title={t('export.tooMany', { count: l.limit })}>{t('export.tooManyBody')}</Notice>}
              </div>
            )}
          </View>
          <Field label={t('export.format')} required><Select label={t('export.format')} value={kind} onChange={setKind} options={kinds.filter((x) => table || x !== 'sql').map((value) => ({ value, label: t(`format.${value}`), hint: t(`format.${value}Hint`) }))} /></Field>
          {kind === 'csv' && (
            <Disclosure title={t('export.csv')}><div className="grid gap-3 @md:grid-cols-2"><Field label={t('format.separator')}><Select label={t('format.separator')} value={separator} onChange={setSeparator} options={separators(t)} /></Field><Field label={t('format.charset')}><Select label={t('format.charset')} value={charset} onChange={setCharset} options={written(t)} /></Field></div></Disclosure>
          )}
          {(kind === 'csv' || kind === 'xlsx') && <p className="text-small text-soft">{t('export.safe')}</p>}
          {table && columns.length > 1 && (
            <Disclosure title={t('export.columns', { shown: used.length, count: columns.length })}>
              <Field label={t('export.columnsLabel')} check={() => (used.length ? null : t('export.columnNeeded'))}><div role="group" aria-label={t('export.columnsLabel')} className="max-h-52 overflow-y-auto">{columns.map((x) => <Checkbox key={x} label={display(x)} checked={!off.has(x)} onChange={(on) => setOff((s) => { const n = new Set(s); if (on) n.delete(x); else n.add(x); return n; })} />)}</div></Field>
            </Disclosure>
          )}
          {personal.length > 0 && (
            <>
              <Checkbox label={t('export.cover', { columns: format.list(personal.map(display)) })} hint={t('export.coverHint')} checked={covers} onChange={setCover} />
              {!covers && <Notice tone="warning">{t('export.uncovered')}</Notice>}
            </>
          )}
          <Field label={t('export.to')} required><Choice label={t('export.to')} value={to} onChange={setTo} options={(['here', 'server'] as const).map((value) => ({ value, label: t(`export.${value}`), hint: t(`export.${value}Hint`) }))} /></Field>
          {to === 'server' && (
            <>
              <Field label={t('export.folder')} required check={() => (folder.trim() === '' || folder.trim().startsWith('/') ? null : t('export.folderWrong'))}><TextInput mono value={folder} onChange={setFolder} /></Field>
              <Field label={t('export.file')} required check={() => (/[/\\]/.test(name) ? t('export.fileWrong') : null)}><TextInput mono value={name} onChange={setName} /></Field>
            </>
          )}
          <p className="flex items-center gap-2 text-small text-soft"><FileDown size={14} aria-hidden />{t('export.recorded')}{(look.data ? look.data.limit >= 0 : o && c.label === 'production') && ` ${t('export.limit', { count: look.data?.limit ?? o!.limits.exportRows })}`}</p>
        </Form>
      )}
    </Dialog>
  );
}

export const charsets = ['utf-8', 'utf-16le', 'utf-16be', 'windows-1252', 'iso-8859-1'].map((value) => ({ value, label: value.toUpperCase() }));
/** Spreadsheet programs recognise UTF-8 by a mark at the beginning, which only writing has to choose. */
const written = (t: ReturnType<typeof useT>) => [charsets[0]!, { value: 'utf-8-bom', label: t('format.bom') }, ...charsets.slice(1)];
export const separators = (t: ReturnType<typeof useT>) => [',', ';', '\t', '|'].map((value) => ({ value, label: t(`format.by.${{ ',': 'comma', ';': 'semicolon', '\t': 'tab', '|': 'bar' }[value]!}`) }));
