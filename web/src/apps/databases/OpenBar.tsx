import { Check, Timer, Undo2 } from 'lucide-react';
import { useEffect } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, invalidate, notify, notifyFault, useWindow, wish } from '@/sdk';
import { Button } from '@/ui';
import type { Connection } from './types.ts';
import { decide, find, useWindows, watched, type QueryWindow } from './windows.ts';
import { clock, full, LabelMark, useLeft, useParams } from './work.tsx';

/** The rows as they were before a change that was kept. */
export const bringBack = (connection: string, copy: string) => wish('databases.copies.back', { connection, copy }).then(() => invalidate(['databases.rows', 'databases.copies']));

/** "12 rows in orders were changed" */
export const openWords = (t: T, w: QueryWindow) => t(t.has(`open.did.${w.open!.verb}`) ? `open.did.${w.open!.verb}` : 'open.did.other', { count: w.open!.affected, table: w.open!.targets.map(full).join(', ') || t('open.table') });

/** Every change that waits for a decision, above everything else. It is drawn on each page of the application; if none is visible, a notice takes over. */
export function OpenBars({ connections }: { connections: Connection[] }) {
  const t = useT('dbs');
  const { visible } = useWindow();
  const open = useWindows().filter((w) => w.open);
  useEffect(() => (visible ? watched((w) => ({ text: t('open.title'), body: `${openWords(t, w)} ${t('open.until', { time: format.time(w.open!.until, true) })}`, action: t('open.decide') })) : undefined), [visible, t]);
  return open.map((w) => <OpenBar key={w.id} w={w} c={connections.find((c) => c.id === w.connection)} />);
}

function OpenBar({ w, c }: { w: QueryWindow; c?: Connection }) {
  const t = useT('dbs');
  const { p, go } = useParams();
  const o = w.open!;
  const left = useLeft(o.until);
  const may = can('databases.write') || can('databases.structure');
  const end = async (keep: boolean) => {
    const f = await decide(w.id, keep);
    if (f) notifyFault(f);
    else {
      const copy = keep ? find(w.id)?.copy : undefined;
      notify({ tone: keep ? 'success' : 'neutral', text: t(keep ? 'open.kept' : 'open.back'), ...(copy && { body: t('write.copy'), undo: () => bringBack(w.connection, copy).then(() => { notify({ text: t('write.undone') }); }) }) });
    }
  };
  const here = p.db === w.connection && p.tab === 'queries';
  return (
    <section aria-label={t('open.title')} className="flex shrink-0 flex-wrap items-center gap-x-4 gap-y-2 border-b-2 border-warning bg-warning/12 px-(--pad) py-2">
      <Timer size={20} aria-hidden className="text-warning" />
      <div className="min-w-48 flex-1">
        <div role="alert">
          <p className="font-semibold">{t('open.title')}</p>
          <p>{openWords(t, w)} {o.expected >= 0 && t(o.differs ? 'open.differs' : 'open.expected', { count: o.expected })}</p>
          {o.blocks > 0 && <p className="font-semibold text-danger">{t('open.blocks', { count: o.blocks })}</p>}
        </div>
        <p className="flex flex-wrap items-center gap-2 text-small">
          {c && <><LabelMark label={c.label} /><span>{c.name}</span></>}
          <span aria-hidden className="tabular-nums">{t('open.left', { time: clock(left) })}</span>
          <span role="status" className="sr-only">{left > 60 ? t('open.leftMore') : left > 30 ? t('open.leftMinute') : t('open.leftSoon')}</span>
        </p>
      </div>
      <div className="flex flex-wrap gap-2">
        {!here && <Button variant="quiet" onClick={() => go({ db: w.connection, tab: 'queries', window: w.id })}>{t('open.show')}</Button>}
        <Button icon={Undo2} busy={o.decided === 'back'} onClick={() => end(false)}>{t('open.takeBack')}</Button>
        <Button icon={Check} variant="primary" busy={o.decided === 'keep'} disabledReason={may ? undefined : t('open.mayNot')} onClick={() => end(true)}>{t('open.keep')}</Button>
      </div>
    </section>
  );
}
