import { useCallback, useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { ask, isCancelled, notify, notifyFault, toFault, wish } from '@/sdk';
import { Dialog, LineButton, Notice } from '@/ui';
import type { Docs } from './docs.ts';
import type { Engine, Pos, Spot, Wanted } from './engine.ts';
import type { Help } from './help.ts';
import { absolute, below, fromRange, Places, Rename, type EditFile, type Symbol, type Target } from './Jump.tsx';
import { tellReplaced, type Replaced } from './SearchPanel.tsx';
import { baseName } from './types.ts';

interface At { path: string; line: number; col: number }
type Showing = { kind: 'places'; title: string; sure: boolean; places: Target[] } | { kind: 'rename'; spot: Spot } | { kind: 'actions'; spot: Spot; list: { n: number; title: string; preferred?: boolean }[] };
const MOST = 50;

/** Jumps with a way back, and changes that reach into other files (EDT-05, EDT-06). */
export function useMoves({ engine, docs, help, root, canWrite, open, search, outline, save, close }: {
  engine: Engine | null; docs: Docs | null; help: Help | null; root: string | null; canWrite: boolean;
  open: (path: string, at: { line?: number; col?: number }, o?: { dep?: boolean }) => Promise<void>;
  search: (text: string) => void; outline: () => void; save: () => void; close: () => void;
}) {
  const t = useT('edt');
  const [showing, setShowing] = useState<Showing | null>(null);
  const back = useRef<At[]>([]);
  const forward = useRef<At[]>([]);
  const here = useCallback((): At | null => {
    const s = engine?.spot();
    return s ? { path: s.key, line: s.at.line + 1, col: s.at.character + 1 } : null;
  }, [engine]);
  const go = useCallback((to: Target) => {
    const from = here();
    if (from) back.current = [...back.current, from].slice(-MOST);
    forward.current = [];
    setShowing(null);
    void open(root ? absolute(root, to.path) : to.path, { line: to.line || undefined, col: to.col || undefined }, to.dep ? { dep: true } : undefined);
  }, [here, open, root]);
  const step = useCallback((one: { current: At[] }, other: { current: At[] }) => {
    const to = one.current.at(-1);
    if (!to) return void notify({ text: t('go.noWay') });
    const from = here();
    one.current = one.current.slice(0, -1);
    if (from) other.current = [...other.current, from].slice(-MOST);
    void open(to.path, { line: to.line, col: to.col });
  }, [here, open, t]);

  /** What the helper says; null if it cannot answer. */
  const ask_ = useCallback(async (what: 'define' | 'uses', s: Spot): Promise<Target[] | null> => {
    if (!help?.fits(s.key)) return null;
    try {
      const l = await help.places(s.key, what, s.at);
      return l?.map((p) => fromRange(p.path, p.range, p.text, p.dep)) ?? null;
    } catch {
      return null;
    }
  }, [help]);
  const define = useCallback(async (s: Spot) => {
    const exact = await ask_('define', s);
    if (exact?.length === 1) return go(exact[0]!);
    if (exact?.length) return setShowing({ kind: 'places', title: t('places.define', { name: s.word }), sure: true, places: exact });
    if (!s.word) return;
    if (!root) return void notify({ text: t('go.noProject') });
    const from = below(root, s.key) ?? undefined;
    // The index is made when it is asked for the first time.
    for (let i = 0; i < 20; i++) {
      const r = await wish<{ symbols: Symbol[]; building?: boolean }>('editor.define', { path: root, name: s.word, ...(from ? { from } : {}) });
      if (r.symbols.length || !r.building) {
        const l = r.symbols.map((x): Target => ({ path: x.path, line: x.line, col: x.col + 1, text: x.text, dep: x.dep, name: x.name }));
        if (l.length !== 1) return setShowing({ kind: 'places', title: t('places.define', { name: s.word }), sure: false, places: l });
        notify({ key: 'edt-unsure', text: t('places.unsure') });
        return go(l[0]!);
      }
      await new Promise((f) => setTimeout(f, 700));
    }
    notify({ text: t('jump.building') });
  }, [ask_, go, root, t]);
  const uses = useCallback(async (s: Spot) => {
    const exact = await ask_('uses', s);
    if (exact) return setShowing({ kind: 'places', title: t('places.uses', { name: s.word }), sure: true, places: exact });
    if (!s.word || !root) return void notify({ text: t('go.noProject') });
    notify({ key: 'edt-unsure', text: t('places.unsure') });
    search(s.word);
  }, [ask_, root, search, t]);

  /** Puts changes into the texts that are open, and lets the server write the others. */
  const apply = useCallback(async (title: string, files: EditFile[]) => {
    const closed = files.filter((f) => f.version);
    if (closed.length && root) tellReplaced(t, root, await wish<Replaced>('editor.apply', { path: root, title, files: closed }), () => {});
    for (const f of files) if (!f.version && root) engine?.edit(absolute(root, f.path), f.edits);
  }, [engine, root, t]);

  const wanted = useCallback(async (what: Wanted) => {
    if (what === 'save') return save();
    if (what === 'close') return close();
    if (what === 'outline') return outline();
    const s = engine?.spot();
    if (!s) return;
    try {
      if (what === 'define') return await define(s);
      if (what === 'uses') return await uses(s);
      if (!canWrite || docs?.doc(s.key)?.dep) return void notify({ text: t('go.readOnly') });
      if (!help?.fits(s.key)) return void notify({ text: t(what === 'rename' ? 'rename.needs' : 'actions.needs') });
      if (what === 'rename') return s.word ? setShowing({ kind: 'rename', spot: s }) : void notify({ text: t('rename.nothing') });
      const list = await help.actions(s.key, s.at, s.end);
      if (list.length) setShowing({ kind: 'actions', spot: s, list });
      else notify({ text: t('actions.none') });
    } catch (e) {
      if (isCancelled(e)) return;
      const f = toFault(e);
      if (f.code === 'EDT-HELPER-SLOW' || !f.message) notify({ tone: 'warning', text: t('go.slow') });
      else notifyFault(f);
    }
  }, [engine, docs, help, canWrite, define, uses, save, close, outline, t]);
  useEffect(() => {
    if (!engine) return;
    engine.onWanted = (w) => void wanted(w);
    return () => { engine.onWanted = () => {}; };
  }, [engine, wanted]);

  const act = async (spot: Spot, x: { n: number; title: string }) => {
    setShowing(null);
    try {
      const files = await help!.act(spot.key, x.n);
      if (!files.length) return void notify({ text: t('actions.nothing') });
      // What reaches into files that nobody sees is said first.
      const other = files.filter((f) => f.version).length;
      if (other && (await ask({ title: x.title, body: t('actions.others', { count: other }), verb: t('actions.verb'), keep: t('actions.keep') })) !== 'yes') return;
      await apply(x.title, files);
    } catch (e) {
      if (!isCancelled(e)) notifyFault(e);
    }
  };
  const shut = () => { setShowing(null); engine?.focus(); };
  const dialog = !showing ? null
    : showing.kind === 'places' ? <Places title={showing.title} sure={showing.sure} places={showing.places} onOpen={go} onClose={shut} />
      : showing.kind === 'rename' ? (
        <Rename root={root!} old={showing.spot.word} ask={(name) => help!.rename(showing.spot.key, showing.spot.at satisfies Pos, name)} onClose={shut}
          lineOf={(p) => { const k = absolute(root!, p); return engine?.has(k) ? engine.text(k).split('\n') : null; }} onApplied={(files) => apply('', files)} />
      ) : (
        <Dialog open onClose={shut} title={t('actions.title')} description={t('actions.about', { name: baseName(showing.spot.key) })}>
          <ul aria-label={t('actions.title')}>{showing.list.map((x) => <li key={x.n}><LineButton onClick={() => void act(showing.spot, x)}><span className={x.preferred ? 'font-semibold' : ''}>{x.title}</span></LineButton></li>)}</ul>
          {showing.list.length > 20 && <Notice>{t('actions.many')}</Notice>}
        </Dialog>
      );
  return { go, wanted, dialog, goBack: () => step(back, forward), goForward: () => step(forward, back) };
}
