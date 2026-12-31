import { ArrowUp, ClipboardPaste, Copy, Database, Download, ExternalLink, Eye, File, FileArchive, FileImage, FileText, Folder, FolderInput, FolderSymlink, History, Link2, Lock, Pencil, Plus, Scissors, ShieldCheck, SquareTerminal, TextCursorInput, Trash2, type LucideIcon, Upload, View as ViewIcon } from 'lucide-react';
import { createElement, useCallback, useEffect, useMemo, useState, type ClipboardEvent, type DragEvent, type KeyboardEvent } from 'react';
import { useT } from '@/i18n';
import { can, copyText, downloadUrl, format, notify, notifyFault, openApp, useShortcut, useWindow, useWish, wish } from '@/sdk';
import { Breadcrumbs, Button, Checkbox, Empty, FileButton, IconButton, Menu, Notice, Page, Popover, SearchInput, Split, Table, TextInput, Tiles, Time, Toolbar, View, type Column, type MenuItem } from '@/ui';
import { FolderTree, NewDialog } from './dialogs.tsx';
import { useFolder } from './folder.ts';
import { baseOf, display, ending, isFolder, join, parentOf, steps } from './names.ts';
import { Preview } from './Preview.tsx';
import { clipboard } from './state.ts';
import type { Entry, Place, Prefs, SortBy } from './types.ts';
import { fromDrop, fromInput, start } from './uploads.ts';
import { has, type Task, type Work } from './work.tsx';

const usual: Prefs = { view: 'list', sort: 'name', descending: false, mixed: false };
const DRAG = 'application/x-nova-files';
const pictures = /^\.(png|jpe?g|gif|webp|avif|bmp|ico)$/;
const archives = /^\.(zip|tar|tgz|gz|xz|bz2|zst|7z|tar\.\w+)$/;
const texts = /^\.(txt|md|log|csv|json|ya?ml|toml|ini|conf|cfg|env|sh|py|js|ts|tsx|jsx|go|rs|php|rb|java|c|h|cpp|css|html?|xml|sql)$/;

export function iconOf(e: Entry): LucideIcon {
  if (e.kind === 'link') return e.targetKind === 'folder' ? FolderSymlink : Link2;
  if (isFolder(e)) return Folder;
  const x = ending(e.name);
  return pictures.test(x) ? FileImage : archives.test(x) ? FileArchive : texts.test(x) ? FileText : File;
}

/** Items that were made or renamed and are chosen as soon as they appear. */
export interface Made { folder: string; names: string[] }

export function Browser({ work, open, busy, isNew, closeNew, made, setMade }: { work: Work; open: (t: Task) => void; busy: boolean; isNew: boolean; closeNew: () => void; made: Made | null; setMade: (m: Made | null) => void }) {
  const t = useT('fil');
  const w = useWindow();
  const { params, setParams, setTitle } = w;
  const places = useWish<Place[]>('files.places', {}, { keep: true });
  const home = places.data?.find((p) => p.kind === 'home')?.path ?? (places.data || places.fault ? '/' : '');
  const path = typeof params.path === 'string' && params.path.startsWith('/') ? params.path : home;
  const filter = String(params.filter ?? '');
  const show = typeof params.show === 'string' ? params.show : null;

  const stored = useWish<{ usual?: Prefs; pictures?: Prefs; hidden: boolean }>('files.prefs', {}, { keep: true });
  const [now, setNow] = useState<Record<string, Prefs>>({});
  // "Remembered for each folder type": folders with mostly pictures have a view of their own.
  const [kind, setKind] = useState<'usual' | 'pictures'>('usual');
  const prefs = now[kind] ?? stored.data?.[kind] ?? (kind === 'pictures' ? { ...usual, view: 'grid' } : usual);
  const put = (p: Partial<Prefs>) => {
    const next = { ...prefs, ...p };
    setNow((n) => ({ ...n, [kind]: next }));
    void wish('files.prefs.set', { kind, ...next }).catch(notifyFault);
  };
  // The setting of the person; a new item with a dot shows them until the folder is left.
  const [always, setAlways] = useState<boolean | null>(null);
  const hidden = params.hidden === true || (always ?? stored.data?.hidden ?? false);
  const setHidden = (v: boolean) => {
    setAlways(v);
    if (params.hidden) setParams({ hidden: undefined }, { replace: true });
    void wish('files.prefs.set', { hidden: v }).catch(notifyFault);
  };
  const look = { path, filter, hidden, sort: prefs.sort, descending: prefs.descending, mixed: prefs.mixed };
  const folder = useFolder(look, !!path && (!!stored.data || !!stored.fault));
  const { page, entries, fault } = folder;

  useEffect(() => {
    if (!page || page.partial) return;
    const files = page.entries.filter((e) => e.kind === 'file');
    setKind(files.length > 3 && files.filter((e) => pictures.test(ending(e.name))).length > files.length * 0.7 ? 'pictures' : 'usual');
  }, [page?.path]); // eslint-disable-line react-hooks/exhaustive-deps -- judged once for each folder
  useEffect(() => setTitle(path ? display(baseOf(path)) : ''), [path, setTitle]);

  const [selection, setSelection] = useState<string[]>([]);
  const go = useCallback((to: string, more: Record<string, unknown> = {}) => {
    setSelection([]);
    setParams({ path: to, filter: undefined, show: undefined, hidden: undefined, ...more });
  }, [setParams]);
  useEffect(() => {
    if (made?.folder !== path || !entries.some((e) => e.name === made.names[0])) return;
    setSelection(made.names);
    setMade(null);
  }, [entries, made, path, setMade]);
  useEffect(() => {
    if (fault?.code !== 'FIL-01-E2') return;
    const parent = String(fault.data?.['parent'] ?? '/');
    if (parent === path) return;
    notify({ tone: 'warning', text: fault.message, body: t('gone.parent', { folder: display(parent) }), key: 'gone' });
    setParams({ path: parent, show: undefined }, { replace: true });
  }, [fault, path, setParams, t]);

  const byName = useMemo(() => new Map(entries.map((e) => [e.name, e])), [entries]);
  const chosen = selection.map((n) => byName.get(n)).filter((e) => !!e);
  const full = (e: Entry) => join(path, e.name);
  const select = (keys: string[]) => {
    setSelection(keys);
    if (show !== null && keys.length === 1 && keys[0] !== show) setParams({ show: keys[0] }, { replace: true });
  };
  const visit = (e: Entry) => (isFolder(e) ? go(full(e)) : setParams({ show: e.name }));
  const rename = (l: Entry[]) => l.length && can('files.write') && open({ is: 'rename', folder: path, names: l.map((e) => e.name) });
  const paste = (to = path) => {
    const c = clipboard.get();
    if (c) work.transfer(c.paths, to, c.move);
  };
  const upload = (to: string, items: ReturnType<typeof fromInput>, keepTimes = false) => {
    if (!items.length) return;
    if (!can('files.write')) return void notify({ tone: 'warning', text: t('upload.notAllowed') });
    start(to, items, keepTimes);
  };

  const menu = (l: Entry[]): MenuItem[] => {
    const paths = l.map(full);
    const one = l.length === 1 ? l[0]! : null;
    const guarded = l.some((e) => e.protected) ? t('do.protected') : undefined;
    const write = can('files.write');
    const erase: MenuItem[] = can('files.delete') ? [{ label: t('do.delete'), icon: Trash2, danger: true, keys: 'shift+Delete', disabledReason: guarded, run: () => work.deleteNow(paths) }] : [];
    const change: MenuItem[] = write ? [
      { label: t('do.trash'), icon: Trash2, keys: 'Delete', disabledReason: guarded, run: () => work.trash(paths) },
      { label: t('do.send'), icon: FolderInput, run: () => open({ is: 'send', paths, move: false }) },
      { label: t('do.rename'), icon: TextCursorInput, keys: 'F2', disabledReason: guarded, run: () => rename(l) },
    ] : [];
    return [
      ...(one ? [
        { label: t('do.open'), icon: isFolder(one) ? Folder : Eye, keys: 'Enter', run: () => visit(one) },
        ...(isFolder(one) ? [{ label: t('do.openNew'), icon: ExternalLink, run: () => openApp('files', { path: full(one) }, { newWindow: true }) }] : has('editor') ? [{ label: t('do.edit'), icon: Pencil, run: () => work.edit(full(one)) }] : []),
        ...(isFolder(one) && has('terminal') && can('terminal.use') ? [{ label: t('do.terminal'), icon: SquareTerminal, run: () => work.terminal(full(one)) }] : []),
      ] as MenuItem[] : []),
      { label: t('do.download'), icon: Download, run: () => work.fetch(paths) },
      ...(one && !isFolder(one) && /\.(db|db3|sqlite3?)$/i.test(one.name) && has('databases') && can('databases.read') ? [{ label: t('do.database'), icon: Database, run: () => openApp('databases', { file: full(one), db: undefined, query: undefined, restore: undefined, admit: undefined, connect: undefined, install: undefined, tab: undefined, schema: undefined, table: undefined }) }] : []),
      ...(one && has('backups') && can('backups.read') ? [{ label: t('do.versions'), icon: History, run: () => openApp('backups', { file: full(one), copy: undefined, kind: undefined, part: undefined, path: undefined, plan: undefined, project: undefined, start: undefined }) }] : []),
      ...change,
      'divider',
      ...(write ? [
        { label: t('do.copy'), icon: Copy, keys: 'mod+c', run: () => work.keep(paths, false) },
        { label: t('do.cut'), icon: Scissors, keys: 'mod+x', disabledReason: guarded, run: () => work.keep(paths, true) },
        ...(one && isFolder(one) && clipboard.get() ? [{ label: t('do.pasteInto'), icon: ClipboardPaste, run: () => paste(full(one)) }] : []),
      ] as MenuItem[] : []),
      { label: t('do.copyPath', { count: l.length }), run: async () => notify({ text: (await copyText(paths.map(display).join('\n'))) ? t('do.pathCopied', { count: l.length }) : t('do.pathNotCopied'), key: 'copy' }) },
      ...(erase.length ? ['divider' as const, ...erase] : []),
    ];
  };

  const calm = !busy;
  useShortcut('alt+ArrowUp', t('key.up'), () => path !== '/' && go(parentOf(path)), calm);
  useShortcut('F2', t('key.rename'), () => rename(chosen), calm);
  useShortcut('Delete', t('key.trash'), () => chosen.length && can('files.write') && work.trash(chosen.map(full)), calm);
  useShortcut('shift+Delete', t('key.delete'), () => chosen.length && can('files.delete') && work.deleteNow(chosen.map(full)), calm);
  useShortcut('alt+shift+n', t('key.new'), () => can('files.write') && open({ is: 'new' }), calm);

  const onKey = (e: KeyboardEvent, at: Entry | undefined, l: Entry[]) => {
    const mod = (e.ctrlKey || e.metaKey) && !e.shiftKey && !e.altKey;
    const them = l.length ? l : at ? [at] : [];
    if (e.key === ' ' && !mod && at) {
      if (show === at.name) setParams({ show: undefined }, { replace: true });
      else setParams({ show: at.name }, { replace: show !== null });
      return true;
    }
    if (e.key === 'Backspace' && path !== '/') return go(parentOf(path)), true;
    if (!mod || !them.length || getSelection()?.toString()) return false;
    if (e.key === 'c') return work.keep(them.map(full), false), true;
    if (e.key === 'x' && can('files.write')) return work.keep(them.map(full), true), true;
    return false;
  };
  const onPaste = (e: ClipboardEvent) => {
    if (busy || (e.target as HTMLElement).closest('input, textarea') || !can('files.write')) return;
    if (e.clipboardData.files.length) {
      e.preventDefault();
      const at = new Date().toISOString().slice(0, 19).replace('T', ' ').replaceAll(':', '-');
      // Pasted pictures are all called image.png.
      return upload(path, [...e.clipboardData.files].map((f) => ({ path: f.name === 'image.png' ? t('upload.pasted', { at }) : f.name, file: f })));
    }
    paste();
  };

  const [over, setOver] = useState<string | null>(null);
  const targetOf = (e: DragEvent) => {
    const k = (e.target as HTMLElement).closest<HTMLElement>('[data-key]')?.dataset['key'];
    const hit = k === undefined ? undefined : byName.get(k);
    return hit && isFolder(hit) ? full(hit) : path;
  };
  const drop = {
    onDragOver: (e: DragEvent) => {
      const own = e.dataTransfer.types.includes(DRAG);
      if ((!own && !e.dataTransfer.types.includes('Files')) || !can('files.write')) return;
      e.preventDefault();
      e.dataTransfer.dropEffect = own && !(e.ctrlKey || e.altKey) ? 'move' : 'copy';
      setOver(targetOf(e));
    },
    onDragLeave: (e: DragEvent) => { if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setOver(null); },
    onDrop: (e: DragEvent) => {
      const to = targetOf(e);
      setOver(null);
      const own = e.dataTransfer.getData(DRAG);
      if (!own && !e.dataTransfer.files.length && !e.dataTransfer.items.length) return;
      e.preventDefault();
      if (!own) return void fromDrop(e.dataTransfer).then((items) => upload(to, items), notifyFault);
      const paths = JSON.parse(own) as string[];
      if (!paths.includes(to)) work.transfer(paths, to, !(e.ctrlKey || e.altKey));
    },
  };
  const onDrag = (e: DragEvent, l: Entry[]) => {
    e.dataTransfer.setData(DRAG, JSON.stringify(l.map(full)));
    e.dataTransfer.effectAllowed = 'copyMove';
  };

  const columns: Column<Entry>[] = [
    { id: 'name', header: t('name'), value: (e) => display(e.name), cell: (e) => <Name e={e} /> },
    { id: 'size', header: t('size'), value: (e) => (isFolder(e) ? null : e.size), cell: (e) => (isFolder(e) ? '–' : format.bytes(e.size)), align: 'end', width: 100 },
    { id: 'date', header: t('changed'), value: (e) => e.modifiedAt, cell: (e) => <Time at={e.modifiedAt} />, width: 150 },
    { id: 'kind', header: t('kind'), value: (e) => kindOf(t, e), width: 110, hideBelow: 640 },
    { id: 'owner', header: t('owner'), value: (e) => e.owner, width: 110, hideBelow: 760, sortable: false },
  ];
  const sort = { by: prefs.sort, desc: prefs.descending };
  const setSort = (s: { by: string; desc: boolean } | null) => put(s ? { sort: s.by as SortBy, descending: s.desc } : { sort: 'name', descending: false });
  const summary = page && [t('count', { count: page.total }), page.hiddenCount ? t('hiddenCount', { count: page.hiddenCount }) : ''].filter(Boolean).join(' · ');
  const tile = { items: entries, itemKey: (e: Entry) => e.name, name: (e: Entry) => display(e.name), selection, onSelection: select, onOpen: visit, menu, onEnd: folder.more, onKey, onDrag };
  const label = t('list', { folder: display(path) });

  const list = (
    <div className="h-full min-h-0" onPaste={onPaste} {...drop}>
      <div className={`flex h-full min-h-0 flex-col ${over ? 'outline-2 -outline-offset-2 outline-accent' : ''}`}>
        {over && <p role="status" className="shrink-0 bg-tint px-(--pad) py-1 text-small">{t('drop', { folder: display(baseOf(over)) })}</p>}
        {page?.slow && <div className="p-2"><Notice tone="warning" title={t('slow')} action={has('disks') ? { label: t('slowCheck'), run: () => openApp('disks') } : undefined}>{t('slowNote')}</Notice></div>}
        {folder.polling && <p role="status" className="shrink-0 px-(--pad) py-1 text-small text-soft">{t('polling')}</p>}
        <div className="min-h-0 flex-1">
          {fault?.code === 'FIL-01-E1' ? <Locked fault={fault} path={path} up={() => go(parentOf(path))} work={work} /> : (
            <View state={{ data: page && page.path === path ? page : undefined, fault: fault?.code === 'FIL-01-E2' ? null : fault, loading: folder.loading, retry: folder.retry }}
              isEmpty={(p) => p.total === 0 && !p.partial} search={{ text: filter, clear: () => setParams({ filter: undefined }) }}
              empty={{ icon: Folder, title: t('empty.title'), body: page?.hiddenCount ? t('empty.hidden', { count: page.hiddenCount }) : page?.writable && can('files.write') ? t('empty.body') : t('empty.readOnly'),
                action: page?.hiddenCount ? { label: t('hidden'), run: () => setHidden(true) } : page?.writable && can('files.write') ? { label: t('new.title'), icon: Plus, run: () => open({ is: 'new' }) } : undefined }}>
              {() => (prefs.view === 'list'
                ? <Table label={label} rows={entries} rowKey={(e) => e.name} columns={columns} selectable selection={selection} onSelection={select} onOpen={visit} menu={menu} onKey={onKey} onDrag={onDrag}
                    sort={sort} onSort={setSort} sortedByServer onEnd={folder.more} summary={summary} fileName={false} scope={`${path}?${filter}`} />
                : (
                  <div className="flex h-full min-h-0 flex-col">
                    <div className="min-h-0 flex-1 p-1">
                      {prefs.view === 'grid'
                        ? <Tiles {...tile} key="grid" label={label} width={128} height={124} render={(e) => <Tile e={e} path={full(e)} />} />
                        : <Tiles {...tile} key="columns" label={label} width={240} height={34} render={(e) => <div className="flex h-full items-center px-2"><Name e={e} /></div>} />}
                    </div>
                    <div className="flex min-h-9 shrink-0 flex-wrap items-center gap-2 border-t border-line px-3 text-small text-soft">
                      {selection.length ? <><span role="status" className="text-ink">{t('selected', { count: selection.length })}</span><Menu trigger={<Button small variant="quiet">{t('do.menu')}</Button>} items={() => menu(chosen)} /></> : summary}
                    </div>
                  </div>
                ))}
            </View>
          )}
        </div>
      </div>
    </div>
  );

  const disk = page?.disk;
  return (
    <Page
      toolbar={<Bar path={path} go={go} filter={filter} setFilter={(v) => setParams({ filter: v || undefined }, { replace: true })} prefs={prefs} put={put} hidden={hidden} setHidden={setHidden}
        writable={!!page?.writable && can('files.write')} upload={(items, keep) => upload(path, items, keep)} create={() => open({ is: 'new' })} paste={paste} />}
      footer={disk && (
        <span className="flex flex-wrap items-center gap-x-3">
          <span className={disk.nearlyFull ? 'text-warning' : ''}>{t(disk.nearlyFull ? 'disk.nearlyFull' : 'disk.free', { free: format.bytes(disk.free), total: format.bytes(disk.total) })}</span>
          {disk.readOnly && <span>{t('disk.readOnly')}</span>}
          {has('disks') && <Button small variant="quiet" onClick={() => openApp('disks', { path })}>{t('disk.look')}</Button>}
        </span>
      )}>
      <Split label={t('tree.size')} size={200} detail start={<FolderTree label={t('tree.label')} selected={path} onSelect={(p) => p !== path && go(p)} />} narrowBelow={760}
        end={show === null ? list : (
          <Split label={t('preview.size')} size={440} min={240} detail start={list} end={<Preview path={join(path, show)} work={work} onClose={() => setParams({ show: undefined })} />} />
        )} />
      {isNew && <NewDialog folder={path} entries={entries} onClose={closeNew} onOpen={(p) => { const e = byName.get(baseOf(p)); if (e && parentOf(p) === path) visit(e); else go(parentOf(p), { show: baseOf(p) }); }} onMade={(p, k, dot) => {
        if (dot) setParams({ hidden: true }, { replace: true });
        if (parentOf(p) !== path) return go(k === 'folder' ? p : parentOf(p));
        setMade({ folder: path, names: [baseOf(p)] });
        if (k !== 'folder' && has('editor')) work.edit(p);
      }} />}
    </Page>
  );
}

const kindOf = (t: (k: string, v?: Record<string, string>) => string, e: Entry) => {
  if (e.kind !== 'file') return t(`kinds.${e.kind}`);
  const x = ending(e.name).slice(1);
  return x ? t('kinds.ending', { ending: display(x).toUpperCase() }) : t('kinds.file');
};

function Name({ e }: { e: Entry }) {
  const t = useT('fil');
  return (
    <span className="flex min-w-0 items-center gap-2">
      {createElement(iconOf(e), { size: 18, 'aria-hidden': true, className: `shrink-0 ${isFolder(e) ? 'text-accent' : 'text-soft'}` })}
      <span className="min-w-0 truncate" title={display(e.name)}>{display(e.name)}</span>
      {e.target !== undefined && <span className="min-w-0 truncate text-small text-soft">{e.targetKind ? t('link', { target: display(e.target) }) : t('linkBroken', { target: display(e.target) })}</span>}
      {e.locked && <Lock size={14} role="img" aria-label={t('mark.locked')} className="shrink-0 text-soft" />}
      {e.protected && <ShieldCheck size={14} role="img" aria-label={t('mark.protected')} className="shrink-0 text-soft" />}
      {e.mount && <span className="shrink-0 text-small text-soft">{t('mark.mount')}</span>}
    </span>
  );
}

const SMALL_PICTURE = 3e6;
function Tile({ e, path }: { e: Entry; path: string }) {
  const [broken, setBroken] = useState(false);
  const picture = iconOf(e) === FileImage && !e.locked && e.size > 0 && e.size < SMALL_PICTURE && !broken;
  return (
    <div className="flex h-full flex-col items-center justify-center gap-1 p-2 text-center">
      {picture
        ? <img alt="" loading="lazy" draggable={false} src={`${downloadUrl('files.view', { path })}&v=${encodeURIComponent(e.version)}`} onError={() => setBroken(true)} className="h-16 max-w-full rounded-sm object-contain" />
        : createElement(iconOf(e), { size: 40, strokeWidth: 1.25, 'aria-hidden': true, className: isFolder(e) ? 'text-accent' : 'text-soft' })}
      <span className="line-clamp-2 w-full text-small [overflow-wrap:anywhere]" title={display(e.name)}>{display(e.name)}</span>
    </div>
  );
}

function Locked({ fault, path, up, work }: { fault: { message: string; next?: string; data?: Record<string, unknown> }; path: string; up: () => void; work: Work }) {
  const t = useT('fil');
  const d = fault.data ?? {};
  return (
    <Empty icon={Lock} title={fault.message}
      body={<>{!!d['owner'] && <p>{t('locked.facts', { owner: String(d['owner']), group: String(d['group'] ?? ''), mode: String(d['mode'] ?? '') })}</p>}<p className="mt-2">{fault.next}</p></>}
      action={path === '/' ? undefined : { label: t('locked.up'), icon: ArrowUp, run: up }}
      more={has('terminal') && can('terminal.use') ? { label: t('locked.terminal'), icon: SquareTerminal, run: () => work.terminal(parentOf(path)) } : undefined} />
  );
}

function Bar({ path, go, filter, setFilter, prefs, put, hidden, setHidden, writable, upload, create, paste }: {
  path: string; go: (p: string) => void; filter: string; setFilter: (v: string) => void; prefs: Prefs; put: (p: Partial<Prefs>) => void; hidden: boolean; setHidden: (v: boolean) => void;
  writable: boolean; upload: (items: ReturnType<typeof fromInput>, keepTimes: boolean) => void; create: () => void; paste: () => void;
}) {
  const t = useT('fil');
  const clip = clipboard.use();
  const [typing, setTyping] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [times, setTimes] = useState(false);
  const send = (f: globalThis.File[]) => { setAdding(false); upload(fromInput(f), times); };
  const sorts: SortBy[] = ['name', 'size', 'date', 'kind'];
  const known = steps(path || '/');
  return (
    <Toolbar label={t('app.title')}>
      <IconButton icon={ArrowUp} label={t('key.up')} keys="alt+ArrowUp" disabledReason={path === '/' ? t('atRoot') : undefined} onClick={() => go(parentOf(path))} />
      <div className="flex min-w-40 flex-1 items-center" onKeyDown={(e) => e.key === 'Escape' && typing !== null && (e.stopPropagation(), setTyping(null))} onBlur={(e) => !e.currentTarget.contains(e.relatedTarget) && setTyping(null)}>
        {typing === null
          ? <><Breadcrumbs label={t('path.label')} parts={known.map((p) => ({ label: p === '/' ? t('tree.root') : display(baseOf(p)), go: () => go(p) }))} /><IconButton small plain icon={TextCursorInput} label={t('path.type')} onClick={() => setTyping(path)} /></>
          : <TextInput mono autoFocus label={t('path.type')} value={typing} onChange={setTyping} onEnter={() => { if (typing.startsWith('/')) go(typing.replace(/(.)\/+$/, '$1')); setTyping(null); }} />}
      </div>
      <div className="w-44"><SearchInput label={t('filter')} value={filter} onChange={setFilter} /></div>
      <Menu align="end" trigger={<IconButton icon={ViewIcon} label={t('view.label')} />} items={() => [
        ...(['list', 'grid', 'columns'] as const).map((v) => ({ label: t(`view.${v}`), checked: prefs.view === v, run: () => put({ view: v }) })),
        'divider',
        ...sorts.map((s) => ({ label: t(`sort.${s}`), checked: prefs.sort === s, run: () => put({ sort: s }) })),
        { label: t('sort.descending'), checked: prefs.descending, run: () => put({ descending: !prefs.descending }) },
        'divider',
        { label: t('sort.foldersFirst'), checked: !prefs.mixed, run: () => put({ mixed: !prefs.mixed }) },
        { label: t('hidden'), checked: hidden, run: () => setHidden(!hidden) },
      ]} />
      {clip && writable && <Button icon={ClipboardPaste} onClick={() => paste()}>{t('do.paste', { count: clip.paths.length })}</Button>}
      {writable && (
        <>
          <Popover label={t('upload.title')} align="end" open={adding} onOpenChange={setAdding} trigger={<Button icon={Upload}>{t('upload.title')}</Button>}>
            <div className="flex flex-col gap-3">
              <p className="text-soft">{t('upload.hint')}</p>
              <div className="flex flex-wrap gap-2"><FileButton multiple onFiles={send} variant="primary">{t('upload.files')}</FileButton><FileButton folder onFiles={send}>{t('upload.folder')}</FileButton></div>
              <Checkbox label={t('upload.keepTimes')} hint={t('upload.keepTimesHint')} checked={times} onChange={setTimes} />
            </div>
          </Popover>
          <Button icon={Plus} variant="primary" onClick={create}>{t('new.short')}</Button>
        </>
      )}
    </Toolbar>
  );
}
