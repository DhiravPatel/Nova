import { Table2 } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { format } from '@/sdk/format.ts';
import { useLook } from '@/sdk/look.ts';
import { cx, useCore } from './base.ts';
import { IconButton } from './button.tsx';
import { useSize } from './frame.tsx';

/** Time in milliseconds and the value; null is a gap. */
export type Point = readonly [at: number, value: number | null];
export interface Series {
  id: string;
  name: string;
  points: readonly Point[];
  /** Lowest and highest value of each step, drawn as a pale band, so that short peaks stay visible. */
  band?: readonly (readonly [at: number, low: number | null, high: number | null])[];
  /** The same curve in the period before, moved to this one; drawn thinly behind it. */
  before?: readonly Point[];
}

export interface GraphProps {
  label: string;
  /** Up to eight; the colour follows the place in the list, so keep the order stable. */
  series: Series[];
  value: (v: number) => string;
  height?: number;
  /** Visible time, for example the last hour. Without it: from the first to the last point. */
  from?: number;
  to?: number;
  min?: number;
  max?: number;
  /** Longer silence is drawn as a gap. Without it: two and a half times the usual distance. */
  gapMs?: number;
  threshold?: { value: number; label: string };
  /** Fills below the line; only with one series. */
  area?: boolean;
  /** Moments such as restarts, drawn as thin upright lines and named at the pointer. */
  marks?: readonly { at: number; label: string }[];
  /** Called when a period was marked by dragging. The caller offers the same without a mouse. */
  onRange?: (from: number, to: number) => void;
}

/** Pieces without a gap. A missing measurement is never bridged by a line. */
export function pieces(points: readonly Point[], gapMs?: number): (readonly [number, number])[][] {
  let gap = gapMs;
  if (gap === undefined) {
    const d: number[] = [];
    for (let i = 1; i < points.length; i++) d.push(points[i]![0] - points[i - 1]![0]);
    d.sort((a, b) => a - b);
    gap = (d[d.length >> 1] ?? Infinity) * 2.5;
  }
  const out: (readonly [number, number])[][] = [];
  let cur: (readonly [number, number])[] = [];
  let last = -Infinity;
  for (const [at, v] of points) {
    if (v === null || !Number.isFinite(v) || at - last > gap) {
      if (cur.length) out.push(cur);
      cur = [];
    }
    if (v !== null && Number.isFinite(v)) cur.push([at, v]);
    last = at;
  }
  if (cur.length) out.push(cur);
  return out;
}

/** Round steps for an axis. */
export function ticks(min: number, max: number, count: number): number[] {
  const raw = (max - min) / Math.max(1, count);
  if (!(raw > 0)) return [min];
  const p = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((m) => m * p).find((s) => s >= raw)!;
  const out: number[] = [];
  for (let v = Math.ceil(min / step) * step; v <= max + step * 1e-9; v += step) out.push(Number(v.toPrecision(12)));
  return out;
}
const timeSteps = [1, 5, 10, 30, 60, 300, 600, 1800, 3600, 7200, 21_600, 43_200, 86_400, 172_800, 604_800].map((s) => s * 1000);

const nearest = (p: readonly (readonly [number, ...unknown[]])[], at: number) => {
  let lo = 0;
  let hi = p.length - 1;
  while (lo < hi) {
    const m = (lo + hi) >> 1;
    if (p[m]![0] < at) lo = m + 1;
    else hi = m;
  }
  return lo > 0 && Math.abs(p[lo - 1]![0] - at) < Math.abs((p[lo]?.[0] ?? Infinity) - at) ? lo - 1 : lo;
};

/** Values over time, drawn on a canvas. Gaps stay gaps. Arrow keys read single values. */
export function Graph({ label, series, value, height = 180, from, to, min, max, gapMs, threshold, area, marks, onRange }: GraphProps) {
  const c = useCore();
  const box = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const { width } = useSize(box);
  const { theme, textSize } = useLook();
  const [cursor, setCursor] = useState<number | null>(null);
  const [drag, setDrag] = useState<number | null>(null);
  const [asTable, setAsTable] = useState(false);
  const [dark, setDark] = useState(0);
  useEffect(() => {
    const o = new MutationObserver(() => setDark((n) => n + 1));
    o.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    return () => o.disconnect();
  }, []);

  const all = series.flatMap((s) => s.points);
  const others = series.flatMap((s) => [...(s.before ?? []), ...(s.band ?? []).flatMap(([t, a, b]): Point[] => [[t, a], [t, b]])]);
  const x0 = from ?? Math.min(...all.map((p) => p[0]));
  const x1 = to ?? Math.max(...all.map((p) => p[0]));
  const nums = [...all, ...others].flatMap((p) => (p[1] === null || p[0] < x0 || p[0] > x1 ? [] : [p[1]]));
  const y0 = min ?? nums.reduce((a, b) => Math.min(a, b), 0);
  let y1 = max ?? nums.reduce((a, b) => Math.max(a, b), threshold ? threshold.value : -Infinity) * 1.05;
  if (!(y1 > y0)) y1 = y0 + 1;
  const pad = { left: 56, right: 8, top: 8, bottom: 20 };
  const plot = Math.max(1, width - pad.left - pad.right);
  const X = (t: number) => pad.left + ((t - x0) / Math.max(1, x1 - x0)) * plot;
  const Y = (v: number) => height - pad.bottom - ((v - y0) / (y1 - y0)) * (height - pad.top - pad.bottom);

  useEffect(() => {
    const el = canvas.current;
    const g = el?.getContext('2d');
    if (!el || !g || !width) return;
    const css = getComputedStyle(document.documentElement);
    const col = (n: string) => css.getPropertyValue(n).trim();
    const r = devicePixelRatio || 1;
    el.width = width * r;
    el.height = height * r;
    g.setTransform(r, 0, 0, r, 0, 0);
    g.clearRect(0, 0, width, height);
    g.font = `${0.8125 * parseFloat(css.fontSize || '16')}px "Atkinson Hyperlegible Next Variable", sans-serif`;
    g.lineWidth = 1;
    g.fillStyle = col('--soft');
    g.textBaseline = 'middle';
    g.textAlign = 'right';
    for (const v of ticks(y0, y1, Math.max(2, Math.floor(height / 48)))) {
      const y = Math.round(Y(v)) + 0.5;
      g.strokeStyle = col('--line');
      g.beginPath();
      g.moveTo(pad.left, y);
      g.lineTo(width - pad.right, y);
      g.stroke();
      g.fillText(value(v), pad.left - 8, y);
    }
    if (x1 > x0) {
      const step = timeSteps.find((s) => (x1 - x0) / s <= plot / 80) ?? 604_800_000;
      const zone = new Date(x0).getTimezoneOffset() * 60_000;
      g.textBaseline = 'alphabetic';
      g.textAlign = 'center';
      for (let t = Math.ceil((x0 - zone) / step) * step + zone; t <= x1; t += step) {
        const x = X(t);
        if (x > pad.left + 16 && x < width - 24) g.fillText(step >= 86_400_000 ? format.date(t) : format.time(t, step < 60_000), x, height - 5);
      }
    }
    g.save();
    g.beginPath();
    g.rect(pad.left, 0, plot, height - pad.bottom + 1);
    g.clip();
    g.strokeStyle = col('--edge');
    for (const m of marks ?? []) {
      g.beginPath();
      g.setLineDash([2, 3]);
      g.moveTo(Math.round(X(m.at)) + 0.5, pad.top);
      g.lineTo(Math.round(X(m.at)) + 0.5, height - pad.bottom);
      g.stroke();
    }
    g.setLineDash([]);
    series.slice(0, 8).forEach((s, i) => {
      g.strokeStyle = g.fillStyle = col(`--c${i + 1}`);
      g.lineWidth = 1;
      for (const p of pieces(s.before ?? [], gapMs)) {
        g.beginPath();
        g.globalAlpha = 0.6;
        p.forEach(([t, v], n) => (n ? g.lineTo(X(t), Y(v)) : g.moveTo(X(t), Y(v))));
        g.stroke();
      }
      const high = new Map((s.band ?? []).map((b) => [b[0], b[2]]));
      for (const p of pieces((s.band ?? []).map((b): Point => [b[0], b[1]]), gapMs)) {
        g.beginPath();
        g.globalAlpha = 0.22;
        p.forEach(([t, v], n) => (n ? g.lineTo(X(t), Y(v)) : g.moveTo(X(t), Y(v))));
        for (const [t, v] of p.toReversed()) g.lineTo(X(t), Y(high.get(t) ?? v));
        g.fill();
      }
      g.globalAlpha = 1;
      const color = col(`--c${i + 1}`);
      for (const p of pieces(s.points, gapMs)) {
        g.beginPath();
        p.forEach(([t, v], n) => (n ? g.lineTo(X(t), Y(v)) : g.moveTo(X(t), Y(v))));
        if (area && series.length === 1 && p.length > 1) {
          g.save();
          g.lineTo(X(p.at(-1)![0]), Y(y0));
          g.lineTo(X(p[0]![0]), Y(y0));
          g.globalAlpha = 0.14;
          g.fillStyle = color;
          g.fill();
          g.restore();
          g.beginPath();
          p.forEach(([t, v], n) => (n ? g.lineTo(X(t), Y(v)) : g.moveTo(X(t), Y(v))));
        }
        g.strokeStyle = g.fillStyle = color;
        g.lineWidth = 2;
        g.lineJoin = 'round';
        if (p.length === 1) {
          g.beginPath();
          g.arc(X(p[0]![0]), Y(p[0]![1]), 2, 0, 7);
          g.fill();
        } else g.stroke();
      }
    });
    g.restore();
    if (threshold) {
      g.strokeStyle = g.fillStyle = col('--danger');
      g.lineWidth = 1;
      g.setLineDash([4, 4]);
      g.beginPath();
      g.moveTo(pad.left, Y(threshold.value));
      g.lineTo(width - pad.right, Y(threshold.value));
      g.stroke();
      g.setLineDash([]);
      g.textAlign = 'left';
      g.textBaseline = 'bottom';
      g.fillText(threshold.label, pad.left + 4, Y(threshold.value) - 2);
    }
    if (cursor !== null && drag !== null) {
      g.globalAlpha = 0.18;
      g.fillStyle = col('--accent');
      g.fillRect(X(Math.min(drag, cursor)), pad.top, Math.abs(X(cursor) - X(drag)), height - pad.top - pad.bottom);
      g.globalAlpha = 1;
    }
    if (cursor !== null) {
      g.strokeStyle = col('--edge');
      g.lineWidth = 1;
      g.beginPath();
      g.moveTo(X(cursor), pad.top);
      g.lineTo(X(cursor), height - pad.bottom);
      g.stroke();
    }
  });
  void dark;
  void theme;
  void textSize;

  const longest = series.reduce<Series | undefined>((a, s) => (!a || s.points.length > a.points.length ? s : a), undefined)?.points ?? [];
  const long = x1 - x0 > 86_400_000;
  const when = (at: number) => (long ? format.dateTime(at) : format.time(at, true));
  const near = cursor === null ? [] : (marks ?? []).filter((m) => Math.abs(X(m.at) - X(cursor)) <= 6).slice(0, 4);
  const read = (at: number) => series.map((s, i) => {
    const p = s.points[nearest(s.points, at)];
    const near = (q: Point | undefined) => (q && q[1] !== null && Math.abs(q[0] - at) <= (gapMs ?? (x1 - x0) / 40) ? q[1] : null);
    const b = s.band?.[nearest(s.band, at)];
    const range = b && b[0] === p?.[0] && b[1] !== null && b[2] !== null && b[1] !== b[2] ? c('graph.range', { low: value(b[1]), high: value(b[2]) }) : '';
    const old = s.before ? near(s.before[nearest(s.before, at)]) : null;
    const more = [range, old === null ? '' : c('graph.before', { value: value(old) })].filter(Boolean).join(', ');
    return { name: s.name, more, color: `var(--c${i + 1})`, text: near(p) === null ? c('graph.gap') : value(near(p)!) };
  });
  const move = (e: KeyboardEvent) => {
    const i = cursor === null ? longest.length - 1 : nearest(longest, cursor);
    const n = { ArrowLeft: i - 1, ArrowRight: i + 1, Home: 0, End: longest.length - 1 }[e.key];
    if (n === undefined || e.altKey || !longest.length) return;
    e.preventDefault();
    setCursor(longest[Math.min(longest.length - 1, Math.max(0, n))]![0]);
  };
  const summary = useMemo(() => series.map((s) => {
    const v = s.points.flatMap((p) => (p[1] === null ? [] : [p[1]]));
    return v.length ? c('graph.summary', { name: s.name, last: value(v.at(-1)!), min: value(v.reduce((a, b) => Math.min(a, b))), max: value(v.reduce((a, b) => Math.max(a, b))) }) : c('graph.none', { name: s.name });
  }).join(' '), [series, c, value]);
  const values = cursor === null ? null : read(cursor);
  const left = cursor === null ? 0 : X(cursor);
  const every = Math.max(1, Math.ceil(longest.length / 60));

  return (
    <figure className="m-0 min-w-0">
      <figcaption className="mb-1 flex min-h-6 flex-wrap items-center gap-x-4">
        <span className="font-semibold">{label}</span>
        {series.length > 1 && series.slice(0, 8).map((s, i) => (
          <span key={s.id} className="flex items-center gap-1.5 text-small text-soft"><span aria-hidden className="h-0.5 w-3" style={{ background: `var(--c${i + 1})` }} />{s.name}</span>
        ))}
        <span className="ml-auto"><IconButton small icon={Table2} pressed={asTable} label={c('graph.table')} onClick={() => setAsTable(!asTable)} /></span>
      </figcaption>
      {asTable ? (
        <div className="overflow-auto" style={{ maxHeight: height }} tabIndex={0} role="region" aria-label={label}>
          <table className="w-full text-small tabular-nums">
            <thead><tr><th scope="col" className="text-start font-normal text-soft">{c('graph.time')}</th>{series.map((s) => <th key={s.id} scope="col" className="text-end font-normal text-soft">{s.name}</th>)}</tr></thead>
            <tbody>{longest.filter((_, i) => i % every === 0).toReversed().map(([t]) => <tr key={t}><td>{when(t)}</td>{read(t).map((x) => <td key={x.name} className="text-end">{x.text}</td>)}</tr>)}</tbody>
          </table>
        </div>
      ) : (
        <div ref={box} className="relative rounded-sm" style={{ height }} tabIndex={0} role="application" aria-label={label} aria-describedby={undefined} aria-roledescription={c('graph.role')} onKeyDown={move} onBlur={() => setCursor(null)}
          onPointerMove={(e) => {
            const x = e.clientX - e.currentTarget.getBoundingClientRect().left;
            setCursor(x < pad.left || !longest.length ? null : longest[nearest(longest, x0 + ((x - pad.left) / plot) * (x1 - x0))]![0]);
          }}
          onPointerDown={(e) => {
            if (!onRange || e.button !== 0 || e.pointerType === 'touch' || cursor === null) return;
            e.currentTarget.setPointerCapture(e.pointerId);
            setDrag(cursor);
          }}
          onPointerUp={() => {
            if (drag !== null && cursor !== null && Math.abs(X(cursor) - X(drag)) > 8) onRange?.(Math.min(drag, cursor), Math.max(drag, cursor));
            setDrag(null);
          }}
          onPointerCancel={() => setDrag(null)}
          onPointerLeave={() => drag === null && setCursor(null)}>
          <canvas ref={canvas} aria-hidden className="absolute inset-0 size-full" />
          <p className="sr-only">{summary}</p>
          {values && (
            <div className={cx('pointer-events-none absolute top-1 z-1 rounded-md bg-raised px-2 py-1 text-small shadow-layer')} style={left > width / 2 ? { right: width - left + 8 } : { left: left + 8 }}>
              <p className="text-soft">{when(cursor!)}</p>
              {near.map((m) => <p key={`${m.at} ${m.label}`}>{m.label}</p>)}
              {values.map((v) => <p key={v.name} className="flex items-center gap-1.5 whitespace-nowrap"><span aria-hidden className="h-0.5 w-3" style={{ background: v.color }} />{v.name}<span className="ml-auto pl-3 font-semibold tabular-nums">{v.text}</span>{v.more && <span className="text-soft tabular-nums">{v.more}</span>}</p>)}
            </div>
          )}
          <p className="sr-only" aria-live="polite">{values && `${when(cursor!)}: ${values.map((v) => `${v.name} ${v.text}${v.more && ` (${v.more})`}`).join(', ')}${near.map((m) => `, ${m.label}`).join('')}`}</p>
        </div>
      )}
    </figure>
  );
}

/** A tiny line beside a number. The number itself must be written next to it. */
export function Sparkline({ points, width = 80, height = 20, gapMs, max, min = 0 }: { points: readonly Point[]; width?: number; height?: number; gapMs?: number; max?: number; min?: number }) {
  const d = useMemo(() => {
    const v = points.flatMap((p) => (p[1] === null ? [] : [p[1]]));
    if (!v.length) return '';
    const hi = max ?? Math.max(...v, min + 1e-9);
    const a = points[0]![0];
    const b = Math.max(points.at(-1)![0], a + 1);
    return pieces(points, gapMs).map((p) => p.map(([t, y], i) => `${i ? 'L' : 'M'}${(((t - a) / (b - a)) * width).toFixed(1)} ${(height - 1 - ((Math.min(y, hi) - min) / (hi - min || 1)) * (height - 2)).toFixed(1)}`).join('')).join('');
  }, [points, width, height, gapMs, max, min]);
  return <svg aria-hidden width={width} height={height} viewBox={`0 0 ${width} ${height}`} className="shrink-0"><path d={d} fill="none" stroke="var(--c1)" strokeWidth={1.5} strokeLinejoin="round" /></svg>;
}
