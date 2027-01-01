import { useEffect, useMemo, useState } from 'react';
import type { T } from '@/i18n';
import { notifyFault, useWish, wish } from '@/sdk';
import type { Entry, Page as Answer } from './types.ts';

export const tones = { done: 'success', failed: 'danger', refused: 'blocked', unknown: 'warning', running: 'busy' } as const;

export const whoOf = (t: T, e: Entry): string => {
  const name = e.way === 'nova' ? t('nova') : e.way === 'console' ? t('console') : e.personName || t(e.way === 'door' && !e.person ? 'stranger' : 'somebody');
  return e.program ? `${name}, ${e.program}` : name;
};

/** The first page renews itself; older pages are added while scrolling. */
export function useLog(action: string, input: Record<string, unknown>) {
  const key = JSON.stringify(input);
  const first = useWish<Answer>(action, input, { everyMs: 10_000, keep: true });
  const [more, setMore] = useState<{ key: string; pages: Answer[] }>({ key, pages: [] });
  const [busy, setBusy] = useState(false);
  const pages = useMemo(() => (more.key === key ? more.pages : []), [more, key]);
  const entries = useMemo(() => {
    const seen = new Set<string>();
    return [first.data, ...pages].flatMap((p) => p?.entries ?? []).filter((e) => !seen.has(e.id) && seen.add(e.id));
  }, [first.data, pages]);
  // Older pages only fit while the first one still reaches to them.
  const last = pages.at(-1) ?? first.data;
  const load = async () => {
    if (busy || !last?.next) return;
    setBusy(true);
    try {
      const p = await wish<Answer>(action, { ...input, before: last.next }, { reading: true });
      setMore((m) => ({ key, pages: [...(m.key === key ? m.pages : []), p] }));
    } catch (e) {
      notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  // A rare word: the server answers in parts, so that nobody waits without a sign.
  const thin = !busy && !!last?.next && !!last.searchedTo && entries.length < 40;
  useEffect(() => {
    if (thin && !first.fault) void load();
  });
  return { state: { ...first, data: first.data && entries }, more: !!last?.next, busy, load: () => void load(), searchedTo: thin || busy ? last?.searchedTo : undefined, notice: first.data?.notice, removedTo: first.data?.removedTo };
}
