/** What a text would really do when it is pasted into a shell (TRM-06). */
export type Ask = 'several-lines' | 'always' | 'never';
export const PASTE_MAX = 1 << 20;

export interface Mark {
  text: string;
  /** hidden: cannot be seen. control: does something instead of being shown. risk: words worth a second look. */
  kind: 'text' | 'hidden' | 'control' | 'risk';
  /** For hidden and control: the number, for example U+200B. For risk: which one. */
  name?: string;
}
export interface PasteCheck {
  lines: number;
  hidden: number;
  /** Control characters besides line ends and tabs. */
  controls: number;
  risks: Risk[];
  /** Ends with a line break, so the last command runs at once. */
  runs: boolean;
}
export type Risk = 'admin' | 'delete' | 'disk' | 'download' | 'open' | 'off';

// Characters without a picture, marks that change the direction, and blanks that only look like a space.
const hidden = /[\u00ad\u034f\u061c\u115f\u1160\u17b4\u17b5\u180b-\u180f\u200b-\u200f\u202a-\u202e\u2060-\u206f\u3164\ufe00-\ufe0e\ufeff\uffa0\ufff9-\ufffb]|[\u00a0\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]|\udb40[\udc00-\udfff]/u;
const hiddenAll = new RegExp(hidden.source.replace('\\udb40[\\udc00-\\udfff]', '[\\u{e0000}-\\u{e0fff}]'), 'gu');
const control = /[\u0000-\u0008\u000b-\u001f\u007f-\u009f]/g;

const risks: [Risk, RegExp][] = [
  ['admin', /(?<![\w/.-])(?:sudo|su|doas|pkexec|run0)(?![\w.-])/g],
  ['delete', /(?<![\w/.-])(?:rm\s+(?:-\S+\s+)*-\w*[rRf]\w*|shred|find\s[^\n|;]*-delete|git\s+clean\s+-\w*f\w*)/g],
  ['disk', /(?<![\w/.-])(?:mkfs(?:\.\w+)?|wipefs|fdisk|parted|dd\s[^\n|;]*\bof=\S+)|>\s*\/dev\/(?:sd|nvme|vd|hd|mmcblk)\w*/g],
  ['download', /(?<![\w/.-])(?:curl|wget)\b[^\n;]*\|\s*(?:\w+\s+)*(?:ba|z|da|k|fi)?sh\b|(?:ba|z|da)?sh\s+(?:-c\s+["']?\$|<)\(\s*(?:curl|wget)\b[^\n)]*\)/g],
  ['open', /(?<![\w/.-])chmod\s+(?:-\S+\s+)*(?:0?777|a\+rwx|[ugo]*\+s|[246]\d{3})\b/g],
  ['off', /(?<![\w/.-])(?:shutdown|reboot|poweroff|halt|systemctl\s+(?:stop|disable|mask|poweroff|reboot))\b/g],
];

/** Line ends as one character, as they arrive in the end. */
export const unify = (s: string): string => s.replace(/\r\n?/g, '\n');

export function checkPaste(raw: string): PasteCheck {
  const s = unify(raw);
  const found = risks.filter(([, r]) => new RegExp(r.source, r.flags).test(s)).map(([k]) => k);
  return {
    lines: s === '' ? 0 : s.replace(/\n$/, '').split('\n').length,
    hidden: [...s.matchAll(hiddenAll)].length,
    controls: [...s.matchAll(control)].length,
    risks: found,
    runs: s.endsWith('\n'),
  };
}

export function mustAsk(c: PasteCheck, ask: Ask, bracketed: boolean): boolean {
  if (ask === 'never') return false;
  if (ask === 'always' || c.hidden || c.controls) return true;
  // A program that understands pasted text as a block does not run its lines. Shells do as well,
  // but the person cannot see which of them does; so only one line passes without a look.
  return c.lines > 1 || (c.runs && !bracketed);
}

/** The text in pieces, so that everything unusual can be drawn differently. */
export function marks(raw: string): Mark[] {
  const s = unify(raw);
  const at: { from: number; to: number; m: Mark }[] = [];
  const name = (c: string) => `U+${c.codePointAt(0)!.toString(16).toUpperCase().padStart(4, '0')}`;
  for (const m of s.matchAll(hiddenAll)) at.push({ from: m.index, to: m.index + m[0].length, m: { text: m[0], kind: 'hidden', name: name(m[0]) } });
  for (const m of s.matchAll(control)) at.push({ from: m.index, to: m.index + m[0].length, m: { text: m[0], kind: 'control', name: name(m[0]) } });
  for (const [k, r] of risks) for (const m of s.matchAll(r)) at.push({ from: m.index, to: m.index + m[0].length, m: { text: m[0], kind: 'risk', name: k } });
  at.sort((a, b) => a.from - b.from || (a.m.kind === 'risk' ? 1 : -1));
  const out: Mark[] = [];
  let pos = 0;
  for (const { from, to, m } of at) {
    if (from < pos) continue; // inside of something that is marked already
    // A hidden character inside of a risky word stays visible.
    const inner = m.kind === 'risk' ? at.find((x) => x.m.kind !== 'risk' && x.from >= from && x.from < to) : undefined;
    const end = inner ? inner.from : to;
    if (from > pos) out.push({ text: s.slice(pos, from), kind: 'text' });
    if (end > from) out.push({ ...m, text: s.slice(from, end) });
    pos = end;
  }
  if (pos < s.length) out.push({ text: s.slice(pos), kind: 'text' });
  return out;
}

/** Without characters that cannot be seen. Unusual blanks become normal ones. */
export const clean = (raw: string): string =>
  unify(raw).replace(hiddenAll, (c) => (/[\u00a0\u2000-\u200a\u202f\u205f\u3000]/.test(c) ? ' ' : /[\u2028\u2029]/.test(c) ? '\n' : '')).replace(control, '');

/** What is sent to the shell. The end mark of a block inside the text would end the block early. */
export function toInput(raw: string, bracketed: boolean): string {
  const s = unify(raw).replace(/\n/g, '\r');
  return bracketed ? `\x1b[200~${s.replace(/\x1b\[20[01]~/g, '').replace(/\x1b/g, '')}\x1b[201~` : s;
}
