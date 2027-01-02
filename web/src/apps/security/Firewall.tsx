import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { openApp, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Choice, Dialog, Disclosure, FaultNotice, Field, Form, List, Notice, NumberInput, Page, Section, Select, State, TextArea, TextInput, Time, View } from '@/ui';
import { networks, short } from './nets.ts';
import type { Change, Consent, Door, DoorIn, DoorKey, Firewall as F, Past, Plan, Who } from './types.ts';

const name = (d: DoorKey) => `${d.port}/${d.proto}`;
const changed = ['firewall.changed', 'protection.reverted', 'port.*'];
const after = ['security.firewall.get', 'security.changes', 'security.history'];

/** Who reaches which door, and the way to change it (SEC-02). */
export function Firewall() {
  const t = useT('sec');
  const { params, setParams } = useWindow();
  const may = useCan('security.firewall');
  const cloud = useCan('cloud.firewall');
  const state = useWish<F>('security.firewall.get', {}, { on: changed, keep: true });
  const [basis, setBasis] = useState(false);
  const port = Number(params.port);
  const asked: DoorKey | null = port > 0 && port < 65536 ? { port, proto: params.proto === 'udp' ? 'udp' : 'tcp' } : null;
  const close = () => setParams({ port: undefined, proto: undefined, add: undefined }, { replace: true });
  return (
    <Page>
      <View state={state} partial={state.data?.cut ? { missing: t('wall.cut') } : null}>
        {(f) => {
          const doors = f.doors.filter((d) => !d.inside);
          const open = doors.filter((d) => d.reach.who === 'everyone').sort((a, b) => Number(b.danger) - Number(a.danger) || a.port - b.port);
          const unsure = doors.filter((d) => d.reach.who === 'unknown');
          const some = doors.filter((d) => d.reach.who === 'private' || d.reach.who === 'list');
          const none = doors.filter((d) => d.reach.who === 'nobody');
          const inside = f.doors.filter((d) => d.inside);
          const edit = (d: DoorKey) => setParams({ port: d.port, proto: d.proto });
          const group = (id: string, l: Door[]) => l.length > 0 && (
            <Section title={t(`group.${id}`)} description={t(`group.${id}What`)}>
              <List label={t(`group.${id}`)} items={l} itemKey={name} render={(d) => <Line door={d} onEdit={may && f.usable ? () => edit(d) : undefined} />} />
            </Section>
          );
          return (
            <div className="flex max-w-4xl flex-col gap-4 p-(--pad)">
              <Lead f={f} />
              {may && f.usable && (
                <div className="flex flex-wrap gap-2">
                  <Button onClick={() => setParams({ add: true })}>{t('wall.add')}</Button>
                  {f.own.basis ? <Button onClick={() => setBasis(true)}>{t('basis.off')}</Button> : f.rest.who === 'everyone' && <Button variant="primary" onClick={() => setBasis(true)}>{t('basis.on')}</Button>}
                </div>
              )}
              {group('open', open)}{group('unsure', unsure)}{group('some', some)}{group('none', none)}
              {doors.length === 0 && <p>{t('wall.noDoors')}</p>}
              {inside.length > 0 && <Disclosure title={t('group.inside', { count: inside.length })}><List label={t('group.insideName')} items={inside} itemKey={name} render={(d) => <Line door={d} />} /></Disclosure>}
              {f.shared.length > 0 && (
                <Section title={t('shared.title')} description={t('shared.what')}>
                  <List label={t('shared.title')} items={f.shared} itemKey={(s) => `${s.port} ${s.by} ${s.until}`} render={(s) => (
                    <div><span className="font-mono font-semibold">{s.port}</span> {t(s.audience === 'link' ? 'shared.link' : 'shared.members', { name: s.by })} {s.audience === 'link' && t(s.password ? 'shared.password' : 'shared.open')} {t('wall.until')} <Time at={s.until} as="dateTime" /></div>
                  )} />
                  <div className="mt-2"><Button small onClick={() => openApp('previews')}>{t('shared.go')}</Button></div>
                </Section>
              )}
              <ByItself may={may} />
              <p className="text-small text-soft">{t('wall.cloud')}</p>
              {cloud && <div><Button small onClick={() => openApp('cloud', { tab: 'firewall' })}>{t('wall.toCloud')}</Button></div>}
              <History may={may && f.usable} />
              {may && (asked !== null || !!params.add) && <DoorDialog key={asked ? name(asked) : 'new'} f={f} door={asked} onClose={close} />}
              {basis && <BasisDialog f={f} onClose={() => setBasis(false)} />}
            </div>
          );
        }}
      </View>
    </Page>
  );
}

/** The consent that new ports are closed without asking (PRV-08). It is given beside the warnings, and withdrawn here too. */
function ByItself({ may }: { may: boolean }) {
  const t = useT('sec');
  const { data } = useWish<Consent>('security.consent.get', {}, { on: changed, keep: true });
  const end = useAction('security.consent.withdraw', { invalidate: 'security.consent.get', done: () => t('itself.ended') });
  if (!data?.on) return null;
  return <Notice tone="info" title={t('itself.on')} action={may ? { label: t('itself.withdraw'), run: () => end.run({}) } : undefined}>{t('itself.what', { name: data.by ?? '' })}</Notice>;
}

function Lead({ f }: { f: F }) {
  const t = useT('sec');
  const danger = f.doors.filter((d) => d.danger).length;
  return (
    <>
      <p className="text-read">{t(`manager.${f.manager}`, { name: f.name })} {t(`rest.${f.rest.who}`)}</p>
      {danger > 0 && <Notice tone="danger" title={t('wall.danger', { count: danger })}>{t('wall.dangerWhat')}</Notice>}
      {!f.usable && <Notice tone="warning" title={t('wall.noNft')}>{t('wall.noNftNext')}</Notice>}
      {f.usable && !f.loaded && <Notice tone="warning" title={t('wall.notLoaded')}>{t('wall.notLoadedNext')}</Notice>}
      {f.unread > 0 && <Notice tone="info" title={t('wall.unread', { count: f.unread })}>{t('wall.unreadWhat')}</Notice>}
    </>
  );
}

/** Who gets in, in one sentence. */
export function useReach() {
  const t = useT('sec');
  return (who: string, from: string[]) => {
    const l = from.slice(0, 4).map(short).join(', ') + (from.length > 4 ? ` +${from.length - 4}` : '');
    if (who === 'list') return t('reach.list', { list: l });
    return from.length && who === 'private' ? t('reach.privateAnd', { list: l }) : t(`reach.${who}`);
  };
}

function Line({ door: d, onEdit }: { door: Door; onEdit?: () => void }) {
  const t = useT('sec');
  const reach = useReach();
  const split = d.reach.v4 && d.reach.v6 && d.reach.v4 !== d.reach.v6;
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
      <div className="min-w-0 flex-1 basis-64">
        <div className="flex flex-wrap items-center gap-2">
          <span className="font-mono font-semibold">{name(d)}</span>
          <span className="[overflow-wrap:anywhere]">{d.listens ? d.program || t('wall.someProgram') : t('wall.nothing')}</span>
          {d.danger && <State tone="danger">{t('wall.dangerMark')}</State>}
          {d.meant && <Badge>{t('wall.meant')}</Badge>}
          {d.container && <Badge>{t('wall.container')}</Badge>}
        </div>
        <div className="text-small text-soft">{d.inside ? t('reach.inside') : reach(d.reach.who, d.reach.from)}{d.reach.except.length > 0 && ` ${t('reach.except', { list: d.reach.except.slice(0, 4).map(short).join(', ') })}`}</div>
        {!d.inside && split && <div className="text-small text-soft">{t('reach.families', { v4: t(`family.${d.reach.v4}`), v6: t(`family.${d.reach.v6}`) })}</div>}
        {d.wish && (
          <div className="text-small text-soft">
            {d.wish.by ? t('wall.by', { name: d.wish.by }) : t('wall.byNova')}{d.wish.reason && ` ${t('wall.reason', { reason: d.wish.reason })}`}
            {d.wish.until && d.wish.then && <> {t('wall.until')} <Time at={d.wish.until} as="dateTime" />{' – '}{reach(d.wish.then.who, d.wish.then.from)}</>}
          </div>
        )}
      </div>
      {onEdit && <Button small onClick={onEdit} aria-label={t('wall.editOf', { door: name(d) })}>{t('wall.edit')}</Button>}
    </div>
  );
}

const times = { '': 0, '1h': 1, '8h': 8, '1d': 24, '7d': 168 };

/** Waits until somebody has stopped typing. */
function useSettled<T>(value: T, key: string): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const x = setTimeout(() => setV(value), 300);
    return () => clearTimeout(x);
  }, [key]); // eslint-disable-line react-hooks/exhaustive-deps -- the key stands for the value
  return v;
}

function DoorDialog({ f, door, onClose }: { f: F; door: DoorKey | null; onClose: () => void }) {
  const t = useT('sec');
  const old = door && f.own.doors.find((d) => d.port === door.port && d.proto === door.proto);
  const [port, setPort] = useState<number | null>(door?.port ?? null);
  const [proto, setProto] = useState(door?.proto ?? 'tcp');
  const [who, setWho] = useState<DoorIn['who']>(old?.who ?? 'private');
  const [from, setFrom] = useState(old?.who === 'list' ? old.from.map(short).join('\n') : '');
  const [time, setTime] = useState<keyof typeof times>('');
  const [reason, setReason] = useState('');
  const [except, setExcept] = useState(false);
  const nets = networks(from);
  const right = !!port && port <= 65535 && (who !== 'list' || (nets.list.length > 0 && !nets.wrong));
  const make = (): DoorIn => ({
    proto, port: port!, who, from: who === 'list' ? nets.list : [], reason, except,
    ...(times[time] && who !== 'others' ? { until: new Date(Date.now() + times[time] * 3_600_000).toISOString() } : {}),
  });
  // The end and the reason change nothing about who is shut out now.
  const look = { proto, port: port ?? 0, who, from: who === 'list' ? nets.list : [], reason: '', except };
  const key = JSON.stringify([look, right]);
  const settled = useSettled({ look, right, key }, key);
  const plan = useWish<Plan>('security.firewall.plan', settled.look, { enabled: settled.right });
  const fresh = settled.key === key;
  const go = useAction<DoorIn, Change>('security.firewall.set', {
    faults: 'inline', invalidate: after, onDone: onClose,
    ask: (x) => ({ title: t(`ask.${x.who}`, { door: name(x) }), body: t('ask.body'), verb: t('ask.verb'), keep: t('ask.keep') }),
  });
  const lost = plan.data?.lost ?? [];
  const label = port ? `${port}/${proto}` : '';
  return (
    <Dialog open onClose={onClose} title={door ? t('door.title', { door: label }) : t('door.new')} description={t('door.what')}>
      <Form submit={t('door.go')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run(make())}
        disabledReason={right && fresh && plan.data && (lost.length > 0 ? t('door.lostFirst') : plan.data.blocked.length > 0 ? t('door.blocked') : undefined) || undefined}>
        {!door && (
          <div className="flex flex-wrap gap-4">
            <Field label={t('door.port')} required check={() => (!port || port < 1 || port > 65535 ? t('door.portWrong') : null)}><NumberInput value={port} onChange={setPort} min={1} max={65535} /></Field>
            <Field label={t('door.proto')}><Select value={proto} onChange={setProto} options={[{ value: 'tcp', label: 'TCP' }, { value: 'udp', label: 'UDP' }]} /></Field>
          </div>
        )}
        <Field label={t('door.who')} required>
          <Choice<DoorIn['who']> label={t('door.who')} value={who} onChange={(v) => { setWho(v); setExcept(false); }} options={[
            { value: 'private', label: t('who.private'), hint: t('who.privateHint') }, { value: 'list', label: t('who.list'), hint: t('who.listHint') },
            { value: 'nobody', label: t('who.nobody'), hint: t('who.nobodyHint') }, { value: 'everyone', label: t('who.everyone'), hint: t('who.everyoneHint') },
            ...(old ? [{ value: 'others' as const, label: t('who.others'), hint: t('who.othersHint') }] : []),
          ]} />
        </Field>
        {who === 'list' && (
          <Field label={t('door.from')} hint={f.mine ? t('door.fromMine', { ip: f.mine }) : t('door.fromHint')} required check={() => (nets.wrong ? t('net.wrong', { text: nets.wrong }) : nets.list.length ? null : t('net.none'))}>
            <TextArea value={from} onChange={setFrom} rows={3} mono />
          </Field>
        )}
        {who !== 'others' && (
          <Field label={t('door.until')} hint={t('door.untilHint')}>
            <Select<keyof typeof times> value={time} onChange={setTime} options={(Object.keys(times) as (keyof typeof times)[]).map((v) => ({ value: v, label: t(v ? `time.${v}` : 'time.none') }))} />
          </Field>
        )}
        <Field label={t('door.reason')} hint={t('door.reasonHint')}><TextInput value={reason} onChange={setReason} maxLength={200} /></Field>
        {right && plan.data && fresh && <Effect plan={plan.data} except={except} onExcept={setExcept} danger={who === 'everyone' && !!f.doors.find((d) => d.port === port && d.proto === proto && ['database', 'engine'].includes(d.kind.class))} />}
        {right && plan.fault && fresh && <FaultNotice fault={plan.fault} />}
      </Form>
    </Dialog>
  );
}

/** What a change does, before it happens. */
function Effect({ plan, except, onExcept, danger }: { plan: Plan; except: boolean; onExcept: (v: boolean) => void; danger?: boolean }) {
  const t = useT('sec');
  const list = (l: DoorKey[]) => l.map(name).join(', ');
  return (
    <div role="status" className="flex flex-col gap-2">
      {plan.lost.length > 0 && <Notice tone="danger" title={t('effect.lost')}>{t('effect.lostWhat', { list: [...new Set(plan.lost.map((l) => l.address))].join(', ') })}</Notice>}
      {(plan.lost.length > 0 || except) && <Checkbox checked={except} onChange={onExcept} label={t('effect.except')} hint={t('effect.exceptHint')} />}
      {plan.blocked.length > 0 && <Notice tone="warning" title={t('effect.blocked')}>{t('effect.blockedWhat')}</Notice>}
      {danger && <Notice tone="danger" title={t('effect.danger')}>{t('effect.dangerWhat')}</Notice>}
      {plan.opens.length > 0 && <p>{t('effect.opens', { list: list(plan.opens) })}</p>}
      {plan.closes.length > 0 && <p>{t('effect.closes', { list: list(plan.closes) })}</p>}
      {plan.opens.length + plan.closes.length + plan.blocked.length === 0 && <p className="text-soft">{t('effect.same')}</p>}
      {plan.tool && <p className="text-small text-soft">{t('effect.tool', { tool: plan.tool })}</p>}
    </div>
  );
}

function BasisDialog({ f, onClose }: { f: F; onClose: () => void }) {
  const t = useT('sec');
  const on = !f.own.basis;
  const open = f.doors.filter((d) => d.listens && !d.inside && d.reach.who === 'everyone' && !f.own.doors.some((x) => x.port === d.port && x.proto === d.proto));
  // Websites and SSH stay open unless somebody decides otherwise.
  const [keep, setKeep] = useState(() => open.filter((d) => d.kind.class === 'web' && [80, 443].includes(d.port) || f.ssh.includes(d.port)).map(name));
  const [except, setExcept] = useState(false);
  const input = { on, open: on ? open.filter((d) => keep.includes(name(d))).map((d) => ({ proto: d.proto, port: d.port })) : [], except };
  const plan = useWish<Plan>('security.firewall.basis-plan', input, { keep: true });
  const go = useAction<typeof input, Change>('security.firewall.basis', {
    faults: 'inline', invalidate: after, onDone: onClose, ask: () => ({ title: t(on ? 'basis.askOn' : 'basis.askOff'), body: t('ask.body'), verb: t('ask.verb'), keep: t('ask.keep') }),
  });
  return (
    <Dialog open onClose={onClose} title={t(on ? 'basis.on' : 'basis.off')} description={t(on ? 'basis.what' : 'basis.offWhat')}>
      <Form submit={t(on ? 'basis.go' : 'basis.goOff')} busy={go.busy} fault={go.fault ?? plan.fault} onCancel={onClose} onSubmit={() => go.run(input)} disabledReason={plan.data?.lost.length ? t('door.lostFirst') : undefined}>
        {on && open.length > 0 && (
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-2 font-semibold">{t('basis.keep')}</legend>
            {open.map((d) => (
              <Checkbox key={name(d)} checked={keep.includes(name(d))} onChange={(v) => setKeep((k) => (v ? [...k, name(d)] : k.filter((x) => x !== name(d))))}
                label={`${name(d)} ${d.program}`} hint={d.danger ? t('basis.danger') : f.ssh.includes(d.port) ? t('basis.ssh') : undefined} />
            ))}
          </fieldset>
        )}
        {plan.data && <Effect plan={plan.data} except={except} onExcept={setExcept} />}
      </Form>
    </Dialog>
  );
}

function History({ may }: { may: boolean }) {
  const t = useT('sec');
  const reach = useReach();
  const state = useWish<Past[]>('security.history', { kind: 'firewall' }, { on: changed, keep: true });
  const go = useAction<{ id: string }, Change>('security.firewall.restore', { invalidate: after, ask: () => ({ title: t('past.ask'), body: t('ask.body'), verb: t('past.go'), keep: t('ask.keep') }) });
  if (state.fault && !state.data) return <FaultNotice fault={state.fault} retry={state.retry} />;
  if (!state.data?.length) return null;
  return (
    <Disclosure title={t('past.title', { count: state.data.length })}>
      <List label={t('past.name')} items={state.data} itemKey={(p) => p.id} render={(p) => (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="min-w-0 flex-1 basis-64">
            <div><Time at={p.at} as="dateTime" /> · {p.name} · {t(`past.${p.state}`)}</div>
            <ul className="text-small text-soft">{p.doors.slice(0, 8).map((d) => <li key={d.door}>{d.door === 'all others' ? t('past.basis', { on: d.who === 'private' ? 'yes' : 'no' }) : `${d.door}: ${reach(d.who as Who, d.from)}`}</li>)}</ul>
          </div>
          {may && p.state === 'confirmed' && <Button small busy={go.busy} onClick={() => go.run({ id: p.id })}>{t('past.before')}</Button>}
        </div>
      )} />
    </Disclosure>
  );
}
