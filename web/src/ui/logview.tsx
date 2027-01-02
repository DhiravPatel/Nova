import { useVirtualizer } from '@tanstack/react-virtual';
import { ArrowDown, ArrowUp, ArrowDownToLine, ChevronRight, Download, Minus, OctagonX, TriangleAlert, WrapText } from 'lucide-react';
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { saveText } from '@/sdk/files.ts';
import { format } from '@/sdk/format.ts';
import { stable } from '@/sdk/store.ts';
import { useStream } from '@/sdk/streams.ts';
import { useConnection } from '@/sdk/window.ts';
import { cx, useCore } from './base.ts';
import { Button, IconButton } from './button.tsx';
import { SearchInput, Select } from './forms.tsx';
import { Toolbar } from './frame.tsx';
import { Empty, Notice, streamState, View } from './states.tsx';
import { Time } from './values.tsx';

/** One line as the server sends it: cleaned, and with secrets hidden. */
export interface LogEntry {
  id: string;
  at?: string;
  text: string;
  level?: 'error' | 'warning' | 'info' | 'debug';
  /** It came from the output for errors. */
  err?: boolean;
  from?: string;
  /** Place in the list of sources. */
  source?: number;
  /** Bytes that were cut off. */
  cut?: number;
  /** So many lines were left out here because they came too fast. */
  skipped?: number;
  /** Place of the entry, for its details. */
  pos?: string;
  /** Values that were asked for as columns. */
  fields?: Record<string, string>;
}
export interface LogMessage {
  seq: number;
  entries: LogEntry[];
  sources?: string[];
  live?: boolean;
  resumed?: boolean;
  looked?: number;
  rate?: number;
  /** Keys of the sources, in their order. */
  keys?: string[];
}

export interface LogViewProps {
  label: string;
  /** Stream whose messages have the shape LogMessage, for example logs.follow. */
  stream: string;
  /** Without speed, text and levels, which the view adds. */
  input: Record<string, unknown>;
  /** Further choices at the beginning of the bar. */
  children?: ReactNode;
  /** Nothing was ever written. */
  empty: { title: string; body?: string };
  /** The source is over, for example because the container has stopped. */
  ended?: string;
  /** Another value begins again after an end, for example the time of the start. */
  again?: string;
  /** Name of a saved file. */
  fileName: string;
  /** Opens the details of an entry; it gets a button then. */
  onEntry?: (e: LogEntry) => void;
  /** Sees every message as well, for what only the caller understands. */
  onMessage?: (m: LogMessage) => void;
  /** The caller chooses the levels in `input`. */
  ownLevels?: boolean;
}

const MOST = 20_000;
/** So many lines are collected while somebody reads further up; then the source waits. */
const WAITING = 20_000;
const FOLD_TRACE = 4;

interface Row {
  key: string;
  entry: LogEntry;
  /** The same text so many times. */
  times: number;
  /** Lines of an error trace below the entry. */
  more: LogEntry[];
  divider?: number;
}

const isTrace = (s: string) => /^(\s+\S|Caused by: |Traceback |\.\.\. \d+ more|goroutine \d+)/.test(s);

/** Folds lines that repeat and long error traces. */
export function fold(entries: readonly LogEntry[]): Row[] {
  const out: Row[] = [];
  for (const e of entries) {
    const last = out.at(-1);
    if (last && !e.skipped && !last.entry.skipped && last.divider === undefined && last.entry.source === e.source && last.entry.from === e.from) {
      if (e.text === last.entry.text && !last.more.length) {
        last.times++;
        continue;
      }
      if (last.times === 1 && isTrace(e.text) && last.entry.text) {
        last.more.push(e);
        continue;
      }
    }
    out.push({ key: e.id, entry: e, times: 1, more: [] });
  }
  return out;
}

const isError = (e: LogEntry) => e.level === 'error';
const sourceColor = ['text-info', 'text-success', 'text-warning', 'text-accent', 'text-danger', 'text-soft'];

/** Marks words without ever reading the text as HTML. */
function Marked({ text, words }: { text: string; words: string }) {
  const find = words.toLowerCase();
  if (!find) return text;
  const low = text.toLowerCase();
  // A few letters change their length in small letters; then nothing is marked.
  if (low.length !== text.length) return text;
  const parts: ReactNode[] = [];
  let at = 0;
  for (let i = low.indexOf(find); i >= 0 && parts.length < 200; i = low.indexOf(find, at)) {
    parts.push(text.slice(at, i), <mark key={i} className="rounded-xs bg-warning/30 text-ink">{text.slice(i, i + find.length)}</mark>);
    at = i + find.length;
  }
  return <>{parts}{text.slice(at)}</>;
}

/** Shows and follows a log. Used for services, files and containers. */
export function LogView({ label, stream, input, children, empty, ended, again, fileName, onEntry, onMessage, ownLevels }: LogViewProps) {
  const c = useCore();
  const conn = useConnection();
  const box = useRef<HTMLDivElement>(null);
  const [mark, setMark] = useState('');
  const [only, setOnly] = useState(false);
  const [level, setLevel] = useState<'all' | 'warnings' | 'errors'>('all');
  const [all, setAll] = useState(false);
  const [wrap, setWrap] = useState(true);
  const [follow, setFollow] = useState(true);
  const [fresh, setFresh] = useState(0);
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const [dividers, setDividers] = useState<ReadonlyMap<string, number>>(new Map());
  const [gap, setGap] = useState<number | null>(null);
  const [info, setInfo] = useState<{ sources: string[]; rate: number; looked: number; loaded: boolean }>({ sources: [], rate: 0, looked: 0, loaded: false });
  const [list, setList] = useState<readonly LogEntry[]>([]);
  const store = useRef({ list: [] as LogEntry[], ids: new Set<string>(), due: 0 as ReturnType<typeof setTimeout> | 0, lost: 0 });
  const following = useRef(follow);
  following.current = follow;

  const full = { ...input, ...(all && { speed: 'all' }), ...(only && mark && { text: mark }), ...(level !== 'all' && { levels: level === 'errors' ? ['error'] : ['error', 'warning'] }) };
  const key = stable(full);
  const clear = () => {
    const s = store.current;
    s.list = [];
    s.ids.clear();
    setList([]);
    setInfo((i) => ({ ...i, loaded: false, looked: 0, rate: 0 }));
    setDividers(new Map());
    setFresh(0);
    setFollow(true);
  };
  const former = useRef(key);
  useLayoutEffect(() => {
    if (former.current === key) return;
    former.current = key;
    clear();
  }, [key]);

  // How long the connection was away, for the notice about the gap.
  useEffect(() => {
    if (conn.lostAt) store.current.lost = conn.lostAt;
  }, [conn.lostAt]);

  const s = useStream<LogMessage>(stream, full, (m) => {
    onMessage?.(m);
    const st = store.current;
    let added = 0;
    for (const e of m.entries) {
      if (st.ids.has(e.id)) continue; // read twice around a break
      st.ids.add(e.id);
      st.list.push(e);
      added += e.skipped || 1;
    }
    if (following.current && st.list.length > MOST * 1.1) {
      for (const e of st.list.splice(0, st.list.length - MOST)) st.ids.delete(e.id);
    }
    if (m.resumed && st.lost) {
      setGap(Math.max(1, Math.round((Date.now() - st.lost) / 1000)));
      st.lost = 0;
    }
    if (m.live || m.sources || m.rate || info.rate) setInfo((i) => ({ sources: m.sources ?? i.sources, rate: m.rate ?? 0, looked: m.looked ?? i.looked, loaded: i.loaded || !!m.live }));
    if (!following.current && info.loaded) setFresh((n) => n + added);
    // Many messages in a moment are drawn once.
    st.due ||= setTimeout(() => {
      st.due = 0;
      setList([...st.list]);
    }, 60);
  }, { onGap: clear });
  useEffect(() => () => clearTimeout(store.current.due || undefined), []);

  const { setPaused, retry, status } = s;
  useEffect(() => setPaused(!follow && fresh > WAITING), [follow, fresh, setPaused]);
  const lastAgain = useRef(again);
  useEffect(() => {
    if (lastAgain.current === again) return;
    lastAgain.current = again;
    if (status === 'ended') retry();
  }, [again, status, retry]);

  const rows = useMemo(() => {
    const out: Row[] = [];
    let from = 0;
    // A dividing line also ends a fold.
    if (dividers.size) {
      list.forEach((e, i) => {
        const at = dividers.get(e.id);
        if (at === undefined) return;
        out.push(...fold(list.slice(from, i + 1)), { key: `line-${e.id}`, entry: e, times: 1, more: [], divider: at });
        from = i + 1;
      });
    }
    return out.concat(fold(from ? list.slice(from) : list));
  }, [list, dividers]);

  const v = useVirtualizer({ count: rows.length, getScrollElement: () => box.current, estimateSize: () => 22, overscan: 20, getItemKey: (i) => rows[i]!.key });
  useLayoutEffect(() => {
    if (follow && rows.length) v.scrollToIndex(rows.length - 1, { align: 'end' });
  }, [rows, follow, v, wrap]);

  const toEnd = () => {
    setFresh(0);
    setFollow(true);
  };
  const onScroll = () => {
    const el = box.current;
    if (!el) return;
    const end = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
    if (end && !follow) toEnd();
  };
  /** Only a movement of the person stops the view, never new lines. */
  const stay = () => follow && rows.length > 0 && setFollow(false);

  const [active, setActive] = useState('');
  const hits = useMemo(() => rows.flatMap((r, i) => (r.divider === undefined && (isError(r.entry) || (mark && r.entry.text.toLowerCase().includes(mark.toLowerCase()))) ? [i] : [])), [rows, mark]);
  const jump = (by: 1 | -1) => {
    const now = rows.findIndex((r) => r.key === active);
    const seen = v.getVirtualItems();
    const from = now >= 0 ? now : by > 0 ? (seen[0]?.index ?? 0) - 1 : (seen.at(-1)?.index ?? rows.length) + 1;
    const next = by > 0 ? hits.find((i) => i > from) : hits.findLast((i) => i < from);
    if (next === undefined) return;
    setFollow(false);
    setActive(rows[next]!.key);
    v.scrollToIndex(next, { align: 'center' });
  };

  const save = () => saveText(`${fileName}.log`, list.map((e) => (e.skipped ? c('log.skipped', { count: e.skipped }) : [e.at, info.sources.length > 1 && info.sources[e.source ?? 0], e.from, e.text].filter(Boolean).join(' '))).join('\n'));
  const last = list.findLast((e) => e.at)?.at;
  const filtered = level !== 'all' || (only && !!mark);
  const state = streamState(s, info.loaded || list.length ? rows : undefined);

  return (
    <div className="@container flex h-full min-h-0 flex-col">
      <Toolbar label={c('log.bar')}>
        {children}
        <div className="w-44"><SearchInput value={mark} onChange={setMark} landmark={false} label={c('log.mark')} /></div>
        {!ownLevels && <Select small label={c('log.level.label')} value={level} onChange={setLevel} options={[{ value: 'all', label: c('log.level.all') }, { value: 'warnings', label: c('log.level.warnings') }, { value: 'errors', label: c('log.level.errors') }]} />}
        {mark && <Button small variant={only ? 'primary' : undefined} aria-pressed={only} onClick={() => setOnly(!only)}>{c('log.only')}</Button>}
        <Toolbar.Space />
        <Toolbar.Group label={c('log.tools')}>
          <IconButton icon={ArrowUp} label={c('log.previous')} disabledReason={hits.length ? undefined : c('log.noHits')} onClick={() => jump(-1)} />
          <IconButton icon={ArrowDown} label={c('log.next')} disabledReason={hits.length ? undefined : c('log.noHits')} onClick={() => jump(1)} />
          <IconButton icon={Minus} label={c('log.divide')} disabledReason={list.length ? undefined : c('log.noLines')} onClick={() => setDividers((d) => new Map(d).set(list.at(-1)!.id, Date.now()))} />
          <IconButton icon={WrapText} label={c('log.wrap')} pressed={wrap} onClick={() => setWrap(!wrap)} />
          <IconButton icon={Download} label={c('log.save')} disabledReason={list.length ? undefined : c('log.noLines')} onClick={save} />
        </Toolbar.Group>
      </Toolbar>
      {gap !== null && <div className="shrink-0 p-2"><Notice tone="success" onClose={() => setGap(null)}>{c('log.resumed', { count: gap })}</Notice></div>}
      <div className="relative min-h-0 flex-1">
        <View state={state} skeleton="text" isEmpty={(r) => !r.length} empty={filtered ? { title: c('log.nothing'), body: c('log.looked', { count: info.looked }), action: { label: c('view.clear'), run: () => { setLevel('all'); setOnly(false); } } } : empty}>
          {(r) => r.length === 0 ? <Empty title={c('log.nothing')} /> : (
            <div ref={box} role="log" aria-live="off" aria-label={label} tabIndex={0} data-inset-focus="" onScroll={onScroll}
              onWheel={(e) => e.deltaY < 0 && stay()} onTouchMove={stay} onPointerDown={(e) => e.target === e.currentTarget && stay()}
              onKeyDown={(e) => {
                if (e.target !== e.currentTarget) return;
                if (['ArrowUp', 'PageUp', 'Home'].includes(e.key)) stay();
                else if (e.key === 'End') toEnd();
                else if (e.key === 'n' || e.key === 'p') jump(e.key === 'n' ? 1 : -1);
              }}
              className="h-full overflow-auto overscroll-contain bg-sunken font-mono text-small leading-[1.55]">
              <div style={{ height: v.getTotalSize(), minWidth: '100%', width: wrap ? undefined : 'max-content', position: 'relative' }}>
                {v.getVirtualItems().map((i) => {
                  const x = r[i.index];
                  if (!x) return null;
                  return (
                    <div key={i.key} data-index={i.index} ref={v.measureElement} style={{ transform: `translateY(${i.start}px)` }} className="absolute inset-x-0 top-0">
                      <LogRow row={x} wrap={wrap} mark={mark} active={x.key === active} sources={info.sources} open={open.has(x.key)}
                        toggle={() => setOpen((o) => { const n = new Set(o); if (!n.delete(x.key)) n.add(x.key); return n; })} showAll={() => setAll(true)} onEntry={onEntry} />
                    </div>
                  );
                })}
              </div>
            </div>
          )}
        </View>
        {!follow && list.length > 0 && (
          <div className="absolute inset-x-0 bottom-3 flex justify-center">
            <Button variant="primary" icon={ArrowDownToLine} onClick={toEnd}>{fresh ? c('log.fresh', { count: fresh }) : c('log.toEnd')}</Button>
          </div>
        )}
      </div>
      <div className="flex shrink-0 flex-wrap items-center gap-x-3 border-t border-line px-(--pad) py-1 text-small text-soft">
        <span role="status">{s.status === 'ended' && !s.fault ? (ended ?? c('log.ended')) : s.status === 'paused' ? c('log.waiting') : follow ? c('log.following') : c('log.stopped')}</span>
        {last && <span>{c('log.last')} <Time at={last} /></span>}
        {info.rate > 0 && <span className="text-warning">{c(all ? 'log.rateAll' : 'log.rate', { count: info.rate })}</span>}
        {all && <Button small variant="quiet" onClick={() => setAll(false)}>{c('log.sample')}</Button>}
        <span className="ml-auto tabular-nums">{c('log.count', { count: list.length })}</span>
      </div>
    </div>
  );
}

function LogRow({ row, wrap, mark, active, sources, open, toggle, showAll, onEntry }: { row: Row; wrap: boolean; mark: string; active: boolean; sources: string[]; open: boolean; toggle: () => void; showAll: () => void; onEntry?: (e: LogEntry) => void }) {
  const c = useCore();
  const e = row.entry;
  if (row.divider !== undefined) return <div role="separator" className="flex items-center gap-2 px-2 py-1 text-accent"><span className="h-px flex-1 bg-accent" />{format.exact(row.divider)}<span className="h-px flex-1 bg-accent" /></div>;
  if (e.skipped) {
    return (
      <div className="flex flex-wrap items-center gap-2 border-y border-dashed border-line px-2 py-0.5 text-warning">
        {c('log.skipped', { count: e.skipped })}<Button small variant="quiet" onClick={showAll}>{c('log.showAll')}</Button>
      </div>
    );
  }
  const many = sources.length > 1;
  const long = row.more.length >= FOLD_TRACE;
  const more = long && !open ? [] : row.more;
  const text = cx('min-w-0 flex-1', wrap ? 'whitespace-pre-wrap [overflow-wrap:anywhere]' : 'whitespace-pre');
  const Icon = e.level === 'error' ? OctagonX : e.level === 'warning' ? TriangleAlert : null;
  return (
    <div className={cx('flex items-start gap-2 border-l-2 px-2 hover:bg-hover', active ? 'border-accent bg-tint' : e.level === 'error' ? 'border-danger bg-danger/5' : e.level === 'warning' ? 'border-warning' : 'border-transparent')}>
      <span className="flex h-[1.55em] w-4 shrink-0 items-center">
        {Icon && <Icon size={13} aria-hidden className={e.level === 'error' ? 'text-danger' : 'text-warning'} />}
        {Icon && <span className="sr-only">{c(`log.is.${e.level as 'error'}`)}</span>}
      </span>
      {e.at && <time dateTime={e.at} title={format.exact(e.at)} className="hidden shrink-0 text-soft tabular-nums @md:block">{format.time(e.at, true)}</time>}
      {many && <span className={cx('w-24 shrink-0 truncate font-semibold', sourceColor[(e.source ?? 0) % sourceColor.length])} title={sources[e.source ?? 0]}>{sources[e.source ?? 0]}</span>}
      {e.from && <span className="hidden max-w-40 shrink-0 truncate text-soft @2xl:block">{e.from}</span>}
      <div className={text}>
        {e.fields && Object.entries(e.fields).map(([k, x]) => <span key={k} className="mr-2 rounded-sm bg-hover px-1"><span className="text-soft">{k}</span> {x}</span>)}
        <Marked text={e.text} words={mark} />
        {e.cut ? <span className="text-warning"> {c('log.cut', { size: format.bytes(e.cut) })}</span> : null}
        {row.times > 1 && <span className="ml-2 rounded-sm border border-current/35 px-1 text-soft">{c('log.times', { count: row.times })}</span>}
        {more.map((x) => <div key={x.id}><Marked text={x.text} words={mark} /></div>)}
        {long && <div><Button small variant="quiet" aria-expanded={open} onClick={toggle}>{open ? c('log.less') : c('log.more', { count: row.more.length })}</Button></div>}
      </div>
      {onEntry && e.pos && <button type="button" aria-label={c('log.details')} title={c('log.details')} onClick={() => onEntry(e)} className="sticky right-0 flex h-[1.55em] w-7 shrink-0 items-center justify-center rounded-sm bg-sunken text-soft hover:bg-hover hover:text-ink pointer-coarse:h-9 pointer-coarse:w-9"><ChevronRight size={15} aria-hidden /></button>}
    </div>
  );
}
