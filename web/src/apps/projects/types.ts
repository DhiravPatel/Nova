import type { Fault, Job } from '@/sdk';

export interface Part { id: string; name: string; kind?: string; command: string; dir?: string; port: boolean; health?: string; memoryMB?: number }
export interface Now {
  phase: 'starting' | 'ready' | 'waiting' | 'ended'; reason?: 'stop' | 'exit' | 'crash' | 'memory' | 'lost' | 'start'; code: number; restarts: number; port?: number;
  listen?: { port: number; open: boolean }[]; startedAt: string; readyAt?: string; endedAt?: string; detail?: string;
}
export interface LivePart extends Part { number?: number; real?: number; wanted: boolean; now?: Now }
export interface PortRow { port: number; part: string; name: string; running: boolean; open: boolean; actual?: number }
export type State = 'creating' | 'incomplete' | 'ready' | 'running' | 'degraded' | 'archived';
export type Missing = 'choice' | 'trust' | 'runtime' | 'dependencies' | 'variables';
export interface Project {
  id: string; name: string; dir: string; account: string; source: 'template' | 'folder' | 'repository' | 'archive'; origin: string; language: string; framework: string; state: State; missing?: Missing;
  trusted: boolean; readOnly: boolean; autoStart: boolean; decided: boolean; startedBy?: string; createdAt: string; activeAt: string; parts: LivePart[]; owner: string; mine: boolean; busy: boolean; ports: PortRow[];
  /** May start and stop it, also from another account (PRJ-07). */
  runs?: boolean;
}

export interface Member { person: string; name: string; role?: string; account: boolean; whole: boolean; single: boolean; self: boolean; may: boolean; until?: string }
export interface Members { members: Member[]; may: boolean; roles: string[]; people: Member[]; roster: boolean; account?: string }
export interface MemberSet { person: string; name: string; before: string; role: string }

export interface ReadyPoint { id: string; state: 'ok' | 'open' | 'unknown'; data?: Record<string, unknown>; reason?: Fault; decided?: { as: 'elsewhere' | 'not-needed'; note: string; by: string; at: string } }
export interface Ready { level: 'personal' | 'public' | 'important'; own: boolean; ready: boolean; points: ReadyPoint[]; brief?: boolean }

export interface Link { name: string; what: string; says: string }
export interface RestPlan { project: string; name: string; parts: string[]; ports: number[]; apps: { app: string; name: string; env: string }[]; addresses: string[]; depends: Link[]; uses: Link[]; backups: boolean }
export interface Rested { project: string; copy?: string; stopped: string[]; ports: number[]; notes: string[] }
export interface Template {
  id: string; version: string; title: string; summary: string; stack: { language: string; framework: string }; memoryMB: number; buildMB: number; seconds: number; runtime?: { lang: string; range: string };
  questions: { id: string; label: string; start: string }[]; dependencies: string[]; parts: Part[]; contains: string[]; files?: { path: string; content: string }[];
}
export interface Room { parent: string; memory: number; total: number; disk: number; suggested?: string }
export interface Started { project: string; port?: number; repository?: 'made' | 'without-commit'; asks?: number }
export interface Evidence { file: string; says: 'file' | 'dependency' | 'script' | 'code' | 'entry'; value?: string }
export interface Guess { language: string; framework: string; weight: number; evidence: Evidence[]; parts: Part[] }
export interface Found extends Guess { dir: string; name: string; others: Guess[]; services: string[]; manager?: string; compose?: string }
export interface Variable { name: string; set: boolean; needed: boolean; file?: string; line?: number }
export interface Look {
  path: string; name: string; owner: string; mine: boolean; writable: boolean; repo: boolean; existing?: string; within?: string; apps: Found[]; variables: Variable[];
  running: { port: number; pid: number; name: string; dir: string }[]; partial: boolean; ms: number;
}
export interface Imported { projects: string[]; job?: Job }
export interface Plan {
  project: string; name: string; parts: string[]; ports: number[]; folder: string; canFolder: boolean; why?: 'shared' | 'foreign' | 'mounts' | 'account' | 'gone' | 'unknown'; with: string[];
  bytes: number; files: number; newest?: string; partial: boolean; git?: { known: boolean; host: string; unsent: number; changed: number };
}
export interface Item { kind: 'entry' | 'programs' | 'ports' | 'folder'; name?: string; bytes?: number; error?: Fault }
export interface Gone { removed: Item[]; stayed: Item[]; undo?: string }

export interface Need { lang: string; name: string; wish: string; file?: string; files: { lang: string; file: string; text: string }[]; clash: boolean; use?: string; get?: string; newer?: string }
export interface DepSet { manager: string; file: string; lock?: string; lang: string; state: 'ok' | 'missing' | 'old'; works: boolean }
export interface DepsOut {
  manager: string; changed: number; total: number; ms: number; ran: string[]; asks: { package: string; commands: string[]; known: boolean; tools?: boolean }[];
  weaknesses: { package: string; severity: string; fix: boolean }[]; checked: boolean; loose: boolean; undo: boolean;
}
export interface Needs { needs: Need[]; sets: DepSet[]; confined: boolean; last: Record<string, DepsOut>; env?: PythonEnv }
export interface Offer { lang: string; version: string; name?: string; lts: boolean; recommended: boolean; supported: boolean; end: string; size: number; installed: boolean; noBuild: boolean; missing?: string }
export interface Installed { lang: string; version: string; path: string; system?: boolean; size?: number; end?: string; supported: boolean; endsSoon: boolean; users: { id: string; name: string; lang: string; version: string }[] }
export interface Runtimes { installed: Installed[]; languages: { id: string; name: string; source: string; offers: Offer[] }[]; checked: string; free: number; storeSize: number }

export type Env = 'development' | 'test' | 'production';
export interface Row { name: string; from?: 'nova' | 'secret' | 'file'; value?: string; secret?: string; off?: boolean; needed: boolean; asked: boolean; file?: string; line?: number; hint?: 'address'; private?: boolean }
export interface Environment { env: Env; rows: Row[]; stale: string[]; counts: Partial<Record<Env, number>> }
export interface VariableSet { before?: Partial<Record<Env, string | null>>; stored?: { id: string; env: Env; version: number; new: boolean }[]; hint?: 'address' }

/** The folder with the packages of a Python project. */
export interface PythonEnv { state: 'none' | 'ok' | 'broken' | 'foreign' | 'other'; place: 'inside' | 'central'; path: string; name: string; yours: boolean; version?: string }

export type Stage = 'fine' | 'unknown' | 'soon' | 'month' | 'over';
export interface Affected { id: string; name: string; version: string; days: number; ownDays: boolean; stage: Stage; later?: { until: string; reason: string; by: string }; mine: boolean }
export interface Use { kind: 'project' | 'service' | 'schedule' | 'process' | 'file'; id?: string; name: string }
export interface UsedLine {
  lang: string; language: string; line: string; name?: string; end: string; official: string; changed?: { day: string; reason: string; by: string; at: string }; left: number; stage: Stage;
  versions: string[]; projects: Affected[]; services: Use[]; next?: { line: string; name?: string; version?: string; end: string; changes: { line: string; changes: string[]; link?: string }[] };
}
export interface Support { checked: string; origin: 'nova' | 'official' | 'file' | 'signed'; days: number; warning?: Fault; lines: UsedLine[] }
export interface Check { command: string; none: boolean; ok: boolean; output: string; ms: number }
export interface Trial { version: string; stage: 'install' | 'check'; detail?: string; check: Check; before?: Check }

export interface Spare { kind: 'version' | 'store' | 'environment'; id: string; lang?: string; version?: string; name: string; path: string; size: number; lastUse?: string; users: Use[]; state: 'used' | 'unused' | 'perhaps'; why?: string }
export interface Trashed { id: string; kind: Spare['kind']; name: string; size: number; at: string; until: string; from: string }
export interface Usage { items: Spare[]; trash: Trashed[]; free: number }

export type Severity = 'unknown' | 'low' | 'moderate' | 'high' | 'critical';
export interface Kept { weakness: string; package: string; kind: 'aside' | 'watch'; reason: string; until?: string; by: string; at: string; title?: string }
export interface Weakness {
  id: string; names: string[] | null; title: string; severity: Severity; link: string; attacked?: string; malicious?: boolean; name: string; version: string; file: string; manager: string; dev: boolean; direct: boolean; through?: string[];
  fixed?: string; to?: string; urgency: 'now' | 'soon' | 'later'; branch: boolean; watched?: Kept;
}
export interface Report {
  project: string; checked: boolean; at?: string; tried?: string; warning?: Fault; problem?: string; reachable: string[]; level: Severity; dev: 'apart' | 'yes' | 'no'; own: boolean;
  locks: { file: string; manager: string; problem?: string; loose?: number }[]; total: number; private: number; unknown: number; attacks?: string; list: Weakness[]; devList: Weakness[]; below: number; aside: Kept[];
}

/** One value that stood in a variable; the newest comes first. */
export interface Earlier { value: string; gone?: boolean; at: string; by: string }
