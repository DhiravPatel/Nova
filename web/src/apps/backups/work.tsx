import { useCallback, useMemo } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, useAction, useRun, useWindow, useWish, type Job } from '@/sdk';
import { State, type Act } from '@/ui';
import type { Copy, Cover, Health, Keep, Overview, Place, Plan, PlanView, Rating, Target } from './types.ts';

export const live = ['backup.*', 'job.*', 'project.*'];
/** What lies on the server itself, waiting for a target. */
export const local = 'local';

export const useOverview = () => useWish<Overview>('backups.overview', {}, { on: live, keep: true });

/** The window's place. Everything else is forgotten, so that no old step shines through. */
export function useGo() {
  const { setParams } = useWindow();
  return useCallback((to: Record<string, unknown>) => setParams({ tab: undefined, plan: undefined, project: undefined, copy: undefined, kind: undefined, part: undefined, path: undefined, file: undefined, start: undefined, now: undefined, ...to }), [setParams]);
}

const tones = { untested: 'info', healthy: 'success', warning: 'warning', failed: 'danger', paused: 'off' } as const;
export function HealthMark({ health }: { health: Health }) {
  const t = useT('bkp');
  return <State tone={tones[health]}>{t(`health.${health}`)}</State>;
}

const copyTones = { running: 'busy', complete: 'info', tested: 'success', damaged: 'danger', removed: 'off' } as const;
export function CopyMark({ copy }: { copy: Copy }) {
  const t = useT('bkp');
  return <State tone={copy.error && copy.state === 'complete' ? 'warning' : copyTones[copy.state]}>{t(`copy.state.${copy.state}`)}</State>;
}

export const targetName = (t: T, l: Target[], id: string) => (id === local ? t('here') : (l.find((x) => x.id === id)?.name ?? t('formerTarget')));

/** "7 daily, 4 weekly and 6 monthly copies" */
export function keepWords(t: T, k: Keep): string {
  const parts = (['hourly', 'daily', 'weekly', 'monthly', 'yearly'] as const).filter((x) => k[x]).map((x) => t(`keep.some.${x}`, { count: k[x]! }));
  return parts.length ? t('keep.words', { list: format.list(parts), least: k.atLeast }) : t('keep.none');
}

/** Minutes after midnight as they are written: 02:30. The time is that of the server. */
export const clock = (min: number) => `${String(Math.floor(min / 60)).padStart(2, '0')}:${String(min % 60).padStart(2, '0')}`;
export const whenWords = (t: T, p: Pick<Plan, 'every' | 'at' | 'weekday'>) => t(`when.${p.every}`, { time: clock(p.at), day: t(`day.${p.weekday}`), minute: p.at % 60 });

/** Volumes of containers take the same way as databases (CTR-18). */
export const isVolume = (id: string) => id.startsWith('volume-');

/** All projects, or databases with a server of their own, that the overview knows, once each. */
export function useProjects(o: Overview, kind: 'project' | 'database' = 'project'): Cover[] {
  return useMemo(() => {
    const all = new Map<string, Cover>();
    for (const x of [...o.open, ...o.plans.flatMap((p) => p.covers ?? [])]) if (x.kind === kind) all.set(x.id, x);
    return [...all.values()].sort((a, b) => a.name.localeCompare(b.name));
  }, [o, kind]);
}

export interface RunIn { plan?: string; project?: string; note?: string; until?: string }
export const useBackUp = () => useRun<RunIn, Copy>('backups.run');

export function useTestNow() {
  const t = useT('bkp');
  return useAction<{ plan: string }, Job>('backups.test', { done: () => t('test.began') });
}

/** "I know why": the unusual copies of a plan were expected, and what NOVA has kept because of them may go again. */
export function useExpected() {
  const t = useT('bkp');
  return useAction<{ plan: string; on: boolean }>('backups.copy.protect', { invalidate: ['backups.overview', 'backups.copies'], done: () => t('unusual.done') });
}

/** Why a plan is not healthy, each as a sentence, with the step that helps and that this person may do. */
export function useReasons() {
  const t = useT('bkp');
  const go = useGo();
  return (p: PlanView, targets: Target[], run: () => void, test: () => void, expected: () => void): { id: string; text: string; danger: boolean; act?: Act }[] =>
    p.reasons.map((r) => {
      const [kind, id] = r.split(':') as [string, string?];
      const act = (may: string, label: string, to: () => void): Act | undefined => (can(may) ? { label, run: to } : undefined);
      const places = () => go({ tab: 'places' });
      const step: Record<string, Act | undefined> = {
        key: act('backups.targets', t('reason.do.key'), places),
        'no-copy': act('backups.run', t('run.now'), run), 'last-failed': act('backups.run', t('reason.do.again'), run), missing: act('backups.run', t('run.now'), run),
        'test-failed': act('backups.manage', t('test.now'), test), 'test-old': act('backups.manage', t('test.now'), test),
        'one-place': act('backups.targets', t('reason.do.place'), places), 'same-disk': act('backups.targets', t('reason.do.place'), places),
        target: act('backups.targets', t('reason.do.target'), places), unusual: act('backups.manage', t('unusual.known'), expected),
      };
      const name = kind === 'target' ? targetName(t, targets, id!) : '';
      const what = kind === 'last-failed' && p.last?.error ? p.last.error.message : kind === 'test-failed' && p.lastTest?.error ? p.lastTest.error.message : '';
      return { id: r, danger: ['key', 'last-failed', 'missing', 'test-failed'].includes(kind), text: [t(t.has(`reason.${kind}`) ? `reason.${kind}` : 'reason.other', { name }), what].filter(Boolean).join(' '), act: step[kind] };
    });
}

const says = { yes: 'success', no: 'warning', unknown: 'neutral' } as const;
/** Four questions about a place, answered in sentences. */
export function Rated({ rating }: { rating: Rating }) {
  const t = useT('bkp');
  return (
    <ul className="flex flex-col gap-1">
      {(['machine', 'provider', 'mistake', 'attack'] as const).map((q) => (
        <li key={q} className="flex gap-2"><span className="w-28 shrink-0"><State tone={says[rating[q]]}>{t(`rate.${rating[q]}`)}</State></span><span className="min-w-0">{t(`rate.${q}.${rating[q]}`, { same: rating.same ?? '' })}</span></li>
      ))}
    </ul>
  );
}

/** What the server connects to for this place, for the test of the connection (NET-02). A folder needs none. Nothing but the address is passed on. */
export function reachOf(p: Place): { target?: string; port?: number } {
  if (p.kind === 'sftp') return { target: p.host, port: p.port ?? 22 };
  if (p.kind !== 's3' || !p.endpoint) return {};
  const e = p.endpoint.trim();
  const u = URL.parse(/^https?:\/\//i.test(e) ? e : `https://${e}`);
  return u?.hostname ? { target: `${u.protocol}//${u.host}` } : {};
}
