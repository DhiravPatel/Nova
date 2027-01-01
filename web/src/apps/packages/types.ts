import type { Fault, ObjectRef } from '@/sdk';

/** Mirrors internal/helper/pkg/pkgapi and internal/modules/pkg. */
export interface Exact { name: string; version?: string }
export interface Part {
  name: string; arch: string; from?: string; to?: string; asked: boolean; unused?: boolean; size: number; disk: number;
  summary?: string; source?: string; kernel?: boolean; returns?: boolean;
}
export type Do = 'install' | 'update' | 'remove' | 'back' | 'finish';
export interface Use { kind: 'service' | 'personal' | 'container' | 'session' | 'nova' | 'system'; name: string; uid?: number; title: string; project?: string; projectName?: string }
export interface Folder { path: string; size: number; changed: string }
export interface Asked { do: Exclude<Do, 'finish'>; packages: Exact[]; recommended?: boolean; purge?: boolean; unused?: boolean }
export interface Preview {
  id: string; do: Do; made: string; install: Part[]; update: Part[]; remove: Part[]; idle: Part[]; download: number; disk: number; free: number;
  services: { package: string; service: string; ports: number[] | null }[]; parents: { name: string; of: string }[]; left: Folder[]; kept?: string;
  confirm: string; uses: Use[]; problem?: Fault; server: boolean;
  restore: { copies: boolean; projects: ObjectRef[]; returns: number; updates: number };
  quiet?: Fault; ssh: boolean;
}
export interface Setting { package: string; file: string; other: string; kept: boolean }
export interface Run {
  id: string; do: Do; person: string; at: string; ended?: string; phase: 'waiting' | 'fetching' | 'changing' | 'checking' | 'over'; percent: number; now?: string;
  result: '' | 'worked' | 'partly' | 'failed' | 'interrupted' | 'nothing'; parts: Part[]; problem?: Fault;
  broken: { unit: string; problem: Fault; back: Exact[] }[]; quiet: number[]; brought: { name: string; runs: boolean; held: boolean }[]; opened: number[];
  settings: Setting[]; ssh?: string; kept: boolean; left: Folder[]; copies: string[]; log: string[];
}
/** What the job adds at its end. */
export interface Done extends Run { restarted: string[]; failed: string[]; later: string[]; server: boolean }
export interface Auto {
  mechanism: string; package: string; installed: boolean; on: boolean; which: string; restart: boolean; restartAt?: string;
  skips: string[]; lastAt: string; nextAt: string; last: string[]; failed?: string; unit: string;
}
export interface Silent { address: string; why: string; detail: string }
export interface Overview {
  family: 'apt' | 'dnf'; system: string; listsAt: string; half: string[]; cut: boolean; busy?: string; auto: Auto;
  lists?: Fault; quiet?: Fault; autoProblem?: Fault; unfinished?: Fault; silent: Silent[]; due?: string; run?: Run; job?: string;
}
export interface Update {
  name: string; arch: string; from: string; to: string; kind: 'security' | 'repair' | 'version'; severity?: string; size: number; summary: string; source: string;
  kernel: boolean; waits?: string; uses: Use[]; attacked: boolean; server: boolean;
}
export interface Updates { list: Update[]; security: number; size: number; projects: ObjectRef[] }
export interface Change { version: string; text: string[] | null; holes: string[] | null }
export interface Installed { name: string; arch: string; version: string; summary: string; size: number; chosen: boolean; vital: boolean; source: string; held: boolean }
export interface Found { name: string; summary: string; version: string; installed?: string; size: number; source: string; foreign: boolean; by: string; newer?: string }
export interface Results { list: Found[]; foreign: number; quiet?: Fault; listsAt?: string }
export interface Stale extends Use { programs: string[]; files: string[]; count: number; account?: string; alone: boolean; problem?: Fault; vital?: string; seen: boolean }
export interface Restarts { list: Stale[]; server: boolean; kernel: string; installed: string; patched?: string; for: string[]; since?: string }
export interface Key { print: string; owner: string; created?: string; ends?: string; expired: boolean; revoked: boolean }
export interface Source {
  id: string; name: string; address: string; suites: string[]; parts: string[]; file: string; on: boolean; own: boolean; nova: boolean; added: boolean; keys: Key[];
  limited: boolean; only: string[]; used: number; names: string[]; lists?: string; warnings: string[]; problem?: Fault; others: { name: string; newer: string }[]; silent?: string;
}
export interface Sources { list: Source[]; family: 'apt' | 'dnf'; system: string; unsafe: number }
export interface Renewed { restarted: string[]; failed: string[]; left: string[] }
