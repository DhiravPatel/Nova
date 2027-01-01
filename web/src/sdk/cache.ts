import { useCallback, useEffect, useMemo, useRef, useSyncExternalStore } from 'react';
import { isDenied, toFault, type NovaFault } from './fault.ts';
import { live } from './live.ts';
import { fits, stable, useStore } from './store.ts';
import { onEvent } from './streams.ts';
import { useWindow } from './window.ts';
import { wish } from './wish.ts';

interface Entry {
  action: string;
  input: unknown;
  data: unknown;
  fault: NovaFault | null;
  updatedAt: number;
  busy: boolean;
  dirty: boolean;
  run: number;
  users: Set<() => void>;
  /** Users whose window is visible; only they cause traffic. */
  watching: number;
  snap: number;
  gone?: ReturnType<typeof setTimeout>;
  soon?: ReturnType<typeof setTimeout>;
}

const entries = new Map<string, Entry>();
const KEEP = 5 * 60_000;

function entry(action: string, input: unknown): Entry {
  const key = `${action} ${stable(input)}`;
  let e = entries.get(key);
  if (!e) {
    e = { action, input, data: undefined, fault: null, updatedAt: 0, busy: false, dirty: true, run: 0, users: new Set(), watching: 0, snap: 0 };
    entries.set(key, e);
  }
  return e;
}
function changed(e: Entry) {
  e.snap++;
  for (const fn of [...e.users]) fn();
}

async function load(e: Entry, interactive = false) {
  const run = ++e.run;
  e.busy = true;
  e.dirty = false;
  changed(e);
  try {
    const data = await wish(e.action, e.input, { interactive, reading: true });
    if (run !== e.run) return;
    e.data = data;
    e.fault = null;
    e.updatedAt = Date.now();
  } catch (x) {
    if (run !== e.run) return;
    e.fault = toFault(x);
    // What somebody may no longer see does not stay on the screen as an old value.
    if (isDenied(e.fault)) e.data = undefined;
  }
  e.busy = false;
  changed(e);
}

function touch(e: Entry) {
  e.dirty = true;
  if (e.watching > 0) void load(e);
}

/** Marks cached reads as outdated: invalidate('files.list'), invalidate('files.*') or with the exact input. */
export function invalidate(pattern: string | string[], input?: unknown): void {
  const p = [pattern].flat();
  const want = input === undefined ? null : stable(input);
  for (const e of entries.values()) if (p.some((x) => fits(x, e.action)) && (want === null || want === stable(e.input))) touch(e);
}
export const invalidateAll = (): void => invalidate('*');
export const clearCache = (): void => entries.clear();

// After a break every visible view asks once for the present state.
let before = live.state.get().phase;
live.state.on(() => {
  const now = live.state.get().phase;
  if (now !== before && (now === 'live' || now === 'limited') && before === 'lost') invalidateAll();
  if (now !== 'connecting') before = now === 'slow' ? 'live' : now;
});

export interface UseWishOptions {
  /** Events after which the answer is asked again, for example ['file.*']. */
  on?: string | string[];
  /** Asks again after so many milliseconds while the window is visible. Prefer `on` or a stream. */
  everyMs?: number;
  enabled?: boolean;
  /** Shows the former answer while the answer for a new input is on its way. */
  keep?: boolean;
}

export interface WishState<T> {
  data: T | undefined;
  fault: NovaFault | null;
  /** Nothing to show yet. */
  loading: boolean;
  /** There is something to show, and it is being asked again. */
  refreshing: boolean;
  /** The values may be outdated: the connection is lost, or the last attempt failed. */
  old: boolean;
  updatedAt: number;
  /** Asks again; on a click it may also open an identity check. */
  retry(): void;
  /** Changes the picture before the server has confirmed it. Invalidate or retry afterwards. */
  set(next: (old: T) => T): void;
}

/** A cached read. Equal questions of several windows are asked once. */
export function useWish<Out = unknown>(action: string, input: unknown = {}, opts: UseWishOptions = {}): WishState<Out> {
  const { enabled = true, keep = false, everyMs } = opts;
  const { visible } = useWindow();
  const key = stable(input);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- the key stands for the input
  const e = useMemo(() => entry(action, input), [action, key]);
  const subscribe = useCallback((fn: () => void) => {
    clearTimeout(e.gone);
    entries.set(`${e.action} ${stable(e.input)}`, e);
    e.users.add(fn);
    return () => {
      e.users.delete(fn);
      if (!e.users.size) e.gone = setTimeout(() => !e.users.size && entries.delete(`${e.action} ${stable(e.input)}`), KEEP);
    };
  }, [e]);
  useSyncExternalStore(subscribe, () => e.snap);
  const lost = useStore(live.state, (s) => s.phase === 'lost');

  const active = enabled && visible;
  useEffect(() => {
    if (!active) return;
    e.watching++;
    if (e.dirty && !e.busy) void load(e);
    return () => {
      e.watching--;
    };
  }, [e, active]);

  useEffect(() => {
    if (!active || !everyMs) return;
    const t = setInterval(() => !e.busy && void load(e), everyMs);
    return () => clearInterval(t);
  }, [e, active, everyMs]);

  const on = opts.on ? [opts.on].flat().join(' ') : '';
  useEffect(() => {
    if (!enabled || !on) return;
    // One delay for all views of the entry: an event that several of them hear leads to one question.
    const soon = () => {
      clearTimeout(e.soon);
      e.soon = setTimeout(() => touch(e), 120);
    };
    const leave = onEvent(on.split(' '), soon, soon);
    // Without a live channel there are no events, so the view asks now and then.
    const poll = setInterval(() => live.state.get().phase === 'limited' && touch(e), 10_000);
    return () => {
      leave();
      clearInterval(poll);
    };
  }, [e, enabled, on]);

  const former = useRef<unknown>(undefined);
  if (e.data !== undefined) former.current = e.data;
  const data = (e.data ?? (keep ? former.current : undefined)) as Out | undefined;
  return {
    data,
    fault: e.fault,
    loading: data === undefined && !e.fault,
    refreshing: data !== undefined && e.busy,
    old: data !== undefined && (lost || !!e.fault),
    updatedAt: e.updatedAt,
    retry: useCallback(() => void load(e, true), [e]),
    set: useCallback((next) => {
      if (e.data === undefined) return;
      e.data = next(e.data as Out);
      e.run++; // An answer that is on its way would bring back the old picture.
      e.busy = false;
      changed(e);
    }, [e]),
  };
}

/** Loads something in advance that will probably be needed next. */
export function preload(action: string, input: unknown = {}): void {
  const e = entry(action, input);
  if (e.dirty && !e.busy) void load(e);
}
