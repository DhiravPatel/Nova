import { useWish } from '@/sdk';
import type { Ask } from './paste.ts';

export interface TerminalPrefs {
  askBeforePasting: Ask;
  copyOnSelect: boolean;
  fontSize: number;
}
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
}
export const standardPrefs: TerminalPrefs = { askBeforePasting: 'several-lines', copyOnSelect: false, fontSize: 14 };
export const useChoices = () => useWish<TerminalChoices>('terminal.choices', {}, { keep: true });

const READER = 'nova.terminal.reader';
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
/** Programs that may write to the clipboard of this device. */
export const clipboardPrograms = {
  has: (p: string) => p !== '' && read(CLIP).split('\n').includes(p),
  list: () => read(CLIP).split('\n').filter(Boolean),
  set: (l: string[]) => write(CLIP, l.join('\n')),
};
