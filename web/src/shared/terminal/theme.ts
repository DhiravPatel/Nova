import type { ITheme } from '@xterm/xterm';

const names = ['black', 'red', 'green', 'yellow', 'blue', 'magenta', 'cyan', 'white', 'brightBlack', 'brightRed', 'brightGreen', 'brightYellow', 'brightBlue', 'brightMagenta', 'brightCyan', 'brightWhite'] as const;
const sets = {
  light: ['#17202c', '#b3261e', '#17693a', '#855000', '#2347b5', '#8a2f86', '#0b637e', '#5b6878', '#4d5b6c', '#c9372e', '#1c7d46', '#9a5d00', '#3a62d8', '#a63fa1', '#0f7795', '#7d8b9d'],
  dark: ['#2a3747', '#ff9a90', '#74d49c', '#f0b850', '#9ab7ff', '#e3a0e0', '#74cce6', '#d5dce6', '#7d8ea5', '#ffb4ac', '#93e2b4', '#f7cc7c', '#b8ccff', '#efbcec', '#9bdcef', '#ffffff'],
  contrast: ['#3a3a3a', '#ffaaa2', '#7dffa6', '#ffd23d', '#8fbcff', '#ffa6ff', '#8be6ff', '#ffffff', '#b0b0b0', '#ffc9c4', '#adffc7', '#ffe48a', '#bdd8ff', '#ffc9ff', '#bdf1ff', '#ffffff'],
};

/** Colours of the present look. xterm raises the contrast of the rest by itself. */
export function themeNow(): ITheme {
  const root = document.documentElement;
  const css = getComputedStyle(root);
  const v = (n: string, or: string) => css.getPropertyValue(n).trim() || or;
  const kind = root.dataset['theme'] === 'contrast' ? 'contrast' : root.dataset['theme'] === 'dark' ? 'dark' : 'light';
  const background = v('--panel', '#fbfcfd');
  return {
    background,
    foreground: v('--ink', '#17202c'),
    cursor: v('--accent', '#2347b5'),
    cursorAccent: background,
    selectionBackground: v('--tint', '#dfe7fb'),
    selectionForeground: v('--ink', '#17202c'),
    ...Object.fromEntries(names.map((n, i) => [n, sets[kind][i]])),
  };
}
