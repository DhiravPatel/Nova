import { MessageSquare, History, UserPlus, UserRoundPlus } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useAction, useHere, useWish } from '@/sdk';
import { Button, Combobox, Dialog, Field, Form, Notice, Page, Section, Select, State as Mark, TextInput, View } from '@/ui';
import type { Member, Members, MemberSet, Project } from './types.ts';

interface Set { project: string; person: string; role: string; until?: string; anyway?: boolean }
const HOURS = ['', '8', '24', '168', '720'] as const;

/** Who works on a project, with which role, and who has it open now (PRJ-07). */
export function PeopleTab({ p }: { p: Project }) {
  const t = useT('prj');
  const state = useWish<Members>('projects.members', { project: p.id }, { on: ['project.member-changed', 'person.*', 'guest.*'], keep: true });
  const [add, setAdd] = useState(false);
  const here = useHere('project', p.id);
  const undo = (out: MemberSet, i: { project: string; person: string }) => ({ action: out.before ? 'projects.members.set' : 'projects.members.remove', input: { project: i.project, person: out.person, ...(out.before && { role: out.before, anyway: true }) } });
  const set = useAction<Set, MemberSet>('projects.members.set', { done: (o) => t('people.changed', { name: o.name, role: role(t, o.role) }), undo: (o, i) => (i.until ? null : undo(o, i)) });
  const remove = useAction<{ project: string; person: string; name: string }, MemberSet>('projects.members.remove', { done: (o) => t('people.removed', { name: o.name }), undo, ask: (i) => ({ title: t('people.removeAsk', { name: i.name }), body: t('people.removeBody'), verb: t('people.remove'), keep: t('people.keep') }) });
  return (
    <Page padded>
      <View state={state}>
        {(d) => (
          <>
            <Section title={t('people.title')} description={t('people.about')} actions={d.may && <Button icon={UserPlus} onClick={() => setAdd(true)}>{t('people.add')}</Button>}>
              <ul aria-label={t('people.title')} className="flex flex-col divide-y divide-line">
                {d.members.map((m) => <li key={m.person} className="flex flex-wrap items-center gap-x-3 gap-y-1 py-2">
                  <span className="min-w-0 flex-1 basis-40 [overflow-wrap:anywhere]">{m.name}{m.self && <span className="text-soft"> {t('people.you')}</span>}{note(t, m, d) && <span className="block text-small text-soft">{note(t, m, d)}</span>}</span>
                  {here.some((h) => h.person === m.person) && <Mark tone="success">{t('people.here')}</Mark>}
                  {m.may && !m.whole ? <Select small label={t('people.roleOf', { name: m.name })} value={m.role ?? ''} onChange={(r) => set.run({ project: p.id, person: m.person, role: r, ...(m.until && { until: m.until }) })} options={[...new Set([...(m.role ? [m.role] : []), ...d.roles])].map((r) => ({ value: r, label: role(t, r) }))} /> : <span>{role(t, m.role ?? '')}</span>}
                  {m.may && !m.whole && <Button small onClick={() => remove.run({ project: p.id, person: m.person, name: m.name })} aria-label={t('people.removeName', { name: m.name })}>{t('people.remove')}</Button>}
                </li>)}
              </ul>
            </Section>
            <Section title={t('people.together')}>
              <div className="flex flex-wrap gap-2">
                {can('collab.comment') && <Button icon={MessageSquare} onClick={() => openApp('together', { tab: 'comments', kind: 'project', id: p.id, name: p.name })}>{t('people.comments')}</Button>}
                <Button icon={History} onClick={() => openApp('together', { tab: undefined, project: p.id })}>{t('people.activity')}</Button>
                {can('collab.guest') && <Button icon={UserRoundPlus} onClick={() => openApp('together', { tab: 'guests', project: p.id, invite: true })}>{t('people.guest')}</Button>}
              </div>
            </Section>
            {add && <AddDialog p={p} d={d} onClose={() => setAdd(false)} />}
          </>
        )}
      </View>
    </Page>
  );
}

type T = ReturnType<typeof useT>;
const role = (t: T, r: string) => (t.has(`people.role.${r}`) ? t(`people.role.${r}`) : r || t('people.single'));
const note = (t: T, m: Member, d: Members) => [m.whole && t('people.whole'), m.single && m.role && t('people.single'), d.may && !m.account && !m.whole && t('people.noAccount'), m.until && t('people.until', { time: format.dateTime(m.until) })].filter(Boolean).join(' · ');

function AddDialog({ p, d, onClose }: { p: Project; d: Members; onClose: () => void }) {
  const t = useT('prj');
  const [person, setPerson] = useState('');
  const [role_, setRole] = useState(d.roles.includes('Viewer') ? 'Viewer' : d.roles[0] ?? '');
  const [hours, setHours] = useState<(typeof HOURS)[number]>('');
  const set = useAction<Set, MemberSet>('projects.members.set', { faults: 'inline', done: (o) => t('people.added', { name: o.name }), onDone: onClose, undo: (o) => ({ action: 'projects.members.remove', input: { project: p.id, person: o.person } }) });
  const go = (anyway?: boolean) => set.run({ project: p.id, person: person.trim(), role: role_, ...(hours && { until: new Date(Date.now() + Number(hours) * 3600_000).toISOString() }), ...(anyway && { anyway }) });
  const bare = set.fault?.code === 'PRJ-07-E1';
  const manage = set.fault?.data?.['manage'] === true;
  return (
    <Dialog open sticky onClose={onClose} title={t('people.add')} description={t('people.addAbout', { name: p.name })}>
      <Form submit={t('people.addGo')} busy={set.busy} fault={bare ? null : set.fault} onCancel={onClose} onSubmit={() => go()}>
        {bare && set.fault && (
          <Notice tone="warning" title={set.fault.message} {...(manage && { action: { label: t('people.makeAccount'), run: () => openApp('people', {}) } })}>
            {set.fault.next}<div className="mt-2"><Button small onClick={() => void go(true)}>{t('people.anyway')}</Button></div>
          </Notice>
        )}
        {d.roster ? <Field label={t('people.person')} required><Combobox strict value={person} onChange={setPerson} options={d.people.map((x) => ({ value: x.person, label: x.name }))} /></Field>
          : <Field label={t('people.userName')} hint={t('people.userNameHint')} required><TextInput value={person} onChange={setPerson} autoComplete="off" /></Field>}
        <Field label={t('people.roleLabel')} hint={t.has(`people.means.${role_}`) ? t(`people.means.${role_}`) : undefined}><Select value={role_} onChange={setRole} options={d.roles.map((r) => ({ value: r, label: role(t, r) }))} /></Field>
        <Field label={t('people.time')}><Select value={hours} onChange={setHours} options={HOURS.map((h) => ({ value: h, label: h ? format.duration(Number(h) * 3600_000) : t('people.always') }))} /></Field>
        {role_ === 'Developer' && d.account && <p className="text-small text-soft">{t('people.files', { account: d.account })}</p>}
      </Form>
    </Dialog>
  );
}
