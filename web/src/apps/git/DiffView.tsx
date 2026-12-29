import { useState } from 'react';
import { useT } from '@/i18n';
import { displayLine } from '@/shared/names';
import { Button, Checkbox, Notice } from '@/ui';
import { marks } from './marks.ts';
import type { Diff, Hunk, Line, Lines } from './types.ts';

const step = 1500;

const idsOf = (h: Hunk) => ({ old: h.lines.filter((l) => l.k === '-').map((l) => l.o!), new: h.lines.filter((l) => l.k === '+').map((l) => l.n!) });
/** All changed lines of a difference. */
export const allLines = (d: Diff): Lines => ({ old: d.hunks.flatMap((h) => idsOf(h).old), new: d.hunks.flatMap((h) => idsOf(h).new), version: d.version });

/** A difference as text. With onPick, single lines and sections can be chosen. */
export function DiffView({ diff, picked, onPick }: { diff: Diff; picked?: Lines; onPick?: (l: Lines) => void }) {
  const t = useT('git');
  const [most, setMost] = useState(step);
  if (diff.binary) return <p className="p-(--pad) text-soft">{t('diff.binary')}</p>;
  const mode = diff.oldMode && diff.newMode && diff.oldMode !== diff.newMode;
  if (!diff.hunks.length) return <p className="p-(--pad) text-soft">{mode ? t('diff.mode', { old: diff.oldMode, new: diff.newMode }) : t('diff.nothing')}</p>;
  const has = (l: Line) => !!picked && (l.k === '-' ? picked.old.includes(l.o!) : picked.new.includes(l.n!));
  const put = (ids: { old: number[]; new: number[] }, on: boolean) => {
    const p = picked ?? { old: [], new: [], version: diff.version };
    const mix = (a: number[], b: number[]) => (on ? [...new Set([...a, ...b])] : a.filter((x) => !b.includes(x)));
    onPick!({ old: mix(p.old, ids.old), new: mix(p.new, ids.new), version: diff.version });
  };
  const sums = diff.hunks.reduce<number[]>((a, h) => [...a, (a.at(-1) ?? 0) + h.lines.length], [0]);
  const total = sums.at(-1)!;
  return (
    <div className="min-w-0">
      {mode && <p className="px-(--pad) py-1 text-small text-soft">{t('diff.mode', { old: diff.oldMode, new: diff.newMode })}</p>}
      {/* A table for the eye would be hundreds of cells for the ear; it is read as text. */}
      <div role="group" aria-label={t('diff.label')} tabIndex={0} className="overflow-x-auto font-mono text-small" data-inset-focus="">
        <div className="w-max min-w-full">
          {diff.hunks.map((h, i) => {
            const left = most - sums[i]!;
            if (left <= 0) return null;
            const ids = idsOf(h);
            const on = [...ids.old.map((o) => picked?.old.includes(o)), ...ids.new.map((n) => picked?.new.includes(n))];
            const words = marks(h.lines);
            return (
              <div key={`${h.old}-${h.new}`} className="border-b border-line last:border-0">
                <div className="flex items-center gap-2 bg-sunken px-2 py-1 text-soft">
                  {onPick && <Checkbox bare label={t('diff.section', { line: h.new })} checked={on.every(Boolean) ? true : on.some(Boolean) ? 'mixed' : false} onChange={(v) => put(ids, v)} />}
                  <span>{t('diff.at', { line: h.new })}</span><span className="whitespace-pre">{displayLine(h.about ?? '')}</span>
                </div>
                {h.lines.slice(0, left).map((l, j) => (
                  <div key={j} className={`flex items-start ${l.k === '+' ? 'bg-success/10' : l.k === '-' ? 'bg-danger/10' : ''}`}>
                    {onPick && <span className="flex w-7 shrink-0 justify-center pt-px">{l.k !== ' ' && <Checkbox bare label={t(l.k === '+' ? 'diff.added' : 'diff.removed', { line: (l.k === '+' ? l.n : l.o) ?? 0 })} checked={has(l)} onChange={(v) => put(l.k === '-' ? { old: [l.o!], new: [] } : { old: [], new: [l.n!] }, v)} />}</span>}
                    <span aria-hidden className="w-10 shrink-0 pr-1 text-end text-soft tabular-nums select-none">{l.o}</span>
                    <span aria-hidden className="w-10 shrink-0 pr-1 text-end text-soft tabular-nums select-none">{l.n}</span>
                    <span className={`w-4 shrink-0 text-center select-none ${l.k === '+' ? 'text-success' : 'text-danger'}`}>{l.k}</span>
                    <span className="pr-4 whitespace-pre">{(words.get(j) ?? [{ text: l.t, on: false }]).map((w, k) => (w.on ? <mark key={k} className={`rounded-sm text-ink ${l.k === '+' ? 'bg-success/35' : 'bg-danger/35'}`}>{displayLine(w.text)}</mark> : displayLine(w.text)))}</span>
                  </div>
                ))}
              </div>
            );
          })}
        </div>
      </div>
      {total > most && <div className="p-3 text-center"><Button onClick={() => setMost(most + step)}>{t('diff.more', { count: total - most })}</Button></div>}
      {diff.cut && total <= most && <div className="p-3"><Notice tone="info">{t('diff.cut')}</Notice></div>}
    </div>
  );
}
