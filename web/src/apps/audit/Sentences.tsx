import { ChevronRight } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format } from '@/sdk';
import { State } from '@/ui';
import { tones, whoOf } from './log.ts';
import type { Entry, Happening } from './types.ts';
import { sentence } from './words.ts';

type Line = { key: string; at: string; entry: Entry } | { key: string; at: string; event: Happening } | { key: string; at: string; raised: Entry[] };

/** Entries of one elevation that follow each other become one line that can be opened. */
function lines(entries: Entry[], events: Happening[]): Line[] {
  const out: Line[] = [];
  for (const e of entries) {
    const last = out.at(-1);
    if (e.raised && last && 'raised' in last && last.raised[0]!.raised === e.raised) last.raised.push(e);
    else if (e.raised) out.push({ key: `r${e.id}`, at: e.at, raised: [e] });
    else out.push({ key: e.id, at: e.at, entry: e });
  }
  const all = out.map((l) => ('raised' in l && l.raised.length === 1 ? { key: l.raised[0]!.id, at: l.at, entry: l.raised[0]! } : l));
  if (!events.length) return all;
  return [...all, ...events.map((event, i) => ({ key: `e${event.at}${i}`, at: event.at, event }))].sort((a, b) => b.at.localeCompare(a.at));
}

/** Entries as sentences, by day. Events that no person caused stand between them. */
export function Sentences({ entries, events = [], onOpen }: { entries: Entry[]; events?: Happening[]; onOpen: (e: Entry) => void }) {
  const t = useT('audit');
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const days = new Map<string, Line[]>();
  for (const l of lines(entries, events)) {
    const d = format.date(l.at);
    days.set(d, [...(days.get(d) ?? []), l]);
  }
  const one = (e: Entry) => (
    <button type="button" data-inset-focus="" onClick={() => onOpen(e)} className="flex min-h-(--row) w-full flex-wrap items-baseline gap-x-3 px-(--pad) py-2 text-start hover:bg-hover">
      <span className="w-12 shrink-0 text-small text-soft tabular-nums">{format.time(e.at)}</span>
      <span className="min-w-0 flex-1 basis-48 [overflow-wrap:anywhere]">{sentence(t, e)}<span className="block text-small text-soft">{whoOf(t, e)}</span></span>
      {e.result !== 'done' && <State tone={tones[e.result]}>{t(`results.${e.result}`)}</State>}
    </button>
  );
  return [...days].map(([day, list]) => (
    <section key={day} aria-label={day}>
      <h2 className="sticky top-0 z-1 border-b border-line bg-surface px-(--pad) py-1 text-small font-semibold text-soft">{day}</h2>
      <ul className="divide-y divide-line">
        {list.map((l) => {
          if ('entry' in l) return <li key={l.key}>{one(l.entry)}</li>;
          if ('event' in l) {
            return (
              <li key={l.key} className="flex min-h-(--row) flex-wrap items-baseline gap-x-3 px-(--pad) py-2">
                <span className="w-12 shrink-0 text-small text-soft tabular-nums">{format.time(l.event.at)}</span>
                <span className="min-w-0 flex-1 basis-48 [overflow-wrap:anywhere]">{l.event.text}{l.event.detail && `: ${l.event.detail}`}<span className="block text-small text-soft">{t(l.event.elsewhere ? 'history.elsewhere' : 'history.itself')}</span></span>
              </li>
            );
          }
          const shown = open.has(l.key);
          const why = l.raised[0]!.raisedFor;
          return (
            <li key={l.key}>
              <button type="button" aria-expanded={shown} data-inset-focus="" onClick={() => setOpen((o) => { const n = new Set(o); if (!n.delete(l.key)) n.add(l.key); return n; })} className="flex min-h-(--row) w-full items-baseline gap-x-3 px-(--pad) py-2 text-start hover:bg-hover">
                <span className="w-12 shrink-0 text-small text-soft tabular-nums">{format.time(l.at)}</span>
                <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{t('raised', { count: l.raised.length, why: why ? 'yes' : 'none', reason: why ?? '' })}<span className="block text-small text-soft">{whoOf(t, l.raised[0]!)}</span></span>
                <ChevronRight size={16} aria-hidden className={`self-center text-soft ${shown ? 'rotate-90' : ''}`} />
              </button>
              {shown && <ul className="divide-y divide-line border-l-2 border-accent">{l.raised.map((e) => <li key={e.id}>{one(e)}</li>)}</ul>}
            </li>
          );
        })}
      </ul>
    </section>
  ));
}
