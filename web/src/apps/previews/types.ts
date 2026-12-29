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
