import type { Fault, Job } from '@/sdk';

/** `closed` and `last` are what is left of a deleted application. Nobody can choose them. */
export type TargetKind = 'release' | 'app' | 'container' | 'port' | 'folder' | 'redirect' | 'closed' | 'last';
export interface Target { kind: TargetKind; app?: string; env?: string; title?: string; text?: string; project?: string; service?: string; container?: string; port?: number; folder?: string; whole?: boolean; to?: string; permanent?: boolean }
export interface SideDoor { address: string; port: number; why: string }
/** How the server sees a target now. `notice`: visitors get an answer of NOVA itself; `pass`: people who are signed in see the application meanwhile. */
export interface Seen { label: string; address?: string; state: 'answers' | 'silent' | 'unknown'; shut?: { where: string; why: string }; project?: string; projectName?: string; sideDoor?: SideDoor; notice?: 'empty' | 'maintenance' | 'missing' | 'last' | 'closed'; pass?: boolean }
export interface Way { target: Target; weight: number; seen: Seen }
/** With `more`, the requests are spread over all targets by weight. */
export interface Route extends Way { id: string; path: string; strip: boolean; more: Way[] }
export interface Redirect { from: string; to: string; permanent: boolean }

export type AddressState = 'waiting' | 'preparing' | 'works' | 'failing' | 'off';
export interface Certificate {
  id: string; names: string[]; authority: string; method: string; start: string; end: string;
  state: 'requested' | 'valid' | 'due' | 'failing' | 'expired' | 'replaced'; next?: string; attempts: number; problem?: Fault; own: boolean; former?: { id: string; end: string };
}
export type Gate = 'none' | 'password' | 'people';
export interface Protection { kind: Gate; roles: string[]; people: string[]; open: string[]; passName: boolean; tokens: number }
export interface Address {
  id: string; name: string; shown: string; names: string[]; toMain: boolean; project: string; projectName: string; state: AddressState; problem?: Fault; target: string;
  routes: Route[]; redirects: number; certificate?: Certificate; protection: Protection; record: boolean; notice: 'none' | 'resting' | 'maintenance';
  traffic?: { requests: number; failed: number; series: number[] };
  /** Taken over from this file of a present web server; it can be given back. */
  file?: string; kind?: string; at: string; by: string;
}

export interface Broken { file: string; line: number; text: string }
export type Role = 'watch' | 'add' | 'replace';
export interface Entrance { kind?: string; name: string; version: string; role: Role; running: boolean; installed: boolean; can: string[]; broken?: Broken; elsewhere?: { what: string; where: string } }
export interface FoundSite { file: string; line: number; names: string[]; ports: number[]; targets: string[]; certificate?: string; as?: unknown; special?: Broken }
export interface Server { kind: string; version: string; unit: string; running: boolean; config: string; role: Role; installed: boolean; broken?: Broken; sites: FoundSite[]; open?: { folder: string; where: string; why: string }[]; state: number; can: string[] }
export interface Holder { port: number; address: string; program: string; unit?: string; container?: string }
export interface Self { v4: string[]; v6: string[]; behind: boolean }
export interface Found { servers: Server[]; holders: Holder[]; offers: string[]; /** Websites adopted under "What I found" (INS-13). */ adopted?: Adopted[] }
export interface Adopted { kind: string; file: string; line: number; project?: string; projectName?: string }
export interface Overview extends Found { addresses: Address[]; entrance: Entrance; self: Self; projects: { id: string; name: string }[] }

export interface DnsRecord { type: 'A' | 'AAAA'; name: string; value: string; is: string[]; state: 'right' | 'wrong' | 'missing' | 'extra' }
export interface Answer { server: string; where: string; v4: string[]; v6: string[]; alias?: string; ttl: number; missing: boolean; failed?: string }
export interface Look { zone: string; servers: string[]; provider: string; real: Answer[]; world: Answer[]; allowed: { name: string; tag: string; value: string }[]; shield: string }
export interface Dns { state: 'right' | 'wrong' | 'spreading' | 'missing' | 'shield' | 'unknown'; self: Self; records: DnsRecord[]; look: Look; readyAt?: string; provider?: { name: string; help: string }; problem?: Fault; at: string }

export interface Version { version: number; at: string; by: string; what: string }
export interface Details { address: Address; dns?: Dns; redirects: Redirect[]; more: boolean; versions: Version[] }
export interface Targets {
  releases: { app: string; env: string; name: string; label: string; style: string; live: boolean; project: string; projectName: string; suggest?: string }[];
  apps: { project: string; projectName: string; service: string; port: number; running: boolean; suggest?: string }[];
  containers: { name: string; ports: number[]; project?: string }[];
  ports: { port: number; program: string; project?: string }[];
  folders: string[];
}
export interface Used { by: 'address' | 'found'; target: string; id?: string; file?: string }
export interface Checked { name: string; shown: string; www: boolean; dns: Dns; used?: Used; suggestions: string[] }

export interface Problem { code: string; message: string; ids: string[] }
export interface Tried { rule: string; kind: string; target: string; passed: { url: string; fields: Record<string, string> } }
export interface RoutesLook { order: string[]; problems: Problem[]; answer?: Tried }
export interface TableRead { redirects: number; problems: { line: number; text: string }[]; loops: string[]; sample: Redirect[]; token: string }

export interface GateLook { ownSignIn: boolean; sideDoors: SideDoor[]; hints: string[]; home: string; tunnel: boolean; able: boolean }
export interface Token { id: string; name: string; at: string; by: string; lastUsed: string; until: string }
export interface Authority { authority: 'default' | 'own'; directory?: string; root?: string; keyId?: string; contact: string }

export type Period = 'hour' | 'day' | 'week' | 'month' | 'quarter';
export interface TrafficPoint { at: string; people: number; robots: number; failed: number; bytes: number; p50: number; p95: number }
export interface Traffic {
  from: string; step: number; points: TrafficPoint[];
  total: { requests: number; people: number; robots: number; visitors: number; failed: number; bytes: number; p50: number; p95: number };
  pages: Page[]; slow: Page[]; missing: Page[]; origins: { host: string; count: number }[];
  releases: { at: string; name: string }[]; shield: string; visitors: 'full' | 'shortened' | 'none';
}
export interface Page { path: string; count: number; missing: number; failed: number; meanMs: number; maxMs: number }
export type { Fault, Job };
