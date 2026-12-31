import { ArrowRight, Pencil, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, CodeBlock, LinkButton, List, Notice, Section, State, Table } from '@/ui';
import { EditStructure, type FirstEdit } from './Edit.tsx';
import type { Column, Connection, Index, Relation, Table as TableOf } from './types.ts';
import { full, type Params } from './work.tsx';

/** Columns, indexes and relations in both directions, with what a missing index means. */
export function StructureView({ c, d, onPlace, onChanged }: { c: Connection; d: TableOf; onPlace: (p: Params) => void; onChanged: () => void }) {
  const t = useT('dbs');
  const [edit, setEdit] = useState<{ first: FirstEdit; column?: string; name?: string }>();
  const table = d.kind === 'table' || d.kind === 'partitioned';
  const may = can('databases.structure') && c.level !== 'read' && !c.stage && table;
  const go = (n: { schema: string; name: string }) => onPlace({ schema: n.schema || undefined, table: n.name, view: 'structure' });
  const list = (n: number) => ({ height: Math.min(460, 74 + n * 37) });
  const relation = (r: Relation, back: boolean) => (
    <div className="flex flex-col gap-1">
      <p className="flex flex-wrap items-center gap-x-2">
        <span className="font-mono text-small">{(back ? r.table.name + '.' : '') + r.columns.join(', ')}</span><ArrowRight size={14} role="img" aria-label={t('relation.refersTo')} />
        <LinkButton onClick={() => go(back ? r.table : r.target)}>{full(back ? r.table : r.target)}</LinkButton>
        {!back && <span className="font-mono text-small">{r.targetColumns.join(', ')}</span>}
        <span className="text-small text-soft">{t(t.has(`relation.delete.${r.onDelete}`) ? `relation.delete.${r.onDelete}` : 'relation.delete.nothing')}</span>
        {may && !back && <span className="ml-auto"><Button small variant="quiet" icon={Trash2} onClick={() => setEdit({ first: 'drop-relation', name: r.name })}>{t('edit.do.drop-relation')}</Button></span>}
      </p>
      {r.slow && <Notice tone="warning" title={t('relation.slow')} action={may && !back ? { label: t('sort.index', { column: r.columns.join(', ') }), run: () => setEdit({ first: 'add-index', column: r.columns.join(',') }) } : undefined}>{t('relation.slowBody', { target: full(r.target), table: full(r.table) })}</Notice>}
    </div>
  );
  return (
    <div className="h-full overflow-y-auto p-(--pad)">
      {d.comment && <p className="mb-4 max-w-prose">{d.comment}</p>}
      <p className="mb-4 text-soft">{[d.rows >= 0 && t('count.estimate', { count: d.rows }), d.bytes >= 0 && t('tree.sizeOf', { size: format.bytes(d.bytes), index: format.bytes(Math.max(0, d.indexBytes)) })].filter(Boolean).join(' ')}</p>
      {d.columns.length > 0 && (
        <Section title={t('structure.columns')} actions={may && <Button small icon={Plus} onClick={() => setEdit({ first: 'add-column' })}>{t('edit.do.add-column')}</Button>}>
          <div style={list(d.columns.length)}>
            <Table<Column> label={t('structure.columns')} rows={d.columns} rowKey={(x) => x.name} fileName={`${d.name}-columns`} summary={t('structure.columnCount', { count: d.columns.length })}
              menu={may ? ([x]) => (x ? [
                { label: t('edit.do.rename-column'), icon: Pencil, run: () => setEdit({ first: 'rename-column', column: x.name }) },
                { label: t('edit.do.change-type'), run: () => setEdit({ first: 'change-type', column: x.name }) },
                { label: t('edit.do.set-default'), run: () => setEdit({ first: 'set-default', column: x.name }) },
                { label: t(x.nullable ? 'edit.do.require' : 'edit.do.allow-empty'), run: () => setEdit({ first: x.nullable ? 'require' : 'allow-empty', column: x.name }) },
                { label: t('edit.do.add-index'), run: () => setEdit({ first: 'add-index', column: x.name }) },
                { label: t('edit.do.drop-column'), icon: Trash2, danger: true, run: () => setEdit({ first: 'drop-column', column: x.name }) },
              ] : []) : undefined}
              columns={[
                { id: 'name', header: t('structure.name'), value: (x) => x.name, mono: true, cell: (x) => <>{display(x.name)} {x.key ? <Badge tone="info">{t('column.key')}</Badge> : null}</> },
                { id: 'type', header: t('structure.type'), value: (x) => x.type, mono: true, width: 170 },
                { id: 'null', header: t('structure.empty'), value: (x) => t(x.nullable ? 'structure.mayBeEmpty' : 'structure.required'), width: 150 },
                { id: 'default', header: t('structure.default'), value: (x) => (x.counting ? t('structure.counting') : x.computed ? t('structure.computed') : (x.default ?? '')), width: 170, hideBelow: 640 },
                { id: 'comment', header: t('structure.comment'), value: (x) => x.comment ?? '', hideBelow: 760 },
              ]} />
          </div>
        </Section>
      )}
      {(d.indexes.length > 0 || table) && (
        <Section title={t('structure.indexes')} description={t('structure.indexesBody')} actions={may && <Button small icon={Plus} onClick={() => setEdit({ first: 'add-index' })}>{t('edit.do.add-index')}</Button>}>
          {!d.indexes.length ? <p className="text-soft">{t('structure.noIndexes')}</p> : (
            <div style={list(d.indexes.length)}>
              <Table<Index> label={t('structure.indexes')} rows={d.indexes} rowKey={(x) => x.name} fileName={`${d.name}-indexes`}
                menu={may ? ([x]) => (x ? [{ label: t('edit.do.drop-index'), icon: Trash2, danger: true, disabledReason: x.primary ? t('structure.primaryStays') : undefined, run: () => setEdit({ first: 'drop-index', name: x.name }) }] : []) : undefined}
                columns={[
                  { id: 'name', header: t('structure.name'), value: (x) => x.name, mono: true },
                  { id: 'state', header: t('col.state'), value: (x) => (x.invalid ? 2 : x.uses === 0 && !x.unique ? 1 : 0), width: 150, cell: (x) => (x.invalid ? <State tone="danger">{t('structure.invalid')}</State> : x.uses === 0 && !x.unique ? <State tone="off">{t('structure.unused')}</State> : <State tone="success">{x.uses < 0 ? t('structure.inUse') : t('structure.uses', { count: x.uses })}</State>) },
                  { id: 'columns', header: t('structure.columns'), value: (x) => x.columns.join(', ') + (x.where ? ` · ${x.where}` : ''), mono: true },
                  { id: 'kind', header: t('col.kind'), value: (x) => (x.primary ? t('column.key') : x.unique ? t('structure.unique') : x.kind), width: 130, hideBelow: 640 },
                  { id: 'size', header: t('col.size'), value: (x) => x.bytes, width: 90, align: 'end', hideBelow: 560, cell: (x) => (x.bytes < 0 ? '–' : format.bytes(x.bytes)) },
                ]} />
            </div>
          )}
        </Section>
      )}
      {table && (
        <Section title={t('structure.from')} actions={may && <Button small icon={Plus} onClick={() => setEdit({ first: 'add-relation' })}>{t('edit.do.add-relation')}</Button>}>
          {d.from.length ? <List label={t('structure.from')} items={d.from} itemKey={(r) => r.name} render={(r) => relation(r, false)} /> : <p className="text-soft">{t('structure.noFrom')}</p>}
        </Section>
      )}
      {table && <Section title={t('structure.to')}>{d.to.length ? <List label={t('structure.to')} items={d.to} itemKey={(r) => `${full(r.table)} ${r.name}`} render={(r) => relation(r, true)} /> : <p className="text-soft">{t('structure.noTo')}</p>}</Section>}
      {d.checks.length > 0 && <Section title={t('structure.rules')}><List label={t('structure.rules')} items={d.checks} itemKey={(r) => r.name} render={(r) => <><strong>{display(r.name)}</strong> <code className="text-small">{r.text}</code></>} /></Section>}
      {d.triggers.length > 0 && <Section title={t('structure.triggers')} description={t('structure.triggersBody')}><List label={t('structure.triggers')} items={d.triggers} itemKey={(r) => r.name} render={(r) => <><strong>{display(r.name)}</strong> <code className="text-small">{r.text}</code></>} /></Section>}
      {d.text && <Section title={t('structure.text')}><CodeBlock label={t('structure.text')} text={d.text} wrap /></Section>}
      {d.users.length > 0 && <Section title={t('structure.users')} description={t('structure.usersBody')}><p>{d.users.map((u) => <span key={full(u)} className="mr-3"><LinkButton onClick={() => go(u)}>{full(u)}</LinkButton></span>)}</p></Section>}
      {may && <Section title={t('structure.more')}><div className="flex flex-wrap gap-2"><Button icon={Pencil} onClick={() => setEdit({ first: 'rename-table' })}>{t('edit.do.rename-table')}</Button><Button icon={Trash2} onClick={() => setEdit({ first: 'drop-table' })}>{t('edit.do.drop-table')}</Button></div></Section>}
      {edit && <EditStructure c={c} schema={d.schema} d={d} {...edit} onClose={(gone) => { setEdit(undefined); if (gone) onPlace({}); else onChanged(); }} />}
    </div>
  );
}
