import { useT } from '@/i18n';
import { format, useAction, useWish } from '@/sdk';
import { Badge, Button, Section, View } from '@/ui';
import type { Channel } from './types.ts';

/** UPD-03: what the channels are, and what a change would mean now. */
export function Channels() {
  const t = useT('updates');
  const list = useWish<Channel[]>('upd.channels', {}, { on: ['update.*', 'nova.*'], keep: true });
  const set = useAction<{ channel: string }>('upd.set-channel', { done: (_, i) => t('channels.done', { channel: t(`channels.${i.channel}`) }), invalidate: ['upd.channels', 'upd.status'] });
  return (
    <Section title={t('channels.title')} description={t('channels.body')}>
      <View state={list} skeleton="list">{(l) => (
        <ul className="flex flex-col">{l.map((c) => (
          <li key={c.id} className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2 border-b border-line py-2 last:border-0">
            <div className="min-w-0 flex-1 basis-60">
              <h3 className="flex flex-wrap items-center gap-2 font-semibold">{t(`channels.${c.id}`)}{c.chosen && <Badge tone="success">{t('channels.chosen')}</Badge>}</h3>
              <p className="text-soft">{t(`channels.about.${c.id}`)}</p>
              <p>{c.message ?? (c.offer ? t('channels.would', { version: c.offer.version }) : t(c.newest ? 'channels.none' : 'channels.unseen'))}{c.ends && ` ${t('channels.ends', { date: format.date(c.ends) })}`}</p>
            </div>
            {!c.chosen && <Button small busy={set.busy} onClick={() => void set.run({ channel: c.id })}>{t('channels.change', { channel: t(`channels.${c.id}`) })}</Button>}
          </li>
        ))}</ul>
      )}</View>
      <p className="mt-2 text-soft">{t('channels.several')}</p>
    </Section>
  );
}
