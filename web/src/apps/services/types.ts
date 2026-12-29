import type { Fault } from '@/sdk';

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
