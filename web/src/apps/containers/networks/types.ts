import type { User } from '../images/types.ts';

/* What internal/modules/ctr/networks.go answers. */
export interface Member extends User { address?: string; aliases: string[]; ports: number[] }
export interface Net { id: string; name: string; driver: string; internal?: boolean; ranges: string[]; project?: string; common?: boolean; server?: boolean; release?: { app: string }; at?: string; members: Member[]; inProject?: string }
export interface Step { step: 'name' | 'address' | 'door' | 'answer'; good: boolean; detail?: string; why?: string; tookMs: number }
export interface Tested { steps: Step[]; common: string[]; noNames?: boolean }
