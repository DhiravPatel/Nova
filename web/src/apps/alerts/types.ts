import type { Fault, ObjectRef } from '@/sdk';

export type Severity = 'notice' | 'warning' | 'critical';
export interface Alert {
  id: string; rule: string; object: ObjectRef; severity: Severity; state: 'open' | 'taken' | 'postponed' | 'resolved' | 'closed'; title: string; first: string; detail?: string;
  value: number; worst: number; threshold: number; unit: string; began: string; opened: string; resolved?: string; by?: string; until?: string; note?: string; returned: number;
}
export interface Overview { open: Alert[]; recent: Alert[]; outside: boolean; lastTest?: string; reminder?: Fault }
export interface AlertDetail extends Alert { history: { at: string; before: string; after: string; person?: string; note?: string }[]; earlier: Alert[] }
export interface Rule {
  id: string; name: string; module: string; severity: Severity; first: string; on: boolean; threshold: number; standard: number; changed: boolean; unit: '' | 'percent' | 'crashes'; min: number; max: number; afterMs: number; learning: boolean; lastAt?: string; open: number;
}
export interface Rules { set: string; effective: string; rules: Rule[]; missing: number }
export const kinds = ['email', 'slack', 'discord', 'teams', 'telegram', 'ntfy', 'pagerduty', 'webhook'] as const;
export type Kind = (typeof kinds)[number];
export interface Config { host?: string; port?: number; security?: string; user?: string; from?: string; to?: string[]; ownNetwork?: boolean; server?: string; target?: string }
export interface Channel {
  id: string; name: string; kind: Kind; severity: Severity; config: Config; hint?: string; hasKey: boolean; state: 'new' | 'asked' | 'works' | 'fails'; owner: string; provenAt?: string; testedAt?: string; goodAt?: string; badAt?: string; reason?: string; notice?: Fault;
}
export interface Delivery { id: string; at: string; kind: string; severity: Severity; state: 'waiting' | 'sent' | 'failed' | 'combined'; title: string; attempts: number; nextAt?: string; sentAt?: string; error?: Fault }
export const tones = { critical: 'danger', warning: 'warning', notice: 'info' } as const;
