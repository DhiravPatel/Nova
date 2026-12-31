import { FileDown, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, notify, notifyFault, useLook } from '@/sdk';
import { display } from '@/shared/names';
import { bringBack } from './OpenBar.tsx';
import { Button, CodeBlock, DataGrid, Dialog, Disclosure, Graph, Notice, Progress, State, type GridPlace, type Point } from '@/ui';
import { ExportDialog } from './Export.tsx';
import type { Cell, Connection, Saved } from './types.ts';
import type { QueryWindow, Result } from './windows.ts';
import { CellView, isBinary, textOf } from './work.tsx';

const verbOf = (t: T, r: Result) => t('result.title', { count: r.index + 1, verb: r.verb.toUpperCase() });

/** One result for each statement, as the rows arrive. */
export function Results({ w, c }: { w: QueryWindow; c: Connection }) {
  const t = useT('dbs');
  const only = w.results.length === 1;
  return (
    <div className={only ? 'flex h-full min-h-0 flex-col' : 'flex flex-col'}>
      {w.running && !w.results.length && <div className="p-3"><Progress label={t('query.running')} step={t('query.waiting')} /></div>}
      {w.results.map((r) => <OneResult key={r.index} r={r} w={w} c={c} fill={only} />)}
    </div>
  );
}

function OneResult({ r, w, c, fill }: { r: Result; w: QueryWindow; c: Connection; fill: boolean }) {
  const t = useT('dbs');
  const [out, setOut] = useState(false);
  const busy = w.running && !r.done && r === w.results.at(-1);
  const table = r.columns.length > 0;
  const text = w.ran?.text.slice(r.start, r.end) ?? '';
  return (
    <section aria-label={verbOf(t, r)} className={fill ? 'flex min-h-0 flex-1 flex-col' : 'border-b border-line'}>
      <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 px-3 py-1.5 text-small">
        <h2 className="font-semibold">{verbOf(t, r)}</h2>
        <span role="status">
          {busy ? <State tone="busy">{table ? t('result.arriving', { count: r.rows.length }) : t('query.waiting')}</State>
            : r.done ? <State tone="success">{r.reads || table ? t('result.rows', { count: r.done.rows }) : t('result.affected', { count: r.done.affected })}</State>
              : w.open ? <State tone="warning">{t('result.open')}</State> : null}
        </span>
        {r.done && <span className="text-soft">{format.duration(r.done.tookMs)}</span>}
        {r.done?.copy && <Button small icon={Undo2} onClick={() => { const copy = r.done!.copy!; void bringBack(c.id, copy).then(() => notify({ text: t('write.undone') }), notifyFault); }}>{t('copy.verb')}</Button>}
        {table && r.done && can('databases.export') && text && <span className="ml-auto"><Button small variant="quiet" icon={FileDown} onClick={() => setOut(true)}>{t('export.open')}</Button></span>}
      </div>
      {r.done?.cut && <div className="px-3 pb-2"><Notice>{t('result.cut', { count: r.rows.length })}</Notice></div>}
      {table && (r.rows.length ? <div className={fill ? 'min-h-0 flex-1' : 'h-72'}><ValueGrid label={t('result.values', { count: r.index + 1 })} columns={r.columns} rows={r.rows} /></div> : r.done && <p className="px-3 pb-3 text-soft">{t('result.nothing')}</p>)}
      {out && <ExportDialog c={c} source={{ text, values: w.values }} columns={r.columns.map((x) => x.name)} onClose={() => setOut(false)} />}
    </section>
  );
}

export function ValueGrid({ label, columns, rows }: { label: string; columns: Result['columns']; rows: Cell[][] }) {
  const t = useT('dbs');
  const [open, setOpen] = useState<GridPlace | null>(null);
  const v = open ? rows[open.row]?.[open.col] : undefined;
  return (
    <>
      <DataGrid label={label} rows={rows.length} rowKey={String} onOpen={setOpen} text={(r, n) => textOf(rows[r]![n])}
        columns={columns.map((x, i) => ({ id: String(i), header: display(x.name), sub: x.type, width: x.class === 'number' ? 120 : x.class === 'bool' ? 90 : x.class === 'time' ? 210 : Math.min(320, Math.max(150, x.name.length * 9 + 40)), align: x.class === 'number' ? 'end' as const : 'start' as const }))}
        cell={(r, n) => <CellView value={rows[r]![n]} cls={columns[n]!.class} />} />
      {open && <Dialog open onClose={() => setOpen(null)} title={t('value.of', { column: display(columns[open.col]!.name) })}>{v === null || v === '' || isBinary(v) ? <CellView value={v} /> : <CodeBlock wrap label={t('value.of', { column: display(columns[open.col]!.name) })} text={textOf(v)} />}</Dialog>}
    </>
  );
}

/** A saved query as a table, one large number, or a chart. The table is always one click away. */
export function Shown({ q, r, label }: { q: Pick<Saved, 'show' | 'chart' | 'name'>; r: Result; label: string }) {
  const t = useT('dbs');
  if (!r.rows.length) return <p className="text-soft">{t('result.nothing')}</p>;
  const grid = <div className="h-80 rounded-md border border-line"><ValueGrid label={label} columns={r.columns} rows={r.rows} /></div>;
  if (q.show === 'number') {
    const v = textOf(r.rows[0]![0]);
    return <div className="flex flex-col gap-3"><p className="text-large font-semibold tabular-nums">{r.columns[0]?.class === 'number' && Number.isSafeInteger(Number(v)) ? format.number(Number(v)) : <CellView value={r.rows[0]![0]} />}</p><p className="text-soft">{display(r.columns[0]?.name ?? '')}</p>{(r.rows.length > 1 || r.columns.length > 1) && <Disclosure title={t('chart.asTable')}>{grid}</Disclosure>}</div>;
  }
  if (q.show === 'chart') return <div className="flex flex-col gap-3"><Chart q={q} r={r} /><Disclosure title={t('chart.asTable')}>{grid}</Disclosure></div>;
  return grid;
}

const MOST = 25;
/** Values over time as a line, everything else as bars from one line at zero, each with its number. */
function Chart({ q, r }: { q: Pick<Saved, 'chart' | 'name'>; r: Result }) {
  const t = useT('dbs');
  useLook();
  const at = (name: string | undefined, otherwise: number) => { const i = r.columns.findIndex((c) => c.name === name); return i < 0 ? otherwise : i; };
  const named = (q.chart?.y ?? []).map((n) => at(n, -1)).filter((i) => i >= 0);
  const ys = named.length ? named : [r.columns.findIndex((c) => c.class === 'number')];
  const y = ys[0]!;
  const x = at(q.chart?.x, r.columns.findIndex((_, i) => !ys.includes(i)));
  if (y < 0 || x < 0) return <Notice tone="warning">{t('chart.impossible')}</Notice>;
  const by = display(r.columns[x]!.name);
  if (r.columns[x]!.class === 'time' || r.columns[x]!.class === 'date') {
    const lines = ys.map((i) => ({
      id: String(i), name: display(r.columns[i]!.name),
      points: r.rows.map((row): Point => [new Date(textOf(row[x]).replace(' ', 'T').replace(/([+-]\d{2})$/, '$1:00')).getTime(), number(row[i])]).filter((p) => Number.isFinite(p[0])).sort((a, b) => a[0] - b[0]),
    }));
    return <Graph label={t('chart.title', { value: format.list(lines.map((l) => l.name)), by })} value={(v) => format.number(v, 2)} series={lines} area={lines.length === 1} gapMs={Infinity} />;
  }
  // Values of different size have no common scale, so each gets a drawing of its own.
  return <div className="flex flex-col gap-6">{ys.map((i) => <Bars key={i} r={r} x={x} y={i} title={t('chart.title', { value: display(r.columns[i]!.name), by })} />)}</div>;
}

const number = (c: Cell | undefined) => (c === null || c === undefined || textOf(c) === '' ? null : Number(textOf(c)));
function Bars({ r, x, y, title }: { r: Result; x: number; y: number; title: string }) {
  const t = useT('dbs');
  const rows = r.rows.slice(0, MOST).map((row) => ({ name: textOf(row[x]), value: number(row[y]) }));
  const nums = rows.map((b) => b.value ?? 0);
  const low = Math.min(0, ...nums);
  const span = Math.max(0, ...nums) - low || 1;
  return (
    <figure className="m-0">
      <figcaption className="mb-2 font-semibold">{title}</figcaption>
      <ul className="flex flex-col gap-0.5">
        {rows.map((b, i) => (
          <li key={i} className="grid min-h-7 grid-cols-[minmax(4rem,10rem)_1fr_auto] items-center gap-3 rounded-sm hover:bg-hover" title={`${b.name}: ${b.value === null ? t('value.none') : format.number(b.value, 6)}`}>
            <span className="truncate text-end text-small">{display(b.name) || t('value.empty')}</span>
            <span aria-hidden className="relative h-4"><span className="absolute -inset-y-1.5 w-px bg-edge" style={{ left: `${(-low / span) * 100}%` }} />{b.value !== null && <span className={b.value < 0 ? 'absolute inset-y-0 rounded-l-sm bg-(--c1)' : 'absolute inset-y-0 rounded-r-sm bg-(--c1)'} style={{ left: `${((Math.min(0, b.value) - low) / span) * 100}%`, width: `${(Math.abs(b.value) / span) * 100}%` }} />}</span>
            <span className="text-small tabular-nums">{b.value === null ? t('value.none') : format.number(b.value, 2)}</span>
          </li>
        ))}
      </ul>
      {r.rows.length > MOST && <p className="mt-2 text-small text-soft">{t('chart.cut', { shown: MOST, count: r.rows.length })}</p>}
    </figure>
  );
}
