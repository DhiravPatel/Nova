import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useStream, wish, type Fault } from '@/sdk';
import { behind, compareEntries } from './names.ts';
import type { Entry, FolderMessage, PageOf, Sorting } from './types.ts';

export interface Look extends Sorting { path: string; hidden: boolean; filter: string; deep?: boolean }
export interface Folder {
  page: PageOf | undefined;
  entries: Entry[];
  fault: Fault | null;
  /** The first page has not come yet. */
  loading: boolean;
  /** Changes arrive with a delay, and why. */
  polling: { why: 'limit' | 'network'; setting?: string; value?: number } | null;
  /** How much below is followed as well. */
  deep: { folders: number; partial?: boolean } | null;
  /** Entries that have just come or changed, for a moment. */
  fresh: ReadonlySet<string>;
  more: () => void;
  retry: () => void;
}

/** An open folder: the first page at once, more while scrolling, and every change made elsewhere. */
export function useFolder(look: Look, enabled = true): Folder {
  const [page, setPage] = useState<PageOf>();
  const [polling, setPolling] = useState<Folder['polling']>(null);
  const [deep, setDeep] = useState<Folder['deep']>(null);
  const [fresh, setFresh] = useState<ReadonlySet<string>>(nobody);
  const { path, sort, descending, mixed, hidden, filter, deep: below } = look;
  const input = useMemo(() => ({ path, sort, descending, mixed, hidden, filter, limit: 1000, ...(below ? { deep: true } : {}) }), [path, sort, descending, mixed, hidden, filter, below]);
  const key = JSON.stringify(input);
  const latest = useRef({ key, input });
  latest.current = { key, input };
  const present = useRef<PageOf | undefined>(undefined);
  present.current = page;
  const busy = useRef(false);

  useEffect(() => {
    setPolling(null);
    setDeep(null);
    setFresh(nobody);
    return () => setPage(undefined);
  }, [key]);
  useEffect(() => {
    if (!fresh.size) return;
    const x = setTimeout(() => setFresh(nobody), 2500);
    return () => clearTimeout(x);
  }, [fresh]);

  const reload = useCallback(async () => {
    const at = latest.current;
    const n = Math.min(5000, Math.max(1000, present.current?.entries.length ?? 0));
    const p = await wish<PageOf>('files.list', { ...at.input, deep: undefined, limit: n }).catch(() => null);
    if (p && latest.current.key === at.key) setPage(p);
  }, []);

  const s = useStream<FolderMessage>('files.folder', input, (m) => {
    if (m.page) setPage(m.page);
    else if (m.polling) setPolling({ why: m.polling, setting: m.setting, value: m.value });
    else if (m.deep) setDeep(m.deep);
    else if (m.reload) void reload();
    else if (m.changes) {
      const { put, gone, inside } = m.changes;
      const now = [...put.map((e) => e.name), ...(inside ?? [])];
      if (now.length) setFresh((f) => new Set([...f, ...now]));
      setPage((old) => {
        if (!old) return old;
        const by = compareEntries({ sort, descending, mixed });
        const away = new Set([...gone, ...put.map((e) => e.name)]);
        const had = new Set(old.entries.filter((e) => away.has(e.name)).map((e) => e.name));
        const last = old.entries.at(-1);
        const rest = old.entries.filter((e) => !away.has(e.name));
        const come = put.filter((e) => !behind(e, last, old.next, { sort, descending, mixed }));
        const added = come.filter((e) => !had.has(e.name)).length;
        const lost = [...had].filter((n) => gone.includes(n)).length;
        return { ...old, entries: [...rest, ...come].sort(by), total: Math.max(0, old.total + added - lost) };
      });
    }
  }, { enabled, onGap: () => void reload() });

  const next = page?.next;
  const more = useCallback(() => {
    if (!next || busy.current) return;
    busy.current = true;
    const at = latest.current;
    wish<PageOf>('files.list', { ...at.input, deep: undefined, after: next })
      .then((p) => latest.current.key === at.key && setPage((old) => {
        if (!old) return old;
        const have = new Set(old.entries.map((e) => e.name));
        return { ...old, entries: [...old.entries, ...p.entries.filter((e) => !have.has(e.name))], next: p.next, total: p.total };
      }))
      .catch(() => undefined)
      .finally(() => {
        busy.current = false;
      });
  }, [next]);

  const retry = s.retry;
  return {
    page, entries: page?.entries ?? none, fault: s.fault, loading: !page && !s.fault, polling, deep, fresh, more,
    retry,
  };
}
const none: Entry[] = [];
const nobody: ReadonlySet<string> = new Set();
