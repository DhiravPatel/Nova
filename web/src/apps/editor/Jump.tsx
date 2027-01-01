import { useEffect, useMemo, useState } from 'react';
import { useT } from '@/i18n';
import { format, isCancelled, notifyFault, toFault, useWish, wish, type NovaFault } from '@/sdk';
import { Badge, Button, Combobox, Dialog, Disclosure, Empty, Field, Form, List, Notice, View } from '@/ui';
import type { Replaced } from './SearchPanel.tsx';
import { tellReplaced } from './SearchPanel.tsx';
import type { Edit, Range } from './engine.ts';
import { baseName, join, shown } from './types.ts';

export interface Symbol { name: string; kind: string; path: string; line: number; col: number; text?: string; dep?: boolean }
interface Symbols { symbols: Symbol[]; building?: boolean; partial?: boolean }
/** A place to go to. Lines and columns from 1; a path in front of which no stroke stands is below the project. */
export interface Target { path: string; line: number; col: number; text?: string; dep?: boolean; name?: string }

/** How well a name fits what was typed, lower is better; null if it does not. The letters may have gaps, as in "sts" for "src/tools/style". */
export function fit(name: string, typed: string): number | null {
  if (!typed) return 0;
  const low = name.toLowerCase();
  const want = typed.toLowerCase();
  const base = low.slice(low.lastIndexOf('/') + 1);
  if (base === want || base.replace(/\.[^.]*$/, '') === want) return 0;
  if (base.startsWith(want)) return 1;
  if (base.includes(want)) return 2;
  if (low.includes(want)) return 3;
  let at = -1;
  let gaps = 0;
  for (const c of want.replace(/\s/g, '')) {
    const next = low.indexOf(c, at + 1);
    if (next < 0) return null;
    // The first letter of a word costs nothing.
    if (next !== at + 1 && !/[/_.\- ]/.test(low[next - 1] ?? '/') && !(name[next] !== low[next])) gaps++;
    at = next;
  }
  return 4 + gaps;
}
export const rank = <X,>(list: X[], name: (x: X) => string, typed: string, late: (x: X) => number = () => 0): X[] =>
  list.flatMap((x) => { const words = typed.split(/\s+/).filter(Boolean); let n = 0; for (const w of words) { const f = fit(name(x), w); if (f === null) return []; n += f; } return [{ x, n, late: late(x), long: name(x).length }]; })
    .sort((a, b) => a.n - b.n || a.late - b.late || a.long - b.long).slice(0, 100).map((r) => r.x);

const PICKED = '\0';
/**
 * Jumps to a file, to a name in the project (#), a name in this file (@) or a
 * line (:). One list for all, and a sign switches between the kinds.
 */
export function Jump({ root, file, text, recent, start, onOpen, onClose }: { root: string | null; file: string | null; text: () => string; recent: string[]; start: string; onOpen: (t: Target | { line: number }) => void; onClose: () => void }) {
  const t = useT('edt');
  const [typed, setTyped] = useState(root ? start : start || '@');
  const kind = typed[0] === '#' && root ? 'symbol' : typed[0] === '@' ? 'here' : typed[0] === ':' ? 'line' : 'file';
  const word = kind === 'file' ? typed : typed.slice(1);
  const [late, setLate] = useState(word);
  useEffect(() => {
    const x = setTimeout(() => setLate(word), 120);
    return () => clearTimeout(x);
  }, [word]);
  const files = useWish<{ files: string[]; partial?: boolean; left: number }>('editor.files', { path: root }, { keep: true, enabled: !!root });
  const symbols = useWish<Symbols>('editor.symbols', { path: root, query: late.trim() }, { keep: true, enabled: kind === 'symbol' });
  // The index is made when it is asked for the first time.
  const { retry } = symbols;
  useEffect(() => {
    if (!symbols.data?.building) return;
    const x = setTimeout(retry, 700);
    return () => clearTimeout(x);
  }, [symbols.data, retry]);
  const [here, setHere] = useState<Symbols | null>(null);
  const [fault, setFault] = useState<NovaFault | null>(null);
  useEffect(() => {
    if (kind !== 'here' || here || !file) return;
    wish<Symbols>('editor.outline', { path: file, text: text() }).then(setHere, (e: unknown) => setFault(toFault(e)));
  }, [kind, here, file, text]);
  const [, name = '', line] = /^(.*?)(?::(\d+))?$/.exec(word)!;
  const list = useMemo((): { key: string; label: string; go: Target | { line: number } }[] => {
    if (kind === 'line') return [];
    if (kind === 'file') {
      const age = new Map(recent.map((r, i) => [r, i]));
      return rank(files.data?.files ?? [], (f) => f, name, (f) => age.get(f) ?? 999).map((f) => ({ key: f, label: shown(f), go: { path: f, line: Number(line) || 0, col: 1 } }));
    }
    const l = (kind === 'here' ? here : symbols.data)?.symbols ?? [];
    return rank(l, (s) => s.name, kind === 'here' ? word.trim() : '', (s) => s.line / 1e6).map((s) => ({ key: `${s.path}:${s.line}:${s.col}:${s.name}`, label: `${shown(s.name)} · ${t(`kind.${s.kind}`)} · ${kind === 'here' ? '' : shown(s.path)}:${s.line}`, go: kind === 'here' ? { line: s.line } : { path: s.path, line: s.line, col: s.col + 1, name: s.name } }));
  }, [kind, files.data, symbols.data, here, name, line, word, recent, t]);
  const go = (key?: string) => {
    if (kind === 'line') return Number(word) > 0 && onOpen({ line: Number(word) });
    const x = key === undefined ? list[0] : list.find((l) => l.key === key);
    if (x) onOpen(x.go);
  };
  const loading = kind === 'file' ? !!root && !files.data : kind === 'symbol' ? !symbols.data || symbols.data.building : kind === 'here' && !here && !fault;
  const hint = [
    kind === 'file' && files.data?.left ? t('quick.left', { count: files.data.left }) : '', (kind === 'file' ? files.data?.partial : symbols.data?.partial) ? t('quick.partial') : '',
    kind === 'symbol' && symbols.data?.building ? t('jump.building') : loading ? t('quick.reading') : '',
  ].filter(Boolean).join(' ') || t(root ? 'jump.signs' : 'jump.signsFile');
  return (
    <Dialog open onClose={onClose} title={t('jump.title')}>
      <Form submit={t('jump.verb')} onCancel={onClose} fault={fault ?? (symbols.fault && kind === 'symbol' ? symbols.fault : null)} onSubmit={() => go()}>
        <Field label={t(`jump.${kind}`)} required hint={hint} check={() => (kind === 'line' ? (/^\s*\d+\s*$/.test(word) ? null : t('jump.noLine')) : word && !loading && !list.length ? t('quick.none') : null)}>
          <Combobox mono autoFocus value={typed} onChange={(v) => (v.endsWith(PICKED) ? go(v.slice(0, -1)) : setTyped(v))} options={list.map((l) => ({ value: l.key + PICKED, label: l.label }))} />
        </Field>
      </Form>
    </Dialog>
  );
}

/** Several places for one name, each with its line, before anything is opened. */
export function Places({ title, sure, places, onOpen, onClose }: { title: string; sure: boolean; places: Target[]; onOpen: (t: Target) => void; onClose: () => void }) {
  const t = useT('edt');
  return (
    <Dialog open onClose={onClose} size="large" title={title} description={t('places.count', { count: places.length })}>
      <div className="flex flex-col gap-3">
        {!sure && <Notice title={t('places.unsure')}>{t('places.unsureBody')}</Notice>}
        {places.length ? (
          <List label={title} items={places.slice(0, 500)} itemKey={(p) => `${p.path}:${p.line}:${p.col}`} onOpen={onOpen} render={(p) => (
            <span className="flex flex-col">
              <span className="text-small text-soft">{shown(p.path)}:{p.line} {p.dep && <Badge>{t('places.dep')}</Badge>}</span>
              <span className="truncate font-mono text-small">{shown((p.text ?? '').trim())}</span>
            </span>
          )} />
        ) : <Empty title={t('places.none')} body={t('places.noneBody')} />}
      </div>
    </Dialog>
  );
}

export interface EditFile { path: string; version: string; edits: Edit[] }
/** EDT-06: a new name in many files. Nothing is written before the person has seen where. */
export function Rename({ root, old, ask, lineOf, onApplied, onClose }: { root: string; old: string; ask: (name: string) => Promise<EditFile[]>; lineOf: (path: string) => string[] | null; onApplied: (open: EditFile[]) => Promise<void>; onClose: () => void }) {
  const t = useT('edt');
  const [name, setName] = useState(old);
  const [files, setFiles] = useState<EditFile[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [fault, setFault] = useState<NovaFault | null>(null);
  const act = async (fn: () => Promise<void>) => {
    setBusy(true);
    setFault(null);
    try {
      await fn();
    } catch (e) {
      if (!isCancelled(e)) setFault(toFault(e));
    } finally {
      setBusy(false);
    }
  };
  const apply = () => act(async () => {
    const closed = files!.filter((f) => f.version);
    if (closed.length) {
      const r = await wish<Replaced>('editor.apply', { path: root, title: t('rename.point', { old, name }), files: closed });
      tellReplaced(t, root, r, () => {});
    }
    await onApplied(files!.filter((f) => !f.version));
    onClose();
  });
  const count = files?.reduce((n, f) => n + f.edits.length, 0) ?? 0;
  return (
    <Dialog open onClose={onClose} title={t('rename.title', { name: old })}>
      <Form submit={files ? t('rename.apply', { count, files: files.length }) : t('rename.look')} busy={busy} fault={fault} onCancel={onClose} onSubmit={() => (files ? apply() : act(async () => setFiles(await ask(name.trim()))))}>
        <Field label={t('rename.name')} required check={() => (name.trim() === old ? t('rename.same') : null)}><Combobox mono autoFocus value={name} onChange={(v) => { setName(v); setFiles(null); }} options={[]} /></Field>
        {files && (files.length ? <FileEdits files={files} lineOf={lineOf} /> : <Notice>{t('rename.none')}</Notice>)}
      </Form>
    </Dialog>
  );
}
/** Which places of which files would change. */
export function FileEdits({ files, lineOf }: { files: EditFile[]; lineOf: (path: string) => string[] | null }) {
  const t = useT('edt');
  return (
    <div className="max-h-72 overflow-auto">
      {files.slice(0, 200).map((f) => {
        const lines = lineOf(f.path);
        return (
          <Disclosure key={f.path} title={`${shown(f.path)} (${f.edits.length})`} open={files.length < 4}>
            <ul className="text-small">{f.edits.slice(0, 50).map((e, i) => <li key={i} className="truncate font-mono"><span className="text-soft">{e.line + 1} </span>{lines && e.line === e.endLine ? <>{lines[e.line]?.slice(0, e.col).trimStart()}<del className="bg-danger/15">{lines[e.line]?.slice(e.col, e.endCol)}</del></> : null}<ins className="bg-success/15 no-underline">{e.text.slice(0, 200)}</ins></li>)}</ul>
          </Disclosure>
        );
      })}
      {files.length > 200 && <p className="text-soft">{t('rename.more', { count: files.length - 200 })}</p>}
    </div>
  );
}

interface Point { id: string; at: string; find: string; with?: string; files: unknown[]; back?: string }
const pointName = (p: Point) => (p.with === undefined ? p.find : `${p.find} → ${p.with}`);
/** Replacements that can still be undone. */
export function Points({ root, onChanged, onClose }: { root: string; onChanged: () => void; onClose: () => void }) {
  const t = useT('edt');
  const list = useWish<{ points: Point[] }>('editor.replacements', { path: root });
  const [busy, setBusy] = useState('');
  const back = async (p: Point) => {
    setBusy(p.id);
    try {
      const r = await wish<Replaced>('editor.replace.undo', { path: root, id: p.id });
      tellReplaced(t, root, { ...r, point: undefined }, onChanged);
      onClose();
    } catch (e) {
      if (!isCancelled(e)) notifyFault(e);
    } finally {
      setBusy('');
    }
  };
  return (
    <Dialog open onClose={onClose} title={t('points.title')} description={t('points.about')}>
      <View state={list} isEmpty={(l) => !l.points.length} empty={{ title: t('points.none'), body: t('points.noneBody') }}>
        {(l) => <List label={t('points.title')} items={l.points} itemKey={(p) => p.id} render={(p) => (
          <div className="flex flex-wrap items-center gap-2"><span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{shown(pointName(p))}<span className="block text-small text-soft">{format.dateTime(p.at)} · {t('points.files', { count: p.files.length })}</span></span>{p.back ? <span className="text-soft">{t('points.undone')}</span> : <Button small busy={busy === p.id} onClick={() => void back(p)}>{t('points.back')}</Button>}</div>
        )} />}
      </View>
    </Dialog>
  );
}
export const absolute = (root: string, p: string): string => (p.startsWith('/') ? p : join(root, p));
export const below = (root: string, p: string): string | null => (root === '/' ? p.slice(1) : p.startsWith(`${root}/`) ? p.slice(root.length + 1) : null);
export const fromRange = (path: string, r: Range, text?: string, dep?: boolean): Target => ({ path, line: r.start.line + 1, col: r.start.character + 1, text, dep, name: baseName(path) });
