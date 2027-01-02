import { ArrowLeft } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useCan, useConnection, useWindow, useWish, type Fault } from '@/sdk';
import { Button, Checkbox, Choice, Field, Form, IconButton, List, Notice, Page, Progress, Section, TextInput, Toolbar, View } from '@/ui';
import { useMode } from './Mode.tsx';
import type { Plan, Power as Look, Service } from './types.ts';

const open = (p?: Plan) => p && ['planned', 'blocked', 'going'].includes(p.state);

/** Restart or switch off the server (SVC-13): what runs, what would not come back, and the wait until it is there again. */
export function Power() {
  const t = useT('svc');
  const { setParams } = useWindow();
  const look = useWish<Look>('server.power.look', {}, { on: ['service.*', 'server.*', 'job.*'], keep: true, everyMs: 15_000 });
  const back = () => setParams({ power: undefined });
  const plan = look.data?.plan;
  const line = useConnection();
  const [left, setLeft] = useState(false); // the server has gone down while this page was open
  const going = plan?.state === 'going';
  useEffect(() => { if (going && line.phase === 'lost') setLeft(true); }, [going, line.phase]);
  useEffect(() => { if (left && line.phase === 'live') { setLeft(false); look.retry(); } }, [left, line.phase, look]);
  return (
    <Page toolbar={<Toolbar label={t('power.title')}><IconButton icon={ArrowLeft} label={t('back')} onClick={back} /><span className="min-w-0 truncate font-semibold">{t('power.title')}</span></Toolbar>}>
      {left ? <Away since={line.lostAt} off={plan?.action === 'off'} /> : (
        <View state={look} skeleton="text">
          {(d) => (
            <div className="mx-auto flex max-w-prose flex-col gap-6">
              {plan && <Planned plan={plan} />}
              <Inventory of={d} />
              {!open(plan) && <WayIn />}
              {!open(plan) && <Order look={d} />}
            </div>
          )}
        </View>
      )}
    </Page>
  );
}

/** The way through the provider, if the server does not come back (CLD-10). Nothing is said if it is prepared and tried. */
function WayIn() {
  const t = useT('svc');
  const may = useCan('cloud.read');
  const { data } = useWish<{ problem?: Fault; due: boolean }>('cloud.rescue.get', {}, { enabled: may });
  if (!data || (!data.problem && !data.due)) return null;
  return <Notice tone="info" title={t(data.problem ? 'power.rescueMissing' : 'power.rescueUntried')} action={{ label: t('power.rescue'), run: () => openApp('cloud', { tab: 'rescue' }) }}>{data.problem?.message ?? t('power.rescueWhat')}</Notice>;
}

/** The page waits and connects again by itself. */
function Away({ since, off }: { since: number | null; off?: boolean }) {
  const t = useT('svc');
  const [now, setNow] = useState(Date.now());
  useEffect(() => { const x = setInterval(() => setNow(Date.now()), 1000); return () => clearInterval(x); }, []);
  const gone = now - (since ?? now);
  return (
    <div className="mx-auto flex max-w-prose flex-col gap-4">
      {off ? <Notice tone="info" title={t('power.off')}>{t('power.offHow')}</Notice> : <Progress label={t('power.waiting')} step={t('power.waitingStep', { time: format.duration(Math.max(1000, gone)) })} />}
      {!off && gone > 300_000 && <Notice tone="danger" title={t('power.late')}>{t('power.lateBody')}</Notice>}
    </div>
  );
}

function Planned({ plan: p }: { plan: Plan }) {
  const t = useT('svc');
  const cancel = useAction<Record<string, never>, Plan>('server.power.cancel', { done: () => t('power.canceled'), invalidate: 'server.power.look' });
  if (open(p)) {
    return (
      <Notice tone="warning" title={t(p.action === 'off' ? 'power.plannedOff' : 'power.planned', { time: format.dateTime(p.at) })} action={{ label: t('power.cancel'), run: () => cancel.run({}) }}>
        <p>{t('power.by', { name: p.person })}{p.reason && ` ${p.reason}`}</p>
        {p.state === 'blocked' && p.waits && <p>{t('power.waits', { work: p.waits })}</p>}
        {p.state === 'going' && <p>{t('power.going')}</p>}
      </Notice>
    );
  }
  if (p.state === 'back') return <Notice tone={p.missing.length ? 'warning' : 'success'} title={t('power.back', { time: format.duration((p.took ?? 0) * 1000) })}>{p.missing.length > 0 ? t('power.backMissing', { names: p.missing.join(', ') }) : t('power.backAll')}</Notice>;
  if (p.state === 'failed' && p.error) return <Notice tone="danger" title={p.error.message}>{p.error.next}</Notice>;
  return null;
}

function Inventory({ of: d }: { of: Look }) {
  const t = useT('svc');
  return (
    <>
      {d.encrypted && <Notice tone="warning" title={t('power.encrypted')}>{t('power.encryptedBody')}</Notice>}
      {d.missing.length > 0 && (
        <Section title={t('power.missing', { count: d.missing.length })} description={t('power.missingBody')}>
          <List label={t('power.missing', { count: d.missing.length })} items={d.missing} itemKey={(s) => s.unit} render={(s) => <Return service={s} />} />
        </Section>
      )}
      <Section title={t('power.work')}>
        {d.work.length + d.hindrances.length === 0 ? <p className="text-soft">{t('power.workNone')}</p> : (
          <ul className="flex flex-col gap-1">
            {d.work.map((w, i) => <li key={i}>{w.title}{w.person && ` · ${w.person}`} <span className="text-soft">{t(w.blocks ? 'power.blocks' : 'power.cut')}</span></li>)}
            {d.hindrances.map((h) => <li key={h.who + h.why}>{h.who}: {h.why}</li>)}
          </ul>
        )}
      </Section>
      <Section title={t('power.people')}>
        {d.people.length === 0 ? <p className="text-soft">{t('power.peopleNone')}</p> : <ul>{d.people.map((p) => <li key={p.name}>{p.name} <span className="text-soft">{[p.signed && t('power.signed'), p.shells > 0 && t('power.shells', { count: p.shells })].filter(Boolean).join(', ')}</span></li>)}</ul>}
      </Section>
    </>
  );
}

function Return({ service: s }: { service: Service }) {
  const t = useT('svc');
  const set = useMode();
  return <span className="flex flex-wrap items-center justify-between gap-2"><span>{s.title || s.name}</span><Button small busy={set.busy} onClick={() => set.run({ unit: s.unit, mode: 'server' })}>{t('power.return')}</Button>{set.fault && <span role="alert">{set.fault.message}</span>}</span>;
}

function Order({ look: d }: { look: Look }) {
  const t = useT('svc');
  const [action, setAction] = useState<'restart' | 'off'>('restart');
  const [when, setWhen] = useState<'now' | 'at' | 'window'>('now');
  const [day, setDay] = useState('');
  const [time, setTime] = useState('03:00');
  const [reason, setReason] = useState('');
  const [wait, setWait] = useState(false);
  const order = useAction<Record<string, unknown>, Plan>('server.power.set', {
    faults: 'inline', invalidate: 'server.power.look', ask: () => ({ title: t(`power.${action}Ask`, { name: d.server }), body: t(`power.${action}Body`), verb: t(`power.${action}Verb`), keep: t('ask.keep') }),
  });
  const at = () => { const x = new Date(`${day}T${time}`); return Number.isNaN(x.getTime()) ? '' : x.toISOString(); };
  const busy = d.blocked && when === 'now';
  return (
    <Section title={t('power.order')}>
      <Form danger submit={t(`power.${action}Verb`)} busy={order.busy} fault={order.fault} disabledReason={busy && !wait ? d.blocked!.message : undefined}
        onSubmit={() => order.run({ server: d.server, action, when, ...(when === 'at' && { at: at() }), reason, ...(wait && { wait }) })}>
        <Choice label={t('power.action')} value={action} onChange={setAction} options={[{ value: 'restart', label: t('power.restart') }, { value: 'off', label: t('power.offLabel'), hint: t('power.offHow') }]} />
        <Choice label={t('power.when')} value={when} onChange={setWhen} options={[{ value: 'now', label: t('power.now'), hint: t('power.nowHint') }, { value: 'at', label: t('power.at') }, { value: 'window', label: t('power.window'), hint: format.dateTime(d.window) }]} />
        {when === 'at' && (
          <div className="flex flex-wrap gap-4">
            <Field label={t('power.day')} required check={() => (at() ? null : t('power.dayWrong'))}><TextInput type="date" value={day} onChange={setDay} /></Field>
            <Field label={t('power.time')} hint={t('power.timeHint')}><TextInput value={time} onChange={setTime} /></Field>
          </div>
        )}
        {d.blocked && <Notice tone="danger" title={d.blocked.message}>{d.blocked.next}{when === 'now' && <Checkbox checked={wait} onChange={setWait} label={t('power.wait')} />}</Notice>}
        <Field label={t('power.reason')} hint={t('power.reasonHint')}><TextInput value={reason} onChange={setReason} maxLength={300} /></Field>
      </Form>
    </Section>
  );
}
