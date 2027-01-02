import { downloadUrl, isCancelled, NovaFault, notify, notifyFault, toFault, upload, wish, type Fault } from '@/sdk';
import type { Engine } from './engine.ts';
import { Keeper, type Kept } from './keeper.ts';
import { languageOf } from './lang.ts';
import { local, type LocalDraft } from './local.ts';
import { encode, lineOf, readRaised, type Raised, type RaisedAnswer, type RaisedWritten } from './raised.ts';
import { tidyFor, tidyText } from './tidy.ts';
import { baseName, type EditorPrefs, type FileInfo, type Form, type Saved, type ServerDraft } from './types.ts';

export interface Conflict {
  /** changed: somebody else changed the file. draft: it changed since the draft was written. exists: the name is taken. */
  kind: 'changed' | 'draft' | 'exists';
  theirs: string;
  mine: string;
  /** The version on the disk that `theirs` is. */
  file: FileInfo;
}
export interface Doc {
  path: string;
  state: 'loading' | 'ready' | 'large' | 'fault';
  fault?: Fault;
  file?: FileInfo;
  lang: string;
  form: Form;
  /** Version of the file on which the text is based; empty for a new file. */
  base: string;
  dirty: boolean;
  saving: boolean;
  /** The file changed on the disk while the text here has changes of its own, or it is gone. */
  outside?: 'changed' | 'gone';
  conflict?: Conflict;
  /** When the text was typed that came back from a draft. */
  restored?: number;
  kept?: Kept;
  keptFault?: Fault;
  raw?: boolean;
  /** FIL-13: read and saved by the Privileged Helper. Its text is never kept as a draft. */
  raised?: Raised;
  /** What the test before saving said. */
  refused?: { message: string; line: number };
  /** The service that still works with the old settings. */
  stale?: string;
  /** What to go back to if that service does not like the new ones (EDT-12). */
  former?: { kept: string; version: string };
  /** Opened by a jump into a dependency: only for reading (EDT-05). */
  dep?: boolean;
  /** Jump here as soon as the text is shown. */
  line?: number;
  col?: number;
}
export interface FoundDraft extends Form {
  id: string;
  path: string;
  base: string;
  rev: number;
  text?: string;
  size?: number;
  discardedAt?: string;
}
export interface Words {
  (key: string, vars?: Record<string, string | number>): string;
}

/** Unsaved texts of this person, from this browser and from the server, the newest of each. */
export async function findDrafts(person: string): Promise<FoundDraft[]> {
  const [here, there] = await Promise.all([local.all(person), wish<ServerDraft[]>('editor.drafts', {}).catch(() => [] as ServerDraft[])]);
  const all = new Map<string, FoundDraft>(here.map((d: LocalDraft) => [d.id, d]));
  for (const d of there) {
    const old = all.get(d.id);
    if (d.discardedAt || !old || old.rev < d.rev) all.set(d.id, d.discardedAt && old && old.rev > d.rev ? old : d);
  }
  return [...all.values()].sort((a, b) => b.rev - a.rev);
}

async function fetchText(action: string, input: unknown): Promise<string> {
  let r: Response;
  try {
    r = await fetch(downloadUrl(action, input), { credentials: 'same-origin' });
  } catch (e) {
    throw new NovaFault({ code: 'OFFLINE', message: String(e) });
  }
  if (!r.ok) {
    const b = (await r.json().catch(() => null)) as { error?: Fault } | null;
    throw new NovaFault({ status: r.status, ...(b?.error ?? { code: 'INTERNAL', message: `HTTP ${r.status}` }) });
  }
  return r.text();
}

const newId = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => b.toString(16).padStart(2, '0')).join('');

/** All open documents of one window. It knows nothing about React. */
export class Docs {
  private list: Doc[] = [];
  private listeners = new Set<() => void>();
  private keepers = new Map<string, Keeper>();
  /** Drafts that are just being claimed; keys typed meanwhile belong to the same draft. */
  private starting = new Set<string>();
  /** The text as it is in the file, to see whether something is unsaved. */
  private clean = new Map<string, string>();
  /** The text that did not pass the test, so that its mark goes with the first change. */
  private refusedText = new Map<string, string>();
  private pause = new Map<string, ReturnType<typeof setTimeout>>();
  prefs: EditorPrefs = { automaticSaving: 'off', tidy: 'project', largest: 20 << 20 };
  canWrite = true;
  canRaise = false;
  /** Asks for the reason before a protected file is written. Null: not now. */
  askRaised: (path: string) => Promise<RaisedAnswer | null> = () => Promise.resolve(null);
  /** Asks once before the first tidying. Returns whether it is wanted. */
  askTidy: (path: string, lines: number) => Promise<boolean> = () => Promise.resolve(false);
  /** Both are told before anybody else, so that no tab stands for a text that is gone. */
  onClosed: (path: string) => void = () => {};
  onMoved: (from: string, to: string) => void = () => {};
  private readonly engine: Engine;
  private readonly person: string;
  private readonly t: Words;

  constructor(engine: Engine, person: string, t: Words) {
    this.engine = engine;
    this.person = person;
    this.t = t;
    engine.onChange = (key) => this.changed(key);
  }

  get = (): Doc[] => this.list;
  on = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  };
  doc = (path: string): Doc | undefined => this.list.find((d) => d.path === path);
  private set(path: string, p: Partial<Doc>) {
    this.list = this.list.map((d) => (d.path === path ? { ...d, ...p } : d));
    this.listeners.forEach((f) => f());
  }

  // ---- open ----

  async open(path: string, at: { line?: number; col?: number } = {}, o: { encoding?: string; raw?: boolean; draft?: FoundDraft; dep?: boolean } = {}): Promise<void> {
    const old = this.doc(path);
    if (old && old.state !== 'fault' && !o.encoding && o.raw === undefined) return this.set(path, at);
    const fresh: Doc = { path, state: 'loading', lang: 'plaintext', form: { encoding: 'utf-8' }, base: '', dirty: false, saving: false, ...(o.dep ?? old?.dep ? { dep: true } : {}), ...at };
    this.list = old ? this.list.map((d) => (d.path === path ? fresh : d)) : [...this.list, fresh];
    this.listeners.forEach((f) => f());
    try {
      const drafts = o.draft ? Promise.resolve([o.draft]) : o.encoding ? Promise.resolve([]) : findDrafts(this.person);
      const file = await wish<FileInfo>('editor.open', { path, encoding: o.encoding, raw: o.raw });
      const { text, ...about } = file;
      const lang = languageOf(path, text);
      if (file.viewer) return this.set(path, { state: 'large', file: about, form: formOf(file), base: file.version, lang });
      const body = text ?? (await fetchText('editor.text', { path, encoding: file.encoding, raw: o.raw, version: file.version }));
      if (!this.doc(path)) return; // closed meanwhile
      this.begin(path, about, body, lang, !!o.raw);
      const mine = (await drafts).filter((d) => d.path === path && !d.discardedAt);
      for (const d of mine) if (await this.bringBack(path, d, about, body)) break;
    } catch (e) {
      const f = toFault(e);
      const d = f.code === 'NOT-FOUND' ? (o.draft ?? (await findDrafts(this.person)).find((x) => x.path === path && !x.discardedAt)) : undefined;
      if (d && this.doc(path)) return this.create(path, await this.textOf(d), d);
      this.set(path, { state: 'fault', fault: f });
    }
  }
  /** FIL-13: one protected file, after an identity check. `beside`: begin with an empty text if there is no such file yet. */
  async openRaised(path: string, at: { line?: number; col?: number } = {}, beside?: Raised): Promise<string> {
    const old = this.doc(path);
    if (old?.raised && old.state === 'ready') {
      this.set(path, at);
      return path;
    }
    if (old?.dirty) {
      notify({ tone: 'warning', text: this.t('raised.unsavedFirst', { name: baseName(path) }) });
      return path;
    }
    if (old) this.out(path);
    this.list = [...this.list, { path, state: 'loading', lang: 'plaintext', form: { encoding: 'utf-8' }, base: '', dirty: false, saving: false, raised: {}, ...at }];
    this.listeners.forEach((f) => f());
    try {
      const { file, text, raised } = await readRaised(path);
      if (!this.doc(path)) return path;
      // A link leads to another place; only the real file can be written.
      if (file.path !== path) {
        const there = this.doc(file.path);
        if (there) this.onClosed(path);
        else this.onMoved(path, file.path);
        this.list = there ? this.list.filter((d) => d.path !== path) : this.list.map((d) => (d.path === path ? { ...d, path: file.path } : d));
        if (there) {
          this.listeners.forEach((f) => f());
          return file.path;
        }
      }
      this.begin(file.path, file, text, languageOf(file.path, text), false, raised);
      return file.path;
    } catch (e) {
      const f = toFault(e);
      if (!this.doc(path)) return path;
      if ((f.code === 'FIL-GONE' || f.code === 'NOT-FOUND') && beside) {
        const lang = languageOf(path, '');
        this.engine.create(path, '', lang, { readOnly: false });
        this.clean.set(path, '');
        this.set(path, { state: 'ready', form: { encoding: 'utf-8', lineEnds: 'lf' }, lang, raised: beside });
      } else if (isCancelled(f)) {
        // The plain text that was open before comes back.
        if (!old || old.raised) await this.close(path);
        else {
          this.out(path);
          await this.open(path);
        }
      } else this.set(path, { state: 'fault', fault: f });
      return path;
    }
  }
  private begin(path: string, file: FileInfo, text: string, lang: string, raw: boolean, raised?: Raised) {
    const s = file.style;
    this.engine.create(path, text, lang, { readOnly: this.locked(file, raw, !!raised, this.doc(path)?.dep), indent: s?.indentWith || s?.indentSize ? { tabs: s.indentWith === 'tab', size: s.indentSize ?? s.tabWidth ?? 4 } : undefined });
    this.clean.set(path, text);
    this.set(path, { state: 'ready', file, form: formOf(file), base: file.version, lang, raw, raised, dirty: false });
  }
  /** Characters that cannot be written back as they were are only shown. */
  private locked = (f: FileInfo, raw: boolean, raised = false, dep = false) => !(raised ? this.canRaise : this.canWrite) || !f.writable || raw || !f.exact || dep;

  /** A document that does not exist as a file yet. */
  async create(path: string, text: string, draft?: FoundDraft): Promise<void> {
    if (!this.doc(path)) this.list = [...this.list, { path, state: 'loading', lang: 'plaintext', form: { encoding: 'utf-8' }, base: '', dirty: false, saving: false }];
    const lang = languageOf(path, text);
    this.engine.create(path, text, lang, { readOnly: false });
    this.clean.set(path, '');
    const form: Form = draft ? { encoding: draft.encoding, bom: draft.bom, lineEnds: draft.lineEnds } : { encoding: 'utf-8', lineEnds: 'lf' };
    this.set(path, { state: 'ready', fault: undefined, form, base: '', lang, dirty: true, restored: draft?.rev, outside: draft?.base ? 'gone' : undefined });
    if (draft) await this.keep(path, draft.id, draft.rev);
    else if (text) (await this.keep(path))?.touch();
  }

  private textOf = async (d: FoundDraft): Promise<string> => d.text ?? fetchText('editor.draft.text', { id: d.id });

  /** EDT-03: the unsaved text is there again. True if this draft now belongs to the document. */
  private async bringBack(path: string, d: FoundDraft, file: FileInfo, text: string): Promise<boolean> {
    let mine: string;
    try {
      mine = await this.textOf(d);
    } catch {
      return false;
    }
    if (!this.doc(path)) return true;
    if (mine === text) {
      void this.forget(d.id);
      return false;
    }
    if (!(await this.keep(path, d.id, d.rev))) return false; // another window has it open
    if (d.base === file.version) {
      this.engine.replace(path, mine);
      this.set(path, { restored: d.rev, dirty: true, form: { encoding: d.encoding, bom: d.bom, lineEnds: d.lineEnds } });
    } else this.set(path, { conflict: { kind: 'draft', theirs: text, mine, file } });
    return true;
  }
  private async forget(id: string) {
    await local.drop(id);
    await wish('editor.draft.discard', { id }).catch(() => {});
  }
  private async keep(path: string, id = newId(), rev = 0): Promise<Keeper | null> {
    this.keepers.get(path)?.stop();
    const k = await Keeper.begin(id, rev, () => {
      const d = this.doc(path)!;
      return { person: this.person, path, base: d.base, ...d.form, text: d.conflict?.mine ?? this.engine.text(path) };
    }, (kept, keptFault) => this.set(path, { kept, keptFault }));
    if (k && !this.doc(path)) k.stop(); // closed meanwhile
    else if (k) this.keepers.set(path, k);
    return k;
  }

  // ---- typing ----

  private isDirty = (d: Doc) => (d.base === '' && !d.raised) || this.engine.text(d.path) !== this.clean.get(d.path) || (!!d.file && JSON.stringify(formOf(d.form)) !== JSON.stringify(formOf(d.file)));
  private changed(path: string) {
    const d = this.doc(path);
    if (!d || d.state !== 'ready') return;
    const dirty = this.isDirty(d);
    if (dirty !== d.dirty) this.set(path, { dirty, ...(dirty ? {} : { restored: undefined }) });
    if (d.refused && this.engine.text(path) !== this.refusedText.get(path)) this.set(path, { refused: undefined });
    if (d.raised) return; // what stands in protected files is kept nowhere else
    const k = this.keepers.get(path);
    if (dirty) {
      if (k) k.touch();
      else if (!this.starting.has(path)) {
        this.starting.add(path);
        void this.keep(path).finally(() => this.starting.delete(path)).then(() => this.changed(path));
      }
    } else if (k) {
      this.keepers.delete(path);
      void k.discard().then(() => wish('editor.draft.discard', { id: k.id }).catch(() => {}));
    }
    clearTimeout(this.pause.get(path));
    if (dirty && this.prefs.automaticSaving === 'after-pause') this.pause.set(path, setTimeout(() => this.auto(path), 2000));
  }
  /** Saves by itself, as far as nothing has to be decided. */
  auto(path: string): void {
    const d = this.doc(path);
    if (d?.dirty && !d.raised && d.base && !d.saving && !d.conflict && !d.outside && d.file?.writable && this.canWrite) void this.save(path).catch(() => {});
  }
  setForm(path: string, f: Partial<Form>): void {
    const d = this.doc(path);
    if (!d) return;
    this.set(path, { form: { ...d.form, ...f } });
    this.changed(path);
  }

  // ---- save ----

  /** Throws a fault if the file was not written. The text stays in every case. */
  async save(path: string, o: { to?: string; over?: string; text?: string } = {}): Promise<string> {
    const d = this.doc(path);
    if (!d || d.state !== 'ready' || d.saving) return path;
    if (d.raised) return this.saveRaised(path, o);
    let text = o.text ?? this.engine.text(path);
    const rule = d.file && !o.to ? tidyFor(d.file, this.prefs.tidy) : null;
    if (rule) {
      const r = tidyText(text, rule, d.lang);
      if (r.lines && (await this.askTidy(path, r.lines))) {
        text = r.text;
        if (o.text === undefined) this.engine.replace(path, text);
      }
    }
    this.set(path, { saving: true });
    const k = this.keepers.get(path);
    await k?.hold();
    const body = new Blob([text]);
    try {
      const s = await upload<Saved>('editor.save', { path: o.to ?? path, base: o.to ? '' : (o.over ?? d.base), ...d.form, size: body.size, draft: k?.id }, body);
      const to = o.to ?? path;
      if (o.text !== undefined) this.engine.replace(path, text);
      const clean = this.engine.text(path) === text;
      this.clean.set(path, text);
      const file: FileInfo = { mode: '', owner: '', writable: true, sure: true, exact: true, ...(o.to ? {} : d.file), path: to, ...d.form, size: s.size, version: s.version, modifiedAt: s.modifiedAt, lineEnds: s.lineEnds ?? d.form.lineEnds };
      this.set(path, { saving: false, base: s.version, file, form: formOf(file), dirty: !clean, conflict: undefined, outside: undefined, restored: undefined, kept: undefined, keptFault: undefined });
      await k?.free(true, clean);
      if (clean && k) {
        k.stop();
        this.keepers.delete(path);
      }
      if (s.copy) notify({ text: this.t('save.copy', { path: s.copy }) });
      if (to !== path) this.move(path, to);
      return to;
    } catch (e) {
      const f = toFault(e);
      this.set(path, { saving: false });
      await k?.free(false, false);
      if (f.code === 'EDT-02-E1' || f.code === 'EDT-EXISTS') {
        if (f.data?.['gone']) this.set(path, { outside: 'gone' });
        else if (!o.to) await this.compare(path, f.code === 'EDT-EXISTS' ? 'exists' : 'changed');
      }
      throw f;
    }
  }
  private async saveRaised(path: string, o: { over?: string; text?: string }): Promise<string> {
    if (o.text !== undefined) this.engine.replace(path, o.text);
    const a = await this.askRaised(path);
    const d = this.doc(path);
    if (!a || !d?.raised) throw new NovaFault({ code: 'CANCELLED', message: '' });
    const text = this.engine.text(path);
    this.set(path, { saving: true, refused: undefined });
    try {
      const s = await wish<RaisedWritten>('files.elevated.save', { path, version: o.over ?? d.base, content: encode(text, d.form), ...(a.unchecked ? { unchecked: true } : {}), ...(a.reason ? { reason: a.reason } : {}) },
        { ask: { title: this.t('raised.ask', { name: baseName(path) }), body: this.t(d.raised.special ? 'raised.askSpecial' : 'raised.askBody'), verb: this.t('menu.save'), keep: this.t('raised.keep') } });
      this.wrote(path, text, s);
      return path;
    } catch (e) {
      const f = toFault(e);
      this.set(path, { saving: false });
      if (f.code === 'FIL-13-E1') {
        const line = lineOf(f);
        this.refusedText.set(path, text);
        this.set(path, { refused: { message: f.message, line }, ...(line ? { line } : {}) });
      } else if (f.code === 'FIL-13-E2') {
        if (f.data?.['gone']) this.set(path, { outside: 'gone' });
        else await this.compare(path);
      }
      throw f;
    }
  }
  private wrote(path: string, text: string, s: RaisedWritten) {
    const d = this.doc(path);
    if (!d) return;
    this.clean.set(path, text);
    const file: FileInfo = { mode: '', owner: 'root', writable: true, sure: true, exact: true, ...d.file, path, ...d.form, size: s.size, version: s.version, modifiedAt: new Date().toISOString() };
    const raised: Raised = { ...d.raised, checker: s.checker, special: s.special, service: s.service, package: s.package, beside: s.beside };
    this.set(path, { saving: false, base: s.version, file, form: formOf(file), dirty: this.engine.text(path) !== text, conflict: undefined, outside: undefined, refused: undefined, raised, ...(s.same ? {} : { stale: s.service, former: s.kept ? { kept: s.kept, version: s.version } : undefined }) });
  }
  /** One of the kept versions becomes the file again. Typed text has been decided about before. */
  async restoreRaised(path: string, id: string, reason: string): Promise<void> {
    const d = this.doc(path);
    if (!d?.raised) return;
    const s = await wish<RaisedWritten>('files.elevated.restore', { path, id, version: d.base, ...(reason ? { reason } : {}) },
      { ask: { title: this.t('raised.restoreAsk', { name: baseName(path) }), body: this.t('raised.askBody'), verb: this.t('raised.restore'), keep: this.t('raised.keep') } });
    if (!s.same) this.set(path, { stale: s.service, former: s.kept ? { kept: s.kept, version: s.version } : undefined });
    const { file, text, raised } = await readRaised(path);
    if (!this.doc(path)) return;
    this.clean.set(path, text);
    this.set(path, { base: file.version, file, form: formOf(file), raised, conflict: undefined, outside: undefined, refused: undefined, dirty: false });
    this.engine.replace(path, text);
    this.engine.setReadOnly(path, this.locked(file, false, true));
  }
  /** The service has its new settings, or the person does not want that now. */
  staleDone = (path: string): void => this.set(path, { stale: undefined, former: undefined });

  /** The document has another name now. */
  private move(from: string, to: string) {
    const text = this.engine.text(from);
    const d = this.doc(from)!;
    this.onMoved(from, to);
    this.keepers.get(from)?.stop();
    this.keepers.delete(from);
    const lang = languageOf(to, text);
    this.engine.drop(from);
    this.engine.create(to, text, lang, { readOnly: false });
    this.clean.delete(from);
    this.clean.set(to, text);
    this.list = this.list.filter((x) => x.path !== to).map((x) => (x.path === from ? { ...d, path: to, lang, dirty: false, raw: false } : x));
    this.listeners.forEach((f) => f());
  }

  /** Puts both versions side by side. */
  async compare(path: string, kind: Conflict['kind'] = 'changed'): Promise<void> {
    const d = this.doc(path);
    if (!d) return;
    try {
      if (d.raised) {
        const { file, text } = await readRaised(path);
        return this.set(path, { conflict: { kind, theirs: text, mine: this.engine.text(path), file }, outside: undefined });
      }
      const f = await wish<FileInfo>('editor.open', { path, encoding: d.form.encoding === 'utf-8' ? undefined : d.form.encoding });
      const { text, ...about } = f;
      const theirs = text ?? (await fetchText('editor.text', { path, encoding: f.encoding, version: f.version }));
      this.set(path, { conflict: { kind, theirs, mine: this.engine.text(path), file: about }, outside: undefined });
    } catch (e) {
      if (toFault(e).code === 'NOT-FOUND') this.set(path, { outside: 'gone' });
      else if (isCancelled(e)) this.set(path, { outside: 'changed' });
      else notifyFault(e);
    }
  }
  /** What the person decided in the comparison. */
  async decide(path: string, how: 'mine' | 'theirs' | 'later', text: string): Promise<void> {
    const c = this.doc(path)?.conflict;
    if (!c) return;
    if (how === 'mine') {
      this.set(path, { base: c.file.version, ...(this.doc(path)?.raised ? { conflict: undefined, dirty: true } : {}) });
      return void (await this.save(path, { over: c.file.version, text }).then(() => {}, (e: unknown) => { if (!isCancelled(e)) notifyFault(e); }));
    }
    if (how === 'later') {
      // Nothing is decided; the text stays unsaved and saving asks again.
      this.engine.replace(path, text);
      this.set(path, { conflict: undefined, dirty: true, outside: 'changed' });
      return this.keepers.get(path)?.touch();
    }
    const before = this.engine.has(path) && c.kind !== 'draft' ? this.engine.text(path) : c.mine;
    await this.drop(path);
    this.clean.set(path, c.theirs);
    this.set(path, { conflict: undefined, outside: undefined, base: c.file.version, file: c.file, form: formOf(c.file), dirty: false, restored: undefined });
    this.engine.replace(path, c.theirs);
    notify({ text: this.t('conflict.tookTheirs'), undo: () => this.engine.replace(path, before) });
  }
  private async drop(path: string) {
    const k = this.keepers.get(path);
    this.keepers.delete(path);
    if (!k) return;
    await k.discard();
    await wish('editor.draft.discard', { id: k.id }).catch(() => {});
  }
  /** Back to the text of the file. The unsaved text can be brought back. */
  async revert(path: string): Promise<void> {
    const before = this.engine.text(path);
    const clean = this.clean.get(path) ?? '';
    await this.drop(path);
    const file = this.doc(path)?.file;
    this.set(path, { restored: undefined, outside: undefined, dirty: false, ...(file ? { form: formOf(file) } : {}) });
    this.engine.replace(path, clean);
    notify({ text: this.t('draft.discarded'), undo: () => this.engine.replace(path, before) });
  }

  // ---- outside ----

  /** News of the server about an open file. */
  async news(n: { path: string; version?: string; gone?: boolean; writable?: boolean }): Promise<void> {
    const d = this.doc(n.path);
    if (!d || d.raised || d.state !== 'ready' || d.saving || !d.base || d.conflict) return;
    if (n.gone) return this.set(n.path, { outside: 'gone' });
    if (n.version === d.base) return d.outside ? this.set(n.path, { outside: undefined }) : undefined;
    if (d.dirty) return this.set(n.path, { outside: 'changed' });
    // Nothing of the person is in danger: the new text is shown at the same place.
    try {
      const f = await wish<FileInfo>('editor.open', { path: n.path, encoding: d.form.encoding === 'utf-8' ? undefined : d.form.encoding, raw: d.raw });
      const { text, ...about } = f;
      if (f.viewer) return;
      const body = text ?? (await fetchText('editor.text', { path: n.path, encoding: f.encoding, raw: d.raw, version: f.version }));
      const now = this.doc(n.path);
      if (!now || now.dirty || now.saving) return now ? this.set(n.path, { outside: 'changed' }) : undefined;
      this.clean.set(n.path, body);
      this.engine.replace(n.path, body);
      this.engine.setReadOnly(n.path, this.locked(about, !!d.raw, false, d.dep));
      this.set(n.path, { base: f.version, file: about, form: formOf(f), outside: undefined });
    } catch {
      // The next news or the next saving tells more.
    }
  }

  // ---- close ----

  /** `discard`: the person does not want the unsaved text any more. */
  async close(path: string, discard = false): Promise<void> {
    clearTimeout(this.pause.get(path));
    if (discard) await this.drop(path);
    this.out(path);
    this.onClosed(path);
    this.listeners.forEach((f) => f());
  }
  /** EDT-09-E1: the text leaves the memory of the browser. Its tab and its draft stay, and it is read again when it is looked at. */
  unload(path: string): void {
    this.out(path);
    this.listeners.forEach((f) => f());
  }
  private out(path: string) {
    clearTimeout(this.pause.get(path));
    this.keepers.get(path)?.stop();
    this.keepers.delete(path);
    this.engine.drop(path);
    this.clean.delete(path);
    this.list = this.list.filter((d) => d.path !== path);
  }
  /** Leaves the page or the window; drafts stay. */
  flush = (): void => this.keepers.forEach((k) => k.flush());
  dispose(): void {
    this.keepers.forEach((k) => k.stop());
    this.keepers.clear();
    this.pause.forEach((x) => clearTimeout(x));
    this.engine.dispose();
  }
}
const formOf = (f: Form): Form => ({ encoding: f.encoding, ...(f.bom ? { bom: true } : {}), lineEnds: f.lineEnds || 'lf' });
