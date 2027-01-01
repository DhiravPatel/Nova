import { Columns2, Folder } from 'lucide-react';
import { useRef, useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useShortcut, useWish, wish, notifyFault } from '@/sdk';
import { Dialog, Notice, Split, Table, Tabs, Time, useSize, View, type Column } from '@/ui';
import { Browser, type BrowserProps } from './Browser.tsx';
import { baseOf, compareNames, display, isFolder, join } from './names.ts';
import { usePanes, type Panes } from './panes.ts';
import { Places, Side } from './Side.tsx';
import type { Entry, PageOf, Place } from './types.ts';
import type { Work } from './work.tsx';

type Props = Omit<BrowserProps, 'pane' | 'path' | 'active' | 'panes' | 'other' | 'places'>;
const SIDE = 760;
const TWO = 640;

/** The usual places, the tabs and one or two folders of a window. */
export function Folders(p: Props) {
  const t = useT('fil');
  const places = useWish<Place[]>('files.places', {}, { keep: true });
  const prefs = useWish<{ two?: boolean }>('files.prefs', {}, { keep: true });
  const home = places.data?.find((x) => x.kind === 'home')?.path ?? (places.data || places.fault ? '/' : '');
  const found = usePanes(home, prefs.data?.two ?? false);
  const panes: Panes = { ...found, setTwo: (two) => {
    found.setTwo(two);
    void wish('files.prefs.set', { two }).catch(notifyFault);
  } };
  const [side, setSide] = useState<'left' | 'right'>('left');
  const box = useRef<HTMLDivElement>(null);
  const { width } = useSize(box);
  const wide = width === 0 || width >= SIDE;
  // Without room for two, the other side is one more tab.
  const both = panes.two && (width === 0 || width >= TWO);
  const at = panes.two ? side : 'left';
  const calm = !p.busy;
  useShortcut('alt+shift+t', t('tabs.reopen'), () => panes.reopen(), calm && panes.hasClosed);
  const go = (path: string, show?: string) => (at === 'right' ? panes.right : panes.left).setParams({ path, show, filter: undefined, hidden: show?.startsWith('.') || undefined, find: undefined, q: undefined });
  const label = (s: 'left' | 'right') => (both ? t(`two.${s}`) : display(baseOf(s === 'left' ? panes.path : panes.path2)));
  const one = (s: 'left' | 'right') => {
    const path = s === 'left' ? panes.path : panes.path2;
    const o = s === 'left' ? 'right' : 'left';
    return (
      <div className="h-full min-h-0" role={panes.two ? 'group' : undefined} aria-label={panes.two ? t(`two.${s}Of`, { folder: display(path) }) : undefined} onFocusCapture={() => setSide(s)} onPointerDownCapture={() => setSide(s)}>
        <Browser {...p} key={s + (s === 'left' ? panes.at : '')} pane={s === 'left' ? panes.left : panes.right} path={path} active={at === s} isNew={p.isNew && at === s} panes={panes}
          side={panes.two ? t(`two.${s}`) : undefined} other={panes.two ? { path: o === 'left' ? panes.path : panes.path2, label: label(o) } : undefined}
          places={wide || (both && s === 'right') ? undefined : <Places path={path} go={go} openTab={panes.open} />} />
      </div>
    );
  };
  const same = panes.two && !!panes.path && panes.path === panes.path2;
  const content = (
    <div className="flex h-full min-h-0 flex-col">
      {same && <div className="shrink-0 p-2"><Notice tone="info" title={t('two.same')}>{t('two.sameNote')}</Notice></div>}
      <div className="min-h-0 flex-1">{both ? <Split label={t('two.size')} size={Math.max(300, (width - (wide ? 220 : 0)) / 2)} min={240} narrowBelow={0} start={one('left')} end={one('right')} /> : one(at)}</div>
    </div>
  );
  const names = panes.tabs.map((x, i) => ({ id: String(i), label: display(baseOf(x)) || '/', icon: Folder, closable: panes.tabs.length > 1 }));
  const list = !both && panes.two ? [...names, { id: 'other', label: t('two.other', { folder: display(baseOf(panes.path2)) }), icon: Columns2 }] : names;
  return (
    <div ref={box} className="h-full min-h-0">
      <Split label={t('tree.size')} size={220} detail narrowBelow={SIDE} start={wide ? <Side path={at === 'right' ? panes.path2 : panes.path} go={go} openTab={panes.open} /> : null}
        end={list.length > 1
          ? <Tabs label={t('tabs.label')} tabs={list} value={at === 'right' && !both ? 'other' : String(panes.at)} onChange={(id) => { setSide(id === 'other' ? 'right' : 'left'); if (id !== 'other') panes.pick(Number(id)); }} onClose={(id) => panes.close(Number(id))}>{content}</Tabs>
          : content} />
    </div>
  );
}

interface Pair { name: string; left?: Entry; right?: Entry; is: 'left' | 'right' | 'differs' }
const MOST = 5000;
/** What only one side has, and what differs. Contents are not read; size and date decide. */
export function CompareDialog({ left, right, work, onClose }: { left: string; right: string; work: Work; onClose: () => void }) {
  const t = useT('fil');
  const look = (path: string) => ({ path, hidden: true, limit: MOST });
  const a = useWish<PageOf>('files.list', look(left), { on: ['file.*'] });
  const b = useWish<PageOf>('files.list', look(right), { on: ['file.*'] });
  const pairs = a.data && b.data ? compare(a.data.entries, b.data.entries) : undefined;
  const cut = (a.data?.next ?? b.data?.next) !== undefined;
  const write = can('files.write');
  const cell = (e?: Entry) => (e ? <>{isFolder(e) ? t('kinds.folder') : format.bytes(e.size)} · <Time at={e.modifiedAt} /></> : '–');
  const columns: Column<Pair>[] = [
    { id: 'name', header: t('name'), value: (r) => display(r.name) },
    { id: 'is', header: t('rename.note'), value: (r) => t(`two.is.${r.is}`), width: 150 },
    { id: 'left', header: t('two.left'), value: (r) => r.left?.modifiedAt ?? '', cell: (r) => cell(r.left), width: 190 },
    { id: 'right', header: t('two.right'), value: (r) => r.right?.modifiedAt ?? '', cell: (r) => cell(r.right), width: 190 },
  ];
  const copy = (l: Pair[], to: string, key: 'left' | 'right') => {
    const from = key === 'left' ? left : right;
    const paths = l.filter((r) => r[key]).map((r) => join(from, r.name));
    if (paths.length) { onClose(); work.transfer(paths, to, false); }
  };
  return (
    <Dialog open size="large" onClose={onClose} title={t('two.compareTitle')} description={t('two.compareNote', { left: display(left), right: display(right) })}>
      {cut && <Notice tone="info">{t('two.cut', { count: MOST })}</Notice>}
      <div className="h-96 overflow-hidden rounded-md border border-line">
        <View state={{ data: pairs, fault: a.fault ?? b.fault, loading: a.loading || b.loading, retry: () => { a.retry(); b.retry(); } }} isEmpty={(l) => !l.length} empty={{ icon: Columns2, title: t('two.equal') }}>
          {(l) => <Table label={t('two.compareTitle')} rows={l} rowKey={(r) => r.name} columns={columns} selectable fileName={false} summary={t('two.differences', { count: l.length })}
            menu={write ? (rows) => [
              { label: t('two.copy', { side: t('two.right') }), disabledReason: rows.some((r) => r.left) ? undefined : t('two.notThere'), run: () => copy(rows, right, 'left') },
              { label: t('two.copy', { side: t('two.left') }), disabledReason: rows.some((r) => r.right) ? undefined : t('two.notThere'), run: () => copy(rows, left, 'right') },
            ] : undefined} />}
        </View>
      </div>
    </Dialog>
  );
}

export function compare(a: Entry[], b: Entry[]): Pair[] {
  const there = new Map(b.map((e) => [e.name, e]));
  const out: Pair[] = [];
  for (const left of a) {
    const right = there.get(left.name);
    there.delete(left.name);
    if (!right) out.push({ name: left.name, left, is: 'left' });
    else if (left.kind !== right.kind || (left.kind === 'file' && (left.size !== right.size || Math.abs(Date.parse(left.modifiedAt) - Date.parse(right.modifiedAt)) > 2000)) || left.target !== right.target) out.push({ name: left.name, left, right, is: 'differs' });
  }
  for (const right of there.values()) out.push({ name: right.name, right, is: 'right' });
  return out.sort((x, y) => compareNames(x.name, y.name));
}
