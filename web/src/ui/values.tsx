import { Ban, Circle, CircleCheck, CircleDashed, Info, LoaderCircle, OctagonX, TriangleAlert, type LucideIcon } from 'lucide-react';
import { useEffect, useState, useSyncExternalStore, type ReactNode } from 'react';
import { format } from '@/sdk/format.ts';
import { knownZone, region } from '@/sdk/region.ts';
import { useStore } from '@/sdk/store.ts';
import { cx, toneText, type Tone } from './base.ts';
import { CopyButton } from './button.tsx';

const symbols: Record<Tone | 'off' | 'busy' | 'blocked', LucideIcon> = {
  success: CircleCheck, warning: TriangleAlert, danger: OctagonX, info: Info, neutral: CircleDashed, off: Circle, busy: LoaderCircle, blocked: Ban,
};

/** A state as symbol, word and colour. The word is always there. */
export function State({ tone, icon, children }: { tone: keyof typeof symbols; icon?: LucideIcon; children: ReactNode }) {
  const Icon = icon ?? symbols[tone];
  const color = tone === 'off' || tone === 'blocked' ? 'text-soft' : tone === 'busy' ? 'text-info' : toneText[tone];
  return (
    <span className={cx('inline-flex min-w-0 items-center gap-1.5', color)}>
      <Icon size={15} aria-hidden className={cx('shrink-0', tone === 'busy' && 'turn')} />
      <span className="truncate">{children}</span>
    </span>
  );
}

/** A short word or number beside something. */
export function Badge({ tone = 'neutral', children }: { tone?: Tone; children: ReactNode }) {
  return <span className={cx('inline-flex shrink-0 items-center gap-1 rounded-sm border border-current/35 px-1.5 text-small whitespace-nowrap', toneText[tone])}>{children}</span>;
}

/** A number in a small filled circle, for unread things. */
export function Count({ value, label }: { value: number; label: string }) {
  if (value <= 0) return null;
  return (
    <span className="inline-flex h-4.5 min-w-4.5 items-center justify-center rounded-full bg-accent px-1 text-[0.75rem] leading-none font-semibold text-on-accent">
      <span aria-hidden>{value > 99 ? '99+' : value}</span><span className="sr-only">{label}</span>
    </span>
  );
}

let now = Date.now();
const clocks = new Set<() => void>();
let timer: ReturnType<typeof setInterval> | undefined;
const watch = (fn: () => void) => {
  clocks.add(fn);
  timer ??= setInterval(() => {
    now = Date.now();
    clocks.forEach((f) => f());
  }, 20_000);
  return () => {
    clocks.delete(fn);
    if (!clocks.size) {
      clearInterval(timer);
      timer = undefined;
    }
  };
};

/** "3 minutes ago", with the exact time on pointing. */
export function Time({ at, as = 'ago' }: { at: string | number | null | undefined; as?: 'ago' | 'date' | 'time' | 'dateTime' }) {
  useSyncExternalStore(watch, () => now);
  useStore(region);
  useStore(knownZone);
  if (at === null || at === undefined || at === '') return <span>–</span>;
  const d = new Date(at);
  if (Number.isNaN(d.getTime())) return <span>–</span>;
  return <time dateTime={d.toISOString()} title={format.exact(at)} className="whitespace-nowrap">{as === 'ago' ? format.ago(at) : format[as](at)}</time>;
}

/** "2.4 GB", with the exact number on pointing. */
export const Bytes = ({ value, binary }: { value: number; binary?: boolean }) => (
  <span title={format.exactBytes(value)} className="whitespace-nowrap tabular-nums">{format.bytes(value, { binary })}</span>
);

/** Paths, names of files and commands inside a sentence. */
export const Code = ({ children }: { children: ReactNode }) => <code className="rounded-sm bg-sunken px-1 py-px text-[0.95em] [overflow-wrap:anywhere]">{children}</code>;

/** Several lines with a button to copy. */
export function CodeBlock({ text, label, wrap, maxHeight = '20rem' }: { text: string; label: string; wrap?: boolean; maxHeight?: string }) {
  return (
    <div className="relative rounded-md border border-line bg-sunken">
      <pre tabIndex={0} role="region" aria-label={label} data-inset-focus="" style={{ maxHeight }} className={cx('overflow-auto p-3 pr-10 text-small', wrap && 'whitespace-pre-wrap [overflow-wrap:anywhere]')}>{text}</pre>
      <div className="absolute top-1.5 right-1.5"><CopyButton text={text} /></div>
    </div>
  );
}

/** Names and values, one below the other. */
export function KeyValue({ items }: { items: { label: string; value: ReactNode; copy?: string }[] }) {
  return (
    <dl className="@container">
      {items.map((i) => (
        <div key={i.label} className="grid gap-x-4 border-b border-line py-1.5 last:border-0 @sm:grid-cols-[minmax(8rem,30%)_1fr]">
          <dt className="text-soft">{i.label}</dt>
          <dd className="flex min-w-0 items-center gap-1"><span className="min-w-0 [overflow-wrap:anywhere]">{i.value}</span>{i.copy !== undefined && <CopyButton text={i.copy} />}</dd>
        </div>
      ))}
    </dl>
  );
}

/** True after `ms`, for indicators that should not flash up. */
export function useLate(ms = 300, on = true): boolean {
  const [late, setLate] = useState(false);
  useEffect(() => {
    if (!on) return;
    const t = setTimeout(() => setLate(true), ms);
    return () => {
      clearTimeout(t);
      setLate(false);
    };
  }, [ms, on]);
  return late && on;
}
