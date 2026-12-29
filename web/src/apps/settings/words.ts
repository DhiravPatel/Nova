import type { T } from '@/i18n';
import type { Setting, Value } from './types.ts';

/** A value in the words of people: "12 hours", "On", "Every day". */
export function say(t: T, s: Pick<Setting, 'key' | 'kind' | 'unit'>, v: Value | undefined): string {
  if (v === null || v === undefined || v === '') return t('nothing');
  if (typeof v === 'boolean') return t(v ? 'on' : 'off');
  if (typeof v === 'number') return t(t.has(`unit.${s.unit}`) ? `unit.${s.unit}` : 'unit.none', { count: v });
  const key = `option.${s.key}.${v}`;
  return t.has(key) ? t(key) : v;
}
export const about = (t: T, s: Setting): string => (t.has(`say.${s.key}`) ? t(`say.${s.key}`) : s.meaning);
export const who = (t: T, name: string | undefined): string => name || t('someone');

/** Settings that have a page of their own. */
export const ownPage: Record<string, string> = { 'set.low-memory-mode': 'memory', 'upd.usage-facts': 'privacy', 'bkp.copies-of-nova-s-records': 'records' };
export const groupOf = (s: Setting): string => ownPage[s.key] ?? `${s.personal ? 'you' : 'server'}.${s.module}`;
export const groupName = (t: T, g: string): string => (t.has(`groups.${g}`) ? t(`groups.${g}`) : g.replace(/^.*\./, ''));
