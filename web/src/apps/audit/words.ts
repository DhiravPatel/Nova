import type { T } from '@/i18n';
import { known } from './actions.ts';
import type { Entry } from './types.ts';

const has = new Set(known);
const word = (t: T, v: unknown): string => (v === null || v === undefined ? '–' : typeof v === 'boolean' ? t(v ? 'on' : 'off') : typeof v === 'object' ? JSON.stringify(v) : String(v));

/** What a sentence may say besides the object; the name is that of the recorded detail. */
const more = ['branch', 'day', 'former', 'helper', 'language', 'new', 'old', 'package', 'person', 'version', 'versions', 'weakness'];

/** One sentence for one entry. Unknown actions are named by their feature. */
export function sentence(t: T, e: Entry): string {
  const name = e.object.name || e.object.id;
  const vars = { done: e.result === 'done' ? 'yes' : 'no', object: name || t('nameless'), ...Object.fromEntries(more.map((k) => [k, word(t, e.detail?.[k])])) };
  return has.has(e.action) ? t(`do.${e.action}`, vars) : t('general', { ...vars, named: name ? 'yes' : 'no', title: e.title || e.action });
}

/** Actions whose sentence contains all words, because the server does not know the sentences. */
export function matching(t: T, text: string): string[] {
  const words = text.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return [];
  return known.filter((a) => {
    const s = `${t(`do.${a}`, { done: 'yes', object: '' })} ${t(`do.${a}`, { done: 'no', object: '' })}`.toLowerCase();
    return words.every((w) => s.includes(w));
  });
}
