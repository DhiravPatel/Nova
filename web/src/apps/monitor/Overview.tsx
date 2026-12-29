import { CircleAlert, CircleCheck, Clock, Pause, Play, TriangleAlert, type LucideIcon } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { canOpenObject, format, openObject, useCan, useStream, useWindow, useWish, wish, type WishState } from '@/sdk';
import { Button, Graph, List, Meter, Page, Section, Segmented, Sparkline, Table, Time, Tooltip, useSize, View, type Column, type Point } from '@/ui';
import { fill, markText, percent, rate, share, together, unitName, type Health, type HistoryOut, type Live, type Mark, type Unit, type Values } from './types.ts';

const WINDOW = 10 * 60_000;
const drawn = ['cpu', 'mem.used', 'net.in', 'net.out', 'disk.read', 'disk.write', 'press.cpu', 'press.mem', 'press.io'];
type Curves = Record<string, Point[]>;

/** Ten minutes of values: first what is stored, then what arrives. */
function useCurves(): { curves: Curves; last: Live | null; paused: boolean; setPaused: (p: boolean) => void } {
  const [curves, setCurves] = useState<Curves>({});
  const [last, setLast] = useState<Live | null>(null);
  useEffect(() => {
    const stop = new AbortController();
    const now = Date.now();
    wish<HistoryOut>('mon.history', { series: drawn, from: new Date(now - WINDOW).toISOString(), to: new Date(now).toISOString(), points: 200 }, { signal: stop.signal }).then(
      (h) => setCurves((c) => Object.fromEntries(drawn.map((n) => {
        const live = c[n] ?? [];
        return [n, [...(h.series[n] ?? []).map((r): Point => [r[0], r[2]]).filter((p) => !live[0] || p[0] < live[0][0]), ...live]];
      }))),
      () => {}, // the live values stay useful without it
    );
    return () => stop.abort();
  }, []);
  const s = useStream<Live>('mon.live', {}, (m) => {
    const at = Date.parse(m.at);
    setLast(m);
    setCurves((c) => Object.fromEntries(drawn.map((n) => [n, [...(c[n] ?? []).filter((p) => p[0] > at - WINDOW && p[0] < at), [at, m.values[n] ?? null] as Point]])));
  }, { shared: true });
  return { curves, last, paused: s.paused, setPaused: s.setPaused };
}

export function Overview({ health }: { health: WishState<Health> }) {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const live = useCurves();
  const detail = params.detail === 'sentence' || params.detail === 'all' ? params.detail : 'values';
  return (
    <Page padded>
      <View state={health} skeleton="cards">
        {(h) => (
          <>
            <Sentence h={h} />
            <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
              <Segmented label={t('detail.label')} value={detail} onChange={(v) => setParams({ detail: v })}
                options={[{ value: 'sentence', label: t('detail.sentence') }, { value: 'values', label: t('detail.values') }, { value: 'all', label: t('detail.all') }]} />
              {detail !== 'sentence' && <Button small variant="quiet" icon={live.paused ? Play : Pause} onClick={() => live.setPaused(!live.paused)}>{live.paused ? t('live.go') : t('live.pause')}</Button>}
            </div>
            {detail !== 'sentence' && <Tiles h={h} v={live.last?.values ?? h.values} curves={live.curves} />}
            {detail === 'all' && <Curves10 h={h} curves={live.curves} />}
            {detail !== 'sentence' && <Top list={h.top} />}
            {detail === 'all' && (
              <Section title={t('disks.title')}>
                <div className="flex flex-col gap-3">
                  {h.disks.map((d) => (
                    <Meter key={d.mount} label={d.mount} value={d.used} max={d.used + d.free}
                      text={d.readOnly ? t('disks.readOnly') : t('disks.text', { used: format.bytes(d.used), total: format.bytes(d.used + d.free), free: format.bytes(d.free) })} warnAt={d.readOnly ? 2 : 0.8} dangerAt={d.readOnly ? 2 : 0.95} />
                  ))}
                </div>
              </Section>
            )}
            {detail !== 'sentence' && <Recent />}
          </>
        )}
      </View>
    </Page>
  );
}

const looks: Record<Health['state'], [LucideIcon, string]> = {
  ok: [CircleCheck, 'text-success'], starting: [Clock, 'text-info'], waiting: [Clock, 'text-info'], warning: [TriangleAlert, 'text-warning'], critical: [CircleAlert, 'text-danger'], silent: [CircleAlert, 'text-warning'],
};

function Sentence({ h }: { h: Health }) {
  const t = useT('mon');
  const { setParams } = useWindow();
  const programs = useCan('processes.read');
  const [Icon, color] = looks[h.state];
  const bad = h.state === 'warning' || h.state === 'critical';
  const name = h.object.name || h.object.id;
  const text = h.state === 'silent' ? t('health.silent', { time: format.time(h.at, true) }) : bad ? t(t.has(`health.${h.reason}`) ? `health.${h.reason}` : 'health.other', { object: name, value: percent(h.value) }) : t(`health.${h.state}`);
  const more = [
    h.state === 'silent' && t('health.silentNext'),
    bad && h.cause && t('health.cause', { name: h.cause.projectName ?? unitName(t, h.cause) }),
    bad && h.since && t('health.since', { time: format.dateTime(h.since) }),
    !bad && h.learning > 0 && h.state !== 'waiting' && t('health.learning', { days: h.learning }),
  ].filter(Boolean).join(' ');
  const busy = h.reason === 'memory' || h.reason === 'processor' || h.reason === 'disk-slow';
  return (
    <section aria-label={t('health.label')} className="mb-4 flex flex-wrap items-start gap-3">
      <Icon size={28} aria-hidden className={`shrink-0 ${color}`} />
      <div className="min-w-0 flex-1 basis-48">
        <div role="status"><h2 className="text-large font-semibold [overflow-wrap:anywhere]">{text}</h2></div>
        {more && <p className="text-soft">{more}</p>}
      </div>
      {bad && (
        <div className="flex flex-wrap gap-2">
          {busy && programs && <Button variant="primary" onClick={() => setParams({ tab: 'programs', view: 'project', show: 'all' })}>{t('health.programs')}</Button>}
          {!busy && canOpenObject(h.object) && h.object.kind !== 'server' && <Button variant="primary" onClick={() => openObject(h.object)}>{t('health.object', { name })}</Button>}
          <Button onClick={() => setParams({ tab: 'history' })}>{t('health.history')}</Button>
        </div>
      )}
    </section>
  );
}

function Tiles({ h, v, curves }: { h: Health; v: Values; curves: Curves }) {
  const t = useT('mon');
  const total = h.machine.memory;
  const disk = [...h.disks].filter((d) => !d.readOnly).sort((a, b) => fill(b) - fill(a))[0];
  const net = (curves['net.in'] ?? []).map(([at, x], i): Point => [at, x === null ? null : x + (curves['net.out']?.[i]?.[1] ?? 0)]);
  const usual = (n: string, of = 100) => (h.usual[n] ? ` · ${t('value.usual', { value: format.percent(h.usual[n] / of) })}` : '');
  return (
    <div className="mb-8 grid grid-cols-1 gap-3 @sm:grid-cols-2 @3xl:grid-cols-4">
      <Tile name={t('value.cpu')} value={percent(v.cpu)} sub={t('value.cores', { count: h.machine.cores, uptime: format.duration(h.uptimeMs) }) + usual('cpu')} points={curves.cpu ?? []} max={100} />
      <Tile name={t('value.mem')} value={format.percent((v['mem.used'] ?? NaN) / total)} hint={t('value.memHint')} points={curves['mem.used'] ?? []} max={total}
        sub={t('value.memSub', { used: format.bytes(v['mem.used'] ?? NaN, { binary: true }), total: format.bytes(total, { binary: true }), cache: format.bytes(v['mem.cache'] ?? NaN, { binary: true }) }) + usual('mem.used', total)} />
      <Tile name={t('value.disk')} value={disk ? percent(fill(disk)) : t('value.noDisk')} sub={disk ? t('value.diskSub', { free: format.bytes(disk.free), mount: disk.mount }) : ''} meter={disk && fill(disk)} />
      <Tile name={t('value.net')} value={rate((v['net.in'] ?? NaN) + (v['net.out'] ?? NaN))} sub={t('value.netSub', { down: rate(v['net.in']), up: rate(v['net.out']) })} points={net} />
    </div>
  );
}

function Tile({ name, value, sub, hint, points, max, meter }: { name: string; value: string; sub: string; hint?: string; points?: Point[]; max?: number; meter?: number }) {
  const box = useRef<HTMLDivElement>(null);
  const { width } = useSize(box);
  return (
    <div ref={box} role="group" aria-label={name} className="flex min-w-0 flex-col gap-1 rounded-md border border-line bg-raised p-3">
      <p className="text-soft">{name}</p>
      <p className="text-large font-semibold tabular-nums">{value}</p>
      {points && <Sparkline points={points} max={max} width={Math.max(60, width - 24)} height={28} />}
      {meter !== undefined && <div aria-hidden className="my-2.5 h-2 overflow-hidden rounded-full bg-sunken"><div className={`h-full rounded-full ${meter >= 95 ? 'bg-danger' : meter >= 80 ? 'bg-warning' : 'bg-accent'}`} style={{ width: `${meter}%` }} /></div>}
      {hint ? <Tooltip text={hint}><p tabIndex={0} className="text-small text-soft underline decoration-dotted underline-offset-2">{sub}</p></Tooltip> : <p className="text-small text-soft">{sub}</p>}
    </div>
  );
}

function Curves10({ h, curves }: { h: Health; curves: Curves }) {
  const t = useT('mon');
  const s = (id: string, name: string) => ({ id, name, points: curves[id] ?? [] });
  const to = curves.cpu?.at(-1)?.[0] ?? Date.now();
  const same = { from: to - WINDOW, to, height: 140, gapMs: Math.max(40_000, h.intervalMs * 4) };
  return (
    <Section title={t('live.title')}>
      <div className="grid grid-cols-1 gap-x-6 gap-y-4 @3xl:grid-cols-2">
        <Graph {...same} label={t('graph.cpu')} area max={100} min={0} value={percent} series={[s('cpu', t('graph.cpuUsed'))]} />
        <Graph {...same} label={t('graph.mem')} area max={100} min={0} value={percent} series={[{ id: 'mem', name: t('graph.memUsed'), points: (curves['mem.used'] ?? []).map(([at, v]): Point => [at, share(v, h.machine.memory)]) }]} />
        <Graph {...same} label={t('graph.disk')} min={0} value={rate} series={[s('disk.read', t('graph.read')), s('disk.write', t('graph.write'))]} />
        <Graph {...same} label={t('graph.net')} min={0} value={rate} series={[s('net.in', t('graph.in')), s('net.out', t('graph.out'))]} />
        {h.machine.pressure && <Graph {...same} label={t('graph.wait')} min={0} value={percent} series={[s('press.cpu', t('graph.waitCpu')), s('press.mem', t('graph.waitMem')), s('press.io', t('graph.waitIo'))]} />}
      </div>
    </Section>
  );
}

export const unitColumns = (t: ReturnType<typeof useT>): Column<Unit>[] => [
  { id: 'name', header: t('top.name'), value: (u) => u.projectName ?? unitName(t, u) },
  { id: 'kind', header: t('top.kind'), value: (u) => t(`kind.${u.project ? 'project' : u.kind}`), width: 130 },
  { id: 'cpu', header: t('top.cpu'), value: (u) => u.cpu, cell: (u) => format.percent(u.cpu / 100, 1), align: 'end', width: 100 },
  { id: 'memory', header: t('top.memory'), value: (u) => u.memory, cell: (u) => format.bytes(u.memory, { binary: true }), align: 'end', width: 110 },
];

function Top({ list: units }: { list: Unit[] }) {
  const list = together(units).sort((a, b) => b.memory - a.memory);
  const t = useT('mon');
  const { setParams } = useWindow();
  const programs = useCan('processes.read');
  const box = useRef<HTMLDivElement>(null);
  const narrow = useSize(box).width < 480; // there every entry has two lines
  return (
    <Section title={t('top.title')} description={t('top.hint')}>
      {list.length === 0 ? <p className="text-soft">{t('top.empty')}</p> : (
        <div ref={box} style={{ height: narrow ? `${list.length * 4 + 3}rem` : `calc(${list.length + 2} * var(--row) + 4px)` }}>
          <Table label={t('top.title')} rows={list} rowKey={(u) => u.id} columns={unitColumns(t)} fileName={false} onOpen={programs ? (u) => setParams({ tab: 'programs', view: 'project', show: 'all', group: u.id }) : undefined} />
        </div>
      )}
    </Section>
  );
}

function Recent() {
  const t = useT('mon');
  const marks = useWish<Mark[]>('mon.marks', { limit: 8 }, { everyMs: 60_000, on: ['server.started', 'service.*', 'container.*', 'project.*', 'memory.emergency-stop', 'setting.changed', 'process.ended'], keep: true });
  return (
    <Section title={t('recent.title')}>
      <View state={marks} skeleton="text">
        {(l) => l.length === 0 ? <p className="text-soft">{t('recent.empty')}</p> : (
          <List label={t('recent.title')} items={l} itemKey={(m) => `${m.at}${m.name}${m.object.id}`}
            render={(m) => <span className="flex min-w-0 flex-1 flex-wrap justify-between gap-x-4"><span className="[overflow-wrap:anywhere]">{markText(t, m)}</span><span className="text-soft"><Time at={m.at} /></span></span>} />
        )}
      </View>
    </Section>
  );
}
