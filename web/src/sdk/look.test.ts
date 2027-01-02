import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { accentFor, contrast, surfaces, type Theme } from './colour.ts';
import { defaultLook, look, ownDevice, readLook, setLook, setOwnDevice, sharedLook, takeLook } from './look.ts';
import { matches } from './window.ts';

const key = (k: string, code: string, o: KeyboardEventInit = {}) => new KeyboardEvent('keydown', { key: k, code, ...o });

describe('look', () => {
  it('DSK-10: the surfaces are those of the style sheet', () => {
    const css = readFileSync('src/styles/index.css', 'utf8');
    for (const [theme, start] of [['light', ':root {'], ['dark', ":root[data-theme='dark'] {"], ['contrast', ":root[data-theme='contrast'] {"]] as const) {
      const block = css.slice(css.indexOf(start)).split('}')[0]!;
      for (const [name, value] of Object.entries(surfaces[theme])) expect(block, `${theme} ${name}`).toContain(`--${name}: ${value};`);
    }
  });
  it('DSK-10-T06: every accent a person can choose is readable in every theme', () => {
    const steps = ['00', '33', '66', '99', 'cc', 'ff'];
    for (const theme of ['light', 'dark', 'contrast'] as Theme[]) {
      const need = theme === 'contrast' ? 7 : 4.5;
      const s = surfaces[theme];
      for (const r of steps) for (const g of steps) for (const b of steps) {
        const a = accentFor(`#${r}${g}${b}`, theme);
        const at = `${theme} #${r}${g}${b} ${JSON.stringify(a)}`;
        for (const ground of [s.ground, s.panel, s.raised, s.sunken, s.hover, a.tint]) expect(contrast(a.text, ground), at).toBeGreaterThanOrEqual(need);
        expect(contrast(a.onFill, a.fill), at).toBeGreaterThanOrEqual(need);
        expect(contrast(a.fill, s.raised), at).toBeGreaterThanOrEqual(3);
        expect(contrast(s.ink, a.tint), at).toBeGreaterThanOrEqual(need);
        expect(contrast(s.soft, a.tint), at).toBeGreaterThanOrEqual(4.5);
      }
    }
  });
  it('DSK-10-T05: takes nothing unfitting from a stored look', () => {
    expect(readLook({ theme: 'pink', textSize: 900, accent: 'url(x)', gap: -1, grid: { cols: 99, rows: 1 }, quiet: { from: '99:99', to: 'x' }, keys: { search: 5 }, quick: ['nothing'], unknown: 1 })).toEqual({});
    expect(readLook({ theme: 'dark', textSize: 150, quiet: null })).toEqual({ theme: 'dark', textSize: 150, quiet: null });
    expect(readLook('x')).toEqual({});
    expect(readLook(defaultLook)).toEqual(defaultLook);
  });
  it('DSK-10: this device can differ, and the others keep theirs', () => {
    localStorage.clear();
    takeLook({ theme: 'light', gap: 4 });
    setOwnDevice(true);
    setLook({ theme: 'contrast', textSize: 150, gap: 12 });
    expect(sharedLook()).toMatchObject({ theme: 'light', textSize: 100, gap: 12 });
    setOwnDevice(false);
    expect(look.get()).toMatchObject({ theme: 'light', textSize: 100, gap: 12 });
    setOwnDevice(true);
    takeLook({ theme: 'dark' });
    expect(look.get().theme).toBe('light');
    expect(ownDevice.get()).toBe(true);
    setOwnDevice(false);
    expect(look.get().theme).toBe('dark');
    look.set(defaultLook);
  });
});

describe('keys', () => {
  it('DSK-14-T04: the printed letter counts, on every keyboard', () => {
    // A German keyboard prints Z where an English one has Y.
    expect(matches(key('z', 'KeyY', { ctrlKey: true }), 'ctrl+z')).toBe(true);
    expect(matches(key('y', 'KeyZ', { ctrlKey: true }), 'ctrl+z')).toBe(false);
    // Alt on a Mac, and a Greek keyboard.
    expect(matches(key('˜', 'KeyN', { altKey: true }), 'alt+n')).toBe(true);
    expect(matches(key('ν', 'KeyN', { altKey: true }), 'alt+n')).toBe(true);
    expect(matches(key('¡', 'Digit1', { altKey: true }), 'alt+1')).toBe(true);
    // French: the digit needs Shift, the place of the key is enough.
    expect(matches(key('&', 'Digit1', { altKey: true }), 'alt+1')).toBe(true);
  });
});
