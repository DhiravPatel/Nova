import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { Problems, type Problem } from './problems.ts';

beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());
const p = (o: Partial<Problem>): Problem => ({ path: 'a.ts', line: 3, severity: 'error', message: 'x is not defined', source: 'typescript', from: 'helper', ...o });
const now = (s: Problems) => { vi.runAllTimers(); return s.get(); };

it('EDT-07-T03: the same mistake from two tools is one entry with both names', () => {
  const s = new Problems();
  s.put('helper:ts', [p({ code: '2304', endLine: 3, endCol: 9, col: 5 })], 'a.ts');
  s.put('task:1', [p({ code: 'TS2304', source: 'tsc', from: 'task', message: "Cannot find name 'x'." }), p({ line: 9, message: 'other', source: 'tsc', from: 'task', severity: 'warning' })]);
  const l = now(s);
  expect(l.map((x) => [x.line, x.sources.join()])).toEqual([[3, 'typescript,tsc'], [9, 'tsc']]);
});
it('EDT-07: what tools said fades when the file changes, and what was there before is marked', () => {
  const s = new Problems();
  s.put('check', [p({ from: 'check', source: 'eslint' })]);
  expect(now(s)[0]).toMatchObject({ faded: false, before: true });
  s.touch('a.ts');
  expect(now(s)[0]!.faded).toBe(true);
  s.put('check', [p({ from: 'check', source: 'eslint', line: 5 }), p({ from: 'check', source: 'eslint', message: 'new' })]);
  expect(now(s).map((x) => [x.message, x.before, x.faded])).toEqual([['new', false, false], ['x is not defined', true, false]]);
  s.clear('check');
  expect(now(s)).toEqual([]);
});
it('EDT-07: errors stand in front, then files and lines', () => {
  const s = new Problems();
  s.put('check', [p({ path: 'b', severity: 'info' }), p({ path: 'c' }), p({ path: 'a', line: 9 }), p({ path: 'a', line: 1, severity: 'warning' })]);
  expect(now(s).map((x) => x.path + x.line)).toEqual(['a9', 'c3', 'a1', 'b3']);
});
