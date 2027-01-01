import { tr } from '@/i18n';
import type { Fault } from '@/sdk/fault.ts';
import { toFault } from '@/sdk/fault.ts';
import { isOver, jobs, type Job } from '@/sdk/jobs.ts';
import { live } from '@/sdk/live.ts';
import { onLock } from '@/sdk/lock.ts';
import { look } from '@/sdk/look.ts';
import { notify, type Tone } from '@/sdk/notices.ts';
import { openObject, canOpenObject } from '@/sdk/apps.ts';
import { store } from '@/sdk/store.ts';
import { share, type ObjectRef } from '@/sdk/streams.ts';
import { wish } from '@/sdk/wish.ts';

export type Severity = 'info' | 'success' | 'warning' | 'error' | 'critical';
/** See docs/web-server-shapes.md. */
export interface Notification {
  id: string;
  at: string;
  severity: Severity;
  kind: 'job' | 'request' | 'alert' | 'news';
  module: string;
  title: string;
  body?: string;
  object?: ObjectRef;
  project?: { id: string; name: string };
  count: number;
  read: boolean;
  settledAt?: string;
  settledBy?: string;
  actions?: { label: string; action: string; input: unknown }[];
}
export interface NoteList {
  items: Notification[];
  unread: number;
  more: boolean;
}
export const notes = store<{ items: Notification[]; more: boolean; fault: Fault | null; loaded: boolean }>({ items: [], more: false, fault: null, loaded: false });
export const jobsState = store<{ loaded: boolean; fault: Fault | null; movedAt: Record<string, number> }>({ loaded: false, fault: null, movedAt: {} });
/** While the screen is shared, contents are hidden. It ends with the page. */
export const sharing = store(false);

export const isUrgent = (n: Notification) => !n.settledAt && (n.severity === 'error' || n.severity === 'critical' || n.kind === 'request');
export const noteTone: Record<Severity, Tone> = { info: 'info', success: 'success', warning: 'warning', error: 'danger', critical: 'danger' };

/** Hours like 22:00 to 07:00, across midnight as well. */
export function isQuiet(q: { from: string; to: string } | null, now = new Date()): boolean {
  if (!q) return false;
  const t = `${String(now.getHours()).padStart(2, '0')}:${String(now.getMinutes()).padStart(2, '0')}`;
  return q.from <= q.to ? t >= q.from && t < q.to : t >= q.from || t < q.to;
}
/** Interrupting is a privilege: errors, requests and the end of the person's own jobs. */
export function interrupts(n: Notification): boolean {
  if (n.read || n.settledAt || sharing.get()) return false;
  const l = look.get();
  if (isQuiet(l.quiet) && n.severity !== 'critical') return false;
  return isUrgent(n) || l.interrupting === 'everything' || (l.interrupting === 'normal' && n.kind === 'job');
}

onLock(() => {
  notes.set({ items: [], more: false, fault: null, loaded: false });
  jobsState.set({ loaded: false, fault: null, movedAt: {} });
});

const byTime = (a: Notification, b: Notification) => (a.at < b.at ? 1 : -1);
const merge = (now: Notification[], add: Notification[]) => {
  const m = new Map(now.map((n) => [n.id, n]));
  for (const n of add) m.set(n.id, n);
  return [...m.values()].sort(byTime);
};

export async function loadNotes(before?: string): Promise<void> {
  try {
    const l = await wish<NoteList>('notifications.list', { before, limit: 100 }, { interactive: false, reading: true });
    notes.set((s) => ({ items: merge(before ? s.items : [], l.items), more: l.more, fault: null, loaded: true }));
  } catch (e) {
    notes.set((s) => ({ ...s, fault: toFault(e) }));
  }
}

export function markRead(ids: string[] | 'all'): void {
  const old = notes.get().items;
  const hit = (n: Notification) => !n.read && (ids === 'all' || ids.includes(n.id));
  if (!old.some(hit)) return;
  // Harmless, so it appears at once; the next list corrects it if the server did not take it.
  notes.set((s) => ({ ...s, items: s.items.map((n) => (hit(n) ? { ...n, read: true } : n)) }));
  void wish('notifications.read', ids === 'all' ? { all: true } : { ids }, { interactive: false }).catch(() => void loadNotes());
}

async function loadJobs() {
  try {
    const l = await wish<Job[]>('jobs.list', {}, { interactive: false, reading: true });
    jobs.set(new Map(l.map((j) => [j.id, j])));
    jobsState.set((s) => ({ ...s, loaded: true, fault: null }));
  } catch (e) {
    jobsState.set((s) => ({ ...s, fault: toFault(e) }));
  }
}

function onNote(n: Notification) {
  const known = notes.get().items.find((x) => x.id === n.id);
  notes.set((s) => ({ ...s, items: merge(s.items, [n]) }));
  if ((known && known.count >= n.count) || !interrupts(n)) return;
  notify({
    tone: noteTone[n.severity], text: n.title, body: n.count > 1 ? tr('core', 'notes.combined', { count: n.count }) : n.body, key: `note-${n.id}`,
    forMs: n.severity === 'critical' ? 0 : 10_000,
    action: n.object && canOpenObject(n.object) ? { label: tr('core', 'notes.open', { name: n.object.name }), run: () => { markRead([n.id]); openObject(n.object!); } } : undefined,
  });
}

/** Follows jobs and notifications as long as the desktop is open. */
export function startFeeds(): () => void {
  void loadNotes();
  void loadJobs();
  const again = (name: 'jobs' | 'notifications', load: () => unknown, onMessage: (d: unknown) => void) => {
    let stop = () => {};
    let over = false;
    let t: ReturnType<typeof setTimeout> | undefined;
    const go = () => {
      stop = share(name, {}, { onMessage, onGap: load, onOpen: (a) => a && load(), onEnd: () => { if (!over) t = setTimeout(go, 15_000); } });
    };
    go();
    return () => {
      over = true;
      clearTimeout(t);
      stop();
    };
  };
  const a = again('notifications', loadNotes, (d) => onNote(d as Notification));
  const b = again('jobs', loadJobs, (d) => {
    const j = d as Job;
    const old = jobs.get().get(j.id);
    if (!old || old.done !== j.done || old.step !== j.step || old.state !== j.state) jobsState.set((s) => ({ ...s, movedAt: { ...s.movedAt, [j.id]: Date.now() } }));
    jobs.set((m) => new Map(m).set(j.id, j));
  });
  const poll = setInterval(() => {
    if (live.state.get().phase !== 'limited') return;
    void loadNotes();
    void loadJobs();
  }, 10_000);
  return () => {
    a();
    b();
    clearInterval(poll);
  };
}

/** Silence is measured against the job itself: a tenth of its time so far, at least 30 seconds. */
export function silentFor(j: Job, movedAt: number | undefined, now = Date.now()): number {
  if (isOver(j) || j.state === 'waiting') return 0;
  const start = new Date(j.startedAt).getTime();
  const since = now - (movedAt ?? start);
  return since > Math.max(30_000, (now - start) * 0.1) ? since : 0;
}

export interface Marks {
  running: boolean;
  unread: number;
  attention: boolean;
}
/** What the dock shows for a module. The same facts as in the notification centre. */
export function marksOf(module: string, items: Notification[], all: ReadonlyMap<string, Job>): Marks {
  const mine = items.filter((n) => n.module === module);
  return {
    running: [...all.values()].some((j) => !isOver(j) && j.feature.startsWith(`${module}-`)),
    unread: mine.filter((n) => !n.read).length,
    attention: mine.some((n) => isUrgent(n) && !n.read),
  };
}
