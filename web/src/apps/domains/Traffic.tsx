import { ArrowRightLeft } from 'lucide-react';
import { useMemo } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Empty, Graph, List, Notice, Section, Segmented, Switch, Table, View, type Point } from '@/ui';
import type { Address, Page as Path, Period, Traffic } from './types.ts';
import { reads, useParams } from './work.tsx';

const periods = ['hour', 'day', 'week', 'month', 'quarter'] as const;

function useRecord(a: Address) {
  const t = useT('dom');
  return useAction<{ id: string; on: boolean }>('domains.record.set', {
    invalidate: [...reads, 'domains.traffic'], done: (_, i) => t(i.on ? 'traffic.nowOn' : 'traffic.nowOff', { name: a.shown }), undo: (_, i) => ({ action: 'domains.record.set', input: { ...i, on: !i.on } }),
  });
}

/** Is anybody there, and does it work for them? (DOM-12) */
export function TrafficPage({ a }: { a: Address }) {
  const t = useT('dom');
  const { p, set } = useParams();
  const period: Period = periods.find((x) => x === p.period) ?? 'day';
  const state = useWish<Traffic>('domains.traffic', { id: a.id, period }, { everyMs: 60_000, keep: true, on: 'route.*' });
  const record = useRecord(a);
  const may = can('domains.manage');
  const off = !a.record || state.fault?.code === 'DOM-12-E1';
  if (off) {
    const f = state.fault?.code === 'DOM-12-E1' ? state.fault : null;
    return <Empty title={f?.message ?? t('traffic.off')} body={t(may ? 'traffic.offBody' : 'traffic.offAsk')} action={may ? { label: t('traffic.turnOn'), run: () => record.run({ id: a.id, on: true }) } : undefined} />;
  }
  return (
    <>
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <Segmented<Period> label={t('traffic.period')} value={period} onChange={(v) => set({ period: v === 'day' ? undefined : v })} options={periods.map((value) => ({ value, label: t(`traffic.${value}`) }))} />
      </div>
      <View state={state} skeleton="cards">{(d) => (d.total.requests ? <Numbers d={d} /> : <Empty title={t('traffic.nobody')} body={t('traffic.nobodyBody')} />)}</View>
      {may && <div className="mt-8 max-w-xl"><Switch label={t('traffic.record')} hint={t('traffic.recordHint')} checked={a.record} onChange={(on) => void record.run({ id: a.id, on })} /></div>}
    </>
  );
}

function Tile({ label, value, hint }: { label: string; value: string; hint?: string }) {
  return <div className="min-w-0 rounded-md border border-line bg-raised p-3"><dt className="text-small text-soft">{label}</dt><dd><span className="block text-large font-semibold">{value}</span>{hint && <span className="block text-small text-soft">{hint}</span>}</dd></div>;
}

function Numbers({ d }: { d: Traffic }) {
  const t = useT('dom');
  const { set } = useParams();
  const lines = useMemo(() => {
    const of = (pick: (p: Traffic['points'][number]) => number | null) => d.points.map((p): Point => [Date.parse(p.at), pick(p)]);
    // Without a request there is no speed; a zero would claim a very fast one.
    const speed = (pick: (p: Traffic['points'][number]) => number) => of((p) => (p.people + p.robots > 0 ? pick(p) : null));
    return { people: of((p) => p.people), robots: of((p) => p.robots), failed: of((p) => p.failed), p50: speed((p) => p.p50), p95: speed((p) => p.p95) };
  }, [d.points]);
  const marks = useMemo(() => d.releases.map((r) => ({ at: Date.parse(r.at), label: t('traffic.release', { name: display(r.name) }) })), [d.releases, t]);
  const from = Date.parse(d.from);
  const number = (v: number) => format.number(v, v < 10 && v % 1 ? 1 : 0);
  const share = d.total.requests ? d.total.failed / d.total.requests : 0;
  const may = can('domains.manage');
  return (
    <div className="flex flex-col gap-8">
      {d.shield && <Notice title={t('traffic.shield', { name: display(d.shield) })}>{t('traffic.shieldBody')}</Notice>}
      <dl className="grid grid-cols-[repeat(auto-fit,minmax(9.5rem,1fr))] gap-3">
        <Tile label={t('traffic.requests')} value={format.number(d.total.requests)} hint={t('traffic.sent', { size: format.bytes(d.total.bytes) })} />
        <Tile label={t('traffic.people')} value={format.number(d.total.people)} hint={t('traffic.robotsToo', { count: d.total.robots })} />
        {d.visitors !== 'none' && <Tile label={t('traffic.visitors')} value={format.number(d.total.visitors)} hint={t('traffic.visitorsHint')} />}
        <Tile label={t('traffic.failed')} value={format.number(d.total.failed)} hint={t('traffic.share', { share: format.percent(share, share > 0 && share < 0.1 ? 1 : 0) })} />
        <Tile label={t('traffic.p50')} value={format.duration(d.total.p50)} hint={t('traffic.p95Hint', { time: format.duration(d.total.p95) })} />
      </dl>
      <div className="flex flex-col gap-6">
        <div><Graph label={t('traffic.graph')} height={200} from={from} min={0} series={[{ id: 'people', name: t('traffic.people'), points: lines.people }, { id: 'robots', name: t('traffic.robots'), points: lines.robots }]} value={number} marks={marks} /><p className="mt-1 text-small text-soft">{t('traffic.estimate')}</p></div>
        <Graph label={t('traffic.failedGraph')} height={120} from={from} min={0} area series={[{ id: 'failed', name: t('traffic.failed'), points: lines.failed }]} value={number} marks={marks} />
        <div><Graph label={t('traffic.speedGraph')} height={160} from={from} min={0} series={[{ id: 'p50', name: t('traffic.half'), points: lines.p50 }, { id: 'p95', name: t('traffic.most'), points: lines.p95 }]} value={format.duration} marks={marks} />
          {marks.length > 0 && <p className="mt-1 text-small text-soft">{t('traffic.marks', { count: marks.length })}</p>}</div>
      </div>
      <Paths title={t('traffic.pages')} empty={t('traffic.none')} list={d.pages} last={{ header: t('traffic.requests'), value: (x) => x.count, show: (x) => format.number(x.count) }} />
      <Paths title={t('traffic.slow')} empty={t('traffic.noSlow')} list={d.slow} last={{ header: t('traffic.mean'), value: (x) => x.meanMs, show: (x) => format.duration(x.meanMs) }} />
      <Section title={t('missing.title')} description={t('missing.body')}>
        {d.missing.length ? (
          <List label={t('missing.title')} items={d.missing.slice(0, 20)} itemKey={(x) => x.path} render={(x) => (
            <div className="flex flex-wrap items-center justify-between gap-2"><span className="min-w-0 font-mono [overflow-wrap:anywhere]">{x.path ? display(x.path) : t('traffic.others')}</span>
              <span className="flex items-center gap-3"><span className="text-soft">{t('missing.times', { count: x.missing })}</span>{may && x.path && <Button small icon={ArrowRightLeft} aria-label={t('missing.redirectName', { path: x.path })} onClick={() => set({ part: 'redirects', from: x.path })}>{t('missing.redirect')}</Button>}</span></div>
          )} />
        ) : <p className="text-soft">{t('missing.none')}</p>}
      </Section>
      <Section title={t('traffic.origins')} description={t('traffic.originsBody')}>
        {d.origins.length ? <List label={t('traffic.origins')} items={d.origins.slice(0, 20)} itemKey={(x) => x.host} render={(x) => <div className="flex justify-between gap-3"><span className="min-w-0 [overflow-wrap:anywhere]">{display(x.host) || t('traffic.others')}</span><span className="tabular-nums">{format.number(x.count)}</span></div>} /> : <p className="text-soft">{t('traffic.noOrigins')}</p>}
      </Section>
    </div>
  );
}

function Paths({ title, empty, list, last }: { title: string; empty: string; list: Path[]; last: { header: string; value: (p: Path) => number; show: (p: Path) => string } }) {
  const t = useT('dom');
  return (
    <Section title={title}>
      {list.length ? (
        <div style={{ height: `${Math.min(list.length, 8) * 2.25 + 5}rem` }}>
          <Table<Path> label={title} rows={list} rowKey={(x) => x.path} fileName={false} columns={[
            { id: 'path', header: t('traffic.page'), value: (x) => x.path, cell: (x) => (x.path ? display(x.path) : t('traffic.others')), mono: true },
            { id: 'last', header: last.header, value: last.value, cell: last.show, width: 130, align: 'end' },
            { id: 'failed', header: t('traffic.failed'), value: (x) => x.failed, cell: (x) => format.number(x.failed), width: 130, align: 'end', hideBelow: 480 },
          ]} />
        </div>
      ) : <p className="text-soft">{empty}</p>}
    </Section>
  );
}
