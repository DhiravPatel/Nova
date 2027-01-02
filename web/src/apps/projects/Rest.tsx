import { useState } from 'react';
import { useT } from '@/i18n';
import { useRun, useWish } from '@/sdk';
import { Button, Checkbox, Choice, Dialog, DialogView, JobProgress, Notice, State as Mark } from '@/ui';
import type { Project, Rested, RestPlan } from './types.ts';

interface In { project: string; name: string; address: 'notice' | 'leave'; knowing?: boolean; noCopy?: boolean }

/** Stops everything of a project and keeps all of its data (PRJ-11). It shows before what will stop and who needs it. */
export function RestDialog({ p, onClose }: { p: Project; onClose: () => void }) {
  const t = useT('prj');
  const plan = useWish<RestPlan>('projects.rest.look', { project: p.id });
  const [address, setAddress] = useState<In['address']>('notice');
  const [noCopy, setNoCopy] = useState(false);
  const [knowing, setKnowing] = useState(false);
  const [out, setOut] = useState<Rested>();
  const run = useRun<In, Rested>('projects.rest', setOut, () => ({ title: t('rest.ask', { name: p.name }), body: t('rest.about'), verb: t('rest.go'), keep: t('rest.keep') }));
  const d = plan.data;
  const first = d?.depends.length && !knowing ? t('rest.readFirst') : undefined;
  return (
    <Dialog open sticky onClose={onClose} title={t('rest.title', { name: p.name })} description={out ? undefined : t('rest.about')}
      footer={out ? <Button variant="primary" onClick={onClose}>{t('rest.close')}</Button> : run.job ? undefined : d && <><Button onClick={onClose}>{t('rest.keep')}</Button><Button variant="primary" busy={run.busy} disabledReason={first} onClick={() => run.go({ project: p.id, name: p.name, address, ...(knowing && { knowing }), ...(noCopy && { noCopy }) })}>{t('rest.go')}</Button></>}>
      {out ? <Done out={out} /> : run.job ? <JobProgress job={run.job} /> : (
        <DialogView state={plan} skeleton="text">
          {(x) => (
            <div className="flex flex-col gap-4">
              {run.fault && <Notice tone="danger" title={run.fault.message}>{run.fault.next}</Notice>}
              {x.depends.length > 0 && (
                <Notice tone="warning" title={t('rest.depends')}>
                  <ul className="list-disc pl-5">{x.depends.map((l, i) => <li key={i}>{l.says}</li>)}</ul>
                  <div className="mt-2"><Checkbox checked={knowing} onChange={setKnowing} label={t('rest.knowing')} /></div>
                </Notice>
              )}
              <div>
                <h3 className="mb-1 font-semibold">{t('rest.stops')}</h3>
                {x.parts.length + x.apps.length > 0 ? <ul className="list-disc pl-5">{x.parts.map((n) => <li key={n}>{n}</li>)}{x.apps.map((a) => <li key={a.app + a.env}>{a.name} ({a.env})</li>)}</ul> : <p className="text-soft">{t('rest.nothing')}</p>}
                {x.ports.length > 0 && <p className="mt-1 text-soft">{t('rest.ports', { ports: x.ports.join(', ') })}</p>}
              </div>
              {x.addresses.length > 0 && <div><h3 className="mb-1 font-semibold">{t('rest.address', { names: x.addresses.join(', ') })}</h3><Choice label={t('rest.address', { names: x.addresses.join(', ') })} value={address} onChange={setAddress} options={[{ value: 'notice', label: t('rest.notice') }, { value: 'leave', label: t('rest.leave') }]} /></div>}
              {x.backups ? <Checkbox checked={!noCopy} onChange={(v) => setNoCopy(!v)} label={t('rest.copy')} hint={t('rest.copyHint')} /> : <Notice tone="warning" title={t('rest.noBackups')} />}
            </div>
          )}
        </DialogView>
      )}
    </Dialog>
  );
}

/** What the job could not do is told by a word that may carry a name: app:shop. */
export function Notes({ notes }: { notes: string[] }) {
  const t = useT('prj');
  return <>{notes.map((n) => { const [kind = '', name = ''] = n.split(/:(.*)/s); return <Notice key={n} tone="warning" title={t.has(`rest.note.${kind}`) ? t(`rest.note.${kind}`, { name }) : n} />; })}</>;
}

function Done({ out }: { out: Rested }) {
  const t = useT('prj');
  return <div className="flex flex-col gap-3"><Mark tone="success">{t('rest.done')}</Mark>{out.copy && <Mark tone="success">{t('rest.copied')}</Mark>}<Notes notes={out.notes} /></div>;
}

/** Stands on the home of a project that is at rest. */
export function Resting({ p, may }: { p: Project; may: boolean }) {
  const t = useT('prj');
  const [notes, setNotes] = useState<string[]>([]);
  const wake = useRun<{ project: string }, Rested>('projects.wake', (o) => setNotes(o.notes));
  if (p.state !== 'archived') return <Notes notes={notes} />;
  return <>
    <Notice title={t('rest.resting')} {...(may && !wake.busy && { action: { label: t('rest.wake'), run: () => wake.go({ project: p.id }) } })}>{t('rest.restingBody')}</Notice>
    {wake.job && <JobProgress job={wake.job} />}
    {wake.fault && <Notice tone="danger" title={wake.fault.message} onClose={wake.clear}>{wake.fault.next}</Notice>}
  </>;
}
