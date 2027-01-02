import { useState } from 'react';
import { FolderInput, FolderKanban, Package, ScanSearch, Play, Plus, SquareStop } from 'lucide-react';
import { useT } from '@/i18n';
import { can, openApp, openObject, useAction, useWindow } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Page, SearchInput, Table, Time, Toolbar, View, type MenuItem } from '@/ui';
import { CreateDialog, Making, type Made } from './Create.tsx';
import { DeleteDialog } from './Delete.tsx';
import { Home } from './Home.tsx';
import { ImportDialog } from './Import.tsx';
import { RuntimesPage } from './Runtimes.tsx';
import type { Project } from './types.ts';
import { isUp, Others, pageOf, ProjectMark, useProjects, useStack, useStop } from './work.tsx';

export default function App() {
  const { params, setParams } = useWindow();
  const state = useProjects();
  const id = typeof params.project === 'string' ? params.project : '';
  // Work that has begun is not part of the address: after a reload the project itself shows it, not an empty form.
  const [made, setMade] = useState<Made>();
  const open = (project: string) => setParams({ project, create: undefined, import: undefined, runtimes: undefined, template: undefined, folder: undefined, tab: undefined });
  const project = state.data?.find((p) => p.id === id);
  return (
    <>
      {params.runtimes === true ? <RuntimesPage back={() => setParams({ runtimes: undefined })} />
        : id ? <Home key={id} id={id} project={project} state={state} back={() => setParams({ project: undefined, tab: undefined, part: undefined })} />
          : <ProjectList state={state} open={open} />}
      {made && <Making made={made} onClose={() => setMade(undefined)} onOpen={(p) => { setMade(undefined); open(p); }} />}
      {params.create === true && !made && <CreateDialog first={typeof params.template === 'string' ? params.template : ''} onMade={(m) => { setMade(m); setParams({ create: undefined, template: undefined }, { replace: true }); }} onClose={() => setParams({ create: undefined, template: undefined }, { replace: true })} onImport={(folder) => setParams({ create: undefined, template: undefined, import: true, folder }, { replace: true })} />}
      {params.import === true && <ImportDialog folder={typeof params.folder === 'string' ? params.folder : ''} onClose={() => setParams({ import: undefined, folder: undefined }, { replace: true })} onOpen={open} />}
      {typeof params.remove === 'string' && <DeleteDialog id={params.remove} onClose={() => setParams({ remove: undefined }, { replace: true })} onDone={() => setParams({ remove: undefined, project: undefined, tab: undefined })} />}
    </>
  );
}

const urgency = { degraded: 0, incomplete: 1, creating: 2, running: 3, ready: 4, archived: 5 };

function ProjectList({ state, open }: { state: ReturnType<typeof useProjects>; open: (id: string) => void }) {
  const t = useT('prj');
  const { params, setParams } = useWindow();
  const { stop } = useStop();
  const stackOf = useStack();
  const start = useAction<{ project: string }>('projects.start', { onDone: (_, i) => open(i.project) });
  const search = String(params.search ?? '');
  const words = search.toLowerCase().split(/\s+/).filter(Boolean);
  const rows = (state.data ?? []).filter((p) => { const text = `${p.name} ${p.dir} ${p.language} ${p.framework}`.toLowerCase(); return words.every((w) => text.includes(w)); })
    .sort((a, b) => urgency[a.state] - urgency[b.state] || b.activeAt.localeCompare(a.activeAt));
  const make = can('projects.create');
  const menu = ([p]: Project[]): MenuItem[] => {
    if (!p) return [];
    const page = pageOf(p);
    return [
      { label: t('open'), run: () => open(p.id) },
      ...(page && can('previews.open') ? [{ label: t('home.page'), run: () => openApp('previews', { port: page.real ?? page.number }) }] : []),
      ...((p.mine || p.runs) && p.trusted && p.state !== 'archived' && can('projects.run') ? [isUp(p) ? { label: t('stop.go'), icon: SquareStop, run: () => stop({ project: p.id, name: p.name }) } : { label: t('start.go'), icon: Play, run: () => start.run({ project: p.id }) }] : []),
      ...(can('files.read') ? [{ label: t('home.folder'), run: () => openObject({ kind: 'folder', id: p.dir, name: p.name }) }] : []),
      ...(p.mine && can('projects.delete') ? [{ label: t('delete.menu'), danger: true, run: () => setParams({ remove: p.id }, { replace: true }) }] : []),
    ];
  };
  return (
    <Page toolbar={
      <Toolbar label={t('app.title')}>
        <SearchInput label={t('list.search')} value={search} onChange={(v) => setParams({ search: v }, { replace: true })} />
        <Toolbar.Space />
        {can('runtimes.read') && <Button icon={Package} onClick={() => setParams({ runtimes: true })}>{t('runtimes.title')}</Button>}
        {make && can('server.adopt') && <Button icon={ScanSearch} onClick={() => openApp('welcome', { tab: 'found' })}>{t('adopt')}</Button>}
        {make && <Button icon={FolderInput} onClick={() => setParams({ import: true })}>{t('import.go')}</Button>}
        {make && <Button variant="primary" icon={Plus} onClick={() => setParams({ create: true })}>{t('create.go')}</Button>}
      </Toolbar>}>
      <View state={state} isEmpty={() => rows.length === 0} search={search ? { text: search, clear: () => setParams({ search: undefined }) } : undefined}
        empty={{ icon: FolderKanban, title: t('list.empty'), body: t('list.emptyBody'), ...(make && { action: { label: t('create.go'), run: () => setParams({ create: true }) }, more: { label: t('import.go'), run: () => setParams({ import: true }) } }) }}>
        {() => (
          <Table label={t('app.title')} rows={rows} rowKey={(p) => p.id} fileName={false} sortedByServer onOpen={(p) => open(p.id)} menu={menu} summary={t('list.count', { count: rows.length })}
            columns={[
              { id: 'name', header: t('list.name'), value: (p) => p.name, sortable: false },
              { id: 'state', header: t('list.state'), value: (p) => p.state, sortable: false, cell: (p) => <span className="flex flex-wrap items-center gap-x-2"><ProjectMark project={p} /><Others id={p.id} /></span>, width: 190 },
              { id: 'stack', header: t('list.stack'), value: (p) => stackOf(p), sortable: false, width: 150, hideBelow: 620 },
              { id: 'port', header: t('list.port'), value: (p) => p.ports.map((x) => x.actual ?? x.port).join(', '), sortable: false, width: 100, mono: true, hideBelow: 720 },
              { id: 'dir', header: t('home.folderLabel'), value: (p) => display(p.dir), sortable: false, mono: true, width: 260, hideBelow: 960 },
              { id: 'active', header: t('list.active'), value: (p) => p.activeAt, sortable: false, cell: (p) => <Time at={p.activeAt} />, width: 130, hideBelow: 820 },
            ]} />
        )}
      </View>
    </Page>
  );
}
