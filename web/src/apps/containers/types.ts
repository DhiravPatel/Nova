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
  state: State; reason?: string; crashes?: number; allowed?: boolean; cpuLimit?: number;
  /** It was replaced and only waits for the way back. */
  kept?: boolean; checkKind?: string; failing?: number;
  /** Somebody brought it into NOVA; the project is named if the person may see it. */
  adopted?: { project?: string; name?: string };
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

/* ---- What people can choose about a container (internal/broker/api/make.go) ---- */
export interface PlanVariable { name: string; value: string; secret?: boolean; keep?: boolean; from?: string }
export interface PlanPort { inside: number; protocol: string; reach: 'none' | 'server' | 'all'; port?: number; address?: string }
export interface PlanMount { kind: 'volume' | 'folder' | 'memory'; source?: string; target: string; readOnly?: boolean; fill?: boolean }
export interface PlanCheck { kind: 'none' | 'image' | 'web' | 'port' | 'command'; port?: number; path?: string; command?: string; words?: string[]; everySec?: number; timeoutSec?: number; failures?: number; graceSec?: number }
export interface Plan {
  name: string; image: string; variables: PlanVariable[]; ports: PlanPort[]; mounts: PlanMount[]; networks: string[]; memory: number; cpus: number; restart: 'never' | 'failure' | 'unless-stopped' | 'always'; tries?: number; check: PlanCheck;
  user?: string; command?: string[]; entrypoint?: string[]; workFolder?: string; hostname?: string; processes?: number; readOnly?: boolean; init?: boolean; stopSec?: number; logMB?: number;
  privileged?: boolean; hostNetwork?: boolean; gainRights?: boolean; rights?: string[]; devices?: string[];
}
export interface ImageFacts {
  name: string; present: boolean; digest?: string; size?: number; ports: PlanPort[]; folders: string[]; variables: PlanVariable[]; user?: string; users: string[]; command: string[]; entrypoint: string[]; workFolder?: string; hasCheck?: boolean; arch?: string; serverArch?: string;
}
export interface Diff { field: string; before: string; after: string }
export interface Judged { verdict: '' | 'asks' | 'refused'; critical: boolean; findings: Finding[]; lost: string[]; taken: boolean; free?: string; small: boolean; diffs: Diff[]; compose: string }
export interface StackOf { project: string; service: string; folder: string }
export interface PlanOut { plan: Plan; image: ImageFacts; sharing: string[]; project?: string; stack?: StackOf; tool?: string; pending?: PlanCheck; keepFor: number }
export interface Kept { id: string; container: Ref; old: Ref; diffs: Diff[]; until: string; at: string; by: string; trying?: boolean }
export interface Limits { memory: number; cpus: number }
export interface Needs { memory: number; cpus: number; now?: Need; points: { at: string; cpu: number; memory: number }[]; peakMemory: number; peakCpu: number; since?: string; suggestMemory: number; suggestCpus: number; kills: string[]; before?: Limits; reads?: boolean }
export interface Rule { do: 'tell' | 'restart' | 'limited'; times?: number; minutes?: number; pending?: PlanCheck }
export interface Health { check: PlanCheck; rule: Rule; forced: boolean; restarts: number; stack?: StackOf }
export interface TryStep { n: number; good: boolean; code: number; tookMs: number; output?: string; over?: boolean; why?: string; status?: number; to?: string }
export interface Holds { inside: number; files: number; some: string[]; volumes: { name: string; target: string; nameless?: boolean; size: number; users: string[] }[]; sharing: string[]; running: boolean; addresses: string[]; kept: number }
export interface RemovedOne { id: string; engine: string; name: string; project?: string; plan: Plan; removed: string[]; kept: string[]; at: string; by: string }
export interface EngineLook {
  system: string; choices: { kind: string; why?: string; version?: string; source?: string }[]; older: { name: string }[]; memory: number; free: number; need: number; usual: string; used: string[]; range: string; firewall?: string;
  made?: { kind: string; at: string; ready: boolean; packages: string[]; replaced: string[] }; advice: string; containers: { engine: string; name: string; status: string }[];
}
export interface EngineDone { kind: string; version?: string; range?: string; packages: string[]; untested?: boolean; left: { path: string }[] }
export interface Changed extends Ref { state: string; until?: string }
export interface Gone { name: string; removed: string[]; kept: string[]; failed?: Record<string, string> }
