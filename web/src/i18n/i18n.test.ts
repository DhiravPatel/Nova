import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it, vi } from 'vitest';
import { parse } from './message.ts';
import { tr } from './index.ts';
import core from './en.json';

const src = join(import.meta.dirname, '..');
const walk = (d: string): string[] => readdirSync(d).flatMap((f) => (statSync(join(d, f)).isDirectory() ? walk(join(d, f)) : [join(d, f)]));
const flat = (t: object, p = ''): [string, string][] => Object.entries(t).flatMap(([k, v]) => (typeof v === 'string' ? [[p + k, v] as [string, string]] : flat(v as object, `${p}${k}.`)));

describe('texts', () => {
  it('fills in values, plurals and choices', () => {
    expect(tr('core', 'dock.unread', { count: 1 })).toBe('1 unread');
    expect(tr('core', 'table.copied', { count: 1204 })).toBe('1,204 rows were copied.');
    expect(tr('core', 'conn.banner', { seconds: 4 })).toBe('Connection lost. Trying again in 4 seconds. Your running tasks continue on the server.');
    expect(tr('core', 'search.count', { count: 0 })).toBe('No results');
  });
  it('shows page code in names as text', () => {
    expect(tr('core', 'search.nothing', { text: '<b>{x}</b>' })).toBe('Nothing found for “<b>{x}</b>”.');
  });
  it('reports a missing text and shows its key', () => {
    const e = vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(tr('core', 'no.such')).toBe('core:no.such');
    expect(e).toHaveBeenCalled();
    e.mockRestore();
  });

  // One check for all applications: every text can be read, and every key that stands in the code exists.
  const apps = [...readdirSync(join(src, 'apps'), { withFileTypes: true }).filter((d) => d.isDirectory()).map((d) => join(src, 'apps', d.name)), join(src, 'mock/apps/demo')];
  const places: [string, string[], object][] = [
    ['core', [...walk(join(src, 'ui')), ...walk(join(src, 'shell')), ...walk(join(src, 'sdk')), ...walk(join(src, 'gate'))], core],
    ...apps.flatMap((d): [string, string[], object][] => {
      const f = walk(d);
      const texts = f.find((x) => x === join(d, 'en.json'));
      return texts ? [[d.split('/').at(-1)!, f, JSON.parse(readFileSync(texts, 'utf8')) as object]] : [];
    }),
  ];
  it.each(places)('%s: texts are readable and complete', (name, files, texts) => {
    const have = flat(texts);
    for (const [k, v] of have) expect(() => parse(v), `${name}:${k}`).not.toThrow();
    for (const word of ['simply', 'please wait', 'oops']) expect(have.filter(([, v]) => new RegExp(`\\b${word}\\b`, 'i').test(v)), word).toEqual([]);
    const keys = new Set(have.map(([k]) => k));
    const missing: string[] = [];
    for (const f of files.filter((x) => /\.tsx?$/.test(x) && !/\.test\./.test(x))) {
      const code = readFileSync(f, 'utf8');
      const uses = name === 'core' ? /(?:\bc\(|tr\('core', )'([\w.-]+)'/g : /\bt(?:\.rich)?\('([\w.-]+)'/g;
      for (const m of code.matchAll(uses)) if (!keys.has(m[1]!) && !/^(core|div)$/.test(m[1]!)) missing.push(`${f}: ${m[1]}`);
    }
    expect(missing).toEqual([]);
  });
  // Dock and search show these before an application is loaded, when only its "app" part is there (vite.texts.ts).
  it.each(places.slice(1))('%s: name and commands stand in the "app" part', (_, files, texts) => {
    const have = new Set(flat(texts).map(([k]) => k));
    const code = files.filter((f) => f.endsWith('/index.ts')).map((f) => readFileSync(f, 'utf8')).join('\n');
    const used = [...code.matchAll(/\b(?:title|keywords): '([^']+)'/g)].map((m) => m[1]!);
    expect(used).toContain('app.title');
    expect(used.filter((k) => !k.startsWith('app.') || !have.has(k))).toEqual([]);
  });
});
