import { Activity as Pulse } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Disclosure, Graph, List, Meter, Notice, Section, Segmented, State, Table, View, type Point } from '@/ui';
import type { Connection, Health, Say } from './types.ts';
import { full, useParams } from './work.tsx';

const periods = [1, 24, 168, 720, 2160] as const;
const tones = { watch: 'warning', bad: 'danger' } as const;
const seconds = new Set(['open-step', 'follower', 'behind']);
const shares = new Set(['memory', 'dead-rows', 'runs-out']);
const amount = (sign: string, v: number) => (seconds.has(sign) ? format.duration(v * 1000) : shares.has(sign) ? format.percent(v) : format.number(v, 1));
const say = (t: T, s: Say) => t(t.has(`sign.${s.sign}`) ? `sign.${s.sign}` : 'sign.other', { value: amount(s.sign, s.value), limit: s.limit === undefined ? '' : amount(s.sign, s.limit), table: s.table ? full(s.table) : '', name: display(s.name ?? '') });

export function HealthPage({ c }: { c: Connection }) {
  const t = useT('dbs');
  const { set } = useParams();
  const [hours, setHours] = useState('24');
  const state = useWish<Health>('databases.health', { connection: c.id, hours: Number(hours) }, { everyMs: 30_000, keep: true, on: 'database.unhealthy' });
  return (
    <View state={state} skeleton="cards">
      {(h) => {
        const n = h.now;
        const line = (id: 'connections' | 'hit' | 'bytes' | 'perSecond' | 'waiting' | 'dead', value: (v: number) => string, more: { min?: number; max?: number } = {}) => (
          <Graph key={id} label={t(`graph.${id}`)} value={value} height={150} area {...more} series={[{ id, name: t(`graph.${id}`), points: h.series.map((s): Point => [new Date(s.at).getTime(), s[id] < 0 ? null : s[id]]) }]} />
        );
        const counters = n.counters.filter((x) => x.used >= 0.3);
        return (
          <div className="p-(--pad)">
            <div className="mb-6 flex flex-wrap items-center justify-between gap-3">
              <div role="status" className="flex items-center gap-3 text-title font-semibold">
                <Pulse size={22} aria-hidden className={h.state === 'healthy' ? 'text-success' : h.state === 'bad' ? 'text-danger' : h.state === 'watch' ? 'text-warning' : 'text-soft'} />
                <p>{h.state === 'healthy' || h.state === 'unknown' || !h.says.length ? t(`health.${h.state}`, { name: display(c.name) }) : say(t, h.says.find((s) => s.level === 'bad') ?? h.says.find((s) => s.level === 'watch') ?? h.says[0]!)}</p>
              </div>
              <Segmented label={t('health.period')} value={hours} onChange={setHours} options={periods.map((p) => ({ value: String(p), label: t(`health.p${p}`) }))} />
            </div>
            {h.small && <p className="mb-4 text-soft">{t('health.small')}</p>}
            <Section title={t('health.signs')}>
              {!h.says.length ? <p className="text-soft">{t('health.noSigns')}</p> : <List label={t('health.signs')} items={h.says} itemKey={(s) => `${s.sign} ${s.name ?? ''}`} render={(s) => (
                <span className="flex flex-wrap items-baseline gap-x-3"><State tone={tones[s.level]}>{t(`health.level.${s.level}`)}</State><span>{say(t, s)}</span><span className="text-small text-soft">{s.usual !== undefined && s.usual >= 0 ? t('health.usual', { value: amount(s.sign, s.usual) }) : t('health.noUsual')}</span></span>
              )} />}
            </Section>
            {!h.small && h.series.length > 1 && <Section title={t('health.course')}><div className="grid gap-6 @3xl:grid-cols-2">{line('connections', (v) => format.number(v))}{line('hit', (v) => format.percent(v), { min: 0, max: 1 })}{line('perSecond', (v) => format.number(v, 1))}{line('bytes', (v) => format.bytes(v))}{line('waiting', (v) => format.number(v))}{line('dead', (v) => format.percent(v), { min: 0 })}</div></Section>}
            <Section title={t('health.limits')}>
              <div className="flex max-w-xl flex-col gap-4">
                {n.connectionsMax > 0 && <Meter label={t('health.connections')} value={n.connections} max={n.connectionsMax} text={t('health.of', { used: n.connections, max: n.connectionsMax })} />}
                {counters.map((x) => <Meter key={`${x.what} ${x.name}`} label={t(t.has(`health.counter.${x.what}`) ? `health.counter.${x.what}` : 'health.counter.column', { name: display(x.name) })} value={x.used} max={1} warnAt={0.66} dangerAt={0.85} text={format.percent(x.used)} />)}
                {!counters.length && <p className="text-soft">{t('health.noLimits')}</p>}
                {h.growsPerDay > 0 && <p>{t('health.grows', { size: format.bytes(h.growsPerDay) })}</p>}
              </div>
            </Section>
            {(n.followers.length > 0 || n.follows) && <Section title={t('health.followers')}>{n.follows && <p>{t('health.follows', { time: format.duration(n.delaySec * 1000) })}</p>}<List label={t('health.followers')} items={n.followers} itemKey={(f) => f.name} render={(f) => <span className="flex flex-wrap gap-3"><strong>{display(f.name)}</strong><State tone={f.delaySec > 30 ? 'warning' : 'success'}>{t('health.behind', { time: format.duration(f.delaySec * 1000), size: format.bytes(Math.max(0, f.bytes)) })}</State></span>} /></Section>}
            <Section title={t('health.slow')} description={t('health.slowBody')}>
              {!h.slowKnown ? <Notice tone="warning" title={t('health.slowOff')}>{t(c.kind === 'postgresql' ? 'health.slowOnPostgres' : 'health.slowOnMysql')}</Notice> : !h.slow.length ? <p className="text-soft">{t('health.noSlow')}</p> : (
                <div style={{ height: Math.min(420, 74 + h.slow.length * 37) }}>
                  <Table label={t('health.slow')} rows={h.slow} rowKey={(s) => s.text} fileName="slow-queries" columns={[
                    { id: 'text', header: t('history.text'), value: (s) => s.text, mono: true, cell: (s) => <span title={s.text}>{display(s.text.replace(/\s+/g, ' '))}</span> },
                    { id: 'mean', header: t('health.mean'), value: (s) => s.meanMs, width: 110, align: 'end', cell: (s) => format.duration(s.meanMs) },
                    { id: 'calls', header: t('health.calls'), value: (s) => s.calls, width: 110, align: 'end', cell: (s) => format.number(s.calls) },
                    { id: 'total', header: t('health.total'), value: (s) => s.totalMs, width: 120, align: 'end', hideBelow: 560, cell: (s) => format.duration(s.totalMs) },
                  ]} />
                </div>
              )}
            </Section>
            {n.waiting > 0 && <Notice tone="warning" title={t('health.waiting', { count: n.waiting })} action={{ label: t('health.toActivity'), run: () => set({ tab: 'activity' }) }} />}
            {n.deadTable && n.dead > 0.2 && <Disclosure title={t('health.deadTitle')}><p className="max-w-prose">{t('health.deadBody', { table: full(n.deadTable), share: format.percent(n.dead) })}</p></Disclosure>}
          </div>
        );
      }}
    </View>
  );
}
