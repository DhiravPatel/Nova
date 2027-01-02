import { ChevronRight, CircleStop, Ellipsis, Shield, Stethoscope } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useCan, useStream, useWindow } from '@/sdk';
import { Badge, Bytes, IconButton, LineButton, Menu, Notice, Page, SearchInput, Segmented, Select, streamState, Switch, Table, Toolbar, View, type Column, type MenuItem } from '@/ui';
import type { Group, Row, Single, Talks as Data } from './types.ts';

const groups = ['project', 'program', 'target', 'door'];

/** Who talks with whom at this moment (NET-03). */
export function Talks() {
  const t = useT('net');
  const { params, setParams } = useWindow();
  const group = groups.includes(String(params.group)) ? String(params.group) : 'project';
  const show = ['in', 'out'].includes(String(params.show)) ? String(params.show) : 'both';
  const inner = params.inner === true;
  const search = String(params.search ?? '');
  const [asked, setAsked] = useState(search);
  const [open, setOpen] = useState('');
  const [list, setList] = useState<Data>();
  useEffect(() => {
    const x = setTimeout(() => setAsked(search.trim().slice(0, 100)), 300);
    return () => clearTimeout(x);
  }, [search]);
  const live = useStream<Data>('network.talks.watch', { group, show, inner, ...(open ? { open } : {}), ...(asked ? { search: asked } : {}) }, setList);
  const act = useActs();
  const titled = (g: Group) => (group === 'door' ? t(g.kind === 'in' ? 'talk.doorIn' : 'talk.doorOut', { port: String(g.door) }) : g.title || t(`talk.nothing.${group}`));
  return (
    <Page toolbar={
      <Toolbar label={t('tab.talks')}>
        <SearchInput label={t('talk.search')} value={search} onChange={(v) => setParams({ search: v }, { replace: true })} />
        <Select small label={t('talk.group')} value={group} onChange={(v) => { setOpen(''); setParams({ group: v === 'project' ? undefined : v }, { replace: true }); }} options={groups.map((g) => ({ value: g, label: t(`talk.by.${g}`) }))} />
        <Segmented label={t('talk.show')} value={show} onChange={(v) => setParams({ show: v === 'both' ? undefined : v }, { replace: true })} options={['both', 'in', 'out'].map((v) => ({ value: v, label: t(`talk.${v}`) }))} />
        <Switch checked={inner} onChange={(on) => setParams({ inner: on || undefined }, { replace: true })} label={!inner && list?.inner ? t('talk.innerMore', { count: list.inner }) : t('talk.inner')} />
      </Toolbar>}>
      <View state={streamState(live, list)} isEmpty={(d) => !asked && d.groups.length === 0} empty={{ title: t('talk.empty'), body: t(list?.inner ? 'talk.emptyInner' : 'talk.emptyWhat'), action: list?.inner ? { label: t('talk.inner'), run: () => setParams({ inner: true }) } : undefined }}>
        {(d) => asked ? <Singles d={d} search={asked} act={act} /> : (
          <div className="flex h-full flex-col overflow-y-auto">
            <div className="flex flex-col gap-3 p-(--pad)">
              <p className="text-read">{d.notice?.message ?? t('talk.total', { count: d.total })} {d.notice?.next}</p>
              {d.left >= 20 && d.groups.some((g) => g.forgets) ? <Notice tone="warning" title={t('talk.forgotten', { count: d.left })}>{t('talk.forgottenWhat')}</Notice>
                : d.closing > 100 && <Notice tone="info" title={t('talk.closing', { count: d.closing })}>{t('talk.closingWhat')}</Notice>}
              {d.shields.length > 0 && <Notice tone="info" title={t('talk.shield', { names: d.shields.join(', ') })} action={{ label: t('talk.toTraffic'), run: () => openApp('domains') }}>{t('talk.shieldWhat')}</Notice>}
            </div>
            <ul aria-label={t('tab.talks')} className="divide-y divide-line border-y border-line">
              {d.groups.map((g) => (
                <li key={g.key}>
                  <LineButton expanded={isOpen(open, g)} onClick={() => setOpen(isOpen(open, g) ? '' : g.key || ' ')}>
                    <ChevronRight size={16} aria-hidden className={`shrink-0 text-soft transition-transform ${isOpen(open, g) ? 'rotate-90' : ''}`} />
                    <span className="min-w-0 flex-1 py-2">
                      <span className="flex flex-wrap items-center gap-2"><span className="font-semibold [overflow-wrap:anywhere]">{titled(g)}</span>{g.forgets && <Badge tone="warning">{t('talk.forgets')}</Badge>}</span>
                      <span className="block text-small text-soft">{t('talk.sum', { count: g.count, others: g.others, time: format.duration(g.sinceMs) })} <Bytes value={g.received} /> {t('card.in')}, <Bytes value={g.sent} /> {t('card.out')}</span>
                    </span>
                  </LineButton>
                  {isOpen(open, g) && (
                    <div className="pb-3">
                      <ul aria-label={titled(g)} className="pl-6">{g.rows.map((r) => <Line key={`${r.direction} ${r.door} ${r.other} ${r.unit.id} ${r.id ?? r.title}`} r={r} items={act(r)} />)}</ul>
                      {g.more > 0 && <p className="px-(--pad) pl-12 text-small text-soft">{t('talk.more', { count: g.more })}</p>}
                    </div>
                  )}
                </li>
              ))}
            </ul>
            {d.more > 0 && <p className="p-(--pad) text-soft">{t('talk.moreGroups', { count: d.more })}</p>}
          </div>
        )}
      </View>
    </Page>
  );
}

// The group of everything that belongs to nothing has an empty key.
const isOpen = (open: string, g: Group) => open === (g.key || ' ');
const side = (r: Row) => r.name || r.other;

/** What can be done about one conversation: end its program, or keep the other side out. */
function useActs() {
  const t = useT('net');
  const block = useCan('security.block');
  const end = useCan('processes.read');
  const test = useCan('network.diagnose');
  const go = useAction<{ net: string; minutes: number; reason: string }, { net: string }>('security.blocks.add', { done: (_, x) => t('talk.blocked', { address: x.net.replace(/\/\d+$/, '') }), undo: (b) => ({ action: 'security.blocks.release', input: { net: b.net } }) });
  return (r: Row): MenuItem[] => [
    { label: t('talk.end'), icon: CircleStop, disabledReason: !end ? t('talk.right') : r.id ? undefined : t('talk.noProgram'), run: () => openApp('monitor', { tab: 'programs', view: 'list', show: 'all', search: r.program }) },
    { label: t('talk.block'), icon: Shield, disabledReason: !block ? t('talk.right') : !r.world ? t('talk.notWorld') : r.owner ? t('talk.shielded', { name: r.owner }) : undefined, run: () => void go.run({ net: `${r.other}/${r.other.includes(':') ? 128 : 32}`, minutes: 1440, reason: t('talk.blockReason') }) },
    ...(test && r.direction === 'out' ? [{ label: t('talk.test'), icon: Stethoscope, run: () => openApp('network', { tab: 'test', target: r.other, port: r.door }) }] : []),
  ];
}

function Line({ r, items }: { r: Row; items: MenuItem[] }) {
  const t = useT('net');
  return (
    <li className="flex items-center justify-between gap-2 px-(--pad) py-1">
      <div className="min-w-0">
        <p className="[overflow-wrap:anywhere]">{t(r.direction === 'in' ? 'talk.lineIn' : 'talk.lineOut', { program: r.title || t('talk.unknown'), other: side(r), port: String(r.door) })} {r.owner && <Badge>{r.owner}</Badge>}</p>
        <p className="text-small text-soft">{[r.name && r.other, t('talk.count', { count: r.count }), t(r.exact ? 'talk.since' : 'talk.sinceMore', { time: format.duration(r.sinceMs) })].filter(Boolean).join(', ')}, <Bytes value={r.received} /> {t('card.in')}, <Bytes value={r.sent} /> {t('card.out')}</p>
      </div>
      <Menu align="end" items={items} trigger={<IconButton small icon={Ellipsis} label={t('talk.actions', { other: side(r) })} />} />
    </li>
  );
}

function Singles({ d, search, act }: { d: Data; search: string; act: (r: Row) => MenuItem[] }) {
  const t = useT('net');
  const columns: Column<Single>[] = [
    { id: 'other', header: t('talk.other'), value: (s) => side(s), mono: true },
    { id: 'state', header: t('talk.state'), value: (s) => t(`talk.is.${s.state}`), width: 150 },
    { id: 'program', header: t('talk.program'), value: (s) => s.title || t('talk.unknown'), width: 150 },
    { id: 'door', header: t('step.door'), value: (s) => s.door, width: 80, hideBelow: 560 },
    { id: 'direction', header: t('talk.direction'), value: (s) => t(`talk.${s.direction}`), width: 110, hideBelow: 700 },
    { id: 'age', header: t('talk.age'), value: (s) => s.sinceMs, cell: (s) => format.duration(s.sinceMs), width: 120, hideBelow: 800 },
    { id: 'account', header: t('talk.account'), value: (s) => s.account, width: 110, hideBelow: 900 },
  ];
  if (!d.singles.length) return <p className="p-(--pad) text-soft">{t('talk.nothingFound', { text: search })}</p>;
  return <Table label={t('talk.found', { count: d.found })} rows={d.singles} rowKey={(s) => `${s.local} ${s.other} ${s.port} ${s.direction}`} columns={columns} menu={([s]) => act(s!)} summary={d.found > d.singles.length ? t('talk.some', { shown: d.singles.length, count: d.found }) : t('talk.found', { count: d.found })} scope={search} />;
}
