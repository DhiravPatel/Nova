import type { Indent, Look } from './engine.ts';
import type { Style as FileStyle } from './types.ts';

/** How the editor looks and behaves (EDT-15). Only chosen values are stored; the same names and limits as in internal/modules/edt/style.go. */
export interface Style {
  keys: 'nova' | 'vscode' | 'jetbrains' | 'modal';
  font: string;
  fontSize: number;
  lineHeight: number;
  letterSpacing: number;
  colours: 'desktop' | 'light' | 'dark' | 'contrast';
  wrap: boolean;
  lineNumbers: 'on' | 'off' | 'relative';
  minimap: boolean;
  whitespace: 'none' | 'boundary' | 'all';
  cursor: 'line' | 'block' | 'underline';
  cursorBlink: boolean;
  rulers: number[];
  tabSize: number;
  insertSpaces: boolean;
  brackets: boolean;
  autoClose: boolean;
  sticky: boolean;
  folding: boolean;
  suggest: boolean;
  scrollPast: boolean;
  tabLimit: number;
}
export type Key = keyof Style;
export type Some = Partial<Style>;
export interface StyleOut { mine: Some; here: Some; root?: string }
export const start: Style = {
  keys: 'nova', font: '', fontSize: 14, lineHeight: 1.5, letterSpacing: 0, colours: 'desktop', wrap: false, lineNumbers: 'on', minimap: false, whitespace: 'none', cursor: 'line', cursorBlink: true, rulers: [],
  tabSize: 4, insertSpaces: true, brackets: true, autoClose: true, sticky: false, folding: true, suggest: true, scrollPast: false, tabLimit: 0,
};
export const choices: Partial<Record<Key, readonly string[]>> = {
  keys: ['nova', 'vscode', 'jetbrains', 'modal'], colours: ['desktop', 'light', 'dark', 'contrast'], lineNumbers: ['on', 'relative', 'off'], whitespace: ['none', 'boundary', 'all'], cursor: ['line', 'block', 'underline'],
};
export const limits: Partial<Record<Key, [number, number, number]>> = { fontSize: [8, 40, 1], lineHeight: [1, 3, 0.1], letterSpacing: [-1, 5, 0.5], tabSize: [1, 16, 1], tabLimit: [0, 100, 1] };
/** In the order in which they are shown. */
export const groups: [string, Key[]][] = [
  ['text', ['font', 'fontSize', 'lineHeight', 'letterSpacing', 'colours']],
  ['view', ['wrap', 'lineNumbers', 'minimap', 'whitespace', 'rulers', 'sticky', 'folding', 'scrollPast', 'tabLimit']],
  ['typing', ['keys', 'cursor', 'cursorBlink', 'tabSize', 'insertSpaces', 'brackets', 'autoClose', 'suggest']],
];

export type Layer = 'start' | 'mine' | 'here' | 'project';
/** The value that counts, and which layer it is from. A project decides only about blanks and tabs in its files. */
export function winner(key: Key, o: StyleOut, file?: FileStyle): { value: Style[Key]; from: Layer } {
  if (key === 'tabSize' && (file?.indentSize ?? file?.tabWidth)) return { value: (file.indentSize ?? file.tabWidth)!, from: 'project' };
  if (key === 'insertSpaces' && file?.indentWith) return { value: file.indentWith === 'space', from: 'project' };
  if (o.here[key] !== undefined) return { value: o.here[key], from: 'here' };
  if (o.mine[key] !== undefined) return { value: o.mine[key], from: 'mine' };
  return { value: start[key], from: 'start' };
}
export const all = (o: StyleOut): Style => ({ ...start, ...o.mine, ...o.here });
/** Only if somebody chose something; otherwise the text itself shows how it is indented. */
export function indentOf(o: StyleOut, file?: FileStyle): Indent | null {
  const [size, spaces] = [winner('tabSize', o, file), winner('insertSpaces', o, file)];
  return size.from === 'start' && spaces.from === 'start' ? null : { tabs: !spaces.value, size: size.value as number };
}
/** `scale` is the text size of the desktop in percent. */
export function lookOf(s: Style, scale: number, reader: boolean): Look {
  const { tabSize: _a, insertSpaces: _b, tabLimit: _c, lineHeight, ...look } = s;
  return { ...look, fontSize: Math.round((s.fontSize * scale) / 100), reader, ...(lineHeight === start.lineHeight ? {} : { lineHeight }) };
}

// ---- settings of other editors ----

export interface Imported { values: Some; taken: string[]; left: string[] }
const bool = (v: unknown) => (typeof v === 'boolean' ? v : undefined);
const num = (a: number, b: number, whole = false) => (v: unknown) => (typeof v === 'number' && v >= a && v <= b ? (whole ? Math.round(v) : v) : undefined);
const text = (v: unknown) => (typeof v === 'string' && /^[\p{L}\p{N} ,"'_-]{0,200}$/u.test(v) ? v : undefined);
const by = (m: Record<string, unknown>) => (v: unknown) => m[String(v)];
const onOff = (v: unknown) => (typeof v === 'boolean' ? v : typeof v === 'string' ? v !== 'off' && v !== 'never' && v !== 'none' : undefined);
/** Line heights from 8 on are pixels in the other editors. */
const height = (size: number) => (v: unknown) => (typeof v !== 'number' || v === 0 ? undefined : v >= 8 ? Math.round((v / size) * 10) / 10 : v);
type Rule = [Key, (v: unknown) => unknown];
const rulers = (v: unknown) => (Array.isArray(v) ? v.map((x: unknown) => (typeof x === 'number' ? x : (x as { column?: number })?.column ?? (Array.isArray(x) ? (x as unknown[])[0] : undefined))).filter((x): x is number => typeof x === 'number' && x >= 1 && x <= 400).slice(0, 5) : undefined);
const white = by({ none: 'none', boundary: 'boundary', selection: 'none', trailing: 'boundary', all: 'all' });
const rules = (size: number): Record<string, Rule> => ({
  // VS Code and the editors made from it
  'editor.fontFamily': ['font', text], 'editor.fontSize': ['fontSize', num(8, 40, true)], 'editor.lineHeight': ['lineHeight', height(size)], 'editor.letterSpacing': ['letterSpacing', num(-1, 5)], 'editor.wordWrap': ['wrap', onOff],
  'editor.lineNumbers': ['lineNumbers', by({ on: 'on', off: 'off', relative: 'relative', interval: 'on' })], 'editor.minimap.enabled': ['minimap', bool], 'editor.renderWhitespace': ['whitespace', white],
  'editor.cursorStyle': ['cursor', by({ line: 'line', 'line-thin': 'line', block: 'block', 'block-outline': 'block', underline: 'underline', 'underline-thin': 'underline' })], 'editor.cursorBlinking': ['cursorBlink', (v) => v !== 'solid'],
  'editor.rulers': ['rulers', rulers], 'editor.tabSize': ['tabSize', num(1, 16, true)], 'editor.insertSpaces': ['insertSpaces', bool], 'editor.bracketPairColorization.enabled': ['brackets', bool], 'editor.autoClosingBrackets': ['autoClose', onOff],
  'editor.stickyScroll.enabled': ['sticky', bool], 'editor.folding': ['folding', bool], 'editor.quickSuggestions': ['suggest', onOff], 'editor.scrollBeyondLastLine': ['scrollPast', bool], 'workbench.editor.limit.value': ['tabLimit', num(0, 100, true)],
  // Sublime Text
  font_face: ['font', text], font_size: ['fontSize', num(8, 40, true)], word_wrap: ['wrap', (v) => v === true || v === 'true'], line_numbers: ['lineNumbers', (v) => (v ? 'on' : 'off')], relative_line_numbers: ['lineNumbers', (v) => (v ? 'relative' : undefined)], draw_white_space: ['whitespace', (v) => white(Array.isArray(v) ? v[0] : v)],
  rulers: ['rulers', rulers], translate_tabs_to_spaces: ['insertSpaces', bool], auto_match_enabled: ['autoClose', bool], scroll_past_end: ['scrollPast', bool], caret_style: ['cursorBlink', (v) => v !== 'solid'], fold_buttons: ['folding', bool], auto_complete: ['suggest', bool],
  // Zed; tab_size is the same word in Sublime Text
  tab_size: ['tabSize', num(1, 16, true)], buffer_font_family: ['font', text], buffer_font_size: ['fontSize', num(8, 40, true)], soft_wrap: ['wrap', onOff], hard_tabs: ['insertSpaces', (v) => (typeof v === 'boolean' ? !v : undefined)], show_whitespaces: ['whitespace', white], vim_mode: ['keys', (v) => (v ? 'modal' : undefined)],
  cursor_blink: ['cursorBlink', bool], cursor_shape: ['cursor', by({ bar: 'line', block: 'block', underline: 'underline', hollow: 'block' })], use_autoclose: ['autoClose', bool], relative_line_numbers_zed: ['lineNumbers', bool], show_completions_on_input: ['suggest', bool], wrap_guides: ['rulers', rulers], base_keymap: ['keys', by({ VSCode: 'vscode', JetBrains: 'jetbrains' })], max_tabs: ['tabLimit', num(0, 100, true)],
  'minimap.show': ['minimap', onOff], 'gutter.line_numbers': ['lineNumbers', (v) => (v ? 'on' : 'off')], 'gutter.folds': ['folding', bool], 'sticky_scroll.enabled': ['sticky', bool],
});
/** JSON as these editors write it, with remarks and a comma too many. Null if it is something else. */
export function loose(s: string): Record<string, unknown> | null {
  let out = '';
  for (let i = 0; i < s.length; i++) {
    const c = s[i]!;
    if (c === '"') {
      const from = i++;
      while (i < s.length && s[i] !== '"') i += s[i] === '\\' ? 2 : 1;
      out += s.slice(from, i + 1);
    } else if (c === '/' && s[i + 1] === '/') { while (i < s.length && s[i] !== '\n') i++; out += '\n'; } else if (c === '/' && s[i + 1] === '*') { const e = s.indexOf('*/', i + 2); i = e < 0 ? s.length : e + 1; } else if (c === ',' && /^\s*(?:(?:\/\/[^\n]*\n|\/\*[\s\S]*?\*\/)\s*)*[}\]]/.test(s.slice(i + 1, i + 2000))) { /* too many */ } else out += c;
  }
  try {
    const v: unknown = JSON.parse(out.replace(/^\ufeff/, ''));
    return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
  } catch {
    return null;
  }
}
export function translate(s: string): Imported | null {
  const o = loose(s);
  if (!o) return null;
  const flat: [string, unknown][] = [];
  const size = typeof o['editor.fontSize'] === 'number' ? o['editor.fontSize'] : 14;
  const all_ = rules(size);
  const walk = (x: Record<string, unknown>, before: string) => {
    for (const [k, v] of Object.entries(x)) {
      const name = before + k;
      // Settings for one language, and groups of Zed.
      if (!all_[name] && v && typeof v === 'object' && !Array.isArray(v) && !name.startsWith('[') && before.split('.').length < 3) walk(v as Record<string, unknown>, `${name}.`);
      else flat.push([name, v]);
    }
  };
  walk(o, '');
  const values: Record<string, unknown> = {};
  const [taken, left]: [string[], string[]] = [[], []];
  for (const [name, v] of flat) {
    const r = all_[name];
    const x = r?.[1](v);
    if (r && x !== undefined) { values[r[0]] = x; taken.push(name); } else left.push(name);
  }
  return { values: values as Some, taken, left };
}

// ---- keys ----

export type Command = 'save' | 'quick' | 'symbols' | 'outline' | 'line' | 'find' | 'replace' | 'search' | 'define' | 'uses' | 'rename' | 'actions' | 'format' | 'problems' | 'terminal' | 'tree' | 'back' | 'forward' | 'split' | 'preview' | 'run';
/** Keys of each preset that differ from those of NOVA. Within the text the engine knows the usual ones of a preset by itself. */
const nova: Record<Command, string> = {
  save: 'mod+s', quick: 'mod+p', symbols: 'mod+shift+y', outline: 'mod+shift+o', line: 'mod+g', find: 'mod+f', replace: 'mod+shift+h', search: 'mod+shift+f', define: 'F12', uses: 'shift+F12', rename: 'F2', actions: 'mod+.', format: 'alt+shift+f', problems: 'mod+shift+m', terminal: 'ctrl+`', tree: 'mod+b', back: 'ctrl+alt+ArrowLeft', forward: 'ctrl+alt+ArrowRight', split: 'mod+\\', preview: 'mod+shift+v', run: 'mod+shift+b',
};
export const presets: Record<Style['keys'], Record<Command, string>> = {
  nova,
  vscode: nova,
  jetbrains: { ...nova, quick: 'mod+shift+n', symbols: 'mod+alt+shift+n', outline: 'mod+F12', replace: 'mod+shift+r', define: 'mod+b', uses: 'alt+F7', rename: 'shift+F6', actions: 'alt+Enter', format: 'mod+alt+l', problems: 'alt+6', terminal: 'alt+F12', tree: 'alt+1', back: 'mod+alt+ArrowLeft', forward: 'mod+alt+ArrowRight', run: 'shift+F10' },
  modal: nova,
};
/** Keys that most browsers keep for themselves, and what works instead. */
const taken: Record<string, string> = { 'mod+n': 'alt+shift+n', 'mod+t': 'alt+shift+t', 'mod+w': 'alt+w', 'mod+shift+n': 'mod+p', 'mod+shift+t': 'alt+shift+t', 'mod+shift+w': 'alt+w', 'mod+shift+b': 'F9', 'mod+shift+m': 'alt+shift+m' };
/** The key that works here. `instead` is the one that the browser does not give away. */
export function keyOf(c: Command, preset: Style['keys']): { keys: string; instead?: string } {
  const k = presets[preset][c];
  return taken[k] ? { keys: taken[k], instead: k } : { keys: k };
}
