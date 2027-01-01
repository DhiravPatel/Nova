import { ChevronDown, Ellipsis, FilePlus2, FolderOpen, FolderTree, History, PanelBottom, PanelRight, Play, RotateCcw, Save, SaveAll, Search, Settings2, ShieldCheck, SquareTerminal, X } from 'lucide-react';
import { Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type DragEvent, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { ask, format, holdsFiles, isCancelled, notify, notifyFault, openApp, toFault, useCan, useConnection, useFileDrop, useLook, useMe, useShortcut, useStream, useUnsaved, useWindow, useWish, wish } from '@/sdk';
import { readerMode, type ScreenHandle } from '@/shared/terminal';
import { Badge, Button, Empty, FaultNotice, IconButton, KeyRow, Menu, Notice, Page, Select, Skeleton, Split, Tabs, Time, Toolbar, type MenuItem } from '@/ui';
import { CompareView } from './CompareView.tsx';
import { DraftList, EditorSettings, NewFile, OpenDialog, QuickOpen, SaveAs, type FileStart } from './dialogs.tsx';
import { Docs, findDrafts, type Doc, type FoundDraft } from './docs.ts';
import { isTouch, loadEngine, type Cursor, type Engine } from './engine.ts';
import { languages } from './lang.ts';
import type { RaisedAnswer } from './raised.ts';
import { RaisedBars, RaisedSave, RaisedVersions } from './RaisedView.tsx';
import { LargeView } from './LargeView.tsx';
import { TerminalPanel } from './TerminalPanel.tsx';
import { FileTree } from './FileTree.tsx';
import { baseName, folderOf, shown, type EditorPrefs } from './types.ts';

type Asking = 'open' | 'new' | 'as' | 'quick' | 'drafts' | 'settings' | null;
type Place = 'below' | 'right';
const encodings = ['utf-8', 'utf-16le', 'utf-16be', 'windows-1252', 'iso-8859-1', 'iso-8859-15'];
const TIDY = 'nova.editor.tidy-shown';
const WRAP = 'nova.editor.wrap';
const read = (k: string) => { try { return localStorage.getItem(k); } catch { return null; } };
const write = (k: string, v: string) => { try { localStorage.setItem(k, v); } catch { /* It then holds for this visit only. */ } };
const none: Doc[] = [];
const nothing = () => () => {};

export default function App() {
  const t = useT('edt');
  const [touch] = useState(isTouch);
  const [engine, setEngine] = useState<Engine | null>(null);
  const [failed, setFailed] = useState(false);
  const [round, setRound] = useState(0);
  useEffect(() => {
    let e: Engine | undefined;
    let over = false;
    setFailed(false);
    loadEngine(touch).then((x) => {
      e = x;
      if (over) x.dispose();
      else setEngine(x);
    }, () => setFailed(true));
    return () => {
      over = true;
      setEngine(null);
      e?.dispose();
    };
  }, [touch, round]);
  if (failed) return <Empty title={t('engine.failed')} body={t('engine.failedNext')} action={{ label: t('engine.again'), run: () => setRound((r) => r + 1) }} />;
  return <Editor engine={engine} touch={touch} />;
}

function Editor({ engine, touch }: { engine: Engine | null; touch: boolean }) {
  const t = useT('edt');
  const win = useWindow();
  const { params, setParams, setTitle, phone } = win;
  const me = useMe();
  const canWrite = useCan('files.write');
  const canRaise = useCan('files.elevated');
  const conn = useConnection();
  const look = useLook();
  const root = typeof params.root === 'string' ? params.root : null;
  const on = typeof params.on === 'string' ? params.on : null;
  const side = params.side !== false;
  const place: Place = params.place === 'right' ? 'right' : 'below';
  const prefs = useWish<EditorPrefs>('editor.prefs', {}, { keep: true });
  const [docs, setDocs] = useState<Docs | null>(null);
  const list = useSyncExternalStore(docs?.on ?? nothing, docs?.get ?? (() => none));
  const doc = list.find((d) => d.path === on) ?? list[0];
  /** Whoever may change this text: protected files have a right of their own. */
  const mayEdit = doc?.raised ? canRaise : canWrite;
  const [asking, setAsking] = useState<Asking>(null);
  const [saveRaised, setSaveRaised] = useState<{ path: string; answer: (a: RaisedAnswer | null) => void } | null>(null);
  const [versionsOf, setVersionsOf] = useState<string | null>(null);
  const [start, setStart] = useState<FileStart | null>(null);
  const [cursor, setCursor] = useState<Cursor>({ line: 1, col: 1, selected: 0 });
  const [found, setFound] = useState<FoundDraft[]>([]);
  const [reader, setReader] = useState(readerMode.get);
  const [wrap, setWrap] = useState(() => (read(WRAP) ?? (touch ? '1' : '')) === '1');
  const term = useRef<ScreenHandle>(null);
  const say = useRef(t);
  say.current = t;

  // ---- documents ----
  useEffect(() => {
    if (!engine) return;
    const d = new Docs(engine, me.person.id, (k, v) => say.current(k, v));
    engine.onCursor = setCursor;
    setDocs(d);
    const leave = () => d.flush();
    addEventListener('pagehide', leave);
    return () => {
      removeEventListener('pagehide', leave);
      d.flush();
      d.dispose();
      setDocs(null);
    };
  }, [engine, me.person.id]);
  useEffect(() => {
    if (!docs) return;
    docs.canWrite = canWrite;
    docs.canRaise = canRaise;
    docs.askRaised = (path) => new Promise((answer) => setSaveRaised({ path, answer: (a) => { setSaveRaised(null); answer(a); } }));
    if (prefs.data) docs.prefs = prefs.data;
    docs.askTidy = async (path, lines) => {
      if (read(TIDY)) return true;
      const a = await ask({ title: say.current('tidy.title', { name: baseName(path) }), body: say.current('tidy.body', { count: lines }), verb: say.current('tidy.yes'), keep: say.current('tidy.no') });
      write(TIDY, '1');
      if (a === 'yes') return true;
      void wish('editor.setPrefs', { tidy: 'off' }).then(() => prefs.retry(), notifyFault);
      return false;
    };
  }, [docs, canWrite, canRaise, prefs]);

  const remember = useCallback((patch: Record<string, unknown>) => setParams(patch, { replace: true }), [setParams]);
  const open = useCallback(async (path: string, at: { line?: number; col?: number } = {}, o?: { encoding?: string; raw?: boolean; draft?: FoundDraft }) => {
    if (!docs) return;
    const ready = docs.open(path, at, o);
    remember({ on: path, files: docs.get().map((d) => d.path) });
    await ready;
  }, [docs, remember]);

  /** FIL-13: the server reads this one file with raised rights after an identity check. */
  const raise = useCallback(async (path: string, at: { line?: number; col?: number } = {}, beside?: Doc['raised']) => {
    if (!docs) return;
    const ready = docs.openRaised(path, at, beside);
    remember({ on: path });
    remember({ on: await ready });
  }, [docs, remember]);

  // The files of the last visit, once, and then whatever the window is asked to open.
  const restored = useRef<Docs | null>(null);
  useEffect(() => {
    if (!docs) return;
    if (restored.current !== docs) {
      restored.current = docs;
      const files = Array.isArray(params.files) ? params.files.filter((f): f is string => typeof f === 'string').slice(0, 50) : [];
      for (const f of files) void docs.open(f);
      void findDrafts(me.person.id).then(setFound);
    }
    const p = params as { path?: unknown; line?: unknown; col?: unknown; ask?: unknown; raised?: unknown };
    if (typeof p.path === 'string') {
      void (p.raised === true ? raise : open)(p.path, { line: Number(p.line) || undefined, col: Number(p.col) || undefined });
      remember({ path: undefined, raised: undefined, line: undefined, col: undefined });
    }
    if (typeof p.ask === 'string') {
      setAsking(p.ask as Asking);
      remember({ ask: undefined });
    }
  }, [docs, params, open, raise, remember, me.person.id]);
  // A protected file is not opened again by itself: that needs the person each time.
  const paths = list.filter((d) => !d.raised).map((d) => d.path).join('\n');
  useEffect(() => {
    if (docs && restored.current === docs) remember({ files: paths ? paths.split('\n') : undefined, on: doc?.path });
  }, [docs, paths, doc?.path, remember]);

  // ---- the active document ----
  const ready = doc?.state === 'ready' && !doc.conflict;
  useEffect(() => {
    if (!engine || !docs) return;
    engine.show(ready ? doc.path : null);
    if (ready && win.active && !document.querySelector('[role=dialog][data-state=open]') && !(touch && !doc.line)) engine.focus();
    if (ready && doc.line) {
      engine.goTo(doc.line, doc.col);
      void docs.open(doc.path, { line: undefined, col: undefined });
    }
  }, [engine, docs, ready, doc?.path, doc?.line, doc?.col, win.active, touch]);
  useEffect(() => setTitle(doc ? baseName(doc.path) : root ? baseName(root) : ''), [doc?.path, root, setTitle]); // eslint-disable-line react-hooks/exhaustive-deps -- only the name counts
  useEffect(() => {
    engine?.look({ fontSize: Math.round((14 * look.textSize) / 100), reader, wrap });
    engine?.recolour();
  }, [engine, look, reader, wrap]);
  useEffect(() => {
    const o = new MutationObserver(() => engine?.recolour());
    o.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    return () => o.disconnect();
  }, [engine]);

  const watched = useMemo(() => ({ files: list.filter((d) => d.state === 'ready' && d.base && !d.saving && !d.raised).map((d) => ({ path: d.path, version: d.base })) }), [list]);
  useStream<{ path: string; version?: string; gone?: boolean; writable?: boolean }>('editor.watch', watched, (n) => void docs?.news(n), { enabled: watched.files.length > 0 });

  // Unsaved text is sent as soon as the server is there again.
  const linked = conn.phase === 'live' || conn.phase === 'limited';
  useEffect(() => { if (linked) docs?.flush(); }, [linked, docs]);
  const saving = prefs.data?.automaticSaving;
  useEffect(() => {
    if (saving !== 'when-leaving' || (win.active && win.visible)) return;
    docs?.get().forEach((d) => docs.auto(d.path));
  }, [saving, win.active, win.visible, docs]);

  // ---- actions ----
  const save = useCallback(async (path: string): Promise<boolean> => {
    if (!docs) return false;
    try {
      await docs.save(path);
      return true;
    } catch (e) {
      const f = toFault(e);
      // The comparison or the bar above the text says what happened.
      if (f.code !== 'EDT-02-E1' && f.code !== 'EDT-EXISTS' && f.code !== 'FIL-13-E1' && f.code !== 'FIL-13-E2' && !isCancelled(f)) notifyFault(f);
      return false;
    }
  }, [docs]);
  const unsaved = list.filter((d) => d.dirty);
  const saveAll = async () => {
    for (const d of unsaved) if (!(await save(d.path))) throw toFault({ code: 'EDT-UNSAVED', message: t('save.stopped', { name: baseName(d.path) }) });
  };
  useUnsaved(unsaved.length ? { name: unsaved.length === 1 ? baseName(unsaved[0]!.path) : t('save.files', { count: unsaved.length }), save: unsaved.every((d) => (d.raised ? canRaise : canWrite)) ? saveAll : undefined } : null);
  const close = async (path: string) => {
    const d = docs?.doc(path);
    if (!d) return;
    if (d.dirty) {
      const a = await ask({ title: t('close.title', { name: baseName(path) }), body: t('close.body'), verb: t('close.save'), other: { verb: t('close.discard'), danger: true }, keep: t('close.stay') });
      if (a === 'no' || (a === 'yes' && !(await save(path)))) return;
      const at = list.findIndex((x) => x.path === path);
      if (a === 'other') await docs!.close(path, true);
      else await docs!.close(path);
      return remember({ on: docs!.get()[Math.max(0, at - 1)]?.path });
    }
    const at = list.findIndex((x) => x.path === path);
    await docs!.close(path);
    if (path === on) remember({ on: docs!.get()[Math.max(0, at - 1)]?.path });
  };
  const encode = async (e: string) => {
    if (!doc || !docs) return;
    if (doc.dirty || !doc.base) docs.setForm(doc.path, { encoding: e, bom: undefined });
    else await docs.open(doc.path, {}, { encoding: e });
  };
  const toggleTerminal = (to = !params.term) => remember({ term: to || undefined });
  const runSelection = () => {
    const s = engine?.selection();
    if (!s) return void notify({ text: t('term.nothing') });
    toggleTerminal(true);
    const wait = (n: number) => (term.current ? term.current.paste(s, { always: true, enter: true }) : n && setTimeout(() => wait(n - 1), 100));
    wait(50);
  };

  useShortcut('mod+s', t('menu.save'), () => doc && void save(doc.path), !!doc && mayEdit);
  useShortcut('mod+shift+s', t('menu.saveAs'), () => setAsking('as'), !!doc && ready && canWrite && !doc.raised);
  useShortcut('mod+p', t('menu.quick'), () => setAsking('quick'), !!root);
  useShortcut('mod+o', t('menu.open'), () => setAsking('open'));
  useShortcut('ctrl+`', t('menu.terminal'), () => toggleTerminal(), !!root);

  const items = (): MenuItem[] => [
    { label: t('menu.open'), icon: FolderOpen, keys: 'mod+o', run: () => setAsking('open') },
    ...(root ? [{ label: t('menu.quick'), icon: Search, keys: 'mod+p', run: () => setAsking('quick') }] : []),
    ...(canWrite ? [{ label: t('menu.new'), icon: FilePlus2, run: () => { setStart(null); setAsking('new'); } }] : []),
    ...(doc && ready ? [
      'divider' as const,
      ...(canWrite && !doc.raised ? [{ label: t('menu.saveAs'), icon: SaveAll, keys: 'mod+shift+s', run: () => setAsking('as') }] : []),
      ...(doc.dirty && doc.base ? [{ label: t('menu.revert'), icon: RotateCcw, run: () => docs?.revert(doc.path) }] : []),
      ...(doc.raised ? [{ label: t('raised.versions'), icon: History, run: () => setVersionsOf(doc.path) }] : []),
      { label: t('menu.find'), icon: Search, keys: 'mod+f', run: () => setTimeout(() => engine?.run('find')) },
      { label: t('menu.line'), run: () => setTimeout(() => engine?.run('line')) },
      { label: t('menu.wrap'), checked: wrap, run: () => { setWrap(!wrap); write(WRAP, wrap ? '' : '1'); } },
    ] : []),
    'divider',
    ...(doc && !root ? [{ label: t('menu.project'), icon: FolderTree, run: () => remember({ root: folderOf(doc.path), side: undefined }) }] : []),
    ...(root ? [
      { label: side ? t('menu.hideTree') : t('menu.showTree'), icon: FolderTree, run: () => remember({ side: side ? false : undefined }) },
      { label: params.term ? t('menu.hideTerminal') : t('menu.terminal'), icon: SquareTerminal, keys: 'ctrl+`', run: () => toggleTerminal() },
      ...(ready ? [{ label: t('menu.run'), icon: Play, run: runSelection }] : []),
      { label: t('menu.closeProject'), icon: X, run: () => remember({ root: undefined, term: undefined, shell: undefined }) },
    ] : []),
    { label: t('menu.drafts'), icon: History, run: () => setAsking('drafts') },
    { label: t('menu.settings'), icon: Settings2, run: () => setAsking('settings') },
  ];

  /** Files from the computer of the person become new texts; they are stored only when saved. */
  const drop = async (e: DragEvent) => {
    const files = [...e.dataTransfer.files];
    if (!files.length || !canWrite) return;
    e.preventDefault();
    const f = files[0]!;
    if (f.size > (prefs.data?.largest ?? 1 << 20)) return void notify({ tone: 'warning', text: t('drop.large', { name: f.name }) });
    const text = await f.text();
    if (text.includes('\0')) return void notify({ tone: 'warning', text: t('drop.binary', { name: f.name }) });
    setStart({ name: f.name, text: text.replace(/\r\n?/g, '\n') });
    setAsking('new');
  };

  /** Files of the server open here; a folder opens as a project (FIL-23). */
  const serverDrop = useFileDrop({
    app: 'editor', label: (f) => t('drop.open', { count: f?.length ?? 1 }), fits: (f) => f.length <= 20 && f.filter((x) => x.folder).length <= (f.length === 1 ? 1 : 0),
    onFiles: (f) => {
      if (f[0]!.folder) return remember({ root: f[0]!.path, side: undefined, shell: undefined });
      void (async () => { for (const x of f) await open(x.path); })();
    },
  });

  // ---- drawing ----
  const body = (
    <div className="flex h-full min-h-0 flex-col">
      {doc && <Bars doc={doc} canWrite={canWrite} docs={docs!} onSaveAs={() => setAsking('as')} onEncoding={encode} onRaise={canRaise ? () => void raise(doc.path) : undefined} onBeside={() => void raise(doc.raised!.beside!, {}, { service: doc.raised!.service, checker: doc.raised!.checker, special: doc.raised!.special, reasonNeeded: doc.raised!.reasonNeeded })} onVersions={() => setVersionsOf(doc.path)} />}
      <div className="relative min-h-0 flex-1">
        <Host engine={engine} hidden={!ready} />
        {doc?.state === 'loading' && <Waiting />}
        {doc?.state === 'fault' && <Failed doc={doc} onRaw={() => void docs!.open(doc.path, {}, { raw: true })} onRaise={canRaise && !doc.raised ? () => void raise(doc.path) : undefined} onAgain={() => void (doc.raised ? raise(doc.path) : docs!.open(doc.path))} />}
        {doc?.state === 'large' && doc.file && <LargeView key={doc.path} file={doc.file} canWrite={canWrite} />}
        {doc?.conflict && engine && <CompareView key={`${doc.path}${doc.conflict.file.version}`} engine={engine} doc={doc} canWrite={mayEdit} onDecide={(how, text) => void docs!.decide(doc.path, how, text)} onSaveAs={doc.raised ? undefined : (text) => void docs!.decide(doc.path, 'later', text).then(() => setAsking('as'))} />}
      </div>
      {touch && ready && <TouchKeys engine={engine!} readOnly={!!doc.file && !doc.file.writable} />}
      {doc && ready && <Status doc={doc} cursor={cursor} onEncoding={doc.raised ? undefined : encode} onEnds={(lineEnds) => docs!.setForm(doc.path, { lineEnds })} />}
    </div>
  );
  const texts = doc ? (
    <Tabs label={t('tabs')} value={doc.path} onChange={(p) => remember({ on: p })} onClose={(p) => void close(p)}
      tabs={list.map((d) => ({ id: d.path, label: baseName(d.path), closable: true, mark: d.raised || d.dirty ? <>{d.raised && <Badge tone="warning">{t('raised.tab')}</Badge>}{d.dirty && <Badge tone="warning">{t('tab.unsaved')}</Badge>}</> : undefined }))}>
      {body}
    </Tabs>
  ) : <Begin root={root} drafts={found.filter((d) => !d.discardedAt)} loading={!docs} onOpen={() => setAsking('open')} onDrafts={() => setAsking('drafts')} engine={<Host engine={engine} hidden />} />;
  const withTree = root && side ? (
    <Split label={t('tree.border')} size={Number(params.treeSize) || 240} onSize={(n) => remember({ treeSize: Math.round(n) })} detail={!!doc && !params.tree} narrowBelow={560}
      start={<FileTree root={root} selected={doc?.path ?? null} onOpen={(p) => { remember({ tree: undefined }); void open(p); }} onNew={canWrite ? (dir) => { setStart({ dir }); setAsking('new'); } : undefined} />}
      end={texts} />
  ) : texts;
  const panel = root && params.term ? (
    <TerminalPanel ref={term} root={root} shell={typeof params.shell === 'string' ? params.shell : null} place={place} active={win.active} visible={win.visible} phone={phone}
      onShell={(shell) => remember({ shell })} onPlace={(p) => remember({ place: p === 'right' ? 'right' : undefined })} onHide={() => toggleTerminal(false)}
      onPath={(path, line, col) => void open(path, { line, col })} />
  ) : null;

  return (
    <div className="h-full" onDragLeave={serverDrop.props.onDragLeave} onDragOver={(e) => { if (holdsFiles(e.dataTransfer)) serverDrop.props.onDragOver(e); else if (e.dataTransfer.types.includes('Files')) e.preventDefault(); }} onDrop={(e) => { if (holdsFiles(e.dataTransfer)) serverDrop.props.onDrop(e); else void drop(e); }}>
      {serverDrop.over && <p role="status" className="bg-tint px-(--pad) py-1 text-small">{serverDrop.over}</p>}
      <Page toolbar={
        <Toolbar label={t('app.title')}>
          {root && phone && <IconButton icon={FolderTree} label={t('menu.showTree')} pressed={!!params.tree || !doc} onClick={() => remember({ tree: params.tree ? undefined : true, side: undefined })} />}
          <span className="min-w-0 truncate font-mono text-small text-soft" title={shown(doc?.path ?? root ?? '')}>{shown(doc ? (root && doc.path.startsWith(`${root}/`) ? doc.path.slice(root.length + 1) : doc.path) : (root ?? ''))}</span>
          <Toolbar.Space />
          {root && !phone && <IconButton icon={place === 'right' ? PanelRight : PanelBottom} label={params.term ? t('menu.hideTerminal') : t('menu.terminal')} keys="ctrl+`" pressed={!!params.term} onClick={() => toggleTerminal()} />}
          {mayEdit && doc && doc.state === 'ready' && !doc.conflict && (doc.base === '' || (doc.file?.writable && !doc.raw && doc.file.exact)) && <Button icon={Save} variant={doc.dirty ? 'primary' : 'normal'} busy={doc.saving} onClick={() => void save(doc.path)}>{t('menu.save')}</Button>}
          {!doc && <Button icon={FolderOpen} onClick={() => setAsking('open')}>{t('menu.open')}</Button>}
          <Menu align="end" items={items} label={t('menu.more')} trigger={<IconButton plain icon={Ellipsis} label={t('menu.more')} />} />
        </Toolbar>
      }>
        {panel ? <Panels place={place} size={Number(params.termSize) || undefined} onSize={(n) => remember({ termSize: Math.round(n) })} label={t('term.border')} start={withTree} end={panel} /> : withTree}
      </Page>
      {asking === 'open' && <OpenDialog folder={doc ? folderOf(doc.path) : root} onClose={() => setAsking(null)} onFile={(p) => { setAsking(null); void open(p); }} onFolder={(p) => { setAsking(null); remember({ root: p, side: undefined, shell: undefined }); }} />}
      {asking === 'quick' && root && <QuickOpen root={root} onClose={() => setAsking(null)} onOpen={(p, line) => { setAsking(null); void open(p, { line }); }} />}
      {asking === 'new' && docs && <NewFile start={start} folder={start?.dir ?? root ?? (doc ? folderOf(doc.path) : null)} onClose={() => { setAsking(null); setStart(null); }} onCreate={(p, text) => { setAsking(null); setStart(null); void docs.create(p, text).then(() => remember({ on: p })); }} />}
      {asking === 'as' && doc && <SaveAs path={doc.path} onClose={() => setAsking(null)} onSave={async (to) => { const p = await docs!.save(doc.path, { to }); setAsking(null); remember({ on: p }); notify({ tone: 'success', text: t('save.as', { name: baseName(p) }) }); }} />}
      {asking === 'drafts' && <DraftList person={me.person.id} opened={list.filter((d) => d.dirty).map((d) => d.path)} onClose={() => { setAsking(null); void findDrafts(me.person.id).then(setFound); }} onOpen={(d) => { setAsking(null); void open(d.path, {}, { draft: d }); }} />}
      {saveRaised && docs?.doc(saveRaised.path) && <RaisedSave doc={docs.doc(saveRaised.path)!} onAnswer={saveRaised.answer} />}
      {versionsOf && docs?.doc(versionsOf) && <RaisedVersions doc={docs.doc(versionsOf)!} docs={docs} onClose={() => setVersionsOf(null)} />}
      {asking === 'settings' && <EditorSettings prefs={prefs.data} onPrefs={(p) => prefs.set((o) => ({ ...o, ...p }))} reader={reader} onReader={(v) => { readerMode.set(v); setReader(v); }} onClose={() => setAsking(null)} />}
    </div>
  );
}

/** The place where the engine draws. It keeps its own element, so moving it loses nothing. */
function Host({ engine, hidden }: { engine: Engine | null; hidden: boolean }) {
  const el = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (engine && el.current) engine.mount(el.current);
  }, [engine]);
  return <div ref={el} hidden={hidden} className="absolute inset-0" />;
}
const Waiting = () => <div className="absolute inset-0 overflow-hidden bg-panel"><Suspense fallback={null}><LateSkeleton /></Suspense></div>;
function LateSkeleton() {
  const [on, set] = useState(false);
  useEffect(() => {
    const x = setTimeout(() => set(true), 300);
    return () => clearTimeout(x);
  }, []);
  return on ? <Skeleton shape="text" count={14} /> : null;
}

function Panels({ place, size, onSize, label, start, end }: { place: Place; size?: number; onSize: (n: number) => void; label: string; start: ReactNode; end: ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  const [first, setFirst] = useState<number | null>(size ?? null);
  useLayoutEffect(() => {
    if (first === null && box.current) setFirst(Math.round(place === 'right' ? box.current.clientWidth * 0.6 : box.current.clientHeight * 0.65));
  }, [first, place]);
  return <div ref={box} className="h-full">{first !== null && <Split key={place} vertical={place === 'below'} label={label} size={first} min={90} narrowBelow={0} onSize={onSize} start={start} end={end} />}</div>;
}

function Begin({ root, drafts, loading, onOpen, onDrafts, engine }: { root: string | null; drafts: FoundDraft[]; loading: boolean; onOpen: () => void; onDrafts: () => void; engine: ReactNode }) {
  const t = useT('edt');
  return (
    <div className="relative h-full overflow-auto">
      {engine}
      {drafts.length > 0 && <div className="p-3"><Notice tone="warning" title={t('draft.waiting', { count: drafts.length })} action={{ label: t('draft.show'), run: onDrafts }}>{t('draft.waitingBody', { names: format.list(drafts.slice(0, 3).map((d) => baseName(d.path))) })}</Notice></div>}
      {!loading && <Empty title={root ? t('empty.project') : t('empty.title')} body={root ? t('empty.projectBody') : t('empty.body')} action={{ label: t('menu.open'), run: onOpen }} />}
    </div>
  );
}

/** What the person has to know about the text before going on. */
function Bars({ doc, docs, canWrite, onSaveAs, onEncoding, onRaise, onBeside, onVersions }: { doc: Doc; docs: Docs; canWrite: boolean; onSaveAs: () => void; onEncoding: (e: string) => Promise<void>; onRaise?: () => void; onBeside: () => void; onVersions: () => void }) {
  const t = useT('edt');
  const f = doc.file;
  const [sure, setSure] = useState('');
  if (doc.state !== 'ready' || doc.conflict) return null;
  const bars: ReactNode[] = [];
  if (doc.raised) bars.push(<RaisedBars key="raised" doc={doc} docs={docs} onBeside={onBeside} onVersions={onVersions} />);
  if (doc.outside === 'changed') bars.push(<Notice key="out" tone="warning" title={t('outside.changed')} action={{ label: t('outside.compare'), run: () => docs.compare(doc.path) }}>{t('outside.changedBody')}</Notice>);
  if (doc.outside === 'gone') bars.push(<Notice key="gone" tone="warning" title={t('outside.gone')} action={canWrite && !doc.raised ? { label: t('outside.again'), run: () => docs.save(doc.path, { over: '' }).catch(notifyFault) } : undefined}>{t('outside.goneBody')}</Notice>);
  if (doc.restored) bars.push(<Notice key="back" title={t('draft.back')} action={doc.base ? { label: t('draft.discard'), run: () => docs.revert(doc.path) } : undefined}><Time at={doc.restored} /></Notice>);
  if (doc.kept === 'browser') bars.push(<Notice key="kept" tone="warning" title={t('draft.notStored')}>{t('draft.inBrowser')}</Notice>);
  if (doc.kept === 'nowhere') bars.push(<Notice key="kept" tone="danger" title={t('draft.nowhere')}>{t('draft.nowhereBody')}</Notice>);
  if (doc.raised) { /* said above */ }
  else if (f && !canWrite) bars.push(<Notice key="ro" title={t('only.role')} />);
  else if (f && !f.writable) bars.push(<Notice key="ro" title={f.owner ? t('only.owner', { owner: f.owner }) : t('only.closed')} action={onRaise ? { label: t('raised.open'), icon: ShieldCheck, run: onRaise } : { label: t('only.copy'), run: onSaveAs }}>{t('only.body')}{onRaise && <span className="mt-2 block"><Button small onClick={onSaveAs}>{t('only.copy')}</Button></span>}</Notice>);
  else if (doc.raw) bars.push(<Notice key="raw" title={t('raw.title')}>{t('raw.body')}</Notice>);
  else if (f && !f.exact) bars.push(<Notice key="exact" tone="warning" title={t('encoding.wrong')}><Encodings value={doc.form.encoding} onChange={onEncoding} /></Notice>);
  else if (f && !f.sure && sure !== doc.path) bars.push(<Notice key="sure" title={t('encoding.unsure', { name: doc.form.encoding.toUpperCase() })} onClose={() => setSure(doc.path)}><Encodings value={doc.form.encoding} onChange={onEncoding} /></Notice>);
  return bars.length ? <div className="flex max-h-[45%] shrink-0 flex-col gap-2 overflow-auto border-b border-line p-2">{bars}</div> : null;
}
function Encodings({ value, onChange }: { value: string; onChange: (e: string) => Promise<void> }) {
  const t = useT('edt');
  return <span className="mt-1 inline-flex max-w-full items-center gap-2">{t('encoding.try')} <Select small label={t('encoding.label')} value={value} onChange={(e) => void onChange(e)} options={encodings.map((e) => ({ value: e, label: e.toUpperCase() }))} /></span>;
}

function Status({ doc, cursor, onEncoding, onEnds }: { doc: Doc; cursor: Cursor; onEncoding?: (e: string) => Promise<void>; onEnds: (e: 'lf' | 'crlf') => void }) {
  const t = useT('edt');
  const ends = doc.form.lineEnds || 'lf';
  const drop = (label: string, text: string, items: MenuItem[]) => (
    <Menu label={label} items={items} side="top" trigger={<Button small variant="quiet" icon={ChevronDown} aria-label={`${label}: ${text}`}>{text}</Button>} />
  );
  return (
    <div className="flex shrink-0 items-center gap-3 overflow-x-auto border-t border-line bg-sunken px-3 py-0.5 text-small whitespace-nowrap text-soft [scrollbar-width:none]">
      <span>{t('status.place', { line: cursor.line, col: cursor.col })}{cursor.selected > 0 && ` ${t('status.selected', { count: cursor.selected })}`}</span>
      <span role="status">{doc.saving ? t('status.saving') : doc.dirty ? (doc.kept === 'server' ? t('status.draft') : t('status.unsaved')) : doc.file ? <>{t('status.saved')} <Time at={doc.file.modifiedAt} /></> : ''}</span>
      <span className="flex-1" />
      <span>{languages[doc.lang] ?? t('status.plain')}</span>
      {onEncoding && drop(t('encoding.label'), doc.form.encoding.toUpperCase(), encodings.map((e) => ({ label: e.toUpperCase(), checked: e === doc.form.encoding, run: () => onEncoding(e) })))}
      {drop(t('ends.label'), t(`ends.${ends}`), (['lf', 'crlf'] as const).map((e) => ({ label: t(`ends.${e}`), checked: e === ends, run: () => onEnds(e) })))}
      {doc.file?.mode && <span className="font-mono" title={t('status.mode')}>{doc.file.mode}</span>}
    </div>
  );
}

/** The file is there, but this account may not read it. */
const closedCodes = ['FIL-NO-ACCESS'];
function Failed({ doc, onRaw, onRaise, onAgain }: { doc: Doc; onRaw: () => void; onRaise?: () => void; onAgain: () => void }) {
  const t = useT('edt');
  const f = doc.fault!;
  if (f.code === 'EDT-01-E1') return <Empty title={f.message} body={t('binary.body', { size: format.bytes(Number(f.data?.['size'] ?? 0)) })} action={{ label: t('binary.raw'), run: onRaw }} more={{ label: t('binary.folder'), run: () => openApp('files', { path: folderOf(doc.path) }) || notify({ text: t('binary.noFiles') }) }} />;
  return (
    <div className="flex flex-col items-start gap-3 p-4">
      <FaultNotice fault={f} retry={onAgain} />
      {onRaise && closedCodes.includes(f.code) && <Button icon={ShieldCheck} onClick={onRaise}>{t('raised.open')}</Button>}
    </div>
  );
}

const symbols = ['{', '}', '(', ')', '[', ']', '<', '>', '=', '"', "'", '/', ':', ';', '$', '#', '_', '-', '|', '\\'];
/** Keys that are hard to reach on a phone. */
function TouchKeys({ engine, readOnly }: { engine: Engine; readOnly: boolean }) {
  const t = useT('edt');
  return (
    <KeyRow label={t('keys.title')} keys={[
      { id: 'find', label: t('keys.find'), run: () => engine.run('find') },
      ...(readOnly ? [] : [
        { id: 'undo', label: t('keys.undo'), run: () => engine.run('undo') },
        { id: 'redo', label: t('keys.redo'), run: () => engine.run('redo') },
        { id: 'tab', label: t('keys.tab'), run: () => engine.insert('\t') },
        ...symbols.map((s) => ({ id: s, label: s, mono: true, run: () => engine.insert(s) })),
      ]),
    ]} />
  );
}
