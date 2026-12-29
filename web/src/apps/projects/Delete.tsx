import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useWish, can, wish, toFault, isCancelled, useJob, isOver, type Fault, type Job } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, Dialog, JobProgress, Notice, State as Mark, Time, View } from '@/ui';
import type { Gone, Item, Plan } from './types.ts';

/** Shows exactly what goes and what stays. The server asks for the name and a fresh identity check. */
export function DeleteDialog({ id, onClose, onDone }: { id: string; onClose: () => void; onDone: () => void }) {
  const t = useT('prj');
  const plan = useWish<Plan>('projects.delete.plan', { project: id });
  const [folder, setFolder] = useState(false);
  const [first, setFirst] = useState<Job>();
  const [fault, setFault] = useState<Fault | null>(null);
  const [busy, setBusy] = useState(false);
  const job = useJob(first?.id) ?? first;
  const over = !!job && isOver(job);
  const go = async (p: Plan) => {
    setBusy(true);
    setFault(null);
    try {
      setFirst(await wish<Job>('projects.delete', { project: id, name: p.name, folder }, { ask: {
        title: t('delete.ask', { name: p.name }), body: t(folder ? 'delete.askFolder' : 'delete.askEntry'), verb: t('delete.go'), keep: t('delete.keep'), danger: true,
        ...(folder && { losses: [{ name: display(p.folder), size: format.bytes(p.bytes), copy: t('delete.trash') }] }),
      } }));
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) setFault(f);
    } finally {
      setBusy(false);
    }
  };
  const out = over && job.state === 'succeeded' ? (job.result as Gone) : undefined;
  const p = plan.data;
  return (
    <Dialog open sticky onClose={over ? onDone : onClose} title={t('delete.title', { name: p?.name ?? '' })}
      footer={over ? <Button variant="primary" onClick={onDone}>{t('delete.close')}</Button> : !job && p && <><Button onClick={onClose}>{t('delete.keep')}</Button><Button variant="danger" busy={busy} onClick={() => go(p)}>{t('delete.go')}</Button></>}>
      {out ? <Result out={out} /> : job && !over ? <JobProgress job={job} /> : job?.error ? <Notice tone="danger" title={job.error.message}>{job.error.next}</Notice> : (
        <View state={plan} skeleton="text">
          {(x) => (
            <div className="flex flex-col gap-4">
              {fault && <Notice tone="danger" title={fault.message}>{fault.next}</Notice>}
              {x.git && (x.git.unsent > 0 || x.git.changed > 0 || !x.git.known) && (
                <Notice tone="warning" title={t('delete.unsent')} {...(can('git.use') && { action: { label: t('home.git'), run: () => { onClose(); openApp('git', { project: id }); } } })}>
                  {[!x.git.known && t('delete.gitUnknown'), x.git.unsent > 0 && t('delete.commits', { count: x.git.unsent }), x.git.changed > 0 && t('delete.changes', { count: x.git.changed })].filter(Boolean).join(' ')}
                </Notice>
              )}
              <div>
                <h3 className="mb-1 font-semibold">{t('delete.goes')}</h3>
                <ul className="list-disc pl-5">
                  <li>{t('delete.entry')}</li>
                  {x.parts.length > 0 && <li>{t('delete.programs', { names: x.parts.join(', ') })}</li>}
                  {x.ports.length > 0 && <li>{t('delete.ports', { ports: x.ports.join(', ') })}</li>}
                </ul>
              </div>
              <div>
                <h3 className="mb-1 font-semibold">{t(folder ? 'delete.folderGoes' : 'delete.stays')}</h3>
                {x.why !== 'gone' && <p className="mb-2 [overflow-wrap:anywhere]"><span className="font-mono">{display(x.folder)}</span> <span className="text-soft">{t(x.partial ? 'delete.atLeast' : 'delete.size', { size: format.bytes(x.bytes), count: x.files })}{x.newest && <> {t('delete.newest')} <Time at={x.newest} /></>}</span></p>}
                {x.canFolder ? <Checkbox checked={folder} onChange={setFolder} label={t('delete.folder')} hint={t('delete.folderHint')} /> : x.why && <p className="text-soft">{t(`delete.why.${x.why}`, { names: x.with.join(', ') })}</p>}
              </div>
            </div>
          )}
        </View>
      )}
    </Dialog>
  );
}

function Result({ out }: { out: Gone }) {
  const t = useT('prj');
  const line = (i: Item) => t(`delete.kind.${i.kind}`, { name: display(i.name ?? '') });
  return (
    <div className="flex flex-col gap-3">
      {out.removed.map((i, k) => <Mark key={k} tone="success">{t(i.kind === 'folder' ? 'delete.trashed' : 'delete.removed', { what: line(i) })}</Mark>)}
      {out.stayed.map((i, k) => <div key={k}><Mark tone={i.error ? 'warning' : 'off'}>{t('delete.stayed', { what: line(i) })}</Mark>{i.error && <p className="pl-6 text-small text-soft">{i.error.message}</p>}</div>)}
      {out.undo && can('files.read') && <p className="text-small text-soft">{t('delete.inTrash')}</p>}
    </div>
  );
}
