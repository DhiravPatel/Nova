import { useEffect, useState } from 'react';
import { ExternalLink } from 'lucide-react';
import { useT } from '@/i18n';
import { format, openApp, saveText, useAction, useMe, useWindow, useWish, type Ask } from '@/sdk';
import { Button, Code, Disclosure, FaultNotice, KeyValue, Notice, Progress, Section, State, View } from '@/ui';
import { Change } from './Change.tsx';
import type { Profile, Reach as Data } from './types.ts';

type None = Record<string, never>;
const read = 'ins.reach.get';

/** How the browser reaches NOVA besides the tunnel (INS-06, 08, 09, 10). */
export default function Reach() {
  const [open, setOpen] = useState(false);
  const state = useWish<Data>(read, {}, { on: ['connection.*', 'certificate.*', 'identity.*'], everyMs: open ? 2000 : 15_000 });
  const busy = !!state.data?.opening;
  useEffect(() => setOpen(busy), [busy]);
  return <View state={state} skeleton="cards">{(d) => <Ways d={d} />}</View>;
}

function Ways({ d }: { d: Data }) {
  const t = useT('ins');
  const [choosing, setChoosing] = useState(false);
  const tunnel = useAction<{ sure: boolean }, Data>('ins.reach.tunnel', {
    invalidate: read, done: () => t('reach.tunnelDone'),
    ask: (i): Ask => ({ title: t('reach.tunnelAsk'), body: t(i.sure ? 'reach.tunnelSure' : 'reach.tunnelBody'), verb: t('reach.tunnelGo'), keep: t('reach.leave') }),
  });
  const last = d.history[0];
  return (
    <>
      <Section title={t('reach.title')} description={t('reach.body')}>
        <div className="flex flex-col gap-3">
          {d.active ? <Present d={d} p={d.active} /> : <State tone="success">{t('reach.onlyTunnel')}</State>}
          {d.kept.map((p) => <Kept key={p.id} p={p} d={d} />)}
          {d.opening ? <Opening d={d} p={d.opening} /> : last?.state === 'failed' && last.problem && <Failed p={last} />}
          {d.authority && <Trust a={d.authority} own={(d.opening ?? d.active)?.source === 'own'} />}
          {!d.opening && !choosing && (
            <div className="flex flex-wrap gap-2">
              <Button variant={d.active ? undefined : 'primary'} onClick={() => setChoosing(true)}>{t(d.active ? 'reach.change' : 'reach.choose')}</Button>
              {d.active && <Button variant="danger" busy={tunnel.busy} onClick={() => void tunnel.run({ sure: d.now === 'public' })}>{t('reach.tunnelGo')}</Button>}
            </div>
          )}
        </div>
      </Section>
      {!d.opening && choosing && <Change d={d} onClose={() => setChoosing(false)} />}
      {d.history.length > 0 && !choosing && !d.opening && <Past list={d.history} />}
    </>
  );
}

const visitors = (p: Profile, t: ReturnType<typeof useT>) => (p.mode === 'private' && p.who !== 'list' ? t('reach.visitors.card', { card: p.card ?? '' }) : p.who === 'list' ? p.allow.join(', ') : t(`reach.visitors.${p.who}`));

function Facts({ p }: { p: Profile }) {
  const t = useT('ins');
  return (
    <KeyValue items={[
      { label: t('reach.address'), value: <Code>{p.origin}</Code>, copy: p.origin },
      { label: t('reach.mode'), value: t(`reach.modes.${p.mode}`) },
      { label: t('reach.who'), value: visitors(p, t) },
      ...(p.ends ? [{ label: t('reach.certificate'), value: t('reach.until', { time: format.dateTime(p.ends) }) }] : []),
      ...(p.fingerprint ? [{ label: t('reach.fingerprint'), value: <Code>{p.fingerprint}</Code>, copy: p.fingerprint }] : []),
    ]} />
  );
}

function Present({ d, p }: { d: Data; p: Profile }) {
  const t = useT('ins');
  return (
    <>
      <State tone={p.problem ? 'warning' : 'success'}>{t(d.here === p.id ? 'reach.hereNow' : 'reach.activeNow')}</State>
      {p.problem && <Notice tone="warning" title={p.problem.message}>{t('reach.waits')}</Notice>}
      <Facts p={p} />
      <p className="text-small text-soft">{t('reach.previews')}</p>
    </>
  );
}

function Kept({ p, d }: { p: Profile; d: Data }) {
  const t = useT('ins');
  const missing = d.move?.people.filter((x) => x.state !== 'ready').map((x) => x.name) ?? [];
  const close = useAction<{ id: string; address: string; anyway: boolean }>('ins.reach.close', {
    invalidate: read, done: () => t('reach.closed', { address: p.origin }),
    ask: () => ({ title: t('reach.closeAsk', { address: p.origin }), body: missing.length ? t('reach.closeMissing', { count: missing.length, names: missing.join(', ') }) : t('reach.closeBody'), verb: t('reach.close'), keep: t('reach.leave') }),
  });
  return (
    <Notice title={t('reach.kept', { address: p.origin })} action={d.here === p.id ? undefined : { label: t('reach.close'), run: () => void close.run({ id: p.id, address: p.origin, anyway: missing.length > 0 }) }}>
      {missing.length ? t('reach.keptMissing', { count: missing.length, names: missing.join(', ') }) : t('reach.keptBody')}
    </Notice>
  );
}

/** Seconds until the trial ends, counted here between two answers. */
function useLeft(left: number): number {
  const [now, setNow] = useState({ left, at: Date.now() });
  const [, tick] = useState(0);
  useEffect(() => setNow({ left, at: Date.now() }), [left]);
  useEffect(() => { const i = setInterval(() => tick((n) => n + 1), 1000); return () => clearInterval(i); }, []);
  return Math.max(0, Math.round(now.left - (Date.now() - now.at) / 1000));
}

function Opening({ d, p }: { d: Data; p: Profile }) {
  const t = useT('ins');
  const stop = useAction<None>('ins.reach.stop', { invalidate: read, done: () => t('reach.stopped') });
  const attempt = useAction<None>('ins.reach.try', { invalidate: read });
  const list = Array.isArray(p.problem?.data?.['is']) ? (p.problem.data['is'] as string[]).join(', ') : '';
  const value = typeof p.problem?.data?.['value'] === 'string' ? p.problem.data['value'] : '';
  const again = typeof p.problem?.data?.['again'] === 'string' ? p.problem.data['again'] : '';
  return (
    <div className="flex flex-col gap-3">
      <h3 className="font-semibold [overflow-wrap:anywhere]">{t('reach.opens', { address: p.origin })}</h3>
      {p.state === 'preparing' && (
        <>
          {p.problem ? (
            <Notice tone="warning" title={p.problem.message}>
              <p>{p.problem.next}</p>
              {list && value && <KeyValue items={[{ label: t('reach.expected'), value: <Code>{value}</Code>, copy: value }, { label: t('reach.actual'), value: <Code>{list}</Code> }]} />}
              {again && <p>{t('reach.again', { time: format.dateTime(again) })}</p>}
            </Notice>
          ) : <Progress label={t('reach.preparing')} step={t('reach.preparing')} />}
          <p className="text-soft">{t('reach.preparingBody')}</p>
        </>
      )}
      {p.state === 'ready' && (
        <>
          <p>{t('reach.ready')}</p>
          <div><Button variant="primary" busy={attempt.busy} onClick={() => void attempt.run({})}>{t('reach.try')}</Button></div>
        </>
      )}
      {p.state === 'trying' && <Trial d={d} p={p} />}
      <div><Button busy={stop.busy} onClick={() => void stop.run({})}>{t('reach.stop')}</Button></div>
    </div>
  );
}

function Trial({ d, p }: { d: Data; p: Profile }) {
  const t = useT('ins');
  const me = useMe();
  const left = useLeft(d.left ?? 0);
  const confirm = useAction<None>('ins.reach.confirm', { invalidate: read, done: () => t('reach.confirmed', { address: p.origin }) });
  const link = useAction<None, { url: string }>('iam.move.mine', { onDone: (l) => window.open(l.url, '_blank', 'noopener') });
  const waits = d.move?.people.some((x) => x.id === me.person.id && x.state !== 'ready');
  const clock = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`;
  return (
    <>
      <Progress label={t('reach.left', { time: clock })} done={left} total={120} step={t('reach.left', { time: clock })} />
      {d.here === p.id ? (
        <Notice tone="success" title={t('reach.works')} action={{ label: t('reach.confirm'), run: () => void confirm.run({}) }}>{t('reach.worksBody')}</Notice>
      ) : (
        <>
          <ol className="list-decimal ps-5">
            {waits && <li>{t('reach.stepRegister')}</li>}
            <li>{t('reach.stepOpen')}</li>
            <li>{t('reach.stepConfirm')}</li>
          </ol>
          <div className="flex flex-wrap gap-2">
            {waits && <Button variant="primary" busy={link.busy} onClick={() => void link.run({})}>{t('reach.register')}</Button>}
            <Button icon={ExternalLink} variant={waits ? undefined : 'primary'} onClick={() => window.open(`${p.origin}/#/welcome?tab=connection`, '_blank', 'noopener')}>{t('reach.open')}</Button>
          </div>
        </>
      )}
      <p className="text-small text-soft">{t('reach.otherwise')}</p>
    </>
  );
}

function Failed({ p }: { p: Profile }) {
  const t = useT('ins');
  const { setParams } = useWindow();
  const text = (k: string) => (typeof p.problem?.data?.[k] === 'string' ? (p.problem.data[k] as string) : '');
  return (
    <Notice tone="warning" title={p.problem!.message} action={{ label: t('reach.doctor'), run: () => setParams({ tab: 'doctor' }) }}>
      <p>{p.origin}</p>
      {text('cause') ? <><p>{text('cause')}</p><p>{text('rule')}</p></> : <p>{p.seen ? t('reach.seen') : p.problem!.code === 'INS-06-E1' ? t('reach.unseen') : p.problem!.next}</p>}
    </Notice>
  );
}

function Trust({ a, own }: { a: NonNullable<Data['authority']>; own: boolean }) {
  const t = useT('ins');
  return (
    <Disclosure title={t('reach.trust')}>
      <p>{t(own ? 'reach.trustOwn' : 'reach.trustSelf')}</p>
      <ul className="my-2 list-disc ps-5">{['windows', 'macos', 'linux', 'phone'].map((x) => <li key={x}>{t(`reach.trustOn.${x}`)}</li>)}</ul>
      <KeyValue items={[{ label: t('reach.fingerprint'), value: <Code>{a.fingerprint}</Code>, copy: a.fingerprint }, { label: t('reach.certificate'), value: t('reach.until', { time: format.dateTime(a.ends) }) }]} />
      <div className="mt-2"><Button onClick={() => saveText('nova-certificate.crt', a.pem, 'application/x-x509-ca-cert')}>{t('reach.download')}</Button></div>
    </Disclosure>
  );
}

function Past({ list }: { list: Profile[] }) {
  const t = useT('ins');
  const restore = useAction<{ id: string; address: string }>('ins.reach.restore', {
    invalidate: read,
    ask: (i) => ({ title: t('reach.restoreAsk', { address: i.address }), body: t('reach.askBody'), verb: t('reach.restore'), keep: t('reach.leave') }),
  });
  return (
    <Disclosure title={t('reach.history', { count: list.length })}>
      <p className="text-soft">{t('reach.historyBody')}</p>
      {restore.fault && <FaultNotice fault={restore.fault} />}
      <ul className="flex flex-col divide-y divide-line">
        {list.map((p) => (
          <li key={p.id} className="flex flex-wrap items-center justify-between gap-2 py-2">
            <span className="min-w-0"><span className="font-mono [overflow-wrap:anywhere]">{p.origin}</span><span className="block text-small text-soft">{t(p.state === 'failed' ? 'reach.pastFailed' : 'reach.past', { mode: t(`reach.modes.${p.mode}`), by: p.by, time: format.dateTime(p.endedAt ?? p.at) })}</span></span>
            <Button small busy={restore.busy} onClick={() => void restore.run({ id: p.id, address: p.origin })}>{t('reach.restore')}{' '}<span className="sr-only">{p.origin}</span></Button>
          </li>
        ))}
      </ul>
    </Disclosure>
  );
}

/** Opens the app that helps with a requirement. */
export function helper(id: string, t: ReturnType<typeof useT>, port: number) {
  if (id === 'server' || id === 'name') return { label: t('reach.openDomains'), run: () => openApp('domains') };
  if (id === 'firewall') return { label: t('reach.openFirewall'), run: () => openApp('security', { section: 'firewall', port }) };
  return undefined;
}
