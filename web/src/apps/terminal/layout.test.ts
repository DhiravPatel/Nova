import { expect, test } from 'vitest';
import { fits, fromSaved, grid, measure, neighbour, parts, readTabs, setRatio, split, toSaved, without, type Pane } from './layout.ts';

const leaf = (s: string): Pane => ({ s, f: `/srv/${s}` });
const four = split(split(split(leaf('a'), 'a', 'right', { s: 'b' }), 'a', 'below', { s: 'c' }), 'b', 'below', { s: 'd' });

test('TRM-02-T01: splits share the room without gaps', () => {
  const { leaves, edges } = measure(four);
  expect(leaves.map((l) => l.id)).toEqual(['a', 'c', 'b', 'd']);
  expect(leaves.reduce((n, l) => n + l.w * l.h, 0)).toBeCloseTo(1);
  expect(edges).toHaveLength(3);
  expect(measure(setRatio(four, 'a', 0.25)).leaves[0]).toMatchObject({ h: 0.25, w: 0.5 });
  expect(neighbour(four, 'a', 'right')).toBe('b');
  expect(neighbour(four, 'c', 'right')).toBe('d');
  expect(neighbour(four, 'c', 'up')).toBe('a');
  expect(neighbour(four, 'a', 'left')).toBeNull();
  expect(parts(without(four, 'a')!).map((p) => p.s)).toEqual(['c', 'b', 'd']);
  expect(without(leaf('a'), 'a')).toBeNull();
  const g = measure(grid(four)).leaves;
  expect(new Set(g.map((l) => `${l.w} ${l.h}`)).size).toBe(1);
});

test('TRM-02-T02: too small for another split', () => {
  expect(fits({ x: 0, y: 0, w: 1, h: 1 }, { width: 340, height: 400 }, 'right')).toBe(false);
  expect(fits({ x: 0, y: 0, w: 1, h: 1 }, { width: 340, height: 400 }, 'below')).toBe(true);
});

test('TRM-02-T05: a damaged layout is repaired or left out', () => {
  expect(readTabs('x')).toEqual([]);
  expect(readTabs([null, { root: { s: '../x' } }, { root: { d: 'left', r: 9, a: { s: 'a' }, b: { s: 'b' } }, on: 'z' }, { root: { s: 'a' } }])).toEqual([
    { id: 'a', on: 'a', root: { d: 'right', r: 0.95, a: { s: 'a' }, b: { s: 'b' } } },
  ]);
});

test('an arrangement keeps folders and starts new shells', async () => {
  const saved = toSaved(four, (id) => `/now/${id}`);
  expect(JSON.stringify(saved)).not.toContain('"s"');
  let n = 0;
  const p = await fromSaved(saved, async (f) => ({ s: `new${++n}`, f }));
  expect(parts(p)).toEqual([{ s: 'new1', f: '/now/a' }, { s: 'new2', f: '/now/c' }, { s: 'new3', f: '/now/b' }, { s: 'new4', f: '/now/d' }]);
});
