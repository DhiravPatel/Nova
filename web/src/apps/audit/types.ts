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
  object: { kind: string; id: string; name: string };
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
}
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
