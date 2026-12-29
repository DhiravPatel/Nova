import type { Fault } from './fault.ts';
import { store, useStore } from './store.ts';
import type { ObjectRef } from './streams.ts';

export interface Job {
  id: string;
  kind: string;
  title: string;
  feature: string;
  object: ObjectRef;
  state: 'waiting' | 'running' | 'stopping' | 'succeeded' | 'failed' | 'stopped' | 'interrupted';
  step: string;
  done: number;
  /** 0 if unknown. */
  total: number;
  unit: string;
  startedAt: string;
  endedAt?: string;
  error?: Fault;
  result?: unknown;
  canStop: boolean;
  stopEffect: string;
  /** Id of the person who started it. */
  person?: string;
}

export const jobs = store<ReadonlyMap<string, Job>>(new Map());
/** One job as it is now; undefined until the list has arrived. The shell keeps the list up to date. */
export const useJob = (id: string | null | undefined): Job | undefined => useStore(jobs, (m) => (id ? m.get(id) : undefined));
/** All jobs the person may see, newest state. */
export const useJobs = (): ReadonlyMap<string, Job> => useStore(jobs);
export const isOver = (j: Job): boolean => ['succeeded', 'failed', 'stopped', 'interrupted'].includes(j.state);
