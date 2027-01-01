import { ArrowLeft } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { useCan, useRun, useWindow, useWish, wish, toFault, type Fault } from '@/sdk';
import { Checkbox, CodeBlock, Combobox, Dialog, Empty, Field, Form, IconButton, JobProgress, Notice, Page, Segmented, TextInput, Toolbar, View } from '@/ui';
import { Reason } from './Act.tsx';
import { Judgement, useJudgement } from './Judgement.tsx';
import { Findings } from './parts.tsx';
import { emptyPlan, ImageHints, nameOf, PlanFields, volumeFor } from './PlanForm.tsx';
import type { EngineState, Finding, ImageFacts, Plan, RemovedOne, Row } from './types.ts';

interface Input { engine: string; plan: Plan; project?: string; reason?: string; lose?: boolean; unlimited?: boolean }

/** Asks an administrator for the reason, when the guard does. */
export function GuardReason({ fault, name, verb, onClose, go }: { fault: Fault; name: string; verb: string; onClose: () => void; go: (reason: string) => void }) {
  const t = useT('ctr');
  const [reason, setReason] = useState('');
  return (
    <Dialog open onClose={onClose} title={t('guard.asks', { name })} description={t('guard.asksBody')}>
      <Findings list={(fault.data?.['findings'] ?? []) as Finding[]} />
      <Form submit={verb} cancel={t('guard.leave')} onCancel={onClose} onSubmit={() => go(reason.trim())}><Reason value={reason} onChange={setReason} /></Form>
    </Dialog>
  );
}

/** The refusal or failure of a job with its last lines. */
export function JobFault({ fault, container, onLog }: { fault: Fault; container?: string; onLog?: (id: string) => void }) {
  const t = useT('ctr');
  const d = fault.data ?? {};
  const id = typeof d['container'] === 'string' ? d['container'] : container;
  const block = (key: string, label: string) => (Array.isArray(d[key]) && (d[key] as string[]).length ? <div className="mt-2 text-ink"><CodeBlock text={(d[key] as string[]).join('\n')} label={label} wrap maxHeight="12rem" /></div> : null);
  return (
    <Notice tone="danger" title={fault.message} action={id && onLog ? { label: t('job.log'), run: () => onLog(id) } : undefined}>
      {typeof d['cause'] === 'string' && <p>{t(`cause.${d['cause'] as 'memory'}`)}</p>}
      <p>{fault.next}</p>
      {block('lines', t('job.lines'))}
      {block('oldLines', t('job.oldLines'))}
      {fault.detail && !d['lines'] && <div className="mt-2 text-ink"><CodeBlock text={fault.detail} label={t('job.words')} wrap maxHeight="8rem" /></div>}
    </Notice>
  );
}

/** One page to create a container. What the image says fills it in; the guard answers while it is filled in. */
export function Create({ engines, rows, back }: { engines: EngineState[]; rows: Row[]; back: () => void }) {
  const t = useT('ctr');
  const { params } = useWindow();
  // Settings of a removed container are asked for again: an address is no place for them.
  const again = String(params.again ?? '');
  const old = useWish<RemovedOne[]>('containers.removed', {}, { enabled: !!again });
  if (again && !old.data) return <View state={old} skeleton="text">{() => null}</View>;
  const first = old.data?.find((r) => r.id === again)?.plan;
  return again && !first ? <Empty title={t('removed.over')} body={t('removed.overBody')} action={{ label: t('back'), run: back }} /> : <Filled engines={engines} rows={rows} back={back} first={first} />;
}

function Filled({ engines, rows, back, first }: { engines: EngineState[]; rows: Row[]; back: () => void; first?: Plan }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const full = engines.filter((e) => e.use === 'full');
  const [engine, setEngine] = useState(String(params.engine ?? full[0]?.kind ?? 'docker'));
  const [project, setProject] = useState(String(params.project ?? ''));
  const [plan, setPlan] = useState<Plan>(() => first ?? { ...emptyPlan(), image: String(params.image ?? '') });
  const [named, setNamed] = useState(!!first);
  const set = (more: Partial<Plan>) => setPlan((p) => ({ ...p, ...more }));
  const [facts, setFacts] = useState<ImageFacts>();
  const [imageFault, setImageFault] = useState<Fault | null>(null);
  const [lose, setLose] = useState(false);
  const [unlimited, setUnlimited] = useState(false);
  const may = useCan('projects.read');
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list', {}, { enabled: may });
  const list = projects.data?.projects ?? [];
  const input: Input = { engine, plan, ...(project && { project }), ...(lose && { lose }), ...(unlimited && { unlimited }) };
  const judged = useJudgement({ engine, plan, project: project || undefined }, full.length > 0);
  const run = useRun<Input, { id: string }>('containers.create', (o) => setParams({ view: undefined, again: undefined, image: undefined, container: o.id, tab: undefined }), () => ({ title: t('create.askTitle', { name: plan.name }), body: t('create.askBody'), verb: t('create.askVerb', { name: plan.name }), keep: t('guard.leave') }));
  const { go, fault } = run;

  // The image is asked about a moment after the last key; what it says fills only what is still empty.
  useEffect(() => {
    const image = plan.image.trim();
    setImageFault(null);
    if (!image) return setFacts(undefined);
    let over = false;
    const x = setTimeout(() => void wish<ImageFacts>('containers.describe', { engine, image, ...(project && { project }) }).then((f) => {
      if (over) return;
      setFacts(f);
      setPlan((p) => ({
        ...p, name: named || p.name ? p.name : nameOf(image),
        ports: p.ports.length ? p.ports : f.ports,
        mounts: p.mounts.length ? p.mounts : f.folders.map((d) => volumeFor(p.name || nameOf(image), d)),
        variables: p.variables.length ? p.variables : f.variables.filter((v) => v.value === '' || v.secret),
      }));
    }, (e: unknown) => { if (!over) { setFacts(undefined); setImageFault(toFault(e)); } }), 500);
    return () => { over = true; clearTimeout(x); };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- only another image or engine is a new question
  }, [plan.image, engine, project]);

  const names = [...new Set(rows.map((r) => r.image))].sort();
  const free = String(fault?.data?.['free'] ?? (judged.data?.taken ? judged.data.free : '') ?? '');
  const asks = fault?.code === 'CTR-GUARD-ASKS';
  const handled = asks || fault?.code === 'CTR-NO-LIMIT' || fault?.code === 'CTR-05-E2';
  return (
    <Page toolbar={<Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('back')} onClick={back} /><h2 className="font-semibold">{t('create.title')}</h2></Toolbar>}>
      <div className="mx-auto max-w-3xl p-(--pad)">
        {full.length === 0 ? <Notice tone="warning" title={t('create.noEngine')}>{t('create.noEngineBody')}</Notice> : (
          <Form submit={t('create.do')} busy={run.busy} fault={handled || (fault && fault.data?.['container']) ? null : fault} onCancel={back} disabledReason={judged.data?.verdict === 'refused' ? t('judge.refused') : undefined} onSubmit={() => void go(input)}>
            {full.length > 1 && <Segmented label={t('create.engine')} value={engine} onChange={setEngine} options={full.map((e) => ({ value: e.kind, label: e.name }))} />}
            <Field label={t('col.image')} hint={t('create.imageHint')} required><Combobox mono autoFocus value={plan.image} onChange={(image) => set({ image })} options={names.map((n) => ({ value: n, label: n }))} /></Field>
            <ImageHints plan={plan} image={facts} set={set} />
            {imageFault && <Notice tone="warning" title={imageFault.message}>{imageFault.next}</Notice>}
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={t('col.name')} required hint={t('create.nameHint')}><TextInput mono value={plan.name} onChange={(name) => { setNamed(true); set({ name }); }} /></Field>
              {list.length > 0 && <Field label={t('project')} hint={t('create.projectHint')}><Combobox strict value={project} onChange={setProject} options={[{ value: '', label: t('create.noProject') }, ...list.map((p) => ({ value: p.id, label: p.name }))]} /></Field>}
            </div>
            {free && <Notice tone="warning" title={t('create.taken', { name: plan.name })} action={{ label: t('create.useName', { name: free }), run: () => set({ name: free }) }} />}
            <PlanFields plan={plan} set={set} image={facts} project={project || undefined} />
            {plan.memory === 0 && (judged.data?.small || fault?.code === 'CTR-NO-LIMIT') && <Notice tone="warning" title={t('create.small')}><Checkbox checked={unlimited} onChange={setUnlimited} label={t('create.unlimited')} /></Notice>}
            <Judgement state={judged} plan={plan} set={set} />
            {!!judged.data?.lost.length && <Checkbox checked={lose} onChange={setLose} label={t('create.lose')} />}
            {fault?.code === 'CTR-05-E2' && !judged.data?.lost.length && (
              <Notice tone="warning" title={fault.message} action={{ label: t('form.lostVolume', { count: ((fault.data?.['folders'] ?? []) as string[]).length }), run: () => { set({ mounts: [...plan.mounts, ...((fault.data?.['folders'] ?? []) as string[]).map((f) => volumeFor(plan.name, f))] }); run.clear(); } }}>
                <p>{fault.next}</p><Checkbox checked={lose} onChange={setLose} label={t('create.lose')} />
              </Notice>
            )}
            {fault && !!fault.data?.['container'] && <JobFault fault={fault} onLog={(id) => setParams({ view: undefined, container: id, tab: 'logs', from: 'start' })} />}
            {run.job && <JobProgress job={run.job} />}
          </Form>
        )}
      </div>
      {asks && <GuardReason fault={fault!} name={plan.name} verb={t('create.askVerb', { name: plan.name })} onClose={run.clear} go={(reason) => void go({ ...input, reason })} />}
    </Page>
  );
}

