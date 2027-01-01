import { KeyRound, Pencil, Plus, Smartphone, Trash2 } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { ask, passkeysHere, useAction, useMe, useWindow, useWish, wish } from '@/sdk';
import { Badge, Button, Dialog, Field, Form, IconButton, KeyValue, Menu, Notice, Page, RecoveryCodes, Section, TextInput, Time, View } from '@/ui';
import { FullControl } from './App.tsx';
import { AppDialog, PasskeyDialog, PasswordDialog } from './dialogs.tsx';
import { MoveMine, MoveProgress } from './Move.tsx';
import type { Account } from './types.ts';

export default function Methods() {
  const { params, setParams } = useWindow();
  const account = useWish<Account>('iam.account.get', {}, { on: 'identity.*' });
  const open = String(params.open ?? '');
  const show = (what?: string) => setParams({ open: what }, { replace: true });
  return (
    <Page padded>
      <View state={account} skeleton="text">
        {(a) => <Content a={a} open={open} show={show} again={() => account.retry?.()} />}
      </View>
    </Page>
  );
}

function Row({ icon: Icon, name, facts, children }: { icon: typeof KeyRound; name: string; facts: ReactNode; children: ReactNode }) {
  return (
    <li className="flex items-center gap-3 border-b border-line py-2 last:border-0">
      <Icon size={18} aria-hidden className="shrink-0 text-soft" />
      <div className="min-w-0 flex-1"><p className="font-semibold [overflow-wrap:anywhere]">{name}</p><div className="flex flex-wrap items-center gap-x-2 text-small text-soft">{facts}</div></div>
      {children}
    </li>
  );
}

function Content({ a, open, show, again }: { a: Account; open: string; show: (what?: string) => void; again: () => void }) {
  const t = useT('iam');
  const { server } = useMe();
  const [codes, setCodes] = useState<string[]>();
  const [renaming, setRenaming] = useState<{ id: string; name: string }>();
  const mine = { invalidate: 'iam.account.get' };
  const removeKey = useAction<{ id: string }, { name: string }>('iam.passkey.remove', { ...mine, done: (o) => t('passkeys.removed', { name: o.name }) });
  const removeApp = useAction<{ id: string }, { name: string }>('iam.app.remove', { ...mine, done: (o) => t('apps.removed', { name: o.name }) });
  const removePassword = useAction('iam.password.remove', { ...mine, done: () => t('password.removed') });
  const create = useAction<Record<string, never>, { codes: string[] }>('iam.recovery.create', { ...mine, onDone: (o) => setCodes(o.codes) });

  const newCodes = async () => {
    show();
    if (a.recovery.left > 0 && (await ask({ title: t('recovery.ask'), body: t('recovery.askBody'), verb: t('recovery.create'), keep: t('recovery.keep') })) !== 'yes') return;
    await create.run({});
  };
  const dropPassword = async () => {
    if ((await ask({ title: t('password.removeAsk'), body: t('password.removeBody'), verb: t('password.remove'), keep: t('password.removeKeep'), danger: true })) === 'yes') await removePassword.run({});
  };
  const browser = passkeysHere();
  const usable = a.passkeys.some((k) => !k.blocked);
  return (
    <div className="mx-auto max-w-2xl">
      {a.move && <div className="mb-4"><MoveMine move={a.move} /></div>}
      <MoveProgress />
      <Section title={a.person.name}>
        <KeyValue items={[{ label: t('who.login'), value: a.person.login }, { label: t('who.account'), value: a.person.account || t('who.none') }]} />
        {a.person.fullControl.length > 0 && <div className="mt-3"><FullControl account={a.person.account} why={a.person.fullControl} /></div>}
      </Section>

      <Section title={t('passkeys.title')} description={t('passkeys.about')} actions={a.passkeysPossible && browser && <Button icon={Plus} onClick={() => show('passkey')}>{t('passkeys.add')}</Button>}>
        {!a.passkeysPossible ? <Notice>{t('passkeys.notHere')}</Notice> : !browser && <Notice>{t('passkeys.notBrowser')}</Notice>}
        {a.passkeys.length === 0 && <p className="text-soft">{t('passkeys.none')}</p>}
        <ul>
          {a.passkeys.map((k) => (
            <Row key={k.id} icon={KeyRound} name={k.name} facts={<>
              {k.blocked ? <Badge tone="danger">{t('passkeys.blocked')}</Badge> : <span>{k.here ? t('passkeys.here') : t('passkeys.other', { host: k.host })}</span>}
              <Time at={k.usedAt || k.createdAt} />
            </>}>
              <Menu align="end" trigger={<IconButton plain icon={Pencil} label={t('passkeys.actions', { name: k.name })} />} items={() => [
                { label: t('passkeys.rename'), icon: Pencil, run: () => setRenaming({ id: k.id, name: k.name }) },
                { label: t('passkeys.remove'), icon: Trash2, danger: true, run: () => removeKey.run({ id: k.id }) },
              ]} />
            </Row>
          ))}
        </ul>
      </Section>

      <Section title={t('apps.title')} description={t('apps.about')} actions={<Button icon={Plus} onClick={() => show('app')}>{t('apps.add')}</Button>}>
        {a.apps.length === 0 ? <p className="text-soft">{t('apps.none')}</p> : <p className="text-small text-soft">{t('apps.change')}</p>}
        <ul>
          {a.apps.map((x) => (
            <Row key={x.id} icon={Smartphone} name={x.name} facts={<Time at={x.usedAt || x.createdAt} />}>
              <Button variant="quiet" icon={Trash2} onClick={() => removeApp.run({ id: x.id })}>{t('apps.remove')}</Button>
            </Row>
          ))}
        </ul>
      </Section>

      <Section title={t('password.title')} actions={<Button onClick={() => show('password')}>{t(a.password.set ? 'password.change' : 'password.create')}</Button>}>
        {a.password.set ? <p className="text-soft">{t.rich('password.set', {}, { when: () => <Time at={a.password.changedAt} /> })}</p> : <Notice>{t('password.none')}</Notice>}
        {a.password.set && usable && <div className="mt-3"><Button variant="quiet" busy={removePassword.busy} onClick={dropPassword}>{t('password.remove')}</Button></div>}
      </Section>

      <Section title={t('recovery.title')} description={t('recovery.about')} actions={<Button busy={create.busy} onClick={newCodes}>{t('recovery.create')}</Button>}>
        {a.recovery.left === 0 && !a.recovery.saved ? <Notice tone="warning">{t('recovery.none')}</Notice> : (
          <>
            <p>{t('recovery.left', { left: a.recovery.left })} <span className="text-soft">{t('recovery.replaces')}</span></p>
            {!a.recovery.saved && <div className="mt-3"><Notice tone="warning">{t('recovery.unsaved')}</Notice></div>}
          </>
        )}
      </Section>

      {open === 'passkey' && <PasskeyDialog onClose={() => show()} />}
      {open === 'app' && <AppDialog onClose={() => show()} onDone={() => { show(); if (a.recovery.left === 0) void create.run({}); }} />}
      {open === 'password' && <PasswordDialog shortest={a.password.shortest} onClose={() => show()} />}
      {open === 'recovery' && !codes && (
        <Dialog open size="small" onClose={() => show()} title={t('recovery.title')} description={`${t('recovery.about')} ${t('recovery.replaces')}`}
          footer={<Button variant="primary" busy={create.busy} onClick={() => { show(); void create.run({}); }}>{t('recovery.create')}</Button>} />
      )}
      {codes && (
        <Dialog open sticky title={t('recovery.dialog')} onClose={() => { setCodes(undefined); again(); }}>
          <RecoveryCodes codes={codes} server={server.name} password={a.password.set} only={a.onlyOwner} check={(code) => wish('iam.recovery.saved', { code }, { interactive: false })}
            onLater={() => { setCodes(undefined); again(); }} onSaved={() => { setCodes(undefined); again(); }} />
        </Dialog>
      )}
      {renaming && <Rename {...renaming} onClose={() => setRenaming(undefined)} />}
    </div>
  );
}

function Rename({ id, name, onClose }: { id: string; name: string; onClose: () => void }) {
  const t = useT('iam');
  const [text, setText] = useState(name);
  const save = useAction<{ id: string; name: string }, { name: string }>('iam.passkey.rename', {
    invalidate: 'iam.account.get', faults: 'inline', onDone: onClose, done: (o) => t('passkeys.renamed', { name: o.name }), undo: () => ({ action: 'iam.passkey.rename', input: { id, name } }),
  });
  return (
    <Dialog open size="small" onClose={onClose} title={t('passkeys.rename')}>
      <Form submit={t('passkeys.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ id, name: text })}>
        <Field label={t('passkeys.name')} hint={t('passkeys.nameHint')} required><TextInput value={text} onChange={setText} autoFocus maxLength={40} /></Field>
      </Form>
    </Dialog>
  );
}
