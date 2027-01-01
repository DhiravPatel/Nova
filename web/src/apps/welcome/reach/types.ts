import type { Fault } from '@/sdk';

export type Mode = 'domain' | 'number' | 'private';
export type Who = 'anyone' | 'list' | 'private';

export interface Plan {
  mode: Mode; name: string; family?: 'v4' | 'v6' | 'both'; port: number; who: Who; allow: string[]; proxies: string[];
  email?: string; card?: string; source?: 'network' | 'own' | 'self'; keep: boolean; fixed?: boolean;
}
export interface Profile extends Plan {
  id: string; state: 'preparing' | 'ready' | 'trying' | 'active' | 'kept' | 'closed' | 'failed'; hosts: string[]; origin: string; by: string; at: string;
  until?: string; activeAt?: string; endedAt?: string; problem?: Fault; seen: boolean; fingerprint?: string; ends?: string;
}
export interface Net { name: string; up: boolean; addresses: string[]; kind: string; internet: boolean; devices: string[]; problem?: Fault; given?: string; issues: boolean }
export interface Reach {
  now: string; here?: string; you: string[]; active: Profile | null; opening: Profile | null; kept: Profile[]; history: Profile[]; left?: number;
  v4: string[]; v6: string[]; nets: Net[]; move?: { missing: number; people: { id: string; name: string; state: string }[] } | null;
  authority?: { pem: string; fingerprint: string; ends: string }; unfixed?: string;
}
export interface Finding { id: string; state: 'ok' | 'warning' | 'stops'; problem?: Fault }
export interface Findings { hosts: string[]; origin: string; passkeys: boolean; people: string[]; findings: Finding[]; shield?: string; offers: string[] }

/** What is typed to confirm, as the server asks for it. */
export const lines = (s: string) => s.split(/[\n,]/).map((x) => x.trim()).filter(Boolean);
