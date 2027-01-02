import type { Fault } from '@/sdk';
import type { Ref } from '../types.ts';

/* What internal/modules/ctr/images.go, updates.go and registries.go answer. */
export interface User extends Ref { running: boolean; project?: string; folder?: string }
export interface Release { app: string; env: string; release: string }
export interface Image { id: string; names: string[]; digests: string[]; size: number; shared: number; createdAt: string; users: User[]; release?: Release; labels?: Record<string, string> }
export interface Images { images: Image[]; total: number; store: number; storeFree: number; free: number; whole: boolean }
export interface Looked { name: string; digest: string; platforms: string[]; server: string; fits: boolean; have?: string; haveDigest?: string; same?: boolean; official: boolean; alike?: string }
export interface Pulled { id: string; name: string; digest: string; size: number; before?: string; beforeDigest?: string; same?: boolean }
export interface Layers { layers: { command: string; size: number; at?: string }[]; arch: string; user: string }
export interface Registry { id: string; address: string; user: string; project?: string; at: string; by: string }
/** A password that "docker login" left readable in a file of the person's own account. */
export interface SignIn { file: string; entry: string; address: string; user: string }
export interface Follow { follow: 'fixes' | 'small' | 'exact'; how: 'tell' | 'window'; from: number; to: number }
export interface Newer {
  engine: string; name: string; container: string; image: string; have: string; target?: string; digest?: string; kind?: 'same' | 'fixes' | 'small'; large?: string; skipped?: boolean; stack?: string; checked: boolean; follow: Follow; fault?: string; at: string; notes?: string;
}
export interface Updated { name: string; before: string; after: string; result: 'updated' | 'reversed' | 'failed'; copies: Record<string, string>; fault?: Fault }
export interface Update { id: string; engine: string; name: string; container?: string; before: string; after: string; result: Updated['result']; error?: string; copies: Record<string, string>; at: string; by: string; back: boolean }
export interface BuildLook { repository: boolean; branch?: string; commit?: string; unsent?: boolean; files: { dir: string; file: string }[]; secrets: string[] }
export interface BuildStep { id: string; title: string; ms: number; code: number; why?: string; lines: { step: string; at: string; bad?: boolean; text: string }[]; cut?: boolean }
export interface Built { id?: string; name: string; size?: number; peakMB?: number; commit: string; steps: BuildStep[] }
