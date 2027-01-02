import { Bell, CheckCheck, Eye, Hammer, ScrollText } from 'lucide-react';
import { Dialog as D } from 'radix-ui';
import { X } from 'lucide-react';
import { useEffect, useState, type ReactNode } from 'react';
import { canOpenObject, openObject } from '@/sdk/apps.ts';
import { follow } from './address.ts';
import { useAction } from '@/sdk/action.ts';
import { useWish } from '@/sdk/cache.ts';
import { format } from '@/sdk/format.ts';
import { isOver, jobs, type Job } from '@/sdk/jobs.ts';
import { useMe } from '@/sdk/me.ts';
import { useStore } from '@/sdk/store.ts';
import { cx, toneText, useCore } from '@/ui/base.ts';
import { Button, CodeBlock, Dialog, Empty, JobProgress, Notice, Segmented, Select, State, Time, View } from '@/ui';
import { isUrgent, jobsState, loadNotes, markRead, notes, noteTone, sharing, silentFor, startFeeds, type Notification } from './feeds.ts';
import { lookOpen, panel, type Panel } from './panels.ts';

// A question, a menu or a log that was opened from the list lies above it and must not close it.
const above = '[data-panel-button], [data-notices], [role=dialog], [role=alertdialog], [role=menu], [role=listbox]';
const staysOpen = (e: CustomEvent<{ originalEvent: Event }>) =>
  [e.target, e.detail.originalEvent.target].some((t) => t instanceof Element && t.closest(above));

/** A list at the right edge. The desktop beside it stays usable. */
export function Side({ name, title, children, actions }: { name: Exclude<Panel, null>; title: string; children: ReactNode; actions?: ReactNode }) {
  const c = useCore();
  const open = useStore(panel) === name;
  return (
    <D.Root open={open} onOpenChange={(o) => !o && panel.get() === name && panel.set(null)} modal={false}>
      <D.Portal>
        <D.Content aria-describedby={undefined} onInteractOutside={(e) => { if (staysOpen(e)) e.preventDefault(); }}
          className="appear fixed top-(--bar) right-0 bottom-0 z-(--z-panel) flex w-full flex-col border-l border-line bg-panel shadow-layer outline-none sm:w-100 pb-[env(safe-area-inset-bottom)]">
          <div className="flex h-11 shrink-0 items-center gap-1 border-b border-line pr-2 pl-4">
            <D.Title className="flex-1 text-title font-semibold">{title}</D.Title>{actions}
            <D.Close aria-label={c('close')} className="flex size-8 items-center justify-center rounded-md text-soft hover:bg-hover hover:text-ink touch:size-11"><X size={18} aria-hidden /></D.Close>
          </div>
          {children}
        </D.Content>
      </D.Portal>
    </D.Root>
  );
}

export function NotificationPanel() {
  const c = useCore();
  const s = useStore(notes);
  const hide = useStore(sharing);
  const [filter, setFilter] = useState<'all' | 'unread' | 'problems'>('all');
  const unread = s.items.filter((n) => !n.read).length;
  const list = s.items.filter((n) => (filter === 'unread' ? !n.read : filter === 'problems' ? isUrgent(n) || n.severity === 'warning' : true));
  const groups = new Map<string, Notification[]>();
  for (const n of list) {
    const k = n.project?.name ?? '';
    groups.set(k, [...(groups.get(k) ?? []), n]);
  }
  return (
    <Side name="notifications" title={c('notes.title')} actions={unread > 0 && !hide && <Button small variant="quiet" icon={CheckCheck} onClick={() => markRead('all')}>{c('notes.readAll')}</Button>}>
      {hide ? (
        <Empty icon={Eye} title={c('notes.hiddenCount', { count: unread })} body={c('notes.hidden')} action={{ label: c('notes.stopSharing'), run: () => sharing.set(false) }} />
      ) : (
        <>
          <div className="flex items-center justify-between border-b border-line px-4 py-2">
            <Segmented label={c('notes.filter')} value={filter} onChange={setFilter} options={(['all', 'unread', 'problems'] as const).map((v) => ({ value: v, label: c(`notes.${v}`) }))} />
          </div>
          <div className="min-h-0 flex-1 overflow-hidden">
            <View state={{ data: s.loaded ? list : undefined, fault: s.fault, loading: !s.loaded, old: !!s.fault, retry: () => void loadNotes() }}
              isEmpty={(l) => !l.length}
              empty={filter === 'all' ? { icon: Bell, title: c('notes.empty'), body: c('notes.emptyBody') } : { icon: Bell, title: c('notes.nothing'), action: { label: c('notes.filterAll'), run: () => setFilter('all') } }}>
              {() => (
                <>
                  {[...groups].map(([project, l]) => (
                    <section key={project} className="border-b border-line">
                      <h3 className="px-4 pt-3 pb-1 text-small font-semibold text-soft">{project || c('notes.server')}</h3>
                      <ul>{l.map((n) => <Note key={n.id} note={n} />)}</ul>
                    </section>
                  ))}
                  <div className="flex flex-wrap gap-2 p-4">
                    {s.more && <Button small onClick={() => void loadNotes(s.items.at(-1)?.at)}>{c('notes.older')}</Button>}
                    <Button small variant="quiet" onClick={() => { panel.set(null); lookOpen.set(true); }}>{c('notes.settings')}</Button>
                  </div>
                </>
              )}
            </View>
          </div>
        </>
      )}
    </Side>
  );
}

function Note({ note: n }: { note: Notification }) {
  const c = useCore();
  return (
    <li className={cx('relative px-4 py-2.5', !n.read && 'bg-raised')}>
      {!n.read && <span aria-hidden className="absolute top-4 left-1.5 size-1.5 rounded-full bg-accent" />}
      <div className="flex items-center justify-between gap-2 text-small text-soft">
        <State tone={n.settledAt ? 'neutral' : noteTone[n.severity]}>{c(`notes.severity.${n.severity}`)}</State><Time at={n.at} />
      </div>
      <p className={cx('mt-0.5 [overflow-wrap:anywhere]', !n.read && 'font-semibold')}>{n.title}</p>
      {n.body && <p className="[overflow-wrap:anywhere] text-soft">{n.body}</p>}
      {n.count > 1 && <p className="text-small text-soft">{c('notes.combined', { count: n.count })}</p>}
      {n.settledAt && <p className="text-small text-soft">{n.settledBy ? c('notes.settledBy', { name: n.settledBy }) : c('notes.settled', { time: format.ago(n.settledAt) })}</p>}
      <div className="mt-1.5 flex flex-wrap gap-1.5 empty:hidden">
        {!n.settledAt && n.actions?.map((a) => <NoteAction key={a.label} note={n} act={a} />)}
        {n.object?.kind === 'link' && <Button small onClick={() => { markRead([n.id]); panel.set(null); follow(n.object!.id); }}>{c('notes.open', { name: n.object.name })}</Button>}
        {n.object && canOpenObject(n.object) && <Button small onClick={() => { markRead([n.id]); panel.set(null); openObject(n.object!); }}>{c('notes.open', { name: n.object.name })}</Button>}
        {!n.read && <Button small variant="quiet" onClick={() => markRead([n.id])}>{c('notes.read')}</Button>}
      </div>
    </li>
  );
}
function NoteAction({ note, act }: { note: Notification; act: { label: string; action: string; input: unknown } }) {
  const a = useAction<unknown>(act.action, { onDone: () => { markRead([note.id]); void loadNotes(); } });
  return <Button small busy={a.busy} onClick={async () => { if ((await a.run(act.input)) === undefined) void loadNotes(); }}>{act.label}</Button>;
}

export function JobPanel() {
  const c = useCore();
  const { person } = useMe();
  const all = useStore(jobs);
  const s = useStore(jobsState);
  const [who, setWho] = useState<'mine' | 'everyone'>('mine');
  const [sort, setSort] = useState<'newest' | 'longest' | 'stuck'>('newest');
  const [log, setLog] = useState<Job | null>(null);
  const list = [...all.values()].filter((j) => who === 'everyone' || !j.person || j.person === person.id);
  const age = (j: Job) => (isOver(j) ? 0 : Date.now() - new Date(j.startedAt).getTime());
  list.sort((a, b) => {
    const running = Number(isOver(a)) - Number(isOver(b));
    if (running) return running;
    if (sort === 'longest') return age(b) - age(a);
    if (sort === 'stuck') return silentFor(b, s.movedAt[b.id]) - silentFor(a, s.movedAt[a.id]);
    return a.startedAt < b.startedAt ? 1 : -1;
  });
  return (
    <>
      <Side name="jobs" title={c('jobs.title')}>
        <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2">
          <Segmented label={c('jobs.show')} value={who} onChange={setWho} options={(['mine', 'everyone'] as const).map((v) => ({ value: v, label: c(`jobs.${v}`) }))} />
          <div className="ml-auto"><Select small label={c('jobs.sort')} value={sort} onChange={setSort} options={(['newest', 'longest', 'stuck'] as const).map((v) => ({ value: v, label: c(`jobs.${v}`) }))} /></div>
        </div>
        <div className="min-h-0 flex-1 overflow-hidden">
          <View state={{ data: s.loaded ? list : undefined, fault: s.fault, loading: !s.loaded, old: !!s.fault }} isEmpty={(l) => !l.length}
            empty={who === 'mine' && all.size ? { icon: Hammer, title: c('jobs.noneMine'), action: { label: c('jobs.showEveryone'), run: () => setWho('everyone') } } : { icon: Hammer, title: c('jobs.empty'), body: c('jobs.emptyBody') }}>
            {(l) => (
              <ul className="divide-y divide-line">
                {l.map((j) => {
                  const still = silentFor(j, s.movedAt[j.id]);
                  return (
                    <li key={j.id} className="px-4 py-3">
                      <JobProgress job={j} />
                      {still > 0 && <p className={cx('mt-1 text-small', toneText.warning)}>{c('jobs.quiet', { time: format.duration(still) })}</p>}
                      <div className="mt-1.5 flex gap-1.5">
                        <Button small variant="quiet" icon={ScrollText} onClick={() => setLog(j)}>{c('jobs.log')}</Button>
                        {canOpenObject(j.object) && <Button small variant="quiet" onClick={() => { panel.set(null); openObject(j.object); }}>{c('jobs.open', { name: j.object.name })}</Button>}
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
          </View>
        </div>
      </Side>
      {log && <JobLog job={all.get(log.id) ?? log} onClose={() => setLog(null)} />}
    </>
  );
}

function JobLog({ job, onClose }: { job: Job; onClose: () => void }) {
  const c = useCore();
  const s = useWish<Job & { log: string[] }>('jobs.get', { id: job.id }, { everyMs: isOver(job) ? undefined : 2000 });
  const { retry } = s;
  const over = isOver(job);
  useEffect(() => { if (over) retry(); }, [over, retry]);
  return (
    <Dialog open onClose={onClose} size="large" title={c('jobs.logOf', { title: job.title })}>
      <JobProgress job={job} compact />
      <div className="mt-3 h-[50dvh]">
        <View state={s} skeleton="text">{(d) => (d.log.length ? <CodeBlock label={c('jobs.log')} text={d.log.join('\n')} wrap maxHeight="48dvh" /> : <Notice>{c('jobs.noLog')}</Notice>)}</View>
      </div>
    </Dialog>
  );
}
export { startFeeds };
