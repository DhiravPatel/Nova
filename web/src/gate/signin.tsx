import { KeyRound } from 'lucide-react';
import { useState } from 'react';
import { toFault, type Fault } from '@/sdk/fault.ts';
import type { Hello } from '@/sdk/live.ts';
import { notify } from '@/sdk/notices.ts';
import { askPasskey, passkeysHere } from '@/sdk/passkeys.ts';
import { wish } from '@/sdk/wish.ts';
import { Button, Checkbox, CodeBlock, Disclosure, Field, Form, LinkButton, Notice, PasswordInput, TextInput } from '@/ui';
import { After, type AskMove, type News } from './after.tsx';
import { Frame, Refusal, UseLocal } from './frame.tsx';
import { useGate } from './texts.ts';

interface Answer {
  done: boolean;
  need?: 'second-factor';
  ticket?: string;
  methods?: ('app' | 'recovery')[];
  recoveryLeft?: number;
  news?: News[];
  move?: AskMove;
}
const ask = <T,>(action: string, input: unknown) => wish<T>(action, input, { interactive: false });

export function SignIn({ hello, expired, note, noteTone, onSignedIn, onCode }: {
  hello: Hello;
  expired: boolean;
  /** Why this page appears, for example after a claim whose answer was lost. */
  note?: string;
  noteTone?: 'info' | 'warning';
  onSignedIn: () => Promise<void>;
  onCode: () => void;
}) {
  const t = useGate();
  const keys = !!hello.passkeys && passkeysHere();
  const [way, setWay] = useState<'passkey' | 'password'>(keys ? 'passkey' : 'password');
  const [login, setLogin] = useState('');
  const [password, setPassword] = useState('');
  const [stay, setStay] = useState(false);
  const [second, setSecond] = useState<{ ticket: string; methods: ('app' | 'recovery')[] } | null>(null);
  const [fault, setFault] = useState<Fault | null>(null);
  const [stopped, setStopped] = useState(false);
  const [busy, setBusy] = useState(false);
  const [after, setAfter] = useState<Answer>();

  const enter = async (a: Answer) => {
    await onSignedIn();
    if (a.recoveryLeft !== undefined) notify({ tone: 'warning', text: t('left', { left: a.recoveryLeft }), body: t('leftBody'), forMs: 0 });
  };
  const run = async (fn: () => Promise<Answer>) => {
    if (busy) return;
    setBusy(true);
    setFault(null);
    setStopped(false);
    try {
      const a = await fn();
      if (a.need) {
        setSecond({ ticket: a.ticket!, methods: a.methods ?? [] });
        setPassword('');
      } else {
        if (a.news?.length || a.move) setAfter(a);
        else await enter(a);
        return;
      }
    } catch (e) {
      if (e instanceof DOMException) setStopped(true);
      else {
        const f = toFault(e);
        if (f.code === 'IAM-START-AGAIN') setSecond(null);
        setFault(f);
      }
    }
    setBusy(false);
  };
  const passkey = () => run(async () => {
    const options = await ask<PublicKeyCredentialRequestOptionsJSON>('iam.passkey.challenge', {});
    return ask<Answer>('iam.passkey.sign-in', { passkey: await askPasskey(options), stay });
  });
  // Different keyboards write the same letter in different ways, so the password gets one form.
  const byPassword = () => run(() => ask<Answer>('iam.password.sign-in', { login: login.trim(), password: password.normalize('NFC'), stay }));

  if (after) return <After hello={hello} news={after.news ?? []} move={after.move} onDone={() => enter(after)} />;
  const title = expired ? t('expired') : t('signIn', { server: hello.serverName });
  if (second) return <Frame title={t('second.title')} hello={hello}><Second key={second.ticket} {...second} busy={busy} fault={fault} onBack={() => { setSecond(null); setFault(null); }} onSend={(kind, code) => run(() => ask<Answer>('iam.second-factor', { ticket: second.ticket, kind, code, stay }))} /></Frame>;
  const box = <Checkbox checked={stay} onChange={setStay} label={t('stay')} hint={t('stayHint')} />;
  return (
    <Frame title={title} hello={hello}>
      {expired && <p>{t('expiredBody')}</p>}
      {note && <Notice tone={noteTone ?? 'success'}>{note}</Notice>}
      <UseLocal />
      {way === 'passkey' ? (
        <>
          <Button variant="primary" icon={KeyRound} busy={busy} onClick={() => void passkey()} autoFocus>{t('passkey')}</Button>
          <p className="text-small text-soft">{t('passkeyHint')}</p>
          {box}
          {stopped && <Notice tone="warning" title={t('notFinished')}>{t('notFinishedBody')}</Notice>}
          <Refusal fault={fault} />
          <LinkButton className="self-start" onClick={() => { setWay('password'); setFault(null); setStopped(false); }}>{t('usePassword')}</LinkButton>
        </>
      ) : (
        <>
          <Form submit={t('next')} busy={busy} onSubmit={byPassword}>
            <Field label={t('login')} required><TextInput value={login} onChange={setLogin} mono autoComplete="username" autoFocus maxLength={256} /></Field>
            <Field label={t('password')} required><PasswordInput value={password} onChange={setPassword} maxLength={256} /></Field>
            {box}
            <Refusal fault={fault} />
          </Form>
          {keys && <LinkButton className="self-start" onClick={() => { setWay('passkey'); setFault(null); }}>{t('usePasskey')}</LinkButton>}
        </>
      )}
      <Disclosure title={t('lost')}>
        <div className="flex flex-col gap-2">
          <p>{t('lostBody')}</p>
          <CodeBlock label={t('commandRecover')} text="sudo nova recover" />
          <p>{t('lostThen')}</p>
          <LinkButton className="self-start" onClick={onCode}>{t('enterCode')}</LinkButton>
        </div>
      </Disclosure>
      {hello.dev && (
        <Notice tone="danger" action={{ label: t('dev'), run: () => run(() => ask<Answer>('iam.dev-sign-in', {})) }}>{t('devNote')}</Notice>
      )}
    </Frame>
  );
}

function Second({ methods, busy, fault, onSend, onBack }: { methods: ('app' | 'recovery')[]; busy: boolean; fault: Fault | null; onSend: (kind: 'app' | 'recovery', code: string) => unknown; onBack: () => void }) {
  const t = useGate();
  const [kind, setKind] = useState(methods[0] ?? 'app');
  const [code, setCode] = useState('');
  const other = methods.find((m) => m !== kind);
  return (
    <>
      <Form submit={t('second.submit')} busy={busy} onCancel={onBack} cancel={t('second.back')} onSubmit={() => onSend(kind, code)}>
        <Field key={kind} label={t(`second.${kind}`)} hint={t(`second.${kind}Hint`)} required>
          <TextInput value={code} onChange={setCode} mono autoFocus inputMode={kind === 'app' ? 'numeric' : 'text'} autoComplete={kind === 'app' ? 'one-time-code' : 'off'} maxLength={40} />
        </Field>
        <Refusal fault={fault} />
        {fault?.code === 'IAM-02-E2' && kind === 'app' && <p className="text-small text-soft">{t('second.clock')}</p>}
      </Form>
      {other && <LinkButton className="self-start" onClick={() => { setKind(other); setCode(''); }}>{t(other === 'app' ? 'second.useApp' : 'second.useRecovery')}</LinkButton>}
    </>
  );
}
