import { Filter as FilterIcon } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { canOpenObject, format, notifyFault, openObject, useCan, useWindow, useWish, wish } from '@/sdk';
import { Button, Notice, Page, Segmented, Toolbar, View } from '@/ui';
import { EntryDialog } from './Entry.tsx';
import { Sentences } from './Sentences.tsx';
import type { Entry, History as Answer } from './types.ts';

/** What happened to one thing (AUD-03). Everybody who may see the thing can read it. */
export function History({ kind, id, name }: { kind: string; id: string; name: string }) {
  const t = useT('audit');
  const { params, setParams } = useWindow();
  const whole = useCan('audit.read');
  const show = params.show === 'all' ? 'all' : 'changes';
  const input = { kind, id, show };
  const key = JSON.stringify(input);
  const first = useWish<Answer>('audit.history', input, { everyMs: 20_000, keep: true });
  const [more, setMore] = useState<{ key: string; pages: Answer[] }>({ key, pages: [] });
  const [busy, setBusy] = useState(false);
  const [entry, setEntry] = useState<Entry | null>(null);
  const pages = [first.data, ...(more.key === key ? more.pages : [])].filter((p) => !!p);
  const last = pages.at(-1);
  const load = async () => {
    if (!last?.next) return;
    setBusy(true);
    try {
      const p = await wish<Answer>('audit.history', { ...input, before: last.next }, { reading: true });
      setMore((m) => ({ key, pages: [...(m.key === key ? m.pages : []), p] }));
    } catch (e) {
      notifyFault(e);
    } finally {
      setBusy(false);
    }
  };
  const once = <T extends { id?: string; at: string; name?: string }>(l: T[]) => [...new Map(l.map((x) => [x.id ?? `${x.at} ${x.name}`, x])).values()];
  const data = first.data && { entries: once(pages.flatMap((p) => p.entries)), events: once(pages.flatMap((p) => p.events)), names: [...new Set(pages.flatMap((p) => p.names))] };
  const title = name || data?.names[0] || id;
  const note = last?.notice;
  return (
    <Page toolbar={
      <Toolbar label={t('history.title', { name: title })}>
        <h1 className="min-w-0 truncate font-semibold">{t('history.title', { name: title })}</h1>
        <Toolbar.Space />
        <Segmented label={t('history.show')} value={show} onChange={(v) => setParams({ show: v === 'all' ? 'all' : undefined })} options={[{ value: 'changes', label: t('history.changes') }, { value: 'all', label: t('history.all') }]} />
        {canOpenObject({ kind, id, name: title }) && <Button onClick={() => openObject({ kind, id, name: title })}>{t('entry.open', { name: title })}</Button>}
        {whole && <Button icon={FilterIcon} onClick={() => setParams({ history: undefined, name: undefined, show: undefined, object: id, objectName: title, time: 'all' })}>{t('history.filter')}</Button>}
      </Toolbar>
    }>
      <View state={{ ...first, data }} isEmpty={(d) => !d.entries.length && !d.events.length} empty={{ title: t('history.empty'), body: t('history.emptyBody') }}>
        {(d) => (
          <div className="h-full overflow-y-auto">
            {d.names.length > 1 && <p className="px-(--pad) py-2 text-soft">{t('history.names', { names: format.list(d.names) })}</p>}
            <Sentences entries={d.entries} events={d.events} onOpen={setEntry} />
            {last?.next ? <div className="p-(--pad)"><Button busy={busy} onClick={() => void load()}>{t('older')}</Button></div> : (
              <div className="flex flex-col gap-2 p-(--pad)">
                {note?.code === 'AUD-03-E1' && <Notice title={t('history.AUD-03-E1')}>{last?.since && t('history.first', { date: format.dateTime(last.since) })}</Notice>}
                {note?.code === 'AUD-02-E1' && <Notice title={t('gone', { date: format.date(String(note.data?.before ?? '')) })}>{t('goneBody')}</Notice>}
                {note?.code === 'AUD-NOT-SEEN' && <Notice title={t('history.AUD-NOT-SEEN')}>{t('history.notSeen')}</Notice>}
                {note?.code === 'AUD-MADE-ELSEWHERE' && <Notice title={t('history.AUD-MADE-ELSEWHERE')}>{t('history.madeElsewhere', { date: format.date(String(note.data?.born ?? '')) })}</Notice>}
                <p className="text-small text-soft">{t('history.honest')}</p>
              </div>
            )}
          </div>
        )}
      </View>
      {entry && <EntryDialog id={entry.id} known={entry} onClose={() => setEntry(null)} />}
    </Page>
  );
}
