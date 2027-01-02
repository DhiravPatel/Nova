import { ExternalLink, KeyRound, Plus } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { can, useAction, useWish } from '@/sdk';
import { AddressField } from '@/shared/git';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Choice, CodeBlock, CopyButton, Dialog, Disclosure, Field, Form, KeyValue, Notice, PasswordInput, Select, TextArea, TextInput, Time, View } from '@/ui';
import type { AccessKind, Host, Where } from './types.ts';

const kinds: AccessKind[] = ['deploy-key', 'personal-key', 'token', 'app'];
const services = ['', 'github', 'gitlab', 'gitea', 'bitbucket'] as const;

/** The address may come from a foreign program: only a page of the web opens, and without a way back to this window. */
function Outside({ to, children }: { to: string | undefined; children: string }) {
  if (!to || !/^https:\/\//.test(to)) return null;
  return <a href={to} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 text-accent underline">{children}<ExternalLink size={14} aria-hidden /></a>;
}

/** Connections with code hosts: who may fetch and send, and how to end that. */
export function HostsDialog({ where, onClose }: { where?: Where; onClose: () => void }) {
  const t = useT('git');
  const list = useWish<Host[]>('git.hosts', {}, { on: 'git.*' });
  const [adding, setAdding] = useState(false);
  const [shown, setShown] = useState<string>();
  const may = can('git.connect');
  const open = list.data?.find((h) => h.id === shown);
  if (adding) return <Begin where={where} onClose={() => setAdding(false)} onDone={(h) => { setAdding(false); setShown(h.id); list.retry(); }} />;
  return (
    <Dialog open size="large" onClose={onClose} title={t('hosts.title')} description={t('hosts.body')}>
      {open && open.state !== 'removed' ? <One host={open} back={() => setShown(undefined)} again={list.retry} /> : (
        <div className="flex flex-col gap-3">
          {may && <div><Button icon={Plus} variant="primary" onClick={() => setAdding(true)}>{t('hosts.add')}</Button></div>}
          <View state={list} isEmpty={(l) => l.length === 0} empty={{ icon: KeyRound, title: t('hosts.empty'), body: t('hosts.emptyBody') }}>
            {(l) => <ul className="divide-y divide-line">{l.map((h) => (
              <li key={h.id} className="flex flex-wrap items-center gap-2 py-2">
                <span className="min-w-0 flex-1"><span className="block font-semibold [overflow-wrap:anywhere]">{display(h.name) || h.host}</span><span className="block text-small text-soft">{t(`hosts.kind.${h.kind}`)} · {h.kind === 'deploy-key' ? display(h.repository) : h.host}{h.projectName ? ` · ${display(h.projectName)}` : ''}</span></span>
                <Badge tone={h.state === 'ready' ? 'success' : 'warning'}>{t(`hosts.state.${h.state}`)}</Badge>{h.write && <Badge>{t('hosts.writes')}</Badge>}
                {h.ends && <span className="text-small text-soft">{t('hosts.ends')} <Time at={h.ends} as="date" /></span>}
                {h.state === 'removed' ? <Gone host={h} /> : <Button small onClick={() => setShown(h.id)}>{t('hosts.show')}</Button>}
              </li>))}</ul>}
          </View>
        </div>
      )}
    </Dialog>
  );
}

function Gone({ host }: { host: Host }) {
  const t = useT('git');
  const done = useAction<{ id: string }>('git.hosts.done', { invalidate: 'git.hosts' });
  return <span className="flex w-full flex-wrap items-center gap-2"><span>{t('hosts.takeAway', { host: host.host })}</span><Outside to={host.page}>{t('hosts.openPage')}</Outside><Button small onClick={() => done.run({ id: host.id })}>{t('hosts.isGone')}</Button></span>;
}

function One({ host: h, back, again }: { host: Host; back: () => void; again: () => void }) {
  const t = useT('git');
  const test = useAction<{ id: string }, Host>('git.hosts.test', { faults: 'inline', invalidate: 'git.hosts', done: (o) => (o.state === 'ready' ? t('hosts.works', { count: o.branches }) : null), onDone: again });
  const cancel = useAction<{ id: string }>('git.hosts.cancel', { invalidate: 'git.hosts', onDone: back });
  const remove = useAction<{ id: string }, Host>('git.hosts.remove', { invalidate: 'git.hosts', done: (o) => t('hosts.removed', { host: o.host }), onDone: back });
  const waits = h.kind === 'app' && h.state === 'pending' && !!h.code;
  const { run } = test;
  // The host says how often it may be asked.
  useEffect(() => {
    if (!waits) return;
    const x = setInterval(() => void run({ id: h.id }), Math.max(5, h.everySeconds ?? 5) * 1000);
    return () => clearInterval(x);
  }, [waits, h.id, h.everySeconds, run]);
  const f = test.fault;
  const page = f?.data?.['page'];
  return (
    <div className="flex flex-col gap-4">
      <KeyValue items={[{ label: t('hosts.host'), value: h.host }, { label: t('hosts.how'), value: t(`hosts.kind.${h.kind}`) }, { label: t('hosts.may'), value: t(h.write ? 'hosts.mayWrite' : 'hosts.mayRead') },
        ...(h.fingerprint ? [{ label: t('hosts.print'), value: <span className="font-mono text-small">{h.fingerprint}</span>, copy: h.fingerprint }] : []), ...(h.testedAt ? [{ label: t('hosts.tested'), value: <Time at={h.testedAt} /> }] : [])]} />
      {h.public && <div><p className="mb-1">{t('hosts.paste', { host: h.host })}</p><CodeBlock wrap label={t('hosts.public')} text={h.public} /><p className="mt-1"><Outside to={h.page}>{t('hosts.openPage')}</Outside></p>{h.write && <p className="text-small text-soft">{t('hosts.writeNote')}</p>}</div>}
      {waits && <div className="flex flex-col gap-2"><p>{t('hosts.code')}</p><p className="flex items-center gap-2"><strong className="font-mono text-title">{h.code}</strong><CopyButton text={h.code!} /></p><Outside to={h.page}>{t('hosts.openPage')}</Outside><p role="status" className="text-soft">{t('hosts.waits')}</p></div>}
      {f && !(waits && f.code === 'GIT-02-E2') && <Notice tone="danger" title={f.message} onClose={test.clear}><p>{f.next}</p>{typeof page === 'string' && <Outside to={page}>{t('hosts.openPage')}</Outside>}</Notice>}
      <div className="flex flex-wrap justify-end gap-2"><Button variant="quiet" onClick={back}>{t('file.back')}</Button>
        {h.state === 'pending' ? <Button onClick={() => cancel.run({ id: h.id })}>{t('hosts.cancel')}</Button> : <Button variant="danger" onClick={() => remove.run({ id: h.id })}>{t('hosts.remove')}</Button>}
        {can('git.connect') && <Button variant="primary" busy={test.busy} onClick={() => test.run({ id: h.id })}>{t('hosts.test')}</Button>}</div>
    </div>
  );
}

function Begin({ where, onClose, onDone }: { where?: Where; onClose: () => void; onDone: (h: Host) => void }) {
  const t = useT('git');
  const [kind, setKind] = useState<AccessKind>(where?.project ? 'deploy-key' : 'personal-key');
  const [address, setAddress] = useState('');
  const [write, setWrite] = useState(false);
  const [user, setUser] = useState('');
  const [secret, setSecret] = useState('');
  const [ends, setEnds] = useState('');
  const [service, setService] = useState<string>('');
  const [ca, setCA] = useState('');
  const [client, setClient] = useState('');
  const go = useAction<Record<string, unknown>, Host>('git.hosts.begin', { faults: 'inline', invalidate: 'git.hosts', onDone });
  const wrong = (n: string) => (go.fault?.data?.['field'] === n ? go.fault.message : undefined);
  const trim = (o: Record<string, string>) => Object.fromEntries(Object.entries(o).filter(([, v]) => v.trim()).map(([k, v]) => [k, v.trim()]));
  return (
    <Dialog open sticky size="large" onClose={onClose} title={t('hosts.add')}>
      <Form submit={t('hosts.next')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ ...where, kind, address: address.trim(), write, ...trim({ service, ca, ...(kind === 'token' && { user, secret, ends }), ...(kind === 'app' && { client }) }) })}>
        <Choice label={t('hosts.how')} value={kind} onChange={setKind} options={kinds.filter((k) => k !== 'deploy-key' || where?.project).map((k) => ({ value: k, label: t(`hosts.kind.${k}`), hint: t(`hosts.hint.${k}`) }))} />
        <AddressField value={address} onChange={setAddress} error={wrong('address')} />
        <Checkbox checked={write} onChange={setWrite} label={t('hosts.write')} hint={t('hosts.writeHint')} />
        {kind === 'token' && <>
          <Field label={t('access.user')} error={wrong('user')}><TextInput mono value={user} onChange={setUser} autoComplete="off" /></Field>
          <Field label={t('hosts.token')} hint={t('hosts.tokenHint')} required error={wrong('secret')}><PasswordInput value={secret} onChange={setSecret} autoComplete="off" /></Field>
          <Field label={t('hosts.endsAt')} hint={t('hosts.endsHint')} error={wrong('ends')}><TextInput type="date" value={ends} onChange={setEnds} /></Field>
        </>}
        {kind === 'app' && <Field label={t('hosts.client')} hint={t('hosts.clientHint')} required error={wrong('client')}><TextInput mono value={client} onChange={setClient} /></Field>}
        <Disclosure title={t('hosts.own')}>
          <div className="flex flex-col gap-3">
            <Field label={t('hosts.service')}><Select value={service} onChange={setService} options={services.map((s) => ({ value: s, label: s ? t(`hosts.services.${s}`) : t('hosts.detect') }))} /></Field>
            <Field label={t('hosts.ca')} hint={t('hosts.caHint')} error={wrong('ca')}><TextArea mono rows={4} value={ca} onChange={setCA} /></Field>
          </div>
        </Disclosure>
      </Form>
    </Dialog>
  );
}
