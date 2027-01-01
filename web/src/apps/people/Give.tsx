import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction } from '@/sdk';
import { Dialog, DialogView, Field, Form, Notice, scopeInside, Select, TextInput } from '@/ui';
import type { Access, Person, Remind, Role, RoleInfo, Scope } from './types.ts';
import { accessName, Effect, endMoment, endOf, EndFields, noEnd, oneProject, reads, roleOptions, ScopeFields, stays, useRoles, type End } from './work.tsx';

/** Gives a role, changes one, or gives an earlier one back (PRM-03). */
export function GiveDialog({ person, from, replace, onClose }: { person: Person; from?: Access; replace?: boolean; onClose: () => void }) {
  const t = useT('prm');
  const roles = useRoles();
  const title = t(replace ? 'give.change' : from ? 'give.again' : 'give.title', { name: person.name });
  return (
    <Dialog open sticky size="large" onClose={onClose} title={title}>
      <DialogView state={roles} skeleton="text">{(r) => <GiveForm person={person} from={from} replace={replace} roles={r} onClose={onClose} />}</DialogView>
    </Dialog>
  );
}

function GiveForm({ person, from, replace, roles, onClose }: { person: Person; from?: Access; replace?: boolean; roles: RoleInfo[]; onClose: () => void }) {
  const t = useT('prm');
  const may = roles.filter((r) => r.mayGive);
  const first = [from?.role, 'Developer' as const].find((x) => x && may.some((r) => r.name === x)) ?? may[0]?.name ?? 'Viewer';
  const [role, setRole] = useState<Role>(first);
  const [scope, setScope] = useState<Scope | null>(stays(first, from?.scope ?? null));
  const [except, setExcept] = useState<Scope[]>(from?.except ?? []);
  const r = roles.find((x) => x.name === role)!;
  // An end that has passed is not offered again.
  const keep = from?.until && from.until > new Date().toISOString() ? from.until : undefined;
  const [end, setEnd] = useState<End>(() => (keep ? endOf(from) : r.needsEnd ? { ...noEnd, choice: '7' } : noEnd));
  const [reason, setReason] = useState('');
  const reach: Scope | null = r.whole ? { kind: 'everything' } : scope;
  const give = useAction<Record<string, unknown>, Access>('prm.access.give', {
    faults: 'inline', invalidate: reads, onDone: onClose,
    ask: () => ({ title: t('give.ask', { name: person.name, role }), body: t('give.askBody', { scope: reach ? scopeInside(reach) : '' }), verb: t('give.submit'), keep: t('give.keep') }),
    done: (a) => t('give.done', { name: person.name, what: accessName(t, a) }),
  });
  const past = give.fault?.code === 'PRM-06-E1';
  return (
    <Form submit={t('give.submit')} busy={give.busy} fault={past ? null : give.fault} onCancel={onClose}
      onSubmit={() => give.run({ person: person.id, name: person.name, role, scope: reach, except: r.whole ? [] : except, until: endMoment(end, keep), remind: end.remind, reason: reason.trim() || undefined, replaces: replace ? from?.id : undefined })}>
      <Field label={t('role.label')} required>
        <Select value={role} onChange={(v) => { setRole(v); setScope(stays(v, scope)); if (roles.find((x) => x.name === v)!.needsEnd && end.choice === 'never') setEnd({ ...end, choice: '7' }); }} options={roleOptions(t, roles)} />
      </Field>
      <ScopeFields scope={scope} except={except} onScope={setScope} onExcept={setExcept} whole={r.whole} key={oneProject(role) ? 'one' : 'any'} one={oneProject(role)} />
      <EndFields value={end} onChange={setEnd} needed={r.needsEnd} keep={keep} error={past ? give.fault!.message : undefined} />
      <Effect input={{ person: person.id, role, scope: reach, except, replaces: replace ? from?.id : undefined }} name={person.name} />
      <Field label={t('give.reason')} hint={t('give.reasonHint')}><TextInput value={reason} onChange={setReason} maxLength={500} /></Field>
    </Form>
  );
}

/** Another part of the server for the same right (PRM-05). */
export function ScopeDialog({ person, access, onClose }: { person: Person; access: Access; onClose: () => void }) {
  const t = useT('prm');
  const [scope, setScope] = useState<Scope | null>(access.scope.kind === 'everything' ? null : access.scope);
  const [except, setExcept] = useState<Scope[]>(access.except);
  const base = { person: person.id, name: person.name, access: access.id };
  const change = useAction<Record<string, unknown>, { access: Access; before: { scope: Scope; except: Scope[] } }>('prm.access.scope', {
    faults: 'inline', invalidate: reads, onDone: onClose,
    done: (o) => t('scope.done', { what: accessName(t, access), name: person.name, scope: scopeInside(o.access.scope) }),
    // The whole server is only given as a new right, so there is no quick way back to it.
    undo: (o) => (o.before.scope.kind === 'everything' ? null : { action: 'prm.access.scope', input: { ...base, access: o.access.id, ...o.before } }),
  });
  return (
    <Dialog open sticky onClose={onClose} title={t('scope.change', { what: accessName(t, access) })} description={t('scope.changeBody', { name: person.name, scope: scopeInside(access.scope) })}>
      <Form submit={t('scope.submit')} busy={change.busy} fault={change.fault} onCancel={onClose} onSubmit={() => change.run({ ...base, scope, except })}>
        <ScopeFields scope={scope} except={except} onScope={setScope} onExcept={setExcept} everything={false} one={oneProject(access.role)} />
        {access.role && scope && <Effect input={{ person: person.id, role: access.role, scope, except, replaces: access.id }} name={person.name} />}
      </Form>
    </Dialog>
  );
}

/** Another end for the same right (PRM-06). */
export function EndDialog({ person, access, needed, onClose }: { person: Person; access: Access; needed: boolean; onClose: () => void }) {
  const t = useT('prm');
  const [end, setEnd] = useState<End>(() => (needed && !access.until ? { ...noEnd, choice: '7' } : endOf(access)));
  const base = { person: person.id, name: person.name, access: access.id };
  const change = useAction<Record<string, unknown>, { access: Access; before: { until?: string; remind: Remind } }>('prm.access.until', {
    faults: 'inline', invalidate: reads, onDone: onClose, done: (o) => t(o.access.until ? 'end.done' : 'end.doneNever', { what: accessName(t, access), name: person.name }),
    undo: (o) => ({ action: 'prm.access.until', input: { ...base, access: o.access.id, ...o.before } }),
  });
  const past = change.fault?.code === 'PRM-06-E1';
  return (
    <Dialog open onClose={onClose} title={t('end.change', { what: accessName(t, access) })}>
      <Form submit={t('end.submit')} busy={change.busy} fault={past ? null : change.fault} onCancel={onClose} onSubmit={() => change.run({ ...base, until: endMoment(end, access.until), remind: end.remind })}>
        <EndFields value={end} onChange={setEnd} needed={needed} keep={access.until} error={past ? change.fault!.message : undefined} />
        <Notice tone="neutral">{t('end.about')}</Notice>
      </Form>
    </Dialog>
  );
}
