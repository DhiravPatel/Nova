import { autocompletion, closeBrackets, closeBracketsKeymap, completionKeymap, insertCompletionText, pickedCompletion, snippet, startCompletion, type Completion } from '@codemirror/autocomplete';
import { defaultKeymap, history, historyKeymap, indentWithTab, redo, undo } from '@codemirror/commands';
import { css } from '@codemirror/lang-css';
import { html } from '@codemirror/lang-html';
import { javascript } from '@codemirror/lang-javascript';
import { json } from '@codemirror/lang-json';
import { markdown } from '@codemirror/lang-markdown';
import { python } from '@codemirror/lang-python';
import { yaml } from '@codemirror/lang-yaml';
import { bracketMatching, foldGutter, foldKeymap, indentUnit, StreamLanguage } from '@codemirror/language';
import { dockerFile } from '@codemirror/legacy-modes/mode/dockerfile';
import { go } from '@codemirror/legacy-modes/mode/go';
import { nginx } from '@codemirror/legacy-modes/mode/nginx';
import { properties } from '@codemirror/legacy-modes/mode/properties';
import { ruby } from '@codemirror/legacy-modes/mode/ruby';
import { shell } from '@codemirror/legacy-modes/mode/shell';
import { standardSQL } from '@codemirror/legacy-modes/mode/sql';
import { xml } from '@codemirror/legacy-modes/mode/xml';
import { unifiedMergeView } from '@codemirror/merge';
import { gotoLine, highlightSelectionMatches, openSearchPanel, search, searchKeymap } from '@codemirror/search';
import { Annotation, Compartment, EditorSelection, EditorState, StateEffect, StateField, Transaction, type ChangeSet, type Extension, type Text, type TransactionSpec } from '@codemirror/state';
import { Decoration, drawSelection, EditorView, highlightActiveLine, highlightSpecialChars, highlightWhitespace, hoverTooltip, keymap, lineNumbers, scrollPastEnd, showTooltip, type DecorationSet, type Tooltip } from '@codemirror/view';
import { theme, highlighting } from '@/shared/code';
import { LONG, type Compare, type Edit, type Engine, type Item, type Look, type Mark, type Pos } from './engine.ts';
import { palette } from './palette.ts';

function language(lang: string): Extension {
  switch (lang) {
    case 'javascript': return javascript({ jsx: true });
    case 'typescript': return javascript({ jsx: true, typescript: true });
    case 'json': return json();
    case 'yaml': return yaml();
    case 'html': return html();
    case 'css': case 'scss': case 'less': return css();
    case 'python': return python();
    case 'markdown': return markdown();
    case 'shell': return StreamLanguage.define(shell);
    case 'nginx': return StreamLanguage.define(nginx);
    case 'ini': return StreamLanguage.define(properties);
    case 'dockerfile': return StreamLanguage.define(dockerFile);
    case 'go': return StreamLanguage.define(go);
    case 'ruby': return StreamLanguage.define(ruby);
    case 'sql': return StreamLanguage.define(standardSQL);
    case 'xml': return StreamLanguage.define(xml);
    default: return [];
  }
}

/** What modal editing adds (see modal.ts). */
export interface Modal {
  keys(run: { save(): void; close(): void }): Extension;
}

const copied = Annotation.define<boolean>();
const setMarks = StateEffect.define<{ from: number; to: number; mark: Mark }[]>();
const markField = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(d, tr) {
    let now = d.map(tr.changes);
    for (const e of tr.effects) if (e.is(setMarks)) now = Decoration.set(e.value.filter((m) => m.to > m.from).map((m) => Decoration.mark({ class: m.mark.unused ? 'nova-unused' : `nova-${m.mark.severity}`, mark: m.mark }).range(m.from, m.to)), true);
    return now;
  },
  provide: (f) => EditorView.decorations.from(f),
});
const setSigns = StateEffect.define<Tooltip | null>();
const signField = StateField.define<Tooltip | null>({
  create: () => null,
  update(t, tr) {
    for (const e of tr.effects) if (e.is(setSigns)) return e.value;
    return t && tr.docChanged ? { ...t, pos: tr.changes.mapPos(t.pos) } : t;
  },
  provide: (f) => showTooltip.from(f),
});
const wave = (c: string) => ({ textDecoration: `underline wavy var(--${c})`, textUnderlineOffset: '3px' });
const extra = EditorView.theme({
  '.nova-error': wave('danger'), '.nova-warning': wave('warning'), '.nova-info': wave('info'), '.nova-unused': { opacity: '0.65' },
  '.cm-tooltip': { backgroundColor: 'var(--raised)', color: 'var(--ink)', border: '1px solid var(--edge)', borderRadius: '6px', maxWidth: 'min(36rem, 90vw)' },
  '.nova-tip': { padding: '6px 10px', whiteSpace: 'pre-wrap', overflowWrap: 'anywhere', maxHeight: '14rem', overflow: 'auto' },
  '.cm-tooltip-autocomplete ul li[aria-selected]': { backgroundColor: 'var(--accent)', color: 'var(--on-accent)' },
  '.cm-completionDetail': { color: 'inherit', opacity: '0.8', fontStyle: 'normal', marginLeft: '1em' },
  '.nova-ruler': { position: 'absolute', top: '0', bottom: '0', width: '1px', backgroundColor: 'var(--line)', pointerEvents: 'none' },
});
/** Markdown of somebody else is shown as plain words here. */
const tip = (text: string) => {
  const el = document.createElement('div');
  el.className = 'nova-tip';
  el.textContent = text.replace(/^```.*$/gm, '').replace(/!?\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/(\*\*|__|`)/g, '').replace(/\n{3,}/g, '\n\n').trim();
  return el;
};
const posOf = (d: Text, at: number): Pos => { const l = d.lineAt(at); return { line: l.number - 1, character: at - l.from }; };
const offset = (d: Text, line: number, col: number) => { const l = d.line(Math.min(Math.max(1, line + 1), d.lines)); return Math.min(l.to, l.from + Math.max(0, col)); };
const changesOf = (d: Text, edits: Edit[]) => edits.map((x) => ({ from: offset(d, x.line, x.col), to: offset(d, x.endLine, x.endCol), insert: x.text }));
const kinds = ['', 'text', 'method', 'function', 'function', 'property', 'variable', 'class', 'interface', 'namespace', 'property', 'constant', 'constant', 'enum', 'keyword', 'text', 'constant', 'text', 'text', 'text', 'enum', 'constant', 'class', 'type', 'keyword', 'type'];

interface Part { node: HTMLElement; view: EditorView; key: string | null }

export function create(modal?: Modal): Engine {
  const [lang, lock, looks, tab, gutter] = [new Compartment(), new Compartment(), new Compartment(), new Compartment(), new Compartment()];
  let looked: Look = { fontSize: 14, reader: false, wrap: true };
  const touch = !!globalThis.matchMedia?.('(pointer: coarse)').matches;
  const numbers = (): Extension => {
    const how = looked.lineNumbers ?? 'on';
    return how === 'off' ? [] : lineNumbers(how === 'relative' ? { formatNumber: (n, s) => { const here = s.doc.lineAt(s.selection.main.head).number; return String(n === here || n > s.doc.lines ? n : Math.abs(n - here)); } } : {});
  };
  const ruler = (cols: number[]): Extension => EditorView.theme(cols.length ? { '.cm-content': { backgroundImage: cols.map(() => 'linear-gradient(var(--line), var(--line))').join(','), backgroundSize: '1px 100%', backgroundRepeat: 'no-repeat', backgroundPosition: cols.map((c) => `calc(${c}ch + 6px) 0`).join(',') } } : {});
  // Below 16 pixels a phone enlarges the page while typing.
  const lookOf = (): Extension => [
    looked.wrap ? EditorView.lineWrapping : [], looked.whitespace && looked.whitespace !== 'none' ? highlightWhitespace() : [], looked.scrollPast ? scrollPastEnd() : [], looked.folding !== false && !touch ? foldGutter() : [], ruler(looked.rulers ?? []),
    looked.autoClose === false ? [] : closeBrackets(),
    EditorView.theme({
      '.cm-scroller': { fontSize: `${touch ? Math.max(16, looked.fontSize) : looked.fontSize}px`, letterSpacing: `${looked.letterSpacing ?? 0}px`, ...(looked.lineHeight ? { lineHeight: String(looked.lineHeight) } : {}), ...(looked.font ? { fontFamily: `${looked.font}, ui-monospace, monospace` } : {}) },
      '.cm-cursorLayer': looked.cursorBlink === false ? { animation: 'none !important' } : {},
    }),
  ];
  const lockOf = (on: boolean): Extension => [EditorState.readOnly.of(on), EditorView.editable.of(!on)];
  const indentOf = (unit: string, size: number): Extension => [indentUnit.of(unit), EditorState.tabSize.of(size)];
  const base: Extension = [
    modal?.keys({ save: () => e.onWanted('save'), close: () => e.onWanted('close') }) ?? [],
    highlightSpecialChars(), history(), drawSelection(), EditorState.allowMultipleSelections.of(true), bracketMatching(), highlightActiveLine(), highlightSelectionMatches(), search({ top: true }), markField, signField, extra,
    keymap.of([
      { key: 'F12', run: () => want('define') }, { key: 'Shift-F12', run: () => want('uses') }, { key: 'F2', run: () => want('rename') }, { key: 'Mod-.', run: () => want('actions') }, { key: 'F8', run: () => next() },
      { key: 'Escape', run: (v) => { if (!v.state.field(signField)) return false; v.dispatch({ effects: setSigns.of(null) }); return true; } },
      ...closeBracketsKeymap, ...completionKeymap, ...foldKeymap, ...defaultKeymap, ...historyKeymap, ...searchKeymap, indentWithTab,
    ]), theme, highlighting,
    EditorView.contentAttributes.of({ autocorrect: 'off', autocapitalize: 'off', spellcheck: 'false' }),
    EditorView.domEventHandlers({
      mousedown(ev, v) {
        if (!(ev.ctrlKey || ev.metaKey) || ev.button) return false;
        const p = v.posAtCoords({ x: ev.clientX, y: ev.clientY });
        if (p === null) return false;
        v.dispatch({ selection: EditorSelection.cursor(p) });
        want('define');
        return true;
      },
      focus(_, v) {
        for (const [n, p] of parts) if (p.view === v && n !== at) {
          at = n;
          e.onPane(n);
          tell(p);
        }
        return false;
      },
    }),
  ];
  /** Texts that no part shows. */
  const states = new Map<string, EditorState>();
  const marked = new Map<string, Mark[]>();
  const parts = new Map<number, Part>();
  let at = 0;
  let helper: Engine['helper'] = null;
  const blank = () => EditorState.create({ extensions: [theme, lockOf(true)] });
  const want = (w: Parameters<Engine['onWanted']>[0]) => { e.onWanted(w); return true; };
  const here = () => parts.get(at);
  const shownBy = (key: string) => [...parts.values()].filter((p) => p.key === key);
  const next = () => {
    const v = here()?.view;
    const head = v?.state.selection.main.head ?? 0;
    const l: number[] = [];
    v?.state.field(markField, false)?.between(0, v.state.doc.length, (from) => void l.push(from));
    const to = l.find((x) => x > head) ?? l[0];
    if (v && to !== undefined) v.dispatch({ selection: EditorSelection.cursor(to), scrollIntoView: true });
    return true;
  };
  const tell = (p: Part) => {
    const r = p.view.state.selection.main;
    const l = p.view.state.doc.lineAt(r.head);
    e.onCursor({ line: l.number, col: r.head - l.from + 1, selected: r.to - r.from });
  };
  /** One after the other from the end, so that each fits the old text. */
  const editsOf = (old: Text, c: ChangeSet): Edit[] => {
    const l: Edit[] = [];
    c.iterChanges((from, to, _a, _b, text) => {
      const [a, b] = [posOf(old, from), posOf(old, to)];
      l.unshift({ line: a.line, col: a.character, endLine: b.line, endCol: b.character, text: text.toString() });
    });
    return l;
  };
  const askSigns = (key: string, v: EditorView) => {
    const pos = v.state.selection.main.head;
    void helper?.signature(key, posOf(v.state.doc, pos)).then((s) => {
      const x = s?.signatures[s.active] ?? s?.signatures[0];
      if (v.state.selection.main.head !== pos && !x) return;
      const q = x?.params[s!.param];
      const show = () => {
        const dom = tip('');
        if (!x) return { dom };
        const b = document.createElement('b');
        b.textContent = q ? x.label.slice(q.from, q.to) : '';
        dom.append(q ? x.label.slice(0, q.from) : x.label, b, q ? x.label.slice(q.to) : '');
        return { dom };
      };
      v.dispatch({ effects: setSigns.of(x ? { pos, above: true, create: show } : null) });
    }, () => {});
  };
  const listen = (key: string) => EditorView.updateListener.of((u) => {
    const p = [...parts.values()].find((x) => x.view === u.view);
    if (p?.key !== key) return;
    if (u.docChanged && !u.transactions.some((t) => t.annotation(copied))) {
      // The other parts with this text follow. Each change is undone where it was made.
      for (const o of shownBy(key)) if (o !== p) o.view.dispatch({ changes: u.changes, annotations: [copied.of(true), Transaction.addToHistory.of(false)] });
      e.onEdits(key, editsOf(u.startState.doc, u.changes));
      e.onChange(key);
      let typed = '';
      u.changes.iterChanges((_a, _b, _c, _d, t) => { typed += t.toString(); });
      const signs = helper?.fits(key) && u.transactions.some((t) => t.isUserEvent('input.type')) ? helper.triggers().signature : [];
      if (signs.includes(typed.slice(-1)) || (typed && u.state.field(signField))) setTimeout(() => askSigns(key, u.view));
      else if (typed === ')' && u.state.field(signField)) setTimeout(() => u.view.dispatch({ effects: setSigns.of(null) }));
    }
    if (u.selectionSet && looked.lineNumbers === 'relative' && u.state.doc.lineAt(u.state.selection.main.head).number !== u.startState.doc.lineAt(Math.min(u.startState.selection.main.head, u.startState.doc.length)).number) setTimeout(() => u.view.dispatch({ effects: gutter.reconfigure(numbers()) }));
    if ((u.docChanged || u.selectionSet) && p === here()) tell(p);
    if (u.viewportChanged && p === here()) e.onScroll(top(u.view));
  });
  const top = (v: EditorView) => v.state.doc.lineAt(v.lineBlockAtHeight(v.scrollDOM.scrollTop).from).number;
  const apply = (key: string, x: Item): Completion => ({
    label: x.label, detail: x.detail && x.detail.length < 60 ? x.detail : undefined, type: kinds[x.kind ?? 1], sortText: x.sort,
    info: async () => {
      const d = x.docs ? x : await helper?.details(key, x.n).catch(() => null);
      return d?.docs || d?.detail ? { dom: tip([d.detail, d.docs].filter(Boolean).join('\n')) } : null;
    },
    apply: (v, c, from, to) => {
      const text = x.edit?.text ?? x.insert ?? x.label;
      const [a, b] = x.edit ? [offset(v.state.doc, x.edit.line, x.edit.col), Math.max(to, offset(v.state.doc, x.edit.endLine, x.edit.endCol))] : [from, to];
      // Names of places are written as in the protocol: ${1:name}, $0.
      if (x.snippet) snippet(text.replace(/\$(\d+)/g, '${$1}').replace(/\\([$}\\])/g, '$1'))(v, c, a, b);
      else v.dispatch({ ...insertCompletionText(v.state, text, a, b), annotations: pickedCompletion.of(c) });
      void (x.more ? Promise.resolve(x) : helper?.details(key, x.n))?.then((d) => { if (d?.more?.length) v.dispatch({ changes: changesOf(v.state.doc, d.more) }); }, () => {});
    },
  });
  const help = (key: string): Extension => [
    autocompletion({
      activateOnTyping: true, override: [async (c) => {
        if (!helper?.fits(key) || looked.suggest === false || c.state.doc.length > LONG) return null;
        const w = c.matchBefore(/[\p{L}\p{N}_$]*$/u);
        const before = c.state.sliceDoc(Math.max(0, c.pos - 1), c.pos);
        const by = !w?.text && helper.triggers().items.includes(before) ? before : '';
        if (!c.explicit && !by && !w?.text) return null;
        const r = await helper.complete(key, posOf(c.state.doc, c.pos), w?.text ?? '', by).catch(() => null);
        return r?.items.length ? { from: w?.from ?? c.pos, options: r.items.map((x) => apply(key, x)), validFor: r.incomplete ? undefined : /^[\p{L}\p{N}_$]*$/u } : null;
      }],
    }),
    hoverTooltip(async (v, pos) => {
      const wrong: string[] = [];
      v.state.field(markField).between(pos, pos, (_a, _b, d) => void wrong.push((d.spec as { mark: Mark }).mark.message));
      const h = helper?.fits(key) ? await helper.hover(key, posOf(v.state.doc, pos)).catch(() => null) : null;
      const text = [...wrong, h?.text].filter(Boolean).join('\n\n');
      return text ? { pos, above: true, create: () => ({ dom: tip(text) }) } : null;
    }),
  ];
  const paint = (key: string) => {
    for (const p of shownBy(key)) {
      const d = p.view.state.doc;
      p.view.dispatch({ effects: setMarks.of((marked.get(key) ?? []).map((m) => {
        const from = offset(d, m.line - 1, (m.col || 1) - 1);
        const exact = m.endLine > m.line || (m.endLine === m.line && m.endCol > m.col);
        const word = p.view.state.wordAt(from);
        return { from: exact ? from : (word?.from ?? d.lineAt(from).from), to: exact ? offset(d, m.endLine - 1, m.endCol - 1) : (word?.to ?? d.lineAt(from).to), mark: m };
      })) });
    }
  };
  const part = (n: number): Part => {
    const old = parts.get(n);
    if (old) return old;
    const node = document.createElement('div');
    node.style.cssText = 'position:absolute;inset:0';
    const p: Part = { node, view: new EditorView({ parent: node, state: blank() }), key: null };
    parts.set(n, p);
    p.view.scrollDOM.addEventListener('scroll', () => p === here() && p.key && e.onScroll(top(p.view)), { passive: true });
    dress(p);
    return p;
  };
  /** Other colours than those of the desktop. */
  const dress = (p: Part) => {
    const c = palette(looked.colours);
    for (const k of Object.keys(palette('light')!)) if (c) p.node.style.setProperty(`--${k}`, c[k as keyof typeof c]); else p.node.style.removeProperty(`--${k}`);
  };
  const state = (key: string) => shownBy(key)[0]?.view.state ?? states.get(key);
  /** In one part; the others follow by themselves if the text changes. */
  const change = (key: string, spec: TransactionSpec) => {
    const p = shownBy(key)[0];
    if (p) return p.view.dispatch(spec);
    const s = states.get(key);
    if (!s) return;
    const tr = s.update(spec);
    states.set(key, tr.state);
    if (!tr.docChanged) return;
    e.onEdits(key, editsOf(s.doc, tr.changes));
    e.onChange(key);
  };
  /** Settings of a text, in every part that shows it. */
  const set = (key: string, effects: StateEffect<unknown>) => {
    const l = shownBy(key);
    if (l.length) l.forEach((p) => p.view.dispatch({ effects }));
    else change(key, { effects });
  };

  const e: Engine = {
    sides: false,
    onChange() {},
    onCursor() {},
    onPane() {},
    onScroll() {},
    onWanted() {},
    onEdits() {},
    get helper() { return helper; },
    set helper(h) { helper = h; },
    mount(el, n = 0) {
      const p = part(n);
      if (p.node.parentNode !== el) el.append(p.node);
    },
    unmount(n) {
      const p = parts.get(n);
      if (!p) return;
      this.show(null, n);
      parts.delete(n);
      p.view.destroy();
      p.node.remove();
      if (at === n) at = 0;
    },
    use(n) {
      at = n;
      const p = here();
      if (p?.key) tell(p);
    },
    has: (k) => states.has(k) || shownBy(k).length > 0,
    create(key, text, l, o) {
      const back = [...parts].filter(([, p]) => p.key === key).map(([n]) => n);
      this.drop(key);
      const unit = o.indent ? (o.indent.tabs ? '\t' : ' '.repeat(o.indent.size)) : /^\t/m.test(text) ? '\t' : '  ';
      states.set(key, EditorState.create({ doc: text, extensions: [gutter.of(numbers()), base, tab.of(indentOf(unit, o.indent?.size ?? 4)), lang.of(language(l)), lock.of(lockOf(o.readOnly)), looks.of(lookOf()), help(key), listen(key)] }));
      back.forEach((n) => this.show(key, n));
    },
    show(key, n = 0) {
      const p = part(n);
      if (key === p.key && (!key || state(key))) return;
      const old = p.key;
      const last = p.view.state;
      const s = key ? state(key) : undefined;
      p.key = s ? key : null;
      if (old && !shownBy(old).length) states.set(old, last);
      if (s) states.delete(key!);
      p.view.setState(s ?? blank());
      if (!s) return;
      p.view.dispatch({ effects: [looks.reconfigure(lookOf()), gutter.reconfigure(numbers())] });
      paint(key!);
      if (n === at) tell(p);
    },
    text: (key) => state(key)?.doc.toString() ?? '',
    replace(key, text) {
      const s = state(key);
      if (!s) return;
      const old = s.doc.toString();
      if (old === text) return;
      let a = 0;
      const most = Math.min(old.length, text.length);
      while (a < most && old.charCodeAt(a) === text.charCodeAt(a)) a++;
      let z = 0;
      while (z < most - a && old.charCodeAt(old.length - 1 - z) === text.charCodeAt(text.length - 1 - z)) z++;
      change(key, { changes: { from: a, to: old.length - z, insert: text.slice(a, text.length - z) }, annotations: Transaction.userEvent.of('input') });
    },
    edit(key, edits) {
      const s = state(key);
      if (s && edits.length) change(key, { changes: changesOf(s.doc, edits), annotations: Transaction.userEvent.of('input') });
    },
    setReadOnly: (key, on) => set(key, lock.reconfigure(lockOf(on))),
    setLanguage: (key, l) => set(key, lang.reconfigure(language(l))),
    setIndent: (key, o) => set(key, tab.reconfigure(indentOf(o.tabs ? '\t' : ' '.repeat(o.size), o.size))),
    drop(key) {
      for (const [n, p] of parts) if (p.key === key) this.show(null, n);
      states.delete(key);
      marked.delete(key);
    },
    goTo(line, col = 1) {
      const view = here()?.view;
      if (!view) return;
      const l = view.state.doc.line(Math.min(Math.max(1, line), view.state.doc.lines));
      const to = Math.min(l.to, l.from + col - 1);
      view.dispatch({ selection: EditorSelection.cursor(to), effects: EditorView.scrollIntoView(to, { y: 'center' }) });
    },
    selection: () => { const s = here()?.view.state; return s ? s.sliceDoc(s.selection.main.from, s.selection.main.to) : ''; },
    spot() {
      const p = here();
      if (!p?.key) return null;
      const s = p.view.state;
      const r = s.selection.main;
      const w = s.wordAt(r.head);
      return { key: p.key, at: posOf(s.doc, r.empty ? r.head : r.from), end: posOf(s.doc, r.to), word: w ? s.sliceDoc(w.from, w.to) : '' };
    },
    top: () => { const v = here()?.view; return v ? top(v) : 1; },
    scrollTo(line) {
      const v = here()?.view;
      if (v) v.dispatch({ effects: EditorView.scrollIntoView(v.state.doc.line(Math.min(Math.max(1, line), v.state.doc.lines)).from, { y: 'start' }) });
    },
    insert(text) {
      const v = here()?.view;
      if (!v) return;
      v.dispatch(v.state.replaceSelection(text), { userEvent: 'input.type' });
      v.focus();
    },
    run(what) {
      const v = here()?.view;
      if (!v) return;
      const all = { find: openSearchPanel, line: gotoLine, undo, redo, suggest: startCompletion, hover: () => false, nextProblem: next };
      all[what](v);
      if (what !== 'find' && what !== 'line') v.focus();
    },
    focus: () => here()?.view.focus(),
    look(l) {
      looked = l;
      for (const p of parts.values()) {
        dress(p);
        if (p.key) p.view.dispatch({ effects: [looks.reconfigure(lookOf()), gutter.reconfigure(numbers())] });
      }
    },
    recolour() {},
    marks(key, list) {
      marked.set(key, list);
      paint(key);
    },
    compare(el, o): Compare {
      const v = new EditorView({
        parent: el,
        state: EditorState.create({ doc: o.mine, extensions: [lineNumbers(), base, language(o.lang), looks.of(lookOf()), EditorView.contentAttributes.of({ 'aria-label': o.label.mine }), unifiedMergeView({ original: o.theirs, mergeControls: (type, run) => {
          const b = document.createElement('button');
          b.type = 'button';
          b.textContent = type === 'accept' ? o.label.keep : o.label.take;
          b.className = 'nova-merge';
          b.onmousedown = run;
          b.onclick = (ev) => ev.detail === 0 && run(ev); // keyboard and screen readers
          return b;
        } })] }),
      });
      return { mine: () => v.state.doc.toString(), dispose: () => v.destroy() };
    },
    dispose() {
      for (const p of parts.values()) {
        p.key = null;
        p.view.destroy();
        p.node.remove();
      }
      parts.clear();
      states.clear();
    },
  };
  return e;
}
