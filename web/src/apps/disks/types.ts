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
