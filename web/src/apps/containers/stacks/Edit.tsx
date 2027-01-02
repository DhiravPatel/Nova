import { Plus, Trash2, WandSparkles } from 'lucide-react';
import { lazy, Suspense, useEffect, useMemo, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { invalidate, toFault, useCan, useRun, useUnsaved, useWish, wish, type Fault } from '@/sdk';
import { Button, Checkbox, Combobox, Disclosure, Field, FileButton, Form, IconButton, JobProgress, LinkButton, List, Notice, PasswordInput, Section, Segmented, Select, Skeleton, TextInput } from '@/ui';
import { GuardReason } from '../Create.tsx';
import { Findings } from '../parts.tsx';
import type { EngineState } from '../types.ts';
import type { FileEditorHandle } from './FileEditor.tsx';
import { DoneView, FilesDiff, PlanView } from './parts.tsx';
import type { Applied, Checked, File, FromProject, Issue, PartDone, StackDetail, Variable, Wish } from './types.ts';

const FileEditor = lazy(() => import('./FileEditor.tsx'));
const first = 'services:\n  web:\n    image: nginx:1.29\n    ports:\n      - "8080:80"\n';
const looksSecret = /pass|secret|token|key|credential|salt/i;
const nameRule = /^[a-z0-9][a-z0-9_-]{0,62}$/;
type Typed = Record<string, { value: string; secret: boolean }>;

/** 32 letters and digits, without signs that files and addresses give a meaning. */
export function invent(): string {
  const signs = 'abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789';
  let out = '';
  while (out.length < 32) for (const n of crypto.getRandomValues(new Uint8Array(48))) if (n < signs.length * 4 && out.length < 32) out += signs[n % signs.length];
  return out;
}

/** Files that were written into a project under version control, so that a commit is suggested. */
export interface Wrote { project: string; files: string[] }

/** The files of a stack, what they mean, and the way to carry them out. `old` is missing for a new one. */
export function Edit({ old, engines, take, done, back }: { old?: StackDetail; engines: EngineState[]; take?: { name: string; engine: string }; done: (name: string, engine: string, wrote?: Wrote) => void; back: () => void }) {
  const t = useT('ctr');
  const [engine, setEngine] = useState(old?.engine ?? take?.engine ?? engines[0]?.kind ?? 'docker');
  const [name, setName] = useState(old?.name ?? take?.name ?? '');
  const [project, setProject] = useState(old?.project ?? '');
  const [env, setEnv] = useState(old?.env || 'development');
  const [folder, setFolder] = useState(old?.project ? old.folder ?? '' : '');
  // What the person began with. Somebody else may carry out something meanwhile, and no text is lost by that.
  const [from, setFrom] = useState(old);
  const [files, setFiles] = useState<File[]>(old?.current.files ?? [{ name: 'compose.yaml', text: take ? '' : first }]);
  const [at, setAt] = useState(0);
  const [profiles, setProfiles] = useState<string[]>(old?.current.profiles ?? []);
  const [typed, setTyped] = useState<Typed>({});
  const [how, setHow] = useState({ pull: false, orphans: false, all: false, adopt: false, byHand: false, write: false });
  const [base, setBase] = useState(old?.version ?? 0);
  const [checked, setChecked] = useState<Checked>();
  const [checkFault, setCheckFault] = useState<Fault | null>(null);
  const [checking, setChecking] = useState(false);
  const [asking, setAsking] = useState(false);
  const editor = useRef<FileEditorHandle>(null);
  const wanted = useRef(0);
  const may = useCan('projects.read');
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list', {}, { enabled: may && !old });
  const list = projects.data?.projects ?? [];
  const file = files[Math.min(at, files.length - 1)]!;
  const good = nameRule.test(name) && !name.startsWith('nova-');

  const input = useMemo((): Wish => {
    const pick = (secret: boolean) => Object.fromEntries(Object.entries(typed).filter(([, v]) => v.secret === secret && v.value !== '').map(([k, v]) => [k, v.value]));
    return { engine, name, ...(project && { project }), ...(project && { env }), ...(old?.title && { title: old.title }), ...(project && folder && { folder }), files, profiles, values: pick(false), secrets: pick(true), base, ...how };
  }, [engine, name, project, env, old?.title, folder, files, profiles, typed, base, how]);

  // Checked a moment after the last key. Only the answer to the newest question counts.
  useEffect(() => {
    if (!good || files.every((f) => !f.text.trim())) return setChecked(undefined);
    const n = ++wanted.current;
    setChecking(true);
    const x = setTimeout(() => void wish<Checked>('stacks.check', input).then(
      (c) => { if (n === wanted.current) { setChecked(c); setCheckFault(null); setChecking(false); } },
      (e: unknown) => { if (n === wanted.current) { setChecked(undefined); setCheckFault(toFault(e)); setChecking(false); } },
    ), 500);
    return () => clearTimeout(x);
  }, [input, good, files]);

  const dirty = files !== from?.current.files && (!!old || files[0]!.text !== first) || Object.keys(typed).length > 0;
  const words = () => ({ title: t(old ? 'stacks.askUpdate' : 'stacks.askNew', { name }), body: t(old ? 'stacks.askUpdateBody' : 'stacks.askNewBody'), verb: t(old ? 'stacks.updateName' : 'stacks.startName', { name }), keep: t('stacks.leave') });
  const over = (o: Applied) => done(name, engine, o.repository && o.written?.length && project ? { project, files: o.written } : undefined);
  const safe = useRun<Wish, Applied>('stacks.apply', over, words);
  const risky = useRun<Wish, Applied>('stacks.apply.risky', over, () => ({ ...words(), body: t('stacks.askRisky') }));
  const plan = checked?.plan;
  const run = plan?.critical || risky.fault || risky.busy ? risky : safe;
  const { fault } = run;
  useUnsaved(dirty && !run.busy ? { name: t('stacks.unsaved', { name: name || t('stacks.new') }) } : null);
  const clear = () => { safe.clear(); risky.clear(); };
  const go = (reason?: string) => { clear(); void (plan?.critical ? risky : safe).go({ ...input, ...(reason && { reason, mark: plan?.mark }) }); };

  // A stack of which only some parts run is a version too, and the next attempt goes on from there.
  const partly = fault?.code === 'CTR-21-E3' ? Number(fault.data?.['version'] ?? 0) : 0;
  useEffect(() => { if (partly) setBase(partly); }, [partly]);
  const newer = !!old && old.version > base && !run.busy && !partly;
  // Who has typed nothing simply gets the newest text.
  useEffect(() => {
    if (!newer || dirty) return;
    setFrom(old); setBase(old.version); setFiles(old.current.files ?? []); setProfiles(old.current.profiles); setAt(0);
  }, [newer, dirty, old]);

  const wrong = (checked?.issues ?? []).filter((i) => !i.hint);
  const empty = (checked?.variables ?? []).filter((v) => v.missing);
  const byHand = plan?.parts.filter((p) => p.byHand) ?? [];
  const orphans = plan?.parts.filter((p) => p.action === 'orphan' || (p.action === 'remove' && how.orphans)) ?? [];
  const stop = !good ? t('stacks.nameFirst') : wrong.length ? t('stacks.issuesFirst', { count: wrong.length }) : empty.length ? t('stacks.valuesFirst', { names: empty.map((v) => v.name).join(', '), count: empty.length })
    : plan?.verdict === 'refused' ? t('judge.refused') : plan?.taken.length ? t('stacks.takenFirst') : plan?.adopt && !how.adopt ? t('stacks.adoptFirst') : byHand.length && !how.byHand ? t('stacks.byHandFirst') : checkFault ? checkFault.message : undefined;
  const put = (i: number, more: Partial<File>) => setFiles((l) => l.map((f, k) => (k === i ? { ...f, ...more } : f)));
  const show = (i: Issue) => { const k = files.findIndex((f) => f.name === i.file); if (k >= 0) setAt(k); setTimeout(() => editor.current?.goTo(i.line), 0); };
  const failed = (fault?.data?.['parts'] ?? []) as PartDone[];

  return (
    <div className="mx-auto max-w-4xl p-(--pad)">
      <Form submit={t(old ? 'stacks.update' : 'stacks.start')} busy={run.busy} onCancel={back} disabledReason={stop} fault={fault && !['CTR-22-E1', 'CTR-GUARD-ASKS', 'CTR-21-E3'].includes(fault.code) ? fault : null}
        onSubmit={() => { if (plan?.verdict === 'asks') setAsking(true); else go(); }}>
        {!old && (
          <>
            {engines.length > 1 && !take && <Segmented label={t('create.engine')} value={engine} onChange={setEngine} options={engines.map((e) => ({ value: e.kind, label: e.name }))} />}
            <div className="grid gap-4 sm:grid-cols-2">
              <Field label={t('stacks.name')} required hint={t('stacks.nameHint')} check={() => (name && !good ? t('stacks.nameWrong') : null)}>{take ? <TextInput mono readOnly value={name} onChange={setName} /> : <TextInput mono autoFocus value={name} onChange={setName} />}</Field>
              {list.length > 0 && <Field label={t('project')} hint={t('stacks.projectHint')}><Combobox strict value={project} onChange={setProject} options={[{ value: '', label: t('create.noProject') }, ...list.map((p) => ({ value: p.id, label: p.name }))]} /></Field>}
            </div>
          </>
        )}
        {project && <Field label={t('stacks.env')} hint={t('stacks.envHint')}><Select value={env} onChange={setEnv} options={(['development', 'test', 'production'] as const).map((v) => ({ value: v as string, label: t(`stacks.envs.${v}`) }))} /></Field>}
        {project && <OfProject project={project} folder={folder} files={files} write={how.write} setWrite={(write) => setHow((h) => ({ ...h, write }))} take={(f, l) => { setFolder(f); setFiles(l); setAt(0); }} />}
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-end gap-2">
            {files.length > 1 && <Segmented label={t('stacks.files')} value={String(at)} onChange={(v) => setAt(Number(v))} options={files.map((f, i) => ({ value: String(i), label: f.name }))} />}
            <div className="flex-1" />
            <FileButton variant="quiet" accept=".yaml,.yml" onFiles={(l) => void l[0]!.text().then((text) => put(at, { text }))}>{t('stacks.load')}</FileButton>
            <Button variant="quiet" icon={Plus} onClick={() => { setFiles((l) => [...l, { name: free(l), text: '' }]); setAt(files.length); }}>{t('stacks.addFile')}</Button>
            {files.length > 1 && <IconButton icon={Trash2} label={t('stacks.dropFile', { name: file.name })} onClick={() => { setFiles((l) => l.filter((_, i) => i !== at)); setAt(0); }} />}
          </div>
          {files.length > 1 && <p className="text-small text-soft">{t('stacks.filesHint')}</p>}
          <Suspense fallback={<Skeleton />}><FileEditor key={at} ref={editor} value={file.text} onChange={(text) => put(at, { text })} issues={(checked?.issues ?? []).filter((i) => i.file === file.name)} label={t('stacks.fileOf', { name: file.name })} /></Suspense>
          <p aria-live="polite" className="text-small text-soft">{checking ? t('stacks.checking') : checked && !wrong.length ? t('stacks.readable', { count: checked.services.length }) : ''}</p>
        </div>
        {checkFault && <Notice tone="danger" title={checkFault.message}>{checkFault.next}</Notice>}
        {!!checked?.issues.length && <Issues list={checked.issues} many={files.length > 1} show={show} fix={(i) => put(files.findIndex((f) => f.name === i.file), { text: swap(files.find((f) => f.name === i.file)?.text ?? '', i) })} />}
        {!!checked?.profiles.length && (
          <fieldset className="flex flex-col gap-1"><legend className="mb-1 font-semibold">{t('stacks.profiles')}</legend>
            {checked.profiles.map((p) => <Checkbox key={p} checked={profiles.includes(p)} onChange={(on) => setProfiles((l) => (on ? [...l, p] : l.filter((x) => x !== p)))} label={p} />)}
          </fieldset>
        )}
        {!!checked?.variables.length && <Variables list={checked.variables} typed={typed} set={setTyped} plain={old?.current.values ?? {}} secrets={old?.secrets ?? []} />}
        {plan && (
          <Section title={t('stacks.plan')} description={t('stacks.planBody')}>
            <div className="flex flex-col gap-3">
              <PlanView plan={plan} />
              {plan.taken.length > 0 && <Notice tone="danger" title={t('stacks.taken')}>{t('stacks.takenBody', { names: plan.taken.join(', ') })}</Notice>}
              {plan.adopt && <Notice tone="warning" title={t('stacks.adopt')}><p>{t('stacks.adoptBody')}</p><Checkbox checked={how.adopt} onChange={(adopt) => setHow((h) => ({ ...h, adopt }))} label={t('stacks.adoptYes')} /></Notice>}
              {byHand.length > 0 && <Notice tone="warning" title={t('stacks.byHandTitle', { names: byHand.map((p) => p.service).join(', ') })}><p>{t('stacks.byHandBody')}</p><Checkbox checked={how.byHand} onChange={(v) => setHow((h) => ({ ...h, byHand: v }))} label={t('stacks.byHandYes')} /></Notice>}
              {plan.verdict && <Notice tone={plan.verdict === 'refused' ? 'danger' : 'warning'} title={t(`judge.${plan.verdict}`)}>{t(`judge.${plan.verdict}Body`)}</Notice>}
              {plan.verdict && <Findings list={plan.parts.flatMap((p) => p.findings).filter((f) => f.others === 'refused' || f.critical)} />}
              {orphans.length > 0 && <Checkbox checked={how.orphans} onChange={(v) => setHow((h) => ({ ...h, orphans: v }))} label={t('stacks.orphans', { names: orphans.map((p) => p.service).join(', ') })} hint={t('stacks.orphansHint')} />}
              <Checkbox checked={how.pull} onChange={(pull) => setHow((h) => ({ ...h, pull }))} label={t('stacks.pull')} hint={t('stacks.pullHint')} />
              {old && <Checkbox checked={how.all} onChange={(all) => setHow((h) => ({ ...h, all }))} label={t('stacks.all')} hint={t('stacks.allHint')} />}
            </div>
          </Section>
        )}
        {(fault?.code === 'CTR-22-E1' || (newer && dirty)) && <Stale title={fault?.code === 'CTR-22-E1' ? fault.message : t('stacks.stale', { by: old?.by ?? 'NOVA' })} engine={engine} name={name} mine={files} take={(n) => { setBase(n); clear(); }} />}
        {fault?.code === 'CTR-21-E3' && <Notice tone="danger" title={fault.message} action={{ label: t('stacks.open'), run: () => done(name, engine) }}><p>{fault.next}</p><div className="mt-2 text-ink"><DoneView parts={failed} /></div></Notice>}
        {run.job && <JobProgress job={run.job} />}
      </Form>
      {(asking || fault?.code === 'CTR-GUARD-ASKS') && (
        <GuardReason fault={fault?.code === 'CTR-GUARD-ASKS' ? fault : { code: 'CTR-GUARD-ASKS', message: '', data: { findings: plan?.parts.flatMap((p) => p.findings).filter((f) => f.others === 'refused' || f.critical) ?? [] } } as unknown as Fault}
          name={name} verb={t(old ? 'stacks.updateName' : 'stacks.startName', { name })} onClose={() => { setAsking(false); clear(); }} go={(reason) => { setAsking(false); go(reason); }} />
      )}
    </div>
  );
}

/** The files that lie in the folder of the project, and whether they are kept the same. */
function OfProject({ project, folder, files, write, setWrite, take }: { project: string; folder: string; files: File[]; write: boolean; setWrite: (on: boolean) => void; take: (folder: string, files: File[]) => void }) {
  const t = useT('ctr');
  const { data } = useWish<FromProject>('stacks.files', { project });
  const other = data?.folders.filter((d) => d.folder !== folder || d.files.length !== files.length || d.files.some((f, i) => f.name !== files[i]!.name || f.text !== files[i]!.text)) ?? [];
  if (!data || (!other.length && !data.writable)) return null;
  const where = (d: string) => (d ? `${d}/` : '');
  return (
    <div className="flex flex-col gap-2">
      {other.length > 0 && (
        <Notice title={t('stacks.inProject')}>
          <p>{t('stacks.inProjectBody')}</p>
          <ul className="mt-2 flex flex-col gap-2">
            {other.map((d) => <li key={d.folder} className="flex flex-wrap items-center gap-2"><Button small onClick={() => take(d.folder, d.files)}>{t('stacks.useFile', { names: d.files.map((f) => where(d.folder) + f.name).join(', ') })}</Button>{d.more.length > 0 && <span className="text-small text-soft">{t('stacks.moreFiles', { names: d.more.join(', ') })}</span>}</li>)}
          </ul>
        </Notice>
      )}
      {data.writable && <Checkbox checked={write} onChange={setWrite} label={t('stacks.write')} hint={t('stacks.writeHint', { names: files.map((f) => where(folder) + f.name).join(', ') })} />}
    </div>
  );
}

const free = (l: File[]) => { for (let i = 1; ; i++) { const n = i === 1 ? 'compose.override.yaml' : `compose.${i}.yaml`; if (!l.some((f) => f.name === n)) return n; } };

/** Puts the word that was probably meant into its line. */
export function swap(text: string, i: Issue): string {
  if (!i.word || !i.suggest) return text;
  return text.split('\n').map((l, n) => (n === i.line - 1 ? l.replace(i.word!, () => i.suggest!) : l)).join('\n');
}

function Issues({ list, many, show, fix }: { list: Issue[]; many: boolean; show: (i: Issue) => void; fix: (i: Issue) => void }) {
  const t = useT('ctr');
  return (
    <List label={t('stacks.issues')} items={list} itemKey={(i) => `${i.file} ${i.line} ${i.column} ${i.code} ${i.word}`} render={(i) => (
      <div className="flex flex-col gap-0.5">
        <p className={i.hint ? '' : 'text-danger'}>
          {i.line > 0 && <><LinkButton onClick={() => show(i)}>{many ? t('stacks.lineIn', { line: i.line, file: i.file }) : t('stacks.lineNo', { line: i.line })}</LinkButton>{' '}</>}
          {i.hint && <span className="text-soft">{t('stacks.hint')} </span>}{i.message}
        </p>
        {i.next && <p className="text-small text-soft">{i.next}</p>}
        {i.word && i.suggest && <div><Button small onClick={() => fix(i)}>{t('stacks.useWord', { word: i.suggest })}</Button></div>}
      </div>
    )} />
  );
}

function Variables({ list, typed, set, plain, secrets }: { list: Variable[]; typed: Typed; set: (f: (t: Typed) => Typed) => void; plain: Record<string, string>; secrets: string[] }) {
  const t = useT('ctr');
  const names = [...new Map(list.map((v) => [v.name, v])).values()];
  // A field stays where it is while it is filled in.
  const asked = useRef(new Set<string>());
  for (const v of names) if (v.missing) asked.current.add(v.name);
  const now = names.filter((v) => asked.current.has(v.name));
  const more = names.filter((v) => !asked.current.has(v.name));
  const one = (v: Variable) => {
    const value = typed[v.name]?.value ?? '';
    const secret = typed[v.name]?.secret ?? (secrets.includes(v.name) || v.secret || looksSecret.test(v.name));
    const put = (m: Partial<Typed[string]>) => set((x) => ({ ...x, [v.name]: { value, secret, ...m } }));
    const kept = secrets.includes(v.name) ? t('stacks.keptSecret') : plain[v.name] !== undefined ? t('stacks.keptValue', { value: plain[v.name]! }) : v.missing ? undefined : t('stacks.fromElse');
    return (
      <div key={v.name} className="flex flex-col gap-1">
        <Field label={v.name} required={v.missing} hint={v.hint || kept}>
          {secret ? <PasswordInput autoComplete="off" value={value} onChange={(x) => put({ value: x })} /> : <TextInput mono value={value} onChange={(x) => put({ value: x })} />}
        </Field>
        <div className="flex flex-wrap items-center gap-3">
          <Checkbox checked={secret} onChange={(on) => put({ secret: on })} label={t('stacks.asSecret', { name: v.name })} />
          {secret && <Button small icon={WandSparkles} aria-label={t('stacks.inventFor', { name: v.name })} onClick={() => put({ value: invent(), secret: true })}>{t('stacks.invent')}</Button>}
        </div>
      </div>
    );
  };
  return (
    <Section title={t('stacks.variables')} description={t('stacks.variablesBody')}>
      <div className="flex flex-col gap-4">
        {now.map(one)}
        {more.length > 0 && <Disclosure title={t('stacks.moreVariables', { count: more.length })}><div className="flex flex-col gap-4">{more.map(one)}</div></Disclosure>}
      </div>
    </Section>
  );
}

/** Somebody else was faster: both files beside each other, and a decision. */
function Stale({ title, engine, name, mine, take }: { title: string; engine: string; name: string; mine: File[]; take: (version: number) => void }) {
  const t = useT('ctr');
  const now = useWish<StackDetail>('stacks.get', { engine, name });
  // The version that is known here is the very one that is too old.
  useEffect(() => invalidate('stacks.get'), []);
  return (
    <Notice tone="warning" title={title}>
      <p>{t('stacks.staleBody')}</p>
      {now.data && <div className="my-2 text-ink"><FilesDiff before={now.data.current.files ?? []} after={mine} /></div>}
      {now.data && <Button small onClick={() => take(now.data!.version)}>{t('stacks.mine')}</Button>}
    </Notice>
  );
}
