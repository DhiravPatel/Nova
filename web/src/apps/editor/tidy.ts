import type { FileInfo, EditorPrefs } from './types.ts';

export interface Tidy {
  trim: boolean;
  finalLine: boolean;
}
const system = /^\/(etc|usr|lib|lib64|boot|sys|proc|run|var\/lib)\//;

/** What is tidied when this file is saved. System files stay as they are unless the project says otherwise. */
export function tidyFor(f: FileInfo, choice: EditorPrefs['tidy']): Tidy | null {
  if (choice === 'off') return null;
  const s = f.style;
  const on = choice === 'on' && !system.test(f.path);
  const t = { trim: s?.trimSpaces ?? on, finalLine: s?.finalLine ?? on };
  return t.trim || t.finalLine ? t : null;
}
export function tidyText(text: string, t: Tidy, lang: string): { text: string; lines: number } {
  let lines = 0;
  let out = text;
  // Two blanks at the end of a line are a line break in Markdown.
  if (t.trim && lang !== 'markdown') out = out.replace(/[ \t]+$/gm, () => (lines++, ''));
  if (t.finalLine && out !== '' && !out.endsWith('\n')) {
    out += '\n';
    lines++;
  }
  return { text: out, lines };
}
