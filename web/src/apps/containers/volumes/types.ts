import type { User } from '../images/types.ts';

/* What internal/modules/ctr/volumes.go answers. */
export interface Seen { kind?: string; major?: string; empty?: boolean; files: number; sure: boolean; at: string; names: string[] }
export interface Volume {
  name: string; driver: string; kind: 'local' | 'folder' | 'network' | 'other'; place?: string; nameless?: boolean; size: number; at: string; project?: string; release?: { app: string }; database?: string; users: User[];
  label?: string; sizedAt?: string; seen?: Seen; seenAt?: string; inProject?: string; /** When it was copied last as files. */ backup?: string;
}
export interface Entry { name: string; kind: 'file' | 'folder' | 'link' | 'other'; size: number; mode: string; uid: number; gid: number; at: string; target?: string }
export interface Files { entries?: Entry[]; total?: number; undo?: string; owners?: Record<string, string>; groups?: Record<string, string>; database?: string }
