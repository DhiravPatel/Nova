import { ArrowDownToLine, ArrowUpFromLine, EyeOff, FolderGit2, GitBranch, History as Clock, KeyRound, MoreHorizontal, RefreshCw, Undo2 } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { can, invalidate, useWindow, useWish, wish, type Params } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Dialog, Field, Form, IconButton, Menu, Page, Table, Tabs, TextInput, Toolbar, View } from '@/ui';
import { AsidesTab } from './Asides.tsx';
import { BranchesTab } from './Branches.tsx';
import { Changes } from './Changes.tsx';
import { ConflictView, Unfinished } from './Combine.tsx';
import { CloneDialog } from './dialogs.tsx';
import { ExchangePanel, useExchange } from './Exchange.tsx';
import { HistoryTab, OriginView, PointsTab } from './History.tsx';
import { HostsDialog } from './Hosts.tsx';
import { IgnoreDialog } from './Ignore.tsx';
import { SecretsTab } from './Secrets.tsx';
import type { Status, Where } from './types.ts';
import { Formers, UndoDialog } from './Undo.tsx';

const tabs = ['changes', 'history', 'branches', 'asides', 'points', 'secrets'] as const;

export default function App() {
  const { params, setParams } = useWindow();
  const project = typeof params.project === 'string' ? params.project : '';
  const dir = typeof params.dir === 'string' ? params.dir : '';
  const where = useMemo<Where | null>(() => (project ? { project } : dir ? { dir } : null), [project, dir]);
  const open = (w: Where) => setParams({ project: w.project, dir: w.dir, tab: undefined, commit: undefined, clone: undefined, hosts: undefined, origin: undefined, file: undefined, aside: undefined, search: undefined });
  return (
    <>
      {where ? <Repository key={project || dir} where={where} /> : <Chooser open={open} />}
      {params.clone === true && <CloneDialog onClose={() => setParams({ clone: undefined }, { replace: true })} onOpen={(d) => open({ dir: d })} />}
      {params.hosts === true && <HostsDialog where={where ?? undefined} onClose={() => setParams({ hosts: undefined }, { replace: true })} />}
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
        <Button icon={KeyRound} onClick={() => setParams({ hosts: true })}>{t('hosts.title')}</Button>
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
  const [dialog, setDialog] = useState<'undo' | 'formers' | 'ignore'>();
  const shut = () => setDialog(undefined);
  const origin = typeof params.origin === 'string' ? params.origin : '';
  const name = s?.name ?? '';
  useEffect(() => {
    setTitle(name);
    return () => setTitle('');
  }, [name, setTitle]);
  useNews(where, s?.remote ? s.fetchMinutes : 0);
  const both = !!s && s.ahead > 0 && s.behind > 0;
  const busy = ex.turn?.busy;
  const none = status.fault?.code === 'GIT-NO-REPOSITORY';
  const conflicts = s?.files.filter((f) => f.kind === 'conflict').map((f) => f.path) ?? [];
  const file = conflicts.find((p) => p === params.file);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Toolbar label={t('repository')}>
        <GitBranch size={16} aria-hidden className="text-soft" />
        <strong className="max-w-60 truncate">{s ? display(s.name) : ''}</strong>
        {s && <Button small variant="quiet" onClick={() => setParams({ tab: 'branches', file: undefined })}>{s.branch ? display(s.branch) : t('noBranch')}</Button>}
        <Toolbar.Space />
        {s?.remote && <IconButton icon={RefreshCw} label={t('exchange.look')} onClick={() => ex.start('fetch')} />}
        {s && s.behind > 0 && (both
          ? <Menu label={t('exchange.receive', { count: s.behind })} trigger={<Button icon={ArrowDownToLine} busy={busy && ex.turn?.verb === 'receive'}>{t('exchange.receive', { count: s.behind })}</Button>}
              items={[false, true].map((onTop) => ({ label: t(onTop ? 'exchange.onTop' : 'exchange.combine'), checked: s.onTop === onTop, run: () => ex.start('receive', { onTop }) }))} />
          : <Button icon={ArrowDownToLine} busy={busy && ex.turn?.verb === 'receive'} onClick={() => ex.start('receive')}>{t('exchange.receive', { count: s.behind })}</Button>)}
        {s?.head && <Button icon={ArrowUpFromLine} busy={busy && ex.turn?.verb === 'send'} onClick={() => ex.start('send')}
          disabledReason={s.remote && s.upstream && s.ahead === 0 ? t('exchange.allSent') : undefined}>{t('exchange.send', { count: s.upstream ? s.ahead : s.unsent })}</Button>}
        {s && <Menu label={t('more.title')} trigger={<IconButton icon={MoreHorizontal} label={t('more.title')} />} items={[
          { label: t('undo.title.last'), icon: Undo2, run: () => setDialog('undo'), disabledReason: s.head ? undefined : t('history.empty') },
          { label: t('undo.formers'), icon: Clock, run: () => setDialog('formers'), disabledReason: s.head ? undefined : t('history.empty') },
          { label: t('list.title'), icon: EyeOff, run: () => setDialog('ignore') },
          { label: t('hosts.title'), icon: KeyRound, run: () => setParams({ hosts: true }) },
        ]} />}
      </Toolbar>
      <ExchangePanel where={where} ex={ex} upstream={s?.upstream} onTop={s?.onTop} />
      {s && <Unfinished where={where} status={s} />}
      <div className="min-h-0 flex-1">
        {origin ? <OriginView key={origin} where={where} path={origin} line={Number(params.line) || undefined} back={() => setParams({ origin: undefined, line: undefined })} /> : <Tabs label={t('parts')} value={tab} onChange={(v) => setParams({ tab: v === 'changes' ? undefined : v, commit: undefined, file: undefined, aside: undefined, search: undefined } as Params)}
          tabs={[{ id: 'changes', label: t('tab.changes'), mark: s ? s.total : undefined }, { id: 'history', label: t('tab.history') }, { id: 'branches', label: t('tab.branches') }, { id: 'asides', label: t('tab.asides'), mark: s?.aside || undefined }, { id: 'points', label: t('tab.points') }, { id: 'secrets', label: t('tab.secrets') }]}>
          {tab === 'changes' || none ? (file && !none ? <ConflictView key={file} where={where} path={file} root={s!.dir.replace(/\/$/, '')} files={conflicts} onPath={(p) => setParams({ file: p }, { replace: true })} /> : <Changes where={where} status={status} />)
            : tab === 'history' ? <HistoryTab where={where} unsent={s?.unsent ?? 0} root={s?.dir ?? ''} /> : tab === 'branches' ? <BranchesTab where={where} status={s} /> : tab === 'asides' ? <AsidesTab where={where} status={s} />
              : tab === 'secrets' ? <SecretsTab where={where} root={s?.dir.replace(/\/$/, '') ?? ''} /> : <PointsTab where={where} />}
        </Tabs>}
      </div>
      {dialog === 'undo' && <UndoDialog where={where} what="last" onClose={shut} />}
      {dialog === 'formers' && <Formers where={where} onClose={shut} />}
      {dialog === 'ignore' && <IgnoreDialog where={where} onClose={shut} />}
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
