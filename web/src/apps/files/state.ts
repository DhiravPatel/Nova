import { useSyncExternalStore } from 'react';

/** A small shared value for things that outlive a window: uploads and the clipboard. */
export function shared<T>(first: T) {
  let now = first;
  const all = new Set<() => void>();
  const get = () => now;
  const listen = (fn: () => void) => {
    all.add(fn);
    return () => void all.delete(fn);
  };
  return {
    get,
    set(next: T | ((old: T) => T)) {
      now = typeof next === 'function' ? (next as (old: T) => T)(now) : next;
      all.forEach((fn) => fn());
    },
    use: () => useSyncExternalStore(listen, get),
  };
}

export interface Clip { paths: string[]; move: boolean }
export const clipboard = shared<Clip | null>(null);
