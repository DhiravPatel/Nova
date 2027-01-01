import { useState } from 'react';
import { useT } from '@/i18n';
import { toFault, useJob, useStream, useWindow, useWish, wish, isCancelled, isOver, type Fault, type Job } from '@/sdk';
import { Badge, Button, Checkbox, Choice, Code, Field, Form, JobProgress, List, Notice, NumberInput, Section, View } from '@/ui';
import { JobFault } from './Create.tsx';
import { CheckFields } from './PlanForm.tsx';
import { ref, type Changed, type Health as H, type PlanCheck, type Ref, type Row, type Rule, type TryStep } from './types.ts';

/** What tells whether it works, and what NOVA does when it does not. */
export function Health({ row, may }: { row: Row; may?: string }) {
  const which = ref(row);
  const state = useWish<H>('containers.health', which, { keep: true });
  return <View state={state} skeleton="text">{(d) => <div className="p-(--pad)"><Body key={JSON.stringify([d.check, d.rule])} d={d} row={row} which={which} may={may} again={state.retry} /></div>}</View>;
}

function Body({ d, row, which, may, again }: { d: H; row: Row; which: Ref; may?: string; again: () => void }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const [check, setCheck] = useState<PlanCheck>(d.rule.pending ?? d.check);
  const [rule, setRule] = useState<Rule>({ do: d.rule.do, times: d.rule.times || 3, minutes: d.rule.minutes || 10 });
  const [now, setNow] = useState(false);
  const [lose, setLose] = useState(false);
  const [trying, setTrying] = useState<PlanCheck | null>(null);
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<Fault | null>(null);
  const [saved, setSaved] = useState(false);
  const [job, setJob] = useState<Job>();
  const live = useJob(job?.id) ?? job;
  const changed = JSON.stringify(check) !== JSON.stringify(d.rule.pending ?? d.check);
  const own = check.kind === 'web' || check.kind === 'port' || check.kind === 'command';
  const wants = changed || (!!d.rule.pending && now);
  const save = async () => {
    setBusy(true); setFault(null); setSaved(false);
    try {
      const out = await wish<{ job?: Job }>('containers.health.set', { ...which, rule: { do: rule.do, ...(rule.do === 'limited' && { times: rule.times, minutes: rule.minutes }) }, ...(wants && { check, ...(now && { now }), ...(lose && { lose }) }) }, { ask: { title: t('health.askTitle', { name: which.name }), body: t(now && wants ? 'change.askBody' : 'health.askBody'), verb: t('health.askVerb', { name: which.name }), keep: t('guard.leave') } });
      if (out.job) setJob(out.job);
      else { setSaved(true); again(); }
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) setFault(f);
    } finally {
      setBusy(false);
    }
  };
  const over = !!live && isOver(live);
  const next = over && live.state === 'succeeded' ? (live.result as Changed | undefined) : undefined;
  return (
    <div className="max-w-3xl">
      {d.restarts > 0 && <div className="mb-4"><Notice tone="warning" title={t('health.restarted', { count: d.restarts })} action={{ label: t('tab.logs'), run: () => setParams({ tab: 'logs' }) }} /></div>}
      {d.rule.pending && <div className="mb-4"><Notice title={t('health.pending')}>{t('health.pendingBody')}</Notice></div>}
      {d.stack && <div className="mb-4"><Notice title={t('change.stack', { name: d.stack.project })}>{t('health.stack')}</Notice></div>}
      {may && <p className="mb-4 text-soft">{may}</p>}
      <fieldset disabled={!!may} className="contents">
        <Form submit={t('health.save')} busy={busy || (!!live && !over)} fault={fault?.code === 'CTR-10-E2' ? null : fault} disabledReason={may} onSubmit={() => void save()}>
          <Section title={t('q.health')} description={t('health.body')}>
            <CheckFields check={check} set={(c) => { setCheck(c); setTrying(null); }} />
            {own && (
              <div className="mt-4 flex flex-col gap-3">
                <div><Button disabledReason={may ?? (row.status === 'running' ? undefined : t('health.notRunning'))} onClick={() => { setTrying(null); setTimeout(() => setTrying({ ...check })); }}>{t('health.try')}</Button></div>
                {trying && <Trial key={JSON.stringify(trying)} which={which} check={trying} />}
              </div>
            )}
            {wants && !d.stack && <div className="mt-4"><Choice label={t('health.when')} value={now ? 'now' : 'next'} onChange={(v) => setNow(v === 'now')} options={[{ value: 'next', label: t('health.next'), hint: t('health.nextHint') }, { value: 'now', label: t('health.now'), hint: t('health.nowHint') }]} /></div>}
            {d.rule.pending && !changed && !now && <div className="mt-3"><Button small onClick={() => setNow(true)}>{t('health.bringNow')}</Button></div>}
          </Section>
          <Section title={t('health.then')} description={t('health.thenBody')}>
            <Choice label={t('health.then')} value={rule.do} onChange={(v) => setRule({ ...rule, do: v })} options={(['tell', 'limited', ...(d.forced ? [] : ['restart' as const])] as const).map((v) => ({ value: v, label: t(`health.do.${v}`), hint: t(`health.hint.${v}`) }))} />
            {rule.do === 'limited' && (
              <div className="mt-4 grid gap-4 sm:grid-cols-2">
                <Field label={t('health.times')} required check={() => ((rule.times ?? 0) >= 1 && (rule.times ?? 0) <= 50 ? null : t('health.timesWrong'))}><NumberInput value={rule.times ?? null} onChange={(v) => setRule({ ...rule, times: v ?? undefined })} min={1} max={50} /></Field>
                <Field label={t('health.minutes')} required check={() => ((rule.minutes ?? 0) >= 1 && (rule.minutes ?? 0) <= 1440 ? null : t('health.minutesWrong'))}><NumberInput value={rule.minutes ?? null} onChange={(v) => setRule({ ...rule, minutes: v ?? undefined })} min={1} max={1440} unit={t('health.minuteUnit')} /></Field>
              </div>
            )}
          </Section>
          {fault?.code === 'CTR-10-E2' && <Notice tone="warning" title={fault.message}><p>{fault.next}</p><Checkbox checked={lose} onChange={setLose} label={t('change.lose')} /></Notice>}
          {live && !over && <JobProgress job={live} />}
          {over && live.error && <JobFault fault={live.error} />}
          {next && <Notice tone="success" title={t('health.applied')} action={{ label: t('successor', { name: next.name }), run: () => setParams({ container: next.id, tab: 'health' }) }} />}
          {saved && <Notice tone="success" title={t('health.saved')} />}
        </Form>
      </fieldset>
    </div>
  );
}

/** Ten runs one after the other. It fails safely: nothing of the container changes. */
function Trial({ which, check }: { which: Ref; check: PlanCheck }) {
  const t = useT('ctr');
  const [steps, setSteps] = useState<TryStep[]>([]);
  const s = useStream<TryStep>('containers.health.try', { ...which, check }, (m) => setSteps((l) => [...l, m]));
  const runs = steps.filter((x) => !x.over);
  const end = steps.find((x) => x.over);
  const why = end?.why && t.has(`try.why.${end.why}`) ? t(`try.why.${end.why as 'slow'}`, { to: runs.at(-1)?.to ?? '', status: runs.at(-1)?.status ?? 0 }) : '';
  return (
    <div className="flex flex-col gap-2" aria-live="polite">
      {s.fault && <Notice tone="danger" title={s.fault.message}>{s.fault.next}</Notice>}
      {end ? <Notice tone={end.good ? 'success' : end.n ? 'warning' : 'danger'} title={t(end.good ? 'try.good' : end.n ? 'try.some' : 'try.bad', { good: end.n, all: runs.length })}>{why}</Notice> : !s.fault && <p className="text-soft">{t('try.running', { count: runs.length })}</p>}
      {runs.length > 0 && <List label={t('try.list')} items={runs} itemKey={(r) => String(r.n)} render={(r) => (
        <div className="flex flex-col gap-1"><span className="flex flex-wrap items-center gap-2"><Badge tone={r.good ? 'success' : 'danger'}>{t(r.good ? 'probe.good' : 'probe.bad')}</Badge><span>{t('try.took', { ms: r.tookMs })}</span>{!!r.status && <Code>{r.status}</Code>}</span>{r.output && !r.good && <pre className="text-small whitespace-pre-wrap text-soft [overflow-wrap:anywhere]">{r.output}</pre>}</div>
      )} />}
    </div>
  );
}
