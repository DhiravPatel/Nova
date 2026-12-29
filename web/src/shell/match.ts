const plain = (s: string) => s.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase();

/** How well a name fits: 1 equal, 0 not at all. All words must appear; letters in order count a little. */
export function score(query: string, name: string): number {
  const q = plain(query).trim();
  const n = plain(name);
  if (!q || !n) return 0;
  if (n === q) return 1;
  if (n.startsWith(q)) return 0.9;
  const parts = n.split(/[\s,./_:-]+/);
  if (q.split(/\s+/).every((w) => parts.some((p) => p.startsWith(w)))) return 0.75;
  if (n.includes(q)) return 0.6;
  if (q.length < 3) return 0;
  let i = 0;
  for (const c of n) if (c === q[i]) i++;
  return i === q.length ? 0.3 * (q.length / n.length) + 0.1 : 0;
}

/** Changes needed to turn one word into the other; two swapped letters count once. */
export function distance(a: string, b: string): number {
  const d = Array.from({ length: a.length + 1 }, (_, i) => [i, ...Array<number>(b.length).fill(0)]);
  for (let j = 1; j <= b.length; j++) d[0]![j] = j;
  for (let i = 1; i <= a.length; i++) {
    for (let j = 1; j <= b.length; j++) {
      const same = a[i - 1] === b[j - 1] ? 0 : 1;
      d[i]![j] = Math.min(d[i - 1]![j]! + 1, d[i]![j - 1]! + 1, d[i - 1]![j - 1]! + same);
      if (i > 1 && j > 1 && a[i - 1] === b[j - 2] && a[i - 2] === b[j - 1]) d[i]![j] = Math.min(d[i]![j]!, d[i - 2]![j - 2]! + 1);
    }
  }
  return d[a.length]![b.length]!;
}

/** The closest name for a mistyped word. */
export function near(word: string, names: string[]): string | undefined {
  const w = plain(word);
  let best: string | undefined;
  let least = Math.max(1, Math.floor(w.length / 3)) + 1;
  for (const n of names) {
    const x = distance(w, plain(n));
    if (x < least) {
      least = x;
      best = n;
    }
  }
  return best;
}
