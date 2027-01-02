import { CaseSensitive, EyeOff, Regex, Replace, Undo2, WholeWord } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { format, isCancelled, notify, notifyFault, toFault, useStream, wish } from '@/sdk';
import { Button, Checkbox, Disclosure, FaultNotice, Field, IconButton, Notice, TextInput, type MenuItem, type TreeNode } from '@/ui';
import { ClickTree } from './ClickTree.tsx';
import { expand } from './expand.ts';
import { shown } from './types.ts';

export interface Pattern { text: string; regex?: boolean; case?: boolean; word?: boolean }
export interface Hit { line: number; col: number; len: number; text: string; at: number; groups?: string[] }
export interface HitFile { path: string; version: string; hits: Hit[]; more?: boolean; protected?: boolean }
interface Done { searched: number; files: number; hits: number; partial?: boolean; left: number; large: number; slow: string[] }
export interface Replaced { point?: string; files: { path: string; version: string }[]; hits: number; kept: { path: string; why: string }[] }

const words = (s: string) => s.split(',').map((x) => x.trim()).filter(Boolean).slice(0, 50);

/** What happened to files that were changed together, in one sentence; the way back is offered with it (EDT-04, EDT-06). */
export function tellReplaced(t: ReturnType<typeof useT>, root: string, r: Replaced, after: () => void): void {
  const back = async () => {
    try {
      const b = await wish<Replaced>('editor.replace.undo', { path: root, id: r.point });
      notify({ tone: b.kept.length ? 'warning' : 'success', text: b.kept.length ? t('search.backPart', { count: b.files.length, left: format.list(b.kept.slice(0, 3).map((k) => shown(k.path))) }) : t('search.back', { count: b.files.length }) });
      after();
    } catch (e) {
      if (!isCancelled(e)) notifyFault(e);
    }
  };
  notify({ tone: r.kept.length ? 'warning' : 'success', text: t('search.replaced', { count: r.files.length, left: r.kept.length, names: format.list(r.kept.slice(0, 5).map((k) => shown(k.path))) }), ...(r.point ? { undo: back } : {}) });
  after();
}

/** Looks in all files of the project and replaces there, always with a preview first (EDT-04). */
export function SearchPanel({ root, start, canWrite, unsaved, saveAll, onOpen, onChanged }: {
  root: string; start?: string; canWrite: boolean; unsaved: number; saveAll: () => Promise<void>;
  onOpen: (path: string, line: number, col: number) => void; onChanged: (files: number) => void;
}) {
  const t = useT('edt');
  const [p, setP] = useState<Pattern>({ text: start ?? '' });
  const [late, setLate] = useState(p);
  const [put, setPut] = useState('');
  const [replacing, setReplacing] = useState(false);
  const [only, setOnly] = useState('');
  const [without, setWithout] = useState('');
  const [deps, setDeps] = useState(false);
  const [round, setRound] = useState(0);
  const first = useRef<HTMLDivElement>(null);
  useEffect(() => { if (start) setP((o) => ({ ...o, text: start })); }, [start]);
  useEffect(() => {
    const x = setTimeout(() => setLate(p), 250);
    return () => clearTimeout(x);
  }, [p]);
  useEffect(() => { first.current?.querySelector('input')?.focus(); }, []);
  const input = useMemo(() => ({ path: root, ...late, only: words(only), without: words(without), deps }), [root, late, only, without, deps]);
  const flag = (k: 'case' | 'word' | 'regex', icon: typeof Regex) => <IconButton small plain icon={icon} label={t(`search.${k}`)} pressed={!!p[k]} onClick={() => setP({ ...p, [k]: !p[k] })} />;
  return (
    <section aria-label={t('search.title')} className="flex h-full min-h-0 flex-col">
      <div ref={first} className="flex max-h-[60%] shrink-0 flex-col gap-2 overflow-y-auto border-b border-line p-2">
        <Field label={t('search.text')} required><TextInput value={p.text} onChange={(text) => setP({ ...p, text })} /></Field>
        <div className="flex items-center gap-1">
          {flag('case', CaseSensitive)}{flag('word', WholeWord)}{flag('regex', Regex)}
          <span className="flex-1" />
          {canWrite && <IconButton small plain icon={Replace} label={t('search.replace')} pressed={replacing} onClick={() => setReplacing(!replacing)} />}
        </div>
        {replacing && <Field label={t('search.with')}><TextInput value={put} onChange={setPut} /></Field>}
        <Disclosure title={t('search.where')}>
          <div className="flex flex-col gap-2">
            <Field label={t('search.only')} hint={t('search.onlyHint')}><TextInput value={only} onChange={setOnly} /></Field>
            <Field label={t('search.without')}><TextInput value={without} onChange={setWithout} /></Field>
            <Checkbox label={t('search.deps')} hint={t('search.depsHint')} checked={deps} onChange={setDeps} />
          </div>
        </Disclosure>
      </div>
      {late.text ? (
        <Hits key={JSON.stringify([input, round])} input={input} put={replacing ? put : null} onOpen={onOpen}
          head={unsaved > 0 && <Notice action={canWrite ? { label: t('search.saveAll'), run: () => saveAll().then(() => setRound((r) => r + 1), notifyFault) } : undefined}>{t('search.unsaved', { count: unsaved })}</Notice>}
          blocked={unsaved > 0} onDone={(r) => tellReplaced(t, root, r, () => { onChanged(r.files.length); setRound((x) => x + 1); })} />
      ) : <p className="p-3 text-soft">{t('search.begin')}</p>}
    </section>
  );
}

const id = (f: string, i: number) => `${f}\0${i}`;
function Hits({ input, put, head, blocked, onOpen, onDone }: { input: Pattern & { path: string }; put: string | null; head: ReactNode; blocked: boolean; onOpen: (path: string, line: number, col: number) => void; onDone: (r: Replaced) => void }) {
  const t = useT('edt');
  const found = useRef(new Map<string, HitFile>());
  const [files, setFiles] = useState<HitFile[]>([]);
  const [done, setDone] = useState<Done | null>(null);
  const [closed, setClosed] = useState<ReadonlySet<string>>(new Set());
  const [skip, setSkip] = useState<ReadonlySet<string>>(new Set());
  const [busy, setBusy] = useState(false);
  const draw = useRef<ReturnType<typeof setTimeout>>(undefined);
  const s = useStream<{ files?: HitFile[]; done?: Done }>('editor.search', input, (n) => {
    for (const f of n.files ?? []) found.current.set(f.path, f);
    if (n.done) setDone(n.done);
    // The first hits are shown at once, the others in steps.
    clearTimeout(draw.current);
    if (n.done || found.current.size < 50) setFiles([...found.current.values()]);
    else draw.current = setTimeout(() => setFiles([...found.current.values()]), 100);
  }, { enabled: !done });
  useEffect(() => () => clearTimeout(draw.current), []);
  const replacing = put !== null;
  const nodes = useMemo(() => files.map((f): TreeNode => {
    const off = f.hits.filter((_, i) => skip.has(id(f.path, i))).length;
    return {
      id: f.path, label: shown(f.path), mark: <span className="text-small text-soft">{f.protected ? t('search.protected') : f.hits.length}{f.more && '+'}</span>,
      ...(replacing && !f.protected ? { checked: off === 0 ? true : off === f.hits.length ? false : 'mixed' as const } : {}),
      children: f.hits.map((h, i): TreeNode => {
        const old = h.text.slice(h.at, h.at + h.len);
        const fresh = replacing ? expand(put, !!input.regex, h.groups ?? [old]) : '';
        // A long line is shown from a little in front of the hit.
        const before = h.text.slice(0, h.at).trimStart();
        const cut = before.length > 40 ? `…${before.slice(-40)}` : before;
        return {
          id: id(f.path, i), label: `${h.line}: ${shown(h.text.trim())}`,
          ...(replacing && !f.protected ? { checked: !skip.has(id(f.path, i)) } : {}),
          content: <span className="font-mono text-small"><span className="text-soft">{h.line} </span>{shown(cut)}{replacing ? <><del className="bg-danger/15">{shown(old)}</del><ins className="bg-success/15 no-underline">{shown(fresh)}</ins></> : <mark className="bg-tint text-ink">{shown(old)}</mark>}{shown(h.text.slice(h.at + h.len))}</span>,
        };
      }),
    };
  }), [files, skip, replacing, put, input.regex, t]);
  const expanded = useMemo(() => new Set(files.filter((f) => !closed.has(f.path)).map((f) => f.path)), [files, closed]);
  const flip = (x: string) => setSkip((o) => {
    const n = new Set(o);
    const f = found.current.get(x);
    const ids = f ? f.hits.map((_, i) => id(x, i)) : [x];
    const out = ids.some((i) => !n.has(i));
    ids.forEach((i) => (out ? n.add(i) : n.delete(i)));
    return n;
  });
  const open = (x: string) => {
    const [f, i] = x.split('\0');
    const h = found.current.get(f!)?.hits[Number(i)];
    if (i === undefined) setClosed((o) => { const n = new Set(o); if (!n.delete(x)) n.add(x); return n; });
    else if (h) onOpen(f!, h.line, h.col + 1);
  };
  const chosen = files.filter((f) => !f.protected).map((f) => ({ path: f.path, version: f.version, hits: f.hits.length, skip: f.hits.flatMap((_, i) => (skip.has(id(f.path, i)) ? [i] : [])) })).filter((f) => f.skip.length < f.hits);
  const count = chosen.reduce((n, f) => n + f.hits - f.skip.length, 0);
  const more = files.some((f) => f.more) || !!done?.partial;
  const replace = async () => {
    setBusy(true);
    try {
      const { text, regex, case: big, word, path } = input;
      onDone(await wish<Replaced>('editor.replace', { path, text, regex, case: big, word, with: put, files: chosen }));
    } catch (e) {
      if (!isCancelled(e)) notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  const menu = (x: string): MenuItem[] => [
    { label: t('search.open'), run: () => open(x) },
    ...(replacing ? [{ label: skip.has(x) ? t('search.include') : t('search.leave'), icon: skip.has(x) ? Undo2 : EyeOff, run: () => flip(x) }] : []),
  ];
  if (s.fault && !files.length) {
    const f = toFault(s.fault);
    return <div className="p-2"><FaultNotice fault={f} retry={f.code === 'EDT-04-E2' ? undefined : s.retry} /></div>;
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex max-h-[50%] shrink-0 flex-col gap-2 overflow-y-auto p-2">
        {head}
        <p role="status" className="text-small text-soft">
          {!done ? t('search.running', { count: files.length }) : done.hits ? t('search.found', { hits: done.hits, files: done.files }) : t('search.none')}
          {done && done.left > 0 && ` ${t('quick.left', { count: done.left })}`}
          {done && done.large > 0 && ` ${t('search.large', { count: done.large })}`}
        </p>
        {more && <Notice tone="warning">{t('search.partial')}</Notice>}
        {done && done.slow.length > 0 && <Notice tone="warning">{t('search.slow', { names: format.list(done.slow.slice(0, 3).map(shown)) })}</Notice>}
        {replacing && done && files.length > 0 && (
          <Button variant="primary" icon={Replace} busy={busy} disabledReason={blocked ? t('search.saveFirst') : count === 0 ? t('search.nothing') : undefined} onClick={() => void replace()}>{t('search.replaceAll', { count, files: chosen.length })}</Button>
        )}
      </div>
      <div className="min-h-0 flex-1">{nodes.length > 0 && <ClickTree label={t('search.results')} nodes={nodes} expanded={expanded} onExpand={(x, on) => setClosed((o) => { const n = new Set(o); if (on) n.delete(x); else n.add(x); return n; })} onOpen={open} onCheck={replacing ? flip : undefined} menu={menu} />}</div>
    </div>
  );
}
