import { useState } from 'react';
import { useT } from '@/i18n';
import { notify, useAction, useUnsaved } from '@/sdk';
import { Checkbox, Dialog, Disclosure, Field, FileButton, Form, Notice, NumberInput, PasswordInput, Segmented, Select, TextArea, TextInput } from '@/ui';
import { environments, kinds, type Env, type Kind, type Scope, type StoreOut } from './types.ts';

export type How = 'generate' | 'enter' | 'lines';
export interface NewValue { how: How; value: string; length: number; file?: string }
export const noValue: NewValue = { how: 'generate', value: '', length: 32 };
export const sent = (v: NewValue) => (v.how === 'generate' ? { generate: true, length: v.length } : { value: v.value });

/** A new value: generated, typed, or with several lines from a file. */
export function ValueFields({ v, onChange, only }: { v: NewValue; onChange: (v: NewValue) => void; only?: How[] }) {
  const t = useT('scr');
  const hows = only ?? (['generate', 'enter', 'lines'] as const);
  return (
    <>
      <Field label={t('value.how')}><Segmented<How> label={t('value.how')} value={v.how} onChange={(how) => onChange({ ...v, how, value: '', file: undefined })} options={hows.map((value) => ({ value, label: t(`value.${value}`) }))} /></Field>
      {v.how === 'generate' && <Field label={t('value.length')} hint={t('value.lengthHint')} required><NumberInput value={v.length} min={12} max={256} onChange={(n) => onChange({ ...v, length: n ?? 32 })} /></Field>}
      {v.how === 'enter' && <Field label={t('value.label')} required><PasswordInput value={v.value} onChange={(value) => onChange({ ...v, value })} autoComplete="off" /></Field>}
      {v.how === 'lines' && (
        <>
          {v.file ? <Notice title={t('value.fromFile', { name: v.file })} onClose={() => onChange({ ...v, value: '', file: undefined })} />
            : <Field label={t('value.label')} hint={t('value.linesHint')} required><TextArea mono rows={6} value={v.value} onChange={(value) => onChange({ ...v, value })} /></Field>}
          <div><FileButton onFiles={(f) => void f[0]?.text().then((value) => onChange({ ...v, value, file: f[0]!.name }))}>{t('value.file')}</FileButton></div>
        </>
      )}
    </>
  );
}

export function StoreDialog({ scopes, server, project, onClose }: { scopes: Scope[]; server: boolean; project: string | undefined; onClose: () => void }) {
  const t = useT('scr');
  const [place, setPlace] = useState(project ?? scopes[0]?.id ?? '');
  const [name, setName] = useState('');
  const [envs, setEnvs] = useState<Env[]>(['development']);
  const [v, setV] = useState<NewValue>(noValue);
  const [use, setUse] = useState(true);
  const [kind, setKind] = useState<Kind | ''>('');
  const [ends, setEnds] = useState('');
  const [note, setNote] = useState('');
  const [hidden, setHidden] = useState(false);
  useUnsaved(name || v.value ? { name: t('store.title') } : null);
  const programs = scopes.find((x) => x.id === place)?.programs ?? [];
  const save = useAction<Record<string, unknown>, StoreOut>('secrets.store', {
    faults: 'inline', invalidate: 'secrets.list', done: () => t('store.done', { name }), undo: (o) => ({ action: 'secrets.withdraw', input: { secrets: o.secrets } }),
    onDone: (o) => { for (const h of o.hints) notify({ tone: h === 'leaked' || h === 'shared' ? 'warning' : 'info', text: t(`hint.${h}`, { name }), key: `scr-${h}` }); onClose(); },
  });
  const go = (more: Record<string, unknown> = {}) => save.run({
    ...sent(v), name: name.trim(), note, hidden, ...(kind && { kind }), ...(ends && { ends }), ...(place ? { project: place, envs, use: use && programs.length ? ['*'] : [] } : {}), ...more,
  });
  const f = save.fault;
  const again = f?.code === 'SCR-01-E2' ? { label: t('store.replace'), run: () => go({ replace: true }) } : f?.code === 'SCR-01-E1' || f?.code === 'SCR-SPACES' ? { label: t('store.anyway'), run: () => go({ anyway: true }) } : undefined;
  return (
    <Dialog open sticky onClose={onClose} title={t('store.title')} description={t('store.body')}>
      <Form submit={t('store.verb')} busy={save.busy} fault={again ? null : f} onCancel={onClose} onSubmit={() => go()}>
        {again && f && <Notice tone="warning" title={f.message} action={again}>{f.next}</Notice>}
        <Field label={t('store.place')} required><Select value={place} onChange={setPlace} options={[...scopes.map((x) => ({ value: x.id, label: x.name })), ...(server ? [{ value: '', label: t('server') }] : [])]} /></Field>
        <Field label={t('col.name')} hint={t('store.nameHint')} required check={() => (/^[A-Za-z_][A-Za-z0-9_]{0,99}$/.test(name.trim()) ? null : t('store.nameWrong'))}><TextInput mono autoFocus value={name} onChange={setName} autoComplete="off" /></Field>
        {place !== '' && (
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1 font-semibold">{t('store.envs')}</legend>
            {environments.map((e) => <Checkbox key={e} checked={envs.includes(e)} onChange={(on) => setEnvs((l) => (on ? [...l, e] : l.filter((x) => x !== e)))} label={t(`env.${e}`)} />)}
            {envs.length > 1 && envs.includes('production') && <Notice tone="warning">{t('store.separate')}</Notice>}
          </fieldset>
        )}
        <ValueFields v={v} onChange={setV} />
        {place !== '' && programs.length > 0 && <Checkbox checked={use} onChange={setUse} label={t('store.use')} hint={t('store.useHint', { names: programs.map((x) => x.name).join(', ') })} />}
        <Disclosure title={t('store.more')}>
          <div className="flex flex-col gap-4">
            <Field label={t('col.kind')} hint={t('store.kindHint')}><Select<Kind | ''> value={kind} onChange={setKind} options={[{ value: '', label: t('store.kindAuto') }, ...kinds.map((value) => ({ value, label: t(`kind.${value}`) }))]} /></Field>
            <Field label={t('store.ends')} hint={t('store.endsHint')}><TextInput type="date" value={ends} onChange={setEnds} /></Field>
            <Field label={t('store.note')}><TextInput value={note} onChange={setNote} /></Field>
            <Checkbox checked={hidden} onChange={setHidden} label={t('store.hidden')} hint={t('store.hiddenHint')} />
          </div>
        </Disclosure>
        {place !== '' && envs.length === 0 && <Notice tone="warning">{t('store.noEnv')}</Notice>}
      </Form>
    </Dialog>
  );
}
