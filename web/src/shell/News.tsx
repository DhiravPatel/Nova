import { Sparkles, X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { openApp } from '@/sdk/apps.ts';
import { useWish } from '@/sdk/cache.ts';
import { help, openHelp } from '@/sdk/help.ts';
import { useCan } from '@/sdk/me.ts';
import { useStore } from '@/sdk/store.ts';
import { wish } from '@/sdk/wish.ts';
import { useCore } from '@/ui/base.ts';
import { Button, IconButton } from '@/ui';
import { desk } from './desk.ts';
import { allowedApp, knownApp } from './registry.ts';
import { useShell } from './texts.ts';

interface Point { version: string; kind: string; module?: string; text: string; instead?: string; open?: string }
interface News { version: string; points: Point[]; says?: string; next?: string }

/** After an update, once: at most three points that concern this person (HLP-09). */
export function NewsCard() {
  const on = useStore(help, (h) => !!h);
  const alerts = useCan('alerts.read');
  const urgent = useWish<{ open: { severity: string }[] }>('alerts.overview', {}, { on: 'alert.*', enabled: on && alerts });
  // Nobody wants to be entertained while something critical is open. If that is not known, the news are not urgent either.
  const quiet = !alerts || (!!urgent.data && !urgent.data.open.some((a) => a.severity === 'critical'));
  const [news, setNews] = useState<News | null>(null);
  useEffect(() => {
    if (!on || !quiet || news) return;
    let gone = false;
    const used = desk.get().recent.flatMap((r) => knownApp(/^(?:app|cmd):([a-z-]+)/.exec(r)?.[1] ?? '')?.module ?? []);
    wish<News>('hlp.news', { modules: [...new Set(used)] }, { reading: true, interactive: false }).then((n) => { if (!gone) setNews(n); }, () => {});
    return () => { gone = true; };
  }, [on, quiet, news]);
  return on && quiet && news?.points.length ? <Card news={news} onClose={() => setNews({ ...news, points: [] })} /> : null;
}

function Card({ news, onClose }: { news: News; onClose: () => void }) {
  const t = useShell();
  const c = useCore();
  const close = () => {
    onClose();
    // If this fails, the same points come once more at the next sign-in. That is harmless.
    void wish('hlp.news.seen', {}, { interactive: false }).catch(() => {});
  };
  return (
    <section aria-label={t('news.title', { version: news.version })} className="rise fixed bottom-[calc(var(--foot)+0.75rem)] left-3 z-(--z-notice) w-96 max-w-[calc(100vw-1.5rem)] rounded-md bg-raised p-4 shadow-layer">
      <div className="flex items-start gap-2"><Sparkles size={18} aria-hidden className="mt-0.5 text-accent" /><h2 className="min-w-0 flex-1 font-semibold">{t('news.title', { version: news.version })}</h2><IconButton small plain icon={X} label={c('close')} onClick={close} /></div>
      {news.says && <p className="mt-1 text-soft">{news.says} {news.next}</p>}
      <ul className="mt-2 flex flex-col gap-3">
        {news.points.map((p, i) => {
          const [app = '', query = ''] = (p.open ?? '').split('?');
          return (
            <li key={i}>
              <span className="text-small font-semibold text-soft">{t(`news.kind.${p.kind}`)}</span>
              {/* What replaces a thing is more useful than its end. */}
              {p.instead && <p className="[overflow-wrap:anywhere]">{p.instead}</p>}
              <p className="[overflow-wrap:anywhere]">{p.text}</p>
              {app && allowedApp(app) && <Button small className="mt-1" onClick={() => openApp(app, Object.fromEntries(new URLSearchParams(query)))}>{t('news.show')}</Button>}
            </li>
          );
        })}
      </ul>
      <div className="mt-3 flex gap-2"><Button small variant="primary" onClick={close}>{t('news.done')}</Button><Button small onClick={() => { close(); openHelp({ tab: 'news' }); }}>{t('news.all')}</Button></div>
    </section>
  );
}
