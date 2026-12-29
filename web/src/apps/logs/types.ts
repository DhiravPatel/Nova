import type { Fault } from '@/sdk';

export interface Source { kind: 'service' | 'kernel' | 'file'; name?: string; service?: string; path?: string; size?: number }
export interface Sources { sources: Source[]; missing?: Fault }
export interface Pattern { id: string; name: string; expr: string; at: string; by: string }
export interface Hiding { patterns: Pattern[]; finds: { source: string; kind: string; firstAt: string; lastAt: string }[] }
export interface Trial { lines: number; hidden: number; share: number; own: boolean; examples: string[]; allowed: boolean }
