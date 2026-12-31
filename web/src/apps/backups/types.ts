import type { Fault, Job } from '@/sdk';

/** Where copies lie. Access data only travel to the server, never back. */
export interface Place {
  kind: 's3' | 'sftp' | 'folder'; prefix?: string; ownNetwork?: boolean;
  endpoint?: string; region?: string; bucket?: string; accessKey?: string; secretKey?: string;
  host?: string; port?: number; user?: string; password?: string; privateKey?: string; hostKey?: string;
  folder?: string; mark?: string;
}
export type Answer = 'yes' | 'no' | 'unknown';
export interface Rating { machine: Answer; provider: Answer; mistake: Answer; attack: Answer; same?: string }
export interface Look { hostKey?: string; fingerprint?: string; deletes: boolean; lock?: string; up: number; down: number; free: number; total: number; sameDisk?: boolean; address?: string; region?: string; mark?: string }
export interface LookOut extends Look { rating: Rating; foreign: number }
export interface PlaceIn { target?: string; name: string; place: Place; expires?: number; anyway?: boolean }
export interface Target { id: string; name: string; place: Place; expires: number; look?: Look; lookAt?: string; rating: Rating; addedAt: string; error?: Fault; errorAt?: string; bytes: number; copies: number }

export interface Key { id: string; password: boolean; createdAt: string; confirmedAt?: string; triedAt?: string; retiredAt?: string; why?: string; copies: number; try: boolean; ask?: number[] }
export interface MadeKey { words: string[]; ask: number[] }

export type Kind = 'project' | 'folder' | 'records' | 'database';
export interface Cover { kind: Kind; id: string; name: string; dir?: string; account?: string; last?: string; also?: string[] }
export interface Keep { hourly?: number; daily?: number; weekly?: number; monthly?: number; yearly?: number; atLeast: number }
export interface Folder { account: string; dir: string; skip?: string[]; all?: boolean }
export type Every = 'hour' | 'day' | 'week';
export type Often = 'week' | 'month' | 'quarter' | 'never';
export interface Plan {
  id: string; name: string; everything: boolean; projects: string[]; folders: Folder[]; /** Those without a project; the others belong to it. */ databases?: string[] | null; records: boolean; targets: string[]; every: Every; at: number; weekday: number; keep: Keep;
  test: Often; missing: number; unusual: number; paused: boolean; createdAt: string; nextAt: string; nextTest: string;
}
export type Health = 'untested' | 'healthy' | 'warning' | 'failed' | 'paused';
export interface PlanView extends Plan { health: Health; reasons: string[]; last?: Copy; lastGood?: Copy; lastTest?: Test; copies: number; covers: Cover[] }
export type PlanIn = Partial<Omit<Plan, 'id'>> & { plan?: string; later?: boolean };
export interface PlanOut { plan: Plan; before?: Plan; job?: Job }
export interface Overview { plans: PlanView[]; targets: Target[]; key?: Key; old: Key[]; open: Cover[]; waiting: number; running?: string; usual: Keep }

export interface Part extends Cover { files: number; bytes: number; new: number; changed: number; failed: number; databases: number; error?: Fault; /** Of a database with a server of its own. */ version?: string; project?: string }
export interface Held { target: string; state: 'there' | 'absent' | 'gone' | 'kept'; checkedAt?: string; error?: string }
export interface Copy {
  id: string; name: string; plan?: string; state: 'running' | 'complete' | 'tested' | 'damaged' | 'removed'; at: string; ended?: string; why: string; note?: string; until?: string; protect?: string;
  parts: Part[]; files: number; raw: number; new: number; known: number; changed: number; unusual?: string; seen?: boolean; error?: Fault; tested?: string; held: Held[];
}
export interface Fate { id: string; at: string; stays: boolean; why: string }
export interface Copies { copies: Copy[]; more: boolean; fates: Record<string, Fate> }

export interface Check { part: string; what: 'files' | 'database' | 'records'; name?: string; ok: boolean; n: number; why?: string }
export interface Test { id: string; plan: string; copy: string; target: string; at: string; ended: string; ok: boolean; files: number; bytes: number; checks: Check[] | null; error?: Fault; copyAt: string }

export interface Left { path: string; why: string; bytes: number; files: number }
export interface Size extends Cover { bytes: number; files: number; left: Left[] | null; databases: string[] | null; partial: boolean }
export interface Estimate { first: number; all: number; seconds: number; short?: { target: string; days: number } }

export interface Seen { name: string; kind: 'file' | 'folder' | 'link'; size: number; mtime: string; mode: number; link?: string; changed?: boolean; error?: string }
export interface Browse { copy: Copy; part: Part; entries: Seen[]; partial: boolean; failed: string[] | null }
export interface Peek extends Seen { text: string; binary: boolean; cut: boolean }
export interface Moment extends Omit<Seen, 'kind'> { copy: string; at: string; kind: Kind; id: string; path: string; gone?: boolean; what?: Seen['kind'] }
export interface History { moments: Moment[]; partial: boolean }
export interface FilesOut { files: number; bytes: number; names: string[] | null; aside?: string; failed: { path: string; error: string }[] | null; failedN: number; missing: string[] | null; missingN: number; undo?: string }
export interface ProjectOut { project: string; name: string; files?: FilesOut; notes: string[] | null; port?: number; start?: Fault }
