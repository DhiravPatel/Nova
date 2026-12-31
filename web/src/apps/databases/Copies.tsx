import { Undo2 } from 'lucide-react';
import { useT } from '@/i18n';
import { can, format, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, List, Page, Section, State, Time, View } from '@/ui';
import { Backups } from './Backups.tsx';
import type { Connection, Copy } from './types.ts';
import { full } from './work.tsx';

/** What can be brought back: single changes of the last week, and the whole database out of a backup. */
export function Copies({ c, server, copy }: { c: Connection; server: boolean; copy?: string }) {
  return <Page padded><div className="max-w-4xl">{can('databases.write') && <Changes c={c} />}{server && c.copied && !c.restored && can('backups.read') && <Backups c={c} copy={copy} />}</div></Page>;
}

function Changes({ c }: { c: Connection }) {
  const t = useT('dbs');
  const state = useWish<{ copies: Copy[] }>('databases.copies', { connection: c.id }, { on: ['database.rows-changed', 'database.imported'], keep: true });
  const back = useAction<{ connection: string; copy: string }, { changed: number }>('databases.copies.back', { invalidate: ['databases.copies', 'databases.rows'], done: (r) => t('copy.back', { count: r.changed }) });
  return (
    <Section title={t('copy.title')} description={t('copy.body')}>
      <View state={state} isEmpty={(d) => !d.copies.length} empty={{ title: t('copy.empty'), body: t('copy.emptyBody') }}>
        {(d) => <List label={t('copy.title')} items={d.copies} itemKey={(x) => x.id} render={(x) => (
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <span className="min-w-0 flex-1 basis-60"><strong>{display(full(x))}</strong> <span>{t(t.has(`copy.why.${x.why}`) ? `copy.why.${x.why}` : 'copy.why.other', { count: x.rows })}</span><br /><span className="text-small text-soft"><Time at={x.at} /> · {display(x.by)} · {t('copy.until', { date: format.date(x.until) })}</span></span>
            {x.undone ? <State tone="neutral">{t('copy.undone')}</State> : <Button small icon={Undo2} busy={back.busy} disabledReason={c.level === 'read' ? t('edit.readOnly') : undefined} onClick={() => back.run({ connection: c.id, copy: x.id })}>{t('copy.verb')}</Button>}
          </div>
        )} />}
      </View>
    </Section>
  );
}
