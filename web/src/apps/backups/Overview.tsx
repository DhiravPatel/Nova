import { FlaskConical, History, Pause, Play, Plus, Settings2, Upload } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useJob } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Card, Dialog, Empty, FaultNotice, Field, Form, JobProgress, KeyValue, LinkButton, Notice, Page, Section, Select, TextInput, Time } from '@/ui';
import type { Overview, PlanOut, PlanView } from './types.ts';
import { Start } from './Start.tsx';
import { HealthMark, isVolume, targetName, useBackUp, useExpected, useGo, useProjects, useReasons, useTestNow, whenWords } from './work.tsx';

/** The state of all plans. Without one, it is the way to the first. */
export function Home({ o }: { o: Overview }) {
  const t = useT('bkp');
  const go = useGo();
  if (o.plans.length === 0) return can('backups.manage') || can('backups.targets') ? <Start o={o} onDone={() => go({})} /> : <Empty title={t('none.title')} body={t('none.ask')} />;
  return (
    <Page padded>
      <div className="mb-6 flex flex-col gap-3 empty:hidden">
        {o.running && <Running id={o.running} />}
        {o.waiting > 0 && <Notice tone="warning" title={t('waiting.title', { count: o.waiting })} {...(can('backups.targets') && { action: { label: t('reason.do.target'), run: () => go({ tab: 'places' }) } })}>{t('waiting.body')}</Notice>}
        {o.key?.try && can('backups.targets') && <Notice title={t('key.time')} action={{ label: t('key.tryOpen'), run: () => go({ tab: 'places' }) }}>{t('key.timeBody')}</Notice>}
      </div>
      <Section title={t('plans.title')} actions={can('backups.manage') && <Button icon={Plus} onClick={() => go({ start: true })}>{t('plans.add')}</Button>}>
        <div className="grid gap-4 @min-[720px]:grid-cols-2">{o.plans.map((p) => <PlanCard key={p.id} p={p} o={o} />)}</div>
      </Section>
      {o.open.length > 0 && (
        <Section title={t(o.open.some((x) => x.kind === 'database') ? 'open.titleBoth' : 'open.title')} description={t('open.body')}>
          <ul className="divide-y divide-line">{o.open.map((x) => x.kind === 'database' ? <li key={x.id} className="py-2 [overflow-wrap:anywhere]">{t(isVolume(x.id) ? 'part.volume' : 'open.database', { name: display(x.name) })}</li> : <Uncovered key={x.id} id={x.id} name={x.name} />)}</ul>
          {can('backups.manage') && <div className="mt-3"><Button icon={Plus} onClick={() => go({ start: true })}>{t('open.plan')}</Button></div>}
        </Section>
      )}
    </Page>
  );
}

function Uncovered({ id, name }: { id: string; name: string }) {
  const t = useT('bkp');
  const run = useBackUp();
  return (
    <li className="py-2">
      <div className="flex flex-wrap items-center justify-between gap-2"><span className="min-w-0 [overflow-wrap:anywhere]">{name}</span>
        {can('backups.run') && <Button small busy={run.busy} onClick={() => run.go({ project: id })}>{t('run.of', { name })}</Button>}</div>
      {run.fault && <FaultNotice fault={run.fault} />}
    </li>
  );
}

function Running({ id }: { id: string }) {
  const t = useT('bkp');
  const job = useJob(id);
  return job ? <div className="rounded-md border border-line p-4"><JobProgress job={job} /></div> : <Notice title={t('run.other')} />;
}

function PlanCard({ p, o }: { p: PlanView; o: Overview }) {
  const go = useGo();
  return (
    <Card title={p.name} onOpen={() => go({ plan: p.id })} actions={<HealthMark health={p.health} />}>
      <PlanState p={p} o={o} short />
    </Card>
  );
}

/** What is known about a plan and what can be done with it, on its card and on its page. */
export function PlanState({ p, o, short }: { p: PlanView; o: Overview; short?: boolean }) {
  const t = useT('bkp');
  const go = useGo();
  const [more, setMore] = useState(false);
  const run = useBackUp();
  const test = useTestNow();
  const known = useExpected();
  const pause = useAction<{ plan: string; paused: boolean }, PlanOut>('backups.plan.set', {
    invalidate: 'backups.overview', done: (_, i) => t(i.paused ? 'pause.done' : 'pause.over', { name: p.name }), undo: (_, i) => ({ action: 'backups.plan.set', input: { ...i, paused: !i.paused } }),
  });
  const begin = () => void run.go({ plan: p.id });
  const reasons = useReasons()(p, o.targets, begin, () => void test.run({ plan: p.id }), () => void known.run({ plan: p.id, on: false }));
  return (
    <div className="relative z-1 flex flex-col gap-3">
      <p>{p.lastTest?.ok ? t('works', { date: format.date(p.lastTest.at) }) : t('worksNot')}</p>
      {reasons.length > 0 && (
        <ul className="flex flex-col gap-2">{reasons.map((r) => (
          <li key={r.id}><Notice tone={r.danger ? 'danger' : 'warning'} action={r.act}>{r.text}</Notice></li>
        ))}</ul>
      )}
      {run.fault && <FaultNotice fault={run.fault} />}
      <KeyValue items={[
        { label: t('plan.last'), value: p.lastGood ? <LinkButton onClick={() => go({ copy: p.lastGood!.id })}><Time at={p.lastGood.at} /></LinkButton> : t('never') },
        { label: t('plan.next'), value: p.paused ? t('health.paused') : <Time at={p.nextAt} as="dateTime" /> },
        { label: t('plan.tested'), value: p.lastTest ? <>{t(p.lastTest.ok ? 'test.ok' : 'test.bad')} · <Time at={p.lastTest.at} /></> : t('never') },
        ...(short ? [] : [
          { label: t('plan.when'), value: whenWords(t, p) },
          { label: t('plan.where'), value: p.targets.map((x) => targetName(t, o.targets, x)).join(', ') },
        ]),
      ]} />
      <div className="flex flex-wrap gap-2">
        {can('backups.run') && <Button variant={short ? 'normal' : 'primary'} icon={Upload} busy={run.busy} disabledReason={o.running && !run.busy ? t('run.other') : undefined} onClick={begin}>{t('run.now')}</Button>}
        {!short && can('backups.run') && <Button onClick={() => setMore(true)}>{t('run.note')}</Button>}
        {can('backups.manage') && <Button icon={FlaskConical} busy={test.busy} disabledReason={p.copies ? undefined : t('test.noCopy')} onClick={() => test.run({ plan: p.id })}>{t('test.now')}</Button>}
        <Button icon={History} onClick={() => go({ tab: 'copies', plan: p.id })}>{t('plan.copies', { count: p.copies })}</Button>
        {short ? <Button icon={Settings2} onClick={() => go({ plan: p.id })}>{t('plan.open')}</Button>
          : can('backups.manage') && <Button icon={p.paused ? Play : Pause} busy={pause.busy} onClick={() => pause.run({ plan: p.id, paused: !p.paused })}>{t(p.paused ? 'pause.end' : 'pause.go')}</Button>}
      </div>
      {more && <RunDialog o={o} plan={p.id} onClose={() => setMore(false)} />}
    </div>
  );
}

/** A backup outside of the timetable, for example before a risky change. */
export function RunDialog({ o, plan, onClose }: { o: Overview; plan?: string; onClose: () => void }) {
  const t = useT('bkp');
  const [what, setWhat] = useState(`plan ${plan ?? o.plans[0]?.id ?? ''}`);
  const [note, setNote] = useState('');
  const [until, setUntil] = useState('');
  const run = useBackUp();
  const projects = useProjects(o);
  const [kind, id] = what.split(' ') as ['plan' | 'project', string];
  return (
    <Dialog open onClose={onClose} title={t('run.title')} description={run.job ? undefined : t('run.body')}>
      {run.job ? <div className="flex flex-col gap-4"><JobProgress job={run.job} /><p className="text-soft">{t('run.close')}</p></div> : (
        <Form submit={t('run.now')} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={() => run.go({ [kind]: id, ...(note.trim() && { note: note.trim() }), ...(until && { until }) })}>
          <Field label={t('run.what')} required><Select value={what} onChange={setWhat} options={[...o.plans.map((p) => ({ value: `plan ${p.id}`, label: t('run.plan', { name: p.name }) })), ...projects.map((p) => ({ value: `project ${p.id}`, label: t('run.project', { name: p.name }) }))]} /></Field>
          <Field label={t('run.why')} hint={t('run.whyHint')}><TextInput value={note} onChange={setNote} maxLength={200} /></Field>
          <Field label={t('run.until')} hint={t(kind === 'plan' ? 'run.untilHint' : 'run.untilProject')}><TextInput type="date" value={until} onChange={setUntil} /></Field>
        </Form>
      )}
    </Dialog>
  );
}
