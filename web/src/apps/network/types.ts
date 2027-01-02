import type { Fault } from '@/sdk';

export interface Address { address: string; bits?: number; card?: string; family: 4 | 6; use: string; changes?: 'yes' | 'maybe'; nova: boolean; inner?: string }
export interface Card {
  name: string; kind: string; up: boolean; internet: boolean; devices: string[]; speedMb: number; mtu: number; hardware: string; received: number; sent: number; errors: number;
  gateway4?: string; gateway6?: string; addresses: { address: string; bits: number; given: boolean; passing: boolean }[];
}
export interface Way { state: 'works' | 'no-way' | 'silent'; ms: number; from?: string }
export interface Path { at: string; v4: Way; v6: Way; inward6: string; v4Seen: string[]; v6Seen: string[]; behind: boolean; asked: boolean; problem?: Fault }
export interface Hint { id: string; tone: 'info' | 'warning'; data: Record<string, string> }
export interface Overview { host: string; addresses: Address[]; cards: Card[]; folded: number; servers: string[]; search: string[]; provider?: string; path?: Path; hints: Hint[] }

export interface Link { step: string; state: 'good' | 'note' | 'bad'; why?: string; tookMs: number; status?: number; leads?: string; speaks?: string }
export interface Tried { address: string; from?: string; card?: string; echoMs: number; door: string; tookMs: number }
export interface View {
  host: string; port: number; links: Link[]; servers: { server: string; addresses: string[]; why?: string }[]; addresses: Tried[];
  certificate?: { names: string[]; issuer: string; end: string; days: number }; tookMs: number; works: boolean; step: string; why: string;
}
export interface Tested { from: string; name?: string; server: View; container?: View; compare?: string; networks: string[]; names: string[]; notice?: Fault; again: boolean; left: number }
export interface Long { host: string; port: number; tries: number; failed: number; fastMs: number; middleMs: number; slowMs: number; missed: { at: string; step: string; why: string }[] }
export interface Places { containers: { id: string; name: string; project?: string }[] }
export interface TestIn { target: string; port?: number; from: string; container?: string; project?: string }

export interface Row {
  direction: 'in' | 'out'; door: number; other: string; inner: boolean; account: string; id?: number; start?: number; program: string; unit: { id: string; kind: string; name: string };
  count: number; open: number; opening: number; closing: number; left: number; received: number; sent: number; sinceMs: number; exact: boolean; idleMs: number;
  title: string; project?: string; name?: string; owner?: string; world: boolean;
}
export interface Single extends Row { local: string; port: number; state: string }
export interface Group {
  key: string; title: string; kind?: string; door?: number; count: number; incoming: number; outgoing: number; closing: number; left: number; others: number;
  received: number; sent: number; sinceMs: number; forgets: boolean; rows: Row[]; more: number;
}
export interface Talks { seq: number; total: number; inner: number; closing: number; left: number; groups: Group[]; more: number; shields: string[]; singles: Single[]; found: number; notice?: Fault }
