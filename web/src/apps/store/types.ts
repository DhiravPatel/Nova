import type { Fault } from '@/sdk';

export interface Account { kind: 'generated' | 'setup' | 'open'; user?: string; secret?: string; path?: string; text: string }
export interface Checked { at: string; version: string; arch: string; rest: number; most: number; seconds: number; space: number }
export interface Short { what: 'processor' | 'memory' | 'space' | 'rights'; need?: number; have?: number }
export interface Change { text: string; attention?: boolean }
export interface Past { version: string; date: string; changes: Change[] }

export interface Entry {
  id: string; name: string; purpose: string; words: string[]; icon: string; licence: string; commercial?: string; home: string; source: string; people: number; ended?: boolean; arch: string[];
  account: Account; https?: boolean; export?: string; itself?: boolean; wants?: string[]; checked?: Checked;
  version: string; date: string; days: number; limit: number; parts: string[]; data: boolean; fits: boolean; why: Short[]; here: { id: string; name: string }[]; score: number;
}
export interface ListHead { day: string; origin: 'nova' | 'fetched' | 'file'; count: number; warning?: Fault }
export interface StoreList extends ListHead { cards: Entry[]; hidden: number }
export interface EntryDetail extends Entry { list: ListHead; file: string; images: string[]; volumes: string[]; history: Past[]; free: string }

export interface Part { service: string; container: string; state: string; health?: string; image: string }
export type AppState = 'installing' | 'ready' | 'unready' | 'updating' | 'removing' | 'kept';
export type Follow = 'tell' | 'window' | 'small';
export interface Installed {
  id: string; name: string; entry: string; title: string; icon: string; purpose: string; engine: string; stack: string; project: string; projectName: string; version: string; state: AppState; problem?: Fault;
  parts: Part[]; port: number; address?: string; host?: string; wish?: string; https?: boolean; opened: boolean; account: Account; secret?: string; follow: Follow; newer?: string; small?: boolean; itself?: boolean; ended?: boolean; gone?: boolean;
  hasData: boolean; at: string; by: string; until?: string;
}
export interface InstalledList { apps: Installed[]; kept: Installed[] }
export interface Before { id: string; at: string; until: string; version: string; why: 'update' | 'back' | 'restore' }
export interface AppDetail extends Installed { before: Before[]; skipped: string[]; backup: '' | 'none' | 'covered'; export?: string; home: string; edited: boolean }
export interface Done { app: string; name: string; backup?: string; notes: string[] }

export interface Conflict { line: number; base: string[]; mine: string[]; theirs: string[] }
export interface UpdateLook {
  from: string; to: string; through: string[]; notice?: Fault; changes: Past[]; edited: boolean; file: string; conflicts: Conflict[]; data: number; itself?: boolean; skipped?: boolean; keep: number;
}
export interface UpdateDone { app: string; from: string; to: string; copy?: string }
export interface AppFile { file: string; base: string; own: string; mark: string }

export interface RemoveLook {
  parts: Part[]; volumes: { key: string; name: string; size: number }[]; size: number; copies: number; addresses: { id: string; name: string; last?: string }[]; last?: string; secret: boolean; project: string; projectToo: boolean;
  neighbours: { name: string; project?: string; part: string; why: string }[]; notice?: Fault; export?: string; exported: boolean; days: number;
}
export interface Stayed { what: 'data' | 'address' | 'secret' | 'project' | 'folder'; name: string; why: 'wish' | 'shared' | 'failed'; until?: string }
export interface Removed { name: string; gone: string[]; stayed: Stayed[] }
export interface BackupCopy { copy: string; at: string; version: string; bytes: number; tested?: string; name: string }
