import { listApps, type AppDef } from '@/sdk';
import { tr, type T } from '@/i18n';
import type { Setting } from './types.ts';
import { about, groupOf, say } from './words.ts';

export interface Item {
  id: string;
  group: string;
  /** Marks one setting inside the group. */
  key?: string;
  name: string;
  about: string;
  /** Other names, everyday words and names of other tools. */
  words: string;
  /** Present value and choices. */
  values: string;
}

const lookKeys = ['theme', 'accent', 'background', 'density', 'textSize', 'motion', 'windowStyle', 'dockPosition', 'dockHides', 'arrangement', 'gap', 'restore', 'preset', 'connectionDetail', 'phoneStart', 'keyRow'];
export const messageKeys = ['interrupting', 'quiet'];
export { lookKeys };

export function items(t: T, settings: Setting[], manage: boolean, modules = manage): Item[] {
  const own = [...lookKeys.map((k) => ['look', k]), ...messageKeys.map((k) => ['messages', k])].map(([group, k]): Item => ({
    id: `look.${k}`, group: group!, key: `look.${k}`, name: t(`look.${k}.name`), about: t(`look.${k}.about`), words: t(`look.${k}.words`), values: '',
  }));
  const pages = (manage ? ['mark', 'memory', 'records', 'privacy'] : []).map((k): Item => ({ id: k, group: k, name: t(`groups.${k}`), about: t(`${k}.body`), words: t(`${k}.words`), values: '' }));
  const rest = settings.map((s): Item => ({
    id: s.key, group: groupOf(s), key: s.key, name: s.name, about: about(t, s), words: `${t.has(`words.${s.key}`) ? t(`words.${s.key}`) : ''} ${s.meaning}`,
    values: s.hidden ? '' : [s.value, ...(s.options ?? [])].map((v) => `${String(v)} ${say(t, s, v)}`).join(' '),
  }));
  const more = [...(modules ? ['modules'] : []), 'back'].map((k): Item => ({ id: k, group: k, name: t(`groups.${k}`), about: t(`${k}.${k === 'back' ? 'about' : 'body'}`), words: t(`${k}.words`), values: '' }));
  const history: Item = { id: 'history', group: 'history', name: t('groups.history'), about: t('past.emptyBody'), words: t('past.words'), values: '' };
  return [...own, ...rest.filter((i) => manage || !['memory', 'records', 'privacy'].includes(i.group)), ...pages, ...more, history];
}

const split = (s: string) => s.toLowerCase().normalize('NFKD').replace(/\p{M}/gu, '').split(/[^\p{L}\p{N}.]+/u).filter(Boolean);

/** Whether two words differ by at most `max` mistakes in typing: a wrong, missing, additional or exchanged letter. */
export function near(a: string, b: string, max: number): boolean {
  if (Math.abs(a.length - b.length) > max) return false;
  let before: number[] = [], last = Array.from({ length: b.length + 1 }, (_, i) => i);
  for (let i = 1; i <= a.length; i++) {
    const now = [i];
    let best = i;
    for (let j = 1; j <= b.length; j++) {
      let v = Math.min(last[j]! + 1, now[j - 1]! + 1, last[j - 1]! + (a[i - 1] === b[j - 1] ? 0 : 1));
      if (i > 1 && j > 1 && a[i - 1] === b[j - 2] && a[i - 2] === b[j - 1]) v = Math.min(v, before[j - 2]! + 1);
      now[j] = v;
      best = Math.min(best, v);
    }
    if (best > max) return false;
    before = last;
    last = now;
  }
  return last[b.length]! <= max;
}

/** 4 equal, 3 begins with it, 2 contains it, 1 a mistake in typing. */
function fit(want: string, have: string[]): number {
  let best = 0;
  for (const h of have) {
    if (h === want) return 4;
    if (h.startsWith(want)) best = Math.max(best, 3);
    else if (want.length > 2 && h.includes(want)) best = Math.max(best, 2);
    else if (!best && want.length > 3 && near(want, h, want.length > 7 ? 2 : 1)) best = 1;
  }
  return best;
}

// Words without weight, so that a whole sentence finds something.
const empty = new Set(['the', 'a', 'an', 'to', 'of', 'my', 'i', 'is', 'in', 'on', 'for', 'too', 'me', 'after', 'how', 'do', 'can', 'and', 'it', 'be', 'set', 'change', 'want', 'when', 'with']);

/** Every word has to fit somewhere; names weigh most. Best first. */
export function find(list: Item[], text: string): Item[] {
  const all = split(text);
  const words = all.filter((w) => !empty.has(w));
  const wanted = words.length ? words : all;
  if (!wanted.length) return [];
  const hits: [number, Item][] = [];
  for (const i of list) {
    const parts: [number, string[]][] = [[8, split(i.name)], [5, split(i.words)], [3, split(i.values)], [2, split(i.about)]];
    let sum = 0;
    for (const w of wanted) {
      const s = Math.max(...parts.map(([weight, have]) => weight * fit(w, have)));
      if (!s) {
        sum = 0;
        break;
      }
      sum += s;
    }
    if (i.words.toLowerCase().includes(text.trim().toLowerCase()) || i.name.toLowerCase().includes(text.trim().toLowerCase())) sum += sum && 20;
    if (sum) hits.push([sum, i]);
  }
  return hits.sort((a, b) => b[0] - a[0] || a[1].name.localeCompare(b[1].name)).map(([, i]) => i);
}

/** SET-03-E1: often no setting is missing, but a function was not found. */
export function helpful(text: string): { app: AppDef; title: string; params?: Record<string, unknown> }[] {
  const wanted = split(text).filter((w) => !empty.has(w));
  if (!wanted.length) return [];
  const out: [number, { app: AppDef; title: string; params?: Record<string, unknown> }][] = [];
  for (const app of listApps()) {
    if (app.id === 'settings') continue;
    const add = (title: string, words: string, params?: Record<string, unknown>) => {
      const have = split(`${title} ${words}`);
      const n = wanted.reduce((s, w) => s + fit(w, have), 0);
      if (n >= 2) out.push([n, { app, title, params }]);
    };
    add(tr(app.id, app.title), '');
    for (const c of app.commands ?? []) if (c.params) add(tr(app.id, c.title), c.keywords ? tr(app.id, c.keywords) : '', c.params);
  }
  return out.sort((a, b) => b[0] - a[0]).slice(0, 5).map(([, x]) => x);
}
