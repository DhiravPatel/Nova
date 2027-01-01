import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { isCancelled, isOver, notifyFault, toFault, useJob, useWindow, wish, type Fault, type Job } from '@/sdk';
import { Checkbox, CodeBlock, Dialog, Field, Form, JobProgress, Notice, NumberInput, TextInput } from '@/ui';
import { Findings } from './parts.tsx';
import { Remove } from './Remove.tsx';
import { ref, type Gone, type Finding, type Row, type Verb } from './types.ts';

interface Wanted { verb: Verb; rows: Row[]; project?: string }
interface Asked { wanted: Wanted; fault: Fault; more: More }
interface More { timeoutSec?: number; include?: boolean; reason?: string }

const Context = createContext<{ act: (w: Wanted) => void; remove: (rows: Row[]) => void }>({ act: () => {}, remove: () => {} });
/** Starts, stops, restarts, pauses, continues or removes containers, with all questions. */
export const useContainers = () => useContext(Context);

const interrupts = (v: Verb) => v !== 'start' && v !== 'unpause';

/** Holds the dialogs and the last job of this window. */
export function ActProvider({ rows, children }: { rows: Row[]; children: ReactNode }) {
  const [question, setQuestion] = useState<Wanted | null>(null);
  const [asked, setAsked] = useState<Asked | null>(null);
  const [job, setJob] = useState<{ id: string; first: Job } | null>(null);

  const send = useCallback(async (w: Wanted, more: More) => {
    const name = w.project ?? w.rows[0]!.name;
    try {
      const j = await wish<Job>(`containers.${w.verb}`, { targets: w.rows.map(ref), ...(w.project && { project: w.project }), ...more }, { confirm: interrupts(w.verb) ? { object: name } : undefined });
      setJob({ id: j.id, first: j });
      return true;
    } catch (e) {
      const f = toFault(e);
      if (f.code === 'CTR-GUARD-ASKS' || f.code === 'CTR-GUARD-REFUSED') setAsked({ wanted: w, fault: f, more });
      else if (!isCancelled(f)) notifyFault(f);
      return false;
    }
  }, []);
  const act = useCallback((w: Wanted) => (interrupts(w.verb) ? setQuestion(w) : void send(w, {})), [send]);

  const [removing, setRemoving] = useState<Row[] | null>(null);
  const [gone, setGone] = useState<Gone[] | null>(null);
  const { params, setParams } = useWindow();
  const value = useMemo(() => ({ act, remove: setRemoving }), [act]);
  const shown = params.container;
  return (
    <Context value={value}>
      <div className="flex h-full min-h-0 flex-col">
        {job && <LastJob key={job.id} id={job.id} first={job.first} onClose={() => setJob(null)} />}
        {gone && <Removal gone={gone} onClose={() => setGone(null)} />}
        <div className="min-h-0 flex-1">{children}</div>
      </div>
      {question && <Question all={rows} wanted={question} onClose={() => setQuestion(null)} send={async (m) => { await send(question, m); setQuestion(null); }} />}
      {removing && <Remove rows={removing} onClose={() => setRemoving(null)} gone={(l) => { setGone(l); if (removing.some((r) => r.id === shown)) setParams({ container: undefined, tab: undefined }); }} />}
      {asked && <Rights asked={asked} onClose={() => setAsked(null)} again={(m) => { setAsked(null); void send(asked.wanted, { ...asked.more, ...m }); }} />}
    </Context>
  );
}

function Removal({ gone, onClose }: { gone: Gone[]; onClose: () => void }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const kept = [...new Set(gone.flatMap((g) => g.kept))];
  const failed = gone.flatMap((g) => Object.entries(g.failed ?? {}));
  return (
    <div className="shrink-0 border-b border-line p-(--pad)">
      <Notice tone={failed.length ? 'warning' : 'success'} title={t('remove.done', { names: gone.map((g) => g.name).join(', '), count: gone.length })} onClose={onClose} action={{ label: t('remove.where'), run: () => { onClose(); setParams({ view: 'removed' }); } }}>
        {kept.length > 0 && <p>{t('removed.kept', { names: kept.join(', ') })}</p>}
        {failed.map(([name, why]) => <p key={name}>{name}: {why}</p>)}
      </Notice>
    </div>
  );
}

function dependents(all: Row[], of: Row[]): Row[] {
  const found = [...of];
  for (let i = 0; i < found.length; i++) {
    const x = found[i]!;
    for (const r of all) {
      if (x.project && x.service && r.project === x.project && r.engine === x.engine && r.dependsOn?.includes(x.service) && ['running', 'paused'].includes(r.status) && !found.some((y) => y.id === r.id)) found.push(r);
    }
  }
  return found.slice(of.length);
}

/** One dialog that names the target, and what will stop. */
function Question({ all, wanted, onClose, send }: { all: Row[]; wanted: Wanted; onClose: () => void; send: (m: More) => Promise<void> }) {
  const t = useT('ctr');
  const { verb, rows, project } = wanted;
  const name = project ?? rows[0]!.name;
  const own = Math.max(...rows.map((r) => r.stopTimeoutSec));
  const [sec, setSec] = useState<number | null>(own);
  const [include, setInclude] = useState(false);
  const [busy, setBusy] = useState(false);
  const more = dependents(all, rows);
  const ports = rows.flatMap((r) => r.ports.filter((p) => p.port).map((p) => String(p.port)));
  return (
    <Dialog open alert onClose={onClose} title={t(`ask.${verb as 'stop'}.title`, { name })} description={t(`ask.${verb as 'stop'}.body`)}>
      <Form danger submit={t(`ask.${verb as 'stop'}.verb`, { name })} cancel={t('ask.keep')} onCancel={onClose} busy={busy}
        onSubmit={async () => { setBusy(true); await send({ ...(verb !== 'pause' && sec !== null && sec !== own && { timeoutSec: sec }), ...(include && { include }) }); }}>
        {project && <p>{t('ask.all', { names: rows.map((r) => r.name).join(', ') })}</p>}
        {ports.length > 0 && <p>{t('ask.ports', { count: ports.length, ports: [...new Set(ports)].join(', ') })}</p>}
        {more.length > 0 && (
          <>
            <Notice tone="warning" title={t('ask.dependents', { count: more.length })}>{more.map((r) => r.name).join(', ')}</Notice>
            <Checkbox checked={include} onChange={setInclude} label={t(`ask.${verb as 'stop'}.include`)} />
          </>
        )}
        {verb !== 'pause' && (
          <Field label={t('ask.time')} hint={rows.some((r) => r.reason === 'forced') ? t('ask.timeShort') : t('ask.timeHint')} check={() => (sec === null || sec < 0 || sec > 600 ? t('ask.timeWrong') : null)}>
            <NumberInput value={sec} onChange={setSec} min={0} max={600} unit={t('ask.seconds')} />
          </Field>
        )}
      </Form>
    </Dialog>
  );
}

/** What the guard says: a question to an administrator, or a refusal with its reasons. */
function Rights({ asked, onClose, again }: { asked: Asked; onClose: () => void; again: (m: More) => void }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const [reason, setReason] = useState('');
  const data = asked.fault.data ?? {};
  const findings = (data['findings'] ?? []) as Finding[];
  const name = String(data['name'] ?? '');
  const row = asked.wanted.rows.find((r) => r.name === name);
  const asks = asked.fault.code === 'CTR-GUARD-ASKS' && !data['critical'];
  return (
    <Dialog open onClose={onClose} title={t(asks ? 'guard.asks' : 'guard.refused', { name })} description={t(asks ? 'guard.asksBody' : data['critical'] ? 'guard.criticalBody' : 'guard.refusedBody')}>
      <Findings list={findings} />
      {asks ? (
        <Form submit={t('guard.go', { verb: t(`verb.${asked.wanted.verb}`), name })} cancel={t('guard.leave')} onCancel={onClose} onSubmit={() => again({ reason: reason.trim() })}>
          <Reason value={reason} onChange={setReason} />
        </Form>
      ) : (
        <Form submit={t('guard.look')} cancel={t('guard.close')} onCancel={onClose} onSubmit={() => { onClose(); setParams({ view: undefined, container: row?.id ?? asked.wanted.rows[0]!.id, tab: 'rights' }); }}>{null}</Form>
      )}
    </Dialog>
  );
}

export function Reason({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const t = useT('ctr');
  return (
    <Field label={t('guard.reason')} hint={t('guard.reasonHint')} required check={() => (value.trim().length < 5 ? t('guard.reasonShort') : null)}>
      <TextInput value={value} onChange={onChange} maxLength={300} />
    </Field>
  );
}

function LastJob({ id, first, onClose }: { id: string; first: Job; onClose: () => void }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const known = useJob(id);
  const job = known ?? first;
  const over = isOver(job);
  const good = over && job.state === 'succeeded';
  useEffect(() => {
    if (!good) return;
    const x = setTimeout(onClose, 6000);
    return () => clearTimeout(x);
  }, [good, onClose]);
  const f = job.error;
  const d = f?.data ?? {};
  const container = typeof d['container'] === 'string' ? d['container'] : '';
  const lines = Array.isArray(d['lines']) ? (d['lines'] as string[]).join('\n') : '';
  const took = useMemo(() => {
    const done = (job.result as { done?: { name: string; tookMs: number; forced?: boolean }[] } | undefined)?.done ?? [];
    return { ms: Math.max(0, ...done.map((x) => x.tookMs)), forced: done.filter((x) => x.forced).map((x) => x.name) };
  }, [job.result]);
  return (
    <div className="max-h-1/2 shrink-0 overflow-auto border-b border-line p-(--pad)">
      {good ? (
        <Notice tone={took.forced.length ? 'warning' : 'success'} title={t('job.done', { title: job.title, seconds: Math.max(1, Math.round(took.ms / 1000)) })} onClose={onClose}>{took.forced.length ? t('job.forced', { names: took.forced.join(', ') }) : null}</Notice>
      ) : f ? (
        <Notice tone="danger" title={f.message} onClose={onClose} action={container ? { label: t('job.log'), run: () => setParams({ view: undefined, container, tab: 'logs', from: 'start' }) } : undefined}>
          {typeof d['cause'] === 'string' && <p>{t(`cause.${d['cause'] as 'memory'}`)}</p>}
          <p>{f.next}</p>
          {lines && <div className="mt-2 text-ink"><CodeBlock text={lines} label={t('job.lines')} wrap maxHeight="12rem" /></div>}
          {!lines && f.detail && <div className="mt-2 text-ink"><CodeBlock text={f.detail} label={t('job.words')} wrap maxHeight="8rem" /></div>}
        </Notice>
      ) : <JobProgress job={job} />}
    </div>
  );
}
