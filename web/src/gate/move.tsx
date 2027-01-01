import { useEffect, useState } from 'react';
import { toFault, type Fault } from '@/sdk/fault.ts';
import { format } from '@/sdk/format.ts';
import { live, type Hello } from '@/sdk/live.ts';
import { createPasskey, passkeysHere } from '@/sdk/passkeys.ts';
import { me } from '@/sdk/me.ts';
import { completeSignIn, session } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { Button, CodeBlock, FaultNotice, Field, Form, KeyValue, Notice, PasswordInput, QrCode, TextInput } from '@/ui';
import { ask } from './claim.tsx';
import { Frame, Refusal } from './frame.tsx';
import { Unsafe } from './index.tsx';
import { moving } from './link.ts';
import { useGate } from './texts.ts';

interface Look { name: string; login: string; host: string; passkeys: boolean; until: string; password: boolean; shortest: number }
interface Begun { flow?: string; passkey?: PublicKeyCredentialCreationOptionsJSON; app?: { secret: string; picture: string[] } }
const leave = () => moving.set('');

/** The page behind a personal link: registers a way to sign in at NOVA's new address (IAM-16). */
export default function Move({ hello, token }: { hello: Hello; token: string }) {
  const t = useGate();
  const inside = useStore(session, (s) => s.state === 'in' || s.state === 'expired');
  const other = useStore(me, (m) => m?.person.name ?? '');
  const [look, setLook] = useState<Look>();
  const [app, setApp] = useState<Begun['app']>();
  const [name, setName] = useState('');
  const [password, setPassword] = useState('');
  const [repeat, setRepeat] = useState('');
  const [digits, setDigits] = useState('');
  const [fault, setFault] = useState<Fault | null>(null);
  const [busy, setBusy] = useState(false);
  const safe = hello.safe !== false;

  const read = () => {
    setFault(null);
    ask<Look>('iam.move.look', { token }).then(setLook, (e: unknown) => setFault(toFault(e)));
  };
  // eslint-disable-next-line react-hooks/exhaustive-deps -- once for each link
  useEffect(() => { if (safe) read(); }, []);
  const run = async (fn: () => Promise<unknown>) => {
    if (busy) return;
    setBusy(true);
    setFault(null);
    try {
      await fn();
    } catch (e) {
      setFault(e instanceof DOMException ? { code: 'IAM-NO-PASSKEY-CREATED', message: t('claim.keyFailed'), next: t('claim.keyFailedBody') } : toFault(e));
    } finally {
      setBusy(false);
    }
  };
  const enter = async () => {
    // Whoever was signed in here before has been replaced.
    if (inside) return void location.reload();
    await completeSignIn();
    leave();
  };
  const passkey = () => run(async () => {
    const o = await ask<Begun>('iam.move.begin', { token });
    await ask('iam.move.finish', { token, flow: o.flow, name, passkey: await createPasskey(o.passkey!) });
    await enter();
  });
  const signOut = () => run(async () => {
    await ask('iam.signOut');
    live.stop();
    session.set({ state: 'out', hello: await live.greet() });
  });

  if (!safe) return <Unsafe hello={hello} />;
  if (fault?.code === 'IAM-16-E2' || fault?.code === 'IAM-OTHER-ADDRESS') {
    return (
      <Frame title={t('move.void')} hello={hello}>
        <Notice tone="warning" title={fault.message}>{fault.code === 'IAM-16-E2' ? t('move.voidBody') : fault.next}</Notice>
        <Button className="self-start" onClick={leave}>{t(inside ? 'invite.toNova' : 'toSignIn')}</Button>
      </Frame>
    );
  }
  if (!look) {
    return <Frame title={t(fault ? 'move.void' : 'invite.opening')} hello={hello}>{fault ? <FaultNotice fault={fault} retry={read} /> : <p role="status" className="text-soft">{t('invite.opening')}</p>}</Frame>;
  }
  const facts = <KeyValue items={[{ label: t('login'), value: look.login }, { label: t('move.address'), value: look.host }, { label: t('invite.valid'), value: format.dateTime(look.until) }]} />;
  if (inside) {
    return (
      <Frame title={t('move.title', { name: look.name })} hello={hello}>
        <Notice tone="warning" title={t('invite.other', { name: other })}>{t('move.otherBody')}</Notice>
        {fault && <FaultNotice fault={fault} />}
        <div className="flex flex-wrap gap-2"><Button variant="primary" busy={busy} onClick={() => void signOut()}>{t('invite.signOut')}</Button><Button onClick={leave}>{t('invite.stay')}</Button></div>
      </Frame>
    );
  }
  if (look.passkeys) {
    return (
      <Frame title={t('move.title', { name: look.name })} hello={hello}>
        <p>{t('move.body')}</p>
        {facts}
        {passkeysHere() ? (
          <Form submit={t('move.create')} busy={busy} onSubmit={passkey}>
            <Field label={t('move.name')} hint={t('move.nameHint')}><TextInput value={name} onChange={setName} autoFocus maxLength={40} /></Field>
            <Refusal fault={fault} />
          </Form>
        ) : <Notice tone="warning">{t('move.noBrowser')}</Notice>}
      </Frame>
    );
  }
  const offset = Number(fault?.data?.['clockOffsetSeconds'] ?? 0);
  return (
    <Frame title={t('move.title', { name: look.name })} hello={hello} wide>
      <Notice>{t('move.number')}</Notice>
      {facts}
      {!app ? <><Refusal fault={fault} /><Button variant="primary" className="self-start" busy={busy} onClick={() => void run(async () => setApp((await ask<Begun>('iam.move.begin', { token })).app))}>{t('claim.toApp')}</Button></> : (
        <>
          <p>{t('claim.appBody')}</p>
          <div className="flex flex-wrap items-start gap-4">
            <QrCode rows={app.picture} />
            <div className="min-w-0 flex-1 basis-48"><p className="font-semibold">{t('claim.secret')}</p><CodeBlock label={t('claim.secret')} text={app.secret} wrap /><p className="mt-1 text-small text-soft">{t('claim.secretHint')}</p></div>
          </div>
          <Form submit={t('claim.finish')} busy={busy} onSubmit={() => run(async () => { await ask('iam.move.finish', { token, code: digits, password: password.normalize('NFC'), repeat: repeat.normalize('NFC') }); await enter(); })}>
            {!look.password && <>
              <Field label={t('password')} hint={t('move.passwordHint', { shortest: look.shortest })} required error={fault?.data?.['field'] === 'password' ? fault.message : undefined}><PasswordInput autoComplete="new-password" value={password} onChange={setPassword} maxLength={256} /></Field>
              <Field label={t('claim.repeat')} required error={fault?.data?.['field'] === 'repeat' ? fault.message : undefined}><PasswordInput autoComplete="new-password" value={repeat} onChange={setRepeat} maxLength={256} /></Field>
            </>}
            <Field label={t('claim.appCode')} hint={t('second.appHint')} required><TextInput value={digits} onChange={setDigits} mono inputMode="numeric" autoComplete="one-time-code" maxLength={10} /></Field>
            <Refusal fault={['password', 'repeat'].includes(String(fault?.data?.['field'])) ? null : fault} />
            {offset !== 0 && <Notice tone="warning">{t('claim.clock', { minutes: Math.max(1, Math.round(Math.abs(offset) / 60)), way: offset < 0 ? 'slow' : 'fast' })}</Notice>}
          </Form>
        </>
      )}
    </Frame>
  );
}
