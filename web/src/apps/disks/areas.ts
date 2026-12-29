export interface Box<T> { item: T; x: number; y: number; w: number; h: number }

/** Lays out areas by size with shapes as square as possible (squarified treemap). Items come largest first. */
export function areas<T>(items: T[], size: (t: T) => number, width: number, height: number): Box<T>[] {
  const list = items.filter((i) => size(i) > 0);
  const total = list.reduce((n, i) => n + size(i), 0);
  if (!total || width <= 0 || height <= 0) return [];
  const scale = (width * height) / total;
  const out: Box<T>[] = [];
  let x = 0, y = 0, w = width, h = height;
  let row: T[] = [], sum = 0;
  const worst = (r: T[], s: number) => {
    const side = Math.min(w, h);
    const v = r.map((i) => size(i) * scale);
    return Math.max((side * side * Math.max(...v)) / (s * s), (s * s) / (side * side * Math.min(...v)));
  };
  const lay = () => {
    const thick = sum / Math.min(w, h);
    let at = 0;
    const wide = w >= h;
    for (const i of row) {
      const long = (size(i) * scale) / thick;
      out.push(wide ? { item: i, x, y: y + at, w: thick, h: long } : { item: i, x: x + at, y, w: long, h: thick });
      at += long;
    }
    if (wide) { x += thick; w -= thick; } else { y += thick; h -= thick; }
    row = [];
    sum = 0;
  };
  for (const i of list) {
    const v = size(i) * scale;
    if (row.length && worst([...row, i], sum + v) > worst(row, sum)) lay();
    row.push(i);
    sum += v;
  }
  if (row.length) lay();
  return out;
}

const wrong = /\0[0-9a-f]{2}/g;
/** Names of files as safe text; see docs/api-files.md. */
export const display = (name: string): string =>
  name.replace(wrong, '\ufffd').replace(/[\p{Cc}\u2028\u2029]|(?![\u200c\u200d])\p{Cf}/gu, '\ufffd');
export const join = (folder: string, name: string): string => (folder === '/' ? `/${name}` : `${folder}/${name}`);
