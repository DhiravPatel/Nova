import { KeyRound, Lock, LockOpen, Plus, Trash2, Users } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, Choice, Code, CodeBlock, Dialog, FaultNotice, Field, Form, IconButton, KeyValue, List, Notice, NumberInput, PasswordInput, Section, TextArea, TextInput, Time, View } from '@/ui';
import type { Address, Gate, GateLook, SideDoor, Token } from './types.ts';
import { gateName, has, live, pathProblem, reads, tidyPath, useParams } from './work.tsx';

const roles = ['Owner', 'Administrator', 'Developer', 'Operator', 'Viewer', 'Guest'];
const icons = { none: LockOpen, password: KeyRound, people: Users };
interface SetIn { id: string; name: string; kind: Gate; password?: string; roles: string[]; people: string[]; open: string[]; passName: boolean }
interface Person { id: string; name: string; roles: string[] }

/** A sign-in in front of an application that has none (DOM-08). */
export function ProtectionPage({ a }: { a: Address }) {
  const t = useT('dom');
  const x = a.protection;
  const may = can('domains.manage');
  return (
    <div className="max-w-3xl">
      <Section title={t('part.protection')} description={t('protection.body')}>
        {may ? <Fields a={a} /> : (
          <KeyValue items={[
            { label: t('protection.label'), value: gateName(t, x.kind) },
            ...(x.kind === 'people' ? [{ label: t('protection.roles'), value: x.roles.map((r) => (t.has(`role.name.${r}`) ? t(`role.name.${r}`) : display(r))).join(', ') || '–' }] : []),
            ...(x.kind !== 'none' ? [{ label: t('protection.open'), value: x.open.join(', ') || t('protection.openNone') }] : []),
          ]} />
        )}
      </Section>
      {may && x.kind !== 'none' && <Tokens a={a} />}
    </div>
  );
}

function Fields({ a }: { a: Address }) {
  const t = useT('dom');
  const { set } = useParams();
  const x = a.protection;
  const [kind, setKind] = useState<Gate>(x.kind);
  const [password, setPassword] = useState('');
  const [chosen, setRoles] = useState<string[]>(x.kind === 'people' ? x.roles : ['Owner', 'Administrator']);
  const [people, setPeople] = useState<string[]>(x.people);
  const [open, setOpen] = useState(x.open.join('\n'));
  const [passName, setPassName] = useState(x.passName);
  const looked = kind === 'none' ? 'people' : kind;
  const look = useWish<GateLook>('domains.protection.look', { id: a.id, kind: looked }, { on: live, keep: true });
  const persons = useWish<Person[]>('prm.people.list', {}, { enabled: kind === 'people' && can('people.manage') });
  const paths = open.split('\n').map(tidyPath).filter(Boolean);
  const wrong = paths.map(pathProblem).find(Boolean);
  const nobody = kind === 'people' && !chosen.length && !people.length;
  const save = useAction<SetIn, { address: Address }>('domains.protection.set', {
    faults: 'inline', invalidate: reads, done: (_, i) => t(i.kind === 'none' ? 'protection.removed' : 'protection.saved', { name: a.shown }),
    ask: (i) => (i.kind === 'none'
      ? { title: t('protection.askRemove', { name: a.shown }), body: t('protection.askRemoveBody'), verb: t('protection.remove'), keep: t('protection.keep') }
      : { title: t('protection.ask', { name: a.shown }), body: t('protection.askBody'), verb: t('protection.save'), keep: t('protection.leave'), danger: false }),
  });
  const toggle = (l: string[], v: string, on: boolean) => (on ? [...l, v] : l.filter((y) => y !== v));
  const l = look.data;
  const hint = (h: string) => !!l?.hints.includes(h);
  const noGate = hint('no-gate');
  const bare = hint('not-encrypted');
  const on = kind !== 'none';
  const send = () => save.run({ id: a.id, name: a.name, kind, ...(kind === 'password' && password && { password: password.normalize('NFC') }), roles: kind === 'people' ? chosen : [], people: kind === 'people' ? people : [], open: on ? paths : [], passName: kind === 'people' && passName });
  return (
    <Form submit={t(on ? 'protection.save' : 'protection.remove')} danger={!on} busy={save.busy} fault={save.fault} onSubmit={send}
      disabledReason={!on && x.kind === 'none' ? t('protection.isNone') : on && noGate ? t('protection.noGate') : on && bare ? t('protection.bare') : undefined}>
      <Field label={t('protection.label')} required>
        <Choice<Gate> label={t('protection.label')} value={kind} onChange={setKind} options={(['people', 'password', 'none'] as const).map((value) => ({ value, label: gateName(t, value), hint: t(`protection.kind.${value}Hint`), icon: icons[value] }))} />
      </Field>
      {look.fault && !l && <FaultNotice fault={look.fault} retry={look.retry} />}
      {on && noGate && <Notice tone="warning" title={t('protection.noGate')}>{t('protection.noGateBody')}</Notice>}
      {on && bare && <Notice tone="danger" title={t('protection.bareTitle')} action={{ label: t('next.certificate'), run: () => set({ part: 'certificate' }) }}>{t('protection.bareBody')}</Notice>}
      {!on && x.kind !== 'none' && <Notice tone="warning" title={t('protection.warn')}>{t('protection.askRemoveBody')}</Notice>}
      {on && l && l.sideDoors.length > 0 && <SideDoors list={l.sideDoors} />}
      {on && (l?.ownSignIn || hint('own-sign-in')) && <Notice title={t('protection.twice')}>{t('protection.twiceBody')}</Notice>}
      {kind === 'people' && (l?.tunnel || hint('tunnel')) && <Notice tone="warning" title={t('protection.tunnel')}>{t('protection.tunnelBody')}</Notice>}
      {kind === 'password' && (
        <Field label={t('protection.password')} required={x.kind !== 'password'} hint={t(x.kind === 'password' ? 'protection.passwordStays' : 'protection.passwordHint')} check={() => (password && password.length < 8 ? t('protection.passwordShort') : null)}>
          <PasswordInput value={password} onChange={setPassword} autoComplete="new-password" maxLength={256} />
        </Field>
      )}
      {kind === 'people' && (
        <>
          <Field label={t('protection.roles')} required check={() => (nobody ? t('protection.nobody') : null)}>
            <div role="group" aria-label={t('protection.roles')} className="grid gap-x-4 @md:grid-cols-2">{[...new Set([...roles, ...x.roles])].map((r) => <Checkbox key={r} label={t.has(`role.name.${r}`) ? t(`role.name.${r}`) : display(r)} checked={chosen.includes(r)} onChange={(v) => setRoles(toggle(chosen, r, v))} />)}</div>
          </Field>
          {persons.data && persons.data.length > 0 && (
            <Field label={t('protection.people')} hint={t('protection.peopleHint')}>
              <div role="group" aria-label={t('protection.people')} className="max-h-60 overflow-auto">{persons.data.map((p) => <Checkbox key={p.id} label={display(p.name)} hint={p.roles.some((r) => chosen.includes(r)) ? t('protection.byRole') : undefined} checked={people.includes(p.id)} onChange={(v) => setPeople(toggle(people, p.id, v))} />)}</div>
            </Field>
          )}
          {!persons.data && people.length > 0 && <p className="text-soft">{t('protection.more', { count: people.length })}</p>}
        </>
      )}
      {on && <Field label={t('protection.open')} hint={t('protection.openHint')} check={() => (wrong ? t(wrong) : paths.length > 50 ? t('protection.openMany') : null)}><TextArea mono rows={3} value={open} onChange={setOpen} /></Field>}
      {kind === 'people' && <Checkbox label={t('protection.passName')} hint={t('protection.passNameHint')} checked={passName} onChange={setPassName} />}
      {on && l?.home && kind === 'people' && <p className="text-small text-soft">{t('protection.home', { home: l.home })}</p>}
    </Form>
  );
}

/** The gate is useless if the application also answers on its own port. */
function SideDoors({ list }: { list: SideDoor[] }) {
  const t = useT('dom');
  return (
    <Notice tone="danger" title={t('side.title')}>
      <p>{t('side.body')}</p>
      <ul className="my-1">{list.map((s) => <li key={`${s.address} ${s.port}`}><Code>{`${display(s.address)}:${s.port}`}</Code> {t(t.has(`side.${s.why}`) ? `side.${s.why}` : 'side.program')}</li>)}</ul>
      {list.some((s) => s.why === 'container') && has('containers') && <Button small onClick={() => openApp('containers')}>{t('side.containers')}</Button>}
    </Notice>
  );
}

/** Access for programs, which cannot sign in. */
function Tokens({ a }: { a: Address }) {
  const t = useT('dom');
  const state = useWish<{ tokens: Token[] }>('domains.protection.tokens', { id: a.id }, { on: 'address.*', keep: true });
  const [making, setMaking] = useState(false);
  const [name, setName] = useState('');
  const [days, setDays] = useState<number | null>(90);
  const [secret, setSecret] = useState<string>();
  const close = () => { setMaking(false); setSecret(undefined); setName(''); };
  const make = useAction<{ id: string; name: string; days: number }, { token: string }>('domains.protection.token.make', { faults: 'inline', invalidate: 'domains.protection.tokens', onDone: (r) => setSecret(r.token) });
  const end = useAction<{ id: string; token: string }>('domains.protection.token.end', { invalidate: 'domains.protection.tokens', done: () => t('token.ended') });
  return (
    <Section title={t('token.title')} description={t('token.body')} actions={<Button icon={Plus} onClick={() => setMaking(true)}>{t('token.make')}</Button>}>
      <View state={state} skeleton="text" isEmpty={() => false}>
        {(d) => (d.tokens.length ? (
          <List label={t('token.title')} items={d.tokens} itemKey={(x) => x.id} render={(x) => (
            <div className="flex items-center justify-between gap-2">
              <div className="min-w-0"><p className="font-semibold [overflow-wrap:anywhere]">{display(x.name)}</p><p className="text-small text-soft">{t('token.until', { date: format.date(x.until) })} · {x.lastUsed ? <>{t('token.used')} <Time at={x.lastUsed} /></> : t('token.unused')}</p></div>
              <IconButton icon={Trash2} label={t('token.end', { name: x.name })} onClick={() => end.run({ id: a.id, token: x.id })} />
            </div>
          )} />
        ) : <p className="text-soft">{t('token.none')}</p>)}
      </View>
      {making && !secret && (
        <Dialog open onClose={close} title={t('token.make')} description={t('token.makeBody')}>
          <Form submit={t('token.make')} busy={make.busy} fault={make.fault} onCancel={close} onSubmit={() => make.run({ id: a.id, name: name.trim(), days: days! })}>
            <Field label={t('token.name')} hint={t('token.nameHint')} required><TextInput autoFocus value={name} onChange={setName} maxLength={80} /></Field>
            <Field label={t('token.days')} required check={() => (days !== null && (!Number.isInteger(days) || days < 1 || days > 365) ? t('token.daysWrong') : null)}><NumberInput value={days} onChange={setDays} min={1} max={365} unit={t('token.unit')} /></Field>
          </Form>
        </Dialog>
      )}
      {secret && (
        <Dialog open sticky onClose={close} title={t('token.made', { name })} description={t('token.once')} footer={<Button variant="primary" icon={Lock} onClick={close}>{t('token.kept')}</Button>}>
          <div className="flex flex-col gap-4"><CodeBlock wrap label={t('token.word')} text={secret} /><div><p className="mb-1">{t('token.how')}</p><CodeBlock wrap label={t('token.how')} text={`Nova-Gate-Token: ${secret}`} /></div></div>
        </Dialog>
      )}
    </Section>
  );
}
