import type { Fault } from '@/sdk';

export type RunState = 'planned' | 'running' | 'retrying' | 'succeeded' | 'failed' | 'stopped' | 'interrupted' | 'skipped' | 'missed';
export type Waits = 'overlap' | 'room' | 'load' | 'retry';
export interface Variable { name: string; value: string; ask?: boolean }
export interface WebRequest { method: string; url: string; headers?: Record<string, string>; body?: string }
export interface What {
  kind: 'command' | 'request' | 'snippet' | 'task' | 'nova';
  command?: string;
  input?: string;
  shell?: string;
  request?: WebRequest;
  dir?: string;
  vars: Variable[];
  env?: string;
  source?: string;
}
export interface Limits {
  seconds: number;
  retries: number;
  repeatable: boolean;
  overlap: 'skip' | 'wait' | 'end';
  priority: 'low' | 'normal' | 'high';
  must?: string;
  mustNot?: string;
  keepDays: number;
  keepMb: number;
}
export interface Draft {
  id?: string;
  name: string;
  project?: string;
  what: What;
  when: string;
  zone: string;
  spread: number;
  missed: 'never' | 'once' | 'all';
  limits: Limits;
}
export interface Brief { id: string; state: RunState; at: string; ended?: string; ms: number; slow?: boolean; waits?: Waits; until?: string; says?: string }
export interface Schedule extends Draft {
  id: string;
  owner: string;
  paused: boolean;
  why?: 'taking' | 'handed' | 'emergency' | 'given';
  origin?: { path: string; where: 'taken' | 'given'; at: string };
  created: string;
  changed: string;
  ownerName: string;
  account?: string;
  mine: boolean;
  projectName?: string;
  words: string;
  next?: string;
  held?: 'owner' | 'rights' | 'project';
  says?: string;
  running?: Brief;
  waiting: number;
  last?: Brief;
  usualMs: number;
  manage: boolean;
  run: boolean;
}
export interface Listing { schedules: Schedule[]; zone: string; new: boolean; commands: boolean; missed: Draft['missed']; seconds: number; keepDays: number }
export interface Details extends Schedule {
  /** The rule as the form shows it. */
  written: string;
  times: string[];
  chart: { id: string; at: string; ms: number; state: RunState; slow?: boolean }[];
  trend: number;
  suggest: number;
  differs: boolean;
}
export interface Run {
  id: string;
  schedule: string;
  name: string;
  project?: string;
  ownerName: string;
  state: RunState;
  planned: string;
  began?: string;
  ended?: string;
  ms: number;
  slow?: boolean;
  account?: string;
  by?: string;
  byName?: string;
  counts: boolean;
  late?: boolean;
  times?: number;
  inputs?: Record<string, string>;
  attempts: { began: string; ended?: string; code: number; error?: string }[];
  waits?: Waits;
  until?: string;
  code: number;
  error?: Fault;
  cpuMs: number;
  peak: number;
  size: number;
  cut?: boolean;
  left?: number;
  last: string[];
  gone?: boolean;
}
export interface Runs { runs: Run[]; more: boolean }
export interface Preview { when: string; words: string; times: string[]; start: boolean; close: { name: string; at: string; usualMs: number }[] }
export interface OldJob {
  /** Adopted under "What I found" (INS-13), alone or with a project. The system still runs it. */
  found?: boolean; project?: string; projectName?: string;
  line: number;
  text: string;
  when?: string;
  words?: string;
  next?: string;
  account?: string;
  command?: string;
  silent: boolean;
  odd?: Fault;
  path?: string;
  left?: 'gone' | 'suspended';
  schedule?: string;
  ran?: string;
  ranCount: number;
  adopt: boolean;
}
export interface OldTable { kind: 'own' | 'system' | 'folder'; path: string; account?: string; print?: string; trouble?: 'denied' | 'missing' | 'big'; jobs: OldJob[] }
export interface OldTables { tables: OldTable[]; watched?: string }
export interface Look { steps: { name: string; tried: boolean; ok: boolean; says: string[] }[]; note?: Fault; as: string }
export interface Offer { id: string; name: string; command: string; dir?: string; project?: string }
export interface Sources { snippets: Offer[]; tasks: Offer[] }
