import { PackagePlus, Trash2 } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Dialog, Empty, KeyValue, Notice, Page, SearchInput, Segmented, Select, Table, Time, Toolbar, Tooltip, View, type Column } from '@/ui';
import { has, real, useShop } from './shop.tsx';
import type { Found, Installed, Results, Source, Sources } from './types.ts';

/** PKG-01 and PKG-02: what is here, and what could be. */
export function Software() {
  const t = useT('packages');
  const { params, setParams } = useWindow();
  const view = params.view === 'sources' ? 'sources' : 'here';
  const find = String(params.find ?? '');
  const head = (
    <>
      <Segmented label={t('software.where')} value={view} onChange={(v) => setParams({ view: v === 'here' ? undefined : v })} options={[{ value: 'here', label: t('software.here') }, { value: 'sources', label: t('software.sources') }]} />
      <SearchInput key={view} label={t(`software.search.${view}`)} value={find} delayMs={view === 'sources' ? 400 : 150} autoFocus={view === 'sources'} onChange={(v) => setParams({ find: v }, { replace: true })} />
    </>
  );
  return view === 'here' ? <Here find={find} head={head} /> : <Shelf find={find} head={head} />;
}

const nameOf = (l: Source[] | undefined, id: string) => l?.find((s) => s.id === id)?.name;

function Here({ find, head }: { find: string; head: React.ReactNode }) {
  const t = useT('packages');
  const { stop, plan } = useShop();
  const { params, setParams } = useWindow();
  const along = params.along === true;
  const state = useWish<Installed[]>('packages.installed', {}, { on: ['package.*', 'update.finished'] });
  const sources = useWish<Sources>('packages.sources', {}, { on: 'package.*' }).data?.list;
  const [chosen, setChosen] = useState<string[]>([]);
  const [one, setOne] = useState<Installed | null>(null);
  const may = can('packages.remove');
  const key = (p: Installed) => `${p.name} ${p.arch}`;
  const list = useMemo(() => (state.data ?? []).filter((p) => (along || find !== '' || p.chosen) && `${p.name} ${p.summary}`.toLowerCase().includes(find.toLowerCase())), [state.data, along, find]);
  const picked = list.filter((p) => chosen.includes(key(p)) && !p.vital);
  const from = (p: Installed) => nameOf(sources, p.source) ?? (p.source || t('software.noSource'));
  const remove = (l: Installed[]) => plan({ do: 'remove', packages: l.map((p) => ({ name: p.name })) });
  const columns: Column<Installed>[] = [
    { id: 'name', header: t('updates.name'), value: (p) => p.name, sortable: true, cell: (p) => (
      <span className="flex min-w-0 items-center gap-2"><span className="truncate">{p.name}</span><span className="truncate text-small text-soft">{p.summary}</span>
        {p.vital && <Tooltip text={t('software.vitalWhy')}><span><Badge tone="info">{t('software.vital')}</Badge></span></Tooltip>}{p.held && <Badge>{t('software.held')}</Badge>}</span>
    ) },
    { id: 'from', header: t('software.from'), value: from, width: 190, hideBelow: 620, sortable: true },
    { id: 'version', header: t('updates.version'), value: (p) => p.version, mono: true, width: 190, hideBelow: 780 },
    { id: 'size', header: t('updates.size'), value: (p) => p.size, cell: (p) => format.bytes(p.size), align: 'end', width: 100, sortable: true },
  ];
  return (
    <Page toolbar={
      <Toolbar label={t('tab.software')}>
        {head}
        <Checkbox checked={along} onChange={(v) => setParams({ along: v || undefined }, { replace: true })} label={t('software.along')} />
        <Toolbar.Space />
        {may && picked.length > 0 && <Button icon={Trash2} disabledReason={stop} onClick={() => remove(picked)}>{t('software.remove', { count: picked.length })}</Button>}
      </Toolbar>
    }>
      <View state={state} isEmpty={() => list.length === 0}
        empty={find ? { title: t('software.noMatch'), action: { label: t('software.instead'), run: () => setParams({ view: 'sources' }) }, more: { label: t('software.clear'), run: () => setParams({ find: undefined }) } } : { title: t('software.nothing'), action: { label: t('software.along'), run: () => setParams({ along: true }) } }}>
        {() => <Table label={t('software.here')} rows={list} rowKey={key} columns={columns} selectable={may} selection={chosen} onSelection={setChosen} onOpen={setOne} summary={t('software.count', { count: list.length, size: format.bytes(list.reduce((n, p) => n + p.size, 0)) })} />}
      </View>
      {one && (
        <Dialog open onClose={() => setOne(null)} title={one.name} description={one.summary} footer={
          <>
            <Button onClick={() => setOne(null)}>{t('close')}</Button>
            {may && <Button variant="danger" icon={Trash2} disabledReason={one.vital ? t('software.vitalWhy') : stop} onClick={() => { remove([one]); setOne(null); }}>{t('software.removeOne', { name: one.name })}</Button>}
          </>
        }>
          <KeyValue items={[
            { label: t('updates.version'), value: one.version, copy: one.version }, { label: t('updates.size'), value: format.bytes(one.size) }, { label: t('software.from'), value: from(one) },
            { label: t('software.reason'), value: t(one.chosen ? 'software.onPurpose' : 'software.companion') },
          ]} />
        </Dialog>
      )}
    </Page>
  );
}

function Shelf({ find, head }: { find: string; head: React.ReactNode }) {
  const t = useT('packages');
  const { stop, plan } = useShop();
  const { params, setParams } = useWindow();
  const from = params.from === 'all' ? 'all' : 'system';
  const text = find.trim();
  const ready = text.length >= 2;
  const state = useWish<Results>('packages.search', { text, from }, { enabled: ready, keep: true, on: 'package.*' });
  const sources = useWish<Sources>('packages.sources', {}, { on: 'package.*' }).data?.list;
  const [chosen, setChosen] = useState<string[]>([]);
  const [one, setOne] = useState<Found | null>(null);
  const may = can('packages.install');
  const picked = (state.data?.list ?? []).filter((f) => chosen.includes(f.name) && !f.installed);
  const install = (l: Found[]) => plan({ do: 'install', packages: l.map((f) => ({ name: f.name })) });
  const d = state.data;
  const columns: Column<Found>[] = [
    { id: 'name', header: t('updates.name'), value: (f) => f.name, cell: (f) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{f.name}</span><span className="truncate text-small text-soft">{f.summary}</span></span> },
    { id: 'state', header: t('search.state'), width: 180, value: (f) => (f.installed ? t('search.installed') : ''), cell: (f) => <span className="flex gap-1.5">{f.installed && <Badge tone="success">{t('search.installed')}</Badge>}{f.foreign && <Badge tone="warning">{nameOf(sources, f.source) ?? t('search.foreign')}</Badge>}</span> },
    { id: 'version', header: t('updates.version'), value: (f) => f.version, mono: true, width: 190, hideBelow: 700 },
    { id: 'size', header: t('updates.size'), value: (f) => f.size, cell: (f) => format.bytes(f.size), align: 'end', width: 100, hideBelow: 520 },
  ];
  return (
    <Page toolbar={
      <Toolbar label={t('tab.software')}>
        {head}
        <Select small label={t('search.from')} value={from} onChange={(v) => setParams({ from: v === 'all' ? v : undefined })} options={[{ value: 'system', label: t('search.system') }, { value: 'all', label: t('search.all') }]} />
        <Toolbar.Space />
        {may && picked.length > 0 && <Button variant="primary" icon={PackagePlus} disabledReason={stop} onClick={() => install(picked)}>{t('search.install', { count: picked.length })}</Button>}
      </Toolbar>
    }>
      {!ready ? <Empty icon={PackagePlus} title={t('search.start')} body={t('search.startBody')} /> : (
        <div className="flex h-full min-h-0 flex-col">
          {d?.quiet && <div className="shrink-0 p-(--pad)"><Notice tone="warning" title={d.quiet.message}>{t('search.quiet')} {real(d.listsAt) && <Time at={d.listsAt} as="dateTime" />}</Notice></div>}
          {!!d?.foreign && from === 'system' && d.list.length > 0 && <div className="shrink-0 p-(--pad)"><Notice title={t('search.hidden', { count: d.foreign })} action={{ label: t('search.showAll'), run: () => setParams({ from: 'all' }) }} /></div>}
          <div className="min-h-0 flex-1">
            <View state={state} isEmpty={(x) => x.list.length === 0}
              empty={{ title: t('search.none', { text }), body: d?.foreign ? t('search.hidden', { count: d.foreign }) : t('search.noneBody'), action: d?.foreign ? { label: t('search.showAll'), run: () => setParams({ from: 'all' }) } : { label: t('software.clear'), run: () => setParams({ find: undefined }) } }}>
              {(x) => <Table label={t('software.sources')} rows={x.list} rowKey={(f) => f.name} columns={columns} sortedByServer scope={`${text} ${from}`} selectable={may} selection={chosen} onSelection={setChosen} onOpen={setOne} summary={t('search.count', { count: x.list.length })} />}
            </View>
          </div>
        </div>
      )}
      {one && (
        <Dialog open onClose={() => setOne(null)} title={one.name} description={one.summary} footer={
          <>
            <Button onClick={() => setOne(null)}>{t('close')}</Button>
            {may && !one.installed && <Button variant="primary" icon={PackagePlus} disabledReason={stop} onClick={() => { install([one]); setOne(null); }}>{t('search.look')}</Button>}
          </>
        }>
          <div className="flex flex-col gap-3">
            {one.foreign && <Notice tone="warning" title={t('search.foreignTitle')}>{t('search.foreignBody')}</Notice>}
            {one.newer && <Notice title={t('search.old')} action={has(one.newer) ? { label: t('search.newerGo', { app: one.newer }), run: () => openApp(one.newer!) } : undefined}>{t('search.newer', { app: one.newer })}</Notice>}
            <KeyValue items={[
              { label: t('updates.version'), value: one.version }, ...(one.installed ? [{ label: t('search.installed'), value: one.installed }] : []), { label: t('updates.size'), value: format.bytes(one.size) },
              { label: t('software.from'), value: nameOf(sources, one.source) ?? one.source }, { label: t('search.why'), value: t('search.by', { by: one.by }) },
            ]} />
          </div>
        </Dialog>
      )}
    </Page>
  );
}
