import type { Look } from './engine.ts';

/** The three looks of the desktop, for people who want another one in the editor (EDT-15). The same values as in styles/index.css. */
const names = ['panel', 'raised', 'sunken', 'hover', 'line', 'edge', 'ink', 'soft', 'accent', 'tint', 'success', 'warning', 'danger', 'info'] as const;
const values: Record<'light' | 'dark' | 'contrast', string> = {
  light: '#fbfcfd #ffffff #eff2f6 #e6ebf1 #d2d9e2 #7d8b9d #17202c #4d5b6c #2347b5 #dfe7fb #17693a #855000 #b3261e #0b637e',
  dark: '#141c27 #1b2532 #0f1620 #223042 #2a3747 #6d7f96 #e7ecf3 #a3b2c5 #9ab7ff #22325a #74d49c #f0b850 #ff9a90 #74cce6',
  contrast: '#000000 #000000 #000000 #2b2b2b #9a9a9a #ffffff #ffffff #e0e0e0 #ffe04a #403800 #7dffa6 #ffc861 #ffaaa2 #8be6ff',
};
export type Colours = Record<(typeof names)[number], string>;

/** Null if the colours are those of the desktop. */
export function palette(c: Look['colours']): Colours | null {
  if (!c || c === 'desktop') return null;
  const l = values[c].split(' ');
  return Object.fromEntries(names.map((n, i) => [n, l[i]])) as Colours;
}
