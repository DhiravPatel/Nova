import { KeyRound, Smartphone } from 'lucide-react';
import { useEffect, useState } from 'react';
import { openApp } from '@/sdk/apps.ts';
import { toFault, type Fault } from '@/sdk/fault.ts';
import { live, type Hello } from '@/sdk/live.ts';
import { createPasskey, passkeysHere } from '@/sdk/passkeys.ts';
import { wish } from '@/sdk/wish.ts';
import { Button, Choice, Code, CodeBlock, Field, Form, KeyValue, LinkButton, Notice, PasswordInput, QrCode, RecoveryCodes, Select, TextInput } from '@/ui';
import { Frame, Refusal, UseLocal } from './frame.tsx';
import { useGate } from './texts.ts';

interface Info { serverName: string; hostKeys: { kind: string; fingerprint: string }[]; codeWaits: boolean }
interface Account { name: string; fullName: string; fullControl: string[]; usedBy?: string }
interface Begin { kind: 'claim' | 'reset'; accounts: Account[]; account: string; name: string; login: string; passkeys: boolean; shortest: number; keepsPerson: boolean }
/** The three steps that need the server. The page behind an invitation uses the same form with other actions. */
export interface EnrollActions { passkey: string; app: string; finish: string }
interface App { id: string; secret: string; picture: string[] }
export interface Finish { recoveryCodes: string[]; fullControl: string[]; password: boolean }

export const ask = <T,>(action: string, input: unknown = {}) => wish<T>(action, input, { interactive: false });
const letters = (s: string) => s.replace(/[^\p{L}\p{N}]/gu, '').length;

const claimActions: EnrollActions = { passkey: 'ins.claim.passkey', app: 'ins.claim.app', finish: 'ins.claim.finish' };

export function Claim({ hello, code: first, reset, onSignedIn, onSignIn }: {
  hello: Hello;
  /** From the link that the console printed. */
  code: string;
  reset: boolean;
  onSignedIn: () => Promise<void>;
  /** Leads to the normal sign-in, with a sentence that says why. */
  onSignIn: (note?: string) => void;
}) {
  const t = useGate();
  const [code, setCode] = useState(first);
  const [info, setInfo] = useState<Info>();
  const [begun, setBegun] = useState<Begin>();
  const [done, setDone] = useState<Finish>();
  const [account, setAccount] = useState('');
  const [fault, setFault] = useState<Fault | null>(null);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!reset) ask<Info>('ins.claim.info').then(setInfo, (e: unknown) => setFault(toFault(e)));
  }, [reset]);

  /** Runs one step. Faults of the code lead back to its page. */
  const run = async (fn: () => Promise<void>) => {
    if (busy) return;
    setBusy(true);
    setFault(null);
    try {
      await fn();
    } catch (e) {
      if (e instanceof DOMException) setFault({ code: 'IAM-NO-PASSKEY-CREATED', message: t('claim.keyFailed'), next: t('claim.keyFailedBody') });
      else {
        const f = toFault(e);
        if (f.code === 'INS-05-E4') return onSignIn(t('claim.done') + ' ' + t('claim.codesAgain'));
        if (f.code === 'OFFLINE' || f.code === 'OUTCOME-UNKNOWN') {
          // The answer was lost. If the owner was stored, only the sign-in is left to do.
          const now = await live.greet().catch(() => null);
          if (begun && now?.claimed && (!reset || !now.reset)) return onSignIn(t('claim.done') + ' ' + t('claim.codesAgain'));
        }
        if (/^INS-05-E[123]$/.test(f.code)) {
          setBegun(undefined);
          setCode('');
        }
        setFault(f);
      }
    } finally {
      setBusy(false);
    }
  };
  const title = t(reset ? 'claim.resetTitle' : 'claim.title');

  if (fault?.code === 'INS-05-E3') return <Owned hello={hello} onSignIn={() => onSignIn()} />;
  if (done) {
    return (
      <Frame title={t('claim.codes')} hello={hello} wide>
        {done.fullControl.length > 0 && <Notice tone="warning">{t('claim.codesFull', { account })}</Notice>}
        <RecoveryCodes codes={done.recoveryCodes} server={hello.serverName} password={done.password} only={!reset}
          check={(typed) => ask('iam.recovery.saved', { code: typed })}
          onLater={async () => { await onSignedIn(); if (!reset) openApp('welcome'); }}
          onSaved={async () => { await onSignedIn(); if (!reset) openApp('welcome'); }} />
      </Frame>
    );
  }
  if (begun) {
    return <Enroll hello={hello} title={reset ? title : t('claim.about')} proof={{ code }} actions={claimActions} begun={begun} busy={busy} fault={fault} run={run}
      onBack={() => { setBegun(undefined); setFault(null); }} onDone={(f, a) => { setAccount(a); setDone(f); }} />;
  }
  const left = Number(fault?.data?.['left'] ?? 0);
  return (
    <Frame title={title} hello={hello} wide>
      <p>{t(reset ? 'claim.resetBody' : 'claim.body', { server: hello.serverName })}</p>
      <UseLocal hash={code && `#claim=${encodeURIComponent(code)}`} />
      {!!info?.hostKeys.length && (
        <div>
          <p className="font-semibold">{t('claim.keys')}</p>
          <p className="mb-1 text-small text-soft">{t('claim.keysBody')}</p>
          <KeyValue items={[{ label: t('claim.server'), value: info.serverName }, { label: t('claim.address'), value: location.host },
            ...info.hostKeys.map((k) => ({ label: t('claim.key', { kind: k.kind }), value: <Code>{k.fingerprint}</Code> }))]} />
        </div>
      )}
      <Form submit={t('claim.submit')} busy={busy} onSubmit={() => run(async () => setBegun(await ask<Begin>('ins.claim.begin', { code })))}>
        <Field label={t('claim.code')} hint={t('claim.codeHint')} required check={() => (code && letters(code) !== 20 ? t('claim.codeCheck') : null)}>
          <TextInput value={code} onChange={setCode} mono autoFocus autoComplete="off" maxLength={80} />
        </Field>
        <Refusal fault={fault} />
        {left > 0 && <p className="text-small text-soft">{t('claim.left', { left })}</p>}
      </Form>
      {(fault?.code === 'INS-05-E1' || fault?.code === 'INS-05-E2' || (info && !info.codeWaits)) && (
        <div className="flex flex-col gap-2">
          <p className="font-semibold">{t('claim.newCode')}</p>
          <p>{t('claim.newCodeBody')}</p>
          <CodeBlock label={t(reset ? 'commandRecover' : 'commandClaim')} text={reset ? 'sudo nova recover' : 'sudo nova claim-code'} />
          <p className="text-small text-soft">{t('claim.expiredNow')}</p>
        </div>
      )}
      {hello.claimed && <LinkButton className="self-start" onClick={() => onSignIn()}>{t('toSignIn')}</LinkButton>}
      {hello.dev && !reset && (
        <Notice tone="danger" action={{ label: t('dev'), run: () => run(async () => { await ask('iam.dev-sign-in'); await onSignedIn(); }) }}>{t('devNote')}</Notice>
      )}
    </Frame>
  );
}

export function Owned({ hello, onSignIn }: { hello: Hello; onSignIn: () => void }) {
  const t = useGate();
  return (
    <Frame title={t('claim.owned')} hello={hello}>
      <p>{t('claim.ownedBody')}</p>
      <CodeBlock label={t('commandRecover')} text="sudo nova recover --ownership" />
      <Button variant="primary" onClick={onSignIn}>{t('toSignIn')}</Button>
    </Frame>
  );
}

/** Name, account and the way to sign in. Without `accounts` the server has already decided about the account. */
export function Enroll({ hello, title, proof, actions, begun: b, busy, fault, run, onBack, onDone }: {
  hello: Hello; title: string;
  /** The secret that allows it, sent with every step. */
  proof: Record<string, string>; actions: EnrollActions;
  begun: Omit<Begin, 'kind' | 'accounts' | 'account'> & Partial<Pick<Begin, 'accounts' | 'account'>>; busy: boolean; fault: Fault | null;
  run: (fn: () => Promise<void>) => Promise<void>; onBack: () => void; onDone: (f: Finish, account: string) => void;
}) {
  const t = useGate();
  const keys = b.passkeys && passkeysHere();
  const [name, setName] = useState(b.name);
  const [login, setLogin] = useState(b.login);
  const [account, setAccount] = useState(b.account ?? '');
  const [method, setMethod] = useState<'passkey' | 'password'>(keys ? 'passkey' : 'password');
  const [password, setPassword] = useState('');
  const [repeat, setRepeat] = useState('');
  const [app, setApp] = useState<App>();
  const [digits, setDigits] = useState('');
  const chosen = b.accounts?.find((a) => a.name === account);
  const field = (id: string) => (fault && (fault.data?.['field'] === id || (id === 'login' && fault.code === 'PRM-LOGIN-TAKEN')) ? fault.message : undefined);
  const secret = password.normalize('NFC');
  const who = { ...proof, name, login };
  const last = b.accounts ? { ...who, account } : who;
  const offset = Number(fault?.data?.['clockOffsetSeconds'] ?? 0);

  const passkey = () => run(async () => {
    const o = await ask<{ flow: string; passkey: PublicKeyCredentialCreationOptionsJSON }>(actions.passkey, who);
    onDone(await ask<Finish>(actions.finish, { ...last, flow: o.flow, passkey: await createPasskey(o.passkey), password: secret || undefined }), account);
  });

  if (b.accounts && !b.accounts.length) {
    return <Frame title={title} hello={hello} wide><Notice tone="warning" title={t('claim.noAccount')} action={{ label: t('claim.back'), run: onBack }}>{t('claim.noAccountBody')}</Notice></Frame>;
  }
  if (app) {
    return (
      <Frame title={t('claim.app')} hello={hello} wide>
        <p>{t('claim.appBody')}</p>
        <div className="flex flex-wrap items-start gap-4">
          <QrCode rows={app.picture} />
          <div className="min-w-0 flex-1 basis-48"><p className="font-semibold">{t('claim.secret')}</p><CodeBlock label={t('claim.secret')} text={app.secret} wrap /><p className="mt-1 text-small text-soft">{t('claim.secretHint')}</p></div>
        </div>
        <Form submit={t('claim.finish')} busy={busy} onCancel={() => setApp(undefined)} cancel={t('claim.back')}
          onSubmit={() => run(async () => onDone(await ask<Finish>(actions.finish, { ...last, password: secret, app: app.id, appCode: digits }), account))}>
          <Field label={t('claim.appCode')} hint={t('second.appHint')} required><TextInput value={digits} onChange={setDigits} mono inputMode="numeric" autoComplete="one-time-code" autoFocus maxLength={10} /></Field>
          <Refusal fault={fault} />
          {offset !== 0 && <Notice tone="warning">{t('claim.clock', { minutes: Math.max(1, Math.round(Math.abs(offset) / 60)), way: offset < 0 ? 'slow' : 'fast' })}</Notice>}
        </Form>
      </Frame>
    );
  }
  const short = password.length > 0 && [...password].length < b.shortest ? t('claim.short', { shortest: b.shortest }) : null;
  return (
    <Frame title={title} hello={hello} wide>
      <Form submit={t(method === 'passkey' ? 'claim.create' : 'claim.toApp')} busy={busy} onCancel={onBack} cancel={t('claim.back')}
        onSubmit={() => (method === 'passkey' ? passkey() : run(async () => setApp(await ask<App>(actions.app, who))))}>
        {!b.keepsPerson && (
          <>
            <Field label={t('claim.name')} hint={t('claim.nameHint')} required error={field('name')} check={() => ([...name.trim()].length > 60 ? t('claim.nameCheck') : null)}>
              <TextInput value={name} onChange={setName} autoFocus autoComplete="name" maxLength={120} />
            </Field>
            <Field label={t('claim.login')} hint={t('claim.loginHint')} required error={field('login')}><TextInput value={login} onChange={setLogin} mono autoComplete="username" maxLength={64} /></Field>
          </>
        )}
        {b.accounts && <Field label={t('claim.account')} hint={t('claim.accountHint')} required error={field('account')}>
          <Select value={account} onChange={setAccount} options={b.accounts.map((a) => ({ value: a.name, label: a.name, hint: [a.fullName, a.fullControl.length ? t('claim.fullShort') : ''].filter(Boolean).join(' · ') || undefined }))} />
        </Field>}
        {!!chosen?.fullControl.length && <Notice tone="warning" title={t('claim.full', { account })}>{t('claim.fullBody')}</Notice>}
        {keys ? (
          <Field label={t('claim.method')} required>
            <Choice label={t('claim.method')} value={method} onChange={setMethod} options={[
              { value: 'passkey', label: t('claim.methodPasskey'), hint: t('claim.methodPasskeyHint'), icon: KeyRound },
              { value: 'password', label: t('claim.methodPassword'), hint: t('claim.methodPasswordHint'), icon: Smartphone },
            ]} />
          </Field>
        ) : <Notice>{t(b.passkeys ? 'claim.noPasskeysBrowser' : 'claim.noPasskeys')}</Notice>}
        <Field label={t(method === 'passkey' ? 'claim.emergency' : 'claim.newPassword')} hint={t(method === 'passkey' ? 'claim.emergencyHint' : 'claim.newPasswordHint', { shortest: b.shortest })}
          required={method === 'password'} error={field('password')} check={() => short}>
          <PasswordInput value={password} onChange={setPassword} autoComplete="new-password" maxLength={256} />
        </Field>
        {password && (
          <Field label={t('claim.repeat')} required check={() => (repeat && repeat !== password ? t('claim.differ') : null)}>
            <PasswordInput value={repeat} onChange={setRepeat} autoComplete="new-password" maxLength={256} />
          </Field>
        )}
        <Refusal fault={fault} />
      </Form>
    </Frame>
  );
}
