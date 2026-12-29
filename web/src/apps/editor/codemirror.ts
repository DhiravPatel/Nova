import { defaultKeymap, history, historyKeymap, indentWithTab, redo, undo } from '@codemirror/commands';
import { css } from '@codemirror/lang-css';
import { html } from '@codemirror/lang-html';
import { javascript } from '@codemirror/lang-javascript';
import { json } from '@codemirror/lang-json';
import { markdown } from '@codemirror/lang-markdown';
import { python } from '@codemirror/lang-python';
import { yaml } from '@codemirror/lang-yaml';
import { bracketMatching, defaultHighlightStyle, HighlightStyle, indentUnit, StreamLanguage, syntaxHighlighting } from '@codemirror/language';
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
import { Compartment, EditorSelection, EditorState, Transaction, type Extension, type TransactionSpec } from '@codemirror/state';
import { drawSelection, EditorView, highlightActiveLine, highlightSpecialChars, keymap, lineNumbers } from '@codemirror/view';
import { tags } from '@lezer/highlight';
import type { Compare, Engine, Look } from './engine.ts';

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

// The colours are the variables of the desktop, so a new look needs nothing here.
const theme = EditorView.theme({
  '&': { height: '100%', backgroundColor: 'var(--panel)', color: 'var(--ink)' },
  '&.cm-focused': { outline: 'none' },
  '.cm-scroller': { fontFamily: 'var(--font-mono, "Atkinson Hyperlegible Mono Variable"), ui-monospace, monospace', lineHeight: '1.5' },
  '.cm-content': { caretColor: 'var(--accent)' },
  '.cm-cursor': { borderLeftColor: 'var(--accent)', borderLeftWidth: '2px' },
  '.cm-gutters': { backgroundColor: 'var(--panel)', color: 'var(--soft)', border: 'none' },
  '.cm-activeLine, .cm-activeLineGutter': { backgroundColor: 'var(--sunken)' },
  '&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground': { backgroundColor: 'var(--tint)' },
  '.cm-panels': { backgroundColor: 'var(--raised)', color: 'var(--ink)', borderColor: 'var(--line)' },
  '.cm-textfield': { fontSize: '16px', backgroundColor: 'var(--panel)', color: 'var(--ink)', border: '1px solid var(--edge)' },
  '.cm-button': { backgroundImage: 'none', backgroundColor: 'var(--raised)', color: 'var(--ink)', border: '1px solid var(--edge)', minHeight: '36px' },
  '.cm-deletedChunk .cm-chunkButtons': { position: 'static', textAlign: 'right', padding: '2px 0' },
  '.cm-chunkButtons .nova-merge': { backgroundColor: 'var(--raised)', color: 'var(--ink)', border: '1px solid var(--edge)', borderRadius: '6px', minHeight: '36px', padding: '0 8px', marginLeft: '4px', fontFamily: 'inherit', cursor: 'pointer' },
});
const colours = HighlightStyle.define([
  { tag: tags.comment, color: 'var(--soft)', fontStyle: 'italic' }, { tag: [tags.string, tags.special(tags.string)], color: 'var(--success)' }, { tag: [tags.number, tags.bool, tags.null], color: 'var(--warning)' },
  { tag: [tags.keyword, tags.tagName, tags.heading], color: 'var(--accent)' }, { tag: [tags.typeName, tags.propertyName, tags.attributeName, tags.variableName], color: 'var(--info)' },
]);

export function create(): Engine {
  const node = document.createElement('div');
  node.style.cssText = 'position:absolute;inset:0';
  const lang = new Compartment();
  const lock = new Compartment();
  const looks = new Compartment();
  let looked: Look = { fontSize: 14, reader: false, wrap: true };
  // Below 16 pixels a phone enlarges the page while typing.
  const lookOf = (): Extension => [looked.wrap ? EditorView.lineWrapping : [], EditorView.theme({ '.cm-scroller': { fontSize: `${Math.max(16, looked.fontSize)}px` } })];
  const lockOf = (on: boolean): Extension => [EditorState.readOnly.of(on), EditorView.editable.of(!on)];
  const base: Extension = [
    lineNumbers(), highlightSpecialChars(), history(), drawSelection(), EditorState.allowMultipleSelections.of(true), bracketMatching(), highlightActiveLine(), highlightSelectionMatches(), search({ top: true }),
    keymap.of([...defaultKeymap, ...historyKeymap, ...searchKeymap, indentWithTab]), theme, syntaxHighlighting(colours), syntaxHighlighting(defaultHighlightStyle, { fallback: true }),
    EditorView.contentAttributes.of({ autocorrect: 'off', autocapitalize: 'off', spellcheck: 'false' }),
  ];
  const states = new Map<string, EditorState>();
  let now: string | null = null;
  const blank = EditorState.create({ extensions: [theme, lockOf(true)] });
  const view = new EditorView({ parent: node, state: blank });
  const listen = (key: string) => EditorView.updateListener.of((u) => {
    if (now !== key) return;
    if (u.docChanged) e.onChange(key);
    if (u.docChanged || u.selectionSet) tell();
  });
  const tell = () => {
    const r = view.state.selection.main;
    const l = view.state.doc.lineAt(r.head);
    e.onCursor({ line: l.number, col: r.head - l.from + 1, selected: r.to - r.from });
  };
  const state = (key: string) => (now === key ? view.state : states.get(key));
  const change = (key: string, spec: TransactionSpec) => {
    if (now === key) view.dispatch(spec);
    else {
      const s = states.get(key);
      if (s) states.set(key, s.update(spec).state);
    }
  };

  const e: Engine = {
    sides: false,
    onChange() {},
    onCursor() {},
    mount: (el) => el.append(node),
    has: (k) => now === k || states.has(k),
    create(key, text, l, o) {
      this.drop(key);
      const unit = o.indent ? (o.indent.tabs ? '\t' : ' '.repeat(o.indent.size)) : /^\t/m.test(text) ? '\t' : '  ';
      states.set(key, EditorState.create({ doc: text, extensions: [base, indentUnit.of(unit), EditorState.tabSize.of(o.indent?.size ?? 4), lang.of(language(l)), lock.of(lockOf(o.readOnly)), looks.of(lookOf()), listen(key)] }));
    },
    show(key) {
      if (key === now) return;
      if (now) states.set(now, view.state);
      const s = key ? states.get(key) : undefined;
      now = s ? key : null;
      if (s) states.delete(key!);
      view.setState(s ?? blank);
      if (s) {
        view.dispatch({ effects: looks.reconfigure(lookOf()) });
        tell();
      }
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
      if (now !== key) e.onChange(key);
    },
    setReadOnly: (key, on) => change(key, { effects: lock.reconfigure(lockOf(on)) }),
    setLanguage: (key, l) => change(key, { effects: lang.reconfigure(language(l)) }),
    drop(key) {
      if (now === key) this.show(null);
      states.delete(key);
    },
    goTo(line, col = 1) {
      const l = view.state.doc.line(Math.min(Math.max(1, line), view.state.doc.lines));
      const at = Math.min(l.to, l.from + col - 1);
      view.dispatch({ selection: EditorSelection.cursor(at), effects: EditorView.scrollIntoView(at, { y: 'center' }) });
    },
    selection: () => view.state.sliceDoc(view.state.selection.main.from, view.state.selection.main.to),
    insert(text) {
      view.dispatch(view.state.replaceSelection(text), { userEvent: 'input.type' });
      view.focus();
    },
    run(what) {
      ({ find: openSearchPanel, line: gotoLine, undo, redo })[what](view);
      if (what === 'undo' || what === 'redo') view.focus();
    },
    focus: () => view.focus(),
    look(l) {
      looked = l;
      if (now) view.dispatch({ effects: looks.reconfigure(lookOf()) });
    },
    recolour() {},
    compare(el, o): Compare {
      const v = new EditorView({
        parent: el,
        state: EditorState.create({ doc: o.mine, extensions: [base, language(o.lang), looks.of(lookOf()), EditorView.contentAttributes.of({ 'aria-label': o.label.mine }), unifiedMergeView({ original: o.theirs, mergeControls: (type, run) => {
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
      now = null;
      states.clear();
      view.destroy();
      node.remove();
    },
  };
  return e;
}
