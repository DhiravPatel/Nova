import { ansi, type Span } from './ansi.ts';

/** One line as the server sends it. `n` grows with every line. */
export interface StepLine { n: number; step: string; at: string; bad?: boolean; text: string }
export interface KeptLine { n: number; at: string; bad: boolean; text: string; spans: Span[] }

interface Block {
  lines: KeptLine[];
  /** Places in `lines` that match the searched words; null if all are shown. */
  shown: number[] | null;
  /** Row at which each shown line begins, and one more entry with the end. */
  tops: number[];
  dropped: number;
}

/** So many lines are kept in the browser; the oldest go first. The whole log can always be saved. */
export const MOST_LINES = 300_000;
/** Longer lines are cut in the view, not in the saved log. */
const LONGEST = 8000;
const wide = /[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60\uffe0-\uffe6]|\p{Extended_Pictographic}/u;
const plain = /^[\x20-\x7e]*$/;

/** Where each row of a line begins if a row holds `cols` signs; 0: never wrapped. */
export function wraps(text: string, cols: number): number[] {
  if (!cols || text.length * 2 <= cols) return [0];
  const out = [0];
  if (plain.test(text)) {
    for (let i = cols; i < text.length; i += cols) out.push(i);
    return out;
  }
  let used = 0;
  let at = 0;
  for (const sign of text) {
    const w = wide.test(sign) ? 2 : /\p{M}|\u200d/u.test(sign) ? 0 : 1;
    if (used + w > cols && used) {
      out.push(at);
      used = 0;
    }
    used += w;
    at += sign.length;
  }
  return out;
}

/**
 * The lines of a log, by step. Adding a line costs the same however long the
 * log is, and listeners hear about many of them at once.
 */
export class StepLines {
  version = 0;
  total = 0;
  longest = 0;
  private blocks = new Map<string, Block>();
  private cols = 0;
  private words = '';
  private listeners = new Set<() => void>();
  private due: ReturnType<typeof setTimeout> | undefined;

  subscribe = (fn: () => void) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
      if (!this.listeners.size) {
        clearTimeout(this.due);
        this.due = undefined;
      }
    };
  };
  private changed() {
    this.version++;
    if (this.listeners.size) this.due ??= setTimeout(() => {
      this.due = undefined;
      this.listeners.forEach((f) => f());
    }, 80);
  }
  private block(step: string): Block {
    let b = this.blocks.get(step);
    if (!b) this.blocks.set(step, (b = { lines: [], shown: this.words ? [] : null, tops: [0], dropped: 0 }));
    return b;
  }
  private put(b: Block, i: number) {
    const l = b.lines[i]!;
    if (b.shown) {
      if (!l.text.toLowerCase().includes(this.words)) return;
      b.shown.push(i);
    }
    b.tops.push(b.tops.at(-1)! + (this.cols && l.text.length * 2 > this.cols ? wraps(l.text, this.cols).length : 1));
  }
  private rebuild(b: Block) {
    b.shown = this.words ? [] : null;
    b.tops = [0];
    for (let i = 0; i < b.lines.length; i++) this.put(b, i);
  }

  /** A line that is already there is left out, so a repeated message does no harm. */
  add(list: readonly StepLine[]) {
    for (const l of list) {
      const b = this.block(l.step);
      if (l.n <= (b.lines.at(-1)?.n ?? -Infinity)) continue;
      const { text, spans } = ansi(l.text);
      b.lines.push({ n: l.n, at: l.at, bad: !!l.bad, text: text.length > LONGEST ? `${text.slice(0, LONGEST)}…` : text, spans });
      this.longest = Math.max(this.longest, Math.min(text.length, LONGEST));
      this.total++;
      this.put(b, b.lines.length - 1);
    }
    if (this.total > MOST_LINES * 1.1) this.drop();
    if (list.length) this.changed();
  }
  private drop() {
    while (this.total > MOST_LINES) {
      const b = [...this.blocks.values()].reduce((x, y) => (y.lines.length > x.lines.length ? y : x));
      const n = Math.min(this.total - MOST_LINES, b.lines.length);
      b.lines.splice(0, n);
      b.dropped += n;
      this.total -= n;
      this.rebuild(b);
    }
  }
  clear(step?: string) {
    if (step === undefined) this.blocks.clear();
    else this.blocks.delete(step);
    this.total = [...this.blocks.values()].reduce((s, b) => s + b.lines.length, 0);
    this.changed();
  }
  /** How many signs fit into a row, and the words that a line must contain. What is left out stays as it is. */
  layout(o: { cols?: number; words?: string }) {
    const cols = o.cols ?? this.cols;
    const words = o.words?.trim().toLowerCase() ?? this.words;
    if (cols === this.cols && words === this.words) return;
    this.cols = cols;
    this.words = words;
    this.blocks.forEach((b) => this.rebuild(b));
    this.version++;
  }

  count = (step: string) => this.blocks.get(step)?.lines.length ?? 0;
  matches = (step: string) => (this.blocks.get(step)?.tops.length ?? 1) - 1;
  dropped = (step: string) => this.blocks.get(step)?.dropped ?? 0;
  rows = (step: string) => this.blocks.get(step)?.tops.at(-1) ?? 0;
  /** Calls fn for every line that touches the rows from..to. */
  visit(step: string, from: number, to: number, fn: (l: KeptLine, row: number) => void) {
    const b = this.blocks.get(step);
    if (!b) return;
    let lo = 0;
    let hi = b.tops.length - 2;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (b.tops[mid]! <= from) lo = mid;
      else hi = mid - 1;
    }
    for (let i = lo; i < b.tops.length - 1 && b.tops[i]! < to; i++) fn(b.lines[b.shown ? b.shown[i]! : i]!, b.tops[i]!);
  }
  /** Row of the line with this number, or -1. */
  rowOf(step: string, n: number): number {
    const b = this.blocks.get(step);
    if (!b) return -1;
    const at = b.shown ? b.shown.findIndex((i) => b.lines[i]!.n === n) : b.lines.findIndex((l) => l.n === n);
    return at < 0 ? -1 : b.tops[at]!;
  }
  /** The shown lines of these steps as plain text. */
  text(steps: readonly { id: string; title: string }[], time?: (at: string) => string): string {
    return steps.flatMap(({ id, title }) => {
      const b = this.blocks.get(id);
      const l = b ? (b.shown ? b.shown.map((i) => b.lines[i]!) : b.lines) : [];
      return l.length ? [`# ${title}`, ...l.map((x) => (time ? `${time(x.at)} ${x.text}` : x.text))] : [];
    }).join('\n');
  }
}
