import { ArrowDownUp, FolderOpen, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, useJobs, isOver, useWindow } from '@/sdk';
import { Count, Dialog, Tabs } from '@/ui';
import { CompressDialog, ExtractDialog } from './Archive.tsx';
import { type Made } from './Browser.tsx';
import { CompareDialog, Folders } from './Folders.tsx';
import { FactsDialog } from './Facts.tsx';
import { RightsDialog } from './Rights.tsx';
import { DownloadDialog, RenameDialog, SendDialog, UploadQuestion } from './dialogs.tsx';
import { Transfers } from './Transfers.tsx';
import { Trash } from './Trash.tsx';
import { uploads } from './uploads.ts';
import { LeftList, useWork, Watch, type Task } from './work.tsx';

export default function Files() {
  const t = useT('fil');
  const { params, setParams } = useWindow();
  const tab = ['transfers', 'trash'].includes(String(params.tab)) ? String(params.tab) : 'files';
  const [task, setTask] = useState<Task | null>(null);
  const [made, setMade] = useState<Made | null>(null);
  const work = useWork(setTask);
  const mine = uploads.use();
  const jobs = useJobs();
  const own = new Set(mine.map((u) => u.job));
  const running = mine.filter((u) => !['done', 'failed', 'stopped'].includes(u.state)).length + [...jobs.values()].filter((j) => j.kind.startsWith('files.') && !isOver(j) && !own.has(j.id)).length;
  const question = mine.find((u) => u.state === 'asking');
  const close = () => setTask(null);
  // The search and the dock open the dialog through the address.
  const isNew = task?.is === 'new' || (params.dialog === 'new' && can('files.write'));
  const closeNew = () => {
    close();
    if (params.dialog) setParams({ dialog: undefined }, { replace: true });
  };
  return (
    <>
      <Tabs label={t('app.title')} value={tab} onChange={(v) => setParams({ tab: v === 'files' ? undefined : v })} tabs={[
        { id: 'files', label: t('tab.files'), icon: FolderOpen },
        { id: 'transfers', label: t('tab.transfers'), icon: ArrowDownUp, mark: <Count value={running} label={t('tab.running', { count: running })} /> },
        { id: 'trash', label: t('tab.trash'), icon: Trash2 },
      ]}>
        {tab === 'files' ? <Folders work={work} open={setTask} busy={!!task || !!question || isNew} isNew={isNew} closeNew={closeNew} made={made} setMade={setMade} /> : tab === 'transfers' ? <Transfers /> : <Trash open={setTask} />}
      </Tabs>
      {task?.is === 'rename' && <RenameDialog folder={task.folder} names={task.names} onClose={close} onDone={(names) => setMade({ folder: task.folder, names })} />}
      {task?.is === 'send' && <SendDialog {...task} work={work} onClose={close} />}
      {task?.is === 'download' && <DownloadDialog paths={task.paths} measured={task.measured} onClose={close} />}
      {task?.is === 'rights' && <RightsDialog key={task.paths.join()} paths={task.paths} onClose={close} />}
      {task?.is === 'facts' && <FactsDialog paths={task.paths} open={setTask} onClose={close} />}
      {task?.is === 'compress' && <CompressDialog paths={task.paths} onClose={close} />}
      {task?.is === 'extract' && <ExtractDialog path={task.path} only={task.only} onClose={close} />}
      {task?.is === 'compare' && <CompareDialog left={task.left} right={task.right} work={work} onClose={close} />}
      {task?.is === 'left' && <Dialog open onClose={close} title={task.title} description={task.count > task.left.length ? t('left.first', { shown: task.left.length, count: task.count }) : undefined}><LeftList left={task.left} /></Dialog>}
      {question && <UploadQuestion key={question.key} upload={question} />}
      <Watch open={setTask} />
    </>
  );
}
