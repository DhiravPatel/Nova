import { FolderInput, RotateCcw, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, notify, notifyFault, toFault, useAction, useWish, wish, type Job, type NovaFault } from '@/sdk';
import { Badge, Button, Page, SearchInput, Table, Time, Toolbar, View, type Column } from '@/ui';
import { RestoreDialog } from './dialogs.tsx';
import { display, parentOf } from './names.ts';
import type { Left, TrashEntry, TrashList } from './types.ts';
import { name, undo, watch, type Task } from './work.tsx';

const DAY = 86_400_000;

/** What was deleted, where it was, and how long it stays. */
export function Trash({ open }: { open: (t: Task) => void }) {
  const t = useT('fil');
  const [search, setSearch] = useState('');
  const list = useWish<TrashList>('files.trash.list', {}, { on: ['file.*'], keep: true });
  const [ask, setAsk] = useState<{ entries: TrashEntry[]; fault: NovaFault | null } | null>(null);
  const write = can('files.write');
  const erase = useAction<{ entries?: { id: string; root: string }[] }, Job>('files.trash.empty', {
    onDone: watch,
    ask: ({ entries }) => ({
      title: entries ? t('empty.some', { count: entries.length }) : t('empty.all'),
      body: t('empty.what', { size: format.bytes(sum(entries ? list.data!.entries.filter((e) => entries.some((x) => x.id === e.id)) : list.data!.entries)) }),
      verb: entries ? t('empty.verbSome', { count: entries.length }) : t('empty.verb'), keep: t('delete.keep'), danger: true,
    }),
  });
  const refs = (l: TrashEntry[]) => l.map(({ id, root }) => ({ id, root }));
  const restore = async (l: TrashEntry[], more: Record<string, unknown> = {}) => {
    const out = await wish<{ paths: string[]; left: Left[]; undo?: string }>('files.trash.restore', { entries: refs(l), ...more });
    list.retry();
    notify({
      tone: out.left.length ? 'warning' : 'success',
      text: out.paths.length === 1 ? t('restore.done', { name: name(out.paths[0]!), folder: display(parentOf(out.paths[0]!)) }) : t('restore.doneMany', { count: out.paths.length }),
      action: out.left.length ? { label: t('left.show'), run: () => open({ is: 'left', title: t('left.title'), left: out.left, count: out.left.length }) } : undefined,
      undo: out.undo ? () => undo(out.undo!) : undefined,
    });
  };
  const back = (l: TrashEntry[]) => void restore(l).catch((e: unknown) => {
    const f = toFault(e);
    if (f.code === 'FIL-08-E2' || f.code === 'FIL-NAMES-TAKEN') setAsk({ entries: l, fault: f });
    else notifyFault(f);
  });
  const keep = list.data?.keepDays ?? 30;
  const days = (e: TrashEntry) => Math.max(0, Math.ceil((Date.parse(e.deletedAt) + keep * DAY - Date.now()) / DAY));
  const columns: Column<TrashEntry>[] = [
    { id: 'name', header: t('name'), value: (e) => name(e.path) },
    { id: 'place', header: t('trash.place'), value: (e) => display(parentOf(e.path)), mono: true },
    { id: 'size', header: t('size'), value: (e) => e.size, cell: (e) => (e.size < 0 ? t('trash.counting') : format.bytes(e.size)), align: 'end', width: 110 },
    { id: 'deleted', header: t('trash.deleted'), value: (e) => e.deletedAt, cell: (e) => <Time at={e.deletedAt} />, width: 140 },
    { id: 'left', header: t('trash.left'), value: days, cell: (e) => <Badge tone={days(e) <= 2 ? 'warning' : 'neutral'}>{t('trash.days', { count: days(e) })}</Badge>, width: 130 },
  ];
  return (
    <Page toolbar={
      <Toolbar label={t('tab.trash')}>
        <div className="w-56"><SearchInput label={t('trash.filter')} value={search} onChange={setSearch} /></div>
        <Toolbar.Space />
        {can('files.delete') && !!list.data?.entries.length && <Button icon={Trash2} variant="danger" busy={erase.busy} onClick={() => void erase.run({})}>{t('empty.verb')}</Button>}
      </Toolbar>}
      footer={list.data && <span>{t('trash.rules', { days: keep, percent: list.data.percent })}</span>}>
      <View state={{ ...list, data: list.data && { ...list.data, entries: list.data.entries.filter((e) => display(e.path).toLowerCase().includes(search.toLowerCase())) } }}
        isEmpty={(l) => !l.entries.length} search={{ text: search, clear: () => setSearch('') }} empty={{ icon: Trash2, title: t('trash.empty'), body: t('trash.emptyBody') }}>
        {(l) => <Table label={t('tab.trash')} rows={l.entries} rowKey={(e) => `${e.root}\n${e.id}`} columns={columns} selectable fileName={false} summary={t('trash.summary', { count: l.entries.length, size: format.bytes(sum(l.entries)) })}
          menu={(x) => [
            ...(write ? [{ label: t('restore.verb'), icon: RotateCcw, run: () => back(x) }, { label: t('restore.elsewhereVerb'), icon: FolderInput, run: () => setAsk({ entries: x, fault: null }) }] : []),
            ...(can('files.delete') ? ['divider' as const, { label: t('do.delete'), icon: Trash2, danger: true, run: () => erase.run({ entries: refs(x) }) }] : []),
          ]} />}
      </View>
      {ask && <RestoreDialog {...ask} onClose={() => setAsk(null)} restore={(more) => restore(ask.entries, more)} />}
    </Page>
  );
}
const sum = (l: TrashEntry[]) => l.reduce((n, e) => n + Math.max(0, e.size), 0);
