import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWish, type Fault } from '@/sdk';
import { Checkbox, Choice, CodeBlock, Dialog, Field, Form, Notice, PasswordInput, TextInput, View } from '@/ui';

export interface Access { user?: string; secret?: string; keep?: boolean }

/** The host asks who is there (GIT-01-E1), or shows an identity that nobody has confirmed yet (GIT-01-E2). */
export const needsAccess = (f: Fault | null | undefined): boolean => f?.code === 'GIT-01-E1' || f?.code === 'GIT-01-E2';

/**
 * Asks for what a code host wants to know, then calls `again`. The secret goes
 * into one wish and is stored nowhere: not in a draft, not in the address.
 */
export function AccessGate({ fault, again, onClose }: { fault: Fault; again: (a: Access) => unknown; onClose: () => void }) {
  return fault.code === 'GIT-01-E2'
    ? <HostKey host={String(fault.data?.['host'] ?? '')} done={() => again({})} onClose={onClose} />
    : <SignIn fault={fault} again={again} onClose={onClose} />;
}

function SignIn({ fault, again, onClose }: { fault: Fault; again: (a: Access) => unknown; onClose: () => void }) {
  const t = useT('git');
  const need = String(fault.data?.['need'] ?? 'password');
  const host = String(fault.data?.['host'] ?? '');
  const [user, setUser] = useState(String(fault.data?.['user'] ?? ''));
  const [secret, setSecret] = useState('');
  const [keep, setKeep] = useState(true);
  const wrong = fault.data?.['wrong'] === true;
  if (need === 'key') return <Keys host={host} again={() => again({})} onClose={onClose} />;
  const phrase = need === 'passphrase';
  return (
    <Dialog open sticky onClose={onClose} title={t(phrase ? 'access.phraseTitle' : 'access.title', { host })} description={t(phrase ? 'access.phraseBody' : 'access.body')}>
      <Form submit={t(phrase ? 'access.useKey' : 'access.signIn')} onCancel={onClose} onSubmit={() => again({ ...(!phrase && { user }), secret, keep })}>
        {wrong && <Notice tone="danger">{t(phrase ? 'access.phraseWrong' : 'access.wrong')}</Notice>}
        {!phrase && <Field label={t('access.user')} required><TextInput mono autoFocus value={user} onChange={setUser} autoComplete="off" /></Field>}
        <Field label={t(phrase ? 'access.phrase' : 'access.token')} hint={phrase ? undefined : t('access.tokenHint')} required>
          <PasswordInput value={secret} onChange={setSecret} autoComplete="off" autoFocus={phrase} />
        </Field>
        <Checkbox checked={keep} onChange={setKeep} label={t('access.keep')} hint={t('access.keepHint')} />
      </Form>
    </Dialog>
  );
}

function Keys({ host, again, onClose }: { host: string; again: () => unknown; onClose: () => void }) {
  const t = useT('git');
  const keys = useWish<{ file: string; text: string }[]>('git.keys');
  return (
    <Dialog open onClose={onClose} title={t('access.keyTitle', { host })} description={t('access.keyBody', { host })}>
      <Form submit={t('access.tryAgain')} onCancel={onClose} onSubmit={again}>
        <View state={keys} skeleton="text" isEmpty={(l) => l.length === 0} empty={{ title: t('access.noKey'), body: t('access.noKeyBody') }}>
          {(l) => <div className="flex flex-col gap-3">{l.map((k) => <div key={k.file}><p className="font-semibold">{k.file}</p><CodeBlock wrap label={t('access.publicKey', { file: k.file })} text={k.text} /></div>)}</div>}
        </View>
      </Form>
    </Dialog>
  );
}

interface HostOut { host: string; keys: { type: string; fingerprint: string }[] }

function HostKey({ host, done, onClose }: { host: string; done: () => unknown; onClose: () => void }) {
  const t = useT('git');
  const seen = useWish<HostOut>('git.host', { host });
  const trust = useAction<{ host: string; fingerprint: string }>('git.host.trust', { faults: 'inline', onDone: () => void done() });
  const [chosen, setChosen] = useState('');
  // Only one key is stored, and it is the one that was compared.
  const print = chosen || (seen.data?.keys.find((k) => k.type.includes('ed25519')) ?? seen.data?.keys[0])?.fingerprint;
  return (
    <Dialog open sticky onClose={onClose} title={t('host.title', { host })} description={t('host.body')}>
      <Form submit={t('host.trust')} busy={trust.busy} fault={trust.fault} onCancel={onClose} cancel={t('host.leave')} onSubmit={() => print && trust.run({ host, fingerprint: print })}>
        <View state={seen} skeleton="text">
          {(h) => <Choice label={t('host.keys')} value={print ?? ''} onChange={setChosen} options={h.keys.map((k) => ({ value: k.fingerprint, label: k.fingerprint, hint: k.type }))} />}
        </View>
      </Form>
    </Dialog>
  );
}
