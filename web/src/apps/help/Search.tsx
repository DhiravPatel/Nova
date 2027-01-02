import { BookOpen, OctagonX, SlidersHorizontal, SquareTerminal } from 'lucide-react';
import { useT } from '@/i18n';
import { listApps, openApp, useWindow, useWish } from '@/sdk';
import { Button, Card, LinkButton, LineButton, Page, SearchInput, Toolbar, View } from '@/ui';
import { appOf, Spans } from './parts.tsx';
import type { Hit, SearchOut, Short } from './types.ts';

const icons = { article: BookOpen, setting: SlidersHorizontal, command: SquareTerminal, error: OctagonX };

export function SearchPage({ from }: { from: string }) {
  const t = useT('hlp');
  const { params, setParams } = useWindow();
  const text = typeof params.search === 'string' ? params.search : '';
  const words = text.trim();
  return (
    <Page padded toolbar={<Toolbar label={t('tab.search')}><SearchInput label={t('search.label')} value={text} autoFocus onChange={(v) => setParams({ search: v || undefined }, { replace: true })} /></Toolbar>}>
      {words.length > 1 ? <Results text={words} from={from} /> : <Contents from={from} />}
    </Page>
  );
}

function Results({ text, from }: { text: string; from: string }) {
  const t = useT('hlp');
  const { setParams } = useWindow();
  const s = useWish<SearchOut>('hlp.search', { text, app: from || undefined }, { keep: true });
  const open = (h: Hit) => {
    if (h.kind === 'setting') return void openApp('settings', { key: h.id });
    if (h.kind === 'error') return setParams({ tab: 'error', error: h.id });
    if (h.kind === 'article') return setParams({ article: h.id, at: h.at });
  };
  return (
    <View state={s}>
      {(o) => (
        <div className="flex max-w-prose flex-col gap-4">
          {o.answer && (
            <section aria-label={t('search.answer')} className="rounded-md border border-accent bg-tint p-4">
              <h2 className="font-semibold">{o.answer.question}</h2>
              <p className="mt-1 text-read"><Spans parts={o.answer.parts} /></p>
              <p className="mt-2 text-small"><LinkButton onClick={() => setParams({ article: o.answer!.article, at: undefined })}>{t('search.from', { title: o.answer.title })}</LinkButton></p>
            </section>
          )}
          {o.says && (
            <div role="status">
              <h2 className="text-title font-semibold">{o.says}</h2>
              {o.close.length > 0 ? <p className="mt-1">{t('search.close')} {o.close.map((w) => <LinkButton key={w} className="mr-2" onClick={() => setParams({ search: w }, { replace: true })}>{w}</LinkButton>)}</p> : <p className="mt-1 text-soft">{t('search.other')}</p>}
              <Button className="mt-3" onClick={() => setParams({ tab: 'report', gap: text, search: undefined })}>{t('search.gap')}</Button>
              <p className="mt-1 text-small text-soft">{t('search.gapHint')}</p>
            </div>
          )}
          {o.results.length > 0 && (
            <ul aria-label={t('search.results')} className="flex flex-col divide-y divide-line">
              {o.results.map((h) => {
                const Icon = icons[h.kind];
                return (
                  <li key={`${h.kind}:${h.id}:${h.at ?? ''}`} className="flex items-start gap-3 py-2">
                    <Icon size={18} aria-hidden className="mt-0.5 text-soft" />
                    <div className="min-w-0 flex-1">
                      {h.kind === 'command' ? <code className="font-mono font-semibold">{h.title}</code> : <LinkButton onClick={() => open(h)}>{h.title}</LinkButton>}
                      <span className="ml-2 text-small text-soft">{t(`search.kind.${h.kind}`)}</span>
                      {h.text && <p className="text-soft [overflow-wrap:anywhere]">{h.text}</p>}
                      {h.example && <p className="text-small"><span className="text-soft">{t('search.example')}</span> <code className="font-mono [overflow-wrap:anywhere]">{h.example}</code></p>}
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      )}
    </View>
  );
}

function Contents({ from }: { from: string }) {
  const t = useT('hlp');
  const { setParams } = useWindow();
  const s = useWish<Short[]>('hlp.contents');
  const open = (a: Short) => setParams({ article: a.id, at: undefined });
  return (
    <View state={s}>
      {(all) => {
        const here = from && all.filter((a) => a.app === from);
        const known = new Set(listApps().map((a) => a.id));
        const lines = (l: Short[]) => <ul className="@container grid grid-cols-[repeat(auto-fill,minmax(16rem,1fr))] gap-x-4">{l.map((a) => <li key={a.id}><LineButton label={a.title} onClick={() => open(a)}><span className="truncate">{a.title}</span></LineButton></li>)}</ul>;
        return (
          <div className="flex flex-col gap-5">
            <p className="text-small text-soft">{t('contents.english')}</p>
            {!!here && here.length > 0 && <Card title={t('contents.here', { app: appOf(from) ? here.find((a) => a.id === from)?.title ?? from : from })} icon={BookOpen}>{lines(here)}</Card>}
            <section><h2 className="mb-1 font-semibold">{t('contents.guides')}</h2>{lines(all.filter((a) => a.id !== a.app))}</section>
            {/* Windows that this person cannot open are left out here; the search still finds them. */}
            <section><h2 className="mb-1 font-semibold">{t('contents.windows')}</h2>{lines(all.filter((a) => a.id === a.app && known.has(a.app)))}</section>
          </div>
        );
      }}
    </View>
  );
}
