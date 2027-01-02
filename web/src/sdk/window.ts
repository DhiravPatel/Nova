import { createContext, useContext, useEffect, useRef } from 'react';
import { live } from './live.ts';
import { store, useStore } from './store.ts';

export type Params = Record<string, unknown>;

export interface Unsaved {
  /** Name of the file or thing, shown in the question on closing. */
  name: string;
  /** Offered as "Save and close" if present. Throw to stay open. */
  save?: () => Promise<unknown>;
}

export interface WindowHandle {
  id: string;
  app: string;
  /** What the window shows. Part of the address and of the stored layout; keep it small and free of secrets. */
  params: Params;
  /** Merges a change. It becomes a step for "back" unless `replace` is set. */
  setParams(patch: Params, opts?: { replace?: boolean }): void;
  /** Text behind the name of the application, for example the folder. Already translated or a name. */
  setTitle(title: string): void;
  setUnsaved(what: Unsaved | null): void;
  /** False if minimised or if the browser tab is hidden. */
  visible: boolean;
  /** True for the window that has the keyboard. */
  active: boolean;
  /** One application at a time on a small screen. */
  phone: boolean;
  close(): void;
}

const alone: WindowHandle = {
  id: 'none', app: 'none', params: {}, visible: true, active: true, phone: false,
  setParams() {}, setTitle() {}, setUnsaved() {}, close() {},
};
export const WindowContext = createContext<WindowHandle>(alone);

/** The window around this component. Outside of windows it is a harmless stand-in. */
export const useWindow = (): WindowHandle => useContext(WindowContext);

/** Unsaved text blocks closing with one question. */
export function useUnsaved(what: Unsaved | null): void {
  const w = useWindow();
  const save = useRef(what?.save);
  save.current = what?.save;
  const name = what?.name;
  const canSave = !!what?.save;
  const set = w.setUnsaved;
  useEffect(() => {
    set(name === undefined ? null : { name, save: canSave ? () => save.current!() : undefined });
    return () => set(null);
  }, [set, name, canSave]);
}

// ---- Shortcuts -------------------------------------------------------------

export interface Shortcut {
  /** For example 'mod+s', 'alt+ArrowUp', 'F2', 'Delete'. mod is Command on a Mac and Control elsewhere. */
  keys: string;
  label: string;
  window: string;
  run(): void;
}
export const shortcuts = store<Shortcut[]>([]);

/** A key combination of this window. It appears in the list behind "?" . Without mod, alt or a function key it rests while text is typed. */
export function useShortcut(keys: string, label: string, run: () => void, enabled = true): void {
  const { id } = useWindow();
  const latest = useRef(run);
  latest.current = run;
  useEffect(() => {
    if (!enabled) return;
    const s: Shortcut = { keys, label, window: id, run: () => latest.current() };
    shortcuts.set((l) => [...l, s]);
    return () => shortcuts.set((l) => l.filter((x) => x !== s));
  }, [keys, label, id, enabled]);
}

export const isMac = /Mac|iP(hone|ad|od)/.test(globalThis.navigator?.platform ?? '');

export function matches(e: KeyboardEvent, keys: string): boolean {
  const parts = keys.split('+');
  const key = parts.pop() || '+';
  const want = new Set(parts.map((p) => p.toLowerCase()));
  const mod = want.has('mod');
  const ctrl = want.has('ctrl') || (mod && !isMac);
  const meta = want.has('meta') || (mod && isMac);
  if (e.altKey !== want.has('alt') || e.ctrlKey !== ctrl || e.metaKey !== meta) return false;
  // "?" already contains Shift on many keyboards.
  if (key.length === 1 && !/[a-z0-9]/i.test(key)) return e.key === key;
  if (e.shiftKey !== want.has('shift')) return false;
  if (e.key.toLowerCase() === key.toLowerCase() || (key === 'Space' && e.code === 'Space') || (key === 'Backquote' && e.code === 'Backquote')) return true;
  // The printed letter counts. Only where a key gives no plain letter or digit, its place does: Alt changes the
  // letter on a Mac, and a Greek or Cyrillic keyboard has none of ours.
  if (/^[a-z0-9]$/i.test(e.key)) return false;
  return (/^[a-z]$/i.test(key) && e.code === `Key${key.toUpperCase()}`) || (/^[0-9]$/.test(key) && e.code === `Digit${key}`);
}

export const isTyping = (t: EventTarget | null): boolean =>
  t instanceof HTMLElement && (t.isContentEditable || t.matches('textarea, select, [role="textbox"], input:not([type=checkbox], [type=radio], [type=button], [type=range])'));

/** The state of the connection, for views that draw live values themselves. */
export const useConnection = () => useStore(live.state);
