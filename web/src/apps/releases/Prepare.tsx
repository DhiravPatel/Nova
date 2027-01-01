import { ArrowLeft, GitBranch } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, invalidate, openApp, toFault, useAction, useWish, wish, notifyFault } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Choice as Choose, Disclosure, Empty, Field, Form, List, Notice, Page, Section, Segmented, Select, State, TextInput, Toolbar, View } from '@/ui';
import { CheckFields, CheckWords, PlanFields, PlanWords } from './Plan.tsx';
import type { App, Check, Choice, Database, Health, Looked, Plan, Step } from './types.ts';
import { has, openVariables, reads, ReleaseFault, styleName, useParams } from './work.tsx';

/** So close are two kinds that only the person can know (DEP-02-E1). */
const CLOSE = 15;
export const unsure = (c: Choice[]) => c.length > 1 && c[0]!.weight - c[1]!.weight < CLOSE && (c[0]!.plan.style !== c[1]!.plan.style || c[0]!.why !== c[1]!.why);

export function PreparePage({ apps }: { apps: App[] }) {
  const t = useT('dep');
  const { p, go } = useParams();
  return (
    <Page padded toolbar={<Toolbar label={t('prepare.title')}><Button icon={ArrowLeft} onClick={() => go({})}>{t('home.all')}</Button><h1 className="font-semibold">{t('prepare.title')}</h1></Toolbar>}>
      <div className="mx-auto max-w-2xl">{p.project ? <Look key={`${p.project} ${p.dir ?? ''}`} project={p.project} apps={apps.filter((a) => a.project === p.project)} /> : <Projects />}</div>
    </Page>
  );
}

function Projects() {
  const t = useT('dep');
  const { go } = useParams();
  const state = useWish<{ projects: { id: string; name: string; trusted: boolean; mine: boolean }[] }>('projects.list');
  return (
    <Section title={t('prepare.which')} description={t('prepare.whichBody')}>
      <View state={state} isEmpty={(d) => !d.projects.some((x) => x.mine)} empty={{ title: t('prepare.noProject'), body: t('prepare.noProjectBody'), action: has('projects') ? { label: t('prepare.newProject'), run: () => openApp('projects', { create: true }) } : undefined }}>
        {(d) => <List label={t('prepare.which')} items={d.projects.filter((x) => x.mine)} itemKey={(x) => x.id} onOpen={(x) => go({ ask: 'prepare', project: x.id })} render={(x) => <span className="flex flex-wrap items-center gap-2"><span className="font-semibold">{display(x.name)}</span>{!x.trusted && <State tone="warning">{t('prepare.untrusted')}</State>}</span>} />}
      </View>
    </Section>
  );
}

function Look({ project, apps }: { project: string; apps: App[] }) {
  const t = useT('dep');
  const { p, set } = useParams();
  const state = useWish<Looked>('apps.look', { project, ...(p.dir !== undefined && { dir: p.dir }) });
  return (
    <View state={state} skeleton="text">
      {(d) => {
        const found = d.look.apps.map((a) => ({ ...a, choices: a.choices.filter((c) => d.engine || c.plan.style !== 'container') })).filter((a) => a.choices.length);
        const at = found.find((a) => a.dir === p.dir) ?? found[0];
        if (!d.look.repository) return <Empty icon={GitBranch} title={t('prepare.noCommit')} body={t('prepare.noCommitBody')} action={has('git') ? { label: t('prepare.openGit'), run: () => openApp('git', { project }) } : undefined} />;
        if (!at) return <Empty title={t('prepare.nothing')} body={t('prepare.nothingBody')} action={{ label: t('prepare.lookAgain'), run: state.retry }} />;
        return (
          <>
            {d.look.deployed.length > 0 && <div className="mb-4"><Notice title={t('prepare.deployed', { list: format.list(d.look.deployed.map(display)) })}>{t('prepare.deployedBody')}</Notice></div>}
            {d.look.unsent && <div className="mb-4"><Notice>{t('prepare.unsent')}</Notice></div>}
            {found.length > 1 && (
              <div className="mb-6"><Field label={t('prepare.several', { count: found.length })} hint={t('prepare.severalHint')} required>
                <Select label={t('prepare.folder')} value={at.dir} onChange={(dir) => set({ dir }, { replace: true })} options={found.map((a) => ({ value: a.dir, label: a.dir ? display(a.dir) : t('prepare.root'), hint: display(a.choices[0]!.name) }))} />
              </Field></div>
            )}
            <Questions key={at.dir} project={project} d={d} dir={at.dir} choices={at.choices} first={!apps.length} />
          </>
        );
      }}
    </View>
  );
}

type Kind = 'test' | 'production' | 'own';
interface CreateIn { project: string; name: string; plan: Plan; checks: Check[]; health: Health; env: { name: string; label: string; colour: string }; database?: Database; test?: Step }
const envNames = { test: 'test', production: 'production' } as const;

function Questions({ project, d, dir, choices, first }: { project: string; d: Looked; dir: string; choices: Choice[]; first: boolean }) {
  const t = useT('dep');
  const { go } = useParams();
  const uncertain = unsure(choices);
  const [chosen, setChosen] = useState(uncertain ? -1 : 0);
  const c = choices[chosen];
  const start = (x: Choice | undefined) => ({ plan: x ? { ...x.plan, ...(dir && { dir }) } : undefined, checks: x ? [{ kind: 'address' as const, path: x.health || '/', seconds: 5 }] as Check[] : [] });
  const [edit, setEdit] = useState(() => start(c));
  const [health, setHealth] = useState<Health>({ row: 3, withinSec: 120 });
  const usual = useMemo(() => {
    const base = (dir.split('/').pop() || c?.name || 'app').toLowerCase().replace(/[^a-z0-9-]+/g, '-').replace(/^-+|-+$/g, '') || 'app';
    let name = base;
    for (let n = 2; d.names.includes(name); n++) name = `${base}-${n}`;
    return name;
  }, [dir, c, d.names]);
  const [typed, setName] = useState<string>();
  const name = typed ?? usual;
  const [kind, setKind] = useState<Kind>('test');
  const [own, setOwn] = useState('');
  const pick = (i: number) => { setChosen(i); setEdit(start(choices[i])); };
  const create = useAction<CreateIn, App>('apps.create', {
    faults: 'inline', invalidate: reads,
    onDone: (a) => {
      // The trial begins by itself, because it is the next step in any case.
      wish('apps.try', { app: a.id }).then(() => invalidate(reads), (e: unknown) => notifyFault(toFault(e)));
      go({ app: a.id }, { replace: true });
    },
  });
  const plan = edit.plan;
  const label = kind === 'own' ? own.trim() : t(`env.${kind}`);
  const envName = kind === 'own' ? own.trim().toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^[^a-z]+|-+$/g, '').slice(0, 20) : envNames[kind];
  const open = d.variables.filter((v) => v.needed && !['set', 'secret'].includes(v.envs[kind === 'production' ? 'production' : 'test'] ?? 'missing'));
  const broken = choices.find((x) => x.broken);
  const send = () => plan && create.run({
    project, name: name.trim(), plan, checks: edit.checks, health, env: { name: envName, label, colour: kind === 'production' ? 'red' : kind === 'test' ? 'teal' : 'blue' },
    ...(c?.database && { database: { step: c.database, when: 'before' as const, copy: kind === 'production', minutes: 10 } }), ...(c?.test && { test: c.test }),
  });
  return (
    <Form submit={t('prepare.submit')} busy={create.busy} onSubmit={send} onCancel={() => go({})}>
      {uncertain && <Notice tone="warning" title={t('prepare.unsure')}>{t('prepare.unsureBody')}</Notice>}
      {broken && <Notice tone="warning" title={t('prepare.broken')}><p>{t('prepare.brokenBody')}</p><p className="mt-1 font-mono text-small">{display(broken.broken!)}</p></Notice>}
      {choices.length > 1 && (
        <Field label={t('prepare.kind')} required>
          <Choose label={t('prepare.kind')} value={chosen < 0 ? '' : String(chosen)} onChange={(v) => pick(Number(v))} options={choices.map((x, i) => ({ value: String(i), label: `${display(x.name)} (${styleName(t, x.plan.style)})`, hint: `${t.has(`why.${x.why}`) ? `${t(`why.${x.why}`)} ` : ''}${t(`style.${x.plan.style}Hint`)}` }))} />
        </Field>
      )}
      {plan && (
        <>
          <Section title={t('prepare.plan')} description={t('prepare.planBody')}>
            <div className="rounded-md border border-line bg-raised p-4"><PlanWords plan={plan} /></div>
            <div className="mt-2"><Disclosure title={t('prepare.change')}><PlanFields plan={plan} engine={d.engine} onChange={(x) => setEdit({ ...edit, plan: x })} /></Disclosure></div>
          </Section>
          <Section title={t('checks.title')} description={t('checks.why')}>
            <CheckWords checks={edit.checks} health={health} />
            <div className="mt-2"><Disclosure title={t('checks.change')}><CheckFields checks={edit.checks} health={health} onChange={(checks, h) => { setEdit({ ...edit, checks }); setHealth(h); }} /></Disclosure></div>
            {kind === 'production' && !edit.checks.length && <Notice tone="warning">{t('checks.needed')}</Notice>}
          </Section>
          <Field label={t('name')} required error={create.fault?.data?.['field'] === 'name' ? create.fault.message : undefined} check={() => (d.names.includes(name.trim()) ? t('nameTaken') : null)}><TextInput value={name} onChange={setName} maxLength={60} /></Field>
          <Field label={t('prepare.env')} hint={t(first ? 'prepare.envHint' : 'prepare.envHintShort')} required>
            <Segmented<Kind> label={t('prepare.env')} value={kind} onChange={setKind} options={(['test', 'production', 'own'] as const).map((value) => ({ value, label: t(`env.${value}`) }))} />
          </Field>
          {kind === 'own' && <Field label={t('env.label')} hint={t('env.labelHint')} required check={() => (envName ? null : t('env.labelWrong'))}><TextInput value={own} onChange={setOwn} maxLength={30} /></Field>}
          {open.length > 0 && (
            <Notice tone="warning" title={t('prepare.variables', { count: open.length })}>
              <p className="font-mono text-small [overflow-wrap:anywhere]">{format.list(open.map((v) => display(v.name)))}</p>
              {has('projects') && <div className="mt-2"><Button small onClick={() => openVariables({ project })}>{t('variables.open')}</Button></div>}
            </Notice>
          )}
          {d.room.tight && <Notice tone="warning" title={t('room.tight', { need: format.bytes(d.room.needMB * 2 ** 20, { binary: true }), free: format.bytes(d.room.memoryMB * 2 ** 20, { binary: true }) })}>{t('room.tightBody')}</Notice>}
          {create.fault && create.fault.data?.['field'] !== 'name' && <ReleaseFault fault={create.fault} />}
          {!can('apps.deploy') && <Notice>{t('prepare.noDeploy')}</Notice>}
        </>
      )}
    </Form>
  );
}
