import { Building2, FlaskConical, Lock, User } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, listApps, useWindow, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, State } from '@/ui';
import type { Cell, Class, Connection, Filter, Kind, Label, Name, Overview, Sort, Support } from './types.ts';

export const live = ['database.*', 'project.*', 'container.*', 'backup.*'];
export const useOverview = (enabled = true) => useWish<Overview>('databases.overview', {}, { on: live, keep: true, enabled });
export const has = (app: string) => listApps().some((a) => a.id === app);

export interface Params {
  [key: string]: unknown;
  db?: string; file?: string; tab?: string; schema?: string; table?: string; view?: 'rows' | 'structure'; filters?: Filter[]; sort?: Sort; connect?: boolean; from?: string; edit?: string; install?: boolean; admit?: string; query?: string; restore?: string; copy?: string; bring?: string; window?: string; zone?: Zone;
}
export function useParams() {
  const w = useWindow();
  const { setParams } = w;
  /** Goes to another place. Everything that is not named is forgotten. */
  const go = useCallback((to: Params, o?: { replace?: boolean }) => setParams({ db: undefined, file: undefined, tab: undefined, schema: undefined, table: undefined, view: undefined, filters: undefined, sort: undefined, connect: undefined, from: undefined, edit: undefined, install: undefined, admit: undefined, query: undefined, restore: undefined, copy: undefined, window: undefined, ...to }, o), [setParams]);
  return { p: w.params as Params, set: setParams as (p: Params, o?: { replace?: boolean }) => void, go };
}

const labelTone = { production: 'danger', test: 'info', own: 'neutral' } as const;
const labelIcon = { production: Building2, test: FlaskConical, own: User };
/** The label with colour, symbol and word. */
export function LabelMark({ label }: { label: Label }) {
  const t = useT('dbs');
  const Icon = labelIcon[label];
  return <Badge tone={labelTone[label]}><Icon size={13} aria-hidden />{t(`label.${label}`)}</Badge>;
}
export function SupportMark({ support, until }: { support: Support; until?: string }) {
  const t = useT('dbs');
  if (support === 'unknown') return <span className="text-soft">{t('support.unknown')}</span>;
  return <State tone={support === 'supported' ? 'success' : support === 'ending' ? 'warning' : 'danger'}>{until && support !== 'ended' ? t(`support.${support}Until`, { date: format.date(until) }) : t(`support.${support}`)}</State>;
}
export function StateMark({ c }: { c: Connection }) {
  const t = useT('dbs');
  return <State tone={c.state === 'works' ? 'success' : c.state === 'failing' ? 'danger' : 'neutral'}>{t(`state.${c.state}`)}</State>;
}
export const kindName = (t: T, k: Kind | string) => (t.has(`kind.${k}`) ? t(`kind.${k}`) : k);
/** Kinds whose content can be looked at. The others are only found and installed. */
export const readable = (k: Kind) => ['postgresql', 'mysql', 'mariadb', 'sqlite'].includes(k);

// ---- Values ----------------------------------------------------------------

export const full = (n: Name | string) => (typeof n === 'string' ? n : n.schema ? `${n.schema}.${n.name}` : n.name);
export const textOf = (c: Cell | undefined): string => (c === null || c === undefined ? '' : typeof c === 'string' ? c : c.text);
export const isCut = (c: Cell | undefined): boolean => !!c && typeof c === 'object' && !c.binary && c.size !== undefined;
export const isBinary = (c: Cell | undefined): boolean => !!c && typeof c === 'object' && !!c.binary;
export const sameCell = (a: Cell | undefined, b: Cell | undefined) => a === b || JSON.stringify(a) === JSON.stringify(b);

export type Zone = 'mine' | 'utc' | 'stored';
export const myZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone;
const withZone = /(?:Z|[+-]\d{2}(?::?\d{2})?)$/;
/** The moment in the chosen zone, or null if it stays as it is stored. A value without a zone belongs to none, so it is never moved. */
export function inZone(text: string, zone: Zone): string | null {
  if (zone === 'stored' || !/^\d{4}-\d\d-\d\d[T ]\d\d:\d\d/.test(text) || !withZone.test(text)) return null;
  const d = new Date(text.replace(' ', 'T').replace(/([+-]\d{2})$/, '$1:00'));
  if (Number.isNaN(d.getTime())) return null;
  const p = Object.fromEntries(new Intl.DateTimeFormat('en-CA', { timeZone: zone === 'utc' ? 'UTC' : undefined, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' }).formatToParts(d).map((x) => [x.type, x.value]));
  return `${p['year']}-${p['month']}-${p['day']} ${p['hour']}:${p['minute']}:${p['second']}`;
}

/** A value on one line. "No value" and an empty text look different. */
export function CellView({ value, cls, zone = 'stored', covered }: { value: Cell | undefined; cls?: Class; zone?: Zone; covered?: boolean }) {
  const t = useT('dbs');
  if (value === null || value === undefined) return <i className="text-soft">{t('value.none')}</i>;
  if (covered) return <span className="inline-flex items-center gap-1 text-soft"><Lock size={13} role="img" aria-label={t('value.covered')} />{display(textOf(value))}</span>;
  if (isBinary(value)) return <span className="text-soft">{t('value.binary', { size: format.bytes((value as { size?: number }).size ?? 0) })}</span>;
  const s = textOf(value);
  if (s === '') return <span className="rounded-sm border border-dashed border-edge px-1 text-small text-soft">{t('value.empty')}</span>;
  if (cls === 'time') {
    const z = inZone(s, zone);
    if (z) return <span title={t('value.stored', { value: s })}>{z} <span className="text-small text-soft">{s}</span></span>;
  }
  return <span className={cls === 'text' ? undefined : 'font-mono'}>{display(s.length > 400 ? s.slice(0, 400) : s)}{isCut(value) && <span className="text-soft">…</span>}</span>;
}
/** The text of a value for the clipboard. */
export const copyOf = (c: Cell | undefined) => textOf(c);

/** Seconds that are left, counted down while the component is visible. */
export function useLeft(until: string | undefined): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (!until) return;
    setNow(Date.now());
    const i = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(i);
  }, [until]);
  return until ? Math.max(0, Math.ceil((new Date(until).getTime() - now) / 1000)) : 0;
}
export const clock = (s: number) => `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;

/** Runs a function a while after the last call, and at once when the component leaves. */
export function useSoon<A extends unknown[]>(fn: (...a: A) => void, ms: number): (...a: A) => void {
  const [box] = useState<{ t?: ReturnType<typeof setTimeout>; a?: A; fn: (...a: A) => void }>(() => ({ fn }));
  box.fn = fn;
  useEffect(() => () => { if (box.a) { clearTimeout(box.t); const a = box.a; box.a = undefined; box.fn(...a); } }, [box]);
  return useCallback((...a: A) => {
    clearTimeout(box.t);
    box.a = a;
    box.t = setTimeout(() => { box.a = undefined; box.fn(...a); }, ms);
  }, [box, ms]);
}
