import { Bookmark, Copy, CornerDownLeft, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { ask, can, copyText, format, notify, openApp, useAction, useWish } from '@/sdk';
import type { ShellInfo } from '@/shared/terminal';
import { Button, Checkbox, Dialog, Empty, Menu, SearchInput, Segmented, State, Table, Time, View, type Column } from '@/ui';

/** The same command in the same folder is one entry with the identities of all its runs. */
export interface Entry { ids: string[]; command: string; folder: string; project?: string; at: number; ms: number; code: number; root?: boolean; times: number }
type Scope = 'folder' | 'project' | 'server';

/** Commands of this person. One that is chosen is only inserted, because the folder and the moment are different now (TRM-08). */
export function History({ info, home, onInsert, onClose }: { info?: ShellInfo; home?: string; onInsert?: (command: string) => void; onClose: () => void }) {
  const t = useT('trm');
  const scopes: Scope[] = [...(info?.folder && !info.remote ? ['folder' as const] : []), ...(info?.project ? ['project' as const] : []), 'server'];
  const [scope, setScope] = useState<Scope>(info?.project ? 'project' : 'server');
  const [search, setSearch] = useState('');
  const [good, setGood] = useState(false);
  const [limit, setLimit] = useState(200);
  const list = useWish<{ entries: Entry[]; more: boolean }>('terminal.history', { search: search.trim() || undefined, scope, folder: scope === 'folder' ? info?.folder : undefined, project: scope === 'project' ? info?.project : undefined, good: good || undefined, limit }, { keep: true });
  const remember = useAction<{ on: boolean }>('terminal.history.remember', { invalidate: ['terminal.history', 'terminal.choices'], done: (_, i) => t(i.on ? 'past.isOn' : 'past.isOff') });
  const forget = useAction<{ ids?: string[]; all?: boolean }>('terminal.history.forget', { invalidate: 'terminal.history', done: () => t('past.forgotten') });
  const forgetAll = async () => {
    if ((await ask({ title: t('past.allTitle'), body: t('past.allBody'), verb: t('past.all'), keep: t('past.keep'), danger: true })) === 'yes') void forget.run({ all: true });
  };
  const columns: Column<Entry>[] = [
    { id: 'command', header: t('past.command'), value: (e) => e.command, mono: true, sortable: false },
    { id: 'result', header: t('past.result'), value: (e) => e.code, width: 150, cell: (e) => <State tone={e.code === 0 ? 'success' : 'danger'}>{e.code === 0 ? t('past.good', { time: format.duration(e.ms) }) : t('past.code', { code: e.code })}</State> },
    { id: 'folder', header: t('open.folder'), value: (e) => (home && e.folder.startsWith(home) ? `~${e.folder.slice(home.length)}` : e.folder), mono: true, width: 170, hideBelow: 640 },
    { id: 'when', header: t('past.when'), value: (e) => e.at, cell: (e) => <Time at={e.at} />, width: 120, hideBelow: 520 },
  ];
  const off = list.fault?.code === 'TRM-08-E1';
  return (
    <Dialog open onClose={onClose} size="large" title={t('past.title')} description={t('past.about')}>
      <div className="flex h-[60dvh] flex-col gap-3" onKeyDown={(e) => {
        // The key that opened the history goes on to the next place.
        if (!e.ctrlKey || !e.shiftKey || e.key.toLowerCase() !== 'h') return;
        e.preventDefault();
        e.stopPropagation();
        setScope(scopes[(scopes.indexOf(scope) + 1) % scopes.length]!);
      }}>
        {off ? <Empty title={list.fault!.message} body={t('past.offBody')} action={{ label: t('past.on'), run: () => remember.run({ on: true }) }} /> : (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <SearchInput label={t('past.search')} value={search} onChange={setSearch} autoFocus />
              {scopes.length > 1 && <Segmented<Scope> label={t('past.scope')} value={scope} onChange={setScope} options={scopes.map((s) => ({ value: s, label: t(`past.${s}`) }))} />}
              <Checkbox checked={good} onChange={setGood} label={t('past.onlyGood')} />
              <span className="flex-1" />
              <Menu align="end" label={t('past.more')} trigger={<Button>{t('past.more')}</Button>} items={[
                { label: t('past.off'), run: () => remember.run({ on: false }) },
                { label: t('past.all'), icon: Trash2, danger: true, run: forgetAll },
              ]} />
            </div>
            <div className="min-h-0 flex-1">
              <View state={list} isEmpty={(l) => !l.entries.length} search={search || good ? { text: search || t('past.onlyGood'), clear: () => { setSearch(''); setGood(false); } } : undefined} empty={{ title: t('past.none'), body: t('past.noneBody') }}>
                {(l) => (
                  <Table label={t('past.title')} rows={l.entries} rowKey={(e) => e.ids[0]!} columns={columns} fileName={false} sortedByServer onOpen={onInsert && ((e) => onInsert(e.command))}
                    onEnd={() => l.more && setLimit((n) => Math.min(n + 150, 500))}
                    menu={([e]) => [
                      ...(onInsert ? [{ label: t('past.insert'), icon: CornerDownLeft, run: () => onInsert(e!.command) }] : []),
                      { label: t('menu.copy'), icon: Copy, run: async () => { if (!(await copyText(e!.command))) notify({ tone: 'warning', text: t('copy.failed') }); } },
                      ...(can('runbooks.write') ? [{ label: t('past.snippet'), icon: Bookmark, run: () => void openApp('snippets', { command: e!.command }) }] : []),
                      { label: t('past.forget'), icon: Trash2, danger: true, run: () => forget.run({ ids: e!.ids }) },
                    ]} />
                )}
              </View>
            </div>
          </>
        )}
      </div>
    </Dialog>
  );
}
