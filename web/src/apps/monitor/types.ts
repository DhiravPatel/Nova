import type { T } from '@/i18n';
import { can, format, type Fault, type ObjectRef } from '@/sdk';

export interface Unit { id: string; kind: string; name: string; cpu: number; memory: number; read: number | null; write: number | null; project?: string; projectName?: string }
export interface Disk { device: string; mount: string; type: string; total: number; used: number; free: number; readOnly: boolean }
export type Values = Record<string, number | null>;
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
  id: number; start: number; parent: number; name: string; line: string; uid: number; account: string; file?: string; fileGone?: boolean;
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
