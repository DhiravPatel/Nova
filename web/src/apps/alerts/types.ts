import { format, type Fault, type ObjectRef, type Params } from '@/sdk';

export type Severity = 'notice' | 'warning' | 'critical';
export interface Alert {
  id: string; rule: string; object: ObjectRef; severity: Severity; state: 'open' | 'taken' | 'postponed' | 'resolved' | 'closed'; title: string; first: string; detail?: string;
  value: number; worst: number; threshold: number; unit: string; began: string; opened: string; resolved?: string; by?: string; until?: string; note?: string; returned: number;
  closed?: string; byId?: string; takenAt?: string; with?: string[];
  /** Equal events that were joined, and things that one alert stands for. */
  count?: number; many?: number;
  /** The alert that explains this one. */
  cause?: string; causeLeft?: boolean; held?: boolean;
  tried?: { step: string; text: string; at: string; by: string; before?: string[] };
}
export interface Overview { open: Alert[]; recent: Alert[]; outside: boolean; lastTest?: string; reminder?: Fault }
/** What a person can do: a place in an application, or an action that the kernel judges as always. */
export interface Step { id: string; text: string; app?: string; params?: Params; action?: string; input?: Record<string, unknown>; risk: string; effect?: string; may: boolean; who?: string[]; tried?: boolean }
export interface Brief { id: string; title: string; state: Alert['state']; severity: Severity; object: ObjectRef }
export interface AlertDetail extends Alert {
  history: { at: string; before: string; after: string; person?: string; note?: string }[]; earlier: Alert[]; above?: Brief; below: Brief[]; steps: Step[]; books: { id: string; name: string }[];
  notice?: Fault; next?: string; contact: string[]; explanation?: string; own: boolean; changes?: { list: { at: string; title: string; object: ObjectRef; by?: string; near: boolean }[]; notice?: Fault }; curve: [number, number][];
}
export interface Rule {
  id: string; name: string; module: string; severity: Severity; first: string; on: boolean; threshold: number; standard: number; changed: boolean; unit: string; min: number; max: number; afterMs: number; learning: boolean; lastAt?: string; open: number; own?: Own; change: boolean;
}
export interface Floods { by: 'cause' | 'project' | 'time' | 'off'; repeat: 'often' | 'never'; minutes: number }
export interface Rules { set: string; effective: string; rules: Rule[]; missing: number; floods: Floods }
export const conditions = ['above', 'below', 'unusual', 'missing', 'event', 'log'] as const;
/** What a rule about logs looks for (LOG-03). */
export interface Search { sources: string[]; text?: string; levels?: string[] | null }
export interface Own {
  id: string; name: string; condition: (typeof conditions)[number]; value: string; match?: string; search?: Search; threshold: number; margin: number; forSeconds: number; severity: Severity; missing: 'quiet' | 'alert'; explanation: string; first: string; people: string[]; channels: string[]; on: boolean;
  title: string; unit: string; object: ObjectRef; need?: string; version: number; at: string; by: string;
}
/** What a person writes; the rest is added by Core. */
export type OwnIn = Pick<Own, 'id' | 'name' | 'condition' | 'value' | 'match' | 'search' | 'threshold' | 'margin' | 'forSeconds' | 'severity' | 'missing' | 'explanation' | 'first' | 'people' | 'channels' | 'on'>;
export interface Preview { since: string; times: number; totalMs: number; firings: { from: string; until: string; worst: number }[]; curve: [number, number][]; limit?: number; gaps: boolean; notice?: Fault; better?: number; now?: number }
export interface Curve { name: string; title: string; unit: string; group: string; coarse: boolean; object: ObjectRef }
export interface Named { id: string; name: string }
export interface Choices { curves: Curve[]; events: Named[]; people: Named[]; channels: Named[]; projects: Named[]; logs?: boolean }
export const windowFor = ['server', 'project', 'rule', 'person'] as const;
export interface QuietTime {
  id: string; for: (typeof windowFor)[number]; target: ObjectRef; from: string; until: string; repeat?: 'daily' | 'weekly'; days?: number[]; zone?: string; end: string; hold: boolean; reason: string; by: string; auto?: boolean; objects?: ObjectRef[];
  kept: { at: string; rule: string; title: string; severity: Severity; object: ObjectRef }[]; closed?: string; open: boolean; next?: string; nextUntil?: string; still: number; change: boolean;
}
export interface Noisy { rule: string; name: string; own: boolean; times: number; ignored: number; short: number; worst: number; threshold: number; better?: number }
export interface Report { from: string; total: number; noisy: Noisy[] }
export interface Life { on: boolean; hint?: string; minutes: number; proof: 'new' | 'trying' | 'proven' | 'failed'; proven?: string; tried?: string; alarm?: string; good?: string; failed: number; reason?: string; away?: string; example: string; notice?: Fault }
export const kinds = ['email', 'slack', 'discord', 'teams', 'telegram', 'ntfy', 'pagerduty', 'webhook'] as const;
export type Kind = (typeof kinds)[number];
export interface Config { host?: string; port?: number; security?: string; user?: string; from?: string; to?: string[]; ownNetwork?: boolean; server?: string; target?: string }
export interface Channel {
  id: string; name: string; kind: Kind; severity: Severity; config: Config; hint?: string; hasKey: boolean; state: 'new' | 'asked' | 'works' | 'fails'; owner: string; provenAt?: string; testedAt?: string; goodAt?: string; badAt?: string; reason?: string; notice?: Fault;
}
export interface Delivery { id: string; at: string; kind: string; severity: Severity; state: 'waiting' | 'sent' | 'failed' | 'combined'; title: string; attempts: number; nextAt?: string; sentAt?: string; error?: Fault }
export const tones = { critical: 'danger', warning: 'warning', notice: 'info' } as const;

/** A value in the unit of its curve. */
export function amount(unit: string, v: number | undefined): string {
  if (v === undefined) return format.number(NaN);
  return unit === 'percent' ? format.percent(v / 100, v < 10 ? 1 : 0) : unit === 'bytes' ? format.bytes(v) : unit === 'bytes/s' ? format.rate(v) : unit === 'ms' ? format.duration(v) : format.number(v, 1);
}
