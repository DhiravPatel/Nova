import { Bookmark, CalendarClock, Copy, History, Pencil, Play, Plus, Trash2, UserCheck } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useCan, useStream, useWindow, useWish, type WishState } from '@/sdk';
import { Badge, Button, Checkbox, Page, SearchInput, State, Table, Tabs, Time, Toolbar, View, type Column, type MenuItem } from '@/ui';
import { Edit } from './Edit.tsx';
import { Fill } from './Fill.tsx';
import { RiskOf } from './parts.tsx';
import type { Listing, Run, Snippet } from './types.ts';
import { Versions } from './Versions.tsx';

export default function App() {
  const t = useT('rbk');
  const { params, setParams } = useWindow();
  const write = useCan('runbooks.write');
  const [elsewhere, setElsewhere] = useState(false);
  const list = useWish<Listing>('snippets.list', { elsewhere: elsewhere || undefined }, { on: 'snippet.*', keep: true });
  useStream<{ n: number }>('snippets.watch', {}, (m) => m.n > 1 && list.retry());
  const [versions, setVersions] = useState<Snippet | null>(null);
  // A command of the terminal is taken out of the address at once, so that it does not stay in the layout.
  const [command, setCommand] = useState('');
  const given = typeof params.command === 'string' ? params.command : '';
  useEffect(() => {
    if (!given) return;
    setCommand(given);
    setParams({ command: undefined, edit: 'new', snippet: undefined }, { replace: true });
  }, [given, setParams]);
  const edit = String(params.edit ?? '');
  const copy = typeof params.from === 'string' ? params.from : '';
  const close = () => { setCommand(''); setParams({ edit: undefined, from: undefined }); };
  if (edit && write) {
    return (
      <View state={list}>
        {(l) => <Edit key={`${edit} ${copy} ${command}`} list={l} old={l.snippets.find((s) => s.id === (edit === 'new' ? copy : edit))} copy={edit === 'new'} command={command} onClose={close} />}
      </View>
    );
  }
  const tab = params.tab === 'runs' ? 'runs' : 'snippets';
  const snippet = typeof params.snippet === 'string' ? params.snippet : '';
  return (
    <div className="h-full min-h-0">
      <Tabs label={t('tabs')} value={tab} onChange={(v) => setParams({ tab: v === 'runs' ? v : undefined })} tabs={[{ id: 'snippets', label: t('tab.snippets') }, { id: 'runs', label: t('tab.runs') }]}>
        {tab === 'runs' ? <Runs /> : <Snippets list={list} elsewhere={elsewhere} onElsewhere={setElsewhere} onVersions={setVersions} />}
      </Tabs>
      {snippet && <Fill key={snippet} id={snippet} shell={typeof params.shell === 'string' ? params.shell : undefined} onClose={() => setParams({ snippet: undefined })} />}
      {versions && <Versions snippet={versions} onClose={() => setVersions(null)} />}
    </div>
  );
}

function Snippets({ list, elsewhere, onElsewhere, onVersions }: { list: WishState<Listing>; elsewhere: boolean; onElsewhere: (v: boolean) => void; onVersions: (s: Snippet) => void }) {
  const t = useT('rbk');
  const { params, setParams } = useWindow();
  const write = useCan('runbooks.write');
  const manage = useCan('people.manage');
  const schedule = useCan('automation.manage');
  const search = String(params.search ?? '');
  const words = search.trim().toLowerCase();
  const fits = (s: Snippet) => !words || `${s.name} ${s.purpose} ${s.command}`.toLowerCase().includes(words);
  const remove = useAction<{ id: string; name: string }>('snippets.remove', {
    invalidate: 'snippets.list', done: (_, i) => t('removed', { name: i.name }), undo: (_, i) => ({ action: 'snippets.return', input: { id: i.id } }),
  });
  const release = useAction<{ id: string; version: number; on: boolean }, Snippet>('snippets.release', { invalidate: ['snippets.list', 'snippets.fill'], done: (s, i) => t(i.on ? 'release.on' : 'release.off', { name: s.name }) });
  const columns: Column<Snippet>[] = [
    { id: 'name', header: t('column.name'), value: (s) => s.name, cell: (s) => <span className="flex min-w-0 items-center gap-2"><span className="truncate font-semibold">{s.name}</span>{s.released && <Badge tone="info">{t('release.badge')}</Badge>}{s.elsewhere && <Badge tone="warning">{s.system}</Badge>}</span> },
    { id: 'risk', header: t('column.risk'), value: (s) => s.risk, cell: (s) => <RiskOf risk={s.risk} />, width: 140 },
    { id: 'command', header: t('column.command'), value: (s) => s.command, mono: true, hideBelow: 620 },
    { id: 'by', header: t('column.by'), value: (s) => (s.mine ? t(`visible.${s.visible}`) : s.by), width: 140, hideBelow: 720 },
    { id: 'used', header: t('column.used'), value: (s) => s.used, cell: (s) => (s.used ? <Time at={s.used} /> : t('never')), width: 130, hideBelow: 820 },
  ];
  const open = (s: Snippet) => setParams({ snippet: s.id });
  const menu = ([s]: Snippet[]): MenuItem[] => s ? [
    { label: t('run.open'), icon: Play, run: () => open(s), disabledReason: s.elsewhere ? t('otherSystem') : undefined },
    ...(write ? [
      ...(s.mine ? [{ label: t('edit.open'), icon: Pencil, run: () => setParams({ edit: s.id }) }] : []),
      { label: t('edit.copy'), icon: Copy, run: () => setParams({ edit: 'new', from: s.id }) },
      ...(s.mine ? [{ label: t('versions.title'), icon: History, run: () => onVersions(s) }] : []),
    ] : []),
    ...(schedule && !s.elsewhere ? [{ label: t('schedule'), icon: CalendarClock, run: () => void openApp('automation', { edit: 'new', snippet: s.id, project: s.project, schedule: undefined }), disabledReason: s.blanks.some((b) => !b.default && !s.kept.includes(b.name)) ? t('scheduleBlanks') : undefined }] : []),
    ...(manage && (s.visible !== 'me' || s.released) ? [{ label: t(s.released ? 'release.take' : 'release.give'), icon: UserCheck, run: () => release.run({ id: s.id, version: s.version, on: !s.released }) }] : []),
    ...((s.mine && write) || manage ? ['divider' as const, { label: t('remove'), icon: Trash2, danger: true, run: () => remove.run({ id: s.id, name: s.name }) }] : []),
  ] : [];
  return (
    <Page toolbar={
      <Toolbar label={t('app.title')}>
        <SearchInput label={t('search')} value={search} onChange={(v) => setParams({ search: v || undefined }, { replace: true })} />
        {(elsewhere || !!list.data?.hidden) && <Checkbox checked={elsewhere} onChange={onElsewhere} label={t('elsewhere', { count: list.data?.hidden ?? 0 })} />}
        <Toolbar.Space />
        {write && <Button variant="primary" icon={Plus} onClick={() => setParams({ edit: 'new', from: undefined })}>{t('edit.new')}</Button>}
      </Toolbar>
    }>
      <View state={list} isEmpty={(l) => !l.snippets.some(fits)} search={words ? { text: search, clear: () => setParams({ search: undefined }, { replace: true }) } : undefined}
        empty={{ title: t('none'), body: t(write ? 'noneBody' : 'noneShared'), icon: Bookmark, action: write ? { label: t('edit.new'), run: () => setParams({ edit: 'new' }) } : undefined }}>
        {(l) => <Table label={t('app.title')} rows={l.snippets.filter(fits)} rowKey={(s) => s.id} columns={columns} onOpen={open} menu={menu} summary={t('count', { count: l.snippets.length, most: format.number(l.most) })} />}
      </View>
    </Page>
  );
}

const tones = { running: 'info', good: 'success', failed: 'danger', stopped: 'neutral', unknown: 'warning' } as const;
/** What this person has run, without the finished line, because it can contain what belongs to nobody else. */
function Runs() {
  const t = useT('rbk');
  const { setParams } = useWindow();
  const list = useWish<Run[]>('snippets.runs', {}, { on: 'snippet.*', keep: true });
  const columns: Column<Run>[] = [
    { id: 'name', header: t('column.name'), value: (r) => r.name },
    { id: 'state', header: t('column.result'), value: (r) => r.state, cell: (r) => <State tone={tones[r.state]}>{t(`state.${r.state}`, { code: r.code })}</State>, width: 190 },
    { id: 'place', header: t('column.place'), value: (r) => t(`place.${r.place}`), width: 160, hideBelow: 560 },
    { id: 'ms', header: t('column.time'), value: (r) => r.ms, cell: (r) => (r.state === 'running' || r.state === 'unknown' ? '–' : format.duration(r.ms)), align: 'end', width: 100, hideBelow: 640 },
    { id: 'at', header: t('column.at'), value: (r) => r.at, cell: (r) => <Time at={r.at} />, width: 130 },
  ];
  return (
    <View state={list} isEmpty={(l) => !l.length} empty={{ title: t('noRuns'), body: t('noRunsBody') }}>
      {(l) => <Table label={t('tab.runs')} rows={l} rowKey={(r) => r.id} columns={columns} menu={([r]) => [{ label: t('run.again'), icon: Play, run: () => setParams({ tab: undefined, snippet: r!.snippet }) }]} />}
    </View>
  );
}
