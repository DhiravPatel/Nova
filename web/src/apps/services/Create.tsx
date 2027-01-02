import { ArrowLeft, FlaskConical } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useCan, useMe, useRun, useUnsaved, useWindow, useWish } from '@/sdk';
import { Button, Checkbox, Choice, CodeBlock, Disclosure, Field, Form, IconButton, JobProgress, List, Notice, Page, Section, Select, TextArea, TextInput, Toolbar } from '@/ui';
import type { Program, Source, Trial } from './types.ts';

const pairs = (text: string) => Object.fromEntries(text.split('\n').map((l) => l.trim()).filter(Boolean).map((l) => { const i = l.indexOf('='); return i < 0 ? [l, ''] : [l.slice(0, i).trim(), l.slice(i + 1)]; }));

/** A program becomes a service (SVC-05): first ten seconds of trial, then the questions that are left. */
export function Create() {
  const t = useT('svc');
  const me = useMe();
  const { params, setParams } = useWindow();
  const whole = useCan('services.edit');
  const [command, setCommand] = useState(String(params.command ?? ''));
  const [dir, setDir] = useState(String(params.dir ?? ''));
  const [project, setProject] = useState(String(params.project ?? ''));
  const [env, setEnv] = useState('production');
  const [vars, setVars] = useState('');
  const [from, setFrom] = useState<{ program: Program; vars: string[] }>();
  const [name, setName] = useState('');
  const [title, setTitle] = useState('');
  const [kind, setKind] = useState<'person' | 'new' | 'system' | 'root'>('person');
  const [account, setAccount] = useState('');
  const [reason, setReason] = useState('');
  const [restart, setRestart] = useState<'on-failure' | 'always' | 'no'>('on-failure');
  const [protect, setProtect] = useState<'basic' | 'strict'>('basic');
  const [again, setAgain] = useState(false);
  const [trial, setTrial] = useState<{ of: string; out: Trial }>();
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list');
  const source: Source = {
    command: command.trim(), ...(dir.trim() && { dir: dir.trim() }), ...(vars.trim() && { vars: pairs(vars) }), ...(project && { project, env }),
    ...(from && from.vars.length > 0 && { from: { pid: from.program.pid, began: from.program.began, vars: from.vars } }),
  };
  const of = JSON.stringify(source);
  const tried = trial?.of === of ? trial.out : undefined;
  const test = useRun<Source, Trial>('services.try', (out) => {
    setTrial({ of: latest(), out });
    setName((n) => n || out.suggest.name);
  });
  const latest = () => of;
  const back = () => setParams({ create: undefined, command: undefined, dir: undefined, project: undefined });
  const raised = kind === 'system' || kind === 'root';
  const make = useRun<Source & Record<string, unknown>, { unit: string }>(raised ? 'services.create-as' : 'services.create', (o) => setParams({ create: undefined, command: undefined, dir: undefined, project: undefined, service: o.unit }), () => ({ title: t('make.ask', { name }), body: t('make.askBody'), verb: t('make.verb'), keep: t('ask.keep') }));
  useUnsaved(command && !make.busy ? { name: t('make.title') } : null);
  const field = String((make.fault ?? test.fault)?.data?.['field'] ?? '');
  const wrong = (f: string) => (field === f ? (make.fault ?? test.fault)?.message : undefined);
  const same = make.fault?.code === 'SVC-SAME' ? String(make.fault.data?.['unit'] ?? '') : tried?.exists?.unit;
  return (
    <Page toolbar={<Toolbar label={t('make.title')}><IconButton icon={ArrowLeft} label={t('back')} onClick={back} /><span className="min-w-0 truncate font-semibold">{t('make.title')}</span></Toolbar>}>
      <div className="mx-auto max-w-prose">
        <Form submit={t('make.verb')} busy={make.busy} fault={field || make.fault?.code === 'SVC-SAME' ? null : make.fault} onCancel={back} disabledReason={!tried ? t('make.tryFirst') : tried.problem ? t('make.solveFirst') : undefined}
          onSubmit={() => make.go({ ...source, name: name.trim(), title: title.trim(), kind, ...(kind === 'system' && { account: account.trim() }), ...(raised && { reason: reason.trim() }), restart, protect, ...(again && { again }) })}>
          <p>{t('make.body')}</p>
          <Running chosen={from?.program} choose={(p) => { setFrom({ program: p, vars: [] }); setCommand(p.text); setDir(p.dir); }} />
          <Field label={t('make.command')} hint={t('make.commandHint')} error={wrong('command')} required><TextInput mono value={command} onChange={setCommand} /></Field>
          {(projects.data?.projects.length ?? 0) > 0 && <Field label={t('make.project')} hint={t('make.projectHint')}><Select value={project} onChange={setProject} options={[{ value: '', label: t('make.noProject') }, ...projects.data!.projects.map((p) => ({ value: p.id, label: p.name }))]} /></Field>}
          {project && <Field label={t('make.env')}><Select value={env} onChange={setEnv} options={['development', 'preview', 'production'].map((e) => ({ value: e, label: t(`make.envs.${e}`) }))} /></Field>}
          <Field label={t('make.dir')} hint={t(project ? 'make.dirProject' : 'make.dirHint')} error={wrong('dir')}><TextInput mono value={dir} onChange={setDir} /></Field>
          {from && from.program.vars.length > 0 && (
            <fieldset className="flex flex-col gap-1"><legend className="font-semibold">{t('make.take')}</legend><p className="text-soft">{t('make.takeHint')}</p>
              {from.program.vars.map((v) => <Checkbox key={v} label={v} checked={from.vars.includes(v)} onChange={(on) => setFrom({ ...from, vars: on ? [...from.vars, v] : from.vars.filter((x) => x !== v) })} />)}
            </fieldset>
          )}
          <Field label={t('make.vars')} hint={t('make.varsHint')} error={wrong('vars')}><TextArea mono rows={3} value={vars} onChange={setVars} /></Field>
          <div><Button icon={FlaskConical} busy={test.busy} disabledReason={command.trim() ? undefined : t('make.commandFirst')} onClick={() => test.go(source)}>{t('make.try')}</Button></div>
          {test.job && <JobProgress job={test.job} />}
          {test.fault && !field && <Notice tone="danger" title={test.fault.message}>{test.fault.next}</Notice>}
          {tried && <Outcome of={tried} schedule={() => openApp('automation', { edit: 'new' })} />}
          {same && (
            <Notice tone="warning" title={t('make.same')} action={{ label: t('make.sameOpen'), run: () => setParams({ create: undefined, service: same }) }}><Checkbox checked={again} onChange={setAgain} label={t('make.again')} /></Notice>
          )}
          {tried && !tried.problem && (
            <Section title={t('make.how')}>
              <div className="flex flex-col gap-4">
                <Field label={t('make.name')} hint={t('make.nameHint')} error={wrong('name')} required><TextInput mono value={name} onChange={setName} maxLength={40} /></Field>
                <Field label={t('make.says')} hint={t('make.saysHint')} error={wrong('title')}><TextInput value={title} onChange={setTitle} maxLength={120} /></Field>
                <Choice label={t('make.account')} value={kind} onChange={setKind} options={[
                  { value: 'person', label: t('make.own', { account: me?.person.account ?? '' }), hint: t('make.ownHint') }, { value: 'new', label: t('make.new'), hint: t('make.newHint') },
                  ...(whole ? [{ value: 'system' as const, label: t('make.system'), hint: t('make.systemHint') }, { value: 'root' as const, label: t('make.root'), hint: t('make.rootHint') }] : []),
                ]} />
                {kind === 'system' && <Field label={t('make.systemName')} hint={t('make.systemNameHint')} error={wrong('account')} required><TextInput mono value={account} onChange={setAccount} /></Field>}
                {raised && <Field label={t('make.reason')} error={wrong('reason')} required><TextInput value={reason} onChange={setReason} /></Field>}
                <Choice label={t('make.restart')} value={restart} onChange={setRestart} options={(['on-failure', 'always', 'no'] as const).map((v) => ({ value: v, label: t(`make.restarts.${v}`), hint: v === 'on-failure' ? t('make.restartHint') : undefined }))} />
                <Choice label={t('make.protect')} value={protect} onChange={setProtect} options={(['basic', 'strict'] as const).map((v) => ({ value: v, label: t(`make.protects.${v}`), hint: t(`make.protects.${v}Hint`) }))} />
              </div>
            </Section>
          )}
          {make.job && <JobProgress job={make.job} />}
        </Form>
      </div>
    </Page>
  );
}

/** What ten seconds have shown. */
function Outcome({ of: o, schedule }: { of: Trial; schedule: () => void }) {
  const t = useT('svc');
  return (
    <div className="flex flex-col gap-2" aria-live="polite">
      {o.problem ? (
        <Notice tone="danger" title={o.problem.message} action={o.problem.code === 'SVC-NOT-PERMANENT' ? { label: t('make.schedule'), run: schedule } : undefined}>{o.cause && <p>{o.cause.text}</p>}<p>{o.problem.next}</p></Notice>
      ) : <Notice tone="success" title={t('make.works')}>{o.ports.length > 0 ? t('make.ports', { ports: o.ports.join(', ') }) : t('make.noPorts')}</Notice>}
      {o.without.length > 0 && <Notice tone="warning" title={t('make.without')}>{o.without.join(', ')}</Notice>}
      {o.lines.length > 0 && <CodeBlock label={t('make.output')} text={o.lines.join('\n')} wrap maxHeight="12rem" />}
      {o.lines.length === 0 && <p className="text-soft">{t('make.silent', { time: format.duration(o.ms) })}</p>}
    </div>
  );
}

function Running({ chosen, choose }: { chosen?: Program; choose: (p: Program) => void }) {
  const t = useT('svc');
  const list = useWish<Program[]>('services.programs');
  if (!list.data?.length) return null;
  return (
    <Disclosure title={t('make.running', { count: list.data.length })}>
      <List label={t('make.runningLabel')} items={list.data} itemKey={(p) => `${p.pid} ${p.began}`} render={(p) => (
        <span className="flex flex-wrap items-center justify-between gap-2"><span className="min-w-0 font-mono [overflow-wrap:anywhere]">{p.text}<span className="block text-small text-soft">{p.dir}{p.ports.length > 0 && ` · ${t('make.ports', { ports: p.ports.join(', ') })}`}</span></span>
          <Button small onClick={() => choose(p)} disabledReason={chosen?.pid === p.pid ? t('make.chosen') : undefined}>{t('make.choose')}</Button></span>
      )} />
    </Disclosure>
  );
}
