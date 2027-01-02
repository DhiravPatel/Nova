import { Ellipsis, Plus } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, notify, openApp, useAction, useWish, wish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Dialog, Field, Form, IconButton, Menu, Notice, PasswordInput, Section, Segmented, TextArea, TextInput, Time, View } from '@/ui';
import type { Earlier, Env, Environment, Project, Row, VariableSet } from './types.ts';

const environments: Env[] = ['development', 'test', 'production'];
const nameFits = (n: string) => /^[A-Za-z_][A-Za-z0-9_]{0,99}$/.test(n);
/** Names that usually hold a secret. The server says it of the names it knows. */
const looksSecret = (n: string) => /PASSW|SECRET|TOKEN|API_?KEY|PRIVATE_KEY|ACCESS_KEY|CREDENTIAL|_KEY$/i.test(n);

/** What the programs receive from outside, for each environment. */
export function Variables({ p }: { p: Project }) {
  const t = useT('prj');
  const [env, setEnv] = useState<Env>('development');
  const [at, setAt] = useState<Row | 'new'>();
  const [writing, setWriting] = useState(false);
  const [past, setPast] = useState<string>();
  const state = useWish<Environment>('projects.environment', { project: p.id, env }, { on: ['project.*', 'secret.*', 'file.*'], keep: true });
  const again = useAction<{ project: string }>('projects.restart');
  const remove = useAction<{ project: string; envs: Env[]; name: string; remove: true }, VariableSet>('projects.variables.set', {
    invalidate: 'projects.environment', done: (_, i) => t('variables.removed', { name: i.name }), undo: (o, i) => back(p.id, i.name, o),
  });
  const secrets = can('secrets.write');
  const counts = state.data?.counts ?? {};
  return (
    <Section title={t('variables.title')} description={t('variables.body')} actions={(
      <>
        <Button icon={Plus} onClick={() => setAt('new')}>{t('variables.add')}</Button>
        <Menu align="end" trigger={<IconButton icon={Ellipsis} label={t('variables.more')} />} items={[
          ...(secrets && p.mine ? [{ label: t('variables.bring'), run: () => openApp('secrets', { bring: true, project: p.id }) }] : []),
          { label: t('variables.write'), run: () => setWriting(true) },
        ]} />
      </>
    )}>
      <div className="mb-3 flex flex-wrap items-center gap-3">
        <Segmented<Env> label={t('variables.env')} value={env} onChange={setEnv} options={environments.map((value) => ({ value, label: counts[value] ? t('variables.count', { name: t(`variables.${value}`), count: counts[value] }) : t(`variables.${value}`) }))} />
        {env !== 'development' && <span className="text-small text-soft">{t('variables.onlyStart')}</span>}
      </div>
      <View state={state} skeleton="text">
        {(d) => (
          <>
            {d.stale.length > 0 && can('projects.run') && (
              <Notice tone="warning" title={t('variables.stale', { names: p.parts.filter((x) => d.stale.includes(x.id)).map((x) => x.name).join(', '), count: d.stale.length })}>
                <p>{t('variables.staleBody')}</p>
                <Button small busy={again.busy} onClick={() => again.run({ project: p.id })}>{t('variables.restart')}</Button>
              </Notice>
            )}
            {d.rows.length === 0 && <p className="text-soft">{t('variables.none')}</p>}
            <ul className="flex flex-col divide-y divide-line">
              {d.rows.map((r) => (
                <li key={r.name} className="flex flex-wrap items-center gap-3 py-1.5">
                  <span className="min-w-48 flex-1">
                    <span className="font-mono [overflow-wrap:anywhere]">{r.name}</span>
                    <span className="block text-small text-soft">{r.file ? t('variables.asked', { place: r.line ? `${display(r.file)}:${r.line}` : display(r.file) }) : t('variables.unasked')}</span>
                    {r.hint && <span className="block text-small text-warning">{t(`variables.${r.hint}`)}</span>}
                  </span>
                  <Value r={r} />
                  {r.from === 'secret'
                    ? can('secrets.read') && <Button small aria-label={`${t('variables.open')}: ${r.name}`} onClick={() => openApp('secrets', { secret: r.secret })}>{t('variables.open')}</Button>
                    : <Button small aria-label={`${t(r.from === 'nova' ? 'variables.change' : 'variables.enter')}: ${r.name}`} onClick={() => setAt(r)}>{t(r.from === 'nova' ? 'variables.change' : 'variables.enter')}</Button>}
                  {r.from === 'nova' && <Button small variant="quiet" aria-label={`${t('variables.earlier')}: ${r.name}`} onClick={() => setPast(r.name)}>{t('variables.earlier')}</Button>}
                  {r.from === 'nova' && <Button small variant="quiet" aria-label={`${t('variables.remove')}: ${r.name}`} onClick={() => remove.run({ project: p.id, envs: [env], name: r.name, remove: true })}>{t('variables.remove')}</Button>}
                </li>
              ))}
            </ul>
          </>
        )}
      </View>
      {at && <Edit p={p} env={env} row={at === 'new' ? undefined : at} secrets={secrets} onClose={() => setAt(undefined)} />}
      {past && <Past p={p} env={env} name={past} onClose={() => setPast(undefined)} />}
      {writing && <Write p={p} env={env} onClose={() => setWriting(false)} />}
    </Section>
  );
}

function Value({ r }: { r: Row }) {
  const t = useT('prj');
  if (r.from === 'nova') return <span className="max-w-72 truncate font-mono text-small" title={r.value}>{r.value}</span>;
  if (r.from === 'secret') return <Badge tone={r.off ? 'warning' : 'success'}>{t(r.off ? 'variables.off' : 'variables.secret')}</Badge>;
  if (r.from === 'file') return <Badge>{t('variables.file')}</Badge>;
  return <Badge tone={r.needed ? 'danger' : 'neutral'}>{t(r.needed ? 'variables.needed' : 'variables.missing')}</Badge>;
}

/** Puts back what stood in each environment before. */
function back(project: string, name: string, o: VariableSet) {
  if (o.stored) return { action: 'secrets.withdraw', input: { secrets: o.stored } };
  const was = Object.entries(o.before ?? {});
  const input = ([env, value]: [string, string | null]) => ({ project, name, envs: [env], ...(value === null ? { remove: true } : { value }) });
  if (was.length === 1) return { action: 'projects.variables.set', input: input(was[0]!) };
  return async () => { for (const x of was) await wish('projects.variables.set', input(x)); };
}

function Edit({ p, env, row, secrets, onClose }: { p: Project; env: Env; row: Row | undefined; secrets: boolean; onClose: () => void }) {
  const t = useT('prj');
  const [name, setName] = useState(row?.name ?? '');
  const [value, setValue] = useState(row?.value ?? '');
  const [chosen, setChosen] = useState<boolean>();
  const [envs, setEnvs] = useState<Env[]>([env]);
  const secret = secrets && (chosen ?? (row?.from !== 'nova' && (!!row?.private || looksSecret(name))));
  const set = useAction<Record<string, unknown>, VariableSet>('projects.variables.set', {
    faults: 'inline', invalidate: ['projects.environment', 'secrets.list'], onDone: onClose, done: (o) => t(o.hint ? 'variables.addressSaved' : 'variables.saved', { name: name.trim() }), undo: (o) => back(p.id, name.trim(), o),
  });
  return (
    <Dialog open sticky onClose={onClose} title={t('variables.title2', { env: t(`variables.${env}`) })}>
      <Form submit={t('variables.save')} busy={set.busy} fault={set.fault} onCancel={onClose} onSubmit={() => set.run({ project: p.id, envs, name: name.trim(), value, secret })}>
        {row ? <p className="font-mono font-semibold [overflow-wrap:anywhere]">{name}</p>
          : <Field label={t('variables.name')} hint={t('variables.nameHint')} required check={() => (nameFits(name.trim()) ? null : t('variables.nameWrong'))}><TextInput mono autoFocus value={name} onChange={setName} autoComplete="off" /></Field>}
        <Field label={t('variables.value')} hint={secret ? undefined : t('variables.valueHint')} required={secret}>
          {secret ? <PasswordInput autoFocus={!!row} value={value} onChange={setValue} autoComplete="off" />
            : value.includes('\n') ? <TextArea mono rows={5} value={value} onChange={setValue} /> : <TextInput mono autoFocus={!!row} value={value} onChange={setValue} autoComplete="off" />}
        </Field>
        {secrets && <Checkbox checked={secret} onChange={setChosen} label={t('variables.isSecret')} hint={t('variables.secretHint')} />}
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 font-semibold">{t('variables.also')}</legend>
          {environments.filter((e) => e !== env).map((e) => <Checkbox key={e} checked={envs.includes(e)} onChange={(on) => setEnvs((l) => (on ? [...l, e] : l.filter((x) => x !== e)))} label={t(`variables.${e}`)} />)}
        </fieldset>
        {secret && envs.length > 1 && envs.includes('production') && <Notice tone="warning" title={t('variables.separate')} />}
      </Form>
    </Dialog>
  );
}

/** What stood in a variable before, with the way back. */
function Past({ p, env, name, onClose }: { p: Project; env: Env; name: string; onClose: () => void }) {
  const t = useT('prj');
  const state = useWish<{ values: Earlier[] }>('projects.variables.earlier', { project: p.id, env, name });
  const use = useAction<Record<string, unknown>, VariableSet>('projects.variables.set', {
    invalidate: 'projects.environment', onDone: onClose, done: () => t('variables.saved', { name }), undo: (o) => back(p.id, name, o),
  });
  return (
    <Dialog open onClose={onClose} title={t('variables.earlierTitle', { name })} description={t(`variables.${env}`)}>
      <View state={state} skeleton="text">
        {(d) => (d.values.length < 2 ? <p className="text-soft">{t('variables.noEarlier')}</p> : (
          <ul className="flex flex-col divide-y divide-line">
            {d.values.map((v, i) => (
              <li key={`${v.at}${i}`} className="flex flex-wrap items-center gap-3 py-2">
                <span className="min-w-0 flex-1">
                  {v.gone ? <span className="text-soft">{t('variables.wasRemoved')}</span> : <span className="font-mono whitespace-pre-wrap [overflow-wrap:anywhere]">{v.value}</span>}
                  <span className="block text-small text-soft">{v.by ? `${v.by} · ` : ''}<Time at={v.at} /></span>
                </span>
                {i === 0 ? <Badge>{t('variables.now')}</Badge>
                  : !v.gone && <Button small busy={use.busy} aria-label={`${t('variables.useThis')}: ${v.value}`} onClick={() => use.run({ project: p.id, envs: [env], name, value: v.value })}>{t('variables.useThis')}</Button>}
              </li>
            ))}
          </ul>
        ))}
      </View>
    </Dialog>
  );
}

function Write({ p, env, onClose }: { p: Project; env: Env; onClose: () => void }) {
  const t = useT('prj');
  const [file, setFile] = useState(env === 'development' ? '.env.local' : `.env.${env}.local`);
  const make = useAction<{ project: string; env: Env; file: string }, { file: string; count: number; absent: string[] }>('projects.variables.file', {
    faults: 'inline', onDone: (o) => { onClose(); notify({ tone: 'success', text: t(o.absent.length ? 'variables.writtenLess' : 'variables.written', { file: o.file, count: o.count, names: o.absent.join(', ') }) }); },
  });
  return (
    <Dialog open onClose={onClose} title={t('variables.write')} description={t('variables.writeBody', { env: t(`variables.${env}`) })}>
      <Form submit={t('variables.writeVerb')} busy={make.busy} fault={make.fault} onCancel={onClose} onSubmit={() => make.run({ project: p.id, env, file: file.trim() })}>
        <Field label={t('variables.writeFile')} required check={() => (/^\.env(\.[\w.-]+)?$/.test(file.trim()) ? null : t('variables.writeWrong'))}><TextInput mono autoFocus value={file} onChange={setFile} /></Field>
      </Form>
    </Dialog>
  );
}
