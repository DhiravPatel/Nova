import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useRun, useWish } from '@/sdk';
import { display, displayLine } from '@/shared/names';
import { Button, Dialog, DialogView, Disclosure, FaultNotice, Form, JobProgress, Notice, Segmented, TextArea } from '@/ui';
import { Changes } from './Store.tsx';
import type { AppDetail, Conflict, UpdateDone, UpdateLook } from './types.ts';
import { planBackup, size } from './work.tsx';

type Side = 'mine' | 'theirs';

/** The merged text has the new lines at a conflict; where the own ones count, they are put in their place. */
export function decide(file: string, conflicts: Conflict[], sides: Side[]): string {
  const lines = file.split('\n');
  // From the end, so that earlier places keep their numbers.
  for (let i = conflicts.length - 1; i >= 0; i--) {
    const c = conflicts[i]!;
    if (sides[i] === 'mine') lines.splice(c.line - 1, c.theirs.length, ...c.mine);
  }
  return lines.join('\n');
}

/** What is new, what somebody has to do, and what happens with the data (APP-03). */
export function Update({ a, onClose }: { a: AppDetail; onClose: () => void }) {
  const t = useT('app');
  const state = useWish<UpdateLook>('store.update.look', { app: a.id });
  const [sides, setSides] = useState<(Side | undefined)[]>([]);
  const [own, setOwn] = useState<string>();
  const [done, setDone] = useState<UpdateDone>();
  const run = useRun<{ app: string; name: string; version: string; file?: string }, UpdateDone>('store.update', setDone, (i) => ({ title: t('update.ask', { name: display(a.name), version: i.version }), body: t('update.askBody'), verb: t('update.to', { version: i.version }), keep: t('update.leave') }));
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('update.title', { name: display(a.name) })}>
      {done ? (
        <div className="flex flex-col gap-4">
          <p role="status">{t('update.done', { from: done.from, to: done.to })}</p>
          {done.copy && <p className="text-soft">{t('update.copy', { date: format.date(done.copy) })}</p>}
          <div className="flex justify-end"><Button variant="primary" onClick={onClose}>{t('first.close')}</Button></div>
        </div>
      ) : run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('leave')}</p></div> : run.fault?.code === 'APP-03-E1' ? (
        <div className="flex flex-col gap-4">
          <FaultNotice fault={run.fault} />
          {((run.fault.data?.parts ?? []) as { service: string; detail?: string }[]).filter((p) => p.detail).map((p) => <p key={p.service}><strong>{display(p.service)}</strong>: {display(p.detail!)}</p>)}
          <div className="flex justify-end"><Button variant="primary" onClick={onClose}>{t('first.close')}</Button></div>
        </div>
      ) : (
        <DialogView state={state} skeleton="text">
          {(d) => {
            const open = d.conflicts.some((_, i) => !sides[i]);
            const file = own ?? (d.conflicts.length ? decide(d.file, d.conflicts, sides.map((s) => s ?? 'theirs')) : undefined);
            return (
              <Form submit={t('update.to', { version: d.to })} busy={run.busy} fault={run.fault} onCancel={onClose} disabledReason={open && own === undefined ? t('conflict.open') : undefined} onSubmit={() => run.go({ app: a.id, name: a.name, version: d.to, ...(file !== undefined && { file }) })}>
                <p>{t('update.from', { from: d.from, to: d.to })}</p>
                {d.notice && <Notice tone="warning" title={d.notice.message}>{d.notice.next}</Notice>}
                {d.skipped && <Notice tone="warning">{t('update.failed')}</Notice>}
                {d.itself && <Notice>{t('update.itself')}</Notice>}
                {d.changes.length ? <Changes list={d.changes} /> : <p className="text-soft">{t('update.noText')}</p>}
                <ul className="ms-5 list-disc text-soft">
                  <li>{t('update.stands')}</li>
                  <li>{a.hasData ? t('update.copyBefore', { size: size(d.data), count: d.keep }) : t('data.none')}</li>
                  <li>{t('update.reversed')}</li>
                </ul>
                {a.backup === 'none' && a.hasData && <Notice tone="warning" title={t('backup.none')} action={planBackup(t, a.project)}>{t('backup.noneBody')}</Notice>}
                {d.edited && !d.conflicts.length && <p>{t('update.edited')}</p>}
                {d.conflicts.length > 0 && own === undefined && (
                  <section aria-label={t('conflict.title')} className="flex flex-col gap-3">
                    <h3 className="font-semibold">{t('conflict.title')}</h3><p className="text-soft">{t('conflict.body')}</p>
                    {d.conflicts.map((c, i) => <Place key={c.line} c={c} n={i + 1} side={sides[i]} onSide={(s) => setSides((o) => { const n = [...o]; n[i] = s; return n; })} />)}
                  </section>
                )}
                {(d.edited || d.conflicts.length > 0) && (
                  <Disclosure title={t('update.file')}>
                    <TextArea label={t('update.file')} mono rows={16} value={file ?? d.file} onChange={setOwn} />
                  </Disclosure>
                )}
              </Form>
            );
          }}
        </DialogView>
      )}
    </Dialog>
  );
}

function Place({ c, n, side, onSide }: { c: Conflict; n: number; side?: Side; onSide: (s: Side) => void }) {
  const t = useT('app');
  const text = (l: string[]) => (l.length ? l.map(displayLine).join('\n') : t('conflict.nothing'));
  return (
    <div className="flex flex-col gap-2 rounded-md border border-line p-3">
      <p>{t('conflict.place', { n, line: c.line })}</p>
      <dl className="grid grid-cols-1 gap-2 @2xl:grid-cols-2">
        {(['mine', 'theirs'] as const).map((s) => <div key={s} className="min-w-0"><dt className="text-small text-soft">{t(`conflict.${s}`)}</dt><dd><pre className="whitespace-pre-wrap rounded-sm bg-sunken p-2 font-mono text-small [overflow-wrap:anywhere]">{text(c[s])}</pre></dd></div>)}
      </dl>
      <Segmented<Side | ''> label={t('conflict.which', { n })} value={side ?? ''} onChange={(v) => v && onSide(v)} options={[{ value: 'mine', label: t('conflict.takeMine') }, { value: 'theirs', label: t('conflict.takeTheirs') }]} />
    </div>
  );
}
