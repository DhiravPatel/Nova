import { ChevronLeft, ChevronRight, ZoomOut } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { format, useWindow, useWish } from '@/sdk';
import { Checkbox, FaultNotice, Graph, IconButton, List, Page, Section, Select, Time, Toolbar, View, type Series } from '@/ui';
import { markText, percent, rate, share, type Health, type HistoryOut, type Row } from './types.ts';

const HOUR = 3_600_000;
const periods = { hour: HOUR, day: 24 * HOUR, week: 7 * 24 * HOUR, month: 30 * 24 * HOUR, year: 365 * 24 * HOUR };
type Period = keyof typeof periods;

const base = ['cpu', 'mem.used', 'press.cpu', 'press.mem', 'press.io', 'disk.read', 'disk.write', 'net.in', 'net.out', 'load'];

export function History({ health }: { health?: Health }) {
  const t = useT('mon');
  const { params, setParams } = useWindow();
  const [now, setNow] = useState(() => Date.now());
  const from = Number(params.from) || 0;
  const to = Number(params.to) || 0;
  const own = from > 0 && to > from;
  const period: Period = typeof params.period === 'string' && params.period in periods ? (params.period as Period) : 'day';
  const span = own ? to - from : periods[period];
  const end = own ? to : now;
  const start = end - span;
  const compare = params.compare === true;
  // At most twelve curves in one question: the ten of the server and the two fullest disks.
  const disks = useMemo(() => [...(health?.disks ?? [])].filter((d) => !d.readOnly).sort((a, b) => b.used / b.total - a.used / a.total).slice(0, 2).map((d) => d.mount), [health?.disks]);
  const names = [...base, ...disks.map((d) => `fs:${d}`)];
  const out = useWish<HistoryOut>('mon.history', { series: names, from: new Date(start).toISOString(), to: new Date(end).toISOString(), points: 360, compare }, { keep: true, enabled: !!health });
  const show = (a: number, b: number) => setParams({ from: Math.round(a), to: Math.round(Math.min(b, Date.now())) });
  const whole = (p: Period) => {
    setNow(Date.now());
    setParams({ period: p, from: undefined, to: undefined });
  };
  return (
    <Page padded toolbar={
      <Toolbar label={t('tab.history')}>
        <div className="w-56 max-w-full"><Select<Period | 'own'> small label={t('history.period')} value={own ? 'own' : period} onChange={(p) => p !== 'own' && whole(p)}
          options={[...(Object.keys(periods) as Period[]).map((p) => ({ value: p, label: t(`history.${p}`) })), ...(own ? [{ value: 'own' as const, label: t('history.own', { from: format.dateTime(from), to: format.dateTime(to) }) }] : [])]} /></div>
        <Toolbar.Group label={t('history.period')}>
          <IconButton icon={ChevronLeft} label={t('history.earlier')} onClick={() => show(start - span / 2, end - span / 2)} />
          <IconButton icon={ChevronRight} label={t('history.later')} onClick={() => (end + span / 2 >= Date.now() && !own ? whole(period) : show(Math.min(start + span / 2, Date.now() - span), end + span / 2))} />
          <IconButton icon={ZoomOut} label={t('history.zoomOut')} onClick={() => show(Math.max(end - 2 * span, Date.now() - 366 * 24 * HOUR), end)} />
        </Toolbar.Group>
        <Checkbox checked={compare} onChange={(c) => setParams({ compare: c || undefined })} label={t('history.compare')} />
      </Toolbar>}>
      <View state={out} skeleton="cards">
        {(h) => <Curves h={h} from={start} to={end} disks={disks} memory={health?.machine.memory ?? 0} pressure={!!health?.machine.pressure} onRange={(a, b) => b - a >= 60_000 && show(a, b)} />}
      </View>
    </Page>
  );
}

function Curves({ h, from, to, disks, memory, pressure, onRange }: { h: HistoryOut; from: number; to: number; disks: string[]; memory: number; pressure: boolean; onRange: (a: number, b: number) => void }) {
  const t = useT('mon');
  type Turn = (v: number | null) => number | null;
  const avg = (r: Row[] | undefined, turn: Turn) => (r ?? []).map((x) => [x[0], turn(x[2])] as const);
  const curve = (id: string, name: string, turn: Turn = (v) => v): Series => ({
    id, name, points: avg(h.series[id], turn), band: (h.series[id] ?? []).map((x) => [x[0], turn(x[1]), turn(x[3])] as const), before: h.before && avg(h.before[id], turn),
  });
  const marks = h.marks.map((m) => ({ at: Date.parse(m.at), label: markText(t, m) }));
  const same = { from, to, min: 0, height: 150, marks, onRange, gapMs: Math.max(60_000, h.stepMs * 2.5) };
  if (h.notice) return <FaultNotice fault={h.notice} />;
  if (!Object.values(h.series).some((r) => r.some((x) => x[2] !== null))) return <p className="text-soft">{t('history.none')}</p>;
  return (
    <>
      <p className="mb-4 text-soft">{t('history.hint')}{h.began && Date.parse(h.began) > from ? ` ${t('history.began', { time: format.dateTime(h.began) })}` : ''}</p>
      <div className="mb-8 grid grid-cols-1 gap-x-6 gap-y-5 @3xl:grid-cols-2">
        <Graph {...same} label={t('graph.cpu')} max={100} value={percent} series={[curve('cpu', t('graph.cpuUsed'))]} />
        <Graph {...same} label={t('graph.mem')} max={100} value={percent} series={[curve('mem.used', t('graph.memUsed'), (v) => share(v, memory))]} />
        {pressure && <Graph {...same} label={t('graph.wait')} value={percent} series={[curve('press.cpu', t('graph.waitCpu')), curve('press.mem', t('graph.waitMem')), curve('press.io', t('graph.waitIo'))]} />}
        <Graph {...same} label={t('graph.disk')} value={rate} series={[curve('disk.read', t('graph.read')), curve('disk.write', t('graph.write'))]} />
        <Graph {...same} label={t('graph.net')} value={rate} series={[curve('net.in', t('graph.in')), curve('net.out', t('graph.out'))]} />
        {disks.length > 0 && <Graph {...same} label={t('graph.space')} max={100} value={percent} series={disks.map((d) => curve(`fs:${d}`, d))} />}
        <Graph {...same} label={t('graph.load')} value={(v) => format.number(v, 1)} series={[curve('load', t('graph.programs'))]} />
      </div>
      {h.marks.length > 0 && (
        <Section title={t('history.marks')}>
          <List label={t('history.marks')} items={h.marks.slice(0, 50)} itemKey={(m) => `${m.at}${m.name}${m.object.id}`}
            render={(m) => <span className="flex flex-wrap justify-between gap-x-4"><span className="[overflow-wrap:anywhere]">{markText(t, m)}</span><span className="text-soft"><Time at={m.at} as="dateTime" /></span></span>} />
        </Section>
      )}
    </>
  );
}
