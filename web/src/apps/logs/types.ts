import type { Fault } from '@/sdk';

export interface Source { kind: 'service' | 'kernel' | 'file'; name?: string; service?: string; path?: string; size?: number }
export interface Sources { sources: Source[]; missing?: Fault }
export interface Pattern { id: string; name: string; expr: string; at: string; by: string }
export interface Hiding { patterns: Pattern[]; finds: { source: string; kind: string; firstAt: string; lastAt: string }[] }
export interface Trial { lines: number; hidden: number; share: number; own: boolean; examples: string[]; allowed: boolean }

/** One log that the person may read (LOG-01). */
export interface Listed {
  key: string; kind: string; name: string; project?: string; projectName?: string; path?: string; service?: string; running?: boolean; size?: number;
  zone?: string; format?: string; own?: string; kept?: boolean; helper?: boolean; age?: number;
}
export interface All { sources: Listed[]; projects: { id: string; name: string }[]; missing?: Fault; formats: string[] }
export interface Unread { source: number; key: string; fault: Fault }

export interface Hit { id: string; at?: string; text: string; level?: string; from?: string; source?: number; cut?: number; pos?: string; fields?: Record<string, string> }
export interface SearchState { key: string; name: string; found: number; looked: number; read: number; all?: number; back?: string; local?: boolean; skipped?: string[]; done: boolean; short?: string; fault?: Fault }
export interface Found {
  hits: Hit[]; more: boolean; found: number; bars: { at: string; errors: number; warnings: number; others: number }[]; stepMs: number; from?: string; to: string;
  sources: SearchState[]; unread: Unread[]; done: boolean; waiting?: boolean; leftMs?: number; notice?: Fault;
}
export interface Spot { file: string; line: number; in?: string }
export interface Value { name: string; value: string; as?: string; nested?: boolean }
export interface Detail extends Hit { format: string; message: string; details: Value[] | null; spot?: Spot }
export interface FormatTrial { format: string; fits: number; of: number; not: string[]; example?: { format: string; message: string; level?: string; fields: Value[] }; text?: string; warning?: Fault; before?: string }

export type ErrorState = 'open' | 'seen' | 'solved';
export interface Group {
  id: string; project?: string; projectName?: string; title: string; level: string; spot?: Spot; source: string; sourceName: string; state: ErrorState; firstAt: string; lastAt: string; count: number;
  release?: { id: string; app: string; env: string; title: string; at: string }; returned?: boolean; split?: boolean; by?: string; byAt?: string; hours: number[];
}
export interface Groups { groups: Group[]; counts: Record<ErrorState, number>; more: boolean; lookedAt?: string }
export interface GroupDetail extends Group { samples: { at: string; source: string; pos?: string; text: string }[]; mixed?: Fault }
export interface Tell { new: boolean; returned: boolean; many: boolean }

export interface ViewSpec { name: string; description?: string; sources: string[]; text?: string; levels?: string[] | null; columns?: string[] | null; last: number; live: boolean }
export interface SavedView extends ViewSpec { id: string; project?: string; projectName?: string; home: boolean; version: number; owner: string; mine: boolean; usedAt?: string; changedAt: string; changedBy: string; canChange: boolean }
export interface OpenedView extends SavedView { lost: { key: string; name?: string; instead?: string; insteadName?: string; fault: Fault }[] }
export interface ViewVersion extends ViewSpec { version: number; at: string; by: string }

export interface Candidate { path: string; size: number; mod: number; program?: string; growing?: boolean; readable: boolean; like?: number; project?: string; projectName?: string; added?: string }
export interface Look { files: number; size: number; newest: string; format: string; fits: number; of: number; zoned: boolean; sample: string[]; project?: string; projectName?: string; name: string; helper: boolean; age?: number; large?: boolean }
export interface Added { id: string; path: string; name: string; project?: string; helper: boolean; age?: number }

export interface Stored { key: string; kind: string; name: string; path?: string; projectName?: string; size: number; hour: number; day: number; entries: number; kept: boolean; above: boolean; flood: boolean; rule: boolean }
export interface Storage { sources: Stored[]; limit: number; days: number; since?: string; missing?: Fault }
export interface Noisy { messages: { title: string; from?: string; level?: string; count: number; share: number }[]; looked: number; hours: number; short: boolean }

/** What the page "All logs" shows; it stands in the address of the window. */
export interface Chosen { sources: string[]; last: number; from?: string; to?: string; level: LevelChoice; text: string; find: boolean; columns: string[] }
export type LevelChoice = 'all' | 'info' | 'warnings' | 'errors';
