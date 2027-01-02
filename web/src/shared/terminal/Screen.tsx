import '@xterm/xterm/css/xterm.css';
import './terminal.css';
import { FitAddon } from '@xterm/addon-fit';
import { Terminal } from '@xterm/xterm';
import { useEffect, useImperativeHandle, useRef, useState, type ClipboardEvent, type ReactNode, type Ref } from 'react';
import { useT } from '@/i18n';
import { ask as question, copyText, isMac, notify, notifyFault, openApp, shellQuote, toFault, upload, useFileDrop, useLook, wish, type Fault } from '@/sdk';
import { Button, Code, ContextMenu, type MenuItem } from '@/ui';
import { find, place as spot, textOf, whole, type Found } from './find.ts';
import { FindBar } from './FindBar.tsx';
import { KeyBar, type Held } from './KeyBar.tsx';
import { ShellLink, type Fit, type ShellInfo } from './link.ts';
import { checker, links, type Link, type PathsOut } from './links.ts';
import { checkPaste, mustAsk, PASTE_MAX, toInput } from './paste.ts';
import { PasteDialog, type PasteAsk } from './PasteDialog.tsx';
import { clipboardPrograms, filesIn, fontOf, readerMode, type Look, type TerminalPrefs } from './prefs.ts';
import { clipboardText, isReply, safeUrl, withControl } from './safe.ts';
import { MARK, readMark, Steps, type Step } from './steps.ts';
import { themeNow } from './theme.ts';

export interface ScreenHandle {
  focus(): void;
  /** Shows the text first if the person wants that; `always` shows it in every case. */
  paste(text: string, o?: { always?: boolean; enter?: boolean }): void;
  /** Opens the search in the saved output (TRM-05). */
  find(): void;
  /** Goes to the command above or below. False if there is none, or if the shell does not tell. */
  step(by: -1 | 1): boolean;
  /** What is selected, what the last command has written, and everything. */
  text(which: 'selection' | 'last' | 'all'): { text: string; command?: string; code?: number } | null;
  size(): { cols: number; rows: number };
}
export interface ScreenProps {
  id: string;
  /** Another stream with the same messages, for shells that the terminal does not keep (CTR-08). */
  stream?: string;
  /** Name for screen readers. */
  label: string;
  /** This part has the keyboard. */
  active: boolean;
  visible: boolean;
  prefs: TerminalPrefs;
  /** The row of keys that phones do not have. */
  keyBar?: boolean;
  onInfo?: (i: ShellInfo) => void;
  onBell?: () => void;
  onFocus?: () => void;
  /** The shell does not exist any more. */
  onGone?: () => void;
  /** Opens a new shell in the place of this one, after its end. */
  onNew: (o: { folder?: string; plain?: boolean }) => void;
  onClose: () => void;
  /** Makes places such as app.ts:12 clickable. */
  onPlace?: (path: string, line: number, col?: number) => void;
  home?: string;
  /** Font, size, colours and lines of a profile (TRM-13). */
  look?: Look;
  /** Closes the other views of this shell at the beginning (TRM-04). */
  take?: boolean;
  /** Whose window decides about the size. */
  fit?: Fit;
  /** More for the menu of the right click. */
  menu?: () => MenuItem[];
  ref?: Ref<ScreenHandle>;
}

const arrows: Record<string, string> = { up: 'A', down: 'B', right: 'C', left: 'D', home: 'H', end: 'F' };
/** Combinations that belong to NOVA while a shell has the keyboard. Everything else goes to the shell. */
export const ownKeys = (e: KeyboardEvent): boolean =>
  (e.ctrlKey && e.shiftKey && !e.altKey && !e.metaKey && /^(?:[CVEDXMSFH]|Arrow(?:Left|Right|Up|Down)|Page(?:Up|Down)|Enter|Escape)$/i.test(e.key)) || (e.ctrlKey && !e.altKey && !e.metaKey && e.code === 'Backquote');

/** One shell on the screen. The shell itself lives on the server; this is only a window onto it. */
export default function Screen(p: ScreenProps) {
  const { id, active, visible, prefs, label } = p;
  const t = useT('trm');
  const look = useLook();
  const box = useRef<HTMLDivElement>(null);
  const term = useRef<Terminal | null>(null);
  const fit = useRef<FitAddon | null>(null);
  const link = useRef<ShellLink | null>(null);
  const latest = useRef(p);
  latest.current = p;
  const say = useRef(t);
  say.current = t;
  const [info, setInfo] = useState<ShellInfo | null>(null);
  const [ok, setOk] = useState(true);
  const [gone, setGone] = useState<Fault | null>(null);
  const [asking, setAsking] = useState<PasteAsk | null>(null);
  const [taken, setTaken] = useState(false);
  const [again, setAgain] = useState(0);
  const [found, setFound] = useState<(Found & { at: number; full: boolean; cut: boolean }) | null>(null);
  const looking = useRef({ text: '', pattern: false });
  const steps = useRef<Steps | null>(null);
  const cut = useRef(false);
  const check = useRef(checker((i) => wish<PathsOut>('terminal.paths', i)));
  const [queue, setQueue] = useState<string[] | null>(null);
  const [clip, setClip] = useState<{ program: string; text: string } | null>(null);
  const [held, setHeld] = useState<Held>({ ctrl: false, alt: false });
  const holding = useRef(held);
  holding.current = held;

  const put = (s: string) => {
    term.current?.scrollToBottom();
    link.current?.type(s);
  };
  const paste = useRef<ScreenHandle['paste']>(() => {});
  paste.current = (text, o = {}) => {
    if (!text) return;
    if (text.length > PASTE_MAX) return void notify({ tone: 'warning', text: t('paste.tooLong') });
    const safe = term.current?.modes.bracketedPasteMode ?? false;
    if (o.always || mustAsk(checkPaste(text), prefs.askBeforePasting, safe)) setAsking({ text, enter: o.enter });
    else put(toInput(text, safe) + (o.enter ? '\r' : ''));
  };
  const focus = () => term.current?.focus();
  // FIL-23: the paths are inserted as words that cannot become commands. Nothing runs.
  const drop = useFileDrop({
    app: 'terminal', enabled: !p.stream && !gone && info?.state !== 'ended', label: (f) => t('drop.path', { count: f?.length ?? 1 }),
    onFiles: (f) => { paste.current(`${f.map((x) => shellQuote(x.path)).join(' ')} `); focus(); },
  });
  const goTo = (row: number) => {
    const x = term.current;
    x?.scrollToLine(Math.max(0, row - Math.floor(x.rows / 3)));
  };
  /** Searches again, or moves to an older (1) or newer (-1) place. */
  const seek = (o: { text?: string; pattern?: boolean; by?: 1 | -1 }) => {
    const x = term.current;
    if (!x) return;
    const q = Object.assign(looking.current, o.text === undefined ? {} : { text: o.text }, o.pattern === undefined ? {} : { pattern: o.pattern });
    // Output may have come since the last time, so the place is kept by what was selected.
    const b = x.buffer.active;
    const f = find(b, q.text, q.pattern);
    const was = o.by ? x.getSelectionPosition() : undefined;
    const now = was ? f.hits.findIndex((h) => h.row === was.start.y && h.col === was.start.x) : -1;
    const at = !f.hits.length ? -1 : now < 0 ? 0 : (now + (o.by ?? 0) + f.hits.length) % f.hits.length;
    const h = f.hits[at];
    x.clearSelection();
    if (h) {
      x.select(h.col, h.row, h.length);
      goTo(h.row);
    }
    setFound({ ...f, at, full: b.type === 'alternate', cut: b.type === 'normal' && (cut.current || b.length >= x.rows + (x.options.scrollback ?? 0)) });
  };
  const step = (by: -1 | 1): boolean => {
    const x = term.current;
    if (!x || x.buffer.active.type !== 'normal') return false;
    const sel = x.getSelectionPosition();
    const s = steps.current?.beside(sel?.start.y ?? (by < 0 ? x.buffer.active.length : x.buffer.active.viewportY), by);
    if (!s) return false;
    x.select(0, s.at.line, x.cols);
    goTo(s.at.line);
    return true;
  };
  const output = (s: Step) => textOf(term.current!.buffer.normal, s.from.line, s.to!.line);
  const handle: ScreenHandle = {
    focus, step,
    paste: (x, o) => paste.current(x, o),
    find: () => seek({}),
    text(which) {
      const x = term.current;
      if (!x) return null;
      if (which === 'selection') return x.hasSelection() ? { text: x.getSelection() } : null;
      if (which === 'all') return { text: textOf(x.buffer.normal, 0, x.buffer.normal.length) };
      const s = steps.current?.last();
      return s ? { text: output(s), command: s.text, code: s.code } : null;
    },
    size: () => ({ cols: term.current?.cols ?? 80, rows: term.current?.rows ?? 24 }),
  };
  const latestHandle = useRef(handle);
  latestHandle.current = handle;
  useImperativeHandle(p.ref, () => ({
    focus, paste: (x, o) => paste.current(x, o), find: () => latestHandle.current.find(), step: (by) => latestHandle.current.step(by),
    text: (w) => latestHandle.current.text(w), size: () => latestHandle.current.size(),
  }), []);
  /** Opens what a link names, in the application that fits (TRM-07). */
  const follow = useRef<(l: Link, path?: string, kind?: 'file' | 'folder') => void>(() => {});
  follow.current = (l, path, kind) => {
    if (l.kind === 'port') return void (openApp('previews', { port: l.port, ...(l.path === '/' ? {} : { path: l.path }) }) || notify({ tone: 'warning', text: t('link.noPreview') }));
    if (l.kind === 'commit') return void openApp('git', { dir: folderNow(), tab: 'history', commit: l.id });
    if (l.kind !== 'path' || !path) return;
    if (kind === 'folder') return void openApp('files', { path });
    if (p.onPlace) return p.onPlace(path, l.line ?? 1, l.col);
    const up = path.slice(0, path.lastIndexOf('/')) || '/';
    if (filesIn.get() === 'files' || !openApp('editor', { path, line: l.line, col: l.col })) openApp('files', { path: up, show: path.slice(path.lastIndexOf('/') + 1) });
  };
  const folderNow = () => link.current?.info?.folder ?? '/';
  const openSelected = async () => {
    const s = term.current?.getSelection().trim() ?? '';
    const l = links(s).find((x) => x.kind === 'path') ?? { kind: 'path' as const, from: 0, to: s.length, path: s };
    const k = (await check.current(folderNow(), [l])).get(l);
    if (k?.path) return follow.current(l, k.path, k.kind);
    notify({ tone: 'warning', text: t('link.noFile'), action: { label: t('link.search'), run: () => openApp('files', { path: folderNow(), find: true }) } });
  };

  const copy = async () => {
    const s = term.current?.getSelection();
    if (s && !(await copyText(s))) notify({ tone: 'warning', text: t('copy.failed') });
  };
  const fromClipboard = async () => {
    try {
      paste.current(await navigator.clipboard.readText());
    } catch {
      notify({ tone: 'warning', text: t('paste.refused'), body: t('paste.refusedNext') });
    }
  };

  // The screen and its connection live as long as the shell is shown.
  useEffect(() => {
    const el = box.current!;
    const x = new Terminal({
      allowProposedApi: false, fontFamily: fontOf(latest.current.look?.font), fontSize: 14, lineHeight: 1.15, scrollback: latest.current.look?.lines || latest.current.prefs.lines || 10_000, cursorBlink: false, minimumContrastRatio: 4.5, theme: themeNow(latest.current.look?.colours),
      macOptionClickForcesSelection: true, rightClickSelectsWord: false, screenReaderMode: readerMode.get(), windowOptions: {},
      // Addresses hidden behind other words (OSC 8) open only after a question that shows them.
      linkHandler: {
        allowNonHttpProtocols: false,
        activate: (_, uri) => void openLink(uri),
        hover: (_, uri) => { el.title = uri; },
        leave: () => { el.title = ''; },
      },
    });
    const openLink = async (uri: string) => {
      const url = safeUrl(uri);
      if (!url) return notify({ tone: 'warning', text: say.current('link.refused') });
      const a = await question({ title: say.current('link.title'), body: say.current('link.body', { url }), verb: say.current('link.open'), keep: say.current('link.stay') });
      if (a === 'yes') window.open(url, '_blank', 'noopener,noreferrer');
    };
    const f = new FitAddon();
    x.loadAddon(f);
    term.current = x;
    fit.current = f;
    let quiet = false;
    let round = 0;
    let l: ShellLink | null = null;
    let over = false;

    x.attachCustomKeyEventHandler((e) => {
      if (e.type === 'keydown' && e.ctrlKey && ((e.shiftKey && e.code === 'KeyC') || e.key === 'Insert')) {
        e.preventDefault();
        void navigatorCopy();
        return false;
      }
      return !ownKeys(e);
    });
    const navigatorCopy = async () => {
      const s = x.getSelection();
      if (s) await copyText(s);
    };
    // NOVA decides what output may do. The clipboard is closed, titles come from the server and not from the program.
    x.parser.registerOscHandler(52, (data) => {
      const text = quiet ? null : clipboardText(data);
      const program = l?.info?.program ?? '';
      if (text) {
        if (clipboardPrograms.has(program)) void copyText(text).then((done) => done || setClip({ program, text }));
        else setClip({ program, text });
      }
      return true;
    });
    const told = steps.current = new Steps(() => (x.buffer.active.type === 'normal' ? x.registerMarker(0) : undefined));
    x.parser.registerOscHandler(MARK, (data) => {
      const m = readMark(data, l?.info?.word);
      if (m) told.add(m);
      return true;
    });
    for (const n of [0, 1, 2]) x.parser.registerOscHandler(n, () => true);
    x.onBell(() => !quiet && latest.current.onBell?.());
    x.onData((d) => {
      if (isReply(d) && (quiet || ((l?.info?.viewers ?? 1) > 1 && !el.contains(document.activeElement)))) return;
      const h = holding.current;
      if (h.ctrl || h.alt) {
        setHeld({ ctrl: false, alt: false });
        d = (h.alt ? '\x1b' : '') + (h.ctrl ? withControl(d) : d);
      }
      l?.type(d);
    });
    x.onBinary((d) => l?.type(Uint8Array.from(d, (c) => c.charCodeAt(0))));
    x.registerLinkProvider({
      provideLinks(y, done) {
        const b = x.buffer.active;
        const w = whole(b, y - 1);
        const info = l?.info;
        // On another machine, and in a container, the same path means another place.
        const here = !latest.current.stream && !info?.remote;
        const all = links(w.text).filter((q) => q.kind === 'web' || here);
        if (!all.length) return done(undefined);
        const folder = (b.type === 'normal' ? told.folderAt(w.first) : undefined) ?? info?.folder ?? '/';
        void check.current(folder, all).then((known) => done(all.flatMap((q) => {
          const k = known.get(q)!;
          if ((q.kind === 'path' && !k.path) || (q.kind === 'commit' && !k.commit)) return [];
          const at = spot(b, w, q.from, q.to);
          const end = at.col + at.length - 1;
          const target = q.kind === 'web' ? q.url : q.kind === 'port' ? say.current('link.port', { port: String(q.port) }) : q.kind === 'path' ? k.path! : q.id;
          return [{
            text: w.text.slice(q.from, q.to),
            range: { start: { x: at.col + 1, y: at.row + 1 }, end: { x: (end % x.cols) + 1, y: at.row + 1 + Math.floor(end / x.cols) } },
            // The real address is shown before anything opens.
            hover: () => { el.title = `${target}\n${say.current(isMac ? 'link.howMac' : 'link.how')}`; },
            leave: () => { el.title = ''; },
            activate: (e: MouseEvent) => {
              if (!e.ctrlKey && !e.metaKey && !matchMedia('(pointer: coarse)').matches) return;
              if (q.kind === 'web') window.open(q.url, '_blank', 'noopener,noreferrer');
              else follow.current(q, k.path, k.kind);
            },
          }];
        })));
      },
    });

    const begin = () => {
      if (over) return;
      x.open(el);
      x.textarea?.setAttribute('aria-label', say.current('screen.label', { name: latest.current.label }));
      const d = f.proposeDimensions();
      const size = d && d.cols > 1 && d.rows > 1 ? { cols: d.cols, rows: d.rows } : { cols: 80, rows: 24 };
      l = link.current = new ShellLink(id, size, latest.current.visible, {
        onOutput(b, old) {
          const r = round;
          // The mark changes when the screen reaches this place, not when the bytes arrive.
          if (old !== wasOld) {
            wasOld = old;
            x.write('', () => { quiet = old; });
          }
          x.write(b, () => { if (r === round) l?.drew(b.length); });
        },
        onPrepare: (b) => x.write(b),
        onReset() {
          round++;
          cut.current = false;
          x.write('', () => { x.reset(); told.clear(); });
        },
        onInfo(i) {
          if (i.cols > 1 && i.rows > 1 && (i.cols !== x.cols || i.rows !== x.rows)) x.resize(i.cols, i.rows);
          setInfo(i);
          latest.current.onInfo?.(i);
        },
        onSkipped: (n) => { cut.current = true; x.write(`\r\n\x1b[7m ${say.current('screen.skipped', { bytes: String(n) })} \x1b[0m\r\n`); },
        onLink: setOk,
        onGone(fault) {
          setGone(fault ?? toFault(null));
          latest.current.onGone?.();
        },
        onTaken: () => setTaken(true),
      }, { stream: latest.current.stream, take: latest.current.take || again > 0, fit: latest.current.fit });
      if (latest.current.active) x.focus();
    };
    let wasOld = false;
    const ready = document.fonts?.load(`14px ${fontOf(latest.current.look?.font).split(',')[0]}`) ?? Promise.resolve();
    void Promise.race([ready, new Promise((r) => setTimeout(r, 400))]).then(begin, begin);

    const refit = () => {
      if (!el.isConnected || el.clientWidth < 20 || el.clientHeight < 20) return;
      const d = f.proposeDimensions();
      if (d && d.cols > 1 && d.rows > 1) l?.resize(d.cols, d.rows);
    };
    let timer: ReturnType<typeof setTimeout> | undefined;
    const soon = () => {
      clearTimeout(timer);
      timer = setTimeout(refit, 60);
    };
    const size = new ResizeObserver(soon);
    size.observe(el);
    const colours = new MutationObserver(() => { x.options.theme = themeNow(latest.current.look?.colours); });
    colours.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    const reader = () => { x.options.screenReaderMode = readerMode.get(); };
    addEventListener(readerMode.event, reader);
    el.addEventListener('refit', soon);
    return () => {
      over = true;
      clearTimeout(timer);
      size.disconnect();
      colours.disconnect();
      removeEventListener(readerMode.event, reader);
      el.removeEventListener('refit', soon);
      l?.close();
      link.current = null;
      term.current = null;
      x.dispose();
    };
  }, [id, again]);
  useEffect(() => link.current?.fitTo(p.fit ?? ''), [p.fit, id, again]);

  const px = Math.round(((p.look?.size || prefs.fontSize) * look.textSize) / 100);
  useEffect(() => {
    const x = term.current;
    if (!x) return;
    x.options.fontSize = px;
    x.options.fontFamily = fontOf(p.look?.font);
    x.options.theme = themeNow(p.look?.colours);
    x.options.scrollback = p.look?.lines || prefs.lines || 10_000;
    box.current?.dispatchEvent(new Event('refit'));
  }, [px, id, again, p.look?.font, p.look?.colours, p.look?.lines, prefs.lines]);
  useEffect(() => {
    if (visible) box.current?.dispatchEvent(new Event('refit'));
    link.current?.show(visible);
  }, [visible, id]);
  useEffect(() => {
    if (active && visible && !document.querySelector('[role=dialog][data-state=open]')) term.current?.focus();
  }, [active, visible, id]);

  const onPaste = (e: ClipboardEvent) => {
    e.preventDefault();
    e.stopPropagation();
    const text = e.clipboardData.getData('text/plain');
    const picture = [...e.clipboardData.files].find((x) => x.type.startsWith('image/'));
    if (text || !picture || p.stream) return paste.current(text);
    void upload<{ path: string; insert: string }>('terminal.picture', { id, type: picture.type }, picture).then(
      (o) => {
        put(toInput(o.insert, term.current?.modes.bracketedPasteMode ?? false));
        notify({ text: t('paste.picture', { path: o.path }) });
      }, notifyFault);
  };

  const ended = info?.state === 'ended';
  const next = () => p.onNew({ folder: info?.folder });
  return (
    <div className="flex h-full min-h-0 flex-col bg-panel">
      {found && (
        <FindBar found={found} steps={!!steps.current?.kept().length} lines={p.look?.lines || prefs.lines} onSeek={seek} onStep={step} first={looking.current}
          onClose={() => { setFound(null); term.current?.clearSelection(); focus(); }} />
      )}
      <ContextMenu items={() => [
        { label: t('menu.copy'), keys: 'ctrl+shift+c', run: copy, ...(term.current?.hasSelection() ? {} : { disabledReason: t('menu.nothingSelected') }) },
        { label: t('menu.paste'), keys: 'ctrl+shift+v', run: fromClipboard },
        { label: t('menu.selectAll'), run: () => term.current?.selectAll() },
        'divider' as const,
        { label: t('menu.find'), keys: 'ctrl+shift+f', run: () => seek({}) },
        ...(steps.current?.last() ? [
          { label: t('menu.copyLast'), run: async () => { if (!(await copyText(handle.text('last')?.text ?? ''))) notify({ tone: 'warning', text: t('copy.failed') }); } },
          { label: t('menu.stepUp'), run: () => void step(-1) },
          { label: t('menu.stepDown'), run: () => void step(1) },
        ] : []),
        ...(term.current?.hasSelection() && !p.stream && !info?.remote ? [{ label: t('menu.openSelected'), run: openSelected }] : []),
        ...(p.menu ? ['divider' as const, ...p.menu()] : []),
      ]}>
        <div className="relative min-h-0 flex-1 overflow-hidden" data-keys="all" role="group" aria-label={label} {...drop.props} onPasteCapture={onPaste} onFocusCapture={() => p.onFocus?.()}
          onPointerUp={() => prefs.copyOnSelect && term.current?.hasSelection() && void copy()}
          onKeyDown={(e) => ended && e.key === 'Enter' && e.target === term.current?.textarea && next()}>
          <div ref={box} className={`nova-terminal absolute inset-1 ${p.fit === 'keep' ? 'overflow-auto' : ''}`} />
          <div className="absolute inset-x-2 bottom-2 z-10 flex flex-col gap-2 empty:hidden">
            {drop.over && <Bar text={drop.over} />}
            {gone && <Bar text={gone.code === 'NOT-FOUND' ? t('end.gone') : gone.message}>{gone.code === 'TRM-09-ELSEWHERE'
              ? <Button small variant="primary" onClick={() => void wish('terminal.elevate.continue', { id }).then(() => { setGone(null); setAgain((n) => n + 1); }, notifyFault)}>{t('link.elsewhere')}</Button>
              : <Button small variant="primary" onClick={() => p.onNew({})}>{t('end.new')}</Button>}<Button small onClick={p.onClose}>{t('end.close')}</Button></Bar>}
            {taken && <Bar text={t('link.taken')}><Button small variant="primary" onClick={() => { setTaken(false); setAgain((n) => n + 1); }}>{t('link.takeBack')}</Button><Button small onClick={p.onClose}>{t('end.close')}</Button></Bar>}
            {!gone && !taken && !ok && <Late><Bar text={t('link.lost')} /></Late>}
            {ended && (
              <Bar text={endText(t, info)}>
                {info.reason === 'start' && <Button small onClick={() => p.onNew({ folder: info.folder, plain: true })}>{t('end.plain')}</Button>}
                <Button small variant="primary" onClick={next}>{t('end.newHere')}</Button>
                <Button small onClick={p.onClose}>{t('end.close')}</Button>
              </Bar>
            )}
            {clip && (
              <Bar text={t('clip.ask', { program: clip.program || t('clip.someone') })} more={<Code>{clip.text.length > 160 ? `${clip.text.slice(0, 160)}…` : clip.text}</Code>}>
                <Button small onClick={() => { void copyText(clip.text); setClip(null); focus(); }}>{t('clip.once')}</Button>
                {clip.program && <Button small onClick={() => { clipboardPrograms.set([...clipboardPrograms.list(), clip.program]); void copyText(clip.text); setClip(null); focus(); }}>{t('clip.always', { program: clip.program })}</Button>}
                <Button small variant="primary" onClick={() => { setClip(null); focus(); }}>{t('clip.no')}</Button>
              </Bar>
            )}
            {queue && (
              <Bar text={t('paste.next', { count: queue.length })} more={<Code>{queue[0] || ' '}</Code>}>
                <Button small variant="primary" autoFocus onClick={() => { put(`${toInput(queue[0]!, false)}\r`); setQueue(queue.length > 1 ? queue.slice(1) : null); if (queue.length === 1) focus(); }}>{t('paste.runLine')}</Button>
                <Button small onClick={() => { setQueue(null); focus(); }}>{t('paste.stop')}</Button>
              </Bar>
            )}
          </div>
        </div>
      </ContextMenu>
      {p.keyBar && !ended && (
        <KeyBar held={held} onHeld={setHeld} onPaste={() => void fromClipboard()} onKey={(k) => {
          const app = term.current?.modes.applicationCursorKeysMode;
          const s = arrows[k] ? `\x1b${app ? 'O' : '['}${arrows[k]}` : k === 'pageup' ? '\x1b[5~' : k === 'pagedown' ? '\x1b[6~' : k;
          put(held.ctrl || held.alt ? (held.alt ? '\x1b' : '') + (held.ctrl ? withControl(s) : s) : s);
          setHeld({ ctrl: false, alt: false });
        }} />
      )}
      {asking && (
        <PasteDialog ask={asking} onClose={() => { setAsking(null); setTimeout(focus); }}
          onLines={(l) => { setAsking(null); setQueue(l); }}
          onPaste={(text) => { put(toInput(text, term.current?.modes.bracketedPasteMode ?? false) + (asking.enter ? '\r' : '')); setAsking(null); setTimeout(focus); }} />
      )}
    </div>
  );
}

function Bar({ text, more, children }: { text: string; more?: ReactNode; children?: ReactNode }) {
  return (
    <div role="status" className="ml-auto flex max-w-full flex-wrap items-center gap-2 rounded-md border border-line bg-raised px-3 py-2 shadow-layer">
      <span className="min-w-0 [overflow-wrap:anywhere]">{text}</span>
      {more}
      {children && <span className="flex flex-wrap gap-2">{children}</span>}
    </div>
  );
}
/** Short breaks are not worth a message. */
function Late({ children }: { children: ReactNode }) {
  const [on, set] = useState(false);
  useEffect(() => {
    const x = setTimeout(() => set(true), 1000);
    return () => clearTimeout(x);
  }, []);
  return on ? children : null;
}

export function endText(t: ReturnType<typeof useT>, i: ShellInfo): string {
  const at = i.endedAt ? new Date(i.endedAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) : '';
  const known = ['person', 'closed', 'idle', 'memory', 'start', 'stopped', 'restart', 'vanished', 'container', 'time', 'rights'];
  if (i.reason && known.includes(i.reason)) return t(`end.${i.reason}`, { time: at });
  if (i.signal) return t('end.signal', { signal: i.signal });
  return i.exitCode ? t('end.code', { code: i.exitCode }) : t('end.exit');
}
