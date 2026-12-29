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
}
