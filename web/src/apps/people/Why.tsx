import { useState } from 'react';
import { useT } from '@/i18n';
import { askForAccess, useCan, useWish } from '@/sdk';
import { Button, Combobox, DecisionView, Dialog, DialogView, Field, Form, Select, TextInput, View, type AccessDecision } from '@/ui';
import type { Permission, Person, RoleInfo, Scope, ScopeKind } from './types.ts';
import { live, Pick, useRoles } from './work.tsx';

const kinds: ScopeKind[] = ['everything', 'project', 'environment', 'folder', 'container', 'database', 'service'];

/** Every permission once, in the order of its sentence. */
export function allPermissions(roles: RoleInfo[]): Permission[] {
  const all = new Map(roles.flatMap((r) => r.permissions).map((p) => [p.name, p]));
  return [...all.values()].sort((a, b) => a.allows.localeCompare(b.allows));
}

interface Question { person: string; permission: string; object?: { kind: string; id?: string; env?: string }; path?: string }

/** "Why can Sam do this?" The answer comes from the same function that decides (PRM-10). */
export function WhyDialog({ person, onClose }: { person: Person; onClose: () => void }) {
  const t = useT('prm');
  const roles = useRoles();
  return (
    <Dialog open onClose={onClose} title={t(person.self ? 'why.titleSelf' : 'why.title', { name: person.name })} description={t('why.about')}>
      <DialogView state={roles} skeleton="text">{(r) => <Ask person={person} list={allPermissions(r)} />}</DialogView>
    </Dialog>
  );
}

function Ask({ person, list }: { person: Person; list: Permission[] }) {
  const t = useT('prm');
  const manage = useCan('people.manage');
  const [text, setText] = useState('');
  const [kind, setKind] = useState<ScopeKind>('everything');
  const [object, setObject] = useState<Scope | null>(null);
  const [path, setPath] = useState('');
  const [asked, setAsked] = useState<Question>();
  // Both the sentence and the short name can be typed.
  const chosen = list.find((p) => p.allows === text || p.name === text);
  return (
    <div className="flex flex-col gap-4">
      <Form submit={t('why.submit')} onSubmit={() => setAsked({ person: person.id, permission: chosen!.name, object: kind === 'everything' || !object ? undefined : { kind: object.kind, id: object.id, env: object.env }, path: path.trim() || undefined })}>
        <Field label={t('why.what')} hint={t('why.whatHint')} required check={() => (text && !chosen ? t('why.choose') : null)}>
          <Combobox value={text} onChange={setText} options={list.map((p) => ({ value: p.allows, label: p.allows, hint: p.name }))} autoFocus />
        </Field>
        {manage && (
          <>
            <Field label={t('why.where')} required><Select value={kind} onChange={(k) => { setKind(k); setObject(null); }} options={kinds.map((k) => ({ value: k, label: t(`scope.kinds.${k}`) }))} /></Field>
            {kind !== 'everything' && <Pick key={kind} kind={kind} value={object} onChange={setObject} label={t(`scope.name.${kind}`)} required />}
          </>
        )}
        <Field label={t('why.path')} hint={t('why.pathHint')}><TextInput mono value={path} onChange={setPath} autoComplete="off" /></Field>
      </Form>
      {asked && <Answer key={JSON.stringify(asked)} q={asked} self={person.self} />}
    </div>
  );
}

function Answer({ q, self }: { q: Question; self: boolean }) {
  const t = useT('prm');
  const state = useWish<AccessDecision>('prm.why', q, { on: live });
  return (
    <section aria-label={t('why.answer')} className="rounded-md border border-line p-3">
      <View state={state} skeleton="text">
        {(d) => <div className="flex flex-col gap-3"><DecisionView decision={d} />{self && !d.allowed && <Button className="self-start" onClick={() => askForAccess({ permission: q.permission, object: q.object })}>{t('why.ask')}</Button>}</div>}
      </View>
    </section>
  );
}
