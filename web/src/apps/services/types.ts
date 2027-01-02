import type { Fault } from '@/sdk';

export type Mode = 'server' | 'needed' | 'never';
export type Verb = 'start' | 'stop' | 'restart' | 'reload';
export type StateId = 'off' | 'starting' | 'running' | 'failed' | 'stopping' | 'waits' | 'done' | 'masked';
export type Vital = 'ssh' | 'network' | 'names' | 'time' | 'core' | 'nova' | 'chosen';
export interface Service {
  unit: string;
  name: string;
  title: string;
  known?: string;
  group: 'mine' | 'applications' | 'system' | 'personal';
  state: StateId;
  since?: string;
  memory: number;
  project?: { id: string; name: string };
  vital?: Vital;
  can: Verb[];
  triggers: { name: string; armed: boolean }[];
  restarts: number;
  exit?: { code: number; signal: boolean; at?: string; text: string; cause: string };
  atStart?: string;
  /** How it begins; missing: it runs, and would not be there after a restart of the server. */
  mode: Mode;
  missing?: boolean;
  own?: boolean;
  seen?: boolean;
}
/** A change that the safety timer takes back, or one that is over. */
export interface Change {
  id: string;
  unit: string;
  action: string;
  began: string;
  until: string;
  left: number;
  state: 'waiting' | 'confirmed' | 'returned' | 'broken';
  reason?: 'timer' | 'start' | 'person' | 'failed';
  proof?: string;
  settled?: string;
  restored: string[];
  trouble?: string[];
}
export interface Listing {
  services: Service[];
  counts: Record<string, number>;
  changes: Change[];
  now: string;
  minutes: number;
  personal?: Fault;
}
export interface Details extends Service {
  file?: string;
  account?: string;
  aliases: string[];
  needs: string[];
  neededBy: string[];
  conflicts: string[];
  ports: number[];
  effects: Partial<Record<Verb, { others: string[]; class?: Vital; by?: string }>>;
}
export interface Result { unit: string; state: StateId; wakes: string[]; tested: boolean; reset: boolean }

export interface Line { n: number; section: string; key: string; value: string; path: string; over?: string }
export interface Told {
  unit: string;
  files: { path: string; text: string; kind: 'package' | 'server' | 'addition' | 'nova' | 'passing' }[];
  settings: Line[];
  hidden: string[];
  stale?: Fault;
  updated?: string;
  programs: string[];
  mode: Mode;
  starters: string[];
  past: { at: string; kind: string; reason: string; by?: string }[];
}
export interface Known { section: string; key: string; kind: string; list: boolean; values?: string[]; min?: number; max?: number; offered: boolean }
export interface Settings {
  unit: string;
  text: string;
  print: string;
  versions: { id: string; at: string; person: string; text: string }[];
  form: { key: string; value: string; from?: string; ours: boolean }[];
  known: Known[];
  files: string[];
  runs: boolean;
  vital?: Vital;
  root: boolean;
}
export interface SetOut { unit: string; restarted: boolean; version: string; settings: string[]; waits?: Change }
export interface Cause { id: string; text: string; next: string; port?: number; path?: string; line?: string }
export interface Failure extends Service { cause: Cause; harmless?: string; times: number; others: string[]; note?: Fault; lines: string[] }
export interface Failures { failures: Failure[]; past: { unit: string; name: string; times: number; last: string; cause: string }[] }
export interface Words { kind: 'text' | 'boot' | 'every' | 'start' | 'calendar'; text?: string; minutes?: number }
export interface Timer {
  unit: string;
  name: string;
  title: string;
  known?: string;
  group: string;
  service: string;
  on: boolean;
  mode: Mode;
  words: Words[];
  written: string;
  next: string[];
  last?: string;
  result: string;
  catchUp: boolean;
  spread: number;
  changed: boolean;
  vital?: Vital;
  may: string[];
  near: string[];
}
export interface Source { command: string; dir?: string; vars?: Record<string, string>; from?: { pid: number; began: string; vars: string[] }; project?: string; env?: string }
export interface Trial {
  alive: boolean;
  left: boolean;
  code: number;
  ms: number;
  ports: number[];
  lines: string[];
  why?: string;
  command: string[];
  shell: boolean;
  problem?: Fault;
  cause?: Cause;
  exists?: { unit: string; name: string; state: StateId };
  without: string[];
  suggest: { name: string; dir: string };
}
export interface Program { pid: number; began: string; dir: string; text: string; vars: string[]; ports: number[] }
export interface Plan { id: string; action: 'restart' | 'off'; at: string; person: string; reason: string; state: 'planned' | 'blocked' | 'going' | 'back' | 'canceled' | 'failed'; waits?: string; error?: Fault; took?: number; missing: string[] }
export interface Power {
  server: string;
  work: { title: string; person?: string; blocks: boolean }[];
  hindrances: { who: string; why: string }[];
  people: { name: string; signed: boolean; shells: number }[];
  missing: Service[];
  encrypted: boolean;
  window: string;
  plan?: Plan;
  blocked?: Fault;
}
