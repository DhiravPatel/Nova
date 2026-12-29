import { KeyRound } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { openApp } from '@/sdk/apps.ts';
import { toFault, type Fault } from '@/sdk/fault.ts';
import { useMe } from '@/sdk/me.ts';
import { notify } from '@/sdk/notices.ts';
import { askPasskey, passkeysHere } from '@/sdk/passkeys.ts';
import { session, sessionEnded } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { wish } from '@/sdk/wish.ts';
import { Button, Checkbox, Dialog, Field, FaultNotice, Form, LinkButton, Notice, PasswordInput, TextInput, View } from '@/ui';

interface Options {
  methods: ('passkey' | 'code' | 'password')[];
  passkey?: PublicKeyCredentialRequestOptionsJSON;
  /** How long one check may cover; 0 means this action only. */
  minutes?: number;
}
const read = (action: string) => wish<Options>('iam.confirm.options', { action }, { interactive: false });

/**
 * Proves that the right person is there now. Opened by the library when the
 * server answers IDENTITY; onDone(true) repeats the wish. The shapes of
 * iam.confirm are described in docs/api-iam.md.
 */
export function IdentityCheck({ action, what, onDone }: { action: string; what?: string; onDone: (ok: boolean) => void }) {
  const c = useT('core');
  const { server } = useMe();
  const dev = useStore(session, (s) => !!s.hello?.dev);
  const [options, setOptions] = useState<Options>();
  const [fault, setFault] = useState<Fault | null>(null);
  const [code, setCode] = useState('');
  const [password, setPassword] = useState('');
  const [remember, setRemember] = useState(true);
  const [busy, setBusy] = useState(false);

  /** Three wrong answers lock the session: the desktop stays behind the sign-in page. */
  const failed = (e: unknown) => {
    const f = toFault(e);
    if (f.code === 'IAM-05-E3') {
      onDone(false);
      notify({ tone: 'warning', text: f.message, body: f.next, forMs: 0 });
      return sessionEnded();
    }
    setFault(f);
  };
  const ask = () => {
    setFault(null);
    read(action).then(setOptions, failed);
  };
  // eslint-disable-next-line react-hooks/exhaustive-deps -- once for each dialog
  useEffect(ask, []);
  const confirm = async (make: () => Promise<Record<string, unknown>>) => {
    setBusy(true);
    setFault(null);
    try {
      await wish('iam.confirm', { action, once: !remember, ...(await make()) }, { interactive: false });
      return onDone(true);
    } catch (e) {
      if (e instanceof DOMException) setFault({ code: 'IAM-05-E1', message: c('identity.failed'), detail: e.message });
      else failed(e);
    }
    setBusy(false);
    setCode('');
    // A challenge can be used once only.
    read(action).then(setOptions, () => {});
  };
  const free = async () => {
    try {
      await wish('iam.dev-confirm', { action }, { interactive: false });
      onDone(true);
    } catch (e) {
      failed(e);
    }
  };
  const can = !!options?.methods.includes('passkey') && !!options.passkey && passkeysHere();
  const none = fault?.code === 'IAM-05-E2' || (options && !can && !options.methods.some((m) => m !== 'passkey'));
  return (
    <Dialog open size="small" onClose={() => onDone(false)} title={c('identity.title')} description={what ? c('identity.forAction', { what, server: server.name }) : c('identity.general', { server: server.name })}>
      {none ? (
        <Notice tone="warning" title={c('identity.none')} action={{ label: c('identity.setUp'), run: () => { onDone(false); openApp('account'); } }}>{c('identity.noneBody')}</Notice>
      ) : (
        <View state={{ data: options, fault: options ? null : fault, loading: !options && !fault, retry: ask }} skeleton="text">
          {(o) => (
            <div className="flex flex-col gap-4 pb-1">
              {can && <Button variant="primary" icon={KeyRound} busy={busy} onClick={() => void confirm(async () => ({ passkey: await askPasskey(o.passkey!) }))}>{c('identity.passkey')}</Button>}
              {o.methods.includes('code') && (
                <Form submit={c('identity.submit')} busy={busy} onCancel={() => onDone(false)} onSubmit={() => confirm(() => Promise.resolve({ code: code.replace(/\s/g, '') }))}>
                  <Field label={c('identity.code')} hint={c('identity.codeHint')} required><TextInput value={code} onChange={setCode} mono inputMode="numeric" autoComplete="one-time-code" autoFocus={!can} /></Field>
                </Form>
              )}
              {o.methods.includes('password') && (
                <Form submit={c('identity.submitPassword')} busy={busy} onCancel={() => onDone(false)} onSubmit={() => confirm(() => Promise.resolve({ password: password.normalize('NFC') }))}>
                  <Field label={c('identity.password')} required><PasswordInput value={password} onChange={setPassword} autoFocus={!can} /></Field>
                </Form>
              )}
              {!!o.minutes && <Checkbox checked={remember} onChange={setRemember} label={c('identity.remember', { minutes: o.minutes })} hint={c('identity.rememberHint')} />}
              {fault && <FaultNotice fault={fault} />}
            </div>
          )}
        </View>
      )}
      {dev && <LinkButton onClick={() => void free()}>{c('identity.dev')}</LinkButton>}
    </Dialog>
  );
}
