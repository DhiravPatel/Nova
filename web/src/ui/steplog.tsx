import { ArrowDownToLine, ChevronRight, TriangleAlert } from 'lucide-react';
import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type ReactNode } from 'react';
import { format } from '@/sdk/format.ts';
import { cx, useCore } from './base.ts';
import { Button } from './button.tsx';
import { useSize } from './frame.tsx';
import { wraps, type KeptLine, type StepLines } from './steplines.ts';

export interface LogStep {
  id: string;
  title: string;
  /** Beside the title: the state as a word with its symbol, and the duration. */
  state: ReactNode;
  open: boolean;
  /** One sentence below the title, for example that the beginning is missing. */
  note?: string;
  /** Number of the line that looks like the reason. */
  cause?: number;
}
/** A part of a line that opens something, for example a file at its line. */
export interface LogLink { from: number; to: number; label: string; run: () => void }

const ROW = 20;
const NOTE = 40;
const AROUND = 400;

/**
 * A log that knows its steps. Finished steps fold up. Only what is visible is
 * drawn, so a hundred thousand lines stay fluid; the titles of all steps are
 * always there, for the keyboard and for screen readers.
 */
export function StepLog({ label, lines, steps, onToggle, words = '', colours = true, times = true, wrap = true, follow: first = false, links, jump }: {
  label: string; lines: StepLines; steps: LogStep[]; onToggle: (id: string, open: boolean) => void;
  /** Only lines with these words are shown, and the words are marked. */
  words?: string;
  colours?: boolean; times?: boolean; wrap?: boolean;
  /** Stay at the end while new lines arrive, until the person scrolls. */
  follow?: boolean;
  links?: (text: string) => LogLink[];
  /** Shows this line; a new `key` asks again. */
  jump?: { step: string; n: number; key: string | number };
}) {
  const c = useCore();
  const box = useRef<HTMLDivElement>(null);
  const ruler = useRef<HTMLSpanElement>(null);
  const { width, height } = useSize(box);
  const [sign, setSign] = useState(8);
  const [top, setTop] = useState(0);
  const [follow, setFollow] = useState(first);
  useSyncExternalStore(lines.subscribe, () => lines.version);
  useLayoutEffect(() => {
    const w = (ruler.current?.getBoundingClientRect().width ?? 0) / 100;
    if (w > 0) setSign(w);
  }, [width]);
  const former = useRef(first);
  useEffect(() => {
    if (former.current === first) return;
    former.current = first;
    setFollow(first);
  }, [first]);

  const withTime = times && width >= 480;
  const left = 28 + (withTime ? 76 : 0);
  const cols = wrap && width ? Math.max(10, Math.floor((width - left - 20) / sign)) : 0;
  lines.layout({ cols, words });
  const head = globalThis.matchMedia?.('(pointer: coarse)').matches ? 44 : 32;

  let y = 0;
  const places = steps.map((s) => {
    const rows = s.open ? lines.rows(s.id) : 0;
    const body = y + head + (s.open && s.note ? NOTE : 0);
    const p = { s, y, body, rows };
    y = body + rows * ROW + (rows ? 8 : 0);
    return p;
  });
  const all = y;

  const to = (px: number) => {
    const el = box.current;
    if (!el) return;
    el.scrollTop = Math.max(0, px);
    setTop(Math.max(0, px));
  };
  useLayoutEffect(() => {
    if (follow) to(all - height);
  }, [follow, all, height]);

  const jumped = useRef<string | number>('');
  useLayoutEffect(() => {
    if (!jump || jumped.current === jump.key) return;
    const p = places.find((x) => x.s.id === jump.step);
    const row = p?.s.open ? lines.rowOf(jump.step, jump.n) : -1;
    if (row < 0) return; // Not here yet; the next lines bring it.
    jumped.current = jump.key;
    setFollow(false);
    to(p!.body + row * ROW - Math.max(40, height / 3));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- each draw may bring the line; jumped lets it happen once
  });

  const stay = () => follow && setFollow(false);
  const from = top - AROUND;
  const until = top + Math.max(height, 200) + AROUND;
  return (
    <div className="relative h-full min-h-0">
      <div ref={box} role="region" aria-label={label} tabIndex={0} data-inset-focus=""
        onScroll={(e) => {
          const el = e.currentTarget;
          setTop(el.scrollTop);
          if (first && !follow && el.scrollHeight - el.scrollTop - el.clientHeight < 4) setFollow(true);
        }}
        onWheel={(e) => e.deltaY < 0 && stay()} onTouchMove={stay} onPointerDown={(e) => e.target === e.currentTarget && stay()}
        onKeyDown={(e) => ['ArrowUp', 'PageUp', 'Home'].includes(e.key) && stay()}
        className="h-full overflow-auto overscroll-contain bg-sunken">
        <span ref={ruler} aria-hidden className="pointer-events-none invisible absolute font-mono text-small whitespace-pre">{'0'.repeat(100)}</span>
        <div className="relative" style={{ height: all, minWidth: wrap ? undefined : left + 20 + lines.longest * sign }}>
          {places.map(({ s, y: at, body, rows }) => (
            <section key={s.id} aria-label={s.title}>
              <h2 className="absolute left-0 w-full bg-panel" style={{ top: at, height: head, maxWidth: width || undefined }}>
                <button type="button" aria-expanded={s.open} data-inset-focus="" onFocus={stay} onClick={() => { stay(); onToggle(s.id, !s.open); }}
                  className="flex h-full w-full items-center gap-2 border-b border-line px-2 text-start hover:bg-hover">
                  <ChevronRight size={16} aria-hidden className={cx('shrink-0 text-soft', s.open && 'rotate-90')} />
                  <span className="min-w-0 flex-1 truncate font-semibold">{s.title}</span>
                  <span className="flex shrink-0 items-center gap-3 text-small font-normal">{s.state}</span>
                </button>
              </h2>
              {s.open && s.note && <p className="absolute flex items-center overflow-hidden px-7 text-small text-warning" style={{ top: at + head, height: NOTE, maxWidth: width || undefined }}>{s.note}</p>}
              {rows > 0 && <Lines lines={lines} step={s} y={body} from={Math.floor((from - body) / ROW)} until={Math.ceil((until - body) / ROW)} cols={cols} words={words.trim()} colours={colours} withTime={withTime} links={links} active={jump?.step === s.id ? jump.n : undefined} />}
            </section>
          ))}
        </div>
      </div>
      {first && !follow && (
        <div className="pointer-events-none absolute inset-x-0 bottom-3 flex justify-center"><Button className="pointer-events-auto" variant="primary" icon={ArrowDownToLine} onClick={() => setFollow(true)}>{c('log.toEnd')}</Button></div>
      )}
    </div>
  );
}

function Lines({ lines, step, y, from, until, cols, words, colours, withTime, links, active }: {
  lines: StepLines; step: LogStep; y: number; from: number; until: number; cols: number; words: string; colours: boolean; withTime: boolean; links?: (text: string) => LogLink[]; active?: number;
}) {
  const c = useCore();
  const out: ReactNode[] = [];
  if (until > 0) lines.visit(step.id, Math.max(0, from), until, (l, row) => {
    const cause = l.n === step.cause;
    out.push(
      <div key={l.n} className={cx('absolute left-0 flex min-w-full font-mono text-small', (cause || l.n === active) && 'bg-danger/10')} style={{ top: y + row * ROW, lineHeight: `${ROW}px` }}>
        <span className="flex h-5 w-7 shrink-0 items-center justify-center text-danger">
          {cause ? <><TriangleAlert size={13} aria-hidden /><span className="sr-only">{c('log.cause')}</span></> : l.bad ? <><span aria-hidden>!</span><span className="sr-only">{c('log.bad')}</span></> : null}
        </span>
        {withTime && <time dateTime={l.at} title={format.exact(l.at)} className="w-19 shrink-0 text-soft tabular-nums">{format.time(l.at, true)}</time>}
        <div className="shrink-0 whitespace-pre">{split(l, cols, words, colours, links?.(l.text) ?? [])}</div>
      </div>,
    );
  });
  return out;
}

/** Cuts a line into its rows and marks colours, searched words and links, without ever reading it as HTML. */
function split(l: KeptLine, cols: number, words: string, colours: boolean, links: LogLink[]): ReactNode {
  const rows = wraps(l.text, cols);
  const marks: [number, number][] = [];
  if (words) {
    const low = l.text.toLowerCase();
    const w = words.toLowerCase();
    // A few letters change their length in small letters; then nothing is marked.
    if (low.length === l.text.length) for (let i = low.indexOf(w); i >= 0 && marks.length < 200; i = low.indexOf(w, i + w.length)) marks.push([i, i + w.length]);
  }
  const spans = colours ? l.spans : [];
  return rows.map((a, r) => {
    const b = rows[r + 1] ?? l.text.length;
    const cuts = [...new Set([a, b, ...[...spans, ...links].flatMap((s) => [s.from, s.to]), ...marks.flat()].filter((x) => x >= a && x <= b))].sort((x, z) => x - z);
    return (
      <div key={r} className="h-5">
        {cuts.slice(0, -1).map((x, i) => {
          const text = l.text.slice(x, cuts[i + 1]);
          const look = spans.find((s) => s.from <= x && x < s.to)?.look;
          const link = links.find((s) => s.from <= x && x < s.to);
          const mark = marks.some(([m, n]) => m <= x && x < n);
          const inner = mark ? <mark className="rounded-xs bg-warning/30 text-ink">{text}</mark> : text;
          if (link) return <button key={x} type="button" title={link.label} aria-label={x === link.from ? `${l.text.slice(link.from, link.to)}: ${link.label}` : undefined} tabIndex={x === link.from ? undefined : -1} onClick={link.run} className="rounded-xs text-accent underline underline-offset-2">{inner}</button>;
          return look ? <span key={x} className={look}>{inner}</span> : <span key={x}>{inner}</span>;
        })}
      </div>
    );
  });
}
