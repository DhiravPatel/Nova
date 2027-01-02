import { Sparkles } from 'lucide-react';
import { useT } from '@/i18n';
import { openApp, useWish } from '@/sdk';
import { Badge, Button, LinkButton, View } from '@/ui';
import { appOf } from './parts.tsx';
import type { News, Point } from './types.ts';

const tones = { removed: 'warning', changed: 'warning', security: 'danger', new: 'info', fixed: 'neutral' } as const;

/** Everything that has changed, version by version; the short form stands on the desktop once (HLP-09). */
export function NewsPage() {
  const t = useT('hlp');
  const s = useWish<News>('hlp.news');
  return (
    <div className="flex h-full flex-col">
      <p className="shrink-0 border-b border-line px-(--pad) py-2 text-small text-soft">{t('news.about')} <LinkButton onClick={() => openApp('settings', { key: 'hlp.news-after-updates' })}>{t('news.setting')}</LinkButton></p>
      <div className="min-h-0 flex-1">
        <View state={s} isEmpty={(n) => !n.all.length} empty={{ title: t('news.none', { version: s.data?.version ?? '' }), body: t('news.noneBody'), icon: Sparkles }}>
          {(n) => (
            <div className="max-w-prose p-(--pad)">
              {[...new Set(n.all.map((p) => p.version))].map((v) => (
                <section key={v} className="mb-6">
                  <h2 className="mb-2 text-title font-semibold">{t('news.version', { version: v })}</h2>
                  <ul className="flex flex-col gap-3">{n.all.filter((p) => p.version === v).map((p, i) => <li key={i}><Line p={p} /></li>)}</ul>
                </section>
              ))}
            </div>
          )}
        </View>
      </div>
    </div>
  );
}

function Line({ p }: { p: Point }) {
  const t = useT('hlp');
  const [id = '', query = ''] = (p.open ?? '').split('?');
  const app = appOf(id || undefined);
  return (
    <>
      <Badge tone={tones[p.kind]}>{t(`news.kind.${p.kind}`)}</Badge>
      {p.instead && <p>{p.instead}</p>}
      <p>{p.text}</p>
      {id && app && <Button small className="mt-1" icon={app.icon} onClick={() => openApp(id, Object.fromEntries(new URLSearchParams(query)))}>{t('news.show')}</Button>}
    </>
  );
}
