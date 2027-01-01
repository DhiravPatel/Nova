/** Answers of internal/modules/upd. */
export interface Note { kind: 'changed' | 'security' | 'fixed' | 'new'; module?: string; text: string }
export interface Version { version: string; channel: string; date: string; security: boolean; critical?: boolean; supportedUntil: string; notes: Note[] | null }
export interface SecurityNotice {
  id: string; date: string; severity: Urgency; urgency: Urgency; title: string; text: string; fixed?: string;
  concerned: boolean; why: string; closed: boolean; lifted: boolean; message?: string;
}
export type Urgency = 'critical' | 'high' | 'medium' | 'low';
export interface Exchange {
  id: string; phase: 'available' | 'prepared' | 'trial' | 'switching' | 'watched' | 'kept' | 'returning' | 'returned' | 'failed';
  from: string; to: string; back?: boolean; changed: string; watchEnds?: string; reason?: string; downMs?: number;
}
export interface Status {
  version: string; channel: string; repository: string; updates: boolean; checkedAt?: string; problem?: string; detail?: string;
  supportedUntil?: string; unsupported: boolean; offer?: Version; notices: SecurityNotice[]; update?: Exchange; previous?: { version: string; until: string };
  earlier: EarlierVersion[]; supportEnds?: boolean; paused?: boolean;
}
export interface EarlierVersion { version: string; until: string; at: string; newer?: boolean; holes: { id: string; title: string; severity: Urgency }[]; attacked?: boolean }
export interface Look {
  version: string; translated: boolean; reason?: string; unknown: string[]; message?: string;
  lost?: { since: string; days: number; people: number; projects: number; entries: number };
}
export interface Channel { id: string; chosen: boolean; newest?: Brief; offer?: Brief; behind: boolean; message?: string; ends?: string }
export interface Brief { version: string; date: string; supportedUntil?: string }
export interface Part { id: string; state: 'ok' | 'asleep' | 'silent' | 'unknown'; ms: number; since?: string; restarted?: string; message?: string; detail?: string; memory: number; canStart: boolean }
export interface Self {
  ok: boolean; at: string; version: string; parts: Part[]; waiting: number; running: number;
  memory: { used: number; promised: number; people: number; shells: number; over: boolean; cause?: string; known: boolean };
  records: { size: number; copy?: string; tooOld: boolean };
  errors: { at: string; level: 'warning' | 'error'; text: string }[];
}
export interface Report { version: string; at: string; files: number; findings: { kind: string; name: string; problem: string; choice?: boolean }[]; disk?: string; kept: string[] }
export interface Span { since: string; until?: string; by: string; reason: string }
export interface Safe { active: boolean; now?: Span; on: string[]; left: string[]; broken: { module: string; reason: string }[]; off: { module: string; note: string; at: string }[]; last?: Span; missed: string[] }
export interface FactPart { id: string; text: string; missing?: string }
export interface Facts { id: string; at: string; hours: number; parts: FactPart[] }
export interface FactFile { name: string; at: string; size: number }
