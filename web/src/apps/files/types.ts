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
export interface FolderMessage { page?: PageOf; changes?: { put: Entry[]; gone: string[]; inside?: string[] }; reload?: boolean; polling?: 'limit' | 'network'; setting?: string; value?: number; deep?: { folders: number; partial?: boolean } }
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

export interface Properties extends Entry { path: string; real: string; used: number; links: number; disk?: Disk; openBy: Program[]; lists: string[] }

export interface SearchIn {
  path: string; text?: string; pattern?: boolean; matchCase?: boolean; inside?: boolean; kinds?: string[]; minSize?: number; maxSize?: number; since?: string; until?: string; owner?: string; include?: string[];
}
export interface SearchLine { line: number; col: number; text: string; from: number; to: number; before?: string; after?: string }
export interface SearchHit { path: string; kind: Kind; size: number; modifiedAt: string; inName?: boolean; lines?: SearchLine[]; count?: number; binary?: boolean; secret?: boolean }
export interface SearchEnd { files: number; found: number; skipped: { path: string; why: string }[]; counts: Record<string, number>; more?: boolean }
export interface SearchMessage { hits?: SearchHit[]; state?: { files: number; found: number }; end?: SearchEnd }

export interface ArchiveLook {
  type: string; items: { name: string; size: number; folder?: boolean; unsafe?: boolean }[]; more?: boolean; files: number; folders: number; bytes: number; packed: number; free: number; suspicious?: boolean; password?: boolean;
  encoding: string; unsure?: boolean; unsafe: string[]; unsafeCount: number; partial?: boolean; damaged?: boolean; folder: string;
}
export interface Extracted { target: string; new: string[]; files: number; bytes: number; outside: string[]; outsideCount: number; left: Left[]; leftCount: number; limited?: boolean; damaged?: boolean; stopped?: boolean; undo?: string }
export interface Compressed { path: string; files: number; bytes: number; size: number; left: number; changed: number; secrets: string[]; undo?: string }

export interface Bits { mode: string; mask: string }
export interface RightsIn { paths: string[]; inside?: boolean; owner?: string; group?: string; file?: Bits; folder?: Bits; everybody?: boolean }
export interface Access { account: string; why: string; read: boolean; change: boolean; run: boolean; blocked?: string; webServer?: boolean }
export interface Advice { purpose: 'read' | 'write'; account: string; already?: boolean; group?: string; instead?: string; file?: Bits; folder?: Bits; raised?: boolean; blocked?: string; blockedRaised?: boolean }
export interface RightsPlan { files: number; folders: number; partial?: boolean; foreign: number; everybody?: boolean; keys: string[]; access: Access[]; advice: Advice[]; myGroups: string[] }
export interface Owners { accounts: string[]; groups: string[]; myGroups: string[] }
export interface RightsDone { changed: number; same: number; left: Left[]; leftCount: number; keys: string[]; stopped?: boolean; back?: string; raised?: boolean }
export interface RightsEntry { id: string; at: string; paths: string[]; count: number; raised?: boolean }

export interface Sizing { files: number; folders: number; bytes: number; used: number; unread: number; mounts: number; done?: boolean; at?: string }
export interface Summing { done: number; total: number; sums?: Record<string, string>; modifiedAt?: string }

export interface Favourite { id: string; path: string; name: string; folder: boolean; gone?: boolean; position: number }
export interface Recent { path: string; at: string; folder?: boolean; gone?: boolean }
export interface Label { id: string; name: string; colour: string; project?: string; projectName?: string; count: number; mine?: boolean }
export interface Marks { favourites: Favourite[]; projects: { id: string; name: string; path: string }[]; recent: Recent[]; paused: boolean; labels: Label[] }
