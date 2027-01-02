import { CircleArrowUp, HeartPulse, RefreshCw } from 'lucide-react';
import { useEffect, useRef } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useAction, useJobs, useWindow, useWish, type Job } from '@/sdk';
import { Badge, Button, FileButton, JobProgress, KeyValue, Notice, Page, Section, State, Tabs, Time, Toolbar, View, type Tone } from '@/ui';
import { Earlier } from './Earlier.tsx';
import { Channels } from './Channels.tsx';
import { Health } from './Health.tsx';
import type { Exchange, Note, SecurityNotice, Status, Version } from './types.ts';

const over = (u?: Exchange) => !u || ['kept', 'returned', 'failed'].includes(u.phase);
const urgency: Record<SecurityNotice['urgency'], Tone> = { critical: 'danger', high: 'danger', medium: 'warning', low: 'neutral' };
/** What changes behaviour stands before what is new. */
const order: Note['kind'][] = ['changed', 'security', 'fixed', 'new'];

export default function App() {
  const t = useT('updates');
  const { params, setParams } = useWindow();
  if (!can('server.settings')) return <Versions />;
  const tab = params.tab === 'health' ? 'health' : 'versions';
  return (
    <Tabs label={t('app.title')} value={tab} onChange={(v) => setParams({ tab: v })} tabs={[
      { id: 'versions', label: t('tab.versions'), icon: CircleArrowUp },
      { id: 'health', label: t('tab.health'), icon: HeartPulse },
    ]}>
      {tab === 'health' ? <Health /> : <Versions />}
    </Tabs>
  );
}

function Versions() {
  const t = useT('updates');
  const win = useWindow();
  const status = useWish<Status>('upd.status', {}, { on: ['update.*', 'nova.*', 'job.*'] });
  const check = useAction<Record<string, never>, Status>('upd.check', { invalidate: 'upd.status', faults: 'inline' });
  const running = [...useJobs().values()].find((j) => j.kind === 'upd.install' && !j.endedAt);
  const { run } = check;
  const wanted = win.params.check;
  const { setParams } = win;
  useEffect(() => {
    if (!wanted) return;
    setParams({ check: undefined });
    void run({});
  }, [wanted, run, setParams]);
  return (
    <Page padded toolbar={
      <Toolbar label={t('app.title')}>
        <Button icon={RefreshCw} busy={check.busy} onClick={() => void run({})}>{t('check')}</Button>
      </Toolbar>
    }>
      <View state={status} skeleton="text">{(s) => <About s={s} job={running} asked={!!check.fault} notice={typeof win.params.notice === 'string' ? win.params.notice : undefined} />}</View>
    </Page>
  );
}

function About({ s, job, asked, notice }: { s: Status; job?: Job; asked: boolean; notice?: string }) {
  const t = useT('updates');
  const busy = !!job || !over(s.update);
  return (
    <>
      <div className="mb-6 flex flex-col gap-3 empty:hidden">
        {s.unsupported && <Notice tone="danger" title={t('unsupported', { version: s.version })}>{t('unsupportedBody', { date: format.date(s.supportedUntil ?? '') })}</Notice>}
        {s.supportEnds && <Notice tone="warning" title={t('endsSoon', { version: s.version, date: format.date(s.supportedUntil ?? '') })}>{t('endsSoonBody')}</Notice>}
        {s.paused && !busy && <Paused />}
        {(s.problem || asked) && <Unreachable s={s} />}
        {!s.updates && <Notice tone="warning" title={t('noKey')}>{t('noKeyBody')}</Notice>}
        {job && <JobProgress job={job} />}
        {!busy && s.update && <Result u={s.update} />}
        <Endings />
      </div>
      {s.notices.length > 0 && (
        <Section title={t('holes.title')}>
          <ul className="flex flex-col gap-3">{s.notices.map((n) => <Hole key={n.id} n={n} first={n.id === notice} />)}</ul>
        </Section>
      )}
      <Section title={t('new.title')}>
        {s.offer ? <Offer v={s.offer} from={s.version} busy={busy} /> : <State tone={s.checkedAt ? 'success' : 'off'}>{t(s.checkedAt ? 'newest' : 'neverChecked')}</State>}
      </Section>
      <Section title={t('about')}>
        <KeyValue items={[
          { label: t('version'), value: s.version, copy: s.version },
          { label: t('checked'), value: s.checkedAt ? <Time at={s.checkedAt} /> : t('never') },
          ...(s.supportedUntil ? [{ label: t('supported'), value: format.date(s.supportedUntil) }] : []),
        ]} />
      </Section>
      <Channels />
      {s.earlier.length > 0 && <Earlier list={s.earlier} busy={busy} />}
    </>
  );
}

/** Programs that use something that ends, before an update takes it away (API-07). */
function Endings() {
  const t = useT('updates');
  const uses = useWish<{ token: string; name: string; state: string }[]>('api.uses.list');
  const names = [...new Map((uses.data ?? []).filter((u) => u.state === 'ending').map((u) => [u.token, u.name])).values()];
  if (!names.length) return null;
  return <Notice tone="warning" title={t('endings.title', { count: names.length })} action={{ label: t('endings.look'), run: () => openApp('interface', { tab: 'uses' }) }}>{t('endings.body', { names: format.list(names.slice(0, 5)) })}</Notice>;
}

/** After going back, a person decides when NOVA may update itself again (UPD-07). */
function Paused() {
  const t = useT('updates');
  const on = useAction<Record<string, never>>('upd.go-on', { done: () => t('paused.done'), invalidate: 'upd.status' });
  return <Notice tone="info" title={t('paused.title')} action={{ label: t('paused.go'), run: () => on.run({}) }}>{t('paused.body')}</Notice>;
}

/** UPD-01-E1: the list cannot be fetched; a file is offered instead. */
function Unreachable({ s }: { s: Status }) {
  const t = useT('updates');
  const up = useAction<{ what: string; content: string }>('upd.upload-list', { done: () => t('list.done'), invalidate: 'upd.status' });
  return (
    <Notice tone="warning" title={s.problem || t('list.unreachable')}>
      <p>{t('list.body')}</p>
      {s.detail && <p className="text-small">{s.detail}</p>}
      <div className="mt-2 flex flex-wrap gap-2">
        {(['versions', 'notices'] as const).map((what) => (
          <FileButton key={what} accept=".json" onFiles={(f) => void f[0]?.text().then((content) => up.run({ what, content }))}>{t(`list.${what}`)}</FileButton>
        ))}
      </div>
    </Notice>
  );
}

function Offer({ v, from, busy }: { v: Version; from: string; busy: boolean }) {
  const t = useT('updates');
  const install = useAction<{ version: string }>('upd.install', {
    ask: (i) => ({ title: t('install.ask', { version: i.version }), body: t('install.body', { from }), verb: t('install.verb', { version: i.version }), keep: t('install.keep', { from }) }),
  });
  const notes = v.notes ?? [];
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-semibold">{t('new.version', { version: v.version })}</span>
        {v.security && <Badge tone={v.critical ? 'danger' : 'warning'}>{t(v.critical ? 'new.critical' : 'new.security')}</Badge>}
        <span className="text-soft"><Time at={v.date} /></span>
      </div>
      {order.filter((k) => notes.some((n) => n.kind === k)).map((k) => (
        <div key={k}>
          <h3 className="font-semibold">{t(`notes.${k}`)}</h3>
          <ul className="list-disc pl-5">{notes.filter((n) => n.kind === k).map((n) => <li key={n.text}>{n.text}</li>)}</ul>
        </div>
      ))}
      <div>
        <Button variant="primary" icon={CircleArrowUp} busy={install.busy} disabledReason={busy ? t('busy') : undefined} onClick={() => void install.run({ version: v.version })}>
          {t('install.verb', { version: v.version })}
        </Button>
      </div>
    </div>
  );
}

function Hole({ n, first }: { n: SecurityNotice; first: boolean }) {
  const t = useT('updates');
  const lift = useAction<{ id: string }>('upd.lift', { done: () => t('holes.opened'), invalidate: 'upd.status' });
  const at = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (first) at.current?.scrollIntoView({ block: 'nearest' });
  }, [first]);
  return (
    <li ref={at} className="flex flex-col gap-1 rounded-md border border-line p-3">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="font-semibold">{n.title}</h3>
        {n.concerned ? <Badge tone={urgency[n.urgency]}>{t(`holes.urgency.${n.urgency}`)}</Badge> : <Badge tone="success">{t('holes.safe')}</Badge>}
        <span className="text-small text-soft"><Time at={n.date} /></span>
      </div>
      <p className="max-w-prose">{n.text}</p>
      <p className="max-w-prose text-soft">{n.why}</p>
      {n.closed && (
        <div className="mt-1 flex flex-wrap items-center gap-3">
          <p className="font-semibold">{n.message}</p>
          <Button small busy={lift.busy} onClick={() => void lift.run({ id: n.id })}>{t('holes.open')}</Button>
        </div>
      )}
      {n.lifted && <p className="text-soft">{t('holes.lifted')}</p>}
    </li>
  );
}

function Result({ u }: { u: Exchange }) {
  const t = useT('updates');
  if (u.phase === 'kept') return <Notice tone="success" title={t(u.back ? 'result.back' : 'result.kept', { version: u.to })}>{t('result.at', { time: format.dateTime(u.changed) })}</Notice>;
  return (
    <Notice tone="danger" title={t(u.phase === 'returned' ? 'result.returned' : 'result.failed', { from: u.from, to: u.to })}>
      {u.reason && <p>{u.reason}</p>}
      <p>{t('result.at', { time: format.dateTime(u.changed) })}</p>
    </Notice>
  );
}
