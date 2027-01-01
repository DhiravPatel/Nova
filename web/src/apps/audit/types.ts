import type { Fault } from '@/sdk';

export type Result = 'done' | 'failed' | 'refused' | 'unknown' | 'running';
export interface Entry {
  seq: number;
  id: string;
  at: string;
  endedAt?: string;
  tookMs: number;
  person: string;
  personName: string;
  way: 'screen' | 'background' | 'console' | 'nova' | 'door';
  ip: string;
  action: string;
  module: string;
  title: string;
  risk: string;
  object: { kind: string; id: string; name: string; project?: string };
  /** One elevation: everything with the same value belongs together. */
  raised?: string;
  raisedFor?: string;
  program?: string;
  result: Result;
  error?: string;
  says?: string;
  detail: Record<string, unknown> | null;
}
export interface Step {
  seq: number;
  at: string;
  phase: string;
  hash: string;
}
export interface Page {
  entries: Entry[];
  next: number;
  searchedTo?: string;
  removedTo?: string;
  notice?: Fault;
}
export interface Chosen {
  text?: string; person?: string; module?: string; result?: string; risk?: string; kind?: string; object?: string; objectName?: string; address?: string; time?: string; from?: string; to?: string; form?: string;
}
export interface Filter { id: string; name: string; shared: boolean; mine: boolean; by?: string; at: string; chosen: Chosen }
export interface Happening {
  at: string;
  name: string;
  text: string;
  detail?: string;
  elsewhere?: boolean;
}
export interface History { entries: Entry[]; events: Happening[]; names: string[]; next: number; since?: string; notice?: Fault }
export interface Rules { keepDays: number; addresses: 'full' | 'shortened' | 'none' }
export interface RulesState extends Rules { minDays: number; maxDays: number; minWhy?: string; perDay: number; bytes: number; free: number; entries: number; firstAt: string; gone: number }
export interface Report { rule: Rules; person: string; name: string; at: string; actions: number; about: number; firstAt: string; lastAt: string; sessions: number; addresses: { ip: string; count: number; lastAt: string }[] }
export interface Break {
  kind: 'changed' | 'missing' | 'anchor' | 'guard';
  seq: number;
  at?: string;
  after: string;
  missing: number;
}
export interface Check {
  at: string;
  ok: boolean;
  checked: number;
  missing: number;
  hash?: string;
  breaks: Break[];
}
export interface LogState {
  entries: number;
  firstAt: string;
  keepDays: number;
  looks: 'none' | 'sensitive' | 'all';
  check: Check | null;
  removed: { count: number; to: string } | null;
}
export interface Choices {
  people: { id: string; name: string }[];
  modules: string[];
}
