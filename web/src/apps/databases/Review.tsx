import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, CodeBlock, Dialog, FaultNotice, Notice, PlainTable, State, View } from '@/ui';
import { keepMine } from './edits.ts';
import type { Change, Conflict, Connection, Look, Problem, Table } from './types.ts';
import { CellView, full, sameCell, textOf } from './work.tsx';

/** What will be written, as a list of statements, with everything that does not fit. Written together or not at all. */
export function Review({ c, d, changes, onChanges, onProblems, onWritten, onClose }: {
  c: Connection; d: Table; changes: Change[]; onChanges: (l: Change[]) => void; onProblems: (p: Problem[]) => void; onWritten: (changed: number, copy?: string) => void; onClose: () => void;
}) {
  const t = useT('dbs');
  const base = { connection: c.id, schema: d.schema, name: d.name };
  const look = useWish<Look>('databases.changes.look', { ...base, changes });
  const [copy, setCopy] = useState<boolean>();
  const [conflicts, setConflicts] = useState<Conflict[]>();
  const [bad, setBad] = useState<Problem[]>([]);
  const write = useAction<Record<string, unknown>, { changed: number; copy?: string }>('databases.changes.write', { faults: 'inline', onDone: (r) => onWritten(r.changed, r.copy) });
  const f = write.fault;
  useEffect(() => {
    if (f?.code === 'DBS-06-E1') setConflicts((f.data?.['conflicts'] as Conflict[] | undefined) ?? []);
    if (f?.code === 'DBS-VALUES') onProblems((f.data?.['problems'] as Problem[] | undefined) ?? []);
    if (f?.code === 'DBS-06-E2' || (f?.data?.['change'] !== undefined && f.data['column'])) {
      const p = [{ row: Number(f.data?.['change'] ?? -1), column: String(f.data?.['column'] ?? ''), code: f.code, message: f.message }];
      setBad(p);
      onProblems(p);
    }
  }, [f]); // eslint-disable-line react-hooks/exhaustive-deps -- only a new fault counts
  const problems = [...(look.data?.problems ?? []), ...bad];
  const drop = (i: number) => { setBad([]); write.clear(); onChanges(changes.filter((_, n) => n !== i)); };
  const keep = copy ?? look.data?.copy ?? false;
  if (conflicts?.length && f) {
    return <Conflicts list={conflicts} changes={changes} fault={f} onClose={onClose} onDone={(l) => { setConflicts(undefined); write.clear(); onChanges(l); if (!l.length) onClose(); }} />;
  }
  const n = { insert: 0, update: 0, delete: 0 };
  for (const x of changes) n[x.kind]++;
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('review.title', { table: full(d) })} description={t('review.body', { added: n.insert, changed: n.update, deleted: n.delete })}
      footer={<><Button variant="quiet" onClick={onClose}>{t('review.later')}</Button><Button variant="primary" busy={write.busy} disabledReason={problems.length ? t('review.solve') : !changes.length ? t('review.none') : look.data ? undefined : t('review.wait')} onClick={() => write.run({ ...base, mark: d.mark, changes, copy: keep })}>{t('review.write', { count: changes.length })}</Button></>}>
      {f && !bad.length && <div className="mb-3"><FaultNotice fault={f} /></div>}
      <View state={look} skeleton="text">
        {(l) => (
          <div className="flex flex-col gap-4">
            {l.production && <Notice tone="warning" title={t('review.production')} />}
            {problems.length > 0 && (
              <Notice tone="danger" title={t('review.problems', { count: problems.length })}>
                <ul>{problems.map((p, i) => <li key={i} className="my-1"><strong>{display(p.column)}</strong> {p.message} {changes[p.row] && <Button small variant="quiet" onClick={() => drop(p.row)}>{t('review.drop')}</Button>}</li>)}</ul>
                <p>{t('review.nothing')}</p>
              </Notice>
            )}
            <CodeBlock label={t('review.statements')} text={l.statements.map((s) => s.shown).join('\n')} wrap maxHeight="40vh" />
            <Checkbox label={t('review.copy')} hint={t('review.copyHint')} checked={keep} onChange={setCopy} />
          </div>
        )}
      </View>
    </Dialog>
  );
}

/** Somebody was faster: both versions side by side, one decision for each row. */
function Conflicts({ list, changes, fault, onDone, onClose }: { list: Conflict[]; changes: Change[]; fault: Fault; onDone: (l: Change[]) => void; onClose: () => void }) {
  const t = useT('dbs');
  const [picks, setPicks] = useState<Record<number, 'mine' | 'theirs'>>({});
  const open = list.filter((c) => !picks[c.change]).length;
  const finish = () => {
    let l = changes;
    for (const c of list) if (picks[c.change] === 'mine') l = keepMine(l, c);
    onDone(l.filter((_, i) => picks[i] !== 'theirs'));
  };
  return (
    <Dialog open sticky size="large" onClose={onClose} title={fault.message} description={t('conflict.body')}
      footer={<><Button variant="quiet" onClick={onClose}>{t('review.later')}</Button><Button variant="primary" disabledReason={open ? t('conflict.open', { count: open }) : undefined} onClick={finish}>{t('conflict.next')}</Button></>}>
      <ul className="flex flex-col gap-4">
        {list.map((c) => {
          const mine = changes[c.change];
          if (!mine) return null;
          const names = [...new Set([...Object.keys(mine.old ?? {}), ...Object.keys(mine.new ?? {})])].filter((n) => mine.kind !== 'delete' || !c.now || !sameCell(mine.old?.[n], c.now[n]));
          const key = Object.entries(mine.key ?? {}).map(([k, v]) => `${k} ${textOf(v)}`).join(', ');
          return (
            <li key={c.change} className="rounded-md border border-line p-3">
              <h3 className="mb-2 font-semibold">{t('conflict.row', { key: display(key) })}</h3>
              {!c.now ? <p>{t('conflict.gone')}</p> : (
                <PlainTable label={t('conflict.row', { key: display(key) })} head={(['column', 'before', 'now', 'mine'] as const).map((h) => t(`conflict.${h}`))}
                  rows={names.map((n) => ({ key: n, cells: [display(n), <CellView key="b" value={mine.old?.[n]} />, <strong key="n"><CellView value={c.now![n]} /></strong>, <strong key="m">{mine.kind === 'delete' ? t('row.deleted') : <CellView value={mine.new?.[n]} />}</strong>] }))} />
              )}
              <div className="mt-3 flex flex-wrap items-center gap-2">
                {c.now && <Button small aria-pressed={picks[c.change] === 'mine'} onClick={() => setPicks({ ...picks, [c.change]: 'mine' })}>{t('conflict.keepMine')}</Button>}
                <Button small aria-pressed={picks[c.change] === 'theirs'} onClick={() => setPicks({ ...picks, [c.change]: 'theirs' })}>{t(c.now ? 'conflict.keepTheirs' : 'conflict.drop')}</Button>
                {picks[c.change] && <State tone="success">{t(`conflict.picked.${picks[c.change]}`)}</State>}
              </div>
            </li>
          );
        })}
      </ul>
    </Dialog>
  );
}

