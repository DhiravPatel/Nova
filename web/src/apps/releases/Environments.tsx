import { Plus } from 'lucide-react';
import { useRef, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Card, Checkbox, Choice, Dialog, envColours, EnvLabel, Field, Form, KeyValue, Notice, NumberInput, PlainTable, Section, Segmented, Select, State, TextInput, View, type Tone } from '@/ui';
import { within } from './Plan.tsx';
import type { App, Env, EnvCompared, Same, Sign, Values, Watch } from './types.ts';
import { EnvMark, EnvPicker, nameOf, reads, ReleaseFault, saved, useParams } from './work.tsx';

type SetIn = { app: string; env: string; new?: boolean; anyway?: boolean } & Partial<Pick<Env, 'label' | 'colour' | 'strict' | 'values' | 'strategy' | 'finishSec' | 'trial' | 'watch' | 'data'>>;
const MOST = 10;

/** Changes an environment and offers its former values. */
function useSetEnv(app: App, env: Env | undefined, text: string, onDone?: () => void) {
  // Taken before sending: the news of the change may arrive earlier than the answer.
  const former = useRef(env);
  const act = useAction<SetIn, App>('apps.env.set', {
    faults: 'inline', invalidate: reads,
    onDone: (_, i) => {
      const old = former.current;
      if (old) saved(text, 'apps.env.set', { ...Object.fromEntries(Object.keys(i).filter((k) => k !== 'anyway').map((k) => [k, k === 'app' ? app.id : k === 'env' ? old.name : old[k as keyof Env]])), ...(i.data && i.data !== 'shared' && old.data === 'shared' && { anyway: true }) });
      onDone?.();
    },
  });
  return { ...act, run: (i: SetIn) => { former.current = env && structuredClone(env); return act.run(i); } };
}

export function Environments({ app }: { app: App }) {
  const t = useT('dep');
  const may = can('apps.manage');
  const [edit, setEdit] = useState<Env | 'new'>();
  const remove = useAction<{ app: string; env: string; name: string }>('apps.env.remove', {
    invalidate: reads, done: () => t('env.removed'), undo: (_, i) => ({ action: 'apps.env.back', input: i }),
    ask: (i) => ({ title: t('env.removeAsk', { env: i.name }), body: t('env.removeBody'), verb: t('env.removeVerb', { env: i.name }), keep: t('env.keep') }),
  });
  const back = useAction<{ app: string; env: string; name: string }>('apps.env.back', { invalidate: reads, done: (_, i) => t('env.isBack', { env: i.name }) });
  return (
    <>
      <Section title={t('env.all')} description={t('env.body')} actions={may && <Button icon={Plus} disabledReason={app.envs.length >= MOST ? t('env.most') : undefined} onClick={() => setEdit('new')}>{t('env.add')}</Button>}>
        <ul className="flex flex-col gap-3">
          {app.envs.map((e) => (
            <li key={e.name}><Card title={display(e.label)} actions={<EnvMark env={e} />}>
              <p>{t(`values.${e.values}`)} {t(e.strict ? 'env.strictOn' : 'env.strictOff')}</p>
              <p>{e.data === 'shared' ? <Badge tone="danger">{t('env.shared')}</Badge> : t(`data.${e.data}`)}</p>
              {may && <div className="flex flex-wrap gap-2"><Button small aria-label={t('env.changeName', { env: display(e.label) })} onClick={() => setEdit(e)}>{t('env.change')}</Button>{app.envs.length > 1 && <Button small aria-label={t('env.removeVerb', { env: display(e.label) })} onClick={() => remove.run({ app: app.id, env: e.name, name: e.label })}>{t('env.remove')}</Button>}</div>}
            </Card></li>
          ))}
        </ul>
        {!!app.removed?.length && (
          <div className="mt-4"><h3 className="mb-1 font-semibold">{t('env.gone')}</h3><ul>{app.removed.map((r) => <li key={r.name} className="flex flex-wrap items-center gap-2 py-1"><span>{display(r.label)}</span><span className="text-soft">{t('env.goneUntil', { time: format.date(r.until) })}</span>{may && <Button small aria-label={t('env.backName', { env: display(r.label) })} onClick={() => back.run({ app: app.id, env: r.name, name: r.label })}>{t('env.back')}</Button>}</li>)}</ul></div>
        )}
      </Section>
      {app.envs.length > 1 && <CompareEnvs app={app} />}
      {edit && <EnvDialog app={app} env={edit === 'new' ? undefined : edit} onClose={() => setEdit(undefined)} />}
    </>
  );
}

function EnvDialog({ app, env, onClose }: { app: App; env?: Env; onClose: () => void }) {
  const t = useT('dep');
  const [label, setLabel] = useState(env?.label ?? '');
  const [values, setValues] = useState<Values>(env?.values ?? 'test');
  const [colour, setColour] = useState(env?.colour ?? 'blue');
  const [strict, setStrict] = useState(env?.strict ?? false);
  const [data, setData] = useState<Env['data']>(env?.data ?? 'own');
  const [known, setKnown] = useState(false);
  const save = useSetEnv(app, env, t('env.saved'), onClose);
  const name = env?.name ?? label.trim().toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^[^a-z]+|-+$/g, '').slice(0, 20);
  const taken = !env && (app.envs.some((e) => e.name === name) || app.removed?.some((e) => e.name === name));
  // The server may refuse as well, if somebody has changed the environment meanwhile.
  const sharing = data === 'shared' && (env?.data !== 'shared' || save.fault?.code === 'DEP-ENV-SHARED');
  return (
    <Dialog open sticky onClose={onClose} title={env ? t('env.changeName', { env: display(env.label) }) : t('env.add')}>
      <Form submit={t(env ? 'env.save' : 'env.add')} busy={save.busy} onCancel={onClose} disabledReason={sharing && !known ? t('data.first') : undefined} onSubmit={() => save.run({ app: app.id, env: name, label: label.trim(), colour, strict, values, data, ...(!env && { new: true }), ...(sharing && { anyway: true }) })}>
        <Field label={t('env.label')} hint={t('env.labelHint')} required check={() => (!label.trim() ? null : !name ? t('env.labelWrong') : taken ? t('env.taken') : null)}><TextInput value={label} onChange={setLabel} maxLength={30} autoFocus /></Field>
        <Field label={t('env.colour')} required><Select value={colour} onChange={setColour} options={Object.keys(envColours).map((value) => ({ value, label: t(`colour.${value}`) }))} /></Field>
        <p>{t('env.looks')} <EnvLabel label={label || t('env.label')} colour={colour} kind={values} /></p>
        <Field label={t('env.values')} hint={t('env.valuesHint')} required><Select<Values> value={values} onChange={(v) => { setValues(v); if (v === 'production') setStrict(true); }} options={(['test', 'production', 'development'] as const).map((value) => ({ value, label: t(`values.${value}`) }))} /></Field>
        <Checkbox label={t('env.strict')} hint={t('env.strictHint')} checked={strict} onChange={setStrict} />
        <Field label={t('data.title')} required><Choice<Env['data']> label={t('data.title')} value={data} onChange={setData} options={(['own', 'copied', 'shared'] as const).map((value) => ({ value, label: t(`data.${value}`), hint: t(`data.${value}Hint`) }))} /></Field>
        {sharing && <Notice tone="danger" title={t('data.danger')}><p>{t('data.dangerBody')}</p><Checkbox label={t('data.known')} checked={known} onChange={setKnown} /></Notice>}
        {save.fault && <ReleaseFault fault={save.fault} app={app} />}
      </Form>
    </Dialog>
  );
}

const sameTone = { same: 'success', differs: 'info', missing: 'warning', secret: 'neutral' } as const satisfies Record<Same, string>;
function CompareEnvs({ app }: { app: App }) {
  const t = useT('dep');
  const [a, setA] = useState((app.envs.find((e) => e.values !== 'production') ?? app.envs[0]!).name);
  const [b, setB] = useState((app.envs.find((e) => e.values === 'production' && e.name !== a) ?? app.envs.find((e) => e.name !== a)!).name);
  const state = useWish<EnvCompared>('apps.env.compare', { app: app.id, a, b }, { enabled: a !== b, on: ['app.*', 'project.*', 'secret.*'] });
  const label = (n: string) => display(app.envs.find((e) => e.name === n)?.label ?? n);
  const mark = (s: Same) => <State tone={sameTone[s] as Tone}>{t(`same.${s}`)}</State>;
  return (
    <Section title={t('env.compare')} description={t('compare.onlyNames')}>
      <div className="mb-3 flex flex-wrap items-center gap-2"><EnvPicker app={app} value={a} onChange={setA} /><span>{t('env.with')}</span><EnvPicker app={app} value={b} onChange={setB} /></div>
      {a === b ? <p>{t('env.sameChosen')}</p> : (
        <View state={state} skeleton="text">
          {(d) => (
            <div className="flex flex-col gap-3">
              <PlainTable label={t('env.compare')} head={[t('compare.name'), label(a), label(b)]} rows={[
                { key: ' release', cells: [t('about.release'), d.release.a ? nameOf(d.release.a) : t('env.nothing'), d.release.b ? nameOf(d.release.b) : t('env.nothing')] },
                ...d.variables.map((v) => ({ key: v.name, cells: [<span key="n" className="font-mono text-small">{display(v.name)}</span>, mark(v.a), mark(v.b)] })),
              ]} />
              {d.plan.length > 0 && <p>{t('changes.plan', { list: format.list(d.plan.map((x) => (t.has(`plan.field.${x}`) ? t(`plan.field.${x}`) : display(x)))) })}</p>}
            </div>
          )}
        </View>
      )}
    </Section>
  );
}

const signs: Sign[] = ['checks', 'restarts', 'errors', 'slow'];
/** How visitors move over (DEP-07) and how long NOVA looks afterwards (DEP-09). */
export function Switching({ app, env }: { app: App; env: Env }) {
  const t = useT('dep');
  const { set } = useParams();
  const may = can('apps.manage');
  const [strategy, setStrategy] = useState(env.strategy);
  const [finishSec, setFinish] = useState(env.finishSec);
  const [trial, setTrial] = useState(env.trial);
  const [watch, setWatch] = useState<Watch>(env.watch);
  const save = useSetEnv(app, env, t('switch.saved'));
  const look = useSetEnv(app, env, t('watch.saved'));
  const still = app.style === 'static';
  return (
    <>
      <div className="mb-4 flex flex-wrap items-center gap-2">{app.envs.length > 1 && <EnvPicker app={app} value={env.name} onChange={(x) => set({ env: x }, { replace: true })} />}<EnvMark env={env} /></div>
      <Section title={t('switch.title')} description={t(still ? 'switch.static' : 'switch.body')}>
        {!may ? <KeyValue items={[{ label: t('switch.title'), value: t(`strategy.${env.strategy}`) }, { label: t('switch.finish'), value: format.duration(env.finishSec * 1000) }, { label: t('switch.trial'), value: format.percent(env.trial / 100) }]} /> : !still && (
          <Form submit={t('switch.save')} busy={save.busy} onSubmit={() => save.run({ app: app.id, env: env.name, strategy, finishSec, trial: strategy === 'stop' ? 0 : trial })}>
            <Field label={t('switch.strategy')} required><Choice<Env['strategy']> label={t('switch.strategy')} value={strategy} onChange={setStrategy} options={(['beside', 'stop'] as const).map((value) => ({ value, label: t(`strategy.${value}`), hint: t(`strategy.${value}Hint`) }))} /></Field>
            <Field label={t('switch.finish')} hint={t('switch.finishHint')} required check={() => within(t('checks.range', { from: 0, to: 300 }), finishSec, 0, 300)}><NumberInput value={finishSec < 0 ? null : finishSec} onChange={(v) => setFinish(v ?? -1)} min={0} max={300} step={5} unit={t('unit.seconds')} /></Field>
            {strategy === 'beside' && <Field label={t('switch.trial')} hint={t('switch.trialHint')} required check={() => within(t('checks.range', { from: 0, to: 50 }), trial, 0, 50)}><NumberInput value={trial < 0 ? null : trial} onChange={(v) => setTrial(v ?? -1)} min={0} max={50} step={5} unit="%" /></Field>}
            {app.database && strategy === 'beside' && <Notice>{t('switch.database')}</Notice>}
            {save.fault && <ReleaseFault fault={save.fault} app={app} env={env.name} />}
          </Form>
        )}
      </Section>
      <Section title={t('watch.title')} description={t('watch.body')}>
        {!may ? <KeyValue items={[{ label: t('watch.minutes'), value: format.duration(env.watch.minutes * 60_000) }, { label: t('watch.signs'), value: format.list(env.watch.signs.map((s) => t(`sign.${s}`))) }, { label: t('watch.then'), value: t(`then.${env.watch.then}`) }]} /> : (
          <Form submit={t('watch.save')} busy={look.busy} disabledReason={watch.signs.length ? undefined : t('watch.oneSign')} onSubmit={() => look.run({ app: app.id, env: env.name, watch })}>
            <Field label={t('watch.minutes')} hint={t('watch.minutesHint')} required check={() => within(t('checks.range', { from: 1, to: 60 }), watch.minutes, 1, 60)}><NumberInput value={watch.minutes || null} onChange={(v) => setWatch({ ...watch, minutes: v ?? 0 })} min={1} max={60} unit={t('unit.minutes')} /></Field>
            <fieldset><legend className="mb-1 font-semibold">{t('watch.signs')}</legend>{signs.map((s) => <Checkbox key={s} label={t(`sign.${s}`)} hint={t(`sign.${s}Hint`)} checked={watch.signs.includes(s)} onChange={(on) => setWatch({ ...watch, signs: signs.filter((x) => (x === s ? on : watch.signs.includes(x))) })} />)}</fieldset>
            <Field label={t('watch.then')} required><Segmented label={t('watch.then')} value={watch.then} onChange={(then) => setWatch({ ...watch, then })} options={[{ value: 'back', label: t('then.back') }, { value: 'tell', label: t('then.tell') }]} /></Field>
            <p className="text-soft">{t('watch.exception')}</p>
            {look.fault && <ReleaseFault fault={look.fault} app={app} env={env.name} />}
          </Form>
        )}
      </Section>
    </>
  );
}
