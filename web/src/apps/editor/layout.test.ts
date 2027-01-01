import { expect, it } from 'vitest';
import * as L from './layout.ts';

const start = L.open(L.open(L.open(L.empty, '/a'), '/b'), '/c');

it('EDT-09-T01: opens beside the active file and shows a file where it is open already', () => {
  expect(start.panes).toEqual([{ tabs: ['/a', '/b', '/c'], on: '/c' }]);
  const l = L.open(L.open(start, '/a'), '/d');
  expect(l.panes[0]).toEqual({ tabs: ['/a', '/d', '/b', '/c'], on: '/d' });
  const two = L.split(l, '/b', false);
  expect(two.panes).toHaveLength(2);
  expect(two.at).toBe(1);
  expect(L.open(two, '/c').at).toBe(0);
  expect(L.open(two, '/b').at).toBe(1);
});
it('EDT-09: at most four parts; an empty one goes away and its neighbour has the keyboard', () => {
  let l = start;
  for (let i = 0; i < 6; i++) l = L.split(l, '/a', true);
  expect(l.panes).toHaveLength(4);
  l = L.close(l, '/a', 3);
  expect(l.panes).toHaveLength(3);
  l = L.close(l, '/a');
  expect(l.panes).toEqual([{ tabs: ['/b', '/c'], on: '/c' }]);
  expect(L.close(L.close(l, '/b'), '/c').panes).toEqual([{ tabs: [], on: null }]);
});
it('EDT-09: a file is carried to another part and to another place', () => {
  const two = L.split(start, '/c', false);
  const l = L.move(two, '/a', 0, 1, '/c');
  expect(l.panes).toEqual([{ tabs: ['/b', '/c'], on: '/c' }, { tabs: ['/a', '/c'], on: '/a' }]);
  expect(L.move(start, '/c', 0, 0, '/a').panes[0]!.tabs).toEqual(['/c', '/a', '/b']);
  expect(L.move(start, '/x', 0, 0)).toBe(start);
  expect(L.join(l).panes).toEqual([{ tabs: ['/b', '/c', '/a'], on: '/a' }]);
});
it('EDT-09: pinned files stand in front and are never closed by themselves', () => {
  const l = L.pin(start, '/c');
  expect(l.panes[0]!.tabs).toEqual(['/c', '/a', '/b']);
  expect(L.spare(L.open(l, '/b'), 1, () => false)).toEqual(['/a']);
  expect(L.spare(L.open(l, '/b'), 1, (p) => p === '/a')).toEqual([]);
  expect(L.spare(start, 2, () => false)).toEqual(['/a']);
  expect(L.pin(l, '/c').pins).toEqual([]);
});
it('EDT-09-T07: whatever the stored window holds, there is a part', () => {
  for (const v of [null, 5, {}, { panes: 'x' }, { panes: [null, { tabs: [1] }] }, { panes: [{ tabs: [] }], at: 7 }]) expect(L.read(v, undefined).panes).toEqual([{ tabs: [], on: null }]);
  expect(L.read(undefined, ['/a', '/b'], '/b').panes).toEqual([{ tabs: ['/a', '/b'], on: '/b' }]);
  const l = L.split(L.pin(start, '/a'), '/b', true);
  expect(L.read(JSON.parse(JSON.stringify(l)))).toEqual(l);
});
