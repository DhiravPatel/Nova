import { Play } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { ask, format, isOver, openApp, useAction, useJob, useWish, type Job } from '@/sdk';
import { Badge, Button, Choice, CodeBlock, Dialog, DialogView, Field, FaultNotice, Form, JobProgress, Notice, State, TextInput } from '@/ui';
import { BlankInput, RiskOf, Why } from './parts.tsx';
import type { FillOut, Place, RunOut } from './types.ts';

/** Asks for the blanks, shows the finished line and runs exactly that line (RBK-02). */
export function Fill({ id, shell, onClose }: { id: string; shell?: string; onClose: () => void }) {
  const t = useT('rbk');
  const first = useWish<FillOut>('snippets.fill', { id });
  const [job, setJob] = useState<Job | null>(null);
  if (job) return <Result first={job} onClose={onClose} />;
  return (
    <Dialog open onClose={onClose} size="large" title={first.data?.snippet.name ?? t('app.title')} description={first.data?.snippet.purpose || undefined}>
      <DialogView state={first}>{(f) => <Inside first={f} shell={shell} onJob={setJob} onClose={onClose} />}</DialogView>
    </Dialog>
  );
}

function Inside({ first, shell, onJob, onClose }: { first: FillOut; shell?: string; onJob: (j: Job) => void; onClose: () => void }) {
  const t = useT('rbk');
  const s = first.snippet;
  const [values, setValues] = useState(first.values);
  const [secrets, setSecrets] = useState<Record<string, string>>({});
  const [touched, setTouched] = useState(false);
  // A shell that is open can be used only if the person came from one.
  const places = first.places.filter((p) => p !== 'current' || shell);
  const [place, setPlace] = useState<Place | ''>(first.place && places.includes(first.place) ? first.place : places[0] ?? '');
  const [folder, setFolder] = useState('');
  const now = useWish<FillOut>('snippets.fill', { id: s.id, values }, { keep: true, enabled: touched || !!first.filled });
  const f = now.data ?? first;
  // While a new line is on its way, the old one must not run.
  const fresh = !now.refreshing && !now.loading && !!f.filled && !!f.mark;
  const run = useAction<Record<string, unknown>, RunOut>('snippets.run', {
    faults: 'inline', invalidate: ['snippets.runs', 'snippets.list'],
    onDone: (o) => {
      if (o.job) return onJob(o.job);
      if (o.shell) openApp('terminal', { shell: o.shell });
      onClose();
    },
  });
  const wrong = (n: string) => (touched && f.error?.data?.['field'] === `values.${n}` ? f.error.message : undefined);
  const open = s.blanks.filter((b) => b.kind !== 'secret' || first.secrets.includes(b.name));
  const grave = s.risk === 'Destroy' || s.risk === 'Critical';
  const go = async () => {
    if (grave || (f.production && s.risk !== 'View')) {
      const a = await ask({ title: t('run.askTitle', { name: s.name }), body: [f.production ? t('run.production') : '', t(`riskText.${s.risk}`)].filter(Boolean).join(' '), verb: t('run.verb'), keep: t('run.keep'), danger: grave });
      if (a !== 'yes') return;
    }
    await run.run({ id: s.id, values, secrets: Object.keys(secrets).length ? secrets : undefined, mark: f.mark, place, shell: place === 'current' ? shell : undefined, folder: place !== 'current' && folder.trim() ? folder.trim() : undefined });
  };
  const missing = first.secrets.some((n) => !secrets[n]);
  const general = touched && f.error && !String(f.error.data?.['field'] ?? '').startsWith('values.') ? f.error : null;
  return (
    <Form submit={t('run.verb')} busy={run.busy} fault={run.fault} danger={grave} onCancel={onClose} onSubmit={go}
      disabledReason={s.elsewhere ? t('otherSystem') : !place ? t('run.noPlace') : !fresh ? t('run.fill') : missing ? t('run.secret') : undefined}>
      {open.map((b) => (
        <Field key={b.name} label={b.label || b.name.replace(/_/g, ' ')} required error={wrong(b.name)} hint={b.kind === 'secret' ? t('run.secretHint') : b.kind === 'file' || b.kind === 'folder' ? t('run.pathHint', { example: b.kind === 'file' ? '/srv/shop/app.log' : '/srv/shop' }) : undefined}>
          {b.kind === 'secret' ? <BlankInput blank={b} value={secrets[b.name] ?? ''} onChange={(v) => setSecrets((o) => ({ ...o, [b.name]: v }))} />
            : <BlankInput blank={b} value={values[b.name] ?? ''} onChange={(v) => { setTouched(true); setValues((o) => ({ ...o, [b.name]: v })); }} />}
        </Field>
      ))}
      {s.kept.length > 0 && !s.kept.some((n) => first.secrets.includes(n)) && <p className="text-soft">{t('run.kept')}</p>}
      {general && <FaultNotice fault={general} />}
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2"><h3 className="font-semibold">{t('run.line')}</h3><RiskOf risk={s.risk} />{f.production && <Badge tone="danger">{t('run.productionBadge')}</Badge>}</div>
        <CodeBlock label={t('run.line')} text={f.filled?.line ?? s.command} wrap />
        {f.notice && <p role="status">{f.notice.message} {f.notice.next}</p>}
        <Why why={s.why} />
      </div>
      {places.length > 1 && <Choice<Place> label={t('run.where')} value={place as Place} onChange={setPlace} options={places.map((p) => ({ value: p, label: t(`place.${p}`), hint: t(`placeHint.${p}`) }))} />}
      {place && place !== 'current' && <Field label={t('run.folder')} hint={t('run.folderHint')}><TextInput mono value={folder} onChange={setFolder} /></Field>}
    </Form>
  );
}

/** The output in the background. */
function Result({ first, onClose }: { first: Job; onClose: () => void }) {
  const t = useT('rbk');
  const live = useJob(first.id) ?? first;
  const [ended, setEnded] = useState(false);
  const s = useWish<Job & { log: string[] }>('jobs.get', { id: first.id }, { everyMs: ended ? undefined : 1000, keep: true });
  // Without the live channel the question itself brings the end.
  const job = !isOver(live) && s.data ? s.data : live;
  const over = isOver(job);
  // The last lines arrive together with the end.
  const last = s.retry;
  useEffect(() => { if (over) { setEnded(true); last(); } }, [over, last]);
  const r = job.result as { code?: number } | undefined;
  return (
    <Dialog open onClose={onClose} size="large" title={job.title} footer={<Button variant="primary" onClick={onClose}>{t('close')}</Button>}>
      <div className="flex flex-col gap-3">
        {!over ? <JobProgress job={job} /> : job.state === 'succeeded' ? <State tone="success">{t('run.good', { time: format.duration(Date.parse(job.endedAt ?? job.startedAt) - Date.parse(job.startedAt)) })}</State>
          : job.error ? <FaultNotice fault={job.error} /> : <Notice tone="warning" title={t(job.state === 'stopped' ? 'state.stopped' : 'state.unknown')} />}
        {over && !!r?.code && <p>{t('state.failed', { code: r.code })}</p>}
        <CodeBlock label={t('run.output')} text={(s.data?.log ?? []).join('\n') || t('run.noOutput')} wrap maxHeight="45dvh" />
        {!over && <p className="flex items-center gap-2 text-soft"><Play size={14} aria-hidden />{t('run.goesOn')}</p>}
      </div>
    </Dialog>
  );
}
