import { ArrowLeft, ArrowRight, ChevronDown, CircleAlert, Columns2, Ellipsis, Eye, FilePlus2, FolderOpen, FolderSearch, FolderTree, GitCommitVertical, History, ListChecks, MonitorUp, Palette, PanelBottom, PanelRight, Pin, Play, RotateCcw, Rows2, Save, SaveAll, Search, Settings2, ShieldCheck, SquareTerminal, Wand, X } from 'lucide-react';
import { Suspense, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore, type DragEvent, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { ask, can, format, holdsFiles, isCancelled, listApps, notify, notifyFault, openApp, toFault, useCan, useConnection, useFileDrop, useLook, useMe, useShortcut, useStream, useUnsaved, useWindow, useWish, wish, type WishState } from '@/sdk';
import { readerMode, type ScreenHandle } from '@/shared/terminal';
import { Badge, Button, Empty, FaultNotice, IconButton, KeyRow, Menu, Notice, Page, Select, Skeleton, Split, Tabs, Time, Toolbar, useSize, type MenuItem } from '@/ui';
import { CompareView } from './CompareView.tsx';
import { DesktopDialog } from './DesktopDialog.tsx';
import { DraftList, EditorSettings, NewFile, OpenDialog, SaveAs, type FileStart } from './dialogs.tsx';
import { Docs, findDrafts, type Doc, type FoundDraft } from './docs.ts';
import { isTouch, loadEngine, type Cursor, type Engine } from './engine.ts';
import { formatsOnSave, setFormatsOnSave, useFormat } from './Format.tsx';
import { HelpOffer, HelpStatus } from './HelpBar.tsx';
import { absolute, below, Jump, Points, type Target } from './Jump.tsx';
import { languages } from './lang.ts';
import * as L from './layout.ts';
import { useMoves } from './Moves.tsx';
import { Host, Panels, Row, useCarry } from './Panes.tsx';
import { kindOf, Picture, PreviewPanel } from './PreviewPanel.tsx';
import type { Problem } from './problems.ts';
import { ProblemsPanel } from './ProblemsPanel.tsx';
import { useFailedBuild, useProject } from './project.ts';
import type { RaisedAnswer } from './raised.ts';
import { RaisedBars, RaisedSave, RaisedVersions } from './RaisedView.tsx';
import { LargeView } from './LargeView.tsx';
import { SearchPanel } from './SearchPanel.tsx';
import { all, indentOf, keyOf, lookOf, type Command, type StyleOut } from './style.ts';
import { StyleDialog } from './StyleDialog.tsx';
import { runMenu, TasksPanel, useTasks } from './TasksPanel.tsx';
import { TerminalPanel } from './TerminalPanel.tsx';
import { FileTree } from './FileTree.tsx';
import { baseName, folderOf, shown, type EditorPrefs } from './types.ts';

type Asking = 'open' | 'new' | 'as' | 'drafts' | 'settings' | 'style' | 'desktop' | 'points' | null;
type Place = 'below' | 'right';
const encodings = ['utf-8', 'utf-16le', 'utf-16be', 'windows-1252', 'iso-8859-1', 'iso-8859-15'];
const TIDY = 'nova.editor.tidy-shown';
const read = (k: string) => { try { return localStorage.getItem(k); } catch { return null; } };
const write = (k: string, v: string) => { try { localStorage.setItem(k, v); } catch { /* It then holds for this visit only. */ } };
const none: Doc[] = [];
const nothing = () => () => {};
const plain: StyleOut = { mine: {}, here: {} };
/** EDT-09-E1: above this much text the files that were not looked at for the longest time leave the memory of the browser. */
const LOADED = 200 << 20;
const NARROW = 560;

export default function App() {
  const t = useT('edt');
  const { params } = useWindow();
  const [touch] = useState(isTouch);
  const style = useWish<StyleOut>('editor.style', typeof params.root === 'string' ? { path: params.root } : {}, { keep: true });
  const wanted = (style.data ? all(style.data).keys : 'nova') === 'modal';
  const known = !!style.data || !!style.fault;
  /** Whether the engine for modal editing is loaded (EDT-15). Another one is loaded only when nothing can be lost. */
  const [modal, setModal] = useState<boolean | null>(null);
  useEffect(() => { if (known) setModal((m) => m ?? wanted); }, [known, wanted]);
  const [engine, setEngine] = useState<Engine | null>(null);
  const [failed, setFailed] = useState(false);
  const [round, setRound] = useState(0);
  useEffect(() => {
    if (modal === null) return;
    let e: Engine | undefined;
    let over = false;
    setFailed(false);
    loadEngine(touch, modal).then((x) => {
      e = x;
      if (over) x.dispose();
      else setEngine(x);
    }, () => setFailed(true));
    return () => {
      over = true;
      setEngine(null);
      e?.dispose();
    };
  }, [touch, modal, round]);
  if (failed) return <Empty title={t('engine.failed')} body={t('engine.failedNext')} action={{ label: t('engine.again'), run: () => setRound((r) => r + 1) }} />;
  return <Editor engine={engine} touch={touch} style={style} onModal={modal !== null && modal !== wanted ? () => setModal(wanted) : undefined} />;
}

function Editor({ engine, touch, style: styles, onModal }: { engine: Engine | null; touch: boolean; style: WishState<StyleOut>; onModal?: () => void }) {
  const t = useT('edt');
  const win = useWindow();
  const { params, setParams, setTitle, phone } = win;
  const me = useMe();
  const canWrite = useCan('files.write');
  const canRaise = useCan('files.elevated');
  const conn = useConnection();
  const look = useLook();
  const style = styles.data ?? plain;
  const chosen = useMemo(() => all(style), [style]);
  const root = typeof params.root === 'string' ? params.root : null;
  const side = params.side !== false;
  const finding = params.find === true && !!root;
  const place: Place = params.place === 'right' ? 'right' : 'below';
  const panel = root && (params.panel === 'problems' || params.panel === 'tasks') ? params.panel : null;
  const prefs = useWish<EditorPrefs>('editor.prefs', {}, { keep: true });
  const [docs, setDocs] = useState<Docs | null>(null);
  const list = useSyncExternalStore(docs?.on ?? nothing, docs?.get ?? (() => none));

  // ---- where the files stand (EDT-09) ----
  const [layout, setLayout] = useState(() => L.read(params.layout, params.files, params.on));
  /** Always the newest one: a text may be gone before React has drawn again. */
  const arranged = useRef(layout);
  const change = useCallback((fn: (l: L.Layout) => L.Layout) => {
    arranged.current = fn(arranged.current);
    setLayout(arranged.current);
  }, []);
  const box = useRef<HTMLDivElement>(null);
  const { width } = useSize(box);
  const narrow = width > 0 && width < NARROW;
  const view = useMemo(() => (narrow ? L.join(layout) : layout), [layout, narrow]);
  const path = L.active(view);
  const doc = list.find((d) => d.path === path);
  const closed = useRef<string[]>([]);
  const [reopens, setReopens] = useState(0);

  /** Whoever may change this text: protected files have a right of their own, and dependencies are only read. */
  const mayEdit = doc?.raised ? canRaise : canWrite && !doc?.dep;
  const [asking, setAsking] = useState<Asking>(null);
  const [jump, setJump] = useState<string | null>(null);
  const [looking, setLooking] = useState('');
  const [task, setTask] = useState<string | null>(typeof params.task === 'string' ? params.task : null);
  const [saveRaised, setSaveRaised] = useState<{ path: string; answer: (a: RaisedAnswer | null) => void } | null>(null);
  const [versionsOf, setVersionsOf] = useState<string | null>(null);
  const [start, setStart] = useState<FileStart | null>(null);
  const [cursor, setCursor] = useState<Cursor>({ line: 1, col: 1, selected: 0 });
  const [found, setFound] = useState<FoundDraft[]>([]);
  const [reader, setReader] = useState(readerMode.get);
  const [onSave, setOnSave] = useState(() => formatsOnSave(root));
  useEffect(() => setOnSave(formatsOnSave(root)), [root]);
  const term = useRef<ScreenHandle>(null);
  const say = useRef(t);
  say.current = t;

  // ---- documents ----
  useEffect(() => {
    if (!engine) return;
    const d = new Docs(engine, me.person.id, (k, v) => say.current(k, v));
    engine.onCursor = setCursor;
    d.onClosed = (p) => change((l) => L.close(l, p));
    d.onMoved = (from, to) => change((l) => L.rename(l, from, to));
    setDocs(d);
    const leave = () => d.flush();
    addEventListener('pagehide', leave);
    return () => {
      removeEventListener('pagehide', leave);
      d.flush();
      // A protected file is not opened again by itself: that needs the person each time.
      const gone = d.get().filter((x) => x.raised || x.dep).map((x) => x.path);
      change((l) => gone.reduce((a, p) => L.close(a, p), l));
      d.dispose();
      setDocs(null);
    };
  }, [engine, me.person.id, change]);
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
  const open = useCallback(async (path: string, at: { line?: number; col?: number } = {}, o?: { encoding?: string; raw?: boolean; draft?: FoundDraft; dep?: boolean }) => {
    if (!docs) return;
    const ready = docs.open(path, at, o);
    change((l) => L.open(l, path));
    await ready;
  }, [docs, change]);

  /** FIL-13: the server reads this one file with raised rights after an identity check. */
  const raise = useCallback(async (path: string, at: { line?: number; col?: number } = {}, beside?: Doc['raised']) => {
    if (!docs) return;
    const ready = docs.openRaised(path, at, beside);
    change((l) => L.open(l, path));
    const to = await ready;
    if (docs.doc(to)) change((l) => L.open(l, to));
  }, [docs, change]);

  // The files of the last visit, once, and then whatever the window is asked to open.
  const restored = useRef<Docs | null>(null);
  useEffect(() => {
    if (!docs) return;
    if (restored.current !== docs) {
      restored.current = docs;
      for (const f of L.files(arranged.current).slice(0, 50)) void docs.open(f);
      void findDrafts(me.person.id).then(setFound);
    }
    const p = params as { path?: unknown; line?: unknown; col?: unknown; ask?: unknown; raised?: unknown };
    if (typeof p.path === 'string') {
      void (p.raised === true ? raise : open)(p.path, { line: Number(p.line) || undefined, col: Number(p.col) || undefined });
      remember({ path: undefined, raised: undefined, line: undefined, col: undefined });
    }
    if (typeof p.ask === 'string') {
      if (p.ask === 'quick') setJump('');
      else setAsking(p.ask as Asking);
      remember({ ask: undefined });
    }
  }, [docs, params, open, raise, remember, me.person.id]);
  // A tab whose text was unloaded gets it again as soon as it is looked at.
  useEffect(() => {
    if (!docs || restored.current !== docs) return;
    for (const p of view.panes) if (p.on && L.files(arranged.current).includes(p.on) && !docs.doc(p.on)) void docs.open(p.on);
  }, [docs, view, list]);
  const passing = list.filter((d) => d.raised || d.dep).map((d) => d.path).join('\n');
  const kept = useMemo(() => {
    const away = new Set(passing.split('\n'));
    const files = L.files(layout).filter((f) => !away.has(f));
    const panes = layout.panes.map((p) => ({ tabs: p.tabs.filter((f) => !away.has(f)), on: p.on && !away.has(p.on) ? p.on : null })).filter((p) => p.tabs.length);
    const pins = layout.pins.filter((f) => !away.has(f));
    return JSON.stringify({ files: files.length ? files : undefined, on: L.active(layout) ?? undefined, layout: panes.length > 1 || pins.length ? { panes, rows: layout.rows, at: Math.min(layout.at, panes.length - 1), pins } : undefined });
  }, [layout, passing]);
  useEffect(() => {
    if (docs && restored.current === docs) remember({ files: undefined, on: undefined, layout: undefined, ...(JSON.parse(kept) as object) });
  }, [docs, kept, remember]);

  // ---- the project ----
  const project = useProject(engine, root, list);
  const { help, problems, trust } = project;
  const tasks = useTasks(project.project);
  const build = useFailedBuild(panel === 'problems' ? project.project : null, root, problems);
  const formatter = useFormat({ engine, root, trusted: project.trusted, trust });
  const trustAll = async () => { if (await trust()) tasks.list.retry(); };
  const relative = root && doc && !doc.raised ? below(root, doc.path) : null;

  // ---- how it looks (EDT-15) ----
  const wrap = style.here.wrap ?? style.mine.wrap ?? touch;
  const saveStyle = (values: Record<string, unknown>, here: boolean) => wish<StyleOut>('editor.style.save', { ...(root ? { path: root } : {}), here, values }).then((o) => styles.set(() => o), notifyFault);
  useEffect(() => {
    engine?.look({ ...lookOf(chosen, look.textSize, reader), wrap });
    engine?.recolour();
  }, [engine, look, reader, wrap, chosen]);
  useEffect(() => {
    const o = new MutationObserver(() => engine?.recolour());
    o.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    return () => o.disconnect();
  }, [engine]);
  const indents = useRef(new Map<string, string>());
  useEffect(() => {
    if (!engine) return;
    for (const d of list) {
      if (d.state !== 'ready') { indents.current.delete(d.path); continue; }
      const own = d.file?.style;
      const i = indentOf(style, own);
      const key = `${d.base} ${JSON.stringify(i)}`;
      const old = indents.current.get(d.path);
      if (old === key) continue;
      indents.current.set(d.path, key);
      if (i) engine.setIndent(d.path, i);
      else if (old && !old.endsWith(' null')) engine.setIndent(d.path, { tabs: /^\t/m.test(engine.text(d.path)), size: 4 });
    }
  }, [engine, list, style]);
  // Modal editing needs the other engine. Ordinary texts come back from their drafts, protected ones would be lost.
  const holds = list.find((d) => d.raised && d.dirty);
  useEffect(() => {
    if (!onModal || !docs) return;
    if (holds) return void notify({ key: 'edt-modal', text: say.current('style.later', { name: baseName(holds.path) }) });
    onModal();
  }, [onModal, holds, docs]);

  // ---- the active document ----
  const stateOf = (d?: Doc) => d?.state === 'ready' && !d.conflict;
  const ready = stateOf(doc);
  const visible = JSON.stringify(view.panes.map((p) => (stateOf(list.find((d) => d.path === p.on)) ? p.on : null)));
  const count = useRef(1);
  useEffect(() => {
    if (!engine) return;
    const keys = JSON.parse(visible) as (string | null)[];
    for (let n = keys.length; n < count.current; n++) engine.unmount(n);
    count.current = keys.length;
    keys.forEach((k, n) => engine.show(k, n));
    engine.use(view.at);
  }, [engine, visible, view.at]);
  useEffect(() => {
    if (!engine) return;
    engine.onPane = (n) => { if (!narrow) change((l) => L.focus(l, n)); };
    return () => { engine.onPane = () => {}; };
  }, [engine, narrow, change]);
  const dialogs = () => !!document.querySelector('[role=dialog][data-state=open]');
  useEffect(() => {
    if (!engine || !docs || !ready || !doc) return;
    if (win.active && !dialogs() && !(touch && !doc.line)) engine.focus();
    if (doc.line) {
      engine.goTo(doc.line, doc.col);
      void docs.open(doc.path, { line: undefined, col: undefined });
    }
  }, [engine, docs, ready, doc?.path, doc?.line, doc?.col, win.active, touch, view.at]); // eslint-disable-line react-hooks/exhaustive-deps -- not with every letter
  useEffect(() => setTitle(path ? baseName(path) : root ? baseName(root) : ''), [path, root, setTitle]);

  // Too many tabs, or too much text for this browser (EDT-09).
  const limit = Math.min(L.MAX_TABS, chosen.tabLimit || L.MAX_TABS);
  useEffect(() => {
    if (!docs) return;
    const busy = (p: string) => { const d = docs.doc(p); return !!d && (d.dirty || d.saving || !!d.raised || d.state === 'loading'); };
    for (const p of L.spare(layout, limit, busy)) {
      closed.current.push(p);
      if (docs.doc(p)) void docs.close(p);
      else change((l) => L.close(l, p));
    }
    let size = list.reduce((n, d) => n + (d.state === 'ready' ? (d.file?.size ?? 0) : 0), 0);
    if (size <= LOADED) return;
    const seen = new Set(layout.panes.map((p) => p.on));
    const age = (p: string) => { const i = layout.recent.indexOf(p); return i < 0 ? Infinity : i; };
    const away = list.filter((d) => d.state === 'ready' && !seen.has(d.path) && !d.raised && !d.saving && !d.conflict && (!d.dirty || d.kept === 'server')).sort((a, b) => age(b.path) - age(a.path));
    for (const d of away) {
      if (size <= LOADED) break;
      size -= d.file?.size ?? 0;
      docs.unload(d.path);
      notify({ key: 'edt-memory', text: say.current('panes.memory') });
    }
  }, [docs, layout, limit, list, change]);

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
      const before = docs.doc(path);
      if (before && onSave) await formatter.run(before, true);
      await docs.save(path);
      const file = root && !docs.doc(path)?.raised ? below(root, path) : null;
      if (file && project.trusted) void project.look(file, true);
      return true;
    } catch (e) {
      const f = toFault(e);
      // The comparison or the bar above the text says what happened.
      if (f.code !== 'EDT-02-E1' && f.code !== 'EDT-EXISTS' && f.code !== 'FIL-13-E1' && f.code !== 'FIL-13-E2' && !isCancelled(f)) notifyFault(f);
      return false;
    }
  }, [docs, onSave, formatter.run, root, project.trusted, project.look]); // eslint-disable-line react-hooks/exhaustive-deps -- the parts that count are named
  const unsaved = list.filter((d) => d.dirty);
  const saveAll = async () => {
    for (const d of unsaved) if (!(await save(d.path))) throw toFault({ code: 'EDT-UNSAVED', message: t('save.stopped', { name: baseName(d.path) }) });
  };
  useUnsaved(unsaved.length ? { name: unsaved.length === 1 ? baseName(unsaved[0]!.path) : t('save.files', { count: unsaved.length }), save: unsaved.every((d) => (d.raised ? canRaise : canWrite)) ? saveAll : undefined } : null);
  /** `pane`: only there, if the same file is open in another part as well. */
  const close = async (path: string, pane?: number): Promise<boolean> => {
    if (pane !== undefined && !narrow && layout.panes.some((p, i) => i !== pane && p.tabs.includes(path))) {
      change((l) => L.close(l, path, pane));
      return true;
    }
    const d = docs?.doc(path);
    if (!d) {
      change((l) => L.close(l, path));
      return true;
    }
    let discard = false;
    if (d.dirty) {
      const a = await ask({ title: t('close.title', { name: baseName(path) }), body: t('close.body'), verb: t('close.save'), other: { verb: t('close.discard'), danger: true }, keep: t('close.stay') });
      if (a === 'no' || (a === 'yes' && !(await save(path)))) return false;
      discard = a === 'other';
    }
    await docs!.close(path, discard);
    if (!d.raised && !d.dep && d.state !== 'fault') closed.current = [...closed.current.filter((p) => p !== path), path].slice(-50);
    setReopens(closed.current.length);
    return true;
  };
  const closeOthers = async (path: string, pane: number) => {
    for (const p of view.panes[pane]!.tabs) if (p !== path && !view.pins.includes(p) && !(await close(p, pane))) return;
  };
  const reopen = () => {
    const p = closed.current.pop();
    setReopens(closed.current.length);
    if (p) void open(p);
  };
  const encode = async (d: Doc, e: string) => {
    if (!docs) return;
    if (d.dirty || !d.base) docs.setForm(d.path, { encoding: e, bom: undefined });
    else await docs.open(d.path, {}, { encoding: e });
  };
  const split = (rows: boolean) => { if (path) change((l) => L.split(l, path, rows)); };
  const toggleTerminal = (to = !params.term || !!panel) => remember({ term: to || undefined, panel: undefined });
  const togglePanel = (p: 'problems' | 'tasks', to = panel !== p) => remember({ panel: to ? p : undefined });
  const search = useCallback((text = '') => { setLooking(text); remember({ find: true, tree: true }); }, [remember]);
  const runSelection = () => {
    const s = engine?.selection();
    if (!s) return void notify({ text: t('term.nothing') });
    toggleTerminal(true);
    const wait = (n: number) => (term.current ? term.current.paste(s, { always: true, enter: true }) : n && setTimeout(() => wait(n - 1), 100));
    wait(50);
  };
  const moves = useMoves({ engine, docs, help, root, canWrite, open, search, outline: () => setJump('@'), save: () => { if (path) void save(path); }, close: () => { if (path) void close(path, view.at); } });
  const goProject = (p: string, line: number, col: number) => { if (phone || narrow) remember({ tree: undefined }); moves.go({ path: p, line, col }); };
  const preview = params.preview === true && !!path && !!kindOf(path) && kindOf(path) !== 'picture';
  const previews = !!path && !!kindOf(path) && kindOf(path) !== 'picture' && ready;
  const origin = () => {
    const at = project.help?.out?.root || root;
    const file = at && doc ? below(at, doc.path) : null;
    if (file && at) openApp('git', { ...(project.project ? { project: project.project } : { dir: at }), origin: file, line: cursor.line });
  };
  const hasGit = listApps().some((a) => a.id === 'git');

  const key = (c: Command) => keyOf(c, chosen.keys).keys;
  useShortcut(key('save'), t('menu.save'), () => doc && void save(doc.path), !!doc && mayEdit);
  useShortcut('mod+shift+s', t('menu.saveAs'), () => setAsking('as'), !!doc && ready && canWrite && !doc.raised);
  useShortcut(key('quick'), t('menu.quick'), () => setJump(''), !!root || ready);
  useShortcut(key('symbols'), t('menu.symbols'), () => setJump('#'), !!root);
  useShortcut(key('outline'), t('menu.outline'), () => setJump('@'), ready);
  useShortcut(key('search'), t('menu.search'), () => search(engine?.selection().split('\n')[0]), !!root);
  useShortcut(key('format'), t('menu.format'), () => doc && void formatter.run(doc), !!doc && ready && mayEdit && !!root);
  useShortcut(key('problems'), t('menu.problems'), () => togglePanel('problems'), !!root);
  useShortcut(key('run'), t('menu.tasks'), () => togglePanel('tasks'), !!root);
  useShortcut(key('tree'), t('menu.showTree'), () => remember({ side: side ? false : undefined, find: undefined }), !!root);
  useShortcut(key('back'), t('go.back'), moves.goBack, ready);
  useShortcut(key('forward'), t('go.forward'), moves.goForward, ready);
  useShortcut(key('split'), t('panes.right'), () => split(false), !!path && !narrow);
  useShortcut(key('preview'), t('menu.preview'), () => remember({ preview: preview ? undefined : true }), previews);
  useShortcut('alt+shift+t', t('menu.reopen'), reopen, reopens > 0);
  useShortcut('mod+o', t('menu.open'), () => setAsking('open'));
  useShortcut(key('terminal'), t('menu.terminal'), () => toggleTerminal(), !!root);

  const items = (): MenuItem[] => [
    { label: t('menu.open'), icon: FolderOpen, keys: 'mod+o', run: () => setAsking('open') },
    ...(root || ready ? [{ label: t('menu.quick'), icon: Search, keys: key('quick'), run: () => setJump('') }] : []),
    ...(root ? [{ label: t('menu.search'), icon: FolderSearch, keys: key('search'), run: () => search() }] : []),
    ...(canWrite ? [{ label: t('menu.new'), icon: FilePlus2, run: () => { setStart(null); setAsking('new'); } }] : []),
    ...(reopens ? [{ label: t('menu.reopen'), icon: RotateCcw, keys: 'alt+shift+t', run: reopen }] : []),
    ...(doc && ready ? [
      'divider' as const,
      ...(canWrite && !doc.raised ? [{ label: t('menu.saveAs'), icon: SaveAll, keys: 'mod+shift+s', run: () => setAsking('as') }] : []),
      ...(doc.dirty && doc.base ? [{ label: t('menu.revert'), icon: RotateCcw, run: () => docs?.revert(doc.path) }] : []),
      ...(doc.raised ? [{ label: t('raised.versions'), icon: History, run: () => setVersionsOf(doc.path) }] : []),
      { label: t('menu.find'), icon: Search, keys: 'mod+f', run: () => setTimeout(() => engine?.run('find')) },
      { label: t('menu.line'), run: () => setTimeout(() => engine?.run('line')) },
      { label: t('menu.outline'), keys: key('outline'), run: () => setJump('@') },
      ...(root && mayEdit && !doc.raised ? [{ label: t('menu.format'), icon: Wand, keys: key('format'), run: () => formatter.run(doc) }] : []),
      ...(hasGit && relative ? [{ label: t('menu.origin'), icon: GitCommitVertical, run: origin }] : []),
      { label: t('menu.wrap'), checked: wrap, run: () => saveStyle({ wrap: !wrap }, style.here.wrap !== undefined) },
      'divider' as const,
      { label: t('go.define'), keys: key('define'), run: () => moves.wanted('define') },
      { label: t('go.uses'), keys: key('uses'), run: () => moves.wanted('uses') },
      ...(root && mayEdit ? [{ label: t('go.rename'), keys: key('rename'), run: () => moves.wanted('rename') }, { label: t('go.actions'), keys: key('actions'), run: () => moves.wanted('actions') }] : []),
      { label: t('go.back'), icon: ArrowLeft, keys: key('back'), run: moves.goBack },
      { label: t('go.forward'), icon: ArrowRight, keys: key('forward'), run: moves.goForward },
      ...(narrow ? [] : ['divider' as const, ...tabItems(doc.path, view.at, false)]),
    ] : []),
    'divider',
    ...(doc && !root ? [{ label: t('menu.project'), icon: FolderTree, run: () => remember({ root: folderOf(doc.path), side: undefined }) }] : []),
    ...(root ? [
      { label: side ? t('menu.hideTree') : t('menu.showTree'), icon: FolderTree, run: () => remember({ side: side ? false : undefined, find: undefined }) },
      { label: t('menu.problems'), icon: CircleAlert, keys: key('problems'), run: () => togglePanel('problems', true) },
      { label: t('menu.tasks'), icon: ListChecks, keys: key('run'), run: () => { setTask(null); togglePanel('tasks', true); } },
      { label: params.term && !panel ? t('menu.hideTerminal') : t('menu.terminal'), icon: SquareTerminal, keys: key('terminal'), run: () => toggleTerminal() },
      ...(ready ? [{ label: t('menu.run'), icon: Play, run: runSelection }] : []),
      ...(canWrite ? [{ label: t('points.title'), icon: History, run: () => setAsking('points') }] : []),
      ...(can('projects.read') ? [{ label: t('desktop.title'), icon: MonitorUp, run: () => setAsking('desktop') }] : []),
      { label: t('menu.closeProject'), icon: X, run: () => remember({ root: undefined, term: undefined, shell: undefined, panel: undefined, find: undefined, tree: undefined }) },
    ] : []),
    { label: t('menu.drafts'), icon: History, run: () => setAsking('drafts') },
    { label: t('style.title'), icon: Palette, run: () => setAsking('style') },
    { label: t('menu.settings'), icon: Settings2, run: () => setAsking('settings') },
  ];
  const tabItems = (p: string, n: number, closes = true): MenuItem[] => {
    const many = view.panes.length >= L.MAX_PANES ? { disabledReason: t('panes.most') } : {};
    return [
      { label: t(view.pins.includes(p) ? 'panes.unpin' : 'panes.pin'), icon: Pin, run: () => change((l) => L.pin(l, p)) },
      ...(narrow ? [] : [
        { label: t('panes.right'), icon: Columns2, ...many, run: () => change((l) => L.split(l, p, false, n)) },
        { label: t('panes.below'), icon: Rows2, ...many, run: () => change((l) => L.split(l, p, true, n)) },
        ...(view.panes.length > 1 ? [{ label: t('panes.next'), run: () => change((l) => L.move(l, p, n, (n + 1) % l.panes.length)) }, { label: t('panes.join'), run: () => change(L.join) }] : []),
      ]),
      ...(closes ? ['divider' as const, { label: t('panes.close'), icon: X, run: () => void close(p, n) }, ...(view.panes[n]!.tabs.length > 1 ? [{ label: t('panes.others'), run: () => void closeOthers(p, n) }] : [])] : []),
    ];
  };
  const carry = useCarry(win.id, change, (p) => void open(p));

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
  /** One part with its tabs. */
  const pane = (n: number) => {
    const p = view.panes[n]!;
    const d = list.find((x) => x.path === p.on);
    const edge = carry.edge?.pane === n ? carry.edge.where : null;
    const isNow = n === view.at;
    const body = (
      <div className="flex h-full min-h-0 flex-col">
        {d && <Bars doc={d} canWrite={canWrite} docs={docs!} onSaveAs={() => { change((l) => L.open(l, d.path, narrow ? undefined : n)); setAsking('as'); }} onEncoding={(e) => encode(d, e)} onRaise={canRaise ? () => void raise(d.path) : undefined} onBeside={() => void raise(d.raised!.beside!, {}, { service: d.raised!.service, checker: d.raised!.checker, special: d.raised!.special, reasonNeeded: d.raised!.reasonNeeded })} onVersions={() => setVersionsOf(d.path)} />}
        {isNow && help && relative && ready && <div className="shrink-0 border-b border-line p-2 empty:hidden"><HelpOffer key={help.root} help={help} file={relative} onTrust={() => void trustAll()} /></div>}
        <div className="relative min-h-0 flex-1" {...carry.text(n)}>
          <Host engine={engine} n={n} hidden={!stateOf(d)} />
          {(!d || d.state === 'loading') && <Waiting />}
          {d?.state === 'fault' && <Failed doc={d} onRaw={() => void docs!.open(d.path, {}, { raw: true })} onRaise={canRaise && !d.raised ? () => void raise(d.path) : undefined} onAgain={() => void (d.raised ? raise(d.path) : docs!.open(d.path))} />}
          {d?.state === 'large' && d.file && <LargeView key={d.path} file={d.file} canWrite={canWrite && !d.dep} />}
          {d?.conflict && engine && <CompareView key={`${d.path}${d.conflict.file.version}`} engine={engine} doc={d} canWrite={d.raised ? canRaise : canWrite} onDecide={(how, text) => void docs!.decide(d.path, how, text)} onSaveAs={d.raised ? undefined : (text) => void docs!.decide(d.path, 'later', text).then(() => { change((l) => L.open(l, d.path)); setAsking('as'); })} />}
          {edge && <div aria-hidden className={`pointer-events-none absolute border-2 border-accent bg-accent/15 ${edge === 'right' ? 'inset-y-0 right-0 w-1/2' : edge === 'below' ? 'inset-x-0 bottom-0 h-1/2' : 'inset-0'}`} />}
        </div>
      </div>
    );
    return (
      <Tabs key={n} label={view.panes.length > 1 ? t('panes.part', { n: n + 1 }) : t('tabs')} value={p.on ?? ''} onChange={(x) => change((l) => L.open(l, x, narrow ? undefined : n))} onClose={(x) => void close(x, n)} menu={(x) => tabItems(x, n)} drag={narrow ? undefined : carry.tabs(n)}
        extra={isNow && previews ? <IconButton small plain icon={Eye} label={preview ? t('preview.close') : t('menu.preview')} pressed={preview} onClick={() => remember({ preview: preview ? undefined : true })} /> : undefined}
        tabs={p.tabs.map((x) => {
          const f = list.find((y) => y.path === x);
          const pinned = view.pins.includes(x);
          return { id: x, label: baseName(x), closable: true, mark: pinned || f?.raised || f?.dep || f?.dirty ? <>{pinned && <Pin size={12} role="img" aria-label={t('panes.pinned')} />}{f?.raised && <Badge tone="warning">{t('raised.tab')}</Badge>}{f?.dep && <Badge>{t('places.dep')}</Badge>}{f?.dirty && <Badge tone="warning">{t('tab.unsaved')}</Badge>}</> : undefined };
        })}>
        {body}
      </Tabs>
    );
  };
  const parts = path ? <Row items={view.panes.map((_, n) => pane(n))} vertical={view.rows} /> : <Begin root={root} drafts={found.filter((d) => !d.discardedAt)} loading={!docs} onOpen={() => setAsking('open')} onDrafts={() => setAsking('drafts')} engine={<Host engine={engine} hidden />} />;
  const texts = (
    <div className="flex h-full min-h-0 flex-col">
      <div className="min-h-0 flex-1">
        {preview && ready && engine && path ? (
          <Panels vertical={false} share={0.5} narrowBelow={NARROW} detail label={t('preview.border')} start={parts}
            end={<PreviewPanel key={path} engine={engine} path={path} file={doc?.file} root={root} inProject={!!project.project} watch={project.watch} onOpen={(p) => void open(p)} onClose={() => remember({ preview: undefined })} />} />
        ) : parts}
      </div>
      {touch && ready && <TouchKeys engine={engine!} readOnly={!mayEdit || (!!doc?.file && !doc.file.writable)} />}
      {doc && ready && <Status doc={doc} cursor={cursor} onEncoding={doc.raised ? undefined : (e) => encode(doc, e)} onEnds={(lineEnds) => docs!.setForm(doc.path, { lineEnds })}>
        {root && <Button small variant="quiet" icon={CircleAlert} aria-label={t('menu.problems')} onClick={() => togglePanel('problems')}>{t('problems.short', { count: project.list.length })}</Button>}
        {help && relative && <HelpStatus help={help} file={relative} />}
      </Status>}
    </div>
  );
  const withSide = root && (side || finding) ? (
    <Split label={t('tree.border')} size={Number(params.treeSize) || 240} onSize={(n) => remember({ treeSize: Math.round(n) })} detail={!!path && !params.tree} narrowBelow={NARROW}
      start={finding ? (
        <div className="flex h-full min-h-0 flex-col">
          <div className="flex shrink-0 items-center gap-1 border-b border-line bg-sunken px-2 py-0.5 text-small"><span className="min-w-0 flex-1 truncate">{t('search.title')}</span><IconButton small plain icon={X} label={t('search.end')} onClick={() => remember({ find: undefined, tree: undefined })} /></div>
          <div className="min-h-0 flex-1"><SearchPanel key={root} root={root} start={looking} canWrite={canWrite} unsaved={unsaved.filter((d) => !d.raised && below(root, d.path)).length} saveAll={saveAll} onOpen={goProject} onChanged={() => {}} /></div>
        </div>
      ) : <FileTree root={root} selected={path} onOpen={(p) => { remember({ tree: undefined }); void open(p); }} onNew={canWrite ? (dir) => { setStart({ dir }); setAsking('new'); } : undefined} />}
      end={texts} />
  ) : texts;

  const dependencies = project.project ? () => openApp('projects', { project: project.project, tab: 'dependencies' }) : undefined;
  const fix = (p: Problem) => {
    const k = absolute(root!, p.path);
    if (!engine?.has(k) || !docs?.doc(k)) return void open(k, { line: p.line }).then(() => notify({ text: t('problems.fixAgain') }));
    engine.edit(k, p.fix!);
    notify({ text: t('problems.fixed'), undo: () => { change((l) => L.open(l, k)); setTimeout(() => engine.run('undo')); } });
  };
  const bottom = !root ? null : panel ? (
    <section aria-label={t(`menu.${panel}`)} className="flex h-full min-h-0 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1 border-b border-line bg-sunken px-2 text-small touch:h-10">
        <span className="min-w-0 flex-1 truncate">{t(`menu.${panel}`)}</span>
        {!phone && <IconButton small icon={place === 'right' ? PanelBottom : PanelRight} label={place === 'right' ? t('panes.toBelow') : t('panes.toRight')} onClick={() => remember({ place: place === 'right' ? undefined : 'right' })} />}
        <IconButton small icon={X} label={t('panes.hide')} onClick={() => remember({ panel: undefined })} />
      </div>
      <div className="min-h-0 flex-1">
        {panel === 'problems' ? (
          <ProblemsPanel list={project.list} check={project.check} file={relative} trusted={project.trusted} onCheck={(whole) => void project.look(whole ? null : relative)} onInstall={dependencies} onOpen={(p) => moves.go({ path: p.path, line: p.line, col: p.col ?? 1 })} onFix={canWrite ? fix : undefined}
            head={<>
              {help?.out && !project.trusted && <div className="pt-2"><Notice title={t('problems.trust')} action={{ label: t(project.project ? 'help.trustProject' : 'help.trustFolder'), run: () => trustAll() }}>{t('help.trustBody')}</Notice></div>}
              {build.failed && <div className="pt-2"><Notice tone="warning" title={t('problems.build', { name: build.failed.app })} action={build.busy ? undefined : { label: t('problems.buildShow'), run: build.read }}>{build.busy ? t('problems.buildReads') : undefined}</Notice></div>}
            </>} />
        ) : project.project ? (
          <TasksPanel project={project.project} tasks={tasks} chosen={task} onChoose={setTask} onTrust={() => void trustAll()} onOpen={goProject} onProblems={(group, l, fresh) => (fresh ? problems?.put(group, l) : problems?.add(group, l))} />
        ) : <Empty icon={ListChecks} title={t('tasks.noProject')} body={t('tasks.noProjectBody')} action={can('projects.read') ? { label: t('tasks.toProjects'), run: () => openApp('projects') } : undefined} />}
      </div>
    </section>
  ) : params.term ? (
    <TerminalPanel ref={term} root={root} shell={typeof params.shell === 'string' ? params.shell : null} place={place} active={win.active} visible={win.visible} phone={phone}
      onShell={(shell) => remember({ shell })} onPlace={(p) => remember({ place: p === 'right' ? 'right' : undefined })} onHide={() => toggleTerminal(false)}
      onPath={(path, line, col) => void open(path, { line, col })} />
  ) : null;
  const currentText = useCallback(() => (path ? (engine?.text(path) ?? '') : ''), [engine, path]);
  const onJump = (to: Target | { line: number }) => {
    setJump(null);
    if (!('path' in to)) return doc && moves.go({ path: doc.path, line: to.line, col: 1 });
    moves.go(to);
  };

  return (
    <div ref={box} className="h-full" onDragLeave={serverDrop.props.onDragLeave} onDragOver={(e) => { if (holdsFiles(e.dataTransfer)) serverDrop.props.onDragOver(e); else if (e.dataTransfer.types.includes('Files')) e.preventDefault(); }} onDrop={(e) => { if (holdsFiles(e.dataTransfer)) serverDrop.props.onDrop(e); else void drop(e); }}>
      {serverDrop.over && <p role="status" className="bg-tint px-(--pad) py-1 text-small">{serverDrop.over}</p>}
      <Page toolbar={
        <Toolbar label={t('app.title')}>
          {root && (phone || narrow) && <IconButton icon={FolderTree} label={t('menu.showTree')} pressed={!!params.tree || !path} onClick={() => remember({ tree: params.tree ? undefined : true, side: undefined })} />}
          <span className="min-w-0 truncate font-mono text-small text-soft" title={shown(path ?? root ?? '')}>{shown(path ? (root && path.startsWith(`${root}/`) ? path.slice(root.length + 1) : path) : (root ?? ''))}</span>
          <Toolbar.Space />
          {project.project && tasks.may && <Menu align="end" label={t('tasks.title')} items={runMenu(t, tasks, (id) => { setTask(id ?? null); togglePanel('tasks', true); })} trigger={<IconButton icon={Play} label={t('tasks.title')} />} />}
          {root && !phone && <IconButton icon={place === 'right' ? PanelRight : PanelBottom} label={params.term && !panel ? t('menu.hideTerminal') : t('menu.terminal')} keys={key('terminal')} pressed={!!params.term && !panel} onClick={() => toggleTerminal()} />}
          {mayEdit && doc && doc.state === 'ready' && !doc.conflict && (doc.base === '' || (doc.file?.writable && !doc.raw && doc.file.exact)) && <Button icon={Save} variant={doc.dirty ? 'primary' : 'normal'} busy={doc.saving} onClick={() => void save(doc.path)}>{t('menu.save')}</Button>}
          {!path && <Button icon={FolderOpen} onClick={() => setAsking('open')}>{t('menu.open')}</Button>}
          <Menu align="end" items={items} label={t('menu.more')} trigger={<IconButton plain icon={Ellipsis} label={t('menu.more')} />} />
        </Toolbar>
      }>
        {bottom ? <Panels key={place} vertical={place === 'below'} size={Number(params.termSize) || undefined} onSize={(n) => remember({ termSize: Math.round(n) })} label={t('term.border')} start={withSide} end={bottom} /> : withSide}
      </Page>
      {jump !== null && <Jump root={root} file={ready && doc ? doc.path : null} text={currentText} recent={root ? layout.recent.flatMap((p) => below(root, p) ?? []) : []} start={jump} onOpen={onJump} onClose={() => setJump(null)} />}
      {moves.dialog}
      {formatter.dialog}
      {asking === 'open' && <OpenDialog folder={doc ? folderOf(doc.path) : root} onClose={() => setAsking(null)} onFile={(p) => { setAsking(null); void open(p); }} onFolder={(p) => { setAsking(null); remember({ root: p, side: undefined, shell: undefined }); }} />}
      {asking === 'new' && docs && <NewFile start={start} folder={start?.dir ?? root ?? (doc ? folderOf(doc.path) : null)} onClose={() => { setAsking(null); setStart(null); }} onCreate={(p, text) => { setAsking(null); setStart(null); void docs.create(p, text); change((l) => L.open(l, p)); }} />}
      {asking === 'as' && doc && <SaveAs path={doc.path} onClose={() => setAsking(null)} onSave={async (to) => { const p = await docs!.save(doc.path, { to }); setAsking(null); change((l) => L.open(l, p)); notify({ tone: 'success', text: t('save.as', { name: baseName(p) }) }); }} />}
      {asking === 'drafts' && <DraftList person={me.person.id} opened={list.filter((d) => d.dirty).map((d) => d.path)} onClose={() => { setAsking(null); void findDrafts(me.person.id).then(setFound); }} onOpen={(d) => { setAsking(null); void open(d.path, {}, { draft: d }); }} />}
      {asking === 'style' && <StyleDialog style={style} root={root} file={doc?.file?.style} onStyle={(o) => styles.set(() => o)} onClose={() => setAsking(null)} />}
      {asking === 'desktop' && root && <DesktopDialog root={root} onClose={() => setAsking(null)} />}
      {asking === 'points' && root && <Points root={root} onChanged={() => {}} onClose={() => setAsking(null)} />}
      {saveRaised && docs?.doc(saveRaised.path) && <RaisedSave doc={docs.doc(saveRaised.path)!} onAnswer={saveRaised.answer} />}
      {versionsOf && docs?.doc(versionsOf) && <RaisedVersions doc={docs.doc(versionsOf)!} docs={docs} onClose={() => setVersionsOf(null)} />}
      {asking === 'settings' && <EditorSettings prefs={prefs.data} onPrefs={(p) => prefs.set((o) => ({ ...o, ...p }))} reader={reader} onReader={(v) => { readerMode.set(v); setReader(v); }} formats={root && canWrite ? onSave : undefined} onFormats={(v) => { setFormatsOnSave(root!, v); setOnSave(v); }} onClose={() => setAsking(null)} />}
    </div>
  );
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
  if (doc.dep) bars.push(<Notice key="dep" title={t('places.depTitle')}>{t('places.depBody')}</Notice>);
  if (doc.raised) bars.push(<RaisedBars key="raised" doc={doc} docs={docs} onBeside={onBeside} onVersions={onVersions} />);
  if (doc.outside === 'changed') bars.push(<Notice key="out" tone="warning" title={t('outside.changed')} action={{ label: t('outside.compare'), run: () => docs.compare(doc.path) }}>{t('outside.changedBody')}</Notice>);
  if (doc.outside === 'gone') bars.push(<Notice key="gone" tone="warning" title={t('outside.gone')} action={canWrite && !doc.raised ? { label: t('outside.again'), run: () => docs.save(doc.path, { over: '' }).catch(notifyFault) } : undefined}>{t('outside.goneBody')}</Notice>);
  if (doc.restored) bars.push(<Notice key="back" title={t('draft.back')} action={doc.base ? { label: t('draft.discard'), run: () => docs.revert(doc.path) } : undefined}><Time at={doc.restored} /></Notice>);
  if (doc.kept === 'browser') bars.push(<Notice key="kept" tone="warning" title={t('draft.notStored')}>{t('draft.inBrowser')}</Notice>);
  if (doc.kept === 'nowhere') bars.push(<Notice key="kept" tone="danger" title={t('draft.nowhere')}>{t('draft.nowhereBody')}</Notice>);
  if (doc.raised || doc.dep) { /* said above */ }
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

function Status({ doc, cursor, onEncoding, onEnds, children }: { children?: ReactNode; doc: Doc; cursor: Cursor; onEncoding?: (e: string) => Promise<void>; onEnds: (e: 'lf' | 'crlf') => void }) {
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
      {children}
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
  if (f.code === 'EDT-01-E1' && kindOf(doc.path) === 'picture') return <Picture path={doc.path} version={String(f.data?.['version'] ?? f.data?.['size'] ?? '')} more={{ label: t('binary.raw'), run: onRaw }} />;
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
