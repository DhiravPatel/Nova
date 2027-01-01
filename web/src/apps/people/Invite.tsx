import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Button, Choice, CodeBlock, Dialog, DialogView, Field, Form, Notice, NumberInput, Select, TextInput } from '@/ui';
import { InvitationFacts } from './People.tsx';
import type { AccountChoice, Invitations, Invited, LinuxAccount, Role, RoleInfo, Scope } from './types.ts';
import { Effect, endMoment, EndFields, FullControl, noEnd, oneProject, roleOptions, ScopeFields, stays, useRoles, type End } from './work.tsx';

const linkOf = (token: string) => `${location.origin}/#/invite/${encodeURIComponent(token)}`;

/** Invites a person: who, with which role, where, and for how long (PRM-01). */
export function InviteDialog({ info, onClose }: { info: Invitations | undefined; onClose: () => void }) {
  const t = useT('prm');
  const roles = useRoles();
  const [made, setMade] = useState<Invited>();
  if (made) return <LinkDialog made={made} onClose={onClose} />;
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('invite.title')} description={t('invite.about')}>
      <DialogView state={roles} skeleton="text">{(r) => (info ? <InviteForm roles={r} info={info} onMade={setMade} onClose={onClose} /> : <p role="status" className="text-soft">{t('invite.reading')}</p>)}</DialogView>
    </Dialog>
  );
}

const DAYS = [1, 3, 7, 14];

function InviteForm({ roles, info, onMade, onClose }: { roles: RoleInfo[]; info: Invitations; onMade: (i: Invited) => void; onClose: () => void }) {
  const t = useT('prm');
  const [name, setName] = useState('');
  const [email, setEmail] = useState('');
  const [role, setRole] = useState<Role>(info.standard.role);
  const [scope, setScope] = useState<Scope | null>(null);
  const [except, setExcept] = useState<Scope[]>([]);
  const r = roles.find((x) => x.name === role)!;
  const [end, setEnd] = useState<End>(() => (r.needsEnd ? { ...noEnd, choice: '7' } : noEnd));
  const [how, setHow] = useState<AccountChoice['how']>('new');
  const [linux, setLinux] = useState('');
  const std = info.standard.hours;
  const [valid, setValid] = useState(std % 24 === 0 && DAYS.includes(std / 24) ? String(std) : 'own');
  const [hours, setHours] = useState<number | null>(std);
  const accounts = useWish<LinuxAccount[]>('prm.accounts.list', {}, { enabled: how === 'existing' });
  const chosen = accounts.data?.find((a) => a.name === linux);
  const make = useAction<Record<string, unknown>, Invited>('prm.invite.make', {
    faults: 'inline', invalidate: 'prm.invites.list', onDone: onMade,
    ask: () => ({ title: t('invite.ask', { name: name.trim() }), body: t('invite.askBody', { role }), verb: t('invite.submit'), keep: t('invite.keep') }),
  });
  const suggested = typeof make.fault?.data?.['suggested'] === 'string' ? make.fault.data['suggested'] : '';
  const field = (id: string) => (make.fault?.data?.['field'] === id ? make.fault.message : undefined);
  const accountFault = /^(PRM-01-E2|PRM-02-E[123])$/.test(make.fault?.code ?? '') ? make.fault : null;
  const reach: Scope | null = r.whole ? { kind: 'everything' } : scope;
  const send = () => make.run({
    name: name.trim(), email: email.trim() || undefined, role, scope: reach, except: r.whole ? [] : except, accessUntil: endMoment(end),
    account: how === 'none' ? { how } : { how, name: linux.trim() || undefined }, hours: valid === 'own' ? hours : Number(valid),
  });
  return (
    <Form submit={t('invite.submit')} busy={make.busy} fault={accountFault || field('name') || field('email') ? null : make.fault} onCancel={onClose} onSubmit={send}>
      {info.tunnel && <Notice tone="warning" title={t('invite.tunnel')}>{t('invite.tunnelBody')}</Notice>}
      <Field label={t('invite.name')} hint={t('invite.nameHint')} required error={field('name')}><TextInput value={name} onChange={setName} autoFocus autoComplete="off" maxLength={60} /></Field>
      <Field label={t('invite.email')} hint={t(info.mail ? 'invite.emailSent' : 'invite.emailNot')} error={field('email')} check={() => (email.trim() && !/^\S+@\S+$/.test(email.trim()) ? t('invite.emailCheck') : null)}><TextInput type="email" value={email} onChange={setEmail} autoComplete="off" maxLength={254} /></Field>
      <Field label={t('role.label')} required>
        <Select value={role} onChange={(v) => { setRole(v); setScope(stays(v, scope)); const n = roles.find((x) => x.name === v)!; if (n.needsEnd && end.choice === 'never') setEnd({ ...end, choice: '7' }); }} options={roleOptions(t, roles)} />
      </Field>
      <ScopeFields scope={scope} except={except} onScope={setScope} onExcept={setExcept} whole={r.whole} key={oneProject(role) ? 'one' : 'any'} one={oneProject(role)} />
      <EndFields value={end} onChange={setEnd} needed={r.needsEnd} label={t('invite.accessEnds')} reminds={false} error={make.fault?.code === 'PRM-06-E1' ? make.fault.message : undefined} />
      <Effect input={{ role, scope: reach, except }} name={name.trim() || t('invite.newPerson')} />
      <Field label={t('invite.account')} required>
        <Choice label={t('invite.account')} value={how} onChange={(v) => { setHow(v); setLinux(''); make.clear(); }} options={(['new', 'existing', 'none'] as const).map((h) => ({ value: h, label: t(`invite.how.${h}`), hint: t(`invite.howHint.${h}`) }))} />
      </Field>
      {how === 'new' && <Field label={t('invite.linuxName')} hint={t('invite.linuxHint')} error={accountFault?.message}><TextInput mono value={linux} onChange={setLinux} autoComplete="off" maxLength={32} /></Field>}
      {how === 'new' && suggested && <Button className="self-start" onClick={() => { setLinux(suggested); make.clear(); }}>{t('invite.take', { name: suggested })}</Button>}
      {how === 'existing' && (
        <DialogView state={accounts} skeleton="text">
          {(l) => (
            <Field label={t('invite.linuxName')} required error={accountFault?.message}>
              <Select value={linux} onChange={setLinux} options={l.map((a) => ({ value: a.name, label: a.name, hint: [a.fullName, a.usedBy && t('account.usedBy', { name: a.usedBy }), a.fullControl.length ? t('full.short') : ''].filter(Boolean).join(' · ') || undefined }))} />
            </Field>
          )}
        </DialogView>
      )}
      {chosen && <FullControl account={chosen.name} why={chosen.fullControl}>{t('account.fullBody')}</FullControl>}
      {chosen?.usedBy && <Notice tone="warning">{t('invite.shared', { name: chosen.usedBy })}</Notice>}
      <Field label={t('invite.valid')} required>
        <Select value={valid} onChange={setValid} options={[...DAYS.map((d) => ({ value: String(d * 24), label: t('end.span', { days: d }) })), { value: 'own', label: t('invite.ownTime') }]} />
      </Field>
      {valid === 'own' && <Field label={t('invite.hours')} hint={t('invite.hoursHint')} required check={() => (hours !== null && (!Number.isInteger(hours) || hours < 1 || hours > 336) ? t('invite.hoursHint') : null)}><NumberInput value={hours} onChange={setHours} min={1} max={336} /></Field>}
    </Form>
  );
}

/** The link, which is shown once. */
export function LinkDialog({ made, onClose }: { made: Invited; onClose: () => void }) {
  const t = useT('prm');
  const i = made.invitation;
  const link = linkOf(made.token);
  // An address of this computer only works for people with a tunnel of their own.
  const local = made.tunnel || /^(localhost|127\.|\[::1\])/.test(location.hostname);
  return (
    <Dialog open sticky onClose={onClose} title={t('invite.ready', { name: i.name })} description={t(i.email ? 'invite.readyMail' : 'invite.readyBody')} footer={<Button variant="primary" onClick={onClose}>{t('invite.close')}</Button>}>
      <div className="flex flex-col gap-4">
        {made.extended && <Notice>{t('invite.extended')}</Notice>}
        <CodeBlock label={t('invite.link')} text={link} wrap />
        <p>{t('invite.once', { time: format.dateTime(i.until) })}</p>
        <InvitationFacts i={i} />
        {local && <Notice tone="warning" title={t('invite.tunnel')}>{t('invite.tunnelBody')}</Notice>}
      </div>
    </Dialog>
  );
}
