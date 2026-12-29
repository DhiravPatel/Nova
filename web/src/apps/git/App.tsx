import { ArrowDownToLine, ArrowUpFromLine, FolderGit2, GitBranch, RefreshCw } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, invalidate, useWindow, useWish, wish, type Params } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Dialog, Field, Form, IconButton, Menu, Notice, Page, Table, Tabs, TextInput, Toolbar, View } from '@/ui';
import { Changes } from './Changes.tsx';
import { CloneDialog } from './dialogs.tsx';
import { ExchangePanel, useExchange } from './Exchange.tsx';
import { HistoryTab, PointsTab } from './History.tsx';
import type { Status, Where } from './types.ts';

const tabs = ['changes', 'history', 'points'] as const;

export default function App() {
  const { params, setParams } = useWindow();
  const project = typeof params.project === 'string' ? params.project : '';
  const dir = typeof params.dir === 'string' ? params.dir : '';
  const where = useMemo<Where | null>(() => (project ? { project } : dir ? { dir } : null), [project, dir]);
  const open = (w: Where) => setParams({ project: w.project, dir: w.dir, tab: undefined, commit: undefined, clone: undefined });
  return (
    <>
      {where ? <Repository key={project || dir} where={where} /> : <Chooser open={open} />}
      {params.clone === true && <CloneDialog onClose={() => setParams({ clone: undefined }, { replace: true })} onOpen={(d) => open({ dir: d })} />}
    </>
  );
}

interface Listed { projects: { id: string; name: string; dir: string; mine: boolean }[] }

function Chooser({ open }: { open: (w: Where) => void }) {
  const t = useT('git');
  const { setParams } = useWindow();
  const list = useWish<Listed>('projects.list', {}, { on: 'project.*', enabled: can('projects.read') });
  const [asking, setAsking] = useState(false);
  const [path, setPath] = useState('');
  const clone = () => setParams({ clone: true });
  return (
    <Page toolbar={
      <Toolbar label={t('app.title')}>
        <Button icon={FolderGit2} onClick={() => setAsking(true)}>{t('choose.folder')}</Button>
        <Toolbar.Space />
        <Button variant="primary" onClick={clone}>{t('clone.go')}</Button>
      </Toolbar>}>
      <View state={list} isEmpty={(l) => !l.projects.some((p) => p.mine)} empty={{ title: t('choose.empty'), body: t('choose.emptyBody'), icon: GitBranch, action: { label: t('clone.go'), run: clone }, more: { label: t('choose.folder'), run: () => setAsking(true) } }}>
        {(l) => <Table label={t('choose.title')} rows={l.projects.filter((p) => p.mine)} rowKey={(p) => p.id} fileName={false} onOpen={(p) => open({ project: p.id })}
          columns={[{ id: 'name', header: t('choose.project'), value: (p) => p.name }, { id: 'dir', header: t('choose.place'), value: (p) => display(p.dir), mono: true, hideBelow: 480 }]} />}
      </View>
      {asking && (
        <Dialog open onClose={() => setAsking(false)} title={t('choose.folder')}>
          <Form submit={t('choose.open')} onCancel={() => setAsking(false)} onSubmit={() => { setAsking(false); open({ dir: path.trim() }); }}>
            <Field label={t('choose.path')} hint={t('choose.pathHint')} required check={() => (path && !path.startsWith('/') ? t('choose.pathWrong') : null)}><TextInput mono autoFocus value={path} onChange={setPath} /></Field>
          </Form>
        </Dialog>
      )}
    </Page>
  );
}

function Repository({ where }: { where: Where }) {
  const t = useT('git');
  const { params, setParams, setTitle } = useWindow();
  const tab = tabs.find((x) => x === params.tab) ?? 'changes';
  const status = useWish<Status>('git.status', where, { on: ['git.*', 'file.*', 'project.imported'], everyMs: 15_000 });
  const ex = useExchange(where);
  const s = status.data;
  const name = s?.name ?? '';
  useEffect(() => {
    setTitle(name);
    return () => setTitle('');
  }, [name, setTitle]);
  useNews(where, s?.remote ? s.fetchMinutes : 0);
  const both = !!s && s.ahead > 0 && s.behind > 0;
  const busy = ex.turn?.busy;
  const none = status.fault?.code === 'GIT-NO-REPOSITORY';
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Toolbar label={t('repository')}>
        <GitBranch size={16} aria-hidden className="text-soft" />
        <strong className="max-w-60 truncate">{s ? display(s.name) : ''}</strong>
        {s && <Badge>{s.branch ? display(s.branch) : t('noBranch')}</Badge>}
        <Toolbar.Space />
        {s?.remote && <IconButton icon={RefreshCw} label={t('exchange.look')} onClick={() => ex.start('fetch')} />}
        {s && s.behind > 0 && (both
          ? <Menu label={t('exchange.receive', { count: s.behind })} trigger={<Button icon={ArrowDownToLine} busy={busy && ex.turn?.verb === 'receive'}>{t('exchange.receive', { count: s.behind })}</Button>}
              items={[false, true].map((onTop) => ({ label: t(onTop ? 'exchange.onTop' : 'exchange.combine'), checked: s.onTop === onTop, run: () => ex.start('receive', { onTop }) }))} />
          : <Button icon={ArrowDownToLine} busy={busy && ex.turn?.verb === 'receive'} onClick={() => ex.start('receive')}>{t('exchange.receive', { count: s.behind })}</Button>)}
        {s?.head && <Button icon={ArrowUpFromLine} busy={busy && ex.turn?.verb === 'send'} onClick={() => ex.start('send')}
          disabledReason={s.remote && s.upstream && s.ahead === 0 ? t('exchange.allSent') : undefined}>{t('exchange.send', { count: s.upstream ? s.ahead : s.unsent })}</Button>}
      </Toolbar>
      <ExchangePanel where={where} ex={ex} />
      {s?.doing && <div className="border-b border-line p-(--pad)"><Notice tone="warning" title={t(`doing.${s.doing}`)}>{t('doing.body')}</Notice></div>}
      <div className="min-h-0 flex-1">
        <Tabs label={t('parts')} value={tab} onChange={(v) => setParams({ tab: v === 'changes' ? undefined : v, commit: undefined, file: undefined } as Params)}
          tabs={[{ id: 'changes', label: t('tab.changes'), mark: s ? s.total : undefined }, { id: 'history', label: t('tab.history') }, { id: 'points', label: t('tab.points') }]}>
          {tab === 'changes' || none ? <Changes where={where} status={status} /> : tab === 'history' ? <HistoryTab where={where} unsent={s?.unsent ?? 0} /> : <PointsTab where={where} />}
        </Tabs>
      </div>
    </div>
  );
}

/** Looks for news in the background, as the setting says, while the window is visible. It never asks for anything. */
function useNews(where: Where, minutes: number) {
  const { visible } = useWindow();
  useEffect(() => {
    if (!minutes || !visible) return;
    const x = setInterval(() => void wish('git.fetch', where).then(() => invalidate('git.status'), () => undefined), minutes * 60_000);
    return () => clearInterval(x);
  }, [where, minutes, visible]);
}
