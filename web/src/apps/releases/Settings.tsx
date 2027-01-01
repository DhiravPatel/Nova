import { useRef, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, Code, Dialog, Disclosure, Field, Form, KeyValue, Notice, NumberInput, Page, PasswordInput, Section, Segmented, Select, State, TextArea, TextInput, useSize } from '@/ui';
import { Environments, Switching } from './Environments.tsx';
import { CheckFields, CheckWords, ListField, PlanFields, PlanWords, within } from './Plan.tsx';
import { EndPart, Storage } from './Storage.tsx';
import { Triggers } from './Triggers.tsx';
import type { App, Build, Check, Database, Health, Looked, Plan, Point, Step } from './types.ts';
import { firstEnv, parts, reads, ReleaseFault, saved, useParams } from './work.tsx';

export interface EditIn {
  app: string; name?: string; plan?: Plan; checks?: Check[]; health?: Health; checksPaused?: { on: boolean; reason: string }; test?: Step | null; keep?: App['keep']; build?: Build; group?: string; order?: number;
}
/** Changes a description and offers the former values of the same fields. */
export function useEdit(app: App, text: string, onDone?: () => void) {
  // Taken before sending: the news of the change may arrive earlier than the answer.
  const former = useRef(app);
  const act = useAction<EditIn, App>('apps.edit', {
    faults: 'inline',
    onDone: (_, i) => {
      const old = former.current;
      const { checksPaused, ...rest } = i;
      if (checksPaused) saved(text, 'apps.edit', { app: old.id, checksPaused: old.checksPaused ? { on: true, reason: old.checksPaused.reason } : { on: false, reason: '' } });
      else saved(text, 'apps.edit', Object.fromEntries(Object.keys(rest).map((k) => [k, k === 'app' ? old.id : (old[k as keyof App] ?? (k === 'test' ? null : k === 'group' ? '' : undefined))]).filter(([, v]) => v !== undefined)));
      onDone?.();
    },
  });
  return { ...act, run: (i: EditIn) => { former.current = structuredClone(app); return act.run(i); } };
}

export function SettingsPage({ app }: { app: App }) {
  const t = useT('dep');
  const { p, set } = useParams();
  const part = parts.find((x) => x === p.part) ?? 'build';
  const shown = parts.filter((x) => (x !== 'end' || can('apps.delete')) && (x !== 'database' || app.style !== 'static') && (x !== 'triggers' || app.plan.method !== 'image'));
  const env = firstEnv(app, p.env);
  const box = useRef<HTMLDivElement>(null);
  const { width } = useSize(box);
  const Pick = width > 0 && width < 700 ? Select : Segmented;
  const page = { build: <BuildPart app={app} />, checks: <ChecksPart app={app} />, database: <DatabasePart app={app} />, triggers: env && <Triggers key={env.name} app={app} env={env} />, environments: <Environments app={app} />, switch: env && <Switching key={env.name} app={app} env={env} />, storage: <Storage app={app} />, end: <EndPart app={app} /> }[part];
  return (
    <Page padded>
      <div ref={box} className="mb-4"><Pick label={t('settings.parts')} value={part} onChange={(x) => set({ part: x }, { replace: true })} options={shown.map((value) => ({ value, label: t(`settings.${value}`) }))} /></div>
      {!can('apps.manage') && part !== 'end' && <div className="mb-4"><Notice>{t('settings.mayNot')}</Notice></div>}
      <div className="max-w-3xl" key={part}>{page}</div>
    </Page>
  );
}

function BuildPart({ app }: { app: App }) {
  const t = useT('dep');
  const may = can('apps.manage') && app.mine;
  const [plan, setPlan] = useState(app.plan);
  const [name, setName] = useState(app.name);
  const [group, setGroup] = useState(app.group ?? '');
  const [order, setOrder] = useState<number | null>(app.order ?? null);
  const [build, setBuild] = useState(app.build);
  const [again, setAgain] = useState(false);
  const look = useWish<Looked>('apps.look', { project: app.project, ...(app.plan.dir && { dir: app.plan.dir }) }, { enabled: may });
  const save = useEdit(app, t('settings.saved'));
  const limits = useEdit(app, t('settings.saved'));
  const about = useEdit(app, t('settings.saved'));
  const last = app.envs.flatMap((e) => (e.live?.builtMs ? [e.live.builtMs] : []));
  return (
    <>
      <Section title={t('build.plan')} description={t('build.planBody')}>
        <div className="rounded-md border border-line bg-raised p-4"><PlanWords plan={app.plan} /></div>
        {last.length > 0 && <p className="mt-2 text-soft">{t('build.took', { time: format.duration(last[0]!) })}</p>}
        {may && (
          <div className="mt-2 flex flex-col gap-2">
            <Disclosure title={t('prepare.change')}><Form submit={t('build.save')} busy={save.busy} onSubmit={() => save.run({ app: app.id, plan })}><PlanFields plan={plan} onChange={setPlan} engine={look.data?.engine ?? app.style === 'container'} />{save.fault && <ReleaseFault fault={save.fault} app={app} />}</Form></Disclosure>
            <div><Button onClick={() => setAgain(true)}>{t('build.lookAgain')}</Button></div>
          </div>
        )}
      </Section>
      {may && app.plan.method !== 'image' && app.plan.method !== 'plain' && (
        <Section title={t('build.limits')} description={t('build.limitsBody')}>
          <Form submit={t('build.saveLimits')} busy={limits.busy} onSubmit={() => limits.run({ app: app.id, build })}>
            <Field label={t('build.memory')} hint={t('build.zero')} required check={() => (build.memoryMB === 0 || build.memoryMB >= 128 ? null : t('build.memoryWrong'))}><NumberInput value={build.memoryMB} onChange={(v) => setBuild({ ...build, memoryMB: v ?? 0 })} min={0} step={128} unit="MB" /></Field>
            <Field label={t('build.minutes')} hint={t('build.zero')} required check={() => within(t('checks.range', { from: 0, to: 120 }), build.minutes, 0, 120)}><NumberInput value={build.minutes} onChange={(v) => setBuild({ ...build, minutes: v ?? 0 })} min={0} max={120} unit={t('unit.minutes')} /></Field>
            <ListField label={t('build.variables')} hint={t('build.variablesHint')} value={build.variables} onChange={(variables) => setBuild({ ...build, variables })} check={(l) => (l.every((x) => /^[A-Za-z_][A-Za-z0-9_]{0,127}$/.test(x)) ? null : t('build.variablesWrong'))} />
            <Checkbox label={t('build.packages')} hint={t('build.packagesHint')} checked={build.packages} onChange={(packages) => setBuild({ ...build, packages })} />
            {limits.fault && <ReleaseFault fault={limits.fault} app={app} />}
          </Form>
        </Section>
      )}
      {may && (
        <Section title={t('build.about')}>
          <Form submit={t('build.saveAbout')} busy={about.busy} onSubmit={() => about.run({ app: app.id, ...(name.trim() !== app.name && { name: name.trim() }), group: group.trim(), ...(group.trim() && order !== null && { order }) })}>
            <Field label={t('name')} required><TextInput value={name} onChange={setName} maxLength={60} /></Field>
            <Field label={t('build.group')} hint={t('build.groupHint')}><TextInput value={group} onChange={setGroup} maxLength={40} /></Field>
            {group.trim() && <Field label={t('build.order')} hint={t('build.orderHint')}><NumberInput value={order} onChange={setOrder} min={0} max={100} /></Field>}
            {about.fault && <ReleaseFault fault={about.fault} app={app} />}
          </Form>
        </Section>
      )}
      {again && <LookAgain app={app} d={look.data} fault={look.fault} onClose={() => setAgain(false)} onPick={(x) => { setPlan(x); void save.run({ app: app.id, plan: x }); setAgain(false); }} />}
    </>
  );
}

/** What the detection would say today, beside the plan that counts (DEP-02). */
function LookAgain({ app, d, fault, onPick, onClose }: { app: App; d?: Looked; fault: { message: string } | null; onPick: (p: Plan) => void; onClose: () => void }) {
  const t = useT('dep');
  const at = d?.look.apps.find((a) => a.dir === (app.plan.dir ?? '')) ?? d?.look.apps[0];
  const list = at?.choices.filter((c) => d!.engine || c.plan.style !== 'container') ?? [];
  return (
    <Dialog open size="large" onClose={onClose} title={t('build.foundTitle')} description={t('build.foundBody')}>
      {!d ? <State tone={fault ? 'danger' : 'busy'}>{fault?.message ?? t('build.looking')}</State> : (
        <ul className="flex flex-col gap-4">
          {list.map((c, i) => (
            <li key={i} className="rounded-md border border-line p-3">
              <h3 className="mb-2 font-semibold">{display(c.name)}</h3>
              {c.broken && <p className="mb-2 text-warning">{t('prepare.broken')} <Code>{display(c.broken)}</Code></p>}
              <PlanWords plan={c.plan} />
              <div className="mt-2"><Button onClick={() => onPick({ ...c.plan, ...(at?.dir && { dir: at.dir }) })}>{t('build.use')}</Button></div>
            </li>
          ))}
        </ul>
      )}
    </Dialog>
  );
}

function ChecksPart({ app }: { app: App }) {
  const t = useT('dep');
  const may = can('apps.manage');
  const [checks, setChecks] = useState(app.checks);
  const [health, setHealth] = useState(app.health);
  const [test, setTest] = useState(app.test?.command ?? '');
  const [pausing, setPausing] = useState(false);
  const [reason, setReason] = useState('');
  const save = useEdit(app, t('checks.saved'));
  const pause = useEdit(app, t(app.checksPaused ? 'checks.onAgain' : 'checks.pausedNow'), () => { setPausing(false); setReason(''); });
  const env = app.envs.find((e) => e.values === 'production') ?? app.envs[0];
  const ready = useWish<{ points: Point[] }>('apps.ready', { app: app.id, env: env?.name }, { enabled: !!env, on: 'app.*' });
  const warnings = ready.data?.points.filter((x) => ['easy-check', 'foreign-check'].includes(x.id) && x.state !== 'ok') ?? [];
  return (
    <>
      {app.checksPaused && (
        <div className="mb-4"><Notice tone="danger" title={t('checks.paused')} action={may ? { label: t('checks.resume'), run: () => pause.run({ app: app.id, checksPaused: { on: false, reason: '' } }) } : undefined}>{display(app.checksPaused.reason)}</Notice></div>
      )}
      {warnings.map((x) => <div key={x.id} className="mb-4"><Notice tone="warning" title={t(`point.${x.id}`)}>{t(`checks.warn.${x.id}`)}</Notice></div>)}
      <Section title={t('checks.title')} description={t('checks.why')} actions={may && !app.checksPaused && <Button small onClick={() => setPausing(true)}>{t('checks.pause')}</Button>}>
        {may ? (
          <Form submit={t('checks.save')} busy={save.busy} onSubmit={() => save.run({ app: app.id, checks, health, ...(test.trim() !== (app.test?.command ?? '') && { test: test.trim() ? { id: app.test?.id ?? 'test', title: app.test?.title ?? '', command: test.trim() } : null }) })}>
            <CheckFields checks={checks} health={health} onChange={(c, h) => { setChecks(c); setHealth(h); }} />
            {!checks.length && <Notice tone="warning">{t('checks.needed')}</Notice>}
            <Field label={t('checks.test')} hint={t('checks.testHint')}><TextInput mono value={test} onChange={setTest} /></Field>
            {save.fault && <ReleaseFault fault={save.fault} app={app} />}
          </Form>
        ) : <CheckWords checks={app.checks} health={app.health} />}
      </Section>
      {pausing && (
        <Dialog open sticky onClose={() => setPausing(false)} title={t('checks.pauseTitle')} description={t('checks.pauseBody')}>
          <Form danger submit={t('checks.pause')} cancel={t('checks.keep')} busy={pause.busy} fault={pause.fault} onCancel={() => setPausing(false)} onSubmit={() => pause.run({ app: app.id, checksPaused: { on: true, reason: reason.trim() } })}>
            <Field label={t('reason.label')} required><TextArea rows={2} value={reason} onChange={setReason} autoFocus /></Field>
          </Form>
        </Dialog>
      )}
    </>
  );
}

function DatabasePart({ app }: { app: App }) {
  const t = useT('dep');
  const may = can('apps.manage');
  const [db, setDb] = useState<Database>(app.database ?? { step: { id: 'database', title: '', command: '' }, when: 'before', copy: true, minutes: 10 });
  const [open, setOpen] = useState(!!app.database);
  const set = useAction<{ app: string; name: string; database: Database | null }>('apps.database.set', {
    faults: 'inline', invalidate: reads, done: (_, i) => t(i.database ? 'database.saved' : 'database.removed'), onDone: (_, i) => !i.database && setOpen(false),
    ask: (i) => (i.database ? { title: t('database.ask', { app: app.name }), body: t('database.askBody'), verb: t('database.save'), keep: t('database.keep') } : { title: t('database.askRemove', { app: app.name }), body: t('database.askRemoveBody'), verb: t('database.remove'), keep: t('database.keep') }),
  });
  return (
    <Section title={t('settings.database')} description={t('database.body')} actions={may && app.database && <Button small busy={set.busy} onClick={() => set.run({ app: app.id, name: app.name, database: null })}>{t('database.remove')}</Button>}>
      {!open ? <><p className="mb-3">{t('database.none')}</p>{may && <Button onClick={() => setOpen(true)}>{t('database.add')}</Button>}</> : !may ? (
        <KeyValue items={[{ label: t('database.command'), value: <Code>{display(db.step.command)}</Code> }, { label: t('database.when'), value: t(`database.${db.when}`) }, { label: t('database.copy'), value: t(db.copy ? 'yes' : 'no') }, { label: t('database.minutes'), value: format.duration(db.minutes * 60_000) }]} />
      ) : (
        <Form submit={t('database.save')} busy={set.busy} onSubmit={() => set.run({ app: app.id, name: app.name, database: { ...db, step: { ...db.step, command: db.step.command.trim() } } })}>
          <Field label={t('database.command')} hint={t('database.commandHint')} required><TextInput mono value={db.step.command} onChange={(command) => setDb({ ...db, step: { ...db.step, command } })} /></Field>
          <Field label={t('database.when')} hint={t('database.whenHint')} required><Segmented label={t('database.when')} value={db.when} onChange={(when) => setDb({ ...db, when })} options={[{ value: 'before', label: t('database.before') }, { value: 'after', label: t('database.after') }]} /></Field>
          <Checkbox label={t('database.copy')} hint={t('database.copyHint')} checked={db.copy} onChange={(copy) => setDb({ ...db, copy })} />
          {!db.copy && <Notice tone="warning">{t('database.noCopy')}</Notice>}
          <Field label={t('database.minutes')} hint={t('database.minutesHint')} required check={() => within(t('checks.range', { from: 1, to: 240 }), db.minutes, 1, 240)}><NumberInput value={db.minutes || null} onChange={(v) => setDb({ ...db, minutes: v ?? 0 })} min={1} max={240} unit={t('unit.minutes')} /></Field>
          {set.fault && <ReleaseFault fault={set.fault} app={app} />}
        </Form>
      )}
    </Section>
  );
}

/** Access data for the code host. The secret is sent once and never shown again. */
export function HostAccess({ app, onClose }: { app: App; onClose: () => void }) {
  const t = useT('dep');
  const [user, setUser] = useState(app.host?.user ?? '');
  const [secret, setSecret] = useState('');
  const save = useAction<{ app: string; user?: string; secret: string }>('apps.host.set', { faults: 'inline', invalidate: reads, done: () => t('host.saved'), onDone: onClose });
  return (
    <Dialog open sticky onClose={onClose} title={t('host.title')} description={t('host.body')}>
      <Form submit={t('host.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ app: app.id, ...(user.trim() && { user: user.trim() }), secret })}>
        <Field label={t('host.user')} hint={t('host.userHint')}><TextInput value={user} onChange={setUser} autoComplete="off" /></Field>
        <Field label={t('host.secret')} hint={t('host.secretHint')} required><PasswordInput value={secret} onChange={setSecret} autoComplete="off" /></Field>
      </Form>
    </Dialog>
  );
}
