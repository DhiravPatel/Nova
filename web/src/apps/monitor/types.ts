import type { T } from '@/i18n';
import { can, format, type Fault, type ObjectRef } from '@/sdk';

export interface Unit { id: string; kind: string; name: string; cpu: number; memory: number; read: number | null; write: number | null; project?: string; projectName?: string }
export interface Disk { device: string; mount: string; type: string; total: number; used: number; free: number; readOnly: boolean }
/** What was not measured is missing. */
export type Values = Record<string, number | null | undefined>;
export interface Health {
  state: 'ok' | 'starting' | 'warning' | 'critical' | 'silent' | 'waiting';
  reason: string; value: number | null; object: ObjectRef; cause?: Unit; since: string; at: string; values: Values; usual: Values; learning: number;
  machine: { cores: number; memory: number; swap: number; pressure: boolean; simulated: boolean };
  uptimeMs: number; disks: Disk[]; top: Unit[]; intervalMs: number; problem?: Fault;
}
export interface Live { seq: number; at: string; values: Values; state: Health['state'] }
export interface Mark { at: string; name: string; object: ObjectRef; by?: string; detail?: string }
export type Row = [at: number, low: number | null, average: number | null, high: number | null];
export interface HistoryOut { stepMs: number; began: string; series: Record<string, Row[]>; before?: Record<string, Row[]>; marks: Mark[]; notice?: Fault }
export interface Program {
  id: number; start: number; parent: number; name: string; line: string; uid: number; account: string; file?: string; fileGone?: boolean; connections?: number;
  state: string; threads: number; nice: number; cpu: number; memory: number; read: number; write: number; started: string; group: string; vital: boolean;
}
export interface ProgramsMsg {
  seq: number; kind: 'all' | 'change'; at: string; total: number; programs: Program[]; values?: [number, number, number, number, number, number][]; gone?: number[]; units: Unit[]; cores: number; memory: number;
}

/** Values arrive as 0 to 100. */
export const percent = (v: number | null | undefined) => format.percent((v ?? NaN) / 100);
export const rate = (v: number | null | undefined) => format.rate(v ?? NaN);
export const fill = (d: Disk) => (d.used + d.free > 0 ? (100 * d.used) / (d.used + d.free) : 0);

export const unitName = (t: T, u: { kind: string; name: string }) => (u.kind === 'system' ? t('name.system') : u.kind === 'session' ? (u.name ? t('name.session', { name: u.name }) : t('name.sessions')) : u.name.replace(/\.service$/, ''));

/** What belongs to one project counts together. */
export const unitKey = (u: Unit) => (u.project ? `project:${u.project}` : u.id);
export function together(units: Iterable<Unit>): Unit[] {
  const out = new Map<string, Unit>();
  for (const u of units) {
    const id = unitKey(u);
    const g = out.get(id);
    out.set(id, g ? { ...g, cpu: g.cpu + u.cpu, memory: g.memory + u.memory } : { ...u, id });
  }
  return [...out.values()];
}

/** Bytes of memory as a share of all memory, so that every server has the same scale. */
export const share = (v: number | null | undefined, total: number) => (v === null || v === undefined || !total ? null : (100 * v) / total);

export function markText(t: T, m: Mark) {
  const key = `mark.${m.name.replace('.', '_')}`;
  const text = t.has(key) ? t(key, { object: m.object.name || m.object.id, detail: m.detail ?? '' }) : m.object.name;
  return m.by ? t('mark.by', { text, name: m.by }) : text;
}

export const mayEndOthers = () => can('server.power');

// MON-05 to MON-09: explanations. A value that nobody knows is left out.
export interface Share { id: string; name: string; kind: string; object: ObjectRef; value: number; parts?: Share[] }
export interface MemoryOut {
  parts: { total: number; available: number; used: number; cache: number; free: number; kernel: number; shared: number; swapTotal: number; swapUsed: number };
  waits?: number; waitsAll?: number; tight: boolean; view: string; shares: Share[]; swap: 'none' | 'unused' | 'harmless' | 'busy';
  stops: { at: string; victim: string; object: ObjectRef; largest?: string; limit: boolean; notice: Fault }[];
  growth: { name: string; object: ObjectRef; perDay: number; now: number; day: string; days: number }[];
  advice: { kind: 'limit' | 'swap' | 'larger'; object?: ObjectRef; value?: number }[];
}
export interface Busy { kind: 'backup' | 'release' | 'other'; title: string; project?: string }
export interface Drive {
  name: string; kind: string; model: string; size: number; read?: number; write?: number; ops?: number; wait?: number; queue?: number; busy?: number;
  limit?: { kind: string; ops: number; bytes: number; left?: number }; brake?: 'ops' | 'bytes'; brakeAt?: number; sure: boolean;
}
export interface DiskOut { for: string; disks: Drive[]; waits?: number; shares: Share[]; causes: Share[]; work: Busy[]; slow: boolean; notice?: Fault }
export interface Flow { in?: number; out?: number }
export interface NetOut {
  period: string; from?: string; kinds: Record<string, Flow>; before: Record<string, Flow>; shares: (Share & { in: number; out: number })[]; unassigned?: number; notice?: Fault;
  estimate?: number; cost?: { amount: number; currency: string }; work: Busy[]; unusual?: { sent: number; usual: number }; backups: Mark[];
}
export interface UseOf {
  kind: 'project' | 'shared' | 'others' | 'none' | 'system'; id?: string; name?: string; projects?: string[]; cpu: number; memory: number; read: number; write: number; in: number; out: number;
  cpuShare?: number; memoryShare?: number; cpuTrend?: number; memoryTrend?: number; peakMemory: number; peakCpu: number; peakAt?: string;
  /** Space of the folder as it was counted at `diskAt`; `diskPart`: some folders could not be read. */
  disk?: number; diskMore?: number; diskAt?: string; diskPart?: boolean;
}
export interface Loose { unit: string; kind: string; name: string; cpu: number; memory: number; projects: string[] }
export interface UseOut { period: string; shared: string; from: string; until: string; list: UseOf[]; unassigned?: number; loose: Loose[]; notice?: Fault }
export interface CloudOut {
  shown: boolean; provider: string; machine: string; allowance: boolean; base?: number; credit?: number; leftMinutes?: number; brakeAt?: string; estimated: boolean; unlimited: boolean; maybeUnlimited: boolean;
  stolen?: number; brakes: { kind: 'processor' | 'stolen' | 'disk' | 'network'; value?: number; since: string; until?: string; sure: boolean }[]; warn: { unit: 'minutes' | 'percent'; value: number }; quietHour?: number; notice?: Fault;
}

// MON-13: regular questions to addresses.
export const checkKinds = ['web', 'port', 'name', 'certificate'] as const;
export interface Check { id: string; name: string; kind: (typeof checkKinds)[number]; target: string; port: number; expect: string; everySeconds: number; project: string; inner: boolean; paused: boolean; from: string }
export interface Answer { at: string; ok: boolean; reason?: string; status?: number; name: number; connect: number; encrypt: number; wait: number; read: number; total: number; ends?: string; moved?: number }
export interface CheckRow extends Check { state: 'new' | 'up' | 'down' | 'unknown' | 'paused'; since?: string; last?: Answer; recent: number[]; notice?: Fault; may: boolean }
export interface ChecksOut { list: CheckRow[]; suggestions: { name: string; target: string; project: string }[]; most: number; network: boolean; mayInner: boolean }
export interface Availability { month?: string; percent?: number; downMs: number; gapMs: number }
export interface CheckOut extends CheckRow { months: Availability[]; period: Availability; hours: [number, number, number, number, number, number, number][]; failures: { began: string; ended?: string; reason: string; status?: number }[] }

// MON-14
export const changeKinds = ['release', 'package', 'setting', 'run', 'access', 'network', 'data', 'alert', 'file', 'other'] as const;
export interface Change {
  at: string; until?: string; count: number; kind: string; name: string; title: string; object: ObjectRef; more?: string[]; by?: string; detail?: string; source: 'nova' | 'audit' | 'outside'; small: boolean; near: boolean;
}
export interface Changes { around: string; from: string; until: string; list: Change[]; small: number; hidden: boolean; notice?: Fault }

/** An object as an application wants it: some identities carry their kind in front. What belongs to nothing arrives without an identity. */
export const plainId = (o: Partial<ObjectRef>): ObjectRef => ({ kind: '', name: '', ...o, id: (o.id ?? '').replace(new RegExp(`^${o.kind}:`), '') });
export const shareName = (t: T, s: { kind: string; name?: string }) => s.name?.replace(/\.service$/, '') || (t.has(`share.${s.kind}`) ? t(`share.${s.kind}`) : t('share.other'));
export const binary = (v: number | undefined) => format.bytes(v ?? NaN, { binary: true });
export const millis = (v: number | undefined) => (v === undefined || v < 0 ? format.number(NaN) : format.duration(v));
