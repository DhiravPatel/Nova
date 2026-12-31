import type { Fault, Job } from '@/sdk';

export type Kind = 'postgresql' | 'mysql' | 'mariadb' | 'sqlite' | 'redis' | 'valkey' | 'mongodb';
export type Label = 'production' | 'test' | 'own';
export type Level = 'read' | 'check' | 'free';
/** A value as the database writes it. */
export type Cell = null | string | { text: string; binary?: boolean; size?: number };
export type Class = 'number' | 'text' | 'bool' | 'time' | 'date' | 'json' | 'binary' | 'other';
export type Values = Record<string, Cell>;
export interface Name { schema: string; name: string }

export interface Tunnel { host: string; port: number; user: string; hostKey?: string }
export interface Connection {
  id: string; name: string; kind: Kind; version: string; number: number; via: 'network' | 'file'; host: string; port: number; database: string; user: string; tls: string; tunnel?: Tunnel | null;
  project: string; projectName: string; label: Label; level: Level; ask: number; refuseDrop: boolean; refuseAll: boolean; account: 'read' | 'normal' | 'admin' | 'unknown';
  state: 'works' | 'failing' | 'unknown'; failure?: Fault | null; checkedAt?: string; bytes: number; load?: { connections: number; max: number } | null; lastBackup?: string; found?: string; installed?: string; by: string; file?: string;
  support: Support; supportUntil?: string; stage: boolean;
  /** Runs on this server, so that plans can copy it. */
  copied: boolean; restored?: string;
  /** The one on this server that it leads to, as backup plans name it. */
  place?: string;
}
export type Support = 'supported' | 'ending' | 'ended' | 'unknown';
export interface Access { project: string; projectName: string; env: string; name: string; user: string; database: string; host: string; port: number }
export interface Found {
  id: string; kind: Kind; version: string; where: 'container' | 'service' | 'file'; name: string; /** Where NOVA reaches it. */ host: string; port: number; addresses: string[]; open: boolean; running: boolean; /** Of a database that NOVA has set up. */ installed?: string; project: string; projectName: string; bytes: number; path?: string; engine?: string;
  container?: string; backupCopy?: boolean; connection?: string; support: Support; supportUntil?: string; access: Access[];
}
export interface Project { id: string; name: string }
/** Content of a removed database that still takes space. */
export interface Left { installed: string; name: string; kind: Kind; at: string }
export interface Overview { connections: Connection[]; found: Found[]; partial: string[]; left: Left[]; engine?: string; projects: Project[]; limits: { connections: number; ask: number; rows: number; timeoutMs: number; hide: string; exportRows: number } }

export interface Step { name: 'via' | 'name' | 'port' | 'encryption' | 'account' | 'database'; state: 'ok' | 'failed' | 'skipped'; tookMs: number; detail?: string }
export interface Tested {
  steps: Step[]; hello?: { kind: Kind; version: string }; failure?: Fault; hostKey?: string; certificate?: string; fingerprint?: string; account?: Connection['account']; advice: string[];
}
export interface Taken { kind: Kind; host: string; port: number; database: string; user: string; tls: string; hasPassword: boolean; options: string[] }
export interface ConnectIn {
  connection?: string; name: string; kind: Kind; host: string; port: number; database: string; user: string; password?: string; line?: string; from?: { project: string; env: string; name: string };
  tls: string; ca?: string; tunnel?: { host: string; port: number; user: string; password?: string; key?: string; hostKey: string }; project?: string; label: Label; anyway?: boolean;
}

export type ObjectKind = 'table' | 'partitioned' | 'view' | 'materialized' | 'foreign' | 'sequence' | 'function' | 'trigger' | 'type';
export interface Thing extends Name { kind: ObjectKind; rows: number; bytes: number; indexBytes: number; comment?: string; changedAt?: string; system?: boolean; signature?: string }
export interface Structure { objects: Thing[]; schemas: string[]; total: number; more: boolean; hidden: number; readAt: string; changed?: boolean; next?: string }
export interface Column { name: string; type: string; class: Class; nullable: boolean; default?: string; hasDefault: boolean; computed?: boolean; counting?: boolean; key?: number; length?: number; options?: string[]; comment?: string }
export interface Index { name: string; columns: string[]; unique: boolean; primary: boolean; kind: string; where?: string; bytes: number; uses: number; invalid?: boolean }
export interface Relation { name: string; table: Name; columns: string[]; target: Name; targetColumns: string[]; onDelete: string; onUpdate: string; slow: boolean }
export interface Table extends Thing {
  columns: Column[]; indexes: Index[]; from: Relation[]; to: Relation[]; checks: { name: string; text: string }[]; triggers: { name: string; text: string }[]; unique: string[]; text?: string; users: Name[]; mark: string;
  canInsert: boolean; canUpdate: boolean; canDelete: boolean; personal: string[];
}
export type Op = 'is' | 'is-not' | 'less' | 'at-most' | 'more' | 'at-least' | 'contains' | 'begins' | 'ends' | 'empty' | 'not-empty' | 'one-of';
export interface Filter { column: string; op: Op; value: Cell; values?: Cell[] }
export interface Sort { column: string; down: boolean }
export interface Rows { columns: { name: string; type: string; class: Class }[]; rows: Cell[][]; next?: Cell[]; prev?: Cell[]; covered: string[]; estimate: number; noIndex?: boolean; mark: string; tookMs: number }

export interface Change { kind: 'insert' | 'update' | 'delete'; key?: Values; old?: Values; new?: Values }
export interface Look { statements: { shown: string }[]; problems: Problem[]; copy: boolean; production: boolean }
/** Which of the changes, from 0. */
export interface Problem { row: number; column: string; code: string; message: string }
export interface Conflict { change: number; now: Values | null }
export interface Copy { id: string; schema: string; name: string; at: string; by: string; rows: number; until: string; why: string; undone?: boolean }

export interface Open { affected: number; expected: number; differs: boolean; until: string; verb: string; targets: (string | Name)[]; blocks: number; /** The old rows are kept for a week. */ copied?: boolean }
export interface HistoryEntry { id: number; at: string; connection: string; text: string; verb: string; rows: number; tookMs: number; state: 'done' | 'back' | 'failed' | 'unsure'; failure?: string }
export interface Input { name: string; title?: string; kind?: InputKind; options?: string[]; example?: string; from?: { schema: string; table: string; column: string; show: string } }
export type InputKind = 'text' | 'number' | 'date' | 'choice' | 'row';
export interface Judged { line: number; verb: string; reads: boolean; targets: (string | Name)[]; noCondition: boolean; reversible: boolean }
export interface Saved {
  id: string; name: string; description: string; connection: string; project: string; text?: string; inputs: Input[]; visible: 'me' | 'project' | 'everyone'; runsAs: 'viewer' | 'author'; show: 'table' | 'number' | 'chart';
  chart?: { kind: 'line' | 'bar'; x: string; y: string[] } | null; keepMin: number; by: string; mine: boolean; broken?: string; version: number; changedAt: string;
}

export interface Edit { do: string; name?: string; to?: string; column?: Partial<Column>; columns?: Partial<Column>[]; on?: string[]; unique?: boolean; kind?: string; target?: Partial<Relation>; text?: string; fill?: Cell }
export interface EditStep { shown: string; outside: boolean; blocks: 'nothing' | 'writing' | 'everything'; rewrites: boolean; reads: boolean; bytes: number; removes: boolean; undo?: string }
export interface EditLook { steps: EditStep[]; misfits: { edit: number; rows: number; message: string }[]; seconds: number; blocks: EditStep['blocks']; blockedSec: number; users: Name[]; final: boolean; removes: boolean; files?: { tool: string; folder: string; writes: boolean } | null }

export interface Account {
  name: string; host?: string; kind: 'admin' | 'own' | 'app' | 'read' | 'none' | 'group' | 'other'; canLogin: boolean; password: 'set' | 'none' | 'outside' | 'unknown'; owns: number; databases: string[]; members: string[]; until?: string; sessions: number;
  limit: number; system: boolean; me: boolean; weak: string[]; rights: string[];
}
export interface Grant { kind: 'app' | 'read' | 'own'; database: string; schemas?: string[]; tables?: Name[]; future: boolean }
export interface Home { open: boolean; address: string; port: number; ssh: { host: string; port: number; account: string }; account?: string; until?: string; clients: string[]; tunnel: string; /** NOVA may make accounts with this connection. */ can: boolean }

export interface Format { kind: 'csv' | 'xlsx' | 'json' | 'sql' | 'copy'; separator?: string; quote?: string; charset?: string; header?: boolean; sheet?: string; dates?: 'dmy' | 'mdy' | 'ymd'; decimal?: string }
export interface FileColumn { name: string; type: string; class: Class; examples: string[]; empty?: boolean; ambiguous?: Unsure }
/** A value that can be read in several ways, with what comes out of each. */
export interface Unsure { what: 'dates' | 'decimal'; example: string; readings: { as: string; value: string }[] }
/** What a file of statements holds. */
export interface StatementsLook { count: number; exact: boolean; verbs: Record<string, number>; first: string[]; /** The database makes some of them final at once. */ final: boolean; refused: { line: number; reason: string }[] }
export interface ImportLook { statements?: StatementsLook; format: Format; columns: FileColumn[]; rows: Cell[][]; lines?: number; exact: boolean; bad: { line: number; reason: string }[]; sheets: string[]; /** Rows that can be taken back in a table that exists. */ backRows: number }
export interface Imported { rows: number; skipped: number; rejected: number; statements?: number; file?: string; copy?: string; /** Names in the file that no column was chosen for. */ unread: string[] }
export interface ExportLook { rows: number; exact: boolean; bytes: number; personal: string[]; limit: number; tooMany: boolean; approval: boolean }
export interface Exported { rows: number; bytes: number; path?: string; personal: boolean; lost: number }

export interface Vital { connections: number; connectionsMax: number; active: number; waiting: number; openIdle: number; oldestOpenSec: number; longestSec: number; hit: number; bytes: number; dead: number; deadTable?: Name; counters: { what: string; name: string; used: number }[]; followers: { name: string; state: string; delaySec: number; bytes: number }[]; follows: boolean; delaySec: number; startedAt?: string; slowKnown: boolean }
export interface Say { sign: string; level: 'watch' | 'bad'; value: number; usual?: number; limit?: number; table?: Name; name?: string }
export interface Health {
  state: 'healthy' | 'watch' | 'bad' | 'unknown'; says: Say[]; now: Vital; series: { at: string; connections: number; hit: number; bytes: number; perSecond: number; waiting: number; dead: number }[];
  slow: { text: string; calls: number; totalMs: number; meanMs: number; rows: number }[]; slowKnown: boolean; small: boolean; growsPerDay: number;
}
export interface Active {
  id: number; user: string; database: string; program?: string; address?: string; port?: number; state: 'running' | 'open' | 'idle' | 'undoing' | 'other'; text?: string; sinceMs: number; openMs: number; blockedBy: number[]; waitsFor?: string; backup?: boolean; system?: boolean;
  project?: string; projectName?: string; programName?: string; nova?: boolean; mine?: boolean;
}
export interface Activity { list: Active[]; chains: { head: number; waiting: number[] }[] }

export interface Offer { engine?: string; kinds: { kind: Kind; name: string; versions: { version: string; until: string; ending?: boolean }[]; needsMB: number }[]; freeMB: number; totalMB: number; freeBytes: number; slowDisk?: number | null; service: Kind[]; extensions: string[] }
/** Without a connection for kinds that NOVA does not open. */
export interface Installed { installed: string; connection?: string; variable?: string; notes: string[] }
export interface BackupCopy { copy: string; name: string; at: string; version: string; bytes: number; tested?: string }
/** A second database that came out of a backup: beside the present one, or, after an exchange, the replaced one. */
export interface Restored { id: string; state: 'beside' | 'exchanged'; original: string; other: string; connection?: string; moment: string; structure?: boolean; at: string; by: string; until?: string; bytes: number; notes: string[] }
export interface RestoreCopies { name: string; kind: Kind; version: string; ways: ('beside' | 'exchange' | 'tables' | 'structure' | 'file')[]; copies: BackupCopy[]; restored: Restored[]; free: number }
/** `then` is always the second database, `now` the one that programs use. */
export interface TableCompared { schema: string; name: string; state: 'both' | 'only-then' | 'only-now'; then: number; now: number; exact: boolean }
export interface Compared { tables: TableCompared[]; onlyThen: string[]; onlyNow: string[] }
export interface RowsCompared { columns: { name: string; type: string; class: Class }[]; key: string[]; rows: Values[]; changed: { key: Values; old: Values; now: Values }[]; covered: string[]; looked: number; next: Cell[]; differs: boolean }
export interface BringDone { schema: string; table: string; made: boolean; rows: number; changed: number; copies: string[] }
export interface FileLook { path: string; bytes: number; modifiedAt: string; owner: string; writable: boolean; missing: boolean; network: boolean; used: boolean }
export interface FileChecked { ok: boolean; problems: string[] }
/** A rescue also tells what was read; lost is -1 when rows are missing and nobody knows how many. */
export interface FileMade { path: string; size: number; tables?: { name: string; rows: number; lost: number }[]; left?: string[] }
export type { Fault, Job };
