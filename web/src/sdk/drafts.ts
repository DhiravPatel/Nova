import { useCallback, useEffect, useRef, useState } from 'react';
import { me } from './me.ts';

const LIFE = 14 * 24 * 3600_000;
const MAX = 1_000_000;
const place = (key: string) => `nova.draft.${me.get()?.person.id ?? 'none'}.${key}`;

/** Typed text that survives errors, an expired session and a reload. It stays in this browser. Never put secrets here. */
export const drafts = {
  get<T>(key: string): { value: T; at: number } | null {
    try {
      const d = JSON.parse(localStorage.getItem(place(key)) ?? 'null') as { value: T; at: number } | null;
      return d && Date.now() - d.at < LIFE ? d : null;
    } catch {
      return null;
    }
  },
  /** False if the browser could not keep it. */
  set(key: string, value: unknown): boolean {
    const text = JSON.stringify({ value, at: Date.now() });
    if (text.length > MAX) return false;
    try {
      localStorage.setItem(place(key), text);
      return true;
    } catch {
      return false;
    }
  },
  clear(key: string): void {
    try {
      localStorage.removeItem(place(key));
    } catch {
      // Storage is switched off; then there is no draft either.
    }
  },
  /** Removes drafts that nobody came back for. */
  sweep(): void {
    try {
      for (const k of Object.keys(localStorage)) {
        if (!k.startsWith('nova.draft.')) continue;
        const at = (JSON.parse(localStorage.getItem(k) ?? '{}') as { at?: number }).at ?? 0;
        if (Date.now() - at > LIFE) localStorage.removeItem(k);
      }
    } catch {
      // Not worth a message.
    }
  },
};

export interface Draft<T> {
  value: T;
  set(v: T | ((old: T) => T)): void;
  /** Call it after the server has confirmed the text. */
  clear(): void;
  /** When the text was typed, if it came from an earlier visit. */
  restoredFrom: number | null;
}

/** State of a form that is kept while typing. */
export function useDraft<T>(key: string, initial: T): Draft<T> {
  const [found] = useState(() => drafts.get<T>(key));
  const [value, setValue] = useState<T>(found ? found.value : initial);
  const [restoredFrom, setRestored] = useState(found?.at ?? null);
  const start = useRef(initial);
  const dirty = useRef(false);
  const latest = useRef(value);
  latest.current = value;
  useEffect(() => {
    if (!dirty.current) return;
    const save = () => dirty.current && drafts.set(key, latest.current);
    const t = setTimeout(save, 250);
    addEventListener('pagehide', save);
    return () => {
      clearTimeout(t);
      removeEventListener('pagehide', save);
      save();
    };
  }, [key, value]);
  return {
    value,
    set: useCallback((v) => {
      dirty.current = true;
      setValue(v);
    }, []),
    clear: useCallback(() => {
      dirty.current = false;
      drafts.clear(key);
      setRestored(null);
      setValue(start.current);
    }, [key]),
    restoredFrom,
  };
}
