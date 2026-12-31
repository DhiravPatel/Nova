import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Dialog, Field, Form, Notice, Select, TextArea, View } from '@/ui';
import { environments, type Env, type Files, type Look, type Scope, type Taken } from './types.ts';

const pasted = '*text';
const envOf = (f: string): Env => (/prod/.test(f) ? 'production' : /test|stag/.test(f) ? 'test' : 'development');

/** Takes over an environment file (SCR-05): look, sort, store. */
export function Bring({ scopes, project, onClose }: { scopes: Scope[]; project: string | undefined; onClose: () => void }) {
  const t = useT('scr');
  const [place, setPlace] = useState(scopes.find((x) => x.id === project)?.id ?? scopes[0]?.id ?? '');
  const files = useWish<Files>('secrets.files', { project: place }, { on: 'file.*' });
  const [file, setFile] = useState('');
  const [env, setEnv] = useState<Env>('development');
  const [text, setText] = useState('');
  const [secret, setSecret] = useState<Record<string, boolean>>({});
  const [replace, setReplace] = useState(false);
  const [ignore, setIgnore] = useState(true);
  const [seen, setSeen] = useState<Look>();
  const source = { project: place, env, ...(file === pasted ? { text } : { file }) };
  const look = useAction<Record<string, unknown>, Look>('secrets.look', { faults: 'inline', onDone: (l) => { setSeen(l); setSecret(Object.fromEntries(l.entries.map((e) => [e.name, e.secret]))); } });
  const take = useAction<Record<string, unknown>, Taken>('secrets.import', { faults: 'inline', invalidate: ['secrets.list', 'projects.environment'], onDone: onClose, done: (o) => t('bring.done', { count: o.secrets.length + o.same, plain: o.plain }) });
  const back = useAction<{ project: string; id: string }>('secrets.file-back', { invalidate: 'secrets.files', done: () => t('bring.returned') });
  const list = files.data?.files;
  useEffect(() => { const f = list?.[0] ?? pasted; setFile(f); setEnv(envOf(f)); setSeen(undefined); }, [list]);
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('bring.title')} description={t('bring.body')}>
      <View state={files} skeleton="text">
        {(f) => seen ? (
          <Form submit={t('bring.verb')} busy={take.busy} fault={take.fault} onCancel={() => setSeen(undefined)} cancel={t('bring.again')}
            onSubmit={() => take.run({ ...source, ...(seen.version && { version: seen.version }), pick: seen.entries.map((e) => ({ name: e.name, secret: !!secret[e.name] })), ...(replace && { replace, ignore }) })}>
            {seen.wrong.length > 0 && <Notice tone="warning" title={t('bring.wrong', { count: seen.wrong.length, lines: seen.wrong.join(', ') })}>{t('bring.wrongBody')}</Notice>}
            {seen.open && <Notice tone="danger" title={t('bring.readable')}>{t('bring.readableBody')}</Notice>}
            <p>{t('bring.sort')}</p>
            <ul className="max-h-72 divide-y divide-line overflow-y-auto rounded-md border border-line px-3">
              {seen.entries.map((e) => (
                <li key={e.name} className="flex flex-wrap items-center gap-3 py-1.5">
                  <span className="min-w-0 flex-1"><Checkbox checked={!!secret[e.name]} onChange={(on) => setSecret((s) => ({ ...s, [e.name]: on }))} label={e.name} hint={e.empty ? t('bring.empty') : e.origin} /></span>
                  {e.example && <Badge tone="warning">{t('bring.example')}</Badge>}
                  {e.known !== 'new' && <Badge>{t(`bring.${e.known}`)}</Badge>}
                </li>
              ))}
            </ul>
            {seen.entries.length === 0 && <Notice>{t('bring.nothing')}</Notice>}
            {file !== pasted && env === 'development' && <Checkbox checked={replace} onChange={setReplace} label={t('bring.replace', { file: display(file) })} hint={t('bring.replaceHint')} />}
            {replace && <Checkbox checked={ignore} onChange={setIgnore} label={t('bring.ignore', { file: display(file) })} />}
          </Form>
        ) : (
          <Form submit={t('bring.look')} busy={look.busy} fault={look.fault} onCancel={onClose} onSubmit={() => look.run(source)}>
            {scopes.length > 1 && <Field label={t('store.place')} required><Select value={place} onChange={setPlace} options={scopes.map((x) => ({ value: x.id, label: x.name }))} /></Field>}
            <Field label={t('bring.file')} required><Select value={file} onChange={(x) => { setFile(x); setEnv(envOf(x)); }} options={[...f.files.map((x) => ({ value: x, label: display(x) })), { value: pasted, label: t('bring.pasted') }]} /></Field>
            {file === pasted && <Field label={t('bring.text')} required><TextArea mono rows={8} value={text} onChange={setText} /></Field>}
            <Field label={t('bring.env')} required><Select<Env> value={env} onChange={setEnv} options={environments.map((value) => ({ value, label: t(`env.${value}`) }))} /></Field>
            {f.kept.map((k) => <Notice key={k.id} title={t('bring.kept', { file: display(k.file), date: format.date(k.until) })}><Button small busy={back.busy} onClick={() => back.run({ project: place, id: k.id })}>{t('bring.back')}</Button></Notice>)}
          </Form>
        )}
      </View>
    </Dialog>
  );
}
