import type { Cursor, Entry, Sorting } from './types.ts';

/*
 * A name from the server is a string in which every byte without a meaning is
 * written as U+0000 and two hexadecimal digits. Names go back to the server
 * exactly as they came. Only `display` is shown.
 */

const wrong = /\0[0-9a-f]{2}/g;
const invisible = /[\u0080-\u009f\u2028\u2029\ufffd]|(?![\u200c\u200d])\p{Cf}/gu;

/** The name as text that is safe to show: line breaks and marks that change the direction become signs. */
export const display = (name: string): string =>
  name.replace(wrong, '\ufffd').replace(/[\u0000-\u001f]/g, (c) => String.fromCharCode(0x2400 + c.charCodeAt(0))).replace(/\u007f/g, '\u2421').replace(invisible, '\ufffd');

export const baseOf = (path: string): string => path.slice(path.lastIndexOf('/') + 1) || '/';
export const parentOf = (path: string): string => path.slice(0, path.lastIndexOf('/')) || '/';
export const join = (folder: string, name: string): string => (folder === '/' ? `/${name}` : `${folder}/${name}`);
export const inside = (path: string, folder: string): boolean => path === folder || path.startsWith(folder === '/' ? '/' : `${folder}/`);

/** All folders from the root down to the path. */
export function steps(path: string): string[] {
  const out = ['/'];
  for (const p of path.split('/').filter(Boolean)) out.push(join(out.at(-1)!, p));
  return out;
}

const two = ['.tar.gz', '.tar.xz', '.tar.bz2', '.tar.zst'];
export function ending(name: string): string {
  const n = name.toLowerCase();
  const d = two.find((e) => n.endsWith(e) && n.length > e.length);
  if (d) return d;
  const at = name.lastIndexOf('.');
  return at > 0 ? n.slice(at) : '';
}

const digits = /^[0-9]+/;
/** The same order as the server (CompareNames in internal/worker/fil/list.go). */
export function compareNames(a: string, b: string): number {
  let x = a, y = b;
  while (x && y) {
    const p = digits.exec(x)?.[0], q = digits.exec(y)?.[0];
    if (p && q) {
      const v = p.replace(/^0+/, ''), w = q.replace(/^0+/, '');
      if (v.length !== w.length) return Math.sign(v.length - w.length);
      if (v !== w) return v < w ? -1 : 1;
      x = x.slice(p.length);
      y = y.slice(q.length);
      continue;
    }
    const c = x.codePointAt(0)!, d = y.codePointAt(0)!;
    if (c !== d) {
      const l = String.fromCodePoint(c).toLowerCase().codePointAt(0)!, m = String.fromCodePoint(d).toLowerCase().codePointAt(0)!;
      if (l !== m) return Math.sign(l - m);
    }
    x = x.slice(c > 0xffff ? 2 : 1);
    y = y.slice(d > 0xffff ? 2 : 1);
  }
  return x.length !== y.length ? Math.sign(x.length - y.length) : a === b ? 0 : a < b ? -1 : 1;
}

export const isFolder = (e: Entry): boolean => e.kind === 'folder' || e.targetKind === 'folder';

const value = (e: Entry, s: Sorting) => (s.sort === 'date' ? Date.parse(e.modifiedAt) : isFolder(e) ? 0 : e.size);

export function compareEntries(s: Sorting) {
  return (a: Entry, b: Entry): number => {
    if (!s.mixed && isFolder(a) !== isFolder(b)) return isFolder(a) ? -1 : 1;
    let c = 0;
    if (s.sort === 'size' || s.sort === 'date') c = Math.sign(value(a, s) - value(b, s));
    if (s.sort === 'kind') {
      const p = isFolder(a) ? '' : ending(a.name), q = isFolder(b) ? '' : ending(b.name);
      c = p === q ? 0 : p < q ? -1 : 1;
    }
    c ||= compareNames(a.name, b.name);
    return s.descending ? -c : c;
  };
}

/** Whether an entry comes after the last one that was loaded. */
export function behind(e: Entry, last: Entry | undefined, next: Cursor | undefined, s: Sorting): boolean {
  return !!next && !!last && compareEntries(s)(e, last) > 0;
}
