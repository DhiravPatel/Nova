import { ArrowLeft } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { canOpenObject, openObject, useRun, useWindow, useWish } from '@/sdk';
import { Checkbox, Choice, Code, Combobox, Field, Form, IconButton, JobProgress, Notice, Page, Section, Time, Toolbar, View } from '@/ui';
import { GuardReason, JobFault } from './Create.tsx';
import { Diffs, Judgement, useJudgement } from './Judgement.tsx';
import { ImageHints, PlanFields, volumeFor } from './PlanForm.tsx';
import type { Changed, Kept, Plan, PlanOut, Ref } from './types.ts';

interface Input extends Ref { plan: Plan; ifFails: string; reason?: string; lose?: boolean }

/** Changes settings that an engine fixes at creation: a new container takes the place of the old one. */
export function Change({ which, back }: { which: Ref; back: () => void }) {
  const t = useT('ctr');
  // Fresh for each opening, but never replaced below the hands of somebody who fills it in.
  const state = useWish<PlanOut>('containers.plan', which, { keep: true });
  const [first, setFirst] = useState<PlanOut>();
  if (state.data && !first && !state.refreshing) setFirst(state.data);
  return (
    <Page toolbar={<Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('change.back')} onClick={back} /><h2 className="min-w-0 truncate font-semibold">{t('change.title', { name: which.name })}</h2></Toolbar>}>
      <View state={{ ...state, data: first }} skeleton="text">{(d) => <div className="mx-auto max-w-3xl p-(--pad)"><Body which={which} d={d} back={back} /></div>}</View>
    </Page>
  );
}

function Body({ which, d, back }: { which: Ref; d: PlanOut; back: () => void }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const [plan, setPlan] = useState<Plan>(() => (d.pending ? { ...d.plan, check: d.pending } : d.plan));
  const set = (more: Partial<Plan>) => setPlan((p) => ({ ...p, ...more }));
  const [ifFails, setIfFails] = useState<'back' | 'leave'>('back');
  const [lose, setLose] = useState(false);
  const judged = useJudgement({ engine: which.engine, id: which.id, plan, project: d.project }, true);
  const run = useRun<Input, Changed>('containers.change', (o) => setParams({ view: undefined, container: o.id, tab: undefined }), () => ({ title: t('change.askTitle', { name: which.name }), body: t('change.askBody'), verb: t('change.askVerb', { name: which.name }), keep: t('ask.keep') }));
  const { fault } = run;
  if (d.stack) {
    const project = { kind: 'project', id: d.stack.project, name: d.stack.project };
    return <Notice tone="warning" title={t('change.stack', { name: d.stack.project })} action={canOpenObject(project) ? { label: t('change.openProject'), run: () => openObject(project) } : undefined}><p>{t('change.stackBody', { service: d.stack.service })}</p>{d.stack.folder && <p><Code>{d.stack.folder}</Code></p>}</Notice>;
  }
  if (d.tool) return <Notice tone="warning" title={t('change.tool', { tool: d.tool })}>{t('change.toolBody')}</Notice>;
  const input: Input = { ...which, plan, ifFails, ...(lose && { lose }) };
  const inside = fault?.code === 'CTR-10-E2';
  const folders = ((fault?.data?.['folders'] ?? []) as string[]).filter((f) => !plan.mounts.some((m) => m.target === f));
  const asks = fault?.code === 'CTR-GUARD-ASKS';
  const diffs = judged.data?.diffs ?? [];
  return (
    <Form submit={t('change.do')} busy={run.busy} fault={null} onCancel={back} disabledReason={judged.data?.verdict === 'refused' ? t('judge.refused') : judged.data && !diffs.length ? t('change.same') : undefined} onSubmit={() => void run.go(input)}>
      <Notice title={t('change.how')}>{t(d.keepFor ? 'change.howBody' : 'change.howNoKeep', { hours: d.keepFor })}</Notice>
      {d.sharing.length > 0 && <Notice tone="warning" title={t('change.sharing', { names: d.sharing.join(', ') })} />}
      {d.pending && <Notice title={t('change.pending')} />}
      <Field label={t('col.image')} required><Combobox mono value={plan.image} onChange={(image) => set({ image })} options={[{ value: d.plan.image, label: d.plan.image }]} /></Field>
      <ImageHints plan={plan} image={plan.image === d.plan.image ? d.image : undefined} set={set} />
      <PlanFields plan={plan} set={set} image={d.image} project={d.project} now={d.plan.mounts} />
      <Section title={t('change.ifFails')}>
        <Choice label={t('change.ifFails')} value={ifFails} onChange={setIfFails} options={[{ value: 'back', label: t('change.putBack'), hint: t('change.putBackHint') }, { value: 'leave', label: t('change.leave'), hint: t('change.leaveHint') }]} />
      </Section>
      {diffs.length > 0 && <Section title={t('change.diffs')}><Diffs list={diffs} /></Section>}
      <Judgement state={judged} plan={plan} set={set} />
      {(inside || !!judged.data?.lost.length) && (
        <Notice tone="warning" title={inside ? fault.message : t('change.inside')} action={folders.length ? { label: t('change.keepFiles', { count: folders.length }), run: () => { set({ mounts: [...plan.mounts, ...folders.map((f) => ({ ...volumeFor(which.name, f), fill: true }))] }); run.clear(); } } : undefined}>
          {inside && <p>{fault.next}</p>}
          {folders.length > 0 && <p><Code>{folders.join(', ')}</Code></p>}
          <Checkbox checked={lose} onChange={setLose} label={t('change.lose')} />
        </Notice>
      )}
      {fault && !inside && !asks && <JobFault fault={fault} onLog={fault.data?.['container'] ? (id) => setParams({ view: undefined, container: id, tab: 'logs', from: 'start' }) : undefined} />}
      {run.job && <JobProgress job={run.job} />}
      {asks && <GuardReason fault={fault} name={which.name} verb={t('change.askVerb', { name: which.name })} onClose={run.clear} go={(reason) => void run.go({ ...input, reason })} />}
    </Form>
  );
}

/** The container before the last change, as long as it is kept. */
export function WayBack({ which, may }: { which: Ref; may: boolean }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const state = useWish<Kept[]>('containers.kept', { container: which.id }, { on: ['container.*'] });
  const run = useRun<Ref, Changed>('containers.change.back', (o) => setParams({ container: o.id, tab: undefined }), () => ({ title: t('kept.askTitle', { name: which.name }), body: t('kept.askBody'), verb: t('kept.askVerb', { name: which.name }), keep: t('kept.leave') }));
  const k = state.data?.find((x) => !x.trying);
  if (!k && !run.busy && !run.fault) return null;
  return (
    <div className="flex flex-col gap-2 px-(--pad) pt-(--pad)">
      {k && <Notice title={t('kept.title', { name: k.by })} action={may ? { label: t('kept.do'), run: () => void run.go(which) } : undefined}>
        <p>{t('kept.until')} <Time at={k.until} as="dateTime" /></p>
        <div className="mt-2 text-ink"><Diffs list={k.diffs} /></div>
      </Notice>}
      {run.job && <JobProgress job={run.job} />}
      {run.fault && <JobFault fault={run.fault} />}
    </div>
  );
}
