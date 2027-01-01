import type { Fault } from '@/sdk';

export type Verdict = 'allowed' | 'hint' | 'asks' | 'refused';
export interface Finding { rule: string; setting: string; value: string; detail?: string; others: Verdict; admins: Verdict; critical?: boolean }
export interface Port { address?: string; port?: number; inside: number; protocol: string }
export interface Ref { engine: string; id: string; name: string }
export type State = 'created' | 'starting' | 'healthy' | 'running' | 'unhealthy' | 'paused' | 'stopped' | 'crashed' | 'looping' | 'removed';
export interface Row extends Ref {
  image: string; project?: string; service?: string; folder?: string; tool?: string; dependsOn?: string[];
  status: string; health?: string; exitCode: number; error?: string; restarts: number; restart?: string; createdAt: string; startedAt?: string; finishedAt?: string;
  ports: Port[]; logDriver: string; logLimited: boolean; memoryLimit?: number; stopTimeoutSec: number; findings: Finding[]; mark: string;
  state: State; reason?: string; crashes?: number; allowed?: boolean;
  /** It belongs to a release. application is its name, if the person may see it. */
  application?: string; release?: { app: string; env: string; release: string };
}
export interface Need { cpu: number; memory: number }
export interface EngineState { kind: string; name: string; use: string; loaded: boolean; fault?: Fault; answeredAt?: string }
export interface Live { first?: boolean; engines?: EngineState[]; rows: Row[]; gone?: string[]; use?: Record<string, Need> }
export interface Engine {
  kind: string; name: string; state: string; version?: string; api?: string; rootless?: boolean; logDriver?: string; storage?: string; weak: string[]; missing: string[]; detail?: string; use?: string; lastError?: string;
}
export interface Engines { engines: Engine[]; accounts: string[]; risky: number }
export interface Details extends Row {
  imageId: string; command: string[]; user: string; workFolder?: string; hostname?: string; variables: { name: string; value: string; secret?: boolean }[];
  mounts: { kind: string; name?: string; source?: string; target: string; readOnly?: boolean }[]; networks: { name: string; address?: string; address6?: string; aliases?: string[] }[];
  labels: Record<string, string>; cpus?: number; pids?: number; stopSignal?: string; check?: string[]; failures?: number; probes?: { at: string; code: number; output: string }[];
  raw?: unknown; use: string; exception?: Exception; dependents: string[];
}
export interface Exception { container: string; name: string; reason: string; findings: Finding[]; at: string; by: string }
export interface Moment { at: string; before?: State; state: State; reason?: string; exitCode?: number; by?: string }
export interface Changes { total: number; files: { path: string; kind: 'changed' | 'added' | 'deleted' }[] }
export interface Policy { others: 'strict' | 'normal' | 'own'; own: string[]; admins: 'ask' | 'allow'; registries: string[]; fixed: boolean }
export interface Guard { policy: Policy; rows: { rule: string; others: Verdict; admins: Verdict; border: boolean; loose: boolean }[]; exceptions: Exception[]; risky: Row[] }
export type Verb = 'start' | 'stop' | 'restart' | 'pause' | 'unpause';
export const ref = (r: Ref): Ref => ({ engine: r.engine, id: r.id, name: r.name });
