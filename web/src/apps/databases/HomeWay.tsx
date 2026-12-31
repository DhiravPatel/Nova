import { CheckCircle2, UserPlus } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useAction, useWish } from '@/sdk';
import { Button, Choice, CodeBlock, Field, Form, KeyValue, Notice, NumberInput, Page, Section, Select, View } from '@/ui';
import { Secret } from './Accounts.tsx';
import type { Connection, Home } from './types.ts';
import { has } from './work.tsx';

/** From the own computer: a closed port, an encrypted way, an account of one's own. */
export function HomeWay({ c }: { c: Connection }) {
  const state = useWish<Home>('databases.home', { connection: c.id }, { on: ['database.*', 'firewall.*', 'container.*'], keep: true });
  return <Page padded><div className="max-w-3xl"><View state={state} skeleton="text">{(h) => <Ways h={h} c={c} />}</View></div></Page>;
}

function Ways({ h, c }: { h: Home; c: Connection }) {
  const t = useT('dbs');
  const [anyway, setAnyway] = useState(false);
  const [rights, setRights] = useState<'read' | 'write'>('read');
  const [days, setDays] = useState<number | null>(null);
  const [pick, setPick] = useState('');
  const [secret, setSecret] = useState<{ name: string; password: string }>();
  const [arrived, setArrived] = useState<boolean>();
  const make = useAction<Record<string, unknown>, { user: string; password: string }>('databases.home.make', { faults: 'inline', invalidate: 'databases.home', onDone: (r) => setSecret({ name: r.user, password: r.password }), ask: () => ({ title: t('way.ask', { name: c.name }), body: t('way.askBody'), verb: t('way.make'), keep: t('way.keep') }) });
  const end = useAction<{ connection: string }>('databases.home.end', { invalidate: 'databases.home', done: () => t('way.ended'), ask: () => ({ title: t('way.askEnd'), body: t('way.askEndBody'), verb: t('way.end'), keep: t('account.keep') }) });
  const test = useAction<{ connection: string }, { arrived: boolean }>('databases.home.test', { onDone: (r) => setArrived(r.arrived) });
  if (h.open && !anyway) {
    return (
      <Notice tone="danger" title={t('way.open')}>
        <p>{t('way.openBody', { port: String(h.port) })}</p><p>{t(c.installed ? 'internet.howContainer' : 'way.openHow')}</p>
        <div className="mt-3 flex flex-wrap gap-2">
          {has('firewall') && <Button variant="primary" onClick={() => openApp('firewall')}>{t('way.firewall')}</Button>}
          {has('containers') && <Button onClick={() => openApp('containers')}>{t('way.containers')}</Button>}
          <Button variant="quiet" onClick={() => setAnyway(true)}>{t('way.anyway')}</Button>
        </div>
      </Notice>
    );
  }
  const client = h.clients.includes(pick) ? pick : (h.clients[0] ?? 'command');
  const own = client !== 'command';
  // The command ends at this port of the own computer.
  const local = /-L\s*(?:[\d.]+:)?(\d+):/.exec(h.tunnel)?.[1] ?? String(h.port);
  const base = [{ label: t('connect.database'), value: c.database, copy: c.database }, { label: t('connect.user'), value: h.account ?? t('way.yourAccount'), copy: h.account ?? undefined }];
  const fields = own ? [
    { label: t('way.sshHost'), value: h.ssh.host, copy: h.ssh.host }, { label: t('way.sshPort'), value: String(h.ssh.port), copy: String(h.ssh.port) }, { label: t('way.sshUser'), value: h.ssh.account, copy: h.ssh.account },
    { label: t('connect.host'), value: h.address, copy: h.address }, { label: t('connect.port'), value: String(h.port), copy: String(h.port) }, ...base,
  ] : [{ label: t('connect.host'), value: '127.0.0.1', copy: '127.0.0.1' }, { label: t('connect.port'), value: local, copy: local }, ...base];
  return (
    <>
      <p className="mb-6 max-w-prose">{t('way.body')}</p>
      <Section title={t('way.step1')} description={t('way.step1Body')}>
        {h.account ? <div className="flex flex-wrap items-center gap-3"><p>{h.until ? t('way.accountUntil', { name: h.account, date: format.date(h.until) }) : t('way.account', { name: h.account })}</p><Button small busy={end.busy} onClick={() => end.run({ connection: c.id })}>{t('way.end')}</Button></div>
          : h.open ? <Notice tone="warning">{t('way.closeFirst')}</Notice> : !h.can ? <Notice title={t('way.cannot')}>{t('way.cannotBody')}</Notice> : (
            <div className="max-w-md"><Form submit={t('way.make')} busy={make.busy} fault={make.fault} onSubmit={() => make.run({ connection: c.id, rights, ...(days && { days }) })}>
              <Field label={t('account.rights')} required><Choice label={t('account.rights')} value={rights} onChange={setRights} options={(can('databases.write') && c.level !== 'read' ? ['read', 'write'] as const : ['read'] as const).map((value) => ({ value, label: t(`rights.${value}`), hint: t(`rights.${value}Hint`) }))} /></Field>
              <Field label={t('way.days')} hint={t('way.daysHint')}><NumberInput value={days} onChange={setDays} min={1} max={365} unit={t('way.dayUnit')} /></Field>
              <p className="flex items-center gap-2 text-small text-soft"><UserPlus size={14} aria-hidden />{t('way.endsWithYou')}</p>
            </Form></div>
          )}
      </Section>
      <Section title={t('way.step2')} description={t('way.step2Body')}><CodeBlock label={t('way.command')} text={h.tunnel} wrap /><p className="mt-2 text-small text-soft">{t('way.commandHint', { port: local })}</p></Section>
      <Section title={t('way.step3')} description={t('way.step3Body')}>
        <div className="flex max-w-xl flex-col gap-3">
          {h.clients.length > 1 && <Field label={t('way.client')}><Select label={t('way.client')} value={client} onChange={setPick} options={h.clients.map((x) => ({ value: x, label: t.has(`client.${x}`) ? t(`client.${x}`) : x }))} /></Field>}
          <p className="text-soft">{t(own ? 'way.own' : 'way.useCommand')}</p>
          <KeyValue items={fields} />
          <p className="text-small text-soft">{t('way.password')}</p>
        </div>
      </Section>
      <Section title={t('way.step4')}>
        <div className="flex flex-col items-start gap-3">
          <Button icon={CheckCircle2} busy={test.busy} disabledReason={h.account ? undefined : t('way.accountFirst')} onClick={() => { setArrived(undefined); void test.run({ connection: c.id }); }}>{t('way.test')}</Button>
          {arrived !== undefined && <Notice tone={arrived ? 'success' : 'warning'} title={t(arrived ? 'way.arrived' : 'way.notYet')}>{!arrived && t('way.notYetBody')}</Notice>}
        </div>
      </Section>
      {secret && <Secret {...secret} onClose={() => setSecret(undefined)} />}
    </>
  );
}
