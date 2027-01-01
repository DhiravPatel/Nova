import { displayLine } from '@/shared/names';

/** A part of a line with its look, as class names of the theme. */
export interface Span { from: number; to: number; look: string }

// Escape sequences of terminals. Only colours are kept; nothing else has an effect.
const escapes = /\x1b(?:\[([0-?]*)[ -/]*([@-~])|\][^\x07\x1b]*(?:\x07|\x1b\\)?|[PX^_][^\x1b]*(?:\x1b\\)?|[ -/]*[0-Z\\`-~])|\u009b[0-?]*[ -/]*[@-~]/g;
const colours = ['text-soft', 'text-danger', 'text-success', 'text-warning', 'text-info', 'text-accent', 'text-info', 'text-ink'];

function apply(codes: string, now: { colour: string; weight: string }) {
  const l = codes.split(/[;:]/).map(Number);
  for (let i = 0; i < l.length; i++) {
    const n = l[i]!;
    if (n === 0) now.colour = now.weight = '';
    else if (n === 1) now.weight = 'font-semibold';
    else if (n === 22) now.weight = '';
    else if (n === 39) now.colour = '';
    else if (n >= 30 && n <= 37) now.colour = colours[n - 30]!;
    else if (n >= 90 && n <= 97) now.colour = n === 90 ? 'text-soft' : colours[n - 90]!;
    else if (n === 38 || n === 48) {
      const small = l[i + 2] ?? 99;
      if (n === 38 && l[i + 1] === 5 && small < 16) now.colour = colours[small % 8]!;
      i += l[i + 1] === 5 ? 2 : 4;
    }
  }
}

/** Output of a program as text that is safe to show: control characters become signs, marks that change the direction are visible, colours are taken from the theme. */
export function ansi(raw: string): { text: string; spans: Span[] } {
  // A progress bar writes over itself; only its last state counts.
  let line = raw.replace(/[\r\n]+$/, '');
  if (line.includes('\r')) line = line.slice(line.lastIndexOf('\r') + 1);
  if (/^[\x20-\x7e]*$/.test(line)) return { text: line, spans: [] };
  const spans: Span[] = [];
  const now = { colour: '', weight: '' };
  let text = '';
  const add = (part: string) => {
    if (!part) return;
    const from = text.length;
    displayLine(part).split('\t').forEach((p, i) => { if (i) text += ' '.repeat(8 - (text.length % 8)); text += p; });
    const look = [now.colour, now.weight].filter(Boolean).join(' ');
    if (look) spans.push({ from, to: text.length, look });
  };
  let at = 0;
  for (const m of line.matchAll(escapes)) {
    add(line.slice(at, m.index));
    at = m.index + m[0].length;
    if (m[2] === 'm' && /^[\d;:]*$/.test(m[1]!)) apply(m[1]!, now);
  }
  add(line.slice(at));
  return { text, spans };
}
