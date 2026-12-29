import { Ellipsis, History, KeyRound, Pencil, Plus, Send, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWindow, useWish } from '@/sdk';
import { Button, Card, Dialog, FaultNotice, Field, Form, List, Menu, IconButton, NumberInput, Page, PasswordInput, Select, State, Switch, TextInput, Time, Toolbar, View } from '@/ui';
import { kinds, type Channel, type Config, type Delivery, type Kind, type Severity } from './types.ts';

const states = { new: 'neutral', asked: 'info', works: 'success', fails: 'danger' } as const;

export function Channels() {
  const t = useT('alr');
  const { params, setParams } = useWindow();
  const list = useWish<Channel[]>('alerts.channels', {}, { on: ['alert.*'], everyMs: 30_000, keep: true });
  const [asking, setAsking] = useState<Channel | null>(null);
  const [log, setLog] = useState<Channel | null>(null);
  const reload = 'alerts.channels alerts.overview'.split(' ');
  const test = useAction<{ id: string; name: string }, Channel>('alerts.channel.test', { invalidate: reload, done: () => t('confirm.sent'), onDone: (c) => setAsking(c) });
  const remove = useAction<{ id: string; name: string }>('alerts.channel.remove', { invalidate: reload, done: (_, c) => t('channels.removed', { name: c.name }), undo: (_, c) => ({ action: 'alerts.channel.restore', input: c }) });
  const edited = list.data?.find((c) => c.id === params.channel);
  // Failures change the state of a channel as well.
  const send = async (c: Channel) => {
    await test.run(ref(c));
    list.retry();
  };
  const close = () => setParams({ add: undefined, channel: undefined });
  const ref = (c: Channel) => ({ id: c.id, name: c.name });
  return (
    <Page padded toolbar={list.data?.length ? <Toolbar label={t('tab.channels')}><Toolbar.Space /><Button icon={Plus} variant="primary" onClick={() => setParams({ add: true })}>{t('channels.add')}</Button></Toolbar> : undefined}>
      <View state={list} skeleton="cards" isEmpty={(l) => l.length === 0} empty={{ title: t('channels.empty.title'), body: t('channels.empty.body'), action: { label: t('channels.add'), run: () => setParams({ add: true }) } }}>
        {(l) => (
          <div className="grid grid-cols-1 gap-3 @2xl:grid-cols-2">
            {l.map((c) => (
              <Card key={c.id} title={c.name} actions={
                <Menu label={t('channels.removeActions', { name: c.name })} trigger={<IconButton icon={Ellipsis} label={t('channels.removeActions', { name: c.name })} />} items={[
                  { label: t('channels.edit'), icon: Pencil, run: () => setParams({ channel: c.id }) }, { label: t('channels.deliveries'), icon: History, run: () => setLog(c) }, 'divider',
                  { label: t('channels.remove'), icon: Trash2, danger: true, run: () => remove.run(ref(c)) },
                ]} />}>
                <div className="flex flex-wrap items-center gap-x-3"><State tone={states[c.state]}>{t(`channels.state.${c.state}`)}</State><span className="text-soft">{t(`kind.${c.kind}`)}</span></div>
                <p className="text-soft [overflow-wrap:anywhere]">{c.config.to?.join(', ') ?? c.config.target ?? c.hint}</p>
                {c.reason && c.state === 'fails' && <p className="text-danger">{c.reason}</p>}
                <p className="text-small text-soft">{t(`channels.from.${c.severity}`)}. {c.goodAt ? t('channels.last', { time: format.ago(c.goodAt) }) : t('channels.never')}</p>
                <div className="flex flex-wrap gap-2">
                  {c.state === 'asked' && <Button small icon={KeyRound} variant="primary" onClick={() => setAsking(c)}>{t('channels.enter')}</Button>}
                  <Button small icon={Send} busy={test.busy} onClick={() => send(c)}>{t('channels.test')}</Button>
                </div>
              </Card>
            ))}
          </div>
        )}
      </View>
      {(params.add === true || edited) && <Edit key={edited?.id ?? ''} old={edited} onClose={close} onSaved={(c) => { close(); if (c.state !== 'works') void send(c); }} />}
      {asking && <Confirm c={asking} onClose={() => setAsking(null)} again={() => send(asking)} busy={test.busy} />}
      {log && <Deliveries c={log} onClose={() => setLog(null)} />}
    </Page>
  );
}

interface Secret { url?: string; key?: string; password?: string }

/** Which secret belongs to which kind, and what the field is called. */
const secretOf: Record<Kind, { field: keyof Secret; label: string; hint: string; optional?: boolean }> = {
  email: { field: 'password', label: 'form.password', hint: 'form.passwordHint', optional: true }, slack: { field: 'url', label: 'form.url', hint: 'form.slackHint' }, discord: { field: 'url', label: 'form.url', hint: 'form.discordHint' },
  teams: { field: 'url', label: 'form.url', hint: 'form.teamsHint' }, telegram: { field: 'key', label: 'form.bot', hint: 'form.botHint' }, ntfy: { field: 'key', label: 'form.token', hint: 'form.tokenHint', optional: true },
  pagerduty: { field: 'key', label: 'form.integration', hint: 'form.integrationHint' }, webhook: { field: 'url', label: 'form.webhookUrl', hint: 'form.webhookHint' },
};

function Edit({ old, onClose, onSaved }: { old?: Channel; onClose: () => void; onSaved: (c: Channel) => void }) {
  const t = useT('alr');
  const [kind, setKind] = useState<Kind>(old?.kind ?? 'email');
  const [name, setName] = useState(old?.name ?? '');
  const [severity, setSeverity] = useState<Severity>(old?.severity ?? 'warning');
  const [conf, setConf] = useState<Config>(old?.config ?? { port: 587, security: 'starttls' });
  const [to, setTo] = useState(old?.config.to?.join(', ') ?? '');
  const [secret, setSecret] = useState('');
  const [sign, setSign] = useState('');
  const save = useAction<object, Channel>('alerts.channel.save', { faults: 'inline', invalidate: 'alerts.channels', onDone: onSaved });
  const s = secretOf[kind];
  const put = (c: Config) => setConf({ ...conf, ...c });
  const wrong = (...f: string[]) => (f.includes(String(save.fault?.data?.field)) ? save.fault!.message : undefined);
  const keep = old?.hasKey ? t('form.kept') : '';
  const submit = () => {
    const given = secret !== '' || sign !== '';
    const config: Config = kind === 'email' ? { ...conf, to: to.split(/[,;\s]+/).filter(Boolean) } : { server: conf.server, target: conf.target };
    return save.run({ id: old?.id ?? '', name: name.trim() || t(`kind.${kind}`), kind, severity, config, secret: old && !given ? undefined : { [s.field]: secret.trim(), ...(kind === 'webhook' ? { key: sign } : {}) } });
  };
  return (
    <Dialog open sticky onClose={onClose} title={old ? t('form.edit', { name: old.name }) : t('form.add')}>
      <Form submit={t('form.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={submit}>
        {!old && <Field required label={t('form.kind')}><Select value={kind} onChange={(k) => { setKind(k); setSecret(''); }} options={kinds.map((k) => ({ value: k, label: t(`kind.${k}`) }))} /></Field>}
        {kind === 'email' && (
          <>
            <Field label={t('form.host')} hint={t('form.hostHint')} error={wrong('host')} required><TextInput mono value={conf.host ?? ''} onChange={(host) => put({ host })} /></Field>
            <Field required label={t('form.security')} error={wrong('security')}>
              <Select value={conf.security ?? 'starttls'} onChange={(security) => put({ security, port: security === 'tls' ? 465 : security === 'starttls' ? 587 : 25 })} options={['starttls', 'tls', 'none'].map((x) => ({ value: x, label: t(`form.${x}`) }))} />
            </Field>
            <Field required label={t('form.port')} error={wrong('port')}><NumberInput value={conf.port ?? null} onChange={(p) => put({ port: p ?? 0 })} min={1} max={65535} /></Field>
            <Switch checked={!!conf.ownNetwork} onChange={(ownNetwork) => put({ ownNetwork })} label={t('form.ownNetwork')} hint={t('form.ownNetworkHint')} />
            <Field label={t('form.user')} error={wrong('user')}><TextInput mono autoComplete="off" value={conf.user ?? ''} onChange={(user) => put({ user })} /></Field>
          </>
        )}
        {kind === 'telegram' && <Field label={t('form.chat')} hint={t('form.chatHint')} error={wrong('target')} required><TextInput mono value={conf.target ?? ''} onChange={(target) => put({ target })} /></Field>}
        {kind === 'ntfy' && (
          <>
            <Field required label={t('form.server')} hint={t('form.serverHint')} error={wrong('server')}><TextInput mono type="url" value={conf.server ?? 'https://ntfy.sh'} onChange={(server) => put({ server })} /></Field>
            <Field label={t('form.topic')} hint={t('form.topicHint')} error={wrong('target')} required><TextInput mono value={conf.target ?? ''} onChange={(target) => put({ target })} /></Field>
          </>
        )}
        <Field label={t(s.label)} hint={keep || t(s.hint)} error={wrong('url', s.field)} required={!s.optional && !old}><PasswordInput autoComplete="off" value={secret} onChange={setSecret} /></Field>
        {kind === 'webhook' && <Field label={t('form.sign')} hint={t('form.signHint')} error={wrong('key')}><PasswordInput autoComplete="off" value={sign} onChange={setSign} /></Field>}
        {kind === 'email' && (
          <>
            <Field label={t('form.mailFrom')} error={wrong('from')} required><TextInput type="email" value={conf.from ?? ''} onChange={(from) => put({ from })} /></Field>
            <Field label={t('form.to')} hint={t('form.toHint')} error={wrong('to')} required><TextInput value={to} onChange={setTo} /></Field>
          </>
        )}
        <Field required label={t('form.severity')}><Select value={severity} onChange={setSeverity} options={(['notice', 'warning', 'critical'] as const).map((x) => ({ value: x, label: t(`channels.from.${x}`) }))} /></Field>
        <Field label={t('form.name')} hint={t('form.nameHint')} error={wrong('name')}><TextInput value={name} onChange={setName} maxLength={60} /></Field>
      </Form>
    </Dialog>
  );
}

function Confirm({ c, onClose, again, busy }: { c: Channel; onClose: () => void; again: () => unknown; busy: boolean }) {
  const t = useT('alr');
  const [code, setCode] = useState('');
  const ok = useAction<{ id: string; name: string; code: string }>('alerts.channel.confirm', { faults: 'inline', invalidate: ['alerts.channels', 'alerts.overview'], done: () => t('confirm.done', { name: c.name }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('confirm.title')} description={t('confirm.body', { name: c.name })} size="small">
      <Form submit={t('confirm.save')} cancel={t('confirm.later')} busy={ok.busy} fault={ok.fault} onCancel={onClose} onSubmit={() => ok.run({ id: c.id, name: c.name, code })}>
        <Field label={t('confirm.code')} hint={t('confirm.spam')} error={ok.fault?.data?.field === 'code' ? ok.fault.message : undefined} required><TextInput mono autoFocus inputMode="numeric" autoComplete="one-time-code" maxLength={7} value={code} onChange={setCode} /></Field>
        <div><Button small variant="quiet" icon={Send} busy={busy} onClick={again}>{t('confirm.again')}</Button></div>
      </Form>
    </Dialog>
  );
}

const deliveryTones = { waiting: 'info', sent: 'success', failed: 'danger', combined: 'neutral' } as const;

function Deliveries({ c, onClose }: { c: Channel; onClose: () => void }) {
  const t = useT('alr');
  const list = useWish<Delivery[]>('alerts.deliveries', { channel: c.id }, { everyMs: 5000, keep: true });
  return (
    <Dialog open onClose={onClose} title={t('deliveries.title', { name: c.name })} footer={<Button onClick={onClose}>{t('deliveries.close')}</Button>}>
      <View state={list} skeleton="text">
        {(l) => l.length === 0 ? <p className="text-soft">{t('deliveries.empty')}</p> : (
          <List label={t('deliveries.title', { name: c.name })} items={l} itemKey={(d) => d.id} render={(d) => (
            <div className="flex flex-col gap-1">
              <span className="[overflow-wrap:anywhere]">{d.title}</span>
              <span className="flex flex-wrap gap-x-3 text-small">
                <State tone={deliveryTones[d.state]}>{d.state !== 'waiting' ? t(`deliveries.${d.state}`) : d.attempts ? t('deliveries.waiting', { time: format.ago(d.nextAt!) }) : t('deliveries.waitingFirst')}</State>
                <span className="text-soft"><Time at={d.at} as="dateTime" /></span>{d.attempts > 1 && <span className="text-soft">{t('deliveries.attempts', { count: d.attempts })}</span>}
              </span>
              {d.error && <FaultNotice fault={d.error} />}
            </div>
          )} />
        )}
      </View>
    </Dialog>
  );
}
