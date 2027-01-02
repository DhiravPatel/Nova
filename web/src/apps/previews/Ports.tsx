import { AppWindow, CircleHelp, Share2, SquareArrowOutUpRight } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useCan, useStream, useWindow } from '@/sdk';
import { Badge, Button, Page, SearchInput, Select, streamState, Switch, Table, Time, Toolbar, Tooltip, View, type Column } from '@/ui';
import { keepPlace, ReachOf, useOpen, useWords, usualPlace } from './parts.tsx';
import { Share } from './Share.tsx';
import type { Port, Ports as List } from './types.ts';
import { WorldHint } from './World.tsx';

/** What listens on this server, whose it is, and who can reach it (PRV-01). */
export function Ports() {
  const t = useT('prv');
  const words = useWords();
  const { params, setParams } = useWindow();
  const { inTab } = useOpen();
  const may = useCan('previews.open');
  const mayShare = useCan('previews.share');
  const [share, setShare] = useState<number>();
  const search = String(params.search ?? '');
  const project = String(params.project ?? '');
  const all = params.all === true;
  const sort = ['port', 'program'].includes(String(params.sort)) ? String(params.sort) : 'reach';
  const [list, setList] = useState<List>();
  const live = useStream<List>('ports.watch', { show: all || search ? 'all' : 'own', sort }, setList, { shared: true });
  const state = streamState(live, list);
  const found = (list?.ports ?? []).filter((p) => (!project || p.project?.id === project) && (!search || `${p.port} ${words(p)} ${p.program ?? ''} ${p.project?.name ?? ''} ${p.account ?? ''}`.toLowerCase().includes(search.toLowerCase())));
  const preview = (p: Port) => setParams({ tab: undefined, port: p.port, path: undefined, search: undefined });
  const open = (p: Port) => { if (usualPlace() === 'tab') void inTab({ port: p.port }); else preview(p); };
  const why = (p: Port) => (!may ? t('closed.right') : p.closed ? t(`closed.${p.closed}`) : undefined);
  const columns: Column<Port>[] = [
    { id: 'port', header: t('column.port'), value: (p) => p.port, sortable: false, cell: (p) => (
      <span className="flex min-w-0 items-center gap-2"><span className="font-mono">{p.port}</span><span className="truncate">{words(p)}</span>{p.new && <Badge tone="info">{t('new')}</Badge>}{p.project && <Badge>{p.project.name}</Badge>}</span>
    ) },
    { id: 'reach', header: t('column.reach'), value: (p) => t(`reach.${p.reach}`), sortable: false, cell: (p) => (
      <Tooltip text={t(p.around ? 'reach.around' : `reach.${p.reach}Long`, { addresses: p.addresses.join(', ') })}><span><ReachOf reach={p.reach} /></span></Tooltip>
    ), width: 190 },
    { id: 'program', header: t('column.program'), value: (p) => (p.hidden ? '' : p.maybe?.length ? t('oneOf', { names: p.maybe.join(', ') }) : (p.program ?? '')), sortable: false, mono: true, width: 150, hideBelow: 620 },
    { id: 'account', header: t('account'), value: (p) => p.account, sortable: false, width: 110, hideBelow: 760 },
    { id: 'started', header: t('started'), value: (p) => p.started, sortable: false, cell: (p) => <Time at={p.started} />, width: 120, hideBelow: 860 },
  ];
  return (
    <Page toolbar={<>
      <WorldHint />
      <Toolbar label={t('tab.ports')}>
        <SearchInput label={t('search')} value={search} onChange={(v) => setParams({ search: v }, { replace: true })} />
        <Switch checked={all} onChange={(on) => setParams({ all: on || undefined }, { replace: true })} label={list?.others ? t('allMore', { count: list.others }) : t('all')} />
        <Toolbar.Space />
        <Select small label={t('sort.label')} value={sort} onChange={(v) => setParams({ sort: v === 'reach' ? undefined : v }, { replace: true })}
          options={[{ value: 'reach', label: t('sort.reach') }, { value: 'port', label: t('sort.port') }, { value: 'program', label: t('sort.program') }]} />
      </Toolbar></>}>
      <View state={state} isEmpty={() => found.length === 0} search={search ? { text: search, clear: () => setParams({ search: undefined }) } : undefined}
        empty={{ title: t('empty.title'), body: t(list?.others ? 'empty.others' : 'empty.body'), action: all ? undefined : { label: t('empty.all'), run: () => setParams({ all: true }) } }}>
        {() => (
          <Table label={t('tab.ports')} rows={found} rowKey={(p) => `${p.port} ${p.account ?? ''} ${p.addresses.join(' ')}`} columns={columns} summary={t('count', { count: found.length })}
            scope={`${all} ${search} ${project}`} onOpen={(p) => (why(p) ? setParams({ conflict: p.port }) : open(p))}
            menu={([p]) => [
              { label: t('open'), icon: AppWindow, disabledReason: why(p!), run: () => { keepPlace('window'); preview(p!); } },
              { label: t('openTab'), icon: SquareArrowOutUpRight, disabledReason: why(p!), run: () => { keepPlace('tab'); void inTab({ port: p!.port }); } },
              { label: t('share.verb'), icon: Share2, disabledReason: mayShare ? why(p!) : t('share.right'), run: () => setShare(p!.port) },
              'divider',
              { label: t('who'), icon: CircleHelp, run: () => setParams({ conflict: p!.port }) },
            ]} />
        )}
      </View>
      {project && <div className="p-(--pad)"><Button variant="quiet" onClick={() => setParams({ project: undefined })}>{t('allProjects')}</Button></div>}
      {share && <Share port={share} onClose={() => setShare(undefined)} />}
    </Page>
  );
}
