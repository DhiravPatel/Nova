export type Env = 'development' | 'test' | 'production';
export const environments: Env[] = ['development', 'test', 'production'];
export type Kind = 'password' | 'key' | 'token' | 'certificate' | 'other';
export const kinds: Kind[] = ['password', 'key', 'token', 'certificate', 'other'];

export interface Use { env: Env | ''; kind: string; target: string; name: string; form: 'variable' | 'file'; under: string; running: boolean; stale: boolean }
export interface Secret {
  id: string; project: string; projectName: string; env: Env | ''; name: string; kind: Kind; origin?: string; owner: string; ownerName: string; note: string; ends?: string;
  hidden: boolean; off: boolean; version: number; createdAt: string; changedAt: string; usedAt?: string; uses: Use[]; unused: boolean; old: boolean; left?: number; change?: 'running' | 'stopped' | 'failed'; copies: number;
}
export interface Scope { id: string; name: string; mine: boolean; programs: { id: string; name: string }[] }
export interface Listing { secrets: Secret[]; projects: Scope[]; server: boolean }
export interface Step { program: string; name: string; state: 'waiting' | 'done' | 'failed' | 'undone'; error?: string }
export interface Detail extends Secret {
  versions: { n: number; at: string; person: string; current: boolean }[];
  seen: { person: string; at: string; reason: string; n: number }[];
  same: { id: string; name: string; env: Env }[];
  files: { file: string; line: number }[];
  searched?: string; steps?: { old: number; new: number; state: 'running' | 'stopped' | 'failed' | 'done'; at: string; steps: Step[] };
  outside: boolean; hide: number; reason: boolean;
}
export type Hint = 'leaked' | 'shared' | 'ends' | 'origin';
export interface Stored { id: string; env: Env | ''; version: number; new: boolean }
export interface StoreOut { secrets: Stored[]; hints: Hint[] }
export interface Entry { name: string; line: number; secret: boolean; kind: Kind; origin?: string; empty: boolean; example: boolean; known: 'new' | 'same' | 'other' }
export interface Look { entries: Entry[]; wrong: number[]; version?: string; open: boolean }
export interface Files { files: string[]; kept: { id: string; file: string; until: string }[] }
export interface Taken { secrets: Stored[]; plain: number; same: number; kept?: { id: string; file: string; until: string } }
