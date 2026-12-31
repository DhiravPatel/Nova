import { KeyRound, Lock, LockOpen, Plus, ShieldCheck, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Choice, CodeBlock, Dialog, Field, Form, KeyValue, List, Notice, Page, SearchInput, Select, State, Table, TextInput, Toolbar, View, type MenuItem } from '@/ui';
import type { Account, Connection, Grant, Overview } from './types.ts';
import { has } from './work.tsx';

const tones = { admin: 'warning', own: 'info', app: 'neutral', read: 'success', none: 'neutral', group: 'neutral', other: 'neutral' } as const;
const idOf = (a: Account) => `${a.name}@${a.host ?? ''}`;
interface Usage { kind: 'connection' | 'variable'; id?: string; name: string; project?: string; projectName?: string; env?: string }
type What = { what: 'make' } | { what: 'grant' | 'password' | 'remove' | 'look'; a: Account };

/** Who may enter this database, with which rights, and what is weak about it. */
export function Accounts({ c, o }: { c: Connection; o: Overview }) {
  const t = useT('dbs');
  const [text, setText] = useState('');
  const [system, setSystem] = useState(false);
  const [open, setOpen] = useState<What>();
  const [secret, setSecret] = useState<{ name: string; password: string }>();
  const state = useWish<{ accounts: Account[]; admin: boolean }>('databases.accounts', { connection: c.id }, { on: 'database.account-changed', keep: true });
  const lock = useAction<{ connection: string; name: string; host?: string; lock: boolean }>('databases.account.lock', {
    invalidate: 'databases.accounts', done: (_, i) => t(i.lock ? 'account.locked' : 'account.unlocked', { name: i.name }), undo: (_, i) => ({ action: 'databases.account.lock', input: { ...i, lock: !i.lock } }),
    ask: (i) => ({ title: t(i.lock ? 'account.askLock' : 'account.askUnlock', { name: i.name }), body: t(i.lock ? 'account.askLockBody' : 'account.askUnlockBody'), verb: t(i.lock ? 'account.lock' : 'account.unlock'), keep: t('account.keep') }),
  });
  const words = text.trim().toLowerCase();
  const all = state.data?.accounts ?? [];
  const rows = all.filter((a) => (system || !a.system) && (!words || `${a.name} ${t(`right.${a.kind}`)}`.toLowerCase().includes(words)));
  const weak = all.filter((a) => a.weak.length && !a.system);
  const why = !state.data?.admin ? t('account.notAdmin') : c.level === 'read' ? t('edit.readOnly') : undefined;
  const menu = ([a]: Account[]): MenuItem[] => {
    if (!a) return [];
    const no = why ?? (a.system ? t('account.system') : undefined);
    const own = no ?? (a.me ? t('account.meStays') : undefined);
    return [
      { label: t('account.look'), run: () => setOpen({ what: 'look', a }) },
      { label: t('account.grant'), icon: ShieldCheck, disabledReason: own, run: () => setOpen({ what: 'grant', a }) },
      ...(a.canLogin || a.password !== 'outside' ? [{ label: t('account.password'), icon: KeyRound, disabledReason: no ?? (a.password === 'outside' ? t('account.outside') : undefined), run: () => setOpen({ what: 'password', a }) }] : []),
      { label: t(a.canLogin ? 'account.lock' : 'account.unlock'), icon: a.canLogin ? Lock : LockOpen, disabledReason: own, run: () => void lock.run({ connection: c.id, name: a.name, ...(a.host && { host: a.host }), lock: a.canLogin }) },
      'divider' as const,
      { label: t('account.remove'), icon: Trash2, danger: true, disabledReason: own, run: () => setOpen({ what: 'remove', a }) },
    ];
  };
  return (
    <>
      <Page toolbar={
        <Toolbar label={t('tab.accounts')}><Button small icon={Plus} variant="primary" disabledReason={why} onClick={() => setOpen({ what: 'make' })}>{t('account.make')}</Button><Checkbox label={t('account.showSystem')} checked={system} onChange={setSystem} /><Toolbar.Space /><SearchInput label={t('account.search')} value={text} onChange={setText} /></Toolbar>
      }>
        <div className="flex h-full min-h-0 flex-col">
          {state.data && (weak.length > 0 || why) && <div className="flex shrink-0 flex-col gap-2 p-3">{why && <Notice title={why} />}{weak.length > 0 && <Notice tone="warning" title={t('account.weak', { count: weak.length })} />}</div>}
          <div className="min-h-0 flex-1">
            <View state={state} isEmpty={() => !rows.length} search={words ? { text, clear: () => setText('') } : undefined} empty={{ title: t('account.empty') }}>
              {() => (
                <Table<Account> label={t('tab.accounts')} rows={rows} rowKey={idOf} onOpen={(a) => setOpen({ what: 'look', a })} menu={menu} fileName="accounts" summary={t('account.count', { count: rows.length })} columns={[
                  { id: 'name', header: t('col.name'), value: (a) => a.name, cell: (a) => <span>{display(a.name)}{a.host && a.host !== '%' && <span className="text-soft">@{a.host}</span>} {a.me && <Badge tone="info">{t('account.me')}</Badge>}</span> },
                  { id: 'state', header: t('col.state'), value: (a) => a.weak.length + (a.canLogin ? 0 : 0.5), width: 250, cell: (a) => (a.weak.length ? <State tone="warning">{t(t.has(`weak.${a.weak[0]}`) ? `weak.${a.weak[0]}` : 'weak.other')}</State> : a.kind === 'group' ? <State tone="neutral">{t('account.group')}</State> : a.canLogin ? <State tone="success">{t('account.good')}</State> : <State tone="off">{t('account.mayNotEnter')}</State>) },
                  { id: 'rights', header: t('account.rights'), value: (a) => t(`right.${a.kind}`), width: 170, cell: (a) => <Badge tone={tones[a.kind]}>{t(`right.${a.kind}`)}</Badge> },
                  { id: 'owns', header: t('account.owns'), value: (a) => a.owns, width: 90, align: 'end', hideBelow: 700 },
                  { id: 'sessions', header: t('account.sessions'), value: (a) => a.sessions, width: 110, align: 'end', hideBelow: 780 },
                  { id: 'until', header: t('account.until'), value: (a) => a.until, width: 130, hideBelow: 860, cell: (a) => (a.until ? format.date(a.until) : '–') },
                ]} />
              )}
            </View>
          </div>
        </div>
      </Page>
      {open?.what === 'make' && <Make c={c} o={o} onClose={() => setOpen(undefined)} onSecret={setSecret} />}
      {open?.what === 'grant' && <GrantDialog c={c} a={open.a} onClose={() => setOpen(undefined)} />}
      {open?.what === 'password' && <PasswordDialog c={c} a={open.a} onClose={() => setOpen(undefined)} onSecret={setSecret} />}
      {open?.what === 'remove' && <Remove c={c} a={open.a} all={all} onClose={() => setOpen(undefined)} />}
      {open?.what === 'look' && <LookAt a={open.a} onClose={() => setOpen(undefined)} />}
      {secret && <Secret {...secret} onClose={() => setSecret(undefined)} />}
    </>
  );
}

/** Shown once. NOVA does not keep it, so closing needs a deliberate press. */
export function Secret({ name, password, onClose }: { name: string; password: string; onClose: () => void }) {
  const t = useT('dbs');
  return (
    <Dialog open sticky onClose={onClose} title={t('secret.title', { name: display(name) })} description={t('secret.body')} footer={<Button variant="primary" onClick={onClose}>{t('secret.saved')}</Button>}>
      <CodeBlock label={t('connect.password')} text={password} wrap />
    </Dialog>
  );
}

function LookAt({ a, onClose }: { a: Account; onClose: () => void }) {
  const t = useT('dbs');
  return (
    <Dialog open onClose={onClose} title={display(a.name)} description={t(`right.${a.kind}Hint`)}>
      <div className="flex flex-col gap-4">
        {a.weak.map((w) => <Notice key={w} tone="warning" title={t(t.has(`weak.${w}`) ? `weak.${w}` : 'weak.other')}>{t(t.has(`weak.${w}Body`) ? `weak.${w}Body` : 'weak.otherBody')}</Notice>)}
        <KeyValue items={[
          ...(a.host ? [{ label: t('account.host'), value: a.host === '%' ? t('account.anywhere') : a.host }] : []),
          { label: t('connect.password'), value: t(`password.${a.password}`) },
          { label: t('account.databases'), value: a.databases.map(display).join(', ') || '–' },
          { label: t('account.members'), value: a.members.map(display).join(', ') || '–' },
          { label: t('account.sessions'), value: a.limit >= 0 ? t('health.of', { used: a.sessions, max: a.limit }) : a.sessions },
        ]} />
        {a.rights.length > 0 && <CodeBlock label={t('account.words')} text={a.rights.join('\n')} wrap />}
      </div>
    </Dialog>
  );
}

const kinds = ['app', 'read', 'own'] as const;
function GrantFields({ kind, future, onKind, onFuture }: { kind: Grant['kind']; future: boolean; onKind: (k: Grant['kind']) => void; onFuture: (v: boolean) => void }) {
  const t = useT('dbs');
  return (
    <>
      <Field label={t('account.rights')} required><Choice label={t('account.rights')} value={kind} onChange={onKind} options={kinds.map((value) => ({ value, label: t(`right.${value}`), hint: t(`right.${value}Hint`) }))} /></Field>
      <Checkbox label={t('account.future')} hint={t('account.futureHint')} checked={future} onChange={onFuture} />
    </>
  );
}
const useNotes = () => {
  const t = useT('dbs');
  return (notes: string[] | undefined) => (notes ?? []).map((n) => { const [kind, owner = ''] = n.split(':'); return t.has(`note.${kind}`) ? t(`note.${kind}`, { owner: display(owner) }) : ''; }).filter(Boolean).join(' ');
};

function Make({ c, o, onClose, onSecret }: { c: Connection; o: Overview; onClose: () => void; onSecret: (s: { name: string; password: string }) => void }) {
  const t = useT('dbs');
  const say = useNotes();
  const [name, setName] = useState('');
  const [kind, setKind] = useState<Grant['kind']>('app');
  const [future, setFuture] = useState(true);
  const [until, setUntil] = useState('');
  const [keep, setKeep] = useState<'show' | 'project'>('show');
  const [project, setProject] = useState(c.project || o.projects[0]?.id || '');
  const [env, setEnv] = useState('production');
  const [variable, setVariable] = useState('DATABASE_URL');
  const [notes, setNotes] = useState('');
  const make = useAction<Record<string, unknown>, { password?: string; variable?: string; notes?: string[] }>('databases.account.make', {
    faults: 'inline', invalidate: 'databases.accounts', done: (r) => t(r.variable ? 'account.madeFor' : 'account.made', { name: name.trim(), variable: r.variable ?? '' }),
    onDone: (r) => { if (r.password) onSecret({ name: name.trim(), password: r.password }); const n = say(r.notes); if (n) setNotes(n); else onClose(); },
    ask: () => ({ title: t('account.askMake', { name: name.trim() }), body: t(`right.${kind}Hint`), verb: t('account.make'), keep: t('account.keepMake') }),
  });
  if (notes) return <Dialog open onClose={onClose} title={t('account.made', { name: name.trim() })} footer={<Button variant="primary" onClick={onClose}>{t('import.close')}</Button>}><Notice tone="warning">{notes}</Notice></Dialog>;
  return (
    <Dialog open sticky onClose={onClose} title={t('account.make')} description={t('account.makeBody')}>
      <Form submit={t('account.make')} busy={make.busy} fault={make.fault} onCancel={onClose} onSubmit={() => make.run({
        connection: c.id, name: name.trim(), grant: { kind, database: c.database, future }, ...(until && { until: new Date(`${until}T23:59:59`).toISOString() }), ...(keep === 'project' && project && { keepFor: { project, env: env.trim(), variable: variable.trim() } }),
      })}>
        <Field label={t('col.name')} hint={t('account.nameHint')} required check={() => (!name.trim() || /^[A-Za-z_][A-Za-z0-9_.@-]{0,30}$/.test(name.trim()) ? null : t('account.nameWrong'))}><TextInput autoFocus mono autoComplete="off" value={name} onChange={setName} /></Field>
        <GrantFields kind={kind} future={future} onKind={setKind} onFuture={setFuture} />
        <Field label={t('account.until')} hint={t('account.untilHint')}><TextInput type="date" value={until} onChange={setUntil} /></Field>
        {o.projects.length > 0 && <Field label={t('account.where')} required><Choice label={t('account.where')} value={keep} onChange={setKeep} options={(['show', 'project'] as const).map((value) => ({ value, label: t(`account.${value}`), hint: t(`account.${value}Hint`) }))} /></Field>}
        {keep === 'project' && <div className="grid gap-3 @md:grid-cols-3"><Field label={t('connect.project')} required><Select label={t('connect.project')} value={project} onChange={setProject} options={o.projects.map((x) => ({ value: x.id, label: x.name }))} /></Field><Field label={t('account.env')} required><TextInput mono value={env} onChange={setEnv} /></Field><Field label={t('install.variable')} required><TextInput mono value={variable} onChange={setVariable} /></Field></div>}
      </Form>
    </Dialog>
  );
}

function GrantDialog({ c, a, onClose }: { c: Connection; a: Account; onClose: () => void }) {
  const t = useT('dbs');
  const say = useNotes();
  const [kind, setKind] = useState<Grant['kind']>(a.kind === 'read' ? 'read' : a.kind === 'own' ? 'own' : 'app');
  const [future, setFuture] = useState(true);
  const grant = useAction<Record<string, unknown>, { notes?: string[] }>('databases.account.grant', {
    faults: 'inline', invalidate: 'databases.accounts', done: (r) => [t('account.granted', { name: a.name }), say(r.notes)].filter(Boolean).join(' '), onDone: onClose,
    ask: () => ({ title: t('account.askGrant', { name: a.name }), body: t(`right.${kind}Hint`), verb: t('account.grant'), keep: t('account.keep') }),
  });
  return (
    <Dialog open onClose={onClose} title={t('account.askGrant', { name: display(a.name) })} description={t('account.now', { rights: t(`right.${a.kind}`) })}>
      <Form submit={t('account.grant')} busy={grant.busy} fault={grant.fault} onCancel={onClose} onSubmit={() => grant.run({ connection: c.id, name: a.name, ...(a.host && { host: a.host }), grant: { kind, database: c.database, future } })}>
        <GrantFields kind={kind} future={future} onKind={setKind} onFuture={setFuture} />
      </Form>
    </Dialog>
  );
}

function PasswordDialog({ c, a, onClose, onSecret }: { c: Connection; a: Account; onClose: () => void; onSecret: (s: { name: string; password: string }) => void }) {
  const t = useT('dbs');
  const [done, setDone] = useState<{ updated: Usage[]; left: Usage[] }>();
  const base = { connection: c.id, name: a.name, ...(a.host && { host: a.host }) };
  const change = useAction<Record<string, unknown>, { password?: string; change?: string; updated?: Usage[]; left?: Usage[] }>('databases.account.password', {
    faults: 'inline', invalidate: 'databases.accounts', done: () => t('account.changed', { name: a.name }),
    onDone: (r) => {
      if (r.password) onSecret({ name: a.name, password: r.password });
      if (r.updated?.length || r.left?.length) setDone({ updated: r.updated ?? [], left: r.left ?? [] });
      else onClose();
    },
    ask: () => ({ title: t('account.askPassword', { name: a.name }), body: t('account.askPasswordBody'), verb: t('account.password'), keep: t('account.keep') }),
  });
  const uses = change.fault?.code === 'DBS-12-E2' ? ((change.fault.data?.['uses'] as Usage[] | undefined) ?? []) : undefined;
  const hidden = Number(change.fault?.data?.['hidden'] ?? 0);
  if (done) {
    return (
      <Dialog open onClose={onClose} title={t('account.changed', { name: display(a.name) })} footer={<Button variant="primary" onClick={onClose}>{t('import.close')}</Button>}>
        <div className="flex flex-col gap-4">{done.updated.length > 0 && <Notice tone="success" title={t('account.updated')}><Uses list={done.updated} /></Notice>}{done.left.length > 0 && <Notice tone="warning" title={t('account.left')}><Uses list={done.left} /></Notice>}</div>
      </Dialog>
    );
  }
  return (
    <Dialog open onClose={onClose} title={t('account.askPassword', { name: display(a.name) })} description={t('account.passwordBody')}>
      {uses ? (
        <div className="flex flex-col gap-4">
          <Notice tone="warning" title={change.fault!.message}><Uses list={uses} />{hidden > 0 && <p>{t('account.hidden', { count: hidden })}</p>}</Notice>
          <div className="flex flex-wrap justify-end gap-2"><Button variant="quiet" onClick={onClose}>{t('account.keep')}</Button><Button busy={change.busy} onClick={() => change.run({ ...base, anyway: true })}>{t('account.onlyHere')}</Button><Button variant="primary" busy={change.busy} onClick={() => change.run({ ...base, everywhere: true })}>{t('account.everywhere')}</Button></div>
        </div>
      ) : <Form submit={t('account.password')} busy={change.busy} fault={change.fault} onCancel={onClose} onSubmit={() => change.run(base)}><p>{t('account.passwordMakes')}</p></Form>}
    </Dialog>
  );
}
function Uses({ list }: { list: Usage[] }) {
  const t = useT('dbs');
  return <List label={t('account.uses')} items={list} itemKey={(u) => `${u.kind} ${u.id ?? ''} ${u.project ?? ''} ${u.env ?? ''} ${u.name}`} render={(u) => <span>{t(`usage.${u.kind}`, { name: display(u.name), project: display(u.projectName ?? '') })}{u.project && has('projects') && <> <Button small variant="quiet" onClick={() => openApp('projects', { project: u.project })}>{t('install.project')}</Button></>}</span>} />;
}

function Remove({ c, a, all, onClose }: { c: Connection; a: Account; all: Account[]; onClose: () => void }) {
  const t = useT('dbs');
  const [to, setTo] = useState('');
  const others = all.filter((x) => idOf(x) !== idOf(a) && !x.system);
  const remove = useAction<Record<string, unknown>>('databases.account.remove', {
    faults: 'inline', invalidate: 'databases.accounts', done: () => t('account.removed', { name: a.name }), onDone: onClose,
    ask: () => ({ title: t('account.askRemove', { name: a.name }), body: t('account.askRemoveBody'), verb: t('account.remove'), keep: t('account.keep'), danger: true }),
  });
  const owns = a.owns || Number(remove.fault?.data?.['owns'] ?? 0);
  const uses = remove.fault?.data?.['uses'] as Usage[] | undefined;
  return (
    <Dialog open sticky onClose={onClose} title={t('account.askRemove', { name: display(a.name) })}>
      <Form danger submit={t('account.remove')} busy={remove.busy} fault={remove.fault} onCancel={onClose} onSubmit={() => remove.run({ connection: c.id, name: a.name, ...(a.host && { host: a.host }), ...(to && { to }) })}>
        {a.sessions > 0 && <Notice tone="warning">{t('account.inUse', { count: a.sessions })}</Notice>}
        {owns > 0 ? <Field label={t('account.to')} hint={t('account.ownsBody', { count: owns })} required><Select label={t('account.to')} value={to} onChange={setTo} options={others.map((x) => ({ value: x.name, label: x.name, hint: t(`right.${x.kind}`) }))} /></Field> : <p>{t('account.askRemoveBody')}</p>}
        {!!uses?.length && <Uses list={uses} />}
      </Form>
    </Dialog>
  );
}
