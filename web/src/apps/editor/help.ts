import { openChannel, toFault, wish, type Channel, type Fault } from '@/sdk';
import type { Edit, Engine, Helper, Item, Pos, Range, Signatures } from './engine.ts';
import type { EditFile } from './Jump.tsx';
import { absolute, below } from './Jump.tsx';
import type { Problem } from './problems.ts';

/** What a helper is doing, as the status line shows it. */
export interface HelperState {
  kind: string;
  title: string;
  phase: 'off' | 'starting' | 'ready';
  reason?: 'idle' | 'memory' | 'pressure' | 'paused' | 'person' | 'crash' | 'failed';
  memoryMB: number;
  limitMB: number;
  detail?: string;
  triggers: string[];
  signature: string[];
}
export interface Offer { id: string; title: string; exts: string[]; installed: boolean; download?: number; from?: string; version?: string; missing?: 'node' | 'program'; needMB: number; state?: HelperState }
/** The folder that is open, and what may run in it. */
export interface Place { path: string; project?: string; name?: string; root?: string; trusted: boolean; never?: boolean; start?: '' | 'always' | 'never' }
export interface HelpersOut extends Place { helpers: Offer[]; freeMB: number; totalMB: number; budgetMB: number; ask: 'start' | 'ask' | 'never'; why?: string }

interface RawPlace { path: string; range: Range; text: string; dep?: boolean }
interface Answer { id: number; error?: string; items?: Item[]; incomplete?: boolean; item?: Item; text?: string; range?: Range; signatures?: Signatures['signatures']; active?: number; param?: number; places?: RawPlace[]; files?: EditFile[]; actions?: { n: number; title: string; preferred?: boolean }[] }
interface News {
  state?: HelperState;
  problems?: { path: string; version?: number; items: { range: Range; severity: Problem['severity']; message: string; code?: string; source: string; unused?: boolean }[] };
  answer?: Answer;
  again?: string;
}

/** One language helper of this window. */
class Link {
  state: HelperState | null = null;
  fault: Fault | null = null;
  private channel: Channel | null = null;
  /** Version of each text that the helper knows, and changes that it has not got yet. */
  readonly texts = new Map<string, { version: number; edits: Edit[] | null; timer?: ReturnType<typeof setTimeout> }>();
  private asks = new Map<number, { done(a: Answer): void; fail(e: unknown): void; timer: ReturnType<typeof setTimeout> }>();
  private next = 1;
  readonly offer: Offer;
  private readonly home: Help;
  part = '';

  constructor(home: Help, offer: Offer) {
    this.home = home;
    this.offer = offer;
  }
  get on(): boolean { return !!this.channel; }
  open(memoryMB = 0) {
    this.channel?.close();
    this.fault = null;
    this.channel = openChannel('editor.help', { path: this.home.root, kind: this.offer.id, ...(this.part ? { part: this.part } : {}), ...(memoryMB ? { memoryMB } : {}) }, {
      onBytes() {},
      onMessage: (n) => this.hear(n as News),
      onOpen: () => {
        if (memoryMB) this.channel?.send({ do: 'start', memoryMB });
        // After a break the other side knows none of the texts.
        for (const p of this.texts.keys()) this.whole(p);
      },
      onEnd: (f) => {
        this.channel = null;
        this.fault = f;
        this.fail('');
        this.home.tell();
      },
    });
  }
  close() {
    this.channel?.close();
    this.channel = null;
    for (const t of this.texts.values()) clearTimeout(t.timer);
    this.fail('');
  }
  send = (m: object): boolean => this.channel?.send(m) ?? false;
  private fail(why: string) {
    for (const a of this.asks.values()) {
      clearTimeout(a.timer);
      a.fail(toFault({ code: 'EDT-HELPER', message: why }));
    }
    this.asks.clear();
  }
  show(path: string) {
    if (this.texts.has(path)) return;
    this.texts.set(path, { version: 0, edits: null });
    this.whole(path);
  }
  hide(path: string) {
    const t = this.texts.get(path);
    if (!t) return;
    clearTimeout(t.timer);
    this.texts.delete(path);
    this.send({ do: 'close', path });
  }
  private whole(path: string) {
    const t = this.texts.get(path);
    if (!t) return;
    const text = this.home.text(path);
    if (text.length > 900_000) return;
    clearTimeout(t.timer);
    t.version++;
    t.edits = [];
    this.send({ do: 'open', path, version: t.version, text });
  }
  /** The text was changed. Small changes travel alone and a moment later. */
  changed(path: string, edits: Edit[] | null) {
    const t = this.texts.get(path);
    if (!t) return;
    if (!edits || !t.edits || t.edits.length > 200) t.edits = null;
    else t.edits.push(...edits);
    clearTimeout(t.timer);
    t.timer = setTimeout(() => this.flush(path), 120);
  }
  flush(path: string) {
    const t = this.texts.get(path);
    if (!t || (t.edits && !t.edits.length)) return;
    if (!t.edits) return this.whole(path);
    clearTimeout(t.timer);
    t.version++;
    this.send({ do: 'change', path, version: t.version, edits: t.edits, size: this.home.text(path).length });
    t.edits = [];
  }
  ask(path: string, what: string, more: object = {}, ms = 15_000): Promise<Answer> {
    this.flush(path);
    const id = this.next++;
    return new Promise((done, fail) => {
      const timer = setTimeout(() => { this.asks.delete(id); fail(toFault({ code: 'EDT-HELPER-SLOW', message: '' })); }, ms);
      this.asks.set(id, { done, fail, timer });
      if (!this.send({ do: 'ask', id, what, path, ...more })) {
        clearTimeout(timer);
        this.asks.delete(id);
        fail(toFault({ code: 'OFFLINE', message: '' }));
      }
    });
  }
  private hear(n: News) {
    if (n.state) {
      const other = n.state.phase !== this.state?.phase;
      this.state = n.state;
      if (n.state.phase === 'off' && n.state.reason !== 'idle') this.home.onProblems(this.offer.id, null, []);
      this.home.tell(other);
    }
    if (n.again) this.whole(n.again);
    if (n.answer) {
      const a = this.asks.get(n.answer.id);
      if (!a) return;
      this.asks.delete(n.answer.id);
      clearTimeout(a.timer);
      if (n.answer.error) a.fail(toFault({ code: 'EDT-HELPER', message: n.answer.error }));
      else a.done(n.answer);
    }
    if (n.problems) {
      const t = this.texts.get(n.problems.path);
      // An answer about an older text would mark the wrong places.
      if (t && n.problems.version && n.problems.version !== t.version) return;
      this.home.onProblems(this.offer.id, n.problems.path, n.problems.items.map((x): Problem => ({
        path: n.problems!.path, line: x.range.start.line + 1, col: x.range.start.character + 1, endLine: x.range.end.line + 1, endCol: x.range.end.character + 1, severity: x.severity, message: x.message, code: x.code, source: x.source, unused: x.unused, from: 'helper',
      })));
    }
  }
}

/**
 * Smart help of this window (EDT-06). It knows nothing about React. A helper
 * is asked for only if the folder is trusted and the person, or the setting,
 * wants it; without one the editor stays what it is.
 */
export class Help implements Helper {
  readonly root: string;
  out: HelpersOut | null = null;
  links = new Map<string, Link>();
  private files = new Set<string>();
  private listeners = new Set<() => void>();
  /** Increases with every change, for useSyncExternalStore. */
  private stamp = 0;
  onProblems: (kind: string, path: string | null, list: Problem[]) => void = () => {};
  private readonly engine: Engine;

  constructor(engine: Engine, root: string) {
    this.engine = engine;
    this.root = root;
  }
  on = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  };
  get = (): number => this.stamp;
  tell(engine = true) {
    this.stamp++;
    if (engine && this.engine.helper === this) this.engine.helper = this; // what it can do has changed
    this.listeners.forEach((f) => f());
  }
  text = (path: string): string => this.engine.text(absolute(this.root, path));

  async look(): Promise<void> {
    const out = await wish<HelpersOut>('editor.helpers', { path: this.root });
    this.out = out;
    for (const o of out.helpers) {
      const l = this.links.get(o.id);
      // Another window may use it already; then nobody has to be asked again.
      if (!l && out.trusted && o.installed && !o.missing && (out.ask === 'start' || (o.state && o.state.phase !== 'off' && out.ask !== 'never')) && this.wanted(o)) this.start(o.id);
    }
    this.tell();
  }
  private ends = (o: Offer, path: string) => o.exts.includes(path.slice(path.lastIndexOf('.') + 1).toLowerCase());
  private wanted = (o: Offer) => [...this.files].some((f) => this.ends(o, f));
  /** The open texts of the project, as paths below its folder. */
  set(files: string[]) {
    const now = new Set(files);
    for (const l of this.links.values()) {
      for (const f of this.files) if (!now.has(f)) l.hide(f);
      if (l.on) for (const f of now) if (this.ends(l.offer, f)) l.show(f);
    }
    for (const f of this.files) if (!now.has(f)) this.onProblems('', f, []);
    const more = files.some((f) => !this.files.has(f));
    this.files = now;
    if (!more || !this.out) return;
    for (const o of this.out.helpers) if (!this.links.has(o.id) && this.out.trusted && o.installed && !o.missing && this.out.ask === 'start' && this.wanted(o)) this.start(o.id);
    this.tell();
  }
  /** With a number the person has chosen a budget. */
  start(kind: string, memoryMB = 0, part?: string) {
    const offer = this.out?.helpers.find((o) => o.id === kind);
    if (!offer) return;
    let l = this.links.get(kind);
    if (l?.on && part === undefined) l.send({ do: 'start', memoryMB });
    else {
      if (!l) this.links.set(kind, (l = new Link(this, offer)));
      if (part !== undefined) l.part = part;
      l.open(memoryMB);
      for (const f of this.files) if (this.ends(offer, f)) l.show(f);
    }
    this.tell();
  }
  stop = (kind: string) => this.links.get(kind)?.send({ do: 'stop' });
  dispose() {
    for (const l of this.links.values()) l.close();
    this.links.clear();
    this.listeners.clear();
  }
  edited(key: string, edits: Edit[] | null) {
    const p = below(this.root, key);
    if (p) for (const l of this.links.values()) l.changed(p, edits);
  }

  private linkOf(key: string): [Link, string] | null {
    const p = below(this.root, key);
    if (p) for (const l of this.links.values()) if (l.on && l.texts.has(p)) return [l, p];
    return null;
  }
  /** A helper that rests comes back when it is asked; one that was stopped does not. */
  private able = (l: Link) => l.state?.phase !== 'off' || ['', 'idle'].includes(l.state.reason ?? '');
  fits(key: string): boolean {
    const l = this.linkOf(key);
    return !!l && this.able(l[0]);
  }
  triggers() {
    const l = [...this.links.values()].filter((x) => x.on && x.state);
    return { items: [...new Set(l.flatMap((x) => x.state!.triggers))], signature: [...new Set(l.flatMap((x) => x.state!.signature))] };
  }
  /** Null if nobody can answer for this text. */
  private async ask(key: string, what: string, more: object, ms?: number): Promise<Answer | null> {
    const l = this.linkOf(key);
    return l && this.able(l[0]) ? l[0].ask(l[1], what, more, ms) : null;
  }
  async complete(key: string, at: Pos, word: string, by: string) {
    const a = await this.ask(key, 'complete', { at, word, key: by }, 8000);
    return { items: a?.items ?? [], incomplete: !!a?.incomplete };
  }
  details = async (key: string, n: number): Promise<Item | null> => (await this.ask(key, 'details', { n }, 5000))?.item ?? null;
  async hover(key: string, at: Pos) {
    const a = await this.ask(key, 'hover', { at }, 5000);
    return a?.text ? { text: a.text, range: a.range } : null;
  }
  async signature(key: string, at: Pos): Promise<Signatures | null> {
    const a = await this.ask(key, 'signature', { at }, 5000);
    return a?.signatures?.length ? { signatures: a.signatures, active: a.active ?? 0, param: a.param ?? 0 } : null;
  }
  places = async (key: string, what: 'define' | 'uses', at: Pos): Promise<RawPlace[] | null> => { const a = await this.ask(key, what, { at }); return a ? (a.places ?? []) : null; };
  rename = async (key: string, at: Pos, name: string): Promise<EditFile[]> => (await this.ask(key, 'rename', { at, name }, 30_000))?.files ?? [];
  actions = async (key: string, at: Pos, end: Pos) => (await this.ask(key, 'actions', { at, end }))?.actions ?? [];
  act = async (key: string, n: number): Promise<EditFile[]> => (await this.ask(key, 'act', { n }))?.files ?? [];
}
