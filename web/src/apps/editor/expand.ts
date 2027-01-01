/** What a hit becomes, exactly as the server writes it (`expand` in internal/worker/edt/search.go). */
export function expand(put: string, regex: boolean, groups: string[]): string {
  if (!regex) return put;
  let out = '';
  for (let i = 0; i < put.length; i++) {
    const c = put[i]!;
    const n = put[i + 1];
    if (n === undefined || (c !== '$' && c !== '\\')) { out += c; continue; }
    if (c === '\\' && n === 'n') { out += '\n'; i++; continue; }
    if (c === '\\' && n === 't') { out += '\t'; i++; continue; }
    if (c === n) { out += c; i++; continue; }
    if (c === '$' && n === '&') { out += groups[0] ?? ''; i++; continue; }
    if (c === '$' && /\d/.test(n)) {
      const two = Number(put.slice(i + 1, i + 3));
      if (/^\d\d$/.test(put.slice(i + 1, i + 3)) && two > 0 && two < groups.length) { out += groups[two]; i += 2; continue; }
      if (Number(n) < groups.length) { out += groups[Number(n)]; i++; continue; }
    }
    out += c;
  }
  return out;
}
