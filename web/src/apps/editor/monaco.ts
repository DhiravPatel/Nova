import * as monaco from 'monaco-editor/editor/editor.api.js';
import 'monaco-editor/features/bracketMatching/register.js';
import 'monaco-editor/features/caretOperations/register.js';
import 'monaco-editor/features/clipboard/register.js';
import 'monaco-editor/features/codeEditor/register.js';
import 'monaco-editor/features/codicon/register.js';
import 'monaco-editor/features/comment/register.js';
import 'monaco-editor/features/contextmenu/register.js';
import 'monaco-editor/features/cursorUndo/register.js';
import 'monaco-editor/features/diffEditor/register.js';
import 'monaco-editor/features/dnd/register.js';
import 'monaco-editor/features/find/register.js';
import 'monaco-editor/features/folding/register.js';
import 'monaco-editor/features/gotoLine/register.js';
import 'monaco-editor/features/hover/register.js';
import 'monaco-editor/features/indentation/register.js';
import 'monaco-editor/features/lineSelection/register.js';
import 'monaco-editor/features/linesOperations/register.js';
import 'monaco-editor/features/longLinesHelper/register.js';
import 'monaco-editor/features/middleScroll/register.js';
import 'monaco-editor/features/multicursor/register.js';
import 'monaco-editor/features/quickCommand/register.js';
import 'monaco-editor/features/readOnlyMessage/register.js';
import 'monaco-editor/features/smartSelect/register.js';
import 'monaco-editor/features/toggleTabFocusMode/register.js';
import 'monaco-editor/features/tokenization/register.js';
import 'monaco-editor/features/unicodeHighlighter/register.js';
import 'monaco-editor/features/wordHighlighter/register.js';
import 'monaco-editor/features/wordOperations/register.js';
import 'monaco-editor/features/wordPartOperations/register.js';
import 'monaco-editor/languages/definitions/register.all.js';
import EditorWorker from 'monaco-editor/editor/editor.worker.js?worker';
import type { Compare, Cursor, Engine, Look } from './engine.ts';

(globalThis as { MonacoEnvironment?: unknown }).MonacoEnvironment = { getWorker: () => new EditorWorker() };

// The JSON and nginx of Monaco need helpers or do not exist; colours are enough here.
monaco.languages.register({ id: 'json' });
monaco.languages.setMonarchTokensProvider('json', {
  tokenizer: {
    root: [
      [/"(?:[^"\\]|\\.)*"(?=\s*:)/, 'type'], [/"(?:[^"\\]|\\.)*"?/, 'string'], [/-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?/, 'number'], [/\b(?:true|false|null)\b/, 'keyword'],
      [/\/\/.*$/, 'comment'], [/\/\*/, 'comment', '@comment'],
    ],
    comment: [[/\*\//, 'comment', '@pop'], [/./, 'comment']],
  },
});
monaco.languages.setLanguageConfiguration('json', { brackets: [['{', '}'], ['[', ']']], autoClosingPairs: [{ open: '{', close: '}' }, { open: '[', close: ']' }, { open: '"', close: '"' }], comments: { lineComment: '//', blockComment: ['/*', '*/'] } });
monaco.languages.register({ id: 'nginx' });
monaco.languages.setMonarchTokensProvider('nginx', {
  tokenizer: {
    root: [
      [/#.*$/, 'comment'], [/"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'/, 'string'], [/\$\w+/, 'variable'], [/^(\s*)([\w.]+)/, ['', 'keyword']], [/([;{]\s*)([a-z_]\w*)/, ['', 'keyword']],
      [/\b\d+[kKmMgGsdh]?\b/, 'number'],
    ],
  },
});
monaco.languages.setLanguageConfiguration('nginx', { brackets: [['{', '}']], autoClosingPairs: [{ open: '{', close: '}' }], comments: { lineComment: '#' } });

const css = (n: string, or: string) => {
  const v = getComputedStyle(document.documentElement).getPropertyValue(n).trim();
  return /^#[0-9a-f]{6}$/i.test(v) ? v : or;
};
function colours() {
  const kind = document.documentElement.dataset['theme'];
  const c = (n: string, or: string) => css(n, or).slice(1);
  monaco.editor.defineTheme('nova', {
    base: kind === 'contrast' ? 'hc-black' : kind === 'dark' ? 'vs-dark' : 'vs',
    inherit: true,
    rules: [
      { token: '', foreground: c('--ink', '#17202c') },
      { token: 'comment', foreground: c('--soft', '#4d5b6c'), fontStyle: 'italic' },
      { token: 'string', foreground: c('--success', '#17693a') },
      { token: 'number', foreground: c('--warning', '#855000') },
      { token: 'keyword', foreground: c('--accent', '#2347b5') },
      { token: 'type', foreground: c('--info', '#0b637e') },
      { token: 'variable', foreground: c('--info', '#0b637e') },
      { token: 'tag', foreground: c('--accent', '#2347b5') },
      { token: 'attribute.name', foreground: c('--info', '#0b637e') },
    ],
    colors: {
      'editor.background': css('--panel', '#fbfcfd'), 'editor.foreground': css('--ink', '#17202c'), 'editorLineNumber.foreground': css('--soft', '#4d5b6c'), 'editorLineNumber.activeForeground': css('--ink', '#17202c'),
      'editor.selectionBackground': css('--tint', '#dfe7fb'), 'editor.lineHighlightBackground': css('--sunken', '#eff2f6'), 'editor.lineHighlightBorder': css('--sunken', '#eff2f6'), 'editorCursor.foreground': css('--accent', '#2347b5'),
      'editorWidget.background': css('--raised', '#ffffff'), 'editorWidget.foreground': css('--ink', '#17202c'), 'editorWidget.border': css('--line', '#d2d9e2'), 'input.background': css('--panel', '#fbfcfd'), 'input.foreground': css('--ink', '#17202c'),
      'focusBorder': css('--accent', '#2347b5'), 'menu.background': css('--raised', '#ffffff'), 'menu.foreground': css('--ink', '#17202c'), 'menu.selectionBackground': css('--hover', '#e6ebf1'), 'menu.selectionForeground': css('--ink', '#17202c'),
    },
  });
  monaco.editor.setTheme('nova');
}

const FONT = '"Atkinson Hyperlegible Mono Variable", ui-monospace, "SF Mono", Menlo, monospace';
let count = 0;

export function create(): Engine {
  const node = document.createElement('div');
  node.style.cssText = 'position:absolute;inset:0';
  colours();
  const shared: monaco.editor.IEditorOptions & monaco.editor.IGlobalEditorOptions = {
    fontFamily: FONT, fontSize: 14, minimap: { enabled: false }, scrollBeyondLastLine: false, automaticLayout: true, fixedOverflowWidgets: true, stickyScroll: { enabled: false },
    // Text of the server is changed only by the person: no repair of unusual line ends, no guesses.
    unusualLineTerminators: 'off', links: false, quickSuggestions: false, wordBasedSuggestions: 'off', occurrencesHighlight: 'singleFile', renderControlCharacters: true,
  };
  const ed = monaco.editor.create(node, { ...shared, model: null, theme: 'nova', padding: { top: 6 } });
  void document.fonts?.load(`14px ${FONT.split(',')[0]}`).then(() => monaco.editor.remeasureFonts());
  const mine = ++count;
  const docs = new Map<string, { model: monaco.editor.ITextModel; view: monaco.editor.ICodeEditorViewState | null; readOnly: boolean; off: monaco.IDisposable }>();
  let now: string | null = null;
  let quiet = false;
  let looks: Look = { fontSize: 14, reader: false, wrap: false };
  const options = (): monaco.editor.IEditorOptions => ({ fontSize: looks.fontSize, accessibilitySupport: looks.reader ? 'on' : 'auto', wordWrap: looks.wrap ? 'on' : 'off' });

  const e: Engine = {
    sides: true,
    onChange() {},
    onCursor() {},
    mount(el) {
      el.append(node);
      ed.layout();
    },
    has: (k) => docs.has(k),
    create(key, text, lang, o) {
      this.drop(key);
      const model = monaco.editor.createModel(text, lang, monaco.Uri.from({ scheme: 'nova', path: `/${mine}/${docs.size}-${Date.now()}` }));
      model.setEOL(monaco.editor.EndOfLineSequence.LF);
      if (o.indent) model.updateOptions({ insertSpaces: !o.indent.tabs, tabSize: o.indent.size, indentSize: o.indent.size });
      else model.detectIndentation(true, 4);
      const off = model.onDidChangeContent(() => quiet || e.onChange(key));
      docs.set(key, { model, view: null, readOnly: o.readOnly, off });
    },
    show(key) {
      if (key === now) return;
      const old = now && docs.get(now);
      if (old) old.view = ed.saveViewState();
      const d = key ? docs.get(key) : undefined;
      now = d ? key : null;
      ed.setModel(d?.model ?? null);
      if (!d) return;
      ed.updateOptions({ readOnly: d.readOnly });
      if (d.view) ed.restoreViewState(d.view);
    },
    text: (key) => docs.get(key)?.model.getValue(monaco.editor.EndOfLinePreference.LF) ?? '',
    replace(key, text) {
      const m = docs.get(key)?.model;
      if (!m || m.getValue(monaco.editor.EndOfLinePreference.LF) === text) return;
      // Only the part that differs is exchanged, so the cursor and the marks stay where they are.
      const old = m.getValue(monaco.editor.EndOfLinePreference.LF);
      let a = 0;
      const most = Math.min(old.length, text.length);
      while (a < most && old.charCodeAt(a) === text.charCodeAt(a)) a++;
      let z = 0;
      while (z < most - a && old.charCodeAt(old.length - 1 - z) === text.charCodeAt(text.length - 1 - z)) z++;
      const range = monaco.Range.fromPositions(m.getPositionAt(a), m.getPositionAt(old.length - z));
      m.pushStackElement();
      m.pushEditOperations(now === key ? ed.getSelections() : null, [{ range, text: text.slice(a, text.length - z) }], () => null);
      m.pushStackElement();
      if (m.getValue(monaco.editor.EndOfLinePreference.LF) !== text) m.setValue(text); // a pair of characters was cut
    },
    setReadOnly(key, on) {
      const d = docs.get(key);
      if (d) d.readOnly = on;
      if (now === key) ed.updateOptions({ readOnly: on });
    },
    setLanguage(key, lang) {
      const d = docs.get(key);
      if (d) monaco.editor.setModelLanguage(d.model, lang);
    },
    drop(key) {
      const d = docs.get(key);
      if (!d) return;
      if (now === key) this.show(null);
      docs.delete(key);
      d.off.dispose();
      d.model.dispose();
    },
    goTo(line, col = 1) {
      ed.setPosition({ lineNumber: line, column: col });
      ed.revealLineInCenter(line);
    },
    selection() {
      const s = ed.getSelection();
      return (s && ed.getModel()?.getValueInRange(s, monaco.editor.EndOfLinePreference.LF)) ?? '';
    },
    insert: (text) => ed.trigger('nova', 'type', { text }),
    run(what) {
      ed.focus();
      ed.trigger('nova', { find: 'actions.find', line: 'editor.action.gotoLine', undo: 'undo', redo: 'redo' }[what], null);
    },
    focus: () => ed.focus(),
    look(l) {
      looks = l;
      ed.updateOptions(options());
    },
    recolour: colours,
    compare(el, o): Compare {
      const theirs = monaco.editor.createModel(o.theirs, o.lang);
      const own = monaco.editor.createModel(o.mine, o.lang);
      const diff = monaco.editor.createDiffEditor(el, {
        ...shared, ...options(), theme: 'nova', originalEditable: false, renderMarginRevertIcon: true, useInlineViewWhenSpaceIsLimited: true, renderSideBySideInlineBreakpoint: 640, originalAriaLabel: o.label.theirs, modifiedAriaLabel: o.label.mine,
      });
      diff.setModel({ original: theirs, modified: own });
      return {
        mine: () => own.getValue(monaco.editor.EndOfLinePreference.LF),
        dispose() {
          diff.dispose();
          // The worker may still be comparing them.
          setTimeout(() => { theirs.dispose(); own.dispose(); }, 5000);
        },
      };
    },
    dispose() {
      quiet = true;
      for (const k of [...docs.keys()]) this.drop(k);
      ed.dispose();
      node.remove();
    },
  };
  ed.onDidChangeCursorSelection((c) => {
    const m = ed.getModel();
    const p = c.selection.getPosition();
    const cur: Cursor = { line: p.lineNumber, col: p.column, selected: m ? m.getValueLengthInRange(c.selection, monaco.editor.EndOfLinePreference.LF) : 0 };
    e.onCursor(cur);
  });
  return e;
}
