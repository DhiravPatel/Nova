import type { Fault } from '@/sdk';

export type Reach = 'inside' | 'private' | 'public';
export interface Port {
  port: number;
  addresses: string[];
  own: boolean;
  account?: string;
  hidden: boolean;
  id?: number;
  start?: number;
  started?: string;
  program?: string;
  line?: string;
  certain: boolean;
  maybe?: string[];
  unit: { id: string; kind: string; name: string };
  kind: { id: string; class: string };
  forwards?: number;
  reach: Reach;
  /** A container's port goes past the firewall. */
  around: boolean;
  new: boolean;
  project?: { id: string; name: string };
  closed?: 'nova' | 'engine' | 'database' | 'outer' | 'foreign';
}
export interface Ports { seq: number; ports: Port[]; others: number; gate: number }
export interface Open {
  id: string;
  address: string;
  origin: string;
  port: number;
  path: string;
  where: 'window' | 'tab';
  name: 'local' | 'outside';
  kind: string;
  silent: boolean;
  at: string;
}
export interface Result { way: string; crossed: boolean; detail?: string }
export interface Border { at: string; by: string; agent: string; desktop: string; origin: string; passed: boolean; results: Result[] }
export interface Separation {
  kind: 'local-ports';
  ports: number[];
  on: boolean;
  off?: { reason: 'person' | 'border'; at: string; by: string; ways?: string[] };
  proven: boolean;
  last?: Border;
}
export interface Holder {
  port: number;
  state: 'free' | 'waiting' | 'held';
  holder?: Port;
  can?: 'stop' | 'system' | 'foreign' | 'nova' | 'unknown';
  owner?: string;
  supervisor?: string;
  earlier: boolean;
  suggest: number;
  setter: boolean;
  notice?: { message: string; next: string };
}
export interface Released { state: string; port: 'free' | 'waiting' | 'held'; again: boolean; supervisor?: string }
export interface Exposed extends Port { state: 'open' | 'unsure'; delicate: boolean; since: string; expected?: { reason: string; by: string; at: string } }
export interface PreviewName { name: string; state?: string; problem?: Fault; ready: boolean; by?: string; at?: string }
export interface ShareLook { name: PreviewName; peek: { page: boolean; signIn: boolean; debug: boolean; database?: string }; silent: boolean; longest: number; usual: number; left: number; visitors: number }
export interface Shared {
  id: string;
  port: number;
  kind: string;
  project?: { id: string; name: string };
  audience: 'members' | 'link';
  may: 'use' | 'look';
  password: boolean;
  by: string;
  mine: boolean;
  at: string;
  until: string;
  visits: number;
  most: number;
  turned: number;
  now: string[];
  guests: number;
  silent: boolean;
  ended?: string;
  why?: 'hand' | 'time' | 'program' | 'other' | 'right';
}
/** The link comes once and is never shown again. */
export interface SharedOut { share: Shared; link?: string }
export interface SharedWith { id: string; port: number; kind: string; by: string; may: 'use' | 'look'; until: string }
export interface World { ports: Exposed[]; warn: string; at: string; judged: boolean; closes?: { on: boolean; by?: string; at?: string }; notice?: { message: string; next?: string } }
