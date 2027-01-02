import type { Schema } from './types.ts';

type Names = Record<string, Schema>;

/** Follows a name, and looks behind "or nothing". */
export function solve(s: Schema, names: Names): Schema {
  for (let i = 0; i < 8; i++) {
    const next: Schema | undefined = s.$ref ? names[s.$ref.slice(s.$ref.lastIndexOf('/') + 1)] : s.anyOf?.find((x) => x.type !== 'null');
    if (!next) break;
    s = next;
  }
  return s;
}

export const typeOf = (s: Schema): string => (Array.isArray(s.type) ? s.type.find((x) => x !== 'null') : s.type) ?? 'any';

export interface Row { path: string; type: string; always: boolean }

/** The fields of an answer or an input, one line each. A type inside of itself is named only once. */
export function rows(s: Schema, names: Names, path = '', inside: Schema[] = []): Row[] {
  const x = solve(s, names);
  if (inside.includes(x) || inside.length > 6) return [];
  const next = [...inside, x];
  const type = typeOf(x);
  if (type === 'array' && x.items) return rows(x.items, names, `${path}[]`, next);
  if (x.additionalProperties) return rows(x.additionalProperties, names, `${path}.*`, next);
  return Object.entries(x.properties ?? {}).flatMap(([name, p]) => {
    const at = path ? `${path}.${name}` : name;
    const y = solve(p, names);
    const list = typeOf(y) === 'array' ? typeOf(solve(y.items ?? {}, names)) : '';
    return [{ path: at, type: list ? `${list}[]` : y.format ? `${typeOf(y)} (${y.format})` : typeOf(y), always: x.required?.includes(name) ?? false }, ...rows(p, names, at, next)];
  });
}

export type How = 'text' | 'number' | 'yes' | 'list' | 'json';

/** How a field is filled in. Everything that is not simple is written as JSON. */
export function how(s: Schema, names: Names): How {
  const x = solve(s, names);
  switch (typeOf(x)) {
    case 'string': return x.format === 'byte' ? 'json' : 'text';
    case 'integer': case 'number': return 'number';
    case 'boolean': return 'yes';
    case 'array': return x.items && typeOf(solve(x.items, names)) === 'string' ? 'list' : 'json';
    default: return 'json';
  }
}
