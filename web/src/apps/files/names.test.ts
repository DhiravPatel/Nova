import { expect, it } from 'vitest';
import { hex, sha256, sha256js } from './sha256.ts';
import { behind, compareEntries, compareNames, display, ending, inside, join, parentOf, steps } from './names.ts';
import type { Entry } from './types.ts';

it('FIL-01-T06: shows names with invalid characters and hides nothing', () => {
  expect(display('a\0ffb')).toBe('a\ufffdb');
  expect(display('two\nlines')).toBe('two\u240alines');
  expect(display('invoice\u202egpj.exe')).toBe('invoice\ufffdgpj.exe');
  expect(display('<b>ü 🙂</b>')).toBe('<b>ü 🙂</b>');
});

it('orders names like the server', () => {
  const l = ['b', 'file10', 'File2', 'file2', 'a10', 'a9', 'a09', '🙂', 'é'];
  expect(l.toSorted(compareNames)).toEqual(['a09', 'a9', 'a10', 'b', 'File2', 'file2', 'file10', 'é', '🙂']);
});

it('takes paths apart', () => {
  expect(steps('/srv/shop')).toEqual(['/', '/srv', '/srv/shop']);
  expect([parentOf('/srv'), parentOf('/srv/a'), join('/', 'a'), join('/a', 'b')]).toEqual(['/', '/srv', '/a', '/a/b']);
  expect([inside('/srv/shop', '/srv'), inside('/srv2', '/srv'), inside('/x', '/')]).toEqual([true, false, true]);
  expect(['a.TAR.gz', '.env', 'a.b.txt', 'none'].map(ending)).toEqual(['.tar.gz', '', '.txt', '']);
});

const e = (name: string, size = 0, kind: Entry['kind'] = 'file'): Entry => ({ name, size, kind, modifiedAt: '2026-01-01T00:00:00Z', mode: '0644', owner: 'a', group: 'a', version: '1' });
it('places entries that arrive later', () => {
  const s = { sort: 'size', descending: true, mixed: false } as const;
  expect([e('a', 5), e('z', 0, 'folder'), e('b', 9)].sort(compareEntries(s)).map((x) => x.name)).toEqual(['z', 'b', 'a']);
  expect(behind(e('n', 1), e('a', 5), { name: 'a' }, s)).toBe(true);
  expect(behind(e('n', 7), e('a', 5), { name: 'a' }, s)).toBe(false);
  expect(behind(e('n', 1), e('a', 5), undefined, s)).toBe(false);
});

it('counts checksums without the help of the browser, for plain http', async () => {
  const text = (s: string) => new TextEncoder().encode(s);
  expect(hex(sha256js(text('abc')))).toBe('ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad');
  for (const n of [0, 1, 55, 56, 63, 64, 65, 1000]) {
    const b = new Uint8Array(n).fill(n % 251);
    expect(hex(sha256js(b))).toBe(hex(await sha256(b)));
  }
});
