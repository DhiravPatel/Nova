import { expect, it } from 'vitest';
import { decode, encode } from './raised.ts';

const b64 = (...b: number[]) => btoa(String.fromCharCode(...b));
it('FIL-13: a protected file is written back byte by byte as it was', () => {
  for (const text of ['a\nb\n', 'a\r\nb\r\n', '\ufeffä €\n', '', 'no end']) {
    const raw = btoa(String.fromCharCode(...new TextEncoder().encode(text)));
    const d = decode(raw)!;
    expect(d.text).not.toContain('\r');
    expect(encode(d.text, d)).toBe(raw);
  }
});
it('FIL-13: what cannot be written back exactly is only shown', () => {
  expect(decode(b64(0x61, 0xe4, 0x0a))).toBeNull(); // Latin-1
  expect(decode(b64(0x61, 0x0d, 0x0a, 0x62, 0x0a))).toBeNull(); // both kinds of line ends
  expect(decode(b64(0x61, 0x0d, 0x62))).toBeNull();
});
