import { ArrowRight, ChevronDown, ChevronLeft, ChevronRight, Trash2 } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { saveText, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, CodeBlock, CopyButton, Disclosure, Field, IconButton, List, Notice, Section, Select, State, TextArea, TextInput, Tree, View, type TreeNode } from '@/ui';
import { wrongValue } from './edits.ts';
import type { Cell, Change, Class, Column, Connection, Relation, Table, Values } from './types.ts';
import { CellView, full, isBinary, isCut, textOf, type Zone } from './work.tsx';

/** One row with all its fields: long values, JSON and pictures have room here. */
export function RowPanel({ c, d, row, change, rowKey, column, columns, zone, covered, uncovered, phone, fixed, problem, onPut, onFollow, onDelete, onClose, at, total, onMove }: {
  c: Connection; d: Table; row: Values; change?: Change; rowKey?: Values; column?: string; columns: string[]; zone: Zone; covered: ReadonlySet<string>; uncovered: boolean; phone: boolean; fixed: (column: string) => boolean; problem: (column: string) => string | undefined;
  onPut: (column: string, v: Cell | undefined) => void; onFollow: (r: Relation, back: boolean) => void; onDelete?: () => void; onClose: () => void; at: number; total: number; onMove: (by: 1 | -1) => void;
}) {
  const t = useT('dbs');
  const isNew = change?.kind === 'insert';
  const [open, setOpen] = useState<string | undefined>(column);
  useEffect(() => setOpen(column), [column, at]);
  const names = columns.length ? columns : d.columns.map((x) => x.name);
  return (
    <div role="region" aria-label={t('panel.title', { row: at + 1 })} className="flex flex-col gap-4 p-3">
      <div className="flex items-center gap-1">
        <h3 className="min-w-0 flex-1 truncate font-semibold">{t('panel.title', { row: at + 1 })}</h3>
        <IconButton small icon={ChevronLeft} label={t('panel.before')} disabledReason={at > 0 ? undefined : t('panel.first')} onClick={() => onMove(-1)} />
        <IconButton small icon={ChevronRight} label={t('panel.after')} disabledReason={at < total - 1 ? undefined : t('panel.last')} onClick={() => onMove(1)} />
        <Button small variant="quiet" onClick={onClose}>{t(phone ? 'panel.back' : 'panel.close')}</Button>
      </div>
      {change && <State tone={change.kind === 'insert' ? 'success' : change.kind === 'delete' ? 'danger' : 'warning'}>{t(change.kind === 'insert' ? 'row.new' : change.kind === 'delete' ? 'row.deleted' : 'row.changed')}</State>}
      <dl className="flex flex-col divide-y divide-line">
        {names.map((n) => {
          const col = d.columns.find((x) => x.name === n);
          const v: Cell | undefined = change?.kind === 'update' && change.new?.[n] !== undefined ? change.new[n] : row[n];
          const here = open === n;
          const rels = d.from.filter((f) => f.columns.includes(n));
          return (
            <div key={n} className="py-2">
              <dt className="flex items-baseline gap-2 text-small"><span className="font-semibold">{display(n)}</span><span className="truncate text-soft">{col?.type}</span></dt>
              <dd className="min-w-0">
                {here && col ? <OneValue key={`${at} ${n}`} c={c} d={d} col={col} value={v} rowKey={rowKey} fresh={isNew || (change?.kind === 'update' && change.new?.[n] !== undefined)} covered={covered.has(n)} uncovered={uncovered} fixed={fixed(n)} problem={problem(n)} onPut={(x) => onPut(n, x)} />
                  : <div className="flex items-center gap-1"><span className="min-w-0 flex-1 truncate">{isNew && v === undefined ? <span className="text-soft">{t(col?.hasDefault || col?.counting ? 'value.byDatabase' : 'value.none')}</span> : <CellView value={v} cls={col?.class} zone={zone} covered={covered.has(n)} />}</span><IconButton small icon={ChevronDown} label={t('panel.show', { column: display(n) })} onClick={() => setOpen(n)} /></div>}
                {problem(n) && !here && <p className="text-small text-danger">{problem(n)}</p>}
                {!isNew && v !== null && rels.map((r) => <Button key={r.name} small variant="quiet" icon={ArrowRight} onClick={() => onFollow(r, false)}>{t('row.goTo', { table: full(r.target) })}</Button>)}
              </dd>
            </div>
          );
        })}
      </dl>
      {!isNew && d.to.length > 0 && (
        <Section title={t('panel.referring')} description={t('panel.referringBody')}>
          <List label={t('panel.referring')} items={d.to} itemKey={(r) => `${full(r.table)} ${r.name}`} onOpen={(r) => onFollow(r, true)} render={(r) => <span className="flex items-center gap-2"><ArrowRight size={14} aria-hidden /><span>{full(r.table)}</span><span className="text-small text-soft">{r.columns.join(', ')}</span></span>} />
        </Section>
      )}
      {onDelete && <div><Button icon={Trash2} onClick={onDelete}>{t(change?.kind === 'delete' ? 'row.undelete' : 'row.delete')}</Button></div>}
    </div>
  );
}

const picture = (b64: string) => (b64.startsWith('iVBORw0KGgo') ? 'image/png' : b64.startsWith('/9j/') ? 'image/jpeg' : b64.startsWith('R0lGOD') ? 'image/gif' : /^UklGR.{8}XRUJ/.test(b64) || (b64.startsWith('UklGR') && atob(b64.slice(0, 16)).slice(8) === 'WEBP') ? 'image/webp' : null);

function OneValue({ c, d, col, value, rowKey, fresh, covered, uncovered, fixed, problem, onPut }: { c: Connection; d: Table; col: Column; value: Cell | undefined; rowKey?: Values; fresh: boolean; covered: boolean; uncovered: boolean; fixed: boolean; problem?: string; onPut: (v: Cell | undefined) => void }) {
  const t = useT('dbs');
  // The grid holds only the beginning of a long value.
  const long = !fresh && !covered && !!rowKey && value !== null && typeof value === 'object' && (isCut(value) || isBinary(value));
  const whole = useWish<{ value: Cell; type: string; class: Class }>('databases.value', { connection: c.id, schema: d.schema, name: d.name, key: rowKey ?? {}, column: col.name, ...(uncovered && { uncover: true }) }, { enabled: long });
  if (covered) return <p className="text-soft">{t('cover.one')}</p>;
  if (long) return <View state={whole} skeleton="text">{(w) => <Content col={col} value={w.value} fixed={fixed || isBinary(w.value) || isCut(w.value)} problem={problem} onPut={onPut} />}</View>;
  return <Content col={col} value={value} fixed={fixed || isCut(value)} problem={problem} onPut={onPut} />;
}

function Content({ col, value, fixed, problem, onPut }: { col: Column; value: Cell | undefined; fixed: boolean; problem?: string; onPut: (v: Cell | undefined) => void }) {
  const t = useT('dbs');
  const text = textOf(value);
  if (isBinary(value)) {
    const type = picture(text);
    return (
      <div className="flex flex-col gap-2">
        <CellView value={value} />
        {type && <img src={`data:${type};base64,${text}`} alt={t('panel.picture', { column: display(col.name) })} className="max-h-72 max-w-full object-contain" />}
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-2">
      {isCut(value) && <Notice>{t('panel.cut')}</Notice>}
      {!fixed ? <Editor col={col} value={value} problem={problem} onPut={onPut} /> : value === null || value === undefined || text === '' ? <CellView value={value} /> : text.length > 80 || text.includes('\n') ? <CodeBlock label={display(col.name)} text={text} wrap /> : <span className="flex items-center gap-1"><CellView value={value} cls={col.class} /><CopyButton text={text} /></span>}
      {col.class === 'json' && text && <JsonTree text={text} label={display(col.name)} />}
      {text.length > 2000 && <div><Button small onClick={() => saveText(`${col.name}.${col.class === 'json' ? 'json' : 'txt'}`, text)}>{t('panel.save')}</Button></div>}
    </div>
  );
}

function Editor({ col, value, problem, onPut }: { col: Column; value: Cell | undefined; problem?: string; onPut: (v: Cell | undefined) => void }) {
  const t = useT('dbs');
  const [text, setText] = useState(textOf(value));
  const [touched, setTouched] = useState(false);
  useEffect(() => { setText(textOf(value)); setTouched(false); }, [value]);
  const wrong = touched ? wrongValue(col, text) : null;
  const options = col.options ?? (col.class === 'bool' ? ['true', 'false'] : null);
  const type = (v: string) => { setText(v); setTouched(true); };
  return (
    <div className="flex flex-col gap-2">
      <Field label={t('panel.new', { column: display(col.name) })} required={!col.nullable && !col.hasDefault} error={wrong ? t(wrong, { max: col.length ?? 0 }) : problem} hint={value === null ? t('value.isNone') : value === '' ? t('value.isEmpty') : undefined}>
        {options ? <Select label={col.name} value={value === null || value === undefined ? '' : text} onChange={(v) => onPut(v)} options={options.map((v) => ({ value: v, label: v }))} />
          : col.class === 'json' || text.length > 60 || text.includes('\n') ? <TextArea mono={col.class !== 'text'} rows={8} value={text} onChange={type} /> : <TextInput mono={col.class !== 'text'} value={text} onChange={type} onEnter={() => touched && !wrong && onPut(text)} />}
      </Field>
      <div className="flex flex-wrap gap-2">
        {!options && <Button small variant="primary" disabledReason={!touched ? t('panel.nothingTyped') : wrong ? t(wrong, { max: col.length ?? 0 }) : undefined} onClick={() => onPut(text)}>{t('panel.take')}</Button>}
        {col.nullable && value !== null && <Button small onClick={() => onPut(null)}>{t('value.setNone')}</Button>}
        {col.class === 'text' && !options && value !== '' && <Button small onClick={() => onPut('')}>{t('value.setEmpty')}</Button>}
      </div>
    </div>
  );
}

/** What is inside a JSON value, part by part. */
function JsonTree({ text, label }: { text: string; label: string }) {
  const t = useT('dbs');
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const nodes = useMemo(() => {
    let left = 2000;
    const inside = (v: object, at: string): TreeNode[] => Object.entries(v).slice(0, 200).flatMap(([k, x]: [string, unknown]) => {
      if (left-- <= 0) return [];
      const id = `${at}/${k}`;
      if (x && typeof x === 'object') return [{ id, label: display(k), children: inside(x, id) }];
      return [{ id, label: `${display(k)}: ${display(JSON.stringify(x) ?? '')}`.slice(0, 300) }];
    });
    try {
      const v = JSON.parse(text) as unknown;
      return v && typeof v === 'object' ? inside(v, '') : [];
    } catch {
      return [];
    }
  }, [text]);
  if (!nodes.length) return null;
  return <Disclosure open title={t('panel.parts')}><div className="h-56"><Tree label={label} nodes={nodes} expanded={open} onExpand={(id, on) => setOpen((o) => { const n = new Set(o); if (on) n.add(id); else n.delete(id); return n; })} /></div></Disclosure>;
}
