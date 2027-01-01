/** Splits what people type into a list: lines, commas or spaces. */
export const split = (text: string): string[] => [...new Set(text.split(/[\s,;]+/).filter(Boolean))];

const four = /^(25[0-5]|2[0-4]\d|1?\d?\d)(\.(25[0-5]|2[0-4]\d|1?\d?\d)){3}$/;
const isSix = (s: string) => {
  if (!/^[0-9a-f:]+$/i.test(s) || !s.includes(':')) return false;
  try {
    return new URL(`http://[${s}]/`).hostname.length > 2;
  } catch {
    return false;
  }
};

/** An address or a network in the form that the server takes, or null. 203.0.113.7/24 becomes its network. */
export function network(s: string): string | null {
  const [a = '', bits, ...rest] = s.trim().split('/');
  if (rest.length || (bits !== undefined && !/^\d{1,3}$/.test(bits))) return null;
  if (four.test(a)) {
    const n = bits === undefined ? 32 : Number(bits);
    if (n < 1 || n > 32) return null;
    const v = a.split('.').reduce((x, p) => x * 256 + Number(p), 0);
    const size = 2 ** (32 - n);
    const low = Math.floor(v / size) * size;
    return `${[24, 16, 8, 0].map((k) => Math.floor(low / 2 ** k) % 256).join('.')}/${n}`;
  }
  if (!isSix(a)) return null;
  const n = bits === undefined ? 128 : Number(bits);
  if (n < 1 || n > 128) return null;
  const host = new URL(`http://[${a}]/`).hostname.slice(1, -1);
  const [l = '', r] = host.split('::');
  const left = l ? l.split(':') : [], right = r ? r.split(':') : [];
  const words = (r === undefined ? left : [...left, ...Array<string>(8 - left.length - right.length).fill('0'), ...right]).map((w) => parseInt(w, 16));
  const kept = words.map((w, i) => { const keep = Math.max(0, Math.min(16, n - i * 16)); return (w & (0xffff << (16 - keep)) & 0xffff).toString(16); });
  return `${new URL(`http://[${kept.join(':')}]/`).hostname.slice(1, -1)}/${n}`;
}

/** The whole list, or the first entry that is wrong. */
export function networks(text: string): { list: string[]; wrong?: string } {
  const list: string[] = [];
  for (const x of split(text)) {
    const n = network(x);
    if (!n) return { list, wrong: x };
    if (!list.includes(n)) list.push(n);
  }
  return { list };
}

/** Leaves out the length of a single address. */
export const short = (net: string): string => net.replace(/^([\d.]+)\/32$/, '$1').replace(/^([0-9a-f:]+)\/128$/i, '$1');
