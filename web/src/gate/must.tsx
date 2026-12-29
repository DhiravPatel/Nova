import { useState } from 'react';
import { toFault, type Fault } from '@/sdk/fault.ts';
import type { Hello } from '@/sdk/live.ts';
import { refreshMe, signOut } from '@/sdk/session.ts';
import { wish } from '@/sdk/wish.ts';
import { Field, Form, PasswordInput } from '@/ui';
import { Frame, Refusal } from './frame.tsx';
import { useGate } from './texts.ts';

/** Stands in front of the desktop until a leaked password has been changed. */
export default function MustChange({ hello }: { hello: Hello }) {
  const t = useGate();
  const [password, setPassword] = useState('');
  const [repeat, setRepeat] = useState('');
  const [fault, setFault] = useState<Fault | null>(null);
  const [busy, setBusy] = useState(false);
  const send = async () => {
    setBusy(true);
    setFault(null);
    try {
      await wish('iam.password.set', { password: password.normalize('NFC'), repeat: repeat.normalize('NFC') });
      await refreshMe();
    } catch (e) {
      const f = toFault(e);
      if (f.code !== 'CANCELLED') setFault(f);
    }
    setBusy(false);
  };
  return (
    <Frame title={t('must.title')} hello={hello}>
      <p>{t('must.body')}</p>
      <Form submit={t('must.submit')} busy={busy} onSubmit={send} onCancel={() => void signOut()} cancel={t('must.signOut')}>
        <Field label={t('claim.newPassword')} required><PasswordInput value={password} onChange={setPassword} autoComplete="new-password" autoFocus maxLength={256} /></Field>
        <Field label={t('claim.repeat')} required check={() => (repeat && repeat !== password ? t('claim.differ') : null)}><PasswordInput value={repeat} onChange={setRepeat} autoComplete="new-password" maxLength={256} /></Field>
        <Refusal fault={fault} />
      </Form>
    </Frame>
  );
}
