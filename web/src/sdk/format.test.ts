import { describe, expect, it } from 'vitest';
import { format } from './format.ts';
import { fits, stable } from './store.ts';
import { matches } from './window.ts';

describe('format', () => {
  it('writes sizes like people do', () => {
    expect(format.bytes(0)).toBe('0 B');
    expect(format.bytes(999)).toBe('999 B');
    expect(format.bytes(999_960)).toBe('1 MB');
    expect(format.bytes(2_400_000_000)).toBe('2.4 GB');
    expect(format.bytes(2 ** 31, { binary: true })).toBe('2 GiB');
    expect(format.bytes(NaN)).toBe('–');
  });
  it('writes durations and distances in time', () => {
    expect(format.duration(850)).toBe('850 ms');
    expect(format.duration(200_000)).toBe('3 min 20 s');
    expect(format.duration(97_200_000)).toBe('1 day 3 h');
    const now = Date.parse('2026-05-04T12:00:00Z');
    expect(format.ago(now - 10_000, now)).toBe('just now');
    expect(format.ago(now - 180_000, now)).toBe('3 minutes ago');
    expect(format.ago(now - 26 * 3600_000, now)).toBe('1 day ago');
    expect(format.ago('nonsense', now)).toBe('–');
  });
  it('compares inputs without regard to order', () => {
    expect(stable({ b: 1, a: { d: 1, c: 2 } })).toBe(stable({ a: { c: 2, d: 1 }, b: 1 }));
    expect(fits('file.*', 'file.saved')).toBe(true);
    expect(fits('file.*', 'files.saved')).toBe(false);
  });
  it('reads key combinations by letter and by place', () => {
    const e = (o: KeyboardEventInit) => new KeyboardEvent('keydown', o);
    expect(matches(e({ key: 'n', code: 'KeyN', altKey: true }), 'alt+n')).toBe(true);
    expect(matches(e({ key: '˜', code: 'KeyN', altKey: true }), 'alt+n')).toBe(true);
    expect(matches(e({ key: '?', shiftKey: true }), '?')).toBe(true);
    expect(matches(e({ key: 'n', code: 'KeyN', altKey: true, shiftKey: true }), 'alt+n')).toBe(false);
  });
});
