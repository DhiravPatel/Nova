import { CalendarClock, Ellipsis, FileText, Play, Plus, Power as PowerIcon, RefreshCw, RotateCw, ShieldCheck, ShieldOff, ShieldPlus, Square, SquareArrowOutUpRight, Trash2 } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan, useDraft, useStream, useWindow } from '@/sdk';
import { Badge, Button, IconButton, Menu, Page, SearchInput, Select, streamState, Table, Tabs, Time, Toolbar, Tooltip, View, type Column, type MenuItem } from '@/ui';
import { ActProvider, useAct } from './Act.tsx';
import { Create } from './Create.tsx';
import { Detail } from './Detail.tsx';
import { Failures } from './Failures.tsx';
import { ModeDialog } from './Mode.tsx';
import { StateOf, useWords } from './parts.tsx';
import { Power } from './Power.tsx';
import { Reverted, VitalRestart, Waiting } from './Safety.tsx';
import { Timers } from './Timers.tsx';
import type { Listing, Service, Verb } from './types.ts';

const icons = { start: Play, stop: Square, restart: RotateCw, reload: RefreshCw };
const groups = ['', 'applications', 'system', 'failed', 'timers', 'personal'] as const;
type Group = (typeof groups)[number];

/** Everything that can be done with one service. */
function useMenu(vital: (s: Service) => void, mode: (s: Service) => void) {
  const t = useT('svc');
  const act = useAct();
  const { setParams } = useWindow();
  const may = useCan('services.control');
  const edit = useCan('services.edit');
  const logs = useCan('logs.read');
  const make = useCan('services.create');
  const remove = useAction<{ unit: string }>('services.remove', {
    done: (_, x) => t('remove.done', { name: x.unit.replace(/\.service$/, '') }), onDone: () => setParams({ service: undefined, tab: undefined }),
    ask: (x) => ({ title: t('remove.ask', { name: x.unit.replace(/\.service$/, '') }), body: t('remove.body'), verb: t('remove.verb'), keep: t('ask.keep') }),
  });
  const protect = useAction<{ unit: string; on: boolean }>('services.protect', {
    done: (_, x) => t(x.on ? 'protect.done' : 'protect.undone', { name: x.unit.replace(/\.service$/, '') }),
    ask: (x) => ({ title: t(x.on ? 'protect.ask' : 'protect.askOff', { name: x.unit.replace(/\.service$/, '') }), body: t(x.on ? 'protect.body' : 'protect.bodyOff'), verb: t(x.on ? 'protect.on' : 'protect.off'), keep: t('ask.keep') }),
  });
  return (s: Service): MenuItem[] => [
    { label: t('open'), icon: SquareArrowOutUpRight, run: () => setParams({ service: s.unit, tab: undefined }) },
    ...(logs && s.group !== 'personal' ? [{ label: t('tab.log'), icon: FileText, run: () => setParams({ service: s.unit, tab: 'log' }) }] : []),
    ...(may && s.group !== 'personal' ? ['divider' as const, ...(s.vital ? s.can.filter((v) => v === 'start') : s.can).map((v: Verb) => ({ label: t(`verb.${v}`), icon: icons[v], run: () => act({ verb: v, service: s }) }))] : []),
    ...(may && s.group !== 'personal' && s.state !== 'masked' && s.vital !== 'core' && s.vital !== 'nova' ? [{ label: t('mode.change'), icon: CalendarClock, run: () => mode(s) }] : []),
    ...(edit && s.vital && s.vital !== 'core' && s.vital !== 'nova' && s.state === 'running' ? [{ label: t('verb.vital'), icon: ShieldCheck, run: () => vital(s) }] : []),
    ...(edit && s.group !== 'personal' && (!s.vital || s.vital === 'chosen')
      ? [s.vital ? { label: t('protect.off'), icon: ShieldOff, run: () => protect.run({ unit: s.unit, on: false }) } : { label: t('protect.on'), icon: ShieldPlus, run: () => protect.run({ unit: s.unit, on: true }) }] : []),
    ...(make && s.own ? ['divider' as const, { label: t('remove.verb'), icon: Trash2, danger: true, run: () => void remove.run({ unit: s.unit }) }] : []),
  ];
}

export default function App() {
  return <ActProvider><Services /></ActProvider>;
}

function Services() {
  const t = useT('svc');
  const words = useWords();
  const { params, setParams } = useWindow();
  const search = String(params.search ?? '');
  const group: Group = groups.includes(params.group as Group) ? (params.group as Group) : '';
  const sort = ['name', 'memory'].includes(String(params.sort)) ? (params.sort as 'name') : 'state';
  const one = String(params.service ?? '');
  // A search looks everywhere, and one service may be in any group.
  const input = { group: search || one ? 'all' : group === 'timers' ? '' : group, sort };
  const [got, setGot] = useState<{ of: string; list: Listing }>();
  const of = JSON.stringify(input);
  const live = useStream<Listing>('services.watch', input, (m) => setGot({ of, list: m }), { shared: true });
  const list = got?.list;
  const state = useMemo(() => streamState(live, got && (got.of === of || got.list.services.length > 0) ? got.list : undefined), [live, got, of]);
  const [vital, setVital] = useState<Service | null>(null);
  const [mode, setMode] = useState<Service | null>(null);
  const menu = useMenu(setVital, setMode);
  const make = useCan('services.create');
  const power = useCan('server.power');
  const seen = useDraft('svc-reverted', '');
  const last = list?.changes[0];
  const waiting = list?.changes.find((c) => c.state === 'waiting');
  const reverted = last && !waiting && (last.state === 'returned' || last.state === 'broken') && last.reason !== 'person' && last.id !== seen.value ? last : undefined;
  const found = (list?.services ?? []).filter((s) => !search || `${s.unit} ${words.title(s)} ${words.what(s)} ${s.project?.name ?? ''}`.toLowerCase().includes(search.toLowerCase()));
  const columns: Column<Service>[] = [
    { id: 'name', header: t('column.name'), value: (s) => words.title(s), cell: (s) => (
      <span className="flex min-w-0 items-center gap-2">
        <span className="truncate">{words.title(s)}</span>
        {words.title(s) !== s.name && <span className="truncate font-mono text-small text-soft">{s.name}</span>}
        {s.vital && <Tooltip text={t(`vital.${s.vital}`)}><span><Badge tone="info">{t('protected')}</Badge></span></Tooltip>}
        {s.missing && <Tooltip text={t('mode.missing')}><span><Badge tone="warning">{t('mode.missingShort')}</Badge></span></Tooltip>}
        {s.project && <Badge>{s.project.name}</Badge>}
      </span>
    ) },
    { id: 'state', header: t('column.state'), value: (s) => t(`state.${s.state}`), cell: (s) => <StateOf state={s.state} />, width: 190 },
    { id: 'since', header: t('column.since'), value: (s) => s.since, cell: (s) => <Time at={s.since} />, width: 130, hideBelow: 560 },
    { id: 'memory', header: t('column.memory'), value: (s) => s.memory, cell: (s) => (s.memory ? format.bytes(s.memory, { binary: true }) : ''), width: 100, align: 'end', hideBelow: 640 },
  ];
  const tabs = groups.filter((g) => g !== 'personal' || (list?.counts['personal'] ?? 0) > 0 || group === 'personal').map((g) => ({
    id: g || 'mine', label: t(`group.${g || 'mine'}`), mark: list && g !== 'timers' ? format.number(list.counts[g || 'mine'] ?? 0) : undefined,
  }));
  return (
    <div className="flex h-full min-h-0 flex-col">
      {waiting && <div className="shrink-0 border-b border-line p-(--pad)"><Waiting key={waiting.id} change={waiting} /></div>}
      {reverted && <div className="shrink-0 border-b border-line p-(--pad)"><Reverted change={reverted} onClose={() => seen.set(reverted.id)} onOpen={() => setParams({ service: reverted.unit, tab: undefined })} /></div>}
      <div className="min-h-0 flex-1">
        {params.create && make ? <Create key={`${String(params.command ?? '')} ${String(params.project ?? '')}`} /> : params.power && power ? <Power /> : one ? <Detail key={one} unit={one} state={state} menu={menu} vital={setVital} /> : (
          <Tabs label={t('groups')} tabs={tabs} value={group || 'mine'} onChange={(v) => setParams({ group: v === 'mine' ? undefined : v, search: undefined })}>
            {group === 'timers' ? <Timers /> : group === 'failed' && !search ? <Failures /> : <Page toolbar={
              <Toolbar label={t('app.title')}>
                <SearchInput label={t('search')} value={search} onChange={(v) => setParams({ search: v }, { replace: true })} />
                <Toolbar.Space />
                <Select small label={t('sort.label')} value={sort} onChange={(v) => setParams({ sort: v === 'state' ? undefined : v }, { replace: true })}
                  options={[{ value: 'state', label: t('sort.state') }, { value: 'name', label: t('sort.name') }, { value: 'memory', label: t('sort.memory') }]} />
                {make && <Button variant="primary" icon={Plus} onClick={() => setParams({ create: 'new' })}>{t('make.button')}</Button>}
                {power && <Menu trigger={<IconButton icon={Ellipsis} label={t('moreAll')} />} items={[{ label: t('power.button'), icon: PowerIcon, run: () => setParams({ power: 'look' }) }]} />}
              </Toolbar>}>
              <View state={state} isEmpty={() => found.length === 0} search={search ? { text: search, clear: () => setParams({ search: undefined }) } : undefined}
                partial={list?.personal ? { missing: t('personalMissing'), retry: live.retry } : null}
                empty={{ title: t(`empty.${group || 'mine'}`), body: group === 'failed' ? undefined : t('empty.body'), action: group === '' ? { label: t('empty.show'), run: () => setParams({ group: 'system' }) } : undefined }}>
                {() => <Table label={t('app.title')} rows={found} rowKey={(s) => `${s.group} ${s.unit}`} columns={columns} menu={([s]) => menu(s!)} sortedByServer scope={of}
                  summary={t('count', { count: found.length })} onOpen={(s) => setParams({ service: s.unit, tab: undefined })} />}
              </View>
            </Page>}
          </Tabs>
        )}
      </div>
      {mode && <ModeDialog key={mode.unit} service={mode} onClose={() => setMode(null)} />}
      {vital && <VitalRestart service={vital} minutes={list?.minutes ?? 2} onClose={() => setVital(null)} />}
    </div>
  );
}
