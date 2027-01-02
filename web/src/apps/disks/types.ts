export interface Disk {
  id: string; device: string; label?: string; mount: string; also?: string[]; type: string; kind: 'ssd' | 'hdd' | 'virtual' | 'removable' | 'network' | 'memory' | 'unknown';
  model?: string; system: boolean; readOnly: boolean; total: number; used: number; free: number; reserved: number; files: number; filesFree: number; silent?: boolean;
  health: { state: 'good' | 'errors' | 'readOnly' | 'unknown'; errors: number };
  percent: number; forecast: { days: number; perDay: number; fullAt?: string; inDays?: number };
  noMoreFiles?: boolean; emergency?: boolean; warn?: boolean; held: { program: string; pid: number; size: number }[];
}
export interface Reserve { possible: boolean; size: number; want: number }
export interface Disks { disks: Disk[]; unmounted: { device: string; size: number; kind: Disk['kind']; model?: string }[]; reserve: Reserve; warnAt: number; warnDays: number }
export interface Area { name: string; kind: 'folder' | 'file' | 'rest'; size: number; files: number; newestAt: string; label?: string; growth?: number; inside?: Area[] }
export interface SizeMap {
  state: 'none' | 'running' | 'done'; job?: string; at?: string; since?: string;
  path?: string; tree?: Area; files?: number; folders?: number; unread?: number; unreadPaths?: string[]; otherDisks?: string[]; used?: number; crowded?: { path: string; files: number }[]; done?: boolean; now?: string;
}
export interface Gain { id: string; kind: 'trash' | 'cache' | 'oldLogs' | 'bigLog'; path: string; size: number; files: number; keeps?: number }
export interface Writer { pid: number; start: number; name: string; perSecond: number; held: boolean }
export interface Rescue { disk: Disk; open: boolean; reserve: Reserve; reserveHere: boolean; gains: Gain[]; writers: Writer[] }

/* internal/worker/sto/stoapi/blocks.go and internal/modules/sto/devices.go */
export interface Grow { more: number; steps: string[]; way?: string; wayKind?: string; why?: string }
export interface Block {
  name: string; title?: string; kind: 'disk' | 'part' | 'volume' | 'other'; parent?: string; size: number; media: Disk['kind']; model?: string; serial?: string;
  content: string; label?: string; mounts: string[]; system?: boolean; readOnly?: boolean; remote?: boolean; ours?: boolean; mark: string; grow?: Grow;
}
export interface SwapState { possible: boolean; why?: string; own: number; total: number; used: number; others: number; memory: number; available: number; eager: number; rare: boolean; free: number; media: Disk['kind']; most: number }
export type Use = 'projects' | 'databases' | 'containers' | 'copies';
export interface Devices { blocks: Block[]; kinds: string[]; swap: SwapState; places: Record<'' | Use, string>; advice: number; week: { hours: number; busy: number; most: number; constant?: boolean } }
export interface Mounted { device: string; size: number; kind: string; place: string; corrected?: boolean }
export interface Grown { device: string; before: number; after: number; place: string }
export type SwapDone = SwapState & { before: { size: number; rare: boolean } };
export type Level = 'harmless' | 'sensible' | 'thorough';
export interface Spare { id: string; kind: Gain['kind'] | 'forgotten' | 'newLarge' | 'projectLogs' | 'packages'; path: string; size: number; files: number; keeps?: number; level: Level; stays?: 'new' | 'project' | 'packages'; owner?: string; changedAt?: string; readAt?: string }
export interface Tidy { disk: Disk; items: Spare[]; partly?: boolean; possible: number; need: number; weekly: boolean }
export interface Tidied { freed: number; gained: number; free: number; files: number; left: number }
