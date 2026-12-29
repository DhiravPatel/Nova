import { useCallback, useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { isCancelled, isOver, openApp, toFault, useAction, useJob, useStream, wish, type Fault, type Job } from '@/sdk';
import { Button, Dialog, JobProgress, Notice, State as Mark, streamState } from '@/ui';
import type { LivePart, Project } from './types.ts';

/** All projects the person may see, as they are now. */
export function useProjects() {
  const [list, setList] = useState<Project[]>();
  const live = useStream<{ projects: Project[] }>('projects.watch', {}, (m) => setList(m.projects), { shared: true });
  return streamState(live, list);
}

export interface Run<In> { go(input: In): Promise<void>; job?: Job; fault: Fault | null; busy: boolean; clear(): void }

/** An action that begins a job, followed until its end. */
export function useRun<In, Out = unknown>(action: string, done?: (out: Out, job: Job) => void): Run<In> {
  const [first, setFirst] = useState<Job>();
  const [fault, setFault] = useState<Fault | null>(null);
  const [asking, setAsking] = useState(false);
  const live = useJob(first?.id);
  const job = live ?? first;
  const over = !!job && isOver(job);
  const told = useRef('');
  const latest = useRef(done);
  latest.current = done;
  useEffect(() => {
    if (!over || told.current === job.id) return;
    told.current = job.id;
    if (job.error) setFault(job.error);
    else if (job.state === 'succeeded') latest.current?.(job.result as Out, job);
    setFirst(undefined);
  }, [over, job]);
  const go = useCallback(async (input: In) => {
    setFault(null);
    setAsking(true);
    try {
      const out = await wish<Job & { job?: Job }>(action, input);
      setFirst(out.job ?? out);
    } catch (e) {
      const f = toFault(e);
      if (!isCancelled(f)) setFault(f);
    } finally {
      setAsking(false);
    }
  }, [action]);
  return { go, job: over ? undefined : job, fault, busy: asking || (!!job && !over), clear: useCallback(() => setFault(null), []) };
}

/** Why a part does not run, or that it does, in one word with its symbol. */
export function PartMark({ part }: { part: LivePart }) {
  const t = useT('prj');
  const n = part.now;
  if (!n || (n.phase === 'ended' && (n.reason === 'stop' || !n.reason))) return <Mark tone="off">{t('phase.off')}</Mark>;
  if (n.phase === 'ready') return <Mark tone="success">{t('phase.ready')}</Mark>;
  if (n.phase === 'starting') return <Mark tone="busy">{t('phase.starting')}</Mark>;
  if (n.phase === 'waiting') return <Mark tone="warning">{t('phase.waiting')}</Mark>;
  return <Mark tone={n.reason === 'exit' && n.code === 0 ? 'off' : 'danger'}>{t(`ended.${n.reason!}`, { code: String(n.code) })}</Mark>;
}

const tones = { creating: 'busy', incomplete: 'warning', ready: 'off', running: 'success', degraded: 'danger' } as const;
export function ProjectMark({ project }: { project: Project }) {
  const t = useT('prj');
  return project.busy ? <Mark tone="busy">{t('state.busy')}</Mark> : <Mark tone={tones[project.state]}>{t(`state.${project.state}`)}</Mark>;
}

/** The port under which the page of a project answers now. */
export const pageOf = (p: Project) => p.parts.find((x) => x.port && x.now?.phase === 'ready');
export const isUp = (p: Project) => p.parts.some((x) => x.now && x.now.phase !== 'ended');

export interface StartIn { project: string; parts?: string[]; freePorts?: boolean }

/** What went wrong with a start, with the step that helps. */
export function StartFault({ project, fault, start, onClose, show }: { project: Project; fault: Fault; start: (more: Partial<StartIn>) => void; onClose: () => void; show: (tab: string, part?: string) => void }) {
  const t = useT('prj');
  const d = fault.data ?? {};
  const lines = (d['lines'] ?? []) as string[];
  const next = fault.code === 'PRJ-04-E1' ? { label: d['free'] ? t('start.free', { port: String(d['free']) }) : t('start.freeAny'), run: () => start({ freePorts: true }) }
    : fault.code === 'PRJ-04-E2' || fault.code === 'PRJ-01-E4' ? { label: t('start.log'), run: () => show('log', d['part'] as string) }
      : fault.code === 'PRJ-04-E3' || fault.code === 'PRJ-02-E2' ? { label: t('start.variables'), run: () => show('settings') }
        : fault.code === 'PRJ-NO-PARTS' ? { label: t('start.entry'), run: () => show('settings') }
          : fault.code.startsWith('RUN-02') || fault.code.startsWith('RUN-03') ? { label: t('start.dependencies'), run: () => show('dependencies') }
            : { label: t('again'), run: () => start({}) };
  return (
    <Notice tone="danger" title={fault.message} action={next} onClose={onClose}>
      {fault.next && <p>{fault.next}</p>}
      {fault.code === 'PRJ-04-E1' && <Button small variant="quiet" onClick={() => openApp('previews', { conflict: Number(d['port']), project: project.id })}>{t('start.who')}</Button>}
      {lines.length > 0 && <pre className="mt-2 max-h-40 overflow-auto font-mono text-small whitespace-pre-wrap">{lines.join('\n')}</pre>}
      {fault.detail && !lines.length && <pre className="mt-2 max-h-40 overflow-auto text-small whitespace-pre-wrap">{fault.detail}</pre>}
    </Notice>
  );
}

/** Stopping interrupts whoever uses the page, so the server asks. */
export function useStop() {
  const t = useT('prj');
  const { run, busy } = useAction<{ project: string; name: string; parts?: string[] }, Project>('projects.stop', {
    ask: (i) => ({ title: t('stop.ask', { name: i.name }), body: t('stop.body'), verb: t('stop.go'), keep: t('stop.keep') }), done: (_, i) => t('stop.done', { name: i.name }),
  });
  return { stop: run, stopping: busy };
}

export function Working({ job, title, onClose }: { job: Job; title: string; onClose: () => void }) {
  return <Dialog open sticky onClose={onClose} title={title}><JobProgress job={job} /></Dialog>;
}

/** "Next.js, Node.js": the framework and the language with their proper names. */
export function useStack() {
  const t = useT('prj');
  return useCallback((p: { language: string; framework: string }) => {
    const word = (id: string) => (t.has(`stack.${id}`) ? t(`stack.${id}`) : id);
    return [...new Set([p.framework, p.language].filter(Boolean).map(word))].join(', ');
  }, [t]);
}
