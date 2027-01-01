import { Filter, Search as Glass, Square, X } from 'lucide-react';
import { createElement, useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, startFileDrag, useStream } from '@/sdk';
import { Badge, Button, Checkbox, Dialog, Empty, FaultNotice, Field, IconButton, LineButton, NumberInput, Notice, Popover, TextInput, Time } from '@/ui';
import { iconOf } from './icons.ts';
import { baseOf, display, parentOf } from './names.ts';
import type { SearchEnd, SearchHit, SearchIn, SearchLine, SearchMessage } from './types.ts';
import { has } from './work.tsx';

/** What was chosen besides the words. Kept in the address of the window. */
export type Query = Omit<SearchIn, 'path' | 'text'>;
const kinds = ['folder', 'picture', 'document', 'code', 'archive', 'media', 'log'];
const extra = ['dependencies', 'builds', 'versions'];
const MB = 1e6;
const PAGE = 200;

/** Files by name, kind, size, date, owner or content (FIL-10). Everything arrives while the search goes on. */
export function Search({ path, text, query, set, close, show }: {
  path: string; text: string; query: Query; set: (text: string, q: Query) => void; close: () => void; show: (path: string, folder: boolean) => void;
}) {
  const t = useT('fil');
  const [words, setWords] = useState(text);
  useEffect(() => setWords(text), [text]);
  const [round, setRound] = useState(0);
  const [stopped, setStopped] = useState(false);
  const [asking, setAsking] = useState(false);
  const filters = [query.kinds?.length, query.minSize, query.maxSize, query.since, query.until, query.owner].filter(Boolean).length;
  const ready = !!text || filters > 0;
  const input = useMemo(() => ({ path, ...(text ? { text } : {}), ...query }), [path, text, query]);
  const key = JSON.stringify(input) + round;
  const put = (q: Partial<Query>) => set(words.trim(), clean({ ...query, ...q }));
  const go = () => {
    setStopped(false);
    if (words.trim() === text) setRound((n) => n + 1);
    else set(words.trim(), query);
  };
  return (
    <section aria-label={t('search.title')} className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-line px-(--pad) py-2">
        <div className="min-w-44 flex-1"><TextInput autoFocus label={t(query.inside ? 'search.wordsInside' : 'search.words')} value={words} onChange={setWords} onEnter={go} /></div>
        <Button variant="primary" icon={Glass} onClick={go}>{t('search.go')}</Button>
        <Popover label={t('search.filters')} align="end" open={asking} onOpenChange={setAsking} trigger={<Button icon={Filter}>{filters ? t('search.filtersOn', { count: filters }) : t('search.filters')}</Button>}>
          <Filters query={query} put={put} />
        </Popover>
        <IconButton icon={X} label={t('search.close')} onClick={close} />
        <div className="flex w-full flex-wrap gap-x-4 gap-y-1">
          <Checkbox label={t('search.inside')} checked={!!query.inside} onChange={(inside) => put({ inside })} />
          <Checkbox label={t('search.pattern')} checked={!!query.pattern} onChange={(pattern) => put({ pattern })} />
          <Checkbox label={t('search.matchCase')} checked={!!query.matchCase} onChange={(matchCase) => put({ matchCase })} />
        </div>
      </div>
      {ready ? <Results key={key} input={input} stopped={stopped} stop={() => setStopped(true)} again={go} put={put} query={query} show={show} /> : <Empty icon={Glass} title={t('search.start')} body={t('search.startBody', { folder: display(path) })} />}
    </section>
  );
}

const clean = (q: Query): Query => Object.fromEntries(Object.entries(q).filter(([, v]) => (Array.isArray(v) ? v.length : v))) as Query;
const day = (s?: string) => s?.slice(0, 10) ?? '';
const toggled = (l: string[] | undefined, k: string, on: boolean) => (on ? [...(l ?? []), k] : (l ?? []).filter((x) => x !== k));

function Filters({ query: q, put }: { query: Query; put: (q: Partial<Query>) => void }) {
  const t = useT('fil');
  const [owner, setOwner] = useState(q.owner ?? '');
  return (
    <div className="flex max-h-[60vh] flex-col gap-3 overflow-auto p-1">
      <fieldset><legend className="font-semibold">{t('kind')}</legend><div className="grid grid-cols-2">{kinds.map((k) => <Checkbox key={k} label={t(`search.kinds.${k}`)} checked={!!q.kinds?.includes(k)} onChange={(on) => put({ kinds: toggled(q.kinds, k, on) })} />)}</div></fieldset>
      <div className="grid grid-cols-2 gap-2">
        <Field label={t('search.larger')}><NumberInput min={0} max={10_000_000} unit="MB" value={q.minSize ? q.minSize / MB : null} onChange={(v) => put({ minSize: v ? Math.round(v * MB) : undefined })} /></Field>
        <Field label={t('search.smaller')}><NumberInput min={0} max={10_000_000} unit="MB" value={q.maxSize ? q.maxSize / MB : null} onChange={(v) => put({ maxSize: v ? Math.round(v * MB) : undefined })} /></Field>
        <Field label={t('search.since')}><TextInput type="date" value={day(q.since)} onChange={(v) => put({ since: v ? `${v}T00:00:00Z` : undefined })} /></Field>
        <Field label={t('search.until')}><TextInput type="date" value={day(q.until)} onChange={(v) => put({ until: v ? `${v}T23:59:59Z` : undefined })} /></Field>
      </div>
      <Field label={t('owner')}><TextInput value={owner} onChange={setOwner} onEnter={() => put({ owner: owner.trim() || undefined })} /></Field>
      <div><Button small onClick={() => put({ owner: owner.trim() || undefined })} disabledReason={owner.trim() === (q.owner ?? '') ? t('search.sameOwner') : undefined}>{t('search.useOwner')}</Button></div>
      <fieldset><legend className="font-semibold">{t('search.also')}</legend>{extra.map((k) => <Checkbox key={k} label={t(`search.extra.${k}`)} checked={!!q.include?.includes(k)} onChange={(on) => put({ include: toggled(q.include, k, on) })} />)}</fieldset>
    </div>
  );
}

function Results({ input, stopped, stop, again, put, query, show }: { input: SearchIn; stopped: boolean; stop: () => void; again: () => void; put: (q: Partial<Query>) => void; query: Query; show: (path: string, folder: boolean) => void }) {
  const t = useT('fil');
  const [hits, setHits] = useState<SearchHit[]>([]);
  const [files, setFiles] = useState(0);
  const [end, setEnd] = useState<SearchEnd | null>(null);
  const [shown, setShown] = useState(PAGE);
  const [listing, setListing] = useState(false);
  const s = useStream<SearchMessage>('files.search', input, (m) => {
    if (m.hits) setHits((h) => {
      const have = new Set(h.map((x) => x.path));
      return [...h, ...m.hits!.filter((x) => !have.has(x.path))];
    });
    if (m.state) setFiles(m.state.files);
    if (m.end) { setFiles(m.end.files); setEnd(m.end); }
  }, { enabled: !end && !stopped, whenHidden: 'keep' });
  const running = !end && !stopped && !s.fault;
  const denied = end?.counts.access ?? 0;
  const left = extra.filter((k) => end?.counts[k]);
  const system = (end?.counts.system ?? 0) + (end?.counts.network ?? 0);
  const places = end?.skipped.filter((x) => ['access', 'network', 'disk', 'system'].includes(x.why)) ?? [];
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 px-(--pad) py-2 text-small">
        <p role="status" className="min-w-0 flex-1">
          {running ? t('search.running', { count: files }) : t(stopped ? 'search.stopped' : 'search.done', { found: hits.length, count: files })} {running && hits.length > 0 && t('search.soFar', { count: hits.length })}
        </p>
        {running && <Button small icon={Square} onClick={stop}>{t('search.stop')}</Button>}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {s.fault && <div className="p-(--pad)"><FaultNotice fault={s.fault} retry={again} /></div>}
        {end && (denied > 0 || left.length > 0 || system > 0 || end.more) && (
          <div className="flex flex-col gap-2 px-(--pad) pb-2">
            {end.more && <Notice tone="info">{t('search.more')}</Notice>}
            {denied > 0 && <Notice tone="warning" title={t('search.denied', { count: denied })} action={{ label: t('search.which'), run: () => setListing(true) }} />}
            {system > 0 && <Notice tone="info" action={{ label: t('search.which'), run: () => setListing(true) }}>{t('search.system', { count: system })}</Notice>}
            {left.length > 0 && <Notice tone="info" action={{ label: t('search.lookThere'), run: () => put({ include: [...(query.include ?? []), ...left] }) }}>{t('search.left', { names: format.list(left.map((k) => t(`search.extra.${k}`).toLowerCase())) })}</Notice>}
          </div>
        )}
        {end && !hits.length && <Empty icon={Glass} title={t('search.nothing')} body={t('search.nothingBody', { count: files })} action={query.inside ? undefined : { label: t('search.alsoInside'), run: () => put({ inside: true }) }} />}
        <ul aria-label={t('search.results')} className="divide-y divide-line">
          {hits.slice(0, shown).map((h) => <Hit key={h.path} h={h} base={input.path} show={show} />)}
        </ul>
        {hits.length > shown && <div className="p-(--pad)"><Button onClick={() => setShown((n) => n + PAGE)}>{t('search.next', { count: Math.min(PAGE, hits.length - shown) })}</Button></div>}
      </div>
      {listing && (
        <Dialog open onClose={() => setListing(false)} title={t('search.places')} description={end!.skipped.length >= 200 ? t('search.firstPlaces') : undefined}>
          <ul className="max-h-96 overflow-auto">{places.map((x) => <li key={x.path + x.why} className="flex flex-wrap justify-between gap-x-3 py-1"><span className="font-mono [overflow-wrap:anywhere]">{display(x.path)}</span><span className="text-small text-soft">{t(`search.why.${x.why}`)}</span></li>)}</ul>
        </Dialog>
      )}
    </div>
  );
}

function Hit({ h, base, show }: { h: SearchHit; base: string; show: (path: string, folder: boolean) => void }) {
  const t = useT('fil');
  const folder = h.kind === 'folder';
  const above = parentOf(h.path);
  const open = (l: SearchLine) => (has('editor') ? openApp('editor', { path: h.path, line: l.line, col: l.col }) : show(h.path, false));
  return (
    <li className="px-(--pad) py-1.5">
      <LineButton onDragStart={(e) => startFileDrag(e, [{ path: h.path, folder }])} onClick={() => show(h.path, folder)}>
        {createElement(iconOf({ name: baseOf(h.path), kind: h.kind }), { size: 18, 'aria-hidden': true, className: 'shrink-0 text-soft' })}
        <span className="min-w-0"><span className="[overflow-wrap:anywhere]">{display(baseOf(h.path))}</span> <span className="text-small text-soft [overflow-wrap:anywhere]">{above === base ? '' : display(above)}</span></span>
        <span className="ml-auto shrink-0 text-small text-soft tabular-nums">{folder ? '' : format.bytes(h.size)} <Time at={h.modifiedAt} /></span>
      </LineButton>
      {h.binary && <p className="pl-7 text-small text-soft">{t('search.binary')}</p>}
      {h.secret && <p className="pl-7 text-small"><Badge tone="warning">{t('search.secret')}</Badge></p>}
      {h.lines?.map((l) => (
        <LineButton inset={1} key={`${l.line}:${l.col}`} label={t('search.openLine', { line: l.line, name: display(baseOf(h.path)) })} onClick={() => open(l)}>
          <span className="w-10 shrink-0 self-start text-end font-mono text-small text-soft tabular-nums">{l.line}</span>
          <span className="min-w-0 font-mono text-small whitespace-pre-wrap [overflow-wrap:anywhere]">
            {l.before !== undefined && <span className="block text-soft">{display(l.before)}</span>}
            <span className="block">{display(l.text.slice(0, l.from))}<mark className="rounded-sm bg-tint font-semibold text-ink">{display(l.text.slice(l.from, l.to))}</mark>{display(l.text.slice(l.to))}</span>
            {l.after !== undefined && <span className="block text-soft">{display(l.after)}</span>}
          </span>
        </LineButton>
      ))}
      {(h.count ?? 0) > (h.lines?.length ?? 0) && <p className="pl-7 text-small text-soft">{t('search.moreLines', { count: h.count! - (h.lines?.length ?? 0) })}</p>}
    </li>
  );
}
