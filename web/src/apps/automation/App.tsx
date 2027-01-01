import { Pause, Pencil, Play, Plus, ScanSearch, SquareArrowOutUpRight, Trash2, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, invalidate, useAction, useCan, useStream, useWindow, useWish } from '@/sdk';
import { Badge, Button, Dialog, Form, Page, SearchInput, Table, Tabs, Time, Toolbar, View, type Column, type MenuItem } from '@/ui';
import { Detail } from './Detail.tsx';
import { Edit } from './Edit.tsx';
import { StandOf, workOf } from './parts.tsx';
import { Runs, OneRun } from './Runs.tsx';
import { RunDialog } from './Start.tsx';
import { Tables } from './Tables.tsx';
import type { Listing, Schedule } from './types.ts';

type Starting = { schedule: Schedule; as: 'real' | 'trial' };
const fresh = ['automation.list', 'automation.get', 'automation.runs', 'automation.runs.get'];

/** Everything that can be done with one schedule. */
function useMenu(start: (s: Starting) => void) {
  const t = useT('aut');
  const { setParams } = useWindow();
  const pause = useAction<{ id: string; name: string; paused: boolean }>('automation.pause', {
    done: (_, x) => t(x.paused ? 'paused' : 'resumed', { name: x.name }), undo: (_, x) => ({ action: 'automation.pause', input: { ...x, paused: !x.paused } }), invalidate: fresh,
  });
  const remove = useAction<{ id: string; name: string }>('automation.remove', {
    done: (_, x) => t('removed', { name: x.name }), undo: (_, x) => ({ action: 'automation.restore', input: x }), invalidate: fresh, onDone: () => setParams({ schedule: undefined, run: undefined }),
  });
  const give = useAction<{ id: string; name: string }, { appended: boolean }>('automation.give-back', {
    done: (o, x) => t(o.appended ? 'givenEnd' : 'given', { name: x.name }), invalidate: [...fresh, 'automation.tables'], onDone: () => setParams({ schedule: undefined, run: undefined }),
  });
  const [asked, ask] = useState<Schedule | null>(null);
  const items = (s: Schedule): MenuItem[] => {
    const it = { id: s.id, name: s.name };
    return [
      { label: t('open'), icon: SquareArrowOutUpRight, run: () => setParams({ schedule: s.id, run: undefined, edit: undefined }) },
      ...(s.run ? [{ label: t('runNow'), icon: Play, run: () => start({ schedule: s, as: 'real' }) }, { label: t('trial'), icon: ScanSearch, run: () => start({ schedule: s, as: 'trial' }) }] : []),
      ...(s.manage ? [
        'divider' as const,
        { label: t('edit'), icon: Pencil, run: () => setParams({ edit: s.id }) },
        ...(s.why === 'taking' || s.why === 'given' ? [] : [s.paused ? { label: t('resume'), icon: Play, run: () => void pause.run({ ...it, paused: false }) } : { label: t('pause'), icon: Pause, run: () => void pause.run({ ...it, paused: true }) }]),
        ...(s.origin?.where === 'taken' && s.mine ? [{ label: t('giveBack'), icon: Undo2, run: () => ask(s) }] : []),
        { label: t('remove'), icon: Trash2, danger: true, run: () => void remove.run(it) },
      ] : []),
    ];
  };
  return { items, asked, close: () => ask(null), give };
}

export default function App() {
  const t = useT('aut');
  const { params, setParams } = useWindow();
  const manage = useCan('automation.manage');
  const list = useWish<Listing>('automation.list', {}, { on: ['schedule.*', 'run.finished'], keep: true });
  useStream('automation.watch', {}, () => invalidate(fresh), { shared: true });
  const [starting, start] = useState<Starting | null>(null);
  const menu = useMenu(start);
  const one = String(params.schedule ?? '');
  const edit = String(params.edit ?? '');
  const tab = params.tab === 'runs' || (params.tab === 'tables' && manage) ? params.tab : 'schedules';
  return (
    <div className="h-full min-h-0">
      {edit && manage ? <Edit key={edit} id={edit === 'new' ? '' : edit} list={list} />
        : one && params.run ? <OneRun key={String(params.run)} schedule={one} run={String(params.run)} again={(s) => start({ schedule: s, as: 'real' })} list={list.data} />
          : one ? <Detail key={one} id={one} menu={menu.items} start={(s) => start({ schedule: s, as: 'real' })} /> : (
            <Tabs label={t('tabs')} value={tab} onChange={(v) => setParams({ tab: v === 'schedules' ? undefined : v, show: undefined, search: undefined })}
              tabs={[{ id: 'schedules', label: t('tab.schedules') }, { id: 'runs', label: t('tab.runs') }, ...(manage ? [{ id: 'tables', label: t('tab.tables') }] : [])]}>
              {tab === 'runs' ? <Runs /> : tab === 'tables' ? <Tables schedules={list.data?.schedules ?? []} /> : <Schedules list={list} menu={menu.items} />}
            </Tabs>
          )}
      {starting && <RunDialog key={starting.schedule.id + starting.as} {...starting} onClose={() => start(null)} />}
      {menu.asked && <GiveBack schedule={menu.asked} onClose={menu.close} give={menu.give} />}
    </div>
  );
}

function Schedules({ list, menu }: { list: ReturnType<typeof useWish<Listing>>; menu: (s: Schedule) => MenuItem[] }) {
  const t = useT('aut');
  const { params, setParams } = useWindow();
  const search = String(params.search ?? '');
  const found = (list.data?.schedules ?? []).filter((s) => !search || `${s.name} ${workOf(s.what)} ${s.ownerName} ${s.projectName ?? ''} ${s.words}`.toLowerCase().includes(search.toLowerCase()));
  const columns: Column<Schedule>[] = [
    { id: 'name', header: t('column.name'), value: (s) => s.name, cell: (s) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{s.name}</span>{s.projectName && <Badge>{s.projectName}</Badge>}</span> },
    { id: 'state', header: t('column.last'), value: (s) => s.running?.state ?? s.last?.state ?? '', cell: (s) => <StandOf of={s} />, width: 210 },
    { id: 'when', header: t('column.when'), value: (s) => s.words, width: 210, hideBelow: 620 },
    { id: 'next', header: t('column.next'), value: (s) => s.next, cell: (s) => <Time at={s.next} />, width: 130, hideBelow: 480 },
    { id: 'duration', header: t('column.duration'), value: (s) => s.usualMs, cell: (s) => (s.usualMs ? format.duration(s.usualMs) : ''), width: 100, align: 'end', hideBelow: 820 },
    { id: 'owner', header: t('column.owner'), value: (s) => s.ownerName, width: 130, hideBelow: 720 },
  ];
  const add = list.data?.new ? { label: t('new'), icon: Plus, run: () => setParams({ edit: 'new' }) } : undefined;
  return (
    <Page toolbar={
      <Toolbar label={t('app.title')}>
        <SearchInput label={t('search')} value={search} onChange={(v) => setParams({ search: v || undefined }, { replace: true })} />
        <Toolbar.Space />
        {add && <Button variant="primary" icon={Plus} onClick={add.run}>{t('new')}</Button>}
      </Toolbar>}>
      <View state={list} isEmpty={() => found.length === 0} search={search ? { text: search, clear: () => setParams({ search: undefined }) } : undefined} empty={{ title: t('empty.title'), body: t('empty.body'), action: add }}>
        {() => <Table label={t('tab.schedules')} rows={found} rowKey={(s) => s.id} columns={columns} menu={([s]) => menu(s!)} summary={t('count', { count: found.length })} onOpen={(s) => setParams({ schedule: s.id, run: undefined })} />}
      </View>
    </Page>
  );
}

function GiveBack({ schedule: s, onClose, give }: { schedule: Schedule; onClose: () => void; give: { run(i: { id: string; name: string }): Promise<unknown>; busy: boolean } }) {
  const t = useT('aut');
  return (
    <Dialog open onClose={onClose} title={t('giveAsk.title', { name: s.name })} description={t('giveAsk.body')}>
      <Form submit={t('giveAsk.verb')} cancel={t('giveAsk.keep')} onCancel={onClose} busy={give.busy} onSubmit={async () => { await give.run({ id: s.id, name: s.name }); onClose(); }}>{null}</Form>
    </Dialog>
  );
}
