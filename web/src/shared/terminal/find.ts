/** Searches the saved output of a screen (TRM-05), from the bottom to the top. */
export interface Cell { getChars(): string; getWidth(): number }
export interface Line { readonly isWrapped: boolean; readonly length: number; translateToString(trimRight?: boolean, from?: number, to?: number): string; getCell(x: number): Cell | undefined }
export interface Lines { readonly length: number; getLine(y: number): Line | undefined }
export interface Hit { row: number; col: number; length: number }
export interface Found { hits: Hit[]; more: boolean; wrong?: boolean }

const MOST = 10_000;
/** A pattern may not keep the page busy, so very long lines are cut. */
const LONGEST = 20_000;

/** Column of a sign, because some signs are two columns wide. */
function column(l: Line, at: number): number {
  let chars = 0;
  for (let x = 0; x < l.length; x++) {
    if (chars >= at) return x;
    const c = l.getCell(x);
    if (c && c.getWidth() > 0) chars += c.getChars().length || 1;
  }
  return l.length;
}

/** Lines that the screen has broken belong together. */
export function whole(b: Lines, y: number): { text: string; first: number; rows: string[] } {
  let first = y;
  while (first > 0 && b.getLine(first)?.isWrapped) first--;
  const rows: string[] = [];
  for (let i = first; i < b.length; i++) {
    const l = b.getLine(i);
    if (!l || (i > first && !l.isWrapped)) break;
    rows.push(l.translateToString(!b.getLine(i + 1)?.isWrapped));
  }
  return { text: rows.join(''), first, rows };
}

/** Where a part of a whole line lies on the screen. */
export function place(b: Lines, w: { first: number; rows: string[] }, from: number, to: number): Hit {
  const at = (n: number, end: boolean) => {
    let row = 0;
    while (row < w.rows.length - 1 && (end ? n > w.rows[row]!.length : n >= w.rows[row]!.length)) n -= w.rows[row++]!.length;
    const l = b.getLine(w.first + row)!;
    return { row: w.first + row, col: /^[\x20-\x7e]*$/.test(w.rows[row]!) ? n : column(l, n), wide: l.length };
  };
  const a = at(from, false);
  const z = at(to, true);
  return { row: a.row, col: a.col, length: (z.row - a.row) * a.wide + z.col - a.col };
}

export function find(b: Lines, what: string, pattern: boolean): Found {
  const out: Found = { hits: [], more: false };
  if (!what) return out;
  let re: RegExp | null = null;
  if (pattern) {
    try {
      re = new RegExp(what, 'giu');
    } catch {
      return { ...out, wrong: true };
    }
  }
  const words = what.toLowerCase();
  for (let y = b.length - 1; y >= 0; y--) {
    while (y > 0 && b.getLine(y)?.isWrapped) y--;
    const first = b.getLine(y);
    if (!first) continue;
    const broken = b.getLine(y + 1)?.isWrapped;
    const w = broken ? whole(b, y) : { text: first.translateToString(true), first: y, rows: [] as string[] };
    if (!broken) w.rows.push(w.text);
    const text = w.text.slice(0, LONGEST);
    const here: Hit[] = [];
    if (re) {
      for (const m of text.matchAll(re)) if (m[0]) here.push(place(b, w, m.index, m.index + m[0].length));
    } else {
      const low = text.toLowerCase();
      for (let i = low.indexOf(words); i >= 0; i = low.indexOf(words, i + words.length)) here.push(place(b, w, i, i + words.length));
    }
    out.hits.push(...here.reverse());
    if (out.hits.length >= MOST) return { hits: out.hits.slice(0, MOST), more: true };
  }
  return out;
}

/** The text between two lines, without the breaks that only the screen has made. */
export function textOf(b: Lines, from: number, to: number): string {
  const out: string[] = [];
  for (let y = Math.max(0, from); y < Math.min(to, b.length); y++) {
    const l = b.getLine(y);
    if (!l) continue;
    const t = l.translateToString(!b.getLine(y + 1)?.isWrapped);
    if (l.isWrapped && out.length) out[out.length - 1] += t;
    else out.push(t);
  }
  while (out.length && !out.at(-1)!.trim()) out.pop();
  return out.join('\n');
}
