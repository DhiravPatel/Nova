import { ChartPie, File, Folder, FolderOpen, RefreshCw } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useT, type T } from '@/i18n';
import { format, isOver, listApps, openApp, useAction, useJob, useWindow, useWish, type Job } from '@/sdk';
import { Badge, Breadcrumbs, Button, Disclosure, Empty, JobProgress, List, Notice, Page, Section, Select, Split, Table, TextInput, Time, Toolbar, useSize, View, type Column, type MenuItem } from '@/ui';
import { areas, display, join } from './areas.ts';
import type { Area, Disk, SizeMap as Shape } from './types.ts';

type By = 'size' | 'growth' | 'age';
const titleOf = (t: T, a: Area) => (a.kind === 'rest' ? t('map.rest', { count: a.files }) : display(a.name));
const signed = (n: number) => `${n > 0 ? '+' : ''}${format.bytes(n)}`;

/** Folders by size, one step at a time down to the cause. */
export function SizeMap({ disks }: { disks: Disk[] | undefined }) {
  const t = useT('sto');
  const { params, setParams, phone } = useWindow();
  const root = typeof params.path === 'string' && params.path.startsWith('/') ? params.path : (disks?.find((d) => d.system)?.mount ?? '/');
  const by: By = params.by === 'growth' || params.by === 'age' ? params.by : 'size';
  const at = useMemo(() => (Array.isArray(params.at) ? params.at.map(String) : []), [params.at]);
  const [typed, setTyped] = useState<string | null>(null);
  const map = useWish<Shape>('disks.map', { path: root }, { keep: false });
  const job = useJob(map.data?.job);
  const start = useAction<{ path: string }, Job>('disks.map.start', { onDone: () => map.retry() });
  const counting = map.data?.state === 'running';
  const { retry } = map;
  useEffect(() => {
    // The job tells how far it is; the areas are asked for while it runs.
    if (!counting) return;
    const x = setInterval(retry, 1500);
    return () => clearInterval(x);
  }, [counting, retry]);
  const over = !!job && isOver(job);
  useEffect(() => { if (over) retry(); }, [over, retry]);

  const d = map.data;
  let area = d?.tree;
  const seen: string[] = [];
  for (const n of at) {
    const next = area?.inside?.find((a) => a.kind === 'folder' && a.name === n);
    if (!next) break;
    area = next;
    seen.push(n);
  }
  const here = seen.reduce(join, root);
  const list = useMemo(() => (area?.inside ?? []).toSorted((a, b) => (by === 'growth' ? (b.growth ?? 0) - (a.growth ?? 0) : by === 'age' ? a.newestAt.localeCompare(b.newestAt) : b.size - a.size)), [area, by]);
  const visit = (a: Area) => a.kind === 'folder' && a.inside?.length && setParams({ at: [...seen, a.name] });
  const count = (path: string) => { setParams({ path, at: undefined }); void start.run({ path }); };
  const files = listApps().some((a) => a.id === 'files');
  const menu = ([a]: Area[]): MenuItem[] => {
    if (!a || a.kind === 'rest') return [];
    const path = join(here, a.name);
    return [
      ...(a.inside?.length ? [{ label: t('map.into'), icon: FolderOpen, run: () => visit(a) }] : []),
      ...(files && a.label === 'trash' ? [{ label: t('map.openTrash'), icon: Folder, run: () => openApp('files', { tab: 'trash' }) }]
        : files ? [{ label: t('map.openFiles'), icon: Folder, run: () => openApp('files', a.kind === 'file' ? { path: here, show: a.name } : { path }) }] : []),
      ...(a.kind === 'folder' ? [{ label: t('map.countThis'), icon: RefreshCw, run: () => count(path) }] : []),
    ];
  };
  const columns: Column<Area>[] = [
    { id: 'name', header: t('name'), value: (a) => titleOf(t, a), cell: (a) => (
      <span className="flex min-w-0 items-center gap-2">
        {a.kind === 'file' ? <File size={16} aria-hidden className="shrink-0 text-soft" /> : <Folder size={16} aria-hidden className="shrink-0 text-soft" />}
        <span className="min-w-0 truncate" title={titleOf(t, a)}>{titleOf(t, a)}</span>{a.label && <Badge>{t(`label.${a.label}`)}</Badge>}
      </span>) },
    { id: 'size', header: t('size'), value: (a) => a.size, cell: (a) => format.bytes(a.size), align: 'end', width: 90, sortable: false },
    ...(d?.since ? [{ id: 'growth', header: t('growth'), value: (a: Area) => a.growth ?? 0, cell: (a: Area) => (a.growth === undefined ? '–' : signed(a.growth)), align: 'end' as const, width: 100, sortable: false }] : []),
    { id: 'age', header: t('changed'), value: (a) => a.newestAt, cell: (a) => <Time at={a.newestAt} />, width: 120, hideBelow: 460, sortable: false },
  ];
  // What the disk itself reports and the count did not see.
  const hidden = d?.done && d.used && d.tree ? Math.max(0, d.used - d.tree.size) : 0;

  const table = (
    <Table label={t('map.list', { folder: display(here) })} rows={list} rowKey={(a) => `${a.kind}:${a.name}`} columns={columns} sortedByServer sort={{ by, desc: by !== 'age' }} onSort={() => undefined} onOpen={visit} menu={menu} scope={here} fileName={t('map.fileName')}
      summary={t('map.summary', { size: format.bytes(area?.size ?? 0), count: area?.files ?? 0 })} />
  );
  return (
    <Page toolbar={
      <Toolbar label={t('tab.map')}>
        {(disks?.length ?? 0) > 1 && <Select small label={t('map.from')} value={disks!.some((x) => x.mount === root) ? root : ''} onChange={(path) => setParams({ path, at: undefined })} options={disks!.filter((x) => !x.silent).map((x) => ({ value: x.mount, label: display(x.mount) }))} />}
        <div className="flex min-w-40 flex-1 items-center gap-2" onKeyDown={(e) => e.key === 'Escape' && typed !== null && (e.stopPropagation(), setTyped(null))}>
          {typed === null
            ? <><Breadcrumbs label={t('map.path')} parts={[{ label: display(root), go: () => setParams({ at: undefined }) }, ...seen.map((n, i) => ({ label: display(n), go: () => setParams({ at: seen.slice(0, i + 1) }) }))]} /><Button small variant="quiet" onClick={() => setTyped(here)}>{t('map.other')}</Button></>
            : <TextInput mono autoFocus label={t('map.folder')} value={typed} onChange={setTyped} onEnter={() => { if (typed.startsWith('/')) setParams({ path: typed.replace(/(.)\/+$/, '$1'), at: undefined }); setTyped(null); }} />}
        </div>
        <span className="text-soft">{t('map.by')}</span>
        <Select small label={t('map.by')} value={by} onChange={(v) => setParams({ by: v === 'size' ? undefined : v }, { replace: true })} options={(['size', 'growth', 'age'] as By[]).map((v) => ({ value: v, label: t(`map.sort.${v}`) }))} />
        {d && d.state === 'done' && <Button icon={RefreshCw} busy={start.busy} onClick={() => count(root)}>{t('map.again')}</Button>}
      </Toolbar>}
      footer={d?.at && d.state === 'done' ? <span>{t('map.counted')} <Time at={d.at} />{d.since && <> · {t('map.compared')} <Time at={d.since} /></>}</span> : undefined}>
      <View state={map}>
        {(m) => (!m.tree
          ? m.state === 'running'
            ? <div className="p-(--pad)">{job ? <JobProgress job={job} /> : <p role="status">{t('map.starting')}</p>}</div>
            : <Empty icon={ChartPie} title={t('map.none', { folder: display(root) })} body={t('map.noneBody')} action={{ label: t('map.start'), icon: ChartPie, run: () => count(root) }} />
          : (
            <div className="flex h-full min-h-0 flex-col">
              {(m.state === 'running' || (m.unread ?? 0) > 0 || hidden > 0) && (
                <div className="flex shrink-0 flex-col gap-2 border-b border-line p-(--pad)">
                  {m.state === 'running' && job && <><JobProgress job={job} /><p className="text-small text-soft">{t('map.soFar')}</p></>}
                  {m.done && (m.unread ?? 0) > 0 && (
                    <Notice tone="warning" title={hidden ? t('map.unreadSize', { count: m.unread, size: format.bytes(hidden) }) : t('map.unread', { count: m.unread })}>
                      {format.list((m.unreadPaths ?? []).slice(0, 5).map(display))}
                    </Notice>
                  )}
                </div>
              )}
              {by === 'growth' && !m.since && m.done && <p role="status" className="shrink-0 px-(--pad) py-2 text-soft">{t('map.noGrowth')}</p>}
              <div className="min-h-0 flex-1">
                {!list.length ? <Empty title={t('map.nothing')} /> : phone ? table : <Split label={t('map.divide')} size={440} min={220} narrowBelow={620} detail start={<Picture list={list} total={area!.size} visit={visit} />} end={table} />}
              </div>
              {m.done && !seen.length && (m.crowded?.length ?? 0) > 0 && (
                <div className="max-h-48 shrink-0 overflow-auto border-t border-line px-(--pad) py-1">
                  <Disclosure title={t('crowded.title')}>
                    <Section title="" description={t('crowded.body')}><List label={t('crowded.title')} items={m.crowded!} itemKey={(c) => c.path} render={(c) => <span className="flex justify-between gap-3"><span className="min-w-0 [overflow-wrap:anywhere]">{display(c.path)}</span><span className="tabular-nums">{t('crowded.files', { count: c.files })}</span></span>} /></Section>
                  </Disclosure>
                </div>
              )}
            </div>
          ))}
      </View>
    </Page>
  );
}

/** The same numbers as the table beside it, as areas. One colour, because only the size matters; a mark in words names the meaning. */
function Picture({ list, total, visit }: { list: Area[]; total: number; visit: (a: Area) => void }) {
  const t = useT('sto');
  const box = useRef<HTMLDivElement>(null);
  const { width, height } = useSize(box);
  const [on, setOn] = useState<Area | null>(null);
  const boxes = useMemo(() => areas(list.toSorted((a, b) => b.size - a.size).slice(0, 60), (a) => a.size, width, height), [list, width, height]);
  return (
    <div className="flex h-full flex-col p-2">
      <div ref={box} aria-hidden className="relative min-h-0 flex-1 overflow-hidden" onPointerLeave={() => setOn(null)}>
        {boxes.map(({ item: a, x, y, w, h }) => (
          <div key={`${a.kind}:${a.name}`} onPointerEnter={() => setOn(a)} onClick={() => visit(a)} className="absolute p-px" style={{ left: x, top: y, width: w, height: h }}>
            <div className={`h-full overflow-hidden rounded-sm border px-1.5 py-1 text-small leading-tight ${on === a ? 'border-accent' : 'border-accent/40'} ${a.kind === 'rest' ? 'bg-sunken' : 'bg-tint'} ${a.inside?.length ? 'cursor-pointer' : ''}`}>
              {w > 56 && h > 24 && <div className="truncate">{titleOf(t, a)}</div>}
              {w > 56 && h > 42 && <div className="truncate text-soft tabular-nums">{format.bytes(a.size)}</div>}
              {w > 90 && h > 60 && a.label && <div className="truncate text-soft">{t(`label.${a.label}`)}</div>}
            </div>
          </div>
        ))}
      </div>
      <p aria-hidden className="min-h-6 shrink-0 truncate pt-1 text-small text-soft">
        {on ? t('map.pointed', { name: titleOf(t, on), size: format.bytes(on.size), share: format.percent(total ? on.size / total : 0), count: on.files }) : t('map.hint')}
      </p>
    </div>
  );
}
