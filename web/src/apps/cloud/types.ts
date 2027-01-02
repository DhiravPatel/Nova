import type { Fault } from '@/sdk';

export interface Self {
  provider: string; id: string; kind: string; region: string; zone: string; public: string[] | null; private: string[] | null; groups: string[] | null; disks: number; role: string; roleKnown: boolean; older: string; startup: boolean; startupKnown: boolean; secrets: string[] | null;
}
export interface Machine {
  provider: string; name: string; asked: boolean; on: boolean; problem?: Fault; at?: string; self?: Self; place: string; size?: { name: string; cores: number; memory: number; burst: boolean }; cores: number; memory: number; burst: boolean; linked: boolean; canLink: boolean;
}
export interface Link { provider: string; name: string; region: string; server: string; at: string; by: string }
export interface Linked { link: Link | null; provider: string; name: string; region: string; server: string; rights: string; lines: { name: string; for: 'read' | 'change' | 'own' | 'identity' }[]; wide: boolean }
export interface LinkIn { provider: string; token?: string; key?: string; secret?: string; region?: string; server?: string }

export type Gate = 'everyone' | 'list' | 'nobody' | 'unknown';
export interface Door { proto: 'tcp' | 'udp'; port: number; program: string; kind: { id: string; class: string }; listens: boolean; outer: Gate; inner: Gate; from: string[]; clash?: 'outer' | 'inner'; wide: boolean }
export interface Group { id: string; name: string; machines: number; rules: unknown[] }
export interface Past { id: string; at: string; name: string; reason: string; group: string; door: string; before: string[]; after: string[]; until?: string; ends?: string; state: string; trouble?: string }
export interface Outer {
  linked: boolean; provider: string; name: string; problem?: Fault; at?: string; wall?: { groups: Group[]; open: boolean; layers: string[]; unseen: string[] }; innerProblem?: Fault; doors: Door[]; shared: Fault[]; past: Past[]; mine?: string;
}
export interface DoorIn { proto: string; port: number; who: 'everyone' | 'list' | 'nobody'; from: string[]; until?: string; group?: string; shared?: boolean; except?: boolean; reason?: string }
export interface Plan { group: string; name: string; shared?: Fault; before: string[]; after: string[]; lost: string[]; wider: string[]; waits: boolean }

export interface Way { id: string; network: boolean; needs: { id: string; met: 'yes' | 'no' | 'unknown' }[] | null; ready: 'yes' | 'no' | 'unknown' }
export interface Rescue {
  provider: string; name: string; server: string; id: string; region: string; place: string; public: string[]; ways: Way[]; problem?: Fault; accounts: string[]; unread?: Fault; tried?: { at: string; name: string; worked: boolean }; due: boolean;
}
