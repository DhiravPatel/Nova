export interface Where { project?: string; dir?: string }
export type Kind = 'modified' | 'added' | 'deleted' | 'moved' | 'new' | 'conflict' | 'type' | 'mode';
export interface FileChange { path: string; from?: string; kind: Kind; staged?: boolean; module?: boolean; size?: number }
export interface Address { url: string; kind: string; host: string; path: string; name: string; user?: string }
export interface Status {
  branch: string; head: string; subject?: string; upstream?: string; remote?: string; address?: Address; ahead: number; behind: number; unsent: number;
  files: FileChange[]; total: number; heaps: { folder: string; files: number }[]; modeOnly: number; doing?: string; aside?: number; asideOld?: number; open?: number; shallow: boolean; trusted: boolean; checks: string[]; version: string;
  dir: string; project?: string; name: string; onTop: boolean; fetchMinutes: number;
}
export interface Line { k: ' ' | '-' | '+'; t: string; o?: number; n?: number; bare?: boolean }
export interface Hunk { old: number; new: number; about?: string; lines: Line[] }
export interface Diff { path: string; binary?: boolean; cut?: boolean; oldMode?: string; newMode?: string; hunks: Hunk[]; odd?: boolean; version: string }
export interface Commit { id: string; short: string; parents: string[]; author: string; email?: string; at: string; subject: string; body?: string; names: string[] }
export interface History { commits: Commit[]; more: boolean; short?: boolean; released?: Record<string, string> }
export interface Finding { path: string; line: number; kind: string; mark: string; sure: boolean }
export interface Recorded { commit: string; short: string; subject: string; branch: string; files: number; before?: string; warnings: Finding[] }
export interface News { branch: string; remote: string; target: string; address?: Address; there: boolean; ahead: number; behind: number; mine: Commit[]; theirs: Commit[]; shallow: boolean; checked: boolean; upstream: boolean }
export interface Point { id: string; at: string; why: string; name?: string; commit?: string; branch: string; head: string; paths: string[] }
export interface Author { name: string; email: string; set?: boolean }
/** What of a file goes into the commit: all of it, or single lines by their numbers. */
export interface Lines { old: number[]; new: number[]; version: string }
export interface Pick { path: string; from?: string; part?: boolean; old?: number[]; new?: number[]; version?: string }
export interface Cloned { path: string; address: Address; branch: string; empty: boolean; modules: string[]; left: string[]; large: { path: string; size: number }[]; largeCount: number; largeBytes: number }

export interface Branch { name: string; commit: string; at: string; author: string; subject: string; current?: boolean; main?: boolean; there?: boolean; upstream?: string; ahead: number; behind: number; counted: boolean; merged?: boolean; copy?: string }
export interface Branches { branches: Branch[]; total: number; all: number; main: string; current: string; merged: string[] }
export interface Compared { with: string; base: string; commit: string; ahead: number; behind: number; mine: Commit[]; theirs: Commit[]; files: FileChange[] }
export type How = 'merge' | 'on-top' | 'squash';
export interface CombineLook { branch: string; into: string; commits: Commit[]; count: number; mine: number; conflicts: string[]; known: boolean; unsaved: number; sent: boolean }
export interface Combined { before: string; commit: string; branch: string; count: number; point?: string; open: number; solved: number; stayed?: boolean; locks: string[]; check?: string }
export interface Part { n: number; same?: string; mine?: string; base?: string; theirs?: string }
export interface Side { name: string; commit?: string; short?: string; author?: string; at?: string; subject?: string }
export interface Conflict { path: string; kind: 'text' | 'whole' | 'mine-gone' | 'theirs-gone'; lock?: boolean; version: string; sections: Part[]; total: number; mine: Side; theirs: Side; left: number }
export interface Aside { id: string; at: string; name: string; branch: string; gone?: boolean; old?: boolean; files: string[]; total: number }
export type What = 'last' | 'commit' | 'file' | 'since';
export interface UndoLook { way: 'take-back' | 'reverse' | 'file' | 'state'; commit?: Commit; count: number; sent: boolean; files: FileChange[]; message?: string; conflicts: string[]; known: boolean; from?: string; to?: string }
export interface Former extends Commit { what: string; when: string; lost: boolean }
export interface Origins { blocks: { line: number; count: number; commit: string; was: number; path: string }[]; commits: Record<string, Commit>; lines: string[]; skipped: number; short: boolean; cut: boolean }
export interface Then { path: string; text: string; size: number; binary: boolean; cut: boolean }
export interface IgnoreEntry { entry: string; stack?: string; has?: boolean; matches: number; some: string[]; recorded: number; in: string[]; important: string[] }
export interface IgnoreLook { stacks: string[]; entries: IgnoreEntry[]; list: string; personal: string; lists: string[] }
export interface Why { ignored: boolean; list?: string; line?: number; entry?: string; mine?: boolean; recorded: boolean }
export interface Mark { mark: string; path: string; kind: string; reason: string; person: string; at: string }
export interface Found extends Finding { commit?: string; at?: string; sent?: boolean; now?: boolean }
export interface Finds { at: string; findings: Found[]; commits: number; full: boolean; whole: boolean; harmless: Mark[]; strict: string }
export type AccessKind = 'deploy-key' | 'personal-key' | 'token' | 'app';
export interface Host {
  id: string; host: string; kind: AccessKind; state: 'pending' | 'ready' | 'removed'; service: string; write: boolean; name: string; mine: boolean; project?: string; projectName?: string; repository: string;
  public?: string; fingerprint?: string; ownCA: boolean; ends?: string; createdAt: string; testedAt?: string; removedAt?: string; branches: number; page?: string; code?: string; everySeconds?: number;
}
