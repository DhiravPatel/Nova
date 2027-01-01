import { useEffect, useRef } from 'react';
import { useT, type T } from '@/i18n';
import { can, download, format, isOver, listApps, notify, notifyFault, openApp, toFault, useAction, useJob, wish, type Job } from '@/sdk';
import { Code, List } from '@/ui';
import { baseOf, display, parentOf } from './names.ts';
import { clipboard, shared } from './state.ts';
import type { Compressed, Conflict, Deleted, Extracted, Left, Measured, RightsDone, Transferred, Trashed } from './types.ts';

/** Which larger question is open. One at a time. */
export type Task =
  | { is: 'new' }
  | { is: 'rename'; folder: string; names: string[] }
  | { is: 'send'; paths: string[]; move: boolean; to?: string; conflicts?: Conflict[] }
  | { is: 'download'; paths: string[]; measured: Measured }
  | { is: 'rights'; paths: string[] }
  | { is: 'facts'; paths: string[] }
  | { is: 'compress'; paths: string[] }
  | { is: 'extract'; path: string; only?: string[] }
  | { is: 'compare'; left: string; right: string }
  | { is: 'left'; title: string; left: Left[]; count: number };

/** Jobs that this page has started and whose result it tells. */
const watched = shared<string[]>([]);
export const watch = (j: Job) => watched.set((l) => [...l, j.id]);

export const has = (app: string) => listApps().some((a) => a.id === app);
export const name = (path: string) => display(baseOf(path));

/** What people do with chosen items. Every way in, menu, key or drop, ends here. */
export function useWork(open: (t: Task | null) => void) {
  const t = useT('fil');
  const facts = useRef<Measured | null>(null);
  const erase = useAction<{ paths: string[] }, Job>('files.delete', {
    onDone: watch,
    ask: ({ paths }) => {
      const m = facts.current;
      const one = paths.length === 1;
      return {
        title: one ? t('delete.title', { name: name(paths[0]!) }) : t('delete.titleMany', { count: paths.length }),
        danger: true,
        verb: one ? t('delete.verb', { name: name(paths[0]!) }) : t('delete.verbMany', { count: paths.length }),
        keep: t('delete.keep'),
        losses: m?.largest.slice(0, 3).map((l) => ({ name: display(l.path), size: format.bytes(l.size) })),
        body: m && (
          <div className="flex flex-col gap-2">
            <p>{t(m.partial ? 'delete.atLeast' : 'delete.facts', { files: m.files, folders: m.folders, size: format.bytes(m.used) })}</p>
            {m.mounts.length > 0 && <p className="text-warning">{t('delete.mounts', { count: m.mounts.length, names: format.list(m.mounts.map(display)) })}</p>}
            {m.openBy.length > 0 && <p>{t('delete.inUse', { names: programs(m) })}</p>}
            {m.unreadable.length > 0 && <p>{t('delete.unreadable', { count: m.unreadable.length })}</p>}
            <p>{t('delete.final')}</p>
          </div>
        ),
      };
    },
  });
  const measure = (paths: string[]) => wish<Measured>('files.measure', { paths });
  const guard = (fn: () => Promise<unknown>) => void fn().catch(notifyFault);

  const deleteNow = (paths: string[]) => guard(async () => {
    facts.current = await measure(paths);
    await erase.run({ paths });
  });

  const trash = (paths: string[]) => guard(async () => {
    try {
      const out = await wish<Trashed>('files.trash', { paths });
      const names = [...new Set(out.openBy.map((p) => p.name))];
      notify({
        tone: out.left.length ? 'warning' : 'success',
        text: paths.length === 1 ? t('trash.moved', { name: name(paths[0]!) }) : t('trash.movedMany', { count: out.entries.length }),
        body: [names.length ? t('trash.inUse', { names: format.list(names) }) : '', out.left.length ? t('left.count', { count: out.left.length }) : ''].filter(Boolean).join(' ') || undefined,
        action: out.left.length ? { label: t('left.show'), run: () => open({ is: 'left', title: t('left.title'), left: out.left, count: out.left.length }) } : undefined,
        undo: out.undo ? () => undo(out.undo!) : undefined,
      });
    } catch (e) {
      const f = toFault(e);
      if ((f.code !== 'FIL-08-E1' && f.code !== 'FIL-NO-TRASH') || !can('files.delete')) throw f;
      notify({ tone: 'danger', text: f.message, body: f.next, key: 'trash', forMs: 0, action: { label: t('delete.instead'), run: () => deleteNow(paths) } });
    }
  });

  const transfer = (paths: string[], to: string, move: boolean, more: Record<string, unknown> = {}) => guard(async () => {
    // Copying into the same folder makes a second one beside the first.
    const same = paths.every((p) => parentOf(p) === to);
    if (same && move) return;
    try {
      watch(await wish<Job>('files.transfer', { paths, to, move, ...(same ? { conflict: 'keepBoth' } : {}), ...more }));
      if (move && clipboard.get()?.paths === paths) clipboard.set(null);
    } catch (e) {
      const f = toFault(e);
      if (f.code !== 'FIL-NAMES-TAKEN') throw f;
      open({ is: 'send', paths, move, to, conflicts: (f.data?.['conflicts'] ?? []) as Conflict[] });
    }
  });

  return {
    trash, deleteNow, transfer,
    keep: (paths: string[], move: boolean) => {
      clipboard.set({ paths, move });
      notify({ text: t(move ? 'clipboard.cut' : 'clipboard.copied', { count: paths.length }), key: 'clipboard' });
    },
    fetch: (paths: string[]) => guard(async () => {
      const m = await measure(paths);
      if (paths.length === 1 && m.files === 1 && m.folders === 0 && !m.secrets.length) return download('files.download', { paths });
      open({ is: 'download', paths, measured: m });
    }),
    edit: (path: string) => openApp('editor', { path }),
    terminal: (path: string) => openApp('terminal', { folder: path }),
  };
}
export type Work = ReturnType<typeof useWork>;
export const programs = (m: Measured) => format.list([...new Set(m.openBy.map((p) => p.name))]);

export const undo = (id: string) => wish('files.undo', { id }).then(() => undefined, notifyFault);

/** Earlier permissions come back. What was raised needs raised rights again, and the identity. */
export const rightsBack = (id: string, raised?: boolean) => wish<Job>(raised ? 'files.rights.raised.back' : 'files.rights.back', { id }).then(watch, notifyFault);

/** Tells how the jobs of this page ended. */
export function Watch({ open }: { open: (t: Task) => void }) {
  return watched.use().map((id) => <One key={id} id={id} open={open} />);
}

function One({ id, open }: { id: string; open: (t: Task) => void }) {
  const t = useT('fil');
  const job = useJob(id);
  const over = !!job && isOver(job);
  useEffect(() => {
    if (!over || !watched.get().includes(id)) return;
    watched.set((l) => l.filter((x) => x !== id));
    tell(t, job, open);
  }, [over]); // eslint-disable-line react-hooks/exhaustive-deps -- tells once
  return null;
}

function tell(t: T, job: Job, open: (t: Task) => void) {
  const r = job.result as (Transferred & Deleted) | undefined;
  const left = r?.leftCount ?? 0;
  const show = left ? { label: t('left.show'), run: () => open({ is: 'left', title: t('left.title'), left: r!.left, count: left }) } : undefined;
  if (job.state === 'failed' || job.state === 'interrupted') {
    notify({ tone: 'danger', text: job.error?.message ?? t('job.interrupted'), body: [job.error?.work, job.error?.next].filter(Boolean).join(' ') || undefined, action: show, key: job.id });
    return;
  }
  if (!r) return;
  const stopped = job.state === 'stopped';
  if (job.kind === 'files.rights') {
    const x = job.result as RightsDone;
    return void notify({
      tone: stopped || left ? 'warning' : 'success', key: job.id, action: show,
      text: t(stopped ? 'rights.stopped' : 'rights.done', { count: x.changed }),
      body: [x.keys?.length ? t('rights.keys', { count: x.keys.length }) : '', left ? t('left.count', { count: left }) : ''].filter(Boolean).join(' ') || undefined,
      undo: x.back ? () => rightsBack(x.back!, x.raised) : undefined,
    });
  }
  if (job.kind === 'files.extract') {
    const x = job.result as Extracted;
    return void notify({
      tone: stopped || left || x.outsideCount || x.limited || x.damaged ? 'warning' : 'success', key: job.id,
      text: t(stopped ? 'unpack.stopped' : 'unpack.done', { count: x.files, folder: name(x.target) }),
      body: [x.outsideCount ? t('unpack.outside') : '', x.limited ? t('unpack.limited', { size: format.bytes(x.bytes) }) : '', x.damaged ? t('unpack.damaged') : '', left ? t('left.count', { count: left }) : ''].filter(Boolean).join(' ') || undefined,
      action: x.outsideCount || left
        ? { label: t('left.show'), run: () => open({ is: 'left', title: t('left.title'), left: [...(x.outside ?? []).map((path) => ({ path, code: 'FIL-12-E3', reason: t('preview.unsafe') })), ...x.left], count: x.outsideCount + left }) }
        : { label: t('unpack.open'), run: () => openApp('files', { path: x.target }, { newWindow: true }) },
      undo: x.undo ? () => undo(x.undo!) : undefined,
    });
  }
  if (job.kind === 'files.compress') {
    const x = job.result as Compressed;
    return void notify({
      tone: stopped || x.left || x.changed || x.secrets?.length ? 'warning' : 'success', key: job.id,
      text: t(stopped ? 'pack.stopped' : 'pack.done', { name: name(x.path), count: x.files, size: format.bytes(x.size) }),
      body: [x.left ? t('left.count', { count: x.left }) : '', x.changed ? t('pack.changed', { count: x.changed }) : '', x.secrets?.length ? t('download.secrets', { count: x.secrets.length }) : ''].filter(Boolean).join(' ') || undefined,
      undo: x.undo ? () => undo(x.undo!) : undefined,
    });
  }
  if (job.kind === 'files.delete') {
    const mounts = r.mounts?.length ? t('delete.mounts', { count: r.mounts.length, names: format.list(r.mounts.map(display)) }) : '';
    notify({
      tone: stopped || left || mounts ? 'warning' : 'success', key: job.id, action: show,
      text: t(stopped ? 'delete.stopped' : 'delete.done', { count: r.files, size: format.bytes(r.freed) }),
      body: [mounts, left ? t('left.count', { count: left }) : ''].filter(Boolean).join(' ') || undefined,
    });
    return;
  }
  notify({
    tone: stopped || left ? 'warning' : 'success', key: job.id, action: show,
    text: stopped ? t('transfer.stopped') : t('transfer.done', { count: r.items }),
    body: [r.skipped?.length ? t('transfer.skipped', { count: r.skipped.length }) : '', left ? t('left.count', { count: left }) : ''].filter(Boolean).join(' ') || undefined,
    undo: r.undo ? () => undo(r.undo!) : undefined,
  });
}

export function LeftList({ left }: { left: Left[] }) {
  const t = useT('fil');
  return <List label={t('left.title')} items={left} itemKey={(l) => l.path} render={(l) => <div className="[overflow-wrap:anywhere]"><Code>{display(l.path)}</Code><p className="text-soft">{l.reason}</p></div>} />;
}
