import { BookOpen, ChevronRight, X } from 'lucide-react';
import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react';
import { tr } from '@/i18n';
import { explained, help, openHelp, setHowMuch, useHowMuchOf, type HowMuch } from '@/sdk/help.ts';
import { can } from '@/sdk/me.ts';
import { notify } from '@/sdk/notices.ts';
import { useStore } from '@/sdk/store.ts';
import { useCore } from '@/ui/base.ts';
import { Button, IconButton, Menu, type MenuItem } from '@/ui';
import { explanationOf, follow, markOf, type Explanation } from './explain.ts';
import { allowedApp, knownApp } from './registry.ts';
import { useShell } from './texts.ts';

/** Opens or closes the explanation of a window. Without one, the search of the manual opens (HLP-02-E1). */
export function explain(win: { id: string; app: string }): void {
  if (explained.get() === win.id) return explained.set(null);
  if (explanationOf(win.app)) return explained.set(win.id);
  notify({ key: 'explain', text: tr('shell', 'explain.none'), body: tr('shell', 'explain.noneNext') });
  openHelp({ search: '', from: win.app });
}

const allowed = (to: string): boolean => {
  const [app = '', command] = to.slice(to.indexOf(':') + 1).split('/');
  if (to.startsWith('article:')) return true;
  return !!allowedApp(app) && (command === undefined || can(knownApp(app)?.commands?.find((c) => c.id === command)?.permission));
};

/** Numbers at the parts of a window, and a list that says what they are for (HLP-02). */
export function ExplainLayer({ id, app, body }: { id: string; app: string; body: RefObject<HTMLDivElement | null> }) {
  const open = useStore(explained, (x) => x === id);
  const e = open ? explanationOf(app) : null;
  return e ? <Layer key={id} app={app} e={e} body={body} /> : null;
}

function Layer({ app, e, body }: { app: string; e: Explanation; body: RefObject<HTMLDivElement | null> }) {
  const t = useShell();
  const c = useCore();
  const panel = useRef<HTMLDivElement>(null);
  const [at, setAt] = useState<Record<string, { x: number; y: number }>>({});
  useLayoutEffect(() => {
    const root = body.current;
    if (!root) return;
    const look = () => {
      const o = root.getBoundingClientRect();
      setAt(Object.fromEntries(e.parts.flatMap((p) => {
        const r = markOf(root, app, p.at)?.getBoundingClientRect();
        if (!r || r.top < o.top - 1 || r.bottom > o.bottom + 1 || r.left < o.left - 1 || r.left > o.right) return [];
        return [[p.at, { x: Math.max(0, r.left - o.left - 6), y: Math.max(0, r.top - o.top - 6) }] as const];
      })));
    };
    look();
    const o = new ResizeObserver(look);
    o.observe(root);
    return () => o.disconnect();
  }, [app, e, body]);
  useEffect(() => {
    const before = document.activeElement as HTMLElement | null;
    panel.current?.focus({ preventScroll: true });
    const away = (x: PointerEvent) => {
      if (!(x.target as Element).closest?.('[data-explanation], [data-explains]')) explained.set(null);
    };
    addEventListener('pointerdown', away, true);
    return () => {
      removeEventListener('pointerdown', away, true);
      if (!document.activeElement || document.activeElement === document.body) before?.focus({ preventScroll: true });
    };
  }, []);
  // What can be seen now comes first and has a number; the rest stands on other pages of this window.
  // Numbers follow the eye: line by line, from the left.
  const line = (p: { at: string }) => Math.round(at[p.at]!.y / 24);
  const seen = e.parts.filter((p) => at[p.at]).sort((a, b) => line(a) - line(b) || at[a.at]!.x - at[b.at]!.x);
  const rest = e.parts.filter((p) => !at[p.at]);
  const go = (to: string) => { explained.set(null); follow(to); };
  return (
    <>
      <div aria-hidden className="pointer-events-none absolute inset-0 z-10 overflow-hidden">
        {seen.map((p, i) => <span key={p.at} className="absolute flex size-5 items-center justify-center rounded-full bg-accent text-small font-semibold text-on-accent shadow-layer" style={{ left: at[p.at]!.x, top: at[p.at]!.y }}>{i + 1}</span>)}
      </div>
      <div ref={panel} data-explanation="" role="dialog" aria-label={t('explain.title', { app: tr(app, 'app.title') })} tabIndex={-1}
        onKeyDown={(x) => { if (x.key === 'Escape') { x.stopPropagation(); explained.set(null); } }}
        className="rise absolute right-2 bottom-2 z-11 flex max-h-[calc(100%-1rem)] w-88 max-w-[calc(100%-1rem)] flex-col rounded-md border border-line bg-raised shadow-layer outline-none">
        <div className="flex items-start gap-2 p-3 pb-0"><p className="min-w-0 flex-1 font-semibold">{e.intro}</p><IconButton small plain icon={X} label={c('close')} onClick={() => explained.set(null)} /></div>
        <div className="min-h-0 overflow-y-auto p-3 pt-2" tabIndex={0} role="group" aria-label={t('explain.parts')}>
          <ol className="flex flex-col gap-2">
            {[...seen, ...rest].map((p, i) => (
              <li key={p.at} className="flex gap-2">
                {/* Without a number the part is on another page of the window. */}
                <span aria-hidden className={`mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full text-small font-semibold ${i < seen.length ? 'bg-accent text-on-accent' : 'border border-line text-soft'}`}>{i < seen.length ? i + 1 : '–'}</span>
                <p className="min-w-0"><b>{tr(app, p.at)}</b>: {p.text}</p>
              </li>
            ))}
          </ol>
          {!!e.words?.length && <dl className="mt-3 border-t border-line pt-2">{e.words.map((w) => <div key={w.word} className="mb-1"><dt className="inline font-semibold">{w.word}</dt>: <dd className="inline">{w.text}</dd></div>)}</dl>}
          <p className="mt-3 border-t border-line pt-2 font-semibold">{t('explain.tasks')}</p>
          <ul>{e.tasks.filter((x) => allowed(x.to)).map((x) => <li key={x.to + x.text}><button type="button" onClick={() => go(x.to)} className="flex min-h-8 w-full items-center gap-1 rounded-sm px-1 text-start text-accent hover:bg-hover touch:min-h-11"><ChevronRight size={15} aria-hidden className="shrink-0" />{x.text}</button></li>)}</ul>
          <Button small icon={BookOpen} className="mt-2" onClick={() => go(`article:${e.article}`)}>{t('explain.complete')}</Button>
        </div>
      </div>
    </>
  );
}

/** How much a window shows, in words: two people on the phone can compare it (HLP-07). */
export function ViewLine({ app, round }: { app: string; round: boolean }) {
  const c = useCore();
  const h = useStore(help);
  const now = useHowMuchOf(app);
  if (!h) return null;

  const own = h.windows[app];
  const items = (['calm', 'normal', 'complete'] as HowMuch[]).map((v): MenuItem => ({ label: c(`help.view.${v}`), checked: now === v, run: () => setHowMuch(app, v) }));
  return (
    <div className={`flex h-6 shrink-0 items-center border-t border-line bg-panel px-1 text-small text-soft touch:h-9 ${round ? 'rounded-b-lg' : ''}`}>
      <Menu side="top" label={c('help.view.title')} items={[...items, ...(own ? ['divider' as const, { label: c('help.view.all'), run: () => setHowMuch(app, '') }] : [])]}
        trigger={<button type="button" className="h-full rounded-sm px-2 hover:bg-hover hover:text-ink">{c('help.view.line', { view: c(`help.view.${now}`) })}</button>} />
    </div>
  );
}
