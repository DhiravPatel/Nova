import { useEffect, useState } from 'react';
import { toFault, type Fault } from '@/sdk/fault.ts';
import { format } from '@/sdk/format.ts';
import { live, type Hello } from '@/sdk/live.ts';
import { me } from '@/sdk/me.ts';
import { completeSignIn, session } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { Button, Code, Disclosure, FaultNotice, KeyValue, Notice, RecoveryCodes, scopeLabel, type AccessScope } from '@/ui';
import { ask, Enroll, type EnrollActions, type Finish } from './claim.tsx';
import { Frame, UseLocal } from './frame.tsx';
import { Unsafe } from './index.tsx';
import { invitation } from './link.ts';
import { useGate } from './texts.ts';

interface Offer {
  by: string; serverName: string; name: string; login: string; role: string; scope: AccessScope; projectName?: string;
  permissions: { name: string; allows: string }[]; accessUntil?: string; until: string;
  account: { how: 'new' | 'existing' | 'none'; name?: string }; passkeys: boolean; shortest: number;
}
const actions: EnrollActions = { passkey: 'prm.invite.passkey', app: 'prm.invite.app', finish: 'prm.invite.accept' };
const isVoid = (f: Fault | null) => f?.code === 'PRM-01-E1' || f?.code === 'PRM-INVITE-VOID';
const FEW = 6;
const leave = () => invitation.set('');

/** The page behind an invitation link: who invites whom to what, then the first way to sign in (PRM-01). */
export default function Invitation({ hello, token }: { hello: Hello; token: string }) {
  const t = useGate();
  const inside = useStore(session, (s) => s.state === 'in' || s.state === 'expired');
  const other = useStore(me, (m) => m?.person.name ?? '');
  const [offer, setOffer] = useState<Offer>();
  const [fault, setFault] = useState<Fault | null>(null);
  const [page, setPage] = useState<'offer' | 'person' | 'decline' | 'declined'>('offer');
  const [done, setDone] = useState<Finish>();
  const [busy, setBusy] = useState(false);

  // The desktop behind this page has a title of its own.
  useEffect(() => {
    const title = document.title;
    return () => { document.title = title; };
  }, []);
  const safe = hello.safe !== false;
  const read = () => {
    setFault(null);
    ask<Offer>('prm.invite.open', { token }).then(setOffer, (e: unknown) => setFault(toFault(e)));
  };
  // eslint-disable-next-line react-hooks/exhaustive-deps -- once for each link; the address of a page is secret or not for its whole life
  useEffect(() => { if (safe) read(); }, []);

  const run = async (fn: () => Promise<unknown>) => {
    if (busy) return;
    setBusy(true);
    setFault(null);
    try {
      await fn();
    } catch (e) {
      if (e instanceof DOMException) setFault({ code: 'IAM-NO-PASSKEY-CREATED', message: t('claim.keyFailed'), next: t('claim.keyFailedBody') });
      else {
        const f = toFault(e);
        // The answer was lost. If the person was created, the browser already has its session.
        if ((f.code === 'OFFLINE' || f.code === 'OUTCOME-UNKNOWN') && !inside && (await live.greet().catch(() => null))?.signedIn) await enter();
        else setFault(f);
      }
    } finally {
      setBusy(false);
    }
  };
  const enter = async () => {
    await completeSignIn();
    leave();
  };
  const signOut = () => run(async () => {
    await ask('iam.signOut');
    live.stop();
    session.set({ state: 'out', hello: await live.greet() });
  });

  if (!safe) return <Unsafe hello={hello} />;
  if (done) {
    return (
      <Frame title={t('claim.codes')} hello={hello} wide>
        <RecoveryCodes codes={done.recoveryCodes} server={hello.serverName} password={done.password} check={(typed) => ask('iam.recovery.saved', { code: typed })} onLater={enter} onSaved={enter} />
      </Frame>
    );
  }
  if (page === 'declined') {
    return <Frame title={t('invite.declined')} hello={hello}><p role="status">{t('invite.declinedBody')}</p>{inside && <Button className="self-start" onClick={leave}>{t('invite.toNova')}</Button>}</Frame>;
  }
  if (isVoid(fault)) {
    return (
      <Frame title={t('invite.void')} hello={hello}>
        <Notice tone="warning" title={fault!.message}>{fault!.next || t('invite.voidBody')}</Notice>
        <Button className="self-start" onClick={leave}>{t(inside ? 'invite.toNova' : 'toSignIn')}</Button>
      </Frame>
    );
  }
  if (!offer) {
    return (
      <Frame title={t(fault ? 'invite.broken' : 'invite.opening')} hello={hello}>
        {fault ? <><FaultNotice fault={fault} retry={read} /><Button variant="quiet" className="self-start" onClick={leave}>{t(inside ? 'invite.toNova' : 'toSignIn')}</Button></> : <p role="status" className="text-soft">{t('invite.opening')}</p>}
      </Frame>
    );
  }
  if (page === 'person' && !inside) {
    return <Enroll hello={hello} title={t('invite.about')} proof={{ token }} actions={actions} busy={busy} fault={fault} run={run}
      begun={{ name: offer.name, login: offer.login, passkeys: offer.passkeys, shortest: offer.shortest, keepsPerson: false }}
      onBack={() => { setFault(null); setPage('offer'); }} onDone={setDone} />;
  }
  if (page === 'decline') {
    return (
      <Frame title={t('invite.decline')} hello={hello}>
        <p>{t('invite.declineBody', { by: offer.by })}</p>
        {fault && <FaultNotice fault={fault} />}
        <div className="flex flex-wrap gap-2">
          <Button autoFocus onClick={() => { setFault(null); setPage('offer'); }}>{t('invite.declineKeep')}</Button>
          <Button variant="danger" busy={busy} onClick={() => run(async () => { await ask('prm.invite.decline', { token }); setPage('declined'); })}>{t('invite.declineDo')}</Button>
        </div>
      </Frame>
    );
  }
  const a = offer.account;
  const first = offer.permissions.slice(0, FEW);
  const rest = offer.permissions.slice(FEW);
  const rights = (l: Offer['permissions']) => <ul className="list-disc pl-5">{l.map((p) => <li key={p.name}>{p.allows}</li>)}</ul>;
  return (
    <Frame title={t('invite.title', { server: offer.serverName })} hello={hello} wide>
      <p>{t('invite.by', { by: offer.by, name: offer.name, server: offer.serverName })}</p>
      <KeyValue items={[
        { label: t('invite.role'), value: offer.role },
        { label: t('invite.scope'), value: scopeLabel({ ...offer.scope, name: offer.scope.name || offer.projectName }) },
        ...(offer.accessUntil ? [{ label: t('invite.until'), value: format.dateTime(offer.accessUntil) }] : []),
        { label: t('invite.account'), value: a.how === 'existing' ? t('invite.accounts.existing', { name: a.name ?? '' }) : a.how === 'new' && a.name ? <>{t('invite.accounts.new')} <Code>{a.name}</Code></> : t(`invite.accounts.${a.how}`) },
        { label: t('invite.valid'), value: format.dateTime(offer.until) },
      ]} />
      {offer.permissions.length > 0 && (
        <div>
          <h2 className="font-semibold">{t('invite.may')}</h2>
          {rights(first)}
          {rest.length > 0 && <Disclosure title={t('invite.more', { count: offer.permissions.length })}>{rights(rest)}</Disclosure>}
        </div>
      )}
      {inside ? <Notice tone="warning" title={t('invite.other', { name: other })}>{t('invite.otherBody', { name: other })}</Notice> : <UseLocal hash={`#/invite/${encodeURIComponent(token)}`} />}
      {fault && <FaultNotice fault={fault} />}
      <div className="flex flex-wrap gap-2">
        {inside
          ? <><Button variant="primary" busy={busy} onClick={() => void signOut()}>{t('invite.signOut')}</Button><Button onClick={leave}>{t('invite.stay')}</Button></>
          : <Button variant="primary" onClick={() => setPage('person')}>{t('invite.accept')}</Button>}
        <Button variant="quiet" onClick={() => { setFault(null); setPage('decline'); }}>{t('invite.notMe')}</Button>
      </div>
    </Frame>
  );
}
