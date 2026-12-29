/*
 * The browser offers its own SHA-256 only on protected addresses (https or the
 * own computer). On a plain address in a home network this one is used.
 */
const K = new Uint32Array(64);
const START = new Uint32Array(8);
for (let n = 2, i = 0; i < 64; n++) {
  let prime = true;
  for (let d = 2; d * d <= n; d++) if (n % d === 0) prime = false;
  if (!prime) continue;
  const part = (x: number) => ((x - Math.floor(x)) * 2 ** 32) >>> 0;
  if (i < 8) START[i] = part(Math.sqrt(n));
  K[i++] = part(Math.cbrt(n));
}

export function sha256js(data: Uint8Array): Uint8Array<ArrayBuffer> {
  const h = START.slice();
  const w = new Uint32Array(64);
  const end = (((data.length + 8) >> 6) + 1) * 64;
  const tail = new Uint8Array(end - (data.length & ~63));
  tail.set(data.subarray(data.length & ~63));
  tail[data.length & 63] = 0x80;
  new DataView(tail.buffer).setUint32(tail.length - 8, Math.floor(data.length / 2 ** 29));
  new DataView(tail.buffer).setUint32(tail.length - 4, (data.length << 3) >>> 0);
  const block = (v: DataView, at: number) => {
    for (let i = 0; i < 16; i++) w[i] = v.getUint32(at + i * 4);
    for (let i = 16; i < 64; i++) {
      const a = w[i - 15]!, b = w[i - 2]!;
      const s0 = ((a >>> 7) | (a << 25)) ^ ((a >>> 18) | (a << 14)) ^ (a >>> 3);
      const s1 = ((b >>> 17) | (b << 15)) ^ ((b >>> 19) | (b << 13)) ^ (b >>> 10);
      w[i] = w[i - 16]! + s0 + w[i - 7]! + s1;
    }
    let [a, b, c, d, e, f, g, k] = h as unknown as [number, number, number, number, number, number, number, number];
    for (let i = 0; i < 64; i++) {
      const t1 = (k + (((e >>> 6) | (e << 26)) ^ ((e >>> 11) | (e << 21)) ^ ((e >>> 25) | (e << 7))) + ((e & f) ^ (~e & g)) + K[i]! + w[i]!) | 0;
      const t2 = ((((a >>> 2) | (a << 30)) ^ ((a >>> 13) | (a << 19)) ^ ((a >>> 22) | (a << 10))) + ((a & b) ^ (a & c) ^ (b & c))) | 0;
      k = g; g = f; f = e; e = (d + t1) | 0; d = c; c = b; b = a; a = (t1 + t2) | 0;
    }
    [a, b, c, d, e, f, g, k].forEach((x, i) => { h[i] = h[i]! + x; });
  };
  const v = new DataView(data.buffer, data.byteOffset, data.byteLength);
  for (let at = 0; at + 64 <= data.length; at += 64) block(v, at);
  for (let at = 0, t = new DataView(tail.buffer); at < tail.length; at += 64) block(t, at);
  const out = new Uint8Array(32);
  h.forEach((x, i) => new DataView(out.buffer).setUint32(i * 4, x));
  return out;
}

export async function sha256(data: Uint8Array<ArrayBuffer>): Promise<Uint8Array<ArrayBuffer>> {
  return globalThis.crypto?.subtle ? new Uint8Array(await crypto.subtle.digest('SHA-256', data)) : sha256js(data);
}
export const hex = (b: Uint8Array): string => Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
