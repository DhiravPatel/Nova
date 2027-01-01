import { defaultKeymap, history, historyKeymap } from '@codemirror/commands';
import { yaml } from '@codemirror/lang-yaml';
import { bracketMatching, indentUnit } from '@codemirror/language';
import { lintGutter, setDiagnostics } from '@codemirror/lint';
import { search, searchKeymap } from '@codemirror/search';
import { Compartment, EditorState } from '@codemirror/state';
import { drawSelection, EditorView, highlightActiveLine, highlightSpecialChars, keymap, lineNumbers } from '@codemirror/view';
import { useEffect, useImperativeHandle, useRef, type Ref } from 'react';
import { highlighting, theme } from '@/shared/code';
import type { Issue } from './types.ts';

export interface FileEditorHandle { goTo(line: number): void }

/** The text of a Compose file, with a mark at each line that has an issue. Tab leaves it, so that nobody is caught with the keyboard. */
export default function FileEditor({ value, onChange, issues, label, readOnly, ref }: { value: string; onChange: (v: string) => void; issues: Issue[]; label: string; readOnly?: boolean; ref?: Ref<FileEditorHandle> }) {
  const box = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView>(null);
  const latest = useRef(onChange);
  latest.current = onChange;
  const name = useRef(new Compartment()).current;
  useEffect(() => {
    const v = new EditorView({
      parent: box.current!,
      state: EditorState.create({
        doc: value,
        extensions: [
          lineNumbers(), lintGutter(), highlightSpecialChars(), history(), drawSelection(), bracketMatching(), highlightActiveLine(), search({ top: true }), indentUnit.of('  '), EditorState.readOnly.of(!!readOnly),
          keymap.of([...defaultKeymap, ...historyKeymap, ...searchKeymap]), yaml(), theme, highlighting, name.of([]),
          EditorView.theme({ '.cm-scroller': { fontSize: '0.875rem' }, '@media (pointer: coarse)': { '.cm-scroller': { fontSize: '16px' } }, '.cm-tooltip': { backgroundColor: 'var(--raised)', color: 'var(--ink)', border: '1px solid var(--edge)' } }),
          EditorView.updateListener.of((u) => u.docChanged && latest.current(u.state.doc.toString())),
        ],
      }),
    });
    view.current = v;
    return () => {
      view.current = null;
      v.destroy();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- the text is handed over below
  }, []);
  useEffect(() => {
    view.current?.dispatch({ effects: name.reconfigure(EditorView.contentAttributes.of({ 'aria-label': label, autocorrect: 'off', autocapitalize: 'off', spellcheck: 'false' })) });
  }, [label, name]);
  useEffect(() => {
    const v = view.current;
    if (v && v.state.doc.toString() !== value) v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: value } });
  }, [value]);
  useEffect(() => {
    const v = view.current;
    if (!v) return;
    v.dispatch(setDiagnostics(v.state, issues.filter((i) => i.line > 0 && i.line <= v.state.doc.lines).map((i) => {
      const l = v.state.doc.line(i.line);
      return { from: Math.min(l.to, l.from + Math.max(0, (i.column ?? 1) - 1)), to: l.to, severity: i.hint ? 'warning' as const : 'error' as const, message: [i.message, i.next].filter(Boolean).join(' ') };
    }).sort((a, b) => a.from - b.from)));
  }, [issues]);
  useImperativeHandle(ref, () => ({
    goTo(line) {
      const v = view.current;
      if (!v) return;
      const at = v.state.doc.line(Math.min(Math.max(1, line), v.state.doc.lines)).from;
      v.dispatch({ selection: { anchor: at }, effects: EditorView.scrollIntoView(at, { y: 'center' }) });
      v.focus();
    },
  }), []);
  return <div ref={box} className="h-80 min-h-40 resize-y overflow-hidden rounded-md border border-edge focus-within:border-accent" />;
}
