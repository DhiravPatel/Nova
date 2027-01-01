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
import 'monaco-editor/features/gotoError/register.js';
import 'monaco-editor/features/parameterHints/register.js';
import 'monaco-editor/features/quickCommand/register.js';
import 'monaco-editor/features/readOnlyMessage/register.js';
import 'monaco-editor/features/smartSelect/register.js';
import 'monaco-editor/features/snippet/register.js';
import 'monaco-editor/features/stickyScroll/register.js';
import 'monaco-editor/features/suggest/register.js';
import 'monaco-editor/features/toggleTabFocusMode/register.js';
import 'monaco-editor/features/tokenization/register.js';
import 'monaco-editor/features/unicodeHighlighter/register.js';
import 'monaco-editor/features/wordHighlighter/register.js';
import 'monaco-editor/features/wordOperations/register.js';
import 'monaco-editor/features/wordPartOperations/register.js';
import 'monaco-editor/languages/definitions/register.all.js';
import { tr } from '@/i18n';
import EditorWorker from 'monaco-editor/editor/editor.worker.js?worker';
import { LONG, type Compare, type Cursor, type Edit, type Engine, type Item, type Look, type Wanted } from './engine.ts';
import { palette, type Colours } from './palette.ts';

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

function colours(own: Look['colours']) {
  const chosen = palette(own);
  const kind = chosen ? own : document.documentElement.dataset['theme'];
  const css = (n: string, or: string) => {
    const v = chosen?.[n.slice(2) as keyof Colours] ?? getComputedStyle(document.documentElement).getPropertyValue(n).trim();
    return /^#[0-9a-f]{6}$/i.test(v) ? v : or;
  };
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

type Model = monaco.editor.ITextModel;
type View = monaco.editor.IStandaloneCodeEditor;
const LF = monaco.editor.EndOfLinePreference.LF;
const toRange = (x: Omit<Edit, 'text'>) => new monaco.Range(x.line + 1, x.col + 1, x.endLine + 1, x.endCol + 1);

/** Which engine a text belongs to. The providers below are made once for the page. */
const owners = new Map<string, { engine: Engine; key: string }>();
const ownerOf = (m: Model) => {
  const o = owners.get(m.uri.toString());
  return o?.engine.helper?.fits(o.key) ? { ...o, helper: o.engine.helper } : null;
};
const K = monaco.languages.CompletionItemKind;
/** By the numbers of the protocol. */
const kinds = [K.Text, K.Text, K.Method, K.Function, K.Constructor, K.Field, K.Variable, K.Class, K.Interface, K.Module, K.Property, K.Unit, K.Value, K.Enum, K.Keyword, K.Snippet, K.Color, K.File, K.Reference, K.Folder, K.EnumMember, K.Constant, K.Struct, K.Event, K.Operator, K.TypeParameter];
/** Documentation is Markdown of somebody else: no links that lead away, no pictures, no HTML. */
const words = (value: string): monaco.IMarkdownString => ({ value: value.replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/\[([^\]]*)\]\([^)]*\)/g, '$1'), isTrusted: false, supportHtml: false });
type Suggestion = monaco.languages.CompletionItem & { mine: Item; owner: string };
const everywhere: monaco.languages.LanguageSelector = { scheme: 'nova' };
const signs = { items: ['.', '"', "'", '/', '<', '@', ':', '#', '>'], signature: ['(', ','] };
monaco.languages.registerCompletionItemProvider(everywhere, {
  triggerCharacters: signs.items,
  async provideCompletionItems(model, position, context) {
    const o = ownerOf(model);
    const by = context.triggerCharacter ?? '';
    if (!o || (by && !o.helper.triggers().items.includes(by))) return { suggestions: [] };
    const w = model.getWordUntilPosition(position);
    const r = await o.helper.complete(o.key, { line: position.lineNumber - 1, character: position.column - 1 }, w.word, by).catch(() => ({ items: [], incomplete: false }));
    const range = new monaco.Range(position.lineNumber, w.startColumn, position.lineNumber, position.column);
    return {
      incomplete: r.incomplete,
      suggestions: r.items.map((x): Suggestion => ({
        label: { label: x.label, description: x.detail && x.detail.length < 80 ? x.detail : undefined }, kind: kinds[x.kind ?? 1] ?? K.Text, insertText: x.edit?.text ?? x.insert ?? x.label, detail: x.detail, sortText: x.sort, filterText: x.filter,
        range: x.edit ? toRange(x.edit) : range, insertTextRules: x.snippet ? monaco.languages.CompletionItemInsertTextRule.InsertAsSnippet : undefined,
        additionalTextEdits: x.more?.map((e) => ({ range: toRange(e), text: e.text })), tags: x.old ? [monaco.languages.CompletionItemTag.Deprecated] : undefined,
        documentation: x.docs ? words(x.docs) : undefined, mine: x, owner: model.uri.toString(),
      })),
    };
  },
  async resolveCompletionItem(item) {
    const { mine, owner } = item as Suggestion;
    const o = owners.get(owner);
    const d = mine.docs ? null : await o?.engine.helper?.details(o.key, mine.n).catch(() => null);
    return d ? { ...item, detail: d.detail ?? item.detail, documentation: d.docs ? words(d.docs) : undefined, additionalTextEdits: d.more?.map((e) => ({ range: toRange(e), text: e.text })) ?? item.additionalTextEdits } : item;
  },
});
monaco.languages.registerHoverProvider(everywhere, {
  async provideHover(model, p) {
    const o = ownerOf(model);
    const h = await o?.helper.hover(o.key, { line: p.lineNumber - 1, character: p.column - 1 }).catch(() => null);
    return h?.text ? { contents: [words(h.text)], range: h.range && new monaco.Range(h.range.start.line + 1, h.range.start.character + 1, h.range.end.line + 1, h.range.end.character + 1) } : null;
  },
});
monaco.languages.registerSignatureHelpProvider(everywhere, {
  signatureHelpTriggerCharacters: signs.signature, signatureHelpRetriggerCharacters: [','],
  async provideSignatureHelp(model, p) {
    const o = ownerOf(model);
    const s = await o?.helper.signature(o.key, { line: p.lineNumber - 1, character: p.column - 1 }).catch(() => null);
    if (!s?.signatures.length) return null;
    return { value: { activeSignature: s.active, activeParameter: s.param, signatures: s.signatures.map((x) => ({ label: x.label, documentation: x.docs ? words(x.docs) : undefined, parameters: x.params.map((q) => ({ label: [q.from, q.to] as [number, number], documentation: q.docs ? words(q.docs) : undefined })) })) }, dispose() {} };
  },
});

let jetbrains: monaco.IDisposable | null = null;
/** Keys of Monaco itself that are different in the editors of JetBrains. */
function preset(on: boolean) {
  if (on === !!jetbrains) return;
  jetbrains?.dispose();
  const { KeyCode: C, KeyMod: M } = monaco;
  const list: [string, number][] = [
    ['editor.action.copyLinesDownAction', M.CtrlCmd | C.KeyD], ['editor.action.deleteLines', M.CtrlCmd | C.KeyY], ['editor.action.smartSelect.expand', M.CtrlCmd | C.KeyW], ['editor.action.moveLinesUpAction', M.Shift | M.Alt | C.UpArrow], ['editor.action.moveLinesDownAction', M.Shift | M.Alt | C.DownArrow], ['editor.action.addSelectionToNextFindMatch', M.Alt | C.KeyJ], ['editor.action.gotoLine', M.CtrlCmd | C.KeyG]];
  jetbrains = on ? monaco.editor.addKeybindingRules(list.map(([command, keybinding]) => ({ command, keybinding, when: 'editorTextFocus' }))) : null;
}

interface Part { node: HTMLElement; ed: View; key: string | null; keys: monaco.IDisposable[] }
interface Text { model: Model; views: Map<number, monaco.editor.ICodeEditorViewState | null>; readOnly: boolean; off: monaco.IDisposable }

export function create(): Engine {
  const shared: monaco.editor.IEditorOptions & monaco.editor.IGlobalEditorOptions = {
    fontFamily: FONT, fontSize: 14, minimap: { enabled: false }, scrollBeyondLastLine: false, automaticLayout: true, fixedOverflowWidgets: true, stickyScroll: { enabled: false },
    // Text of the server is changed only by the person: no repair of unusual line ends, no guesses.
    unusualLineTerminators: 'off', links: false, quickSuggestions: false, suggestOnTriggerCharacters: false, wordBasedSuggestions: 'off', occurrencesHighlight: 'singleFile', renderControlCharacters: true,
  };
  void document.fonts?.load(`14px ${FONT.split(',')[0]}`).then(() => monaco.editor.remeasureFonts());
  const mine = ++count;
  const docs = new Map<string, Text>();
  const parts = new Map<number, Part>();
  let at = 0;
  let made = 0;
  let quiet = false;
  let looks: Look = { fontSize: 14, reader: false, wrap: false };
  let helper: Engine['helper'] = null;
  const options = (): monaco.editor.IEditorOptions & monaco.editor.IGlobalEditorOptions => ({
    fontSize: looks.fontSize, accessibilitySupport: looks.reader ? 'on' : 'auto', wordWrap: looks.wrap ? 'on' : 'off',
    fontFamily: looks.font ? `${looks.font}, ${FONT}` : FONT, lineHeight: looks.lineHeight ? Math.round(looks.lineHeight * looks.fontSize) : 0, letterSpacing: looks.letterSpacing ?? 0,
    lineNumbers: looks.lineNumbers ?? 'on', renderWhitespace: looks.whitespace ?? 'selection', cursorStyle: looks.cursor ?? 'line', cursorBlinking: looks.cursorBlink === false ? 'solid' : 'blink',
    rulers: looks.rulers ?? [], bracketPairColorization: { enabled: looks.brackets ?? true }, autoClosingBrackets: looks.autoClose === false ? 'never' : 'languageDefined', autoClosingQuotes: looks.autoClose === false ? 'never' : 'languageDefined',
    stickyScroll: { enabled: looks.sticky ?? false }, folding: looks.folding ?? true, scrollBeyondLastLine: looks.scrollPast ?? false,
  });
  /** What depends on the text that is shown. */
  const forText = (p: Part) => {
    const d = p.key ? docs.get(p.key) : undefined;
    const long = (d?.model.getValueLength() ?? 0) > LONG;
    const helps = !!helper && !!p.key && helper.fits(p.key) && looks.suggest !== false && !long;
    p.ed.updateOptions({ readOnly: d?.readOnly ?? true, minimap: { enabled: !!looks.minimap && !long }, quickSuggestions: helps, suggestOnTriggerCharacters: helps, parameterHints: { enabled: helps } });
  };
  const ed = () => parts.get(at)?.ed;
  /** The keys of the chosen preset (EDT-15). */
  const bind = (p: Part) => {
    p.keys.splice(0).forEach((k) => k.dispose());
    const view = p.ed;
    const key = (id: string, keys: number, what: Wanted) => p.keys.push(view.addAction({ id: `nova.${id}`, label: tr('edt', `go.${what}`), keybindings: [keys], run: () => e.onWanted(what) }));
    const { KeyCode: C, KeyMod: M } = monaco;
    key('define', C.F12, 'define');
    key('uses', M.Shift | C.F12, 'uses');
    key('rename', looks.keys === 'jetbrains' ? M.Shift | C.F6 : C.F2, 'rename');
    key('actions', looks.keys === 'jetbrains' ? M.Alt | C.Enter : M.CtrlCmd | C.Period, 'actions');
    if (looks.keys === 'jetbrains') key('define2', M.CtrlCmd | C.KeyB, 'define');
    preset(looks.keys === 'jetbrains');
  };
  const part = (n: number): Part => {
    const old = parts.get(n);
    if (old) return old;
    const node = document.createElement('div');
    node.style.cssText = 'position:absolute;inset:0';
    const view = monaco.editor.create(node, { ...shared, ...options(), model: null, theme: 'nova', padding: { top: 6 } });
    const p: Part = { node, ed: view, key: null, keys: [] };
    parts.set(n, p);
    view.onDidFocusEditorText(() => {
      if (at === n) return;
      at = n;
      e.onPane(n);
      tell(p);
    });
    view.onDidChangeCursorSelection(() => n === at && tell(p));
    view.onDidScrollChange((c) => c.scrollTopChanged && n === at && e.onScroll(view.getVisibleRanges()[0]?.startLineNumber ?? 1));
    view.onMouseDown((m) => {
      if (!(m.event.ctrlKey || m.event.metaKey) || !m.event.leftButton || m.target.type !== monaco.editor.MouseTargetType.CONTENT_TEXT) return;
      m.event.preventDefault();
      view.setPosition(m.target.position!);
      e.onWanted('define');
    });
    bind(p);
    return p;
  };
  const tell = (p: Part) => {
    const m = p.ed.getModel();
    const s = p.ed.getSelection();
    if (!s) return;
    const q = s.getPosition();
    e.onCursor({ line: q.lineNumber, col: q.column, selected: m ? m.getValueLengthInRange(s, LF) : 0 } satisfies Cursor);
  };
  const shownBy = (key: string) => [...parts.values()].filter((p) => p.key === key);

  const e: Engine = {
    sides: true,
    onChange() {},
    onCursor() {},
    onPane() {},
    onScroll() {},
    onWanted() {},
    onEdits() {},
    get helper() { return helper; },
    set helper(h) {
      helper = h;
      parts.forEach(forText);
    },
    mount(el, n = 0) {
      const p = part(n);
      if (p.node.parentNode !== el) el.append(p.node);
      p.ed.layout();
    },
    unmount(n) {
      const p = parts.get(n);
      if (!p) return;
      this.show(null, n);
      parts.delete(n);
      p.ed.dispose();
      p.node.remove();
      if (at === n) at = 0;
    },
    use(n) {
      if (at === n) return;
      at = n;
      const p = parts.get(n);
      if (p) tell(p);
    },
    has: (k) => docs.has(k),
    create(key, text, lang, o) {
      const back = [...parts].filter(([, p]) => p.key === key).map(([n]) => n);
      this.drop(key);
      const uri = monaco.Uri.from({ scheme: 'nova', path: `/${mine}/${++made}` });
      const model = monaco.editor.createModel(text, lang, uri);
      model.setEOL(monaco.editor.EndOfLineSequence.LF);
      if (o.indent) model.updateOptions({ insertSpaces: !o.indent.tabs, tabSize: o.indent.size, indentSize: o.indent.size });
      else model.detectIndentation(true, 4);
      const off = model.onDidChangeContent((c) => {
        if (quiet) return;
        // The changes are sorted from the end, so one after the other fits the old text.
        e.onEdits(key, c.isFlush ? null : c.changes.map((x) => ({ line: x.range.startLineNumber - 1, col: x.range.startColumn - 1, endLine: x.range.endLineNumber - 1, endCol: x.range.endColumn - 1, text: x.text.replace(/\r\n?/g, '\n') })));
        e.onChange(key);
      });
      docs.set(key, { model, views: new Map(), readOnly: o.readOnly, off });
      owners.set(uri.toString(), { engine: e, key });
      back.forEach((n) => this.show(key, n));
    },
    show(key, n = 0) {
      const p = part(n);
      if (key === p.key && (!key || docs.has(key))) return;
      const old = p.key && docs.get(p.key);
      if (old) old.views.set(n, p.ed.saveViewState());
      const d = key ? docs.get(key) : undefined;
      p.key = d ? key : null;
      p.ed.setModel(d?.model ?? null);
      forText(p);
      const view = d && (d.views.get(n) ?? [...d.views.values()].at(-1));
      if (view) p.ed.restoreViewState(view);
    },
    text: (key) => docs.get(key)?.model.getValue(LF) ?? '',
    replace(key, text) {
      const m = docs.get(key)?.model;
      if (!m || m.getValue(LF) === text) return;
      // Only the part that differs is exchanged, so the cursor and the marks stay where they are.
      const old = m.getValue(LF);
      let a = 0;
      const most = Math.min(old.length, text.length);
      while (a < most && old.charCodeAt(a) === text.charCodeAt(a)) a++;
      let z = 0;
      while (z < most - a && old.charCodeAt(old.length - 1 - z) === text.charCodeAt(text.length - 1 - z)) z++;
      const range = monaco.Range.fromPositions(m.getPositionAt(a), m.getPositionAt(old.length - z));
      m.pushStackElement();
      m.pushEditOperations(shownBy(key)[0]?.ed.getSelections() ?? null, [{ range, text: text.slice(a, text.length - z) }], () => null);
      m.pushStackElement();
      if (m.getValue(LF) !== text) m.setValue(text); // a pair of characters was cut
    },
    edit(key, edits) {
      const m = docs.get(key)?.model;
      if (!m || !edits.length) return;
      m.pushStackElement();
      m.pushEditOperations(shownBy(key)[0]?.ed.getSelections() ?? null, edits.map((x) => ({ range: toRange(x), text: x.text })), () => null);
      m.pushStackElement();
    },
    setReadOnly(key, on) {
      const d = docs.get(key);
      if (d) d.readOnly = on;
      shownBy(key).forEach(forText);
    },
    setLanguage(key, lang) {
      const d = docs.get(key);
      if (d) monaco.editor.setModelLanguage(d.model, lang);
      shownBy(key).forEach(forText);
    },
    setIndent: (key, o) => docs.get(key)?.model.updateOptions({ insertSpaces: !o.tabs, tabSize: o.size, indentSize: o.size }),
    drop(key) {
      const d = docs.get(key);
      if (!d) return;
      for (const [n, p] of parts) if (p.key === key) this.show(null, n);
      docs.delete(key);
      owners.delete(d.model.uri.toString());
      d.off.dispose();
      d.model.dispose();
    },
    goTo(line, col = 1) {
      ed()?.setPosition({ lineNumber: line, column: col });
      ed()?.revealLineInCenter(line);
    },
    selection() {
      const s = ed()?.getSelection();
      return (s && ed()?.getModel()?.getValueInRange(s, LF)) ?? '';
    },
    spot() {
      const p = parts.get(at);
      const m = p?.ed.getModel();
      const s = p?.ed.getSelection();
      if (!p?.key || !m || !s) return null;
      const q = s.getPosition();
      const w = m.getWordAtPosition(q);
      const pos = (l: number, c: number) => ({ line: l - 1, character: c - 1 });
      return { key: p.key, at: s.isEmpty() ? pos(q.lineNumber, q.column) : pos(s.startLineNumber, s.startColumn), end: pos(s.endLineNumber, s.endColumn), word: w?.word ?? '' };
    },
    top: () => ed()?.getVisibleRanges()[0]?.startLineNumber ?? 1,
    scrollTo: (line) => ed()?.setScrollTop(ed()!.getTopForLineNumber(line)),
    insert: (text) => ed()?.trigger('nova', 'type', { text }),
    run(what) {
      ed()?.focus();
      ed()?.trigger('nova', { find: 'actions.find', line: 'editor.action.gotoLine', undo: 'undo', redo: 'redo', suggest: 'editor.action.triggerSuggest', hover: 'editor.action.showHover', nextProblem: 'editor.action.marker.next' }[what], null);
    },
    focus: () => ed()?.focus(),
    look(l) {
      const other = l.keys !== looks.keys;
      looks = l;
      parts.forEach((p) => {
        if (other) bind(p);
        p.ed.updateOptions(options());
        forText(p);
      });
      colours(looks.colours);
    },
    recolour: () => colours(looks.colours),
    marks(key, list) {
      const m = docs.get(key)?.model;
      if (!m) return;
      const S = monaco.MarkerSeverity;
      monaco.editor.setModelMarkers(m, 'nova', list.map((x) => {
        const line = Math.min(Math.max(1, x.line), m.getLineCount());
        // Without an exact place the word, or the line, is marked.
        const w = x.endLine > x.line || (x.endLine === x.line && x.endCol > x.col) ? null : m.getWordAtPosition({ lineNumber: line, column: Math.min(Math.max(1, x.col), m.getLineMaxColumn(line)) });
        return {
          startLineNumber: line, startColumn: w?.startColumn ?? (x.col || m.getLineFirstNonWhitespaceColumn(line) || 1), endLineNumber: w ? line : Math.max(line, x.endLine), endColumn: w?.endColumn ?? (x.endCol > x.col || x.endLine > x.line ? x.endCol : m.getLineMaxColumn(line)),
          message: x.message, source: x.source, severity: x.unused ? S.Hint : { error: S.Error, warning: S.Warning, info: S.Info }[x.severity], tags: x.unused ? [monaco.MarkerTag.Unnecessary] : undefined,
        };
      }));
    },
    compare(el, o): Compare {
      const theirs = monaco.editor.createModel(o.theirs, o.lang);
      const own = monaco.editor.createModel(o.mine, o.lang);
      const diff = monaco.editor.createDiffEditor(el, {
        ...shared, ...options(), theme: 'nova', originalEditable: false, renderMarginRevertIcon: true, useInlineViewWhenSpaceIsLimited: true, renderSideBySideInlineBreakpoint: 640, originalAriaLabel: o.label.theirs, modifiedAriaLabel: o.label.mine,
      });
      diff.setModel({ original: theirs, modified: own });
      return {
        mine: () => own.getValue(LF),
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
      for (const p of parts.values()) {
        p.ed.dispose();
        p.node.remove();
      }
      parts.clear();
    },
  };
  colours(undefined);
  return e;
}
