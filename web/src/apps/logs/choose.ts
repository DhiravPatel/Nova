import type { Params } from '@/sdk';
import type { Chosen, LevelChoice, Listed, SavedView } from './types.ts';

export const HOUR = 3600;
export const periods = [300, 900, HOUR, 6 * HOUR, 24 * HOUR, 7 * 24 * HOUR, 30 * 24 * HOUR, 90 * 24 * HOUR, 0] as const;
const levels: Record<LevelChoice, string[]> = { all: [], info: ['error', 'warning', 'info', 'none'], warnings: ['error', 'warning'], errors: ['error'] };
export const levelsOf = (c: LevelChoice): string[] => levels[c];
const words = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []);

/** Other modules open a log with one `source`: service:x.service, file:nginx/access.log, path:/var/…, kernel: */
export function read(p: Params): Chosen {
  const one = typeof p.source === 'string' && p.source ? [p.source.replace(/^(kernel|journal):$/, '$1')] : typeof p.project === 'string' && p.project ? [`project:${p.project}`] : [];
  return {
    sources: Array.isArray(p.sources) ? words(p.sources) : one,
    last: typeof p.last === 'number' ? p.last : HOUR,
    ...(typeof p.from === 'string' && { from: p.from }), ...(typeof p.to === 'string' && { to: p.to }),
    level: typeof p.level === 'string' && p.level in levels ? (p.level as LevelChoice) : 'info',
    text: typeof p.text === 'string' ? p.text : '',
    find: p.find === true,
    columns: words(p.columns),
  };
}

/** A saved view as parameters of the window. */
export function fromView(v: SavedView): Params {
  const l = [...(v.levels ?? [])].sort().join();
  const level = (Object.keys(levels) as LevelChoice[]).find((k) => [...levels[k]].sort().join() === l) ?? 'all';
  return { view: undefined, source: undefined, project: undefined, sources: v.sources, text: v.text ?? '', level, columns: v.columns ?? [], last: v.last, from: undefined, to: undefined, find: !v.live, saved: v.id, entry: undefined };
}

/** A value of a field as a part of a search. */
export const term = (name: string, value: string): string => `${name}:${/^[^\s"]+$/.test(value) ? value : `"${value.replace(/"/g, '\\"')}"`}`;

/** The name for people; the name of a service loses its ending. */
export const nameOf = (s: Pick<Listed, 'kind' | 'name'>, t: (k: string) => string): string =>
  s.kind === 'kernel' || s.kind === 'journal' ? t(s.kind) : s.name.replace(/\.service$/, '');
