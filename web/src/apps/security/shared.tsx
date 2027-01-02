import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { isOver, useAction, useJob, useJobs, type Job } from '@/sdk';
import { Dialog, Field, Form, JobProgress, Select, State, TextInput, Time } from '@/ui';
import type { Aside, AsideIn, Data, Severity } from './types.ts';

const tones = { critical: 'danger', high: 'danger', medium: 'warning', low: 'info', unknown: 'neutral' } as const;

/** How bad something is, always as a word. */
export function Grade({ severity }: { severity: Severity }) {
  const t = useT('sec');
  return <State tone={tones[severity]}>{t(`severity.${severity}`)}</State>;
}

/** A word of the server in our words, or as it is if we have none. */
export const word = (t: T, group: string, id: string) => (t.has(`${group}.${id}`) ? t(`${group}.${id}`) : id);

/** The name and the facts of a finding, in a form that fits into a sentence. */
export function facts(t: T, name: string, data: Data): Record<string, string | number> {
  const out: Record<string, string | number> = { name };
  for (const [k, v] of Object.entries(data)) {
    // Only amounts get a thousands separator; a port or a length has none.
    if (typeof v === 'number') out[k] = k === 'count' || k === 'rules' ? v : String(v);
    else if (typeof v === 'string') out[k] = v;
    else if (Array.isArray(v)) out[k] = v.map((x) => (k === 'kinds' ? word(t, 'kind', String(x)) : String(x))).join(', ');
  }
  return out;
}

/** Starts a job, follows it, and asks for the result once it is over. */
export function useRun<In>(action: string, kind: string, retry: () => unknown) {
  const [id, setId] = useState<string>();
  const [seen, setSeen] = useState('');
  const started = useJob(id);
  // Somebody else, or NOVA itself, may have started it.
  const other = [...useJobs().values()].find((j) => j.kind === kind && !isOver(j));
  const job = started && !isOver(started) ? started : (other ?? started);
  const go = useAction<In, Job>(action, { onDone: (j) => setId(j.id) });
  if (job && isOver(job) && seen !== job.id) {
    setSeen(job.id);
    queueMicrotask(retry);
  }
  return { run: go.run, busy: go.busy || (!!job && !isOver(job)), view: job && job.state !== 'succeeded' ? <JobProgress job={job} /> : null };
}

const day = (days: number) => {
  const d = new Date(Date.now() + days * 86_400_000);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
};

/** Leaves something as it is, for a time and with a reason. */
export function AsideDialog({ action, back, id, name, invalidate, title, what, onClose }: {
  action: string; back: string; id: string; name: string; invalidate: string[]; title: string; what: string; onClose: () => void;
}) {
  const t = useT('sec');
  const [days, setDays] = useState('90');
  const [reason, setReason] = useState('');
  const go = useAction<AsideIn>(action, { faults: 'inline', invalidate, onDone: onClose, done: () => t('aside.done', { name }), undo: () => ({ action: back, input: { key: id, until: '', reason: '' } }) });
  return (
    <Dialog open onClose={onClose} title={title} description={what} size="small">
      <Form submit={t('aside.go')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ key: id, until: day(Number(days)), reason: reason.trim() })}>
        <Field label={t('aside.reason')} hint={t('aside.reasonHint')} required check={() => (reason.trim().length < 3 ? t('aside.reasonNeeded') : null)}><TextInput value={reason} onChange={setReason} maxLength={200} /></Field>
        <Field label={t('aside.until')} hint={t('aside.untilHint')} required><Select value={days} onChange={setDays} options={['30', '90', '180', '365'].map((v) => ({ value: v, label: t(`aside.for.${v}`) }))} /></Field>
      </Form>
    </Dialog>
  );
}

export function AsideLine({ aside }: { aside: Aside }) {
  const t = useT('sec');
  return <p className="text-small text-soft">{t('aside.by', { name: aside.by, reason: aside.reason })} <Time at={aside.until} as="date" /></p>;
}
