import { look, type Look } from '@/sdk/look.ts';
import { isMac, matches } from '@/sdk/window.ts';

/** Everything that has a combination of its own, with the one it starts with. The names are stored, so they never change. */
export const commands = {
  search: 'mod+k', launcher: 'ctrl+Space', keys: '?', help: 'alt+h', notifications: 'alt+n', jobs: 'alt+j', quick: 'alt+q', copyLink: 'alt+l',
  next: 'alt+Backquote', previous: 'alt+shift+Backquote', overview: 'alt+o', close: 'alt+w', max: 'alt+ArrowUp', min: 'alt+ArrowDown', left: 'alt+ArrowLeft', right: 'alt+ArrowRight',
  spaces: 'alt+s', spaceNext: 'alt+PageDown', spacePrevious: 'alt+PageUp',
} as const;
export type CommandId = keyof typeof commands;
export const ids = Object.keys(commands) as CommandId[];
export const groupOf = (id: CommandId): 'everywhere' | 'windows' | 'spaces' =>
  id.startsWith('space') ? 'spaces' : ['search', 'launcher', 'keys', 'help', 'notifications', 'jobs', 'quick', 'copyLink'].includes(id) ? 'everywhere' : 'windows';

/** Only what gets in the way of an editor differs: it uses Ctrl+Space for suggestions and Alt with arrows for lines. */
const presets: Record<Look['preset'], Partial<Record<CommandId, string>>> = {
  nova: {},
  editor: { search: 'mod+p', launcher: 'F1', max: 'alt+shift+m', min: 'alt+shift+n', left: 'alt+shift+h', right: 'alt+shift+l' },
  minimal: { launcher: '', notifications: '', jobs: '', quick: '', copyLink: '', close: '', max: '', min: '', left: '', right: '', spaceNext: '', spacePrevious: '' },
};
export const startKeys = (id: CommandId, preset: Look['preset']): string => presets[preset][id] ?? commands[id];
export const keysOf = (id: CommandId, l: Pick<Look, 'preset' | 'keys'> = look.get()): string => l.keys[id] ?? startKeys(id, l.preset);

/** They always work and cannot be given away: locking, and the way out of a terminal or a preview. */
export const fixed = { lock: 'mod+shift+l', out: 'ctrl+shift+Escape', outToo: 'ctrl+F6' } as const;

const canonical = (k: string): string => {
  const p = k.split('+');
  const key = p.pop() || '+';
  const m = new Set(p.map((x) => (x === 'mod' ? (isMac ? 'meta' : 'ctrl') : x.toLowerCase())));
  return [...['ctrl', 'alt', 'shift', 'meta'].filter((x) => m.has(x)), key.length === 1 ? key.toLowerCase() : key].join('+');
};
export const equal = (a: string, b: string): boolean => canonical(a) === canonical(b);

/** What browsers keep for themselves: the page never hears of it, or a tab closes. */
const reserved = ['mod+w', 'mod+t', 'mod+n', 'mod+shift+w', 'mod+shift+t', 'mod+shift+n', 'mod+Tab', 'ctrl+Tab', 'ctrl+shift+Tab', 'mod+q', 'mod+r', 'mod+shift+r', 'mod+l', 'F5', 'F11', 'F12', 'alt+F4', 'alt+Space', 'alt+Tab', 'alt+shift+Tab', 'alt+d',
  ...(isMac ? ['meta+h', 'meta+m', 'meta+Space', 'ctrl+ArrowLeft', 'ctrl+ArrowRight', 'ctrl+ArrowUp', 'ctrl+ArrowDown'] : []), ...Array.from({ length: 9 }, (_, i) => `mod+${i + 1}`)];
/** What people need in every text field. */
const editing = ['mod+c', 'mod+v', 'mod+x', 'mod+a', 'mod+z', 'mod+shift+z', 'mod+y', 'mod+f', 'mod+s', 'mod+Enter', 'alt+Enter', 'ctrl+alt+Delete'];

export type Problem = { kind: 'weak' } | { kind: 'reserved'; free: string } | { kind: 'taken'; by: CommandId } | { kind: 'fixed' };
/** Why a combination cannot be used for a command; null if it is free. */
export function problemOf(keys: string, id: CommandId, l: Pick<Look, 'preset' | 'keys'> = look.get()): Problem | null {
  const mods = keys.split('+').slice(0, -1);
  const key = keys.endsWith('+') ? '+' : keys.split('+').at(-1)!;
  if (Object.values(fixed).some((f) => equal(f, keys))) return { kind: 'fixed' };
  if ([...reserved, ...editing].some((r) => equal(r, keys)) || (!isMac && mods.includes('meta'))) return { kind: 'reserved', free: suggest(keys, l) };
  // A letter alone would fire while somebody types a word.
  if (!mods.some((m) => m !== 'shift') && !/^F\d+$/.test(key) && !(key === '?' && id === 'keys')) return { kind: 'weak' };
  const by = ids.find((x) => x !== id && keysOf(x, l) && equal(keysOf(x, l), keys));
  return by ? { kind: 'taken', by } : null;
}
/** A free combination with the same letter, otherwise with any. */
function suggest(keys: string, l: Pick<Look, 'preset' | 'keys'>): string {
  const key = keys.split('+').at(-1)!.toLowerCase();
  const letters = [...(/^[a-z]$/.test(key) ? [key] : []), ...'ghuybim'];
  const used = ids.map((i) => keysOf(i, l)).filter(Boolean);
  return letters.flatMap((x) => [`alt+${x}`, `alt+shift+${x}`]).find((x) => ![...used, ...reserved, ...editing, ...Object.values(fixed)].some((u) => equal(u, x))) ?? 'alt+shift+g';
}

/** Turns a pressed key into the written form. Null while only Shift, Alt and the like are down. */
export function keysFrom(e: KeyboardEvent): string | null {
  if (['Shift', 'Control', 'Alt', 'Meta', 'AltGraph', 'CapsLock', 'Dead', 'Process', 'Unidentified'].includes(e.key) && !/^(Key|Digit)/.test(e.code)) return null;
  const plain = /^[a-z0-9]$/i.test(e.key) ? e.key.toLowerCase() : /^Key[A-Z]$/.test(e.code) ? e.code.slice(3).toLowerCase() : /^Digit\d$/.test(e.code) ? e.code.slice(5) : e.code === 'Backquote' ? 'Backquote' : e.key === ' ' ? 'Space' : e.key;
  const mods = [(isMac ? e.metaKey : e.ctrlKey) && 'mod', isMac && e.ctrlKey && 'ctrl', !isMac && e.metaKey && 'meta', e.altKey && 'alt', e.shiftKey && plain !== '?' && 'shift'].filter(Boolean);
  return [...mods, plain].join('+');
}
export const hitOf = (e: KeyboardEvent, l: Look = look.get()): CommandId | undefined => ids.find((id) => {
  const k = keysOf(id, l);
  return !!k && matches(e, k);
});
