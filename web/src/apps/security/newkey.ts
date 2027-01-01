/** A key pair of the kind ed25519, made in the browser. The secret half never reaches the server. */
export interface Pair { publicKey: string; privateKey: string }

const bytes = (...parts: (Uint8Array | string | number)[]): Uint8Array<ArrayBuffer> => {
  const l = parts.map((p) => (typeof p === 'string' ? new TextEncoder().encode(p) : typeof p === 'number' ? new Uint8Array([p >>> 24, p >>> 16, p >>> 8, p]) : p));
  const out = new Uint8Array(l.reduce((n, p) => n + p.length, 0));
  l.reduce((at, p) => { out.set(p, at); return at + p.length; }, 0);
  return out;
};
const field = (p: Uint8Array | string) => { const b = bytes(p); return bytes(b.length, b); };
const base64 = (b: Uint8Array) => btoa(Array.from(b, (x) => String.fromCharCode(x)).join(''));
const unbase64url = (s: string) => Uint8Array.from(atob(s.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));

/** Writes the pair in the form of OpenSSH (PROTOCOL.key), without a passphrase. */
export function openssh(secret: Uint8Array, pub: Uint8Array, comment: string, check: number): Pair {
  const kind = 'ssh-ed25519';
  const blob = bytes(field(kind), field(pub));
  let inner = bytes(check, check, field(kind), field(pub), field(bytes(secret, pub)), field(comment));
  for (let i = 1; inner.length % 8; i++) inner = bytes(inner, new Uint8Array([i]));
  const all = base64(bytes('openssh-key-v1\0', field('none'), field('none'), field(''), 1, field(blob), field(inner)));
  return { publicKey: `${kind} ${base64(blob)}`, privateKey: `-----BEGIN OPENSSH PRIVATE KEY-----\n${all.match(/.{1,70}/g)!.join('\n')}\n-----END OPENSSH PRIVATE KEY-----\n` };
}

/** Undefined if the browser cannot do it: an old one, or a page without encryption. */
export async function newPair(comment: string): Promise<Pair | undefined> {
  try {
    const k = (await crypto.subtle.generateKey('Ed25519', true, ['sign', 'verify'])) as CryptoKeyPair;
    const j = await crypto.subtle.exportKey('jwk', k.privateKey);
    return openssh(unbase64url(j.d!), unbase64url(j.x!), comment, crypto.getRandomValues(new Uint32Array(1))[0]!);
  } catch {
    return undefined;
  }
}
