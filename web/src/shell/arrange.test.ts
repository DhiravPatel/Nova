import { describe, expect, it } from 'vitest';
import { arrange, cellOf, edgesOf, fitting, freeCell, full, gridCells, modeOf, moveEdge, readCell, target, type Mode, type Tile } from './arrange.ts';

const room = { w: 1400, h: 800 };
const t = (id: string, mode: Mode, w = 320, h = 200): Tile => ({ id, cell: cellOf({ mode })!, min: { w, h } });

describe('DSK-02', () => {
  it('T01: halves and quarters with a gap between them, none at the edge', () => {
    const r = arrange([t('a', 'left'), t('b', 'tr'), t('c', 'br')], room, 8);
    expect(r.get('a')).toEqual({ x: 0, y: 0, w: 696, h: 800 });
    expect(r.get('b')).toEqual({ x: 704, y: 0, w: 696, h: 396 });
    expect(r.get('c')).toEqual({ x: 704, y: 404, w: 696, h: 396 });
    expect(arrange([t('a', 'max')], room, 24).get('a')).toEqual({ x: 0, y: 0, w: 1400, h: 800 });
  });
  it('T04: a smallest size shifts the neighbours', () => {
    const r = arrange([t('a', 'left3', 640), t('b', 'mid3'), t('c', 'right3')], room, 0);
    expect(r.get('a')!.w).toBe(640);
    expect(r.get('b')!.x).toBe(640);
    expect(r.get('b')!.w).toBeGreaterThanOrEqual(320);
    expect(r.get('c')!.x + r.get('c')!.w).toBe(1400);
  });
  it('T03: a turned screen gets the nearest arrangement that fits, and the old one comes back', () => {
    const l = [t('a', 'left', 600), t('b', 'right', 600)];
    const r = arrange(l, { w: 800, h: 1400 }, 8);
    expect(r.get('a')).toEqual({ x: 0, y: 0, w: 800, h: 696 });
    expect(r.get('b')).toEqual({ x: 0, y: 704, w: 800, h: 696 });
    expect(arrange(l, room, 8).get('b')).toEqual({ x: 704, y: 0, w: 696, h: 800 });
    // Nothing fits at all: nobody is smaller than useful or outside.
    for (const b of arrange([t('a', 'left', 600, 500), t('b', 'right', 600, 500)], { w: 700, h: 600 }, 8).values()) {
      expect(b.w).toBeGreaterThanOrEqual(600);
      expect(b.x + b.w).toBeLessThanOrEqual(700);
    }
  });
  it('T02 and E1: takes the smallest area that is large enough', () => {
    expect(fitting(cellOf({ mode: 'tl' })!, { w: 640, h: 500 }, room)).toEqual(cellOf({ mode: 'left' }));
    expect(fitting(cellOf({ mode: 'tl' })!, { w: 900, h: 300 }, room)).toEqual({ x: 0, y: 0, w: 1, h: 0.5 });
    expect(fitting(cellOf({ mode: 'tl' })!, { w: 2000, h: 300 }, room)).toEqual(full);
    expect(fitting(cellOf({ mode: 'right' })!, { w: 300, h: 300 }, room)).toEqual(cellOf({ mode: 'right' }));
  });
  it('T01: a shared edge moves both sides, never below the smallest size', () => {
    const l = [t('a', 'left'), t('b', 'tr'), t('c', 'br')];
    const x = edgesOf(l).find((e) => e.axis === 'x')!;
    expect([x.before, x.after]).toEqual([['a'], ['b', 'c']]);
    const m = moveEdge(l, x, 0.7, room);
    expect(m.get('a')!.w).toBeCloseTo(0.7);
    expect(m.get('c')!.x).toBeCloseTo(0.7);
    expect(moveEdge(l, x, 0.99, room).get('b')!.w * room.w).toBeCloseTo(320);
    expect(moveEdge(l, x, -5, room).get('a')!.w * room.w).toBeCloseTo(320);
    expect(edgesOf([t('a', 'left')])).toEqual([]);
  });
  it('T01: offers the remaining space', () => {
    expect(freeCell([cellOf({ mode: 'left' })!])).toEqual(cellOf({ mode: 'right' }));
    expect(modeOf(freeCell([cellOf({ mode: 'left3' })!])!).mode).toBe('right6');
    expect(modeOf(freeCell([cellOf({ mode: 'left' })!, cellOf({ mode: 'tr' })!])!).mode).toBe('br');
    expect(freeCell([cellOf({ mode: 'left' })!, cellOf({ mode: 'right' })!])).toBeNull();
    expect(freeCell([full])).toBeNull();
  });
  it('T01: edges and corners stand for the chosen arrangement', () => {
    const g = { cols: 3, rows: 2 };
    const m = (x: number, y: number, kind: Parameters<typeof target>[2], shift = false) => { const c = target({ x, y }, room, kind, g, shift); return c && modeOf(c); };
    expect(m(2, 400, 'halves')?.mode).toBe('left');
    expect(m(2, 20, 'halves')?.mode).toBe('tl');
    expect(m(1399, 400, 'thirds')?.mode).toBe('right3');
    expect(m(700, 799, 'thirds')?.mode).toBe('mid3');
    expect(m(2, 400, 'main')?.mode).toBe('left6');
    expect(m(1399, 700, 'quarters')?.mode).toBe('br');
    expect(m(700, 2, 'halves')?.mode).toBe('max');
    expect(m(700, 400, 'halves')).toBeNull();
    expect(m(700, 100, 'halves', true)?.cell).toEqual(gridCells(g)[1]);
  });
  it('T05: refuses damaged cells', () => {
    for (const bad of [null, 5, {}, { x: 0, y: 0, w: 2, h: 1 }, { x: 0.9, y: 0, w: 0.5, h: 1 }, { x: 0, y: 0, w: 0, h: 1 }, { x: NaN, y: 0, w: 1, h: 1 }]) expect(readCell(bad)).toBeNull();
    expect(readCell({ x: 0, y: 0, w: 0.4, h: 1, more: 1 })).toEqual({ x: 0, y: 0, w: 0.4, h: 1 });
  });
});
