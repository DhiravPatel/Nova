import { History as Clock, RotateCcw, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, KeyValue, Page, SearchInput, Section, Split, Table, Time, Toolbar, View, Empty } from '@/ui';
import { DiffView } from './DiffView.tsx';
import type { Commit, Diff, FileChange, History, Point, Where } from './types.ts';

const page = 100;

export function HistoryTab({ where, unsent }: { where: Where; unsent: number }) {
  const t = useT('git');
  const { params, setParams } = useWindow();
  const [most, setMost] = useState(page);
  const search = String(params.search ?? '');
  const list = useWish<History>('git.history', { ...where, search, limit: most }, { on: 'git.*', keep: true });
  const at = list.data?.commits.findIndex((c) => c.id === params.commit) ?? -1;
  const open = list.data?.commits[at];
  const undo = useAction<Where & { commit: string }, Commit>('git.commit.undo', { invalidate: ['git.status', 'git.history', 'git.news'], done: (c) => t('history.undone', { subject: display(c.subject) }) });
  return (
    <Page toolbar={<Toolbar label={t('tab.history')}><SearchInput label={t('history.search')} value={search} onChange={(v) => { setMost(page); setParams({ search: v, commit: undefined }, { replace: true }); }} /></Toolbar>}>
      <View state={list} isEmpty={(l) => l.commits.length === 0} search={search ? { text: search, clear: () => setParams({ search: undefined }) } : undefined} empty={{ icon: Clock, title: t('history.empty'), body: t('history.emptyBody') }}>
        {(l) => (
          <Split label={t('history.border')} size={420} min={260} detail={!!open} narrowBelow={680}
            start={<Table label={t('tab.history')} rows={l.commits} rowKey={(c) => c.id} fileName={false} sortedByServer onOpen={(c) => setParams({ commit: c.id, file: undefined })}
              onEnd={() => l.more && most < 1000 && setMost(most + page)}
              menu={([c]) => (!search && c!.id === l.commits[0]!.id && unsent > 0 ? [{ label: t('history.undo'), icon: Undo2, run: () => undo.run({ ...where, commit: c!.id }) }] : [])}
              columns={[
                { id: 'subject', header: t('history.subject'), value: (c) => display(c.subject), sortable: false, cell: (c) => <span className="flex min-w-0 items-center gap-2"><span className="truncate">{display(c.subject)}</span>{c.names.slice(0, 2).map((n) => <Badge key={n}>{display(n)}</Badge>)}</span> },
                { id: 'at', header: t('history.at'), value: (c) => c.at, sortable: false, cell: (c) => <Time at={c.at} />, width: 120 },
                { id: 'author', header: t('history.author'), value: (c) => display(c.author), sortable: false, width: 120, hideBelow: 460 },
              ]} />}
            end={open ? <One key={open.id} where={where} commit={open} back={() => setParams({ commit: undefined })} /> : <Empty title={t('history.choose')} />} />
        )}
      </View>
    </Page>
  );
}

function One({ where, commit, back }: { where: Where; commit: Commit; back: () => void }) {
  const t = useT('git');
  const { params, setParams } = useWindow();
  const files = useWish<FileChange[]>('git.commit.files', { ...where, commit: commit.id });
  const file = files.data?.find((f) => f.path === params.file);
  const diff = useWish<Diff>('git.diff', { ...where, commit: commit.id, path: file?.path ?? '', ...(file?.from && { from: file.from }) }, { enabled: !!file });
  return (
    <div className="p-(--pad)">
      <Button small variant="quiet" onClick={back}>{t('history.back')}</Button>
      <h2 className="mt-2 text-title font-semibold [overflow-wrap:anywhere]">{display(commit.subject)}</h2>
      {commit.body && <p className="mt-1 whitespace-pre-wrap [overflow-wrap:anywhere]">{commit.body.split('\n').map(display).join('\n')}</p>}
      <div className="my-3"><KeyValue items={[{ label: t('history.author'), value: `${display(commit.author)}${commit.email ? ` <${display(commit.email)}>` : ''}` }, { label: t('history.at'), value: <Time at={commit.at} as="dateTime" /> }, { label: t('history.id'), value: <span className="font-mono">{commit.short}</span>, copy: commit.id }]} /></div>
      <View state={files} skeleton="text" isEmpty={(l) => l.length === 0} empty={{ title: t('history.noFiles') }}>
        {(l) => <ul className="mb-3">{l.map((f) => <li key={f.path} className="flex items-center gap-2 py-0.5"><Badge>{t(`kind.${f.kind}`)}</Badge><Button small variant="quiet" aria-pressed={f === file} onClick={() => setParams({ file: f === file ? undefined : f.path }, { replace: true })}>{display(f.path)}</Button></li>)}</ul>}
      </View>
      {file && <View state={diff} skeleton="text">{(d) => <DiffView diff={d} />}</View>}
    </div>
  );
}

/** Copies that NOVA made before something was thrown away or changed. */
export function PointsTab({ where }: { where: Where }) {
  const t = useT('git');
  const list = useWish<Point[]>('git.points', where, { on: 'git.*' });
  const back = useAction<Where & { point: string }, { files: number }>('git.restore', { invalidate: ['git.status', 'git.diff', 'git.points', 'git.history'], done: () => t('points.done') });
  return (
    <div className="h-full p-(--pad)">
      <Section title={t('tab.points')} description={t('points.body')}>
        <View state={list} isEmpty={(l) => l.length === 0} empty={{ icon: Clock, title: t('points.empty') }}>
          {(l) => (
            <ul className="flex flex-col divide-y divide-line">
              {l.map((p) => (
                <li key={p.id} className="flex flex-wrap items-center gap-3 py-2">
                  <span className="min-w-0 flex-1"><span className="block">{t(`points.why.${p.why}`)}</span><span className="block truncate text-small text-soft">{p.paths.length ? p.paths.slice(0, 5).map(display).join(', ') : display(p.branch)}</span></span>
                  <Time at={p.at} />
                  <Button small icon={RotateCcw} busy={back.busy} onClick={() => back.run({ ...where, point: p.id })}>{t('points.go')}</Button>
                </li>
              ))}
            </ul>
          )}
        </View>
      </Section>
    </div>
  );
}
