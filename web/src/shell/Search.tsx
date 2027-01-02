import { AppWindow, ArrowLeft, Bell, BookOpen, Box, ChevronRight, File, Folder, FolderKanban, Hammer, Keyboard, Layers, LogOut, RotateCcw, Search as SearchIcon, Server, Settings, SlidersHorizontal, X, type LucideIcon } from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { tr } from '@/i18n';
import { canOpenObject, openObject } from '@/sdk/apps.ts';
import { useWish } from '@/sdk/cache.ts';
import { copyText } from '@/sdk/files.ts';
import { can } from '@/sdk/me.ts';
import { notify } from '@/sdk/notices.ts';
import { signOut } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import type { ObjectRef } from '@/sdk/streams.ts';
import { notifyFault } from '@/sdk/action.ts';
import { cx, useCore } from '@/ui/base.ts';
import { Dialog, LinkButton, Segmented } from '@/ui';
import { addPin, closeAll, desk, focusWin, frontOf, lastClosed, openWindow, reopen, winTitle } from './desk.ts';
import { keysOpen, lookOpen, panel, searchOpen, spacesOpen } from './panels.ts';
import { earlierOpen } from './persist.ts';
import { goSpace, spaceName } from './spaces.ts';
import { near, score } from './match.ts';
import { allowedApps, appTitle } from './registry.ts';
import { serverDialog } from './ServerMark.tsx';

interface More {
  label: string;
  run: () => unknown;
}
interface Item {
  id: string;
  kind: string;
  title: string;
  words?: string;
  place?: string;
  state?: string;
  icon: LucideIcon;
  run: () => unknown;
  more?: More[];
}
/** See docs/web-server-shapes.md. */
interface Found {
  results: { kind: string; id: string; name: string; place?: string; state?: string; project?: string }[];
  rebuilding?: boolean;
  suggestion?: string;
}
const kindIcons: Record<string, LucideIcon> = { file: File, folder: Folder, project: FolderKanban, container: Box, stack: Box, service: Settings, setting: SlidersHorizontal, article: BookOpen };

function useLocal(): Item[] {
  const c = useCore();
  const d = useStore(desk);
  return useMemo(() => {
    const copy = (name: string): More => ({ label: c('app.copyName'), run: () => copyText(name) });
    const apps = allowedApps().flatMap((a): Item[] => {
      const title = appTitle(a);
      return [
        { id: `app:${a.id}`, kind: 'app', title, icon: a.icon, run: () => openWindow(a.id), more: [{ label: c('app.open'), run: () => openWindow(a.id) }, { label: c('app.openNew'), run: () => openWindow(a.id, undefined, { newWindow: true }) }, { label: c('app.pin'), run: () => addPin({ app: a.id }) }, copy(title)] },
        ...(a.commands ?? []).filter((x) => can(x.permission)).map((x): Item => ({ id: `cmd:${a.id}:${x.id}`, kind: 'action', title: tr(a.id, x.title), words: x.keywords ? tr(a.id, x.keywords) : '', place: title, icon: x.icon ?? a.icon, run: () => (x.run ? x.run() : openWindow(a.id, x.params)) })),
      ];
    });
    const own = (id: string, title: string, words: string, icon: LucideIcon, run: () => unknown): Item => ({ id: `cmd:desktop:${id}`, kind: 'action', title, words, place: c('search.kinds.desktop'), icon, run });
    return [
      ...d.windows.toReversed().map((w): Item => ({ id: `win:${w.id}`, kind: 'window', title: winTitle(w), icon: AppWindow, run: () => focusWin(w.id) })),
      ...apps,
      ...(d.spaces.length > 1 ? d.spaces.filter((s) => s.id !== d.space).map((s) => own(`space:${s.id}`, tr('shell', 'spaces.go', { name: spaceName(d, s) }), tr('shell', 'spaces.words'), Layers, () => goSpace(s.id))) : []),
      own('spaces', tr('shell', 'spaces.title'), tr('shell', 'spaces.words'), Layers, () => spacesOpen.set(true)),
      own('quick', tr('shell', 'quick.title'), tr('shell', 'quick.words'), SlidersHorizontal, () => panel.set('quick')),
      own('earlier', tr('shell', 'earlier.menu'), tr('shell', 'earlier.words'), RotateCcw, () => earlierOpen.set(true)),
      own('look', c('me.settings'), c('cmd.words.settings'), SlidersHorizontal, () => lookOpen.set(true)),
      own('server', c('server.title'), c('cmd.words.server'), Server, () => serverDialog.set(true)),
      own('keys', c('me.shortcuts'), c('cmd.words.shortcuts'), Keyboard, () => keysOpen.set(true)),
      own('jobs', c('jobs.title'), c('cmd.words.jobs'), Hammer, () => panel.set('jobs')),
      own('notes', c('notes.title'), c('cmd.words.notes'), Bell, () => panel.set('notifications')),
      ...(lastClosed() ? [own('reopen', c('cmd.reopen'), c('cmd.words.reopen'), RotateCcw, reopen)] : []),
      ...(d.windows.length > 1 ? [own('closeAll', c('cmd.closeAll'), '', X, () => closeAll())] : []),
      own('signOut', c('me.signOut'), c('cmd.words.signOut'), LogOut, () => signOut().catch(notifyFault)),
    ];
  }, [c, d]);
}

export function Search() {
  const c = useCore();
  const open = useStore(searchOpen);
  return <Dialog open={!!open} onClose={() => searchOpen.set(false)} title={open === 'windows' ? c('search.windows') : c('search.title')}>{open && <Box1 mode={open} />}</Dialog>;
}

function Box1({ mode }: { mode: 'all' | 'windows' }) {
  const c = useCore();
  const id = useId();
  const local = useLocal();
  const recent = useStore(desk, (d) => d.recent);
  const project = useStore(desk, (d) => frontOf(d)?.params['project']);
  const [scope, setScope] = useState<'project' | 'server'>('project');
  const [text, setText] = useState('');
  const [asked, setAsked] = useState('');
  const [active, setActive] = useState(0);
  const [more, setMore] = useState<Item | null>(null);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const t = setTimeout(() => setAsked(text.trim()), 60);
    return () => clearTimeout(t);
  }, [text]);
  // Never deferred: Enter must run what belongs to the text that is there now.
  const actionsOnly = text.trimStart().startsWith('>');
  const words = text.replace(/^\s*>/, '').trim();
  const wanted = mode === 'all' && !actionsOnly && asked.length > 1 && !asked.startsWith('>');
  const found = useWish<Found>('search.query', { text: asked, limit: 40, ...(typeof project === 'string' && scope === 'project' ? { project } : {}) }, { enabled: wanted, keep: true });

  const choose = (i: Item) => {
    searchOpen.set(false);
    if (!i.id.startsWith('win:')) desk.set((d) => ({ ...d, recent: [i.id, ...d.recent.filter((x) => x !== i.id)].slice(0, 12) }));
    // The dialog gives the keyboard back first, then the new window may take it.
    setTimeout(() => void i.run(), 0);
  };
  const list = useMemo((): Item[] => {
    if (mode === 'windows') return local.filter((i) => i.kind === 'window' && (!words || score(words, i.title) > 0));
    if (!words) {
      const known = recent.flatMap((r) => local.filter((i) => i.id === r)).slice(0, 6);
      const rest = local.filter((i) => (actionsOnly ? i.kind === 'action' : i.kind === 'app') && !known.includes(i));
      return [...(actionsOnly ? known.filter((i) => i.kind === 'action') : known), ...rest].slice(0, actionsOnly ? 100 : 12);
    }
    const mine = local
      .filter((i) => !actionsOnly || i.kind === 'action')
      .map((i) => ({ i, s: Math.max(score(words, i.title), score(words, i.words ?? '') * 0.7, score(words, `${i.place ?? ''} ${i.title}`) * 0.6) + (recent.includes(i.id) ? 0.1 : 0) }))
      .filter((x) => x.s > 0.1).sort((a, b) => b.s - a.s);
    const objects = (wanted && found.data ? found.data.results : []).map((r): { i: Item; s: number } => {
      const ref: ObjectRef = { kind: r.kind, id: r.id, name: r.name, project: r.project };
      const run = () => {
        if (!canOpenObject(ref)) return notify({ tone: 'warning', text: c('search.noApp', { name: r.name }) });
        openObject(ref);
      };
      return {
        i: { id: `${r.kind}:${r.id}`, kind: r.kind, title: r.name, place: r.place, state: r.state, icon: kindIcons[r.kind] ?? File, run, more: [{ label: c('app.open'), run }, { label: c('app.openNew'), run: () => openObject(ref, { newWindow: true }) }, { label: c('app.copyName'), run: () => copyText(r.name) }] },
        s: score(words, r.name) * 0.95 || 0.3,
      };
    });
    return [...mine, ...objects].sort((a, b) => b.s - a.s).map((x) => x.i).slice(0, 50);
  }, [mode, local, words, actionsOnly, recent, wanted, found.data, c]);

  const options: { key: string; run: () => void }[] = more ? more.more!.map((m) => ({ key: m.label, run: () => choose({ ...more, run: m.run }) })) : list.map((i) => ({ key: i.id, run: () => choose(i) }));
  const at = Math.min(active, options.length - 1);
  useEffect(() => {
    document.getElementById(`${id}-${at}`)?.scrollIntoView?.({ block: 'nearest' });
  }, [at, id]);
  const pending = wanted && (found.loading || found.refreshing || asked !== text.trim());
  const guess = !options.length && words ? (found.data?.suggestion ?? near(words, local.map((i) => i.title))) : undefined;
  return (
    <div className="-mx-6 -mt-2 -mb-6">
      <div className="px-6">
        <div className="flex items-center gap-2 border-b-2 border-accent">
          <SearchIcon size={18} aria-hidden className="text-soft" />
          <input ref={input} autoFocus role="combobox" aria-expanded="true" aria-controls={`${id}-list`} aria-activedescendant={at >= 0 ? `${id}-${at}` : undefined} aria-label={c('search.input')} aria-describedby={`${id}-help`} placeholder={c('search.input')}
            value={text} autoComplete="off" spellCheck={false} enterKeyHint="go" className="h-11 min-w-0 flex-1 bg-transparent text-read outline-none placeholder:text-soft"
            onChange={(e) => { setText(e.target.value); setActive(0); setMore(null); }}
            onKeyDown={(e) => {
              if (e.nativeEvent.isComposing) return;
              const end = input.current!.selectionStart === text.length;
              if (e.key === 'ArrowDown' || e.key === 'ArrowUp') setActive((at + (e.key === 'ArrowDown' ? 1 : -1) + options.length) % Math.max(1, options.length));
              else if (e.key === 'Enter') options[at]?.run();
              else if (e.key === 'ArrowRight' && !more && end && list[at]?.more) { setMore(list[at]); setActive(0); }
              else if (more && (e.key === 'ArrowLeft' || e.key === 'Escape')) { setMore(null); setActive(0); e.stopPropagation(); e.nativeEvent.stopImmediatePropagation(); }
              else return;
              e.preventDefault();
            }} />
        </div>
        {typeof project === 'string' && mode === 'all' && <div className="pt-2"><Segmented label={c('search.scope')} value={scope} onChange={setScope} options={[{ value: 'project', label: c('search.project') }, { value: 'server', label: c('search.server') }]} /></div>}
      </div>
      <p role="status" className="sr-only">{pending ? '' : c('search.count', { count: options.length })}</p>
      {found.data?.rebuilding && wanted && <p className="px-6 pt-2 text-small text-warning">{c('search.rebuilding')}</p>}
      {/* A server without this action yet is not a problem worth a message. */}
      {found.fault && wanted && !['NOT-FOUND', 'UNKNOWN-ACTION'].includes(found.fault.code) && <p className="px-6 pt-2 text-small text-warning">{c('search.failed')}</p>}
      {more && <p className="flex items-center gap-1 px-6 pt-3 text-small text-soft"><LinkButton onClick={() => setMore(null)}><ArrowLeft size={14} aria-hidden className="mr-1 inline" />{c('search.back')}</LinkButton> {c('search.more', { name: more.title })}</p>}
      <ul role="listbox" id={`${id}-list`} aria-label={more ? c('search.more', { name: more.title }) : words ? c('search.results') : c('search.recent')} className="max-h-[50dvh] min-h-24 overflow-y-auto p-2">
        {more
          ? more.more!.map((m, i) => <li key={m.label} id={`${id}-${i}`} role="option" aria-selected={i === at} onClick={options[i]!.run} onPointerMove={() => setActive(i)} className={cx('flex min-h-10 items-center rounded-md px-4 touch:min-h-12', i === at && 'bg-tint')}>{m.label}</li>)
          : list.map((x, i) => (
              <li key={x.id} id={`${id}-${i}`} role="option" aria-selected={i === at} onClick={options[i]!.run} onPointerMove={() => setActive(i)} className={cx('flex min-h-10 items-center gap-3 rounded-md px-4 touch:min-h-12', i === at && 'bg-tint')}>
                <x.icon size={18} aria-hidden className="text-soft" />
                <span className="min-w-0 flex-1"><span className="block truncate">{x.title}</span>{x.place && <span className="block truncate text-small text-soft">{x.place}</span>}</span>
                {x.state && <span className="text-small text-soft">{x.state}</span>}
                <span className="shrink-0 text-small text-soft">{c.has(`search.kinds.${x.kind}`) ? c(`search.kinds.${x.kind}`) : x.kind}</span>
                {x.more && <ChevronRight size={15} aria-hidden className={i === at ? 'text-soft' : 'invisible'} onClick={(e) => { e.stopPropagation(); setMore(x); setActive(0); input.current?.focus(); }} />}
              </li>
            ))}
      </ul>
      {!options.length && !pending && (
        <div className="-mt-20 px-6 pb-6 text-center">
          <p className="font-semibold">{mode === 'windows' && !words ? c('search.noWindows') : c('search.nothing', { text: words })}</p>
          {guess ? <LinkButton onClick={() => { setText(guess); input.current?.focus(); }}>{c('search.suggest', { text: guess })}</LinkButton> : words && <p className="text-soft">{c('search.nothingBody')}</p>}
        </div>
      )}
      <p id={`${id}-help`} className="border-t border-line px-6 py-2 text-small text-soft max-sm:sr-only">{c('search.help')}</p>
    </div>
  );
}
