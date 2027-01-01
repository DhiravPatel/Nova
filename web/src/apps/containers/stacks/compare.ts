export interface Line { kind: 'same' | 'gone' | 'new'; text: string }

/** More work than this is not worth a nicer picture. */
const most = 4_000_000;

/** What differs between two texts, line by line. */
export function compare(before: string, after: string): Line[] {
  const a = before.split('\n');
  const b = after.split('\n');
  let head = 0;
  while (head < a.length && head < b.length && a[head] === b[head]) head++;
  let tail = 0;
  while (tail < a.length - head && tail < b.length - head && a[a.length - 1 - tail] === b[b.length - 1 - tail]) tail++;
  const x = a.slice(head, a.length - tail);
  const y = b.slice(head, b.length - tail);
  const out: Line[] = a.slice(0, head).map((text) => ({ kind: 'same', text }));
  if (x.length * y.length > most) {
    out.push(...x.map((text): Line => ({ kind: 'gone', text })), ...y.map((text): Line => ({ kind: 'new', text })));
  } else {
    // The length of the longest common part from each place to the end.
    const w = y.length + 1;
    const len = new Uint32Array((x.length + 1) * w);
    for (let i = x.length - 1; i >= 0; i--) for (let j = y.length - 1; j >= 0; j--) len[i * w + j] = x[i] === y[j] ? len[(i + 1) * w + j + 1]! + 1 : Math.max(len[(i + 1) * w + j]!, len[i * w + j + 1]!);
    for (let i = 0, j = 0; i < x.length || j < y.length;) {
      if (i < x.length && j < y.length && x[i] === y[j]) { out.push({ kind: 'same', text: x[i]! }); i++; j++; }
      else if (i < x.length && (j === y.length || len[(i + 1) * w + j]! >= len[i * w + j + 1]!)) out.push({ kind: 'gone', text: x[i++]! });
      else out.push({ kind: 'new', text: y[j++]! });
    }
  }
  return [...out, ...a.slice(a.length - tail).map((text): Line => ({ kind: 'same', text }))];
}

/** Leaves out long stretches without a difference; `null` stands for them. */
export function near(lines: Line[], around = 3): (Line | null)[] {
  const keep = lines.map(() => false);
  lines.forEach((l, i) => { if (l.kind !== 'same') for (let k = Math.max(0, i - around); k <= Math.min(lines.length - 1, i + around); k++) keep[k] = true; });
  const out: (Line | null)[] = [];
  lines.forEach((l, i) => { if (keep[i]) out.push(l); else if (i === 0 || keep[i - 1]) out.push(null); });
  return out;
}
