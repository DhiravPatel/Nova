import { ExternalLink, RefreshCw, X } from 'lucide-react';
import { createElement, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { useT } from '@/i18n';
import { downloadUrl, openApp, useCan, wish } from '@/sdk';
import { Button, Empty, IconButton, Notice } from '@/ui';
import type { Engine } from './engine.ts';
import { cells, markdown, safeLink } from './markdown.tsx';
import { baseName, folderOf, shown, type FileInfo } from './types.ts';

export type Kind = 'text' | 'table' | 'page' | 'drawing' | 'picture';
const ends: Record<string, Kind> = { md: 'text', markdown: 'text', csv: 'table', tsv: 'table', html: 'page', htm: 'page', svg: 'drawing', png: 'picture', jpg: 'picture', jpeg: 'picture', gif: 'picture', webp: 'picture', avif: 'picture' };
const end = (p: string) => p.slice(p.lastIndexOf('.') + 1).toLowerCase();
export const kindOf = (path: string): Kind | null => ends[end(path)] ?? null;

/** Above this size the result follows only after saving. */
const LARGE = 200_000;
const names = ['panel', 'raised', 'sunken', 'line', 'ink', 'soft', 'accent', 'tint'];
const css = `
html{background:var(--panel);color:var(--ink);font:15px/1.6 system-ui,sans-serif}body{margin:0;padding:16px 20px 60px;max-width:52rem;overflow-wrap:anywhere}
a{color:var(--accent)}img{max-width:100%;height:auto}pre,code,kbd{font-family:ui-monospace,monospace;font-size:.9em}code,kbd{background:var(--sunken);padding:.1em .3em;border-radius:3px}pre{background:var(--sunken);border:1px solid var(--line);border-radius:6px;padding:12px;overflow:auto}pre code{padding:0;background:none}
h1,h2{border-bottom:1px solid var(--line);padding-bottom:.25em}blockquote{margin:0;padding:0 1em;border-inline-start:4px solid var(--line);color:var(--soft)}hr{border:0;border-top:1px solid var(--line)}
table{border-collapse:collapse;display:block;overflow:auto}th,td{border:1px solid var(--line);padding:4px 10px;text-align:start;vertical-align:top}th{background:var(--sunken)}input{margin:0 .4em 0 0}.away{border:1px dashed var(--line);color:var(--soft);padding:.1em .4em;border-radius:3px}`;
const colours = () => { const s = getComputedStyle(document.documentElement); return `:root{${names.map((n) => `--${n}:${s.getPropertyValue(`--${n}`) || 'inherit'}`).join(';')}}`; };

/** A path as it is written in a document, as a path of the server. */
export function resolve(doc: string, root: string | null, to: string): string | null {
  let path = to.replace(/[?#].*$/, '');
  try { path = decodeURIComponent(path); } catch { /* It is a name with a percent sign. */ }
  if (!path) return null;
  const out: string[] = [];
  for (const p of `${path.startsWith('/') ? (root ?? '') : folderOf(doc)}/${path}`.split('/')) {
    if (p === '..') out.pop();
    else if (p && p !== '.') out.push(p);
  }
  return `/${out.join('/')}`;
}

/** An empty page of its own. The sandbox forbids scripts; what is drawn in it comes from here and never as HTML. */
function Frame({ title, onPage, children }: { title: string; onPage: (d: Document | null) => void; children: ReactNode }) {
  const [page, setPage] = useState<Document | null>(null);
  const [look, setLook] = useState(colours);
  useEffect(() => {
    const o = new MutationObserver(() => setLook(colours()));
    o.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    return () => o.disconnect();
  }, []);
  const el = useRef<HTMLIFrameElement>(null);
  const ready = useCallback(() => { const d = el.current?.contentDocument ?? null; setPage(d); onPage(d); }, [onPage]);
  useEffect(() => { if (el.current?.contentDocument?.readyState === 'complete') ready(); }, [ready]);
  return (
    <>
      <iframe ref={el} title={title} sandbox="allow-same-origin" onLoad={ready} className="size-full border-0 bg-panel" />
      {page?.head && createPortal(createElement('style', null, look + css), page.head)}
      {page?.body && createPortal(children, page.body)}
    </>
  );
}

const UPDATE = 'nova.editor.preview-update';
/** The document beside its source (EDT-14). */
export function PreviewPanel({ engine, path, file, root, inProject, watch, onOpen, onClose }: {
  engine: Engine; path: string; file?: FileInfo; root: string | null; inProject: boolean;
  /** Calls with the name of every text that changes. */
  watch: (fn: (key: string) => void) => () => void;
  onOpen: (path: string) => void; onClose: () => void;
}) {
  const t = useT('edt');
  const kind = kindOf(path);
  const mayPreview = useCan('previews.open');
  const [onSave, setOnSave] = useState(() => { try { return localStorage.getItem(UPDATE) === 'save'; } catch { return false; } });
  const has = engine.has(path);
  const [text, setText] = useState(() => (has ? engine.text(path) : ''));
  const version = file?.version;
  const late = onSave || text.length > LARGE;
  useEffect(() => { if (has) setText(engine.text(path)); }, [engine, path, has, version]);
  useEffect(() => {
    if (late) return;
    let wait: ReturnType<typeof setTimeout> | undefined;
    const off = watch((key) => {
      if (key !== path) return;
      clearTimeout(wait);
      wait = setTimeout(() => setText(engine.text(path)), 80);
    });
    return () => { clearTimeout(wait); off(); };
  }, [late, watch, engine, path]);

  const [loaded, setLoaded] = useState<Record<string, string>>({});
  const [allowed, setAllowed] = useState(false);
  const load = useCallback((urls: string[]) => {
    for (const url of urls.slice(0, 30)) void wish<{ type: string; data: string }>('editor.picture', { url }).then((p) => setLoaded((o) => ({ ...o, [url]: `data:${p.type};base64,${p.data}` })), () => setLoaded((o) => ({ ...o, [url]: '' })));
  }, []);
  /** Drawings of the project are read as text and shown as a picture, in which nothing is run. */
  const own = useRef(new Map<string, string>());
  useEffect(() => { const m = own.current; return () => m.forEach((u) => { if (u) URL.revokeObjectURL(u); }); }, []);

  const [page, setPage] = useState<Document | null>(null);
  const go = useCallback((to: string) => {
    if (to.startsWith('#')) {
      let id = to.slice(1);
      try { id = decodeURIComponent(id); } catch { /* as it is */ }
      return page?.getElementById(id)?.scrollIntoView();
    }
    if (/^(https?|mailto):/i.test(to)) return void window.open(to, '_blank', 'noopener,noreferrer');
    const p = resolve(path, root, to);
    if (p) onOpen(p);
  }, [page, path, root, onOpen]);
  const { body, outside } = useMemo(() => {
    const far = new Set<string>();
    const picture = (src: string): string | null => {
      if (/^\/\/|^https?:/i.test(src)) {
        const url = src.startsWith('//') ? `https:${src}` : src;
        if (!(url in loaded)) far.add(url);
        return loaded[url] || null;
      }
      if (/^data:image\/(png|jpe?g|gif|webp|avif);/i.test(src)) return src;
      const p = safeLink(src) && !/^mailto:/i.test(src) ? resolve(path, root, src) : null;
      if (!p) return null;
      if (kindOf(p) !== 'drawing') return downloadUrl('files.view', { path: p });
      const u = own.current.get(p);
      if (u === undefined) {
        own.current.set(p, '');
        void wish<FileInfo>('editor.open', { path: p }).then((f) => { own.current.set(p, URL.createObjectURL(new Blob([f.text ?? ''], { type: 'image/svg+xml' }))); setLoaded((o) => ({ ...o })); }, () => {});
      }
      return u || null;
    };
    if (kind === 'text') return { body: markdown(text, { picture, link: go, blocked: (src) => t('preview.picture', { name: shown(src.slice(0, 80)) }) }), outside: [...far] };
    if (kind === 'table') {
      const c = cells(text);
      const row = (r: string[], n: number, cell: string) => createElement('tr', { key: n, 'data-line': n + 1 }, r.map((x, i) => createElement(cell, { key: i }, shown(x))));
      return { body: createElement('table', null, createElement('thead', null, c.rows.slice(0, 1).map((r) => row(r, 0, 'th'))), createElement('tbody', null, c.rows.slice(1).map((r, i) => row(r, i + 1, 'td')))), outside: [] };
    }
    if (kind === 'page') {
      const d = new DOMParser().parseFromString(text, 'text/html');
      for (const i of d.querySelectorAll('img')) {
        const u = picture(i.getAttribute('src') ?? '');
        i.removeAttribute('srcset');
        // This frame has no origin, so pictures of the server cannot be asked for with the session.
        if (u?.startsWith('data:')) i.setAttribute('src', u);
        else i.removeAttribute('src');
      }
      return { body: `<!doctype html>${d.documentElement.outerHTML}`, outside: [...far] };
    }
    return { body: null, outside: [] };
  }, [kind, text, loaded, path, root, go, t]);
  useEffect(() => { if (allowed && outside.length) load(outside); }, [allowed, outside, load]);

  // Both sides stay at the same paragraph. Whoever was moved by the other does not answer.
  const quiet = useRef(0);
  useEffect(() => {
    if (!page || (kind !== 'text' && kind !== 'table')) return;
    const view = page.defaultView;
    const blocks = () => [...page.querySelectorAll<HTMLElement>('[data-line]')].map((e) => ({ line: Number(e.dataset['line']), top: e.getBoundingClientRect().top + (view?.scrollY ?? 0) }));
    const follow = (line: number) => {
      if (Date.now() < quiet.current) return;
      const l = blocks();
      const i = l.findLastIndex((b) => b.line <= line);
      const [a, b] = [l[i], l[i + 1]];
      quiet.current = Date.now() + 150;
      view?.scrollTo(0, !a || line <= 1 ? 0 : a.top + (b && b.line > a.line ? ((line - a.line) / (b.line - a.line)) * (b.top - a.top) : 0) - 8);
    };
    const lead = () => {
      if (Date.now() < quiet.current) return;
      const y = (view?.scrollY ?? 0) + 10;
      const a = blocks().findLast((b) => b.top <= y);
      quiet.current = Date.now() + 150;
      engine.scrollTo(a?.line ?? 1);
    };
    engine.onScroll = follow;
    page.addEventListener('scroll', lead);
    return () => { engine.onScroll = () => {}; page.removeEventListener('scroll', lead); };
  }, [page, engine, kind]);

  const [drawing, setDrawing] = useState('');
  useEffect(() => {
    if (kind !== 'drawing') return;
    const u = URL.createObjectURL(new Blob([text], { type: 'image/svg+xml' }));
    setDrawing(u);
    return () => URL.revokeObjectURL(u);
  }, [kind, text]);
  const [broken, setBroken] = useState(false);
  const src = kind === 'drawing' ? drawing : kind === 'picture' ? `${downloadUrl('files.view', { path })}&v=${encodeURIComponent(version ?? '')}` : '';
  useEffect(() => setBroken(false), [src]);
  const name = t('preview.of', { name: baseName(path) });
  return (
    <section aria-label={name} className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-1 border-b border-line bg-sunken px-2 py-0.5 text-small">
        <span className="min-w-0 flex-1 truncate">{name}</span>
        {kind !== 'picture' && <IconButton small plain icon={RefreshCw} label={t('preview.onSave')} pressed={onSave} onClick={() => { const v = !onSave; setOnSave(v); try { localStorage.setItem(UPDATE, v ? 'save' : ''); } catch { /* for this visit only */ } }} />}
        <IconButton small plain icon={X} label={t('preview.close')} onClick={onClose} />
      </div>
      <div className="flex shrink-0 flex-col gap-2 p-2 empty:hidden">
        {kind === 'page' && inProject && mayPreview && <Notice title={t('preview.real')} action={{ label: t('preview.openReal'), icon: ExternalLink, run: () => openApp('previews') }}>{t('preview.realBody')}</Notice>}
        {!allowed && outside.length > 0 && <Notice tone="warning" title={t('preview.outside')} action={{ label: t('preview.load', { count: Math.min(30, outside.length) }), run: () => setAllowed(true) }}>{t('preview.outsideBody')}</Notice>}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {kind === 'text' || kind === 'table' ? <Frame title={name} onPage={setPage}>{body}</Frame>
          : kind === 'page' ? <iframe title={name} sandbox="" srcDoc={body as string} className="size-full border-0 bg-white" />
            : broken ? <Empty title={t('preview.broken')} body={t('preview.brokenBody')} />
              : src && <div className="flex min-h-full items-center justify-center p-4"><img alt={name} src={src} onError={() => setBroken(true)} className="max-w-full" /></div>}
      </div>
    </section>
  );
}
/** A picture that was opened by itself: shown instead of the words that it is no text. */
export function Picture({ path, version, more }: { path: string; version: string; more?: { label: string; run: () => void } }) {
  const t = useT('edt');
  const [broken, setBroken] = useState(false);
  if (broken) return <Empty title={t('preview.broken')} body={t('preview.brokenBody')} action={more} />;
  return (
    <div className="flex h-full flex-col items-center justify-center gap-3 overflow-auto p-4">
      <img alt={t('preview.of', { name: baseName(path) })} src={`${downloadUrl('files.view', { path })}&v=${encodeURIComponent(version)}`} onError={() => setBroken(true)} className="max-h-full max-w-full object-contain" />
      {more && <Button small onClick={more.run}>{more.label}</Button>}
    </div>
  );
}
