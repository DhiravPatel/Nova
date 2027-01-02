import { createElement, Fragment, use, useMemo, type ReactNode } from 'react';
import appTexts from 'virtual:nova-app-texts';
import core from './en.json';
import { parse, render, type Node, type Vars } from './message.ts';

export type { Vars } from './message.ts';

export interface T {
  /** Returns the text for a key of this namespace, for example t('list.count', { count: 3 }). */
  (key: string, vars?: Vars): string;
  /** Like t(), but <b>…</b> in the text becomes an element: t.rich('hint', {}, { b: (c) => <strong>{c}</strong> }). */
  rich(key: string, vars: Vars, tags: Record<string, (children: ReactNode) => ReactNode>): ReactNode;
  has(key: string): boolean;
}

export const locale = 'en';

type Tree = { [key: string]: string | Tree };
type Loader = () => Promise<unknown>;

const texts = new Map<string, Map<string, string>>();
const loaders = new Map<string, Loader>();
const alias = new Map<string, string>();
const loading = new Map<string, Promise<void>>();
const complete = new Set<string>(['core']);
const parsed = new Map<string, Node[]>();

function add(ns: string, tree: unknown) {
  const flat = texts.get(ns) ?? new Map<string, string>();
  const walk = (t: Tree, prefix: string) => {
    for (const [k, v] of Object.entries(t)) {
      if (typeof v === 'string') flat.set(prefix + k, v);
      else if (v && typeof v === 'object') walk(v, `${prefix}${k}.`);
    }
  };
  walk(tree as Tree, '');
  texts.set(ns, flat);
}

/** Announces the texts of an application. Only the shell and the mock use this. */
export function registerTexts(id: string, module: string, first: unknown, rest: Loader) {
  add(id, first);
  loaders.set(id, rest);
  if (!alias.has(module.toLowerCase())) alias.set(module.toLowerCase(), id);
}

/** Texts that are there from the start, for the parts of the desktop itself. */
export function addTexts(ns: string, tree: unknown): void {
  add(ns, tree);
  complete.add(ns);
}

add('core', core);
const files = import.meta.glob<{ default: unknown }>('../apps/*/en.json');
for (const [id, a] of Object.entries(appTexts)) {
  const load = files[`../apps/${id}/en.json`];
  if (load) registerTexts(id, a.module, a.texts, async () => (await load()).default);
}

const resolve = (ns: string) => (texts.has(ns) ? ns : (alias.get(ns.toLowerCase()) ?? ns));

/** Loads all texts of an application. useT() does this by itself. */
export function loadTexts(ns: string): Promise<void> {
  const id = resolve(ns);
  if (complete.has(id)) return Promise.resolve();
  let p = loading.get(id);
  if (!p) {
    const load = loaders.get(id);
    p = (load ? load() : Promise.resolve({}))
      .then((tree) => {
        add(id, tree);
        complete.add(id);
        // React reads this mark and does not wait again.
        Object.assign(loading.get(id) ?? {}, { status: 'fulfilled', value: undefined });
      })
      .catch((e: unknown) => {
        loading.delete(id);
        throw e;
      });
    loading.set(id, p);
  }
  return p;
}

function look(ns: string, key: string): Node[] | undefined {
  const id = resolve(ns);
  const text = texts.get(id)?.get(key);
  if (text === undefined) return undefined;
  let n = parsed.get(text);
  if (!n) parsed.set(text, (n = parse(text)));
  return n;
}

function missing(ns: string, key: string) {
  if (!import.meta.env.PROD) console.error(`Text missing: ${ns}:${key}`);
  return `${ns}:${key}`;
}

/** Text outside of components. The namespace must be loaded: 'core', or the "app" part of an application. */
export function tr(ns: string, key: string, vars: Vars = {}): string {
  const n = look(ns, key);
  if (!n) return missing(ns, key);
  return render(n, vars, locale, (s) => s, (_, c) => c.join('')).join('');
}

function make(ns: string): T {
  const t = ((key, vars) => tr(ns, key, vars)) as T;
  t.has = (key) => look(ns, key) !== undefined;
  t.rich = (key, vars, tags) => {
    const n = look(ns, key);
    if (!n) return missing(ns, key);
    const out = render<ReactNode>(n, vars, locale, (s) => s, (name, c, i) => createElement(Fragment, { key: i }, tags[name]?.(join(c)) ?? join(c)));
    return join(out);
  };
  return t;
}
const join = (c: ReactNode[]): ReactNode => createElement(Fragment, null, ...c);

/** Texts of an application by its id or module code, or of the interface itself with 'core'. Suspends while they load. */
export function useT(ns: string): T {
  const id = resolve(ns);
  // Also after loading: React repeats a component that has waited and wants to see the same calls.
  const p = loading.get(id);
  if (p) use(p);
  else if (!complete.has(id)) use(loadTexts(id));
  return useMemo(() => make(id), [id]);
}
