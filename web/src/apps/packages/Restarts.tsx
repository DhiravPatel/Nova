import { RotateCw } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openObject, useAction, useCan, useJob, useWindow, useWish, type Fault, type Job } from '@/sdk';
import { Badge, Button, CodeBlock, Dialog, FaultNotice, JobProgress, KeyValue, Notice, Page, Segmented, State, Table, Toolbar, View, type Column } from '@/ui';
import { has, openService, short, useShop } from './shop.tsx';
import type { Renewed, Restarts as All, Stale } from './types.ts';

const kinds = ['all', 'services', 'containers', 'server'] as const;
type Kind = (typeof kinds)[number];

/** PKG-06: what still runs with files that were replaced. */
export function Restarts() {
  const t = useT('packages');
  const { stop } = useShop();
  const { params, setParams } = useWindow();
  const show: Kind = kinds.includes(params.what as Kind) ? (params.what as Kind) : 'all';
  const state = useWish<All>('packages.restarts', { show }, { on: ['restart.*', 'update.finished', 'service.*', 'job.*'], keep: true });
  const [chosen, setChosen] = useState<string[]>([]);
  const [one, setOne] = useState<Stale | null>(null);
  const [job, setJob] = useState<Job | null>(null);
  const renew = useAction<{ units: string[] }, Job>('packages.renew', {
    ask: (i) => ({ title: t('renew.ask', { count: i.units.length, name: short(i.units[0]!) }), body: t('renew.body'), verb: t('renew.verb', { count: i.units.length, name: short(i.units[0]!) }), keep: t('renew.keep') }),
    onDone: (j) => { setChosen([]); setJob(j); },
  });
  const may = can('services.control');
  const key = (s: Stale) => `${s.kind} ${s.uid ?? 0} ${s.name}`;
  const free = (state.data?.list ?? []).filter((s) => s.kind === 'service' && s.alone);
  const picked = free.filter((s) => chosen.includes(key(s)));
  const go = (l: Stale[]) => void renew.run({ units: l.map((s) => s.name) });
  const way = (s: Stale) => (s.alone ? 'alone' : s.problem ? 'server' : s.vital ? 'vital' : s.kind);
  const columns: Column<Stale>[] = [
    { id: 'name', header: t('restarts.name'), value: (s) => s.title || s.name, cell: (s) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{s.title || short(s.name)}</span>{s.projectName && <Badge>{s.projectName}</Badge>}{s.seen && <Badge tone="warning">{t('restarts.seen')}</Badge>}</span> },
    { id: 'way', header: t('restarts.way'), value: (s) => t(`way.${way(s)}`), width: 250 },
    { id: 'reason', header: t('restarts.reason'), value: (s) => t('restarts.files', { count: s.count }), width: 170, hideBelow: 640 },
  ];
  return (
    <Page toolbar={
      <Toolbar label={t('tab.restarts')}>
        <Segmented label={t('restarts.show')} value={show} onChange={(v) => { setChosen([]); setParams({ what: v === 'all' ? undefined : v }); }} options={kinds.map((k) => ({ value: k, label: t(`restarts.kind.${k}`) }))} />
        <Toolbar.Space />
        {may && free.length > 0 && <Button icon={RotateCw} variant="primary" busy={renew.busy} disabledReason={stop} onClick={() => go(picked.length ? picked : free)}>{t(picked.length ? 'renew.chosen' : 'renew.all', { count: picked.length || free.length })}</Button>}
      </Toolbar>
    }>
      <div className="flex h-full min-h-0 flex-col">
        {(job || state.data?.server || state.data?.patched) && (
          <div className="flex max-h-1/2 shrink-0 flex-col gap-2 overflow-auto p-(--pad)">
            {job && <Renewing key={job.id} first={job} onClose={() => setJob(null)} />}
            {state.data?.server && <Server r={state.data} />}
            {state.data?.patched && <Notice title={t('restarts.patched')}>{state.data.patched}</Notice>}
          </div>
        )}
        <div className="min-h-0 flex-1">
          <View state={state} isEmpty={(r) => r.list.length === 0} empty={{ title: t(state.data?.server ? 'restarts.onlyServer' : 'restarts.none'), body: t('restarts.noneBody'), icon: RotateCw }}>
            {(r) => <Table label={t('tab.restarts')} rows={r.list} rowKey={key} columns={columns} sortedByServer scope={show} selectable={may} selection={chosen} onSelection={setChosen} onOpen={setOne} summary={t('restarts.order', { count: r.list.length })} />}
          </View>
        </div>
      </div>
      {one && <One s={one} onClose={() => setOne(null)} go={may && one.kind === 'service' && one.alone && !stop ? () => { go([one]); setOne(null); } : undefined} />}
    </Page>
  );
}

/** What the restart of the server needs to know here; the rest stands in Services (SVC-13). */
interface Power { server: string; window: string; blocked?: Fault; plan?: { at: string; state: string; action: string } }

/** PKG-06-E1: the machine itself, with a restart that can be planned for a quiet hour. */
function Server({ r }: { r: All }) {
  const t = useT('packages');
  const may = useCan('server.power');
  return (
    <Notice tone="warning" title={t('server.title')}>
      <div className="flex flex-col gap-1">
        {r.installed && r.installed !== r.kernel && <p>{t('server.kernel', { from: r.kernel, to: r.installed })}</p>}
        {r.for.length > 0 && <p>{t('server.for', { names: r.for.slice(0, 8).join(', ') })}</p>}
        {r.since && <p>{t('server.since', { date: format.date(r.since) })}</p>}
        {may ? <Planned /> : <p>{t('server.ask')}</p>}
      </div>
    </Notice>
  );
}

function Planned() {
  const t = useT('packages');
  const state = useWish<Power>('server.power.look', {}, { on: ['server.*', 'job.*'] });
  const p = state.data;
  const at = p ? format.dateTime(p.window) : '';
  const set = useAction<Record<string, unknown>>('server.power.set', {
    faults: 'inline', invalidate: 'server.power.look',
    ask: () => ({ title: t('server.planAsk', { at }), body: t('server.planBody'), verb: t('server.planVerb'), keep: t('server.planKeep') }),
  });
  const cancel = useAction<Record<string, never>>('server.power.cancel', { faults: 'inline', invalidate: 'server.power.look' });
  const fault = set.fault ?? cancel.fault;
  const planned = p?.plan && ['planned', 'blocked', 'going'].includes(p.plan.state) ? p.plan : undefined;
  return (
    <>
      {state.fault && !p && <><p>{t('server.how')}</p><CodeBlock label={t('server.command')} text="sudo systemctl reboot" /></>}
      {planned && <p className="font-semibold">{t('server.planned', { action: planned.action, at: format.dateTime(planned.at) })}</p>}
      {fault && <FaultNotice fault={fault} />}
      {p && <div>{planned
        ? planned.state !== 'going' && <Button small busy={cancel.busy} onClick={() => void cancel.run({})}>{t('server.cancel')}</Button>
        : <Button small icon={RotateCw} busy={set.busy} onClick={() => void set.run({ server: p.server, action: 'restart', when: 'window', reason: t('server.reason'), wait: true })}>{t('server.plan', { at })}</Button>}</div>}
    </>
  );
}

function Renewing({ first, onClose }: { first: Job; onClose: () => void }) {
  const t = useT('packages');
  const job = useJob(first.id) ?? first;
  const r = job.result as Renewed | undefined;
  if (job.error) {
    const unit = String(job.error.data?.['unit'] ?? '');
    return (
      <Notice tone="danger" title={job.error.message} onClose={onClose} action={unit && has('services') ? { label: t('log.open'), run: () => openService(unit, 'log') } : undefined}>
        <p>{job.error.next}</p>{!!r?.left.length && <p>{t('renew.left', { names: r.left.map(short).join(', ') })}</p>}
      </Notice>
    );
  }
  return job.state === 'succeeded' ? <Notice tone="success" title={t('renew.done', { count: r?.restarted.length ?? 0 })} onClose={onClose} /> : <JobProgress job={job} />;
}

function One({ s, go, onClose }: { s: Stale; go?: () => void; onClose: () => void }) {
  const t = useT('packages');
  const services = (s.kind === 'service' || s.kind === 'personal') && has('services');
  return (
    <Dialog open onClose={onClose} title={s.title || short(s.name)} footer={
      <>
        <Button onClick={onClose}>{t('close')}</Button>
        {s.kind === 'container' && has('containers') && <Button onClick={() => openObject({ kind: 'container', id: s.name, name: s.title })}>{t('restarts.container')}</Button>}
        {services && <Button onClick={() => openService(s.name)}>{t('restarts.service')}</Button>}
        {go && <Button variant="primary" icon={RotateCw} onClick={go}>{t('renew.verb', { count: 1, name: short(s.name) })}</Button>}
      </>
    }>
      <div className="flex flex-col gap-3">
        {s.problem ? <Notice tone="warning" title={s.problem.message}>{s.problem.next}</Notice> : <State tone="info">{t(`wayLong.${s.alone ? 'alone' : s.vital ? 'vital' : s.kind}`, { account: s.account ?? '' })}</State>}
        <KeyValue items={[{ label: t('restarts.programs'), value: s.programs.join(', ') || '–' }, { label: t('restarts.reason'), value: t('restarts.files', { count: s.count }) }]} />
        {s.files.length > 0 && <ul className="font-mono text-small [overflow-wrap:anywhere]">{s.files.map((f) => <li key={f}>{f}</li>)}</ul>}
      </div>
    </Dialog>
  );
}
