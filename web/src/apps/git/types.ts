export interface Where { project?: string; dir?: string }
export type Kind = 'modified' | 'added' | 'deleted' | 'moved' | 'new' | 'conflict' | 'type' | 'mode';
export interface FileChange { path: string; from?: string; kind: Kind; staged?: boolean; module?: boolean; size?: number }
export interface Address { url: string; kind: string; host: string; path: string; name: string; user?: string }
export interface Status {
  branch: string; head: string; subject?: string; upstream?: string; remote?: string; address?: Address; ahead: number; behind: number; unsent: number;
  files: FileChange[]; total: number; heaps: { folder: string; files: number }[]; modeOnly: number; doing?: string; shallow: boolean; trusted: boolean; checks: string[]; version: string;
  dir: string; project?: string; name: string; onTop: boolean; fetchMinutes: number;
}
export interface Line { k: ' ' | '-' | '+'; t: string; o?: number; n?: number; bare?: boolean }
export interface Hunk { old: number; new: number; about?: string; lines: Line[] }
export interface Diff { path: string; binary?: boolean; cut?: boolean; oldMode?: string; newMode?: string; hunks: Hunk[]; odd?: boolean; version: string }
export interface Commit { id: string; short: string; parents: string[]; author: string; email?: string; at: string; subject: string; body?: string; names: string[] }
export interface History { commits: Commit[]; more: boolean }
export interface Finding { path: string; line: number; kind: string; mark: string; sure: boolean }
export interface Recorded { commit: string; short: string; subject: string; branch: string; files: number; before?: string; warnings: Finding[] }
export interface News { branch: string; remote: string; target: string; address?: Address; there: boolean; ahead: number; behind: number; mine: Commit[]; theirs: Commit[]; shallow: boolean; checked: boolean; upstream: boolean }
export interface Point { id: string; at: string; why: string; branch: string; head: string; paths: string[] }
export interface Author { name: string; email: string; set?: boolean }
/** What of a file goes into the commit: all of it, or single lines by their numbers. */
export interface Lines { old: number[]; new: number[]; version: string }
export interface Pick { path: string; from?: string; part?: boolean; old?: number[]; new?: number[]; version?: string }
export interface Cloned { path: string; address: Address; branch: string; empty: boolean; modules: string[]; left: string[]; large: { path: string; size: number }[]; largeCount: number; largeBytes: number }
