import type { Arrangement } from '@/sdk/look.ts';

/** A part of the area for windows, as shares of its width and height. */
export interface Cell { x: number; y: number; w: number; h: number }
export type Mode = 'free' | 'max' | 'left' | 'left3' | 'left6' | 'mid3' | 'right' | 'right3' | 'right6' | 'tl' | 'tr' | 'bl' | 'br' | 'cell';
export const modes: Mode[] = ['free', 'max', 'left', 'left3', 'left6', 'mid3', 'right', 'right3', 'right6', 'tl', 'tr', 'bl', 'br', 'cell'];
export interface Box { x: number; y: number; w: number; h: number }
export interface Size { w: number; h: number }

const T = 1 / 3;
export const full: Cell = { x: 0, y: 0, w: 1, h: 1 };
const cells: Record<Exclude<Mode, 'free' | 'cell'>, Cell> = {
  max: full, left: { x: 0, y: 0, w: 0.5, h: 1 }, right: { x: 0.5, y: 0, w: 0.5, h: 1 },
  left3: { x: 0, y: 0, w: T, h: 1 }, left6: { x: 0, y: 0, w: 2 * T, h: 1 }, mid3: { x: T, y: 0, w: T, h: 1 }, right3: { x: 2 * T, y: 0, w: T, h: 1 }, right6: { x: T, y: 0, w: 2 * T, h: 1 },
  tl: { x: 0, y: 0, w: 0.5, h: 0.5 }, tr: { x: 0.5, y: 0, w: 0.5, h: 0.5 }, bl: { x: 0, y: 0.5, w: 0.5, h: 0.5 }, br: { x: 0.5, y: 0.5, w: 0.5, h: 0.5 },
};
/** The share of the area that a window takes; null if it lies freely. */
export const cellOf = (w: { mode: Mode; cell?: Cell }): Cell | null => (w.mode === 'free' ? null : w.mode === 'cell' ? (w.cell ?? null) : cells[w.mode]);
const near = (a: number, b: number) => Math.abs(a - b) < 0.004;
const same = (a: Cell, b: Cell) => near(a.x, b.x) && near(a.y, b.y) && near(a.w, b.w) && near(a.h, b.h);
/** The plain name of a cell if it has one, so that shortcuts go on from there. */
export function modeOf(c: Cell): { mode: Mode; cell?: Cell } {
  const m = (Object.keys(cells) as (keyof typeof cells)[]).find((k) => same(cells[k], c));
  return m ? { mode: m } : { mode: 'cell', cell: c };
}
const inside = (v: unknown): v is number => typeof v === 'number' && Number.isFinite(v) && v >= 0 && v <= 1;
export function readCell(v: unknown): Cell | null {
  const c = v as Cell | null;
  return c && typeof c === 'object' && inside(c.x) && inside(c.y) && inside(c.w) && inside(c.h) && c.w >= 0.05 && c.h >= 0.05 && c.x + c.w <= 1.001 && c.y + c.h <= 1.001 ? { x: c.x, y: c.y, w: c.w, h: c.h } : null;
}

export interface Tile { id: string; cell: Cell; min: Size }

/** Distinct places of edges between 0 and 1. */
function cuts(tiles: Tile[], axis: 'x' | 'y'): number[] {
  const all = tiles.flatMap(({ cell: c }) => (axis === 'x' ? [c.x, c.x + c.w] : [c.y, c.y + c.h])).concat(0, 1).sort((a, b) => a - b);
  return all.filter((v, i) => i === 0 || !near(v, all[i - 1]!));
}
const at = (list: number[], v: number) => list.findIndex((x) => near(x, v));

/** Moves the edges so that everybody gets the smallest useful size. Null if there is no room for that. */
function solve(tiles: Tile[], axis: 'x' | 'y', room: number): { list: number[]; px: number[] } | null {
  const list = cuts(tiles, axis);
  const px = list.map((v) => v * room);
  const need = tiles.map((t) => (axis === 'x' ? [at(list, t.cell.x), at(list, t.cell.x + t.cell.w), t.min.w] : [at(list, t.cell.y), at(list, t.cell.y + t.cell.h), t.min.h]) as [number, number, number]);
  for (let j = 1; j < px.length; j++) for (const [a, b, min] of need) if (b === j) px[j] = Math.max(px[j]!, px[a]! + min);
  if (px.at(-1)! > room + 0.5) {
    px[px.length - 1] = room;
    for (let i = px.length - 2; i >= 0; i--) {
      for (const [a, b, min] of need) if (a === i) px[i] = Math.min(px[i]!, px[b]! - min);
    }
    if (px[0]! < -0.5) return null;
    px[0] = 0;
  }
  return { list, px };
}
const turned = (t: Tile): Tile => ({ ...t, cell: { x: t.cell.y, y: t.cell.x, w: t.cell.h, h: t.cell.w } });

/** Where windows that share the screen are drawn. Proportions are stored, pixels are not, so another screen gets the nearest arrangement that fits. */
export function arrange(tiles: Tile[], room: Size, gap: number): Map<string, Box> {
  const half = gap / 2;
  // The gap belongs to the window on each side of it.
  const wide = tiles.map((t) => ({ ...t, min: { w: t.min.w + inner(t.cell.x, t.cell.w) * half, h: t.min.h + inner(t.cell.y, t.cell.h) * half } }));
  let now = wide;
  let x = solve(now, 'x', room.w);
  let y = solve(now, 'y', room.h);
  if (!x || !y) {
    const t = wide.map(turned);
    const tx = solve(t, 'x', room.w);
    const ty = solve(t, 'y', room.h);
    if (tx && ty) [now, x, y] = [t, tx, ty];
  }
  const out = new Map<string, Box>();
  for (const t of now) {
    const c = t.cell;
    const edge = (s: typeof x, list: number, size: number) => Math.round(s ? s.px[at(s.list, list)]! : list * size);
    let l = edge(x, c.x, room.w);
    let r = edge(x, c.x + c.w, room.w);
    let o = edge(y, c.y, room.h);
    let u = edge(y, c.y + c.h, room.h);
    if (c.x > 0.004) l += half;
    if (c.x + c.w < 0.996) r -= half;
    if (c.y > 0.004) o += half;
    if (c.y + c.h < 0.996) u -= half;
    // No room for all: each one keeps its smallest size and lies over its neighbours.
    const w = Math.min(room.w, Math.max(r - l, x ? 0 : t.min.w));
    const h = Math.min(room.h, Math.max(u - o, y ? 0 : t.min.h));
    out.set(t.id, { x: Math.round(Math.min(l, room.w - w)), y: Math.round(Math.min(o, room.h - h)), w: Math.round(w), h: Math.round(h) });
  }
  return out;
}
const inner = (from: number, size: number) => (from > 0.004 ? 1 : 0) + (from + size < 0.996 ? 1 : 0);

/** The smallest area that is large enough for an application, if the wanted one is not (DSK-02-E1). */
export function fitting(cell: Cell, min: Size, room: Size): Cell {
  const ok = (c: Cell) => c.w * room.w >= min.w - 1 && c.h * room.h >= min.h - 1;
  if (ok(cell)) return cell;
  const holds = (c: Cell) => c.x <= cell.x + 0.004 && c.y <= cell.y + 0.004 && c.x + c.w >= cell.x + cell.w - 0.004 && c.y + c.h >= cell.y + cell.h - 0.004;
  const more = [...Object.values(cells), { x: 0, y: 0, w: 1, h: 0.5 }, { x: 0, y: 0.5, w: 1, h: 0.5 }];
  return more.filter((c) => holds(c) && ok(c)).sort((a, b) => a.w * a.h - b.w * b.h)[0] ?? full;
}

// ---- Shared edges ------------------------------------------------------------

export interface Edge { key: string; axis: 'x' | 'y'; at: number; from: number; to: number; before: string[]; after: string[] }
/** Edges with windows on both sides. Moving one moves everything that touches it. */
export function edgesOf(tiles: Tile[]): Edge[] {
  return (['x', 'y'] as const).flatMap((axis) => cuts(tiles, axis).slice(1, -1).flatMap((v): Edge[] => {
    const start = (c: Cell) => (axis === 'x' ? c.x : c.y);
    const size = (c: Cell) => (axis === 'x' ? c.w : c.h);
    const before = tiles.filter((t) => near(start(t.cell) + size(t.cell), v));
    const after = tiles.filter((t) => near(start(t.cell), v));
    if (!before.length || !after.length) return [];
    const spans = [...before, ...after].map(({ cell: c }) => (axis === 'x' ? [c.y, c.y + c.h] : [c.x, c.x + c.w]) as [number, number]);
    return [{ key: `${axis}${Math.round(v * 1000)}`, axis, at: v, from: Math.min(...spans.map((s) => s[0])), to: Math.max(...spans.map((s) => s[1])), before: before.map((t) => t.id), after: after.map((t) => t.id) }];
  }));
}
/** The cells after an edge was moved, as far as the smallest sizes allow. */
export function moveEdge(tiles: Tile[], e: Edge, to: number, room: Size): Map<string, Cell> {
  const size = e.axis === 'x' ? room.w : room.h;
  const share = (t: Tile) => Math.max(0.05, (e.axis === 'x' ? t.min.w : t.min.h) / size);
  const start = (c: Cell) => (e.axis === 'x' ? c.x : c.y);
  const length = (c: Cell) => (e.axis === 'x' ? c.w : c.h);
  const before = tiles.filter((t) => e.before.includes(t.id));
  const after = tiles.filter((t) => e.after.includes(t.id));
  const low = Math.max(...before.map((t) => start(t.cell) + share(t)));
  const high = Math.min(...after.map((t) => start(t.cell) + length(t.cell) - share(t)));
  const v = low > high ? e.at : Math.max(low, Math.min(high, to));
  const set = (c: Cell, from: number, until: number): Cell => (e.axis === 'x' ? { ...c, x: from, w: until - from } : { ...c, y: from, h: until - from });
  return new Map([...before.map((t) => [t.id, set(t.cell, start(t.cell), v)] as const), ...after.map((t) => [t.id, set(t.cell, v, start(t.cell) + length(t.cell))] as const)]);
}

// ---- What is offered ---------------------------------------------------------

export const gridCells = (g: { cols: number; rows: number }): Cell[] =>
  Array.from({ length: g.cols * g.rows }, (_, i) => ({ x: (i % g.cols) / g.cols, y: Math.floor(i / g.cols) / g.rows, w: 1 / g.cols, h: 1 / g.rows }));

/** The first empty part beside the windows that share the screen. */
export function freeCell(taken: Cell[]): Cell | null {
  const tiles = taken.map((cell, i) => ({ id: String(i), cell, min: { w: 0, h: 0 } }));
  const xs = cuts(tiles, 'x');
  const ys = cuts(tiles, 'y');
  for (let j = 0; j < ys.length - 1; j++) for (let i = 0; i < xs.length - 1; i++) {
    const c = { x: xs[i]!, y: ys[j]!, w: xs[i + 1]! - xs[i]!, h: ys[j + 1]! - ys[j]! };
    const mx = c.x + c.w / 2;
    const my = c.y + c.h / 2;
    if (c.w >= 0.15 && c.h >= 0.15 && !taken.some((t) => mx > t.x && mx < t.x + t.w && my > t.y && my < t.y + t.h)) return c;
  }
  return null;
}

/** What the edge below the pointer stands for. With Shift, or an own grid, the cells of the grid count everywhere. */
export function target(p: { x: number; y: number }, room: Size, kind: Arrangement, grid: { cols: number; rows: number }, shift: boolean): Cell | null {
  const px = p.x / room.w;
  const py = p.y / room.h;
  const [l, r, t, b] = [p.x < 8, p.x > room.w - 8, p.y < 6, p.y > room.h - 8];
  const cell = () => gridCells(grid).find((c) => px >= c.x && px <= c.x + c.w && py >= c.y && py <= c.y + c.h) ?? null;
  if (shift) return cell();
  if (!l && !r && !t && !b) return null;
  if (kind === 'own') return t && px > 0.35 && px < 0.65 ? full : cell();
  if (l || r) {
    // The offers depend on the screen: a quarter of a small one helps nobody.
    if (room.w >= 900 && room.h >= 500 && (kind === 'quarters' ? true : py < 0.15 || py > 0.85)) return cells[`${py < 0.5 ? 't' : 'b'}${l ? 'l' : 'r'}`];
    return cells[kind === 'thirds' ? (l ? 'left3' : 'right3') : kind === 'main' ? (l ? 'left6' : 'right3') : l ? 'left' : 'right'];
  }
  if (t) return full;
  return kind === 'thirds' ? cells[px < T ? 'left3' : px > 2 * T ? 'right3' : 'mid3'] : null;
}
