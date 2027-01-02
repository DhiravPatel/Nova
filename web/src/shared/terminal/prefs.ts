import { useWish } from '@/sdk';
import type { Ask } from './paste.ts';

export interface TerminalPrefs {
  askBeforePasting: Ask;
  copyOnSelect: boolean;
  fontSize: number;
  /** Lines that the server keeps and the screen shows. */
  lines?: number;
}
/** How a profile looks for this person (TRM-13). Empty and 0: as everywhere else. */
export interface Look {
  font?: string;
  size?: number;
  colours?: string;
  lines?: number;
}
const MONO = 'ui-monospace, "SF Mono", Menlo, monospace';
const fonts: Record<string, string> = {
  atkinson: `"Atkinson Hyperlegible Mono Variable", ${MONO}`,
  // Fonts with programming symbols, as far as this device has one. The last ones fill the gaps.
  symbols: `"JetBrains Mono", "Fira Code", "Cascadia Code", "Symbols Nerd Font Mono", "Atkinson Hyperlegible Mono Variable", ${MONO}`,
  system: MONO,
};
export const fontOf = (f?: string): string => fonts[f ?? ''] ?? fonts['atkinson']!;
export interface TerminalChoices {
  home: string;
  shells: string[];
  /** Empty: this account may not open shells. */
  shell: string;
  /** The account can become root without a password. */
  root: boolean;
  savedLines: number;
  keepMs: number;
  limit: number;
  prefs: TerminalPrefs;
  /** Commands of this person are remembered (TRM-08). */
  history: boolean;
}
export const standardPrefs: TerminalPrefs = { askBeforePasting: 'several-lines', copyOnSelect: false, fontSize: 14 };
export const useChoices = () => useWish<TerminalChoices>('terminal.choices', {}, { keep: true });

const READER = 'nova.terminal.reader';
const FILES = 'nova.terminal.files';
const CLIP = 'nova.terminal.clipboard';
const read = (k: string): string => {
  try {
    return localStorage.getItem(k) ?? '';
  } catch {
    return '';
  }
};
const write = (k: string, v: string) => {
  try {
    localStorage.setItem(k, v);
  } catch {
    // It then holds only until the page is closed.
  }
  dispatchEvent(new Event(k));
};
/** The mode for screen readers belongs to the device, not to the person. */
export const readerMode = { get: () => read(READER) === '1', set: (on: boolean) => write(READER, on ? '1' : ''), event: READER };
/** Which application opens files that are named in the output (TRM-07). */
export const filesIn = { get: (): 'editor' | 'files' => (read(FILES) === 'files' ? 'files' : 'editor'), set: (v: 'editor' | 'files') => write(FILES, v) };
/** Programs that may write to the clipboard of this device. */
export const clipboardPrograms = {
  has: (p: string) => p !== '' && read(CLIP).split('\n').includes(p),
  list: () => read(CLIP).split('\n').filter(Boolean),
  set: (l: string[]) => write(CLIP, l.join('\n')),
};
