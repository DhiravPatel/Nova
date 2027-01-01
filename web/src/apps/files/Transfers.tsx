import { ArrowDownUp, Play, Square, Trash2, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useJobs, useWish, type Job } from '@/sdk';
import { Button, Empty, FaultNotice, JobProgress, List, Notice, Progress, SearchInput, Section, State, Time } from '@/ui';
import { baseOf, display } from './names.ts';
import { clearDone, goOn, stop, uploads, type Upload } from './uploads.ts';
import type { RightsEntry } from './types.ts';
import { rightsBack, undo, watch } from './work.tsx';

interface Unfinished { id: string; at: string; paths: string[]; to: string; move: boolean }
interface Back { id: string; kind: string; title: string; count: number; at: string }

/** Uploads of this browser, copies and deletions of the server, and what can be taken back. */
export function Transfers() {
  const t = useT('fil');
  const [search, setSearch] = useState('');
  const mine = uploads.use();
  const jobs = useJobs();
  const rest = useWish<Unfinished[]>('files.transfer.unfinished', {}, { on: ['file.*'], keep: true });
  const backs = useWish<Back[]>('files.undo.list', {}, { on: ['file.*'], keep: true });
  const rights = useWish<RightsEntry[]>('files.rights.history', {}, { on: ['file.*'], keep: true, enabled: can('files.permissions') });
  const change = can('files.write');
  const again = useAction<{ id: string }, Job>('files.transfer.continue', { onDone: (j) => { watch(j); rest.retry(); } });
  const drop = useAction<{ id: string }>('files.transfer.discard', { done: () => t('unfinished.removed'), onDone: () => rest.retry() });
  const fits = (s: string) => s.toLowerCase().includes(search.toLowerCase());
  const own = new Set(mine.map((u) => u.job));
  const list = [...jobs.values()].filter((j) => j.kind.startsWith('files.') && !own.has(j.id) && fits(j.title)).sort((a, b) => b.startedAt.localeCompare(a.startedAt));
  const ups = mine.filter((u) => fits(display(u.folder))).toReversed();
  const open = (rest.data ?? []).filter((u) => fits(u.paths.map(display).join(' ')));
  const undos = (backs.data ?? []).filter((b) => fits(display(b.title)));
  const earlier = (rights.data ?? []).filter((r) => fits(r.paths.map(display).join(' ')));
  const nothing = !ups.length && !list.length && !open.length && !undos.length && !earlier.length;
  return (
    <div className="flex h-full flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b border-line px-(--pad) py-2">
        <div className="w-56"><SearchInput label={t('transfers.filter')} value={search} onChange={setSearch} /></div>
        <div className="flex-1" />
        {mine.some((u) => ['done', 'failed', 'stopped'].includes(u.state)) && <Button onClick={clearDone}>{t('transfers.clear')}</Button>}
      </div>
      <div className="min-h-0 flex-1 overflow-auto p-(--pad)">
        {nothing && (search
          ? <Empty title={t('transfers.nothing')} action={{ label: t('transfers.all'), run: () => setSearch('') }} />
          : <Empty icon={ArrowDownUp} title={t('transfers.empty')} body={t('transfers.emptyBody')} />)}
        {rest.fault && <FaultNotice fault={rest.fault} retry={rest.retry} />}
        {open.length > 0 && (
          <Section title={t('unfinished.title')} description={t('unfinished.body')}>
            <List label={t('unfinished.title')} items={open} itemKey={(u) => u.id} render={(u) => (
              <div className="flex flex-wrap items-center gap-2">
                <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{t(u.move ? 'unfinished.move' : 'unfinished.copy', { names: format.list(u.paths.slice(0, 3).map(display)), to: display(u.to), count: u.paths.length })} <span className="text-small text-soft"><Time at={u.at} /></span></span>
                {change && <><Button small icon={Play} busy={again.busy} onClick={() => void again.run({ id: u.id })}>{t('unfinished.continue')}</Button>
                  <Button small icon={Trash2} busy={drop.busy} onClick={() => void drop.run({ id: u.id })}>{t('unfinished.remove')}</Button></>}
              </div>
            )} />
          </Section>
        )}
        {ups.length > 0 && <Section title={t('transfers.uploads')}><List label={t('transfers.uploads')} items={ups} itemKey={(u) => u.key} render={(u) => <One u={u} />} /></Section>}
        {list.length > 0 && <Section title={t('transfers.jobs')}><List label={t('transfers.jobs')} items={list} itemKey={(j) => j.id} render={(j) => <JobProgress job={j} />} /></Section>}
        {undos.length > 0 && change && (
          <Section title={t('undo.title')} description={t('undo.body')}>
            <List label={t('undo.title')} items={undos.slice(0, 30)} itemKey={(b) => b.id} render={(b) => (
              <div className="flex flex-wrap items-center gap-2">
                <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{t(`undo.${b.kind}`, { name: display(b.title), count: b.count })} <span className="text-small text-soft"><Time at={b.at} /></span></span>
                <Button small icon={Undo2} onClick={() => void undo(b.id).then(() => backs.retry())}>{t('undo.do')}</Button>
              </div>
            )} />
          </Section>
        )}
        {earlier.length > 0 && (
          <Section title={t('rights.history')} description={t('rights.historyNote')}>
            <List label={t('rights.history')} items={earlier.slice(0, 30)} itemKey={(r) => r.id} render={(r) => (
              <div className="flex flex-wrap items-center gap-2">
                <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{t('rights.historyItem', { name: display(baseOf(r.paths[0]!)), count: r.count })} <span className="text-small text-soft"><Time at={r.at} /></span></span>
                {(!r.raised || can('files.elevated')) && <Button small icon={Undo2} onClick={() => void rightsBack(r.id, r.raised).then(() => rights.retry())}>{t('rights.restore')}</Button>}
              </div>
            )} />
          </Section>
        )}
      </div>
    </div>
  );
}

const tone = { checking: 'busy', asking: 'warning', sending: 'busy', paused: 'warning', full: 'danger', done: 'success', failed: 'danger', stopped: 'off' } as const;

function One({ u }: { u: Upload }) {
  const t = useT('fil');
  const over = ['done', 'failed', 'stopped'].includes(u.state);
  return (
    <div className="flex flex-col gap-1">
      <p className="font-semibold [overflow-wrap:anywhere]">{t('upload.to', { count: u.files, folder: display(u.folder) })}</p>
      <div className="flex flex-wrap items-center gap-3 text-small text-soft">
        <State tone={tone[u.state]}>{t(`upload.state.${u.state}`)}</State>
        <span className="tabular-nums">{t('upload.progress', { done: u.doneFiles, files: u.files, sent: format.bytes(u.sent), bytes: format.bytes(u.bytes) })}</span>
        {!over && <Button small variant="quiet" icon={Square} className="ml-auto" onClick={() => void stop(u.key)}>{t('upload.stop')}</Button>}
      </div>
      {!over && u.state !== 'asking' && <Progress label={t('upload.to', { count: u.files, folder: display(u.folder) })} done={u.sent} total={u.bytes} step={u.now ? display(u.now) : undefined} />}
      {u.state === 'paused' && <Notice tone="warning" title={t('upload.paused')} action={{ label: t('upload.now'), icon: Play, run: () => goOn(u.key) }} />}
      {u.state === 'full' && <Notice tone="danger" title={u.fault?.message} action={{ label: t('upload.afterClean'), icon: Play, run: () => goOn(u.key) }}>{u.fault?.work} {u.fault?.next}</Notice>}
      {u.state === 'failed' && u.fault && <FaultNotice fault={u.fault} />}
      {u.failed.length > 0 && (
        <Notice tone="warning" title={t('upload.failed', { count: u.failed.length })}>
          <ul className="max-h-40 overflow-auto">{u.failed.slice(0, 500).map((f) => <li key={f.path}>{display(f.path)}: {f.reason}</li>)}</ul>
        </Notice>
      )}
    </div>
  );
}
