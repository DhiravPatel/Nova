export type Kind = 'file' | 'folder' | 'link' | 'fifo' | 'socket' | 'device';

export interface Entry {
  name: string;
  kind: Kind;
  size: number;
  modifiedAt: string;
  mode: string;
  owner: string;
  group: string;
  locked?: boolean;
  readOnly?: boolean;
  protected?: boolean;
  target?: string;
  targetKind?: Kind;
  mount?: boolean;
  version: string;
}
export type SortBy = 'name' | 'size' | 'date' | 'kind';
export interface Sorting { sort: SortBy; descending: boolean; mixed: boolean }
export interface Prefs extends Sorting { view: 'list' | 'grid' | 'columns' }
export interface Cursor { folder?: boolean; value?: number; name: string }
export interface Disk { free: number; total: number; type: string; network?: boolean; readOnly?: boolean; nearlyFull?: boolean; percent: number }
export interface PageOf {
  path: string; entries: Entry[]; next?: Cursor; total: number; hiddenCount: number; owner: string; group: string; mode: string; writable: boolean; disk?: Disk; partial?: boolean; slow?: boolean;
}
export interface FolderMessage { page?: PageOf; changes?: { put: Entry[]; gone: string[] }; reload?: boolean; polling?: 'limit' | 'system' }
export interface Place { path: string; kind: 'home' | 'root' | 'disk' | 'project'; disk?: Disk }
export interface Program { pid: number; name: string; path: string }
export interface Sized { path: string; size: number }
export interface Measured {
  files: number; folders: number; bytes: number; used: number; largest: Sized[]; mounts: string[]; secrets: string[]; heavy: Sized[]; unreadable: string[]; openBy: Program[]; protected: string[]; partial?: boolean; network?: boolean;
}
export interface Preview extends Entry {
  is: 'text' | 'image' | 'archive' | 'empty' | 'secret' | 'binary' | 'folder' | 'special';
  type: string; text?: string; encoding?: string; certain?: boolean; offset?: number; end?: number; more?: boolean;
  items?: { name: string; size: number; folder?: boolean; unsafe?: boolean }[]; openedBy?: Program[];
}
export interface Planned { from: string; to: string; problem?: 'same' | 'duplicate' | 'taken' | 'invalid'; suggestion?: string; inUse?: string }
export interface Conflict { name: string; kind: Kind; exists: Kind; size: number; existsSize: number; existsModifiedAt: string }
export interface Plan { conflicts: Conflict[]; instant: boolean; files: number; bytes: number; free: number; partial?: boolean; network?: boolean }
export interface Left { path: string; code: string; reason: string }
export interface Transferred { items: number; files: number; bytes: number; skipped: string[]; left: Left[]; leftCount: number; new: string[]; undo?: string; stopped?: boolean }
export interface Deleted { files: number; freed: number; gone: string[]; left: Left[]; leftCount: number; mounts: string[]; stopped?: boolean }
export interface TrashEntry { id: string; root: string; path: string; kind: Kind; size: number; owner: string; group: string; mode: string; deletedAt: string }
export interface TrashList { entries: TrashEntry[]; roots: { root: string; bytes: number; disk?: Disk }[]; partial?: boolean; keepDays: number; percent: number }
export interface Trashed { entries: TrashEntry[]; left: Left[]; openBy: Program[]; undo?: string }
export type Policy = 'skip' | 'keepBoth' | 'replace' | 'merge';
