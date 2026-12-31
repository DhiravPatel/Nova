import { defaultHighlightStyle, HighlightStyle, syntaxHighlighting } from '@codemirror/language';
import type { Extension } from '@codemirror/state';
import { EditorView } from '@codemirror/view';
import { tags } from '@lezer/highlight';

// The colours are the variables of the desktop, so a new look needs nothing here.
export const theme = EditorView.theme({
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
export const highlighting: Extension = [syntaxHighlighting(colours), syntaxHighlighting(defaultHighlightStyle, { fallback: true })];
