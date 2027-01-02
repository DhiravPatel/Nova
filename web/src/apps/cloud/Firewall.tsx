import { useEffect, useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, openApp, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Choice, Dialog, Disclosure, FaultNotice, Field, Form, List, Notice, NumberInput, Page, Section, Select, State, TextArea, TextInput, Time, View } from '@/ui';
import { LinkDialog, useLink } from './Link.tsx';
import type { Door, DoorIn, Gate, Outer, Past, Plan } from './types.ts';

const get = 'cloud.firewall.get';
const door = (d: { port: number; proto: string }) => `${d.port}/${d.proto}`;
const tone = { everyone: 'info', list: 'info', nobody: 'off', unknown: 'neutral' } as const;
const split = (s: string) => s.split(/[\s,;]+/).filter(Boolean);

/** Both guards in the order of the way: first the provider, then the server (CLD-03). */
export function Firewall() {
  const t = useT('cld');
  const { params, setParams } = useWindow();
  const may = useCan('cloud.firewall');
  const security = useCan('security.read');
  const state = useWish<Outer>(get, {}, { on: ['cloud.firewall-changed', 'firewall.changed', 'port.*'], keep: true, everyMs: 60_000 });
  const [share, setShare] = useState<{ id: string; name: string } | null>(null);
  const port = Number(params.port);
  const asked = port > 0 && port < 65536 ? { port, proto: params.proto === 'udp' ? 'udp' : 'tcp' } : null;
  const edit = (d: { port: number; proto: string }) => setParams({ port: d.port, proto: d.proto });
  const close = () => setParams({ port: undefined, proto: undefined, add: undefined }, { replace: true });
  return (
    <Page>
      <View state={state} isEmpty={(o) => !o.provider && !o.linked} empty={{ title: t('machine.unknown'), body: t('wall.noCloud'), action: security ? { label: t('wall.toInner'), run: () => openApp('security', { section: 'firewall' }) } : undefined }}>
        {(o) => {
          const waiting = o.past.find((p) => p.state === 'waiting');
          const change = may && !!o.wall && !o.wall.open && !waiting;
          const clash = o.doors.filter((d) => d.clash), wide = o.doors.filter((d) => d.wide && !d.clash), rest = o.doors.filter((d) => !d.clash && !d.wide);
          const group = (id: string, l: Door[]) => l.length > 0 && (
            <Section title={t(`wall.group.${id}`)} description={t(`wall.groupWhat.${id}`)}>
              <List label={t(`wall.group.${id}`)} items={l} itemKey={door} render={(d) => <Line d={d} name={o.name} onEdit={change ? () => edit(d) : undefined} />} />
            </Section>
          );
          return (
            <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
              {waiting && <Waiting p={waiting} retry={state.retry} />}
              <div className="flex flex-wrap items-start justify-between gap-4">
                <p className="min-w-0 flex-1 basis-64 text-read">{t('wall.what', { name: o.name })}</p>
                {change && <Button onClick={() => setParams({ add: true })}>{t('wall.add')}</Button>}
              </div>
              {!o.linked && <Unlinked provider={o.provider} name={o.name} ask={asked} mine={o.mine} />}
              {o.problem && <FaultNotice fault={o.problem} />}
              {o.innerProblem && <FaultNotice fault={o.innerProblem} />}
              {o.wall?.open && <Notice tone="warning" title={t('wall.open')}>{t('wall.openWhat')}</Notice>}
              {o.shared.map((f) => (
                <Notice key={String(f.data?.group)} tone="warning" title={f.message} action={may && !waiting ? { label: t('wall.own'), run: () => setShare({ id: String(f.data?.group), name: String(f.data?.name) }) } : undefined}>{t('wall.sharedWhat', { name: String(f.data?.name) })}</Notice>
              ))}
              {group('clash', clash)}{group('wide', wide)}{group('rest', rest)}
              {o.linked && o.doors.length === 0 && !o.problem && <p>{t('wall.none')}</p>}
              {o.wall && (o.wall.layers.length > 0 || o.wall.unseen.length > 0) && (
                <Notice tone="info" title={t('wall.layers')}>
                  {o.wall.layers.length > 0 && <p>{t('wall.layersWhat', { list: o.wall.layers.join(', ') })}</p>}
                  {o.wall.unseen.length > 0 && <p>{t('wall.unseen', { list: o.wall.unseen.join(', ') })}</p>}
                </Notice>
              )}
              {o.linked && security && <div><Button onClick={() => openApp('security', { section: 'outside' })}>{t('wall.toOutside')}</Button></div>}
              {o.past.length > 0 && <Disclosure title={t('wall.past')}><List label={t('wall.past')} items={o.past} itemKey={(p) => p.id} render={(p) => <Change p={p} may={may && !waiting} />} /></Disclosure>}
              {o.at && <p className="text-small text-soft">{t('wall.asked')} <Time at={o.at} /></p>}
              {o.wall && change && (asked || !!params.add) && <DoorDialog key={asked ? door(asked) : 'new'} o={o} asked={asked} onClose={close} />}
              {share && <Own group={share} onClose={() => setShare(null)} />}
            </div>
          );
        }}
      </View>
    </Page>
  );
}

const gate = (t: T, g: Gate, from: string[]) => (g === 'list' && from.length ? t('wall.from', { list: from.slice(0, 4).join(', ') + (from.length > 4 ? ` +${from.length - 4}` : '') }) : t(`gate.${g}`));

function Line({ d, name, onEdit }: { d: Door; name: string; onEdit?: () => void }) {
  const t = useT('cld');
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
      <div className="min-w-0 flex-1 basis-64">
        <div className="flex flex-wrap items-center gap-2"><span className="font-mono font-semibold">{door(d)}</span><span className="[overflow-wrap:anywhere]">{d.listens ? d.program || t('wall.program') : t('wall.silent')}</span></div>
        <ol className="flex flex-col gap-0.5">
          <li><span className="text-soft">{t('wall.outer', { name })}</span> <State tone={tone[d.outer]}>{gate(t, d.outer, d.from)}</State></li>
          <li><span className="text-soft">{t('wall.inner')}</span> <State tone={tone[d.inner]}>{t(`gate.${d.inner}`)}</State></li>
        </ol>
        {d.clash && <p>{t(`wall.clash.${d.clash}`)}</p>}
        {d.wide && <p className="text-warning">{t('wall.wide')}</p>}
      </div>
      <div className="flex flex-wrap gap-2">
        {onEdit && <Button small aria-label={t('wall.editOf', { door: door(d) })} onClick={onEdit}>{t('wall.edit')}</Button>}
        {d.clash === 'outer' && d.listens && <Button small aria-label={t('wall.innerOf', { door: door(d) })} onClick={() => openApp('security', { section: 'firewall', port: d.port, proto: d.proto })}>{t('wall.toInner')}</Button>}
      </div>
    </div>
  );
}

/** Without a link: the place at the provider, and what to enter there. */
function Unlinked({ provider, name, ask, mine }: { provider: string; name: string; ask: { port: number; proto: string } | null; mine?: string }) {
  const t = useT('cld');
  const may = useCan('cloud.link');
  const { data } = useLink();
  const [open, setOpen] = useState(false);
  const can = ['aws', 'hetzner', 'digitalocean'].includes(provider);
  const where = t.has(`place.${provider}`) ? provider : 'other';
  return (
    <Notice tone="info" title={t('wall.unlinked', { name: name || t('wall.provider') })} action={can && may && data ? { label: t('link.add'), run: () => setOpen(true) } : undefined}>
      <p>{t('wall.unlinkedWhat')}</p>
      <p className="pt-2">{t(`place.${where}`)}</p>
      <ul className="list-disc pl-5">
        <li>{t('wall.enter.proto', { proto: (ask?.proto ?? 'tcp').toUpperCase() })}</li>
        <li>{ask ? t('wall.enter.port', { port: String(ask.port) }) : t('wall.enter.anyPort')}</li>
        <li>{mine ? t('wall.enter.mine', { address: mine.includes('/') ? mine : `${mine}/${mine.includes(':') ? 128 : 32}` }) : t('wall.enter.from')}</li>
      </ul>
      {open && data && <LinkDialog data={data} onClose={() => setOpen(false)} />}
    </Notice>
  );
}

const times = { '': 0, '1h': 1, '8h': 8, '1d': 24, '7d': 168 };

function DoorDialog({ o, asked, onClose }: { o: Outer; asked: { port: number; proto: string } | null; onClose: () => void }) {
  const t = useT('cld');
  const now = asked && o.doors.find((d) => d.port === asked.port && d.proto === asked.proto);
  const groups = o.wall!.groups;
  const [port, setPort] = useState<number | null>(asked?.port ?? null);
  const [proto, setProto] = useState(asked?.proto ?? 'tcp');
  const [who, setWho] = useState<DoorIn['who']>(now?.outer === 'everyone' ? 'everyone' : 'list');
  const [from, setFrom] = useState(now?.outer === 'list' && now.from.length ? now.from.join('\n') : (o.mine ?? ''));
  const [time, setTime] = useState<keyof typeof times>('');
  const [group, setGroup] = useState(groups.length === 1 ? groups[0]!.id : '');
  const [reason, setReason] = useState('');
  const [except, setExcept] = useState(false);
  const [shared, setShared] = useState(false);
  const nets = split(from);
  const right = !!port && port <= 65535 && !!group && (who !== 'list' || nets.length > 0);
  const look: DoorIn = { proto, port: port ?? 0, who, from: who === 'list' ? nets.map(whole) : [], group, except };
  const key = JSON.stringify(look);
  // The provider is asked only after a pause in typing.
  const [settled, setSettled] = useState({ key, look });
  useEffect(() => {
    const x = setTimeout(() => setSettled({ key, look }), 500);
    return () => clearTimeout(x);
  }, [key]); // eslint-disable-line react-hooks/exhaustive-deps -- the key stands for the value
  const plan = useWish<Plan>('cloud.firewall.plan', settled.look, { enabled: right && settled.key === key });
  const p = settled.key === key ? plan.data : undefined;
  const go = useAction<DoorIn, Past>('cloud.firewall.set', {
    faults: 'inline', invalidate: [get, 'cloud.firewall.plan'], onDone: onClose, done: (x) => t(x.state === 'waiting' ? 'wall.doneWaits' : 'wall.done', { door: x.door }),
    ask: (x) => ({ title: t(`wall.ask.${x.who}`, { door: door(x) }), body: p?.waits ? t('wall.askWaits') : t('wall.askBody'), verb: t('wall.go'), keep: t('wall.keep') }),
  });
  const stop = !p ? (right ? t('wall.looking') : t('wall.fill')) : p.lost.length ? t('wall.lostFirst') : p.shared && !shared ? t('wall.sharedFirst') : undefined;
  return (
    <Dialog open onClose={onClose} title={asked ? t('wall.title', { door: door(asked) }) : t('wall.add')} description={t('wall.dialogWhat', { name: o.name })}>
      <Form submit={t('wall.go')} busy={go.busy} fault={go.fault} onCancel={onClose} disabledReason={stop}
        onSubmit={() => go.run({ ...look, shared, reason: reason.trim(), ...(times[time] && who !== 'nobody' ? { until: new Date(Date.now() + times[time] * 3_600_000).toISOString() } : {}) })}>
        {!asked && (
          <div className="flex flex-wrap gap-4">
            <Field label={t('wall.port')} required><NumberInput value={port} onChange={setPort} min={1} max={65535} /></Field>
            <Field label={t('wall.proto')} required><Select value={proto} onChange={setProto} options={[{ value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]} /></Field>
          </div>
        )}
        {groups.length > 1 && <Field label={t('wall.groupOf')} hint={t('wall.groupHint')} required><Select value={group} onChange={setGroup} options={groups.map((g) => ({ value: g.id, label: g.name || g.id }))} /></Field>}
        <Choice<DoorIn['who']> label={t('wall.who')} value={who} onChange={setWho} options={(['list', 'everyone', 'nobody'] as const).map((v) => ({ value: v, label: t(`gate.${v}`), hint: t(`wall.whoWhat.${v}`) }))} />
        {who === 'list' && <Field label={t('wall.addresses')} hint={o.mine ? t('wall.mine', { address: o.mine }) : t('wall.addressesHint')} required><TextArea value={from} onChange={setFrom} rows={3} mono /></Field>}
        {who !== 'nobody' && <Field label={t('wall.until')}><Select value={time} onChange={setTime} options={Object.keys(times).map((v) => ({ value: v as keyof typeof times, label: t(`wall.time.${v || 'none'}`) }))} /></Field>}
        <Field label={t('wall.reason')}><TextInput value={reason} onChange={setReason} maxLength={200} /></Field>
        {plan.fault && settled.key === key && right && <FaultNotice fault={plan.fault} />}
        {p && (
          <>
            {p.lost.length > 0 && <Notice tone="danger" title={t('wall.lost', { list: p.lost.join(', ') })} action={{ label: t('wall.except'), run: () => setExcept(true) }}>{t('wall.lostWhat')}</Notice>}
            {p.wider.length > 0 && who !== 'everyone' && <Notice tone="warning" title={t('wall.wider')}>{t('wall.widerWhat', { list: p.wider.join('; ') })}</Notice>}
            {p.shared && <><Notice tone="warning" title={p.shared.message}>{t('wall.sharedChange')}</Notice><Checkbox label={t('wall.sharedYes')} checked={shared} onChange={setShared} /></>}
            {p.waits && !p.lost.length && <Notice tone="info" title={t('wall.waits')}>{t('wall.waitsWhat')}</Notice>}
            <Disclosure title={t('wall.rules')}><Rules before={p.before} after={p.after} /></Disclosure>
          </>
        )}
      </Form>
    </Dialog>
  );
}

const whole = (s: string) => (s.includes('/') ? s : `${s}/${s.includes(':') ? 128 : 32}`);

function Rules({ before, after }: { before: string[]; after: string[] }) {
  const t = useT('cld');
  const list = (l: string[]) => (l.length ? <ul className="font-mono text-small">{l.map((x, n) => <li key={n} className="[overflow-wrap:anywhere]">{x}</li>)}</ul> : <p className="text-soft">{t('wall.noRules')}</p>);
  return <><p className="font-semibold">{t('wall.before')}</p>{list(before)}<p className="pt-2 font-semibold">{t('wall.after')}</p>{list(after)}</>;
}

function Own({ group, onClose }: { group: { id: string; name: string }; onClose: () => void }) {
  const t = useT('cld');
  const go = useAction<{ group: string; name: string }>('cloud.firewall.own', { faults: 'inline', invalidate: get, onDone: onClose, done: () => t('wall.ownDone'), ask: () => ({ title: t('wall.ownAsk'), body: t('wall.ownWhat'), verb: t('wall.own'), keep: t('wall.keep') }) });
  return (
    <Dialog open onClose={onClose} title={t('wall.own')} description={t('wall.ownWhat')} size="small">
      <Form submit={t('wall.own')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ group: group.id, name: group.name })}><p>{t('wall.ownOf', { name: group.name })}</p></Form>
    </Dialog>
  );
}

/** A change that closes a way in returns by itself unless somebody comes in again. */
function Waiting({ p, retry }: { p: Past; retry: () => void }) {
  const t = useT('cld');
  const end = Date.parse(p.until ?? '');
  const [left, setLeft] = useState(() => Math.max(0, end - Date.now()));
  useEffect(() => {
    const x = setInterval(() => { setLeft(Math.max(0, end - Date.now())); if (end < Date.now()) retry(); }, 1000);
    return () => clearInterval(x);
  }, [end, retry]);
  const settle = { faults: 'inline' as const, invalidate: get };
  const keep = useAction<{ id: string; door: string }>('cloud.firewall.confirm', { ...settle, done: () => t('wait.kept') });
  const back = useAction<{ id: string; door: string }>('cloud.firewall.take-back', { ...settle, done: () => t('wait.taken') });
  const fault = keep.fault ?? back.fault;
  return (
    <Notice tone="warning" title={t('wait.title', { door: p.door })}>
      <p role="timer" aria-live="off" className="text-title tabular-nums">{left ? t('wait.left', { time: format.duration(left) }) : t('wait.now')}</p>
      <p>{t('wait.how')}</p>
      {fault && <FaultNotice fault={fault} />}
      <div className="flex flex-wrap gap-2 pt-2">
        <Button variant="primary" busy={keep.busy} onClick={() => keep.run({ id: p.id, door: p.door })}>{t('wait.keep')}</Button>
        <Button busy={back.busy} onClick={() => back.run({ id: p.id, door: p.door })}>{t('wait.back')}</Button>
      </div>
    </Notice>
  );
}

function Change({ p, may }: { p: Past; may: boolean }) {
  const t = useT('cld');
  const back = useAction<{ id: string; door: string }>('cloud.firewall.back', { invalidate: get, done: () => t('wall.backDone'), ask: () => ({ title: t('wall.backAsk', { door: p.door }), body: t('wall.backWhat'), verb: t('wall.back'), keep: t('wall.keep') }) });
  return (
    <div>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="min-w-0 flex-1 basis-56"><span className="font-mono font-semibold">{p.door}</span> {p.group} <Badge>{t.has(`wall.state.${p.state}`) ? t(`wall.state.${p.state}`) : p.state}</Badge><br /><span className="text-small text-soft">{p.name}{p.reason && `: ${p.reason}`} – <Time at={p.at} />{p.ends && <>, {t('wall.ends')} <Time at={p.ends} as="dateTime" /></>}</span></p>
        {may && p.state !== 'sending' && <Button small busy={back.busy} aria-label={t('wall.backOf', { door: p.door })} onClick={() => back.run({ id: p.id, door: p.door })}>{t('wall.back')}</Button>}
      </div>
      {p.trouble && <p className="text-small text-danger [overflow-wrap:anywhere]">{p.trouble}</p>}
      <Disclosure title={t('wall.rules')}><Rules before={p.before} after={p.after} /></Disclosure>
    </div>
  );
}
