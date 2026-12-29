import { useState } from 'react';
import { useT } from '@/i18n';
import { createPasskey, invalidate, isCancelled, notify, toFault, useAction, wish, type Fault } from '@/sdk';
import { Button, Checkbox, CodeBlock, Dialog, Field, FaultNotice, Form, Notice, PasswordInput, QrCode, TextInput } from '@/ui';
import type { AppSetup } from './types.ts';

export function PasskeyDialog({ onClose }: { onClose: () => void }) {
  const t = useT('iam');
  const [name, setName] = useState(t('passkeys.suggested'));
  const [fault, setFault] = useState<Fault | null>(null);
  const [busy, setBusy] = useState(false);
  const add = async () => {
    setBusy(true);
    setFault(null);
    try {
      const o = await wish<{ flow: string; passkey: PublicKeyCredentialCreationOptionsJSON }>('iam.passkey.begin');
      const out = await wish<{ name: string }>('iam.passkey.finish', { flow: o.flow, name, passkey: await createPasskey(o.passkey) });
      invalidate('iam.account.get');
      notify({ tone: 'success', text: t('passkeys.added', { name: out.name }) });
      return onClose();
    } catch (e) {
      if (e instanceof DOMException) setFault({ code: 'IAM-NO-PASSKEY-CREATED', message: t('passkeys.failed'), next: t('passkeys.failedBody'), detail: e.name });
      else if (!isCancelled(e)) setFault(toFault(e));
    }
    setBusy(false);
  };
  return (
    <Dialog open size="small" onClose={onClose} title={t('passkeys.add')} description={t('passkeys.about')}>
      <Form submit={t('passkeys.continue')} busy={busy} fault={fault} onCancel={onClose} onSubmit={add}>
        <Field label={t('passkeys.name')} hint={t('passkeys.nameHint')} required><TextInput value={name} onChange={setName} autoFocus maxLength={40} /></Field>
      </Form>
    </Dialog>
  );
}

export function AppDialog({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const t = useT('iam');
  const [name, setName] = useState(t('apps.default'));
  const [setup, setSetup] = useState<AppSetup>();
  const [code, setCode] = useState('');
  const begin = useAction<{ name: string }, AppSetup>('iam.app.begin', { faults: 'inline', onDone: setSetup });
  const finish = useAction<{ id: string; code: string }, { name: string }>('iam.app.finish', { faults: 'inline', invalidate: 'iam.account.get', done: (o) => t('apps.added', { name: o.name }), onDone });
  const offset = Number(finish.fault?.data?.['clockOffsetSeconds'] ?? 0);
  const close = () => {
    if (setup) notify({ text: t('apps.unfinished') });
    onClose();
  };
  return (
    <Dialog open sticky={!!setup} onClose={close} title={t('apps.add')} description={setup ? t('apps.scan') : t('apps.about')}>
      {!setup ? (
        <Form submit={t('apps.start')} busy={begin.busy} fault={begin.fault} onCancel={close} onSubmit={() => begin.run({ name })}>
          <Field label={t('apps.name')} hint={t('apps.nameHint')} required><TextInput value={name} onChange={setName} autoFocus maxLength={40} /></Field>
        </Form>
      ) : (
        <div className="flex flex-col gap-4">
          <div className="flex flex-wrap items-start gap-4">
            <QrCode rows={setup.picture} />
            <div className="min-w-0 flex-1 basis-48"><p className="mb-1 font-semibold">{t('apps.secret')}</p><CodeBlock label={t('apps.secret')} text={setup.secret} wrap /></div>
          </div>
          <Form submit={t('apps.finish')} busy={finish.busy} fault={finish.fault} onCancel={close} onSubmit={() => finish.run({ id: setup.id, code })}>
            <Field label={t('apps.code')} hint={t('apps.codeHint')} required><TextInput value={code} onChange={setCode} mono inputMode="numeric" autoComplete="one-time-code" autoFocus maxLength={10} /></Field>
            {offset !== 0 && <Notice tone="warning">{t('apps.clock', { minutes: Math.max(1, Math.round(Math.abs(offset) / 60)), way: offset < 0 ? 'slow' : 'fast' })}</Notice>}
          </Form>
        </div>
      )}
    </Dialog>
  );
}

/** Five groups of four letters and digits without lookalikes: about 98 random bits. */
export function suggestion(): string {
  const abc = '23456789abcdefghjkmnpqrstvwxyz';
  const out: string[] = [];
  while (out.length < 20) for (const b of crypto.getRandomValues(new Uint8Array(32))) if (b < 240 && out.length < 20) out.push(abc[b % 30]!);
  return out.join('').replace(/(.{4})(?=.)/g, '$1-');
}

export function PasswordDialog({ shortest, onClose }: { shortest: number; onClose: () => void }) {
  const t = useT('iam');
  const [password, setPassword] = useState('');
  const [repeat, setRepeat] = useState('');
  const [others, setOthers] = useState(true);
  const [made, setMade] = useState('');
  const set = useAction<{ password: string; repeat: string; endOthers: boolean }, { ended: number }>('iam.password.set', {
    faults: 'inline', invalidate: ['iam.account.get', 'iam.sessions.list'], done: (o) => t('password.done', { ended: o.ended }), onDone: onClose,
  });
  const at = (field: string) => (set.fault?.data?.['field'] === field ? set.fault.message : undefined);
  const suggest = () => {
    const p = suggestion();
    setMade(p);
    setPassword(p);
    setRepeat(p);
    set.clear();
  };
  const length = [...password].length;
  return (
    <Dialog open onClose={onClose} title={t('password.title')} sticky={!!made}>
      <Form submit={t('password.change')} busy={set.busy} onCancel={onClose} onSubmit={() => set.run({ password: password.normalize('NFC'), repeat: repeat.normalize('NFC'), endOthers: others })}>
        <Field label={t('password.new')} hint={t('password.newHint', { shortest })} required error={at('password')} check={() => (length > 0 && length < shortest ? t('password.short', { shortest }) : null)}>
          <PasswordInput value={password} onChange={setPassword} autoComplete="new-password" autoFocus maxLength={256} />
        </Field>
        <Field label={t('password.repeat')} required error={at('repeat')} check={() => (repeat && repeat !== password ? t('password.differ') : null)}>
          <PasswordInput value={repeat} onChange={setRepeat} autoComplete="new-password" maxLength={256} />
        </Field>
        {made && made === password ? <div><p className="mb-1 font-semibold">{t('password.suggested')}</p><CodeBlock label={t('password.suggested')} text={made} /></div> : <div><Button small onClick={suggest}>{t('password.suggest')}</Button></div>}
        <Checkbox checked={others} onChange={setOthers} label={t('password.others')} hint={t('password.othersHint')} />
        {set.fault && !set.fault.data?.['field'] && <FaultNotice fault={set.fault} />}
      </Form>
    </Dialog>
  );
}
