import { ArrowLeft } from 'lucide-react';
import { useEffect, useRef } from 'react';
import { useT } from '@/i18n';
import { openApp, showOnce, useHowMuchOf, useWindow, useWish } from '@/sdk';
import { Button, Notice, View } from '@/ui';
import { appOf, Spans } from './parts.tsx';
import type { Article, Block } from './types.ts';

export function ArticleView({ id, at }: { id: string; at: number }) {
  const t = useT('hlp');
  const { setParams, setTitle } = useWindow();
  const s = useWish<Article>('hlp.article', { id });
  const title = s.data?.title ?? '';
  useEffect(() => { setTitle(title); return () => setTitle(''); }, [title, setTitle]);
  return (
    <div className="flex h-full flex-col">
      <div className="shrink-0 border-b border-line px-(--pad) py-1"><Button small variant="quiet" icon={ArrowLeft} onClick={() => setParams({ article: undefined, at: undefined })}>{t('article.back')}</Button></div>
      <div className="min-h-0 flex-1"><View state={s} skeleton="text">{(a) => <Body a={a} at={at} />}</View></div>
    </div>
  );
}

function Body({ a, at }: { a: Article; at: number }) {
  const t = useT('hlp');
  const here = useRef<HTMLDivElement>(null);
  const view = useHowMuchOf(a.app ?? 'none');
  const app = appOf(a.app);
  useEffect(() => here.current?.scrollIntoView?.({ block: 'start' }), [at]);
  return (
    <article className="max-w-prose p-(--pad) text-read">
      <h2 className="mb-3 text-title font-semibold">{a.title}</h2>
      {app && a.view && view === 'calm' && <div className="mb-3"><Notice title={t('article.hidden')} action={{ label: t('article.once'), run: () => { showOnce(app.id); openApp(app.id); } }}>{t('article.hiddenBody')}</Notice></div>}
      {a.blocks.map((b, i) => <div key={i} ref={at > 0 && i === at ? here : undefined}><Draw b={b} /></div>)}
      {app && <Button className="mt-4" icon={app.icon} onClick={() => openApp(app.id)}>{t('article.open')}</Button>}
    </article>
  );
}

function Draw({ b }: { b: Block }) {
  switch (b.kind) {
    case 'heading': return <h3 className="mt-5 mb-1 font-semibold"><Spans parts={b.parts ?? []} /></h3>;
    case 'question': return <h3 className="mt-5 mb-1 font-semibold"><Spans parts={b.parts ?? []} /></h3>;
    case 'points': return <ul className="my-2 list-disc pl-6">{b.items?.map((x, i) => <li key={i} className="my-1"><Spans parts={x} /></li>)}</ul>;
    case 'steps': return <ol className="my-2 list-decimal pl-6">{b.items?.map((x, i) => <li key={i} className="my-1"><Spans parts={x} /></li>)}</ol>;
    default: return <p className="my-2"><Spans parts={b.parts ?? []} /></p>;
  }
}
