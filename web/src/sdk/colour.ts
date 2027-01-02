/** Contrast is calculated and not judged by eye (DSK-10). All colours are '#rrggbb'. */
export type Theme = 'light' | 'dark' | 'contrast';
/** The same values as in styles/index.css; a test compares them. */
export const surfaces: Record<Theme, { ground: string; panel: string; raised: string; sunken: string; hover: string; ink: string; soft: string }> = {
  light: { ground: '#dde3ea', panel: '#fbfcfd', raised: '#ffffff', sunken: '#eff2f6', hover: '#e6ebf1', ink: '#17202c', soft: '#4d5b6c' },
  dark: { ground: '#0a1018', panel: '#141c27', raised: '#1b2532', sunken: '#0f1620', hover: '#223042', ink: '#e7ecf3', soft: '#a3b2c5' },
  contrast: { ground: '#000000', panel: '#000000', raised: '#000000', sunken: '#000000', hover: '#2b2b2b', ink: '#ffffff', soft: '#e0e0e0' },
};

const rgb = (c: string) => [1, 3, 5].map((i) => parseInt(c.slice(i, i + 2), 16)) as [number, number, number];
const hex = (v: number[]) => `#${v.map((x) => Math.round(Math.max(0, Math.min(255, x))).toString(16).padStart(2, '0')).join('')}`;
export const mix = (a: string, b: string, share: number): string => {
  const y = rgb(b);
  return hex(rgb(a).map((x, i) => x + (y[i]! - x) * share));
};
function luminance(c: string): number {
  const [r, g, b] = rgb(c).map((x) => (x / 255 <= 0.04045 ? x / 255 / 12.92 : ((x / 255 + 0.055) / 1.055) ** 2.4)) as [number, number, number];
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}
export function contrast(a: string, b: string): number {
  const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p) as [number, number];
  return (x + 0.05) / (y + 0.05);
}
/** The nearest relative of a colour that fits a rule: itself, or a darker or lighter one. */
function until(c: string, towards: string, ok: (c: string) => boolean): string {
  for (let i = 0; i <= 50; i++) {
    const n = mix(c, towards, i / 50);
    if (ok(n)) return n;
  }
  return towards;
}

export interface Accent {
  /** For texts, symbols and the mark of the keyboard. */
  text: string;
  /** For surfaces such as buttons. */
  fill: string;
  onFill: string;
  tint: string;
  /** False if the chosen colour itself was too weak for texts. */
  same: boolean;
}
/** Derives everything from one chosen colour. The colours of warnings are not among it: they mean the same for everybody. */
export function accentFor(colour: string, theme: Theme): Accent {
  const s = surfaces[theme];
  const need = theme === 'contrast' ? 7 : 4.5;
  const away = theme === 'light' ? '#000000' : '#ffffff';
  const tint = until(mix(s.panel, colour, theme === 'light' ? 0.16 : 0.28), s.panel, (c) => contrast(c, s.ink) >= need && contrast(c, s.soft) >= 4.5);
  const grounds = [s.ground, s.panel, s.raised, s.sunken, s.hover, tint];
  const text = until(colour, away, (c) => grounds.every((g) => contrast(c, g) >= need));
  const on = (c: string) => (contrast(c, '#ffffff') >= contrast(c, '#000000') ? '#ffffff' : '#000000');
  const fill = until(colour, away, (c) => [s.panel, s.raised, s.sunken].every((g) => contrast(c, g) >= 3) && contrast(c, on(c)) >= need);
  return { text, fill, onFill: on(fill), tint, same: text === colour };
}
