import { Download, Eye, FileText, Info, PackageOpen, Pencil, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { can, downloadUrl, format, useStream, useWish, wish, toFault, type NovaFault } from '@/sdk';
import { Badge, Button, Checkbox, Code, CodeBlock, Empty, FaultNotice, IconButton, List, Notice, Select, Toolbar, View } from '@/ui';
import { Facts } from './dialogs.tsx';
import { display, isFolder } from './names.ts';
import type { Preview as Shape } from './types.ts';
import { has, name, type Task, type Work } from './work.tsx';

const FIRST = 2_000_000;
const encodings = ['utf-8', 'utf-16le', 'utf-16be', 'windows-1252', 'iso-8859-1'];

/** One file at a glance. Only text and pictures are drawn; everything else is described. */
export function Preview({ path, work, open, onClose }: { path: string; work: Work; open: (t: Task) => void; onClose: () => void }) {
  const t = useT('fil');
  const [encoding, setEncoding] = useState('');
  const input = { path, limit: FIRST, ...(encoding ? { encoding } : {}) };
  const file = useWish<Shape>('files.preview', input, { on: ['file.*'], keep: true });
  // While the next file is read, the former one stays, but not under the wrong name.
  const state = file.data && file.data.name !== path.slice(path.lastIndexOf('/') + 1) ? { ...file, data: undefined, loading: true } : file;
  const f = state.data;
  return (
    <section aria-label={t('preview.label', { name: name(path) })} className="flex h-full min-h-0 flex-col">
      <Toolbar label={t('preview.label', { name: name(path) })}>
        <h2 className="min-w-0 flex-1 truncate font-semibold" title={display(path)}>{name(path)}</h2>
        {f?.is === 'text' && has('editor') && <IconButton icon={Pencil} label={t('do.edit')} onClick={() => work.edit(path)} />}
        <IconButton icon={Info} label={t('do.facts')} onClick={() => open({ is: 'facts', paths: [path] })} />
        <IconButton icon={Download} label={t('do.download')} onClick={() => work.fetch([path])} />
        <IconButton icon={X} label={t('preview.close')} onClick={onClose} />
      </Toolbar>
      <div className="min-h-0 flex-1">
        <View state={state} skeleton="text">{(p) => <Content key={path + p.is} p={p} path={path} encoding={encoding} setEncoding={setEncoding} work={work} ask={open} />}</View>
      </div>
    </section>
  );
}

function Content({ p, path, encoding, setEncoding, work, ask }: { p: Shape; path: string; encoding: string; setEncoding: (e: string) => void; work: Work; ask: (t: Task) => void }) {
  const t = useT('fil');
  const [broken, setBroken] = useState(false);
  const [open, setOpen] = useState<Shape | null>(null);
  const [fault, setFault] = useState<NovaFault | null>(null);
  const [asked, setAsked] = useState(false);
  const shown = open ?? p;
  const reveal = async () => {
    setAsked(true);
    try {
      setOpen(await wish<Shape>('files.reveal', { path, limit: FIRST, ...(encoding ? { encoding } : {}) }));
      setFault(null);
    } catch (e) {
      setFault(toFault(e));
    }
    setAsked(false);
  };
  const facts = <div className="border-t border-line p-(--pad)"><Facts e={p} /></div>;
  const fetchIt = { label: t('do.download'), icon: Download, run: () => work.fetch([path]) };
  switch (shown.is) {
    case 'text':
      return <Text p={shown} path={path} encoding={encoding} setEncoding={setEncoding} live={!open} facts={facts} />;
    case 'secret':
      return (
        <div>
          <div className="flex flex-col gap-3 p-(--pad)">
            <Notice tone="warning" title={t('preview.secret')} action={{ label: t('preview.reveal'), icon: Eye, run: reveal }}>{t('preview.secretNote')}</Notice>
            {asked && <p role="status" className="text-soft">{t('preview.reading')}</p>}
            {fault && <FaultNotice fault={fault} />}
            {p.text && <CodeBlock wrap label={t('preview.covered')} text={p.text} maxHeight="none" />}
          </div>
          {facts}
        </div>
      );
    case 'image':
      return broken
        ? <div><Empty title={t('preview.broken')} body={t('preview.brokenNote', { size: format.bytes(p.size), type: p.type })} action={fetchIt} />{facts}</div>
        : (
          <div>
            <div className="flex min-h-48 items-center justify-center bg-sunken p-(--pad)">
              <img alt={t('preview.image', { name: name(path) })} src={`${downloadUrl('files.view', { path })}&v=${encodeURIComponent(p.version)}`} onError={() => setBroken(true)} className="max-h-[60vh] max-w-full object-contain" />
            </div>
            {facts}
          </div>
        );
    case 'archive':
      return (
        <div>
          <p className="px-(--pad) py-2 text-soft">{t(p.more ? 'preview.archiveMore' : 'preview.archive', { count: p.items?.length ?? 0, type: p.type })}</p>
          {can('files.write') && <div className="px-(--pad) pb-2"><Button icon={PackageOpen} onClick={() => ask({ is: 'extract', path })}>{t('do.extract')}</Button></div>}
          <List label={t('preview.archiveList')} items={p.items ?? []} itemKey={(i) => i.name} render={(i) => (
            <span className="flex items-center justify-between gap-3"><span className="min-w-0 [overflow-wrap:anywhere]">{display(i.name)}</span>
              {i.unsafe ? <Badge tone="warning">{t('preview.unsafe')}</Badge> : <span className="flex items-center gap-2">{!i.folder && <span className="text-soft tabular-nums">{format.bytes(i.size)}</span>}{can('files.write') && <IconButton small plain icon={PackageOpen} label={t('unpack.this', { name: display(i.name) })} onClick={() => ask({ is: 'extract', path, only: [i.name] })} />}</span>}</span>
          )} />
          {facts}
        </div>
      );
    case 'empty':
      return <div><Empty icon={FileText} title={t('preview.empty')} action={has('editor') && can('files.write') ? { label: t('do.edit'), icon: Pencil, run: () => work.edit(path) } : undefined} />{facts}</div>;
    case 'folder':
    case 'special':
      return <div><p className="p-(--pad) text-soft">{t(`preview.${isFolder(p) ? 'folder' : 'special'}`)}</p>{facts}</div>;
    default:
      return <div><Empty icon={FileText} title={t('preview.binary')} body={p.type} action={fetchIt} />{facts}</div>;
  }
}

function Text({ p, path, encoding, setEncoding, live, facts }: { p: Shape; path: string; encoding: string; setEncoding: (e: string) => void; live: boolean; facts: React.ReactNode }) {
  const t = useT('fil');
  const [follow, setFollow] = useState(false);
  const [added, setAdded] = useState('');
  const [more, setMore] = useState<{ text: string; end: number } | null>(null);
  const [fault, setFault] = useState<NovaFault | null>(null);
  const [busy, setBusy] = useState(false);
  const end = useRef<HTMLDivElement>(null);
  const [from] = useState(() => ({ at: p.size }));
  const tail = useStream<{ text: string; size: number; reset?: boolean }>('files.follow', { path, from: from.at }, (m) => {
    from.at = m.size;
    // A long wait must not fill the memory of the page.
    setAdded((a) => (m.reset ? m.text : (a + m.text).slice(-1_000_000)));
  }, { enabled: follow });
  useEffect(() => { if (follow) end.current?.scrollIntoView?.({ block: 'end' }); }, [added, follow]);
  const until = more?.end ?? p.end ?? p.size;
  const next = async () => {
    setBusy(true);
    try {
      const n = await wish<Shape>('files.preview', { path, limit: FIRST, offset: until, encoding: p.encoding });
      setMore({ text: (more?.text ?? '') + (n.text ?? ''), end: n.end ?? until });
      setFault(null);
    } catch (e) {
      setFault(toFault(e));
    }
    setBusy(false);
  };
  const text = (p.text ?? '') + (more?.text ?? '');
  return (
    <div>
      <div className="flex flex-wrap items-center gap-3 px-(--pad) py-2 text-small text-soft">
        <span>{t('preview.encoding')}</span>
        <Select small label={t('preview.encoding')} value={encoding || p.encoding || 'utf-8'} onChange={(e) => { setMore(null); setEncoding(e); }} options={encodings.map((e) => ({ value: e, label: e.toUpperCase() }))} />
        {!p.certain && !encoding && <span className="text-warning">{t('preview.uncertain')}</span>}
        {live && <Checkbox label={t('preview.follow')} checked={follow} onChange={(f) => { if (f) { from.at = p.size; setAdded(''); } setFollow(f); }} />}
      </div>
      <div className="px-(--pad) pb-3">
        <CodeBlock wrap label={t('preview.content')} text={text} maxHeight="none" />
        {until < p.size && !follow && (
          <div className="mt-2 flex items-center gap-3 text-soft"><span>{t('preview.part', { shown: format.bytes(until), size: format.bytes(p.size) })}</span><Button small busy={busy} onClick={() => void next()}>{t('preview.more')}</Button></div>
        )}
        {fault && <FaultNotice fault={fault} />}
        {follow && (
          <div className="mt-3" role="log" aria-label={t('preview.new')}>
            <p className="mb-1 text-small text-soft">{t('preview.following')}</p>
            {tail.fault ? <FaultNotice fault={tail.fault} retry={tail.retry} /> : added && <CodeBlock wrap label={t('preview.new')} text={added} maxHeight="none" />}
            <div ref={end} />
          </div>
        )}
        {p.target && <p className="mt-2">{t('target')} <Code>{display(p.target)}</Code></p>}
      </div>
      {facts}
    </div>
  );
}
