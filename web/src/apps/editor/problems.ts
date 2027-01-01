/** One thing that is wrong, whoever has found it (EDT-07). Lines and columns from 1. */
export interface Problem {
  path: string;
  line: number;
  col?: number;
  endLine?: number;
  endCol?: number;
  severity: 'error' | 'warning' | 'info';
  message: string;
  code?: string;
  source: string;
  unused?: boolean;
  /** Who told it. */
  from: 'helper' | 'check' | 'task' | 'release' | 'config';
  /** What a checker proposes. Lines and columns from 0. */
  fix?: { line: number; col: number; endLine: number; endCol: number; text: string }[];
}
export interface Shown extends Problem {
  id: string;
  /** Everybody who has found the same. */
  sources: string[];
  /** The file was changed since, so the place may be wrong. */
  faded: boolean;
  /** It was there when the window was opened. */
  before: boolean;
}

/** The same mistake in the words of two tools: the same rule, or the same words, in the same line. */
const same = (p: Problem) => `${p.path}\0${p.line}\0${p.message.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, ' ').trim()}`;
const rule = (p: Problem) => (p.code ? `${p.path}\0${p.line}\0${p.code.toLowerCase().replace(/^ts/, '')}` : '');
const weight = { error: 0, warning: 1, info: 2 };
/** Without the line, because typing above a problem moves it. */
const known = (p: Problem) => `${p.path}\0${p.source}\0${p.code ?? ''}\0${p.message}`;

export class Problems {
  /** By who told it, such as "helper:typescript" or "task:abc". */
  private groups = new Map<string, Problem[]>();
  private changed = new Map<string, Set<string>>();
  private first = new Map<string, number> ();
  private seen = new Set<string>();
  private listeners = new Set<() => void>();
  private list: Shown[] = [];
  private wait?: ReturnType<typeof setTimeout>;

  on = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  };
  get = (): Shown[] => this.list;
  /** Everything of one source. `path` limits it to one file. */
  put(group: string, list: Problem[], path?: string): void {
    const old = path === undefined ? [] : (this.groups.get(group) ?? []).filter((p) => p.path !== path);
    const all = [...old, ...list];
    if (!all.length && !this.groups.has(group)) return;
    // What the first look at a file finds was there before.
    const key = `${group}\0${path ?? ''}`;
    if (!this.seen.has(key)) {
      this.seen.add(key);
      for (const p of list) this.first.set(known(p), (this.first.get(known(p)) ?? 0) + 1);
    }
    if (all.length) this.groups.set(group, all);
    else this.groups.delete(group);
    for (const p of path === undefined ? new Set(list.map((x) => x.path)) : [path]) this.changed.get(p)?.delete(group);
    this.later();
  }
  add(group: string, list: Problem[]): void {
    if (list.length) this.put(group, [...(this.groups.get(group) ?? []), ...list].slice(-2000));
  }
  /** What tools have said about this file may not be true any more. Helpers look again by themselves. */
  touch(path: string): void {
    const l = [...this.groups].filter(([, g]) => g.some((p) => p.path === path && p.from !== 'helper')).map(([k]) => k);
    const had = this.changed.get(path);
    if (!l.length || l.every((k) => had?.has(k))) return;
    this.changed.set(path, new Set(l));
    this.later();
  }
  clear(group: string): void { this.put(group, []); }
  dispose(): void {
    clearTimeout(this.wait);
    this.listeners.clear();
  }
  private later() {
    this.wait ??= setTimeout(() => {
      this.wait = undefined;
      this.list = this.fold();
      this.listeners.forEach((f) => f());
    }, 50);
  }
  private fold(): Shown[] {
    const out = new Map<string, Shown>();
    const rules = new Map<string, Shown>();
    const before = new Map(this.first);
    for (const [group, l] of this.groups) for (const p of l) {
      const twin = out.get(same(p)) ?? (rule(p) ? rules.get(rule(p)) : undefined);
      const faded = !!this.changed.get(p.path)?.has(group);
      if (twin) {
        if (!twin.sources.includes(p.source)) twin.sources.push(p.source);
        if (weight[p.severity] < weight[twin.severity]) twin.severity = p.severity;
        twin.fix ??= p.fix;
        // The one who knows the exact place, and whoever looked last, is right.
        if (twin.faded && !faded) twin.faded = false;
        if (!twin.endCol && p.endCol) Object.assign(twin, { col: p.col, endLine: p.endLine, endCol: p.endCol });
        continue;
      }
      const left = before.get(known(p)) ?? 0;
      if (left) before.set(known(p), left - 1);
      const x: Shown = { ...p, id: `${out.size}\0${same(p)}`, sources: [p.source], faded, before: left > 0 };
      out.set(same(p), x);
      if (rule(p)) rules.set(rule(p), x);
    }
    return [...out.values()].sort((a, b) => weight[a.severity] - weight[b.severity] || a.path.localeCompare(b.path) || a.line - b.line || (a.col ?? 0) - (b.col ?? 0));
  }
}
