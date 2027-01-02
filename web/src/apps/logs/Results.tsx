import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useStream, type Params } from '@/sdk';
import { Badge, FaultNotice, Graph, Notice, Progress, Table, Time, View } from '@/ui';
import { Missing } from './AllLogs.tsx';
import { HOUR, levelsOf, periods } from './choose.ts';
import type { Chosen, Found, Hit } from './types.ts';

const tone = { error: 'danger', warning: 'warning', info: 'neutral', debug: 'neutral' } as const;
export function LevelMark({ level }: { level?: string }) {
  const t = useT('log');
  return level && level in tone ? <Badge tone={tone[level as 'error']}>{t(`is.${level}`)}</Badge> : null;
}

/** The hits, the newest first, and how they spread over the time. */
export function Results({ now, put, open }: { now: Chosen; put: (c: Partial<Chosen> & Params) => void; open: (source?: string, pos?: string) => void }) {
  const t = useT('log');
  const input = { sources: now.sources, ...(now.text && { text: now.text }), ...(now.level !== 'all' && { levels: levelsOf(now.level) }), ...(now.from || now.to ? { from: now.from, to: now.to } : now.last ? { last: now.last } : {}), ...(now.columns.length && { columns: now.columns }) };
  const key = JSON.stringify(input);
  const [got, setGot] = useState<{ key: string; d: Found } | null>(null);
  const s = useStream<Found>('logs.search', input, (d) => setGot({ key, d }));
  const d = got?.key === key ? got.d : undefined;
  const name = (k: string) => d?.sources.find((x) => x.key === k)?.name ?? k.slice(k.indexOf(':') + 1);
  const own = !!(now.from || now.to);
  // The next longer period, for "widen it?".
  const wider = own ? HOUR * 24 * 7 : periods.find((p) => p > now.last) ?? 0;
  const problems = d?.sources.filter((x) => x.fault || x.short || x.skipped?.length) ?? [];
  const at = (b: Found['bars'][number]) => Date.parse(b.at);
  return (
    <View state={{ data: d, fault: d ? null : s.fault, loading: !d && !s.fault, retry: s.retry }} skeleton="text">
      {(r) => (
        <div className="flex h-full min-h-0 flex-col">
          {s.fault && <div className="p-2"><FaultNotice fault={s.fault} retry={s.retry} /></div>}
          <Missing unread={r.unread} label={name} />
          {!r.done && !s.fault && <div className="flex flex-col gap-1 p-2">
            {r.notice && <Notice title={r.notice.message}>{r.notice.next}</Notice>}
            <Progress label={r.waiting ? t('results.waiting') : r.leftMs ? t('results.left', { time: format.duration(r.leftMs) }) : t('results.searching')} {...progress(r)} />
          </div>}
          {problems.length > 0 && r.done && <div className="p-2"><Notice tone="warning" title={t('results.part')}><ul>{problems.map((x) => <li key={x.key}>{x.fault ? `${x.name}: ${x.fault.message}` : x.short ? t('results.short', { name: x.name, back: x.back ? format.dateTime(x.back) : '–' }) : t('results.skipped', { name: x.name, files: x.skipped!.join(', ') })}</li>)}</ul></Notice></div>}
          {r.found > 0 && r.bars.length > 1 && (
            <div className="shrink-0 border-b border-line p-2">
              <Graph label={t('results.spread')} height={110} min={0} value={(v) => format.number(v)} gapMs={Infinity} onRange={(a, b) => put({ from: new Date(a).toISOString(), to: new Date(Math.max(b, a + r.stepMs)).toISOString() })}
                series={(['errors', 'warnings', 'others'] as const).map((k) => ({ id: k, name: t(`results.${k}`), points: r.bars.map((b) => [at(b), b[k]] as const) }))} />
            </div>
          )}
          <div className="min-h-0 flex-1">
            <View state={{ data: r, fault: null, loading: false, retry: s.retry }} isEmpty={(x) => x.hits.length === 0} tooMuch={r.more ? { shown: r.hits.length, total: r.found, hint: t('results.narrow') } : undefined}
              empty={r.done ? {
                title: t('results.none'), body: now.last || own ? t('results.widen', { period: own ? t('last.own') : t(`last.${now.last}`) }) : t('results.everything'),
                action: now.last || own ? { label: t(wider ? `last.${wider}` : 'last.all'), run: () => put({ last: wider, from: undefined, to: undefined }) } : undefined,
                more: now.text || now.level !== 'all' ? { label: t('results.clear'), run: () => put({ text: '', level: 'all' }) } : undefined,
              } : { title: t('results.searching') }}>
              {(x) => (
                <Table<Hit> label={t('results.hits')} rows={x.hits} rowKey={(h) => `${h.source ?? 0} ${h.id}`} sortedByServer fileName="logs" scope={key} onOpen={(h) => open(x.sources[h.source ?? 0]?.key, h.pos)}
                  summary={t('results.count', { count: x.found })}
                  columns={[
                    { id: 'text', header: t('results.text'), value: (h) => h.text, cell: (h) => <span className="block truncate font-mono text-small">{h.text.split('\n')[0]}</span>, sortable: false },
                    { id: 'level', header: t('level'), value: (h) => h.level, cell: (h) => <LevelMark level={h.level} />, width: 100, sortable: false },
                    { id: 'at', header: t('results.at'), value: (h) => h.at, cell: (h) => (h.at ? <Time at={h.at} /> : null), width: 130, sortable: false },
                    ...(x.sources.length > 1 ? [{ id: 'source', header: t('results.source'), value: (h: Hit) => x.sources[h.source ?? 0]?.name, width: 130, sortable: false }] : []),
                    ...now.columns.map((n) => ({ id: `f-${n}`, header: n, value: (h: Hit) => h.fields?.[n], width: 110, sortable: false, hideBelow: 600 })),
                  ]} />
              )}
            </View>
          </div>
        </div>
      )}
    </View>
  );
}

function progress(r: Found): { done: number; total: number } {
  return { total: r.sources.reduce((n, x) => n + (x.all ?? 0), 0), done: r.sources.reduce((n, x) => n + (x.done ? (x.all ?? 0) : Math.min(x.read, x.all ?? 0)), 0) };
}
