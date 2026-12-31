import { ArrowLeft, Eye, FileText, Folder, History as HistoryIcon, Link2, RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useWindow, useWish } from '@/sdk';
import { baseName, display, folderOf } from '@/shared/names';
import { Badge, Breadcrumbs, Button, CodeBlock, Dialog, List, Notice, Page, Table, Time, Toolbar, View, type MenuItem } from '@/ui';
import { RestoreFiles } from './Restore.tsx';
import type { Browse, History, Kind, Peek, Seen } from './types.ts';
import { useGo } from './work.tsx';

/** A place in a copy. The path counts from the project or folder that was copied. */
export interface Spot { copy: string; kind: Kind; id: string; path: string }
const join = (a: string, b: string) => (a ? `${a}/${b}` : b);
const icons = { folder: Folder, file: FileText, link: Link2 };

/** A copy like a folder. */
export function BrowsePage({ copy, kind, part, path }: { copy: string; kind: Kind; part: string; path: string }) {
  const t = useT('bkp');
  const go = useGo();
  const { setParams } = useWindow();
  const [chosen, setChosen] = useState<string[]>([]);
  const [show, setShow] = useState<Seen>();
  const [bring, setBring] = useState<string[]>();
  const [past, setPast] = useState<string>();
  const state = useWish<Browse>('backups.browse', { copy, kind, id: part, ...(path && { path }) }, { keep: true });
  const to = (p: string) => { setChosen([]); setParams({ path: p || undefined }); };
  const steps = path ? path.split('/') : [];
  const mayRestore = can('backups.restore');
  const name = state.data ? (kind === 'folder' ? (state.data.part.dir ?? state.data.part.name) : state.data.part.name) : '';
  const open = (e: Seen) => (e.kind === 'folder' ? to(join(path, e.name)) : setShow(e));
  const menu = (l: Seen[]): MenuItem[] => {
    const one = l.length === 1 ? l[0]! : undefined;
    return [
      ...(one ? [{ label: t(one.kind === 'folder' ? 'browse.go' : 'browse.look'), icon: one.kind === 'folder' ? Folder : Eye, run: () => open(one) }] : []),
      ...(one?.kind === 'file' ? [{ label: t('history.open'), icon: HistoryIcon, run: () => setPast(join(path, one.name)) }] : []),
      ...(mayRestore ? [{ label: t('files.open'), icon: RotateCcw, run: () => setBring(l.map((e) => join(path, e.name))) }] : []),
    ];
  };
  return (
    <Page toolbar={
      <Toolbar label={t('browse.title')}>
        <Button icon={ArrowLeft} onClick={() => go({ copy })}>{t('browse.back')}</Button>
        <Breadcrumbs label={t('browse.where')} parts={[{ label: display(name) || '…', go: () => to('') }, ...steps.map((s, i) => ({ label: display(s), go: () => to(steps.slice(0, i + 1).join('/')) }))]} />
        <Toolbar.Space />
        {state.data && <span className="text-soft tabular-nums">{state.data.copy.name}</span>}
        {mayRestore && <Button variant="primary" icon={RotateCcw} onClick={() => setBring(chosen.length ? chosen.map((n) => join(path, n)) : path ? [path] : [])}>{chosen.length ? t('files.some', { count: chosen.length }) : t('files.all')}</Button>}
      </Toolbar>
    }>
      <View state={state} isEmpty={(d) => d.entries.length === 0} empty={{ title: t('browse.empty') }} partial={state.data?.partial ? { missing: t('browse.partial') } : null}>
        {(d) => (
          <Table<Seen> label={t('browse.title')} rows={d.entries} rowKey={(e) => e.name} scope={path} fileName={false} selectable selection={chosen} onSelection={setChosen} onOpen={open} menu={menu}
            summary={d.failed?.length ? t('browse.failed', { count: d.failed.length }) : t('browse.count', { count: d.entries.length })}
            columns={[
              { id: 'name', header: t('col.name'), value: (e) => display(e.name), cell: (e) => { const Icon = icons[e.kind]; return <span className="flex min-w-0 items-center gap-2"><Icon size={16} aria-hidden className="shrink-0 text-soft" /><span className="truncate">{display(e.name)}</span>{e.error && <Badge tone="danger">{t('browse.notThere')}</Badge>}{e.changed && <Badge tone="warning">{t('browse.changed')}</Badge>}</span>; } },
              { id: 'size', header: t('col.size'), value: (e) => (e.kind === 'file' ? e.size : null), cell: (e) => (e.kind === 'file' ? format.bytes(e.size) : ''), width: 100, align: 'end' },
              { id: 'changed', header: t('col.changed'), value: (e) => e.mtime, cell: (e) => <Time at={e.mtime} as="dateTime" />, width: 170, hideBelow: 560 },
            ]} />
        )}
      </View>
      {show && <Look spot={{ copy, kind, id: part, path: join(path, show.name) }} onClose={() => setShow(undefined)} onPast={() => { setPast(join(path, show.name)); setShow(undefined); }} onRestore={() => { setBring([join(path, show.name)]); setShow(undefined); }} />}
      {past !== undefined && <Dialog open size="large" onClose={() => setPast(undefined)} title={t('history.title', { name: display(baseName(past)) })}><Moments input={{ kind, id: part, path: past }} /></Dialog>}
      {bring && <RestoreFiles copy={copy} kind={kind} id={part} paths={bring} onClose={() => setBring(undefined)} />}
    </Page>
  );
}

function Look({ spot, onClose, onPast, onRestore }: { spot: Spot; onClose: () => void; onPast?: () => void; onRestore: () => void }) {
  const t = useT('bkp');
  const state = useWish<Peek>('backups.view', { ...spot });
  const name = display(baseName(spot.path));
  return (
    <Dialog open size="large" onClose={onClose} title={name} footer={<>{onPast && <Button icon={HistoryIcon} onClick={onPast}>{t('history.open')}</Button>}{can('backups.restore') && <Button variant="primary" icon={RotateCcw} onClick={onRestore}>{t('files.open')}</Button>}</>}>
      <View state={state} skeleton="text">
        {(d) => (
          <div className="flex flex-col gap-3">
            <p className="text-soft">{format.bytes(d.size)} · <Time at={d.mtime} as="dateTime" /></p>
            {d.changed && <Notice tone="warning">{t('look.changed')}</Notice>}
            {d.kind === 'link' ? <p>{t('look.link', { to: display(d.link ?? '') })}</p> : d.binary ? <p>{t('look.binary')}</p> : d.text ? <CodeBlock text={d.text} label={name} maxHeight="45dvh" /> : <p>{t('look.empty')}</p>}
            {d.cut && <p className="text-small text-soft">{t('look.cut')}</p>}
          </div>
        )}
      </View>
    </Dialog>
  );
}

/** The different states of one file, the newest first. A state that stayed the same for several copies appears once. */
function Moments({ input }: { input: { kind?: Kind; id?: string; path: string } }) {
  const t = useT('bkp');
  const state = useWish<History>('backups.history', input, { on: ['backup.finished', 'backup.key-changed'] });
  const [look, setLook] = useState<Spot>();
  const [bring, setBring] = useState<Spot>();
  return (
    <View state={state} isEmpty={(d) => d.moments.length === 0} empty={{ title: t('history.none'), body: t('history.noneBody') }} partial={state.data?.partial ? { missing: t('history.partial') } : null}>
      {(d) => (
        <>
          <List label={t('history.list')} items={d.moments} itemKey={(m) => `${m.copy} ${m.path}`} render={(m) => {
            const spot = { copy: m.copy, kind: m.kind, id: m.id, path: m.path };
            return (
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
                <span className="min-w-0 flex-1 basis-48">{m.gone ? t('history.gone', { time: format.dateTime(m.at) }) : t('history.since', { time: format.dateTime(m.at) })}{!m.gone && m.what !== 'folder' && <span className="block text-small text-soft">{t('history.facts', { size: format.bytes(m.size), time: format.dateTime(m.mtime) })}</span>}</span>
                {!m.gone && <span className="flex gap-2">{m.what === 'file' && <Button small icon={Eye} onClick={() => setLook(spot)}>{t('browse.look')}</Button>}{can('backups.restore') && <Button small icon={RotateCcw} onClick={() => setBring(spot)}>{t('files.open')}</Button>}</span>}
              </div>
            );
          }} />
          {look && <Look spot={look} onClose={() => setLook(undefined)} onRestore={() => { setBring(look); setLook(undefined); }} />}
          {bring && <RestoreFiles copy={bring.copy} kind={bring.kind} id={bring.id} paths={[bring.path]} onClose={() => setBring(undefined)} />}
        </>
      )}
    </View>
  );
}

/** Reached from the file manager with the path of a file on the server. */
export function HistoryPage({ file, onBack }: { file: string; onBack: () => void }) {
  const t = useT('bkp');
  return (
    <Page padded toolbar={<Toolbar label={t('history.list')}><Button icon={ArrowLeft} onClick={onBack}>{t('copies.back')}</Button></Toolbar>}>
      <h1 className="text-title font-semibold [overflow-wrap:anywhere]">{t('history.title', { name: display(baseName(file)) })}</h1>
      <p className="mb-4 text-soft [overflow-wrap:anywhere]">{t('history.in', { folder: display(folderOf(file) || '/') })}</p>
      <Moments input={{ path: file }} />
    </Page>
  );
}
