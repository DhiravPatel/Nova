import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { isCancelled, isOver, notifyFault, toFault, useJob, useWindow, useWish, wish, type Job } from '@/sdk';
import { Checkbox, Dialog, Form, JobProgress, Notice } from '@/ui';
import { LastLines } from './parts.tsx';
import type { Details, Result, Service, Verb } from './types.ts';

interface Wanted { verb: Verb; service: Service }
const Context = createContext<(w: Wanted) => void>(() => {});
/** Starts, stops, restarts or reloads a service, with all questions. */
export const useAct = () => useContext(Context);

/** Holds the question and the last job of this window. */
export function ActProvider({ children }: { children: ReactNode }) {
  const [asked, setAsked] = useState<Wanted | null>(null);
  const [job, setJob] = useState<Job | null>(null);
  const send = useCallback(async ({ verb, service }: Wanted, also: string[]) => {
    try {
      setJob(await wish<Job>(`services.${verb}`, { unit: service.unit, ...(also.length > 0 && { also }) }, { confirm: verb === 'stop' || verb === 'restart' ? { object: service.name } : undefined }));
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) notifyFault(f);
    }
  }, []);
  const act = useCallback((w: Wanted) => (w.verb === 'stop' || w.verb === 'restart' ? setAsked(w) : void send(w, [])), [send]);
  return (
    <Context value={act}>
      <div className="flex h-full min-h-0 flex-col">
        {job && <LastJob key={job.id} first={job} onClose={() => setJob(null)} />}
        <div className="min-h-0 flex-1">{children}</div>
      </div>
      {asked && <Question wanted={asked} onClose={() => setAsked(null)} send={async (also) => { await send(asked, also); setAsked(null); }} />}
    </Context>
  );
}

/** One dialog that names the target, what stops with it, and what would wake it again. */
function Question({ wanted: { verb, service }, onClose, send }: { wanted: Wanted; onClose: () => void; send: (also: string[]) => Promise<void> }) {
  const t = useT('svc');
  const v = verb as 'stop' | 'restart';
  const more = useWish<Details>('services.get', { unit: service.unit });
  const others = more.data?.effects[v]?.others ?? [];
  const wakes = verb === 'stop' ? service.triggers.filter((x) => x.armed).map((x) => x.name) : [];
  const [also, setAlso] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  return (
    <Dialog open alert onClose={onClose} title={t(`ask.${v}.title`, { name: service.name })} description={t(`ask.${v}.body`)}>
      <Form danger submit={t(`ask.${v}.verb`, { name: service.name })} cancel={t('ask.keep')} onCancel={onClose} busy={busy} onSubmit={async () => { setBusy(true); await send(also); }}>
        {others.length > 0 && <Notice tone="warning" title={t(`ask.${v}.others`, { count: others.length })}>{others.join(', ')}</Notice>}
        {wakes.length > 0 && (
          <>
            <p>{t('ask.wakes', { name: service.name })}</p>
            {wakes.map((n) => <Checkbox key={n} checked={also.includes(n)} onChange={(on) => setAlso((l) => (on ? [...l, n] : l.filter((x) => x !== n)))} label={t('ask.wakesToo', { name: n })} />)}
          </>
        )}
      </Form>
    </Dialog>
  );
}

function LastJob({ first, onClose }: { first: Job; onClose: () => void }) {
  const t = useT('svc');
  const { setParams } = useWindow();
  const job = useJob(first.id) ?? first;
  const r = job.state === 'succeeded' ? (job.result as Result | undefined) : undefined;
  const wakes = r?.wakes ?? [];
  const quiet = !!r && wakes.length === 0 && !r.reset;
  useEffect(() => {
    if (!quiet) return;
    const x = setTimeout(onClose, 6000);
    return () => clearTimeout(x);
  }, [quiet, onClose]);
  const unit = job.object.id;
  const f = job.error;
  return (
    <div className="max-h-1/2 shrink-0 overflow-auto border-b border-line p-(--pad)">
      {r ? (
        <Notice tone={wakes.length ? 'warning' : 'success'} title={t(`job.${r.state}`, { name: job.object.name })} onClose={onClose}>
          {wakes.length > 0 && <p>{t('job.wakes', { names: wakes.join(', ') })}</p>}
          {r.tested && <p>{t('job.tested')}</p>}
          {r.reset && <p>{t('job.reset')}</p>}
        </Notice>
      ) : f ? (
        <Notice tone="danger" title={f.message} onClose={onClose} action={{ label: t('job.log'), run: () => setParams({ service: unit, tab: 'log' }) }}>
          <p>{f.next}</p>
          {typeof f.data?.['file'] === 'string' && <p className="font-mono">{t('job.place', { file: f.data['file'], line: String(f.data['line'] ?? '') })}</p>}
          {f.code === 'SVC-02-E1' ? <p className="[overflow-wrap:anywhere]">{f.detail}</p> : f.code === 'SVC-02-E2' && isOver(job) && <div className="mt-2 text-ink"><LastLines unit={unit} /></div>}
        </Notice>
      ) : <JobProgress job={job} />}
    </div>
  );
}
