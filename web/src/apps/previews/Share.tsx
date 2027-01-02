import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useCan, useWindow, useWish } from '@/sdk';
import { Button, Choice, CodeBlock, Dialog, DialogView, Field, Form, Notice, PasswordInput, Select, Time } from '@/ui';
import type { ShareLook, SharedOut } from './types.ts';

/** The spans that are offered; the longest one is a setting of the server. */
const spans = [15, 60, 240, 480, 1440, 4320, 10080];
export function useSpans() {
  const t = useT('prv');
  return (longest: number) => [...new Set([...spans.filter((m) => m < longest), longest])].map((m) => ({
    value: String(m), label: m % 1440 === 0 ? t('share.days', { count: m / 1440 }) : m % 60 === 0 ? t('share.hours', { count: m / 60 }) : t('share.minutes', { count: m }),
  }));
}

/** Where a member finds the preview: in their own NOVA, after the usual sign-in. */
export const memberLink = (id: string) => `${location.origin}${location.pathname}#/previews?${new URLSearchParams({ tab: 'shared', share: id })}`;

interface Input { port: number; audience: 'members' | 'link'; minutes: number; may: 'use' | 'look'; password?: string; path?: string; name?: string }

/** Shows a preview to others for a limited time (PRV-03). */
export function Share({ port, path, name, onClose }: { port: number; path?: string; name?: string; onClose: () => void }) {
  const t = useT('prv');
  const look = useWish<ShareLook>('previews.share.look', { port });
  const [done, setDone] = useState<SharedOut>();
  const p = String(port);
  return (
    <Dialog open onClose={onClose} sticky title={done ? t('share.ready', { port: p }) : t('share.title', { port: p })}>
      {done ? <Ready out={done} onClose={onClose} /> : <DialogView state={look} skeleton="text">{(l) => <Ask port={port} path={path} name={name} look={l} onDone={setDone} onClose={onClose} />}</DialogView>}
    </Dialog>
  );
}

function Ask({ port, path, name, look, onDone, onClose }: { port: number; path?: string; name?: string; look: ShareLook; onDone: (o: SharedOut) => void; onClose: () => void }) {
  const t = useT('prv');
  const { setParams } = useWindow();
  const owner = useCan('server.connection');
  const offer = useSpans()(look.longest);
  const [audience, setAudience] = useState<Input['audience']>('members');
  const [minutes, setMinutes] = useState(String(look.usual));
  const [may, setMay] = useState<Input['may']>('use');
  const [password, setPassword] = useState('');
  const share = useAction<Input, SharedOut>('previews.share', {
    faults: 'inline', invalidate: 'previews.shares', onDone,
    ask: (i) => ({ title: t(i.audience === 'link' ? 'share.askLink' : 'share.askMembers', { port: String(port) }), body: t('share.askBody'), verb: t('share.go'), keep: t('share.keep') }),
  });
  if (!look.name.ready) {
    return (
      <div className="flex flex-col items-start gap-3">
        <Notice tone="warning" title={t(look.name.name ? 'share.nameNotReady' : 'share.nameMissing')}><p>{t('share.nameWhy')} {t('share.instead')}</p></Notice>
        {owner ? <Button variant="primary" onClick={() => { onClose(); setParams({ tab: 'separation' }); }}>{t('share.toName')}</Button> : <p className="text-soft">{t('share.nameAsk')}</p>}
      </div>
    );
  }
  const reason = look.silent ? t('share.silent') : look.left < 1 ? t('share.full') : undefined;
  const peek = look.peek;
  return (
    <Form submit={t('share.go')} busy={share.busy} fault={share.fault} disabledReason={reason} onCancel={onClose}
      onSubmit={() => share.run({ port, audience, minutes: Number(minutes), may, path, name, password: audience === 'link' && password ? password : undefined })}>
      {reason && <Notice tone="warning" title={reason} />}
      {peek.debug && <Notice tone="warning" title={t('share.debug')}>{t('share.debugWhat')}</Notice>}
      {peek.database && <Notice tone="warning" title={t('share.data')}>{t('share.dataWhat')}</Notice>}
      {!look.silent && (peek.page && peek.signIn ? <Notice title={t('share.signIn')} /> : <Notice tone="warning" title={t(peek.page ? 'share.noSignIn' : 'share.unknown')}>{t('share.noSignInWhat')}</Notice>)}
      <Field label={t('share.audience')}>
        <Choice label={t('share.audience')} value={audience} onChange={setAudience} options={[{ value: 'members', label: t('share.members'), hint: t('share.membersHint') }, { value: 'link', label: t('share.link'), hint: t('share.linkHint', { count: look.visitors }) }]} />
      </Field>
      {audience === 'link' && (
        <Field label={t('share.password')} hint={t('share.passwordHint')} check={() => (password && [...password].length < 8 ? t('share.passwordShort') : null)}><PasswordInput value={password} onChange={setPassword} autoComplete="new-password" /></Field>
      )}
      <Field label={t('share.ends')} hint={t('share.endsHint')}><Select value={minutes} onChange={setMinutes} options={offer} /></Field>
      <Field label={t('share.may')}>
        <Choice label={t('share.may')} value={may} onChange={setMay} options={[{ value: 'use', label: t('share.use') }, { value: 'look', label: t('share.look'), hint: t('share.lookHint') }]} />
      </Field>
    </Form>
  );
}

function Ready({ out, onClose }: { out: SharedOut; onClose: () => void }) {
  const t = useT('prv');
  const { setParams } = useWindow();
  const link = out.share.audience === 'link';
  return (
    <div className="flex flex-col gap-3">
      <p>{t(link ? 'share.once' : 'share.forMembers')}</p>
      <CodeBlock label={t('share.address')} wrap text={out.link || memberLink(out.share.id)} />
      <p className="text-soft">{t('share.until')} <Time at={out.share.until} as="dateTime" /></p>
      <div className="flex flex-wrap justify-end gap-2">
        <Button onClick={() => { onClose(); setParams({ tab: 'shared' }); }}>{t('share.toList')}</Button>
        <Button variant="primary" onClick={onClose}>{t('share.close')}</Button>
      </div>
    </div>
  );
}
