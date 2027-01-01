import type { Fault, Job } from '@/sdk';

// ---- internal/release/release.go ------------------------------------------------
export type Style = 'folder' | 'static' | 'container';
export type Method = 'automatic' | 'file' | 'commands' | 'image' | 'plain';
export interface Runtime { lang: string; version: string }
export interface Step { id: string; title: string; command: string }
export interface Plan {
  style: Style; method: Method; dir?: string; runtimes: Runtime[]; steps: Step[]; start?: string; output?: string; single?: boolean; file?: string; image?: string; port?: number;
  kept: { path: string }[]; assets: string[]; memoryMB?: number; store: boolean;
}
export interface Check { kind: 'address' | 'port' | 'command'; path?: string; status?: number; word?: string; command?: string; seconds: number }
export interface Checked { ok: boolean; why?: '' | 'refused' | 'time' | 'status' | 'redirect' | 'word' | 'exit'; status?: number; to?: string; text?: string; ms: number; easy?: boolean; database?: boolean }
export interface Choice { plan: Plan; name: string; why: string; weight: number; health: string; port?: number; database?: Step; test?: Step; broken?: string }
export interface Look { repository: boolean; remote?: string; branch?: string; commit?: string; unsent?: boolean; apps: { dir: string; choices: Choice[] }[]; deployed: string[] }
export interface CommitInfo { id: string; subject: string; author: string; email?: string; at: string; skip?: boolean }
export interface Commits { commit: string; commits: CommitInfo[]; total: number; files: string[]; back?: boolean; jump?: boolean; gone?: boolean }
export interface Change { name: string; file: string; dangers: string[]; what?: string; unread?: boolean }
export interface Changes { tool: string; new: Change[]; gone: Change[] }
export interface Usage { releases: Record<string, number>; total: number; store: number; kept: Record<string, number>; free: number }
export interface Ref { name: string; tag?: boolean; commit: string }
export interface HostOut { kind: string; name?: string; checks?: string; id?: string; can: boolean }
export interface Now { phase: string; reason?: string; code: number; restarts: number; port?: number; listen?: number[]; since: string; memoryMB?: number }

// ---- docs/api-releases.md --------------------------------------------------------
export interface Health { row: number; withinSec: number }
export interface Database { step: Step; when: 'before' | 'after'; copy: boolean; minutes: number }
export interface Build { memoryMB: number; minutes: number; variables: string[]; packages: boolean }
export type Sign = 'checks' | 'restarts' | 'errors' | 'slow';
export interface Watch { minutes: number; signs: Sign[]; then: 'back' | 'tell' }
export interface Refusal { at: string; why: 'signature' | 'repository' | 'branch' }
export interface Trigger { when: 'push' | 'tag' | 'checks'; branch?: string; tags?: string; paths: string[]; how: 'message' | 'ask'; paused: boolean; seenAt?: string; last?: string; problem?: Fault; refused: number; refusals?: Refusal[] }
export interface Release {
  id: string; app: string; commit?: string; subject?: string; author?: string; ref?: string; image?: string; state: 'building' | 'built' | 'checking' | 'live' | 'standby' | 'stored' | 'rejected' | 'removed';
  star: boolean; worked: boolean; size: number; files: number; digest: string; builtMs: number; createdAt: string; plan: Plan; tools: Runtime[];
}
export type RunState = 'waiting' | 'running' | 'watching' | 'done' | 'failed' | 'stopped' | 'reversed';
export interface Run {
  id: string; app: string; env: string; envLabel: string; kind: 'release' | 'back' | 'automatic' | 'promote' | 'trial' | 'restart'; origin: 'person' | 'push' | 'tag' | 'watch'; person?: string; release: Release | string; former?: Release | string; state: RunState;
  step: string; startedAt: string; switchedAt?: string; endedAt?: string; error?: Fault; reason?: string; asksReason?: boolean; skipped?: CommitInfo[]; dbCopy?: string; job?: string; warnings?: string[]; watchUntil?: string; before?: Signs; after?: Signs;
}
/** `errors` in percent, `ms` for an answer. */
export interface Signs { requests: number; errors: number; ms: number; restarts?: number; checkMs?: number }
export interface Cause { n: number; key?: string; text: string }
export interface RunStep {
  id: string; title: string; kind: 'fetch' | 'build' | 'store' | 'database' | 'start' | 'check' | 'test' | 'switch' | 'finish' | 'watch'; state: 'waiting' | 'running' | 'done' | 'failed' | 'skipped'; startedAt?: string; ms?: number; lines: number; cut?: boolean; cause?: Cause;
}
export interface RunDetails extends Run { steps: RunStep[]; changes: CommitInfo[]; checks: Checked[]; release: Release; database?: Change[] }
export type Values = 'development' | 'test' | 'production';
export interface Frozen { since: string; why: string; until?: string }
export interface Env {
  name: string; label: string; colour: string; strict: boolean; values: Values; data: 'own' | 'copied' | 'shared'; strategy: 'beside' | 'stop'; finishSec: number; trial: number; watch: Watch; trigger?: Trigger; frozen?: Frozen;
  live?: Release; standby?: Release; now?: Now; addresses: { id: string; name: string; state: string }[]; maintenance?: { since: string; text: string; until?: string; over: boolean }; noPass?: string[]; run?: Run; last?: Run; stopped: boolean;
}
export interface App {
  id: string; name: string; project: string; projectName: string; folder?: string; account: string; mine: boolean; style: Style; plan: Plan; checks: Check[]; health: Health; checksPaused?: { reason: string; by?: string; at?: string }; database?: Database; test?: Step;
  keep: { working: number; failed: number }; build: Build; group?: string; order?: number; state: 'new' | 'ready' | 'live' | 'stopped' | 'ended'; envs: Env[]; removed?: { name: string; label: string; until: string }[]; host?: { kind: string; name: string; user?: string }; createdAt: string;
}
export interface Room { memoryMB: number; needMB: number; diskMB: number; needDiskMB: number; tight: boolean }
export interface Need { name: string; needed: boolean; asked: boolean; envs: Record<string, 'set' | 'secret' | 'missing'> }
export interface Looked { look: Look; engine: boolean; room: Room; variables: Need[]; names: string[] }
export interface Point { id: string; state: 'ok' | 'open' | 'warning'; required: boolean; data?: Record<string, unknown> }
export interface Version { kind: 'commit' | 'tag' | 'branch' | 'image' | 'release'; value: string }
export interface Versions { refs: Ref[]; commits: CommitInfo[]; releases: Release[] }
export interface Preview {
  commit: string; commits: Commits; plan: string[]; variables: { missing: { name: string; in: string[] }[]; changed: string[]; shared: string[] }; database: Changes; points: Point[]; warnings: string[]; built?: string; room: Room; running?: Run; frozen?: Frozen;
}
export interface BackPlan { release?: Release; back: Release[]; lost: CommitInfo[]; database: Change[]; settings: { name: string; change: 'value' | 'added' | 'removed' | 'gone' }[]; nearest?: Release }
export interface Mark { at: string; kind: 'release' | 'back' | 'alert'; title: string; run?: string; alert?: string }
export interface Runs { runs: Run[]; more: boolean; marks?: Mark[] }
export interface Curves { points: { at: string; requests: number; errors: number; ms: number; memoryMB: number }[]; marks: Mark[] }
export interface Compared { commits: Commits; variables: { name: string; change: string }[]; packages: { name: string; from?: string; to?: string }[]; runtimes: { lang: string; from?: string; to?: string }[]; image?: { from?: string; to?: string }; files: string[] }
export type Same = 'same' | 'differs' | 'missing' | 'secret';
export interface EnvCompared { variables: { name: string; a: Same; b: Same }[]; plan: string[]; release: { a?: Release; b?: Release } }
export interface EndPlan { addresses: Named[]; callers: Named[]; databases: Named[]; secrets: Named[]; kept: Usage; triggers: { env: string; where: string }[]; releases: number }
export interface Named { id: string; name: string }
export interface CleanPlan { usage: Usage; removable: { release: Release; frees: number }[]; room: Room }
export interface LogLine { n: number; step: string; at: string; bad?: boolean; text: string }
export type LogNews = { lines?: LogLine[]; step?: RunStep; quiet?: number };
export type { Fault, Job };
