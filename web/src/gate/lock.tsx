import { KeyRound, LockKeyhole } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { toFault, type Fault } from '@/sdk/fault.ts';
import type { Hello } from '@/sdk/live.ts';
import { lockEnded, tellServer, unlocked } from '@/sdk/lock.ts';
import { askPasskey, passkeysHere } from '@/sdk/passkeys.ts';
import { wish } from '@/sdk/wish.ts';
import { Button, Field, Form, LinkButton, Notice, PasswordInput, TextInput, useLate } from '@/ui';
import { format } from '@/sdk/format.ts';
import { Frame, Refusal } from './frame.tsx';
import { useGate } from './texts.ts';

interface Lock {
  locked: boolean;
  why?: 'person' | 'idle' | 'checks';
  shows: 'nothing' | 'clock' | 'alerts';
  alerts?: number;
  name?: string;
  methods: ('passkey' | 'code' | 'password')[];
  passkey?: PublicKeyCredentialRequestOptionsJSON;
  left: number;
}
const ask = <T,>(action: string, input: unknown = {}) => wish<T>(action, input, { interactive: false, reading: true });

/** Stands alone in the page: behind it there is nothing that could be uncovered (IAM-07). */
export default function LockPage({ hello }: { hello: Hello }) {
  const t = useGate();
  const [lock, setLock] = useState<Lock>();
  const [offline, setOffline] = useState(false);
  const [fault, setFault] = useState<Fault | null>(null);
  const [stopped, setStopped] = useState(false);
  const [code, setCode] = useState('');
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const late = useLate(400);

  /** The session may be over by now: then the sign-in page follows. */
  const over = (f: Fault) => {
    if (f.code === 'IAM-07-E2') lockEnded('failures');
    else if (f.code === 'SIGNED-OUT') lockEnded('ended');
    else return false;
    return true;
  };
  const read = useCallback(async () => {
    try {
      // A lock without a connection never reached the server, so it is said again first.
      if (!(await tellServer())) return setOffline(true);
      setLock(await ask<Lock>('iam.lock.get'));
      setOffline(false);
    } catch (e) {
      const f = toFault(e);
      if (!over(f)) setOffline(f.code === 'OFFLINE' || f.code === 'TOO-SLOW');
    }
  }, []);
  useEffect(() => void read(), [read]);
  useEffect(() => {
    // Signs of life, and the count of alerts. Nothing else is asked.
    const timer = setInterval(() => !busy && void read(), offline ? 4000 : 60_000);
    return () => clearInterval(timer);
  }, [read, offline, busy]);

  const unlock = async (make: () => Promise<Record<string, unknown>>) => {
    setBusy(true);
    setFault(null);
    setStopped(false);
    try {
      await wish('iam.unlock', await make(), { interactive: false });
      return await unlocked();
    } catch (e) {
      if (e instanceof DOMException) setStopped(true);
      else {
        const f = toFault(e);
        if (over(f)) return;
        setFault(f);
      }
    }
    setCode('');
    setPassword('');
    // A challenge can be used once only.
    await read();
    setBusy(false);
  };
  const leave = async () => {
    try {
      await wish('iam.signOut', {}, { interactive: false });
    } catch (e) {
      const f = toFault(e);
      if (f.code !== 'SIGNED-OUT') return setFault(f);
    }
    location.reload();
  };

  const keys = !!lock?.methods.includes('passkey') && !!lock.passkey && passkeysHere();
  const app = !!lock?.methods.includes('code');
  const word = !!lock?.methods.includes('password');
  const shown = lock && lock.shows !== 'nothing';
  return (
    <Frame title={t('lock.title')} tab={t('lock.tab')} hello={hello} bare={lock?.shows === 'nothing'}>
      {shown && <Clock />}
      {lock?.alerts !== undefined && <p className="text-soft">{t('lock.alerts', { count: lock.alerts })}</p>}
      {lock?.why === 'checks' ? <Notice tone="warning">{t('lock.checks')}</Notice> : shown && lock.name && <p className="text-soft">{t('lock.person', { name: lock.name })} {t('lock.here')}</p>}
      {offline && <Notice tone="warning">{t('lock.offline')}</Notice>}
      {!lock && !offline && late && <p role="status" className="text-soft"><LockKeyhole size={18} aria-hidden /></p>}
      {lock && !offline && (
        <>
          {keys && <Button variant="primary" icon={KeyRound} busy={busy} autoFocus onClick={() => void unlock(async () => ({ passkey: await askPasskey(lock.passkey!) }))}>{t('lock.passkey')}</Button>}
          {app && (
            <Form submit={t('lock.unlock')} busy={busy} onSubmit={() => unlock(() => Promise.resolve({ code: code.replace(/\s/g, '') }))}>
              <Field label={t('lock.code')} hint={t('lock.codeHint')} required><TextInput value={code} onChange={setCode} mono inputMode="numeric" autoComplete="one-time-code" autoFocus={!keys} maxLength={10} /></Field>
            </Form>
          )}
          {word && (
            <Form submit={t('lock.unlock')} busy={busy} onSubmit={() => unlock(() => Promise.resolve({ password: password.normalize('NFC') }))}>
              <Field label={t('lock.password')} required><PasswordInput value={password} onChange={setPassword} autoFocus={!keys && !app} maxLength={256} /></Field>
            </Form>
          )}
          {!keys && !app && !word && <Notice tone="warning" title={t('lock.none')}>{t('lock.noneBody')}</Notice>}
          {stopped && <Notice tone="warning">{t('lock.failed')}</Notice>}
          <Refusal fault={fault} />
          {lock.left < 3 && <p role="status" className="text-small text-soft">{t('lock.left', { left: lock.left })}</p>}
          <LinkButton className="self-start" onClick={() => void leave()}>{t('lock.other')}</LinkButton>
          <p className="text-small text-soft">{t('lock.otherAsk')}</p>
        </>
      )}
    </Frame>
  );
}

function Clock() {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const timer = setInterval(() => setNow(new Date()), 1000);
    return () => clearInterval(timer);
  }, []);
  return <p className="text-[2.5rem] leading-none font-semibold tabular-nums"><time dateTime={now.toISOString()}>{format.time(now.getTime())}</time></p>;
}
