import { ArrowLeft, KeyRound, Plus, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Code, Dialog, Field, Form, IconButton, List, Notice, Page, PasswordInput, TextInput, Time, Toolbar, View } from '@/ui';
import { ProjectField, useProjectNames } from '../frame.tsx';
import type { Registry, SignIn } from './types.ts';

/** Accesses to registries. Their tokens lie encrypted in NOVA and never come back to the browser. */
export function Registries({ back, engine }: { back: () => void; engine?: string }) {
  const t = useT('ctr');
  const [edit, setEdit] = useState<Partial<Registry> | null>(null);
  const named = useProjectNames();
  const state = useWish<{ registries: Registry[] }>('registries.list', {}, { on: ['registry.*'] });
  const drop = useAction<{ id: string; name: string }, object>('registries.remove', { ask: (i) => ({ title: t('reg.removeTitle', { name: i.name }), body: t('reg.removeBody'), verb: t('reg.removeVerb'), keep: t('reg.keep') }), done: (_, i) => t('reg.removed', { name: i.name }), invalidate: 'registries.list' });
  return (
    <Page toolbar={<Toolbar label={t('bar')}><IconButton icon={ArrowLeft} label={t('images.back')} onClick={back} /><h2 className="font-semibold">{t('images.registries')}</h2><Toolbar.Space /><Button variant="primary" icon={Plus} disabledReason={engine ? undefined : t('none.engine')} onClick={() => setEdit({})}>{t('reg.add')}</Button></Toolbar>}>
      {engine && <Found engine={engine} />}
      <View state={state} isEmpty={(d) => !d.registries.length} empty={{ icon: KeyRound, title: t('reg.none'), body: t('reg.noneBody'), action: engine ? { label: t('reg.add'), run: () => setEdit({}) } : undefined }}>
        {(d) => (
          <List label={t('images.registries')} items={d.registries} itemKey={(r) => r.id} render={(r) => (
            <div className="flex flex-wrap items-center gap-3">
              <div className="min-w-0 flex-1 basis-56"><p className="flex flex-wrap items-center gap-2 font-semibold [overflow-wrap:anywhere]">{r.address}{r.project && <Badge>{named(r.project) || t('project')}</Badge>}</p><p className="text-small text-soft">{t('reg.as', { user: r.user })} <Time at={r.at} />, {r.by}</p></div>
              <Button small aria-label={t('reg.renewOf', { name: r.address })} onClick={() => setEdit(r)}>{t('reg.renew')}</Button>
              <IconButton icon={Trash2} label={t('reg.removeTitle', { name: r.address })} onClick={() => void drop.run({ id: r.id, name: r.address })} />
            </div>
          )} />
        )}
      </View>
      {edit && engine && <Connect engine={engine} old={edit} onClose={() => setEdit(null)} />}
    </Page>
  );
}

/** Passwords that a sign-in in a terminal left readable. NOVA keeps them encrypted, and the file can forget them. */
function Found({ engine }: { engine: string }) {
  const t = useT('ctr');
  const [forget, setForget] = useState(true);
  const state = useWish<{ found: SignIn[] }>('registries.found');
  const take = useAction<{ engine: string; file: string; entry: string; forget: boolean }, Registry & { forgotten: boolean }>('registries.take', { done: (o, i) => t(i.forget && !o.forgotten ? 'reg.takenStays' : 'reg.taken', { name: o.address, file: i.file }), invalidate: ['registries.list', 'registries.found'] });
  const list = state.data?.found ?? [];
  if (!list.length) return null;
  return (
    <div className="p-(--pad)">
      <Notice tone="warning" title={t('reg.found', { count: list.length })}>
        <p>{t('reg.foundBody')}</p>
        <div className="my-2"><Checkbox checked={forget} onChange={setForget} label={t('reg.forget')} hint={t('reg.forgetHint')} /></div>
        <ul className="flex flex-col gap-2">
          {list.map((s) => <li key={s.file + s.entry} className="flex flex-wrap items-center gap-2"><span className="min-w-0 [overflow-wrap:anywhere]">{s.address}, {t('reg.as', { user: s.user })} <Code>{`~/${s.file}`}</Code></span><Button small busy={take.busy} aria-label={t('reg.takeOf', { name: s.address })} onClick={() => void take.run({ engine, file: s.file, entry: s.entry, forget })}>{t('reg.take')}</Button></li>)}
        </ul>
      </Notice>
    </div>
  );
}

function Connect({ engine, old, onClose }: { engine: string; old: Partial<Registry>; onClose: () => void }) {
  const t = useT('ctr');
  const [address, setAddress] = useState(old.address ?? '');
  const [who, setWho] = useState(old.user ?? '');
  const [password, setPassword] = useState('');
  const [project, setProject] = useState(old.project ?? '');
  const act = useAction<object, Registry>('registries.connect', { faults: 'inline', invalidate: 'registries.list', done: (o) => t('reg.added', { name: o.address }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={old.id ? t('reg.renewOf', { name: old.address! }) : t('reg.add')} description={t('reg.body')}>
      <Form submit={t('reg.do')} busy={act.busy} fault={act.fault} onCancel={onClose} onSubmit={() => void act.run({ engine, address, user: who, password, ...(project && { project }) })}>
        <Field label={t('reg.address')} required hint={t('reg.addressHint')}><TextInput mono autoFocus={!old.id} readOnly={!!old.id} value={address} onChange={setAddress} /></Field>
        <Field label={t('reg.user')} required><TextInput autoComplete="off" value={who} onChange={setWho} /></Field>
        <Field label={t('reg.token')} required hint={t('reg.tokenHint')}><PasswordInput autoComplete="off" value={password} onChange={setPassword} /></Field>
        {!old.id && <ProjectField value={project} onChange={setProject} hint={t('reg.projectHint')} />}
      </Form>
    </Dialog>
  );
}
