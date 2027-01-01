import { useMemo, useRef, useState } from 'react';
import { useWindow, type Params } from '@/sdk';

/** What one side of the window shows and how it changes that. The left one is the window itself. */
export interface Pane {
  params: Params;
  setParams(patch: Params, o?: { replace?: boolean }): void;
  setTitle(title: string): void;
}

export const mostTabs = 20;
const own = ['path', 'filter', 'show', 'hidden', 'find', 'q'];
/** What belongs to one folder and goes when another one is opened. */
export const leave = { filter: undefined, show: undefined, hidden: undefined, find: undefined, q: undefined };
const isPath = (p: unknown): p is string => typeof p === 'string' && p.startsWith('/');

/** Tabs and the second pane (FIL-22). All of it lives in the address of the window, so it comes back with the saved layout. */
export function usePanes(home: string, likesTwo: boolean) {
  const { params, setParams, setTitle, phone } = useWindow();
  const closed = useRef<string[]>([]);
  const [hasClosed, setHasClosed] = useState(false);
  const path = isPath(params.path) ? params.path : home;
  const at = Number.isInteger(params.at) ? Number(params.at) : 0;
  const saved = (Array.isArray(params.tabs) ? params.tabs : []).filter(isPath).slice(0, mostTabs);
  const now = Math.min(Math.max(0, at), Math.max(0, saved.length - 1));
  // The address is always right: another application may have changed the folder.
  const tabs = saved.length ? saved.map((p, i) => (i === now ? path : p)) : [path];
  const two = !phone && (typeof params.two === 'boolean' ? params.two : likesTwo);

  const left = useMemo<Pane>(() => ({ params, setParams, setTitle }), [params, setParams, setTitle]);
  const right = useMemo<Pane>(() => ({
    params: Object.fromEntries(own.map((k) => [k, params[`${k}2`]])),
    setParams: (patch, o) => setParams(Object.fromEntries(Object.entries(patch).map(([k, v]) => [own.includes(k) ? `${k}2` : k, v])), o),
    setTitle: () => undefined,
  }), [params, setParams]);

  const put = (list: string[], i: number) => setParams({ ...leave, path: list[i], tabs: list.length > 1 ? list : undefined, at: list.length > 1 ? i : undefined });
  return {
    path, tabs, at: now, two, left, right, hasClosed,
    path2: isPath(params.path2) ? params.path2 : path,
    full: tabs.length >= mostTabs,
    /** False if there are 20 already. */
    open(p: string): boolean {
      if (tabs.length >= mostTabs) return false;
      put([...tabs.slice(0, now + 1), p, ...tabs.slice(now + 1)], now + 1);
      return true;
    },
    pick: (i: number) => i !== now && put(tabs, i),
    close(i: number) {
      if (tabs.length < 2) return;
      closed.current = [...closed.current, tabs[i]!].slice(-mostTabs);
      setHasClosed(true);
      const rest = tabs.filter((_, n) => n !== i);
      if (i === now) put(rest, Math.min(i, rest.length - 1));
      else setParams({ tabs: rest.length > 1 ? rest : undefined, at: rest.length > 1 ? (i < now ? now - 1 : now) : undefined });
    },
    reopen() {
      const p = closed.current.at(-1);
      if (!p || !this.open(p)) return;
      closed.current = closed.current.slice(0, -1);
      setHasClosed(closed.current.length > 0);
    },
    setTwo: (v: boolean) => setParams({ two: v, ...(v ? { path2: isPath(params.path2) ? params.path2 : path } : {}) }),
  };
}
export type Panes = ReturnType<typeof usePanes>;
