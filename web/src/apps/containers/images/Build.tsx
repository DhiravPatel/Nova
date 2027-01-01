import { ArrowLeft, Hammer } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { format, isCancelled, isOver, openApp, toFault, useJob, useWindow, useWish, wish, type Fault, type Job } from '@/sdk';
import { Checkbox, Combobox, Disclosure, Empty, Field, Form, IconButton, JobProgress, Notice, NumberInput, Page, Section, Select, State, StepLines, StepLog, TextInput, Toolbar, View } from '@/ui';
import { Scroll } from '../frame.tsx';
import type { BuildLook, Built } from './types.ts';

/** Builds an image from a project: always from a commit, so that it can be told later what is inside. */
export function Build({ back, engine, full }: { back: () => void; engine?: string; full: boolean }) {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const project = String(params.project ?? '');
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list', {});
  const look = useWish<BuildLook>('images.build.look', { project }, { enabled: !!project });
  const list = projects.data?.projects ?? [];
  const name = list.find((p) => p.id === project)?.name ?? '';
  return (
    <Page toolbar={<Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('images.back')} onClick={back} /><h2 className="font-semibold">{t('images.build')}</h2></Toolbar>}>
      <Scroll><div className="mx-auto flex max-w-3xl flex-col gap-4 p-(--pad)">
        {!full && engine && <Notice tone="warning" title={t('no.view')} />}
        {projects.data && !list.length ? <Empty icon={Hammer} title={t('build.noProject')} body={t('build.noProjectBody')} action={{ label: t('build.openProjects'), run: () => void openApp('projects') }} /> : (
          <Field label={t('project')} required hint={t('build.projectHint')}><Combobox strict value={project} onChange={(p) => setParams({ project: p || undefined })} options={list.map((p) => ({ value: p.id, label: p.name }))} /></Field>
        )}
        {project && full && <View state={look} skeleton="text">{(l) => (!l.repository ? <Notice tone="warning" title={t('build.noRepository')}>{t('build.noRepositoryBody')}</Notice> : <Wish key={project} look={l} engine={engine!} project={project} name={name} />)}</View>}
      </div></Scroll>
    </Page>
  );
}

const key = (f: { dir: string; file: string }) => `${f.dir}\n${f.file}`;

function Wish({ look, engine, project, name }: { look: BuildLook; engine: string; project: string; name: string }) {
  const t = useT('ctr');
  const [image, setImage] = useState(`${name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '') || 'app'}:1`);
  const [pick, setPick] = useState(look.files[0] ? key(look.files[0]) : 'other');
  const [dir, setDir] = useState('');
  const [file, setFile] = useState('Dockerfile');
  const [secrets, setSecrets] = useState<string[]>([]);
  const [target, setTarget] = useState('');
  const [memory, setMemory] = useState<number | null>(null);
  const [minutes, setMinutes] = useState<number | null>(null);
  const [fresh, setFresh] = useState(false);
  const [anyway, setAnyway] = useState(false);
  const [first, setFirst] = useState<Job>();
  const [fault, setFault] = useState<Fault | null>(null);
  const live = useJob(first?.id);
  const job = live ?? first;
  const busy = !!job && !isOver(job);
  const failed = job?.error ?? fault;
  const result = job && isOver(job) ? (job.result as Built | undefined) : undefined;
  const risky = failed?.code === 'CTR-13-E3' ? ((failed.data?.['files'] ?? []) as string[]) : [];
  const go = async () => {
    const at = pick === 'other' ? { dir: dir.trim(), file: file.trim() } : look.files.find((f) => key(f) === pick)!;
    setFault(null);
    setFirst(undefined);
    try {
      const out = await wish<Job & { job?: Job }>('images.build', { engine, project, name: image.trim(), ...at, ...(target.trim() && { target: target.trim() }), ...(secrets.length && { secrets }), ...(fresh && { fresh }), ...(anyway && { anyway }), ...(memory && { memoryMB: memory }), ...(minutes && { minutes }) }, { ask: { title: t('build.askTitle', { name: image }), verb: t('build.do'), keep: t('guard.leave') } });
      setFirst(out.job ?? out);
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) setFault(f);
    }
  };
  return (
    <>
      <p className="text-soft">{t('build.from', { branch: look.branch ?? '–', commit: (look.commit ?? '').slice(0, 8) })}</p>
      {look.unsent && <Notice tone="warning" title={t('build.unsent')}>{t('build.unsentBody')}</Notice>}
      <Form submit={t('build.do')} busy={busy} fault={failed && !risky.length ? failed : null} disabledReason={risky.length && !anyway ? t('build.secretsFirst') : undefined} onSubmit={() => void go()}>
        <Field label={t('build.name')} required hint={t('build.nameHint')}><TextInput mono value={image} onChange={setImage} /></Field>
        {look.files.length > 0 && <Field label={t('build.file')}><Select value={pick} onChange={setPick} options={[...look.files.map((f) => ({ value: key(f), label: [f.dir, f.file].filter((x) => x && x !== '.').join('/') })), { value: 'other', label: t('build.other') }]} /></Field>}
        {pick === 'other' && <div className="grid gap-4 sm:grid-cols-2"><Field label={t('build.dir')} hint={t('build.dirHint')}><TextInput mono value={dir} onChange={setDir} /></Field><Field label={t('build.fileName')} required><TextInput mono value={file} onChange={setFile} /></Field></div>}
        {look.secrets.length > 0 && (
          <fieldset className="flex flex-col gap-1"><legend className="font-semibold">{t('build.secrets')}</legend><p className="mb-1 text-small text-soft">{t('build.secretsHint')}</p>
            {look.secrets.map((s) => <Checkbox key={s} checked={secrets.includes(s)} onChange={(on) => setSecrets((l) => (on ? [...l, s] : l.filter((x) => x !== s)))} label={s} />)}
          </fieldset>
        )}
        <Disclosure title={t('build.more')}>
          <div className="flex flex-col gap-4">
            <Field label={t('build.target')} hint={t('build.targetHint')}><TextInput mono value={target} onChange={setTarget} /></Field>
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={t('build.memory')} hint={t('build.memoryHint')} check={() => (memory !== null && memory < 128 ? t('build.memoryWrong') : null)}><NumberInput value={memory} min={128} onChange={setMemory} unit="MB" /></Field>
              <Field label={t('build.minutes')} hint={t('build.minutesHint')} check={() => (minutes !== null && (minutes < 1 || minutes > 240) ? t('build.minutesWrong') : null)}><NumberInput value={minutes} min={1} max={240} onChange={setMinutes} /></Field>
            </div>
            <Checkbox checked={fresh} onChange={setFresh} label={t('build.fresh')} hint={t('build.freshHint')} />
          </div>
        </Disclosure>
        {risky.length > 0 && <Notice tone="danger" title={failed!.message}><p>{failed!.next}</p><p>{risky.join(', ')}</p><Checkbox checked={anyway} onChange={setAnyway} label={t('build.anyway')} /></Notice>}
        {job && busy && <JobProgress job={job} />}
      </Form>
      {result && <Result built={result} good={job!.state === 'succeeded'} engine={engine} />}
    </>
  );
}

/** The log by step. The step that failed is open. */
function Result({ built, good, engine }: { built: Built; good: boolean; engine: string }) {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const [own, setOwn] = useState<Map<string, boolean>>(new Map());
  const lines = useMemo(() => new StepLines(), []);
  useEffect(() => {
    lines.clear();
    lines.add(built.steps.flatMap((s) => s.lines.map((l) => ({ ...l, step: s.id }))).map((l, n) => ({ ...l, n: n + 1 })));
  }, [lines, built]);
  return (
    <>
      {good && <Notice tone="success" title={t('build.done', { name: built.name, size: format.bytes(built.size ?? 0) })} action={{ label: t('images.run'), run: () => setParams({ view: 'create', engine, image: built.name }) }}>{!!built.peakMB && t('build.peak', { size: format.bytes(built.peakMB * 2 ** 20, { binary: true }) })}</Notice>}
      {built.steps.length > 0 && (
        <Section title={t('build.log')}>
          <div className="h-96">
            <StepLog label={t('build.log')} lines={lines} onToggle={(id, open) => setOwn((m) => new Map(m).set(id, open))} steps={built.steps.map((s) => ({
              id: s.id, title: s.title || s.id, open: own.get(s.id) ?? (s.code !== 0 || !!s.why), note: s.cut ? t('build.cut') : undefined, state: <State tone={s.code || s.why ? 'danger' : 'success'}>{s.code || s.why ? t('build.failed') : t('build.took', { time: format.duration(s.ms) })}</State>,
            }))} />
          </div>
        </Section>
      )}
    </>
  );
}
