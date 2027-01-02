import { store, uuid } from './store.ts';

export type Tone = 'neutral' | 'info' | 'success' | 'warning' | 'danger';

export interface NoticeSpec {
  /** One sentence, already translated. */
  text: string;
  body?: string;
  tone?: Tone;
  action?: { label: string; run(): unknown };
  /** Shows "Undo" for ten seconds; Control or Command + Z does the same. */
  undo?: () => unknown;
  /** Notices with the same key replace each other. */
  key?: string;
  detail?: string;
  /** What was done; in learning mode the command behind it is shown (HLP-01). */
  behind?: { action: string; input: unknown };
  /** 0: stays until it is closed. */
  forMs?: number;
}
export interface ShownNotice extends NoticeSpec {
  id: string;
  forMs: number;
}
export const UNDO_MS = 10_000;
export const notices = store<ShownNotice[]>([]);

/** A short message at the edge of the screen. Results of a click; news from the server come through the notification centre. */
export function notify(n: NoticeSpec): string {
  const id = uuid();
  const forMs = n.forMs ?? (n.undo ? UNDO_MS : n.tone === 'danger' ? 0 : n.action || n.tone === 'warning' ? 10_000 : 5000);
  notices.set((l) => [...l.filter((x) => !n.key || x.key !== n.key), { ...n, id, forMs }].slice(-4));
  return id;
}
export const dismissNotice = (id: string): void => notices.set((l) => l.filter((n) => n.id !== id));

/** Undoes the newest action whose notice is still visible. */
export function undoLast(): boolean {
  const n = notices.get().findLast((x) => x.undo);
  if (!n) return false;
  dismissNotice(n.id);
  void n.undo!();
  return true;
}
