import type { Line } from './types.ts';

export interface Word { text: string; on: boolean }

/** Marks what differs within lines that replace each other: the equal beginning and end stay plain. */
export function marks(lines: readonly Line[]): Map<number, Word[]> {
  const out = new Map<number, Word[]>();
  for (let i = 0; i < lines.length; ) {
    if (lines[i]!.k !== '-') { i++; continue; }
    let mid = i;
    while (lines[mid]?.k === '-') mid++;
    let end = mid;
    while (lines[end]?.k === '+') end++;
    // Only blocks of the same height are pairs; others are new text.
    if (end - mid === mid - i) {
      for (let k = 0; k < mid - i; k++) {
        const a = [...lines[i + k]!.t.slice(0, 2000)], b = [...lines[mid + k]!.t.slice(0, 2000)];
        const most = Math.min(a.length, b.length);
        let from = 0, to = 0;
        while (from < most && a[from] === b[from]) from++;
        while (to < most - from && a.at(-1 - to) === b.at(-1 - to)) to++;
        if (from + to < most / 3) continue; // too different to be a change of the same line
        const cut = (chars: string[], whole: string): Word[] => {
          const head = chars.slice(0, from).join(''), body = chars.slice(from, chars.length - to).join('');
          return [{ text: head, on: false }, { text: body, on: true }, { text: whole.slice(head.length + body.length), on: false }].filter((w) => w.text);
        };
        out.set(i + k, cut(a, lines[i + k]!.t));
        out.set(mid + k, cut(b, lines[mid + k]!.t));
      }
    }
    i = Math.max(end, i + 1);
  }
  return out;
}
