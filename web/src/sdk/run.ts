import { useCallback, useEffect, useRef, useState } from 'react';
import { isCancelled, toFault, type Fault } from './fault.ts';
import { isOver, useJob, type Job } from './jobs.ts';
import type { Ask } from './questions.ts';
import { wish } from './wish.ts';

export interface Run<In> { go(input: In): Promise<void>; job?: Job; fault: Fault | null; busy: boolean; clear(): void }

/** An action that begins a job, followed until its end. `ask`: words for the question of the server. */
export function useRun<In, Out = unknown>(action: string, done?: (out: Out, job: Job) => void, ask?: (input: In) => Ask): Run<In> {
  const [first, setFirst] = useState<Job>();
  const [fault, setFault] = useState<Fault | null>(null);
  const [asking, setAsking] = useState(false);
  const live = useJob(first?.id);
  const job = live ?? first;
  const over = !!job && isOver(job);
  const told = useRef('');
  const latest = useRef(done);
  latest.current = done;
  const words = useRef(ask);
  words.current = ask;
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
      const out = await wish<Job & { job?: Job }>(action, input, { ask: words.current?.(input) });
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
