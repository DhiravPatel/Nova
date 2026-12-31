import { autocompletion, completionKeymap, type Completion } from '@codemirror/autocomplete';
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands';
import { bracketMatching, StreamLanguage } from '@codemirror/language';
import { mariaDB, mySQL, pgSQL, sqlite } from '@codemirror/legacy-modes/mode/sql';
import { search, searchKeymap } from '@codemirror/search';
import { Compartment, EditorState, Prec, StateEffect, StateField, type Extension } from '@codemirror/state';
import { Decoration, drawSelection, EditorView, highlightActiveLine, highlightSpecialChars, keymap, lineNumbers, type DecorationSet } from '@codemirror/view';
import { useEffect, useImperativeHandle, useRef, type Ref } from 'react';
import { complete, type Words } from './complete.ts';
import { highlighting, theme } from './look.ts';

export interface SqlEditorHandle {
  /** The marked part, or null if nothing is marked. */
  selection(): { from: number; text: string } | null;
  insert(text: string): void;
  focus(): void;
}
export interface SqlEditorProps {
  value: string;
  onChange(text: string): void;
  /** Control or Command with Enter. */
  onRun?(): void;
  label: string;
  kind: string;
  words?: Words;
  /** The place of an error in the text. */
  wrong?: { from: number; to: number } | null;
  ref?: Ref<SqlEditorHandle>;
}

const dialects: Record<string, typeof pgSQL> = { postgresql: pgSQL, mysql: mySQL, mariadb: mariaDB, sqlite };
const setWrong = StateEffect.define<{ from: number; to: number } | null>();
const wrongMark = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(d, tr) {
    let now = tr.docChanged ? Decoration.none : d;
    for (const e of tr.effects) if (e.is(setWrong)) now = e.value ? Decoration.set([Decoration.mark({ class: 'nova-wrong' }).range(e.value.from, e.value.to)]) : Decoration.none;
    return now;
  },
  provide: (f) => EditorView.decorations.from(f),
});
const extra = EditorView.theme({
  '.nova-wrong': { textDecoration: 'underline wavy var(--danger)', textUnderlineOffset: '3px', backgroundColor: 'color-mix(in srgb, var(--danger) 14%, transparent)' },
  '.cm-scroller': { fontSize: '0.875rem' },
  '@media (pointer: coarse)': { '.cm-scroller': { fontSize: '16px' } },
  '.cm-tooltip': { backgroundColor: 'var(--raised)', color: 'var(--ink)', border: '1px solid var(--edge)', borderRadius: '6px' },
  '.cm-tooltip-autocomplete ul li[aria-selected]': { backgroundColor: 'var(--accent)', color: 'var(--on-accent)' },
  '.cm-completionDetail': { color: 'inherit', opacity: '0.8', fontStyle: 'normal', marginLeft: '1em' },
});

/** An editor for statements. Tab leaves it, so that nobody is caught with the keyboard. */
export function SqlEditor({ value, onChange, onRun, label, kind, words, wrong, ref }: SqlEditorProps) {
  const box = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView>(null);
  const latest = useRef({ onChange, onRun, words });
  latest.current = { onChange, onRun, words };
  const [lang, name] = useRef([new Compartment(), new Compartment()] as const).current;
  useEffect(() => {
    const base: Extension = [
      lineNumbers(), highlightSpecialChars(), history(), drawSelection(), bracketMatching(), highlightActiveLine(), search({ top: true }), EditorView.lineWrapping, wrongMark,
      autocompletion({
        override: [(c) => {
          const w = latest.current.words;
          const text = c.state.doc.toString();
          const { typed, list } = complete(text.slice(Math.max(0, c.pos - 400), c.pos), text, w ?? { schemas: [], tables: [] });
          const after = text.slice(Math.max(0, c.pos - 6), c.pos);
          if (!c.explicit && !typed && !after.endsWith('.')) return null;
          const type = { table: 'class', column: 'property', schema: 'namespace', join: 'function', word: 'keyword' };
          return { from: c.pos - typed, options: list.map((p, i): Completion => ({ label: p.label, detail: p.detail, type: type[p.kind], boost: -i / 1000 - (p.kind === 'word' ? 20 : 0) })), validFor: /^[\w$]*$/ };
        }],
      }),
      Prec.highest(keymap.of([{ key: 'Mod-Enter', run: () => (latest.current.onRun?.(), true) }])),
      keymap.of([...completionKeymap, ...defaultKeymap, ...historyKeymap, ...searchKeymap]), theme, extra, highlighting,
      EditorView.contentAttributes.of({ autocorrect: 'off', autocapitalize: 'off', spellcheck: 'false' }),
      EditorView.updateListener.of((u) => u.docChanged && latest.current.onChange(u.state.doc.toString())),
    ];
    const v = new EditorView({ parent: box.current!, state: EditorState.create({ doc: value, extensions: [base, lang.of([]), name.of([])] }) });
    view.current = v;
    return () => {
      view.current = null;
      v.destroy();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the text is handed over below
  }, []);
  useEffect(() => {
    view.current?.dispatch({ effects: [lang.reconfigure(StreamLanguage.define(dialects[kind] ?? pgSQL)), name.reconfigure(EditorView.contentAttributes.of({ 'aria-label': label }))] });
  }, [kind, label, lang, name]);
  useEffect(() => {
    const v = view.current;
    if (v && v.state.doc.toString() !== value) v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: value } });
  }, [value]);
  const from = wrong?.from;
  const to = wrong?.to;
  useEffect(() => {
    const v = view.current;
    if (!v) return;
    const end = v.state.doc.length;
    const a = Math.min(from ?? 0, end);
    const b = Math.min(to ?? 0, end);
    v.dispatch({ effects: [setWrong.of(from !== undefined && b > a ? { from: a, to: b } : null), ...(from !== undefined ? [EditorView.scrollIntoView(a)] : [])] });
  }, [from, to]);
  useImperativeHandle(ref, () => ({
    selection() {
      const s = view.current?.state;
      const m = s?.selection.main;
      return s && m && !m.empty ? { from: m.from, text: s.sliceDoc(m.from, m.to) } : null;
    },
    insert(text) {
      const v = view.current;
      if (!v) return;
      v.dispatch(v.state.replaceSelection(text));
      v.focus();
    },
    focus: () => view.current?.focus(),
  }), []);
  return <div ref={box} className="h-full min-h-0 overflow-hidden" />;
}
